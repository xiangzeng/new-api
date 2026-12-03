package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// 代理售卖 key 的批量管理接口：批量创建、粘贴定位、批量启停、批量加额度、额度汇总。

const (
	// tokenBatchCreateMax 单次批量创建上限，前端超过时分批调用
	tokenBatchCreateMax = 100
	// tokenBatchManageMax 单次定位 / 启停 / 加额度的令牌数上限
	tokenBatchManageMax = 500
)

type tokenBatchCreateRequest struct {
	tokenRequest
	Names []string `json:"names"`
}

type createdTokenItem struct {
	Id   int    `json:"id"`
	Name string `json:"name"`
	Key  string `json:"key"`
}

// AddTokenBatch 以同一套设置一次创建多个令牌（名称由前端编号生成），整批成功或整批失败，
// 返回新令牌的完整 key 供代理直接导出交付。
func AddTokenBatch(c *gin.Context) {
	request := tokenBatchCreateRequest{}
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	if len(request.Names) == 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if len(request.Names) > tokenBatchCreateMax {
		common.ApiErrorI18n(c, i18n.MsgBatchTooMany, map[string]any{"Max": tokenBatchCreateMax})
		return
	}
	for _, name := range request.Names {
		if len(name) > 50 {
			common.ApiErrorI18n(c, i18n.MsgTokenNameTooLong)
			return
		}
	}
	template, ok := buildNewToken(c, &request.tokenRequest)
	if !ok {
		return
	}
	userId := c.GetInt("id")
	maxTokens := operation_setting.GetMaxUserTokens()
	count, err := model.CountUserTokens(userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if int(count)+len(request.Names) > maxTokens {
		common.ApiErrorMsg(c, fmt.Sprintf("已达到最大令牌数量限制 (%d)，当前已有 %d 个", maxTokens, count))
		return
	}

	tokens := make([]*model.Token, 0, len(request.Names))
	for _, name := range request.Names {
		key, err := common.GenerateKey()
		if err != nil {
			common.ApiErrorI18n(c, i18n.MsgTokenGenerateFailed)
			common.SysLog("failed to generate token key: " + err.Error())
			return
		}
		token := template
		token.Name = name
		token.Key = key
		tokens = append(tokens, &token)
	}
	if err := model.InsertTokens(tokens); err != nil {
		common.ApiError(c, err)
		return
	}

	items := make([]createdTokenItem, 0, len(tokens))
	ids := make([]int, 0, len(tokens))
	for _, token := range tokens {
		items = append(items, createdTokenItem{Id: token.Id, Name: token.Name, Key: token.GetFullKey()})
		ids = append(ids, token.Id)
	}
	// 响应里带完整 key，按查看完整 key 一样记审计
	recordUserSecurityAudit(c, userId, "token.create_batch", map[string]interface{}{
		"count": len(ids),
		"ids":   ids,
	})
	common.ApiSuccess(c, gin.H{"items": items})
}

type tokenLookupRequest struct {
	Items []string `json:"items"`
}

// LookupTokens 按代理粘贴的 key 或名称（每行一个）在其自己的令牌里精确定位，
// 返回命中的令牌（key 打码）与未命中的输入行。
func LookupTokens(c *gin.Context) {
	request := tokenLookupRequest{}
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	items := make([]string, 0, len(request.Items))
	seen := make(map[string]struct{}, len(request.Items))
	for _, item := range request.Items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		items = append(items, item)
	}
	if len(items) == 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if len(items) > tokenBatchManageMax {
		common.ApiErrorI18n(c, i18n.MsgBatchTooMany, map[string]any{"Max": tokenBatchManageMax})
		return
	}
	// 每行既可能是 key（可带 sk- 前缀）也可能是名称，两种都查
	keys := make([]string, 0, len(items))
	for _, item := range items {
		keys = append(keys, strings.TrimPrefix(item, "sk-"))
	}
	tokens, err := model.FindUserTokensByKeysOrNames(c.GetInt("id"), keys, items)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	matched := make(map[string]struct{}, len(tokens)*2)
	for _, token := range tokens {
		matched[token.Key] = struct{}{}
		matched[token.Name] = struct{}{}
	}
	unmatched := make([]string, 0)
	for i, item := range items {
		_, keyHit := matched[keys[i]]
		_, nameHit := matched[item]
		if !keyHit && !nameHit {
			unmatched = append(unmatched, item)
		}
	}
	common.ApiSuccess(c, gin.H{
		"items":     buildMaskedTokenResponses(tokens),
		"unmatched": unmatched,
	})
}

type tokenBatchStatusRequest struct {
	Ids    []int `json:"ids"`
	Status int   `json:"status"`
}

// UpdateTokensStatusBatch 批量启用 / 禁用代理自己的令牌；启用时已过期、额度用尽的令牌会被跳过
func UpdateTokensStatusBatch(c *gin.Context) {
	request := tokenBatchStatusRequest{}
	if err := c.ShouldBindJSON(&request); err != nil || len(request.Ids) == 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if request.Status != common.TokenStatusEnabled && request.Status != common.TokenStatusDisabled {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if len(request.Ids) > tokenBatchManageMax {
		common.ApiErrorI18n(c, i18n.MsgBatchTooMany, map[string]any{"Max": tokenBatchManageMax})
		return
	}
	userId := c.GetInt("id")
	changed, err := model.BatchUpdateTokensStatus(userId, request.Ids, request.Status)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if len(changed) > 0 {
		ids := make([]int, 0, len(changed))
		for _, t := range changed {
			ids = append(ids, t.Id)
		}
		action := "token.disable_batch"
		if request.Status == common.TokenStatusEnabled {
			action = "token.enable_batch"
		}
		recordUserSecurityAudit(c, userId, action, map[string]interface{}{
			"count": len(ids),
			"ids":   ids,
		})
	}
	common.ApiSuccess(c, gin.H{
		"changed": len(changed),
		"skipped": len(request.Ids) - len(changed),
	})
}

type tokenBatchQuotaRequest struct {
	Ids   []int `json:"ids"`
	Quota int   `json:"quota"`
}

// AddTokensQuotaBatch 给代理自己的一批有限额度令牌各加相同额度；
// 加完后分配给所有令牌的未用额度不得超过钱包余额，否则整批拒绝。
func AddTokensQuotaBatch(c *gin.Context) {
	request := tokenBatchQuotaRequest{}
	if err := c.ShouldBindJSON(&request); err != nil || len(request.Ids) == 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if len(request.Ids) > tokenBatchManageMax {
		common.ApiErrorI18n(c, i18n.MsgBatchTooMany, map[string]any{"Max": tokenBatchManageMax})
		return
	}
	if request.Quota <= 0 {
		common.ApiErrorI18n(c, i18n.MsgTokenQuotaNegative)
		return
	}
	maxQuotaValue := int(1000000000 * common.QuotaPerUnit)
	if request.Quota > maxQuotaValue {
		common.ApiErrorI18n(c, i18n.MsgTokenQuotaExceedMax, map[string]any{"Max": maxQuotaValue})
		return
	}
	userId := c.GetInt("id")
	changed, summary, err := model.BatchAddTokensQuota(userId, request.Ids, request.Quota)
	if errors.Is(err, model.ErrTokenQuotaOverWallet) {
		available := max(int64(summary.WalletQuota)-summary.AllocatedQuota, 0)
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": common.TranslateMessage(c, i18n.MsgTokenQuotaOverWallet, map[string]any{
				"Wallet":    logger.FormatQuota(summary.WalletQuota),
				"Allocated": logger.FormatQuota(int(summary.AllocatedQuota)),
				"Available": logger.FormatQuota(int(available)),
			}),
			"data": summary,
		})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if len(changed) > 0 {
		ids := make([]int, 0, len(changed))
		for _, t := range changed {
			ids = append(ids, t.Id)
		}
		recordUserSecurityAudit(c, userId, "token.quota_add_batch", map[string]interface{}{
			"count": len(ids),
			"quota": logger.FormatQuota(request.Quota),
			"ids":   ids,
		})
	}
	common.ApiSuccess(c, gin.H{
		"changed": len(changed),
		"skipped": len(request.Ids) - len(changed),
		"summary": summary,
	})
}

// GetTokenQuotaSummary 返回钱包余额与已分配给令牌的未用额度，供超卖提醒与加额度封顶展示
func GetTokenQuotaSummary(c *gin.Context) {
	summary, err := model.GetUserTokenQuotaSummary(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, summary)
}
