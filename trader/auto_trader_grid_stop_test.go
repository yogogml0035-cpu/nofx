package trader

import (
	"testing"

	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
	"nofx/trader/types"
)

// gridStopHook is a GridTrader stub whose GetPositions requests a stop, which
// simulates the stop landing inside checkTotalPositionLimit, after the grid
// loop's per-decision check but before PlaceLimitOrder (F2).
type gridStopHook struct {
	*ownershipStub
	at         *AutoTrader
	stopArmed  bool
	gridPlaced []*types.LimitOrderRequest
}

func (s *gridStopHook) GetPositions() ([]map[string]interface{}, error) {
	if s.stopArmed && s.at != nil {
		s.stopArmed = false
		s.at.RequestStop()
	}
	return s.ownershipStub.GetPositions()
}

func (s *gridStopHook) PlaceLimitOrder(req *types.LimitOrderRequest) (*types.LimitOrderResult, error) {
	s.gridPlaced = append(s.gridPlaced, req)
	return &types.LimitOrderResult{OrderID: "grid-stub", Symbol: req.Symbol, Price: req.Price, Quantity: req.Quantity, Status: "NEW"}, nil
}

func (s *gridStopHook) CancelOrder(symbol, orderID string) error { return nil }

func (s *gridStopHook) GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error) {
	return nil, nil, nil
}

// adapterStopHook implements only Trader (not GridTrader) so placeGridLimitOrder
// wraps it in GridTraderAdapter and falls back to conditional orders. It
// records those conditional submissions instead of touching an exchange.
type adapterStopHook struct {
	*ownershipStub
	at          *AutoTrader
	stopArmed   bool
	stopLosses  []types.LimitOrderRequest
	takeProfits []types.LimitOrderRequest
}

func (s *adapterStopHook) GetPositions() ([]map[string]interface{}, error) {
	if s.stopArmed && s.at != nil {
		s.stopArmed = false
		s.at.RequestStop()
	}
	return s.ownershipStub.GetPositions()
}

func (s *adapterStopHook) SetLeverage(symbol string, leverage int) error { return nil }

func (s *adapterStopHook) SetStopLoss(symbol, positionSide string, quantity, stopPrice float64) error {
	s.stopLosses = append(s.stopLosses, types.LimitOrderRequest{Symbol: symbol, Quantity: quantity, Price: stopPrice, PositionSide: positionSide})
	return nil
}

func (s *adapterStopHook) SetTakeProfit(symbol, positionSide string, quantity, takeProfitPrice float64) error {
	s.takeProfits = append(s.takeProfits, types.LimitOrderRequest{Symbol: symbol, Quantity: quantity, Price: takeProfitPrice, PositionSide: positionSide})
	return nil
}

func newGridStopTrader(traderImpl Trader) *AutoTrader {
	cfg := store.GetDefaultStrategyConfig("en")
	gridCfg := &store.GridStrategyConfig{Symbol: "BTCUSDT", GridCount: 5, TotalInvestment: 1000, Leverage: 5}
	cfg.StrategyType = "grid_trading"
	cfg.GridConfig = gridCfg
	at := &AutoTrader{
		id: "grid-stop-trader", name: "grid-stop", exchange: "gate", trader: traderImpl,
		config:         AutoTraderConfig{StrategyConfig: &cfg},
		strategyEngine: kernel.NewStrategyEngine(&cfg), initialBalance: 1000,
		positionFirstSeenTime: map[string]int64{}, peakPnLCache: map[string]float64{},
		isRunning: true,
	}
	at.gridState = &GridState{Config: gridCfg, IsInitialized: true, OrderBook: map[string]int{}}
	return at
}

// F2: a stop requested during the exchange read inside checkTotalPositionLimit
// must discard the grid limit order before it reaches the exchange.
func TestGridLimitOrderDiscardedAfterStopNative(t *testing.T) {
	stub := &ownershipStub{}
	hook := &gridStopHook{ownershipStub: stub}
	at := newGridStopTrader(hook)
	hook.at = at
	hook.stopArmed = true

	err := at.executeGridDecision(&kernel.Decision{Symbol: "BTCUSDT", Action: "place_buy_limit", Price: 100, Quantity: 1, LevelIndex: 0})
	require.ErrorIs(t, err, errTraderStoppedBeforeOrder)
	require.Empty(t, hook.gridPlaced, "a stopped grid must not submit a native limit order")
}

// F2 control: a running grid still submits exactly one order.
func TestGridLimitOrderSubmittedWhileRunningNative(t *testing.T) {
	stub := &ownershipStub{}
	hook := &gridStopHook{ownershipStub: stub}
	at := newGridStopTrader(hook)
	hook.at = at

	require.NoError(t, at.executeGridDecision(&kernel.Decision{Symbol: "BTCUSDT", Action: "place_buy_limit", Price: 100, Quantity: 1, LevelIndex: 0}))
	require.Len(t, hook.gridPlaced, 1)
}

// F2: the adapter fallback (conditional orders via SetStopLoss/SetTakeProfit)
// must also be discarded when the stop lands after the pre-check.
func TestGridLimitOrderDiscardedAfterStopAdapter(t *testing.T) {
	stub := &ownershipStub{}
	hook := &adapterStopHook{ownershipStub: stub}
	at := newGridStopTrader(hook)
	hook.at = at
	hook.stopArmed = true

	err := at.executeGridDecision(&kernel.Decision{Symbol: "BTCUSDT", Action: "place_buy_limit", Price: 100, Quantity: 1, LevelIndex: 0})
	require.ErrorIs(t, err, errTraderStoppedBeforeOrder)
	require.Empty(t, hook.stopLosses, "a stopped grid must not submit an adapter conditional order")
	require.Empty(t, hook.takeProfits)
}

// F2 control: the adapter fallback still submits its conditional order while
// running.
func TestGridLimitOrderSubmittedWhileRunningAdapter(t *testing.T) {
	stub := &ownershipStub{}
	hook := &adapterStopHook{ownershipStub: stub}
	at := newGridStopTrader(hook)
	hook.at = at

	require.NoError(t, at.executeGridDecision(&kernel.Decision{Symbol: "BTCUSDT", Action: "place_buy_limit", Price: 100, Quantity: 1, LevelIndex: 0}))
	require.Len(t, hook.stopLosses, 1, "BUY maps to a conditional stop-loss order")
	require.Empty(t, hook.takeProfits)
}
