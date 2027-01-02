package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"nofx/harness"
	"nofx/logger"
	"nofx/mcp"
	"nofx/store"
)

// HarnessBudget bounds a single trading decision cycle so tool loops cannot run unbounded.
type HarnessBudget struct {
	MaxRounds         int
	MaxToolCalls      int
	MaxTotalTokens    int
	WallTimeout       time.Duration
	CompactRecentBars int
}

const (
	DefaultHarnessMaxRounds      = 4
	DefaultHarnessMaxToolCalls   = 8
	DefaultHarnessMaxTotalTokens = 96000
	DefaultHarnessWallTimeout    = 180 * time.Second
	maxMemoryUpdatesPerCycle     = 5
	defaultMemoryTTLMinutes      = 240
	maxMemoryTTLMinutes          = 1440
)

func DefaultHarnessBudget() HarnessBudget {
	return HarnessBudget{
		MaxRounds:         DefaultHarnessMaxRounds,
		MaxToolCalls:      DefaultHarnessMaxToolCalls,
		MaxTotalTokens:    DefaultHarnessMaxTotalTokens,
		WallTimeout:       DefaultHarnessWallTimeout,
		CompactRecentBars: DefaultCompactRecentBars,
	}
}

func (b HarnessBudget) normalized() HarnessBudget {
	out := b
	if out.MaxRounds <= 0 {
		out.MaxRounds = DefaultHarnessMaxRounds
	}
	if out.MaxToolCalls <= 0 {
		out.MaxToolCalls = DefaultHarnessMaxToolCalls
	}
	if out.MaxTotalTokens <= 0 {
		out.MaxTotalTokens = DefaultHarnessMaxTotalTokens
	}
	if out.WallTimeout <= 0 {
		out.WallTimeout = DefaultHarnessWallTimeout
	}
	if out.CompactRecentBars <= 0 {
		out.CompactRecentBars = DefaultCompactRecentBars
	}
	return out
}

// MemoryUpdate is a validated optional cross-cycle hypothesis emitted inside <memory>...</memory>.
// Supports both canonical field names (trigger_cond, invalidation_cond) and common model aliases
// (trigger, invalidation) plus optional predictive watchpoint bounds.
type MemoryUpdate struct {
	Symbol           string  `json:"symbol,omitempty"`
	Thesis           string  `json:"thesis"`
	KeyLevels        string  `json:"key_levels,omitempty"`
	TriggerCond      string  `json:"trigger_cond,omitempty"`
	InvalidationCond string  `json:"invalidation_cond,omitempty"`
	Bias             string  `json:"bias,omitempty"`       // long | short | neutral
	SetupType        string  `json:"setup_type,omitempty"` // pullback | breakout | breakdown | sweep_reversal | range_fade
	WatchAbove       float64 `json:"watch_above,omitempty"`
	WatchBelow       float64 `json:"watch_below,omitempty"`
	WatchZoneLow     float64 `json:"watch_zone_low,omitempty"`
	WatchZoneHigh    float64 `json:"watch_zone_high,omitempty"`
	ConfirmTimeframe string  `json:"confirm_timeframe,omitempty"` // optional closed-bar confirm TF: 5m | 15m | 1h | 4h
	InvalidateAbove  float64 `json:"invalidate_above,omitempty"`
	InvalidateBelow  float64 `json:"invalidate_below,omitempty"`
	PlannedEntry     float64 `json:"planned_entry,omitempty"`
	PlannedSL        float64 `json:"planned_sl,omitempty"`
	PlannedTP        float64 `json:"planned_tp,omitempty"`
	PlannedLeverage  int     `json:"planned_leverage,omitempty"`
	Status           string  `json:"status,omitempty"` // active (default) | invalidated
	TTLMinutes       int     `json:"ttl_minutes,omitempty"`
}

func (m *MemoryUpdate) UnmarshalJSON(data []byte) error {
	var raw struct {
		Symbol           string          `json:"symbol"`
		Thesis           string          `json:"thesis"`
		KeyLevels        json.RawMessage `json:"key_levels"`
		TriggerCond      string          `json:"trigger_cond"`
		TriggerAlias     string          `json:"trigger"`
		InvalidationCond string          `json:"invalidation_cond"`
		InvalidAlias     string          `json:"invalidation"`
		Bias             string          `json:"bias"`
		SetupType        string          `json:"setup_type"`
		WatchAbove       float64         `json:"watch_above"`
		WatchBelow       float64         `json:"watch_below"`
		WatchZoneLow     float64         `json:"watch_zone_low"`
		WatchZoneHigh    float64         `json:"watch_zone_high"`
		ConfirmTimeframe string          `json:"confirm_timeframe"`
		ConfirmTFAlias   string          `json:"confirm_tf"`
		InvalidateAbove  float64         `json:"invalidate_above"`
		InvalidateBelow  float64         `json:"invalidate_below"`
		PlannedEntry     float64         `json:"planned_entry"`
		PlannedSL        float64         `json:"planned_sl"`
		PlannedTP        float64         `json:"planned_tp"`
		PlannedLeverage  int             `json:"planned_leverage"`
		Status           string          `json:"status"`
		TTLMinutes       int             `json:"ttl_minutes"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	m.Symbol = raw.Symbol
	m.Thesis = raw.Thesis
	m.KeyLevels = parseFlexibleKeyLevels(raw.KeyLevels)
	m.TriggerCond = strings.TrimSpace(raw.TriggerCond)
	if m.TriggerCond == "" {
		m.TriggerCond = strings.TrimSpace(raw.TriggerAlias)
	}
	m.InvalidationCond = strings.TrimSpace(raw.InvalidationCond)
	if m.InvalidationCond == "" {
		m.InvalidationCond = strings.TrimSpace(raw.InvalidAlias)
	}
	switch strings.ToLower(strings.TrimSpace(raw.Bias)) {
	case "long", "bull", "bullish":
		m.Bias = "long"
	case "short", "bear", "bearish":
		m.Bias = "short"
	case "neutral":
		m.Bias = "neutral"
	}
	m.SetupType = strings.ToLower(strings.TrimSpace(raw.SetupType))
	m.WatchAbove = sanitizeWatchPrice(raw.WatchAbove)
	m.WatchBelow = sanitizeWatchPrice(raw.WatchBelow)
	m.WatchZoneLow = sanitizeWatchPrice(raw.WatchZoneLow)
	m.WatchZoneHigh = sanitizeWatchPrice(raw.WatchZoneHigh)
	if m.WatchZoneLow > 0 && m.WatchZoneHigh > 0 && m.WatchZoneLow > m.WatchZoneHigh {
		m.WatchZoneLow, m.WatchZoneHigh = m.WatchZoneHigh, m.WatchZoneLow
	}
	tf := strings.ToLower(strings.TrimSpace(raw.ConfirmTimeframe))
	if tf == "" {
		tf = strings.ToLower(strings.TrimSpace(raw.ConfirmTFAlias))
	}
	switch tf {
	case "1m", "5m", "15m", "30m", "1h", "4h":
		m.ConfirmTimeframe = tf
	}
	m.InvalidateAbove = sanitizeWatchPrice(raw.InvalidateAbove)
	m.InvalidateBelow = sanitizeWatchPrice(raw.InvalidateBelow)
	m.PlannedEntry = sanitizeWatchPrice(raw.PlannedEntry)
	m.PlannedSL = sanitizeWatchPrice(raw.PlannedSL)
	m.PlannedTP = sanitizeWatchPrice(raw.PlannedTP)
	if raw.PlannedLeverage > 0 && raw.PlannedLeverage <= 200 {
		m.PlannedLeverage = raw.PlannedLeverage
	}
	m.Status = raw.Status
	m.TTLMinutes = raw.TTLMinutes
	return nil
}

func sanitizeWatchPrice(v float64) float64 {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func parseFlexibleKeyLevels(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil {
		return strings.TrimSpace(asStr)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var asSlice []any
	if err := dec.Decode(&asSlice); err == nil {
		parts := make([]string, 0, len(asSlice))
		for _, item := range asSlice {
			if num, ok := item.(json.Number); ok {
				parts = append(parts, num.String())
			} else {
				parts = append(parts, fmt.Sprintf("%v", item))
			}
		}
		return strings.Join(parts, ",")
	}
	return strings.Trim(trimmed, `"`)
}

func capRunes(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if maxLen <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen])
}

var reMemoryTag = regexp.MustCompile(`(?s)<memory>(.*?)</memory>`)

func extractMemoryUpdates(response string) []MemoryUpdate {
	match := reMemoryTag.FindStringSubmatch(response)
	if len(match) < 2 {
		return nil
	}
	raw := strings.TrimSpace(match[1])
	raw = strings.TrimPrefix(raw, "```json")
	raw = strings.TrimPrefix(raw, "```")
	raw = strings.TrimSuffix(raw, "```")
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	raw = sanitizeDecisionJSON(raw)
	if strings.HasPrefix(raw, "{") && strings.HasSuffix(raw, "}") {
		raw = "[" + raw + "]"
	}
	var parsed []MemoryUpdate
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		logger.Warnf("⚠️ Ignoring malformed <memory> block: %v", err)
		return nil
	}
	out := make([]MemoryUpdate, 0, min(len(parsed), maxMemoryUpdatesPerCycle))
	for _, item := range parsed {
		item.Symbol = strings.TrimSpace(item.Symbol)
		item.Status = strings.ToLower(strings.TrimSpace(item.Status))
		item.Thesis = strings.TrimSpace(item.Thesis)
		if item.Status == store.MemoryStatusInvalidated {
			if item.Symbol == "" {
				continue
			}
			out = append(out, item)
			if len(out) >= maxMemoryUpdatesPerCycle {
				break
			}
			continue
		}
		item.Status = store.MemoryStatusActive
		if item.Thesis == "" {
			continue
		}
		item.Thesis = capRunes(item.Thesis, 240)
		item.KeyLevels = capRunes(item.KeyLevels, 240)
		item.TriggerCond = capRunes(item.TriggerCond, 240)
		item.InvalidationCond = capRunes(item.InvalidationCond, 240)
		item.SetupType = capRunes(item.SetupType, 48)
		if item.TTLMinutes <= 0 {
			item.TTLMinutes = defaultMemoryTTLMinutes
		}
		if item.TTLMinutes > maxMemoryTTLMinutes {
			item.TTLMinutes = maxMemoryTTLMinutes
		}
		out = append(out, item)
		if len(out) >= maxMemoryUpdatesPerCycle {
			break
		}
	}
	return out
}

// DecisionLoop is the model-loop boundary of one decision cycle. The default
// runs in-process through harness.RunLoop; the normal trader supplies a loop
// that submits the same request to the independent Harness process, so the
// upstream connection survives an API replacement. Repair is optional: a
// remote loop leaves it nil because a repair turn must be a separately
// deduplicated paid step, not a hidden second call.
type DecisionLoop struct {
	Run    func(ctx context.Context, cfg harness.LoopConfig) (harness.LoopResult, error)
	Repair func(ctx context.Context, cfg harness.LoopConfig) (harness.LoopResult, error)
	// Remote means the loop runs in the independent Harness process. Its
	// usage evidence comes from the durable loop result, never from the local
	// backend model client.
	Remote bool
}

// InProcessDecisionLoop is the default bounded loop used by the kernel tests
// and by callers that have no independent Harness process.
func InProcessDecisionLoop() DecisionLoop {
	return DecisionLoop{
		Run: harness.RunLoop,
		Repair: func(ctx context.Context, cfg harness.LoopConfig) (harness.LoopResult, error) {
			if cfg.Caller == nil {
				return harness.LoopResult{}, fmt.Errorf("decision repair caller is required")
			}
			started := time.Now()
			req := &mcp.Request{
				Messages: cfg.Messages, Tools: cfg.Tools, ToolChoice: "none", Ctx: ctx,
				MaxTokens: intPtr(cfg.OutputBudget),
			}
			resp, err := cfg.Caller.CallWithRequestFull(req)
			if cfg.OnRound != nil {
				cfg.OnRound(harness.RoundRecord{
					Round: 1, Resp: resp, Err: err, StartedAt: started, Duration: time.Since(started),
				})
			}
			out := harness.LoopResult{Rounds: []harness.RoundRecord{{
				Round: 1, Resp: resp, Err: err, StartedAt: started, Duration: time.Since(started),
			}}}
			if resp != nil {
				out.FinalContent = resp.Content
				out.LastRawContent = resp.Content
				if resp.Usage != nil && resp.Usage.Present {
					out.Tokens = resp.Usage.TotalTokens
					if out.Tokens <= 0 {
						out.Tokens = resp.Usage.PromptTokens + resp.Usage.CompletionTokens
					}
				} else {
					out.Tokens = harness.EstimateMessagesTokens(cfg.Messages) + len(resp.Content)/4
				}
			}
			if err != nil {
				out.CallErr = err
			}
			return out, err
		},
	}
}

func intPtr(value int) *int {
	if value <= 0 {
		return nil
	}
	return &value
}

// RunDecisionHarness executes the single bounded trading-agent decision loop.
// Routine cycles exit in 1 round with structured WAIT; complex setups may call
// closed-set read-only forensic tools (in parallel per round with per-cycle deduplication)
// before emitting proposals. Any budget stop converges safely to conservative wait
// (no new opens) with complete telemetry.
func RunDecisionHarness(ctx *Context, mcpClient mcp.AIClient, engine *StrategyEngine, variant string, budget HarnessBudget) (*FullDecision, error) {
	return RunDecisionHarnessWithLoop(ctx, mcpClient, engine, variant, budget, InProcessDecisionLoop())
}

// RunDecisionHarnessWithLoop is RunDecisionHarness with an explicit model-loop
// boundary. Everything else (prompt rendering, tool registry, parsing, wait
// convergence) is shared, so the normal trader and the in-process loop cannot
// drift.
func RunDecisionHarnessWithLoop(ctx *Context, mcpClient mcp.AIClient, engine *StrategyEngine, variant string, budget HarnessBudget, loop DecisionLoop) (*FullDecision, error) {
	if ctx == nil {
		return nil, fmt.Errorf("context is nil")
	}
	if loop.Run == nil {
		return nil, fmt.Errorf("decision loop is required")
	}
	if engine == nil {
		defaultConfig := store.GetDefaultStrategyConfig("en")
		engine = NewStrategyEngine(&defaultConfig)
	}
	budget = budget.normalized()

	// Clamp a copy: the engine's config is shared with the watchpoint monitor,
	// which reads the strategy type while this loop runs.
	engineConfig := *engine.GetConfig()
	engineConfig.ClampLimits()

	if len(ctx.MarketDataMap) == 0 {
		if err := fetchMarketDataForDecision(ctx, engine); err != nil {
			return nil, fmt.Errorf("failed to fetch market data: %w", err)
		}
	}
	pruneCandidateCoinsWithoutMarketData(ctx)

	if decisionSkippable(ctx) {
		logger.Warnf("⚠️ No market data and no positions to manage; skipping the AI call this cycle")
		return &FullDecision{
			Decisions:     []Decision{},
			Timestamp:     time.Now(),
			SkippedReason: "no market data and no positions to manage",
		}, nil
	}

	riskConfig := engine.GetRiskControlConfig()
	systemPrompt := engine.BuildSystemPrompt(ctx.Account.Principal, variant)
	userPrompt := RenderCompactUserPrompt(ctx, &engineConfig, ctx.Memories, budget.CompactRecentBars)

	promptBudget, err := CheckPromptBudget(mcpClient, systemPrompt, userPrompt)
	if err != nil {
		logger.Errorf("🚫 AI prompt rejected: %v", err)
		return &FullDecision{
			SystemPrompt:        systemPrompt,
			UserPrompt:          userPrompt,
			PromptInputTokens:   promptBudget.InputTokens,
			PromptOutputBudget:  promptBudget.OutputBudget,
			PromptContextWindow: promptBudget.ContextWindow,
			// The summary was rendered but nothing was sent (AC-10/AC-11).
			MarketReference: ctx.MarketReferenceSummary.Audit(),
		}, err
	}
	if promptBudget.OutputCapped {
		logger.Infof("⚠️  AI output budget capped: desired %d -> effective %d (model max %d / AI_MAX_TOKENS); thinking and reply share the effective budget",
			promptBudget.DesiredOutputBudget, promptBudget.OutputBudget, promptBudget.MaxOutputTokens)
	}
	logger.Infof("🧮 AI compact prompt budget: %d input + %d output / %d context (%d%%) — %s/%s",
		promptBudget.InputTokens, promptBudget.OutputBudget, promptBudget.ContextWindow, promptBudget.UsagePercent(),
		promptBudget.Provider, promptBudget.Model)

	registry := NewReadOnlyToolRegistry(ReadOnlyToolDeps{
		Context:         ctx,
		MarketReference: ctx.MarketReference,
		Memories:        ctx.Memories,
		RecentDecisions: ctx.RecentDecisions,
		Principal:       ctx.Account.Principal,
		PositionPercent: riskConfig.PositionPercent,
		BTCETHLeverage:  riskConfig.BTCETHMaxLeverage,
		AltcoinLeverage: riskConfig.AltcoinMaxLeverage,
		IsCrossMargin:   ctx.IsCrossMargin,
	})
	toolDefs := registry.Definitions()

	messages := []mcp.Message{
		mcp.NewSystemMessage(systemPrompt),
		mcp.NewUserMessage(userPrompt),
	}

	loopStart := time.Now()
	deadline := loopStart.Add(budget.WallTimeout)
	if !ctx.DecisionStartedAt.IsZero() {
		deadline = ctx.DecisionStartedAt.Add(budget.WallTimeout)
	}
	wallCtx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()

	usage := &ModelUsage{
		CallID:      fmt.Sprintf("call_%d", loopStart.UTC().UnixNano()),
		StartedAt:   loopStart.UTC(),
		UsageSource: "unavailable",
	}
	if embedder, ok := mcpClient.(mcp.ClientEmbedder); ok {
		base := embedder.BaseClient()
		usage.Provider = base.Provider
		usage.Model = base.Model
		usage.GatewayURL = base.BaseURL
	}

	summary := &store.HarnessRunSummary{
		CompactInputChars: len(userPrompt),
	}
	var toolTrace []store.ToolTraceEntry
	var finalContent string
	var lastRawContent string
	budgetStopReason := ""
	budgetEstimateTokens := 0
	nextAttemptIdx := 1

	buildBase := func(raw string, durMs int64, decisions []Decision) *FullDecision {
		return &FullDecision{
			SystemPrompt:        systemPrompt,
			UserPrompt:          userPrompt,
			RawResponse:         raw,
			Decisions:           decisions,
			Timestamp:           time.Now(),
			AIRequestDurationMs: durMs,
			ModelUsage:          usage,
			ToolTrace:           toolTrace,
			HarnessSummary:      summary,
			PromptInputTokens:   promptBudget.InputTokens,
			PromptOutputBudget:  promptBudget.OutputBudget,
			PromptContextWindow: promptBudget.ContextWindow,
			MarketReference:     ctx.MarketReferenceSummary.Audit(),
		}
	}

	effectiveMaxTotalTokens := budget.MaxTotalTokens
	if promptBudget.ContextWindow > 0 {
		windowCap := promptBudget.ContextWindow * budget.MaxRounds
		if windowCap > 0 && effectiveMaxTotalTokens > windowCap {
			effectiveMaxTotalTokens = windowCap
		}
	}

	loopResult, loopErr := loop.Run(wallCtx, harness.LoopConfig{
		Budget: harness.Budget{
			MaxRounds:      budget.MaxRounds,
			MaxToolCalls:   budget.MaxToolCalls,
			MaxTotalTokens: effectiveMaxTotalTokens,
			WallTimeout:    budget.WallTimeout,
		},
		Deadline:     deadline,
		Messages:     messages,
		Tools:        toolDefs,
		ToolChoice:   "auto",
		Caller:       mcpClient,
		OutputBudget: promptBudget.OutputBudget,
		Summarize:    summarizeToolOutput,
		ExecuteTool: func(ctx context.Context, round int, call mcp.ToolCall) (string, harness.ToolTrace) {
			payload, entry := registry.Execute(ctx, round, call)
			return payload, harness.ToolTrace{
				ToolCallID: entry.ToolCallID, Round: entry.Round, ToolName: entry.ToolName,
				Arguments: entry.Arguments, ResultSummary: entry.ResultSummary, Truncated: entry.Truncated,
				DurationMs: entry.DurationMs, Error: entry.Error, Timestamp: entry.Timestamp,
			}
		},
		OnRound: func(record harness.RoundRecord) {
			if record.Round > summary.Rounds {
				summary.Rounds = record.Round
			}
			var roundUsage *ModelUsage
			if loop.Remote {
				roundUsage = &ModelUsage{
					Attempts: 1, StartedAt: record.StartedAt.UTC(),
					EndedAt:    record.StartedAt.Add(record.Duration).UTC(),
					DurationMs: record.Duration.Milliseconds(),
				}
			} else {
				roundUsage = captureModelUsage(mcpClient, record.StartedAt, record.Duration)
			}
			mergeRoundUsage(usage, summary, record.Resp, roundUsage, &nextAttemptIdx)
		},
	})
	if loopErr != nil {
		return buildBase(lastRawContent, time.Since(loopStart).Milliseconds(), []Decision{safeWaitDecision(loopErr.Error())}), loopErr
	}
	messages = loopResult.Messages
	finalContent = loopResult.FinalContent
	lastRawContent = loopResult.LastRawContent
	budgetEstimateTokens = loopResult.Tokens
	summary.ToolCalls = loopResult.ToolCalls
	for _, trace := range loopResult.Trace {
		toolTrace = append(toolTrace, store.ToolTraceEntry{
			ToolCallID: trace.ToolCallID, Round: trace.Round, ToolName: trace.ToolName,
			Arguments: trace.Arguments, ResultSummary: trace.ResultSummary, Truncated: trace.Truncated,
			DurationMs: trace.DurationMs, Error: trace.Error, Timestamp: trace.Timestamp,
		})
	}
	budgetStopReason = loopResult.BudgetStopReason
	wallTimedOut := loopResult.WallTimedOut
	summary.TaskID = loopResult.TaskID
	summary.ConnectionID = loopResult.ConnectionID
	summary.CycleKey = loopResult.CycleKey
	summary.TaskDeadline = loopResult.TaskDeadline
	summary.TaskCompletedAt = loopResult.TaskCompletedAt
	summary.UpstreamAccepts = loopResult.UpstreamAccepts
	summary.OfflineSeq = loopResult.OfflineSeq

	if loopResult.CallErr != nil {
		callErr := loopResult.CallErr
		usage.EndedAt = time.Now().UTC()
		usage.DurationMs = time.Since(loopStart).Milliseconds()
		usage.ErrorMessage = callErr.Error()
		summary.DurationMs = usage.DurationMs
		stopReason := classifyModelCallError(callErr, wallCtx.Err())
		summary.BudgetStopReason = stopReason
		summary.DecisionKind = "failed"
		attempts := usage.Attempts
		if attempts <= 0 {
			attempts = 1
		}
		errSummary := fmt.Sprintf("AI API call failed (%s, after %d attempt(s)): %v", stopReason, attempts, callErr)
		logger.Infof("🧠 Harness summary: rounds=%d tools=%d attempts=%d in=%d cached=%d out=%d reason=%d chars=%d dur=%dms kind=%s stop=%s",
			summary.Rounds, summary.ToolCalls, attempts, summary.PromptTokens, summary.CachedTokens,
			summary.CompletionTokens, summary.ReasoningTokens, summary.CompactInputChars, summary.DurationMs,
			summary.DecisionKind, summary.BudgetStopReason)
		return buildBase(lastRawContent, usage.DurationMs, []Decision{safeWaitDecision(errSummary)}),
			fmt.Errorf("AI API call failed (%s, after %d attempt(s)): %w", stopReason, attempts, callErr)
	}

	totalDur := time.Since(loopStart)
	usage.EndedAt = time.Now().UTC()
	usage.DurationMs = totalDur.Milliseconds()
	summary.DurationMs = totalDur.Milliseconds()

	if budgetStopReason != "" {
		summary.BudgetStopReason = budgetStopReason
		if wallTimedOut {
			summary.DecisionKind = "failed"
			res := buildBase(lastRawContent, totalDur.Milliseconds(), []Decision{safeWaitDecision("harness budget reached: wall_timeout")})
			res.CoTTrace = fmt.Sprintf("Harness timed out after %d round(s) and %d tool call(s); no new positions opened.", summary.Rounds, summary.ToolCalls)
			return res, fmt.Errorf("harness wall timeout after %d round(s)", summary.Rounds)
		}
		summary.DecisionKind = "wait"
		res := buildBase(lastRawContent, totalDur.Milliseconds(), []Decision{safeWaitDecision("harness budget reached: " + budgetStopReason)})
		res.CoTTrace = fmt.Sprintf("Harness stopped safely (%s) after %d round(s) and %d tool call(s); no new positions opened.", budgetStopReason, summary.Rounds, summary.ToolCalls)
		return res, nil
	}

	sizing := DecisionSizing{
		Principal:        ctx.Account.Principal,
		PositionPercent:  riskConfig.PositionPercent,
		BTCETHLeverage:   riskConfig.BTCETHMaxLeverage,
		AltcoinLeverage:  riskConfig.AltcoinMaxLeverage,
		Prices:           marketPrices(ctx),
		Positions:        ctx.Positions,
		ClosedStructures: closedBarStructures(ctx),
	}
	decision, parseErr := parseFullDecisionResponse(finalContent, sizing)
	preRepairContent := finalContent
	repairUsed := false

	runRepair := func(repairMessages []mcp.Message) (harness.LoopResult, error) {
		remaining := effectiveMaxTotalTokens - usage.TotalTokens
		if remaining <= 0 || time.Until(deadline) <= 0 ||
			(promptBudget.OutputBudget > 0 && remaining < promptBudget.OutputBudget) {
			return harness.LoopResult{}, fmt.Errorf("repair budget is exhausted")
		}
		repairBudget := harness.Budget{
			MaxRounds: 1, MaxToolCalls: 1, MaxTotalTokens: remaining,
			WallTimeout: budget.WallTimeout, OutputBudget: promptBudget.OutputBudget,
		}
		return loop.Repair(wallCtx, harness.LoopConfig{
			Budget: repairBudget, Deadline: deadline, Messages: repairMessages,
			Tools: toolDefs, ToolChoice: "none", Caller: mcpClient,
			OutputBudget: promptBudget.OutputBudget,
			OnRound: func(record harness.RoundRecord) {
				summary.Rounds++
				var roundUsage *ModelUsage
				if loop.Remote {
					roundUsage = &ModelUsage{
						Attempts: 1, StartedAt: record.StartedAt.UTC(),
						EndedAt:    record.StartedAt.Add(record.Duration).UTC(),
						DurationMs: record.Duration.Milliseconds(),
					}
				} else {
					roundUsage = captureModelUsage(mcpClient, record.StartedAt, record.Duration)
				}
				mergeRoundUsage(usage, summary, record.Resp, roundUsage, &nextAttemptIdx)
			},
		})
	}
	applyRepairResult := func(out harness.LoopResult) {
		budgetEstimateTokens += out.Tokens
		if !loop.Remote || out.TaskID == "" {
			return
		}
		summary.RepairTaskID = out.TaskID
		summary.RepairConnectionID = out.ConnectionID
		summary.RepairOfflineSeq = out.OfflineSeq
		summary.UpstreamAccepts += out.UpstreamAccepts
	}

	// One bounded format-repair turn when <decision> JSON syntax was malformed/truncated
	// and wall/token/round budget remains.
	if loop.Repair != nil && parseErr != nil && strings.Contains(parseErr.Error(), "failed to extract decisions") &&
		strings.TrimSpace(finalContent) != "" &&
		summary.Rounds < budget.MaxRounds &&
		budgetEstimateTokens < effectiveMaxTotalTokens &&
		wallCtx.Err() == nil &&
		time.Until(deadline) > 10*time.Second {
		repairUsed = true
		logger.Warnf("⚠️ Decision JSON malformed (%v); issuing 1 bounded format-repair turn", parseErr)
		repairMessages := append(messages,
			mcp.Message{Role: "assistant", Content: finalContent},
			mcp.NewUserMessage("Your previous <decision> block was malformed or incomplete JSON ("+parseErr.Error()+"). Re-output ONLY valid `<decision>[...]</decision>` (and optional `<memory>[...]</memory>`) using pure JSON numbers without expressions or trailing commas. Do NOT call any tools."),
		)
		repairOut, repairErr := runRepair(repairMessages)
		applyRepairResult(repairOut)
		if repairErr == nil && strings.TrimSpace(repairOut.FinalContent) != "" {
			repairedDecision, repairedErr := parseFullDecisionResponse(repairOut.FinalContent, sizing)
			if repairedErr == nil && repairedDecision != nil {
				if repairedDecision.CoTTrace == "" && decision != nil {
					repairedDecision.CoTTrace = decision.CoTTrace
				}
				finalContent = repairOut.FinalContent
				decision = repairedDecision
				parseErr = nil
				logger.Infof("✓ Bounded format-repair turn succeeded")
			} else if repairedDecision != nil && repairedErr != nil && !strings.Contains(repairedErr.Error(), "failed to extract decisions") {
				// JSON syntax was repaired, and semantic validation rejected the decisions — surface the true rejection trace.
				if repairedDecision.CoTTrace == "" && decision != nil {
					repairedDecision.CoTTrace = decision.CoTTrace
				}
				finalContent = repairOut.FinalContent
				decision = repairedDecision
				parseErr = repairedErr
				logger.Infof("✓ Bounded format-repair turn fixed JSON syntax (semantic validation returned: %v)", repairedErr)
			}
		}
		totalDur = time.Since(loopStart)
		usage.EndedAt = time.Now().UTC()
		usage.DurationMs = totalDur.Milliseconds()
		summary.DurationMs = totalDur.Milliseconds()
	}

	// One bounded semantic self-correction turn when ALL proposed decisions were rejected by deterministic
	// risk/structure validation (e.g., SL slightly exceeding 2% cap or wrong closed_at timestamp) and budget remains.
	// The repaired output MUST still pass the exact same parseFullDecisionResponse validation — zero guard relaxation.
	if loop.Repair != nil && !repairUsed && parseErr != nil && strings.Contains(parseErr.Error(), "decision validation failed") &&
		decision != nil && len(decision.Rejected) > 0 &&
		strings.TrimSpace(finalContent) != "" &&
		summary.Rounds < budget.MaxRounds &&
		budgetEstimateTokens < effectiveMaxTotalTokens &&
		wallCtx.Err() == nil &&
		time.Until(deadline) > 10*time.Second {
		hint := buildSemanticRepairPrompt(decision.Rejected, sizing)
		logger.Warnf("⚠️ All %d decision(s) failed deterministic validation; issuing 1 bounded semantic self-correction turn", len(decision.Rejected))
		repairMessages := append(messages,
			mcp.Message{Role: "assistant", Content: finalContent},
			mcp.NewUserMessage(hint),
		)
		repairOut, repairErr := runRepair(repairMessages)
		applyRepairResult(repairOut)
		if repairErr == nil && strings.TrimSpace(repairOut.FinalContent) != "" {
			repairedDecision, repairedErr := parseFullDecisionResponse(repairOut.FinalContent, sizing)
			if repairedErr == nil && repairedDecision != nil {
				if repairedDecision.CoTTrace == "" {
					repairedDecision.CoTTrace = decision.CoTTrace
				}
				finalContent = repairOut.FinalContent
				decision = repairedDecision
				parseErr = nil
				logger.Infof("✓ Bounded semantic self-correction turn succeeded (%d valid decision(s))", len(decision.Decisions))
			}
		}
		totalDur = time.Since(loopStart)
		usage.EndedAt = time.Now().UTC()
		usage.DurationMs = totalDur.Milliseconds()
		summary.DurationMs = totalDur.Milliseconds()
	}

	if decision != nil {
		decision.Timestamp = time.Now()
		decision.SystemPrompt = systemPrompt
		decision.UserPrompt = userPrompt
		decision.AIRequestDurationMs = totalDur.Milliseconds()
		decision.RawResponse = finalContent
		decision.ModelUsage = usage
		decision.ToolTrace = toolTrace
		decision.MemoryUpdates = extractMemoryUpdates(finalContent)
		if len(decision.MemoryUpdates) == 0 && preRepairContent != finalContent {
			decision.MemoryUpdates = extractMemoryUpdates(preRepairContent)
		}
		decision.PromptInputTokens = promptBudget.InputTokens
		decision.PromptOutputBudget = promptBudget.OutputBudget
		decision.PromptContextWindow = promptBudget.ContextWindow
		decision.MarketReference = ctx.MarketReferenceSummary.Audit()
		if parseErr != nil {
			summary.DecisionKind = "failed"
		} else {
			summary.DecisionKind = classifyDecisionKind(decision.Decisions)
		}
		decision.HarnessSummary = summary
		logger.Infof("🧠 Harness summary: rounds=%d tools=%d attempts=%d in=%d cached=%d out=%d reason=%d chars=%d dur=%dms kind=%s stop=%s",
			summary.Rounds, summary.ToolCalls, usage.Attempts, summary.PromptTokens, summary.CachedTokens,
			summary.CompletionTokens, summary.ReasoningTokens, summary.CompactInputChars, summary.DurationMs,
			summary.DecisionKind, summary.BudgetStopReason)
	}

	if parseErr != nil {
		return decision, fmt.Errorf("failed to parse AI response: %w", parseErr)
	}
	return decision, nil
}

func buildSemanticRepairPrompt(rejected []RejectedDecision, sizing DecisionSizing) string {
	var sb strings.Builder
	sb.WriteString("Your previous <decision> failed deterministic validation and was rejected:\n")
	notional, _ := openNotional(sizing.Principal, sizing.PositionPercent)
	maxLoss := sizing.Principal * MaxLossPercentOfPrincipal / 100
	for _, r := range rejected {
		sb.WriteString(fmt.Sprintf("- [%s %s] %s", r.Symbol, r.Action, r.Reason))
		sym := normalizeClosedBarSymbol(r.Symbol)
		if px, ok := currentPrice(sizing.Prices, sym); ok && notional > 0 && maxLoss > 0 {
			maxSLDist := maxLoss / notional
			if r.Action == "open_long" {
				sb.WriteString(fmt.Sprintf(" (hint: current=%.6g, safe_sl>=%.6g)", px, px*(1-maxSLDist*0.95)))
			} else if r.Action == "open_short" {
				sb.WriteString(fmt.Sprintf(" (hint: current=%.6g, safe_sl<=%.6g)", px, px*(1+maxSLDist*0.95)))
			}
		}
		if tfs, ok := sizing.ClosedStructures[sym]; ok {
			if ev, ok15 := tfs[DefaultStructureTimeframe]; ok15 && ev.CloseTimeMs > 0 {
				sb.WriteString(fmt.Sprintf(" (verified_15m_closed_at=%s)", time.UnixMilli(ev.CloseTimeMs).UTC().Format(time.RFC3339)))
			}
		}
		sb.WriteByte('\n')
	}
	sb.WriteString("Re-output ONLY valid `<decision>[...]</decision>` (and optional `<memory>[...]</memory>`): either adjust the rejected parameters strictly inside the deterministic bounds above if the setup still has strong R:R, OR emit `{\"symbol\":\"ALL\",\"action\":\"wait\",\"reasoning\":\"...\"}`. Do NOT call any tools.")
	return sb.String()
}

func classifyModelCallError(callErr, wallErr error) string {
	if wallErr != nil {
		return "wall_timeout"
	}
	if callErr == nil {
		return "model_error"
	}
	var upstreamErr *mcp.UpstreamError
	if errors.As(callErr, &upstreamErr) {
		switch {
		case upstreamErr.StatusCode == 429:
			return "rate_limit"
		case upstreamErr.StatusCode >= 500:
			return "upstream_5xx"
		default:
			return "model_error"
		}
	}
	var transportErr *mcp.TransportError
	if errors.As(callErr, &transportErr) {
		if transportErr.Code == mcp.CodeModelUpstreamTimeout {
			return "upstream_timeout"
		}
		return "model_error"
	}
	lower := strings.ToLower(callErr.Error())
	switch {
	case strings.Contains(lower, "client.timeout"),
		strings.Contains(lower, "context deadline exceeded"),
		strings.Contains(lower, "awaiting headers"),
		strings.Contains(lower, "timeout"):
		return "upstream_timeout"
	case strings.Contains(lower, "status 429"),
		strings.Contains(lower, "rate_limit"):
		return "rate_limit"
	case strings.Contains(lower, "status 500"),
		strings.Contains(lower, "status 502"),
		strings.Contains(lower, "status 503"),
		strings.Contains(lower, "status 504"),
		strings.Contains(lower, "status 520"),
		strings.Contains(lower, "status 524"):
		return "upstream_5xx"
	default:
		return "model_error"
	}
}

func safeWaitDecision(reason string) Decision {
	return Decision{
		Symbol:    "ALL",
		Action:    "wait",
		Reasoning: reason,
	}
}

func classifyDecisionKind(decisions []Decision) string {
	for _, d := range decisions {
		a := strings.ToLower(strings.TrimSpace(d.Action))
		if a != "" && a != "wait" && a != "hold" {
			return "acted"
		}
	}
	return "wait"
}

func mergeRoundUsage(agg *ModelUsage, summary *store.HarnessRunSummary, resp *mcp.LLMResponse, round *ModelUsage, nextAttempt *int) {
	if round != nil {
		agg.Attempts += round.Attempts
		if round.RequestID != "" {
			agg.RequestID = round.RequestID
		}
		if round.FinishReason != "" {
			agg.FinishReason = round.FinishReason
		}
		if round.ErrorMessage != "" {
			agg.ErrorMessage = round.ErrorMessage
		}
		for _, detail := range round.AttemptDetails {
			d := detail
			d.Attempt = *nextAttempt
			*nextAttempt++
			agg.AttemptDetails = append(agg.AttemptDetails, d)
		}
		if round.UsagePresent {
			agg.UsagePresent = true
			agg.UsageSource = "provider"
			agg.PromptTokens += round.PromptTokens
			agg.CompletionTokens += round.CompletionTokens
			agg.TotalTokens += round.TotalTokens
			agg.ReasoningTokens += round.ReasoningTokens
			agg.CachedTokens += round.CachedTokens
			agg.RawUsageSummary = round.RawUsageSummary
		}
	}
	if (round == nil || !round.UsagePresent) && resp != nil && resp.Usage != nil && resp.Usage.Present {
		agg.UsagePresent = true
		agg.UsageSource = "provider"
		agg.PromptTokens += resp.Usage.PromptTokens
		agg.CompletionTokens += resp.Usage.CompletionTokens
		agg.TotalTokens += resp.Usage.TotalTokens
		agg.ReasoningTokens += resp.Usage.ReasoningTokens
		agg.CachedTokens += resp.Usage.CachedTokens
		agg.RawUsageSummary = resp.Usage.RawSummary
		if resp.RequestID != "" {
			agg.RequestID = resp.RequestID
		}
		if resp.FinishReason != "" {
			agg.FinishReason = resp.FinishReason
		}
	}
	summary.PromptTokens = agg.PromptTokens
	summary.CompletionTokens = agg.CompletionTokens
	summary.TotalTokens = agg.TotalTokens
	summary.ReasoningTokens = agg.ReasoningTokens
	summary.CachedTokens = agg.CachedTokens
}
