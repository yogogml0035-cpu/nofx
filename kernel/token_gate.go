package kernel

import (
	"encoding/json"
	"fmt"
	"strings"

	"nofx/store"
)

// StrategyTokenGateResult is the shared start-gate decision for one trader.
// REST and Agent both use this function so a model that cannot run the strategy
// is rejected before the trader is started.
type StrategyTokenGateResult struct {
	Blocked             bool     `json:"blocked"`
	Reason              string   `json:"reason"`
	Notices             []string `json:"notices,omitempty"`
	ModelID             string   `json:"model_id"`
	ModelName           string   `json:"model_name"`
	Provider            string   `json:"provider"`
	ContextWindow       int      `json:"context_window"`
	MaxOutputTokens     int      `json:"max_output_tokens"`
	DesiredOutputBudget int      `json:"desired_output_budget"`
	OutputBudget        int      `json:"output_budget"`
	OutputCapped        bool     `json:"output_capped"`
	EstimateTotal       int      `json:"estimate_total"`
	// PromptEstimate is the production-rendered prompt input estimate used as
	// the gate basis. EstimateTotal remains the legacy config-only estimate for
	// diagnostics; the two are intentionally different.
	PromptEstimate int `json:"prompt_estimate"`
	// PositionCount / RecentOrderCount record the live context included in the
	// estimate (A4-03). Each position also renders its own market block.
	PositionCount    int `json:"position_count,omitempty"`
	RecentOrderCount int `json:"recent_order_count,omitempty"`
	// ObservedInputTokens is the last real runtime prompt input actually used as
	// the gate basis (0 when the observation was absent or belonged to a
	// different configuration). It is kept separate from PromptEstimate so the
	// reason and the API payload never label an observed runtime value as a
	// configuration-rendered estimate (A5-15).
	ObservedInputTokens int `json:"observed_input_tokens,omitempty"`
}

// CheckStrategyTokenGate resolves the strategy against the trader's bound model
// using the same effective output budget and context window as the runtime
// budget check. The output budget is clamped to the model's max output (and
// AI_MAX_TOKENS when set) instead of being an independent blocker: a small
// model runs at its cap rather than becoming permanently unstartable.
func CheckStrategyTokenGate(fullCfg *store.TraderFullConfig) StrategyTokenGateResult {
	return CheckStrategyTokenGateWithContext(fullCfg, nil, 0, "")
}

// CheckStrategyTokenGateWithContext includes the trader's live positions/orders
// (and, when available, the last real runtime prompt input) in the gate basis.
// observedConfigHash binds observedInputTokens to the configuration that
// produced it: a stale observation from a different strategy/model/template
// configuration is ignored (A5-02).
func CheckStrategyTokenGateWithContext(fullCfg *store.TraderFullConfig, live *PromptLiveContext, observedInputTokens int, observedConfigHash string) StrategyTokenGateResult {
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
	observed := ObservedPromptInputForConfig(&cfg, model, observedInputTokens, observedConfigHash)
	budget := EvaluateStrategyPromptBudgetWithContext(&cfg, model, observed, live)

	result.ModelID = model.ID
	result.ModelName = name
	result.Provider = model.Provider
	result.ContextWindow = budget.ContextWindow
	result.MaxOutputTokens = budget.MaxOutputTokens
	result.DesiredOutputBudget = budget.DesiredOutputBudget
	result.OutputBudget = budget.OutputBudget
	result.OutputCapped = budget.OutputCapped
	result.EstimateTotal = budget.ConfigEstimate
	result.PromptEstimate = budget.PromptEstimate
	result.PositionCount = budget.PositionCount
	result.RecentOrderCount = budget.RecentOrderCount
	result.ObservedInputTokens = budget.ObservedInputTokens

	if budget.OutputCapped {
		result.Notices = append(result.Notices, fmt.Sprintf(
			"模型「%s」的输出预算 %d tokens 已按有效输出上限 %d 截断（模型最大输出或 AI_MAX_TOKENS；思考与正文共享该预算）",
			name, budget.DesiredOutputBudget, budget.OutputBudget))
	}
	if budget.MaxOutputTokens > 0 && budget.ContextWindow > 0 && budget.MaxOutputTokens > budget.ContextWindow {
		result.Notices = append(result.Notices, fmt.Sprintf(
			"模型「%s」的最大输出配置无效（最大输出大于上下文窗口），运行时按窗口安全截断，请重新保存模型配置",
			name))
	}

	if !budget.Blocked {
		return result
	}

	result.Blocked = true
	positionNote := ""
	if budget.PositionCount > 0 {
		positionNote = fmt.Sprintf("（含 %d 个持仓的行情块）", budget.PositionCount)
	}
	// A5-15: when the last real runtime input is the larger (used) basis, say so
	// explicitly instead of calling it a "rendered from config" estimate.
	if budget.ObservedInputTokens > budget.PromptEstimate {
		if result.OutputCapped {
			result.Reason = fmt.Sprintf(
				"最近真实运行时 prompt 输入 %d tokens（配置渲染估算 %d tokens%s）+ 有效输出预算 %d（期望 %d 已按有效上限截断），超过模型「%s」的上下文窗口 %d",
				budget.ObservedInputTokens, budget.PromptEstimate, positionNote, budget.OutputBudget, budget.DesiredOutputBudget, name, budget.ContextWindow)
		} else {
			result.Reason = fmt.Sprintf(
				"最近真实运行时 prompt 输入 %d tokens（配置渲染估算 %d tokens%s）+ 输出预算 %d，超过模型「%s」的上下文窗口 %d",
				budget.ObservedInputTokens, budget.PromptEstimate, positionNote, budget.OutputBudget, name, budget.ContextWindow)
		}
		return result
	}
	if result.OutputCapped {
		result.Reason = fmt.Sprintf(
			"策略渲染 prompt 估算 %d tokens%s + 有效输出预算 %d（期望 %d 已按有效上限截断），超过模型「%s」的上下文窗口 %d",
			budget.InputTokens, positionNote, budget.OutputBudget, budget.DesiredOutputBudget, name, budget.ContextWindow)
	} else {
		result.Reason = fmt.Sprintf(
			"策略渲染 prompt 估算 %d tokens%s + 输出预算 %d，超过模型「%s」的上下文窗口 %d",
			budget.InputTokens, positionNote, budget.OutputBudget, name, budget.ContextWindow)
	}
	return result
}
