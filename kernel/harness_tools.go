package kernel

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"nofx/market"
	"nofx/mcp"
	"nofx/store"
)

const (
	defaultToolTimeout  = 5 * time.Second
	defaultToolMaxBytes = 8192
	maxKlineSliceLimit  = 60
	maxRecentItemsLimit = 20
)

// ToolNames in the strictly closed read-only forensic tool set exposed to the decision Harness.
const (
	ToolGetClosedKlinesSlice       = "get_closed_klines_slice"
	ToolGetContractMetrics         = "get_contract_metrics"
	ToolGetPositionsAndProtection  = "get_positions_and_protection"
	ToolGetRecentTradesAndDecision = "get_recent_trades_and_decisions"
	ToolGetTraderMemory            = "get_trader_memory"
)

// RecentDecisionSummary is a read-only digest returned by get_recent_trades_and_decisions.
type RecentDecisionSummary struct {
	CycleNumber int    `json:"cycle_number"`
	Timestamp   string `json:"timestamp"`
	Success     bool   `json:"success"`
	Summary     string `json:"summary"`
}

// ReadOnlyToolDeps supplies read-only data sources to the closed-set forensic tool registry.
type ReadOnlyToolDeps struct {
	Context         *Context
	Memories        []CompactMemory
	RecentDecisions []RecentDecisionSummary
	ToolTimeout     time.Duration
	MaxResultBytes  int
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
				Description: "Read older verified CLOSED kline bars from the current snapshot (never forming bars). The initial prompt already contains the latest 8 closed bars (offset 0-7); call this only for offset >= 8 or a deeper slice.",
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
				Description: "Read raw-precision price, funding, OI average, and primary-timeframe ema20/macd/rsi7. Price, funding, oi_usd, oi_avg, and oi_vs_avg are already in the initial prompt header; call only if raw precision is needed.",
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
				Description: "Read recent closed trades and recent decision cycle summaries.",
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
				Description: "Read active non-expired cross-cycle trading memories (optional symbol filter).",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{"symbol": map[string]any{"type": "string"}},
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
	for _, b := range slice {
		rows = append(rows, fmt.Sprintf("%s,%.6g,%.6g,%.6g,%.6g,%.4g",
			time.UnixMilli(b.Time).UTC().Format(time.RFC3339),
			b.Open, b.High, b.Low, b.Close, b.Volume))
	}
	out, _ := json.Marshal(map[string]any{
		"symbol":         sym,
		"timeframe":      tf,
		"closed_at":      time.UnixMilli(ev.CloseTimeMs).UTC().Format(time.RFC3339),
		"total_closed":   len(bars),
		"offset":         args.Offset,
		"returned_count": len(rows),
		"format":         "time,open,high,low,close,volume",
		"bars":           rows,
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
