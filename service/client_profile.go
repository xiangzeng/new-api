package service

import (
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const (
	ginKeyClientProfileResult = "client_profile_result"

	clientProfileMaxInspectBodyBytes = 256 << 10
	clientProfileMaxSystemScanBytes  = 4096
	clientProfileMaxToolNames        = 64
	clientProfileMaxMaskedUARunes    = 120

	ClientAffinityDetourReasonProfileMismatch = operation_setting.ClientProfileMismatch
)

var (
	reMaskSK     = regexp.MustCompile(`(?i)\bsk-[a-z0-9_-]{8,}`)
	reMaskBearer = regexp.MustCompile(`(?i)\bbearer\s+[a-z0-9._~+/=-]+`)
	reMaskEmail  = regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}`)
	reMaskToken  = regexp.MustCompile(`[a-zA-Z0-9_\-]{32,}`)
)

// ClientProfileResult 单次请求的客户端画像识别与分流决策轨迹。
// 严禁存放请求正文、提示词片段、Authorization 或 API Key。
type ClientProfileResult struct {
	Profile           string
	MatchedRule       string
	Mode              string
	RequestPath       string
	MaskedUA          string
	SkippedChannels   []int
	WouldSkipChannels []int
	FinalChannelID    int
	Detour            bool
	DetourReason      string
	MatchedRiskTags   []string
	FallbackBypass    bool

	mu            sync.Mutex
	statsRecorded bool
}

type clientProfileBodySignals struct {
	SystemLower string
	ToolNames   map[string]struct{}
	Parsed      bool
}

func isClientProfileInspectedPath(path string) bool {
	switch path {
	case "/v1/responses", "/v1/responses/compact", "/v1/chat/completions", "/v1/messages", "/v1/completions":
		return true
	default:
		return IsGeminiGenerationPath(path)
	}
}

// DetectClientProfile 在入口处识别客户端画像并写入 gin.Context。
// 级联关闭或全局 client_routing_mode=off 时直接返回 nil，保持零热路径开销。
func DetectClientProfile(c *gin.Context) *ClientProfileResult {
	if c == nil || c.Request == nil || c.Request.URL == nil {
		return nil
	}
	if !CascadeEnabled() {
		return nil
	}
	mode := operation_setting.GetCascadeSetting().GetClientRoutingMode()
	if mode == operation_setting.ClientRoutingModeOff {
		return nil
	}
	path := c.Request.URL.Path
	if !isClientProfileInspectedPath(path) {
		return nil
	}

	headers := c.Request.Header
	rawUA := headers.Get("User-Agent")
	maskedUA := MaskUserAgent(rawUA)

	var bodySignals clientProfileBodySignals
	bodyLoaded := false
	ensureBody := func() clientProfileBodySignals {
		if bodyLoaded {
			return bodySignals
		}
		bodyLoaded = true
		bodySignals = extractClientProfileBodySignals(c)
		return bodySignals
	}

	profile, matchedRule := matchCustomClientProfileRules(path, headers, rawUA, ensureBody)
	if profile == "" {
		profile, matchedRule = matchBuiltinClientProfileByHeader(path, headers, rawUA)
	}
	if profile == "" {
		profile, matchedRule = matchBuiltinClientProfileByBody(path, ensureBody())
	}
	if profile == "" {
		profile, matchedRule = classifyUnknownClientProfile(rawUA)
	}

	res := &ClientProfileResult{
		Profile:     profile,
		MatchedRule: matchedRule,
		Mode:        mode,
		RequestPath: path,
		MaskedUA:    maskedUA,
	}
	c.Set(ginKeyClientProfileResult, res)
	return res
}

func matchCustomClientProfileRules(path string, headers http.Header, rawUA string, ensureBody func() clientProfileBodySignals) (string, string) {
	setting := operation_setting.GetCascadeClientRoutingSetting()
	if setting == nil || len(setting.CustomRules) == 0 {
		return "", ""
	}
	uaLower := strings.ToLower(strings.TrimSpace(rawUA))
	for _, rule := range setting.CustomRules {
		if !rule.Enabled {
			continue
		}
		profile := strings.ToLower(strings.TrimSpace(rule.Profile))
		if !operation_setting.IsValidClientProfile(profile) {
			continue
		}
		if len(rule.Paths) > 0 && !pathMatchesAny(path, rule.Paths) {
			continue
		}
		var sig clientProfileBodySignals
		if rule.NeedsBody() {
			sig = ensureBody()
		}
		if matchCustomRule(rule, headers, uaLower, sig) {
			name := strings.TrimSpace(rule.Name)
			if name == "" {
				name = profile
			}
			return profile, "custom:" + name
		}
	}
	return "", ""
}

func pathMatchesAny(path string, patterns []string) bool {
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

func matchCustomRule(rule operation_setting.ClientProfileRule, headers http.Header, uaLower string, sig clientProfileBodySignals) bool {
	checks := 0
	matched := 0
	record := func(ok bool) {
		checks++
		if ok {
			matched++
		}
	}

	if len(rule.UAPrefixes) > 0 {
		ok := false
		for _, prefix := range rule.UAPrefixes {
			if p := strings.ToLower(strings.TrimSpace(prefix)); p != "" && strings.HasPrefix(uaLower, p) {
				ok = true
				break
			}
		}
		record(ok)
	}
	if len(rule.UAContains) > 0 {
		ok := false
		for _, sub := range rule.UAContains {
			if s := strings.ToLower(strings.TrimSpace(sub)); s != "" && strings.Contains(uaLower, s) {
				ok = true
				break
			}
		}
		record(ok)
	}
	if len(rule.HeaderExists) > 0 {
		ok := false
		for _, hName := range rule.HeaderExists {
			if hName = strings.TrimSpace(hName); hName != "" && headers.Get(hName) != "" {
				ok = true
				break
			}
		}
		record(ok)
	}
	if len(rule.HeaderContains) > 0 {
		ok := false
		for hName, subs := range rule.HeaderContains {
			val := strings.ToLower(headers.Get(strings.TrimSpace(hName)))
			if val == "" {
				continue
			}
			for _, sub := range subs {
				if s := strings.ToLower(strings.TrimSpace(sub)); s != "" && strings.Contains(val, s) {
					ok = true
					break
				}
			}
			if ok {
				break
			}
		}
		record(ok)
	}
	if len(rule.SystemContains) > 0 {
		ok := false
		if sig.Parsed && sig.SystemLower != "" {
			for _, sub := range rule.SystemContains {
				if s := strings.ToLower(strings.TrimSpace(sub)); s != "" && strings.Contains(sig.SystemLower, s) {
					ok = true
					break
				}
			}
		}
		record(ok)
	}
	if len(rule.ToolNames) > 0 {
		ok := false
		if sig.Parsed && len(sig.ToolNames) > 0 {
			for _, tool := range rule.ToolNames {
				if t := strings.ToLower(strings.TrimSpace(tool)); t != "" {
					if _, exists := sig.ToolNames[t]; exists {
						ok = true
						break
					}
				}
			}
		}
		record(ok)
	}

	if checks == 0 {
		return false
	}
	if rule.RequireAll {
		return matched == checks
	}
	return matched > 0
}

func matchBuiltinClientProfileByHeader(path string, headers http.Header, rawUA string) (string, string) {
	uaLower := strings.ToLower(strings.TrimSpace(rawUA))
	originator := strings.ToLower(strings.TrimSpace(headers.Get("Originator")))
	anthropicBeta := strings.ToLower(headers.Get("Anthropic-Beta"))
	xTitle := strings.ToLower(headers.Get("X-Title"))
	referer := strings.ToLower(headers.Get("HTTP-Referer"))
	origin := strings.ToLower(headers.Get("Origin"))

	// 1. Codex CLI（最高特异性，含 /v1/responses 与 /v1/responses/compact）
	if strings.Contains(originator, "codex") {
		return operation_setting.ClientProfileCodexCLI, "header:originator"
	}
	for _, prefix := range []string{"codex_cli_rs/", "codex/", "codex-cli/", "codex_vscode/"} {
		if strings.HasPrefix(uaLower, prefix) {
			return operation_setting.ClientProfileCodexCLI, "ua:" + strings.TrimSuffix(prefix, "/")
		}
	}
	for hName := range headers {
		if strings.HasPrefix(strings.ToLower(hName), "x-codex-") {
			return operation_setting.ClientProfileCodexCLI, "header:x-codex"
		}
	}

	// 2. Claude Code
	for _, prefix := range []string{"claude-cli/", "claude-code/"} {
		if strings.HasPrefix(uaLower, prefix) {
			return operation_setting.ClientProfileClaudeCode, "ua:" + strings.TrimSuffix(prefix, "/")
		}
	}
	if strings.Contains(anthropicBeta, "claude-code") {
		return operation_setting.ClientProfileClaudeCode, "header:anthropic-beta"
	}

	// 3. OpenCode
	if strings.Contains(uaLower, "opencode") || strings.Contains(xTitle, "opencode") || strings.Contains(referer, "opencode") {
		if strings.Contains(uaLower, "opencode") {
			return operation_setting.ClientProfileOpenCode, "ua:opencode"
		}
		return operation_setting.ClientProfileOpenCode, "header:opencode"
	}

	// 4. Cursor / Cline 等 IDE Agent
	for _, kw := range []string{
		"cursor/", "cline/", "roo-code/", "roocode/", "kilo-code/",
		"continue/", "aider/", "windsurf/", "zed/", "trae/", "vscode/",
	} {
		if strings.Contains(uaLower, kw) || strings.Contains(xTitle, strings.TrimSuffix(kw, "/")) || strings.Contains(referer, strings.TrimSuffix(kw, "/")) {
			return operation_setting.ClientProfileCursorCline, "ua:" + strings.TrimSuffix(kw, "/")
		}
	}

	// 5. 普通聊天客户端（Cherry Studio / LobeChat / Chatbox 等）
	// 注意：仅在非明确 coding agent 命中后判定；避免误伤浏览器内嵌的 Codex/Claude。
	for _, kw := range []string{
		"cherry-studio", "cherry studio", "cherrystudio", "lobechat", "lobe-chat", "lobe chat",
		"chatbox", "nextchat", "chatgpt-next-web", "open-webui", "open webui", "openwebui",
		"kelivo", "rikkahub", "sillytavern", "tavernai", "raycast", "immersive-translate",
	} {
		if strings.Contains(uaLower, kw) || strings.Contains(xTitle, kw) || strings.Contains(referer, kw) || strings.Contains(origin, kw) {
			return operation_setting.ClientProfileChatClient, "client:" + strings.ReplaceAll(kw, " ", "-")
		}
	}
	if strings.Contains(uaLower, "mozilla/5.0") && !strings.HasPrefix(path, "/v1/responses") {
		return operation_setting.ClientProfileChatClient, "ua:browser"
	}
	return "", ""
}

func matchBuiltinClientProfileByBody(path string, sig clientProfileBodySignals) (string, string) {
	if !sig.Parsed {
		return "", ""
	}
	sys := sig.SystemLower

	// Codex CLI：/v1/responses* 且 instructions 含特征词，或命中 >=2 个 Codex 专属工具
	if strings.HasPrefix(path, "/v1/responses") {
		if strings.Contains(sys, "you are codex") {
			return operation_setting.ClientProfileCodexCLI, "system:codex"
		}
		codexToolHits := 0
		for _, tool := range []string{"apply_patch", "shell_command", "exec_command", "update_plan", "write_stdin"} {
			if _, ok := sig.ToolNames[tool]; ok {
				codexToolHits++
			}
		}
		if codexToolHits >= 2 {
			return operation_setting.ClientProfileCodexCLI, "tools:codex"
		}
	}

	// Claude Code
	if strings.Contains(sys, "x-anthropic-billing-header: cc_version=") || strings.Contains(sys, "you are claude code") {
		return operation_setting.ClientProfileClaudeCode, "system:claude_code"
	}

	// OpenCode
	if strings.Contains(sys, "you are opencode") {
		return operation_setting.ClientProfileOpenCode, "system:opencode"
	}

	// Cursor / Cline / Roo
	for _, kw := range []string{"you are cline", "you are roo", "you are cursor"} {
		if strings.Contains(sys, kw) {
			return operation_setting.ClientProfileCursorCline, "system:" + strings.TrimPrefix(kw, "you are ")
		}
	}
	return "", ""
}

func classifyUnknownClientProfile(rawUA string) (string, string) {
	uaLower := strings.ToLower(strings.TrimSpace(rawUA))
	if uaLower == "" {
		return operation_setting.ClientProfileScriptUnknown, "ua:empty"
	}
	for _, kw := range []string{
		"python-httpx", "python-requests", "openai-python", "openai-node",
		"curl/", "go-http-client", "axios/", "undici", "node-fetch", "wget/",
	} {
		if strings.Contains(uaLower, kw) {
			return operation_setting.ClientProfileScriptUnknown, "ua:script_sdk"
		}
	}
	return operation_setting.ClientProfileScriptUnknown, "fallback:unknown"
}

// extractClientProfileBodySignals 复用 common.GetBodyStorage 无损提取系统提示词前缀与工具名集合。
// 对超大 Body 或落盘 Body 安全跳过，避免内存峰值，并严格 Seek(0) 还原 c.Request.Body。
func extractClientProfileBodySignals(c *gin.Context) clientProfileBodySignals {
	if c == nil || c.Request == nil {
		return clientProfileBodySignals{}
	}
	if c.Request.ContentLength > clientProfileMaxInspectBodyBytes {
		return clientProfileBodySignals{}
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage == nil {
		return clientProfileBodySignals{}
	}
	defer func() {
		_, _ = storage.Seek(0, io.SeekStart)
		c.Request.Body = io.NopCloser(storage)
	}()
	if storage.IsDisk() || storage.Size() > clientProfileMaxInspectBodyBytes {
		return clientProfileBodySignals{}
	}
	body, err := storage.Bytes()
	if err != nil || len(body) == 0 || !gjson.ValidBytes(body) {
		return clientProfileBodySignals{}
	}

	var sysBuf strings.Builder
	appendSys := func(s string) {
		if s == "" || sysBuf.Len() >= clientProfileMaxSystemScanBytes {
			return
		}
		if sysBuf.Len() > 0 {
			sysBuf.WriteByte('\n')
		}
		remain := clientProfileMaxSystemScanBytes - sysBuf.Len()
		if len(s) > remain {
			s = s[:remain]
		}
		sysBuf.WriteString(s)
	}

	// instructions (Responses API)
	if inst := gjson.GetBytes(body, "instructions"); inst.Type == gjson.String {
		appendSys(inst.String())
	}
	// system (Claude Messages API)
	if sysRes := gjson.GetBytes(body, "system"); sysRes.Exists() {
		extractGjsonText(&sysBuf, sysRes, clientProfileMaxSystemScanBytes)
	}
	// messages role=system|developer (OpenAI Chat API)
	if msgs := gjson.GetBytes(body, "messages"); msgs.IsArray() {
		msgs.ForEach(func(_, m gjson.Result) bool {
			if sysBuf.Len() >= clientProfileMaxSystemScanBytes {
				return false
			}
			role := strings.ToLower(strings.TrimSpace(m.Get("role").String()))
			if role == "system" || role == "developer" {
				extractGjsonText(&sysBuf, m.Get("content"), clientProfileMaxSystemScanBytes)
			}
			return true
		})
	}

	toolNames := make(map[string]struct{})
	addToolName := func(name string) {
		if len(toolNames) >= clientProfileMaxToolNames {
			return
		}
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "" {
			toolNames[name] = struct{}{}
		}
	}
	if tools := gjson.GetBytes(body, "tools"); tools.IsArray() {
		tools.ForEach(func(_, item gjson.Result) bool {
			if len(toolNames) >= clientProfileMaxToolNames {
				return false
			}
			if name := item.Get("name").String(); name != "" {
				addToolName(name)
			} else if name := item.Get("function.name").String(); name != "" {
				addToolName(name)
			}
			return true
		})
	}
	if funcs := gjson.GetBytes(body, "functions"); funcs.IsArray() {
		funcs.ForEach(func(_, item gjson.Result) bool {
			if len(toolNames) >= clientProfileMaxToolNames {
				return false
			}
			addToolName(item.Get("name").String())
			return true
		})
	}

	return clientProfileBodySignals{
		SystemLower: strings.ToLower(sysBuf.String()),
		ToolNames:   toolNames,
		Parsed:      true,
	}
}

func extractGjsonText(dst *strings.Builder, res gjson.Result, maxBytes int) {
	if dst.Len() >= maxBytes || !res.Exists() {
		return
	}
	appendChunk := func(s string) {
		if s == "" || dst.Len() >= maxBytes {
			return
		}
		if dst.Len() > 0 {
			dst.WriteByte('\n')
		}
		remain := maxBytes - dst.Len()
		if len(s) > remain {
			s = s[:remain]
		}
		dst.WriteString(s)
	}
	switch {
	case res.Type == gjson.String:
		appendChunk(res.String())
	case res.IsArray():
		res.ForEach(func(_, item gjson.Result) bool {
			if dst.Len() >= maxBytes {
				return false
			}
			if item.Type == gjson.String {
				appendChunk(item.String())
			} else if t := item.Get("text"); t.Type == gjson.String {
				appendChunk(t.String())
			}
			return true
		})
	}
}

// MaskUserAgent 脱敏并截断 User-Agent，杜绝潜在凭据、邮箱或超长随机令牌进入统计/日志。
func MaskUserAgent(ua string) string {
	if ua == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(ua), 160))
	for _, r := range ua {
		if r == '\r' || r == '\n' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.TrimSpace(b.String())
	clean = reMaskBearer.ReplaceAllString(clean, "Bearer ***")
	clean = reMaskSK.ReplaceAllString(clean, "sk-***")
	clean = reMaskEmail.ReplaceAllString(clean, "***@***")
	clean = reMaskToken.ReplaceAllStringFunc(clean, func(s string) string {
		if len(s) <= 8 {
			return "***"
		}
		return s[:4] + "***" + s[len(s)-4:]
	})
	if utf8.RuneCountInString(clean) > clientProfileMaxMaskedUARunes {
		runes := []rune(clean)
		clean = string(runes[:clientProfileMaxMaskedUARunes-1]) + "…"
	}
	return clean
}

func getClientProfileResult(c *gin.Context) *ClientProfileResult {
	if c == nil {
		return nil
	}
	v, ok := c.Get(ginKeyClientProfileResult)
	if !ok {
		return nil
	}
	res, _ := v.(*ClientProfileResult)
	return res
}

// GetClientProfile 返回当前请求已识别的客户端画像枚举；未启用识别时返回空字符串。
func GetClientProfile(c *gin.Context) string {
	res := getClientProfileResult(c)
	if res == nil {
		return ""
	}
	return res.Profile
}

// RecordClientRoutingSkip 记录选路或归属阶段跳过（或 shadow 拟跳过）的渠道。
func RecordClientRoutingSkip(c *gin.Context, channelID int, shadow bool, detourReason string, tags ...string) {
	if channelID <= 0 {
		return
	}
	res := getClientProfileResult(c)
	if res == nil {
		return
	}
	res.mu.Lock()
	defer res.mu.Unlock()
	for _, tag := range tags {
		if !slices.Contains(res.MatchedRiskTags, tag) {
			res.MatchedRiskTags = append(res.MatchedRiskTags, tag)
		}
	}
	if shadow {
		if !res.Detour && detourReason == operation_setting.RiskGuardDetour {
			res.DetourReason = detourReason
		}
		if !slices.Contains(res.WouldSkipChannels, channelID) {
			res.WouldSkipChannels = append(res.WouldSkipChannels, channelID)
		}
		return
	}
	if !slices.Contains(res.SkippedChannels, channelID) {
		res.SkippedChannels = append(res.SkippedChannels, channelID)
	}
	if !res.Detour || detourReason == operation_setting.RiskGuardDetour {
		res.DetourReason = detourReason
	}
	res.Detour = true
}

// MarkClientRoutingFallbackBypass 标记因全泳道无其他可用渠道而触发的兜底放行。
func MarkClientRoutingFallbackBypass(c *gin.Context) {
	res := getClientProfileResult(c)
	if res == nil {
		return
	}
	res.mu.Lock()
	res.FallbackBypass = true
	res.mu.Unlock()
}

// UpdateClientRoutingFinalChannel 更新最终选定渠道 ID（重试换渠道时同步修正日志落点）。
func UpdateClientRoutingFinalChannel(c *gin.Context, channelID int) {
	if channelID <= 0 {
		return
	}
	res := getClientProfileResult(c)
	if res == nil {
		return
	}
	res.mu.Lock()
	res.FinalChannelID = channelID
	res.mu.Unlock()
}

// FinalizeClientRoutingSelection 在 Distribute 初次选路完成后写入内存滚动统计与脱敏抽样（每请求至多一次）。
func FinalizeClientRoutingSelection(c *gin.Context, group string, channelID int, modelName string) {
	res := getClientProfileResult(c)
	if res == nil {
		return
	}
	res.mu.Lock()
	res.FinalChannelID = channelID
	already := res.statsRecorded
	res.statsRecorded = true
	skipped := slices.Clone(res.SkippedChannels)
	wouldSkip := slices.Clone(res.WouldSkipChannels)
	input := ClientRoutingStatsInput{
		RequestID:         c.GetString(common.RequestIdKey),
		Group:             group,
		Model:             modelName,
		RequestPath:       res.RequestPath,
		MaskedUA:          res.MaskedUA,
		ClientProfile:     res.Profile,
		MatchedRule:       res.MatchedRule,
		Mode:              res.Mode,
		SkippedChannels:   skipped,
		WouldSkipChannels: wouldSkip,
		FinalChannelID:    channelID,
		Detour:            res.Detour,
		DetourReason:      res.DetourReason,
		MatchedRiskTags:   slices.Clone(res.MatchedRiskTags),
		FallbackBypass:    res.FallbackBypass,
	}
	res.mu.Unlock()

	if !already {
		RecordClientRoutingStats(input)
	}
}

// AppendClientRoutingAdminInfo 将客户端画像分流结果挂入 logs.other.admin_info.client_routing（仅管理员可见）。
func AppendClientRoutingAdminInfo(c *gin.Context, adminInfo map[string]interface{}) {
	if c == nil || adminInfo == nil {
		return
	}
	res := getClientProfileResult(c)
	if res == nil {
		return
	}
	res.mu.Lock()
	payload := map[string]interface{}{
		"client_profile":   res.Profile,
		"matched_rule":     res.MatchedRule,
		"mode":             res.Mode,
		"final_channel_id": res.FinalChannelID,
		"detour":           res.Detour,
	}
	if len(res.SkippedChannels) > 0 {
		payload["skipped_channels"] = slices.Clone(res.SkippedChannels)
	}
	if len(res.WouldSkipChannels) > 0 {
		payload["would_skip_channels"] = slices.Clone(res.WouldSkipChannels)
	}
	if len(res.MatchedRiskTags) > 0 {
		payload["matched_risk_tags"] = slices.Clone(res.MatchedRiskTags)
	}
	if res.DetourReason != "" {
		payload["detour_reason"] = res.DetourReason
	}
	if res.FallbackBypass {
		payload["fallback_bypass"] = true
	}
	res.mu.Unlock()
	adminInfo["client_routing"] = payload
}
