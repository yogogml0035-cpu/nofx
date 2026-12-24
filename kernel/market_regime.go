package kernel

import (
	"fmt"
	"math"
	"strings"

	"nofx/market"
)

// TimeframeStructure captures deterministic closed-bar market structure, trend,
// volatility state, momentum turn, VWAP, RSI divergence, candle sweep/rejection,
// and nearest pivot levels for a single timeframe.
type TimeframeStructure struct {
	Timeframe       string  `json:"timeframe"`
	TrendStructure  string  `json:"trend_structure"`  // HH_HL | LH_LL | HH_LL | LH_HL | range
	EMAAlign        string  `json:"ema_align"`        // bull | bear | mixed
	EMA20SlopeBps   float64 `json:"ema20_slope_bps"`  // 5-bar EMA20 slope in basis points
	VolState        string  `json:"vol_state"`        // squeeze | normal | expanded
	BBWidthPct      float64 `json:"bb_width_pct"`     // (upper - lower) / mid * 100
	Momentum        string  `json:"momentum"`         // rising | falling | bull_turn | bear_turn | flat
	VWAP20          float64 `json:"vwap20,omitempty"` // 20-bar closed VWAP
	DistVWAPATR     float64 `json:"dist_vwap_atr,omitempty"`
	RSIDivergence   string  `json:"rsi_divergence,omitempty"` // bull_div | bear_div
	CandleSignal    string  `json:"candle_signal,omitempty"`  // bull_sweep | bear_sweep | strong_bull | strong_bear
	PivotSupport    float64 `json:"pivot_support"`            // nearest closed swing low <= close
	PivotResistance float64 `json:"pivot_resistance"`         // nearest closed swing high >= close
	DistSupportATR  float64 `json:"dist_support_atr"`         // (close - support) / ATR14
	DistResistATR   float64 `json:"dist_resist_atr"`          // (resistance - close) / ATR14
	ATRPercent      float64 `json:"atr_percent"`              // ATR14 / close * 100
}

// CoinRegime synthesizes multi-timeframe alignment, nearest key structure,
// live forming-bar delta (clearly separated from closed bars), and Gate derivatives flow.
type CoinRegime struct {
	Symbol           string                        `json:"symbol"`
	Regime           string                        `json:"regime"` // aligned_bull | aligned_bear | pullback_in_uptrend | rally_in_downtrend | squeeze_coil | chop_range
	MacroBias        string                        `json:"macro_bias"`
	MicroBias        string                        `json:"micro_bias"`
	OIPriceQuadrant  string                        `json:"oi_price_quadrant,omitempty"` // long_build | short_build | short_cover | long_unwind
	OrderflowBias    string                        `json:"orderflow_bias,omitempty"`    // bull_flow | bear_flow | crowded_long | crowded_short | balanced
	LiveVsClosedPct  float64                       `json:"live_vs_closed_pct,omitempty"`
	NearestSupport   float64                       `json:"nearest_support,omitempty"`
	NearestResist    float64                       `json:"nearest_resist,omitempty"`
	NearestSupDistAT float64                       `json:"nearest_sup_dist_atr,omitempty"`
	NearestResDistAT float64                       `json:"nearest_res_dist_atr,omitempty"`
	VWAPDistATR      float64                       `json:"vwap_dist_atr,omitempty"`
	EdgeSignals      []string                      `json:"edge_signals,omitempty"`
	Timeframes       map[string]TimeframeStructure `json:"timeframes"`
}

// AnalyzeTimeframeStructure computes deterministic structure strictly from verified closed bars.
func AnalyzeTimeframeStructure(series *market.TimeframeSeriesData) (TimeframeStructure, bool) {
	bars, ev := ClosedBarWindow(series)
	if len(bars) < 5 {
		return TimeframeStructure{}, false
	}
	idx := ev.BarIndex
	klineLen := len(series.Klines)
	last := bars[len(bars)-1]
	if last.Close <= 0 {
		return TimeframeStructure{}, false
	}

	st := TimeframeStructure{
		Timeframe:      strings.ToLower(series.Timeframe),
		TrendStructure: "range",
		EMAAlign:       "mixed",
		VolState:       "normal",
		Momentum:       "flat",
	}

	// 1. Fractal pivot highs & lows (3-bar local extrema over last 40 closed bars).
	window := bars
	windowOffset := 0
	if len(window) > 40 {
		windowOffset = len(window) - 40
		window = window[windowOffset:]
	}
	var pivotHighs, pivotLows []float64
	var pivotHighIdx, pivotLowIdx []int
	for i := 1; i < len(window)-1; i++ {
		if window[i].High >= window[i-1].High && window[i].High >= window[i+1].High &&
			(window[i].High > window[i-1].High || window[i].High > window[i+1].High) {
			pivotHighs = append(pivotHighs, window[i].High)
			pivotHighIdx = append(pivotHighIdx, windowOffset+i)
		}
		if window[i].Low <= window[i-1].Low && window[i].Low <= window[i+1].Low &&
			(window[i].Low < window[i-1].Low || window[i].Low < window[i+1].Low) {
			pivotLows = append(pivotLows, window[i].Low)
			pivotLowIdx = append(pivotLowIdx, windowOffset+i)
		}
	}
	if len(pivotHighs) >= 2 && len(pivotLows) >= 2 {
		hh := pivotHighs[len(pivotHighs)-1] > pivotHighs[len(pivotHighs)-2]
		hl := pivotLows[len(pivotLows)-1] > pivotLows[len(pivotLows)-2]
		switch {
		case hh && hl:
			st.TrendStructure = "HH_HL"
		case !hh && !hl:
			st.TrendStructure = "LH_LL"
		case hh && !hl:
			st.TrendStructure = "HH_LL"
		case !hh && hl:
			st.TrendStructure = "LH_HL"
		}
	}

	// Nearest closed pivot support <= close and resistance >= close.
	for _, lo := range pivotLows {
		if lo <= last.Close && (st.PivotSupport == 0 || lo > st.PivotSupport) {
			st.PivotSupport = lo
		}
	}
	for _, hi := range pivotHighs {
		if hi >= last.Close && (st.PivotResistance == 0 || hi < st.PivotResistance) {
			st.PivotResistance = hi
		}
	}
	if st.PivotSupport == 0 || st.PivotResistance == 0 {
		hi20, lo20 := swingHighLow(bars, 20)
		if st.PivotSupport == 0 {
			st.PivotSupport = lo20
		}
		if st.PivotResistance == 0 {
			st.PivotResistance = hi20
		}
	}

	// 2. EMA alignment and 5-bar EMA20 slope.
	ema20, hasEMA20 := alignedFloatAt(series.EMA20Values, klineLen, idx)
	ema50, hasEMA50 := alignedFloatAt(series.EMA50Values, klineLen, idx)
	if hasEMA20 && hasEMA50 {
		switch {
		case last.Close > ema20 && ema20 > ema50:
			st.EMAAlign = "bull"
		case last.Close < ema20 && ema20 < ema50:
			st.EMAAlign = "bear"
		default:
			st.EMAAlign = "mixed"
		}
	} else if hasEMA20 {
		if last.Close > ema20 {
			st.EMAAlign = "bull"
		} else if last.Close < ema20 {
			st.EMAAlign = "bear"
		}
	}
	if hasEMA20 && idx >= 5 {
		if prevEMA20, ok := alignedFloatAt(series.EMA20Values, klineLen, idx-5); ok && prevEMA20 > 0 {
			st.EMA20SlopeBps = (ema20 - prevEMA20) / prevEMA20 * 10000
		}
	}

	// 3. Volatility / Bollinger squeeze state & ATR distances (strictly closed-bar ATR14).
	atr := closedBarATR14(series, bars, ev)
	if atr > 0 {
		st.ATRPercent = atr / last.Close * 100
		if st.PivotSupport > 0 {
			st.DistSupportATR = (last.Close - st.PivotSupport) / atr
		}
		if st.PivotResistance > 0 {
			st.DistResistATR = (st.PivotResistance - last.Close) / atr
		}
	}
	if upper, okU := alignedFloatAt(series.BOLLUpper, klineLen, idx); okU {
		if lower, okL := alignedFloatAt(series.BOLLLower, klineLen, idx); okL && upper > lower {
			mid := (upper + lower) / 2
			if mid > 0 {
				st.BBWidthPct = (upper - lower) / mid * 100
				switch {
				case st.ATRPercent > 0 && st.BBWidthPct <= st.ATRPercent*2.2:
					st.VolState = "squeeze"
				case st.BBWidthPct < 1.0:
					st.VolState = "squeeze"
				case st.ATRPercent > 0 && st.BBWidthPct >= st.ATRPercent*5.5:
					st.VolState = "expanded"
				case st.BBWidthPct > 5.0:
					st.VolState = "expanded"
				}
			}
		}
	}

	// 4. MACD momentum slope & inflection over last 3 closed bars.
	if m0, ok0 := alignedFloatAt(series.MACDValues, klineLen, idx); ok0 {
		if m1, ok1 := alignedFloatAt(series.MACDValues, klineLen, idx-1); ok1 {
			m2, ok2 := alignedFloatAt(series.MACDValues, klineLen, idx-2)
			d1 := m0 - m1
			d2 := 0.0
			if ok2 {
				d2 = m1 - m2
			}
			switch {
			case ok2 && d1 > 0 && d2 <= 0:
				st.Momentum = "bull_turn"
			case ok2 && d1 < 0 && d2 >= 0:
				st.Momentum = "bear_turn"
			case d1 > 0:
				st.Momentum = "rising"
			case d1 < 0:
				st.Momentum = "falling"
			}
		}
	}

	// 5. Closed-bar 20-bar VWAP & distance in ATR.
	vwapStart := len(bars) - 20
	if vwapStart < 0 {
		vwapStart = 0
	}
	var pvSum, volSum float64
	for _, b := range bars[vwapStart:] {
		if b.Volume > 0 {
			typ := (b.High + b.Low + b.Close) / 3
			pvSum += typ * b.Volume
			volSum += b.Volume
		}
	}
	if volSum > 0 {
		st.VWAP20 = pvSum / volSum
		if atr > 0 {
			st.DistVWAPATR = (last.Close - st.VWAP20) / atr
		}
	}

	// 6. Closed-bar RSI14 divergence across the last 2 fractal swing pivots (recent within 15 bars).
	if len(pivotLows) >= 2 && idx-pivotLowIdx[len(pivotLowIdx)-1] <= 12 {
		i1, i2 := pivotLowIdx[len(pivotLowIdx)-2], pivotLowIdx[len(pivotLowIdx)-1]
		if pivotLows[len(pivotLows)-1] < pivotLows[len(pivotLows)-2] {
			r1, ok1 := alignedFloatAt(series.RSI14Values, klineLen, i1)
			r2, ok2 := alignedFloatAt(series.RSI14Values, klineLen, i2)
			if ok1 && ok2 && r2 > r1+2.5 && r1 <= 42 {
				st.RSIDivergence = "bull_div"
			}
		}
	}
	if st.RSIDivergence == "" && len(pivotHighs) >= 2 && idx-pivotHighIdx[len(pivotHighIdx)-1] <= 12 {
		i1, i2 := pivotHighIdx[len(pivotHighIdx)-2], pivotHighIdx[len(pivotHighIdx)-1]
		if pivotHighs[len(pivotHighs)-1] > pivotHighs[len(pivotHighs)-2] {
			r1, ok1 := alignedFloatAt(series.RSI14Values, klineLen, i1)
			r2, ok2 := alignedFloatAt(series.RSI14Values, klineLen, i2)
			if ok1 && ok2 && r2 < r1-2.5 && r1 >= 58 {
				st.RSIDivergence = "bear_div"
			}
		}
	}

	// 7. Latest closed bar candle geometry + volume confirmation (liquidity sweep / impulse close).
	barRange := last.High - last.Low
	if barRange > 0 && (atr <= 0 || barRange >= atr*0.45) {
		body := math.Abs(last.Close - last.Open)
		upperWick := last.High - math.Max(last.Open, last.Close)
		lowerWick := math.Min(last.Open, last.Close) - last.Low
		volRatio := volumeRatio20(bars)
		switch {
		case lowerWick/barRange >= 0.55 && last.Close >= last.Open-barRange*0.15 && (volRatio == 0 || volRatio >= 1.15):
			st.CandleSignal = "bull_sweep"
		case upperWick/barRange >= 0.55 && last.Close <= last.Open+barRange*0.15 && (volRatio == 0 || volRatio >= 1.15):
			st.CandleSignal = "bear_sweep"
		case body/barRange >= 0.68 && last.Close > last.Open && volRatio >= 1.35:
			st.CandleSignal = "strong_bull"
		case body/barRange >= 0.68 && last.Close < last.Open && volRatio >= 1.35:
			st.CandleSignal = "strong_bear"
		}
	}

	return st, true
}

// closedBarATR14 returns an ATR14 strictly computed over closed bars.
// series.ATR14 is computed across all fetched klines (which may include a live forming tail bar);
// whenever a trailing open bar exists, recompute ATR14 on closedBars only.
func closedBarATR14(series *market.TimeframeSeriesData, closedBars []market.KlineBar, ev market.ClosedBarEvidence) float64 {
	if series != nil && ev.BarIndex == len(series.Klines)-1 && series.ATR14 > 0 {
		return series.ATR14
	}
	if atr := fallbackATR(closedBars, 14); atr > 0 {
		return atr
	}
	if series != nil && series.ATR14 > 0 {
		return series.ATR14
	}
	return 0
}

func fallbackATR(bars []market.KlineBar, period int) float64 {
	if len(bars) < 2 {
		return 0
	}
	start := len(bars) - period
	if start < 1 {
		start = 1
	}
	sum := 0.0
	n := 0
	for i := start; i < len(bars); i++ {
		tr := math.Max(bars[i].High-bars[i].Low,
			math.Max(math.Abs(bars[i].High-bars[i-1].Close), math.Abs(bars[i].Low-bars[i-1].Close)))
		sum += tr
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func structureBias(st TimeframeStructure) int {
	score := 0
	switch st.EMAAlign {
	case "bull":
		score++
	case "bear":
		score--
	}
	switch st.TrendStructure {
	case "HH_HL":
		score++
	case "LH_LL":
		score--
	}
	if st.EMA20SlopeBps > 8 {
		score++
	} else if st.EMA20SlopeBps < -8 {
		score--
	}
	if score >= 2 {
		return 1
	}
	if score <= -2 {
		return -1
	}
	return 0
}

// SummarizeCoinRegime produces a concise multi-timeframe regime & derivatives orderflow digest.
func SummarizeCoinRegime(data *market.Data) CoinRegime {
	out := CoinRegime{
		Regime:     "chop_range",
		MacroBias:  "neutral",
		MicroBias:  "neutral",
		Timeframes: make(map[string]TimeframeStructure),
	}
	if data == nil {
		return out
	}
	out.Symbol = data.Symbol

	for tf, series := range data.TimeframeData {
		if st, ok := AnalyzeTimeframeStructure(series); ok {
			out.Timeframes[strings.ToLower(tf)] = st
		}
	}

	// Pick macro bias from 4h -> 1h and micro bias from 15m -> 5m.
	macroScore := 0
	macroCount := 0
	for _, tf := range []string{"4h", "1h"} {
		if st, ok := out.Timeframes[tf]; ok {
			macroScore += structureBias(st)
			macroCount++
		}
	}
	microScore := 0
	microCount := 0
	squeeze := false
	for _, tf := range []string{"15m", "5m"} {
		if st, ok := out.Timeframes[tf]; ok {
			microScore += structureBias(st)
			microCount++
			if st.VolState == "squeeze" || st.TrendStructure == "LH_HL" {
				squeeze = true
			}
		}
	}

	if macroScore > 0 {
		out.MacroBias = "bull"
	} else if macroScore < 0 {
		out.MacroBias = "bear"
	}
	if microScore > 0 {
		out.MicroBias = "bull"
	} else if microScore < 0 {
		out.MicroBias = "bear"
	}

	switch {
	case macroCount > 0 && macroScore > 0 && microScore > 0:
		out.Regime = "aligned_bull"
	case macroCount > 0 && macroScore < 0 && microScore < 0:
		out.Regime = "aligned_bear"
	case macroCount > 0 && macroScore > 0 && microScore < 0:
		out.Regime = "pullback_in_uptrend"
	case macroCount > 0 && macroScore < 0 && microScore > 0:
		out.Regime = "rally_in_downtrend"
	case squeeze:
		out.Regime = "squeeze_coil"
	case macroCount == 0 && microCount > 0 && microScore > 0:
		out.Regime = "aligned_bull"
	case macroCount == 0 && microCount > 0 && microScore < 0:
		out.Regime = "aligned_bear"
	default:
		out.Regime = "chop_range"
	}

	// Nearest execution S/R from 15m (fallback 1h -> 5m).
	for _, tf := range []string{"15m", "1h", "5m", "4h"} {
		if st, ok := out.Timeframes[tf]; ok {
			out.NearestSupport = st.PivotSupport
			out.NearestResist = st.PivotResistance
			out.NearestSupDistAT = st.DistSupportATR
			out.NearestResDistAT = st.DistResistATR
			out.VWAPDistATR = st.DistVWAPATR
			if series := data.TimeframeData[tf]; series != nil && series.LastBarStatus == "open" && data.CurrentPrice > 0 {
				if closedBars, _ := ClosedBarWindow(series); len(closedBars) > 0 {
					lastClose := closedBars[len(closedBars)-1].Close
					if lastClose > 0 {
						out.LiveVsClosedPct = (data.CurrentPrice - lastClose) / lastClose * 100
					}
				}
			}
			break
		}
	}

	// OI + price quadrant & derivatives orderflow classification.
	if data.Derivatives != nil {
		d := data.Derivatives
		if d.OIChange1hPct != 0 && data.PriceChange1h != 0 {
			switch {
			case data.PriceChange1h > 0 && d.OIChange1hPct > 0.1:
				out.OIPriceQuadrant = "long_build"
			case data.PriceChange1h < 0 && d.OIChange1hPct > 0.1:
				out.OIPriceQuadrant = "short_build"
			case data.PriceChange1h > 0 && d.OIChange1hPct < -0.1:
				out.OIPriceQuadrant = "short_cover"
			case data.PriceChange1h < 0 && d.OIChange1hPct < -0.1:
				out.OIPriceQuadrant = "long_unwind"
			}
		}
		takerLSR := d.TakerLSR5m
		if takerLSR <= 0 {
			takerLSR = d.TakerLSR1h
		}
		switch {
		case d.TopLSRSize >= 1.6 && takerLSR >= 1.15:
			out.OrderflowBias = "bull_flow"
		case d.TopLSRSize > 0 && d.TopLSRSize <= 0.65 && takerLSR > 0 && takerLSR <= 0.85:
			out.OrderflowBias = "bear_flow"
		case d.AccountLSR >= 2.2:
			out.OrderflowBias = "crowded_long"
		case d.AccountLSR > 0 && d.AccountLSR <= 0.5:
			out.OrderflowBias = "crowded_short"
		case takerLSR > 1.1:
			out.OrderflowBias = "taker_buy_tilt"
		case takerLSR > 0 && takerLSR < 0.9:
			out.OrderflowBias = "taker_sell_tilt"
		default:
			out.OrderflowBias = "balanced"
		}
	}

	// Collect concise closed-bar confluence edge tags (only when genuine structural signals appear).
	for _, tf := range []string{"15m", "1h", "5m"} {
		st, ok := out.Timeframes[tf]
		if !ok {
			continue
		}
		if st.RSIDivergence != "" {
			out.EdgeSignals = append(out.EdgeSignals, tf+":"+st.RSIDivergence)
		}
		if st.CandleSignal != "" {
			out.EdgeSignals = append(out.EdgeSignals, tf+":"+st.CandleSignal)
		}
		if len(out.EdgeSignals) >= 3 {
			break
		}
	}
	if out.Regime == "aligned_bull" && out.OIPriceQuadrant == "long_build" && (out.OrderflowBias == "bull_flow" || out.OrderflowBias == "taker_buy_tilt") {
		out.EdgeSignals = append(out.EdgeSignals, "oi_flow_confirms_bull")
	} else if out.Regime == "aligned_bear" && out.OIPriceQuadrant == "short_build" && (out.OrderflowBias == "bear_flow" || out.OrderflowBias == "taker_sell_tilt") {
		out.EdgeSignals = append(out.EdgeSignals, "oi_flow_confirms_bear")
	}

	return out
}

// FormatCompactRegimeLine renders a single high-density regime/structure line for compact prompts.
func FormatCompactRegimeLine(r CoinRegime) string {
	var parts []string
	parts = append(parts, "regime="+r.Regime)

	var tfTags []string
	for _, tf := range []string{"4h", "1h", "15m", "5m"} {
		if st, ok := r.Timeframes[tf]; ok {
			tag := fmt.Sprintf("%s:%s/%s", tf, st.TrendStructure, st.EMAAlign)
			if st.VolState == "squeeze" {
				tag += "/sqz"
			} else if st.VolState == "expanded" {
				tag += "/exp"
			}
			if st.Momentum == "bull_turn" || st.Momentum == "bear_turn" {
				tag += "/" + st.Momentum
			}
			tfTags = append(tfTags, tag)
		}
	}
	if len(tfTags) > 0 {
		parts = append(parts, "tf=["+strings.Join(tfTags, " ")+"]")
	}
	if r.NearestSupport > 0 && r.NearestResist > 0 {
		parts = append(parts, fmt.Sprintf("piv=[S:%.6g(%.1fA),R:%.6g(%.1fA)]",
			r.NearestSupport, r.NearestSupDistAT, r.NearestResist, r.NearestResDistAT))
	}
	if math.Abs(r.VWAPDistATR) >= 0.2 {
		parts = append(parts, fmt.Sprintf("vwap=%+.1fA", r.VWAPDistATR))
	}
	if r.OIPriceQuadrant != "" {
		parts = append(parts, "oi_flow="+r.OIPriceQuadrant)
	}
	if r.OrderflowBias != "" {
		parts = append(parts, "flow="+r.OrderflowBias)
	}
	if len(r.EdgeSignals) > 0 {
		parts = append(parts, "edge=["+strings.Join(r.EdgeSignals, ",")+"]")
	}
	if math.Abs(r.LiveVsClosedPct) >= 0.05 {
		parts = append(parts, fmt.Sprintf("forming=%+.2f%%(live)", r.LiveVsClosedPct))
	}
	return strings.Join(parts, " ")
}
