package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAntiDistillBeforeDistribution(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, suffix := range []string{"ENABLED", "MODE", "RPM", "MAX_INPUT_TOKENS", "EXEMPT_USER_IDS", "EXEMPT_TOKEN_IDS"} {
		t.Setenv("ANTI_DISTILL_"+suffix, "")
	}
	srv := miniredis.RunT(t)
	prev, enabled := common.RDB, common.RedisEnabled
	client := redis.NewClient(&redis.Options{Addr: srv.Addr()})
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = prev, enabled; _ = client.Close() })
	// 模拟已有事件，避免启动异步落库或推送。
	require.NoError(t, srv.Set("anti_distill:{89}:event", "1"))

	router := gin.New()
	router.Use(BodyStorageCleanup(), func(c *gin.Context) {
		c.Set("id", 89)
		c.Set("token_id", 88)
		c.Set(common.RequestIdKey, "req-123")
		c.Next()
	}, AntiDistill())
	var calls int
	router.POST("/*path", func(c *gin.Context) {
		calls++
		body, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		if calls <= 50 {
			// 下游即使先读取过原始 body，分发仍可复用缓存并重置读取位置。
			modelRequest, _, err := getModelRequest(c)
			require.NoError(t, err)
			assert.Equal(t, "m", modelRequest.Model)
			replayed, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)
			assert.Equal(t, body, replayed)
		}
		c.Data(http.StatusOK, "application/json", body)
	})
	post := func(path, body string, unknownLength bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if unknownLength {
			req.ContentLength = -1
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	const chat = `{"model":"m","messages":[{"role":"user","content":"hello"}]}`
	const responses = `{"model":"m","input":"hello"}`
	for range 50 {
		w := post("/v1/chat/completions", chat, false)
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, chat, w.Body.String())
	}
	require.Equal(t, 50, calls)

	var logs strings.Builder
	common.LogWriterMu.Lock()
	previous := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logs
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previous
		common.LogWriterMu.Unlock()
	})
	boundary := chat + strings.Repeat(" ", (64<<10)-len(chat))
	for _, tc := range []struct{ path, body string }{
		{"/v1/chat/completions", chat},
		{"/v1/messages", chat},
		{"/v1/responses", responses},
		{"/v1/chat/completions", boundary},
	} {
		w := post(tc.path, tc.body, false)
		require.Equal(t, http.StatusForbidden, w.Code, tc.path)
		require.Equal(t, 50, calls, "403 must stop before distribution")
		var response struct {
			Type  string                               `json:"type"`
			Error struct{ Type, Code, Message string } `json:"error"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
		assert.Contains(t, response.Error.Message, "疑似模型蒸馏")
		assert.Contains(t, response.Error.Message, "suspected model distillation")
		assert.Contains(t, response.Error.Message, "request id: req-123")
		if tc.path == "/v1/messages" {
			assert.Equal(t, "error", response.Type)
			assert.Equal(t, "permission_error", response.Error.Type)
		} else {
			assert.Equal(t, "anti_distill", response.Error.Code)
			assert.Empty(t, response.Type)
		}
	}
	assert.Equal(t, 1, strings.Count(logs.String(), `"rule":"anti_distill"`))
	assert.Contains(t, logs.String(), `"count":51`)

	for _, tc := range []struct {
		path, body    string
		unknownLength bool
	}{
		{"/v1/chat/completions", boundary + " ", false},
		{"/v1/messages", boundary + " ", true},
		{"/v1/messages", `{"model":"m","messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"tool_result"}]}]}`, false},
		{"/v1/responses", `{"model":"m","input":"hello","stream":true}`, false},
		{"/v1/responses", `{"input":"truncated"`, true},
		{"/v1/completions", chat, false},
		{"/v1/responses/compact", responses, false},
	} {
		w := post(tc.path, tc.body, tc.unknownLength)
		require.Equal(t, http.StatusOK, w.Code, tc.path)
		assert.Equal(t, tc.body, w.Body.String())
	}
	assert.EqualValues(t, 54, client.ZCard(t.Context(), "anti_distill:{89}:rpm").Val())
}
