package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestGuardMiddlewareBeforeDistribution(t *testing.T) {
	srv := miniredis.RunT(t)
	prevRDB, prevEnabled := common.RDB, common.RedisEnabled
	client := redis.NewClient(&redis.Options{Addr: srv.Addr()})
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = prevRDB, prevEnabled
		_ = client.Close()
	})

	cfg := operation_setting.DefaultRequestGuardConfig()
	cfg.BlacklistKeywords = []string{"forbidden-poison-phrase"}
	cfg.BlacklistUserIDs = []int{888}
	cfg.MaxInspectBodyBytes = 1024
	_, err := operation_setting.SetRequestGuardConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = operation_setting.SetRequestGuardConfig(operation_setting.DefaultRequestGuardConfig())
	})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	var downstreamCalls int
	router.Use(BodyStorageCleanup(), func(c *gin.Context) {
		uid := 100
		if c.GetHeader("X-Test-Uid") == "888" {
			uid = 888
		}
		c.Set("id", uid)
		c.Set("token_id", 200)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		c.Set(common.RequestIdKey, "req-guard-mw")
		c.Next()
	}, RequestGuard())
	router.POST("/*path", func(c *gin.Context) {
		downstreamCalls++
		// 按真实链路顺序：先 Distribute(getModelRequest) 再由 Relay 读取 c.Request.Body
		modelReq, _, modelErr := getModelRequest(c)
		require.NoError(t, modelErr)
		assert.NotEmpty(t, modelReq.Model)
		body, readErr := io.ReadAll(c.Request.Body)
		require.NoError(t, readErr)
		res := service.GetRequestGuardResult(c)
		require.NotNil(t, res)
		c.Data(http.StatusOK, "application/json", body)
	})

	post := func(path, body, uid string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if uid != "" {
			req.Header.Set("X-Test-Uid", uid)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	// 1. 黑名单关键词命中 Claude 入口：返回 Claude 错误格式 403，不进入下游
	w1 := post("/v1/messages", `{"model":"claude-opus-5-5","messages":[{"role":"user","content":"this has forbidden-poison-phrase"}]}`, "")
	require.Equal(t, http.StatusForbidden, w1.Code)
	assert.Zero(t, downstreamCalls)
	assert.Contains(t, w1.Body.String(), `"type":"error"`)
	assert.Contains(t, w1.Body.String(), `"permission_error"`)
	assert.Contains(t, w1.Body.String(), "req-guard-mw")

	// 2. 黑名单关键词命中 OpenAI 入口：返回 OpenAI 错误格式 403，不进入下游
	w2 := post("/v1/chat/completions", `{"model":"claude-opus-5-5","messages":[{"role":"user","content":"this has forbidden-poison-phrase"}]}`, "")
	require.Equal(t, http.StatusForbidden, w2.Code)
	assert.Zero(t, downstreamCalls)
	assert.Contains(t, w2.Body.String(), `"request_guard_blocked"`)

	// 3. 正常请求放行，且 Body 完整回放给下游
	cleanBody := `{"model":"claude-sonnet-4-6","stream":true,"messages":[{"role":"user","content":"hello world"}]}`
	w3 := post("/v1/messages", cleanBody, "")
	require.Equal(t, http.StatusOK, w3.Code)
	assert.Equal(t, 1, downstreamCalls)
	assert.Equal(t, cleanBody, w3.Body.String())

	// 4. 超过 MaxInspectBodyBytes 的请求跳过正文关键词检查，但仍执行黑名单用户拦截
	hugeClean := `{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"` + strings.Repeat("a", 1500) + ` forbidden-poison-phrase"}]}`
	w4 := post("/v1/messages", hugeClean, "")
	require.Equal(t, http.StatusOK, w4.Code)
	assert.Equal(t, 2, downstreamCalls)

	w5 := post("/v1/messages", hugeClean, "888")
	require.Equal(t, http.StatusForbidden, w5.Code)
	assert.Equal(t, 2, downstreamCalls)
}

func TestRiskRoutingHomeDetourAndUnbilledRejection(t *testing.T) {
	setupPreRelayErrorLogTest(t)
	require.NoError(t, i18n.Init())
	sqlDB, err := model.DB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.RequestGuardEvent{}))
	const group = "risk-routing-test"
	const name = "claude-test"
	for _, id := range []int{74, 80} {
		require.NoError(t, model.DB.Create(&model.Channel{Id: id, Group: group, Models: name, Status: common.ChannelStatusEnabled, Key: "test-channel-key"}).Error)
		require.NoError(t, model.DB.Create(&model.Ability{Group: group, Model: name, ChannelId: id, Enabled: true}).Error)
	}
	prevCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	model.InitChannelCache()
	cascade := operation_setting.GetCascadeSetting()
	routing := operation_setting.GetCascadeClientRoutingSetting()
	affinity := operation_setting.GetChannelAffinitySetting()
	oldCascade, oldRouting, oldAffinity := *cascade, *routing, *affinity
	oldGuard := operation_setting.GetRequestGuardConfig().Config
	t.Cleanup(func() {
		service.WaitRequestGuardAsyncForTest()
		*cascade, *routing, *affinity = oldCascade, oldRouting, oldAffinity
		_, _ = operation_setting.SetRequestGuardConfig(oldGuard)
		common.MemoryCacheEnabled = prevCache
		_ = sqlDB.Close()
	})
	_, err = operation_setting.SetRequestGuardConfig(operation_setting.DefaultRequestGuardConfig())
	require.NoError(t, err)
	cascade.Enabled = true
	cascade.ClientRoutingMode = "enforce"
	cascade.ClientRoutingFallbackOnEmpty = true
	affinity.Enabled = true
	affinity.HomeMode = true
	policy := operation_setting.ChannelClientRoutingPolicy{Mode: "enforce", BlockedRiskTags: []string{"risk_shape"}}
	routing.ChannelPolicies = map[int]operation_setting.ChannelClientRoutingPolicy{74: policy}
	routing.GroupChannelPolicies = nil
	router := gin.New()
	var pinned bool
	var served []int
	var admin map[string]any
	router.POST("/v1/messages", RouteTag("relay"), BodyStorageCleanup(), func(c *gin.Context) {
		if pinned {
			common.SetContextKey(c, constant.ContextKeyTokenSpecificChannelId, "74")
		}
		c.Set("id", 419)
		c.Set("token_id", 3101)
		c.Set(common.RequestIdKey, common.GetUUID())
		common.SetContextKey(c, constant.ContextKeyUserGroupBlocks, dto.UserGroupBlocks{})
		common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	}, RequestGuard(), ClientProfile(), Distribute(), func(c *gin.Context) {
		served = append(served, c.GetInt("channel_id"))
		admin = map[string]any{}
		service.AppendChannelAffinityAdminInfo(c, admin)
		service.AppendClientRoutingAdminInfo(c, admin)
		c.Status(200)
	})
	post := func(stream string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{"model":"claude-test","stream":`+stream+`,"messages":[{"role":"user","content":"private-prompt"}]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer private-api-key")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		service.WaitRequestGuardAsyncForTest()
		return w
	}
	require.Equal(t, 200, post("true").Code)
	require.Equal(t, []int{74}, served)
	rpm := model.GetChannelRpm(group, 74)
	require.Equal(t, 200, post("false").Code)
	require.Equal(t, []int{74, 80}, served)
	assert.Equal(t, rpm, model.GetChannelRpm(group, 74))
	require.Contains(t, admin, "channel_affinity")
	assert.Equal(t, "risk_guard_detour", admin["channel_affinity"].(map[string]any)["detour_reason"])
	assert.Equal(t, []string{"risk_shape"}, admin["client_routing"].(map[string]any)["matched_risk_tags"])
	routing.ChannelPolicies = map[int]operation_setting.ChannelClientRoutingPolicy{74: policy, 80: policy}
	blocked := post("false")
	require.Equal(t, 403, blocked.Code, blocked.Body.String())
	assert.Contains(t, blocked.Body.String(), "risk_guard_detour")
	assert.Equal(t, rpm, model.GetChannelRpm(group, 74))
	logs := errorLogs(t)
	require.Len(t, logs, 1)
	assert.Zero(t, logs[0].Quota)
	assert.Zero(t, logs[0].ChannelId)
	assert.Contains(t, logs[0].Other, `"matched_risk_tags":["risk_shape"]`)
	samples := service.GetClientRoutingStats(service.ClientRoutingStatsQuery{Group: group, OnlyDetour: true}).Samples
	require.NotEmpty(t, samples)
	assert.Zero(t, samples[0].FinalChannelID)
	assert.Equal(t, "risk_guard_detour", samples[0].DetourReason)
	assert.Equal(t, []string{"risk_shape"}, samples[0].MatchedRiskTags)
	raw, err := common.Marshal([]any{admin, samples, logs})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "private-prompt")
	assert.NotContains(t, string(raw), "private-api-key")
	require.Equal(t, 200, post("true").Code)
	assert.Equal(t, []int{74, 80, 74}, served)
	pinned = true
	require.Equal(t, http.StatusForbidden, post("false").Code)
	assert.Len(t, served, 3)
	pinned = false
	cascade.ClientRoutingMode = "shadow"
	require.Equal(t, http.StatusOK, post("false").Code)
	require.Equal(t, []int{74, 80, 74, 74}, served)
	shadow := admin["client_routing"].(map[string]any)
	assert.Equal(t, false, shadow["detour"])
	assert.Equal(t, []int{74}, shadow["would_skip_channels"])
	assert.Equal(t, []string{"risk_shape"}, shadow["matched_risk_tags"])

}
