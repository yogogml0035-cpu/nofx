package agent

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBotAPIAllowlistForbidsAllModelDirectWritesAndOutOfListRoutes(t *testing.T) {
	disallowed := [][2]string{
		// Legacy 12 model direct-write endpoints (AC-05)
		{"POST", "/api/traders"},
		{"PUT", "/api/traders/t1"},
		{"DELETE", "/api/traders/t1"},
		{"POST", "/api/traders/t1/start"},
		{"POST", "/api/traders/t1/stop"},
		{"POST", "/api/traders/t1/sync-balance"},
		{"POST", "/api/traders/t1/close-position"},
		{"PUT", "/api/traders/t1/prompt"},
		{"POST", "/api/strategies"},
		{"PUT", "/api/strategies/s1"},
		{"DELETE", "/api/strategies/s1"},
		{"POST", "/api/strategies/s1/duplicate"},
		// Sensitive & out-of-allowlist endpoints (AC-08)
		{"PUT", "/api/user/password"},
		{"PUT", "/api/models"},
		{"POST", "/api/exchanges"},
		{"PUT", "/api/exchanges/ex1"},
		{"DELETE", "/api/exchanges/ex1"},
		{"POST", "/api/telegram/binding"},
		{"DELETE", "/api/telegram/binding"},
		{"POST", "/api/telegram/bind-token"},
		{"POST", "/api/wallet/generate"},
		{"POST", "/api/wallet/validate"},
		{"POST", "/api/strategies/s1/activate"},
		{"POST", "/api/agent/proposals/prop_123/confirm"},
		{"POST", "/api/agent/proposals/prop_123/cancel"},
		{"POST", "/api/agent/tasks"},
		{"GET", "/api/equity-history"},
		{"GET", "/api/traders"},
		{"GET", "/api/competition"},
	}

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	tool := newAPICallTool(0, "tok")
	tool.baseURL = srv.URL

	for _, tc := range disallowed {
		assert.False(t, isPathAllowed(tc[0], tc[1]), "model allowlist must reject %s %s", tc[0], tc[1])
		resp := tool.execute(&apiRequest{Method: tc[0], Path: tc[1], Body: map[string]any{"x": 1}})
		assert.Contains(t, resp, "endpoint not allowed", "execute must reject %s %s", tc[0], tc[1])
	}
	assert.Zero(t, hits.Load(), "disallowed model calls must produce zero HTTP requests")

	// Read-only endpoints including ticket 27's revisioned batch and stop readbacks remain allowed.
	allowed := [][2]string{
		{"GET", "/api/health"},
		{"GET", "/api/models"},
		{"GET", "/api/exchanges"},
		{"GET", "/api/strategies"},
		{"GET", "/api/my-traders"},
		{"GET", "/api/workspace/summary"},
		{"POST", "/api/workspace/equity-history-batch"},
		{"GET", "/api/traders/t1/stop-context"},
		{"GET", "/api/traders/t1/stop-operations/op_123"},
		{"GET", "/api/positions"},
		{"GET", "/api/account"},
		{"GET", "/api/orders"},
		{"GET", "/api/decisions"},
		{"GET", "/api/statistics"},
	}
	for _, tc := range allowed {
		assert.True(t, isPathAllowed(tc[0], tc[1]), "read-only route %s %s must remain allowed", tc[0], tc[1])
	}

	// Structurally guarantee no PUT/DELETE/PATCH and only the single read-only batch POST exist.
	for _, r := range botAPIAllowlist {
		if r.method == http.MethodGet {
			continue
		}
		require.Equal(t, http.MethodPost, r.method, "only GET and read-only batch POST may exist: %s %s", r.method, r.pattern.String())
		require.Equal(t, `^/api/workspace/equity-history-batch$`, r.pattern.String(),
			"no write POST route may remain in botAPIAllowlist: %s", r.pattern.String())
	}
}

func TestPromptContainsNoChainedCreateAndStartOrLegacyMarketContext(t *testing.T) {
	prompt := BuildAgentPrompt("user@example.com", "user-1")
	lower := strings.ToLower(prompt)
	forbidden := []string{
		"帮我配置策略并跑起来",
		"create strategy and start",
		"no user confirmation between them",
		"no confirmation needed",
		"act immediately",
		"post /api/traders/:id/start",
		"post /api/strategies",
		"post /api/traders",
		"ai_config.market_context",
	}
	for _, phrase := range forbidden {
		assert.NotContains(t, lower, strings.ToLower(phrase), "prompt must not contain legacy phrase %q", phrase)
	}
	assert.Contains(t, lower, "read-only", "prompt must declare api_request is read-only")
	assert.Contains(t, lower, "stopped", "prompt must state created traders default to stopped")
	assert.Contains(t, lower, "separate confirmation", "prompt must state starting requires separate confirmation")
}
