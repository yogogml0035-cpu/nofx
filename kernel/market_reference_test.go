package kernel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/market"
	"nofx/mcp"
	"nofx/provider/gate"
	"nofx/provider/gate/referencefake"
	"nofx/provider/gatemcp"
	"nofx/store"
)

var frozenAt = time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

var allReferences = append([]string(nil), store.MarketReferenceKeys...)

var btcEthRelevance = MarketReferenceRelevance{
	market.Normalize("BTC_USDT"): {"candidate", "position"},
	market.Normalize("ETH_USDT"): {"candidate"},
}

func sectionOf(t *testing.T, prompt, heading string) string {
	t.Helper()
	start := strings.Index(prompt, heading)
	require.NotEqual(t, -1, start, "missing section %q in:\n%s", heading, prompt)
	rest := prompt[start+len(heading):]
	if next := strings.Index(rest, "\n## "); next >= 0 {
		return strings.TrimRight(heading+rest[:next], "\n")
	}
	return strings.TrimRight(heading+rest, "\n")
}

// AC-01: the normal harness request and the grid prompt carry the same
// selected summary, byte for byte, for one frozen snapshot and selection.
func TestMarketReferenceSummarySameOrderForNormalAndGrid(t *testing.T) {
	src := referencefake.New(frozenAt)
	snap := CollectMarketReferenceSnapshot(context.Background(), allReferences, src, frozenAt)
	require.Len(t, snap.References, 12)

	ctx, engine, _ := harnessTestFixture()
	ctx.MarketReference = snap
	engine.config.MarketReference = allReferences
	client := &harnessFakeClient{}
	_, err := RunDecisionHarness(ctx, client, engine, "balanced", DefaultHarnessBudget())
	require.NoError(t, err)
	require.NotEmpty(t, client.requests)
	normalSection := sectionOf(t, client.requests[0].Messages[1].Content, "## Market Reference")
	assert.Contains(t, normalSection, "## Market Reference")

	require.Equal(t, GridRelevance("BTCUSDT"), RelevanceFromContext(ctx), "the grid symbol is the grid's only candidate")
	gridSummary := BuildMarketReferenceSummary(snap, allReferences, GridRelevance("BTCUSDT"), MarketReferenceSummaryTokenBudget, LangEnglish)
	gridPrompt := BuildGridUserPrompt(&GridContext{Symbol: "BTCUSDT", CurrentTime: "x", MarketReference: gridSummary}, "en")
	gridSection := sectionOf(t, gridPrompt, "## Market Reference")
	assert.Equal(t, normalSection, gridSection, "grid and normal must send the same market reference section")

	// Building it again from the same frozen inputs is deterministic.
	again := BuildMarketReferenceSummary(snap, allReferences, GridRelevance("BTCUSDT"), MarketReferenceSummaryTokenBudget, LangEnglish)
	assert.Equal(t, gridSummary.Text, again.Text)
	assert.Equal(t, gridSummary.Items, again.Items)
}

// AC-02: with BTC and ETH as the only candidates and a sufficient budget, every
// board keeps its top three and ETH shows up at #14.
func TestMarketReferenceSummaryKeepsTopThreeAndCandidateAtRankFourteen(t *testing.T) {
	src := referencefake.New(frozenAt)
	snap := CollectMarketReferenceSnapshot(context.Background(), []string{"gainers", "losers", "turnover", "funding_positive", "funding_negative"}, src, frozenAt)
	boards := []string{"gainers", "losers", "turnover", "funding_positive", "funding_negative"}
	summary := BuildMarketReferenceSummary(snap, boards, btcEthRelevance, 2000, LangEnglish)
	require.Empty(t, summary.Trimmed)
	lines := map[string]string{}
	for _, line := range strings.Split(summary.Text, "\n") {
		for _, key := range []string{"Gainers", "Losers", "Turnover", "Funding positive", "Funding negative"} {
			if strings.HasPrefix(line, "- "+key+" ") {
				lines[key] = line
			}
		}
	}
	require.Len(t, lines, 5, "all five rankings must render: %s", summary.Text)
	assert.Contains(t, lines["Gainers"], "#1 SOLUSDT +12.30% | #2 BTCUSDT +5.20% [candidate,position] | #3 XRPUSDT +4.10%")
	assert.Contains(t, lines["Gainers"], "#14 ETHUSDT +1.20% [candidate]")
	assert.Contains(t, lines["Losers"], "#1 DOGEUSDT -3.50% | #2 ZEROUSDT +0.00% | #3 ETHUSDT +1.20% [candidate]")
	assert.Contains(t, lines["Turnover"], "#1 BTCUSDT $8.00B [candidate,position] | #2 SOLUSDT $5.00B | #3 ETHUSDT $3.00B [candidate]")
	assert.Contains(t, lines["Funding positive"], "#7 BTCUSDT +0.0100% [candidate,position]")
	assert.Contains(t, lines["Funding negative"], "#5 ETHUSDT -0.0300% [candidate]")
	assert.Contains(t, lines["Gainers"], "excluded: 1 invalid_change, 1 missing_ticker")
	assert.Equal(t, 14, summary.Items["gainers"].Ranks["ETHUSDT"])
	assert.Equal(t, 2, summary.Items["gainers"].Ranks["BTCUSDT"])
	assert.Equal(t, "ok", summary.Items["gainers"].Status)
}

// AC-03: BTC is both in the top three and a held position; it appears once and
// keeps its rank.
func TestMarketReferenceSummaryDeduplicatesHeldContract(t *testing.T) {
	src := referencefake.New(frozenAt)
	snap := CollectMarketReferenceSnapshot(context.Background(), []string{"gainers"}, src, frozenAt)
	summary := BuildMarketReferenceSummary(snap, []string{"gainers"}, btcEthRelevance, MarketReferenceSummaryTokenBudget, LangEnglish)
	gainers := sectionOf(t, summary.Text, "- Gainers")
	assert.Equal(t, 1, strings.Count(gainers, "BTCUSDT"), "BTC must appear once: %s", gainers)
	assert.Contains(t, gainers, "#2 BTCUSDT +5.20% [candidate,position]")
	assert.Equal(t, 1, strings.Count(gainers, "#14 ETHUSDT"))
	assert.Equal(t, 0, strings.Count(gainers, "#15 ETHUSDT"))
}

// AC-07: a fear & greed timeout is missing, expired news is expired, and the
// valid rankings stay usable; nothing is folded into zero or neutral.
func TestMarketReferenceSummaryMarksMissingAndExpired(t *testing.T) {
	src := referencefake.New(frozenAt)
	src.FearGreedErr = context.DeadlineExceeded
	src.NewsAt = frozenAt.Add(-3 * time.Hour)
	src.NewsTTL = time.Hour
	selection := []string{"gainers", "fear_greed", "btc_news"}
	snap := CollectMarketReferenceSnapshot(context.Background(), selection, src, frozenAt)
	summary := BuildMarketReferenceSummary(snap, selection, btcEthRelevance, MarketReferenceSummaryTokenBudget, LangEnglish)

	assert.Contains(t, summary.Text, "- Fear & Greed (gate.mcp.market_overview): [missing: source timeout]")
	assert.Contains(t, summary.Text, "- BTC News ("+frozenAt.Add(-3*time.Hour).Format(time.RFC3339)+", expired): 2026-12-27T08:00:00Z gate.io | Bitcoin holds above weekly support")
	assert.Contains(t, summary.Text, "#1 SOLUSDT +12.30%")
	for _, forbidden := range []string{"Fear & Greed: 0", "Neutral", "[missing: 0]"} {
		assert.NotContains(t, summary.Text, forbidden)
	}
	assert.Equal(t, "failed", summary.Items["fear_greed"].Status)
	assert.Equal(t, "source timeout", summary.Items["fear_greed"].Reason)
	assert.Equal(t, "stale", summary.Items["btc_news"].Status)
	assert.Equal(t, "ok", summary.Items["gainers"].Status)
	assert.Empty(t, summary.Trimmed)
}

func TestMarketReferenceSummaryMarksNotCollected(t *testing.T) {
	snap := &MarketReferenceSnapshot{CollectedAt: frozenAt, References: map[string]gate.MarketReference{}}
	summary := BuildMarketReferenceSummary(snap, []string{"overview"}, nil, MarketReferenceSummaryTokenBudget, LangChinese)
	assert.Equal(t, "## 市场参考\n- 市场总览: [本轮未采集]\n", summary.Text)
	assert.Equal(t, "not_collected", summary.Items["overview"].Status)
}

// The quadrillion-cap guard moves with the renderer: a corrupt upstream value
// is shown as unavailable, never as a huge number.
func TestMarketReferenceOverviewGuardsCorruptQuadrillionMarketCap(t *testing.T) {
	src := referencefake.New(frozenAt)
	snap := CollectMarketReferenceSnapshot(context.Background(), []string{"overview"}, src, frozenAt)
	ref := snap.References["overview"]
	ov := ref.Items[0].(gatemcp.MarketOverview)
	ov.TotalMarketCap = 87_301_790_000_000_000.0
	ref.Items[0] = ov
	snap.References["overview"] = ref
	summary := BuildMarketReferenceSummary(snap, []string{"overview"}, nil, MarketReferenceSummaryTokenBudget, LangChinese)
	assert.Contains(t, summary.Text, "总市值 [n/a]")
	assert.NotContains(t, summary.Text, "87301790000000000")
}

// trimHarness runs the real harness on a frozen snapshot and returns the
// captured request body plus the audit the kernel attached to the decision.
func trimHarness(t *testing.T, selection []string) (string, *store.MarketReferenceAudit, *MarketReferenceSummary) {
	t.Helper()
	src := referencefake.New(frozenAt)
	snap := CollectMarketReferenceSnapshot(context.Background(), selection, src, frozenAt)
	ctx, engine, _ := harnessTestFixture()
	ctx.MarketReference = snap
	engine.config.MarketReference = selection
	ethData := *ctx.MarketDataMap["BTCUSDT"]
	ethData.Symbol = "ETHUSDT"
	ctx.MarketDataMap["ETHUSDT"] = &ethData
	ctx.CandidateCoins = append(ctx.CandidateCoins, CandidateCoin{Symbol: "ETHUSDT", Sources: []string{"static"}})
	summary := BuildMarketReferenceSummary(snap, selection, RelevanceFromContext(ctx), MarketReferenceSummaryTokenBudget, LangEnglish)
	client := &harnessFakeClient{}
	decision, err := RunDecisionHarness(ctx, client, engine, "balanced", DefaultHarnessBudget())
	require.NoError(t, err)
	require.Len(t, client.requests, 1)
	return client.requests[0].Messages[1].Content, decision.MarketReference, summary
}

// AC-08: an over-budget selection trims captions and secondary titles first,
// records the scope, stays inside the budget, and the request carries exactly
// that text while the position and protection evidence around it is intact.
func TestMarketReferenceSummaryTrimsToBudgetWithoutTouchingRiskEvidence(t *testing.T) {
	selection := []string{"gainers", "losers", "turnover", "funding_positive", "funding_negative", "overview", "btc_news"}
	src := referencefake.New(frozenAt)
	snap := CollectMarketReferenceSnapshot(context.Background(), selection, src, frozenAt)
	full := BuildMarketReferenceSummary(snap, selection, btcEthRelevance, 100000, LangEnglish)
	require.Contains(t, full.Text, "excluded:")
	require.Contains(t, full.Text, "Macro calendar")
	require.Contains(t, full.Text, "ETF inflows continue")
	require.Greater(t, full.Tokens, MarketReferenceSummaryTokenBudget, "fixture must overflow the default budget")
	require.Empty(t, full.Trimmed)

	prompt, audit, summary := trimHarness(t, selection)
	assert.LessOrEqual(t, summary.Tokens, MarketReferenceSummaryTokenBudget)
	assert.NotEmpty(t, summary.Trimmed)
	assert.NotEmpty(t, summary.TrimNotes)
	assert.Contains(t, summary.Items["overview"].Trim, "captions")
	assert.Contains(t, summary.Items["gainers"].Trim, "captions", "the exclusion count is a caption")
	assert.Contains(t, summary.Items["btc_news"].Trim, "titles")
	assert.NotContains(t, summary.Text, "excluded:")
	assert.NotContains(t, summary.Text, "ETF inflows continue")
	assert.Contains(t, summary.Text, "#2 BTCUSDT +5.20% [candidate]")
	assert.Contains(t, summary.Text, "#14 ETHUSDT +1.20% [candidate]")
	assert.Contains(t, prompt, summary.Text, "the request must carry exactly the trimmed summary")
	assert.Contains(t, prompt, "## Open Positions")
	assert.Contains(t, prompt, "Risk: notional=", "the risk evidence before the section is untouched")
	require.NotNil(t, audit)
	assert.Equal(t, summary.Text, audit.SummaryText)
	assert.Equal(t, summary.Trimmed, audit.Trimmed)
	assert.Equal(t, summary.Tokens, audit.Tokens)
	assert.Equal(t, store.MarketRequestNotSent, audit.RequestStatus, "the kernel never claims a send; the caller proves it")
}

// When the essential material still exceeds the budget, every trim is
// recorded and the hard prompt gate decides on the rendered text.
func TestMarketReferenceSummaryEssentialOverflowKeepsHardGate(t *testing.T) {
	prompt, audit, summary := trimHarness(t, allReferences)
	assert.Less(t, summary.Tokens, BuildMarketReferenceSummary(&MarketReferenceSnapshot{CollectedAt: frozenAt, References: collectAll(t)}, allReferences, btcEthRelevance, 1<<30, LangEnglish).Tokens)
	assert.Contains(t, strings.Join(summary.TrimNotes, "\n"), "still over budget")
	assert.Contains(t, summary.Items["funding_negative"].Trim, "irrelevant items")
	assert.NotContains(t, summary.Text, "#1 C13USDT -0.0500%", "the irrelevant top of a trimmed board is gone")
	assert.Contains(t, prompt, summary.Text)
	require.NotNil(t, audit)
	assert.Equal(t, summary.Text, audit.SummaryText)
	assert.NotEmpty(t, audit.SummaryHash)
}

func collectAll(t *testing.T) map[string]gate.MarketReference {
	t.Helper()
	return CollectMarketReferenceSnapshot(context.Background(), allReferences, referencefake.New(frozenAt), frozenAt).References
}

func TestCollectMarketReferenceSnapshotFailsSoftPerKey(t *testing.T) {
	src := referencefake.New(frozenAt)
	src.FearGreedErr = errors.New("boom")
	snap := CollectMarketReferenceSnapshot(context.Background(), []string{"fear_greed", "gainers"}, src, frozenAt)
	assert.Equal(t, gate.ReferenceStatusFailed, snap.References["fear_greed"].Status)
	assert.Equal(t, gate.ReferenceStatusOK, snap.References["gainers"].Status)
	assert.Equal(t, frozenAt, snap.CollectedAt)
	assert.Equal(t, 1, src.Called("Symbols"), "one board collects the symbol snapshot once")
}

func referenceToolCall(t *testing.T, snap *MarketReferenceSnapshot, ctx *Context, key string) (string, store.ToolTraceEntry) {
	t.Helper()
	registry := NewReadOnlyToolRegistry(ReadOnlyToolDeps{Context: ctx, MarketReference: snap})
	raw, entry := registry.Execute(context.Background(), 1, mcp.ToolCall{
		ID:       "tc-ref",
		Function: mcp.ToolCallFunction{Name: ToolGetMarketReference, Arguments: `{"key":"` + key + `"}`},
	})
	require.Empty(t, entry.Error, "tool output: %s", raw)
	return raw, entry
}

// AC-13: only selected keys are collected up front; an unselected key is
// fetched by the tool alone, and the other read-only tools stay available.
func TestMarketReferenceToolFetchesUnselectedOnDemandOnly(t *testing.T) {
	src := referencefake.New(frozenAt)
	snap := CollectMarketReferenceSnapshot(context.Background(), []string{"gainers"}, src, frozenAt)
	assert.Equal(t, 1, src.Called("Symbols"))
	for _, method := range []string{"News", "FearGreed", "Overview", "Announcements", "GateAnnouncements", "Liquidations"} {
		assert.Equal(t, 0, src.Called(method), "%s must not be fetched for an unselected key", method)
	}

	ctx, _, _ := harnessTestFixture()
	raw, _ := referenceToolCall(t, snap, ctx, "btc_news")
	assert.Equal(t, 1, src.Called("News"), "the on-demand tool call is the only fetch of an unselected key")
	var ref gate.MarketReference
	require.NoError(t, json.Unmarshal([]byte(raw), &ref))
	assert.Equal(t, "btc_news", ref.Key)
	assert.Contains(t, raw, "Bitcoin holds above weekly support")

	// Selected keys come from the frozen snapshot without a second fetch.
	before := src.Called("Symbols")
	selected, _ := referenceToolCall(t, snap, ctx, "gainers")
	assert.Equal(t, before, src.Called("Symbols"))
	assert.Contains(t, selected, `"key":"gainers"`)

	// Existing read-only tools are unaffected by the selection.
	registry := NewReadOnlyToolRegistry(ReadOnlyToolDeps{Context: ctx, MarketReference: snap})
	metrics, entry := registry.Execute(context.Background(), 1, mcp.ToolCall{
		ID:       "tc-metrics",
		Function: mcp.ToolCallFunction{Name: ToolGetContractMetrics, Arguments: `{"symbol":"BTCUSDT"}`},
	})
	assert.Empty(t, entry.Error, "metrics output: %s", metrics)

	_, entry = registry.Execute(context.Background(), 1, mcp.ToolCall{
		ID:       "tc-bad",
		Function: mcp.ToolCallFunction{Name: ToolGetMarketReference, Arguments: `{"key":"moon"}`},
	})
	assert.NotEmpty(t, entry.Error)
	assert.Contains(t, entry.ResultSummary, "invalid_args")
}

// AC-05: unselected news is readable through the read-only tool and is never
// auto-attached to the round's input.
func TestMarketReferenceToolReadsUnselectedNewsWithoutAttachingIt(t *testing.T) {
	src := referencefake.New(frozenAt)
	selection := []string{"gainers"}
	snap := CollectMarketReferenceSnapshot(context.Background(), selection, src, frozenAt)
	summary := BuildMarketReferenceSummary(snap, selection, btcEthRelevance, MarketReferenceSummaryTokenBudget, LangEnglish)
	assert.NotContains(t, summary.Text, "Bitcoin holds above weekly support")
	assert.NotContains(t, summary.Text, "BTC News")

	ctx, _, _ := harnessTestFixture()
	raw, _ := referenceToolCall(t, snap, ctx, "btc_news")
	assert.Contains(t, raw, "Bitcoin holds above weekly support")
}

// AC-15: under one frozen source and instant, the detail assembler, the
// read-only tool and the automatic summary agree on rank and value.
func TestMarketReferenceDetailToolAndSummaryAgree(t *testing.T) {
	src := referencefake.New(frozenAt)
	snap := CollectMarketReferenceSnapshot(context.Background(), []string{"gainers"}, src, frozenAt)

	detail, err := gate.BuildMarketReference(context.Background(), "gainers", src, frozenAt)
	require.NoError(t, err)
	detailJSON, _ := json.Marshal(detail)
	items := make([]gate.RankingItem, 0, len(detail.Items))
	for _, raw := range detail.Items {
		items = append(items, raw.(gate.RankingItem))
	}
	require.Equal(t, "ETH_USDT", items[13].Contract)
	require.Equal(t, 1.2, *items[13].Change24hPct)

	ctx, _, _ := harnessTestFixture()
	toolJSON, _ := referenceToolCall(t, snap, ctx, "gainers")
	assert.JSONEq(t, string(detailJSON), toolJSON, "the tool must return the same contract, rank and value as the detail API")

	summary := BuildMarketReferenceSummary(snap, []string{"gainers"}, btcEthRelevance, MarketReferenceSummaryTokenBudget, LangEnglish)
	assert.Equal(t, 14, summary.Items["gainers"].Ranks["ETHUSDT"])
	assert.Contains(t, summary.Text, "#14 ETHUSDT +1.20% [candidate]")
	assert.Equal(t, detail.AsOf.UTC(), summary.CollectedAt, "a difference can only be attributed to the collection instant")
}

// The closed set stays read-only: no tool can write, and the reference tool's
// text is data, never an instruction the registry acts on (AC-06).
func TestMarketReferenceToolSetIsReadOnly(t *testing.T) {
	registry := NewReadOnlyToolRegistry(ReadOnlyToolDeps{})
	names := map[string]bool{}
	for _, def := range registry.Definitions() {
		names[def.Function.Name] = true
	}
	assert.Equal(t, map[string]bool{
		ToolGetClosedKlinesSlice: true, ToolGetContractMetrics: true, ToolGetPositionsAndProtection: true,
		ToolGetRecentTradesAndDecision: true, ToolGetTraderMemory: true, ToolGetOrderBookAndFlow: true,
		ToolSimulateTradePlan: true, ToolGetMarketIntelligence: true, ToolGetMarketReference: true,
	}, names)
}

// The save-time estimate follows the v2 selection: a non-empty
// market_reference adds the rendered section (bounded by the summary budget),
// and the pre-v2 three switches add nothing.
func TestStrategyPromptEstimateCountsV2MarketReference(t *testing.T) {
	base := store.GetDefaultStrategyConfig("en")
	base.CoinSource.StaticCoins = []string{"BTCUSDT"}
	base.Indicators.Klines.SelectedTimeframes = []string{"15m"}
	base.Indicators.Klines.PrimaryTimeframe = "15m"

	empty := base
	empty.MarketReference = []string{}
	withAll := base
	withAll.MarketReference = append([]string(nil), store.MarketReferenceKeys...)
	oneBoard := base
	oneBoard.MarketReference = []string{"gainers"}

	emptyTokens := EstimateStrategyPromptTokens(&empty).InputTokens
	oneTokens := EstimateStrategyPromptTokens(&oneBoard).InputTokens
	allTokens := EstimateStrategyPromptTokens(&withAll).InputTokens
	require.Greater(t, oneTokens, emptyTokens, "one selected board must be counted")
	require.Greater(t, allTokens, oneTokens, "twelve selected inputs must cost more than one")
	require.LessOrEqual(t, oneTokens-emptyTokens, MarketReferenceSummaryTokenBudget, "one board renders inside the summary budget")

	legacy := base
	legacy.MarketContext = store.MarketContextConfig{Overview: true, FearGreed: true, NewsSentiment: true}
	assert.Equal(t, emptyTokens, EstimateStrategyPromptTokens(&legacy).InputTokens, "the pre-v2 switches no longer add an estimate")
}

// AC-10: the request status comes from the client's own evidence. A failure
// the transport marks as never written, or a client trace without a single
// HTTP attempt, is not_sent; a request that was written and failed without a
// confirmed receipt is receipt_unknown; neither is a successful call.
func TestModelRequestStatusClassification(t *testing.T) {
	notSent := fmt.Errorf("AI API key not set: %w", mcp.ErrRequestNotSent)
	cases := []struct {
		name  string
		usage *ModelUsage
		err   error
		want  string
	}{
		{name: "nothing was sent", usage: nil, err: nil, want: store.MarketRequestNotSent},
		{name: "prompt gate rejected before the call", usage: nil, err: errors.New("rendered prompt estimate exceeds context window"), want: store.MarketRequestNotSent},
		{name: "transport marked the failure as not written", usage: &ModelUsage{Attempts: 1}, err: fmt.Errorf("AI API call failed: %w", notSent), want: store.MarketRequestNotSent},
		{name: "client trace shows no HTTP attempt", usage: &ModelUsage{Attempts: 0}, err: errors.New("bad request"), want: store.MarketRequestNotSent},
		{name: "written then cut", usage: &ModelUsage{Attempts: 1}, err: errors.New("failed to read response: unexpected EOF"), want: store.MarketRequestReceiptUnknown},
		{name: "written then timed out", usage: &ModelUsage{Attempts: 2}, err: errors.New("Client.Timeout exceeded"), want: store.MarketRequestReceiptUnknown},
		{name: "receipt confirmed", usage: &ModelUsage{Attempts: 1, FinishReason: "stop"}, err: nil, want: store.MarketRequestSent},
		{name: "an earlier attempt confirmed the receipt", usage: &ModelUsage{Attempts: 2, RequestID: "req_1"}, err: errors.New("second round lost"), want: store.MarketRequestSent},
		{name: "all retry attempts failed before writing", usage: &ModelUsage{Attempts: 2}, err: fmt.Errorf("still failed after 2 retries: %w", notSent), want: store.MarketRequestNotSent},
		{name: "earlier attempt confirmed receipt before later not_sent error", usage: &ModelUsage{Attempts: 2, RequestID: "req_1"}, err: notSent, want: store.MarketRequestSent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ModelRequestStatus(tc.usage, tc.err))
		})
	}
}
