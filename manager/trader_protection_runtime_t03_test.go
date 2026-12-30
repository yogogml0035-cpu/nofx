package manager

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader/types"
)

func TestBuildTraderProtectionRuntimeAC04ProjectionT03(t *testing.T) {
	st := newWorkspaceSummaryTestStore(t)
	createWorkspaceExchange(t, st, "ex-p3", "Gate", "p3")
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-p3", UserID: "user-a", Name: "s", Config: "{}",
	}))
	now := time.Now().UTC().UnixMilli()

	runtimes := map[string]*stubWorkspaceRuntime{}
	for _, tc := range []struct {
		id     string
		health types.ProtectionMonitorHealth
		safe   bool
	}{
		{
			id: "p3-ws-down",
			health: types.ProtectionMonitorHealth{
				State: "running", WSState: "disconnected", ReconcileIntervalMs: 20_000,
				LastReconcileAtMs: now, PositionSnapshotAtMs: now,
			},
		},
		{
			id: "p3-read-fail",
			health: types.ProtectionMonitorHealth{
				State: "degraded", WSState: "connected", ReconcileIntervalMs: 20_000,
				LastReconcileAtMs: now - 5_000, PositionSnapshotAtMs: now - 5_000,
				ConsecutiveReadErrors: 2, LastReconcileError: "protection read timeout",
				AlertLevel: "critical", AlertMessage: "protection read timeout",
			},
		},
		{
			id: "p3-stale",
			health: types.ProtectionMonitorHealth{
				State: "running", WSState: "connected", ReconcileIntervalMs: 20_000,
				LastReconcileAtMs: now - 61_000, PositionSnapshotAtMs: now - 61_000,
			},
		},
		{
			id:     "p3-ai-fail",
			health: types.ProtectionMonitorHealth{State: "running", WSState: "connected", ReconcileIntervalMs: 20_000, LastReconcileAtMs: now, PositionSnapshotAtMs: now},
			safe:   true,
		},
	} {
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: tc.id, UserID: "user-a", Name: tc.id, AIModelID: "m1", ExchangeID: "ex-p3",
			StrategyID: "strat-p3", InitialBalance: 100, ScanIntervalMinutes: 3, IsRunning: true,
		}))
		runtimes[tc.id] = &stubWorkspaceRuntime{
			isRunning: true, safeMode: tc.safe, safeModeReason: "AI failed 3 consecutive cycles", health: tc.health,
		}
	}
	tm := NewTraderManager()
	tm.SetWorkspaceRuntimeLookup(func(traderID string) (WorkspaceTraderRuntime, bool) {
		rt, ok := runtimes[traderID]
		return rt, ok
	})
	summary, err := BuildWorkspaceSummary(st, tm, "user-a")
	require.NoError(t, err)
	byID := map[string]WorkspaceTraderSummary{}
	for _, tr := range summary.Traders {
		byID[tr.TraderID] = tr
	}

	ws := byID["p3-ws-down"]
	assert.Equal(t, "degraded", ws.ProtectionMonitorState)
	assert.Empty(t, ws.ProtectionAlertLevel, "push disconnected must not produce danger alert level")
	assert.False(t, ws.OpenBlocked)
	assert.False(t, ws.QuietStopped, "running trader never reports quiet_stopped")
	hasPush := false
	for _, r := range ws.AlertReasons {
		if r.Code == "push_disconnected" {
			hasPush = true
		}
	}
	assert.True(t, hasPush)

	rf := byID["p3-read-fail"]
	assert.Equal(t, "unknown", rf.ProtectionMonitorState, "P3 read failure -> unknown monitor state")
	assert.Equal(t, "critical", rf.ProtectionAlertLevel)

	stale := byID["p3-stale"]
	assert.Equal(t, "unknown", stale.ProtectionMonitorState, "P3 >2 reconcile intervals without success -> unknown")

	ai := byID["p3-ai-fail"]
	assert.True(t, ai.SafeMode, "decision failure stays on its own safe_mode field")
	assert.Equal(t, "running", ai.ProtectionMonitorState, "decision failure does not degrade protection monitor state")
	assert.Empty(t, ai.ProtectionAlertLevel, "decision failure does not impersonate risk alert")
	assert.Empty(t, ai.ProtectionAlertMessage)
	assert.Empty(t, ai.AlertReasons, "decision failure adds no protection alert reasons")

	assert.Equal(t, 2, summary.AlertCount, "AlertCount counts traders once by existing flags (read-fail alert + ai safe_mode), not per state/reason")
}
