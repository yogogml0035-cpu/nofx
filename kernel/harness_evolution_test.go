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
	assert.Contains(t, prompt, "ArmedBlueprint[ETHUSDT]")
	assert.Contains(t, prompt, "exposure: long=$")
}

func TestQuantRegimeADXBreakFVGSweepAndConfluenceGrade(t *testing.T) {
	base := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	n := 40
	klines := make([]market.KlineBar, n)
	ema20 := make([]float64, n)
	ema50 := make([]float64, n)
	for i := 0; i < n; i++ {
		p := 100.0 + float64(i)*1.2
		klines[i] = market.KlineBar{
			Time:   base.Add(time.Duration(i) * 15 * time.Minute).UnixMilli(),
			Open:   p - 0.3,
			High:   p + 0.8,
			Low:    p - 0.8,
			Close:  p,
			Volume: 1000,
		}
		ema20[i] = p - 1.0
		ema50[i] = p - 3.0
	}
	// Create a prior fractal swing high at i=33 (High=146.5) and clean pullback bars at 34-36 so i=33 is the latest prior pivot high.
	klines[32].High, klines[33].High, klines[34].High = 141.0, 146.5, 141.2
	klines[35] = market.KlineBar{Time: klines[35].Time, Open: 141.0, High: 141.8, Low: 140.4, Close: 141.2, Volume: 1000}
	// Create an unmitigated bullish 3-bar FVG between i=36 (High=142.0) and i=38 (Low=145.0).
	klines[36] = market.KlineBar{Time: klines[36].Time, Open: 141.2, High: 142.0, Low: 140.8, Close: 141.9, Volume: 1100}
	klines[37] = market.KlineBar{Time: klines[37].Time, Open: 141.9, High: 146.2, Low: 141.5, Close: 146.0, Volume: 2200}
	klines[38] = market.KlineBar{Time: klines[38].Time, Open: 145.5, High: 146.4, Low: 145.0, Close: 146.2, Volume: 1600}
	// Last closed bar i=39 closes strictly above prior swing high 146.5 from prev close 146.2 -> bos_up!
	klines[39] = market.KlineBar{Time: klines[39].Time, Open: 146.2, High: 149.0, Low: 145.8, Close: 148.5, Volume: 2500}

	series := &market.TimeframeSeriesData{
		Timeframe:   "15m",
		Klines:      klines,
		EMA20Values: ema20,
		EMA50Values: ema50,
		ATR14:       2.0,
		LatestClosedBar: &market.ClosedBarEvidence{
			Timeframe:   "15m",
			Status:      market.ClosedBarStatusClosed,
			BarIndex:    n - 1,
			OpenTimeMs:  klines[n-1].Time,
			CloseTimeMs: klines[n-1].Time + 15*60*1000,
		},
	}

	st, ok := AnalyzeTimeframeStructure(series)
	require.True(t, ok)
	assert.Greater(t, st.ADX14, 25.0, "strong uptrend should register high Wilder ADX14")
	assert.Equal(t, "bos_up", st.StructureBreak, "closing above prior fractal high triggers bos_up")
	assert.Equal(t, "bull_fvg", st.FVGType, "unmitigated 3-bar gap must be detected")
	assert.InDelta(t, 142.0, st.FVGLow, 1e-6)
	assert.InDelta(t, 145.0, st.FVGHigh, 1e-6)

	btc := &market.Data{Symbol: "BTCUSDT", PriceChange4h: 0.5}
	sol := &market.Data{
		Symbol:        "SOLUSDT",
		CurrentPrice:  148.5,
		PriceChange1h: 1.8,
		PriceChange4h: 3.1,
		TimeframeData: map[string]*market.TimeframeSeriesData{"15m": series, "1h": series},
		Derivatives: &market.DerivativesMetrics{
			OIChange1hPct: 1.5,
			TakerLSR5m:    1.4,
			TopLSRSize:    1.8,
			AccountLSR:    0.8, // whales long while retail short -> whale_bull!
		},
	}
	regime := SummarizeCoinRegimeWithBTC(sol, btc)
	assert.Equal(t, "whale_bull", regime.WhaleRetailBias)
	assert.InDelta(t, 2.6, regime.RelStrengthVsBTC, 1e-6)
	assert.GreaterOrEqual(t, regime.ConfluenceScore, 60)
	assert.Equal(t, "A", regime.SetupGrade)

	line := FormatCompactRegimeLine(regime)
	assert.Contains(t, line, "grade=A(")
	assert.Contains(t, line, "brk=[1h:bos_up,15m:bos_up]")
	assert.Contains(t, line, "bull_fvg[142,145]")
	assert.Contains(t, line, "smart=whale_bull")
}

func TestSimulateTradePlanTiersL2SlippageTrailingAndSemanticSelfCorrection(t *testing.T) {
	ctx, engine, closedAt := harnessTestFixture()
	ctx.Account.Principal = 10000
	ctx.Account.AvailableBalance = 9000
	ctx.IsCrossMargin = false
	ctx.MarketDataMap["BTCUSDT"].CurrentPrice = 50000
	ctx.Positions = []PositionInfo{{
		Symbol:           "ETHUSDT",
		Side:             "long",
		EntryPrice:       3000,
		MarkPrice:        3100,
		Quantity:         0.1,
		StopLoss:         2950,
		TakeProfit:       3300,
		ProtectionStatus: ProtectionStatusBothActive,
	}}

	reg := NewReadOnlyToolRegistry(ReadOnlyToolDeps{
		Context:         ctx,
		Principal:       10000,
		PositionPercent: 10, // 1000 USDT notional (valid inside 1-20% range)
		BTCETHLeverage:  50,
		AltcoinLeverage: 20,
		IsCrossMargin:   false,
		ContractDetailFn: func(string) (*market.GateContractDetail, error) {
			return &market.GateContractDetail{
				Contract: "BTC_USDT", Symbol: "BTCUSDT", Status: "trading",
				QuantoMultiplier: 0.0001, OrderSizeMin: 1, OrderPriceRound: 0.1,
				LeverageMin: 1, LeverageMax: 100, MaintenanceRate: 0.003, TakerFeeRate: 0.0005,
			}, nil
		},
		RiskLimitTiersFn: func(string) ([]market.GateRiskLimitTier, error) {
			return []market.GateRiskLimitTier{
				{Tier: 1, RiskLimit: 500, MaintenanceRate: 0.004, LeverageMax: 50},
				{Tier: 2, RiskLimit: 5000, MaintenanceRate: 0.015, LeverageMax: 25}, // 1000 USDT hits Tier 2 (max 25x)!
			}, nil
		},
		FeeRateFn: func(string) (float64, float64, error) { return 0.0004, 0.00015, nil },
		OrderBookFn: func(string, int, float64) (*market.GateOrderBookSummary, error) {
			return &market.GateOrderBookSummary{Contract: "BTC_USDT", SpreadBps: 1.5, EstBuySlippageBps: 2.2}, nil
		},
		IndexConstituentsFn: func(string) (*market.GateIndexConstituentsSummary, error) {
			return &market.GateIndexConstituentsSummary{Contract: "BTC_USDT", GateVsGlobalBps: 3.1, MaxSpreadBps: 5.4}, nil
		},
	})

	// 1. Leverage 30x exceeds Tier 2 max 25x -> blocked with tier info + live L2 slippage + custom fee.
	rawSim, _ := reg.Execute(context.Background(), 1, mcp.ToolCall{
		ID: "sim-tier",
		Function: mcp.ToolCallFunction{
			Name:      ToolSimulateTradePlan,
			Arguments: `{"symbol":"BTCUSDT","side":"long","leverage":30,"stop_loss":49500,"take_profit":52000,"structure_timeframe":"15m","structure_closed_at":"` + closedAt + `"}`,
		},
	})
	assert.Contains(t, rawSim, `"passes_all_gates":false`)
	assert.Contains(t, rawSim, "risk-limit tier 2 max 25x")
	assert.Contains(t, rawSim, `"taker_fee_rate":0.0004`)
	assert.Contains(t, rawSim, `"est_l2_slippage_bps":2.2`)
	assert.Contains(t, rawSim, `"recommended_max_leverage":`)

	// 2. Trailing stop simulation validates active hard SL and offset bounds.
	rawTrail, _ := reg.Execute(context.Background(), 1, mcp.ToolCall{
		ID: "sim-trail",
		Function: mcp.ToolCallFunction{
			Name:      ToolSimulateTradePlan,
			Arguments: `{"action":"set_trailing_stop","symbol":"ETHUSDT","trailing_offset_pct":1.2,"trailing_activation_price":3120}`,
		},
	})
	assert.Contains(t, rawTrail, `"passes_all_gates":true`)
	assert.Contains(t, rawTrail, `"hard_stop_loss_preserved":2950`)

	// 3. Order book tool includes index_constituents.
	rawOB, _ := reg.Execute(context.Background(), 1, mcp.ToolCall{
		ID:       "ob-idx",
		Function: mcp.ToolCallFunction{Name: ToolGetOrderBookAndFlow, Arguments: `{"symbol":"BTCUSDT"}`},
	})
	assert.Contains(t, rawOB, `"index_constituents"`)
	assert.Contains(t, rawOB, `"gate_vs_global_bps":3.1`)

	// 4. Semantic self-correction: Round 1 proposes SL exceeding 2% cap -> Harness sends deterministic hint -> Round 2 fixes SL & passes!
	ctx.Positions = nil
	ctx.Account.Principal = 1000
	ctx.Account.AvailableBalance = 900
	client := &harnessFakeClient{
		steps: []func(*mcp.Request) (*mcp.LLMResponse, error){
			func(_ *mcp.Request) (*mcp.LLMResponse, error) {
				// Default PositionPercent=10% => notional=100 USDT, 2% cap=20 USDT => max SL dist=20% (40000).
				// SL=35000 is 30% away (30 USDT > 20 USDT cap) -> rejected on Round 1!
				return &mcp.LLMResponse{
					Content: `<reasoning>Strong breakout long.</reasoning><decision>[{"symbol":"BTCUSDT","action":"open_long","leverage":5,"stop_loss":35000,"take_profit":58000,"confidence":85,"structure_timeframe":"15m","structure_closed_at":"` + closedAt + `"}]</decision>`,
				}, nil
			},
			func(req *mcp.Request) (*mcp.LLMResponse, error) {
				assert.Equal(t, "none", req.ToolChoice)
				lastMsg := req.Messages[len(req.Messages)-1].Content
				assert.Contains(t, lastMsg, "exceeds 2% of principal")
				assert.Contains(t, lastMsg, "safe_sl>=")
				// Model adjusts SL tightly inside 2% cap (48500 -> 3% away, 3 USDT <= 20 USDT).
				return &mcp.LLMResponse{
					Content: `<decision>[{"symbol":"BTCUSDT","action":"open_long","leverage":5,"stop_loss":48500,"take_profit":58000,"confidence":85,"structure_timeframe":"15m","structure_closed_at":"` + closedAt + `"}]</decision>`,
				}, nil
			},
		},
	}
	got, err := RunDecisionHarness(ctx, client, engine, "balanced", DefaultHarnessBudget())
	require.NoError(t, err)
	require.Len(t, got.Decisions, 1)
	assert.Equal(t, "open_long", got.Decisions[0].Action)
	assert.InDelta(t, 48500.0, got.Decisions[0].StopLoss, 1e-6)
	assert.Equal(t, 2, got.HarnessSummary.Rounds)
	assert.Equal(t, "acted", got.HarnessSummary.DecisionKind)
	assert.Contains(t, got.CoTTrace, "Strong breakout long.")
}
