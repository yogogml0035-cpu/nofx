package kernel

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"nofx/store"
)

func testFingerprintModel(window int) *store.AIModel {
	return &store.AIModel{
		ID: "m", Name: "Fingerprint Model", Provider: "deepseek", Enabled: true,
		ContextWindow: window, MaxOutputTokens: 65_536, ReasoningEffort: "low",
	}
}

// A5-02: the observation fingerprint must change with the prompt-affecting
// strategy shape, the bound model capability and the reasoning effort, and stay
// stable for the same configuration.
func TestPromptConfigFingerprintChangesWithPromptShape(t *testing.T) {
	base := buildCalibrationConfig("zh", 1, 1, 20, false)
	model := testFingerprintModel(400_000)
	baseHash := PromptConfigFingerprintForModel(&base, model)
	require.NotEmpty(t, baseHash)
	require.Equal(t, baseHash, PromptConfigFingerprintForModel(&base, model), "same config must hash identically")

	moreKLines := base
	moreKLines.Indicators.Klines.PrimaryCount = 300
	require.NotEqual(t, baseHash, PromptConfigFingerprintForModel(&moreKLines, model))

	moreCoins := base
	moreCoins.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT"}
	require.NotEqual(t, baseHash, PromptConfigFingerprintForModel(&moreCoins, model))

	require.NotEqual(t, baseHash, PromptConfigFingerprintForModel(&base, testFingerprintModel(1_000_000)))

	highEffort := *model
	highEffort.ReasoningEffort = "high"
	require.NotEqual(t, baseHash, PromptConfigFingerprintForModel(&base, &highEffort))
}

// A5-02: a runtime observation is only a valid lower bound when its hash still
// matches the configuration being gated.
func TestObservedPromptInputForConfigRequiresMatchingHash(t *testing.T) {
	cfg := buildCalibrationConfig("zh", 1, 1, 20, false)
	model := testFingerprintModel(400_000)
	hash := PromptConfigFingerprintForModel(&cfg, model)

	require.Equal(t, 900_000, ObservedPromptInputForConfig(&cfg, model, 900_000, hash))
	require.Zero(t, ObservedPromptInputForConfig(&cfg, model, 900_000, ""), "legacy rows without a hash are not trusted")
	require.Zero(t, ObservedPromptInputForConfig(&cfg, model, 900_000, "stale-hash"))

	smaller := cfg
	smaller.Indicators.Klines.PrimaryCount = 30
	require.Zero(t, ObservedPromptInputForConfig(&smaller, model, 900_000, hash), "a strategy change invalidates the observation")
}

// A5-15: when the observed runtime input is the larger basis, the gate reason
// must say so and must not present it as a configuration-rendered estimate.
func TestTokenGateReasonDistinguishesObservedFromRendered(t *testing.T) {
	cfg := buildCalibrationConfig("zh", 1, 1, 20, false)
	model := testFingerprintModel(400_000)
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	full := &store.TraderFullConfig{
		Strategy: &store.Strategy{Config: string(raw)},
		AIModel:  model,
	}
	hash := PromptConfigFingerprintForModel(&cfg, model)
	gate := CheckStrategyTokenGateWithContext(full, nil, 900_000, hash)
	require.True(t, gate.Blocked)
	require.Equal(t, 900_000, gate.ObservedInputTokens)
	require.Less(t, gate.PromptEstimate, gate.ObservedInputTokens)
	require.Contains(t, gate.Reason, "最近真实运行时 prompt 输入 900000 tokens")
	require.NotContains(t, gate.Reason, "策略渲染 prompt 估算 900000")
	require.NotContains(t, gate.Reason, "渲染估算", "observed basis must not be labelled as a rendered estimate")

	// Without the observation, the same gate uses the rendered estimate and
	// keeps the original wording.
	plain := CheckStrategyTokenGateWithContext(full, nil, 0, "")
	require.False(t, plain.Blocked)
	require.Zero(t, plain.ObservedInputTokens)

	// A stale observation on a smaller window: the reason never claims 900K was
	// rendered from the configuration.
	smallModel := testFingerprintModel(plain.PromptEstimate + 4_000)
	smallRaw, _ := json.Marshal(cfg)
	stale := CheckStrategyTokenGateWithContext(&store.TraderFullConfig{
		Strategy: &store.Strategy{Config: string(smallRaw)}, AIModel: smallModel,
	}, nil, 900_000, hash)
	require.True(t, stale.Blocked)
	require.Zero(t, stale.ObservedInputTokens)
	require.False(t, strings.Contains(stale.Reason, "900000"), stale.Reason)
}
