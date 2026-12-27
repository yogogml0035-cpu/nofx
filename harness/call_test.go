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

type callResult struct {
	resp *mcp.LLMResponse
	err  error
}

type sequencedCaller struct {
	calls   int
	results []callResult
}

func (c *sequencedCaller) CallWithRequestFull(*mcp.Request) (*mcp.LLMResponse, error) {
	i := c.calls
	c.calls++
	if i >= len(c.results) {
		return &mcp.LLMResponse{Content: "fallthrough"}, nil
	}
	return c.results[i].resp, c.results[i].err
}

func dialFailure() error {
	return &CallError{Err: errors.New("dial tcp: connection refused"), Accepted: false}
}

func TestNotAcceptedStepRetryIsBoundedByConfiguredAttempts(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &sequencedCaller{results: []callResult{
		{err: dialFailure()},
		{resp: &mcp.LLMResponse{Content: "ok", FinishReason: "stop"}},
	}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller, MaxStepAttempts: 2})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	result, err := svc.RunStep(ctx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, caller.calls, "one proven-not-accepted retry is allowed")
	assert.Equal(t, StepCompleted, result.Step.State)
	assert.Equal(t, 2, result.Step.Attempts)

	events, err := svc.PendingEvents(ctx, "task-1", 1, 0)
	require.NoError(t, err)
	var sawRetry, sawCompleted bool
	for _, event := range events {
		switch event.Type {
		case EventStepRetry:
			sawRetry = true
		case EventStepCompleted:
			sawCompleted = true
		}
	}
	assert.True(t, sawRetry, "the retry decision must be durable")
	assert.True(t, sawCompleted)

	task, err := st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskRunning, task.Status)
	assert.Equal(t, 1, task.RoundsUsed)
}

func TestNotAcceptedStepRetryStopsAtConfiguredAttempts(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &sequencedCaller{results: []callResult{
		{err: dialFailure()}, {err: dialFailure()}, {err: dialFailure()},
	}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller, MaxStepAttempts: 2})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	_, err = svc.RunStep(ctx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("analyze")}},
	})
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrAcceptanceUnknown, "a proven-not-accepted failure must not be reported as unknown")
	assert.Equal(t, 2, caller.calls, "the retry must stop at the configured attempts")

	step, err := st.GetStep(ctx, "task-1", 1, 1)
	require.NoError(t, err)
	assert.Equal(t, StepFailed, step.State)
	assert.Equal(t, 2, step.Attempts)
	task, err := st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskFailed, task.Status)
}

func TestNotAcceptedStepRetryIsDisabledAtOneAttempt(t *testing.T) {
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
	assert.Equal(t, 1, caller.calls, "a single-attempt configuration must not retry")
	step, err := st.GetStep(ctx, "task-1", 1, 1)
	require.NoError(t, err)
	assert.Equal(t, StepFailed, step.State)
}

func TestStepWithChangedRequestConflictsInsteadOfReplaying(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &countingCaller{resp: &mcp.LLMResponse{Content: "first", FinishReason: "stop"}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	first, err := svc.RunStep(ctx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("first request")}},
	})
	require.NoError(t, err)
	assert.Equal(t, "first", first.Response.Content)

	caller.resp = &mcp.LLMResponse{Content: "second", FinishReason: "stop"}
	_, err = svc.RunStep(ctx, StepRequest{
		TaskID: "task-1", Attempt: 1, StepNo: 1, Kind: StepNormal,
		Request: &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("changed request")}},
	})
	require.ErrorIs(t, err, ErrStepConflict)
	assert.Equal(t, 1, caller.calls, "a changed request must not reach upstream")

	step, err := st.GetStep(ctx, "task-1", 1, 1)
	require.NoError(t, err)
	assert.Equal(t, StepCompleted, step.State)
	require.NotNil(t, step.Result)
	assert.Equal(t, "first", step.Result.Content, "the proven step result must not be overwritten")
}
