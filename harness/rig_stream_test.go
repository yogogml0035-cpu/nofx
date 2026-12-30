package harness

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

type rigProtocol struct {
	name   string
	cred   Credential
	script string
}

// TestRigFirstSegmentVisibleBeforeTailRelease proves AC-01 through the real
// protocol stack. The Harness service consumes the rig's fake upstream over
// HTTP/SSE, the stream emitter persists the first segment, and a real mTLS
// TaskClient reads it while the fake still holds the tail. The rig must be up
// (`./scripts/iso/up.sh 14 <port base>`); set NOFX_ISO_FAKE_URL to its fake
// upstream.
func TestRigFirstSegmentVisibleBeforeTailRelease(t *testing.T) {
	fakeURL := strings.TrimSpace(os.Getenv("NOFX_ISO_FAKE_URL"))
	if fakeURL == "" {
		t.Skip("NOFX_ISO_FAKE_URL is not set; start the isolated rig first")
	}
	protocols := []rigProtocol{
		{
			name: "chat_completions",
			cred: Credential{
				Provider: mcp.ProviderOpenAI, Model: "rig-chat", BaseURL: fakeURL + "/v1",
				APIKey: "rig-key", Protocol: mcp.APIProtocolOpenAIChatCompletions,
			},
			script: `{"protocol":"openai_chat_completions","hold_after":1,"events":[` +
				`{"data":{"choices":[{"index":0,"delta":{"content":"first segment"}}]}},` +
				`{"data":{"choices":[{"index":0,"delta":{"content":" and the tail"}}]}},` +
				`{"data":{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}},` +
				`{"raw":"[DONE]"}]}`,
		},
		{
			name: "responses",
			cred: Credential{
				Provider: mcp.ProviderOpenAI, Model: "rig-responses", BaseURL: fakeURL + "/v1",
				APIKey: "rig-key", Protocol: mcp.APIProtocolOpenAIResponses,
			},
			script: `{"protocol":"openai_responses","hold_after":1,"events":[` +
				`{"data":{"type":"response.output_text.delta","item_id":"msg_1","delta":"first segment"}},` +
				`{"data":{"type":"response.output_text.delta","item_id":"msg_1","delta":" and the tail"}},` +
				`{"data":{"type":"response.completed","response":{"id":"resp_rig","status":"completed","output":[],"usage":{"input_tokens":2,"output_tokens":2,"total_tokens":4}}}}]}`,
		},
		{
			name: "anthropic_messages",
			cred: Credential{
				Provider: mcp.ProviderClaude, Model: "rig-claude", BaseURL: fakeURL + "/v1",
				APIKey: "rig-key", Protocol: mcp.APIProtocolAnthropicMessages,
			},
			script: `{"protocol":"anthropic_messages","hold_after":3,"events":[` +
				`{"event":"message_start","data":{"type":"message_start","message":{"id":"msg_rig","type":"message","role":"assistant","content":[],"usage":{"input_tokens":2,"output_tokens":0}}}},` +
				`{"event":"content_block_start","data":{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}},` +
				`{"event":"content_block_delta","data":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"first segment"}}},` +
				`{"event":"content_block_delta","data":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" and the tail"}}},` +
				`{"event":"content_block_stop","data":{"type":"content_block_stop","index":0}},` +
				`{"event":"message_delta","data":{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}},` +
				`{"event":"message_stop","data":{"type":"message_stop"}}]}`,
		},
	}

	for _, tc := range protocols {
		t.Run(tc.name, func(t *testing.T) {
			runRigBarrier(t, fakeURL, tc)
		})
	}
}

func runRigBarrier(t *testing.T, fakeURL string, tc rigProtocol) {
	t.Helper()
	require.NoError(t, postFake(fakeURL+"/admin/model/script", tc.script))
	t.Cleanup(func() { _ = postFake(fakeURL+"/admin/model/clear", "") })

	ca := newTestCA(t, "nofx-rig-ca")
	server := ca.issue(t, "harness", []string{"harness"}, x509.ExtKeyUsageServerAuth)
	client := ca.issue(t, "backend", []string{"backend"}, x509.ExtKeyUsageClientAuth)
	serverTLS, err := (TLSConfig{CertPEM: server.certPEM, KeyPEM: server.keyPEM, CAPEM: ca.certPEM}).ServerTLSConfig()
	require.NoError(t, err)
	clientTLS, err := (TLSConfig{CertPEM: client.certPEM, KeyPEM: client.keyPEM, CAPEM: ca.certPEM, ServerName: "harness"}).ClientTLSConfig()
	require.NoError(t, err)

	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	accept := acceptRequest("rig-"+tc.name, "digest-rig")
	accept.Role = RoleAssistant
	// The rig's fake upstream is a private compose address, which the mcp
// client's default SSRF guard blocks. The rig harness needs the same
// deployment-scoped exception; here it is test-only.
	caller, err := NewMCPModelCaller(tc.cred,
		mcp.WithMaxTokens(accept.Budget.MaxTotalTokens),
		mcp.WithMaxOutputTokens(accept.Budget.MaxTotalTokens),
		mcp.WithHTTPClient(&http.Client{Timeout: 30 * time.Second}))
	require.NoError(t, err)
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	srv := NewServer(svc, ServerOptions{})
	ln, err := NewListener("127.0.0.1:0", serverTLS)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() { _ = http.Serve(ln, srv.Handler()) }()
	taskClient := NewTaskClient("https://"+ln.Addr().String(), clientTLS)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := taskClient.SubmitTask(ctx, accept); err != nil {
		t.Fatalf("submit: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- svc.RunTask(context.Background(), "rig-"+tc.name, 1, TaskRunConfig{
			Messages: []mcp.Message{mcp.NewUserMessage("hi")},
		})
	}()

	firstDelta := waitForDelta(t, taskClient, "rig-"+tc.name, done)
	assert.Equal(t, "first segment", firstDelta, "the first segment must be readable while the tail is held")
	assert.False(t, hasEvent(t, taskClient, "rig-"+tc.name, EventTerminal), "no terminal may exist before the tail")
	observedAt := time.Now()
	t.Logf("first segment observed at %s (tail still held)", observedAt.Format(time.RFC3339Nano))

	require.NoError(t, postFake(fakeURL+"/admin/model/release", ""))
	releasedAt := time.Now()
	t.Logf("tail released at %s, %s after the first segment", releasedAt.Format(time.RFC3339Nano), releasedAt.Sub(observedAt))
	assert.True(t, observedAt.Before(releasedAt), "the first segment must be observed before the release")

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("RunTask did not finish after the tail was released")
	}

	events := fetchEvents(t, taskClient, "rig-"+tc.name)
	var text strings.Builder
	var terminal bool
	for _, event := range events {
		switch event.Type {
		case "delta":
			var payload struct {
				Text string `json:"text"`
			}
			require.NoError(t, json.Unmarshal(event.Payload, &payload))
			text.WriteString(payload.Text)
		case EventTerminal:
			terminal = true
		}
	}
	assert.Equal(t, "first segment and the tail", text.String())
	assert.True(t, terminal, "the terminal arrives only after the tail")
}

func waitForDelta(t *testing.T, client *TaskClient, taskID string, done <-chan error) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			for _, event := range fetchEvents(t, client, taskID) {
				t.Logf("event before failure: %s %s", event.Type, event.Payload)
			}
			t.Fatalf("RunTask returned before a delta: %v", err)
		default:
		}
		for _, event := range fetchEvents(t, client, taskID) {
			if event.Type != "delta" {
				continue
			}
			var payload struct {
				Text string `json:"text"`
			}
			require.NoError(t, json.Unmarshal(event.Payload, &payload))
			if payload.Text != "" {
				return payload.Text
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no delta arrived while the tail was held")
	return ""
}

func hasEvent(t *testing.T, client *TaskClient, taskID, eventType string) bool {
	t.Helper()
	for _, event := range fetchEvents(t, client, taskID) {
		if event.Type == eventType {
			return true
		}
	}
	return false
}

func fetchEvents(t *testing.T, client *TaskClient, taskID string) []Event {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	events, err := client.FetchEvents(ctx, taskID, 1, 0)
	require.NoError(t, err)
	return events
}

func postFake(url, body string) error {
	resp, err := http.Post(url, "application/json", bytes.NewReader([]byte(body)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 300 {
		return &httpError{status: resp.StatusCode}
	}
	return nil
}

type httpError struct{ status int }

func (e *httpError) Error() string { return "fake upstream returned " + http.StatusText(e.status) }
