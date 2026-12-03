package mcp

import (
	"os"
	"strings"
	"testing"
)

func TestDesiredOutputTokenBudgetRaisesToFloor(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	if got := DesiredOutputTokenBudget(ReasoningEffortHigh); got != 16_000 {
		t.Fatalf("desired high budget = %d, want 16000", got)
	}
	t.Setenv("AI_MAX_TOKENS", "4096")
	if got := DesiredOutputTokenBudget(ReasoningEffortHigh); got != 16_000 {
		t.Fatalf("desired high budget with env 4096 = %d, want the floor 16000", got)
	}
}

func TestEffectiveOutputTokenBudgetHonorsCaps(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	cases := []struct {
		name     string
		effort   string
		modelMax int
		want     int
	}{
		{"model caps high floor", ReasoningEffortHigh, 8_000, 8_000},
		{"model above floor", ReasoningEffortHigh, 65_536, 16_000},
		{"model below max floor", ReasoningEffortMax, 20_000, 20_000},
		{"unknown model uses floor", ReasoningEffortHigh, 0, 16_000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EffectiveOutputTokenBudget(tc.effort, tc.modelMax); got != tc.want {
				t.Fatalf("EffectiveOutputTokenBudget(%q, %d) = %d, want %d", tc.effort, tc.modelMax, got, tc.want)
			}
		})
	}

	t.Setenv("AI_MAX_TOKENS", "4096")
	if got := EffectiveOutputTokenBudget(ReasoningEffortHigh, 65_536); got != 4_096 {
		t.Fatalf("env cap = %d, want 4096 (must truncate the effort floor)", got)
	}
	t.Setenv("AI_MAX_TOKENS", "100000")
	if got := EffectiveOutputTokenBudget(ReasoningEffortLow, 65_536); got != 65_536 {
		t.Fatalf("model cap = %d, want 65536", got)
	}
}

func TestEffectiveOutputTokenBudgetIsTheWireBudget(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	if got := EffectiveOutputTokenBudget(ReasoningEffortMax, 32_000); got != 32_000 {
		t.Fatalf("claude effective budget = %d, want 32000", got)
	}
	if got := EffectiveOutputTokenBudget(ReasoningEffortMax, 65_536); got != 32_000 {
		t.Fatalf("generic max effort budget = %d, want 32000", got)
	}
}

func TestDefaultComposeDoesNotPinAIMaxTokensBelowEffortFloor(t *testing.T) {
	for _, file := range []string{"../docker-compose.yml", "../docker-compose.prod.yml", "../docker-compose.stable.yml"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for lineNo, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			keyLine := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
			if strings.HasPrefix(keyLine, "AI_MAX_TOKENS=") || strings.HasPrefix(keyLine, "AI_MAX_TOKENS:") {
				t.Fatalf("%s:%d still pins AI_MAX_TOKENS; it must be an optional explicit cap, not a default that suppresses the effort floor: %s",
					file, lineNo+1, trimmed)
			}
		}
	}
}
