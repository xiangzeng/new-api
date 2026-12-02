package usageanomaly

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// 用量类规则（每个用户只和自己的历史比）：
//
//   - daily_spike  今天截至此刻的累计，对比基线期同类日（工作日 / 周末）的全天总额：
//     要同时高于「中位数 + K × 稳健标准差」「中位数 × 倍数」「基线最大值 × 倍数」，且超出金额够大。
//     也就是今天还没过完就已经花得比平时任何一整天都多。短时爆发交给 window_spike。
//   - window_spike 近 RecentHours 小时的消耗，对比基线期每天同时段（前后各错开 2 小时）的窗口：
//     高于其中最大值 × 倍数，且超出中位数的金额够大。半夜突然开刷会落在这里。
//   - model_shift  近期窗口里花在「基线占比 < RareModelShare 的模型系列」上的比例。被盗后改调别的模型会落在这里。
//     按系列比（claude-opus-4-6 / claude-opus-5-5 都算 claude-opus），版本升级不算突变；
//     主导系列在全站基线里占比 < GlobalNewModelShare（新上线的系列）时降为 info。
//   - token_shift  近期窗口里花在「基线期没花过钱的令牌」上的比例。新建 / 沉睡的 Key 突然成为主力会落在这里。
//   - cold_start   基线期有消耗的天数不足（新号 / 沉睡号），今天消耗超过绝对阈值。
//
// 所有金额阈值都同时有绝对下限，避免小用户的正常波动触发。
// 同一个用户同时有「结构变化」（model_shift / token_shift）和「用量突增」时，结构变化升为 critical。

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
// tokenCreated 是令牌创建时间（可为空），只用于证据展示。
func Detect(now time.Time, cfg Config, users map[int]User, tokenCreated map[int]int64, rows []Usage) []Finding {
	tf := newTimeFrame(now, cfg)
	stats, globalModelBase := collectStats(tf, rows)

	var findings []Finding
	globalBaseTotal := sumMap(globalModelBase)
	userIDs := make([]int, 0, len(stats))
	for uid := range stats {
		userIDs = append(userIDs, uid)
	}
	sort.Ints(userIDs)

	for _, uid := range userIDs {
		s := stats[uid]
		user := users[uid]
		if user.ID == 0 {
			user = User{ID: uid, Username: fmt.Sprintf("#%d", uid)}
		}
		var userFindings []Finding
		if len(s.activeDays) < cfg.MinBaselineActiveDays {
			if f, ok := detectColdStart(cfg, tf, user, s); ok {
				userFindings = append(userFindings, f)
			}
			findings = append(findings, userFindings...)
			continue
		}
		spiked := false
		if f, ok := detectDailySpike(cfg, tf, user, s); ok {
			userFindings = append(userFindings, f)
			spiked = true
		}
		if f, ok := detectWindowSpike(cfg, tf, user, s); ok {
			userFindings = append(userFindings, f)
			spiked = true
		}
		var shifts []Finding
		if f, model, ok := detectModelShift(cfg, tf, user, s); ok {
			globalShare := 0.0
			if globalBaseTotal > 0 {
				globalShare = float64(globalModelBase[model]) / float64(globalBaseTotal)
			}
			f.Evidence["global_baseline_share"] = round2(globalShare)
			if globalShare < cfg.GlobalNewModelShare {
				f.Severity = SeverityInfo
				f.Summary += "（该系列在全站也是新近才有人用，可能是新模型上线）"
				f.DedupeKey = dedupeKey(f.Rule, uid, tf.dateKey, f.Severity)
			}
			shifts = append(shifts, f)
		}
		if f, ok := detectTokenShift(cfg, tf, user, s, tokenCreated); ok {
			shifts = append(shifts, f)
		}
		for _, f := range shifts {
			if spiked && f.Severity == SeverityWarn {
				f.Severity = SeverityCritical
				f.Summary += "；同时用量突增"
				f.DedupeKey = dedupeKey(f.Rule, uid, tf.dateKey, f.Severity)
			}
			userFindings = append(userFindings, f)
		}
		findings = append(findings, userFindings...)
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

func dedupeKey(rule Rule, userID int, dateKey string, sev Severity) string {
	return fmt.Sprintf("%s:%d:%s:%s", rule, userID, dateKey, sev)
}

func detectDailySpike(cfg Config, tf timeFrame, user User, s *userStats) (Finding, bool) {
	today := s.sum(tf.todayStart, tf.recentEnd)
	if today <= 0 {
		return Finding{}, false
	}
	var same, all []float64
	sameActive := 0
	for d := 1; d <= cfg.BaselineDays; d++ {
		dayStart := tf.todayStart - int64(d)*86400
		v := float64(s.sum(dayStart, dayStart+86400))
		all = append(all, v)
		if isWeekend(time.Unix(dayStart, 0).In(cfg.Location).Weekday()) == tf.todayWeekend {
			same = append(same, v)
			if v > 0 {
				sameActive++
			}
		}
	}
	values, dayType := same, "工作日"
	if tf.todayWeekend {
		dayType = "周末"
	}
	if sameActive < 3 {
		values, dayType = all, "每天"
	}
	med := median(values)
	sigma := math.Max(1.4826*mad(values, med), 0.25*med)
	maxV := maxOf(values)
	cur := float64(today)
	excess := cur - med
	if cur <= med+cfg.DailySigmaK*sigma || cur < med*cfg.DailyMinRatio || cur <= maxV*cfg.DailyAboveMaxRatio || excess < float64(cfg.quota(cfg.DailyMinExcessUSD)) {
		return Finding{}, false
	}
	sev := SeverityWarn
	if excess >= float64(cfg.quota(cfg.CriticalMinUSD)) && cur >= cfg.CriticalMultiplier*math.Max(maxV, med) {
		sev = SeverityCritical
	}
	return Finding{
		UserID:        user.ID,
		Username:      user.Username,
		Rule:          RuleDailySpike,
		Severity:      sev,
		WindowStart:   tf.todayStart,
		WindowEnd:     tf.recentEnd,
		ObservedQuota: today,
		BaselineQuota: int64(med),
		Summary: fmt.Sprintf("今天截至 %s 已消耗 $%.2f，超过平时%s一整天（中位 $%.2f、最高 $%.2f）",
			tf.clock, cfg.usd(today), dayType, cfg.usd(int64(med)), cfg.usd(int64(maxV))),
		Evidence: map[string]any{
			"today_usd":   round2(cfg.usd(today)),
			"median_usd":  round2(cfg.usd(int64(med))),
			"max_usd":     round2(cfg.usd(int64(maxV))),
			"sigma_usd":   round2(cfg.usd(int64(sigma))),
			"day_type":    dayType,
			"active_days": len(s.activeDays),
			"models":      topModels(cfg, s.modelToday, nil, 5),
		},
		DedupeKey: dedupeKey(RuleDailySpike, user.ID, tf.dateKey, sev),
	}, true
}

func detectWindowSpike(cfg Config, tf timeFrame, user User, s *userStats) (Finding, bool) {
	recent := s.sum(tf.recentStart, tf.recentEnd)
	if recent <= 0 {
		return Finding{}, false
	}
	span := int64(cfg.RecentHours) * 3600
	var hist []float64
	for d := 1; d <= cfg.BaselineDays; d++ {
		for shift := int64(-2); shift <= 2; shift++ {
			end := tf.recentEnd - int64(d)*86400 + shift*3600
			start := end - span
			if start < tf.baseStart || end > tf.todayStart {
				continue
			}
			hist = append(hist, float64(s.sum(start, end)))
		}
	}
	maxH := maxOf(hist)
	medH := median(hist)
	cur := float64(recent)
	excess := cur - medH
	if cur <= maxH*cfg.WindowRatioVsMax || excess < float64(cfg.quota(cfg.WindowMinExcessUSD)) {
		return Finding{}, false
	}
	sev := SeverityWarn
	if cur >= cfg.CriticalMultiplier*maxH && excess >= float64(cfg.quota(cfg.CriticalMinUSD)) {
		sev = SeverityCritical
	}
	return Finding{
		UserID:        user.ID,
		Username:      user.Username,
		Rule:          RuleWindowSpike,
		Severity:      sev,
		WindowStart:   tf.recentStart,
		WindowEnd:     tf.recentEnd,
		ObservedQuota: recent,
		BaselineQuota: int64(maxH),
		Summary: fmt.Sprintf("近 %d 小时消耗 $%.2f，过去 %d 天同时段最高 $%.2f、中位 $%.2f",
			cfg.RecentHours, cfg.usd(recent), cfg.BaselineDays, cfg.usd(int64(maxH)), cfg.usd(int64(medH))),
		Evidence: map[string]any{
			"recent_usd":   round2(cfg.usd(recent)),
			"hist_max_usd": round2(cfg.usd(int64(maxH))),
			"hist_med_usd": round2(cfg.usd(int64(medH))),
			"models":       topModels(cfg, s.modelRecent, nil, 5),
		},
		DedupeKey: dedupeKey(RuleWindowSpike, user.ID, tf.dateKey, sev),
	}, true
}

func detectModelShift(cfg Config, tf timeFrame, user User, s *userStats) (Finding, string, bool) {
	baseTotal := sumMap(s.modelBase)
	recent := sumMap(s.modelRecent)
	if cfg.usd(baseTotal) < cfg.ModelBaselineMin || recent <= 0 {
		return Finding{}, "", false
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
		return Finding{}, "", false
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
		Severity:      SeverityWarn,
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
		DedupeKey: dedupeKey(RuleModelShift, user.ID, tf.dateKey, SeverityWarn),
	}, dominant, true
}

func detectTokenShift(cfg Config, tf timeFrame, user User, s *userStats, tokenCreated map[int]int64) (Finding, bool) {
	recent := int64(0)
	var fresh int64
	type tokenUse struct {
		ID      int
		Quota   int64
		Created int64
	}
	var freshTokens []tokenUse
	for id, q := range s.tokenRecent {
		recent += q
		if s.tokenBase[id] > 0 {
			continue
		}
		fresh += q
		freshTokens = append(freshTokens, tokenUse{ID: id, Quota: q, Created: tokenCreated[id]})
	}
	if recent <= 0 {
		return Finding{}, false
	}
	share := float64(fresh) / float64(recent)
	if share < cfg.TokenShiftShare || cfg.usd(fresh) < cfg.TokenShiftMinUSD {
		return Finding{}, false
	}
	sort.Slice(freshTokens, func(i, j int) bool { return freshTokens[i].Quota > freshTokens[j].Quota })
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
		note = "24 小时内新建的 Key"
	}
	return Finding{
		UserID:        user.ID,
		Username:      user.Username,
		Rule:          RuleTokenShift,
		Severity:      SeverityWarn,
		WindowStart:   tf.recentStart,
		WindowEnd:     tf.recentEnd,
		ObservedQuota: fresh,
		Summary: fmt.Sprintf("近 %d 小时 $%.2f 中有 %.0f%% 来自%s（令牌 #%d 等 %d 个）",
			cfg.RecentHours, cfg.usd(recent), share*100, note, freshTokens[0].ID, len(freshTokens)),
		Evidence: map[string]any{
			"recent_usd":  round2(cfg.usd(recent)),
			"fresh_share": round2(share),
			"tokens":      ev,
		},
		DedupeKey: dedupeKey(RuleTokenShift, user.ID, tf.dateKey, SeverityWarn),
	}, true
}

func detectColdStart(cfg Config, tf timeFrame, user User, s *userStats) (Finding, bool) {
	today := s.sum(tf.todayStart, tf.recentEnd)
	usd := cfg.usd(today)
	if usd < cfg.ColdStartWarnUSD {
		return Finding{}, false
	}
	sev := SeverityWarn
	if usd >= cfg.ColdStartCriticalUSD {
		sev = SeverityCritical
	}
	who := fmt.Sprintf("过去 %d 天只有 %d 天有消耗", cfg.BaselineDays, len(s.activeDays))
	if user.CreatedAt > 0 && tf.recentEnd-user.CreatedAt < int64(cfg.BaselineDays)*86400 {
		who = fmt.Sprintf("账号创建于 %s", time.Unix(user.CreatedAt, 0).In(cfg.Location).Format("01-02 15:04"))
	}
	return Finding{
		UserID:        user.ID,
		Username:      user.Username,
		Rule:          RuleColdStart,
		Severity:      sev,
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
		// 新号前几天每天都会满足条件，按周去重：同一个号一周只报一次（升级为 critical 时再报一次）
		DedupeKey: dedupeKey(RuleColdStart, user.ID, tf.weekKey, sev),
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
