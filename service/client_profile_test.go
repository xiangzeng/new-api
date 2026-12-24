package service

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupClientProfileTestSetting(t *testing.T, mode string, rules []operation_setting.ClientProfileRule) {
	t.Helper()
	cs := operation_setting.GetCascadeSetting()
	origCS := *cs
	cs.Enabled = true
	cs.ClientRoutingMode = mode

	rs := operation_setting.GetCascadeClientRoutingSetting()
	origRules := rs.CustomRules
	rs.CustomRules = rules

	t.Cleanup(func() {
		*cs = origCS
		rs.CustomRules = origRules
	})
}

func makeTestGinRequest(method, path string, headers map[string]string, body string) *gin.Context {
	gin.SetMode(gin.TestMode)
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = req
	return c
}

func TestDetectClientProfileHeadersAndCompactPath(t *testing.T) {
	setupClientProfileTestSetting(t, operation_setting.ClientRoutingModeShadow, nil)

	tests := []struct {
		name     string
		path     string
		headers  map[string]string
		want     string
		wantRule string
	}{
		{
			name:     "codex_cli originator",
			path:     "/v1/responses",
			headers:  map[string]string{"Originator": "codex_cli_rs", "User-Agent": "codex_cli_rs/0.24.0"},
			want:     operation_setting.ClientProfileCodexCLI,
			wantRule: "header:originator",
		},
		{
			name:     "codex_cli compact path with x-codex header",
			path:     "/v1/responses/compact",
			headers:  map[string]string{"X-Codex-Turn": "3"},
			want:     operation_setting.ClientProfileCodexCLI,
			wantRule: "header:x-codex",
		},
		{
			name:     "claude_code ua",
			path:     "/v1/messages",
			headers:  map[string]string{"User-Agent": "claude-cli/1.0.58 (external, cli)"},
			want:     operation_setting.ClientProfileClaudeCode,
			wantRule: "ua:claude-cli",
		},
		{
			name:     "opencode ua",
			path:     "/v1/responses",
			headers:  map[string]string{"User-Agent": "opencode/0.3.12"},
			want:     operation_setting.ClientProfileOpenCode,
			wantRule: "ua:opencode",
		},
		{
			name:     "cursor ua",
			path:     "/v1/chat/completions",
			headers:  map[string]string{"User-Agent": "Cursor/1.4.2"},
			want:     operation_setting.ClientProfileCursorCline,
			wantRule: "ua:cursor",
		},
		{
			name:     "cherry studio x-title",
			path:     "/v1/chat/completions",
			headers:  map[string]string{"X-Title": "Cherry Studio", "User-Agent": "axios/1.7.0"},
			want:     operation_setting.ClientProfileChatClient,
			wantRule: "client:cherry-studio",
		},
		{
			name:     "python httpx script",
			path:     "/v1/chat/completions",
			headers:  map[string]string{"User-Agent": "python-httpx/0.27.2"},
			want:     operation_setting.ClientProfileScriptUnknown,
			wantRule: "ua:script_sdk",
		},
		{
			name:     "empty ua",
			path:     "/v1/chat/completions",
			headers:  map[string]string{},
			want:     operation_setting.ClientProfileScriptUnknown,
			wantRule: "ua:empty",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := makeTestGinRequest(http.MethodPost, tc.path, tc.headers, `{"model":"gpt-5-codex","input":"hi"}`)
			res := DetectClientProfile(c)
			require.NotNil(t, res)
			assert.Equal(t, tc.want, res.Profile)
			assert.Equal(t, tc.wantRule, res.MatchedRule)
		})
	}
}

func TestDetectClientProfileBodySignalsAndBodyRestored(t *testing.T) {
	setupClientProfileTestSetting(t, operation_setting.ClientRoutingModeEnforce, nil)

	body := `{"model":"gpt-5-codex","instructions":"You are Codex, an agent.","tools":[{"type":"function","name":"apply_patch"},{"type":"function","name":"shell_command"}],"input":"hello"}`
	c := makeTestGinRequest(http.MethodPost, "/v1/responses", map[string]string{"User-Agent": "custom-proxy/1.0"}, body)

	res := DetectClientProfile(c)
	require.NotNil(t, res)
	assert.Equal(t, operation_setting.ClientProfileCodexCLI, res.Profile)
	assert.Equal(t, "system:codex", res.MatchedRule)

	// 验证请求体已被 Seek(0) 完整还原，下游仍能读取完整原文
	restored, err := io.ReadAll(c.Request.Body)
	require.NoError(t, err)
	assert.Equal(t, body, string(restored))
}

func TestDetectClientProfileLargeBodyFallsBackToHeader(t *testing.T) {
	setupClientProfileTestSetting(t, operation_setting.ClientRoutingModeShadow, nil)

	huge := `{"model":"gpt-5","instructions":"You are Codex","pad":"` + strings.Repeat("a", clientProfileMaxInspectBodyBytes+1024) + `"}`
	c := makeTestGinRequest(http.MethodPost, "/v1/responses", map[string]string{"User-Agent": "python-httpx/0.27"}, huge)
	res := DetectClientProfile(c)
	require.NotNil(t, res)
	assert.Equal(t, operation_setting.ClientProfileScriptUnknown, res.Profile)
	assert.Equal(t, "ua:script_sdk", res.MatchedRule)
}

func TestDetectClientProfileCustomRuleTakesPrecedence(t *testing.T) {
	setupClientProfileTestSetting(t, operation_setting.ClientRoutingModeEnforce, []operation_setting.ClientProfileRule{
		{
			Name:       "internal-codex-gw",
			Profile:    operation_setting.ClientProfileCodexCLI,
			Enabled:    true,
			UAContains: []string{"my-internal-runner"},
		},
	})

	c := makeTestGinRequest(http.MethodPost, "/v1/chat/completions", map[string]string{"User-Agent": "my-internal-runner/2.0 opencode"}, `{}`)
	res := DetectClientProfile(c)
	require.NotNil(t, res)
	assert.Equal(t, operation_setting.ClientProfileCodexCLI, res.Profile)
	assert.Equal(t, "custom:internal-codex-gw", res.MatchedRule)
}

func TestMaskUserAgentAndAdminInfoNoSecrets(t *testing.T) {
	ua := "codex/1.0\r\nAuthorization: Bearer eyJhbGciOiJIUzI1NiJ9 sk-1234567890abcdef user@example.com " + strings.Repeat("x", 150)
	masked := MaskUserAgent(ua)
	assert.NotContains(t, masked, "sk-1234567890abcdef")
	assert.NotContains(t, masked, "eyJhbGciOiJIUzI1NiJ9")
	assert.NotContains(t, masked, "user@example.com")
	assert.NotContains(t, masked, "\n")
	assert.NotContains(t, masked, "\r")
	assert.LessOrEqual(t, len([]rune(masked)), clientProfileMaxMaskedUARunes)

	setupClientProfileTestSetting(t, operation_setting.ClientRoutingModeEnforce, nil)
	c := makeTestGinRequest(http.MethodPost, "/v1/responses", map[string]string{"User-Agent": "opencode/0.3.1"}, `{}`)
	DetectClientProfile(c)
	RecordClientRoutingSkip(c, 74, false, ClientAffinityDetourReasonProfileMismatch)
	UpdateClientRoutingFinalChannel(c, 80)

	adminInfo := make(map[string]interface{})
	AppendClientRoutingAdminInfo(c, adminInfo)
	cr, ok := adminInfo["client_routing"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "opencode", cr["client_profile"])
	assert.Equal(t, []int{74}, cr["skipped_channels"])
	assert.Equal(t, 80, cr["final_channel_id"])
	assert.Equal(t, ClientAffinityDetourReasonProfileMismatch, cr["detour_reason"])
}

func TestDetectClientProfileOffReturnsNil(t *testing.T) {
	setupClientProfileTestSetting(t, operation_setting.ClientRoutingModeOff, nil)
	c := makeTestGinRequest(http.MethodPost, "/v1/responses", map[string]string{"Originator": "codex_cli_rs"}, `{}`)
	assert.Nil(t, DetectClientProfile(c))
	assert.Equal(t, "", GetClientProfile(c))
}
