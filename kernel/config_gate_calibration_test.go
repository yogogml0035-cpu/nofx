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

// TestStartGatePassingConfigFitsRenderedPrompt is the P2-3 calibration proof:
// for every representative configuration and model window, a start gate that
// passes (conservative estimate + output <= window) must also fit the rendered
// prompt that CheckPromptBudget measures on the first runtime cycle. The test
// logs the config-vs-rendered ratio that motivates ConfigEstimateSafetyPercent.
func TestStartGatePassingConfigFitsRenderedPrompt(t *testing.T) {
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
	windows := []int{128_000, 370_000, 1_000_000}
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
			raw, err := cfg.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			ratioPct := rendered * 100 / estimate.Total
			t.Logf("config=%d conservative=%d rendered=%d ratio=%d%% (system=%d bytes user=%d bytes)",
				estimate.Total, estimate.ConservativeTotal, rendered, ratioPct,
				len(systemPrompt), len(userPrompt))
			for _, window := range windows {
				gate := CheckStrategyTokenGate(&store.TraderFullConfig{
					Strategy: &store.Strategy{Config: string(raw)},
					AIModel: &store.AIModel{
						Name: fmt.Sprintf("Window %d", window), Provider: "deepseek", Enabled: true,
						ContextWindow: window, MaxOutputTokens: 65_536, ReasoningEffort: "low",
					},
				})
				if gate.Blocked {
					blockedCount++
					continue
				}
				allowedCount++
				required := rendered + gate.OutputBudget
				if required > window {
					t.Fatalf("start gate passed a %d window but the rendered prompt estimate %d + output %d = %d exceeds it (config %d, ratio %d%%)",
						window, rendered, gate.OutputBudget, required, estimate.Total, ratioPct)
				}
			}
		})
	}
	if blockedCount == 0 || allowedCount == 0 {
		t.Fatalf("calibration must exercise both blocked and allowed gate decisions (blocked=%d allowed=%d)", blockedCount, allowedCount)
	}
	t.Logf("gate decisions exercised: blocked=%d allowed=%d", blockedCount, allowedCount)
}

// TestStartGateBoundaryMatchesRuntimeEstimate closes the loop for the 370K
// regression: a config whose conservative estimate + output exceeds the window
// is blocked at start, while one that passes is under the rendered estimate too.
func TestStartGateBoundaryMatchesRuntimeEstimate(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	cfg := buildCalibrationConfig("zh", 2, 3, 1457, false)
	estimate := cfg.EstimateTokens()
	ctx := buildCalibrationContext(cfg)
	engine := NewStrategyEngine(&cfg)
	rendered := store.EstimatePromptTokens(engine.BuildSystemPrompt(10000, "balanced"), engine.BuildUserPrompt(ctx))
	raw, err := cfg.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	outputBudget := 10_000

	// 370K (the real proxy review case): raw config estimate + output fits, the
	// rendered prompt + output did not. The gate must now block.
	if estimate.Total+outputBudget > 370_000 {
		t.Fatalf("test setup: raw estimate %d should fit 370K", estimate.Total)
	}
	if rendered+outputBudget <= 370_000 {
		t.Fatalf("test setup: rendered estimate %d should exceed 370K", rendered)
	}
	blocked := CheckStrategyTokenGate(&store.TraderFullConfig{
		Strategy: &store.Strategy{Config: string(raw)},
		AIModel:  &store.AIModel{Name: "Window 370K", Provider: "deepseek", Enabled: true, ContextWindow: 370_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"},
	})
	if !blocked.Blocked {
		t.Fatalf("370K window must be blocked at start; rendered %d + %d > 370000", rendered, outputBudget)
	}

	// 1M: the gate passes and the rendered prompt is under the window.
	allowed := CheckStrategyTokenGate(&store.TraderFullConfig{
		Strategy: &store.Strategy{Config: string(raw)},
		AIModel:  &store.AIModel{Name: "1M", Provider: "deepseek", Enabled: true, ContextWindow: 1_000_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"},
	})
	if allowed.Blocked {
		t.Fatalf("1M model must pass the gate: %+v", allowed)
	}
	if rendered+outputBudget > 1_000_000 {
		t.Fatalf("rendered prompt %d + output %d must fit 1M", rendered, outputBudget)
	}

	// 128K/485K: blocked (same config with a 2000-bar shape is larger).
	cfg485 := buildCalibrationConfig("zh", 2, 3, 2000, false)
	raw485, err := cfg485.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	gate128 := CheckStrategyTokenGate(&store.TraderFullConfig{
		Strategy: &store.Strategy{Config: string(raw485)},
		AIModel:  &store.AIModel{Name: "128K", Provider: "deepseek", Enabled: true, ContextWindow: 128_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"},
	})
	if !gate128.Blocked {
		t.Fatalf("128K/485K must be blocked")
	}
}