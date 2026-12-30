package harness

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func traderInput(cycle int) TraderTaskInput {
	return TraderTaskInput{
		Messages: []mcp.Message{
			mcp.NewSystemMessage("system"),
			mcp.NewUserMessage("analyze"),
		},
		ToolChoice: "auto", TraderID: "trader-1", CycleKey: "trader-1:run:7:cycle:3",
		RunID: 7, CycleNumber: cycle,
	}
}

func acceptTraderTask(t *testing.T, svc *Service, input TraderTaskInput) Task {
	t.Helper()
	digest, err := TraderTaskDigest(input)
	require.NoError(t, err)
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	acc, err := svc.Accept(context.Background(), AcceptRequest{
		ProtocolVersion: ProtocolVersion,
		TaskID:          TraderTaskID(input.TraderID, input.RunID, input.CycleNumber),
		Attempt:         1, Digest: digest, Role: RoleTrader, Input: raw,
		Budget: RoleTraderBudget(), Deadline: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	return acc.Task
}

// AC-01: the schedule identity is the (trader, run batch, cycle) triple. The
// same cycle is accepted once; a different cycle is a different task.
func TestTraderTaskIDAndDigestAreStablePerCycle(t *testing.T) {
	assert.Equal(t, "trader:trader-1:run:7:cycle:3", TraderTaskID("trader-1", 7, 3))
	assert.NotEqual(t, TraderTaskID("trader-1", 7, 3), TraderTaskID("trader-1", 7, 4))
	assert.NotEqual(t, TraderTaskID("trader-1", 7, 3), TraderTaskID("trader-2", 7, 3))

	input := traderInput(3)
	first, err := TraderTaskDigest(input)
	require.NoError(t, err)
	second, err := TraderTaskDigest(input)
	require.NoError(t, err)
	assert.Equal(t, first, second)

	changed := input
	changed.Messages = append([]mcp.Message(nil), input.Messages...)
	changed.Messages[1].Content = "analyze something else"
	other, err := TraderTaskDigest(changed)
	require.NoError(t, err)
	assert.NotEqual(t, first, other, "a different request must conflict, not pay twice")
}

// AC-01/AC-05/AC-15: the runner runs an accepted trader task once, records the
// result and the connection identity, and a restart does not run it again.
func TestTraderTaskRunnerRunsOnceAndSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness.db")
	st, err := OpenStore(path)
	require.NoError(t, err)
	caller := &countingCaller{resp: &mcp.LLMResponse{
		Content: "<decision>[]</decision>", FinishReason: "stop",
		Usage: &mcp.UsageDetail{Present: true, TotalTokens: 42},
	}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	task := acceptTraderTask(t, svc, traderInput(3))

	runner := NewTraderTaskRunner(svc, st, time.Hour)
	require.NoError(t, runner.RunOnce(context.Background()))

	got, err := st.GetTask(context.Background(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, TaskCompleted, got.TerminalState)
	assert.Equal(t, 1, got.UpstreamAccepts)
	assert.NotEmpty(t, got.ConnectionID)
	assert.Equal(t, 1, caller.calls)

	result := terminalPayload(t, st, task.ID)
	require.Len(t, result, 1)
	assert.Equal(t, "<decision>[]</decision>", result[0]["content"])
	assert.Equal(t, "completed", result[0]["state"])

	require.NoError(t, st.Close())
	st2, err := OpenStore(path)
	require.NoError(t, err)
	defer st2.Close()
	caller2 := &countingCaller{}
	svc2, err := NewService(ServiceConfig{Store: st2, Caller: caller2})
	require.NoError(t, err)
	require.NoError(t, NewTraderTaskRunner(svc2, st2, time.Hour).RunOnce(context.Background()))

	again, err := st2.GetTask(context.Background(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, TaskCompleted, again.TerminalState)
	assert.Equal(t, got.ConnectionID, again.ConnectionID)
	assert.Equal(t, 1, again.UpstreamAccepts)
	assert.Equal(t, 0, caller2.calls, "a completed cycle is never re-run after a restart")
	assert.Equal(t, 1, eventTypeCount(t, st2, task.ID, EventStepStarted),
		"a completed cycle must not start a second model step after a restart")
}

func terminalPayload(t *testing.T, st *Store, taskID string) []map[string]any {
	t.Helper()
	events, err := st.PendingEvents(context.Background(), taskID, 1, 0)
	require.NoError(t, err)
	var out []map[string]any
	for _, event := range events {
		if event.Type != EventTerminal {
			continue
		}
		var payload map[string]any
		require.NoError(t, json.Unmarshal(event.Payload, &payload))
		out = append(out, payload)
	}
	return out
}

func eventTypeCount(t *testing.T, st *Store, taskID, eventType string) int {
	t.Helper()
	events, err := st.PendingEvents(context.Background(), taskID, 1, 0)
	require.NoError(t, err)
	count := 0
	for _, event := range events {
		if event.Type == eventType {
			count++
		}
	}
	return count
}

// AC-07: consumed budget is persisted on the task. A restart reuses it, so a
// second model step that no longer fits is refused without a paid call.
func TestTraderTaskRestartDoesNotResetBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness.db")
	st, err := OpenStore(path)
	require.NoError(t, err)
	caller := &countingCaller{resp: &mcp.LLMResponse{
		Content: "<decision>[]</decision>", FinishReason: "stop",
		Usage: &mcp.UsageDetail{Present: true, TotalTokens: 96000},
	}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	task := acceptTraderTask(t, svc, traderInput(3))

	_, err = svc.RunStep(context.Background(), StepRequest{
		TaskID: task.ID, Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: traderInput(3).Messages},
	})
	require.NoError(t, err)

	used, err := st.GetTask(context.Background(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, 96000, used.TokensUsed)
	assert.Equal(t, 1, used.RoundsUsed)

	require.NoError(t, st.Close())
	st2, err := OpenStore(path)
	require.NoError(t, err)
	defer st2.Close()
	caller2 := &countingCaller{}
	svc2, err := NewService(ServiceConfig{Store: st2, Caller: caller2})
	require.NoError(t, err)
	_, err = svc2.RunStep(context.Background(), StepRequest{
		TaskID: task.ID, Attempt: 1, StepNo: 2, Kind: StepNormal,
		Request: &mcp.Request{Messages: traderInput(3).Messages},
	})
	require.ErrorIs(t, err, ErrBudgetExhausted)
	assert.Equal(t, 0, caller2.calls)

	after, err := st2.GetTask(context.Background(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, 96000, after.TokensUsed)
	assert.Equal(t, 1, after.RoundsUsed)
}

// AC-03: a tool request that arrives after the task deadline is refused with
// an explicit not-executable result and zero backend calls.
func TestTraderToolAfterDeadlineIsRefused(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "harness.db"))
	require.NoError(t, err)
	defer st.Close()
	backend := &countingBackend{}
	svc, err := NewService(ServiceConfig{Store: st, Backend: backend})
	require.NoError(t, err)
	digest, err := TraderTaskDigest(traderInput(3))
	require.NoError(t, err)
	raw, err := json.Marshal(traderInput(3))
	require.NoError(t, err)
	_, err = svc.Accept(context.Background(), AcceptRequest{
		ProtocolVersion: ProtocolVersion,
		TaskID:          TraderTaskID("trader-1", 7, 3), Attempt: 1, Digest: digest,
		Role: RoleTrader, Input: raw, Budget: RoleTraderBudget(),
		Deadline: time.Now().Add(30 * time.Millisecond),
	})
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond)

	_, _, err = svc.ExecuteTool(context.Background(), ToolRequest{
		TaskID: TraderTaskID("trader-1", 7, 3), Attempt: 1, CallID: "call-1",
		Name: "get_market_price", Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
	})
	require.ErrorIs(t, err, ErrActionNotExecutable)
	assert.Equal(t, 0, backend.count())
}

// AC-03/AC-07: a task whose deadline elapsed while the Harness was down must
// still reach an explicit terminal state. The runner must not skip it forever
// and must not pay for a model call after the deadline.
func TestTraderTaskRunnerTerminalizesExpiredTaskWithoutCall(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "harness.db"))
	require.NoError(t, err)
	defer st.Close()
	caller := &countingCaller{}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	input := traderInput(9)
	digest, err := TraderTaskDigest(input)
	require.NoError(t, err)
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	task, err := svc.Accept(context.Background(), AcceptRequest{
		ProtocolVersion: ProtocolVersion,
		TaskID:          TraderTaskID(input.TraderID, input.RunID, input.CycleNumber),
		Attempt:         1, Digest: digest, Role: RoleTrader, Input: raw,
		Budget: RoleTraderBudget(), Deadline: time.Now().Add(30 * time.Millisecond),
	})
	require.NoError(t, err)
	time.Sleep(60 * time.Millisecond)

	require.NoError(t, NewTraderTaskRunner(svc, st, time.Hour).RunOnce(context.Background()))

	got, err := st.GetTask(context.Background(), task.Task.ID)
	require.NoError(t, err)
	assert.Equal(t, TaskInterrupted, got.TerminalState,
		"an expired task must be finalized instead of disappearing from the runnable set")
	payloads := terminalPayload(t, st, task.Task.ID)
	require.Len(t, payloads, 1)
	assert.Equal(t, "deadline_exceeded", payloads[0]["reason"])
	assert.Zero(t, caller.calls, "the expired task must not make a paid model call")
}

// AC-10: two identical normalized read-only calls in one round execute once.
func TestTraderRunTaskDeduplicatesSameRoundTools(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &scriptedCaller{responses: []scriptedResponse{
		{resp: &mcp.LLMResponse{StreamTerminal: true, ToolCalls: []mcp.ToolCall{
			{ID: "call-a", Type: "function", Function: mcp.ToolCallFunction{Name: "get_market_price", Arguments: `{"symbol":"BTCUSDT","limit":1}`}},
			{ID: "call-b", Type: "function", Function: mcp.ToolCallFunction{Name: "get_market_price", Arguments: `{"limit":1,"symbol":"BTCUSDT"}`}},
		}}},
		{resp: &mcp.LLMResponse{Content: "done", FinishReason: "stop", StreamTerminal: true}},
	}}
	backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"price":1}`)}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	svc.backend = backend
	input := traderInput(1)
	task := acceptTraderTask(t, svc, input)

	require.NoError(t, svc.RunTask(context.Background(), task.ID, 1, TaskRunConfig{
		Messages: input.Messages, ToolChoice: "auto",
	}))
	assert.Equal(t, 1, backend.grants, "normalized duplicate read tools must share one result")
	assert.Equal(t, 2, caller.callCount())
}

// AC-09/R2a: a tool error stops the trader loop instead of paying for another
// model round; the task records an explicit tool_error wait reason.
func TestTraderRunTaskToolErrorStopsBeforeAnotherModelRound(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &scriptedCaller{responses: []scriptedResponse{
		{resp: &mcp.LLMResponse{StreamTerminal: true, ToolCalls: []mcp.ToolCall{{
			ID: "call-err", Type: "function",
			Function: mcp.ToolCallFunction{Name: "get_market_price", Arguments: `{"symbol":"BTCUSDT"}`},
		}}}},
		{resp: &mcp.LLMResponse{Content: "should-not-run", FinishReason: "stop", StreamTerminal: true}},
	}}
	backend := &fakeBackend{result: ToolResult{OK: false, Error: "market unavailable"}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	svc.backend = backend
	input := traderInput(2)
	task := acceptTraderTask(t, svc, input)

	require.NoError(t, svc.RunTask(context.Background(), task.ID, 1, TaskRunConfig{
		Messages: input.Messages, ToolChoice: "auto",
	}))
	assert.Equal(t, 1, caller.callCount(), "a tool error must not buy another model request")
	payloads := terminalPayload(t, st, task.ID)
	require.Len(t, payloads, 1)
	assert.Equal(t, "tool_error", payloads[0]["reason"])
}

type waitingBackend struct{}

func (waitingBackend) ExecuteTool(ctx context.Context, _ TaskRole, _ ToolRequest) (ToolResult, error) {
	select {
	case <-ctx.Done():
		return ToolResult{}, ctx.Err()
	case <-time.After(300 * time.Millisecond):
		return ToolResult{}, errors.New("backend wait exceeded without deadline")
	}
}

func (waitingBackend) IssueCredential(context.Context, TaskRole, CredentialRequest) (Credential, error) {
	return Credential{}, errors.New("not used")
}

func (waitingBackend) ReturnEvent(context.Context, TaskRole, Event) error { return nil }

// AC-07: a slow backend tool wait consumes the same task deadline as model
// work. Once the deadline closes, no second model round is paid for.
func TestTraderRunTaskCountsBackendWaitAgainstDeadline(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &scriptedCaller{responses: []scriptedResponse{
		{resp: &mcp.LLMResponse{StreamTerminal: true, ToolCalls: []mcp.ToolCall{{
			ID: "call-wait", Type: "function",
			Function: mcp.ToolCallFunction{Name: "get_market_price", Arguments: `{"symbol":"BTCUSDT"}`},
		}}}},
		{resp: &mcp.LLMResponse{Content: "should-not-run", FinishReason: "stop", StreamTerminal: true}},
	}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller, Backend: waitingBackend{}})
	require.NoError(t, err)
	input := traderInput(3)
	digest, err := TraderTaskDigest(input)
	require.NoError(t, err)
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	task, err := svc.Accept(context.Background(), AcceptRequest{
		ProtocolVersion: ProtocolVersion, TaskID: TraderTaskID(input.TraderID, input.RunID, input.CycleNumber),
		Attempt: 1, Digest: digest, Role: RoleTrader, Input: raw,
		Budget: RoleTraderBudget(), Deadline: time.Now().Add(80 * time.Millisecond),
	})
	require.NoError(t, err)

	require.NoError(t, svc.RunTask(context.Background(), task.Task.ID, 1, TaskRunConfig{
		Messages: input.Messages, ToolChoice: "auto",
	}))
	assert.Equal(t, 1, caller.callCount(), "the waiting tool must consume the deadline before another round")
	got, err := st.GetTask(context.Background(), task.Task.ID)
	require.NoError(t, err)
	assert.Equal(t, TaskInterrupted, got.TerminalState)
	payloads := terminalPayload(t, st, task.Task.ID)
	require.Len(t, payloads, 1)
	assert.Equal(t, "deadline_exceeded", payloads[0]["reason"])
}

// AC-11: after a Harness restart, a completed model/tool step is replayed from
// durable state and only the next unproven model step is sent. Calling the
// same task again must not re-run the whole cycle.
func TestTraderTaskRunnerResumesOnlyProvenNextStepAfterRestart(t *testing.T) {
	path := tempDBPath(t)
	st, err := OpenStore(path)
	require.NoError(t, err)
	input := traderInput(6)
	firstCaller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{StreamTerminal: true, Usage: &mcp.UsageDetail{
			Present: true, PromptTokens: 80, CompletionTokens: 20, TotalTokens: 100,
		}, ToolCalls: []mcp.ToolCall{{
			ID: "call-proven", Type: "function",
			Function: mcp.ToolCallFunction{Name: "get_market_price", Arguments: `{"symbol":"BTCUSDT"}`},
		}}},
	}}}
	firstBackend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"price":1}`)}}
	firstSvc, err := NewService(ServiceConfig{Store: st, Caller: firstCaller})
	require.NoError(t, err)
	firstSvc.backend = firstBackend
	task := acceptTraderTask(t, firstSvc, input)
	require.NoError(t, firstSvc.appendRunEvent(context.Background(), task.ID, 1, EventStepStarted, map[string]any{
		"step_no": 1, "kind": string(StepNonStream),
	}))
	step, err := firstSvc.RunStep(context.Background(), StepRequest{
		TaskID: task.ID, Attempt: 1, StepNo: 1, Kind: StepNonStream,
		Request: &mcp.Request{Messages: input.Messages, ToolChoice: input.ToolChoice},
	})
	require.NoError(t, err)
	require.Len(t, step.Response.ToolCalls, 1)
	require.NoError(t, firstSvc.emitUsage(context.Background(), task.ID, 1, step.Response))
	_, _, err = firstSvc.ExecuteTool(context.Background(), ToolRequest{
		TaskID: task.ID, Attempt: 1, CallID: "call-proven", Name: "get_market_price",
		Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
	})
	require.NoError(t, err)
	require.Equal(t, 1, firstBackend.grants)
	require.NoError(t, st.Close())

	st2, err := OpenStore(path)
	require.NoError(t, err)
	defer st2.Close()
	secondCaller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{Content: "finished", FinishReason: "stop", StreamTerminal: true},
	}}}
	secondBackend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"wrong":"replayed"}`)}}
	secondSvc, err := NewService(ServiceConfig{Store: st2, Caller: secondCaller})
	require.NoError(t, err)
	secondSvc.backend = secondBackend

	require.NoError(t, NewTraderTaskRunner(secondSvc, st2, time.Hour).RunOnce(context.Background()))
	assert.Equal(t, 1, secondCaller.callCount(), "only the next unproven model step is sent")
	assert.Zero(t, secondBackend.grants, "a proven tool call is replayed, not executed again")
	progress, err := st2.GetTask(context.Background(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, TaskCompleted, progress.TerminalState)
	assert.Equal(t, 2, progress.RoundsUsed)
	assert.Equal(t, 2, eventTypeCount(t, st2, task.ID, EventStepStarted),
		"replaying a completed step must not add another step_started event")
	assert.Equal(t, 1, eventTypeCount(t, st2, task.ID, "usage"),
		"replaying a completed step must not charge or emit usage twice")
}
