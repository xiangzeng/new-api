package dto

import (
	"testing"

	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Claude Code switches effort mid-conversation with an empty system message that only
// carries output_config. If the gateway drops output_config, Anthropic rejects the
// re-marshaled request with "system content must contain at least one block".
func TestClaudeRequestPreservesMessageLevelFields(t *testing.T) {
	raw := []byte(`{
		"model":"claude-opus-5-5",
		"max_tokens":16,
		"messages":[
			{"role":"user","content":[{"type":"text","text":"hi"}]},
			{"role":"system","content":[],"output_config":{"effort":"high"}},
			{"role":"assistant","content":"ok","future_field":{"a":[1,2]}},
			{"role":"user","content":"plain"}
		]
	}`)

	var req ClaudeRequest
	require.NoError(t, kitutil.Unmarshal(raw, &req))
	require.Len(t, req.Messages, 4)
	assert.Equal(t, "system", req.Messages[1].Role)
	assert.Equal(t, "plain", req.Messages[3].GetStringContent())

	out, err := kitutil.Marshal(req)
	require.NoError(t, err)

	msgs := gjson.GetBytes(out, "messages")
	assert.JSONEq(t, `{"role":"user","content":[{"type":"text","text":"hi"}]}`, msgs.Get("0").Raw)
	assert.JSONEq(t, `{"role":"system","content":[],"output_config":{"effort":"high"}}`, msgs.Get("1").Raw)
	assert.JSONEq(t, `{"role":"assistant","content":"ok","future_field":{"a":[1,2]}}`, msgs.Get("2").Raw)
	assert.JSONEq(t, `{"role":"user","content":"plain"}`, msgs.Get("3").Raw)
}
