package kernel

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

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
	DefaultHarnessMaxToolCalls   = 6
	DefaultHarnessMaxTotalTokens = 32000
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
type MemoryUpdate struct {
	Symbol           string `json:"symbol,omitempty"`
	Thesis           string `json:"thesis"`
	KeyLevels        string `json:"key_levels,omitempty"`
	TriggerCond      string `json:"trigger_cond,omitempty"`
	InvalidationCond string `json:"invalidation_cond,omitempty"`
	Status           string `json:"status,omitempty"` // active (default) | invalidated
	TTLMinutes       int    `json:"ttl_minutes,omitempty"`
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

// RunDecisionHarness executes the single bounded trading-agent decision loop.
// Routine cycles exit in 1 round with structured WAIT; complex setups may call
// closed-set read-only forensic tools before emitting proposals. Any budget stop
// converges safely to conservative wait (no new opens) with complete telemetry.
func RunDecisionHarness(ctx *Context, mcpClient mcp.AIClient, engine *StrategyEngine, variant string, budget HarnessBudget) (*FullDecision, error) {
	if ctx == nil {
		return nil, fmt.Errorf("context is nil")
	}
	if engine == nil {
		defaultConfig := store.GetDefaultStrategyConfig("en")
		engine = NewStrategyEngine(&defaultConfig)
	}
	budget = budget.normalized()

	engineConfig := engine.GetConfig()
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
	userPrompt := RenderCompactUserPrompt(ctx, engineConfig, ctx.Memories, budget.CompactRecentBars)

	promptBudget, err := CheckPromptBudget(mcpClient, systemPrompt, userPrompt)
	if err != nil {
		logger.Errorf("🚫 AI prompt rejected: %v", err)
		return &FullDecision{
			SystemPrompt:        systemPrompt,
			UserPrompt:          userPrompt,
			PromptInputTokens:   promptBudget.InputTokens,
			PromptOutputBudget:  promptBudget.OutputBudget,
			PromptContextWindow: promptBudget.ContextWindow,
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
		Memories:        ctx.Memories,
		RecentDecisions: ctx.RecentDecisions,
	})
	toolDefs := registry.Definitions()

	messages := []mcp.Message{
		mcp.NewSystemMessage(systemPrompt),
		mcp.NewUserMessage(userPrompt),
	}

	loopStart := time.Now()
	wallCtx, cancel := context.WithTimeout(context.Background(), budget.WallTimeout)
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
		}
	}

	wallTimedOut := false
	for round := 1; round <= budget.MaxRounds; round++ {
		if wallCtx.Err() != nil {
			budgetStopReason = "wall_timeout"
			wallTimedOut = true
			break
		}
		if budgetEstimateTokens >= budget.MaxTotalTokens {
			budgetStopReason = "max_total_tokens"
			break
		}

		req := &mcp.Request{
			Messages:   messages,
			Tools:      toolDefs,
			ToolChoice: "auto",
			Ctx:        wallCtx,
		}
		roundStart := time.Now()
		resp, callErr := mcpClient.CallWithRequestFull(req)
		roundDur := time.Since(roundStart)
		summary.Rounds = round

		roundUsage := captureModelUsage(mcpClient, roundStart, roundDur)
		mergeRoundUsage(usage, summary, resp, roundUsage, &nextAttemptIdx)

		if callErr != nil {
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

		if resp == nil {
			resp = &mcp.LLMResponse{}
		}
		if resp.Usage != nil && resp.Usage.Present {
			roundTok := resp.Usage.TotalTokens
			if roundTok <= 0 {
				roundTok = resp.Usage.PromptTokens + resp.Usage.CompletionTokens
			}
			budgetEstimateTokens += roundTok
		} else {
			budgetEstimateTokens += estimateMessagesTokens(messages) + len(resp.Content)/4
		}
		if resp.Content != "" {
			lastRawContent = resp.Content
		}

		if len(resp.ToolCalls) == 0 {
			finalContent = resp.Content
			break
		}

		messages = append(messages, mcp.Message{
			Role:              "assistant",
			Content:           resp.Content,
			ReasoningContent:  resp.ReasoningContent,
			RawThinkingBlocks: resp.RawThinkingBlocks,
			ToolCalls:         resp.ToolCalls,
		})

		for _, call := range resp.ToolCalls {
			if wallCtx.Err() != nil {
				budgetStopReason = "wall_timeout"
				wallTimedOut = true
				break
			}
			if summary.ToolCalls >= budget.MaxToolCalls {
				budgetStopReason = "max_tool_calls"
				toolTrace = append(toolTrace, store.ToolTraceEntry{
					ToolCallID:    call.ID,
					Round:         round,
					ToolName:      call.Function.Name,
					Arguments:     call.Function.Arguments,
					ResultSummary: "blocked: max_tool_calls budget exceeded",
					Error:         "budget_exceeded:max_tool_calls",
					Timestamp:     time.Now().UTC().Format(time.RFC3339),
				})
				break
			}
			payload, entry := registry.Execute(wallCtx, round, call)
			toolTrace = append(toolTrace, entry)
			summary.ToolCalls++
			messages = append(messages, mcp.Message{
				Role:       "tool",
				ToolCallID: call.ID,
				Content:    payload,
			})
		}

		if budgetStopReason != "" {
			break
		}
		if round == budget.MaxRounds {
			budgetStopReason = "max_rounds"
		}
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

	decision, parseErr := parseFullDecisionResponse(finalContent, DecisionSizing{
		Principal:       ctx.Account.Principal,
		PositionPercent: riskConfig.PositionPercent,
		BTCETHLeverage:  riskConfig.BTCETHMaxLeverage,
		AltcoinLeverage: riskConfig.AltcoinMaxLeverage,
		Prices:          marketPrices(ctx),
		Positions:       ctx.Positions,
		ClosedStructures: closedBarStructures(ctx),
	})
	if decision != nil {
		decision.Timestamp = time.Now()
		decision.SystemPrompt = systemPrompt
		decision.UserPrompt = userPrompt
		decision.AIRequestDurationMs = totalDur.Milliseconds()
		decision.RawResponse = finalContent
		decision.ModelUsage = usage
		decision.ToolTrace = toolTrace
		decision.MemoryUpdates = extractMemoryUpdates(finalContent)
		decision.PromptInputTokens = promptBudget.InputTokens
		decision.PromptOutputBudget = promptBudget.OutputBudget
		decision.PromptContextWindow = promptBudget.ContextWindow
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

func estimateMessagesTokens(messages []mcp.Message) int {
	totalChars := 0
	for _, m := range messages {
		totalChars += len(m.Content) + len(m.ReasoningContent)
		for _, tc := range m.ToolCalls {
			totalChars += len(tc.Function.Name) + len(tc.Function.Arguments)
		}
	}
	return totalChars / 4
}

func classifyModelCallError(callErr, wallErr error) string {
	if wallErr != nil {
		return "wall_timeout"
	}
	if callErr == nil {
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
