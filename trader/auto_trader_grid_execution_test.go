package trader

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
	gateadapter "nofx/trader/gate"
	"nofx/trader/types"
)

type gridOrderState struct {
	OrderID   string
	Symbol    string
	Side      string
	Price     float64
	Quantity  float64
	Filled    float64
	Remaining float64
	Fee       float64
	Status    string
	Fills     []map[string]interface{}
}

type gridExecutionStub struct {
	types.Trader

	mu sync.Mutex

	spec gateadapter.ContractSpec

	positionQuantity float64
	positionEntry    float64
	positionSide     string
	balance          float64

	order           *gridOrderState
	orders          []*gridOrderState
	placeRequests   []*types.LimitOrderRequest
	cancelRequests  [][2]string
	batchCancelCall int
	marginModeCalls int
	leverageCalls   int
	marginCalls     int
	marginCross     bool
	marginLeverage  int
	marginErr       error

	autoPartialFilled float64
	placeErr          error
	rejectPriceAbove  float64
	cancelErr         error
	cancelErrors      map[string]error
	statusErr         error
	openOrdersErr     error
	positionsErr      error
	protectionErr     error
	updateProtectErr  error

	stopLoss   float64
	takeProfit float64
	protected  bool

	protectionUpdates    []types.ProtectionUpdateRequest
	closeCalls           []string
	requests             []string
	onGetPositions       func()
	stopLossLimitCalls   int
	takeProfitLimitCalls int
}

func newGridExecutionStub(t *testing.T) *gridExecutionStub {
	t.Helper()
	spec, err := gateadapter.NewContractSpec("DOGE_USDT", "1", "1", "10000", "10000", "0.1", true)
	require.NoError(t, err)
	return &gridExecutionStub{
		spec: spec, balance: 1000, positionSide: "long",
	}
}

func (s *gridExecutionStub) record(request string) {
	s.mu.Lock()
	s.requests = append(s.requests, request)
	s.mu.Unlock()
}

func (s *gridExecutionStub) GetContractSpec(symbol string) (gateadapter.ContractSpec, error) {
	s.record("get_contract_spec")
	return s.spec, nil
}

func (s *gridExecutionStub) GetBalance() (map[string]interface{}, error) {
	s.record("get_balance")
	s.mu.Lock()
	balance := s.balance
	s.mu.Unlock()
	return map[string]interface{}{
		types.BalanceKeyPrincipal:     balance,
		types.BalanceKeyUnrealizedPnL: 0.0,
		types.BalanceKeyAvailable:     balance,
	}, nil
}

func (s *gridExecutionStub) GetPositions() ([]map[string]interface{}, error) {
	s.record("get_positions")
	if s.onGetPositions != nil {
		s.onGetPositions()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.positionsErr != nil {
		return nil, s.positionsErr
	}
	if s.positionQuantity == 0 {
		return []map[string]interface{}{}, nil
	}
	qty := s.positionQuantity
	if s.positionSide == "short" {
		qty = -qty
	}
	return []map[string]interface{}{{
		"symbol": "DOGE_USDT", "side": s.positionSide, "positionAmt": qty,
		"entryPrice": s.positionEntry, "markPrice": s.positionEntry,
	}}, nil
}

func (s *gridExecutionStub) GetOpenOrders(symbol string) ([]types.OpenOrder, error) {
	s.record("get_open_orders")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.openOrdersErr != nil {
		return nil, s.openOrdersErr
	}
	var result []types.OpenOrder
	for _, order := range s.orders {
		if order.Symbol != symbol && order.Symbol != "DOGE_USDT" {
			continue
		}
		if order.Status == "CANCELED" || order.Status == "FILLED" || order.Remaining == 0 {
			continue
		}
		result = append(result, types.OpenOrder{
			OrderID: order.OrderID, Symbol: order.Symbol, Side: order.Side,
			Type: "LIMIT", Price: order.Price, Quantity: order.Quantity, Status: "NEW",
		})
	}
	return result, nil
}

func (s *gridExecutionStub) GetMarketPrice(symbol string) (float64, error) {
	s.record("get_market_price")
	return 100, nil
}

func (s *gridExecutionStub) PlaceLimitOrder(req *types.LimitOrderRequest) (*types.LimitOrderResult, error) {
	s.record("place_limit")
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := *req
	s.placeRequests = append(s.placeRequests, &copied)
	if s.placeErr != nil {
		return nil, s.placeErr
	}
	if s.rejectPriceAbove > 0 && req.Price > s.rejectPriceAbove {
		return nil, errors.New("exchange rejected limit price")
	}
	orderID := fmt.Sprintf("91%03d", len(s.orders)+1)
	status := "NEW"
	filled := 0.0
	remaining := req.Quantity
	var fills []map[string]interface{}
	if s.autoPartialFilled > 0 && s.autoPartialFilled < req.Quantity {
		filled = s.autoPartialFilled
		remaining -= filled
		s.positionQuantity = filled
		s.positionEntry = req.Price
		s.positionSide = "long"
		if req.Side == "SELL" {
			s.positionSide = "short"
		}
		status = "PARTIALLY_FILLED"
		fills = append(fills, map[string]interface{}{
			"tradeId": "fill-" + orderID, "price": req.Price, "quantity": filled,
			"rawQuantity": fmt.Sprintf("%.8f", filled), "rawPrice": fmt.Sprintf("%.8f", req.Price),
			"fee": -0.01 * filled, "rawFee": fmt.Sprintf("%.8f", -0.01*filled),
			"feeSign": -1, "execTimeNs": time.Now().UnixNano(), "role": "maker",
		})
	}
	order := &gridOrderState{
		OrderID: orderID, Symbol: req.Symbol, Side: req.Side, Price: req.Price,
		Quantity: req.Quantity, Filled: filled, Remaining: remaining,
		Fee: -0.01 * filled, Status: status, Fills: fills,
	}
	s.order = order
	s.orders = append(s.orders, order)
	return &types.LimitOrderResult{
		OrderID: orderID, ClientID: req.ClientID, Symbol: req.Symbol, Side: req.Side,
		Price: req.Price, Quantity: req.Quantity, Status: status,
	}, nil
}

func (s *gridExecutionStub) CancelOrder(symbol, orderID string) error {
	s.record("cancel_order")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelRequests = append(s.cancelRequests, [2]string{symbol, orderID})
	if s.cancelErr != nil {
		return s.cancelErr
	}
	if s.cancelErrors != nil {
		if err := s.cancelErrors[orderID]; err != nil {
			return err
		}
	}
	for _, order := range s.orders {
		if order.OrderID == orderID && order.Symbol == symbol {
			order.Status = "CANCELED"
			order.Remaining = 0
			return nil
		}
	}
	return errors.New("order not found")
}

func (s *gridExecutionStub) GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error) {
	return nil, nil, nil
}

func (s *gridExecutionStub) GetGridOrderStatus(symbol, orderID string) (map[string]interface{}, error) {
	s.record("get_grid_order_status")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.statusErr != nil {
		return nil, s.statusErr
	}
	for _, order := range s.orders {
		if order.OrderID != orderID {
			continue
		}
		return map[string]interface{}{
			"orderId": order.OrderID, "symbol": order.Symbol, "side": order.Side,
			"status": order.Status, "price": order.Price, "quantity": order.Quantity,
			"executedQty": order.Filled, "remainingQty": order.Remaining,
			"avgPrice": order.Price, "commission": order.Fee, "feeCurrency": "USDT",
			"fills": append([]map[string]interface{}(nil), order.Fills...),
		}, nil
	}
	return nil, errors.New("order not found")
}

func (s *gridExecutionStub) PositionProtection(symbol, side string) (types.PositionProtection, error) {
	s.record("position_protection")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.protectionErr != nil {
		return types.PositionProtection{}, s.protectionErr
	}
	hasSL := s.stopLoss > 0
	hasTP := s.takeProfit > 0
	status := types.EvaluateProtectionStatus(hasSL, hasTP)
	return types.PositionProtection{
		StopLoss: s.stopLoss, TakeProfit: s.takeProfit,
		Status: status, CoverageValid: s.protected && hasSL && hasTP, Known: hasSL && hasTP,
		PositionQuantity: s.positionQuantity,
	}, nil
}

func (s *gridExecutionStub) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	s.record("update_protection:" + string(req.Kind))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.protectionUpdates = append(s.protectionUpdates, req)
	if s.updateProtectErr != nil {
		return types.ProtectionUpdateResult{}, s.updateProtectErr
	}
	switch req.Kind {
	case types.ProtectionStopLoss:
		s.stopLoss = req.Price
	case types.ProtectionTakeProfit:
		s.takeProfit = req.Price
	}
	if s.stopLoss > 0 && s.takeProfit > 0 {
		s.protected = true
	}
	return types.ProtectionUpdateResult{
		OrderID: "prot-" + string(req.Kind), EffectiveOrderID: "prot-" + string(req.Kind),
		Kind: req.Kind, NewPrice: req.Price, Status: "applied",
	}, nil
}

func (s *gridExecutionStub) ApplyMarginSettings(symbol string, isCrossMargin bool, leverage int) error {
	s.record("apply_margin_settings")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marginCalls++
	s.marginCross = isCrossMargin
	s.marginLeverage = leverage
	return s.marginErr
}

func (s *gridExecutionStub) SetMarginMode(symbol string, isCrossMargin bool) error {
	s.record("set_margin_mode")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marginModeCalls++
	return nil
}

func (s *gridExecutionStub) SetLeverage(symbol string, leverage int) error {
	s.record("set_leverage")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.leverageCalls++
	return nil
}

func (s *gridExecutionStub) SetStopLoss(symbol, positionSide string, quantity, stopPrice float64) error {
	s.record("set_stop_loss")
	s.mu.Lock()
	s.stopLossLimitCalls++
	s.mu.Unlock()
	return nil
}

func (s *gridExecutionStub) SetTakeProfit(symbol, positionSide string, quantity, takeProfitPrice float64) error {
	s.record("set_take_profit")
	s.mu.Lock()
	s.takeProfitLimitCalls++
	s.mu.Unlock()
	return nil
}

func (s *gridExecutionStub) CancelAllOrders(symbol string) error {
	s.record("cancel_all_orders")
	s.mu.Lock()
	s.batchCancelCall++
	s.mu.Unlock()
	return nil
}

func (s *gridExecutionStub) CloseLong(symbol string, quantity float64) (map[string]interface{}, error) {
	s.record("close_long")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeCalls = append(s.closeCalls, "long")
	return map[string]interface{}{"orderId": "close-long"}, nil
}

func (s *gridExecutionStub) CloseShort(symbol string, quantity float64) (map[string]interface{}, error) {
	s.record("close_short")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeCalls = append(s.closeCalls, "short")
	return map[string]interface{}{"orderId": "close-short"}, nil
}

func newGridExecutionTestTrader(t *testing.T, stub Trader) (*AutoTrader, *store.Store) {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "grid-execution.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	cfg := store.GetDefaultStrategyConfig("en")
	gridCfg := &store.GridStrategyConfig{
		Symbol: "DOGEUSDT", GridCount: 5, TotalInvestment: 500, Leverage: 10,
		UpperPrice: 120, LowerPrice: 80, UseATRBounds: false,
		Distribution: "uniform", StopLossPct: 5, MaxDrawdownPct: 100,
	}
	cfg.StrategyType = "grid_trading"
	cfg.GridConfig = gridCfg
	at := &AutoTrader{
		id: "grid-1", name: "grid-test", exchange: "gate", exchangeID: "ex-grid",
		userID: "user-grid", trader: stub, store: st,
		config:         AutoTraderConfig{StrategyConfig: &cfg, IsCrossMargin: false},
		strategyRef:    store.RunStrategyRef{Version: 1},
		initialBalance: 1000, isRunning: true,
		positionFirstSeenTime: map[string]int64{}, peakPnLCache: map[string]float64{},
	}
	at.SetAccountKey("acct-grid")
	at.SetRunBatch(7)
	_, err = st.AccountExecution().Grant("acct-grid", "user-grid", "grid-1", false, time.Now().UTC(), 0)
	require.NoError(t, err)
	at.gridState = &GridState{
		Config: gridCfg, IsInitialized: true,
		UpperPrice: 120, LowerPrice: 80, GridSpacing: 10,
		Levels: []kernel.GridLevelInfo{{
			Index: 0, Price: 100, Side: "buy", State: "empty", AllocatedUSD: 100,
		}},
		OrderBook:        map[string]int{},
		CurrentDirection: "neutral",
	}
	return at, st
}

func restartGridExecutionTrader(t *testing.T, stub *gridExecutionStub, st *store.Store) *AutoTrader {
	t.Helper()
	cfg := store.GetDefaultStrategyConfig("en")
	gridCfg := &store.GridStrategyConfig{
		Symbol: "DOGEUSDT", GridCount: 5, TotalInvestment: 500, Leverage: 10,
		UpperPrice: 120, LowerPrice: 80, UseATRBounds: false,
		Distribution: "uniform", StopLossPct: 5, MaxDrawdownPct: 100,
	}
	cfg.StrategyType = "grid_trading"
	cfg.GridConfig = gridCfg
	at := &AutoTrader{
		id: "grid-1", name: "grid-test", exchange: "gate", exchangeID: "ex-grid",
		userID: "user-grid", trader: stub, store: st,
		config:         AutoTraderConfig{StrategyConfig: &cfg, IsCrossMargin: false},
		strategyRef:    store.RunStrategyRef{Version: 1},
		initialBalance: 1000, isRunning: true,
		positionFirstSeenTime: map[string]int64{}, peakPnLCache: map[string]float64{},
	}
	at.SetAccountKey("acct-grid")
	at.SetRunBatch(7)
	return at
}

func TestGridNativeLimitPartialFillCancelRecordsRemainderAndProtectsOnce(t *testing.T) {
	stub := newGridExecutionStub(t)
	stub.autoPartialFilled = 4
	at, st := newGridExecutionTestTrader(t, stub)

	err := at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", Price: 99.94, Quantity: 99, LevelIndex: 0,
	})
	require.NoError(t, err)

	require.Len(t, stub.placeRequests, 1)
	req := stub.placeRequests[0]
	assert.InDelta(t, 100.0, req.Price, 1e-12, "grid recomputes and aligns the cell price")
	assert.InDelta(t, 10.0, req.Quantity, 1e-12, "grid recomputes contracts from allocation and leverage")
	assert.NotEmpty(t, req.ClientID, "stable client action id is submitted")

	in := []store.ExecutionIntent{}
	require.NoError(t, st.GormDB().Find(&in).Error)
	require.Len(t, in, 1, "native limit order is submitted through one execution intent")
	assert.InDelta(t, 10.0, in[0].RequestedQuantity, 1e-12)
	assert.Equal(t, "91001", in[0].ExchangeOrderID)

	var fills []store.TraderFill
	require.NoError(t, st.GormDB().Where("exchange_order_id = ?", "91001").Find(&fills).Error)
	require.Len(t, fills, 1, "partial fill is registered in the evidence ledger")
	assert.InDelta(t, 4.0, fills[0].Quantity, 1e-12)
	assert.InDelta(t, 0.04, fills[0].Commission, 1e-12)
	assert.InDelta(t, -0.04, fills[0].FeeSigned, 1e-12)
	assert.Equal(t, in[0].ID, fills[0].OperationID)

	require.Len(t, stub.protectionUpdates, 2, "both stop loss and take profit protect the filled base")
	assert.Equal(t, types.ProtectionStopLoss, stub.protectionUpdates[0].Kind)
	assert.Equal(t, types.ProtectionTakeProfit, stub.protectionUpdates[1].Kind)

	err = at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "cancel_order", OrderID: "91001",
	})
	require.NoError(t, err)
	require.Equal(t, [][2]string{{"DOGEUSDT", "91001"}}, stub.cancelRequests)
	assert.Zero(t, stub.batchCancelCall, "cancel uses the confirmed external id, never a contract batch")

	var action store.GridExecutionAction
	require.NoError(t, st.GormDB().Where("exchange_order_id = ?", "91001").First(&action).Error)
	assert.Equal(t, store.GridStageCancelled, action.Stage)
	assert.Equal(t, in[0].ID, action.OperationID)
	assert.InDelta(t, 4.0, action.FilledQuantity, 1e-12)
	assert.InDelta(t, 0.0, action.RemainingQuantity, 1e-12, "the unfilled remainder is cancelled")

	intent, err := st.ExecutionIntent().GetByExchangeOrderID("acct-grid", "grid-1", "91001")
	require.NoError(t, err)
	require.NotNil(t, intent)
	assert.InDelta(t, 4.0, intent.FilledQuantity, 1e-12)
	assert.InDelta(t, -0.04, intent.Fee, 1e-12)

	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "cancel_order", OrderID: "91001",
	}))
	assert.Len(t, stub.cancelRequests, 1, "a repeated cancel after final state is a no-op")
	require.NoError(t, st.GormDB().Where("exchange_order_id = ?", "91001").Find(&fills).Error)
	assert.Len(t, fills, 1, "fill and fee are counted exactly once")
}

func TestGridCancelScopesToOwnConfirmedOrderIDsOnly(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	at.gridState.Levels = append(at.gridState.Levels, kernel.GridLevelInfo{
		Index: 1, Price: 110, Side: "sell", State: "empty", AllocatedUSD: 100,
	})

	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	}))
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_sell_limit", LevelIndex: 1,
	}))
	require.Len(t, stub.orders, 2)
	ownIDs := []string{stub.orders[0].OrderID, stub.orders[1].OrderID}

	stub.mu.Lock()
	stub.orders = append(stub.orders,
		&gridOrderState{OrderID: "manual-1", Symbol: "DOGEUSDT", Side: "BUY", Price: 100, Quantity: 3, Remaining: 3, Status: "NEW"},
		&gridOrderState{OrderID: "other-1", Symbol: "DOGEUSDT", Side: "SELL", Price: 110, Quantity: 2, Remaining: 2, Status: "NEW"},
	)
	stub.mu.Unlock()
	require.NoError(t, st.Grid().SaveGridExecutionAction(&store.GridExecutionAction{
		ActionID: "other-trader-action", AccountKey: "acct-grid", TraderID: "grid-2",
		RunID: 7, GridID: "other-grid", CellIndex: 0, ClientOrderID: "g23-otherowner",
		ExchangeOrderID: "other-1", Symbol: "DOGEUSDT", Side: "SELL", Action: "open_short",
		Stage: store.GridStageOpen, Price: 110, RequestedQuantity: 2, RemainingQuantity: 2,
		RiskReserved: 20, RiskIncreasing: true,
	}))

	err := at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "cancel_order", OrderID: "manual-1",
	})
	require.Error(t, err)
	assert.Empty(t, stub.cancelRequests, "an unowned manual order id is never cancelled")

	err = at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "cancel_order", OrderID: "other-1",
	})
	require.Error(t, err)
	assert.Empty(t, stub.cancelRequests, "another trader's order id is never cancelled")

	require.NoError(t, at.cancelAllGridOrders())
	require.Len(t, stub.cancelRequests, 2, "only the two own grid orders are cancelled individually")
	assert.ElementsMatch(t, [][2]string{
		{"DOGEUSDT", ownIDs[0]}, {"DOGEUSDT", ownIDs[1]},
	}, stub.cancelRequests)
	assert.Zero(t, stub.batchCancelCall, "contract-level batch cancel is never used")
	for _, request := range stub.cancelRequests {
		assert.NotEqual(t, "manual-1", request[1])
		assert.NotEqual(t, "other-1", request[1])
	}
	assert.Equal(t, "CANCELED", stub.orders[0].Status)
	assert.Equal(t, "CANCELED", stub.orders[1].Status)
	assert.Equal(t, "NEW", stub.orders[2].Status, "manual order remains resting")
	assert.Equal(t, "NEW", stub.orders[3].Status, "other trader order remains resting")
}

func TestGridCancelRaceFillIsCountedAndProtectedExactlyOnce(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	}))
	require.Len(t, stub.orders, 1)
	orderID := stub.orders[0].OrderID
	stub.cancelErr = errors.New("timeout waiting for cancel acknowledgement")

	err := at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "cancel_order", OrderID: orderID,
	})
	require.Error(t, err)
	action, err := st.Grid().LoadGridExecutionAction(at.gridActionIDForOrder(t, orderID))
	require.NoError(t, err)
	require.NotNil(t, action)
	assert.Equal(t, store.GridStageCancelPending, action.Stage, "a timeout is pending, not success")

	// The cancel acknowledgement timed out, but the exchange later proves that
	// the order filled 4 and cancelled the rest.
	execNs := time.Now().UnixNano()
	stub.mu.Lock()
	stub.orders[0].Status = "CANCELED"
	stub.orders[0].Filled = 4
	stub.orders[0].Remaining = 6
	stub.orders[0].Fee = -0.04
	stub.orders[0].Fills = []map[string]interface{}{{
		"tradeId": "race-fill-1", "price": 100.0, "quantity": 4.0,
		"rawPrice": "100", "rawQuantity": "4", "fee": -0.04, "rawFee": "-0.04",
		"feeSign": -1, "execTimeNs": execNs, "role": "maker",
	}}
	stub.positionQuantity = 4
	stub.positionEntry = 100
	stub.mu.Unlock()

	require.NoError(t, at.reconcileGridAction(action.ActionID))
	action, err = st.Grid().LoadGridExecutionAction(action.ActionID)
	require.NoError(t, err)
	assert.Equal(t, store.GridStageCancelled, action.Stage)
	assert.InDelta(t, 4, action.FilledQuantity, 1e-12)
	assert.InDelta(t, 0, action.RemainingQuantity, 1e-12, "remaining means still active after the remainder is cancelled")
	assert.InDelta(t, -0.04, action.Fee, 1e-12)
	require.Len(t, stub.protectionUpdates, 2)
	intent, err := st.ExecutionIntent().GetByExchangeOrderID("acct-grid", "grid-1", orderID)
	require.NoError(t, err)
	require.NotNil(t, intent)
	assert.InDelta(t, 4, intent.FilledQuantity, 1e-12)
	assert.InDelta(t, -0.04, intent.Fee, 1e-12)

	// A duplicate readback of the same fill and fee changes nothing.
	require.NoError(t, at.reconcileGridAction(action.ActionID))
	var fills []store.TraderFill
	require.NoError(t, st.GormDB().Where("exchange_order_id = ?", orderID).Find(&fills).Error)
	require.Len(t, fills, 1)
	assert.InDelta(t, 4, fills[0].Quantity, 1e-12)
	assert.InDelta(t, -0.04, fills[0].FeeSigned, 1e-12)
	assert.Len(t, stub.protectionUpdates, 2, "an already valid protection is not re-created")
}

func TestGridSettingsRequireAllAffectedPositionsAndOrdersAuthorized(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	now := time.Now().UTC().UnixMilli()
	lifecycle, err := st.PositionManagement().ObservePosition(
		"acct-grid", "DOGEUSDT", "long", 2, 100, 100, now, store.LifecycleOriginManual, 0, now)
	require.NoError(t, err)
	_, err = st.PositionManagement().SetRestrictionTx(
		st.GormDB(), lifecycle.ID, store.LifecycleRestrictionManualOnly, 0, lifecycle.Revision)
	require.NoError(t, err)
	stub.positionQuantity = 2
	stub.positionEntry = 100
	stub.positionSide = "long"
	stub.orders = []*gridOrderState{{
		OrderID: "manual-1", Symbol: "DOGEUSDT", Side: "BUY",
		Price: 100, Quantity: 3, Remaining: 3, Status: "NEW",
	}}

	err = at.applyMarginSettings("DOGEUSDT", 10)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "manual")
	assert.Zero(t, stub.marginCalls, "a manual position blocks every settings write")
	assert.Zero(t, stub.marginModeCalls)
	assert.Zero(t, stub.leverageCalls)
	assert.Zero(t, stub.batchCancelCall)

	// Even with no position, an unowned live order is unresolved
	// responsibility on the same contract and still blocks the setting.
	stub.positionQuantity = 0
	err = at.applyMarginSettings("DOGEUSDT", 10)
	require.Error(t, err)
	assert.Zero(t, stub.marginCalls, "an unowned open order blocks every settings write")

	stub.orders = nil
	require.NoError(t, at.applyMarginSettings("DOGEUSDT", 10))
	assert.Equal(t, 1, stub.marginCalls, "a clean contract may apply the requested settings once")
	assert.Equal(t, 10, stub.marginLeverage)
	assert.False(t, stub.marginCross)
}

func TestGridPartialFailureRoundIsPersistedAndDoesNotRefillDuplicates(t *testing.T) {
	stub := newGridExecutionStub(t)
	stub.rejectPriceAbove = 105
	at, st := newGridExecutionTestTrader(t, stub)
	at.gridState.Levels = append(at.gridState.Levels, kernel.GridLevelInfo{
		Index: 1, Price: 110, Side: "sell", State: "empty", AllocatedUSD: 100,
	})

	decisions := []kernel.Decision{
		{Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0},
		{Symbol: "DOGEUSDT", Action: "place_sell_limit", LevelIndex: 1},
	}
	round := at.executeGridDecisions(decisions)
	assert.Equal(t, store.GridRoundPartialFailed, round.Status)
	assert.Equal(t, 1, round.AcceptedCount)
	assert.Equal(t, 1, round.RejectedCount)
	assert.Zero(t, round.UnknownCount)
	require.Len(t, round.Actions, 2)
	assert.Equal(t, store.GridStageAccepted, round.Actions[0].Status)
	assert.Equal(t, store.GridStageRejected, round.Actions[1].Status)
	require.Len(t, stub.placeRequests, 2, "each cell submitted exactly one attempt")

	saved, err := st.Grid().LoadGridExecutionRound(round.RoundID)
	require.NoError(t, err)
	require.NotNil(t, saved, "the round outcome is persisted, not only logged")
	assert.Equal(t, store.GridRoundPartialFailed, saved.Status)
	assert.Equal(t, 1, saved.AcceptedCount)
	assert.Equal(t, 1, saved.RejectedCount)
	assert.NotEmpty(t, saved.ActionsJSON)

	// Replaying the same round after restart must inspect the existing stable
	// action ids and never submit a second live order for the accepted cell.
	replay := at.executeGridDecisions(decisions)
	assert.Len(t, stub.placeRequests, 2, "replaying an accepted cell does not submit a duplicate refill")
	assert.NotEqual(t, store.GridRoundSucceeded, replay.Status)
}

func TestGridProtectionGapStopsRiskAndCancelsOnlyOwnRemainingOrders(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	at.gridState.Levels = append(at.gridState.Levels,
		kernel.GridLevelInfo{Index: 1, Price: 110, Side: "sell", State: "empty", AllocatedUSD: 100},
		kernel.GridLevelInfo{Index: 2, Price: 90, Side: "buy", State: "empty", AllocatedUSD: 100},
	)

	// One own unfilled risk-increasing order already rests on the exchange.
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_sell_limit", LevelIndex: 1,
	}))
	require.Len(t, stub.orders, 1)
	restingID := stub.orders[0].OrderID

	// A second cell fills 4, but protection cannot be established for the
	// resulting net position.
	stub.autoPartialFilled = 4
	stub.updateProtectErr = errors.New("protection order was rejected")
	err := at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	})
	require.Error(t, err)
	assert.True(t, at.gridState.ProtectionBlocked)
	assert.Contains(t, err.Error(), "protection gap")

	require.Contains(t, stub.cancelRequests, [2]string{"DOGEUSDT", restingID},
		"a protection gap cancels only this grid's unfilled risk-increasing order")
	assert.Empty(t, stub.closeCalls, "a protection gap does not silently close or alter the position")
	assert.Zero(t, stub.batchCancelCall)

	fillActionID := at.gridActionIDForOrder(t, stub.orders[1].OrderID)
	var checks []store.GridProtectionCheck
	require.NoError(t, st.GormDB().Where("action_id = ?", fillActionID).Find(&checks).Error)
	require.NotEmpty(t, checks)
	assert.True(t, checks[len(checks)-1].Gap)
	assert.Equal(t, store.GridProtectionCheckBlocked, checks[len(checks)-1].Status)
	assert.Contains(t, checks[len(checks)-1].ActionTaken, "blocked_risk_increase")

	before := len(stub.placeRequests)
	err = at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 2,
	})
	require.ErrorIs(t, err, errGridProtectionGap)
	assert.Len(t, stub.placeRequests, before, "no further risk-increasing order is submitted")
}

func TestGridStopScopePersistsPerOrderStatusesAndKeepsProtection(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	at.gridState.Levels = append(at.gridState.Levels,
		kernel.GridLevelInfo{Index: 1, Price: 110, Side: "sell", State: "empty", AllocatedUSD: 100},
		kernel.GridLevelInfo{Index: 2, Price: 120, Side: "sell", State: "empty", AllocatedUSD: 100},
	)
	stub.autoPartialFilled = 4
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	}))
	stub.autoPartialFilled = 0
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_sell_limit", LevelIndex: 1,
	}))
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_sell_limit", LevelIndex: 2,
	}))
	require.Len(t, stub.orders, 3)
	ownOrders := []string{stub.orders[0].OrderID, stub.orders[1].OrderID, stub.orders[2].OrderID}
	protectionUpdates := len(stub.protectionUpdates)

	stub.mu.Lock()
	stub.orders = append(stub.orders,
		&gridOrderState{OrderID: "manual-stop-1", Symbol: "DOGEUSDT", Side: "BUY", Price: 100, Quantity: 2, Remaining: 2, Status: "NEW"},
	)
	stub.cancelErrors = map[string]error{
		ownOrders[1]: errors.New("exchange rejected cancel"),
		ownOrders[2]: errors.New("timeout waiting for cancel acknowledgement"),
	}
	stub.mu.Unlock()
	_, _, err := st.StopOperation().GetOrCreate(&store.StopOperation{
		ID: "op-grid-stop", UserID: "user-grid", TraderID: "grid-1",
		AccountKey: "acct-grid", RunID: 7, Status: store.StopOperationSucceeded,
	})
	require.NoError(t, err)

	scope := at.GridStopScope()
	assert.Equal(t, "grid-1", scope.TraderID)
	assert.Equal(t, int64(7), scope.RunID)
	assert.Equal(t, "DOGEUSDT", scope.Symbol)
	assert.ElementsMatch(t, ownOrders, scope.CancelOwnUnfilledRiskIncreasingOrderIDs)
	assert.True(t, scope.KeepsPositions)
	assert.True(t, scope.KeepsProtection)
	assert.True(t, scope.InFlightMayStillFill)
	assert.NotContains(t, scope.CancelOwnUnfilledRiskIncreasingOrderIDs, "manual-stop-1")

	result, err := at.CancelGridForStop("op-grid-stop")
	require.Error(t, err, "failed and pending cancels keep the stop result non-successful")
	require.Len(t, result.CancelItems, 3)
	statusByOrder := map[string]string{}
	for _, item := range result.CancelItems {
		statusByOrder[item.OrderID] = item.Status
	}
	assert.Equal(t, store.GridCancelStatusCancelled, statusByOrder[ownOrders[0]])
	assert.Equal(t, store.GridCancelStatusFailed, statusByOrder[ownOrders[1]])
	assert.Equal(t, store.GridCancelStatusPending, statusByOrder[ownOrders[2]])
	assert.Empty(t, stub.closeCalls, "positions are kept")
	assert.Len(t, stub.protectionUpdates, protectionUpdates, "protection orders are kept")
	assert.Zero(t, stub.batchCancelCall)
	require.Len(t, stub.cancelRequests, 3, "every own unfilled order is attempted, including failed and pending ones")
	for _, req := range stub.cancelRequests {
		assert.Contains(t, ownOrders, req[1])
	}
	assert.Equal(t, "NEW", stub.orders[len(stub.orders)-1].Status, "manual order is untouched")

	op, err := st.StopOperation().Get("op-grid-stop")
	require.NoError(t, err)
	var stored []store.GridCancelItem
	require.NoError(t, json.Unmarshal([]byte(op.CancelItems), &stored))
	assert.Len(t, stored, 3)
	assert.ElementsMatch(t, []string{
		store.GridCancelStatusCancelled, store.GridCancelStatusFailed, store.GridCancelStatusPending,
	}, []string{stored[0].Status, stored[1].Status, stored[2].Status})
}

func TestGridManualConflictLeavesSettingsAndManualOrdersUntouched(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	now := time.Now().UTC().UnixMilli()
	lifecycle, err := st.PositionManagement().ObservePosition(
		"acct-grid", "DOGEUSDT", "long", 2, 100, 100, now, store.LifecycleOriginManual, 0, now)
	require.NoError(t, err)
	_, err = st.PositionManagement().SetRestrictionTx(
		st.GormDB(), lifecycle.ID, store.LifecycleRestrictionManualOnly, 0, lifecycle.Revision)
	require.NoError(t, err)
	stub.positionQuantity = 2
	stub.positionEntry = 100
	stub.positionSide = "long"
	stub.orders = []*gridOrderState{{
		OrderID: "manual-conflict-1", Symbol: "DOGEUSDT", Side: "BUY",
		Price: 100, Quantity: 2, Remaining: 2, Status: "NEW",
	}}

	err = at.InitializeGrid()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "analysis-only")
	assert.False(t, at.gridState.IsInitialized)
	err = at.adjustGrid(&kernel.Decision{Action: "adjust_grid"})
	require.Error(t, err, "re-layout refuses to write settings or levels over a manual position")
	err = at.resumeGrid()
	require.Error(t, err, "resume revalidates settings before enabling risk")
	assert.Zero(t, stub.marginCalls)
	assert.Zero(t, stub.marginModeCalls)
	assert.Zero(t, stub.leverageCalls)
	assert.Empty(t, stub.cancelRequests)
	assert.Zero(t, stub.batchCancelCall)
	assert.Empty(t, stub.closeCalls)
	assert.Len(t, stub.protectionUpdates, 0)

	_, _, err = st.StopOperation().GetOrCreate(&store.StopOperation{
		ID: "op-manual-conflict", UserID: "user-grid", TraderID: "grid-1",
		AccountKey: "acct-grid", RunID: 7, Status: store.StopOperationSucceeded,
	})
	require.NoError(t, err)
	scope, err := at.CancelGridForStop("op-manual-conflict")
	require.NoError(t, err)
	assert.Empty(t, scope.CancelOwnUnfilledRiskIncreasingOrderIDs)
	assert.Empty(t, scope.CancelItems)
	assert.Equal(t, "NEW", stub.orders[0].Status)
	assert.Empty(t, stub.cancelRequests)
	assert.Zero(t, stub.batchCancelCall)
	assert.Len(t, stub.protectionUpdates, 0)
}

func TestGridRestartReconcilesOldOrderWithoutDuplicateRefill(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	}))
	require.Len(t, stub.orders, 1)
	orderID := stub.orders[0].OrderID
	require.Len(t, stub.placeRequests, 1)

	restarted := restartGridExecutionTrader(t, stub, st)
	require.NoError(t, restarted.InitializeGrid())
	assert.Len(t, stub.placeRequests, 1, "initialization does not submit a replacement order")
	foundPending := false
	for _, level := range restarted.gridState.Levels {
		if level.OrderID == orderID && level.State == "pending" {
			foundPending = true
		}
	}
	assert.True(t, foundPending, "restart restores the confirmed old order into its pending cell")

	// If the old order disappears from the open list while order readback fails,
	// neither fill nor cancel is guessed; the cell stays blocked and no second
	// order is submitted.
	stub.mu.Lock()
	stub.orders[0].Status = "CANCELED"
	stub.statusErr = errors.New("order status unavailable")
	stub.mu.Unlock()
	restarted.syncGridState()
	stillPending := false
	for _, level := range restarted.gridState.Levels {
		if level.OrderID == orderID && level.State == "pending" {
			stillPending = true
		}
	}
	assert.True(t, stillPending, "order disappearance without readback is unknown, not cancelled/filled")
	err := restarted.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	})
	require.Error(t, err, "an unreadable old order remains an honest unresolved retry")
	assert.Len(t, stub.placeRequests, 1, "restart/re-press never duplicates the stable cell action")
}

func TestGridPauseResumeRelayoutInspectOrdersBeforeSideEffects(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	}))
	stub.mu.Lock()
	stub.requests = nil
	stub.mu.Unlock()

	require.NoError(t, at.pauseGrid("manual pause"))
	requests := stub.requestsSnapshot()
	assertOrderedRequests(t, requests, "get_open_orders", "cancel_order")
	assert.True(t, at.gridState.IsPaused)

	stub.mu.Lock()
	stub.requests = nil
	stub.mu.Unlock()
	require.NoError(t, at.resumeGrid())
	requests = stub.requestsSnapshot()
	assert.Less(t, indexOfRequest(requests, "get_open_orders"), indexOfRequest(requests, "apply_margin_settings"),
		"resume reads old orders before any margin/leverage write")
	assert.False(t, at.gridState.IsPaused)

	stub.mu.Lock()
	stub.requests = nil
	stub.mu.Unlock()
	require.NoError(t, at.adjustGrid(&kernel.Decision{Action: "adjust_grid"}))
	requests = stub.requestsSnapshot()
	assert.Less(t, indexOfRequest(requests, "get_open_orders"), indexOfRequest(requests, "apply_margin_settings"),
		"re-layout reads old orders before any margin/leverage write")
	assert.Equal(t, 1, len(stub.placeRequests), "pause/resume/re-layout never duplicate the old grid order")
}

func (s *gridExecutionStub) requestsSnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

func indexOfRequest(requests []string, prefix string) int {
	for i, request := range requests {
		if request == prefix || strings.HasPrefix(request, prefix+":") {
			return i
		}
	}
	return len(requests)
}

func assertOrderedRequests(t *testing.T, requests []string, before, after string) {
	t.Helper()
	assert.Less(t, indexOfRequest(requests, before), indexOfRequest(requests, after), "%s", requests)
}

func TestGridActionAuditSeparatesAcceptanceAndCancelFailures(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	}))
	actionID := at.gridActionIDForOrder(t, stub.orders[0].OrderID)

	audits, err := st.Grid().ListGridActionAudits(actionID)
	require.NoError(t, err)
	var phases, statuses []string
	for _, audit := range audits {
		phases = append(phases, audit.Phase)
		statuses = append(statuses, audit.Status)
	}
	assert.Equal(t, []string{
		store.GridAuditRequested, store.GridAuditAccepted, store.GridAuditFinal,
	}, phases)
	assert.Equal(t, []string{
		store.GridStageRequested, store.GridStageAccepted, store.GridStageOpen,
	}, statuses)

	stub.cancelErr = errors.New("exchange rejected cancel")
	err = at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "cancel_order", OrderID: stub.orders[0].OrderID,
	})
	require.Error(t, err)
	action, err := st.Grid().LoadGridExecutionAction(actionID)
	require.NoError(t, err)
	assert.Equal(t, store.GridStageCancelFailed, action.Stage)
	audits, err = st.Grid().ListGridActionAudits(actionID)
	require.NoError(t, err)
	assert.Contains(t, auditStatuses(audits), store.GridCancelStatusFailed)
	assert.NotContains(t, auditStatuses(audits), store.GridStageCancelled)

	// A missing open order plus an unreadable order status is unknown, never a
	// reported cancellation.
	secondStub := newGridExecutionStub(t)
	secondAT, secondStore := newGridExecutionTestTrader(t, secondStub)
	require.NoError(t, secondAT.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	}))
	secondID := secondAT.gridActionIDForOrder(t, secondStub.orders[0].OrderID)
	secondStub.mu.Lock()
	secondStub.orders[0].Status = "CANCELED"
	secondStub.statusErr = errors.New("order status read failed")
	secondStub.mu.Unlock()
	err = secondAT.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "cancel_order", OrderID: secondStub.orders[0].OrderID,
	})
	require.Error(t, err)
	secondAction, err := secondStore.Grid().LoadGridExecutionAction(secondID)
	require.NoError(t, err)
	assert.Equal(t, store.GridStageCancelPending, secondAction.Stage)
	secondAudits, err := secondStore.Grid().ListGridActionAudits(secondID)
	require.NoError(t, err)
	assert.NotContains(t, auditStatuses(secondAudits), store.GridStageCancelled)
	assert.Contains(t, auditStatuses(secondAudits), store.GridCancelStatusPending)
}

func TestGridDecisionRecordMarksPartialRoundActionsHonestly(t *testing.T) {
	stub := newGridExecutionStub(t)
	stub.rejectPriceAbove = 105
	at, st := newGridExecutionTestTrader(t, stub)
	at.gridState.Levels = append(at.gridState.Levels, kernel.GridLevelInfo{
		Index: 1, Price: 110, Side: "sell", State: "empty", AllocatedUSD: 100,
	})
	decisions := []kernel.Decision{
		{Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0},
		{Symbol: "DOGEUSDT", Action: "place_sell_limit", LevelIndex: 1},
	}
	round := at.executeGridDecisions(decisions)
	require.Equal(t, store.GridRoundPartialFailed, round.Status)
	at.cycleNumber = 0
	at.saveGridDecisionRecord(nil, &kernel.FullDecision{Decisions: decisions}, nil)

	records, err := st.Decision().GetLatestRecords("grid-1", 1)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.False(t, records[0].Success, "partial failure is not saved as a successful cycle")
	require.Len(t, records[0].Decisions, 2)
	assert.True(t, records[0].Decisions[0].Success)
	assert.False(t, records[0].Decisions[1].Success)
	assert.NotEmpty(t, records[0].Decisions[1].Error)
}

func auditStatuses(audits []store.GridActionAudit) []string {
	statuses := make([]string, 0, len(audits))
	for _, audit := range audits {
		statuses = append(statuses, audit.Status)
	}
	return statuses
}

type noNativeGridStub struct {
	types.Trader
	delegate *gridExecutionStub
}

func (s *noNativeGridStub) GetContractSpec(symbol string) (gateadapter.ContractSpec, error) {
	return s.delegate.GetContractSpec(symbol)
}
func (s *noNativeGridStub) GetGridOrderStatus(symbol, orderID string) (map[string]interface{}, error) {
	return s.delegate.GetGridOrderStatus(symbol, orderID)
}
func (s *noNativeGridStub) PositionProtection(symbol, side string) (types.PositionProtection, error) {
	return s.delegate.PositionProtection(symbol, side)
}
func (s *noNativeGridStub) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	return s.delegate.UpdateProtection(req)
}

type noContractPrecisionStub struct {
	types.Trader
	delegate *gridExecutionStub
}

func (s *noContractPrecisionStub) PlaceLimitOrder(req *types.LimitOrderRequest) (*types.LimitOrderResult, error) {
	return s.delegate.PlaceLimitOrder(req)
}
func (s *noContractPrecisionStub) CancelOrder(symbol, orderID string) error {
	return s.delegate.CancelOrder(symbol, orderID)
}
func (s *noContractPrecisionStub) GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error) {
	return s.delegate.GetOrderBook(symbol, depth)
}
func (s *noContractPrecisionStub) GetGridOrderStatus(symbol, orderID string) (map[string]interface{}, error) {
	return s.delegate.GetGridOrderStatus(symbol, orderID)
}
func (s *noContractPrecisionStub) PositionProtection(symbol, side string) (types.PositionProtection, error) {
	return s.delegate.PositionProtection(symbol, side)
}
func (s *noContractPrecisionStub) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	return s.delegate.UpdateProtection(req)
}

type noFillReadbackStub struct {
	types.Trader
	delegate *gridExecutionStub
}

func (s *noFillReadbackStub) PlaceLimitOrder(req *types.LimitOrderRequest) (*types.LimitOrderResult, error) {
	return s.delegate.PlaceLimitOrder(req)
}
func (s *noFillReadbackStub) CancelOrder(symbol, orderID string) error {
	return s.delegate.CancelOrder(symbol, orderID)
}
func (s *noFillReadbackStub) GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error) {
	return s.delegate.GetOrderBook(symbol, depth)
}
func (s *noFillReadbackStub) GetContractSpec(symbol string) (gateadapter.ContractSpec, error) {
	return s.delegate.GetContractSpec(symbol)
}
func (s *noFillReadbackStub) PositionProtection(symbol, side string) (types.PositionProtection, error) {
	return s.delegate.PositionProtection(symbol, side)
}
func (s *noFillReadbackStub) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	return s.delegate.UpdateProtection(req)
}

type noProtectionGridStub struct {
	types.Trader
	delegate *gridExecutionStub
}

func (s *noProtectionGridStub) PlaceLimitOrder(req *types.LimitOrderRequest) (*types.LimitOrderResult, error) {
	return s.delegate.PlaceLimitOrder(req)
}
func (s *noProtectionGridStub) CancelOrder(symbol, orderID string) error {
	return s.delegate.CancelOrder(symbol, orderID)
}
func (s *noProtectionGridStub) GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error) {
	return s.delegate.GetOrderBook(symbol, depth)
}
func (s *noProtectionGridStub) GetContractSpec(symbol string) (gateadapter.ContractSpec, error) {
	return s.delegate.GetContractSpec(symbol)
}
func (s *noProtectionGridStub) GetGridOrderStatus(symbol, orderID string) (map[string]interface{}, error) {
	return s.delegate.GetGridOrderStatus(symbol, orderID)
}

func TestGridCapabilityLimitsBlockRiskAndStateReasons(t *testing.T) {
	cases := []struct {
		name       string
		capability string
		flag       func(store.GridCapabilities) bool
		wrap       func(*gridExecutionStub) Trader
	}{
		{
			name: "native limit and targeted cancel", capability: store.GridCapabilityNativeLimit,
			flag: func(c store.GridCapabilities) bool { return c.NativeLimit },
			wrap: func(s *gridExecutionStub) Trader {
				return &noNativeGridStub{Trader: s, delegate: s}
			},
		},
		{
			name: "contract precision", capability: store.GridCapabilityContractPrecision,
			flag: func(c store.GridCapabilities) bool { return c.ContractPrecision },
			wrap: func(s *gridExecutionStub) Trader {
				return &noContractPrecisionStub{Trader: s, delegate: s}
			},
		},
		{
			name: "fill readback", capability: store.GridCapabilityFillReadback,
			flag: func(c store.GridCapabilities) bool { return c.FillReadback },
			wrap: func(s *gridExecutionStub) Trader {
				return &noFillReadbackStub{Trader: s, delegate: s}
			},
		},
		{
			name: "protection", capability: store.GridCapabilityProtection,
			flag: func(c store.GridCapabilities) bool { return c.Protection },
			wrap: func(s *gridExecutionStub) Trader {
				return &noProtectionGridStub{Trader: s, delegate: s}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := newGridExecutionStub(t)
			adapter := tc.wrap(base)
			at, _ := newGridExecutionTestTrader(t, adapter)

			err := at.InitializeGrid()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.capability, "settings risk is refused with the missing capability name")
			caps := at.GridCapabilities()
			assert.False(t, tc.flag(caps))
			assert.NotEmpty(t, caps.Reasons)
			assert.Zero(t, base.marginCalls)
			assert.Zero(t, base.marginModeCalls)
			assert.Zero(t, base.leverageCalls)

			err = at.executeGridDecision(&kernel.Decision{
				Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.capability)
			assert.Empty(t, base.placeRequests, "no risk-increasing grid order reaches a limited adapter")
			assert.Zero(t, base.stopLossLimitCalls)
			assert.Zero(t, base.takeProfitLimitCalls)
		})
	}
}

func (at *AutoTrader) gridActionIDForOrder(t *testing.T, orderID string) string {
	t.Helper()
	actions, err := at.store.Grid().ListGridExecutionActions(at.AccountKey(), at.id, at.RunBatchID())
	require.NoError(t, err)
	for _, action := range actions {
		if action.ExchangeOrderID == orderID {
			return action.ActionID
		}
	}
	t.Fatalf("grid action for order %s not found", orderID)
	return ""
}
