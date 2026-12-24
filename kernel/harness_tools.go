package kernel

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"nofx/market"
	"nofx/mcp"
	"nofx/provider/gatemcp"
	"nofx/store"
)

const (
	defaultToolTimeout  = 5 * time.Second
	defaultToolMaxBytes = 8192
	maxKlineSliceLimit  = 60
	maxRecentItemsLimit = 20

	simDefaultSlipRatio    = 0.01
	simDefaultTakerFeeRate = 0.0005
)

// ToolNames in the strictly closed read-only forensic tool set exposed to the decision Harness.
const (
	ToolGetClosedKlinesSlice       = "get_closed_klines_slice"
	ToolGetContractMetrics         = "get_contract_metrics"
	ToolGetPositionsAndProtection  = "get_positions_and_protection"
	ToolGetRecentTradesAndDecision = "get_recent_trades_and_decisions"
	ToolGetTraderMemory            = "get_trader_memory"
	ToolGetOrderBookAndFlow        = "get_order_book_and_flow"
	ToolSimulateTradePlan          = "simulate_trade_plan"
	ToolGetMarketIntelligence      = "get_market_intelligence"
)

// RecentDecisionSummary is a read-only digest returned by get_recent_trades_and_decisions.
type RecentDecisionSummary struct {
	CycleNumber int    `json:"cycle_number"`
	Timestamp   string `json:"timestamp"`
	Success     bool   `json:"success"`
	Summary     string `json:"summary"`
}

// MarketIntelligenceResult is a read-only digest of coin sentiment, coin-specific news,
// exchange announcements, Gate multi-TF technical analysis, and compressed liquidation magnets.
type MarketIntelligenceResult struct {
	Coin                   string                             `json:"coin"`
	OverallSentiment       *float64                           `json:"overall_sentiment,omitempty"`
	SentimentLabel         string                             `json:"sentiment_label,omitempty"`
	PositiveRatio          float64                            `json:"positive_ratio,omitempty"`
	NegativeRatio          float64                            `json:"negative_ratio,omitempty"`
	CoinNewsHeadlines      []string                           `json:"coin_news_headlines,omitempty"`
	MarketBTCNewsHeadlines []string                           `json:"market_btc_news_headlines,omitempty"`
	Announcements          []string                           `json:"announcements,omitempty"`
	TechnicalAnalysis      *gatemcp.TechnicalAnalysis         `json:"technical_analysis,omitempty"`
	LiquidationHeatmap     *gatemcp.LiquidationHeatmapSummary `json:"liquidation_heatmap,omitempty"`
	Warnings               []string                           `json:"warnings,omitempty"`
}

// ReadOnlyToolDeps supplies read-only data sources to the closed-set forensic tool registry.
type ReadOnlyToolDeps struct {
	Context         *Context
	Memories        []CompactMemory
	RecentDecisions []RecentDecisionSummary
	Principal       float64
	PositionPercent float64
	BTCETHLeverage  int
	AltcoinLeverage int
	IsCrossMargin   bool
	ToolTimeout     time.Duration
	MaxResultBytes  int

	// Optional read-only provider seams (nil uses live cached Gate APIv4 / Gate MCP defaults).
	ContractDetailFn func(symbol string) (*market.GateContractDetail, error)
	OrderBookFn      func(symbol string, limit int, notionalUSD float64) (*market.GateOrderBookSummary, error)
	TradeFlowFn      func(symbol string, limit int) (*market.GateTradeFlowSummary, error)
	LiquidationsFn   func(symbol string, limit int) (*market.GateLiquidationSummary, error)
	FundingHistFn    func(symbol string, limit int) ([]market.GateFundingPoint, error)
	PremiumIndexFn   func(symbol string) (*market.GatePremiumIndexSummary, error)
	ADLRiskFn        func(symbol string) (*market.GateADLRiskState, error)
	MarketIntelFn    func(ctx context.Context, coin string) (*MarketIntelligenceResult, error)
}

// ReadOnlyToolRegistry executes ONLY registered read-only forensic tools with hard timeout,
// argument bounds checks, and byte truncation. Write tools do not exist in this registry.
type ReadOnlyToolRegistry struct {
	deps        ReadOnlyToolDeps
	timeout     time.Duration
	maxBytes    int
	definitions []mcp.Tool
}

func NewReadOnlyToolRegistry(deps ReadOnlyToolDeps) *ReadOnlyToolRegistry {
	timeout := deps.ToolTimeout
	if timeout <= 0 {
		timeout = defaultToolTimeout
	}
	maxBytes := deps.MaxResultBytes
	if maxBytes <= 0 {
		maxBytes = defaultToolMaxBytes
	}
	defs := []mcp.Tool{
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        ToolGetClosedKlinesSlice,
				Description: "Read older verified CLOSED kline bars plus slice summary (swing high/low, VWAP, bull/bear bar count) from the current snapshot (never forming bars). The initial prompt already includes the latest 8 closed bars (offset 0-7); call only for deeper history.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol":    map[string]any{"type": "string"},
						"timeframe": map[string]any{"type": "string"},
						"offset":    map[string]any{"type": "integer", "description": "Bars back from the latest closed bar (0 = newest closed)."},
						"limit":     map[string]any{"type": "integer", "description": "Number of closed bars to return (1-60)."},
					},
					"required": []string{"symbol", "timeframe"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        ToolGetContractMetrics,
				Description: "Read full-precision contract snapshot (note: price, funding, OI, basis/spread, taker_lsr, top_lsr, acct_lsr, oi1h, liq1h, and Regime are ALREADY in the initial prompt — skip on routine WAIT cycles; call only for exact numeric TimeframeStructure fields or contract_spec).",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{"symbol": map[string]any{"type": "string"}},
					"required":   []string{"symbol"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        ToolGetPositionsAndProtection,
				Description: "Read current open positions and effective SL/TP protection snapshot (optional symbol filter).",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{"symbol": map[string]any{"type": "string"}},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        ToolGetRecentTradesAndDecision,
				Description: "Read detailed recent closed trades and recent decision cycle summaries. Note: the initial prompt already includes a digest (and confirms 0 closed trades when none exist); call only if full detail is needed.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol": map[string]any{"type": "string"},
						"limit":  map[string]any{"type": "integer", "description": "Max items (1-20)."},
					},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        ToolGetTraderMemory,
				Description: "Read active non-expired cross-cycle trading memories and armed watchpoints (optional symbol filter).",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{"symbol": map[string]any{"type": "string"}},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        ToolGetOrderBookAndFlow,
				Description: "Read live Gate Futures L2 order book depth, spread bps, bid/ask walls, slippage bps, aggressive taker CVD trade flow, recent 1h liquidations, premium basis trend, ADL risk state, and funding history. Skip on routine WAIT cycles; call only when near an actionable entry/exit setup.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol": map[string]any{"type": "string"},
						"depth":  map[string]any{"type": "integer", "description": "Order book levels per side (5-50, default 20)."},
					},
					"required": []string{"symbol"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        ToolSimulateTradePlan,
				Description: "Deterministically simulate a planned Gate Futures open_long / open_short (or protection update_stop_loss / update_take_profit) before committing: checks closed-bar structure evidence, tick-aligned SL/TP, exact Gate contract sizing, 1% worst-case slippage against the 2% principal loss cap, isolated liquidation safety (SL before liq), ADL/funding warnings, margin sufficiency, fees, and gross/net R:R. Recommended before every open decision.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"action":              map[string]any{"type": "string", "description": "Optional: open_long, open_short, update_stop_loss, update_take_profit (defaults to open_<side>)."},
						"symbol":              map[string]any{"type": "string"},
						"side":                map[string]any{"type": "string", "description": "long or short (required for opens)."},
						"leverage":            map[string]any{"type": "integer"},
						"stop_loss":           map[string]any{"type": "number"},
						"take_profit":         map[string]any{"type": "number"},
						"structure_timeframe": map[string]any{"type": "string", "description": "Optional closed timeframe (e.g. 5m, 15m, 1h, 4h; default 15m)."},
						"structure_closed_at": map[string]any{"type": "string", "description": "Optional RFC3339 closed_at timestamp to verify."},
					},
					"required": []string{"symbol"},
				},
			},
		},
		{
			Type: "function",
			Function: mcp.FunctionDef{
				Name:        ToolGetMarketIntelligence,
				Description: "Read on-demand Gate MCP coin-specific news, social sentiment, exchange announcements, Gate multi-TF technical analysis (ADX/CCI/WR/SAR), and top liquidation heatmap magnets above/below price. Call when catalyst or liquidation magnet placement matters.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol": map[string]any{"type": "string", "description": "Symbol or base coin (e.g. BTCUSDT or ETH)."},
					},
					"required": []string{"symbol"},
				},
			},
		},
	}
	return &ReadOnlyToolRegistry{
		deps:        deps,
		timeout:     timeout,
		maxBytes:    maxBytes,
		definitions: defs,
	}
}

func (r *ReadOnlyToolRegistry) Definitions() []mcp.Tool {
	out := make([]mcp.Tool, len(r.definitions))
	copy(out, r.definitions)
	return out
}

func (r *ReadOnlyToolRegistry) Execute(parentCtx context.Context, round int, call mcp.ToolCall) (string, store.ToolTraceEntry) {
	started := time.Now().UTC()
	entry := store.ToolTraceEntry{
		ToolCallID: call.ID,
		Round:      round,
		ToolName:   call.Function.Name,
		Arguments:  call.Function.Arguments,
		Timestamp:  started.Format(time.RFC3339),
	}

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, r.timeout)
	defer cancel()

	var raw string
	var err error
	if ctx.Err() != nil {
		err = fmt.Errorf("tool %s timed out after %v", call.Function.Name, r.timeout)
		raw = marshalToolError("tool_timeout", err.Error())
	} else {
		raw, err = r.dispatch(ctx, call.Function.Name, call.Function.Arguments)
		if err != nil && raw == "" {
			raw = marshalToolError("tool_error", err.Error())
		}
	}

	if len(raw) > r.maxBytes {
		entry.Truncated = true
		raw = truncateToolJSON(raw, r.maxBytes)
	}

	entry.DurationMs = time.Since(started).Milliseconds()
	if err != nil {
		entry.Error = err.Error()
	}
	entry.ResultSummary = summarizeToolOutput(raw, 240)
	return raw, entry
}

func (r *ReadOnlyToolRegistry) dispatch(ctx context.Context, name, argsJSON string) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	switch name {
	case ToolGetClosedKlinesSlice:
		return r.getClosedKlinesSlice(argsJSON)
	case ToolGetContractMetrics:
		return r.getContractMetrics(argsJSON)
	case ToolGetPositionsAndProtection:
		return r.getPositionsAndProtection(argsJSON)
	case ToolGetRecentTradesAndDecision:
		return r.getRecentTradesAndDecisions(argsJSON)
	case ToolGetTraderMemory:
		return r.getTraderMemory(argsJSON)
	case ToolGetOrderBookAndFlow:
		return r.getOrderBookAndFlow(ctx, argsJSON)
	case ToolSimulateTradePlan:
		return r.simulateTradePlan(ctx, argsJSON)
	case ToolGetMarketIntelligence:
		return r.getMarketIntelligence(ctx, argsJSON)
	default:
		err := fmt.Errorf("tool %q is not in the closed read-only tool set", name)
		return marshalToolError("tool_not_allowed", err.Error()), err
	}
}

func (r *ReadOnlyToolRegistry) findMarketData(symbol string) (*market.Data, string, bool) {
	if r.deps.Context == nil {
		return nil, "", false
	}
	norm := normalizeClosedBarSymbol(symbol)
	for sym, data := range r.deps.Context.MarketDataMap {
		if normalizeClosedBarSymbol(sym) == norm {
			return data, sym, data != nil
		}
	}
	return nil, "", false
}

func (r *ReadOnlyToolRegistry) plannedOpenNotional() float64 {
	principal := r.deps.Principal
	if principal <= 0 && r.deps.Context != nil {
		principal = r.deps.Context.Account.Principal
	}
	pct := r.deps.PositionPercent
	if pct <= 0 {
		pct = store.DefaultPositionPercent
	}
	notional, err := openNotional(principal, pct)
	if err != nil {
		return 0
	}
	return notional
}

func (r *ReadOnlyToolRegistry) getClosedKlinesSlice(argsJSON string) (string, error) {
	var args struct {
		Symbol    string `json:"symbol"`
		Timeframe string `json:"timeframe"`
		Offset    int    `json:"offset"`
		Limit     int    `json:"limit"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return marshalToolError("invalid_args", err.Error()), err
	}
	if strings.TrimSpace(args.Symbol) == "" || strings.TrimSpace(args.Timeframe) == "" {
		err := fmt.Errorf("symbol and timeframe are required")
		return marshalToolError("invalid_args", err.Error()), err
	}
	if args.Offset < 0 {
		err := fmt.Errorf("offset must be >= 0, got %d", args.Offset)
		return marshalToolError("invalid_args", err.Error()), err
	}
	if args.Limit <= 0 {
		args.Limit = 20
	}
	if args.Limit > maxKlineSliceLimit {
		err := fmt.Errorf("limit must be <= %d, got %d", maxKlineSliceLimit, args.Limit)
		return marshalToolError("invalid_args", err.Error()), err
	}
	data, sym, ok := r.findMarketData(args.Symbol)
	if !ok {
		err := fmt.Errorf("symbol %q not found in snapshot", args.Symbol)
		return marshalToolError("not_found", err.Error()), err
	}
	tf := strings.ToLower(strings.TrimSpace(args.Timeframe))
	series := data.TimeframeData[tf]
	bars, ev := ClosedBarWindow(series)
	if len(bars) == 0 {
		err := fmt.Errorf("no closed bars for %s %s (status=%s)", sym, tf, ev.Status)
		return marshalToolError("unavailable", err.Error()), err
	}
	end := len(bars) - args.Offset
	if end <= 0 {
		err := fmt.Errorf("offset %d exceeds closed bars count %d", args.Offset, len(bars))
		return marshalToolError("out_of_range", err.Error()), err
	}
	start := end - args.Limit
	if start < 0 {
		start = 0
	}
	slice := bars[start:end]
	rows := make([]string, 0, len(slice))
	var swingHi, swingLo, volSum, pvSum float64
	bullBars, bearBars := 0, 0
	for i, b := range slice {
		if i == 0 || b.High > swingHi {
			swingHi = b.High
		}
		if i == 0 || b.Low < swingLo {
			swingLo = b.Low
		}
		if b.Close > b.Open {
			bullBars++
		} else if b.Close < b.Open {
			bearBars++
		}
		typ := (b.High + b.Low + b.Close) / 3
		volSum += b.Volume
		pvSum += typ * b.Volume
		rows = append(rows, fmt.Sprintf("%s,%.6g,%.6g,%.6g,%.6g,%.4g",
			time.UnixMilli(b.Time).UTC().Format(time.RFC3339),
			b.Open, b.High, b.Low, b.Close, b.Volume))
	}
	vwap := 0.0
	if volSum > 0 {
		vwap = pvSum / volSum
	}
	netChgPct := 0.0
	if len(slice) > 0 && slice[0].Open > 0 {
		netChgPct = (slice[len(slice)-1].Close - slice[0].Open) / slice[0].Open * 100
	}
	out, _ := json.Marshal(map[string]any{
		"symbol":         sym,
		"timeframe":      tf,
		"closed_at":      time.UnixMilli(ev.CloseTimeMs).UTC().Format(time.RFC3339),
		"total_closed":   len(bars),
		"offset":         args.Offset,
		"returned_count": len(rows),
		"slice_summary": map[string]any{
			"swing_high":     swingHi,
			"swing_low":      swingLo,
			"vwap":           roundTo(vwap, 6),
			"avg_volume":     roundTo(volSum/float64(max(1, len(slice))), 2),
			"bull_bars":      bullBars,
			"bear_bars":      bearBars,
			"net_change_pct": roundTo(netChgPct, 3),
		},
		"format": "time,open,high,low,close,volume",
		"bars":   rows,
	})
	return string(out), nil
}

func (r *ReadOnlyToolRegistry) getContractMetrics(argsJSON string) (string, error) {
	var args struct {
		Symbol string `json:"symbol"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return marshalToolError("invalid_args", err.Error()), err
	}
	data, sym, ok := r.findMarketData(args.Symbol)
	if !ok {
		err := fmt.Errorf("symbol %q not found in snapshot", args.Symbol)
		return marshalToolError("not_found", err.Error()), err
	}
	payload := map[string]any{
		"symbol":          sym,
		"current_price":   data.CurrentPrice,
		"price_change_1h": data.PriceChange1h,
		"price_change_4h": data.PriceChange4h,
		"ema20":           data.CurrentEMA20,
		"macd":            data.CurrentMACD,
		"rsi7":            data.CurrentRSI7,
	}
	if data.FundingRate != nil {
		payload["funding_rate"] = *data.FundingRate
	}
	if data.OpenInterest != nil {
		payload["open_interest_usd"] = data.OpenInterest.Latest
		payload["open_interest_avg_usd"] = data.OpenInterest.Average
	}
	if data.Ticker != nil {
		payload["ticker"] = data.Ticker
	}
	if data.Derivatives != nil {
		payload["derivatives"] = data.Derivatives
	}
	regime := SummarizeCoinRegime(data)
	if len(regime.Timeframes) > 0 {
		payload["regime"] = regime
	}
	if r.deps.ContractDetailFn != nil {
		if detail, err := r.deps.ContractDetailFn(sym); err == nil && detail != nil {
			payload["contract_spec"] = detail
		}
	}
	out, _ := json.Marshal(payload)
	return string(out), nil
}

func (r *ReadOnlyToolRegistry) getPositionsAndProtection(argsJSON string) (string, error) {
	var args struct {
		Symbol string `json:"symbol"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return marshalToolError("invalid_args", err.Error()), err
		}
	}
	filter := ""
	if strings.TrimSpace(args.Symbol) != "" {
		filter = normalizeClosedBarSymbol(args.Symbol)
	}
	var items []PositionInfo
	if r.deps.Context != nil {
		for _, pos := range r.deps.Context.Positions {
			if filter != "" && normalizeClosedBarSymbol(pos.Symbol) != filter {
				continue
			}
			items = append(items, pos)
		}
	}
	out, _ := json.Marshal(map[string]any{"positions": items})
	return string(out), nil
}

func (r *ReadOnlyToolRegistry) getRecentTradesAndDecisions(argsJSON string) (string, error) {
	var args struct {
		Symbol string `json:"symbol"`
		Limit  int    `json:"limit"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return marshalToolError("invalid_args", err.Error()), err
		}
	}
	if args.Limit <= 0 {
		args.Limit = 10
	}
	if args.Limit > maxRecentItemsLimit {
		err := fmt.Errorf("limit must be <= %d, got %d", maxRecentItemsLimit, args.Limit)
		return marshalToolError("invalid_args", err.Error()), err
	}
	filter := ""
	if strings.TrimSpace(args.Symbol) != "" {
		filter = normalizeClosedBarSymbol(args.Symbol)
	}
	var trades []RecentOrder
	if r.deps.Context != nil {
		for _, tr := range r.deps.Context.RecentOrders {
			if filter != "" && normalizeClosedBarSymbol(tr.Symbol) != filter {
				continue
			}
			trades = append(trades, tr)
			if len(trades) >= args.Limit {
				break
			}
		}
	}
	decisions := r.deps.RecentDecisions
	if len(decisions) > args.Limit {
		decisions = decisions[:args.Limit]
	}
	out, _ := json.Marshal(map[string]any{
		"recent_trades":    trades,
		"recent_decisions": decisions,
	})
	return string(out), nil
}

func (r *ReadOnlyToolRegistry) getTraderMemory(argsJSON string) (string, error) {
	var args struct {
		Symbol string `json:"symbol"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return marshalToolError("invalid_args", err.Error()), err
		}
	}
	filter := ""
	if strings.TrimSpace(args.Symbol) != "" {
		filter = normalizeClosedBarSymbol(args.Symbol)
	}
	var items []CompactMemory
	for _, m := range r.deps.Memories {
		if filter != "" && m.Symbol != "" && normalizeClosedBarSymbol(m.Symbol) != filter {
			continue
		}
		items = append(items, m)
	}
	out, _ := json.Marshal(map[string]any{"memories": items})
	return string(out), nil
}

func (r *ReadOnlyToolRegistry) getOrderBookAndFlow(ctx context.Context, argsJSON string) (string, error) {
	var args struct {
		Symbol string `json:"symbol"`
		Depth  int    `json:"depth"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return marshalToolError("invalid_args", err.Error()), err
	}
	if strings.TrimSpace(args.Symbol) == "" {
		err := fmt.Errorf("symbol is required")
		return marshalToolError("invalid_args", err.Error()), err
	}
	if args.Depth <= 0 {
		args.Depth = 20
	}
	if args.Depth > 50 {
		args.Depth = 50
	}
	sym := normalizeClosedBarSymbol(args.Symbol)
	notional := r.plannedOpenNotional()

	if ctx.Err() != nil {
		return "", ctx.Err()
	}

	var (
		ob        *market.GateOrderBookSummary
		obErr     error
		tradeFlow *market.GateTradeFlowSummary
		liqSum    *market.GateLiquidationSummary
		liqErr    error
		history   []market.GateFundingPoint
		premIdx   *market.GatePremiumIndexSummary
		adlState  *market.GateADLRiskState
		wg        sync.WaitGroup
	)
	wg.Add(6)
	go func() {
		defer wg.Done()
		if r.deps.OrderBookFn != nil {
			ob, obErr = r.deps.OrderBookFn(sym, args.Depth, notional)
		} else {
			ob, obErr = market.GetGateOrderBookSummaryContext(ctx, sym, args.Depth, notional)
		}
	}()
	go func() {
		defer wg.Done()
		if r.deps.TradeFlowFn != nil {
			tradeFlow, _ = r.deps.TradeFlowFn(sym, 100)
		} else if r.deps.OrderBookFn == nil {
			// Live Gate path (avoid external network calls in pure unit tests that stub OrderBookFn).
			tradeFlow, _ = market.GetGateRecentTradeFlowContext(ctx, sym, 100)
		}
	}()
	go func() {
		defer wg.Done()
		if r.deps.LiquidationsFn != nil {
			liqSum, liqErr = r.deps.LiquidationsFn(sym, 50)
		} else {
			liqSum, liqErr = market.GetGateRecentLiquidationsContext(ctx, sym, 50)
		}
	}()
	go func() {
		defer wg.Done()
		if r.deps.FundingHistFn != nil {
			history, _ = r.deps.FundingHistFn(sym, 6)
		} else {
			history, _ = market.GetGateFundingHistoryContext(ctx, sym, 6)
		}
	}()
	go func() {
		defer wg.Done()
		if r.deps.PremiumIndexFn != nil {
			premIdx, _ = r.deps.PremiumIndexFn(sym)
		} else if r.deps.OrderBookFn == nil {
			premIdx, _ = market.GetGatePremiumIndexContext(ctx, sym, "5m", 12)
		}
	}()
	go func() {
		defer wg.Done()
		if r.deps.ADLRiskFn != nil {
			adlState, _ = r.deps.ADLRiskFn(sym)
		} else if r.deps.OrderBookFn == nil {
			adlState, _ = market.GetGateADLRiskStateContext(ctx, sym)
		}
	}()
	wg.Wait()

	payload := map[string]any{"symbol": sym, "simulated_notional_usd": roundTo(notional, 2)}
	var warnings []string

	if obErr != nil {
		warnings = append(warnings, "order_book unavailable: "+obErr.Error())
	} else if ob != nil {
		payload["order_book"] = ob
	}
	if tradeFlow != nil {
		payload["recent_trade_flow"] = tradeFlow
	}

	if liqErr == nil && liqSum != nil {
		payload["recent_liquidations_1h"] = liqSum
	} else if liqErr != nil {
		warnings = append(warnings, "liquidations unavailable: "+liqErr.Error())
	}

	if len(history) > 0 {
		payload["funding_history"] = history
	}
	if premIdx != nil {
		payload["premium_index"] = premIdx
	}
	if adlState != nil && adlState.State != "" {
		payload["adl_risk_state"] = adlState.State
	}
	if len(warnings) > 0 {
		payload["warnings"] = warnings
	}
	if obErr != nil && len(payload) <= 3 {
		return marshalToolError("upstream_unavailable", strings.Join(warnings, "; ")), obErr
	}
	out, _ := json.Marshal(payload)
	return string(out), nil
}

func (r *ReadOnlyToolRegistry) simulateTradePlan(ctx context.Context, argsJSON string) (string, error) {
	var args struct {
		Action             string  `json:"action"`
		Symbol             string  `json:"symbol"`
		Side               string  `json:"side"`
		Leverage           int     `json:"leverage"`
		StopLoss           float64 `json:"stop_loss"`
		TakeProfit         float64 `json:"take_profit"`
		StructureTimeframe string  `json:"structure_timeframe"`
		StructureClosedAt  string  `json:"structure_closed_at"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return marshalToolError("invalid_args", err.Error()), err
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action == "update_stop_loss" || action == "update_take_profit" {
		return r.simulateProtectionUpdatePlan(ctx, action, args.Symbol, args.StopLoss, args.TakeProfit)
	}
	side := strings.ToLower(strings.TrimSpace(args.Side))
	if side == "" {
		if action == "open_long" {
			side = "long"
		} else if action == "open_short" {
			side = "short"
		}
	} else if side == "open_long" {
		side = "long"
	} else if side == "open_short" {
		side = "short"
	}
	if strings.TrimSpace(args.Symbol) == "" || (side != "long" && side != "short") {
		err := fmt.Errorf("symbol and side ('long' or 'short') are required")
		return marshalToolError("invalid_args", err.Error()), err
	}

	data, sym, ok := r.findMarketData(args.Symbol)
	if !ok || data.CurrentPrice <= 0 {
		err := fmt.Errorf("symbol %q not found or has no valid current price in snapshot", args.Symbol)
		return marshalToolError("not_found", err.Error()), err
	}

	principal := r.deps.Principal
	available := 0.0
	if r.deps.Context != nil {
		if principal <= 0 {
			principal = r.deps.Context.Account.Principal
		}
		available = r.deps.Context.Account.AvailableBalance
	}
	pct := r.deps.PositionPercent
	if pct <= 0 {
		pct = store.DefaultPositionPercent
	}
	btcEthLev := r.deps.BTCETHLeverage
	altLev := r.deps.AltcoinLeverage
	if r.deps.Context != nil {
		if btcEthLev <= 0 {
			btcEthLev = r.deps.Context.BTCETHLeverage
		}
		if altLev <= 0 {
			altLev = r.deps.Context.AltcoinLeverage
		}
	}
	if btcEthLev <= 0 {
		btcEthLev = 20
	}
	if altLev <= 0 {
		altLev = 10
	}

	var blocking []string
	var warnings []string

	// 0. Check existing open position conflict & available balance.
	if r.deps.Context != nil {
		targetNorm := normalizeClosedBarSymbol(sym)
		for _, pos := range r.deps.Context.Positions {
			if normalizeClosedBarSymbol(pos.Symbol) == targetNorm {
				blocking = append(blocking, fmt.Sprintf("already holds an open %s position on %s; close it before opening a new one", strings.ToUpper(pos.Side), pos.Symbol))
				break
			}
		}
		if available <= 0 {
			blocking = append(blocking, fmt.Sprintf("available balance %.4f USDT must be positive", available))
		}
	}

	// 1. Check closed-bar structure evidence.
	tf := strings.ToLower(strings.TrimSpace(args.StructureTimeframe))
	if tf == "" {
		tf = DefaultStructureTimeframe
	}
	structures := closedBarStructures(r.deps.Context)
	verifiedClosedAt := ""
	if ev, okEv := structures[normalizeClosedBarSymbol(sym)][tf]; okEv && ev.Status == market.ClosedBarStatusClosed && ev.CloseTimeMs > 0 {
		verifiedClosedAt = time.UnixMilli(ev.CloseTimeMs).UTC().Format(time.RFC3339)
	}
	simDec := &Decision{
		Symbol:             sym,
		Action:             "open_" + side,
		Leverage:           args.Leverage,
		StopLoss:           args.StopLoss,
		TakeProfit:         args.TakeProfit,
		StructureTimeframe: tf,
		StructureClosedAt:  args.StructureClosedAt,
	}
	if err := validateOpenStructureEvidence(simDec, DecisionSizing{ClosedStructures: structures}); err != nil {
		blocking = append(blocking, err.Error())
	}

	// 2. Leverage validation.
	maxLev := altLev
	switch positionBaseKey(sym) {
	case "BTC", "ETH":
		maxLev = btcEthLev
	}
	effLev := args.Leverage
	if effLev <= 0 {
		blocking = append(blocking, "leverage must be >= 1")
		effLev = 1
	} else if effLev > maxLev {
		warnings = append(warnings, fmt.Sprintf("leverage %dx exceeds strategy limit %dx and would be clamped to %dx", effLev, maxLev, maxLev))
		effLev = maxLev
	}

	// 3. Base notional & contract spec lookup.
	plannedNotional, notionalErr := openNotional(principal, pct)
	if notionalErr != nil {
		blocking = append(blocking, notionalErr.Error())
	}
	maxLossCap := principal * MaxLossPercentOfPrincipal / 100

	var detail *market.GateContractDetail
	contractSource := "fallback"
	if r.deps.ContractDetailFn != nil {
		if d, err := r.deps.ContractDetailFn(sym); err == nil && d != nil {
			detail = d
			contractSource = "gate_contract"
		}
	} else {
		if d, err := market.GetGateContractDetailContext(ctx, sym); err == nil && d != nil {
			detail = d
			contractSource = "gate_contract"
		}
	}

	price := data.CurrentPrice
	alignedSL := args.StopLoss
	alignedTP := args.TakeProfit
	takerFee := simDefaultTakerFeeRate
	contractsStr := ""
	effectiveNotional := plannedNotional

	if detail != nil {
		if detail.InDelisting || (detail.Status != "" && detail.Status != "trading") {
			blocking = append(blocking, fmt.Sprintf("contract %s is not tradable (status=%q in_delisting=%v)", detail.Contract, detail.Status, detail.InDelisting))
		}
		if detail.LeverageMin > 0 && float64(effLev) < detail.LeverageMin {
			blocking = append(blocking, fmt.Sprintf("leverage %dx is below Gate contract min %.0fx", effLev, detail.LeverageMin))
		}
		if detail.LeverageMax > 0 && float64(effLev) > detail.LeverageMax {
			blocking = append(blocking, fmt.Sprintf("leverage %dx exceeds Gate contract max %.0fx", effLev, detail.LeverageMax))
		}
		if detail.TakerFeeRate > 0 {
			takerFee = detail.TakerFeeRate
		}
		// Align SL/TP to Gate order_price_round using exact rational arithmetic (LONG ceil, SHORT floor).
		// Note: order_price_deviate on Gate applies to active limit order prices, NOT market-triggered close-position SL/TP.
		if tick := detail.OrderPriceRound; tick > 0 {
			if side == "long" {
				alignedSL = alignDecimalStep(args.StopLoss, tick, true)
				alignedTP = alignDecimalStep(args.TakeProfit, tick, true)
			} else {
				alignedSL = alignDecimalStep(args.StopLoss, tick, false)
				alignedTP = alignDecimalStep(args.TakeProfit, tick, false)
			}
		}
	}

	// 4. Side & price ordering checks.
	if !finitePositive(alignedSL) || !finitePositive(alignedTP) {
		blocking = append(blocking, "stop_loss and take_profit must be positive")
	} else if side == "long" {
		if alignedSL >= price {
			blocking = append(blocking, fmt.Sprintf("long stop_loss %.6g must be below current price %.6g", alignedSL, price))
		}
		if alignedTP <= price {
			blocking = append(blocking, fmt.Sprintf("long take_profit %.6g must be above current price %.6g", alignedTP, price))
		}
	} else {
		if alignedSL <= price {
			blocking = append(blocking, fmt.Sprintf("short stop_loss %.6g must be above current price %.6g", alignedSL, price))
		}
		if alignedTP >= price {
			blocking = append(blocking, fmt.Sprintf("short take_profit %.6g must be below current price %.6g", alignedTP, price))
		}
	}

	// 5. Exact Gate contract sizing + 1% worst-case slippage loss cap check.
	worstEntry := price * (1 + simDefaultSlipRatio)
	if side == "short" {
		worstEntry = price * (1 - simDefaultSlipRatio)
	}

	if detail != nil && plannedNotional > 0 && price > 0 {
		quantoStr := strconv.FormatFloat(detail.QuantoMultiplier, 'f', -1, 64)
		stepStr := strconv.FormatFloat(detail.OrderSizeMin, 'f', -1, 64)
		cStr, cNotional, cErr := simGateContracts(quantoStr, stepStr, price, plannedNotional)
		if cErr != nil {
			blocking = append(blocking, cErr.Error())
		} else {
			contractsStr = cStr
			effectiveNotional = cNotional
			maxContracts := detail.MarketOrderSizeMax
			if maxContracts <= 0 {
				maxContracts = detail.OrderSizeMax
			}
			if maxContracts > 0 {
				if cVal, parseErr := strconv.ParseFloat(contractsStr, 64); parseErr == nil && cVal > maxContracts {
					blocking = append(blocking, fmt.Sprintf("contracts %s exceeds Gate contract max order size %.6g", contractsStr, maxContracts))
				}
			}
		}
	}

	// Parity with validateDecision: check plannedNotional with raw StopLoss first, then aligned/effective sizing,
	// and also simulate Gate adapter's worst-case 1% market slippage shrink using exact big.Rat arithmetic.
	lossAtCurrent := 0.0
	worstCaseLoss := 0.0
	cappedContractsStr := contractsStr
	if plannedNotional > 0 && price > 0 && finitePositive(args.StopLoss) && principal > 0 {
		if err := ValidateStopLossLoss(plannedNotional, price, args.StopLoss, principal); err != nil {
			blocking = append(blocking, err.Error())
		}
	}
	if effectiveNotional > 0 && price > 0 && finitePositive(alignedSL) {
		lossAtCurrent = LossAtStop(effectiveNotional, price, alignedSL)
		if maxLossCap > 0 && lossAtCurrent > maxLossCap*(1+1e-12) &&
			(plannedNotional <= 0 || ValidateStopLossLoss(plannedNotional, price, args.StopLoss, principal) == nil) {
			blocking = append(blocking, fmt.Sprintf("loss at stop %.4f USDT exceeds %.0f%% principal cap %.4f USDT", lossAtCurrent, MaxLossPercentOfPrincipal, maxLossCap))
		}
		qty := effectiveNotional / price
		if side == "long" && worstEntry > alignedSL {
			worstCaseLoss = qty * (worstEntry - alignedSL)
		} else if side == "short" && alignedSL > worstEntry {
			worstCaseLoss = qty * (alignedSL - worstEntry)
		}
		if maxLossCap > 0 && worstCaseLoss > maxLossCap {
			if detail != nil && detail.QuantoMultiplier > 0 && detail.OrderSizeMin > 0 {
				quantoStr := strconv.FormatFloat(detail.QuantoMultiplier, 'f', -1, 64)
				stepStr := strconv.FormatFloat(detail.OrderSizeMin, 'f', -1, 64)
				capC, _, capErr := simGateContractsForMaxLoss(quantoStr, stepStr, worstEntry, alignedSL, maxLossCap)
				if capErr == nil && capC == "0" {
					blocking = append(blocking, fmt.Sprintf("at 1%% market slippage (entry=%.6g), even 1 minimum step exceeds %.4f USDT cap; Gate adapter will reject", worstEntry, maxLossCap))
					cappedContractsStr = "0"
				} else if capErr == nil && capC != "" {
					cappedContractsStr = capC
					warnings = append(warnings, fmt.Sprintf("at 1%% market slippage (entry=%.6g), SL loss %.4f USDT exceeds cap %.4f USDT; Gate adapter will auto-shrink contracts %s -> %s", worstEntry, worstCaseLoss, maxLossCap, contractsStr, cappedContractsStr))
				}
			} else {
				warnings = append(warnings, fmt.Sprintf("at 1%% market slippage (entry=%.6g), SL loss %.4f USDT exceeds cap %.4f USDT; Gate adapter will auto-shrink contracts to fit cap", worstEntry, worstCaseLoss, maxLossCap))
			}
		}
	}

	// 6. Margin, liquidation safety, funding/ADL warnings, fees, gross & net R:R.
	marginRequired := 0.0
	if effectiveNotional > 0 && effLev > 0 {
		marginRequired = effectiveNotional * (1.01/float64(effLev) + takerFee)
		if available > 0 && marginRequired > available {
			warnings = append(warnings, fmt.Sprintf("margin required %.2f USDT exceeds available %.2f USDT; size will be auto-reduced", marginRequired, available))
		}
	}
	isCross := r.deps.IsCrossMargin
	if r.deps.Context != nil && r.deps.Context.IsCrossMargin {
		isCross = true
	}
	estLiqPrice := 0.0
	distToLiqPct := 0.0
	slBeforeLiq := true
	if detail != nil && detail.MaintenanceRate > 0 && effLev > 0 && worstEntry > 0 {
		buf := 1.0/float64(effLev) - detail.MaintenanceRate - takerFee
		if buf > 0 {
			if side == "long" {
				estLiqPrice = worstEntry * (1 - buf)
				if estLiqPrice > 0 && alignedSL <= estLiqPrice {
					slBeforeLiq = false
				}
			} else {
				estLiqPrice = worstEntry * (1 + buf)
				if alignedSL >= estLiqPrice {
					slBeforeLiq = false
				}
			}
			if estLiqPrice > 0 && price > 0 {
				distToLiqPct = math.Abs(price-estLiqPrice) / price * 100
			}
			if !slBeforeLiq {
				msg := fmt.Sprintf("stop_loss %.6g is at/beyond estimated %dx liquidation price %.6g (mmr=%.4f); tighten SL or lower leverage", alignedSL, effLev, estLiqPrice, detail.MaintenanceRate)
				if !isCross {
					blocking = append(blocking, "isolated "+msg)
				} else {
					warnings = append(warnings, "cross-margin "+msg)
				}
			}
		}
	}
	var fundingNextMin float64
	var indicFunding float64
	if detail != nil {
		indicFunding = detail.FundingRateIndicative
		if detail.FundingNextApplyMs > 0 {
			rem := time.Until(time.UnixMilli(detail.FundingNextApplyMs)).Minutes()
			if rem > 0 {
				fundingNextMin = roundTo(rem, 1)
				fr := detail.FundingRateIndicative
				if fr == 0 {
					fr = detail.FundingRate
				}
				paying := (side == "long" && fr > 0.0003) || (side == "short" && fr < -0.0003)
				if rem <= 30 && paying {
					warnings = append(warnings, fmt.Sprintf("imminent funding settlement in %.0fm at %.4f%% against %s side", rem, fr*100, side))
				}
			}
		}
	}
	adlRisk := ""
	if r.deps.ADLRiskFn != nil {
		if st, err := r.deps.ADLRiskFn(sym); err == nil && st != nil {
			adlRisk = st.State
		}
	} else if r.deps.ContractDetailFn == nil {
		if st, err := market.GetGateADLRiskStateContext(ctx, sym); err == nil && st != nil {
			adlRisk = st.State
		}
	}
	if adlRisk == "warning" || adlRisk == "adl_risk" {
		warnings = append(warnings, fmt.Sprintf("Gate ADL risk state for %s is %q", sym, adlRisk))
	}

	roundTripFee := effectiveNotional * takerFee * 2
	grossRisk := math.Abs(price - alignedSL)
	grossReward := math.Abs(alignedTP - price)
	grossRR := 0.0
	netRR := 0.0
	if grossRisk > 0 {
		grossRR = grossReward / grossRisk
		rewardUSD := effectiveNotional * (grossReward / price)
		riskUSD := effectiveNotional * (grossRisk / price)
		if riskUSD+roundTripFee > 0 {
			netRR = (rewardUSD - roundTripFee) / (riskUSD + roundTripFee)
		}
	}
	maxSafeSLDistPct := 0.0
	maxSafeSLPrice := 0.0
	if effectiveNotional > 0 && maxLossCap > 0 {
		maxSafeSLDistPct = maxLossCap / effectiveNotional * 100
		if side == "long" {
			maxSafeSLPrice = price * (1 - maxSafeSLDistPct/100)
		} else {
			maxSafeSLPrice = price * (1 + maxSafeSLDistPct/100)
		}
	}

	respMap := map[string]any{
		"symbol":                 sym,
		"side":                   side,
		"margin_mode":            map[bool]string{true: "cross", false: "isolated"}[isCross],
		"passes_all_gates":       len(blocking) == 0,
		"blocking_reasons":       blocking,
		"warnings":               warnings,
		"contract_spec_source":   contractSource,
		"current_price":          price,
		"effective_leverage":     effLev,
		"planned_notional_usd":   roundTo(plannedNotional, 4),
		"effective_notional_usd": roundTo(effectiveNotional, 4),
		"contracts":              contractsStr,
		"capped_contracts_1pct":  cappedContractsStr,
		"aligned_stop_loss":      alignedSL,
		"aligned_take_profit":    alignedTP,
		"sl_distance_pct":        roundTo(grossRisk/price*100, 3),
		"tp_distance_pct":        roundTo(grossReward/price*100, 3),
		"max_safe_sl_dist_pct":   roundTo(maxSafeSLDistPct, 3),
		"max_safe_sl_price":      roundTo(maxSafeSLPrice, 6),
		"loss_at_stop_usd":       roundTo(lossAtCurrent, 4),
		"worst_case_1pct_sl_usd": roundTo(worstCaseLoss, 4),
		"max_loss_cap_usd":       roundTo(maxLossCap, 4),
		"margin_required_usd":    roundTo(marginRequired, 4),
		"available_balance_usd":  roundTo(available, 4),
		"round_trip_fee_usd":     roundTo(roundTripFee, 4),
		"gross_rr":               roundTo(grossRR, 2),
		"net_rr":                 roundTo(netRR, 2),
		"sl_before_liquidation":  slBeforeLiq,
		"structure_timeframe":    tf,
		"verified_closed_at":     verifiedClosedAt,
	}
	if estLiqPrice > 0 {
		respMap["est_liq_price"] = roundTo(estLiqPrice, 6)
		respMap["dist_to_liq_pct"] = roundTo(distToLiqPct, 3)
	}
	if fundingNextMin > 0 {
		respMap["funding_next_apply_in_min"] = fundingNextMin
	}
	if indicFunding != 0 {
		respMap["indicative_funding_rate"] = indicFunding
	}
	if adlRisk != "" {
		respMap["adl_risk_state"] = adlRisk
	}
	out, _ := json.Marshal(respMap)
	return string(out), nil
}

func (r *ReadOnlyToolRegistry) simulateProtectionUpdatePlan(ctx context.Context, action, symbol string, stopLoss, takeProfit float64) (string, error) {
	if strings.TrimSpace(symbol) == "" {
		err := fmt.Errorf("symbol is required")
		return marshalToolError("invalid_args", err.Error()), err
	}
	data, sym, ok := r.findMarketData(symbol)
	if !ok || data.CurrentPrice <= 0 {
		err := fmt.Errorf("symbol %q not found or has no valid current price in snapshot", symbol)
		return marshalToolError("not_found", err.Error()), err
	}
	principal := r.deps.Principal
	if principal <= 0 && r.deps.Context != nil {
		principal = r.deps.Context.Account.Principal
	}
	var positions []PositionInfo
	if r.deps.Context != nil {
		positions = r.deps.Context.Positions
	}
	pos, hasPos := positionForSymbol(positions, sym)
	if !hasPos {
		out, _ := json.Marshal(map[string]any{
			"symbol":           sym,
			"action":           action,
			"passes_all_gates": false,
			"blocking_reasons": []string{fmt.Sprintf("%s has no open position", sym)},
		})
		return string(out), nil
	}

	var detail *market.GateContractDetail
	if r.deps.ContractDetailFn != nil {
		detail, _ = r.deps.ContractDetailFn(sym)
	} else {
		detail, _ = market.GetGateContractDetailContext(ctx, sym)
	}
	reqPrice := takeProfit
	if action == "update_stop_loss" {
		reqPrice = stopLoss
	}
	aligned := reqPrice
	isShort := strings.EqualFold(pos.Side, "short")
	if detail != nil && detail.OrderPriceRound > 0 && finitePositive(reqPrice) {
		aligned = alignDecimalStep(reqPrice, detail.OrderPriceRound, !isShort)
	}

	simDec := &Decision{Symbol: sym, Action: action}
	if action == "update_stop_loss" {
		simDec.StopLoss = aligned
	} else {
		simDec.TakeProfit = aligned
	}
	var blocking []string
	if err := validateProtectionUpdate(simDec, DecisionSizing{
		Principal: principal,
		Prices:    map[string]float64{sym: data.CurrentPrice},
		Positions: positions,
	}); err != nil {
		blocking = append(blocking, err.Error())
	}
	// Monotonic check matching Gate adapter (SL only tightens; TP only stays or moves further unless restoring missing TP).
	if action == "update_stop_loss" && pos.StopLoss > 0 {
		if !isShort && aligned < pos.StopLoss {
			blocking = append(blocking, fmt.Sprintf("long stop_loss %.6g would loosen current stop %.6g", aligned, pos.StopLoss))
		}
		if isShort && aligned > pos.StopLoss {
			blocking = append(blocking, fmt.Sprintf("short stop_loss %.6g would loosen current stop %.6g", aligned, pos.StopLoss))
		}
	}
	if action == "update_take_profit" && pos.TakeProfit > 0 {
		if !isShort && aligned < pos.TakeProfit {
			blocking = append(blocking, fmt.Sprintf("long take_profit %.6g would move closer than current %.6g", aligned, pos.TakeProfit))
		}
		if isShort && aligned > pos.TakeProfit {
			blocking = append(blocking, fmt.Sprintf("short take_profit %.6g would move closer than current %.6g", aligned, pos.TakeProfit))
		}
	}

	out, _ := json.Marshal(map[string]any{
		"symbol":           sym,
		"action":           action,
		"position_side":    pos.Side,
		"current_price":    data.CurrentPrice,
		"old_stop_loss":    pos.StopLoss,
		"old_take_profit":  pos.TakeProfit,
		"aligned_price":    aligned,
		"passes_all_gates": len(blocking) == 0,
		"blocking_reasons": blocking,
	})
	return string(out), nil
}

func alignDecimalStep(value, step float64, up bool) float64 {
	if !finitePositive(value) || !finitePositive(step) {
		return value
	}
	vRat, err1 := decimalValue("value", value)
	sRat, err2 := decimalValue("step", step)
	if err1 != nil || err2 != nil || sRat.Sign() <= 0 {
		return value
	}
	q := new(big.Rat).Quo(vRat, sRat)
	num, den := q.Num(), q.Denom()
	quo, rem := new(big.Int).QuoRem(num, den, new(big.Int))
	if up && rem.Sign() > 0 {
		quo.Add(quo, big.NewInt(1))
	}
	aligned := new(big.Rat).Mul(new(big.Rat).SetInt(quo), sRat)
	out, _ := aligned.Float64()
	return out
}

func simGateContractsForMaxLoss(quantoStr, stepStr string, worstEntry, stop, maxLoss float64) (string, float64, error) {
	mult, ok1 := new(big.Rat).SetString(strings.TrimSpace(quantoStr))
	step, ok2 := new(big.Rat).SetString(strings.TrimSpace(stepStr))
	if !ok1 || !ok2 || mult.Sign() <= 0 || step.Sign() <= 0 {
		return "", 0, nil
	}
	entryRat, err := decimalValue("entry", worstEntry)
	if err != nil {
		return "", 0, err
	}
	stopRat, err := decimalValue("stop", stop)
	if err != nil {
		return "", 0, err
	}
	limitRat, err := decimalValue("limit", maxLoss)
	if err != nil {
		return "", 0, err
	}
	dist := new(big.Rat).Abs(new(big.Rat).Sub(entryRat, stopRat))
	if dist.Sign() <= 0 {
		return "", 0, nil
	}
	lossPerStep := new(big.Rat).Mul(new(big.Rat).Mul(step, mult), dist)
	q := new(big.Rat).Quo(limitRat, lossPerStep)
	steps := new(big.Int).Quo(q.Num(), q.Denom())
	if steps.Sign() <= 0 {
		return "0", 0, nil
	}
	contractsRat := new(big.Rat).Mul(step, new(big.Rat).SetInt(steps))
	decimals := 0
	if dot := strings.IndexByte(stepStr, '.'); dot >= 0 {
		decimals = len(stepStr) - dot - 1
	}
	lossF, _ := new(big.Rat).Mul(contractsRat, new(big.Rat).Mul(mult, dist)).Float64()
	return contractsRat.FloatString(decimals), lossF, nil
}

func simGateContracts(quantoStr, stepStr string, price, notional float64) (string, float64, error) {
	mult, ok1 := new(big.Rat).SetString(strings.TrimSpace(quantoStr))
	step, ok2 := new(big.Rat).SetString(strings.TrimSpace(stepStr))
	if !ok1 || !ok2 || mult.Sign() <= 0 || step.Sign() <= 0 {
		return "", notional, nil
	}
	priceRat, err := decimalValue("price", price)
	if err != nil {
		return "", 0, err
	}
	notionalRat, err := decimalValue("notional", notional)
	if err != nil {
		return "", 0, err
	}
	unitVal := new(big.Rat).Mul(priceRat, mult)
	stepVal := new(big.Rat).Mul(unitVal, step)
	q := new(big.Rat).Quo(notionalRat, stepVal)
	steps := new(big.Int).Quo(q.Num(), q.Denom())
	if steps.Sign() <= 0 {
		minNotional, _ := stepVal.Float64()
		return "", 0, fmt.Errorf("notional %.4f USDT is below one Gate contract step (min ~%.4f USDT)", notional, minNotional)
	}
	contractsRat := new(big.Rat).Mul(step, new(big.Rat).SetInt(steps))
	effNotional, _ := new(big.Rat).Mul(contractsRat, unitVal).Float64()
	decimals := 0
	if dot := strings.IndexByte(stepStr, '.'); dot >= 0 {
		decimals = len(stepStr) - dot - 1
	}
	return contractsRat.FloatString(decimals), effNotional, nil
}

func (r *ReadOnlyToolRegistry) getMarketIntelligence(ctx context.Context, argsJSON string) (string, error) {
	var args struct {
		Symbol string `json:"symbol"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return marshalToolError("invalid_args", err.Error()), err
	}
	coin := gatemcp.NormalizeCoin(positionBaseKey(args.Symbol))
	if !gatemcp.ValidCoin(coin) {
		err := fmt.Errorf("invalid coin %q", args.Symbol)
		return marshalToolError("invalid_args", err.Error()), err
	}
	if r.deps.MarketIntelFn != nil {
		res, err := r.deps.MarketIntelFn(ctx, coin)
		if err != nil {
			return marshalToolError("upstream_unavailable", err.Error()), err
		}
		out, _ := json.Marshal(res)
		return string(out), nil
	}

	client := gatemcp.Shared()
	res := &MarketIntelligenceResult{Coin: coin}
	refPrice := 0.0
	if data, _, ok := r.findMarketData(args.Symbol); ok && data != nil {
		refPrice = data.CurrentPrice
	}
	var (
		sent     *gatemcp.Sentiment
		sentErr  error
		coinNews []gatemcp.NewsItem
		newsErr  error
		anncs    []gatemcp.NewsItem
		ta       *gatemcp.TechnicalAnalysis
		heatmap  *gatemcp.LiquidationHeatmapSummary
		wg       sync.WaitGroup
	)
	wg.Add(5)
	go func() {
		defer wg.Done()
		sent, sentErr = client.SocialSentiment(ctx, coin)
	}()
	go func() {
		defer wg.Done()
		coinNews, newsErr = client.NewsByCoin(ctx, coin, 5)
		if (newsErr != nil || len(coinNews) == 0) && coin != "BTC" {
			if btcNews, bErr := client.News(ctx, 5); bErr == nil && len(btcNews) > 0 {
				coinNews, newsErr = btcNews, nil
			}
		}
	}()
	go func() {
		defer wg.Done()
		anncs, _ = client.Announcements(ctx, 3)
	}()
	go func() {
		defer wg.Done()
		ta, _ = client.TechnicalAnalysis(ctx, coin)
	}()
	go func() {
		defer wg.Done()
		heatmap, _ = client.LiquidationHeatmap(ctx, coin, refPrice)
	}()
	wg.Wait()

	if sentErr == nil && sent != nil {
		v := sent.OverallSentiment
		res.OverallSentiment = &v
		res.SentimentLabel = sent.SentimentLabel
		res.PositiveRatio = roundTo(sent.PositiveRatio, 3)
		res.NegativeRatio = roundTo(sent.NegativeRatio, 3)
	} else if sentErr != nil {
		res.Warnings = append(res.Warnings, "sentiment unavailable: "+sentErr.Error())
	}
	if newsErr == nil {
		for _, item := range coinNews {
			if strings.TrimSpace(item.Title) != "" {
				if coin == "BTC" {
					res.MarketBTCNewsHeadlines = append(res.MarketBTCNewsHeadlines, item.Title)
				} else {
					res.CoinNewsHeadlines = append(res.CoinNewsHeadlines, item.Title)
				}
			}
		}
	} else {
		res.Warnings = append(res.Warnings, "news unavailable: "+newsErr.Error())
	}
	for _, item := range anncs {
		if strings.TrimSpace(item.Title) != "" {
			res.Announcements = append(res.Announcements, item.Title)
		}
	}
	if ta != nil && (ta.Signal != "" || len(ta.Timeframes) > 0) {
		res.TechnicalAnalysis = ta
	}
	if heatmap != nil {
		res.LiquidationHeatmap = heatmap
	}
	out, _ := json.Marshal(res)
	return string(out), nil
}

func roundTo(v float64, decimals int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	pow := math.Pow10(decimals)
	return math.Round(v*pow) / pow
}

func marshalToolError(code, reason string) string {
	b, _ := json.Marshal(map[string]any{
		"error":  code,
		"reason": reason,
	})
	return string(b)
}

func truncateToolJSON(raw string, maxBytes int) string {
	cut := maxBytes - 80
	if cut < 0 {
		cut = 0
	}
	if cut > len(raw) {
		cut = len(raw)
	}
	for cut > 0 {
		for cut > 0 && !utf8.RuneStart(raw[cut]) {
			cut--
		}
		b, _ := json.Marshal(map[string]any{
			"truncated": true,
			"max_bytes": maxBytes,
			"excerpt":   raw[:cut],
		})
		if len(b) <= maxBytes {
			return string(b)
		}
		cut -= max(1, (len(b)-maxBytes)/2+1)
		if cut < 0 {
			cut = 0
		}
	}
	b, _ := json.Marshal(map[string]any{
		"truncated": true,
		"max_bytes": maxBytes,
		"excerpt":   "",
	})
	return string(b)
}

func summarizeToolOutput(raw string, maxRunes int) string {
	runes := []rune(raw)
	if len(runes) <= maxRunes {
		return raw
	}
	return string(runes[:maxRunes]) + "…"
}
