package market

// On-demand Gate APIv4 public market microstructure endpoints (cached & singleflight via gate_cache.go):
//   - GET /futures/usdt/contracts/{contract} (X-Gate-Size-Decimal: 1)
//   - GET /futures/usdt/order_book?contract=...&limit=...&with_id=true
//   - GET /futures/usdt/liq_orders?contract=...&from=...&to=...&limit=... (from-to <= 3600s per Gate APIv4)
//   - GET /futures/usdt/funding_rate?contract=...&limit=...

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// GateContractDetail captures public Gate USDT futures contract specification & trading constraints.
type GateContractDetail struct {
	Contract             string  `json:"contract"`
	Symbol               string  `json:"symbol"`
	Status               string  `json:"status,omitempty"`
	InDelisting          bool    `json:"in_delisting"`
	QuantoMultiplier     float64 `json:"quanto_multiplier"`
	OrderPriceRound      float64 `json:"order_price_round"`
	OrderSizeMin         float64 `json:"order_size_min"`
	OrderSizeMax         float64 `json:"order_size_max"`
	MarketOrderSizeMax   float64 `json:"market_order_size_max"`
	EnableDecimal        bool    `json:"enable_decimal"`
	OrderPriceDeviate    float64 `json:"order_price_deviate"`
	MarketOrderSlipRatio float64 `json:"market_order_slip_ratio"`
	LeverageMin          float64 `json:"leverage_min"`
	LeverageMax          float64 `json:"leverage_max"`
	TakerFeeRate         float64 `json:"taker_fee_rate"`
	MakerFeeRate         float64 `json:"maker_fee_rate"`
	MarkPrice            float64 `json:"mark_price"`
	IndexPrice           float64 `json:"index_price"`
	LastPrice            float64 `json:"last_price"`
	FundingRate          float64 `json:"funding_rate"`
	FundingNextApplyMs   int64   `json:"funding_next_apply_ms"`
}

type gateContractDetailRaw struct {
	Name                 string      `json:"name"`
	Status               string      `json:"status"`
	InDelisting          bool        `json:"in_delisting"`
	QuantoMultiplier     json.Number `json:"quanto_multiplier"`
	OrderPriceRound      json.Number `json:"order_price_round"`
	OrderSizeMin         json.Number `json:"order_size_min"`
	OrderSizeMax         json.Number `json:"order_size_max"`
	MarketOrderSizeMax   json.Number `json:"market_order_size_max"`
	EnableDecimal        bool        `json:"enable_decimal"`
	OrderPriceDeviate    json.Number `json:"order_price_deviate"`
	MarketOrderSlipRatio json.Number `json:"market_order_slip_ratio"`
	LeverageMin          json.Number `json:"leverage_min"`
	LeverageMax          json.Number `json:"leverage_max"`
	TakerFeeRate         json.Number `json:"taker_fee_rate"`
	MakerFeeRate         json.Number `json:"maker_fee_rate"`
	MarkPrice            json.Number `json:"mark_price"`
	IndexPrice           json.Number `json:"index_price"`
	LastPrice            json.Number `json:"last_price"`
	FundingRate          json.Number `json:"funding_rate"`
	FundingNextApply     json.Number `json:"funding_next_apply"`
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
	nextFunding, err := gateOptionalNumber("funding_next_apply", raw.FundingNextApply)
	if err != nil {
		return GateContractDetail{}, fmt.Errorf("gate contract detail %s: %w", contract, err)
	}

	name := raw.Name
	if name == "" {
		name = contract
	}
	return GateContractDetail{
		Contract:             name,
		Symbol:               Normalize(name),
		Status:               raw.Status,
		InDelisting:          raw.InDelisting,
		QuantoMultiplier:     mult,
		OrderPriceRound:      tick,
		OrderSizeMin:         sizeMin,
		OrderSizeMax:         sizeMax,
		MarketOrderSizeMax:   mktMax,
		EnableDecimal:        raw.EnableDecimal,
		OrderPriceDeviate:    deviate,
		MarketOrderSlipRatio: slipRatio,
		LeverageMin:          levMin,
		LeverageMax:          levMax,
		TakerFeeRate:         takerFee,
		MakerFeeRate:         makerFee,
		MarkPrice:            mark,
		IndexPrice:           index,
		LastPrice:            last,
		FundingRate:          funding,
		FundingNextApplyMs:   int64(nextFunding) * 1000,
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
	Contract           string          `json:"contract"`
	BookID             int64           `json:"book_id,omitempty"`
	Levels             int             `json:"levels"`
	BestBid            float64         `json:"best_bid"`
	BestAsk            float64         `json:"best_ask"`
	MidPrice           float64         `json:"mid_price"`
	SpreadBps          float64         `json:"spread_bps"`
	BidDepthTop5USD    float64         `json:"bid_depth_top5_usd"`
	AskDepthTop5USD    float64         `json:"ask_depth_top5_usd"`
	BidDepthTotalUSD   float64         `json:"bid_depth_total_usd"`
	AskDepthTotalUSD   float64         `json:"ask_depth_total_usd"`
	ImbalanceTop5      float64         `json:"imbalance_top5"`  // [-1, +1]: +1 = bid-heavy
	ImbalanceTotal     float64         `json:"imbalance_total"` // [-1, +1]: +1 = bid-heavy
	TopBidWalls        []OrderBookWall `json:"top_bid_walls,omitempty"`
	TopAskWalls        []OrderBookWall `json:"top_ask_walls,omitempty"`
	EstBuySlippageBps  float64         `json:"est_buy_slippage_bps,omitempty"`
	EstSellSlipBps     float64         `json:"est_sell_slippage_bps,omitempty"`
	BuyBookExhausted   bool            `json:"buy_book_exhausted,omitempty"`
	SellBookExhausted  bool            `json:"sell_book_exhausted,omitempty"`
	BuyUnfilledUSD     float64         `json:"buy_unfilled_usd,omitempty"`
	SellUnfilledUSD    float64         `json:"sell_unfilled_usd,omitempty"`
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
