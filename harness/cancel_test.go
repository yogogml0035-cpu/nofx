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

func TestCancelAfterInterruptedReportsMarkedSoTheBackendCanSeal(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	svc, err := NewService(ServiceConfig{Store: st, Caller: &countingCaller{}})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)
	committed, err := svc.CommitTerminal(ctx, "task-1", 1, TaskInterrupted)
	require.NoError(t, err)
	require.True(t, committed)

	result, err := svc.Cancel(ctx, CancelRequest{TaskID: "task-1", Attempt: 1})
	require.NoError(t, err)
	assert.True(t, result.Marked, "09 seals cancelled only when the harness reports the cancel effective")
	assert.Equal(t, TaskInterrupted, result.Status)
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

func TestRetryRechecksTaskStateAndBudgetBeforeNextCall(t *testing.T) {
	cases := []struct {
		name       string
		mark       func(t *testing.T, svc *Service, st *Store, caller *countingCaller, now *time.Time)
		wantErr    error
		wantStatus TaskStatus
		wantTokens int
	}{
		{
			name: "cancel",
			mark: func(t *testing.T, svc *Service, _ *Store, caller *countingCaller, _ *time.Time) {
				caller.onCall = func() {
					_, err := svc.Cancel(context.Background(), CancelRequest{TaskID: "task-1", Attempt: 1})
					require.NoError(t, err)
				}
			},
			wantErr:    ErrActionNotExecutable,
			wantStatus: TaskAccepted,
		},
		{
			name: "clear",
			mark: func(t *testing.T, svc *Service, _ *Store, caller *countingCaller, _ *time.Time) {
				caller.onCall = func() {
					_, err := svc.Clear(context.Background(), CancelRequest{TaskID: "task-1", Attempt: 1})
					require.NoError(t, err)
				}
			},
			wantErr:    ErrActionNotExecutable,
			wantStatus: TaskCleared,
		},
		{
			name: "deadline",
			mark: func(_ *testing.T, _ *Service, _ *Store, caller *countingCaller, now *time.Time) {
				caller.onCall = func() { *now = now.Add(2 * time.Hour) }
			},
			wantErr:    ErrActionNotExecutable,
			wantStatus: TaskInterrupted,
		},
		{
			name: "budget",
			mark: func(t *testing.T, _ *Service, st *Store, caller *countingCaller, _ *time.Time) {
				caller.onCall = func() {
					require.NoError(t, st.UpdateTaskProgress(
						context.Background(), "task-1", 1, 0, 0, 96000, TaskRunning))
				}
			},
			wantErr:    ErrBudgetExhausted,
			wantStatus: TaskInterrupted,
			wantTokens: 96000,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := OpenStore(tempDBPath(t))
			require.NoError(t, err)
			defer st.Close()
			now := time.Now()
			svc, err := NewService(ServiceConfig{
				Store: st, MaxStepAttempts: 2, Clock: func() time.Time { return now },
			})
			require.NoError(t, err)
			ctx := context.Background()
			_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
			require.NoError(t, err)

			caller := &countingCaller{err: dialFailure()}
			tc.mark(t, svc, st, caller, &now)
			svc.caller = caller

			_, err = svc.RunStep(ctx, StepRequest{
				TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
				Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
			})
			assert.Equal(t, 1, caller.calls, "the retry must stop before a second upstream call")
			require.ErrorIs(t, err, tc.wantErr)

			step, err := st.GetStep(ctx, "task-1", 1, 1)
			require.NoError(t, err)
			assert.Equal(t, StepFailed, step.State)
			task, err := st.GetTask(ctx, "task-1")
			require.NoError(t, err)
			assert.Equal(t, tc.wantStatus, task.Status)
			assert.Equal(t, tc.wantTokens, task.TokensUsed)
		})
	}
}
