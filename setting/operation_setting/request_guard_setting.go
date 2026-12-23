package operation_setting

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
)

// RequestGuardOptionKey 存储在 options 表中的请求风控初筛配置键。
// 只能通过 /api/request_guard/config 修改，避免被通用设置接口绕过校验。
const RequestGuardOptionKey = "RequestGuardConfig"

const (
	RequestGuardModeEnforce = "enforce"
	RequestGuardModeObserve = "observe"
	RequestGuardModeOff     = "off"

	RequestGuardActionObserve   = "observe"
	RequestGuardActionRateLimit = "rate_limit"
	RequestGuardActionGrayBlock = "gray_block"
	RequestGuardActionBlock     = "block"
)

// RequestGuardSourcePolicy 按来源/分组/模型配置的限流或灰度拦截策略。
type RequestGuardSourcePolicy struct {
	Name             string   `json:"name"`
	Enabled          bool     `json:"enabled"`
	Priority         int      `json:"priority"`
	Groups           []string `json:"groups"`
	UserIDs          []int    `json:"user_ids"`
	TokenIDs         []int    `json:"token_ids"`
	UserAgents       []string `json:"user_agents"`
	ModelPrefixes    []string `json:"model_prefixes"`
	OnlyRiskShape    bool     `json:"only_risk_shape"`
	Action           string   `json:"action"`             // observe | rate_limit | gray_block | block
	RpmLimit         int      `json:"rpm_limit"`          // action=rate_limit 时必填 (>0)
	GrayBlockPercent int      `json:"gray_block_percent"` // action=gray_block 时必填 (1-100)
}

// RequestGuardConfig New API 入口风控初筛、空完成 502 防放大与二审扩展配置。
type RequestGuardConfig struct {
	Enabled             bool   `json:"enabled"`
	Mode                string `json:"mode"` // enforce | observe | off
	MaxInspectBodyBytes int    `json:"max_inspect_body_bytes"`
	MaxRegexScanBytes   int    `json:"max_regex_scan_bytes"`
	MaxExcerptBytes     int    `json:"max_excerpt_bytes"`

	ExemptUserIDs  []int `json:"exempt_user_ids"`
	ExemptTokenIDs []int `json:"exempt_token_ids"`

	// 白名单代码助手快通
	WhitelistEnabled               bool     `json:"whitelist_enabled"`
	WhitelistAnthropicBetaKeywords []string `json:"whitelist_anthropic_beta_keywords"`
	WhitelistUserAgentPrefixes     []string `json:"whitelist_user_agent_prefixes"`
	WhitelistSystemPrefixes        []string `json:"whitelist_system_prefixes"`
	WhitelistRequireSafeShape      bool     `json:"whitelist_require_safe_shape"`

	// 高置信违规/黑名单直拦
	BlacklistUserIDs       []int    `json:"blacklist_user_ids"`
	BlacklistTokenIDs      []int    `json:"blacklist_token_ids"`
	BlacklistUserAgents    []string `json:"blacklist_user_agents"`
	BlacklistContentHashes []string `json:"blacklist_content_hashes"`
	BlacklistKeywords      []string `json:"blacklist_keywords"`
	BlacklistRegexes       []string `json:"blacklist_regexes"`

	// 灰区/高危形态识别
	SoftKeywords                  []string `json:"soft_keywords"`
	SuspectUserAgents             []string `json:"suspect_user_agents"`
	HighRiskGroups                []string `json:"high_risk_groups"`
	FlagNonStreamSingleTurnNoTool bool     `json:"flag_non_stream_single_turn_no_tool"`
	NonStreamSingleTurnMinChars   int      `json:"non_stream_single_turn_min_chars"`

	// 空完成 502 防放大（单请求限重 + 跨请求同指纹防重发 + 令牌级高危滑窗与冷却续期）
	Empty502Keywords                  []string `json:"empty_502_keywords"`
	Empty502MaxRetriesNormal          int      `json:"empty_502_max_retries_normal"`
	Empty502MaxRetriesRisk            int      `json:"empty_502_max_retries_risk"`
	Empty502WindowSeconds             int      `json:"empty_502_window_seconds"`
	Empty502GrayThreshold             int      `json:"empty_502_gray_threshold"`
	Empty502CooldownThreshold         int      `json:"empty_502_cooldown_threshold"`
	Empty502CooldownRiskOnly          bool     `json:"empty_502_cooldown_risk_only"`
	Empty502CountRiskOnly             bool     `json:"empty_502_count_risk_only"`
	Empty502CooldownPerToken          bool     `json:"empty_502_cooldown_per_token"`
	Empty502CooldownHoldSeconds       int      `json:"empty_502_cooldown_hold_seconds"`
	Empty502FingerprintWindowSeconds  int      `json:"empty_502_fingerprint_window_seconds"`
	Empty502FingerprintBlockThreshold int      `json:"empty_502_fingerprint_block_threshold"`

	// 高危来源/分组策略
	SourcePolicies []RequestGuardSourcePolicy `json:"source_policies"`

	// 二审扩展（阶段 2 #372 接 Jev）
	SecondStageEnabled bool `json:"second_stage_enabled"`
}

// CompiledSourcePolicy 预编译后的来源策略，热路径只读无锁访问。
type CompiledSourcePolicy struct {
	Raw           RequestGuardSourcePolicy
	GroupSet      map[string]bool
	UserSet       map[int]bool
	TokenSet      map[int]bool
	UserAgents    []string
	ModelPrefixes []string
}

// CompiledRequestGuardConfig 不可变预编译快照。
type CompiledRequestGuardConfig struct {
	Config RequestGuardConfig

	ExemptUsers       map[int]bool
	ExemptTokens      map[int]bool
	BlacklistUsers    map[int]bool
	BlacklistTokens   map[int]bool
	BlacklistUAs      []string
	BlacklistHashes   []string
	BlacklistKeywords []string
	BlacklistRegexes  []*regexp.Regexp

	WhitelistBetaKeywords []string
	WhitelistUAPrefixes   []string
	WhitelistSysPrefixes  []string

	SoftKeywords      []string
	SuspectUAs        []string
	HighRiskGroupSet  map[string]bool
	Empty502Keywords  []string
	CompiledPolicies  []CompiledSourcePolicy
}

var requestGuardSnapshot atomic.Pointer[CompiledRequestGuardConfig]

func init() {
	compiled, err := CompileRequestGuardConfig(DefaultRequestGuardConfig())
	if err != nil {
		panic("invalid default request guard config: " + err.Error())
	}
	requestGuardSnapshot.Store(compiled)
}

// DefaultRequestGuardConfig 返回阶段 1 生产安全默认配置。
// 默认 enforce：高置信黑名单、空完成 502 单请求限重（灰区 0 次/普通 1 次）与同指纹防重发立即生效；
// 灰区形态仅打标记录日志，来源策略默认为空不误伤。
func DefaultRequestGuardConfig() RequestGuardConfig {
	return RequestGuardConfig{
		Enabled:             true,
		Mode:                RequestGuardModeEnforce,
		MaxInspectBodyBytes: 256 << 10, // 256KB
		MaxRegexScanBytes:   8192,
		MaxExcerptBytes:     16384,

		ExemptUserIDs:  []int{},
		ExemptTokenIDs: []int{},

		WhitelistEnabled: true,
		WhitelistAnthropicBetaKeywords: []string{
			"claude-code",
		},
		WhitelistUserAgentPrefixes: []string{
			"claude-cli/",
			"claude-code/",
			"cursor/",
			"cline/",
			"roo-code/",
			"roocode/",
			"codex/",
			"vscode/",
			"continue/",
			"aider/",
		},
		WhitelistSystemPrefixes: []string{
			"x-anthropic-billing-header: cc_version=",
			"you are claude code",
			"you are an interactive cli tool",
			"you are codex",
			"you are zcode",
			"you are cline",
			"you are roo",
			"you are cursor",
		},
		WhitelistRequireSafeShape: true,

		BlacklistUserIDs:       []int{},
		BlacklistTokenIDs:      []int{},
		BlacklistUserAgents:    []string{},
		BlacklistContentHashes: []string{},
		BlacklistKeywords:      []string{},
		BlacklistRegexes:       []string{},

		SoftKeywords: []string{},
		SuspectUserAgents: []string{
			"workbuddy",
			"opencode",
			"sillytavern",
			"tavernai",
		},
		HighRiskGroups:                []string{},
		FlagNonStreamSingleTurnNoTool: true,
		NonStreamSingleTurnMinChars:   0,

		Empty502Keywords: []string{
			"upstream returned an empty response",
			"empty_completion",
			"上游返回空响应",
		},
		Empty502MaxRetriesNormal:          1,
		Empty502MaxRetriesRisk:            0,
		Empty502WindowSeconds:             900,
		Empty502GrayThreshold:             1,
		Empty502CooldownThreshold:         8,
		Empty502CooldownRiskOnly:          true,
		Empty502CountRiskOnly:             true,
		Empty502CooldownPerToken:          true,
		Empty502CooldownHoldSeconds:       900,
		Empty502FingerprintWindowSeconds:  300,
		Empty502FingerprintBlockThreshold: 1,

		SourcePolicies:     []RequestGuardSourcePolicy{},
		SecondStageEnabled: false,
	}
}

func GetRequestGuardConfig() *CompiledRequestGuardConfig {
	return requestGuardSnapshot.Load()
}

func SetRequestGuardConfig(cfg RequestGuardConfig) (*CompiledRequestGuardConfig, error) {
	compiled, err := CompileRequestGuardConfig(cfg)
	if err != nil {
		return nil, err
	}
	requestGuardSnapshot.Store(compiled)
	return compiled, nil
}

func LoadRequestGuardConfigFromJSONString(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		_, err := SetRequestGuardConfig(DefaultRequestGuardConfig())
		return err
	}
	cfg := DefaultRequestGuardConfig()
	if err := common.UnmarshalJsonStr(trimmed, &cfg); err != nil {
		return fmt.Errorf("parse %s: %w", RequestGuardOptionKey, err)
	}
	_, err := SetRequestGuardConfig(cfg)
	return err
}

func ValidateRequestGuardConfigJSON(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	cfg := DefaultRequestGuardConfig()
	if err := common.UnmarshalJsonStr(trimmed, &cfg); err != nil {
		return fmt.Errorf("invalid %s JSON: %w", RequestGuardOptionKey, err)
	}
	_, err := CompileRequestGuardConfig(cfg)
	return err
}

func RequestGuardConfigToJSONString(cfg RequestGuardConfig) string {
	b, err := common.Marshal(cfg)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// CompileRequestGuardConfig 校验并预编译配置快照；任一项不合法即整体拒绝。
func CompileRequestGuardConfig(cfg RequestGuardConfig) (*CompiledRequestGuardConfig, error) {
	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.Mode == "" {
		cfg.Mode = RequestGuardModeEnforce
	}
	switch cfg.Mode {
	case RequestGuardModeEnforce, RequestGuardModeObserve, RequestGuardModeOff:
	default:
		return nil, fmt.Errorf("invalid mode %q: must be enforce, observe or off", cfg.Mode)
	}

	if cfg.MaxInspectBodyBytes < 1024 || cfg.MaxInspectBodyBytes > 4<<20 {
		return nil, fmt.Errorf("max_inspect_body_bytes must be in [1024, 4194304]")
	}
	if cfg.MaxRegexScanBytes < 256 || cfg.MaxRegexScanBytes > 1<<20 {
		return nil, fmt.Errorf("max_regex_scan_bytes must be in [256, 1048576]")
	}
	if cfg.MaxExcerptBytes < 512 || cfg.MaxExcerptBytes > 256<<10 {
		return nil, fmt.Errorf("max_excerpt_bytes must be in [512, 262144]")
	}
	if cfg.NonStreamSingleTurnMinChars < 0 {
		return nil, fmt.Errorf("non_stream_single_turn_min_chars must be >= 0")
	}
	if cfg.Empty502MaxRetriesNormal < 0 || cfg.Empty502MaxRetriesNormal > 10 {
		return nil, fmt.Errorf("empty_502_max_retries_normal must be in [0, 10]")
	}
	if cfg.Empty502MaxRetriesRisk < 0 || cfg.Empty502MaxRetriesRisk > 10 {
		return nil, fmt.Errorf("empty_502_max_retries_risk must be in [0, 10]")
	}
	if cfg.Empty502WindowSeconds < 60 || cfg.Empty502WindowSeconds > 86400 {
		return nil, fmt.Errorf("empty_502_window_seconds must be in [60, 86400]")
	}
	if cfg.Empty502GrayThreshold < 1 {
		return nil, fmt.Errorf("empty_502_gray_threshold must be >= 1")
	}
	if cfg.Empty502CooldownThreshold < 0 {
		return nil, fmt.Errorf("empty_502_cooldown_threshold must be >= 0")
	}
	if cfg.Empty502CooldownHoldSeconds < 0 || cfg.Empty502CooldownHoldSeconds > 86400 {
		return nil, fmt.Errorf("empty_502_cooldown_hold_seconds must be in [0, 86400]")
	}
	if cfg.Empty502FingerprintWindowSeconds < 10 || cfg.Empty502FingerprintWindowSeconds > 3600 {
		return nil, fmt.Errorf("empty_502_fingerprint_window_seconds must be in [10, 3600]")
	}
	if cfg.Empty502FingerprintBlockThreshold < 0 {
		return nil, fmt.Errorf("empty_502_fingerprint_block_threshold must be >= 0")
	}

	compiled := &CompiledRequestGuardConfig{
		ExemptUsers:           normalizeIDSet(cfg.ExemptUserIDs),
		ExemptTokens:          normalizeIDSet(cfg.ExemptTokenIDs),
		BlacklistUsers:        normalizeIDSet(cfg.BlacklistUserIDs),
		BlacklistTokens:       normalizeIDSet(cfg.BlacklistTokenIDs),
		BlacklistUAs:          normalizeLowerSlice(cfg.BlacklistUserAgents),
		BlacklistHashes:       normalizeHexPrefixSlice(cfg.BlacklistContentHashes),
		BlacklistKeywords:     normalizeLowerSlice(cfg.BlacklistKeywords),
		WhitelistBetaKeywords: normalizeLowerSlice(cfg.WhitelistAnthropicBetaKeywords),
		WhitelistUAPrefixes:   normalizeLowerSlice(cfg.WhitelistUserAgentPrefixes),
		WhitelistSysPrefixes:  normalizeLowerSlice(cfg.WhitelistSystemPrefixes),
		SoftKeywords:          normalizeLowerSlice(cfg.SoftKeywords),
		SuspectUAs:            normalizeLowerSlice(cfg.SuspectUserAgents),
		HighRiskGroupSet:      normalizeLowerSet(cfg.HighRiskGroups),
		Empty502Keywords:      normalizeLowerSlice(cfg.Empty502Keywords),
	}

	if len(cfg.BlacklistRegexes) > 64 {
		return nil, fmt.Errorf("blacklist_regexes exceeds max 64 patterns")
	}
	for _, rawPattern := range cfg.BlacklistRegexes {
		pattern := strings.TrimSpace(rawPattern)
		if pattern == "" {
			continue
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid blacklist regex %q: %w", pattern, err)
		}
		compiled.BlacklistRegexes = append(compiled.BlacklistRegexes, re)
	}

	compiledPolicies := make([]CompiledSourcePolicy, 0, len(cfg.SourcePolicies))
	for i, p := range cfg.SourcePolicies {
		p.Name = strings.TrimSpace(p.Name)
		if p.Name == "" {
			p.Name = fmt.Sprintf("policy-%d", i+1)
		}
		p.Action = strings.ToLower(strings.TrimSpace(p.Action))
		switch p.Action {
		case RequestGuardActionObserve, RequestGuardActionBlock:
		case RequestGuardActionRateLimit:
			if p.RpmLimit <= 0 {
				return nil, fmt.Errorf("source_policies[%d] (%s): rpm_limit must be > 0", i, p.Name)
			}
		case RequestGuardActionGrayBlock:
			if p.GrayBlockPercent < 1 || p.GrayBlockPercent > 100 {
				return nil, fmt.Errorf("source_policies[%d] (%s): gray_block_percent must be in [1, 100]", i, p.Name)
			}
		default:
			return nil, fmt.Errorf("source_policies[%d] (%s): invalid action %q", i, p.Name, p.Action)
		}

		groupSet := normalizeLowerSet(p.Groups)
		userSet := normalizeIDSet(p.UserIDs)
		tokenSet := normalizeIDSet(p.TokenIDs)
		uas := normalizeLowerSlice(p.UserAgents)
		models := normalizeLowerSlice(p.ModelPrefixes)
		if len(groupSet) == 0 && len(userSet) == 0 && len(tokenSet) == 0 && len(uas) == 0 && len(models) == 0 {
			return nil, fmt.Errorf("source_policies[%d] (%s): at least one matcher (groups/user_ids/token_ids/user_agents/model_prefixes) is required", i, p.Name)
		}
		compiledPolicies = append(compiledPolicies, CompiledSourcePolicy{
			Raw:           p,
			GroupSet:      groupSet,
			UserSet:       userSet,
			TokenSet:      tokenSet,
			UserAgents:    uas,
			ModelPrefixes: models,
		})
	}
	sort.SliceStable(compiledPolicies, func(i, j int) bool {
		return compiledPolicies[i].Raw.Priority < compiledPolicies[j].Raw.Priority
	})
	compiled.CompiledPolicies = compiledPolicies
	compiled.Config = cfg
	return compiled, nil
}

func normalizeIDSet(ids []int) map[int]bool {
	if len(ids) == 0 {
		return nil
	}
	res := make(map[int]bool, len(ids))
	for _, id := range ids {
		if id > 0 {
			res[id] = true
		}
	}
	return res
}

func normalizeLowerSlice(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	res := make([]string, 0, len(items))
	for _, item := range items {
		v := strings.ToLower(strings.TrimSpace(item))
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		res = append(res, v)
	}
	return res
}

func normalizeHexPrefixSlice(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	res := make([]string, 0, len(items))
	for _, item := range items {
		v := strings.ToLower(strings.TrimSpace(item))
		if len(v) < 8 {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		res = append(res, v)
	}
	return res
}

func normalizeLowerSet(items []string) map[string]bool {
	if len(items) == 0 {
		return nil
	}
	res := make(map[string]bool, len(items))
	for _, item := range items {
		v := strings.ToLower(strings.TrimSpace(item))
		if v != "" {
			res[v] = true
		}
	}
	return res
}
