package gatemcp

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"
)

// 工具调用参数为 `docs/research/gate/evidence/` 探针定稿：
// - news 仅传 coin 不传 query（query 任何取值实测全空）
// - 一次拉满 50（探针实测可用），按请求切片，缓存不按 limit 分键
const (
	overviewTTL      = 5 * time.Minute
	newsTTL          = 15 * time.Minute
	coinNewsTTL      = 10 * time.Minute
	gateAnncsTTL     = 10 * time.Minute
	techAnalysisTTL  = 5 * time.Minute
	liqHeatmapTTL    = 5 * time.Minute
	hotTopicsTTL     = 5 * time.Minute
	mentionBurstTTL  = 5 * time.Minute
	moveReportsTTL   = 5 * time.Minute
	macroTTL         = 30 * time.Minute
	institutionalTTL = 30 * time.Minute
	reservesTTL      = 15 * time.Minute

	newsTool          = "news_feed_search_news"
	announcementsTool = "news_feed_get_exchange_announcements"
	sentimentTool     = "news_feed_get_social_sentiment"
	hotTopicsTool     = "news_feed_get_hot_topics"
	mentionBurstTool  = "news_feed_get_mention_burst"
	moveReportsTool   = "news_events_list_market_move_reports"
	overviewTool      = "info_marketsnapshot_get_market_overview"
	techAnalysisTool  = "info_markettrend_get_technical_analysis"
	liqHeatmapTool    = "info_platformmetrics_get_liquidation_heatmap"
	macroSummaryTool  = "info_macro_get_macro_summary"
	econCalendarTool  = "info_macro_get_economic_calendar"
	institutionalTool = "info_marketsnapshot_get_institutional_metrics"
	exchReservesTool  = "info_platformmetrics_get_exchange_reserves"

	fetchNewsLimit = 50
	fetchAnnLimit  = 50

	defaultNewsCoin = "BTC"
)

var coinPattern = regexp.MustCompile(`^[A-Za-z0-9]{1,16}$`)

// ValidCoin 校验 coin 参数（handler 层用；非法值应在入口 400）
func ValidCoin(coin string) bool {
	return coinPattern.MatchString(coin)
}

// NormalizeCoin 规范化 coin 参数（大写、去空白）
func NormalizeCoin(coin string) string {
	return strings.ToUpper(strings.TrimSpace(coin))
}

func (c *Client) fetchOverview(ctx context.Context) (MarketOverview, error) {
	m, err := c.callTool(ctx, kindInfo, overviewTool, map[string]any{})
	if err != nil {
		return MarketOverview{}, err
	}
	ov, err := trimOverview(m)
	if err != nil {
		return MarketOverview{}, upstreamErr(err)
	}
	// 恐惧贪婪 24h 变化的样本点：每次真实刷新追加（缓存命中不追加）
	c.fgHistory.add(time.Now(), ov.FearGreedIndex)
	return ov, nil
}

func (c *Client) fetchNews(ctx context.Context) ([]NewsItem, error) {
	m, err := c.callTool(ctx, kindNews, newsTool, map[string]any{
		"coin":    defaultNewsCoin,
		"sort_by": "time",
		"limit":   fetchNewsLimit,
	})
	if err != nil {
		return nil, err
	}
	items, err := trimNewsItems(m)
	if err != nil {
		return nil, upstreamErr(err)
	}
	return items, nil
}

func (c *Client) fetchGateAnnouncements(ctx context.Context) ([]NewsItem, error) {
	m, err := c.callTool(ctx, kindNews, announcementsTool, map[string]any{
		"exchange": "gate",
		"limit":    20,
	})
	if err != nil {
		return nil, err
	}
	items, err := trimAnnouncements(m)
	if err != nil {
		return nil, upstreamErr(err)
	}
	return items, nil
}

func (c *Client) fetchMacroContext(ctx context.Context) (MacroContext, error) {
	var (
		sumMap map[string]any
		sumErr error
		calMap map[string]any
		calErr error
		wg     sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		sumMap, sumErr = c.callTool(ctx, kindInfo, macroSummaryTool, map[string]any{})
	}()
	go func() {
		defer wg.Done()
		calMap, calErr = c.callTool(ctx, kindInfo, econCalendarTool, map[string]any{"size": 8})
	}()
	wg.Wait()
	if sumErr != nil && calErr != nil {
		return MacroContext{}, sumErr
	}
	mc, err := trimMacroContext(sumMap, calMap, time.Now().UTC())
	if err != nil {
		return MacroContext{}, upstreamErr(err)
	}
	return mc, nil
}

func (c *Client) fetchAnnouncements(ctx context.Context) ([]NewsItem, error) {
	m, err := c.callTool(ctx, kindNews, announcementsTool, map[string]any{
		"limit": fetchAnnLimit,
	})
	if err != nil {
		return nil, err
	}
	items, err := trimAnnouncements(m)
	if err != nil {
		return nil, upstreamErr(err)
	}
	return items, nil
}

func (c *Client) newSentimentEntry(coin string) *cacheEntry[Sentiment] {
	return &cacheEntry[Sentiment]{
		name: "sentiment:" + coin,
		ttl:  newsTTL,
		fetch: func(ctx context.Context) (Sentiment, error) {
			m, err := c.callTool(ctx, kindNews, sentimentTool, map[string]any{"coin": coin})
			if err != nil {
				return Sentiment{}, err
			}
			s, err := trimSentiment(m)
			if err != nil {
				return Sentiment{}, upstreamErr(err)
			}
			return s, nil
		},
	}
}

// MarketOverview 市场总览（TTL 5min；含恐惧贪婪字段）
func (c *Client) MarketOverview(ctx context.Context) (*MarketOverview, error) {
	snap, err := c.OverviewSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	ov := snap.Value
	return &ov, nil
}

// FearGreed 恐惧贪婪（从 overview 缓存切片，零额外上游调用）；
// change_24h 由进程内 25h 历史环派生，冷启动不足 24h 为 null。
func (c *Client) FearGreed(ctx context.Context) (*FearGreed, error) {
	snap, err := c.FearGreedSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	fg := snap.Value
	return &fg, nil
}

// OverviewSnapshot returns the cached overview with its fetch time and TTL.
func (c *Client) OverviewSnapshot(ctx context.Context) (Snapshot[MarketOverview], error) {
	return snapshot(ctx, c.overview)
}

// FearGreedSnapshot returns the derived fear & greed view with the overview's
// fetch time and TTL.
func (c *Client) FearGreedSnapshot(ctx context.Context) (Snapshot[FearGreed], error) {
	snap, err := c.OverviewSnapshot(ctx)
	if err != nil {
		return Snapshot[FearGreed]{}, err
	}
	v := snap.Value
	fg := FearGreed{
		Value:     v.FearGreedIndex,
		Label:     v.FearGreedLabel,
		UpdatedAt: v.UpdatedAt,
	}
	if ch, ok := c.fgHistory.change24h(time.Now(), v.FearGreedIndex); ok {
		fg.Change24h = &ch
	}
	if t, ok := c.fgHistory.first(); ok {
		fg.FirstSeenAt = &t
	}
	return Snapshot[FearGreed]{Value: fg, At: snap.At, TTL: snap.TTL}, nil
}

// News BTC 新闻 top limit（上游一次拉满 50，此处切片；limit ≤ 0 返回空）
func (c *Client) News(ctx context.Context, limit int) ([]NewsItem, error) {
	snap, err := c.NewsSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	v := snap.Value
	if limit < 0 {
		limit = 0
	}
	if limit > len(v) {
		limit = len(v)
	}
	return v[:limit], nil
}

// Announcements 市场级公告/标题 top limit
func (c *Client) Announcements(ctx context.Context, limit int) ([]NewsItem, error) {
	snap, err := c.AnnouncementsSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	v := snap.Value
	if limit < 0 {
		limit = 0
	}
	if limit > len(v) {
		limit = len(v)
	}
	return v[:limit], nil
}

// SocialSentiment 社交情绪（coin 必传，已规范化；按 coin 分键缓存）
func (c *Client) SocialSentiment(ctx context.Context, coin string) (*Sentiment, error) {
	snap, err := c.SentimentSnapshot(ctx, coin)
	if err != nil {
		return nil, err
	}
	s := snap.Value
	return &s, nil
}

// NewsSnapshot returns the cached BTC news list with its fetch time and TTL.
func (c *Client) NewsSnapshot(ctx context.Context) (Snapshot[[]NewsItem], error) {
	return snapshot(ctx, c.news)
}

// AnnouncementsSnapshot returns the cached market announcements with their
// fetch time and TTL.
func (c *Client) AnnouncementsSnapshot(ctx context.Context) (Snapshot[[]NewsItem], error) {
	return snapshot(ctx, c.anncs)
}

// GateAnnouncementsSnapshot returns the cached Gate official announcements
// with their fetch time and TTL.
func (c *Client) GateAnnouncementsSnapshot(ctx context.Context) (Snapshot[[]NewsItem], error) {
	return snapshot(ctx, c.gateAnncs)
}

// SentimentSnapshot returns the cached social sentiment for coin with its
// fetch time and TTL.
func (c *Client) SentimentSnapshot(ctx context.Context, coin string) (Snapshot[Sentiment], error) {
	return snapshot(ctx, c.sentiment.entry(NormalizeCoin(coin)))
}

func (c *Client) newCoinNewsEntry(coin string) *cacheEntry[[]NewsItem] {
	return &cacheEntry[[]NewsItem]{
		name: "news:" + coin,
		ttl:  coinNewsTTL,
		fetch: func(ctx context.Context) ([]NewsItem, error) {
			m, err := c.callTool(ctx, kindNews, newsTool, map[string]any{
				"coin":    coin,
				"sort_by": "time",
				"limit":   10,
			})
			if err != nil {
				return nil, err
			}
			items, err := trimNewsItems(m)
			if err != nil {
				return nil, upstreamErr(err)
			}
			return items, nil
		},
	}
}

func (c *Client) newHotTopicsEntry(coin string) *cacheEntry[[]HotTopic] {
	return &cacheEntry[[]HotTopic]{
		name: "hot_topics:" + coin,
		ttl:  hotTopicsTTL,
		fetch: func(ctx context.Context) ([]HotTopic, error) {
			m, err := c.callTool(ctx, kindNews, hotTopicsTool, map[string]any{
				"coin":  coin,
				"limit": 4,
			})
			if err != nil {
				return nil, err
			}
			items, err := trimHotTopics(m)
			if err != nil {
				return nil, upstreamErr(err)
			}
			return items, nil
		},
	}
}

func (c *Client) newMentionBurstEntry(coin string) *cacheEntry[MentionBurst] {
	return &cacheEntry[MentionBurst]{
		name: "mention_burst:" + coin,
		ttl:  mentionBurstTTL,
		fetch: func(ctx context.Context) (MentionBurst, error) {
			m, err := c.callTool(ctx, kindNews, mentionBurstTool, map[string]any{
				"coin": coin,
			})
			if err != nil {
				return MentionBurst{}, err
			}
			b, err := trimMentionBurst(m)
			if err != nil {
				return MentionBurst{}, upstreamErr(err)
			}
			return b, nil
		},
	}
}

func (c *Client) newMoveReportsEntry(coin string) *cacheEntry[[]MarketMoveReport] {
	return &cacheEntry[[]MarketMoveReport]{
		name: "move_reports:" + coin,
		ttl:  moveReportsTTL,
		fetch: func(ctx context.Context) ([]MarketMoveReport, error) {
			now := time.Now().UTC()
			start := now.Add(-48 * time.Hour).Format(time.RFC3339)
			end := now.Format(time.RFC3339)
			m, err := c.callTool(ctx, kindNews, moveReportsTool, map[string]any{
				"symbol":     coin,
				"start_time": start,
				"end_time":   end,
				"limit":      3,
			})
			if err != nil {
				return nil, err
			}
			items, err := trimMarketMoveReports(m)
			if err != nil {
				return nil, upstreamErr(err)
			}
			return items, nil
		},
	}
}

func (c *Client) newInstitutionalMetricsEntry(coin string) *cacheEntry[InstitutionalMetrics] {
	return &cacheEntry[InstitutionalMetrics]{
		name: "institutional:" + coin,
		ttl:  institutionalTTL,
		fetch: func(ctx context.Context) (InstitutionalMetrics, error) {
			m, err := c.callTool(ctx, kindInfo, institutionalTool, map[string]any{
				"asset":   coin,
				"channel": "all",
				"limit":   3,
			})
			if err != nil {
				return InstitutionalMetrics{}, err
			}
			im, err := trimInstitutionalMetrics(m)
			if err != nil {
				return InstitutionalMetrics{}, upstreamErr(err)
			}
			return im, nil
		},
	}
}

func (c *Client) newExchangeReservesEntry(coin string) *cacheEntry[ExchangeReserves] {
	return &cacheEntry[ExchangeReserves]{
		name: "reserves:" + coin,
		ttl:  reservesTTL,
		fetch: func(ctx context.Context) (ExchangeReserves, error) {
			m, err := c.callTool(ctx, kindInfo, exchReservesTool, map[string]any{
				"exchange":      "gate",
				"asset":         coin,
				"scope":         "full",
				"include_flows": true,
				"limit":         1,
			})
			if err != nil {
				return ExchangeReserves{}, err
			}
			er, err := trimExchangeReserves(m)
			if err != nil {
				return ExchangeReserves{}, upstreamErr(err)
			}
			return er, nil
		},
	}
}

func (c *Client) newTechnicalAnalysisEntry(coin string) *cacheEntry[TechnicalAnalysis] {
	return &cacheEntry[TechnicalAnalysis]{
		name: "ta:" + coin,
		ttl:  techAnalysisTTL,
		fetch: func(ctx context.Context) (TechnicalAnalysis, error) {
			m, err := c.callTool(ctx, kindInfo, techAnalysisTool, map[string]any{
				"symbol": coin,
			})
			if err != nil {
				return TechnicalAnalysis{}, err
			}
			ta, err := trimTechnicalAnalysis(m)
			if err != nil {
				return TechnicalAnalysis{}, upstreamErr(err)
			}
			return ta, nil
		},
	}
}

func (c *Client) newLiquidationHeatmapEntry(coin string) *cacheEntry[LiquidationHeatmapRaw] {
	return &cacheEntry[LiquidationHeatmapRaw]{
		name: "liq_heatmap:" + coin,
		ttl:  liqHeatmapTTL,
		fetch: func(ctx context.Context) (LiquidationHeatmapRaw, error) {
			m, err := c.callTool(ctx, kindInfo, liqHeatmapTool, map[string]any{
				"symbol": coin,
			})
			if err != nil {
				return LiquidationHeatmapRaw{}, err
			}
			hm, err := trimLiquidationHeatmap(m)
			if err != nil {
				return LiquidationHeatmapRaw{}, upstreamErr(err)
			}
			return hm, nil
		},
	}
}

// NewsByCoin returns coin-specific news headlines from Gate MCP (/mcp/news, cached 10m per coin).
// For BTC it reuses the shared News cache (zero extra upstream calls).
func (c *Client) NewsByCoin(ctx context.Context, coin string, limit int) ([]NewsItem, error) {
	coin = NormalizeCoin(coin)
	if coin == "" || coin == defaultNewsCoin {
		return c.News(ctx, limit)
	}
	v, _, err := c.coinNews.entry(coin).get(ctx)
	if err != nil {
		return nil, err
	}
	if limit < 0 {
		limit = 0
	}
	if limit > len(v) {
		limit = len(v)
	}
	return v[:limit], nil
}

// TechnicalAnalysis fetches multi-timeframe TA ratings (ADX, CCI, WR, SAR, MA/MACD/RSI zones) from /mcp/info.
func (c *Client) TechnicalAnalysis(ctx context.Context, coin string) (*TechnicalAnalysis, error) {
	coin = NormalizeCoin(coin)
	v, _, err := c.techAnalysis.entry(coin).get(ctx)
	if err != nil {
		return nil, err
	}
	out := v
	return &out, nil
}

// LiquidationHeatmap fetches and compresses Gate's liquidation heatmap around currentPrice.
func (c *Client) LiquidationHeatmap(ctx context.Context, coin string, currentPrice float64) (*LiquidationHeatmapSummary, error) {
	coin = NormalizeCoin(coin)
	v, _, err := c.liqHeatmap.entry(coin).get(ctx)
	if err != nil {
		return nil, err
	}
	return SummarizeLiquidationHeatmap(v, currentPrice), nil
}

// GateAnnouncements returns official Gate exchange announcements (listings, delistings, maintenance).
func (c *Client) GateAnnouncements(ctx context.Context, limit int) ([]NewsItem, error) {
	snap, err := c.GateAnnouncementsSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	v := snap.Value
	if limit < 0 {
		limit = 0
	}
	if limit > len(v) {
		limit = len(v)
	}
	return v[:limit], nil
}

// HotTopics returns the top 4h synthesized social discussion themes for coin (direction, influence, sentiment).
func (c *Client) HotTopics(ctx context.Context, coin string, limit int) ([]HotTopic, error) {
	coin = NormalizeCoin(coin)
	snap, err := c.HotTopicsSnapshot(ctx, coin)
	if err != nil {
		return nil, err
	}
	v := snap.Value
	if limit <= 0 || limit > len(v) {
		limit = len(v)
	}
	return v[:limit], nil
}

// MentionBurst returns 24h multi-platform social mention surge metrics for coin.
func (c *Client) MentionBurst(ctx context.Context, coin string) (*MentionBurst, error) {
	coin = NormalizeCoin(coin)
	snap, err := c.MentionBurstSnapshot(ctx, coin)
	if err != nil {
		return nil, err
	}
	out := snap.Value
	return &out, nil
}

// HotTopicsSnapshot returns the cached social hot topics for coin with their
// fetch time and TTL.
func (c *Client) HotTopicsSnapshot(ctx context.Context, coin string) (Snapshot[[]HotTopic], error) {
	return snapshot(ctx, c.hotTopics.entry(NormalizeCoin(coin)))
}

// MentionBurstSnapshot returns the cached mention anomaly for coin with its
// fetch time and TTL.
func (c *Client) MentionBurstSnapshot(ctx context.Context, coin string) (Snapshot[MentionBurst], error) {
	return snapshot(ctx, c.mentionBurst.entry(NormalizeCoin(coin)))
}

// MarketMoveReports returns recent 15m/short-window price-move attribution reports explaining why price moved.
func (c *Client) MarketMoveReports(ctx context.Context, coin string, limit int) ([]MarketMoveReport, error) {
	coin = NormalizeCoin(coin)
	v, _, err := c.moveReports.entry(coin).get(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > len(v) {
		limit = len(v)
	}
	return v[:limit], nil
}

// MacroContext returns key US macro indicators and upcoming high-impact release calendar (CPI/PPI/FOMC/NFP).
func (c *Client) MacroContext(ctx context.Context) (*MacroContext, error) {
	snap, err := c.MacroContextSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := snap.Value
	return &out, nil
}

// MacroContextSnapshot returns the cached macro context with its fetch time
// and TTL.
func (c *Client) MacroContextSnapshot(ctx context.Context) (Snapshot[MacroContext], error) {
	return snapshot(ctx, c.macro)
}

// InstitutionalMetrics returns BTC/ETH ETF and CFTC institutional flow metrics (only valid for BTC/ETH).
func (c *Client) InstitutionalMetrics(ctx context.Context, coin string) (*InstitutionalMetrics, error) {
	coin = NormalizeCoin(coin)
	if coin != "BTC" && coin != "ETH" {
		return nil, nil
	}
	v, _, err := c.instMetrics.entry(coin).get(ctx)
	if err != nil {
		return nil, err
	}
	if v.Asset == "" && v.ETFValueTradedUSD == 0 && v.ETFTotalAssetsUSD == 0 && v.CFTCOIWeeklyUSD == 0 {
		return nil, nil
	}
	out := v
	return &out, nil
}

// ExchangeReserves returns Gate's reserve balance and 24h/7d/30d inflow/outflow trends for an asset.
func (c *Client) ExchangeReserves(ctx context.Context, coin string) (*ExchangeReserves, error) {
	coin = NormalizeCoin(coin)
	snap, err := c.ExchangeReservesSnapshot(ctx, coin)
	if err != nil {
		return nil, err
	}
	v := snap.Value
	if v.Asset == "" && v.ReserveAmount == 0 && v.Change24h == 0 {
		return nil, nil
	}
	out := v
	return &out, nil
}

// ExchangeReservesSnapshot returns the cached exchange reserves for coin with
// its fetch time and TTL.
func (c *Client) ExchangeReservesSnapshot(ctx context.Context, coin string) (Snapshot[ExchangeReserves], error) {
	return snapshot(ctx, c.exchReserves.entry(NormalizeCoin(coin)))
}
