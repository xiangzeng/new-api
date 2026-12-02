package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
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

// 改监测规则一定推送（哪怕最低推送级别调成了 critical）；
// 往回扫时才第一次扫到的旧审计记录只补记、不推送。
func TestUsageAnomalyConfigChangeAlwaysPushed(t *testing.T) {
	truncate(t)
	require.NoError(t, model.DB.AutoMigrate(&model.QuotaData{}, &model.UsageAnomalyEvent{}, &model.Option{}))
	t.Cleanup(func() {
		model.DB.Exec("DELETE FROM usage_anomaly_events")
		model.DB.Exec("DELETE FROM options")
	})
	common.OptionMapRWMutex.Lock()
	previousOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = previousOptions
		common.OptionMapRWMutex.Unlock()
	})

	fake := &fakeTelegram{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(srv.Close)
	prevAPI := usageAnomalyTelegramAPI
	usageAnomalyTelegramAPI = srv.URL
	t.Cleanup(func() { usageAnomalyTelegramAPI = prevAPI })
	t.Setenv("USAGE_ANOMALY_TG_BOT_TOKEN", "test-token")
	t.Setenv("USAGE_ANOMALY_TG_CHAT_ID", "42")

	require.NoError(t, model.DB.Create(&model.User{Id: 1, Username: "root", Password: "x12345678", Role: common.RoleRootUser, Status: 1, AffCode: "ua-1"}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 31, Username: "ops", Password: "x12345678", Role: common.RoleAdminUser, Status: 1, AffCode: "ua-31"}).Error)
	// 表里已有记录：不是首次上线的静默轮
	require.NoError(t, model.DB.Create(&model.UsageAnomalyEvent{DedupeKey: "seed", Rule: "seed", Severity: "info"}).Error)

	now := time.Now()
	changes, err := UpdateUsageAnomalyConfig(map[string]any{"notify_min_severity": "critical", "admin_op.redemption.create": "push"}, "root", now)
	require.NoError(t, err)
	assert.Equal(t, []string{"管理操作「生成兑换码」 只进看板 → 推送", "最低推送级别 warn → critical"}, changes)
	cfg, _, errs := usageAnomalyConfig()
	require.Empty(t, errs)
	assert.Equal(t, usageanomaly.SeverityCritical, cfg.NotifyMinSeverity)

	model.RecordOperationAuditLog(1, "Updated usage alert rules", "9.9.9.9", usageanomaly.ActionConfigUpdate,
		map[string]interface{}{"count": len(changes), "changes": changes}, nil, nil)
	redemption := `{"op":{"action":"redemption.create","params":{"quota":"$100000"}}}`
	require.NoError(t, model.DB.Create(&model.Log{UserId: 31, Username: "ops", Type: model.LogTypeManage, CreatedAt: now.Unix() - 3*3600, Other: redemption}).Error)
	require.NoError(t, model.DB.Create(&model.Log{UserId: 31, Username: "ops", Type: model.LogTypeManage, CreatedAt: now.Unix() - 60, Other: redemption}).Error)

	require.NoError(t, (&usageAnomalyMonitor{}).run(now))
	msgs := fake.messages()
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0], "监测规则被修改")
	assert.Contains(t, msgs[0], "最低推送级别 warn → critical")

	var events []model.UsageAnomalyEvent
	require.NoError(t, model.DB.Where("rule = ?", "admin_op").Order("window_start asc").Find(&events).Error)
	require.Len(t, events, 2)
	assert.Equal(t, "warn", events[0].Severity)
	assert.Equal(t, model.UsageAnomalyNotifySuppressed, events[0].NotifyStatus, "3 小时前的旧记录只补记")
	assert.Equal(t, model.UsageAnomalyNotifySkipped, events[1].NotifyStatus, "低于最低推送级别")
}
