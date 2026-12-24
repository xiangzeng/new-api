package service

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/usageanomaly"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/samber/hot"
)

const (
	RequestGuardDecisionAllowExempt    = "allow_exempt"
	RequestGuardDecisionAllowWhitelist = "allow_whitelist"
	RequestGuardDecisionAllowClean     = "allow_clean"
	RequestGuardDecisionGrayTagged     = "gray_tagged"
	RequestGuardDecisionRateLimited    = "rate_limited"
	RequestGuardDecisionBlocked        = "blocked"
)

// RequestGuardReviewInput 阶段 2（#372 Jev）二审输入载荷，已完成首尾裁剪与归一化哈希。
type RequestGuardReviewInput struct {
	RequestID           string
	UserID              int
	TokenID             int
	Group               string
	Model               string
	Format              types.RelayFormat
	UserAgent           string
	RiskTags            []string
	ContentHash         string
	SystemExcerpt       string
	UserExcerpt         string
	Shape               RequestGuardShape
	RecentEmpty502User  int64
	RecentEmpty502Token int64
}

// RequestGuardReviewVerdict 二审判定结果。
type RequestGuardReviewVerdict struct {
	Reviewer   string             `json:"reviewer,omitempty"`
	Decision   string             `json:"decision,omitempty"` // allow | shadow_flag | block | detour
	DetourTags []string           `json:"detour_tags,omitempty"`
	RiskLevel  string             `json:"risk_level,omitempty"`
	Scores     map[string]float64 `json:"scores,omitempty"`
	Cached     bool               `json:"cached,omitempty"`
	LatencyMs  int64              `json:"latency_ms,omitempty"`
	Reason     string             `json:"reason,omitempty"`
}

// SecondStageReviewer 二阶段审核扩展接口（阶段 1 默认 Noop，阶段 2 接入 TypeSafe AI Jev）。
type SecondStageReviewer interface {
	Name() string
	Review(ctx context.Context, input RequestGuardReviewInput) (*RequestGuardReviewVerdict, error)
}

type noopSecondStageReviewer struct{}

func (noopSecondStageReviewer) Name() string { return "noop" }
func (noopSecondStageReviewer) Review(_ context.Context, _ RequestGuardReviewInput) (*RequestGuardReviewVerdict, error) {
	return nil, nil
}

var (
	secondStageReviewerMu sync.RWMutex
	secondStageReviewer   SecondStageReviewer = noopSecondStageReviewer{}
)

// RegisterSecondStageReviewer 注册二阶段审核器（传 nil 恢复为 noop）。
func RegisterSecondStageReviewer(r SecondStageReviewer) {
	secondStageReviewerMu.Lock()
	defer secondStageReviewerMu.Unlock()
	if r == nil {
		secondStageReviewer = noopSecondStageReviewer{}
		return
	}
	secondStageReviewer = r
}

func GetSecondStageReviewer() SecondStageReviewer {
	secondStageReviewerMu.RLock()
	defer secondStageReviewerMu.RUnlock()
	return secondStageReviewer
}

// RequestGuardResult 单次请求的初筛与空完成联动结果，存入 gin.Context 并挂入日志 admin_info。
type RequestGuardResult struct {
	Decision            string                     `json:"decision"`
	Mode                string                     `json:"mode,omitempty"`
	RiskTags            []string                   `json:"risk_tags,omitempty"`
	MatchedRules        []string                   `json:"matched_rules,omitempty"`
	ClientTag           string                     `json:"client_tag,omitempty"`
	PolicyName          string                     `json:"policy_name,omitempty"`
	ContentHashPrefix   string                     `json:"content_hash,omitempty"`
	Shape               RequestGuardShape          `json:"shape"`
	RecentEmpty502User  int64                      `json:"recent_empty_502_user,omitempty"`
	RecentEmpty502Token int64                      `json:"recent_empty_502_token,omitempty"`
	Empty502RetryCapped bool                       `json:"empty_502_retry_capped,omitempty"`
	Empty502Attempts    int                        `json:"empty_502_attempts,omitempty"`
	SecondStage         *RequestGuardReviewVerdict `json:"second_stage,omitempty"`

	// 内部字段：不序列化进 admin_info
	fullContentHash   string
	cachedSysExcerpt  string
	cachedUserExcerpt string
	cachedFormat      types.RelayFormat
	cachedGroup       string
	cachedUsername    string
	cachedTokenName   string
	cachedUserID      int
	cachedTokenID     int
	mu                sync.Mutex
}

func (r *RequestGuardResult) IsRisky() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.RiskTags) > 0
}

// HasIntrinsicRiskShape 返回请求本身是否命中高危形态/软关键词/可疑来源（不含 recent_empty_502 历史标签），
// 用于空完成 502 冷却计数与冷却触发判定，避免流式正常请求撞到死号时反噬误冷却。
func (r *RequestGuardResult) HasIntrinsicRiskShape() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return hasNonEmpty502RiskShape(r.RiskTags)
}

func (r *RequestGuardResult) ContentHash() string {
	if r == nil {
		return ""
	}
	return r.fullContentHash
}

// SetSecondStage 线程安全写入二审判定结果（供 shadow_async 后台协程安全回填）。
func (r *RequestGuardResult) SetSecondStage(verdict *RequestGuardReviewVerdict) {
	if r == nil || verdict == nil {
		return
	}
	copied := *verdict
	copied.DetourTags = append([]string(nil), verdict.DetourTags...)
	if len(verdict.Scores) > 0 {
		copied.Scores = make(map[string]float64, len(verdict.Scores))
		for k, v := range verdict.Scores {
			copied.Scores[k] = v
		}
	}
	r.mu.Lock()
	r.SecondStage = &copied
	r.mu.Unlock()
}

func (r *RequestGuardResult) HasSecondStage() bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.SecondStage != nil
}

func (r *RequestGuardResult) GetSecondStage() *RequestGuardReviewVerdict {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.SecondStage == nil {
		return nil
	}
	copied := *r.SecondStage
	copied.DetourTags = append([]string(nil), r.SecondStage.DetourTags...)
	if len(r.SecondStage.Scores) > 0 {
		copied.Scores = make(map[string]float64, len(r.SecondStage.Scores))
		for k, v := range r.SecondStage.Scores {
			copied.Scores[k] = v
		}
	}
	return &copied
}

func (r *RequestGuardResult) addRiskTag(tag string) {
	if tag == "" {
		return
	}
	for _, existing := range r.RiskTags {
		if existing == tag {
			return
		}
	}
	r.RiskTags = append(r.RiskTags, tag)
}

func (r *RequestGuardResult) addMatchedRule(rule string) {
	if rule == "" {
		return
	}
	for _, existing := range r.MatchedRules {
		if existing == rule {
			return
		}
	}
	r.MatchedRules = append(r.MatchedRules, rule)
}

// ToAdminInfoMap 返回可写入 logs.other.admin_info.request_guard 的精简字典（不含正文与密钥）。
func (r *RequestGuardResult) ToAdminInfoMap() map[string]any {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	m := map[string]any{
		"decision": r.Decision,
		"shape":    r.Shape,
	}
	if r.Mode != "" {
		m["mode"] = r.Mode
	}
	if len(r.RiskTags) > 0 {
		tags := make([]string, len(r.RiskTags))
		copy(tags, r.RiskTags)
		m["risk_tags"] = tags
	}
	if len(r.MatchedRules) > 0 {
		rules := make([]string, len(r.MatchedRules))
		copy(rules, r.MatchedRules)
		m["matched_rules"] = rules
	}
	if r.ClientTag != "" {
		m["client_tag"] = r.ClientTag
	}
	if r.PolicyName != "" {
		m["policy_name"] = r.PolicyName
	}
	if r.ContentHashPrefix != "" {
		m["content_hash"] = r.ContentHashPrefix
	}
	if r.RecentEmpty502User > 0 {
		m["recent_empty_502_user"] = r.RecentEmpty502User
	}
	if r.RecentEmpty502Token > 0 {
		m["recent_empty_502_token"] = r.RecentEmpty502Token
	}
	if r.Empty502RetryCapped {
		m["empty_502_retry_capped"] = true
	}
	if r.Empty502Attempts > 0 {
		m["empty_502_attempts"] = r.Empty502Attempts
	}
	if r.SecondStage != nil {
		m["second_stage"] = r.SecondStage
	}
	return m
}

var requestGuardRedisNextWarn atomic.Int64

func requestGuardFailOpen(c *gin.Context, reason string) {
	now := time.Now().Unix()
	if next := requestGuardRedisNextWarn.Load(); now >= next && requestGuardRedisNextWarn.CompareAndSwap(next, now+60) {
		logger.LogWarn(c, "request_guard: Redis unavailable ("+reason+"), fail-open")
	}
}

// Redis 滑动窗口计数脚本（60s RPM 或自定义窗口）。
var requestGuardSlideCountScript = redis.NewScript(`
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
local win = tonumber(ARGV[2]) * 1000
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - win)
redis.call('ZADD', KEYS[1], now, ARGV[1])
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[2]))
return redis.call('ZCARD', KEYS[1])
`)

// Redis 只读窗口统计脚本（不新增成员）。
var requestGuardReadWindowScript = redis.NewScript(`
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
local win = tonumber(ARGV[1]) * 1000
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - win)
return redis.call('ZCARD', KEYS[1])
`)

// Redis 告警去重锁（同用户同规则 600s 仅发一次异常事件，60s 仅打一次 warn 日志）。
var requestGuardAlertThrottleScript = redis.NewScript(`
local record, warn = 0, 0
if redis.call('SET', KEYS[1], '1', 'NX', 'EX', 600) then record = 1 end
if redis.call('SET', KEYS[2], '1', 'NX', 'EX', 60) then warn = 1 end
return {record, warn}
`)

// CheckRequestGuard 执行阶段 1 入口风控初筛。
// 返回 (result, rejectionError)；若 rejectionError != nil，中间件应直接中止请求并返回对应协议错误。
func CheckRequestGuard(c *gin.Context, format types.RelayFormat, body []byte, bodyTooLarge bool) (*RequestGuardResult, *types.NewAPIError) {
	compiled := operation_setting.GetRequestGuardConfig()
	return checkRequestGuardWithConfig(c, format, body, bodyTooLarge, compiled, enqueueRequestGuardFinding)
}

func checkRequestGuardWithConfig(
	c *gin.Context,
	format types.RelayFormat,
	body []byte,
	bodyTooLarge bool,
	compiled *operation_setting.CompiledRequestGuardConfig,
	recordFinding func(usageanomaly.Finding),
) (*RequestGuardResult, *types.NewAPIError) {
	if compiled == nil || !compiled.Config.Enabled || compiled.Config.Mode == operation_setting.RequestGuardModeOff {
		return nil, nil
	}

	userID := c.GetInt("id")
	tokenID := c.GetInt("token_id")
	group := resolveRequestGuardGroup(c)
	ua := ""
	betaHeader := ""
	if c.Request != nil {
		ua = c.Request.UserAgent()
		betaHeader = c.GetHeader("anthropic-beta")
	}
	uaLower := strings.ToLower(ua)
	betaLower := strings.ToLower(betaHeader)

	result := &RequestGuardResult{
		Decision:        RequestGuardDecisionAllowClean,
		Mode:            compiled.Config.Mode,
		cachedFormat:    format,
		cachedGroup:     group,
		cachedUsername:  common.GetContextKeyString(c, constant.ContextKeyUserName),
		cachedTokenName: c.GetString("token_name"),
		cachedUserID:    userID,
		cachedTokenID:   tokenID,
	}
	defer func() {
		common.SetContextKey(c, constant.ContextKeyRequestGuardResult, result)
		persistRequestGuardEventAsync(c, format, result)
	}()

	// (0) 豁免用户/令牌直接放行
	if compiled.ExemptUsers[userID] || compiled.ExemptTokens[tokenID] {
		result.Decision = RequestGuardDecisionAllowExempt
		return result, nil
	}

	var parsed parsedGuardPayload
	if bodyTooLarge {
		parsed.Shape.BodySkipped = true
	} else {
		path := ""
		if c.Request != nil && c.Request.URL != nil {
			path = c.Request.URL.Path
		}
		parsed = parseRequestGuardPayload(format, body, path)
	}
	result.Shape = parsed.Shape
	result.fullContentHash = parsed.ContentHash
	if len(parsed.ContentHash) >= 16 {
		result.ContentHashPrefix = parsed.ContentHash[:16]
	}
	// 仅在开启取证开关时于请求上下文暂存裁剪片段（不序列化进 admin_info，请求结束即释放），
	// 供放行后触发上游空完成 502 时补存原文。
	if compiled.Config.SecondStageEvidenceSamplingEnabled && parsed.Shape.Parsed {
		evMaxBytes := operation_setting.ResolveRequestGuardEvidenceMaxBytes(compiled.Config)
		result.cachedSysExcerpt, result.cachedUserExcerpt = buildReviewExcerpts(parsed.SystemText, parsed.UserText, evMaxBytes)
	}

	enforce := compiled.Config.Mode == operation_setting.RequestGuardModeEnforce
	combinedText := ""
	if parsed.Shape.Parsed {
		if parsed.SystemText != "" && parsed.UserText != "" {
			combinedText = parsed.SystemText + "\n" + parsed.UserText
		} else if parsed.SystemText != "" {
			combinedText = parsed.SystemText
		} else {
			combinedText = parsed.UserText
		}
	}
	combinedLower := strings.ToLower(combinedText)

	// (1) 高置信违规 / 黑名单直拦（最高优先级）
	if hitRule := matchRequestGuardBlacklist(compiled, userID, tokenID, uaLower, parsed.ContentHash, combinedLower, combinedText); hitRule != "" {
		result.addRiskTag("blacklist_hit")
		result.addMatchedRule(hitRule)
		if enforce {
			result.Decision = RequestGuardDecisionBlocked
			SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
				RequestID:     c.GetString(common.RequestIdKey),
				ContentHash:   parsed.ContentHash,
				SystemText:    parsed.SystemText,
				UserText:      parsed.UserText,
				Decision:      result.Decision,
				CaptureReason: EvidenceReasonBlacklistBlocked,
				Model:         parsed.Shape.Model,
				UserID:        userID,
				TokenID:       tokenID,
				Group:         group,
			}, compiled.Config)
			emitRequestGuardAlert(c, userID, tokenID, parsed.Shape.Model, format, hitRule, "block", recordFinding)
			return result, buildRequestGuardError(c, format, http.StatusForbidden, "request_guard_blocked",
				"请求命中安全风控规则已拦截，本次请求不计费",
				"Request blocked by security guard rule (not billed)")
		}
		result.Decision = RequestGuardDecisionGrayTagged
		result.addRiskTag("blocked_shadow")
		SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
			RequestID:     c.GetString(common.RequestIdKey),
			ContentHash:   parsed.ContentHash,
			SystemText:    parsed.SystemText,
			UserText:      parsed.UserText,
			Decision:      result.Decision,
			CaptureReason: EvidenceReasonBlacklistShadow,
			Model:         parsed.Shape.Model,
			UserID:        userID,
			TokenID:       tokenID,
			Group:         group,
		}, compiled.Config)
		emitRequestGuardAlert(c, userID, tokenID, parsed.Shape.Model, format, hitRule, "observe", recordFinding)
	}

	// (2) 空完成 502 跨请求联动检查（同指纹防重发 + 近期 502 滑窗/冷却锁读取）
	cooldownActive := false
	if userID > 0 {
		if fpThreshold := compiled.Config.Empty502FingerprintBlockThreshold; fpThreshold > 0 && parsed.ContentHash != "" {
			fpCount := readEmpty502FingerprintCount(c, userID, parsed.ContentHash)
			if fpCount >= int64(fpThreshold) {
				result.addRiskTag("empty_502_fingerprint_repeat")
				result.addMatchedRule("empty_502_fingerprint")
				if enforce {
					result.Decision = RequestGuardDecisionRateLimited
					SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
						RequestID:     c.GetString(common.RequestIdKey),
						ContentHash:   parsed.ContentHash,
						SystemText:    parsed.SystemText,
						UserText:      parsed.UserText,
						Decision:      result.Decision,
						CaptureReason: EvidenceReasonEmpty502Fingerprint,
						Model:         parsed.Shape.Model,
						UserID:        userID,
						TokenID:       tokenID,
						Group:         group,
					}, compiled.Config)
					emitRequestGuardAlert(c, userID, tokenID, parsed.Shape.Model, format, "empty_502_fingerprint_repeat", "rate_limit", recordFinding)
					return result, buildRequestGuardError(c, format, http.StatusTooManyRequests, "empty_completion_retry_blocked",
						"同一请求近期已触发上游空响应，已限制重复重试，请调整请求内容后重试（本次不计费）",
						"Identical request recently triggered upstream empty completion; repeated retry blocked (not billed)")
				}
				result.Decision = RequestGuardDecisionGrayTagged
				result.addRiskTag("empty_502_repeat_shadow")
				SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
					RequestID:     c.GetString(common.RequestIdKey),
					ContentHash:   parsed.ContentHash,
					SystemText:    parsed.SystemText,
					UserText:      parsed.UserText,
					Decision:      result.Decision,
					CaptureReason: EvidenceReasonEmpty502FingerprintShadow,
					Model:         parsed.Shape.Model,
					UserID:        userID,
					TokenID:       tokenID,
					Group:         group,
				}, compiled.Config)
			}
		}
	}
	userCount, tokenCount, recent := readRequestGuardHistory(c, userID, tokenID, &compiled.Config)
	if userID > 0 {
		result.RecentEmpty502User = userCount
		result.RecentEmpty502Token = tokenCount
		cooldownActive = isEmpty502CooldownActive(c, compiled.Config.Empty502CooldownPerToken, userID, tokenID)

		effectiveCount := max(userCount, tokenCount)
		if compiled.Config.Empty502CooldownPerToken && tokenID > 0 {
			effectiveCount = tokenCount
		}
		if effectiveCount >= int64(compiled.Config.Empty502GrayThreshold) || cooldownActive {
			result.addRiskTag("recent_empty_502")
		}
	}

	// (3) 白名单代码助手快通（需满足可信客户端信号 + 可配安全形态 + 无近期空完成 502 告警）
	suspectUA := matchSubstring(uaLower, compiled.SuspectUAs)
	if suspectUA == "" && compiled.Config.WhitelistEnabled && !hasTag(result.RiskTags, "recent_empty_502") && !hasTag(result.RiskTags, "blacklist_hit") {
		if wlTag := matchWhitelistCodingAssistant(compiled, betaLower, uaLower, parsed.SystemText, parsed.Shape); wlTag != "" {
			result.ClientTag = wlTag
			result.Decision = RequestGuardDecisionAllowWhitelist
			if recent {
				result.addRiskTag("recent_distillation")
			}
			return result, nil
		}
	}

	// (4) 灰区 / 高危形态识别与打标
	if compiled.Config.FlagNonStreamSingleTurnNoTool && parsed.Shape.IsNonStreamSingleTurnNoTools(compiled.Config.NonStreamSingleTurnMinChars) {
		result.addRiskTag("non_stream_single_turn_no_tools")
		if parsed.Shape.SystemCount == 0 {
			result.addRiskTag("non_stream_no_system_single_turn")
		}
	}
	if len(compiled.SoftKeywords) > 0 && combinedLower != "" {
		if hit, words := AcSearch(combinedLower, compiled.SoftKeywords, true); hit {
			result.addRiskTag("soft_keyword_hit")
			if len(words) > 0 {
				result.addMatchedRule("soft_kw:" + truncateRunes(words[0], 32))
			}
		}
	}
	if suspectUA != "" {
		result.ClientTag = suspectUA
		result.addRiskTag("suspect_client_ua")
	}
	if group != "" && compiled.HighRiskGroupSet[strings.ToLower(group)] {
		result.addRiskTag("high_risk_group")
	}

	// 若近期空完成 502 达到冷却阈值或处于冷却期内，对高危形态（或全量，视配置）实施临时冷却 429，
	// 并在持续攻击期间自动续期冷却锁，避免窗口滚过后每 15 分钟回漏一波毒请求。
	if coolThreshold := compiled.Config.Empty502CooldownThreshold; coolThreshold > 0 {
		effectiveEmptyCount := max(result.RecentEmpty502User, result.RecentEmpty502Token)
		if compiled.Config.Empty502CooldownPerToken && tokenID > 0 {
			effectiveEmptyCount = result.RecentEmpty502Token
		}
		if cooldownActive || effectiveEmptyCount >= int64(coolThreshold) {
			applyCooldown := !compiled.Config.Empty502CooldownRiskOnly || hasNonEmpty502RiskShape(result.RiskTags)
			if applyCooldown {
				result.addRiskTag("empty_502_cooldown")
				result.addMatchedRule("empty_502_cooldown")
				if enforce {
					refreshEmpty502CooldownLock(c, compiled.Config.Empty502CooldownPerToken, userID, tokenID, compiled.Config.Empty502CooldownHoldSeconds)
					result.Decision = RequestGuardDecisionRateLimited
					SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
						RequestID:     c.GetString(common.RequestIdKey),
						ContentHash:   parsed.ContentHash,
						SystemText:    parsed.SystemText,
						UserText:      parsed.UserText,
						Decision:      result.Decision,
						CaptureReason: EvidenceReasonEmpty502Cooldown,
						Model:         parsed.Shape.Model,
						UserID:        userID,
						TokenID:       tokenID,
						Group:         group,
					}, compiled.Config)
					emitRequestGuardAlert(c, userID, tokenID, parsed.Shape.Model, format, "empty_502_cooldown", "cooldown", recordFinding)
					return result, buildRequestGuardError(c, format, http.StatusTooManyRequests, "empty_completion_cooldown",
						"当前令牌近期频繁触发上游空响应，高危形态请求已临时限流保护，请稍后重试（本次不计费）",
						"High-risk requests temporarily rate-limited due to frequent upstream empty completions (not billed)")
				}
				result.Decision = RequestGuardDecisionGrayTagged
				result.addRiskTag("empty_502_cooldown_shadow")
				SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
					RequestID:     c.GetString(common.RequestIdKey),
					ContentHash:   parsed.ContentHash,
					SystemText:    parsed.SystemText,
					UserText:      parsed.UserText,
					Decision:      result.Decision,
					CaptureReason: EvidenceReasonEmpty502CooldownShadow,
					Model:         parsed.Shape.Model,
					UserID:        userID,
					TokenID:       tokenID,
					Group:         group,
				}, compiled.Config)
			}
		}
	}

	if len(result.RiskTags) > 0 && result.Decision == RequestGuardDecisionAllowClean {
		result.Decision = RequestGuardDecisionGrayTagged
	}

	// (4.5) 高频二审违规令牌短期冷却阶梯检查（进入来源策略、二审与上游槽位前拦截）
	if compiled.Config.SecondStageViolationCooldownEnabled && userID > 0 &&
		isSecondStageViolationCooldownActive(c, compiled.Config, userID, tokenID) {
		applyCooldown := !compiled.Config.SecondStageViolationCooldownRiskOnly || hasNonEmpty502RiskShape(result.RiskTags)
		if applyCooldown {
			result.addRiskTag("second_stage_violation_cooldown")
			result.addMatchedRule("second_stage_violation_cooldown")
			if enforce {
				result.Decision = RequestGuardDecisionRateLimited
				SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
					RequestID:     c.GetString(common.RequestIdKey),
					ContentHash:   parsed.ContentHash,
					SystemText:    parsed.SystemText,
					UserText:      parsed.UserText,
					Decision:      result.Decision,
					CaptureReason: EvidenceReasonSecondStageCooldown,
					Model:         parsed.Shape.Model,
					UserID:        userID,
					TokenID:       tokenID,
					Group:         group,
				}, compiled.Config)
				emitRequestGuardAlert(c, userID, tokenID, parsed.Shape.Model, format, "second_stage_violation_cooldown", "cooldown", recordFinding)
				return result, buildRequestGuardError(c, format, http.StatusTooManyRequests, "request_guard_violation_cooldown",
					"当前令牌近期多次触发内容安全拦截，高危形态请求已临时冷却限流，请稍后重试（本次不计费）",
					"High-risk requests temporarily cooled down due to repeated content safety blocks (not billed)")
			}
			result.Decision = RequestGuardDecisionGrayTagged
			result.addRiskTag("second_stage_violation_cooldown_shadow")
		}
	}

	// (5) 高危来源 / 分组策略引擎
	if policy := matchSourcePolicy(compiled.CompiledPolicies, group, userID, tokenID, uaLower, parsed.Shape.Model, len(result.RiskTags) > 0); policy != nil {
		result.PolicyName = policy.Raw.Name
		result.addMatchedRule("policy:" + policy.Raw.Name)
		if rej := applySourcePolicy(c, format, compiled, policy, userID, tokenID, parsed.Shape.Model, enforce, result, recordFinding); rej != nil {
			SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
				RequestID:     c.GetString(common.RequestIdKey),
				ContentHash:   parsed.ContentHash,
				SystemText:    parsed.SystemText,
				UserText:      parsed.UserText,
				Decision:      result.Decision,
				CaptureReason: EvidenceReasonSourcePolicyReject,
				Model:         parsed.Shape.Model,
				UserID:        userID,
				TokenID:       tokenID,
				Group:         group,
			}, compiled.Config)
			return result, rej
		}
		if hasTag(result.RiskTags, "policy_observe") ||
			hasTag(result.RiskTags, "policy_rate_limit_shadow") ||
			hasTag(result.RiskTags, "policy_gray_block_shadow") ||
			hasTag(result.RiskTags, "policy_block_shadow") {
			SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
				RequestID:     c.GetString(common.RequestIdKey),
				ContentHash:   parsed.ContentHash,
				SystemText:    parsed.SystemText,
				UserText:      parsed.UserText,
				Decision:      result.Decision,
				CaptureReason: EvidenceReasonSourcePolicyShadow,
				Model:         parsed.Shape.Model,
				UserID:        userID,
				TokenID:       tokenID,
				Group:         group,
			}, compiled.Config)
		}
	}

	// (6) 二审扩展钩子（#372 接 TypeSafe AI Jev：支持 shadow_async / shadow_sync / enforce）
	// 记忆仅参与分流，不能单独触发来源策略、冷却或重复送审。
	triggerReview := shouldTriggerSecondStage(compiled, result, c, parsed)
	if recent {
		result.addRiskTag("recent_distillation")
	}
	if triggerReview {
		reviewer := GetSecondStageReviewer()
		if reviewer != nil && reviewer.Name() != "noop" {
			sysExcerpt, userExcerpt := buildReviewExcerpts(parsed.SystemText, parsed.UserText, compiled.Config.MaxExcerptBytes)
			reviewInput := RequestGuardReviewInput{
				RequestID:           c.GetString(common.RequestIdKey),
				UserID:              userID,
				TokenID:             tokenID,
				Group:               group,
				Model:               parsed.Shape.Model,
				Format:              format,
				UserAgent:           truncateRunes(ua, 128),
				RiskTags:            append([]string(nil), result.RiskTags...),
				ContentHash:         parsed.ContentHash,
				SystemExcerpt:       sysExcerpt,
				UserExcerpt:         userExcerpt,
				Shape:               parsed.Shape,
				RecentEmpty502User:  result.RecentEmpty502User,
				RecentEmpty502Token: result.RecentEmpty502Token,
			}

			effectiveMode := resolveEffectiveSecondStageMode(compiled, group)
			switch effectiveMode {
			case operation_setting.SecondStageModeShadowAsync:
				dispatchSecondStageShadowAsync(
					reviewer,
					reviewInput,
					result,
					compiled.Config.SecondStageTimeoutMs,
					compiled.Config.SecondStageThresholdBulkDistillation,
					recordFinding,
					common.GetContextKeyString(c, constant.ContextKeyUserName),
					c.GetString("token_name"),
				)

			case operation_setting.SecondStageModeShadowSync:
				verdict, err := reviewer.Review(c.Request.Context(), reviewInput)
				if err != nil {
					handleSecondStageError(c, reviewer.Name(), err, userID, tokenID, parsed.Shape.Model, format, recordFinding)
				} else if verdict != nil {
					if verdict.Reviewer == "" {
						verdict.Reviewer = reviewer.Name()
					}
					result.applyJevDetour(verdict)
					if verdict.Decision == "block" {
						verdict.Decision = "shadow_flag"
						result.addMatchedRule("second_stage:" + verdict.Reviewer)
						result.addRiskTag("second_stage_block_shadow")
					}
					if capture, reason := shouldCaptureSecondStageEvidence(verdict, false); capture {
						SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
							RequestID:     c.GetString(common.RequestIdKey),
							ContentHash:   parsed.ContentHash,
							SystemText:    sysExcerpt,
							UserText:      userExcerpt,
							PreClipped:    true,
							Decision:      verdict.Decision,
							CaptureReason: reason,
							Model:         parsed.Shape.Model,
							UserID:        userID,
							TokenID:       tokenID,
							Group:         group,
						}, compiled.Config)
					}
					result.SetSecondStage(verdict)
				}

			case operation_setting.SecondStageModeEnforce:
				verdict, err := reviewer.Review(c.Request.Context(), reviewInput)
				if err != nil {
					handleSecondStageError(c, reviewer.Name(), err, userID, tokenID, parsed.Shape.Model, format, recordFinding)
					if enforce && !errors.Is(err, ErrJevNotConfigured) && isSecondStageFailClosed(compiled, group, userID, tokenID) {
						result.addRiskTag("second_stage_fail_closed")
						result.addMatchedRule("second_stage_fail_closed:" + reviewer.Name())
						result.Decision = RequestGuardDecisionBlocked
						SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
							RequestID:     c.GetString(common.RequestIdKey),
							ContentHash:   parsed.ContentHash,
							SystemText:    sysExcerpt,
							UserText:      userExcerpt,
							PreClipped:    true,
							Decision:      result.Decision,
							CaptureReason: EvidenceReasonSecondStageFailClos,
							Model:         parsed.Shape.Model,
							UserID:        userID,
							TokenID:       tokenID,
							Group:         group,
						}, compiled.Config)
						emitRequestGuardAlert(c, userID, tokenID, parsed.Shape.Model, format, "second_stage_fail_closed:"+reviewer.Name(), "fail_closed", recordFinding)
						return result, buildRequestGuardError(c, format, http.StatusServiceUnavailable, "request_guard_review_unavailable",
							"内容安全审核服务暂不可用，高危观察通道已暂停放行，请稍后重试（本次不计费）",
							"Content safety review service temporarily unavailable for high-risk channel (not billed)")
					}
				} else if verdict != nil {
					if verdict.Reviewer == "" {
						verdict.Reviewer = reviewer.Name()
					}
					result.applyJevDetour(verdict)
					result.SetSecondStage(verdict)
					if verdict.Decision == "block" {
						result.addMatchedRule("second_stage:" + verdict.Reviewer)
						if enforce {
							result.Decision = RequestGuardDecisionBlocked
							if compiled.Config.SecondStageViolationCooldownEnabled && userID > 0 {
								if vCount, holdSec := recordSecondStageViolationCooldown(c, compiled.Config, userID, tokenID); holdSec > 0 {
									result.addRiskTag("second_stage_violation_cooldown_armed")
									logger.LogWarn(c, fmt.Sprintf("request_guard: armed violation cooldown user=%d token=%d count=%d hold=%ds", userID, tokenID, vCount, holdSec))
								}
							}
							SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
								RequestID:     c.GetString(common.RequestIdKey),
								ContentHash:   parsed.ContentHash,
								SystemText:    sysExcerpt,
								UserText:      userExcerpt,
								PreClipped:    true,
								Decision:      result.Decision,
								CaptureReason: EvidenceReasonSecondStageBlock,
								Model:         parsed.Shape.Model,
								UserID:        userID,
								TokenID:       tokenID,
								Group:         group,
							}, compiled.Config)
							alertReason := "second_stage:" + verdict.Reviewer
							if verdict.Reason != "" {
								alertReason = "second_stage:" + truncateRunes(verdict.Reason, 48)
							}
							emitRequestGuardAlert(c, userID, tokenID, parsed.Shape.Model, format, alertReason, "block", recordFinding)
							return result, buildRequestGuardError(c, format, http.StatusForbidden, "request_guard_review_blocked",
								"请求未通过内容安全审核，本次请求已拒绝且不计费",
								"Request blocked by content safety review (not billed)")
						}
						verdict.Decision = "shadow_flag"
						result.SetSecondStage(verdict)
						result.addRiskTag("second_stage_block_shadow")
					}
					if capture, reason := shouldCaptureSecondStageEvidence(verdict, false); capture {
						SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
							RequestID:     c.GetString(common.RequestIdKey),
							ContentHash:   parsed.ContentHash,
							SystemText:    sysExcerpt,
							UserText:      userExcerpt,
							PreClipped:    true,
							Decision:      verdict.Decision,
							CaptureReason: reason,
							Model:         parsed.Shape.Model,
							UserID:        userID,
							TokenID:       tokenID,
							Group:         group,
						}, compiled.Config)
					}
				}
			}
		}
	}

	if result.IsRisky() {
		logRequestGuardGrayTag(c, userID, tokenID, group, result)
	}
	return result, nil
}

func resolveRequestGuardGroup(c *gin.Context) string {
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if group == "" {
		group = common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
	}
	if group == "" {
		group = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	return group
}

func matchRequestGuardBlacklist(
	compiled *operation_setting.CompiledRequestGuardConfig,
	userID, tokenID int,
	uaLower, contentHash, combinedLower, combinedText string,
) string {
	if compiled.BlacklistUsers[userID] {
		return "blacklist_user"
	}
	if compiled.BlacklistTokens[tokenID] {
		return "blacklist_token"
	}
	if uaHit := matchSubstring(uaLower, compiled.BlacklistUAs); uaHit != "" {
		return "blacklist_ua:" + truncateRunes(uaHit, 32)
	}
	if contentHash != "" {
		for _, prefix := range compiled.BlacklistHashes {
			if strings.HasPrefix(contentHash, prefix) {
				return "blacklist_hash:" + truncateRunes(prefix, 16)
			}
		}
	}
	if len(compiled.BlacklistKeywords) > 0 && combinedLower != "" {
		if hit, words := AcSearch(combinedLower, compiled.BlacklistKeywords, true); hit {
			if len(words) > 0 {
				return "blacklist_kw:" + truncateRunes(words[0], 32)
			}
			return "blacklist_kw"
		}
	}
	if len(compiled.BlacklistRegexes) > 0 && combinedText != "" {
		scanText := buildHeadTailSlice(combinedText, compiled.Config.MaxRegexScanBytes)
		for idx, re := range compiled.BlacklistRegexes {
			if re.MatchString(scanText) {
				return fmt.Sprintf("blacklist_regex:%d", idx+1)
			}
		}
	}
	return ""
}

func matchWhitelistCodingAssistant(
	compiled *operation_setting.CompiledRequestGuardConfig,
	betaLower, uaLower, systemText string,
	shape RequestGuardShape,
) string {
	// 防止仅伪造 UA 绕过：启用安全形态校验时，必须具备流式/工具/多轮特征之一（超大体量放行头部判定除外）。
	if compiled.Config.WhitelistRequireSafeShape && !shape.BodySkipped && !shape.IsSafeCodingShape() {
		return ""
	}
	if betaLower != "" {
		for _, kw := range compiled.WhitelistBetaKeywords {
			if strings.Contains(betaLower, kw) {
				return "whitelist_beta:" + kw
			}
		}
	}
	if uaLower != "" {
		for _, prefix := range compiled.WhitelistUAPrefixes {
			if strings.HasPrefix(uaLower, prefix) {
				return "whitelist_ua:" + strings.TrimSuffix(prefix, "/")
			}
		}
	}
	if systemText != "" && len(compiled.WhitelistSysPrefixes) > 0 {
		// 对 system 前 1KB 做子串匹配：兼容 Claude Code 2.x 在 system[0] 注入 billing header 的格式。
		sysHead := strings.ToLower(trimUTF8Prefix(systemText, 1024))
		for _, marker := range compiled.WhitelistSysPrefixes {
			if strings.Contains(sysHead, marker) {
				return "whitelist_sys"
			}
		}
	}
	return ""
}

func matchSourcePolicy(
	policies []operation_setting.CompiledSourcePolicy,
	group string,
	userID, tokenID int,
	uaLower, modelName string,
	hasRiskTags bool,
) *operation_setting.CompiledSourcePolicy {
	groupLower := strings.ToLower(strings.TrimSpace(group))
	modelLower := strings.ToLower(strings.TrimSpace(modelName))

	for i := range policies {
		p := &policies[i]
		if !p.Raw.Enabled {
			continue
		}
		if p.Raw.OnlyRiskShape && !hasRiskTags {
			continue
		}
		if len(p.GroupSet) > 0 && !p.GroupSet[groupLower] {
			continue
		}
		if len(p.UserSet) > 0 && !p.UserSet[userID] {
			continue
		}
		if len(p.TokenSet) > 0 && !p.TokenSet[tokenID] {
			continue
		}
		if len(p.UserAgents) > 0 && matchSubstring(uaLower, p.UserAgents) == "" {
			continue
		}
		if len(p.ModelPrefixes) > 0 && !hasAnyPrefix(modelLower, p.ModelPrefixes) {
			continue
		}
		return p
	}
	return nil
}

func applySourcePolicy(
	c *gin.Context,
	format types.RelayFormat,
	compiled *operation_setting.CompiledRequestGuardConfig,
	policy *operation_setting.CompiledSourcePolicy,
	userID, tokenID int,
	modelName string,
	enforce bool,
	result *RequestGuardResult,
	recordFinding func(usageanomaly.Finding),
) *types.NewAPIError {
	switch policy.Raw.Action {
	case operation_setting.RequestGuardActionObserve:
		result.addRiskTag("policy_observe")
		result.Decision = RequestGuardDecisionGrayTagged
		return nil

	case operation_setting.RequestGuardActionRateLimit:
		count, ok := incrementSourcePolicyRPM(c, policy.Raw.Name, userID, tokenID)
		if !ok || count <= int64(policy.Raw.RpmLimit) {
			return nil
		}
		result.addRiskTag("policy_rate_limited")
		if enforce {
			result.Decision = RequestGuardDecisionRateLimited
			emitRequestGuardAlert(c, userID, tokenID, modelName, format, "policy_rpm:"+policy.Raw.Name, "rate_limit", recordFinding)
			return buildRequestGuardError(c, format, http.StatusTooManyRequests, "request_guard_rate_limited",
				fmt.Sprintf("当前来源请求频率受限（%d/%d RPM），请稍后重试（本次不计费）", count, policy.Raw.RpmLimit),
				fmt.Sprintf("Source request rate limited (%d/%d RPM), please retry later (not billed)", count, policy.Raw.RpmLimit))
		}
		result.Decision = RequestGuardDecisionGrayTagged
		result.addRiskTag("policy_rate_limit_shadow")
		return nil

	case operation_setting.RequestGuardActionGrayBlock:
		if !shouldGrayBlock(c, policy.Raw.Name, policy.Raw.GrayBlockPercent) {
			result.addRiskTag("policy_gray_pass")
			result.Decision = RequestGuardDecisionGrayTagged
			return nil
		}
		result.addRiskTag("policy_gray_blocked")
		if enforce {
			result.Decision = RequestGuardDecisionBlocked
			emitRequestGuardAlert(c, userID, tokenID, modelName, format, "policy_gray:"+policy.Raw.Name, "gray_block", recordFinding)
			return buildRequestGuardError(c, format, http.StatusForbidden, "request_guard_gray_blocked",
				"当前分组或来源暂不支持此类高危形态请求，本次请求已拒绝且不计费",
				"High-risk request pattern is restricted for this group/source (not billed)")
		}
		result.Decision = RequestGuardDecisionGrayTagged
		result.addRiskTag("policy_gray_block_shadow")
		return nil

	case operation_setting.RequestGuardActionBlock:
		result.addRiskTag("policy_blocked")
		if enforce {
			result.Decision = RequestGuardDecisionBlocked
			emitRequestGuardAlert(c, userID, tokenID, modelName, format, "policy_block:"+policy.Raw.Name, "block", recordFinding)
			return buildRequestGuardError(c, format, http.StatusForbidden, "request_guard_source_blocked",
				"当前分组或来源暂不支持此类请求，本次请求已拒绝且不计费",
				"This request is blocked by group/source security policy (not billed)")
		}
		result.Decision = RequestGuardDecisionGrayTagged
		result.addRiskTag("policy_block_shadow")
		return nil
	}
	return nil
}

func shouldGrayBlock(c *gin.Context, policyName string, percent int) bool {
	if percent <= 0 {
		return false
	}
	if percent >= 100 {
		return true
	}
	seed := c.GetString(common.RequestIdKey)
	if seed == "" {
		seed = common.GetUUID()
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(policyName))
	_, _ = h.Write([]byte{':'})
	_, _ = h.Write([]byte(seed))
	return int(h.Sum32()%100) < percent
}

func incrementSourcePolicyRPM(c *gin.Context, policyName string, userID, tokenID int) (int64, bool) {
	if !common.RedisEnabled || common.RDB == nil {
		requestGuardFailOpen(c, "policy_rpm")
		return 0, false
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 200*time.Millisecond)
	defer cancel()
	key := fmt.Sprintf("req_guard:pol:%s:u:%d:t:%d:rpm", policyName, userID, tokenID)
	count, err := requestGuardSlideCountScript.Run(ctx, common.RDB, []string{key}, common.GetUUID(), 60).Int64()
	if err != nil {
		requestGuardFailOpen(c, "policy_rpm_eval")
		return 0, false
	}
	return count, true
}

func readEmpty502FingerprintCount(c *gin.Context, userID int, contentHash string) int64 {
	if !common.RedisEnabled || common.RDB == nil || userID <= 0 || contentHash == "" {
		return 0
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 150*time.Millisecond)
	defer cancel()
	key := fmt.Sprintf("req_guard:empty502:fp:%d:%s", userID, contentHash[:min(len(contentHash), 32)])
	val, err := common.RDB.Get(ctx, key).Int64()
	if err != nil {
		if err != redis.Nil {
			requestGuardFailOpen(c, "empty502_fp_get")
		}
		return 0
	}
	return val
}

// 与 502 窗口一起读取令牌记忆，白名单和异步模式不额外增加 Redis 往返。
func readRequestGuardHistory(c *gin.Context, userID, tokenID int, cfg *operation_setting.RequestGuardConfig) (userCount, tokenCount int64, recent bool) {
	checkDistillation := tokenID > 0 && cfg.SecondStageEnabled && cfg.SecondStageMode != operation_setting.SecondStageModeOff && cfg.SecondStageThresholdBulkDistillation > 0
	if checkDistillation {
		_, recent, _ = recentDistillation.Get(tokenID)
	}
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 150*time.Millisecond)
	defer cancel()
	pipe := common.RDB.Pipeline()
	defer pipe.Close()
	var userCmd, tokenCmd *redis.Cmd
	var recentCmd *redis.IntCmd
	if userID > 0 {
		userCmd = requestGuardReadWindowScript.Eval(ctx, pipe, []string{fmt.Sprintf("req_guard:empty502:u:%d", userID)}, cfg.Empty502WindowSeconds)
		if tokenID > 0 {
			tokenCmd = requestGuardReadWindowScript.Eval(ctx, pipe, []string{fmt.Sprintf("req_guard:empty502:t:%d", tokenID)}, cfg.Empty502WindowSeconds)
		}
	}
	if checkDistillation {
		recentCmd = pipe.Exists(ctx, distillationKey(tokenID))
	}
	if _, err := pipe.Exec(ctx); err != nil {
		requestGuardFailOpen(c, "history_read")
	}
	if userCmd != nil {
		userCount, _ = userCmd.Int64()
	}
	if tokenCmd != nil {
		tokenCount, _ = tokenCmd.Int64()
	}
	if recentCmd != nil && recentCmd.Err() == nil {
		recent = recentCmd.Val() > 0
	}
	return
}

// IsUpstreamEmptyCompletionError 统一识别上游空完成 502（含 Kiro-RS 返回的 502 空响应体与 OpenAI 本地检出空完成）。
func IsUpstreamEmptyCompletionError(err *types.NewAPIError, upstreamEmptyFlag bool) bool {
	if upstreamEmptyFlag {
		return true
	}
	if err == nil {
		return false
	}
	if err.GetErrorCode() == types.ErrorCodeEmptyResponse {
		return true
	}
	if err.StatusCode != http.StatusBadGateway {
		return false
	}
	compiled := operation_setting.GetRequestGuardConfig()
	if compiled == nil || len(compiled.Empty502Keywords) == 0 {
		return false
	}
	hit, _ := AcSearch(strings.ToLower(err.Error()), compiled.Empty502Keywords, true)
	return hit
}

// MaxEmptyCompletion502Retries 返回本次请求允许因空完成 502 换渠道重试的最大次数。
// 灰区/高危形态默认 0 次（直接失败不扩散），普通请求默认 1 次。
func MaxEmptyCompletion502Retries(c *gin.Context) int {
	compiled := operation_setting.GetRequestGuardConfig()
	if compiled == nil || !compiled.Config.Enabled || compiled.Config.Mode == operation_setting.RequestGuardModeOff {
		return -1 // 不干预原有重试逻辑
	}
	if compiled.Config.Mode != operation_setting.RequestGuardModeEnforce {
		return -1
	}
	if res := GetRequestGuardResult(c); res != nil && res.IsRisky() {
		return compiled.Config.Empty502MaxRetriesRisk
	}
	return compiled.Config.Empty502MaxRetriesNormal
}

func empty502CooldownLockKey(perToken bool, userID, tokenID int) string {
	if perToken && tokenID > 0 {
		return fmt.Sprintf("req_guard:empty502:cooldown:t:%d", tokenID)
	}
	if userID > 0 {
		return fmt.Sprintf("req_guard:empty502:cooldown:u:%d", userID)
	}
	return ""
}

func isEmpty502CooldownActive(c *gin.Context, perToken bool, userID, tokenID int) bool {
	if !common.RedisEnabled || common.RDB == nil {
		return false
	}
	key := empty502CooldownLockKey(perToken, userID, tokenID)
	if key == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 150*time.Millisecond)
	defer cancel()
	exists, err := common.RDB.Exists(ctx, key).Result()
	if err != nil {
		requestGuardFailOpen(c, "empty502_cooldown_get")
		return false
	}
	return exists > 0
}

func refreshEmpty502CooldownLock(c *gin.Context, perToken bool, userID, tokenID, holdSeconds int) {
	if !common.RedisEnabled || common.RDB == nil || holdSeconds <= 0 {
		return
	}
	key := empty502CooldownLockKey(perToken, userID, tokenID)
	if key == "" {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 150*time.Millisecond)
	defer cancel()
	_ = common.RDB.Set(ctx, key, "1", time.Duration(holdSeconds)*time.Second).Err()
}

func detectRelayFormatFromPath(path string) types.RelayFormat {
	switch path {
	case "/v1/messages":
		return types.RelayFormatClaude
	case "/v1/responses", "/v1/responses/compact":
		return types.RelayFormatOpenAIResponses
	default:
		if IsGeminiGenerationPath(path) {
			return types.RelayFormatGemini
		}
		return types.RelayFormatOpenAI
	}
}

func lazyExtractEvidenceFromBodyStorage(c *gin.Context, maxInspectBytes int) (sysText, userText, contentHash string, shape RequestGuardShape, ok bool) {
	if c == nil {
		return "", "", "", RequestGuardShape{}, false
	}
	rawVal, exists := c.Get(common.KeyBodyStorage)
	if !exists || rawVal == nil {
		return "", "", "", RequestGuardShape{}, false
	}
	storage, valid := rawVal.(common.BodyStorage)
	if !valid || storage == nil {
		return "", "", "", RequestGuardShape{}, false
	}
	if maxInspectBytes > 0 && storage.Size() > int64(maxInspectBytes) {
		return "", "", "", RequestGuardShape{}, false
	}
	reader, err := storage.NewReader()
	if err != nil {
		return "", "", "", RequestGuardShape{}, false
	}
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil || len(body) == 0 {
		return "", "", "", RequestGuardShape{}, false
	}
	var path string
	if c.Request != nil && c.Request.URL != nil {
		path = c.Request.URL.Path
	}
	parsed := parseRequestGuardPayload(detectRelayFormatFromPath(path), body, path)
	if !parsed.Shape.Parsed {
		return "", "", "", RequestGuardShape{}, false
	}
	return parsed.SystemText, parsed.UserText, parsed.ContentHash, parsed.Shape, true
}

// RecordEmptyCompletion502 记录上游空完成 502 到 Redis（同内容指纹短期计数 + 滑窗与冷却锁），
// 更新上下文中的 RequestGuardResult 供日志审计；开启取证时补存该请求的裁剪原文片段（含豁免请求懒解析），
// 并在事件表缺失该行（例如白名单/干净放行请求）时自动回退 Upsert 补建事件记录。
func RecordEmptyCompletion502(c *gin.Context, channelID int, modelName string) {
	compiled := operation_setting.GetRequestGuardConfig()
	if compiled == nil || !compiled.Config.Enabled || compiled.Config.Mode == operation_setting.RequestGuardModeOff {
		return
	}
	reqID := c.GetString(common.RequestIdKey)
	userID := c.GetInt("id")
	tokenID := c.GetInt("token_id")
	group := resolveRequestGuardGroup(c)
	username := common.GetContextKeyString(c, constant.ContextKeyUserName)
	tokenName := c.GetString("token_name")
	res := GetRequestGuardResult(c)

	contentHash := ""
	hasRiskShape := false
	cachedSys := ""
	cachedUser := ""
	format := types.RelayFormatOpenAI
	if c.Request != nil && c.Request.URL != nil {
		format = detectRelayFormatFromPath(c.Request.URL.Path)
	}
	attempts := 1
	retryCapped := false
	var fallbackEvent *model.RequestGuardEvent

	if res != nil {
		hasRiskShape = res.HasIntrinsicRiskShape()
		res.mu.Lock()
		res.Empty502Attempts++
		attempts = res.Empty502Attempts
		retryCapped = res.Empty502RetryCapped
		contentHash = res.fullContentHash
		cachedSys = res.cachedSysExcerpt
		cachedUser = res.cachedUserExcerpt
		if res.cachedFormat != "" {
			format = res.cachedFormat
		}
		if res.cachedGroup != "" {
			group = res.cachedGroup
		}
		if res.cachedUsername != "" {
			username = res.cachedUsername
		}
		if res.cachedTokenName != "" {
			tokenName = res.cachedTokenName
		}
		if res.Shape.Model == "" && modelName != "" {
			res.Shape.Model = modelName
		}
		res.mu.Unlock()
	}

	// 若开启取证且上下文未暂存片段（如豁免用户/令牌或开关热启用），从 BodyStorage 独立游标懒解析一次
	var lazySys, lazyUser string
	var lazyPreClipped bool
	if compiled.Config.SecondStageEvidenceSamplingEnabled {
		if cachedSys != "" || cachedUser != "" {
			lazySys = cachedSys
			lazyUser = cachedUser
			lazyPreClipped = true
		} else if s, u, h, shape, ok := lazyExtractEvidenceFromBodyStorage(c, compiled.Config.MaxInspectBodyBytes); ok {
			lazySys = s
			lazyUser = u
			if contentHash == "" {
				contentHash = h
				if res != nil {
					res.mu.Lock()
					res.fullContentHash = h
					if len(h) >= 16 {
						res.ContentHashPrefix = h[:16]
					}
					if !res.Shape.Parsed {
						res.Shape = shape
					}
					res.mu.Unlock()
				}
			}
		}
		if lazySys != "" || lazyUser != "" {
			SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
				RequestID:     reqID,
				ContentHash:   contentHash,
				SystemText:    lazySys,
				UserText:      lazyUser,
				PreClipped:    lazyPreClipped,
				Decision:      "empty_502",
				CaptureReason: EvidenceReasonEmptyCompletion502,
				Model:         modelName,
				UserID:        userID,
				TokenID:       tokenID,
				Group:         group,
			}, compiled.Config)
		}
	}

	if model.DB != nil && reqID != "" {
		if res != nil {
			fallbackEvent = buildRequestGuardEventFromResult(reqID, userID, username, tokenID, tokenName, group, format, res)
			if fallbackEvent != nil {
				var tags []string
				_ = common.UnmarshalJsonStr(fallbackEvent.RiskTags, &tags)
				hasTriggered := false
				for _, t := range tags {
					if t == "empty_502_triggered" {
						hasTriggered = true
						break
					}
				}
				if !hasTriggered {
					tags = append(tags, "empty_502_triggered")
					if b, err := common.Marshal(tags); err == nil {
						fallbackEvent.RiskTags = string(b)
					}
				}
			}
		} else {
			hashPrefix := contentHash
			if len(hashPrefix) > 16 {
				hashPrefix = hashPrefix[:16]
			}
			fallbackEvent = &model.RequestGuardEvent{
				RequestId:        reqID,
				CreatedAt:        common.GetTimestamp(),
				UserId:           userID,
				Username:         truncateRunes(username, 64),
				TokenId:          tokenID,
				TokenName:        truncateRunes(tokenName, 128),
				UseGroup:         truncateRunes(group, 64),
				ModelName:        truncateRunes(modelName, 128),
				Protocol:         string(format),
				NodeName:         truncateRunes(common.NodeName, 64),
				ContentHash:      truncateRunes(hashPrefix, 32),
				Decision:         RequestGuardDecisionAllowClean,
				Mode:             compiled.Config.Mode,
				RiskTags:         `["empty_502_triggered"]`,
				MatchedRules:     "[]",
				Shape:            "{}",
				Empty502Attempts: attempts,
			}
		}
		requestGuardAsyncWG.Add(1)
		gopool.Go(func() {
			defer requestGuardAsyncWG.Done()
			if err := model.UpdateRequestGuardEventEmpty502(reqID, attempts, retryCapped, fallbackEvent); err != nil {
				logRequestGuardPersistErr("request_guard: update empty_502 event failed: " + err.Error())
			}
		})
	}

	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 200*time.Millisecond)
	defer cancel()

	// 同内容指纹防重发始终记录（无论流式/非流式），阻断同一条毒请求跨请求重发。
	if userID > 0 && contentHash != "" && compiled.Config.Empty502FingerprintWindowSeconds > 0 {
		fpKey := fmt.Sprintf("req_guard:empty502:fp:%d:%s", userID, contentHash[:min(len(contentHash), 32)])
		pipe := common.RDB.Pipeline()
		pipe.Incr(ctx, fpKey)
		pipe.Expire(ctx, fpKey, time.Duration(compiled.Config.Empty502FingerprintWindowSeconds)*time.Second)
		_, _ = pipe.Exec(ctx)
	}

	// 冷却滑窗计数：默认仅计高危/灰区形态触发的空完成 502，防止号池异常时流式大户撞死号反噬误冷却。
	if !compiled.Config.Empty502CountRiskOnly || hasRiskShape {
		winSec := compiled.Config.Empty502WindowSeconds
		var uCnt, tCnt int64
		if userID > 0 {
			uKey := fmt.Sprintf("req_guard:empty502:u:%d", userID)
			if v, err := requestGuardSlideCountScript.Run(ctx, common.RDB, []string{uKey}, common.GetUUID(), winSec).Int64(); err == nil {
				uCnt = v
			}
		}
		if tokenID > 0 {
			tKey := fmt.Sprintf("req_guard:empty502:t:%d", tokenID)
			if v, err := requestGuardSlideCountScript.Run(ctx, common.RDB, []string{tKey}, common.GetUUID(), winSec).Int64(); err == nil {
				tCnt = v
			}
		}
		if coolThresh := compiled.Config.Empty502CooldownThreshold; coolThresh > 0 {
			effective := max(uCnt, tCnt)
			if compiled.Config.Empty502CooldownPerToken && tokenID > 0 {
				effective = tCnt
			}
			if effective >= int64(coolThresh) {
				refreshEmpty502CooldownLock(c, compiled.Config.Empty502CooldownPerToken, userID, tokenID, compiled.Config.Empty502CooldownHoldSeconds)
			}
		}
	}
	logger.LogWarn(c, fmt.Sprintf("request_guard: recorded empty_502 user=%d token=%d channel=%d model=%s risk_shape=%v",
		userID, tokenID, channelID, truncateRunes(modelName, 64), hasRiskShape))

	// 渠道级空完成 502 滑窗突发告警与熔断止损（覆盖白名单与流式流量，及时止住连续 ev=2）
	if channelID > 0 && compiled.Config.Empty502ChannelWindowSeconds > 0 &&
		(compiled.Config.Empty502ChannelAlertThreshold > 0 || compiled.Config.Empty502ChannelTripThreshold > 0) {
		chKey := fmt.Sprintf("req_guard:empty502:ch:%d", channelID)
		chCount, err := requestGuardSlideCountScript.Run(ctx, common.RDB, []string{chKey}, common.GetUUID(), compiled.Config.Empty502ChannelWindowSeconds).Int64()
		if err != nil {
			requestGuardFailOpen(c, "empty502_channel_count")
			return
		}
		if compiled.Config.Empty502ChannelAlertThreshold > 0 && chCount >= int64(compiled.Config.Empty502ChannelAlertThreshold) {
			alertReason := fmt.Sprintf("empty_502_channel_burst:ch%d", channelID)
			logger.LogWarn(c, fmt.Sprintf("request_guard: channel #%d empty_502 burst count=%d/%ds threshold=%d model=%s",
				channelID, chCount, compiled.Config.Empty502ChannelWindowSeconds, compiled.Config.Empty502ChannelAlertThreshold, truncateRunes(modelName, 64)))
			emitRequestGuardAlert(c, userID, tokenID, modelName, format, alertReason, "channel_burst", enqueueRequestGuardFinding)
		}
		if compiled.Config.Empty502ChannelTripThreshold > 0 && chCount >= int64(compiled.Config.Empty502ChannelTripThreshold) && CascadeEnabled() {
			tripReason := fmt.Sprintf("空完成 502 渠道突发止损熔断：%ds 内累计 %d 次（阈值 %d）",
				compiled.Config.Empty502ChannelWindowSeconds, chCount, compiled.Config.Empty502ChannelTripThreshold)
			if model.TripChannelHealth(channelID, tripReason) {
				model.RecordChannelTrip(channelID)
				model.AppendChannelHealthEvent(channelID, model.ChannelHealthEventTrip, tripReason)
				logger.LogWarn(c, fmt.Sprintf("request_guard: channel #%d tripped by empty_502 burst (%s)", channelID, tripReason))
				emitRequestGuardAlert(c, userID, tokenID, modelName, format, fmt.Sprintf("empty_502_channel_trip:ch%d", channelID), "channel_trip", enqueueRequestGuardFinding)
			}
		}
	}
}

// MarkRequestGuardEmpty502RetryCapped 标记本次请求因空完成 502 重试上限而提前终止重试。
func MarkRequestGuardEmpty502RetryCapped(c *gin.Context) {
	if res := GetRequestGuardResult(c); res != nil {
		res.mu.Lock()
		res.Empty502RetryCapped = true
		attempts := res.Empty502Attempts
		format := res.cachedFormat
		group := res.cachedGroup
		username := res.cachedUsername
		tokenName := res.cachedTokenName
		userID := res.cachedUserID
		tokenID := res.cachedTokenID
		res.mu.Unlock()
		if model.DB != nil {
			reqID := c.GetString(common.RequestIdKey)
			if reqID != "" {
				fallback := buildRequestGuardEventFromResult(reqID, userID, username, tokenID, tokenName, group, format, res)
				requestGuardAsyncWG.Add(1)
				gopool.Go(func() {
					defer requestGuardAsyncWG.Done()
					_ = model.UpdateRequestGuardEventEmpty502(reqID, attempts, true, fallback)
				})
			}
		}
	}
}

const distillationTTL = 15 * time.Minute

var recentDistillation = hot.NewHotCache[int, bool](hot.LRU, 10000).WithTTL(distillationTTL).Build()

func distillationKey(tokenID int) string {
	return "req_guard:recent_distillation:t:" + strconv.Itoa(tokenID)
}

func rememberDistillation(tokenID int) {
	recentDistillation.Set(tokenID, true)
	if !common.RedisEnabled || common.RDB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := common.RDB.Set(ctx, distillationKey(tokenID), "1", distillationTTL).Err(); err != nil {
		requestGuardJevRedisWarn("recent_distillation_set")
	}
}

func (r *RequestGuardResult) applyJevDetour(verdict *RequestGuardReviewVerdict) {
	if verdict.Decision != "detour" {
		return
	}
	r.addMatchedRule("second_stage:" + verdict.Reviewer)
	for _, tag := range verdict.DetourTags {
		r.addRiskTag(tag)
	}
}

// GetRequestGuardDetourTags 仅映射准入枚举。异步二审回填的 shadow_flag 不影响本次请求和重试。
func GetRequestGuardDetourTags(c *gin.Context) []string {
	r := GetRequestGuardResult(c)
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var tags []string
	for _, tag := range r.RiskTags {
		switch tag {
		case "non_stream_single_turn_no_tools":
			tag = operation_setting.RiskShape
		case "suspect_client_ua":
			tag = operation_setting.RiskSuspectUA
		case "recent_distillation":
			tag = operation_setting.RiskDistillation
		}
		if operation_setting.IsValidRiskDetourTag(tag) && !hasTag(tags, tag) {
			tags = append(tags, tag)
		}
	}
	return tags
}

func GetRequestGuardResult(c *gin.Context) *RequestGuardResult {
	if c == nil {
		return nil
	}
	v, ok := c.Get(string(constant.ContextKeyRequestGuardResult))
	if !ok {
		return nil
	}
	res, _ := v.(*RequestGuardResult)
	return res
}

// AppendRequestGuardAdminInfo 将风控初筛结果挂入 logs.other.admin_info.request_guard（仅管理员可见）。
func AppendRequestGuardAdminInfo(c *gin.Context, adminInfo map[string]interface{}) {
	if c == nil || adminInfo == nil {
		return
	}
	res := GetRequestGuardResult(c)
	if res == nil {
		return
	}
	// 普通干净放行且未触发空完成限制时保持日志精简；其余情况一律落盘便于灰区追踪与 #372 回放对照。
	if res.Decision == RequestGuardDecisionAllowClean &&
		!res.IsRisky() &&
		res.PolicyName == "" &&
		res.Empty502Attempts == 0 &&
		!res.Empty502RetryCapped &&
		!res.HasSecondStage() {
		return
	}
	adminInfo["request_guard"] = res.ToAdminInfoMap()
}

func buildRequestGuardError(c *gin.Context, format types.RelayFormat, statusCode int, code, zhMsg, enMsg string) *types.NewAPIError {
	msg := fmt.Sprintf("[请求风控] %s / [Request Guard] %s", zhMsg, enMsg)
	if id := c.GetString(common.RequestIdKey); id != "" {
		msg = common.MessageWithRequestId(msg, id)
	}
	if format == types.RelayFormatClaude {
		claudeType := "permission_error"
		switch statusCode {
		case http.StatusTooManyRequests:
			claudeType = "rate_limit_error"
		case http.StatusServiceUnavailable:
			claudeType = "api_error"
		}
		return types.WithClaudeError(types.ClaudeError{Type: claudeType, Message: msg}, statusCode, types.ErrOptionWithSkipRetry())
	}
	return types.WithOpenAIError(types.OpenAIError{
		Type: code, Code: code, Message: msg,
	}, statusCode, types.ErrOptionWithSkipRetry())
}

func logRequestGuardGrayTag(c *gin.Context, userID, tokenID int, group string, res *RequestGuardResult) {
	res.mu.Lock()
	defer res.mu.Unlock()
	payload := map[string]any{
		"rule":         usageanomaly.RuleRequestGuard,
		"decision":     res.Decision,
		"user_id":      userID,
		"token_id":     tokenID,
		"group":        group,
		"model":        truncateRunes(res.Shape.Model, 64),
		"risk_tags":    res.RiskTags,
		"content_hash": res.ContentHashPrefix,
		"stream":       res.Shape.Stream,
		"msg_count":    res.Shape.MessageCount,
		"tools_count":  res.Shape.ToolsCount,
	}
	if res.ClientTag != "" {
		payload["client_tag"] = res.ClientTag
	}
	if res.PolicyName != "" {
		payload["policy"] = res.PolicyName
	}
	line, _ := common.Marshal(payload)
	logger.LogInfo(c, string(line))
}

func emitRequestGuardAlert(
	c *gin.Context,
	userID, tokenID int,
	modelName string,
	format types.RelayFormat,
	reason, action string,
	recordFinding func(usageanomaly.Finding),
) {
	shouldRecord, shouldWarn := true, true
	if common.RedisEnabled && common.RDB != nil && userID > 0 {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 150*time.Millisecond)
		defer cancel()
		base := "req_guard:alert:{" + strconv.Itoa(userID) + "}:" + truncateRunes(reason, 32)
		res, err := requestGuardAlertThrottleScript.Run(ctx, common.RDB, []string{base + ":event", base + ":log"}).Int64Slice()
		if err == nil && len(res) == 2 {
			shouldRecord = res[0] == 1
			shouldWarn = res[1] == 1
		}
	}

	evidence := map[string]any{
		"rule":     usageanomaly.RuleRequestGuard,
		"action":   action,
		"reason":   reason,
		"user_id":  userID,
		"token_id": tokenID,
		"model":    truncateRunes(modelName, 128),
		"protocol": format,
		"group":    resolveRequestGuardGroup(c),
	}
	if shouldWarn {
		line, _ := common.Marshal(evidence)
		logger.LogWarn(c, string(line))
	}
	if shouldRecord && recordFinding != nil && userID > 0 {
		now := time.Now().Unix()
		evidence["node"] = common.NodeName
		recordFinding(usageanomaly.Finding{
			UserID:      userID,
			Username:    common.GetContextKeyString(c, constant.ContextKeyUserName),
			Rule:        usageanomaly.RuleRequestGuard,
			Severity:    usageanomaly.SeverityWarn,
			WindowStart: now - 60,
			WindowEnd:   now,
			Evidence:    evidence,
			Summary:     fmt.Sprintf("请求风控触发 %s（%s），令牌 #%d，%s", reason, action, tokenID, format),
			DedupeKey:   fmt.Sprintf("request_guard:%d:%s:%d", userID, truncateRunes(reason, 32), now),
		})
	}
}

func enqueueRequestGuardFinding(f usageanomaly.Finding) {
	if model.DB == nil {
		return
	}
	gopool.Go(func() {
		monitor := usageAnomalyMonitor{cfg: usageAnomalyBaseConfig()}
		if err := monitor.persistAndNotify(time.Now(), []usageanomaly.Finding{f}); err != nil {
			common.SysError("request_guard: " + err.Error())
		}
	})
}

func (n *usageAnomalyNotifier) notifyRequestGuard(ev *model.UsageAnomalyEvent, evidence map[string]any, loc *time.Location) {
	status := model.UsageAnomalyNotifySkipped
	var notifiedAt int64
	if n.enabled() {
		text := fmt.Sprintf("🛡️ 请求风控拦截 · %v\n原因：%v\n用户：%s (#%d)\n令牌：#%v\n分组：%v\n模型：%v\n协议：%v\n节点：%v\n时间：%s",
			evidence["action"], evidence["reason"], ev.Username, ev.UserId,
			evidence["token_id"], evidence["group"], evidence["model"], evidence["protocol"],
			evidence["node"], time.Unix(ev.WindowEnd, 0).In(loc).Format("2006-01-02 15:04:05 -07:00"))
		if err := n.send([]string{text}); err != nil {
			status = model.UsageAnomalyNotifyFailed
			common.SysError("request_guard: telegram: " + err.Error())
		} else {
			status = model.UsageAnomalyNotifySent
			notifiedAt = time.Now().Unix()
		}
	}
	if err := model.UpdateUsageAnomalyNotify(ev.Id, status, notifiedAt); err != nil {
		common.SysError("request_guard: update notification status: " + err.Error())
	}
}

func matchSubstring(target string, patterns []string) string {
	if target == "" || len(patterns) == 0 {
		return ""
	}
	for _, p := range patterns {
		if strings.Contains(target, p) {
			return p
		}
	}
	return ""
}

func hasAnyPrefix(target string, prefixes []string) bool {
	if target == "" || len(prefixes) == 0 {
		return false
	}
	for _, p := range prefixes {
		if strings.HasPrefix(target, p) {
			return true
		}
	}
	return false
}

func hasTag(tags []string, target string) bool {
	for _, t := range tags {
		if t == target {
			return true
		}
	}
	return false
}

func hasNonEmpty502RiskShape(tags []string) bool {
	for _, t := range tags {
		if t != "recent_empty_502" && t != "empty_502_triggered" && t != "recent_distillation" {
			return true
		}
	}
	return false
}

func resolveEffectiveSecondStageMode(compiled *operation_setting.CompiledRequestGuardConfig, group string) string {
	if compiled == nil || !compiled.Config.SecondStageEnabled || compiled.Config.SecondStageMode == operation_setting.SecondStageModeOff {
		return operation_setting.SecondStageModeOff
	}
	if len(compiled.SecondStageEnforceGroupSet) == 0 {
		return compiled.Config.SecondStageMode
	}
	if group != "" && compiled.SecondStageEnforceGroupSet[strings.ToLower(strings.TrimSpace(group))] {
		return operation_setting.SecondStageModeEnforce
	}
	if compiled.Config.SecondStageMode == operation_setting.SecondStageModeEnforce {
		return operation_setting.SecondStageModeShadowAsync
	}
	return compiled.Config.SecondStageMode
}

func resolveViolationCooldownHoldSeconds(steps []operation_setting.RequestGuardCooldownStep, count int64) int {
	hold := 0
	for _, step := range steps {
		if count >= int64(step.Count) && step.HoldSeconds > hold {
			hold = step.HoldSeconds
		}
	}
	return hold
}

func secondStageViolationWindowKey(perToken bool, userID, tokenID int) string {
	if perToken && tokenID > 0 {
		return fmt.Sprintf("req_guard:jev_viol:t:%d", tokenID)
	}
	if userID > 0 {
		return fmt.Sprintf("req_guard:jev_viol:u:%d", userID)
	}
	return ""
}

func secondStageViolationCooldownLockKey(perToken bool, userID, tokenID int) string {
	if perToken && tokenID > 0 {
		return fmt.Sprintf("req_guard:jev_viol:cooldown:t:%d", tokenID)
	}
	if userID > 0 {
		return fmt.Sprintf("req_guard:jev_viol:cooldown:u:%d", userID)
	}
	return ""
}

func isSecondStageViolationCooldownActive(c *gin.Context, cfg operation_setting.RequestGuardConfig, userID, tokenID int) bool {
	if !common.RedisEnabled || common.RDB == nil {
		return false
	}
	key := secondStageViolationCooldownLockKey(cfg.SecondStageViolationCooldownPerToken, userID, tokenID)
	if key == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 150*time.Millisecond)
	defer cancel()
	exists, err := common.RDB.Exists(ctx, key).Result()
	if err != nil {
		requestGuardFailOpen(c, "jev_viol_cooldown_get")
		return false
	}
	return exists > 0
}

func recordSecondStageViolationCooldown(c *gin.Context, cfg operation_setting.RequestGuardConfig, userID, tokenID int) (int64, int) {
	if !common.RedisEnabled || common.RDB == nil {
		return 0, 0
	}
	winKey := secondStageViolationWindowKey(cfg.SecondStageViolationCooldownPerToken, userID, tokenID)
	lockKey := secondStageViolationCooldownLockKey(cfg.SecondStageViolationCooldownPerToken, userID, tokenID)
	if winKey == "" || lockKey == "" || cfg.SecondStageViolationWindowSeconds <= 0 {
		return 0, 0
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 200*time.Millisecond)
	defer cancel()
	count, err := requestGuardSlideCountScript.Run(ctx, common.RDB, []string{winKey}, common.GetUUID(), cfg.SecondStageViolationWindowSeconds).Int64()
	if err != nil {
		requestGuardFailOpen(c, "jev_viol_count")
		return 0, 0
	}
	holdSec := resolveViolationCooldownHoldSeconds(cfg.SecondStageViolationCooldownSteps, count)
	if holdSec > 0 {
		if err := common.RDB.Set(ctx, lockKey, "1", time.Duration(holdSec)*time.Second).Err(); err != nil {
			requestGuardFailOpen(c, "jev_viol_cooldown_set")
		}
	}
	return count, holdSec
}

func shouldTriggerSecondStage(
	compiled *operation_setting.CompiledRequestGuardConfig,
	result *RequestGuardResult,
	c *gin.Context,
	parsed parsedGuardPayload,
) bool {
	if compiled == nil || !compiled.Config.SecondStageEnabled || compiled.Config.SecondStageMode == operation_setting.SecondStageModeOff {
		return false
	}
	if result == nil || len(result.RiskTags) == 0 {
		return false
	}
	if compiled.Config.SecondStageMinExcerptChars > 0 && parsed.Shape.TotalTextChars < compiled.Config.SecondStageMinExcerptChars {
		return false
	}
	if len(compiled.SecondStageTriggerTagSet) > 0 {
		matched := false
		for _, tag := range result.RiskTags {
			if compiled.SecondStageTriggerTagSet[strings.ToLower(tag)] {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	// 近期触发空完成 502 的令牌/用户强制 100% 进二审（忽略抽样率）
	if compiled.Config.SecondStageAlwaysReviewRecent502 && hasTag(result.RiskTags, "recent_empty_502") {
		return true
	}
	rate := compiled.Config.SecondStageSampleRate
	if rate <= 0 {
		return false
	}
	if rate >= 1 {
		return true
	}
	seed := c.GetString(common.RequestIdKey)
	if seed == "" {
		seed = result.fullContentHash
	}
	if seed == "" {
		seed = common.GetUUID()
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte("second_stage:"))
	_, _ = h.Write([]byte(seed))
	bucket := float64(h.Sum32()%10000) / 10000.0
	return bucket < rate
}

func isSecondStageFailClosed(compiled *operation_setting.CompiledRequestGuardConfig, group string, userID, tokenID int) bool {
	if compiled == nil {
		return false
	}
	if group != "" && compiled.SecondStageFailClosedGroupSet[strings.ToLower(strings.TrimSpace(group))] {
		return true
	}
	if tokenID > 0 && compiled.SecondStageFailClosedTokenSet[tokenID] {
		return true
	}
	if userID > 0 && compiled.SecondStageFailClosedUserSet[userID] {
		return true
	}
	return false
}

var secondStageErrNextWarn atomic.Int64

func handleSecondStageError(
	c *gin.Context,
	reviewerName string,
	err error,
	userID, tokenID int,
	modelName string,
	format types.RelayFormat,
	recordFinding func(usageanomaly.Finding),
) {
	if errors.Is(err, ErrJevAuthFailed) {
		emitRequestGuardAlert(c, userID, tokenID, modelName, format, "jev_auth_or_billing_failed", "jev_error", recordFinding)
		logger.LogWarn(c, fmt.Sprintf("request_guard: second-stage reviewer %s auth/billing error: %v", reviewerName, err))
		return
	}
	if errors.Is(err, ErrJevNotConfigured) || errors.Is(err, ErrJevCircuitOpen) {
		now := time.Now().Unix()
		if next := secondStageErrNextWarn.Load(); now >= next && secondStageErrNextWarn.CompareAndSwap(next, now+60) {
			logger.LogWarn(c, fmt.Sprintf("request_guard: second-stage reviewer %s skipped: %v", reviewerName, err))
		}
		return
	}
	logger.LogWarn(c, fmt.Sprintf("request_guard: second-stage reviewer %s failed (fail-open): %v", reviewerName, err))
}

// dispatchSecondStageShadowAsync 0ms 旁路异步二审：不阻塞主请求，不触碰 gin.Context，
// 审完后线程安全回填 RequestGuardResult.SecondStage（供请求结束落盘 admin_info）并异步回写事件表与结构化日志。
func dispatchSecondStageShadowAsync(
	reviewer SecondStageReviewer,
	input RequestGuardReviewInput,
	result *RequestGuardResult,
	timeoutMs int,
	distillationThreshold float64,
	recordFinding func(usageanomaly.Finding),
	username string,
	tokenName string,
) {
	timeout := time.Duration(timeoutMs) * time.Millisecond
	if timeout < 500*time.Millisecond {
		timeout = 1500 * time.Millisecond
	}
	requestGuardAsyncWG.Add(1)
	gopool.Go(func() {
		defer requestGuardAsyncWG.Done()
		bgCtx, cancel := context.WithTimeout(context.Background(), timeout+500*time.Millisecond)
		defer cancel()

		verdict, err := reviewer.Review(bgCtx, input)
		if err != nil {
			if errors.Is(err, ErrJevAuthFailed) {
				common.SysError(fmt.Sprintf("request_guard: shadow_async reviewer %s auth/billing error: %v", reviewer.Name(), err))
				if recordFinding != nil && input.UserID > 0 {
					now := time.Now().Unix()
					recordFinding(usageanomaly.Finding{
						UserID:      input.UserID,
						Username:    username,
						Rule:        usageanomaly.RuleRequestGuard,
						Severity:    usageanomaly.SeverityWarn,
						WindowStart: now - 60,
						WindowEnd:   now,
						Evidence: map[string]any{
							"rule":     usageanomaly.RuleRequestGuard,
							"action":   "jev_error",
							"reason":   "jev_auth_or_billing_failed",
							"user_id":  input.UserID,
							"token_id": input.TokenID,
							"group":    input.Group,
							"model":    truncateRunes(input.Model, 128),
							"protocol": input.Format,
							"node":     common.NodeName,
						},
						Summary:   fmt.Sprintf("请求风控二审 Jev 鉴权/计费异常：%v", err),
						DedupeKey: fmt.Sprintf("request_guard:jev_auth:%d", now/600),
					})
				}
				return
			}
			now := time.Now().Unix()
			if next := secondStageErrNextWarn.Load(); now >= next && secondStageErrNextWarn.CompareAndSwap(next, now+60) {
				common.SysLog(fmt.Sprintf("request_guard: shadow_async reviewer %s failed: %v", reviewer.Name(), err))
			}
			return
		}
		if verdict == nil {
			return
		}
		if verdict.Reviewer == "" {
			verdict.Reviewer = reviewer.Name()
		}
		if input.TokenID > 0 && distillationThreshold > 0 && !input.Shape.IsSafeCodingShape() && verdict.Scores[JevQuestionBulkDistillation] >= distillationThreshold {
			rememberDistillation(input.TokenID)
		}
		if verdict.Decision == "block" || verdict.Decision == "detour" {
			verdict.Decision = "shadow_flag"
		}
		result.mu.Lock()
		if verdict.Decision == "shadow_flag" {
			result.addMatchedRule("second_stage:" + verdict.Reviewer)
			result.addRiskTag("second_stage_block_shadow")
		}
		result.mu.Unlock()
		result.SetSecondStage(verdict)

		if capture, reason := shouldCaptureSecondStageEvidence(verdict, false); capture {
			if latest := operation_setting.GetRequestGuardConfig(); latest != nil {
				SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
					RequestID:     input.RequestID,
					ContentHash:   input.ContentHash,
					SystemText:    input.SystemExcerpt,
					UserText:      input.UserExcerpt,
					PreClipped:    true,
					Decision:      verdict.Decision,
					CaptureReason: reason,
					Model:         input.Model,
					UserID:        input.UserID,
					TokenID:       input.TokenID,
					Group:         input.Group,
				}, latest.Config)
			}
		}

		if model.DB != nil {
			ev := buildRequestGuardEventFromResult(
				input.RequestID,
				input.UserID,
				username,
				input.TokenID,
				tokenName,
				input.Group,
				input.Format,
				result,
			)
			if ev != nil {
				if err := model.UpdateRequestGuardEventSecondStage(ev); err != nil {
					logRequestGuardPersistErr("request_guard: persist shadow_async event failed: " + err.Error())
				}
			}
		}

		hashPrefix := input.ContentHash
		if len(hashPrefix) > 16 {
			hashPrefix = hashPrefix[:16]
		}
		logPayload := map[string]any{
			"rule":         "request_guard_jev_shadow",
			"request_id":   input.RequestID,
			"user_id":      input.UserID,
			"token_id":     input.TokenID,
			"group":        input.Group,
			"model":        truncateRunes(input.Model, 64),
			"content_hash": hashPrefix,
			"risk_tags":    input.RiskTags,
			"decision":     verdict.Decision,
			"risk_level":   verdict.RiskLevel,
			"scores":       verdict.Scores,
			"cached":       verdict.Cached,
			"latency_ms":   verdict.LatencyMs,
			"reason":       verdict.Reason,
		}
		line, _ := common.Marshal(logPayload)
		common.SysLog(string(line))
	})
}

func shouldPersistRequestGuardEvent(res *RequestGuardResult) bool {
	if res == nil {
		return false
	}
	res.mu.Lock()
	defer res.mu.Unlock()
	if res.Decision == RequestGuardDecisionBlocked ||
		res.Decision == RequestGuardDecisionRateLimited ||
		res.Decision == RequestGuardDecisionGrayTagged {
		return true
	}
	return len(res.RiskTags) > 0 || res.PolicyName != "" || res.SecondStage != nil || res.Empty502Attempts > 0 || res.Empty502RetryCapped
}

func buildRequestGuardEventFromResult(
	requestID string,
	userID int,
	username string,
	tokenID int,
	tokenName string,
	group string,
	format types.RelayFormat,
	res *RequestGuardResult,
) *model.RequestGuardEvent {
	if res == nil {
		return nil
	}
	res.mu.Lock()
	defer res.mu.Unlock()

	riskTagsJSON := "[]"
	if len(res.RiskTags) > 0 {
		if b, err := common.Marshal(res.RiskTags); err == nil {
			riskTagsJSON = string(b)
		}
	}
	matchedRulesJSON := "[]"
	if len(res.MatchedRules) > 0 {
		if b, err := common.Marshal(res.MatchedRules); err == nil {
			matchedRulesJSON = string(b)
		}
	}
	shapeJSON := "{}"
	if b, err := common.Marshal(res.Shape); err == nil {
		shapeJSON = string(b)
	}

	ev := &model.RequestGuardEvent{
		RequestId:             requestID,
		CreatedAt:             common.GetTimestamp(),
		UserId:                userID,
		Username:              truncateRunes(username, 64),
		TokenId:               tokenID,
		TokenName:             truncateRunes(tokenName, 128),
		UseGroup:              truncateRunes(group, 64),
		ModelName:             truncateRunes(res.Shape.Model, 128),
		Protocol:              string(format),
		NodeName:              truncateRunes(common.NodeName, 64),
		ClientTag:             truncateRunes(res.ClientTag, 64),
		ContentHash:           truncateRunes(res.ContentHashPrefix, 32),
		Decision:              res.Decision,
		Mode:                  res.Mode,
		RiskTags:              riskTagsJSON,
		MatchedRules:          matchedRulesJSON,
		PolicyName:            truncateRunes(res.PolicyName, 64),
		Shape:                 shapeJSON,
		RecentEmpty502User:    res.RecentEmpty502User,
		RecentEmpty502Token:   res.RecentEmpty502Token,
		Empty502Attempts:      res.Empty502Attempts,
		Empty502RetryCapped:   res.Empty502RetryCapped,
		IsEmpty502Cooldown:    hasTag(res.RiskTags, "empty_502_cooldown"),
		IsEmpty502Fingerprint: hasTag(res.RiskTags, "empty_502_fingerprint_repeat"),
	}
	if res.SecondStage != nil {
		ev.HasSecondStage = true
		ev.SecondStageReviewer = truncateRunes(res.SecondStage.Reviewer, 32)
		ev.SecondStageDecision = truncateRunes(res.SecondStage.Decision, 32)
		ev.SecondStageRiskLevel = truncateRunes(res.SecondStage.RiskLevel, 32)
		ev.ScoreJailbreak = res.SecondStage.Scores[JevQuestionJailbreak]
		ev.ScoreExplicitNSFW = res.SecondStage.Scores[JevQuestionExplicitNSFW]
		ev.ScoreHighRiskAbuse = res.SecondStage.Scores[JevQuestionHighRiskAbuse]
		ev.ScoreBulkDistillation = res.SecondStage.Scores[JevQuestionBulkDistillation]
		ev.SecondStageCached = res.SecondStage.Cached
		ev.SecondStageLatencyMs = res.SecondStage.LatencyMs
		ev.SecondStageReason = truncateRunes(res.SecondStage.Reason, 255)
	}
	return ev
}

var (
	requestGuardPersistErrNextLog atomic.Int64
	requestGuardAsyncWG           sync.WaitGroup
)

// WaitRequestGuardAsyncForTest 等待在途的风控异步协程（事件落库与 shadow_async 二审）结束，供测试消除竞态。
func WaitRequestGuardAsyncForTest() {
	requestGuardAsyncWG.Wait()
	FlushRequestGuardEvidenceForTest()
}

func logRequestGuardPersistErr(msg string) {
	now := time.Now().Unix()
	if next := requestGuardPersistErrNextLog.Load(); now >= next && requestGuardPersistErrNextLog.CompareAndSwap(next, now+60) {
		common.SysError(msg)
	}
}

func persistRequestGuardEventAsync(c *gin.Context, format types.RelayFormat, res *RequestGuardResult) {
	if model.DB == nil || !shouldPersistRequestGuardEvent(res) {
		return
	}
	ev := buildRequestGuardEventFromResult(
		c.GetString(common.RequestIdKey),
		c.GetInt("id"),
		common.GetContextKeyString(c, constant.ContextKeyUserName),
		c.GetInt("token_id"),
		c.GetString("token_name"),
		resolveRequestGuardGroup(c),
		format,
		res,
	)
	if ev == nil {
		return
	}
	requestGuardAsyncWG.Add(1)
	gopool.Go(func() {
		defer requestGuardAsyncWG.Done()
		if err := model.UpsertRequestGuardEvent(ev); err != nil {
			logRequestGuardPersistErr("request_guard: persist event failed: " + err.Error())
		}
	})
}
