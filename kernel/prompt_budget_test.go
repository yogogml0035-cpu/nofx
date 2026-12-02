package kernel

import (
	"strings"
	"testing"

	"nofx/mcp"
	"nofx/store"
)

// realSizePrompt reproduces the shape of the failing cycle: 2 coins × 4
// timeframes × 300 K-lines plus three 300-value indicator arrays. The provider
// counted the real rendering at 139,981 input tokens.
func realSizePrompt() string {
	line := "11-26 07:15    60447.3000 60523.2000 60441.0000 60510.1000 7617070.04  \n"
	return strings.Repeat(line, 2400) + strings.Repeat("60634.5750, ", 7200)
}

func TestCheckPromptBudgetAcceptsDeepSeekV41Flash(t *testing.T) {
	client := mcp.NewClient(
		mcp.WithProvider(mcp.ProviderDeepSeek),
		mcp.WithModel("DeepSeek-V4.1-Flash-1017"),
		mcp.WithMaxTokens(32000),
	)
	prompt := realSizePrompt()

	got, err := CheckPromptBudget(client, "", prompt)
	if err != nil {
		t.Fatalf("real-size prompt must fit DeepSeek V4.1-Flash: %v", err)
	}
	if want := store.EstimatePromptTokens("", prompt); got.InputTokens != want {
		t.Fatalf("InputTokens = %d, want %d", got.InputTokens, want)
	}
	if got.ContextWindow != store.DefaultContextWindow {
		t.Fatalf("ContextWindow = %d, want the global default %d", got.ContextWindow, store.DefaultContextWindow)
	}
	if got.MaxOutputTokens != store.DefaultMaxOutputTokens {
		t.Fatalf("MaxOutputTokens = %d, want the global default %d", got.MaxOutputTokens, store.DefaultMaxOutputTokens)
	}
	if got.OutputBudget != 32000 {
		t.Fatalf("OutputBudget = %d, want 32000", got.OutputBudget)
	}
	if pct := got.UsagePercent(); pct < 15 || pct > 20 {
		t.Fatalf("usage = %d%%, want 15..20%% for the measured 140K prompt + 32K output", pct)
	}
}

func TestCheckPromptBudgetRejectsRealOverflowOnSmallerModel(t *testing.T) {
	client := mcp.NewClient(
		mcp.WithProvider(mcp.ProviderQwen),
		mcp.WithModel("qwen-max"),
		mcp.WithMaxTokens(32000),
		mcp.WithContextWindow(128_000),
		mcp.WithMaxOutputTokens(65_536),
	)
	_, err := CheckPromptBudget(client, "", realSizePrompt())
	if err == nil {
		t.Fatal("expected the 140K prompt to be rejected on a configured 128K model")
	}
	if !strings.Contains(err.Error(), "context window 128000") {
		t.Fatalf("error must name the configured context window, got: %v", err)
	}
}

func TestCheckPromptBudgetConfiguredWindowBeatsGenericDeepSeekId(t *testing.T) {
	// A relay can serve a smaller model under a DeepSeek-looking id; the model
	// configuration must win over any id-based assumption.
	client := mcp.NewClient(
		mcp.WithProvider(mcp.ProviderDeepSeek),
		mcp.WithModel("DeepSeek-V4.1-Flash-1017"),
		mcp.WithMaxTokens(32000),
		mcp.WithContextWindow(64_000),
	)
	_, err := CheckPromptBudget(client, "", realSizePrompt())
	if err == nil {
		t.Fatal("expected the configured 64K window to reject the 140K prompt")
	}
	if !strings.Contains(err.Error(), "context window 64000") {
		t.Fatalf("error must name the configured window, got: %v", err)
	}
}

func TestCheckPromptBudgetClampsToDefault65KOutputCeiling(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	client := mcp.NewClient(
		mcp.WithProvider(mcp.ProviderOpenAI),
		mcp.WithMaxTokens(70_000),
	)
	got, err := CheckPromptBudget(client, "short", "prompt")
	if err != nil {
		t.Fatalf("a large explicit budget should be clamped, not rejected: %v", err)
	}
	if got.OutputBudget != 65_536 {
		t.Fatalf("OutputBudget = %d, want the model cap 65536", got.OutputBudget)
	}
	if !got.OutputCapped {
		t.Fatal("clamped output must be marked capped")
	}
}

func TestCheckPromptBudgetClampsToConfiguredModelCap(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	client := mcp.NewClient(
		mcp.WithProvider(mcp.ProviderDeepSeek),
		mcp.WithModel("DeepSeek-V4.1-Flash-1017"),
		mcp.WithMaxTokens(400000),
		mcp.WithMaxOutputTokens(100_000),
	)
	got, err := CheckPromptBudget(client, "short", "prompt")
	if err != nil {
		t.Fatalf("output budget must be clamped to the model cap, not rejected: %v", err)
	}
	if got.OutputBudget != 100_000 || !got.OutputCapped {
		t.Fatalf("budget check = %+v, want effective 100000 and capped", got)
	}
}

func TestCheckPromptBudgetSmallModelWithHighEffortRunsAtCap(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	model := &store.AIModel{
		ContextWindow: 1_000_000, MaxOutputTokens: 8_000,
		ReasoningEffort: store.ReasoningEffortHigh,
	}
	client := mcp.NewClient(model.ClientOptions()...)
	got, err := CheckPromptBudget(client, "short", "prompt")
	if err != nil {
		t.Fatalf("small model with high effort must run at its cap: %v", err)
	}
	if got.OutputBudget != 8_000 || !got.OutputCapped || got.DesiredOutputBudget != 16_000 {
		t.Fatalf("budget check = %+v, want desired 16000 capped to 8000", got)
	}
}

func TestCheckPromptBudgetEnvCapTruncatesEffortFloor(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "4096")
	client := mcp.NewClient(mcp.WithReasoningEffort(mcp.ReasoningEffortHigh))
	got, err := CheckPromptBudget(client, "short", "prompt")
	if err != nil {
		t.Fatalf("AI_MAX_TOKENS=4096 must cap high effort instead of failing: %v", err)
	}
	if got.OutputBudget != 4096 || !got.OutputCapped {
		t.Fatalf("budget check = %+v, want effective 4096 and capped", got)
	}
}

// Model configuration -> mcp client -> CheckPromptBudget must use the same
// resolved window. This is the plumbing the trader runtime depends on.
func TestCheckPromptBudgetUsesModelClientOptions(t *testing.T) {
	model := &store.AIModel{
		ContextWindow: 128_000, MaxOutputTokens: 65_536,
		ReasoningEffort: store.ReasoningEffortLow,
	}
	client := mcp.NewClient(model.ClientOptions()...)
	got, err := CheckPromptBudget(client, "", realSizePrompt())
	if err == nil {
		t.Fatalf("140K prompt + output budget must be rejected by the configured 128K window, got %+v", got)
	}
	if got.ContextWindow != 128_000 {
		t.Fatalf("ContextWindow = %d, want the configured 128000", got.ContextWindow)
	}
	if !strings.Contains(err.Error(), "context window 128000") {
		t.Fatalf("error must name the configured window, got: %v", err)
	}

	// Widening the same model to 1M makes the identical prompt pass.
	model.ContextWindow = 1_000_000
	client = mcp.NewClient(model.ClientOptions()...)
	if _, err := CheckPromptBudget(client, "", realSizePrompt()); err != nil {
		t.Fatalf("the same prompt must pass after widening the configured window: %v", err)
	}
}
