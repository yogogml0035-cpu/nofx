package provider

import (
	"testing"

	"nofx/mcp"
)

// Item 52：max_output_tokens 是实际请求上限，Claude thinking 不再把它抬到
// thinking + 4096；thinking 与正文共享同一 max_tokens。
func TestClaudeWireOutputBudgetStaysWithinConfiguredBudget(t *testing.T) {
	client := NewClaudeClientWithOptions(
		mcp.WithMaxTokens(32000),
		mcp.WithReasoningEffort(mcp.ReasoningEffortMax),
	).(*ClaudeClient)
	if got := client.WireOutputBudget(); got != 32000 {
		t.Fatalf("WireOutputBudget = %d, want 32000", got)
	}
	if got := client.MaxTokens; got != 32000 {
		t.Fatalf("configured MaxTokens changed: %d", got)
	}
	body := client.BuildMCPRequestBody("system", "user")
	thinking := body["thinking"].(map[string]any)
	if got := thinking["budget_tokens"]; got != 30976 {
		t.Fatalf("thinking budget = %v, want 30976 (32000-1024 answer reserve)", got)
	}

	plain := NewClaudeClientWithOptions(mcp.WithMaxTokens(32000)).(*ClaudeClient)
	if got := plain.WireOutputBudget(); got != 32000 {
		t.Fatalf("wire without thinking = %d, want 32000", got)
	}
}

func TestClaudeSmallBudgetDisablesThinkingInsteadOfRaising(t *testing.T) {
	client := NewClaudeClientWithOptions(
		mcp.WithMaxTokens(1000),
		mcp.WithReasoningEffort(mcp.ReasoningEffortHigh),
	).(*ClaudeClient)
	body := client.BuildMCPRequestBody("system", "user")
	if _, ok := body["thinking"]; ok {
		t.Fatalf("thinking must be disabled when max_tokens cannot hold it: %#v", body["thinking"])
	}
	if got := body["max_tokens"]; got != 1000 {
		t.Fatalf("max_tokens = %v, want the configured 1000", got)
	}
}
