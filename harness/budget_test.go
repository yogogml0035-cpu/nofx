package harness

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func TestBudgetUsedVerbatimMismatchRejectedAndNotResetOnRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness.db")
	st, err := OpenStore(path)
	require.NoError(t, err)

	policy := ExactBudgetPolicy{ByRole: map[TaskRole]Budget{
		RoleTrader: {MaxRounds: 4, MaxToolCalls: 1, MaxTotalTokens: 100, WallTimeout: time.Hour},
	}}
	caller := &countingCaller{resp: &mcp.LLMResponse{
		Content: "ok", FinishReason: "stop",
		Usage: &mcp.UsageDetail{Present: true, TotalTokens: 60},
	}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller, BudgetPolicy: policy})
	require.NoError(t, err)
	ctx := context.Background()

	bad := acceptRequest("task-bad", "digest-bad")
	bad.Budget = Budget{MaxRounds: 4, MaxToolCalls: 1, MaxTotalTokens: 200, WallTimeout: time.Hour}
	_, err = svc.Accept(ctx, bad)
	require.ErrorIs(t, err, ErrBudgetMismatch)
	_, err = st.GetTask(ctx, "task-bad")
	require.ErrorIs(t, err, ErrTaskNotFound, "a rejected budget must not create a task")

	good := acceptRequest("task-1", "digest-a")
	good.Budget = policy.ByRole[RoleTrader]
	_, err = svc.Accept(ctx, good)
	require.NoError(t, err)

	step := func(stepNo int) StepRequest {
		return StepRequest{
			TaskID: "task-1", Attempt: 1, StepNo: stepNo, Kind: StepNormal,
			Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
		}
	}
	_, err = svc.RunStep(ctx, step(1))
	require.NoError(t, err)
	caller.resp = &mcp.LLMResponse{
		Content: "ok", FinishReason: "stop",
		Usage: &mcp.UsageDetail{Present: true, TotalTokens: 50},
	}
	_, err = svc.RunStep(ctx, step(2))
	require.NoError(t, err)

	_, err = svc.RunStep(ctx, step(3))
	require.ErrorIs(t, err, ErrBudgetExhausted)
	var budgetErr *BudgetError
	require.ErrorAs(t, err, &budgetErr)
	assert.Equal(t, "max_total_tokens", budgetErr.Reason)
	assert.Equal(t, 2, caller.calls, "the rejected step must not reach upstream")

	// Restart: persisted usage is charged again, not reset.
	require.NoError(t, st.Close())
	st2, err := OpenStore(path)
	require.NoError(t, err)
	defer st2.Close()
	caller2 := &countingCaller{resp: &mcp.LLMResponse{
		Content: "ok", FinishReason: "stop",
		Usage: &mcp.UsageDetail{Present: true, TotalTokens: 50},
	}}
	svc2, err := NewService(ServiceConfig{Store: st2, Caller: caller2, BudgetPolicy: policy})
	require.NoError(t, err)
	_, err = svc2.RunStep(ctx, step(3))
	require.ErrorIs(t, err, ErrBudgetExhausted)
	require.ErrorAs(t, err, &budgetErr)
	assert.Equal(t, "max_total_tokens", budgetErr.Reason)
	assert.Zero(t, caller2.calls, "restart must not reset the consumed budget")

	task, err := st2.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, 2, task.RoundsUsed)
	assert.Equal(t, 110, task.TokensUsed)
	assert.Equal(t, policy.ByRole[RoleTrader], task.Budget, "the accepted budget is used verbatim")
}

func TestBudgetValidationRejectsIncompleteBudget(t *testing.T) {
	err := Budget{}.ValidateForTask()
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrBudgetExhausted))
}
