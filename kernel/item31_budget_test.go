package kernel

import (
	"encoding/json"
	"os"
	"testing"

	"nofx/store"
)

// Item #31 / A7：正式 tokenizer 离线计数 fixture（来源调查 derived/tokenizer-measurements.json）
// 与当前预算数值、行情行数/指标值数量绑定，复现真实样本的计数关系。
func TestTokenizerMeasurementFixtureMatchesExpectedShape(t *testing.T) {
	raw, err := os.ReadFile("testdata/tokenizer-measurements.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture struct {
		Samples []struct {
			DecisionID             int64 `json:"decision_id"`
			SystemContentTokens    int   `json:"system_content_tokens"`
			UserContentTokens      int   `json:"user_content_tokens"`
			TotalContentTokens     int   `json:"total_content_tokens"`
			RuntimeFormulaEstimate int   `json:"runtime_formula_estimate"`
			ConfiguredOutputBudget int   `json:"configured_output_budget"`
			KlineRows              int   `json:"kline_rows"`
			IndicatorValues        int   `json:"indicator_values"`
		} `json:"samples"`
		ValidInputCount     int `json:"valid_input_count"`
		OversizedInputCount int `json:"oversized_input_count"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	if fixture.ValidInputCount != 36 || fixture.OversizedInputCount != 1 {
		t.Fatalf("valid/oversized inputs = %d/%d, want 36/1", fixture.ValidInputCount, fixture.OversizedInputCount)
	}
	if len(fixture.Samples) != 3 {
		t.Fatalf("samples = %d", len(fixture.Samples))
	}
	for _, s := range fixture.Samples {
		if s.TotalContentTokens != s.SystemContentTokens+s.UserContentTokens {
			t.Errorf("sample %d total %d != system+user %d", s.DecisionID, s.TotalContentTokens, s.SystemContentTokens+s.UserContentTokens)
		}
		if s.RuntimeFormulaEstimate <= s.TotalContentTokens {
			t.Errorf("sample %d runtime estimate %d must be a conservative bound above content count %d",
				s.DecisionID, s.RuntimeFormulaEstimate, s.TotalContentTokens)
		}
		if s.ConfiguredOutputBudget != 32000 {
			t.Errorf("sample %d configured output budget = %d, must stay 32000", s.DecisionID, s.ConfiguredOutputBudget)
		}
		if s.KlineRows != 2400 || s.IndicatorValues != 6456 {
			t.Errorf("sample %d kline/indicator = %d/%d, want 2400/6456", s.DecisionID, s.KlineRows, s.IndicatorValues)
		}
	}
}

// Item 52：上下文能力来自模型配置；未配置时统一使用全局默认 1M / 65,536。
// 官方 DeepSeek 数值可以通过模型配置显式表达，但不再是代码里的隐式来源。
func TestModelCapacityComesFromConfigurationOrDefaults(t *testing.T) {
	defaults := store.ResolveModelCapability(0, 0)
	if defaults.ContextWindow != store.DefaultContextWindow || defaults.MaxOutputTokens != store.DefaultMaxOutputTokens {
		t.Fatalf("unconfigured capability = %+v, want 1M/65536", defaults)
	}
	if defaults.Source != store.CapabilitySourceDefault {
		t.Fatalf("default capability source = %q", defaults.Source)
	}

	official := store.ResolveModelCapability(1_048_576, 393_216)
	if official.ContextWindow != 1_048_576 || official.MaxOutputTokens != 393_216 {
		t.Fatalf("configured official capability = %+v", official)
	}
	if official.Source != store.CapabilitySourceConfigured {
		t.Fatalf("configured capability source = %q", official.Source)
	}

	// A relay served under a DeepSeek provider id keeps its configured window;
	// the old conservative 128K fallback is gone by product decision (Item 52).
	configuredSmall := &store.AIModel{Provider: "deepseek", CustomModelName: "DeepSeek-R3-Gateway", ContextWindow: 128_000, MaxOutputTokens: 65_536}
	if got := configuredSmall.Capability(); got.ContextWindow != 128_000 {
		t.Fatalf("configured relay window = %d, want 128000", got.ContextWindow)
	}

	// 配置输出预算不随能力信息改变：运行时 max_tokens 仍由 AI_MAX_TOKENS/effort 提供。
	cfg := store.GetDefaultStrategyConfig("en")
	if cfg.RiskControl.MaxPositions == 0 {
		t.Fatal("default strategy config not populated")
	}
}
