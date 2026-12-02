package store

import (
	"fmt"
	"sort"
	"strings"

	"nofx/mcp"
)

// Model context capability defaults. These are the single source of truth for
// "model context" whenever a model has no explicit configuration: API responses,
// strategy warnings, the start gate, the runtime prompt budget and context
// truncation all resolve through ResolveModelCapability.
const (
	// DefaultContextWindow is the context window every model gets unless the
	// model configuration overrides it. The current model generation ships
	// with a 1M window.
	DefaultContextWindow = 1_000_000

	// DefaultMaxOutputTokens is the completion ceiling every model gets unless
	// the model configuration overrides it. It stays above the largest wire
	// output budget the request layer can send today (Claude max effort
	// thinking budget + answer = 36,864), so it never lowers an existing
	// capability.
	DefaultMaxOutputTokens = 65_536
)

// Capability source labels used in logs and API responses.
const (
	CapabilitySourceDefault         = "default"
	CapabilitySourceConfigured      = "configured"
	CapabilitySourceMixed           = "mixed"
	CapabilitySourceClampedToWindow = "clamped_to_context_window"
)

// ModelCapability is the budget a model actually enforces. The context window is
// shared by prompt + completion; MaxOutputTokens is the configured completion
// ceiling.
type ModelCapability struct {
	ContextWindow   int
	MaxOutputTokens int
	// Source records where the numbers came from: default / configured / mixed /
	// clamped_to_context_window.
	Source string
}

// ResolveModelCapability turns optional per-model values into an effective
// capability. An unset (<= 0) value means "use the global default". A max
// output larger than the window is clamped defensively so legacy or hand-edited
// rows can never reserve more completion tokens than the whole window; the API
// rejects such values before they are written.
func ResolveModelCapability(contextWindow, maxOutputTokens int) ModelCapability {
	contextSource := CapabilitySourceConfigured
	if contextWindow <= 0 {
		contextWindow = DefaultContextWindow
		contextSource = CapabilitySourceDefault
	}
	outputSource := CapabilitySourceConfigured
	if maxOutputTokens <= 0 {
		maxOutputTokens = DefaultMaxOutputTokens
		outputSource = CapabilitySourceDefault
	}

	source := CapabilitySourceConfigured
	switch {
	case contextSource == CapabilitySourceDefault && outputSource == CapabilitySourceDefault:
		source = CapabilitySourceDefault
	case contextSource != outputSource:
		source = CapabilitySourceMixed
	}

	if maxOutputTokens > contextWindow {
		maxOutputTokens = contextWindow
		source = CapabilitySourceClampedToWindow
	}

	return ModelCapability{
		ContextWindow:   contextWindow,
		MaxOutputTokens: maxOutputTokens,
		Source:          source,
	}
}

// ValidateModelCapability enforces 0 < max_output <= context_window for explicit
// user input. Callers must treat a non-nil error as "do not persist anything".
func ValidateModelCapability(contextWindow, maxOutputTokens int) error {
	if contextWindow <= 0 {
		return fmt.Errorf("context_window must be greater than 0")
	}
	if maxOutputTokens <= 0 {
		return fmt.Errorf("max_output_tokens must be greater than 0")
	}
	if maxOutputTokens > contextWindow {
		return fmt.Errorf(
			"max_output_tokens (%d) must not exceed context_window (%d)",
			maxOutputTokens, contextWindow)
	}
	return nil
}

// Capability returns the effective capability of this model row. A nil model or
// a legacy row without the new columns resolves to the global defaults.
func (m *AIModel) Capability() ModelCapability {
	if m == nil {
		return ResolveModelCapability(0, 0)
	}
	return ResolveModelCapability(m.ContextWindow, m.MaxOutputTokens)
}

// ClientOptions returns the options every AI client for this model must carry:
// reasoning effort plus the resolved context capability. ContextWindow and
// MaxOutputTokens let kernel.CheckPromptBudget enforce the same numbers, and
// MaxContext makes the MCP truncation guard use the same window.
func (m *AIModel) ClientOptions() []mcp.ClientOption {
	if m == nil {
		return DefaultModelClientOptions("")
	}
	return CapabilityClientOptions(m.ReasoningEffort, m.Capability())
}

// DefaultModelClientOptions returns the options for a client that is not backed
// by a stored model (environment-provided key, tests, previews). It uses the
// same global defaults as every other path.
func DefaultModelClientOptions(effort string) []mcp.ClientOption {
	return CapabilityClientOptions(effort, ResolveModelCapability(0, 0))
}

// CapabilityClientOptions builds client options from an already resolved
// capability.
func CapabilityClientOptions(effort string, capability ModelCapability) []mcp.ClientOption {
	opts := []mcp.ClientOption{
		mcp.WithReasoningEffort(effort),
		mcp.WithContextWindow(capability.ContextWindow),
		mcp.WithMaxOutputTokens(capability.MaxOutputTokens),
		mcp.WithMaxContext(capability.ContextWindow),
	}
	return opts
}

// WithModelLimits attaches per-model usage to an estimate. It is the only way
// ModelLimits gets populated: a config-level estimate on its own has no model
// set, so it must never invent provider families the user has not configured.
func (e TokenEstimate) WithModelLimits(models []*AIModel) TokenEstimate {
	e.DefaultContextLimit = DefaultContextWindow
	e.DefaultOutputBudget = mcp.OutputTokenBudget(DefaultReasoningEffort)
	e.ModelLimits = BuildModelLimits(e.Total, models)
	return e
}

// BuildModelLimits computes usage against each supplied model. Models are
// deduplicated by id so a duplicate row cannot produce duplicate warnings. When
// no models are supplied the result is empty; callers that need the global
// default use DefaultModelLimit.
func BuildModelLimits(total int, models []*AIModel) []ModelLimit {
	limits := make([]ModelLimit, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, model := range models {
		if model == nil {
			continue
		}
		key := strings.TrimSpace(model.ID)
		if key == "" {
			key = strings.TrimSpace(model.Provider) + "/" + strings.TrimSpace(model.Name)
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}

		capability := model.Capability()
		outputBudget := mcp.WireOutputTokenBudget(model.Provider, model.ReasoningEffort)
		required := total + outputBudget
		pct := required * 100 / capability.ContextWindow
		level := "ok"
		if pct >= 100 {
			level = "danger"
		} else if pct >= 80 {
			level = "warning"
		}
		name := strings.TrimSpace(model.Name)
		if name == "" {
			name = strings.TrimSpace(model.Provider)
		}
		if name == "" {
			name = model.ID
		}
		limits = append(limits, ModelLimit{
			ID:           model.ID,
			Name:         name,
			ContextLimit: capability.ContextWindow,
			OutputBudget: outputBudget,
			Required:     required,
			UsagePct:     pct,
			Level:        level,
		})
	}
	sort.Slice(limits, func(i, j int) bool {
		if limits[i].UsagePct != limits[j].UsagePct {
			return limits[i].UsagePct > limits[j].UsagePct
		}
		if limits[i].Name != limits[j].Name {
			return limits[i].Name < limits[j].Name
		}
		return limits[i].ID < limits[j].ID
	})
	return limits
}

// DefaultModelLimit is the pseudo-limit used when a user has no enabled models
// to compare against. Warnings never name it; it only keeps the hard rejection
// bound (a config larger than the 1M default is still unrunnable).
func DefaultModelLimit(total int) ModelLimit {
	outputBudget := mcp.OutputTokenBudget(DefaultReasoningEffort)
	required := total + outputBudget
	return ModelLimit{
		Name:         "",
		ContextLimit: DefaultContextWindow,
		OutputBudget: outputBudget,
		Required:     required,
		UsagePct:     required * 100 / DefaultContextWindow,
		Level:        levelForUsage(required * 100 / DefaultContextWindow),
	}
}

func levelForUsage(pct int) string {
	switch {
	case pct >= 100:
		return "danger"
	case pct >= 80:
		return "warning"
	default:
		return "ok"
	}
}

// ExceedsAllModelLimits reports whether the estimate plus its output budget does
// not fit any of the supplied models. With no supplied models it falls back to
// the global default, so a config beyond 1M is still rejected before it is
// stored.
func (e TokenEstimate) ExceedsAllModelLimits() bool {
	if len(e.ModelLimits) == 0 {
		return DefaultModelLimit(e.Total).Required > DefaultContextWindow
	}
	for _, limit := range e.ModelLimits {
		if limit.Required <= limit.ContextLimit {
			return false
		}
	}
	return true
}

// ExceededModelLimits returns only the over-window entries, ordered the same way
// as ModelLimits (worst overflow first).
func (e TokenEstimate) ExceededModelLimits() []ModelLimit {
	exceeded := make([]ModelLimit, 0, len(e.ModelLimits))
	for _, limit := range e.ModelLimits {
		if limit.Required > limit.ContextLimit {
			exceeded = append(exceeded, limit)
		}
	}
	return exceeded
}
