package harness

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func gridRoleInput(cycle int) GridTaskInput {
	return GridTaskInput{
		Messages: []mcp.Message{
			mcp.NewSystemMessage("grid system"),
			mcp.NewUserMessage("analyze the grid"),
		},
		ToolChoice:   "auto",
		TraderID:     "grid-1",
		CycleKey:     "grid:grid-1:run:7:cycle:3",
		RunID:        7,
		CycleNumber:  cycle,
		ObjectDigest: "grid-object-digest",
		Evidence:     json.RawMessage(`{"selection":["gainers"]}`),
	}
}

func acceptGridTask(t *testing.T, svc *Service, input GridTaskInput) Task {
	t.Helper()
	digest, err := GridTaskDigest(input)
	require.NoError(t, err)
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	acc, err := svc.Accept(context.Background(), AcceptRequest{
		ProtocolVersion: ProtocolVersion,
		TaskID:          GridTaskID(input.TraderID, input.RunID, input.CycleNumber),
		Attempt:         1, Digest: digest, Role: RoleGrid, Input: raw,
		Budget: RoleGridBudget(), Deadline: time.Now().Add(time.Hour),
	})
	require.NoError(t, err)
	return acc.Task
}

func TestGridTaskIDAndDigestAreStablePerRunCycle(t *testing.T) {
	assert.Equal(t, "grid:grid-1:run:7:cycle:3", GridTaskID("grid-1", 7, 3))
	assert.NotEqual(t, GridTaskID("grid-1", 7, 3), GridTaskID("grid-1", 7, 4))
	assert.NotEqual(t, GridTaskID("grid-1", 7, 3), GridTaskID("grid-2", 7, 3))
	assert.Equal(t, RoleTraderBudget(), RoleGridBudget())

	input := gridRoleInput(3)
	first, err := GridTaskDigest(input)
	require.NoError(t, err)
	second, err := GridTaskDigest(input)
	require.NoError(t, err)
	assert.Equal(t, first, second)

	changed := input
	changed.Evidence = json.RawMessage(`{"selection":["losers"]}`)
	other, err := GridTaskDigest(changed)
	require.NoError(t, err)
	assert.NotEqual(t, first, other, "changed evidence must conflict instead of paying twice")
}

func TestGridTaskRunnerRunsRoleGridOnceWithBoundedBudget(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "harness.db"))
	require.NoError(t, err)
	defer st.Close()
	caller := &countingCaller{resp: &mcp.LLMResponse{
		Content:      `[{"symbol":"BTCUSDT","action":"wait"}]`,
		FinishReason: "stop",
		Usage:        &mcp.UsageDetail{Present: true, TotalTokens: 42},
	}}
	svc, err := NewService(ServiceConfig{
		Store: st, Caller: caller,
		BudgetPolicy: GridBudgetPolicy{Base: TraderBudgetPolicy{}},
	})
	require.NoError(t, err)
	task := acceptGridTask(t, svc, gridRoleInput(3))

	runner := NewGridTaskRunner(svc, st, time.Hour)
	require.NoError(t, runner.RunOnce(context.Background()))

	got, err := st.GetTask(context.Background(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, RoleGrid, got.Role)
	assert.Equal(t, TaskCompleted, got.TerminalState)
	assert.Equal(t, 1, got.UpstreamAccepts)
	assert.Equal(t, RoleGridBudget(), got.Budget)
	assert.NotEmpty(t, got.ConnectionID)
	assert.Equal(t, 1, caller.calls)
	require.NoError(t, runner.RunOnce(context.Background()))
	assert.Equal(t, 1, caller.calls, "a completed grid task is not run again")
}

func TestGridBudgetPolicyRejectsWidenedRoleBudget(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "harness.db"))
	require.NoError(t, err)
	defer st.Close()
	svc, err := NewService(ServiceConfig{
		Store: st, Caller: &countingCaller{},
		BudgetPolicy: GridBudgetPolicy{Base: TraderBudgetPolicy{}},
	})
	require.NoError(t, err)
	input := gridRoleInput(4)
	digest, err := GridTaskDigest(input)
	require.NoError(t, err)
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	wide := RoleGridBudget()
	wide.MaxRounds = 5
	_, err = svc.Accept(context.Background(), AcceptRequest{
		ProtocolVersion: ProtocolVersion,
		TaskID:          GridTaskID(input.TraderID, input.RunID, input.CycleNumber),
		Attempt:         1, Digest: digest, Role: RoleGrid, Input: raw,
		Budget: wide, Deadline: time.Now().Add(time.Hour),
	})
	require.ErrorIs(t, err, ErrBudgetMismatch)
	_, err = st.GetTask(context.Background(), GridTaskID(input.TraderID, input.RunID, input.CycleNumber))
	assert.ErrorIs(t, err, ErrTaskNotFound)
}

func TestGridTaskRunnerResumesOnlyProvenNextStepAfterRestart(t *testing.T) {
	path := tempDBPath(t)
	st, err := OpenStore(path)
	require.NoError(t, err)
	input := gridRoleInput(6)
	firstCaller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{
			StreamTerminal: true,
			Usage: &mcp.UsageDetail{
				Present: true, PromptTokens: 80, CompletionTokens: 20, TotalTokens: 100,
			},
			ToolCalls: []mcp.ToolCall{{
				ID: "grid-call-proven", Type: "function",
				Function: mcp.ToolCallFunction{Name: "get_market_reference", Arguments: `{"key":"gainers"}`},
			}},
		},
	}}}
	firstBackend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"key":"gainers"}`)}}
	firstSvc, err := NewService(ServiceConfig{Store: st, Caller: firstCaller})
	require.NoError(t, err)
	firstSvc.backend = firstBackend
	task := acceptGridTask(t, firstSvc, input)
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
		TaskID: task.ID, Attempt: 1, CallID: "grid-call-proven",
		Name: "get_market_reference", Params: json.RawMessage(`{"key":"gainers"}`),
	})
	require.NoError(t, err)
	require.Equal(t, 1, firstBackend.grants)
	require.NoError(t, st.Close())

	st2, err := OpenStore(path)
	require.NoError(t, err)
	defer st2.Close()
	secondCaller := &scriptedCaller{responses: []scriptedResponse{{
		resp: &mcp.LLMResponse{
			Content:      `[{"symbol":"BTCUSDT","action":"wait"}]`,
			FinishReason: "stop", StreamTerminal: true,
		},
	}}}
	secondBackend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"wrong":"replayed"}`)}}
	secondSvc, err := NewService(ServiceConfig{Store: st2, Caller: secondCaller})
	require.NoError(t, err)
	secondSvc.backend = secondBackend

	require.NoError(t, NewGridTaskRunner(secondSvc, st2, time.Hour).RunOnce(context.Background()))
	assert.Equal(t, 1, secondCaller.callCount(), "only the next unproven model step is sent")
	assert.Zero(t, secondBackend.grants, "a proven grid tool call is replayed, not executed again")
	progress, err := st2.GetTask(context.Background(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, TaskCompleted, progress.TerminalState)
	assert.Equal(t, 2, progress.RoundsUsed)
	assert.Equal(t, 1, eventTypeCount(t, st2, task.ID, "usage"))
}

func TestGridTaskRestartDoesNotResetBudget(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness.db")
	st, err := OpenStore(path)
	require.NoError(t, err)
	caller := &countingCaller{resp: &mcp.LLMResponse{
		Content:      `[{"symbol":"BTCUSDT","action":"wait"}]`,
		FinishReason: "stop",
		Usage:        &mcp.UsageDetail{Present: true, TotalTokens: 96000},
	}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	input := gridRoleInput(3)
	task := acceptGridTask(t, svc, input)
	_, err = svc.RunStep(context.Background(), StepRequest{
		TaskID: task.ID, Attempt: 1, StepNo: 1, Kind: StepNonStream,
		Request: &mcp.Request{Messages: input.Messages},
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
		TaskID: task.ID, Attempt: 1, StepNo: 2, Kind: StepNonStream,
		Request: &mcp.Request{Messages: input.Messages},
	})
	require.ErrorIs(t, err, ErrBudgetExhausted)
	assert.Zero(t, caller2.calls)
	after, err := st2.GetTask(context.Background(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, 96000, after.TokensUsed)
	assert.Equal(t, 1, after.RoundsUsed)
}

func TestGridRunTaskDeduplicatesSameRoundTools(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &scriptedCaller{responses: []scriptedResponse{
		{resp: &mcp.LLMResponse{StreamTerminal: true, ToolCalls: []mcp.ToolCall{
			{ID: "grid-call-a", Type: "function", Function: mcp.ToolCallFunction{
				Name: "get_market_reference", Arguments: `{"key":"gainers"}`,
			}},
			{ID: "grid-call-b", Type: "function", Function: mcp.ToolCallFunction{
				Name: "get_market_reference", Arguments: `{"key": "gainers"}`,
			}},
		}}},
		{resp: &mcp.LLMResponse{Content: `[{"symbol":"BTCUSDT","action":"wait"}]`, FinishReason: "stop", StreamTerminal: true}},
	}}
	backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"key":"gainers"}`)}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	svc.backend = backend
	input := gridRoleInput(1)
	task := acceptGridTask(t, svc, input)
	require.NoError(t, svc.RunTask(context.Background(), task.ID, 1, TaskRunConfig{
		Messages: input.Messages, ToolChoice: input.ToolChoice,
	}))
	assert.Equal(t, 1, backend.grants, "normalized duplicate read tools must share one result")
	assert.Equal(t, 2, caller.callCount())
}

func TestGridRunTaskToolErrorStopsBeforeAnotherModelRound(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &scriptedCaller{responses: []scriptedResponse{
		{resp: &mcp.LLMResponse{StreamTerminal: true, ToolCalls: []mcp.ToolCall{{
			ID: "grid-call-error", Type: "function",
			Function: mcp.ToolCallFunction{Name: "get_market_reference", Arguments: `{"key":"gainers"}`},
		}}}},
		{resp: &mcp.LLMResponse{Content: `[{"symbol":"BTCUSDT","action":"wait"}]`, FinishReason: "stop", StreamTerminal: true}},
	}}
	backend := &fakeBackend{result: ToolResult{OK: false, Error: "reference unavailable"}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	svc.backend = backend
	input := gridRoleInput(2)
	task := acceptGridTask(t, svc, input)
	require.NoError(t, svc.RunTask(context.Background(), task.ID, 1, TaskRunConfig{
		Messages: input.Messages, ToolChoice: input.ToolChoice,
	}))
	assert.Equal(t, 1, caller.callCount(), "a grid tool error must not buy another model request")
	payloads := terminalPayload(t, st, task.ID)
	require.Len(t, payloads, 1)
	assert.Equal(t, "tool_error", payloads[0]["reason"])
}
