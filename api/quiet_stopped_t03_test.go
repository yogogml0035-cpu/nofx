package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/manager"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

func setupQuietTrader(t *testing.T, srv *Server, id string) {
	t.Helper()
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: id, UserID: "user-a", Name: id, AIModelID: "model-user-a",
		ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 1000, ScanIntervalMinutes: 3, IsRunning: false,
	}))
}

func fetchSummaryAsUserA(t *testing.T, srv *Server, token string) manager.WorkspaceSummary {
	t.Helper()
	w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp manager.WorkspaceSummary
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp
}

func findSummaryItem(s manager.WorkspaceSummary, id string) (manager.WorkspaceTraderSummary, bool) {
	for _, item := range s.Traders {
		if item.TraderID == id {
			return item, true
		}
	}
	return manager.WorkspaceTraderSummary{}, false
}

func hasAlertReason(item manager.WorkspaceTraderSummary, code string) bool {
	for _, r := range item.AlertReasons {
		if r.Code == code {
			return true
		}
	}
	return false
}

func TestWorkspaceSummaryQuietStoppedPredicateAndZeroREST(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())

	var restHits atomic.Int32
	exchangeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		restHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(exchangeSrv.Close)
	t.Setenv("GATE_API_BASE_PATH", exchangeSrv.URL)

	origProbe := buildExchangeProbeTrader
	buildExchangeProbeTrader = func(*store.Exchange, string) (trader.Trader, error) {
		restHits.Add(1)
		return nil, assert.AnError
	}
	t.Cleanup(func() { buildExchangeProbeTrader = origProbe })

	exKey := "acct-quiet-test-key"
	require.NoError(t, srv.store.Exchange().SetAccountKey("user-a", "ex-user-a", exKey, time.Now()))

	ids := []string{
		"q-clean", "q-confirmed-intent",
		"q-unknown-intent", "q-prepared-intent",
		"q-pending-stop", "q-severe-stop",
		"q-active-repl", "q-snap-never", "q-snap-stale", "q-pos-nonzero", "q-multi-risk",
	}
	nowMs := time.Now().UTC().UnixMilli()
	runtimes := map[string]*workspaceRuntimeSpy{}
	for _, id := range ids {
		setupQuietTrader(t, srv, id)
		runtimes[id] = &workspaceRuntimeSpy{
			isRunning: false,
			health: types.ProtectionMonitorHealth{
				State: "stopped", ReconcileIntervalMs: 20_000, PositionSnapshotAtMs: nowMs,
			},
		}
	}
	runtimes["q-snap-never"].health.PositionSnapshotAtMs = 0
	runtimes["q-snap-stale"].health.PositionSnapshotAtMs = nowMs - 120_000
	srv.traderManager.SetWorkspaceRuntimeLookup(func(traderID string) (manager.WorkspaceTraderRuntime, bool) {
		if rt, ok := runtimes[traderID]; ok && rt != nil {
			return rt, true
		}
		return nil, false
	})

	// Clean positive cases: only terminal intents, so still quiet.
	for _, row := range []store.ExecutionIntent{
		{ID: "ei-done", AccountKey: exKey, ActionID: "ei-done", RequestDigest: "d1", UserID: "user-a", TraderID: "q-confirmed-intent", Stage: store.IntentStageConfirmed},
		{ID: "ei-failed", AccountKey: exKey, ActionID: "ei-failed", RequestDigest: "d2", UserID: "user-a", TraderID: "q-confirmed-intent", Stage: store.IntentStageFailed},
		{ID: "ei-cancelled", AccountKey: exKey, ActionID: "ei-cancelled", RequestDigest: "d3", UserID: "user-a", TraderID: "q-clean", Stage: store.IntentStageCancelled},
		// Pending intents
		{ID: "ei-unknown", AccountKey: exKey, ActionID: "ei-unknown", RequestDigest: "d4", UserID: "user-a", TraderID: "q-unknown-intent", Stage: store.IntentStageUnknown},
		{ID: "ei-prepared", AccountKey: exKey, ActionID: "ei-prepared", RequestDigest: "d5", UserID: "user-a", TraderID: "q-prepared-intent", Stage: store.IntentStagePrepared},
		{ID: "ei-multi-1", AccountKey: exKey, ActionID: "ei-multi-1", RequestDigest: "d6", UserID: "user-a", TraderID: "q-multi-risk", Stage: store.IntentStageUnknown},
	} {
		require.NoError(t, srv.store.GormDB().Create(&row).Error)
	}

	require.NoError(t, srv.store.GormDB().Create(&store.StopOperation{
		ID: "stop-pending", UserID: "user-a", TraderID: "q-pending-stop", AccountKey: exKey, Status: store.StopOperationPending,
	}).Error)
	require.NoError(t, srv.store.GormDB().Create(&store.StopOperation{
		ID: "stop-severe", UserID: "user-a", TraderID: "q-severe-stop", AccountKey: exKey, Status: store.StopOperationSevere,
	}).Error)
	require.NoError(t, srv.store.GormDB().Create(&store.StopOperation{
		ID: "stop-multi", UserID: "user-a", TraderID: "q-multi-risk", AccountKey: exKey, Status: store.StopOperationPending,
	}).Error)

	require.NoError(t, srv.store.GormDB().Create(&store.ProtectionReplacement{
		ID: "repl-1", IntentID: "ei-multi-2", AccountKey: exKey, TraderID: "q-active-repl",
		Stage: store.ProtectionStageOldCancelled,
	}).Error)
	require.NoError(t, srv.store.GormDB().Create(&store.ProtectionReplacement{
		ID: "repl-done", IntentID: "ei-multi-3", AccountKey: exKey, TraderID: "q-clean",
		Stage: store.ProtectionStageConfirmed,
	}).Error)

	require.NoError(t, srv.store.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "q-pos-nonzero", ExchangeID: "ex-user-a", ExchangeType: "gate",
		Symbol: "BTCUSDT", Side: "LONG", Quantity: 1, EntryPrice: 50000, Leverage: 3,
		Status: store.PositionStatusOpen, EntryTime: nowMs, CreatedAt: nowMs,
	}))

	resp := fetchSummaryAsUserA(t, srv, tokenA)
	assert.Equal(t, int32(0), restHits.Load(), "workspace summary must make zero exchange REST calls even when every counterexample fires")

	for _, id := range []string{"q-clean", "q-confirmed-intent"} {
		item, ok := findSummaryItem(resp, id)
		require.True(t, ok)
		assert.True(t, item.QuietStopped, "%s should be quiet-stopped", id)
		assert.True(t, item.PositionSnapshotKnown)
		assert.Zero(t, item.PositionCount)
		assert.Zero(t, item.PendingIntents)
		assert.Zero(t, item.PendingStopOps)
		assert.Zero(t, item.ActiveProtectionReplacements)
		assert.Equal(t, "stopped", item.ProtectionMonitorState)
		assert.Empty(t, item.ProtectionAlertLevel)
		assert.Empty(t, item.ProtectionAlertMessage)
		assert.NotNil(t, item.AlertReasons)
		assert.Empty(t, item.AlertReasons)
	}

	counterexamples := []struct {
		id     string
		code   string
		checks func(item manager.WorkspaceTraderSummary)
	}{
		{"q-unknown-intent", "pending_intents", func(i manager.WorkspaceTraderSummary) {
			assert.Equal(t, int64(1), i.PendingIntents)
			assert.Zero(t, i.PositionCount)
		}},
		{"q-prepared-intent", "pending_intents", func(i manager.WorkspaceTraderSummary) { assert.Equal(t, int64(1), i.PendingIntents) }},
		{"q-pending-stop", "pending_stop_ops", func(i manager.WorkspaceTraderSummary) { assert.Equal(t, int64(1), i.PendingStopOps) }},
		{"q-severe-stop", "pending_stop_ops", func(i manager.WorkspaceTraderSummary) { assert.Equal(t, int64(1), i.PendingStopOps) }},
		{"q-active-repl", "active_protection_replacements", func(i manager.WorkspaceTraderSummary) { assert.Equal(t, int64(1), i.ActiveProtectionReplacements) }},
		{"q-snap-never", "position_snapshot_unknown", func(i manager.WorkspaceTraderSummary) { assert.False(t, i.PositionSnapshotKnown) }},
		{"q-snap-stale", "position_snapshot_unknown", func(i manager.WorkspaceTraderSummary) { assert.False(t, i.PositionSnapshotKnown) }},
		{"q-pos-nonzero", "position_count_nonzero", func(i manager.WorkspaceTraderSummary) { assert.Equal(t, 1, i.PositionCount) }},
	}
	for _, tc := range counterexamples {
		item, ok := findSummaryItem(resp, tc.id)
		require.True(t, ok, tc.id)
		assert.False(t, item.QuietStopped, "%s must NOT be quiet-stopped", tc.id)
		assert.NotEmpty(t, item.ProtectionAlertLevel, "%s must have a visible warning/alert level", tc.id)
		assert.NotEqual(t, "unmonitored", item.ProtectionMonitorState, "%s must not claim unmonitored/quiet", tc.id)
		assert.True(t, hasAlertReason(item, tc.code), "%s alert_reasons %+v should contain %s", tc.id, item.AlertReasons, tc.code)
		if tc.checks != nil {
			tc.checks(item)
		}
	}

	unknownSnap, _ := findSummaryItem(resp, "q-snap-never")
	assert.Equal(t, "unknown", unknownSnap.ProtectionMonitorState, "unknown snapshot surfaces unknown status, never safe stopped")

	multi, ok := findSummaryItem(resp, "q-multi-risk")
	require.True(t, ok)
	assert.False(t, multi.QuietStopped)
	assert.True(t, hasAlertReason(multi, "pending_intents"))
	assert.True(t, hasAlertReason(multi, "pending_stop_ops"))
	seen := map[string]int{}
	for _, r := range multi.AlertReasons {
		key, _ := json.Marshal(r)
		seen[string(key)]++
		assert.Equal(t, 1, seen[string(key)], "duplicate alert reason must be deduplicated")
	}
	assert.Equal(t, 9, resp.AlertCount, "each non-quiet trader with visible alert counted exactly once despite multiple reasons")
}
