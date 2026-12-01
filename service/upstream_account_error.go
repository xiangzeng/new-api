package service

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/types"
)

// 上游账号不足错误改写：上游渠道因余额 / 额度 / 号池用尽而失败时，原文会把「我们在上游欠费、
// 剩余 ＄-9.46」之类的信息直接露给用户。这里把这类上游错误统一改写成中性提示，
// 原文只留在管理员可见的错误日志 admin_info 里。
// 只改写来自上游响应的错误：本地生成的错误（用户自己余额不足、令牌额度用完等）类型是
// new_api_error，措辞与上游 New API 相同也不会被误改。
// 级联切换、熔断与自动禁用仍按原始错误判断，改写只发生在返回给用户与写错误日志时。

const (
	// UpstreamAccountInsufficientMessage 是改写后返回给用户的提示
	UpstreamAccountInsufficientMessage = "当前线路可用账号不足，请等待管理员处理，稍后重试 | Upstream accounts are temporarily insufficient, please wait for the administrator and retry later"
	// UpstreamAccountInsufficientCode 是改写后的错误码
	UpstreamAccountInsufficientCode = "upstream_account_insufficient"
	// UpstreamAccountInsufficientStatus 是改写后的 HTTP 状态码：服务暂不可用，客户端会自动重试，
	// 也不会被误解为 Key 无效
	UpstreamAccountInsufficientStatus = http.StatusServiceUnavailable
)

// upstreamAccountInsufficientKeywords 均为小写，匹配时对错误原文转小写后做包含判断
var upstreamAccountInsufficientKeywords = []string{
	// 余额 / 额度类
	"insufficient balance",
	"insufficient account balance",
	"insufficient user quota",
	"not enough quota to pre-consume",
	"credit balance is too low",
	"exceeded your current quota",
	"insufficient_quota",
	"余额不足",
	"额度不足",
	// Kiro 号池用尽类
	"servicequotaexceededexception",
	"无可用凭据",
}

// IsUpstreamAccountInsufficientMessage 判断错误原文是否属于上游账号不足（余额、额度、号池用尽）
func IsUpstreamAccountInsufficientMessage(message string) bool {
	if message == "" {
		return false
	}
	lower := strings.ToLower(message)
	for _, keyword := range upstreamAccountInsufficientKeywords {
		if strings.Contains(lower, keyword) {
			return true
		}
	}
	return false
}

// IsUpstreamAccountInsufficientError 判断错误是否为来自上游的账号不足错误
func IsUpstreamAccountInsufficientError(err *types.NewAPIError) bool {
	if err == nil || err.GetErrorType() == types.ErrorTypeNewAPIError {
		return false
	}
	return IsUpstreamAccountInsufficientMessage(err.Error())
}

// RewriteUpstreamAccountInsufficientError 把上游账号不足错误改写成中性提示；其余错误原样返回
func RewriteUpstreamAccountInsufficientError(err *types.NewAPIError) *types.NewAPIError {
	if !IsUpstreamAccountInsufficientError(err) {
		return err
	}
	return types.NewErrorWithStatusCode(
		errors.New(UpstreamAccountInsufficientMessage),
		types.ErrorCode(UpstreamAccountInsufficientCode),
		UpstreamAccountInsufficientStatus,
		types.ErrOptionWithSkipRetry(),
	)
}

// IsUpstreamAccountInsufficientTaskMessage 判断非本地的任务错误是否为上游账号不足
func IsUpstreamAccountInsufficientTaskMessage(localError bool, message string) bool {
	return !localError && IsUpstreamAccountInsufficientMessage(message)
}
