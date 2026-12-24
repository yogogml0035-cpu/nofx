package kernel

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/market"
	"nofx/mcp"
)

func trendingSeries(tf string, dur time.Duration, startPrice, step float64) *market.TimeframeSeriesData {
	anchor := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	n := 35
	klines := make([]market.KlineBar, n+1)
	ema20 := make([]float64, n+1)
	ema50 := make([]float64, n+1)
	macd := make([]float64, n+1)
	bollU := make([]float64, n+1)
	bollL := make([]float64, n+1)
	for i := 0; i <= n; i++ {
		// Create clear swing waves along the trend so 3-bar fractal pivots register HH/HL or LH/LL.
		wave := 0.0
		switch i % 6 {
		case 2:
			wave = step * 3
		case 4:
			wave = -step * 2
		}
		p := startPrice + float64(i)*step + wave
		klines[i] = market.KlineBar{
			Time:   anchor.Add(-time.Duration(n-i) * dur).UnixMilli(),
			Open:   p - step*0.2,
			High:   p + mathAbs(step)*2.5,
			Low:    p - mathAbs(step)*2.5,
			Close:  p,
			Volume: 1000,
		}
		ema20[i] = p - step*2
		ema50[i] = p - step*5
		macd[i] = step * float64(i) * 0.1
		bollU[i] = p + mathAbs(step)*6
		bollL[i] = p - mathAbs(step)*6
	}
	lastClosed := klines[n-1].Time
	return &market.TimeframeSeriesData{
		Timeframe:         tf,
		LastBarStatus:     "open",
		LastClosedBarTime: lastClosed,
		LatestClosedBar: &market.ClosedBarEvidence{
			Timeframe:   tf,
			Status:      market.ClosedBarStatusClosed,
			BarIndex:    n - 1,
			OpenTimeMs:  lastClosed,
			CloseTimeMs: lastClosed + dur.Milliseconds(),
		},
		Klines:      klines,
		EMA20Values: ema20,
		EMA50Values: ema50,
		MACDValues:  macd,
		BOLLUpper:   bollU,
		BOLLLower:   bollL,
		ATR14:       mathAbs(step) * 3,
	}
}

func mathAbs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func TestSummarizeCoinRegimeDetectsMultiTFAlignmentAndFlow(t *testing.T) {
	data := &market.Data{
		Symbol:        "BTCUSDT",
		CurrentPrice:  46250,
		PriceChange1h: -0.9,
		TimeframeData: map[string]*market.TimeframeSeriesData{
			"4h":  trendingSeries("4h", 4*time.Hour, 48000, -40),
			"1h":  trendingSeries("1h", time.Hour, 47000, -20),
			"15m": trendingSeries("15m", 15*time.Minute, 45800, 12),
			"5m":  trendingSeries("5m", 5*time.Minute, 46000, 6),
		},
		Derivatives: &market.DerivativesMetrics{
			OIChange1hPct: 1.4,
			TakerLSR5m:    0.78,
			TopLSRSize:    0.58,
		},
	}

	regime := SummarizeCoinRegime(data)
	assert.Equal(t, "bear", regime.MacroBias)
	assert.Equal(t, "bull", regime.MicroBias)
	assert.Equal(t, "rally_in_downtrend", regime.Regime)
	assert.Equal(t, "short_build", regime.OIPriceQuadrant)
	assert.Equal(t, "bear_flow", regime.OrderflowBias)

	line := FormatCompactRegimeLine(regime)
	assert.Contains(t, line, "regime=rally_in_downtrend")
	assert.Contains(t, line, "oi_flow=short_build")
	assert.Contains(t, line, "flow=bear_flow")
}

func TestSimulateTradePlanValidatesAllGateConstraintsDeterministically(t *testing.T) {
	ctx, _, closedAtISO := harnessTestFixture()
	ctx.Account.Principal = 500.0
	ctx.Account.AvailableBalance = 500.0
	ctx.MarketDataMap["BTCUSDT"].CurrentPrice = 50000.0

	reg := NewReadOnlyToolRegistry(ReadOnlyToolDeps{
		Context:         ctx,
		Principal:       500.0,
		PositionPercent: 20.0, // planned notional = 100 USDT; 2% cap = 10 USDT
		BTCETHLeverage:  20,
		AltcoinLeverage: 10,
		ContractDetailFn: func(symbol string) (*market.GateContractDetail, error) {
			return &market.GateContractDetail{
				Contract:          "BTC_USDT",
				Symbol:            "BTCUSDT",
				Status:            "trading",
				QuantoMultiplier:  0.0001, // 1 contract = 0.0001 BTC = 5 USDT @ 50,000
				OrderSizeMin:      1,
				OrderPriceRound:   0.1,
				TakerFeeRate:      0.0005,
				LeverageMin:       1,
				LeverageMax:       100,
				OrderPriceDeviate: 0.03, // Live Gate BTC_USDT limit-order deviate (3%): must NOT block >3% market TP!
			}, nil
		},
	})

	// 1. Valid plan: SL 1% away (49500), TP 4% away (52000 > 3% limit deviate), verified closed_at.
	raw, trace := reg.Execute(context.Background(), 1, mcp.ToolCall{
		ID: "sim-ok",
		Function: mcp.ToolCallFunction{
			Name:      ToolSimulateTradePlan,
			Arguments: `{"symbol":"BTCUSDT","side":"long","leverage":10,"stop_loss":49500.04,"take_profit":52000.04,"structure_timeframe":"15m","structure_closed_at":"` + closedAtISO + `"}`,
		},
	})
	require.Empty(t, trace.Error)
	var okResp map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &okResp))
	assert.Equal(t, true, okResp["passes_all_gates"])
	assert.Equal(t, "20", okResp["contracts"], "100 USDT / 5 USDT per contract = 20 contracts")
	assert.Equal(t, 49500.1, okResp["aligned_stop_loss"], "LONG SL ceils to 0.1 tick")
	assert.Equal(t, 52000.1, okResp["aligned_take_profit"], "LONG TP ceils to 0.1 tick")
	assert.InDelta(t, 0.10, okResp["round_trip_fee_usd"], 0.01)
	assert.Greater(t, okResp["net_rr"].(float64), 3.0)

	// 2. Plan exceeding 2% principal loss cap (SL 12% away => 12 USDT > 10 USDT cap).
	raw, _ = reg.Execute(context.Background(), 1, mcp.ToolCall{
		ID: "sim-cap",
		Function: mcp.ToolCallFunction{
			Name:      ToolSimulateTradePlan,
			Arguments: `{"symbol":"BTCUSDT","side":"long","leverage":10,"stop_loss":44000,"take_profit":59000}`,
		},
	})
	var capResp map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &capResp))
	assert.Equal(t, false, capResp["passes_all_gates"])
	assert.Contains(t, raw, "exceeds 2% of principal")
}

func TestOrderBookAndMarketIntelReadOnlyTools(t *testing.T) {
	ctx, _, _ := harnessTestFixture()
	sent := 0.42
	reg := NewReadOnlyToolRegistry(ReadOnlyToolDeps{
		Context:         ctx,
		Principal:       100,
		PositionPercent: 100,
		OrderBookFn: func(symbol string, limit int, notionalUSD float64) (*market.GateOrderBookSummary, error) {
			return &market.GateOrderBookSummary{
				Contract:      "BTC_USDT",
				BestBid:       91499.9,
				BestAsk:       91500.1,
				SpreadBps:     0.02,
				ImbalanceTop5: 0.35,
			}, nil
		},
		LiquidationsFn: func(symbol string, limit int) (*market.GateLiquidationSummary, error) {
			return &market.GateLiquidationSummary{Contract: "BTC_USDT", Count: 3, ShortLiqUSD: 250000, DominantSide: "shorts_liquidated"}, nil
		},
		FundingHistFn: func(symbol string, limit int) ([]market.GateFundingPoint, error) {
			return []market.GateFundingPoint{{TimeSec: 1700000000, Rate: 0.0001}}, nil
		},
		MarketIntelFn: func(ctx context.Context, coin string) (*MarketIntelligenceResult, error) {
			return &MarketIntelligenceResult{
				Coin:                   coin,
				OverallSentiment:       &sent,
				SentimentLabel:         "positive",
				MarketBTCNewsHeadlines: []string{"BTC spot inflows accelerate"},
			}, nil
		},
	})

	rawOB, traceOB := reg.Execute(context.Background(), 1, mcp.ToolCall{
		ID:       "ob-1",
		Function: mcp.ToolCallFunction{Name: ToolGetOrderBookAndFlow, Arguments: `{"symbol":"BTCUSDT","depth":20}`},
	})
	require.Empty(t, traceOB.Error)
	assert.Contains(t, rawOB, `"imbalance_top5":0.35`)
	assert.Contains(t, rawOB, `"short_liq_usd":250000`)

	rawIntel, traceIntel := reg.Execute(context.Background(), 1, mcp.ToolCall{
		ID:       "intel-1",
		Function: mcp.ToolCallFunction{Name: ToolGetMarketIntelligence, Arguments: `{"symbol":"BTCUSDT"}`},
	})
	require.Empty(t, traceIntel.Error)
	assert.Contains(t, rawIntel, `"sentiment_label":"positive"`)
	assert.Contains(t, rawIntel, "BTC spot inflows accelerate")
}

func TestExtractMemoryUpdatesParsesAliasesAndWatchpoints(t *testing.T) {
	reply := `<reasoning>Waiting for pullback.</reasoning>
<decision>[{"symbol":"BTCUSDT","action":"wait","reasoning":"waiting for supply zone"}]</decision>
<memory>[{"symbol":"BTCUSDT","bias":"short","setup_type":"pullback","thesis":"Re-test supply","key_levels":[100000,46400],"watch_zone_low":46400,"watch_zone_high":46280,"watch_below":45500,"trigger":"15m rejection at 46350","invalidation":"15m close > 46600","ttl_minutes":180}]</memory>`

	updates := extractMemoryUpdates(reply)
	require.Len(t, updates, 1)
	u := updates[0]
	assert.Equal(t, "BTCUSDT", u.Symbol)
	assert.Equal(t, "short", u.Bias)
	assert.Equal(t, "pullback", u.SetupType)
	assert.Equal(t, "100000,46400", u.KeyLevels, "large numeric key_levels must preserve exact decimal notation")
	assert.Equal(t, 46280.0, u.WatchZoneLow, "inverted zone bounds must normalize")
	assert.Equal(t, 46400.0, u.WatchZoneHigh)
	assert.Equal(t, 45500.0, u.WatchBelow)
	assert.Equal(t, "15m rejection at 46350", u.TriggerCond, "alias 'trigger' must map to TriggerCond")
	assert.Equal(t, "15m close > 46600", u.InvalidationCond, "alias 'invalidation' must map to InvalidationCond")
}

func TestExtractDecisionsSanitizesTrailingCommasAndBareObject(t *testing.T) {
	withTrailing := `<decision>[{"symbol":"BTCUSDT","action":"wait","reasoning":"chop",},]</decision>`
	decs, err := extractDecisions(withTrailing)
	require.NoError(t, err)
	require.Len(t, decs, 1)
	assert.Equal(t, "wait", decs[0].Action)

	bareObj := `<decision>{"symbol":"BTCUSDT","action":"wait","reasoning":"single obj"}</decision>`
	decs, err = extractDecisions(bareObj)
	require.NoError(t, err)
	require.Len(t, decs, 1)
	assert.Equal(t, "wait", decs[0].Action)

	// Chinese prose inside string values (pause commas between digits, tildes, curly quotes) must NOT trigger false JSON errors.
	chineseProse := "<decision>```json\n[{\"symbol\":\"ETHUSDT\",\"action\":\"wait\",\"reasoning\":\"盘口ask失衡-0.63、1508.57挂“21.2万U卖墙”，区间1501~1511观望\"}]\n```</decision>"
	decs, err = extractDecisions(chineseProse)
	require.NoError(t, err)
	require.Len(t, decs, 1)
	assert.Contains(t, decs[0].Reasoning, "“21.2万U卖墙”")
	assert.Contains(t, decs[0].Reasoning, "1501~1511")

	// Unquoted thousand separator in an actual numeric field must still fail clearly.
	badNum := `<decision>[{"symbol":"BTCUSDT","action":"open_long","stop_loss":46,500,"take_profit":48000}]</decision>`
	_, err = extractDecisions(badNum)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "thousand separator")
}

func TestRunDecisionHarnessDeduplicatesToolsAndRepairsMalformedJSON(t *testing.T) {
	ctx, engine, _ := harnessTestFixture()
	client := &harnessFakeClient{
		steps: []func(*mcp.Request) (*mcp.LLMResponse, error){
			func(_ *mcp.Request) (*mcp.LLMResponse, error) {
				return &mcp.LLMResponse{
					ToolCalls: []mcp.ToolCall{
						{ID: "c1", Type: "function", Function: mcp.ToolCallFunction{Name: ToolGetContractMetrics, Arguments: `{"symbol":"BTCUSDT"}`}},
						{ID: "c2", Type: "function", Function: mcp.ToolCallFunction{Name: ToolGetContractMetrics, Arguments: `{"symbol": "BTCUSDT"}`}},
					},
					FinishReason: "tool_calls",
				}, nil
			},
			func(_ *mcp.Request) (*mcp.LLMResponse, error) {
				// Return truncated <decision> to trigger 1 bounded repair turn.
				return &mcp.LLMResponse{
					Content:      `<reasoning>Hold off</reasoning><decision>[{"symbol":"BTCUSDT","action":"wait"`,
					FinishReason: "length",
				}, nil
			},
			func(req *mcp.Request) (*mcp.LLMResponse, error) {
				assert.Equal(t, "none", req.ToolChoice, "repair turn must disable tools")
				assert.NotEmpty(t, req.Tools, "repair turn must include Tools alongside tool_choice=none for OpenAI/DeepSeek API compatibility")
				return &mcp.LLMResponse{
					Content:      `<decision>[{"symbol":"BTCUSDT","action":"wait","reasoning":"repaired"}]</decision>`,
					FinishReason: "stop",
				}, nil
			},
		},
	}

	got, err := RunDecisionHarness(ctx, client, engine, "balanced", DefaultHarnessBudget())
	require.NoError(t, err)
	require.Len(t, got.Decisions, 1)
	assert.Equal(t, "wait", got.Decisions[0].Action)
	assert.Equal(t, "repaired", got.Decisions[0].Reasoning)
	assert.Equal(t, "Hold off", got.CoTTrace, "must preserve prior reasoning chain across repair turn")
	assert.Equal(t, 3, got.HarnessSummary.Rounds)
}

func TestWriteMarketEnvGuardsCorruptQuadrillionMarketCap(t *testing.T) {
	snap := fullSnapshot()
	snap.TotalMarketCap = 87_301_790_000_000_000 // $87 quadrillion upstream glitch
	var sb strings.Builder
	WriteMarketEnv(&sb, snap, zhConfig(), LangChinese)
	out := sb.String()
	assert.Contains(t, out, "总市值 [n/a]")
	assert.NotContains(t, out, "87301790000000000")
}
