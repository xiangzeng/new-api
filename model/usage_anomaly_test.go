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
