package mcp

import "strings"

// Reasoning effort levels exposed by the model configuration UI and persisted
// with each AI model. They form one ordered scale:
//
//	low < medium < high < xhigh < max
//
// The value is provider-neutral on purpose. Each provider speaks its own
// dialect: DeepSeek accepts the full scale (medium/xhigh collapse to high on
// their side), OpenAI-compatible gateways stop at high, and Anthropic has no
// reasoning_effort field at all and needs a thinking budget instead.
const (
	// DefaultMaxOutputTokens is the completion/request cap used when a client
	// has no explicit model max_output_tokens (raw clients, previews, tests).
	// Model configurations override it; the store aliases this same constant.
	DefaultMaxOutputTokens = 65_536

	ReasoningEffortLow    = "low"
	ReasoningEffortMedium = "medium"
	ReasoningEffortHigh   = "high"
	ReasoningEffortXHigh  = "xhigh"
	ReasoningEffortMax    = "max"
)

// NormalizeReasoningEffort canonicalizes a user-supplied level. An empty value
// means "provider default" at this layer; persistence maps it to the default
// level instead. Unknown values are rejected so a typo cannot silently change
// how much the model thinks.
func NormalizeReasoningEffort(value string) string {
	switch normalized := strings.ToLower(strings.TrimSpace(value)); normalized {
	case ReasoningEffortLow, ReasoningEffortMedium, ReasoningEffortHigh,
		ReasoningEffortXHigh, ReasoningEffortMax:
		return normalized
	default:
		return ""
	}
}

// reasoningEffortFields returns the provider-native request fields for one
// level. Providers that document only low/medium/high get deeper levels
// collapsed to high so a valid UI choice never turns into a 400.
func reasoningEffortFields(provider, effort string) map[string]any {
	normalized := NormalizeReasoningEffort(effort)
	if normalized == "" || provider == ProviderClaude {
		return nil
	}
	if provider != ProviderDeepSeek && provider != ProviderCustom {
		normalized = clampReasoningEffort(normalized, ReasoningEffortHigh)
	}
	return map[string]any{"reasoning_effort": normalized}
}

// clampReasoningEffort caps an effort level at ceiling while preserving order.
func clampReasoningEffort(effort, ceiling string) string {
	if reasoningEffortRank(effort) > reasoningEffortRank(ceiling) {
		return ceiling
	}
	return effort
}

func reasoningEffortRank(effort string) int {
	switch effort {
	case ReasoningEffortLow:
		return 1
	case ReasoningEffortMedium:
		return 2
	case ReasoningEffortHigh:
		return 3
	case ReasoningEffortXHigh:
		return 4
	case ReasoningEffortMax:
		return 5
	default:
		return 0
	}
}

// ReasoningEffortOutputFloor returns the minimum output-token budget that can
// hold both hidden reasoning and the visible answer. Reasoning tokens share
// max_tokens with the answer, so keeping the historical 8000 cap while asking
// for deeper thinking would cut the answer off (or return empty content with
// finish_reason=length). The floor only raises the cap; unused tokens are not
// billed.
func ReasoningEffortOutputFloor(effort string) int {
	switch NormalizeReasoningEffort(effort) {
	case ReasoningEffortLow:
		return 10000
	case ReasoningEffortMedium:
		return 12000
	case ReasoningEffortHigh:
		return 16000
	case ReasoningEffortXHigh:
		return 24000
	case ReasoningEffortMax:
		return 32000
	default:
		return 0
	}
}

// DesiredOutputTokenBudget is the budget the effort level asks for before any
// model/config cap: the environment base (or 8000) raised to the effort floor.
func DesiredOutputTokenBudget(effort string) int {
	return RaiseToEffortFloor(getEnvInt("AI_MAX_TOKENS", 8000), effort)
}

// OutputTokenBudget is kept as the planning name for the desired budget when no
// model cap is known. Callers that know the model max output should use
// EffectiveOutputTokenBudget instead.
func OutputTokenBudget(effort string) int {
	return DesiredOutputTokenBudget(effort)
}

// EffectiveOutputTokenBudget resolves the request output ceiling for one effort
// level. Sources, in order of application:
//   - the desire: AI_MAX_TOKENS base (default 8000) raised to the effort floor;
//   - the caps: AI_MAX_TOKENS when explicitly set, and the model's configured
//     max output. The smaller cap wins.
//
// The effort floor never raises the budget above a cap. If the floor exceeds
// the cap, the request runs at the cap instead of failing; thinking and the
// visible answer share that same budget.
func EffectiveOutputTokenBudget(effort string, modelMaxOutput int) int {
	desired := DesiredOutputTokenBudget(effort)
	if modelMaxOutput <= 0 {
		modelMaxOutput = DefaultMaxOutputTokens
	}
	cap := modelMaxOutput
	if env, set := getEnvIntWithPresence("AI_MAX_TOKENS", 8000); set && env < cap {
		cap = env
	}
	if cap > 0 && desired > cap {
		return cap
	}
	return desired
}

// EffectiveOutputTokenBudgetConfig applies the same capping to a client config.
// A configured WithMaxTokens / AI_MAX_TOKENS is itself a cap, so the effort
// floor cannot push the request above it.
func EffectiveOutputTokenBudgetConfig(cfg *Config, effort string) int {
	desired := RaiseToEffortFloor(cfg.MaxTokens, effort)
	modelMax := cfg.MaxOutputTokens
	if modelMax <= 0 {
		modelMax = DefaultMaxOutputTokens
	}
	cap := modelMax
	if cfg.MaxTokensIsCap && cfg.MaxTokens > 0 && cfg.MaxTokens < cap {
		cap = cfg.MaxTokens
	}
	if cap > 0 && desired > cap {
		return cap
	}
	return desired
}

// ClaudeThinkingBudget maps the five-level effort scale to Anthropic's
// extended-thinking token budget. Anthropic has no reasoning_effort field, so
// the level has to be expressed as a budget (minimum 1024). Exported so prompt
// planning can account for the same wire uplift the Claude client applies.
func ClaudeThinkingBudget(effort string) int {
	switch NormalizeReasoningEffort(effort) {
	case ReasoningEffortLow:
		return 2048
	case ReasoningEffortMedium:
		return 4096
	case ReasoningEffortHigh:
		return 8192
	case ReasoningEffortXHigh:
		return 16384
	case ReasoningEffortMax:
		return 32768
	default:
		return 0
	}
}

// RaiseToEffortFloor returns the effort floor when it is larger than budget.
// The result is still an upper-bound candidate: callers clamp it by the model
// and explicit caps (see EffectiveOutputTokenBudget).
func RaiseToEffortFloor(budget int, effort string) int {
	if floor := ReasoningEffortOutputFloor(effort); floor > budget {
		return floor
	}
	return budget
}

// applyReasoningEffort writes the provider-native fields into an
// OpenAI-compatible request body. Anthropic overrides this in its own client.
func (client *Client) applyReasoningEffort(body map[string]any) {
	for key, value := range reasoningEffortFields(client.Provider, client.Cfg.ReasoningEffort) {
		body[key] = value
	}
}
