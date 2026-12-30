package trader

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/types"
)

func TestAutoTraderPositionProtectionCoverageSnapshotProjectionT03(t *testing.T) {
	partialTP := types.PositionProtection{
		PositionQuantity:           1.285,
		StopLoss:                   3300,
		TakeProfit:                 0,
		StopLossCoveredQuantity:    1.285,
		TakeProfitCoveredQuantity:  0.64,
		ObservedStopLossPrice:      3300,
		ObservedTakeProfitPrice:    2900,
		ObservedStopLossQuantity:   1.285,
		ObservedTakeProfitQuantity: 0.64,
		Status:                     types.ProtectionStatusSLOnly,
		CoverageValid:              false,
		Known:                      false,
		Reason:                     "take-profit quantity coverage 0.64 is below position 1.285",
		Issues: []types.ProtectionIssue{
			{Code: "coverage_short", Params: map[string]string{"kind": "take_profit"}},
		},
	}
	posRow := map[string]interface{}{
		"symbol": "ETH_USDT", "side": "short", "entryPrice": 3000.0, "markPrice": 3000.0,
		"positionAmt": -1.285, "unRealizedProfit": 0.0, "liquidationPrice": 5000.0, "leverage": 5.0,
	}
	adapter := &t03PerSymbolProtectionAdapter{
		positions:   []map[string]interface{}{posRow},
		protections: map[string]types.PositionProtection{"ETHUSDT": partialTP},
	}
	at := &AutoTrader{
		id: "cov-trader", name: "cov-test", exchange: "gate", trader: adapter,
		positionFirstSeenTime: map[string]int64{}, protectionSnapshots: map[string]positionProtectionSnapshot{},
		selfOpenedPositions: map[string]bool{},
	}
	at.markSelfOpened("ETH_USDT", "short")
	at.reconcileProtectionOnce(adapter, adapter, false)
	snaps := at.EffectiveProtectionSnapshots()
	snap, ok := snaps["ETHUSDT_short"]
	require.True(t, ok)
	assert.InDelta(t, 0.64, snap.TakeProfitCoveredQuantity, 1e-9)
	assert.InDelta(t, 1.285, snap.StopLossCoveredQuantity, 1e-9)
	assert.InDelta(t, 1.285, snap.PositionQuantity, 1e-9)
	assert.InDelta(t, 2900.0, snap.ObservedTakeProfitPrice, 1e-9)
	assert.Zero(t, snap.TakeProfit)
	assert.InDelta(t, 3300.0, snap.StopLoss, 1e-9)
	assert.Equal(t, partialTP.Issues, snap.Issues)
	posList, err := at.GetPositions()
	require.NoError(t, err)
	require.Len(t, posList, 1)
	item := posList[0]
	assert.Equal(t, 1.285, item["position_quantity"])
	assert.Equal(t, 1.285, item["stop_loss_covered_quantity"])
	assert.Equal(t, 0.64, item["take_profit_covered_quantity"])
	assert.Equal(t, 2900.0, item["observed_take_profit_price"])
	assert.Equal(t, 0.0, item["take_profit"])
	assert.Equal(t, partialTP.Issues, item["issues"])
}

func TestAutoTraderNotCapturedSnapshotHasStructuredIssueT03(t *testing.T) {
	posRow := map[string]interface{}{
		"symbol": "ETH_USDT", "side": "short", "entryPrice": 3000.0, "markPrice": 3000.0,
		"positionAmt": -1.285, "unRealizedProfit": 0.0, "liquidationPrice": 5000.0, "leverage": 5.0,
	}
	adapter := &t03PerSymbolProtectionAdapter{positions: []map[string]interface{}{posRow}}
	at := &AutoTrader{
		id: "cov-trader-2", name: "cov-test-2", exchange: "gate", trader: adapter,
		protectionSnapshots: map[string]positionProtectionSnapshot{},
	}
	posList, err := at.GetPositions()
	require.NoError(t, err)
	require.Len(t, posList, 1)
	item := posList[0]
	assert.Equal(t, string(types.ProtectionStatusNotCaptured), item["protection_status"])
	issues, ok := item["issues"].([]types.ProtectionIssue)
	require.True(t, ok, "issues must be typed slice")
	assert.Contains(t, issues, types.ProtectionIssue{Code: "not_captured", Params: map[string]string{}})
}
