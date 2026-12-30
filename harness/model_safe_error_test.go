package harness

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func TestHarnessModelRejectionFailsWithSafeCodeAndZeroRetries(t *testing.T) {
	rawSecret := "RAW_HARNESS_UPSTREAM_BODY_SECRET"
	internalURL := "http://10.99.88.77:9090/internal/v1"

	cases := []struct {
		name     string
		provider string
		proto    mcp.APIProtocol
		body     string
		wantCode string
	}{
		{
			name:     "structured reasoning_effort rejection",
			provider: mcp.ProviderOpenAI,
			proto:    mcp.APIProtocolOpenAIChatCompletions,
			body:     `{"error":{"type":"invalid_request_error","code":"unsupported_value","param":"reasoning_effort","message":"max unsupported ` + rawSecret + ` ` + internalURL + `"}}`,
			wantCode: "REASONING_EFFORT_UNSUPPORTED",
		},
		{
			name:     "max_tokens 400 while effort is max",
			provider: mcp.ProviderOpenAI,
			proto:    mcp.APIProtocolOpenAIChatCompletions,
			body:     `{"error":{"type":"invalid_request_error","code":"invalid_value","param":"max_tokens","message":"max_tokens invalid ` + rawSecret + ` ` + internalURL + `"}}`,
			wantCode: "MODEL_REQUEST_REJECTED",
		},
		{
			name:     "unclassified 400 mentioning reasoning_effort",
			provider: mcp.ProviderOpenAI,
			proto:    mcp.APIProtocolOpenAIResponses,
			body:     `{"error":{"type":"invalid_request_error","message":"reasoning_effort max unsupported ` + rawSecret + ` ` + internalURL + `"}}`,
			wantCode: "MODEL_REQUEST_REJECTED",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AI_MAX_TOKENS", "")
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			caller, err := NewMCPModelCaller(Credential{
				Provider: tc.provider, Model: "gpt-test", BaseURL: srv.URL, APIKey: "test-key",
				Protocol: tc.proto, ReasoningEffort: mcp.ReasoningEffortMax, ExpiresAt: time.Now().Add(time.Hour),
			}, mcp.WithHTTPClient(srv.Client()))
			require.NoError(t, err)

			st, err := OpenStore(tempDBPath(t))
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			svc, err := NewService(ServiceConfig{Store: st, Caller: caller, MaxStepAttempts: 3})
			require.NoError(t, err)
			req := acceptRequest("task-1", "digest-safe-1")
			req.Budget.OutputBudget = caller.WireOutputBudget()
			_, err = svc.Accept(context.Background(), req)
			require.NoError(t, err)

			err = svc.RunTask(context.Background(), "task-1", 1, TaskRunConfig{
				Messages: []mcp.Message{mcp.NewUserMessage("hi")},
			})
			require.NoError(t, err)

			task, err := st.GetTask(context.Background(), "task-1")
			require.NoError(t, err)
			assert.Equal(t, TaskFailed, task.TerminalState, "explicit upstream 400 is a failed task, not unknown acceptance")
			assert.Equal(t, int32(1), hits.Load(), "upstream_calls must be 1 (no transport or service retry)")

			terminals := eventPayloads(t, st, EventTerminal)
			require.Len(t, terminals, 1)
			assert.Equal(t, tc.wantCode, terminals[0]["reason"], "terminal_reason must be the exact safe business code")

			failedSteps := eventPayloads(t, st, EventStepFailed)
			require.Len(t, failedSteps, 1)
			assert.Equal(t, tc.wantCode, failedSteps[0]["reason"], "step failure reason must be safe code, never raw text")

			events, err := st.PendingEvents(context.Background(), "task-1", 1, 0)
			require.NoError(t, err)
			for _, ev := range events {
				assert.NotContains(t, string(ev.Payload), rawSecret, "event %s leaks raw upstream body", ev.Type)
				assert.NotContains(t, string(ev.Payload), internalURL, "event %s leaks internal endpoint URL", ev.Type)
				assert.NotContains(t, string(ev.Payload), "10.99.88.77", "event %s leaks internal IP", ev.Type)
			}
		})
	}
}
