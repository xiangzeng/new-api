package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProcessChannelErrorRewritesUpstreamAccountInsufficientLog(t *testing.T) {
	db := openTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.User{}))
	prev := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = prev })

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Set("id", 7)
	ctx.Set("channel_id", 69)

	upstream := types.WithOpenAIError(types.OpenAIError{Message: "Insufficient user quota, remaining quota: ＄-9.467262", Type: "upstream_error"}, http.StatusForbidden)
	processChannelError(ctx, *types.NewChannelError(69, 1, "dragon-gpt", false, "", false), upstream)

	var logs []model.Log
	require.NoError(t, db.Where("type = ?", model.LogTypeError).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, "status_code=503, "+service.UpstreamAccountInsufficientMessage, logs[0].Content)
	assert.NotContains(t, logs[0].Content, "9.467262")

	var other map[string]any
	require.NoError(t, common.Unmarshal([]byte(logs[0].Other), &other))
	adminInfo, ok := other["admin_info"].(map[string]any)
	require.True(t, ok)
	// 上游原文只在管理员可见的 admin_info 里
	assert.Equal(t, "status_code=403, Insufficient user quota, remaining quota: ＄-9.467262", adminInfo["upstream_error"])
	assert.Equal(t, service.UpstreamAccountInsufficientCode, other["error_code"])
}

func TestRespondTaskErrorRewritesUpstreamAccountInsufficient(t *testing.T) {
	gin.SetMode(gin.TestMode)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	respondTaskError(ctx, &taskdto.TaskError{Code: "fail_to_fetch_task", Message: "insufficient balance", StatusCode: http.StatusForbidden})
	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.Contains(t, recorder.Body.String(), service.UpstreamAccountInsufficientCode)
	assert.NotContains(t, recorder.Body.String(), "insufficient balance")

	// 本地错误不改写
	recorder = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(recorder)
	respondTaskError(ctx, &taskdto.TaskError{Code: "quota_not_enough", Message: "余额不足", StatusCode: http.StatusForbidden, LocalError: true})
	assert.Equal(t, http.StatusForbidden, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "余额不足")
}
