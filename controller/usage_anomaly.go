package controller

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/usageanomaly"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// 用量监测看板（防盗刷）：总览、用户画像、预警列表与处理。只对管理员开放。

// GetUsageAnomalyOverview GET /api/usage_anomaly/overview
func GetUsageAnomalyOverview(c *gin.Context) {
	now := time.Now()
	openByUser, err := model.UsageAnomalyOpenCountsByUser()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	include := make(map[int]bool, len(openByUser))
	for uid := range openByUser {
		if uid > 0 {
			include[uid] = true
		}
	}
	overview, err := service.UsageAnomalyOverview(now, include)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	openStats, err := model.UsageAnomalyOpenStats()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	newStats, err := model.UsageAnomalyNewStats(service.UsageAnomalyTodayStart(now))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	open := map[string]model.UsageAnomalySeverityStat{}
	for _, s := range openStats {
		open[s.Severity] = s
	}
	todayNew := map[string]int64{}
	for _, s := range newStats {
		todayNew[s.Severity] = s.Count
	}
	common.ApiSuccess(c, gin.H{
		"overview":            overview,
		"open":                open,
		"today_new":           todayNew,
		"open_alerts_by_user": openByUser,
	})
}

// GetUsageAnomalyUserProfile GET /api/usage_anomaly/users/:id
func GetUsageAnomalyUserProfile(c *gin.Context) {
	userId, err := strconv.Atoi(c.Param("id"))
	if err != nil || userId <= 0 {
		common.ApiErrorMsg(c, "invalid user id")
		return
	}
	profile, err := service.GetUsageAnomalyUserProfile(time.Now(), userId)
	if errors.Is(err, service.ErrUsageAnomalyUserNotFound) {
		common.ApiErrorMsg(c, "user not found")
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, profile)
}

// GetUsageAnomalyEvents GET /api/usage_anomaly/events?status=0&severity=&rule=&keyword=&user_id=&p=&page_size=
// status 不传默认只看待处理，传 all 看全部。
func GetUsageAnomalyEvents(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	query := model.UsageAnomalyEventQuery{
		Status:   model.UsageAnomalyStatusOpen,
		Severity: c.Query("severity"),
		Rule:     c.Query("rule"),
		Keyword:  strings.TrimSpace(c.Query("keyword")),
	}
	if status := c.Query("status"); status == "all" {
		query.Status = -1
	} else if status != "" {
		query.Status, _ = strconv.Atoi(status)
	}
	query.UserId, _ = strconv.Atoi(c.Query("user_id"))
	events, total, err := model.ListUsageAnomalyEvents(query, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(events)
	common.ApiSuccess(c, pageInfo)
}

// usageAnomalyHandleActions 每种处理结果对应一个审计 action，前端日志才能按动作出本地化文案。
var usageAnomalyHandleActions = map[int]string{
	model.UsageAnomalyStatusOpen:          "usage_anomaly.reopen",
	model.UsageAnomalyStatusResolved:      "usage_anomaly.resolve",
	model.UsageAnomalyStatusFalsePositive: "usage_anomaly.false_positive",
}

// HandleUsageAnomalyEvent PUT /api/usage_anomaly/events/:id  {status, note}
// 标记已处理 / 误报 / 改回待处理；每次都写管理审计，记下是谁标的。
func HandleUsageAnomalyEvent(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "invalid event id")
		return
	}
	var req struct {
		Status int    `json:"status"`
		Note   string `json:"note"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorMsg(c, "invalid request body")
		return
	}
	action, ok := usageAnomalyHandleActions[req.Status]
	if !ok {
		common.ApiErrorMsg(c, "invalid status")
		return
	}
	note := strings.TrimSpace(req.Note)
	if runes := []rune(note); len(runes) > 255 {
		note = string(runes[:255])
	}
	ev, err := model.HandleUsageAnomalyEvent(id, req.Status, c.GetString("username"), note, common.GetTimestamp())
	if errors.Is(err, model.ErrUsageAnomalyEventNotFound) {
		common.ApiErrorMsg(c, "event not found")
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	recordManageAuditFor(c, ev.UserId, action, map[string]interface{}{
		"id":       ev.Id,
		"rule":     ev.Rule,
		"severity": ev.Severity,
		"username": ev.Username,
		"note":     note,
	})
	common.ApiSuccess(c, ev)
}

// GetUsageAnomalyConfig GET /api/usage_anomaly/config 监测规则的每一项：默认值、当前值、是否改过。管理员可看。
func GetUsageAnomalyConfig(c *gin.Context) {
	view := service.GetUsageAnomalyConfigView()
	common.ApiSuccess(c, gin.H{
		"fields":     view.Fields,
		"updated_at": view.UpdatedAt,
		"updated_by": view.UpdatedBy,
		"can_edit":   c.GetInt("role") >= common.RoleRootUser,
	})
}

// UpdateUsageAnomalyConfig PUT /api/usage_anomaly/config 只有 root 能改。
// body.values 是全部改过的项（没列出的回到默认值）；有一项不合法就整体拒绝。
// 每次实际修改都写审计日志，主节点据此推送「监测规则被修改」。
func UpdateUsageAnomalyConfig(c *gin.Context) {
	var req struct {
		Values map[string]any `json:"values"`
	}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		common.ApiErrorMsg(c, "invalid request body")
		return
	}
	if req.Values == nil {
		req.Values = map[string]any{}
	}
	changes, err := service.UpdateUsageAnomalyConfig(req.Values, c.GetString("username"), time.Now())
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	if len(changes) > 0 {
		recordManageAudit(c, usageanomaly.ActionConfigUpdate, map[string]interface{}{
			"count":   len(changes),
			"changes": changes,
		})
	}
	view := service.GetUsageAnomalyConfigView()
	common.ApiSuccess(c, gin.H{
		"fields":     view.Fields,
		"updated_at": view.UpdatedAt,
		"updated_by": view.UpdatedBy,
		"can_edit":   true,
		"changes":    changes,
	})
}
