package model

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/usageanomaly"
	"gorm.io/gorm"
)

// 用量异常事件的推送状态。
const (
	UsageAnomalyNotifyPending    = 0 // 待推送
	UsageAnomalyNotifySent       = 1 // 已推送
	UsageAnomalyNotifySuppressed = 2 // 冷却期内 / 首次启动静默，未推送
	UsageAnomalyNotifySkipped    = 3 // 低于推送级别或未配置推送
	UsageAnomalyNotifyFailed     = 4 // 推送失败
)

// 用量异常事件的处理状态。
const (
	UsageAnomalyStatusOpen          = 0
	UsageAnomalyStatusResolved      = 1
	UsageAnomalyStatusFalsePositive = 2
)

// UsageAnomalyEvent 一条用量异常（防盗刷）检测结果，按 DedupeKey 去重。
type UsageAnomalyEvent struct {
	Id            int    `json:"id"`
	DedupeKey     string `json:"dedupe_key" gorm:"size:191;uniqueIndex"`
	UserId        int    `json:"user_id" gorm:"index"`
	Username      string `json:"username" gorm:"size:64;default:''"`
	Rule          string `json:"rule" gorm:"size:32;index"`
	Severity      string `json:"severity" gorm:"size:16;index"`
	Summary       string `json:"summary" gorm:"type:text"`
	Evidence      string `json:"evidence" gorm:"type:text"`
	ObservedQuota int64  `json:"observed_quota" gorm:"bigint;default:0"`
	BaselineQuota int64  `json:"baseline_quota" gorm:"bigint;default:0"`
	WindowStart   int64  `json:"window_start" gorm:"bigint"`
	WindowEnd     int64  `json:"window_end" gorm:"bigint"`
	NotifyStatus  int    `json:"notify_status" gorm:"default:0"`
	NotifiedAt    int64  `json:"notified_at" gorm:"bigint;default:0"`
	Status        int    `json:"status" gorm:"default:0;index"`
	HandledBy     string `json:"handled_by" gorm:"size:64;default:''"`
	HandledAt     int64  `json:"handled_at" gorm:"bigint;default:0"`
	Note          string `json:"note" gorm:"size:255;default:''"`
	CreatedAt     int64  `json:"created_at" gorm:"bigint;index"`
}

// CountUsageAnomalyEvents 事件总数，用于判断是否首次启动。
func CountUsageAnomalyEvents() (int64, error) {
	var n int64
	err := DB.Model(&UsageAnomalyEvent{}).Count(&n).Error
	return n, err
}

// InsertUsageAnomalyEventIfAbsent 按 DedupeKey 插入；已存在时返回 false。
func InsertUsageAnomalyEventIfAbsent(ev *UsageAnomalyEvent) (bool, error) {
	if ev.Rule != string(usageanomaly.RuleAntiDistill) && ev.Rule != string(usageanomaly.RuleRequestGuard) {
		return insertUsageAnomalyEvent(DB, ev)
	}
	// 两地 Redis 独立，按用户锁串行化首次写入，避免跨节点或跨整十分钟边界重复告警。
	var inserted bool
	err := DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := lockForUpdate(tx).Select("id").First(&user, ev.UserId).Error; err != nil {
			return err
		}
		var recent UsageAnomalyEvent
		err := tx.Select("id").Where("user_id = ? AND rule = ? AND created_at > ?", ev.UserId, ev.Rule, common.GetTimestamp()-600).Take(&recent).Error
		if err == nil {
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		inserted, err = insertUsageAnomalyEvent(tx, ev)
		return err
	})
	return inserted && err == nil, err
}

func insertUsageAnomalyEvent(db *gorm.DB, ev *UsageAnomalyEvent) (bool, error) {
	var existing UsageAnomalyEvent
	err := db.Select("id").Where("dedupe_key = ?", ev.DedupeKey).First(&existing).Error
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	ev.CreatedAt = common.GetTimestamp()
	if err := db.Create(ev).Error; err != nil {
		return false, err
	}
	return true, nil
}

// UpdateUsageAnomalyNotify 记录推送结果。
func UpdateUsageAnomalyNotify(id int, status int, at int64) error {
	return DB.Model(&UsageAnomalyEvent{}).Where("id = ?", id).
		Updates(map[string]interface{}{"notify_status": status, "notified_at": at}).Error
}

// LastUsageAnomalyNotifiedAt 某用户在给定规则里最近一次成功推送的时间，没有返回 0。
func LastUsageAnomalyNotifiedAt(userId int, rules []string) (int64, error) {
	var ev UsageAnomalyEvent
	err := DB.Select("notified_at").
		Where("user_id = ? AND rule IN ? AND notify_status = ?", userId, rules, UsageAnomalyNotifySent).
		Order("notified_at desc").Limit(1).Find(&ev).Error
	return ev.NotifiedAt, err
}

// LoadUsageForAnomaly 读 [start, end) 内的小时用量，按用户 / 模型 / 令牌 / 小时汇总（合并渠道、分组、节点维度）。
func LoadUsageForAnomaly(start, end int64) ([]usageanomaly.Usage, error) {
	return loadAnomalyUsage(start, end, 0, true)
}

// LoadUsageOverviewForAnomaly 看板总览用：按用户 / 模型 / 小时汇总，不分令牌，行数少一截。
func LoadUsageOverviewForAnomaly(start, end int64) ([]usageanomaly.Usage, error) {
	return loadAnomalyUsage(start, end, 0, false)
}

// LoadUserUsageForAnomaly 单个用户的小时用量（按令牌汇总），看板用户画像用。
func LoadUserUsageForAnomaly(userId int, start, end int64) ([]usageanomaly.Usage, error) {
	return loadAnomalyUsage(start, end, userId, true)
}

func loadAnomalyUsage(start, end int64, userId int, byToken bool) ([]usageanomaly.Usage, error) {
	type row struct {
		UserId    int
		ModelName string
		TokenId   int
		CreatedAt int64
		Quota     int64
		Count     int64
	}
	cols := "user_id, model_name, created_at"
	if byToken {
		cols = "user_id, model_name, token_id, created_at"
	}
	query := DB.Table("quota_data").
		Select(cols+", sum(quota) as quota, sum(count) as count").
		Where("created_at >= ? AND created_at < ?", start, end)
	if userId > 0 {
		query = query.Where("user_id = ?", userId)
	}
	var rows []row
	err := query.Group(cols).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]usageanomaly.Usage, 0, len(rows))
	for _, r := range rows {
		out = append(out, usageanomaly.Usage{
			UserID: r.UserId, Model: r.ModelName, TokenID: r.TokenId,
			Hour: r.CreatedAt, Quota: r.Quota, Count: r.Count,
		})
	}
	return out, nil
}

// LoadActivityForAnomaly 从消费日志读 [start, end) 内每个用户每 10 分钟的请求数、流式请求数与输入 token。
// userId > 0 时只读该用户。分桶用整数取模，SQLite / MySQL / PostgreSQL（及 ClickHouse 日志库）通用。
func LoadActivityForAnomaly(start, end int64, userId int) ([]usageanomaly.Activity, error) {
	type row struct {
		UserId       int
		Bucket       int64
		Count        int64
		Stream       int64
		PromptTokens int64
	}
	bucket := fmt.Sprintf("(created_at - created_at %% %d)", usageanomaly.ActivityBucketSeconds)
	query := LOG_DB.Table("logs").
		Select("user_id, "+bucket+" AS bucket, COUNT(*) AS count, "+
			"SUM(CASE WHEN is_stream THEN 1 ELSE 0 END) AS stream, SUM(prompt_tokens) AS prompt_tokens").
		Where("created_at >= ? AND created_at < ? AND type = ?", start, end, LogTypeConsume)
	if userId > 0 {
		query = query.Where("user_id = ?", userId)
	}
	var rows []row
	if err := query.Group("user_id, " + bucket).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]usageanomaly.Activity, 0, len(rows))
	for _, r := range rows {
		out = append(out, usageanomaly.Activity{
			UserID: r.UserId, Bucket: r.Bucket, Count: r.Count, Stream: r.Stream, PromptTokens: r.PromptTokens,
		})
	}
	return out, nil
}

// LoadUsersForAnomaly 读用户名、角色、注册时间（含已删除用户，盗刷后删号也要能对上）。
func LoadUsersForAnomaly(ids []int) (map[int]usageanomaly.User, error) {
	out := map[int]usageanomaly.User{}
	if len(ids) == 0 {
		return out, nil
	}
	type row struct {
		Id        int
		Username  string
		Role      int
		CreatedAt int64
	}
	for start := 0; start < len(ids); start += 500 {
		end := min(start+500, len(ids))
		var rows []row
		if err := DB.Unscoped().Model(&User{}).Select("id, username, role, created_at").
			Where("id IN ?", ids[start:end]).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[r.Id] = usageanomaly.User{ID: r.Id, Username: r.Username, Role: r.Role, CreatedAt: r.CreatedAt}
		}
	}
	return out, nil
}

// LoadTokenCreatedForAnomaly 读令牌创建时间。
func LoadTokenCreatedForAnomaly(ids []int) (map[int]int64, error) {
	out := map[int]int64{}
	if len(ids) == 0 {
		return out, nil
	}
	type row struct {
		Id          int
		CreatedTime int64
	}
	for start := 0; start < len(ids); start += 500 {
		end := min(start+500, len(ids))
		var rows []row
		if err := DB.Unscoped().Model(&Token{}).Select("id, created_time").
			Where("id IN ?", ids[start:end]).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[r.Id] = r.CreatedTime
		}
	}
	return out, nil
}

// UsageAnomalyTokenInfo 看板展示用的令牌信息。
type UsageAnomalyTokenInfo struct {
	Name        string `json:"name"`
	CreatedTime int64  `json:"created_time"`
	Deleted     bool   `json:"deleted"`
}

// LoadTokenInfoForAnomaly 读令牌名称与创建时间（含已删除令牌）。
func LoadTokenInfoForAnomaly(ids []int) (map[int]UsageAnomalyTokenInfo, error) {
	out := map[int]UsageAnomalyTokenInfo{}
	if len(ids) == 0 {
		return out, nil
	}
	var tokens []Token
	if err := DB.Unscoped().Select("id, name, created_time, deleted_at").Where("id IN ?", ids).Find(&tokens).Error; err != nil {
		return nil, err
	}
	for _, t := range tokens {
		out[t.Id] = UsageAnomalyTokenInfo{Name: t.Name, CreatedTime: t.CreatedTime, Deleted: t.DeletedAt.Valid}
	}
	return out, nil
}

// UsageAnomalyEventQuery 预警列表的筛选条件；Status < 0 表示全部状态。
type UsageAnomalyEventQuery struct {
	Status   int
	Severity string // 单个级别，或逗号分隔的多个
	Rule     string
	Keyword  string // 用户名模糊匹配
	UserId   int
}

// usageAnomalySeverityOrder 严重 → 警告 → 提示，三库通用的 CASE 排序。
const usageAnomalySeverityOrder = "CASE severity WHEN 'critical' THEN 0 WHEN 'warn' THEN 1 ELSE 2 END"

// ListUsageAnomalyEvents 分页查询预警：严重的排前面，同级别按时间倒序。
func ListUsageAnomalyEvents(q UsageAnomalyEventQuery, offset, limit int) ([]UsageAnomalyEvent, int64, error) {
	query := DB.Model(&UsageAnomalyEvent{})
	if q.Status >= 0 {
		query = query.Where("status = ?", q.Status)
	}
	if q.Severity != "" {
		// 可传多个级别，逗号分隔（看板默认只看 critical,warn）
		query = query.Where("severity IN ?", strings.Split(q.Severity, ","))
	}
	if q.Rule != "" {
		query = query.Where("rule = ?", q.Rule)
	}
	if q.UserId > 0 {
		query = query.Where("user_id = ?", q.UserId)
	}
	if q.Keyword != "" {
		query = query.Where("username LIKE ?", "%"+q.Keyword+"%")
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var events []UsageAnomalyEvent
	err := query.Order(usageAnomalySeverityOrder).Order("id desc").Offset(offset).Limit(limit).Find(&events).Error
	return events, total, err
}

// UsageAnomalySeverityStat 某个级别的预警数量。
type UsageAnomalySeverityStat struct {
	Severity string `json:"severity"`
	Count    int64  `json:"count"`
	Oldest   int64  `json:"oldest"`
}

// UsageAnomalyOpenStats 待处理预警按级别统计（含最早一条的时间）。
func UsageAnomalyOpenStats() ([]UsageAnomalySeverityStat, error) {
	var stats []UsageAnomalySeverityStat
	err := DB.Model(&UsageAnomalyEvent{}).
		Select("severity, count(*) as count, min(created_at) as oldest").
		Where("status = ?", UsageAnomalyStatusOpen).
		Group("severity").Scan(&stats).Error
	return stats, err
}

// UsageAnomalyNewStats since 之后新增的预警按级别统计。
func UsageAnomalyNewStats(since int64) ([]UsageAnomalySeverityStat, error) {
	var stats []UsageAnomalySeverityStat
	err := DB.Model(&UsageAnomalyEvent{}).
		Select("severity, count(*) as count, min(created_at) as oldest").
		Where("created_at >= ?", since).
		Group("severity").Scan(&stats).Error
	return stats, err
}

// UsageAnomalyOpenCountsByUser 每个用户的待处理预警数，按级别分开。
func UsageAnomalyOpenCountsByUser() (map[int]map[string]int64, error) {
	type row struct {
		UserId   int
		Severity string
		Count    int64
	}
	var rows []row
	err := DB.Model(&UsageAnomalyEvent{}).
		Select("user_id, severity, count(*) as count").
		Where("status = ?", UsageAnomalyStatusOpen).
		Group("user_id, severity").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := map[int]map[string]int64{}
	for _, r := range rows {
		if out[r.UserId] == nil {
			out[r.UserId] = map[string]int64{}
		}
		out[r.UserId][r.Severity] = r.Count
	}
	return out, nil
}

// ErrUsageAnomalyEventNotFound 预警不存在。
var ErrUsageAnomalyEventNotFound = errors.New("usage anomaly event not found")

// HandleUsageAnomalyEvent 标记预警的处理状态；改回待处理时清空处理人与备注。
func HandleUsageAnomalyEvent(id int, status int, handledBy string, note string, at int64) (*UsageAnomalyEvent, error) {
	var ev UsageAnomalyEvent
	if err := DB.First(&ev, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUsageAnomalyEventNotFound
		}
		return nil, err
	}
	updates := map[string]interface{}{"status": status, "handled_by": handledBy, "handled_at": at, "note": note}
	if status == UsageAnomalyStatusOpen {
		updates = map[string]interface{}{"status": status, "handled_by": "", "handled_at": int64(0), "note": ""}
	}
	if err := DB.Model(&ev).Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := DB.First(&ev, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &ev, nil
}

// LoadAuditEventsForAnomaly 读 since 之后的管理审计与登录日志。
func LoadAuditEventsForAnomaly(since int64) ([]usageanomaly.AuditEvent, error) {
	var logs []Log
	err := LOG_DB.Select("id, user_id, username, created_at, type, ip, other").
		Where("created_at >= ? AND type IN ?", since, []int{LogTypeManage, LogTypeLogin}).
		Order("id asc").Find(&logs).Error
	if err != nil {
		return nil, err
	}
	out := make([]usageanomaly.AuditEvent, 0, len(logs))
	for _, l := range logs {
		ev := usageanomaly.AuditEvent{
			LogID: l.Id, Type: l.Type, UserID: l.UserId, Username: l.Username,
			IP: l.Ip, CreatedAt: l.CreatedAt, Params: map[string]any{},
		}
		var other struct {
			Op struct {
				Action string         `json:"action"`
				Params map[string]any `json:"params"`
			} `json:"op"`
		}
		if l.Other != "" && common.UnmarshalJsonStr(l.Other, &other) == nil {
			ev.Action = other.Op.Action
			if other.Op.Params != nil {
				ev.Params = other.Op.Params
			}
		}
		if target, ok := ev.Params["target_user_id"]; ok {
			ev.TargetUserID = anyToInt(target)
		}
		out = append(out, ev)
	}
	return out, nil
}

// LoadKnownLoginIPs 读 [start, end) 内每个用户登录过的 IP。
func LoadKnownLoginIPs(start, end int64) (map[int]map[string]bool, error) {
	type row struct {
		UserId int
		Ip     string
	}
	var rows []row
	err := LOG_DB.Table("logs").Select("DISTINCT user_id, ip").
		Where("created_at >= ? AND created_at < ? AND type = ? AND ip <> ''", start, end, LogTypeLogin).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := map[int]map[string]bool{}
	for _, r := range rows {
		if out[r.UserId] == nil {
			out[r.UserId] = map[string]bool{}
		}
		out[r.UserId][r.Ip] = true
	}
	return out, nil
}

func anyToInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case string:
		return common.String2Int(n)
	}
	return 0
}
