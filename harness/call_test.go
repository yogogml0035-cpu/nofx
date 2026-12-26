package harness

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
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

type kindCountingCaller struct {
	accepts map[StepKind]int
	calls   int
}

func requestStepKind(req *mcp.Request) StepKind {
	for _, msg := range req.Messages {
		switch {
		case strings.Contains(msg.Content, "step-normal"):
			return StepNormal
		case strings.Contains(msg.Content, "step-stream"):
			return StepStream
		case strings.Contains(msg.Content, "step-non_stream"):
			return StepNonStream
		case strings.Contains(msg.Content, "step-repair"):
			return StepRepair
		}
	}
	return StepNormal
}

func (c *kindCountingCaller) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	c.calls++
	c.accepts[requestStepKind(req)]++
	return nil, &CallError{Err: errors.New("response lost after accept"), Unknown: true}
}

func (c *kindCountingCaller) CallWithRequestStreamFull(ctx context.Context, req *mcp.Request, onChunk func(string)) (*mcp.LLMResponse, error) {
	return c.CallWithRequestFull(req)
}

func TestEachStepKindAcceptsAtMostApprovedCount(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "harness.db"))
	require.NoError(t, err)
	defer st.Close()
	caller := &kindCountingCaller{accepts: map[StepKind]int{}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	kinds := []StepKind{StepNormal, StepStream, StepNonStream, StepRepair}
	run := func(stepNo int, kind StepKind) error {
		_, err := svc.RunStep(ctx, StepRequest{
			TaskID: "task-1", Attempt: 1, StepNo: stepNo, Kind: kind,
			Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("step-" + string(kind))}},
		})
		return err
	}
	for i, kind := range kinds {
		require.ErrorIs(t, run(i+1, kind), ErrAcceptanceUnknown)
	}
	for _, kind := range kinds {
		assert.Equal(t, 1, caller.accepts[kind], "step %s must have at most one accepted upstream call", kind)
	}
	assert.Equal(t, 4, caller.calls)

	// Retrying each step must not add accepts.
	for i, kind := range kinds {
		require.ErrorIs(t, run(i+1, kind), ErrAcceptanceUnknown)
	}
	for _, kind := range kinds {
		assert.Equal(t, 1, caller.accepts[kind], "step %s must not be re-sent", kind)
	}
	assert.Equal(t, 4, caller.calls)
}
