package service

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

type RetryParam struct {
	Ctx               *gin.Context
	TokenGroup        string
	ModelName         string
	RequestPath       string
	Retry             *int
	resetNextTry      bool
	RiskRejected      bool
	ExcludeChannelIDs map[int]struct{}
}

// AddExcludedChannel 记录本次请求内已尝试失败的渠道，后续重试选择时跳过
func (p *RetryParam) AddExcludedChannel(channelID int) {
	if p.ExcludeChannelIDs == nil {
		p.ExcludeChannelIDs = make(map[int]struct{})
	}
	p.ExcludeChannelIDs[channelID] = struct{}{}
}

func (p *RetryParam) GetRetry() int {
	if p.Retry == nil {
		return 0
	}
	return *p.Retry
}

func (p *RetryParam) SetRetry(retry int) {
	p.Retry = &retry
}

func (p *RetryParam) IncreaseRetry() {
	if p.resetNextTry {
		p.resetNextTry = false
		return
	}
	if p.Retry == nil {
		p.Retry = new(int)
	}
	*p.Retry++
}

func (p *RetryParam) ResetRetryNextTry() {
	p.resetNextTry = true
}

// CacheGetRandomSatisfiedChannel tries to get a random channel that satisfies the requirements.
// 尝试获取一个满足要求的随机渠道。
//
// For "auto" tokenGroup with cross-group Retry enabled:
// 对于启用了跨分组重试的 "auto" tokenGroup：
//
//   - Each group will exhaust all its priorities before moving to the next group.
//     每个分组会用完所有优先级后才会切换到下一个分组。
//
//   - Uses ContextKeyAutoGroupIndex to track current group index.
//     使用 ContextKeyAutoGroupIndex 跟踪当前分组索引。
//
//   - Uses ContextKeyAutoGroupRetryIndex to track the global Retry count when current group started.
//     使用 ContextKeyAutoGroupRetryIndex 跟踪当前分组开始时的全局重试次数。
//
//   - priorityRetry = Retry - startRetryIndex, represents the priority level within current group.
//     priorityRetry = Retry - startRetryIndex，表示当前分组内的优先级级别。
//
//   - When GetRandomSatisfiedChannel returns nil (priorities exhausted), moves to next group.
//     当 GetRandomSatisfiedChannel 返回 nil（优先级用完）时，切换到下一个分组。
//
// Example flow (2 groups, each with 2 priorities, RetryTimes=3):
// 示例流程（2个分组，每个有2个优先级，RetryTimes=3）：
//
//	Retry=0: GroupA, priority0 (startRetryIndex=0, priorityRetry=0)
//	         分组A, 优先级0
//
//	Retry=1: GroupA, priority1 (startRetryIndex=0, priorityRetry=1)
//	         分组A, 优先级1
//
//	Retry=2: GroupA exhausted → GroupB, priority0 (startRetryIndex=2, priorityRetry=0)
//	         分组A用完 → 分组B, 优先级0
//
//	Retry=3: GroupB, priority1 (startRetryIndex=2, priorityRetry=1)
//	         分组B, 优先级1
func CacheGetRandomSatisfiedChannel(param *RetryParam) (*model.Channel, string, error) {
	channel, selectGroup, err := selectSatisfiedChannel(param)
	// 选中即记账：RPM 滚动窗口在渠道被选中的瞬间 +1，并发突发时下一次选择立刻看到新计数，
	// 水位线判定才不会滞后。按实际选中的分组记，同一渠道在不同分组的 RPM 互不相干。
	// 探活与渠道测试不走这里，天然不计入。
	if channel != nil {
		model.RecordChannelRequest(selectGroup, channel.Id)
	}
	return channel, selectGroup, err
}

// selectSatisfiedChannel 渠道选择本体（不含 RPM 记账），供 CacheGetRandomSatisfiedChannel 调用
func selectSatisfiedChannel(param *RetryParam) (*model.Channel, string, error) {
	var channel *model.Channel
	var err error
	selectGroup := param.TokenGroup
	userGroup := common.GetContextKeyString(param.Ctx, constant.ContextKeyUserGroup)

	// 级联模式：按编排顺序依次遍历、排除已试与熔断渠道，
	// 取代「重试次数→优先级档位」映射。详见 docs/channel/cascade-failover.md
	if CascadeEnabled() {
		return cacheGetCascadeChannel(param, userGroup)
	}

	if param.TokenGroup == "auto" {
		autoGroups := GetRequestUserAutoGroup(param.Ctx, userGroup)
		if len(autoGroups) == 0 {
			return nil, selectGroup, errors.New("auto groups is not enabled")
		}

		// startGroupIndex: the group index to start searching from
		// startGroupIndex: 开始搜索的分组索引
		startGroupIndex := 0
		crossGroupRetry := common.GetContextKeyBool(param.Ctx, constant.ContextKeyTokenCrossGroupRetry)

		if lastGroupIndex, exists := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex); exists {
			if idx, ok := lastGroupIndex.(int); ok {
				startGroupIndex = idx
			}
		}

		for i := startGroupIndex; i < len(autoGroups); i++ {
			autoGroup := autoGroups[i]
			// Calculate priorityRetry for current group
			// 计算当前分组的 priorityRetry
			priorityRetry := param.GetRetry()
			// If moved to a new group, reset priorityRetry and update startRetryIndex
			// 如果切换到新分组，重置 priorityRetry 并更新 startRetryIndex
			if i > startGroupIndex {
				priorityRetry = 0
			}
			logger.LogDebug(param.Ctx, "Auto selecting group: %s, priorityRetry: %d", autoGroup, priorityRetry)

			channel, _ = model.GetRandomSatisfiedChannel(autoGroup, param.ModelName, priorityRetry, param.RequestPath, param.ExcludeChannelIDs)
			if channel == nil {
				// Current group has no available channel for this model, try next group
				// 当前分组没有该模型的可用渠道，尝试下一个分组
				logger.LogDebug(param.Ctx, "No available channel in group %s for model %s at priorityRetry %d, trying next group", autoGroup, param.ModelName, priorityRetry)
				// 重置状态以尝试下一个分组
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupRetryIndex, 0)
				// Reset retry counter so outer loop can continue for next group
				// 重置重试计数器，以便外层循环可以为下一个分组继续
				param.SetRetry(0)
				continue
			}
			common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroup, autoGroup)
			selectGroup = autoGroup
			logger.LogDebug(param.Ctx, "Auto selected group: %s", autoGroup)

			// Prepare state for next retry
			// 为下一次重试准备状态
			if crossGroupRetry && priorityRetry >= common.RetryTimes {
				// Current group has exhausted all retries, prepare to switch to next group
				// This request still uses current group, but next retry will use next group
				// 当前分组已用完所有重试次数，准备切换到下一个分组
				// 本次请求仍使用当前分组，但下次重试将使用下一个分组
				logger.LogDebug(param.Ctx, "Current group %s retries exhausted (priorityRetry=%d >= RetryTimes=%d), preparing switch to next group for next retry", autoGroup, priorityRetry, common.RetryTimes)
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
				// Reset retry counter so outer loop can continue for next group
				// 重置重试计数器，以便外层循环可以为下一个分组继续
				param.SetRetry(0)
				param.ResetRetryNextTry()
			} else {
				// Stay in current group, save current state
				// 保持在当前分组，保存当前状态
				common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i)
			}
			break
		}
	} else {
		channel, err = model.GetRandomSatisfiedChannel(param.TokenGroup, param.ModelName, param.GetRetry(), param.RequestPath, param.ExcludeChannelIDs)
		if err != nil {
			return nil, param.TokenGroup, err
		}
	}
	return channel, selectGroup, nil
}

// cacheGetCascadeChannel 级联模式的渠道选择。
// 非 auto 分组：组内按编排顺序遍历（排除已试/熔断渠道）。
// auto 分组：分组顺序即级联外层，组内耗尽或无候选时切换到下一个分组。
// 容量绕行记忆里的渠道（同一亲和键近期超出过其输入上限）先一并排除；排除后无渠道可选时
// 放回再选一次，宁可再试一次也不直接报无可用渠道。
func cacheGetCascadeChannel(param *RetryParam, userGroup string) (*model.Channel, string, error) {
	tried := GetTriedChannelIds(param.Ctx, param.ExcludeChannelIDs)
	skips := getChannelAffinityCapacitySkips(param.Ctx)
	if len(skips) == 0 {
		return cacheGetCascadeChannelExcluding(param, userGroup, tried)
	}
	exclude := make(map[int]bool, len(tried)+len(skips))
	for id := range tried {
		exclude[id] = true
	}
	for id := range skips {
		exclude[id] = true
	}
	// auto 分组遍历会推进分组游标，放回重选前须还原
	groupIndex, _ := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex)
	channel, selectGroup, err := cacheGetCascadeChannelExcluding(param, userGroup, exclude)
	if channel != nil || err != nil {
		return channel, selectGroup, err
	}
	idx, _ := groupIndex.(int)
	common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, idx)
	return cacheGetCascadeChannelExcluding(param, userGroup, tried)
}

func cacheGetCascadeChannelExcluding(param *RetryParam, userGroup string, tried map[int]bool) (*model.Channel, string, error) {
	// 归属模式首次落位：与归属流量同用硬顶倍数选路，软水位线只约束绕行等临时流量
	// （否则主渠道稍忙就把新用户永久落到备用渠道，见 docs/channel/cascade-failover.md §2.4）
	watermarkRatio := 0.0
	if IsChannelAffinityFirstPlacement(param.Ctx) {
		watermarkRatio = GetChannelAffinityHomeHardWatermarkRatio()
	}
	param.RiskRejected = false
	selectOpts := model.CascadeSelectOptions{
		ClientProfile: GetClientProfile(param.Ctx),
		RiskTags:      GetRequestGuardDetourTags(param.Ctx),
		OnClientSkip: func(channelId int, admission operation_setting.ChannelClientAdmission) {
			if admission.Denied() && admission.Reason == operation_setting.RiskGuardDetour {
				param.RiskRejected = true
			}
			RecordClientRoutingSkip(param.Ctx, channelId, admission.WouldSkip(), admission.Reason, admission.MatchedRiskTags...)
		},
		OnFallbackBypass: func(_ int) {
			MarkClientRoutingFallbackBypass(param.Ctx)
		},
	}

	if param.TokenGroup != "auto" {
		channel, err := model.GetCascadeSatisfiedChannelWithOptions(param.TokenGroup, param.ModelName, param.RequestPath, tried, watermarkRatio, selectOpts)
		if err != nil {
			return nil, param.TokenGroup, err
		}
		return channel, param.TokenGroup, nil
	}

	autoGroups := GetRequestUserAutoGroup(param.Ctx, userGroup)
	if len(autoGroups) == 0 {
		return nil, param.TokenGroup, errors.New("auto groups is not enabled")
	}
	crossGroupRetry := common.GetContextKeyBool(param.Ctx, constant.ContextKeyTokenCrossGroupRetry)

	startGroupIndex := 0
	if lastGroupIndex, exists := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex); exists {
		if idx, ok := lastGroupIndex.(int); ok {
			startGroupIndex = idx
		}
	}

	selectGroup := param.TokenGroup
	for i := startGroupIndex; i < len(autoGroups); i++ {
		autoGroup := autoGroups[i]
		channel, err := model.GetCascadeSatisfiedChannelWithOptions(autoGroup, param.ModelName, param.RequestPath, tried, watermarkRatio, selectOpts)
		if err != nil {
			return nil, autoGroup, err
		}
		if channel == nil {
			// 组内无候选（模型不支持）时总是切下一组；
			// 组内候选已耗尽时仅在允许跨组重试的情况下切下一组
			groupEmpty := model.CountCascadeCandidates(autoGroup, param.ModelName, param.RequestPath) == 0
			if !groupEmpty && !crossGroupRetry {
				return nil, autoGroup, nil
			}
			logger.LogDebug(param.Ctx, "cascade: no available channel in group %s for model %s, trying next group", autoGroup, param.ModelName)
			common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i+1)
			continue
		}
		common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroup, autoGroup)
		common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i)
		selectGroup = autoGroup
		return channel, selectGroup, nil
	}
	return nil, selectGroup, nil
}

// BuildChannelSelectionDetail 汇总渠道选择失败时的诊断信息（候选渠道及不可用原因），
// 用于拼接到错误消息帮助排障。
func BuildChannelSelectionDetail(c *gin.Context, tokenGroup string, selectGroup string, modelName string) string {
	groups := []string{selectGroup}
	if selectGroup == "" {
		groups = []string{tokenGroup}
	}
	if tokenGroup == "auto" {
		userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
		groups = GetRequestAutoGroups(c, userGroup)
		if len(groups) == 0 && selectGroup != "" {
			groups = []string{selectGroup}
		}
	}

	groupParts := make([]string, 0, len(groups))
	seenGroups := make(map[string]struct{})
	for _, group := range groups {
		if group == "" {
			continue
		}
		if _, ok := seenGroups[group]; ok {
			continue
		}
		seenGroups[group] = struct{}{}

		diagnostic, err := model.GetChannelSelectionDiagnostic(group, modelName)
		if err != nil {
			groupParts = append(groupParts, fmt.Sprintf("group=%s diagnostic_error=%s", group, err.Error()))
			continue
		}
		groupParts = append(groupParts, fmt.Sprintf(
			"group=%s available_candidate_channel_ids=%s unavailable_candidate_channel_ids=%s",
			group,
			formatIntIDs(diagnostic.AvailableChannelIds),
			model.FormatChannelCandidates(diagnostic.UnavailableCandidates),
		))
	}

	tried := c.GetStringSlice("use_channel")
	detailParts := []string{
		fmt.Sprintf("requested_group=%s", tokenGroup),
		fmt.Sprintf("selected_group=%s", selectGroup),
		fmt.Sprintf("tried_channel_ids=%s", formatStringIDs(tried)),
	}
	if len(groupParts) > 0 {
		detailParts = append(detailParts, "candidate_diagnostics="+strings.Join(groupParts, "; "))
	}
	return strings.Join(detailParts, ", ")
}

func formatIntIDs(ids []int) string {
	if len(ids) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, strconv.Itoa(id))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func formatStringIDs(ids []string) string {
	if len(ids) == 0 {
		return "[]"
	}
	return "[" + strings.Join(ids, ",") + "]"
}
