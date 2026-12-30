package trader

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
)

// AC-04: a ranked contract never becomes a candidate or a market-data target;
// the model only sees its rank. Ports the verifier's explicit candidate-gate
// probe: the mutation that appends the board leader to the candidates must
// fail here.
func TestBuildTradingContextNeverAddsRankedContracts(t *testing.T) {
	src := &traderFrozenSource{calls: map[string]int{}}
	withFrozenReference(t, src)
	at, _ := marketRefTrader(t, &ownershipStub{}, traderBoards, []string{"BTCUSDT", "ETHUSDT"})
	ctx, err := at.buildTradingContext()
	require.NoError(t, err)
	for _, coin := range ctx.CandidateCoins {
		assert.NotEqual(t, "SOLUSDT", coin.Symbol, "a rank never adds a candidate")
		assert.NotContains(t, coin.Sources, "rank")
	}
	_, hasSOL := ctx.MarketDataMap["SOLUSDT"]
	assert.False(t, hasSOL, "a rank never adds market data")
	require.NotNil(t, ctx.MarketReference)
	summary := kernel.BuildMarketReferenceSummary(ctx.MarketReference, traderBoards, kernel.RelevanceFromContext(ctx), kernel.MarketReferenceSummaryTokenBudget, kernel.LangEnglish)
	assert.Contains(t, summary.Text, "#1 SOLUSDT +12.30%", "the model still sees the rank")
	assert.NotContains(t, summary.Text, "SOLUSDT [candidate]")
	assert.Equal(t, 5, src.called("Symbols"), "one snapshot per round")
}
