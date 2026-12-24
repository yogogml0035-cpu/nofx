package market

import (
	"fmt"
	"strings"
	"time"
)

// BuildTimeframeSeries computes full indicators (EMA20/50, MACD, RSI7/14, BOLL, ATR14)
// and verified ClosedBarEvidence (excluding any still-forming tail bar) from raw klines.
func BuildTimeframeSeries(klines []Kline, timeframe string, count int) *TimeframeSeriesData {
	return calculateTimeframeSeries(klines, timeframe, count)
}

// calculateTimeframeSeries calculates series data for a single timeframe
func calculateTimeframeSeries(klines []Kline, timeframe string, count int) *TimeframeSeriesData {
	if count <= 0 {
		count = 10 // default
	}

	now := marketNow().UTC()
	tfKey := strings.ToLower(strings.TrimSpace(timeframe))
	data := &TimeframeSeriesData{
		SnapshotTimeMs: now.UnixMilli(),
		Timeframe:      timeframe,
		Klines:         make([]KlineBar, 0, count),
		MidPrices:      make([]float64, 0, count),
		EMA20Values:    make([]float64, 0, count),
		EMA50Values:    make([]float64, 0, count),
		MACDValues:     make([]float64, 0, count),
		RSI7Values:     make([]float64, 0, count),
		RSI14Values:    make([]float64, 0, count),
		Volume:         make([]float64, 0, count),
		BOLLUpper:      make([]float64, 0, count),
		BOLLMiddle:     make([]float64, 0, count),
		BOLLLower:      make([]float64, 0, count),
		LatestClosedBar: &ClosedBarEvidence{
			Timeframe: tfKey,
			Status:    ClosedBarStatusUnknown,
			BarIndex:  -1,
		},
	}
	data.LastBarStatus = "unknown"

	// Get latest N data points based on count from config
	start := len(klines) - count
	if start < 0 {
		start = 0
	}

	for i := start; i < len(klines); i++ {
		// Store full OHLCV kline data
		data.Klines = append(data.Klines, KlineBar{
			Time:   klines[i].OpenTime,
			Open:   klines[i].Open,
			High:   klines[i].High,
			Low:    klines[i].Low,
			Close:  klines[i].Close,
			Volume: klines[i].Volume,
		})

		// Keep MidPrices and Volume for backward compatibility
		data.MidPrices = append(data.MidPrices, klines[i].Close)
		data.Volume = append(data.Volume, klines[i].Volume)

		// Calculate EMA20 for each point
		if i >= 19 {
			ema20 := calculateEMA(klines[:i+1], 20)
			data.EMA20Values = append(data.EMA20Values, ema20)
		}

		// Calculate EMA50 for each point
		if i >= 49 {
			ema50 := calculateEMA(klines[:i+1], 50)
			data.EMA50Values = append(data.EMA50Values, ema50)
		}

		// Calculate MACD for each point
		if i >= 25 {
			macd := calculateMACD(klines[:i+1])
			data.MACDValues = append(data.MACDValues, macd)
		}

		// Calculate RSI for each point
		if i >= 7 {
			rsi7 := calculateRSI(klines[:i+1], 7)
			data.RSI7Values = append(data.RSI7Values, rsi7)
		}
		if i >= 14 {
			rsi14 := calculateRSI(klines[:i+1], 14)
			data.RSI14Values = append(data.RSI14Values, rsi14)
		}

		// Calculate Bollinger Bands (period 20, std dev multiplier 2)
		if i >= 19 {
			upper, middle, lower := calculateBOLL(klines[:i+1], 20, 2.0)
			data.BOLLUpper = append(data.BOLLUpper, upper)
			data.BOLLMiddle = append(data.BOLLMiddle, middle)
			data.BOLLLower = append(data.BOLLLower, lower)
		}
	}

	// Calculate ATR14
	data.ATR14 = calculateATR(klines, 14)

	if duration, ok := gateRetainedIntervalDurations[tfKey]; ok {
		if len(data.Klines) == 0 {
			data.LastBarStatus = "missing"
			data.LatestClosedBar = &ClosedBarEvidence{
				Timeframe: tfKey,
				Status:    ClosedBarStatusMissing,
				BarIndex:  -1,
			}
		} else {
			nowMs := now.UnixMilli()
			lastIdx := len(data.Klines) - 1
			last := data.Klines[lastIdx]
			lastCloseAt := barCloseTimeMs(data.Klines, lastIdx, tfKey, duration)
			if nowMs >= lastCloseAt {
				data.LastBarClosed = true
				data.LastBarStatus = "closed"
				data.LastClosedBarTime = last.Time
				data.LatestClosedBar = &ClosedBarEvidence{
					Timeframe:   tfKey,
					Status:      ClosedBarStatusClosed,
					BarIndex:    lastIdx,
					OpenTimeMs:  last.Time,
					CloseTimeMs: lastCloseAt,
				}
			} else {
				data.LastBarClosed = false
				data.LastBarStatus = "open"
				data.LatestClosedBar = &ClosedBarEvidence{
					Timeframe: tfKey,
					Status:    ClosedBarStatusMissing,
					BarIndex:  -1,
				}
				for i := lastIdx - 1; i >= 0; i-- {
					bar := data.Klines[i]
					closeAt := barCloseTimeMs(data.Klines, i, tfKey, duration)
					if nowMs >= closeAt {
						data.LastClosedBarTime = bar.Time
						data.LatestClosedBar = &ClosedBarEvidence{
							Timeframe:   tfKey,
							Status:      ClosedBarStatusClosed,
							BarIndex:    i,
							OpenTimeMs:  bar.Time,
							CloseTimeMs: closeAt,
						}
						break
					}
				}
			}
		}
	}

	return data
}

func barCloseTimeMs(bars []KlineBar, idx int, tfKey string, duration time.Duration) int64 {
	if tfKey == "30d" && idx+1 < len(bars) {
		return bars[idx+1].Time
	}
	return bars[idx].Time + duration.Milliseconds()
}

// ClosedEvidence returns the verified latest closed bar evidence for this timeframe series.
// When LatestClosedBar is not pre-populated (e.g. direct struct construction in tests),
// it derives the evidence strictly from Klines, LastBarStatus, LastClosedBarTime, and interval duration.
func (s *TimeframeSeriesData) ClosedEvidence() ClosedBarEvidence {
	if s == nil {
		return ClosedBarEvidence{Status: ClosedBarStatusUnknown, BarIndex: -1}
	}
	if s.LatestClosedBar != nil {
		return *s.LatestClosedBar
	}
	tfKey := strings.ToLower(strings.TrimSpace(s.Timeframe))
	if s.LastBarStatus != "open" && s.LastBarStatus != "closed" {
		return ClosedBarEvidence{Timeframe: tfKey, Status: ClosedBarStatusUnknown, BarIndex: -1}
	}
	duration, ok := gateRetainedIntervalDurations[tfKey]
	if !ok {
		return ClosedBarEvidence{Timeframe: tfKey, Status: ClosedBarStatusUnknown, BarIndex: -1}
	}
	if len(s.Klines) == 0 {
		return ClosedBarEvidence{Timeframe: tfKey, Status: ClosedBarStatusMissing, BarIndex: -1}
	}

	limit := len(s.Klines)
	if s.LastBarStatus == "open" {
		if limit < 2 || s.LastClosedBarTime <= 0 {
			return ClosedBarEvidence{Timeframe: tfKey, Status: ClosedBarStatusMissing, BarIndex: -1}
		}
		limit--
	}

	if s.LastClosedBarTime > 0 {
		for i := limit - 1; i >= 0; i-- {
			bar := s.Klines[i]
			if bar.Time != s.LastClosedBarTime {
				continue
			}
			closeAt := barCloseTimeMs(s.Klines, i, tfKey, duration)
			return ClosedBarEvidence{
				Timeframe:   tfKey,
				Status:      ClosedBarStatusClosed,
				BarIndex:    i,
				OpenTimeMs:  bar.Time,
				CloseTimeMs: closeAt,
			}
		}
		return ClosedBarEvidence{Timeframe: tfKey, Status: ClosedBarStatusMissing, BarIndex: -1}
	}

	if s.LastBarStatus == "closed" {
		lastIdx := len(s.Klines) - 1
		bar := s.Klines[lastIdx]
		return ClosedBarEvidence{
			Timeframe:   tfKey,
			Status:      ClosedBarStatusClosed,
			BarIndex:    lastIdx,
			OpenTimeMs:  bar.Time,
			CloseTimeMs: barCloseTimeMs(s.Klines, lastIdx, tfKey, duration),
		}
	}

	return ClosedBarEvidence{Timeframe: tfKey, Status: ClosedBarStatusUnknown, BarIndex: -1}
}

// calculatePriceChangeByBars 按 Gate 周期时长计算回看根数（秒级口径，10s 等周期也适用）。
func priceChangeFromTimeframes(timeframeData map[string]*TimeframeSeriesData, primaryKlines []Kline, primaryTimeframe string, targetMinutes int) float64 {
	targetDur := time.Duration(targetMinutes) * time.Minute
	var bestTF string
	var bestBars []KlineBar
	var bestDur time.Duration

	for tf, series := range timeframeData {
		if series == nil || len(series.Klines) < 2 {
			continue
		}
		dur, err := GateIntervalDuration(tf)
		if err != nil || dur <= 0 || dur > targetDur {
			continue
		}
		// Require at least one bar spanning targetDur; prefer the coarsest timeframe <= targetDur (e.g. 1h for 60m, 4h for 240m).
		neededBars := int(targetDur / dur)
		if neededBars < 1 {
			neededBars = 1
		}
		if len(series.Klines) <= neededBars {
			continue
		}
		if bestTF == "" || dur > bestDur {
			bestTF = tf
			bestBars = series.Klines
			bestDur = dur
		}
	}
	if bestTF != "" {
		bars := make([]Kline, len(bestBars))
		for i, b := range bestBars {
			bars[i] = Kline{OpenTime: b.Time, Open: b.Open, High: b.High, Low: b.Low, Close: b.Close, Volume: b.Volume}
		}
		return calculatePriceChangeByBars(bars, bestTF, targetMinutes)
	}
	return calculatePriceChangeByBars(primaryKlines, primaryTimeframe, targetMinutes)
}

func calculatePriceChangeByBars(klines []Kline, timeframe string, targetMinutes int) float64 {
	if len(klines) < 2 {
		return 0
	}

	duration, err := GateIntervalDuration(timeframe)
	if err != nil {
		return 0
	}
	stepSeconds := int64(duration / time.Second)
	if stepSeconds <= 0 {
		return 0
	}

	// Calculate how many K-lines to look back（不足时按可用窗口）
	barsBack := int(int64(targetMinutes*60) / stepSeconds)
	if barsBack < 1 {
		barsBack = 1
	}

	currentPrice := klines[len(klines)-1].Close
	idx := len(klines) - 1 - barsBack
	if idx < 0 {
		idx = 0
	}

	oldPrice := klines[idx].Close
	if oldPrice > 0 {
		return ((currentPrice - oldPrice) / oldPrice) * 100
	}
	return 0
}

// GetBoxData fetches 1h klines and calculates box data for a symbol
func GetBoxData(symbol string) (*BoxData, error) {
	symbol = Normalize(symbol)

	// Fetch 500 1h klines from Gate（D1/D6）
	klines, err := GetGateKlines(symbol, "1h", LongBoxPeriod)
	if err != nil {
		return nil, fmt.Errorf("failed to get 1h klines: %w", err)
	}

	if len(klines) == 0 {
		return nil, fmt.Errorf("no kline data available")
	}

	currentPrice := klines[len(klines)-1].Close

	return calculateBoxData(klines, currentPrice), nil
}
