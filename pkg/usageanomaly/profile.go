package usageanomaly

import (
	"sort"
	"strconv"
	"time"
)

// 看板用的用户用量画像，口径与检测引擎一致：北京时间按天切、工作日 / 周末分开比、模型按系列合并。

// DailyQuota 某一天的消耗。
type DailyQuota struct {
	Date    string `json:"date"` // YYYY-MM-DD
	Quota   int64  `json:"quota"`
	Weekend bool   `json:"weekend"`
}

// ShareEntry 某个模型（系列）或令牌在一段时间里的金额与占比。
type ShareEntry struct {
	Name  string  `json:"name"`
	Quota int64   `json:"quota"`
	Share float64 `json:"share"`
}

// UserSummary 用户用量表的一行。
type UserSummary struct {
	UserID        int          `json:"user_id"`
	Username      string       `json:"username"`
	Role          int          `json:"role"`
	CreatedAt     int64        `json:"created_at"`
	ActiveDays    int          `json:"active_days"`      // 基线期内有消耗的天数
	BaselineReady bool         `json:"baseline_ready"`   // 活跃天数够，偏离才有意义
	DayType       string       `json:"day_type"`         // weekday / weekend / all：拿来比的是哪类日子
	Last7         []DailyQuota `json:"last7"`            // 6 天前 → 今天
	Today         int64        `json:"today"`            // 今天截至此刻
	UsualDay      int64        `json:"usual_day"`        // 平时同类日一整天（中位）
	UsualDayMax   int64        `json:"usual_day_max"`    // 平时同类日一整天（最高）
	UsualSoFar    int64        `json:"usual_so_far"`     // 平时同类日截至同一时刻（中位）
	UsualMaxSoFar int64        `json:"usual_max_so_far"` // 平时同类日截至同一时刻（最高）：自己的正常波动上限
	ExcessOverMax int64        `json:"excess_over_max"`  // 今天比 UsualMaxSoFar 多出多少，可为负
	// DeviationLevel none / notice（多出 ≥ DeviationNoticeUSD）/ high（≥ VolumeMinExcessUSD）。
	// 新号 / 沉睡号没有基线，按今天的总额判。
	DeviationLevel string           `json:"deviation_level"`
	Activity       *ActivitySummary `json:"activity,omitempty"`
	TodayFamilies  []ShareEntry     `json:"today_families"`
	UsualFamilies  []ShareEntry     `json:"usual_families"` // 近 ModelBaselineDays 天
	NewFamilies    []string         `json:"new_families"`   // 今天有份量、平时几乎不用的系列
}

// Overview 用量监测主页的全站数据。
type Overview struct {
	GeneratedAt     int64         `json:"generated_at"`
	DayType         string        `json:"day_type"`
	TodayTotal      int64         `json:"today_total"`
	UsualSoFarTotal int64         `json:"usual_so_far_total"` // 全站平时同类日截至同一时刻（中位）
	ActiveToday     int           `json:"active_today"`
	DeviatingUsers  int           `json:"deviating_users"` // 偏离标黄 / 标红或 RPM 暴涨的用户数
	Users           []UserSummary `json:"users"`
}

// WeekdayQuota 某个星期几的平时消耗。
type WeekdayQuota struct {
	Weekday int   `json:"weekday"` // 1 = 周一 … 7 = 周日
	Median  int64 `json:"median"`
	Max     int64 `json:"max"`
	Today   bool  `json:"today"`
}

// HourQuota 一天中某个小时的消耗。
type HourQuota struct {
	Hour  int   `json:"hour"`
	Usual int64 `json:"usual"` // 平时同类日该小时的平均值
	Today int64 `json:"today"`
}

// FamilyCompare 某个模型系列平时与今天的占比对比。
type FamilyCompare struct {
	Family     string  `json:"family"`
	BaseQuota  int64   `json:"base_quota"`
	BaseShare  float64 `json:"base_share"`
	TodayQuota int64   `json:"today_quota"`
	TodayShare float64 `json:"today_share"`
	New        bool    `json:"new"`
}

// TokenUsage 某个令牌在基线期与今天的消耗。
type TokenUsage struct {
	TokenID    int   `json:"token_id"`
	BaseQuota  int64 `json:"base_quota"` // 基线期（BaselineDays 天）
	TodayQuota int64 `json:"today_quota"`
	New        bool  `json:"new"` // 基线期没用过、今天在花钱
}

// Profile 单个用户的使用习惯画像。
type Profile struct {
	Summary      UserSummary     `json:"summary"`
	Weekdays     []WeekdayQuota  `json:"weekdays"`
	Hours        []HourQuota     `json:"hours"`
	Families     []FamilyCompare `json:"families"`
	TodayModels  []ShareEntry    `json:"today_models"` // 今天按具体模型名
	Daily        []DailyQuota    `json:"daily"`        // BaselineDays 天前 → 今天
	UsualWorkday int64           `json:"usual_workday"`
	UsualWeekend int64           `json:"usual_weekend"`
	Tokens       []TokenUsage    `json:"tokens"`
}

// BuildOverview 生成全站用户用量表。rows 需覆盖 [今天 0 点 - BaselineDays 天, now]，按令牌汇总与否都行。
// include 里的用户即使近 7 天没消耗也列出来（比如有待处理预警）。activity 是 SummarizeActivity 的结果，可为空。
func BuildOverview(now time.Time, cfg Config, users map[int]User, rows []Usage, include map[int]bool, activity map[int]ActivitySummary) Overview {
	tf := newTimeFrame(now, cfg)
	stats, _ := collectStats(tf, rows)
	site := newUserStats()
	for _, s := range stats {
		for h, q := range s.hourly {
			site.hourly[h] += q
		}
	}
	siteDays, dayType := usualDays(cfg, tf, site)
	elapsed := tf.recentEnd - tf.todayStart
	out := Overview{
		GeneratedAt:     now.Unix(),
		DayType:         dayType,
		TodayTotal:      site.sum(tf.todayStart, tf.recentEnd),
		UsualSoFarTotal: int64(median(daySums(site, siteDays, elapsed))),
	}
	last7Start := tf.todayStart - 6*86400
	for uid, s := range stats {
		if !include[uid] && s.sum(last7Start, tf.recentEnd) <= 0 {
			continue
		}
		out.Users = append(out.Users, summarize(cfg, tf, userOrPlaceholder(users, uid), s, activityOf(activity, uid)))
	}
	for uid := range include {
		if stats[uid] == nil {
			out.Users = append(out.Users, summarize(cfg, tf, userOrPlaceholder(users, uid), newUserStats(), activityOf(activity, uid)))
		}
	}
	for _, u := range out.Users {
		if u.Today > 0 {
			out.ActiveToday++
		}
		if u.DeviationLevel != "none" || (u.Activity != nil && u.Activity.RPMSpike) {
			out.DeviatingUsers++
		}
	}
	sort.Slice(out.Users, func(i, j int) bool {
		a, b := out.Users[i], out.Users[j]
		if ra, rb := deviationRank(a), deviationRank(b); ra != rb {
			return ra > rb
		}
		if a.ExcessOverMax != b.ExcessOverMax {
			return a.ExcessOverMax > b.ExcessOverMax
		}
		if a.Today != b.Today {
			return a.Today > b.Today
		}
		return a.UserID < b.UserID
	})
	return out
}

// BuildProfile 生成单个用户的使用习惯画像。rows 只需包含该用户，且要按令牌汇总；activity 可为 nil。
func BuildProfile(now time.Time, cfg Config, user User, rows []Usage, activity *ActivitySummary) Profile {
	tf := newTimeFrame(now, cfg)
	stats, _ := collectStats(tf, rows)
	s := stats[user.ID]
	if s == nil {
		s = newUserStats()
	}
	p := Profile{Summary: summarize(cfg, tf, user, s, activity)}

	// 每周哪几天：基线期里每个星期几各有 4 天左右，取中位和最高
	byWeekday := map[int][]float64{}
	var workdays, weekends []float64
	for d := 1; d <= cfg.BaselineDays; d++ {
		start := tf.todayStart - int64(d)*86400
		v := float64(s.sum(start, start+86400))
		wd := time.Unix(start, 0).In(cfg.Location).Weekday()
		byWeekday[isoWeekday(wd)] = append(byWeekday[isoWeekday(wd)], v)
		if isWeekend(wd) {
			weekends = append(weekends, v)
		} else {
			workdays = append(workdays, v)
		}
	}
	todayWD := isoWeekday(time.Unix(tf.todayStart, 0).In(cfg.Location).Weekday())
	for wd := 1; wd <= 7; wd++ {
		p.Weekdays = append(p.Weekdays, WeekdayQuota{
			Weekday: wd,
			Median:  int64(median(byWeekday[wd])),
			Max:     int64(maxOf(byWeekday[wd])),
			Today:   wd == todayWD,
		})
	}
	p.UsualWorkday = int64(median(workdays))
	p.UsualWeekend = int64(median(weekends))

	// 一天中几点在用：平时同类日每小时平均 vs 今天
	days, _ := usualDays(cfg, tf, s)
	for h := 0; h < 24; h++ {
		var total int64
		for _, start := range days {
			total += s.hourly[start+int64(h)*3600]
		}
		slot := HourQuota{Hour: h, Today: s.hourly[tf.todayStart+int64(h)*3600]}
		if len(days) > 0 {
			slot.Usual = total / int64(len(days))
		}
		p.Hours = append(p.Hours, slot)
	}

	p.Families = compareFamilies(cfg, s)
	p.TodayModels = shares(s.rawToday, 5)

	for d := cfg.BaselineDays; d >= 0; d-- {
		start := tf.todayStart - int64(d)*86400
		p.Daily = append(p.Daily, dayQuota(cfg, s, start, tf.recentEnd))
	}

	tokenIDs := map[int]bool{}
	for id := range s.tokenBase {
		tokenIDs[id] = true
	}
	for id := range s.tokenToday {
		tokenIDs[id] = true
	}
	for id := range tokenIDs {
		base, today := s.tokenBase[id], s.tokenToday[id]
		p.Tokens = append(p.Tokens, TokenUsage{TokenID: id, BaseQuota: base, TodayQuota: today, New: base == 0 && today > 0})
	}
	sort.Slice(p.Tokens, func(i, j int) bool {
		a, b := p.Tokens[i], p.Tokens[j]
		if a.TodayQuota != b.TodayQuota {
			return a.TodayQuota > b.TodayQuota
		}
		if a.BaseQuota != b.BaseQuota {
			return a.BaseQuota > b.BaseQuota
		}
		return a.TokenID < b.TokenID
	})
	return p
}

func summarize(cfg Config, tf timeFrame, user User, s *userStats, activity *ActivitySummary) UserSummary {
	days, dayType := usualDays(cfg, tf, s)
	full := daySums(s, days, 86400)
	soFar := daySums(s, days, tf.recentEnd-tf.todayStart)
	u := UserSummary{
		UserID:        user.ID,
		Username:      user.Username,
		Role:          user.Role,
		CreatedAt:     user.CreatedAt,
		ActiveDays:    len(s.activeDays),
		BaselineReady: len(s.activeDays) >= cfg.MinBaselineActiveDays,
		DayType:       dayType,
		Today:         s.sum(tf.todayStart, tf.recentEnd),
		UsualDay:      int64(median(full)),
		UsualDayMax:   int64(maxOf(full)),
		UsualSoFar:    int64(median(soFar)),
		UsualMaxSoFar: int64(maxOf(soFar)),
		TodayFamilies: shares(s.modelToday, 3),
		UsualFamilies: shares(s.modelBase, 3),
		NewFamilies:   []string{},
		Activity:      activity,
	}
	for d := 6; d >= 0; d-- {
		start := tf.todayStart - int64(d)*86400
		u.Last7 = append(u.Last7, dayQuota(cfg, s, start, tf.recentEnd))
	}
	u.ExcessOverMax = u.Today - u.UsualMaxSoFar
	if !u.BaselineReady {
		u.ExcessOverMax = u.Today
	}
	u.DeviationLevel = "none"
	switch {
	case u.ExcessOverMax >= cfg.quota(cfg.VolumeMinExcessUSD):
		u.DeviationLevel = "high"
	case u.ExcessOverMax >= cfg.quota(cfg.DeviationNoticeUSD):
		u.DeviationLevel = "notice"
	}
	for _, f := range compareFamilies(cfg, s) {
		if f.New {
			u.NewFamilies = append(u.NewFamilies, f.Family)
		}
	}
	return u
}

// usualDays 拿来当「平时」的日子：与今天同类（工作日 / 周末）的基线日；同类日有消耗的不足 3 天就用全部基线日。
// 与 detectDailySpike 同口径。
func usualDays(cfg Config, tf timeFrame, s *userStats) ([]int64, string) {
	var same, all []int64
	sameActive := 0
	for d := 1; d <= cfg.BaselineDays; d++ {
		start := tf.todayStart - int64(d)*86400
		all = append(all, start)
		if isWeekend(time.Unix(start, 0).In(cfg.Location).Weekday()) == tf.todayWeekend {
			same = append(same, start)
			if s.sum(start, start+86400) > 0 {
				sameActive++
			}
		}
	}
	if sameActive < 3 {
		return all, "all"
	}
	if tf.todayWeekend {
		return same, "weekend"
	}
	return same, "weekday"
}

// daySums 每个日子从 0 点起 length 秒内的消耗。
func daySums(s *userStats, days []int64, length int64) []float64 {
	out := make([]float64, 0, len(days))
	for _, start := range days {
		out = append(out, float64(s.sum(start, start+length)))
	}
	return out
}

func dayQuota(cfg Config, s *userStats, start, limit int64) DailyQuota {
	end := min(start+86400, limit)
	local := time.Unix(start, 0).In(cfg.Location)
	return DailyQuota{Date: local.Format("2006-01-02"), Quota: s.sum(start, end), Weekend: isWeekend(local.Weekday())}
}

// compareFamilies 平时与今天的模型系列占比，按两者较大的占比排序，最多 8 个。
// 「新」= 今天占比 ≥ 10%、平时占比 < RareModelShare，且平时有足够的模型基线。
func compareFamilies(cfg Config, s *userStats) []FamilyCompare {
	baseTotal, todayTotal := sumMap(s.modelBase), sumMap(s.modelToday)
	names := map[string]bool{}
	for k := range s.modelBase {
		names[k] = true
	}
	for k := range s.modelToday {
		names[k] = true
	}
	out := make([]FamilyCompare, 0, len(names))
	for name := range names {
		f := FamilyCompare{Family: name, BaseQuota: s.modelBase[name], TodayQuota: s.modelToday[name]}
		if baseTotal > 0 {
			f.BaseShare = round2(float64(f.BaseQuota) / float64(baseTotal))
		}
		if todayTotal > 0 {
			f.TodayShare = round2(float64(f.TodayQuota) / float64(todayTotal))
		}
		f.New = baseTotal >= cfg.quota(cfg.ModelBaselineMin) &&
			f.TodayShare >= 0.1 && float64(f.BaseQuota) < cfg.RareModelShare*float64(baseTotal)
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := max(out[i].BaseShare, out[i].TodayShare), max(out[j].BaseShare, out[j].TodayShare)
		if a != b {
			return a > b
		}
		return out[i].Family < out[j].Family
	})
	if len(out) > 8 {
		out = out[:8]
	}
	return out
}

func shares(m map[string]int64, n int) []ShareEntry {
	total := sumMap(m)
	out := make([]ShareEntry, 0, len(m))
	for k, v := range m {
		if v <= 0 {
			continue
		}
		e := ShareEntry{Name: k, Quota: v}
		if total > 0 {
			e.Share = round2(float64(v) / float64(total))
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Quota != out[j].Quota {
			return out[i].Quota > out[j].Quota
		}
		return out[i].Name < out[j].Name
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

func activityOf(activity map[int]ActivitySummary, uid int) *ActivitySummary {
	if a, ok := activity[uid]; ok {
		return &a
	}
	return nil
}

func deviationRank(u UserSummary) int {
	rank := map[string]int{"high": 4, "notice": 2}[u.DeviationLevel]
	if u.Activity != nil && u.Activity.RPMSpike {
		rank++
	}
	return rank
}

func userOrPlaceholder(users map[int]User, uid int) User {
	if u, ok := users[uid]; ok && u.ID != 0 {
		return u
	}
	return User{ID: uid, Username: "#" + strconv.Itoa(uid)}
}

func isoWeekday(d time.Weekday) int {
	if d == time.Sunday {
		return 7
	}
	return int(d)
}
