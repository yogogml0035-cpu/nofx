package market

// On-demand Gate APIv4 public market microstructure endpoints (cached & singleflight via gate_cache.go):
//   - GET /futures/usdt/contracts/{contract} (X-Gate-Size-Decimal: 1)
//   - GET /futures/usdt/order_book?contract=...&limit=...&with_id=true
//   - GET /futures/usdt/trades?contract=...&limit=...
//   - GET /futures/usdt/liq_orders?contract=...&from=...&to=...&limit=... (from-to <= 3600s per Gate APIv4)
//   - GET /futures/usdt/funding_rate?contract=...&limit=...
//   - GET /futures/usdt/premium_index?contract=...&interval=...&limit=...
//   - GET /futures/usdt/risk_limit_tiers?contract=...&limit=...
//   - GET /futures/usdt/adl_risk_states

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// GateContractDetail captures public Gate USDT futures contract specification & trading constraints.
type GateContractDetail struct {
	Contract              string  `json:"contract"`
	Symbol                string  `json:"symbol"`
	Status                string  `json:"status,omitempty"`
	InDelisting           bool    `json:"in_delisting"`
	EnableCircuitBreaker  bool    `json:"enable_circuit_breaker,omitempty"`
	QuantoMultiplier      float64 `json:"quanto_multiplier"`
	OrderPriceRound       float64 `json:"order_price_round"`
	OrderSizeMin          float64 `json:"order_size_min"`
	OrderSizeMax          float64 `json:"order_size_max"`
	MarketOrderSizeMax    float64 `json:"market_order_size_max"`
	EnableDecimal         bool    `json:"enable_decimal"`
	OrderPriceDeviate     float64 `json:"order_price_deviate"`
	MarketOrderSlipRatio  float64 `json:"market_order_slip_ratio"`
	LeverageMin           float64 `json:"leverage_min"`
	LeverageMax           float64 `json:"leverage_max"`
	MaintenanceRate       float64 `json:"maintenance_rate,omitempty"`
	TakerFeeRate          float64 `json:"taker_fee_rate"`
	MakerFeeRate          float64 `json:"maker_fee_rate"`
	MarkPrice             float64 `json:"mark_price"`
	IndexPrice            float64 `json:"index_price"`
	LastPrice             float64 `json:"last_price"`
	FundingRate           float64 `json:"funding_rate"`
	FundingRateIndicative float64 `json:"funding_rate_indicative,omitempty"`
	FundingIntervalSec    int64   `json:"funding_interval_sec,omitempty"`
	FundingNextApplyMs    int64   `json:"funding_next_apply_ms"`
}

type gateContractDetailRaw struct {
	Name                  string      `json:"name"`
	Status                string      `json:"status"`
	InDelisting           bool        `json:"in_delisting"`
	EnableCircuitBreaker  bool        `json:"enable_circuit_breaker"`
	QuantoMultiplier      json.Number `json:"quanto_multiplier"`
	OrderPriceRound       json.Number `json:"order_price_round"`
	OrderSizeMin          json.Number `json:"order_size_min"`
	OrderSizeMax          json.Number `json:"order_size_max"`
	MarketOrderSizeMax    json.Number `json:"market_order_size_max"`
	EnableDecimal         bool        `json:"enable_decimal"`
	OrderPriceDeviate     json.Number `json:"order_price_deviate"`
	MarketOrderSlipRatio  json.Number `json:"market_order_slip_ratio"`
	LeverageMin           json.Number `json:"leverage_min"`
	LeverageMax           json.Number `json:"leverage_max"`
	MaintenanceRate       json.Number `json:"maintenance_rate"`
	TakerFeeRate          json.Number `json:"taker_fee_rate"`
	MakerFeeRate          json.Number `json:"maker_fee_rate"`
	MarkPrice             json.Number `json:"mark_price"`
	IndexPrice            json.Number `json:"index_price"`
	LastPrice             json.Number `json:"last_price"`
	FundingRate           json.Number `json:"funding_rate"`
	FundingRateIndicative json.Number `json:"funding_rate_indicative"`
	FundingInterval       json.Number `json:"funding_interval"`
	FundingNextApply      json.Number `json:"funding_next_apply"`
}

// GetGateContractDetail fetches and caches public Gate contract spec for sizing, tick, fees, and tradability checks.
func GetGateContractDetail(symbol string) (*GateContractDetail, error) {
	return GetGateContractDetailContext(context.Background(), symbol)
}

// GetGateContractDetailContext is the context-bounded variant of GetGateContractDetail.
func GetGateContractDetailContext(ctx context.Context, symbol string) (*GateContractDetail, error) {
	if strings.TrimSpace(symbol) == "" {
		return nil, fmt.Errorf("gate contract detail symbol is empty")
	}
	contract := toGateContractSymbol(symbol)
	cached, err := gateCached("contract_detail|"+contract, 60*time.Second, func() (any, error) {
		return fetchGateContractDetail(ctx, contract)
	})
	if err != nil {
		return nil, err
	}
	val := cached.(GateContractDetail)
	return &val, nil
}

func fetchGateContractDetail(ctx context.Context, contract string) (GateContractDetail, error) {
	var raw gateContractDetailRaw
	url := fmt.Sprintf("%s/futures/usdt/contracts/%s", gateFuturesBaseURL, contract)
	if err := getGateJSONContext(ctx, url, &raw); err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	mult, err := gatePositive("quanto_multiplier", raw.QuantoMultiplier)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	tick, err := gatePositive("order_price_round", raw.OrderPriceRound)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	sizeMin, err := gatePositive("order_size_min", raw.OrderSizeMin)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	// Optional numeric fields fail closed when non-empty and malformed (BACKEND_QUALITY_GUIDELINES).
	sizeMax, err := gateOptionalNumber("order_size_max", raw.OrderSizeMax)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	mktMax, err := gateOptionalNumber("market_order_size_max", raw.MarketOrderSizeMax)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	deviate, err := gateOptionalNumber("order_price_deviate", raw.OrderPriceDeviate)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	slipRatio, err := gateOptionalNumber("market_order_slip_ratio", raw.MarketOrderSlipRatio)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	levMin, err := gateOptionalNumber("leverage_min", raw.LeverageMin)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	levMax, err := gateOptionalNumber("leverage_max", raw.LeverageMax)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	maintRate, err := gateOptionalNumber("maintenance_rate", raw.MaintenanceRate)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	takerFee, err := gateOptionalNumber("taker_fee_rate", raw.TakerFeeRate)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	makerFee, err := gateOptionalNumber("maker_fee_rate", raw.MakerFeeRate)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	mark, err := gateOptionalNumber("mark_price", raw.MarkPrice)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	index, err := gateOptionalNumber("index_price", raw.IndexPrice)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	last, err := gateOptionalNumber("last_price", raw.LastPrice)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	funding, err := gateOptionalNumber("funding_rate", raw.FundingRate)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	fundingIndic, err := gateOptionalNumber("funding_rate_indicative", raw.FundingRateIndicative)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	fundingInterval, err := gateOptionalNumber("funding_interval", raw.FundingInterval)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}
	nextFunding, err := gateOptionalNumber("funding_next_apply", raw.FundingNextApply)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}

	name := raw.Name
	if name == "" {
		name = contract
	}
	return GateContractDetail{
		Contract:              name,
		Symbol:                Normalize(name),
		Status:                raw.Status,
		InDelisting:           raw.InDelisting,
		EnableCircuitBreaker:  raw.EnableCircuitBreaker,
		QuantoMultiplier:      mult,
		OrderPriceRound:       tick,
		OrderSizeMin:          sizeMin,
		OrderSizeMax:          sizeMax,
		MarketOrderSizeMax:    mktMax,
		EnableDecimal:         raw.EnableDecimal,
		OrderPriceDeviate:     deviate,
		MarketOrderSlipRatio:  slipRatio,
		LeverageMin:           levMin,
		LeverageMax:           levMax,
		MaintenanceRate:       maintRate,
		TakerFeeRate:          takerFee,
		MakerFeeRate:          makerFee,
		MarkPrice:             mark,
		IndexPrice:            index,
		LastPrice:             last,
		FundingRate:           funding,
		FundingRateIndicative: fundingIndic,
		FundingIntervalSec:    int64(fundingInterval),
		FundingNextApplyMs:    int64(nextFunding) * 1000,
	}, nil
}

// OrderBookWall represents a concentrated resting liquidity level on the Gate L2 book.
type OrderBookWall struct {
	Price       float64 `json:"price"`
	NotionalUSD float64 `json:"notional_usd"`
	DistBps     float64 `json:"dist_bps"`
}

// GateOrderBookSummary is a compact microstructure summary of Gate's L2 order book.
type GateOrderBookSummary struct {
	Contract          string          `json:"contract"`
	BookID            int64           `json:"book_id,omitempty"`
	Levels            int             `json:"levels"`
	BestBid           float64         `json:"best_bid"`
	BestAsk           float64         `json:"best_ask"`
	MidPrice          float64         `json:"mid_price"`
	SpreadBps         float64         `json:"spread_bps"`
	BidDepthTop5USD   float64         `json:"bid_depth_top5_usd"`
	AskDepthTop5USD   float64         `json:"ask_depth_top5_usd"`
	BidDepthTotalUSD  float64         `json:"bid_depth_total_usd"`
	AskDepthTotalUSD  float64         `json:"ask_depth_total_usd"`
	ImbalanceTop5     float64         `json:"imbalance_top5"`  // [-1, +1]: +1 = bid-heavy
	ImbalanceTotal    float64         `json:"imbalance_total"` // [-1, +1]: +1 = bid-heavy
	TopBidWalls       []OrderBookWall `json:"top_bid_walls,omitempty"`
	TopAskWalls       []OrderBookWall `json:"top_ask_walls,omitempty"`
	EstBuySlippageBps float64         `json:"est_buy_slippage_bps,omitempty"`
	EstSellSlipBps    float64         `json:"est_sell_slippage_bps,omitempty"`
	BuyBookExhausted  bool            `json:"buy_book_exhausted,omitempty"`
	SellBookExhausted bool            `json:"sell_book_exhausted,omitempty"`
	BuyUnfilledUSD    float64         `json:"buy_unfilled_usd,omitempty"`
	SellUnfilledUSD   float64         `json:"sell_unfilled_usd,omitempty"`
}

type gateOrderBookLevelRaw struct {
	P json.Number `json:"p"`
	S json.Number `json:"s"`
}

type gateOrderBookRaw struct {
	ID   int64                   `json:"id"`
	Asks []gateOrderBookLevelRaw `json:"asks"`
	Bids []gateOrderBookLevelRaw `json:"bids"`
}

type parsedBookLevel struct {
	price       float64
	notionalUSD float64
}

// GetGateOrderBookSummary fetches Gate L2 depth (cached 3s) and computes spread, imbalance,
// top resting liquidity walls, and estimated market-order slippage for notionalUSD.
func GetGateOrderBookSummary(symbol string, limit int, notionalUSD float64) (*GateOrderBookSummary, error) {
	return GetGateOrderBookSummaryContext(context.Background(), symbol, limit, notionalUSD)
}

// GetGateOrderBookSummaryContext is the context-bounded variant of GetGateOrderBookSummary.
// Fails closed if contract quanto_multiplier cannot be read (never defaults to 1.0).
func GetGateOrderBookSummaryContext(ctx context.Context, symbol string, limit int, notionalUSD float64) (*GateOrderBookSummary, error) {
	if strings.TrimSpace(symbol) == "" {
		return nil, fmt.Errorf("gate order book symbol is empty")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	contract := toGateContractSymbol(symbol)

	// Fail closed: without true quanto_multiplier, BTC USD depth would be distorted 10,000x.
	detail, err := GetGateContractDetailContext(ctx, contract)
	if err != nil || detail == nil || detail.QuantoMultiplier <= 0 {
		return nil, fmt.Errorf("gate order_book %s: contract multiplier unavailable: %w", contract, err)
	}
	multiplier := detail.QuantoMultiplier

	key := fmt.Sprintf("orderbook|%s|%d", contract, limit)
	cached, err := gateCached(key, 3*time.Second, func() (any, error) {
		var raw gateOrderBookRaw
		url := fmt.Sprintf("%s/futures/usdt/order_book?contract=%s&limit=%d&with_id=true",
			gateFuturesBaseURL, contract, limit)
		if err := getGateJSONContext(ctx, url, &raw); err != nil {
			return nil, fmt.Errorf("gate order_book %s: %w", contract, err)
		}
		if len(raw.Bids) == 0 || len(raw.Asks) == 0 {
			return nil, fmt.Errorf("gate order_book %s returned empty bids or asks", contract)
		}
		return raw, nil
	})
	if err != nil {
		return nil, err
	}
	raw := cached.(gateOrderBookRaw)
	return summarizeGateOrderBook(contract, raw, multiplier, notionalUSD)
}

func summarizeGateOrderBook(contract string, raw gateOrderBookRaw, multiplier, notionalUSD float64) (*GateOrderBookSummary, error) {
	parseSide := func(levels []gateOrderBookLevelRaw) []parsedBookLevel {
		out := make([]parsedBookLevel, 0, len(levels))
		for _, lv := range levels {
			p, errP := gatePositive("p", lv.P)
			s, errS := gateNonNegative("s", lv.S)
			if errP != nil || errS != nil || s <= 0 {
				continue
			}
			out = append(out, parsedBookLevel{
				price:       p,
				notionalUSD: s * multiplier * p,
			})
		}
		return out
	}

	bids := parseSide(raw.Bids)
	asks := parseSide(raw.Asks)
	if len(bids) == 0 || len(asks) == 0 {
		return nil, fmt.Errorf("gate order_book %s has no valid bid/ask levels", contract)
	}
	// Guarantee canonical sort: bids descending, asks ascending.
	sort.Slice(bids, func(i, j int) bool { return bids[i].price > bids[j].price })
	sort.Slice(asks, func(i, j int) bool { return asks[i].price < asks[j].price })

	bestBid := bids[0].price
	bestAsk := asks[0].price
	mid := (bestBid + bestAsk) / 2
	if mid <= 0 {
		return nil, fmt.Errorf("gate order_book %s has invalid mid price", contract)
	}
	spreadBps := (bestAsk - bestBid) / mid * 10000

	var bidTop5, askTop5, bidTotal, askTotal float64
	for i, b := range bids {
		bidTotal += b.notionalUSD
		if i < 5 {
			bidTop5 += b.notionalUSD
		}
	}
	for i, a := range asks {
		askTotal += a.notionalUSD
		if i < 5 {
			askTop5 += a.notionalUSD
		}
	}

	imbalance := func(b, a float64) float64 {
		if b+a <= 0 {
			return 0
		}
		return (b - a) / (b + a)
	}

	topWalls := func(levels []parsedBookLevel, limit int) []OrderBookWall {
		ranked := make([]parsedBookLevel, len(levels))
		copy(ranked, levels)
		sort.Slice(ranked, func(i, j int) bool { return ranked[i].notionalUSD > ranked[j].notionalUSD })
		if len(ranked) > limit {
			ranked = ranked[:limit]
		}
		walls := make([]OrderBookWall, 0, len(ranked))
		for _, lv := range ranked {
			walls = append(walls, OrderBookWall{
				Price:       lv.price,
				NotionalUSD: math.Round(lv.notionalUSD*100) / 100,
				DistBps:     math.Round((lv.price-mid)/mid*10000*10) / 10,
			})
		}
		return walls
	}

	// True base-quantity VWAP = total USD spent / total base qty bought (harmonic mean of level prices).
	estimateSlipBps := func(levels []parsedBookLevel, isBuy bool, targetUSD float64) (slipBps float64, exhausted bool, unfilledUSD float64) {
		if targetUSD <= 0 {
			return 0, false, 0
		}
		remaining := targetUSD
		var filledUSD, filledBaseQty float64
		for _, lv := range levels {
			take := lv.notionalUSD
			if take > remaining {
				take = remaining
			}
			filledUSD += take
			filledBaseQty += take / lv.price
			remaining -= take
			if remaining <= 1e-9 {
				remaining = 0
				break
			}
		}
		if filledUSD <= 0 || filledBaseQty <= 0 {
			return 0, true, math.Round(targetUSD*100) / 100
		}
		vwap := filledUSD / filledBaseQty
		if isBuy {
			slipBps = math.Round((vwap-mid)/mid*10000*100) / 100
		} else {
			slipBps = math.Round((mid-vwap)/mid*10000*100) / 100
		}
		if remaining > 0 {
			return slipBps, true, math.Round(remaining*100) / 100
		}
		return slipBps, false, 0
	}

	buySlip, buyExh, buyUnfilled := estimateSlipBps(asks, true, notionalUSD)
	sellSlip, sellExh, sellUnfilled := estimateSlipBps(bids, false, notionalUSD)

	levelsCount := len(bids)
	if len(asks) < levelsCount {
		levelsCount = len(asks)
	}
	return &GateOrderBookSummary{
		Contract:          contract,
		BookID:            raw.ID,
		Levels:            levelsCount,
		BestBid:           bestBid,
		BestAsk:           bestAsk,
		MidPrice:          mid,
		SpreadBps:         math.Round(spreadBps*100) / 100,
		BidDepthTop5USD:   math.Round(bidTop5*100) / 100,
		AskDepthTop5USD:   math.Round(askTop5*100) / 100,
		BidDepthTotalUSD:  math.Round(bidTotal*100) / 100,
		AskDepthTotalUSD:  math.Round(askTotal*100) / 100,
		ImbalanceTop5:     math.Round(imbalance(bidTop5, askTop5)*1000) / 1000,
		ImbalanceTotal:    math.Round(imbalance(bidTotal, askTotal)*1000) / 1000,
		TopBidWalls:       topWalls(bids, 3),
		TopAskWalls:       topWalls(asks, 3),
		EstBuySlippageBps: buySlip,
		EstSellSlipBps:    sellSlip,
		BuyBookExhausted:  buyExh,
		SellBookExhausted: sellExh,
		BuyUnfilledUSD:    buyUnfilled,
		SellUnfilledUSD:   sellUnfilled,
	}, nil
}

// GateLiquidationSummary aggregates recent forced liquidations from GET /futures/usdt/liq_orders
// (obeying Gate APIv4's max 3600s from-to window).
type GateLiquidationSummary struct {
	Contract       string  `json:"contract"`
	WindowSeconds  int64   `json:"window_seconds"`
	Count          int     `json:"count"`
	LongLiqCount   int     `json:"long_liq_count"`
	ShortLiqCount  int     `json:"short_liq_count"`
	LongLiqUSD     float64 `json:"long_liq_usd"`
	ShortLiqUSD    float64 `json:"short_liq_usd"`
	MaxSingleUSD   float64 `json:"max_single_usd"`
	DominantSide   string  `json:"dominant_side"` // longs_liquidated | shorts_liquidated | balanced | none
	LatestLiqPrice float64 `json:"latest_liq_price,omitempty"`
}

type gateLiqOrderRaw struct {
	Time      int64       `json:"time"`
	Contract  string      `json:"contract"`
	Size      json.Number `json:"size"`
	OrderSize json.Number `json:"order_size"`
	FillPrice json.Number `json:"fill_price"`
}

// GetGateRecentLiquidations fetches forced liquidations over the last 3600s (cached 10s).
func GetGateRecentLiquidations(symbol string, limit int) (*GateLiquidationSummary, error) {
	return GetGateRecentLiquidationsContext(context.Background(), symbol, limit)
}

// GetGateRecentLiquidationsContext is the context-bounded variant of GetGateRecentLiquidations.
// Fails closed if contract quanto_multiplier cannot be read.
func GetGateRecentLiquidationsContext(ctx context.Context, symbol string, limit int) (*GateLiquidationSummary, error) {
	if strings.TrimSpace(symbol) == "" {
		return nil, fmt.Errorf("gate liq_orders symbol is empty")
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	contract := toGateContractSymbol(symbol)

	detail, err := GetGateContractDetailContext(ctx, contract)
	if err != nil || detail == nil || detail.QuantoMultiplier <= 0 {
		return nil, fmt.Errorf("gate liq_orders %s: contract multiplier unavailable: %w", contract, err)
	}
	multiplier := detail.QuantoMultiplier

	key := fmt.Sprintf("liq_orders|%s|%d", contract, limit)
	cached, err := gateCached(key, 10*time.Second, func() (any, error) {
		nowSec := gateNow().UTC().Unix()
		fromSec := nowSec - 3600 // Gate APIv4 enforces to - from <= 3600s
		url := fmt.Sprintf("%s/futures/usdt/liq_orders?contract=%s&from=%d&to=%d&limit=%d",
			gateFuturesBaseURL, contract, fromSec, nowSec, limit)
		var rows []gateLiqOrderRaw
		if err := getGateJSONContext(ctx, url, &rows); err != nil {
			return nil, fmt.Errorf("gate liq_orders %s: %w", contract, err)
		}
		return rows, nil
	})
	if err != nil {
		return nil, err
	}
	rows := cached.([]gateLiqOrderRaw)
	sum := &GateLiquidationSummary{
		Contract:      contract,
		WindowSeconds: 3600,
		Count:         len(rows),
		DominantSide:  "none",
	}
	var latestTime int64
	for _, r := range rows {
		sz, errS := gateNumber("size", r.Size)
		px, errP := gatePositive("fill_price", r.FillPrice)
		if errS != nil || errP != nil || sz == 0 {
			continue
		}
		usd := math.Abs(sz) * multiplier * px
		if usd > sum.MaxSingleUSD {
			sum.MaxSingleUSD = usd
		}
		// In Gate liq_orders, positive size = liquidated long position (order_size < 0 sell);
		// negative size = liquidated short position (order_size > 0 buy).
		if sz > 0 {
			sum.LongLiqCount++
			sum.LongLiqUSD += usd
		} else {
			sum.ShortLiqCount++
			sum.ShortLiqUSD += usd
		}
		if r.Time >= latestTime {
			latestTime = r.Time
			sum.LatestLiqPrice = px
		}
	}
	sum.LongLiqUSD = math.Round(sum.LongLiqUSD*100) / 100
	sum.ShortLiqUSD = math.Round(sum.ShortLiqUSD*100) / 100
	sum.MaxSingleUSD = math.Round(sum.MaxSingleUSD*100) / 100
	switch {
	case sum.LongLiqUSD == 0 && sum.ShortLiqUSD == 0:
		sum.DominantSide = "none"
	case sum.LongLiqUSD > sum.ShortLiqUSD*1.5:
		sum.DominantSide = "longs_liquidated"
	case sum.ShortLiqUSD > sum.LongLiqUSD*1.5:
		sum.DominantSide = "shorts_liquidated"
	default:
		sum.DominantSide = "balanced"
	}
	return sum, nil
}

// GateFundingPoint is a single historical funding rate sample from GET /futures/usdt/funding_rate.
type GateFundingPoint struct {
	TimeSec int64   `json:"t"`
	Rate    float64 `json:"r"`
}

type gateFundingRaw struct {
	T int64       `json:"t"`
	R json.Number `json:"r"`
}

// GetGateFundingHistory fetches recent settled funding rates (cached 30s).
func GetGateFundingHistory(symbol string, limit int) ([]GateFundingPoint, error) {
	return GetGateFundingHistoryContext(context.Background(), symbol, limit)
}

// GetGateFundingHistoryContext is the context-bounded variant of GetGateFundingHistory.
func GetGateFundingHistoryContext(ctx context.Context, symbol string, limit int) ([]GateFundingPoint, error) {
	if strings.TrimSpace(symbol) == "" {
		return nil, fmt.Errorf("gate funding_rate symbol is empty")
	}
	if limit <= 0 {
		limit = 8
	}
	if limit > 30 {
		limit = 30
	}
	contract := toGateContractSymbol(symbol)
	key := fmt.Sprintf("funding_hist|%s|%d", contract, limit)
	cached, err := gateCached(key, 30*time.Second, func() (any, error) {
		url := fmt.Sprintf("%s/futures/usdt/funding_rate?contract=%s&limit=%d",
			gateFuturesBaseURL, contract, limit)
		var rows []gateFundingRaw
		if err := getGateJSONContext(ctx, url, &rows); err != nil {
			return nil, fmt.Errorf("gate funding_rate %s: %w", contract, err)
		}
		out := make([]GateFundingPoint, 0, len(rows))
		for _, r := range rows {
			rate, err := gateNumber("r", r.R)
			if err != nil {
				continue
			}
			out = append(out, GateFundingPoint{TimeSec: r.T, Rate: rate})
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	src := cached.([]GateFundingPoint)
	out := make([]GateFundingPoint, len(src))
	copy(out, src)
	return out, nil
}

// GateTradeFlowSummary aggregates live aggressive taker buy vs sell flow (CVD)
// from GET /futures/usdt/trades. Positive size = buyer-initiated lift; negative = seller-initiated hit.
type GateTradeFlowSummary struct {
	Contract       string  `json:"contract"`
	TradeCount     int     `json:"trade_count"`
	WindowSeconds  float64 `json:"window_seconds"`
	BuyVolumeUSD   float64 `json:"buy_volume_usd"`
	SellVolumeUSD  float64 `json:"sell_volume_usd"`
	NetDeltaUSD    float64 `json:"net_delta_usd"`
	BuySellRatio   float64 `json:"buy_sell_ratio,omitempty"`
	LargeBuyCount  int     `json:"large_buy_count,omitempty"`
	LargeSellCount int     `json:"large_sell_count,omitempty"`
	LargeBuyUSD    float64 `json:"large_buy_usd,omitempty"`
	LargeSellUSD   float64 `json:"large_sell_usd,omitempty"`
	VWAPBuy        float64 `json:"vwap_buy,omitempty"`
	VWAPSell       float64 `json:"vwap_sell,omitempty"`
	FlowSignal     string  `json:"flow_signal"` // aggressive_buying | aggressive_selling | balanced
}

type gatePublicTradeRaw struct {
	ID           int64       `json:"id"`
	CreateTime   json.Number `json:"create_time"`
	CreateTimeMs json.Number `json:"create_time_ms"`
	Contract     string      `json:"contract"`
	Size         json.Number `json:"size"`
	Price        json.Number `json:"price"`
}

// GetGateRecentTradeFlowContext fetches recent Gate futures trades (cached 3s) and computes
// real-time aggressive orderflow CVD, buy/sell imbalance, VWAP, and large-print tracking.
func GetGateRecentTradeFlowContext(ctx context.Context, symbol string, limit int) (*GateTradeFlowSummary, error) {
	if strings.TrimSpace(symbol) == "" {
		return nil, fmt.Errorf("gate trades symbol is empty")
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 200 {
		limit = 200
	}
	contract := toGateContractSymbol(symbol)
	detail, err := GetGateContractDetailContext(ctx, contract)
	if err != nil || detail == nil || detail.QuantoMultiplier <= 0 {
		return nil, fmt.Errorf("gate trades %s: contract multiplier unavailable: %w", contract, err)
	}
	multiplier := detail.QuantoMultiplier

	key := fmt.Sprintf("trades_flow|%s|%d", contract, limit)
	cached, err := gateCached(key, 3*time.Second, func() (any, error) {
		url := fmt.Sprintf("%s/futures/usdt/trades?contract=%s&limit=%d", gateFuturesBaseURL, contract, limit)
		var rows []gatePublicTradeRaw
		if err := getGateJSONContext(ctx, url, &rows); err != nil {
			return nil, fmt.Errorf("gate trades %s: %w", contract, err)
		}
		if len(rows) == 0 {
			return nil, fmt.Errorf("gate trades %s returned empty list", contract)
		}
		return rows, nil
	})
	if err != nil {
		return nil, err
	}
	rows := cached.([]gatePublicTradeRaw)
	sum := &GateTradeFlowSummary{
		Contract:   contract,
		FlowSignal: "balanced",
	}
	var (
		minTs, maxTs      float64
		buyBase, sellBase float64
		usdList           = make([]float64, 0, len(rows))
		parsed            = make([]struct {
			isBuy bool
			usd   float64
		}, 0, len(rows))
	)
	for _, r := range rows {
		sz, errS := gateNumber("size", r.Size)
		px, errP := gatePositive("price", r.Price)
		if errS != nil || errP != nil || sz == 0 {
			continue
		}
		ts, errT := gateOptionalNumber("create_time_ms", r.CreateTimeMs)
		if errT != nil || ts <= 0 {
			ts, _ = gateOptionalNumber("create_time", r.CreateTime)
		}
		if ts > 0 {
			if minTs == 0 || ts < minTs {
				minTs = ts
			}
			if ts > maxTs {
				maxTs = ts
			}
		}
		baseQty := math.Abs(sz) * multiplier
		usd := baseQty * px
		sum.TradeCount++
		usdList = append(usdList, usd)
		if sz > 0 {
			sum.BuyVolumeUSD += usd
			buyBase += baseQty
			parsed = append(parsed, struct {
				isBuy bool
				usd   float64
			}{true, usd})
		} else {
			sum.SellVolumeUSD += usd
			sellBase += baseQty
			parsed = append(parsed, struct {
				isBuy bool
				usd   float64
			}{false, usd})
		}
	}
	if sum.TradeCount == 0 {
		return nil, fmt.Errorf("gate trades %s had no parseable trades", contract)
	}
	// Large print threshold: max($10k, 3x mean trade size)
	avgTrade := (sum.BuyVolumeUSD + sum.SellVolumeUSD) / float64(sum.TradeCount)
	largeThresh := math.Max(10_000, avgTrade*3)
	for _, p := range parsed {
		if p.usd >= largeThresh {
			if p.isBuy {
				sum.LargeBuyCount++
				sum.LargeBuyUSD += p.usd
			} else {
				sum.LargeSellCount++
				sum.LargeSellUSD += p.usd
			}
		}
	}
	_ = usdList
	if maxTs > minTs {
		diff := maxTs - minTs
		if maxTs > 1e12 {
			diff /= 1000.0
		}
		sum.WindowSeconds = math.Round(diff*10) / 10
	}
	sum.NetDeltaUSD = math.Round((sum.BuyVolumeUSD-sum.SellVolumeUSD)*100) / 100
	if sum.SellVolumeUSD > 0 {
		sum.BuySellRatio = math.Round((sum.BuyVolumeUSD/sum.SellVolumeUSD)*1000) / 1000
	} else if sum.BuyVolumeUSD > 0 {
		sum.BuySellRatio = 99
	}
	if buyBase > 0 {
		sum.VWAPBuy = math.Round((sum.BuyVolumeUSD/buyBase)*1e6) / 1e6
	}
	if sellBase > 0 {
		sum.VWAPSell = math.Round((sum.SellVolumeUSD/sellBase)*1e6) / 1e6
	}
	sum.BuyVolumeUSD = math.Round(sum.BuyVolumeUSD*100) / 100
	sum.SellVolumeUSD = math.Round(sum.SellVolumeUSD*100) / 100
	sum.LargeBuyUSD = math.Round(sum.LargeBuyUSD*100) / 100
	sum.LargeSellUSD = math.Round(sum.LargeSellUSD*100) / 100
	total := sum.BuyVolumeUSD + sum.SellVolumeUSD
	if total > 0 {
		imb := (sum.BuyVolumeUSD - sum.SellVolumeUSD) / total
		switch {
		case imb >= 0.22:
			sum.FlowSignal = "aggressive_buying"
		case imb <= -0.22:
			sum.FlowSignal = "aggressive_selling"
		default:
			sum.FlowSignal = "balanced"
		}
	}
	return sum, nil
}

// GatePremiumIndexSummary summarizes recent futures-vs-index premium basis from GET /futures/usdt/premium_index.
type GatePremiumIndexSummary struct {
	Contract       string  `json:"contract"`
	Interval       string  `json:"interval"`
	Samples        int     `json:"samples"`
	LatestBasisBps float64 `json:"latest_basis_bps"`
	MeanBasisBps   float64 `json:"mean_basis_bps"`
	BasisTrend     string  `json:"basis_trend"` // premium_expanding | discount_deepening | neutral
}

type gatePremiumCandleRaw struct {
	T int64       `json:"t"`
	O json.Number `json:"o"`
	H json.Number `json:"h"`
	L json.Number `json:"l"`
	C json.Number `json:"c"`
}

// GetGatePremiumIndexContext fetches recent premium index bars (cached 15s) to quantify futures basis regime.
func GetGatePremiumIndexContext(ctx context.Context, symbol, interval string, limit int) (*GatePremiumIndexSummary, error) {
	if strings.TrimSpace(symbol) == "" {
		return nil, fmt.Errorf("gate premium_index symbol is empty")
	}
	if strings.TrimSpace(interval) == "" {
		interval = "5m"
	}
	if limit <= 0 {
		limit = 12
	}
	if limit > 100 {
		limit = 100
	}
	contract := toGateContractSymbol(symbol)
	key := fmt.Sprintf("premium_idx|%s|%s|%d", contract, interval, limit)
	cached, err := gateCached(key, 15*time.Second, func() (any, error) {
		url := fmt.Sprintf("%s/futures/usdt/premium_index?contract=%s&interval=%s&limit=%d",
			gateFuturesBaseURL, contract, interval, limit)
		var rows []gatePremiumCandleRaw
		if err := getGateJSONContext(ctx, url, &rows); err != nil {
			return nil, fmt.Errorf("gate premium_index %s: %w", contract, err)
		}
		if len(rows) == 0 {
			return nil, fmt.Errorf("gate premium_index %s returned empty", contract)
		}
		var vals []float64
		for _, r := range rows {
			c, err := gateNumber("c", r.C)
			if err != nil {
				continue
			}
			vals = append(vals, c*10000) // ratio -> bps
		}
		if len(vals) == 0 {
			return nil, fmt.Errorf("gate premium_index %s had no valid bars", contract)
		}
		var sum float64
		for _, v := range vals {
			sum += v
		}
		mean := sum / float64(len(vals))
		latest := vals[len(vals)-1]
		trend := "neutral"
		if latest > mean+1.5 && latest > 0 {
			trend = "premium_expanding"
		} else if latest < mean-1.5 && latest < 0 {
			trend = "discount_deepening"
		}
		return GatePremiumIndexSummary{
			Contract:       contract,
			Interval:       interval,
			Samples:        len(vals),
			LatestBasisBps: math.Round(latest*100) / 100,
			MeanBasisBps:   math.Round(mean*100) / 100,
			BasisTrend:     trend,
		}, nil
	})
	if err != nil {
		return nil, err
	}
	val := cached.(GatePremiumIndexSummary)
	return &val, nil
}

// GateADLRiskState captures Gate's official ADL risk status for a contract (normal | warning | adl_risk).
type GateADLRiskState struct {
	Contract       string `json:"contract"`
	State          string `json:"state"`
	CalculatedAtMs int64  `json:"calculated_at_ms,omitempty"`
}

type gateADLRiskStatesRaw struct {
	Settle string `json:"settle"`
	States map[string]struct {
		State          string `json:"state"`
		CalculatedAtMs int64  `json:"calculated_at_ms"`
	} `json:"states"`
}

// GetGateADLRiskStateContext reads Gate's single-endpoint ADL risk table (cached 30s across all contracts).
func GetGateADLRiskStateContext(ctx context.Context, symbol string) (*GateADLRiskState, error) {
	if strings.TrimSpace(symbol) == "" {
		return nil, fmt.Errorf("gate adl_risk_states symbol is empty")
	}
	contract := toGateContractSymbol(symbol)
	cached, err := gateCached("adl_risk_states|usdt", 30*time.Second, func() (any, error) {
		url := fmt.Sprintf("%s/futures/usdt/adl_risk_states", gateFuturesBaseURL)
		var raw gateADLRiskStatesRaw
		if err := getGateJSONContext(ctx, url, &raw); err != nil {
			return nil, fmt.Errorf("gate adl_risk_states: %w", err)
		}
		states := make(map[string]GateADLRiskState, len(raw.States))
		for c, s := range raw.States {
			states[c] = GateADLRiskState{
				Contract:       c,
				State:          strings.ToLower(strings.TrimSpace(s.State)),
				CalculatedAtMs: s.CalculatedAtMs,
			}
		}
		return states, nil
	})
	if err != nil {
		return nil, err
	}
	states := cached.(map[string]GateADLRiskState)
	if st, ok := states[contract]; ok {
		return &st, nil
	}
	return &GateADLRiskState{Contract: contract, State: "normal"}, nil
}

// GateRiskLimitTier represents a single Gate risk limit tier from GET /futures/usdt/risk_limit_tiers.
type GateRiskLimitTier struct {
	Tier            int     `json:"tier"`
	RiskLimit       float64 `json:"risk_limit"`
	InitialRate     float64 `json:"initial_rate"`
	MaintenanceRate float64 `json:"maintenance_rate"`
	LeverageMax     float64 `json:"leverage_max"`
	Deduction       float64 `json:"deduction"`
}

type gateRiskLimitTierRaw struct {
	Tier            int         `json:"tier"`
	RiskLimit       json.Number `json:"risk_limit"`
	InitialRate     json.Number `json:"initial_rate"`
	MaintenanceRate json.Number `json:"maintenance_rate"`
	LeverageMax     json.Number `json:"leverage_max"`
	Deduction       json.Number `json:"deduction"`
}

// GetGateRiskLimitTiersContext fetches and caches Gate risk limit tiers (5m TTL) for exact MMR & max leverage.
func GetGateRiskLimitTiersContext(ctx context.Context, symbol string) ([]GateRiskLimitTier, error) {
	if strings.TrimSpace(symbol) == "" {
		return nil, fmt.Errorf("gate risk_limit_tiers symbol is empty")
	}
	contract := toGateContractSymbol(symbol)
	cached, err := gateCached("risk_tiers|"+contract, 5*time.Minute, func() (any, error) {
		url := fmt.Sprintf("%s/futures/usdt/risk_limit_tiers?contract=%s&limit=20", gateFuturesBaseURL, contract)
		var rows []gateRiskLimitTierRaw
		if err := getGateJSONContext(ctx, url, &rows); err != nil {
			return nil, fmt.Errorf("gate risk_limit_tiers %s: %w", contract, err)
		}
		out := make([]GateRiskLimitTier, 0, len(rows))
		for _, r := range rows {
			rl, errRL := gatePositive("risk_limit", r.RiskLimit)
			ir, errIR := gatePositive("initial_rate", r.InitialRate)
			mr, errMR := gatePositive("maintenance_rate", r.MaintenanceRate)
			lm, errLM := gatePositive("leverage_max", r.LeverageMax)
			ded, errDed := gateOptionalNumber("deduction", r.Deduction)
			if errRL != nil || errIR != nil || errMR != nil || errLM != nil || errDed != nil {
				continue
			}
			out = append(out, GateRiskLimitTier{
				Tier:            r.Tier,
				RiskLimit:       rl,
				InitialRate:     ir,
				MaintenanceRate: mr,
				LeverageMax:     lm,
				Deduction:       ded,
			})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].RiskLimit < out[j].RiskLimit })
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	src := cached.([]GateRiskLimitTier)
	out := make([]GateRiskLimitTier, len(src))
	copy(out, src)
	return out, nil
}

// RiskLimitTierForNotional returns the applicable risk limit tier for notionalUSD (first tier with risk_limit >= notional).
func RiskLimitTierForNotional(tiers []GateRiskLimitTier, notionalUSD float64) (GateRiskLimitTier, bool) {
	if len(tiers) == 0 {
		return GateRiskLimitTier{}, false
	}
	for _, tier := range tiers {
		if notionalUSD <= tier.RiskLimit {
			return tier, true
		}
	}
	return tiers[len(tiers)-1], true
}

// GateIndexConstituent captures one external exchange spot/index price inside Gate's index basket.
type GateIndexConstituent struct {
	Exchange string  `json:"exchange"`
	Price    float64 `json:"price"`
	Weight   float64 `json:"weight"`
}

// GateIndexConstituentsSummary summarizes cross-exchange price alignment from GET /futures/usdt/index_constituents/{index}.
type GateIndexConstituentsSummary struct {
	Contract          string                 `json:"contract"`
	TimestampMs       int64                  `json:"timestamp_ms,omitempty"`
	GatePrice         float64                `json:"gate_price,omitempty"`
	GlobalMedianPrice float64                `json:"global_median_price,omitempty"`
	GateVsGlobalBps   float64                `json:"gate_vs_global_bps,omitempty"`
	MaxSpreadBps      float64                `json:"max_venue_spread_bps,omitempty"`
	Constituents      []GateIndexConstituent `json:"constituents,omitempty"`
}

type gateIndexConstituentsRaw struct {
	Index        string `json:"index"`
	Time         int64  `json:"time"`
	Constituents []struct {
		Exchange string      `json:"exchange"`
		Price    json.Number `json:"price"`
		Weight   json.Number `json:"weight"`
	} `json:"constituents"`
}

// GetGateIndexConstituentsContext fetches Gate's cross-exchange index constituents (cached 10s)
// so trading decisions can spot Gate vs Binance/OKX/Bybit lead-lag or basis dislocations.
func GetGateIndexConstituentsContext(ctx context.Context, symbol string) (*GateIndexConstituentsSummary, error) {
	if strings.TrimSpace(symbol) == "" {
		return nil, fmt.Errorf("gate index_constituents symbol is empty")
	}
	contract := toGateContractSymbol(symbol)
	cached, err := gateCached("index_constituents|"+contract, 10*time.Second, func() (any, error) {
		url := fmt.Sprintf("%s/futures/usdt/index_constituents/%s", gateFuturesBaseURL, contract)
		var raw gateIndexConstituentsRaw
		if err := getGateJSONContext(ctx, url, &raw); err != nil {
			return nil, fmt.Errorf("gate index_constituents %s: %w", contract, err)
		}
		if len(raw.Constituents) == 0 {
			return nil, fmt.Errorf("gate index_constituents %s returned empty list", contract)
		}
		out := GateIndexConstituentsSummary{
			Contract:    contract,
			TimestampMs: raw.Time,
		}
		prices := make([]float64, 0, len(raw.Constituents))
		for _, c := range raw.Constituents {
			px, errP := gatePositive("price", c.Price)
			wt, errW := gateOptionalNumber("weight", c.Weight)
			if errP != nil || errW != nil {
				continue
			}
			ex := strings.TrimSpace(c.Exchange)
			out.Constituents = append(out.Constituents, GateIndexConstituent{
				Exchange: ex,
				Price:    px,
				Weight:   wt,
			})
			prices = append(prices, px)
			if strings.EqualFold(ex, "gate") {
				out.GatePrice = px
			}
		}
		if len(prices) == 0 {
			return nil, fmt.Errorf("gate index_constituents %s had no valid prices", contract)
		}
		sort.Float64s(prices)
		mid := len(prices) / 2
		if len(prices)%2 == 1 {
			out.GlobalMedianPrice = prices[mid]
		} else {
			out.GlobalMedianPrice = (prices[mid-1] + prices[mid]) / 2
		}
		if out.GlobalMedianPrice > 0 {
			out.MaxSpreadBps = math.Round((prices[len(prices)-1]-prices[0])/out.GlobalMedianPrice*10000*100) / 100
			if out.GatePrice > 0 {
				out.GateVsGlobalBps = math.Round((out.GatePrice-out.GlobalMedianPrice)/out.GlobalMedianPrice*10000*100) / 100
			}
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	val := cached.(GateIndexConstituentsSummary)
	return &val, nil
}

// GateOfficialAnnouncement represents a first-party announcement from Gate API v4 POST /api/v4/ann/list_article (public, zero auth).
type GateOfficialAnnouncement struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Brief       string `json:"brief,omitempty"`
	Category    string `json:"category"` // delisting | maintenance | listing | futures | general
	ReleaseTime string `json:"release_time,omitempty"`
	PublishedAt int64  `json:"published_at,omitempty"`
	URL         string `json:"url,omitempty"`
}

func classifyGateAnnouncement(title, brief string) string {
	lower := strings.ToLower(title + " " + brief)
	switch {
	case strings.Contains(lower, "delist") || strings.Contains(lower, "下架") || strings.Contains(lower, "下线"):
		return "delisting"
	case strings.Contains(lower, "maintenance") || strings.Contains(lower, "upgrade") || strings.Contains(lower, "suspend") || strings.Contains(lower, "维护") || strings.Contains(lower, "暂停"):
		return "maintenance"
	case strings.Contains(lower, "will list") || strings.Contains(lower, "listing") || strings.Contains(lower, "initial listing") || strings.Contains(lower, "上线") || strings.Contains(lower, "首发"):
		return "listing"
	case strings.Contains(lower, "perpetual") || strings.Contains(lower, "futures") || strings.Contains(lower, "leverage") || strings.Contains(lower, "risk limit") || strings.Contains(lower, "永续合约") || strings.Contains(lower, "杠杆"):
		return "futures"
	default:
		return "general"
	}
}

// GetGateOfficialAnnouncementsContext queries Gate API v4 public POST /api/v4/ann/list_article (cached 10m).
func GetGateOfficialAnnouncementsContext(ctx context.Context, lang string, limit int) ([]GateOfficialAnnouncement, error) {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if lang != "cn" && lang != "en" {
		lang = "en"
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 20 {
		limit = 20
	}
	key := fmt.Sprintf("gate_official_ann|%s|%d", lang, limit)
	cached, err := gateCached(key, 10*time.Minute, func() (any, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		reqBody, _ := json.Marshal(map[string]any{
			"page":                 "1",
			"size":                 strconv.Itoa(limit),
			"lang":                 lang,
			"filter_empty_content": 1,
		})
		endpoint := strings.TrimRight(gateFuturesBaseURL, "/") + "/ann/list_article"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
		if err != nil {
			return nil, fmt.Errorf("create gate ann request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		resp, err := NewAPIClient().client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("gate ann request failed: %w", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		if err != nil {
			return nil, fmt.Errorf("gate ann read body: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, classifyGateError(resp.StatusCode, resp.Header, body)
		}
		var env struct {
			Code int `json:"code"`
			Data struct {
				List []struct {
					ID               int64       `json:"id"`
					Title            string      `json:"title"`
					Brief            string      `json:"brief"`
					ReleaseTime      string      `json:"release_time"`
					ReleaseTimestamp json.Number `json:"release_timestamp"`
					URL              string      `json:"url"`
				} `json:"list"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			return nil, fmt.Errorf("gate ann decode: %w", err)
		}
		out := make([]GateOfficialAnnouncement, 0, len(env.Data.List))
		for _, it := range env.Data.List {
			title := strings.TrimSpace(it.Title)
			if title == "" {
				continue
			}
			ts, _ := strconv.ParseInt(strings.TrimSpace(string(it.ReleaseTimestamp)), 10, 64)
			urlPath := strings.TrimSpace(it.URL)
			if strings.HasPrefix(urlPath, "/") {
				urlPath = "https://www.gate.com" + urlPath
			}
			brief := strings.TrimSpace(it.Brief)
			if r := []rune(brief); len(r) > 160 {
				brief = strings.TrimSpace(string(r[:160])) + "…"
			}
			out = append(out, GateOfficialAnnouncement{
				ID:          it.ID,
				Title:       title,
				Brief:       brief,
				Category:    classifyGateAnnouncement(title, brief),
				ReleaseTime: strings.TrimSpace(it.ReleaseTime),
				PublishedAt: ts,
				URL:         urlPath,
			})
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	src := cached.([]GateOfficialAnnouncement)
	out := make([]GateOfficialAnnouncement, len(src))
	copy(out, src)
	return out, nil
}

// MatchGateAnnouncementsForCoin returns official announcements that mention coin or carry urgent delisting/maintenance notices.
func MatchGateAnnouncementsForCoin(items []GateOfficialAnnouncement, coin string) []GateOfficialAnnouncement {
	base := strings.ToUpper(strings.TrimSpace(BaseSymbol(coin)))
	if base == "" {
		return nil
	}
	var matched []GateOfficialAnnouncement
	for _, it := range items {
		upper := strings.ToUpper(it.Title + " " + it.Brief)
		if containsWholeToken(upper, base) {
			matched = append(matched, it)
		}
	}
	return matched
}

func containsWholeToken(haystack, token string) bool {
	if token == "" || haystack == "" {
		return false
	}
	idx := 0
	for {
		pos := strings.Index(haystack[idx:], token)
		if pos < 0 {
			return false
		}
		start := idx + pos
		end := start + len(token)
		leftOK := start == 0 || !isAlphaNumByte(haystack[start-1])
		rightOK := end == len(haystack) || !isAlphaNumByte(haystack[end])
		if leftOK && rightOK {
			return true
		}
		idx = start + 1
	}
}

func isAlphaNumByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}
