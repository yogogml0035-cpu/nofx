package store

import (
	"strings"
	"testing"
)

func TestEstimateTokens_DefaultConfig(t *testing.T) {
	config := GetDefaultStrategyConfig("en")
	est := config.EstimateTokens()

	if est.Total <= 0 {
		t.Errorf("expected positive token estimate, got %d", est.Total)
	}
	if est.Total > 200000 {
		t.Errorf("token estimate %d seems unreasonably high for default config", est.Total)
	}

	// Breakdown should sum approximately to total (before 15% margin)
	subtotal := est.Breakdown.SystemPrompt + est.Breakdown.MarketData + est.Breakdown.FixedOverhead
	expectedTotal := subtotal * 115 / 100
	if est.Total != expectedTotal {
		t.Errorf("total %d != breakdown subtotal %d * 1.15 = %d", est.Total, subtotal, expectedTotal)
	}

	// A bare config estimate carries no model set; it reports the global
	// default the UI and gates use instead of inventing provider families.
	if len(est.ModelLimits) != 0 {
		t.Errorf("config estimate without models must not populate model limits, got %d", len(est.ModelLimits))
	}
	if est.DefaultContextLimit != DefaultContextWindow {
		t.Errorf("default context limit = %d, want %d", est.DefaultContextLimit, DefaultContextWindow)
	}
	if est.DefaultOutputBudget <= 0 {
		t.Errorf("default output budget = %d, want positive", est.DefaultOutputBudget)
	}
	if est.Total+est.DefaultOutputBudget > est.DefaultContextLimit {
		t.Errorf("default config %d must fit the default 1M window", est.Total)
	}
}

func TestEstimateTokens_ZhVsEn(t *testing.T) {
	enConfig := GetDefaultStrategyConfig("en")
	zhConfig := GetDefaultStrategyConfig("zh")

	enEst := enConfig.EstimateTokens()
	zhEst := zhConfig.EstimateTokens()

	// Chinese config should have more tokens for system prompt due to CJK encoding
	// but total can vary — just ensure both are reasonable
	if enEst.Total <= 0 || zhEst.Total <= 0 {
		t.Errorf("both estimates should be positive: en=%d, zh=%d", enEst.Total, zhEst.Total)
	}
}

func TestEstimateTokens_HighConfig(t *testing.T) {
	config := GetDefaultStrategyConfig("en")
	// Push config to extremes (beyond clamped limits)
	config.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT", "SOLUSDT", "DOGEUSDT", "XRPUSDT"}
	config.Indicators.Klines.SelectedTimeframes = []string{"1m", "30m", "5m", "15m", "1h", "4h"}
	config.Indicators.Klines.PrimaryCount = 100
	config.Indicators.EnableEMA = true
	config.Indicators.EnableMACD = true
	config.Indicators.EnableRSI = true
	config.Indicators.EnableATR = true
	config.Indicators.EnableBOLL = true

	est := config.EstimateTokens()

	// Should produce a higher estimate than default
	defaultCfg := GetDefaultStrategyConfig("en")
	defaultEst := defaultCfg.EstimateTokens()
	if est.Total <= defaultEst.Total {
		t.Errorf("high config estimate %d should be greater than default %d", est.Total, defaultEst.Total)
	}

	// A per-model warning only exists when a model set is supplied.
	model := &AIModel{ID: "m", Name: "128K model", Provider: "custom", ContextWindow: 128_000, MaxOutputTokens: 65_536}
	withModel := est.WithModelLimits([]*AIModel{model})
	if len(withModel.ModelLimits) != 1 {
		t.Fatalf("model limits = %d, want 1", len(withModel.ModelLimits))
	}
	if withModel.ModelLimits[0].Level != "danger" {
		t.Fatalf("high config must exceed the 128K model, got %+v", withModel.ModelLimits[0])
	}
}

func TestResolveModelCapabilityUsesConfiguredValuesOrDefaults(t *testing.T) {
	cases := []struct {
		name        string
		context     int
		maxOut      int
		wantContext int
		wantMaxOut  int
		wantSource  string
	}{
		{"both unset", 0, 0, DefaultContextWindow, DefaultMaxOutputTokens, CapabilitySourceDefault},
		{"configured pair", 128_000, 32_000, 128_000, 32_000, CapabilitySourceConfigured},
		{"only context", 1_000_000, 0, 1_000_000, DefaultMaxOutputTokens, CapabilitySourceMixed},
		{"only max output", 0, 16_000, DefaultContextWindow, 16_000, CapabilitySourceMixed},
		{"max output clamped to window", 32_000, 65_536, 32_000, 32_000, CapabilitySourceClampedToWindow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveModelCapability(tc.context, tc.maxOut)
			if got.ContextWindow != tc.wantContext || got.MaxOutputTokens != tc.wantMaxOut || got.Source != tc.wantSource {
				t.Fatalf("ResolveModelCapability(%d, %d) = %+v, want %d/%d/%s",
					tc.context, tc.maxOut, got, tc.wantContext, tc.wantMaxOut, tc.wantSource)
			}
		})
	}
}

func TestValidateModelCapabilityBoundaries(t *testing.T) {
	cases := []struct {
		name    string
		context int
		maxOut  int
		wantErr bool
	}{
		{"valid default pair", 1_000_000, 65_536, false},
		{"exact equal", 128_000, 128_000, false},
		{"one token over", 128_000, 128_001, true},
		{"zero context", 0, 1_000, true},
		{"zero max output", 1_000_000, 0, true},
		{"negative max output", 1_000_000, -1, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateModelCapability(tc.context, tc.maxOut)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateModelCapability(%d, %d) err = %v, wantErr %v", tc.context, tc.maxOut, err, tc.wantErr)
			}
		})
	}
}

func TestModelCapabilityDefaultsForLegacyRows(t *testing.T) {
	var legacy AIModel
	got := legacy.Capability()
	if got.ContextWindow != DefaultContextWindow || got.MaxOutputTokens != DefaultMaxOutputTokens {
		t.Fatalf("legacy row capability = %+v, want the global defaults", got)
	}
}

func TestBuildModelLimitsUsesConfiguredWindows(t *testing.T) {
	models := []*AIModel{
		{ID: "a", Name: "DeepSeek", Provider: "deepseek", ContextWindow: 1_000_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"},
		{ID: "b", Name: "OpenAI 128K", Provider: "openai", ContextWindow: 128_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"},
	}
	limits := BuildModelLimits(352_469, models)
	if len(limits) != 2 {
		t.Fatalf("limits = %d, want 2", len(limits))
	}
	// Worst overflow first: the 128K model.
	if limits[0].Name != "OpenAI 128K" || limits[0].ContextLimit != 128_000 || limits[0].Level != "danger" {
		t.Fatalf("first limit = %+v", limits[0])
	}
	if limits[1].Name != "DeepSeek" || limits[1].Level == "danger" {
		t.Fatalf("second limit = %+v", limits[1])
	}
	estimate := TokenEstimate{Total: 352_469}.WithModelLimits(models)
	if got := estimate.ExceededModelLimits(); len(got) != 1 || got[0].Name != "OpenAI 128K" {
		t.Fatalf("exceeded = %+v, want only OpenAI 128K", got)
	}
	if estimate.ExceedsAllModelLimits() {
		t.Fatal("352K config must fit the 1M model")
	}
}

// 真实失败配置的形状：2 币 × 4 周期 × 300 根，EMA/MACD/ATR/成交量开启。
// 线上同一形状的渲染提示词被 provider 计为 139,981 input tokens；配置级估算
// 应落在这个量级附近，而不是旧公式的 114,333。
func TestEstimateTokensMatchesMeasuredRealConfigShape(t *testing.T) {
	cfg := GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "4h", "15m", "1h"}
	cfg.Indicators.Klines.PrimaryCount = 300
	cfg.Indicators.EnableEMA = true
	cfg.Indicators.EnableMACD = true
	cfg.Indicators.EnableRSI = false
	cfg.Indicators.EnableATR = true
	cfg.Indicators.EnableBOLL = false
	cfg.Indicators.EnableVolume = true
	cfg.Indicators.EnableOI = true
	cfg.Indicators.EnableFundingRate = true
	cfg.ClampLimits()

	est := cfg.EstimateTokens()
	wantMarket := 2*4*300*(35+10+5) + 2*25
	if est.Breakdown.MarketData != wantMarket {
		t.Fatalf("market estimate = %d, want %d", est.Breakdown.MarketData, wantMarket)
	}
	if est.Total < 135_000 || est.Total > 155_000 {
		t.Fatalf("real-shape estimate = %d, want within 135000..155000 around the measured 139981 provider tokens", est.Total)
	}
}

func TestEstimatePromptTokensNumericTablesAreDense(t *testing.T) {
	var b strings.Builder
	line := "11-26 07:15    60447.3000 60523.2000 60441.0000 60510.1000 7617070.04  \n"
	for i := 0; i < 2400; i++ {
		b.WriteString(line)
	}
	value := "60634.5750, "
	for i := 0; i < 7200; i++ {
		b.WriteString(value)
	}

	got := EstimatePromptTokens("", b.String())
	if got < 135_000 || got > 165_000 {
		t.Fatalf("numeric prompt estimate = %d, want a conservative bound around the measured 139981 tokens", got)
	}
}

func TestGetEffectiveCoinCount(t *testing.T) {
	config := StrategyConfig{
		CoinSource: CoinSourceConfig{
			StaticCoins: []string{"BTCUSDT", "ETHUSDT"},
		},
	}
	if got := config.getEffectiveCoinCount(); got != 2 {
		t.Errorf("static coin count = %d, want 2", got)
	}
}
