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
	Symbol           string  `json:"symbol,omitempty"`
	Thesis           string  `json:"thesis"`
	KeyLevels        string  `json:"key_levels,omitempty"`
	TriggerCond      string  `json:"trigger_cond,omitempty"`
	InvalidationCond string  `json:"invalidation_cond,omitempty"`
	Bias             string  `json:"bias,omitempty"`
	SetupType        string  `json:"setup_type,omitempty"`
	WatchAbove       float64 `json:"watch_above,omitempty"`
	WatchBelow       float64 `json:"watch_below,omitempty"`
	WatchZoneLow     float64 `json:"watch_zone_low,omitempty"`
	WatchZoneHigh    float64 `json:"watch_zone_high,omitempty"`
	ConfirmTimeframe string  `json:"confirm_timeframe,omitempty"`
	InvalidateAbove  float64 `json:"invalidate_above,omitempty"`
	InvalidateBelow  float64 `json:"invalidate_below,omitempty"`
	PlannedEntry     float64 `json:"planned_entry,omitempty"`
	PlannedSL        float64 `json:"planned_sl,omitempty"`
	PlannedTP        float64 `json:"planned_tp,omitempty"`
	PlannedLeverage  int     `json:"planned_leverage,omitempty"`
	TriggerCount     int     `json:"trigger_count,omitempty"`
	ExpiresAt        string  `json:"expires_at,omitempty"`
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

func alignedFloatAt(values []float64, klineLen, barIdx int) (float64, bool) {
	if barIdx < 0 || barIdx >= klineLen || len(values) == 0 {
		return 0, false
	}
	idx := len(values) - (klineLen - barIdx)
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

func formatCompactUSD(v float64) string {
	abs := math.Abs(v)
	switch {
	case abs >= 1e9:
		return fmt.Sprintf("%.2fB", v/1e9)
	case abs >= 1e6:
		return fmt.Sprintf("%.2fM", v/1e6)
	case abs >= 1e3:
		return fmt.Sprintf("%.1fK", v/1e3)
	default:
		return fmt.Sprintf("%.0f", v)
	}
}

// RenderCompactUserPrompt builds the default bounded-harness input prompt:
// compact multi-timeframe closed-bar structural summaries + regime + derivatives +
// recent window + account/risk budget/positions/effective protection snapshot +
// active cross-cycle memories & watchpoints + recent trades/cycles digest.
func RenderCompactUserPrompt(ctx *Context, cfg *store.StrategyConfig, memories []CompactMemory, recentBars int) string {
	if ctx == nil {
		return ""
	}
	if recentBars <= 0 {
		recentBars = DefaultCompactRecentBars
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("## Snapshot\nTime: %s | Cycle: #%d | Runtime: %d min",
		ctx.CurrentTime, ctx.CallCount, ctx.RuntimeMinutes))
	if reason := strings.TrimSpace(ctx.TriggerReason); reason != "" {
		sb.WriteString(fmt.Sprintf(" | Trigger: %s", reason))
	}
	sb.WriteByte('\n')

	marginModeLabel := "isolated"
	if ctx.IsCrossMargin {
		marginModeLabel = "cross"
	}
	sb.WriteString(fmt.Sprintf(
		"Account: principal=%.2f equity=%.2f available=%.2f uPnL=%+.2f margin_used=%.1f%% mode=%s positions=%d\n",
		ctx.Account.Principal, ctx.Account.TotalEquity, ctx.Account.AvailableBalance,
		ctx.Account.UnrealizedPnL, ctx.Account.MarginUsedPct, marginModeLabel, ctx.Account.PositionCount))

	trigReason := strings.TrimSpace(ctx.TriggerReason)
	if strings.HasPrefix(trigReason, "watchpoint_hit:") {
		sb.WriteString(fmt.Sprintf(
			"WatchpointWakeup: %s — evaluate the armed setup against latest closed bars + L2 book/flow (`simulate_trade_plan` + `get_order_book_and_flow`), then either execute, update `<memory>` with new levels, or invalidate it.\n",
			trigReason))
		// Surface the triggered watchpoint's full blueprint upfront so the model can immediately verify it.
		parts := strings.SplitN(strings.TrimPrefix(trigReason, "watchpoint_hit:"), ":", 2)
		if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
			hitSym := normalizeClosedBarSymbol(parts[0])
			for _, m := range memories {
				if normalizeClosedBarSymbol(m.Symbol) == hitSym {
					sb.WriteString(fmt.Sprintf("  ArmedBlueprint[%s]: bias=%s setup=%s plan=[entry=%.6g sl=%.6g tp=%.6g lev=%dx]",
						m.Symbol, m.Bias, m.SetupType, m.PlannedEntry, m.PlannedSL, m.PlannedTP, m.PlannedLeverage))
					if m.TriggerCond != "" {
						sb.WriteString(fmt.Sprintf(" trigger=%q", m.TriggerCond))
					}
					if m.InvalidationCond != "" {
						sb.WriteString(fmt.Sprintf(" inv=%q", m.InvalidationCond))
					}
					sb.WriteByte('\n')
					break
				}
			}
		}
	} else if strings.HasPrefix(trigReason, "position_milestone:") {
		sb.WriteString(fmt.Sprintf(
			"PositionMilestoneWakeup: %s — open position reached a profit/risk milestone; evaluate tightening SL to breakeven (`update_stop_loss`), arming a native trailing stop (`set_trailing_stop`), or taking partial profit (`close_*_partial`).\n",
			trigReason))
	}

	if cfg != nil && ctx.Account.Principal > 0 {
		posPct := cfg.RiskControl.PositionPercent
		if posPct <= 0 {
			posPct = store.DefaultPositionPercent
		}
		if notional, err := openNotional(ctx.Account.Principal, posPct); err == nil && notional > 0 {
			maxLoss := ctx.Account.Principal * MaxLossPercentOfPrincipal / 100
			maxSLDistPct := maxLoss / notional * 100
			sb.WriteString(fmt.Sprintf(
				"Risk: notional=%.2f max_sl=%.2f(%.0f%%,<=%.2f%%) lev<=%dx/%dx max_pos=%d\n",
				notional, maxLoss, MaxLossPercentOfPrincipal, maxSLDistPct,
				cfg.RiskControl.BTCETHMaxLeverage, cfg.RiskControl.AltcoinMaxLeverage, cfg.RiskControl.MaxPositions))
		}
	}

	if len(ctx.Positions) > 0 {
		var longExp, shortExp float64
		for _, pos := range ctx.Positions {
			val := pos.PositionValue
			if val <= 0 {
				val = math.Abs(pos.Quantity) * pos.MarkPrice
			}
			if strings.EqualFold(pos.Side, "short") {
				shortExp += val
			} else {
				longExp += val
			}
		}
		sb.WriteString(fmt.Sprintf("\n## Open Positions & Effective Protection (exposure: long=$%.2f short=$%.2f net=$%+.2f)\n",
			longExp, shortExp, longExp-shortExp))
		for _, pos := range ctx.Positions {
			status := pos.ProtectionStatus
			if status == "" {
				status = ProtectionStatusNotCaptured
			}
			partial := "unavailable"
			if pos.CanPartialClose {
				partial = "available"
			} else if reason := strings.TrimSpace(pos.PartialCloseUnavailableReason); reason != "" {
				partial = fmt.Sprintf("unavailable (%s)", reason)
			}
			sb.WriteString(fmt.Sprintf(
				"- %s %s qty=%.6g entry=%.6g mark=%.6g lev=%dx uPnL=%+.4f (%.2f%% peak=%.1f%%) prot=%s coverage=%v SL=%.6g TP=%.6g partial_close=%s",
				pos.Symbol, strings.ToUpper(pos.Side), pos.Quantity, pos.EntryPrice, pos.MarkPrice,
				pos.Leverage, pos.UnrealizedPnL, pos.UnrealizedPnLPct, pos.PeakPnLPct, status, pos.ProtectionCoverageValid,
				pos.StopLoss, pos.TakeProfit, partial))
			if pos.EntryPrice > 0 && pos.MarkPrice > 0 {
				isShort := strings.EqualFold(pos.Side, "short")
				// Approximate breakeven after 0.10% round-trip Gate taker fee.
				be := pos.EntryPrice * 1.001
				if isShort {
					be = pos.EntryPrice * 0.999
				}
				sb.WriteString(fmt.Sprintf(" be=%.6g", be))
				if pos.StopLoss > 0 {
					riskDist := math.Abs(pos.EntryPrice - pos.StopLoss)
					if riskDist > 0 {
						pnlDist := pos.MarkPrice - pos.EntryPrice
						if isShort {
							pnlDist = pos.EntryPrice - pos.MarkPrice
						}
						sb.WriteString(fmt.Sprintf(" R=%+.2f", pnlDist/riskDist))
					}
					distSL := math.Abs(pos.MarkPrice-pos.StopLoss) / pos.MarkPrice * 100
					sb.WriteString(fmt.Sprintf(" dist_sl=%.2f%%", distSL))
				}
				if pos.TakeProfit > 0 {
					distTP := math.Abs(pos.TakeProfit-pos.MarkPrice) / pos.MarkPrice * 100
					sb.WriteString(fmt.Sprintf(" dist_tp=%.2f%%", distTP))
				}
				if pos.LiquidationPrice > 0 {
					distLiq := math.Abs(pos.MarkPrice-pos.LiquidationPrice) / pos.MarkPrice * 100
					sb.WriteString(fmt.Sprintf(" dist_liq=%.2f%%", distLiq))
				}
			}
			if status == ProtectionStatusSLOnly && pos.StopLoss > 0 {
				sb.WriteString(" [TP_MISSING: call update_take_profit to restore]")
			}
			if pos.TrailingStopOrderID != "" {
				sb.WriteString(fmt.Sprintf(" trail=%s", pos.TrailingStopOffset))
				if pos.TrailingStopActivation > 0 {
					sb.WriteString(fmt.Sprintf("@%.6g", pos.TrailingStopActivation))
				}
				if pos.TrailingStopTrigger > 0 {
					sb.WriteString(fmt.Sprintf("(trig=%.6g)", pos.TrailingStopTrigger))
				}
			}
			if pos.ProtectionUnavailableReason != "" {
				sb.WriteString(fmt.Sprintf(" reason=%q", pos.ProtectionUnavailableReason))
			}
			if pos.EntryTimeMs > 0 && pos.SnapshotTimeMs > 0 {
				secs := pos.HoldingSeconds
				if secs < 0 {
					secs = 0
				}
				sb.WriteString(fmt.Sprintf(" held=%s", FormatHoldingDuration(secs)))
			}
			if pos.OpenDecisionID > 0 {
				sb.WriteString(fmt.Sprintf(" open_decision=#%d", pos.OpenDecisionID))
			}
			if pos.Invalidation != "" {
				sb.WriteString(fmt.Sprintf(" invalidation=%q", pos.Invalidation))
			}
			if pos.LastProtectionResult != "" {
				sb.WriteString(fmt.Sprintf(" last_prot=%q", pos.LastProtectionResult))
			}
			sb.WriteByte('\n')
		}
		sb.WriteString("Partial close: only positions marked partial_close=available may use close_long_partial / close_short_partial (0 < close_percent < 100).\n")
		sb.WriteString("Protection update: positions with both_active SL/TP may use update_stop_loss / update_take_profit / set_trailing_stop / cancel_trailing_stop; positions marked sl_only may use update_take_profit to restore TP; never mutate unreadable positions.\n")
	} else {
		sb.WriteString("\n## Open Positions\nNone\n")
	}

	if cfg != nil && ctx.MarketReference != nil && len(cfg.MarketReference) > 0 {
		lang := LangEnglish
		if cfg.Language == "zh" {
			lang = LangChinese
		}
		// Built once per context: the harness reads the same summary back for
		// the audit, so the record and the request cannot diverge.
		if ctx.MarketReferenceSummary == nil {
			ctx.MarketReferenceSummary = BuildMarketReferenceSummary(ctx.MarketReference, cfg.MarketReference, RelevanceFromContext(ctx), MarketReferenceSummaryTokenBudget, lang)
		}
		sb.WriteByte('\n')
		sb.WriteString(ctx.MarketReferenceSummary.Text)
	}

	if ctx.TradingStats != nil && ctx.TradingStats.TotalTrades > 0 {
		var winLoss float64
		if ctx.TradingStats.AvgLoss > 0 {
			winLoss = ctx.TradingStats.AvgWin / ctx.TradingStats.AvgLoss
		}
		sb.WriteString(fmt.Sprintf(
			"\n## Stats\ntrades=%d pf=%.2f sharpe=%.2f wl=%.2f net_pnl=%+.2f max_dd=%.1f%%\n",
			ctx.TradingStats.TotalTrades, ctx.TradingStats.ProfitFactor,
			ctx.TradingStats.SharpeRatio, winLoss, ctx.TradingStats.TotalPnL, ctx.TradingStats.MaxDrawdownPct))
	}

	if len(memories) > 0 {
		sb.WriteString("\n## Active Cross-Cycle Memories\n")
		sb.WriteString("Check these prior levels/watchpoints against the latest closed bars before re-deriving a thesis.\n")
		for _, m := range memories {
			sym := m.Symbol
			if sym == "" {
				sym = "GLOBAL"
			}
			sb.WriteString(fmt.Sprintf("- [%s] thesis=%q", sym, m.Thesis))
			if m.Bias != "" {
				sb.WriteString(fmt.Sprintf(" bias=%s", m.Bias))
			}
			if m.SetupType != "" {
				sb.WriteString(fmt.Sprintf(" setup_type=%s", m.SetupType))
			}
			if m.KeyLevels != "" {
				sb.WriteString(fmt.Sprintf(" key_levels=%s", m.KeyLevels))
			}
			if m.WatchZoneLow > 0 && m.WatchZoneHigh > 0 {
				sb.WriteString(fmt.Sprintf(" watch_zone=[%.6g,%.6g]", m.WatchZoneLow, m.WatchZoneHigh))
			}
			if m.WatchAbove > 0 {
				sb.WriteString(fmt.Sprintf(" watch_above=%.6g", m.WatchAbove))
			}
			if m.WatchBelow > 0 {
				sb.WriteString(fmt.Sprintf(" watch_below=%.6g", m.WatchBelow))
			}
			if m.ConfirmTimeframe != "" {
				sb.WriteString(fmt.Sprintf(" confirm_tf=%s", m.ConfirmTimeframe))
			}
			if m.InvalidateAbove > 0 {
				sb.WriteString(fmt.Sprintf(" inv_above=%.6g", m.InvalidateAbove))
			}
			if m.InvalidateBelow > 0 {
				sb.WriteString(fmt.Sprintf(" inv_below=%.6g", m.InvalidateBelow))
			}
			if m.PlannedSL > 0 || m.PlannedTP > 0 {
				sb.WriteString(fmt.Sprintf(" plan=[entry=%.6g,sl=%.6g,tp=%.6g,lev=%dx]", m.PlannedEntry, m.PlannedSL, m.PlannedTP, m.PlannedLeverage))
			}
			if m.TriggerCount > 0 {
				sb.WriteString(fmt.Sprintf(" triggered=%dx", m.TriggerCount))
			}
			if m.TriggerCond != "" {
				sb.WriteString(fmt.Sprintf(" trigger_cond=%q", m.TriggerCond))
			}
			if m.InvalidationCond != "" {
				sb.WriteString(fmt.Sprintf(" invalidation_cond=%q", m.InvalidationCond))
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

	// Precompute regime + relative strength vs BTC once per symbol so we can render
	// a crisp Opportunity Ranking Banner without duplicating computation.
	var btcData *market.Data
	for sym, d := range ctx.MarketDataMap {
		if d != nil && positionBaseKey(sym) == "BTC" {
			btcData = d
			break
		}
	}
	regimes := make(map[string]CoinRegime, len(symbols))
	type rankedCandidate struct {
		sym    string
		regime CoinRegime
	}
	ranked := make([]rankedCandidate, 0, len(symbols))
	for _, sym := range symbols {
		data := ctx.MarketDataMap[sym]
		if data == nil {
			continue
		}
		r := SummarizeCoinRegimeWithBTC(data, btcData)
		regimes[sym] = r
		if len(r.Timeframes) > 0 {
			ranked = append(ranked, rankedCandidate{sym: sym, regime: r})
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		ai := math.Abs(float64(ranked[i].regime.ConfluenceScore))
		aj := math.Abs(float64(ranked[j].regime.ConfluenceScore))
		if ai != aj {
			return ai > aj
		}
		return ranked[i].sym < ranked[j].sym
	})

	sb.WriteString("\n## Compact Closed-Bar Market Summary\n")
	sb.WriteString(fmt.Sprintf("CLOSED bars only (never forming tail bars); latest %d closed bars/TF + regime. Call tools only for offset>=%d bars, L2 book, `simulate_trade_plan`, or intel.\n", recentBars, recentBars))
	if len(ranked) >= 2 {
		rankParts := make([]string, 0, min(len(ranked), 6))
		for i, rc := range ranked {
			if i >= 6 {
				break
			}
			item := fmt.Sprintf("%d.%s(%s%+d,%s", i+1, positionBaseKey(rc.sym), rc.regime.SetupGrade, rc.regime.ConfluenceScore, rc.regime.Regime)
			if math.Abs(rc.regime.RelStrengthVsBTC) >= 0.3 {
				item += fmt.Sprintf(",rs%+.1f%%", rc.regime.RelStrengthVsBTC)
			}
			item += ")"
			rankParts = append(rankParts, item)
		}
		sb.WriteString("Rank: " + strings.Join(rankParts, " ") + "\n")
	}

	tfOrder := []string{"10s", "1m", "5m", "15m", "30m", "1h", "4h", "8h", "1d", "7d", "1w", "30d"}
	for _, sym := range symbols {
		data := ctx.MarketDataMap[sym]
		if data == nil {
			continue
		}
		regime := regimes[sym]
		sb.WriteString(fmt.Sprintf("\n### %s | price=%.6g | chg1h=%+.2f%% chg4h=%+.2f%%",
			sym, data.CurrentPrice, data.PriceChange1h, data.PriceChange4h))
		if math.Abs(regime.RelStrengthVsBTC) >= 0.1 {
			sb.WriteString(fmt.Sprintf(" rs_btc=%+.2f%%", regime.RelStrengthVsBTC))
		}
		if st15, ok15 := regime.Timeframes["15m"]; ok15 && st15.ATRPercent > 0 {
			sb.WriteString(fmt.Sprintf(" atr15m=%.2f%%", st15.ATRPercent))
		}
		if data.FundingRate != nil {
			sb.WriteString(fmt.Sprintf(" | funding=%.6f", *data.FundingRate))
		}
		if data.OpenInterest != nil && data.OpenInterest.Latest > 0 {
			sb.WriteString(fmt.Sprintf(" | oi_usd=%.0f", data.OpenInterest.Latest))
			if data.OpenInterest.Average > 0 {
				oiDelta := (data.OpenInterest.Latest - data.OpenInterest.Average) / data.OpenInterest.Average * 100
				sb.WriteString(fmt.Sprintf(" oi_avg=%.0f oi_vs_avg=%+.1f%%", data.OpenInterest.Average, oiDelta))
			}
		}
		if data.Ticker != nil {
			if data.Ticker.BasisBps != 0 || data.Ticker.SpreadBps > 0 {
				sb.WriteString(fmt.Sprintf(" | basis=%+.1fbps spread=%.1fbps", data.Ticker.BasisBps, data.Ticker.SpreadBps))
			}
			if data.Ticker.FundingRateIndicative != 0 && (data.FundingRate == nil || math.Abs(data.Ticker.FundingRateIndicative-*data.FundingRate) >= 0.0001) {
				sb.WriteString(fmt.Sprintf(" indic_fr=%.6f", data.Ticker.FundingRateIndicative))
			}
		}
		if d := data.Derivatives; d != nil {
			var derivParts []string
			takerLSR := d.TakerLSR5m
			if takerLSR <= 0 {
				takerLSR = d.TakerLSR1h
			}
			if takerLSR > 0 {
				derivParts = append(derivParts, fmt.Sprintf("taker_lsr=%.2f", takerLSR))
			}
			if d.TopLSRSize > 0 {
				derivParts = append(derivParts, fmt.Sprintf("top_lsr=%.2f", d.TopLSRSize))
			}
			if d.AccountLSR > 0 {
				derivParts = append(derivParts, fmt.Sprintf("acct_lsr=%.2f", d.AccountLSR))
			}
			if d.OIChange1hPct != 0 {
				derivParts = append(derivParts, fmt.Sprintf("oi1h=%+.2f%%", d.OIChange1hPct))
			}
			if d.LiqLong1hUSD > 0 || d.LiqShort1hUSD > 0 {
				derivParts = append(derivParts, fmt.Sprintf("liq1h=L$%s/S$%s", formatCompactUSD(d.LiqLong1hUSD), formatCompactUSD(d.LiqShort1hUSD)))
			}
			if len(derivParts) > 0 {
				sb.WriteString(" | " + strings.Join(derivParts, " "))
			}
		}
		sb.WriteByte('\n')

		if len(regime.Timeframes) > 0 {
			sb.WriteString("  Regime: " + FormatCompactRegimeLine(regime) + "\n")
		}

		ordered := make([]string, 0, len(data.TimeframeData))
		for _, tf := range tfOrder {
			if _, ok := data.TimeframeData[tf]; ok {
				ordered = append(ordered, tf)
			}
		}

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

			tailLabel := series.LastBarStatus
			if series.LastBarStatus == "open" {
				tailLabel = "last bar OPEN (live, not closed)"
			}
			var metrics []string
			metrics = append(metrics, fmt.Sprintf("bars=%d", len(closedBars)))
			metrics = append(metrics, fmt.Sprintf("closed_at=%s", closedAtISO))
			metrics = append(metrics, fmt.Sprintf("tail=%s", tailLabel))
			metrics = append(metrics, fmt.Sprintf("close=%.6g", last.Close))
			klineLen := len(series.Klines)
			if v, ok := alignedFloatAt(series.EMA20Values, klineLen, idx); ok {
				metrics = append(metrics, fmt.Sprintf("ema20=%.6g", v))
			}
			if v, ok := alignedFloatAt(series.EMA50Values, klineLen, idx); ok {
				metrics = append(metrics, fmt.Sprintf("ema50=%.6g", v))
			}
			if v, ok := alignedFloatAt(series.RSI7Values, klineLen, idx); ok {
				metrics = append(metrics, fmt.Sprintf("rsi7=%.1f", v))
			}
			if v, ok := alignedFloatAt(series.RSI14Values, klineLen, idx); ok {
				metrics = append(metrics, fmt.Sprintf("rsi14=%.1f", v))
			}
			if v, ok := alignedFloatAt(series.MACDValues, klineLen, idx); ok {
				metrics = append(metrics, fmt.Sprintf("macd=%.4g", v))
			}
			if atr := closedBarATR14(series, closedBars, ev); atr > 0 {
				metrics = append(metrics, fmt.Sprintf("atr14=%.6g", atr))
			}
			if u, ok := alignedFloatAt(series.BOLLUpper, klineLen, idx); ok {
				if l, okL := alignedFloatAt(series.BOLLLower, klineLen, idx); okL {
					metrics = append(metrics, fmt.Sprintf("boll=[%.6g,%.6g]", l, u))
				}
			}
			metrics = append(metrics, fmt.Sprintf("swing20=[%.6g,%.6g]", lo20, hi20))
			if hi20 > lo20 && last.Close > 0 {
				pos20 := (last.Close - lo20) / (hi20 - lo20)
				distHi := (hi20 - last.Close) / last.Close * 100
				distLo := (lo20 - last.Close) / last.Close * 100
				metrics = append(metrics, fmt.Sprintf("pos20=%.2f", pos20))
				metrics = append(metrics, fmt.Sprintf("dist20=[%+.2f%%,%+.2f%%]", distLo, distHi))
			}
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

	if len(ctx.RecentOrders) > 0 {
		sb.WriteString("\n## Recent Trades (NET = gross − entry fee − exit fee + funding)\n")
		// Summarize recent win/loss streak and recently stopped-out symbols to deter revenge re-entry.
		streakType := ""
		streakCount := 0
		var recentStops []string
		seenStop := make(map[string]bool)
		for i, r := range ctx.RecentOrders {
			curType := "W"
			if r.NetPnL < 0 {
				curType = "L"
			}
			if i == 0 {
				streakType = curType
				streakCount = 1
			} else if curType == streakType && streakCount == i {
				streakCount++
			}
			if i < 5 && r.NetPnL < 0 && strings.Contains(strings.ToLower(r.ExitSource), "stop") && !seenStop[r.Symbol] {
				seenStop[r.Symbol] = true
				recentStops = append(recentStops, r.Symbol)
			}
		}
		if streakCount > 0 {
			sb.WriteString(fmt.Sprintf("Streak: %d%s", streakCount, streakType))
			if len(recentStops) > 0 {
				sb.WriteString(" | recent_stop_outs=[" + strings.Join(recentStops, ",") + "]")
			}
			sb.WriteByte('\n')
		}
		limit := len(ctx.RecentOrders)
		if limit > 5 {
			limit = 5
		}
		for _, r := range ctx.RecentOrders[:limit] {
			hold := r.HoldDuration
			if r.HoldSeconds > 0 {
				hold = FormatHoldingDuration(r.HoldSeconds)
			}
			basis := r.PnLPctBasis
			if basis == "" {
				basis = "margin"
			}
			exitSrc := r.ExitSource
			if exitSrc == "" {
				exitSrc = "unknown"
			}
			basisRef := r.BasisRef
			if basisRef == "" {
				if r.OpenDecisionID > 0 {
					basisRef = fmt.Sprintf("decision #%d", r.OpenDecisionID)
				} else {
					basisRef = "unavailable"
				}
			}
			sb.WriteString(fmt.Sprintf("- %s %s entry=%.6g exit=%.6g net=%+.6f (%+.2f%% %s) gross=%+.6f fees=%.6f/%.6f funding=%+.6f hold=%s exit=%s basis=%s\n",
				r.Symbol, strings.ToUpper(r.Side), r.EntryPrice, r.ExitPrice,
				r.NetPnL, r.PnLPct, basis, r.GrossPnL, r.EntryFee, r.ExitFee, r.FundingFee,
				hold, exitSrc, basisRef))
		}
	} else {
		// Emit explicit 0-trade line + last 3 cycle digests so the model does not waste a
		// whole round calling get_recent_trades_and_decisions just to confirm no prior stop-outs.
		sb.WriteString("\n## Recent\nclosed_trades=0")
		if len(ctx.RecentDecisions) > 0 {
			limit := len(ctx.RecentDecisions)
			if limit > 3 {
				limit = 3
			}
			parts := make([]string, 0, limit)
			for _, d := range ctx.RecentDecisions[:limit] {
				sum := strings.TrimSpace(d.Summary)
				if sum == "" {
					sum = "wait"
				}
				parts = append(parts, fmt.Sprintf("#%d=%s", d.CycleNumber, sum))
			}
			sb.WriteString(" cycles=[" + strings.Join(parts, ", ") + "]")
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}
