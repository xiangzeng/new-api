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
	usageAnomalyDashboardCfg = usageanomaly.DefaultConfig()

	usageAnomalyOverviewMu       sync.Mutex
	usageAnomalyOverviewCachedAt int64
	usageAnomalyOverviewCached   usageanomaly.Overview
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
	start := UsageAnomalyTodayStart(now) - int64(cfg.BaselineDays)*86400
	rows, err := model.LoadUsageOverviewForAnomaly(start, now.Unix()+3600)
	if err != nil {
		return usageanomaly.Overview{}, fmt.Errorf("load usage: %w", err)
	}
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

	overview := usageanomaly.BuildOverview(now, cfg, users, rows, include)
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
	start := UsageAnomalyTodayStart(now) - int64(cfg.BaselineDays)*86400
	rows, err := model.LoadUserUsageForAnomaly(userId, start, now.Unix()+3600)
	if err != nil {
		return UsageAnomalyUserProfile{}, fmt.Errorf("load usage: %w", err)
	}
	profile := usageanomaly.BuildProfile(now, cfg, user, rows)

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
