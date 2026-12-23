package kernel

import (
	"encoding/json"
	"fmt"
	"nofx/logger"
	"nofx/market"
	"nofx/mcp"
	"nofx/store"
	"regexp"
	"strings"
	"time"
)

// ============================================================================
// Pre-compiled regular expressions (performance optimization)
// ============================================================================

var (
	// Safe regex: precisely match ```json code blocks
	reJSONFence      = regexp.MustCompile(`(?is)` + "```json\\s*(\\[\\s*(?:\\{.*?\\}\\s*)?\\])\\s*```")
	reJSONArray      = regexp.MustCompile(`(?is)\[\s*\{.*?\}\s*\]`)
	reArrayHead      = regexp.MustCompile(`^\[\s*\{`)
	reArrayOpenSpace = regexp.MustCompile(`^\[\s+\{`)
	reInvisibleRunes = regexp.MustCompile("[\u200B\u200C\u200D\uFEFF]")

	// XML tag extraction (supports any characters in reasoning chain)
	reReasoningTag = regexp.MustCompile(`(?s)<reasoning>(.*?)</reasoning>`)
	reDecisionTag  = regexp.MustCompile(`(?s)<decision>(.*?)</decision>`)
)

// ============================================================================
// Entry Functions - Main API
// ============================================================================

// GetFullDecision gets AI's complete trading decision (batch analysis of all coins and positions)
// Uses default strategy configuration - for production use GetFullDecisionWithStrategy with explicit config
func GetFullDecision(ctx *Context, mcpClient mcp.AIClient) (*FullDecision, error) {
	defaultConfig := store.GetDefaultStrategyConfig("en")
	engine := NewStrategyEngine(&defaultConfig)
	return GetFullDecisionWithStrategy(ctx, mcpClient, engine, "")
}

// GetFullDecisionWithStrategy uses StrategyEngine to get AI decision (unified prompt generation)
func GetFullDecisionWithStrategy(ctx *Context, mcpClient mcp.AIClient, engine *StrategyEngine, variant string) (*FullDecision, error) {
	if ctx == nil {
		return nil, fmt.Errorf("context is nil")
	}
	if engine == nil {
		defaultConfig := store.GetDefaultStrategyConfig("en")
		engine = NewStrategyEngine(&defaultConfig)
	}

	// Clamp strategy limits to prevent token overflow
	engineConfig := engine.GetConfig()
	engineConfig.ClampLimits()

	// 1. Fetch market data using strategy config
	if len(ctx.MarketDataMap) == 0 {
		if err := fetchMarketDataForDecision(ctx, engine); err != nil {
			return nil, fmt.Errorf("failed to fetch market data: %w", err)
		}
	}
	pruneCandidateCoinsWithoutMarketData(ctx)

	// 没有任何可决策的数据（行情源不可用、限频，或流动性全部不达标）且没有仓位要管：不调用模型。
	// 以前会带着空数据调用，模型只能凭空输出 wait/hold——白付一次调用，限频时还加重上游压力。
	// 有仓位时仍然调用：平仓与改保护不依赖候选币的行情。
	if decisionSkippable(ctx) {
		logger.Warnf("⚠️ No market data and no positions to manage; skipping the AI call this cycle")
		return &FullDecision{
			Decisions:     []Decision{},
			Timestamp:     time.Now(),
			SkippedReason: "no market data and no positions to manage",
		}, nil
	}

	// 2. Build System Prompt using strategy engine.
	//    The notional shown in the prompt is principal × position_percent — the
	//    same code-enforced amount the decisions are sized with below.
	riskConfig := engine.GetRiskControlConfig()
	systemPrompt := engine.BuildSystemPrompt(ctx.Account.Principal, variant)

	// 3. Build User Prompt using strategy engine
	userPrompt := engine.BuildUserPrompt(ctx)

	// 4. Enforce the model budget against the prompt that will actually be sent.
	//    The config-level estimate used at save/start cannot see the fetched
	//    candles or the rendered indicator arrays; checking the rendered text is
	//    the only way to tell a real overflow from a stale provider default.
	budget, err := CheckPromptBudget(mcpClient, systemPrompt, userPrompt)
	if err != nil {
		logger.Errorf("🚫 AI prompt rejected: %v", err)
		// Return the rendered prompts and the rejected budget so the trader can
		// record the real input size; A3-01 uses that observation when a model
		// capability update would shrink a running trader's window.
		return &FullDecision{
			SystemPrompt:        systemPrompt,
			UserPrompt:          userPrompt,
			PromptInputTokens:   budget.InputTokens,
			PromptOutputBudget:  budget.OutputBudget,
			PromptContextWindow: budget.ContextWindow,
		}, err
	}
	if budget.OutputCapped {
		logger.Infof("⚠️  AI output budget capped: desired %d -> effective %d (model max %d / AI_MAX_TOKENS); thinking and reply share the effective budget",
			budget.DesiredOutputBudget, budget.OutputBudget, budget.MaxOutputTokens)
	}
	if pct := budget.UsagePercent(); pct >= 80 {
		logger.Infof("⚠️  AI prompt budget: %d input + %d output / %d context (%d%%) — %s/%s (wire=%d, desired=%d, capped=%v, capability=%s)",
			budget.InputTokens, budget.OutputBudget, budget.ContextWindow, pct, budget.Provider, budget.Model,
			budget.OutputBudget, budget.DesiredOutputBudget, budget.OutputCapped, budget.CapabilitySource)
	} else {
		logger.Infof("🧮 AI prompt budget: %d input + %d output / %d context (%d%%) — %s/%s (wire=%d, desired=%d, capped=%v, capability=%s)",
			budget.InputTokens, budget.OutputBudget, budget.ContextWindow, pct, budget.Provider, budget.Model,
			budget.OutputBudget, budget.DesiredOutputBudget, budget.OutputCapped, budget.CapabilitySource)
	}

	// 5. Call AI API
	aiCallStart := time.Now()
	aiResponse, err := mcpClient.CallWithMessages(systemPrompt, userPrompt)
	aiCallDuration := time.Since(aiCallStart)
	usage := captureModelUsage(mcpClient, aiCallStart, aiCallDuration)
	if err != nil {
		// 失败也保留 request 留痕（attempt/时间/错误），由交易路径持久化（Item #31 / A8）。
		return &FullDecision{
			SystemPrompt: systemPrompt,
			UserPrompt:   userPrompt,
			ModelUsage:   usage,
		}, fmt.Errorf("AI API call failed: %w", err)
	}

	// 6. Parse AI response. Open notional, protection direction and the loss cap
	//    are validated and filled in here; the model does not supply an amount.
	decision, err := parseFullDecisionResponse(aiResponse, DecisionSizing{
		Principal:       ctx.Account.Principal,
		PositionPercent: riskConfig.PositionPercent,
		BTCETHLeverage:  riskConfig.BTCETHMaxLeverage,
		AltcoinLeverage: riskConfig.AltcoinMaxLeverage,
		Prices:          marketPrices(ctx),
		Positions:       ctx.Positions,
		// 已收盘结构证据必须来自本轮行情快照本身：校验决策显式引用的已收盘结构周期
		// 与收线时间戳（缺省按 15m 最新已收盘 K 线有效存在），不再以数组末根收线与否作为门禁。
		ClosedStructures: closedBarStructures(ctx),
	})

	if decision != nil {
		decision.Timestamp = time.Now()
		decision.SystemPrompt = systemPrompt
		decision.UserPrompt = userPrompt
		decision.AIRequestDurationMs = aiCallDuration.Milliseconds()
		decision.RawResponse = aiResponse
		decision.ModelUsage = usage
		decision.PromptInputTokens = budget.InputTokens
		decision.PromptOutputBudget = budget.OutputBudget
		decision.PromptContextWindow = budget.ContextWindow
	}

	if err != nil {
		return decision, fmt.Errorf("failed to parse AI response: %w", err)
	}

	return decision, nil
}

// fetchMarketDataForDecision 决策前的行情取数（测试缝：接线用例替换它，不访问网络）
var fetchMarketDataForDecision = fetchMarketDataWithStrategy

// decisionSkippable 没有任何可决策的数据且没有仓位要管：这一轮不需要调用模型
func decisionSkippable(ctx *Context) bool {
	return len(ctx.MarketDataMap) == 0 && len(ctx.Positions) == 0
}

// ============================================================================
// Market Data Fetching
// ============================================================================

// fetchMarketDataWithStrategy fetches market data using strategy config (multiple timeframes)
func fetchMarketDataWithStrategy(ctx *Context, engine *StrategyEngine) error {
	config := engine.GetConfig()
	ctx.MarketDataMap = make(map[string]*market.Data)

	timeframes := config.Indicators.Klines.SelectedTimeframes
	primaryTimeframe := config.Indicators.Klines.PrimaryTimeframe
	klineCount := config.Indicators.Klines.PrimaryCount

	// Compatible with old configuration
	if len(timeframes) == 0 {
		if primaryTimeframe != "" {
			timeframes = append(timeframes, primaryTimeframe)
		} else {
			timeframes = append(timeframes, "5m")
		}
		if config.Indicators.Klines.LongerTimeframe != "" {
			timeframes = append(timeframes, config.Indicators.Klines.LongerTimeframe)
		}
	}
	if primaryTimeframe == "" {
		primaryTimeframe = timeframes[0]
	}

	logger.Infof("📊 Strategy timeframes: %v, Primary: %s, Kline count: %d", timeframes, primaryTimeframe, klineCount)

	// 1. First fetch data for position coins (must fetch)
	for _, pos := range ctx.Positions {
		data, err := market.GetWithTimeframes(pos.Symbol, timeframes, primaryTimeframe, klineCount)
		if err != nil {
			logger.Infof("⚠️  Failed to fetch market data for position %s: %v", pos.Symbol, err)
			continue
		}
		ctx.MarketDataMap[pos.Symbol] = data
	}

	// 2. Fetch data for all candidate coins
	positionSymbols := make(map[string]bool)
	for _, pos := range ctx.Positions {
		positionSymbols[pos.Symbol] = true
	}

	const minOIThresholdMillions = 15.0 // 15M USD minimum open interest value

	for _, coin := range ctx.CandidateCoins {
		if _, exists := ctx.MarketDataMap[coin.Symbol]; exists {
			continue
		}

		data, err := market.GetWithTimeframes(coin.Symbol, timeframes, primaryTimeframe, klineCount)
		if err != nil {
			logger.Infof("⚠️  Failed to fetch market data for %s: %v", coin.Symbol, err)
			continue
		}

		// Liquidity filter (existing positions are exempt from the OI threshold).
		// OpenInterest 为 USD 口径（Gate contract_stats）；nil 表示流动性无法验证，按未通过处理。
		isExistingPosition := positionSymbols[coin.Symbol]
		if !isExistingPosition {
			if data.OpenInterest == nil {
				logger.Infof("⚠️  %s OI unavailable, cannot verify liquidity, skipping coin", coin.Symbol)
				continue
			}
			oiValueInMillions := data.OpenInterest.Latest / 1_000_000
			if oiValueInMillions < minOIThresholdMillions {
				logger.Infof("⚠️  %s OI value too low (%.2fM USD < %.1fM), skipping coin",
					coin.Symbol, oiValueInMillions, minOIThresholdMillions)
				continue
			}
		}

		ctx.MarketDataMap[coin.Symbol] = data
	}

	logger.Infof("📊 Successfully fetched multi-timeframe market data for %d coins", len(ctx.MarketDataMap))
	return nil
}

func pruneCandidateCoinsWithoutMarketData(ctx *Context) {
	if ctx == nil || len(ctx.CandidateCoins) == 0 || len(ctx.MarketDataMap) == 0 {
		return
	}
	kept := make([]CandidateCoin, 0, len(ctx.CandidateCoins))
	for _, coin := range ctx.CandidateCoins {
		if _, ok := ctx.MarketDataMap[coin.Symbol]; ok {
			kept = append(kept, coin)
			continue
		}
		logger.Infof("⚠️  Skipping candidate %s in AI prompt: no valid market/K-line data", coin.Symbol)
	}
	ctx.CandidateCoins = kept
}

// ============================================================================
// AI Response Parsing
// ============================================================================

func parseFullDecisionResponse(aiResponse string, sizing DecisionSizing) (*FullDecision, error) {
	cotTrace := extractCoTTrace(aiResponse)

	decisions, err := extractDecisions(aiResponse)
	if err != nil {
		return &FullDecision{
			CoTTrace:  cotTrace,
			Decisions: []Decision{},
		}, fmt.Errorf("failed to extract decisions: %w", err)
	}

	// 逐条校验：非法决策只丢弃自己并记录原因，同批次里合法的平仓、改保护照常执行。
	// 全部被拒时沿用整批失败语义（交给上层的重试与安全模式）。
	kept := make([]Decision, 0, len(decisions))
	rejected := make([]RejectedDecision, 0)
	var firstErr error
	for i := range decisions {
		if err := validateDecision(&decisions[i], sizing); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("decision #%d validation failed: %w", i+1, err)
			}
			rejected = append(rejected, RejectedDecision{
				Index: i + 1, Symbol: decisions[i].Symbol, Action: decisions[i].Action, Reason: err.Error(),
			})
			logger.Warnf("⚠️  Dropping decision #%d (%s %s): %v", i+1, decisions[i].Action, decisions[i].Symbol, err)
			continue
		}
		kept = append(kept, decisions[i])
	}
	if len(decisions) > 0 && len(kept) == 0 {
		return &FullDecision{
			CoTTrace:  cotTrace,
			Decisions: decisions,
			Rejected:  rejected,
		}, fmt.Errorf("decision validation failed: %w", firstErr)
	}

	return &FullDecision{
		CoTTrace:  cotTrace,
		Decisions: kept,
		Rejected:  rejected,
	}, nil
}

// marketPrices 取本轮提示词里每个标的的现价，供决策校验使用（模型看到的是同一组数据）。
// closedBarStructures 把本轮行情快照里每个周期的已收盘结构证据交去做确定性资格检查。
// captureModelUsage 读取 client 最近一次响应的 provider usage / request ID / attempt 与错误。
func captureModelUsage(client mcp.AIClient, started time.Time, duration time.Duration) *ModelUsage {
	usage := &ModelUsage{
		CallID:      fmt.Sprintf("call_%d", started.UTC().UnixNano()),
		StartedAt:   started.UTC(),
		EndedAt:     time.Now().UTC(),
		DurationMs:  duration.Milliseconds(),
		UsageSource: "unavailable",
	}
	if embedder, ok := client.(mcp.ClientEmbedder); ok {
		base := embedder.BaseClient()
		usage.Provider = base.Provider
		usage.Model = base.Model
		usage.GatewayURL = base.BaseURL
	}
	type outcomeReporter interface {
		LastResponse() *mcp.LLMResponse
		LastCallAttempts() int
		LastCallError() string
	}
	if reporter, ok := client.(outcomeReporter); ok {
		usage.Attempts = reporter.LastCallAttempts()
		usage.ErrorMessage = reporter.LastCallError()
		if resp := reporter.LastResponse(); resp != nil {
			usage.RequestID = resp.RequestID
			usage.FinishReason = resp.FinishReason
			if resp.Usage != nil {
				usage.PromptTokens = resp.Usage.PromptTokens
				usage.CompletionTokens = resp.Usage.CompletionTokens
				usage.TotalTokens = resp.Usage.TotalTokens
				usage.ReasoningTokens = resp.Usage.ReasoningTokens
				usage.CachedTokens = resp.Usage.CachedTokens
				usage.UsagePresent = resp.Usage.Present
				usage.RawUsageSummary = resp.Usage.RawSummary
				if resp.Usage.Present {
					usage.UsageSource = "provider"
				}
			}
		}
	}
	// 每次 attempt 独立留痕（A8）；客户端不支持时保留逻辑调用汇总行。
	type attemptReporter interface {
		LastCallAttemptRecords() []mcp.CallAttemptRecord
	}
	if reporter, ok := client.(attemptReporter); ok {
		records := reporter.LastCallAttemptRecords()
		usage.AttemptDetails = make([]ModelAttempt, 0, len(records))
		for _, record := range records {
			usage.AttemptDetails = append(usage.AttemptDetails, ModelAttempt{
				Attempt: record.Attempt, StartedAt: record.StartedAt, EndedAt: record.EndedAt,
				DurationMs: record.DurationMs, Result: record.Result, ErrorMessage: record.ErrorMessage,
				RequestHash: record.RequestHash, ResponseHash: record.ResponseHash,
				RequestID: record.RequestID, FinishReason: record.FinishReason,
				PromptTokens: record.PromptTokens, CompletionTokens: record.CompletionTokens,
				TotalTokens: record.TotalTokens, ReasoningTokens: record.ReasoningTokens,
				CachedTokens: record.CachedTokens, UsagePresent: record.UsagePresent,
				UsageSource: record.UsageSource, RawUsageSummary: record.RawUsageSummary,
			})
		}
	}
	return usage
}

func closedBarStructures(ctx *Context) map[string]map[string]market.ClosedBarEvidence {
	result := make(map[string]map[string]market.ClosedBarEvidence, len(ctx.MarketDataMap))
	for symbol, data := range ctx.MarketDataMap {
		if data == nil {
			continue
		}
		structures := make(map[string]market.ClosedBarEvidence, len(data.TimeframeData))
		for tf, series := range data.TimeframeData {
			if series == nil {
				continue
			}
			structures[strings.ToLower(tf)] = series.ClosedEvidence()
		}
		result[normalizeClosedBarSymbol(symbol)] = structures
	}
	return result
}

func marketPrices(ctx *Context) map[string]float64 {
	prices := make(map[string]float64, len(ctx.MarketDataMap))
	for symbol, data := range ctx.MarketDataMap {
		if data != nil {
			prices[symbol] = data.CurrentPrice
		}
	}
	return prices
}

func extractCoTTrace(response string) string {
	if match := reReasoningTag.FindStringSubmatch(response); match != nil && len(match) > 1 {
		logger.Infof("✓ Extracted reasoning chain using <reasoning> tag")
		return strings.TrimSpace(match[1])
	}

	if decisionIdx := strings.Index(response, "<decision>"); decisionIdx > 0 {
		logger.Infof("✓ Extracted content before <decision> tag as reasoning chain")
		return strings.TrimSpace(response[:decisionIdx])
	}

	jsonStart := strings.Index(response, "[")
	if jsonStart > 0 {
		logger.Infof("⚠️  Extracted reasoning chain using old format ([ character separator)")
		return strings.TrimSpace(response[:jsonStart])
	}

	return strings.TrimSpace(response)
}

func extractDecisions(response string) ([]Decision, error) {
	s := removeInvisibleRunes(response)
	s = strings.TrimSpace(s)
	s = fixMissingQuotes(s)

	// An empty reply is a failed AI call, not a model that forgot the JSON
	// format. Returning SafeFallback here would hide the transport/budget error
	// behind a successful "wait" cycle.
	if s == "" {
		return nil, fmt.Errorf("AI returned empty response")
	}

	var jsonPart string
	tagFound := false
	if match := reDecisionTag.FindStringSubmatch(s); match != nil && len(match) > 1 {
		tagFound = true
		jsonPart = strings.TrimSpace(match[1])
		logger.Infof("✓ Extracted JSON using <decision> tag")
	} else {
		jsonPart = s
		logger.Infof("⚠️  <decision> tag not found, searching JSON in full text")
	}

	jsonPart = fixMissingQuotes(jsonPart)

	if m := reJSONFence.FindStringSubmatch(jsonPart); m != nil && len(m) > 1 {
		jsonContent := strings.TrimSpace(m[1])
		jsonContent = compactArrayOpen(jsonContent)
		jsonContent = fixMissingQuotes(jsonContent)
		if err := validateJSONFormat(jsonContent); err != nil {
			return nil, fmt.Errorf("JSON format validation failed: %w\nJSON content: %s\nFull response:\n%s", err, jsonContent, response)
		}
		var decisions []Decision
		if err := json.Unmarshal([]byte(jsonContent), &decisions); err != nil {
			return nil, fmt.Errorf("JSON parsing failed: %w\nJSON content: %s", err, jsonContent)
		}
		return decisions, nil
	}

	// An empty decision array is a valid "do nothing" answer, not a fallback.
	if strings.TrimSpace(jsonPart) == "[]" {
		logger.Infof("✓ AI returned an empty decision array")
		return []Decision{}, nil
	}

	jsonContent := strings.TrimSpace(reJSONArray.FindString(jsonPart))
	if jsonContent == "" {
		// A <decision> tag without a complete array means the model started
		// structured output but it was cut off or malformed. That is a failed
		// call, not the "model wrote prose" case that SafeFallback covers.
		if tagFound {
			return nil, fmt.Errorf("AI response contained <decision> but no complete JSON array (likely truncated)")
		}
		logger.Infof("⚠️  [SafeFallback] AI didn't output JSON decision, entering safe wait mode")

		cotSummary := jsonPart
		if len(cotSummary) > 240 {
			cotSummary = cotSummary[:240] + "..."
		}

		fallbackDecision := Decision{
			Symbol:    "ALL",
			Action:    "wait",
			Reasoning: fmt.Sprintf("Model didn't output structured JSON decision, entering safe wait; summary: %s", cotSummary),
		}

		return []Decision{fallbackDecision}, nil
	}

	jsonContent = compactArrayOpen(jsonContent)
	jsonContent = fixMissingQuotes(jsonContent)

	if err := validateJSONFormat(jsonContent); err != nil {
		return nil, fmt.Errorf("JSON format validation failed: %w\nJSON content: %s\nFull response:\n%s", err, jsonContent, response)
	}

	var decisions []Decision
	if err := json.Unmarshal([]byte(jsonContent), &decisions); err != nil {
		return nil, fmt.Errorf("JSON parsing failed: %w\nJSON content: %s", err, jsonContent)
	}

	return decisions, nil
}

func fixMissingQuotes(jsonStr string) string {
	jsonStr = strings.ReplaceAll(jsonStr, "\u201c", "\"")
	jsonStr = strings.ReplaceAll(jsonStr, "\u201d", "\"")
	jsonStr = strings.ReplaceAll(jsonStr, "\u2018", "'")
	jsonStr = strings.ReplaceAll(jsonStr, "\u2019", "'")

	jsonStr = strings.ReplaceAll(jsonStr, "［", "[")
	jsonStr = strings.ReplaceAll(jsonStr, "］", "]")
	jsonStr = strings.ReplaceAll(jsonStr, "｛", "{")
	jsonStr = strings.ReplaceAll(jsonStr, "｝", "}")
	jsonStr = strings.ReplaceAll(jsonStr, "：", ":")
	jsonStr = strings.ReplaceAll(jsonStr, "，", ",")

	jsonStr = strings.ReplaceAll(jsonStr, "【", "[")
	jsonStr = strings.ReplaceAll(jsonStr, "】", "]")
	jsonStr = strings.ReplaceAll(jsonStr, "〔", "[")
	jsonStr = strings.ReplaceAll(jsonStr, "〕", "]")
	jsonStr = strings.ReplaceAll(jsonStr, "、", ",")

	jsonStr = strings.ReplaceAll(jsonStr, "　", " ")

	return jsonStr
}

func validateJSONFormat(jsonStr string) error {
	trimmed := strings.TrimSpace(jsonStr)

	if !reArrayHead.MatchString(trimmed) {
		if strings.HasPrefix(trimmed, "[") && !strings.Contains(trimmed[:min(20, len(trimmed))], "{") {
			return fmt.Errorf("not a valid decision array (must contain objects {}), actual content: %s", trimmed[:min(50, len(trimmed))])
		}
		return fmt.Errorf("JSON must start with [{ (whitespace allowed), actual: %s", trimmed[:min(20, len(trimmed))])
	}

	if strings.Contains(jsonStr, "~") {
		return fmt.Errorf("JSON cannot contain range symbol ~, all numbers must be precise single values")
	}

	for i := 0; i < len(jsonStr)-4; i++ {
		if jsonStr[i] >= '0' && jsonStr[i] <= '9' &&
			jsonStr[i+1] == ',' &&
			jsonStr[i+2] >= '0' && jsonStr[i+2] <= '9' &&
			jsonStr[i+3] >= '0' && jsonStr[i+3] <= '9' &&
			jsonStr[i+4] >= '0' && jsonStr[i+4] <= '9' {
			return fmt.Errorf("JSON numbers cannot contain thousand separator comma, found: %s", jsonStr[i:min(i+10, len(jsonStr))])
		}
	}

	return nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func removeInvisibleRunes(s string) string {
	return reInvisibleRunes.ReplaceAllString(s, "")
}

func compactArrayOpen(s string) string {
	return reArrayOpenSpace.ReplaceAllString(strings.TrimSpace(s), "[{")
}
