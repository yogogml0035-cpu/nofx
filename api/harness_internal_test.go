package api

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
)

type fakeHarnessToolExecutor struct {
	calls    int
	identity harness.Identity
	req      harness.ToolRequest
}

func (f *fakeHarnessToolExecutor) ExecuteTool(_ context.Context, req harness.ToolRequest, identity harness.Identity) (harness.ToolResult, error) {
	f.calls++
	f.req = req
	f.identity = identity
	return harness.ToolResult{CallID: req.CallID, OK: true, Payload: json.RawMessage(`{"positions":[]}`)}, nil
}

type fakeHarnessCredentialIssuer struct {
	calls    int
	identity harness.Identity
}

func (f *fakeHarnessCredentialIssuer) IssueCredential(_ context.Context, _ harness.CredentialRequest, identity harness.Identity) (harness.Credential, error) {
	f.calls++
	f.identity = identity
	return harness.Credential{
		Provider: "deepseek", Model: "deepseek-chat", BaseURL: "https://model.invalid/v1",
		APIKey: "sk-backend", Protocol: "openai_chat_completions", ExpiresAt: time.Now().Add(time.Hour),
	}, nil
}

type fakeHarnessEventSink struct {
	events []harness.Event
}

func (f *fakeHarnessEventSink) ReturnEvent(_ context.Context, event harness.Event) (int64, error) {
	f.events = append(f.events, event)
	return event.Seq, nil
}

type harnessTestEnv struct {
	tasks  HarnessTaskStore
	tools  *fakeHarnessToolExecutor
	creds  *fakeHarnessCredentialIssuer
	events *fakeHarnessEventSink
}

func newHarnessTestEnv() *harnessTestEnv {
	return &harnessTestEnv{
		tasks:  NewInMemoryHarnessTaskStore(),
		tools:  &fakeHarnessToolExecutor{},
		creds:  &fakeHarnessCredentialIssuer{},
		events: &fakeHarnessEventSink{},
	}
}

func (e *harnessTestEnv) handler(identity func(*http.Request) (harness.Identity, error)) *HarnessInternalHandler {
	return NewHarnessInternalHandler(HarnessInternalConfig{
		Tasks: e.tasks, Tools: e.tools, Credentials: e.creds, Events: e.events,
		Identity: identity,
	})
}

func fixedIdentity(id harness.Identity) func(*http.Request) (harness.Identity, error) {
	return func(*http.Request) (harness.Identity, error) { return id, nil }
}

type harnessTLSFixture struct {
	serverTLS *tls.Config
	clientTLS *tls.Config
}

func newHarnessTLSFixture(t *testing.T) harnessTLSFixture {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "nofx-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	issue := func(cn string, usage x509.ExtKeyUsage, serial int64) ([]byte, []byte) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		template := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: cn},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{usage},
			DNSNames:     []string{cn},
		}
		der, err := x509.CreateCertificate(rand.Reader, template, caCert, &key.PublicKey, caKey)
		require.NoError(t, err)
		keyDER, err := x509.MarshalECPrivateKey(key)
		require.NoError(t, err)
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	}
	serverCert, serverKey := issue("backend", x509.ExtKeyUsageServerAuth, 2)
	clientCert, clientKey := issue("harness", x509.ExtKeyUsageClientAuth, 3)
	serverTLS, err := (harness.TLSConfig{CertPEM: serverCert, KeyPEM: serverKey, CAPEM: caPEM}).ServerTLSConfig()
	require.NoError(t, err)
	clientTLS, err := (harness.TLSConfig{
		CertPEM: clientCert, KeyPEM: clientKey, CAPEM: caPEM, ServerName: "backend",
	}).ClientTLSConfig()
	require.NoError(t, err)
	return harnessTLSFixture{serverTLS: serverTLS, clientTLS: clientTLS}
}

func doHarnessJSON(t *testing.T, h *HarnessInternalHandler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	h.RegisterRoutes(router)
	data, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(method, path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func harnessTaskRegistration() HarnessTaskRegistration {
	return HarnessTaskRegistration{
		ProtocolVersion: harness.ProtocolVersion,
		TaskID:          "task-1",
		Attempt:         1,
		Digest:          "digest-a",
		Role:            harness.RoleAssistant,
		UserID:          "user-1",
		Channel:         "workbench",
		Budget:          harness.Budget{MaxRounds: 12, MaxToolCalls: 12, MaxTotalTokens: 96000, WallTimeout: time.Hour},
		Deadline:        time.Now().Add(time.Hour),
	}
}

func harnessEnvelope(msgType harness.MessageType, taskID string, attempt int, role harness.TaskRole, payload any) harness.Envelope {
	return harness.Envelope{
		Version: harness.ProtocolVersion, Type: msgType, TaskID: taskID, Attempt: attempt,
		From: harness.ServiceHarness, To: harness.ServiceBackend, Role: role,
		Payload: mustHarnessJSON(payload), Timestamp: time.Now().UTC(),
	}
}

func TestHarnessInternalEndpointsReauthorizeStoredIdentityAndLimitToolParams(t *testing.T) {
	env := newHarnessTestEnv()
	backend := env.handler(fixedIdentity(harness.Identity{Service: harness.ServiceBackend, Subject: "backend"}))
	harnessPeer := env.handler(fixedIdentity(harness.Identity{Service: harness.ServiceHarness, Subject: "harness"}))

	rec := doHarnessJSON(t, backend, http.MethodPost, "/tasks", harnessTaskRegistration())
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	toolReq := harness.ToolRequest{
		TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "get_positions",
		Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
	}
	rec = doHarnessJSON(t, harnessPeer, http.MethodPost, "/tools/execute",
		harnessEnvelope(harness.MsgToolExecute, "task-1", 1, harness.RoleAssistant, toolReq))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, 1, env.tools.calls)
	assert.Equal(t, "user-1", env.tools.identity.Subject, "the executor must see the stored identity, not a wire field")
	assert.Equal(t, "call-1", env.tools.req.CallID)

	// The wire request carries exactly the allowed fields.
	data, err := json.Marshal(toolReq)
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	assert.Equal(t, []string{"attempt", "call_id", "name", "params", "task_id"}, keys)

	// An extra identity field is rejected before the executor is called.
	extra := json.RawMessage(`{"task_id":"task-1","attempt":1,"call_id":"call-2","name":"get","params":{},"user_id":"user-2"}`)
	badEnvelope := harnessEnvelope(harness.MsgToolExecute, "task-1", 1, harness.RoleAssistant, nil)
	badEnvelope.Payload = extra
	rec = doHarnessJSON(t, harnessPeer, http.MethodPost, "/tools/execute", badEnvelope)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, 1, env.tools.calls, "a wire identity field must not reach the executor")

	rec = doHarnessJSON(t, harnessPeer, http.MethodPost, "/credentials/issue",
		harnessEnvelope(harness.MsgCredentialIssue, "task-1", 1, harness.RoleAssistant,
			harness.CredentialRequest{TaskID: "task-1", Attempt: 1}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "user-1", env.creds.identity.Subject)
	var credEnvelope harness.Envelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &credEnvelope))
	assert.Equal(t, harness.MsgCredential, credEnvelope.Type)
	var cred harness.Credential
	require.NoError(t, json.Unmarshal(credEnvelope.Payload, &cred))
	assert.Equal(t, "sk-backend", cred.APIKey)

	rec = doHarnessJSON(t, harnessPeer, http.MethodPost, "/events",
		harnessEnvelope(harness.MsgEventReturn, "task-1", 1, harness.RoleAssistant,
			harness.Event{TaskID: "task-1", Attempt: 1, Seq: 1, Type: "progress", Payload: json.RawMessage(`{"n":1}`)}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, env.events.events, 1)
	assert.Equal(t, int64(1), env.events.events[0].Seq)

	rec = doHarnessJSON(t, backend, http.MethodGet, "/tasks/task-1/status", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var statusEnvelope harness.Envelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &statusEnvelope))
	assert.Equal(t, harness.MsgTaskStatus, statusEnvelope.Type)
}

func TestHarnessInternalRejectsWrongRoleUnauthenticatedAndSpoofedIdentity(t *testing.T) {
	env := newHarnessTestEnv()
	toolReq := harness.ToolRequest{TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "get", Params: json.RawMessage(`{}`)}

	backendPeer := env.handler(fixedIdentity(harness.Identity{Service: harness.ServiceBackend}))
	rec := doHarnessJSON(t, backendPeer, http.MethodPost, "/tools/execute",
		harnessEnvelope(harness.MsgToolExecute, "task-1", 1, harness.RoleAssistant, toolReq))
	assert.Equal(t, http.StatusForbidden, rec.Code, "the backend certificate must not call harness-to-backend endpoints")

	unauthenticated := env.handler(func(*http.Request) (harness.Identity, error) {
		return harness.Identity{}, harness.ErrUnauthenticated
	})
	rec = doHarnessJSON(t, unauthenticated, http.MethodPost, "/tools/execute",
		harnessEnvelope(harness.MsgToolExecute, "task-1", 1, harness.RoleAssistant, toolReq))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	harnessPeer := env.handler(fixedIdentity(harness.Identity{Service: harness.ServiceHarness}))
	spoofed := harnessEnvelope(harness.MsgToolExecute, "task-1", 1, harness.RoleAssistant, toolReq)
	spoofed.From = harness.ServiceBackend
	rec = doHarnessJSON(t, harnessPeer, http.MethodPost, "/tools/execute", spoofed)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "a harness certificate must not claim to be the backend")
}

func TestHarnessClientSpeaksBackendProtocol(t *testing.T) {
	env := newHarnessTestEnv()
	h := env.handler(fixedIdentity(harness.Identity{Service: harness.ServiceHarness}))
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/api/internal/harness")
	h.RegisterRoutes(group)
	fixture := newHarnessTLSFixture(t)
	srv := httptest.NewUnstartedServer(router)
	srv.TLS = fixture.serverTLS
	srv.StartTLS()
	defer srv.Close()

	require.NoError(t, env.tasks.PutTask(context.Background(), HarnessTaskRecord{
		TaskID: "task-1", Attempt: 1, Digest: "digest-a", Role: harness.RoleAssistant,
		UserID: "user-1", Channel: "workbench",
		Budget:   harness.Budget{MaxRounds: 12, MaxToolCalls: 12, MaxTotalTokens: 96000, WallTimeout: time.Hour},
		Deadline: time.Now().Add(time.Hour), Status: harness.TaskAccepted,
		Identity: harness.Identity{Service: harness.ServiceBackend, Subject: "user-1"},
	}))

	client := harness.NewClient(srv.URL, fixture.clientTLS)
	result, err := client.ExecuteTool(context.Background(), harness.RoleAssistant, harness.ToolRequest{
		TaskID: "task-1", Attempt: 1, CallID: "call-1", Name: "get_positions",
		Params: json.RawMessage(`{"symbol":"BTCUSDT"}`),
	})
	require.NoError(t, err)
	assert.True(t, result.OK)
	assert.Equal(t, "user-1", env.tools.identity.Subject)

	cred, err := client.IssueCredential(context.Background(), harness.RoleAssistant, harness.CredentialRequest{TaskID: "task-1", Attempt: 1})
	require.NoError(t, err)
	assert.Equal(t, "sk-backend", cred.APIKey)

	require.NoError(t, client.ReturnEvent(context.Background(), harness.RoleAssistant, harness.Event{
		TaskID: "task-1", Attempt: 1, Seq: 1, Type: "progress", Payload: json.RawMessage(`{"n":1}`),
	}))
	require.Len(t, env.events.events, 1)
}

func TestHarnessCredentialIssueRejectsExpiredTask(t *testing.T) {
	env := newHarnessTestEnv()
	backendPeer := env.handler(fixedIdentity(harness.Identity{Service: harness.ServiceBackend}))
	rec := doHarnessJSON(t, backendPeer, http.MethodPost, "/tasks", harnessTaskRegistration())
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	stored, err := env.tasks.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	stored.Deadline = time.Now().Add(-time.Hour)
	require.NoError(t, env.tasks.PutTask(context.Background(), stored))

	harnessPeer := env.handler(fixedIdentity(harness.Identity{Service: harness.ServiceHarness}))
	rec = doHarnessJSON(t, harnessPeer, http.MethodPost, "/credentials/issue",
		harnessEnvelope(harness.MsgCredentialIssue, "task-1", 1, harness.RoleAssistant,
			harness.CredentialRequest{TaskID: "task-1", Attempt: 1}))
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	assert.Zero(t, env.creds.calls, "an expired task must not receive a credential")
}
