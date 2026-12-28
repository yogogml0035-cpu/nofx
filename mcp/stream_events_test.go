package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sseServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func chatClient(t *testing.T, srv *httptest.Server) *Client {
	t.Helper()
	t.Setenv("AI_MAX_TOKENS", "")
	return NewClient(
		WithProvider(ProviderOpenAI),
		WithModel("gpt-test"),
		WithAPIKey("test-key"),
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithLogger(NewNoopLogger()),
		WithMaxRetries(1),
		WithAPIProtocol(APIProtocolOpenAIChatCompletions),
	).(*Client)
}

func textDeltas(events []StreamEvent) []string {
	var out []string
	for _, event := range events {
		if event.Type == StreamTextDelta {
			out = append(out, event.Text)
		}
	}
	return out
}

// The raw observer must receive the wire deltas, not the cumulative callback
// values: the cumulative contract stays byte-identical for existing callers.
func TestChatCompletionsStreamEventsAreRawDeltas(t *testing.T) {
	srv := sseServer(t,
		`data: {"choices":[{"index":0,"delta":{"content":"0."}}]}`+"\n\n"+
			`data: {"choices":[{"index":0,"delta":{"content":"0"}}]}`+"\n\n"+
			`data: {"choices":[{"index":0,"delta":{"content":"5"}}]}`+"\n\n"+
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`+"\n\n"+
			"data: [DONE]\n\n")
	client := chatClient(t, srv)

	var chunks []string
	var events []StreamEvent
	resp, err := client.CallWithRequestStreamEvents(context.Background(), &Request{
		Model: "gpt-test", Messages: []Message{NewUserMessage("hi")},
	}, func(accumulated string) {
		chunks = append(chunks, accumulated)
	}, func(event StreamEvent) {
		events = append(events, event)
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"0.", "0.0", "0.05"}, chunks, "the cumulative callback must stay byte-identical")
	assert.Equal(t, []string{"0.", "0", "5"}, textDeltas(events), "the observer must see raw deltas")
	assert.Equal(t, "0.05", resp.Content)
	assert.True(t, resp.StreamTerminal, "[DONE] and finish_reason are protocol terminals")
	assert.Equal(t, "stop", resp.FinishReason)
	require.NotNil(t, resp.Usage)
	assert.Equal(t, 7, resp.Usage.TotalTokens)
}

// Interleaved multi-tool argument fragments must assemble by call identity and
// reach the observer as raw fragments, including the ones the cumulative
// callback never sees.
func TestChatCompletionsStreamEventsAssembleInterleavedToolFragments(t *testing.T) {
	srv := sseServer(t,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"get_price","arguments":"{\"sym"}}]}}]}`+"\n\n"+
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"get_balance","arguments":"{\"curr"}}]}}]}`+"\n\n"+
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"bol\":\"BTCUSDT\"}"}}]}}]}`+"\n\n"+
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"ency\":\"USDT\"}"}}]}}]}`+"\n\n"+
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n"+
			"data: [DONE]\n\n")
	client := chatClient(t, srv)

	var events []StreamEvent
	resp, err := client.CallWithRequestStreamEvents(context.Background(), &Request{
		Model: "gpt-test", Messages: []Message{NewUserMessage("hi")},
	}, nil, func(event StreamEvent) {
		events = append(events, event)
	})
	require.NoError(t, err)

	require.Len(t, resp.ToolCalls, 2)
	assert.Equal(t, "call_a", resp.ToolCalls[0].ID)
	assert.Equal(t, "get_price", resp.ToolCalls[0].Function.Name)
	assert.JSONEq(t, `{"symbol":"BTCUSDT"}`, resp.ToolCalls[0].Function.Arguments)
	assert.Equal(t, "call_b", resp.ToolCalls[1].ID)
	assert.Equal(t, "get_balance", resp.ToolCalls[1].Function.Name)
	assert.JSONEq(t, `{"currency":"USDT"}`, resp.ToolCalls[1].Function.Arguments)
	assert.True(t, resp.StreamTerminal)

	var toolEvents []StreamEvent
	for _, event := range events {
		if event.Type == StreamToolCallDelta {
			toolEvents = append(toolEvents, event)
		}
	}
	require.Len(t, toolEvents, 4, "every argument fragment is one raw event")
	assert.Equal(t, "call_a", toolEvents[0].CallID)
	assert.Equal(t, "get_price", toolEvents[0].Name)
	assert.Equal(t, `{"sym`, toolEvents[0].Arguments)
	assert.Equal(t, "call_b", toolEvents[1].CallID)
	assert.Equal(t, `{"curr`, toolEvents[1].Arguments)
	assert.Equal(t, "call_a", toolEvents[2].CallID)
	assert.Equal(t, `bol":"BTCUSDT"}`, toolEvents[2].Arguments)
	assert.Equal(t, "call_b", toolEvents[3].CallID)
	assert.Equal(t, `ency":"USDT"}`, toolEvents[3].Arguments)
}

func TestChatCompletionsToolFragmentsNeverReachTheCumulativeCallback(t *testing.T) {
	srv := sseServer(t,
		`data: {"choices":[{"index":0,"delta":{"content":"Hello"}}]}`+"\n\n"+
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"get_price","arguments":"{\"sym"}}]}}]}`+"\n\n"+
			`data: {"choices":[{"index":0,"delta":{"content":" world"}}]}`+"\n\n"+
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n"+
			"data: [DONE]\n\n")
	client := chatClient(t, srv)

	var chunks []string
	resp, err := client.CallWithRequestStreamEvents(context.Background(), &Request{
		Model: "gpt-test", Messages: []Message{NewUserMessage("hi")},
	}, func(accumulated string) {
		chunks = append(chunks, accumulated)
	}, nil)
	require.NoError(t, err)

	assert.Equal(t, []string{"Hello", "Hello world"}, chunks, "tool fragments must not enter the cumulative callback")
	assert.Equal(t, "Hello world", resp.Content)
}

// Complete arguments without a protocol terminal must stay uncommitted: the
// response is returned so the caller can see the truncation, but no caller may
// treat the calls as executable.
func TestChatCompletionsStreamWithoutTerminalIsNotTerminal(t *testing.T) {
	srv := sseServer(t,
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"get_price","arguments":"{\"symbol\":\"BTCUSDT\"}"}}]}}]}`+"\n\n")
	client := chatClient(t, srv)

	resp, err := client.CallWithRequestStreamEvents(context.Background(), &Request{
		Model: "gpt-test", Messages: []Message{NewUserMessage("hi")},
	}, nil, nil)
	require.NoError(t, err)

	require.Len(t, resp.ToolCalls, 1)
	assert.JSONEq(t, `{"symbol":"BTCUSDT"}`, resp.ToolCalls[0].Function.Arguments)
	assert.False(t, resp.StreamTerminal, "no finish_reason and no [DONE] means the stream is not terminal")
}

func TestResponsesStreamEventsAreRawDeltas(t *testing.T) {
	completed, err := json.Marshal(map[string]any{
		"id": "resp_stream", "status": "completed",
		"output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{
			map[string]any{"type": "output_text", "text": "Hello world"},
		}}},
		"usage": map[string]any{"input_tokens": 7, "output_tokens": 3, "total_tokens": 10},
	})
	require.NoError(t, err)
	srv := sseServer(t,
		responsesSSEEvent(t, map[string]any{"type": "response.output_text.delta", "item_id": "msg_1", "delta": "Hello"})+
			responsesSSEEvent(t, map[string]any{"type": "response.output_text.delta", "item_id": "msg_1", "delta": " world"})+
			responsesSSEEvent(t, map[string]any{"type": "response.function_call_arguments.delta", "item_id": "fc_1", "delta": `{"sym`})+
			responsesSSEEvent(t, map[string]any{"type": "response.function_call_arguments.delta", "item_id": "fc_1", "delta": `bol":"BTCUSDT"}`})+
			responsesSSEEvent(t, map[string]any{"type": "response.output_item.done", "item": map[string]any{
				"id": "fc_1", "type": "function_call", "call_id": "call_1", "name": "get_price", "arguments": `{"symbol":"BTCUSDT"}`,
			}})+
			"data: {\"type\":\"response.completed\",\"response\":"+string(completed)+"}\n\n")
	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))

	var chunks []string
	var events []StreamEvent
	resp, err := client.CallWithRequestStreamEvents(context.Background(), &Request{
		Model: "gpt-test", Messages: []Message{NewUserMessage("hi")},
	}, func(accumulated string) {
		chunks = append(chunks, accumulated)
	}, func(event StreamEvent) {
		events = append(events, event)
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"Hello", "Hello world"}, chunks)
	assert.Equal(t, []string{"Hello", " world"}, textDeltas(events))
	assert.True(t, resp.StreamTerminal)
	require.Len(t, resp.ToolCalls, 1)
	assert.Equal(t, "call_1", resp.ToolCalls[0].ID)
	assert.Equal(t, "resp_stream", resp.RequestID)
	require.NotNil(t, resp.Usage)
	assert.Equal(t, 10, resp.Usage.TotalTokens)
}

func TestResponsesStreamWithoutCompletedIsNotTerminal(t *testing.T) {
	srv := sseServer(t,
		responsesSSEEvent(t, map[string]any{"type": "response.output_text.delta", "item_id": "msg_1", "delta": "partial"})+
			responsesSSEEvent(t, map[string]any{"type": "response.function_call_arguments.delta", "item_id": "fc_1", "delta": `{"symbol":"BTCUSDT"}`})+
			responsesSSEEvent(t, map[string]any{"type": "response.output_item.done", "item": map[string]any{
				"id": "fc_1", "type": "function_call", "call_id": "call_1", "name": "get_price", "arguments": `{"symbol":"BTCUSDT"}`,
			}}))
	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))

	resp, err := client.CallWithRequestStreamEvents(context.Background(), &Request{
		Model: "gpt-test", Messages: []Message{NewUserMessage("hi")},
	}, nil, nil)
	require.NoError(t, err)

	assert.Equal(t, "partial", resp.Content)
	require.Len(t, resp.ToolCalls, 1)
	assert.False(t, resp.StreamTerminal, "no response.completed means the stream is not terminal")
}

func TestResponsesStreamMaxOutputTokensIsATruncatedTerminal(t *testing.T) {
	srv := sseServer(t,
		responsesSSEEvent(t, map[string]any{"type": "response.output_text.delta", "item_id": "msg_1", "delta": "partial"})+
			responsesSSEEvent(t, map[string]any{"type": "response.incomplete", "response": map[string]any{
				"id": "resp_cut", "status": "incomplete",
				"incomplete_details": map[string]any{"reason": "max_output_tokens"},
				"usage":              map[string]any{"input_tokens": 2, "output_tokens": 3, "total_tokens": 5},
			}}))
	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))

	resp, err := client.CallWithRequestStreamEvents(context.Background(), &Request{
		Model: "gpt-test", Messages: []Message{NewUserMessage("hi")},
	}, nil, nil)
	require.NoError(t, err)

	assert.Equal(t, "partial", resp.Content)
	assert.Equal(t, "max_output_tokens", resp.FinishReason)
	assert.True(t, resp.StreamTerminal)
	require.NotNil(t, resp.Usage)
	assert.Equal(t, 5, resp.Usage.TotalTokens)
}

func TestResponsesCompletedWithMaxOutputTokensIsTruncated(t *testing.T) {
	srv := sseServer(t,
		responsesSSEEvent(t, map[string]any{"type": "response.output_text.delta", "item_id": "msg_1", "delta": "partial"})+
			responsesSSEEvent(t, map[string]any{"type": "response.completed", "response": map[string]any{
				"id":                 "resp_cut",
				"status":             "incomplete",
				"incomplete_details": map[string]any{"reason": "max_output_tokens"},
				"usage":              map[string]any{"input_tokens": 2, "output_tokens": 3, "total_tokens": 5},
			}}))
	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))

	resp, err := client.CallWithRequestStreamEvents(context.Background(), &Request{
		Model: "gpt-test", Messages: []Message{NewUserMessage("hi")},
	}, nil, nil)
	require.NoError(t, err)

	assert.Equal(t, "partial", resp.Content)
	assert.Equal(t, "max_output_tokens", resp.FinishReason)
	assert.True(t, resp.StreamTerminal)
	require.NotNil(t, resp.Usage)
	assert.Equal(t, 5, resp.Usage.TotalTokens)
}

func TestResponsesCompletedWithAnotherIncompleteReasonIsAnError(t *testing.T) {
	srv := sseServer(t,
		responsesSSEEvent(t, map[string]any{"type": "response.output_text.delta", "item_id": "msg_1", "delta": "partial"})+
			responsesSSEEvent(t, map[string]any{"type": "response.completed", "response": map[string]any{
				"id":                 "resp_filtered",
				"status":             "incomplete",
				"incomplete_details": map[string]any{"reason": "content_filter"},
				"usage":              map[string]any{"input_tokens": 2, "output_tokens": 3, "total_tokens": 5},
			}}))
	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))

	resp, err := client.CallWithRequestStreamEvents(context.Background(), &Request{
		Model: "gpt-test", Messages: []Message{NewUserMessage("hi")},
	}, nil, nil)
	require.Error(t, err, "a content filter is not a successful terminal")
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "content_filter")
}

// A finish_reason other than a finished reply or the output-budget cut is
// not a terminal the caller may record: a content filter is not a reply, as
// a non-truncation incomplete status is not one for the Responses API.
func TestChatCompletionsStreamRejectsANonReplyFinishReason(t *testing.T) {
	for _, finish := range []string{"content_filter", "something_new"} {
		t.Run(finish, func(t *testing.T) {
			srv := sseServer(t,
				`data: {"choices":[{"index":0,"delta":{"content":"partial"}}]}`+"\n\n"+
					`data: {"choices":[{"index":0,"delta":{},"finish_reason":"`+finish+`"}]}`+"\n\n"+
					"data: [DONE]\n\n")
			client := chatClient(t, srv)

			resp, err := client.CallWithRequestStreamEvents(context.Background(), &Request{
				Model: "gpt-test", Messages: []Message{NewUserMessage("hi")},
			}, nil, nil)
			require.Error(t, err, "a %s stop is not a successful terminal", finish)
			assert.Nil(t, resp)
			assert.Contains(t, err.Error(), finish)
		})
	}
}

// The output-budget cut stays a recorded truncation with its reason.
func TestChatCompletionsStreamKeepsALengthCutAsATruncation(t *testing.T) {
	srv := sseServer(t,
		`data: {"choices":[{"index":0,"delta":{"content":"partial"}}]}`+"\n\n"+
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`+"\n\n"+
			"data: [DONE]\n\n")
	client := chatClient(t, srv)

	resp, err := client.CallWithRequestStreamEvents(context.Background(), &Request{
		Model: "gpt-test", Messages: []Message{NewUserMessage("hi")},
	}, nil, nil)
	require.NoError(t, err)

	assert.Equal(t, "partial", resp.Content)
	assert.Equal(t, "length", resp.FinishReason)
	assert.True(t, resp.StreamTerminal)
	require.NotNil(t, resp.Usage)
	assert.Equal(t, 5, resp.Usage.TotalTokens)
}
