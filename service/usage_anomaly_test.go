package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/usageanomaly"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeTelegram struct {
	mu   sync.Mutex
	sent []string
}

func (f *fakeTelegram) handler(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	f.sent = append(f.sent, r.PostForm.Get("text"))
	f.mu.Unlock()
	_, _ = w.Write([]byte(`{"ok":true}`))
}

func (f *fakeTelegram) messages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent...)
}

// 端到端：读 quota_data → 检测 → 落库去重 → 推送。首轮静默；之后只有「用量异常 + 换人迹象」才推，
// 老客户用老 Key 多花只记 info 不推；重复不推。
func TestUsageAnomalyMonitorPersistsAndNotifiesOnce(t *testing.T) {
	truncate(t)
	require.NoError(t, model.DB.AutoMigrate(&model.QuotaData{}, &model.UsageAnomalyEvent{}))
	t.Cleanup(func() {
		model.DB.Exec("DELETE FROM quota_data")
		model.DB.Exec("DELETE FROM usage_anomaly_events")
	})

	fake := &fakeTelegram{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(srv.Close)
	prevAPI := usageAnomalyTelegramAPI
	usageAnomalyTelegramAPI = srv.URL
	t.Cleanup(func() { usageAnomalyTelegramAPI = prevAPI })
	t.Setenv("USAGE_ANOMALY_TG_BOT_TOKEN", "test-token")
	t.Setenv("USAGE_ANOMALY_TG_CHAT_ID", "42")
	t.Setenv("USAGE_ANOMALY_TG_MENTION", "@owner")

	require.NoError(t, model.DB.Create(&model.User{Id: 5, Username: "victim", Password: "x12345678", Role: 1, Status: 1, AffCode: "ua-5"}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 6, Username: "other", Password: "x12345678", Role: 1, Status: 1, AffCode: "ua-6"}).Error)

	cfg := usageanomaly.DefaultConfig()
	day := time.Date(2026, 11, 10, 0, 0, 0, 0, cfg.Location)
	var rows []model.QuotaData
	for d := 1; d <= cfg.BaselineDays; d++ {
		for h := 10; h < 18; h++ {
			at := day.AddDate(0, 0, -d).Add(time.Duration(h) * time.Hour).Unix()
			rows = append(rows,
				model.QuotaData{UserID: 5, Username: "victim", ModelName: "claude-opus-4-6", TokenID: 50, CreatedAt: at, Quota: 5 * 500000, Count: 10},
				model.QuotaData{UserID: 6, Username: "other", ModelName: "claude-sonnet-4-6", TokenID: 60, CreatedAt: at, Quota: 5 * 500000, Count: 10})
		}
	}
	require.NoError(t, model.DB.CreateInBatches(rows, 200).Error)

	// 首轮（表为空）：上线前已经发生的异常只落库不推送
	m := &usageAnomalyMonitor{cfg: cfg}
	yesterdayAttack := model.QuotaData{UserID: 6, Username: "other", ModelName: "claude-haiku-4-5", TokenID: 60, CreatedAt: day.Add(2 * time.Hour).Unix(), Quota: 200 * 500000, Count: 10}
	require.NoError(t, model.DB.Create(&yesterdayAttack).Error)
	require.NoError(t, m.run(day.Add(2*time.Hour+30*time.Minute)))
	assert.Empty(t, fake.messages())
	n, err := model.CountUsageAnomalyEvents()
	require.NoError(t, err)
	require.Positive(t, n)

	// 凌晨：victim 被人用新 Key 刷了 $3600；other 用自己的老 Key 多花了 $3600（中转站的正常业务）
	for h := 3; h <= 5; h++ {
		at := day.Add(time.Duration(h) * time.Hour).Unix()
		require.NoError(t, model.DB.Create(&model.QuotaData{UserID: 5, Username: "victim", ModelName: "claude-sonnet-4-6", TokenID: 99,
			CreatedAt: at, Quota: 1200 * 500000, Count: 50}).Error)
		require.NoError(t, model.DB.Create(&model.QuotaData{UserID: 6, Username: "other", ModelName: "claude-sonnet-4-6", TokenID: 60,
			CreatedAt: at, Quota: 1200 * 500000, Count: 50}).Error)
	}
	now := day.Add(5*time.Hour + 30*time.Minute)
	require.NoError(t, m.run(now))
	msgs := fake.messages()
	require.Len(t, msgs, 1, "只推 victim 一条")
	joined := strings.Join(msgs, "\n")
	assert.Contains(t, joined, "victim")
	assert.NotContains(t, joined, "other")
	assert.Contains(t, joined, "疑似盗用")
	assert.Contains(t, joined, "基线期没用过的 Key")
	assert.Contains(t, joined, "@owner")
	assert.NotContains(t, joined, "test-token")

	// 同一时刻再跑一轮：去重，不再推送
	require.NoError(t, m.run(now.Add(10*time.Minute)))
	assert.Len(t, fake.messages(), len(msgs))

	var sent int64
	require.NoError(t, model.DB.Model(&model.UsageAnomalyEvent{}).Where("user_id = ? AND notify_status = ?", 5, model.UsageAnomalyNotifySent).Count(&sent).Error)
	assert.Positive(t, sent)
	var otherSpike model.UsageAnomalyEvent
	require.NoError(t, model.DB.Where("user_id = ? AND rule = ?", 6, "daily_spike").First(&otherSpike).Error)
	assert.Equal(t, "info", otherSpike.Severity)
	assert.Equal(t, model.UsageAnomalyNotifySkipped, otherSpike.NotifyStatus)
}
