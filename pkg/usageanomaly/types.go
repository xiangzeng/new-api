// Package usageanomaly 用量异常（防盗刷）检测的纯算法部分。
//
// 只依赖标准库：输入是按小时聚合的用量与审计事件，输出是异常发现（Finding），
// 不读库、不发通知，便于单测和用历史数据回放。读库、去重落库、推送由 service 层负责。
package usageanomaly

import "time"

// Usage 一条小时用量。同一用户 / 模型 / 令牌 / 小时可以出现多行，检测时会累加。
type Usage struct {
	UserID  int
	Model   string
	TokenID int
	Hour    int64 // 整点 Unix 秒
	Quota   int64
	Count   int64
}

// User 用户元信息。
type User struct {
	ID        int
	Username  string
	Role      int
	CreatedAt int64
}

type Severity string

const (
	SeverityInfo     Severity = "info"
	SeverityWarn     Severity = "warn"
	SeverityCritical Severity = "critical"
)

// SeverityRank 严重度排序，越大越严重。
func SeverityRank(s Severity) int {
	switch s {
	case SeverityCritical:
		return 3
	case SeverityWarn:
		return 2
	case SeverityInfo:
		return 1
	}
	return 0
}

type Rule string

const (
	RuleDailySpike  Rule = "daily_spike"
	RuleWindowSpike Rule = "window_spike"
	RuleModelShift  Rule = "model_shift"
	RuleTokenShift  Rule = "token_shift"
	RuleColdStart   Rule = "cold_start"
	RuleAdminOp     Rule = "admin_op"
	RuleNewIPLogin  Rule = "new_ip_login"
	RuleKeyView     Rule = "key_view_after_new_ip"
)

// Finding 一条异常发现。
type Finding struct {
	UserID        int
	Username      string
	Rule          Rule
	Severity      Severity
	WindowStart   int64
	WindowEnd     int64
	ObservedQuota int64
	BaselineQuota int64
	Summary       string
	Evidence      map[string]any
	// DedupeKey 同一个 key 只落库、只推送一次。
	DedupeKey string
}

// Config 检测阈值。金额阈值以美元计，内部按 QuotaPerUSD 换算。
type Config struct {
	Location    *time.Location
	QuotaPerUSD float64

	BaselineDays          int // 用量基线天数（不含今天）
	ModelBaselineDays     int // 模型占比基线天数
	RecentHours           int // 近期窗口小时数（含当前未满的小时）
	MinBaselineActiveDays int // 基线期内有消耗的天数低于此值视为冷启动

	DailySigmaK        float64 // 当日累计 > 基线全天中位数 + K × 稳健标准差
	DailyMinRatio      float64 // 且 ≥ 中位数 × 该倍数
	DailyAboveMaxRatio float64 // 且 > 基线期同时刻最大值 × 该倍数
	DailyMinExcessUSD  float64 // 且超出中位数的金额 ≥ 该值

	WindowRatioVsMax   float64 // 近期窗口 > 基线同时段窗口最大值 × 该倍数
	WindowMinExcessUSD float64 // 且超出基线同时段中位数的金额 ≥ 该值

	RareModelShare   float64 // 基线占比低于此值的模型系列视为「不常用」
	ModelShiftShare  float64 // 近期窗口花在不常用模型上的比例 ≥ 该值
	ModelShiftMinUSD float64 // 且不常用模型的金额 ≥ 该值
	ModelBaselineMin float64 // 模型基线总额低于该值（美元）时不判模型突变
	// 主导系列在全站模型基线里占比低于此值视为新上线的系列，降为 info
	GlobalNewModelShare float64

	TokenShiftShare  float64 // 近期窗口花在基线期没用过的令牌上的比例 ≥ 该值
	TokenShiftMinUSD float64 // 且金额 ≥ 该值

	ColdStartWarnUSD     float64 // 冷启动用户当日消耗 ≥ 该值报 warn
	ColdStartCriticalUSD float64 // ≥ 该值报 critical

	// 纯用量突增：≥ 基线最高值 × 该倍数且超出 ≥ CriticalMinUSD 才升 critical。
	// 本站客户多是二次分发的中转站，单看用量大起大落很正常，critical 主要留给多信号叠加和新号大额。
	CriticalMultiplier float64
	CriticalMinUSD     float64

	// 看板「偏离」：今天截至此刻 ≥ 平时同一时刻 × DeviationRatio，且多出 ≥ DeviationMinUSD。
	// 平时同一时刻不足 DeviationFloorUSD 时按它算，免得小号几块钱就显示几十倍。
	DeviationRatio    float64
	DeviationMinUSD   float64
	DeviationFloorUSD float64

	// 审计类
	KeyViewAfterLoginS  int64 // 新 IP 登录后多少秒内查看完整 Key 视为可疑
	TargetUpdateWindowS int64 // 管理员改过某用户资料后多少秒内该用户新 IP 登录升为 critical
}

// DefaultConfig 默认阈值（2026-12 按生产 07-15 起数据回放调定）。
func DefaultConfig() Config {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	return Config{
		Location:    loc,
		QuotaPerUSD: 500000,

		BaselineDays:          28,
		ModelBaselineDays:     14,
		RecentHours:           3,
		MinBaselineActiveDays: 5,

		DailySigmaK:        4,
		DailyMinRatio:      3,
		DailyAboveMaxRatio: 1.5,
		DailyMinExcessUSD:  50,

		WindowRatioVsMax:   2,
		WindowMinExcessUSD: 30,

		RareModelShare:      0.05,
		ModelShiftShare:     0.7,
		ModelShiftMinUSD:    20,
		ModelBaselineMin:    20,
		GlobalNewModelShare: 0.01,

		TokenShiftShare:  0.3,
		TokenShiftMinUSD: 30,

		ColdStartWarnUSD:     50,
		ColdStartCriticalUSD: 200,

		CriticalMultiplier: 5,
		CriticalMinUSD:     200,

		DeviationRatio:    2,
		DeviationMinUSD:   20,
		DeviationFloorUSD: 5,

		KeyViewAfterLoginS:  2 * 3600,
		TargetUpdateWindowS: 24 * 3600,
	}
}

func (c Config) usd(quota int64) float64 {
	if c.QuotaPerUSD <= 0 {
		return float64(quota)
	}
	return float64(quota) / c.QuotaPerUSD
}

func (c Config) quota(usd float64) int64 {
	return int64(usd * c.QuotaPerUSD)
}
