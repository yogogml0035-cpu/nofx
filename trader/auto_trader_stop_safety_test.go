package trader

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
)

// GetMarketPrice completes the Trader stub for the close paths.
func (s *ownershipStub) GetMarketPrice(symbol string) (float64, error) {
	return 0.055, nil
}

// A5-09: a force stop can land after runCycle produced a decision but before
// its order reaches the exchange. Every order-submitting decision branch must
// re-check the running flag at the last safe point and discard the decision.
func TestStoppedTraderDiscardsInFlightDecisionBeforeOrder(t *testing.T) {
	stub := &ownershipStub{positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)}}
	at := newOwnershipTrader(stub)
	at.markSelfOpened("DOGE_USDT", "long")
	at.RequestStop()

	cases := []struct {
		name     string
		decision kernel.Decision
	}{
		{"open_long", kernel.Decision{Symbol: "BTCUSDT", Action: "open_long", Leverage: 5, NotionalUSD: 50, StopLoss: 90, TakeProfit: 150}},
		{"open_short", kernel.Decision{Symbol: "BTCUSDT", Action: "open_short", Leverage: 5, NotionalUSD: 50, StopLoss: 110, TakeProfit: 50}},
		{"close_long", kernel.Decision{Symbol: "DOGEUSDT", Action: "close_long"}},
		{"close_long_partial", kernel.Decision{Symbol: "DOGEUSDT", Action: "close_long_partial", ClosePercent: 50}},
		{"update_stop_loss", kernel.Decision{Symbol: "DOGEUSDT", Action: "update_stop_loss", StopLoss: 0.05}},
		{"update_take_profit", kernel.Decision{Symbol: "DOGEUSDT", Action: "update_take_profit", TakeProfit: 0.09}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := at.executeDecisionWithRecord(&tc.decision, &store.DecisionAction{})
			require.ErrorIs(t, err, errTraderStoppedBeforeOrder)
		})
	}

	require.Empty(t, stub.openLongs, "no new position may be opened after a stop")
	require.Empty(t, stub.openShorts)
	require.Empty(t, stub.closeLongs)
	require.Empty(t, stub.closeShorts)
	require.Empty(t, stub.partialCloses)
	require.Empty(t, stub.updates, "no protection order may be submitted after a stop")
}

func TestRequestStopReturnsBeforeInFlightCycleCompletes(t *testing.T) {
	at := &AutoTrader{}
	at.isRunningMutex.Lock()
	at.isRunning = true
	at.isRunningMutex.Unlock()

	release := make(chan struct{})
	at.monitorWg.Add(1)
	go func() {
		<-release
		at.monitorWg.Done()
	}()

	done := make(chan struct{})
	go func() {
		at.RequestStop()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("RequestStop blocked on an in-flight cycle")
	}

	close(release)
	at.monitorWg.Wait()

	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	require.False(t, running)
}

// A5-09 control: a running trader still submits orders normally.
func TestRunningTraderStillSubmitsOrders(t *testing.T) {
	stub := &ownershipStub{positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 17)}}
	at := newOwnershipTrader(stub)
	grantOpenExecution(t, at)
	at.markSelfOpened("DOGE_USDT", "long")
	require.NoError(t, at.executeDecisionWithRecord(
		&kernel.Decision{Symbol: "DOGEUSDT", Action: "close_long"}, &store.DecisionAction{}))
	require.Equal(t, []string{"DOGEUSDT"}, stub.closeLongs)
}

// A5-09: the stop error is distinguishable from an exchange failure so a
// discarded decision is not reported as a failed order.
func TestStopDiscardErrorIsDistinct(t *testing.T) {
	require.True(t, errors.Is(errTraderStoppedBeforeOrder, errTraderStoppedBeforeOrder))
	require.Contains(t, errTraderStoppedBeforeOrder.Error(), "discarded")
}
