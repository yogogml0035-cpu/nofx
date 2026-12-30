package trader

import (
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
	"nofx/trader/types"
)

type adapterOnlyGridStub struct {
	*ownershipStub
	stopLosses   []types.LimitOrderRequest
	takeProfits  []types.LimitOrderRequest
	leverageCall int
}

func (s *adapterOnlyGridStub) SetLeverage(symbol string, leverage int) error {
	s.leverageCall++
	return nil
}

func (s *adapterOnlyGridStub) SetStopLoss(symbol, positionSide string, quantity, stopPrice float64) error {
	s.stopLosses = append(s.stopLosses, types.LimitOrderRequest{
		Symbol: symbol, Quantity: quantity, Price: stopPrice, PositionSide: positionSide,
	})
	return nil
}

func (s *adapterOnlyGridStub) SetTakeProfit(symbol, positionSide string, quantity, takeProfitPrice float64) error {
	s.takeProfits = append(s.takeProfits, types.LimitOrderRequest{
		Symbol: symbol, Quantity: quantity, Price: takeProfitPrice, PositionSide: positionSide,
	})
	return nil
}

func newGridStopTrader(traderImpl Trader) *AutoTrader {
	cfg := store.GetDefaultStrategyConfig("en")
	gridCfg := &store.GridStrategyConfig{
		Symbol: "DOGEUSDT", GridCount: 5, TotalInvestment: 500, Leverage: 10, StopLossPct: 5,
	}
	cfg.StrategyType = "grid_trading"
	cfg.GridConfig = gridCfg
	at := &AutoTrader{
		id: "grid-stop-trader", name: "grid-stop", exchange: "gate", trader: traderImpl,
		config:         AutoTraderConfig{StrategyConfig: &cfg},
		strategyEngine: kernel.NewStrategyEngine(&cfg), initialBalance: 1000,
		positionFirstSeenTime: map[string]int64{}, peakPnLCache: map[string]float64{},
		isRunning: true,
	}
	at.gridState = &GridState{
		Config: gridCfg, IsInitialized: true, OrderBook: map[string]int{},
		Levels: []kernel.GridLevelInfo{{
			Index: 0, Price: 100, Side: "buy", State: "empty", AllocatedUSD: 100,
		}},
	}
	return at
}

func TestGridAdapterCannotSimulateLimitOrderWithProtectionOrders(t *testing.T) {
	hook := &adapterOnlyGridStub{ownershipStub: &ownershipStub{}}
	at := newGridStopTrader(hook)

	err := at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "native_limit")
	assert.Empty(t, hook.stopLosses, "stop-loss orders are never used to simulate a limit order")
	assert.Empty(t, hook.takeProfits, "take-profit orders are never used to simulate a limit order")
	assert.Zero(t, hook.leverageCall, "an unproven adapter receives no settings write either")
}

func TestGridNativeStopRaceDiscardsDecisionBeforeOutbound(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	var once sync.Once
	stub.onGetPositions = func() {
		once.Do(at.RequestStop)
	}

	err := at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	})
	require.ErrorIs(t, err, errTraderStoppedBeforeOrder)
	assert.Empty(t, stub.placeRequests, "a stop between risk read and send produces zero outbound orders")
}

func TestGridExecutionSourceHasNoFakeLimitOrContractBatchCancelPath(t *testing.T) {
	for _, path := range []string{
		"auto_trader_grid.go", "auto_trader_grid_levels.go",
		"auto_trader_grid_orders.go", "auto_trader_grid_regime.go",
	} {
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		text := string(raw)
		for _, forbidden := range []string{
			"NewGridTraderAdapter", "CancelAllOrders(", "SetStopLoss(", "SetTakeProfit(",
		} {
			assert.NotContains(t, text, forbidden, "%s must not reach fake limit or batch cancel", path)
		}
	}
}
