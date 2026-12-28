package kernel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"nofx/market"
	"nofx/mcp"
	"nofx/provider/gate"
	"nofx/provider/gatemcp"
	"nofx/store"
)

// MarketReferenceSummaryTokenBudget bounds the rendered market reference
// section with the same estimator as the prompt gate. The config-level
// estimate reserves the same 600 tokens for a non-empty selection, so a
// summary that fits here never breaks the input budget a strategy was saved
// against.
const MarketReferenceSummaryTokenBudget = 600

// maxSaneMarketUSD guards against corrupt upstream scale anomalies (e.g. $87 quadrillion).
const maxSaneMarketUSD = 1e14

func saneMarketUSD(v float64) bool {
	return v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0) && v <= maxSaneMarketUSD
}

func formatMarketUSD(v float64) string {
	if !saneMarketUSD(v) {
		return "[n/a]"
	}
	switch abs := math.Abs(v); {
	case abs >= 1e12:
		return fmt.Sprintf("$%.2fT", v/1e12)
	case abs >= 1e9:
		return fmt.Sprintf("$%.2fB", v/1e9)
	case abs >= 1e6:
		return fmt.Sprintf("$%.2fM", v/1e6)
	default:
		return fmt.Sprintf("$%.0f", v)
	}
}

func formatMarketPrice(v float64) string {
	if !saneMarketUSD(v) {
		return "[n/a]"
	}
	return fmt.Sprintf("$%.0f", v)
}

// MarketReferenceSnapshot is the frozen market reference data of one decision
// round, shared by the prompt summary, the read-only tool and the audit. Only
// the strategy's selected keys are collected up front (AC-13); an unselected
// key is fetched on demand through Source at the same frozen instant, so the
// detail API, the tool and the summary stay comparable (AC-15).
type MarketReferenceSnapshot struct {
	CollectedAt time.Time
	References  map[string]gate.MarketReference
	Source      gate.ReferenceSource
}

// CollectMarketReferenceSnapshot assembles the selected keys in parallel from
// one source at one frozen instant. A source failure stays inside its own
// item (status failed); it never blocks the other items.
func CollectMarketReferenceSnapshot(ctx context.Context, selection []string, src gate.ReferenceSource, now time.Time) *MarketReferenceSnapshot {
	if ctx == nil {
		ctx = context.Background()
	}
	snap := &MarketReferenceSnapshot{
		CollectedAt: now,
		References:  make(map[string]gate.MarketReference, len(selection)),
		Source:      src,
	}
	keys := make([]string, 0, len(selection))
	seen := make(map[string]bool, len(selection))
	for _, key := range selection {
		if seen[key] || !store.IsValidMarketReference(key) {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
	results := make([]gate.MarketReference, len(keys))
	var wg sync.WaitGroup
	for i, key := range keys {
		wg.Add(1)
		go func(i int, key string) {
			defer wg.Done()
			ref, err := gate.BuildMarketReference(ctx, key, src, now)
			if err != nil {
				// Only an unknown key errors and the loop above rejects those;
				// a failure here is still reported inside the item, never as zero.
				ref = gate.MarketReference{Key: key, Status: gate.ReferenceStatusFailed, Items: []any{}}
			}
			results[i] = ref
		}(i, key)
	}
	wg.Wait()
	for i, key := range keys {
		snap.References[key] = results[i]
	}
	return snap
}

// Lookup returns one of the twelve inputs as this round sees it. A collected
// key comes from the frozen snapshot; an unselected key is fetched on demand.
// It is read-only: a ranking never grants trading eligibility (AC-04).
func (s *MarketReferenceSnapshot) Lookup(ctx context.Context, key string) (gate.MarketReference, error) {
	if !store.IsValidMarketReference(key) {
		return gate.MarketReference{}, fmt.Errorf("unknown market reference key %q", key)
	}
	if s != nil {
		if ref, ok := s.References[key]; ok {
			return ref, nil
		}
		if s.Source != nil {
			return gate.BuildMarketReference(ctx, key, s.Source, s.CollectedAt)
		}
	}
	return gate.MarketReference{}, fmt.Errorf("market reference %q was not collected this round", key)
}

// MarketReferenceRelevance names the contracts a board keeps beyond its top
// three: each candidate (for a grid, its symbol) and each held position.
// Relevance only decides what the summary shows; it never grants eligibility.
type MarketReferenceRelevance map[string][]string

const (
	relevanceCandidate = "candidate"
	relevancePosition  = "position"
)

var relevanceOrder = []string{relevanceCandidate, relevancePosition}

func (r MarketReferenceRelevance) add(symbol, reason string) {
	key := market.Normalize(symbol)
	if key == "" {
		return
	}
	for _, existing := range r[key] {
		if existing == reason {
			return
		}
	}
	r[key] = append(r[key], reason)
}

// RelevanceFromContext derives the relevance map from the round's candidates
// and held positions.
func RelevanceFromContext(ctx *Context) MarketReferenceRelevance {
	relevant := MarketReferenceRelevance{}
	if ctx == nil {
		return relevant
	}
	for _, coin := range ctx.CandidateCoins {
		relevant.add(coin.Symbol, relevanceCandidate)
	}
	for _, pos := range ctx.Positions {
		relevant.add(pos.Symbol, relevancePosition)
	}
	return relevant
}

// GridRelevance treats the grid symbol as the grid's only candidate.
func GridRelevance(symbol string) MarketReferenceRelevance {
	relevant := MarketReferenceRelevance{}
	relevant.add(symbol, relevanceCandidate)
	return relevant
}

// MarketReferenceSummary is the budget-constrained rendering of one round's
// selected market reference plus the per-item record the audit keeps.
type MarketReferenceSummary struct {
	Selection   []string
	CollectedAt time.Time
	Text        string
	Items       map[string]store.MarketReferenceItemState
	Trimmed     []string
	TrimNotes   []string
	Tokens      int
}

// Audit freezes the summary as the decision record's copy. RequestStatus
// starts as not_sent: a summary is only proven sent by the caller that made
// the request.
func (s *MarketReferenceSummary) Audit() *store.MarketReferenceAudit {
	if s == nil {
		return nil
	}
	sum := sha256.Sum256([]byte(s.Text))
	items := make(map[string]store.MarketReferenceItemState, len(s.Items))
	for key, state := range s.Items {
		items[key] = state
	}
	return &store.MarketReferenceAudit{
		Selection:     append([]string(nil), s.Selection...),
		CollectedAt:   s.CollectedAt,
		SummaryHash:   hex.EncodeToString(sum[:]),
		SummaryText:   s.Text,
		Items:         items,
		Trimmed:       append([]string(nil), s.Trimmed...),
		TrimNotes:     append([]string(nil), s.TrimNotes...),
		Tokens:        s.Tokens,
		RequestStatus: store.MarketRequestNotSent,
	}
}

// ModelRequestStatus classifies whether the request that carried this round's
// input reached the model (AC-10). The transport's own evidence decides: a
// failure it marks as never written, no usage record, or a client trace with
// no HTTP attempt is not_sent; a request that was written and failed without a
// confirmed receipt is receipt_unknown. Neither counts as a successful call.
func ModelRequestStatus(usage *ModelUsage, callErr error) string {
	if callErr != nil && errors.Is(callErr, mcp.ErrRequestNotSent) {
		return store.MarketRequestNotSent
	}
	if usage == nil {
		return store.MarketRequestNotSent
	}
	confirmed := usage.FinishReason != "" || usage.UsagePresent || usage.RequestID != ""
	for _, attempt := range usage.AttemptDetails {
		if attempt.Result == "success" || attempt.RequestID != "" || attempt.FinishReason != "" || attempt.UsagePresent {
			confirmed = true
		}
	}
	if callErr == nil || confirmed {
		return store.MarketRequestSent
	}
	if usage.Attempts == 0 {
		return store.MarketRequestNotSent
	}
	return store.MarketRequestReceiptUnknown
}

// BuildMarketReferenceSummary renders the selected keys in the fixed enum
// order from one frozen snapshot: each board's top three plus its relevant
// contracts, deduplicated by contract and trimmed to the budget. Captions and
// secondary titles go first, then irrelevant board items; the trim scope is
// recorded per key.
func BuildMarketReferenceSummary(snap *MarketReferenceSnapshot, selection []string, relevant MarketReferenceRelevance, budget int, lang Language) *MarketReferenceSummary {
	if budget <= 0 {
		budget = MarketReferenceSummaryTokenBudget
	}
	zh := lang == LangChinese
	summary := &MarketReferenceSummary{Items: map[string]store.MarketReferenceItemState{}}
	if snap != nil {
		summary.CollectedAt = snap.CollectedAt
	}
	selected := make(map[string]bool, len(selection))
	for _, key := range selection {
		selected[key] = true
	}
	var sections []*refSection
	for _, key := range store.MarketReferenceKeys {
		if !selected[key] {
			continue
		}
		summary.Selection = append(summary.Selection, key)
		var ref gate.MarketReference
		collected := false
		if snap != nil {
			ref, collected = snap.References[key]
		}
		if !collected {
			ref = gate.MarketReference{Key: key, Status: "not_collected", Items: []any{}}
		}
		section := buildReferenceSection(key, ref, relevant, zh)
		section.state.Status = string(ref.Status)
		summary.Items[key] = section.state
		sections = append(sections, section)
	}

	levels := make([]int, len(sections))
	text := renderReferenceSections(sections, levels, zh)
	if estimateTextTokens(text) <= budget {
		return summary.finish(text, sections)
	}
	markTrim := func(i int, scope, note string) {
		if sections[i].state.Trim == "" {
			summary.Trimmed = append(summary.Trimmed, sections[i].key)
		} else {
			sections[i].state.Trim += ", "
		}
		sections[i].state.Trim += scope
		summary.TrimNotes = append(summary.TrimNotes, sections[i].key+": "+note)
	}
	// 1. Secondary captions: sub-sources and the exclusion counts.
	for i := range sections {
		if levels[i] < 1 && (len(sections[i].captions) > 0 || sections[i].excluded != "") {
			levels[i] = 1
			markTrim(i, "captions", "secondary captions dropped")
		}
	}
	text = renderReferenceSections(sections, levels, zh)
	if estimateTextTokens(text) <= budget {
		return summary.finish(text, sections)
	}
	// 2. Secondary titles: news and announcements keep one title each.
	for i := range sections {
		if len(sections[i].titles) > 1 {
			if levels[i] < 2 {
				levels[i] = 2
			}
			markTrim(i, "titles", "secondary titles dropped")
		}
	}
	text = renderReferenceSections(sections, levels, zh)
	if estimateTextTokens(text) <= budget {
		return summary.finish(text, sections)
	}
	// 3. Irrelevant board items, from the last selected board backwards. A board
	//    left without any relevant contract is dropped as a whole.
	for i := len(sections) - 1; i >= 0; i-- {
		if !sections[i].hasIrrelevant() {
			continue
		}
		levels[i] = 3
		if sections[i].hasRelevant() {
			markTrim(i, "irrelevant items", "top-three items without a candidate or position dropped")
		} else {
			markTrim(i, "irrelevant items, dropped", "board dropped: no candidate or position in it")
		}
		text = renderReferenceSections(sections, levels, zh)
		if estimateTextTokens(text) <= budget {
			return summary.finish(text, sections)
		}
	}
	// 4. Essential material still over budget: the hard prompt gate decides.
	summary.TrimNotes = append(summary.TrimNotes, "still over budget after trims; the prompt gate applies")
	return summary.finish(text, sections)
}

// finish stores the rendered text and copies the per-item states after the
// trim pass, so the audit records the trims that were actually applied.
func (s *MarketReferenceSummary) finish(text string, sections []*refSection) *MarketReferenceSummary {
	s.Text = text
	s.Tokens = estimateTextTokens(text)
	for _, section := range sections {
		s.Items[section.key] = section.state
	}
	return s
}

func estimateTextTokens(text string) int {
	if strings.TrimSpace(text) == "" {
		return 0
	}
	return store.EstimatePromptTokens("", text)
}

// refSection is one selected key split by trim class: the head line with its
// lead value and inline items, secondary titles, and captions.
type refSection struct {
	key      string
	head     string
	lead     string
	items    []refItem
	titles   []string
	captions []string
	excluded string
	board    bool
	state    store.MarketReferenceItemState
}

type refItem struct {
	text     string
	relevant bool
}

func (s *refSection) hasIrrelevant() bool {
	for _, item := range s.items {
		if !item.relevant {
			return true
		}
	}
	return false
}

func (s *refSection) hasRelevant() bool {
	for _, item := range s.items {
		if item.relevant {
			return true
		}
	}
	return false
}

// render writes one section at a trim level: 0 full, 1 without captions,
// 2 without secondary titles, 3 with relevant board items only.
func (s *refSection) render(level int) string {
	if s.board && level >= 3 && !s.hasRelevant() {
		return ""
	}
	inline := make([]string, 0, len(s.items)+1)
	if s.lead != "" {
		inline = append(inline, s.lead)
	}
	for _, item := range s.items {
		if level >= 3 && !item.relevant {
			continue
		}
		inline = append(inline, item.text)
	}
	line := s.head
	if len(inline) > 0 {
		line += " " + strings.Join(inline, " | ")
	}
	if level < 1 && s.excluded != "" {
		line += " (" + s.excluded + ")"
	}
	lines := []string{line}
	if level < 2 {
		for _, title := range s.titles {
			lines = append(lines, "  - "+title)
		}
	}
	if level < 1 {
		for _, caption := range s.captions {
			lines = append(lines, "  - "+caption)
		}
	}
	return strings.Join(lines, "\n")
}

func renderReferenceSections(sections []*refSection, levels []int, zh bool) string {
	lines := make([]string, 0, len(sections)*2)
	for i, section := range sections {
		if rendered := section.render(levels[i]); rendered != "" {
			lines = append(lines, rendered)
		}
	}
	heading := "## Market Reference"
	if zh {
		heading = "## 市场参考"
	}
	return heading + "\n" + strings.Join(lines, "\n") + "\n"
}

func referenceLabel(key string, zh bool) string {
	labels := map[string][2]string{
		"gainers":              {"Gainers", "涨幅榜"},
		"losers":               {"Losers", "跌幅榜"},
		"turnover":             {"Turnover", "成交额榜"},
		"funding_positive":     {"Funding positive", "正资金费率榜"},
		"funding_negative":     {"Funding negative", "负资金费率榜"},
		"liquidations":         {"Liquidations", "清算热点"},
		"overview":             {"Market Overview", "市场总览"},
		"fear_greed":           {"Fear & Greed", "恐惧贪婪"},
		"btc_social":           {"BTC Social", "BTC 社交"},
		"btc_news":             {"BTC News", "BTC 新闻"},
		"market_announcements": {"Market Announcements", "市场公告"},
		"gate_announcements":   {"Gate Announcements", "Gate 公告"},
	}
	if zh {
		return labels[key][1]
	}
	return labels[key][0]
}

func statusLabel(status gate.ReferenceStatus, zh bool) string {
	switch status {
	case gate.ReferenceStatusStale:
		if zh {
			return "已过期"
		}
		return "expired"
	case gate.ReferenceStatusUnknown:
		if zh {
			return "时点未知"
		}
		return "as of unknown"
	default:
		return "ok"
	}
}

// sectionMeta is the compact time and freshness stamp on a main section; the
// source name stays with failures and captions, where it tells items apart.
func sectionMeta(at *time.Time, status gate.ReferenceStatus, zh bool) string {
	stamp := "as of unknown"
	if zh {
		stamp = "时点未知"
	}
	if at != nil && !at.IsZero() {
		stamp = at.UTC().Format(time.RFC3339)
	}
	if status == gate.ReferenceStatusOK || status == gate.ReferenceStatusUnknown {
		return "(" + stamp + ")"
	}
	return fmt.Sprintf("(%s, %s)", stamp, statusLabel(status, zh))
}

func missingText(reason string, zh bool) string {
	if reason == "" {
		reason = "source unavailable"
	}
	if zh {
		return "[缺失: " + reason + "]"
	}
	return "[missing: " + reason + "]"
}

func notCollectedText(zh bool) string {
	if zh {
		return "[本轮未采集]"
	}
	return "[not collected this round]"
}

func failureReason(ref gate.MarketReference) string {
	if extra, ok := ref.Extras["error"]; ok && extra.Error != "" {
		return extra.Error
	}
	return "source unavailable"
}

func relevanceTags(reasons []string, zh bool) string {
	if len(reasons) == 0 {
		return ""
	}
	ordered := make([]string, 0, len(reasons))
	for _, reason := range relevanceOrder {
		for _, existing := range reasons {
			if existing == reason {
				ordered = append(ordered, existing)
			}
		}
	}
	if zh {
		for i, reason := range ordered {
			if reason == relevanceCandidate {
				ordered[i] = "候选"
			} else {
				ordered[i] = "持仓"
			}
		}
	}
	return "[" + strings.Join(ordered, ",") + "]"
}

func firstAs[T any](items []any) (T, bool) {
	var zero T
	for _, raw := range items {
		if value, ok := raw.(T); ok {
			return value, true
		}
	}
	return zero, false
}

// syntheticMarketReferenceSnapshot is the deterministic, network-free snapshot
// the save-time estimate renders: every selected board carries a full top three
// with the first candidate at rank 14, and every news source carries three
// titles, so the estimate sees the largest section the budget allows.
func syntheticMarketReferenceSnapshot(selection []string, candidate string) *MarketReferenceSnapshot {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	snap := &MarketReferenceSnapshot{CollectedAt: at, References: make(map[string]gate.MarketReference, len(selection))}
	for _, key := range selection {
		ref := gate.MarketReference{Key: key, Source: "synthetic", AsOf: &at, Status: gate.ReferenceStatusOK, Items: []any{}}
		switch key {
		case "gainers", "losers", "turnover", "funding_positive", "funding_negative":
			for i := 0; i < 20; i++ {
				contract := fmt.Sprintf("SYN%02d_USDT", i)
				if i == 13 {
					contract = candidate
				}
				change, price, volume, funding := 5.0-float64(i)*0.2, 100.0+float64(i), 1e9+float64(i)*1e8, 0.0001-float64(i)*0.00001
				ref.Items = append(ref.Items, gate.RankingItem{Contract: contract, Name: contract, Change24hPct: &change, MarkPrice: &price, Volume24h: &volume, FundingRate: &funding})
			}
			ref.Extras = map[string]gate.ReferenceExtra{"excluded": {Source: "synthetic", AsOf: &at, Status: gate.ReferenceStatusOK, Items: []any{gate.ExcludedItem{Contract: "SYNX_USDT", Reason: "missing_ticker"}}}}
		case "liquidations":
			for i := 0; i < 3; i++ {
				ref.Items = append(ref.Items, gate.Hotspot{Contract: fmt.Sprintf("SYN%02d_USDT", i), Value: 1e7 - float64(i)*1e6, Count: 20 - i})
			}
		case "overview":
			fed := 4.5
			ref.Items = []any{gatemcp.MarketOverview{TotalMarketCap: 2.45e12, MarketCapChange24h: 1.2, TotalVolume24h: 8.5e10, BTCPrice: 65000, BTCDominance: 54.3, ETHDominance: 17.1, AltcoinSeasonIndex: 42}}
			ref.Extras = map[string]gate.ReferenceExtra{
				"macro_calendar": {Source: "synthetic", AsOf: &at, Status: gate.ReferenceStatusOK, Items: []any{gatemcp.MacroContext{FedFundsRate: &gatemcp.MacroIndicatorValue{Value: fed}, UpcomingEvents: []gatemcp.MacroEvent{{EventName: "CPI", EventDate: "2026-12-15", DaysAway: 14}}}}},
				"btc_reserve":    {Source: "synthetic", AsOf: &at, Status: gate.ReferenceStatusOK, Items: []any{gatemcp.ExchangeReserves{ReserveAmount: 1e6, Change24hPct: 0.12, FlowBias: "neutral"}}},
			}
		case "fear_greed":
			change := 3.0
			ref.Items = []any{gatemcp.FearGreed{Value: 61, Label: "Greed", Change24h: &change}}
		case "btc_social":
			ref.Items = []any{gatemcp.Sentiment{OverallSentiment: 0.18, SentimentLabel: "slightly bullish"}}
			ref.Extras = map[string]gate.ReferenceExtra{
				"hot_topics":    {Source: "synthetic", AsOf: &at, Status: gate.ReferenceStatusOK, Items: []any{gatemcp.HotTopic{Direction: "up", Summary: "Bitcoin holds above the weekly support as ETF inflows continue"}}},
				"mention_burst": {Source: "synthetic", AsOf: &at, Status: gate.ReferenceStatusOK, Items: []any{gatemcp.MentionBurst{IsBurst: true, CurrentMentions: 300, PreviousMentions: 136, GrowthRate: 1.2}}},
			}
		default:
			for i := 0; i < 3; i++ {
				ref.Items = append(ref.Items, gatemcp.NewsItem{Title: fmt.Sprintf("Macro calendar points to a quiet session before the next inflation print %d", i), Source: "synthetic", PublishedAt: at.Add(-time.Duration(i+1) * time.Hour).UnixMilli()})
			}
		}
		snap.References[key] = ref
	}
	return snap
}

func buildReferenceSection(key string, ref gate.MarketReference, relevant MarketReferenceRelevance, zh bool) *refSection {
	section := &refSection{key: key}
	section.state.Source = ref.Source
	section.state.AsOf = ref.AsOf
	if ref.Status == "not_collected" {
		section.head = fmt.Sprintf("- %s: %s", referenceLabel(key, zh), notCollectedText(zh))
		section.state.Reason = "not collected"
		return section
	}
	if ref.Status == gate.ReferenceStatusFailed {
		section.head = fmt.Sprintf("- %s (%s): %s", referenceLabel(key, zh), ref.Source, missingText(failureReason(ref), zh))
		section.state.Reason = failureReason(ref)
		return section
	}
	section.head = fmt.Sprintf("- %s %s:", referenceLabel(key, zh), sectionMeta(ref.AsOf, ref.Status, zh))

	switch key {
	case "gainers", "losers", "turnover", "funding_positive", "funding_negative", "liquidations":
		section.board = true
		section.items, section.state.Ranks = boardItems(key, ref, relevant, zh)
		if key != "liquidations" {
			section.excluded = excludedSummary(ref)
		}
	case "overview":
		if ov, ok := firstAs[gatemcp.MarketOverview](ref.Items); ok {
			if zh {
				section.lead = fmt.Sprintf("总市值 %s（24h %+.2f%%）| 成交 %s | BTC %s（占比 %.1f%%）| ETH 占比 %.1f%% | 山寨季指数 %.0f",
					formatMarketUSD(ov.TotalMarketCap), ov.MarketCapChange24h, formatMarketUSD(ov.TotalVolume24h),
					formatMarketPrice(ov.BTCPrice), ov.BTCDominance, ov.ETHDominance, ov.AltcoinSeasonIndex)
			} else {
				section.lead = fmt.Sprintf("cap %s (%+.2f%% 24h) | vol %s | BTC %s (dom %.1f%%) | ETH dom %.1f%% | altcoin season %.0f",
					formatMarketUSD(ov.TotalMarketCap), ov.MarketCapChange24h, formatMarketUSD(ov.TotalVolume24h),
					formatMarketPrice(ov.BTCPrice), ov.BTCDominance, ov.ETHDominance, ov.AltcoinSeasonIndex)
			}
		} else {
			section.lead = missingText("unparseable overview", zh)
		}
		if caption, ok := macroCaption(ref.Extras["macro_calendar"], zh); ok {
			section.captions = append(section.captions, caption)
		}
		if caption, ok := reserveCaption(ref.Extras["btc_reserve"], zh); ok {
			section.captions = append(section.captions, caption)
		}
	case "fear_greed":
		if fg, ok := firstAs[gatemcp.FearGreed](ref.Items); ok {
			section.lead = fmt.Sprintf("%.0f %s", fg.Value, fg.Label)
			if fg.Change24h != nil {
				section.lead += fmt.Sprintf(" (%+.0f 24h)", *fg.Change24h)
			}
		} else {
			section.lead = missingText("unparseable fear & greed", zh)
		}
	case "btc_social":
		if sent, ok := firstAs[gatemcp.Sentiment](ref.Items); ok {
			section.lead = fmt.Sprintf("sentiment %.2f %s", sent.OverallSentiment, sent.SentimentLabel)
		} else {
			section.lead = missingText("unparseable sentiment", zh)
		}
		if caption, ok := hotTopicsCaption(ref.Extras["hot_topics"], zh); ok {
			section.captions = append(section.captions, caption)
		}
		if caption, ok := mentionBurstCaption(ref.Extras["mention_burst"], zh); ok {
			section.captions = append(section.captions, caption)
		}
	case "btc_news", "market_announcements", "gate_announcements":
		section.lead, section.titles = newsLines(ref, zh)
	}
	return section
}

// boardItems keeps the top three plus every relevant contract, in rank order,
// one line per contract: a contract in the top three that is also held or a
// candidate appears once with its rank (AC-03).
func boardItems(key string, ref gate.MarketReference, relevant MarketReferenceRelevance, zh bool) ([]refItem, map[string]int) {
	var items []refItem
	ranks := map[string]int{}
	for i, raw := range ref.Items {
		contract, text := "", ""
		switch key {
		case "liquidations":
			hotspot, ok := raw.(gate.Hotspot)
			if !ok {
				continue
			}
			contract = market.Normalize(hotspot.Contract)
			text = fmt.Sprintf("#%d %s %s (%d liq)", i+1, contract, formatMarketUSD(hotspot.Value), hotspot.Count)
		default:
			item, ok := raw.(gate.RankingItem)
			if !ok {
				continue
			}
			contract = market.Normalize(item.Contract)
			text = fmt.Sprintf("#%d %s %s", i+1, contract, rankingValue(key, item))
		}
		reasons := relevant[contract]
		if i >= 3 && len(reasons) == 0 {
			continue
		}
		if tag := relevanceTags(reasons, zh); tag != "" {
			text += " " + tag
			ranks[contract] = i + 1
		}
		items = append(items, refItem{text: text, relevant: len(reasons) > 0})
	}
	return items, ranks
}

func rankingValue(key string, item gate.RankingItem) string {
	switch key {
	case "turnover":
		if item.Volume24h == nil {
			return "[n/a]"
		}
		return formatMarketUSD(*item.Volume24h)
	case "funding_positive", "funding_negative":
		if item.FundingRate == nil {
			return "[n/a]"
		}
		return fmt.Sprintf("%+.4f%%", *item.FundingRate*100)
	default:
		if item.Change24hPct == nil {
			return "[n/a]"
		}
		// A real zero stays +0.00%: it ranks and must not look missing.
		return fmt.Sprintf("%+.2f%%", *item.Change24hPct)
	}
}

func excludedSummary(ref gate.MarketReference) string {
	extra, ok := ref.Extras["excluded"]
	if !ok || len(extra.Items) == 0 {
		return ""
	}
	counts := map[string]int{}
	for _, raw := range extra.Items {
		if excluded, ok := raw.(gate.ExcludedItem); ok {
			counts[excluded.Reason]++
		}
	}
	reasons := make([]string, 0, len(counts))
	for reason := range counts {
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)
	parts := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		parts = append(parts, fmt.Sprintf("%d %s", counts[reason], reason))
	}
	return "excluded: " + strings.Join(parts, ", ")
}

func extraMeta(extra gate.ReferenceExtra, zh bool) string {
	stamp := "as of unknown"
	if extra.AsOf != nil && !extra.AsOf.IsZero() {
		stamp = extra.AsOf.UTC().Format(time.RFC3339)
	}
	switch extra.Status {
	case gate.ReferenceStatusOK, gate.ReferenceStatusUnknown:
		return fmt.Sprintf("%s @ %s", extra.Source, stamp)
	default:
		return fmt.Sprintf("%s @ %s, %s", extra.Source, stamp, statusLabel(extra.Status, zh))
	}
}

func macroCaption(extra gate.ReferenceExtra, zh bool) (string, bool) {
	label := "Macro calendar"
	if zh {
		label = "宏观日历"
	}
	if extra.Status == gate.ReferenceStatusFailed {
		return fmt.Sprintf("%s (%s): %s", label, extra.Source, missingText(extra.Error, zh)), true
	}
	macro, ok := firstAs[gatemcp.MacroContext](extra.Items)
	if !ok {
		return "", false
	}
	var parts []string
	if macro.FedFundsRate != nil && macro.FedFundsRate.Value > 0 {
		parts = append(parts, fmt.Sprintf("Fed %.2f%%", macro.FedFundsRate.Value))
	}
	if len(macro.UpcomingEvents) > 0 {
		event := macro.UpcomingEvents[0]
		text := fmt.Sprintf("next %s %s", event.EventName, event.EventDate)
		if event.DaysAway > 0 {
			text += fmt.Sprintf(" (%.1fd)", event.DaysAway)
		}
		if event.Imminent {
			text += " [IMMINENT]"
		}
		parts = append(parts, text)
	}
	if len(parts) == 0 {
		return "", false
	}
	return fmt.Sprintf("%s (%s): %s", label, extraMeta(extra, zh), strings.Join(parts, " | ")), true
}

func reserveCaption(extra gate.ReferenceExtra, zh bool) (string, bool) {
	label := "Gate BTC reserve"
	if zh {
		label = "Gate BTC 储备"
	}
	if extra.Status == gate.ReferenceStatusFailed {
		return fmt.Sprintf("%s (%s): %s", label, extra.Source, missingText(extra.Error, zh)), true
	}
	reserve, ok := firstAs[gatemcp.ExchangeReserves](extra.Items)
	if !ok || (reserve.Change24hPct == 0 && reserve.ReserveAmount == 0) {
		return "", false
	}
	text := fmt.Sprintf("%+.2f%%", reserve.Change24hPct)
	if reserve.FlowBias != "" {
		text += " " + reserve.FlowBias
	}
	return fmt.Sprintf("%s (%s): %s", label, extraMeta(extra, zh), text), true
}

func hotTopicsCaption(extra gate.ReferenceExtra, zh bool) (string, bool) {
	label := "Hot topics"
	if zh {
		label = "热点话题"
	}
	if extra.Status == gate.ReferenceStatusFailed {
		return fmt.Sprintf("%s (%s): %s", label, extra.Source, missingText(extra.Error, zh)), true
	}
	var topics []string
	for _, raw := range extra.Items {
		topic, ok := raw.(gatemcp.HotTopic)
		if !ok || strings.TrimSpace(topic.Summary) == "" {
			continue
		}
		direction := topic.Direction
		if direction == "" {
			direction = "neutral"
		}
		topics = append(topics, fmt.Sprintf("[%s] %s", direction, strings.TrimSpace(topic.Summary)))
	}
	if len(topics) == 0 {
		return "", false
	}
	return fmt.Sprintf("%s (%s): %s", label, extraMeta(extra, zh), strings.Join(topics, "; ")), true
}

func mentionBurstCaption(extra gate.ReferenceExtra, zh bool) (string, bool) {
	label := "Mention burst"
	if zh {
		label = "提及异动"
	}
	if extra.Status == gate.ReferenceStatusFailed {
		return fmt.Sprintf("%s (%s): %s", label, extra.Source, missingText(extra.Error, zh)), true
	}
	burst, ok := firstAs[gatemcp.MentionBurst](extra.Items)
	if !ok || (!burst.IsBurst && burst.CurrentMentions == 0) {
		return "", false
	}
	text := fmt.Sprintf("current %d vs previous %d", burst.CurrentMentions, burst.PreviousMentions)
	if burst.GrowthRate != 0 {
		text = fmt.Sprintf("%+.0f%% (current %d vs previous %d)", burst.GrowthRate*100, burst.CurrentMentions, burst.PreviousMentions)
	}
	if burst.SentimentDirection != "" {
		text += " dir=" + burst.SentimentDirection
	}
	return fmt.Sprintf("%s (%s): %s", label, extraMeta(extra, zh), text), true
}

// newsLines keeps at most three titles with their time and source (D5).
func newsLines(ref gate.MarketReference, zh bool) (string, []string) {
	const maxTitles = 3
	var lines []string
	for _, raw := range ref.Items {
		item, ok := raw.(gatemcp.NewsItem)
		if !ok || strings.TrimSpace(item.Title) == "" {
			continue
		}
		stamp := "time unknown"
		if item.PublishedAt > 0 {
			stamp = time.UnixMilli(item.PublishedAt).UTC().Format(time.RFC3339)
		}
		source := item.Source
		if source == "" {
			source = "source unknown"
		}
		lines = append(lines, fmt.Sprintf("%s %s | %s", stamp, source, strings.TrimSpace(item.Title)))
		if len(lines) >= maxTitles {
			break
		}
	}
	if len(lines) == 0 {
		return missingText("no items", zh), nil
	}
	return lines[0], lines[1:]
}
