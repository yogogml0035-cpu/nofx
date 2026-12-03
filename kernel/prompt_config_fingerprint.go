package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"nofx/store"
)

// PromptTemplateFingerprintVersion is bumped whenever the production prompt
// template changes in a way that can change the rendered prompt size. Observed
// runtime prompt budgets are only valid for the exact configuration that
// produced them (A5-02); the version participates in the fingerprint so an
// upgrade that changes the template invalidates old observations even when the
// strategy JSON is unchanged.
const PromptTemplateFingerprintVersion = "prompt-template-v1"

// PromptConfigFingerprint is a stable hash over everything that determines the
// shape of the rendered prompt for one trader: the strategy configuration
// (coins, timeframes, K-line count, prompt sections, language), the bound
// model's effective capability (context window/max output, which also bound the
// output budget) and the prompt template version. A runtime observation may be
// used as a gate lower bound only when the current/proposed configuration
// produces the same fingerprint.
func PromptConfigFingerprint(cfg *store.StrategyConfig, contextWindow, maxOutputTokens int, reasoningEffort string) string {
	normalized := store.StrategyConfig{}
	if cfg != nil {
		normalized = *cfg
		normalized.ClampLimits()
	}
	strategyJSON, err := json.Marshal(normalized)
	if err != nil {
		return ""
	}
	capability := store.ResolveModelCapability(contextWindow, maxOutputTokens)
	effort := strings.TrimSpace(reasoningEffort)
	if effort == "" {
		effort = store.DefaultReasoningEffort
	}
	payload, err := json.Marshal(struct {
		Template        string          `json:"template"`
		Strategy        json.RawMessage `json:"strategy"`
		ContextWindow   int             `json:"context_window"`
		MaxOutputTokens int             `json:"max_output_tokens"`
		ReasoningEffort string          `json:"reasoning_effort"`
	}{
		Template:        PromptTemplateFingerprintVersion,
		Strategy:        strategyJSON,
		ContextWindow:   capability.ContextWindow,
		MaxOutputTokens: capability.MaxOutputTokens,
		ReasoningEffort: effort,
	})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// PromptConfigFingerprintForModel is PromptConfigFingerprint for a stored model
// row, using the same capability resolution the runtime client uses.
func PromptConfigFingerprintForModel(cfg *store.StrategyConfig, model *store.AIModel) string {
	if model == nil {
		return PromptConfigFingerprint(cfg, 0, 0, "")
	}
	return PromptConfigFingerprint(cfg, model.ContextWindow, model.MaxOutputTokens, model.ReasoningEffort)
}

// ObservedPromptInputForConfig returns the observed runtime input-token count
// only when its recorded hash belongs to exactly this strategy/model/template
// configuration. A configuration change (including a model/binding change)
// invalidates the observation, so a stale lower bound can never block a
// strategy that the user just shrank (A5-02).
func ObservedPromptInputForConfig(cfg *store.StrategyConfig, model *store.AIModel, observedTokens int, observedHash string) int {
	observedHash = strings.TrimSpace(observedHash)
	if observedTokens <= 0 || observedHash == "" {
		return 0
	}
	expected := PromptConfigFingerprintForModel(cfg, model)
	if expected == "" || !strings.EqualFold(observedHash, expected) {
		return 0
	}
	return observedTokens
}
