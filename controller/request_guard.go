package controller

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/usageanomaly"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

var requestGuardConfigMu sync.Mutex

type requestGuardJevProviderViewDTO struct {
	operation_setting.MaskedRequestGuardJevProvider
	Circuit service.JevCircuitStatus `json:"circuit"`
}

func buildJevProviderViews(cfg operation_setting.RequestGuardConfig) []requestGuardJevProviderViewDTO {
	masked := operation_setting.GetMaskedRequestGuardJevProviders(cfg)
	views := make([]requestGuardJevProviderViewDTO, 0, len(masked))
	for _, p := range masked {
		views = append(views, requestGuardJevProviderViewDTO{
			MaskedRequestGuardJevProvider: p,
			Circuit:                       service.GetJevProviderCircuitStatus(p.ID),
		})
	}
	return views
}

// GetRequestGuardConfig GET /api/request_guard/config
// 管理员可查看当前生效配置与默认配置，仅 root 允许修改；二审 Jev 上游密钥仅返回脱敏状态，不返回明文。
func GetRequestGuardConfig(c *gin.Context) {
	current := operation_setting.GetRequestGuardConfig().Config
	common.ApiSuccess(c, gin.H{
		"config":                 current,
		"defaults":               operation_setting.DefaultRequestGuardConfig(),
		"can_edit":               c.GetInt("role") >= common.RoleRootUser,
		"node_name":              common.NodeName,
		"jev_api_key_configured": operation_setting.HasRequestGuardJevApiKey(),
		"jev_api_key_source":     operation_setting.RequestGuardJevApiKeySource(),
		"jev_api_key_masked":     operation_setting.MaskRequestGuardJevApiKey(),
		"jev_providers":          buildJevProviderViews(current),
		"jev_circuit":            service.GetJevCircuitStatus(),
	})
}

type requestGuardJevProviderInput struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Enabled     bool   `json:"enabled"`
	BaseURL     string `json:"base_url"`
	Model       string `json:"model"`
	ApiKey      string `json:"api_key"`
	ClearApiKey bool   `json:"clear_api_key"`
}

type requestGuardKeyPayload struct {
	JevApiKey      *string                         `json:"jev_api_key"`
	ClearJevApiKey bool                            `json:"clear_jev_api_key"`
	JevProviders   *[]requestGuardJevProviderInput `json:"jev_providers"`
}

// UpdateRequestGuardConfig PUT /api/request_guard/config
// 仅 root 可改；未传字段回落默认值，任一字段不合法整体拒绝。保存后通过 options 表双节点热同步。
// 支持多上游 Jev 节点池（RequestGuardJevProvidersKey）与旧单键（RequestGuardJevApiKey）脱敏热更新。
func UpdateRequestGuardConfig(c *gin.Context) {
	rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
	if err != nil {
		common.ApiErrorMsg(c, "read request body failed: "+err.Error())
		return
	}

	cfg := operation_setting.DefaultRequestGuardConfig()
	if err := common.Unmarshal(rawBody, &cfg); err != nil {
		common.ApiErrorMsg(c, "invalid request body: "+err.Error())
		return
	}
	compiled, err := operation_setting.CompileRequestGuardConfig(cfg)
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}

	var keyPayload requestGuardKeyPayload
	_ = common.Unmarshal(rawBody, &keyPayload)

	requestGuardConfigMu.Lock()
	defer requestGuardConfigMu.Unlock()

	serialized := operation_setting.RequestGuardConfigToJSONString(compiled.Config)
	updates := map[string]string{
		operation_setting.RequestGuardOptionKey: serialized,
	}
	keyAction := "unchanged"
	if keyPayload.ClearJevApiKey {
		updates[operation_setting.RequestGuardJevApiKeyOptionKey] = ""
		keyAction = "cleared"
	} else if keyPayload.JevApiKey != nil {
		trimmedKey := strings.TrimSpace(*keyPayload.JevApiKey)
		if !operation_setting.IsMaskedSecretPlaceholder(trimmedKey) {
			updates[operation_setting.RequestGuardJevApiKeyOptionKey] = trimmedKey
			keyAction = "updated"
		}
	}

	providersAction := "unchanged"
	if keyPayload.JevProviders != nil {
		existingMap := make(map[string]operation_setting.RequestGuardJevProvider)
		for _, ep := range operation_setting.GetRequestGuardJevProviders() {
			existingMap[ep.ID] = ep
		}
		merged := make([]operation_setting.RequestGuardJevProvider, 0, len(*keyPayload.JevProviders))
		for _, item := range *keyPayload.JevProviders {
			resolvedKey := strings.TrimSpace(item.ApiKey)
			if item.ClearApiKey {
				resolvedKey = ""
			} else if operation_setting.IsMaskedSecretPlaceholder(resolvedKey) {
				if prev, ok := existingMap[strings.TrimSpace(item.ID)]; ok {
					resolvedKey = prev.ApiKey
				} else {
					resolvedKey = ""
				}
			}
			merged = append(merged, operation_setting.RequestGuardJevProvider{
				ID:      item.ID,
				Name:    item.Name,
				Enabled: item.Enabled,
				BaseURL: item.BaseURL,
				Model:   item.Model,
				ApiKey:  resolvedKey,
			})
		}
		validated, err := operation_setting.ValidateRequestGuardJevProviders(merged)
		if err != nil {
			common.ApiErrorMsg(c, err.Error())
			return
		}
		b, err := common.Marshal(validated)
		if err != nil {
			common.ApiErrorMsg(c, "marshal jev_providers failed: "+err.Error())
			return
		}
		updates[operation_setting.RequestGuardJevProvidersOptionKey] = string(b)
		providersAction = fmt.Sprintf("updated(%d)", len(validated))
	}

	if err := model.UpdateOptionsBulk(updates); err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAudit(c, usageanomaly.ActionRequestGuardConfigUpdate, map[string]interface{}{
		"enabled":                   compiled.Config.Enabled,
		"mode":                      compiled.Config.Mode,
		"source_policies":           len(compiled.Config.SourcePolicies),
		"second_stage_enabled":      compiled.Config.SecondStageEnabled,
		"second_stage_mode":         compiled.Config.SecondStageMode,
		"jev_api_key_action":        keyAction,
		"jev_providers_action":      providersAction,
		"evidence_sampling_enabled": compiled.Config.SecondStageEvidenceSamplingEnabled,
		"evidence_ttl_seconds":      compiled.Config.SecondStageEvidenceTTLSeconds,
		"evidence_max_bytes":        compiled.Config.SecondStageEvidenceMaxBytes,
		"evidence_peer_nodes":       len(compiled.Config.SecondStageEvidencePeerNodes),
		"custom_rules_count":        len(compiled.Config.SecondStageCustomRules),
	})
	latestCfg := operation_setting.GetRequestGuardConfig().Config
	common.ApiSuccess(c, gin.H{
		"config":                 latestCfg,
		"can_edit":               true,
		"node_name":              common.NodeName,
		"jev_api_key_configured": operation_setting.HasRequestGuardJevApiKey(),
		"jev_api_key_source":     operation_setting.RequestGuardJevApiKeySource(),
		"jev_api_key_masked":     operation_setting.MaskRequestGuardJevApiKey(),
		"jev_providers":          buildJevProviderViews(latestCfg),
		"jev_circuit":            service.GetJevCircuitStatus(),
	})
}

func resolveRequestGuardTimeRange(c *gin.Context) (int64, int64, string) {
	now := time.Now().Unix()
	startTs, _ := strconv.ParseInt(strings.TrimSpace(c.Query("start_timestamp")), 10, 64)
	endTs, _ := strconv.ParseInt(strings.TrimSpace(c.Query("end_timestamp")), 10, 64)
	rangeParam := strings.ToLower(strings.TrimSpace(c.Query("range")))
	if startTs > 0 {
		if endTs <= 0 {
			endTs = now
		}
		return startTs, endTs, "custom"
	}
	var dur time.Duration
	switch rangeParam {
	case "1h":
		dur = time.Hour
	case "6h":
		dur = 6 * time.Hour
	case "3d":
		dur = 3 * 24 * time.Hour
	case "7d":
		dur = 7 * 24 * time.Hour
	case "30d":
		dur = 30 * 24 * time.Hour
	default:
		rangeParam = "24h"
		dur = 24 * time.Hour
	}
	return now - int64(dur.Seconds()), now, rangeParam
}

// GetRequestGuardOverview GET /api/request_guard/overview?range=24h
// 轻量化聚合查询：拦截/限流/灰区/shadow_flag/502冷却统计、Jev 缓存命中率、P95 延迟与 4 维度命中分布。
func GetRequestGuardOverview(c *gin.Context) {
	startTs, endTs, rangeKey := resolveRequestGuardTimeRange(c)
	cfg := operation_setting.GetRequestGuardConfig().Config
	thresholds := model.RequestGuardDimensionThresholds{
		Jailbreak:        cfg.SecondStageThresholdJailbreak,
		ExplicitNSFW:     cfg.SecondStageThresholdExplicitNSFW,
		HighRiskAbuse:    cfg.SecondStageThresholdHighRiskAbuse,
		BulkDistillation: cfg.SecondStageThresholdBulkDistillation,
	}
	overview, err := model.GetRequestGuardOverview(startTs, endTs, thresholds)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"range":                  rangeKey,
		"overview":               overview,
		"enabled":                cfg.Enabled,
		"mode":                   cfg.Mode,
		"second_stage_enabled":   cfg.SecondStageEnabled,
		"second_stage_mode":      cfg.SecondStageMode,
		"can_edit":               c.GetInt("role") >= common.RoleRootUser,
		"node_name":              common.NodeName,
		"jev_api_key_configured": operation_setting.HasRequestGuardJevApiKey(),
		"jev_api_key_source":     operation_setting.RequestGuardJevApiKeySource(),
		"jev_api_key_masked":     operation_setting.MaskRequestGuardJevApiKey(),
		"jev_providers":          buildJevProviderViews(cfg),
		"jev_circuit":            service.GetJevCircuitStatus(),
	})
}

type requestGuardEventSecondStageDTO struct {
	Reviewer     string             `json:"reviewer"`
	Decision     string             `json:"decision"`
	RiskLevel    string             `json:"risk_level"`
	Scores       map[string]float64 `json:"scores"`
	Cached       bool               `json:"cached"`
	LatencyMs    int64              `json:"latency_ms"`
	Reason       string             `json:"reason,omitempty"`
}

type requestGuardEventItemDTO struct {
	Id                    int                              `json:"id"`
	RequestId             string                           `json:"request_id"`
	CreatedAt             int64                            `json:"created_at"`
	UserId                int                              `json:"user_id"`
	Username              string                           `json:"username"`
	TokenId               int                              `json:"token_id"`
	TokenName             string                           `json:"token_name"`
	Group                 string                           `json:"group"`
	Model                 string                           `json:"model"`
	Protocol              string                           `json:"protocol"`
	NodeName              string                           `json:"node_name"`
	ClientTag             string                           `json:"client_tag,omitempty"`
	ContentHash           string                           `json:"content_hash,omitempty"`
	Decision              string                           `json:"decision"`
	Mode                  string                           `json:"mode"`
	RiskTags              []string                         `json:"risk_tags"`
	MatchedRules          []string                         `json:"matched_rules"`
	PolicyName            string                           `json:"policy_name,omitempty"`
	Shape                 service.RequestGuardShape        `json:"shape"`
	RecentEmpty502User    int64                            `json:"recent_empty_502_user"`
	RecentEmpty502Token   int64                            `json:"recent_empty_502_token"`
	Empty502Attempts      int                              `json:"empty_502_attempts"`
	Empty502RetryCapped   bool                             `json:"empty_502_retry_capped"`
	IsEmpty502Cooldown    bool                             `json:"is_empty_502_cooldown"`
	IsEmpty502Fingerprint bool                             `json:"is_empty_502_fingerprint"`
	SecondStage           *requestGuardEventSecondStageDTO `json:"second_stage,omitempty"`
}

func formatRequestGuardEventItem(ev model.RequestGuardEvent) requestGuardEventItemDTO {
	var riskTags []string
	if ev.RiskTags != "" {
		_ = common.UnmarshalJsonStr(ev.RiskTags, &riskTags)
	}
	if riskTags == nil {
		riskTags = []string{}
	}
	var matchedRules []string
	if ev.MatchedRules != "" {
		_ = common.UnmarshalJsonStr(ev.MatchedRules, &matchedRules)
	}
	if matchedRules == nil {
		matchedRules = []string{}
	}
	var shape service.RequestGuardShape
	if ev.Shape != "" {
		_ = common.UnmarshalJsonStr(ev.Shape, &shape)
	}

	item := requestGuardEventItemDTO{
		Id:                    ev.Id,
		RequestId:             ev.RequestId,
		CreatedAt:             ev.CreatedAt,
		UserId:                ev.UserId,
		Username:              ev.Username,
		TokenId:               ev.TokenId,
		TokenName:             ev.TokenName,
		Group:                 ev.UseGroup,
		Model:                 ev.ModelName,
		Protocol:              ev.Protocol,
		NodeName:              ev.NodeName,
		ClientTag:             ev.ClientTag,
		ContentHash:           ev.ContentHash,
		Decision:              ev.Decision,
		Mode:                  ev.Mode,
		RiskTags:              riskTags,
		MatchedRules:          matchedRules,
		PolicyName:            ev.PolicyName,
		Shape:                 shape,
		RecentEmpty502User:    ev.RecentEmpty502User,
		RecentEmpty502Token:   ev.RecentEmpty502Token,
		Empty502Attempts:      ev.Empty502Attempts,
		Empty502RetryCapped:   ev.Empty502RetryCapped,
		IsEmpty502Cooldown:    ev.IsEmpty502Cooldown,
		IsEmpty502Fingerprint: ev.IsEmpty502Fingerprint,
	}
	if ev.HasSecondStage {
		item.SecondStage = &requestGuardEventSecondStageDTO{
			Reviewer:  ev.SecondStageReviewer,
			Decision:  ev.SecondStageDecision,
			RiskLevel: ev.SecondStageRiskLevel,
			Scores: map[string]float64{
				service.JevQuestionJailbreak:        ev.ScoreJailbreak,
				service.JevQuestionExplicitNSFW:     ev.ScoreExplicitNSFW,
				service.JevQuestionHighRiskAbuse:    ev.ScoreHighRiskAbuse,
				service.JevQuestionBulkDistillation: ev.ScoreBulkDistillation,
			},
			Cached:    ev.SecondStageCached,
			LatencyMs: ev.SecondStageLatencyMs,
			Reason:    ev.SecondStageReason,
		}
	}
	return item
}

// GetRequestGuardEvents GET /api/request_guard/events
// 拦截与 Shadow 观测明细复核台（不含请求原文）。
func GetRequestGuardEvents(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	startTs, endTs, _ := resolveRequestGuardTimeRange(c)

	q := model.RequestGuardEventQuery{
		StartTime:   startTs,
		EndTime:     endTs,
		Decision:    strings.TrimSpace(c.Query("decision")),
		RiskTag:     strings.TrimSpace(c.Query("risk_tag")),
		ScoreDim:    strings.TrimSpace(c.Query("score_dim")),
		Username:    strings.TrimSpace(c.Query("username")),
		Group:       strings.TrimSpace(c.Query("group")),
		Model:       strings.TrimSpace(c.Query("model")),
		ContentHash: strings.TrimSpace(c.Query("content_hash")),
	}
	if v := strings.TrimSpace(c.Query("min_score")); v != "" {
		if parsed, err := strconv.ParseFloat(v, 64); err == nil && parsed > 0 && parsed <= 1 {
			q.MinScore = parsed
		}
	}
	q.UserId, _ = strconv.Atoi(strings.TrimSpace(c.Query("user_id")))
	q.TokenId, _ = strconv.Atoi(strings.TrimSpace(c.Query("token_id")))

	rows, total, err := model.ListRequestGuardEvents(q, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	items := make([]requestGuardEventItemDTO, 0, len(rows))
	for _, r := range rows {
		items = append(items, formatRequestGuardEventItem(r))
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(items)
	common.ApiSuccess(c, pageInfo)
}

// TestRequestGuardJev POST /api/request_guard/jev/test
// Jev 二审连通性自检；普通管理员可测当前生效上游或指定已保存 provider_id，root 可传临时 base_url/jev_api_key 做保存前预检。
func TestRequestGuardJev(c *gin.Context) {
	var req struct {
		ProviderID string `json:"provider_id"`
		JevApiKey  string `json:"jev_api_key"`
		BaseURL    string `json:"base_url"`
		Endpoint   string `json:"endpoint"`
		Model      string `json:"model"`
		TimeoutMs  int    `json:"timeout_ms"`
	}
	if c.Request.ContentLength > 0 {
		if err := common.DecodeJson(c.Request.Body, &req); err != nil {
			common.ApiErrorMsg(c, "invalid request body: "+err.Error())
			return
		}
	}

	req.ProviderID = strings.TrimSpace(req.ProviderID)
	req.JevApiKey = strings.TrimSpace(req.JevApiKey)
	if operation_setting.IsMaskedSecretPlaceholder(req.JevApiKey) {
		req.JevApiKey = ""
	}
	endpoint := strings.TrimSpace(req.BaseURL)
	if endpoint == "" {
		endpoint = strings.TrimSpace(req.Endpoint)
	}
	req.Model = strings.TrimSpace(req.Model)

	if (req.JevApiKey != "" || endpoint != "") && c.GetInt("role") < common.RoleRootUser {
		common.ApiErrorMsg(c, "仅超级管理员支持自定义密钥或 Endpoint 自检")
		return
	}
	if endpoint != "" && !strings.HasPrefix(endpoint, "https://") && !strings.HasPrefix(endpoint, "http://") {
		common.ApiErrorMsg(c, "base_url must start with https:// or http://")
		return
	}

	result := service.TestJevConnection(c.Request.Context(), req.ProviderID, endpoint, req.JevApiKey, req.Model, req.TimeoutMs)
	cfg := operation_setting.GetRequestGuardConfig().Config
	common.ApiSuccess(c, gin.H{
		"result":        result,
		"jev_circuit":   service.GetJevCircuitStatus(),
		"jev_providers": buildJevProviderViews(cfg),
	})
}

// QuickActionRequestGuard POST /api/request_guard/quick_action
// 仅 root 可执行：从复核台一键将用户/令牌/分组/内容哈希加入豁免、黑名单或 fail-closed 观察名单。
func QuickActionRequestGuard(c *gin.Context) {
	var req struct {
		Action         string `json:"action"`          // add_exempt | add_blacklist | add_fail_closed
		TargetType     string `json:"target_type"`     // user | token | group | content_hash
		Value          string `json:"value"`           // ID 或字符串
		RemoveConflict bool   `json:"remove_conflict"` // 加黑名单时自动移出豁免，反之亦然
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorMsg(c, "invalid request body: "+err.Error())
		return
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	targetType := strings.ToLower(strings.TrimSpace(req.TargetType))
	valStr := strings.TrimSpace(req.Value)
	if valStr == "" {
		common.ApiErrorMsg(c, "value is required")
		return
	}

	requestGuardConfigMu.Lock()
	defer requestGuardConfigMu.Unlock()

	cfg := cloneRequestGuardConfig(operation_setting.GetRequestGuardConfig().Config)
	alreadyExists := false

	switch action {
	case "add_exempt":
		id, err := parsePositiveID(valStr)
		if err != nil {
			common.ApiErrorMsg(c, err.Error())
			return
		}
		switch targetType {
		case "user":
			cfg.ExemptUserIDs, alreadyExists = appendUniqueInt(cfg.ExemptUserIDs, id)
			if req.RemoveConflict {
				cfg.BlacklistUserIDs = removeInt(cfg.BlacklistUserIDs, id)
			}
		case "token":
			cfg.ExemptTokenIDs, alreadyExists = appendUniqueInt(cfg.ExemptTokenIDs, id)
			if req.RemoveConflict {
				cfg.BlacklistTokenIDs = removeInt(cfg.BlacklistTokenIDs, id)
			}
		default:
			common.ApiErrorMsg(c, "add_exempt only supports target_type user or token")
			return
		}

	case "add_blacklist":
		switch targetType {
		case "user":
			id, err := parsePositiveID(valStr)
			if err != nil {
				common.ApiErrorMsg(c, err.Error())
				return
			}
			cfg.BlacklistUserIDs, alreadyExists = appendUniqueInt(cfg.BlacklistUserIDs, id)
			if req.RemoveConflict {
				cfg.ExemptUserIDs = removeInt(cfg.ExemptUserIDs, id)
			}
		case "token":
			id, err := parsePositiveID(valStr)
			if err != nil {
				common.ApiErrorMsg(c, err.Error())
				return
			}
			cfg.BlacklistTokenIDs, alreadyExists = appendUniqueInt(cfg.BlacklistTokenIDs, id)
			if req.RemoveConflict {
				cfg.ExemptTokenIDs = removeInt(cfg.ExemptTokenIDs, id)
			}
		case "content_hash":
			hash := strings.ToLower(valStr)
			if len(hash) < 8 {
				common.ApiErrorMsg(c, "content_hash must be at least 8 characters")
				return
			}
			cfg.BlacklistContentHashes, alreadyExists = appendUniqueLowerStr(cfg.BlacklistContentHashes, hash)
		default:
			common.ApiErrorMsg(c, "add_blacklist only supports target_type user, token or content_hash")
			return
		}

	case "add_fail_closed":
		switch targetType {
		case "user":
			id, err := parsePositiveID(valStr)
			if err != nil {
				common.ApiErrorMsg(c, err.Error())
				return
			}
			cfg.SecondStageFailClosedUserIDs, alreadyExists = appendUniqueInt(cfg.SecondStageFailClosedUserIDs, id)
		case "token":
			id, err := parsePositiveID(valStr)
			if err != nil {
				common.ApiErrorMsg(c, err.Error())
				return
			}
			cfg.SecondStageFailClosedTokenIDs, alreadyExists = appendUniqueInt(cfg.SecondStageFailClosedTokenIDs, id)
		case "group":
			cfg.SecondStageFailClosedGroups, alreadyExists = appendUniqueLowerStr(cfg.SecondStageFailClosedGroups, valStr)
		default:
			common.ApiErrorMsg(c, "add_fail_closed only supports target_type user, token or group")
			return
		}

	default:
		common.ApiErrorMsg(c, fmt.Sprintf("invalid action %q", action))
		return
	}

	compiled, err := operation_setting.CompileRequestGuardConfig(cfg)
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}

	updates := map[string]string{
		operation_setting.RequestGuardOptionKey: operation_setting.RequestGuardConfigToJSONString(compiled.Config),
	}
	if err := model.UpdateOptionsBulk(updates); err != nil {
		common.ApiError(c, err)
		return
	}

	recordManageAudit(c, usageanomaly.ActionRequestGuardQuickAction, map[string]interface{}{
		"action":          action,
		"target_type":     targetType,
		"value":           valStr,
		"already_exists":  alreadyExists,
		"remove_conflict": req.RemoveConflict,
	})

	common.ApiSuccess(c, gin.H{
		"config":         operation_setting.GetRequestGuardConfig().Config,
		"already_exists": alreadyExists,
	})
}

// GetRequestGuardEventEvidence GET /api/request_guard/events/:request_id/evidence
// 管理员（含普通管理员与超级管理员）可查看；先查本机 Redis / 本地短期归档，未命中时单跳透明拉取对端节点（绝不写入永久库）。
func GetRequestGuardEventEvidence(c *gin.Context) {
	if c.GetInt("role") < common.RoleAdminUser {
		common.ApiErrorMsg(c, "仅管理员可查看抽样取证片段")
		return
	}
	requestID := strings.TrimSpace(c.Param("request_id"))
	if requestID == "" || len(requestID) > 64 {
		common.ApiErrorMsg(c, "invalid request_id")
		return
	}
	cfg := operation_setting.GetRequestGuardConfig().Config
	res := service.GetRequestGuardEvidenceSampleResolved(c.Request.Context(), requestID, true)
	payload := gin.H{
		"available":        res.Found,
		"sampling_enabled": cfg.SecondStageEvidenceSamplingEnabled,
		"current_node":     common.NodeName,
		"resolved_node":    res.ResolvedNode,
		"from_peer":        res.FromPeer,
		"sample":           res.Sample,
	}
	if res.PeerError != "" {
		payload["peer_error"] = res.PeerError
	}
	common.ApiSuccess(c, payload)
}

func parseEvidenceExportOptions(c *gin.Context, defaultIncludePeers bool) service.RequestGuardEvidenceExportOptions {
	startTs, endTs, _ := resolveRequestGuardTimeRange(c)
	var reasons []string
	if raw := strings.TrimSpace(c.Query("reason")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			v := strings.TrimSpace(part)
			if v != "" {
				reasons = append(reasons, v)
			}
		}
	}
	includePeers := defaultIncludePeers
	if raw := strings.ToLower(strings.TrimSpace(c.Query("include_peers"))); raw != "" {
		includePeers = raw == "1" || raw == "true" || raw == "yes"
	}
	limit, _ := strconv.Atoi(strings.TrimSpace(c.Query("limit")))
	if limit <= 0 {
		limit = service.DefaultEvidenceExportLimit
	}
	if limit > service.MaxEvidenceExportLimit {
		limit = service.MaxEvidenceExportLimit
	}
	return service.RequestGuardEvidenceExportOptions{
		StartTime:    startTs,
		EndTime:      endTs,
		Reasons:      reasons,
		IncludePeers: includePeers,
		Limit:        limit,
	}
}

// ExportRequestGuardEvidence GET /api/request_guard/evidence/export
// 管理员（含普通管理员与超级管理员）可导出；合并本机与对端节点的去重脱敏取证样本（可选 jsonl/json，默认 jsonl）。
func ExportRequestGuardEvidence(c *gin.Context) {
	if c.GetInt("role") < common.RoleAdminUser {
		common.ApiErrorMsg(c, "仅管理员可导出抽样取证样本")
		return
	}
	opts := parseEvidenceExportOptions(c, true)
	result, err := service.ExportRequestGuardEvidence(c.Request.Context(), opts)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	format := strings.ToLower(strings.TrimSpace(c.Query("format")))
	if format == "" {
		format = "jsonl"
	}
	if format == "json" {
		common.ApiSuccess(c, result)
		return
	}
	filename := fmt.Sprintf("request-guard-evidence-%s.jsonl", time.Now().UTC().Format("20060102-150405"))
	c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Header("X-Evidence-Export-Total", strconv.Itoa(result.Total))
	if len(result.NodesQueried) > 0 {
		c.Header("X-Evidence-Export-Nodes", strings.Join(result.NodesQueried, ","))
	}
	if len(result.Warnings) > 0 {
		c.Header("X-Evidence-Export-Warnings", strings.Join(result.Warnings, " | "))
	}
	c.Status(200)
	_ = service.EncodeEvidenceJSONL(c.Writer, result.Items)
}

// GetRequestGuardPeerEvidenceByRequest GET /api/internal/request_guard/evidence/by_request/:request_id
// 内部对等只读接口（HMAC-SHA256 鉴权，强制单跳不二次转发）。
func GetRequestGuardPeerEvidenceByRequest(c *gin.Context) {
	requestID := strings.TrimSpace(c.Param("request_id"))
	if requestID == "" || len(requestID) > 64 {
		common.ApiErrorMsg(c, "invalid request_id")
		return
	}
	contentHash := strings.TrimSpace(c.Query("content_hash"))
	sample, found, err := service.GetLocalRequestGuardEvidenceByRequest(c.Request.Context(), requestID, contentHash)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"available":    found,
		"current_node": common.NodeName,
		"sample":       sample,
	})
}

// ExportRequestGuardPeerEvidence GET /api/internal/request_guard/evidence/export
// 内部对等批量导出接口（HMAC-SHA256 鉴权，仅返回本机样本，绝不二次转发）。
func ExportRequestGuardPeerEvidence(c *gin.Context) {
	opts := parseEvidenceExportOptions(c, false)
	items, err := service.ListLocalRequestGuardEvidence(c.Request.Context(), opts.StartTime, opts.EndTime, opts.Reasons, opts.Limit)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"start_time":   opts.StartTime,
		"end_time":     opts.EndTime,
		"current_node": common.NodeName,
		"total":        len(items),
		"items":        items,
	})
}

func cloneRequestGuardConfig(cfg operation_setting.RequestGuardConfig) operation_setting.RequestGuardConfig {
	cfg.ExemptUserIDs = append([]int(nil), cfg.ExemptUserIDs...)
	cfg.ExemptTokenIDs = append([]int(nil), cfg.ExemptTokenIDs...)
	cfg.BlacklistUserIDs = append([]int(nil), cfg.BlacklistUserIDs...)
	cfg.BlacklistTokenIDs = append([]int(nil), cfg.BlacklistTokenIDs...)
	cfg.BlacklistContentHashes = append([]string(nil), cfg.BlacklistContentHashes...)
	cfg.SecondStageEnforceGroups = append([]string(nil), cfg.SecondStageEnforceGroups...)
	cfg.SecondStageViolationCooldownSteps = append([]operation_setting.RequestGuardCooldownStep(nil), cfg.SecondStageViolationCooldownSteps...)
	cfg.SecondStageFailClosedGroups = append([]string(nil), cfg.SecondStageFailClosedGroups...)
	cfg.SecondStageFailClosedTokenIDs = append([]int(nil), cfg.SecondStageFailClosedTokenIDs...)
	cfg.SecondStageFailClosedUserIDs = append([]int(nil), cfg.SecondStageFailClosedUserIDs...)
	cfg.SecondStageEvidencePeerNodes = append([]operation_setting.RequestGuardEvidencePeerNode(nil), cfg.SecondStageEvidencePeerNodes...)
	cfg.SecondStageCustomRules = append([]operation_setting.RequestGuardJevCustomRule(nil), cfg.SecondStageCustomRules...)
	return cfg
}

func parsePositiveID(s string) (int, error) {
	id, err := strconv.Atoi(s)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid id %q: must be positive integer", s)
	}
	return id, nil
}

func appendUniqueInt(list []int, v int) ([]int, bool) {
	for _, item := range list {
		if item == v {
			return list, true
		}
	}
	return append(list, v), false
}

func removeInt(list []int, v int) []int {
	if len(list) == 0 {
		return list
	}
	out := make([]int, 0, len(list))
	for _, item := range list {
		if item != v {
			out = append(out, item)
		}
	}
	return out
}

func appendUniqueLowerStr(list []string, v string) ([]string, bool) {
	target := strings.ToLower(strings.TrimSpace(v))
	for _, item := range list {
		if strings.ToLower(strings.TrimSpace(item)) == target {
			return list, true
		}
	}
	return append(list, target), false
}
