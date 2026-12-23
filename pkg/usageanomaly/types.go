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

// ActivityBucketSeconds 请求活动按 10 分钟分桶。
const ActivityBucketSeconds = 600

// Activity 一个用户在一个 10 分钟桶里的请求情况（来自消费日志），用来算 RPM 和请求特征。
type Activity struct {
	UserID       int
	Bucket       int64 // 桶起点 Unix 秒，ActivityBucketSeconds 的整数倍
	Count        int64
	Stream       int64 // 其中流式请求数
	PromptTokens int64
}

// IdentitySignal 「换了人在用」的迹象：账号从没见过的 IP 登录、管理员改过账号或给它加钱、
// 新 IP 登录后查看 Key、新令牌成为主力、新号 / 沉睡号开始消耗。
type IdentitySignal struct {
	UserID  int
	Kind    string
	At      int64
	Summary string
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
	RuleRPMSpike    Rule = "rpm_spike"
	RuleDistillLike  Rule = "distill_like"
	RuleAntiDistill  Rule = "anti_distill"
	RuleRequestGuard Rule = "request_guard"
	// RuleTakeover 用量异常（多花 / RPM 暴涨）与换人迹象同时出现，疑似账号或 Key 被盗用。
	RuleTakeover Rule = "takeover"
	// RuleConfigChange 有人改了监测规则。固定 critical、必推，不受任何配置影响：
	// 防的就是管理员账号被盗后先把报警调松再动手。
	RuleConfigChange Rule = "config_change"
)

// ActionConfigUpdate 修改监测规则时写入的审计动作。
const ActionConfigUpdate = "usage_anomaly.config_update"

// ActionRequestGuardConfigUpdate 修改请求风控初筛规则时写入的审计动作。
const ActionRequestGuardConfigUpdate = "request_guard.config_update"

// ActionRequestGuardQuickAction 复核台一键快捷处置时写入的审计动作。
const ActionRequestGuardQuickAction = "request_guard.quick_action"

// ActionLevel 一类事件怎么处理：推送（warn）、只进看板（info）、不记录。
type ActionLevel string

const (
	LevelPush      ActionLevel = "push"
	LevelDashboard ActionLevel = "dashboard"
	LevelOff       ActionLevel = "off"
)

// AdminActionPolicy 一种管理操作的处理方式。
// Identity 表示非 root 管理员对某个账号做了这件事后，这个账号再出现用量异常就算「换人迹象」。
type AdminActionPolicy struct {
	Level    ActionLevel
	Identity bool
}

// Identity 信号种类，可在配置里单独关掉。
const (
	IdentityNewToken   = "new_token"
	IdentityColdStart  = "cold_start"
	IdentityAdminEdit  = "admin_change"
	IdentityNewIPLogin = "new_ip_login"
	IdentityKeyView    = "key_view"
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
//
// 本站客户多是二次分发的中转站，用量大起大落、偶尔跑蒸馏都是他们的正常业务，单看用量会天天误报。
// 所以用量异常（多花 / RPM 暴涨 / 像蒸馏）单独出现只记 info 在看板上看；
// 和「换人迹象」同时出现才升 critical 推送。阈值按 2026-10～12 生产数据回放定。
type Config struct {
	Location    *time.Location
	QuotaPerUSD float64

	BaselineDays          int // 用量基线天数（不含今天）
	ModelBaselineDays     int // 模型占比基线天数
	RecentHours           int // 模型突变看的近期窗口小时数（含当前未满的小时）
	MinBaselineActiveDays int // 基线期内有消耗的天数低于此值视为冷启动

	// 多花：今天截至此刻，比自己平时同类日同一时刻的最高值还多出该金额。
	// 平时就忽高忽低的人，最高值自然高，正常波动不会触发。
	VolumeMinExcessUSD float64

	// RPM 暴涨：今天任意连续 RPMWindowBuckets 个 10 分钟的请求数，
	// ≥ 平时（近 ActivityBaselineDays 天）同样长度窗口请求数的 RPMBaselinePercentile 分位 × RPMSpikeRatio，
	// 且平均 RPM ≥ RPMSpikeMin。用分位数而不是最高值，平时偶尔一两分钟的尖刺不会把基线抬高。
	ActivityBaselineDays  int
	RPMWindowBuckets      int
	RPMBaselinePercentile float64
	RPMSpikeRatio         float64
	RPMSpikeMin           float64

	// 像蒸馏：某个 30 分钟窗口平均 RPM ≥ DistillMinRPM，非流式占比 ≥ DistillStreamlessShare
	// （平时 ≤ DistillBaselineStreamlessMax），且平均每次输入 ≤ 平时的 DistillPromptRatio。
	DistillMinRPM                float64
	DistillStreamlessShare       float64
	DistillBaselineStreamlessMax float64
	DistillPromptRatio           float64

	RareModelShare   float64 // 基线占比低于此值的模型系列视为「不常用」
	ModelShiftShare  float64 // 近期窗口花在不常用模型上的比例 ≥ 该值
	ModelShiftMinUSD float64 // 且不常用模型的金额 ≥ 该值
	ModelBaselineMin float64 // 模型基线总额低于该值（美元）时不判模型突变

	TokenShiftShare  float64 // 今天花在基线期没用过的令牌上的比例 ≥ 该值
	TokenShiftMinUSD float64 // 且金额 ≥ 该值

	ColdStartMinUSD float64 // 冷启动（新号 / 沉睡号）当日消耗 ≥ 该值算换人迹象

	// 换人迹象往前看多久：这段时间内有新 IP 登录、管理员改过账号等，再遇上用量异常就升 critical。
	IdentityWindowS int64

	// 看板「偏离」标黄的门槛：比自己平时同一时刻最高多出该金额；标红用 VolumeMinExcessUSD。
	DeviationNoticeUSD float64

	// 单独的用量异常是否也推送（warn）。默认都只进看板。
	PushDailySpike  bool
	PushRPMSpike    bool
	PushDistillLike bool

	// IdentityDisabled 关掉的换人迹象种类（Identity* 常量），不在里面的都算。
	IdentityDisabled map[string]bool

	// 审计类
	KeyViewAfterLoginS  int64 // 新 IP 登录后多少秒内查看完整 Key 视为可疑
	TargetUpdateWindowS int64 // 管理员改过某用户资料后多少秒内该用户新 IP 登录升为 critical
	// AdminActions 每种管理操作的处理方式；不在表里的动作不关注。root 自己做的始终只进看板。
	AdminActions map[string]AdminActionPolicy
	// AdminNewIPLevel 管理员从没见过的 IP 登录：推送或只进看板。
	AdminNewIPLevel ActionLevel

	// 推送
	NotifyMinSeverity Severity
	NotifyMention     string // critical 消息末尾 @ 谁，空格分隔
	NotifyCooldownS   int64  // 同一用户用量类 warn 的推送冷却
}

// DefaultAdminActions 默认的管理操作处理方式。
// 本站是预付制，给客户发兑换码、加额度一次几万是日常业务，不算风控项，只进看板；
// 改资料（可能改了密码）、启停提权、建删用户仍推送。
func DefaultAdminActions() map[string]AdminActionPolicy {
	return map[string]AdminActionPolicy{
		"user.quota_add":      {Level: LevelDashboard},
		"user.quota_override": {Level: LevelDashboard},
		"redemption.create":   {Level: LevelDashboard},
		"user.create":         {Level: LevelPush},
		"user.update":         {Level: LevelPush, Identity: true},
		"user.manage":         {Level: LevelPush, Identity: true},
		"user.delete":         {Level: LevelPush},
	}
}

// IdentityOn 该种换人迹象是否启用。
func (c Config) IdentityOn(kind string) bool {
	return !c.IdentityDisabled[kind]
}

// DefaultConfig 默认阈值（2026-12 按生产 10-05～12-02 数据回放调定）。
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

		VolumeMinExcessUSD: 3000,

		ActivityBaselineDays:  14,
		RPMWindowBuckets:      3,
		RPMBaselinePercentile: 0.99,
		RPMSpikeRatio:         3,
		RPMSpikeMin:           20,

		DistillMinRPM:                10,
		DistillStreamlessShare:       0.8,
		DistillBaselineStreamlessMax: 0.5,
		DistillPromptRatio:           1.0 / 3,

		RareModelShare:   0.05,
		ModelShiftShare:  0.7,
		ModelShiftMinUSD: 20,
		ModelBaselineMin: 20,

		TokenShiftShare:  0.3,
		TokenShiftMinUSD: 30,

		ColdStartMinUSD: 50,

		IdentityWindowS: 72 * 3600,

		DeviationNoticeUSD: 1000,

		KeyViewAfterLoginS:  2 * 3600,
		TargetUpdateWindowS: 24 * 3600,
		AdminActions:        DefaultAdminActions(),
		AdminNewIPLevel:     LevelPush,

		NotifyMinSeverity: SeverityWarn,
		NotifyCooldownS:   6 * 3600,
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
