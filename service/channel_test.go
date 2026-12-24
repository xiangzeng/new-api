package service

import (
	"errors"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShouldDisableChannelExempts429And529Backpressure(t *testing.T) {
	origEnabled := common.AutomaticDisableChannelEnabled
	origRanges := operation_setting.AutomaticDisableStatusCodeRanges
	t.Cleanup(func() {
		common.AutomaticDisableChannelEnabled = origEnabled
		operation_setting.AutomaticDisableStatusCodeRanges = origRanges
	})

	common.AutomaticDisableChannelEnabled = true
	ranges, err := operation_setting.ParseHTTPStatusCodeRanges("401,429,529")
	require.NoError(t, err)
	operation_setting.AutomaticDisableStatusCodeRanges = ranges

	// 429 / 529 / overloaded_error / Kiro 满槽文案一律禁止触发渠道自动禁用
	assert.False(t, ShouldDisableChannel(newStatusError(http.StatusTooManyRequests, "rate limit exceeded")))
	assert.False(t, ShouldDisableChannel(newStatusError(529, "All healthy credentials have reached max active session slots")))
	assert.False(t, ShouldDisableChannel(types.WithClaudeError(types.ClaudeError{
		Type:    "overloaded_error",
		Message: "当前号池活跃会话槽位已满，请稍后重试。",
	}, http.StatusServiceUnavailable)))
	assert.False(t, ShouldDisableChannel(types.NewErrorWithStatusCode(errors.New("slot_busy"), types.ErrorCodeBadResponse, http.StatusInternalServerError)))

	// 401 鉴权失败仍正常触发自动禁用
	assert.True(t, ShouldDisableChannel(newStatusError(http.StatusUnauthorized, "invalid api key")))
}
