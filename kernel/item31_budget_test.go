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
			DecisionID              int64 `json:"decision_id"`
			SystemContentTokens     int   `json:"system_content_tokens"`
			UserContentTokens       int   `json:"user_content_tokens"`
			TotalContentTokens      int   `json:"total_content_tokens"`
			RuntimeFormulaEstimate  int   `json:"runtime_formula_estimate"`
			ConfiguredOutputBudget  int   `json:"configured_output_budget"`
			KlineRows               int   `json:"kline_rows"`
			IndicatorValues         int   `json:"indicator_values"`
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

// 预算数值与官方能力一致；未知网关模型不得默认 1M；配置输出预算保持 32000。
func TestModelCapacityAndConfiguredBudget(t *testing.T) {
	capability := store.GetModelCapabilities("deepseek", "DeepSeek-V4.1-Flash-1017")
	if capability.ContextWindow != 1_048_576 || capability.MaxOutputTokens != 393_216 {
		t.Fatalf("official V4.1-Flash capability = %+v", capability)
	}
	if capability.Source != "official_deepseek_models_api" {
		t.Fatalf("capability source = %q", capability.Source)
	}
	unknown := store.GetModelCapabilities("deepseek", "DeepSeek-R3-Gateway")
	if unknown.ContextWindow == 1_048_576 || unknown.ContextWindow >= 1_000_000 {
		t.Fatalf("unknown DeepSeek gateway model must not default to 1M: %+v", unknown)
	}
	if unknown.Source != "conservative_unknown" {
		t.Fatalf("unknown capability source = %q", unknown.Source)
	}
	// 配置输出预算不随能力信息改变：默认策略仍可解析（运行时 max_tokens 由 AI_MAX_TOKENS 提供，
	// 目标链路保持 32000；能力值只用于预算校验）。
	cfg := store.GetDefaultStrategyConfig("en")
	if cfg.RiskControl.MaxPositions == 0 {
		t.Fatal("default strategy config not populated")
	}
}
