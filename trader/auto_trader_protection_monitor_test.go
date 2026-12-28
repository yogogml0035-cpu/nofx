package trader

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/types"
)

type protectionMonitorStub struct {
	types.Trader
	mu               sync.Mutex
	positions        []map[string]interface{}
	positionsErr     error
	protections      []types.PositionProtection
	protectionErr    error
	protectionCalls  int
	closeLongs       []string
	closeShorts      []string
	closeErr         error
	eventCh          chan types.ProtectionMonitorEvent
	subscribeErr     error
	subscribeStarted chan struct{}
	stateChanges     []string
}

func (s *protectionMonitorStub) GetPositions() ([]map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.positionsErr != nil {
		return nil, s.positionsErr
	}
	return append([]map[string]interface{}(nil), s.positions...), nil
}

func (s *protectionMonitorStub) PositionProtection(symbol, side string) (types.PositionProtection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.protectionCalls++
	if s.protectionErr != nil {
		return types.PositionProtection{}, s.protectionErr
	}
	if len(s.protections) == 0 {
		return types.PositionProtection{StopLoss: 0.04, TakeProfit: 0.07, Status: types.ProtectionStatusBothActive, CoverageValid: true, Known: true}, nil
	}
	idx := s.protectionCalls - 1
	if idx >= len(s.protections) {
		idx = len(s.protections) - 1
	}
	return s.protections[idx], nil
}

func (s *protectionMonitorStub) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	return types.ProtectionUpdateResult{}, nil
}

func (s *protectionMonitorStub) CloseLong(symbol string, quantity float64) (map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closeErr != nil {
		return nil, s.closeErr
	}
	s.closeLongs = append(s.closeLongs, symbol)
	return map[string]interface{}{"orderId": "1"}, nil
}

func (s *protectionMonitorStub) CloseShort(symbol string, quantity float64) (map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closeErr != nil {
		return nil, s.closeErr
	}
	s.closeShorts = append(s.closeShorts, symbol)
	return map[string]interface{}{"orderId": "2"}, nil
}

func (s *protectionMonitorStub) SubscribeProtectionEvents(ctx context.Context, onEvent func(types.ProtectionMonitorEvent), onState func(state string)) error {
	if s.subscribeStarted != nil {
		select {
		case s.subscribeStarted <- struct{}{}:
		default:
		}
	}
	if s.subscribeErr != nil {
		onState("disconnected")
		return s.subscribeErr
	}
	onState("connected")
	for {
		select {
		case <-ctx.Done():
			onState("disconnected")
			return nil
		case ev := <-s.eventCh:
			onEvent(ev)
		}
	}
}

func newMonitorTestTrader(stub *protectionMonitorStub) *AutoTrader {
	at := &AutoTrader{
		id:                          "monitor-trader",
		name:                        "monitor-test",
		trader:                      stub,
		positionFirstSeenTime:       map[string]int64{},
		protectionSnapshots:         map[string]positionProtectionSnapshot{},
		selfOpenedPositions:         map[string]bool{},
		protectionReconcileInterval: 30 * time.Millisecond,
		protectionWSBackoff:         20 * time.Millisecond,
	}
	return at
}

func TestProtectionMonitorWSEventTriggersEmergencyClose(t *testing.T) {
	stub := &protectionMonitorStub{
		positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
		protections: []types.PositionProtection{
			{StopLoss: 0.48, TakeProfit: 0.65, Status: types.ProtectionStatusBothActive, CoverageValid: true, Known: true},
			{TakeProfit: 0.65, Status: types.ProtectionStatusTPOnly, Reason: "no open stop-loss"},
			{TakeProfit: 0.65, Status: types.ProtectionStatusTPOnly, Reason: "no open stop-loss"},
		},
		eventCh:          make(chan types.ProtectionMonitorEvent, 1),
		subscribeStarted: make(chan struct{}, 1),
	}
	at := newMonitorTestTrader(stub)
	at.protectionReconcileInterval = 5 * time.Second
	at.markSelfOpened("DOGE_USDT", "long")

	stop := make(chan struct{})
	at.startProtectionMonitor(stop)
	<-stub.subscribeStarted

	stub.eventCh <- types.ProtectionMonitorEvent{Symbol: "DOGE_USDT", Channel: "futures.autoorders", Event: "update"}

	require.Eventually(t, func() bool {
		stub.mu.Lock()
		defer stub.mu.Unlock()
		return len(stub.closeLongs) == 1
	}, 2*time.Second, 10*time.Millisecond)

	health := at.ProtectionMonitorHealth()
	assert.True(t, health.OpenBlocked)
	assert.Equal(t, "critical", health.AlertLevel)
	assert.NotZero(t, health.LastEventAtMs)

	close(stop)
	at.monitorWg.Wait()
	assert.Equal(t, "stopped", at.ProtectionMonitorHealth().State)
}

func TestProtectionMonitorSecondReadVetoAndSLOnlyAndReadFailure(t *testing.T) {
	t.Run("second read restoring stop loss prevents emergency close", func(t *testing.T) {
		stub := &protectionMonitorStub{
			positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
			protections: []types.PositionProtection{
				{TakeProfit: 0.65, Status: types.ProtectionStatusTPOnly},
				{StopLoss: 0.48, TakeProfit: 0.65, Status: types.ProtectionStatusBothActive, CoverageValid: true, Known: true},
			},
		}
		at := newMonitorTestTrader(stub)
		at.markSelfOpened("DOGE_USDT", "long")
		at.reconcileProtectionOnce(stub, stub, false)
		assert.Empty(t, stub.closeLongs)
		assert.False(t, at.ProtectionMonitorHealth().OpenBlocked)
	})

	t.Run("sl_only alerts without closing or blocking", func(t *testing.T) {
		stub := &protectionMonitorStub{
			positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
			protections: []types.PositionProtection{
				{StopLoss: 0.48, Status: types.ProtectionStatusSLOnly, Reason: "no open take-profit order"},
			},
		}
		at := newMonitorTestTrader(stub)
		at.markSelfOpened("DOGE_USDT", "long")
		at.reconcileProtectionOnce(stub, stub, false)
		assert.Empty(t, stub.closeLongs)
		h := at.ProtectionMonitorHealth()
		assert.Equal(t, "warning", h.AlertLevel)
		assert.False(t, h.OpenBlocked)
		snap, ok := at.positionProtectionSnapshot(positionCacheKey("DOGE_USDT", "long"))
		require.True(t, ok)
		assert.Equal(t, types.ProtectionStatusSLOnly, snap.Status)
	})

	t.Run("unreadable protection blocks opens without closing", func(t *testing.T) {
		stub := &protectionMonitorStub{
			positions:     []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
			protectionErr: errors.New("gate timeout"),
		}
		at := newMonitorTestTrader(stub)
		at.markSelfOpened("DOGE_USDT", "long")
		at.reconcileProtectionOnce(stub, stub, false)
		assert.Empty(t, stub.closeLongs)
		h := at.ProtectionMonitorHealth()
		assert.Equal(t, "degraded", h.State)
		assert.Equal(t, "critical", h.AlertLevel)
		assert.True(t, h.OpenBlocked)
		assert.Equal(t, 1, h.ConsecutiveReadErrors)
		at.setCycleOpenBlockReason("")
		assert.Contains(t, at.effectiveOpenBlockReason(), "protection unreadable")

		stub.mu.Lock()
		stub.protectionErr = nil
		stub.protections = []types.PositionProtection{
			{StopLoss: 0.48, TakeProfit: 0.65, Status: types.ProtectionStatusBothActive, CoverageValid: true, Known: true},
		}
		stub.mu.Unlock()
		at.reconcileProtectionOnce(stub, stub, false)
		h = at.ProtectionMonitorHealth()
		assert.Equal(t, "running", h.State)
		assert.False(t, h.OpenBlocked)
		assert.Zero(t, h.ConsecutiveReadErrors)
	})
}

func TestProtectionMonitorRESTFallbackWhenWSDisconnected(t *testing.T) {
	stub := &protectionMonitorStub{
		positions:    []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
		subscribeErr: errors.New("ws handshake failed"),
		protections: []types.PositionProtection{
			{StopLoss: 0.48, TakeProfit: 0.65, Status: types.ProtectionStatusBothActive, CoverageValid: true, Known: true},
		},
	}
	at := newMonitorTestTrader(stub)
	at.markSelfOpened("DOGE_USDT", "long")

	stop := make(chan struct{})
	at.startProtectionMonitor(stop)

	require.Eventually(t, func() bool {
		h := at.ProtectionMonitorHealth()
		return h.WSState == "disconnected" && h.State == "degraded" && h.LastReconcileAtMs > 0
	}, 2*time.Second, 15*time.Millisecond)

	close(stop)
	at.monitorWg.Wait()
}

func TestProtectionMonitorIgnoresForeignPositions(t *testing.T) {
	stub := &protectionMonitorStub{
		positions: []map[string]interface{}{ownPosition("BTC_USDT", "long", 1)},
		protections: []types.PositionProtection{
			{Status: types.ProtectionStatusMissing, Reason: "no open stop-loss or take-profit"},
		},
	}
	at := newMonitorTestTrader(stub)
	// Do NOT mark self-opened and no DB record -> foreign/manual position (D40).
	at.reconcileProtectionOnce(stub, stub, false)
	assert.Empty(t, stub.closeLongs, "protection monitor must never touch foreign/manual positions")
	assert.False(t, at.ProtectionMonitorHealth().OpenBlocked)
	assert.Zero(t, stub.protectionCalls)
}

func TestProtectionMonitorInFlightAndOpenBlockPrecedence(t *testing.T) {
	t.Run("in-flight mutation skips reconciliation", func(t *testing.T) {
		stub := &protectionMonitorStub{
			positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
			protections: []types.PositionProtection{
				{Status: types.ProtectionStatusMissing, Reason: "cancel-before-create"},
			},
		}
		at := newMonitorTestTrader(stub)
		at.markSelfOpened("DOGE_USDT", "long")
		at.beginProtectionMutation("DOGE_USDT", "long")
		at.reconcileProtectionOnce(stub, stub, false)
		at.endProtectionMutation("DOGE_USDT", "long")
		assert.Empty(t, stub.closeLongs)
		assert.Zero(t, stub.protectionCalls)
		assert.False(t, at.ProtectionMonitorHealth().OpenBlocked)
	})

	t.Run("reset keeps cycle block and read failure keeps incident block", func(t *testing.T) {
		stub := &protectionMonitorStub{
			positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
			protections: []types.PositionProtection{
				{Status: types.ProtectionStatusTPOnly, TakeProfit: 0.65},
				{Status: types.ProtectionStatusTPOnly, TakeProfit: 0.65},
			},
		}
		at := newMonitorTestTrader(stub)
		at.markSelfOpened("DOGE_USDT", "long")
		at.setCycleOpenBlockReason("cycle safe mode")
		at.reconcileProtectionOnce(stub, stub, false)
		assert.Contains(t, at.ProtectionMonitorHealth().OpenBlockReason, "emergency-closed")

		at.recordProtectionReadFailure("timeout")
		assert.Contains(t, at.ProtectionMonitorHealth().OpenBlockReason, "emergency-closed")

		at.ResetProtectionOpenBlock()
		assert.True(t, at.ProtectionMonitorHealth().OpenBlocked)
		assert.Contains(t, at.ProtectionMonitorHealth().OpenBlockReason, "protection unreadable: timeout")
	})

	t.Run("already closed position does not latch incident block", func(t *testing.T) {
		stub := &protectionMonitorStub{
			positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)},
			protections: []types.PositionProtection{
				{Status: types.ProtectionStatusTPOnly, TakeProfit: 0.65},
				{Status: types.ProtectionStatusTPOnly, TakeProfit: 0.65},
			},
			closeErr: types.ErrPositionNotFound,
		}
		at := newMonitorTestTrader(stub)
		at.markSelfOpened("DOGE_USDT", "long")
		at.reconcileProtectionOnce(stub, stub, false)
		assert.False(t, at.ProtectionMonitorHealth().OpenBlocked)
		assert.Empty(t, at.monitorIncidentOpenBlock)
	})
}
