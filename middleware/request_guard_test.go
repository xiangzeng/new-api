package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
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
