package model

import (
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// 级联选择器：按分组「编排顺序」（cascade_order.group_orders，与渠道优先级解耦）
// 严格依次遍历候选渠道，跳过已试过、熔断中、以及本分组 RPM 已达本组水位线的渠道（同一渠道
// 在不同分组的 RPM 与水位线互相独立）；未配置顺序的
// 分组、未入列的渠道按优先级降序、id 升序兜底（与旧版行为一致）。
// 三轮兜底：正常轮（健康且未打满）→ 打满轮（健康渠道全达水位线时交负载率最低者接住）
// → 熔断兜底轮（全部熔断时忽略健康标记与水位线按顺序选），保证服务可用性优先于标记。
// 例外：每日额度已满的渠道等同禁用，三轮（含熔断兜底轮）一律跳过，次日自动恢复。
// watermarkRatio > 0 时正常轮改按「水位线 × 倍数」的硬顶判定：归属亲和的首次落位与
// 归属流量同用硬顶，否则软水位线会把新落位用户永久分给备用渠道（见 cascade-failover.md §2.4）。
// 详见 docs/channel/cascade-failover.md

// CascadeSelectOptions 级联选路扩展参数（客户端画像准入过滤与观测回调）。
type CascadeSelectOptions struct {
	ClientProfile    string
	OnClientSkip     func(channelId int, shadow bool)
	OnFallbackBypass func(channelId int)
}

// GetCascadeSatisfiedChannel 级联模式下的渠道选择。
// excludeIds 为本次请求已经尝试过的渠道 ID 集合；
// watermarkRatio <= 0 按软水位线，> 0 按硬顶倍数（仅影响正常轮）。
// 返回 nil 表示该分组下已无可尝试的渠道。
func GetCascadeSatisfiedChannel(group string, model string, requestPath string, excludeIds map[int]bool, watermarkRatio float64) (*Channel, error) {
	return GetCascadeSatisfiedChannelWithOptions(group, model, requestPath, excludeIds, watermarkRatio, CascadeSelectOptions{})
}

// GetCascadeSatisfiedChannelWithOptions 级联模式下支持客户端画像准入过滤的渠道选择。
func GetCascadeSatisfiedChannelWithOptions(group string, model string, requestPath string, excludeIds map[int]bool, watermarkRatio float64, opts CascadeSelectOptions) (*Channel, error) {
	candidates, err := cascadeCandidateChannels(group, model, requestPath)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	return selectCascadeChannelWithOptions(group, candidates, excludeIds, watermarkRatio, opts), nil
}

// selectCascadeChannel 在已按编排顺序排好的候选里三轮兜底选取渠道（水位线按 group 分组判定）
func selectCascadeChannel(group string, candidates []*Channel, excludeIds map[int]bool, watermarkRatio float64) *Channel {
	return selectCascadeChannelWithOptions(group, candidates, excludeIds, watermarkRatio, CascadeSelectOptions{})
}

func selectCascadeChannelWithOptions(group string, candidates []*Channel, excludeIds map[int]bool, watermarkRatio float64, opts CascadeSelectOptions) *Channel {
	if opts.ClientProfile == "" {
		// 正常轮：健康、未试过、且 RPM 未达水位线（或硬顶）
		if channel := pickCascadeChannel(group, candidates, excludeIds, true, watermarkRatio); channel != nil {
			return channel
		}
		// 打满轮：健康渠道全部达到水位线，交给负载率最低的那个接住溢出
		if channel := pickLeastLoadedCascadeChannel(group, candidates, excludeIds); channel != nil {
			return channel
		}
		// 熔断兜底轮：全部熔断时忽略健康标记与水位线，仍按顺序选一个未试过的渠道
		return pickCascadeChannel(group, candidates, excludeIds, false, 0)
	}

	filteredExclude := excludeIds
	var clientSkipped []int
	shadowSkipSet := make(map[int]bool)

	for _, channel := range candidates {
		if excludeIds[channel.Id] || IsChannelOverDailyQuota(channel.Id) {
			continue
		}
		allowed, wouldSkip, _ := operation_setting.EvaluateChannelClientAdmission(group, channel.Id, opts.ClientProfile)
		if !allowed {
			if filteredExclude == nil || len(clientSkipped) == 0 {
				copied := make(map[int]bool, len(excludeIds)+2)
				for id, v := range excludeIds {
					if v {
						copied[id] = true
					}
				}
				filteredExclude = copied
			}
			filteredExclude[channel.Id] = true
			clientSkipped = append(clientSkipped, channel.Id)
			if opts.OnClientSkip != nil {
				opts.OnClientSkip(channel.Id, false)
			}
		} else if wouldSkip {
			shadowSkipSet[channel.Id] = true
		}
	}

	// 三轮兜底（不含被 enforce 准入过滤跳过的渠道）
	picked := pickCascadeChannel(group, candidates, filteredExclude, true, watermarkRatio)
	if picked == nil {
		picked = pickLeastLoadedCascadeChannel(group, candidates, filteredExclude)
	}
	if picked == nil {
		picked = pickCascadeChannel(group, candidates, filteredExclude, false, 0)
	}

	// 仅对顺序在最终落点之前或等于最终落点的 shadow 不匹配渠道上报拟跳过，避免误报未触及的下游渠道
	if picked != nil && len(shadowSkipSet) > 0 && opts.OnClientSkip != nil {
		for _, channel := range candidates {
			if shadowSkipSet[channel.Id] {
				opts.OnClientSkip(channel.Id, true)
			}
			if channel.Id == picked.Id {
				break
			}
		}
	}

	if picked != nil {
		return picked
	}

	// 全泳道无其他可用渠道：默认严格保护受限渠道（返回 nil），仅当管理员显式开启兜底开关才第 4 轮放行
	if len(clientSkipped) > 0 && operation_setting.GetCascadeSetting().ClientRoutingFallbackOnEmpty {
		fallback := pickCascadeChannel(group, candidates, excludeIds, true, watermarkRatio)
		if fallback == nil {
			fallback = pickLeastLoadedCascadeChannel(group, candidates, excludeIds)
		}
		if fallback == nil {
			fallback = pickCascadeChannel(group, candidates, excludeIds, false, 0)
		}
		if fallback != nil && opts.OnFallbackBypass != nil {
			opts.OnFallbackBypass(fallback.Id)
		}
		return fallback
	}
	return nil
}

// CountCascadeCandidates 返回分组下候选渠道数量（级联模式的重试上限依据）
func CountCascadeCandidates(group string, model string, requestPath string) int {
	candidates, err := cascadeCandidateChannels(group, model, requestPath)
	if err != nil {
		return 0
	}
	return len(candidates)
}

// pickCascadeChannel 按候选列表顺序（已按编排顺序排好）返回第一个可用渠道。
// checkAvailable 为 false 时忽略健康标记与水位线（熔断兜底轮），但每日额度已满的渠道始终跳过。
// watermarkRatio > 0 时用「水位线 × 倍数」硬顶代替软水位线（ratio=1 两者等价）。
func pickCascadeChannel(group string, candidates []*Channel, excludeIds map[int]bool, checkAvailable bool, watermarkRatio float64) *Channel {
	for _, channel := range candidates {
		if excludeIds[channel.Id] {
			continue
		}
		if IsChannelOverDailyQuota(channel.Id) {
			continue
		}
		if checkAvailable {
			if !IsChannelHealthAvailable(channel.Id) {
				continue
			}
			if isChannelOverWatermarkOrRatio(group, channel.Id, watermarkRatio) {
				continue
			}
		}
		return channel
	}
	return nil
}

// isChannelOverWatermarkOrRatio ratio <= 0 走软水位线，> 0 走硬顶倍数
func isChannelOverWatermarkOrRatio(group string, channelId int, watermarkRatio float64) bool {
	if watermarkRatio > 0 {
		return IsChannelOverWatermarkRatio(group, channelId, watermarkRatio)
	}
	return IsChannelOverWatermark(group, channelId)
}

// pickLeastLoadedCascadeChannel 打满轮：在健康、未试过的渠道里挑负载率
// （本组 RPM / 本组水位线）最低的一个接住溢出流量；同负载率时保持编排顺序在前者优先。
// 无健康候选（全部熔断/已试过）时返回 nil，交给熔断兜底轮。
func pickLeastLoadedCascadeChannel(group string, candidates []*Channel, excludeIds map[int]bool) *Channel {
	var picked *Channel
	lowest := 0.0
	for _, channel := range candidates {
		if excludeIds[channel.Id] {
			continue
		}
		if IsChannelOverDailyQuota(channel.Id) {
			continue
		}
		if !IsChannelHealthAvailable(channel.Id) {
			continue
		}
		ratio := channelRpmLoadRatio(group, channel.Id)
		if picked == nil || ratio < lowest {
			picked = channel
			lowest = ratio
		}
	}
	return picked
}

// CascadeOrderPositions 返回分组编排顺序的 id→位置表（位置从 1 起，
// 0/缺失 = 未入列）。重复 id 取首次出现的位置。编排页 overview 复用。
func CascadeOrderPositions(group string) map[int]int {
	order := operation_setting.GetCascadeGroupOrder(group)
	pos := make(map[int]int, len(order))
	for i, id := range order {
		if _, ok := pos[id]; !ok {
			pos[id] = i + 1
		}
	}
	return pos
}

// sortCascadeCandidates 按分组编排顺序排序候选渠道：入列的按列表位置，
// 未入列的（新渠道/未配置分组）按优先级降序、id 升序垫底。
func sortCascadeCandidates(group string, candidates []*Channel) {
	pos := CascadeOrderPositions(group)
	sort.SliceStable(candidates, func(i, j int) bool {
		pi, pj := pos[candidates[i].Id], pos[candidates[j].Id]
		if pi != 0 || pj != 0 {
			if pi == 0 || pj == 0 {
				return pi != 0 // 入列的排未入列前面
			}
			return pi < pj
		}
		if candidates[i].GetPriority() != candidates[j].GetPriority() {
			return candidates[i].GetPriority() > candidates[j].GetPriority()
		}
		return candidates[i].Id < candidates[j].Id
	})
}

// cascadeCandidateChannels 返回分组+模型下的全部候选渠道（去重，优先级降序）。
// 内存缓存开启时走缓存，否则走数据库。
func cascadeCandidateChannels(group string, model string, requestPath string) ([]*Channel, error) {
	if common.MemoryCacheEnabled {
		return cascadeCandidatesFromCache(group, model, requestPath)
	}
	return cascadeCandidatesFromDB(group, model, requestPath)
}

func cascadeCandidatesFromCache(group string, model string, requestPath string) ([]*Channel, error) {
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	channelIds := filterChannelsByRequestPathAndModel(group2model2channels[group][model], requestPath, model)
	if len(channelIds) == 0 {
		normalizedModel := ratio_setting.FormatMatchingModelName(model)
		channelIds = filterChannelsByRequestPathAndModel(group2model2channels[group][normalizedModel], requestPath, model)
	}
	if len(channelIds) == 0 {
		return nil, nil
	}

	seen := make(map[int]bool, len(channelIds))
	candidates := make([]*Channel, 0, len(channelIds))
	for _, channelId := range channelIds {
		if seen[channelId] {
			continue
		}
		seen[channelId] = true
		if channel, ok := channelsIDM[channelId]; ok {
			candidates = append(candidates, channel)
		}
	}
	sortCascadeCandidates(group, candidates)
	return candidates, nil
}

func cascadeCandidatesFromDB(group string, model string, requestPath string) ([]*Channel, error) {
	normalizedModel := ratio_setting.FormatMatchingModelName(model)
	models := []string{model}
	if normalizedModel != model {
		models = append(models, normalizedModel)
	}

	var abilities []Ability
	err := DB.Where(commonGroupCol+" = ? and model in ? and enabled = ?", group, models, true).
		Order("priority DESC").Order("weight DESC").Find(&abilities).Error
	if err != nil {
		return nil, err
	}
	abilities = filterAbilitiesByRequestPathAndModel(abilities, requestPath, model)
	if len(abilities) == 0 {
		return nil, nil
	}

	seen := make(map[int]bool, len(abilities))
	channelIds := make([]int, 0, len(abilities))
	for _, ability := range abilities {
		if seen[ability.ChannelId] {
			continue
		}
		seen[ability.ChannelId] = true
		channelIds = append(channelIds, ability.ChannelId)
	}

	var channels []*Channel
	if err := DB.Where("id in ?", channelIds).Find(&channels).Error; err != nil {
		return nil, err
	}
	channelById := make(map[int]*Channel, len(channels))
	for _, channel := range channels {
		channelById[channel.Id] = channel
	}
	candidates := make([]*Channel, 0, len(channelIds))
	for _, channelId := range channelIds {
		if channel, ok := channelById[channelId]; ok {
			candidates = append(candidates, channel)
		}
	}
	sortCascadeCandidates(group, candidates)
	return candidates, nil
}
