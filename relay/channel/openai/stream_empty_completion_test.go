package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	emptyRoleChunk   = `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"gpt-6.1-sol","choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}`
	emptyFinishChunk = `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"gpt-6.1-sol","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`
	zeroOutputUsage  = `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"gpt-6.1-sol","choices":[],"usage":{"prompt_tokens":146173,"completion_tokens":0,"total_tokens":146173}}`
	helloChunk       = `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"gpt-6.1-sol","choices":[{"index":0,"delta":{"content":"hello"}}]}`
	normalUsage      = `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"gpt-6.1-sol","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":5,"total_tokens":105}}`
)

func sseBody(chunks ...string) string {
	var b strings.Builder
	for _, chunk := range chunks {
		b.WriteString("data: ")
		b.WriteString(chunk)
		b.WriteString("\n\n")
	}
	return b.String()
}

func runChatStream(t *testing.T, body string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *dto.Usage, *types.NewAPIError) {
	t.Helper()
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-6.1-sol"},
		IsStream:    true,
		RelayFormat: types.RelayFormatOpenAI,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		StartTime:   time.Now(),
		DisablePing: true,
	}
	usage, err := OaiStreamHandler(c, info, resp)
	return recorder, info, usage, err
}

func TestOaiStreamHandlerEmptyCompletionWithheldForRetry(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"upstream reports usage with zero output", sseBody(emptyRoleChunk, emptyFinishChunk, zeroOutputUsage, "[DONE]")},
		{"upstream closes without output or usage", sseBody(emptyRoleChunk, emptyFinishChunk)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder, info, usage, err := runChatStream(t, tc.body)

			require.NotNil(t, err)
			assert.Nil(t, usage)
			assert.Equal(t, types.ErrorCodeEmptyResponse, err.GetErrorCode())
			assert.Equal(t, http.StatusBadGateway, err.StatusCode)
			assert.True(t, info.UpstreamEmptyCompletion)
			// 客户端一个数据块都没收到，才能在同一个流上换渠道重放
			assert.NotContains(t, recorder.Body.String(), "data:")
		})
	}
}

func TestOaiStreamHandlerReplaysWithheldChunksOnceOutputArrives(t *testing.T) {
	recorder, info, usage, err := runChatStream(t, sseBody(emptyRoleChunk, helloChunk, emptyFinishChunk, normalUsage, "[DONE]"))

	require.Nil(t, err)
	require.NotNil(t, usage)
	assert.Equal(t, 5, usage.CompletionTokens)
	assert.False(t, info.UpstreamEmptyCompletion)

	body := recorder.Body.String()
	roleAt := strings.Index(body, `"role":"assistant"`)
	helloAt := strings.Index(body, `"content":"hello"`)
	finishAt := strings.Index(body, `"finish_reason":"stop"`)
	doneAt := strings.Index(body, "data: [DONE]")
	require.True(t, roleAt >= 0 && helloAt >= 0 && finishAt >= 0 && doneAt >= 0, body)
	assert.True(t, roleAt < helloAt && helloAt < finishAt && finishAt < doneAt, "chunks must keep upstream order: %s", body)
}

func TestOaiStreamHandlerKeepsUnrecognizedOutputReportedByUpstream(t *testing.T) {
	// 上游报了非 0 输出但本地认不出正文：不当空完成吞掉，照原样补发并正常收尾
	recorder, info, usage, err := runChatStream(t, sseBody(emptyRoleChunk, emptyFinishChunk, normalUsage, "[DONE]"))

	require.Nil(t, err)
	require.NotNil(t, usage)
	assert.Equal(t, 5, usage.CompletionTokens)
	assert.False(t, info.UpstreamEmptyCompletion)
	assert.Contains(t, recorder.Body.String(), `"role":"assistant"`)
	assert.Contains(t, recorder.Body.String(), "data: [DONE]")
}

func TestIsUpstreamEmptyCompletion(t *testing.T) {
	zero := &dto.Usage{PromptTokens: 100}
	some := &dto.Usage{PromptTokens: 100, CompletionTokens: 3}
	cases := []struct {
		name         string
		endReason    relaycommon.StreamEndReason
		usage        *dto.Usage
		hasUsage     bool
		wantRetrying bool
	}{
		{"done with zero output", relaycommon.StreamEndReasonDone, zero, true, true},
		{"eof without usage", relaycommon.StreamEndReasonEOF, nil, false, true},
		{"timeout before output", relaycommon.StreamEndReasonTimeout, nil, false, true},
		{"upstream reports output", relaycommon.StreamEndReasonDone, some, true, false},
		{"client gone", relaycommon.StreamEndReasonClientGone, zero, true, false},
		{"ping write failed", relaycommon.StreamEndReasonPingFail, zero, true, false},
		{"handler panic", relaycommon.StreamEndReasonPanic, zero, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status := relaycommon.NewStreamStatus()
			status.SetEndReason(tc.endReason, nil)
			assert.Equal(t, tc.wantRetrying, isUpstreamEmptyCompletion(status, tc.usage, tc.hasUsage))
		})
	}
	assert.False(t, isUpstreamEmptyCompletion(nil, zero, true), "no scanner run means nothing to judge")
}
