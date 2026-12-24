package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/market"
	"nofx/mcp"
	"nofx/provider/gatemcp"
	"nofx/store"
	"nofx/trader/types"
)

func TestExtractPositionFieldsReadsCanonicalSnakeCaseAndProtection(t *testing.T) {
	// Exact shape returned by AutoTrader.GetPositions().
	raw := map[string]any{
		"symbol":                    "BTCUSDT",
		"side":                      "long",
		"quantity":                  0.02,
		"entry_price":               60000.0,
		"mark_price":                61200.0,
		"unrealized_pnl":            24.0,
		"unrealized_pnl_pct":        10.0,
		"liquidation_price":         54500.0,
		"margin_used":               240.0,
		"leverage":                  5,
		"holding_seconds":           3600,
		"stop_loss":                 59000.0,
		"take_profit":               63000.0,
		"protection_status":         "both_active",
		"protection_coverage_valid": true,
		"stop_order_id":             "sl-101",
		"take_order_id":             "tp-102",
	}
	pf := extractPositionFields(raw)
	assert.Equal(t, "BTCUSDT", pf.Symbol)
	assert.Equal(t, "long", pf.Side)
	assert.Equal(t, 0.02, pf.Quantity)
	assert.Equal(t, 60000.0, pf.EntryPrice)
	assert.Equal(t, 61200.0, pf.MarkPrice)
	assert.Equal(t, 24.0, pf.UnrealizedPnL)
	assert.Equal(t, 54500.0, pf.LiquidationPrice)
	assert.Equal(t, 240.0, pf.MarginUsed)
	assert.Equal(t, int64(3600), pf.HoldingSeconds)
	assert.Equal(t, 59000.0, pf.StopLoss)
	assert.Equal(t, 63000.0, pf.TakeProfit)
	assert.Equal(t, "both_active", pf.ProtectionStatus)
	assert.True(t, pf.ProtectionCoverageValid)
	assert.Equal(t, "sl-101", pf.StopOrderID)
	assert.Equal(t, "tp-102", pf.TakeOrderID)

	// Legacy camelCase fallback still works too.
	legacy := map[string]any{
		"symbol":           "ETHUSDT",
		"side":             "short",
		"positionAmt":      -0.5,
		"entryPrice":       3000.0,
		"markPrice":        2950.0,
		"unRealizedProfit": 25.0,
	}
	lf := extractPositionFields(legacy)
	assert.Equal(t, 0.5, lf.Quantity)
	assert.Equal(t, 3000.0, lf.EntryPrice)
	assert.Equal(t, 2950.0, lf.MarkPrice)
	assert.Equal(t, 25.0, lf.UnrealizedPnL)
}

func TestToolGetDecisionsIncludesHarnessSummaryAndToolTrace(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "decision-harness.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	a := New(nil, st, DefaultConfig(), slog.Default())
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID:                  "trader-h",
		UserID:              "default",
		Name:                "harness-bot",
		AIModelID:           "model-1",
		ExchangeID:          "exchange-1",
		InitialBalance:      500,
		ScanIntervalMinutes: 5,
		IsRunning:           true,
	}))
	require.NoError(t, st.Decision().LogDecision(&store.DecisionRecord{
		TraderID:            "trader-h",
		CycleNumber:         7,
		Timestamp:           time.Now(),
		Success:             true,
		AIRequestDurationMs: 1800,
		CandidateCoins:      []string{"BTCUSDT"},
		HarnessSummary: &store.HarnessRunSummary{
			Rounds:       2,
			ToolCalls:    3,
			TotalTokens:  4200,
			DecisionKind: "wait",
		},
		ToolTrace: []store.ToolTraceEntry{
			{Round: 1, ToolName: "get_order_book_and_flow", DurationMs: 95},
		},
	}))

	raw := a.toolGetDecisions("default", `{"trader_name":"harness-bot","limit":1}`)
	assert.Contains(t, raw, `"harness_summary"`)
	assert.Contains(t, raw, `"tool_calls":3`)
	assert.Contains(t, raw, `"tool_trace"`)
	assert.Contains(t, raw, `"get_order_book_and_flow"`)
}

func TestToolGetMarketPriceFallsBackToGatePublicTicker(t *testing.T) {
	prevTicker := assistantGetTicker
	t.Cleanup(func() { assistantGetTicker = prevTicker })

	assistantGetTicker = func(symbol string) (market.GateTicker, error) {
		assert.Equal(t, "BTCUSDT", symbol)
		return market.GateTicker{
			Symbol:           "BTCUSDT",
			Last:             67890.5,
			MarkPrice:        67892.0,
			HighestBid:       67890.0,
			LowestAsk:        67891.0,
			ChangePercent24h: 2.35,
		}, nil
	}

	a := New(nil, nil, DefaultConfig(), slog.Default())
	raw := a.toolGetMarketPrice(`{"symbol":"BTC"}`)
	assert.Contains(t, raw, `"price":67890.5`)
	assert.Contains(t, raw, `"source":"gate_public"`)
	assert.Contains(t, raw, `"bid":67890`)
	assert.Contains(t, raw, `"ask":67891`)
}

func TestAgenticLoopPreservesThinkingBlocksAndDedupsParallelReadOnly(t *testing.T) {
	prevTicker := assistantGetTicker
	t.Cleanup(func() { assistantGetTicker = prevTicker })

	var tickerCalls atomic.Int32
	assistantGetTicker = func(symbol string) (market.GateTicker, error) {
		tickerCalls.Add(1)
		time.Sleep(15 * time.Millisecond)
		return market.GateTicker{Symbol: symbol, Last: 64200.0}, nil
	}

	st, err := store.New(filepath.Join(t.TempDir(), "agentic-dedup.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t1", UserID: "default", Name: "gate-bot",
		AIModelID: "m1", ExchangeID: "e1", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: true,
	}))

	thinking := []json.RawMessage{json.RawMessage(`{"type":"thinking","thinking":"check btc first","signature":"sig123"}`)}
	client := &scriptedAIClient{
		fullResponses: []*mcp.LLMResponse{
			{
				// Round 1: two identical read-only calls in parallel -> should dedup to 1 upstream call.
				RawThinkingBlocks: thinking,
				ToolCalls: []mcp.ToolCall{
					toolCall("c1", "get_market_price", `{"symbol":"BTC"}`),
					toolCall("c2", "get_market_price", `{"symbol": "BTC"}`),
				},
			},
			{
				// Round 2: mutating call clears turn read cache.
				ToolCalls: []mcp.ToolCall{
					toolCall("c3", "manage_watchpoints", `{"action":"upsert","trader_id":"t1","symbol":"BTC","thesis":"Breakout watch","watch_above":70000}`),
				},
			},
			{
				// Round 3: read-only call after mutation must NOT serve stale cache -> fetches fresh.
				ToolCalls: []mcp.ToolCall{
					toolCall("c4", "get_market_price", `{"symbol":"BTC"}`),
				},
			},
			{Content: "all checked"},
		},
	}

	a := New(nil, st, DefaultConfig(), slog.Default())
	a.SetAIClient(client)

	reply, handled, err := a.runAgenticTurn(context.Background(), "default", 42, "en", "check btc and set watchpoint", nil)
	require.NoError(t, err)
	assert.True(t, handled)
	assert.Equal(t, "all checked", reply)
	// Round 1 deduped (1 call) + upsert live-price check (1 call) + Round 3 post-mutation fresh fetch (1 call) = 3.
	assert.Equal(t, int32(3), tickerCalls.Load(), "duplicate parallel read-only calls must dedup, while mutation must invalidate cache")

	// Verify RawThinkingBlocks was preserved in round 2 request messages.
	require.GreaterOrEqual(t, len(client.fullRequests), 2)
	var sawThinking bool
	for _, m := range client.fullRequests[1].Messages {
		if m.Role == "assistant" && len(m.RawThinkingBlocks) == 1 && string(m.RawThinkingBlocks[0]) == string(thinking[0]) {
			sawThinking = true
		}
	}
	assert.True(t, sawThinking, "RawThinkingBlocks must be preserved across multi-turn tool calls")
}

type advancedGateStub struct {
	manualTradeSizeCheckingTrader
	partialStatus types.PartialCloseStatus
	partialReq    types.PartialCloseRequest
	partialCalls  int
	protSnapshot  types.PositionProtection
	updateReq     types.ProtectionUpdateRequest
	updateErr     error
	updateCalls   int
}

func (s *advancedGateStub) PartialCloseStatus(string, string) (types.PartialCloseStatus, error) {
	return s.partialStatus, nil
}

func (s *advancedGateStub) ClosePartial(req types.PartialCloseRequest) (types.PartialCloseResult, error) {
	s.partialCalls++
	s.partialReq = req
	return types.PartialCloseResult{OrderID: "pc-1", Contracts: "5", Remaining: "5", Quantity: 0.005, FillPrice: s.price}, nil
}

func (s *advancedGateStub) PositionProtection(string, string) (types.PositionProtection, error) {
	return s.protSnapshot, nil
}

func (s *advancedGateStub) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	s.updateCalls++
	s.updateReq = req
	if s.updateErr != nil {
		return types.ProtectionUpdateResult{}, s.updateErr
	}
	return types.ProtectionUpdateResult{OrderID: "prot-1", Kind: req.Kind, NewPrice: req.Price, Status: "applied"}, nil
}

type gateSelectedTraderStub struct {
	isCross bool
}

func (g gateSelectedTraderStub) GetStrategyConfig() *store.StrategyConfig {
	cfg := store.GetDefaultStrategyConfig("en")
	cfg.RiskControl.BTCETHMaxLeverage = 20
	return &cfg
}
func (g gateSelectedTraderStub) GetAccountInfo() (map[string]interface{}, error) {
	return map[string]interface{}{"total_equity": 2000.0}, nil
}
func (g gateSelectedTraderStub) GetExchange() string { return "gate" }
func (g gateSelectedTraderStub) GetStatus() map[string]interface{} {
	return map[string]interface{}{"is_running": true, "is_cross_margin": g.isCross}
}

func TestExecuteValidatedTradePartialCloseProtectionUpdateAndGatePreview(t *testing.T) {
	prevDetail := assistantGetContractDetail
	t.Cleanup(func() { assistantGetContractDetail = prevDetail })

	assistantGetContractDetail = func(context.Context, string) (*market.GateContractDetail, error) {
		return &market.GateContractDetail{
			Contract:         "BTC_USDT",
			Symbol:           "BTCUSDT",
			Status:           "trading",
			QuantoMultiplier: 0.0001,
			OrderSizeMin:     1,
			OrderPriceRound:  0.1,
			LeverageMin:      1,
			LeverageMax:      100,
			MaintenanceRate:  0.005,
			TakerFeeRate:     0.0005,
		}, nil
	}

	// 1. Gate open inherits IsCrossMargin=true from trader status, applies default 1% SlipRatio, and populates preview metrics.
	stub := &advancedGateStub{
		manualTradeSizeCheckingTrader: manualTradeSizeCheckingTrader{
			manualTradeTraderBase: manualTradeTraderBase{price: 60000},
		},
	}
	openTrade := &TradeAction{Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.005, Leverage: 10, StopLoss: 58500, TakeProfit: 63000}
	require.NoError(t, executeValidatedTrade(openTrade, false, gateSelectedTraderStub{isCross: true}, stub, true))
	assert.True(t, stub.lastReq.IsCrossMargin, "must inherit trader is_cross_margin=true")
	assert.Equal(t, 0.01, stub.lastReq.SlipRatio, "must default SlipRatio to 0.01 on crypto opens")
	assert.Equal(t, types.OrderTextManual, stub.lastReq.OrderText)
	assert.Equal(t, "1", openTrade.Contracts)
	assert.Greater(t, openTrade.MaxLossAtStopUSD, 0.0)
	assert.Greater(t, openTrade.NetRR, 1.0)

	// 2. Isolated 20x open with SL below estimated liquidation MUST be blocked before confirmation.
	isoTrade := &TradeAction{Action: "open_long", Symbol: "BTCUSDT", Quantity: 0.005, Leverage: 20, StopLoss: 54000, TakeProfit: 64000}
	err := validateTradeAction(isoTrade, false, gateSelectedTraderStub{isCross: false}, stub)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "estimated liquidation price")

	// 3. Partial close validates PartialCloseStatus and calls ClosePartial.
	stub.partialStatus = types.PartialCloseStatus{Supported: true, Contracts: "10", SizeStep: "1"}
	pcTrade := &TradeAction{Action: "close_long_partial", Symbol: "BTCUSDT", ClosePercent: 50}
	require.NoError(t, executeValidatedTrade(pcTrade, false, gateSelectedTraderStub{}, stub, false))
	assert.Equal(t, 1, stub.partialCalls)
	assert.Equal(t, 50.0, stub.partialReq.Percent)
	assert.Equal(t, "long", stub.partialReq.Side)

	// 4. Update TP heals sl_only position; ErrPositionUnprotected triggers immediate emergency close!
	stub.positions = []map[string]interface{}{{"symbol": "BTC_USDT", "side": "long", "positionAmt": 0.01}}
	stub.protSnapshot = types.PositionProtection{Status: types.ProtectionStatusSLOnly, StopLoss: 58500, Known: false}
	tpTrade := &TradeAction{Action: "update_take_profit", Symbol: "BTCUSDT", TakeProfit: 64000}
	require.NoError(t, executeValidatedTrade(tpTrade, false, gateSelectedTraderStub{}, stub, false))
	assert.Equal(t, 1, stub.updateCalls)
	assert.Equal(t, types.ProtectionTakeProfit, stub.updateReq.Kind)

	stub.updateErr = types.ErrPositionUnprotected
	stub.protSnapshot = types.PositionProtection{Status: types.ProtectionStatusBothActive, StopLoss: 58500, TakeProfit: 64000, Known: true}
	slFailTrade := &TradeAction{Action: "update_stop_loss", Symbol: "BTCUSDT", StopLoss: 59000}
	err = executeValidatedTrade(slFailTrade, false, gateSelectedTraderStub{}, stub, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "closed immediately")
	assert.Equal(t, 1, stub.closedLong)
}

func TestNewAgentHarnessToolsOrderBookSimulateIntelAndWatchpoints(t *testing.T) {
	prevOB, prevTF, prevLiq, prevFH, prevPI, prevADL := assistantGetOrderBook, assistantGetTradeFlow, assistantGetLiquidations, assistantGetFundingHistory, assistantGetPremiumIndex, assistantGetADLRisk
	prevTicker, prevDetail, prevIntel := assistantGetTicker, assistantGetContractDetail, assistantFetchMarketIntel
	prevTiers, prevIdx := assistantGetRiskLimitTiers, assistantGetIndexConstituents
	t.Cleanup(func() {
		assistantGetOrderBook, assistantGetTradeFlow, assistantGetLiquidations = prevOB, prevTF, prevLiq
		assistantGetFundingHistory, assistantGetPremiumIndex, assistantGetADLRisk = prevFH, prevPI, prevADL
		assistantGetTicker, assistantGetContractDetail, assistantFetchMarketIntel = prevTicker, prevDetail, prevIntel
		assistantGetRiskLimitTiers, assistantGetIndexConstituents = prevTiers, prevIdx
	})
	assistantGetRiskLimitTiers = func(context.Context, string) ([]market.GateRiskLimitTier, error) {
		return []market.GateRiskLimitTier{
			{Tier: 1, RiskLimit: 100000, MaintenanceRate: 0.005, LeverageMax: 100},
		}, nil
	}
	assistantGetIndexConstituents = func(context.Context, string) (*market.GateIndexConstituentsSummary, error) {
		return &market.GateIndexConstituentsSummary{Contract: "ETH_USDT", GateVsGlobalBps: 2.4, MaxSpreadBps: 4.1}, nil
	}

	assistantGetOrderBook = func(context.Context, string, int, float64) (*market.GateOrderBookSummary, error) {
		return &market.GateOrderBookSummary{Contract: "ETH_USDT", BestBid: 3000, BestAsk: 3000.5, SpreadBps: 1.67, ImbalanceTop5: 0.42}, nil
	}
	assistantGetTradeFlow = func(context.Context, string, int) (*market.GateTradeFlowSummary, error) {
		return &market.GateTradeFlowSummary{Contract: "ETH_USDT", BuyVolumeUSD: 400000, SellVolumeUSD: 150000, NetDeltaUSD: 250000, FlowSignal: "aggressive_buying"}, nil
	}
	assistantGetLiquidations = func(context.Context, string, int) (*market.GateLiquidationSummary, error) {
		return &market.GateLiquidationSummary{Contract: "ETH_USDT", ShortLiqUSD: 80000, DominantSide: "shorts_liquidated"}, nil
	}
	assistantGetFundingHistory = func(context.Context, string, int) ([]market.GateFundingPoint, error) {
		return []market.GateFundingPoint{{TimeSec: 1700000000, Rate: 0.0001}}, nil
	}
	assistantGetPremiumIndex = func(context.Context, string, string, int) (*market.GatePremiumIndexSummary, error) {
		return &market.GatePremiumIndexSummary{Contract: "ETH_USDT", LatestBasisBps: 3.1, BasisTrend: "premium_expanding"}, nil
	}
	assistantGetADLRisk = func(context.Context, string) (*market.GateADLRiskState, error) {
		return &market.GateADLRiskState{Contract: "ETH_USDT", State: "warning"}, nil
	}
	assistantGetTicker = func(symbol string) (market.GateTicker, error) {
		return market.GateTicker{Symbol: symbol, Last: 3000, HighestBid: 2999.8, LowestAsk: 3000.2}, nil
	}
	assistantGetContractDetail = func(context.Context, string) (*market.GateContractDetail, error) {
		return &market.GateContractDetail{
			Contract: "ETH_USDT", Symbol: "ETHUSDT", Status: "trading",
			QuantoMultiplier: 0.01, OrderSizeMin: 1, OrderPriceRound: 0.05,
			LeverageMin: 1, LeverageMax: 100, MaintenanceRate: 0.005, TakerFeeRate: 0.0005,
		}, nil
	}
	assistantFetchMarketIntel = func(_ context.Context, coin string, refPrice float64, includeOverview bool) (*assistantMarketIntel, error) {
		score := 0.72
		return &assistantMarketIntel{
			Coin:             coin,
			OverallSentiment: &score,
			SentimentLabel:   "bullish",
			CoinNews:         []string{"ETH L2 TVL hits record"},
			TechnicalAnalysis: &gatemcp.TechnicalAnalysis{
				Symbol: coin,
				Signal: "buy",
			},
			LiquidationMap: &gatemcp.LiquidationHeatmapSummary{
				Symbol:   coin,
				RefPrice: refPrice,
			},
		}, nil
	}

	st, err := store.New(filepath.Join(t.TempDir(), "agent-harness-tools.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-a", UserID: "user-a", Name: "alpha",
		AIModelID: "m1", ExchangeID: "e1", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: true,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-b", UserID: "user-b", Name: "beta",
		AIModelID: "m1", ExchangeID: "e1", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: true,
	}))

	a := New(nil, st, DefaultConfig(), slog.Default())

	// 1. get_order_book_and_flow
	obRaw := a.toolGetOrderBookAndFlow(context.Background(), `{"symbol":"ETH","depth":20,"notional_usd":500}`)
	assert.Contains(t, obRaw, `"aggressive_buying"`)
	assert.Contains(t, obRaw, `"premium_expanding"`)
	assert.Contains(t, obRaw, `"adl_risk_state":"warning"`)

	// 2. simulate_trade_plan (valid + isolated liq block + large order flag)
	simOK := a.toolSimulateTradePlan(context.Background(), "user-a", `{"symbol":"ETH","side":"long","notional_usd":6000,"leverage":5,"stop_loss":2900.01,"take_profit":3250.02}`)
	assert.Contains(t, simOK, `"passes_all_gates":true`)
	assert.Contains(t, simOK, `"aligned_stop_loss":2900.05`)
	assert.Contains(t, simOK, `"requires_large_order_confirmation":true`)
	assert.Contains(t, simOK, `"contracts":"200"`)

	simLiqBlock := a.toolSimulateTradePlan(context.Background(), "user-a", `{"symbol":"ETH","side":"long","notional_usd":300,"leverage":20,"stop_loss":2700,"take_profit":3300}`)
	assert.Contains(t, simLiqBlock, `"passes_all_gates":false`)
	assert.Contains(t, simLiqBlock, `"sl_before_liquidation":false`)

	// 3. get_market_intelligence
	intelRaw := a.toolGetMarketIntelligence(context.Background(), `{"symbol":"ETH","include_overview":true}`)
	assert.Contains(t, intelRaw, `"ETH L2 TVL hits record"`)
	assert.Contains(t, intelRaw, `"signal":"buy"`)
	assert.Contains(t, intelRaw, `"ref_price":3000`)

	// 4. manage_watchpoints: upsert prunes already-breached non-confirmed watch_below while preserving confirm_timeframe breakouts,
	//    lists properly, invalidates cleanly, and blocks cross-user access!
	upRaw := a.toolManageWatchpoints("user-a", `{"action":"upsert","symbol":"ETH","thesis":"15m breakout above 3050","bias":"long","setup_type":"breakout","watch_above":2990,"confirm_timeframe":"15m","invalidate_below":3010,"planned_sl":2950,"planned_tp":3200,"planned_leverage":5}`)
	assert.Contains(t, upRaw, `"status":"ok"`)
	assert.Contains(t, upRaw, `"confirm_timeframe":"15m"`)
	assert.Contains(t, upRaw, "pruned invalidate_below") // 3010 >= live 3000 was pruned!

	listA := a.toolManageWatchpoints("user-a", `{"action":"list"}`)
	assert.Contains(t, listA, `"ETHUSDT"`)
	assert.Contains(t, listA, `"planned_tp":3200`)

	// User B cannot see or mutate user A's trader watchpoints!
	listB := a.toolManageWatchpoints("user-b", `{"action":"list"}`)
	assert.Contains(t, listB, `"count":0`)
	crossErr := a.toolManageWatchpoints("user-b", `{"action":"invalidate","trader_id":"trader-a","symbol":"ETH"}`)
	assert.Contains(t, crossErr, "not found for current user")

	invRaw := a.toolManageWatchpoints("user-a", `{"action":"invalidate","symbol":"ETH"}`)
	assert.Contains(t, invRaw, `"invalidated":1`)
}

func TestBrainScanNewsUsesGateMCPAndDedups(t *testing.T) {
	prevFetch := brainFetchNews
	t.Cleanup(func() { brainFetchNews = prevFetch })

	nowSec := time.Now().Unix()
	brainFetchNews = func(context.Context, int) ([]gatemcp.NewsItem, error) {
		return []gatemcp.NewsItem{
			{Title: "BTC breakout rally accelerates", URL: "https://gate.example/news/1", Source: "Gate", PublishedAt: nowSec, Sentiment: "bullish"},
			{Title: "Old news item", URL: "https://gate.example/news/2", Source: "Gate", PublishedAt: nowSec - 3600, Sentiment: "bearish"},
		}, nil
	}

	a := New(nil, nil, DefaultConfig(), slog.Default())
	brain := NewBrain(a, slog.Default())
	seen := make(map[string]bool)
	var seenOrder []string
	brain.scanNews(seen, &seenOrder)
	assert.True(t, seen["https://gate.example/news/1"])
	assert.True(t, seen["https://gate.example/news/2"])
	assert.Len(t, seenOrder, 2)
}

func TestAgentToolsIncludeNewHarnessCapabilities(t *testing.T) {
	names := toolNamesForTest(agentTools())
	for _, want := range []string{
		"analyze_trade_setup",
		"get_order_book_and_flow",
		"simulate_trade_plan",
		"get_market_intelligence",
		"manage_watchpoints",
	} {
		assert.Contains(t, names, want)
	}
	assert.True(t, isReadOnlyAgentTool("analyze_trade_setup"))
}

type agentTrailingTraderStub struct {
	manualTradeSizeCheckingTrader
	protSnapshot types.PositionProtection
	trailCalls   int
	cancelCalls  int
	lastTrailReq types.TrailingStopRequest
}

func (s *agentTrailingTraderStub) PositionProtection(string, string) (types.PositionProtection, error) {
	return s.protSnapshot, nil
}
func (s *agentTrailingTraderStub) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	return types.ProtectionUpdateResult{OrderID: "upd-1", NewPrice: req.Price, Status: "applied"}, nil
}
func (s *agentTrailingTraderStub) SetTrailingStop(req types.TrailingStopRequest) (types.TrailingStopResult, error) {
	s.trailCalls++
	s.lastTrailReq = req
	return types.TrailingStopResult{OrderID: "tr-901", Contracts: "10", CallbackText: "0.8%", ActivationPrice: req.ActivationPrice, PriceType: "mark"}, nil
}
func (s *agentTrailingTraderStub) CancelTrailingStop(string, string) ([]string, error) {
	s.cancelCalls++
	return []string{"tr-901"}, nil
}
func (s *agentTrailingTraderStub) ListTrailingStops(string) ([]types.TrailingStopView, error) {
	return nil, nil
}

func TestAgentAnalyzeTradeSetupNotionalTrailingAndMonotonicGuards(t *testing.T) {
	// 1. buildMarketSnapshot computes real closed-bar indicators and excludes still-forming tail bar.
	now := time.Now().UTC().Truncate(15 * time.Minute)
	klines := make([]market.Kline, 60)
	for i := 0; i < 60; i++ {
		openT := now.Add(-time.Duration(59-i) * 15 * time.Minute)
		p := 100.0 + float64(i)*0.5
		klines[i] = market.Kline{
			OpenTime:  openT.UnixMilli(),
			Open:      p - 0.1,
			High:      p + 0.4,
			Low:       p - 0.4,
			Close:     p,
			Volume:    1000,
			CloseTime: openT.Add(15 * time.Minute).UnixMilli(),
		}
	}
	snapRaw := buildMarketSnapshot("SOLUSDT", "15m", market.GateTicker{Last: 129.5}, market.GateContractMetrics{MarkPrice: 129.5}, klines)
	assert.Contains(t, snapRaw, `"last_bar_status":"open"`)
	assert.Contains(t, snapRaw, `"ema_align":"bull"`)
	assert.Contains(t, snapRaw, `"adx14":`)

	// 2. analyze_trade_setup aggregates multi-TF quant + microstructure + Gate MCP intel + blueprint in one call.
	prevMTF, prevOB, prevTF, prevIdx, prevADL, prevDet, prevTiers, prevIntel :=
		assistantGetMultiTFData, assistantGetOrderBook, assistantGetTradeFlow, assistantGetIndexConstituents,
		assistantGetADLRisk, assistantGetContractDetail, assistantGetRiskLimitTiers, assistantFetchMarketIntel
	t.Cleanup(func() {
		assistantGetMultiTFData, assistantGetOrderBook, assistantGetTradeFlow, assistantGetIndexConstituents = prevMTF, prevOB, prevTF, prevIdx
		assistantGetADLRisk, assistantGetContractDetail, assistantGetRiskLimitTiers, assistantFetchMarketIntel = prevADL, prevDet, prevTiers, prevIntel
	})
	series15m := market.BuildTimeframeSeries(klines, "15m", len(klines))
	assistantGetMultiTFData = func(symbol string, _ []string, _ string, _ int) (*market.Data, error) {
		return &market.Data{
			Symbol:        symbol,
			CurrentPrice:  129.5,
			PriceChange1h: 1.5,
			PriceChange4h: 3.2,
			TimeframeData: map[string]*market.TimeframeSeriesData{"15m": series15m, "1h": series15m},
			Derivatives:   &market.DerivativesMetrics{OIChange1hPct: 1.2, TakerLSR5m: 1.4, TopLSRSize: 1.7, AccountLSR: 0.85},
		}, nil
	}
	assistantGetOrderBook = func(context.Context, string, int, float64) (*market.GateOrderBookSummary, error) {
		return &market.GateOrderBookSummary{Contract: "SOL_USDT", SpreadBps: 1.8, EstBuySlippageBps: 2.1}, nil
	}
	assistantGetTradeFlow = func(context.Context, string, int) (*market.GateTradeFlowSummary, error) {
		return &market.GateTradeFlowSummary{Contract: "SOL_USDT", FlowSignal: "aggressive_buying"}, nil
	}
	assistantGetIndexConstituents = func(context.Context, string) (*market.GateIndexConstituentsSummary, error) {
		return &market.GateIndexConstituentsSummary{Contract: "SOL_USDT", GateVsGlobalBps: 1.9}, nil
	}
	assistantGetADLRisk = func(context.Context, string) (*market.GateADLRiskState, error) {
		return &market.GateADLRiskState{Contract: "SOL_USDT", State: "normal"}, nil
	}
	assistantGetContractDetail = func(context.Context, string) (*market.GateContractDetail, error) {
		return &market.GateContractDetail{Contract: "SOL_USDT", Status: "trading", OrderPriceRound: 0.01, QuantoMultiplier: 1, OrderSizeMin: 1}, nil
	}
	assistantGetRiskLimitTiers = func(context.Context, string) ([]market.GateRiskLimitTier, error) {
		return []market.GateRiskLimitTier{{Tier: 1, RiskLimit: 50000, MaintenanceRate: 0.005, LeverageMax: 50}}, nil
	}
	assistantFetchMarketIntel = func(context.Context, string, float64, bool) (*assistantMarketIntel, error) {
		return &assistantMarketIntel{
			Coin: "SOL",
			MacroContext: &gatemcp.MacroContext{
				HasImminentEvent: true,
				UpcomingEvents:   []gatemcp.MacroEvent{{EventName: "US CPI", Imminent: true}},
			},
			OfficialGateNotices: []market.GateOfficialAnnouncement{{ID: 1, Category: "maintenance", Title: "Gate Maintenance Notice"}},
		}, nil
	}

	a := New(nil, nil, DefaultConfig(), slog.Default())
	setupRaw := a.toolAnalyzeTradeSetup(context.Background(), `{"symbol":"SOL","notional_usd":200}`)
	assert.Contains(t, setupRaw, `"setup_grade":"A"`)
	assert.Contains(t, setupRaw, `"suggested_sl":`)
	assert.Contains(t, setupRaw, `"recommended_trailing_offset_pct":`)
	assert.Contains(t, setupRaw, `"imminent_macro_release"`)
	assert.Contains(t, setupRaw, `"gate_official_maintenance:Gate Maintenance Notice"`)
	assert.Contains(t, setupRaw, `"gate_vs_global_bps":1.9`)

	// 3. execute_trade notional_usd auto-conversion, monotonic SL rejection, and native trailing stop!
	stub := &agentTrailingTraderStub{
		manualTradeSizeCheckingTrader: manualTradeSizeCheckingTrader{
			manualTradeTraderBase: manualTradeTraderBase{price: 50000},
		},
		protSnapshot: types.PositionProtection{Status: types.ProtectionStatusBothActive, StopLoss: 49000, TakeProfit: 53000, Known: true},
	}

	// NotionalUSD = 250 -> Quantity = 250 / 50000 = 0.005
	notionalTrade := &TradeAction{Action: "open_long", Symbol: "BTCUSDT", NotionalUSD: 250, Leverage: 5, StopLoss: 49000, TakeProfit: 53000}
	require.NoError(t, validateTradeAction(notionalTrade, false, manualTradeSelectedTrader{}, stub))
	assert.InDelta(t, 0.005, notionalTrade.Quantity, 1e-9)

	// Monotonic SL loosening MUST be rejected BEFORE user confirmation!
	stub.positions = []map[string]interface{}{{"symbol": "BTC_USDT", "side": "long", "positionAmt": 0.01}}
	loosenSL := &TradeAction{Action: "update_stop_loss", Symbol: "BTCUSDT", StopLoss: 48500}
	err := validateTradeAction(loosenSL, false, manualTradeSelectedTrader{}, stub)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "would loosen current stop")

	// Trailing stop requires active hard SL, validates callback & activation, executes cleanly, and formats confirmation.
	trailTrade := &TradeAction{
		ID: "trade_trail_1", Action: "set_trailing_stop", Symbol: "BTCUSDT",
		TrailingOffsetPct: 0.8, TrailingActivationPrice: 51000, TrailingPriceType: "mark",
	}
	require.NoError(t, executeValidatedTrade(trailTrade, false, manualTradeSelectedTrader{}, stub, false))
	assert.Equal(t, 1, stub.trailCalls)
	assert.Equal(t, 0.8, stub.lastTrailReq.CallbackPercent)
	assert.Contains(t, formatTradeConfirmation(trailTrade, "zh"), "追踪回调: 0.80%")

	// Cancel trailing stop works cleanly.
	cancelTrail := &TradeAction{Action: "cancel_trailing_stop", Symbol: "BTCUSDT"}
	require.NoError(t, executeValidatedTrade(cancelTrail, false, manualTradeSelectedTrader{}, stub, false))
	assert.Equal(t, 1, stub.cancelCalls)

	// 4. Brain enriched brief includes Fear & Greed + Macro + HotTopic, and scanNews alerts on official Gate delisting.
	prevFG, prevMac, prevHT, prevAnn, prevTick, prevNews :=
		brainFetchFearGreed, brainFetchMacro, brainFetchHotTopics, brainFetchOfficialAnnouncements, assistantGetTicker, brainFetchNews
	t.Cleanup(func() {
		brainFetchFearGreed, brainFetchMacro, brainFetchHotTopics, brainFetchOfficialAnnouncements = prevFG, prevMac, prevHT, prevAnn
		assistantGetTicker, brainFetchNews = prevTick, prevNews
	})
	assistantGetTicker = func(symbol string) (market.GateTicker, error) {
		return market.GateTicker{Symbol: symbol, Last: 100000, ChangePercent24h: 2.5}, nil
	}
	brainFetchFearGreed = func(context.Context) (*gatemcp.FearGreed, error) {
		return &gatemcp.FearGreed{Value: 68, Label: "Greed"}, nil
	}
	brainFetchMacro = func(context.Context) (*gatemcp.MacroContext, error) {
		return &gatemcp.MacroContext{UpcomingEvents: []gatemcp.MacroEvent{{EventName: "FOMC", EventDate: "2026-12-26", DaysAway: 1.5, Imminent: true}}}, nil
	}
	brainFetchHotTopics = func(context.Context, string, int) ([]gatemcp.HotTopic, error) {
		return []gatemcp.HotTopic{{Direction: "up", Summary: "ETF inflows surge"}}, nil
	}
	brainFetchNews = func(context.Context, int) ([]gatemcp.NewsItem, error) { return nil, nil }
	brainFetchOfficialAnnouncements = func(context.Context, string, int) ([]market.GateOfficialAnnouncement, error) {
		return []market.GateOfficialAnnouncement{{ID: 77, Category: "delisting", Title: "Gate Will Delist TESTUSDT", PublishedAt: time.Now().Unix()}}, nil
	}

	var notes []string
	a.NotifyFunc = func(_ int64, text string) error {
		notes = append(notes, text)
		return nil
	}
	brain := NewBrain(a, slog.Default())
	brain.sendBrief(9)
	require.Len(t, notes, 1)
	assert.Contains(t, notes[0], "恐惧贪婪: 68 (Greed)")
	assert.Contains(t, notes[0], "FOMC")
	assert.Contains(t, notes[0], "ETF inflows surge")

	seen := map[string]bool{}
	var seenOrder []string
	brain.scanNews(seen, &seenOrder)
	require.Len(t, notes, 2)
	assert.Contains(t, notes[1], "Gate Official DELISTING")
	assert.Contains(t, notes[1], "Gate Will Delist TESTUSDT")
}
