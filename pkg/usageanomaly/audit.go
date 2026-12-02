package usageanomaly

import (
	"fmt"
	"net"
	"sort"
	"strings"
	"time"
)

const (
	AuditTypeManage = 3
	AuditTypeLogin  = 7

	RoleAdmin = 10
	RoleRoot  = 100

	ActionTokenKeyView      = "token.key_view"
	ActionTokenKeyViewBatch = "token.key_view_batch"
)

// AuditEvent 一条管理审计（logs.type=3）或登录（logs.type=7）日志。
// 管理审计的 UserID 是操作者，被操作的用户在 TargetUserID。
type AuditEvent struct {
	LogID        int
	Type         int
	UserID       int
	Username     string
	Action       string
	TargetUserID int
	IP           string
	CreatedAt    int64
	Params       map[string]any
}

// adminOpActions 可配置处理方式的管理动作及其中文名：给账号加钱、造新号、改客户资料（含改密码）、提权。
// 每种动作推送 / 只进看板 / 不记录由 Config.AdminActions 决定。
var adminOpActions = map[string]string{
	"user.quota_add":      "给用户加额度",
	"user.quota_override": "直接改写用户额度",
	"user.create":         "新建用户",
	"redemption.create":   "生成兑换码",
	"user.update":         "修改用户资料（可能含密码）",
	"user.manage":         "管理用户（启停 / 提权 / 删除）",
	"user.delete":         "删除用户",
}

// DetectAudit 对一段审计事件跑审计类规则。
//
//   - admin_op     上面列出的管理动作按 Config.AdminActions 处理：推送报 warn、只进看板报 info、不记录跳过；
//     root 做的一律 info。
//   - config_change 有人改了监测规则：固定 critical。
//   - new_ip_login 登录 IP 所在网段（IPv4 /24、IPv6 /48）在该用户历史里没出现过：管理员按 Config.AdminNewIPLevel
//     报 warn 或 info；客户报 info，
//     若 TargetUpdateWindowS 内有管理员改过该客户资料（典型的「改密码后冒充客户登录」）升为 critical。
//     历史里一个 IP 都没有（首次登录）的客户不报。
//   - key_view_after_new_ip 新 IP 登录后 KeyViewAfterLoginS 内查看了完整 Key：warn，登录本身是 critical 时也为 critical。
//
// events 需要按时间升序，覆盖足够的回看窗口（让「先改资料后登录」能关联上）；
// knownIPs 是 events 之前的历史登录 IP（用户 → IP 集合），函数不会修改它。
// 审计类发现的去重键只含日志 ID，同一条日志无论被扫描几次只报一次。
func DetectAudit(cfg Config, events []AuditEvent, knownIPs map[int]map[string]bool, users map[int]User) []Finding {
	sorted := append([]AuditEvent(nil), events...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].CreatedAt != sorted[j].CreatedAt {
			return sorted[i].CreatedAt < sorted[j].CreatedAt
		}
		return sorted[i].LogID < sorted[j].LogID
	})

	seen := map[int]map[string]bool{}
	for uid, ips := range knownIPs {
		copied := make(map[string]bool, len(ips))
		for ip := range ips {
			copied[IPNetworkKey(ip)] = true
		}
		seen[uid] = copied
	}
	type loginMark struct {
		at  int64
		ip  string
		sev Severity
	}
	lastNewIPLogin := map[int]loginMark{}
	lastTargetUpdate := map[int]AuditEvent{}

	var findings []Finding
	for _, e := range sorted {
		switch e.Type {
		case AuditTypeLogin:
			if e.IP == "" {
				continue
			}
			ips := seen[e.UserID]
			if ips == nil {
				ips = map[string]bool{}
				seen[e.UserID] = ips
			}
			netKey := IPNetworkKey(e.IP)
			if ips[netKey] {
				continue
			}
			firstLogin := len(ips) == 0
			ips[netKey] = true
			role := users[e.UserID].Role
			if firstLogin && role < RoleAdmin {
				continue
			}
			f := Finding{
				UserID:      e.UserID,
				Username:    nameOf(e, users),
				Rule:        RuleNewIPLogin,
				Severity:    SeverityInfo,
				WindowStart: e.CreatedAt,
				WindowEnd:   e.CreatedAt,
				Summary:     fmt.Sprintf("从没见过的 IP %s 登录", e.IP),
				Evidence:    map[string]any{"ip": e.IP, "log_id": e.LogID, "role": role, "known_ip_count": len(ips) - 1},
				DedupeKey:   fmt.Sprintf("audit:%d:%s", e.LogID, RuleNewIPLogin),
			}
			if role >= RoleAdmin {
				if cfg.AdminNewIPLevel != LevelDashboard {
					f.Severity = SeverityWarn
				}
				f.Summary = "管理员" + f.Summary
			}
			if upd, ok := lastTargetUpdate[e.UserID]; ok && e.CreatedAt-upd.CreatedAt <= cfg.TargetUpdateWindowS {
				f.Severity = SeverityCritical
				f.Summary += fmt.Sprintf("；%s 前管理员 %s 修改过该账号（%s）",
					humanDuration(e.CreatedAt-upd.CreatedAt), nameOf(upd, users), adminOpActions[upd.Action])
				f.Evidence["preceding_admin_log_id"] = upd.LogID
				f.Evidence["preceding_admin"] = nameOf(upd, users)
			}
			findings = append(findings, f)
			lastNewIPLogin[e.UserID] = loginMark{at: e.CreatedAt, ip: e.IP, sev: f.Severity}

		case AuditTypeManage:
			if e.Action == ActionTokenKeyView || e.Action == ActionTokenKeyViewBatch {
				mark, ok := lastNewIPLogin[e.UserID]
				if !ok || e.CreatedAt-mark.at > cfg.KeyViewAfterLoginS {
					continue
				}
				sev := SeverityWarn
				if mark.sev == SeverityCritical {
					sev = SeverityCritical
				}
				findings = append(findings, Finding{
					UserID:      e.UserID,
					Username:    nameOf(e, users),
					Rule:        RuleKeyView,
					Severity:    sev,
					WindowStart: mark.at,
					WindowEnd:   e.CreatedAt,
					Summary: fmt.Sprintf("新 IP %s 登录 %s 后查看了完整 Key%s",
						mark.ip, humanDuration(e.CreatedAt-mark.at), keyViewNote(e.Params)),
					Evidence:  map[string]any{"ip": mark.ip, "view_ip": e.IP, "log_id": e.LogID, "params": e.Params},
					DedupeKey: fmt.Sprintf("audit:%d:%s", e.LogID, RuleKeyView),
				})
				continue
			}
			if e.Action == ActionConfigUpdate {
				findings = append(findings, configChangeFinding(e, users))
				continue
			}
			label, ok := adminOpActions[e.Action]
			if !ok {
				continue
			}
			if e.TargetUserID > 0 && (e.Action == "user.update" || e.Action == "user.manage") {
				lastTargetUpdate[e.TargetUserID] = e
			}
			policy, ok := cfg.AdminActions[e.Action]
			if !ok || policy.Level == LevelOff {
				continue
			}
			role := users[e.UserID].Role
			sev := SeverityWarn
			if role >= RoleRoot || policy.Level == LevelDashboard {
				sev = SeverityInfo
			}
			target := ""
			if e.TargetUserID > 0 {
				target = " → " + userLabel(e.TargetUserID, users)
			}
			findings = append(findings, Finding{
				UserID:      e.UserID,
				Username:    nameOf(e, users),
				Rule:        RuleAdminOp,
				Severity:    sev,
				WindowStart: e.CreatedAt,
				WindowEnd:   e.CreatedAt,
				Summary:     fmt.Sprintf("管理员 %s %s%s%s", nameOf(e, users), label, target, paramsNote(e.Params)),
				Evidence: map[string]any{
					"action": e.Action, "ip": e.IP, "log_id": e.LogID,
					"target_user_id": e.TargetUserID, "params": e.Params,
					"operator_root": role >= RoleRoot,
				},
				DedupeKey: fmt.Sprintf("audit:%d:%s", e.LogID, RuleAdminOp),
			})
		}
	}
	return findings
}

// IdentitySignalsFromAudit 从审计类发现里取出「换人迹象」，交给 Detect 和用量异常对照（每种都可在配置里关掉）：
//   - 管理员从没见过的 IP 登录，或客户在管理员改过账号后从新 IP 登录（new_ip_login）；
//     客户单纯换个 IP 登录不算：回放 59 天客户新 IP 登录有 119 次，大多是家宽 / 代理换 IP。
//   - 新 IP 登录后查看完整 Key（key_view）；
//   - 非 root 管理员对这个账号做了 Config.AdminActions 里标了 Identity 的操作（admin_change），默认是改资料、启停提权。
//     root 的日常操作不算；发兑换码、加额度默认也不算，否则客户充完值一用量大就会误报。
func IdentitySignalsFromAudit(cfg Config, findings []Finding) []IdentitySignal {
	var out []IdentitySignal
	for _, f := range findings {
		switch f.Rule {
		case RuleNewIPLogin:
			role, _ := f.Evidence["role"].(int)
			if !cfg.IdentityOn(IdentityNewIPLogin) || (role < RoleAdmin && f.Severity != SeverityCritical) {
				continue
			}
			out = append(out, IdentitySignal{UserID: f.UserID, Kind: IdentityNewIPLogin, At: f.WindowStart, Summary: f.Summary})
		case RuleKeyView:
			if !cfg.IdentityOn(IdentityKeyView) {
				continue
			}
			out = append(out, IdentitySignal{UserID: f.UserID, Kind: IdentityKeyView, At: f.WindowEnd, Summary: f.Summary})
		case RuleAdminOp:
			if !cfg.IdentityOn(IdentityAdminEdit) {
				continue
			}
			if root, _ := f.Evidence["operator_root"].(bool); root {
				continue
			}
			target, _ := f.Evidence["target_user_id"].(int)
			action, _ := f.Evidence["action"].(string)
			if target <= 0 || !cfg.AdminActions[action].Identity {
				continue
			}
			out = append(out, IdentitySignal{UserID: target, Kind: IdentityAdminEdit, At: f.WindowStart, Summary: f.Summary})
		}
	}
	return out
}

// configChangeFinding 监测规则被改：谁、从哪个 IP、改了哪些。
func configChangeFinding(e AuditEvent, users map[int]User) Finding {
	var changes []string
	if list, ok := e.Params["changes"].([]any); ok {
		for _, c := range list {
			if text, ok := c.(string); ok && text != "" {
				changes = append(changes, text)
			}
		}
	}
	summary := fmt.Sprintf("管理员 %s 修改了监测规则", nameOf(e, users))
	if e.IP != "" {
		summary += fmt.Sprintf("（IP %s）", e.IP)
	}
	if len(changes) > 0 {
		const shown = 8
		head := changes
		if len(head) > shown {
			head = head[:shown]
		}
		summary += "：" + strings.Join(head, "；")
		if len(changes) > shown {
			summary += fmt.Sprintf(" 等 %d 项", len(changes))
		}
	}
	return Finding{
		UserID:      e.UserID,
		Username:    nameOf(e, users),
		Rule:        RuleConfigChange,
		Severity:    SeverityCritical,
		WindowStart: e.CreatedAt,
		WindowEnd:   e.CreatedAt,
		Summary:     summary,
		Evidence:    map[string]any{"ip": e.IP, "log_id": e.LogID, "changes": changes},
		DedupeKey:   fmt.Sprintf("audit:%d:%s", e.LogID, RuleConfigChange),
	}
}

// IPNetworkKey 把 IP 归到网段（IPv4 /24、IPv6 /48），同一宽带 / 运营商内换 IP 不算新 IP。
func IPNetworkKey(ip string) string {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil {
		return ip
	}
	if v4 := parsed.To4(); v4 != nil {
		return v4.Mask(net.CIDRMask(24, 32)).String() + "/24"
	}
	return parsed.Mask(net.CIDRMask(48, 128)).String() + "/48"
}

func nameOf(e AuditEvent, users map[int]User) string {
	if e.Username != "" {
		return e.Username
	}
	return userLabel(e.UserID, users)
}

func userLabel(id int, users map[int]User) string {
	if u, ok := users[id]; ok && u.Username != "" {
		return fmt.Sprintf("%s(#%d)", u.Username, id)
	}
	return fmt.Sprintf("#%d", id)
}

func paramsNote(p map[string]any) string {
	for _, k := range []string{"quota", "to", "count", "action", "role"} {
		if v, ok := p[k]; ok && v != nil && fmt.Sprint(v) != "" {
			return fmt.Sprintf("（%s=%v）", k, v)
		}
	}
	return ""
}

func keyViewNote(p map[string]any) string {
	if name, ok := p["name"]; ok {
		return fmt.Sprintf("（令牌 %v #%v）", name, p["id"])
	}
	if count, ok := p["count"]; ok {
		return fmt.Sprintf("（批量 %v 个）", count)
	}
	return ""
}

func humanDuration(sec int64) string {
	d := time.Duration(sec) * time.Second
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", sec)
	}
	if d < time.Hour {
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
	return fmt.Sprintf("%.1f 小时", d.Hours())
}
