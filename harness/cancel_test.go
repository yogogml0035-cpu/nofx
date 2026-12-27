package harness

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func TestCancelMarksFirstTerminalCommitsOnceAndActionsNeverExecute(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &countingCaller{}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	result, err := svc.Cancel(ctx, CancelRequest{TaskID: "task-1", Attempt: 1})
	require.NoError(t, err)
	assert.True(t, result.Marked, "the first cancel must mark the task")
	task, err := st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.True(t, task.CancelRequested)
	assert.Equal(t, TaskAccepted, task.Status, "cancel marks first; terminal commit is separate")

	_, err = svc.RunStep(ctx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
	})
	require.ErrorIs(t, err, ErrActionNotExecutable)
	assert.Zero(t, caller.calls, "a cancelled action must not reach upstream")

	committed, err := svc.CommitTerminal(ctx, "task-1", 1, TaskCompleted)
	require.NoError(t, err)
	assert.True(t, committed)
	committed, err = svc.CommitTerminal(ctx, "task-1", 1, TaskFailed)
	require.NoError(t, err)
	assert.False(t, committed, "terminal state must commit exactly once")

	task, err = st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskCompleted, task.TerminalState)
	assert.Equal(t, TaskCompleted, task.Status)
	_, err = svc.RunStep(ctx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 2, Kind: StepNormal,
		Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
	})
	require.ErrorIs(t, err, ErrActionNotExecutable)
	assert.Zero(t, caller.calls)
}

func TestClearExpiredAndUnauthorizedActionsNeverExecute(t *testing.T) {
	now := time.Now()
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &countingCaller{}
	svc, err := NewService(ServiceConfig{
		Store: st, Caller: caller, Clock: func() time.Time { return now },
		AllowedRoles: map[TaskRole]bool{RoleTrader: true},
	})
	require.NoError(t, err)
	ctx := context.Background()
	step := func(taskID string) StepRequest {
		return StepRequest{
			TaskID: taskID, Attempt: 1, StepNo: 1, Kind: StepNormal,
			Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
		}
	}

	_, err = svc.Accept(ctx, acceptRequest("task-clear", "digest-clear"))
	require.NoError(t, err)
	cleared, err := svc.Clear(ctx, CancelRequest{TaskID: "task-clear", Attempt: 1})
	require.NoError(t, err)
	assert.True(t, cleared.Marked)
	_, err = svc.RunStep(ctx, step("task-clear"))
	require.ErrorIs(t, err, ErrActionNotExecutable)
	assert.Zero(t, caller.calls)

	unauthorized := acceptRequest("task-unauth", "digest-unauth")
	unauthorized.Role = RoleAssistant
	_, err = svc.Accept(ctx, unauthorized)
	require.ErrorIs(t, err, ErrUnauthorizedRole)
	_, _, err = st.AcceptTask(ctx, Task{
		ID: "task-seeded", Attempt: 1, Digest: "digest-seeded", Role: RoleAssistant,
		Input: json.RawMessage(`{}`), Budget: testBudget(), Deadline: now.Add(time.Hour),
		Status: TaskAccepted, CreatedAt: now, UpdatedAt: now,
	})
	require.NoError(t, err)
	_, err = svc.RunStep(ctx, step("task-seeded"))
	require.ErrorIs(t, err, ErrActionNotExecutable)
	assert.Zero(t, caller.calls)

	_, err = svc.Accept(ctx, acceptRequest("task-expired", "digest-expired"))
	require.NoError(t, err)
	now = now.Add(2 * time.Hour)
	_, err = svc.RunStep(ctx, step("task-expired"))
	require.ErrorIs(t, err, ErrActionNotExecutable)
	assert.Zero(t, caller.calls)
}

func TestCancelAndClearAreNoOpsAfterFailure(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &sequencedCaller{results: []callResult{{err: dialFailure()}}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller, MaxStepAttempts: 1})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)
	_, err = svc.RunStep(ctx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
	})
	require.Error(t, err)
	task, err := st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	require.Equal(t, TaskFailed, task.Status)

	cancel, err := svc.Cancel(ctx, CancelRequest{TaskID: "task-1", Attempt: 1})
	require.NoError(t, err)
	assert.False(t, cancel.Marked, "a failed task must not be marked cancelled")
	clear, err := svc.Clear(ctx, CancelRequest{TaskID: "task-1", Attempt: 1})
	require.NoError(t, err)
	assert.False(t, clear.Marked, "a failed task must not be marked cleared")

	events, err := svc.PendingEvents(ctx, "task-1", 1, 0)
	require.NoError(t, err)
	for _, event := range events {
		assert.NotEqual(t, EventCancelRequested, event.Type)
		assert.NotEqual(t, EventCleared, event.Type)
	}

	committed, err := svc.CommitTerminal(ctx, "task-1", 1, TaskFailed)
	require.NoError(t, err)
	assert.True(t, committed)
	committed, err = svc.CommitTerminal(ctx, "task-1", 1, TaskCancelled)
	require.NoError(t, err)
	assert.False(t, committed, "terminal state must commit exactly once")
	task, err = st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskFailed, task.TerminalState)
}
