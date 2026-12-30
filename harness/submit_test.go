package harness

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTaskClientFixture(t *testing.T) (*TaskClient, *Service) {
	t.Helper()
	ca := newTestCA(t, "nofx-test-ca")
	server := ca.issue(t, "harness", []string{"harness"}, x509.ExtKeyUsageServerAuth)
	client := ca.issue(t, "backend", []string{"backend"}, x509.ExtKeyUsageClientAuth)
	serverTLS, err := (TLSConfig{
		CertPEM: server.certPEM, KeyPEM: server.keyPEM, CAPEM: ca.certPEM,
	}).ServerTLSConfig()
	require.NoError(t, err)
	clientTLS, err := (TLSConfig{
		CertPEM: client.certPEM, KeyPEM: client.keyPEM, CAPEM: ca.certPEM, ServerName: "harness",
	}).ClientTLSConfig()
	require.NoError(t, err)
	svc, _ := newTestService(t)
	srv := NewServer(svc, ServerOptions{})
	httpSrv := httptest.NewUnstartedServer(srv.Handler())
	httpSrv.TLS = serverTLS
	httpSrv.StartTLS()
	t.Cleanup(httpSrv.Close)
	return NewTaskClient(httpSrv.URL, clientTLS), svc
}

func TestTaskClientSubmitsCancelsAndPrunesAckedEvents(t *testing.T) {
	client, _ := newTaskClientFixture(t)
	ctx := context.Background()
	req := acceptRequest("task-submit", "digest-submit")
	req.Role = RoleAssistant

	accepted, err := client.SubmitTask(ctx, req)
	require.NoError(t, err)
	assert.False(t, accepted.Duplicate)
	assert.Equal(t, "task-submit", accepted.Task.ID)

	status, err := client.TaskStatus(ctx, "task-submit")
	require.NoError(t, err)
	assert.Equal(t, TaskAccepted, status.Status)

	cancelled, err := client.CancelTask(ctx, CancelRequest{TaskID: "task-submit", Attempt: 1})
	require.NoError(t, err)
	assert.True(t, cancelled.Marked)

	pending, err := client.FetchEvents(ctx, "task-submit", 1, 0)
	require.NoError(t, err)
	require.NotEmpty(t, pending)

	acked, err := client.AckEvents(ctx, "task-submit", 1, []int64{pending[0].Seq})
	require.NoError(t, err)
	assert.Equal(t, int64(1), acked)

	after, err := client.FetchEvents(ctx, "task-submit", 1, 0)
	require.NoError(t, err)
	assert.Len(t, after, len(pending)-1, "an acked event is pruned from the Harness volume")
}

func TestTaskClientRejectsPlainHTTP(t *testing.T) {
	svc, _ := newTestService(t)
	srv := NewServer(svc, ServerOptions{Identity: func(*http.Request) (Identity, error) {
		return Identity{Service: ServiceBackend}, nil
	}})
	plain := httptest.NewServer(srv.Handler())
	t.Cleanup(plain.Close)

	client := NewTaskClient(plain.URL, nil)
	_, err := client.SubmitTask(context.Background(), acceptRequest("task-plain", "digest-plain"))
	require.ErrorIs(t, err, ErrUnauthenticated)
}

func TestTaskClientDecodesHarnessErrorEnvelope(t *testing.T) {
	client, _ := newTaskClientFixture(t)
	req := acceptRequest("task-conflict", "digest-a")
	req.Role = RoleAssistant
	_, err := client.SubmitTask(context.Background(), req)
	require.NoError(t, err)
	req.Digest = "digest-b"
	_, err = client.SubmitTask(context.Background(), req)
	require.Error(t, err)
	var protocolErr *ProtocolError
	require.ErrorAs(t, err, &protocolErr)
	assert.Contains(t, protocolErr.Message, "conflict")
}

func TestTaskClientStatusDecodesTask(t *testing.T) {
	client, svc := newTaskClientFixture(t)
	ctx := context.Background()
	req := acceptRequest("task-status", "digest-status")
	req.Role = RoleAssistant
	_, err := svc.Accept(ctx, req)
	require.NoError(t, err)

	status, err := client.TaskStatus(ctx, "task-status")
	require.NoError(t, err)
	assert.Equal(t, "task-status", status.ID)
	assert.Equal(t, "digest-status", status.Digest)
	assert.Equal(t, RoleAssistant, status.Role)
}

func TestTaskClientPayloadIsTheAcceptRequest(t *testing.T) {
	// The wire payload is the AcceptRequest itself, so the Harness sees the
	// backend's model_id/model_revision through Input without a second contract.
	req := acceptRequest("task-payload", "digest-payload")
	raw, err := json.Marshal(req)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"TaskID":"task-payload"`)
	assert.Contains(t, string(raw), `"Digest":"digest-payload"`)
}

type countingBackend struct {
	mu    sync.Mutex
	calls int
}

func (b *countingBackend) ExecuteTool(_ context.Context, _ TaskRole, req ToolRequest) (ToolResult, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	return ToolResult{CallID: req.CallID, OK: true, Payload: json.RawMessage(`{"ok":true}`)}, nil
}

func (b *countingBackend) IssueCredential(_ context.Context, _ TaskRole, _ CredentialRequest) (Credential, error) {
	return Credential{}, errors.New("not used")
}

func (b *countingBackend) ReturnEvent(_ context.Context, _ TaskRole, _ Event) error { return nil }

func (b *countingBackend) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

// AC-05: after the cancel mark no new tool grant is issued, while a call that
// was already committed only has its proven result returned.
func TestCancelBlocksNewToolGrantButReturnsCommittedResult(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	backend := &countingBackend{}
	svc, err := NewService(ServiceConfig{Store: st, Backend: backend})
	require.NoError(t, err)
	ctx := context.Background()
	req := acceptRequest("task-cancel-tool", "digest-cancel-tool")
	req.Role = RoleAssistant
	_, err = svc.Accept(ctx, req)
	require.NoError(t, err)

	first, duplicate, err := svc.ExecuteTool(ctx, ToolRequest{
		TaskID: "task-cancel-tool", Attempt: 1, CallID: "call-1", Name: "get_positions",
		Params: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	assert.False(t, duplicate)
	assert.True(t, first.OK)
	require.Equal(t, 1, backend.count())

	_, err = svc.Cancel(ctx, CancelRequest{TaskID: "task-cancel-tool", Attempt: 1})
	require.NoError(t, err)

	committed, duplicate, err := svc.ExecuteTool(ctx, ToolRequest{
		TaskID: "task-cancel-tool", Attempt: 1, CallID: "call-1", Name: "get_positions",
		Params: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	assert.True(t, duplicate)
	assert.Equal(t, first.CallID, committed.CallID)
	assert.Equal(t, 1, backend.count(), "the committed call is answered from the stored result")

	_, _, err = svc.ExecuteTool(ctx, ToolRequest{
		TaskID: "task-cancel-tool", Attempt: 1, CallID: "call-2", Name: "get_positions",
		Params: json.RawMessage(`{}`),
	})
	require.ErrorIs(t, err, ErrActionNotExecutable)
	assert.Equal(t, 1, backend.count(), "no new tool commit after cancel")
}

type credentialProviderFunc func(ctx context.Context, role TaskRole, req CredentialRequest) (Credential, error)

func (f credentialProviderFunc) IssueCredential(ctx context.Context, role TaskRole, req CredentialRequest) (Credential, error) {
	return f(ctx, role, req)
}

// AC-14: each task gets its own model caller built from its own credential.
// The per-task cache never hands one task's caller to another.
func TestHarnessBuildsOneCallerPerTask(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	var mu sync.Mutex
	built := map[string]Credential{}
	svc, err := NewService(ServiceConfig{
		Store: st,
		Credentials: credentialProviderFunc(func(_ context.Context, _ TaskRole, req CredentialRequest) (Credential, error) {
			return Credential{
				Provider: "openai", Model: "model-" + req.TaskID, BaseURL: "https://model.invalid/v1",
				APIKey: "sk-" + req.TaskID, Protocol: "openai_chat_completions",
				ExpiresAt: time.Now().Add(time.Hour),
			}, nil
		}),
		NewCaller: func(cred Credential, _ Budget) (ModelCaller, error) {
			mu.Lock()
			built[cred.Model] = cred
			mu.Unlock()
			return &countingCaller{}, nil
		},
	})
	require.NoError(t, err)
	ctx := context.Background()
	reqA := acceptRequest("task-a", "digest-a")
	reqB := acceptRequest("task-b", "digest-b")
	acceptedA, err := svc.Accept(ctx, reqA)
	require.NoError(t, err)
	acceptedB, err := svc.Accept(ctx, reqB)
	require.NoError(t, err)
	callerA, err := svc.callerFor(ctx, acceptedA.Task)
	require.NoError(t, err)
	callerB, err := svc.callerFor(ctx, acceptedB.Task)
	require.NoError(t, err)
	assert.NotSame(t, callerA, callerB, "tasks must not share a model caller")
	againA, err := svc.callerFor(ctx, acceptedA.Task)
	require.NoError(t, err)
	assert.Same(t, callerA, againA, "the same task may reuse its own caller")

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, built, 2)
	assert.Equal(t, "sk-task-a", built["model-task-a"].APIKey)
	assert.Equal(t, "sk-task-b", built["model-task-b"].APIKey)
}
