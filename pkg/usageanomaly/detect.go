package usageanomaly

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// 用量类规则（每个用户只和自己的历史比）。
//
// 用量异常（说明「这个号今天用得不寻常」）：
//   - daily_spike  今天截至此刻，比自己平时同类日（工作日 / 周末）同一时刻的最高值多出 VolumeMinExcessUSD。
//   - rpm_spike    今天连续 30 分钟的平均 RPM 超过平时 p99 的 RPMSpikeRatio 倍，且绝对值够大。
//   - distill_like 某 30 分钟里非流式占比、平均输入长度与平时明显不同（批量跑数据的特征），只作参考，不算用量异常。
//
// 换人迹象（说明「可能不是本人在用」）：
//   - token_shift  今天的消耗有相当比例来自基线期没用过的令牌。
//   - cold_start   新号 / 沉睡号开始大额消耗。
//   - 审计侧传入的信号：账号从没见过的 IP 登录、管理员改过账号或给它加额度、新 IP 登录后查看 Key。
//
// 两类单独出现都只记 info（看板可见、不推送）：中转站客户的用量起落和下游蒸馏是正常业务，
// 单看用量必然天天误报。同一用户在 IdentityWindowS 内两类都有，才合成一条 takeover（critical）推送。
// model_shift（近几小时改用平时不用的模型）只记 info 作参考。

// ModelFamily 把模型名归到系列：去掉版本号、日期和 thinking / latest / preview 之类的后缀，
// claude-opus-4-6、claude-opus-5.5-thinking 都归为 claude-opus，gpt-5-6-sol 归为 gpt-sol。
// 模型换代很快，按具体版本比会把正常升级当成突变。
func ModelFamily(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.NewReplacer(".", "-", "_", "-", "/", "-", ":", "-").Replace(n)
	parts := strings.Split(n, "-")
	kept := parts[:0]
	for _, p := range parts {
		if p == "" || isAllDigits(p) || modelSuffixes[p] {
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) == 0 {
		return n
	}
	return strings.Join(kept, "-")
}

var modelSuffixes = map[string]bool{
	"thinking": true, "nothinking": true, "latest": true, "preview": true, "exp": true,
	"high": true, "medium": true, "low": true, "minimal": true, "xhigh": true, "1m": true,
}

func isAllDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

type userStats struct {
	hourly      map[int64]int64
	modelBase   map[string]int64
	modelRecent map[string]int64
	rawRecent   map[string]int64 // 近期窗口按原始模型名，用于展示具体版本
	modelToday  map[string]int64
	rawToday    map[string]int64 // 今天按原始模型名，看板下钻用
	tokenBase   map[int]int64
	tokenRecent map[int]int64
	tokenToday  map[int]int64
	activeDays  map[int64]bool
}

func newUserStats() *userStats {
	return &userStats{
		hourly:      map[int64]int64{},
		modelBase:   map[string]int64{},
		modelRecent: map[string]int64{},
		rawRecent:   map[string]int64{},
		modelToday:  map[string]int64{},
		rawToday:    map[string]int64{},
		tokenBase:   map[int]int64{},
		tokenRecent: map[int]int64{},
		tokenToday:  map[int]int64{},
		activeDays:  map[int64]bool{},
	}
}

func (s *userStats) sum(start, end int64) int64 {
	var total int64
	for h := start; h < end; h += 3600 {
		total += s.hourly[h]
	}
	return total
}

// timeFrame 一次检测用到的时间边界，全部是 Unix 秒。
type timeFrame struct {
	todayStart     int64
	recentStart    int64
	recentEnd      int64
	baseStart      int64
	modelBaseStart int64
	todayWeekend   bool
	dateKey        string
	weekKey        string
	clock          string
}

func newTimeFrame(now time.Time, cfg Config) timeFrame {
	nowUnix := now.Unix()
	nowHour := nowUnix - nowUnix%3600
	local := now.In(cfg.Location)
	todayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, cfg.Location).Unix()
	return timeFrame{
		todayStart:     todayStart,
		recentStart:    nowHour - int64(cfg.RecentHours-1)*3600,
		recentEnd:      nowHour + 3600,
		baseStart:      todayStart - int64(cfg.BaselineDays)*86400,
		modelBaseStart: todayStart - int64(cfg.ModelBaselineDays)*86400,
		todayWeekend:   isWeekend(local.Weekday()),
		dateKey:        local.Format("20060102"),
		weekKey:        isoWeekKey(local),
		clock:          local.Format("15:04"),
	}
}

func isoWeekKey(t time.Time) string {
	y, w := t.ISOWeek()
	return fmt.Sprintf("%dW%02d", y, w)
}

func isWeekend(d time.Weekday) bool {
	return d == time.Saturday || d == time.Sunday
}

// collectStats 把小时用量按用户汇总成检测和看板共用的统计；同时返回全站各模型系列的基线金额。
func collectStats(tf timeFrame, rows []Usage) (map[int]*userStats, map[string]int64) {
	stats := map[int]*userStats{}
	globalModelBase := map[string]int64{}
	for _, r := range rows {
		if r.Quota <= 0 || r.Hour < tf.baseStart || r.Hour >= tf.recentEnd {
			continue
		}
		s := stats[r.UserID]
		if s == nil {
			s = newUserStats()
			stats[r.UserID] = s
		}
		model := ModelFamily(r.Model)
		s.hourly[r.Hour] += r.Quota
		if r.Hour < tf.todayStart {
			s.tokenBase[r.TokenID] += r.Quota
			day := (tf.todayStart - r.Hour + 86399) / 86400
			s.activeDays[day] = true
			if r.Hour >= tf.modelBaseStart {
				s.modelBase[model] += r.Quota
				globalModelBase[model] += r.Quota
			}
		} else {
			s.modelToday[model] += r.Quota
			s.rawToday[r.Model] += r.Quota
			s.tokenToday[r.TokenID] += r.Quota
		}
		if r.Hour >= tf.recentStart {
			s.modelRecent[model] += r.Quota
			s.rawRecent[r.Model] += r.Quota
			s.tokenRecent[r.TokenID] += r.Quota
		}
	}
	return stats, globalModelBase
}

// Detect 对给定时刻跑一遍用量类规则。rows 至少要覆盖 [今天 0 点 - BaselineDays 天, now]。
// activity 是 SummarizeActivity 的结果（可为空）；identity 是审计侧的换人迹象（会按 IdentityWindowS 过滤）。
// tokenCreated 是令牌创建时间（可为空），只用于证据展示。
func Detect(now time.Time, cfg Config, users map[int]User, tokenCreated map[int]int64, rows []Usage,
	activity map[int]ActivitySummary, identity []IdentitySignal) []Finding {
	tf := newTimeFrame(now, cfg)
	stats, _ := collectStats(tf, rows)

	identityByUser := map[int][]IdentitySignal{}
	for _, sig := range identity {
		if sig.At >= now.Unix()-cfg.IdentityWindowS && sig.At <= now.Unix() {
			identityByUser[sig.UserID] = append(identityByUser[sig.UserID], sig)
		}
	}
	userSet := map[int]bool{}
	for uid := range stats {
		userSet[uid] = true
	}
	for uid := range activity {
		userSet[uid] = true
	}
	userIDs := make([]int, 0, len(userSet))
	for uid := range userSet {
		userIDs = append(userIDs, uid)
	}
	sort.Ints(userIDs)

	var findings []Finding
	for _, uid := range userIDs {
		s := stats[uid]
		if s == nil {
			s = newUserStats()
		}
		user := userOrPlaceholder(users, uid)
		var volume, shifts []Finding
		signals := identityByUser[uid]

		if len(s.activeDays) < cfg.MinBaselineActiveDays {
			if f, ok := detectColdStart(cfg, tf, user, s); ok {
				shifts = append(shifts, f)
				if cfg.IdentityOn(IdentityColdStart) {
					signals = append(signals, IdentitySignal{UserID: uid, Kind: IdentityColdStart, At: now.Unix(), Summary: f.Summary})
				}
				if cfg.usd(f.ObservedQuota) >= cfg.VolumeMinExcessUSD {
					volume = append(volume, f)
				}
			}
		} else {
			if f, ok := detectDailySpike(cfg, tf, user, s); ok {
				volume = append(volume, f)
			}
			if f, ok := detectModelShift(cfg, tf, user, s); ok {
				shifts = append(shifts, f)
			}
			if f, ok := detectTokenShift(cfg, tf, user, s, tokenCreated); ok {
				shifts = append(shifts, f)
				if cfg.IdentityOn(IdentityNewToken) {
					signals = append(signals, IdentitySignal{UserID: uid, Kind: IdentityNewToken, At: now.Unix(), Summary: f.Summary})
				}
			}
		}
		var distill []Finding
		if a, ok := activity[uid]; ok {
			if a.RPMSpike {
				volume = append(volume, rpmSpikeFinding(cfg, tf, user, a))
			}
			if a.DistillLike {
				distill = append(distill, distillFinding(cfg, tf, user, a))
			}
		}

		if len(volume) > 0 && len(signals) > 0 {
			findings = append(findings, takeoverFinding(tf, user, append(volume, distill...), signals))
			continue
		}
		for _, f := range append(volume, distill...) {
			findings = append(findings, pushIfConfigured(cfg, tf, f))
		}
		findings = append(findings, shifts...)
	}

	sort.SliceStable(findings, func(i, j int) bool {
		ri, rj := SeverityRank(findings[i].Severity), SeverityRank(findings[j].Severity)
		if ri != rj {
			return ri > rj
		}
		return findings[i].UserID < findings[j].UserID
	})
	return findings
}

// pushIfConfigured 单独的用量异常默认只进看板（info）；配置里打开对应推送后升为 warn。
// 冷启动大额消耗归在 volume 里但没有单独的推送开关，保持 info。
func pushIfConfigured(cfg Config, tf timeFrame, f Finding) Finding {
	push := (f.Rule == RuleDailySpike && cfg.PushDailySpike) ||
		(f.Rule == RuleRPMSpike && cfg.PushRPMSpike) ||
		(f.Rule == RuleDistillLike && cfg.PushDistillLike)
	if !push {
		return f
	}
	f.Severity = SeverityWarn
	f.DedupeKey = dedupeKey(f.Rule, f.UserID, tf.dateKey, SeverityWarn)
	return f
}

func dedupeKey(rule Rule, userID int, dateKey string, sev Severity) string {
	return fmt.Sprintf("%s:%d:%s:%s", rule, userID, dateKey, sev)
}

// takeoverFinding 用量异常 + 换人迹象：合成一条 critical，证据里列出两边各自的发现。
func takeoverFinding(tf timeFrame, user User, volume []Finding, signals []IdentitySignal) Finding {
	sort.SliceStable(signals, func(i, j int) bool { return signals[i].At < signals[j].At })
	var volumeText, signalText []string
	var observed int64
	start, end := tf.recentEnd, tf.todayStart
	evidence := map[string]any{}
	for _, f := range volume {
		volumeText = append(volumeText, f.Summary)
		observed = max(observed, f.ObservedQuota)
		start, end = min(start, f.WindowStart), max(end, f.WindowEnd)
		for k, v := range f.Evidence {
			evidence[k] = v
		}
	}
	seen := map[string]bool{}
	var signalItems []map[string]any
	for _, sig := range signals {
		if seen[sig.Summary] {
			continue
		}
		seen[sig.Summary] = true
		signalText = append(signalText, sig.Summary)
		signalItems = append(signalItems, map[string]any{"kind": sig.Kind, "at": sig.At, "summary": sig.Summary})
	}
	evidence["volume_findings"] = volumeText
	evidence["identity_signals"] = signalItems
	return Finding{
		UserID:        user.ID,
		Username:      user.Username,
		Rule:          RuleTakeover,
		Severity:      SeverityCritical,
		WindowStart:   start,
		WindowEnd:     end,
		ObservedQuota: observed,
		Summary:       "用量异常：" + strings.Join(volumeText, "；") + "。换人迹象：" + strings.Join(signalText, "；"),
		Evidence:      evidence,
		DedupeKey:     dedupeKey(RuleTakeover, user.ID, tf.dateKey, SeverityCritical),
	}
}

func detectDailySpike(cfg Config, tf timeFrame, user User, s *userStats) (Finding, bool) {
	today := s.sum(tf.todayStart, tf.recentEnd)
	if today <= 0 {
		return Finding{}, false
	}
	days, dayType := usualDays(cfg, tf, s)
	soFar := daySums(s, days, tf.recentEnd-tf.todayStart)
	usualMax, usualMed := maxOf(soFar), median(soFar)
	excess := float64(today) - usualMax
	if excess < float64(cfg.quota(cfg.VolumeMinExcessUSD)) {
		return Finding{}, false
	}
	return Finding{
		UserID:        user.ID,
		Username:      user.Username,
		Rule:          RuleDailySpike,
		Severity:      SeverityInfo,
		WindowStart:   tf.todayStart,
		WindowEnd:     tf.recentEnd,
		ObservedQuota: today,
		BaselineQuota: int64(usualMax),
		Summary: fmt.Sprintf("今天截至 %s 已消耗 $%.2f，比平时%s同一时刻的最高 $%.2f 多出 $%.2f",
			tf.clock, cfg.usd(today), dayTypeLabel(dayType), cfg.usd(int64(usualMax)), cfg.usd(int64(excess))),
		Evidence: map[string]any{
			"today_usd":        round2(cfg.usd(today)),
			"usual_max_usd":    round2(cfg.usd(int64(usualMax))),
			"usual_median_usd": round2(cfg.usd(int64(usualMed))),
			"excess_usd":       round2(cfg.usd(int64(excess))),
			"day_type":         dayType,
			"active_days":      len(s.activeDays),
			"models":           topModels(cfg, s.modelToday, nil, 5),
		},
		DedupeKey: dedupeKey(RuleDailySpike, user.ID, tf.dateKey, SeverityInfo),
	}, true
}

func dayTypeLabel(dayType string) string {
	switch dayType {
	case "weekday":
		return "工作日"
	case "weekend":
		return "周末"
	}
	return "每天"
}

func rpmSpikeFinding(cfg Config, tf timeFrame, user User, a ActivitySummary) Finding {
	span := int64(max(cfg.RPMWindowBuckets, 1)) * ActivityBucketSeconds
	ratio := a.PeakRPM / math.Max(a.BaselineRPM, 1)
	return Finding{
		UserID:      user.ID,
		Username:    user.Username,
		Rule:        RuleRPMSpike,
		Severity:    SeverityInfo,
		WindowStart: a.PeakAt,
		WindowEnd:   a.PeakAt + span,
		Summary: fmt.Sprintf("%s 起 %d 分钟平均 %.0f RPM，是平时（%.1f RPM）的 %.1f 倍",
			time.Unix(a.PeakAt, 0).In(cfg.Location).Format("15:04"), span/60, a.PeakRPM, a.BaselineRPM, ratio),
		Evidence: map[string]any{
			"peak_rpm":     a.PeakRPM,
			"baseline_rpm": a.BaselineRPM,
			"rpm_ratio":    round2(ratio),
			"peak_at":      a.PeakAt,
		},
		DedupeKey: dedupeKey(RuleRPMSpike, user.ID, tf.dateKey, SeverityInfo),
	}
}

func distillFinding(cfg Config, tf timeFrame, user User, a ActivitySummary) Finding {
	span := int64(max(cfg.RPMWindowBuckets, 1)) * ActivityBucketSeconds
	return Finding{
		UserID:      user.ID,
		Username:    user.Username,
		Rule:        RuleDistillLike,
		Severity:    SeverityInfo,
		WindowStart: a.DistillAt,
		WindowEnd:   a.DistillAt + span,
		Summary: fmt.Sprintf("%s 起 %d 分钟平均 %.0f RPM，非流式 %.0f%%（平时 %.0f%%），平均每次输入 %.0f token（平时 %.0f）",
			time.Unix(a.DistillAt, 0).In(cfg.Location).Format("15:04"), span/60, a.DistillRPM,
			a.DistillStreamless*100, a.BaselineStreamless*100, a.DistillAvgPrompt, a.BaselineAvgPrompt),
		Evidence: map[string]any{
			"distill_rpm":         a.DistillRPM,
			"streamless_share":    a.DistillStreamless,
			"baseline_streamless": a.BaselineStreamless,
			"avg_prompt_tokens":   a.DistillAvgPrompt,
			"baseline_avg_prompt": a.BaselineAvgPrompt,
			"distill_windows":     a.DistillWindows,
		},
		DedupeKey: dedupeKey(RuleDistillLike, user.ID, tf.dateKey, SeverityInfo),
	}
}

func detectModelShift(cfg Config, tf timeFrame, user User, s *userStats) (Finding, bool) {
	baseTotal := sumMap(s.modelBase)
	recent := sumMap(s.modelRecent)
	if cfg.usd(baseTotal) < cfg.ModelBaselineMin || recent <= 0 {
		return Finding{}, false
	}
	var rare int64
	dominant, dominantQ := "", int64(0)
	for m, q := range s.modelRecent {
		if float64(s.modelBase[m])/float64(baseTotal) >= cfg.RareModelShare {
			continue
		}
		rare += q
		if q > dominantQ || (q == dominantQ && m < dominant) {
			dominant, dominantQ = m, q
		}
	}
	share := float64(rare) / float64(recent)
	if share < cfg.ModelShiftShare || cfg.usd(rare) < cfg.ModelShiftMinUSD {
		return Finding{}, false
	}
	baseShare := float64(s.modelBase[dominant]) / float64(baseTotal)
	shown, shownQ := dominant, int64(0)
	for raw, q := range s.rawRecent {
		if ModelFamily(raw) == dominant && (q > shownQ || (q == shownQ && raw < shown)) {
			shown, shownQ = raw, q
		}
	}
	return Finding{
		UserID:        user.ID,
		Username:      user.Username,
		Rule:          RuleModelShift,
		Severity:      SeverityInfo,
		WindowStart:   tf.recentStart,
		WindowEnd:     tf.recentEnd,
		ObservedQuota: rare,
		BaselineQuota: s.modelBase[dominant],
		Summary: fmt.Sprintf("近 %d 小时 $%.2f 中有 %.0f%% 花在平时少用的模型上，主要是 %s（%s 系列近 %d 天只占 %.1f%%）",
			cfg.RecentHours, cfg.usd(recent), share*100, shown, dominant, cfg.ModelBaselineDays, baseShare*100),
		Evidence: map[string]any{
			"recent_usd":      round2(cfg.usd(recent)),
			"rare_share":      round2(share),
			"dominant_family": dominant,
			"dominant_model":  shown,
			"recent_models":   topModels(cfg, s.modelRecent, s.modelBase, 5),
			"baseline_models": topModels(cfg, s.modelBase, nil, 5),
		},
		DedupeKey: dedupeKey(RuleModelShift, user.ID, tf.dateKey, SeverityInfo),
	}, true
}

// detectTokenShift 今天的消耗有相当比例来自基线期没花过钱的令牌（新建或沉睡的 Key 成为主力）。
func detectTokenShift(cfg Config, tf timeFrame, user User, s *userStats, tokenCreated map[int]int64) (Finding, bool) {
	var today, fresh int64
	type tokenUse struct {
		ID      int
		Quota   int64
		Created int64
	}
	var freshTokens []tokenUse
	for id, q := range s.tokenToday {
		today += q
		if s.tokenBase[id] > 0 {
			continue
		}
		fresh += q
		freshTokens = append(freshTokens, tokenUse{ID: id, Quota: q, Created: tokenCreated[id]})
	}
	if today <= 0 {
		return Finding{}, false
	}
	share := float64(fresh) / float64(today)
	if share < cfg.TokenShiftShare || cfg.usd(fresh) < cfg.TokenShiftMinUSD {
		return Finding{}, false
	}
	sort.Slice(freshTokens, func(i, j int) bool {
		if freshTokens[i].Quota != freshTokens[j].Quota {
			return freshTokens[i].Quota > freshTokens[j].Quota
		}
		return freshTokens[i].ID < freshTokens[j].ID
	})
	var ev []map[string]any
	newlyCreated := 0
	for _, t := range freshTokens {
		item := map[string]any{"token_id": t.ID, "usd": round2(cfg.usd(t.Quota))}
		if t.Created > 0 {
			item["created_at"] = t.Created
			if tf.recentEnd-t.Created <= 86400 {
				newlyCreated++
			}
		}
		ev = append(ev, item)
	}
	note := "基线期没用过的 Key"
	if newlyCreated > 0 {
		note = "近 24 小时新建的 Key"
	}
	return Finding{
		UserID:        user.ID,
		Username:      user.Username,
		Rule:          RuleTokenShift,
		Severity:      SeverityInfo,
		WindowStart:   tf.todayStart,
		WindowEnd:     tf.recentEnd,
		ObservedQuota: fresh,
		Summary: fmt.Sprintf("今天 $%.2f 中有 %.0f%% 来自%s（令牌 #%d 等 %d 个）",
			cfg.usd(today), share*100, note, freshTokens[0].ID, len(freshTokens)),
		Evidence: map[string]any{
			"today_usd":   round2(cfg.usd(today)),
			"fresh_share": round2(share),
			"tokens":      ev,
		},
		DedupeKey: dedupeKey(RuleTokenShift, user.ID, tf.dateKey, SeverityInfo),
	}, true
}

// detectColdStart 基线期活跃天数不足的新号 / 沉睡号今天开始消耗。
func detectColdStart(cfg Config, tf timeFrame, user User, s *userStats) (Finding, bool) {
	today := s.sum(tf.todayStart, tf.recentEnd)
	usd := cfg.usd(today)
	if usd < cfg.ColdStartMinUSD {
		return Finding{}, false
	}
	who := fmt.Sprintf("过去 %d 天只有 %d 天有消耗", cfg.BaselineDays, len(s.activeDays))
	if user.CreatedAt > 0 && tf.recentEnd-user.CreatedAt < int64(cfg.BaselineDays)*86400 {
		who = fmt.Sprintf("账号创建于 %s", time.Unix(user.CreatedAt, 0).In(cfg.Location).Format("01-02 15:04"))
	}
	return Finding{
		UserID:        user.ID,
		Username:      user.Username,
		Rule:          RuleColdStart,
		Severity:      SeverityInfo,
		WindowStart:   tf.todayStart,
		WindowEnd:     tf.recentEnd,
		ObservedQuota: today,
		Summary:       fmt.Sprintf("%s，今天截至 %s 已消耗 $%.2f", who, tf.clock, usd),
		Evidence: map[string]any{
			"today_usd":   round2(usd),
			"active_days": len(s.activeDays),
			"created_at":  user.CreatedAt,
			"models":      topModels(cfg, s.modelToday, nil, 5),
		},
		// 新号前几天每天都会满足条件，按周去重：同一个号一周只记一次
		DedupeKey: dedupeKey(RuleColdStart, user.ID, tf.weekKey, SeverityInfo),
	}, true
}

// topModels 按金额取前 n 个模型；base 不为空时附上该模型在基线里的占比。
func topModels(cfg Config, m map[string]int64, base map[string]int64, n int) []map[string]any {
	type kv struct {
		k string
		v int64
	}
	total := sumMap(m)
	baseTotal := sumMap(base)
	list := make([]kv, 0, len(m))
	for k, v := range m {
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].v != list[j].v {
			return list[i].v > list[j].v
		}
		return list[i].k < list[j].k
	})
	if len(list) > n {
		list = list[:n]
	}
	out := make([]map[string]any, 0, len(list))
	for _, e := range list {
		item := map[string]any{"model": e.k, "usd": round2(cfg.usd(e.v))}
		if total > 0 {
			item["share"] = round2(float64(e.v) / float64(total))
		}
		if base != nil && baseTotal > 0 {
			item["baseline_share"] = round2(float64(base[e.k]) / float64(baseTotal))
		}
		out = append(out, item)
	}
	return out
}

func sumMap[K comparable](m map[K]int64) int64 {
	var t int64
	for _, v := range m {
		t += v
	}
	return t
}

func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	s := append([]float64(nil), values...)
	sort.Float64s(s)
	mid := len(s) / 2
	if len(s)%2 == 1 {
		return s[mid]
	}
	return (s[mid-1] + s[mid]) / 2
}

func mad(values []float64, med float64) float64 {
	dev := make([]float64, len(values))
	for i, v := range values {
		dev[i] = math.Abs(v - med)
	}
	return median(dev)
}

func maxOf(values []float64) float64 {
	m := 0.0
	for _, v := range values {
		if v > m {
			m = v
		}
	}
	return m
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
