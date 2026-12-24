package agent

import (
	"strings"
	"testing"
)

func TestBotAPIAllowlistExcludesStrategyActivate(t *testing.T) {
	if isPathAllowed("POST", "/api/strategies/strat-1/activate") {
		t.Fatalf("POST /api/strategies/:id/activate must not be allowed in botAPIAllowlist")
	}
	for _, r := range botAPIAllowlist {
		pattern := r.pattern.String()
		if strings.Contains(pattern, "/strategies/active") || strings.Contains(pattern, "/activate") {
			t.Fatalf("botAPIAllowlist must not contain strategy activate/active route: %s %s", r.method, pattern)
		}
	}
}
