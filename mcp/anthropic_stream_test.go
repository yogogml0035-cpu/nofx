package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedactedThinkingRelayKeepsData(t *testing.T) {
	client := NewClient(WithProvider(ProviderClaude), WithModel("claude-test")).(*Client)
	resp, err := client.parseAnthropicMessagesSSE(strings.NewReader(
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"opaque-blob"}}`+"\n\n"+
			`data: {"type":"content_block_stop","index":0}`+"\n\n"+
			`data: {"type":"message_stop"}`+"\n\n"), nil, nil, nil)
	require.NoError(t, err)

	require.Len(t, resp.RawThinkingBlocks, 1)
	var block map[string]any
	require.NoError(t, json.Unmarshal(resp.RawThinkingBlocks[0], &block))
	assert.Equal(t, "redacted_thinking", block["type"])
	assert.Equal(t, "opaque-blob", block["data"])
	_, hasThinking := block["thinking"]
	assert.False(t, hasThinking, "a redacted_thinking block must not carry an empty thinking field")
}
