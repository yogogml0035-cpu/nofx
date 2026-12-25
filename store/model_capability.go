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

	// DefaultMaxOutputTokens is the per-request output ceiling every model gets
	// unless the model configuration overrides it. The request layer sends the
	// smaller of this, AI_MAX_TOKENS (when set) and the effort budget; thinking
	// and the visible answer share it. The canonical constant lives in mcp so
	// raw clients without a model row use the same value.
	DefaultMaxOutputTokens = mcp.DefaultMaxOutputTokens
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
// reasoning effort, the resolved context capability, and the persisted wire
// protocol. ContextWindow and MaxOutputTokens let kernel.CheckPromptBudget
// enforce the same numbers, and MaxContext makes the MCP truncation guard use
// the same window. The protocol is passed through literally, so a row without
// one reaches the client empty instead of being repaired with a default.
func (m *AIModel) ClientOptions() []mcp.ClientOption {
	if m == nil {
		return DefaultModelClientOptions("")
	}
	opts := CapabilityClientOptions(m.ReasoningEffort, m.Capability())
	return append(opts, mcp.WithAPIProtocol(mcp.APIProtocol(m.APIProtocol)))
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
	e.DefaultOutputBudget = mcp.EffectiveOutputTokenBudget(DefaultReasoningEffort, DefaultMaxOutputTokens)
	basis := e.GateBasis()
	e.ModelLimits = BuildModelLimits(basis, models)
	return e
}

// WithModelLimitsBasis attaches per-model prompt bases. Save-time warnings use
// the live context of the traders bound to each model (A4-03): a 1M model bound
// to a position-heavy trader and a 400K model bound to a position-free trader
// must be evaluated independently, not with one global worst case.
func (e TokenEstimate) WithModelLimitsBasis(models []*AIModel, basisFor func(*AIModel) int) TokenEstimate {
	e.DefaultContextLimit = DefaultContextWindow
	e.DefaultOutputBudget = mcp.EffectiveOutputTokenBudget(DefaultReasoningEffort, DefaultMaxOutputTokens)
	e.ModelLimits = BuildModelLimitsWithBasis(models, basisFor)
	return e
}

// BuildModelLimits computes usage against each supplied model. Models are
// deduplicated by id so a duplicate row cannot produce duplicate warnings. When
// no models are supplied the result is empty; callers that need the global
// default use DefaultModelLimit.
func BuildModelLimits(total int, models []*AIModel) []ModelLimit {
	return BuildModelLimitsWithBasis(models, func(*AIModel) int { return total })
}

// BuildModelLimitsWithBasis is BuildModelLimits with a per-model prompt basis.
func BuildModelLimitsWithBasis(models []*AIModel, basisFor func(*AIModel) int) []ModelLimit {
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
		desiredOutput := mcp.DesiredOutputTokenBudget(model.ReasoningEffort)
		outputBudget := mcp.EffectiveOutputTokenBudget(model.ReasoningEffort, capability.MaxOutputTokens)
		outputCapped := desiredOutput > outputBudget
		basis := 0
		if basisFor != nil {
			basis = basisFor(model)
		}
		if basis < 0 {
			basis = 0
		}
		required := basis + outputBudget
		pct := required * 100 / capability.ContextWindow
		contextExceeded := required > capability.ContextWindow
		invalidCapability := capability.Source == CapabilitySourceClampedToWindow
		level := levelForUsage(pct)
		if contextExceeded {
			level = "danger"
		} else if (outputCapped || invalidCapability) && level == "ok" {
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
			ID:                  model.ID,
			Name:                name,
			ContextLimit:        capability.ContextWindow,
			DesiredOutputBudget: desiredOutput,
			OutputBudget:        outputBudget,
			PromptBasis:         basis,
			OutputCapped:        outputCapped,
			ContextExceeded:     contextExceeded,
			InvalidCapability:   invalidCapability,
			Required:            required,
			UsagePct:            pct,
			Level:               level,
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

// DefaultModelLimit is the pseudo-limit used as a display reference when no
// model is bound. It never blocks a save: an unbound strategy is evaluated
// against the global default only for the UI bar.
func DefaultModelLimit(total int) ModelLimit {
	desired := mcp.DesiredOutputTokenBudget(DefaultReasoningEffort)
	outputBudget := mcp.EffectiveOutputTokenBudget(DefaultReasoningEffort, DefaultMaxOutputTokens)
	required := total + outputBudget
	return ModelLimit{
		Name:                "",
		ContextLimit:        DefaultContextWindow,
		DesiredOutputBudget: desired,
		OutputBudget:        outputBudget,
		OutputCapped:        desired > outputBudget,
		Required:            required,
		UsagePct:            required * 100 / DefaultContextWindow,
		Level:               levelForUsage(required * 100 / DefaultContextWindow),
	}
}

// levelForUsage treats 100% as "at the limit" (warning), not as an overflow.
// The gates allow exactly equal to the window; danger starts above it.
func levelForUsage(pct int) string {
	switch {
	case pct > 100:
		return "danger"
	case pct >= 80:
		return "warning"
	default:
		return "ok"
	}
}

// ExceedsAllModelLimits reports whether the estimate does not fit any model
// actually bound to the strategy. With no bound models it returns false: an
// unbound strategy template must not be blocked by a default the user has not
// bound to a trader yet.
func (e TokenEstimate) ExceedsAllModelLimits() bool {
	if len(e.ModelLimits) == 0 {
		return false
	}
	for _, limit := range e.ModelLimits {
		if !limit.ContextExceeded {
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
		if limit.ContextExceeded {
			exceeded = append(exceeded, limit)
		}
	}
	return exceeded
}

// OutputCappedModelLimits returns models whose desired output budget was
// truncated by the model's max output. It is informational, never a blocker.
func (e TokenEstimate) OutputCappedModelLimits() []ModelLimit {
	capped := make([]ModelLimit, 0, len(e.ModelLimits))
	for _, limit := range e.ModelLimits {
		if limit.OutputCapped {
			capped = append(capped, limit)
		}
	}
	return capped
}

// InvalidModelLimits returns legacy rows whose stored max output exceeded the
// stored context. Resolution clamps them at runtime; the API surfaces a notice.
func (e TokenEstimate) InvalidModelLimits() []ModelLimit {
	invalid := make([]ModelLimit, 0, len(e.ModelLimits))
	for _, limit := range e.ModelLimits {
		if limit.InvalidCapability {
			invalid = append(invalid, limit)
		}
	}
	return invalid
}

// usedObservedBasis reports whether the gate basis came from a real runtime
// observation rather than the configuration-rendered estimate. Messages must
// not label that value as "rendered from config" (A5-15).
func (e TokenEstimate) usedObservedBasis() bool {
	return e.ObservedInputTokens > 0 && e.GateBasis() == e.ObservedInputTokens
}

// StrategyTokenWarnings returns the localized save-time warnings for the models
// actually bound to a strategy: context overflow (blocker), output budget capped
// by the model max output (informational), and legacy invalid rows.
func (e TokenEstimate) StrategyTokenWarnings(lang string) []string {
	var warnings []string
	if exceeded := e.ExceededModelLimits(); len(exceeded) > 0 {
		labels := make([]string, 0, len(exceeded))
		for _, limit := range exceeded {
			switch lang {
			case "zh":
				labels = append(labels, fmt.Sprintf("%s（窗口 %d，输出预算 %d，所需 %d）", limit.Name, limit.ContextLimit, limit.OutputBudget, limit.Required))
			case "id":
				labels = append(labels, fmt.Sprintf("%s (jendela %d, anggaran output %d, diperlukan %d)", limit.Name, limit.ContextLimit, limit.OutputBudget, limit.Required))
			default:
				labels = append(labels, fmt.Sprintf("%s (window %d, output budget %d, required %d)", limit.Name, limit.ContextLimit, limit.OutputBudget, limit.Required))
			}
		}
		if e.usedObservedBasis() {
			switch lang {
			case "zh":
				warnings = append(warnings, fmt.Sprintf(
					"最近真实运行时观测的 prompt 输入 %d tokens + 各模型有效输出预算，超过以下模型的上下文上限：%s；绑定这些模型运行时会被 token 门禁拦截",
					e.ObservedInputTokens, strings.Join(labels, "、")))
			case "id":
				warnings = append(warnings, fmt.Sprintf(
					"Input prompt nyata terakhir yang diamati runtime %d token + anggaran output efektif tiap model melebihi batas konteks: %s; trader yang terikat akan diblokir oleh gate token saat berjalan",
					e.ObservedInputTokens, strings.Join(labels, ", ")))
			default:
				warnings = append(warnings, fmt.Sprintf(
					"Last observed runtime prompt input %d tokens plus each model's effective output budget exceeds the context limit of: %s; runs bound to these models will be blocked by the token gate",
					e.ObservedInputTokens, strings.Join(labels, ", ")))
			}
		} else {
			switch lang {
			case "zh":
				warnings = append(warnings, fmt.Sprintf(
					"策略渲染 prompt 估算 %d tokens（按配置的币种/周期/K 线数量用生产渲染器计算，tokenizer 取保守上界）+ 各模型有效输出预算，超过以下模型的上下文上限：%s；绑定这些模型运行时会被 token 门禁拦截",
					e.GateBasis(), strings.Join(labels, "、")))
			case "id":
				warnings = append(warnings, fmt.Sprintf(
					"Estimasi prompt hasil render %d token (dirender dari bentuk koin/timeframe/K-line yang dikonfigurasi dengan tokenizer konservatif) + anggaran output efektif tiap model melebihi batas konteks: %s; trader yang terikat akan diblokir oleh gate token saat berjalan",
					e.GateBasis(), strings.Join(labels, ", ")))
			default:
				warnings = append(warnings, fmt.Sprintf(
					"Rendered prompt estimate %d tokens (rendered from the configured coins/timeframes/K-line count with a conservative tokenizer) plus each model's effective output budget exceeds the context limit of: %s; runs bound to these models will be blocked by the token gate",
					e.GateBasis(), strings.Join(labels, ", ")))
			}
		}
	}
	if capped := e.OutputCappedModelLimits(); len(capped) > 0 {
		labels := make([]string, 0, len(capped))
		for _, limit := range capped {
			switch lang {
			case "zh":
				labels = append(labels, fmt.Sprintf("%s（期望 %d，按有效输出上限截断为 %d）", limit.Name, limit.DesiredOutputBudget, limit.OutputBudget))
			case "id":
				labels = append(labels, fmt.Sprintf("%s (diminta %d, dibatasi pada output efektif %d)", limit.Name, limit.DesiredOutputBudget, limit.OutputBudget))
			default:
				labels = append(labels, fmt.Sprintf("%s (requested %d, capped at effective output %d)", limit.Name, limit.DesiredOutputBudget, limit.OutputBudget))
			}
		}
		switch lang {
		case "zh":
			warnings = append(warnings, fmt.Sprintf(
				"以下模型的输出预算超过有效输出上限（模型最大输出或 AI_MAX_TOKENS），运行时会按上限截断（思考与正文共享该预算）：%s",
				strings.Join(labels, "、")))
		case "id":
			warnings = append(warnings, fmt.Sprintf(
				"Anggaran output melebihi batas output efektif (output maksimum model atau AI_MAX_TOKENS) untuk: %s; permintaan berjalan pada batas tersebut (thinking dan jawaban berbagi anggaran ini)",
				strings.Join(labels, ", ")))
		default:
			warnings = append(warnings, fmt.Sprintf(
				"Output budget exceeds the effective output limit (model max output or AI_MAX_TOKENS) for: %s; requests run at the cap (thinking and the reply share this budget)",
				strings.Join(labels, ", ")))
		}
	}
	if invalid := e.InvalidModelLimits(); len(invalid) > 0 {
		labels := make([]string, 0, len(invalid))
		for _, limit := range invalid {
			labels = append(labels, limit.Name)
		}
		switch lang {
		case "zh":
			warnings = append(warnings, fmt.Sprintf(
				"以下模型的最大输出配置无效（最大输出大于上下文窗口），运行时按窗口安全截断，请重新保存模型配置：%s",
				strings.Join(labels, "、")))
		case "id":
			warnings = append(warnings, fmt.Sprintf(
				"Konfigurasi output maksimum tidak valid untuk: %s; runtime membatasinya ke jendela konteks. Simpan ulang konfigurasi model.",
				strings.Join(labels, ", ")))
		default:
			warnings = append(warnings, fmt.Sprintf(
				"Invalid max-output configuration for: %s; runtime clamps it to the context window. Re-save the model configuration.",
				strings.Join(labels, ", ")))
		}
	}
	return warnings
}

// AllBoundModelsDisabledNotice is the non-blocking message used when a strategy
// has bound traders but every bound model is disabled. The evaluation falls
// back to the global default and the save is not blocked.
func AllBoundModelsDisabledNotice(lang string) string {
	switch lang {
	case "zh":
		return "绑定模型均已禁用，按默认 1M 上下文评估，不阻断保存"
	case "id":
		return "Semua model yang terikat dinonaktifkan; evaluasi memakai jendela default 1M; penyimpanan tidak diblokir"
	default:
		return "All bound models are disabled; evaluating with the default 1M window; saving is not blocked"
	}
}

// StrategyTokenRejectionMessage is the localized 400/agent message when every
// bound model is too small. It names the models, windows, output budgets and
// the required input+output comparison that actually triggered the rejection.
func (e TokenEstimate) StrategyTokenRejectionMessage(lang string) string {
	basis := e.GateBasis()
	labels := make([]string, 0, len(e.ExceededModelLimits()))
	for _, limit := range e.ExceededModelLimits() {
		switch lang {
		case "zh":
			labels = append(labels, fmt.Sprintf("%s（窗口 %d，输出预算 %d，所需 %d）", limit.Name, limit.ContextLimit, limit.OutputBudget, limit.Required))
		case "id":
			labels = append(labels, fmt.Sprintf("%s (jendela %d, anggaran output %d, diperlukan %d)", limit.Name, limit.ContextLimit, limit.OutputBudget, limit.Required))
		default:
			labels = append(labels, fmt.Sprintf("%s (window %d, output budget %d, required %d)", limit.Name, limit.ContextLimit, limit.OutputBudget, limit.Required))
		}
	}
	switch lang {
	case "zh":
		if e.usedObservedBasis() {
			return fmt.Sprintf("最近真实运行时观测的 prompt 输入 %d tokens + 各模型有效输出预算，超过所有绑定模型的上下文窗口：%s。请降低 K 线根数、币种数量或时间周期，或在模型配置中提高上下文窗口。",
				e.ObservedInputTokens, strings.Join(labels, "、"))
		}
		return fmt.Sprintf("策略渲染 prompt 估算 %d tokens（按配置的币种/周期/K 线数量用生产渲染器计算，tokenizer 取保守上界）+ 各模型有效输出预算，超过所有绑定模型的上下文窗口：%s。请降低 K 线根数、币种数量或时间周期，或在模型配置中提高上下文窗口。",
			basis, strings.Join(labels, "、"))
	case "id":
		if e.usedObservedBasis() {
			return fmt.Sprintf("Input prompt nyata terakhir yang diamati runtime %d token + anggaran output efektif melebihi jendela konteks semua model yang terikat: %s. Kurangi koin, timeframe, atau jumlah K-line, atau naikkan jendela konteks model.",
				e.ObservedInputTokens, strings.Join(labels, ", "))
		}
		return fmt.Sprintf("Estimasi prompt hasil render %d token (dirender dari bentuk koin/timeframe/K-line yang dikonfigurasi dengan tokenizer konservatif) + anggaran output efektif melebihi jendela konteks semua model yang terikat: %s. Kurangi koin, timeframe, atau jumlah K-line, atau naikkan jendela konteks model.",
			basis, strings.Join(labels, ", "))
	default:
		if e.usedObservedBasis() {
			return fmt.Sprintf("Last observed runtime prompt input %d tokens plus the effective output budget exceeds every bound model context window: %s. Reduce coins, timeframes, or K-line count, or raise the model context window.",
				e.ObservedInputTokens, strings.Join(labels, ", "))
		}
		return fmt.Sprintf("Rendered prompt estimate %d tokens (rendered from the configured coins/timeframes/K-line count with a conservative tokenizer) plus the effective output budget exceeds every bound model context window: %s. Reduce coins, timeframes, or K-line count, or raise the model context window.",
			basis, strings.Join(labels, ", "))
	}
}
