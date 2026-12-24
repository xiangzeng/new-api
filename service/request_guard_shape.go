package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// RequestGuardShape 请求结构画像（不含正文原文，可安全写入 admin_info）。
type RequestGuardShape struct {
	Parsed                bool   `json:"parsed"`
	BodySkipped           bool   `json:"body_skipped,omitempty"`
	Model                 string `json:"model,omitempty"`
	Stream                bool   `json:"stream"`
	MessageCount          int    `json:"message_count"`
	UserMessageCount      int    `json:"user_message_count"`
	AssistantMessageCount int    `json:"assistant_message_count"`
	SystemCount           int    `json:"system_count"`
	ToolsCount            int    `json:"tools_count"`
	HasToolResult         bool   `json:"has_tool_result,omitempty"`
	HasMedia              bool   `json:"has_media,omitempty"`
	TotalTextChars        int    `json:"total_text_chars"`
	EstimatedInputTokens  int    `json:"est_input_tokens"`
}

// IsNonStreamSingleTurnNoTools 判断是否符合「非流式 + 单轮 + 无工具」高危形态。
// 与现有 AntiDistill 不同，这里不设 1024 token 上限，覆盖 6000 字等中长单轮毒请求。
func (s RequestGuardShape) IsNonStreamSingleTurnNoTools(minChars int) bool {
	if !s.Parsed || s.Stream || s.ToolsCount > 0 || s.HasToolResult {
		return false
	}
	if s.UserMessageCount != 1 || s.AssistantMessageCount != 0 || s.MessageCount != 1 {
		return false
	}
	return s.TotalTextChars >= minChars
}

// IsSafeCodingShape 判断是否具备正常代码助手/交互会话的结构特征（流式、带工具或多轮）。
func (s RequestGuardShape) IsSafeCodingShape() bool {
	if !s.Parsed {
		return false
	}
	return s.Stream || s.ToolsCount > 0 || s.HasToolResult || s.MessageCount > 1
}

type parsedGuardPayload struct {
	Shape       RequestGuardShape
	SystemText  string
	UserText    string
	ContentHash string // 完整 64 位小写 SHA-256 hex
}

func IsGeminiGenerationPath(path string) bool {
	return (strings.HasPrefix(path, "/v1beta/models/") || strings.HasPrefix(path, "/v1/models/")) &&
		(strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent"))
}

type guardGeminiContent struct {
	Role  string `json:"role"`
	Parts []any  `json:"parts"`
}

type guardRawRequest struct {
	Contents               []guardGeminiContent `json:"contents"`
	SystemInstruction      guardGeminiContent   `json:"systemInstruction"`
	SystemInstructionSnake guardGeminiContent   `json:"system_instruction"`
	Model                  string               `json:"model"`
	Stream                 bool                 `json:"stream"`
	Messages               []guardRawMessage    `json:"messages"`
	Tools                  []json.RawMessage    `json:"tools"`
	Functions              []json.RawMessage    `json:"functions"`
	System                 any                  `json:"system"`
	Input                  json.RawMessage      `json:"input"`
	Instructions           string               `json:"instructions"`
	PreviousResponseID     string               `json:"previous_response_id"`
	Conversation           json.RawMessage      `json:"conversation"`
	Prompt                 json.RawMessage      `json:"prompt"`
}

type guardRawMessage struct {
	Type       string            `json:"type"`
	Role       string            `json:"role"`
	Content    any               `json:"content"`
	ToolCallID string            `json:"tool_call_id"`
	ToolCalls  []json.RawMessage `json:"tool_calls"`
}

// parseRequestGuardPayload 解析 Gemini / Claude / OpenAI Chat / OpenAI Responses 请求体，提取画像、
// 文本片段与归一化内容指纹。解析失败时返回 Parsed=false，不影响后续协议校验。
func parseRequestGuardPayload(format types.RelayFormat, body []byte, path string) parsedGuardPayload {
	var raw guardRawRequest
	if len(body) == 0 || common.Unmarshal(body, &raw) != nil {
		return parsedGuardPayload{}
	}

	shape := RequestGuardShape{
		Parsed:     true,
		Model:      strings.TrimSpace(raw.Model),
		Stream:     raw.Stream,
		ToolsCount: len(raw.Tools) + len(raw.Functions),
	}

	if format == types.RelayFormatGemini {
		// Gemini 的模型和流式标识来自路径，不能信任正文同名字段。
		_, suffix, _ := strings.Cut(path, "/models/")
		shape.Model, _, _ = strings.Cut(suffix, ":")
		shape.Stream = strings.HasSuffix(path, ":streamGenerateContent")
		raw.System = append(raw.SystemInstruction.Parts, raw.SystemInstructionSnake.Parts...)
		raw.Messages = nil
		for _, content := range raw.Contents {
			role := content.Role
			switch role {
			case "":
				role = "user"
			case "model":
				role = "assistant"
			}
			for _, part := range content.Parts {
				block, _ := part.(map[string]any)
				if block["functionCall"] != nil || block["functionResponse"] != nil || block["function_call"] != nil || block["function_response"] != nil {
					shape.HasToolResult = true
				}
				if block["inlineData"] != nil || block["fileData"] != nil || block["inline_data"] != nil || block["file_data"] != nil {
					shape.HasMedia = true
				}
			}
			raw.Messages = append(raw.Messages, guardRawMessage{Role: role, Content: content.Parts})
		}
	}
	var sysBuf, userBuf strings.Builder
	isResponses := format == types.RelayFormatOpenAIResponses

	appendText := func(dst *strings.Builder, s string) {
		if s == "" {
			return
		}
		if dst.Len() > 0 {
			dst.WriteByte('\n')
		}
		dst.WriteString(s)
	}

	extractContent := func(dst *strings.Builder, content any) {
		switch v := content.(type) {
		case string:
			appendText(dst, v)
		case []any:
			for _, item := range v {
				block, ok := item.(map[string]any)
				if !ok {
					continue
				}
				bType, _ := block["type"].(string)
				switch bType {
				case "text", "input_text", "output_text":
					if t, ok := block["text"].(string); ok {
						appendText(dst, t)
					}
				case "tool_result", "tool_use", "function_call", "function_call_output":
					shape.HasToolResult = true
				case "image", "image_url", "input_image", "document", "input_file", "input_audio":
					shape.HasMedia = true
				default:
					if t, ok := block["text"].(string); ok && t != "" {
						appendText(dst, t)
					}
				}
			}
		}
	}

	if raw.System != nil {
		before := sysBuf.Len()
		extractContent(&sysBuf, raw.System)
		if sysBuf.Len() > before {
			shape.SystemCount++
		}
	}
	if strings.TrimSpace(raw.Instructions) != "" {
		appendText(&sysBuf, raw.Instructions)
		shape.SystemCount++
	}

	var messages []guardRawMessage
	if isResponses {
		if raw.PreviousResponseID != "" || (len(raw.Conversation) > 0 && common.GetJsonType(raw.Conversation) != "null") {
			// 多轮有状态会话，记作多轮避免误判单轮
			shape.MessageCount++
		}
		switch common.GetJsonType(raw.Input) {
		case "string":
			var text string
			if common.Unmarshal(raw.Input, &text) == nil {
				shape.MessageCount++
				shape.UserMessageCount++
				appendText(&userBuf, text)
			}
		case "array":
			_ = common.Unmarshal(raw.Input, &messages)
		}
	} else {
		messages = raw.Messages
		if format == types.RelayFormatOpenAI && len(messages) == 0 && common.GetJsonType(raw.Prompt) == "string" {
			var text string
			if common.Unmarshal(raw.Prompt, &text) == nil {
				messages = []guardRawMessage{{Role: "user", Content: text}}
			}
		}
	}

	for _, m := range messages {
		if m.ToolCallID != "" || len(m.ToolCalls) > 0 || m.Type == "function_call" || m.Type == "function_call_output" {
			shape.HasToolResult = true
		}
		role := strings.ToLower(strings.TrimSpace(m.Role))
		switch role {
		case "system", "developer":
			before := sysBuf.Len()
			extractContent(&sysBuf, m.Content)
			if sysBuf.Len() > before {
				shape.SystemCount++
			}
		case "user":
			shape.MessageCount++
			shape.UserMessageCount++
			extractContent(&userBuf, m.Content)
		case "assistant":
			shape.MessageCount++
			shape.AssistantMessageCount++
			extractContent(&userBuf, m.Content)
		case "tool":
			shape.MessageCount++
			shape.HasToolResult = true
		default:
			if m.Type != "" && m.Type != "message" {
				shape.MessageCount++
			}
		}
	}

	sysText := sysBuf.String()
	userText := userBuf.String()
	shape.TotalTextChars, shape.EstimatedInputTokens = estimateGuardTextStats(sysText, userText)

	return parsedGuardPayload{
		Shape:       shape,
		SystemText:  sysText,
		UserText:    userText,
		ContentHash: computeGuardContentHash(shape.Model, shape.Stream, sysText, userText),
	}
}

func estimateGuardTextStats(texts ...string) (chars int, estTokens int) {
	units := 0
	for _, s := range texts {
		for _, r := range s {
			chars++
			if r < utf8.RuneSelf {
				units++
			} else {
				units += 4
			}
		}
	}
	return chars, (units + 3) / 4
}

// computeGuardContentHash 归一化空白后计算内容 SHA-256 指纹，供跨请求 502 防重发与阶段 2 Jev 缓存复用。
func computeGuardContentHash(model string, stream bool, sysText, userText string) string {
	h := sha256.New()
	h.Write([]byte(strings.ToLower(strings.TrimSpace(model))))
	h.Write([]byte{0})
	if stream {
		h.Write([]byte("1"))
	} else {
		h.Write([]byte("0"))
	}
	h.Write([]byte{0})
	writeNormalizedSpaces(h, sysText)
	h.Write([]byte{0})
	writeNormalizedSpaces(h, userText)
	return hex.EncodeToString(h.Sum(nil))
}

func writeNormalizedSpaces(w interface{ Write([]byte) (int, error) }, s string) {
	inSpace := false
	buf := make([]byte, 0, min(len(s), 4096))
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			if !inSpace && len(buf) > 0 {
				buf = append(buf, ' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		buf = append(buf, b)
		if len(buf) >= 4096 {
			_, _ = w.Write(buf)
			buf = buf[:0]
		}
	}
	if len(buf) > 0 {
		// 去掉末尾多余空格
		if buf[len(buf)-1] == ' ' {
			buf = buf[:len(buf)-1]
		}
		if len(buf) > 0 {
			_, _ = w.Write(buf)
		}
	}
}

// buildHeadTailSlice 超过 maxBytes 时保留首尾各半（UTF-8 安全截断），且将分隔符计入预算保证 len <= maxBytes 与幂等性。
func buildHeadTailSlice(text string, maxBytes int) string {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text
	}
	const sep = "\n...\n"
	budget := maxBytes - len(sep)
	if budget <= 2 {
		return trimUTF8Prefix(text, maxBytes)
	}
	half := budget / 2
	head := trimUTF8Prefix(text, half)
	tail := trimUTF8Suffix(text, budget-len(head))
	return head + sep + tail
}

func buildReviewExcerpts(sysText, userText string, maxTotalBytes int) (string, string) {
	if maxTotalBytes < 512 {
		maxTotalBytes = 512
	}
	sysLimit := maxTotalBytes / 4
	userLimit := maxTotalBytes - sysLimit
	return buildHeadTailSlice(sysText, sysLimit), buildHeadTailSlice(userText, userLimit)
}

func trimUTF8Prefix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

func trimUTF8Suffix(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// BuildRequestGuardReviewInputFromBody 供离线回放工具（cmd/jev-replay）直接复用生产解析、
// 归一化内容哈希与首尾裁剪逻辑，保证离线校准与线上请求载荷完全同构。
func BuildRequestGuardReviewInputFromBody(format types.RelayFormat, body []byte, maxExcerptBytes int) (RequestGuardReviewInput, bool) {
	parsed := parseRequestGuardPayload(format, body, "")
	if !parsed.Shape.Parsed {
		return RequestGuardReviewInput{}, false
	}
	sysExcerpt, userExcerpt := buildReviewExcerpts(parsed.SystemText, parsed.UserText, maxExcerptBytes)
	return RequestGuardReviewInput{
		Model:         parsed.Shape.Model,
		Format:        format,
		ContentHash:   parsed.ContentHash,
		SystemExcerpt: sysExcerpt,
		UserExcerpt:   userExcerpt,
		Shape:         parsed.Shape,
	}, true
}

// BuildRequestGuardReviewInputFromTexts 供非标准请求体（如 Kiro-RS conversationState dump）
// 复用生产归一化哈希、字数估算与首尾裁剪逻辑。
func BuildRequestGuardReviewInputFromTexts(model string, stream bool, sysText, userText string, shape RequestGuardShape, maxExcerptBytes int) RequestGuardReviewInput {
	shape.Parsed = true
	if shape.Model == "" {
		shape.Model = strings.TrimSpace(model)
	}
	shape.Stream = stream
	shape.TotalTextChars, shape.EstimatedInputTokens = estimateGuardTextStats(sysText, userText)
	sysExcerpt, userExcerpt := buildReviewExcerpts(sysText, userText, maxExcerptBytes)
	return RequestGuardReviewInput{
		Model:         shape.Model,
		Format:        types.RelayFormatClaude,
		ContentHash:   computeGuardContentHash(shape.Model, shape.Stream, sysText, userText),
		SystemExcerpt: sysExcerpt,
		UserExcerpt:   userExcerpt,
		Shape:         shape,
	}
}
