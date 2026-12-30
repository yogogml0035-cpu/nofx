package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

type wrapupScriptStep struct {
	resp  *mcp.LLMResponse
	err   error
	onRun func()
}

// wrapupScriptCaller records deep-enough copies of every model request so the
// test can assert exact tool-call pairing and tool-free wrap-up requests.
type wrapupScriptCaller struct {
	mu        sync.Mutex
	steps     []wrapupScriptStep
	requests  []*mcp.Request
	callCount int
}

func (c *wrapupScriptCaller) next(req *mcp.Request) (*mcp.LLMResponse, []mcp.StreamEvent, error, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	clone := *req
	clone.Messages = append([]mcp.Message(nil), req.Messages...)
	clone.Tools = append([]mcp.Tool(nil), req.Tools...)
	c.requests = append(c.requests, &clone)
	c.callCount++
	if len(c.steps) == 0 {
		return &mcp.LLMResponse{Content: "fallback default", FinishReason: "stop", StreamTerminal: true}, nil, nil, nil
	}
	step := c.steps[0]
	c.steps = c.steps[1:]
	var events []mcp.StreamEvent
	if step.resp != nil && step.resp.Content != "" {
		events = append(events, mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: step.resp.Content})
	}
	return step.resp, events, step.err, func() {
		if step.onRun != nil {
			step.onRun()
		}
	}
}

func (c *wrapupScriptCaller) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	resp, _, err, after := c.next(req)
	if after != nil {
		after()
	}
	return resp, err
}

func (c *wrapupScriptCaller) CallWithRequestStreamEvents(_ context.Context, req *mcp.Request, _ func(string), onEvent mcp.StreamObserver) (*mcp.LLMResponse, error) {
	resp, events, err, after := c.next(req)
	for _, ev := range events {
		if onEvent != nil {
			onEvent(ev)
		}
	}
	if after != nil {
		after()
	}
	return resp, err
}

func assistantToolCall(id, arg string) mcp.ToolCall {
	return mcp.ToolCall{
		ID:   id,
		Type: "function",
		Function: mcp.ToolCallFunction{
			Name:      "get_decisions",
			Arguments: arg,
		},
	}
}

func assistantModelResp(tokens int, content string, calls ...mcp.ToolCall) *mcp.LLMResponse {
	resp := &mcp.LLMResponse{
		Content:        content,
		ToolCalls:      calls,
		FinishReason:   "tool_calls",
		StreamTerminal: true,
	}
	if len(calls) == 0 {
		resp.FinishReason = "stop"
	}
	if tokens > 0 {
		resp.Usage = &mcp.UsageDetail{Present: true, PromptTokens: tokens - 10, CompletionTokens: 10, TotalTokens: tokens}
	}
	return resp
}

func setupAssistantRun(t *testing.T, role TaskRole, budget Budget, caller *wrapupScriptCaller, backend *fakeBackend) (*Service, *Store) {
	t.Helper()
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	if backend != nil {
		svc.backend = backend
	}
	_, err = svc.Accept(context.Background(), AcceptRequest{
		ProtocolVersion: ProtocolVersion,
		TaskID:          "task-1",
		Attempt:         1,
		Digest:          "digest-assistant-wrapup",
		Role:            role,
		Input:           json.RawMessage(`{"messages":[]}`),
		Budget:          budget,
		Deadline:        time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	return svc, st
}

func runWrapupTask(t *testing.T, svc *Service) error {
	t.Helper()
	return svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages:   []mcp.Message{mcp.NewUserMessage("为啥报错了")},
		Tools:      []mcp.Tool{{Type: "function", Function: mcp.FunctionDef{Name: "get_decisions"}}},
		ToolChoice: "auto",
	})
}

func deltaText(t *testing.T, st *Store) string {
	t.Helper()
	var sb strings.Builder
	for _, p := range eventPayloads(t, st, "delta") {
		if s, ok := p["text"].(string); ok {
			sb.WriteString(s)
		}
	}
	return sb.String()
}

func assertToolPairingComplete(t *testing.T, req *mcp.Request) {
	t.Helper()
	callIDs := map[string]int{}
	toolCounts := map[string]int{}
	totalToolMsgs := 0
	for _, m := range req.Messages {
		if m.Role == "assistant" {
			for _, tc := range m.ToolCalls {
				callIDs[tc.ID]++
			}
		}
		if m.Role == "tool" {
			toolCounts[m.ToolCallID]++
			totalToolMsgs++
		}
	}
	for id, n := range callIDs {
		assert.Equalf(t, 1, n, "assistant tool call id %s must not repeat", id)
		assert.Equalf(t, 1, toolCounts[id], "tool call id %s must have exactly one tool response", id)
	}
	assert.Equal(t, len(callIDs), totalToolMsgs, "no orphan tool responses allowed")
}

func TestAssistantBudgetExhaustionWrapsUpWithoutTools(t *testing.T) {
	t.Run("tool call cap inside batch pairs skipped calls and completes with wrap-up", func(t *testing.T) {
		caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
			{resp: assistantModelResp(1000, "", assistantToolCall("c1", `{"t":"l"}`), assistantToolCall("c2", `{"t":"s"}`))},
			{resp: assistantModelResp(1500, "", assistantToolCall("c3", `{"t":"a"}`), assistantToolCall("c4", `{"t":"b"}`), assistantToolCall("c5", `{"t":"c"}`))},
			{resp: assistantModelResp(800, "短线未启动：账户已被长线占用，同一账户只能一名交易员运行。", nil...)},
		}}
		backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
		budget := Budget{MaxRounds: 12, MaxToolCalls: 3, MaxTotalTokens: 96000, WallTimeout: 5 * time.Minute}
		svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)

		require.NoError(t, runWrapupTask(t, svc))
		task, err := st.GetTask(context.Background(), "task-1")
		require.NoError(t, err)
		assert.Equal(t, TaskCompleted, task.TerminalState)
		assert.Equal(t, 3, backend.grants, "c4 and c5 must never reach backend after MaxToolCalls")
		assert.Equal(t, 3, caller.callCount, "two tool rounds plus exactly one wrap-up model call")

		require.GreaterOrEqual(t, len(caller.requests), 3)
		wrapReq := caller.requests[2]
		assert.Empty(t, wrapReq.Tools, "wrap-up request must not expose tools")
		assertToolPairingComplete(t, wrapReq)
		for _, stepNo := range []int{1, 2, 3} {
			assert.Equal(t, 1, countStepStarted(t, st, stepNo), "step_started for step %d must appear once", stepNo)
		}
		step3, err := st.GetStep(context.Background(), "task-1", 1, 3)
		require.NoError(t, err)
		assert.Equal(t, StepCompleted, step3.State)

		terms := eventPayloads(t, st, EventTerminal)
		require.Len(t, terms, 1)
		term := terms[0]
		assert.Equal(t, "completed", term["state"])
		assert.Equal(t, "短线未启动：账户已被长线占用，同一账户只能一名交易员运行。", term["content"])
		assert.Equal(t, term["content"], deltaText(t, st), "visible deltas and terminal content must match exactly once")
	})

	t.Run("round budget exhaustion from RunStep wraps up", func(t *testing.T) {
		caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
			{resp: assistantModelResp(1000, "", assistantToolCall("r1", `{}`))},
			{resp: assistantModelResp(800, "已根据刚才的查询给出结论：当前无持仓。", nil...)},
		}}
		backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"count":0}`)}}
		budget := Budget{MaxRounds: 1, MaxToolCalls: 12, MaxTotalTokens: 96000, WallTimeout: 5 * time.Minute}
		svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)

		require.NoError(t, runWrapupTask(t, svc))
		task, err := st.GetTask(context.Background(), "task-1")
		require.NoError(t, err)
		assert.Equal(t, TaskCompleted, task.TerminalState)
		assert.Equal(t, 1, backend.grants)
		assert.Equal(t, 2, caller.callCount)
		require.GreaterOrEqual(t, len(caller.requests), 2)
		assert.Empty(t, caller.requests[1].Tools)
		assertToolPairingComplete(t, caller.requests[1])

		step2, err := st.GetStep(context.Background(), "task-1", 1, 2)
		require.NoError(t, err)
		assert.Equal(t, StepCompleted, step2.State)
		assert.Equal(t, 1, countStepStarted(t, st, 1))
		assert.Equal(t, 1, countStepStarted(t, st, 2), "step 2 wrap-up must not duplicate step_started")
	})

	t.Run("token budget exhaustion on tool step wraps up", func(t *testing.T) {
		caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
			{resp: assistantModelResp(300, "", assistantToolCall("tk1", `{}`))},
			{resp: assistantModelResp(200, "预算已接近上限，基于刚才的结果说明原因。", nil...)},
		}}
		backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
		budget := Budget{MaxRounds: 12, MaxToolCalls: 12, MaxTotalTokens: 250, WallTimeout: 5 * time.Minute}
		svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)

		require.NoError(t, runWrapupTask(t, svc))
		task, err := st.GetTask(context.Background(), "task-1")
		require.NoError(t, err)
		assert.Equal(t, TaskCompleted, task.TerminalState)
		assert.Equal(t, 0, backend.grants, "token budget already exceeded after round 1 so tool must not execute")
		assert.Equal(t, 2, caller.callCount)
		require.GreaterOrEqual(t, len(caller.requests), 2)
		assert.Empty(t, caller.requests[1].Tools)
		assertToolPairingComplete(t, caller.requests[1])
		step2, err := st.GetStep(context.Background(), "task-1", 1, 2)
		require.NoError(t, err)
		assert.Equal(t, StepCompleted, step2.State)
		assert.Equal(t, 1, countStepStarted(t, st, 1))
		assert.Equal(t, 1, countStepStarted(t, st, 2))
	})

	t.Run("non-empty intermediate text does not suppress or duplicate wrap-up answer", func(t *testing.T) {
		caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
			{resp: assistantModelResp(1000, "我先查一下账户占用情况。", assistantToolCall("p1", `{}`))},
			{resp: assistantModelResp(800, "最终结论：账户正被长线占用。", nil...)},
		}}
		backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
		budget := Budget{MaxRounds: 1, MaxToolCalls: 12, MaxTotalTokens: 96000, WallTimeout: 5 * time.Minute}
		svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)

		require.NoError(t, runWrapupTask(t, svc))
		task, err := st.GetTask(context.Background(), "task-1")
		require.NoError(t, err)
		assert.Equal(t, TaskCompleted, task.TerminalState)
		terms := eventPayloads(t, st, EventTerminal)
		require.Len(t, terms, 1)
		assert.Equal(t, "最终结论：账户正被长线占用。", terms[0]["content"])
		seen := deltaText(t, st)
		assert.Contains(t, seen, "最终结论：账户正被长线占用。")
		assert.Equal(t, 1, strings.Count(seen, "最终结论：账户正被长线占用。"), "wrap-up answer must not be emitted twice")
	})
}

func TestAssistantWrapUpRecoveryReusesCompletedAnswer(t *testing.T) {
	caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
		{resp: assistantModelResp(1000, "", assistantToolCall("c1", `{"t":"l"}`), assistantToolCall("c2", `{"t":"s"}`))},
		{resp: assistantModelResp(500, "已保存的原收口答案：账户被长线占用。", nil...)},
	}}
	backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
	budget := Budget{MaxRounds: 2, MaxToolCalls: 1, MaxTotalTokens: 96000, WallTimeout: 5 * time.Minute}
	svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)

	// Pass 1 completes model step 1, tool c1, and the wrap-up model step 2.
	require.NoError(t, runWrapupTask(t, svc))
	callsAfterPass1 := caller.callCount
	assert.Equal(t, 2, callsAfterPass1)

	// Simulate process crash AFTER steps committed but BEFORE tasks.terminal_state
	// and terminal/delta events committed.
	_, err := st.db.Exec("UPDATE tasks SET terminal_state = NULL, terminal_committed_at = NULL, status = ? WHERE task_id = 'task-1'", string(TaskRunning))
	require.NoError(t, err)
	_, err = st.db.Exec("DELETE FROM events WHERE task_id = 'task-1' AND (type = ? OR type = ?)", EventTerminal, "delta")
	require.NoError(t, err)

	// Pass 2 resumes via RunTask; must replay proven steps and deliver the saved
	// wrap-up answer without a new model call or falling back to a wrong step.
	require.NoError(t, runWrapupTask(t, svc))
	t.Logf("after pass2 calls=%d", caller.callCount)
	rows, _ := st.db.Query("SELECT step_no, state, kind, substr(request_digest,1,8) FROM steps WHERE task_id='task-1' ORDER BY step_no")
	for rows.Next() {
		var n int
		var s, k, d string
		_ = rows.Scan(&n, &s, &k, &d)
		t.Logf("step row: no=%d state=%s kind=%s digest=%s", n, s, k, d)
	}
	_ = rows.Close()
	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	t.Logf("task toolsUsed=%d roundsUsed=%d term=%v", task.ToolsUsed, task.RoundsUsed, eventPayloads(t, st, EventTerminal))
	assert.Equal(t, TaskCompleted, task.TerminalState)
	terms := eventPayloads(t, st, EventTerminal)
	require.Len(t, terms, 1)
	assert.Equal(t, "已保存的原收口答案：账户被长线占用。", terms[0]["content"])
	assert.Equal(t, callsAfterPass1, caller.callCount, "recovery must not issue another model call when wrap-up result already committed")
}

func TestAssistantWrapUpRecoveryRejectsInFlightWrapStep(t *testing.T) {
	caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
		{resp: assistantModelResp(1000, "", assistantToolCall("c1", `{}`), assistantToolCall("c2", `{"t":"s"}`))},
	}}
	backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
	budget := Budget{MaxRounds: 12, MaxToolCalls: 1, MaxTotalTokens: 96000, WallTimeout: 5 * time.Minute}
	svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)
	ctx := context.Background()

	msgs := []mcp.Message{mcp.NewUserMessage("为啥报错了")}
	tools := []mcp.Tool{{Type: "function", Function: mcp.FunctionDef{Name: "get_decisions"}}}
	// Commit model step 1 and tool c1 only.
	_, err := svc.RunStep(ctx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNonStream,
		Request: &mcp.Request{Messages: msgs, Tools: tools, ToolChoice: "auto", Ctx: ctx},
	})
	require.NoError(t, err)
	_, _, err = svc.ExecuteTool(ctx, ToolRequest{
		TaskID: "task-1", Attempt: 1, CallID: "c1", Name: "get_decisions", Params: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	// Crash left wrap-up step 2 in StepDispatching (upstream may have accepted it).
	_, _, err = st.BeginStep(ctx, Step{
		TaskID: "task-1", Attempt: 1, StepNo: 2, Kind: StepNonStream, RequestDigest: "inflight-wrap-digest",
	})
	require.NoError(t, err)
	require.NoError(t, runWrapupTask(t, svc))
	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskInterrupted, task.TerminalState, "in-flight wrap-up step with unknown acceptance must never be marked completed")
	terms := eventPayloads(t, st, EventTerminal)
	require.Len(t, terms, 1)
	assert.Equal(t, "acceptance_unknown", terms[0]["reason"])
}

func countStepStarted(t *testing.T, st *Store, stepNo int) int {
	t.Helper()
	events, err := st.PendingEvents(context.Background(), "task-1", 1, 0)
	require.NoError(t, err)
	n := 0
	for _, ev := range events {
		if ev.Type != EventStepStarted {
			continue
		}
		var payload map[string]any
		require.NoError(t, json.Unmarshal(ev.Payload, &payload))
		if int(payload["step_no"].(float64)) == stepNo {
			n++
		}
	}
	return n
}

func TestAssistantBudgetWrapUpGuards(t *testing.T) {
	t.Run("wall timeout budget exhaustion never runs wrap-up model call", func(t *testing.T) {
		caller := &wrapupScriptCaller{}
		backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
		budget := Budget{MaxRounds: 1, MaxToolCalls: 12, MaxTotalTokens: 96000, WallTimeout: time.Second}
		svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)
		accepted, err := st.GetTask(context.Background(), "task-1")
		require.NoError(t, err)
		svc.now = func() time.Time { return accepted.CreatedAt.Add(2 * time.Second) }

		require.NoError(t, runWrapupTask(t, svc))
		task, err := st.GetTask(context.Background(), "task-1")
		require.NoError(t, err)
		assert.Equal(t, TaskFailed, task.TerminalState)
		assert.Equal(t, 0, caller.callCount, "wall timeout must not issue any model call")
	})

	t.Run("cancel during wrap-up does not commit completed answer", func(t *testing.T) {
		svcRef := (*Service)(nil)
		caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
			{resp: assistantModelResp(1000, "", assistantToolCall("x1", `{}`))},
			{resp: assistantModelResp(800, "收口答案不应在取消后发布", nil...)},
		}}
		backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
		budget := Budget{MaxRounds: 1, MaxToolCalls: 12, MaxTotalTokens: 96000, WallTimeout: 5 * time.Minute}
		svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)
		svcRef = svc
		caller.steps[1].onRun = func() {
			_, err := svcRef.Cancel(context.Background(), CancelRequest{TaskID: "task-1", Attempt: 1})
			require.NoError(t, err)
		}

		require.NoError(t, runWrapupTask(t, svc))
		task, err := st.GetTask(context.Background(), "task-1")
		require.NoError(t, err)
		assert.Equal(t, TaskCancelled, task.TerminalState)
	})

	t.Run("clear during wrap-up commits cleared fence not completed", func(t *testing.T) {
		svcRef := (*Service)(nil)
		caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
			{resp: assistantModelResp(1000, "", assistantToolCall("cl1", `{}`))},
			{resp: assistantModelResp(800, "清空后不应看到的收口答案", nil...)},
		}}
		backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
		budget := Budget{MaxRounds: 1, MaxToolCalls: 12, MaxTotalTokens: 96000, WallTimeout: 5 * time.Minute}
		svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)
		svcRef = svc
		caller.steps[1].onRun = func() {
			_, err := svcRef.Clear(context.Background(), CancelRequest{TaskID: "task-1", Attempt: 1})
			require.NoError(t, err)
		}

		require.NoError(t, runWrapupTask(t, svc))
		task, err := st.GetTask(context.Background(), "task-1")
		require.NoError(t, err)
		assert.Equal(t, TaskCleared, task.TerminalState)
		seen := deltaText(t, st)
		assert.NotContains(t, seen, "清空后不应看到的收口答案")
	})

	t.Run("wrap-up model error falls back to honest completed text", func(t *testing.T) {
		caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
			{resp: assistantModelResp(1000, "", assistantToolCall("e1", `{}`))},
			{err: &CallError{Err: errors.New("upstream 429 rate limited"), Accepted: false, Unknown: false}},
		}}
		backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
		budget := Budget{MaxRounds: 1, MaxToolCalls: 12, MaxTotalTokens: 96000, WallTimeout: 5 * time.Minute}
		svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)

		require.NoError(t, runWrapupTask(t, svc))
		task, err := st.GetTask(context.Background(), "task-1")
		require.NoError(t, err)
		assert.Equal(t, TaskCompleted, task.TerminalState)
		terminals := eventPayloads(t, st, EventTerminal)
		require.Len(t, terminals, 1)
		content, _ := terminals[0]["content"].(string)
		require.NotEmpty(t, content)
		assert.NotEqual(t, "done", content)
		assert.Contains(t, content, "工具")
		assert.NotContains(t, content, "已启动")
		assert.Equal(t, 2, caller.callCount, "retryable-looking upstream error during wrap-up must still not retry")
	})

	t.Run("wrap-up empty content or extra tool calls fall back once without executing tools", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			resp *mcp.LLMResponse
		}{
			{name: "empty content", resp: assistantModelResp(200, "", nil...)},
			{name: "extra tool calls", resp: assistantModelResp(200, "还想继续调工具", assistantToolCall("rogue-tool", `{"must":"not-run"}`))},
			{name: "truncated response", resp: func() *mcp.LLMResponse {
				r := assistantModelResp(200, "半截结论", nil...)
				r.FinishReason = "length"
				return r
			}()},
		} {
			t.Run(tc.name, func(t *testing.T) {
				caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
					{resp: assistantModelResp(1000, "", assistantToolCall("f1", `{}`))},
					{resp: tc.resp},
				}}
				backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
				budget := Budget{MaxRounds: 1, MaxToolCalls: 12, MaxTotalTokens: 96000, WallTimeout: 5 * time.Minute}
				svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)

				require.NoError(t, runWrapupTask(t, svc))
				task, err := st.GetTask(context.Background(), "task-1")
				require.NoError(t, err)
				assert.Equal(t, TaskCompleted, task.TerminalState)
				assert.Equal(t, 1, backend.grants, "only round-1 tool may run; wrap-up tool calls must never execute")
				assert.Equal(t, 2, caller.callCount, "fallback must not trigger extra model calls")
				terms := eventPayloads(t, st, EventTerminal)
				require.Len(t, terms, 1)
				content, _ := terms[0]["content"].(string)
				require.NotEmpty(t, content)
				assert.Contains(t, content, "工具")
				assert.Equal(t, content, deltaText(t, st))
			})
		}
	})

	t.Run("wrap-up credential detection stays failed and never emits secret", func(t *testing.T) {
		caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
			{resp: assistantModelResp(1000, "", assistantToolCall("s1", `{}`))},
			{resp: assistantModelResp(200, "泄露密钥 sk-abcdefghijklmnopqrstuvwx 完毕", nil...)},
		}}
		backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
		budget := Budget{MaxRounds: 1, MaxToolCalls: 12, MaxTotalTokens: 96000, WallTimeout: 5 * time.Minute}
		svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)

		require.NoError(t, runWrapupTask(t, svc))
		task, err := st.GetTask(context.Background(), "task-1")
		require.NoError(t, err)
		assert.Equal(t, TaskFailed, task.TerminalState)
		terms := eventPayloads(t, st, EventTerminal)
		require.Len(t, terms, 1)
		assert.Equal(t, "credential_detected", terms[0]["reason"])
		assert.NotContains(t, deltaText(t, st), "sk-abcdefghijklmnopqrstuvwx")
	})

	t.Run("wrap-up acceptance unknown stays interrupted not completed", func(t *testing.T) {
		caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
			{resp: assistantModelResp(1000, "", assistantToolCall("u1", `{}`))},
			{err: errors.New("connection reset after dispatch")},
		}}
		backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
		budget := Budget{MaxRounds: 1, MaxToolCalls: 12, MaxTotalTokens: 96000, WallTimeout: 5 * time.Minute}
		svc, st := setupAssistantRun(t, RoleAssistant, budget, caller, backend)

		require.NoError(t, runWrapupTask(t, svc))
		task, err := st.GetTask(context.Background(), "task-1")
		require.NoError(t, err)
		assert.Equal(t, TaskInterrupted, task.TerminalState)
		terms := eventPayloads(t, st, EventTerminal)
		require.Len(t, terms, 1)
		assert.Equal(t, "acceptance_unknown", terms[0]["reason"])
		assert.Equal(t, 2, caller.callCount, "wrap-up must never auto-retry an unknown-acceptance call")
	})

	t.Run("trader and grid roles keep budget exhaustion failure semantics", func(t *testing.T) {
		for _, role := range []TaskRole{RoleTrader, RoleGrid} {
			t.Run(string(role), func(t *testing.T) {
				caller := &wrapupScriptCaller{steps: []wrapupScriptStep{
					{resp: assistantModelResp(1000, "", assistantToolCall("w1", `{}`), assistantToolCall("w2", `{"n":2}`))},
				}}
				backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
				budget := Budget{MaxRounds: 4, MaxToolCalls: 1, MaxTotalTokens: 96000, WallTimeout: 5 * time.Minute}
				svc, st := setupAssistantRun(t, role, budget, caller, backend)

				require.NoError(t, runWrapupTask(t, svc))
				task, err := st.GetTask(context.Background(), "task-1")
				require.NoError(t, err)
				assert.Equal(t, TaskFailed, task.TerminalState)
				assert.Equal(t, 1, backend.grants)
				assert.Equal(t, 1, caller.callCount, "no assistant wrap-up model call for trading roles")
			})
		}
	})
}
