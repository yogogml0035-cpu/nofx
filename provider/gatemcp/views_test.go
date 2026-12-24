package gatemcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestTrimTechnicalAnalysisAndLiquidationHeatmap(t *testing.T) {
	ta, err := trimTechnicalAnalysis(map[string]any{
		"symbol": "BTC",
		"period": "3d",
		"signal": "bearish",
		"timeframes": map[string]any{
			"15m": map[string]any{"rsi_zone": "neutral", "macd_signal": "none", "ma_alignment": "bearish", "close": 47000.0, "adx": 22.5, "cci": -40.0, "wr": -60.0, "sar": 47300.0},
			"1h":  map[string]any{"rsi_zone": "oversold", "macd_signal": "bearish_cross", "ma_alignment": "bearish", "close": 47000.0, "adx": 31.2},
		},
	})
	if err != nil {
		t.Fatalf("trimTechnicalAnalysis: %v", err)
	}
	if ta.Signal != "bearish" || ta.Timeframes["15m"].ADX != 22.5 || ta.Timeframes["1h"].RSIZone != "oversold" {
		t.Fatalf("unexpected TA: %+v", ta)
	}

	hmRaw, err := trimLiquidationHeatmap(map[string]any{
		"symbol": "BTC",
		"range":  "3d",
		"items": []any{
			map[string]any{
				"range":              "3d",
				"price_level":        `[45000,46000,47500,48000,49000,60000]`,
				"price_candlesticks": `[[1797801300,"46900","47100","46800","47000","1000000"]]`,
				// Older slice (time_idx=0) must be ignored in favor of latest slice (time_idx=2).
				"liq_amount_usd": `[[0,0,999999999],[2,0,5000000],[2,1,12000000],[2,2,8000000],[2,3,25000000],[2,4,3000000],[2,5,90000000]]`,
			},
		},
	})
	if err != nil {
		t.Fatalf("trimLiquidationHeatmap: %v", err)
	}
	summary := SummarizeLiquidationHeatmap(hmRaw, 47000)
	if summary == nil {
		t.Fatalf("expected non-nil liquidation heatmap summary")
	}
	// Price 60000 (+27.6%) is outside ±15% actionable band so 48000 ($25M) must rank #1 above.
	if len(summary.ShortLiqAbove) != 3 || summary.ShortLiqAbove[0].Price != 48000 || summary.ShortLiqAbove[0].USD != 25000000 {
		t.Fatalf("unexpected ShortLiqAbove: %+v", summary.ShortLiqAbove)
	}
	if len(summary.LongLiqBelow) != 2 || summary.LongLiqBelow[0].Price != 46000 || summary.LongLiqBelow[0].USD != 12000000 {
		t.Fatalf("unexpected LongLiqBelow: %+v", summary.LongLiqBelow)
	}
}

// 裁剪器以 `docs/research/gate/evidence/` 探针实证的真实返回做断言（字段名/形态）

func mustMap(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("sample JSON: %v", err)
	}
	return m
}

func TestTrimOverview(t *testing.T) {
	// 探针实证 structuredContent（2026-11-19）
	ov, err := trimOverview(mustMap(t, `{
		"total_market_cap":1283843560000,"market_cap_change_24h":0.3,
		"total_volume_24h":220887122000,"btc_dominance":58.93,"eth_dominance":10.13,
		"btc_price":63747.1,"fear_greed_index":12,"fear_greed_label":"Extreme Fear",
		"ahr999":0.2961,"altcoin_season_index":57,"active_coins_count":3153,
		"updated_at":"2026-11-19T07:00:00Z","duration_ms":659
	}`))
	if err != nil {
		t.Fatalf("trimOverview: %v", err)
	}
	if ov.FearGreedIndex != 12 || ov.FearGreedLabel != "Extreme Fear" {
		t.Fatalf("fear greed fields: %+v", ov)
	}
	if ov.BTCDominance != 58.93 || ov.TotalMarketCap != 1283843560000 {
		t.Fatalf("market fields: %+v", ov)
	}
	b, _ := json.Marshal(ov)
	if strings.Contains(string(b), "duration_ms") {
		t.Fatal("internal duration_ms must not be exposed")
	}
}

func TestTrimNewsItems(t *testing.T) {
	// coin-only search_news 探针实证条目形态（metadata 内嵌 title/url/platform/labels.sentiment）
	items, err := trimNewsItems(mustMap(t, `{
		"coin":"BTC","total":1,"count":1,"items":[{
			"app_id":"data_processer","create_time":1794540180,"distance":0,"id":"28606163",
			"metadata":{
				"article_id":"28606163","business":"news","create_time":"2026-11-13 11:23:00",
				"labels":{"categories":["市场"],"sentiment":"neu","tickers":["BTC"]},
				"lang":"zh","platform":"followin","platform_type":"website",
				"title":"过去1小时全网爆仓2.25亿美元，多单爆仓1.74亿美元",
				"total_score":80,"url":"https://followin.io/zh-Hans/feed/28606163"
			},
			"score":0.5,"text":"火星财经消息，11 月 13 日……"
		}]
	}`))
	if err != nil {
		t.Fatalf("trimNewsItems: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %d", len(items))
	}
	it := items[0]
	if it.Title != "过去1小时全网爆仓2.25亿美元，多单爆仓1.74亿美元" ||
		it.URL != "https://followin.io/zh-Hans/feed/28606163" ||
		it.Source != "followin" || it.PublishedAt != 1794540180 || it.Sentiment != "neu" {
		t.Fatalf("trimmed item mismatch: %+v", it)
	}
}

func TestTrimAnnouncements(t *testing.T) {
	// 运行时探针实证：publish_time 为数字字符串形态
	items, err := trimAnnouncements(mustMap(t, `{
		"limit":1,"total":1,"count":1,"items":[{
			"classify_name":"","coin_name":"","content":"The CLARITY Act was meant to……",
			"create_time":"2026-11-19 23:31:14","id":"18981","lang":"en",
			"platform":"btse","platform_type":"exchange","publish_time":"1795131074",
			"title":"CLARITY Act Stalls: What Crypto Regulation Looks Like in 2027",
			"url":"https://www.btse.com/blog/clarity-act-stalled-crypto-regulation-2027/"
		}]
	}`))
	if err != nil {
		t.Fatalf("trimAnnouncements: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %d", len(items))
	}
	it := items[0]
	if it.Title != "CLARITY Act Stalls: What Crypto Regulation Looks Like in 2027" ||
		it.Source != "btse" || it.PublishedAt != 1795131074 || it.Sentiment != "" {
		t.Fatalf("trimmed announcement mismatch: %+v", it)
	}
	// 长正文不外发
	b, _ := json.Marshal(items)
	if strings.Contains(string(b), "CLARITY Act was meant") {
		t.Fatal("announcement full content must not be exposed")
	}
}

func TestTrimSentiment(t *testing.T) {
	s, err := trimSentiment(mustMap(t, `{
		"coin":"BTC","time_range":"24h","overall_sentiment":-0.28899999,
		"sentiment_label":"negative","mention_count":22,
		"sentiment_distribution":{"positive_ratio":0.272727,"negative_ratio":0.727273,"neutral_ratio":0,"positive_count":6,"negative_count":16},
		"top_tweets":[{
			"author":"https://x.com/i/user/3222562058","comments_num":44,
			"content":"ETFs sold $306,000,000 in $BTC and 39,830,000 in $ETH yesterday.",
			"created_time":"2026-11-19 07:15:21","forwards_num":17,"likes_num":208,
			"sentiment":0,"tweet_id":"2123314166589190349",
			"url":"https://x.com/TedPillows/status/2123314166589190349"
		}]
	}`))
	if err != nil {
		t.Fatalf("trimSentiment: %v", err)
	}
	if s.Coin != "BTC" || s.OverallSentiment != -0.28899999 || s.SentimentLabel != "negative" || s.MentionCount != 22 {
		t.Fatalf("sentiment scalars: %+v", s)
	}
	if s.PositiveRatio != 0.272727 || s.NegativeRatio != 0.727273 || s.NeutralRatio != 0 {
		t.Fatalf("ratios: %+v", s)
	}
	if len(s.TopTweets) != 1 || s.TopTweets[0].Likes != 208 ||
		s.TopTweets[0].URL != "https://x.com/TedPillows/status/2123314166589190349" {
		t.Fatalf("tweets: %+v", s.TopTweets)
	}
}

// 裁剪视图 JSON 字段名（API 契约）
func TestViewJSONFieldNames(t *testing.T) {
	b, _ := json.Marshal(FearGreed{})
	for _, key := range []string{"value", "label", "change_24h", "first_seen_at", "updated_at"} {
		if !strings.Contains(string(b), `"`+key+`"`) {
			t.Fatalf("FearGreed JSON missing %q: %s", key, b)
		}
	}
}

// flexInt64：数字/数字字符串均可；异常形态按 0（不 fail 整批）
func TestFlexInt64(t *testing.T) {
	cases := map[string]flexInt64{
		`123`:         123,
		`"456"`:       456,
		`""`:          0,
		`"not-a-num"`: 0,
		`null`:        0,
	}
	for in, want := range cases {
		var got flexInt64
		if err := json.Unmarshal([]byte(in), &got); err != nil {
			t.Fatalf("flexInt64(%s): %v", in, err)
		}
		if got != want {
			t.Fatalf("flexInt64(%s) = %d, want %d", in, got, want)
		}
	}
}

func TestTrimEnrichedNewsAndNewIntelligenceViews(t *testing.T) {
	news, err := trimNewsItems(mustMap(t, `{
		"items": [{
			"create_time": 1798000000,
			"metadata": {
				"title": "FOMC holds rates steady; BTC surges",
				"url": "https://example.com/1",
				"platform": "blockbeats",
				"total_score": 92.5,
				"labels": {
					"sentiment": "pos",
					"impact_level": 5,
					"tickers": ["BTC", "ETH"]
				}
			},
			"text": "Federal Reserve held benchmark rates unchanged and signaled liquidity support for risk assets."
		}]
	}`))
	if err != nil || len(news) != 1 {
		t.Fatalf("trimNewsItems enriched: %+v err=%v", news, err)
	}
	if news[0].ImpactLevel != 5 || news[0].TotalScore != 92.5 || len(news[0].Tickers) != 2 || news[0].Summary == "" {
		t.Fatalf("enriched news fields missing: %+v", news[0])
	}

	topics, err := trimHotTopics(mustMap(t, `{
		"topics": [
			{"topic_key":"low_inf","direction":"down","summary":"Low influence item","topic_influence_score":10.1,"sentiment_score":-0.3,"post_count":3},
			{"topic_key":"etf_inflow","direction":"UP","summary":"Spot ETF inflows accelerate","topic_influence_score":88.456,"sentiment_score":0.7421,"post_count":45,"engagement_sum":5200,"platforms":["x","reddit"]}
		]
	}`))
	if err != nil || len(topics) != 2 {
		t.Fatalf("trimHotTopics: %+v err=%v", topics, err)
	}
	if topics[0].TopicKey != "etf_inflow" || topics[0].Direction != "up" || topics[0].InfluenceScore != 88.46 {
		t.Fatalf("expected highest influence topic first: %+v", topics)
	}

	burst, err := trimMentionBurst(mustMap(t, `{
		"coin":"sol","window":"24h","is_burst":true,
		"current_mention_count":1240,"previous_mention_count":310,"growth_rate":3.0,
		"sentiment_direction":"BULLISH",
		"platform_breakdown":[{"platform":"x","current_mention_count":900,"growth_rate":3.5,"sentiment_score":0.62}]
	}`))
	if err != nil {
		t.Fatalf("trimMentionBurst: %v", err)
	}
	if burst.Coin != "SOL" || !burst.IsBurst || burst.SentimentDirection != "bullish" || len(burst.Platforms) != 1 {
		t.Fatalf("unexpected MentionBurst: %+v", burst)
	}

	reports, err := trimMarketMoveReports(mustMap(t, `{
		"reports": [{
			"report_id":"r1","symbol":"btc","direction":"DOWN",
			"event_time":"2026-12-23T12:00:00Z","price_change_pct":-2.4567,"z_price":-3.1415,
			"trigger_label":"liquidation_cascade","title":"BTC drops 2.4% on perp flush",
			"summary":"Long liquidation sweep triggered cascading stop runs."
		}]
	}`))
	if err != nil || len(reports) != 1 {
		t.Fatalf("trimMarketMoveReports: %+v err=%v", reports, err)
	}
	if reports[0].Symbol != "BTC" || reports[0].Direction != "down" || reports[0].ZPrice != -3.14 {
		t.Fatalf("unexpected MarketMoveReport: %+v", reports[0])
	}

	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	macro, err := trimMacroContext(
		mustMap(t, `{
			"snapshot_time":"2026-12-24T00:00:00Z",
			"indicators":{"federal_funds_rate":{"value":4.25,"unit":"%","reference":"2026-12"}},
			"next_events":[
				{"event_name":"Past Release","event_type":"CPI","event_date":"2026-12-20"},
				{"event_name":"US CPI YoY","event_type":"CPI","event_date":"2026-12-25T13:30:00Z","status":"scheduled"}
			]
		}`),
		mustMap(t, `{
			"items":[
				{"event_name":"US CPI YoY","event_type":"CPI","event_date":"2026-12-25"},
				{"event_name":"FOMC Rate Decision","event_type":"FOMC","event_date":"2026-12-30"}
			]
		}`),
		now,
	)
	if err != nil {
		t.Fatalf("trimMacroContext: %v", err)
	}
	if macro.FedFundsRate == nil || macro.FedFundsRate.Value != 4.25 || !macro.HasImminentEvent {
		t.Fatalf("unexpected MacroContext scalars: %+v", macro)
	}
	if len(macro.UpcomingEvents) != 2 || macro.UpcomingEvents[0].EventName != "US CPI YoY" || !macro.UpcomingEvents[0].Imminent || macro.UpcomingEvents[1].Imminent {
		t.Fatalf("unexpected UpcomingEvents (dedup/past-filter/imminent): %+v", macro.UpcomingEvents)
	}

	inst, err := trimInstitutionalMetrics(mustMap(t, `{
		"asset":"btc",
		"assets":[{"asset":"BTC","latest":{
			"part_date":"2026-12-23","etf_net_inflow_usd":412500000,"etf_value_traded_usd":3100000000,
			"etf_total_assets_usd":98000000000,"cftc_oi_weekly_underlying_amount":15000000000,
			"institutional_channel_signal":"inflow","data_status":"fresh"
		}}]
	}`))
	if err != nil || inst.ETFNetInflowUSD == nil || *inst.ETFNetInflowUSD != 412500000 || inst.Signal != "inflow" {
		t.Fatalf("unexpected InstitutionalMetrics: %+v err=%v", inst, err)
	}

	res, err := trimExchangeReserves(mustMap(t, `{
		"exchange":"gate","asset":"btc",
		"items":[{"exchange_name":"Gate","asset":"BTC","reserve_amount":12000,"change_24h":-350.5,"change_24h_pct":-2.85,"change_7d_pct":-4.1,"por":{"reserve_ratio":115.2}}]
	}`))
	if err != nil || res.FlowBias != "outflow_accumulation" || res.ReserveRatio != 115.2 {
		t.Fatalf("unexpected ExchangeReserves: %+v err=%v", res, err)
	}
}
