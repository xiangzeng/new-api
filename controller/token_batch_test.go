package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTokenBatchTestDB(t *testing.T, walletQuota int) *gorm.DB {
	t.Helper()
	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}))
	require.NoError(t, db.Create(&model.User{
		Id:       1,
		Username: "reseller",
		Password: "password",
		Status:   common.UserStatusEnabled,
		Quota:    walletQuota,
	}).Error)
	return db
}

func seedLimitedToken(t *testing.T, db *gorm.DB, userID int, name string, remain int, status int) *model.Token {
	t.Helper()
	token := seedToken(t, db, userID, name, name+"-key")
	require.NoError(t, db.Model(token).Updates(map[string]any{
		"unlimited_quota": false,
		"remain_quota":    remain,
		"status":          status,
	}).Error)
	return token
}

func reloadToken(t *testing.T, db *gorm.DB, id int) model.Token {
	t.Helper()
	var token model.Token
	require.NoError(t, db.First(&token, id).Error)
	return token
}

type tokenBatchResult struct {
	Changed int `json:"changed"`
	Skipped int `json:"skipped"`
}

func TestAddTokensQuotaBatchCapsAllocationAtWalletBalance(t *testing.T) {
	db := setupTokenBatchTestDB(t, 1000)
	a := seedLimitedToken(t, db, 1, "a", 300, common.TokenStatusEnabled)
	// 已禁用令牌的剩余额度也算已分配：重新启用后它还能消费
	disabled := seedLimitedToken(t, db, 1, "disabled", 200, common.TokenStatusDisabled)
	exhausted := seedLimitedToken(t, db, 1, "exhausted", 0, common.TokenStatusExhausted)
	unlimited := seedToken(t, db, 1, "unlimited", "unlimited-key")
	otherUser := seedLimitedToken(t, db, 2, "other", 0, common.TokenStatusEnabled)

	// 已分配 500，给 a 与 exhausted 各加 250 → 1000，恰好等于钱包余额，允许
	ids := []int{a.Id, exhausted.Id, unlimited.Id, otherUser.Id}
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/token/batch/quota", map[string]any{"ids": ids, "quota": 250}, 1)
	AddTokensQuotaBatch(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var result tokenBatchResult
	require.NoError(t, common.Unmarshal(response.Data, &result))
	assert.Equal(t, 2, result.Changed)
	assert.Equal(t, 2, result.Skipped)

	assert.Equal(t, 550, reloadToken(t, db, a.Id).RemainQuota)
	gotExhausted := reloadToken(t, db, exhausted.Id)
	assert.Equal(t, 250, gotExhausted.RemainQuota)
	assert.Equal(t, common.TokenStatusEnabled, gotExhausted.Status, "加额度后因用尽被标记的令牌恢复可用")
	assert.Equal(t, 100, reloadToken(t, db, unlimited.Id).RemainQuota, "无限额度令牌不加")
	assert.Equal(t, 0, reloadToken(t, db, otherUser.Id).RemainQuota, "不能给别人的令牌加额度")
	assert.Equal(t, 200, reloadToken(t, db, disabled.Id).RemainQuota)

	// 再加 1 就超过钱包余额：整批拒绝，额度不变
	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/token/batch/quota", map[string]any{"ids": []int{a.Id}, "quota": 1}, 1)
	AddTokensQuotaBatch(ctx)
	response = decodeAPIResponse(t, recorder)
	assert.False(t, response.Success)
	assert.Equal(t, 550, reloadToken(t, db, a.Id).RemainQuota)
}

func TestUpdateTokensStatusBatchOnlyTouchesOwnUsableTokens(t *testing.T) {
	db := setupTokenBatchTestDB(t, 1000)
	enabled := seedLimitedToken(t, db, 1, "enabled", 100, common.TokenStatusEnabled)
	otherUser := seedLimitedToken(t, db, 2, "other", 100, common.TokenStatusEnabled)

	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/token/batch/status",
		map[string]any{"ids": []int{enabled.Id, otherUser.Id}, "status": common.TokenStatusDisabled}, 1)
	UpdateTokensStatusBatch(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	assert.Equal(t, common.TokenStatusDisabled, reloadToken(t, db, enabled.Id).Status)
	assert.Equal(t, common.TokenStatusEnabled, reloadToken(t, db, otherUser.Id).Status)

	// 启用时跳过已过期与额度用尽的令牌
	drained := seedLimitedToken(t, db, 1, "drained", 0, common.TokenStatusDisabled)
	expired := seedLimitedToken(t, db, 1, "expired", 100, common.TokenStatusDisabled)
	require.NoError(t, db.Model(expired).Update("expired_time", common.GetTimestamp()-60).Error)

	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/token/batch/status",
		map[string]any{"ids": []int{enabled.Id, drained.Id, expired.Id}, "status": common.TokenStatusEnabled}, 1)
	UpdateTokensStatusBatch(ctx)
	response = decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var result tokenBatchResult
	require.NoError(t, common.Unmarshal(response.Data, &result))
	assert.Equal(t, 1, result.Changed)
	assert.Equal(t, 2, result.Skipped)
	assert.Equal(t, common.TokenStatusEnabled, reloadToken(t, db, enabled.Id).Status)
	assert.Equal(t, common.TokenStatusDisabled, reloadToken(t, db, drained.Id).Status)
	assert.Equal(t, common.TokenStatusDisabled, reloadToken(t, db, expired.Id).Status)
}

func TestAddTokenBatchCreatesAllOrRejectsOverTokenLimit(t *testing.T) {
	db := setupTokenBatchTestDB(t, 1000)
	setting := operation_setting.GetTokenSetting()
	original := setting.MaxUserTokens
	setting.MaxUserTokens = 3
	t.Cleanup(func() { setting.MaxUserTokens = original })

	body := map[string]any{
		"names":           []string{"shop-001", "shop-002"},
		"remain_quota":    500,
		"unlimited_quota": false,
		"expired_time":    -1,
	}
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/token/batch/create", body, 1)
	AddTokenBatch(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var created struct {
		Items []createdTokenItem `json:"items"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &created))
	require.Len(t, created.Items, 2)
	for _, item := range created.Items {
		stored := reloadToken(t, db, item.Id)
		assert.Equal(t, item.Key, stored.Key, "响应返回完整 key")
		assert.Equal(t, 500, stored.RemainQuota)
		assert.Equal(t, 1, stored.UserId)
	}
	assert.Equal(t, "shop-001", created.Items[0].Name)

	// 已有 2 个，再建 2 个会超过上限 3：一个都不建
	body["names"] = []string{"shop-003", "shop-004"}
	ctx, recorder = newAuthenticatedContext(t, http.MethodPost, "/api/token/batch/create", body, 1)
	AddTokenBatch(ctx)
	response = decodeAPIResponse(t, recorder)
	assert.False(t, response.Success)
	count, err := model.CountUserTokens(1)
	require.NoError(t, err)
	assert.EqualValues(t, 2, count)
}

func TestLookupTokensMatchesOwnKeysAndNames(t *testing.T) {
	db := setupTokenBatchTestDB(t, 1000)
	byKey := seedToken(t, db, 1, "buyer-a", "lookupkeyaaaa")
	byName := seedToken(t, db, 1, "buyer-b", "lookupkeybbbb")
	seedToken(t, db, 2, "buyer-c", "lookupkeycccc")

	items := []string{"sk-lookupkeyaaaa", "buyer-b", "lookupkeycccc", "missing"}
	ctx, recorder := newAuthenticatedContext(t, http.MethodPost, "/api/token/batch/lookup", map[string]any{"items": items}, 1)
	LookupTokens(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var result struct {
		Items     []tokenResponseItem `json:"items"`
		Unmatched []string            `json:"unmatched"`
	}
	require.NoError(t, common.Unmarshal(response.Data, &result))
	gotIds := []int{}
	for _, item := range result.Items {
		gotIds = append(gotIds, item.ID)
		assert.NotContains(t, item.Key, "lookupkey", "定位结果中的 key 打码")
	}
	assert.ElementsMatch(t, []int{byKey.Id, byName.Id}, gotIds)
	assert.Equal(t, []string{"lookupkeycccc", "missing"}, result.Unmatched, "别人的 key 视为未命中")
}

func TestGetLogByKeyReturnsOnlyBuyerVisibleFields(t *testing.T) {
	db := setupTokenBatchTestDB(t, 1000)
	require.NoError(t, db.Create(&[]model.Log{
		{
			UserId: 1, Username: "reseller", TokenId: 7, TokenName: "buyer-a", Type: model.LogTypeConsume,
			ModelName: "claude-sonnet", Content: "模型倍率 2.5，分组倍率 0.8", Quota: 120, PromptTokens: 10,
			CompletionTokens: 20, UseTime: 3, IsStream: true, ChannelId: 9, Group: "vip", Ip: "1.2.3.4",
			RequestId: "req-1", Other: `{"admin_info":{"channel":"x"}}`, CreatedAt: 100,
		},
		{UserId: 1, TokenId: 7, Type: model.LogTypeError, Content: "upstream said no", CreatedAt: 101},
		{UserId: 1, TokenId: 8, Type: model.LogTypeConsume, ModelName: "other-token", CreatedAt: 102},
	}).Error)

	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, "/api/log/token", nil, 1)
	ctx.Set("token_id", 7)
	GetLogByKey(ctx)
	response := decodeAPIResponse(t, recorder)
	require.True(t, response.Success, response.Message)
	var logs []map[string]any
	require.NoError(t, common.Unmarshal(response.Data, &logs))
	require.Len(t, logs, 1, "只返回本令牌的扣费记录，不含错误记录")
	keys := make([]string, 0, len(logs[0]))
	for k := range logs[0] {
		keys = append(keys, k)
	}
	assert.ElementsMatch(t, []string{"created_at", "model_name", "prompt_tokens", "completion_tokens", "quota", "use_time", "is_stream"}, keys)
	assert.Equal(t, "claude-sonnet", logs[0]["model_name"])
}
