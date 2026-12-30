package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

type positionRefFixture struct {
	srv      *Server
	tokenA   string
	tokenB   string
	lc       *store.PositionLifecycle
	traderID string
	acctKey  string
}

func seedPositionRefFixture(t *testing.T) positionRefFixture {
	t.Helper()
	srv, _, _, tokenA, tokenB := newAgentTaskTestEnv(t)
	require.NoError(t, srv.store.GormDB().Model(&store.Exchange{}).
		Where("id = ?", "ex-user-a").Update("account_key", "acct-user-a-pr").Error)
	require.NoError(t, srv.store.GormDB().Model(&store.Exchange{}).
		Where("id = ?", "ex-user-b").Update("account_key", "acct-user-b-pr").Error)
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "trader-a-pr", UserID: "user-a", Name: "Alpha PR",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 1000, ScanIntervalMinutes: 5,
	}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "trader-b-pr", UserID: "user-b", Name: "Beta PR",
		AIModelID: "model-user-b", ExchangeID: "ex-user-b", StrategyID: "strat-user-b",
		InitialBalance: 1000, ScanIntervalMinutes: 5,
	}))
	nowMs := time.Now().UTC().UnixMilli()
	lc, err := srv.store.PositionManagement().ObservePosition(
		"acct-user-a-pr", "ETHUSDT", "SHORT", 1.285, 3000, 2990, nowMs, store.LifecycleOriginExternal, nowMs, nowMs,
	)
	require.NoError(t, err)
	require.NotNil(t, lc)
	return positionRefFixture{srv: srv, tokenA: tokenA, tokenB: tokenB, lc: lc, traderID: "trader-a-pr", acctKey: "acct-user-a-pr"}
}

func (f positionRefFixture) body(requestID string, ref any) map[string]any {
	body := taskCreateBody(requestID, "这个仓位止盈覆盖够吗", "model-user-a", 0)
	wc := map[string]any{
		"view_mode": "trader", "trader_id": f.traderID, "active_symbol": "ETHUSDT",
	}
	if ref != nil {
		wc["position_ref"] = ref
	}
	body["workspace_context"] = wc
	return body
}

func (f positionRefFixture) refMap() map[string]any {
	return map[string]any{
		"position_side": "short", "lifecycle_id": f.lc.ID, "revision": f.lc.Revision,
	}
}

func TestAgentTaskPositionRefOmittedAndValidBinding(t *testing.T) {
	f := seedPositionRefFixture(t)

	body := taskCreateBody("pr-omit", "分析一下", "model-user-a", 0)
	body["workspace_context"] = map[string]any{"view_mode": "trader", "trader_id": f.traderID, "active_symbol": "ETHUSDT"}
	w, decoded := postAgentTask(t, f.srv, f.tokenA, body)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	assert.NotEmpty(t, decoded["task_id"])

	validRef := map[string]any{
		"position_side": "SHORT", "lifecycle_id": f.lc.ID, "revision": f.lc.Revision,
	}
	body = f.body("pr-valid", validRef)
	w, decoded = postAgentTask(t, f.srv, f.tokenA, body)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	taskID, _ := decoded["task_id"].(string)
	require.NotEmpty(t, taskID)

	task, err := f.srv.store.AgentTask().GetTask(context.Background(), taskID)
	require.NoError(t, err)
	assert.Contains(t, task.WorkspaceFocusJSON, `"position_ref"`)
	assert.Contains(t, task.WorkspaceFocusJSON, f.lc.ID)
	assert.Contains(t, task.WorkspaceFocusJSON, `"position_side":"short"`)
	assert.Contains(t, task.InputJSON, `"position_ref"`)
	assert.Contains(t, task.InputJSON, f.lc.ID)

	againBody := f.body("pr-valid", validRef)
	w, decoded = postAgentTask(t, f.srv, f.tokenA, againBody)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	assert.Equal(t, taskID, decoded["task_id"], "same request_id and identical position_ref returns the original task")
}

func TestAgentTaskPositionRefPresenceAndHardErrors(t *testing.T) {
	f := seedPositionRefFixture(t)

	nullBody := f.body("pr-null", nil)
	nullBody["workspace_context"].(map[string]any)["position_ref"] = nil
	w, decoded := postAgentTask(t, f.srv, f.tokenA, nullBody)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, "POSITION_REF_INVALID", decoded["code"], w.Body.String())

	for _, tc := range []struct {
		name string
		wc   map[string]any
	}{
		{"invalid side", map[string]any{"trader_id": f.traderID, "active_symbol": "ETHUSDT", "position_ref": map[string]any{"position_side": "sideways", "lifecycle_id": f.lc.ID, "revision": f.lc.Revision}}},
		{"missing side", map[string]any{"trader_id": f.traderID, "active_symbol": "ETHUSDT", "position_ref": map[string]any{"lifecycle_id": f.lc.ID, "revision": f.lc.Revision}}},
		{"missing trader_id", map[string]any{"active_symbol": "ETHUSDT", "position_ref": f.refMap()}},
		{"missing active_symbol", map[string]any{"trader_id": f.traderID, "position_ref": f.refMap()}},
		{"bad symbol", map[string]any{"trader_id": f.traderID, "active_symbol": "not a symbol!!", "position_ref": f.refMap()}},
		{"zero revision", map[string]any{"trader_id": f.traderID, "active_symbol": "ETHUSDT", "position_ref": map[string]any{"position_side": "short", "lifecycle_id": f.lc.ID, "revision": 0}}},
		{"symbol mismatch with lifecycle", map[string]any{"trader_id": f.traderID, "active_symbol": "BTCUSDT", "position_ref": f.refMap()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := taskCreateBody("pr-bad-"+tc.name, "止盈够吗", "model-user-a", 0)
			body["workspace_context"] = tc.wc
			w, decoded := postAgentTask(t, f.srv, f.tokenA, body)
			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			assert.Equal(t, "POSITION_REF_INVALID", decoded["code"], w.Body.String())
		})
	}

	for i, rawRef := range []string{`"short"`, `123`, `[]`} {
		rawBody := fmt.Sprintf(`{"request_id":"pr-nonobj-%d","message":"止盈够吗","model_id":"model-user-a","lang":"zh","session_version":0,`+
			`"workspace_context":{"trader_id":%q,"active_symbol":"ETHUSDT","position_ref":%s}}`, i, f.traderID, rawRef)
		w := performWorkspaceRequest(f.srv, http.MethodPost, "/api/agent/tasks", f.tokenA, rawBody)
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "POSITION_REF_INVALID", resp["code"], w.Body.String())
	}

	foreignTraderBody := taskCreateBody("pr-foreign-trader", "止盈够吗", "model-user-a", 0)
	foreignTraderBody["workspace_context"] = map[string]any{
		"trader_id": "trader-b-pr", "active_symbol": "ETHUSDT",
		"position_ref": map[string]any{"position_side": "short", "lifecycle_id": f.lc.ID, "revision": f.lc.Revision},
	}
	w, decoded = postAgentTask(t, f.srv, f.tokenA, foreignTraderBody)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "POSITION_REF_NOT_FOUND", decoded["code"])

	crossUserRef := taskCreateBody("pr-cross-user-lc", "止盈够吗", "model-user-b", 0)
	crossUserRef["workspace_context"] = map[string]any{
		"trader_id": "trader-b-pr", "active_symbol": "ETHUSDT",
		"position_ref": map[string]any{"position_side": "short", "lifecycle_id": f.lc.ID, "revision": f.lc.Revision},
	}
	w, decoded = postAgentTask(t, f.srv, f.tokenB, crossUserRef)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "POSITION_REF_NOT_FOUND", decoded["code"])

	neverExisted := f.body("pr-never-lc", map[string]any{"position_side": "short", "lifecycle_id": "lc-never-existed", "revision": 1})
	w, decoded = postAgentTask(t, f.srv, f.tokenA, neverExisted)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.Equal(t, "POSITION_REF_NOT_FOUND", decoded["code"])
}

func TestAgentTaskPositionRefStaleIdempotencyAndClear(t *testing.T) {
	f := seedPositionRefFixture(t)

	staleRev := f.refMap()
	staleRev["revision"] = f.lc.Revision + 5
	w, decoded := postAgentTask(t, f.srv, f.tokenA, f.body("pr-stale-rev", staleRev))
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "POSITION_REF_STALE", decoded["code"], w.Body.String())

	nowMs := time.Now().UTC().UnixMilli()
	bumped, err := f.srv.store.PositionManagement().ObservePosition(
		f.acctKey, "ETHUSDT", "SHORT", 2.0, 3000, 2990, nowMs+1000, store.LifecycleOriginExternal, nowMs, nowMs+1000,
	)
	require.NoError(t, err)
	require.Greater(t, bumped.Revision, f.lc.Revision)
	w, decoded = postAgentTask(t, f.srv, f.tokenA, f.body("pr-old-rev", f.refMap()))
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "POSITION_REF_STALE", decoded["code"], w.Body.String())

	require.NoError(t, f.srv.store.PositionManagement().CloseLifecycle(bumped.ID, nowMs+2000, "test_close"))
	reopened, err := f.srv.store.PositionManagement().ObservePosition(
		f.acctKey, "ETHUSDT", "SHORT", 2.0, 3000, 2990, nowMs+2001, store.LifecycleOriginExternal, nowMs+2001, nowMs+2001,
	)
	require.NoError(t, err)
	require.NotEqual(t, bumped.ID, reopened.ID)
	w, decoded = postAgentTask(t, f.srv, f.tokenA, f.body("pr-reopened-old", map[string]any{
		"position_side": "short", "lifecycle_id": bumped.ID, "revision": bumped.Revision,
	}))
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "POSITION_REF_STALE", decoded["code"], w.Body.String())

	currentRef := map[string]any{"position_side": "short", "lifecycle_id": reopened.ID, "revision": reopened.Revision}
	withRef := f.body("pr-idem-diff", currentRef)
	w, created := postAgentTask(t, f.srv, f.tokenA, withRef)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	taskID := created["task_id"]

	omitBody := f.body("pr-idem-diff", nil)
	w, decoded = postAgentTask(t, f.srv, f.tokenA, omitBody)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "REQUEST_CONFLICT", decoded["code"], w.Body.String())

	lcLong, err := f.srv.store.PositionManagement().ObservePosition(
		f.acctKey, "BTCUSDT", "LONG", 0.5, 60000, 60100, nowMs+3000, store.LifecycleOriginExternal, nowMs+3000, nowMs+3000,
	)
	require.NoError(t, err)
	diffRefBody := f.body("pr-idem-diff", currentRef)
	wc := diffRefBody["workspace_context"].(map[string]any)
	wc["active_symbol"] = "BTCUSDT"
	wc["position_ref"] = map[string]any{"position_side": "long", "lifecycle_id": lcLong.ID, "revision": lcLong.Revision}
	w, decoded = postAgentTask(t, f.srv, f.tokenA, diffRefBody)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "REQUEST_CONFLICT", decoded["code"], w.Body.String())

	w, again := postAgentTask(t, f.srv, f.tokenA, withRef)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	assert.Equal(t, taskID, again["task_id"])

	require.NoError(t, f.srv.store.AIModel().Delete("user-a", "model-user-a"))
	clearNoRef := map[string]any{"request_id": "pr-clear-1", "message": "/clear", "lang": "zh", "session_version": 0}
	w, decoded = postAgentTask(t, f.srv, f.tokenA, clearNoRef)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, true, decoded["cleared"])

	clearWithRef := map[string]any{
		"request_id": "pr-clear-2", "message": "/clear", "lang": "zh", "session_version": decoded["session_version"],
		"workspace_context": map[string]any{
			"trader_id": f.traderID, "active_symbol": "ETHUSDT",
			"position_ref": currentRef,
		},
	}
	w, decoded = postAgentTask(t, f.srv, f.tokenA, clearWithRef)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, true, decoded["cleared"])
}
