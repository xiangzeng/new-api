package usageanomaly

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"sort"
	"strings"
)

// 监测规则的在线配置：管理员在后台改，存成一份「只含改过的项」的 JSON。
// 生效值 = 默认值（代码 + 环境变量）叠加这份覆盖。算法本身不可配置，这里只开放阈值、开关和处理方式。

type SettingKind string

const (
	SettingNumber  SettingKind = "number"
	SettingInteger SettingKind = "integer"
	SettingBool    SettingKind = "bool"
	SettingEnum    SettingKind = "enum"
	SettingText    SettingKind = "text"
)

// SettingField 一个可配置项。值在 JSON 里的类型：number → float64，integer → int64，bool，enum / text → string。
type SettingField struct {
	Key     string      `json:"key"`
	Group   string      `json:"group"`
	Kind    SettingKind `json:"kind"`
	Unit    string      `json:"unit,omitempty"`
	Min     *float64    `json:"min,omitempty"`
	Max     *float64    `json:"max,omitempty"`
	Options []string    `json:"options,omitempty"`
	// Label 中文名，用在「监测规则被修改」的推送里；页面上的文案由前端按 key 翻译。
	Label string `json:"-"`

	get func(c *Config) any
	set func(c *Config, v any)
}

// SettingState 一个配置项的当前状态，给后台页面用。
type SettingState struct {
	SettingField
	Default    any  `json:"default"`
	Value      any  `json:"value"`
	Overridden bool `json:"overridden"`
}

// 管理操作在配置里的顺序（页面按这个顺序列）。
var adminActionOrder = []string{
	"redemption.create", "user.quota_add", "user.quota_override",
	"user.create", "user.update", "user.manage", "user.delete",
}

// 有被操作账号、能当「换人迹象」的管理操作。
var adminIdentityActions = []string{"user.update", "user.manage", "user.quota_add", "user.quota_override"}

var mentionPattern = regexp.MustCompile(`^@[A-Za-z0-9_]{1,64}$`)

var settingFields = buildSettingFields()

func buildSettingFields() []SettingField {
	num := func(key, group, unit, label string, lo, hi float64, field func(c *Config) *float64) SettingField {
		return SettingField{Key: key, Group: group, Kind: SettingNumber, Unit: unit, Min: &lo, Max: &hi, Label: label,
			get: func(c *Config) any { return *field(c) },
			set: func(c *Config, v any) { *field(c) = v.(float64) }}
	}
	days := func(key, group, label string, lo, hi float64, field func(c *Config) *int) SettingField {
		return SettingField{Key: key, Group: group, Kind: SettingInteger, Unit: "days", Min: &lo, Max: &hi, Label: label,
			get: func(c *Config) any { return int64(*field(c)) },
			set: func(c *Config, v any) { *field(c) = int(v.(int64)) }}
	}
	hours := func(key, group, label string, lo, hi float64, field func(c *Config) *int64) SettingField {
		return SettingField{Key: key, Group: group, Kind: SettingInteger, Unit: "hours", Min: &lo, Max: &hi, Label: label,
			get: func(c *Config) any { return *field(c) / 3600 },
			set: func(c *Config, v any) { *field(c) = v.(int64) * 3600 }}
	}
	flag := func(key, group, label string, field func(c *Config) *bool) SettingField {
		return SettingField{Key: key, Group: group, Kind: SettingBool, Label: label,
			get: func(c *Config) any { return *field(c) },
			set: func(c *Config, v any) { *field(c) = v.(bool) }}
	}
	identity := func(kind, label string) SettingField {
		return SettingField{Key: "identity." + kind, Group: "identity", Kind: SettingBool, Label: label,
			get: func(c *Config) any { return c.IdentityOn(kind) },
			set: func(c *Config, v any) {
				disabled := maps.Clone(c.IdentityDisabled)
				if disabled == nil {
					disabled = map[string]bool{}
				}
				if v.(bool) {
					delete(disabled, kind)
				} else {
					disabled[kind] = true
				}
				c.IdentityDisabled = disabled
			}}
	}

	fields := []SettingField{
		num("volume_min_excess_usd", "volume", "usd", "用量异常门槛（比平时同一时刻最高多花）", 100, 1_000_000,
			func(c *Config) *float64 { return &c.VolumeMinExcessUSD }),
		num("deviation_notice_usd", "volume", "usd", "看板标黄门槛", 0, 1_000_000,
			func(c *Config) *float64 { return &c.DeviationNoticeUSD }),
		days("baseline_days", "volume", "用量基线天数", 7, 60,
			func(c *Config) *int { return &c.BaselineDays }),
		flag("push_daily_spike", "volume", "单独多花也推送",
			func(c *Config) *bool { return &c.PushDailySpike }),

		days("activity_baseline_days", "rhythm", "请求节奏基线天数", 3, 30,
			func(c *Config) *int { return &c.ActivityBaselineDays }),
		num("rpm_spike_ratio", "rhythm", "times", "RPM 暴涨倍数", 1.5, 100,
			func(c *Config) *float64 { return &c.RPMSpikeRatio }),
		num("rpm_spike_min", "rhythm", "rpm", "RPM 暴涨最低 RPM", 1, 100_000,
			func(c *Config) *float64 { return &c.RPMSpikeMin }),
		num("rpm_baseline_percentile", "rhythm", "ratio", "平时 RPM 取的分位", 0.5, 1,
			func(c *Config) *float64 { return &c.RPMBaselinePercentile }),
		flag("push_rpm_spike", "rhythm", "单独 RPM 暴涨也推送",
			func(c *Config) *bool { return &c.PushRPMSpike }),
		num("distill_min_rpm", "rhythm", "rpm", "像蒸馏最低 RPM", 1, 100_000,
			func(c *Config) *float64 { return &c.DistillMinRPM }),
		num("distill_streamless_share", "rhythm", "share", "像蒸馏的非流式占比", 0.5, 1,
			func(c *Config) *float64 { return &c.DistillStreamlessShare }),
		num("distill_baseline_streamless_max", "rhythm", "share", "平时非流式占比上限", 0, 1,
			func(c *Config) *float64 { return &c.DistillBaselineStreamlessMax }),
		num("distill_prompt_ratio", "rhythm", "ratio", "像蒸馏的输入量（平时的几分之几）", 0.01, 1,
			func(c *Config) *float64 { return &c.DistillPromptRatio }),
		flag("push_distill_like", "rhythm", "单独像蒸馏也推送",
			func(c *Config) *bool { return &c.PushDistillLike }),

		hours("identity_window_hours", "identity", "换人迹象往前看", 1, 168,
			func(c *Config) *int64 { return &c.IdentityWindowS }),
		identity(IdentityNewToken, "新 Key 成为主力算换人迹象"),
		identity(IdentityColdStart, "新号 / 沉睡号消耗算换人迹象"),
		identity(IdentityAdminEdit, "管理员改号算换人迹象"),
		identity(IdentityNewIPLogin, "新 IP 登录算换人迹象"),
		identity(IdentityKeyView, "新 IP 登录后查看 Key 算换人迹象"),
		num("token_shift_share", "identity", "share", "新 Key 消耗占比", 0.05, 1,
			func(c *Config) *float64 { return &c.TokenShiftShare }),
		num("token_shift_min_usd", "identity", "usd", "新 Key 最低消耗", 0, 1_000_000,
			func(c *Config) *float64 { return &c.TokenShiftMinUSD }),
		num("cold_start_min_usd", "identity", "usd", "新号 / 沉睡号最低消耗", 0, 1_000_000,
			func(c *Config) *float64 { return &c.ColdStartMinUSD }),

		{Key: "admin_new_ip_login", Group: "admin", Kind: SettingEnum, Label: "管理员新 IP 登录",
			Options: []string{string(LevelPush), string(LevelDashboard)},
			get:     func(c *Config) any { return string(c.AdminNewIPLevel) },
			set:     func(c *Config, v any) { c.AdminNewIPLevel = ActionLevel(v.(string)) }},
	}
	for _, action := range adminActionOrder {
		fields = append(fields, SettingField{Key: "admin_op." + action, Group: "admin", Kind: SettingEnum,
			Label:   "管理操作「" + adminOpActions[action] + "」",
			Options: []string{string(LevelPush), string(LevelDashboard), string(LevelOff)},
			get:     func(c *Config) any { return string(c.AdminActions[action].Level) },
			set: func(c *Config, v any) {
				policies := maps.Clone(c.AdminActions)
				p := policies[action]
				p.Level = ActionLevel(v.(string))
				policies[action] = p
				c.AdminActions = policies
			}})
	}
	for _, action := range adminIdentityActions {
		fields = append(fields, SettingField{Key: "admin_op_identity." + action, Group: "admin", Kind: SettingBool,
			Label: "「" + adminOpActions[action] + "」算换人迹象",
			get:   func(c *Config) any { return c.AdminActions[action].Identity },
			set: func(c *Config, v any) {
				policies := maps.Clone(c.AdminActions)
				p := policies[action]
				if p.Level == "" {
					p.Level = LevelDashboard
				}
				p.Identity = v.(bool)
				policies[action] = p
				c.AdminActions = policies
			}})
	}
	fields = append(fields,
		hours("target_update_window_hours", "admin", "管理员改号后多久内新 IP 登录升严重", 1, 168,
			func(c *Config) *int64 { return &c.TargetUpdateWindowS }),
		hours("key_view_window_hours", "admin", "新 IP 登录后多久内查看 Key 算可疑", 1, 48,
			func(c *Config) *int64 { return &c.KeyViewAfterLoginS }),

		SettingField{Key: "notify_min_severity", Group: "notify", Kind: SettingEnum, Label: "最低推送级别",
			Options: []string{string(SeverityInfo), string(SeverityWarn), string(SeverityCritical)},
			get:     func(c *Config) any { return string(c.NotifyMinSeverity) },
			set:     func(c *Config, v any) { c.NotifyMinSeverity = Severity(v.(string)) }},
		SettingField{Key: "notify_mention", Group: "notify", Kind: SettingText, Label: "严重预警 @ 谁",
			get: func(c *Config) any { return c.NotifyMention },
			set: func(c *Config, v any) { c.NotifyMention = v.(string) }},
		hours("notify_cooldown_hours", "notify", "同一用户警告推送冷却", 0, 72,
			func(c *Config) *int64 { return &c.NotifyCooldownS }),
	)
	return fields
}

// SettingFields 所有可配置项（按页面展示顺序）。
func SettingFields() []SettingField {
	return settingFields
}

func findSettingField(key string) (SettingField, bool) {
	for _, f := range settingFields {
		if f.Key == key {
			return f, true
		}
	}
	return SettingField{}, false
}

// normalizeSettingValue 校验并规范化一个值；raw 来自 JSON 解码（数字是 float64）。
func normalizeSettingValue(f SettingField, raw any) (any, error) {
	switch f.Kind {
	case SettingNumber, SettingInteger:
		v, ok := raw.(float64)
		if !ok || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("%s 需要是数字", f.Key)
		}
		if f.Kind == SettingInteger && v != math.Trunc(v) {
			return nil, fmt.Errorf("%s 需要是整数", f.Key)
		}
		if (f.Min != nil && v < *f.Min) || (f.Max != nil && v > *f.Max) {
			return nil, fmt.Errorf("%s 需要在 %v 到 %v 之间", f.Key, *f.Min, *f.Max)
		}
		if f.Kind == SettingInteger {
			return int64(v), nil
		}
		return v, nil
	case SettingBool:
		v, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("%s 需要是开关", f.Key)
		}
		return v, nil
	case SettingEnum:
		v, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%s 取值无效", f.Key)
		}
		for _, opt := range f.Options {
			if v == opt {
				return v, nil
			}
		}
		return nil, fmt.Errorf("%s 只能是 %s", f.Key, strings.Join(f.Options, " / "))
	case SettingText:
		v, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%s 需要是文字", f.Key)
		}
		// 目前唯一的文字项是 @ 谁：Telegram 用户名，最多 5 个
		parts := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '，' })
		if len(parts) > 5 {
			return nil, fmt.Errorf("%s 最多 5 个", f.Key)
		}
		for _, p := range parts {
			if !mentionPattern.MatchString(p) {
				return nil, fmt.Errorf("%s 里的 %q 不是 @用户名", f.Key, p)
			}
		}
		return strings.Join(parts, " "), nil
	}
	return nil, fmt.Errorf("%s 类型未知", f.Key)
}

// ValidateSettings 严格校验一份覆盖：有一项不合法就整体拒绝。返回规范化后的值和生效后的配置。
// 和默认值相同的项会被去掉，只留真正改过的。
func ValidateSettings(base Config, raw map[string]any) (map[string]any, Config, error) {
	normalized := make(map[string]any, len(raw))
	cfg := base
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		f, ok := findSettingField(key)
		if !ok {
			return nil, base, fmt.Errorf("没有 %s 这个配置项", key)
		}
		v, err := normalizeSettingValue(f, raw[key])
		if err != nil {
			return nil, base, err
		}
		if v == f.get(&base) {
			continue
		}
		f.set(&cfg, v)
		normalized[key] = v
	}
	if cfg.DeviationNoticeUSD > cfg.VolumeMinExcessUSD {
		return nil, base, fmt.Errorf("看板标黄门槛（%v）不能高于用量异常门槛（%v）", cfg.DeviationNoticeUSD, cfg.VolumeMinExcessUSD)
	}
	return normalized, cfg, nil
}

// ApplySettings 把已存的覆盖叠加到 base 上；单项不合法（比如版本回退后不认识的项）跳过并返回原因，其余照常生效。
func ApplySettings(base Config, raw map[string]any) (Config, []error) {
	cfg := base
	var errs []error
	for key, value := range raw {
		f, ok := findSettingField(key)
		if !ok {
			errs = append(errs, fmt.Errorf("没有 %s 这个配置项", key))
			continue
		}
		v, err := normalizeSettingValue(f, value)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		f.set(&cfg, v)
	}
	return cfg, errs
}

// SettingStates 每个配置项的默认值（base）、生效值（cfg）和是否改过。
func SettingStates(base, cfg Config) []SettingState {
	out := make([]SettingState, 0, len(settingFields))
	for _, f := range settingFields {
		def, val := f.get(&base), f.get(&cfg)
		out = append(out, SettingState{SettingField: f, Default: def, Value: val, Overridden: def != val})
	}
	return out
}

// DescribeSettingChanges 两份配置之间改了哪些：「中文名 旧 → 新」。
func DescribeSettingChanges(before, after Config) []string {
	var out []string
	for _, f := range settingFields {
		oldV, newV := f.get(&before), f.get(&after)
		if oldV == newV {
			continue
		}
		out = append(out, fmt.Sprintf("%s %s → %s", f.Label, formatSettingValue(f, oldV), formatSettingValue(f, newV)))
	}
	return out
}

func formatSettingValue(f SettingField, v any) string {
	switch val := v.(type) {
	case bool:
		if val {
			return "开"
		}
		return "关"
	case string:
		switch val {
		case "":
			return "（空）"
		case string(LevelPush):
			return "推送"
		case string(LevelDashboard):
			return "只进看板"
		case string(LevelOff):
			return "不记录"
		}
		return val
	case float64:
		switch f.Unit {
		case "usd":
			return fmt.Sprintf("$%g", val)
		case "share":
			return fmt.Sprintf("%g%%", math.Round(val*1000)/10)
		}
		return fmt.Sprintf("%g", val)
	case int64:
		switch f.Unit {
		case "hours":
			return fmt.Sprintf("%d 小时", val)
		case "days":
			return fmt.Sprintf("%d 天", val)
		}
	}
	return fmt.Sprint(v)
}
