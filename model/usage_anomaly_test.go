package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupUsageAnomalyTables(t *testing.T) {
	t.Helper()
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&UsageAnomalyEvent{}))
	t.Cleanup(func() { DB.Exec("DELETE FROM usage_anomaly_events") })
}

func TestUsageAnomalyEventDedupeAndNotifyTime(t *testing.T) {
	setupUsageAnomalyTables(t)

	first := &UsageAnomalyEvent{DedupeKey: "model_shift:1:20261202:warn", UserId: 1, Rule: "model_shift", Severity: "warn"}
	inserted, err := InsertUsageAnomalyEventIfAbsent(first)
	require.NoError(t, err)
	assert.True(t, inserted)

	again := &UsageAnomalyEvent{DedupeKey: "model_shift:1:20261202:warn", UserId: 1, Rule: "model_shift", Severity: "warn"}
	inserted, err = InsertUsageAnomalyEventIfAbsent(again)
	require.NoError(t, err)
	assert.False(t, inserted)

	last, err := LastUsageAnomalyNotifiedAt(1, []string{"model_shift", "daily_spike"})
	require.NoError(t, err)
	assert.Equal(t, int64(0), last)

	require.NoError(t, UpdateUsageAnomalyNotify(first.Id, UsageAnomalyNotifySent, 1_790_000_000))
	last, err = LastUsageAnomalyNotifiedAt(1, []string{"model_shift", "daily_spike"})
	require.NoError(t, err)
	assert.Equal(t, int64(1_790_000_000), last)

	n, err := CountUsageAnomalyEvents()
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
}

func TestLoadUsageForAnomalyMergesChannelAndNode(t *testing.T) {
	setupUsageAnomalyTables(t)
	hour := int64(1_790_000_000 - 1_790_000_000%3600)
	require.NoError(t, DB.Create(&[]QuotaData{
		{UserID: 1, Username: "u", ModelName: "m", TokenID: 9, ChannelID: 1, NodeName: "hk", CreatedAt: hour, Quota: 100, Count: 1},
		{UserID: 1, Username: "u", ModelName: "m", TokenID: 9, ChannelID: 2, NodeName: "us", CreatedAt: hour, Quota: 50, Count: 2},
		{UserID: 1, Username: "u", ModelName: "m", TokenID: 9, ChannelID: 1, NodeName: "hk", CreatedAt: hour + 3600, Quota: 7, Count: 1},
	}).Error)

	rows, err := LoadUsageForAnomaly(hour, hour+3600)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(150), rows[0].Quota)
	assert.Equal(t, int64(3), rows[0].Count)
	assert.Equal(t, 9, rows[0].TokenID)
}

func TestLoadAuditEventsAndKnownIPs(t *testing.T) {
	setupUsageAnomalyTables(t)
	require.NoError(t, LOG_DB.Create(&[]Log{
		{UserId: 1, Username: "root", CreatedAt: 100, Type: LogTypeLogin, Ip: "1.1.1.1", Other: `{"op":{"action":"login"}}`},
		{UserId: 1, Username: "root", CreatedAt: 200, Type: LogTypeManage, Ip: "1.1.1.1",
			Other: common.MapToJsonStr(map[string]interface{}{"op": map[string]interface{}{"action": "user.quota_add", "params": map[string]interface{}{"target_user_id": 29, "quota": "$10"}}})},
		{UserId: 29, Username: "c", CreatedAt: 300, Type: LogTypeConsume, Ip: ""},
		{UserId: 29, Username: "c", CreatedAt: 400, Type: LogTypeLogin, Ip: "9.9.9.9", Other: `{"op":{"action":"login"}}`},
	}).Error)

	events, err := LoadAuditEventsForAnomaly(150)
	require.NoError(t, err)
	require.Len(t, events, 2)
	assert.Equal(t, "user.quota_add", events[0].Action)
	assert.Equal(t, 29, events[0].TargetUserID)
	assert.Equal(t, "$10", events[0].Params["quota"])
	assert.Equal(t, LogTypeLogin, events[1].Type)

	known, err := LoadKnownLoginIPs(0, 150)
	require.NoError(t, err)
	assert.Equal(t, map[int]map[string]bool{1: {"1.1.1.1": true}}, known)
}

func TestUsageAnomalyEventListStatsAndHandle(t *testing.T) {
	setupUsageAnomalyTables(t)
	events := []UsageAnomalyEvent{
		{DedupeKey: "a", UserId: 1, Username: "alice", Rule: "daily_spike", Severity: "warn"},
		{DedupeKey: "b", UserId: 2, Username: "bob", Rule: "model_shift", Severity: "critical"},
		{DedupeKey: "c", UserId: 1, Username: "alice", Rule: "admin_op", Severity: "info"},
		{DedupeKey: "d", UserId: 2, Username: "bob", Rule: "token_shift", Severity: "warn"},
	}
	for i := range events {
		inserted, err := InsertUsageAnomalyEventIfAbsent(&events[i])
		require.NoError(t, err)
		require.True(t, inserted)
	}

	list, total, err := ListUsageAnomalyEvents(UsageAnomalyEventQuery{Status: UsageAnomalyStatusOpen}, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(4), total)
	// 严重在前，同级别新的在前
	assert.Equal(t, []string{"b", "d", "a", "c"}, []string{list[0].DedupeKey, list[1].DedupeKey, list[2].DedupeKey, list[3].DedupeKey})

	list, total, err = ListUsageAnomalyEvents(UsageAnomalyEventQuery{Status: -1, Keyword: "ali", Severity: "warn"}, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	assert.Equal(t, "a", list[0].DedupeKey)

	// 看板默认「警告及以上」：多个级别逗号分隔
	_, total, err = ListUsageAnomalyEvents(UsageAnomalyEventQuery{Status: UsageAnomalyStatusOpen, Severity: "critical,warn"}, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(3), total)

	handled, err := HandleUsageAnomalyEvent(events[1].Id, UsageAnomalyStatusFalsePositive, "root", "客户本人", 1_790_000_100)
	require.NoError(t, err)
	assert.Equal(t, UsageAnomalyStatusFalsePositive, handled.Status)
	assert.Equal(t, "root", handled.HandledBy)
	assert.Equal(t, "客户本人", handled.Note)

	stats, err := UsageAnomalyOpenStats()
	require.NoError(t, err)
	bySeverity := map[string]int64{}
	for _, s := range stats {
		bySeverity[s.Severity] = s.Count
	}
	assert.Equal(t, map[string]int64{"warn": 2, "info": 1}, bySeverity)

	perUser, err := UsageAnomalyOpenCountsByUser()
	require.NoError(t, err)
	assert.Equal(t, map[int]map[string]int64{1: {"warn": 1, "info": 1}, 2: {"warn": 1}}, perUser)

	reopened, err := HandleUsageAnomalyEvent(events[1].Id, UsageAnomalyStatusOpen, "root", "ignored", 1_790_000_200)
	require.NoError(t, err)
	assert.Equal(t, UsageAnomalyStatusOpen, reopened.Status)
	assert.Empty(t, reopened.HandledBy)
	assert.Empty(t, reopened.Note)

	_, err = HandleUsageAnomalyEvent(999, UsageAnomalyStatusResolved, "root", "", 1)
	assert.ErrorIs(t, err, ErrUsageAnomalyEventNotFound)
}

func TestLoadUserUsageAndTokenInfoForAnomaly(t *testing.T) {
	setupUsageAnomalyTables(t)
	hour := int64(1_790_000_000 - 1_790_000_000%3600)
	require.NoError(t, DB.Create(&[]QuotaData{
		{UserID: 1, Username: "u", ModelName: "m", TokenID: 9, ChannelID: 1, CreatedAt: hour, Quota: 100, Count: 1},
		{UserID: 1, Username: "u", ModelName: "m", TokenID: 8, ChannelID: 1, CreatedAt: hour, Quota: 30, Count: 1},
		{UserID: 2, Username: "v", ModelName: "m", TokenID: 7, ChannelID: 1, CreatedAt: hour, Quota: 50, Count: 1},
	}).Error)

	overview, err := LoadUsageOverviewForAnomaly(hour, hour+3600)
	require.NoError(t, err)
	assert.Len(t, overview, 2) // 不分令牌：用户 1 的两个令牌合成一行

	rows, err := LoadUserUsageForAnomaly(1, hour, hour+3600)
	require.NoError(t, err)
	assert.Len(t, rows, 2)

	token := &Token{UserId: 1, Key: "ua-token-key-1", Name: "main", CreatedTime: 123}
	require.NoError(t, DB.Create(token).Error)
	require.NoError(t, DB.Delete(token).Error)
	info, err := LoadTokenInfoForAnomaly([]int{token.Id})
	require.NoError(t, err)
	assert.Equal(t, UsageAnomalyTokenInfo{Name: "main", CreatedTime: 123, Deleted: true}, info[token.Id])
}

// 消费日志按用户 / 10 分钟分桶：请求数、流式数、输入 token；其他类型的日志和窗口外的不算。
func TestLoadActivityForAnomaly(t *testing.T) {
	truncateTables(t)
	base := int64(1_790_000_400) // 600 的整数倍
	logs := []Log{
		{UserId: 1, Type: LogTypeConsume, CreatedAt: base + 10, IsStream: true, PromptTokens: 100},
		{UserId: 1, Type: LogTypeConsume, CreatedAt: base + 599, IsStream: false, PromptTokens: 300},
		{UserId: 1, Type: LogTypeConsume, CreatedAt: base + 600, IsStream: false, PromptTokens: 50},
		{UserId: 2, Type: LogTypeConsume, CreatedAt: base + 20, IsStream: true, PromptTokens: 7},
		{UserId: 1, Type: LogTypeLogin, CreatedAt: base + 30},
		{UserId: 1, Type: LogTypeConsume, CreatedAt: base + 1200, PromptTokens: 999},
	}
	require.NoError(t, LOG_DB.Create(&logs).Error)

	rows, err := LoadActivityForAnomaly(base, base+1200, 0)
	require.NoError(t, err)
	got := map[[2]int64][3]int64{}
	for _, r := range rows {
		got[[2]int64{int64(r.UserID), r.Bucket}] = [3]int64{r.Count, r.Stream, r.PromptTokens}
	}
	assert.Equal(t, map[[2]int64][3]int64{
		{1, base}:       {2, 1, 400},
		{1, base + 600}: {1, 0, 50},
		{2, base}:       {1, 1, 7},
	}, got)

	only, err := LoadActivityForAnomaly(base, base+1200, 2)
	require.NoError(t, err)
	require.Len(t, only, 1)
	assert.Equal(t, 2, only[0].UserID)
}
