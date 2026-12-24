package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"sync"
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

func canonicalToolCacheKey(name, argsJSON string) string {
	trimmed := strings.TrimSpace(argsJSON)
	if trimmed == "" {
		return name + ":{}"
	}
	var obj any
	if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
		if norm, err := json.Marshal(obj); err == nil {
			return name + ":" + string(norm)
		}
	}
	return name + ":" + trimmed
}

// RunDecisionHarness executes the single bounded trading-agent decision loop.
// Routine cycles exit in 1 round with structured WAIT; complex setups may call
// closed-set read-only forensic tools (in parallel per round with per-cycle deduplication)
// before emitting proposals. Any budget stop converges safely to conservative wait
// (no new opens) with complete telemetry.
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
	toolResultCache := make(map[string]string)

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

	effectiveMaxTotalTokens := budget.MaxTotalTokens
	if promptBudget.ContextWindow > 0 {
		windowCap := promptBudget.ContextWindow * budget.MaxRounds
		if windowCap > 0 && effectiveMaxTotalTokens > windowCap {
			effectiveMaxTotalTokens = windowCap
		}
	}

	wallTimedOut := false
	for round := 1; round <= budget.MaxRounds; round++ {
		if wallCtx.Err() != nil {
			budgetStopReason = "wall_timeout"
			wallTimedOut = true
			break
		}
		if budgetEstimateTokens >= effectiveMaxTotalTokens {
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

		// Determine which calls fit within budget.MaxToolCalls in original order,
		// then execute eligible non-cached calls in parallel and reassemble strictly in order.
		remainingBudget := budget.MaxToolCalls - summary.ToolCalls
		eligibleCount := len(resp.ToolCalls)
		hitToolCap := false
		if eligibleCount > remainingBudget {
			eligibleCount = remainingBudget
			hitToolCap = true
		}

		type toolExecResult struct {
			payload string
			entry   store.ToolTraceEntry
			key     string
			cached  bool
			dupOf   int
		}
		execResults := make([]toolExecResult, eligibleCount)
		firstIndexInRound := make(map[string]int, eligibleCount)
		var wg sync.WaitGroup
		for i := 0; i < eligibleCount; i++ {
			call := resp.ToolCalls[i]
			key := canonicalToolCacheKey(call.Function.Name, call.Function.Arguments)
			if cachedPayload, ok := toolResultCache[key]; ok {
				execResults[i] = toolExecResult{
					payload: cachedPayload,
					entry: store.ToolTraceEntry{
						ToolCallID:    call.ID,
						Round:         round,
						ToolName:      call.Function.Name,
						Arguments:     call.Function.Arguments,
						ResultSummary: "[cached] " + summarizeToolOutput(cachedPayload, 220),
						DurationMs:    0,
						Timestamp:     time.Now().UTC().Format(time.RFC3339),
					},
					key:    key,
					cached: true,
					dupOf:  -1,
				}
				continue
			}
			if prevIdx, exists := firstIndexInRound[key]; exists {
				execResults[i] = toolExecResult{
					key:    key,
					cached: true,
					dupOf:  prevIdx,
				}
				continue
			}
			firstIndexInRound[key] = i
			execResults[i].dupOf = -1
			wg.Add(1)
			go func(idx int, tc mcp.ToolCall, cacheKey string) {
				defer wg.Done()
				payload, entry := registry.Execute(wallCtx, round, tc)
				execResults[idx] = toolExecResult{
					payload: payload,
					entry:   entry,
					key:     cacheKey,
					dupOf:   -1,
				}
			}(i, call, key)
		}
		wg.Wait()

		for i := 0; i < eligibleCount; i++ {
			res := execResults[i]
			if res.dupOf >= 0 {
				orig := execResults[res.dupOf]
				res.payload = orig.payload
				res.entry = store.ToolTraceEntry{
					ToolCallID:    resp.ToolCalls[i].ID,
					Round:         round,
					ToolName:      resp.ToolCalls[i].Function.Name,
					Arguments:     resp.ToolCalls[i].Function.Arguments,
					ResultSummary: "[dedup] " + summarizeToolOutput(orig.payload, 220),
					Error:         orig.entry.Error,
					DurationMs:    0,
					Timestamp:     time.Now().UTC().Format(time.RFC3339),
				}
			} else if !res.cached && res.entry.Error == "" {
				toolResultCache[res.key] = res.payload
			}
			toolTrace = append(toolTrace, res.entry)
			summary.ToolCalls++
			messages = append(messages, mcp.Message{
				Role:       "tool",
				ToolCallID: resp.ToolCalls[i].ID,
				Content:    res.payload,
			})
		}

		if wallCtx.Err() != nil {
			budgetStopReason = "wall_timeout"
			wallTimedOut = true
			break
		}
		if hitToolCap {
			budgetStopReason = "max_tool_calls"
			blockedCall := resp.ToolCalls[eligibleCount]
			toolTrace = append(toolTrace, store.ToolTraceEntry{
				ToolCallID:    blockedCall.ID,
				Round:         round,
				ToolName:      blockedCall.Function.Name,
				Arguments:     blockedCall.Function.Arguments,
				ResultSummary: "blocked: max_tool_calls budget exceeded",
				Error:         "budget_exceeded:max_tool_calls",
				Timestamp:     time.Now().UTC().Format(time.RFC3339),
			})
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

	// One bounded format-repair turn when <decision> JSON syntax was malformed/truncated
	// and wall/token/round budget remains.
	if parseErr != nil && strings.Contains(parseErr.Error(), "failed to extract decisions") &&
		strings.TrimSpace(finalContent) != "" &&
		summary.Rounds < budget.MaxRounds &&
		budgetEstimateTokens < effectiveMaxTotalTokens &&
		wallCtx.Err() == nil &&
		time.Until(loopStart.Add(budget.WallTimeout)) > 10*time.Second {
		repairUsed = true
		logger.Warnf("⚠️ Decision JSON malformed (%v); issuing 1 bounded format-repair turn", parseErr)
		repairMessages := append(messages,
			mcp.Message{Role: "assistant", Content: finalContent},
			mcp.NewUserMessage("Your previous <decision> block was malformed or incomplete JSON ("+parseErr.Error()+"). Re-output ONLY valid `<decision>[...]</decision>` (and optional `<memory>[...]</memory>`) using pure JSON numbers without expressions or trailing commas. Do NOT call any tools."),
		)
		repairStart := time.Now()
		repairResp, repairErr := mcpClient.CallWithRequestFull(&mcp.Request{
			Messages:   repairMessages,
			Tools:      toolDefs,
			ToolChoice: "none",
			Ctx:        wallCtx,
		})
		summary.Rounds++
		mergeRoundUsage(usage, summary, repairResp, captureModelUsage(mcpClient, repairStart, time.Since(repairStart)), &nextAttemptIdx)
		if repairErr == nil && repairResp != nil && strings.TrimSpace(repairResp.Content) != "" {
			repairedDecision, repairedErr := parseFullDecisionResponse(repairResp.Content, sizing)
			if repairedErr == nil && repairedDecision != nil {
				if repairedDecision.CoTTrace == "" && decision != nil {
					repairedDecision.CoTTrace = decision.CoTTrace
				}
				finalContent = repairResp.Content
				decision = repairedDecision
				parseErr = nil
				logger.Infof("✓ Bounded format-repair turn succeeded")
			} else if repairedDecision != nil && repairedErr != nil && !strings.Contains(repairedErr.Error(), "failed to extract decisions") {
				// JSON syntax was repaired, and semantic validation rejected the decisions — surface the true rejection trace.
				if repairedDecision.CoTTrace == "" && decision != nil {
					repairedDecision.CoTTrace = decision.CoTTrace
				}
				finalContent = repairResp.Content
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
	if !repairUsed && parseErr != nil && strings.Contains(parseErr.Error(), "decision validation failed") &&
		decision != nil && len(decision.Rejected) > 0 &&
		strings.TrimSpace(finalContent) != "" &&
		summary.Rounds < budget.MaxRounds &&
		budgetEstimateTokens < effectiveMaxTotalTokens &&
		wallCtx.Err() == nil &&
		time.Until(loopStart.Add(budget.WallTimeout)) > 10*time.Second {
		hint := buildSemanticRepairPrompt(decision.Rejected, sizing)
		logger.Warnf("⚠️ All %d decision(s) failed deterministic validation; issuing 1 bounded semantic self-correction turn", len(decision.Rejected))
		repairMessages := append(messages,
			mcp.Message{Role: "assistant", Content: finalContent},
			mcp.NewUserMessage(hint),
		)
		repairStart := time.Now()
		repairResp, repairErr := mcpClient.CallWithRequestFull(&mcp.Request{
			Messages:   repairMessages,
			Tools:      toolDefs,
			ToolChoice: "none",
			Ctx:        wallCtx,
		})
		summary.Rounds++
		mergeRoundUsage(usage, summary, repairResp, captureModelUsage(mcpClient, repairStart, time.Since(repairStart)), &nextAttemptIdx)
		if repairErr == nil && repairResp != nil && strings.TrimSpace(repairResp.Content) != "" {
			repairedDecision, repairedErr := parseFullDecisionResponse(repairResp.Content, sizing)
			if repairedErr == nil && repairedDecision != nil {
				if repairedDecision.CoTTrace == "" {
					repairedDecision.CoTTrace = decision.CoTTrace
				}
				finalContent = repairResp.Content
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
