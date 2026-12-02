package kernel

import (
	"encoding/json"
	"fmt"
	"strings"

	"nofx/mcp"
	"nofx/store"
)

// StrategyTokenGateResult is the shared start-gate decision for one trader.
// REST and Agent both use this function so a model that cannot run the strategy
// is rejected before the trader is started.
type StrategyTokenGateResult struct {
	Blocked              bool     `json:"blocked"`
	Reason               string   `json:"reason"`
	Notices              []string `json:"notices,omitempty"`
	ModelID              string   `json:"model_id"`
	ModelName            string   `json:"model_name"`
	Provider             string   `json:"provider"`
	ContextWindow        int      `json:"context_window"`
	MaxOutputTokens      int      `json:"max_output_tokens"`
	DesiredOutputBudget  int      `json:"desired_output_budget"`
	OutputBudget         int      `json:"output_budget"`
	OutputCapped         bool     `json:"output_capped"`
	EstimateTotal        int      `json:"estimate_total"`
	ConservativeEstimate int      `json:"conservative_estimate"`
}

// CheckStrategyTokenGate resolves the strategy against the trader's bound model
// using the same effective output budget and context window as the runtime
// budget check. The output budget is clamped to the model's max output (and
// AI_MAX_TOKENS when set) instead of being an independent blocker: a small
// model runs at its cap rather than becoming permanently unstartable.
func CheckStrategyTokenGate(fullCfg *store.TraderFullConfig) StrategyTokenGateResult {
	result := StrategyTokenGateResult{}
	if fullCfg == nil || fullCfg.Strategy == nil || fullCfg.AIModel == nil {
		return result
	}
	var cfg store.StrategyConfig
	if err := json.Unmarshal([]byte(fullCfg.Strategy.Config), &cfg); err != nil {
		return result
	}
	cfg.ClampLimits()
	if strings.TrimSpace(cfg.StrategyType) != "" && cfg.StrategyType != "ai_trading" {
		// Grid strategies do not render the AI prompt and are not gated here.
		return result
	}

	model := fullCfg.AIModel
	name := strings.TrimSpace(model.Name)
	if name == "" {
		name = strings.TrimSpace(model.Provider)
	}
	if name == "" {
		name = model.ID
	}
	if !model.Enabled {
		// Keep the start path's explicit "model disabled" semantics; a disabled
		// model is not a token-budget blocker.
		result.ModelID = model.ID
		result.ModelName = name
		result.Provider = model.Provider
		result.Notices = append(result.Notices, "模型已禁用，无法启动；请先在模型配置中启用")
		return result
	}
	capability := model.Capability()
	desired := mcp.DesiredOutputTokenBudget(model.ReasoningEffort)
	effective := mcp.EffectiveOutputTokenBudget(model.ReasoningEffort, capability.MaxOutputTokens)
	estimate := cfg.EstimateTokens()
	conservative := estimate.ConservativeTotal
	if conservative <= 0 {
		conservative = store.ConservativeTokenEstimate(estimate.Total)
	}

	result.ModelID = model.ID
	result.ModelName = name
	result.Provider = model.Provider
	result.ContextWindow = capability.ContextWindow
	result.MaxOutputTokens = capability.MaxOutputTokens
	result.DesiredOutputBudget = desired
	result.OutputBudget = effective
	result.OutputCapped = desired > effective
	result.EstimateTotal = estimate.Total
	result.ConservativeEstimate = conservative

	if desired > effective {
		result.Notices = append(result.Notices, fmt.Sprintf(
			"模型「%s」的输出预算 %d tokens 已按有效输出上限 %d 截断（模型最大输出或 AI_MAX_TOKENS；思考与正文共享该预算）",
			name, desired, effective))
	}
	if capability.Source == store.CapabilitySourceClampedToWindow {
		result.Notices = append(result.Notices, fmt.Sprintf(
			"模型「%s」的最大输出配置无效（最大输出大于上下文窗口），运行时按窗口安全截断，请重新保存模型配置",
			name))
	}

	required := conservative + effective
	if required <= capability.ContextWindow {
		return result
	}

	result.Blocked = true
	if result.OutputCapped {
		result.Reason = fmt.Sprintf(
			"策略配置估算 %d tokens（启动门禁按 %d%% 渲染安全系数计为 %d tokens）+ 有效输出预算 %d（配置预算 %d 已按有效上限截断），超过模型「%s」的上下文窗口 %d",
			estimate.Total, store.ConfigEstimateSafetyPercent, conservative, effective, desired, name, capability.ContextWindow)
	} else {
		result.Reason = fmt.Sprintf(
			"策略配置估算 %d tokens（启动门禁按 %d%% 渲染安全系数计为 %d tokens）+ 输出预算 %d，超过模型「%s」的上下文窗口 %d",
			estimate.Total, store.ConfigEstimateSafetyPercent, conservative, effective, name, capability.ContextWindow)
	}
	return result
}
