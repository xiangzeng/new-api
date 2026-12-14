package service

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/usageanomaly"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
)

type antiDistillConfig struct {
	mode                      string
	rpm, maxInput             int
	exemptUsers, exemptTokens map[int]bool
}

func distillIDSet(raw string) map[int]bool {
	ids := make(map[int]bool)
	for _, s := range strings.Split(raw, ",") {
		if id, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && id > 0 {
			ids[id] = true
		}
	}
	return ids
}

func loadAntiDistillConfig() antiDistillConfig {
	cfg := antiDistillConfig{
		mode:         strings.ToLower(strings.TrimSpace(os.Getenv("ANTI_DISTILL_MODE"))),
		rpm:          common.GetEnvOrDefault("ANTI_DISTILL_RPM", 50),
		maxInput:     common.GetEnvOrDefault("ANTI_DISTILL_MAX_INPUT_TOKENS", 1024),
		exemptUsers:  distillIDSet(os.Getenv("ANTI_DISTILL_EXEMPT_USER_IDS")),
		exemptTokens: distillIDSet(os.Getenv("ANTI_DISTILL_EXEMPT_TOKEN_IDS")),
	}
	if cfg.rpm <= 0 {
		cfg.rpm = 50
	}
	if cfg.maxInput <= 0 {
		cfg.maxInput = 1024
	}
	if cfg.mode != "observe" && cfg.mode != "off" {
		cfg.mode = "enforce"
	}
	if !common.GetEnvOrDefaultBool("ANTI_DISTILL_ENABLED", true) {
		cfg.mode = "off"
	}
	return cfg
}

// 首次请求时 .env 已加载。运行中不读取后台选项。
var antiDistillConfigOnce = sync.OnceValue(loadAntiDistillConfig)
var distillNextWarning atomic.Int64

// 使用 Redis 时间，同一毫秒的并发由独立成员区分；超限尝试也计入窗口。
var distillWindow = redis.NewScript(`
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - 60000)
redis.call('ZADD', KEYS[1], now, ARGV[1])
redis.call('EXPIRE', KEYS[1], 60)
local count = redis.call('ZCARD', KEYS[1])
local record, warn = 0, 0
if count > tonumber(ARGV[2]) then
    if redis.call('SET', KEYS[2], '1', 'NX', 'EX', 600) then record = 1 end
    if redis.call('SET', KEYS[3], '1', 'NX', 'EX', 60) then warn = 1 end
end
return {count, record, warn}
`)

func distillFailOpen(c *gin.Context) {
	now := time.Now().Unix()
	if next := distillNextWarning.Load(); now >= next && distillNextWarning.CompareAndSwap(next, now+60) {
		logger.LogWarn(c, "anti_distill: Redis unavailable, allowing requests (fail-open)")
	}
}

func CheckAntiDistillation(c *gin.Context, format types.RelayFormat, body []byte) *types.NewAPIError {
	return antiDistillConfigOnce().check(c, format, body, enqueueDistillFinding)
}

func (cfg antiDistillConfig) check(c *gin.Context, format types.RelayFormat, body []byte, record func(usageanomaly.Finding)) *types.NewAPIError {
	userID, tokenID := c.GetInt("id"), c.GetInt("token_id")
	if cfg.mode == "off" || userID <= 0 || tokenID <= 0 || cfg.exemptUsers[userID] || cfg.exemptTokens[tokenID] {
		return nil
	}
	modelName, ok := distillProfile(format, body, cfg.maxInput)
	if !ok {
		return nil
	}
	if !common.RedisEnabled || common.RDB == nil {
		distillFailOpen(c)
		return nil
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 250*time.Millisecond)
	defer cancel()
	key := "anti_distill:{" + strconv.Itoa(userID) + "}"
	keys := []string{key + ":rpm", key + ":event", key + ":log"}
	result, err := distillWindow.Run(ctx, common.RDB, keys, common.GetUUID(), cfg.rpm).Int64Slice()
	if err != nil || len(result) != 3 {
		distillFailOpen(c)
		return nil
	}
	count := result[0]
	if count <= int64(cfg.rpm) {
		return nil
	}
	shouldRecord, shouldWarn := result[1] == 1, result[2] == 1
	if shouldRecord || shouldWarn {
		action := "observe"
		if cfg.mode == "enforce" {
			action = "reject"
		}
		evidence := map[string]any{
			"rule": usageanomaly.RuleAntiDistill, "action": action,
			"user_id": userID, "token_id": tokenID, "model": truncateRunes(modelName, 128),
			"protocol": format, "count": count, "threshold": cfg.rpm,
		}
		if shouldWarn {
			line, _ := common.Marshal(evidence)
			logger.LogWarn(c, string(line))
		}
		if shouldRecord {
			now := time.Now().Unix()
			evidence["node"] = common.NodeName
			record(usageanomaly.Finding{
				UserID: userID, Username: common.GetContextKeyString(c, constant.ContextKeyUserName),
				Rule: usageanomaly.RuleAntiDistill, Severity: usageanomaly.SeverityWarn,
				WindowStart: now - 60, WindowEnd: now, Evidence: evidence,
				Summary:   fmt.Sprintf("蒸馏式请求 %d/%d RPM，令牌 #%d，%s，%s", count, cfg.rpm, tokenID, format, action),
				DedupeKey: fmt.Sprintf("anti_distill:%d:%d", userID, now),
			})
		}
	}
	if cfg.mode == "observe" {
		return nil
	}
	// TokenAuth 已确定使用分组；选渠前保留 auto，不解析实际落点。
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if group == "" {
		group = common.GetContextKeyString(c, constant.ContextKeyTokenGroup)
	}
	if group == "" {
		group = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	args := map[string]any{"Group": group}
	msg := i18n.Translate(i18n.LangZhCN, i18n.MsgAntiDistillRejected, args) + " / " + i18n.Translate(i18n.LangEn, i18n.MsgAntiDistillRejected, args)
	if id := c.GetString(common.RequestIdKey); id != "" {
		msg = common.MessageWithRequestId(msg, id)
	}
	if format == types.RelayFormatClaude {
		return types.WithClaudeError(types.ClaudeError{Type: "permission_error", Message: msg}, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	return types.WithOpenAIError(types.OpenAIError{
		Type: "distillation_rejected", Code: "distillation_not_allowed", Message: msg,
	}, http.StatusForbidden, types.ErrOptionWithSkipRetry())
}

func enqueueDistillFinding(f usageanomaly.Finding) {
	// 不在请求路径等待数据库或 Telegram，不把 gin.Context 和请求体交给异步任务。
	gopool.Go(func() {
		monitor := usageAnomalyMonitor{cfg: usageAnomalyBaseConfig()}
		if err := monitor.persistAndNotify(time.Now(), []usageanomaly.Finding{f}); err != nil {
			common.SysError("anti_distill: " + err.Error())
		}
	})
}

func (n *usageAnomalyNotifier) notifyDistill(ev *model.UsageAnomalyEvent, evidence map[string]any, loc *time.Location) {
	status := model.UsageAnomalyNotifySkipped
	var notifiedAt int64
	if n.enabled() {
		action := "仅观测"
		if evidence["action"] == "reject" {
			action = "已拒绝"
		}
		text := fmt.Sprintf("⚠️ 蒸馏式请求超限 · %s\n用户：%s (#%d)\n令牌：#%v\n模型：%v\n协议：%v\n计数：%v/%v RPM\n节点：%v\n时间：%s",
			action, ev.Username, ev.UserId, evidence["token_id"], evidence["model"], evidence["protocol"],
			evidence["count"], evidence["threshold"], evidence["node"], time.Unix(ev.WindowEnd, 0).In(loc).Format("2006-01-02 15:04:05 -07:00"))
		if err := n.send([]string{text}); err != nil {
			status = model.UsageAnomalyNotifyFailed
			common.SysError("anti_distill: telegram: " + err.Error())
		} else {
			status = model.UsageAnomalyNotifySent
			notifiedAt = time.Now().Unix()
		}
	}
	if err := model.UpdateUsageAnomalyNotify(ev.Id, status, notifiedAt); err != nil {
		common.SysError("anti_distill: update notification status: " + err.Error())
	}
}
