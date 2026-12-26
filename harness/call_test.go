package harness

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

type countingCaller struct {
	accepts int
	calls   int
	err     error
	resp    *mcp.LLMResponse
	onCall  func()
}

func (c *countingCaller) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	c.calls++
	c.accepts++
	if c.onCall != nil {
		c.onCall()
	}
	if c.err != nil {
		return nil, c.err
	}
	if c.resp != nil {
		return c.resp, nil
	}
	return &mcp.LLMResponse{Content: "ok", FinishReason: "stop"}, nil
}

func TestStepMarkerPrecedesUpstreamAndUnknownAcceptanceNeverRedoesPaidCall(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness.db")
	st, err := OpenStore(path)
	require.NoError(t, err)
	caller := &countingCaller{err: &CallError{Err: errors.New("response lost after accept"), Unknown: true}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	caller.onCall = func() {
		step, err := st.GetStep(ctx, "task-1", 1, 1)
		require.NoError(t, err)
		require.Equal(t, StepDispatching, step.State, "marker must be durable before the upstream call")
		require.False(t, step.MarkerAt.IsZero())
	}

	_, err = svc.RunStep(ctx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
	})
	require.ErrorIs(t, err, ErrAcceptanceUnknown)
	assert.Equal(t, 1, caller.accepts)

	// A retry after unknown acceptance must not call upstream again.
	_, err = svc.RunStep(ctx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
	})
	require.ErrorIs(t, err, ErrAcceptanceUnknown)
	assert.Equal(t, 1, caller.accepts)

	// Restart: the marker survives and still forbids the paid redo.
	require.NoError(t, st.Close())
	st2, err := OpenStore(path)
	require.NoError(t, err)
	defer st2.Close()
	caller2 := &countingCaller{err: &CallError{Err: errors.New("response lost after accept"), Unknown: true}}
	svc2, err := NewService(ServiceConfig{Store: st2, Caller: caller2})
	require.NoError(t, err)
	_, err = svc2.RunStep(ctx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
	})
	require.ErrorIs(t, err, ErrAcceptanceUnknown)
	assert.Equal(t, 0, caller2.accepts, "restart must not redo a paid call with unknown acceptance")

	task, err := st2.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskInterrupted, task.Status)
	step, err := st2.GetStep(ctx, "task-1", 1, 1)
	require.NoError(t, err)
	assert.Equal(t, StepUnknown, step.State)
	assert.Equal(t, 1, step.Attempts)
}
