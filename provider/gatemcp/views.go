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

// NewsItem 裁剪视图：标题/链接/来源/发布时间/情绪标签（公告流无情绪标签与长正文）
type NewsItem struct {
	Title       string   `json:"title"`
	URL         string   `json:"url"`
	Source      string   `json:"source"`
	PublishedAt int64    `json:"published_at"`
	Sentiment   string   `json:"sentiment,omitempty"`
	ImpactLevel int      `json:"impact_level,omitempty"`
	TotalScore  float64  `json:"total_score,omitempty"`
	Tickers     []string `json:"tickers,omitempty"`
	Summary     string   `json:"summary,omitempty"`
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
	Text       string    `json:"text"`
	Metadata   struct {
		Title      string  `json:"title"`
		URL        string  `json:"url"`
		Platform   string  `json:"platform"`
		TotalScore float64 `json:"total_score"`
		Labels     struct {
			Sentiment   string   `json:"sentiment"`
			ImpactLevel int      `json:"impact_level"`
			Tickers     []string `json:"tickers"`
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
		summary := capMCPString(it.Text, 160)
		items = append(items, NewsItem{
			Title:       it.Metadata.Title,
			URL:         it.Metadata.URL,
			Source:      it.Metadata.Platform,
			PublishedAt: int64(it.CreateTime),
			Sentiment:   it.Metadata.Labels.Sentiment,
			ImpactLevel: it.Metadata.Labels.ImpactLevel,
			TotalScore:  it.Metadata.TotalScore,
			Tickers:     it.Metadata.Labels.Tickers,
			Summary:     summary,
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

func capMCPString(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if s == "" || maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "…"
}

func roundMCPFloat(v float64, decimals int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	pow := math.Pow10(decimals)
	return math.Round(v*pow) / pow
}

// HotTopic is a compressed 4h cross-platform social narrative theme from news_feed_get_hot_topics.
type HotTopic struct {
	TopicKey       string   `json:"topic_key"`
	Direction      string   `json:"direction,omitempty"` // up | down | neutral
	Summary        string   `json:"summary"`
	InfluenceScore float64  `json:"influence_score,omitempty"`
	SentimentScore float64  `json:"sentiment_score,omitempty"`
	PostCount      int      `json:"post_count,omitempty"`
	EngagementSum  int      `json:"engagement_sum,omitempty"`
	Platforms      []string `json:"platforms,omitempty"`
}

func trimHotTopics(m map[string]any) ([]HotTopic, error) {
	var raw struct {
		Topics []struct {
			TopicKey            string   `json:"topic_key"`
			Direction           string   `json:"direction"`
			Summary             string   `json:"summary"`
			TopicTitles         []string `json:"topic_titles"`
			TopicInfluenceScore float64  `json:"topic_influence_score"`
			SentimentScore      float64  `json:"sentiment_score"`
			PostCount           int      `json:"post_count"`
			EngagementSum       int      `json:"engagement_sum"`
			Platforms           []string `json:"platforms"`
		} `json:"topics"`
	}
	if err := decodeStruct(m, &raw); err != nil {
		return nil, err
	}
	out := make([]HotTopic, 0, len(raw.Topics))
	for _, t := range raw.Topics {
		summary := capMCPString(t.Summary, 200)
		if summary == "" && len(t.TopicTitles) > 0 {
			summary = capMCPString(t.TopicTitles[0], 200)
		}
		if summary == "" && t.TopicKey == "" {
			continue
		}
		out = append(out, HotTopic{
			TopicKey:       strings.TrimSpace(t.TopicKey),
			Direction:      strings.ToLower(strings.TrimSpace(t.Direction)),
			Summary:        summary,
			InfluenceScore: roundMCPFloat(t.TopicInfluenceScore, 2),
			SentimentScore: roundMCPFloat(t.SentimentScore, 3),
			PostCount:      t.PostCount,
			EngagementSum:  t.EngagementSum,
			Platforms:      t.Platforms,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].InfluenceScore > out[j].InfluenceScore })
	if len(out) > 4 {
		out = out[:4]
	}
	return out, nil
}

// MentionPlatformStat captures per-platform social mention growth.
type MentionPlatformStat struct {
	Platform       string  `json:"platform"`
	CurrentCount   int     `json:"current_count"`
	GrowthRate     float64 `json:"growth_rate"`
	SentimentScore float64 `json:"sentiment_score"`
}

// MentionBurst summarizes 24h viral social attention surge from news_feed_get_mention_burst.
type MentionBurst struct {
	Coin               string                `json:"coin"`
	Window             string                `json:"window,omitempty"`
	IsBurst            bool                  `json:"is_burst"`
	CurrentMentions    int                   `json:"current_mentions"`
	PreviousMentions   int                   `json:"previous_mentions"`
	GrowthRate         float64               `json:"growth_rate"`
	SentimentDirection string                `json:"sentiment_direction,omitempty"`
	Platforms          []MentionPlatformStat `json:"platforms,omitempty"`
}

func trimMentionBurst(m map[string]any) (MentionBurst, error) {
	var raw struct {
		Coin               string  `json:"coin"`
		Window             string  `json:"window"`
		IsBurst            bool    `json:"is_burst"`
		CurrentMentions    int     `json:"current_mention_count"`
		PreviousMentions   int     `json:"previous_mention_count"`
		GrowthRate         float64 `json:"growth_rate"`
		SentimentDirection string  `json:"sentiment_direction"`
		PlatformBreakdown  []struct {
			Platform       string  `json:"platform"`
			CurrentCount   int     `json:"current_mention_count"`
			GrowthRate     float64 `json:"growth_rate"`
			SentimentScore float64 `json:"sentiment_score"`
		} `json:"platform_breakdown"`
	}
	if err := decodeStruct(m, &raw); err != nil {
		return MentionBurst{}, err
	}
	out := MentionBurst{
		Coin:               strings.ToUpper(strings.TrimSpace(raw.Coin)),
		Window:             strings.TrimSpace(raw.Window),
		IsBurst:            raw.IsBurst,
		CurrentMentions:    raw.CurrentMentions,
		PreviousMentions:   raw.PreviousMentions,
		GrowthRate:         roundMCPFloat(raw.GrowthRate, 3),
		SentimentDirection: strings.ToLower(strings.TrimSpace(raw.SentimentDirection)),
	}
	for _, p := range raw.PlatformBreakdown {
		if strings.TrimSpace(p.Platform) == "" {
			continue
		}
		out.Platforms = append(out.Platforms, MentionPlatformStat{
			Platform:       strings.TrimSpace(p.Platform),
			CurrentCount:   p.CurrentCount,
			GrowthRate:     roundMCPFloat(p.GrowthRate, 3),
			SentimentScore: roundMCPFloat(p.SentimentScore, 3),
		})
	}
	return out, nil
}

// MarketMoveReport captures a short-window price-move attribution report explaining why price moved.
type MarketMoveReport struct {
	ReportID       string  `json:"report_id,omitempty"`
	Symbol         string  `json:"symbol"`
	Direction      string  `json:"direction,omitempty"` // up | down
	EventTime      string  `json:"event_time,omitempty"`
	PriceChangePct float64 `json:"price_change_pct,omitempty"`
	ZPrice         float64 `json:"z_price,omitempty"`
	TriggerLabel   string  `json:"trigger_label,omitempty"`
	Title          string  `json:"title"`
	Summary        string  `json:"summary,omitempty"`
}

func trimMarketMoveReports(m map[string]any) ([]MarketMoveReport, error) {
	var raw struct {
		Reports []struct {
			ReportID       string  `json:"report_id"`
			Symbol         string  `json:"symbol"`
			Direction      string  `json:"direction"`
			EventTime      string  `json:"event_time"`
			PriceChangePct float64 `json:"price_change_pct"`
			ZPrice         float64 `json:"z_price"`
			TriggerLabel   string  `json:"trigger_label"`
			Title          string  `json:"title"`
			Summary        string  `json:"summary"`
		} `json:"reports"`
	}
	if err := decodeStruct(m, &raw); err != nil {
		return nil, err
	}
	out := make([]MarketMoveReport, 0, len(raw.Reports))
	for _, r := range raw.Reports {
		title := capMCPString(r.Title, 120)
		summary := capMCPString(r.Summary, 220)
		if title == "" && summary == "" {
			continue
		}
		out = append(out, MarketMoveReport{
			ReportID:       strings.TrimSpace(r.ReportID),
			Symbol:         strings.ToUpper(strings.TrimSpace(r.Symbol)),
			Direction:      strings.ToLower(strings.TrimSpace(r.Direction)),
			EventTime:      strings.TrimSpace(r.EventTime),
			PriceChangePct: roundMCPFloat(r.PriceChangePct, 3),
			ZPrice:         roundMCPFloat(r.ZPrice, 2),
			TriggerLabel:   strings.TrimSpace(r.TriggerLabel),
			Title:          title,
			Summary:        summary,
		})
	}
	if len(out) > 3 {
		out = out[:3]
	}
	return out, nil
}

// MacroIndicatorValue captures one macro indicator snapshot.
type MacroIndicatorValue struct {
	Value     float64 `json:"value"`
	Unit      string  `json:"unit,omitempty"`
	Reference string  `json:"reference,omitempty"`
	Trend     string  `json:"trend,omitempty"`
}

// MacroEvent captures an upcoming high-impact economic release (CPI, PPI, FOMC, NFP, GDP).
type MacroEvent struct {
	EventName string  `json:"event_name"`
	EventType string  `json:"event_type,omitempty"`
	EventDate string  `json:"event_date"`
	EventTime string  `json:"event_time,omitempty"`
	Status    string  `json:"status,omitempty"`
	DaysAway  float64 `json:"days_away,omitempty"`
	Imminent  bool    `json:"imminent,omitempty"` // true when within 48 hours
}

// MacroContext combines key US macro indicators with upcoming economic release event risk.
type MacroContext struct {
	SnapshotTime     string               `json:"snapshot_time,omitempty"`
	FedFundsRate     *MacroIndicatorValue `json:"fed_funds_rate,omitempty"`
	CPI              *MacroIndicatorValue `json:"cpi,omitempty"`
	UnemploymentRate *MacroIndicatorValue `json:"unemployment_rate,omitempty"`
	NonfarmPayroll   *MacroIndicatorValue `json:"nonfarm_payroll,omitempty"`
	GDPGrowth        *MacroIndicatorValue `json:"gdp_growth,omitempty"`
	UpcomingEvents   []MacroEvent         `json:"upcoming_events,omitempty"`
	HasImminentEvent bool                 `json:"has_imminent_event,omitempty"`
}

func parseMacroDate(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02T15:04:05.000-0700",
		"2006-01-02T15:04:05.000+0000",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	if len(s) >= 10 {
		if t, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func trimMacroContext(summaryMap, calendarMap map[string]any, now time.Time) (MacroContext, error) {
	var out MacroContext
	seenEvents := make(map[string]bool)

	addEvent := func(name, evType, dateStr, evTime, status string) {
		name = capMCPString(name, 96)
		if name == "" {
			return
		}
		if t, ok := parseMacroDate(dateStr); ok {
			days := t.Sub(now).Hours() / 24.0
			if days < -0.5 {
				return // skip past events
			}
			dateNorm := t.Format("2006-01-02")
			key := strings.ToLower(name) + "|" + dateNorm
			if seenEvents[key] {
				return
			}
			seenEvents[key] = true
			imminent := days <= 2.0
			if imminent {
				out.HasImminentEvent = true
			}
			out.UpcomingEvents = append(out.UpcomingEvents, MacroEvent{
				EventName: name,
				EventType: strings.TrimSpace(evType),
				EventDate: dateNorm,
				EventTime: strings.TrimSpace(evTime),
				Status:    strings.TrimSpace(status),
				DaysAway:  roundMCPFloat(math.Max(0, days), 1),
				Imminent:  imminent,
			})
		}
	}

	if len(summaryMap) > 0 {
		var raw struct {
			SnapshotTime string                         `json:"snapshot_time"`
			Indicators   map[string]MacroIndicatorValue `json:"indicators"`
			NextEvents   []struct {
				EventName string `json:"event_name"`
				EventType string `json:"event_type"`
				EventDate string `json:"event_date"`
				EventTime string `json:"event_time"`
				Status    string `json:"status"`
			} `json:"next_events"`
		}
		if err := decodeStruct(summaryMap, &raw); err == nil {
			out.SnapshotTime = strings.TrimSpace(raw.SnapshotTime)
			if v, ok := raw.Indicators["federal_funds_rate"]; ok {
				cp := v
				out.FedFundsRate = &cp
			}
			if v, ok := raw.Indicators["cpi_yoy"]; ok {
				cp := v
				out.CPI = &cp
			}
			if v, ok := raw.Indicators["unemployment_rate"]; ok {
				cp := v
				out.UnemploymentRate = &cp
			}
			if v, ok := raw.Indicators["nonfarm_payroll"]; ok {
				cp := v
				out.NonfarmPayroll = &cp
			}
			if v, ok := raw.Indicators["gdp_growth"]; ok {
				cp := v
				out.GDPGrowth = &cp
			}
			for _, ev := range raw.NextEvents {
				addEvent(ev.EventName, ev.EventType, ev.EventDate, ev.EventTime, ev.Status)
			}
		}
	}

	if len(calendarMap) > 0 {
		var raw struct {
			Items []struct {
				EventName string `json:"event_name"`
				EventType string `json:"event_type"`
				EventDate string `json:"event_date"`
				EventTime string `json:"event_time"`
				Status    string `json:"status"`
			} `json:"items"`
		}
		if err := decodeStruct(calendarMap, &raw); err == nil {
			for _, ev := range raw.Items {
				addEvent(ev.EventName, ev.EventType, ev.EventDate, ev.EventTime, ev.Status)
			}
		}
	}

	sort.Slice(out.UpcomingEvents, func(i, j int) bool {
		return out.UpcomingEvents[i].DaysAway < out.UpcomingEvents[j].DaysAway
	})
	if len(out.UpcomingEvents) > 5 {
		out.UpcomingEvents = out.UpcomingEvents[:5]
	}
	return out, nil
}

// InstitutionalMetrics summarizes BTC/ETH ETF and CFTC institutional positioning.
type InstitutionalMetrics struct {
	Asset             string   `json:"asset"`
	PartDate          string   `json:"part_date,omitempty"`
	ETFNetInflowUSD   *float64 `json:"etf_net_inflow_usd,omitempty"`
	ETFValueTradedUSD float64  `json:"etf_value_traded_usd,omitempty"`
	ETFTotalAssetsUSD float64  `json:"etf_total_assets_usd,omitempty"`
	CFTCOIWeeklyUSD   float64  `json:"cftc_oi_weekly_usd,omitempty"`
	Signal            string   `json:"signal,omitempty"`
	DataStatus        string   `json:"data_status,omitempty"`
}

func trimInstitutionalMetrics(m map[string]any) (InstitutionalMetrics, error) {
	var raw struct {
		Asset  string `json:"asset"`
		Assets []struct {
			Asset  string `json:"asset"`
			Latest struct {
				PartDate         string   `json:"part_date"`
				ETFNetInflowUSD  *float64 `json:"etf_net_inflow_usd"`
				ETFValueTraded   float64  `json:"etf_value_traded_usd"`
				ETFTotalAssets   float64  `json:"etf_total_assets_usd"`
				CFTCOIWeeklyUSD  float64  `json:"cftc_oi_weekly_underlying_amount"`
				ChannelSignal    string   `json:"institutional_channel_signal"`
				DataStatus       string   `json:"data_status"`
			} `json:"latest"`
		} `json:"assets"`
	}
	if err := decodeStruct(m, &raw); err != nil {
		return InstitutionalMetrics{}, err
	}
	out := InstitutionalMetrics{Asset: strings.ToUpper(strings.TrimSpace(raw.Asset))}
	if len(raw.Assets) > 0 {
		a := raw.Assets[0]
		if a.Asset != "" {
			out.Asset = strings.ToUpper(strings.TrimSpace(a.Asset))
		}
		out.PartDate = strings.TrimSpace(a.Latest.PartDate)
		out.ETFNetInflowUSD = a.Latest.ETFNetInflowUSD
		out.ETFValueTradedUSD = roundMCPFloat(a.Latest.ETFValueTraded, 2)
		out.ETFTotalAssetsUSD = roundMCPFloat(a.Latest.ETFTotalAssets, 2)
		out.CFTCOIWeeklyUSD = roundMCPFloat(a.Latest.CFTCOIWeeklyUSD, 2)
		out.Signal = strings.TrimSpace(a.Latest.ChannelSignal)
		out.DataStatus = strings.TrimSpace(a.Latest.DataStatus)
	}
	return out, nil
}

// ExchangeReserves summarizes Gate reserve inflows/outflows for an asset (positive change = deposit/sell pressure; negative = withdrawal/accumulation).
type ExchangeReserves struct {
	Exchange      string  `json:"exchange"`
	Asset         string  `json:"asset"`
	ReserveAmount float64 `json:"reserve_amount,omitempty"`
	Change24h     float64 `json:"change_24h,omitempty"`
	Change24hPct  float64 `json:"change_24h_pct,omitempty"`
	Change7dPct   float64 `json:"change_7d_pct,omitempty"`
	Change30dPct  float64 `json:"change_30d_pct,omitempty"`
	ReserveRatio  float64 `json:"reserve_ratio,omitempty"`
	FlowBias      string  `json:"flow_bias,omitempty"` // inflow_pressure | outflow_accumulation | neutral
	UpdatedAt     string  `json:"updated_at,omitempty"`
}

func trimExchangeReserves(m map[string]any) (ExchangeReserves, error) {
	var raw struct {
		Exchange string `json:"exchange"`
		Asset    string `json:"asset"`
		Items    []struct {
			ExchangeName  string  `json:"exchange_name"`
			Asset         string  `json:"asset"`
			ReserveAmount float64 `json:"reserve_amount"`
			Change24h     float64 `json:"change_24h"`
			Change24hPct  float64 `json:"change_24h_pct"`
			Change7dPct   float64 `json:"change_7d_pct"`
			Change30dPct  float64 `json:"change_30d_pct"`
			PartHour      string  `json:"part_hour"`
			PoR           struct {
				ExchangeReserveAmount float64 `json:"exchange_reserve_amount"`
				ReserveRatio          float64 `json:"reserve_ratio"`
			} `json:"por"`
		} `json:"items"`
	}
	if err := decodeStruct(m, &raw); err != nil {
		return ExchangeReserves{}, err
	}
	out := ExchangeReserves{
		Exchange: strings.TrimSpace(raw.Exchange),
		Asset:    strings.ToUpper(strings.TrimSpace(raw.Asset)),
	}
	if len(raw.Items) > 0 {
		it := raw.Items[0]
		if it.ExchangeName != "" {
			out.Exchange = it.ExchangeName
		}
		if it.Asset != "" {
			out.Asset = strings.ToUpper(strings.TrimSpace(it.Asset))
		}
		out.ReserveAmount = it.ReserveAmount
		if out.ReserveAmount <= 0 {
			out.ReserveAmount = it.PoR.ExchangeReserveAmount
		}
		out.Change24h = roundMCPFloat(it.Change24h, 4)
		out.Change24hPct = roundMCPFloat(it.Change24hPct, 2)
		out.Change7dPct = roundMCPFloat(it.Change7dPct, 2)
		out.Change30dPct = roundMCPFloat(it.Change30dPct, 2)
		out.ReserveRatio = roundMCPFloat(it.PoR.ReserveRatio, 2)
		out.UpdatedAt = strings.TrimSpace(it.PartHour)
		switch {
		case out.Change24hPct >= 1.5:
			out.FlowBias = "inflow_pressure"
		case out.Change24hPct <= -1.5:
			out.FlowBias = "outflow_accumulation"
		default:
			out.FlowBias = "neutral"
		}
	}
	return out, nil
}
