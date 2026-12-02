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
	Provider         string
	Model            string
	InputTokens      int
	OutputBudget     int // 实际 wire max_tokens（含 provider 抬升，如 Claude thinking）
	ConfiguredOutput int // 配置输出预算（DeepSeek 目标路径保持 32000）
	ContextWindow    int
	MaxOutputTokens  int
	CapabilitySource string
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
	check := PromptBudgetCheck{
		InputTokens:      store.EstimatePromptTokens(systemPrompt, userPrompt),
		ContextWindow:    capability.ContextWindow,
		ConfiguredOutput: 0,
		OutputBudget:     0,
		MaxOutputTokens:  capability.MaxOutputTokens,
		CapabilitySource: capability.Source,
	}
	if embedder, ok := client.(mcp.ClientEmbedder); ok {
		base := embedder.BaseClient()
		check.Provider = base.Provider
		check.Model = base.Model
		check.ConfiguredOutput = base.MaxTokens
		check.OutputBudget = base.MaxTokens
		capability = store.ResolveModelCapability(base.ContextWindow, base.MaxOutputTokens)
		check.ContextWindow = capability.ContextWindow
		check.MaxOutputTokens = capability.MaxOutputTokens
		check.CapabilitySource = capability.Source
	}
	// 实际 wire 上限可能高于配置值（Claude extended thinking 抬到 thinking budget + 4096）；
	// 预算检查必须覆盖真正发送的 max_tokens（Item #31 / A7）。
	if reporter, ok := client.(mcp.OutputBudgetReporter); ok {
		if wire := reporter.WireOutputBudget(); wire > 0 {
			check.OutputBudget = wire
		}
	}

	if check.MaxOutputTokens > 0 && check.OutputBudget > check.MaxOutputTokens {
		return check, fmt.Errorf(
			"output budget %d exceeds model %s max output %d; lower AI_MAX_TOKENS or the reasoning effort",
			check.OutputBudget, check.modelLabel(), check.MaxOutputTokens)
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
