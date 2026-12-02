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

func TestDetectModelShiftIsInfoOnly(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Date(2026, 11, 10, 14, 30, 0, 0, cfg.Location) // 周二
	rows := steadyHistory(t, cfg, 1, "claude-opus-4-6", 11, 5, now)
	rows = append(rows, steadyHistory(t, cfg, 2, "claude-sonnet-4-6", 21, 5, now)...)
	for h := 12; h <= 14; h++ {
		hour := time.Date(2026, 11, 10, h, 0, 0, 0, cfg.Location).Unix()
		rows = append(rows, Usage{UserID: 1, Model: "claude-sonnet-4.6", TokenID: 11, Hour: hour, Quota: 10 * usd})
	}

	findings := Detect(now, cfg, nil, nil, rows, nil, nil)
	assert.Equal(t, map[Rule]Severity{RuleModelShift: SeverityInfo}, rulesOf(findings, 1))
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
	assert.Empty(t, Detect(now, cfg, nil, nil, rows, nil, nil))
}

// 多花的金额按「比自己平时同一时刻的最高」算，不到 VolumeMinExcessUSD 不报；
// 只有用量异常、没有换人迹象时只记 info。
func TestDetectVolumeAloneIsInfo(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Date(2026, 11, 10, 14, 30, 0, 0, cfg.Location)
	rows := steadyHistory(t, cfg, 1, "claude-opus-4-6", 11, 5, now)
	rows = append(rows, steadyHistory(t, cfg, 2, "claude-opus-4-6", 21, 5, now)...)
	for h := 12; h <= 14; h++ {
		hour := time.Date(2026, 11, 10, h, 0, 0, 0, cfg.Location).Unix()
		rows = append(rows, Usage{UserID: 1, Model: "claude-opus-4-6", TokenID: 11, Hour: hour, Quota: 900 * usd})  // 多出 $2675
		rows = append(rows, Usage{UserID: 2, Model: "claude-opus-4-6", TokenID: 21, Hour: hour, Quota: 1100 * usd}) // 多出 $3275
	}
	findings := Detect(now, cfg, nil, nil, rows, nil, nil)
	assert.Empty(t, rulesOf(findings, 1))
	assert.Equal(t, map[Rule]Severity{RuleDailySpike: SeverityInfo}, rulesOf(findings, 2))
}

// 用量异常 + 换人迹象（窗口内）合成一条 takeover；迹象超出 IdentityWindowS 不算。
func TestDetectVolumeWithIdentitySignalIsTakeover(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Date(2026, 11, 10, 14, 30, 0, 0, cfg.Location)
	rows := steadyHistory(t, cfg, 1, "claude-opus-4-6", 11, 5, now)
	rows = append(rows, steadyHistory(t, cfg, 2, "claude-opus-4-6", 21, 5, now)...)
	for h := 12; h <= 14; h++ {
		hour := time.Date(2026, 11, 10, h, 0, 0, 0, cfg.Location).Unix()
		rows = append(rows, Usage{UserID: 1, Model: "claude-opus-4-6", TokenID: 11, Hour: hour, Quota: 1500 * usd})
		rows = append(rows, Usage{UserID: 2, Model: "claude-opus-4-6", TokenID: 21, Hour: hour, Quota: 1500 * usd})
	}
	identity := []IdentitySignal{
		{UserID: 1, Kind: "new_ip_login", At: now.Unix() - 10*3600, Summary: "从没见过的 IP 9.9.9.9 登录"},
		{UserID: 2, Kind: "new_ip_login", At: now.Unix() - cfg.IdentityWindowS - 60, Summary: "从没见过的 IP 8.8.8.8 登录"},
	}
	findings := Detect(now, cfg, nil, nil, rows, nil, identity)

	assert.Equal(t, map[Rule]Severity{RuleTakeover: SeverityCritical}, rulesOf(findings, 1))
	assert.Equal(t, map[Rule]Severity{RuleDailySpike: SeverityInfo}, rulesOf(findings, 2))
	takeover := findings[0]
	assert.Contains(t, takeover.Summary, "9.9.9.9")
	assert.Equal(t, 4500*usd, takeover.ObservedQuota)
	require.Len(t, takeover.Evidence["identity_signals"], 1)
}

// RPM 暴涨 + 花钱的是基线期没用过的新令牌：takeover。像蒸馏的特征附在证据里。
func TestDetectRPMSpikeWithNewTokenIsTakeover(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Date(2026, 11, 10, 2, 30, 0, 0, cfg.Location)
	rows := steadyHistory(t, cfg, 1, "claude-opus-4-6", 11, 5, now)
	rows = append(rows, Usage{UserID: 1, Model: "claude-opus-4-6", TokenID: 99, Hour: time.Date(2026, 11, 10, 1, 0, 0, 0, cfg.Location).Unix(), Quota: 80 * usd})
	spike := ActivitySummary{BaselineReady: true, PeakRPM: 300, BaselineRPM: 20, RPMSpike: true, PeakAt: now.Unix() - 3600,
		DistillLike: true, DistillAt: now.Unix() - 3600, DistillRPM: 300, DistillStreamless: 0.97, BaselineStreamless: 0.12}

	findings := Detect(now, cfg, nil, map[int]int64{99: now.Unix() - 7200}, rows, map[int]ActivitySummary{1: spike}, nil)
	require.Len(t, findings, 1)
	f := findings[0]
	assert.Equal(t, RuleTakeover, f.Rule)
	assert.Contains(t, f.Summary, "300 RPM")
	assert.Contains(t, f.Summary, "近 24 小时新建的 Key")
	assert.Contains(t, f.Summary, "非流式 97%")

	// 同样的 RPM 暴涨、没有换人迹象：只有 info
	steadyOnly := Detect(now, cfg, nil, nil, steadyHistory(t, cfg, 1, "claude-opus-4-6", 11, 5, now), map[int]ActivitySummary{1: spike}, nil)
	assert.Equal(t, map[Rule]Severity{RuleRPMSpike: SeverityInfo, RuleDistillLike: SeverityInfo}, rulesOf(steadyOnly, 1))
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
	findings := Detect(now, cfg, users, nil, rows, nil, nil)
	require.Len(t, findings, 1)
	assert.Equal(t, RuleColdStart, findings[0].Rule)
	assert.Equal(t, SeverityInfo, findings[0].Severity)
	assert.Equal(t, "new", findings[0].Username)

	// 同一周内第二天还满足条件时，去重键不变
	later := Detect(now.Add(24*time.Hour), cfg, users, nil, append(rows, shiftRows(rows, 24)...), nil, nil)
	require.NotEmpty(t, later)
	assert.Equal(t, findings[0].DedupeKey, later[0].DedupeKey)

	// 新号当天就花到 VolumeMinExcessUSD：新号本身是换人迹象，直接 takeover
	big := []Usage{{UserID: 7, Model: "claude-sonnet-4-6", TokenID: 70, Hour: time.Date(2026, 11, 10, 11, 0, 0, 0, cfg.Location).Unix(), Quota: 3200 * usd}}
	assert.Equal(t, map[Rule]Severity{RuleTakeover: SeverityCritical}, rulesOf(Detect(now, cfg, users, nil, big, nil, nil), 7))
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
	known := map[int]map[string]bool{29: {"1.1.1.8": true}, 1: {"2.2.2.2": true}, 30: {"6.6.6.6": true}}
	t0 := int64(1_790_000_000)
	events := []AuditEvent{
		{LogID: 1, Type: AuditTypeManage, UserID: 1, Action: "user.quota_add", TargetUserID: 29, CreatedAt: t0, Params: map[string]any{"quota": "$10"}},
		{LogID: 2, Type: AuditTypeManage, UserID: 31, Action: "user.update", TargetUserID: 29, CreatedAt: t0 + 60},
		{LogID: 3, Type: AuditTypeLogin, UserID: 29, IP: "1.1.1.200", CreatedAt: t0 + 120}, // 同 /24，不算新 IP
		{LogID: 4, Type: AuditTypeLogin, UserID: 29, IP: "9.9.9.9", CreatedAt: t0 + 1800},
		{LogID: 5, Type: AuditTypeManage, UserID: 29, Action: ActionTokenKeyView, IP: "9.9.9.9", CreatedAt: t0 + 1900, Params: map[string]any{"name": "main", "id": 5}},
		{LogID: 6, Type: AuditTypeLogin, UserID: 1, IP: "8.8.8.8", CreatedAt: t0 + 2000},
		{LogID: 7, Type: AuditTypeLogin, UserID: 30, IP: "7.7.7.7", CreatedAt: t0 + 2100}, // 普通客户换 IP
		// 预付制：给客户发兑换码、加额度是日常业务，默认只进看板、不算换人迹象
		{LogID: 8, Type: AuditTypeManage, UserID: 31, Action: "redemption.create", CreatedAt: t0 + 2200, Params: map[string]any{"quota": "$100000"}},
		{LogID: 9, Type: AuditTypeManage, UserID: 31, Action: "user.quota_add", TargetUserID: 29, CreatedAt: t0 + 2300},
	}
	findings := DetectAudit(cfg, events, known, users)

	byKey := map[string]Finding{}
	for _, f := range findings {
		byKey[f.DedupeKey] = f
	}
	require.Len(t, byKey, 8)
	assert.Equal(t, SeverityInfo, byKey["audit:8:admin_op"].Severity)
	assert.Equal(t, SeverityInfo, byKey["audit:9:admin_op"].Severity)
	assert.Equal(t, SeverityInfo, byKey["audit:7:new_ip_login"].Severity)
	assert.Equal(t, SeverityInfo, byKey["audit:1:admin_op"].Severity)
	assert.Equal(t, SeverityWarn, byKey["audit:2:admin_op"].Severity)
	assert.Equal(t, SeverityCritical, byKey["audit:4:new_ip_login"].Severity)
	assert.Equal(t, SeverityCritical, byKey["audit:5:key_view_after_new_ip"].Severity)
	assert.Equal(t, SeverityWarn, byKey["audit:6:new_ip_login"].Severity)
	// 入参不被修改
	assert.Len(t, known[29], 1)

	// 换人迹象：root 给客户加额度（日常充值）、普通客户单纯换 IP 登录不算；
	// 其他管理员改资料、改资料后的新 IP 登录、登录后看 Key、管理员新 IP 登录都算
	kinds := map[int][]string{}
	for _, sig := range IdentitySignalsFromAudit(cfg, findings) {
		kinds[sig.UserID] = append(kinds[sig.UserID], sig.Kind)
	}
	assert.Equal(t, map[int][]string{
		29: {"admin_change", "new_ip_login", "key_view"},
		1:  {"new_ip_login"},
	}, kinds)
}

// kaixin 10-08 深夜那种洪峰：RPM 涨十几倍、几乎全是非流式、每次输入很短。
func TestSummarizeActivityRPMSpikeAndDistill(t *testing.T) {
	cfg := DefaultConfig()
	today := time.Date(2026, 11, 10, 0, 0, 0, 0, cfg.Location)
	var rows []Activity
	for _, uid := range []int{1, 2} {
		// 平时：每天 10–17 点每 10 分钟 60 次（6 RPM），流式 50 次，每次输入 10 万
		for d := 1; d <= cfg.ActivityBaselineDays; d++ {
			for b := 0; b < 48; b++ {
				start := today.AddDate(0, 0, -d).Add(10*time.Hour + time.Duration(b)*10*time.Minute).Unix()
				rows = append(rows, Activity{UserID: uid, Bucket: start, Count: 60, Stream: 50, PromptTokens: 60 * 100000})
			}
		}
	}
	for b := 0; b < 6; b++ {
		start := today.Add(time.Duration(b) * 10 * time.Minute).Unix()
		rows = append(rows, Activity{UserID: 1, Bucket: start, Count: 3000, Stream: 60, PromptTokens: 3000 * 5000})
		rows = append(rows, Activity{UserID: 2, Bucket: start, Count: 60, Stream: 50, PromptTokens: 60 * 100000})
	}

	got := SummarizeActivity(cfg, today.Unix(), rows)

	flood := got[1]
	assert.True(t, flood.BaselineReady)
	assert.Equal(t, 6.0, flood.BaselineRPM)
	assert.Equal(t, 300.0, flood.PeakRPM)
	assert.True(t, flood.RPMSpike)
	assert.True(t, flood.DistillLike)
	assert.Equal(t, 0.98, flood.DistillStreamless)
	assert.Equal(t, 5000.0, flood.DistillAvgPrompt)
	assert.Equal(t, 0.17, flood.BaselineStreamless)

	steady := got[2]
	assert.Equal(t, 6.0, steady.PeakRPM)
	assert.False(t, steady.RPMSpike)
	assert.False(t, steady.DistillLike)
}

// 管理操作的处理方式、管理员新 IP 登录的级别都按配置走；改监测规则固定 critical，不受配置影响。
func TestDetectAuditHonorsSettings(t *testing.T) {
	cfg, errs := ApplySettings(DefaultConfig(), map[string]any{
		"admin_op.redemption.create":            "push",
		"admin_op.user.quota_add":               "off",
		"admin_op_identity.user.quota_override": true,
		"admin_new_ip_login":                    "dashboard",
	})
	require.Empty(t, errs)
	users := map[int]User{31: {ID: 31, Username: "ops", Role: RoleAdmin}, 29: {ID: 29, Username: "customer", Role: 1}}
	t0 := int64(1_790_000_000)
	events := []AuditEvent{
		{LogID: 1, Type: AuditTypeManage, UserID: 31, Action: "redemption.create", CreatedAt: t0},
		{LogID: 2, Type: AuditTypeManage, UserID: 31, Action: "user.quota_add", TargetUserID: 29, CreatedAt: t0 + 60},
		{LogID: 3, Type: AuditTypeManage, UserID: 31, Action: "user.quota_override", TargetUserID: 29, CreatedAt: t0 + 120},
		{LogID: 4, Type: AuditTypeLogin, UserID: 31, IP: "8.8.8.8", CreatedAt: t0 + 180},
		{LogID: 5, Type: AuditTypeManage, UserID: 31, Username: "ops", Action: ActionConfigUpdate, IP: "8.8.8.8", CreatedAt: t0 + 240,
			Params: map[string]any{"count": 2, "changes": []any{"管理操作「生成兑换码」 只进看板 → 推送", "最低推送级别 warn → critical"}}},
	}
	findings := DetectAudit(cfg, events, map[int]map[string]bool{31: {"1.1.1.1": true}}, users)
	byKey := map[string]Finding{}
	for _, f := range findings {
		byKey[f.DedupeKey] = f
	}
	require.Len(t, byKey, 4)
	assert.Equal(t, SeverityWarn, byKey["audit:1:admin_op"].Severity)
	assert.NotContains(t, byKey, "audit:2:admin_op", "设为不记录的操作不出现")
	assert.Equal(t, SeverityInfo, byKey["audit:3:admin_op"].Severity)
	assert.Equal(t, SeverityInfo, byKey["audit:4:new_ip_login"].Severity)

	change := byKey["audit:5:config_change"]
	assert.Equal(t, SeverityCritical, change.Severity)
	assert.Equal(t, "管理员 ops 修改了监测规则（IP 8.8.8.8）：管理操作「生成兑换码」 只进看板 → 推送；最低推送级别 warn → critical", change.Summary)

	// 只进看板的「改写额度」打开了换人迹象，照样算；只进看板的管理员新 IP 登录也仍算
	kinds := map[int][]string{}
	for _, sig := range IdentitySignalsFromAudit(cfg, findings) {
		kinds[sig.UserID] = append(kinds[sig.UserID], sig.Kind)
	}
	assert.Equal(t, map[int][]string{29: {IdentityAdminEdit}, 31: {IdentityNewIPLogin}}, kinds)

	off, errs := ApplySettings(cfg, map[string]any{"identity.admin_change": false, "identity.new_ip_login": false})
	require.Empty(t, errs)
	assert.Empty(t, IdentitySignalsFromAudit(off, findings))
}

// 单独的用量异常打开推送后升 warn；关掉某种换人迹象后，它不再把用量异常升成疑似盗用。
func TestDetectVolumeHonorsSettings(t *testing.T) {
	now := time.Date(2026, 11, 10, 2, 30, 0, 0, DefaultConfig().Location)
	spike := ActivitySummary{BaselineReady: true, PeakRPM: 300, BaselineRPM: 20, RPMSpike: true, PeakAt: now.Unix() - 3600}

	pushRPM, errs := ApplySettings(DefaultConfig(), map[string]any{"push_rpm_spike": true})
	require.Empty(t, errs)
	steady := steadyHistory(t, pushRPM, 1, "claude-opus-4-6", 11, 5, now)
	findings := Detect(now, pushRPM, nil, nil, steady, map[int]ActivitySummary{1: spike}, nil)
	assert.Equal(t, map[Rule]Severity{RuleRPMSpike: SeverityWarn}, rulesOf(findings, 1))

	noNewToken, errs := ApplySettings(DefaultConfig(), map[string]any{"identity.new_token": false})
	require.Empty(t, errs)
	rows := append(steady, Usage{UserID: 1, Model: "claude-opus-4-6", TokenID: 99, Hour: time.Date(2026, 11, 10, 1, 0, 0, 0, noNewToken.Location).Unix(), Quota: 80 * usd})
	findings = Detect(now, noNewToken, nil, map[int]int64{99: now.Unix() - 7200}, rows, map[int]ActivitySummary{1: spike}, nil)
	rules := rulesOf(findings, 1)
	assert.NotContains(t, rules, RuleTakeover)
	assert.Equal(t, SeverityInfo, rules[RuleRPMSpike])
}
