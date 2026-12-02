package usageanomaly

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const usd = int64(500000)

// steadyHistory 生成 28 天稳定用量：每天 10:00–17:00 每小时 perHourUSD，全部花在 model、令牌 tokenID 上。
func steadyHistory(t *testing.T, cfg Config, userID int, model string, tokenID int, perHourUSD int64, now time.Time) []Usage {
	t.Helper()
	local := now.In(cfg.Location)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, cfg.Location)
	var rows []Usage
	for d := 1; d <= cfg.BaselineDays; d++ {
		day := today.AddDate(0, 0, -d)
		for h := 10; h < 18; h++ {
			rows = append(rows, Usage{UserID: userID, Model: model, TokenID: tokenID, Hour: day.Add(time.Duration(h) * time.Hour).Unix(), Quota: perHourUSD * usd, Count: 10})
		}
	}
	return rows
}

func rulesOf(findings []Finding, userID int) map[Rule]Severity {
	out := map[Rule]Severity{}
	for _, f := range findings {
		if f.UserID == userID {
			out[f.Rule] = f.Severity
		}
	}
	return out
}

func TestModelFamily(t *testing.T) {
	cases := map[string]string{
		"claude-opus-4-6":           "claude-opus",
		"claude-opus-5.5-thinking":  "claude-opus",
		"claude-sonnet-4-6":         "claude-sonnet",
		"claude-sonnet-4.6":         "claude-sonnet",
		"gpt-5-6-sol":               "gpt-sol",
		"gpt-6-astra":               "gpt-astra",
		"claude-haiku-4-5-20251001": "claude-haiku",
		"gemini-3-pro-preview":      "gemini-pro",
	}
	for in, want := range cases {
		assert.Equal(t, want, ModelFamily(in), in)
	}
}

func TestDetectModelShiftToRareFamily(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Date(2026, 11, 10, 14, 30, 0, 0, cfg.Location) // 周二
	rows := steadyHistory(t, cfg, 1, "claude-opus-4-6", 11, 5, now)
	// 另一个用户长期用 sonnet，避免 sonnet 被当成全站新系列
	rows = append(rows, steadyHistory(t, cfg, 2, "claude-sonnet-4-6", 21, 5, now)...)
	for h := 12; h <= 14; h++ {
		hour := time.Date(2026, 11, 10, h, 0, 0, 0, cfg.Location).Unix()
		rows = append(rows, Usage{UserID: 1, Model: "claude-sonnet-4.6", TokenID: 11, Hour: hour, Quota: 10 * usd})
	}

	findings := Detect(now, cfg, nil, nil, rows)
	got := rulesOf(findings, 1)
	require.Contains(t, got, RuleModelShift)
	assert.Equal(t, SeverityWarn, got[RuleModelShift])
	assert.Empty(t, rulesOf(findings, 2))
}

func TestDetectVersionUpgradeIsNotShift(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Date(2026, 11, 10, 14, 30, 0, 0, cfg.Location)
	rows := steadyHistory(t, cfg, 1, "claude-opus-4-6", 11, 5, now)
	for h := 12; h <= 14; h++ {
		hour := time.Date(2026, 11, 10, h, 0, 0, 0, cfg.Location).Unix()
		rows = append(rows, Usage{UserID: 1, Model: "claude-opus-5-5", TokenID: 11, Hour: hour, Quota: 5 * usd})
	}
	assert.Empty(t, Detect(now, cfg, nil, nil, rows))
}

func TestDetectShiftWithSpikeIsCritical(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Date(2026, 11, 10, 4, 30, 0, 0, cfg.Location)
	rows := steadyHistory(t, cfg, 1, "claude-opus-4-6", 11, 5, now)
	rows = append(rows, steadyHistory(t, cfg, 2, "claude-sonnet-4-6", 21, 5, now)...)
	// 凌晨 2–4 点（平时没用量）新 Key 大量调 sonnet
	for h := 2; h <= 4; h++ {
		hour := time.Date(2026, 11, 10, h, 0, 0, 0, cfg.Location).Unix()
		rows = append(rows, Usage{UserID: 1, Model: "claude-sonnet-4-6", TokenID: 99, Hour: hour, Quota: 40 * usd})
	}
	got := rulesOf(Detect(now, cfg, nil, map[int]int64{99: now.Unix() - 3600}, rows), 1)
	assert.Equal(t, SeverityWarn, got[RuleWindowSpike])
	assert.Equal(t, SeverityCritical, got[RuleModelShift])
	assert.Equal(t, SeverityCritical, got[RuleTokenShift])
}

func TestDetectColdStart(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Date(2026, 11, 10, 12, 10, 0, 0, cfg.Location)
	created := time.Date(2026, 11, 10, 9, 0, 0, 0, cfg.Location).Unix()
	users := map[int]User{7: {ID: 7, Username: "new", CreatedAt: created}}
	var rows []Usage
	for h := 10; h <= 12; h++ {
		rows = append(rows, Usage{UserID: 7, Model: "claude-sonnet-4-6", TokenID: 70, Hour: time.Date(2026, 11, 10, h, 0, 0, 0, cfg.Location).Unix(), Quota: 30 * usd})
	}
	findings := Detect(now, cfg, users, nil, rows)
	require.Len(t, findings, 1)
	assert.Equal(t, RuleColdStart, findings[0].Rule)
	assert.Equal(t, SeverityWarn, findings[0].Severity)
	assert.Equal(t, "new", findings[0].Username)

	// 同一周内第二天还满足条件时，去重键不变
	later := Detect(now.Add(24*time.Hour), cfg, users, nil, append(rows, shiftRows(rows, 24)...))
	require.NotEmpty(t, later)
	assert.Equal(t, findings[0].DedupeKey, later[0].DedupeKey)
}

func shiftRows(rows []Usage, hours int64) []Usage {
	out := make([]Usage, len(rows))
	for i, r := range rows {
		r.Hour += hours * 3600
		out[i] = r
	}
	return out
}

func TestDetectAuditChain(t *testing.T) {
	cfg := DefaultConfig()
	users := map[int]User{
		1:  {ID: 1, Username: "root", Role: RoleRoot},
		31: {ID: 31, Username: "ops", Role: RoleAdmin},
		29: {ID: 29, Username: "customer", Role: 1},
	}
	known := map[int]map[string]bool{29: {"1.1.1.8": true}, 1: {"2.2.2.2": true}}
	t0 := int64(1_790_000_000)
	events := []AuditEvent{
		{LogID: 1, Type: AuditTypeManage, UserID: 1, Action: "user.quota_add", TargetUserID: 29, CreatedAt: t0, Params: map[string]any{"quota": "$10"}},
		{LogID: 2, Type: AuditTypeManage, UserID: 31, Action: "user.update", TargetUserID: 29, CreatedAt: t0 + 60},
		{LogID: 3, Type: AuditTypeLogin, UserID: 29, IP: "1.1.1.200", CreatedAt: t0 + 120}, // 同 /24，不算新 IP
		{LogID: 4, Type: AuditTypeLogin, UserID: 29, IP: "9.9.9.9", CreatedAt: t0 + 1800},
		{LogID: 5, Type: AuditTypeManage, UserID: 29, Action: ActionTokenKeyView, IP: "9.9.9.9", CreatedAt: t0 + 1900, Params: map[string]any{"name": "main", "id": 5}},
		{LogID: 6, Type: AuditTypeLogin, UserID: 1, IP: "8.8.8.8", CreatedAt: t0 + 2000},
	}
	findings := DetectAudit(cfg, events, known, users)

	byKey := map[string]Finding{}
	for _, f := range findings {
		byKey[f.DedupeKey] = f
	}
	require.Len(t, byKey, 5)
	assert.Equal(t, SeverityInfo, byKey["audit:1:admin_op"].Severity)
	assert.Equal(t, SeverityWarn, byKey["audit:2:admin_op"].Severity)
	assert.Equal(t, SeverityCritical, byKey["audit:4:new_ip_login"].Severity)
	assert.Equal(t, SeverityCritical, byKey["audit:5:key_view_after_new_ip"].Severity)
	assert.Equal(t, SeverityWarn, byKey["audit:6:new_ip_login"].Severity)
	// 入参不被修改
	assert.Len(t, known[29], 1)
}
