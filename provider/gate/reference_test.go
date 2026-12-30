package gate

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nofx/provider/gatemcp"
)

type fakeReferenceSource struct {
	symbols    []SymbolInfo
	symbolsAt  time.Time
	symbolsErr error

	overview      gatemcp.Snapshot[gatemcp.MarketOverview]
	overviewErr   error
	overviewBlock bool

	fearGreed    gatemcp.Snapshot[gatemcp.FearGreed]
	fearGreedErr error

	news       gatemcp.Snapshot[[]gatemcp.NewsItem]
	newsErr    error
	anncs      gatemcp.Snapshot[[]gatemcp.NewsItem]
	anncsErr   error
	gateAnc    gatemcp.Snapshot[[]gatemcp.NewsItem]
	gateAncErr error

	sentiment    gatemcp.Snapshot[gatemcp.Sentiment]
	sentimentErr error
	hotTopics    gatemcp.Snapshot[[]gatemcp.HotTopic]
	hotTopicsErr error
	mention      gatemcp.Snapshot[gatemcp.MentionBurst]
	mentionErr   error

	macro       gatemcp.Snapshot[gatemcp.MacroContext]
	macroErr    error
	reserves    gatemcp.Snapshot[gatemcp.ExchangeReserves]
	reservesErr error

	liquidations    LiquidationSnapshot
	liquidationsErr error
}

func (f *fakeReferenceSource) Symbols(context.Context) ([]SymbolInfo, time.Time, error) {
	if f.symbolsErr != nil {
		return nil, time.Time{}, f.symbolsErr
	}
	return f.symbols, f.symbolsAt, nil
}

func (f *fakeReferenceSource) Overview(ctx context.Context) (gatemcp.Snapshot[gatemcp.MarketOverview], error) {
	if f.overviewBlock {
		<-ctx.Done()
		return gatemcp.Snapshot[gatemcp.MarketOverview]{}, ctx.Err()
	}
	return f.overview, f.overviewErr
}

func (f *fakeReferenceSource) FearGreed(context.Context) (gatemcp.Snapshot[gatemcp.FearGreed], error) {
	return f.fearGreed, f.fearGreedErr
}

func (f *fakeReferenceSource) News(context.Context) (gatemcp.Snapshot[[]gatemcp.NewsItem], error) {
	return f.news, f.newsErr
}

func (f *fakeReferenceSource) Announcements(context.Context) (gatemcp.Snapshot[[]gatemcp.NewsItem], error) {
	return f.anncs, f.anncsErr
}

func (f *fakeReferenceSource) GateAnnouncements(context.Context) (gatemcp.Snapshot[[]gatemcp.NewsItem], error) {
	return f.gateAnc, f.gateAncErr
}

func (f *fakeReferenceSource) Sentiment(context.Context, string) (gatemcp.Snapshot[gatemcp.Sentiment], error) {
	return f.sentiment, f.sentimentErr
}

func (f *fakeReferenceSource) HotTopics(context.Context, string) (gatemcp.Snapshot[[]gatemcp.HotTopic], error) {
	return f.hotTopics, f.hotTopicsErr
}

func (f *fakeReferenceSource) MentionBurst(context.Context, string) (gatemcp.Snapshot[gatemcp.MentionBurst], error) {
	return f.mention, f.mentionErr
}

func (f *fakeReferenceSource) MacroContext(context.Context) (gatemcp.Snapshot[gatemcp.MacroContext], error) {
	return f.macro, f.macroErr
}

func (f *fakeReferenceSource) ExchangeReserves(context.Context, string) (gatemcp.Snapshot[gatemcp.ExchangeReserves], error) {
	return f.reserves, f.reservesErr
}

func (f *fakeReferenceSource) Liquidations(context.Context) (LiquidationSnapshot, error) {
	return f.liquidations, f.liquidationsErr
}

func snap[T any](value T, at time.Time, ttl time.Duration) gatemcp.Snapshot[T] {
	return gatemcp.Snapshot[T]{Value: value, At: at, TTL: ttl}
}

func requireRanking(t *testing.T, items []any) []RankingItem {
	t.Helper()
	out := make([]RankingItem, 0, len(items))
	for _, item := range items {
		row, ok := item.(RankingItem)
		require.True(t, ok, "unexpected ranking item %#v", item)
		out = append(out, row)
	}
	return out
}

func contracts(items []RankingItem) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Contract)
	}
	return out
}

func TestBuildMarketReferenceRankingsKeepOrderAndMarkMissing(t *testing.T) {
	at := time.Now().Add(-time.Second)
	src := &fakeReferenceSource{
		symbolsAt: at,
		symbols: []SymbolInfo{
			{Symbol: "B_USDT", Name: "B", HasTicker: true, ChangeValid: true, Change24hPct: 5, VolumeValid: true, Volume24h: 100, PriceValid: true, MarkPrice: 2, FundingValid: true, FundingRate: 0.0001},
			{Symbol: "A_USDT", Name: "A", HasTicker: true, ChangeValid: true, Change24hPct: 5, VolumeValid: true, Volume24h: 50, PriceValid: true, MarkPrice: 1, FundingValid: true, FundingRate: -0.0002},
			{Symbol: "C_USDT", Name: "C", HasTicker: true, ChangeValid: true, Change24hPct: 0, VolumeValid: true, Volume24h: 0, PriceValid: true, MarkPrice: 3, FundingValid: true, FundingRate: 0},
			{Symbol: "D_USDT", Name: "D", HasTicker: true, ChangeValid: true, Change24hPct: 1},
			{Symbol: "NOPE_USDT", Name: "NOPE"},
			{Symbol: "BAD_USDT", Name: "BAD", HasTicker: true, VolumeValid: true, Volume24h: 10, PriceValid: true, MarkPrice: 4, FundingValid: true, FundingRate: 0.0003},
		},
	}
	now := at.Add(time.Second)

	ref, err := BuildMarketReference(context.Background(), "gainers", src, now)
	require.NoError(t, err)
	require.Equal(t, ReferenceStatusOK, ref.Status)
	items := requireRanking(t, ref.Items)
	require.Equal(t, []string{"A_USDT", "B_USDT", "D_USDT", "C_USDT"}, contracts(items))
	require.Nil(t, items[2].MarkPrice, "missing price must stay null, not zero")
	require.Nil(t, items[2].Volume24h, "missing volume must stay null, not zero")
	require.Nil(t, items[2].FundingRate, "missing funding must stay null, not zero")
	require.Equal(t, 0.0, *items[3].Change24hPct, "real zero change must still rank")

	excluded := ref.Extras["excluded"]
	require.Equal(t, ReferenceStatusOK, excluded.Status)
	require.Len(t, excluded.Items, 2)
	require.Equal(t, ExcludedItem{Contract: "NOPE_USDT", Reason: "missing_ticker"}, excluded.Items[0])
	require.Equal(t, ExcludedItem{Contract: "BAD_USDT", Reason: "invalid_change"}, excluded.Items[1])

	ref, err = BuildMarketReference(context.Background(), "funding_positive", src, now)
	require.NoError(t, err)
	require.Equal(t, []string{"BAD_USDT", "B_USDT"}, contracts(requireRanking(t, ref.Items)))

	ref, err = BuildMarketReference(context.Background(), "funding_negative", src, now)
	require.NoError(t, err)
	require.Equal(t, []string{"A_USDT"}, contracts(requireRanking(t, ref.Items)))

	ref, err = BuildMarketReference(context.Background(), "turnover", src, now)
	require.NoError(t, err)
	require.Equal(t, []string{"B_USDT", "A_USDT", "BAD_USDT", "C_USDT"}, contracts(requireRanking(t, ref.Items)))
}

func TestBuildMarketReferenceAnnouncementsUseDistinctSourcesAndResults(t *testing.T) {
	at := time.Now()
	src := &fakeReferenceSource{
		news:    snap([]gatemcp.NewsItem{{Title: "btc news"}}, at, time.Minute),
		anncs:   snap([]gatemcp.NewsItem{{Title: "market announcement"}}, at, time.Minute),
		gateAnc: snap([]gatemcp.NewsItem{{Title: "gate announcement"}}, at, time.Minute),
	}

	keys := []string{"btc_news", "market_announcements", "gate_announcements"}
	refs := make(map[string]MarketReference, len(keys))
	for _, key := range keys {
		ref, err := BuildMarketReference(context.Background(), key, src, at)
		require.NoError(t, err)
		require.Equal(t, ReferenceStatusOK, ref.Status)
		refs[key] = ref
	}

	require.NotEqual(t, refs["btc_news"].Source, refs["market_announcements"].Source)
	require.NotEqual(t, refs["market_announcements"].Source, refs["gate_announcements"].Source)
	require.NotEqual(t, refs["btc_news"].Source, refs["gate_announcements"].Source)
	require.Equal(t, "btc news", refs["btc_news"].Items[0].(gatemcp.NewsItem).Title)
	require.Equal(t, "market announcement", refs["market_announcements"].Items[0].(gatemcp.NewsItem).Title)
	require.Equal(t, "gate announcement", refs["gate_announcements"].Items[0].(gatemcp.NewsItem).Title)
}

func TestBuildMarketReferenceOverviewExtrasCarryOwnStatusAndTime(t *testing.T) {
	now := time.Now()
	src := &fakeReferenceSource{
		overview:    snap(gatemcp.MarketOverview{BTCPrice: 65000}, now.Add(-time.Second), 5*time.Minute),
		macro:       snap(gatemcp.MacroContext{SnapshotTime: now.Add(-2 * time.Hour).Format(time.RFC3339)}, now.Add(-2*time.Hour), 30*time.Minute),
		reservesErr: errors.New("upstream down"),
	}

	ref, err := BuildMarketReference(context.Background(), "overview", src, now)
	require.NoError(t, err)
	require.Equal(t, ReferenceStatusOK, ref.Status)
	macro := ref.Extras["macro_calendar"]
	require.Equal(t, ReferenceStatusStale, macro.Status)
	require.NotNil(t, macro.AsOf)
	reserves := ref.Extras["btc_reserve"]
	require.Equal(t, ReferenceStatusFailed, reserves.Status)
	require.Equal(t, "source unavailable", reserves.Error)
}

func TestBuildMarketReferenceSocialExtraFailureIsNotAnEmptyList(t *testing.T) {
	now := time.Now()
	src := &fakeReferenceSource{
		sentiment:    snap(gatemcp.Sentiment{Coin: "BTC"}, now, time.Minute),
		hotTopicsErr: context.DeadlineExceeded,
		mention:      snap(gatemcp.MentionBurst{Coin: "BTC"}, now, time.Minute),
	}

	ref, err := BuildMarketReference(context.Background(), "btc_social", src, now)
	require.NoError(t, err)
	require.Equal(t, ReferenceStatusOK, ref.Status)
	hot := ref.Extras["hot_topics"]
	require.Equal(t, ReferenceStatusFailed, hot.Status)
	require.Equal(t, "source timeout", hot.Error)
	require.Empty(t, hot.Items)
	mention := ref.Extras["mention_burst"]
	require.Equal(t, ReferenceStatusOK, mention.Status)
	require.Len(t, mention.Items, 1)
}

func TestBuildMarketReferenceOneSourceTimeoutOnlyFailsThatItem(t *testing.T) {
	oldTimeout := referenceSourceTimeout
	referenceSourceTimeout = 10 * time.Millisecond
	t.Cleanup(func() { referenceSourceTimeout = oldTimeout })

	now := time.Now()
	src := &fakeReferenceSource{
		symbolsAt:     now,
		symbols:       []SymbolInfo{{Symbol: "BTC_USDT", HasTicker: true, ChangeValid: true}},
		overviewBlock: true,
		news:          snap([]gatemcp.NewsItem{{Title: "ok"}}, now, time.Minute),
	}

	ref, err := BuildMarketReference(context.Background(), "overview", src, now)
	require.NoError(t, err)
	require.Equal(t, ReferenceStatusFailed, ref.Status)

	ref, err = BuildMarketReference(context.Background(), "gainers", src, now)
	require.NoError(t, err)
	require.Equal(t, ReferenceStatusOK, ref.Status)

	ref, err = BuildMarketReference(context.Background(), "btc_news", src, now)
	require.NoError(t, err)
	require.Equal(t, ReferenceStatusOK, ref.Status)
}

func TestBuildMarketReferenceWholeSourceFailureIsFailedNotZero(t *testing.T) {
	now := time.Now()
	cases := []struct {
		key  string
		fail func(*fakeReferenceSource)
	}{
		{"gainers", func(src *fakeReferenceSource) { src.symbolsErr = context.DeadlineExceeded }},
		{"losers", func(src *fakeReferenceSource) { src.symbolsErr = context.DeadlineExceeded }},
		{"turnover", func(src *fakeReferenceSource) { src.symbolsErr = context.DeadlineExceeded }},
		{"funding_positive", func(src *fakeReferenceSource) { src.symbolsErr = context.DeadlineExceeded }},
		{"funding_negative", func(src *fakeReferenceSource) { src.symbolsErr = context.DeadlineExceeded }},
		{"liquidations", func(src *fakeReferenceSource) { src.liquidationsErr = context.DeadlineExceeded }},
		{"fear_greed", func(src *fakeReferenceSource) { src.fearGreedErr = context.DeadlineExceeded }},
		{"btc_social", func(src *fakeReferenceSource) {
			src.sentimentErr = context.DeadlineExceeded
			src.hotTopicsErr = context.DeadlineExceeded
			src.mentionErr = context.DeadlineExceeded
		}},
		{"btc_news", func(src *fakeReferenceSource) { src.newsErr = context.DeadlineExceeded }},
		{"market_announcements", func(src *fakeReferenceSource) { src.anncsErr = context.DeadlineExceeded }},
		{"gate_announcements", func(src *fakeReferenceSource) { src.gateAncErr = context.DeadlineExceeded }},
	}

	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			src := &fakeReferenceSource{}
			tc.fail(src)

			ref, err := BuildMarketReference(context.Background(), tc.key, src, now)
			require.NoError(t, err)
			require.Equal(t, ReferenceStatusFailed, ref.Status)
			require.NotNil(t, ref.Items)
			require.Empty(t, ref.Items, "a failed source must not emit a zero-valued row")
			require.Nil(t, ref.AsOf)
			failure := ref.Extras["error"]
			require.Equal(t, ReferenceStatusFailed, failure.Status)
			require.Equal(t, "source timeout", failure.Error)
		})
	}
}

func TestBuildMarketReferenceLiquidationsSortTiesByContract(t *testing.T) {
	now := time.Now()
	src := &fakeReferenceSource{liquidations: LiquidationSnapshot{
		Items: []Hotspot{{Contract: "B", Value: 10}, {Contract: "A", Value: 10}, {Contract: "C", Value: 20}},
		At:    now,
		TTL:   time.Minute,
	}}

	ref, err := BuildMarketReference(context.Background(), "liquidations", src, now)
	require.NoError(t, err)
	items := make([]Hotspot, 0, len(ref.Items))
	for _, item := range ref.Items {
		items = append(items, item.(Hotspot))
	}
	require.Equal(t, []string{"C", "A", "B"}, []string{items[0].Contract, items[1].Contract, items[2].Contract})
}

func TestBuildMarketReferenceRejectsUnknownKey(t *testing.T) {
	_, err := BuildMarketReference(context.Background(), "moon", &fakeReferenceSource{}, time.Now())
	require.Error(t, err)
}
