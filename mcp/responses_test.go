package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newResponsesTestClient(t *testing.T, baseURL string, opts ...ClientOption) *Client {
	t.Helper()
	t.Setenv("AI_MAX_TOKENS", "")
	all := append([]ClientOption{
		WithProvider(ProviderOpenAI),
		WithModel("gpt-test"),
		WithAPIKey("test-key"),
		WithBaseURL(baseURL),
		WithLogger(NewNoopLogger()),
		WithMaxRetries(1),
		WithRetryWaitBase(time.Millisecond),
		WithAPIProtocol(APIProtocolOpenAIResponses),
	}, opts...)
	return NewClient(all...).(*Client)
}

// responsesTextBody builds a minimal completed Responses envelope with one
// assistant message, the shape the wire tests use as a canned success.
func responsesTextBody(text, id string) string {
	raw, err := json.Marshal(map[string]any{
		"id":     id,
		"status": "completed",
		"output": []any{map[string]any{
			"type": "message",
			"role": "assistant",
			"content": []any{map[string]any{
				"type": "output_text",
				"text": text,
			}},
		}},
	})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestResponsesCallWithMessagesSendsStatelessWire(t *testing.T) {
	var gotPath atomic.Value
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath.Store(r.URL.Path)
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &gotBody))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, responsesTextBody("hello from responses", "resp_1"))
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
	got, err := client.CallWithMessages("system prompt", "user prompt")
	require.NoError(t, err)
	assert.Equal(t, "hello from responses", got)

	assert.Equal(t, "/v1/responses", gotPath.Load())
	assert.Equal(t, false, gotBody["store"])
	assert.Equal(t, "system prompt", gotBody["instructions"])
	input, ok := gotBody["input"].([]any)
	require.True(t, ok, "input must be an array: %#v", gotBody["input"])
	require.Len(t, input, 1)
	assert.Equal(t, map[string]any{
		"role": "user",
		"content": []any{map[string]any{
			"type": "input_text",
			"text": "user prompt",
		}},
	}, input[0])
	assert.Equal(t, float64(8000), gotBody["max_output_tokens"])
	assert.NotContains(t, gotBody, "messages")
	assert.NotContains(t, gotBody, "temperature")
}

func TestResponsesCallWithRequestMergesInstructionsAndPassesReasoning(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &gotBody))
		_, _ = io.WriteString(w, responsesTextBody("ok", "resp_2"))
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1",
		WithHTTPClient(srv.Client()),
		WithReasoningEffort(ReasoningEffortMax),
	)
	maxTokens := 1234
	_, err := client.CallWithRequest(&Request{
		Model:     "gpt-test",
		MaxTokens: &maxTokens,
		Messages: []Message{
			NewSystemMessage("first system"),
			NewSystemMessage("second system"),
			NewUserMessage("hello"),
		},
	})
	require.NoError(t, err)

	assert.Equal(t, "first system\n\nsecond system", gotBody["instructions"])
	assert.Equal(t, map[string]any{"effort": "max"}, gotBody["reasoning"])
	assert.Equal(t, float64(1234), gotBody["max_output_tokens"])
	assert.Equal(t, false, gotBody["store"])
	assert.NotContains(t, gotBody, "messages")
	assert.NotContains(t, gotBody, "reasoning_effort")
}

func TestResponsesFailsClosedWithoutAProtocol(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, responsesTextBody("should not be reached", "resp_x"))
	}))
	defer srv.Close()

	cases := []struct {
		name     string
		protocol APIProtocol
		want     string
	}{
		{"empty protocol", "", "api_protocol is empty"},
		{"unknown protocol", "openai_legacy", "unknown api_protocol"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls.Store(0)
			client := newResponsesTestClient(t, srv.URL+"/v1",
				WithHTTPClient(srv.Client()),
				WithAPIProtocol(tc.protocol),
			)
			_, err := client.CallWithMessages("system", "user")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Zero(t, calls.Load(), "no request may be sent without a declared protocol")
		})
	}
}

func TestResponsesCallWithRequestFullMapsToolsAndText(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &gotBody))
		w.Header().Set("x-request-id", "hdr_req")
		_, _ = io.WriteString(w, `{"id":"resp_tools","status":"completed","output":[
			{"type":"function_call","call_id":"call_1","name":"get_price","arguments":"{\"symbol\":\"BTCUSDT\"}"},
			{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}
		],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15,
			"input_tokens_details":{"cached_tokens":3},
			"output_tokens_details":{"reasoning_tokens":4}}}`)
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
	resp, err := client.CallWithRequestFull(&Request{
		Model:    "gpt-test",
		Messages: []Message{NewUserMessage("check")},
		Tools: []Tool{{
			Type: "function",
			Function: FunctionDef{
				Name:        "get_price",
				Description: "Get price",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol": map[string]any{"type": "string"},
					},
				},
			},
		}},
		ToolChoice: "auto",
	})
	require.NoError(t, err)
	assert.Equal(t, "done", resp.Content)
	require.Len(t, resp.ToolCalls, 1)
	assert.Equal(t, "call_1", resp.ToolCalls[0].ID)
	assert.Equal(t, "get_price", resp.ToolCalls[0].Function.Name)
	assert.JSONEq(t, `{"symbol":"BTCUSDT"}`, resp.ToolCalls[0].Function.Arguments)
	assert.Equal(t, "completed", resp.FinishReason)

	require.NotNil(t, resp.Usage)
	assert.True(t, resp.Usage.Present)
	assert.Equal(t, 10, resp.Usage.PromptTokens)
	assert.Equal(t, 5, resp.Usage.CompletionTokens)
	assert.Equal(t, 15, resp.Usage.TotalTokens)
	assert.Equal(t, 4, resp.Usage.ReasoningTokens)
	assert.Equal(t, 3, resp.Usage.CachedTokens)

	tools, ok := gotBody["tools"].([]any)
	require.True(t, ok, "tools must be an array: %#v", gotBody["tools"])
	require.Len(t, tools, 1)
	flat, ok := tools[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "function", flat["type"])
	assert.Equal(t, "get_price", flat["name"])
	assert.Equal(t, "Get price", flat["description"])
	assert.Equal(t, map[string]any{
		"type": "object",
		"properties": map[string]any{
			"symbol": map[string]any{"type": "string"},
		},
	}, flat["parameters"])
	assert.NotContains(t, flat, "function", "tools must be flattened, not nested")
	assert.Equal(t, "auto", gotBody["tool_choice"])
}

func TestResponsesMultiTurnToolConversationKeepsCallPairing(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &gotBody))
		_, _ = io.WriteString(w, responsesTextBody("final answer", "resp_turn"))
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
	_, err := client.CallWithRequest(&Request{
		Model: "gpt-test",
		Messages: []Message{
			NewSystemMessage("sys"),
			NewUserMessage("question"),
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID:       "call_9",
				Type:     "function",
				Function: ToolCallFunction{Name: "lookup", Arguments: `{"k":"v"}`},
			}}},
			{Role: "tool", ToolCallID: "call_9", Content: `{"result":42}`},
		},
	})
	require.NoError(t, err)

	assert.Equal(t, "sys", gotBody["instructions"])
	input, ok := gotBody["input"].([]any)
	require.True(t, ok, "input must be an array: %#v", gotBody["input"])
	require.Len(t, input, 3)
	assert.Equal(t, map[string]any{
		"role": "user",
		"content": []any{map[string]any{
			"type": "input_text",
			"text": "question",
		}},
	}, input[0])
	assert.Equal(t, map[string]any{
		"type":      "function_call",
		"call_id":   "call_9",
		"name":      "lookup",
		"arguments": `{"k":"v"}`,
	}, input[1])
	assert.Equal(t, map[string]any{
		"type":    "function_call_output",
		"call_id": "call_9",
		"output":  `{"result":42}`,
	}, input[2])
}

func TestResponsesBlankUpstreamArgumentsBecomeEmptyObject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"id":"resp_blank","status":"completed","output":[
			{"type":"function_call","call_id":"call_blank","name":"get_time","arguments":""}
		]}`)
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
	resp, err := client.CallWithRequestFull(&Request{
		Model:    "gpt-test",
		Messages: []Message{NewUserMessage("what time is it")},
	})
	require.NoError(t, err)
	require.Len(t, resp.ToolCalls, 1)
	assert.Equal(t, "call_blank", resp.ToolCalls[0].ID)
	assert.Equal(t, "{}", resp.ToolCalls[0].Function.Arguments)
}

func TestResponsesBlankStoredArgumentsReachTheWireAsEmptyObject(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &gotBody))
		_, _ = io.WriteString(w, responsesTextBody("final answer", "resp_blank_in"))
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
	_, err := client.CallWithRequest(&Request{
		Model: "gpt-test",
		Messages: []Message{
			NewUserMessage("what time is it"),
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID:       "call_blank",
				Type:     "function",
				Function: ToolCallFunction{Name: "get_time", Arguments: ""},
			}}},
			{Role: "tool", ToolCallID: "call_blank", Content: `{"time":"12:00"}`},
		},
	})
	require.NoError(t, err)

	input, ok := gotBody["input"].([]any)
	require.True(t, ok, "input must be an array: %#v", gotBody["input"])
	require.Len(t, input, 3)
	assert.Equal(t, map[string]any{
		"type":      "function_call",
		"call_id":   "call_blank",
		"name":      "get_time",
		"arguments": "{}",
	}, input[1])
}

func TestResponsesToolChoiceStringsPassThrough(t *testing.T) {
	for _, choice := range []string{"auto", "none", "required"} {
		t.Run(choice, func(t *testing.T) {
			var gotChoice any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				raw, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.NoError(t, json.Unmarshal(raw, &body))
				gotChoice = body["tool_choice"]
				_, _ = io.WriteString(w, responsesTextBody("ok", "resp_choice"))
			}))
			defer srv.Close()

			client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
			_, err := client.CallWithRequest(&Request{
				Model:      "gpt-test",
				Messages:   []Message{NewUserMessage("hi")},
				Tools:      []Tool{{Type: "function", Function: FunctionDef{Name: "f"}}},
				ToolChoice: choice,
			})
			require.NoError(t, err)
			assert.Equal(t, choice, gotChoice)
		})
	}
}

func TestResponsesRejectsBrokenToolConversationsBeforeTheWire(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, responsesTextBody("should not be reached", "resp_bad"))
	}))
	defer srv.Close()

	cases := []struct {
		name string
		req  *Request
		want string
	}{
		{
			name: "orphan function_call_output",
			req:  &Request{Messages: []Message{{Role: "tool", ToolCallID: "call_missing", Content: "x"}}},
			want: "no matching function_call",
		},
		{
			name: "tool result without call_id",
			req:  &Request{Messages: []Message{{Role: "tool", Content: "x"}}},
			want: "missing call_id",
		},
		{
			name: "invalid arguments json",
			req: &Request{Messages: []Message{{Role: "assistant", ToolCalls: []ToolCall{{
				ID:       "c1",
				Type:     "function",
				Function: ToolCallFunction{Name: "f", Arguments: "{oops"},
			}}}}},
			want: "not valid JSON",
		},
		{
			name: "function-specific tool_choice object",
			req: &Request{
				Messages:   []Message{NewUserMessage("hi")},
				Tools:      []Tool{{Type: "function", Function: FunctionDef{Name: "f"}}},
				ToolChoice: `{"type":"function","name":"f"}`,
			},
			want: "unsupported tool_choice",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls.Store(0)
			client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
			_, err := client.CallWithRequestFull(tc.req)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Zero(t, calls.Load(), "an invalid conversation must not reach the wire")
		})
	}
}

func TestResponsesBudgetTruncationIsDiagnosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"id":"resp_trunc","status":"incomplete",
			"incomplete_details":{"reason":"max_output_tokens"},
			"output":[],
			"usage":{"input_tokens":100,"output_tokens":2000,"total_tokens":2100,
				"output_tokens_details":{"reasoning_tokens":2000}}}`)
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
	_, err := client.CallWithRequestFull(&Request{
		Model:    "gpt-test",
		Messages: []Message{NewUserMessage("think hard")},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "truncated before any content")
	assert.NotContains(t, err.Error(), "AI returned empty content")
	assert.Contains(t, err.Error(), "max_output_tokens")
}

func TestValidateLLMResponseAcceptsMaxOutputTokensTruncation(t *testing.T) {
	err := ValidateLLMResponse(&LLMResponse{FinishReason: "max_output_tokens"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "truncated before any content")
	assert.NotContains(t, err.Error(), "AI returned empty content")

	// A reply that still carries text or tool calls stays usable even when the
	// upstream stopped at the output budget.
	assert.NoError(t, ValidateLLMResponse(&LLMResponse{
		Content:      "partial answer",
		FinishReason: "max_output_tokens",
	}))
	assert.NoError(t, ValidateLLMResponse(&LLMResponse{
		ToolCalls:    []ToolCall{{ID: "c1", Type: "function", Function: ToolCallFunction{Name: "f", Arguments: "{}"}}},
		FinishReason: "max_output_tokens",
	}))
}

func TestResponsesOtherIncompleteAndFailedBodiesAreExplicit(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		want   string
		forbid string
	}{
		{
			name: "incomplete for another reason",
			body: `{"id":"r1","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[]}`,
			want: "content_filter",
		},
		{
			name:   "failed status",
			body:   `{"id":"r2","status":"failed","error":{"code":"server_error","message":"upstream exploded"},"output":[]}`,
			want:   "MODEL_REQUEST_REJECTED",
			forbid: "upstream exploded",
		},
		{
			name:   "top-level error object",
			body:   `{"error":{"type":"invalid_request_error","code":"unsupported_effort","message":"max is not supported"}}`,
			want:   "MODEL_REQUEST_REJECTED",
			forbid: "max is not supported",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
			_, err := client.CallWithRequestFull(&Request{
				Model:    "gpt-test",
				Messages: []Message{NewUserMessage("hi")},
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			if tc.forbid != "" {
				assert.NotContains(t, err.Error(), tc.forbid)
			}
			assert.NotContains(t, err.Error(), "AI returned empty content")
		})
	}
}

func TestResponsesRequestIDFallsBackToTheResponseHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-request-id", "hdr_req_42")
		_, _ = io.WriteString(w, `{"status":"completed","output":[{"type":"message","role":"assistant",
			"content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
	resp, err := client.CallWithRequestFull(&Request{
		Model:    "gpt-test",
		Messages: []Message{NewUserMessage("hi")},
	})
	require.NoError(t, err)
	assert.Equal(t, "hdr_req_42", resp.RequestID)
}

func responsesSSEEvent(t *testing.T, payload any) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	return "data: " + string(raw) + "\n\n"
}

func TestResponsesStreamParsesDeltasAndLargeCompletedEvent(t *testing.T) {
	completed := map[string]any{
		"id":     "resp_stream",
		"status": "completed",
		"output": []any{
			map[string]any{"type": "message", "role": "assistant", "content": []any{
				map[string]any{"type": "output_text", "text": "Hello world"},
			}},
			map[string]any{"type": "function_call", "call_id": "call_1", "name": "get_price", "arguments": `{"symbol":"BTCUSDT"}`},
		},
		"usage": map[string]any{
			"input_tokens": 7, "output_tokens": 3, "total_tokens": 10,
			"input_tokens_details":  map[string]any{"cached_tokens": 2},
			"output_tokens_details": map[string]any{"reasoning_tokens": 1},
		},
		"padding": strings.Repeat("x", 300*1024),
	}
	completedJSON, err := json.Marshal(completed)
	require.NoError(t, err)
	require.Greater(t, len(completedJSON), 256*1024, "the completed event must exceed the default 64KB scanner buffer")

	var sse strings.Builder
	sse.WriteString("event: response.output_text.delta\n")
	sse.WriteString(responsesSSEEvent(t, map[string]any{"type": "response.output_text.delta", "item_id": "msg_1", "delta": "Hello"}))
	sse.WriteString(responsesSSEEvent(t, map[string]any{"type": "response.output_text.delta", "item_id": "msg_1", "delta": " world"}))
	sse.WriteString(responsesSSEEvent(t, map[string]any{"type": "response.function_call_arguments.delta", "item_id": "fc_1", "delta": `{"sym`}))
	sse.WriteString(responsesSSEEvent(t, map[string]any{"type": "response.function_call_arguments.delta", "item_id": "fc_1", "delta": `bol":"BTCUSDT"}`}))
	sse.WriteString(responsesSSEEvent(t, map[string]any{"type": "response.function_call_arguments.done", "item_id": "fc_1", "arguments": `{"symbol":"BTCUSDT"}`}))
	sse.WriteString(responsesSSEEvent(t, map[string]any{
		"type": "response.output_item.done",
		"item": map[string]any{
			"id": "fc_1", "type": "function_call", "call_id": "call_1",
			"name": "get_price", "arguments": `{"symbol":"BTCUSDT"}`,
		},
	}))
	sse.WriteString("data: {\"type\":\"response.completed\",\"response\":" + string(completedJSON) + "}\n\n")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sse.String())
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
	var chunks []string
	resp, err := client.CallWithRequestStreamFull(context.Background(), &Request{
		Model:    "gpt-test",
		Messages: []Message{NewUserMessage("hi")},
	}, func(accumulated string) {
		chunks = append(chunks, accumulated)
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"Hello", "Hello world"}, chunks)
	assert.Equal(t, "Hello world", resp.Content)
	require.Len(t, resp.ToolCalls, 1)
	assert.Equal(t, "call_1", resp.ToolCalls[0].ID)
	assert.Equal(t, "get_price", resp.ToolCalls[0].Function.Name)
	assert.JSONEq(t, `{"symbol":"BTCUSDT"}`, resp.ToolCalls[0].Function.Arguments)
	assert.Equal(t, "resp_stream", resp.RequestID)
	assert.Equal(t, "completed", resp.FinishReason)
	require.NotNil(t, resp.Usage)
	assert.Equal(t, 7, resp.Usage.PromptTokens)
	assert.Equal(t, 3, resp.Usage.CompletionTokens)
	assert.Equal(t, 10, resp.Usage.TotalTokens)
	assert.Equal(t, 1, resp.Usage.ReasoningTokens)
	assert.Equal(t, 2, resp.Usage.CachedTokens)

	recorded := client.LastResponse()
	require.NotNil(t, recorded, "CallWithRequestStreamFull must record the response for usage persistence")
	assert.Equal(t, "resp_stream", recorded.RequestID)
}

func TestResponsesStreamRecoversTextAndToolsFromCompletedWithoutDeltas(t *testing.T) {
	completed := map[string]any{
		"id":     "resp_recover",
		"status": "completed",
		"output": []any{
			map[string]any{"type": "message", "role": "assistant", "content": []any{
				map[string]any{"type": "output_text", "text": "recovered text"},
			}},
			map[string]any{"type": "function_call", "call_id": "call_r", "name": "lookup", "arguments": `{"k":"v"}`},
		},
		"usage": map[string]any{"input_tokens": 4, "output_tokens": 2, "total_tokens": 6},
	}
	completedJSON, err := json.Marshal(completed)
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":"+string(completedJSON)+"}\n\n")
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
	chunkCalls := 0
	resp, err := client.CallWithRequestStreamFull(context.Background(), &Request{
		Model:    "gpt-test",
		Messages: []Message{NewUserMessage("hi")},
	}, func(string) {
		chunkCalls++
	})
	require.NoError(t, err)
	assert.Zero(t, chunkCalls, "no delta event was sent, so no incremental callback is expected")
	assert.Equal(t, "recovered text", resp.Content)
	require.Len(t, resp.ToolCalls, 1)
	assert.Equal(t, "call_r", resp.ToolCalls[0].ID)
	assert.Equal(t, "lookup", resp.ToolCalls[0].Function.Name)
	assert.Equal(t, "resp_recover", resp.RequestID)
}

func TestResponsesStreamBlankItemArgumentsBecomeEmptyObject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w,
			`data: {"type":"response.output_item.done","item":{"type":"function_call","id":"fc_blank","call_id":"call_blank","name":"ping","arguments":""}}`+"\n\n"+
				`data: {"type":"response.completed","response":{"id":"resp_blank","status":"completed","output":[]}}`+"\n\n")
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
	resp, err := client.CallWithRequestStreamFull(context.Background(), &Request{
		Model:    "gpt-test",
		Messages: []Message{NewUserMessage("hi")},
	}, func(string) {})
	require.NoError(t, err)
	require.Len(t, resp.ToolCalls, 1)
	assert.Equal(t, "{}", resp.ToolCalls[0].Function.Arguments,
		"a blank streamed function_call must reach the executor as an empty JSON object")
}

func TestResponsesStreamFailureEventsAreExplicit(t *testing.T) {
	cases := []struct {
		name   string
		sse    string
		want   string
		forbid string
	}{
		{
			name:   "response.failed",
			sse:    "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"upstream exploded\"}}}\n\n",
			want:   "MODEL_REQUEST_REJECTED",
			forbid: "upstream exploded",
		},
		{
			name: "response.incomplete",
			sse:  "data: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"content_filter\"}}}\n\n",
			want: "content_filter",
		},
		{
			name:   "error event",
			sse:    "data: {\"type\":\"error\",\"code\":\"rate_limit_exceeded\",\"message\":\"slow down\"}\n\n",
			want:   "MODEL_RATE_LIMITED",
			forbid: "slow down",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.sse)
			}))
			defer srv.Close()

			client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
			_, err := client.CallWithRequestStreamFull(context.Background(), &Request{
				Model:    "gpt-test",
				Messages: []Message{NewUserMessage("hi")},
			}, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			if tc.forbid != "" {
				assert.NotContains(t, err.Error(), tc.forbid)
			}
		})
	}
}

func TestResponsesStreamRequestIDFallsBackToHeader(t *testing.T) {
	completed := map[string]any{
		"status": "completed",
		"output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{
			map[string]any{"type": "output_text", "text": "ok"},
		}}},
	}
	completedJSON, err := json.Marshal(completed)
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("x-request-id", "stream_hdr_7")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":"+string(completedJSON)+"}\n\n")
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
	resp, err := client.CallWithRequestStreamFull(context.Background(), &Request{
		Model:    "gpt-test",
		Messages: []Message{NewUserMessage("hi")},
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "stream_hdr_7", resp.RequestID)
}

func TestChatCompletionsStreamStillAccumulatesDeltas(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w,
			"data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\n"+
				"data: {\"choices\":[{\"delta\":{\"content\":\" there\"}}]}\n\n"+
				"data: [DONE]\n\n")
	}))
	defer srv.Close()

	client := NewClient(
		WithProvider(ProviderDeepSeek),
		WithModel("deepseek-chat"),
		WithAPIKey("test-key"),
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithLogger(NewNoopLogger()),
		WithAPIProtocol(APIProtocolOpenAIChatCompletions),
	).(*Client)
	var chunks []string
	got, err := client.CallWithRequestStream(&Request{
		Model:    "deepseek-chat",
		Messages: []Message{NewUserMessage("hi")},
	}, func(accumulated string) {
		chunks = append(chunks, accumulated)
	})
	require.NoError(t, err)
	assert.Equal(t, "Hi there", got)
	assert.Equal(t, []string{"Hi", "Hi there"}, chunks)
	assert.Nil(t, client.LastResponse(), "the plain stream must keep its current semantics and not record a response")
}
