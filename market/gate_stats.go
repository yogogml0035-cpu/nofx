package market

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// Gate 公开行情无需认证；限频为「单个接口 200r/10s（按 IP）」，由全部 trader、图表与助手共用，
// 取数经 gate_cache.go 做短 TTL 缓存与并发合并。
// var 而非 const，便于单测注入本地 httptest 服务。
var gateFuturesBaseURL = marketDataBasePath()

// marketDataBasePath honours NOFX_MARKET_DATA_BASE_PATH so an air-gapped rig or
// deployment can point public market data at a controlled source. Production
// defaults to Gate.
func marketDataBasePath() string {
	if v := strings.TrimSpace(os.Getenv("NOFX_MARKET_DATA_BASE_PATH")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return "https://api.gateio.ws/api/v4"
}

// gateContractStat GET /futures/usdt/contract_stats 单期统计。
// 数值字段用 json.Number：Gate 不带 X-Gate-Size-Decimal 头时返回 JSON number，带 `:1` 时返回字符串。
type gateContractStat struct {
	Time            int64       `json:"time"`
	OpenInterestUSD json.Number `json:"open_interest_usd"`
	LastFundingRate json.Number `json:"last_funding_rate"`
	LsrTaker        json.Number `json:"lsr_taker"`
	LsrAccount      json.Number `json:"lsr_account"`
	TopLsrAccount   json.Number `json:"top_lsr_account"`
	TopLsrSize      json.Number `json:"top_lsr_size"`
	LongTakerSize   json.Number `json:"long_taker_size"`
	ShortTakerSize  json.Number `json:"short_taker_size"`
	LongLiqUsd      json.Number `json:"long_liq_usd"`
	LongLiqUsdNew   json.Number `json:"long_liq_usd_new"`
	ShortLiqUsd     json.Number `json:"short_liq_usd"`
	ShortLiqUsdNew  json.Number `json:"short_liq_usd_new"`
	MarkPrice       json.Number `json:"mark_price"`
	LongUsers       json.Number `json:"long_users"`
	ShortUsers      json.Number `json:"short_users"`
}

// toGateContractSymbol 把内部符号（BTCUSDT / BTC_USDT / BTC-USDTSWAP）转成 Gate 合约名（BTC_USDT）。
func toGateContractSymbol(symbol string) string {
	s := strings.ToUpper(strings.TrimSpace(symbol))
	s = strings.NewReplacer("_", "", "-", "").Replace(s)
	s = strings.TrimSuffix(s, "SWAP")
	if strings.HasSuffix(s, "USDT") {
		return strings.TrimSuffix(s, "USDT") + "_USDT"
	}
	return s + "_USDT"
}

// fetchGateContractStats 拉取 Gate USDT 永续合约统计的原始列表（5m 粒度，最多 12 期）。
// 经短 TTL 缓存与并发合并（每轮每币都会调用，请求量随 trader 数线性增长）；429 走 getGateJSON 的分类。
// 返回缓存切片的副本，调用方可以自由排序或改写。
func fetchGateContractStats(symbol string) ([]gateContractStat, string, error) {
	contract := toGateContractSymbol(symbol)
	cached, err := gateCached("stats|"+contract, 10*time.Second, func() (any, error) {
		return fetchGateContractStatsUncached(contract)
	})
	if err != nil {
		return nil, contract, err
	}
	stats := cached.([]gateContractStat)
	out := make([]gateContractStat, len(stats))
	copy(out, stats)
	return out, contract, nil
}

// fetchGateContractStatsUncached 真正访问 Gate 的合约统计取数。
func fetchGateContractStatsUncached(contract string) ([]gateContractStat, error) {
	url := fmt.Sprintf("%s/futures/usdt/contract_stats?contract=%s&interval=5m&limit=12",
		gateFuturesBaseURL, contract)

	var stats []gateContractStat
	if err := getGateJSON(url, &stats); err != nil {
		return nil, fmt.Errorf("gate contract_stats %s: %w", contract, err)
	}
	if len(stats) == 0 {
		return nil, fmt.Errorf("gate contract_stats empty for %s", contract)
	}
	return stats, nil
}

// statsOpenInterest 从统计列表取持仓量：Latest 取时间戳最大的一期，
// Average 为各期持仓价值的 USD 均值（跳过无效值）。
func statsOpenInterest(stats []gateContractStat, contract string) (*OIData, error) {
	latest := stats[0]
	sum := 0.0
	count := 0
	for _, s := range stats {
		if s.Time > latest.Time {
			latest = s
		}
		v, err := s.OpenInterestUSD.Float64()
		if err != nil || v <= 0 {
			continue
		}
		sum += v
		count++
	}
	if count == 0 {
		return nil, fmt.Errorf("gate contract_stats has no valid open_interest_usd for %s", contract)
	}
	latestOI, err := latest.OpenInterestUSD.Float64()
	if err != nil || latestOI <= 0 {
		return nil, fmt.Errorf("gate contract_stats latest open_interest_usd invalid for %s", contract)
	}
	return &OIData{Latest: latestOI, Average: sum / float64(count)}, nil
}

func optionalStatFloat(n json.Number) float64 {
	if string(n) == "" {
		return 0
	}
	v, err := n.Float64()
	if err != nil {
		return 0
	}
	return v
}

func optionalStatInt64(n json.Number) int64 {
	if string(n) == "" {
		return 0
	}
	if v, err := n.Int64(); err == nil {
		return v
	}
	if f, err := n.Float64(); err == nil {
		return int64(f)
	}
	return 0
}

// buildDerivativesMetrics extracts 1h orderflow, whale positioning, liquidation cascade,
// and OI velocity from the already-fetched 5m×12 Gate contract_stats payload.
func buildDerivativesMetrics(stats []gateContractStat) *DerivativesMetrics {
	if len(stats) == 0 {
		return nil
	}
	earliest := stats[0]
	latest := stats[0]
	var longTakerSum, shortTakerSum float64
	var longLiqSum, shortLiqSum float64
	for _, s := range stats {
		if s.Time > latest.Time {
			latest = s
		}
		if s.Time < earliest.Time {
			earliest = s
		}
		if v := optionalStatFloat(s.LongTakerSize); v > 0 {
			longTakerSum += v
		}
		if v := optionalStatFloat(s.ShortTakerSize); v > 0 {
			shortTakerSum += v
		}
		ll := optionalStatFloat(s.LongLiqUsdNew)
		if ll <= 0 {
			ll = optionalStatFloat(s.LongLiqUsd)
		}
		if ll > 0 {
			longLiqSum += ll
		}
		sl := optionalStatFloat(s.ShortLiqUsdNew)
		if sl <= 0 {
			sl = optionalStatFloat(s.ShortLiqUsd)
		}
		if sl > 0 {
			shortLiqSum += sl
		}
	}

	m := &DerivativesMetrics{
		TakerLSR5m:    optionalStatFloat(latest.LsrTaker),
		AccountLSR:    optionalStatFloat(latest.LsrAccount),
		TopLSRAccount: optionalStatFloat(latest.TopLsrAccount),
		TopLSRSize:    optionalStatFloat(latest.TopLsrSize),
		LiqLong1hUSD:  longLiqSum,
		LiqShort1hUSD: shortLiqSum,
		MarkPrice:     optionalStatFloat(latest.MarkPrice),
		LongUsers:     optionalStatInt64(latest.LongUsers),
		ShortUsers:    optionalStatInt64(latest.ShortUsers),
		WindowSamples: len(stats),
	}
	if shortTakerSum > 0 && longTakerSum > 0 {
		m.TakerLSR1h = longTakerSum / shortTakerSum
	}
	if earliestOI := optionalStatFloat(earliest.OpenInterestUSD); earliestOI > 0 {
		if latestOI := optionalStatFloat(latest.OpenInterestUSD); latestOI > 0 {
			m.OIChange1hPct = (latestOI - earliestOI) / earliestOI * 100
		}
	}
	if m.TakerLSR5m == 0 && m.TakerLSR1h == 0 && m.AccountLSR == 0 &&
		m.TopLSRAccount == 0 && m.TopLSRSize == 0 &&
		m.LiqLong1hUSD == 0 && m.LiqShort1hUSD == 0 && m.OIChange1hPct == 0 && m.MarkPrice == 0 {
		return nil
	}
	return m
}

// getGateOpenInterestAndFundingWithDerivatives 从 Gate USDT 永续合约统计接口获取持仓量、
// 资金费率以及同响应内的衍生品微观结构（零额外 HTTP 请求）。
func getGateOpenInterestAndFundingWithDerivatives(symbol string) (*OIData, *float64, *DerivativesMetrics, error) {
	stats, contract, err := fetchGateContractStats(symbol)
	if err != nil {
		return nil, nil, nil, err
	}
	oi, err := statsOpenInterest(stats, contract)
	if err != nil {
		return nil, nil, nil, err
	}
	latest := stats[0]
	for _, s := range stats {
		if s.Time > latest.Time {
			latest = s
		}
	}
	rate, err := latest.LastFundingRate.Float64()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("gate contract_stats last_funding_rate invalid for %s: %w", contract, err)
	}
	return oi, &rate, buildDerivativesMetrics(stats), nil
}

// getGateOpenInterestAndFunding 从 Gate USDT 永续合约统计接口获取持仓量与资金费率。
// 任一环节失败即返回 error，调用方据此把 OI 与资金费率置为不可用（nil）。
func getGateOpenInterestAndFunding(symbol string) (*OIData, *float64, error) {
	oi, rate, _, err := getGateOpenInterestAndFundingWithDerivatives(symbol)
	return oi, rate, err
}

// errorBodySnippet 截取响应体片段用于错误信息，避免把整页 5xx HTML 写进日志。
func errorBodySnippet(body []byte) string {
	const maxLen = 200
	if len(body) > maxLen {
		return string(body[:maxLen])
	}
	return strings.TrimSpace(string(body))
}
