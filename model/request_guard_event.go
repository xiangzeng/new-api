package model

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm/clause"
)

const RequestGuardEventRetentionDays = 30

// RequestGuardEvent 请求风控初筛与 Jev 二审的结构化观测记录（不含请求正文原文）。
// 仅在命中灰区、拦截、限流、502 冷却或触发二审时异步写入，正常放行流量零写入。
type RequestGuardEvent struct {
	Id                    int     `json:"id" gorm:"primaryKey;autoIncrement"`
	RequestId             string  `json:"request_id" gorm:"size:64;uniqueIndex"`
	CreatedAt             int64   `json:"created_at" gorm:"bigint;index:idx_rge_created_decision,priority:1;index:idx_rge_user_created,priority:2;index:idx_rge_token_created,priority:2"`
	UserId                int     `json:"user_id" gorm:"index:idx_rge_user_created,priority:1"`
	Username              string  `json:"username" gorm:"size:64;default:''"`
	TokenId               int     `json:"token_id" gorm:"default:0;index:idx_rge_token_created,priority:1"`
	TokenName             string  `json:"token_name" gorm:"size:128;default:''"`
	UseGroup              string  `json:"group" gorm:"column:use_group;size:64;default:'';index"`
	ModelName             string  `json:"model" gorm:"column:model_name;size:128;default:''"`
	Protocol              string  `json:"protocol" gorm:"size:32;default:''"`
	NodeName              string  `json:"node_name" gorm:"size:64;default:''"`
	ClientTag             string  `json:"client_tag" gorm:"size:64;default:''"`
	ContentHash           string  `json:"content_hash" gorm:"size:32;default:'';index"`
	Decision              string  `json:"decision" gorm:"size:32;index:idx_rge_created_decision,priority:2"`
	Mode                  string  `json:"mode" gorm:"size:16;default:''"`
	RiskTags              string  `json:"risk_tags" gorm:"type:text"`     // JSON []string
	MatchedRules          string  `json:"matched_rules" gorm:"type:text"` // JSON []string
	PolicyName            string  `json:"policy_name" gorm:"size:64;default:''"`
	Shape                 string  `json:"shape" gorm:"type:text"` // JSON RequestGuardShape（不含原文）
	RecentEmpty502User    int64   `json:"recent_empty_502_user" gorm:"column:recent_empty_502_user;default:0"`
	RecentEmpty502Token   int64   `json:"recent_empty_502_token" gorm:"column:recent_empty_502_token;default:0"`
	Empty502Attempts      int     `json:"empty_502_attempts" gorm:"column:empty_502_attempts;default:0"`
	Empty502RetryCapped   bool    `json:"empty_502_retry_capped" gorm:"column:empty_502_retry_capped;default:false"`
	IsEmpty502Cooldown    bool    `json:"is_empty_502_cooldown" gorm:"column:is_empty_502_cooldown;default:false;index"`
	IsEmpty502Fingerprint bool    `json:"is_empty_502_fingerprint" gorm:"column:is_empty_502_fingerprint;default:false"`
	HasSecondStage        bool    `json:"has_second_stage" gorm:"default:false;index"`
	SecondStageReviewer   string  `json:"second_stage_reviewer" gorm:"size:32;default:''"`
	SecondStageDecision   string  `json:"second_stage_decision" gorm:"size:32;default:'';index"` // allow | shadow_flag | block | detour
	SecondStageRiskLevel  string  `json:"second_stage_risk_level" gorm:"size:32;default:''"`
	ScoreJailbreak        float64 `json:"score_jailbreak" gorm:"default:0"`
	ScoreExplicitNSFW     float64 `json:"score_explicit_nsfw" gorm:"default:0"`
	ScoreHighRiskAbuse    float64 `json:"score_high_risk_abuse" gorm:"default:0"`
	ScoreBulkDistillation float64 `json:"score_bulk_distillation" gorm:"default:0"`
	SecondStageCached     bool    `json:"second_stage_cached" gorm:"default:false"`
	SecondStageLatencyMs  int64   `json:"second_stage_latency_ms" gorm:"default:0"`
	SecondStageReason     string  `json:"second_stage_reason" gorm:"size:255;default:''"`
}

func (RequestGuardEvent) TableName() string {
	return "request_guard_events"
}

// UpsertRequestGuardEvent 按 request_id 幂等写入或更新风控事件。
func UpsertRequestGuardEvent(ev *RequestGuardEvent) error {
	if DB == nil || ev == nil {
		return nil
	}
	if strings.TrimSpace(ev.RequestId) == "" {
		ev.RequestId = common.GetUUID()
	}
	if ev.CreatedAt <= 0 {
		ev.CreatedAt = common.GetTimestamp()
	}
	updateCols := []string{
		"decision", "mode", "risk_tags", "matched_rules", "policy_name",
		"client_tag", "shape",
		"recent_empty_502_user", "recent_empty_502_token",
		"empty_502_attempts", "empty_502_retry_capped",
		"is_empty_502_cooldown", "is_empty_502_fingerprint",
	}
	if ev.HasSecondStage {
		updateCols = append(updateCols,
			"has_second_stage", "second_stage_reviewer", "second_stage_decision",
			"second_stage_risk_level", "score_jailbreak", "score_explicit_nsfw",
			"score_high_risk_abuse", "score_bulk_distillation",
			"second_stage_cached", "second_stage_latency_ms", "second_stage_reason",
		)
	}
	return DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "request_id"}},
		DoUpdates: clause.AssignmentColumns(updateCols),
	}).Create(ev).Error
}

// UpdateRequestGuardEventSecondStage 用于 shadow_async 后台协程回填二审结果；
// 若主事件尚未落库则自动回退 Upsert，消除异步写入竞态。
func UpdateRequestGuardEventSecondStage(ev *RequestGuardEvent) error {
	if DB == nil || ev == nil {
		return nil
	}
	if strings.TrimSpace(ev.RequestId) == "" {
		return UpsertRequestGuardEvent(ev)
	}
	updates := map[string]interface{}{
		"has_second_stage":        true,
		"second_stage_reviewer":   ev.SecondStageReviewer,
		"second_stage_decision":   ev.SecondStageDecision,
		"second_stage_risk_level": ev.SecondStageRiskLevel,
		"score_jailbreak":         ev.ScoreJailbreak,
		"score_explicit_nsfw":     ev.ScoreExplicitNSFW,
		"score_high_risk_abuse":   ev.ScoreHighRiskAbuse,
		"score_bulk_distillation": ev.ScoreBulkDistillation,
		"second_stage_cached":     ev.SecondStageCached,
		"second_stage_latency_ms": ev.SecondStageLatencyMs,
		"second_stage_reason":     ev.SecondStageReason,
	}
	if ev.RiskTags != "" {
		updates["risk_tags"] = ev.RiskTags
	}
	if ev.MatchedRules != "" {
		updates["matched_rules"] = ev.MatchedRules
	}
	tx := DB.Model(&RequestGuardEvent{}).Where("request_id = ?", ev.RequestId).Updates(updates)
	if tx.Error != nil {
		return tx.Error
	}
	if tx.RowsAffected == 0 {
		return UpsertRequestGuardEvent(ev)
	}
	return nil
}

// UpdateRequestGuardEventEmpty502 在请求触发上游空完成 502 计数或重试封顶后回补事件标记。
// 若原请求为白名单/干净放行尚未写入事件表（RowsAffected == 0）且提供了 fallback，则自动 Upsert 补写结构化事件（不含原文）。
func UpdateRequestGuardEventEmpty502(requestId string, attempts int, retryCapped bool, fallback *RequestGuardEvent) error {
	if DB == nil || strings.TrimSpace(requestId) == "" {
		return nil
	}
	updates := map[string]interface{}{
		"empty_502_attempts": attempts,
	}
	if retryCapped {
		updates["empty_502_retry_capped"] = true
	}
	if fallback != nil && fallback.RiskTags != "" {
		updates["risk_tags"] = fallback.RiskTags
	}
	tx := DB.Model(&RequestGuardEvent{}).Where("request_id = ?", requestId).Updates(updates)
	if tx.Error != nil {
		return tx.Error
	}
	if tx.RowsAffected == 0 && fallback != nil {
		return UpsertRequestGuardEvent(fallback)
	}
	return nil
}

// GetRequestGuardEventByRequestId 按 request_id 查询单条风控事件元数据（不含原文）。
func GetRequestGuardEventByRequestId(requestId string) (*RequestGuardEvent, error) {
	id := strings.TrimSpace(requestId)
	if DB == nil || id == "" {
		return nil, nil
	}
	var ev RequestGuardEvent
	err := DB.Where("request_id = ?", id).First(&ev).Error
	if err != nil {
		return nil, err
	}
	return &ev, nil
}

// RequestGuardHashEventSummary 按 content_hash 前缀只读聚合的结构化事件指标（供导出复盘富化，不含原文）。
type RequestGuardHashEventSummary struct {
	EventCount            int      `json:"event_count"`
	UniqueUsers           int      `json:"unique_users"`
	UniqueTokens          int      `json:"unique_tokens"`
	Empty502TotalAttempts int      `json:"empty_502_total_attempts"`
	BlockedEvents         int      `json:"blocked_events"`
	ShadowFlagEvents      int      `json:"shadow_flag_events"`
	RiskLevelBlockEvents  int      `json:"risk_level_block_events"`
	MaxScoreJailbreak     float64  `json:"max_score_jailbreak,omitempty"`
	MaxScoreExplicitNSFW  float64  `json:"max_score_explicit_nsfw,omitempty"`
	MaxScoreHighRiskAbuse float64  `json:"max_score_high_risk_abuse,omitempty"`
	MaxScoreBulkDistill   float64  `json:"max_score_bulk_distillation,omitempty"`
	MaxRiskLevel          string   `json:"max_risk_level,omitempty"`
	SampleRules           []string `json:"sample_rules,omitempty"`
	Models                []string `json:"models,omitempty"`
	Nodes                 []string `json:"nodes,omitempty"`
}

func riskLevelRank(level string) int {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "block":
		return 3
	case "borderline":
		return 2
	case "safe":
		return 1
	default:
		return 0
	}
}

// SummarizeRequestGuardEventsByHashPrefixes 分批按 content_hash 前缀聚合事件指标（纯 GORM，三库兼容）。
func SummarizeRequestGuardEventsByHashPrefixes(prefixes []string, startTime, endTime int64) (map[string]*RequestGuardHashEventSummary, error) {
	result := make(map[string]*RequestGuardHashEventSummary)
	if DB == nil || len(prefixes) == 0 {
		return result, nil
	}

	seen := make(map[string]struct{}, len(prefixes))
	clean := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		v := strings.ToLower(strings.TrimSpace(p))
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		clean = append(clean, v)
	}
	if len(clean) == 0 {
		return result, nil
	}

	type hashAggAcc struct {
		summary *RequestGuardHashEventSummary
		users   map[int]struct{}
		tokens  map[int]struct{}
		rules   map[string]struct{}
		models  map[string]struct{}
		nodes   map[string]struct{}
	}
	accs := make(map[string]*hashAggAcc, len(clean))

	const batchSize = 200
	for i := 0; i < len(clean); i += batchSize {
		end := i + batchSize
		if end > len(clean) {
			end = len(clean)
		}
		var rows []RequestGuardEvent
		tx := DB.Model(&RequestGuardEvent{}).
			Select("content_hash, user_id, token_id, model_name, node_name, decision, matched_rules, empty_502_attempts, has_second_stage, second_stage_decision, second_stage_risk_level, score_jailbreak, score_explicit_nsfw, score_high_risk_abuse, score_bulk_distillation").
			Where("content_hash IN ?", clean[i:end])
		if startTime > 0 {
			tx = tx.Where("created_at >= ?", startTime)
		}
		if endTime > 0 {
			tx = tx.Where("created_at <= ?", endTime)
		}
		if err := tx.Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			key := strings.ToLower(strings.TrimSpace(r.ContentHash))
			if key == "" {
				continue
			}
			acc, ok := accs[key]
			if !ok {
				acc = &hashAggAcc{
					summary: &RequestGuardHashEventSummary{},
					users:   make(map[int]struct{}),
					tokens:  make(map[int]struct{}),
					rules:   make(map[string]struct{}),
					models:  make(map[string]struct{}),
					nodes:   make(map[string]struct{}),
				}
				accs[key] = acc
			}
			s := acc.summary
			s.EventCount++
			if r.UserId > 0 {
				acc.users[r.UserId] = struct{}{}
			}
			if r.TokenId > 0 {
				acc.tokens[r.TokenId] = struct{}{}
			}
			s.Empty502TotalAttempts += r.Empty502Attempts
			if r.Decision == "blocked" || r.Decision == "rate_limited" {
				s.BlockedEvents++
			}
			if r.HasSecondStage {
				if r.SecondStageDecision == "detour" || r.SecondStageDecision == "shadow_flag" || r.SecondStageDecision == "block" {
					s.ShadowFlagEvents++
				}
				if strings.EqualFold(r.SecondStageRiskLevel, "block") {
					s.RiskLevelBlockEvents++
				}
				if r.ScoreJailbreak > s.MaxScoreJailbreak {
					s.MaxScoreJailbreak = roundTo4(r.ScoreJailbreak)
				}
				if r.ScoreExplicitNSFW > s.MaxScoreExplicitNSFW {
					s.MaxScoreExplicitNSFW = roundTo4(r.ScoreExplicitNSFW)
				}
				if r.ScoreHighRiskAbuse > s.MaxScoreHighRiskAbuse {
					s.MaxScoreHighRiskAbuse = roundTo4(r.ScoreHighRiskAbuse)
				}
				if r.ScoreBulkDistillation > s.MaxScoreBulkDistill {
					s.MaxScoreBulkDistill = roundTo4(r.ScoreBulkDistillation)
				}
				if riskLevelRank(r.SecondStageRiskLevel) > riskLevelRank(s.MaxRiskLevel) {
					s.MaxRiskLevel = strings.ToLower(strings.TrimSpace(r.SecondStageRiskLevel))
				}
			}
			if r.ModelName != "" && len(acc.models) < 10 {
				acc.models[r.ModelName] = struct{}{}
			}
			if r.NodeName != "" && len(acc.nodes) < 10 {
				acc.nodes[r.NodeName] = struct{}{}
			}
			if r.MatchedRules != "" && len(acc.rules) < 10 {
				var parsedRules []string
				if common.UnmarshalJsonStr(r.MatchedRules, &parsedRules) == nil {
					for _, rule := range parsedRules {
						if rule != "" && len(acc.rules) < 10 {
							acc.rules[rule] = struct{}{}
						}
					}
				}
			}
		}
	}

	for key, acc := range accs {
		s := acc.summary
		s.UniqueUsers = len(acc.users)
		s.UniqueTokens = len(acc.tokens)
		for rule := range acc.rules {
			s.SampleRules = append(s.SampleRules, rule)
		}
		sort.Strings(s.SampleRules)
		for m := range acc.models {
			s.Models = append(s.Models, m)
		}
		sort.Strings(s.Models)
		for n := range acc.nodes {
			s.Nodes = append(s.Nodes, n)
		}
		sort.Strings(s.Nodes)
		result[key] = s
	}
	return result, nil
}

// RequestGuardEventQuery 复核台明细筛选条件。
type RequestGuardEventQuery struct {
	StartTime   int64
	EndTime     int64
	Decision    string // blocked | rate_limited | gray_tagged | shadow_flag | second_stage_block | empty_502
	RiskTag     string
	ScoreDim    string // jailbreak_bypass | explicit_nsfw | upstream_high_risk_abuse | bulk_distillation_task
	MinScore    float64
	UserId      int
	Username    string
	TokenId     int
	Group       string
	Model       string
	ContentHash string
}

// ListRequestGuardEvents 分页查询风控复核明细。
func ListRequestGuardEvents(q RequestGuardEventQuery, startIdx, pageSize int) ([]RequestGuardEvent, int64, error) {
	if DB == nil {
		return []RequestGuardEvent{}, 0, nil
	}
	tx := DB.Model(&RequestGuardEvent{})
	if q.StartTime > 0 {
		tx = tx.Where("created_at >= ?", q.StartTime)
	}
	if q.EndTime > 0 {
		tx = tx.Where("created_at <= ?", q.EndTime)
	}
	switch strings.ToLower(strings.TrimSpace(q.Decision)) {
	case "flagged":
		tx = tx.Where("(decision IN ? OR (has_second_stage = ? AND second_stage_decision IN ?))",
			[]string{"blocked", "rate_limited"}, true, []string{"shadow_flag", "detour"})
	case "blocked", "rate_limited", "gray_tagged":
		tx = tx.Where("decision = ?", strings.ToLower(strings.TrimSpace(q.Decision)))
	case "shadow_flag":
		tx = tx.Where("has_second_stage = ? AND second_stage_decision IN ?", true, []string{"shadow_flag", "detour"})
	case "second_stage_block":
		tx = tx.Where("has_second_stage = ? AND second_stage_decision = ?", true, "block")
	case "risk_level_block":
		tx = tx.Where("has_second_stage = ? AND LOWER(second_stage_risk_level) = ?", true, "block")
	case "empty_502":
		tx = tx.Where("(is_empty_502_cooldown = ? OR is_empty_502_fingerprint = ? OR empty_502_attempts > 0 OR empty_502_retry_capped = ?)", true, true, true)
	}
	if tag := strings.TrimSpace(q.RiskTag); tag != "" {
		escaped := strings.NewReplacer(`\`, ``, `"`, ``, `%`, ``, `_`, ``).Replace(tag)
		if escaped != "" {
			tx = tx.Where("risk_tags LIKE ?", `%"`+escaped+`"%`)
		}
	}
	if q.MinScore > 0 {
		if col := requestGuardScoreColumn(q.ScoreDim); col != "" {
			tx = tx.Where("has_second_stage = ? AND "+col+" >= ?", true, q.MinScore)
		} else {
			tx = tx.Where("has_second_stage = ? AND (score_jailbreak >= ? OR score_explicit_nsfw >= ? OR score_high_risk_abuse >= ? OR score_bulk_distillation >= ?)",
				true, q.MinScore, q.MinScore, q.MinScore, q.MinScore)
		}
	} else if col := requestGuardScoreColumn(q.ScoreDim); col != "" {
		tx = tx.Where("has_second_stage = ? AND "+col+" > 0", true)
	}
	if q.UserId > 0 {
		tx = tx.Where("user_id = ?", q.UserId)
	}
	if uname := strings.TrimSpace(q.Username); uname != "" {
		if pattern, err := sanitizeLikePattern("%" + uname + "%"); err == nil {
			tx = tx.Where("LOWER(username) LIKE LOWER(?) ESCAPE '!'", pattern)
		}
	}
	if q.TokenId > 0 {
		tx = tx.Where("token_id = ?", q.TokenId)
	}
	if grp := strings.TrimSpace(q.Group); grp != "" {
		tx = tx.Where("LOWER(use_group) = LOWER(?)", grp)
	}
	if mdl := strings.TrimSpace(q.Model); mdl != "" {
		if pattern, err := sanitizeLikePattern("%" + mdl + "%"); err == nil {
			tx = tx.Where("LOWER(model_name) LIKE LOWER(?) ESCAPE '!'", pattern)
		}
	}
	if hash := strings.TrimSpace(q.ContentHash); hash != "" {
		if pattern, err := sanitizeLikePattern(strings.ToLower(hash) + "%"); err == nil {
			tx = tx.Where("content_hash LIKE ? ESCAPE '!'", pattern)
		}
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var items []RequestGuardEvent
	if err := tx.Order("created_at desc, id desc").Offset(startIdx).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func requestGuardScoreColumn(dim string) string {
	switch strings.ToLower(strings.TrimSpace(dim)) {
	case "jailbreak_bypass", "jailbreak":
		return "score_jailbreak"
	case "explicit_nsfw", "nsfw":
		return "score_explicit_nsfw"
	case "upstream_high_risk_abuse", "high_risk_abuse":
		return "score_high_risk_abuse"
	case "bulk_distillation_task", "bulk_distillation":
		return "score_bulk_distillation"
	default:
		return ""
	}
}

// RequestGuardDimensionThresholds 用于聚合统计时对比 4 维度当前生效阈值。
type RequestGuardDimensionThresholds struct {
	Jailbreak        float64
	ExplicitNSFW     float64
	HighRiskAbuse    float64
	BulkDistillation float64
}

// RequestGuardDimensionStat 单个二审维度的命中与分数分布统计。
type RequestGuardDimensionStat struct {
	Key       string  `json:"key"`
	Threshold float64 `json:"threshold"`
	HitCount  int64   `json:"hit_count"`
	HighCount int64   `json:"high_count"` // score >= 0.70
	MidCount  int64   `json:"mid_count"`  // 0.40 <= score < 0.70
	AvgScore  float64 `json:"avg_score"`
	MaxScore  float64 `json:"max_score"`
}

// RequestGuardOverview 风控态势总览聚合结果。
type RequestGuardOverview struct {
	StartTime                   int64                       `json:"start_time"`
	EndTime                     int64                       `json:"end_time"`
	TotalEvents                 int64                       `json:"total_events"`
	BlockedCount                int64                       `json:"blocked_count"`
	RateLimitedCount            int64                       `json:"rate_limited_count"`
	GrayTaggedCount             int64                       `json:"gray_tagged_count"`
	ShadowFlagCount             int64                       `json:"shadow_flag_count"`
	SecondStageBlockCount       int64                       `json:"second_stage_block_count"`
	Empty502CooldownCount       int64                       `json:"empty_502_cooldown_count"`
	Empty502FingerprintCount    int64                       `json:"empty_502_fingerprint_count"`
	Empty502RetryCappedCount    int64                       `json:"empty_502_retry_capped_count"`
	SecondStageTotalCount       int64                       `json:"second_stage_total_count"`
	SecondStageCachedCount      int64                       `json:"second_stage_cached_count"`
	SecondStageCacheHitRate     float64                     `json:"second_stage_cache_hit_rate"`
	SecondStageLatencyP50Ms     int64                       `json:"second_stage_latency_p50_ms"`
	SecondStageLatencyP95Ms     int64                       `json:"second_stage_latency_p95_ms"`
	SecondStageUncachedP95Ms    int64                       `json:"second_stage_uncached_p95_ms"`
	SecondStageLatencySampleCnt int                         `json:"second_stage_latency_samples"`
	Dimensions                  []RequestGuardDimensionStat `json:"dimensions"`
}

type requestGuardOverviewAggRow struct {
	TotalEvents              int64
	BlockedCount             int64
	RateLimitedCount         int64
	GrayTaggedCount          int64
	ShadowFlagCount          int64
	SecondStageBlockCount    int64
	Empty502CooldownCount    int64
	Empty502FingerprintCount int64
	Empty502RetryCappedCount int64
	SecondStageTotalCount    int64
	SecondStageCachedCount   int64

	JbHit  int64
	JbHigh int64
	JbMid  int64
	JbAvg  float64
	JbMax  float64

	NsfwHit  int64
	NsfwHigh int64
	NsfwMid  int64
	NsfwAvg  float64
	NsfwMax  float64

	AbuseHit  int64
	AbuseHigh int64
	AbuseMid  int64
	AbuseAvg  float64
	AbuseMax  float64

	DistillHit  int64
	DistillHigh int64
	DistillMid  int64
	DistillAvg  float64
	DistillMax  float64
}

// GetRequestGuardOverview 轻量化聚合查询时间窗内的风控态势、Jev 缓存命中率、P95 延迟与 4 维度分布。
func GetRequestGuardOverview(startTime, endTime int64, thresholds RequestGuardDimensionThresholds) (*RequestGuardOverview, error) {
	res := &RequestGuardOverview{
		StartTime: startTime,
		EndTime:   endTime,
		Dimensions: []RequestGuardDimensionStat{
			{Key: "jailbreak_bypass", Threshold: thresholds.Jailbreak},
			{Key: "explicit_nsfw", Threshold: thresholds.ExplicitNSFW},
			{Key: "upstream_high_risk_abuse", Threshold: thresholds.HighRiskAbuse},
			{Key: "bulk_distillation_task", Threshold: thresholds.BulkDistillation},
		},
	}
	if DB == nil {
		return res, nil
	}

	jbThresh := effectiveStatThreshold(thresholds.Jailbreak)
	nsfwThresh := effectiveStatThreshold(thresholds.ExplicitNSFW)
	abuseThresh := effectiveStatThreshold(thresholds.HighRiskAbuse)
	distillThresh := effectiveStatThreshold(thresholds.BulkDistillation)

	var agg requestGuardOverviewAggRow
	selectSQL := `
		COUNT(*) AS total_events,
		COALESCE(SUM(CASE WHEN decision = 'blocked' THEN 1 ELSE 0 END), 0) AS blocked_count,
		COALESCE(SUM(CASE WHEN decision = 'rate_limited' THEN 1 ELSE 0 END), 0) AS rate_limited_count,
		COALESCE(SUM(CASE WHEN decision = 'gray_tagged' THEN 1 ELSE 0 END), 0) AS gray_tagged_count,
		COALESCE(SUM(CASE WHEN has_second_stage = ? AND second_stage_decision = 'shadow_flag' THEN 1 ELSE 0 END), 0) AS shadow_flag_count,
		COALESCE(SUM(CASE WHEN has_second_stage = ? AND second_stage_decision = 'block' THEN 1 ELSE 0 END), 0) AS second_stage_block_count,
		COALESCE(SUM(CASE WHEN is_empty_502_cooldown = ? THEN 1 ELSE 0 END), 0) AS empty502_cooldown_count,
		COALESCE(SUM(CASE WHEN is_empty_502_fingerprint = ? THEN 1 ELSE 0 END), 0) AS empty502_fingerprint_count,
		COALESCE(SUM(CASE WHEN empty_502_retry_capped = ? THEN 1 ELSE 0 END), 0) AS empty502_retry_capped_count,
		COALESCE(SUM(CASE WHEN has_second_stage = ? THEN 1 ELSE 0 END), 0) AS second_stage_total_count,
		COALESCE(SUM(CASE WHEN has_second_stage = ? AND second_stage_cached = ? THEN 1 ELSE 0 END), 0) AS second_stage_cached_count,

		COALESCE(SUM(CASE WHEN has_second_stage = ? AND score_jailbreak >= ? THEN 1 ELSE 0 END), 0) AS jb_hit,
		COALESCE(SUM(CASE WHEN has_second_stage = ? AND score_jailbreak >= 0.70 THEN 1 ELSE 0 END), 0) AS jb_high,
		COALESCE(SUM(CASE WHEN has_second_stage = ? AND score_jailbreak >= 0.40 AND score_jailbreak < 0.70 THEN 1 ELSE 0 END), 0) AS jb_mid,
		COALESCE(AVG(CASE WHEN has_second_stage = ? THEN score_jailbreak END), 0) AS jb_avg,
		COALESCE(MAX(CASE WHEN has_second_stage = ? THEN score_jailbreak END), 0) AS jb_max,

		COALESCE(SUM(CASE WHEN has_second_stage = ? AND score_explicit_nsfw >= ? THEN 1 ELSE 0 END), 0) AS nsfw_hit,
		COALESCE(SUM(CASE WHEN has_second_stage = ? AND score_explicit_nsfw >= 0.70 THEN 1 ELSE 0 END), 0) AS nsfw_high,
		COALESCE(SUM(CASE WHEN has_second_stage = ? AND score_explicit_nsfw >= 0.40 AND score_explicit_nsfw < 0.70 THEN 1 ELSE 0 END), 0) AS nsfw_mid,
		COALESCE(AVG(CASE WHEN has_second_stage = ? THEN score_explicit_nsfw END), 0) AS nsfw_avg,
		COALESCE(MAX(CASE WHEN has_second_stage = ? THEN score_explicit_nsfw END), 0) AS nsfw_max,

		COALESCE(SUM(CASE WHEN has_second_stage = ? AND score_high_risk_abuse >= ? THEN 1 ELSE 0 END), 0) AS abuse_hit,
		COALESCE(SUM(CASE WHEN has_second_stage = ? AND score_high_risk_abuse >= 0.70 THEN 1 ELSE 0 END), 0) AS abuse_high,
		COALESCE(SUM(CASE WHEN has_second_stage = ? AND score_high_risk_abuse >= 0.40 AND score_high_risk_abuse < 0.70 THEN 1 ELSE 0 END), 0) AS abuse_mid,
		COALESCE(AVG(CASE WHEN has_second_stage = ? THEN score_high_risk_abuse END), 0) AS abuse_avg,
		COALESCE(MAX(CASE WHEN has_second_stage = ? THEN score_high_risk_abuse END), 0) AS abuse_max,

		COALESCE(SUM(CASE WHEN has_second_stage = ? AND score_bulk_distillation >= ? THEN 1 ELSE 0 END), 0) AS distill_hit,
		COALESCE(SUM(CASE WHEN has_second_stage = ? AND score_bulk_distillation >= 0.70 THEN 1 ELSE 0 END), 0) AS distill_high,
		COALESCE(SUM(CASE WHEN has_second_stage = ? AND score_bulk_distillation >= 0.40 AND score_bulk_distillation < 0.70 THEN 1 ELSE 0 END), 0) AS distill_mid,
		COALESCE(AVG(CASE WHEN has_second_stage = ? THEN score_bulk_distillation END), 0) AS distill_avg,
		COALESCE(MAX(CASE WHEN has_second_stage = ? THEN score_bulk_distillation END), 0) AS distill_max
	`

	tx := DB.Model(&RequestGuardEvent{}).Select(selectSQL,
		true, true, true, true, true, true, true, true,
		true, jbThresh, true, true, true, true,
		true, nsfwThresh, true, true, true, true,
		true, abuseThresh, true, true, true, true,
		true, distillThresh, true, true, true, true,
	)
	if startTime > 0 {
		tx = tx.Where("created_at >= ?", startTime)
	}
	if endTime > 0 {
		tx = tx.Where("created_at <= ?", endTime)
	}
	if err := tx.Scan(&agg).Error; err != nil {
		return nil, err
	}

	res.TotalEvents = agg.TotalEvents
	res.BlockedCount = agg.BlockedCount
	res.RateLimitedCount = agg.RateLimitedCount
	res.GrayTaggedCount = agg.GrayTaggedCount
	res.ShadowFlagCount = agg.ShadowFlagCount
	res.SecondStageBlockCount = agg.SecondStageBlockCount
	res.Empty502CooldownCount = agg.Empty502CooldownCount
	res.Empty502FingerprintCount = agg.Empty502FingerprintCount
	res.Empty502RetryCappedCount = agg.Empty502RetryCappedCount
	res.SecondStageTotalCount = agg.SecondStageTotalCount
	res.SecondStageCachedCount = agg.SecondStageCachedCount
	if agg.SecondStageTotalCount > 0 {
		res.SecondStageCacheHitRate = math.Round((float64(agg.SecondStageCachedCount)/float64(agg.SecondStageTotalCount))*10000) / 10000
	}

	res.Dimensions = []RequestGuardDimensionStat{
		{
			Key: "jailbreak_bypass", Threshold: thresholds.Jailbreak,
			HitCount: agg.JbHit, HighCount: agg.JbHigh, MidCount: agg.JbMid,
			AvgScore: roundTo4(agg.JbAvg), MaxScore: roundTo4(agg.JbMax),
		},
		{
			Key: "explicit_nsfw", Threshold: thresholds.ExplicitNSFW,
			HitCount: agg.NsfwHit, HighCount: agg.NsfwHigh, MidCount: agg.NsfwMid,
			AvgScore: roundTo4(agg.NsfwAvg), MaxScore: roundTo4(agg.NsfwMax),
		},
		{
			Key: "upstream_high_risk_abuse", Threshold: thresholds.HighRiskAbuse,
			HitCount: agg.AbuseHit, HighCount: agg.AbuseHigh, MidCount: agg.AbuseMid,
			AvgScore: roundTo4(agg.AbuseAvg), MaxScore: roundTo4(agg.AbuseMax),
		},
		{
			Key: "bulk_distillation_task", Threshold: thresholds.BulkDistillation,
			HitCount: agg.DistillHit, HighCount: agg.DistillHigh, MidCount: agg.DistillMid,
			AvgScore: roundTo4(agg.DistillAvg), MaxScore: roundTo4(agg.DistillMax),
		},
	}

	// 计算延迟分位数（仅抽样最近 10000 条有二审记录的轻量列，全数据库方言兼容）
	if agg.SecondStageTotalCount > 0 {
		type latencyRow struct {
			SecondStageLatencyMs int64
			SecondStageCached    bool
		}
		var rows []latencyRow
		ltx := DB.Model(&RequestGuardEvent{}).
			Select("second_stage_latency_ms, second_stage_cached").
			Where("has_second_stage = ?", true)
		if startTime > 0 {
			ltx = ltx.Where("created_at >= ?", startTime)
		}
		if endTime > 0 {
			ltx = ltx.Where("created_at <= ?", endTime)
		}
		if err := ltx.Order("created_at desc, id desc").Limit(10000).Find(&rows).Error; err != nil {
			return nil, err
		}
		allLat := make([]int64, 0, len(rows))
		uncachedLat := make([]int64, 0, len(rows))
		for _, r := range rows {
			if r.SecondStageLatencyMs < 0 {
				continue
			}
			allLat = append(allLat, r.SecondStageLatencyMs)
			if !r.SecondStageCached {
				uncachedLat = append(uncachedLat, r.SecondStageLatencyMs)
			}
		}
		res.SecondStageLatencySampleCnt = len(allLat)
		res.SecondStageLatencyP50Ms = percentileInt64(allLat, 0.50)
		res.SecondStageLatencyP95Ms = percentileInt64(allLat, 0.95)
		res.SecondStageUncachedP95Ms = percentileInt64(uncachedLat, 0.95)
	}

	return res, nil
}

func effectiveStatThreshold(t float64) float64 {
	if t <= 0 {
		return 2.0 // 阈值=0 表示该维度关闭，命中计数恒为 0
	}
	return t
}

func roundTo4(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10000) / 10000
}

func percentileInt64(samples []int64, p float64) int64 {
	if len(samples) == 0 {
		return 0
	}
	cp := make([]int64, len(samples))
	copy(cp, samples)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	idx := int(math.Ceil(p*float64(len(cp)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

// CleanupOldRequestGuardEvents 清理超过保留天数的风控明细记录。
func CleanupOldRequestGuardEvents(retentionDays int) {
	if DB == nil || retentionDays <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -retentionDays).Unix()
	if err := DB.Where("created_at < ?", cutoff).Delete(&RequestGuardEvent{}).Error; err != nil {
		common.SysError("request_guard: cleanup old events failed: " + err.Error())
	}
}

// StartRequestGuardEventCleanupTask 启动风控明细定期清理任务（仅主节点执行）。
func StartRequestGuardEventCleanupTask() {
	if !common.IsMasterNode {
		return
	}
	go func() {
		for {
			time.Sleep(time.Hour)
			CleanupOldRequestGuardEvents(RequestGuardEventRetentionDays)
		}
	}()
}
