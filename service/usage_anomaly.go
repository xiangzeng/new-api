package service

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/usageanomaly"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// 用量异常监测（防盗刷）。周期扫描只在主节点运行，反蒸馏即时事件由命中节点异步提交。
// 周期性读 quota_data 与审计日志，
// 用 pkg/usageanomaly 检测，结果按去重键写入 usage_anomaly_events，再按级别推送 Telegram。
//
// 总开关和 Telegram 机器人只读环境变量，不进后台：管理员账号被盗时，攻击者不能在后台把监测关掉或换掉推送去向。
// 阈值、各规则的处理方式、@ 谁等可以由 root 在后台在线改（存为系统设置 UsageAnomalyConfig，只含改过的项），
// 每次修改都会写审计日志，并由主节点固定以 critical 推送「监测规则被修改」，这条推送不受任何配置影响。
//
//	USAGE_ANOMALY_ENABLED                 默认 true
//	USAGE_ANOMALY_INTERVAL_MINUTES        默认 10
//	USAGE_ANOMALY_TG_BOT_TOKEN / USAGE_ANOMALY_TG_CHAT_ID   不配则只落库不推送
//
// 下面这些是后台配置的默认值（后台没改过时生效）：
//
//	USAGE_ANOMALY_TG_MENTION              critical 消息末尾 @ 谁，逗号分隔
//	USAGE_ANOMALY_NOTIFY_MIN_SEVERITY     info / warn / critical，默认 warn
//	USAGE_ANOMALY_COOLDOWN_HOURS          同一用户用量类 warn 的推送冷却，默认 6
//
//	USAGE_ANOMALY_VOLUME_MIN_EXCESS_USD   比自己平时同一时刻最高多花多少算用量异常，默认 3000
//	USAGE_ANOMALY_DEVIATION_NOTICE_USD    看板偏离标黄的门槛，默认 1000
//	USAGE_ANOMALY_RPM_SPIKE_RATIO         30 分钟 RPM 超过平时 p99 几倍算暴涨，默认 3
//	USAGE_ANOMALY_RPM_SPIKE_MIN           且至少多少 RPM，默认 20
//	USAGE_ANOMALY_DISTILL_MIN_RPM         判「像蒸馏」的窗口至少多少 RPM，默认 10
//	USAGE_ANOMALY_IDENTITY_WINDOW_HOURS   换人迹象往前看几小时，默认 72

// usageAnomalyTelegramAPI Telegram Bot API 地址，测试里换成本地假服务。
var usageAnomalyTelegramAPI = "https://api.telegram.org"

// UsageAnomalyConfigOptionKey 后台在线配置存在系统设置里的键。只能经 /api/usage_anomaly/config 修改。
const UsageAnomalyConfigOptionKey = "UsageAnomalyConfig"

// usageAnomalyAuditPushMaxAgeS 审计类发现只推送这么久以内发生的。
// 往回扫的窗口变长（升级、在后台调长「换人迹象往前看」）时会扫到以前没扫过的旧记录，这些只补记进看板，不再推送。
const usageAnomalyAuditPushMaxAgeS = 2 * 3600

var usageAnomalyUsageRules = []string{
	string(usageanomaly.RuleDailySpike),
	string(usageanomaly.RuleWindowSpike),
	string(usageanomaly.RuleModelShift),
	string(usageanomaly.RuleTokenShift),
	string(usageanomaly.RuleColdStart),
	string(usageanomaly.RuleRPMSpike),
	string(usageanomaly.RuleDistillLike),
	string(usageanomaly.RuleTakeover),
}

var usageAnomalyRuleLabels = map[usageanomaly.Rule]string{
	usageanomaly.RuleTakeover:     "疑似盗用（用量异常 + 换人迹象）",
	usageanomaly.RuleRPMSpike:     "RPM 暴涨",
	usageanomaly.RuleDistillLike:  "请求像蒸馏",
	usageanomaly.RuleAntiDistill:  "蒸馏式请求超限",
	usageanomaly.RuleRequestGuard: "请求风控拦截",
	usageanomaly.RuleDailySpike:   "当日多花",
	usageanomaly.RuleWindowSpike:  "短时用量突增",
	usageanomaly.RuleModelShift:   "模型结构突变",
	usageanomaly.RuleTokenShift:   "新 Key 成为主力",
	usageanomaly.RuleColdStart:    "新号 / 沉睡号大额消耗",
	usageanomaly.RuleAdminOp:      "管理端高危操作",
	usageanomaly.RuleNewIPLogin:   "新 IP 登录",
	usageanomaly.RuleKeyView:      "新 IP 登录后查看 Key",
	usageanomaly.RuleConfigChange: "监测规则被修改",
}

// UsageAnomalyRuleLabel 规则的中文名，看板也用。
func UsageAnomalyRuleLabel(rule string) string {
	if label, ok := usageAnomalyRuleLabels[usageanomaly.Rule(rule)]; ok {
		return label
	}
	return rule
}

// usageAnomalyBaseConfig 后台没改过时的配置：代码默认值叠加环境变量。
func usageAnomalyBaseConfig() usageanomaly.Config {
	cfg := usageanomaly.DefaultConfig()
	envFloat := func(name string, target *float64) {
		raw := strings.TrimSpace(os.Getenv(name))
		if raw == "" {
			return
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v <= 0 {
			common.SysError(fmt.Sprintf("usage anomaly: ignore invalid %s=%q", name, raw))
			return
		}
		*target = v
	}
	envFloat("USAGE_ANOMALY_VOLUME_MIN_EXCESS_USD", &cfg.VolumeMinExcessUSD)
	envFloat("USAGE_ANOMALY_DEVIATION_NOTICE_USD", &cfg.DeviationNoticeUSD)
	envFloat("USAGE_ANOMALY_RPM_SPIKE_RATIO", &cfg.RPMSpikeRatio)
	envFloat("USAGE_ANOMALY_RPM_SPIKE_MIN", &cfg.RPMSpikeMin)
	envFloat("USAGE_ANOMALY_DISTILL_MIN_RPM", &cfg.DistillMinRPM)
	if hours := common.GetEnvOrDefault("USAGE_ANOMALY_IDENTITY_WINDOW_HOURS", 0); hours > 0 {
		cfg.IdentityWindowS = int64(hours) * 3600
	}
	var mentions []string
	for _, m := range strings.Split(os.Getenv("USAGE_ANOMALY_TG_MENTION"), ",") {
		if m = strings.TrimSpace(m); m != "" {
			mentions = append(mentions, m)
		}
	}
	cfg.NotifyMention = strings.Join(mentions, " ")
	if minSev := usageanomaly.Severity(strings.ToLower(os.Getenv("USAGE_ANOMALY_NOTIFY_MIN_SEVERITY"))); usageanomaly.SeverityRank(minSev) > 0 {
		cfg.NotifyMinSeverity = minSev
	}
	cfg.NotifyCooldownS = int64(max(common.GetEnvOrDefault("USAGE_ANOMALY_COOLDOWN_HOURS", 6), 0)) * 3600
	return cfg
}

// usageAnomalyStoredConfig 后台在线配置的存储格式。
type usageAnomalyStoredConfig struct {
	Values    map[string]any `json:"values"`
	UpdatedAt int64          `json:"updated_at"`
	UpdatedBy string         `json:"updated_by"`
}

func loadUsageAnomalyStoredConfig() (usageAnomalyStoredConfig, string, error) {
	common.OptionMapRWMutex.RLock()
	raw := common.OptionMap[UsageAnomalyConfigOptionKey]
	common.OptionMapRWMutex.RUnlock()
	var stored usageAnomalyStoredConfig
	if strings.TrimSpace(raw) == "" {
		return stored, raw, nil
	}
	if err := common.UnmarshalJsonStr(raw, &stored); err != nil {
		return usageAnomalyStoredConfig{}, raw, fmt.Errorf("parse %s: %w", UsageAnomalyConfigOptionKey, err)
	}
	return stored, raw, nil
}

// usageAnomalyConfig 生效的配置：默认值叠加后台在线配置。检测和看板用同一份，看板的「偏离」才和推送口径一致。
// 后台配置读不了或有不认识的项时跳过那部分，其余照常生效，错误一并返回。
func usageAnomalyConfig() (usageanomaly.Config, string, []error) {
	base := usageAnomalyBaseConfig()
	stored, raw, err := loadUsageAnomalyStoredConfig()
	if err != nil {
		return base, raw, []error{err}
	}
	cfg, errs := usageanomaly.ApplySettings(base, stored.Values)
	return cfg, raw, errs
}

// UsageAnomalyConfigView 后台配置页的数据。
type UsageAnomalyConfigView struct {
	Fields    []usageanomaly.SettingState `json:"fields"`
	UpdatedAt int64                       `json:"updated_at"`
	UpdatedBy string                      `json:"updated_by"`
}

// GetUsageAnomalyConfigView 每个配置项的默认值、生效值。
func GetUsageAnomalyConfigView() UsageAnomalyConfigView {
	base := usageAnomalyBaseConfig()
	cfg, _, _ := usageAnomalyConfig()
	stored, _, _ := loadUsageAnomalyStoredConfig()
	return UsageAnomalyConfigView{
		Fields:    usageanomaly.SettingStates(base, cfg),
		UpdatedAt: stored.UpdatedAt,
		UpdatedBy: stored.UpdatedBy,
	}
}

// UpdateUsageAnomalyConfig 用 values 整体替换后台配置（没列出的项回到默认值），返回实际改了哪些。
// 有一项不合法就整体拒绝、原配置不动；没有实际变化时不写库。
func UpdateUsageAnomalyConfig(values map[string]any, operator string, now time.Time) ([]string, error) {
	base := usageAnomalyBaseConfig()
	current, _, _ := usageAnomalyConfig()
	normalized, next, err := usageanomaly.ValidateSettings(base, values)
	if err != nil {
		return nil, err
	}
	changes := usageanomaly.DescribeSettingChanges(current, next)
	if len(changes) == 0 {
		return nil, nil
	}
	data, err := common.Marshal(usageAnomalyStoredConfig{Values: normalized, UpdatedAt: now.Unix(), UpdatedBy: operator})
	if err != nil {
		return nil, err
	}
	if err := model.UpdateOption(UsageAnomalyConfigOptionKey, string(data)); err != nil {
		return nil, err
	}
	return changes, nil
}

type usageAnomalyMonitor struct {
	cfg              usageanomaly.Config
	configRaw        string
	baselineKey      string
	baselineRows     []usageanomaly.Usage
	baselineActivity []usageanomaly.Activity
	knownIPs         map[int]map[string]bool
	knownIPsEnd      int64
	knownIPsAt       int64
}

// StartUsageAnomalyMonitor 启动用量异常监测循环（仅主节点）。
func StartUsageAnomalyMonitor() {
	if !common.IsMasterNode {
		return
	}
	if !common.GetEnvOrDefaultBool("USAGE_ANOMALY_ENABLED", true) {
		common.SysLog("usage anomaly monitor disabled by USAGE_ANOMALY_ENABLED")
		return
	}
	interval := time.Duration(max(common.GetEnvOrDefault("USAGE_ANOMALY_INTERVAL_MINUTES", 10), 1)) * time.Minute
	m := &usageAnomalyMonitor{}
	go func() {
		// 等各节点把启动前的用量缓存落库后再跑第一轮
		time.Sleep(3 * time.Minute)
		for {
			m.runSafely(time.Now())
			time.Sleep(interval)
		}
	}()
}

func (m *usageAnomalyMonitor) runSafely(now time.Time) {
	defer func() {
		if r := recover(); r != nil {
			common.SysError(fmt.Sprintf("usage anomaly monitor panic: %v", r))
		}
	}()
	if err := m.run(now); err != nil {
		common.SysError("usage anomaly monitor: " + err.Error())
	}
}

func (m *usageAnomalyMonitor) run(now time.Time) error {
	// 每轮重读配置：后台改了下一轮就生效。配置有问题只在它变化时记一次日志。
	cfg, raw, errs := usageAnomalyConfig()
	if raw != m.configRaw {
		for _, err := range errs {
			common.SysError("usage anomaly config: " + err.Error())
		}
		m.configRaw = raw
	}
	m.cfg = cfg
	local := now.In(cfg.Location)
	todayStart := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, cfg.Location).Unix()
	baselineKey := fmt.Sprintf("%s/%d/%d", local.Format("20060102"), cfg.BaselineDays, cfg.ActivityBaselineDays)

	// 基线（今天以前）每天只读一次（后台改了基线天数也重读），今天的数据每轮重读
	if m.baselineKey != baselineKey {
		rows, err := model.LoadUsageForAnomaly(todayStart-int64(cfg.BaselineDays)*86400, todayStart)
		if err != nil {
			return fmt.Errorf("load baseline usage: %w", err)
		}
		activity, err := model.LoadActivityForAnomaly(todayStart-int64(cfg.ActivityBaselineDays)*86400, todayStart, 0)
		if err != nil {
			return fmt.Errorf("load baseline activity: %w", err)
		}
		m.baselineRows, m.baselineActivity, m.baselineKey = rows, activity, baselineKey
	}
	todayRows, err := model.LoadUsageForAnomaly(todayStart, now.Unix()+3600)
	if err != nil {
		return fmt.Errorf("load today usage: %w", err)
	}
	todayActivity, err := model.LoadActivityForAnomaly(todayStart, now.Unix()+usageanomaly.ActivityBucketSeconds, 0)
	if err != nil {
		return fmt.Errorf("load today activity: %w", err)
	}
	activityRows := make([]usageanomaly.Activity, 0, len(m.baselineActivity)+len(todayActivity))
	activityRows = append(append(activityRows, m.baselineActivity...), todayActivity...)
	activity := usageanomaly.SummarizeActivity(cfg, todayStart, activityRows)
	rows := make([]usageanomaly.Usage, 0, len(m.baselineRows)+len(todayRows))
	rows = append(append(rows, m.baselineRows...), todayRows...)

	userIDs := map[int]bool{}
	tokenIDs := map[int]bool{}
	for _, r := range todayRows {
		userIDs[r.UserID] = true
		tokenIDs[r.TokenID] = true
	}
	for uid := range activity {
		userIDs[uid] = true
	}

	// 已知登录 IP 每小时刷新一次；审计事件从已知 IP 的截止点读起，两段首尾相接，不漏不重。
	// 往前读到换人迹象的窗口，用量异常才能和几天前的新 IP 登录、改资料对上。
	lookback := now.Unix() - max(cfg.TargetUpdateWindowS, cfg.IdentityWindowS) - 3600
	if m.knownIPs == nil || now.Unix()-m.knownIPsAt >= 3600 {
		known, err := model.LoadKnownLoginIPs(lookback-90*86400, lookback)
		if err != nil {
			return fmt.Errorf("load known login ips: %w", err)
		}
		m.knownIPs, m.knownIPsEnd, m.knownIPsAt = known, lookback, now.Unix()
	}
	events, err := model.LoadAuditEventsForAnomaly(m.knownIPsEnd)
	if err != nil {
		return fmt.Errorf("load audit events: %w", err)
	}
	for _, e := range events {
		userIDs[e.UserID] = true
		if e.TargetUserID > 0 {
			userIDs[e.TargetUserID] = true
		}
	}

	users, err := model.LoadUsersForAnomaly(mapKeys(userIDs))
	if err != nil {
		return fmt.Errorf("load users: %w", err)
	}
	tokenCreated, err := model.LoadTokenCreatedForAnomaly(mapKeys(tokenIDs))
	if err != nil {
		return fmt.Errorf("load tokens: %w", err)
	}

	auditFindings := usageanomaly.DetectAudit(cfg, events, m.knownIPs, users)
	identity := usageanomaly.IdentitySignalsFromAudit(cfg, auditFindings)
	findings := usageanomaly.Detect(now, cfg, users, tokenCreated, rows, activity, identity)
	findings = append(findings, auditFindings...)
	if len(findings) == 0 {
		return nil
	}
	return m.persistAndNotify(now, findings)
}

func (m *usageAnomalyMonitor) persistAndNotify(now time.Time, findings []usageanomaly.Finding) error {
	// 仅周期扫描需要判断是否首次补记历史事件。实时拦截不查全表，也不静默第一条。
	bootstrap := false
	isRealtimeRule := len(findings) == 1 && (findings[0].Rule == usageanomaly.RuleAntiDistill || findings[0].Rule == usageanomaly.RuleRequestGuard)
	if !isRealtimeRule {
		existing, err := model.CountUsageAnomalyEvents()
		if err != nil {
			return fmt.Errorf("count events: %w", err)
		}
		bootstrap = existing == 0
	}

	cfg := m.cfg
	notifier := newUsageAnomalyNotifier(cfg)
	cooldown := cfg.NotifyCooldownS
	var outgoing []*model.UsageAnomalyEvent
	var outgoingFindings []usageanomaly.Finding
	sentThisRun := map[int]bool{}
	for _, f := range findings {
		evidence, err := common.Marshal(f.Evidence)
		if err != nil {
			evidence = []byte("{}")
		}
		ev := &model.UsageAnomalyEvent{
			DedupeKey:     f.DedupeKey,
			UserId:        f.UserID,
			Username:      truncateRunes(f.Username, 64),
			Rule:          string(f.Rule),
			Severity:      string(f.Severity),
			Summary:       f.Summary,
			Evidence:      string(evidence),
			ObservedQuota: f.ObservedQuota,
			BaselineQuota: f.BaselineQuota,
			WindowStart:   f.WindowStart,
			WindowEnd:     f.WindowEnd,
		}
		inserted, err := model.InsertUsageAnomalyEventIfAbsent(ev)
		if err != nil {
			common.SysError("usage anomaly: insert event: " + err.Error())
			continue
		}
		if !inserted {
			continue
		}
		if f.Rule == usageanomaly.RuleAntiDistill {
			// 插入成功的节点独占本次通知，不套用周期扫描的级别和冷却策略。
			notifier.notifyDistill(ev, f.Evidence, cfg.Location)
			continue
		}
		if f.Rule == usageanomaly.RuleRequestGuard {
			notifier.notifyRequestGuard(ev, f.Evidence, cfg.Location)
			continue
		}
		common.SysLog(fmt.Sprintf("usage anomaly [%s] %s %s: %s", f.Severity, f.Rule, f.Username, f.Summary))

		status := model.UsageAnomalyNotifyPending
		switch {
		case bootstrap:
			status = model.UsageAnomalyNotifySuppressed
		case !isUsageRule(f.Rule) && f.WindowEnd < now.Unix()-usageAnomalyAuditPushMaxAgeS:
			status = model.UsageAnomalyNotifySuppressed
		case !notifier.enabled():
			status = model.UsageAnomalyNotifySkipped
		case f.Rule == usageanomaly.RuleConfigChange:
			// 改监测规则必推，不看最低推送级别
		case usageanomaly.SeverityRank(f.Severity) < usageanomaly.SeverityRank(notifier.minSeverity):
			status = model.UsageAnomalyNotifySkipped
		case f.Severity == usageanomaly.SeverityWarn && isUsageRule(f.Rule) && cooldown > 0 && !sentThisRun[f.UserID]:
			last, err := model.LastUsageAnomalyNotifiedAt(f.UserID, usageAnomalyUsageRules)
			if err == nil && last > 0 && now.Unix()-last < cooldown {
				status = model.UsageAnomalyNotifySuppressed
			}
		}
		if status != model.UsageAnomalyNotifyPending {
			_ = model.UpdateUsageAnomalyNotify(ev.Id, status, 0)
			continue
		}
		outgoing = append(outgoing, ev)
		outgoingFindings = append(outgoingFindings, f)
		sentThisRun[f.UserID] = true
		// 先记为已推送：冷却期从这一刻算起；同一轮里同一用户的其余发现合进同一条消息
		_ = model.UpdateUsageAnomalyNotify(ev.Id, model.UsageAnomalyNotifySent, now.Unix())
	}
	if len(outgoing) == 0 {
		return nil
	}

	status := model.UsageAnomalyNotifySent
	if err := notifier.send(formatUsageAnomalyMessages(cfg, outgoingFindings, notifier.mention)); err != nil {
		common.SysError("usage anomaly: telegram: " + err.Error())
		status = model.UsageAnomalyNotifyFailed
	}
	if status != model.UsageAnomalyNotifySent {
		for _, ev := range outgoing {
			_ = model.UpdateUsageAnomalyNotify(ev.Id, status, 0)
		}
	}
	return nil
}

func isUsageRule(rule usageanomaly.Rule) bool {
	for _, r := range usageAnomalyUsageRules {
		if r == string(rule) {
			return true
		}
	}
	return false
}

// formatUsageAnomalyMessages 同一用户同一轮的发现合成一条消息；超过 5 个用户时整轮合成一条，避免刷屏。
func formatUsageAnomalyMessages(cfg usageanomaly.Config, findings []usageanomaly.Finding, mention string) []string {
	site := strings.TrimPrefix(strings.TrimPrefix(system_setting.ServerAddress, "https://"), "http://")
	type group struct {
		userID   int
		username string
		top      usageanomaly.Severity
		items    []usageanomaly.Finding
	}
	var groups []*group
	byUser := map[int]*group{}
	for _, f := range findings {
		g := byUser[f.UserID]
		if g == nil {
			g = &group{userID: f.UserID, username: f.Username}
			byUser[f.UserID] = g
			groups = append(groups, g)
		}
		if usageanomaly.SeverityRank(f.Severity) > usageanomaly.SeverityRank(g.top) {
			g.top = f.Severity
		}
		g.items = append(g.items, f)
	}

	if len(groups) > 5 {
		var b strings.Builder
		tail := ""
		fmt.Fprintf(&b, "🚨 用量异常：%d 个用户 %d 条 · %s\n", len(groups), len(findings), site)
		for i, f := range findings {
			if f.Severity == usageanomaly.SeverityCritical && mention != "" {
				tail = "\n" + mention
			}
			if i < 15 {
				fmt.Fprintf(&b, "%s %s｜%s｜%s\n", severityIcon(f.Severity), f.Username, UsageAnomalyRuleLabel(string(f.Rule)), f.Summary)
			}
		}
		if len(findings) > 15 {
			fmt.Fprintf(&b, "……其余 %d 条见后台\n", len(findings)-15)
		}
		return []string{strings.TrimRight(b.String(), "\n") + tail}
	}

	msgs := make([]string, 0, len(groups))
	for _, g := range groups {
		var b strings.Builder
		fmt.Fprintf(&b, "%s %s · 用量异常\n站点：%s\n用户：%s (#%d)\n", severityIcon(g.top), severityLabel(g.top), site, g.username, g.userID)
		for _, f := range g.items {
			start := time.Unix(f.WindowStart, 0).In(cfg.Location).Format("01-02 15:04")
			end := time.Unix(f.WindowEnd, 0).In(cfg.Location).Format("15:04")
			fmt.Fprintf(&b, "· [%s] %s（%s–%s）\n", UsageAnomalyRuleLabel(string(f.Rule)), f.Summary, start, end)
		}
		msg := strings.TrimRight(b.String(), "\n")
		if g.top == usageanomaly.SeverityCritical && mention != "" {
			msg += "\n" + mention
		}
		msgs = append(msgs, msg)
	}
	return msgs
}

func severityIcon(s usageanomaly.Severity) string {
	switch s {
	case usageanomaly.SeverityCritical:
		return "🚨"
	case usageanomaly.SeverityWarn:
		return "⚠️"
	}
	return "ℹ️"
}

func severityLabel(s usageanomaly.Severity) string {
	switch s {
	case usageanomaly.SeverityCritical:
		return "严重"
	case usageanomaly.SeverityWarn:
		return "警告"
	}
	return "提示"
}

type usageAnomalyNotifier struct {
	token       string
	chatID      string
	mention     string
	minSeverity usageanomaly.Severity
	client      *http.Client
}

func newUsageAnomalyNotifier(cfg usageanomaly.Config) *usageAnomalyNotifier {
	minSev := cfg.NotifyMinSeverity
	if usageanomaly.SeverityRank(minSev) == 0 {
		minSev = usageanomaly.SeverityWarn
	}
	return &usageAnomalyNotifier{
		token:       strings.TrimSpace(os.Getenv("USAGE_ANOMALY_TG_BOT_TOKEN")),
		chatID:      strings.TrimSpace(os.Getenv("USAGE_ANOMALY_TG_CHAT_ID")),
		mention:     cfg.NotifyMention,
		minSeverity: minSev,
		client:      &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}},
	}
}

func (n *usageAnomalyNotifier) enabled() bool {
	return n.token != "" && n.chatID != ""
}

func (n *usageAnomalyNotifier) send(messages []string) error {
	for _, text := range messages {
		form := url.Values{"chat_id": {n.chatID}, "text": {text}, "disable_web_page_preview": {"true"}}
		resp, err := n.client.PostForm(usageAnomalyTelegramAPI+"/bot"+n.token+"/sendMessage", form)
		if err != nil {
			// 错误信息里带着请求 URL，要把 bot token 抹掉再记日志
			return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), n.token, "***"))
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("telegram status %d: %s", resp.StatusCode, strings.ReplaceAll(string(body), n.token, "***"))
		}
	}
	return nil
}

func mapKeys(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
