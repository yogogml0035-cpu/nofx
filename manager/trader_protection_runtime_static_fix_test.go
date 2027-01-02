package manager

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/store"
	"nofx/trader/types"
)

func g01HasReason(ps TraderProtectionRuntimeStatus, code string) bool {
	for _, r := range ps.AlertReasons {
		if r.Code == code {
			return true
		}
	}
	return false
}

func g01Fixture(t *testing.T) (*store.Store, *TraderManager, *store.Trader, string, int64) {
	t.Helper()
	st := newWorkspaceSummaryTestStore(t)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())
	accountKey := "acct-g01-quiet"
	createWorkspaceExchange(t, st, "ex-g01", "Gate", "g01")
	require.NoError(t, st.GormDB().Model(&store.Exchange{}).Where("id = ?", "ex-g01").Update("account_key", accountKey).Error)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-g01", UserID: "user-a", Name: "s-g01", Config: "{}",
	}))
	row := &store.Trader{
		ID: "tr-g01", UserID: "user-a", Name: "tr-g01", AIModelID: "m1", ExchangeID: "ex-g01",
		StrategyID: "strat-g01", InitialBalance: 100, ScanIntervalMinutes: 3,
		DesiredState: store.TraderDesiredStopped, IsRunning: false,
	}
	require.NoError(t, st.Trader().Create(row))
	now := time.Now().UTC().UnixMilli()
	rt := &stubWorkspaceRuntime{
		isRunning: false,
		health: types.ProtectionMonitorHealth{
			State: "stopped", WSState: "connected", ReconcileIntervalMs: 20_000,
			LastReconcileAtMs: now, PositionSnapshotAtMs: now,
		},
	}
	tm := NewTraderManager()
	tm.SetWorkspaceRuntimeLookup(func(traderID string) (WorkspaceTraderRuntime, bool) {
		if traderID == row.ID {
			return rt, true
		}
		return nil, false
	})
	return st, tm, row, accountKey, now
}

func g01AssertFailClosed(t *testing.T, ps TraderProtectionRuntimeStatus) {
	t.Helper()
	assert.False(t, ps.QuietStopped, "risk query failure must not report quiet stopped")
	assert.Equal(t, "unknown", ps.ProtectionMonitorState)
	assert.NotEmpty(t, ps.ProtectionAlertLevel)
	assert.True(t, g01HasReason(ps, "protection_read_failed"), "expected protection_read_failed reason: %+v", ps.AlertReasons)
}

func TestStaticFixG01RiskReadFailuresFailClosed(t *testing.T) {
	t.Run("control_clean_is_quiet_stopped", func(t *testing.T) {
		st, tm, row, ak, now := g01Fixture(t)
		ps := BuildTraderProtectionRuntime(st, tm, row, ak, 0, false, now, true)
		assert.True(t, ps.QuietStopped)
		assert.Equal(t, "stopped", ps.ProtectionMonitorState)
	})

	cases := []struct {
		name  string
		table string
	}{
		{"execution_intent_count_error", "execution_intents"},
		{"stop_operation_pluck_error", "stop_operations"},
		{"protection_replacement_error", "protection_replacements"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, tm, row, ak, now := g01Fixture(t)
			cb := "test:g01_fail_" + tc.table
			require.NoError(t, st.GormDB().Callback().Query().Before("gorm:query").Register(cb, func(tx *gorm.DB) {
				if tx.Statement.Table == tc.table {
					_ = tx.AddError(errors.New("injected risk read failure on " + tc.table))
				}
			}))
			t.Cleanup(func() { _ = st.GormDB().Callback().Query().Remove(cb) })
			g01AssertFailClosed(t, BuildTraderProtectionRuntime(st, tm, row, ak, 0, false, now, true))
		})
	}

	t.Run("stop_pending_mark_read_error", func(t *testing.T) {
		st, tm, row, ak, now := g01Fixture(t)
		dir := filepath.Join(os.Getenv("NOFX_EXECUTION_LOCK_DIR"), "stop-pending", ak)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{corrupt"), 0o644))
		g01AssertFailClosed(t, BuildTraderProtectionRuntime(st, tm, row, ak, 0, false, now, true))
	})
}

func TestStaticFixG01AlertCountDropsWhenMonitorRecovers(t *testing.T) {
	st := newWorkspaceSummaryTestStore(t)
	createWorkspaceExchange(t, st, "ex-g01c", "Gate", "g01c")
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-g01c", UserID: "user-a", Name: "s-g01c", Config: "{}",
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "tr-g01c", UserID: "user-a", Name: "tr-g01c", AIModelID: "m1", ExchangeID: "ex-g01c",
		StrategyID: "strat-g01c", InitialBalance: 100, ScanIntervalMinutes: 3,
		DesiredState: store.TraderDesiredRunning, IsRunning: true,
	}))
	now := time.Now().UTC().UnixMilli()
	rt := &stubWorkspaceRuntime{
		isRunning: true,
		health: types.ProtectionMonitorHealth{
			State: "degraded", WSState: "connected", AlertLevel: "critical", AlertMessage: "stop loss missing",
			ReconcileIntervalMs: 20_000, LastReconcileAtMs: now, PositionSnapshotAtMs: now,
		},
	}
	tm := NewTraderManager()
	tm.SetWorkspaceRuntimeLookup(func(string) (WorkspaceTraderRuntime, bool) { return rt, true })
	before, err := BuildWorkspaceSummary(st, tm, "user-a")
	require.NoError(t, err)
	require.Equal(t, 1, before.AlertCount, "active critical alert must count once")

	rt.health.State = "running"
	rt.health.AlertLevel = ""
	rt.health.AlertMessage = ""
	after, err := BuildWorkspaceSummary(st, tm, "user-a")
	require.NoError(t, err)
	assert.Equal(t, 0, after.AlertCount, "cleared AlertLevel after recovery must drop AlertCount")
}

func TestStaticFixG01PositionCountUnknownAndAlertLevelFloor(t *testing.T) {
	t.Run("stopped_position_count_unknown_warning", func(t *testing.T) {
		st, tm, row, ak, now := g01Fixture(t)
		ps := BuildTraderProtectionRuntime(st, tm, row, ak, 0, false, now, false)
		assert.False(t, ps.QuietStopped)
		assert.False(t, ps.PositionSnapshotKnown)
		assert.Equal(t, "unknown", ps.ProtectionMonitorState)
		assert.Equal(t, "warning", ps.ProtectionAlertLevel)
		assert.True(t, g01HasReason(ps, "protection_read_failed"), "expected protection_read_failed reason: %+v", ps.AlertReasons)
	})
	t.Run("stopped_position_count_unknown_keeps_critical", func(t *testing.T) {
		st, tm, row, ak, now := g01Fixture(t)
		tm.SetWorkspaceRuntimeLookup(func(string) (WorkspaceTraderRuntime, bool) {
			return &stubWorkspaceRuntime{isRunning: false, health: types.ProtectionMonitorHealth{
				State: "degraded", WSState: "connected", AlertLevel: "critical",
				ReconcileIntervalMs: 20_000, LastReconcileAtMs: now, PositionSnapshotAtMs: now,
			}}, true
		})
		ps := BuildTraderProtectionRuntime(st, tm, row, ak, 0, false, now, false)
		assert.Equal(t, "critical", ps.ProtectionAlertLevel)
		assert.False(t, ps.QuietStopped)
	})
	t.Run("running_position_count_unknown_warning", func(t *testing.T) {
		st, tm, row, ak, now := g01Fixture(t)
		row.DesiredState = store.TraderDesiredRunning
		row.IsRunning = true
		ps := BuildTraderProtectionRuntime(st, tm, row, ak, 0, true, now, false)
		assert.False(t, ps.QuietStopped)
		assert.Equal(t, "unknown", ps.ProtectionMonitorState)
		assert.Equal(t, "warning", ps.ProtectionAlertLevel)
		assert.True(t, g01HasReason(ps, "protection_read_failed"), "expected protection_read_failed reason: %+v", ps.AlertReasons)
	})
	t.Run("stopped_risk_read_failed_keeps_critical", func(t *testing.T) {
		st, tm, row, ak, now := g01Fixture(t)
		tm.SetWorkspaceRuntimeLookup(func(string) (WorkspaceTraderRuntime, bool) {
			return &stubWorkspaceRuntime{isRunning: false, health: types.ProtectionMonitorHealth{
				State: "degraded", WSState: "connected", AlertLevel: "critical",
				ReconcileIntervalMs: 20_000, LastReconcileAtMs: now, PositionSnapshotAtMs: now,
			}}, true
		})
		require.NoError(t, st.GormDB().Callback().Query().Before("gorm:query").Register("test:g01_crit", func(tx *gorm.DB) {
			if tx.Statement.Table == "execution_intents" {
				_ = tx.AddError(errors.New("injected intent count error"))
			}
		}))
		t.Cleanup(func() { _ = st.GormDB().Callback().Query().Remove("test:g01_crit") })
		ps := BuildTraderProtectionRuntime(st, tm, row, ak, 0, false, now, true)
		assert.Equal(t, "critical", ps.ProtectionAlertLevel)
		assert.Equal(t, "unknown", ps.ProtectionMonitorState)
		assert.False(t, ps.QuietStopped)
	})
}
