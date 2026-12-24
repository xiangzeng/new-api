package operation_setting

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/setting/config"
)

const (
	RiskGuardDetour       = "risk_guard_detour"
	ClientProfileMismatch = "client_profile_mismatch"
	RiskDistillation      = "distillation"
	RiskShape             = "risk_shape"
	RiskSuspectUA         = "suspect_ua"
	RiskJailbreak         = "jailbreak"
	RiskExplicitNSFW      = "explicit_nsfw"
	RiskHighRiskAbuse     = "high_risk_abuse"

	ClientRoutingModeOff     = "off"
	ClientRoutingModeShadow  = "shadow"
	ClientRoutingModeEnforce = "enforce"

	ClientProfileCodexCLI      = "codex_cli"
	ClientProfileClaudeCode    = "claude_code"
	ClientProfileOpenCode      = "opencode"
	ClientProfileCursorCline   = "cursor_cline"
	ClientProfileChatClient    = "chat_client"
	ClientProfileScriptUnknown = "script_unknown"
)

var AllRiskDetourTags = []string{RiskDistillation, RiskShape, RiskSuspectUA, RiskJailbreak, RiskExplicitNSFW, RiskHighRiskAbuse}

func IsValidRiskDetourTag(tag string) bool {
	return slices.Contains(AllRiskDetourTags, strings.ToLower(strings.TrimSpace(tag)))
}

func NormalizeRiskDetourTags(tags []string) []string {
	out := []string{}
	for _, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if slices.Contains(AllRiskDetourTags, tag) && !slices.Contains(out, tag) {
			out = append(out, tag)
		}
	}
	return out
}

// AllClientProfiles 标准化客户端画像枚举（按展示与识别顺序排列）
var AllClientProfiles = []string{
	ClientProfileCodexCLI,
	ClientProfileClaudeCode,
	ClientProfileOpenCode,
	ClientProfileCursorCline,
	ClientProfileChatClient,
	ClientProfileScriptUnknown,
}

// NormalizeClientRoutingMode 归一化模式取值，非法或空值退回 off
func NormalizeClientRoutingMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ClientRoutingModeShadow:
		return ClientRoutingModeShadow
	case ClientRoutingModeEnforce:
		return ClientRoutingModeEnforce
	default:
		return ClientRoutingModeOff
	}
}

// IsValidClientProfile 校验客户端画像枚举值
func IsValidClientProfile(profile string) bool {
	return slices.Contains(AllClientProfiles, strings.ToLower(strings.TrimSpace(profile)))
}

// NormalizeClientProfiles 去空白、转小写、过滤非法值并按首次出现去重
func NormalizeClientProfiles(profiles []string) []string {
	if len(profiles) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(profiles))
	out := make([]string, 0, len(profiles))
	for _, raw := range profiles {
		p := strings.ToLower(strings.TrimSpace(raw))
		if !IsValidClientProfile(p) {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

// ChannelClientRoutingPolicy 单个渠道（或分组+渠道）的客户端画像准入策略。
// AllowedClientProfiles 为空表示不限制，完全兼容现有全部渠道。
type ChannelClientRoutingPolicy struct {
	Mode                  string   `json:"mode"`
	BlockedRiskTags       []string `json:"blocked_risk_tags"`
	AllowedClientProfiles []string `json:"allowed_client_profiles"`
}

// EffectiveChannelClientRoutingPolicy 结合作用域回退与全局模式上限裁剪后的生效策略。
type EffectiveChannelClientRoutingPolicy struct {
	Scope                 string   `json:"scope"`        // none | channel | group
	Mode                  string   `json:"mode"`         // 实际生效模式（已受全局模式裁剪）
	ChannelMode           string   `json:"channel_mode"` // 渠道/分组自身配置的模式
	BlockedRiskTags       []string `json:"blocked_risk_tags"`
	AllowedClientProfiles []string `json:"allowed_client_profiles"` // 允许放行的画像枚举列表，空 = 不限制
}

// ClientProfileRule 热配置的自定义客户端画像识别规则（优先于内置规则执行）。
type ClientProfileRule struct {
	Name           string              `json:"name"`
	Profile        string              `json:"profile"`
	Enabled        bool                `json:"enabled"`
	Paths          []string            `json:"paths"`
	UAPrefixes     []string            `json:"ua_prefixes"`
	UAContains     []string            `json:"ua_contains"`
	HeaderExists   []string            `json:"header_exists"`
	HeaderContains map[string][]string `json:"header_contains"`
	SystemContains []string            `json:"system_contains"`
	ToolNames      []string            `json:"tool_names"`
	RequireAll     bool                `json:"require_all"`
}

// NeedsBody 判断该自定义规则是否需要读取请求体
func (r ClientProfileRule) NeedsBody() bool {
	return len(r.SystemContains) > 0 || len(r.ToolNames) > 0
}

// CascadeClientRoutingSetting 级联客户端画像分流配置块（独立于 channels 表，零 DB 迁移）。
type CascadeClientRoutingSetting struct {
	ChannelPolicies      map[int]ChannelClientRoutingPolicy            `json:"channel_policies"`
	GroupChannelPolicies map[string]map[int]ChannelClientRoutingPolicy `json:"group_channel_policies"`
	CustomRules          []ClientProfileRule                           `json:"custom_rules"`
}

var cascadeClientRoutingSetting = CascadeClientRoutingSetting{
	ChannelPolicies:      map[int]ChannelClientRoutingPolicy{},
	GroupChannelPolicies: map[string]map[int]ChannelClientRoutingPolicy{},
	CustomRules:          []ClientProfileRule{},
}

func init() {
	config.GlobalConfig.Register("cascade_client_routing", &cascadeClientRoutingSetting)
}

func GetCascadeClientRoutingSetting() *CascadeClientRoutingSetting {
	return &cascadeClientRoutingSetting
}

// EffectiveModeWithGlobal 按全局模式裁剪单渠道配置模式：
// 全局 off → 恒 off；全局 shadow → 渠道 enforce 降级为 shadow；全局 enforce → 按渠道配置生效。
func EffectiveModeWithGlobal(globalMode string, channelMode string) string {
	g := NormalizeClientRoutingMode(globalMode)
	c := NormalizeClientRoutingMode(channelMode)
	if g == ClientRoutingModeOff || c == ClientRoutingModeOff {
		return ClientRoutingModeOff
	}
	if g == ClientRoutingModeShadow {
		return ClientRoutingModeShadow
	}
	return c
}

// ResolveChannelClientRoutingPolicy 解析某分组下某渠道生效的客户端准入策略。
// 优先级：分组+渠道覆盖 > 渠道级默认 > 不限制（scope="none"）。
func ResolveChannelClientRoutingPolicy(group string, channelId int) EffectiveChannelClientRoutingPolicy {
	globalMode := GetCascadeSetting().GetClientRoutingMode()
	setting := GetCascadeClientRoutingSetting()

	var raw ChannelClientRoutingPolicy
	scope := "none"
	if setting != nil {
		if group != "" {
			if groupMap, ok := setting.GroupChannelPolicies[group]; ok {
				if p, exists := groupMap[channelId]; exists {
					raw = p
					scope = "group"
				}
			}
		}
		if scope == "none" {
			if p, exists := setting.ChannelPolicies[channelId]; exists {
				raw = p
				scope = "channel"
			}
		}
	}

	channelMode := NormalizeClientRoutingMode(raw.Mode)
	allowed := NormalizeClientProfiles(raw.AllowedClientProfiles)
	effectiveMode := EffectiveModeWithGlobal(globalMode, channelMode)
	blocked := NormalizeRiskDetourTags(raw.BlockedRiskTags)
	if len(allowed) == 0 && len(blocked) == 0 {
		effectiveMode = ClientRoutingModeOff
	}
	return EffectiveChannelClientRoutingPolicy{
		Scope:                 scope,
		Mode:                  effectiveMode,
		ChannelMode:           channelMode,
		AllowedClientProfiles: allowed,
		BlockedRiskTags:       blocked,
	}
}

type ChannelClientAdmission struct {
	Mode            string
	Reason          string
	MatchedRiskTags []string
}

func (a ChannelClientAdmission) Denied() bool {
	return a.Reason != "" && a.Mode == ClientRoutingModeEnforce
}

func (a ChannelClientAdmission) WouldSkip() bool {
	return a.Reason != "" && a.Mode == ClientRoutingModeShadow
}

// 风险拒收优先于画像不匹配，避免画像兜底放回同样命中风险的渠道。
func EvaluateChannelClientAdmission(group string, channelID int, clientProfile string, riskTags []string) ChannelClientAdmission {
	policy := ResolveChannelClientRoutingPolicy(group, channelID)
	result := ChannelClientAdmission{Mode: policy.Mode}
	if policy.Mode == ClientRoutingModeOff {
		return result
	}
	for _, tag := range policy.BlockedRiskTags {
		if slices.Contains(riskTags, tag) {
			result.MatchedRiskTags = append(result.MatchedRiskTags, tag)
		}
	}
	if len(result.MatchedRiskTags) > 0 {
		result.Reason = RiskGuardDetour
	} else if clientProfile != "" && len(policy.AllowedClientProfiles) > 0 && !slices.Contains(policy.AllowedClientProfiles, strings.ToLower(strings.TrimSpace(clientProfile))) {
		result.Reason = ClientProfileMismatch
	}
	return result
}
