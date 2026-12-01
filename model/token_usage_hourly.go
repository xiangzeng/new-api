package model

import (
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// 令牌小时用量：按「令牌 + 整点小时」累计额度消耗，供 API Key 列表显示「近 24 小时用量」，
// 方便一眼看出久未使用的 Key 突然被调用（疑似泄露）。
// 写入路径与渠道日用量同一套路：扣费时只累加内存，由 UpdateTokenUsageHourly 每分钟落库，
// 优雅退出时再 flush 一次。消耗记正数、退还记负数，读取时按窗口求和，所以预扣与结算
// 跨小时也能对上。只保留最近 tokenUsageHourlyRetention，过期行由主节点定时清理。
// 多节点并发写可能产生同一 (token_id, hour) 的重复行，读取一律 SUM，不影响结果。

const (
	tokenUsageHourlyFlushInterval = time.Minute
	tokenUsageHourlyRetention     = 48 * time.Hour
	// TokenRecentUsageWindowHours 是列表「近 24 小时」的窗口：当前小时 + 之前 23 个整点小时
	TokenRecentUsageWindowHours = 24
)

type TokenUsageHourly struct {
	Id        int   `json:"id" gorm:"primaryKey"`
	TokenId   int   `json:"token_id" gorm:"index:idx_tuh_token_hour,priority:1"`
	Hour      int64 `json:"hour" gorm:"bigint;index:idx_tuh_token_hour,priority:2;index:idx_tuh_hour"`
	Quota     int64 `json:"quota" gorm:"bigint;default:0"`
	UpdatedAt int64 `json:"updated_at" gorm:"bigint"`
}

type tokenUsageHourlyKey struct {
	tokenId int
	hour    int64
}

var (
	tokenUsageHourlyPending     = make(map[tokenUsageHourlyKey]int64)
	tokenUsageHourlyPendingLock sync.Mutex
	tokenUsageHourlyLastCleanup time.Time
)

func tokenUsageHour(t time.Time) int64 {
	ts := t.Unix()
	return ts - ts%3600
}

// recordTokenUsageHourly 记一笔令牌额度变动到内存增量：delta > 0 为消耗，< 0 为退还。
func recordTokenUsageHourly(tokenId int, delta int) {
	if tokenId <= 0 || delta == 0 {
		return
	}
	key := tokenUsageHourlyKey{tokenId: tokenId, hour: tokenUsageHour(time.Now())}
	tokenUsageHourlyPendingLock.Lock()
	tokenUsageHourlyPending[key] += int64(delta)
	tokenUsageHourlyPendingLock.Unlock()
}

// SaveTokenUsageHourlyCache 把内存增量累加进数据库：先按 (token_id, hour) 增量更新，没有行再插入。
// 写库失败的增量放回内存，下一轮重试。
func SaveTokenUsageHourlyCache() {
	tokenUsageHourlyPendingLock.Lock()
	pending := tokenUsageHourlyPending
	tokenUsageHourlyPending = make(map[tokenUsageHourlyKey]int64)
	tokenUsageHourlyPendingLock.Unlock()
	if len(pending) == 0 {
		return
	}

	now := common.GetTimestamp()
	failed := make(map[tokenUsageHourlyKey]int64)
	for key, quota := range pending {
		if quota == 0 {
			continue
		}
		result := DB.Model(&TokenUsageHourly{}).
			Where("token_id = ? AND hour = ?", key.tokenId, key.hour).
			Updates(map[string]interface{}{
				"quota":      gorm.Expr("quota + ?", quota),
				"updated_at": now,
			})
		if result.Error == nil && result.RowsAffected > 0 {
			continue
		}
		if result.Error == nil {
			result = DB.Create(&TokenUsageHourly{TokenId: key.tokenId, Hour: key.hour, Quota: quota, UpdatedAt: now})
		}
		if result.Error != nil {
			common.SysLog(fmt.Sprintf("写入令牌小时用量失败: token=%d hour=%d err=%s", key.tokenId, key.hour, result.Error.Error()))
			failed[key] = quota
		}
	}

	if len(failed) > 0 {
		tokenUsageHourlyPendingLock.Lock()
		for key, quota := range failed {
			tokenUsageHourlyPending[key] += quota
		}
		tokenUsageHourlyPendingLock.Unlock()
	}
}

// cleanupTokenUsageHourly 删除超出保留期的小时行，只在主节点执行，每小时最多一次。
func cleanupTokenUsageHourly() {
	if !common.IsMasterNode || time.Since(tokenUsageHourlyLastCleanup) < time.Hour {
		return
	}
	tokenUsageHourlyLastCleanup = time.Now()
	cutoff := tokenUsageHour(time.Now().Add(-tokenUsageHourlyRetention))
	if err := DB.Where("hour < ?", cutoff).Delete(&TokenUsageHourly{}).Error; err != nil {
		common.SysLog("清理令牌小时用量失败: " + err.Error())
	}
}

// UpdateTokenUsageHourly 周期性落库与清理循环，由 main 启动。
func UpdateTokenUsageHourly() {
	for {
		time.Sleep(tokenUsageHourlyFlushInterval)
		SaveTokenUsageHourlyCache()
		cleanupTokenUsageHourly()
	}
}

// GetTokensRecentUsedQuota 返回各令牌近 24 小时（当前小时 + 之前 23 个整点小时）的用量，
// 合并本进程尚未落库的增量；结果不小于 0。查询失败时只记日志，按已取到的数据返回。
func GetTokensRecentUsedQuota(tokenIds []int) map[int]int64 {
	usage := make(map[int]int64, len(tokenIds))
	if len(tokenIds) == 0 {
		return usage
	}
	since := tokenUsageHour(time.Now()) - int64(TokenRecentUsageWindowHours-1)*3600

	var rows []struct {
		TokenId int
		Total   int64
	}
	err := DB.Model(&TokenUsageHourly{}).
		Select("token_id, SUM(quota) AS total").
		Where("token_id IN ? AND hour >= ?", tokenIds, since).
		Group("token_id").
		Scan(&rows).Error
	if err != nil {
		common.SysLog("查询令牌近 24 小时用量失败: " + err.Error())
	}
	for _, row := range rows {
		usage[row.TokenId] = row.Total
	}

	wanted := make(map[int]struct{}, len(tokenIds))
	for _, id := range tokenIds {
		wanted[id] = struct{}{}
	}
	tokenUsageHourlyPendingLock.Lock()
	for key, quota := range tokenUsageHourlyPending {
		if _, ok := wanted[key.tokenId]; ok && key.hour >= since {
			usage[key.tokenId] += quota
		}
	}
	tokenUsageHourlyPendingLock.Unlock()

	for id, quota := range usage {
		if quota < 0 {
			usage[id] = 0
		}
	}
	return usage
}

// BackfillTokenUsageHourlyIfEmpty 在表为空时（首次上线）从消费日志补算最近 24 小时，
// 让「近 24 小时用量」上线即有数。只在主节点执行；表里已有数据则什么都不做。
func BackfillTokenUsageHourlyIfEmpty() {
	if !common.IsMasterNode {
		return
	}
	var existing []TokenUsageHourly
	if err := DB.Select("id").Limit(1).Find(&existing).Error; err != nil {
		common.SysLog("检查令牌小时用量表失败: " + err.Error())
		return
	}
	if len(existing) > 0 {
		return
	}

	start := time.Now()
	since := tokenUsageHour(start) - int64(TokenRecentUsageWindowHours-1)*3600
	var rows []struct {
		TokenId int
		Hour    int64
		Total   int64
	}
	err := LOG_DB.Model(&Log{}).
		Select("token_id, created_at - created_at % 3600 AS hour, SUM(quota) AS total").
		Where("created_at >= ? AND type = ? AND token_id > 0", since, LogTypeConsume).
		Group("token_id, created_at - created_at % 3600").
		Scan(&rows).Error
	if err != nil {
		common.SysLog("回填令牌小时用量失败: " + err.Error())
		return
	}

	now := common.GetTimestamp()
	records := make([]TokenUsageHourly, 0, len(rows))
	for _, row := range rows {
		if row.Total == 0 {
			continue
		}
		records = append(records, TokenUsageHourly{TokenId: row.TokenId, Hour: row.Hour, Quota: row.Total, UpdatedAt: now})
	}
	if len(records) > 0 {
		if err := DB.CreateInBatches(records, 500).Error; err != nil {
			common.SysLog("写入回填的令牌小时用量失败: " + err.Error())
			return
		}
	}
	common.SysLog(fmt.Sprintf("令牌小时用量回填完成：%d 行，耗时 %s", len(records), time.Since(start).Round(time.Millisecond)))
}
