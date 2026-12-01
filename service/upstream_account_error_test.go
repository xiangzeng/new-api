package service

import (
	"errors"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func upstreamOpenAIError(message string, status int) *types.NewAPIError {
	return types.WithOpenAIError(types.OpenAIError{Message: message, Type: "upstream_error"}, status)
}

func TestRewriteUpstreamAccountInsufficientError(t *testing.T) {
	// 线上真实出现过的上游原文（近 30 天错误日志）
	upstreamMessages := []string{
		"Insufficient account balance",
		"insufficient balance",
		"Insufficient user quota, remaining quota: ＄-9.467262",
		"Not enough quota to pre-consume for this request: ＄0.142212 remaining, ＄0.186760 required",
		`上游 API 调用失败: 非流式 API 请求失败: 400 Bad Request {"__type":"com.amazon.aws.codewhisperer.runtimeservice#ServiceQuotaExceededException","message":"You have reached the limit.","reason":"MONTHLY_REQUEST_COUNT"}`,
		"上游 API 调用失败: 本次请求已排除 3 个凭据后无可用凭据（启用: 3/3）",
		"Your credit balance is too low to access the Anthropic API.",
		"You exceeded your current quota, please check your plan and billing details.",
		"账户余额不足，请充值",
	}
	for _, message := range upstreamMessages {
		for _, status := range []int{http.StatusForbidden, http.StatusBadGateway, http.StatusTooManyRequests} {
			rewritten := RewriteUpstreamAccountInsufficientError(upstreamOpenAIError(message, status))
			require.NotNil(t, rewritten)
			assert.Equal(t, UpstreamAccountInsufficientMessage, rewritten.Error(), message)
			assert.Equal(t, http.StatusServiceUnavailable, rewritten.StatusCode, message)
			assert.Equal(t, types.ErrorCode(UpstreamAccountInsufficientCode), rewritten.GetErrorCode(), message)
			// 返回给用户的 OpenAI / Claude 格式里都不再带上游原文
			assert.Equal(t, UpstreamAccountInsufficientMessage, rewritten.ToOpenAIError().Message, message)
			assert.Equal(t, UpstreamAccountInsufficientMessage, rewritten.ToClaudeError().Message, message)
		}
	}

	claudeErr := types.WithClaudeError(types.ClaudeError{Type: "invalid_request_error", Message: "Your credit balance is too low to access the Anthropic API."}, http.StatusBadRequest)
	assert.Equal(t, UpstreamAccountInsufficientMessage, RewriteUpstreamAccountInsufficientError(claudeErr).Error())
}

func TestRewriteUpstreamAccountInsufficientErrorKeepsOtherErrors(t *testing.T) {
	// 本地错误：用户自己余额不足等，措辞相同也不改写
	local := types.NewErrorWithStatusCode(errors.New("用户额度不足, 剩余额度: ＄0.10"), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden)
	assert.Same(t, local, RewriteUpstreamAccountInsufficientError(local))
	localEn := types.NewErrorWithStatusCode(errors.New("Insufficient user quota, remaining quota: ＄-1.00"), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden)
	assert.Same(t, localEn, RewriteUpstreamAccountInsufficientError(localEn))

	// 与余额无关的上游错误原样返回
	for _, message := range []string{
		"I am experiencing high traffic, please try again shortly. INSUFFICIENT_MODEL_CAPACITY",
		"Improperly formed request.",
		"rate limit exceeded",
	} {
		original := upstreamOpenAIError(message, http.StatusTooManyRequests)
		assert.Same(t, original, RewriteUpstreamAccountInsufficientError(original), message)
	}
	assert.Nil(t, RewriteUpstreamAccountInsufficientError(nil))
}

func TestIsUpstreamAccountInsufficientTaskMessage(t *testing.T) {
	assert.True(t, IsUpstreamAccountInsufficientTaskMessage(false, "insufficient balance"))
	assert.False(t, IsUpstreamAccountInsufficientTaskMessage(true, "insufficient balance"))
	assert.False(t, IsUpstreamAccountInsufficientTaskMessage(false, "task not found"))
}
