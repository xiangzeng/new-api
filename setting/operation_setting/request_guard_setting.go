package operation_setting

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

// RequestGuardOptionKey 存储在 options 表中的请求风控初筛配置键。
// 只能通过 /api/request_guard/config 修改，避免被通用设置接口绕过校验。
const RequestGuardOptionKey = "RequestGuardConfig"

// RequestGuardJevApiKeyOptionKey 存储在 options 表中的单节点 Jev API Key（向后兼容旧配置）。
// 后缀为 Key，自动被 GET /api/option/ 过滤隐藏；仅允许通过 /api/request_guard/config 更新。
const RequestGuardJevApiKeyOptionKey = "RequestGuardJevApiKey"

// RequestGuardJevProvidersOptionKey 存储在 options 表中的多上游 Jev 节点配置（含各节点 API Key）。
// 后缀为 Key，自动被 GET /api/option/ 过滤隐藏；仅允许通过 /api/request_guard/config 更新。
const RequestGuardJevProvidersOptionKey = "RequestGuardJevProvidersKey"

const (
	RequestGuardModeEnforce = "enforce"
	RequestGuardModeObserve = "observe"
	RequestGuardModeOff     = "off"

	RequestGuardActionObserve   = "observe"
	RequestGuardActionRateLimit = "rate_limit"
	RequestGuardActionGrayBlock = "gray_block"
	RequestGuardActionBlock     = "block"

	SecondStageActionBlock  = "block"
	SecondStageActionDetour = "detour"

	SecondStageModeOff         = "off"
	SecondStageModeShadowAsync = "shadow_async"
	SecondStageModeShadowSync  = "shadow_sync"
	SecondStageModeEnforce     = "enforce"

	DefaultJevEndpoint = "https://api.typesafe.ai/v1/systemone"
	DefaultJevModel    = "jev-latest"

	RequestGuardMaxCustomRules           = 20
	RequestGuardMaxCustomRuleRunes       = 240
	DefaultSecondStageEvidenceTTLSeconds = 86400
	MaxSecondStageEvidenceTTLSeconds     = 604800
	DefaultSecondStageEvidenceMaxBytes   = 16384
	MaxSecondStageEvidenceMaxBytes       = 16384
	RequestGuardMaxEvidencePeerNodes     = 8
)

// RequestGuardEvidencePeerNode 跨节点取证查询/导出对端配置。
// 使用 node_prefix 匹配节点名（如 "hk" 同时匹配 "hk-a"/"hk-b"，"us" 同时匹配 "us-a"/"us-b"）。
type RequestGuardEvidencePeerNode struct {
	NodePrefix string `json:"node_prefix"`
	BaseURL    string `json:"base_url"`
}

// RequestGuardJevCustomRule 管理员维护的 Jev 判别知识库条目（热同步并联动缓存版本）。
type RequestGuardJevCustomRule struct {
	ID        string `json:"id"`
	Dimension string `json:"dimension"` // jailbreak_bypass | explicit_nsfw | upstream_high_risk_abuse | bulk_distillation_task
	Polarity  string `json:"polarity"`  // true | false
	Text      string `json:"text"`
	Enabled   bool   `json:"enabled"`
}

// RequestGuardJevProvider 单个 Jev 二审上游节点配置（支持官方多 Key 回退与第三方 Jev 号池混合接入）。
type RequestGuardJevProvider struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	BaseURL string `json:"base_url"` // 留空使用官方地址；支持填 Base URL 或完整 /v1/systemone 路径
	Model   string `json:"model"`    // 留空沿用全局 second_stage_model
	ApiKey  string `json:"api_key"`  // 仅持久化于敏感键 RequestGuardJevProvidersKey，不对外返回明文
}

// MaskedRequestGuardJevProvider 对管理端返回的脱敏上游节点视图（绝不含明文 api_key）。
type MaskedRequestGuardJevProvider struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Enabled          bool   `json:"enabled"`
	BaseURL          string `json:"base_url"`
	ResolvedEndpoint string `json:"resolved_endpoint"`
	Model            string `json:"model"`
	ApiKeyConfigured bool   `json:"api_key_configured"`
	ApiKeyMasked     string `json:"api_key_masked"`
	Source           string `json:"source"` // provider | option | env
}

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

// RequestGuardCooldownStep 违规冷却阶梯单档配置。
type RequestGuardCooldownStep struct {
	Count       int `json:"count"`
	HoldSeconds int `json:"hold_seconds"`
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
	Empty502ChannelWindowSeconds      int      `json:"empty_502_channel_window_seconds"`
	Empty502ChannelAlertThreshold     int      `json:"empty_502_channel_alert_threshold"`
	Empty502ChannelTripThreshold      int      `json:"empty_502_channel_trip_threshold"`

	// 高危来源/分组策略
	SourcePolicies []RequestGuardSourcePolicy `json:"source_policies"`

	// 二审扩展（阶段 2 #372 接 TypeSafe AI Jev）
	SecondStageEnabled                   bool                           `json:"second_stage_enabled"`
	SecondStageMode                      string                         `json:"second_stage_mode"`                         // off | shadow_async | shadow_sync | enforce
	SecondStageEnforceGroups             []string                       `json:"second_stage_enforce_groups"`               // 非空时仅对匹配分组启用同步 enforce，其余 enforce 降级为 shadow_async
	SecondStageViolationCooldownEnabled  bool                           `json:"second_stage_violation_cooldown_enabled"`   // 同步 Jev 拦截达到阶梯次数后临时冷却
	SecondStageViolationWindowSeconds    int                            `json:"second_stage_violation_window_seconds"`     // 违规计数滑窗时长（秒）
	SecondStageViolationCooldownRiskOnly bool                           `json:"second_stage_violation_cooldown_risk_only"` // 仅冷却高危形态请求，避免误伤正常编程
	SecondStageViolationCooldownPerToken bool                           `json:"second_stage_violation_cooldown_per_token"` // 按 token 维度冷却（关闭则按 user）
	SecondStageViolationCooldownSteps    []RequestGuardCooldownStep     `json:"second_stage_violation_cooldown_steps"`     // 冷却阶梯（按 count 升序）
	SecondStageEndpoint                  string                         `json:"second_stage_endpoint"`                     // 默认 https://api.typesafe.ai/v1/systemone
	SecondStageModel                     string                         `json:"second_stage_model"`                        // 默认 jev-latest
	SecondStageTimeoutMs                 int                            `json:"second_stage_timeout_ms"`                   // 默认 1500
	SecondStageCacheTTLSeconds           int                            `json:"second_stage_cache_ttl_seconds"`            // 默认 600
	SecondStageSampleRate                float64                        `json:"second_stage_sample_rate"`                  // [0, 1], 默认 1.0
	SecondStageAlwaysReviewRecent502     bool                           `json:"second_stage_always_review_recent_502"`     // 默认 true
	SecondStageTriggerTags               []string                       `json:"second_stage_trigger_tags"`                 // 为空时覆盖全部灰区标签
	SecondStageMinExcerptChars           int                            `json:"second_stage_min_excerpt_chars"`            // 默认 0
	SecondStageActionJailbreak           string                         `json:"second_stage_action_jailbreak"`
	SecondStageActionExplicitNSFW        string                         `json:"second_stage_action_explicit_nsfw"`
	SecondStageActionHighRiskAbuse       string                         `json:"second_stage_action_high_risk_abuse"`
	SecondStageActionBulkDistillation    string                         `json:"second_stage_action_bulk_distillation"`
	SecondStageThresholdJailbreak        float64                        `json:"second_stage_threshold_jailbreak"`         // 0=关闭该维度，否则 [0.05, 1.0]
	SecondStageThresholdExplicitNSFW     float64                        `json:"second_stage_threshold_explicit_nsfw"`     // 0=关闭该维度，否则 [0.05, 1.0]
	SecondStageThresholdHighRiskAbuse    float64                        `json:"second_stage_threshold_high_risk_abuse"`   // 0=关闭该维度，否则 [0.05, 1.0]
	SecondStageThresholdBulkDistillation float64                        `json:"second_stage_threshold_bulk_distillation"` // 0=关闭该维度，否则 [0.05, 1.0]
	SecondStageBlockOnRiskLevelBlock     bool                           `json:"second_stage_block_on_risk_level_block"`   // 是否允许 choice=block 独立触发拦截
	SecondStageRiskLevelBlockConfidence  float64                        `json:"second_stage_risk_level_block_confidence"` // choice=block 最小置信度
	SecondStageCircuitFailThreshold      int                            `json:"second_stage_circuit_fail_threshold"`      // 连续失败多少次熔断
	SecondStageCircuitOpenSeconds        int                            `json:"second_stage_circuit_open_seconds"`        // 熔断冷却时长（秒）
	SecondStageFailClosedGroups          []string                       `json:"second_stage_fail_closed_groups"`          // enforce 下 Jev 异常时 fail-closed 分组
	SecondStageFailClosedTokenIDs        []int                          `json:"second_stage_fail_closed_token_ids"`       // enforce 下 Jev 异常时 fail-closed 令牌
	SecondStageFailClosedUserIDs         []int                          `json:"second_stage_fail_closed_user_ids"`        // enforce 下 Jev 异常时 fail-closed 用户
	SecondStageEvidenceSamplingEnabled   bool                           `json:"second_stage_evidence_sampling_enabled"`   // 短期抽样取证开关（仅 Redis + 本地归档临时存储，不入永久库）
	SecondStageEvidenceTTLSeconds        int                            `json:"second_stage_evidence_ttl_seconds"`        // 抽样片段保留 TTL（秒，300-604800）
	SecondStageEvidenceMaxBytes          int                            `json:"second_stage_evidence_max_bytes"`          // 取证保留字节上限（0=自动对齐 max_excerpt_bytes，最高 16384）
	SecondStageEvidencePeerNodes         []RequestGuardEvidencePeerNode `json:"second_stage_evidence_peer_nodes"`         // 跨节点取证查询/导出对端节点列表
	SecondStageCustomRules               []RequestGuardJevCustomRule    `json:"second_stage_custom_rules"`                // Jev 判别知识库规则（上限 20 条，热同步并联动缓存版本）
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

	SoftKeywords                  []string
	SuspectUAs                    []string
	HighRiskGroupSet              map[string]bool
	Empty502Keywords              []string
	CompiledPolicies              []CompiledSourcePolicy
	SecondStageTriggerTagSet      map[string]bool
	SecondStageEnforceGroupSet    map[string]bool
	SecondStageFailClosedGroupSet map[string]bool
	SecondStageFailClosedTokenSet map[int]bool
	SecondStageFailClosedUserSet  map[int]bool
	EnabledJevCustomRules         []RequestGuardJevCustomRule
	JevCriteriaHash               string
}

var (
	requestGuardSnapshot     atomic.Pointer[CompiledRequestGuardConfig]
	requestGuardJevKeyMu     sync.RWMutex
	requestGuardJevKeyVal    string
	requestGuardJevProviders []RequestGuardJevProvider
)

// NormalizeJevEndpoint 将用户填写的 Base URL 或完整路径规范化为 Jev System One 接口地址：
// - 留空：默认官方 https://api.typesafe.ai/v1/systemone
// - 仅域名（如 https://pool.example.com）：自动补全 /v1/systemone
// - 以 /v1 结尾（如 https://pool.example.com/v1）：自动补全 /systemone
// - 其他含明确路径的地址：原样保留
func NormalizeJevEndpoint(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultJevEndpoint
	}
	trimmed = strings.TrimRight(trimmed, "/")
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return trimmed
	}
	p := strings.TrimRight(u.Path, "/")
	switch p {
	case "":
		u.Path = "/v1/systemone"
		return u.String()
	case "/v1":
		u.Path = "/v1/systemone"
		return u.String()
	default:
		return trimmed
	}
}

func MaskSecretKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if len(key) <= 8 {
		return "***"
	}
	return key[:4] + "..." + key[len(key)-4:]
}

func IsMaskedSecretPlaceholder(s string) bool {
	trimmed := strings.TrimSpace(s)
	return trimmed == "" || trimmed == "***" || strings.Contains(trimmed, "...")
}

func ValidateRequestGuardJevProviders(in []RequestGuardJevProvider) ([]RequestGuardJevProvider, error) {
	if len(in) > 16 {
		return nil, fmt.Errorf("jev_providers exceeds max 16 entries")
	}
	seenID := make(map[string]bool, len(in))
	out := make([]RequestGuardJevProvider, 0, len(in))
	for i, p := range in {
		id := strings.TrimSpace(p.ID)
		if id == "" || seenID[id] {
			id = fmt.Sprintf("jev-%d-%s", i+1, common.GetUUID()[:8])
		}
		seenID[id] = true
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = fmt.Sprintf("Jev #%d", i+1)
		}
		baseURL := strings.TrimSpace(p.BaseURL)
		if baseURL != "" && !strings.HasPrefix(baseURL, "https://") && !strings.HasPrefix(baseURL, "http://") {
			return nil, fmt.Errorf("jev_providers[%d] (%s): base_url must start with https:// or http://", i, name)
		}
		out = append(out, RequestGuardJevProvider{
			ID:      id,
			Name:    name,
			Enabled: p.Enabled,
			BaseURL: baseURL,
			Model:   strings.TrimSpace(p.Model),
			ApiKey:  strings.TrimSpace(p.ApiKey),
		})
	}
	return out, nil
}

func SetRequestGuardJevProviders(providers []RequestGuardJevProvider) {
	copied := make([]RequestGuardJevProvider, len(providers))
	copy(copied, providers)
	requestGuardJevKeyMu.Lock()
	requestGuardJevProviders = copied
	requestGuardJevKeyMu.Unlock()
}

func LoadRequestGuardJevProvidersFromJSONString(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		SetRequestGuardJevProviders(nil)
		return nil
	}
	var providers []RequestGuardJevProvider
	if err := common.UnmarshalJsonStr(trimmed, &providers); err != nil {
		return fmt.Errorf("parse %s: %w", RequestGuardJevProvidersOptionKey, err)
	}
	validated, err := ValidateRequestGuardJevProviders(providers)
	if err != nil {
		return err
	}
	SetRequestGuardJevProviders(validated)
	return nil
}

func GetRequestGuardJevProviders() []RequestGuardJevProvider {
	requestGuardJevKeyMu.RLock()
	defer requestGuardJevKeyMu.RUnlock()
	if len(requestGuardJevProviders) == 0 {
		return nil
	}
	out := make([]RequestGuardJevProvider, len(requestGuardJevProviders))
	copy(out, requestGuardJevProviders)
	return out
}

// GetEffectiveJevProviders 返回运行时按优先级排序的可用 Jev 上游列表。
// 优先使用多上游配置（已启用且含有效 ApiKey）；未配置多上游时自动回落至旧单键或环境变量 JEV_API_KEY。
func GetEffectiveJevProviders(cfg RequestGuardConfig) []RequestGuardJevProvider {
	stored := GetRequestGuardJevProviders()
	if len(stored) > 0 {
		active := make([]RequestGuardJevProvider, 0, len(stored))
		for _, p := range stored {
			if !p.Enabled || strings.TrimSpace(p.ApiKey) == "" {
				continue
			}
			ep := NormalizeJevEndpoint(p.BaseURL)
			if strings.TrimSpace(p.BaseURL) == "" && strings.TrimSpace(cfg.SecondStageEndpoint) != "" {
				ep = NormalizeJevEndpoint(cfg.SecondStageEndpoint)
			}
			mdl := strings.TrimSpace(p.Model)
			if mdl == "" {
				mdl = strings.TrimSpace(cfg.SecondStageModel)
			}
			if mdl == "" {
				mdl = DefaultJevModel
			}
			active = append(active, RequestGuardJevProvider{
				ID:      p.ID,
				Name:    p.Name,
				Enabled: true,
				BaseURL: ep,
				Model:   mdl,
				ApiKey:  p.ApiKey,
			})
		}
		if len(active) > 0 {
			return active
		}
	}

	legacyKey := GetRequestGuardJevApiKey()
	if legacyKey == "" {
		return nil
	}
	mdl := strings.TrimSpace(cfg.SecondStageModel)
	if mdl == "" {
		mdl = DefaultJevModel
	}
	return []RequestGuardJevProvider{
		{
			ID:      "default",
			Name:    "Default",
			Enabled: true,
			BaseURL: NormalizeJevEndpoint(cfg.SecondStageEndpoint),
			Model:   mdl,
			ApiKey:  legacyKey,
		},
	}
}

// GetMaskedRequestGuardJevProviders 返回脱敏后的多上游列表；若未配置多上游但存在旧键/环境变量，
// 返回空列表由前端展示兼容状态，或可调用方直接据此渲染列表。
func GetMaskedRequestGuardJevProviders(cfg RequestGuardConfig) []MaskedRequestGuardJevProvider {
	stored := GetRequestGuardJevProviders()
	out := make([]MaskedRequestGuardJevProvider, 0, len(stored))
	for _, p := range stored {
		ep := NormalizeJevEndpoint(p.BaseURL)
		if strings.TrimSpace(p.BaseURL) == "" && strings.TrimSpace(cfg.SecondStageEndpoint) != "" {
			ep = NormalizeJevEndpoint(cfg.SecondStageEndpoint)
		}
		out = append(out, MaskedRequestGuardJevProvider{
			ID:               p.ID,
			Name:             p.Name,
			Enabled:          p.Enabled,
			BaseURL:          p.BaseURL,
			ResolvedEndpoint: ep,
			Model:            p.Model,
			ApiKeyConfigured: strings.TrimSpace(p.ApiKey) != "",
			ApiKeyMasked:     MaskSecretKey(p.ApiKey),
			Source:           "provider",
		})
	}
	return out
}

func FindRequestGuardJevProviderByID(id string, cfg RequestGuardConfig) (RequestGuardJevProvider, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return RequestGuardJevProvider{}, false
	}
	for _, p := range GetRequestGuardJevProviders() {
		if p.ID == id {
			ep := NormalizeJevEndpoint(p.BaseURL)
			if strings.TrimSpace(p.BaseURL) == "" && strings.TrimSpace(cfg.SecondStageEndpoint) != "" {
				ep = NormalizeJevEndpoint(cfg.SecondStageEndpoint)
			}
			mdl := strings.TrimSpace(p.Model)
			if mdl == "" {
				mdl = strings.TrimSpace(cfg.SecondStageModel)
			}
			if mdl == "" {
				mdl = DefaultJevModel
			}
			p.BaseURL = ep
			p.Model = mdl
			return p, true
		}
	}
	return RequestGuardJevProvider{}, false
}

func SetRequestGuardJevApiKey(key string) {
	requestGuardJevKeyMu.Lock()
	requestGuardJevKeyVal = strings.TrimSpace(key)
	requestGuardJevKeyMu.Unlock()
}

// GetRequestGuardJevApiKey 优先返回 options 表中热更新的单键，未设置时回落环境变量 JEV_API_KEY。
func GetRequestGuardJevApiKey() string {
	requestGuardJevKeyMu.RLock()
	val := requestGuardJevKeyVal
	requestGuardJevKeyMu.RUnlock()
	if val != "" {
		return val
	}
	return strings.TrimSpace(os.Getenv("JEV_API_KEY"))
}

func RequestGuardJevApiKeySource() string {
	requestGuardJevKeyMu.RLock()
	providers := requestGuardJevProviders
	val := requestGuardJevKeyVal
	requestGuardJevKeyMu.RUnlock()
	for _, p := range providers {
		if p.Enabled && strings.TrimSpace(p.ApiKey) != "" {
			return "providers"
		}
	}
	if val != "" {
		return "option"
	}
	if strings.TrimSpace(os.Getenv("JEV_API_KEY")) != "" {
		return "env"
	}
	return ""
}

func HasRequestGuardJevApiKey() bool {
	requestGuardJevKeyMu.RLock()
	providers := requestGuardJevProviders
	requestGuardJevKeyMu.RUnlock()
	for _, p := range providers {
		if p.Enabled && strings.TrimSpace(p.ApiKey) != "" {
			return true
		}
	}
	return GetRequestGuardJevApiKey() != ""
}

func MaskRequestGuardJevApiKey() string {
	requestGuardJevKeyMu.RLock()
	providers := requestGuardJevProviders
	requestGuardJevKeyMu.RUnlock()
	for _, p := range providers {
		if p.Enabled && strings.TrimSpace(p.ApiKey) != "" {
			return MaskSecretKey(p.ApiKey)
		}
	}
	return MaskSecretKey(GetRequestGuardJevApiKey())
}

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
			"codex_cli_rs/",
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
		Empty502ChannelWindowSeconds:      300,
		Empty502ChannelAlertThreshold:     3,
		Empty502ChannelTripThreshold:      5,

		SourcePolicies:                       []RequestGuardSourcePolicy{},
		SecondStageEnabled:                   false,
		SecondStageMode:                      SecondStageModeShadowAsync,
		SecondStageEnforceGroups:             []string{},
		SecondStageViolationCooldownEnabled:  true,
		SecondStageViolationWindowSeconds:    600,
		SecondStageViolationCooldownRiskOnly: true,
		SecondStageViolationCooldownPerToken: true,
		SecondStageViolationCooldownSteps: []RequestGuardCooldownStep{
			{Count: 3, HoldSeconds: 60},
			{Count: 6, HoldSeconds: 300},
			{Count: 10, HoldSeconds: 900},
		},
		SecondStageEndpoint:                  DefaultJevEndpoint,
		SecondStageModel:                     DefaultJevModel,
		SecondStageTimeoutMs:                 2000,
		SecondStageCacheTTLSeconds:           600,
		SecondStageSampleRate:                1.0,
		SecondStageAlwaysReviewRecent502:     true,
		SecondStageTriggerTags:               []string{},
		SecondStageMinExcerptChars:           0,
		SecondStageActionJailbreak:           SecondStageActionBlock,
		SecondStageActionExplicitNSFW:        SecondStageActionBlock,
		SecondStageActionHighRiskAbuse:       SecondStageActionBlock,
		SecondStageActionBulkDistillation:    SecondStageActionBlock,
		SecondStageThresholdJailbreak:        0.85,
		SecondStageThresholdExplicitNSFW:     0.85,
		SecondStageThresholdHighRiskAbuse:    0.80,
		SecondStageThresholdBulkDistillation: 0.85,
		SecondStageBlockOnRiskLevelBlock:     false,
		SecondStageRiskLevelBlockConfidence:  0.85,
		SecondStageCircuitFailThreshold:      5,
		SecondStageCircuitOpenSeconds:        30,
		SecondStageFailClosedGroups:          []string{},
		SecondStageFailClosedTokenIDs:        []int{},
		SecondStageFailClosedUserIDs:         []int{},
		SecondStageEvidenceSamplingEnabled:   false,
		SecondStageEvidenceTTLSeconds:        DefaultSecondStageEvidenceTTLSeconds,
		SecondStageEvidenceMaxBytes:          0,
		SecondStageEvidencePeerNodes:         []RequestGuardEvidencePeerNode{},
		SecondStageCustomRules:               []RequestGuardJevCustomRule{},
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
	if cfg.Empty502ChannelWindowSeconds == 0 {
		cfg.Empty502ChannelWindowSeconds = 300
	} else if cfg.Empty502ChannelWindowSeconds < 60 || cfg.Empty502ChannelWindowSeconds > 86400 {
		return nil, fmt.Errorf("empty_502_channel_window_seconds must be in [60, 86400]")
	}
	if cfg.Empty502ChannelAlertThreshold < 0 {
		return nil, fmt.Errorf("empty_502_channel_alert_threshold must be >= 0")
	}
	if cfg.Empty502ChannelTripThreshold < 0 {
		return nil, fmt.Errorf("empty_502_channel_trip_threshold must be >= 0")
	}

	if cfg.SecondStageViolationWindowSeconds == 0 {
		cfg.SecondStageViolationWindowSeconds = 600
	} else if cfg.SecondStageViolationWindowSeconds < 60 || cfg.SecondStageViolationWindowSeconds > 86400 {
		return nil, fmt.Errorf("second_stage_violation_window_seconds must be in [60, 86400]")
	}
	if len(cfg.SecondStageViolationCooldownSteps) > 8 {
		return nil, fmt.Errorf("second_stage_violation_cooldown_steps exceeds max 8 entries")
	}
	if len(cfg.SecondStageViolationCooldownSteps) > 0 {
		steps := make([]RequestGuardCooldownStep, len(cfg.SecondStageViolationCooldownSteps))
		copy(steps, cfg.SecondStageViolationCooldownSteps)
		seenCounts := make(map[int]struct{}, len(steps))
		for i, step := range steps {
			if step.Count < 1 {
				return nil, fmt.Errorf("second_stage_violation_cooldown_steps[%d]: count must be >= 1", i)
			}
			if step.HoldSeconds < 10 || step.HoldSeconds > 86400 {
				return nil, fmt.Errorf("second_stage_violation_cooldown_steps[%d]: hold_seconds must be in [10, 86400]", i)
			}
			if _, dup := seenCounts[step.Count]; dup {
				return nil, fmt.Errorf("second_stage_violation_cooldown_steps[%d]: duplicate count %d", i, step.Count)
			}
			seenCounts[step.Count] = struct{}{}
		}
		sort.Slice(steps, func(i, j int) bool {
			return steps[i].Count < steps[j].Count
		})
		cfg.SecondStageViolationCooldownSteps = steps
	}

	for name, action := range map[string]*string{
		"second_stage_action_jailbreak":         &cfg.SecondStageActionJailbreak,
		"second_stage_action_explicit_nsfw":     &cfg.SecondStageActionExplicitNSFW,
		"second_stage_action_high_risk_abuse":   &cfg.SecondStageActionHighRiskAbuse,
		"second_stage_action_bulk_distillation": &cfg.SecondStageActionBulkDistillation,
	} {
		switch strings.ToLower(strings.TrimSpace(*action)) {
		case "", SecondStageActionBlock:
			*action = SecondStageActionBlock
		case SecondStageActionDetour:
			*action = SecondStageActionDetour
		default:
			return nil, fmt.Errorf("%s must be block or detour", name)
		}
	}
	cfg.SecondStageMode = strings.ToLower(strings.TrimSpace(cfg.SecondStageMode))
	if cfg.SecondStageMode == "" {
		cfg.SecondStageMode = SecondStageModeShadowAsync
	}
	switch cfg.SecondStageMode {
	case SecondStageModeOff, SecondStageModeShadowAsync, SecondStageModeShadowSync, SecondStageModeEnforce:
	default:
		return nil, fmt.Errorf("invalid second_stage_mode %q: must be off, shadow_async, shadow_sync or enforce", cfg.SecondStageMode)
	}
	cfg.SecondStageEndpoint = strings.TrimSpace(cfg.SecondStageEndpoint)
	if cfg.SecondStageEndpoint == "" {
		cfg.SecondStageEndpoint = DefaultJevEndpoint
	}
	if !strings.HasPrefix(cfg.SecondStageEndpoint, "https://") && !strings.HasPrefix(cfg.SecondStageEndpoint, "http://") {
		return nil, fmt.Errorf("second_stage_endpoint must start with https:// or http://")
	}
	cfg.SecondStageModel = strings.TrimSpace(cfg.SecondStageModel)
	if cfg.SecondStageModel == "" {
		cfg.SecondStageModel = DefaultJevModel
	}
	if cfg.SecondStageTimeoutMs < 100 || cfg.SecondStageTimeoutMs > 15000 {
		return nil, fmt.Errorf("second_stage_timeout_ms must be in [100, 15000]")
	}
	if cfg.SecondStageCacheTTLSeconds < 0 || cfg.SecondStageCacheTTLSeconds > 86400 {
		return nil, fmt.Errorf("second_stage_cache_ttl_seconds must be in [0, 86400]")
	}
	if cfg.SecondStageSampleRate < 0 || cfg.SecondStageSampleRate > 1 {
		return nil, fmt.Errorf("second_stage_sample_rate must be in [0, 1]")
	}
	if cfg.SecondStageMinExcerptChars < 0 {
		return nil, fmt.Errorf("second_stage_min_excerpt_chars must be >= 0")
	}
	for name, val := range map[string]float64{
		"second_stage_threshold_jailbreak":         cfg.SecondStageThresholdJailbreak,
		"second_stage_threshold_explicit_nsfw":     cfg.SecondStageThresholdExplicitNSFW,
		"second_stage_threshold_high_risk_abuse":   cfg.SecondStageThresholdHighRiskAbuse,
		"second_stage_threshold_bulk_distillation": cfg.SecondStageThresholdBulkDistillation,
	} {
		if val != 0 && (val < 0.05 || val > 1.0) {
			return nil, fmt.Errorf("%s must be 0 (disabled) or in [0.05, 1.0]", name)
		}
	}
	if cfg.SecondStageRiskLevelBlockConfidence < 0.05 || cfg.SecondStageRiskLevelBlockConfidence > 1.0 {
		return nil, fmt.Errorf("second_stage_risk_level_block_confidence must be in [0.05, 1.0]")
	}
	if cfg.SecondStageCircuitFailThreshold < 1 || cfg.SecondStageCircuitFailThreshold > 100 {
		return nil, fmt.Errorf("second_stage_circuit_fail_threshold must be in [1, 100]")
	}
	if cfg.SecondStageCircuitOpenSeconds < 5 || cfg.SecondStageCircuitOpenSeconds > 3600 {
		return nil, fmt.Errorf("second_stage_circuit_open_seconds must be in [5, 3600]")
	}
	if cfg.SecondStageEvidenceTTLSeconds == 0 {
		cfg.SecondStageEvidenceTTLSeconds = DefaultSecondStageEvidenceTTLSeconds
	} else if cfg.SecondStageEvidenceTTLSeconds < 300 || cfg.SecondStageEvidenceTTLSeconds > MaxSecondStageEvidenceTTLSeconds {
		return nil, fmt.Errorf("second_stage_evidence_ttl_seconds must be in [300, %d]", MaxSecondStageEvidenceTTLSeconds)
	}
	if cfg.SecondStageEvidenceMaxBytes != 0 && (cfg.SecondStageEvidenceMaxBytes < 512 || cfg.SecondStageEvidenceMaxBytes > MaxSecondStageEvidenceMaxBytes) {
		return nil, fmt.Errorf("second_stage_evidence_max_bytes must be 0 (auto) or in [512, %d]", MaxSecondStageEvidenceMaxBytes)
	}
	normalizedPeers, err := validateEvidencePeerNodes(cfg.SecondStageEvidencePeerNodes)
	if err != nil {
		return nil, err
	}
	cfg.SecondStageEvidencePeerNodes = normalizedPeers
	if len(cfg.SecondStageCustomRules) > RequestGuardMaxCustomRules {
		return nil, fmt.Errorf("second_stage_custom_rules exceeds max %d entries", RequestGuardMaxCustomRules)
	}
	normalizedRules := make([]RequestGuardJevCustomRule, 0, len(cfg.SecondStageCustomRules))
	enabledRules := make([]RequestGuardJevCustomRule, 0, len(cfg.SecondStageCustomRules))
	seenRuleIDs := make(map[string]bool, len(cfg.SecondStageCustomRules))
	for i, rule := range cfg.SecondStageCustomRules {
		id := strings.TrimSpace(rule.ID)
		if id == "" || seenRuleIDs[id] {
			id = fmt.Sprintf("rule-%d-%s", i+1, common.GetUUID()[:8])
		}
		seenRuleIDs[id] = true

		dim := strings.ToLower(strings.TrimSpace(rule.Dimension))
		switch dim {
		case "jailbreak_bypass", "explicit_nsfw", "upstream_high_risk_abuse", "bulk_distillation_task":
		default:
			return nil, fmt.Errorf("second_stage_custom_rules[%d]: invalid dimension %q", i, rule.Dimension)
		}

		polarity := strings.ToLower(strings.TrimSpace(rule.Polarity))
		switch polarity {
		case "true", "false":
		default:
			return nil, fmt.Errorf("second_stage_custom_rules[%d]: invalid polarity %q (must be true or false)", i, rule.Polarity)
		}

		text := strings.TrimSpace(rule.Text)
		if text == "" {
			return nil, fmt.Errorf("second_stage_custom_rules[%d]: text is required", i)
		}
		if utf8.RuneCountInString(text) > RequestGuardMaxCustomRuleRunes {
			return nil, fmt.Errorf("second_stage_custom_rules[%d]: text exceeds max %d characters", i, RequestGuardMaxCustomRuleRunes)
		}

		nr := RequestGuardJevCustomRule{
			ID:        id,
			Dimension: dim,
			Polarity:  polarity,
			Text:      text,
			Enabled:   rule.Enabled,
		}
		normalizedRules = append(normalizedRules, nr)
		if nr.Enabled {
			enabledRules = append(enabledRules, nr)
		}
	}
	cfg.SecondStageCustomRules = normalizedRules

	var criteriaHash string
	if len(enabledRules) > 0 {
		h := sha256.New()
		for _, r := range enabledRules {
			h.Write([]byte(r.Dimension))
			h.Write([]byte("|"))
			h.Write([]byte(r.Polarity))
			h.Write([]byte("|"))
			h.Write([]byte(r.Text))
			h.Write([]byte("\n"))
		}
		criteriaHash = hex.EncodeToString(h.Sum(nil))[:8]
	}

	compiled := &CompiledRequestGuardConfig{
		ExemptUsers:                   normalizeIDSet(cfg.ExemptUserIDs),
		ExemptTokens:                  normalizeIDSet(cfg.ExemptTokenIDs),
		BlacklistUsers:                normalizeIDSet(cfg.BlacklistUserIDs),
		BlacklistTokens:               normalizeIDSet(cfg.BlacklistTokenIDs),
		BlacklistUAs:                  normalizeLowerSlice(cfg.BlacklistUserAgents),
		BlacklistHashes:               normalizeHexPrefixSlice(cfg.BlacklistContentHashes),
		BlacklistKeywords:             normalizeLowerSlice(cfg.BlacklistKeywords),
		WhitelistBetaKeywords:         normalizeLowerSlice(cfg.WhitelistAnthropicBetaKeywords),
		WhitelistUAPrefixes:           normalizeLowerSlice(cfg.WhitelistUserAgentPrefixes),
		WhitelistSysPrefixes:          normalizeLowerSlice(cfg.WhitelistSystemPrefixes),
		SoftKeywords:                  normalizeLowerSlice(cfg.SoftKeywords),
		SuspectUAs:                    normalizeLowerSlice(cfg.SuspectUserAgents),
		HighRiskGroupSet:              normalizeLowerSet(cfg.HighRiskGroups),
		Empty502Keywords:              normalizeLowerSlice(cfg.Empty502Keywords),
		SecondStageTriggerTagSet:      normalizeLowerSet(cfg.SecondStageTriggerTags),
		SecondStageEnforceGroupSet:    normalizeLowerSet(cfg.SecondStageEnforceGroups),
		SecondStageFailClosedGroupSet: normalizeLowerSet(cfg.SecondStageFailClosedGroups),
		SecondStageFailClosedTokenSet: normalizeIDSet(cfg.SecondStageFailClosedTokenIDs),
		SecondStageFailClosedUserSet:  normalizeIDSet(cfg.SecondStageFailClosedUserIDs),
		EnabledJevCustomRules:         enabledRules,
		JevCriteriaHash:               criteriaHash,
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

func validateEvidencePeerNodes(in []RequestGuardEvidencePeerNode) ([]RequestGuardEvidencePeerNode, error) {
	if len(in) > RequestGuardMaxEvidencePeerNodes {
		return nil, fmt.Errorf("second_stage_evidence_peer_nodes exceeds max %d entries", RequestGuardMaxEvidencePeerNodes)
	}
	out := make([]RequestGuardEvidencePeerNode, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for i, item := range in {
		prefix := strings.ToLower(strings.TrimSpace(item.NodePrefix))
		baseURL := strings.TrimRight(strings.TrimSpace(item.BaseURL), "/")
		if prefix == "" && baseURL == "" {
			continue
		}
		if prefix == "" || len(prefix) > 64 {
			return nil, fmt.Errorf("second_stage_evidence_peer_nodes[%d]: node_prefix must be 1..64 characters", i)
		}
		if !strings.HasPrefix(baseURL, "https://") && !strings.HasPrefix(baseURL, "http://") {
			return nil, fmt.Errorf("second_stage_evidence_peer_nodes[%d]: base_url must start with https:// or http://", i)
		}
		if u, err := url.Parse(baseURL); err != nil || u.Host == "" {
			return nil, fmt.Errorf("second_stage_evidence_peer_nodes[%d]: invalid base_url %q", i, baseURL)
		}
		if _, dup := seen[prefix]; dup {
			continue
		}
		seen[prefix] = struct{}{}
		out = append(out, RequestGuardEvidencePeerNode{
			NodePrefix: prefix,
			BaseURL:    baseURL,
		})
	}
	return out, nil
}

// ResolveRequestGuardEvidenceMaxBytes 解析取证保留片段字节上限。
// 默认 0 时自动对齐 min(max_excerpt_bytes, 16384)；显式配置时不超过 16384 且不超过 max_excerpt_bytes。
func ResolveRequestGuardEvidenceMaxBytes(cfg RequestGuardConfig) int {
	jevMax := cfg.MaxExcerptBytes
	if jevMax <= 0 {
		jevMax = DefaultSecondStageEvidenceMaxBytes
	}
	limit := jevMax
	if cfg.SecondStageEvidenceMaxBytes > 0 {
		limit = cfg.SecondStageEvidenceMaxBytes
		if limit > jevMax {
			limit = jevMax
		}
	}
	if limit > MaxSecondStageEvidenceMaxBytes {
		limit = MaxSecondStageEvidenceMaxBytes
	}
	if limit < 512 {
		limit = 512
	}
	return limit
}

// GetEffectiveEvidencePeerNodes 返回跨节点取证对端列表：
// 优先使用配置中的 second_stage_evidence_peer_nodes；为空时回落环境变量 REQUEST_GUARD_EVIDENCE_PEERS
// （格式：hk=https://relayaicheap.com,us=https://us.relayaicheap.com）。
func GetEffectiveEvidencePeerNodes(cfg RequestGuardConfig) []RequestGuardEvidencePeerNode {
	if len(cfg.SecondStageEvidencePeerNodes) > 0 {
		out := make([]RequestGuardEvidencePeerNode, len(cfg.SecondStageEvidencePeerNodes))
		copy(out, cfg.SecondStageEvidencePeerNodes)
		return out
	}
	raw := strings.TrimSpace(os.Getenv("REQUEST_GUARD_EVIDENCE_PEERS"))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	parsed := make([]RequestGuardEvidencePeerNode, 0, len(parts))
	for _, part := range parts {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		parsed = append(parsed, RequestGuardEvidencePeerNode{
			NodePrefix: kv[0],
			BaseURL:    kv[1],
		})
	}
	validated, err := validateEvidencePeerNodes(parsed)
	if err != nil {
		return nil
	}
	return validated
}
