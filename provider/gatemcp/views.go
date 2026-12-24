package gatemcp

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 上游字段集以探针实证为准（`docs/research/gate/evidence/` 的四份留档）：
// overview 无板块数据、无逐币 24h 涨跌；news coin-only 走 OpenSearch；
// announcements 为市场级新闻/公告混合流；sentiment coin 必传。
// 数值统一 float64 解码（上游指数类字段偶有小数形态）。

// MarketOverview 市场总览（含恐惧贪婪；duration_ms 等内部字段不外发）
type MarketOverview struct {
	TotalMarketCap     float64 `json:"total_market_cap"`
	MarketCapChange24h float64 `json:"market_cap_change_24h"`
	TotalVolume24h     float64 `json:"total_volume_24h"`
	BTCDominance       float64 `json:"btc_dominance"`
	ETHDominance       float64 `json:"eth_dominance"`
	BTCPrice           float64 `json:"btc_price"`
	FearGreedIndex     float64 `json:"fear_greed_index"`
	FearGreedLabel     string  `json:"fear_greed_label"`
	Ahr999             float64 `json:"ahr999"`
	AltcoinSeasonIndex float64 `json:"altcoin_season_index"`
	ActiveCoinsCount   float64 `json:"active_coins_count"`
	UpdatedAt          string  `json:"updated_at"`
}

// NewsItem 裁剪视图：标题/链接/来源/发布时间/情绪标签（公告流无情绪标签）
type NewsItem struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Source      string `json:"source"`
	PublishedAt int64  `json:"published_at"`
	Sentiment   string `json:"sentiment,omitempty"`
}

// FearGreed 恐惧贪婪视图；change_24h/first_seen_at 由进程内历史环派生（冷启动为 null）
type FearGreed struct {
	Value       float64    `json:"value"`
	Label       string     `json:"label"`
	Change24h   *float64   `json:"change_24h"`
	FirstSeenAt *time.Time `json:"first_seen_at"`
	UpdatedAt   string     `json:"updated_at"`
}

// Sentiment 社交情绪裁剪视图：整体分值 + 正负比例 + 高热度推文
type Sentiment struct {
	Coin             string  `json:"coin"`
	OverallSentiment float64 `json:"overall_sentiment"`
	SentimentLabel   string  `json:"sentiment_label"`
	MentionCount     int     `json:"mention_count"`
	PositiveRatio    float64 `json:"positive_ratio"`
	NegativeRatio    float64 `json:"negative_ratio"`
	NeutralRatio     float64 `json:"neutral_ratio"`
	TopTweets        []Tweet `json:"top_tweets"`
}

// Tweet 高热度推文裁剪视图
type Tweet struct {
	Author    string `json:"author"`
	Content   string `json:"content"`
	URL       string `json:"url"`
	CreatedAt string `json:"created_time"`
	Likes     int    `json:"likes_num"`
}

// decodeStruct structuredContent(map) → 目标结构（经 JSON 往返严格对齐字段名）
func decodeStruct(m map[string]any, target any) error {
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("re-marshal structuredContent: %w", err)
	}
	if err := json.Unmarshal(b, target); err != nil {
		return fmt.Errorf("decode structuredContent: %w", err)
	}
	return nil
}

// ---- 上游原始结构 ----

// flexInt64 兼容上游时间戳的混合形态：JSON 数字或数字字符串（运行时探针实证
// announcements 的 publish_time 全量为数字字符串）。无法解析按 0（真实缺失，不造数）。
type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		*f = 0 // 形态漂移容差：按缺失处理，不 fail 整批
		return nil
	}
	*f = flexInt64(v)
	return nil
}

type rawNewsEnvelope struct {
	Items []rawNewsItem `json:"items"`
}

type rawNewsItem struct {
	CreateTime flexInt64 `json:"create_time"`
	Metadata   struct {
		Title    string `json:"title"`
		URL      string `json:"url"`
		Platform string `json:"platform"`
		Labels   struct {
			Sentiment string `json:"sentiment"`
		} `json:"labels"`
	} `json:"metadata"`
}

type rawAnnouncementEnvelope struct {
	Items []rawAnnouncement `json:"items"`
}

type rawAnnouncement struct {
	Title       string    `json:"title"`
	URL         string    `json:"url"`
	Platform    string    `json:"platform"`
	PublishTime flexInt64 `json:"publish_time"`
}

type rawSentimentEnvelope struct {
	Coin                  string  `json:"coin"`
	OverallSentiment      float64 `json:"overall_sentiment"`
	SentimentLabel        string  `json:"sentiment_label"`
	MentionCount          int     `json:"mention_count"`
	SentimentDistribution struct {
		PositiveRatio float64 `json:"positive_ratio"`
		NegativeRatio float64 `json:"negative_ratio"`
		NeutralRatio  float64 `json:"neutral_ratio"`
	} `json:"sentiment_distribution"`
	TopTweets []rawTweet `json:"top_tweets"`
}

type rawTweet struct {
	Author      string `json:"author"`
	Content     string `json:"content"`
	URL         string `json:"url"`
	CreatedTime string `json:"created_time"`
	LikesNum    int    `json:"likes_num"`
}

// ---- 纯函数裁剪器 ----

func trimOverview(m map[string]any) (MarketOverview, error) {
	var ov MarketOverview
	if err := decodeStruct(m, &ov); err != nil {
		return MarketOverview{}, err
	}
	return ov, nil
}

// trimNewsItems 保持上游顺序裁剪（上游已按相关性/时间排序）
func trimNewsItems(m map[string]any) ([]NewsItem, error) {
	var raw rawNewsEnvelope
	if err := decodeStruct(m, &raw); err != nil {
		return nil, err
	}
	items := make([]NewsItem, 0, len(raw.Items))
	for _, it := range raw.Items {
		items = append(items, NewsItem{
			Title:       it.Metadata.Title,
			URL:         it.Metadata.URL,
			Source:      it.Metadata.Platform,
			PublishedAt: int64(it.CreateTime),
			Sentiment:   it.Metadata.Labels.Sentiment,
		})
	}
	return items, nil
}

func trimAnnouncements(m map[string]any) ([]NewsItem, error) {
	var raw rawAnnouncementEnvelope
	if err := decodeStruct(m, &raw); err != nil {
		return nil, err
	}
	items := make([]NewsItem, 0, len(raw.Items))
	for _, it := range raw.Items {
		items = append(items, NewsItem{
			Title:       it.Title,
			URL:         it.URL,
			Source:      it.Platform,
			PublishedAt: int64(it.PublishTime),
		})
	}
	return items, nil
}

func trimSentiment(m map[string]any) (Sentiment, error) {
	var raw rawSentimentEnvelope
	if err := decodeStruct(m, &raw); err != nil {
		return Sentiment{}, err
	}
	tweets := make([]Tweet, 0, len(raw.TopTweets))
	for _, t := range raw.TopTweets {
		tweets = append(tweets, Tweet{
			Author:    t.Author,
			Content:   t.Content,
			URL:       t.URL,
			CreatedAt: t.CreatedTime,
			Likes:     t.LikesNum,
		})
	}
	return Sentiment{
		Coin:             raw.Coin,
		OverallSentiment: raw.OverallSentiment,
		SentimentLabel:   raw.SentimentLabel,
		MentionCount:     raw.MentionCount,
		PositiveRatio:    raw.SentimentDistribution.PositiveRatio,
		NegativeRatio:    raw.SentimentDistribution.NegativeRatio,
		NeutralRatio:     raw.SentimentDistribution.NeutralRatio,
		TopTweets:        tweets,
	}, nil
}

// TimeframeTA captures Gate MCP technical analysis metrics for one timeframe.
type TimeframeTA struct {
	RSIZone     string  `json:"rsi_zone,omitempty"`
	MACDSignal  string  `json:"macd_signal,omitempty"`
	MAAlignment string  `json:"ma_alignment,omitempty"`
	Close       float64 `json:"close,omitempty"`
	ADX         float64 `json:"adx,omitempty"`
	CCI         float64 `json:"cci,omitempty"`
	WR          float64 `json:"wr,omitempty"`
	SAR         float64 `json:"sar,omitempty"`
}

// TechnicalAnalysis is the trimmed Gate MCP info_markettrend_get_technical_analysis view.
type TechnicalAnalysis struct {
	Symbol     string                 `json:"symbol"`
	Period     string                 `json:"period,omitempty"`
	Signal     string                 `json:"signal,omitempty"`
	Timeframes map[string]TimeframeTA `json:"timeframes,omitempty"`
}

func trimTechnicalAnalysis(m map[string]any) (TechnicalAnalysis, error) {
	var ta TechnicalAnalysis
	if err := decodeStruct(m, &ta); err != nil {
		return TechnicalAnalysis{}, err
	}
	return ta, nil
}

// LiquidationCluster represents a concentrated forced-liquidation liquidity magnet at a price level.
type LiquidationCluster struct {
	Price   float64 `json:"price"`
	USD     float64 `json:"usd"`
	DistPct float64 `json:"dist_pct,omitempty"`
}

// LiquidationHeatmapRaw stores the parsed latest-slice liquidation intensity by price level
// (compresses Gate's ~472KB raw heatmap payload into ~1KB in cache).
type LiquidationHeatmapRaw struct {
	Symbol      string               `json:"symbol"`
	Range       string               `json:"range,omitempty"`
	RefPrice    float64              `json:"ref_price,omitempty"`
	LatestSlice []LiquidationCluster `json:"latest_slice,omitempty"`
}

// LiquidationHeatmapSummary surfaces the top short-liquidation magnets above price
// and top long-liquidation magnets below price for surgical TP/SL and watchpoint placement.
type LiquidationHeatmapSummary struct {
	Symbol        string               `json:"symbol"`
	Range         string               `json:"range,omitempty"`
	RefPrice      float64              `json:"ref_price,omitempty"`
	ShortLiqAbove []LiquidationCluster `json:"short_liq_above,omitempty"`
	LongLiqBelow  []LiquidationCluster `json:"long_liq_below,omitempty"`
}

func trimLiquidationHeatmap(m map[string]any) (LiquidationHeatmapRaw, error) {
	var env struct {
		Symbol string `json:"symbol"`
		Range  string `json:"range"`
		Items  []struct {
			Range             string `json:"range"`
			PriceLevel        string `json:"price_level"`
			LiqAmountUSD      string `json:"liq_amount_usd"`
			PriceCandlesticks string `json:"price_candlesticks"`
		} `json:"items"`
	}
	if err := decodeStruct(m, &env); err != nil {
		return LiquidationHeatmapRaw{}, err
	}
	out := LiquidationHeatmapRaw{
		Symbol: strings.ToUpper(strings.TrimSpace(env.Symbol)),
		Range:  env.Range,
	}
	if len(env.Items) == 0 {
		return out, nil
	}
	item := env.Items[0]
	if out.Range == "" {
		out.Range = item.Range
	}
	var priceLevels []float64
	if strings.TrimSpace(item.PriceLevel) != "" {
		if err := json.Unmarshal([]byte(item.PriceLevel), &priceLevels); err != nil {
			return out, nil
		}
	}
	if len(priceLevels) == 0 || strings.TrimSpace(item.LiqAmountUSD) == "" {
		return out, nil
	}

	// Parse reference price from the last candlestick close if present: [[ts,o,h,l,c,v], ...]
	if strings.TrimSpace(item.PriceCandlesticks) != "" {
		var candles [][]json.RawMessage
		if err := json.Unmarshal([]byte(item.PriceCandlesticks), &candles); err == nil && len(candles) > 0 {
			last := candles[len(candles)-1]
			if len(last) >= 5 {
				var closeStr string
				if err := json.Unmarshal(last[4], &closeStr); err == nil {
					if v, err := strconv.ParseFloat(closeStr, 64); err == nil && v > 0 {
						out.RefPrice = v
					}
				} else {
					var v float64
					if err := json.Unmarshal(last[4], &v); err == nil && v > 0 {
						out.RefPrice = v
					}
				}
			}
		}
	}

	// liq_amount_usd is JSON string of [[time_idx, price_idx, usd], ...].
	// Keep ONLY the highest time_idx slice so we never retain stale history.
	var triplets [][]float64
	if err := json.Unmarshal([]byte(item.LiqAmountUSD), &triplets); err != nil || len(triplets) == 0 {
		return out, nil
	}
	maxTimeIdx := -1
	for _, tr := range triplets {
		if len(tr) >= 3 && int(tr[0]) > maxTimeIdx {
			maxTimeIdx = int(tr[0])
		}
	}
	if maxTimeIdx < 0 {
		return out, nil
	}
	byPriceIdx := make(map[int]float64)
	for _, tr := range triplets {
		if len(tr) < 3 || int(tr[0]) != maxTimeIdx {
			continue
		}
		pIdx := int(tr[1])
		usd := tr[2]
		if pIdx >= 0 && pIdx < len(priceLevels) && usd > 0 && !math.IsNaN(usd) && !math.IsInf(usd, 0) {
			byPriceIdx[pIdx] += usd
		}
	}
	clusters := make([]LiquidationCluster, 0, len(byPriceIdx))
	for pIdx, usd := range byPriceIdx {
		clusters = append(clusters, LiquidationCluster{
			Price: priceLevels[pIdx],
			USD:   math.Round(usd*100) / 100,
		})
	}
	sort.Slice(clusters, func(i, j int) bool { return clusters[i].USD > clusters[j].USD })
	if len(clusters) > 40 {
		clusters = clusters[:40]
	}
	out.LatestSlice = clusters
	return out, nil
}

// SummarizeLiquidationHeatmap splits cached liquidation clusters around currentPrice
// into the top 3 short-liquidation magnets above and top 3 long-liquidation magnets below.
func SummarizeLiquidationHeatmap(raw LiquidationHeatmapRaw, currentPrice float64) *LiquidationHeatmapSummary {
	ref := currentPrice
	if ref <= 0 {
		ref = raw.RefPrice
	}
	if ref <= 0 || len(raw.LatestSlice) == 0 {
		return nil
	}
	var above, below []LiquidationCluster
	for _, cl := range raw.LatestSlice {
		if cl.Price <= 0 || cl.USD <= 0 {
			continue
		}
		distPct := math.Round((cl.Price-ref)/ref*100*100) / 100
		if math.Abs(distPct) > 15 {
			continue // focus on actionable clusters within ±15% of current price
		}
		item := LiquidationCluster{Price: cl.Price, USD: cl.USD, DistPct: distPct}
		if cl.Price > ref {
			above = append(above, item)
		} else if cl.Price < ref {
			below = append(below, item)
		}
	}
	sort.Slice(above, func(i, j int) bool { return above[i].USD > above[j].USD })
	sort.Slice(below, func(i, j int) bool { return below[i].USD > below[j].USD })
	if len(above) > 3 {
		above = above[:3]
	}
	if len(below) > 3 {
		below = below[:3]
	}
	if len(above) == 0 && len(below) == 0 {
		return nil
	}
	return &LiquidationHeatmapSummary{
		Symbol:        raw.Symbol,
		Range:         raw.Range,
		RefPrice:      ref,
		ShortLiqAbove: above,
		LongLiqBelow:  below,
	}
}
