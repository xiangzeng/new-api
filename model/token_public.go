package model

import "github.com/QuantumNous/new-api/common"

// 买家（只持有 key、没有账号的人）能看到的令牌信息：实际状态与最近调用记录。

const (
	TokenEffectiveEnabled        = "enabled"
	TokenEffectiveDisabled       = "disabled"
	TokenEffectiveExpired        = "expired"
	TokenEffectiveExhausted      = "exhausted"
	TokenEffectiveDailyExhausted = "daily_exhausted"
)

// EffectiveStatus 返回令牌当下是否可用及原因。开启 Redis 时额度用尽 / 过期不会写回
// status 字段，所以不能只看 status，要结合剩余额度、有效期和当天用量判断。
func (token *Token) EffectiveStatus() string {
	if token.Status == common.TokenStatusDisabled {
		return TokenEffectiveDisabled
	}
	if token.Status == common.TokenStatusExpired ||
		(token.ExpiredTime != -1 && token.ExpiredTime < common.GetTimestamp()) {
		return TokenEffectiveExpired
	}
	if !token.UnlimitedQuota && (token.Status == common.TokenStatusExhausted || token.RemainQuota <= 0) {
		return TokenEffectiveExhausted
	}
	if token.DailyQuotaLimit > 0 && token.TodayUsedQuota() >= token.DailyQuotaLimit {
		return TokenEffectiveDailyExhausted
	}
	return TokenEffectiveEnabled
}

// TokenBuyerLog 买家可见的一条调用记录。只含买家自己调用的事实，
// 不含账号用户名、令牌名、渠道、分组、IP、计费倍率（content / other）等内部信息。
type TokenBuyerLog struct {
	CreatedAt        int64  `json:"created_at"`
	ModelName        string `json:"model_name"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	Quota            int    `json:"quota"`
	UseTime          int    `json:"use_time"`
	IsStream         bool   `json:"is_stream"`
}

// TokenBuyerLogLimit 公开查询返回的调用记录条数上限
const TokenBuyerLogLimit = 100

// GetTokenBuyerLogs 返回令牌最近的扣费记录。错误记录里有上游报错原文，不返回。
func GetTokenBuyerLogs(tokenId int) ([]TokenBuyerLog, error) {
	order := "id desc"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("")
	}
	logs := make([]TokenBuyerLog, 0)
	err := LOG_DB.Model(&Log{}).
		Select("created_at", "model_name", "prompt_tokens", "completion_tokens", "quota", "use_time", "is_stream").
		Where("token_id = ? AND type = ?", tokenId, LogTypeConsume).
		Order(order).
		Limit(TokenBuyerLogLimit).
		Scan(&logs).Error
	return logs, err
}
