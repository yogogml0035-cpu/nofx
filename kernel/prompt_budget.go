package kernel

import (
	"fmt"

	"nofx/mcp"
	"nofx/store"
)

// PromptBudgetCheck is the resolved token budget for one real model request.
// InputTokens is a conservative bound for the rendered prompt, OutputBudget is
// the max_tokens the client will send, and ContextWindow is shared by both.
type PromptBudgetCheck struct {
	Provider            string
	Model               string
	InputTokens         int
	DesiredOutputBudget int // effort/env 期望的预算（未受模型/显式 cap 约束）
	OutputBudget        int // 实际 wire max_tokens（已按模型/环境/显式 cap 截断）
	OutputCapped        bool
	ContextWindow       int
	MaxOutputTokens     int
	CapabilitySource    string
}

// UsagePercent is the share of the model context this request can occupy.
func (c PromptBudgetCheck) UsagePercent() int {
	if c.ContextWindow <= 0 {
		return 0
	}
	return (c.InputTokens + c.OutputBudget) * 100 / c.ContextWindow
}

// CheckPromptBudget compares the prompt that will actually be sent plus the
// configured maximum completion against the selected model's real capabilities.
// It fails at the error point instead of truncating content, dropping the
// output budget, or letting an impossible request reach the provider.
func CheckPromptBudget(client mcp.AIClient, systemPrompt, userPrompt string) (PromptBudgetCheck, error) {
	// Clients built for a stored model carry its resolved capability. The
	// fallback covers clients created without a model row (environment keys,
	// previews, tests) and uses the same global defaults as every other path.
	capability := store.ResolveModelCapability(0, 0)
	desired := mcp.DesiredOutputTokenBudget(store.DefaultReasoningEffort)
	effective := mcp.EffectiveOutputTokenBudget(store.DefaultReasoningEffort, capability.MaxOutputTokens)
	check := PromptBudgetCheck{
		InputTokens:         store.EstimatePromptTokens(systemPrompt, userPrompt),
		DesiredOutputBudget: desired,
		OutputBudget:        effective,
		OutputCapped:        desired > effective,
		ContextWindow:       capability.ContextWindow,
		MaxOutputTokens:     capability.MaxOutputTokens,
		CapabilitySource:    capability.Source,
	}
	if embedder, ok := client.(mcp.ClientEmbedder); ok {
		base := embedder.BaseClient()
		check.Provider = base.Provider
		check.Model = base.Model
		requested := base.Cfg.MaxTokensRequested
		if requested <= 0 {
			requested = base.Cfg.MaxTokens
		}
		check.DesiredOutputBudget = mcp.RaiseToEffortFloor(requested, base.Cfg.ReasoningEffort)
		check.OutputBudget = base.MaxTokens
		capability = store.ResolveModelCapability(base.ContextWindow, base.MaxOutputTokens)
		check.ContextWindow = capability.ContextWindow
		check.MaxOutputTokens = capability.MaxOutputTokens
		check.CapabilitySource = capability.Source
	}
	// The provider client clamps thinking/answer to the same effective budget,
	// so WireOutputBudget is normally equal to MaxTokens. Keep a defensive clamp
	// for any legacy client that still reports a larger wire value.
	if reporter, ok := client.(mcp.OutputBudgetReporter); ok {
		if wire := reporter.WireOutputBudget(); wire > 0 {
			if check.MaxOutputTokens > 0 && wire > check.MaxOutputTokens {
				wire = check.MaxOutputTokens
				check.OutputCapped = true
			}
			check.OutputBudget = wire
		}
	}
	if check.DesiredOutputBudget > check.OutputBudget {
		check.OutputCapped = true
	}

	if required := check.InputTokens + check.OutputBudget; required > check.ContextWindow {
		return check, fmt.Errorf(
			"rendered prompt estimate %d input tokens + %d output budget exceeds model %s context window %d; reduce coins, timeframes, K-line count, or output budget",
			check.InputTokens, check.OutputBudget, check.modelLabel(), check.ContextWindow)
	}
	return check, nil
}

func (c PromptBudgetCheck) modelLabel() string {
	switch {
	case c.Provider == "" && c.Model == "":
		return "unknown"
	case c.Provider == "":
		return c.Model
	case c.Model == "":
		return c.Provider
	default:
		return c.Provider + "/" + c.Model
	}
}
