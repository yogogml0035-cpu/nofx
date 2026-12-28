package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/auth"
	"nofx/kernel"
	"nofx/mcp"
	"nofx/provider/gate"
	"nofx/provider/gate/referencefake"
	"nofx/provider/gatemcp"
	"nofx/store"
)

// AC-15: under one frozen source and instant, the detail API, the read-only
// tool and the automatic summary agree on rank and value.
func TestMarketReferenceDetailToolAndSummaryAgreeOnRankAndValue(t *testing.T) {
	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	src := referencefake.New(at)
	s := newMarketTestServer(t, "http://127.0.0.1:9")
	orig := buildMarketReference
	// The route's own seam: the same assembler the production client uses, fed
	// the frozen source at the frozen instant.
	buildMarketReference = func(ctx context.Context, key string, _ *gatemcp.Client) (gate.MarketReference, error) {
		return gate.BuildMarketReference(ctx, key, src, at)
	}
	t.Cleanup(func() { buildMarketReference = orig })

	token, err := auth.GenerateJWT(apiTestUser, "test@example.com")
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/api/market/references/gainers", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	snap := kernel.CollectMarketReferenceSnapshot(context.Background(), []string{"gainers"}, src, at)
	registry := kernel.NewReadOnlyToolRegistry(kernel.ReadOnlyToolDeps{MarketReference: snap})
	toolRaw, entry := registry.Execute(context.Background(), 1, mcp.ToolCall{
		ID:       "tc-parity",
		Function: mcp.ToolCallFunction{Name: kernel.ToolGetMarketReference, Arguments: `{"key":"gainers"}`},
	})
	require.Empty(t, entry.Error, toolRaw)
	assert.JSONEq(t, w.Body.String(), toolRaw, "the detail API and the tool return the same contract")

	var detail gate.MarketReference
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	// Items decode as generic maps; read the ranking with its own shape.
	var ranking struct {
		Items []gate.RankingItem `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ranking))
	items := ranking.Items
	require.Equal(t, "ETH_USDT", items[13].Contract)
	require.Equal(t, 1.2, *items[13].Change24hPct)
	require.Equal(t, "SOL_USDT", items[0].Contract)
	require.Equal(t, 12.3, *items[0].Change24hPct)

	summary := kernel.BuildMarketReferenceSummary(snap, []string{"gainers"}, kernel.MarketReferenceRelevance{
		"ETHUSDT": {"candidate"},
	}, kernel.MarketReferenceSummaryTokenBudget, kernel.LangEnglish)
	assert.Equal(t, 14, summary.Items["gainers"].Ranks["ETHUSDT"])
	assert.Contains(t, summary.Text, "#1 SOLUSDT +12.30%")
	assert.Contains(t, summary.Text, "#14 ETHUSDT +1.20% [candidate]")
	assert.Equal(t, at, summary.CollectedAt, "same collection instant; no time difference to explain")
	assert.Empty(t, summary.Trimmed, "one board is not trimmed, so no trim difference to explain either")
	assert.Equal(t, store.MarketRequestNotSent, summary.Audit().RequestStatus)
}
