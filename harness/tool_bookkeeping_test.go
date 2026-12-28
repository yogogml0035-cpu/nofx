package harness

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cancelOnExecuteBackend struct {
	cancel context.CancelFunc
}

func (b *cancelOnExecuteBackend) ExecuteTool(context.Context, TaskRole, ToolRequest) (ToolResult, error) {
	b.cancel()
	return ToolResult{}, errors.New("backend went away mid-call")
}

func (b *cancelOnExecuteBackend) IssueCredential(context.Context, TaskRole, CredentialRequest) (Credential, error) {
	return Credential{}, errors.New("not used")
}

func (b *cancelOnExecuteBackend) ReturnEvent(context.Context, TaskRole, Event) error { return nil }

// AC-04/AC-11: a caller cancelled while the backend executes a tool must still
// leave the durable tool state and the task progress behind. The bookkeeping
// must not reuse the cancelled request context.
func TestExecuteToolCancelledInFlightPersistsUnknownResult(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()

	bg := context.Background()
	callerCtx, cancel := context.WithCancel(bg)
	defer cancel()

	backend := &cancelOnExecuteBackend{cancel: cancel}
	svc, err := NewService(ServiceConfig{Store: st, Backend: backend})
	require.NoError(t, err)
	_, err = svc.Accept(bg, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	_, _, err = svc.ExecuteTool(callerCtx, ToolRequest{
		TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "get_market_price",
		Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
	})
	require.Error(t, err)

	call, err := st.GetToolCall(bg, "task-1", 1, "call-1")
	require.NoError(t, err)
	assert.Equal(t, ToolCallUnknown, call.State)

	task, err := st.GetTask(bg, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskInterrupted, task.Status)

	assert.Len(t, eventPayloads(t, st, EventToolResult), 1)
}
