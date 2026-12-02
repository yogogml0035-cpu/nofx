package mcp

import "testing"

func TestWireOutputTokenBudgetAccountsForClaudeThinking(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "8000")
	if got := WireOutputTokenBudget(ProviderClaude, ReasoningEffortMax); got != 36_864 {
		t.Fatalf("claude max wire budget = %d, want 36864", got)
	}
	if got := WireOutputTokenBudget(ProviderClaude, ReasoningEffortLow); got != 10_000 {
		t.Fatalf("claude low wire budget = %d, want 10000", got)
	}
	if got := WireOutputTokenBudget(ProviderOpenAI, ReasoningEffortMax); got != 32_000 {
		t.Fatalf("openai max wire budget = %d, want 32000", got)
	}
	// An explicit larger budget wins; the uplift never lowers it.
	t.Setenv("AI_MAX_TOKENS", "40000")
	if got := WireOutputTokenBudget(ProviderClaude, ReasoningEffortMax); got != 40_000 {
		t.Fatalf("claude explicit budget = %d, want 40000", got)
	}
}
