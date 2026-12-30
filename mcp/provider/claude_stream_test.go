package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"nofx/mcp"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func anthropicEvent(name string, payload any) string {
	raw, _ := json.Marshal(payload)
	return "event: " + name + "\ndata: " + string(raw) + "\n\n"
}

func claudeStreamClient(t *testing.T, body string) *mcp.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	client := NewClaudeClientWithOptions(
		mcp.WithAPIProtocol(mcp.APIProtocolAnthropicMessages),
		mcp.WithAPIKey("test-key"),
		mcp.WithBaseURL(srv.URL),
		mcp.WithHTTPClient(srv.Client()),
		mcp.WithLogger(mcp.NewNoopLogger()),
		mcp.WithMaxRetries(1),
	).(*ClaudeClient)
	return client.Client
}

// Thinking blocks are relayed upstream on the next turn and never become body
// text or a published text delta.
func TestClaudeStreamThinkingNeverEntersTheBody(t *testing.T) {
	body := anthropicEvent("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": "msg_1", "type": "message", "role": "assistant", "content": []any{},
		"usage": map[string]int{"input_tokens": 10, "output_tokens": 1},
	}}) +
		anthropicEvent("content_block_start", map[string]any{"type": "content_block_start", "index": 0,
			"content_block": map[string]any{"type": "thinking", "thinking": ""}}) +
		anthropicEvent("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0,
			"delta": map[string]any{"type": "thinking_delta", "thinking": "internal reasoning"}}) +
		anthropicEvent("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}) +
		anthropicEvent("content_block_start", map[string]any{"type": "content_block_start", "index": 1,
			"content_block": map[string]any{"type": "text", "text": ""}}) +
		anthropicEvent("content_block_delta", map[string]any{"type": "content_block_delta", "index": 1,
			"delta": map[string]any{"type": "text_delta", "text": "visible answer"}}) +
		anthropicEvent("content_block_stop", map[string]any{"type": "content_block_stop", "index": 1}) +
		anthropicEvent("message_delta", map[string]any{"type": "message_delta",
			"delta": map[string]any{"stop_reason": "end_turn"}, "usage": map[string]int{"output_tokens": 6}}) +
		anthropicEvent("message_stop", map[string]any{"type": "message_stop"})
	client := claudeStreamClient(t, body)

	var chunks []string
	var events []mcp.StreamEvent
	resp, err := client.CallWithRequestStreamEvents(context.Background(), &mcp.Request{
		Model: "claude-test", Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}, func(accumulated string) {
		chunks = append(chunks, accumulated)
	}, func(event mcp.StreamEvent) {
		events = append(events, event)
	})
	require.NoError(t, err)

	assert.Equal(t, "visible answer", resp.Content)
	assert.Equal(t, []string{"visible answer"}, chunks)
	require.Len(t, resp.RawThinkingBlocks, 1)
	assert.Contains(t, string(resp.RawThinkingBlocks[0]), "internal reasoning")
	assert.True(t, resp.StreamTerminal)
	assert.Equal(t, "end_turn", resp.FinishReason)
	assert.Equal(t, "msg_1", resp.RequestID)
	require.NotNil(t, resp.Usage)
	assert.Equal(t, 10, resp.Usage.PromptTokens)
	assert.Equal(t, 6, resp.Usage.CompletionTokens)

	var textDeltas, thinkingDeltas []string
	for _, event := range events {
		switch event.Type {
		case mcp.StreamTextDelta:
			textDeltas = append(textDeltas, event.Text)
		case mcp.StreamThinkingDelta:
			thinkingDeltas = append(thinkingDeltas, event.Text)
		}
	}
	assert.Equal(t, []string{"visible answer"}, textDeltas)
	assert.Equal(t, []string{"internal reasoning"}, thinkingDeltas)
}

func TestClaudeStreamAssemblesToolInputFragments(t *testing.T) {
	body := anthropicEvent("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": "msg_2", "type": "message", "role": "assistant", "content": []any{},
		"usage": map[string]int{"input_tokens": 5, "output_tokens": 0},
	}}) +
		anthropicEvent("content_block_start", map[string]any{"type": "content_block_start", "index": 0,
			"content_block": map[string]any{"type": "tool_use", "id": "toolu_1", "name": "get_price", "input": map[string]any{}}}) +
		anthropicEvent("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": `{"sym`}}) +
		anthropicEvent("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": `bol":"BTCUSDT"}`}}) +
		anthropicEvent("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}) +
		anthropicEvent("message_delta", map[string]any{"type": "message_delta",
			"delta": map[string]any{"stop_reason": "tool_use"}, "usage": map[string]int{"output_tokens": 4}}) +
		anthropicEvent("message_stop", map[string]any{"type": "message_stop"})
	client := claudeStreamClient(t, body)

	var events []mcp.StreamEvent
	resp, err := client.CallWithRequestStreamEvents(context.Background(), &mcp.Request{
		Model: "claude-test", Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}, nil, func(event mcp.StreamEvent) {
		events = append(events, event)
	})
	require.NoError(t, err)

	require.Len(t, resp.ToolCalls, 1)
	assert.Equal(t, "toolu_1", resp.ToolCalls[0].ID)
	assert.Equal(t, "get_price", resp.ToolCalls[0].Function.Name)
	assert.JSONEq(t, `{"symbol":"BTCUSDT"}`, resp.ToolCalls[0].Function.Arguments)
	assert.True(t, resp.StreamTerminal)

	var toolEvents []mcp.StreamEvent
	for _, event := range events {
		if event.Type == mcp.StreamToolCallDelta {
			toolEvents = append(toolEvents, event)
		}
	}
	require.Len(t, toolEvents, 2)
	assert.Equal(t, "toolu_1", toolEvents[0].CallID)
	assert.Equal(t, "get_price", toolEvents[0].Name)
	assert.Equal(t, `{"sym`, toolEvents[0].Arguments)
	assert.Equal(t, `bol":"BTCUSDT"}`, toolEvents[1].Arguments)
}

// A stream that stops before message_stop leaves complete-looking arguments
// uncommitted.
func TestClaudeStreamWithoutMessageStopIsNotTerminal(t *testing.T) {
	body := anthropicEvent("message_start", map[string]any{"type": "message_start", "message": map[string]any{
		"id": "msg_3", "type": "message", "role": "assistant", "content": []any{},
		"usage": map[string]int{"input_tokens": 5, "output_tokens": 0},
	}}) +
		anthropicEvent("content_block_start", map[string]any{"type": "content_block_start", "index": 0,
			"content_block": map[string]any{"type": "tool_use", "id": "toolu_1", "name": "get_price", "input": map[string]any{}}}) +
		anthropicEvent("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": `{"symbol":"BTCUSDT"}`}}) +
		anthropicEvent("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
	client := claudeStreamClient(t, body)

	resp, err := client.CallWithRequestStreamEvents(context.Background(), &mcp.Request{
		Model: "claude-test", Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}, nil, nil)
	require.NoError(t, err)

	require.Len(t, resp.ToolCalls, 1)
	assert.False(t, resp.StreamTerminal, "no message_stop means the stream is not terminal")
}
