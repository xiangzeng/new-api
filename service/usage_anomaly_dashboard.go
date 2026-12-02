package service

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/usageanomaly"
)

// 用量监测看板的数据：任何节点都能算（只读库），总览在本节点缓存一分钟，避免刷新页面反复扫 28 天数据。

const usageAnomalyOverviewTTL = 60 // 秒

var (
	usageAnomalyDashboardCfg = usageAnomalyConfig()

	usageAnomalyOverviewMu       sync.Mutex
	usageAnomalyOverviewCachedAt int64
	usageAnomalyOverviewCached   usageanomaly.Overview
	// 请求活动的基线（今天以前）每天只读一次
	usageAnomalyActivityBaseDate string
	usageAnomalyActivityBaseRows []usageanomaly.Activity
)

// ErrUsageAnomalyUserNotFound 画像对应的用户不存在。
var ErrUsageAnomalyUserNotFound = errors.New("user not found")

// UsageAnomalyTodayStart 北京时间今天 0 点（与检测引擎同一时区）。
func UsageAnomalyTodayStart(now time.Time) int64 {
	local := now.In(usageAnomalyDashboardCfg.Location)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, usageAnomalyDashboardCfg.Location).Unix()
}

// UsageAnomalyOverview 用户用量总览。include 里的用户即使近 7 天没消耗也列出（有待处理预警的用户）。
func UsageAnomalyOverview(now time.Time, include map[int]bool) (usageanomaly.Overview, error) {
	usageAnomalyOverviewMu.Lock()
	defer usageAnomalyOverviewMu.Unlock()
	if usageAnomalyOverviewCachedAt > 0 && now.Unix()-usageAnomalyOverviewCachedAt < usageAnomalyOverviewTTL {
		return usageAnomalyOverviewCached, nil
	}

	cfg := usageAnomalyDashboardCfg
	todayStart := UsageAnomalyTodayStart(now)
	start := todayStart - int64(cfg.BaselineDays)*86400
	rows, err := model.LoadUsageOverviewForAnomaly(start, now.Unix()+3600)
	if err != nil {
		return usageanomaly.Overview{}, fmt.Errorf("load usage: %w", err)
	}
	dateKey := now.In(cfg.Location).Format("20060102")
	if usageAnomalyActivityBaseDate != dateKey {
		base, err := model.LoadActivityForAnomaly(todayStart-int64(cfg.ActivityBaselineDays)*86400, todayStart, 0)
		if err != nil {
			return usageanomaly.Overview{}, fmt.Errorf("load baseline activity: %w", err)
		}
		usageAnomalyActivityBaseRows, usageAnomalyActivityBaseDate = base, dateKey
	}
	todayActivity, err := model.LoadActivityForAnomaly(todayStart, now.Unix()+usageanomaly.ActivityBucketSeconds, 0)
	if err != nil {
		return usageanomaly.Overview{}, fmt.Errorf("load today activity: %w", err)
	}
	activityRows := make([]usageanomaly.Activity, 0, len(usageAnomalyActivityBaseRows)+len(todayActivity))
	activityRows = append(append(activityRows, usageAnomalyActivityBaseRows...), todayActivity...)
	activity := usageanomaly.SummarizeActivity(cfg, todayStart, activityRows)
	userIDs := map[int]bool{}
	for _, r := range rows {
		userIDs[r.UserID] = true
	}
	for id := range include {
		userIDs[id] = true
	}
	users, err := model.LoadUsersForAnomaly(mapKeys(userIDs))
	if err != nil {
		return usageanomaly.Overview{}, fmt.Errorf("load users: %w", err)
	}

	overview := usageanomaly.BuildOverview(now, cfg, users, rows, include, activity)
	usageAnomalyOverviewCached, usageAnomalyOverviewCachedAt = overview, now.Unix()
	return overview, nil
}

// UsageAnomalyUserProfile 单个用户的使用习惯画像，附令牌名称与创建时间。
type UsageAnomalyUserProfile struct {
	Profile usageanomaly.Profile                `json:"profile"`
	Tokens  map[int]model.UsageAnomalyTokenInfo `json:"tokens"`
}

// GetUsageAnomalyUserProfile 读单个用户近 BaselineDays 天的用量生成画像。
func GetUsageAnomalyUserProfile(now time.Time, userId int) (UsageAnomalyUserProfile, error) {
	cfg := usageAnomalyDashboardCfg
	users, err := model.LoadUsersForAnomaly([]int{userId})
	if err != nil {
		return UsageAnomalyUserProfile{}, fmt.Errorf("load user: %w", err)
	}
	user, ok := users[userId]
	if !ok {
		return UsageAnomalyUserProfile{}, ErrUsageAnomalyUserNotFound
	}
	todayStart := UsageAnomalyTodayStart(now)
	start := todayStart - int64(cfg.BaselineDays)*86400
	rows, err := model.LoadUserUsageForAnomaly(userId, start, now.Unix()+3600)
	if err != nil {
		return UsageAnomalyUserProfile{}, fmt.Errorf("load usage: %w", err)
	}
	activityRows, err := model.LoadActivityForAnomaly(todayStart-int64(cfg.ActivityBaselineDays)*86400, now.Unix()+usageanomaly.ActivityBucketSeconds, userId)
	if err != nil {
		return UsageAnomalyUserProfile{}, fmt.Errorf("load activity: %w", err)
	}
	var activity *usageanomaly.ActivitySummary
	if a, ok := usageanomaly.SummarizeActivity(cfg, todayStart, activityRows)[userId]; ok {
		activity = &a
	}
	profile := usageanomaly.BuildProfile(now, cfg, user, rows, activity)

	tokenIDs := make([]int, 0, len(profile.Tokens))
	for _, t := range profile.Tokens {
		if t.TokenID > 0 {
			tokenIDs = append(tokenIDs, t.TokenID)
		}
	}
	tokens, err := model.LoadTokenInfoForAnomaly(tokenIDs)
	if err != nil {
		return UsageAnomalyUserProfile{}, fmt.Errorf("load tokens: %w", err)
	}
	return UsageAnomalyUserProfile{Profile: profile, Tokens: tokens}, nil
}
