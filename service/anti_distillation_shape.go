package service

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// 只解析画像需要的字段，完整协议校验仍由后续入口负责。
type distillRequest struct {
	Model              string           `json:"model"`
	Stream             bool             `json:"stream"`
	Messages           []distillMessage `json:"messages"`
	Tools              []struct{}       `json:"tools"`
	Functions          []struct{}       `json:"functions"`
	System             any              `json:"system"`
	Input              json.RawMessage  `json:"input"`
	Instructions       string           `json:"instructions"`
	PreviousResponseID string           `json:"previous_response_id"`
	Conversation       json.RawMessage  `json:"conversation"`
	Prompt             json.RawMessage  `json:"prompt"`
}

type distillMessage struct {
	Type       string     `json:"type"`
	Role       string     `json:"role"`
	Content    any        `json:"content"`
	ToolCallID string     `json:"tool_call_id"`
	ToolCalls  []struct{} `json:"tool_calls"`
}

// 只用于画像，不参与计费。以 1/4 token 为单位累计，避免分段取整。
type distillInput struct {
	limit, units int
	hasUser      bool
	responses    bool
}

func (in *distillInput) text(s string) bool {
	for _, r := range s {
		if r < utf8.RuneSelf {
			in.units++
		} else {
			in.units += 4
		}
		if (in.units+3)/4 > in.limit {
			return false
		}
	}
	return true
}

func (in *distillInput) message(role string, content any) bool {
	switch role {
	case "user":
		if in.hasUser {
			return false
		}
		in.hasUser = true
	case "system", "developer":
	default:
		return false
	}
	before := in.units
	switch v := content.(type) {
	case string:
		if !in.text(v) {
			return false
		}
	case []any:
		for _, part := range v {
			block, ok := part.(map[string]any)
			if !ok || (block["type"] != "text" && !(in.responses && block["type"] == "input_text")) {
				// tool_result、图片、文件和未知块均不作短文本处理。
				return false
			}
			text, ok := block["text"].(string)
			if !ok || !in.text(text) {
				return false
			}
		}
	default:
		return false
	}
	return role != "user" || in.units > before
}

func distillProfile(format types.RelayFormat, body []byte, limit int) (string, bool) {
	var r distillRequest
	if common.Unmarshal(body, &r) != nil || r.Stream || len(r.Tools) != 0 || len(r.Functions) != 0 {
		return "", false
	}
	in := distillInput{limit: limit, responses: format == types.RelayFormatOpenAIResponses}
	if r.System != nil && !in.message("system", r.System) {
		return "", false
	}
	if !in.text(r.Instructions) {
		return "", false
	}
	var messages []distillMessage
	if in.responses {
		if r.PreviousResponseID != "" || (len(r.Conversation) > 0 && common.GetJsonType(r.Conversation) != "null") || len(r.Prompt) > 0 {
			return "", false
		}
		switch common.GetJsonType(r.Input) {
		case "string":
			var text string
			return r.Model, common.Unmarshal(r.Input, &text) == nil && in.message("user", text)
		case "array":
			if common.Unmarshal(r.Input, &messages) != nil {
				return "", false
			}
		default:
			return "", false
		}
	} else {
		messages = r.Messages
	}
	for _, m := range messages {
		if (m.Type != "" && m.Type != "message") || m.ToolCallID != "" || len(m.ToolCalls) != 0 || !in.message(m.Role, m.Content) {
			return "", false
		}
	}
	return r.Model, in.hasUser
}
