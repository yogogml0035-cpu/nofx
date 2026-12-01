package provider

import (
	"testing"

	"nofx/mcp"
)

// Item #31 / A7：Claude 公共路径把输出抬到 thinking budget + 4096（effort=max → 36864），
// 预算必须覆盖实际 wire 值，而不是只读配置的 32000。
func TestClaudeWireOutputBudgetCoversThinking(t *testing.T) {
	client := NewClaudeClientWithOptions(
		mcp.WithMaxTokens(32000),
		mcp.WithReasoningEffort(mcp.ReasoningEffortMax),
	).(*ClaudeClient)
	if got := client.WireOutputBudget(); got != 36864 {
		t.Fatalf("WireOutputBudget = %d, want 36864", got)
	}
	if got := client.MaxTokens; got != 32000 {
		t.Fatalf("configured MaxTokens changed: %d", got)
	}

	plain := NewClaudeClientWithOptions(mcp.WithMaxTokens(32000)).(*ClaudeClient)
	if got := plain.WireOutputBudget(); got != 32000 {
		t.Fatalf("wire without thinking = %d, want 32000", got)
	}
}
