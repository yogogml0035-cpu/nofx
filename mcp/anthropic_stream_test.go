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

// A stop_reason other than a finished reply or the output-budget cut is not
// a terminal the caller may record. A refusal, and a turn the model paused,
// fail the stream, as a non-truncation incomplete status fails the
// Responses API.
func TestAnthropicStreamRejectsANonReplyStopReason(t *testing.T) {
	client := NewClient(WithProvider(ProviderClaude), WithModel("claude-test")).(*Client)
	for _, stop := range []string{"refusal", "pause_turn"} {
		t.Run(stop, func(t *testing.T) {
			_, err := client.parseAnthropicMessagesSSE(strings.NewReader(
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`+"\n\n"+
					`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`+"\n\n"+
					`data: {"type":"content_block_stop","index":0}`+"\n\n"+
					`data: {"type":"message_delta","delta":{"stop_reason":"`+stop+`"},"usage":{"output_tokens":3}}`+"\n\n"+
					`data: {"type":"message_stop"}`+"\n\n"), nil, nil, nil)
			require.Error(t, err, "a %s stop is not a successful terminal", stop)
			assert.Contains(t, err.Error(), stop)
		})
	}
}

// The output-budget cut stays a recorded truncation with its reason.
func TestAnthropicStreamKeepsAMaxTokensCutAsATruncation(t *testing.T) {
	client := NewClient(WithProvider(ProviderClaude), WithModel("claude-test")).(*Client)
	resp, err := client.parseAnthropicMessagesSSE(strings.NewReader(
		`data: {"type":"message_start","message":{"id":"msg_cut","usage":{"input_tokens":2,"output_tokens":0}}}`+"\n\n"+
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`+"\n\n"+
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`+"\n\n"+
			`data: {"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":3}}`+"\n\n"+
			`data: {"type":"message_stop"}`+"\n\n"), nil, nil, nil)
	require.NoError(t, err)

	assert.Equal(t, "partial", resp.Content)
	assert.Equal(t, "max_tokens", resp.FinishReason)
	assert.True(t, resp.StreamTerminal)
	require.NotNil(t, resp.Usage)
	assert.Equal(t, 5, resp.Usage.TotalTokens)
}
