package harness

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func TestRunStepCancelledInFlightPersistsStepUnknown(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{name: "unknown", err: &CallError{Err: errors.New("response lost after accept"), Unknown: true}},
		{name: "accepted", err: &CallError{Err: errors.New("accepted then stream dropped"), Accepted: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := OpenStore(tempDBPath(t))
			require.NoError(t, err)
			defer st.Close()

			bg := context.Background()
			callerCtx, cancel := context.WithCancel(bg)
			defer cancel()

			caller := &countingCaller{err: tc.err, onCall: cancel}
			svc, err := NewService(ServiceConfig{Store: st, Caller: caller, MaxStepAttempts: 2})
			require.NoError(t, err)
			_, err = svc.Accept(bg, acceptRequest("task-1", "digest-a"))
			require.NoError(t, err)

			_, err = svc.RunStep(callerCtx, StepRequest{
				TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
				Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
			})
			require.ErrorIs(t, err, ErrAcceptanceUnknown)
			assert.Equal(t, 1, caller.calls)

			step, err := st.GetStep(bg, "task-1", 1, 1)
			require.NoError(t, err)
			assert.Equal(t, StepUnknown, step.State)
			assert.Equal(t, 1, step.Attempts)

			task, err := st.GetTask(bg, "task-1")
			require.NoError(t, err)
			assert.Equal(t, TaskInterrupted, task.Status)

			assert.Len(t, eventPayloads(t, st, EventStepUnknown), 1)
		})
	}
}

func TestRunStepCancelledInFlightPersistsStepFailed(t *testing.T) {
	cases := []struct {
		name         string
		maxAttempts  int
		callErr      error
		resp         *mcp.LLMResponse
		wantErrIs    error
		wantCredErr  bool
		wantTaskStat TaskStatus
		wantNotAcc   bool
	}{
		{
			name:        "before_retry",
			maxAttempts: 2,
			callErr:     dialFailure(),
			wantErrIs:   context.Canceled,
			wantNotAcc:  true,
		},
		{
			name:         "retry_budget_exhausted",
			maxAttempts:  1,
			callErr:      dialFailure(),
			wantTaskStat: TaskFailed,
		},
		{
			name:         "credential_detected",
			maxAttempts:  2,
			resp:         &mcp.LLMResponse{Content: "api_key: abcdefghijklmnop", FinishReason: "stop"},
			wantCredErr:  true,
			wantTaskStat: TaskFailed,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, err := OpenStore(tempDBPath(t))
			require.NoError(t, err)
			defer st.Close()

			bg := context.Background()
			callerCtx, cancel := context.WithCancel(bg)
			defer cancel()

			caller := &countingCaller{err: tc.callErr, resp: tc.resp, onCall: cancel}
			svc, err := NewService(ServiceConfig{Store: st, Caller: caller, MaxStepAttempts: tc.maxAttempts})
			require.NoError(t, err)
			_, err = svc.Accept(bg, acceptRequest("task-1", "digest-a"))
			require.NoError(t, err)

			_, err = svc.RunStep(callerCtx, StepRequest{
				TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
				Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
			})
			assert.Equal(t, 1, caller.calls)
			if tc.wantErrIs != nil {
				require.ErrorIs(t, err, tc.wantErrIs)
			} else if tc.wantCredErr {
				var credErr *CredentialDetectedError
				require.ErrorAs(t, err, &credErr)
			} else {
				require.Error(t, err)
			}

			step, err := st.GetStep(bg, "task-1", 1, 1)
			require.NoError(t, err)
			assert.Equal(t, StepFailed, step.State)
			assert.Equal(t, 1, step.Attempts)
			assert.Equal(t, tc.wantNotAcc, step.NotAccepted)
			if tc.wantCredErr {
				assert.Nil(t, step.Result)
				assert.Equal(t, credentialDetectedMarker, step.ErrorText)
			}

			if tc.wantTaskStat != "" {
				task, err := st.GetTask(bg, "task-1")
				require.NoError(t, err)
				assert.Equal(t, tc.wantTaskStat, task.Status)
			}

			assert.Len(t, eventPayloads(t, st, EventStepFailed), 1)
		})
	}
}

func TestRunStepCancelledInFlightPersistsStepCompleted(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()

	bg := context.Background()
	callerCtx, cancel := context.WithCancel(bg)
	defer cancel()

	caller := &countingCaller{
		resp:   &mcp.LLMResponse{Content: "done", FinishReason: "stop", Usage: &mcp.UsageDetail{Present: true, TotalTokens: 42}},
		onCall: cancel,
	}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	_, err = svc.Accept(bg, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	res, err := svc.RunStep(callerCtx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
	})
	require.NoError(t, err)
	require.NotNil(t, res.Response)

	step, err := st.GetStep(bg, "task-1", 1, 1)
	require.NoError(t, err)
	assert.Equal(t, StepCompleted, step.State)
	assert.Equal(t, 1, step.Attempts)

	task, err := st.GetTask(bg, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskRunning, task.Status)
	assert.Equal(t, 1, task.RoundsUsed)
	assert.Equal(t, 42, task.TokensUsed)

	assert.Len(t, eventPayloads(t, st, EventStepCompleted), 1)
}

func TestStopBeforeRetryWithCancelledCtxPreservesLatestProgressAndStatus(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()

	bg := context.Background()
	svc, err := NewService(ServiceConfig{Store: st})
	require.NoError(t, err)
	acc, err := svc.Accept(bg, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	step, _, err := st.BeginStep(bg, Step{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal, RequestDigest: "digest-req",
	})
	require.NoError(t, err)
	require.NoError(t, st.UpdateTaskProgress(bg, "task-1", 1, 0, 0, 96000, TaskRunning))

	callerCtx, cancel := context.WithCancel(bg)
	cancel()

	_, err = svc.stopBeforeRetry(callerCtx, acc.Task, step, dialFailure(), TaskInterrupted, ErrBudgetExhausted)
	require.ErrorIs(t, err, ErrBudgetExhausted)

	gotStep, err := st.GetStep(bg, "task-1", 1, 1)
	require.NoError(t, err)
	assert.Equal(t, StepFailed, gotStep.State)
	assert.True(t, gotStep.NotAccepted)

	task, err := st.GetTask(bg, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskInterrupted, task.Status)
	assert.Equal(t, 96000, task.TokensUsed)

	assert.Len(t, eventPayloads(t, st, EventStepFailed), 1)
}
