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
