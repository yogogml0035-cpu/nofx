package harness

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func backendToolResultEnvelope() Envelope {
	payload, _ := json.Marshal(ToolResult{CallID: "call-1", OK: true, Payload: json.RawMessage(`{"positions":[]}`)})
	return Envelope{
		Version: ProtocolVersion, Type: MsgToolResult, TaskID: "task-1", Attempt: 1,
		From: ServiceBackend, To: ServiceHarness, Role: RoleAssistant,
		Payload: payload, Timestamp: time.Now().UTC(),
	}
}

func toolResultServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/internal/harness/tools/execute", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(backendToolResultEnvelope())
	})
	return httptest.NewUnstartedServer(mux)
}

func TestClientRejectsHarnessRoleCertificateReturningBackendEnvelope(t *testing.T) {
	ca := newTestCA(t, "nofx-test-ca")
	server := ca.issue(t, "harness", []string{"harness"}, x509.ExtKeyUsageServerAuth)
	client := ca.issue(t, "backend", []string{"backend"}, x509.ExtKeyUsageClientAuth)
	serverTLS, err := (TLSConfig{CertPEM: server.certPEM, KeyPEM: server.keyPEM, CAPEM: ca.certPEM}).ServerTLSConfig()
	require.NoError(t, err)
	srv := toolResultServer(t)
	srv.TLS = serverTLS
	srv.StartTLS()
	defer srv.Close()

	clientTLS, err := (TLSConfig{
		CertPEM: client.certPEM, KeyPEM: client.keyPEM, CAPEM: ca.certPEM, ServerName: "harness",
	}).ClientTLSConfig()
	require.NoError(t, err)
	c := NewClient(srv.URL, clientTLS)
	_, err = c.ExecuteTool(context.Background(), RoleAssistant, ToolRequest{
		TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "get_positions",
		Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
	})
	require.ErrorIs(t, err, ErrSpoofedIdentity, "a harness certificate cannot return a backend envelope")
}

func TestClientRejectsPlainHTTPBackendEnvelope(t *testing.T) {
	srv := toolResultServer(t)
	srv.Start()
	defer srv.Close()

	c := NewClient(srv.URL, nil)
	_, err := c.ExecuteTool(context.Background(), RoleAssistant, ToolRequest{
		TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "get_positions",
		Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
	})
	require.ErrorIs(t, err, ErrUnauthenticated, "a response without a verified TLS peer must be rejected")
}

func TestClientAcceptsBackendRoleCertificate(t *testing.T) {
	ca := newTestCA(t, "nofx-test-ca")
	server := ca.issue(t, "backend", []string{"backend"}, x509.ExtKeyUsageServerAuth)
	client := ca.issue(t, "harness", []string{"harness"}, x509.ExtKeyUsageClientAuth)
	serverTLS, err := (TLSConfig{CertPEM: server.certPEM, KeyPEM: server.keyPEM, CAPEM: ca.certPEM}).ServerTLSConfig()
	require.NoError(t, err)
	srv := toolResultServer(t)
	srv.TLS = serverTLS
	srv.StartTLS()
	defer srv.Close()

	clientTLS, err := (TLSConfig{
		CertPEM: client.certPEM, KeyPEM: client.keyPEM, CAPEM: ca.certPEM, ServerName: "backend",
	}).ClientTLSConfig()
	require.NoError(t, err)
	c := NewClient(srv.URL, clientTLS)
	result, err := c.ExecuteTool(context.Background(), RoleAssistant, ToolRequest{
		TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "get_positions",
		Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
	})
	require.NoError(t, err)
	assert.True(t, result.OK)
	assert.Equal(t, "call-1", result.CallID)
}
