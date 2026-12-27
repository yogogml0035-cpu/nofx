package harness

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

type fakeBackend struct {
	grants   int
	requests []ToolRequest
	result   ToolResult
	err      error
}

func (b *fakeBackend) ExecuteTool(_ context.Context, _ TaskRole, req ToolRequest) (ToolResult, error) {
	b.grants++
	b.requests = append(b.requests, req)
	return b.result, b.err
}

func (b *fakeBackend) IssueCredential(context.Context, TaskRole, CredentialRequest) (Credential, error) {
	return Credential{}, errors.New("not used")
}

func (b *fakeBackend) ReturnEvent(context.Context, TaskRole, Event) error { return nil }

func TestSameToolCallIDReturnsProvenResultWithoutSecondGrant(t *testing.T) {
	svc, _ := newTestService(t)
	backend := &fakeBackend{result: ToolResult{CallID: "call-1", OK: true, Payload: json.RawMessage(`{"positions":[]}`)}}
	svc.backend = backend
	ctx := context.Background()
	_, err := svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)

	req := ToolRequest{
		TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "get_positions",
		Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
	}
	first, replay, err := svc.ExecuteTool(ctx, req)
	require.NoError(t, err)
	assert.False(t, replay)
	assert.True(t, first.OK)
	assert.Equal(t, 1, backend.grants)

	second, replay, err := svc.ExecuteTool(ctx, req)
	require.NoError(t, err)
	assert.True(t, replay, "the same call ID must return the proven result")
	assert.Equal(t, first.Payload, second.Payload)
	assert.Equal(t, 1, backend.grants, "no second write grant")

	changed := req
	changed.Params = json.RawMessage(`{"symbol":"ETHUSDT"}`)
	_, _, err = svc.ExecuteTool(ctx, changed)
	require.ErrorIs(t, err, ErrToolCallConflict)
	assert.Equal(t, 1, backend.grants)
}

func TestToolCallCacheIsScopedByTask(t *testing.T) {
	svc, _ := newTestService(t)
	backend := &fakeBackend{result: ToolResult{CallID: "call-1", OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
	svc.backend = backend
	ctx := context.Background()
	for _, id := range []string{"task-a", "task-b"} {
		_, err := svc.Accept(ctx, acceptRequest(id, "digest-"+id))
		require.NoError(t, err)
	}
	for _, id := range []string{"task-a", "task-b"} {
		_, replay, err := svc.ExecuteTool(ctx, ToolRequest{
			TaskID: id, Attempt: 1, CallID: "call-1", Name: "get_positions",
			Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
		})
		require.NoError(t, err)
		assert.False(t, replay)
	}
	assert.Equal(t, 2, backend.grants, "two tasks must not share a tool grant")
}

func TestToolCallTransportLossNeverGrantsTwice(t *testing.T) {
	svc, _ := newTestService(t)
	backend := &fakeBackend{err: errors.New("response lost after grant")}
	svc.backend = backend
	ctx := context.Background()
	_, err := svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)
	req := ToolRequest{TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "write", Params: json.RawMessage(`{}`)}
	_, _, err = svc.ExecuteTool(ctx, req)
	require.ErrorIs(t, err, ErrAcceptanceUnknown)
	assert.Equal(t, 1, backend.grants)
	_, _, err = svc.ExecuteTool(ctx, req)
	require.ErrorIs(t, err, ErrAcceptanceUnknown)
	assert.Equal(t, 1, backend.grants, "an unknown grant must not be issued twice")
}

func TestToolCallWithCredentialParamsIsRejectedBeforeGrant(t *testing.T) {
	svc, _ := newTestService(t)
	backend := &fakeBackend{}
	svc.backend = backend
	ctx := context.Background()
	_, err := svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)
	_, _, err = svc.ExecuteTool(ctx, ToolRequest{
		TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "update_exchange",
		Params: json.RawMessage(`{"api_key":"abcd efgh"}`),
	})
	var detected *CredentialDetectedError
	require.ErrorAs(t, err, &detected)
	assert.Zero(t, backend.grants)
}

func TestToolCallBudgetIsCharged(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	backend := &fakeBackend{result: ToolResult{CallID: "call-1", OK: true}}
	svc, err := NewService(ServiceConfig{Store: st, Backend: backend})
	require.NoError(t, err)
	ctx := context.Background()
	req := acceptRequest("task-1", "digest-a")
	req.Budget = Budget{MaxRounds: 4, MaxToolCalls: 1, MaxTotalTokens: 96000, WallTimeout: time.Hour}
	_, err = svc.Accept(ctx, req)
	require.NoError(t, err)
	toolReq := ToolRequest{TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "get", Params: json.RawMessage(`{}`)}
	_, _, err = svc.ExecuteTool(ctx, toolReq)
	require.NoError(t, err)
	toolReq.CallID = "call-2"
	_, _, err = svc.ExecuteTool(ctx, toolReq)
	require.ErrorIs(t, err, ErrBudgetExhausted)
	assert.Equal(t, 1, backend.grants)
}

var _ = mcp.NewUserMessage
