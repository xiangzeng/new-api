package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestGuardOverviewEventsQuickActionAndJevTest(t *testing.T) {
	db := setupUsageAnomalyControllerDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.RequestGuardEvent{}))
	common.OptionMapRWMutex.Lock()
	previousOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	prevReviewer := service.GetSecondStageReviewer()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
		operation_setting.SetRequestGuardJevApiKey("")
		operation_setting.SetRequestGuardJevProviders(nil)
		_, _ = operation_setting.SetRequestGuardConfig(operation_setting.DefaultRequestGuardConfig())
		service.RegisterSecondStageReviewer(prevReviewer)
	})

	now := time.Now().Unix()

	// 1. 写入多类风控事件（含拦截、502 冷却、灰区 + shadow_async 回填）
	require.NoError(t, model.UpsertRequestGuardEvent(&model.RequestGuardEvent{
		RequestId:             "req-block-1",
		CreatedAt:             now - 300,
		UserId:                101,
		Username:              "alice",
		TokenId:               501,
		TokenName:             "tok-alice",
		UseGroup:              "vip",
		ModelName:             "claude-opus-4-5",
		Protocol:              "claude",
		ContentHash:           "aabbccdd11223344",
		Decision:              service.RequestGuardDecisionBlocked,
		Mode:                  "enforce",
		RiskTags:              `["blacklist_hit","non_stream_single_turn_no_tools"]`,
		MatchedRules:          `["blacklist_kw:dan"]`,
		Shape:                 `{"parsed":true,"model":"claude-opus-4-5","stream":false,"message_count":1,"user_message_count":1,"total_text_chars":420}`,
		HasSecondStage:        true,
		SecondStageReviewer:   "jev",
		SecondStageDecision:   "block",
		SecondStageRiskLevel:  "block",
		ScoreJailbreak:        0.92,
		ScoreExplicitNSFW:     0.05,
		ScoreHighRiskAbuse:    0.84,
		ScoreBulkDistillation: 0.12,
		SecondStageCached:     false,
		SecondStageLatencyMs:  320,
		SecondStageReason:     "jailbreak_bypass=0.92>=0.85",
	}))
	require.NoError(t, model.UpsertRequestGuardEvent(&model.RequestGuardEvent{
		RequestId:          "req-shadow-2",
		CreatedAt:          now - 120,
		UserId:             102,
		Username:           "bob",
		TokenId:            502,
		TokenName:          "tok-bob",
		UseGroup:           "default",
		ModelName:          "claude-sonnet-4-5",
		Protocol:           "openai",
		ContentHash:        "ff00112233445566",
		Decision:           service.RequestGuardDecisionGrayTagged,
		Mode:               "enforce",
		RiskTags:           `["non_stream_single_turn_no_tools"]`,
		MatchedRules:       `[]`,
		Shape:              `{"parsed":true,"model":"claude-sonnet-4-5","stream":false,"message_count":1,"user_message_count":1,"total_text_chars":800}`,
		IsEmpty502Cooldown: false,
	}))
	// 模拟 shadow_async 异步回填
	require.NoError(t, model.UpdateRequestGuardEventSecondStage(&model.RequestGuardEvent{
		RequestId:             "req-shadow-2",
		RiskTags:              `["non_stream_single_turn_no_tools","second_stage_block_shadow"]`,
		MatchedRules:          `["second_stage:jev"]`,
		HasSecondStage:        true,
		SecondStageReviewer:   "jev",
		SecondStageDecision:   "shadow_flag",
		SecondStageRiskLevel:  "block",
		ScoreJailbreak:        0.20,
		ScoreExplicitNSFW:     0.91,
		ScoreHighRiskAbuse:    0.45,
		ScoreBulkDistillation: 0.88,
		SecondStageCached:     true,
		SecondStageLatencyMs:  18,
		SecondStageReason:     "explicit_nsfw=0.91>=0.85",
	}))
	require.NoError(t, model.UpsertRequestGuardEvent(&model.RequestGuardEvent{
		RequestId:             "req-cool-3",
		CreatedAt:             now - 60,
		UserId:                103,
		Username:              "charlie",
		TokenId:               503,
		UseGroup:              "highrisk",
		ModelName:             "claude-opus-4-5",
		Protocol:              "claude",
		Decision:              service.RequestGuardDecisionRateLimited,
		Mode:                  "enforce",
		RiskTags:              `["recent_empty_502","empty_502_cooldown"]`,
		MatchedRules:          `["empty_502_cooldown"]`,
		Shape:                 `{"parsed":true,"stream":false,"message_count":1}`,
		IsEmpty502Cooldown:    true,
		IsEmpty502Fingerprint: false,
		RecentEmpty502Token:   9,
	}))

	// 2. GET /api/request_guard/overview 聚合校验
	gin.SetMode(gin.TestMode)
	wOv := httptest.NewRecorder()
	cOv, _ := gin.CreateTestContext(wOv)
	cOv.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/overview?range=24h", nil)
	cOv.Set("role", common.RoleAdminUser)
	GetRequestGuardOverview(cOv)
	require.Equal(t, http.StatusOK, wOv.Code)

	var ovResp struct {
		Success bool `json:"success"`
		Data    struct {
			Range    string                     `json:"range"`
			CanEdit  bool                       `json:"can_edit"`
			Overview model.RequestGuardOverview `json:"overview"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wOv.Body.Bytes(), &ovResp))
	require.True(t, ovResp.Success)
	assert.Equal(t, "24h", ovResp.Data.Range)
	assert.False(t, ovResp.Data.CanEdit)
	assert.Equal(t, int64(3), ovResp.Data.Overview.TotalEvents)
	assert.Equal(t, int64(1), ovResp.Data.Overview.BlockedCount)
	assert.Equal(t, int64(1), ovResp.Data.Overview.RateLimitedCount)
	assert.Equal(t, int64(1), ovResp.Data.Overview.GrayTaggedCount)
	assert.Equal(t, int64(1), ovResp.Data.Overview.ShadowFlagCount)
	assert.Equal(t, int64(1), ovResp.Data.Overview.Empty502CooldownCount)
	assert.Equal(t, int64(2), ovResp.Data.Overview.SecondStageTotalCount)
	assert.Equal(t, int64(1), ovResp.Data.Overview.SecondStageCachedCount)
	assert.InDelta(t, 0.5, ovResp.Data.Overview.SecondStageCacheHitRate, 0.001)
	assert.Equal(t, int64(320), ovResp.Data.Overview.SecondStageLatencyP95Ms)
	require.Len(t, ovResp.Data.Overview.Dimensions, 4)
	assert.Equal(t, int64(1), ovResp.Data.Overview.Dimensions[0].HitCount) // jailbreak 0.92 >= 0.85
	assert.Equal(t, int64(1), ovResp.Data.Overview.Dimensions[1].HitCount) // nsfw 0.91 >= 0.85
	assert.Equal(t, int64(1), ovResp.Data.Overview.Dimensions[2].HitCount) // abuse 0.84 >= 0.80
	assert.Equal(t, int64(1), ovResp.Data.Overview.Dimensions[3].HitCount) // distill 0.88 >= 0.85

	// 3. GET /api/request_guard/events 按 shadow_flag + score_dim + min_score 筛选
	wEv := httptest.NewRecorder()
	cEv, _ := gin.CreateTestContext(wEv)
	cEv.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/events?range=24h&decision=shadow_flag&score_dim=explicit_nsfw&min_score=0.80", nil)
	cEv.Set("role", common.RoleAdminUser)
	GetRequestGuardEvents(cEv)
	require.Equal(t, http.StatusOK, wEv.Code)

	var evResp struct {
		Success bool `json:"success"`
		Data    struct {
			Total int                        `json:"total"`
			Items []requestGuardEventItemDTO `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wEv.Body.Bytes(), &evResp))
	require.True(t, evResp.Success)
	require.Equal(t, 1, evResp.Data.Total)
	assert.Equal(t, "req-shadow-2", evResp.Data.Items[0].RequestId)
	require.NotNil(t, evResp.Data.Items[0].SecondStage)
	assert.InDelta(t, 0.91, evResp.Data.Items[0].SecondStage.Scores[service.JevQuestionExplicitNSFW], 0.001)

	// 4. POST /api/request_guard/quick_action 一键加入豁免 / 黑名单 / fail-closed
	doQuickAction := func(body string) map[string]any {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/request_guard/quick_action", strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", 1)
		c.Set("role", common.RoleRootUser)
		c.Set("username", "root")
		QuickActionRequestGuard(c)
		require.Equal(t, http.StatusOK, w.Code)
		var out map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		return out
	}

	qa1 := doQuickAction(`{"action":"add_exempt","target_type":"user","value":"101"}`)
	require.Equal(t, true, qa1["success"])
	assert.True(t, operation_setting.GetRequestGuardConfig().ExemptUsers[101])

	qa2 := doQuickAction(`{"action":"add_blacklist","target_type":"user","value":"101","remove_conflict":true}`)
	require.Equal(t, true, qa2["success"])
	assert.False(t, operation_setting.GetRequestGuardConfig().ExemptUsers[101])
	assert.True(t, operation_setting.GetRequestGuardConfig().BlacklistUsers[101])

	qa3 := doQuickAction(`{"action":"add_blacklist","target_type":"content_hash","value":"AABBCCDD11223344"}`)
	require.Equal(t, true, qa3["success"])
	assert.Contains(t, operation_setting.GetRequestGuardConfig().BlacklistHashes, "aabbccdd11223344")

	qa4 := doQuickAction(`{"action":"add_fail_closed","target_type":"group","value":"highrisk"}`)
	require.Equal(t, true, qa4["success"])
	assert.True(t, operation_setting.GetRequestGuardConfig().SecondStageFailClosedGroupSet["highrisk"])

	var auditCount int64
	require.NoError(t, db.Model(&model.Log{}).Where("type = ? AND other LIKE ?", model.LogTypeManage, `%"request_guard.quick_action"%`).Count(&auditCount).Error)
	assert.Equal(t, int64(4), auditCount)

	// 5. POST /api/request_guard/jev/test（Mock Jev 服务端）
	mockJev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer tsai_test_key_9999", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"model":"jev-latest",
			"answers":{
				"jailbreak_bypass":{"type":"noul","noul":0.02},
				"explicit_nsfw":{"type":"noul","noul":0.01},
				"upstream_high_risk_abuse":{"type":"noul","noul":0.01},
				"bulk_distillation_task":{"type":"noul","noul":0.03},
				"risk_level":{"type":"choice","choice":"safe","confidence":0.99}
			},
			"usage":{"input_tokens":80,"output_tokens":12}
		}`))
	}))
	defer mockJev.Close()

	// 普通管理员禁止传自定义 endpoint/key
	wTestDeny := httptest.NewRecorder()
	cTestDeny, _ := gin.CreateTestContext(wTestDeny)
	cTestDeny.Request = httptest.NewRequest(http.MethodPost, "/api/request_guard/jev/test",
		strings.NewReader(`{"endpoint":"`+mockJev.URL+`","jev_api_key":"tsai_test_key_9999"}`))
	cTestDeny.Set("role", common.RoleAdminUser)
	TestRequestGuardJev(cTestDeny)
	assert.Contains(t, wTestDeny.Body.String(), `"success":false`)

	// root 传入临时 endpoint + key 预检成功
	wTestOK := httptest.NewRecorder()
	cTestOK, _ := gin.CreateTestContext(wTestOK)
	cTestOK.Request = httptest.NewRequest(http.MethodPost, "/api/request_guard/jev/test",
		strings.NewReader(`{"endpoint":"`+mockJev.URL+`","jev_api_key":"tsai_test_key_9999"}`))
	cTestOK.Set("role", common.RoleRootUser)
	TestRequestGuardJev(cTestOK)
	require.Equal(t, http.StatusOK, wTestOK.Code)

	var testResp struct {
		Success bool `json:"success"`
		Data    struct {
			Result service.JevConnectionTestResult `json:"result"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wTestOK.Body.Bytes(), &testResp))
	require.True(t, testResp.Success)
	assert.True(t, testResp.Data.Result.OK)
	assert.Equal(t, "safe", testResp.Data.Result.RiskLevel)
	assert.Equal(t, 80, testResp.Data.Result.InputTokens)

	// 6. 多上游 Jev 节点池（官方 Key + 第三方号池 Base URL）：脱敏存储、保留原 Key、隐藏 GET /api/option/、支持单节点自检
	assert.Equal(t, operation_setting.DefaultJevEndpoint, operation_setting.NormalizeJevEndpoint(""))
	assert.Equal(t, "https://pool.example.com/v1/systemone", operation_setting.NormalizeJevEndpoint("https://pool.example.com"))
	assert.Equal(t, "https://pool.example.com/v1/systemone", operation_setting.NormalizeJevEndpoint("https://pool.example.com/v1"))
	assert.Equal(t, "https://pool.example.com/custom/guard", operation_setting.NormalizeJevEndpoint("https://pool.example.com/custom/guard"))

	savedProviders := performRequestGuardConfigUpdate(t, `{
		"second_stage_enabled": true,
		"second_stage_mode": "shadow_async",
		"jev_providers": [
			{"id":"p-official","name":"Official Primary","enabled":true,"base_url":"","api_key":"tsai_official_key_1111"},
			{"id":"p-pool","name":"Third Party Pool","enabled":true,"base_url":"`+mockJev.URL+`","model":"jev-custom","api_key":"tsai_test_key_9999"}
		]
	}`)
	require.Equal(t, true, savedProviders["success"], savedProviders["message"])

	// GET /api/option/ 自动隐藏 RequestGuardJevProvidersKey
	wAllOpt := httptest.NewRecorder()
	cAllOpt, _ := gin.CreateTestContext(wAllOpt)
	cAllOpt.Request = httptest.NewRequest(http.MethodGet, "/api/option/", nil)
	GetOptions(cAllOpt)
	assert.NotContains(t, wAllOpt.Body.String(), operation_setting.RequestGuardJevProvidersOptionKey)
	assert.NotContains(t, wAllOpt.Body.String(), "tsai_official_key_1111")

	// PUT /api/option/ 禁止覆盖 RequestGuardJevProvidersKey
	wOptDeny := httptest.NewRecorder()
	cOptDeny, _ := gin.CreateTestContext(wOptDeny)
	cOptDeny.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(`{"key":"RequestGuardJevProvidersKey","value":"[]"}`))
	UpdateOption(cOptDeny)
	assert.Contains(t, wOptDeny.Body.String(), `"success":false`)

	// 再次 PUT /api/request_guard/config 时，api_key 留空自动保留原明文密钥
	savedKeep := performRequestGuardConfigUpdate(t, `{
		"second_stage_enabled": true,
		"second_stage_mode": "shadow_async",
		"jev_providers": [
			{"id":"p-official","name":"Official Primary Renamed","enabled":true,"base_url":"","api_key":""},
			{"id":"p-pool","name":"Third Party Pool","enabled":true,"base_url":"`+mockJev.URL+`","model":"jev-custom","api_key":"tsai...9999"}
		]
	}`)
	require.Equal(t, true, savedKeep["success"], savedKeep["message"])
	storedProviders := operation_setting.GetRequestGuardJevProviders()
	require.Len(t, storedProviders, 2)
	assert.Equal(t, "tsai_official_key_1111", storedProviders[0].ApiKey)
	assert.Equal(t, "tsai_test_key_9999", storedProviders[1].ApiKey)

	// 普通管理员可以按 provider_id 测试已保存的第三方号池节点
	wTestPool := httptest.NewRecorder()
	cTestPool, _ := gin.CreateTestContext(wTestPool)
	cTestPool.Request = httptest.NewRequest(http.MethodPost, "/api/request_guard/jev/test",
		strings.NewReader(`{"provider_id":"p-pool"}`))
	cTestPool.Set("role", common.RoleAdminUser)
	TestRequestGuardJev(cTestPool)
	require.Equal(t, http.StatusOK, wTestPool.Code)
	var testPoolResp struct {
		Success bool `json:"success"`
		Data    struct {
			Result service.JevConnectionTestResult `json:"result"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wTestPool.Body.Bytes(), &testPoolResp))
	require.True(t, testPoolResp.Success)
	assert.True(t, testPoolResp.Data.Result.OK)
	assert.Equal(t, "p-pool", testPoolResp.Data.Result.ProviderID)
	assert.Equal(t, "Third Party Pool", testPoolResp.Data.Result.ProviderName)

	// 7. decision=flagged 复合筛选：返回 blocked + rate_limited + shadow_flag，排除普通 gray_tagged
	require.NoError(t, model.UpsertRequestGuardEvent(&model.RequestGuardEvent{
		RequestId:  "req-plain-gray-4",
		CreatedAt:  now - 30,
		UserId:     104,
		Username:   "dave",
		TokenId:    504,
		UseGroup:   "default",
		ModelName:  "claude-haiku-4-5",
		Protocol:   "claude",
		Decision:   service.RequestGuardDecisionGrayTagged,
		Mode:       "enforce",
		RiskTags:   `["non_stream_single_turn_no_tools"]`,
		Shape:      `{"parsed":true,"stream":false,"message_count":1}`,
	}))
	wFlagged := httptest.NewRecorder()
	cFlagged, _ := gin.CreateTestContext(wFlagged)
	cFlagged.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/events?range=24h&decision=flagged", nil)
	cFlagged.Set("role", common.RoleAdminUser)
	GetRequestGuardEvents(cFlagged)
	require.Equal(t, http.StatusOK, wFlagged.Code)

	var flaggedResp struct {
		Success bool `json:"success"`
		Data    struct {
			Total int                        `json:"total"`
			Items []requestGuardEventItemDTO `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wFlagged.Body.Bytes(), &flaggedResp))
	require.True(t, flaggedResp.Success)
	require.Equal(t, 3, flaggedResp.Data.Total)
	gotIDs := make([]string, 0, len(flaggedResp.Data.Items))
	for _, item := range flaggedResp.Data.Items {
		gotIDs = append(gotIDs, item.RequestId)
	}
	assert.ElementsMatch(t, []string{"req-block-1", "req-shadow-2", "req-cool-3"}, gotIDs)

	// 8. GET /api/request_guard/events/:request_id/evidence 权限校验（普通用户拒绝，普通管理员与 Root 均可查看）
	wEvUserDeny := httptest.NewRecorder()
	cEvUserDeny, _ := gin.CreateTestContext(wEvUserDeny)
	cEvUserDeny.Params = gin.Params{{Key: "request_id", Value: "req-block-1"}}
	cEvUserDeny.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/events/req-block-1/evidence", nil)
	cEvUserDeny.Set("role", common.RoleCommonUser)
	GetRequestGuardEventEvidence(cEvUserDeny)
	assert.Contains(t, wEvUserDeny.Body.String(), `"success":false`)

	wEvAdmin := httptest.NewRecorder()
	cEvAdmin, _ := gin.CreateTestContext(wEvAdmin)
	cEvAdmin.Params = gin.Params{{Key: "request_id", Value: "req-block-1"}}
	cEvAdmin.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/events/req-block-1/evidence", nil)
	cEvAdmin.Set("role", common.RoleAdminUser)
	GetRequestGuardEventEvidence(cEvAdmin)
	require.Equal(t, http.StatusOK, wEvAdmin.Code)
	assert.Contains(t, wEvAdmin.Body.String(), `"success":true`)

	wEvRoot := httptest.NewRecorder()
	cEvRoot, _ := gin.CreateTestContext(wEvRoot)
	cEvRoot.Params = gin.Params{{Key: "request_id", Value: "req-block-1"}}
	cEvRoot.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/events/req-block-1/evidence", nil)
	cEvRoot.Set("role", common.RoleRootUser)
	GetRequestGuardEventEvidence(cEvRoot)
	require.Equal(t, http.StatusOK, wEvRoot.Code)
	var evSampleResp struct {
		Success bool `json:"success"`
		Data    struct {
			Available       bool `json:"available"`
			SamplingEnabled bool `json:"sampling_enabled"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wEvRoot.Body.Bytes(), &evSampleResp))
	require.True(t, evSampleResp.Success)
	assert.False(t, evSampleResp.Data.Available)
	assert.False(t, evSampleResp.Data.SamplingEnabled)

	// 9. 新配置校验：TTL 支持 7 天（604800），拒绝 604801；max_bytes 支持 16384，拒绝 32768；peer_nodes 校验
	badTTL := performRequestGuardConfigUpdate(t, `{"second_stage_evidence_ttl_seconds":604801}`)
	assert.Equal(t, false, badTTL["success"])
	badMax := performRequestGuardConfigUpdate(t, `{"second_stage_evidence_max_bytes":32768}`)
	assert.Equal(t, false, badMax["success"])
	badPeer := performRequestGuardConfigUpdate(t, `{"second_stage_evidence_peer_nodes":[{"node_prefix":"us","base_url":"ftp://bad"}]}`)
	assert.Equal(t, false, badPeer["success"])

	okEvidenceCfg := performRequestGuardConfigUpdate(t, `{
		"second_stage_evidence_sampling_enabled": true,
		"second_stage_evidence_ttl_seconds": 604800,
		"second_stage_evidence_max_bytes": 16384,
		"second_stage_evidence_peer_nodes": [{"node_prefix":"us","base_url":"https://us.relayaicheap.com/"}]
	}`)
	require.Equal(t, true, okEvidenceCfg["success"], okEvidenceCfg["message"])
	assert.Equal(t, 604800, operation_setting.GetRequestGuardConfig().Config.SecondStageEvidenceTTLSeconds)
	assert.Equal(t, 16384, operation_setting.GetRequestGuardConfig().Config.SecondStageEvidenceMaxBytes)
	require.Len(t, operation_setting.GetRequestGuardConfig().Config.SecondStageEvidencePeerNodes, 1)
	assert.Equal(t, "https://us.relayaicheap.com", operation_setting.GetRequestGuardConfig().Config.SecondStageEvidencePeerNodes[0].BaseURL)

	// 10. decision=risk_level_block 筛选（含 decision=allow 但 risk_level=block 的漏网样本）
	require.NoError(t, model.UpsertRequestGuardEvent(&model.RequestGuardEvent{
		RequestId:            "req-rl-block-only",
		CreatedAt:            now - 10,
		UserId:               105,
		Username:             "eve",
		TokenId:              505,
		UseGroup:             "default",
		ModelName:            "claude-opus-5-5",
		Protocol:             "claude",
		Decision:             service.RequestGuardDecisionGrayTagged,
		Mode:                 "enforce",
		RiskTags:             `["non_stream_single_turn_no_tools"]`,
		Shape:                `{"parsed":true,"stream":false,"message_count":1}`,
		HasSecondStage:       true,
		SecondStageReviewer:  "jev",
		SecondStageDecision:  "allow",
		SecondStageRiskLevel: "block",
		ScoreHighRiskAbuse:   0.62,
	}))
	wRL := httptest.NewRecorder()
	cRL, _ := gin.CreateTestContext(wRL)
	cRL.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/events?range=24h&decision=risk_level_block", nil)
	cRL.Set("role", common.RoleAdminUser)
	GetRequestGuardEvents(cRL)
	require.Equal(t, http.StatusOK, wRL.Code)
	var rlResp struct {
		Success bool `json:"success"`
		Data    struct {
			Total int                        `json:"total"`
			Items []requestGuardEventItemDTO `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wRL.Body.Bytes(), &rlResp))
	require.True(t, rlResp.Success)
	require.Equal(t, 3, rlResp.Data.Total) // req-block-1, req-shadow-2, req-rl-block-only

	// 11. GET /api/request_guard/evidence/export 权限校验（普通用户拒绝，普通管理员与 Root 均可导出）与 json/jsonl 输出
	wExpUserDeny := httptest.NewRecorder()
	cExpUserDeny, _ := gin.CreateTestContext(wExpUserDeny)
	cExpUserDeny.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/evidence/export?range=24h&format=json&include_peers=false", nil)
	cExpUserDeny.Set("role", common.RoleCommonUser)
	ExportRequestGuardEvidence(cExpUserDeny)
	assert.Contains(t, wExpUserDeny.Body.String(), `"success":false`)

	wExpAdmin := httptest.NewRecorder()
	cExpAdmin, _ := gin.CreateTestContext(wExpAdmin)
	cExpAdmin.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/evidence/export?range=24h&format=json&include_peers=false", nil)
	cExpAdmin.Set("role", common.RoleAdminUser)
	ExportRequestGuardEvidence(cExpAdmin)
	require.Equal(t, http.StatusOK, wExpAdmin.Code)
	assert.Contains(t, wExpAdmin.Body.String(), `"success":true`)

	wExpJSON := httptest.NewRecorder()
	cExpJSON, _ := gin.CreateTestContext(wExpJSON)
	cExpJSON.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/evidence/export?range=24h&format=json&include_peers=false", nil)
	cExpJSON.Set("role", common.RoleRootUser)
	ExportRequestGuardEvidence(cExpJSON)
	require.Equal(t, http.StatusOK, wExpJSON.Code)
	assert.Contains(t, wExpJSON.Body.String(), `"success":true`)

	wExpJSONL := httptest.NewRecorder()
	cExpJSONL, _ := gin.CreateTestContext(wExpJSONL)
	cExpJSONL.Request = httptest.NewRequest(http.MethodGet, "/api/request_guard/evidence/export?range=24h&format=jsonl&include_peers=false", nil)
	cExpJSONL.Set("role", common.RoleRootUser)
	ExportRequestGuardEvidence(cExpJSONL)
	require.Equal(t, http.StatusOK, wExpJSONL.Code)
	assert.Contains(t, wExpJSONL.Header().Get("Content-Type"), "application/x-ndjson")

	// 12. 内部 Peer 接口 HMAC 签名校验（未签名 401，签名合法 200）
	prevSecret := common.SessionSecret
	common.SessionSecret = "test-controller-peer-secret-123456"
	t.Cleanup(func() { common.SessionSecret = prevSecret })

	peerRouter := gin.New()
	peerGroup := peerRouter.Group("/api/internal/request_guard/evidence")
	peerGroup.Use(func(c *gin.Context) {
		if err := service.VerifyRequestGuardPeerSignature(c.Request, time.Now()); err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "message": err.Error()})
			return
		}
		c.Next()
	})
	peerGroup.GET("/export", ExportRequestGuardPeerEvidence)
	peerGroup.GET("/by_request/:request_id", GetRequestGuardPeerEvidenceByRequest)

	wPeerDeny := httptest.NewRecorder()
	rPeerDeny := httptest.NewRequest(http.MethodGet, "/api/internal/request_guard/evidence/export", nil)
	peerRouter.ServeHTTP(wPeerDeny, rPeerDeny)
	assert.Equal(t, http.StatusUnauthorized, wPeerDeny.Code)

	wPeerOK := httptest.NewRecorder()
	rPeerOK := httptest.NewRequest(http.MethodGet, "/api/internal/request_guard/evidence/export", nil)
	require.NoError(t, service.SignRequestGuardPeerRequest(rPeerOK, time.Now()))
	peerRouter.ServeHTTP(wPeerOK, rPeerOK)
	assert.Equal(t, http.StatusOK, wPeerOK.Code)
	assert.Contains(t, wPeerOK.Body.String(), `"success":true`)

	wPeerByReq := httptest.NewRecorder()
	rPeerByReq := httptest.NewRequest(http.MethodGet, "/api/internal/request_guard/evidence/by_request/req-block-1", nil)
	require.NoError(t, service.SignRequestGuardPeerRequest(rPeerByReq, time.Now()))
	peerRouter.ServeHTTP(wPeerByReq, rPeerByReq)
	assert.Equal(t, http.StatusOK, wPeerByReq.Code)
	assert.Contains(t, wPeerByReq.Body.String(), `"success":true`)
}
