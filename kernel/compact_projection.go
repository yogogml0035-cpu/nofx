package kernel

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"nofx/market"
	"nofx/store"
)

// DefaultCompactRecentBars is the number of latest closed bars emitted per timeframe
// in the default compact projection so routine WAIT cycles fit cleanly in 1 turn.
const DefaultCompactRecentBars = 8

// CompactMemory is the read-only view of an active cross-cycle trader memory passed into prompts.
type CompactMemory struct {
	Symbol           string `json:"symbol,omitempty"`
	Thesis           string `json:"thesis"`
	KeyLevels        string `json:"key_levels,omitempty"`
	TriggerCond      string `json:"trigger_cond,omitempty"`
	InvalidationCond string `json:"invalidation_cond,omitempty"`
	ExpiresAt        string `json:"expires_at,omitempty"`
}

// ClosedBarWindow extracts all verified closed bars (excluding any trailing forming bar).
func ClosedBarWindow(series *market.TimeframeSeriesData) ([]market.KlineBar, market.ClosedBarEvidence) {
	if series == nil {
		return nil, market.ClosedBarEvidence{Status: market.ClosedBarStatusMissing, BarIndex: -1}
	}
	ev := series.ClosedEvidence()
	if ev.Status != market.ClosedBarStatusClosed || ev.BarIndex < 0 || ev.BarIndex >= len(series.Klines) {
		return nil, ev
	}
	return series.Klines[:ev.BarIndex+1], ev
}

func lastFloatAt(values []float64, idx int) (float64, bool) {
	if idx < 0 || idx >= len(values) {
		return 0, false
	}
	v := values[idx]
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func swingHighLow(bars []market.KlineBar, lookback int) (high, low float64) {
	if len(bars) == 0 {
		return 0, 0
	}
	start := 0
	if lookback > 0 && len(bars) > lookback {
		start = len(bars) - lookback
	}
	high = bars[start].High
	low = bars[start].Low
	for _, b := range bars[start+1:] {
		if b.High > high {
			high = b.High
		}
		if b.Low < low {
			low = b.Low
		}
	}
	return high, low
}

func volumeRatio20(bars []market.KlineBar) float64 {
	if len(bars) < 2 {
		return 0
	}
	last := bars[len(bars)-1].Volume
	end := len(bars) - 1
	start := end - 20
	if start < 0 {
		start = 0
	}
	var sum float64
	count := 0
	for i := start; i < end; i++ {
		sum += bars[i].Volume
		count++
	}
	if count == 0 || sum <= 0 {
		return 0
	}
	return last / (sum / float64(count))
}

// RenderCompactUserPrompt builds the default bounded-harness input prompt:
// compact multi-timeframe closed-bar structural summaries + recent window +
// account/positions/effective protection snapshot + active cross-cycle memories.
// Full raw historical kline slices remain available via read-only forensic tools.
func RenderCompactUserPrompt(ctx *Context, cfg *store.StrategyConfig, memories []CompactMemory, recentBars int) string {
	if ctx == nil {
		return ""
	}
	if recentBars <= 0 {
		recentBars = DefaultCompactRecentBars
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("## Snapshot\nTime: %s | Cycle: #%d | Runtime: %d min\n",
		ctx.CurrentTime, ctx.CallCount, ctx.RuntimeMinutes))

	sb.WriteString(fmt.Sprintf(
		"Account: principal=%.2f equity=%.2f available=%.2f uPnL=%+.2f margin_used=%.1f%% positions=%d\n",
		ctx.Account.Principal, ctx.Account.TotalEquity, ctx.Account.AvailableBalance,
		ctx.Account.UnrealizedPnL, ctx.Account.MarginUsedPct, ctx.Account.PositionCount))

	if len(ctx.Positions) > 0 {
		sb.WriteString("\n## Open Positions & Effective Protection\n")
		for _, pos := range ctx.Positions {
			status := pos.ProtectionStatus
			if status == "" {
				status = ProtectionStatusNotCaptured
			}
			sb.WriteString(fmt.Sprintf(
				"- %s %s qty=%.6g entry=%.6g mark=%.6g lev=%dx uPnL=%+.4f (%.2f%%) prot=%s coverage=%v SL=%.6g TP=%.6g",
				pos.Symbol, strings.ToUpper(pos.Side), pos.Quantity, pos.EntryPrice, pos.MarkPrice,
				pos.Leverage, pos.UnrealizedPnL, pos.UnrealizedPnLPct, status, pos.ProtectionCoverageValid,
				pos.StopLoss, pos.TakeProfit))
			if pos.ProtectionUnavailableReason != "" {
				sb.WriteString(fmt.Sprintf(" reason=%q", pos.ProtectionUnavailableReason))
			}
			if pos.Invalidation != "" {
				sb.WriteString(fmt.Sprintf(" invalidation=%q", pos.Invalidation))
			}
			sb.WriteByte('\n')
		}
	} else {
		sb.WriteString("\n## Open Positions\nNone\n")
	}

	if len(memories) > 0 {
		sb.WriteString("\n## Active Cross-Cycle Memories\n")
		for _, m := range memories {
			sym := m.Symbol
			if sym == "" {
				sym = "GLOBAL"
			}
			sb.WriteString(fmt.Sprintf("- [%s] thesis=%q", sym, m.Thesis))
			if m.KeyLevels != "" {
				sb.WriteString(fmt.Sprintf(" levels=%s", m.KeyLevels))
			}
			if m.TriggerCond != "" {
				sb.WriteString(fmt.Sprintf(" trigger=%q", m.TriggerCond))
			}
			if m.InvalidationCond != "" {
				sb.WriteString(fmt.Sprintf(" invalidation=%q", m.InvalidationCond))
			}
			if m.ExpiresAt != "" {
				sb.WriteString(fmt.Sprintf(" expires=%s", m.ExpiresAt))
			}
			sb.WriteByte('\n')
		}
	}

	symbols := make([]string, 0, len(ctx.MarketDataMap))
	for sym := range ctx.MarketDataMap {
		symbols = append(symbols, sym)
	}
	sort.Strings(symbols)

	sb.WriteString("\n## Compact Closed-Bar Market Summary\n")
	sb.WriteString("Use read-only tools (`get_closed_klines_slice`, `get_contract_metrics`, `get_positions_and_protection`, `get_recent_trades_and_decisions`, `get_trader_memory`) only when deeper evidence is needed.\n")

	tfOrder := []string{"5m", "15m", "30m", "1h", "4h", "1d"}
	for _, sym := range symbols {
		data := ctx.MarketDataMap[sym]
		if data == nil {
			continue
		}
		sb.WriteString(fmt.Sprintf("\n### %s | price=%.6g | chg1h=%+.2f%% chg4h=%+.2f%%",
			sym, data.CurrentPrice, data.PriceChange1h, data.PriceChange4h))
		if data.FundingRate != nil {
			sb.WriteString(fmt.Sprintf(" | funding=%.6f", *data.FundingRate))
		}
		if data.OpenInterest != nil && data.OpenInterest.Latest > 0 {
			sb.WriteString(fmt.Sprintf(" | oi_usd=%.0f", data.OpenInterest.Latest))
		}
		sb.WriteByte('\n')

		seen := make(map[string]bool, len(data.TimeframeData))
		ordered := make([]string, 0, len(data.TimeframeData))
		for _, tf := range tfOrder {
			if _, ok := data.TimeframeData[tf]; ok {
				ordered = append(ordered, tf)
				seen[tf] = true
			}
		}
		extra := make([]string, 0)
		for tf := range data.TimeframeData {
			if !seen[tf] {
				extra = append(extra, tf)
			}
		}
		sort.Strings(extra)
		ordered = append(ordered, extra...)

		for _, tf := range ordered {
			series := data.TimeframeData[tf]
			closedBars, ev := ClosedBarWindow(series)
			if len(closedBars) == 0 {
				sb.WriteString(fmt.Sprintf("  %s: closed_bar=unavailable (status=%s)\n", strings.ToUpper(tf), ev.Status))
				continue
			}
			closedAtISO := time.UnixMilli(ev.CloseTimeMs).UTC().Format(time.RFC3339)
			idx := ev.BarIndex
			last := closedBars[len(closedBars)-1]
			hi20, lo20 := swingHighLow(closedBars, 20)
			hi60, lo60 := swingHighLow(closedBars, 60)
			volRatio := volumeRatio20(closedBars)

			var metrics []string
			metrics = append(metrics, fmt.Sprintf("bars=%d", len(closedBars)))
			metrics = append(metrics, fmt.Sprintf("closed_at=%s", closedAtISO))
			metrics = append(metrics, fmt.Sprintf("tail=%s", series.LastBarStatus))
			metrics = append(metrics, fmt.Sprintf("close=%.6g", last.Close))
			if v, ok := lastFloatAt(series.EMA20Values, idx); ok {
				metrics = append(metrics, fmt.Sprintf("ema20=%.6g", v))
			}
			if v, ok := lastFloatAt(series.EMA50Values, idx); ok {
				metrics = append(metrics, fmt.Sprintf("ema50=%.6g", v))
			}
			if v, ok := lastFloatAt(series.RSI7Values, idx); ok {
				metrics = append(metrics, fmt.Sprintf("rsi7=%.1f", v))
			}
			if v, ok := lastFloatAt(series.RSI14Values, idx); ok {
				metrics = append(metrics, fmt.Sprintf("rsi14=%.1f", v))
			}
			if v, ok := lastFloatAt(series.MACDValues, idx); ok {
				metrics = append(metrics, fmt.Sprintf("macd=%.4g", v))
			}
			if series.ATR14 > 0 {
				metrics = append(metrics, fmt.Sprintf("atr14=%.6g", series.ATR14))
			}
			if u, ok := lastFloatAt(series.BOLLUpper, idx); ok {
				if l, okL := lastFloatAt(series.BOLLLower, idx); okL {
					metrics = append(metrics, fmt.Sprintf("boll=[%.6g,%.6g]", l, u))
				}
			}
			metrics = append(metrics, fmt.Sprintf("swing20=[%.6g,%.6g]", lo20, hi20))
			metrics = append(metrics, fmt.Sprintf("swing60=[%.6g,%.6g]", lo60, hi60))
			if volRatio > 0 {
				metrics = append(metrics, fmt.Sprintf("vol_r20=%.2f", volRatio))
			}
			sb.WriteString(fmt.Sprintf("  %s: %s\n", strings.ToUpper(tf), strings.Join(metrics, " ")))

			start := len(closedBars) - recentBars
			if start < 0 {
				start = 0
			}
			sb.WriteString("    t,o,h,l,c,v:\n")
			for _, b := range closedBars[start:] {
				sb.WriteString(fmt.Sprintf("    %s,%.6g,%.6g,%.6g,%.6g,%.4g\n",
					time.UnixMilli(b.Time).UTC().Format("01-02T15:04"),
					b.Open, b.High, b.Low, b.Close, b.Volume))
			}
		}
	}

	if cfg != nil && len(ctx.RecentOrders) > 0 {
		sb.WriteString("\n## Recent Trades\n")
		limit := len(ctx.RecentOrders)
		if limit > 5 {
			limit = 5
		}
		for _, r := range ctx.RecentOrders[:limit] {
			sb.WriteString(fmt.Sprintf("- %s %s entry=%.6g exit=%.6g net=%+.4f (%s)\n",
				r.Symbol, r.Side, r.EntryPrice, r.ExitPrice, r.NetPnL, r.ExitTime))
		}
	}
	return sb.String()
}
