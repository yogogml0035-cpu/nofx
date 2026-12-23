package kernel

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/market"
	"nofx/store"
)

func syntheticSeries(tf string, dur time.Duration, bars int, basePrice float64) *market.TimeframeSeriesData {
	anchor := time.Date(2026, 12, 22, 13, 15, 0, 0, time.UTC)
	klines := make([]market.KlineBar, bars+1)
	ema20 := make([]float64, bars+1)
	ema50 := make([]float64, bars+1)
	rsi14 := make([]float64, bars+1)
	for i := 0; i <= bars; i++ {
		t := anchor.Add(-time.Duration(bars-i) * dur).UnixMilli()
		p := basePrice + float64(i%10)*0.5
		klines[i] = market.KlineBar{
			Time: t, Open: p, High: p + 1.2, Low: p - 1.1, Close: p + 0.3, Volume: 1000 + float64(i%5)*250,
		}
		ema20[i] = p
		ema50[i] = p - 0.8
		rsi14[i] = 52 + float64(i%7)
	}
	lastClosed := klines[bars-1].Time
	return &market.TimeframeSeriesData{
		Timeframe:         tf,
		LastBarClosed:     false,
		LastBarStatus:     "open",
		LastClosedBarTime: lastClosed,
		LatestClosedBar: &market.ClosedBarEvidence{
			Timeframe:   tf,
			Status:      market.ClosedBarStatusClosed,
			BarIndex:    bars - 1,
			OpenTimeMs:  lastClosed,
			CloseTimeMs: lastClosed + dur.Milliseconds(),
		},
		Klines:      klines,
		EMA20Values: ema20,
		EMA50Values: ema50,
		RSI14Values: rsi14,
		ATR14:       math.Abs(basePrice * 0.005),
	}
}

func TestCompactProjectionReducesSizeAndPreservesClosedEvidence(t *testing.T) {
	cfg := store.GetDefaultStrategyConfig("zh")
	funding := 0.0001
	ctx := &Context{
		CurrentTime:    "2026-12-22 13:15:05 UTC",
		CallCount:      76,
		RuntimeMinutes: 1140,
		Account:        AccountInfo{Principal: 107.27, TotalEquity: 107.27, AvailableBalance: 107.27},
		MarketDataMap: map[string]*market.Data{
			"BTCUSDT": {
				Symbol:        "BTCUSDT",
				CurrentPrice:  45031.8,
				PriceChange1h: -0.45,
				FundingRate:   &funding,
				OpenInterest:  &market.OIData{Latest: 5_000_000_000},
				TimeframeData: map[string]*market.TimeframeSeriesData{
					"5m":  syntheticSeries("5m", 5*time.Minute, 300, 45000),
					"15m": syntheticSeries("15m", 15*time.Minute, 300, 45000),
					"1h":  syntheticSeries("1h", time.Hour, 300, 45000),
					"4h":  syntheticSeries("4h", 4*time.Hour, 300, 45000),
				},
			},
			"ETHUSDT": {
				Symbol:        "ETHUSDT",
				CurrentPrice:  1463.75,
				PriceChange1h: -0.82,
				TimeframeData: map[string]*market.TimeframeSeriesData{
					"5m":  syntheticSeries("5m", 5*time.Minute, 300, 1460),
					"15m": syntheticSeries("15m", 15*time.Minute, 300, 1460),
					"1h":  syntheticSeries("1h", time.Hour, 300, 1460),
					"4h":  syntheticSeries("4h", 4*time.Hour, 300, 1460),
				},
			},
		},
	}

	memories := []CompactMemory{
		{Symbol: "ETHUSDT", Thesis: "15m lower highs watch", KeyLevels: "1455,1472", ExpiresAt: "2026-12-22T15:00:00Z"},
	}

	compact := RenderCompactUserPrompt(ctx, &cfg, memories, DefaultCompactRecentBars)
	require.NotEmpty(t, compact)

	// Measure against legacy raw 300-bar table size (main-stack baseline ~319K chars).
	assert.Less(t, len(compact), 12000, "compact prompt for 2 symbols x 4 timeframes x 300 bars must be <12K chars (was ~319K chars)")
	assert.Contains(t, compact, "closed_at=")
	assert.Contains(t, compact, "ema20=")
	assert.Contains(t, compact, "rsi14=")
	assert.Contains(t, compact, "swing20=")
	assert.Contains(t, compact, "swing60=")
	assert.Contains(t, compact, "vol_r20=")
	assert.Contains(t, compact, "15m lower highs watch")
	// Each of the 8 symbol×timeframe sections emits exactly DefaultCompactRecentBars (8) closed rows.
	assert.Equal(t, 8, strings.Count(compact, "t,o,h,l,c,v:"))
	rowCount := 0
	for _, line := range strings.Split(compact, "\n") {
		if strings.HasPrefix(line, "    12-") {
			rowCount++
		}
		assert.NotContains(t, line, "<- current")
	}
	assert.Equal(t, 8*DefaultCompactRecentBars, rowCount)
	t.Logf("compact_chars=%d (vs 319255 baseline, reduction=%.1f%%)", len(compact), (1.0-float64(len(compact))/319255.0)*100)
}
