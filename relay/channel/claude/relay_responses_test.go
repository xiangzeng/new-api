package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConvertOpenAIResponsesRequestToClaudeMessages(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{
		OriginModelName: "claude-opus-5-5",
		RelayFormat:     types.RelayFormatOpenAIResponses,
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-5-5"},
	}
	maxTokens := uint(1024)
	got, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(c, info, dto.OpenAIResponsesRequest{
		Model:           "claude-opus-5-5",
		Input:           []byte(`"hello"`),
		MaxOutputTokens: &maxTokens,
	})
	require.NoError(t, err)
	req, ok := got.(*dto.ClaudeRequest)
	require.True(t, ok, "expected *dto.ClaudeRequest, got %T", got)
	assert.Equal(t, "claude-opus-5-5", req.Model)
	require.Len(t, req.Messages, 1)
	assert.Equal(t, "user", req.Messages[0].Role)
	raw, err := common.Marshal(req)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "hello")
}

func TestHandleClaudeResponseDataConvertsToResponses(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	info := &relaycommon.RelayInfo{
		OriginModelName: "claude-opus-5-5",
		RelayFormat:     types.RelayFormatOpenAIResponses,
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-5-5"},
	}
	claudeInfo := &ClaudeResponseInfo{Usage: &dto.Usage{}}
	data := []byte(`{
		"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-5",
		"content":[{"type":"text","text":"hi"}],
		"stop_reason":"end_turn",
		"usage":{"input_tokens":10,"output_tokens":2}
	}`)

	apiErr := HandleClaudeResponseData(c, info, claudeInfo, nil, data)
	require.Nil(t, apiErr)

	var resp dto.OpenAIResponsesResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &resp))
	assert.Equal(t, "response", resp.Object)
	assert.Equal(t, "claude-opus-5-5", resp.Model)
	require.NotNil(t, resp.Usage)
	assert.Equal(t, 10, resp.Usage.InputTokens)
	assert.Equal(t, 2, resp.Usage.OutputTokens)
	assert.Contains(t, recorder.Body.String(), `"hi"`)
}

func TestClaudeResponsesStreamHandlerConvertsClaudeSSEToResponses(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-opus-5-5","usage":{"input_tokens":10,"output_tokens":1}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hi"}}`,
		`data: {"type":"content_block_stop","index":0}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(common.RequestIdKey, "responses-stream-test")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "claude-opus-5-5",
		RelayFormat:     types.RelayFormatOpenAIResponses,
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-5-5"},
		IsStream:        true,
		DisablePing:     true,
	}

	usage, apiErr := ClaudeResponsesStreamHandler(c, resp, info)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 10, usage.PromptTokens)
	assert.Equal(t, 2, usage.CompletionTokens)

	got := recorder.Body.String()
	assert.Contains(t, got, "event: response.created")
	assert.Contains(t, got, "event: response.output_text.delta")
	assert.Contains(t, got, `"delta":"hi"`)
	assert.Contains(t, got, "event: response.completed")
	assert.Contains(t, got, `"input_tokens":10`)
	assert.Contains(t, got, `"output_tokens":2`)
}

func TestClaudeResponsesStreamHandlerConvertsToolUse(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_1","model":"claude-opus-5-5","usage":{"input_tokens":10,"output_tokens":1}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"lookup","input":{}}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"q\":"}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"x\"}"}}`,
		`data: {"type":"content_block_stop","index":0}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(common.RequestIdKey, "responses-tool-test")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "claude-opus-5-5",
		RelayFormat:     types.RelayFormatOpenAIResponses,
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-5-5"},
		IsStream:        true,
		DisablePing:     true,
	}

	usage, apiErr := ClaudeResponsesStreamHandler(c, resp, info)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 5, usage.CompletionTokens)

	got := recorder.Body.String()
	assert.Contains(t, got, `"type":"function_call"`)
	assert.Contains(t, got, `"name":"lookup"`)
	assert.Contains(t, got, "event: response.function_call_arguments.delta")
	assert.Contains(t, got, `"call_id":"toolu_1"`)
	assert.Contains(t, got, "event: response.completed")
}
