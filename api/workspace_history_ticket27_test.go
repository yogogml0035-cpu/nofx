package api

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/store"
)

func ticket27SeedClosedTrade(
	t *testing.T,
	srv *Server,
	accountKey, exchangeID, traderID, prefix string,
	openPrice, closePrice float64,
	startMs int64,
) {
	t.Helper()
	lc, err := srv.store.PositionManagement().ObservePosition(
		accountKey, "BTCUSDT", "LONG", 1, openPrice, openPrice, startMs,
		store.LifecycleOriginSelf, startMs, startMs,
	)
	require.NoError(t, err)
	ticket27OpenPeriod(t, srv, lc, traderID, startMs, openPrice, startMs, 1)
	ticket27SeedFill(t, srv, accountKey, exchangeID, traderID,
		prefix+"-open", prefix+"-order-open", "BTCUSDT", "open_long", 1, openPrice, startMs)
	ticket27SeedFill(t, srv, accountKey, exchangeID, traderID,
		prefix+"-close", prefix+"-order-close", "BTCUSDT", "close_long", 1, closePrice, startMs+1000)
	_, err = srv.store.PositionManagement().CloseMissingLifecycles(
		accountKey, map[string]bool{}, startMs+1000, store.PositionStatusClosed,
	)
	require.NoError(t, err)
}

func TestWorkspaceTicket27AC02BatchContractContributionSeries(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)
	to := time.Now().UTC().Truncate(time.Millisecond)
	base := to.Add(-2 * time.Hour).UnixMilli()

	ticket27Exchange(t, srv, "ex-batch", "user-a", "Gate Batch", "main", "acct-batch")
	ticket27Exchange(t, srv, "ex-batch-unknown", "user-a", "Gate Batch Unknown", "main", "acct-batch-unknown")
	ticket27Trader(t, srv, "t-batch", "user-a", "Batch Trader", "ex-batch", 100, to.Add(-3*time.Hour))
	ticket27Trader(t, srv, "t-batch-cold", "user-a", "Cold Shared", "ex-batch", 100, to.Add(-2*time.Hour))
	ticket27Trader(t, srv, "t-batch-unknown", "user-a", "Unknown Trader", "ex-batch-unknown", 100, to.Add(-time.Hour))
	ticket27SeedClosedTrade(t, srv, "acct-batch", "ex-batch", "t-batch", "batch-known", 100, 105, base)

	lcUnknown, err := srv.store.PositionManagement().ObservePosition(
		"acct-batch-unknown", "ETHUSDT", "LONG", 1, 200, 200, base,
		store.LifecycleOriginSelf, base, base,
	)
	require.NoError(t, err)
	ticket27OpenPeriod(t, srv, lcUnknown, "t-batch-unknown", base, 200, base, 1)
	ticket27SeedFill(t, srv, "acct-batch-unknown", "ex-batch-unknown", "t-batch-unknown",
		"batch-unknown-open", "batch-unknown-order-open", "ETHUSDT", "open_long", 1, 200, base)

	body := fmt.Sprintf(
		`{"trader_ids":["t-batch","t-batch-unknown"],"hours":168,"to":%q}`,
		to.Format(time.RFC3339Nano),
	)
	w := performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw := decodeTicket27JSON(t, w.Body.Bytes())
	assert.Equal(t, 168.0, raw["hours"])
	assert.Equal(t, to.Format(time.RFC3339Nano), raw["to"])
	assert.Contains(t, raw, "traders")
	assert.NotContains(t, raw, "histories", "the old snapshot/percentage batch contract is removed")

	require.Contains(t, raw, "traders")
	traders := raw["traders"].(map[string]any)
	known := traders["t-batch"].(map[string]any)
	assert.Equal(t, "5", known["net"])
	assert.Equal(t, "known", known["state"])
	assert.Equal(t, true, known["complete"])
	assert.Equal(t, "Gate Batch（main）", known["exchange_name"])
	assert.Equal(t, true, known["shared_account"])
	segments := known["segments"].([]any)
	require.NotEmpty(t, segments)
	segment := segments[0].(map[string]any)
	assert.Contains(t, segment, "start")
	assert.Contains(t, segment, "end")
	assert.Equal(t, "5", segment["net"])
	require.NotEmpty(t, segment["points"])
	points := segment["points"].([]any)
	assert.Equal(t, "string", fmt.Sprintf("%T", points[len(points)-1].(map[string]any)["net"]))
	assert.Equal(t, "5", points[len(points)-1].(map[string]any)["net"])
	assert.Contains(t, known, "start")
	assert.Contains(t, known, "end")

	unknown := traders["t-batch-unknown"].(map[string]any)
	assert.Nil(t, unknown["net"], "unknown must be JSON null, never a substituted zero")
	assert.Equal(t, false, unknown["complete"])
	assert.NotEmpty(t, unknown["gaps"])

	badHours := fmt.Sprintf(`{"trader_ids":["t-batch"],"hours":-1,"to":%q}`, to.Format(time.RFC3339Nano))
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, badHours)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

func TestWorkspaceTicket27AC03BatchOwnershipAndStaleRevision(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	base := now.Add(-2 * time.Hour).UnixMilli()

	ticket27Exchange(t, srv, "ex-rev", "user-a", "Gate Rev", "main", "acct-rev")
	ticket27Trader(t, srv, "t-rev", "user-a", "Revision Trader", "ex-rev", 100, now.Add(-3*time.Hour))
	ticket27Trader(t, srv, "b-secret", "user-b", "Secret Trader", "ex-user-b", 100, now.Add(-time.Hour))

	ticket27SeedClosedTrade(t, srv, "acct-rev", "ex-rev", "t-rev", "rev-first", 100, 105, base)

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	summary := decodeTicket27JSON(t, w.Body.Bytes())
	to, ok := summary["to"].(string)
	require.True(t, ok)
	oldRevision := summary["revision"].(float64)

	firstBody := fmt.Sprintf(
		`{"trader_ids":["t-rev"],"hours":168,"to":%q,"revision":%d}`,
		to, int64(oldRevision),
	)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, firstBody)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	first := decodeTicket27JSON(t, w.Body.Bytes())
	assert.Equal(t, oldRevision, first["revision"])
	if assert.Contains(t, first, "traders") {
		assert.Equal(t, "5", first["traders"].(map[string]any)["t-rev"].(map[string]any)["net"])
	}

	// A fact published into the same requested interval creates a new
	// workspace revision after the snapshot the client saw.
	summaryTo, err := time.Parse(time.RFC3339Nano, to)
	require.NoError(t, err)
	ticket27SeedClosedTrade(t, srv, "acct-rev", "ex-rev", "t-rev", "rev-second",
		101, 104, summaryTo.Add(-time.Hour).UnixMilli())

	staleBody := fmt.Sprintf(
		`{"trader_ids":["t-rev"],"hours":168,"to":%q,"revision":%d}`,
		to, int64(oldRevision),
	)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, staleBody)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	stale := decodeTicket27JSON(t, w.Body.Bytes())
	newRevision := stale["revision"].(float64)
	assert.NotEqual(t, oldRevision, newRevision, "409 must carry the new revision")
	assert.Equal(t, "WORKSPACE_REVISION_STALE", stale["code"])

	retryBody := fmt.Sprintf(
		`{"trader_ids":["t-rev"],"hours":168,"to":%q,"revision":%d}`,
		to, int64(newRevision),
	)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, retryBody)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	retried := decodeTicket27JSON(t, w.Body.Bytes())
	assert.Equal(t, newRevision, retried["revision"])
	assert.Equal(t, "8", retried["traders"].(map[string]any)["t-rev"].(map[string]any)["net"],
		"the whole new revision is returned after re-fetch")

	forbidden := fmt.Sprintf(
		`{"trader_ids":["t-rev","b-secret"],"hours":168,"to":%q,"revision":%d}`,
		to, int64(newRevision),
	)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, forbidden)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

func TestWorkspaceTicket27AC10And17BatchSegmentsGapsAnd501PointSampling(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)
	to := time.Now().UTC().Truncate(time.Millisecond)
	from := to.Add(-30 * 24 * time.Hour)
	fromMs, toMs := from.UnixMilli(), to.UnixMilli()
	ticket27Exchange(t, srv, "ex-sample", "user-a", "Gate Sample", "main", "acct-sample")
	ticket27Exchange(t, srv, "ex-switch", "user-a", "Gate Switch", "main", "acct-switch")
	ticket27Trader(t, srv, "t-sample", "user-a", "Sample Trader", "ex-sample", 100, from.Add(-time.Hour))
	ticket27Trader(t, srv, "t-switch", "user-a", "Switch Trader", "ex-switch", 100, from.Add(-time.Hour))

	insertSnapshot := func(account, exchange, trader, key string, segmentFromMs, segmentToMs int64, net, gaps string, known bool) {
		t.Helper()
		state := store.ContributionStateKnown
		complete := true
		if !known {
			state = store.ContributionStateUnknown
			complete = false
		}
		netField := net
		if !known {
			netField = ""
		}
		require.NoError(t, srv.store.GormDB().Table("trader_contribution_snapshots").Create(map[string]any{
			"account_key": account, "exchange_id": exchange, "lifecycle_id": "lc-" + key,
			"period_id": 1, "segment_key": key, "segment_kind": store.ContributionSegmentTrader,
			"segment_source": store.ContributionSourceManagementPeriod, "trader_id": trader,
			"from_ms": segmentFromMs, "to_ms": segmentToMs, "scope_from_ms": fromMs, "scope_to_ms": toMs,
			"revision": 1, "pending_review": false, "complete": complete,
			"amount_known": known, "state": state, "realized_gross": netField,
			"floating_pnl": "0", "fees": "0", "funding": "0", "opening_unrealized": "0",
			"ending_unrealized": "0", "known_subtotal": netField, "net": netField,
			"gaps_json": gaps, "evidence_ids_json": "[]", "operation_ids_json": "[]",
			"applied_cursor_ids_json": "[]", "calculated_at_ms": toMs, "supersedes_id": 0,
		}).Error)
	}

	// 510 chronological segments in a 30-day window. The early +100 peak
	// must survive the 501-point cap.
	rows := make([]map[string]any, 0, 510)
	for i := 0; i < 510; i++ {
		segmentFrom := fromMs + int64(i)*(24*time.Hour.Milliseconds())
		segmentTo := segmentFrom + time.Hour.Milliseconds()
		net := "-0.1"
		if i == 5 {
			net = "100"
		}
		rows = append(rows, map[string]any{
			"account_key": "acct-sample", "exchange_id": "ex-sample", "lifecycle_id": fmt.Sprintf("lc-sample-%03d", i),
			"period_id": 1, "segment_key": fmt.Sprintf("seg-sample-%03d", i), "segment_kind": store.ContributionSegmentTrader,
			"segment_source": store.ContributionSourceManagementPeriod, "trader_id": "t-sample",
			"from_ms": segmentFrom, "to_ms": segmentTo, "scope_from_ms": fromMs, "scope_to_ms": toMs,
			"revision": 1, "pending_review": false, "complete": true,
			"amount_known": true, "state": store.ContributionStateKnown, "realized_gross": net,
			"floating_pnl": "0", "fees": "0", "funding": "0", "opening_unrealized": "0",
			"ending_unrealized": "0", "known_subtotal": net, "net": net,
			"gaps_json": "[]", "evidence_ids_json": "[]", "operation_ids_json": "[]",
			"applied_cursor_ids_json": "[]", "calculated_at_ms": toMs, "supersedes_id": 0,
		})
	}
	// 510 hourly segments only span ~21 days, still inside 30-day window.
	require.NoError(t, srv.store.GormDB().Transaction(func(tx *gorm.DB) error {
		for _, row := range rows {
			if err := tx.Table("trader_contribution_snapshots").Create(row).Error; err != nil {
				return err
			}
		}
		return nil
	}))

	// Separate trader with an unknown gap plus a second account shows both gap
	// and account-switch borders without connecting the segments.
	insertSnapshot("acct-switch", "ex-switch", "t-switch", "seg-switch-a1", fromMs, fromMs+int64(time.Hour/time.Millisecond), "2", "[]", true)
	insertSnapshot("acct-switch", "ex-switch", "t-switch", "seg-switch-a2", fromMs+int64(time.Hour/time.Millisecond), fromMs+int64(2*time.Hour/time.Millisecond), "3", "[]", true)
	insertSnapshot("acct-switch", "ex-switch", "t-switch", "seg-switch-unknown", fromMs+int64(3*time.Hour/time.Millisecond), fromMs+int64(4*time.Hour/time.Millisecond), "", `[{"code":"missing_mark","evidence_id":"gap-1"}]`, false)
	insertSnapshot("acct-switch", "ex-switch", "t-switch", "seg-switch-a3", fromMs+int64(4*time.Hour/time.Millisecond), fromMs+int64(5*time.Hour/time.Millisecond), "4", "[]", true)
	insertSnapshot("acct-sample", "ex-sample", "t-switch", "seg-switch-b", fromMs+int64(5*time.Hour/time.Millisecond), fromMs+int64(6*time.Hour/time.Millisecond), "5", "[]", true)

	body := fmt.Sprintf(
		`{"trader_ids":["t-sample","t-switch"],"hours":720,"to":%q}`,
		to.Format(time.RFC3339Nano),
	)
	w := performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw := decodeTicket27JSON(t, w.Body.Bytes())
	require.Contains(t, raw, "traders")
	traders := raw["traders"].(map[string]any)
	sample := traders["t-sample"].(map[string]any)
	sampleSegments := sample["segments"].([]any)
	totalPoints := 0
	foundEarlyPeak := false
	for _, rawSegment := range sampleSegments {
		for _, rawPoint := range rawSegment.(map[string]any)["points"].([]any) {
			totalPoints++
			if rawPoint.(map[string]any)["net"] == "100" {
				foundEarlyPeak = true
			}
		}
	}
	assert.LessOrEqual(t, totalPoints, 501, "response series is capped at 501 points")
	assert.True(t, foundEarlyPeak, "30-day sampling must retain the early peak")

	switcher := traders["t-switch"].(map[string]any)
	switchSegments := switcher["segments"].([]any)
	assert.GreaterOrEqual(t, len(switchSegments), 3, "gap and account switch split segments")
	seenAccounts := map[string]bool{}
	for _, rawSegment := range switchSegments {
		segment := rawSegment.(map[string]any)
		seenAccounts[segment["account_key"].(string)] = true
		assert.NotEmpty(t, segment["points"])
	}
	assert.Equal(t, map[string]bool{"acct-switch": true, "acct-sample": true}, seenAccounts)
	assert.NotEmpty(t, switcher["gaps"])
}

func TestWorkspaceTicket27AC10FragmentedSourceSegmentsStayNonEmpty(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)
	to := time.Now().UTC().Truncate(time.Millisecond)
	from := to.Add(-30 * time.Hour)
	fromMs, toMs := from.UnixMilli(), to.UnixMilli()
	ticket27Exchange(t, srv, "ex-fragments", "user-a", "Gate Fragments", "main", "acct-fragments")
	ticket27Trader(t, srv, "t-fragments", "user-a", "Fragments Trader", "ex-fragments", 200, from.Add(-time.Hour))

	stepMs := (3 * time.Minute).Milliseconds()
	durationMs := (2 * time.Minute).Milliseconds()
	rows := make([]map[string]any, 0, 501)
	var lastEndMs int64
	for i := 0; i < 501; i++ {
		startMs := fromMs + int64(i)*stepMs
		endMs := startMs + durationMs
		lastEndMs = endMs
		net := "-0.25"
		if i%2 == 0 {
			net = "0.5"
		}
		if i == 10 {
			net = "20"
		}
		rows = append(rows, map[string]any{
			"account_key": "acct-fragments", "exchange_id": "ex-fragments",
			"lifecycle_id": fmt.Sprintf("lc-fragment-%03d", i), "period_id": 1,
			"segment_key":    fmt.Sprintf("seg-fragment-%03d", i),
			"segment_kind":   store.ContributionSegmentTrader,
			"segment_source": store.ContributionSourceManagementPeriod,
			"trader_id":      "t-fragments", "from_ms": startMs, "to_ms": endMs,
			"scope_from_ms": fromMs, "scope_to_ms": toMs,
			"revision": 1, "pending_review": false, "complete": true,
			"amount_known": true, "state": store.ContributionStateKnown,
			"realized_gross": net, "floating_pnl": "0", "fees": "0",
			"funding": "0", "opening_unrealized": "0", "ending_unrealized": "0",
			"known_subtotal": net, "net": net, "gaps_json": "[]",
			"evidence_ids_json": "[]", "operation_ids_json": "[]",
			"applied_cursor_ids_json": "[]", "calculated_at_ms": toMs, "supersedes_id": 0,
		})
	}
	require.NoError(t, srv.store.GormDB().Transaction(func(tx *gorm.DB) error {
		for _, row := range rows {
			if err := tx.Table("trader_contribution_snapshots").Create(row).Error; err != nil {
				return err
			}
		}
		return nil
	}))

	body := fmt.Sprintf(`{"trader_ids":["t-fragments"],"hours":30,"to":%q}`, to.Format(time.RFC3339Nano))
	w := performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	series := decodeTicket27JSON(t, w.Body.Bytes())["traders"].(map[string]any)["t-fragments"].(map[string]any)
	segments := series["segments"].([]any)

	totalPoints, emptySegments := 0, 0
	foundEarlyPeak, foundLastEndpoint := false, false
	for _, rawSegment := range segments {
		points := rawSegment.(map[string]any)["points"].([]any)
		totalPoints += len(points)
		if len(points) == 0 {
			emptySegments++
			continue
		}
		for _, rawPoint := range points {
			point := rawPoint.(map[string]any)
			if point["net"] == "20" {
				foundEarlyPeak = true
			}
			if point["timestamp"] == time.UnixMilli(lastEndMs).UTC().Format(time.RFC3339Nano) {
				foundLastEndpoint = true
			}
		}
	}
	assert.Len(t, segments, 501)
	assert.Zero(t, emptySegments, "every source segment must retain at least one point under the 501-point cap")
	assert.Equal(t, 501, totalPoints)
	assert.True(t, foundEarlyPeak, "fragmented sampling must retain the global peak")
	assert.True(t, foundLastEndpoint, "fragmented sampling must retain the final source endpoint")
	t.Logf("AC-10 fragmented: source_segments=%d total_points=%d empty_segments=%d early_peak=%t last_endpoint=%t",
		len(segments), totalPoints, emptySegments, foundEarlyPeak, foundLastEndpoint)
}

func TestWorkspaceTicket27AC11IndependentPrincipalReturnOnlyWhenProvable(t *testing.T) {
	run := func(t *testing.T, shared, jump bool) (map[string]any, string) {
		srv, tokenA, _ := newWorkspaceAPITestEnv(t)
		forbidExchangeProbes(t)
		to := time.Now().UTC().Truncate(time.Millisecond)
		from := to.Add(-24 * time.Hour)
		ticket27Exchange(t, srv, "ex-return", "user-a", "Gate Return", "main", "acct-return")
		if shared {
			ticket27Trader(t, srv, "t-return-other", "user-a", "Other", "ex-return", 200, from)
		}
		ticket27Trader(t, srv, "t-return", "user-a", "Return Trader", "ex-return", 200, from.Add(-time.Hour))
		ticket27SeedClosedTrade(t, srv, "acct-return", "ex-return", "t-return", "return-trade", 100, 110, from.Add(2*time.Hour).UnixMilli())
		ticket27SaveEquity(t, srv, "t-return", from, 200, 200)
		closing := 210.0
		if jump {
			closing = 220
		}
		ticket27SaveEquity(t, srv, "t-return", to, closing, closing)
		body := fmt.Sprintf(`{"trader_ids":["t-return"],"hours":24,"to":%q}`, to.Format(time.RFC3339Nano))
		w := performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, body)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		raw := decodeTicket27JSON(t, w.Body.Bytes())
		require.Contains(t, raw, "traders")
		series := raw["traders"].(map[string]any)["t-return"].(map[string]any)
		return series, raw["to"].(string)
	}

	t.Run("exclusive account without capital jump", func(t *testing.T) {
		series, _ := run(t, false, false)
		assert.Equal(t, "10", series["net"])
		value, ok := series["return"].(float64)
		require.True(t, ok, "series=%v", series)
		assert.InDelta(t, 0.05, value, 1e-9)
	})
	t.Run("shared account omits return", func(t *testing.T) {
		series, _ := run(t, true, false)
		assert.NotContains(t, series, "return")
	})
	t.Run("capital jump omits return", func(t *testing.T) {
		series, _ := run(t, false, true)
		assert.NotContains(t, series, "return")
	})
}

func TestWorkspaceTicket27BatchRangeIsHalfOpenAtTo(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)
	to := time.Now().UTC().Truncate(time.Millisecond)
	from := to.Add(-time.Hour)
	ticket27Exchange(t, srv, "ex-half", "user-a", "Gate Half", "main", "acct-half")
	ticket27Trader(t, srv, "t-half", "user-a", "Half-open Trader", "ex-half", 100, from.Add(-time.Hour))
	require.NoError(t, srv.store.GormDB().Table("trader_contribution_snapshots").Create(map[string]any{
		"account_key": "acct-half", "exchange_id": "ex-half", "lifecycle_id": "lc-half",
		"period_id": 1, "segment_key": "seg-half", "segment_kind": store.ContributionSegmentTrader,
		"segment_source": store.ContributionSourceManagementPeriod, "trader_id": "t-half",
		"from_ms": from.UnixMilli(), "to_ms": to.UnixMilli(),
		"scope_from_ms": from.UnixMilli(), "scope_to_ms": to.UnixMilli(),
		"revision": 1, "pending_review": false, "complete": true, "amount_known": true,
		"state": store.ContributionStateKnown, "realized_gross": "7", "floating_pnl": "0",
		"fees": "0", "funding": "0", "opening_unrealized": "0", "ending_unrealized": "0",
		"known_subtotal": "7", "net": "7", "gaps_json": "[]", "evidence_ids_json": "[]",
		"operation_ids_json": "[]", "applied_cursor_ids_json": "[]",
		"calculated_at_ms": to.UnixMilli(), "supersedes_id": 0,
	}).Error)
	body := fmt.Sprintf(`{"trader_ids":["t-half"],"hours":1,"to":%q}`, to.Format(time.RFC3339Nano))
	w := performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw := decodeTicket27JSON(t, w.Body.Bytes())
	series := raw["traders"].(map[string]any)["t-half"].(map[string]any)
	assert.Equal(t, "7", series["net"])
}

func TestWorkspaceSummaryOmitToDoesNotInflateRevisionOrSnapshots(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	base := now.Add(-2 * time.Hour).UnixMilli()

	ticket27Exchange(t, srv, "ex-roll", "user-a", "Gate Roll", "main", "acct-roll")
	ticket27Trader(t, srv, "t-roll", "user-a", "Rolling Trader", "ex-roll", 100, now.Add(-3*time.Hour))
	ticket27SeedClosedTrade(t, srv, "acct-roll", "ex-roll", "t-roll", "roll-one", 100, 105, base)

	var countBefore int64
	require.NoError(t, srv.store.GormDB().Table("trader_contribution_snapshots").Count(&countBefore).Error)

	w1 := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary", tokenA, "")
	require.Equal(t, http.StatusOK, w1.Code, w1.Body.String())
	s1 := decodeTicket27JSON(t, w1.Body.Bytes())
	rev1 := s1["revision"].(float64)

	var countAfter1 int64
	require.NoError(t, srv.store.GormDB().Table("trader_contribution_snapshots").Count(&countAfter1).Error)

	time.Sleep(15 * time.Millisecond)

	w2 := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary", tokenA, "")
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
	s2 := decodeTicket27JSON(t, w2.Body.Bytes())
	rev2 := s2["revision"].(float64)

	var countAfter2 int64
	require.NoError(t, srv.store.GormDB().Table("trader_contribution_snapshots").Count(&countAfter2).Error)

	assert.Equal(t, rev1, rev2, "repeated read-only summary with omitted to must not inflate revision")
	assert.Equal(t, countBefore, countAfter1, "read-only summary must not publish contribution snapshot rows")
	assert.Equal(t, countAfter1, countAfter2, "repeated read-only summary must not append contribution snapshot rows")
	assert.Equal(t, "5", s2["trader_contribution"].(map[string]any)["net"])
}
