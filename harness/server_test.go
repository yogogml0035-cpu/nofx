package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func acceptEnvelope(taskID string) Envelope {
	payload, _ := json.Marshal(acceptRequest(taskID, "digest-"+taskID))
	return Envelope{
		Version: ProtocolVersion, Type: MsgTaskAccept, TaskID: taskID, Attempt: 1,
		From: ServiceBackend, To: ServiceHarness, Role: RoleTrader,
		Timestamp: time.Now().UTC(), Payload: payload,
	}
}

func postEnvelope(handler http.Handler, env Envelope) *httptest.ResponseRecorder {
	body, _ := json.Marshal(env)
	req := httptest.NewRequest(http.MethodPost, "/harness/v1/tasks/accept", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestServerRejectsWrongRoleDirectionUnauthenticatedAndSpoofedIdentity(t *testing.T) {
	svc, _ := newTestService(t)
	srv := NewServer(svc, ServerOptions{Identity: func(*http.Request) (Identity, error) {
		return Identity{Service: ServiceBackend}, nil
	}})
	handler := srv.Handler()

	rec := postEnvelope(handler, acceptEnvelope("task-ok"))
	require.Equal(t, http.StatusOK, rec.Code, "a valid backend frame is accepted")

	wrongRole := acceptEnvelope("task-role")
	wrongRole.Role = "admin"
	rec = postEnvelope(handler, wrongRole)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "an unknown role must be rejected")

	wrongDirection := acceptEnvelope("task-direction")
	wrongDirection.From = ServiceBackend
	wrongDirection.To = ServiceBackend
	rec = postEnvelope(handler, wrongDirection)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "a harness-to-backend frame must not enter the accept route")

	spoofed := acceptEnvelope("task-spoof")
	spoofed.From = ServiceHarness
	spoofed.To = ServiceBackend
	rec = postEnvelope(handler, spoofed)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "a backend certificate cannot claim to be the harness")

	unauthenticated := NewServer(svc, ServerOptions{Identity: func(*http.Request) (Identity, error) {
		return Identity{}, ErrUnauthenticated
	}})
	rec = postEnvelope(unauthenticated.Handler(), acceptEnvelope("task-noauth"))
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "a request without a verified peer must be rejected")
}

func TestTaskStepCacheIsScopedByTaskID(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &countingCaller{}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	ctx := context.Background()
	for _, id := range []string{"task-a", "task-b"} {
		_, err := svc.Accept(ctx, acceptRequest(id, "same-digest"))
		require.NoError(t, err)
	}
	req := &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("same request")}}
	for _, id := range []string{"task-a", "task-b"} {
		_, err := svc.RunStep(ctx, StepRequest{TaskID: id, Attempt: 1, StepNo: 1, Kind: StepNormal, Request: req})
		require.NoError(t, err)
	}
	stepA, err := st.GetStep(ctx, "task-a", 1, 1)
	require.NoError(t, err)
	stepB, err := st.GetStep(ctx, "task-b", 1, 1)
	require.NoError(t, err)
	assert.Equal(t, StepCompleted, stepA.State)
	assert.Equal(t, StepCompleted, stepB.State)
	assert.Equal(t, 2, caller.calls, "two tasks must not share a cached step result")
}

func TestServerRecordsVersionMismatchWithoutDisturbingAcceptedTask(t *testing.T) {
	svc, st := newTestService(t)
	srv := NewServer(svc, ServerOptions{Identity: func(*http.Request) (Identity, error) {
		return Identity{Service: ServiceBackend}, nil
	}})
	handler := srv.Handler()

	rec := postEnvelope(handler, acceptEnvelope("task-ok"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	bad := acceptEnvelope("task-bad")
	bad.Version = "2"
	rec = postEnvelope(handler, bad)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	var errEnv Envelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &errEnv))
	assert.Equal(t, MsgError, errEnv.Type)
	var payload struct {
		Code        string `json:"code"`
		Recoverable bool   `json:"recoverable"`
	}
	require.NoError(t, json.Unmarshal(errEnv.Payload, &payload))
	assert.Equal(t, "VERSION_MISMATCH", payload.Code)
	assert.True(t, payload.Recoverable)

	rejects, err := st.ListProtocolRejects(context.Background())
	require.NoError(t, err)
	require.Len(t, rejects, 1)
	assert.Equal(t, "2", rejects[0].Version)
	assert.Equal(t, ProtocolVersion, rejects[0].Supported)
	assert.Equal(t, "task-bad", rejects[0].TaskID)
	assert.True(t, rejects[0].Recoverable)

	task, err := st.GetTask(context.Background(), "task-ok")
	require.NoError(t, err)
	assert.Equal(t, TaskAccepted, task.Status, "a rejected frame must not disturb an unrelated task")
	_, err = st.GetTask(context.Background(), "task-bad")
	assert.ErrorIs(t, err, ErrTaskNotFound)
}

func TestServerRejectsUnknownAcceptPayloadFields(t *testing.T) {
	svc, st := newTestService(t)
	srv := NewServer(svc, ServerOptions{Identity: func(*http.Request) (Identity, error) {
		return Identity{Service: ServiceBackend}, nil
	}})
	env := acceptEnvelope("task-extra")
	var payload map[string]any
	require.NoError(t, json.Unmarshal(env.Payload, &payload))
	payload["user_id"] = "spoofed-admin"
	var err error
	env.Payload, err = json.Marshal(payload)
	require.NoError(t, err)

	rec := postEnvelope(srv.Handler(), env)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "an unknown payload field must be rejected")
	_, err = st.GetTask(context.Background(), "task-extra")
	assert.ErrorIs(t, err, ErrTaskNotFound)
}

func TestServerEventAckRequiresMatchingEnvelopeTask(t *testing.T) {
	svc, _ := newTestService(t)
	srv := NewServer(svc, ServerOptions{Identity: func(*http.Request) (Identity, error) {
		return Identity{Service: ServiceBackend}, nil
	}})
	ctx := context.Background()
	_, err := svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)
	_, err = svc.AppendEvent(ctx, Event{TaskID: "task-1", Attempt: 1, Type: "progress", Payload: json.RawMessage(`{}`)})
	require.NoError(t, err)

	body, err := json.Marshal(Envelope{
		Version: ProtocolVersion, Type: MsgEventAck, TaskID: "task-2", Attempt: 1,
		From: ServiceBackend, To: ServiceHarness, Role: RoleTrader,
		Payload: mustJSON(AckRequest{Attempt: 1, Seqs: []int64{1}}), Timestamp: time.Now().UTC(),
	})
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/harness/v1/tasks/task-1/events/ack", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "an envelope for another task must not ack this task")

	pending, err := svc.PendingEvents(ctx, "task-1", 1, 0)
	require.NoError(t, err)
	assert.Len(t, pending, 2, "the event must remain pending")
}
