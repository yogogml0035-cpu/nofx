package trader

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
)

func TestGridSuggestionRejectsUnsafeActionAndPreservesRiskPause(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	at.gridState.RiskPaused = true
	at.gridState.RiskPauseReason = "daily loss limit exceeded"
	at.gridState.IsPaused = true

	raw := `[{"symbol":"DOGEUSDT","action":"resume_grid","reasoning":"resume after risk pause"}]`
	suggestions, rejected, err := kernel.ParseGridSuggestions(raw, at.config.StrategyConfig.GridConfig)
	require.NoError(t, err)
	require.Len(t, suggestions, 1)
	assert.Empty(t, rejected)

	err = at.applyGridSuggestion(suggestions[0])
	require.Error(t, err)
	assert.Contains(t, err.Error(), "risk pause")
	assert.True(t, at.gridState.RiskPaused, "a model suggestion cannot clear a program risk pause")
	assert.True(t, at.gridState.IsPaused, "risk pause remains visibly paused")
	assert.Empty(t, stub.placeRequests, "a rejected resume cannot create a substitute order")

	raw = `[{"symbol":"DOGEUSDT","action":"place_buy_limit","price":1,"quantity":999,"level_index":0}]`
	suggestions, rejected, err = kernel.ParseGridSuggestions(raw, at.config.StrategyConfig.GridConfig)
	require.NoError(t, err)
	assert.Empty(t, suggestions, "direct order actions are not valid grid suggestions")
	require.NotEmpty(t, rejected)
	assert.Contains(t, rejected[0].Reason, "cannot place")
	assert.Empty(t, stub.placeRequests)
}

func TestGridSuggestionRejectsOutOfScopeAndExecutionFields(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "configured symbol",
			raw:  `[{"symbol":"BTCUSDT","action":"adjust_grid"}]`,
			want: "outside configured symbol",
		},
		{
			name: "precision and quantity fields",
			raw:  `[{"symbol":"DOGEUSDT","action":"adjust_grid","price":100.123456,"quantity":999}]`,
			want: "execution fields",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			suggestions, rejected, err := kernel.ParseGridSuggestions(tc.raw, at.config.StrategyConfig.GridConfig)
			require.NoError(t, err)
			assert.Empty(t, suggestions)
			require.Len(t, rejected, 1)
			assert.Contains(t, rejected[0].Reason, tc.want)
			assert.Empty(t, stub.placeRequests)
		})
	}
}

func TestProgramGridPlanComputesCellOrderInsteadOfTrustingModel(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	at.gridState.IsPaused = true
	at.gridState.IsInitialized = true
	at.gridState.Levels[0].Price = 99.94
	at.gridState.Levels[0].Side = "buy"
	at.gridState.Levels[0].State = "empty"
	at.gridState.Levels[0].AllocatedUSD = 100

	err := at.applyGridSuggestion(kernel.GridSuggestion{
		Symbol: "DOGEUSDT", Action: kernel.GridActionResume,
		Reasoning: "resume the configured grid",
	})
	require.NoError(t, err)
	require.Len(t, stub.placeRequests, 1, "program derives one cell order for the empty cell")
	req := stub.placeRequests[0]
	assert.InDelta(t, 99.9, req.Price, 1e-12, "contract precision alignment chooses the price")
	assert.InDelta(t, 10, req.Quantity, 1e-12, "allocation and contract size choose the quantity")
	assert.Equal(t, "DOGEUSDT", req.Symbol)
	assert.Zero(t, stub.cancelRequests)
	require.NotNil(t, at.lastGridRoundSnapshot())
	assert.Equal(t, store.GridRoundSucceeded, at.lastGridRoundSnapshot().Status)
}

func TestProgramGridPlanRejectsCellOutsideConfiguredRiskLimit(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	at.gridState.IsPaused = true
	at.gridState.Levels[0].Price = 100
	at.gridState.Levels[0].Side = "buy"
	at.gridState.Levels[0].State = "empty"
	at.gridState.Levels[0].AllocatedUSD = 10_000

	err := at.applyGridSuggestion(kernel.GridSuggestion{
		Symbol: "DOGEUSDT", Action: kernel.GridActionResume,
	})
	require.Error(t, err)
	assert.Empty(t, stub.placeRequests, "program validation rejects the over-limit cell")
	round := at.lastGridRoundSnapshot()
	require.NotNil(t, round)
	assert.Equal(t, store.GridRoundFailed, round.Status)
	assert.Equal(t, 1, round.RejectedCount)
}
