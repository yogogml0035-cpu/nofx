package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"

	"nofx/canonical"
	"nofx/kernel"
	"nofx/market"
	"nofx/provider/gate"
	"nofx/provider/gatemcp"
	"nofx/store"
)

// assistantFetchMarketIntel is a package-level seam defaulting to official Gate MCP intelligence.
var assistantFetchMarketIntel = defaultAssistantFetchMarketIntel

type assistantMarketIntel struct {
	Coin                 string                             `json:"coin"`
	OverallSentiment     *float64                           `json:"overall_sentiment,omitempty"`
	SentimentLabel       string                             `json:"sentiment_label,omitempty"`
	PositiveRatio        float64                            `json:"positive_ratio,omitempty"`
	NegativeRatio        float64                            `json:"negative_ratio,omitempty"`
	CoinNews             []string                           `json:"coin_news_headlines,omitempty"`
	CoinNewsDetailed     []gatemcp.NewsItem                 `json:"coin_news_detailed,omitempty"`
	Announcements        []string                           `json:"announcements,omitempty"`
	GateAnnouncements    []string                           `json:"gate_announcements,omitempty"`
	OfficialGateNotices  []market.GateOfficialAnnouncement  `json:"official_gate_notices,omitempty"`
	HotTopics            []gatemcp.HotTopic                 `json:"hot_topics,omitempty"`
	MentionBurst         *gatemcp.MentionBurst              `json:"mention_burst,omitempty"`
	MarketMoveReports    []gatemcp.MarketMoveReport         `json:"market_move_reports,omitempty"`
	MacroContext         *gatemcp.MacroContext              `json:"macro_context,omitempty"`
	InstitutionalMetrics *gatemcp.InstitutionalMetrics      `json:"institutional_metrics,omitempty"`
	ExchangeReserves     *gatemcp.ExchangeReserves          `json:"exchange_reserves,omitempty"`
	TechnicalAnalysis    *gatemcp.TechnicalAnalysis         `json:"technical_analysis,omitempty"`
	LiquidationMap       *gatemcp.LiquidationHeatmapSummary `json:"liquidation_heatmap,omitempty"`
	MarketOverview       *gatemcp.MarketOverview            `json:"market_overview,omitempty"`
	FearGreed            *gatemcp.FearGreed                 `json:"fear_greed,omitempty"`
	Warnings             []string                           `json:"warnings,omitempty"`
}

func defaultAssistantFetchMarketIntel(ctx context.Context, coin string, refPrice float64, includeOverview bool) (*assistantMarketIntel, error) {
	client := gatemcp.Shared()
	res := &assistantMarketIntel{Coin: coin}

	var (
		sent          *gatemcp.Sentiment
		sentErr       error
		coinNews      []gatemcp.NewsItem
		newsErr       error
		anncs         []gatemcp.NewsItem
		gateAnncs     []gatemcp.NewsItem
		officialAnncs []market.GateOfficialAnnouncement
		hotTopics     []gatemcp.HotTopic
		mentionBurst  *gatemcp.MentionBurst
		moveReports   []gatemcp.MarketMoveReport
		macroCtx      *gatemcp.MacroContext
		instMetrics   *gatemcp.InstitutionalMetrics
		exchReserves  *gatemcp.ExchangeReserves
		ta            *gatemcp.TechnicalAnalysis
		heatmap       *gatemcp.LiquidationHeatmapSummary
		overview      *gatemcp.MarketOverview
		fg            *gatemcp.FearGreed
		wg            sync.WaitGroup
	)
	wg.Add(12)
	go func() {
		defer wg.Done()
		sent, sentErr = client.SocialSentiment(ctx, coin)
	}()
	go func() {
		defer wg.Done()
		coinNews, newsErr = client.NewsByCoin(ctx, coin, 5)
		if (newsErr != nil || len(coinNews) == 0) && coin != "BTC" {
			if btcNews, bErr := client.News(ctx, 5); bErr == nil && len(btcNews) > 0 {
				coinNews, newsErr = btcNews, nil
			}
		}
	}()
	go func() {
		defer wg.Done()
		anncs, _ = client.Announcements(ctx, 3)
	}()
	go func() {
		defer wg.Done()
		gateAnncs, _ = client.GateAnnouncements(ctx, 4)
	}()
	go func() {
		defer wg.Done()
		officialAnncs, _ = assistantGetOfficialAnnouncements(ctx, "en", 10)
	}()
	go func() {
		defer wg.Done()
		hotTopics, _ = client.HotTopics(ctx, coin, 3)
	}()
	go func() {
		defer wg.Done()
		mentionBurst, _ = client.MentionBurst(ctx, coin)
	}()
	go func() {
		defer wg.Done()
		moveReports, _ = client.MarketMoveReports(ctx, coin, 2)
	}()
	go func() {
		defer wg.Done()
		macroCtx, _ = client.MacroContext(ctx)
	}()
	go func() {
		defer wg.Done()
		if coin == "BTC" || coin == "ETH" {
			instMetrics, _ = client.InstitutionalMetrics(ctx, coin)
		}
	}()
	go func() {
		defer wg.Done()
		exchReserves, _ = client.ExchangeReserves(ctx, coin)
	}()
	go func() {
		defer wg.Done()
		ta, _ = client.TechnicalAnalysis(ctx, coin)
		heatmap, _ = client.LiquidationHeatmap(ctx, coin, refPrice)
	}()
	if includeOverview {
		wg.Add(2)
		go func() {
			defer wg.Done()
			overview, _ = client.MarketOverview(ctx)
		}()
		go func() {
			defer wg.Done()
			fg, _ = client.FearGreed(ctx)
		}()
	}
	wg.Wait()

	if sentErr == nil && sent != nil {
		v := sent.OverallSentiment
		res.OverallSentiment = &v
		res.SentimentLabel = sent.SentimentLabel
		res.PositiveRatio = roundAgentFloat(sent.PositiveRatio, 3)
		res.NegativeRatio = roundAgentFloat(sent.NegativeRatio, 3)
	} else if sentErr != nil {
		res.Warnings = append(res.Warnings, "sentiment unavailable: "+sentErr.Error())
	}
	if newsErr == nil {
		for _, item := range coinNews {
			if title := strings.TrimSpace(item.Title); title != "" {
				res.CoinNews = append(res.CoinNews, title)
				res.CoinNewsDetailed = append(res.CoinNewsDetailed, item)
			}
		}
	} else {
		res.Warnings = append(res.Warnings, "news unavailable: "+newsErr.Error())
	}
	for _, item := range anncs {
		if title := strings.TrimSpace(item.Title); title != "" {
			res.Announcements = append(res.Announcements, title)
		}
	}
	for _, item := range gateAnncs {
		if title := strings.TrimSpace(item.Title); title != "" {
			res.GateAnnouncements = append(res.GateAnnouncements, title)
		}
	}
	if len(officialAnncs) > 0 {
		matched := market.MatchGateAnnouncementsForCoin(officialAnncs, coin)
		seenID := make(map[int64]bool, len(matched))
		for _, m := range matched {
			seenID[m.ID] = true
			res.OfficialGateNotices = append(res.OfficialGateNotices, m)
		}
		for _, it := range officialAnncs {
			if len(res.OfficialGateNotices) >= 4 {
				break
			}
			if !seenID[it.ID] && (it.Category == "delisting" || it.Category == "maintenance") {
				seenID[it.ID] = true
				res.OfficialGateNotices = append(res.OfficialGateNotices, it)
			}
		}
	}
	if len(hotTopics) > 0 {
		res.HotTopics = hotTopics
	}
	if mentionBurst != nil && (mentionBurst.IsBurst || mentionBurst.CurrentMentions > 0) {
		res.MentionBurst = mentionBurst
	}
	if len(moveReports) > 0 {
		res.MarketMoveReports = moveReports
	}
	if macroCtx != nil && (macroCtx.FedFundsRate != nil || len(macroCtx.UpcomingEvents) > 0) {
		res.MacroContext = macroCtx
	}
	if instMetrics != nil {
		res.InstitutionalMetrics = instMetrics
	}
	if exchReserves != nil {
		res.ExchangeReserves = exchReserves
	}
	if ta != nil && (ta.Signal != "" || len(ta.Timeframes) > 0) {
		res.TechnicalAnalysis = ta
	}
	if heatmap != nil {
		res.LiquidationMap = heatmap
	}
	if overview != nil {
		res.MarketOverview = overview
	}
	if fg != nil {
		res.FearGreed = fg
	}
	return res, nil
}

// positionFields normalizes both canonical AutoTrader snake_case position maps
// (`quantity`, `entry_price`, `mark_price`, `unrealized_pnl`, protection fields)
// and legacy exchange camelCase maps (`size`/`positionAmt`, `entryPrice`, `markPrice`, `unrealizedPnl`).
type positionFields struct {
	Symbol                  string
	Side                    string
	Quantity                float64
	EntryPrice              float64
	MarkPrice               float64
	UnrealizedPnL           float64
	UnrealizedPnLPct        float64
	LiquidationPrice        float64
	MarginUsed              float64
	Leverage                any
	HoldingSeconds          int64
	StopLoss                float64
	TakeProfit              float64
	ProtectionStatus        string
	ProtectionCoverageValid bool
	StopOrderID             string
	TakeOrderID             string
	ProtectionReason        string
	LastProtectionResult    string
	TrailingStopOrderID     string
	TrailingStopOffset      string
	TrailingStopActivation  float64
	TrailingStopTrigger     float64
	TrailingStopPriceType   string
}

func mapFirstPositiveFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if f := toFloat(v); f != 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return f
			}
		}
	}
	return 0
}

func mapFirstNonZeroFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if f := toFloat(v); f != 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return f
			}
		}
	}
	return 0
}

func extractPositionFields(p map[string]any) positionFields {
	qty := math.Abs(mapFirstNonZeroFloat(p, "quantity", "size", "positionAmt"))
	sym, _ := p["symbol"].(string)
	side, _ := p["side"].(string)
	protStatus, _ := p["protection_status"].(string)
	stopID, _ := p["stop_order_id"].(string)
	takeID, _ := p["take_order_id"].(string)
	protReason, _ := p["protection_reason"].(string)
	lastProt, _ := p["last_protection_result"].(string)
	covValid, _ := p["protection_coverage_valid"].(bool)
	holdSec := int64(mapFirstPositiveFloat(p, "holding_seconds"))
	trailID, _ := p["trailing_stop_order_id"].(string)
	trailOffset, _ := p["trailing_stop_offset"].(string)
	trailPriceType, _ := p["trailing_stop_price_type"].(string)

	return positionFields{
		Symbol:                  sym,
		Side:                    side,
		Quantity:                qty,
		EntryPrice:              mapFirstPositiveFloat(p, "entry_price", "entryPrice"),
		MarkPrice:               mapFirstPositiveFloat(p, "mark_price", "markPrice"),
		UnrealizedPnL:           mapFirstNonZeroFloat(p, "unrealized_pnl", "unrealizedPnl", "unRealizedProfit"),
		UnrealizedPnLPct:        mapFirstNonZeroFloat(p, "unrealized_pnl_pct", "unrealizedPnlPct"),
		LiquidationPrice:        mapFirstPositiveFloat(p, "liquidation_price", "liquidationPrice"),
		MarginUsed:              mapFirstPositiveFloat(p, "margin_used", "used_margin"),
		Leverage:                p["leverage"],
		HoldingSeconds:          holdSec,
		StopLoss:                mapFirstPositiveFloat(p, "stop_loss", "stopLoss"),
		TakeProfit:              mapFirstPositiveFloat(p, "take_profit", "takeProfit"),
		ProtectionStatus:        protStatus,
		ProtectionCoverageValid: covValid,
		StopOrderID:             stopID,
		TakeOrderID:             takeID,
		ProtectionReason:        protReason,
		LastProtectionResult:    lastProt,
		TrailingStopOrderID:     trailID,
		TrailingStopOffset:      trailOffset,
		TrailingStopActivation:  mapFirstPositiveFloat(p, "trailing_stop_activation"),
		TrailingStopTrigger:     mapFirstPositiveFloat(p, "trailing_stop_trigger"),
		TrailingStopPriceType:   trailPriceType,
	}
}

func (a *Agent) toolGetOrderBookAndFlow(ctx context.Context, argsJSON string) string {
	var args struct {
		Symbol      string  `json:"symbol"`
		Depth       int     `json:"depth"`
		NotionalUSD float64 `json:"notional_usd"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
	}
	raw := strings.ToUpper(strings.TrimSpace(args.Symbol))
	if raw == "" {
		return `{"error":"symbol is required"}`
	}
	sym := assistantCryptoSymbol(raw)
	if args.Depth <= 0 {
		args.Depth = 20
	}
	if args.Depth > 50 {
		args.Depth = 50
	}
	if args.NotionalUSD < 0 || math.IsNaN(args.NotionalUSD) || math.IsInf(args.NotionalUSD, 0) {
		args.NotionalUSD = 0
	}

	var (
		ob        *market.GateOrderBookSummary
		obErr     error
		tradeFlow *market.GateTradeFlowSummary
		liqSum    *market.GateLiquidationSummary
		liqErr    error
		history   []market.GateFundingPoint
		premIdx   *market.GatePremiumIndexSummary
		idxConst  *market.GateIndexConstituentsSummary
		adlState  *market.GateADLRiskState
		wg        sync.WaitGroup
	)
	wg.Add(7)
	go func() {
		defer wg.Done()
		ob, obErr = assistantGetOrderBook(ctx, sym, args.Depth, args.NotionalUSD)
	}()
	go func() {
		defer wg.Done()
		tradeFlow, _ = assistantGetTradeFlow(ctx, sym, 100)
	}()
	go func() {
		defer wg.Done()
		liqSum, liqErr = assistantGetLiquidations(ctx, sym, 50)
	}()
	go func() {
		defer wg.Done()
		history, _ = assistantGetFundingHistory(ctx, sym, 6)
	}()
	go func() {
		defer wg.Done()
		premIdx, _ = assistantGetPremiumIndex(ctx, sym, "5m", 12)
	}()
	go func() {
		defer wg.Done()
		idxCtx, idxCancel := context.WithTimeout(ctx, 2*time.Second)
		idxConst, _ = assistantGetIndexConstituents(idxCtx, sym)
		idxCancel()
	}()
	go func() {
		defer wg.Done()
		adlState, _ = assistantGetADLRisk(ctx, sym)
	}()
	wg.Wait()

	payload := map[string]any{
		"symbol":               sym,
		"simulated_notional":   roundAgentFloat(args.NotionalUSD, 2),
		"depth_levels_fetched": args.Depth,
	}
	var warnings []string
	if obErr != nil {
		warnings = append(warnings, "order_book unavailable: "+obErr.Error())
	} else if ob != nil {
		payload["order_book"] = ob
	}
	if tradeFlow != nil {
		payload["recent_trade_flow"] = tradeFlow
	}
	if liqErr == nil && liqSum != nil {
		payload["recent_liquidations_1h"] = liqSum
	} else if liqErr != nil {
		warnings = append(warnings, "liquidations unavailable: "+liqErr.Error())
	}
	if len(history) > 0 {
		payload["funding_history"] = history
	}
	if premIdx != nil {
		payload["premium_index"] = premIdx
	}
	if idxConst != nil {
		payload["index_constituents"] = idxConst
	}
	if adlState != nil && adlState.State != "" {
		payload["adl_risk_state"] = adlState.State
	}
	if len(warnings) > 0 {
		payload["warnings"] = warnings
	}
	if obErr != nil && len(payload) <= 4 {
		out, _ := json.Marshal(map[string]any{"error": strings.Join(warnings, "; ")})
		return string(out)
	}
	out, _ := json.Marshal(payload)
	return string(out)
}

func (a *Agent) toolSimulateTradePlan(ctx context.Context, storeUserID, argsJSON string) string {
	var args struct {
		Action                  string  `json:"action"`
		Symbol                  string  `json:"symbol"`
		Side                    string  `json:"side"`
		PositionSide            string  `json:"position_side"`
		Quantity                float64 `json:"quantity"`
		NotionalUSD             float64 `json:"notional_usd"`
		Leverage                int     `json:"leverage"`
		StopLoss                float64 `json:"stop_loss"`
		TakeProfit              float64 `json:"take_profit"`
		TrailingOffsetPct       float64 `json:"trailing_offset_pct"`
		TrailingActivationPrice float64 `json:"trailing_activation_price"`
		TrailingPriceType       string  `json:"trailing_price_type"`
		IsCrossMargin           *bool   `json:"is_cross_margin"`
		SlipRatio               float64 `json:"slip_ratio"`
		TraderID                string  `json:"trader_id"`
		ExchangeID              string  `json:"exchange_id"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
	}
	raw := strings.ToUpper(strings.TrimSpace(args.Symbol))
	if raw == "" {
		return `{"error":"symbol is required"}`
	}
	sym := assistantCryptoSymbol(raw)
	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action == "update_stop_loss" || action == "update_take_profit" || action == "set_trailing_stop" {
		simSide := strings.TrimSpace(args.PositionSide)
		if simSide == "" {
			simSide = args.Side
		}
		return a.simulateAgentPositionAction(ctx, storeUserID, action, sym, simSide, args.ExchangeID, args.TraderID, args.StopLoss, args.TakeProfit, args.TrailingOffsetPct, args.TrailingActivationPrice, args.TrailingPriceType)
	}
	side := strings.ToLower(strings.TrimSpace(args.Side))
	if side == "" {
		if action == "open_long" {
			side = "long"
		} else if action == "open_short" {
			side = "short"
		}
	}
	switch side {
	case "open_long", "buy":
		side = "long"
	case "open_short", "sell":
		side = "short"
	}
	if side != "long" && side != "short" {
		return `{"error":"side must be 'long' or 'short'"}`
	}
	if args.Leverage <= 0 {
		return `{"error":"leverage must be >= 1"}`
	}
	if args.StopLoss <= 0 || args.TakeProfit <= 0 || math.IsNaN(args.StopLoss) || math.IsNaN(args.TakeProfit) {
		return `{"error":"stop_loss and take_profit must be positive numbers"}`
	}
	slipRatio := args.SlipRatio
	if slipRatio <= 0 || slipRatio > 0.10 {
		slipRatio = 0.01
	}

	var (
		ticker    market.GateTicker
		tickerErr error
		detail    *market.GateContractDetail
		detailErr error
		tiers     []market.GateRiskLimitTier
		adlState  *market.GateADLRiskState
		wg        sync.WaitGroup
	)
	wg.Add(4)
	go func() {
		defer wg.Done()
		ticker, tickerErr = assistantGetTicker(sym)
	}()
	go func() {
		defer wg.Done()
		detail, detailErr = assistantGetContractDetail(ctx, sym)
	}()
	go func() {
		defer wg.Done()
		tCtx, tCancel := context.WithTimeout(ctx, 2*time.Second)
		tiers, _ = assistantGetRiskLimitTiers(tCtx, sym)
		tCancel()
	}()
	go func() {
		defer wg.Done()
		adlState, _ = assistantGetADLRisk(ctx, sym)
	}()
	wg.Wait()

	price := ticker.Last
	if price <= 0 && detail != nil {
		price = detail.LastPrice
	}
	if price <= 0 {
		if tickerErr != nil {
			return fmt.Sprintf(`{"error":"failed to fetch Gate price for %s: %s"}`, sym, tickerErr)
		}
		if detailErr != nil {
			return fmt.Sprintf(`{"error":"failed to fetch Gate contract for %s: %s"}`, sym, detailErr)
		}
		return fmt.Sprintf(`{"error":"no valid price available for %s"}`, sym)
	}

	// Resolve the explicit or unambiguous manual account context. Never fall
	// back to the sorted first running trader.
	var equity, available float64
	isCross := false
	maxLev := 5
	accountError := ""
	if a.store != nil && strings.TrimSpace(storeUserID) != "" {
		ex, applicable, resolveErr := a.resolveManualTradeExchange(storeUserID, manualTradeArgs{
			ExchangeID: args.ExchangeID, TraderID: args.TraderID,
		})
		switch {
		case resolveErr != nil && len(applicable) > 1:
			accountError = "multiple trading accounts are configured; specify exchange_id"
		case resolveErr != nil && (strings.TrimSpace(args.ExchangeID) != "" || strings.TrimSpace(args.TraderID) != ""):
			accountError = resolveErr.Error()
		case resolveErr == nil && ex != nil:
			adapter, buildErr := a.buildManualTradeAdapter(ex)
			if buildErr != nil {
				accountError = buildErr.Error()
			} else {
				accountKey := ex.AccountKey
				if accountKey == "" {
					accountKey, buildErr = a.verifyManualAccountIdentity(ctx, ex, adapter)
				}
				if buildErr != nil {
					accountError = buildErr.Error()
				} else if snapshot, snapErr := a.readManualAccountSnapshot(ctx, storeUserID, ex, adapter, accountKey); snapErr == nil {
					risk := a.manualRiskProfileForAccount(storeUserID, ex, accountKey)
					equity = snapshot.Balance.Equity
					available = snapshot.Balance.Available
					isCross = risk.IsCrossMargin
					if node := risk.Config.RiskControl; isMajorTradeSymbol(sym) && node.BTCETHMaxLeverage > 0 {
						maxLev = node.BTCETHMaxLeverage
					} else if node.AltcoinMaxLeverage > 0 {
						maxLev = node.AltcoinMaxLeverage
					}
				} else if snapErr != nil {
					accountError = snapErr.Error()
				}
			}
		}
	}
	if args.IsCrossMargin != nil {
		isCross = *args.IsCrossMargin
	}

	plannedNotional := args.NotionalUSD
	if plannedNotional <= 0 && args.Quantity > 0 {
		plannedNotional = args.Quantity * price
	}
	if plannedNotional <= 0 && equity > 0 {
		plannedNotional = equity * 0.10
	}
	if plannedNotional <= 0 {
		plannedNotional = 100
	}

	var blocking, warnings []string
	if accountError != "" {
		blocking = append(blocking, accountError)
	}
	alignedSL := args.StopLoss
	alignedTP := args.TakeProfit
	takerFee := 0.0005
	contractsStr := ""
	effectiveNotional := plannedNotional
	minOrderValue := 0.0

	if detail != nil {
		if detail.InDelisting || (detail.Status != "" && detail.Status != "trading") {
			blocking = append(blocking, fmt.Sprintf("contract %s is not tradable (status=%q in_delisting=%v)", detail.Contract, detail.Status, detail.InDelisting))
		}
		if detail.LeverageMin > 0 && float64(args.Leverage) < detail.LeverageMin {
			blocking = append(blocking, fmt.Sprintf("leverage %dx is below Gate contract min %.0fx", args.Leverage, detail.LeverageMin))
		}
		if detail.LeverageMax > 0 && float64(args.Leverage) > detail.LeverageMax {
			blocking = append(blocking, fmt.Sprintf("leverage %dx exceeds Gate contract max %.0fx", args.Leverage, detail.LeverageMax))
		}
		if detail.TakerFeeRate > 0 {
			takerFee = detail.TakerFeeRate
		}
		if detail.OrderPriceRound > 0 {
			alignedSL = alignAgentDecimalStep(args.StopLoss, detail.OrderPriceRound, side == "long")
			alignedTP = alignAgentDecimalStep(args.TakeProfit, detail.OrderPriceRound, side == "long")
		}
		if detail.QuantoMultiplier > 0 && detail.OrderSizeMin > 0 {
			minOrderValue = price * detail.QuantoMultiplier * detail.OrderSizeMin
			cStr, cNotional, cErr := computeGateContractsExact(detail.QuantoMultiplier, detail.OrderSizeMin, price, plannedNotional)
			if cErr != nil {
				blocking = append(blocking, cErr.Error())
			} else {
				contractsStr = cStr
				effectiveNotional = cNotional
				maxSize := detail.MarketOrderSizeMax
				if maxSize <= 0 {
					maxSize = detail.OrderSizeMax
				}
				if maxSize > 0 {
					if cVal, parseErr := strconv.ParseFloat(contractsStr, 64); parseErr == nil && cVal > maxSize {
						blocking = append(blocking, fmt.Sprintf("contracts %s exceeds Gate market max %.6g", contractsStr, maxSize))
					}
				}
			}
		}
	}

	if args.Leverage > maxLev && equity > 0 {
		warnings = append(warnings, fmt.Sprintf("leverage %dx exceeds trader strategy limit %dx (manual execute_trade enforces strategy cap)", args.Leverage, maxLev))
	}

	// BBO executable-side check matching trader/gate/protected_open.go.
	execPrice := price
	if side == "long" && ticker.LowestAsk > 0 {
		execPrice = ticker.LowestAsk
	} else if side == "short" && ticker.HighestBid > 0 {
		execPrice = ticker.HighestBid
	}

	if side == "long" {
		if alignedSL >= execPrice {
			blocking = append(blocking, fmt.Sprintf("long stop_loss %.6g must be below executable price %.6g", alignedSL, execPrice))
		}
		if alignedTP <= execPrice {
			blocking = append(blocking, fmt.Sprintf("long take_profit %.6g must be above executable price %.6g", alignedTP, execPrice))
		}
	} else {
		if alignedSL <= execPrice {
			blocking = append(blocking, fmt.Sprintf("short stop_loss %.6g must be above executable price %.6g", alignedSL, execPrice))
		}
		if alignedTP >= execPrice {
			blocking = append(blocking, fmt.Sprintf("short take_profit %.6g must be below executable price %.6g", alignedTP, execPrice))
		}
	}

	if effectiveNotional > tradeHardMaxOrderNotionalUSDT {
		blocking = append(blocking, fmt.Sprintf("notional %.2f USDT exceeds hard manual safety cap %.2f USDT", effectiveNotional, tradeHardMaxOrderNotionalUSDT))
	}
	requiresLargeConfirm := effectiveNotional >= tradeLargeOrderNotionalUSDT
	if equity > 0 {
		if effectiveNotional > equity*tradeHardMaxOrderEquityRatio {
			blocking = append(blocking, fmt.Sprintf("notional %.2f USDT exceeds 100%% of equity (%.2f USDT)", effectiveNotional, equity))
		}
		if effectiveNotional >= equity*tradeLargeOrderEquityRatio {
			requiresLargeConfirm = true
		}
	}

	worstEntry := execPrice * (1 + slipRatio)
	if side == "short" {
		worstEntry = execPrice * (1 - slipRatio)
	}
	qty := effectiveNotional / price
	lossAtStop := qty * math.Abs(execPrice-alignedSL)
	worstCaseLoss := 0.0
	if side == "long" && worstEntry > alignedSL {
		worstCaseLoss = qty * (worstEntry - alignedSL)
	} else if side == "short" && alignedSL > worstEntry {
		worstCaseLoss = qty * (alignedSL - worstEntry)
	}
	roundTripFee := effectiveNotional * takerFee * 2
	marginReq := effectiveNotional * (1.01/float64(args.Leverage) + takerFee)
	if available > 0 && marginReq > available {
		warnings = append(warnings, fmt.Sprintf("margin required %.2f USDT exceeds available balance %.2f USDT", marginReq, available))
	}

	// Risk-limit tier MMR / max leverage and live L2 slippage check.
	var riskTier *market.GateRiskLimitTier
	if len(tiers) > 0 && effectiveNotional > 0 {
		if t, okTier := market.RiskLimitTierForNotional(tiers, effectiveNotional); okTier {
			riskTier = &t
			if t.LeverageMax > 0 && float64(args.Leverage) > t.LeverageMax {
				blocking = append(blocking, fmt.Sprintf("leverage %dx exceeds Gate risk-limit tier %d max %.0fx for notional %.2f USDT", args.Leverage, t.Tier, t.LeverageMax, effectiveNotional))
			}
		}
	}
	var liveSpreadBps, estL2SlipBps float64
	if effectiveNotional > 0 {
		obCtx, obCancel := context.WithTimeout(ctx, 2*time.Second)
		ob, obErr := assistantGetOrderBook(obCtx, sym, 20, effectiveNotional)
		obCancel()
		if obErr == nil && ob != nil {
			liveSpreadBps = ob.SpreadBps
			if side == "long" {
				estL2SlipBps = ob.EstBuySlippageBps
			} else {
				estL2SlipBps = ob.EstSellSlipBps
			}
			if liveSpreadBps > 100 {
				blocking = append(blocking, fmt.Sprintf("toxic bid-ask spread %.1f bps (>100 bps); Gate execution guard will reject market open", liveSpreadBps))
			} else if liveSpreadBps > 25 {
				warnings = append(warnings, fmt.Sprintf("wide bid-ask spread %.1f bps", liveSpreadBps))
			}
			if estL2SlipBps > 35 {
				warnings = append(warnings, fmt.Sprintf("high L2 market impact %.1f bps for %.0f USDT", estL2SlipBps, effectiveNotional))
			}
		}
	}

	// Liquidation vs SL safety check (using tiered MMR when available).
	effectiveMMR := 0.0
	if detail != nil && detail.MaintenanceRate > 0 {
		effectiveMMR = detail.MaintenanceRate
	}
	if riskTier != nil && riskTier.MaintenanceRate > effectiveMMR {
		effectiveMMR = riskTier.MaintenanceRate
	}
	estLiqPrice := 0.0
	distToLiqPct := 0.0
	slBeforeLiq := true
	if effectiveMMR > 0 && args.Leverage > 0 {
		buf := 1.0/float64(args.Leverage) - effectiveMMR - takerFee
		if buf > 0 {
			if side == "long" {
				estLiqPrice = worstEntry * (1 - buf)
				if estLiqPrice > 0 && alignedSL <= estLiqPrice {
					slBeforeLiq = false
				}
			} else {
				estLiqPrice = worstEntry * (1 + buf)
				if alignedSL >= estLiqPrice {
					slBeforeLiq = false
				}
			}
			if estLiqPrice > 0 {
				distToLiqPct = math.Abs(execPrice-estLiqPrice) / execPrice * 100
			}
			if !slBeforeLiq {
				msg := fmt.Sprintf("stop_loss %.6g is at/beyond estimated %dx liquidation %.6g (mmr=%.4f)", alignedSL, args.Leverage, estLiqPrice, effectiveMMR)
				if !isCross {
					blocking = append(blocking, "isolated "+msg)
				} else {
					warnings = append(warnings, "cross-margin "+msg)
				}
			}
		}
	}

	recommendedMaxLev := maxLev
	if detail != nil && detail.LeverageMax > 0 && int(detail.LeverageMax) < recommendedMaxLev {
		recommendedMaxLev = int(detail.LeverageMax)
	}
	if riskTier != nil && riskTier.LeverageMax > 0 && int(riskTier.LeverageMax) < recommendedMaxLev {
		recommendedMaxLev = int(riskTier.LeverageMax)
	}
	if !isCross && effectiveMMR > 0 && worstEntry > 0 && alignedSL > 0 {
		slFrac := math.Abs(worstEntry-alignedSL) / worstEntry
		denom := slFrac + effectiveMMR + takerFee + 0.0025
		if denom > 0 {
			if safeIso := int(math.Floor(1.0 / denom)); safeIso >= 1 && safeIso < recommendedMaxLev {
				recommendedMaxLev = safeIso
			}
		}
	}

	if detail != nil && detail.FundingNextApplyMs > 0 {
		remMin := time.Until(time.UnixMilli(detail.FundingNextApplyMs)).Minutes()
		fr := detail.FundingRateIndicative
		if fr == 0 {
			fr = detail.FundingRate
		}
		if remMin > 0 && remMin <= 30 && ((side == "long" && fr > 0.0003) || (side == "short" && fr < -0.0003)) {
			warnings = append(warnings, fmt.Sprintf("imminent funding in %.0fm at %.4f%% against %s", remMin, fr*100, side))
		}
	}
	adlRisk := ""
	if adlState != nil && adlState.State != "" {
		adlRisk = adlState.State
		if adlRisk == "warning" || adlRisk == "adl_risk" {
			warnings = append(warnings, fmt.Sprintf("Gate ADL risk state is %q", adlRisk))
		}
	}

	grossRisk := math.Abs(execPrice - alignedSL)
	grossReward := math.Abs(alignedTP - execPrice)
	grossRR, netRR := 0.0, 0.0
	if grossRisk > 0 {
		grossRR = grossReward / grossRisk
		rewardUSD := effectiveNotional * (grossReward / execPrice)
		riskUSD := effectiveNotional * (grossRisk / execPrice)
		if riskUSD+roundTripFee > 0 {
			netRR = (rewardUSD - roundTripFee) / (riskUSD + roundTripFee)
		}
	}

	resp := map[string]any{
		"symbol":                            sym,
		"side":                              side,
		"margin_mode":                       map[bool]string{true: "cross", false: "isolated"}[isCross],
		"passes_all_gates":                  len(blocking) == 0,
		"blocking_reasons":                  blocking,
		"warnings":                          warnings,
		"current_price":                     price,
		"executable_price":                  execPrice,
		"leverage":                          args.Leverage,
		"recommended_max_leverage":          recommendedMaxLev,
		"contracts":                         contractsStr,
		"quantity":                          roundAgentFloat(qty, 6),
		"effective_notional_usd":            roundAgentFloat(effectiveNotional, 4),
		"min_order_value_usd":               roundAgentFloat(minOrderValue, 4),
		"aligned_stop_loss":                 alignedSL,
		"aligned_take_profit":               alignedTP,
		"sl_distance_pct":                   roundAgentFloat(grossRisk/execPrice*100, 3),
		"tp_distance_pct":                   roundAgentFloat(grossReward/execPrice*100, 3),
		"loss_at_stop_usd":                  roundAgentFloat(lossAtStop, 4),
		"worst_case_slip_loss_usd":          roundAgentFloat(worstCaseLoss, 4),
		"round_trip_fee_usd":                roundAgentFloat(roundTripFee, 4),
		"margin_required_usd":               roundAgentFloat(marginReq, 4),
		"gross_rr":                          roundAgentFloat(grossRR, 2),
		"net_rr":                            roundAgentFloat(netRR, 2),
		"sl_before_liquidation":             slBeforeLiq,
		"requires_large_order_confirmation": requiresLargeConfirm,
	}
	if riskTier != nil {
		resp["risk_limit_tier"] = riskTier.Tier
		resp["effective_mmr"] = effectiveMMR
	}
	if liveSpreadBps > 0 {
		resp["live_spread_bps"] = roundAgentFloat(liveSpreadBps, 2)
		resp["est_l2_slippage_bps"] = roundAgentFloat(estL2SlipBps, 2)
	}
	if estLiqPrice > 0 {
		resp["est_liq_price"] = roundAgentFloat(estLiqPrice, 6)
		resp["dist_to_liq_pct"] = roundAgentFloat(distToLiqPct, 3)
	}
	if adlRisk != "" {
		resp["adl_risk_state"] = adlRisk
	}
	if equity > 0 {
		resp["account_equity_usd"] = roundAgentFloat(equity, 2)
		resp["available_balance_usd"] = roundAgentFloat(available, 2)
	}
	out, _ := json.Marshal(resp)
	return string(out)
}

func (a *Agent) simulateAgentPositionAction(
	ctx context.Context,
	storeUserID, action, sym, positionSide, exchangeID, traderID string,
	stopLoss, takeProfit, trailOffsetPct, trailActivation float64,
	trailPriceType string,
) string {
	trade := &TradeAction{
		Action:                  action,
		Symbol:                  sym,
		StopLoss:                stopLoss,
		TakeProfit:              takeProfit,
		TrailingOffsetPct:       trailOffsetPct,
		TrailingActivationPrice: trailActivation,
		TrailingPriceType:       trailPriceType,
		TraderID:                strings.TrimSpace(traderID),
		PositionSide:            strings.TrimSpace(positionSide),
	}
	ex, _, err := a.resolveManualTradeExchange(storeUserID, manualTradeArgs{
		ExchangeID: strings.TrimSpace(exchangeID), TraderID: strings.TrimSpace(traderID),
	})
	if err != nil {
		out, _ := json.Marshal(map[string]any{"symbol": sym, "action": action, "passes_all_gates": false, "blocking_reasons": []string{err.Error()}})
		return string(out)
	}
	adapter, err := a.buildManualTradeAdapter(ex)
	if err != nil {
		out, _ := json.Marshal(map[string]any{"symbol": sym, "action": action, "passes_all_gates": false, "blocking_reasons": []string{err.Error()}})
		return string(out)
	}
	accountKey := ex.AccountKey
	if accountKey == "" {
		accountKey, err = a.verifyManualAccountIdentity(ctx, ex, adapter)
	}
	if err != nil {
		out, _ := json.Marshal(map[string]any{"symbol": sym, "action": action, "passes_all_gates": false, "blocking_reasons": []string{err.Error()}})
		return string(out)
	}
	snapshot, err := a.readManualAccountSnapshot(ctx, storeUserID, ex, adapter, accountKey)
	if err != nil {
		out, _ := json.Marshal(map[string]any{"symbol": sym, "action": action, "passes_all_gates": false, "blocking_reasons": []string{err.Error()}})
		return string(out)
	}
	risk := a.manualRiskProfileForAccount(storeUserID, ex, accountKey)
	selected := manualSelectedTrader{
		cfg: risk.Config, equity: snapshot.Balance.Equity, available: snapshot.Balance.Available,
		exchange: ex.ExchangeType, cross: risk.IsCrossMargin, riskSource: risk.Source,
	}
	var blocking []string
	if valErr := validateTradeAction(trade, a.resolveStockSymbol(sym), selected, adapter); valErr != nil {
		blocking = append(blocking, valErr.Error())
	}
	resp := map[string]any{
		"symbol":           sym,
		"action":           action,
		"position_side":    trade.PositionSide,
		"current_price":    trade.EstimatedPrice,
		"passes_all_gates": len(blocking) == 0,
		"blocking_reasons": blocking,
	}
	if action == "set_trailing_stop" {
		pt := strings.ToLower(strings.TrimSpace(trailPriceType))
		if pt == "" {
			pt = "mark"
		}
		resp["trailing_offset_pct"] = roundAgentFloat(trailOffsetPct, 2)
		resp["trailing_activation_price"] = trailActivation
		resp["trailing_price_type"] = pt
	}
	out, _ := json.Marshal(resp)
	return string(out)
}

// toolAnalyzeTradeSetup runs a one-call institutional multi-timeframe quant + Gate microstructure +
// Gate MCP intelligence analysis and produces a deterministic actionable trade/watchpoint blueprint.
func (a *Agent) toolAnalyzeTradeSetup(ctx context.Context, argsJSON string) string {
	var args struct {
		Symbol      string   `json:"symbol"`
		Timeframes  []string `json:"timeframes"`
		NotionalUSD float64  `json:"notional_usd"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
	}
	raw := strings.ToUpper(strings.TrimSpace(args.Symbol))
	if raw == "" {
		return `{"error":"symbol is required"}`
	}
	sym := assistantCryptoSymbol(raw)
	coin := gatemcp.NormalizeCoin(strings.TrimSuffix(sym, "USDT"))
	tfs := args.Timeframes
	if len(tfs) == 0 {
		tfs = []string{"5m", "15m", "1h", "4h"}
	}
	if len(tfs) > 4 {
		tfs = tfs[:4]
	}
	notional := args.NotionalUSD
	if notional <= 0 {
		notional = 100
	}

	var (
		mtfData  *market.Data
		mtfErr   error
		btcData  *market.Data
		ob       *market.GateOrderBookSummary
		flow     *market.GateTradeFlowSummary
		idxConst *market.GateIndexConstituentsSummary
		adlState *market.GateADLRiskState
		detail   *market.GateContractDetail
		tiers    []market.GateRiskLimitTier
		intel    *assistantMarketIntel
		wg       sync.WaitGroup
	)
	wg.Add(8)
	go func() {
		defer wg.Done()
		mtfData, mtfErr = assistantGetMultiTFData(sym, tfs, "15m", 60)
	}()
	go func() {
		defer wg.Done()
		if coin != "BTC" {
			btcData, _ = assistantGetMultiTFData("BTCUSDT", []string{"15m", "1h"}, "15m", 20)
		}
	}()
	go func() {
		defer wg.Done()
		c, cancel := context.WithTimeout(ctx, 4*time.Second)
		ob, _ = assistantGetOrderBook(c, sym, 20, notional)
		cancel()
	}()
	go func() {
		defer wg.Done()
		c, cancel := context.WithTimeout(ctx, 4*time.Second)
		flow, _ = assistantGetTradeFlow(c, sym, 100)
		cancel()
	}()
	go func() {
		defer wg.Done()
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		idxConst, _ = assistantGetIndexConstituents(c, sym)
		cancel()
	}()
	go func() {
		defer wg.Done()
		c, cancel := context.WithTimeout(ctx, 3*time.Second)
		adlState, _ = assistantGetADLRisk(c, sym)
		cancel()
	}()
	go func() {
		defer wg.Done()
		c, cancel := context.WithTimeout(ctx, 4*time.Second)
		detail, _ = assistantGetContractDetail(c, sym)
		tiers, _ = assistantGetRiskLimitTiers(c, sym)
		cancel()
	}()
	go func() {
		defer wg.Done()
		c, cancel := context.WithTimeout(ctx, 6*time.Second)
		intel, _ = assistantFetchMarketIntel(c, coin, 0, false)
		cancel()
	}()
	wg.Wait()

	if mtfErr != nil && mtfData == nil {
		return fmt.Sprintf(`{"error":"failed to fetch multi-timeframe Gate data for %s: %s"}`, sym, mtfErr)
	}
	price := 0.0
	if mtfData != nil {
		price = mtfData.CurrentPrice
	}
	if price <= 0 && detail != nil {
		price = detail.LastPrice
	}

	regime := kernel.SummarizeCoinRegimeWithBTC(mtfData, btcData)
	closedAtByTF := make(map[string]string)
	if mtfData != nil {
		for tf, series := range mtfData.TimeframeData {
			if series == nil {
				continue
			}
			if ev := series.ClosedEvidence(); ev.Status == market.ClosedBarStatusClosed && ev.CloseTimeMs > 0 {
				closedAtByTF[strings.ToLower(tf)] = time.UnixMilli(ev.CloseTimeMs).UTC().Format(time.RFC3339)
			}
		}
	}

	// Synthesize deterministic ATR-based trade / watchpoint blueprint.
	var riskWarnings []string
	if detail != nil && (detail.InDelisting || (detail.Status != "" && detail.Status != "trading")) {
		riskWarnings = append(riskWarnings, fmt.Sprintf("contract_not_tradable:%s(in_delisting=%v)", detail.Status, detail.InDelisting))
	}
	if ob != nil && ob.SpreadBps > 25 {
		riskWarnings = append(riskWarnings, fmt.Sprintf("wide_spread:%.1fbps", ob.SpreadBps))
	}
	if adlState != nil && (adlState.State == "warning" || adlState.State == "adl_risk") {
		riskWarnings = append(riskWarnings, "adl_risk:"+adlState.State)
	}
	if intel != nil {
		if intel.MacroContext != nil && intel.MacroContext.HasImminentEvent {
			riskWarnings = append(riskWarnings, "imminent_macro_release")
		}
		for _, n := range intel.OfficialGateNotices {
			if n.Category == "delisting" || n.Category == "maintenance" {
				riskWarnings = append(riskWarnings, fmt.Sprintf("gate_official_%s:%s", n.Category, n.Title))
			}
		}
	}

	bias := "neutral"
	if regime.ConfluenceScore >= 18 {
		bias = "long"
	} else if regime.ConfluenceScore <= -18 {
		bias = "short"
	}
	blueprint := map[string]any{
		"bias":             bias,
		"setup_grade":      regime.SetupGrade,
		"confluence_score": regime.ConfluenceScore,
		"regime":           regime.Regime,
	}
	if price > 0 {
		atrPct := 0.8
		if st15, ok := regime.Timeframes["15m"]; ok && st15.ATRPercent > 0 {
			atrPct = st15.ATRPercent
		} else if st1h, ok := regime.Timeframes["1h"]; ok && st1h.ATRPercent > 0 {
			atrPct = st1h.ATRPercent * 0.6
		}
		slDist := price * math.Max(0.006, math.Min(0.035, (atrPct/100)*1.5))
		tpDist := slDist * 2.2
		tick := 0.0
		if detail != nil {
			tick = detail.OrderPriceRound
		}
		trailPct := math.Max(0.5, math.Min(3.0, atrPct*1.2))
		blueprint["recommended_trailing_offset_pct"] = roundAgentFloat(trailPct, 2)
		if bias == "long" {
			sl := price - slDist
			if regime.NearestSupport > 0 && regime.NearestSupport < price && (price-regime.NearestSupport) <= slDist*1.35 {
				sl = regime.NearestSupport * 0.9985
			}
			tp := price + tpDist
			if tick > 0 {
				sl = alignAgentDecimalStep(sl, tick, true)
				tp = alignAgentDecimalStep(tp, tick, true)
			}
			blueprint["suggested_sl"] = roundAgentFloat(sl, 6)
			blueprint["suggested_tp"] = roundAgentFloat(tp, 6)
			if regime.NearestResist > price {
				blueprint["watch_breakout_above"] = roundAgentFloat(regime.NearestResist, 6)
			}
			if regime.NearestSupport > 0 && regime.NearestSupport < price {
				zoneHi := math.Min(regime.NearestSupport+slDist*0.35, price*0.999)
				if zoneHi > regime.NearestSupport {
					blueprint["watch_pullback_zone"] = []float64{roundAgentFloat(regime.NearestSupport, 6), roundAgentFloat(zoneHi, 6)}
				}
			}
		} else if bias == "short" {
			sl := price + slDist
			if regime.NearestResist > price && (regime.NearestResist-price) <= slDist*1.35 {
				sl = regime.NearestResist * 1.0015
			}
			tp := price - tpDist
			if tick > 0 {
				sl = alignAgentDecimalStep(sl, tick, false)
				tp = alignAgentDecimalStep(tp, tick, false)
			}
			blueprint["suggested_sl"] = roundAgentFloat(sl, 6)
			blueprint["suggested_tp"] = roundAgentFloat(tp, 6)
			if regime.NearestSupport > 0 && regime.NearestSupport < price {
				blueprint["watch_breakdown_below"] = roundAgentFloat(regime.NearestSupport, 6)
			}
			if regime.NearestResist > price {
				zoneLo := math.Max(regime.NearestResist-slDist*0.35, price*1.001)
				if zoneLo < regime.NearestResist {
					blueprint["watch_rally_zone"] = []float64{roundAgentFloat(zoneLo, 6), roundAgentFloat(regime.NearestResist, 6)}
				}
			}
		} else {
			if regime.NearestResist > price {
				blueprint["watch_breakout_above"] = roundAgentFloat(regime.NearestResist, 6)
			}
			if regime.NearestSupport > 0 && regime.NearestSupport < price {
				blueprint["watch_breakdown_below"] = roundAgentFloat(regime.NearestSupport, 6)
			}
		}
	}

	payload := map[string]any{
		"symbol":              sym,
		"current_price":       price,
		"regime":              regime,
		"compact_regime_line": kernel.FormatCompactRegimeLine(regime),
		"closed_at_by_tf":     closedAtByTF,
		"suggested_blueprint": blueprint,
	}
	if len(riskWarnings) > 0 {
		payload["risk_warnings"] = riskWarnings
	}
	if ob != nil {
		payload["order_book"] = ob
	}
	if flow != nil {
		payload["recent_trade_flow"] = flow
	}
	if idxConst != nil {
		payload["index_constituents"] = idxConst
	}
	if adlState != nil && adlState.State != "" {
		payload["adl_risk_state"] = adlState.State
	}
	if detail != nil {
		payload["contract_spec"] = detail
	}
	if len(tiers) > 0 {
		if tier, ok := market.RiskLimitTierForNotional(tiers, notional); ok {
			payload["applicable_risk_tier"] = tier
		}
	}
	if intel != nil {
		payload["market_intelligence"] = intel
	}
	out, _ := json.Marshal(payload)
	return string(out)
}

// assistantBuildMarketReference reuses the same market reference assembler as
// GET /api/market/references/:key and kernel/harness_tools.go.
var assistantBuildMarketReference = func(ctx context.Context, key string) (gate.MarketReference, error) {
	return gate.BuildMarketReference(ctx, key, gate.NewClientReferenceSource(gatemcp.Shared()), time.Now())
}

func (a *Agent) toolGetMarketReference(ctx context.Context, argsJSON string) string {
	var args struct {
		Key string `json:"key"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return marshalToolError("invalid arguments: " + err.Error())
		}
	}
	key := strings.TrimSpace(args.Key)
	if !store.IsValidMarketReference(key) {
		return marshalToolError(fmt.Sprintf("unknown market reference key %q; expected one of: %s", key, strings.Join(store.MarketReferenceKeys, ", ")))
	}
	ref, err := assistantBuildMarketReference(ctx, key)
	if err != nil {
		return marshalToolError("failed to fetch market reference: " + err.Error())
	}
	out, err := json.Marshal(ref)
	if err != nil {
		return marshalToolError("failed to encode market reference: " + err.Error())
	}
	return string(out)
}

func (a *Agent) toolGetMarketIntelligence(ctx context.Context, argsJSON string) string {
	var args struct {
		Symbol          string `json:"symbol"`
		IncludeOverview bool   `json:"include_overview"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
		}
	}
	raw := strings.TrimSpace(args.Symbol)
	if raw == "" {
		raw = "BTC"
	}
	sym := assistantCryptoSymbol(raw)
	coin := gatemcp.NormalizeCoin(strings.TrimSuffix(sym, "USDT"))
	if !gatemcp.ValidCoin(coin) {
		return fmt.Sprintf(`{"error":"invalid coin symbol %q"}`, args.Symbol)
	}

	refPrice := 0.0
	if ticker, err := assistantGetTicker(sym); err == nil && ticker.Last > 0 {
		refPrice = ticker.Last
	}
	intel, err := assistantFetchMarketIntel(ctx, coin, refPrice, args.IncludeOverview)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to fetch Gate market intelligence: %s"}`, err)
	}
	out, _ := json.Marshal(intel)
	return string(out)
}

func (a *Agent) toolManageWatchpoints(storeUserID, argsJSON string) string {
	if a.store == nil {
		return `{"error":"store unavailable"}`
	}
	var args struct {
		Action           string  `json:"action"`
		TraderID         string  `json:"trader_id"`
		TraderName       string  `json:"trader_name"`
		Symbol           string  `json:"symbol"`
		Thesis           string  `json:"thesis"`
		Bias             string  `json:"bias"`
		SetupType        string  `json:"setup_type"`
		WatchAbove       float64 `json:"watch_above"`
		WatchBelow       float64 `json:"watch_below"`
		WatchZoneLow     float64 `json:"watch_zone_low"`
		WatchZoneHigh    float64 `json:"watch_zone_high"`
		ConfirmTimeframe string  `json:"confirm_timeframe"`
		InvalidateAbove  float64 `json:"invalidate_above"`
		InvalidateBelow  float64 `json:"invalidate_below"`
		PlannedEntry     float64 `json:"planned_entry"`
		PlannedSL        float64 `json:"planned_sl"`
		PlannedTP        float64 `json:"planned_tp"`
		PlannedLeverage  int     `json:"planned_leverage"`
		TTLMinutes       int     `json:"ttl_minutes"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
	}
	action := strings.ToLower(strings.TrimSpace(args.Action))
	if action == "" {
		action = "list"
	}

	nowMs := time.Now().UTC().UnixMilli()

	switch action {
	case "list":
		var targets []*store.Trader
		if strings.TrimSpace(args.TraderID) != "" || strings.TrimSpace(args.TraderName) != "" {
			tc, err := a.resolveTraderForTool(storeUserID, args.TraderID, args.TraderName)
			if err != nil {
				return fmt.Sprintf(`{"error":%q}`, err.Error())
			}
			targets = []*store.Trader{tc}
		} else {
			list, err := a.store.Trader().List(storeUserID)
			if err != nil {
				return fmt.Sprintf(`{"error":"failed to list traders: %s"}`, err)
			}
			targets = list
		}
		filterSym := ""
		if strings.TrimSpace(args.Symbol) != "" {
			filterSym = canonical.Symbol(assistantCryptoSymbol(args.Symbol))
		}
		var rows []map[string]any
		for _, tc := range targets {
			mems, err := a.store.TraderMemory().ListActive(tc.ID, nowMs, 20)
			if err != nil {
				continue
			}
			for _, m := range mems {
				if filterSym != "" && canonical.Symbol(m.Symbol) != filterSym {
					continue
				}
				rows = append(rows, map[string]any{
					"id":                m.ID,
					"trader_id":         tc.ID,
					"trader_name":       tc.Name,
					"symbol":            m.Symbol,
					"thesis":            m.Thesis,
					"bias":              m.Bias,
					"setup_type":        m.SetupType,
					"watch_above":       m.WatchAbove,
					"watch_below":       m.WatchBelow,
					"watch_zone_low":    m.WatchZoneLow,
					"watch_zone_high":   m.WatchZoneHigh,
					"confirm_timeframe": m.ConfirmTimeframe,
					"invalidate_above":  m.InvalidateAbove,
					"invalidate_below":  m.InvalidateBelow,
					"planned_entry":     m.PlannedEntry,
					"planned_sl":        m.PlannedSL,
					"planned_tp":        m.PlannedTP,
					"planned_leverage":  m.PlannedLeverage,
					"trigger_count":     m.TriggerCount,
					"expires_at":        time.UnixMilli(m.ExpiresAtMs).UTC().Format(time.RFC3339),
				})
			}
		}
		out, _ := json.Marshal(map[string]any{
			"count":       len(rows),
			"watchpoints": rows,
		})
		return string(out)

	case "upsert":
		tc, err := a.resolveWatchpointTrader(storeUserID, args.TraderID, args.TraderName)
		if err != nil {
			return fmt.Sprintf(`{"error":%q}`, err.Error())
		}
		if strings.TrimSpace(args.Symbol) == "" {
			return `{"error":"symbol is required for upsert"}`
		}
		if strings.TrimSpace(args.Thesis) == "" {
			return `{"error":"thesis is required for upsert"}`
		}
		sym := canonical.Symbol(assistantCryptoSymbol(args.Symbol))
		confirmTF := strings.ToLower(strings.TrimSpace(args.ConfirmTimeframe))
		if confirmTF != "" && !validKlineInterval(confirmTF) {
			return fmt.Sprintf(`{"error":"invalid confirm_timeframe %q"}`, confirmTF)
		}

		watchAbove := args.WatchAbove
		watchBelow := args.WatchBelow
		watchZoneLow := args.WatchZoneLow
		watchZoneHigh := args.WatchZoneHigh
		invAbove := args.InvalidateAbove
		invBelow := args.InvalidateBelow
		var warnings []string

		// Prune already-breached bounds against live Gate price (preserving confirm_timeframe breakouts).
		if ticker, err := assistantGetTicker(sym); err == nil && ticker.Last > 0 {
			live := ticker.Last
			if confirmTF == "" {
				if watchAbove > 0 && live >= watchAbove {
					warnings = append(warnings, fmt.Sprintf("pruned watch_above %.6g (already <= live %.6g)", watchAbove, live))
					watchAbove = 0
				}
				if watchBelow > 0 && live <= watchBelow {
					warnings = append(warnings, fmt.Sprintf("pruned watch_below %.6g (already >= live %.6g)", watchBelow, live))
					watchBelow = 0
				}
			}
			if invAbove > 0 && live >= invAbove {
				warnings = append(warnings, fmt.Sprintf("pruned invalidate_above %.6g (already <= live %.6g)", invAbove, live))
				invAbove = 0
			}
			if invBelow > 0 && live <= invBelow {
				warnings = append(warnings, fmt.Sprintf("pruned invalidate_below %.6g (already >= live %.6g)", invBelow, live))
				invBelow = 0
			}
		}

		ttl := args.TTLMinutes
		if ttl <= 0 {
			ttl = 120
		}
		if ttl > 1440 {
			ttl = 1440
		}

		mem := &store.TraderMemory{
			TraderID:         tc.ID,
			Symbol:           sym,
			Thesis:           strings.TrimSpace(args.Thesis),
			Bias:             strings.ToLower(strings.TrimSpace(args.Bias)),
			SetupType:        strings.ToLower(strings.TrimSpace(args.SetupType)),
			WatchAbove:       watchAbove,
			WatchBelow:       watchBelow,
			WatchZoneLow:     watchZoneLow,
			WatchZoneHigh:    watchZoneHigh,
			ConfirmTimeframe: confirmTF,
			InvalidateAbove:  invAbove,
			InvalidateBelow:  invBelow,
			PlannedEntry:     args.PlannedEntry,
			PlannedSL:        args.PlannedSL,
			PlannedTP:        args.PlannedTP,
			PlannedLeverage:  args.PlannedLeverage,
			ExpiresAtMs:      nowMs + int64(ttl)*60*1000,
			CreatedAtMs:      nowMs,
		}
		if err := a.store.TraderMemory().Upsert(mem); err != nil {
			return fmt.Sprintf(`{"error":"failed to save watchpoint: %s"}`, err)
		}
		resp := map[string]any{
			"status":            "ok",
			"action":            "upsert",
			"trader_id":         tc.ID,
			"trader_name":       tc.Name,
			"memory_id":         mem.ID,
			"symbol":            mem.Symbol,
			"has_watchpoint":    mem.HasWatchpoint(),
			"has_invalidation":  mem.HasInvalidation(),
			"confirm_timeframe": mem.ConfirmTimeframe,
			"expires_at":        time.UnixMilli(mem.ExpiresAtMs).UTC().Format(time.RFC3339),
		}
		if len(warnings) > 0 {
			resp["warnings"] = warnings
		}
		out, _ := json.Marshal(resp)
		return string(out)

	case "invalidate":
		tc, err := a.resolveWatchpointTrader(storeUserID, args.TraderID, args.TraderName)
		if err != nil {
			return fmt.Sprintf(`{"error":%q}`, err.Error())
		}
		if strings.TrimSpace(args.Symbol) == "" {
			return `{"error":"symbol is required for invalidate"}`
		}
		sym := canonical.Symbol(assistantCryptoSymbol(args.Symbol))
		n, err := a.store.TraderMemory().InvalidateSymbol(tc.ID, sym, store.MemoryStatusInvalidated, nowMs)
		if err != nil {
			return fmt.Sprintf(`{"error":"failed to invalidate watchpoint: %s"}`, err)
		}
		out, _ := json.Marshal(map[string]any{
			"status":      "ok",
			"action":      "invalidate",
			"trader_id":   tc.ID,
			"trader_name": tc.Name,
			"symbol":      sym,
			"invalidated": n,
		})
		return string(out)

	default:
		return fmt.Sprintf(`{"error":"invalid action %q (use list, upsert, or invalidate)"}`, action)
	}
}

func (a *Agent) resolveWatchpointTrader(storeUserID, traderID, traderName string) (*store.Trader, error) {
	if strings.TrimSpace(traderID) != "" || strings.TrimSpace(traderName) != "" {
		return a.resolveTraderForTool(storeUserID, traderID, traderName)
	}
	traders, err := a.store.Trader().List(storeUserID)
	if err != nil {
		return nil, fmt.Errorf("failed to list traders: %w", err)
	}
	if len(traders) == 0 {
		return nil, fmt.Errorf("no traders configured for this user")
	}
	if len(traders) == 1 {
		return traders[0], nil
	}
	var running []*store.Trader
	for _, tc := range traders {
		if tc.IsRunning {
			running = append(running, tc)
		}
	}
	if len(running) == 1 {
		return running[0], nil
	}
	names := make([]string, 0, len(traders))
	for _, tc := range traders {
		names = append(names, fmt.Sprintf("%s (%s)", tc.Name, tc.ID))
	}
	return nil, fmt.Errorf("multiple traders exist (%s); specify trader_id or trader_name", strings.Join(names, ", "))
}

func roundAgentFloat(v float64, decimals int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	pow := math.Pow10(decimals)
	return math.Round(v*pow) / pow
}

func alignAgentDecimalStep(value, step float64, up bool) float64 {
	if value <= 0 || step <= 0 || math.IsNaN(value) || math.IsInf(value, 0) || math.IsNaN(step) || math.IsInf(step, 0) {
		return value
	}
	vRat, ok1 := new(big.Rat).SetString(strconv.FormatFloat(value, 'f', -1, 64))
	sRat, ok2 := new(big.Rat).SetString(strconv.FormatFloat(step, 'f', -1, 64))
	if !ok1 || !ok2 || sRat.Sign() <= 0 {
		return value
	}
	q := new(big.Rat).Quo(vRat, sRat)
	quo, rem := new(big.Int).QuoRem(q.Num(), q.Denom(), new(big.Int))
	if up && rem.Sign() > 0 {
		quo.Add(quo, big.NewInt(1))
	}
	aligned := new(big.Rat).Mul(new(big.Rat).SetInt(quo), sRat)
	out, _ := aligned.Float64()
	return out
}

func computeGateContractsExact(quanto, step, price, notional float64) (string, float64, error) {
	quantoStr := strconv.FormatFloat(quanto, 'f', -1, 64)
	stepStr := strconv.FormatFloat(step, 'f', -1, 64)
	mult, ok1 := new(big.Rat).SetString(quantoStr)
	stepRat, ok2 := new(big.Rat).SetString(stepStr)
	priceRat, ok3 := new(big.Rat).SetString(strconv.FormatFloat(price, 'f', -1, 64))
	notionalRat, ok4 := new(big.Rat).SetString(strconv.FormatFloat(notional, 'f', -1, 64))
	if !ok1 || !ok2 || !ok3 || !ok4 || mult.Sign() <= 0 || stepRat.Sign() <= 0 || priceRat.Sign() <= 0 {
		return "", notional, nil
	}
	unitVal := new(big.Rat).Mul(priceRat, mult)
	stepVal := new(big.Rat).Mul(unitVal, stepRat)
	q := new(big.Rat).Quo(notionalRat, stepVal)
	steps := new(big.Int).Quo(q.Num(), q.Denom())
	if steps.Sign() <= 0 {
		minVal, _ := stepVal.Float64()
		return "", 0, fmt.Errorf("notional %.4f USDT is below one Gate contract step (min ~%.4f USDT)", notional, minVal)
	}
	contractsRat := new(big.Rat).Mul(stepRat, new(big.Rat).SetInt(steps))
	effNotional, _ := new(big.Rat).Mul(contractsRat, unitVal).Float64()
	decimals := 0
	if dot := strings.IndexByte(stepStr, '.'); dot >= 0 {
		decimals = len(stepStr) - dot - 1
	}
	return contractsRat.FloatString(decimals), effNotional, nil
}
