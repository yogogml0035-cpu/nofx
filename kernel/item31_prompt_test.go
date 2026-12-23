package kernel

import (
	"strings"
	"testing"
	"time"

	"nofx/market"
	"nofx/mcp"
	"nofx/store"
)

// Item #31 / A1：有仓 prompt 必须含真实入场时刻、快照时刻、秒级持仓时长、已付费用与保护 ID；
// 204 秒不得显示成 0 分钟。
func TestPositionPromptCarriesRealTimesAndSeconds(t *testing.T) {
	cfg := store.GetDefaultStrategyConfig("en")
	engine := NewStrategyEngine(&cfg)
	entryMs := time.Date(2026, 11, 28, 16, 51, 44, 0, time.UTC).UnixMilli()
	snapshotMs := time.Date(2026, 11, 28, 16, 55, 8, 0, time.UTC).UnixMilli()
	pos := PositionInfo{
		Symbol: "BTC_USDT", Side: "long", EntryPrice: 59501.1, MarkPrice: 59524.15,
		Quantity: 0.0001, Leverage: 5, UnrealizedPnL: 0.0023, UnrealizedPnLPct: 0.19,
		PeakPnLPct: 0.21, LiquidationPrice: 1128549.85, MarginUsed: 1.19,
		EntryTimeMs: entryMs, SnapshotTimeMs: snapshotMs, HoldingSeconds: 204,
		EntryTimeSource: "db_position", Contracts: "1", SizeStep: "1",
		EntryFee: 0.002975055, ExitFee: 0, FundingFee: 0, FeesKnown: true,
		PositionValue: 5.95, CanPartialClose: false,
		PartialCloseUnavailableReason: "position is a single size step (1 contracts)",
		StopLoss:                      59430, TakeProfit: 60100,
		StopLossOrderID: "2126700339347329024", StopLossOrderStatus: "open",
		TakeProfitOrderID: "2126700339347329025", TakeProfitOrderStatus: "open",
		ProtectionStatus:        ProtectionStatusBothActive,
		ProtectionCoverageValid: true,
		OriginalReason:      "5m volume breakout, 15m still forming", Invalidation: "back below 59430",
		EntryStructure: "15M open (last closed 2026-11-28 16:45 UTC)", OpenDecisionID: 175,
		LastProtectionResult: "status=rejected kind=stop_loss error=AUTO_USER_EXIST_POSITION_ORDER",
		ProtectionUpdatedAt:  snapshotMs - 60000,
		EstimatedCloseFee:    0.002976, EstimatedFeeSource: "taker 0.05% at snapshot",
	}
	row := engine.formatPositionInfo(1, pos, &Context{})

	for _, want := range []string{
		"Holding Duration 3m24s (204s)",
		"Opened 2026-11-28 16:51:44 UTC",
		"(entry_time_source db_position)",
		"Snapshot 2026-11-28 16:55:08 UTC",
		"Fees paid: entry 0.002975 USDT",
		"estimated close fee 0.002976 USDT (estimate: taker 0.05% at snapshot)",
		"SL 59430 (order 2126700339347329024, status open)",
		"TP 60100 (order 2126700339347329025, status open)",
		"5m volume breakout",
		"Invalidation: back below 59430",
		"Last protection update",
		"status=rejected",
		"Qty 0.0001 (1 contracts, size step 1)",
	} {
		if !strings.Contains(row, want) {
			t.Errorf("position row missing %q:\n%s", want, row)
		}
	}
	if strings.Contains(row, "Holding Duration 0 min") {
		t.Fatalf("holding duration must not be truncated to 0 min:\n%s", row)
	}
	if got := FormatHoldingDuration(45); got != "45s" {
		t.Errorf("FormatHoldingDuration(45) = %q", got)
	}
	if got := FormatHoldingDuration(2043); !strings.Contains(got, "34m03s") {
		t.Errorf("FormatHoldingDuration(2043) = %q", got)
	}
}

// Item #31 / A2/F5：最近交易摘要用净额，毛额与双边费单独给出，退出来源明示。
func TestRecentTradesPromptShowsNetAndSource(t *testing.T) {
	cfg := store.GetDefaultStrategyConfig("en")
	engine := NewStrategyEngine(&cfg)
	ctx := &Context{RecentOrders: []RecentOrder{{
		Symbol: "BTCUSDT", Side: "long", EntryPrice: 59501.1, ExitPrice: 59528.2,
		RealizedPnL: -0.003241465, NetPnL: -0.003241465, GrossPnL: 0.00271,
		EntryFee: 0.002975055, ExitFee: 0.002976410, FundingFee: 0,
		PnLPct: -0.54, PnLPctBasis: "margin", EntryTime: "11-28 16:51 UTC", ExitTime: "11-28 16:56 UTC",
		HoldDuration: "4m51s (291s)", HoldSeconds: 291, ExitSource: "model",
	}}}
	text := engine.BuildUserPrompt(ctx)
	for _, want := range []string{
		"Profit is NET (gross − entry fee − exit fee + funding)",
		"Loss (net): -0.003241 USDT",
		"gross +0.002710",
		"fees entry 0.002975 + exit 0.002976",
		"exit: model",
		"basis: unavailable",
		"4m51s (291s)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("recent trades prompt missing %q", want)
		}
	}
}

// Item #31 / A6 + T1：开仓校验目标周期存在已收盘结构证据（即使末根为新开占位柱仍放行），
// 缺失已收盘 K 线、状态未知或引用未收盘/不匹配收线时间均确定性拒绝；平仓不受影响。
func TestOpenDecisionRequiresClosedStructureTimeframe(t *testing.T) {
	closedOpen := time.Date(2026, 11, 28, 16, 45, 0, 0, time.UTC).UnixMilli()
	closedEnd := time.Date(2026, 11, 28, 17, 0, 0, 0, time.UTC).UnixMilli()
	closedEv := market.ClosedBarEvidence{
		Timeframe: "15m", Status: market.ClosedBarStatusClosed, BarIndex: 10,
		OpenTimeMs: closedOpen, CloseTimeMs: closedEnd,
	}
	missingEv := market.ClosedBarEvidence{
		Timeframe: "15m", Status: market.ClosedBarStatusMissing, BarIndex: -1,
	}
	sizing := DecisionSizing{
		Principal: 1000, PositionPercent: 10, BTCETHLeverage: 10, AltcoinLeverage: 5,
		Prices:    map[string]float64{"BTCUSDT": 100000},
		Positions: nil,
		ClosedStructures: map[string]map[string]market.ClosedBarEvidence{
			"BTCUSDT": {
				"5m":  {Timeframe: "5m", Status: market.ClosedBarStatusClosed, BarIndex: 20, OpenTimeMs: closedOpen, CloseTimeMs: closedOpen + 5*60*1000},
				"15m": missingEv,
			},
		},
	}
	decision := &Decision{
		Symbol: "BTCUSDT", Action: "open_long", Leverage: 5,
		StopLoss: 95000, TakeProfit: 110000, Confidence: 80,
		StructureTimeframe: "15M",
	}
	err := validateDecision(decision, sizing)
	if err == nil || !strings.Contains(err.Error(), "unclosed_structure:15m") {
		t.Fatalf("expected missing 15m closed-bar rejection, got %v", err)
	}

	// 已收盘证据存在时允许开仓（无论是否缺省 structure_closed_at）
	sizing.ClosedStructures["BTCUSDT"]["15m"] = closedEv
	decision = &Decision{
		Symbol: "BTCUSDT", Action: "open_long", Leverage: 5,
		StopLoss: 95000, TakeProfit: 110000, Confidence: 80,
		StructureTimeframe: "15m",
		StructureClosedAt:  "2026-11-28T17:00:00Z",
	}
	if err := validateDecision(decision, sizing); err != nil {
		t.Fatalf("closed 15m structure evidence should be allowed: %v", err)
	}

	// #191 场景：平仓不受结构资格检查影响（即时风险退出继续执行）
	closeDecision := &Decision{
		Symbol: "BTCUSDT", Action: "close_long", StructureTimeframe: "15m",
	}
	sizing.ClosedStructures["BTCUSDT"]["15m"] = missingEv
	if err := validateDecision(closeDecision, sizing); err != nil {
		t.Fatalf("close must not be blocked by structure state: %v", err)
	}

	// 未声明结构周期时按现行策略结构周期 15M 校验：无已收盘证据同样拒绝
	plain := &Decision{
		Symbol: "BTCUSDT", Action: "open_long", Leverage: 5,
		StopLoss: 95000, TakeProfit: 110000, Confidence: 80,
	}
	if err := validateDecision(plain, sizing); err == nil || !strings.Contains(err.Error(), "unclosed_structure:15m") {
		t.Fatalf("open without structure_timeframe must still validate the default 15m structure, got %v", err)
	}
	sizing.ClosedStructures["BTCUSDT"]["15m"] = closedEv
	if err := validateDecision(plain, sizing); err != nil {
		t.Fatalf("default 15m closed structure should allow the open: %v", err)
	}

	// 快照缺该标的 / 该周期状态未知 / 仅形成中占位：明确拒绝，而不是放行
	missingSymbol := &Decision{Symbol: "SOLUSDT", Action: "open_long", Leverage: 5, StopLoss: 95, TakeProfit: 110, Confidence: 80}
	if err := validateDecision(missingSymbol, sizing); err == nil || !strings.Contains(err.Error(), "unclosed_structure:15m") {
		t.Fatalf("missing symbol snapshot must be refused, got %v", err)
	}
	sizing.ClosedStructures["BTCUSDT"]["15m"] = market.ClosedBarEvidence{Timeframe: "15m", Status: market.ClosedBarStatusUnknown, BarIndex: -1}
	if err := validateDecision(plain, sizing); err == nil || !strings.Contains(err.Error(), "unclosed_structure:15m") {
		t.Fatalf("unknown 15m state must be refused, got %v", err)
	}
	sizing.ClosedStructures["BTCUSDT"]["15m"] = missingEv
	if err := validateDecision(plain, sizing); err == nil || !strings.Contains(err.Error(), "unclosed_structure:15m") {
		t.Fatalf("missing closed 15m bar must be refused, got %v", err)
	}
	// 声明了快照里不存在的周期同样拒绝
	unknownTF := &Decision{
		Symbol: "BTCUSDT", Action: "open_long", Leverage: 5,
		StopLoss: 95000, TakeProfit: 110000, Confidence: 80,
		StructureTimeframe: "4h",
	}
	if err := validateDecision(unknownTF, sizing); err == nil || !strings.Contains(err.Error(), "unclosed_structure:4h") {
		t.Fatalf("a declared timeframe absent from the snapshot must be refused, got %v", err)
	}
}

// closedStructure 构造“15m 存在已收盘结构证据”的快照，供既有校验用例使用：
// 生产构造现在总会传入 ClosedStructures，不声明结构的开仓也按 15M 校验（A6 + T1）。
func closedStructure(symbols ...string) map[string]map[string]market.ClosedBarEvidence {
	out := make(map[string]map[string]market.ClosedBarEvidence, len(symbols))
	openMs := time.Date(2026, 11, 28, 16, 45, 0, 0, time.UTC).UnixMilli()
	closeMs := time.Date(2026, 11, 28, 17, 0, 0, 0, time.UTC).UnixMilli()
	for _, symbol := range symbols {
		out[normalizeClosedBarSymbol(symbol)] = map[string]market.ClosedBarEvidence{
			"15m": {
				Timeframe:   "15m",
				Status:      market.ClosedBarStatusClosed,
				BarIndex:    0,
				OpenTimeMs:  openMs,
				CloseTimeMs: closeMs,
			},
		}
	}
	return out
}

// Item #31 / A6 + T1：生产构造路径（GetFullDecisionWithStrategy → parseFullDecisionResponse）
// 必须把本轮行情快照的已收盘结构证据交给决策校验；仅有未收盘占位柱时拒绝，
// 存在上一根已收盘柱（即使末根为 open 占位柱）时放行。
func TestProductionDecisionSizingCarriesClosedBars(t *testing.T) {
	cfg := store.GetDefaultStrategyConfig("en")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	engine := NewStrategyEngine(&cfg)

	closedAt := time.Date(2026, 11, 28, 16, 45, 0, 0, time.UTC).UnixMilli()
	formingAt := closedAt + 15*60*1000
	snapshot := time.Date(2026, 11, 28, 17, 0, 5, 0, time.UTC)
	newContext := func(status string, klines []market.KlineBar, lastClosed int64) *Context {
		series := &market.TimeframeSeriesData{
			Timeframe: "15m", LastBarStatus: status, LastClosedBarTime: lastClosed,
			Klines: klines,
		}
		data := &market.Data{Symbol: "BTCUSDT", CurrentPrice: 100000, TimeframeData: map[string]*market.TimeframeSeriesData{"15m": series}}
		return &Context{
			CurrentTime:    snapshot.Format("2006-01-02 15:04:05 UTC"),
			CandidateCoins: []CandidateCoin{{Symbol: "BTCUSDT", Sources: []string{"static"}}},
			MarketDataMap:  map[string]*market.Data{"BTCUSDT": data},
			Account:        AccountInfo{Principal: 1000, TotalEquity: 1000, AvailableBalance: 1000},
		}
	}
	openJSON := `<decision>[{"symbol":"BTCUSDT","action":"open_long","leverage":5,"stop_loss":98000,"take_profit":110000,"confidence":80,"structure_timeframe":"15m","structure_closed_at":"2026-11-28T17:00:00Z"}]</decision>`

	// 快照只有一根仍在形成中的 K 线（无已收盘 K 线）：生产路径必须拒绝。
	onlyForming := []market.KlineBar{{Time: closedAt, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10}}
	denied, err := GetFullDecisionWithStrategy(newContext("open", onlyForming, 0), &scriptedAIClient{reply: openJSON}, engine, "")
	if err == nil {
		t.Fatalf("open without any closed 15m bar must be rejected by the production path")
	}
	if !strings.Contains(err.Error(), "unclosed_structure:15m") {
		t.Fatalf("production rejection reason = %v", err)
	}
	if denied == nil || len(denied.Rejected) != 1 {
		t.Fatalf("rejected decision must be reported: %+v", denied)
	}

	// 收线后 5 秒：数组含已收盘 16:45 柱 + 新开未收盘 17:00 占位柱，必须放行。
	postCloseBars := []market.KlineBar{
		{Time: closedAt, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10},
		{Time: formingAt, Open: 1.5, High: 1.6, Low: 1.4, Close: 1.55, Volume: 1},
	}
	allowedOpenTail, err := GetFullDecisionWithStrategy(newContext("open", postCloseBars, closedAt), &scriptedAIClient{reply: openJSON}, engine, "")
	if err != nil {
		t.Fatalf("post-close snapshot with open trailing bar must allow entry citing closed 16:45 bar: %v", err)
	}
	if allowedOpenTail == nil || len(allowedOpenTail.Decisions) != 1 || allowedOpenTail.Decisions[0].Action != "open_long" {
		t.Fatalf("allowed decisions = %+v", allowedOpenTail)
	}

	// 末根已收盘：同样允许。
	allowedClosedTail, err := GetFullDecisionWithStrategy(newContext("closed", onlyForming, closedAt), &scriptedAIClient{reply: openJSON}, engine, "")
	if err != nil {
		t.Fatalf("closed 15m structure must be allowed by the production path: %v", err)
	}
	if allowedClosedTail == nil || len(allowedClosedTail.Decisions) != 1 || allowedClosedTail.Decisions[0].Action != "open_long" {
		t.Fatalf("allowed decisions = %+v", allowedClosedTail)
	}
}

// scriptedAIClient 返回固定决策正文，用于走完生产解析/校验路径而不访问模型。
type scriptedAIClient struct{ reply string }

func (c *scriptedAIClient) SetAPIKey(string, string, string) {}
func (c *scriptedAIClient) SetTimeout(time.Duration)         {}
func (c *scriptedAIClient) CallWithMessages(string, string) (string, error) {
	return c.reply, nil
}
func (c *scriptedAIClient) CallWithRequest(*mcp.Request) (string, error) { return c.reply, nil }
func (c *scriptedAIClient) CallWithRequestStream(*mcp.Request, func(string)) (string, error) {
	return c.reply, nil
}
func (c *scriptedAIClient) CallWithRequestFull(*mcp.Request) (*mcp.LLMResponse, error) {
	return &mcp.LLMResponse{Content: c.reply, FinishReason: "stop"}, nil
}
func TestMarketDataMarksClosedBars(t *testing.T) {
	cfg := store.GetDefaultStrategyConfig("en")
	engine := NewStrategyEngine(&cfg)
	closedAt := time.Date(2026, 11, 28, 16, 45, 0, 0, time.UTC).UnixMilli()
	series := &market.TimeframeSeriesData{
		Timeframe: "15m",
		Klines: []market.KlineBar{
			{Time: closedAt, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10},
			{Time: closedAt + 15*60*1000, Open: 1.5, High: 2.2, Low: 1.4, Close: 2.1, Volume: 12},
		},
		LastBarClosed: false, LastBarStatus: "open", LastClosedBarTime: closedAt,
	}
	data := &market.Data{
		Symbol: "BTCUSDT", CurrentPrice: 2.1,
		TimeframeData: map[string]*market.TimeframeSeriesData{"15m": series},
	}
	text := engine.formatMarketData(data)
	for _, want := range []string{
		"=== 15M Timeframe (oldest → latest) | last bar OPEN (live, not closed) ===",
		"<- current",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("market data missing %q:\n%s", want, text)
		}
	}

	// 已收线状态：最后一根是 closed
	series.LastBarStatus = "closed"
	series.LastBarClosed = true
	text = engine.formatMarketData(data)
	if !strings.Contains(text, "last bar CLOSED at 11-28 16:45 UTC") {
		t.Errorf("closed state not labelled:\n%s", text)
	}
}

// Item #31 / A7：紧凑表示候选与完整表示逐字段等值（同精度、同顺序、同已收/未收线状态），
// 默认关闭；只有对照通过才允许作为可配置候选，不静默替换。
func TestCompactRenderingIsFieldByFieldEquivalent(t *testing.T) {
	cfg := store.GetDefaultStrategyConfig("en")
	cfg.Indicators.EnableEMA = true
	cfg.Indicators.EnableMACD = true
	cfg.Indicators.EnableATR = true
	cfg.Indicators.EnableRSI = true
	cfg.Indicators.EnableBOLL = true
	cfg.Indicators.EnableVolume = true
	engine := NewStrategyEngine(&cfg)

	const bars = 300
	klines := make([]market.KlineBar, bars)
	ema := make([]float64, bars-19)
	macd := make([]float64, bars-25)
	rsi7 := make([]float64, bars-7)
	rsi14 := make([]float64, bars-14)
	bollUpper := make([]float64, bars-19)
	bollMiddle := make([]float64, bars-19)
	bollLower := make([]float64, bars-19)
	for i := 0; i < bars; i++ {
		base := 100 + float64(i)*0.01
		klines[i] = market.KlineBar{
			Time: time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * 5 * time.Minute).UnixMilli(),
			Open: base, High: base + 0.5, Low: base - 0.4, Close: base + 0.2, Volume: 1000 + float64(i),
		}
	}
	for i := range ema {
		ema[i] = 100.1234 + float64(i)*0.001
	}
	for i := range macd {
		macd[i] = -0.5 + float64(i)*0.002
	}
	for i := range rsi7 {
		rsi7[i] = 45 + float64(i)*0.1
	}
	for i := range rsi14 {
		rsi14[i] = 50 + float64(i)*0.05
	}
	for i := range bollUpper {
		bollUpper[i] = 101.5 + float64(i)*0.001
		bollMiddle[i] = 100.5 + float64(i)*0.001
		bollLower[i] = 99.5 + float64(i)*0.001
	}
	series := &market.TimeframeSeriesData{
		Timeframe: "5m", Klines: klines, EMA20Values: ema, EMA50Values: ema, MACDValues: macd,
		RSI7Values: rsi7, RSI14Values: rsi14,
		BOLLUpper: bollUpper, BOLLMiddle: bollMiddle, BOLLLower: bollLower,
		ATR14: 1.2345, LastBarStatus: "open", LastBarClosed: false,
		LastClosedBarTime: klines[bars-2].Time,
	}
	data := &market.Data{Symbol: "BTCUSDT", CurrentPrice: 102.99,
		TimeframeData: map[string]*market.TimeframeSeriesData{"5m": series}}

	comparison := CompareMarketDataRenderings(engine, data)
	if len(comparison) == 0 {
		t.Fatal("comparison produced no fields")
	}
	for _, field := range comparison {
		if !field.InFull || !field.InCompact || !field.Equal {
			t.Fatalf("field %s/%s differs: full=%v compact=%v equal=%v",
				field.Timeframe, field.Field, field.InFull, field.InCompact, field.Equal)
		}
	}
	covered := map[string]bool{}
	for _, field := range comparison {
		covered[field.Field] = true
	}
	for _, want := range []string{"RSI7", "RSI14", "BOLL Upper", "BOLL Middle", "BOLL Lower"} {
		if !covered[want] {
			t.Fatalf("comparison did not cover %s", want)
		}
	}
	// 300 根 × 6 个值 + 指标数组与 ATR 都已对照
	if len(comparison) < bars*6 {
		t.Fatalf("comparison covered only %d fields", len(comparison))
	}
	// 无 K 线时 Volume/Mid prices 分支也逐字段对照（L6）。
	volumeSeries := &market.TimeframeSeriesData{
		Timeframe: "1h", MidPrices: []float64{100.1, 100.2, 100.3},
		Volume: []float64{1234.5, 2345.6, 3456.7}, ATR14: 0.5,
	}
	volumeData := &market.Data{Symbol: "BTCUSDT", CurrentPrice: 100.3,
		TimeframeData: map[string]*market.TimeframeSeriesData{"1h": volumeSeries}}
	volumeComparison := CompareMarketDataRenderings(engine, volumeData)
	volumeCovered := map[string]bool{}
	for _, field := range volumeComparison {
		if !field.InFull || !field.InCompact || !field.Equal {
			t.Fatalf("volume field %s differs: full=%v compact=%v equal=%v",
				field.Field, field.InFull, field.InCompact, field.Equal)
		}
		volumeCovered[field.Field] = true
	}
	if !volumeCovered["Volume (USDT)"] {
		t.Fatal("comparison did not cover the no-kline Volume branch")
	}
	// 默认关闭紧凑表示
	if cfg.Indicators.Klines.CompactRendering {
		t.Fatal("compact rendering must stay opt-in by default")
	}
}
