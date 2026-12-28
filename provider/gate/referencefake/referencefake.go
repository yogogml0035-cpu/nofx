// Package referencefake is a frozen gate.ReferenceSource for tests: the same
// bytes on every call, with per-method call counters, so proactive collection
// and on-demand fetches can be told apart without a network.
package referencefake

import (
	"context"
	"sync"
	"time"

	"nofx/provider/gate"
	"nofx/provider/gatemcp"
)

// Source is a frozen Gate surface. New seeds the reference fixture: SOL tops
// the gainers, BTC is #2, XRP #3, C04..C13 follow, ETH is #14, a real zero
// change still ranks, BAD has an unparseable change and NOPE has no ticker.
type Source struct {
	mu    sync.Mutex
	calls map[string]int

	At           time.Time
	SymbolRows   []gate.SymbolInfo
	FearGreedErr error
	NewsItems    []gatemcp.NewsItem
	NewsAt       time.Time
	NewsTTL      time.Duration
}

// New returns the frozen fixture collected at the given instant.
func New(at time.Time) *Source {
	src := &Source{
		calls:    map[string]int{},
		At:       at,
		NewsAt:   at,
		NewsTTL:  time.Hour,
		NewsItems: []gatemcp.NewsItem{
			{Title: "Bitcoin holds above weekly support", Source: "gate.io", PublishedAt: at.Add(-2 * time.Hour).UnixMilli()},
			{Title: "ETF inflows continue for a third week", Source: "gate.io", PublishedAt: at.Add(-3 * time.Hour).UnixMilli()},
			{Title: "Funding stays neutral across major venues", Source: "gate.io", PublishedAt: at.Add(-5 * time.Hour).UnixMilli()},
		},
		SymbolRows: []gate.SymbolInfo{
			{Symbol: "SOL_USDT", Name: "SOL", HasTicker: true, ChangeValid: true, Change24hPct: 12.3, VolumeValid: true, Volume24h: 5e9, PriceValid: true, MarkPrice: 150, FundingValid: true, FundingRate: 0.0002},
			{Symbol: "BTC_USDT", Name: "BTC", HasTicker: true, ChangeValid: true, Change24hPct: 5.2, VolumeValid: true, Volume24h: 8e9, PriceValid: true, MarkPrice: 65000, FundingValid: true, FundingRate: 0.0001},
			{Symbol: "XRP_USDT", Name: "XRP", HasTicker: true, ChangeValid: true, Change24hPct: 4.1, VolumeValid: true, Volume24h: 2e9, PriceValid: true, MarkPrice: 2.1, FundingValid: true, FundingRate: 0},
		},
	}
	for i := 4; i <= 13; i++ {
		rate := 0.00005 * float64(i-3)
		if i%2 == 1 {
			rate = -rate
		}
		src.SymbolRows = append(src.SymbolRows, gate.SymbolInfo{
			Symbol: "C" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + "_USDT", Name: "C" + string(rune('0'+i/10)) + string(rune('0'+i%10)),
			HasTicker: true, ChangeValid: true, Change24hPct: 4.1 - 0.2*float64(i-3), VolumeValid: true, Volume24h: 1.5e9 + float64(i)*1e8,
			PriceValid: true, MarkPrice: 10 + float64(i), FundingValid: true, FundingRate: rate,
		})
	}
	src.SymbolRows = append(src.SymbolRows,
		gate.SymbolInfo{Symbol: "ETH_USDT", Name: "ETH", HasTicker: true, ChangeValid: true, Change24hPct: 1.2, VolumeValid: true, Volume24h: 3e9, PriceValid: true, MarkPrice: 3000, FundingValid: true, FundingRate: -0.0003},
		gate.SymbolInfo{Symbol: "ZERO_USDT", Name: "ZERO", HasTicker: true, ChangeValid: true, Change24hPct: 0, VolumeValid: true, Volume24h: 5e8, PriceValid: true, MarkPrice: 1, FundingValid: true, FundingRate: 0},
		gate.SymbolInfo{Symbol: "DOGE_USDT", Name: "DOGE", HasTicker: true, ChangeValid: true, Change24hPct: -3.5, VolumeValid: true, Volume24h: 4e8, PriceValid: true, MarkPrice: 0.2, FundingValid: true, FundingRate: -0.0005},
		gate.SymbolInfo{Symbol: "BAD_USDT", Name: "BAD", HasTicker: true, VolumeValid: true, Volume24h: 7e8, PriceValid: true, MarkPrice: 4, FundingValid: true, FundingRate: 0.0004},
		gate.SymbolInfo{Symbol: "NOPE_USDT", Name: "NOPE"},
	)
	return src
}

// Called is how many times one source method was invoked.
func (s *Source) Called(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[method]
}

// Total is the sum of every source invocation.
func (s *Source) Total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, n := range s.calls {
		total += n
	}
	return total
}

func (s *Source) count(method string) {
	s.mu.Lock()
	s.calls[method]++
	s.mu.Unlock()
}

func (s *Source) snap(value gatemcp.MarketOverview) gatemcp.Snapshot[gatemcp.MarketOverview] {
	return gatemcp.Snapshot[gatemcp.MarketOverview]{Value: value, At: s.At, TTL: time.Hour}
}

func (s *Source) Symbols(context.Context) ([]gate.SymbolInfo, time.Time, error) {
	s.count("Symbols")
	return s.SymbolRows, s.At, nil
}

func (s *Source) Overview(context.Context) (gatemcp.Snapshot[gatemcp.MarketOverview], error) {
	s.count("Overview")
	return s.snap(gatemcp.MarketOverview{TotalMarketCap: 2.45e12, MarketCapChange24h: 1.2, TotalVolume24h: 8.5e10, BTCPrice: 65000, BTCDominance: 54.3, ETHDominance: 17.1, AltcoinSeasonIndex: 42}), nil
}

func (s *Source) FearGreed(context.Context) (gatemcp.Snapshot[gatemcp.FearGreed], error) {
	s.count("FearGreed")
	if s.FearGreedErr != nil {
		return gatemcp.Snapshot[gatemcp.FearGreed]{}, s.FearGreedErr
	}
	change := 3.0
	return gatemcp.Snapshot[gatemcp.FearGreed]{Value: gatemcp.FearGreed{Value: 61, Label: "Greed", Change24h: &change}, At: s.At, TTL: time.Hour}, nil
}

func (s *Source) News(context.Context) (gatemcp.Snapshot[[]gatemcp.NewsItem], error) {
	s.count("News")
	return gatemcp.Snapshot[[]gatemcp.NewsItem]{Value: s.NewsItems, At: s.NewsAt, TTL: s.NewsTTL}, nil
}

func (s *Source) Announcements(context.Context) (gatemcp.Snapshot[[]gatemcp.NewsItem], error) {
	s.count("Announcements")
	return gatemcp.Snapshot[[]gatemcp.NewsItem]{Value: []gatemcp.NewsItem{{Title: "Maintenance window scheduled", Source: "gate.io", PublishedAt: s.At.UnixMilli()}}, At: s.At, TTL: time.Hour}, nil
}

func (s *Source) GateAnnouncements(context.Context) (gatemcp.Snapshot[[]gatemcp.NewsItem], error) {
	s.count("GateAnnouncements")
	return gatemcp.Snapshot[[]gatemcp.NewsItem]{Value: []gatemcp.NewsItem{{Title: "New listing: C04USDT perpetual", Source: "gate.io", PublishedAt: s.At.UnixMilli()}}, At: s.At, TTL: time.Hour}, nil
}

func (s *Source) Sentiment(context.Context, string) (gatemcp.Snapshot[gatemcp.Sentiment], error) {
	s.count("Sentiment")
	return gatemcp.Snapshot[gatemcp.Sentiment]{Value: gatemcp.Sentiment{OverallSentiment: 0.18, SentimentLabel: "slightly bullish"}, At: s.At, TTL: time.Hour}, nil
}

func (s *Source) HotTopics(context.Context, string) (gatemcp.Snapshot[[]gatemcp.HotTopic], error) {
	s.count("HotTopics")
	return gatemcp.Snapshot[[]gatemcp.HotTopic]{Value: []gatemcp.HotTopic{{Direction: "up", Summary: "BTC dominance rising"}}, At: s.At, TTL: time.Hour}, nil
}

func (s *Source) MentionBurst(context.Context, string) (gatemcp.Snapshot[gatemcp.MentionBurst], error) {
	s.count("MentionBurst")
	return gatemcp.Snapshot[gatemcp.MentionBurst]{Value: gatemcp.MentionBurst{IsBurst: true, CurrentMentions: 300, PreviousMentions: 136, GrowthRate: 1.2, SentimentDirection: "bullish"}, At: s.At, TTL: time.Hour}, nil
}

func (s *Source) MacroContext(context.Context) (gatemcp.Snapshot[gatemcp.MacroContext], error) {
	s.count("MacroContext")
	return gatemcp.Snapshot[gatemcp.MacroContext]{Value: gatemcp.MacroContext{FedFundsRate: &gatemcp.MacroIndicatorValue{Value: 4.5}, UpcomingEvents: []gatemcp.MacroEvent{{EventName: "CPI", EventDate: "2026-12-30", DaysAway: 3, Imminent: true}}}, At: s.At, TTL: time.Hour}, nil
}

func (s *Source) ExchangeReserves(context.Context, string) (gatemcp.Snapshot[gatemcp.ExchangeReserves], error) {
	s.count("ExchangeReserves")
	return gatemcp.Snapshot[gatemcp.ExchangeReserves]{Value: gatemcp.ExchangeReserves{ReserveAmount: 1e6, Change24hPct: 0.12, FlowBias: "inflow_pressure"}, At: s.At, TTL: time.Hour}, nil
}

func (s *Source) Liquidations(context.Context) (gate.LiquidationSnapshot, error) {
	s.count("Liquidations")
	return gate.LiquidationSnapshot{Items: []gate.Hotspot{{Contract: "BTC_USDT", Value: 1.23e7, Count: 24}, {Contract: "ETH_USDT", Value: 4.5e6, Count: 9}}, At: s.At, TTL: time.Hour}, nil
}
