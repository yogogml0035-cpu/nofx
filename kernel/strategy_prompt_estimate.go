package kernel

import (
	"strings"
	"time"

	"nofx/market"
	"nofx/mcp"
	"nofx/store"
)

// StrategyPromptEstimate is the gate/save-time estimate for one strategy.
// InputTokens is measured with the same production prompt builder and the same
// conservative token estimator the runtime CheckPromptBudget uses. It is built
// from a synthetic market snapshot with the configured shape (coins, timeframes
// and K-line count), never from network data, so a save or start request is
// deterministic and does not depend on exchange availability.
type StrategyPromptEstimate struct {
	InputTokens int
	Coins       int
	Timeframes  []string
	KlineCount  int
	// ConfigTotal is the legacy config-only estimate kept for display/diagnostics.
	ConfigTotal int
	// Rendered is true when the production prompt renderer produced the value.
	// False means the caller must fall back to ConfigTotal (for example an
	// unsupported config that cannot be rendered).
	Rendered bool
}

// IsAITradingStrategy reports whether the strategy renders an AI prompt and is
// therefore subject to the prompt budget gate. Grid strategies trade from
// their own engine and are not gated by prompt size.
func IsAITradingStrategy(cfg *store.StrategyConfig) bool {
	if cfg == nil {
		return false
	}
	strategyType := strings.TrimSpace(cfg.StrategyType)
	return strategyType == "" || strategyType == "ai_trading"
}

// EstimateStrategyPromptTokens renders the AI prompt for the configured shape
// and returns the conservative input-token estimate. The value is intended to
// be compared with a model context window after adding the effective output
// budget, exactly like CheckPromptBudget does at runtime.
func EstimateStrategyPromptTokens(cfg *store.StrategyConfig) StrategyPromptEstimate {
	if cfg == nil {
		return StrategyPromptEstimate{}
	}
	normalized := *cfg
	normalized.ClampLimits()
	configTotal := 0
	if IsAITradingStrategy(&normalized) {
		configTotal = normalized.EstimateTokens().Total
	}
	if !IsAITradingStrategy(&normalized) {
		return StrategyPromptEstimate{ConfigTotal: configTotal}
	}
	ctx, shapes := buildSyntheticStrategyContext(&normalized)
	if ctx == nil || len(shapes) == 0 {
		return StrategyPromptEstimate{ConfigTotal: configTotal}
	}
	engine := NewStrategyEngine(&normalized)
	systemPrompt := engine.BuildSystemPrompt(10000, "balanced")
	userPrompt := engine.BuildUserPrompt(ctx)
	inputTokens := store.EstimatePromptTokens(systemPrompt, userPrompt)
	return StrategyPromptEstimate{
		InputTokens: inputTokens,
		Coins:       len(ctx.CandidateCoins),
		Timeframes:  shapes,
		KlineCount:  normalized.Indicators.Klines.PrimaryCount,
		ConfigTotal: configTotal,
		Rendered:    inputTokens > 0,
	}
}

// StrategyPromptBudget is the shared start/save/model-shrink evaluation. It
// compares the production-rendered prompt estimate (or a larger observed
// runtime input) plus the effective output budget with the model window.
type StrategyPromptBudget struct {
	Applicable          bool
	PromptEstimate      int
	ConfigEstimate      int
	ObservedInputTokens int
	InputTokens         int
	DesiredOutputBudget int
	OutputBudget        int
	OutputCapped        bool
	ContextWindow       int
	MaxOutputTokens     int
	Required            int
	Blocked             bool
}

// EvaluateStrategyPromptBudget resolves the same input/output/window comparison
// the runtime CheckPromptBudget performs. observedInputTokens, when >0, is the
// input size of the trader's most recent real rendered prompt (including live
// positions/orders) and is used when it is larger than the synthetic estimate.
func EvaluateStrategyPromptBudget(cfg *store.StrategyConfig, model *store.AIModel, observedInputTokens int) StrategyPromptBudget {
	result := StrategyPromptBudget{}
	if cfg == nil || model == nil {
		return result
	}
	normalized := *cfg
	normalized.ClampLimits()
	if !IsAITradingStrategy(&normalized) {
		return result
	}
	estimate := EstimateStrategyPromptTokens(&normalized)
	promptEstimate := estimate.InputTokens
	if !estimate.Rendered || promptEstimate <= 0 {
		promptEstimate = estimate.ConfigTotal
	}
	if promptEstimate <= 0 {
		promptEstimate = normalized.EstimateTokens().Total
	}
	capability := model.Capability()
	desired := mcp.DesiredOutputTokenBudget(model.ReasoningEffort)
	effective := mcp.EffectiveOutputTokenBudget(model.ReasoningEffort, capability.MaxOutputTokens)
	input := promptEstimate
	if observedInputTokens > input {
		input = observedInputTokens
	}
	result.Applicable = true
	result.PromptEstimate = promptEstimate
	result.ConfigEstimate = estimate.ConfigTotal
	result.ObservedInputTokens = observedInputTokens
	result.InputTokens = input
	result.DesiredOutputBudget = desired
	result.OutputBudget = effective
	result.OutputCapped = desired > effective
	result.ContextWindow = capability.ContextWindow
	result.MaxOutputTokens = capability.MaxOutputTokens
	result.Required = input + effective
	result.Blocked = result.Required > capability.ContextWindow
	return result
}

// buildSyntheticStrategyContext builds the production prompt context for the
// strategy's configured market shape. The values are deterministic and sized
// like real perpetual candles; only token *counts* from this prompt are used.
func buildSyntheticStrategyContext(cfg *store.StrategyConfig) (*Context, []string) {
	coins := effectiveStrategyCoins(cfg)
	timeframes := effectiveStrategyTimeframes(cfg)
	if len(coins) == 0 || len(timeframes) == 0 {
		return nil, nil
	}
	count := cfg.Indicators.Klines.PrimaryCount
	if count <= 0 {
		count = store.MinKlineCount
	}
	const syntheticKlineCap = 2000
	if count > syntheticKlineCap {
		count = syntheticKlineCap
	}
	cfg.Indicators.Klines.PrimaryCount = count

	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	interval := int64(5 * time.Minute / time.Millisecond)
	dataMap := make(map[string]*market.Data, len(coins))
	candidates := make([]CandidateCoin, 0, len(coins))
	for ci, symbol := range coins {
		data := &market.Data{
			Symbol:        symbol,
			CurrentPrice:  65000 + float64(ci%10)*125.5,
			PriceChange1h: 0.42,
			PriceChange4h: -1.13,
			TimeframeData: make(map[string]*market.TimeframeSeriesData, len(timeframes)),
		}
		if cfg.Indicators.EnableOI {
			data.OpenInterest = &market.OIData{Latest: 123456789.12, Average: 120000000.5}
		}
		if cfg.Indicators.EnableFundingRate {
			rate := 0.0000123
			data.FundingRate = &rate
		}
		for ti, tf := range timeframes {
			series := &market.TimeframeSeriesData{
				Timeframe:         tf,
				LastBarStatus:     "closed",
				LastClosedBarTime: base + int64(count-1)*interval,
				Klines:            make([]market.KlineBar, count),
			}
			for i := 0; i < count; i++ {
				p := 65000 + float64(ci%10)*125.5 + float64(ti)*3.25 + float64(i)*0.75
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

	ctx := &Context{
		CurrentTime:    "2026-12-02 12:00:00 UTC",
		CallCount:      1,
		CandidateCoins: candidates,
		MarketDataMap:  dataMap,
		Account:        AccountInfo{Principal: 10000, TotalEquity: 10000, AvailableBalance: 10000, PositionCount: 0},
	}
	if cfg.MarketContext.MarketContextEnabled() {
		ctx.MarketEnv = syntheticMarketEnvSnapshot()
	}
	return ctx, timeframes
}

func syntheticMarketEnvSnapshot() *MarketEnvSnapshot {
	fearGreedChange := 3.0
	return &MarketEnvSnapshot{
		TotalMarketCap:     2_450_000_000_000,
		MarketCapChange24h: 1.2,
		TotalVolume24h:     85_000_000_000,
		BTCPrice:           65000,
		BTCDominance:       54.3,
		ETHDominance:       17.1,
		AltcoinSeasonIndex: 42,
		FearGreedValue:     61,
		FearGreedLabel:     "Greed",
		FearGreedChange24h: &fearGreedChange,
		NewsTitles: []string{
			"Bitcoin holds above the weekly support as ETF inflows continue",
			"Macro calendar points to a quiet session before the next inflation print",
			"Perpetual funding stays neutral across major venues",
		},
		OverallSentiment: 0.18,
		SentimentLabel:   "slightly bullish",
	}
}

// effectiveStrategyCoins mirrors the config-level estimator: static coins minus
// the excluded list; when no static selection exists the engine falls back to a
// dynamic candidate list, approximated with three synthetic symbols.
func effectiveStrategyCoins(cfg *store.StrategyConfig) []string {
	excluded := make(map[string]struct{}, len(cfg.CoinSource.ExcludedCoins))
	for _, symbol := range cfg.CoinSource.ExcludedCoins {
		if key := strings.ToUpper(strings.TrimSpace(symbol)); key != "" {
			excluded[key] = struct{}{}
		}
	}
	coins := make([]string, 0, len(cfg.CoinSource.StaticCoins))
	for _, symbol := range cfg.CoinSource.StaticCoins {
		trimmed := strings.ToUpper(strings.TrimSpace(symbol))
		if trimmed == "" {
			continue
		}
		if _, skip := excluded[trimmed]; skip {
			continue
		}
		coins = append(coins, trimmed)
	}
	if len(coins) == 0 {
		coins = []string{"DYNAMIC01USDT", "DYNAMIC02USDT", "DYNAMIC03USDT"}
	}
	return coins
}

// effectiveStrategyTimeframes mirrors fetchMarketDataWithStrategy: the selected
// list is used as-is; the primary timeframe is prepended when missing. When no
// selection exists, primary + longer (or 5m) are used.
func effectiveStrategyTimeframes(cfg *store.StrategyConfig) []string {
	selected := make([]string, 0, len(cfg.Indicators.Klines.SelectedTimeframes))
	seen := map[string]struct{}{}
	appendTF := func(tf string) {
		tf = strings.TrimSpace(tf)
		if tf == "" {
			return
		}
		if _, ok := seen[tf]; ok {
			return
		}
		seen[tf] = struct{}{}
		selected = append(selected, tf)
	}
	primary := strings.TrimSpace(cfg.Indicators.Klines.PrimaryTimeframe)
	if len(cfg.Indicators.Klines.SelectedTimeframes) == 0 {
		if primary != "" {
			appendTF(primary)
		} else {
			appendTF("5m")
		}
		appendTF(cfg.Indicators.Klines.LongerTimeframe)
		return selected
	}
	appendTF(primary)
	for _, tf := range cfg.Indicators.Klines.SelectedTimeframes {
		appendTF(tf)
	}
	return selected
}
