package model

import (
	"errors"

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
	var existing UsageAnomalyEvent
	err := DB.Select("id").Where("dedupe_key = ?", ev.DedupeKey).First(&existing).Error
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	ev.CreatedAt = common.GetTimestamp()
	if err := DB.Create(ev).Error; err != nil {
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
	type row struct {
		UserId    int
		ModelName string
		TokenId   int
		CreatedAt int64
		Quota     int64
		Count     int64
	}
	var rows []row
	err := DB.Table("quota_data").
		Select("user_id, model_name, token_id, created_at, sum(quota) as quota, sum(count) as count").
		Where("created_at >= ? AND created_at < ?", start, end).
		Group("user_id, model_name, token_id, created_at").
		Scan(&rows).Error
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
