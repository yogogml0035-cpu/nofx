package harness

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

type scriptedResponse struct {
	resp   *mcp.LLMResponse
	events []mcp.StreamEvent
}

// scriptedCaller is a controllable model caller. It always implements the
// event-stream surface; a caller without it exercises the non-streaming path.
type scriptedCaller struct {
	mu        sync.Mutex
	responses []scriptedResponse
	err       error
	calls     int
	// onCall runs inside the model call, before the response returns, so a
	// test can cancel the task or move the clock while the step is in flight.
	onCall func()
}

func (c *scriptedCaller) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	c.mu.Lock()
	c.calls++
	if c.err != nil {
		c.mu.Unlock()
		return nil, c.err
	}
	next := scriptedResponse{resp: &mcp.LLMResponse{Content: "done", FinishReason: "stop"}}
	if len(c.responses) == 0 {
		c.mu.Unlock()
		return next.resp, nil
	}
	next = c.responses[0]
	c.responses = c.responses[1:]
	c.mu.Unlock()
	if c.onCall != nil {
		c.onCall()
	}
	return next.resp, nil
}

func (c *scriptedCaller) CallWithRequestStreamEvents(ctx context.Context, req *mcp.Request, onChunk func(string), onEvent mcp.StreamObserver) (*mcp.LLMResponse, error) {
	c.mu.Lock()
	c.calls++
	if c.err != nil {
		c.mu.Unlock()
		return nil, c.err
	}
	if len(c.responses) == 0 {
		c.mu.Unlock()
		return &mcp.LLMResponse{Content: "done", FinishReason: "stop"}, nil
	}
	next := c.responses[0]
	c.responses = c.responses[1:]
	c.mu.Unlock()
	if c.onCall != nil {
		c.onCall()
	}

	accumulated := ""
	for _, event := range next.events {
		onEvent(event)
		if event.Type == mcp.StreamTextDelta {
			accumulated += event.Text
			if onChunk != nil {
				onChunk(accumulated)
			}
		}
	}
	return next.resp, nil
}

func (c *scriptedCaller) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func runService(t *testing.T, caller *scriptedCaller, backend *fakeBackend) (*Service, *Store) {
	t.Helper()
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	if backend != nil {
		svc.backend = backend
	}
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)
	return svc, st
}

func eventTypes(t *testing.T, st *Store) []string {
	t.Helper()
	events, err := st.PendingEvents(context.Background(), "task-1", 1, 0)
	require.NoError(t, err)
	var out []string
	for _, event := range events {
		out = append(out, event.Type)
	}
	return out
}

func eventPayloads(t *testing.T, st *Store, eventType string) []map[string]any {
	t.Helper()
	events, err := st.PendingEvents(context.Background(), "task-1", 1, 0)
	require.NoError(t, err)
	var out []map[string]any
	for _, event := range events {
		if event.Type != eventType {
			continue
		}
		var payload map[string]any
		require.NoError(t, json.Unmarshal(event.Payload, &payload))
		out = append(out, payload)
	}
	return out
}

func TestRunTaskStreamsTextAndCommitsCompleted(t *testing.T) {
	caller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{Content: "Hello world", FinishReason: "stop", StreamTerminal: true, RequestID: "req_1"},
		events: []mcp.StreamEvent{
			{Type: mcp.StreamTextDelta, Text: "Hello "},
			{Type: mcp.StreamTextDelta, Text: "world"},
		},
	}}}
	svc, st := runService(t, caller, nil)

	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskCompleted, task.TerminalState)
	assert.Equal(t, 1, caller.callCount())
	assert.Equal(t, []string{
		EventTaskAccepted, EventStepStarted, "delta", "delta", EventStepCompleted, EventTerminal,
	}, eventTypes(t, st))

	var text strings.Builder
	for _, payload := range eventPayloads(t, st, "delta") {
		text.WriteString(payload["text"].(string))
	}
	assert.Equal(t, "Hello world", text.String())
}

func TestRunTaskPublishesTheFinalResultWithoutStreamDeltas(t *testing.T) {
	// A Responses completed event can carry the whole answer with no text
	// delta; the final result must still reach the subscriber.
	caller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{Content: "recovered answer", FinishReason: "completed", StreamTerminal: true},
	}}}
	svc, st := runService(t, caller, nil)

	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	published := eventPayloads(t, st, "delta")
	require.Len(t, published, 1)
	assert.Equal(t, "recovered answer", published[0]["text"])
	assert.Contains(t, eventTypes(t, st), EventTerminal)
}

func TestRunTaskNonStreamingCallerShowsWaitingAndFinalResultOnly(t *testing.T) {
	// countingCaller has no event-stream surface, so the step is non-streaming:
	// exactly one paid call, no mid-stream deltas, one final result.
	caller := &countingCaller{resp: &mcp.LLMResponse{Content: "final answer", FinishReason: "stop"}}
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	require.NoError(t, svc.RunTask(ctx, "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	assert.Equal(t, 1, caller.calls, "no mid-way paid retry")
	assert.Equal(t, []string{"final answer"}, []string{eventPayloads(t, st, "delta")[0]["text"].(string)})
	assert.Equal(t, []string{
		EventTaskAccepted, EventStepStarted, EventStepCompleted, "delta", EventTerminal,
	}, eventTypes(t, st), "a non-streaming model shows waiting and the final result only")
	task, err := st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskCompleted, task.TerminalState)
}

func TestRunTaskRefusesToolsWithoutAProtocolTerminal(t *testing.T) {
	caller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{
			StreamTerminal: false,
			ToolCalls: []mcp.ToolCall{{
				ID: "call-1", Type: "function",
				Function: mcp.ToolCallFunction{Name: "get_positions", Arguments: `{"symbol":"BTCUSDT"}`},
			}},
		},
		events: []mcp.StreamEvent{{Type: mcp.StreamToolCallDelta, CallID: "call-1", Arguments: `{"symbol":"BTCUSDT"}`}},
	}}}
	backend := &fakeBackend{result: ToolResult{CallID: "call-1", OK: true, Payload: json.RawMessage(`{}`)}}
	svc, st := runService(t, caller, backend)

	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	assert.Zero(t, backend.grants, "complete arguments without a terminal execute zero tools")
	assert.NotContains(t, eventTypes(t, st), EventToolGranted)
	assert.NotContains(t, eventTypes(t, st), EventToolResult)
	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskInterrupted, task.TerminalState)
	terminals := eventPayloads(t, st, EventTerminal)
	require.Len(t, terminals, 1)
	assert.Equal(t, "stream_incomplete", terminals[0]["reason"])
}

func TestRunTaskRejectsMalformedToolArgumentsWithoutAGrant(t *testing.T) {
	caller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{
			StreamTerminal: true,
			ToolCalls: []mcp.ToolCall{{
				ID: "call-1", Type: "function",
				Function: mcp.ToolCallFunction{Name: "get_positions", Arguments: `{"symbol":`},
			}},
		},
	}}}
	backend := &fakeBackend{result: ToolResult{CallID: "call-1", OK: true, Payload: json.RawMessage(`{}`)}}
	svc, st := runService(t, caller, backend)

	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	assert.Zero(t, backend.grants)
	assert.NotContains(t, eventTypes(t, st), EventToolGranted)
	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskFailed, task.TerminalState)
}

func TestRunTaskGrantsAndReturnsEachToolOnce(t *testing.T) {
	caller := &scriptedCaller{responses: []scriptedResponse{
		{resp: &mcp.LLMResponse{
			StreamTerminal: true,
			ToolCalls: []mcp.ToolCall{
				{ID: "call-1", Type: "function", Function: mcp.ToolCallFunction{Name: "get_positions", Arguments: `{"symbol":"BTCUSDT"}`}},
				{ID: "call-2", Type: "function", Function: mcp.ToolCallFunction{Name: "get_balance", Arguments: `{"currency":"USDT"}`}},
			},
		}},
		{resp: &mcp.LLMResponse{Content: "two results", FinishReason: "stop", StreamTerminal: true}},
	}}
	backend := &fakeBackend{result: ToolResult{CallID: "call-1", OK: true, Payload: json.RawMessage(`{"positions":[]}`)}}
	svc, st := runService(t, caller, backend)

	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	assert.Equal(t, 2, backend.grants)
	assert.Len(t, eventPayloads(t, st, EventToolGranted), 2)
	assert.Len(t, eventPayloads(t, st, EventToolResult), 2)
	granted := eventPayloads(t, st, EventToolGranted)
	assert.Equal(t, "get_positions", granted[0]["name"])
	assert.Equal(t, "call-1", granted[0]["call_id"])
	assert.NotContains(t, granted[0], "arguments", "progress never carries raw arguments")
	assert.NotContains(t, granted[0], "params")
	results := eventPayloads(t, st, EventToolResult)
	assert.Equal(t, true, results[0]["ok"])
	assert.NotContains(t, results[0], "payload", "the raw tool payload is not published")

	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskCompleted, task.TerminalState)
}

func TestRunTaskRecordsUsageAndRequestID(t *testing.T) {
	caller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{
			Content: "ok", FinishReason: "stop", StreamTerminal: true, RequestID: "req_42",
			Usage: &mcp.UsageDetail{PromptTokens: 3, CompletionTokens: 4, TotalTokens: 7, Present: true},
		},
	}}}
	svc, st := runService(t, caller, nil)

	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	usage := eventPayloads(t, st, "usage")
	require.Len(t, usage, 1)
	assert.Equal(t, float64(3), usage[0]["prompt_tokens"])
	assert.Equal(t, float64(4), usage[0]["completion_tokens"])
	assert.Equal(t, float64(7), usage[0]["total_tokens"])
	assert.Equal(t, "req_42", usage[0]["request_id"])
	assert.Equal(t, "stop", usage[0]["finish_reason"])
	assert.Equal(t, false, usage[0]["truncated"])
}

func TestRunTaskRecordsTruncationWithoutSuccess(t *testing.T) {
	caller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{
			Content: "partial answer", FinishReason: "length", StreamTerminal: true,
			Usage: &mcp.UsageDetail{PromptTokens: 2, CompletionTokens: 3, TotalTokens: 5, Present: true},
		},
		events: []mcp.StreamEvent{{Type: mcp.StreamTextDelta, Text: "partial answer"}},
	}}}
	svc, st := runService(t, caller, nil)

	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskFailed, task.TerminalState)
	terminals := eventPayloads(t, st, EventTerminal)
	require.Len(t, terminals, 1)
	assert.Equal(t, "truncated:length", terminals[0]["reason"])
	assert.Equal(t, true, eventPayloads(t, st, "usage")[0]["truncated"])
}

// responsesContentFilterSSE is a Responses stream that ends on a content filter.
const responsesContentFilterSSE = "data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_1\",\"delta\":\"partial\"}\n\n" +
	"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_filtered\",\"status\":\"incomplete\"," +
	"\"incomplete_details\":{\"reason\":\"content_filter\"},\"output\":[]," +
	"\"usage\":{\"input_tokens\":2,\"output_tokens\":3,\"total_tokens\":5}}}\n\n"

// A Responses completed envelope with status incomplete is a content filter,
// not a reply. The task must not commit completed, and the cause must reach
// the event stream.
func TestRunTaskDoesNotRecordAContentFilteredResponseAsCompleted(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, responsesContentFilterSSE)
	}))
	t.Cleanup(srv.Close)
	caller, err := NewMCPModelCaller(Credential{
		Provider: mcp.ProviderOpenAI, Model: "gpt-test", BaseURL: srv.URL + "/v1", APIKey: "test-key",
		Protocol: mcp.APIProtocolOpenAIResponses, ExpiresAt: time.Now().Add(time.Hour),
	}, mcp.WithMaxTokens(testBudget().MaxTotalTokens), mcp.WithMaxOutputTokens(testBudget().MaxTotalTokens),
		mcp.WithHTTPClient(srv.Client()))
	require.NoError(t, err)
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	_, err = svc.Accept(context.Background(), acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Contains(t, []TaskStatus{TaskFailed, TaskInterrupted}, task.TerminalState)
	terminals := eventPayloads(t, st, EventTerminal)
	require.Len(t, terminals, 1)
	assert.Equal(t, string(task.TerminalState), terminals[0]["state"])
	unknown := eventPayloads(t, st, EventStepUnknown)
	require.NotEmpty(t, unknown, "the cause must reach the event stream")
	assert.Contains(t, unknown[0]["reason"], "content_filter")
	t.Logf("terminal=%s reason=%q step_unknown=%q", terminals[0]["state"], terminals[0]["reason"], unknown[0]["reason"])
}

// A chat-completions content_filter and an Anthropic refusal are protocol
// terminals that are not replies. Neither may commit completed, and the
// cause must reach the event stream, as for a Responses content filter.
func TestRunTaskDoesNotRecordANonReplyStreamTerminalAsCompleted(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	cases := []struct {
		name  string
		cred  Credential
		body  string
		cause string
	}{
		{
			name: "chat_completions_content_filter",
			cred: Credential{
				Provider: mcp.ProviderOpenAI, Model: "gpt-test", APIKey: "test-key",
				Protocol: mcp.APIProtocolOpenAIChatCompletions, ExpiresAt: time.Now().Add(time.Hour),
			},
			body: "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\n" +
				"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"content_filter\"}]}\n\n" +
				"data: [DONE]\n\n",
			cause: "content_filter",
		},
		{
			name: "anthropic_refusal",
			cred: Credential{
				Provider: mcp.ProviderClaude, Model: "claude-test", APIKey: "test-key",
				Protocol: mcp.APIProtocolAnthropicMessages, ExpiresAt: time.Now().Add(time.Hour),
			},
			body: anthropicSSE(t, "message_start", map[string]any{"type": "message_start", "message": map[string]any{
				"id": "msg_refused", "type": "message", "role": "assistant", "content": []any{},
				"usage": map[string]int{"input_tokens": 2, "output_tokens": 0},
			}}) +
				anthropicSSE(t, "content_block_start", map[string]any{"type": "content_block_start", "index": 0,
					"content_block": map[string]any{"type": "text", "text": ""}}) +
				anthropicSSE(t, "content_block_delta", map[string]any{"type": "content_block_delta", "index": 0,
					"delta": map[string]any{"type": "text_delta", "text": "partial"}}) +
				anthropicSSE(t, "content_block_stop", map[string]any{"type": "content_block_stop", "index": 0}) +
				anthropicSSE(t, "message_delta", map[string]any{"type": "message_delta",
					"delta": map[string]any{"stop_reason": "refusal"}, "usage": map[string]int{"output_tokens": 3}}) +
				anthropicSSE(t, "message_stop", map[string]any{"type": "message_stop"}),
			cause: "refusal",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			tc.cred.BaseURL = srv.URL + "/v1"
			caller, err := NewMCPModelCaller(tc.cred,
				mcp.WithMaxTokens(testBudget().MaxTotalTokens), mcp.WithMaxOutputTokens(testBudget().MaxTotalTokens),
				mcp.WithHTTPClient(srv.Client()))
			require.NoError(t, err)
			st, err := OpenStore(tempDBPath(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
			require.NoError(t, err)
			_, err = svc.Accept(context.Background(), acceptRequest("task-1", "digest-a"))
			require.NoError(t, err)

			require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
				Messages: []mcp.Message{mcp.NewUserMessage("hi")},
			}))

			task, err := st.GetTask(context.Background(), "task-1")
			require.NoError(t, err)
			assert.NotEqual(t, TaskCompleted, task.TerminalState, "a refused reply must not commit completed")
			assert.Contains(t, []TaskStatus{TaskFailed, TaskInterrupted}, task.TerminalState)
			terminals := eventPayloads(t, st, EventTerminal)
			require.Len(t, terminals, 1)
			assert.Equal(t, string(task.TerminalState), terminals[0]["state"])
			unknown := eventPayloads(t, st, EventStepUnknown)
			require.NotEmpty(t, unknown, "the cause must reach the event stream")
			assert.Contains(t, unknown[0]["reason"], tc.cause)
			t.Logf("terminal=%s reason=%q step_unknown=%q", terminals[0]["state"], terminals[0]["reason"], unknown[0]["reason"])
		})
	}
}

func anthropicSSE(t *testing.T, name string, payload any) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	return "event: " + name + "\ndata: " + string(raw) + "\n\n"
}

func TestRunTaskDoesNotRetryAfterAStreamParseFailure(t *testing.T) {
	caller := &scriptedCaller{err: &CallError{Err: errors.New("stream parse failed after accept"), Unknown: true}}
	svc, st := runService(t, caller, nil)

	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	assert.Equal(t, 1, caller.callCount(), "a parse failure after acceptance must not buy a second request")
	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskInterrupted, task.TerminalState)
	assert.Equal(t, "acceptance_unknown", eventPayloads(t, st, EventTerminal)[0]["reason"])
}

func TestRunTaskCancelCommitsCancelledWithoutACall(t *testing.T) {
	caller := &scriptedCaller{}
	svc, st := runService(t, caller, nil)
	ctx := context.Background()
	_, err := svc.Cancel(ctx, CancelRequest{TaskID: "task-1", Attempt: 1})
	require.NoError(t, err)

	require.NoError(t, svc.RunTask(ctx, "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	assert.Zero(t, caller.callCount())
	task, err := st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskCancelled, task.TerminalState)
	assert.Equal(t, "cancelled", eventPayloads(t, st, EventTerminal)[0]["reason"])
}

func TestRunTaskLateCancelAfterTheFinalStepCommitsCancelled(t *testing.T) {
	caller := &countingCaller{resp: &mcp.LLMResponse{Content: "late answer", FinishReason: "stop"}}
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)
	caller.onCall = func() {
		_, err := svc.Cancel(context.Background(), CancelRequest{TaskID: "task-1", Attempt: 1})
		require.NoError(t, err)
	}

	require.NoError(t, svc.RunTask(ctx, "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	task, err := st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskCancelled, task.TerminalState)
	assert.Equal(t, "cancelled", eventPayloads(t, st, EventTerminal)[0]["reason"])
	for _, payload := range eventPayloads(t, st, "delta") {
		assert.NotContains(t, payload["text"], "late answer", "a cancelled task must not publish its late answer")
	}
}

func TestRunTaskLateDeadlineAfterTheFinalStepCommitsInterrupted(t *testing.T) {
	now := time.Now()
	caller := &countingCaller{resp: &mcp.LLMResponse{Content: "late answer", FinishReason: "stop"}}
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller, Clock: func() time.Time { return now }})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)
	caller.onCall = func() { now = now.Add(2 * time.Hour) }

	require.NoError(t, svc.RunTask(ctx, "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	task, err := st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskInterrupted, task.TerminalState)
	assert.Equal(t, "deadline_exceeded", eventPayloads(t, st, EventTerminal)[0]["reason"])
}

// A cut stream or a truncated reply is a local verdict. A cancel or deadline
// that closed while the step ran outranks it.
func TestRunTaskLateFenceOutranksACutOrTruncatedStep(t *testing.T) {
	cut := &mcp.LLMResponse{StreamTerminal: false}
	truncated := &mcp.LLMResponse{Content: "partial answer", FinishReason: "length", StreamTerminal: true}
	cases := []struct {
		name       string
		resp       *mcp.LLMResponse
		fence      string
		wantState  TaskStatus
		wantReason string
	}{
		{name: "cancel during a cut stream", resp: cut, fence: "cancel", wantState: TaskCancelled, wantReason: "cancelled"},
		{name: "cancel after a truncated step", resp: truncated, fence: "cancel", wantState: TaskCancelled, wantReason: "cancelled"},
		{name: "deadline after a truncated step", resp: truncated, fence: "deadline", wantState: TaskInterrupted, wantReason: "deadline_exceeded"},
		{name: "deadline during a cut stream", resp: cut, fence: "deadline", wantState: TaskInterrupted, wantReason: "deadline_exceeded"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			caller := &scriptedCaller{responses: []scriptedResponse{{resp: tc.resp}}}
			st, err := OpenStore(tempDBPath(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			svc, err := NewService(ServiceConfig{Store: st, Caller: caller, Clock: func() time.Time { return now }})
			require.NoError(t, err)
			ctx := context.Background()
			_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
			require.NoError(t, err)
			switch tc.fence {
			case "cancel":
				caller.onCall = func() {
					_, err := svc.Cancel(context.Background(), CancelRequest{TaskID: "task-1", Attempt: 1})
					require.NoError(t, err)
				}
			case "deadline":
				caller.onCall = func() { now = now.Add(2 * time.Hour) }
			}

			require.NoError(t, svc.RunTask(ctx, "task-1", 1, TaskRunConfig{
				Messages: []mcp.Message{mcp.NewUserMessage("hi")},
			}))

			task, err := st.GetTask(ctx, "task-1")
			require.NoError(t, err)
			assert.Equal(t, tc.wantState, task.TerminalState)
			terminals := eventPayloads(t, st, EventTerminal)
			require.Len(t, terminals, 1)
			assert.Equal(t, tc.wantReason, terminals[0]["reason"])
		})
	}
}

// stepClock is a service clock that a test advances from the upstream handler
// while RunTask reads it.
type stepClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// A step can fail after the upstream answered, as a content filter does. The
// cancel or deadline that landed while the stream was in flight outranks the
// parser error, and the failure buys no second request.
func TestRunTaskLateFenceOutranksAStepError(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	cases := []struct {
		name       string
		fence      string
		body       string
		wantState  TaskStatus
		wantReason string
	}{
		{
			name: "cancel", fence: "cancel", body: responsesContentFilterSSE,
			wantState: TaskCancelled, wantReason: "cancelled",
		},
		{
			name: "deadline", fence: "deadline", body: responsesContentFilterSSE,
			wantState: TaskInterrupted, wantReason: "deadline_exceeded",
		},
		{
			// A write conclusion holds everything after it until the terminal,
			// so a long tail exhausts the retention bound while the step itself
			// passes the credential scan.
			name: "cancel during an over-long held value", fence: "cancel",
			body: "data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_1\",\"delta\":\"Order placed successfully.\"}\n\n" +
				"data: {\"type\":\"response.output_text.delta\",\"item_id\":\"msg_1\",\"delta\":\"" + strings.Repeat("x", 70*1024) + "\"}\n\n" +
				"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_held\",\"status\":\"completed\",\"output\":[]}}\n\n",
			wantState: TaskCancelled, wantReason: "cancelled",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clock := &stepClock{now: time.Now()}
			var hits atomic.Int32
			var svc *Service
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				switch tc.fence {
				case "cancel":
					_, err := svc.Cancel(context.Background(), CancelRequest{TaskID: "task-1", Attempt: 1})
					assert.NoError(t, err)
				case "deadline":
					clock.Advance(2 * time.Hour)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			caller, err := NewMCPModelCaller(Credential{
				Provider: mcp.ProviderOpenAI, Model: "gpt-test", BaseURL: srv.URL + "/v1", APIKey: "test-key",
				Protocol: mcp.APIProtocolOpenAIResponses, ExpiresAt: time.Now().Add(time.Hour),
			}, mcp.WithMaxTokens(testBudget().MaxTotalTokens), mcp.WithMaxOutputTokens(testBudget().MaxTotalTokens),
				mcp.WithHTTPClient(srv.Client()))
			require.NoError(t, err)
			st, err := OpenStore(tempDBPath(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			svc, err = NewService(ServiceConfig{Store: st, Caller: caller, Clock: clock.Now})
			require.NoError(t, err)
			_, err = svc.Accept(context.Background(), acceptRequest("task-1", "digest-a"))
			require.NoError(t, err)

			require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
				Messages: []mcp.Message{mcp.NewUserMessage("hi")},
			}))

			task, err := st.GetTask(context.Background(), "task-1")
			require.NoError(t, err)
			assert.Equal(t, tc.wantState, task.TerminalState)
			terminals := eventPayloads(t, st, EventTerminal)
			require.Len(t, terminals, 1)
			assert.Equal(t, tc.wantReason, terminals[0]["reason"])
			assert.Equal(t, int32(1), hits.Load(), "the failed step must not buy a second request")
			t.Logf("terminal=%s reason=%q hits=%d", terminals[0]["state"], terminals[0]["reason"], hits.Load())
		})
	}
}

func TestRunTaskHoldsACredentialAcrossAStepBoundary(t *testing.T) {
	caller := &scriptedCaller{responses: []scriptedResponse{
		{resp: &mcp.LLMResponse{
			StreamTerminal: true,
			ToolCalls: []mcp.ToolCall{{
				ID: "call-1", Type: "function",
				Function: mcp.ToolCallFunction{Name: "get_positions", Arguments: `{"symbol":"BTCUSDT"}`},
			}},
		}, events: []mcp.StreamEvent{{Type: mcp.StreamTextDelta, Text: "use api_key: abcd"}}},
		{resp: &mcp.LLMResponse{Content: "done", FinishReason: "stop", StreamTerminal: true},
			events: []mcp.StreamEvent{{Type: mcp.StreamTextDelta, Text: "abcdefghijklmnop1234 done"}}},
	}}
	backend := &fakeBackend{result: ToolResult{CallID: "call-1", OK: true, Payload: json.RawMessage(`{}`)}}
	svc, st := runService(t, caller, backend)

	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	var published strings.Builder
	for _, payload := range eventPayloads(t, st, "delta") {
		published.WriteString(payload["text"].(string))
	}
	assert.NotContains(t, published.String(), "abcdefghijklmnop1234")
	assert.NotContains(t, published.String(), "abcd")
	assert.Contains(t, published.String(), "[REDACTED:api_key]")
}

func TestRunTaskDoesNotReExecuteAProvenToolCall(t *testing.T) {
	caller := &scriptedCaller{responses: []scriptedResponse{
		{resp: &mcp.LLMResponse{
			StreamTerminal: true,
			ToolCalls: []mcp.ToolCall{{
				ID: "call-1", Type: "function",
				Function: mcp.ToolCallFunction{Name: "get_positions", Arguments: `{"symbol":"BTCUSDT"}`},
			}},
		}},
		{resp: &mcp.LLMResponse{Content: "done", FinishReason: "stop", StreamTerminal: true}},
	}}
	backend := &fakeBackend{result: ToolResult{CallID: "call-1", OK: true, Payload: json.RawMessage(`{"positions":[]}`)}}
	svc, st := runService(t, caller, backend)
	ctx := context.Background()
	require.NoError(t, svc.RunTask(ctx, "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))
	assert.Equal(t, 1, backend.grants)

	_, replay, err := svc.ExecuteTool(ctx, ToolRequest{
		TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "get_positions",
		Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
	})
	require.NoError(t, err)
	assert.True(t, replay, "the same call ID returns the proven result")
	assert.Equal(t, 1, backend.grants, "no second backend execution")
	assert.Len(t, eventPayloads(t, st, EventToolGranted), 1, "the grant is emitted once")
}

func TestRunTaskNeverPersistsASplitCredential(t *testing.T) {
	caller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{Content: "leaked", FinishReason: "stop", StreamTerminal: true},
		events: []mcp.StreamEvent{
			{Type: mcp.StreamTextDelta, Text: "key "},
			{Type: mcp.StreamTextDelta, Text: "sk-"},
			{Type: mcp.StreamTextDelta, Text: "abcdefghijklmnop1234"},
		},
	}}}
	svc, st := runService(t, caller, nil)
	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	events, err := st.PendingEvents(context.Background(), "task-1", 1, 0)
	require.NoError(t, err)
	for _, event := range events {
		assert.NotContains(t, string(event.Payload), "sk-abcdefghijklmnop1234")
	}
	assertNoCredentialOnDisk(t, st.Path(), "sk-abcdefghijklmnop1234")
}

func TestRunTaskNeverPersistsAWhitespaceSplitCredential(t *testing.T) {
	// The response body stays benign so the step itself passes the credential
	// scan; only the streamed deltas carry the labelled value.
	caller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{Content: "summary", FinishReason: "stop", StreamTerminal: true},
		events: []mcp.StreamEvent{
			{Type: mcp.StreamTextDelta, Text: "api_key: abcdefgh "},
			{Type: mcp.StreamTextDelta, Text: "ijklmnop"},
		},
	}}}
	svc, st := runService(t, caller, nil)
	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	events, err := st.PendingEvents(context.Background(), "task-1", 1, 0)
	require.NoError(t, err)
	for _, event := range events {
		assert.NotContains(t, string(event.Payload), "ijklmnop")
		assert.NotContains(t, string(event.Payload), "abcdefgh")
	}
	assertNoCredentialOnDisk(t, st.Path(), "ijklmnop")
	assertNoCredentialOnDisk(t, st.Path(), "abcdefgh")
}

func TestRunTaskDropsAWriteConclusionWhenTheStreamIsCut(t *testing.T) {
	caller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{StreamTerminal: false},
		events: []mcp.StreamEvent{
			{Type: mcp.StreamTextDelta, Text: "Order placed successfully. Trade completed."},
		},
	}}}
	svc, st := runService(t, caller, nil)
	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	for _, payload := range eventPayloads(t, st, "delta") {
		assert.NotContains(t, payload["text"], "Order placed successfully")
		assert.NotContains(t, payload["text"], "Trade completed")
	}
	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskInterrupted, task.TerminalState)
}

func TestRunTaskPublishesTheConclusionOnlyWithTheCommittedTerminal(t *testing.T) {
	caller := &scriptedCaller{responses: []scriptedResponse{{
		resp:   &mcp.LLMResponse{Content: "Order placed successfully.", FinishReason: "stop", StreamTerminal: true},
		events: []mcp.StreamEvent{{Type: mcp.StreamTextDelta, Text: "Order placed successfully."}},
	}}}
	svc, st := runService(t, caller, nil)
	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	events, err := st.PendingEvents(context.Background(), "task-1", 1, 0)
	require.NoError(t, err)
	var types []string
	var conclusionSeen bool
	for _, event := range events {
		types = append(types, event.Type)
		if event.Type != "delta" {
			continue
		}
		var payload struct {
			Text string `json:"text"`
		}
		require.NoError(t, json.Unmarshal(event.Payload, &payload))
		if payload.Text == "Order placed successfully." {
			conclusionSeen = true
		}
	}
	assert.True(t, conclusionSeen, "a committed completion releases the conclusion")
	assert.Equal(t, EventTerminal, types[len(types)-1], "the terminal is still the last event")
}
