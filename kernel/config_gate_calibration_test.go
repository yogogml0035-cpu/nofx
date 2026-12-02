package kernel

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"nofx/market"
	"nofx/store"
)

// buildCalibrationConfig builds a config-level estimate representative of a
// real trading strategy: static coins, the requested timeframes and K-line
// count, and optionally the indicator arrays that the runtime prompt renders.
func buildCalibrationConfig(lang string, coins, timeframes, klineCount int, allIndicators bool) store.StrategyConfig {
	cfg := store.GetDefaultStrategyConfig(lang)
	cfg.CoinSource.StaticCoins = nil
	for i := 0; i < coins; i++ {
		cfg.CoinSource.StaticCoins = append(cfg.CoinSource.StaticCoins, fmt.Sprintf("COIN%02dUSDT", i))
	}
	cfg.Indicators.Klines.SelectedTimeframes = nil
	for i, tf := range []string{"5m", "15m", "1h", "4h"} {
		if i >= timeframes {
			break
		}
		cfg.Indicators.Klines.SelectedTimeframes = append(cfg.Indicators.Klines.SelectedTimeframes, tf)
	}
	cfg.Indicators.Klines.PrimaryTimeframe = cfg.Indicators.Klines.SelectedTimeframes[0]
	cfg.Indicators.Klines.PrimaryCount = klineCount
	if allIndicators {
		cfg.Indicators.EnableEMA = true
		cfg.Indicators.EnableMACD = true
		cfg.Indicators.EnableRSI = true
		cfg.Indicators.EnableBOLL = true
		cfg.Indicators.EnableATR = true
	}
	return cfg
}

// buildCalibrationContext renders the same market data the runtime prompt
// consumes: one K-line series per coin/timeframe plus the indicator arrays the
// enabled indicators would attach.
func buildCalibrationContext(cfg store.StrategyConfig) *Context {
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	interval := int64(5 * time.Minute / time.Millisecond)
	dataMap := make(map[string]*market.Data, len(cfg.CoinSource.StaticCoins))
	candidates := make([]CandidateCoin, 0, len(cfg.CoinSource.StaticCoins))
	for ci, symbol := range cfg.CoinSource.StaticCoins {
		data := &market.Data{
			Symbol:        symbol,
			CurrentPrice:  65000 + float64(ci)*125.5,
			PriceChange1h: 0.42,
			PriceChange4h: -1.13,
			TimeframeData: make(map[string]*market.TimeframeSeriesData, len(cfg.Indicators.Klines.SelectedTimeframes)),
		}
		if cfg.Indicators.EnableOI {
			data.OpenInterest = &market.OIData{Latest: 123456789.12, Average: 120000000.5}
		}
		if cfg.Indicators.EnableFundingRate {
			rate := 0.0000123
			data.FundingRate = &rate
		}
		for ti, tf := range cfg.Indicators.Klines.SelectedTimeframes {
			count := cfg.Indicators.Klines.PrimaryCount
			series := &market.TimeframeSeriesData{
				Timeframe:         tf,
				LastBarStatus:     "closed",
				LastClosedBarTime: base + int64(count-1)*interval,
				Klines:            make([]market.KlineBar, count),
			}
			for i := 0; i < count; i++ {
				p := 65000 + float64(ci)*125.5 + float64(ti)*3.25 + float64(i)*0.75
				series.Klines[i] = market.KlineBar{
					Time:   base + int64(i)*interval,
					Open:   p,
					High:   p + 42.125,
					Low:    p - 37.5,
					Close:  p + 1.25,
					Volume: 1234.5678,
				}
			}
			if cfg.Indicators.EnableEMA {
				series.EMA20Values = make([]float64, count)
				series.EMA50Values = make([]float64, count)
				for i := 0; i < count; i++ {
					series.EMA20Values[i] = 65100.1234 + float64(i)*0.01
					series.EMA50Values[i] = 65050.5678 + float64(i)*0.02
				}
			}
			if cfg.Indicators.EnableMACD {
				series.MACDValues = make([]float64, count)
				for i := 0; i < count; i++ {
					series.MACDValues[i] = 12.3456 - float64(i)*0.001
				}
			}
			if cfg.Indicators.EnableRSI {
				series.RSI7Values = make([]float64, count)
				series.RSI14Values = make([]float64, count)
				for i := 0; i < count; i++ {
					series.RSI7Values[i] = 55.4321 + float64(i%20)*0.1
					series.RSI14Values[i] = 52.1234 + float64(i%20)*0.05
				}
			}
			if cfg.Indicators.EnableBOLL {
				series.BOLLUpper = make([]float64, count)
				series.BOLLMiddle = make([]float64, count)
				series.BOLLLower = make([]float64, count)
				for i := 0; i < count; i++ {
					series.BOLLUpper[i] = 66200.9876 + float64(i)*0.03
					series.BOLLMiddle[i] = 65100.1234 + float64(i)*0.02
					series.BOLLLower[i] = 64000.5678 + float64(i)*0.01
				}
			}
			if cfg.Indicators.EnableATR {
				series.ATR14 = 812.3456
			}
			data.TimeframeData[tf] = series
		}
		dataMap[symbol] = data
		candidates = append(candidates, CandidateCoin{Symbol: symbol, Sources: []string{"static"}})
	}
	return &Context{
		CurrentTime:    "2026-12-02 12:00:00 UTC",
		CallCount:      1,
		CandidateCoins: candidates,
		MarketDataMap:  dataMap,
		Account:        AccountInfo{Principal: 10000, TotalEquity: 10000, AvailableBalance: 10000, PositionCount: 0},
	}
}

// TestStartGateUsesProductionRenderedPrompt proves the save/start gate basis is
// the same production prompt renderer the runtime uses: a gate that passes must
// fit the rendered prompt + output in the window, and the gate's reported
// estimate must equal the independently rendered estimate.
func TestStartGateUsesProductionRenderedPrompt(t *testing.T) {
	cases := []struct {
		name          string
		lang          string
		coins         int
		timeframes    int
		klines        int
		allIndicators bool
	}{
		{"2x3x300 default indicators", "zh", 2, 3, 300, false},
		{"2x3x300 all indicators", "zh", 2, 3, 300, true},
		{"352K real-shape default indicators", "zh", 2, 3, 1457, false},
		{"352K real-shape all indicators", "zh", 2, 3, 1457, true},
		{"128K/485K shape", "zh", 2, 3, 2000, false},
		{"1M max-scale default", "en", 10, 4, 2000, false},
		{"1M max-scale all indicators", "en", 10, 4, 2000, true},
		{"single coin single timeframe", "zh", 1, 1, 2000, true},
		{"tiny config", "zh", 1, 1, 20, false},
	}
	windows := []int{8_192, 14_377, 128_000, 370_000, 400_000, 420_000, 1_000_000}
	blockedCount, allowedCount := 0, 0
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := buildCalibrationConfig(tc.lang, tc.coins, tc.timeframes, tc.klines, tc.allIndicators)
			estimate := cfg.EstimateTokens()
			ctx := buildCalibrationContext(cfg)
			engine := NewStrategyEngine(&cfg)
			systemPrompt := engine.BuildSystemPrompt(10000, "balanced")
			userPrompt := engine.BuildUserPrompt(ctx)
			rendered := store.EstimatePromptTokens(systemPrompt, userPrompt)
			if !strings.Contains(userPrompt, "=== COIN00USDT Market Data ===") {
				t.Fatalf("calibration context did not render the expected market block")
			}
			production := EstimateStrategyPromptTokens(&cfg)
			if !production.Rendered || production.InputTokens != rendered {
				t.Fatalf("production rendered estimate %+v must equal the test render %d", production, rendered)
			}
			raw, err := cfg.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			ratioPct := rendered * 100 / estimate.Total
			t.Logf("config=%d rendered=%d ratio=%d%% (system=%d bytes user=%d bytes)",
				estimate.Total, rendered, ratioPct, len(systemPrompt), len(userPrompt))
			for _, window := range windows {
				gate := CheckStrategyTokenGate(&store.TraderFullConfig{
					Strategy: &store.Strategy{Config: string(raw)},
					AIModel: &store.AIModel{
						Name: fmt.Sprintf("Window %d", window), Provider: "deepseek", Enabled: true,
						ContextWindow: window, MaxOutputTokens: 65_536, ReasoningEffort: "low",
					},
				})
				if gate.PromptEstimate != rendered {
					t.Fatalf("gate prompt estimate %d must equal the rendered prompt %d", gate.PromptEstimate, rendered)
				}
				if gate.Blocked {
					blockedCount++
					continue
				}
				allowedCount++
				required := rendered + gate.OutputBudget
				if required > window {
					t.Fatalf("start gate passed a %d window but rendered %d + output %d = %d exceeds it",
						window, rendered, gate.OutputBudget, required)
				}
			}
		})
	}
	if blockedCount == 0 || allowedCount == 0 {
		t.Fatalf("calibration must exercise both blocked and allowed gate decisions (blocked=%d allowed=%d)", blockedCount, allowedCount)
	}
	t.Logf("gate decisions exercised: blocked=%d allowed=%d", blockedCount, allowedCount)
}

// TestRenderedGateBoundaryCases covers the CTO-required windows with the real
// 352K shape: 1M/352K allowed, 400K/420K allowed when the rendered prompt fits,
// 370K blocked because the rendered prompt itself overflows, 128K/485K blocked.
func TestRenderedGateBoundaryCases(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	cfg := buildCalibrationConfig("zh", 2, 3, 1457, false)
	rendered := EstimateStrategyPromptTokens(&cfg)
	if !rendered.Rendered {
		t.Fatal("production renderer must render the 352K shape")
	}
	raw, err := cfg.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	outputBudget := 10_000
	if rendered.InputTokens+outputBudget > 400_000 {
		t.Fatalf("test setup: rendered %d + %d must fit 400K", rendered.InputTokens, outputBudget)
	}
	if rendered.InputTokens+outputBudget <= 370_000 {
		t.Fatalf("test setup: rendered %d + %d must overflow 370K", rendered.InputTokens, outputBudget)
	}
	gate := func(window int) StrategyTokenGateResult {
		return CheckStrategyTokenGate(&store.TraderFullConfig{
			Strategy: &store.Strategy{Config: string(raw)},
			AIModel: &store.AIModel{
				Name: fmt.Sprintf("Window %d", window), Provider: "deepseek", Enabled: true,
				ContextWindow: window, MaxOutputTokens: 65_536, ReasoningEffort: "low",
			},
		})
	}
	if gate(1_000_000).Blocked {
		t.Fatalf("1M/352K must be allowed")
	}
	if gate(420_000).Blocked {
		t.Fatalf("420K must be allowed when rendered %d + 10K fits", rendered.InputTokens)
	}
	if gate(400_000).Blocked {
		t.Fatalf("400K must be allowed when rendered %d + 10K fits", rendered.InputTokens)
	}
	if !gate(370_000).Blocked {
		t.Fatalf("370K must be blocked when rendered %d + 10K overflows", rendered.InputTokens)
	}
	if !gate(128_000).Blocked {
		t.Fatalf("128K must be blocked for the 352K shape")
	}

	cfg485 := buildCalibrationConfig("zh", 2, 3, 2000, false)
	raw485, err := cfg485.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	gate485 := CheckStrategyTokenGate(&store.TraderFullConfig{
		Strategy: &store.Strategy{Config: string(raw485)},
		AIModel:  &store.AIModel{Name: "128K", Provider: "deepseek", Enabled: true, ContextWindow: 128_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"},
	})
	if !gate485.Blocked {
		t.Fatalf("128K/485K must be blocked")
	}
}

// TestTinyConfigsAreBlockedByRenderedPrompt covers A3-04: a tiny strategy used
// to pass an 8K/14K gate but fail on the first runtime cycle. The rendered
// basis includes the fixed system prompt, so those windows are now blocked.
func TestTinyConfigsAreBlockedByRenderedPrompt(t *testing.T) {
	cfg := buildCalibrationConfig("zh", 1, 1, 20, false)
	rendered := EstimateStrategyPromptTokens(&cfg)
	if !rendered.Rendered || rendered.InputTokens < 4_000 {
		t.Fatalf("tiny config rendered estimate = %+v, want >= 4000", rendered)
	}
	raw, err := cfg.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	gate := func(window, maxOutput int) StrategyTokenGateResult {
		return CheckStrategyTokenGate(&store.TraderFullConfig{
			Strategy: &store.Strategy{Config: string(raw)},
			AIModel: &store.AIModel{
				Name: "tiny", Provider: "deepseek", Enabled: true,
				ContextWindow: window, MaxOutputTokens: maxOutput, ReasoningEffort: "low",
			},
		})
	}
	// 8K model with a 4K output cap: rendered + 4096 must overflow 8192.
	if !gate(8_192, 4_096).Blocked {
		t.Fatalf("8K/4K tiny config must be blocked (rendered %d)", rendered.InputTokens)
	}
	// The old 14,377 window case: rendered + 10K fits there, so it is allowed;
	// one token below the required amount must block.
	required := rendered.InputTokens + 10_000
	if gate(required-1, 65_536).Blocked != true {
		t.Fatalf("window one token below rendered+output must be blocked")
	}
	if gate(required, 65_536).Blocked {
		t.Fatalf("window exactly rendered+output must pass")
	}
}

// TestRenderedHeadroomCoversTypicalPositionsAndOrders covers A3-10 under the
// rendered basis: 10 positions + 50 recent orders add ~12.7K tokens and still
// fit the 400K headroom of the 352K shape.
func TestRenderedHeadroomCoversTypicalPositionsAndOrders(t *testing.T) {
	cfg := buildCalibrationConfig("zh", 2, 3, 1457, false)
	ctx := buildCalibrationContext(cfg)
	engine := NewStrategyEngine(&cfg)
	base := store.EstimatePromptTokens(engine.BuildSystemPrompt(10000, "balanced"), engine.BuildUserPrompt(ctx))

	baseMs := int64(1_765_000_000_000)
	for i := 0; i < 10; i++ {
		ctx.Positions = append(ctx.Positions, PositionInfo{
			Symbol:              fmt.Sprintf("POS%02dUSDT", i),
			Side:                "long",
			EntryPrice:          64000 + float64(i),
			MarkPrice:           65000 + float64(i),
			Quantity:            0.05,
			Leverage:            5,
			UnrealizedPnL:       12.34,
			UnrealizedPnLPct:    1.23,
			PeakPnLPct:          2.34,
			LiquidationPrice:    52000,
			MarginUsed:          650,
			EntryTimeMs:         baseMs,
			EntryTimeSource:     "db_position",
			SnapshotTimeMs:      baseMs + 3_600_000,
			HoldingSeconds:      3600,
			PositionValue:       3250,
			CanPartialClose:     true,
			StopLoss:            63000,
			TakeProfit:          68000,
			ProtectionConfirmed: true,
			FeesKnown:           true,
			OriginalReason:      "breakout continuation with volume confirmation",
		})
	}
	for i := 0; i < 50; i++ {
		ctx.RecentOrders = append(ctx.RecentOrders, RecentOrder{
			Symbol:       fmt.Sprintf("ORD%02dUSDT", i),
			Side:         "long",
			EntryPrice:   64000 + float64(i),
			ExitPrice:    64500 + float64(i),
			RealizedPnL:  12.5,
			PnLPct:       1.25,
			EntryTime:    "2026-12-01 10:00:00 UTC",
			ExitTime:     "2026-12-01 12:00:00 UTC",
			HoldDuration: "2h0m0s (7200s)",
			NetPnL:       11.9,
			Leverage:     5,
			ExitSource:   "model",
			BasisRef:     "decision #1",
			HoldSeconds:  7200,
		})
	}
	withLive := store.EstimatePromptTokens(engine.BuildSystemPrompt(10000, "balanced"), engine.BuildUserPrompt(ctx))
	delta := withLive - base
	t.Logf("rendered base=%d with 10 positions + 50 orders=%d delta=%d", base, withLive, delta)
	if delta <= 0 {
		t.Fatalf("positions/orders must add prompt tokens")
	}
	required := withLive + 10_000
	if required > 400_000 {
		t.Fatalf("10 positions + 50 orders (%d) must fit the 400K headroom: required %d", delta, required)
	}
}
