package market

import (
	"fmt"
	"math"
	"nofx/canonical"
	"nofx/logger"
	"strings"
	"sync"
	"time"
)

// klineLookbackFloorBars 指标回看下限：配置根数更小时仍多取，EMA50/MACD/1h/4h 涨跌
// 等计算需要比展示根数更长的历史（沿用既有 200 根取数行为）。
const klineLookbackFloorBars = 200

// klineFetchBars 把提示词展示根数换算成实际取数根数：
//   - 不低于指标回看下限；
//   - 不超过 Gate candlesticks 单次查询上限（文档与实测均为 2000 点，且不做分页拼接）。
func klineFetchBars(count int) int {
	if count < klineLookbackFloorBars {
		count = klineLookbackFloorBars
	}
	if count > gateKlineMaxLimit {
		count = gateKlineMaxLimit
	}
	return count
}

// GetWithTimeframes retrieves market data for specified multiple timeframes
// timeframes: list of timeframes, e.g. ["5m", "15m", "1h", "4h"]
// primaryTimeframe: primary timeframe (used for calculating current indicators), defaults to timeframes[0]
// count: number of K-lines for each timeframe
func GetWithTimeframes(symbol string, timeframes []string, primaryTimeframe string, count int) (*Data, error) {
	symbol = Normalize(symbol)

	if len(timeframes) == 0 {
		return nil, fmt.Errorf("at least one timeframe is required")
	}

	// If primary timeframe is not specified, use the first one
	if primaryTimeframe == "" {
		primaryTimeframe = timeframes[0]
	}

	// Ensure primary timeframe is in the list
	hasPrimary := false
	for _, tf := range timeframes {
		if tf == primaryTimeframe {
			hasPrimary = true
			break
		}
	}
	if !hasPrimary {
		timeframes = append([]string{primaryTimeframe}, timeframes...)
	}

	// Store data for all timeframes (fetch all timeframes + stats + ticker in parallel
	// per symbol via gateCached singleflight to cut per-cycle market latency 3-4x).
	timeframeData := make(map[string]*TimeframeSeriesData, len(timeframes))
	var primaryKlines []Kline
	fetchBars := klineFetchBars(count)

	type tfFetchResult struct {
		tf     string
		klines []Kline
		series *TimeframeSeriesData
		ok     bool
	}
	tfResults := make([]tfFetchResult, len(timeframes))
	var oiData *OIData
	var fundingRate *float64
	var derivatives *DerivativesMetrics
	var statsErr error
	var tickerMetrics *TickerMetrics

	var wg sync.WaitGroup
	for idx, tf := range timeframes {
		wg.Add(1)
		go func(i int, interval string) {
			defer wg.Done()
			// 决策 K 线只走 Gate（D1/D6）：成交量是 USDT 成交额，周期为 D25 保留集合
			klines, err := GetGateKlines(symbol, interval, fetchBars)
			if err != nil {
				logger.Infof("⚠️ Failed to get %s %s K-line from Gate: %v", symbol, interval, err)
				return
			}
			if len(klines) == 0 {
				logger.Infof("⚠️ %s %s K-line data is empty", symbol, interval)
				return
			}
			// 末根必须新鲜：最后一根的开盘时间距今不超过两个周期。行情源滞后或返回了旧快照时，
			// 决策会基于收线前的数据（模型把刚收的 K 线当成未收线）。
			if err := klinesFresh(klines, interval); err != nil {
				logger.Infof("⚠️ %s %s K-line data is not fresh: %v", symbol, interval, err)
				return
			}
			tfResults[i] = tfFetchResult{
				tf:     interval,
				klines: klines,
				series: calculateTimeframeSeries(klines, interval, count),
				ok:     true,
			}
		}(idx, tf)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		oiData, fundingRate, derivatives, statsErr = getGateOpenInterestAndFundingWithDerivatives(symbol)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		if tk, err := GetGateTicker(symbol); err == nil && tk.Last > 0 {
			tickerMetrics = tk.ToTickerMetrics()
		}
	}()

	wg.Wait()

	for _, res := range tfResults {
		if !res.ok {
			continue
		}
		if res.tf == primaryTimeframe {
			primaryKlines = res.klines
		}
		timeframeData[res.tf] = res.series
	}

	// If primary timeframe data is empty, return error
	if len(primaryKlines) == 0 {
		return nil, fmt.Errorf("Primary timeframe %s K-line data is empty", primaryTimeframe)
	}

	// Data staleness detection
	if isStaleData(primaryKlines, symbol) {
		logger.Infof("⚠️  WARNING: %s detected stale data (consecutive price freeze), skipping symbol", symbol)
		return nil, fmt.Errorf("%s data is stale (consecutive price freeze)", symbol)
	}

	// Calculate current indicators (based on primary timeframe latest data)
	currentPrice := primaryKlines[len(primaryKlines)-1].Close
	if tickerMetrics != nil && tickerMetrics.Last > 0 {
		currentPrice = tickerMetrics.Last
	}
	currentEMA20 := calculateEMA(primaryKlines, 20)
	currentMACD := calculateMACD(primaryKlines)
	currentRSI7 := calculateRSI(primaryKlines, 7)

	// Calculate price changes from the best available timeframe covering the target window
	// so a 4h primary timeframe does not report a 4h return as chg1h.
	priceChange1h := priceChangeFromTimeframes(timeframeData, primaryKlines, primaryTimeframe, 60)
	priceChange4h := priceChangeFromTimeframes(timeframeData, primaryKlines, primaryTimeframe, 240)

	// Get OI and funding rate from Gate; failure leaves them nil (= 不可用，不渲染、不参与流动性过滤)
	if statsErr != nil {
		logger.Infof("⚠️ Gate OI/funding rate unavailable for %s: %v", symbol, statsErr)
		oiData, fundingRate, derivatives = nil, nil, nil
	}

	return &Data{
		Symbol:        symbol,
		CurrentPrice:  currentPrice,
		PriceChange1h: priceChange1h,
		PriceChange4h: priceChange4h,
		CurrentEMA20:  currentEMA20,
		CurrentMACD:   currentMACD,
		CurrentRSI7:   currentRSI7,
		OpenInterest:  oiData,
		FundingRate:   fundingRate,
		Derivatives:   derivatives,
		Ticker:        tickerMetrics,
		TimeframeData: timeframeData,
	}, nil
}

// Normalize normalizes symbol
// For crypto: ensures it's a USDT trading pair.
// 归一化只经 canonical.Symbol（Item #31 / A1 的唯一入口），不在这里各自处理字符串。
func Normalize(symbol string) string {
	return canonical.WithQuote(symbol)
}

// MatchKey returns the exchange-agnostic comparison key for a trading pair:
// uppercase, without the derivative "-SWAP" suffix and without / - _ separators.
// "BTC/USDT", "BTC-USDT" and "BTC_USDT" all become "BTCUSDT". A bare ticker
// that merely ends in the letters SWAP (e.g. "XSWAP") is left untouched.
func MatchKey(symbol string) string {
	return canonical.Symbol(symbol)
}

// QuoteCurrency returns the quote currency of a pair (USDT, USDC or USD), or
// an empty string for a bare base ticker.
func QuoteCurrency(symbol string) string {
	s := MatchKey(symbol)
	for _, quote := range []string{"USDC", "USDT", "USD"} {
		if strings.HasSuffix(s, quote) && len(s) > len(quote) {
			return quote
		}
	}
	return ""
}

// BaseSymbol returns MatchKey without the quote currency. Used to match model
// symbol variants (BTC/USDT, BTC-USDT, plain BTC) to the canonical pair.
func BaseSymbol(symbol string) string {
	s := MatchKey(symbol)
	for _, quote := range []string{"USDC", "USDT", "USD"} {
		if strings.HasSuffix(s, quote) && len(s) > len(quote) {
			return strings.TrimSuffix(s, quote)
		}
	}
	return s
}

// isStaleData 检测数据陈旧（连续一段时间的价格冻结 + 成交量为 0）。
// 判定窗口按 K 线间隔换算成至少 15 分钟（最少 5 根）：10s 周期需要 90 根、1m 需要 15 根，
// 避免短周期下 5 根（50 秒）无成交就被误判为数据源异常；30d 等长周期仍以 5 根为下限。
func isStaleData(klines []Kline, symbol string) bool {
	stalePriceThreshold := 5
	if len(klines) >= 2 {
		stepMillis := klines[len(klines)-1].OpenTime - klines[len(klines)-2].OpenTime
		if stepMillis > 0 {
			if bars := int((15 * time.Minute).Milliseconds() / stepMillis); bars > stalePriceThreshold {
				stalePriceThreshold = bars
			}
		}
	}
	if len(klines) < stalePriceThreshold {
		return false // Insufficient data to determine
	}

	const priceTolerancePct = 0.0001 // 0.01% fluctuation tolerance (avoid false positives)

	// Take the last stalePriceThreshold K-lines
	recentKlines := klines[len(klines)-stalePriceThreshold:]
	firstPrice := recentKlines[0].Close

	// Check if all prices are within tolerance
	for i := 1; i < len(recentKlines); i++ {
		priceDiff := math.Abs(recentKlines[i].Close-firstPrice) / firstPrice
		if priceDiff > priceTolerancePct {
			return false // Price fluctuation exists, data is normal
		}
	}

	// Additional check: MACD and volume
	// If price is unchanged but MACD/volume shows normal fluctuation, it might be a real market situation (extremely low volatility)
	// Check if volume is also 0 (data completely frozen)
	allVolumeZero := true
	for _, k := range recentKlines {
		if k.Volume > 0 {
			allVolumeZero = false
			break
		}
	}

	if allVolumeZero {
		logger.Infof("⚠️  %s stale data confirmed: price freeze + zero volume", symbol)
		return true
	}

	// Price frozen but has volume: might be extremely low volatility market, allow but log warning
	logger.Infof("⚠️  %s detected extreme price stability (no fluctuation for %d consecutive periods), but volume is normal", symbol, stalePriceThreshold)
	return false
}

// marketNow 取当前时间；测试替换成固定锚点，让本地 HTTP 服务返回的 K 线与「现在」对齐
var marketNow = time.Now

// klinesFresh 末根 K 线的新鲜度：最后一根的开盘时间距今不超过两个周期（末根通常是未收线的
// 当前根，年龄 0～1 个周期；行情源略滞后时最坏是上一根，年龄 1～2 个周期）。
func klinesFresh(klines []Kline, timeframe string) error {
	if len(klines) == 0 {
		return fmt.Errorf("no klines")
	}
	duration, err := GateIntervalDuration(timeframe)
	if err != nil {
		return err
	}
	last := klines[len(klines)-1]
	age := marketNow().Sub(time.UnixMilli(last.OpenTime))
	if limit := 2*duration + 5*time.Second; age > limit {
		return fmt.Errorf("last bar opened %s ago (limit %s)", age.Truncate(time.Second), limit)
	}
	return nil
}
