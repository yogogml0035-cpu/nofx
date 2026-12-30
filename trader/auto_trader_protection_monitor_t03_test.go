package trader

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/canonical"
	"nofx/trader/types"
)

type t03PerSymbolProtectionAdapter struct {
	types.Trader
	positions   []map[string]interface{}
	protections map[string]types.PositionProtection
	protErrors  map[string]error
	closeErrs   map[string]error
	closeLongs  []string
}

func (s *t03PerSymbolProtectionAdapter) GetPositions() ([]map[string]interface{}, error) {
	return append([]map[string]interface{}(nil), s.positions...), nil
}

func (s *t03PerSymbolProtectionAdapter) PositionProtection(symbol, side string) (types.PositionProtection, error) {
	key := canonical.Symbol(symbol)
	if err := s.protErrors[key]; err != nil {
		return types.PositionProtection{}, err
	}
	return s.protections[key], nil
}

func (s *t03PerSymbolProtectionAdapter) UpdateProtection(types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	return types.ProtectionUpdateResult{}, nil
}

func (s *t03PerSymbolProtectionAdapter) CloseLong(symbol string, quantity float64) (map[string]interface{}, error) {
	s.closeLongs = append(s.closeLongs, symbol)
	if err := s.closeErrs[symbol]; err != nil {
		return nil, err
	}
	return map[string]interface{}{"orderId": "close-1"}, nil
}

func (s *t03PerSymbolProtectionAdapter) CloseShort(symbol string, quantity float64) (map[string]interface{}, error) {
	return map[string]interface{}{"orderId": "close-2"}, nil
}

func t03HasReason(h types.ProtectionMonitorHealth, code, symbol string) bool {
	for _, r := range h.AlertReasons {
		if r.Code != code {
			continue
		}
		if symbol == "" || r.Params["symbol"] == symbol {
			return true
		}
	}
	return false
}

func TestProtectionMonitorWSDisconnectedDegradedNotDangerAlarmT03(t *testing.T) {
	stub := &protectionMonitorStub{
		positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
		protections: []types.PositionProtection{
			{StopLoss: 0.48, TakeProfit: 0.65, Status: types.ProtectionStatusBothActive, CoverageValid: true, Known: true},
		},
	}
	at := newMonitorTestTrader(stub)
	at.markSelfOpened("DOGE_USDT", "long")
	at.protectionMonitorMu.Lock()
	at.protectionMonitorHealth = types.ProtectionMonitorHealth{State: "running", WSState: "disconnected"}
	at.protectionMonitorMu.Unlock()
	at.reconcileProtectionOnce(stub, stub, true)
	h := at.ProtectionMonitorHealth()
	assert.Equal(t, "degraded", h.State)
	assert.Empty(t, h.AlertLevel, "push disconnected alone must not raise a danger/cancel alert level")
	assert.False(t, h.OpenBlocked, "push disconnected alone must not block opens or imply cancel")
	assert.Empty(t, stub.closeLongs)
	assert.Positive(t, h.LastReconcileAtMs)
	assert.True(t, t03HasReason(h, "push_disconnected", ""), "alert reasons should explain push_disconnected: %+v", h.AlertReasons)
}

func TestProtectionMonitorReadFailurePositionSnapshotAndNoCloseT03(t *testing.T) {
	t.Run("position read failure invalidates known position snapshot and does not close", func(t *testing.T) {
		stub := &protectionMonitorStub{positions: []map[string]interface{}{}}
		at := newMonitorTestTrader(stub)
		at.reconcileProtectionOnce(stub, stub, false)
		require.Positive(t, at.ProtectionMonitorHealth().PositionSnapshotAtMs)

		stub.mu.Lock()
		stub.positionsErr = errors.New("positions endpoint down")
		stub.mu.Unlock()
		at.reconcileProtectionOnce(stub, stub, false)
		h := at.ProtectionMonitorHealth()
		assert.Zero(t, h.PositionSnapshotAtMs)
		assert.True(t, h.OpenBlocked)
		assert.Empty(t, stub.closeLongs)
		assert.True(t, t03HasReason(h, "position_read_failed", ""), "structured position read failure reason expected: %+v", h.AlertReasons)
	})

	t.Run("protection read failure marks reasons and blocks opens without closing", func(t *testing.T) {
		stub := &protectionMonitorStub{
			positions:     []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
			protectionErr: errors.New("gate trigger read timeout"),
		}
		at := newMonitorTestTrader(stub)
		at.markSelfOpened("DOGE_USDT", "long")
		at.reconcileProtectionOnce(stub, stub, false)
		h := at.ProtectionMonitorHealth()
		assert.True(t, h.OpenBlocked)
		assert.Empty(t, stub.closeLongs)
		assert.Positive(t, h.PositionSnapshotAtMs)
		assert.True(t, t03HasReason(h, "protection_read_failed", "DOGEUSDT"), "expected protection_read_failed for DOGEUSDT: %+v", h.AlertReasons)
	})
}

func TestProtectionMonitorDistinctRisksAndDecisionFailureSeparationT03(t *testing.T) {
	adapter := &t03PerSymbolProtectionAdapter{
		positions: []map[string]interface{}{
			ownPosition("DOGE_USDT", "long", 17),
			ownPosition("SOL_USDT", "long", 5),
			ownPosition("ETH_USDT", "long", 2),
		},
		protections: map[string]types.PositionProtection{
			"SOLUSDT": {Status: types.ProtectionStatusTPOnly, TakeProfit: 150, Reason: "no open stop-loss"},
			"ETHUSDT": {Status: types.ProtectionStatusSLOnly, StopLoss: 0.48, Reason: "no open take-profit"},
		},
		protErrors: map[string]error{"DOGEUSDT": errors.New("gate timeout")},
		closeErrs:  map[string]error{"SOL_USDT": errors.New("close rejected by venue")},
	}
	at := &AutoTrader{
		id: "monitor-trader", name: "monitor-test", trader: adapter,
		positionFirstSeenTime: map[string]int64{}, protectionSnapshots: map[string]positionProtectionSnapshot{},
		selfOpenedPositions: map[string]bool{}, protectionReconcileInterval: 30 * time.Millisecond,
	}
	for _, sym := range []string{"DOGE_USDT", "SOL_USDT", "ETH_USDT"} {
		at.markSelfOpened(sym, "long")
	}

	at.reconcileProtectionOnce(adapter, adapter, false)
	h := at.ProtectionMonitorHealth()

	assert.Equal(t, []string{"SOL_USDT"}, adapter.closeLongs, "only the confirmed lost-SL position may be emergency-closed")
	assert.Equal(t, "critical", h.AlertLevel)
	assert.Contains(t, h.AlertMessage, "close rejected by venue", "critical emergency-close failure reason must not be overwritten by read errors")
	assert.Contains(t, h.AlertMessage, "gate timeout", "read failure reason must remain visible alongside critical incidents")

	assert.True(t, t03HasReason(h, "emergency_close_failed", "SOLUSDT"), "SOL emergency close failure reason: %+v", h.AlertReasons)
	assert.True(t, t03HasReason(h, "protection_read_failed", "DOGEUSDT"), "DOGE read failure reason: %+v", h.AlertReasons)
	assert.True(t, t03HasReason(h, "coverage_short", "ETHUSDT") || t03HasReason(h, "take_profit_missing", "ETHUSDT") || t03HasReason(h, "missing", "ETHUSDT"),
		"ETH TP gap reason distinct from SOL/DOGE: %+v", h.AlertReasons)

	seen := map[string]int{}
	for _, r := range h.AlertReasons {
		key := r.Code + "|" + r.Params["symbol"] + "|" + r.Params["side"] + "|" + r.Params["kind"]
		seen[key]++
		assert.Equal(t, 1, seen[key], "no duplicate alert reason entries")
	}
	require.GreaterOrEqual(t, len(h.AlertReasons), 3)

	healthy := &protectionMonitorStub{
		positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
		protections: []types.PositionProtection{
			{StopLoss: 0.48, TakeProfit: 0.65, Status: types.ProtectionStatusBothActive, CoverageValid: true, Known: true},
		},
	}
	at2 := newMonitorTestTrader(healthy)
	at2.markSelfOpened("DOGE_USDT", "long")
	at2.statusMu.Lock()
	at2.consecutiveAIFailures = 4
	at2.safeMode = true
	at2.safeModeReason = "AI failed 4 consecutive cycles"
	at2.statusMu.Unlock()

	at2.reconcileProtectionOnce(healthy, healthy, false)
	h2 := at2.ProtectionMonitorHealth()
	assert.Equal(t, "running", h2.State, "strategy decision failure must not degrade protection monitor health")
	assert.Empty(t, h2.AlertLevel, "strategy decision failure must not impersonate protection risk alert")
	assert.Empty(t, h2.AlertMessage)
	assert.Empty(t, h2.AlertReasons, "strategy decision failure must not appear as protection alert reasons")
	status := at2.GetStatus()
	pm, ok := status["protection_monitor"].(types.ProtectionMonitorHealth)
	require.True(t, ok)
	assert.Empty(t, pm.AlertLevel)
}
