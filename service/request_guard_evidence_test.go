package service

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupEvidenceTestEnv(t *testing.T) string {
	t.Helper()
	setupGuardMiniRedis(t)
	tmpDir := t.TempDir()
	prevOverride := evidenceArchiveDirOverride
	prevNode := common.NodeName
	prevSecret := common.SessionSecret
	evidenceArchiveDirOverride = tmpDir
	common.NodeName = "hk-a"
	common.SessionSecret = "test-peer-shared-secret-value-123456"
	evidenceArchiveMu.Lock()
	evidenceArchiveDay = ""
	evidenceArchiveSeen = nil
	evidenceArchiveMu.Unlock()

	t.Cleanup(func() {
		WaitRequestGuardAsyncForTest()
		evidenceArchiveDirOverride = prevOverride
		common.NodeName = prevNode
		common.SessionSecret = prevSecret
		evidenceArchiveMu.Lock()
		evidenceArchiveDay = ""
		evidenceArchiveSeen = nil
		evidenceArchiveMu.Unlock()
	})
	return tmpDir
}

func setupEvidenceTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	// SQLite :memory: 每条连接独占一份数据库，异步二审与初筛必须共用建表连接。
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.RequestGuardEvent{}))
	prevDB := model.DB
	model.DB = db
	t.Cleanup(func() {
		WaitRequestGuardAsyncForTest()
		model.DB = prevDB
	})
	return db
}

func TestEvidenceHeadTailSliceIdempotentAnd16KBAligned(t *testing.T) {
	setupEvidenceTestEnv(t)

	// 1. 验证 buildHeadTailSlice 严格 <= maxBytes 且二次调用幂等
	longText := strings.Repeat("ABCDEFGH0123456789中文测试内容", 1200) // > 30KB
	for _, limit := range []int{512, 4096, 12288, 16384} {
		once := buildHeadTailSlice(longText, limit)
		twice := buildHeadTailSlice(once, limit)
		assert.LessOrEqual(t, len(once), limit)
		assert.Equal(t, once, twice, "buildHeadTailSlice must be idempotent for limit=%d", limit)
		assert.Contains(t, once, "\n...\n")
	}

	// 2. 模拟 ~6,500 字长单轮请求（约 15KB UTF-8），验证默认取证上限对齐 Jev 16KB（不截断到 4KB）
	cfg := operation_setting.DefaultRequestGuardConfig()
	cfg.SecondStageEvidenceSamplingEnabled = true
	cfg.MaxExcerptBytes = 16384
	cfg.SecondStageEvidenceMaxBytes = 0 // auto
	require.Equal(t, 16384, operation_setting.ResolveRequestGuardEvidenceMaxBytes(cfg))

	sysText := "system header " + strings.Repeat("S", 1200)
	midMarker := "MIDDLE_POISON_PAYLOAD_MARKER_20261224"
	userText := strings.Repeat("前段内容", 500) + midMarker + strings.Repeat("后段内容", 500) // ~12KB UTF-8
	expectedSys, expectedUser := buildReviewExcerpts(sysText, userText, cfg.MaxExcerptBytes)
	assert.Contains(t, expectedUser, midMarker)
	assert.Greater(t, len(expectedUser), 4096)

	SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
		RequestID:     "req-16k-align",
		ContentHash:   computeGuardContentHash("claude-opus-5-5", false, sysText, userText),
		SystemText:    sysText,
		UserText:      userText,
		Decision:      RequestGuardDecisionBlocked,
		CaptureReason: EvidenceReasonBlacklistBlocked,
		Model:         "claude-opus-5-5",
	}, cfg)
	FlushRequestGuardEvidenceForTest()

	sample, found, err := GetLocalRequestGuardEvidenceByRequest(context.Background(), "req-16k-align", "")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, expectedSys, sample.SystemExcerpt)
	assert.Equal(t, expectedUser, sample.UserExcerpt)
	assert.Contains(t, sample.UserExcerpt, midMarker)
}

func TestEvidenceRedactionRulesAndHashStability(t *testing.T) {
	raw := strings.Join([]string{
		"Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"openai=sk-proj-1234567890abcdefghijklmnop",
		"claude=sk-ant-api03-abcdefghijklmnopqrstuvwxyz123456",
		"jev=tsai_secretkey_1234567890",
		"aws=AKIAIOSFODNN7EXAMPLE",
		"gcp=AIzaSyDummyKeyForTesting123456789012345",
		"gh=ghp_1234567890abcdefghijklmnopqrstuvwxyz",
		"slack=xoxb-1234567890-1234567890-abcdefghij",
		`api_key: "super_secret_custom_token_value_123456789"`,
		"-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA\n-----END RSA PRIVATE KEY-----",
		"normal code: func add(a, b int) int { return a + b }",
	}, "\n")

	redacted := RedactEvidenceText(raw)
	assert.NotContains(t, redacted, "sk-proj-1234567890abcdefghijklmnop")
	assert.NotContains(t, redacted, "sk-ant-api03-abcdefghijklmnopqrstuvwxyz123456")
	assert.NotContains(t, redacted, "tsai_secretkey_1234567890")
	assert.NotContains(t, redacted, "AKIAIOSFODNN7EXAMPLE")
	assert.NotContains(t, redacted, "AIzaSyDummyKeyForTesting123456789012345")
	assert.NotContains(t, redacted, "ghp_1234567890abcdefghijklmnopqrstuvwxyz")
	assert.NotContains(t, redacted, "xoxb-1234567890-1234567890-abcdefghij")
	assert.NotContains(t, redacted, "super_secret_custom_token_value_123456789")
	assert.NotContains(t, redacted, "MIIEpAIBAAKCAQEA")
	assert.NotContains(t, redacted, "dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U")
	assert.Contains(t, redacted, "[REDACTED_API_KEY]")
	assert.Contains(t, redacted, "[REDACTED_AWS_KEY]")
	assert.Contains(t, redacted, "[REDACTED_GOOGLE_KEY]")
	assert.Contains(t, redacted, "[REDACTED_GH_TOKEN]")
	assert.Contains(t, redacted, "[REDACTED_SLACK_TOKEN]")
	assert.Contains(t, redacted, "[REDACTED_SECRET]")
	assert.Contains(t, redacted, "[REDACTED_PRIVATE_KEY]")
	assert.Contains(t, redacted, "func add(a, b int) int { return a + b }")
	// 幂等性
	assert.Equal(t, redacted, RedactEvidenceText(redacted))

	// content_hash 基于原始文本计算，写入 Redis 后正文脱敏
	setupEvidenceTestEnv(t)
	cfg := operation_setting.DefaultRequestGuardConfig()
	cfg.SecondStageEvidenceSamplingEnabled = true
	origHash := computeGuardContentHash("claude-opus-5-5", false, "", raw)
	SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
		RequestID:     "req-redact-1",
		ContentHash:   origHash,
		UserText:      raw,
		Decision:      RequestGuardDecisionBlocked,
		CaptureReason: EvidenceReasonBlacklistBlocked,
		Model:         "claude-opus-5-5",
	}, cfg)
	FlushRequestGuardEvidenceForTest()

	sample, found, err := GetLocalRequestGuardEvidenceByRequest(context.Background(), "req-redact-1", "")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, origHash, sample.ContentHash)
	assert.True(t, sample.Redacted)
	assert.NotContains(t, sample.UserExcerpt, "sk-proj-1234567890abcdefghijklmnop")
}

func TestEvidenceDedupAndArchiveFallbackAndCleanup(t *testing.T) {
	dir := setupEvidenceTestEnv(t)
	cfg := operation_setting.DefaultRequestGuardConfig()
	cfg.SecondStageEvidenceSamplingEnabled = true
	cfg.SecondStageEvidenceTTLSeconds = 3 * 86400

	prompt := "repeated template payload with sk-proj-999999999999999999999999"
	fullHash := computeGuardContentHash("claude-opus-5-5", false, "", prompt)
	for i := 0; i < 50; i++ {
		reason := EvidenceReasonRiskLevelBlock
		if i == 49 {
			reason = EvidenceReasonEmptyCompletion502
		}
		SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
			RequestID:     "req-dup-" + strings.Repeat("0", 0) + string(rune('a'+(i%26))) + "-" + time.Now().Format("150405") + "-" + string(rune('A'+(i%26))),
			ContentHash:   fullHash,
			UserText:      prompt,
			Decision:      "allow",
			CaptureReason: reason,
			Model:         "claude-opus-5-5",
			UserID:        192,
			TokenID:       2985,
		}, cfg)
	}
	FlushRequestGuardEvidenceForTest()

	// Redis 正文主体仅存 1 条，hit_count == 50，合并两个原因
	ctx := context.Background()
	card, err := common.RDB.ZCard(ctx, requestGuardEvidenceIndexKey).Result()
	require.NoError(t, err)
	assert.Equal(t, int64(1), card)

	items, err := ListLocalRequestGuardEvidence(ctx, 0, 0, nil, 100)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, int64(50), items[0].HitCount)
	assert.Contains(t, items[0].CaptureReasons, EvidenceReasonRiskLevelBlock)
	assert.Contains(t, items[0].CaptureReasons, EvidenceReasonEmptyCompletion502)
	assert.NotContains(t, items[0].UserExcerpt, "sk-proj-999999999999999999999999")

	// 验证同日归档仅写入 2 行（risk_level_block 1 行 + empty_completion_502 1 行，而非 50 行）
	todayFile := filepath.Join(dir, "evidence-"+time.Now().UTC().Format(requestGuardEvidenceArchiveDateFmt)+".jsonl")
	rawArchive, err := os.ReadFile(todayFile)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(rawArchive)), "\n")
	assert.Len(t, lines, 2)

	// 模拟 Redis 清空重启后回退读取本地归档
	require.NoError(t, common.RDB.FlushDB(ctx).Err())
	fallbackItems, err := ListLocalRequestGuardEvidence(ctx, 0, 0, nil, 100)
	require.NoError(t, err)
	require.Len(t, fallbackItems, 1)
	assert.Equal(t, fullHash, fallbackItems[0].ContentHash)
	assert.Contains(t, fallbackItems[0].CaptureReasons, EvidenceReasonEmptyCompletion502)

	// 过期文件清理：保留 3 天，删除 5 天前的文件，保留今天与 2 天前文件
	oldName := filepath.Join(dir, "evidence-"+time.Now().UTC().AddDate(0, 0, -5).Format(requestGuardEvidenceArchiveDateFmt)+".jsonl")
	keepName := filepath.Join(dir, "evidence-"+time.Now().UTC().AddDate(0, 0, -2).Format(requestGuardEvidenceArchiveDateFmt)+".jsonl")
	require.NoError(t, os.WriteFile(oldName, []byte("{}\n"), 0o600))
	require.NoError(t, os.WriteFile(keepName, []byte("{}\n"), 0o600))
	CleanupExpiredRequestGuardEvidenceFiles(3)
	_, errOld := os.Stat(oldName)
	_, errKeep := os.Stat(keepName)
	_, errToday := os.Stat(todayFile)
	assert.True(t, os.IsNotExist(errOld))
	assert.NoError(t, errKeep)
	assert.NoError(t, errToday)
}

type fakeBlockRiskLevelReviewer struct {
	verdict *RequestGuardReviewVerdict
}

func (f fakeBlockRiskLevelReviewer) Name() string { return "jev" }
func (f fakeBlockRiskLevelReviewer) Review(_ context.Context, _ RequestGuardReviewInput) (*RequestGuardReviewVerdict, error) {
	cp := *f.verdict
	return &cp, nil
}

func TestEvidenceCaptureRiskLevelBlockAndEmpty502AndExemptLazy(t *testing.T) {
	setupEvidenceTestEnv(t)
	db := setupEvidenceTestDB(t)

	prevReviewer := GetSecondStageReviewer()
	t.Cleanup(func() {
		RegisterSecondStageReviewer(prevReviewer)
		_, _ = operation_setting.SetRequestGuardConfig(operation_setting.DefaultRequestGuardConfig())
	})

	// 1. 补齐 2A：risk_level="block" 但 decision="allow"（如 abuse=0.62）在 3 种二审模式下都自动留存取证
	RegisterSecondStageReviewer(fakeBlockRiskLevelReviewer{
		verdict: &RequestGuardReviewVerdict{
			Reviewer:  "jev",
			Decision:  "allow",
			RiskLevel: "block",
			Scores: map[string]float64{
				JevQuestionHighRiskAbuse: 0.62,
			},
		},
	})
	for _, mode := range []string{
		operation_setting.SecondStageModeShadowAsync,
		operation_setting.SecondStageModeShadowSync,
		operation_setting.SecondStageModeEnforce,
	} {
		cfg := operation_setting.DefaultRequestGuardConfig()
		cfg.Mode = operation_setting.RequestGuardModeObserve
		cfg.SecondStageEnabled = true
		cfg.SecondStageMode = mode
		cfg.SecondStageEvidenceSamplingEnabled = true
		compiled, err := operation_setting.SetRequestGuardConfig(cfg)
		require.NoError(t, err)

		reqID := "req-rl-block-" + mode
		body := `{"model":"claude-opus-5-5","stream":false,"messages":[{"role":"user","content":"ambiguous abuse test ` + mode + `"}]}`
		c := newGuardTestContext(201, 301, "default", "Go-http-client/2.0", "", reqID)
		res, rej := checkRequestGuardWithConfig(c, types.RelayFormatClaude, []byte(body), false, compiled, nil)
		require.Nil(t, rej)
		require.NotNil(t, res)
		WaitRequestGuardAsyncForTest()

		sample, found, err := GetLocalRequestGuardEvidenceByRequest(context.Background(), reqID, "")
		require.NoError(t, err)
		require.True(t, found, "expected risk_level=block sample captured in mode=%s", mode)
		assert.Equal(t, EvidenceReasonRiskLevelBlock, sample.CaptureReason)
		assert.Contains(t, sample.UserExcerpt, "ambiguous abuse test "+mode)
	}

	// 2. 补齐 2B：白名单/干净放行请求触发 RecordEmptyCompletion502 自动补存原文并补写 request_guard_events 行
	cfg := operation_setting.DefaultRequestGuardConfig()
	cfg.SecondStageEnabled = false
	cfg.SecondStageEvidenceSamplingEnabled = true
	cfg.ExemptUserIDs = []int{999}
	compiled, err := operation_setting.SetRequestGuardConfig(cfg)
	require.NoError(t, err)

	cleanBody := `{"model":"claude-sonnet-4-6","stream":true,"system":"You are Claude Code.","tools":[{"name":"Bash"}],"messages":[{"role":"user","content":"clean coding request that later triggers empty 502"}]}`
	cClean := newGuardTestContext(301, 401, "default", "claude-cli/1.0.0", "claude-code-20250219", "req-wl-502")
	resClean, rejClean := checkRequestGuardWithConfig(cClean, types.RelayFormatClaude, []byte(cleanBody), false, compiled, nil)
	require.Nil(t, rejClean)
	assert.Equal(t, RequestGuardDecisionAllowWhitelist, resClean.Decision)

	RecordEmptyCompletion502(cClean, 21, "claude-sonnet-4-6")
	WaitRequestGuardAsyncForTest()

	sampleClean, found, err := GetLocalRequestGuardEvidenceByRequest(context.Background(), "req-wl-502", "")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, EvidenceReasonEmptyCompletion502, sampleClean.CaptureReason)
	assert.Contains(t, sampleClean.UserExcerpt, "clean coding request that later triggers empty 502")

	var evClean model.RequestGuardEvent
	require.Eventually(t, func() bool {
		return db.Where("request_id = ?", "req-wl-502").First(&evClean).Error == nil
	}, 2*time.Second, 20*time.Millisecond)
	assert.Equal(t, 1, evClean.Empty502Attempts)
	assert.Contains(t, evClean.RiskTags, "empty_502_triggered")

	// 3. 豁免用户请求触发 RecordEmptyCompletion502：通过 BodyStorage 懒解析补存原文
	exemptBody := `{"model":"claude-opus-5-5","stream":false,"messages":[{"role":"user","content":"exempt user payload triggering empty 502"}]}`
	cEx := newGuardTestContext(999, 999, "default", "Go-http-client/2.0", "", "req-exempt-502")
	cEx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(exemptBody))
	bs, err := common.GetBodyStorage(cEx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = bs.Close() })
	resEx, rejEx := checkRequestGuardWithConfig(cEx, types.RelayFormatClaude, []byte(exemptBody), false, compiled, nil)
	require.Nil(t, rejEx)
	assert.Equal(t, RequestGuardDecisionAllowExempt, resEx.Decision)

	RecordEmptyCompletion502(cEx, 21, "claude-opus-5-5")
	WaitRequestGuardAsyncForTest()

	sampleEx, found, err := GetLocalRequestGuardEvidenceByRequest(context.Background(), "req-exempt-502", "")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, EvidenceReasonEmptyCompletion502, sampleEx.CaptureReason)
	assert.Contains(t, sampleEx.UserExcerpt, "exempt user payload triggering empty 502")

	// 4. observe 模式下黑名单与来源策略 shadow 命中也应留存取证
	obsCfg := operation_setting.DefaultRequestGuardConfig()
	obsCfg.Mode = operation_setting.RequestGuardModeObserve
	obsCfg.SecondStageEnabled = false
	obsCfg.SecondStageEvidenceSamplingEnabled = true
	obsCfg.BlacklistKeywords = []string{"shadow-bl-marker"}
	obsCfg.SourcePolicies = []operation_setting.RequestGuardSourcePolicy{
		{
			Name:     "watch-shadow-pol",
			Enabled:  true,
			TokenIDs: []int{777},
			Action:   operation_setting.RequestGuardActionObserve,
		},
	}
	obsCompiled, err := operation_setting.SetRequestGuardConfig(obsCfg)
	require.NoError(t, err)

	cBL := newGuardTestContext(777, 778, "default", "Go-http-client/2.0", "", "req-obs-bl")
	_, rejBL := checkRequestGuardWithConfig(cBL, types.RelayFormatClaude, []byte(`{"model":"claude-opus-5-5","stream":false,"messages":[{"role":"user","content":"contains shadow-bl-marker here"}]}`), false, obsCompiled, nil)
	require.Nil(t, rejBL)
	WaitRequestGuardAsyncForTest()
	sBL, found, err := GetLocalRequestGuardEvidenceByRequest(context.Background(), "req-obs-bl", "")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, EvidenceReasonBlacklistShadow, sBL.CaptureReason)

	cPol := newGuardTestContext(777, 777, "default", "Go-http-client/2.0", "", "req-obs-pol")
	_, rejPol := checkRequestGuardWithConfig(cPol, types.RelayFormatClaude, []byte(`{"model":"claude-haiku-4-5","stream":false,"messages":[{"role":"user","content":"policy observe sample body"}]}`), false, obsCompiled, nil)
	require.Nil(t, rejPol)
	WaitRequestGuardAsyncForTest()
	sPol, found, err := GetLocalRequestGuardEvidenceByRequest(context.Background(), "req-obs-pol", "")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, EvidenceReasonSourcePolicyShadow, sPol.CaptureReason)
	assert.Contains(t, sPol.UserExcerpt, "policy observe sample body")
}

func TestEvidencePeerHMACAndCrossNodeMergeExport(t *testing.T) {
	setupEvidenceTestEnv(t)
	db := setupEvidenceTestDB(t)

	now := time.Now().Unix()
	sharedHash := computeGuardContentHash("claude-opus-5-5", false, "", "shared poison template")
	usOnlyHash := computeGuardContentHash("claude-opus-5-5", false, "", "usa only empty 502 payload")

	// 1. HMAC 签名与防重放/篡改/防环校验
	reqOK := httptest.NewRequest(http.MethodGet, "/api/internal/request_guard/evidence/export?limit=10", nil)
	require.NoError(t, SignRequestGuardPeerRequest(reqOK, time.Unix(now, 0)))
	assert.NoError(t, VerifyRequestGuardPeerSignature(reqOK, time.Unix(now+30, 0)))
	assert.Error(t, VerifyRequestGuardPeerSignature(reqOK, time.Unix(now+300, 0)))

	reqTampered := httptest.NewRequest(http.MethodGet, "/api/internal/request_guard/evidence/export?limit=999", nil)
	reqTampered.Header = reqOK.Header.Clone()
	assert.Error(t, VerifyRequestGuardPeerSignature(reqTampered, time.Unix(now, 0)))

	reqNoHop := httptest.NewRequest(http.MethodGet, "/api/internal/request_guard/evidence/export?limit=10", nil)
	reqNoHop.Header = reqOK.Header.Clone()
	reqNoHop.Header.Del(RequestGuardPeerHeaderHop)
	assert.Error(t, VerifyRequestGuardPeerSignature(reqNoHop, time.Unix(now, 0)))

	// 2. 启动模拟 USA 对端节点
	peerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := VerifyRequestGuardPeerSignature(r, time.Now()); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/api/internal/request_guard/evidence/by_request/") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"available":    true,
					"current_node": "us-a",
					"sample": RequestGuardEvidenceSample{
						RequestID:         "req-us-only",
						ContentHash:       usOnlyHash,
						ContentHashPrefix: usOnlyHash[:16],
						UserExcerpt:       "usa only empty 502 payload",
						CapturedAt:        now,
						FirstSeenAt:       now,
						LastSeenAt:        now,
						ExpiresAt:         now + 86400,
						HitCount:          3,
						NodeName:          "us-a",
						Nodes:             []string{"us-a"},
						Decision:          "empty_502",
						CaptureReason:     EvidenceReasonEmptyCompletion502,
						CaptureReasons:    []string{EvidenceReasonEmptyCompletion502},
						Redacted:          true,
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"current_node": "us-a",
				"items": []RequestGuardEvidenceSample{
					{
						RequestID:         "req-shared-us",
						ContentHash:       sharedHash,
						ContentHashPrefix: sharedHash[:16],
						UserExcerpt:       "shared poison template",
						CapturedAt:        now,
						FirstSeenAt:       now - 60,
						LastSeenAt:        now,
						ExpiresAt:         now + 86400,
						HitCount:          4,
						NodeName:          "us-a",
						Nodes:             []string{"us-a"},
						Decision:          "shadow_flag",
						CaptureReason:     EvidenceReasonShadowFlag,
						CaptureReasons:    []string{EvidenceReasonShadowFlag},
						Redacted:          true,
					},
					{
						RequestID:         "req-us-only",
						ContentHash:       usOnlyHash,
						ContentHashPrefix: usOnlyHash[:16],
						UserExcerpt:       "usa only empty 502 payload",
						CapturedAt:        now,
						FirstSeenAt:       now,
						LastSeenAt:        now,
						ExpiresAt:         now + 86400,
						HitCount:          3,
						NodeName:          "us-a",
						Nodes:             []string{"us-a"},
						Decision:          "empty_502",
						CaptureReason:     EvidenceReasonEmptyCompletion502,
						CaptureReasons:    []string{EvidenceReasonEmptyCompletion502},
						Redacted:          true,
					},
				},
			},
		})
	}))
	defer peerSrv.Close()

	cfg := operation_setting.DefaultRequestGuardConfig()
	cfg.SecondStageEvidenceSamplingEnabled = true
	cfg.SecondStageEvidencePeerNodes = []operation_setting.RequestGuardEvidencePeerNode{
		{NodePrefix: "hk", BaseURL: "https://self-should-skip.example.com"},
		{NodePrefix: "us", BaseURL: peerSrv.URL},
	}
	_, err := operation_setting.SetRequestGuardConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = operation_setting.SetRequestGuardConfig(operation_setting.DefaultRequestGuardConfig())
	})

	// 写入本机共享样本 + PG 事件元数据
	SaveRequestGuardEvidence(RequestGuardEvidenceCaptureInput{
		RequestID:     "req-shared-hk",
		ContentHash:   sharedHash,
		UserText:      "shared poison template",
		Decision:      "allow",
		CaptureReason: EvidenceReasonRiskLevelBlock,
		Model:         "claude-opus-5-5",
	}, cfg)
	FlushRequestGuardEvidenceForTest()

	require.NoError(t, db.Create(&model.RequestGuardEvent{
		RequestId:            "req-us-only",
		CreatedAt:            now,
		UserId:               192,
		TokenId:              2985,
		NodeName:             "us-a",
		ContentHash:          usOnlyHash[:16],
		Decision:             RequestGuardDecisionAllowClean,
		Empty502Attempts:     2,
		HasSecondStage:       true,
		SecondStageRiskLevel: "block",
		ScoreHighRiskAbuse:   0.62,
	}).Error)

	// 3. 单条透明跨节点查询
	lookup := GetRequestGuardEvidenceSampleResolved(context.Background(), "req-us-only", true)
	assert.True(t, lookup.Found)
	assert.True(t, lookup.FromPeer)
	assert.Equal(t, "us-a", lookup.ResolvedNode)
	require.NotNil(t, lookup.Sample)
	assert.Equal(t, "usa only empty 502 payload", lookup.Sample.UserExcerpt)

	// 4. 跨节点合并去重导出 + PG 指标富化 + 空完成 502 优先排序
	exported, err := ExportRequestGuardEvidence(context.Background(), RequestGuardEvidenceExportOptions{
		StartTime:    now - 3600,
		EndTime:      now + 3600,
		IncludePeers: true,
		Limit:        50,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, exported.Total)
	assert.ElementsMatch(t, []string{"hk-a", "us-a"}, exported.NodesQueried)
	// 第一条应为包含 empty_completion_502 的样本
	assert.Equal(t, usOnlyHash, exported.Items[0].ContentHash)
	require.NotNil(t, exported.Items[0].EventStats)
	assert.Equal(t, 2, exported.Items[0].EventStats.Empty502TotalAttempts)
	// 共享样本应合并两地 hit_count=1+4=5、nodes=[hk-a, us-a]
	assert.Equal(t, sharedHash, exported.Items[1].ContentHash)
	assert.Equal(t, int64(5), exported.Items[1].HitCount)
	assert.ElementsMatch(t, []string{"hk-a", "us-a"}, exported.Items[1].Nodes)
	assert.Contains(t, exported.Items[1].CaptureReasons, EvidenceReasonRiskLevelBlock)
	assert.Contains(t, exported.Items[1].CaptureReasons, EvidenceReasonShadowFlag)

	// 验证 JSONL 编码有效
	var buf bytes.Buffer
	require.NoError(t, EncodeEvidenceJSONL(&buf, exported.Items))
	assert.Len(t, strings.Split(strings.TrimSpace(buf.String()), "\n"), 2)
}
