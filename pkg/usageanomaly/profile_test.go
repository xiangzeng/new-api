package usageanomaly

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 偏离按「比自己平时同一时刻的最高多出多少美元」分级，倍数再大、金额小也不标。
func TestBuildOverviewDeviationAndNewFamily(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Date(2026, 11, 10, 14, 30, 0, 0, cfg.Location) // 周二
	rows := steadyHistory(t, cfg, 1, "claude-opus-4-6", 11, 5, now)
	rows = append(rows, steadyHistory(t, cfg, 2, "claude-opus-4-6", 21, 5, now)...)
	// 只在 20 天前用过一次的用户：近 7 天没消耗，不该出现
	rows = append(rows, Usage{UserID: 3, Model: "claude-opus-4-6", TokenID: 31, Hour: time.Date(2026, 10, 21, 10, 0, 0, 0, cfg.Location).Unix(), Quota: 5 * usd})
	for h := 10; h <= 14; h++ {
		hour := time.Date(2026, 11, 10, h, 0, 0, 0, cfg.Location).Unix()
		rows = append(rows, Usage{UserID: 1, Model: "claude-opus-4-6", TokenID: 11, Hour: hour, Quota: 5 * usd})
		if h >= 12 {
			rows = append(rows, Usage{UserID: 2, Model: "claude-sonnet-4-6", TokenID: 21, Hour: hour, Quota: 1500 * usd})
		}
	}
	users := map[int]User{1: {ID: 1, Username: "steady"}, 2: {ID: 2, Username: "victim"}}

	activity := map[int]ActivitySummary{1: {BaselineReady: true, PeakRPM: 30, BaselineRPM: 5, RPMSpike: true}}
	ov := BuildOverview(now, cfg, users, rows, map[int]bool{4: true}, activity)

	require.Len(t, ov.Users, 3)
	assert.Equal(t, []int{2, 1, 4}, []int{ov.Users[0].UserID, ov.Users[1].UserID, ov.Users[2].UserID})
	assert.Equal(t, "weekday", ov.DayType)
	assert.Equal(t, 4525*usd, ov.TodayTotal)
	assert.Equal(t, 50*usd, ov.UsualSoFarTotal)
	assert.Equal(t, 2, ov.ActiveToday)
	assert.Equal(t, 2, ov.DeviatingUsers) // victim 多花 + steady RPM 暴涨

	victim := ov.Users[0]
	assert.Equal(t, "victim", victim.Username)
	assert.Equal(t, 4500*usd, victim.Today)
	assert.Equal(t, 25*usd, victim.UsualSoFar)
	assert.Equal(t, 25*usd, victim.UsualMaxSoFar)
	assert.Equal(t, 40*usd, victim.UsualDay)
	assert.Equal(t, 4475*usd, victim.ExcessOverMax)
	assert.Equal(t, "high", victim.DeviationLevel)
	assert.Nil(t, victim.Activity)
	assert.Equal(t, []string{"claude-sonnet"}, victim.NewFamilies)
	require.Len(t, victim.Last7, 7)
	assert.Equal(t, "2026-11-10", victim.Last7[6].Date)
	assert.Equal(t, 4500*usd, victim.Last7[6].Quota)

	steady := ov.Users[1]
	assert.Equal(t, "none", steady.DeviationLevel)
	require.NotNil(t, steady.Activity)
	assert.True(t, steady.Activity.RPMSpike)
	assert.Empty(t, steady.NewFamilies)

	placeholder := ov.Users[2]
	assert.Equal(t, "#4", placeholder.Username)
	assert.Zero(t, placeholder.Today)
	assert.False(t, placeholder.BaselineReady)
}

func TestBuildProfileHabits(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Date(2026, 11, 10, 4, 30, 0, 0, cfg.Location) // 周二凌晨
	today := time.Date(2026, 11, 10, 0, 0, 0, 0, cfg.Location)
	var rows []Usage
	// 只在工作日 10–17 点用 opus，每小时 $5
	for d := 1; d <= cfg.BaselineDays; d++ {
		day := today.AddDate(0, 0, -d)
		if isWeekend(day.Weekday()) {
			continue
		}
		for h := 10; h < 18; h++ {
			rows = append(rows, Usage{UserID: 9, Model: "claude-opus-4-6", TokenID: 90, Hour: day.Add(time.Duration(h) * time.Hour).Unix(), Quota: 5 * usd})
		}
	}
	// 今天凌晨 2–4 点用新令牌调 sonnet
	for h := 2; h <= 4; h++ {
		rows = append(rows, Usage{UserID: 9, Model: "claude-sonnet-4-6", TokenID: 99, Hour: today.Add(time.Duration(h) * time.Hour).Unix(), Quota: 30 * usd})
	}

	p := BuildProfile(now, cfg, User{ID: 9, Username: "u9"}, rows, nil)

	require.Len(t, p.Weekdays, 7)
	assert.Equal(t, 40*usd, p.Weekdays[0].Median) // 周一
	assert.Zero(t, p.Weekdays[5].Median)          // 周六
	assert.True(t, p.Weekdays[1].Today)           // 今天周二
	assert.Equal(t, 40*usd, p.UsualWorkday)
	assert.Zero(t, p.UsualWeekend)

	require.Len(t, p.Hours, 24)
	assert.Equal(t, 5*usd, p.Hours[10].Usual)
	assert.Zero(t, p.Hours[3].Usual)
	assert.Equal(t, 30*usd, p.Hours[3].Today)

	require.NotEmpty(t, p.Families)
	assert.Equal(t, "claude-opus", p.Families[0].Family)
	assert.Equal(t, 1.0, p.Families[0].BaseShare)
	sonnet := p.Families[1]
	assert.Equal(t, "claude-sonnet", sonnet.Family)
	assert.Equal(t, 1.0, sonnet.TodayShare)
	assert.True(t, sonnet.New)
	assert.Equal(t, "claude-sonnet-4-6", p.TodayModels[0].Name)

	require.Len(t, p.Daily, cfg.BaselineDays+1)
	assert.Equal(t, "2026-11-10", p.Daily[cfg.BaselineDays].Date)
	assert.Equal(t, 90*usd, p.Daily[cfg.BaselineDays].Quota)

	require.Len(t, p.Tokens, 2)
	assert.Equal(t, TokenUsage{TokenID: 99, TodayQuota: 90 * usd, New: true}, p.Tokens[0])
	assert.False(t, p.Tokens[1].New)
	// 平时这个时刻还没开始用，今天凌晨花了 $90：多出的金额小，不算偏离
	assert.Equal(t, 90*usd, p.Summary.ExcessOverMax)
	assert.Equal(t, "none", p.Summary.DeviationLevel)
}

// 两档之间（多出 $1000–3000）标黄。
func TestBuildOverviewNoticeLevel(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Date(2026, 11, 10, 14, 30, 0, 0, cfg.Location)
	rows := steadyHistory(t, cfg, 1, "claude-opus-4-6", 11, 5, now)
	for h := 12; h <= 14; h++ {
		rows = append(rows, Usage{UserID: 1, Model: "claude-opus-4-6", TokenID: 11, Hour: time.Date(2026, 11, 10, h, 0, 0, 0, cfg.Location).Unix(), Quota: 500 * usd})
	}
	ov := BuildOverview(now, cfg, nil, rows, nil, nil)
	require.Len(t, ov.Users, 1)
	assert.Equal(t, (1500-25)*usd, ov.Users[0].ExcessOverMax)
	assert.Equal(t, "notice", ov.Users[0].DeviationLevel)
}
