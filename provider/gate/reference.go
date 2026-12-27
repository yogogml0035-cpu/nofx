package gate

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"nofx/provider/gatemcp"
)

const (
	rankingSource            = "gate.futures.tickers"
	liquidationSource        = "gate.futures.liquidations"
	overviewSource           = "gate.mcp.market_overview"
	socialSource             = "gate.mcp.social_sentiment"
	newsSource               = "gate.mcp.news"
	marketAnnouncementSource = "gate.mcp.market_announcements"
	gateAnnouncementSource   = "gate.mcp.gate_announcements"
	macroSource              = "gate.mcp.macro_calendar"
	reservesSource           = "gate.mcp.exchange_reserves"
	hotTopicsSource          = "gate.mcp.hot_topics"
	mentionSource            = "gate.mcp.mention_burst"

	rankingTopN = 20
)

// ReferenceStatus is the detail item's availability and freshness verdict.
// ok and stale mean the source returned data; unknown means data arrived but
// the source exposed no timestamp; failed means no data arrived.
type ReferenceStatus string

const (
	ReferenceStatusOK      ReferenceStatus = "ok"
	ReferenceStatusStale   ReferenceStatus = "stale"
	ReferenceStatusUnknown ReferenceStatus = "unknown"
	ReferenceStatusFailed  ReferenceStatus = "failed"
)

// MarketReference is the read-only detail contract for one of the twelve
// strategy inputs. 11's model summary consumes the same assembler so source,
// order, freshness and failure semantics stay identical.
type MarketReference struct {
	Key    string                    `json:"key"`
	Source string                    `json:"source"`
	AsOf   *time.Time                `json:"as_of"`
	Status ReferenceStatus           `json:"status"`
	Items  []any                     `json:"items"`
	Extras map[string]ReferenceExtra `json:"extras,omitempty"`
}

// ReferenceExtra is a sub-source or exclusion list attached to one item.
type ReferenceExtra struct {
	Source string          `json:"source"`
	AsOf   *time.Time      `json:"as_of"`
	Status ReferenceStatus `json:"status"`
	Items  []any           `json:"items,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// RankingItem uses pointers so a missing value stays null and a real zero
// stays zero.
type RankingItem struct {
	Contract     string   `json:"contract"`
	Name         string   `json:"name"`
	Change24hPct *float64 `json:"change_24h_pct"`
	MarkPrice    *float64 `json:"mark_price"`
	Volume24h    *float64 `json:"volume_24h"`
	FundingRate  *float64 `json:"funding_rate"`
}

// ExcludedItem names a contract left out of a ranking and why.
type ExcludedItem struct {
	Contract string `json:"contract"`
	Reason   string `json:"reason"`
}

// LiquidationSnapshot is the rolling liquidation window with its last pull.
type LiquidationSnapshot struct {
	Items []Hotspot
	At    time.Time
	TTL   time.Duration
}

// ReferenceSource is the read-only data surface the assembler needs. Tests
// inject a fake; production uses ClientReferenceSource.
type ReferenceSource interface {
	Symbols(ctx context.Context) ([]SymbolInfo, time.Time, error)
	Overview(ctx context.Context) (gatemcp.Snapshot[gatemcp.MarketOverview], error)
	FearGreed(ctx context.Context) (gatemcp.Snapshot[gatemcp.FearGreed], error)
	News(ctx context.Context) (gatemcp.Snapshot[[]gatemcp.NewsItem], error)
	Announcements(ctx context.Context) (gatemcp.Snapshot[[]gatemcp.NewsItem], error)
	GateAnnouncements(ctx context.Context) (gatemcp.Snapshot[[]gatemcp.NewsItem], error)
	Sentiment(ctx context.Context, coin string) (gatemcp.Snapshot[gatemcp.Sentiment], error)
	HotTopics(ctx context.Context, coin string) (gatemcp.Snapshot[[]gatemcp.HotTopic], error)
	MentionBurst(ctx context.Context, coin string) (gatemcp.Snapshot[gatemcp.MentionBurst], error)
	MacroContext(ctx context.Context) (gatemcp.Snapshot[gatemcp.MacroContext], error)
	ExchangeReserves(ctx context.Context, coin string) (gatemcp.Snapshot[gatemcp.ExchangeReserves], error)
	Liquidations(ctx context.Context) (LiquidationSnapshot, error)
}

var referenceSourceTimeout = 8 * time.Second

// ClientReferenceSource adapts the process Gate clients to ReferenceSource.
type ClientReferenceSource struct {
	client *gatemcp.Client
}

// NewClientReferenceSource builds the production source. A nil client means
// the process singleton.
func NewClientReferenceSource(client *gatemcp.Client) *ClientReferenceSource {
	if client == nil {
		client = gatemcp.Shared()
	}
	return &ClientReferenceSource{client: client}
}

func (s *ClientReferenceSource) Symbols(ctx context.Context) ([]SymbolInfo, time.Time, error) {
	return ListSymbolsSnapshot(ctx)
}

func (s *ClientReferenceSource) Overview(ctx context.Context) (gatemcp.Snapshot[gatemcp.MarketOverview], error) {
	return s.client.OverviewSnapshot(ctx)
}

func (s *ClientReferenceSource) FearGreed(ctx context.Context) (gatemcp.Snapshot[gatemcp.FearGreed], error) {
	return s.client.FearGreedSnapshot(ctx)
}

func (s *ClientReferenceSource) News(ctx context.Context) (gatemcp.Snapshot[[]gatemcp.NewsItem], error) {
	return s.client.NewsSnapshot(ctx)
}

func (s *ClientReferenceSource) Announcements(ctx context.Context) (gatemcp.Snapshot[[]gatemcp.NewsItem], error) {
	return s.client.AnnouncementsSnapshot(ctx)
}

func (s *ClientReferenceSource) GateAnnouncements(ctx context.Context) (gatemcp.Snapshot[[]gatemcp.NewsItem], error) {
	return s.client.GateAnnouncementsSnapshot(ctx)
}

func (s *ClientReferenceSource) Sentiment(ctx context.Context, coin string) (gatemcp.Snapshot[gatemcp.Sentiment], error) {
	return s.client.SentimentSnapshot(ctx, coin)
}

func (s *ClientReferenceSource) HotTopics(ctx context.Context, coin string) (gatemcp.Snapshot[[]gatemcp.HotTopic], error) {
	return s.client.HotTopicsSnapshot(ctx, coin)
}

func (s *ClientReferenceSource) MentionBurst(ctx context.Context, coin string) (gatemcp.Snapshot[gatemcp.MentionBurst], error) {
	return s.client.MentionBurstSnapshot(ctx, coin)
}

func (s *ClientReferenceSource) MacroContext(ctx context.Context) (gatemcp.Snapshot[gatemcp.MacroContext], error) {
	return s.client.MacroContextSnapshot(ctx)
}

func (s *ClientReferenceSource) ExchangeReserves(ctx context.Context, coin string) (gatemcp.Snapshot[gatemcp.ExchangeReserves], error) {
	return s.client.ExchangeReservesSnapshot(ctx, coin)
}

func (s *ClientReferenceSource) Liquidations(ctx context.Context) (LiquidationSnapshot, error) {
	now := time.Now()
	items := DefaultLiquidationAggregator().HotspotsAt(LiquidationWindow, LiquidationTopN, now)
	at, ok := LastLiquidationPull()
	if !ok {
		return LiquidationSnapshot{}, nil
	}
	return LiquidationSnapshot{Items: items, At: at, TTL: LiquidationPollInterval}, nil
}

// BuildMarketReference assembles one of the twelve inputs. Source failures are
// reported in the body so one slow source never blocks the other items; only
// an unknown key is a caller error.
func BuildMarketReference(ctx context.Context, key string, src ReferenceSource, now time.Time) (MarketReference, error) {
	switch key {
	case "gainers", "losers", "turnover", "funding_positive", "funding_negative":
		return buildRanking(ctx, key, src, now)
	case "liquidations":
		return buildLiquidations(ctx, src, now)
	case "overview":
		return buildOverview(ctx, src, now)
	case "fear_greed":
		return buildFearGreed(ctx, src, now)
	case "btc_social":
		return buildSocial(ctx, src, now)
	case "btc_news":
		return buildNews(ctx, src, now)
	case "market_announcements":
		return buildAnnouncements(ctx, src, "market_announcements", false, now)
	case "gate_announcements":
		return buildAnnouncements(ctx, src, "gate_announcements", true, now)
	default:
		return MarketReference{}, fmt.Errorf("unknown market reference key %q", key)
	}
}

func buildRanking(ctx context.Context, key string, src ReferenceSource, now time.Time) (MarketReference, error) {
	symbols, at, err := callSymbols(ctx, src)
	if err != nil {
		return failedReference(key, rankingSource, err), nil
	}

	var (
		items    []RankingItem
		excluded []ExcludedItem
	)
	switch key {
	case "gainers":
		items, excluded = buildChangeRanking(symbols, true)
	case "losers":
		items, excluded = buildChangeRanking(symbols, false)
	case "turnover":
		items, excluded = buildVolumeRanking(symbols)
	case "funding_positive":
		items, excluded = buildFundingRanking(symbols, true)
	case "funding_negative":
		items, excluded = buildFundingRanking(symbols, false)
	}

	status := statusFor(at, symbolsCacheTTL, now, true)
	return MarketReference{
		Key:    key,
		Source: rankingSource,
		AsOf:   timePtr(at),
		Status: status,
		Items:  toAny(items),
		Extras: map[string]ReferenceExtra{
			"excluded": {
				Source: rankingSource,
				AsOf:   timePtr(at),
				Status: status,
				Items:  toAny(excluded),
			},
		},
	}, nil
}

func buildChangeRanking(symbols []SymbolInfo, desc bool) ([]RankingItem, []ExcludedItem) {
	items := make([]RankingItem, 0, len(symbols))
	excluded := make([]ExcludedItem, 0)
	for _, s := range symbols {
		switch {
		case !s.HasTicker:
			excluded = append(excluded, ExcludedItem{Contract: s.Symbol, Reason: "missing_ticker"})
			continue
		case !s.ChangeValid:
			excluded = append(excluded, ExcludedItem{Contract: s.Symbol, Reason: "invalid_change"})
			continue
		}
		change := s.Change24hPct
		items = append(items, RankingItem{
			Contract:     s.Symbol,
			Name:         s.Name,
			Change24hPct: &change,
			MarkPrice:    optionalFloat(s.PriceValid, s.MarkPrice),
			Volume24h:    optionalFloat(s.VolumeValid, s.Volume24h),
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := *items[i].Change24hPct, *items[j].Change24hPct
		if a == b {
			return items[i].Contract < items[j].Contract
		}
		if desc {
			return a > b
		}
		return a < b
	})
	return topRanking(items), excluded
}

func buildVolumeRanking(symbols []SymbolInfo) ([]RankingItem, []ExcludedItem) {
	items := make([]RankingItem, 0, len(symbols))
	excluded := make([]ExcludedItem, 0)
	for _, s := range symbols {
		switch {
		case !s.HasTicker:
			excluded = append(excluded, ExcludedItem{Contract: s.Symbol, Reason: "missing_ticker"})
			continue
		case !s.VolumeValid:
			excluded = append(excluded, ExcludedItem{Contract: s.Symbol, Reason: "invalid_volume"})
			continue
		}
		volume := s.Volume24h
		items = append(items, RankingItem{
			Contract:     s.Symbol,
			Name:         s.Name,
			Change24hPct: optionalFloat(s.ChangeValid, s.Change24hPct),
			MarkPrice:    optionalFloat(s.PriceValid, s.MarkPrice),
			Volume24h:    &volume,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if *items[i].Volume24h == *items[j].Volume24h {
			return items[i].Contract < items[j].Contract
		}
		return *items[i].Volume24h > *items[j].Volume24h
	})
	return topRanking(items), excluded
}

func buildFundingRanking(symbols []SymbolInfo, positive bool) ([]RankingItem, []ExcludedItem) {
	items := make([]RankingItem, 0, len(symbols))
	excluded := make([]ExcludedItem, 0)
	for _, s := range symbols {
		switch {
		case !s.HasTicker:
			excluded = append(excluded, ExcludedItem{Contract: s.Symbol, Reason: "missing_ticker"})
			continue
		case !s.FundingValid:
			excluded = append(excluded, ExcludedItem{Contract: s.Symbol, Reason: "invalid_funding"})
			continue
		case s.FundingRate == 0:
			continue
		case positive && s.FundingRate < 0:
			continue
		case !positive && s.FundingRate > 0:
			continue
		}
		rate := s.FundingRate
		items = append(items, RankingItem{
			Contract:    s.Symbol,
			Name:        s.Name,
			MarkPrice:   optionalFloat(s.PriceValid, s.MarkPrice),
			FundingRate: &rate,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if *items[i].FundingRate == *items[j].FundingRate {
			return items[i].Contract < items[j].Contract
		}
		if positive {
			return *items[i].FundingRate > *items[j].FundingRate
		}
		return *items[i].FundingRate < *items[j].FundingRate
	})
	return topRanking(items), excluded
}

func buildLiquidations(ctx context.Context, src ReferenceSource, now time.Time) (MarketReference, error) {
	snapshot, err := callSource(ctx, src.Liquidations)
	if err != nil {
		return failedReference("liquidations", liquidationSource, err), nil
	}
	items := append([]Hotspot(nil), snapshot.Items...)
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Value == items[j].Value {
			return items[i].Contract < items[j].Contract
		}
		return items[i].Value > items[j].Value
	})
	if len(items) > LiquidationTopN {
		items = items[:LiquidationTopN]
	}
	return MarketReference{
		Key:    "liquidations",
		Source: liquidationSource,
		AsOf:   timePtr(snapshot.At),
		Status: statusFor(snapshot.At, snapshot.TTL, now, !snapshot.At.IsZero()),
		Items:  toAny(items),
	}, nil
}

func buildOverview(ctx context.Context, src ReferenceSource, now time.Time) (MarketReference, error) {
	var (
		overview    gatemcp.Snapshot[gatemcp.MarketOverview]
		overviewErr error
		macro       gatemcp.Snapshot[gatemcp.MacroContext]
		macroErr    error
		reserves    gatemcp.Snapshot[gatemcp.ExchangeReserves]
		reservesErr error
		wg          sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		overview, overviewErr = callSource(ctx, src.Overview)
	}()
	go func() {
		defer wg.Done()
		macro, macroErr = callSource(ctx, src.MacroContext)
	}()
	go func() {
		defer wg.Done()
		reserves, reservesErr = callSource(ctx, func(ctx context.Context) (gatemcp.Snapshot[gatemcp.ExchangeReserves], error) {
			return src.ExchangeReserves(ctx, "BTC")
		})
	}()
	wg.Wait()

	ref := MarketReference{Key: "overview", Source: overviewSource, Items: []any{}}
	if overviewErr != nil {
		ref.Status = ReferenceStatusFailed
		ref.Extras = map[string]ReferenceExtra{"error": errorExtra(overviewSource, overviewErr)}
	} else {
		ref.AsOf = timePtr(overview.At)
		ref.Status = statusFor(overview.At, overview.TTL, now, true)
		ref.Items = []any{overview.Value}
	}
	ref.Extras = withExtra(ref.Extras, "macro_calendar", snapshotExtra(macro, macroErr, macroSource, now, []any{macro.Value}))
	ref.Extras = withExtra(ref.Extras, "btc_reserve", snapshotExtra(reserves, reservesErr, reservesSource, now, []any{reserves.Value}))
	return ref, nil
}

func buildFearGreed(ctx context.Context, src ReferenceSource, now time.Time) (MarketReference, error) {
	snapshot, err := callSource(ctx, src.FearGreed)
	if err != nil {
		return failedReference("fear_greed", overviewSource, err), nil
	}
	return MarketReference{
		Key:    "fear_greed",
		Source: overviewSource,
		AsOf:   timePtr(snapshot.At),
		Status: statusFor(snapshot.At, snapshot.TTL, now, true),
		Items:  []any{snapshot.Value},
	}, nil
}

func buildSocial(ctx context.Context, src ReferenceSource, now time.Time) (MarketReference, error) {
	var (
		sentiment    gatemcp.Snapshot[gatemcp.Sentiment]
		sentimentErr error
		hot          gatemcp.Snapshot[[]gatemcp.HotTopic]
		hotErr       error
		mention      gatemcp.Snapshot[gatemcp.MentionBurst]
		mentionErr   error
		wg           sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		sentiment, sentimentErr = callSource(ctx, func(ctx context.Context) (gatemcp.Snapshot[gatemcp.Sentiment], error) {
			return src.Sentiment(ctx, "BTC")
		})
	}()
	go func() {
		defer wg.Done()
		hot, hotErr = callSource(ctx, func(ctx context.Context) (gatemcp.Snapshot[[]gatemcp.HotTopic], error) {
			return src.HotTopics(ctx, "BTC")
		})
	}()
	go func() {
		defer wg.Done()
		mention, mentionErr = callSource(ctx, func(ctx context.Context) (gatemcp.Snapshot[gatemcp.MentionBurst], error) {
			return src.MentionBurst(ctx, "BTC")
		})
	}()
	wg.Wait()

	ref := MarketReference{Key: "btc_social", Source: socialSource, Items: []any{}}
	if sentimentErr != nil {
		ref.Status = ReferenceStatusFailed
		ref.Extras = map[string]ReferenceExtra{"error": errorExtra(socialSource, sentimentErr)}
	} else {
		ref.AsOf = timePtr(sentiment.At)
		ref.Status = statusFor(sentiment.At, sentiment.TTL, now, true)
		ref.Items = []any{sentiment.Value}
	}
	ref.Extras = withExtra(ref.Extras, "hot_topics", snapshotExtra(hot, hotErr, hotTopicsSource, now, toAny(hot.Value)))
	ref.Extras = withExtra(ref.Extras, "mention_burst", snapshotExtra(mention, mentionErr, mentionSource, now, []any{mention.Value}))
	return ref, nil
}

func buildNews(ctx context.Context, src ReferenceSource, now time.Time) (MarketReference, error) {
	snapshot, err := callSource(ctx, src.News)
	if err != nil {
		return failedReference("btc_news", newsSource, err), nil
	}
	return MarketReference{
		Key:    "btc_news",
		Source: newsSource,
		AsOf:   timePtr(snapshot.At),
		Status: statusFor(snapshot.At, snapshot.TTL, now, true),
		Items:  toAny(snapshot.Value),
	}, nil
}

func buildAnnouncements(ctx context.Context, src ReferenceSource, key string, gate bool, now time.Time) (MarketReference, error) {
	var (
		snapshot gatemcp.Snapshot[[]gatemcp.NewsItem]
		err      error
		source   = marketAnnouncementSource
	)
	if gate {
		source = gateAnnouncementSource
		snapshot, err = callSource(ctx, src.GateAnnouncements)
	} else {
		snapshot, err = callSource(ctx, src.Announcements)
	}
	if err != nil {
		return failedReference(key, source, err), nil
	}
	return MarketReference{
		Key:    key,
		Source: source,
		AsOf:   timePtr(snapshot.At),
		Status: statusFor(snapshot.At, snapshot.TTL, now, true),
		Items:  toAny(snapshot.Value),
	}, nil
}

func failedReference(key, source string, err error) MarketReference {
	return MarketReference{
		Key:    key,
		Source: source,
		Status: ReferenceStatusFailed,
		Items:  []any{},
		Extras: map[string]ReferenceExtra{"error": errorExtra(source, err)},
	}
}

func errorExtra(source string, err error) ReferenceExtra {
	return ReferenceExtra{Source: source, Status: ReferenceStatusFailed, Error: publicSourceError(err)}
}

func snapshotExtra[T any](snapshot gatemcp.Snapshot[T], err error, source string, now time.Time, items []any) ReferenceExtra {
	if err != nil {
		return ReferenceExtra{Source: source, Status: ReferenceStatusFailed, Error: publicSourceError(err)}
	}
	return ReferenceExtra{
		Source: source,
		AsOf:   timePtr(snapshot.At),
		Status: statusFor(snapshot.At, snapshot.TTL, now, true),
		Items:  items,
	}
}

func withExtra(extras map[string]ReferenceExtra, key string, extra ReferenceExtra) map[string]ReferenceExtra {
	if extras == nil {
		extras = make(map[string]ReferenceExtra, 2)
	}
	extras[key] = extra
	return extras
}

func statusFor(at time.Time, ttl time.Duration, now time.Time, hasData bool) ReferenceStatus {
	if !hasData {
		return ReferenceStatusFailed
	}
	if at.IsZero() {
		return ReferenceStatusUnknown
	}
	if ttl > 0 && now.Sub(at) > ttl {
		return ReferenceStatusStale
	}
	return ReferenceStatusOK
}

func publicSourceError(err error) string {
	if err == nil {
		return ""
	}
	var ue *gatemcp.UpstreamError
	if errors.As(err, &ue) {
		return ue.Category
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "source timeout"
	}
	return "source unavailable"
}

func callSource[T any](ctx context.Context, fn func(context.Context) (T, error)) (T, error) {
	callCtx, cancel := context.WithTimeout(ctx, referenceSourceTimeout)
	defer cancel()
	return fn(callCtx)
}

func callSymbols(ctx context.Context, src ReferenceSource) ([]SymbolInfo, time.Time, error) {
	callCtx, cancel := context.WithTimeout(ctx, referenceSourceTimeout)
	defer cancel()
	return src.Symbols(callCtx)
}

func optionalFloat(valid bool, value float64) *float64 {
	if !valid {
		return nil
	}
	return &value
}

func timePtr(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	return &at
}

func topRanking(items []RankingItem) []RankingItem {
	if len(items) > rankingTopN {
		return items[:rankingTopN]
	}
	return items
}

func toAny[T any](items []T) []any {
	out := make([]any, len(items))
	for i := range items {
		out[i] = items[i]
	}
	return out
}
