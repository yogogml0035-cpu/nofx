package kernel

import (
	"strings"
	"testing"
	"time"

	"nofx/market"
	"nofx/store"
)

// TestMainStackPostCloseSnapshots verifies that isomorphic sanitized snapshots of
// main-stack short trader cycles #20 (ETHUSDT short, 2026-12-22 13:15:05 UTC) and
// #39 (BTCUSDT short, 2026-12-22 18:00:05 UTC) pass closed-structure validation even
// though Gate returned a trailing forming bar marked "open" 5 seconds after close,
// and that citing forming/fabricated timestamps or missing closed bars is rejected.
func TestMainStackPostCloseSnapshots(t *testing.T) {
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT"}
	cfg.RiskControl.MaxPositions = 2
	cfg.RiskControl.BTCETHMaxLeverage = 5
	cfg.RiskControl.AltcoinMaxLeverage = 3
	cfg.RiskControl.PositionPercent = 10
	cfg.Indicators.Klines.PrimaryTimeframe = "4h"
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "4h", "15m", "1h"}
	engine := NewStrategyEngine(&cfg)

	cases := []struct {
		name              string
		symbol            string
		snapshotTime      time.Time
		closedOpen        time.Time
		formingOpen       time.Time
		currentPrice      float64
		decisionJSON      string
		explicitTimestamp string
		formingTimestamp  string
		wrongTimestamp    string
	}{
		{
			name:              "cycle_20_eth_short_5s_after_close",
			symbol:            "ETHUSDT",
			snapshotTime:      time.Date(2026, 12, 22, 13, 15, 5, 0, time.UTC),
			closedOpen:        time.Date(2026, 12, 22, 13, 0, 0, 0, time.UTC),
			formingOpen:       time.Date(2026, 12, 22, 13, 15, 0, 0, time.UTC),
			currentPrice:      1463.75,
			decisionJSON:      `<reasoning>15m下降结构确认</reasoning><decision>[{"symbol":"ETHUSDT","action":"open_short","leverage":5,"stop_loss":1467.6,"take_profit":1448.5,"structure_timeframe":"15m","invalidation":"15m 收盘价站上 1467.6 即空头结构失效","confidence":82}]</decision>`,
			explicitTimestamp: "2026-12-22T13:15:00Z",
			formingTimestamp:  "2026-12-22T13:30:00Z",
			wrongTimestamp:    "2026-12-22T12:45:00Z",
		},
		{
			name:              "cycle_39_btc_short_5s_after_close",
			symbol:            "BTCUSDT",
			snapshotTime:      time.Date(2026, 12, 22, 18, 0, 5, 0, time.UTC),
			closedOpen:        time.Date(2026, 12, 22, 17, 45, 0, 0, time.UTC),
			formingOpen:       time.Date(2026, 12, 22, 18, 0, 0, 0, time.UTC),
			currentPrice:      45031.80,
			decisionJSON:      `<reasoning>15m下降通道确认</reasoning><decision>[{"symbol":"BTCUSDT","action":"open_short","leverage":5,"stop_loss":45210,"take_profit":44490,"structure_timeframe":"15m","invalidation":"15m收盘价站上45190即结构失效","confidence":82}]</decision>`,
			explicitTimestamp: "2026-12-22T18:00:00Z",
			formingTimestamp:  "2026-12-22T18:15:00Z",
			wrongTimestamp:    "2026-12-22T17:30:00Z",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			buildCtx := func(klines []market.KlineBar, lastClosed int64) *Context {
				series15m := &market.TimeframeSeriesData{
					Timeframe:         "15m",
					SnapshotTimeMs:    tc.snapshotTime.UnixMilli(),
					LastBarClosed:     false,
					LastBarStatus:     "open",
					LastClosedBarTime: lastClosed,
					Klines:            klines,
				}
				data := &market.Data{
					Symbol:        tc.symbol,
					CurrentPrice:  tc.currentPrice,
					TimeframeData: map[string]*market.TimeframeSeriesData{"15m": series15m},
				}
				return &Context{
					CurrentTime:    tc.snapshotTime.Format("2006-01-02 15:04:05 UTC"),
					CandidateCoins: []CandidateCoin{{Symbol: tc.symbol, Sources: []string{"static"}}},
					MarketDataMap:  map[string]*market.Data{tc.symbol: data},
					Account:        AccountInfo{Principal: 107.27, TotalEquity: 107.27, AvailableBalance: 107.27},
				}
			}

			twoBars := []market.KlineBar{
				{Time: tc.closedOpen.UnixMilli(), Open: tc.currentPrice + 3, High: tc.currentPrice + 4, Low: tc.currentPrice - 1, Close: tc.currentPrice + 0.5, Volume: 30470000},
				{Time: tc.formingOpen.UnixMilli(), Open: tc.currentPrice + 0.2, High: tc.currentPrice + 0.4, Low: tc.currentPrice - 0.1, Close: tc.currentPrice, Volume: 47216.29},
			}

			// 1. Model cites 15m without explicit timestamp -> verified against latest closed bar.
			got, err := GetFullDecisionWithStrategy(buildCtx(twoBars, tc.closedOpen.UnixMilli()), &scriptedAIClient{reply: tc.decisionJSON}, engine, "")
			if err != nil {
				t.Fatalf("post-close snapshot should allow entry on verified closed 15m bar, got err=%v", err)
			}
			if got == nil || len(got.Decisions) != 1 || got.Decisions[0].Action != "open_short" {
				t.Fatalf("unexpected decisions: %+v", got)
			}
			if !strings.Contains(got.UserPrompt, "last bar OPEN (live, not closed)") {
				t.Fatalf("prompt should still mark trailing bar as open for live price awareness")
			}
			if !strings.Contains(got.UserPrompt, "closed_at="+tc.explicitTimestamp) {
				t.Fatalf("prompt should publish closed_at=%s for model citation", tc.explicitTimestamp)
			}

			// 2. Explicit matching structure_closed_at passes.
			withTimestamp := strings.Replace(tc.decisionJSON, `"structure_timeframe":"15m"`, `"structure_timeframe":"15m","structure_closed_at":"`+tc.explicitTimestamp+`"`, 1)
			if _, err := GetFullDecisionWithStrategy(buildCtx(twoBars, tc.closedOpen.UnixMilli()), &scriptedAIClient{reply: withTimestamp}, engine, ""); err != nil {
				t.Fatalf("explicit matching structure_closed_at should pass: %v", err)
			}

			// 3. Citing the still-forming trailing bar close time must be rejected.
			withForming := strings.Replace(tc.decisionJSON, `"structure_timeframe":"15m"`, `"structure_timeframe":"15m","structure_closed_at":"`+tc.formingTimestamp+`"`, 1)
			if _, err := GetFullDecisionWithStrategy(buildCtx(twoBars, tc.closedOpen.UnixMilli()), &scriptedAIClient{reply: withForming}, engine, ""); err == nil || !strings.Contains(err.Error(), "unclosed_structure:15m") {
				t.Fatalf("citing forming bar close time must be rejected, got err=%v", err)
			}

			// 4. Citing a stale or fabricated close time must be rejected.
			withWrong := strings.Replace(tc.decisionJSON, `"structure_timeframe":"15m"`, `"structure_timeframe":"15m","structure_closed_at":"`+tc.wrongTimestamp+`"`, 1)
			if _, err := GetFullDecisionWithStrategy(buildCtx(twoBars, tc.closedOpen.UnixMilli()), &scriptedAIClient{reply: withWrong}, engine, ""); err == nil || !strings.Contains(err.Error(), "unclosed_structure:15m") {
				t.Fatalf("citing mismatched close time must be rejected, got err=%v", err)
			}

			// 5. Citing an unparseable timestamp must be rejected.
			withGarbage := strings.Replace(tc.decisionJSON, `"structure_timeframe":"15m"`, `"structure_timeframe":"15m","structure_closed_at":"not-a-timestamp"`, 1)
			if _, err := GetFullDecisionWithStrategy(buildCtx(twoBars, tc.closedOpen.UnixMilli()), &scriptedAIClient{reply: withGarbage}, engine, ""); err == nil || !strings.Contains(err.Error(), "unclosed_structure:15m") {
				t.Fatalf("citing invalid close time must be rejected, got err=%v", err)
			}

			// 6. Snapshot with only a forming bar (no closed bar) must still be rejected.
			if _, err := GetFullDecisionWithStrategy(buildCtx(twoBars[1:], 0), &scriptedAIClient{reply: tc.decisionJSON}, engine, ""); err == nil || !strings.Contains(err.Error(), "unclosed_structure:15m") {
				t.Fatalf("snapshot lacking any closed 15m bar must be rejected, got err=%v", err)
			}
		})
	}
}
