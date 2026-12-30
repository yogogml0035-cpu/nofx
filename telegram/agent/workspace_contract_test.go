package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkspaceSummaryAndRevisionedBatchAPIContract(t *testing.T) {
	var summaryCalls, batchCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
		switch r.URL.Path {
		case "/api/workspace/summary":
			summaryCalls++
			assert.Equal(t, "168", r.URL.Query().Get("hours"))
			_, _ = io.WriteString(w, `{"from":"2026-12-22T00:00:00Z","to":"2026-12-29T00:00:00Z","hours":168,"revision":4,"traders":[]}`)
		case "/api/workspace/equity-history-batch":
			batchCalls++
			assert.Equal(t, http.MethodPost, r.Method)
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, []any{"trader-a"}, body["trader_ids"])
			assert.Equal(t, float64(168), body["hours"])
			assert.Equal(t, "2026-12-29T00:00:00Z", body["to"])
			if batchCalls == 1 {
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"error":"workspace revision is stale","code":"WORKSPACE_REVISION_STALE","revision":5}`)
				return
			}
			assert.Equal(t, float64(5), body["revision"])
			_, _ = io.WriteString(w, `{"revision":5,"traders":{"trader-a":{"net":"5"}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	tool := newAPICallTool(0, "test-token")
	tool.baseURL = server.URL
	summary := tool.execute(&apiRequest{Method: "get", Path: "/api/workspace/summary?hours=168"})
	assert.Contains(t, summary, `"revision": 4`)
	assert.Equal(t, 1, summaryCalls)

	stale := tool.execute(&apiRequest{
		Method: "post", Path: "/api/workspace/equity-history-batch",
		Body: map[string]any{
			"trader_ids": []string{"trader-a"}, "hours": 168,
			"to": "2026-12-29T00:00:00Z", "revision": 4,
		},
	})
	assert.Contains(t, stale, "API error 409")
	assert.Contains(t, stale, `"revision":5`)

	refreshed := tool.execute(&apiRequest{
		Method: "POST", Path: "/api/workspace/equity-history-batch",
		Body: map[string]any{
			"trader_ids": []string{"trader-a"}, "hours": 168,
			"to": "2026-12-29T00:00:00Z", "revision": 5,
		},
	})
	assert.Contains(t, refreshed, `"revision": 5`)
	assert.Equal(t, 2, batchCalls)
}
