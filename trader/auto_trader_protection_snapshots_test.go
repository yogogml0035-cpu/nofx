package trader

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/types"
)

type panicOnExchangeCallTrader struct {
	types.Trader
	t *testing.T
}

func (p *panicOnExchangeCallTrader) GetBalance() (map[string]interface{}, error) {
	p.t.Fatalf("unexpected live exchange call: GetBalance")
	return nil, nil
}

func (p *panicOnExchangeCallTrader) GetPositions() ([]map[string]interface{}, error) {
	p.t.Fatalf("unexpected live exchange call: GetPositions")
	return nil, nil
}

func (p *panicOnExchangeCallTrader) GetOpenOrders(symbol string) ([]types.OpenOrder, error) {
	p.t.Fatalf("unexpected live exchange call: GetOpenOrders(%s)", symbol)
	return nil, nil
}

func TestEffectiveProtectionSnapshots_ZeroRESTCopyAndNormalization(t *testing.T) {
	var nilTrader *AutoTrader
	assert.Empty(t, nilTrader.EffectiveProtectionSnapshots())

	at := &AutoTrader{
		id:     "trader-snap-1",
		trader: &panicOnExchangeCallTrader{t: t},
		protectionSnapshots: map[string]positionProtectionSnapshot{},
	}
	at.setPositionProtectionSnapshot(positionCacheKey("BTC_USDT", "long"), positionProtectionSnapshot{
		StopLoss:          59430,
		TakeProfit:        62100,
		StopLossOrderID:   "sl-1",
		TakeProfitOrderID: "tp-1",
		StopLossStatus:    "open",
		TakeProfitStatus:  "open",
		Status:            types.ProtectionStatusBothActive,
		CoverageValid:     true,
		Reason:            "",
		CapturedAtMs:      1700000000000,
		StaleAfterMs:      90000,
	})
	at.setPositionProtectionSnapshot(positionCacheKey("ETHUSDT", "SHORT"), positionProtectionSnapshot{
		StopLoss:        3100,
		StopLossOrderID: "sl-2",
		StopLossStatus:  "open",
		Status:          types.ProtectionStatusSLOnly,
		CoverageValid:   false,
		Reason:          "missing take profit",
		CapturedAtMs:    1700000005000,
	})

	snaps := at.EffectiveProtectionSnapshots()
	require.Len(t, snaps, 2)

	btc, ok := snaps["BTCUSDT_long"]
	require.True(t, ok, "Gate symbol key should normalize to canonical BTCUSDT_long")
	assert.Equal(t, types.EffectiveProtectionSnapshot{
		Symbol:            "BTCUSDT",
		Side:              "long",
		StopLoss:          59430,
		TakeProfit:        62100,
		StopLossOrderID:   "sl-1",
		TakeProfitOrderID: "tp-1",
		StopLossStatus:    "open",
		TakeProfitStatus:  "open",
		Status:            types.ProtectionStatusBothActive,
		CoverageValid:     true,
		CapturedAtMs:      1700000000000,
		StaleAfterMs:      90000,
	}, btc)

	eth, ok := snaps["ETHUSDT_short"]
	require.True(t, ok)
	assert.Equal(t, "ETHUSDT", eth.Symbol)
	assert.Equal(t, "short", eth.Side)
	assert.Equal(t, types.ProtectionStatusSLOnly, eth.Status)
	assert.Equal(t, types.DefaultProtectionStaleAfterMs, eth.StaleAfterMs)
	assert.Equal(t, "missing take profit", eth.Reason)

	// Mutating the returned map must not mutate AutoTrader internal state.
	delete(snaps, "BTCUSDT_long")
	snaps["ETHUSDT_short"] = types.EffectiveProtectionSnapshot{StopLoss: 1}

	again := at.EffectiveProtectionSnapshots()
	require.Len(t, again, 2)
	assert.Equal(t, 59430.0, again["BTCUSDT_long"].StopLoss)
	assert.Equal(t, 3100.0, again["ETHUSDT_short"].StopLoss)

	// Verify the other workspace runtime getters also make zero exchange calls and report live state.
	at.statusMu.Lock()
	at.isRunning = true
	at.safeMode = true
	at.safeModeReason = "AI failed 3 consecutive times"
	at.statusMu.Unlock()
	at.protectionMonitorMu.Lock()
	at.protectionMonitorHealth = types.ProtectionMonitorHealth{
		State:        "degraded",
		WSState:      "disconnected",
		AlertLevel:   "critical",
		AlertMessage: "missing SL on BTCUSDT",
	}
	at.monitorIncidentOpenBlock = "emergency-closed BTCUSDT"
	at.protectionMonitorMu.Unlock()

	status := at.GetStatus()
	assert.Equal(t, true, status["is_running"])
	safe, reason := at.IsSafeMode()
	assert.True(t, safe)
	assert.Equal(t, "AI failed 3 consecutive times", reason)
	health := at.ProtectionMonitorHealth()
	assert.Equal(t, "critical", health.AlertLevel)
	assert.Equal(t, "missing SL on BTCUSDT", health.AlertMessage)
	assert.True(t, health.OpenBlocked)
	assert.Equal(t, "emergency-closed BTCUSDT", health.OpenBlockReason)
}
