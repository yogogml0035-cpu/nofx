package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/manager"
	"nofx/store"
)

func TestWorkspaceRecovery_AuthIsolationAndLayeredHealth(t *testing.T) {
	srv, tokenA, tokenB := newWorkspaceAPITestEnv(t)

	// Unauthenticated request rejected.
	w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/recovery", "", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	require.NoError(t, srv.store.Exchange().SetAccountKey("user-a", "ex-user-a", "acct-a", srv.store.GormDB().NowFunc()))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "tr-a1", UserID: "user-a", Name: "Alpha 1", AIModelID: "model-user-a",
		ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRestricted,
		Reason: manager.RestrictedMultipleDesiredRunning, RunStrategyVersion: 1,
	}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "tr-a2", UserID: "user-a", Name: "Alpha 2", AIModelID: "model-user-a",
		ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRestricted,
		Reason: manager.RestrictedMultipleDesiredRunning, RunStrategyVersion: 2,
	}))
	_, err := srv.store.Recovery().UpsertOpenConflict(&store.RecoveryConflict{
		AccountKey: "acct-a", UserID: "user-a",
		ConflictKind: store.RecoveryConflictMultipleDesiredRunning,
		Reason: "multiple_desired_running", Impact: "acct-a:new_risk",
		AutonomousWritesPaused: true, CandidateTraderIDs: []string{"tr-a1", "tr-a2"},
	})
	require.NoError(t, err)
	_, err = srv.store.Recovery().AdvancePhase("tr-a1", "user-a", "acct-a", 0, store.RecoveryPhaseRestricted, store.RecoveryStatePatch{
		DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRestricted,
		Reason: manager.RestrictedMultipleDesiredRunning, Impact: "acct-a:new_risk",
		RestrictedActions: manager.RestrictedActionsFor(manager.RestrictedMultipleDesiredRunning),
	})
	require.NoError(t, err)

	// Layered health: container/API health is 200 OK while business recovery reports restricted.
	healthW := performWorkspaceRequest(srv, http.MethodGet, "/api/health", "", "")
	assert.Equal(t, http.StatusOK, healthW.Code)

	recA := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/recovery", tokenA, "")
	require.Equal(t, http.StatusOK, recA.Code, recA.Body.String())
	var respA manager.WorkspaceRecoveryResponse
	require.NoError(t, json.Unmarshal(recA.Body.Bytes(), &respA))
	assert.Equal(t, "restricted", respA.Status)
	assert.Equal(t, 1, respA.ConflictCount)
	assert.GreaterOrEqual(t, respA.RestrictedCount, 1)
	require.Len(t, respA.Conflicts, 1)
	assert.Equal(t, "acct-a", respA.Conflicts[0].AccountKey)
	assert.True(t, respA.Conflicts[0].AutonomousWritesPaused)
	assert.Len(t, respA.Conflicts[0].Candidates, 2)

	// User B must not see User A's restricted state or conflicts.
	recB := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/recovery", tokenB, "")
	require.Equal(t, http.StatusOK, recB.Code, recB.Body.String())
	var respB manager.WorkspaceRecoveryResponse
	require.NoError(t, json.Unmarshal(recB.Body.Bytes(), &respB))
	assert.Equal(t, 0, respB.ConflictCount)
	assert.Empty(t, respB.Conflicts)
	assert.Empty(t, respB.Items)
}

func TestWorkspaceRecoveryResolve_ContractAndCrossUser(t *testing.T) {
	srv, tokenA, tokenB := newWorkspaceAPITestEnv(t)

	require.NoError(t, srv.store.Exchange().SetAccountKey("user-a", "ex-user-a", "acct-a", srv.store.GormDB().NowFunc()))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "tr-r1", UserID: "user-a", Name: "R1", AIModelID: "model-user-a",
		ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRestricted,
		Reason: manager.RestrictedMultipleDesiredRunning, RunStrategyVersion: 1,
	}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "tr-r2", UserID: "user-a", Name: "R2", AIModelID: "model-user-a",
		ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRestricted,
		Reason: manager.RestrictedMultipleDesiredRunning, RunStrategyVersion: 1,
	}))
	_, err := srv.store.Recovery().UpsertOpenConflict(&store.RecoveryConflict{
		AccountKey: "acct-a", UserID: "user-a",
		ConflictKind: store.RecoveryConflictMultipleDesiredRunning,
		Reason: "multiple_desired_running", Impact: "acct-a:new_risk",
		AutonomousWritesPaused: true, CandidateTraderIDs: []string{"tr-r1", "tr-r2"},
	})
	require.NoError(t, err)

	body := `{"account_key":"acct-a","keep_trader_id":null,"stop_trader_ids":["tr-r1","tr-r2"],"request_id":"req-stop-all-1"}`
	// Unauthenticated -> 401.
	assert.Equal(t, http.StatusUnauthorized, performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/recovery/conflicts/resolve", "", body).Code)
	// Cross-user -> 404.
	assert.Equal(t, http.StatusNotFound, performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/recovery/conflicts/resolve", tokenB, body).Code)

	// Owner stop-all succeeds and matches ticket 28 typed wire contract.
	resW := performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/recovery/conflicts/resolve", tokenA, body)
	require.Equal(t, http.StatusOK, resW.Code, resW.Body.String())
	var resp manager.WorkspaceRecoveryResolveResponse
	require.NoError(t, json.Unmarshal(resW.Body.Bytes(), &resp))
	assert.Equal(t, "acct-a", resp.AccountKey)
	assert.Nil(t, resp.KeptTraderID)
	assert.ElementsMatch(t, []string{"tr-r1", "tr-r2"}, resp.StoppedTraderIDs)
	assert.Equal(t, "resolved", resp.Status)

	// Replay with same request_id returns 200 idempotently.
	replayW := performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/recovery/conflicts/resolve", tokenA, body)
	require.Equal(t, http.StatusOK, replayW.Code, replayW.Body.String())
}
