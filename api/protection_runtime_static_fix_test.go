package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/manager"
	"nofx/store"
	"nofx/trader/types"
)

func g01AssertUnknownRuntime(t *testing.T, m map[string]any) {
	t.Helper()
	assert.Equal(t, false, m["quiet_stopped"], "GetOpenPositions failure must not report quiet_stopped")
	assert.Equal(t, false, m["position_snapshot_known"], "GetOpenPositions failure must mark position snapshot unknown")
	assert.Equal(t, "unknown", m["protection_monitor_state"])
	lvl, _ := m["protection_alert_level"].(string)
	assert.NotEmpty(t, lvl, "GetOpenPositions failure must keep a visible alert level")
	hasReadFailed := false
	if reasons, ok := m["alert_reasons"].([]any); ok {
		for _, item := range reasons {
			if r, ok := item.(map[string]any); ok && r["code"] == "protection_read_failed" {
				hasReadFailed = true
			}
		}
	}
	assert.True(t, hasReadFailed, "expected protection_read_failed in alert_reasons: %+v", m["alert_reasons"])
}

func TestStaticFixG01StatusAndStartContextOpenPositionReadFailure(t *testing.T) {
	srv, _, _ := newWorkspaceAPITestEnv(t)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())
	t.Setenv("GATE_API_BASE_PATH", "http://127.0.0.1:1")
	const traderID = "q-pos-read-fail"
	setupQuietTrader(t, srv, traderID)
	exKey := "acct-g01-pos-fail"
	require.NoError(t, srv.store.Exchange().SetAccountKey("user-a", "ex-user-a", exKey, time.Now()))
	require.NoError(t, srv.store.GormDB().Model(&store.Trader{}).Where("id = ?", traderID).
		Updates(map[string]any{"desired_state": store.TraderDesiredStopped}).Error)
	require.NoError(t, srv.traderManager.LoadUserTradersFromStore(srv.store, "user-a"))
	t.Cleanup(srv.traderManager.StopAll)

	nowMs := time.Now().UTC().UnixMilli()
	spy := &workspaceRuntimeSpy{
		isRunning: false,
		health: types.ProtectionMonitorHealth{
			State: "stopped", WSState: "connected", ReconcileIntervalMs: 20_000,
			LastReconcileAtMs: nowMs, PositionSnapshotAtMs: nowMs,
		},
	}
	srv.traderManager.SetWorkspaceRuntimeLookup(func(string) (manager.WorkspaceTraderRuntime, bool) {
		return spy, true
	})
	row, err := srv.store.Trader().GetByID(traderID)
	require.NoError(t, err)
	require.NotNil(t, row)
	snap := &startContextSnapshot{
		TraderID: traderID, AccountKey: exKey, CreatedAt: time.Now(), Positions: []startContextPosition{},
	}

	w0 := callHandlerAs(t, srv.handleStatus, "user-a", http.MethodGet, "/api/status?trader_id="+traderID, "", nil)
	require.Equal(t, http.StatusOK, w0.Code, w0.Body.String())
	var cleanStatus map[string]any
	require.NoError(t, json.Unmarshal(w0.Body.Bytes(), &cleanStatus))
	require.Equal(t, true, cleanStatus["quiet_stopped"], "clean fixture must be quiet-stopped before fault")

	db := srv.store.GormDB()
	cb := "test:g01_fail_open_positions"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(cb, func(tx *gorm.DB) {
		if tx.Statement.Table == (store.TraderPosition{}).TableName() {
			_ = tx.AddError(errors.New("injected GetOpenPositions read failure"))
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(cb) })

	w1 := callHandlerAs(t, srv.handleStatus, "user-a", http.MethodGet, "/api/status?trader_id="+traderID, "", nil)
	require.Equal(t, http.StatusOK, w1.Code, w1.Body.String())
	var failedStatus map[string]any
	require.NoError(t, json.Unmarshal(w1.Body.Bytes(), &failedStatus))
	g01AssertUnknownRuntime(t, failedStatus)

	scRaw, err := json.Marshal(srv.startContextResponse(snap, row))
	require.NoError(t, err)
	var scMap map[string]any
	require.NoError(t, json.Unmarshal(scRaw, &scMap))
	g01AssertUnknownRuntime(t, scMap)
}
