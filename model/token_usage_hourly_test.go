package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func resetTokenUsageHourlyPending(t *testing.T) {
	t.Helper()
	tokenUsageHourlyPendingLock.Lock()
	tokenUsageHourlyPending = make(map[tokenUsageHourlyKey]int64)
	tokenUsageHourlyPendingLock.Unlock()
	t.Cleanup(func() {
		tokenUsageHourlyPendingLock.Lock()
		tokenUsageHourlyPending = make(map[tokenUsageHourlyKey]int64)
		tokenUsageHourlyPendingLock.Unlock()
	})
}

func sumTokenUsageHourlyRows(t *testing.T, tokenId int) int64 {
	t.Helper()
	var total int64
	require.NoError(t, DB.Model(&TokenUsageHourly{}).Where("token_id = ?", tokenId).
		Select("COALESCE(SUM(quota), 0)").Scan(&total).Error)
	return total
}

func TestTokenUsageHourlyTracksConsumptionAndRefund(t *testing.T) {
	truncateTables(t)
	resetTokenUsageHourlyPending(t)
	common.RedisEnabled = false
	token := insertDailyQuotaTestToken(t, "hourly-usage-basic", 0, 0, 0)

	// 预扣 100、结算补扣 50、退还 30：近 24 小时用量为 120，未落库时也能读到
	require.NoError(t, DecreaseTokenQuota(token.Id, token.Key, 100))
	require.NoError(t, DecreaseTokenQuota(token.Id, token.Key, 50))
	require.NoError(t, IncreaseTokenQuota(token.Id, token.Key, 30))
	assert.Equal(t, int64(120), GetTokensRecentUsedQuota([]int{token.Id})[token.Id])

	// 落库后数值不变，且同一小时再落库是增量累加而不是新开一行
	SaveTokenUsageHourlyCache()
	assert.Equal(t, int64(120), sumTokenUsageHourlyRows(t, token.Id))
	require.NoError(t, DecreaseTokenQuota(token.Id, token.Key, 10))
	SaveTokenUsageHourlyCache()
	var rows int64
	require.NoError(t, DB.Model(&TokenUsageHourly{}).Where("token_id = ?", token.Id).Count(&rows).Error)
	assert.Equal(t, int64(1), rows)
	assert.Equal(t, int64(130), GetTokensRecentUsedQuota([]int{token.Id})[token.Id])
}

func TestTokenUsageHourlyWindowAndClamp(t *testing.T) {
	truncateTables(t)
	resetTokenUsageHourlyPending(t)
	hour := tokenUsageHour(time.Now())
	require.NoError(t, DB.Create(&[]TokenUsageHourly{
		{TokenId: 1, Hour: hour, Quota: 10},
		{TokenId: 1, Hour: hour - 23*3600, Quota: 20}, // 窗口最早一小时，计入
		{TokenId: 1, Hour: hour - 24*3600, Quota: 40}, // 超出窗口
		{TokenId: 2, Hour: hour, Quota: -5},           // 跨小时的退还可能单独出现负数，显示为 0
		{TokenId: 3, Hour: hour, Quota: 7},            // 未请求的令牌不返回
	}).Error)

	usage := GetTokensRecentUsedQuota([]int{1, 2, 4})
	assert.Equal(t, int64(30), usage[1])
	assert.Equal(t, int64(0), usage[2])
	_, has3 := usage[3]
	assert.False(t, has3)
	assert.Equal(t, int64(0), usage[4])
}

func TestTokenUsageHourlyCleanupAndBackfill(t *testing.T) {
	truncateTables(t)
	resetTokenUsageHourlyPending(t)
	prevMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = prevMaster })

	now := time.Now().Unix()
	hour := now - now%3600
	require.NoError(t, LOG_DB.Create(&[]Log{
		{TokenId: 11, Type: LogTypeConsume, Quota: 100, CreatedAt: now},
		{TokenId: 11, Type: LogTypeConsume, Quota: 50, CreatedAt: hour - 2*3600 + 10},
		{TokenId: 11, Type: LogTypeConsume, Quota: 999, CreatedAt: now - 30*3600}, // 超出 24 小时
		{TokenId: 11, Type: LogTypeError, Quota: 999, CreatedAt: now},             // 非消费日志
		{TokenId: 12, Type: LogTypeConsume, Quota: 70, CreatedAt: now},
	}).Error)

	BackfillTokenUsageHourlyIfEmpty()
	usage := GetTokensRecentUsedQuota([]int{11, 12})
	assert.Equal(t, int64(150), usage[11])
	assert.Equal(t, int64(70), usage[12])

	// 表里已有数据时不再回填，避免重复计数
	BackfillTokenUsageHourlyIfEmpty()
	assert.Equal(t, int64(150), GetTokensRecentUsedQuota([]int{11})[11])

	// 清理只删超过 48 小时的行
	require.NoError(t, DB.Create(&[]TokenUsageHourly{
		{TokenId: 13, Hour: hour - 50*3600, Quota: 1},
		{TokenId: 13, Hour: hour - 47*3600, Quota: 2},
	}).Error)
	tokenUsageHourlyLastCleanup = time.Time{}
	cleanupTokenUsageHourly()
	assert.Equal(t, int64(2), sumTokenUsageHourlyRows(t, 13))
}
