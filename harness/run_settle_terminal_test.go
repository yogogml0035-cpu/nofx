package harness

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

// A failed step may already have marked the task status failed before RunTask
// sees the error. It still owes the task exactly one committed terminal state
// and terminal event (round-4 regression).
func settleAfterStepService(t *testing.T, caller ModelCaller, maxStepAttempts int) (*Service, *Store, string) {
	t.Helper()
	path := tempDBPath(t)
	st, err := OpenStore(path)
	require.NoError(t, err)
	cfg := ServiceConfig{Store: st, Caller: caller}
	if maxStepAttempts > 0 {
		cfg.MaxStepAttempts = maxStepAttempts
	}
	svc, err := NewService(cfg)
	require.NoError(t, err)
	_, err = svc.Accept(context.Background(), acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)
	return svc, st, path
}

func settleStreamCaller(t *testing.T, url string, client *http.Client) *MCPModelCaller {
	t.Helper()
	caller, err := NewMCPModelCaller(Credential{
		Provider: mcp.ProviderOpenAI, Model: "gpt-test", BaseURL: url, APIKey: "test-key",
		Protocol: mcp.APIProtocolOpenAIChatCompletions, ExpiresAt: time.Now().Add(time.Hour),
	}, mcp.WithMaxTokens(testBudget().MaxTotalTokens), mcp.WithMaxOutputTokens(testBudget().MaxTotalTokens),
		mcp.WithHTTPClient(client))
	require.NoError(t, err)
	return caller
}

// chatTextSSE emits the deltas as chat-completion chunks, then a stop terminal.
func chatTextSSE(deltas ...string) string {
	var b strings.Builder
	for _, d := range deltas {
		b.WriteString("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":")
		b.WriteString(mustJSONString(d))
		b.WriteString("},\"finish_reason\":null}]}\n\n")
	}
	b.WriteString("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	b.WriteString("data: [DONE]\n\n")
	return b.String()
}

func mustJSONString(s string) string {
	raw, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func settleScanDisk(t *testing.T, path string, secrets ...string) {
	t.Helper()
	files, err := filepath.Glob(path + "*")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	for _, f := range files {
		data, err := os.ReadFile(f)
		require.NoError(t, err)
		for _, secret := range secrets {
			assert.NotContains(t, string(data), secret, "secret %q leaked into %s", secret, f)
		}
	}
}

func settleStepResult(t *testing.T, path string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	defer db.Close()
	var result sql.NullString
	err = db.QueryRow(`SELECT result_json FROM steps WHERE task_id = 'task-1' AND attempt = 1 AND step_no = 1`).Scan(&result)
	require.NoError(t, err)
	if !result.Valid {
		return ""
	}
	return result.String
}

// AC-05 / failed terminal: a credential the step scan detects must end the
// task with one failed terminal even though the step already marked it failed.
func TestRunTaskCommitsAFailedTerminalWhenAStepDetectedACredential(t *testing.T) {
	body := chatTextSSE("api_key: abcdefgh ", "ijklmnop", ", done")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	svc, st, path := settleAfterStepService(t, settleStreamCaller(t, srv.URL+"/v1", srv.Client()), 0)
	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskFailed, task.TerminalState, "a detected credential must commit a failed terminal")
	terminals := eventPayloads(t, st, EventTerminal)
	require.Len(t, terminals, 1, "exactly one terminal event")
	assert.Equal(t, "credential_detected", terminals[0]["reason"])
	require.NoError(t, st.Close())
	settleScanDisk(t, path, "ijklmnop", "abcdefgh")
}

// AC-05: the same credential inside double quotes. JSON escaping must not hide
// it from the response scan, and the raw value must never be persisted.
func TestRunTaskDoesNotPersistAQuotedCredentialInAStepResult(t *testing.T) {
	body := chatTextSSE(`api_key: "abcdefgh `, `ijklmnop", done`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	svc, st, path := settleAfterStepService(t, settleStreamCaller(t, srv.URL+"/v1", srv.Client()), 0)
	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	resultJSON := settleStepResult(t, path)
	assert.Equal(t, TaskFailed, task.TerminalState, "a quoted credential must fail the task")
	assert.NotContains(t, resultJSON, "ijklmnop", "the raw quoted credential must not be stored")
	terminals := eventPayloads(t, st, EventTerminal)
	require.Len(t, terminals, 1)
	require.NoError(t, st.Close())
	settleScanDisk(t, path, "ijklmnop", "abcdefgh")
}

// A dial failure that exhausts the retry budget marks the step failed first;
// the task still needs its committed terminal and event.
func TestRunTaskCommitsAFailedTerminalAfterDialRetriesAreExhausted(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	caller, err := NewMCPModelCaller(Credential{
		Provider: mcp.ProviderOpenAI, Model: "gpt-test", BaseURL: "http://127.0.0.1:1/v1", APIKey: "test-key",
		Protocol: mcp.APIProtocolOpenAIChatCompletions, ExpiresAt: time.Now().Add(time.Hour),
	}, mcp.WithHTTPClient(&http.Client{Timeout: 2 * time.Second}),
		mcp.WithMaxTokens(96000), mcp.WithMaxOutputTokens(96000))
	require.NoError(t, err)
	svc, st, _ := settleAfterStepService(t, caller, 2)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}))

	task, err := st.GetTask(context.Background(), "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskFailed, task.TerminalState, "an exhausted dial failure must commit a failed terminal")
	require.Len(t, eventPayloads(t, st, EventTerminal), 1)
}
