package agent

// 助手开仓的风险说明与 Gate 优先符号路由的接线测试（对抗审查视角 D）。

import (
	"errors"
	"strings"
	"testing"

	"nofx/market"
	"nofx/store"
	"nofx/trader/types"
)

// 有加密 trader 时按 Gate 合约清单判定；清单不可用时回落启发式；只有股票 trader 时不查 Gate
func TestResolveStockSymbolUsesGateListWithCryptoTraders(t *testing.T) {
	previousExchanges, previousTickers := configuredTraderExchanges, assistantListTickers
	t.Cleanup(func() { configuredTraderExchanges, assistantListTickers = previousExchanges, previousTickers })

	listCalls := 0
	configuredTraderExchanges = func(*Agent) []string { return []string{"gate"} }
	assistantListTickers = func() ([]market.GateTicker, error) {
		listCalls++
		return []market.GateTicker{{Symbol: "HYPEUSDT"}, {Symbol: "BTCUSDT"}}, nil
	}
	a := &Agent{}
	if a.resolveStockSymbol("HYPE") {
		t.Fatal("HYPE is a listed Gate contract even though it is missing from the hardcoded list")
	}
	if !a.resolveStockSymbol("AAPL") {
		t.Fatal("AAPL is not a Gate contract and must stay a stock")
	}
	if listCalls != 2 {
		t.Fatalf("gate ticker list queried %d times, want 2", listCalls)
	}

	assistantListTickers = func() ([]market.GateTicker, error) { return nil, errors.New("gate down") }
	if !a.resolveStockSymbol("HYPE") {
		t.Fatal("when the Gate list is unavailable the heuristic must apply (HYPE looks like a stock)")
	}

	configuredTraderExchanges = func(*Agent) []string { return []string{"alpaca"} }
	listCalls = 0
	assistantListTickers = func() ([]market.GateTicker, error) { listCalls++; return nil, nil }
	if !a.resolveStockSymbol("HYPE") {
		t.Fatal("stock-only setups must not route through Gate")
	}
	if listCalls != 0 {
		t.Fatal("the Gate ticker list must not be queried when no crypto trader is configured")
	}
}

func TestFormatTradeConfirmationProtectedNotice(t *testing.T) {
	for _, tc := range []struct {
		lang       string
		wantWord   string
		forbidWord string
	}{
		{"zh", "t-nofx-manual", "不附带止损止盈"},
		{"en", "t-nofx-manual", "no stop loss or take profit"},
	} {
		open := &TradeAction{ID: "trade_1", Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.01, EstimatedNotional: 500, StopLoss: 58000, TakeProfit: 63000}
		msg := formatTradeConfirmation(open, tc.lang)
		if !strings.Contains(msg, tc.wantWord) || !strings.Contains(msg, "58000") || !strings.Contains(msg, "63000") {
			t.Fatalf("%s open confirmation must show SL/TP and manual tag: %s", tc.lang, msg)
		}
		if strings.Contains(msg, tc.forbidWord) {
			t.Fatalf("%s open confirmation must not carry legacy unprotected waiver: %s", tc.lang, msg)
		}
		if !strings.Contains(msg, "确认 trade_1") && !strings.Contains(msg, "confirm trade_1") {
			t.Fatalf("%s confirmation must still carry the confirmation command: %s", tc.lang, msg)
		}
		closeTrade := &TradeAction{ID: "trade_2", Action: "close_long", Symbol: "BTCUSDT"}
		if msg := formatTradeConfirmation(closeTrade, tc.lang); strings.Contains(msg, tc.wantWord) {
			t.Fatalf("%s close confirmation must not carry the open protection notice: %s", tc.lang, msg)
		}
	}
}

// manualTradeTraderBase 手动下单校验用得到的适配器方法
type manualTradeTraderBase struct {
	price       float64
	plainOpened int
	closedLong  int
	closedShort int
}

func (s *manualTradeTraderBase) OpenLong(string, float64, int) (map[string]interface{}, error) {
	s.plainOpened++
	return nil, nil
}
func (s *manualTradeTraderBase) OpenShort(string, float64, int) (map[string]interface{}, error) {
	s.plainOpened++
	return nil, nil
}
func (s *manualTradeTraderBase) CloseLong(string, float64) (map[string]interface{}, error) {
	s.closedLong++
	return map[string]interface{}{"orderId": "close-l"}, nil
}
func (s *manualTradeTraderBase) CloseShort(string, float64) (map[string]interface{}, error) {
	s.closedShort++
	return map[string]interface{}{"orderId": "close-s"}, nil
}
func (s *manualTradeTraderBase) GetMarketPrice(string) (float64, error) { return s.price, nil }

type manualTradeSizeCheckingTrader struct {
	manualTradeTraderBase
	checkErr   error
	checkCalls int
	lastReq    types.ProtectedOpenRequest
	openCalls  int
	openErr    error
	verifyErr  error
	verifyID   string
	positions  []map[string]interface{}
	// positionsAfterOpen is what GetPositions returns once the open was
	// attempted, so a position can appear between validation and readback.
	positionsAfterOpen []map[string]interface{}
}

func (s *manualTradeSizeCheckingTrader) GetPositions() ([]map[string]interface{}, error) {
	return s.positions, nil
}

func (s *manualTradeSizeCheckingTrader) CheckOrderSize(string, float64) error {
	s.checkCalls++
	return s.checkErr
}

func (s *manualTradeSizeCheckingTrader) OpenLongProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	s.openCalls++
	s.lastReq = req
	if s.openErr != nil {
		s.positions = s.positionsAfterOpen
		return types.ProtectedOpenResult{}, s.openErr
	}
	return types.ProtectedOpenResult{OrderID: "12345", Contracts: "1", FillPrice: s.price, StopLoss: req.StopLoss, TakeProfit: req.TakeProfit}, nil
}

func (s *manualTradeSizeCheckingTrader) OpenShortProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	s.openCalls++
	s.lastReq = req
	if s.openErr != nil {
		s.positions = s.positionsAfterOpen
		return types.ProtectedOpenResult{}, s.openErr
	}
	return types.ProtectedOpenResult{OrderID: "12346", Contracts: "1", FillPrice: s.price, StopLoss: req.StopLoss, TakeProfit: req.TakeProfit}, nil
}

func (s *manualTradeSizeCheckingTrader) VerifyOrderProtection(_, orderID string) error {
	s.verifyID = orderID
	return s.verifyErr
}

type manualTradeSelectedTrader struct{}

func (manualTradeSelectedTrader) GetStrategyConfig() *store.StrategyConfig { return nil }

func (manualTradeSelectedTrader) GetAccountInfo() (map[string]interface{}, error) {
	return map[string]interface{}{"total_equity": 1000.0}, nil
}

func TestValidateTradeActionHasNoAmountFloor(t *testing.T) {
	trader := &manualTradeSizeCheckingTrader{manualTradeTraderBase: manualTradeTraderBase{price: 59635.2}}
	trade := &TradeAction{Action: "open_short", Symbol: "BTCUSDT", Quantity: 0.0001, Leverage: 5, StopLoss: 60500, TakeProfit: 58000}

	if err := validateTradeAction(trade, false, manualTradeSelectedTrader{}, trader); err != nil {
		t.Fatalf("a one-contract order with valid SL/TP must pass validation, got: %v", err)
	}
	if trader.checkCalls != 1 {
		t.Fatalf("order size checked %d times, want 1", trader.checkCalls)
	}
	if trade.EstimatedNotional < 5.9 || trade.EstimatedNotional > 6.0 {
		t.Fatalf("estimated notional = %v, want about 5.96", trade.EstimatedNotional)
	}
}

func TestValidateTradeActionRequiresValidSLTPAndProtectedOpener(t *testing.T) {
	protected := &manualTradeSizeCheckingTrader{manualTradeTraderBase: manualTradeTraderBase{price: 60000}}
	for _, tc := range []struct {
		name    string
		trade   TradeAction
		wantErr string
	}{
		{"missing SL", TradeAction{Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.001, Leverage: 5, TakeProfit: 62000}, "stop_loss is required"},
		{"missing TP", TradeAction{Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.001, Leverage: 5, StopLoss: 59000}, "take_profit is required"},
		{"long SL above price", TradeAction{Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.001, Leverage: 5, StopLoss: 60100, TakeProfit: 62000}, "must be below current price"},
		{"long TP below price", TradeAction{Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.001, Leverage: 5, StopLoss: 59000, TakeProfit: 59900}, "must be above current price"},
		{"short SL below price", TradeAction{Action: "open_short", Symbol: "BTCUSDT", Quantity: 0.001, Leverage: 5, StopLoss: 59900, TakeProfit: 58000}, "must be above current price"},
		{"short TP above price", TradeAction{Action: "open_short", Symbol: "BTCUSDT", Quantity: 0.001, Leverage: 5, StopLoss: 61000, TakeProfit: 60100}, "must be below current price"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateTradeAction(&tc.trade, false, manualTradeSelectedTrader{}, protected)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("got err=%v, want substring %q", err, tc.wantErr)
			}
		})
	}

	plainOnly := &manualTradeTraderBase{price: 60000}
	err := validateTradeAction(&TradeAction{Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.001, Leverage: 5, StopLoss: 59000, TakeProfit: 62000}, false, manualTradeSelectedTrader{}, plainOnly)
	if err == nil || !strings.Contains(err.Error(), "does not support attached stop-loss/take-profit") {
		t.Fatalf("unsupported adapter must fail closed, got %v", err)
	}
}

func TestParseAndExecuteManualProtectedOpen(t *testing.T) {
	parsed := parseTradeCommand("做多 BTC 0.01 x5 sl 58000 tp 63000")
	if parsed == nil || parsed.StopLoss != 58000 || parsed.TakeProfit != 63000 || parsed.Leverage != 5 {
		t.Fatalf("unexpected parsed command: %+v", parsed)
	}

	stub := &manualTradeSizeCheckingTrader{manualTradeTraderBase: manualTradeTraderBase{price: 60000}}
	trade := &TradeAction{Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.01, Leverage: 5, StopLoss: 58000, TakeProfit: 63000}
	if err := executeValidatedTrade(trade, false, manualTradeSelectedTrader{}, stub, true); err != nil {
		t.Fatalf("executeValidatedTrade failed: %v", err)
	}
	if stub.openCalls != 1 || stub.lastReq.OrderText != types.OrderTextManual {
		t.Fatalf("expected 1 protected open with %q, got calls=%d text=%q", types.OrderTextManual, stub.openCalls, stub.lastReq.OrderText)
	}
	if stub.lastReq.Principal != 0 || stub.lastReq.MaxLossPercent != 0 {
		t.Fatalf("manual open must not apply auto 2%% shrinkage: %+v", stub.lastReq)
	}
	if stub.plainOpened != 0 {
		t.Fatalf("plain OpenLong/OpenShort must never be called")
	}
	if stub.verifyID != "12345" {
		t.Fatalf("expected VerifyOrderProtection on 12345, got %q", stub.verifyID)
	}

	failing := &manualTradeSizeCheckingTrader{
		manualTradeTraderBase: manualTradeTraderBase{price: 60000},
		verifyErr:             errors.New("protection missing"),
	}
	err := executeValidatedTrade(&TradeAction{Action: "open_short", Symbol: "BTCUSDT", Quantity: 0.01, Leverage: 5, StopLoss: 62000, TakeProfit: 57000}, false, manualTradeSelectedTrader{}, failing, true)
	if err == nil || !strings.Contains(err.Error(), "closed immediately") {
		t.Fatalf("expected verification rollback error, got %v", err)
	}
	if failing.closedShort != 1 {
		t.Fatalf("expected 1 emergency CloseShort after failed verification, got %d", failing.closedShort)
	}

	occupied := &manualTradeSizeCheckingTrader{
		manualTradeTraderBase: manualTradeTraderBase{price: 60000},
		positions:             []map[string]interface{}{{"symbol": "BTC_USDT", "side": "long", "positionAmt": 0.02}},
	}
	err = executeValidatedTrade(&TradeAction{Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.01, Leverage: 5, StopLoss: 58000, TakeProfit: 63000}, false, manualTradeSelectedTrader{}, occupied, true)
	if err == nil || !strings.Contains(err.Error(), "already has an open") {
		t.Fatalf("expected existing-position collision error, got %v", err)
	}
	if occupied.openCalls != 0 {
		t.Fatalf("must not open when same-symbol position already exists")
	}

	drift := &manualTradeSizeCheckingTrader{manualTradeTraderBase: manualTradeTraderBase{price: 60000}}
	err = executeValidatedTrade(&TradeAction{ID: "trade_drift", Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.01, Leverage: 5, StopLoss: 58000, TakeProfit: 63000}, false, manualTradeSelectedTrader{}, drift, false)
	if err == nil || !strings.Contains(err.Error(), "large-order confirmation") {
		t.Fatalf("expected large-order re-validation block, got %v", err)
	}
	if drift.openCalls != 0 {
		t.Fatalf("must not execute past newly triggered large-order threshold")
	}
}

// AC-07 / A8c: a NOFXi protected open that times out must not close the
// same-side position that appears afterwards, and must not modify it either.
func TestManualProtectedOpenTimeoutDoesNotBlindClose(t *testing.T) {
	stub := &manualTradeSizeCheckingTrader{
		manualTradeTraderBase: manualTradeTraderBase{price: 60000},
		openErr:               errors.New("request timed out"),
		positionsAfterOpen:    []map[string]interface{}{{"symbol": "BTC_USDT", "side": "long", "positionAmt": 0.01}},
	}
	trade := &TradeAction{Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.01, Leverage: 5, StopLoss: 58000, TakeProfit: 63000}

	err := executeValidatedTrade(trade, false, manualTradeSelectedTrader{}, stub, true)

	if err == nil || !strings.Contains(err.Error(), "not proven to come from this request") {
		t.Fatalf("expected a pending-verification error, got %v", err)
	}
	if stub.closedLong != 0 || stub.closedShort != 0 {
		t.Fatalf("nothing may be closed after an unproven open, got long=%d short=%d", stub.closedLong, stub.closedShort)
	}
}

// 数量不足合约最小张数：创建待确认订单前就被拒绝，而不是确认之后才在下单时被挡下
func TestValidateTradeActionRejectsBelowContractStep(t *testing.T) {
	trader := &manualTradeSizeCheckingTrader{
		manualTradeTraderBase: manualTradeTraderBase{price: 59635.2},
		checkErr:              errors.New("open BTC_USDT skipped: quantity 0.00005 is below one size step (1 contracts)"),
	}
	trade := &TradeAction{Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.00005, Leverage: 5, StopLoss: 58000, TakeProfit: 62000}

	err := validateTradeAction(trade, false, manualTradeSelectedTrader{}, trader)
	if err == nil || !strings.Contains(err.Error(), "below one size step") {
		t.Fatalf("expected the below-step quantity to be refused, got: %v", err)
	}
}

func TestValidateTradeActionToleratesTraderWithoutSizeCheck(t *testing.T) {
	trader := &manualTradeSizeCheckingTrader{manualTradeTraderBase: manualTradeTraderBase{price: 0.56}}
	trade := &TradeAction{Action: "open_long", Symbol: "DOGEUSDT", Quantity: 5, Leverage: 5, StopLoss: 0.50, TakeProfit: 0.65}

	if err := validateTradeAction(trade, false, nil, trader); err != nil {
		t.Fatalf("validation must not fail when size check returns nil: %v", err)
	}
}
