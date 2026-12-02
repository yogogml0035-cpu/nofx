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
	Blocked             bool
	Reason              string
	Notices             []string
	ModelID             string
	ModelName           string
	Provider            string
	ContextWindow       int
	MaxOutputTokens     int
	DesiredOutputBudget int
	OutputBudget        int
	OutputCapped        bool
	EstimateTotal       int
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
	capability := model.Capability()
	desired := mcp.DesiredOutputTokenBudget(model.ReasoningEffort)
	effective := mcp.EffectiveOutputTokenBudget(model.ReasoningEffort, capability.MaxOutputTokens)
	estimate := cfg.EstimateTokens()

	name := strings.TrimSpace(model.Name)
	if name == "" {
		name = strings.TrimSpace(model.Provider)
	}
	if name == "" {
		name = model.ID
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

	required := estimate.Total + effective
	if required <= capability.ContextWindow {
		return result
	}

	result.Blocked = true
	if result.OutputCapped {
		result.Reason = fmt.Sprintf(
			"策略配置估算 %d tokens + 有效输出预算 %d（配置预算 %d 已按模型最大输出截断），超过模型「%s」的上下文窗口 %d",
			estimate.Total, effective, desired, name, capability.ContextWindow)
	} else {
		result.Reason = fmt.Sprintf(
			"策略配置估算 %d tokens + 输出预算 %d，超过模型「%s」的上下文窗口 %d",
			estimate.Total, effective, name, capability.ContextWindow)
	}
	return result
}
