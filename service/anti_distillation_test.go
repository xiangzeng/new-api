package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/usageanomaly"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAntiDistillProfile(t *testing.T) {
	cn := strings.Repeat("汉", 1024)
	en := strings.Repeat("x", 4096)
	for _, tc := range []struct {
		name   string
		format types.RelayFormat
		body   string
		match  bool
	}{
		{"chat", types.RelayFormatOpenAI, `{"messages":[{"role":"system","content":"translate"},{"role":"user","content":"hi"}],"tools":[]}`, true},
		{"claude", types.RelayFormatClaude, `{"system":[{"type":"text","text":"help"}],"messages":[{"role":"user","content":[{"type":"text","text":"问题"}]}],"tools":[]}`, true},
		{"responses text", types.RelayFormatOpenAIResponses, `{"input":"short","instructions":"test","tools":[ ]}`, true},
		{"responses array", types.RelayFormatOpenAIResponses, `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`, true},
		{"stream", types.RelayFormatOpenAI, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`, false},
		{"claude stream", types.RelayFormatClaude, `{"stream":true,"messages":[{"role":"user","content":"hi"}]}`, false},
		{"responses stream", types.RelayFormatOpenAIResponses, `{"stream":true,"input":"hi"}`, false},
		{"history", types.RelayFormatOpenAI, `{"messages":[{"role":"assistant","content":"ok"},{"role":"user","content":"hi"}]}`, false},
		{"two users", types.RelayFormatClaude, `{"messages":[{"role":"user","content":"a"},{"role":"user","content":"b"}]}`, false},
		{"no user", types.RelayFormatOpenAI, `{"messages":[{"role":"system","content":"x"}]}`, false},
		{"tools", types.RelayFormatOpenAI, `{"tools":[{"type":"function"}],"messages":[{"role":"user","content":"hi"}]}`, false},
		{"Claude Code", types.RelayFormatClaude, `{"system":"Claude Code","tools":[{"name":"Read"}],"messages":[{"role":"user","content":"hi"}]}`, false},
		{"tool result", types.RelayFormatClaude, `{"messages":[{"role":"user","content":[{"type":"text","text":"a"},{"type":"tool_result","content":"ok"}]}]}`, false},
		{"mixed image", types.RelayFormatOpenAI, `{"messages":[{"role":"user","content":[{"type":"text","text":"hi"},{"type":"image_url","image_url":"x"}]}]}`, false},
		{"tool calls", types.RelayFormatOpenAI, `{"messages":[{"role":"user","content":"hi","tool_calls":[{}]}]}`, false},
		{"legacy functions", types.RelayFormatOpenAI, `{"messages":[{"role":"user","content":"hi"}],"functions":[{}]}`, false},
		{"responses tools", types.RelayFormatOpenAIResponses, `{"input":"a","tools":[{"type":"function"}]}`, false},
		{"responses history", types.RelayFormatOpenAIResponses, `{"input":"a","previous_response_id":"prev"}`, false},
		{"responses conversation", types.RelayFormatOpenAIResponses, `{"input":"a","conversation":"conv"}`, false},
		{"responses function output", types.RelayFormatOpenAIResponses, `{"input":[{"role":"user","content":"hi"},{"type":"function_call_output","output":"ok"}]}`, false},
		{"image unknown cost", types.RelayFormatOpenAIResponses, `{"input":[{"role":"user","content":[{"type":"input_image","image_url":"image"}]}]}`, false},
		{"empty", types.RelayFormatOpenAIResponses, `{"input":""}`, false},
		{"Chinese boundary", types.RelayFormatClaude, `{"messages":[{"role":"user","content":"` + cn + `"}]}`, true},
		{"Chinese plus system", types.RelayFormatClaude, `{"system":"a","messages":[{"role":"user","content":"` + cn + `"}]}`, false},
		{"ASCII boundary", types.RelayFormatOpenAIResponses, `{"input":"` + en + `"}`, true},
		{"ASCII plus instructions", types.RelayFormatOpenAIResponses, `{"instructions":"a","input":"` + en + `"}`, false},
		{"chat over limit", types.RelayFormatOpenAI, `{"messages":[{"role":"user","content":"` + en + `a"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := distillProfile(tc.format, []byte(tc.body), 1024)
			assert.Equal(t, tc.match, ok)
		})
	}
}

func distillFixture(t *testing.T) (*miniredis.Miniredis, *gin.Context, antiDistillConfig) {
	t.Helper()
	require.NoError(t, i18n.Init())
	for _, suffix := range []string{"ENABLED", "MODE", "RPM", "MAX_INPUT_TOKENS", "EXEMPT_USER_IDS", "EXEMPT_TOKEN_IDS"} {
		t.Setenv("ANTI_DISTILL_"+suffix, "")
	}
	srv := miniredis.RunT(t)
	prev, enabled := common.RDB, common.RedisEnabled
	client := redis.NewClient(&redis.Options{Addr: srv.Addr(), MaxRetries: -1})
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = prev, enabled; _ = client.Close() })
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Set("id", 89)
	c.Set("token_id", 88)
	return srv, c, loadAntiDistillConfig()
}

func TestAntiDistillRollingUserWindow(t *testing.T) {
	srv, c, cfg := distillFixture(t)
	start := time.Date(2026, 12, 14, 15, 0, 59, 0, time.UTC)
	srv.SetTime(start)
	req := []byte(`{"model":"m","input":"hi"}`)
	var events []usageanomaly.Finding
	record := func(f usageanomaly.Finding) { events = append(events, f) }
	for n := 1; n <= 50; n++ {
		if n == 26 {
			c.Set("token_id", 99)
			srv.SetTime(start.Add(2 * time.Second))
		}
		require.Nil(t, cfg.check(c, types.RelayFormatOpenAIResponses, req, record))
	}
	assert.Empty(t, events)
	c.Set("id", 90)
	require.Nil(t, cfg.check(c, types.RelayFormatOpenAIResponses, req, record))
	c.Set("id", 89)
	stream := []byte(`{"model":"m","input":"hi","stream":true}`)
	require.Nil(t, cfg.check(c, types.RelayFormatOpenAIResponses, stream, record))
	err := cfg.check(c, types.RelayFormatOpenAIResponses, req, record)
	require.NotNil(t, err)
	assert.Equal(t, 403, err.StatusCode)
	assert.True(t, types.IsSkipRetryError(err))
	require.Len(t, events, 1)
	assert.Equal(t, int64(51), events[0].Evidence["count"])
	assert.Equal(t, 99, events[0].Evidence["token_id"])
	assert.Equal(t, "reject", events[0].Evidence["action"])
	srv.SetTime(start.Add(60*time.Second - time.Millisecond))
	require.NotNil(t, cfg.check(c, types.RelayFormatOpenAIResponses, req, record))
	assert.Len(t, events, 1)
	srv.SetTime(start.Add(60 * time.Second))
	require.Nil(t, cfg.check(c, types.RelayFormatOpenAIResponses, req, record))
}

func TestAntiDistillRejectionMessage(t *testing.T) {
	_, c, cfg := distillFixture(t)
	cfg.rpm = 1
	c.Set(common.RequestIdKey, "req-123")
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	record := func(usageanomaly.Finding) {}
	require.Nil(t, cfg.check(c, types.RelayFormatOpenAI, body, record))
	for _, tc := range []struct {
		format                        types.RelayFormat
		tokenGroup, userGroup, zh, en string
	}{
		{types.RelayFormatOpenAI, "batch", "default", "当前分组「batch」不支持蒸馏请求", `not supported in group "batch"`},
		{types.RelayFormatClaude, "", "default", "当前分组「default」不支持蒸馏请求", `not supported in group "default"`},
		{types.RelayFormatOpenAI, "", "", "当前分组不支持蒸馏请求", "not supported in this group"},
		{types.RelayFormatClaude, "", "", "当前分组不支持蒸馏请求", "not supported in this group"},
	} {
		common.SetContextKey(c, constant.ContextKeyTokenGroup, tc.tokenGroup)
		common.SetContextKey(c, constant.ContextKeyUserGroup, tc.userGroup)
		err := cfg.check(c, tc.format, body, record)
		require.NotNil(t, err)
		assert.Equal(t, http.StatusForbidden, err.StatusCode)
		var msg string
		if tc.format == types.RelayFormatClaude {
			e := err.ToClaudeError()
			assert.Equal(t, "permission_error", e.Type)
			msg = e.Message
		} else {
			e := err.ToOpenAIError()
			assert.Equal(t, "distillation_rejected", e.Type)
			assert.Equal(t, "distillation_not_allowed", e.Code)
			msg = e.Message
		}
		assert.True(t, strings.HasPrefix(msg, "[反蒸馏拦截] "+tc.zh), msg)
		assert.Contains(t, msg, tc.en)
		assert.Contains(t, msg, "not billed")
		assert.True(t, strings.HasSuffix(msg, " (request id: req-123)"), msg)
		for _, detail := range []string{"单轮", "非流式", "无工具", "single-turn", "non-streaming", "50", "60", "1024"} {
			assert.NotContains(t, msg, detail)
		}
	}
}

func TestAntiDistillUserLogCooldown(t *testing.T) {
	srv, c, cfg := distillFixture(t)
	cfg.rpm = 1
	start := time.Now()
	srv.SetTime(start)
	req := []byte(`{"model":"m","input":"hi"}`)
	events := 0
	check := func() *types.NewAPIError {
		return cfg.check(c, types.RelayFormatOpenAIResponses, req, func(usageanomaly.Finding) { events++ })
	}
	const logKey = "anti_distill:{89}:log"
	require.Nil(t, check())
	assert.False(t, srv.Exists(logKey))
	require.NotNil(t, check())
	assert.Equal(t, time.Minute, srv.TTL(logKey))
	srv.FastForward(59 * time.Second)
	srv.SetTime(start.Add(59 * time.Second))
	c.Set("token_id", 99)
	require.NotNil(t, check())
	assert.Equal(t, time.Second, srv.TTL(logKey))
	srv.FastForward(time.Second)
	srv.SetTime(start.Add(time.Minute))
	require.NotNil(t, check())
	assert.Equal(t, time.Minute, srv.TTL(logKey))
	assert.Equal(t, 1, events)
	c.Set("id", 90)
	require.Nil(t, check())
	require.NotNil(t, check())
	assert.Equal(t, time.Minute, srv.TTL("anti_distill:{90}:log"))
}

func TestAntiDistillOffAndExempt(t *testing.T) {
	for _, tc := range []struct{ env, value string }{
		{"MODE", "off"}, {"ENABLED", "false"}, {"EXEMPT_USER_IDS", "4, 89"}, {"EXEMPT_TOKEN_IDS", "88,99"},
	} {
		t.Run(tc.env, func(t *testing.T) {
			srv, c, _ := distillFixture(t)
			t.Setenv("ANTI_DISTILL_"+tc.env, tc.value)
			t.Setenv("ANTI_DISTILL_RPM", "1")
			cfg := loadAntiDistillConfig()
			for range 2 {
				require.Nil(t, cfg.check(c, types.RelayFormatOpenAIResponses, []byte(`{"model":"m","input":"hi"}`), nil))
			}
			assert.Empty(t, srv.Keys())
		})
	}
}

func distillTelegramFixture(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	telegram := httptest.NewServer(handler)
	t.Cleanup(telegram.Close)
	oldAPI, oldNode, oldMaster := usageAnomalyTelegramAPI, common.NodeName, common.IsMasterNode
	usageAnomalyTelegramAPI, common.NodeName, common.IsMasterNode = telegram.URL, "us-test", false
	t.Cleanup(func() { usageAnomalyTelegramAPI, common.NodeName, common.IsMasterNode = oldAPI, oldNode, oldMaster })
	t.Setenv("USAGE_ANOMALY_TG_BOT_TOKEN", "test-token")
	t.Setenv("USAGE_ANOMALY_TG_CHAT_ID", "42")
	t.Setenv("USAGE_ANOMALY_ENABLED", "false")
	t.Setenv("USAGE_ANOMALY_NOTIFY_MIN_SEVERITY", "critical")
	truncate(t)
	seedUser(t, 89, 500)
	require.NoError(t, model.DB.AutoMigrate(&model.UsageAnomalyEvent{}))
	t.Cleanup(func() { model.DB.Exec("DELETE FROM usage_anomaly_events") })
}

func TestAntiDistillObserveAndCrossNodeDedup(t *testing.T) {
	srv, c, _ := distillFixture(t)
	t.Setenv("ANTI_DISTILL_MODE", "observe")
	t.Setenv("ANTI_DISTILL_RPM", "1")
	fake := &fakeTelegram{}
	distillTelegramFixture(t, fake.handler)
	cfg := loadAntiDistillConfig()
	req := []byte(`{"model":"m","input":"private input"}`)
	mon := usageAnomalyMonitor{cfg: usageAnomalyBaseConfig()}
	calls := 0
	record := func(f usageanomaly.Finding) {
		calls++
		assert.Equal(t, "observe", f.Evidence["action"])
		require.NoError(t, mon.persistAndNotify(time.Now(), []usageanomaly.Finding{f}))
		// 另一节点同时告警，去重键不同也不得重复落库。
		f.DedupeKey += "-other"
		f.Evidence["node"] = "hk-test"
		require.NoError(t, mon.persistAndNotify(time.Now(), []usageanomaly.Finding{f}))
	}
	for range 3 {
		require.Nil(t, cfg.check(c, types.RelayFormatOpenAIResponses, req, record))
	}
	assert.Equal(t, 1, calls)
	var rows []model.UsageAnomalyEvent
	require.NoError(t, model.DB.Where("user_id = ? AND rule = ?", 89, "anti_distill").Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.NotContains(t, rows[0].Evidence, "private input")
	assert.Contains(t, rows[0].Evidence, `"count":2`)
	assert.Equal(t, model.UsageAnomalyNotifySent, rows[0].NotifyStatus)
	require.Len(t, fake.messages(), 1, "实时事件即使首次空表也应发送，跨节点只发一条")
	assert.Contains(t, fake.messages()[0], "仅观测")
	require.NoError(t, model.DB.Model(&rows[0]).Updates(map[string]any{"created_at": time.Now().Unix() - 601, "dedupe_key": "old-event"}).Error)
	srv.FastForward(10 * time.Minute)
	for range 2 {
		require.Nil(t, cfg.check(c, types.RelayFormatOpenAIResponses, req, record))
	}
	assert.Equal(t, 2, calls)
	require.Len(t, fake.messages(), 2)
	assert.Contains(t, fake.messages()[0], "蒸馏式请求超限")
	assert.NotContains(t, fake.messages()[0], "private input")
}

func TestAntiDistillImmediateTelegramDoesNotBlockRejection(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		httpStatus, notifyStatus int
	}{
		{"sent", http.StatusOK, model.UsageAnomalyNotifySent},
		{"failed", http.StatusBadGateway, model.UsageAnomalyNotifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, c, cfg := distillFixture(t)
			cfg.rpm = 1
			c.Set("username", "test_user")
			c.Set("token_key", "private-key")
			arrived := make(chan string, 1)
			release := make(chan struct{})
			distillTelegramFixture(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "42", r.PostFormValue("chat_id"))
				arrived <- r.PostFormValue("text")
				<-release
				w.WriteHeader(tc.httpStatus)
			})
			req := []byte(`{"model":"test-model","input":"private input"}`)
			require.Nil(t, cfg.check(c, types.RelayFormatOpenAIResponses, req, enqueueDistillFinding))
			// 让本机 Telegram 暂不响应，验证请求已独立返回 403。
			result := make(chan *types.NewAPIError, 1)
			go func() { result <- cfg.check(c, types.RelayFormatOpenAIResponses, req, enqueueDistillFinding) }()
			var msg string
			func() {
				defer close(release)
				select {
				case err := <-result:
					require.NotNil(t, err)
					assert.Equal(t, http.StatusForbidden, err.StatusCode)
				case <-time.After(3 * time.Second):
					t.Fatal("403 waited for Telegram")
				}
				select {
				case msg = <-arrived:
				case <-time.After(3 * time.Second):
					t.Fatal("no immediate notification")
				}
			}()
			for _, field := range []string{"已拒绝", "test_user (#89)", "令牌：#88", "模型：test-model", "协议：openai_responses", "2/1 RPM", "节点：us-test", "时间：", "+08:00"} {
				assert.Contains(t, msg, field)
			}
			assert.NotContains(t, msg, "private input")
			assert.NotContains(t, msg, "private-key")
			assert.NotContains(t, msg, "test-token")
			require.Eventually(t, func() bool {
				var ev model.UsageAnomalyEvent
				return model.DB.Where("user_id = ? AND rule = ?", 89, "anti_distill").First(&ev).Error == nil && ev.NotifyStatus == tc.notifyStatus
			}, 3*time.Second, 10*time.Millisecond)
		})
	}
}

func TestAntiDistillRedisFailOpen(t *testing.T) {
	srv, c, cfg := distillFixture(t)
	cfg.rpm = 1
	req := []byte(`{"model":"m","input":"hi"}`)
	require.Nil(t, cfg.check(c, types.RelayFormatOpenAIResponses, req, nil))
	srv.SetError("ERR unavailable")
	require.Nil(t, cfg.check(c, types.RelayFormatOpenAIResponses, req, nil))
	common.RedisEnabled = false
	require.Nil(t, cfg.check(c, types.RelayFormatOpenAIResponses, req, nil))
}
