package kernel

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/market"
	"nofx/mcp"
	"nofx/store"
)

func TestMarketRegimeVWAPRSIDivergenceAndCandleSweep(t *testing.T) {
	base := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	n := 30
	klines := make([]market.KlineBar, n)
	rsi14 := make([]float64, n)
	ema20 := make([]float64, n)
	ema50 := make([]float64, n)
	for i := 0; i < n; i++ {
		closePx := 100.0 + float64(i)*0.2
		klines[i] = market.KlineBar{
			Time:   base.Add(time.Duration(i) * 15 * time.Minute).UnixMilli(),
			Open:   closePx - 0.1,
			High:   closePx + 0.5,
			Low:    closePx - 0.5,
			Close:  closePx,
			Volume: 1000,
		}
		rsi14[i] = 50
		ema20[i] = closePx - 0.2
		ema50[i] = closePx - 1.0
	}
	// Construct two closed fractal swing lows with bullish RSI divergence:
	// pivot low 1 at i=20 (Low=96.0, RSI=30), pivot low 2 at i=26 (Low=94.5 < 96.0, RSI=38 > 30+2.5).
	klines[19].Low, klines[20].Low, klines[21].Low = 98.0, 96.0, 98.5
	rsi14[20] = 30.0
	klines[25].Low, klines[26].Low, klines[27].Low = 97.5, 94.5, 97.8
	rsi14[26] = 38.0

	// Last closed bar (i=29): classic bullish liquidity sweep hammer with 1.8x volume.
	klines[29] = market.KlineBar{
		Time:   base.Add(29 * 15 * time.Minute).UnixMilli(),
		Open:   105.6,
		High:   106.0,
		Low:    102.0, // lower wick = 3.6 / 4.0 = 90% >= 55%
		Close:  105.8,
		Volume: 1800,
	}

	series := &market.TimeframeSeriesData{
		Timeframe:   "15m",
		Klines:      klines,
		EMA20Values: ema20,
		EMA50Values: ema50,
		RSI14Values: rsi14,
		ATR14:       1.5,
		LatestClosedBar: &market.ClosedBarEvidence{
			Timeframe:   "15m",
			Status:      market.ClosedBarStatusClosed,
			BarIndex:    n - 1,
			OpenTimeMs:  base.Add(29 * 15 * time.Minute).UnixMilli(),
			CloseTimeMs: base.Add(30 * 15 * time.Minute).UnixMilli(),
		},
	}

	st, ok := AnalyzeTimeframeStructure(series)
	require.True(t, ok)
	assert.Greater(t, st.VWAP20, 0.0)
	assert.Equal(t, "bull_div", st.RSIDivergence)
	assert.Equal(t, "bull_sweep", st.CandleSignal)

	regime := SummarizeCoinRegime(&market.Data{
		Symbol:        "BTCUSDT",
		CurrentPrice:  105.8,
		TimeframeData: map[string]*market.TimeframeSeriesData{"15m": series},
	})
	assert.Contains(t, regime.EdgeSignals, "15m:bull_div")
	assert.Contains(t, regime.EdgeSignals, "15m:bull_sweep")

	line := FormatCompactRegimeLine(regime)
	assert.Contains(t, line, "vwap=")
	assert.Contains(t, line, "edge=[15m:bull_div,15m:bull_sweep]")
}

func TestSimulateTradePlanLiqSafetyADLAndProtectionUpdate(t *testing.T) {
	series := syntheticSeries("15m", 15*time.Minute, 40, 50000)
	ev := series.ClosedEvidence()
	closedAt := time.UnixMilli(ev.CloseTimeMs).UTC().Format(time.RFC3339)

	detail := &market.GateContractDetail{
		Contract:              "BTC_USDT",
		Symbol:                "BTCUSDT",
		Status:                "trading",
		QuantoMultiplier:      0.0001,
		OrderSizeMin:          1,
		OrderSizeMax:          100000,
		OrderPriceRound:       0.1,
		LeverageMin:           1,
		LeverageMax:           100,
		TakerFeeRate:          0.0005,
		MaintenanceRate:       0.005,
		FundingRateIndicative: 0.0006,
		FundingNextApplyMs:    time.Now().UTC().Add(15 * time.Minute).UnixMilli(),
	}

	ctx := &Context{
		Account: AccountInfo{
			Principal:        1000,
			TotalEquity:      1000,
			AvailableBalance: 900,
		},
		BTCETHLeverage:  20,
		AltcoinLeverage: 10,
		IsCrossMargin:   false,
		MarketDataMap: map[string]*market.Data{
			"BTCUSDT": {
				Symbol:        "BTCUSDT",
				CurrentPrice:  50000,
				TimeframeData: map[string]*market.TimeframeSeriesData{"15m": series},
			},
		},
	}

	reg := NewReadOnlyToolRegistry(ReadOnlyToolDeps{
		Context:          ctx,
		Principal:        1000,
		PositionPercent:  10,
		BTCETHLeverage:   20,
		AltcoinLeverage:  10,
		IsCrossMargin:    false,
		ContractDetailFn: func(string) (*market.GateContractDetail, error) { return detail, nil },
		ADLRiskFn: func(string) (*market.GateADLRiskState, error) {
			return &market.GateADLRiskState{Contract: "BTC_USDT", State: "warning"}, nil
		},
	})

	// 1. Isolated 20x long with SL below estimated liquidation (~47775) MUST be hard-blocked.
	raw, trace := reg.Execute(context.Background(), 1, mcp.ToolCall{
		ID: "sim-liq-block",
		Function: mcp.ToolCallFunction{
			Name:      ToolSimulateTradePlan,
			Arguments: `{"symbol":"BTCUSDT","side":"long","leverage":20,"stop_loss":46000,"take_profit":54000,"structure_timeframe":"15m","structure_closed_at":"` + closedAt + `"}`,
		},
	})
	assert.Empty(t, trace.Error)
	var simResp struct {
		PassesAllGates      bool     `json:"passes_all_gates"`
		SLBeforeLiquidation bool     `json:"sl_before_liquidation"`
		EstLiqPrice         float64  `json:"est_liq_price"`
		MaxSafeSLPrice      float64  `json:"max_safe_sl_price"`
		ADLRiskState        string   `json:"adl_risk_state"`
		BlockingReasons     []string `json:"blocking_reasons"`
		Warnings            []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &simResp))
	assert.False(t, simResp.PassesAllGates)
	assert.False(t, simResp.SLBeforeLiquidation)
	assert.Greater(t, simResp.EstLiqPrice, 46000.0)
	assert.Greater(t, simResp.MaxSafeSLPrice, 0.0)
	assert.Equal(t, "warning", simResp.ADLRiskState)
	assert.Contains(t, raw, "isolated stop_loss")
	assert.Contains(t, raw, "imminent funding settlement")
	assert.Contains(t, raw, "Gate ADL risk state")

	// 2. Cross-margin mode turns liquidation safety into warning instead of hard block when other gates pass.
	ctx.IsCrossMargin = true
	regCross := NewReadOnlyToolRegistry(ReadOnlyToolDeps{
		Context:          ctx,
		Principal:        1000,
		PositionPercent:  10,
		BTCETHLeverage:   20,
		IsCrossMargin:    true,
		ContractDetailFn: func(string) (*market.GateContractDetail, error) { return detail, nil },
		ADLRiskFn: func(string) (*market.GateADLRiskState, error) {
			return &market.GateADLRiskState{State: "normal"}, nil
		},
	})
	rawCross, _ := regCross.Execute(context.Background(), 1, mcp.ToolCall{
		ID: "sim-cross",
		Function: mcp.ToolCallFunction{
			Name:      ToolSimulateTradePlan,
			Arguments: `{"symbol":"BTCUSDT","side":"long","leverage":20,"stop_loss":47000,"take_profit":54000,"structure_timeframe":"15m","structure_closed_at":"` + closedAt + `"}`,
		},
	})
	assert.Contains(t, rawCross, `"margin_mode":"cross"`)
	assert.Contains(t, rawCross, "cross-margin stop_loss")
	assert.NotContains(t, rawCross, "isolated stop_loss")

	// 3. Protection update simulation: monotonic SL rejection + sl_only TP restoration pass.
	ctx.Positions = []PositionInfo{{
		Symbol:                  "BTCUSDT",
		Side:                    "long",
		Quantity:                0.01,
		EntryPrice:              49500,
		MarkPrice:               50000,
		StopLoss:                49000,
		TakeProfit:              0,
		ProtectionStatus:        ProtectionStatusSLOnly,
		ProtectionCoverageValid: true,
	}}
	// Tightening SL fails if trying to loosen (48500 < 49000) AND because sl_only isn't both_active.
	rawLoosen, _ := regCross.Execute(context.Background(), 1, mcp.ToolCall{
		ID: "sim-sl-loosen",
		Function: mcp.ToolCallFunction{
			Name:      ToolSimulateTradePlan,
			Arguments: `{"action":"update_stop_loss","symbol":"BTCUSDT","stop_loss":48500}`,
		},
	})
	assert.Contains(t, rawLoosen, `"passes_all_gates":false`)
	assert.Contains(t, rawLoosen, "would loosen current stop")

	// Restoring missing TP on sl_only position passes all gates!
	rawRestoreTP, _ := regCross.Execute(context.Background(), 1, mcp.ToolCall{
		ID: "sim-tp-restore",
		Function: mcp.ToolCallFunction{
			Name:      ToolSimulateTradePlan,
			Arguments: `{"action":"update_take_profit","symbol":"BTCUSDT","take_profit":52500.03}`,
		},
	})
	assert.Contains(t, rawRestoreTP, `"passes_all_gates":true`)
	assert.Contains(t, rawRestoreTP, `"aligned_price":52500.1`)
}

func TestOrderBookAndFlowIncludesTradeFlowPremiumAndADL(t *testing.T) {
	reg := NewReadOnlyToolRegistry(ReadOnlyToolDeps{
		Context: &Context{
			Account: AccountInfo{Principal: 1000},
		},
		Principal:       1000,
		PositionPercent: 10,
		OrderBookFn: func(string, int, float64) (*market.GateOrderBookSummary, error) {
			return &market.GateOrderBookSummary{Contract: "BTC_USDT", BestBid: 50000, BestAsk: 50001, SpreadBps: 0.2}, nil
		},
		TradeFlowFn: func(string, int) (*market.GateTradeFlowSummary, error) {
			return &market.GateTradeFlowSummary{Contract: "BTC_USDT", BuyVolumeUSD: 500000, SellVolumeUSD: 120000, NetDeltaUSD: 380000, FlowSignal: "aggressive_buying"}, nil
		},
		LiquidationsFn: func(string, int) (*market.GateLiquidationSummary, error) {
			return &market.GateLiquidationSummary{Contract: "BTC_USDT", ShortLiqUSD: 90000}, nil
		},
		FundingHistFn: func(string, int) ([]market.GateFundingPoint, error) {
			return []market.GateFundingPoint{{Rate: 0.0001}}, nil
		},
		PremiumIndexFn: func(string) (*market.GatePremiumIndexSummary, error) {
			return &market.GatePremiumIndexSummary{Contract: "BTC_USDT", LatestBasisBps: 4.2, BasisTrend: "premium_expanding"}, nil
		},
		ADLRiskFn: func(string) (*market.GateADLRiskState, error) {
			return &market.GateADLRiskState{Contract: "BTC_USDT", State: "normal"}, nil
		},
	})

	raw, trace := reg.Execute(context.Background(), 1, mcp.ToolCall{
		ID:       "ob-flow",
		Function: mcp.ToolCallFunction{Name: ToolGetOrderBookAndFlow, Arguments: `{"symbol":"BTCUSDT","depth":20}`},
	})
	assert.Empty(t, trace.Error)
	assert.Contains(t, raw, `"aggressive_buying"`)
	assert.Contains(t, raw, `"premium_expanding"`)
	assert.Contains(t, raw, `"adl_risk_state":"normal"`)
}

func TestMemoryUpdateUnmarshalExtendedWatchpointFieldsAndPromptRender(t *testing.T) {
	rawMem := `{"symbol":"ETHUSDT","thesis":"15m breakout long","bias":"long","setup_type":"breakout","watch_above":3200,"confirm_tf":"15m","invalidate_below":3050,"planned_entry":3205,"planned_sl":3140,"planned_tp":3380,"planned_leverage":5,"ttl_minutes":90}`
	var mu MemoryUpdate
	require.NoError(t, json.Unmarshal([]byte(rawMem), &mu))
	assert.Equal(t, "15m", mu.ConfirmTimeframe)
	assert.Equal(t, 3050.0, mu.InvalidateBelow)
	assert.Equal(t, 3205.0, mu.PlannedEntry)
	assert.Equal(t, 3140.0, mu.PlannedSL)
	assert.Equal(t, 3380.0, mu.PlannedTP)
	assert.Equal(t, 5, mu.PlannedLeverage)

	ctx := &Context{
		CurrentTime:   "2026-12-24 02:00:00",
		CallCount:     5,
		TriggerReason: "watchpoint_hit:ETHUSDT:close_above_15m@3205(bias=long,setup=breakout)",
		IsCrossMargin: false,
		Account:       AccountInfo{Principal: 1000, TotalEquity: 1010, AvailableBalance: 900, PositionCount: 1},
		Positions: []PositionInfo{{
			Symbol:           "BTCUSDT",
			Side:             "long",
			Quantity:         0.01,
			EntryPrice:       50000,
			MarkPrice:        50500,
			LiquidationPrice: 45000,
			Leverage:         10,
			StopLoss:         49500,
			TakeProfit:       0,
			ProtectionStatus: ProtectionStatusSLOnly,
		}},
	}
	cfg := store.GetDefaultStrategyConfig("en")
	prompt := RenderCompactUserPrompt(ctx, &cfg, []CompactMemory{{
		Symbol:           "ETHUSDT",
		Thesis:           mu.Thesis,
		Bias:             mu.Bias,
		SetupType:        mu.SetupType,
		WatchAbove:       mu.WatchAbove,
		ConfirmTimeframe: mu.ConfirmTimeframe,
		InvalidateBelow:  mu.InvalidateBelow,
		PlannedEntry:     mu.PlannedEntry,
		PlannedSL:        mu.PlannedSL,
		PlannedTP:        mu.PlannedTP,
		PlannedLeverage:  mu.PlannedLeverage,
	}}, 4)
	assert.Contains(t, prompt, "mode=isolated")
	assert.Contains(t, prompt, "WatchpointWakeup: watchpoint_hit:ETHUSDT:close_above_15m@3205")
	assert.Contains(t, prompt, "dist_liq=")
	assert.Contains(t, prompt, "[TP_MISSING: call update_take_profit to restore]")
	assert.Contains(t, prompt, "confirm_tf=15m")
	assert.Contains(t, prompt, "inv_below=3050")
	assert.Contains(t, prompt, "plan=[entry=3205,sl=3140,tp=3380,lev=5x]")
}
