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
	ADX14           float64 `json:"adx14,omitempty"`          // Wilder closed-bar ADX(14) trend strength
	StructureBreak  string  `json:"structure_break,omitempty"` // bos_up | bos_down | choch_up | choch_down
	FVGType         string  `json:"fvg_type,omitempty"`        // bull_fvg | bear_fvg (nearest unmitigated 3-bar FVG)
	FVGLow          float64 `json:"fvg_low,omitempty"`
	FVGHigh         float64 `json:"fvg_high,omitempty"`
	LiquiditySweep  string  `json:"liquidity_sweep,omitempty"` // sweep_low_reclaim | sweep_high_reject (20-bar stop hunt)
}

// CoinRegime synthesizes multi-timeframe alignment, nearest key structure,
// live forming-bar delta (clearly separated from closed bars), and Gate derivatives flow.
type CoinRegime struct {
	Symbol           string                        `json:"symbol"`
	Regime           string                        `json:"regime"` // aligned_bull | aligned_bear | pullback_in_uptrend | rally_in_downtrend | squeeze_coil | chop_range
	MacroBias        string                        `json:"macro_bias"`
	MicroBias        string                        `json:"micro_bias"`
	ConfluenceScore  int                           `json:"confluence_score"` // -100..+100 deterministic multi-factor score
	SetupGrade       string                        `json:"setup_grade"`      // A | B | C | NO_TRADE
	OIPriceQuadrant  string                        `json:"oi_price_quadrant,omitempty"` // long_build | short_build | short_cover | long_unwind
	OrderflowBias    string                        `json:"orderflow_bias,omitempty"`    // bull_flow | bear_flow | crowded_long | crowded_short | balanced
	WhaleRetailBias  string                        `json:"whale_retail_bias,omitempty"` // whale_bull | whale_bear (TopLSR vs AccountLSR divergence)
	RelStrengthVsBTC float64                       `json:"rel_strength_vs_btc,omitempty"`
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

	// 8. Wilder closed-bar ADX(14) trend strength.
	if adx := computeClosedBarADX14(bars, 14); adx > 0 {
		st.ADX14 = math.Round(adx*10) / 10
	}

	// 9. Closed-bar BOS / CHoCH structure break detection against prior confirmed fractal pivots.
	if len(pivotHighs) >= 1 || len(pivotLows) >= 1 {
		var prevHigh, prevLow float64
		for i := len(pivotHighIdx) - 1; i >= 0; i-- {
			if pivotHighIdx[i] < idx-1 {
				prevHigh = pivotHighs[i]
				break
			}
		}
		for i := len(pivotLowIdx) - 1; i >= 0; i-- {
			if pivotLowIdx[i] < idx-1 {
				prevLow = pivotLows[i]
				break
			}
		}
		prevBarClose := bars[len(bars)-2].Close
		if prevHigh > 0 && last.Close > prevHigh && prevBarClose <= prevHigh {
			if st.TrendStructure == "LH_LL" || st.TrendStructure == "LH_HL" {
				st.StructureBreak = "choch_up"
			} else {
				st.StructureBreak = "bos_up"
			}
		} else if prevLow > 0 && last.Close < prevLow && prevBarClose >= prevLow {
			if st.TrendStructure == "HH_HL" || st.TrendStructure == "HH_LL" {
				st.StructureBreak = "choch_down"
			} else {
				st.StructureBreak = "bos_down"
			}
		}
	}

	// 10. Nearest unmitigated 3-bar Fair Value Gap (FVG) over the last 12 closed bars.
	minGap := last.Close * 0.0005
	if atr > 0 && atr*0.15 > minGap {
		minGap = atr * 0.15
	}
	fvgStart := len(bars) - 12
	if fvgStart < 2 {
		fvgStart = 2
	}
	bestFVGDist := math.Inf(1)
	for i := fvgStart; i < len(bars); i++ {
		// Bullish FVG: bars[i].Low > bars[i-2].High (imbalance support zone below price)
		if gap := bars[i].Low - bars[i-2].High; gap >= minGap {
			lo, hi := bars[i-2].High, bars[i].Low
			mitigated := false
			for j := i + 1; j < len(bars); j++ {
				if bars[j].Low <= lo {
					mitigated = true
					break
				}
			}
			if !mitigated && last.Close >= lo {
				mid := (lo + hi) / 2
				dist := math.Abs(last.Close - mid)
				if (atr <= 0 || dist <= atr*4.5) && dist < bestFVGDist {
					bestFVGDist = dist
					st.FVGType = "bull_fvg"
					st.FVGLow = lo
					st.FVGHigh = hi
				}
			}
		}
		// Bearish FVG: bars[i].High < bars[i-2].Low (imbalance resistance zone above price)
		if gap := bars[i-2].Low - bars[i].High; gap >= minGap {
			lo, hi := bars[i].High, bars[i-2].Low
			mitigated := false
			for j := i + 1; j < len(bars); j++ {
				if bars[j].High >= hi {
					mitigated = true
					break
				}
			}
			if !mitigated && last.Close <= hi {
				mid := (lo + hi) / 2
				dist := math.Abs(last.Close - mid)
				if (atr <= 0 || dist <= atr*4.5) && dist < bestFVGDist {
					bestFVGDist = dist
					st.FVGType = "bear_fvg"
					st.FVGLow = lo
					st.FVGHigh = hi
				}
			}
		}
	}

	// 11. 20-bar Liquidity Sweep & Reclaim (stop-hunt wick beyond prior 20 closed bars with close back inside).
	if len(bars) >= 21 {
		priorHi, priorLo := swingHighLow(bars[:len(bars)-1], 20)
		if priorLo > 0 && last.Low < priorLo && last.Close > priorLo {
			st.LiquiditySweep = "sweep_low_reclaim"
		} else if priorHi > 0 && last.High > priorHi && last.Close < priorHi {
			st.LiquiditySweep = "sweep_high_reject"
		}
	}

	return st, true
}

// computeClosedBarADX14 calculates Wilder's ADX(period) strictly over verified closed bars.
func computeClosedBarADX14(bars []market.KlineBar, period int) float64 {
	if period <= 0 || len(bars) < period*2+1 {
		return 0
	}
	var trSmooth, plusDMSmooth, minusDMSmooth float64
	for i := 1; i <= period; i++ {
		tr := math.Max(bars[i].High-bars[i].Low,
			math.Max(math.Abs(bars[i].High-bars[i-1].Close), math.Abs(bars[i].Low-bars[i-1].Close)))
		upMove := bars[i].High - bars[i-1].High
		downMove := bars[i-1].Low - bars[i].Low
		var plusDM, minusDM float64
		if upMove > downMove && upMove > 0 {
			plusDM = upMove
		}
		if downMove > upMove && downMove > 0 {
			minusDM = downMove
		}
		trSmooth += tr
		plusDMSmooth += plusDM
		minusDMSmooth += minusDM
	}
	calcDX := func(trS, pS, mS float64) float64 {
		if trS <= 0 {
			return 0
		}
		pDI := 100 * pS / trS
		mDI := 100 * mS / trS
		if pDI+mDI <= 0 {
			return 0
		}
		return 100 * math.Abs(pDI-mDI) / (pDI + mDI)
	}
	dxSum := calcDX(trSmooth, plusDMSmooth, minusDMSmooth)
	dxCount := 1
	adx := 0.0
	for i := period + 1; i < len(bars); i++ {
		tr := math.Max(bars[i].High-bars[i].Low,
			math.Max(math.Abs(bars[i].High-bars[i-1].Close), math.Abs(bars[i].Low-bars[i-1].Close)))
		upMove := bars[i].High - bars[i-1].High
		downMove := bars[i-1].Low - bars[i].Low
		var plusDM, minusDM float64
		if upMove > downMove && upMove > 0 {
			plusDM = upMove
		}
		if downMove > upMove && downMove > 0 {
			minusDM = downMove
		}
		trSmooth = trSmooth - trSmooth/float64(period) + tr
		plusDMSmooth = plusDMSmooth - plusDMSmooth/float64(period) + plusDM
		minusDMSmooth = minusDMSmooth - minusDMSmooth/float64(period) + minusDM
		dx := calcDX(trSmooth, plusDMSmooth, minusDMSmooth)
		if dxCount < period {
			dxSum += dx
			dxCount++
			if dxCount == period {
				adx = dxSum / float64(period)
			}
		} else {
			adx = (adx*float64(period-1) + dx) / float64(period)
		}
	}
	if math.IsNaN(adx) || math.IsInf(adx, 0) {
		return 0
	}
	return adx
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
		// Smart-money (top trader size LSR) vs retail (account count LSR) divergence.
		switch {
		case d.TopLSRSize >= 1.35 && d.AccountLSR > 0 && d.AccountLSR <= 0.95:
			out.WhaleRetailBias = "whale_bull"
		case d.TopLSRSize > 0 && d.TopLSRSize <= 0.75 && d.AccountLSR >= 1.45:
			out.WhaleRetailBias = "whale_bear"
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

	// Deterministic multi-factor ConfluenceScore (-100..+100) and SetupGrade (A/B/C/NO_TRADE).
	score := 0.0
	if macroScore > 0 {
		score += math.Min(25, float64(macroScore)*14)
	} else if macroScore < 0 {
		score += math.Max(-25, float64(macroScore)*14)
	}
	if microScore > 0 {
		score += math.Min(15, float64(microScore)*9)
	} else if microScore < 0 {
		score += math.Max(-15, float64(microScore)*9)
	}

	// ADX trend-strength weighting on 15m/1h.
	maxADX := 0.0
	for _, tf := range []string{"15m", "1h"} {
		if st, ok := out.Timeframes[tf]; ok && st.ADX14 > maxADX {
			maxADX = st.ADX14
		}
	}
	if maxADX >= 25 {
		if score > 0 {
			score += 10
		} else if score < 0 {
			score -= 10
		}
	} else if maxADX > 0 && maxADX < 16 && out.Regime == "chop_range" {
		score *= 0.65
	}

	// Structure breaks, liquidity sweeps, divergences & momentum candles across 15m / 1h / 5m.
	for _, tf := range []string{"15m", "1h", "5m"} {
		st, ok := out.Timeframes[tf]
		if !ok {
			continue
		}
		weight := 1.0
		if tf == "5m" {
			weight = 0.6
		}
		switch st.StructureBreak {
		case "bos_up", "choch_up":
			score += 15 * weight
		case "bos_down", "choch_down":
			score -= 15 * weight
		}
		switch st.LiquiditySweep {
		case "sweep_low_reclaim":
			score += 12 * weight
		case "sweep_high_reject":
			score -= 12 * weight
		}
		switch st.RSIDivergence {
		case "bull_div":
			score += 10 * weight
		case "bear_div":
			score -= 10 * weight
		}
		switch st.CandleSignal {
		case "bull_sweep", "strong_bull":
			score += 8 * weight
		case "bear_sweep", "strong_bear":
			score -= 8 * weight
		}
		if st.FVGType == "bull_fvg" && score > 0 {
			score += 5 * weight
		} else if st.FVGType == "bear_fvg" && score < 0 {
			score -= 5 * weight
		}
	}

	// Derivatives orderflow & smart-money divergence.
	switch out.OIPriceQuadrant {
	case "long_build":
		score += 8
	case "short_build":
		score -= 8
	}
	switch out.OrderflowBias {
	case "bull_flow":
		score += 10
	case "taker_buy_tilt":
		score += 5
	case "bear_flow":
		score -= 10
	case "taker_sell_tilt":
		score -= 5
	case "crowded_long":
		score -= 8
	case "crowded_short":
		score += 8
	}
	switch out.WhaleRetailBias {
	case "whale_bull":
		score += 10
	case "whale_bear":
		score -= 10
	}

	if score > 100 {
		score = 100
	} else if score < -100 {
		score = -100
	}
	out.ConfluenceScore = int(math.Round(score))
	absScore := math.Abs(float64(out.ConfluenceScore))
	switch {
	case absScore >= 60 && !(out.Regime == "chop_range" && maxADX > 0 && maxADX < 16):
		out.SetupGrade = "A"
	case absScore >= 35:
		out.SetupGrade = "B"
	case absScore >= 18:
		out.SetupGrade = "C"
	default:
		out.SetupGrade = "NO_TRADE"
	}

	return out
}

// SummarizeCoinRegimeWithBTC computes CoinRegime and attaches Relative Strength vs BTC for non-BTC coins.
func SummarizeCoinRegimeWithBTC(data, btcData *market.Data) CoinRegime {
	out := SummarizeCoinRegime(data)
	if data != nil && btcData != nil && positionBaseKey(data.Symbol) != "BTC" {
		if data.PriceChange4h != 0 || btcData.PriceChange4h != 0 {
			out.RelStrengthVsBTC = math.Round((data.PriceChange4h-btcData.PriceChange4h)*100) / 100
		} else if data.PriceChange1h != 0 || btcData.PriceChange1h != 0 {
			out.RelStrengthVsBTC = math.Round((data.PriceChange1h-btcData.PriceChange1h)*100) / 100
		}
	}
	return out
}

// FormatCompactRegimeLine renders a single high-density regime/structure line for compact prompts.
func FormatCompactRegimeLine(r CoinRegime) string {
	var parts []string
	if r.SetupGrade != "" {
		parts = append(parts, fmt.Sprintf("grade=%s(%+d)", r.SetupGrade, r.ConfluenceScore))
	}
	parts = append(parts, "regime="+r.Regime)

	var tfTags []string
	var brkTags []string
	var sweepTags []string
	var fvgTags []string
	for _, tf := range []string{"4h", "1h", "15m", "5m"} {
		if st, ok := r.Timeframes[tf]; ok {
			tag := fmt.Sprintf("%s:%s/%s", tf, st.TrendStructure, st.EMAAlign)
			if st.VolState == "squeeze" {
				tag += "/sqz"
			} else if st.VolState == "expanded" {
				tag += "/exp"
			}
			if (tf == "15m" || tf == "1h") && st.ADX14 >= 20 {
				tag += fmt.Sprintf("/adx%.0f", st.ADX14)
			}
			if st.Momentum == "bull_turn" || st.Momentum == "bear_turn" {
				tag += "/" + st.Momentum
			}
			tfTags = append(tfTags, tag)
			if st.StructureBreak != "" && len(brkTags) < 2 {
				brkTags = append(brkTags, tf+":"+st.StructureBreak)
			}
			if st.LiquiditySweep != "" && len(sweepTags) < 2 {
				sweepTags = append(sweepTags, tf+":"+st.LiquiditySweep)
			}
			if st.FVGType != "" && len(fvgTags) < 1 {
				fvgTags = append(fvgTags, fmt.Sprintf("%s:%s[%.6g,%.6g]", tf, st.FVGType, st.FVGLow, st.FVGHigh))
			}
		}
	}
	if len(tfTags) > 0 {
		parts = append(parts, "tf=["+strings.Join(tfTags, " ")+"]")
	}
	if len(brkTags) > 0 {
		parts = append(parts, "brk=["+strings.Join(brkTags, ",")+"]")
	}
	if len(sweepTags) > 0 {
		parts = append(parts, "sweep=["+strings.Join(sweepTags, ",")+"]")
	}
	if len(fvgTags) > 0 {
		parts = append(parts, "fvg="+fvgTags[0])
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
	if r.WhaleRetailBias != "" {
		parts = append(parts, "smart="+r.WhaleRetailBias)
	}
	if len(r.EdgeSignals) > 0 {
		parts = append(parts, "edge=["+strings.Join(r.EdgeSignals, ",")+"]")
	}
	if math.Abs(r.LiveVsClosedPct) >= 0.05 {
		parts = append(parts, fmt.Sprintf("forming=%+.2f%%(live)", r.LiveVsClosedPct))
	}
	return strings.Join(parts, " ")
}
