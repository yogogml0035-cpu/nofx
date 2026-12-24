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
	"nofx/market"
	"nofx/provider/gatemcp"
	"nofx/store"
)

// assistantFetchMarketIntel is a package-level seam defaulting to official Gate MCP intelligence.
var assistantFetchMarketIntel = defaultAssistantFetchMarketIntel

type assistantMarketIntel struct {
	Coin              string                             `json:"coin"`
	OverallSentiment  *float64                           `json:"overall_sentiment,omitempty"`
	SentimentLabel    string                             `json:"sentiment_label,omitempty"`
	PositiveRatio     float64                            `json:"positive_ratio,omitempty"`
	NegativeRatio     float64                            `json:"negative_ratio,omitempty"`
	CoinNews          []string                           `json:"coin_news_headlines,omitempty"`
	Announcements     []string                           `json:"announcements,omitempty"`
	TechnicalAnalysis *gatemcp.TechnicalAnalysis         `json:"technical_analysis,omitempty"`
	LiquidationMap    *gatemcp.LiquidationHeatmapSummary `json:"liquidation_heatmap,omitempty"`
	MarketOverview    *gatemcp.MarketOverview            `json:"market_overview,omitempty"`
	FearGreed         *gatemcp.FearGreed                 `json:"fear_greed,omitempty"`
	Warnings          []string                           `json:"warnings,omitempty"`
}

func defaultAssistantFetchMarketIntel(ctx context.Context, coin string, refPrice float64, includeOverview bool) (*assistantMarketIntel, error) {
	client := gatemcp.Shared()
	res := &assistantMarketIntel{Coin: coin}

	var (
		sent     *gatemcp.Sentiment
		sentErr  error
		coinNews []gatemcp.NewsItem
		newsErr  error
		anncs    []gatemcp.NewsItem
		ta       *gatemcp.TechnicalAnalysis
		heatmap  *gatemcp.LiquidationHeatmapSummary
		overview *gatemcp.MarketOverview
		fg       *gatemcp.FearGreed
		wg       sync.WaitGroup
	)
	wg.Add(5)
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
		ta, _ = client.TechnicalAnalysis(ctx, coin)
	}()
	go func() {
		defer wg.Done()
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
		adlState  *market.GateADLRiskState
		wg        sync.WaitGroup
	)
	wg.Add(6)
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
		Symbol        string  `json:"symbol"`
		Side          string  `json:"side"`
		Quantity      float64 `json:"quantity"`
		NotionalUSD   float64 `json:"notional_usd"`
		Leverage      int     `json:"leverage"`
		StopLoss      float64 `json:"stop_loss"`
		TakeProfit    float64 `json:"take_profit"`
		IsCrossMargin *bool   `json:"is_cross_margin"`
		SlipRatio     float64 `json:"slip_ratio"`
		TraderID      string  `json:"trader_id"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err)
	}
	raw := strings.ToUpper(strings.TrimSpace(args.Symbol))
	if raw == "" {
		return `{"error":"symbol is required"}`
	}
	sym := assistantCryptoSymbol(raw)
	side := strings.ToLower(strings.TrimSpace(args.Side))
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
		adlState  *market.GateADLRiskState
		wg        sync.WaitGroup
	)
	wg.Add(3)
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

	// Resolve optional trader account context (equity, margin mode, leverage caps).
	var equity, available float64
	isCross := false
	maxLev := 5
	if a.store != nil && strings.TrimSpace(storeUserID) != "" {
		if traders, err := a.store.Trader().List(storeUserID); err == nil {
			var picked *store.Trader
			for _, tc := range traders {
				if strings.TrimSpace(args.TraderID) != "" {
					if tc.ID == strings.TrimSpace(args.TraderID) {
						picked = tc
						break
					}
				} else if picked == nil || (tc.IsRunning && !picked.IsRunning) {
					picked = tc
				}
			}
			if picked != nil {
				isCross = picked.IsCrossMargin
				if a.traderManager != nil {
					if mt, err := a.traderManager.GetTrader(picked.ID); err == nil && mt != nil {
						if info, err := mt.GetAccountInfo(); err == nil {
							equity = toFloat(info["total_equity"])
							available = toFloat(info["available_balance"])
						}
						if cfg := mt.GetStrategyConfig(); cfg != nil {
							if isMajorTradeSymbol(sym) && cfg.RiskControl.BTCETHMaxLeverage > 0 {
								maxLev = cfg.RiskControl.BTCETHMaxLeverage
							} else if cfg.RiskControl.AltcoinMaxLeverage > 0 {
								maxLev = cfg.RiskControl.AltcoinMaxLeverage
							}
						}
					}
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

	// Liquidation vs SL safety check.
	estLiqPrice := 0.0
	distToLiqPct := 0.0
	slBeforeLiq := true
	if detail != nil && detail.MaintenanceRate > 0 && args.Leverage > 0 {
		buf := 1.0/float64(args.Leverage) - detail.MaintenanceRate - takerFee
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
				msg := fmt.Sprintf("stop_loss %.6g is at/beyond estimated %dx liquidation %.6g (mmr=%.4f)", alignedSL, args.Leverage, estLiqPrice, detail.MaintenanceRate)
				if !isCross {
					blocking = append(blocking, "isolated "+msg)
				} else {
					warnings = append(warnings, "cross-margin "+msg)
				}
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
