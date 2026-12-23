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
	"sync"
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
	reTrailingComma  = regexp.MustCompile(`,\s*([\]\}])`)
	reBareJSONObject = regexp.MustCompile(`(?is)\{\s*"[^"]+"\s*:.*\}`)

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

func GetFullDecisionWithStrategy(ctx *Context, mcpClient mcp.AIClient, engine *StrategyEngine, variant string) (*FullDecision, error) {
	return RunDecisionHarness(ctx, mcpClient, engine, variant, DefaultHarnessBudget())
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

	// 1. Collect unique symbols to fetch (position coins first, exempt from OI threshold).
	type fetchTarget struct {
		symbol             string
		isExistingPosition bool
	}
	seen := make(map[string]bool)
	var targets []fetchTarget
	for _, pos := range ctx.Positions {
		if !seen[pos.Symbol] {
			seen[pos.Symbol] = true
			targets = append(targets, fetchTarget{symbol: pos.Symbol, isExistingPosition: true})
		}
	}
	for _, coin := range ctx.CandidateCoins {
		if !seen[coin.Symbol] {
			seen[coin.Symbol] = true
			targets = append(targets, fetchTarget{symbol: coin.Symbol, isExistingPosition: false})
		}
	}

	type fetchResult struct {
		data *market.Data
		err  error
	}
	results := make([]fetchResult, len(targets))
	const maxParallelFetches = 4
	sem := make(chan struct{}, maxParallelFetches)
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int, sym string) {
			defer wg.Done()
			defer func() { <-sem }()
			d, err := market.GetWithTimeframes(sym, timeframes, primaryTimeframe, klineCount)
			results[idx] = fetchResult{data: d, err: err}
		}(i, target.symbol)
	}
	wg.Wait()

	const minOIThresholdMillions = 15.0 // 15M USD minimum open interest value
	for i, target := range targets {
		res := results[i]
		if res.err != nil {
			if target.isExistingPosition {
				logger.Infof("⚠️  Failed to fetch market data for position %s: %v", target.symbol, res.err)
			} else {
				logger.Infof("⚠️  Failed to fetch market data for %s: %v", target.symbol, res.err)
			}
			continue
		}
		if !target.isExistingPosition {
			if res.data.OpenInterest == nil {
				logger.Infof("⚠️  %s OI unavailable, cannot verify liquidity, skipping coin", target.symbol)
				continue
			}
			oiValueInMillions := res.data.OpenInterest.Latest / 1_000_000
			if oiValueInMillions < minOIThresholdMillions {
				logger.Infof("⚠️  %s OI value too low (%.2fM USD < %.1fM), skipping coin",
					target.symbol, oiValueInMillions, minOIThresholdMillions)
				continue
			}
		}
		ctx.MarketDataMap[target.symbol] = res.data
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

	if decisionIdx := strings.Index(response, "<decision>"); decisionIdx >= 0 {
		if decisionIdx > 0 {
			logger.Infof("✓ Extracted content before <decision> tag as reasoning chain")
		}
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
	} else if strings.Contains(strings.ToLower(s), "<decision>") {
		return nil, fmt.Errorf("AI response opened <decision> without closing </decision> (likely truncated)")
	} else {
		jsonPart = s
		logger.Infof("⚠️  <decision> tag not found, searching JSON in full text")
	}

	if m := reJSONFence.FindStringSubmatch(jsonPart); m != nil && len(m) > 1 {
		return parseDecisionArray(m[1], response)
	}

	// An empty decision array is a valid "do nothing" answer, not a fallback.
	if strings.TrimSpace(jsonPart) == "[]" {
		logger.Infof("✓ AI returned an empty decision array")
		return []Decision{}, nil
	}

	jsonContent := strings.TrimSpace(reJSONArray.FindString(jsonPart))
	if jsonContent == "" {
		// Retry bracket scan after normalizing fullwidth delimiters outside tags (e.g. ［...］).
		normalizedPart := fixMissingQuotes(jsonPart)
		if strings.TrimSpace(normalizedPart) == "[]" {
			logger.Infof("✓ AI returned an empty decision array")
			return []Decision{}, nil
		}
		jsonContent = strings.TrimSpace(reJSONArray.FindString(normalizedPart))
	}
	if jsonContent == "" && tagFound {
		// Deterministic recovery: if <decision> contains a single bare JSON object {...},
		// wrap it into a 1-element array instead of failing the cycle.
		if obj := strings.TrimSpace(reBareJSONObject.FindString(jsonPart)); obj != "" {
			candidate := "[" + sanitizeDecisionJSON(obj) + "]"
			var wrapped []Decision
			if err := json.Unmarshal([]byte(candidate), &wrapped); err == nil && len(wrapped) == 1 && wrapped[0].Action != "" {
				logger.Infof("✓ Recovered single JSON decision object inside <decision> into array")
				return wrapped, nil
			}
		}
	}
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

	return parseDecisionArray(jsonContent, response)
}

func parseDecisionArray(raw, fullResponse string) ([]Decision, error) {
	cleaned := sanitizeDecisionJSON(raw)
	cleaned = compactArrayOpen(cleaned)
	if strings.TrimSpace(cleaned) == "[]" {
		return []Decision{}, nil
	}
	// Fast path: if the JSON is already strictly valid (e.g. contains Chinese quotes,
	// pause commas, or tildes inside string values like "reasoning"), accept it directly
	// without rewriting string contents or running raw-text regexes over prose.
	if strings.HasPrefix(strings.TrimSpace(cleaned), "[") {
		var decisions []Decision
		if err := json.Unmarshal([]byte(cleaned), &decisions); err == nil {
			return decisions, nil
		}
	}

	fixed := fixMissingQuotes(cleaned)
	fixed = compactArrayOpen(fixed)
	if err := validateJSONFormat(fixed); err != nil {
		return nil, fmt.Errorf("JSON format validation failed: %w\nJSON content: %s\nFull response:\n%s", err, fixed, fullResponse)
	}
	var decisions []Decision
	if err := json.Unmarshal([]byte(fixed), &decisions); err != nil {
		return nil, fmt.Errorf("JSON parsing failed: %w\nJSON content: %s", err, fixed)
	}
	return decisions, nil
}

// stripJSONStringLiterals replaces contents inside double-quoted JSON strings with spaces
// so format checks (~, thousand-separator commas) inspect only structural/numeric tokens.
func stripJSONStringLiterals(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inStr := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			if escaped {
				escaped = false
				b.WriteByte(' ')
				continue
			}
			if c == '\\' {
				escaped = true
				b.WriteByte(' ')
				continue
			}
			if c == '"' {
				inStr = false
				b.WriteByte('"')
				continue
			}
			b.WriteByte(' ')
			continue
		}
		if c == '"' {
			inStr = true
		}
		b.WriteByte(c)
	}
	return b.String()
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

	nonString := stripJSONStringLiterals(jsonStr)
	if strings.Contains(nonString, "~") {
		return fmt.Errorf("JSON cannot contain range symbol ~, all numbers must be precise single values")
	}

	for i := 0; i < len(nonString)-4; i++ {
		if nonString[i] >= '0' && nonString[i] <= '9' &&
			nonString[i+1] == ',' &&
			nonString[i+2] >= '0' && nonString[i+2] <= '9' &&
			nonString[i+3] >= '0' && nonString[i+3] <= '9' &&
			nonString[i+4] >= '0' && nonString[i+4] <= '9' {
			return fmt.Errorf("JSON numbers cannot contain thousand separator comma, found: %s", nonString[i:min(i+10, len(nonString))])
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

func sanitizeDecisionJSON(s string) string {
	cleaned := strings.TrimSpace(s)
	cleaned = reTrailingComma.ReplaceAllString(cleaned, "$1")
	return cleaned
}

func compactArrayOpen(s string) string {
	return reArrayOpenSpace.ReplaceAllString(strings.TrimSpace(s), "[{")
}
