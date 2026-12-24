package service

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

const (
	requestGuardEvidenceBodyPrefix   = "req_guard:ev:body:"
	requestGuardEvidenceReqPrefix    = "req_guard:ev:req:"
	requestGuardEvidenceIndexKey     = "req_guard:ev:idx"
	requestGuardEvidenceLegacyPrefix = "req_guard:evidence:"

	requestGuardEvidenceMaxEntries      = 5000
	requestGuardEvidenceMaxSampleIDs    = 10
	requestGuardEvidenceMaxActorIDs     = 10
	requestGuardEvidenceMaxArchiveBytes = 128 << 20 // 128MB/天 硬上限
	requestGuardEvidenceDefaultDir      = "./request-guard-evidence"
	requestGuardEvidenceArchiveDateFmt  = "2006-01-02"

	RequestGuardPeerHeaderTs   = "X-Request-Guard-Peer-Ts"
	RequestGuardPeerHeaderNode = "X-Request-Guard-Peer-Node"
	RequestGuardPeerHeaderSig  = "X-Request-Guard-Peer-Sig"
	RequestGuardPeerHeaderHop  = "X-Request-Guard-Peer-Hop"

	requestGuardPeerMaxSkewSeconds = 120
	requestGuardPeerSingleTimeout  = 2500 * time.Millisecond
	requestGuardPeerExportTimeout  = 8 * time.Second

	EvidenceReasonBlacklistBlocked          = "blacklist_blocked"
	EvidenceReasonBlacklistShadow           = "blacklist_shadow"
	EvidenceReasonEmpty502Fingerprint       = "empty_502_fingerprint"
	EvidenceReasonEmpty502FingerprintShadow = "empty_502_fingerprint_shadow"
	EvidenceReasonEmpty502Cooldown          = "empty_502_cooldown"
	EvidenceReasonEmpty502CooldownShadow    = "empty_502_cooldown_shadow"
	EvidenceReasonSourcePolicyReject        = "source_policy_rejected"
	EvidenceReasonSourcePolicyShadow        = "source_policy_shadow"
	EvidenceReasonSecondStageFailClos       = "second_stage_fail_closed"
	EvidenceReasonSecondStageBlock          = "second_stage_block"
	EvidenceReasonSecondStageCooldown       = "second_stage_violation_cooldown"
	EvidenceReasonShadowFlag                = "shadow_flag"
	EvidenceReasonRiskLevelBlock            = "risk_level_block"
	EvidenceReasonEmptyCompletion502        = "empty_completion_502"

	DefaultEvidenceExportLimit = 500
	MaxEvidenceExportLimit     = 2000
)

// RequestGuardEvidenceCaptureInput 单次取证采集输入。
// 注意：ContentHash 始终应基于原始未脱敏文本计算；写入 Redis / 归档前才会做脱敏。
type RequestGuardEvidenceCaptureInput struct {
	RequestID     string
	ContentHash   string
	SystemText    string
	UserText      string
	PreClipped    bool
	Decision      string
	CaptureReason string
	Model         string
	UserID        int
	TokenID       int
	Group         string
	NodeName      string
}

// RequestGuardEvidenceSample 按 content_hash 去重的短期抽样取证样本。
// 仅存本机 Redis 与按天轮转本地 JSONL 归档，到期自动清理，绝不写入 PostgreSQL 主库。
type RequestGuardEvidenceSample struct {
	RequestID         string   `json:"request_id"`
	ContentHash       string   `json:"content_hash,omitempty"`
	ContentHashPrefix string   `json:"content_hash_prefix,omitempty"`
	SystemExcerpt     string   `json:"system_excerpt,omitempty"`
	UserExcerpt       string   `json:"user_excerpt,omitempty"`
	CapturedAt        int64    `json:"captured_at"`
	FirstSeenAt       int64    `json:"first_seen_at,omitempty"`
	LastSeenAt        int64    `json:"last_seen_at,omitempty"`
	ExpiresAt         int64    `json:"expires_at"`
	HitCount          int64    `json:"hit_count,omitempty"`
	NodeName          string   `json:"node_name,omitempty"`
	Nodes             []string `json:"nodes,omitempty"`
	Decision          string   `json:"decision,omitempty"`
	CaptureReason     string   `json:"capture_reason,omitempty"`
	CaptureReasons    []string `json:"capture_reasons,omitempty"`
	Model             string   `json:"model,omitempty"`
	SampleRequestIDs  []string `json:"sample_request_ids,omitempty"`
	UserIDs           []int    `json:"user_ids,omitempty"`
	TokenIDs          []int    `json:"token_ids,omitempty"`
	Redacted          bool     `json:"redacted,omitempty"`
}

type requestGuardEvidencePointer struct {
	ContentHash   string `json:"content_hash"`
	CapturedAt    int64  `json:"captured_at"`
	Decision      string `json:"decision,omitempty"`
	CaptureReason string `json:"capture_reason,omitempty"`
}

// RequestGuardEvidenceLookupResult 单条取证查询结果（含跨节点来源元数据）。
type RequestGuardEvidenceLookupResult struct {
	Sample       *RequestGuardEvidenceSample
	Found        bool
	ResolvedNode string
	FromPeer     bool
	PeerError    string
}

// RequestGuardEvidenceExportItem 批量复盘导出条目（含只读聚合的 PG 事件指标）。
type RequestGuardEvidenceExportItem struct {
	RequestGuardEvidenceSample
	EventStats *model.RequestGuardHashEventSummary `json:"event_stats,omitempty"`
}

// RequestGuardEvidenceExportOptions 批量导出参数。
type RequestGuardEvidenceExportOptions struct {
	StartTime    int64
	EndTime      int64
	Reasons      []string
	IncludePeers bool
	Limit        int
}

// RequestGuardEvidenceExportResult 批量导出结果。
type RequestGuardEvidenceExportResult struct {
	StartTime    int64                            `json:"start_time"`
	EndTime      int64                            `json:"end_time"`
	CurrentNode  string                           `json:"current_node"`
	NodesQueried []string                         `json:"nodes_queried"`
	Warnings     []string                         `json:"warnings,omitempty"`
	Total        int                              `json:"total"`
	Items        []RequestGuardEvidenceExportItem `json:"items"`
}

var (
	requestGuardEvidenceErrNextLog atomic.Int64
	evidenceWriteWG                sync.WaitGroup
	evidenceWriteMu                sync.Mutex // 保护同进程内 Redis read-merge-write 的 hit_count 与索引一致
	evidenceArchiveMu              sync.Mutex
	evidenceArchiveDay             string
	evidenceArchiveSeen            map[string]map[string]struct{}
	evidenceArchiveDirOverride     string
	evidencePeerHTTPClient         = &http.Client{Timeout: requestGuardPeerExportTimeout}
	evidenceArchiveFileRe          = regexp.MustCompile(`^evidence-(\d{4}-\d{2}-\d{2})\.jsonl$`)

	// 线性安全 Go RE2 脱敏规则（无回溯风险，幂等）
	evidenceRedactRules = []struct {
		re   *regexp.Regexp
		repl string
	}{
		{
			re:   regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
			repl: `[REDACTED_PRIVATE_KEY]`,
		},
		{
			re:   regexp.MustCompile(`(?i)\b(Bearer\s+)([A-Za-z0-9._~+/=-]{16,})`),
			repl: `${1}[REDACTED_TOKEN]`,
		},
		{
			re:   regexp.MustCompile(`\bsk-(?:proj-|ant-(?:api\d+-)?|svcacct-|live-|test-)?[A-Za-z0-9_-]{16,}\b`),
			repl: `[REDACTED_API_KEY]`,
		},
		{
			re:   regexp.MustCompile(`\btsai_[A-Za-z0-9_-]{12,}\b`),
			repl: `[REDACTED_API_KEY]`,
		},
		{
			re:   regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
			repl: `[REDACTED_AWS_KEY]`,
		},
		{
			re:   regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
			repl: `[REDACTED_GOOGLE_KEY]`,
		},
		{
			re:   regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`),
			repl: `[REDACTED_GH_TOKEN]`,
		},
		{
			re:   regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{16,}\b`),
			repl: `[REDACTED_SLACK_TOKEN]`,
		},
		{
			re:   regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\b`),
			repl: `[REDACTED_JWT]`,
		},
		{
			re:   regexp.MustCompile(`(?i)((?:api[_-]?key|x-api-key|access[_-]?token|secret[_-]?key|auth[_-]?token)["']?\s*[:=]\s*["']?)([A-Za-z0-9._~+/=-]{20,})`),
			repl: `${1}[REDACTED_SECRET]`,
		},
	}
)

func logRequestGuardEvidenceErr(op string, err error) {
	now := time.Now().Unix()
	if next := requestGuardEvidenceErrNextLog.Load(); now >= next && requestGuardEvidenceErrNextLog.CompareAndSwap(next, now+60) {
		common.SysLog(fmt.Sprintf("request_guard: evidence %s failed: %v", op, err))
	}
}

// FlushRequestGuardEvidenceForTest 等待在途的异步取证写入完成（供单元测试消除竞态）。
func FlushRequestGuardEvidenceForTest() {
	evidenceWriteWG.Wait()
}

// RedactEvidenceText 对取证文本执行基础脱敏（常见 API Key、Bearer Token、JWT、私钥与显式凭据键值）。
func RedactEvidenceText(s string) string {
	if s == "" {
		return ""
	}
	out := s
	for _, rule := range evidenceRedactRules {
		out = rule.re.ReplaceAllString(out, rule.repl)
	}
	return out
}

func requestGuardEvidenceRedisKey(requestID string) string {
	id := strings.TrimSpace(requestID)
	if id == "" {
		return ""
	}
	return requestGuardEvidenceLegacyPrefix + id
}

func requestGuardEvidenceBodyKey(hash32 string) string {
	if hash32 == "" {
		return ""
	}
	return requestGuardEvidenceBodyPrefix + hash32
}

func requestGuardEvidenceReqKey(requestID string) string {
	id := strings.TrimSpace(requestID)
	if id == "" {
		return ""
	}
	return requestGuardEvidenceReqPrefix + id
}

func shortEvidenceHash(fullHash string) string {
	h := strings.ToLower(strings.TrimSpace(fullHash))
	if len(h) > 32 {
		return h[:32]
	}
	return h
}

func prefixEvidenceHash(fullHash string) string {
	h := strings.ToLower(strings.TrimSpace(fullHash))
	if len(h) > 16 {
		return h[:16]
	}
	return h
}

func resolveEvidenceTTLSeconds(cfg operation_setting.RequestGuardConfig) int {
	ttlSec := cfg.SecondStageEvidenceTTLSeconds
	if ttlSec <= 0 {
		ttlSec = operation_setting.DefaultSecondStageEvidenceTTLSeconds
	}
	if ttlSec < 300 {
		ttlSec = 300
	}
	if ttlSec > operation_setting.MaxSecondStageEvidenceTTLSeconds {
		ttlSec = operation_setting.MaxSecondStageEvidenceTTLSeconds
	}
	return ttlSec
}

func resolveEvidenceRetentionDays(cfg operation_setting.RequestGuardConfig) int {
	ttlSec := resolveEvidenceTTLSeconds(cfg)
	days := int(math.Ceil(float64(ttlSec) / 86400.0))
	if days < 1 {
		days = 1
	}
	if days > 7 {
		days = 7
	}
	return days
}

func resolveEvidenceArchiveDir() string {
	if evidenceArchiveDirOverride != "" {
		return evidenceArchiveDirOverride
	}
	envDir := strings.TrimSpace(os.Getenv("REQUEST_GUARD_EVIDENCE_DIR"))
	switch strings.ToLower(envDir) {
	case "off", "disabled", "none":
		return ""
	}
	if envDir != "" {
		return envDir
	}
	return requestGuardEvidenceDefaultDir
}

func shouldCaptureSecondStageEvidence(verdict *RequestGuardReviewVerdict, enforcedBlock bool) (bool, string) {
	if enforcedBlock {
		return true, EvidenceReasonSecondStageBlock
	}
	if verdict == nil {
		return false, ""
	}
	if verdict.Decision == "block" || verdict.Decision == "shadow_flag" {
		return true, EvidenceReasonShadowFlag
	}
	if strings.EqualFold(strings.TrimSpace(verdict.RiskLevel), "block") {
		return true, EvidenceReasonRiskLevelBlock
	}
	return false, ""
}

// SaveRequestGuardEvidenceSample 兼容旧调用签名的包装函数。
func SaveRequestGuardEvidenceSample(requestID, sysText, userText, decision string, cfg operation_setting.RequestGuardConfig) {
	SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
		RequestID:     requestID,
		SystemText:    sysText,
		UserText:      userText,
		Decision:      decision,
		CaptureReason: decision,
	}, cfg)
}

// SaveRequestGuardEvidence 在抽样开关开启时异步保存去重、脱敏后的请求裁剪片段（Redis 热存 + 本地按天 JSONL 归档）。
func SaveRequestGuardEvidence(input RequestGuardEvidenceCaptureInput, cfg operation_setting.RequestGuardConfig) {
	if !cfg.SecondStageEvidenceSamplingEnabled {
		return
	}
	archiveDir := resolveEvidenceArchiveDir()
	hasRedis := common.RedisEnabled && common.RDB != nil
	if !hasRedis && archiveDir == "" {
		return
	}

	reqID := strings.TrimSpace(input.RequestID)
	fullHash := strings.ToLower(strings.TrimSpace(input.ContentHash))
	if fullHash == "" {
		if input.SystemText == "" && input.UserText == "" {
			return
		}
		fullHash = computeGuardContentHash(input.Model, false, input.SystemText, input.UserText)
	}
	hash32 := shortEvidenceHash(fullHash)
	if hash32 == "" {
		return
	}

	evidenceMaxBytes := operation_setting.ResolveRequestGuardEvidenceMaxBytes(cfg)
	var sysExcerpt, userExcerpt string
	if input.PreClipped && (cfg.MaxExcerptBytes <= 0 || evidenceMaxBytes >= cfg.MaxExcerptBytes) {
		sysExcerpt = input.SystemText
		userExcerpt = input.UserText
	} else {
		sysExcerpt, userExcerpt = buildReviewExcerpts(input.SystemText, input.UserText, evidenceMaxBytes)
	}
	if sysExcerpt == "" && userExcerpt == "" {
		return
	}

	// 留存前执行基础脱敏（content_hash 已在上方基于原始文本确定）
	sysExcerpt = RedactEvidenceText(sysExcerpt)
	userExcerpt = RedactEvidenceText(userExcerpt)

	ttlSec := resolveEvidenceTTLSeconds(cfg)
	now := time.Now().Unix()
	nodeName := strings.TrimSpace(input.NodeName)
	if nodeName == "" {
		nodeName = common.NodeName
	}
	reason := strings.TrimSpace(input.CaptureReason)
	if reason == "" {
		reason = strings.TrimSpace(input.Decision)
	}

	fresh := RequestGuardEvidenceSample{
		RequestID:         reqID,
		ContentHash:       fullHash,
		ContentHashPrefix: prefixEvidenceHash(fullHash),
		SystemExcerpt:     sysExcerpt,
		UserExcerpt:       userExcerpt,
		CapturedAt:        now,
		FirstSeenAt:       now,
		LastSeenAt:        now,
		ExpiresAt:         now + int64(ttlSec),
		HitCount:          1,
		NodeName:          nodeName,
		Nodes:             appendUniqueStrCapped(nil, nodeName, 10),
		Decision:          strings.TrimSpace(input.Decision),
		CaptureReason:     reason,
		CaptureReasons:    appendUniqueStrCapped(nil, reason, 16),
		Model:             truncateRunes(strings.TrimSpace(input.Model), 128),
		SampleRequestIDs:  appendUniqueStrCapped(nil, reqID, requestGuardEvidenceMaxSampleIDs),
		UserIDs:           appendUniqueIntCapped(nil, input.UserID, requestGuardEvidenceMaxActorIDs),
		TokenIDs:          appendUniqueIntCapped(nil, input.TokenID, requestGuardEvidenceMaxActorIDs),
		Redacted:          true,
	}

	evidenceWriteWG.Add(1)
	gopool.Go(func() {
		defer evidenceWriteWG.Done()
		stored := fresh
		if hasRedis {
			stored = saveEvidenceToRedis(hash32, fresh, ttlSec)
		}
		if archiveDir != "" {
			appendEvidenceToDailyArchive(archiveDir, hash32, stored)
		}
	})
}

func saveEvidenceToRedis(hash32 string, fresh RequestGuardEvidenceSample, ttlSec int) RequestGuardEvidenceSample {
	evidenceWriteMu.Lock()
	defer evidenceWriteMu.Unlock()

	if !common.RedisEnabled || common.RDB == nil {
		return fresh
	}
	ttl := time.Duration(ttlSec) * time.Second
	bodyKey := requestGuardEvidenceBodyKey(hash32)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	merged := fresh
	if rawExisting, err := common.RDB.Get(ctx, bodyKey).Result(); err == nil {
		var existing RequestGuardEvidenceSample
		if common.UnmarshalJsonStr(rawExisting, &existing) == nil && existing.ContentHash != "" {
			merged = mergeEvidenceIntoExisting(existing, fresh)
		}
	} else if !errors.Is(err, redis.Nil) {
		logRequestGuardEvidenceErr("get_existing", err)
	}

	data, err := common.Marshal(merged)
	if err != nil {
		return merged
	}
	pipe := common.RDB.Pipeline()
	pipe.Set(ctx, bodyKey, string(data), ttl)
	if fresh.RequestID != "" {
		ptr := requestGuardEvidencePointer{
			ContentHash:   hash32,
			CapturedAt:    fresh.CapturedAt,
			Decision:      fresh.Decision,
			CaptureReason: fresh.CaptureReason,
		}
		if ptrBytes, err := common.Marshal(ptr); err == nil {
			pipe.Set(ctx, requestGuardEvidenceReqKey(fresh.RequestID), string(ptrBytes), ttl)
		}
	}
	pipe.ZAdd(ctx, requestGuardEvidenceIndexKey, &redis.Z{
		Score:  float64(merged.LastSeenAt),
		Member: hash32,
	})
	pipe.Expire(ctx, requestGuardEvidenceIndexKey, ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		logRequestGuardEvidenceErr("set", err)
	}

	// 容量硬帽：超限时淘汰最旧条目并删其 body key
	if card, err := common.RDB.ZCard(ctx, requestGuardEvidenceIndexKey).Result(); err == nil && card > requestGuardEvidenceMaxEntries {
		excess := card - requestGuardEvidenceMaxEntries
		oldMembers, err := common.RDB.ZRange(ctx, requestGuardEvidenceIndexKey, 0, excess-1).Result()
		if err == nil && len(oldMembers) > 0 {
			epipe := common.RDB.Pipeline()
			epipe.ZRem(ctx, requestGuardEvidenceIndexKey, stringsToInterfaces(oldMembers)...)
			delKeys := make([]string, 0, len(oldMembers))
			for _, m := range oldMembers {
				delKeys = append(delKeys, requestGuardEvidenceBodyKey(m))
			}
			epipe.Del(ctx, delKeys...)
			_, _ = epipe.Exec(ctx)
		}
	}
	return merged
}

func mergeEvidenceIntoExisting(existing, incoming RequestGuardEvidenceSample) RequestGuardEvidenceSample {
	if existing.HitCount <= 0 {
		existing.HitCount = 1
	}
	incHits := incoming.HitCount
	if incHits <= 0 {
		incHits = 1
	}
	existing.HitCount += incHits
	if existing.FirstSeenAt <= 0 || (incoming.FirstSeenAt > 0 && incoming.FirstSeenAt < existing.FirstSeenAt) {
		existing.FirstSeenAt = incoming.FirstSeenAt
	}
	if incoming.LastSeenAt >= existing.LastSeenAt {
		existing.LastSeenAt = incoming.LastSeenAt
		existing.CapturedAt = incoming.CapturedAt
		if incoming.RequestID != "" {
			existing.RequestID = incoming.RequestID
		}
		if incoming.Decision != "" {
			existing.Decision = incoming.Decision
		}
		if incoming.CaptureReason != "" {
			existing.CaptureReason = incoming.CaptureReason
		}
	}
	if incoming.ExpiresAt > existing.ExpiresAt {
		existing.ExpiresAt = incoming.ExpiresAt
	}
	if existing.Model == "" && incoming.Model != "" {
		existing.Model = incoming.Model
	}
	if existing.NodeName == "" && incoming.NodeName != "" {
		existing.NodeName = incoming.NodeName
	}
	// 保留既有脱敏正文，避免每次重复写入重换大块内容
	if existing.SystemExcerpt == "" && incoming.SystemExcerpt != "" {
		existing.SystemExcerpt = incoming.SystemExcerpt
	}
	if existing.UserExcerpt == "" && incoming.UserExcerpt != "" {
		existing.UserExcerpt = incoming.UserExcerpt
	}
	existing.Redacted = existing.Redacted || incoming.Redacted

	existing.Nodes = mergeUniqueStrs(existing.Nodes, incoming.Nodes, 10)
	if incoming.NodeName != "" {
		existing.Nodes = appendUniqueStrCapped(existing.Nodes, incoming.NodeName, 10)
	}
	existing.CaptureReasons = mergeUniqueStrs(existing.CaptureReasons, incoming.CaptureReasons, 16)
	if incoming.CaptureReason != "" {
		existing.CaptureReasons = appendUniqueStrCapped(existing.CaptureReasons, incoming.CaptureReason, 16)
	}
	existing.SampleRequestIDs = mergeUniqueStrs(existing.SampleRequestIDs, incoming.SampleRequestIDs, requestGuardEvidenceMaxSampleIDs)
	existing.UserIDs = mergeUniqueInts(existing.UserIDs, incoming.UserIDs, requestGuardEvidenceMaxActorIDs)
	existing.TokenIDs = mergeUniqueInts(existing.TokenIDs, incoming.TokenIDs, requestGuardEvidenceMaxActorIDs)
	return existing
}

func appendEvidenceToDailyArchive(dir, hash32 string, sample RequestGuardEvidenceSample) {
	evidenceArchiveMu.Lock()
	defer evidenceArchiveMu.Unlock()

	day := time.Unix(sample.LastSeenAt, 0).UTC().Format(requestGuardEvidenceArchiveDateFmt)
	if sample.LastSeenAt <= 0 {
		day = time.Now().UTC().Format(requestGuardEvidenceArchiveDateFmt)
	}
	if evidenceArchiveDay != day || evidenceArchiveSeen == nil {
		evidenceArchiveDay = day
		evidenceArchiveSeen = make(map[string]map[string]struct{})
	}
	reasonKey := strings.TrimSpace(sample.CaptureReason)
	if reasonKey == "" {
		reasonKey = "_"
	}
	seenReasons := evidenceArchiveSeen[hash32]
	if seenReasons != nil {
		if _, exists := seenReasons[reasonKey]; exists {
			return // 同日同 hash 同原因已落盘，跳过避免刷爆磁盘
		}
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		logRequestGuardEvidenceErr("archive_mkdir", err)
		return
	}
	filePath := filepath.Join(dir, fmt.Sprintf("evidence-%s.jsonl", day))
	if info, err := os.Stat(filePath); err == nil && info.Size() >= requestGuardEvidenceMaxArchiveBytes {
		logRequestGuardEvidenceErr("archive_size_cap", fmt.Errorf("daily archive %s reached %d bytes", filepath.Base(filePath), info.Size()))
		return
	}

	data, err := common.Marshal(sample)
	if err != nil {
		return
	}
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		logRequestGuardEvidenceErr("archive_open", err)
		return
	}
	_, writeErr := f.Write(append(data, '\n'))
	closeErr := f.Close()
	if writeErr != nil {
		logRequestGuardEvidenceErr("archive_write", writeErr)
		return
	}
	if closeErr != nil {
		logRequestGuardEvidenceErr("archive_close", closeErr)
		return
	}

	if seenReasons == nil {
		seenReasons = make(map[string]struct{}, 4)
		evidenceArchiveSeen[hash32] = seenReasons
	}
	seenReasons[reasonKey] = struct{}{}
}

// CleanupExpiredRequestGuardEvidenceFiles 删除早于 retentionDays 的本地按天 JSONL 归档文件。
func CleanupExpiredRequestGuardEvidenceFiles(retentionDays int) {
	dir := resolveEvidenceArchiveDir()
	if dir == "" {
		return
	}
	if retentionDays < 1 {
		retentionDays = 1
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoffDay := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -retentionDays)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		matches := evidenceArchiveFileRe.FindStringSubmatch(entry.Name())
		if len(matches) != 2 {
			continue
		}
		fileDate, err := time.Parse(requestGuardEvidenceArchiveDateFmt, matches[1])
		if err != nil {
			continue
		}
		if fileDate.Before(cutoffDay) {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
				logRequestGuardEvidenceErr("archive_cleanup", err)
			}
		}
	}
}

// StartRequestGuardEvidenceCleanupTask 启动本地取证归档定时清理（所有节点均各自执行，不受 IsMasterNode 限制）。
func StartRequestGuardEvidenceCleanupTask() {
	go func() {
		run := func() {
			compiled := operation_setting.GetRequestGuardConfig()
			days := 1
			if compiled != nil {
				days = resolveEvidenceRetentionDays(compiled.Config)
			}
			CleanupExpiredRequestGuardEvidenceFiles(days)
		}
		run()
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			run()
		}
	}()
}

// GetRequestGuardEvidenceSample 兼容旧接口：仅查本机短期样本（含 Redis 去重 + 老 key + 本地归档回退）。
func GetRequestGuardEvidenceSample(ctx context.Context, requestID string) (*RequestGuardEvidenceSample, bool, error) {
	sample, found, err := GetLocalRequestGuardEvidenceByRequest(ctx, requestID, "")
	return sample, found, err
}

// GetLocalRequestGuardEvidenceByRequest 按 request_id（可选 content_hash 前缀辅助）从本机 Redis 或本地归档检索样本。
func GetLocalRequestGuardEvidenceByRequest(ctx context.Context, requestID, contentHashPrefix string) (*RequestGuardEvidenceSample, bool, error) {
	reqID := strings.TrimSpace(requestID)
	hashPrefix := strings.ToLower(strings.TrimSpace(contentHashPrefix))

	if common.RedisEnabled && common.RDB != nil {
		rCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()

		// (1) 新格式：按 request_id 轻量指针 -> body
		if reqID != "" {
			if ptrRaw, err := common.RDB.Get(rCtx, requestGuardEvidenceReqKey(reqID)).Result(); err == nil {
				var ptr requestGuardEvidencePointer
				if common.UnmarshalJsonStr(ptrRaw, &ptr) == nil && ptr.ContentHash != "" {
					if bodyRaw, err := common.RDB.Get(rCtx, requestGuardEvidenceBodyKey(ptr.ContentHash)).Result(); err == nil {
						var sample RequestGuardEvidenceSample
						if common.UnmarshalJsonStr(bodyRaw, &sample) == nil {
							ensureSampleRedacted(&sample)
							return &sample, true, nil
						}
					}
				}
			} else if !errors.Is(err, redis.Nil) {
				return nil, false, err
			}

			// (2) 兼容老格式 key: req_guard:evidence:<request_id>
			if raw, err := common.RDB.Get(rCtx, requestGuardEvidenceRedisKey(reqID)).Result(); err == nil {
				var sample RequestGuardEvidenceSample
				if common.UnmarshalJsonStr(raw, &sample) == nil {
					ensureSampleRedacted(&sample)
					return &sample, true, nil
				}
			} else if !errors.Is(err, redis.Nil) {
				return nil, false, err
			}
		}

		// (3) 按 content_hash 前缀在 Redis 热索引中查找（应对指针已过期但同 hash 主体仍在的情况）
		if len(hashPrefix) >= 8 {
			if sample, ok := findSampleByHashPrefixInRedis(rCtx, hashPrefix); ok {
				ensureSampleRedacted(sample)
				return sample, true, nil
			}
		}
	}

	// (4) 回退扫描保留期内的本地 JSONL 归档
	if sample, ok := findSampleInLocalArchive(reqID, hashPrefix); ok {
		ensureSampleRedacted(sample)
		return sample, true, nil
	}
	return nil, false, nil
}

func findSampleByHashPrefixInRedis(ctx context.Context, hashPrefix string) (*RequestGuardEvidenceSample, bool) {
	members, err := common.RDB.ZRevRange(ctx, requestGuardEvidenceIndexKey, 0, requestGuardEvidenceMaxEntries-1).Result()
	if err != nil || len(members) == 0 {
		return nil, false
	}
	for _, m := range members {
		if strings.HasPrefix(strings.ToLower(m), hashPrefix) {
			raw, err := common.RDB.Get(ctx, requestGuardEvidenceBodyKey(m)).Result()
			if err != nil {
				continue
			}
			var sample RequestGuardEvidenceSample
			if common.UnmarshalJsonStr(raw, &sample) == nil {
				return &sample, true
			}
		}
	}
	return nil, false
}

func findSampleInLocalArchive(requestID, hashPrefix string) (*RequestGuardEvidenceSample, bool) {
	dir := resolveEvidenceArchiveDir()
	if dir == "" || (requestID == "" && len(hashPrefix) < 8) {
		return nil, false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && evidenceArchiveFileRe.MatchString(e.Name()) {
			files = append(files, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(files)))

	var best *RequestGuardEvidenceSample
	for _, name := range files {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
		for scanner.Scan() {
			var s RequestGuardEvidenceSample
			if common.Unmarshal(scanner.Bytes(), &s) != nil {
				continue
			}
			matched := false
			if requestID != "" {
				if s.RequestID == requestID {
					matched = true
				} else {
					for _, id := range s.SampleRequestIDs {
						if id == requestID {
							matched = true
							break
						}
					}
				}
			}
			if !matched && len(hashPrefix) >= 8 && strings.HasPrefix(strings.ToLower(s.ContentHash), hashPrefix) {
				matched = true
			}
			if matched {
				if best == nil || s.LastSeenAt >= best.LastSeenAt {
					cp := s
					if best != nil {
						merged := mergeEvidenceIntoExisting(*best, cp)
						merged.HitCount = max(best.HitCount, cp.HitCount)
						best = &merged
					} else {
						best = &cp
					}
				}
			}
		}
		_ = f.Close()
		if best != nil && requestID != "" && best.RequestID == requestID {
			return best, true
		}
	}
	if best != nil {
		return best, true
	}
	return nil, false
}

// ListLocalRequestGuardEvidence 从本机 Redis 与本地按天 JSONL 归档合并读取时间窗内的去重样本。
func ListLocalRequestGuardEvidence(ctx context.Context, startTs, endTs int64, reasons []string, limit int) ([]RequestGuardEvidenceSample, error) {
	if limit <= 0 || limit > MaxEvidenceExportLimit {
		limit = DefaultEvidenceExportLimit
	}
	reasonSet := buildReasonFilterSet(reasons)
	byHash := make(map[string]RequestGuardEvidenceSample)

	// (1) 从 Redis 有序索引拉取时间窗内主体
	if common.RedisEnabled && common.RDB != nil {
		rCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		minScore := "-inf"
		maxScore := "+inf"
		if startTs > 0 {
			minScore = strconv.FormatInt(startTs, 10)
		}
		if endTs > 0 {
			maxScore = strconv.FormatInt(endTs, 10)
		}
		members, err := common.RDB.ZRevRangeByScore(rCtx, requestGuardEvidenceIndexKey, &redis.ZRangeBy{
			Min: minScore,
			Max: maxScore,
		}).Result()
		if err == nil && len(members) > 0 {
			const batchSize = 200
			for i := 0; i < len(members); i += batchSize {
				end := i + batchSize
				if end > len(members) {
					end = len(members)
				}
				keys := make([]string, 0, end-i)
				for _, m := range members[i:end] {
					keys = append(keys, requestGuardEvidenceBodyKey(m))
				}
				vals, err := common.RDB.MGet(rCtx, keys...).Result()
				if err != nil {
					continue
				}
				for _, v := range vals {
					str, ok := v.(string)
					if !ok || str == "" {
						continue
					}
					var s RequestGuardEvidenceSample
					if common.UnmarshalJsonStr(str, &s) != nil || s.ContentHash == "" {
						continue
					}
					ensureSampleRedacted(&s)
					byHash[strings.ToLower(s.ContentHash)] = s
				}
			}
		}
		cancel()
	}

	// (2) 扫描时间窗覆盖日期的本地 JSONL 归档（补全 Redis 重启/淘汰丢失的 3-7 天样本）
	mergeArchiveSamplesIntoMap(byHash, startTs, endTs)

	// (3) 过滤、排序、截断
	out := make([]RequestGuardEvidenceSample, 0, len(byHash))
	for _, s := range byHash {
		ts := sampleSortTimestamp(s)
		if startTs > 0 && ts < startTs {
			continue
		}
		if endTs > 0 && ts > endTs {
			continue
		}
		if len(reasonSet) > 0 && !sampleMatchesReasons(s, reasonSet) {
			continue
		}
		out = append(out, s)
	}
	sortEvidenceSamples(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func mergeArchiveSamplesIntoMap(byHash map[string]RequestGuardEvidenceSample, startTs, endTs int64) {
	dir := resolveEvidenceArchiveDir()
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var startDay, endDay time.Time
	if startTs > 0 {
		startDay = time.Unix(startTs, 0).UTC().Truncate(24 * time.Hour)
	}
	if endTs > 0 {
		endDay = time.Unix(endTs, 0).UTC().Truncate(24 * time.Hour)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		matches := evidenceArchiveFileRe.FindStringSubmatch(entry.Name())
		if len(matches) != 2 {
			continue
		}
		fileDate, err := time.Parse(requestGuardEvidenceArchiveDateFmt, matches[1])
		if err != nil {
			continue
		}
		if !startDay.IsZero() && fileDate.Before(startDay) {
			continue
		}
		if !endDay.IsZero() && fileDate.After(endDay) {
			continue
		}
		f, err := os.Open(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), 512*1024)
		for scanner.Scan() {
			var s RequestGuardEvidenceSample
			if common.Unmarshal(scanner.Bytes(), &s) != nil || s.ContentHash == "" {
				continue
			}
			ensureSampleRedacted(&s)
			key := strings.ToLower(s.ContentHash)
			if existing, ok := byHash[key]; ok {
				// Redis 与归档同 hash 合并时保留较高的 hit_count，不重复累加同一节点记录
				merged := mergeEvidenceIntoExisting(existing, s)
				merged.HitCount = max(existing.HitCount, s.HitCount)
				byHash[key] = merged
			} else {
				byHash[key] = s
			}
		}
		_ = f.Close()
	}
}

func sampleSortTimestamp(s RequestGuardEvidenceSample) int64 {
	if s.LastSeenAt > 0 {
		return s.LastSeenAt
	}
	return s.CapturedAt
}

func buildReasonFilterSet(reasons []string) map[string]struct{} {
	if len(reasons) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(reasons))
	for _, r := range reasons {
		v := strings.ToLower(strings.TrimSpace(r))
		if v != "" {
			set[v] = struct{}{}
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

func sampleMatchesReasons(s RequestGuardEvidenceSample, reasonSet map[string]struct{}) bool {
	if s.CaptureReason != "" {
		if _, ok := reasonSet[strings.ToLower(s.CaptureReason)]; ok {
			return true
		}
	}
	for _, r := range s.CaptureReasons {
		if _, ok := reasonSet[strings.ToLower(r)]; ok {
			return true
		}
	}
	if s.Decision != "" {
		if _, ok := reasonSet[strings.ToLower(s.Decision)]; ok {
			return true
		}
	}
	return false
}

func sampleHasEmpty502(s RequestGuardEvidenceSample) bool {
	if strings.EqualFold(s.CaptureReason, EvidenceReasonEmptyCompletion502) {
		return true
	}
	for _, r := range s.CaptureReasons {
		if strings.EqualFold(r, EvidenceReasonEmptyCompletion502) {
			return true
		}
	}
	return false
}

func sortEvidenceSamples(items []RequestGuardEvidenceSample) {
	sort.Slice(items, func(i, j int) bool {
		i502 := sampleHasEmpty502(items[i])
		j502 := sampleHasEmpty502(items[j])
		if i502 != j502 {
			return i502
		}
		if items[i].HitCount != items[j].HitCount {
			return items[i].HitCount > items[j].HitCount
		}
		return sampleSortTimestamp(items[i]) > sampleSortTimestamp(items[j])
	})
}

func ensureSampleRedacted(s *RequestGuardEvidenceSample) {
	if s == nil || s.Redacted {
		return
	}
	s.SystemExcerpt = RedactEvidenceText(s.SystemExcerpt)
	s.UserExcerpt = RedactEvidenceText(s.UserExcerpt)
	s.Redacted = true
}

// ---------- Peer HMAC-SHA256 跨节点查询与汇总 ----------

func computePeerSignature(secret, ts, method, path, rawQuery string) string {
	mac := hmac.New(sha256.New, []byte("request-guard-peer-v1:"+secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("\n"))
	mac.Write([]byte(strings.ToUpper(method)))
	mac.Write([]byte("\n"))
	mac.Write([]byte(path))
	mac.Write([]byte("\n"))
	mac.Write([]byte(rawQuery))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignRequestGuardPeerRequest 为内部跨节点取证请求附加 HMAC-SHA256 签名与单跳防环头。
func SignRequestGuardPeerRequest(req *http.Request, now time.Time) error {
	if strings.TrimSpace(common.SessionSecret) == "" {
		return errors.New("SESSION_SECRET not configured")
	}
	ts := strconv.FormatInt(now.Unix(), 10)
	sig := computePeerSignature(common.SessionSecret, ts, req.Method, req.URL.Path, req.URL.RawQuery)
	req.Header.Set(RequestGuardPeerHeaderTs, ts)
	req.Header.Set(RequestGuardPeerHeaderNode, common.NodeName)
	req.Header.Set(RequestGuardPeerHeaderHop, "1")
	req.Header.Set(RequestGuardPeerHeaderSig, sig)
	return nil
}

// VerifyRequestGuardPeerSignature 校验对端 HMAC-SHA256 签名、时间窗（±120s）与防环头。
func VerifyRequestGuardPeerSignature(r *http.Request, now time.Time) error {
	if r == nil {
		return errors.New("nil request")
	}
	if strings.TrimSpace(common.SessionSecret) == "" {
		return errors.New("SESSION_SECRET not configured")
	}
	if strings.TrimSpace(r.Header.Get(RequestGuardPeerHeaderHop)) != "1" {
		return errors.New("missing or invalid peer hop header")
	}
	tsStr := strings.TrimSpace(r.Header.Get(RequestGuardPeerHeaderTs))
	sigHex := strings.ToLower(strings.TrimSpace(r.Header.Get(RequestGuardPeerHeaderSig)))
	if tsStr == "" || sigHex == "" {
		return errors.New("missing peer signature headers")
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return errors.New("invalid peer timestamp")
	}
	diff := now.Unix() - ts
	if diff < 0 {
		diff = -diff
	}
	if diff > requestGuardPeerMaxSkewSeconds {
		return errors.New("peer signature expired")
	}
	expected := computePeerSignature(common.SessionSecret, tsStr, r.Method, r.URL.Path, r.URL.RawQuery)
	if !hmac.Equal([]byte(sigHex), []byte(expected)) {
		return errors.New("invalid peer signature")
	}
	return nil
}

func nodeMatchesPrefix(nodeName, prefix string) bool {
	n := strings.ToLower(strings.TrimSpace(nodeName))
	p := strings.ToLower(strings.TrimSpace(prefix))
	if n == "" || p == "" {
		return false
	}
	return strings.HasPrefix(n, p)
}

func resolvePeerBaseURLForNode(cfg operation_setting.RequestGuardConfig, targetNode string) (string, bool) {
	peers := operation_setting.GetEffectiveEvidencePeerNodes(cfg)
	for _, p := range peers {
		if nodeMatchesPrefix(common.NodeName, p.NodePrefix) {
			continue // 跳过自身
		}
		if nodeMatchesPrefix(targetNode, p.NodePrefix) {
			return strings.TrimRight(p.BaseURL, "/"), true
		}
	}
	return "", false
}

func listRemoteEvidencePeers(cfg operation_setting.RequestGuardConfig) []operation_setting.RequestGuardEvidencePeerNode {
	peers := operation_setting.GetEffectiveEvidencePeerNodes(cfg)
	out := make([]operation_setting.RequestGuardEvidencePeerNode, 0, len(peers))
	for _, p := range peers {
		if nodeMatchesPrefix(common.NodeName, p.NodePrefix) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// GetRequestGuardEvidenceSampleResolved 单条取证透明查询：
// 1. 先查本机 Redis（新去重主体 / 老 key）与本地归档；
// 2. 未命中时查 PG 事件表获取 node_name 与 content_hash（仅读元数据）；
// 3. 若本机已有相同 content_hash 样本直接命中；
// 4. 若 allowPeer==true 且目标节点为已配置对端，单跳向对端 HMAC 拉取。
func GetRequestGuardEvidenceSampleResolved(ctx context.Context, requestID string, allowPeer bool) RequestGuardEvidenceLookupResult {
	res := RequestGuardEvidenceLookupResult{
		ResolvedNode: common.NodeName,
	}
	sample, found, err := GetLocalRequestGuardEvidenceByRequest(ctx, requestID, "")
	if err != nil {
		logRequestGuardEvidenceErr("local_lookup", err)
	}
	if found && sample != nil {
		res.Sample = sample
		res.Found = true
		if sample.NodeName != "" {
			res.ResolvedNode = sample.NodeName
		}
		return res
	}

	var targetNode, contentHashPrefix string
	if model.DB != nil {
		ev, err := model.GetRequestGuardEventByRequestId(requestID)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			logRequestGuardEvidenceErr("event_lookup", err)
		}
		if ev != nil {
			targetNode = ev.NodeName
			contentHashPrefix = ev.ContentHash
			res.ResolvedNode = ev.NodeName
		}
	}

	if contentHashPrefix != "" {
		if localByHash, ok, _ := GetLocalRequestGuardEvidenceByRequest(ctx, "", contentHashPrefix); ok && localByHash != nil {
			res.Sample = localByHash
			res.Found = true
			if localByHash.NodeName != "" {
				res.ResolvedNode = localByHash.NodeName
			}
			return res
		}
	}

	if !allowPeer {
		return res
	}

	compiled := operation_setting.GetRequestGuardConfig()
	if compiled == nil {
		return res
	}
	var candidateURLs []string
	if targetNode != "" {
		if u, ok := resolvePeerBaseURLForNode(compiled.Config, targetNode); ok {
			candidateURLs = append(candidateURLs, u)
		}
	} else {
		// 事件表尚未查到时，依次尝试所有对端
		for _, p := range listRemoteEvidencePeers(compiled.Config) {
			candidateURLs = append(candidateURLs, strings.TrimRight(p.BaseURL, "/"))
		}
	}
	for _, baseURL := range candidateURLs {
		peerSample, peerNode, err := fetchPeerEvidenceByRequest(ctx, baseURL, requestID, contentHashPrefix)
		if err != nil {
			res.PeerError = err.Error()
			continue
		}
		if peerSample != nil {
			ensureSampleRedacted(peerSample)
			res.Sample = peerSample
			res.Found = true
			res.FromPeer = true
			if peerNode != "" {
				res.ResolvedNode = peerNode
			} else if peerSample.NodeName != "" {
				res.ResolvedNode = peerSample.NodeName
			}
			res.PeerError = ""
			return res
		}
	}
	return res
}

func fetchPeerEvidenceByRequest(ctx context.Context, baseURL, requestID, contentHashPrefix string) (*RequestGuardEvidenceSample, string, error) {
	u, err := url.Parse(strings.TrimRight(baseURL, "/") + "/api/internal/request_guard/evidence/by_request/" + url.PathEscape(requestID))
	if err != nil {
		return nil, "", err
	}
	if contentHashPrefix != "" {
		q := u.Query()
		q.Set("content_hash", contentHashPrefix)
		u.RawQuery = q.Encode()
	}
	reqCtx, cancel := context.WithTimeout(ctx, requestGuardPeerSingleTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	if err := SignRequestGuardPeerRequest(req, time.Now()); err != nil {
		return nil, "", err
	}
	resp, err := evidencePeerHTTPClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("peer HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			Available   bool                        `json:"available"`
			CurrentNode string                      `json:"current_node"`
			Sample      *RequestGuardEvidenceSample `json:"sample"`
		} `json:"data"`
	}
	if err := common.Unmarshal(body, &payload); err != nil {
		return nil, "", err
	}
	if !payload.Success {
		return nil, "", fmt.Errorf("peer error: %s", payload.Message)
	}
	if !payload.Data.Available || payload.Data.Sample == nil {
		return nil, payload.Data.CurrentNode, nil
	}
	return payload.Data.Sample, payload.Data.CurrentNode, nil
}

// ExportRequestGuardEvidence 汇总本机（及可选对端节点）的去重取证样本，按 content_hash 合并并用 PG 只读指标富化。
func ExportRequestGuardEvidence(ctx context.Context, opts RequestGuardEvidenceExportOptions) (*RequestGuardEvidenceExportResult, error) {
	if opts.Limit <= 0 {
		opts.Limit = DefaultEvidenceExportLimit
	}
	if opts.Limit > MaxEvidenceExportLimit {
		opts.Limit = MaxEvidenceExportLimit
	}
	res := &RequestGuardEvidenceExportResult{
		StartTime:    opts.StartTime,
		EndTime:      opts.EndTime,
		CurrentNode:  common.NodeName,
		NodesQueried: []string{common.NodeName},
		Items:        []RequestGuardEvidenceExportItem{},
	}

	localItems, err := ListLocalRequestGuardEvidence(ctx, opts.StartTime, opts.EndTime, opts.Reasons, MaxEvidenceExportLimit)
	if err != nil {
		return nil, err
	}
	merged := make(map[string]RequestGuardEvidenceSample, len(localItems))
	for _, s := range localItems {
		key := strings.ToLower(strings.TrimSpace(s.ContentHash))
		if key == "" {
			continue
		}
		merged[key] = s
	}

	if opts.IncludePeers {
		if compiled := operation_setting.GetRequestGuardConfig(); compiled != nil {
			peers := listRemoteEvidencePeers(compiled.Config)
			if len(peers) > 0 {
				type peerOutcome struct {
					prefix string
					node   string
					items  []RequestGuardEvidenceSample
					err    error
				}
				outcomes := make([]peerOutcome, len(peers))
				var wg sync.WaitGroup
				for i, p := range peers {
					wg.Add(1)
					go func(idx int, peer operation_setting.RequestGuardEvidencePeerNode) {
						defer wg.Done()
						items, node, err := fetchPeerEvidenceExport(ctx, peer.BaseURL, opts)
						outcomes[idx] = peerOutcome{
							prefix: peer.NodePrefix,
							node:   node,
							items:  items,
							err:    err,
						}
					}(i, p)
				}
				wg.Wait()
				for _, out := range outcomes {
					if out.err != nil {
						res.Warnings = append(res.Warnings, fmt.Sprintf("peer %s unavailable: %v", out.prefix, out.err))
						continue
					}
					if out.node != "" {
						res.NodesQueried = appendUniqueStrCapped(res.NodesQueried, out.node, 16)
					} else {
						res.NodesQueried = appendUniqueStrCapped(res.NodesQueried, out.prefix, 16)
					}
					for _, s := range out.items {
						ensureSampleRedacted(&s)
						key := strings.ToLower(strings.TrimSpace(s.ContentHash))
						if key == "" {
							continue
						}
						if existing, ok := merged[key]; ok {
							merged[key] = mergeEvidenceIntoExisting(existing, s)
						} else {
							merged[key] = s
						}
					}
				}
			}
		}
	}

	samples := make([]RequestGuardEvidenceSample, 0, len(merged))
	prefixes := make([]string, 0, len(merged))
	for _, s := range merged {
		if s.ContentHashPrefix == "" {
			s.ContentHashPrefix = prefixEvidenceHash(s.ContentHash)
		}
		if s.ContentHashPrefix != "" {
			prefixes = append(prefixes, s.ContentHashPrefix)
		}
		samples = append(samples, s)
	}

	var statsByPrefix map[string]*model.RequestGuardHashEventSummary
	if model.DB != nil && len(prefixes) > 0 {
		if agg, err := model.SummarizeRequestGuardEventsByHashPrefixes(prefixes, opts.StartTime, opts.EndTime); err == nil {
			statsByPrefix = agg
		} else {
			res.Warnings = append(res.Warnings, "event_stats unavailable: "+err.Error())
		}
	}

	items := make([]RequestGuardEvidenceExportItem, 0, len(samples))
	for _, s := range samples {
		item := RequestGuardEvidenceExportItem{
			RequestGuardEvidenceSample: s,
		}
		if statsByPrefix != nil {
			if st, ok := statsByPrefix[strings.ToLower(s.ContentHashPrefix)]; ok {
				item.EventStats = st
			}
		}
		items = append(items, item)
	}

	sort.Slice(items, func(i, j int) bool {
		i502 := sampleHasEmpty502(items[i].RequestGuardEvidenceSample) || (items[i].EventStats != nil && items[i].EventStats.Empty502TotalAttempts > 0)
		j502 := sampleHasEmpty502(items[j].RequestGuardEvidenceSample) || (items[j].EventStats != nil && items[j].EventStats.Empty502TotalAttempts > 0)
		if i502 != j502 {
			return i502
		}
		if items[i].HitCount != items[j].HitCount {
			return items[i].HitCount > items[j].HitCount
		}
		return sampleSortTimestamp(items[i].RequestGuardEvidenceSample) > sampleSortTimestamp(items[j].RequestGuardEvidenceSample)
	})
	if len(items) > opts.Limit {
		items = items[:opts.Limit]
	}
	res.Items = items
	res.Total = len(items)
	return res, nil
}

func fetchPeerEvidenceExport(ctx context.Context, baseURL string, opts RequestGuardEvidenceExportOptions) ([]RequestGuardEvidenceSample, string, error) {
	u, err := url.Parse(strings.TrimRight(baseURL, "/") + "/api/internal/request_guard/evidence/export")
	if err != nil {
		return nil, "", err
	}
	q := u.Query()
	if opts.StartTime > 0 {
		q.Set("start_timestamp", strconv.FormatInt(opts.StartTime, 10))
	}
	if opts.EndTime > 0 {
		q.Set("end_timestamp", strconv.FormatInt(opts.EndTime, 10))
	}
	if len(opts.Reasons) > 0 {
		q.Set("reason", strings.Join(opts.Reasons, ","))
	}
	q.Set("limit", strconv.Itoa(MaxEvidenceExportLimit))
	u.RawQuery = q.Encode()

	reqCtx, cancel := context.WithTimeout(ctx, requestGuardPeerExportTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	if err := SignRequestGuardPeerRequest(req, time.Now()); err != nil {
		return nil, "", err
	}
	resp, err := evidencePeerHTTPClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("peer HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			CurrentNode string                       `json:"current_node"`
			Items       []RequestGuardEvidenceSample `json:"items"`
		} `json:"data"`
	}
	if err := common.Unmarshal(body, &payload); err != nil {
		return nil, "", err
	}
	if !payload.Success {
		return nil, "", fmt.Errorf("peer error: %s", payload.Message)
	}
	return payload.Data.Items, payload.Data.CurrentNode, nil
}

// EncodeEvidenceJSONL 将导出条目编码为 JSONL（UTF-8 无 HTML 转义）。
func EncodeEvidenceJSONL(w io.Writer, items []RequestGuardEvidenceExportItem) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, item := range items {
		if err := enc.Encode(item); err != nil {
			return err
		}
	}
	return nil
}

func appendUniqueStrCapped(list []string, v string, maxLen int) []string {
	v = strings.TrimSpace(v)
	if v == "" {
		return list
	}
	for _, item := range list {
		if item == v {
			return list
		}
	}
	if len(list) >= maxLen {
		return list
	}
	return append(list, v)
}

func mergeUniqueStrs(a, b []string, maxLen int) []string {
	out := make([]string, 0, min(len(a)+len(b), maxLen))
	for _, v := range a {
		out = appendUniqueStrCapped(out, v, maxLen)
	}
	for _, v := range b {
		out = appendUniqueStrCapped(out, v, maxLen)
	}
	return out
}

func appendUniqueIntCapped(list []int, v int, maxLen int) []int {
	if v <= 0 {
		return list
	}
	for _, item := range list {
		if item == v {
			return list
		}
	}
	if len(list) >= maxLen {
		return list
	}
	return append(list, v)
}

func mergeUniqueInts(a, b []int, maxLen int) []int {
	out := make([]int, 0, min(len(a)+len(b), maxLen))
	for _, v := range a {
		out = appendUniqueIntCapped(out, v, maxLen)
	}
	for _, v := range b {
		out = appendUniqueIntCapped(out, v, maxLen)
	}
	return out
}

func stringsToInterfaces(items []string) []interface{} {
	out := make([]interface{}, len(items))
	for i, s := range items {
		out[i] = s
	}
	return out
}
