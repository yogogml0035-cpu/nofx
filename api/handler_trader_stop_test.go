package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/manager"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/gate/gatefake"
	"nofx/trader/types"
)

func decodeStopBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload), w.Body.String())
	return payload
}

// AC-01/AC-05/AC-09: the stop response reports the two facts the commit wrote,
// a repeated request id returns the same result, and the operation is readable
// again from its id.
func TestStopTraderContractReportsCommitFacts(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "ex-stop", "key-stop", 58000921, "gate")
	env.addTrader(authorityAPIUser, "trader-stop", ex.ID, "Stop")
	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-stop").Code)
	waitAPIRunning(t, env.s, "trader-stop")
	row, err := env.s.store.Trader().GetByID("trader-stop")
	require.NoError(t, err)

	body := fmt.Sprintf(`{"request_id":"op-1","run_id":%d}`, row.RunID)
	w := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-stop/stop", body, gin.Params{{Key: "id", Value: "trader-stop"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	first := decodeStopBody(t, w)
	assert.Equal(t, "op-1", first["operation_id"])
	assert.Equal(t, store.StopOperationSucceeded, first["status"])
	assert.Equal(t, float64(row.RunID), first["run_id"])
	assert.Equal(t, true, first["intent_written"])
	assert.Equal(t, true, first["authority_revoked"])
	assert.Equal(t, "Trader stopped", first["message"])
	assert.Contains(t, first["warning"], "无法撤回")
	assert.Equal(t, []any{}, first["cancel_items"])
	assert.Equal(t, store.TraderDesiredStopped, first["desired_state"])
	assert.Equal(t, store.TraderRuntimeStopped, first["runtime_status"])
	assert.Equal(t, false, first["is_running"])

	// A repeated request id returns the same stored result.
	again := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-stop/stop", body, gin.Params{{Key: "id", Value: "trader-stop"}})
	require.Equal(t, http.StatusOK, again.Code, again.Body.String())
	second := decodeStopBody(t, again)
	for _, key := range []string{"operation_id", "status", "intent_written", "authority_revoked", "created_at", "updated_at"} {
		assert.Equal(t, first[key], second[key], "a repeated stop returns the same %s", key)
	}

	read := callHandlerAs(t, env.s.handleGetStopOperation, authorityAPIUser, http.MethodGet,
		"/api/traders/trader-stop/stop-operations/op-1", "", gin.Params{{Key: "id", Value: "trader-stop"}, {Key: "operation", Value: "op-1"}})
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())
	stored := decodeStopBody(t, read)
	assert.Equal(t, "op-1", stored["operation_id"])
	assert.Equal(t, store.StopOperationSucceeded, stored["status"])
	assert.Equal(t, true, stored["intent_written"])
	assert.Equal(t, true, stored["authority_revoked"])

	// The grid cancel part of the result (ticket 23) is stored on the same
	// operation row and read back by operation id.
	opRow, err := env.s.store.StopOperation().Get("op-1")
	require.NoError(t, err)
	opRow.CancelItems = `[{"order_id":"grid-1","status":"cancel_failed"}]`
	require.NoError(t, env.s.store.StopOperation().Update(opRow))
	read = callHandlerAs(t, env.s.handleGetStopOperation, authorityAPIUser, http.MethodGet,
		"/api/traders/trader-stop/stop-operations/op-1", "", gin.Params{{Key: "id", Value: "trader-stop"}, {Key: "operation", Value: "op-1"}})
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())
	items, ok := decodeStopBody(t, read)["cancel_items"].([]any)
	require.True(t, ok)
	require.Len(t, items, 1)
	assert.Equal(t, "cancel_failed", items[0].(map[string]any)["status"])

	// Another user can read neither the operation nor the trader.
	foreign := callHandlerAs(t, env.s.handleGetStopOperation, authorityOtherUser, http.MethodGet,
		"/api/traders/trader-stop/stop-operations/op-1", "", gin.Params{{Key: "id", Value: "trader-stop"}, {Key: "operation", Value: "op-1"}})
	assert.Equal(t, http.StatusNotFound, foreign.Code)
}

// AC-07: when the mark and the database both refuse, the API answers 503
// STOP_SEVERE and claims neither fact.
func TestStopTraderReportsSevereWhenNothingCanRecordTheStop(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "ex-severe", "key-severe", 58000927, "gate")
	env.addTrader(authorityAPIUser, "trader-severe", ex.ID, "Severe")
	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-severe").Code)
	waitAPIRunning(t, env.s, "trader-severe")
	require.NoError(t, env.s.store.GormDB().Exec(`CREATE TRIGGER op_insert_fail BEFORE INSERT ON stop_operations
		BEGIN SELECT RAISE(ABORT, 'injected stop failure'); END`).Error)
	require.NoError(t, env.s.store.GormDB().Exec(`CREATE TRIGGER op_update_fail BEFORE UPDATE ON stop_operations
		BEGIN SELECT RAISE(ABORT, 'injected stop failure'); END`).Error)
	lockDir := os.Getenv("NOFX_EXECUTION_LOCK_DIR")
	require.NotEmpty(t, lockDir)
	require.NoError(t, os.WriteFile(filepath.Join(lockDir, "stop-pending"), []byte("blocked"), 0o600))

	w := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-severe/stop", `{"request_id":"op-severe"}`, gin.Params{{Key: "id", Value: "trader-severe"}})
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	payload := decodeStopBody(t, w)
	assert.Equal(t, "STOP_SEVERE", payload["code"])
	assert.Equal(t, store.StopOperationSevere, payload["status"])
	assert.Equal(t, false, payload["intent_written"])
	assert.Equal(t, false, payload["authority_revoked"])
	assert.Equal(t, "op-severe", payload["operation_id"])

	instance, err := env.s.traderManager.GetTrader("trader-severe")
	require.NoError(t, err)
	err = instance.GetUnderlyingTrader().(interface{ CancelProtectiveOrder(string) error }).CancelProtectiveOrder("1")
	assert.ErrorIs(t, err, store.ErrExecutionStale, "the instance is frozen even when nothing recorded the stop")
}

// AC-09: a late stop that names the previous batch leaves the new batch
// running and records the failed operation.
func TestStopTraderRefusesAStaleRunBatch(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "ex-batch", "key-batch", 58000922, "gate")
	env.addTrader(authorityAPIUser, "trader-batch", ex.ID, "Batch")
	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-batch").Code)
	waitAPIRunning(t, env.s, "trader-batch")
	first, err := env.s.store.Trader().GetByID("trader-batch")
	require.NoError(t, err)

	w := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-batch/stop", `{"request_id":"op-1"}`, gin.Params{{Key: "id", Value: "trader-batch"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	stoppedRow, err := env.s.store.Trader().GetByID("trader-batch")
	require.NoError(t, err)
	require.Equal(t, store.TraderDesiredStopped, stoppedRow.DesiredState)

	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-batch").Code)
	waitAPIRunning(t, env.s, "trader-batch")
	second, err := env.s.store.Trader().GetByID("trader-batch")
	require.NoError(t, err)
	require.Greater(t, second.RunID, first.RunID)

	late := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-batch/stop", fmt.Sprintf(`{"request_id":"op-late","run_id":%d}`, first.RunID),
		gin.Params{{Key: "id", Value: "trader-batch"}})
	require.Equal(t, http.StatusConflict, late.Code, late.Body.String())
	payload := decodeStopBody(t, late)
	assert.Equal(t, "STOP_BATCH_CHANGED", payload["code"])
	assert.Equal(t, store.StopOperationFailed, payload["status"])
	assert.Equal(t, false, payload["intent_written"])
	assert.Equal(t, false, payload["authority_revoked"])

	current, err := env.s.store.Trader().GetByID("trader-batch")
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredRunning, current.DesiredState, "the new batch keeps running")
	assert.Equal(t, second.RunID, current.RunID)
	grant, err := env.s.store.AccountExecution().Get(env.key("58000922"))
	require.NoError(t, err)
	require.NotNil(t, grant)
	assert.Equal(t, store.AccountExecutionGranted, grant.Status)
	instance, err := env.s.traderManager.GetTrader("trader-batch")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		running, _ := instance.GetStatus()["is_running"].(bool)
		return running
	}, 5*time.Second, 10*time.Millisecond)
	instance.Stop()
	env.s.traderManager.RemoveTrader("trader-batch")
}

// AC-04: the stop context explains what may still happen, and cancelling it
// changes neither the runtime state nor any cancel request.
func TestStopContextExplainsAndCancelChangesNothing(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-ctx")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
		fullStopOrder(9901, "BTC_USDT", "49000"), fullTakeProfitOrder(9902, "BTC_USDT", "52000"),
	})
	ctx := fetchStartContext(t, env, "trader-ctx")
	require.Len(t, ctx.Positions, 1)
	require.Equal(t, http.StatusOK, confirmStart(t, env, "trader-ctx", fmt.Sprintf(
		`{"request_id":"ctx-start","context_id":%q,"decisions":[]}`, ctx.ContextID)))
	waitAPIRunning(t, env.s, "trader-ctx")
	writesBefore := env.fake.WriteCount(handoverAPIKey)

	w := callHandlerAs(t, env.s.handleStopContext, authorityAPIUser, http.MethodGet,
		"/api/traders/trader-ctx/stop-context", "", gin.Params{{Key: "id", Value: "trader-ctx"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	payload := decodeStopBody(t, w)
	assert.Equal(t, true, payload["in_flight_may_fill"])
	assert.Contains(t, payload["in_flight_warning"], "无法撤回")
	assert.Equal(t, true, payload["positions_retained"])
	assert.Equal(t, true, payload["protection_retained"])
	assert.Equal(t, true, payload["cancel_changes_nothing"])
	assert.Nil(t, payload["grid_cancel_scope"], "ticket 23 fills the grid cancel scope")
	assert.Equal(t, true, payload["is_running"])
	actions, ok := payload["emergency_actions"].([]any)
	require.True(t, ok)
	require.Len(t, actions, 1)
	assert.Equal(t, "emergency_close_on_lost_stop", actions[0].(map[string]any)["kind"])
	assert.Equal(t, true, actions[0].(map[string]any)["authorized"])

	cancel := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-ctx/stop", `{"cancel":true}`, gin.Params{{Key: "id", Value: "trader-ctx"}})
	require.Equal(t, http.StatusOK, cancel.Code, cancel.Body.String())
	cancelled := decodeStopBody(t, cancel)
	assert.Equal(t, true, cancelled["cancelled"])
	assert.Equal(t, false, cancelled["changed"])

	row, err := env.s.store.Trader().GetByID("trader-ctx")
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredRunning, row.DesiredState, "cancel leaves the runtime state unchanged")
	grant, err := env.s.store.AccountExecution().Get(env.key("58000910"))
	require.NoError(t, err)
	require.NotNil(t, grant)
	assert.Equal(t, store.AccountExecutionGranted, grant.Status)
	assert.Equal(t, writesBefore, env.fake.WriteCount(handoverAPIKey), "cancel sends no cancel request")

	instance, err := env.s.traderManager.GetTrader("trader-ctx")
	require.NoError(t, err)
	instance.Stop()
	env.s.traderManager.RemoveTrader("trader-ctx")
}

// AC-06: a failed intent commit answers 503 with the unconfirmed facts, keeps
// the mark and freezes the instance; retrying the same request id completes it.
func TestStopTraderReportsUnconfirmedAndRetryCompletes(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "ex-pending", "key-pending", 58000923, "gate")
	env.addTrader(authorityAPIUser, "trader-pending", ex.ID, "Pending")
	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-pending").Code)
	waitAPIRunning(t, env.s, "trader-pending")
	require.NoError(t, env.s.store.GormDB().Exec(`CREATE TRIGGER op_update_fail BEFORE UPDATE ON stop_operations
		BEGIN SELECT RAISE(ABORT, 'injected stop failure'); END`).Error)

	w := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-pending/stop", `{"request_id":"op-retry"}`, gin.Params{{Key: "id", Value: "trader-pending"}})
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	payload := decodeStopBody(t, w)
	assert.Equal(t, "STOP_UNCONFIRMED", payload["code"])
	assert.Equal(t, store.StopOperationPending, payload["status"])
	assert.Equal(t, false, payload["intent_written"])
	assert.Equal(t, false, payload["authority_revoked"])
	assert.Equal(t, true, payload["mark_written"])
	assert.Equal(t, "op-retry", payload["operation_id"])
	marks, err := store.ListStopPending(env.key("58000923"))
	require.NoError(t, err)
	require.Len(t, marks, 1)

	instance, err := env.s.traderManager.GetTrader("trader-pending")
	require.NoError(t, err)
	err = instance.GetUnderlyingTrader().(interface{ CancelProtectiveOrder(string) error }).CancelProtectiveOrder("1")
	assert.ErrorIs(t, err, store.ErrExecutionStale, "the instance is frozen although the database failed")

	// Sync on the run-exit revoke before retrying. This deterministically
	// reproduces the interleaving where the first stop's failed transaction
	// leaves the row granted, then Run exits and consumes that authority.
	accountKey := env.key("58000923")
	revokeAudits := func() (int, error) {
		events, auditErr := env.s.store.AccountExecution().ListAudit(accountKey)
		if auditErr != nil {
			return 0, auditErr
		}
		count := 0
		for _, event := range events {
			if event.Event == store.AccountAuditRevoked {
				count++
			}
		}
		return count, nil
	}
	require.Eventually(t, func() bool {
		grant, getErr := env.s.store.AccountExecution().Get(accountKey)
		if getErr != nil || grant == nil ||
			grant.Status != store.AccountExecutionRevoked ||
			grant.RevokedReason != "run_exited" {
			return false
		}
		count, auditErr := revokeAudits()
		return auditErr == nil && count == 1
	}, 5*time.Second, 10*time.Millisecond,
		"run exit must revoke and audit the authority left by the failed stop transaction")

	// The database recovers; the same request id retries the same operation.
	require.NoError(t, env.s.store.GormDB().Exec(`DROP TRIGGER op_update_fail`).Error)
	retry := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-pending/stop", `{"request_id":"op-retry"}`, gin.Params{{Key: "id", Value: "trader-pending"}})
	require.Equal(t, http.StatusOK, retry.Code, retry.Body.String())
	final := decodeStopBody(t, retry)
	assert.Equal(t, store.StopOperationSucceeded, final["status"])
	assert.Equal(t, true, final["intent_written"])
	assert.Equal(t, true, final["authority_revoked"])
	marks, err = store.ListStopPending(env.key("58000923"))
	require.NoError(t, err)
	assert.Empty(t, marks, "the confirmed retry clears its mark")
	auditCount, err := revokeAudits()
	require.NoError(t, err)
	assert.Equal(t, 1, auditCount, "the retry must not record a second revocation")
	storedOp, err := env.s.store.StopOperation().Get("op-retry")
	require.NoError(t, err)
	assert.True(t, storedOp.AuthorityRevoked, "the persisted operation must report the revoked authority")
	env.s.traderManager.RemoveTrader("trader-pending")
}

// AC-03: after the stop the keeper keeps reconciling fills and protection on
// its own probe adapter, fires the authorized emergency close and never runs
// a new decision.
func TestStoppedTraderKeepsReconciliationAndEmergencyClose(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-keep")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
		fullStopOrder(9911, "BTC_USDT", "49000"), fullTakeProfitOrder(9912, "BTC_USDT", "52000"),
	})
	ctx := fetchStartContext(t, env, "trader-keep")
	require.Len(t, ctx.Positions, 1)
	require.Equal(t, http.StatusOK, confirmStart(t, env, "trader-keep", fmt.Sprintf(
		`{"request_id":"keep-start","context_id":%q,"decisions":[]}`, ctx.ContextID)))
	waitAPIRunning(t, env.s, "trader-keep")

	stub := newStopKeeperStub(t, env.s.store, "trader-keep")
	original := buildExchangeProbeTrader
	buildExchangeProbeTrader = func(*store.Exchange, string) (trader.Trader, error) { return stub, nil }
	prevInterval := trader.StopKeeperSyncInterval
	trader.StopKeeperSyncInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		buildExchangeProbeTrader = original
		trader.StopKeeperSyncInterval = prevInterval
	})

	w := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-keep/stop", `{"request_id":"op-keep"}`, gin.Params{{Key: "id", Value: "trader-keep"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Wait for the decision loop to finish its current cycle and exit; the
	// in-flight cycle may still record its own decision after the stop, so the
	// stable count is the baseline the keeper may not change.
	instance, err := env.s.traderManager.GetTrader("trader-keep")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		running, _ := instance.GetStatus()["is_running"].(bool)
		return !running
	}, 5*time.Second, 5*time.Millisecond)
	countDecisions := func() int {
		records, _ := env.s.store.Decision().GetLatestRecords("trader-keep", 100)
		return len(records)
	}
	decisionsSettled := -1
	require.Eventually(t, func() bool {
		current := countDecisions()
		if current == decisionsSettled {
			return true
		}
		decisionsSettled = current
		return false
	}, 2*time.Second, 100*time.Millisecond, "the in-flight decision cycle settles")

	require.Eventually(t, func() bool { return stub.closeCalls() >= 1 }, 5*time.Second, 5*time.Millisecond,
		"the stopped trader's keeper fires the authorized emergency close on a lost stop")
	require.Eventually(t, func() bool { return stub.syncCalls() >= 1 }, 5*time.Second, 5*time.Millisecond,
		"the stopped trader's keeper keeps reconciling orders and fills")
	var fills int64
	require.NoError(t, env.s.store.GormDB().Table("trader_fills").Where("trader_id = ?", "trader-keep").Count(&fills).Error)
	assert.Equal(t, int64(1), fills, "a triggered stop fill and its fee are recorded after the stop")
	assert.GreaterOrEqual(t, stub.protectionReads(), 1)
	// AC-15: the unrelieved protection anomaly stays in the risk data source
	// after the stop (the workspace display is ticket 28).
	health := instance.ProtectionMonitorHealth()
	assert.Equal(t, "degraded", health.State)
	assert.Equal(t, "critical", health.AlertLevel)
	assert.Contains(t, health.AlertMessage, "lost stop loss")

	// No new decision was started by the stopped trader's keeper.
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, decisionsSettled, countDecisions(), "the stopped trader runs no new decision")
	env.s.traderManager.RemoveTrader("trader-keep")
}

// AC-11: removing the last credential of an account that still carries
// responsibilities is refused with the blocking list; stopping stays possible.
func TestDeleteExchangeRefusesWithResponsibilities(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "ex-cred", "key-cred", 58000928, "gate")
	env.addTrader(authorityAPIUser, "trader-cred", ex.ID, "Cred")
	require.NoError(t, env.s.store.Exchange().SetAccountKey(authorityAPIUser, ex.ID, env.key("58000928"), time.Now()))
	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-cred").Code)
	waitAPIRunning(t, env.s, "trader-cred")

	blocked := callHandlerAs(t, env.s.handleDeleteExchange, authorityAPIUser, http.MethodDelete,
		"/api/exchanges/"+ex.ID, "", gin.Params{{Key: "id", Value: ex.ID}})
	require.Equal(t, http.StatusConflict, blocked.Code, blocked.Body.String())
	payload := decodeStopBody(t, blocked)
	assert.Equal(t, "RESPONSIBILITY_PENDING", payload["code"])
	assert.Contains(t, fmt.Sprint(payload["blocking"]), "active run")
	still, err := env.s.store.Exchange().GetByID(authorityAPIUser, ex.ID)
	require.NoError(t, err)
	require.NotNil(t, still, "the credential stays")

	// The stop itself stays available while the credential is refused.
	stop := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-cred/stop", `{"request_id":"op-cred"}`, gin.Params{{Key: "id", Value: "trader-cred"}})
	require.Equal(t, http.StatusOK, stop.Code, stop.Body.String())
	env.s.traderManager.RemoveTrader("trader-cred")
}

type stopKeeperStub struct {
	types.Trader
	mu         sync.Mutex
	store      *store.Store
	traderID   string
	protection types.PositionProtection
	closed     int
	synced     int
	reads      int
}

func newStopKeeperStub(t *testing.T, st *store.Store, traderID string) *stopKeeperStub {
	t.Helper()
	return &stopKeeperStub{
		store: st, traderID: traderID,
		protection: types.PositionProtection{Status: types.ProtectionStatusTPOnly, TakeProfit: 52000, Known: false},
	}
}

func (s *stopKeeperStub) GetPositions() ([]map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed > 0 {
		return nil, nil // the emergency close emptied the position
	}
	return []map[string]interface{}{{
		"symbol": "BTC_USDT", "side": "long", "positionAmt": 1.0, "entryPrice": 50000.0, "markPrice": 50100.0,
	}}, nil
}

func (s *stopKeeperStub) GetOpenOrders(string) ([]types.OpenOrder, error) { return nil, nil }

func (s *stopKeeperStub) PositionProtection(string, string) (types.PositionProtection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	return s.protection, nil
}

func (s *stopKeeperStub) UpdateProtection(types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	return types.ProtectionUpdateResult{}, nil
}

func (s *stopKeeperStub) CloseLong(symbol string, quantity float64) (map[string]interface{}, error) {
	s.mu.Lock()
	s.closed++
	s.mu.Unlock()
	return map[string]interface{}{"orderId": "close-1"}, nil
}

func (s *stopKeeperStub) CloseShort(string, float64) (map[string]interface{}, error) {
	s.mu.Lock()
	s.closed++
	s.mu.Unlock()
	return map[string]interface{}{"orderId": "close-2"}, nil
}

// SyncOrdersFromGate stands in for the exchange order sync: it records the
// fill and fee a triggered stop produces.
func (s *stopKeeperStub) SyncOrdersFromGate(traderID, exchangeID, exchangeType string, st *store.Store) error {
	s.mu.Lock()
	s.synced++
	first := s.synced == 1
	s.mu.Unlock()
	if !first {
		return nil
	}
	return st.Order().CreateFill(&store.TraderFill{
		TraderID: traderID, ExchangeID: exchangeID, ExchangeType: exchangeType,
		OrderID: 1, ExchangeOrderID: "stop-1", ExchangeTradeID: "fill-stop-1",
		Symbol: "BTCUSDT", Side: "SELL", Price: 49000, Quantity: 1, QuoteQuantity: 49000,
		Commission: 0.49, CommissionAsset: "USDT", RealizedPnL: -100, CreatedAt: time.Now().UTC().UnixMilli(),
	})
}

func (s *stopKeeperStub) closeCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *stopKeeperStub) syncCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.synced
}

func (s *stopKeeperStub) protectionReads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

// AC-10/AC-11/AC-12: deleting another user's trader changes nothing; the
// owner's delete is refused while a responsibility remains and then removes
// the trader with its snapshots.
func TestDeleteTraderCrossUserAndResponsibilities(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "ex-del", "key-del", 58000924, "gate")
	env.addTrader(authorityAPIUser, "trader-del", ex.ID, "Del")
	require.NoError(t, env.s.store.GormDB().Create(&store.EquitySnapshot{TraderID: "trader-del", Timestamp: time.Now(), TotalEquity: 9}).Error)
	lifecycle, err := env.s.store.PositionManagement().ObservePosition("acct-del", "BTC_USDT", "long", 1, 50000, 50100, 1, store.LifecycleOriginSelf, 0, 1)
	require.NoError(t, err)
	require.NoError(t, env.s.store.GormDB().Model(&store.PositionLifecycle{}).Where("id = ?", lifecycle.ID).
		Update("manager_trader_id", "trader-del").Error)

	foreign := callHandlerAs(t, env.s.handleDeleteTrader, authorityOtherUser, http.MethodDelete,
		"/api/traders/trader-del", "", gin.Params{{Key: "id", Value: "trader-del"}})
	assert.Equal(t, http.StatusNotFound, foreign.Code)
	var snapshots int64
	require.NoError(t, env.s.store.GormDB().Model(&store.EquitySnapshot{}).Where("trader_id = ?", "trader-del").Count(&snapshots).Error)
	assert.Equal(t, int64(1), snapshots, "another user's call removes no history")
	_, err = env.s.store.Trader().GetByID("trader-del")
	require.NoError(t, err)
	assert.Zero(t, env.fake.WriteCount("key-del"), "deleting a trader makes no exchange call")

	blocked := callHandlerAs(t, env.s.handleDeleteTrader, authorityAPIUser, http.MethodDelete,
		"/api/traders/trader-del", "", gin.Params{{Key: "id", Value: "trader-del"}})
	require.Equal(t, http.StatusConflict, blocked.Code, blocked.Body.String())
	payload := decodeStopBody(t, blocked)
	assert.Equal(t, "RESPONSIBILITY_PENDING", payload["code"])
	blocking, _ := payload["blocking"].([]any)
	assert.Contains(t, fmt.Sprint(blocking), "open position lifecycles")
	_, err = env.s.store.Trader().GetByID("trader-del")
	require.NoError(t, err, "the refused delete kept the trader")
	require.NoError(t, env.s.store.GormDB().Model(&store.EquitySnapshot{}).Where("trader_id = ?", "trader-del").Count(&snapshots).Error)
	assert.Equal(t, int64(1), snapshots)

	require.NoError(t, env.s.store.PositionManagement().CloseLifecycle(lifecycle.ID, 2, "closed"))
	deleted := callHandlerAs(t, env.s.handleDeleteTrader, authorityAPIUser, http.MethodDelete,
		"/api/traders/trader-del", "", gin.Params{{Key: "id", Value: "trader-del"}})
	require.Equal(t, http.StatusOK, deleted.Code, deleted.Body.String())
	_, err = env.s.store.Trader().GetByID("trader-del")
	assert.Error(t, err)
	require.NoError(t, env.s.store.GormDB().Model(&store.EquitySnapshot{}).Where("trader_id = ?", "trader-del").Count(&snapshots).Error)
	assert.Zero(t, snapshots)
}

// AC-13: a rebind needs the trader stopped and its responsibilities settled;
// the change records one account segment with the balance reset excluded from
// profit.
func TestRebindRequiresStopAndRecordsTheSegment(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	oldEx := env.addExchange(authorityAPIUser, "ex-old", "key-old", 58000925, "gate")
	newEx := env.addExchange(authorityAPIUser, "ex-new", "key-new", 58000926, "gate")
	env.addTrader(authorityAPIUser, "trader-rebind", oldEx.ID, "Rebind")
	require.NoError(t, env.s.store.Exchange().SetAccountKey(authorityAPIUser, oldEx.ID, env.key("58000925"), time.Now()))
	require.NoError(t, env.s.store.Exchange().SetAccountKey(authorityAPIUser, newEx.ID, env.key("58000926"), time.Now()))

	body := fmt.Sprintf(`{"name":"Rebind","ai_model_id":"model-%s","exchange_id":"%s","strategy_id":"strategy-%s","scan_interval_minutes":3}`,
		authorityAPIUser, newEx.ID, authorityAPIUser)
	w := callHandlerAs(t, env.s.handleUpdateTrader, authorityAPIUser, http.MethodPut,
		"/api/traders/trader-rebind", body, gin.Params{{Key: "id", Value: "trader-rebind"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	segments, err := env.s.store.Trader().ListAccountSegments(authorityAPIUser, "trader-rebind")
	require.NoError(t, err)
	require.Len(t, segments, 1)
	assert.Equal(t, env.key("58000925"), segments[0].FromAccountKey)
	assert.Equal(t, env.key("58000926"), segments[0].ToAccountKey)
	assert.True(t, segments[0].InitialBalanceReset)

	// Rebinding back while the trader runs is refused.
	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-rebind").Code)
	waitAPIRunning(t, env.s, "trader-rebind")
	back := fmt.Sprintf(`{"name":"Rebind","ai_model_id":"model-%s","exchange_id":"%s","strategy_id":"strategy-%s","scan_interval_minutes":3}`,
		authorityAPIUser, oldEx.ID, authorityAPIUser)
	refused := callHandlerAs(t, env.s.handleUpdateTrader, authorityAPIUser, http.MethodPut,
		"/api/traders/trader-rebind", back, gin.Params{{Key: "id", Value: "trader-rebind"}})
	require.Equal(t, http.StatusConflict, refused.Code, refused.Body.String())
	assert.Equal(t, "REBIND_REQUIRES_STOP", decodeStopBody(t, refused)["code"])
	instance, err := env.s.traderManager.GetTrader("trader-rebind")
	require.NoError(t, err)
	instance.Stop()
	env.s.traderManager.RemoveTrader("trader-rebind")

	// With the run stopped but a lifecycle still managed, the rebind is refused
	// with the blocking list.
	require.Equal(t, http.StatusOK, callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-rebind/stop", `{"request_id":"op-rb"}`, gin.Params{{Key: "id", Value: "trader-rebind"}}).Code)
	lifecycle, err := env.s.store.PositionManagement().ObservePosition(env.key("58000926"), "ETH_USDT", "long", 1, 3000, 3010, 1, store.LifecycleOriginSelf, 0, 1)
	require.NoError(t, err)
	require.NoError(t, env.s.store.GormDB().Model(&store.PositionLifecycle{}).Where("id = ?", lifecycle.ID).
		Update("manager_trader_id", "trader-rebind").Error)
	blocked := callHandlerAs(t, env.s.handleUpdateTrader, authorityAPIUser, http.MethodPut,
		"/api/traders/trader-rebind", back, gin.Params{{Key: "id", Value: "trader-rebind"}})
	require.Equal(t, http.StatusConflict, blocked.Code, blocked.Body.String())
	assert.Equal(t, "RESPONSIBILITY_PENDING", decodeStopBody(t, blocked)["code"])
	row, err := env.s.store.Trader().GetByID("trader-rebind")
	require.NoError(t, err)
	assert.Equal(t, newEx.ID, row.ExchangeID, "the refused rebind kept the binding")
}

func TestStopTraderRejectsInvalidRequestID(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "ex-inv", "key-inv", 58000940, "gate")
	env.addTrader(authorityAPIUser, "trader-inv", ex.ID, "Inv")
	w := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-inv/stop", `{"request_id":"../../escaped"}`, gin.Params{{Key: "id", Value: "trader-inv"}})
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}

func TestUpdateTraderRefusesCrossUserExchangeRebind(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	exA := env.addExchange(authorityAPIUser, "ex-ua", "k-ua", 58000941, "gate")
	exB := env.addExchange(authorityOtherUser, "ex-ub", "k-ub", 58000942, "gate")
	env.addTrader(authorityAPIUser, "trader-cu", exA.ID, "CU")
	body := fmt.Sprintf(`{"name":"CU","ai_model_id":"model-%s","exchange_id":"%s","strategy_id":"strategy-%s","scan_interval_minutes":3}`,
		authorityAPIUser, exB.ID, authorityAPIUser)
	w := callHandlerAs(t, env.s.handleUpdateTrader, authorityAPIUser, http.MethodPut,
		"/api/traders/trader-cu", body, gin.Params{{Key: "id", Value: "trader-cu"}})
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	row, err := env.s.store.Trader().GetByID("trader-cu")
	require.NoError(t, err)
	assert.Equal(t, exA.ID, row.ExchangeID, "cross-user rebind must not mutate DB")
}

func TestUpdateTraderRefusesRebindWhileDesiredRunningRestricted(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	exA := env.addExchange(authorityAPIUser, "ex-rra", "k-rra", 58000943, "gate")
	exB := env.addExchange(authorityAPIUser, "ex-rrb", "k-rrb", 58000944, "gate")
	env.addTrader(authorityAPIUser, "trader-rr", exA.ID, "RR")
	require.NoError(t, env.s.store.Trader().MarkStarted(authorityAPIUser, "trader-rr"))
	require.NoError(t, env.s.store.Trader().MarkRestricted(authorityAPIUser, "trader-rr", "stop_pending_unconfirmed"))

	body := fmt.Sprintf(`{"name":"RR","ai_model_id":"model-%s","exchange_id":"%s","strategy_id":"strategy-%s","scan_interval_minutes":3}`,
		authorityAPIUser, exB.ID, authorityAPIUser)
	w := callHandlerAs(t, env.s.handleUpdateTrader, authorityAPIUser, http.MethodPut,
		"/api/traders/trader-rr", body, gin.Params{{Key: "id", Value: "trader-rr"}})
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Equal(t, "REBIND_REQUIRES_STOP", decodeStopBody(t, w)["code"])
	row, err := env.s.store.Trader().GetByID("trader-rr")
	require.NoError(t, err)
	assert.Equal(t, exA.ID, row.ExchangeID)
}

func TestDeleteTraderRefusesRunningEmptyTrader(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "ex-delr", "k-delr", 58000945, "gate")
	env.addTrader(authorityAPIUser, "trader-delr", ex.ID, "DelR")
	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-delr").Code)
	waitAPIRunning(t, env.s, "trader-delr")
	t.Cleanup(func() { env.s.traderManager.RemoveTrader("trader-delr") })
	sentinel := store.EquitySnapshot{TraderID: "trader-delr", Timestamp: time.Now(), TotalEquity: 7}
	require.NoError(t, env.s.store.GormDB().Create(&sentinel).Error)

	w := callHandlerAs(t, env.s.handleDeleteTrader, authorityAPIUser, http.MethodDelete,
		"/api/traders/trader-delr", "", gin.Params{{Key: "id", Value: "trader-delr"}})
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	payload := decodeStopBody(t, w)
	assert.Equal(t, "RESPONSIBILITY_PENDING", payload["code"])
	assert.Contains(t, fmt.Sprint(payload["blocking"]), "active run")
	// Startup cycle may write additional snapshots concurrently; verify the seeded row survives intact.
	var kept store.EquitySnapshot
	require.NoError(t, env.s.store.GormDB().Where("id = ? AND trader_id = ?", sentinel.ID, "trader-delr").First(&kept).Error)
	assert.InDelta(t, 7.0, kept.TotalEquity, 1e-9)
	_, err := env.s.store.Trader().GetByID("trader-delr")
	require.NoError(t, err)
}

func TestModelForceShrinkSurfacesKeeperAlertInWorkspaceSummary(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-fs-alert")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
		fullStopOrder(8841, "BTC_USDT", "49000"), fullTakeProfitOrder(8842, "BTC_USDT", "52000"),
	})
	ctx := fetchStartContext(t, env, "trader-fs-alert")
	require.Equal(t, http.StatusOK, confirmStart(t, env, "trader-fs-alert", fmt.Sprintf(
		`{"request_id":"fs-alert-start","context_id":%q,"decisions":[]}`, ctx.ContextID)))
	waitAPIRunning(t, env.s, "trader-fs-alert")

	stub := newStopKeeperStub(t, env.s.store, "trader-fs-alert")
	orig := buildExchangeProbeTrader
	buildExchangeProbeTrader = func(*store.Exchange, string) (trader.Trader, error) { return stub, nil }
	prevInterval := trader.StopKeeperSyncInterval
	trader.StopKeeperSyncInterval = 10 * time.Millisecond
	t.Cleanup(func() {
		buildExchangeProbeTrader = orig
		trader.StopKeeperSyncInterval = prevInterval
		env.s.traderManager.StopAll()
	})

	modelID := "model-" + authorityAPIUser
	body := fmt.Sprintf(`{"models":{"%s":{"enabled":true,"context_window":1024,"max_output_tokens":512}},"force":true}`, modelID)
	w := callHandlerAs(t, env.s.handleUpdateModelConfigs, authorityAPIUser, http.MethodPut, "/api/models", body, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var found *manager.WorkspaceTraderSummary
	require.Eventually(t, func() bool {
		summary, err := manager.BuildWorkspaceSummary(env.s.store, env.s.traderManager, authorityAPIUser)
		if err != nil {
			return false
		}
		for i := range summary.Traders {
			if summary.Traders[i].TraderID == "trader-fs-alert" && summary.Traders[i].ProtectionAlertLevel != "" {
				found = &summary.Traders[i]
				return true
			}
		}
		return false
	}, 3*time.Second, 10*time.Millisecond)
	require.NotNil(t, found)
	assert.False(t, found.IsRunning, "force-shrunk trader must not report AI decisions running")
	assert.Equal(t, "critical", found.ProtectionAlertLevel)
	assert.Contains(t, found.ProtectionAlertMessage, "lost stop loss")
}

func TestStopContextReturnsErrorWhenResponsibilitiesFail(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "ex-ctxerr", "k-ctxerr", 58000946, "gate")
	env.addTrader(authorityAPIUser, "trader-ctxerr", ex.ID, "CtxErr")
	require.NoError(t, env.s.store.GormDB().Exec(`DROP TABLE position_lifecycles`).Error)
	w := callHandlerAs(t, env.s.handleStopContext, authorityAPIUser, http.MethodGet,
		"/api/traders/trader-ctxerr/stop-context", "", gin.Params{{Key: "id", Value: "trader-ctxerr"}})
	assert.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
}

func TestStopTraderReturns503WhenDBReadFails(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "ex-dberr", "k-dberr", 58000947, "gate")
	env.addTrader(authorityAPIUser, "trader-dberr", ex.ID, "DBErr")
	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-dberr").Code)
	waitAPIRunning(t, env.s, "trader-dberr")
	t.Cleanup(func() { env.s.traderManager.RemoveTrader("trader-dberr") })
	require.NoError(t, env.s.store.Close())

	w := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-dberr/stop", `{"request_id":"op-dberr"}`, gin.Params{{Key: "id", Value: "trader-dberr"}})
	assert.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	payload := decodeStopBody(t, w)
	assert.Equal(t, "STOP_UNCONFIRMED", payload["code"])
	assert.Equal(t, false, payload["intent_written"])
	assert.Equal(t, false, payload["authority_revoked"])
}

func TestStopContextGridScopeAndForeignExclusionAndCancelZero(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "ex-grid-ctx", "key-grid-ctx", 58000951, "gate")
	accountKey := env.key("58000951")
	require.NoError(t, env.s.store.GormDB().Model(&store.Exchange{}).Where("id = ?", ex.ID).Update("account_key", accountKey).Error)
	require.NoError(t, env.s.store.Strategy().Create(&store.Strategy{
		ID: "strategy-grid-ctx", UserID: authorityAPIUser, Name: "Grid Ctx", Version: 1,
		Config: `{"strategy_type":"grid_trading","grid_config":{"symbol":"ETHUSDT","grid_count":4,"total_investment":200,"leverage":2,"upper_price":4000,"lower_price":3000}}`,
	}))
	require.NoError(t, env.s.store.Trader().Create(&store.Trader{
		ID: "trader-grid-zero", UserID: authorityAPIUser, Name: "Grid Zero",
		AIModelID: "model-" + authorityAPIUser, ExchangeID: ex.ID, StrategyID: "strategy-grid-ctx",
		DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped, RunID: 4,
	}))
	require.NoError(t, env.s.store.Trader().Create(&store.Trader{
		ID: "trader-grid-active", UserID: authorityAPIUser, Name: "Grid Active",
		AIModelID: "model-" + authorityAPIUser, ExchangeID: ex.ID, StrategyID: "strategy-grid-ctx",
		DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRunning, IsRunning: true, RunID: 5,
	}))

	// 1. Grid trader with 0 unfilled orders returns a non-null empty scope.
	wZero := callHandlerAs(t, env.s.handleStopContext, authorityAPIUser, http.MethodGet,
		"/api/traders/trader-grid-zero/stop-context", "", gin.Params{{Key: "id", Value: "trader-grid-zero"}})
	require.Equal(t, http.StatusOK, wZero.Code, wZero.Body.String())
	zeroPayload := decodeStopBody(t, wZero)
	require.NotNil(t, zeroPayload["grid_cancel_scope"], "grid trader must return typed grid_cancel_scope even with 0 orders")
	zeroScope := zeroPayload["grid_cancel_scope"].(map[string]any)
	assert.Equal(t, []any{}, zeroScope["cancel_own_unfilled_risk_increasing_order_ids"])
	assert.Equal(t, []any{}, zeroScope["cancel_items"])
	assert.Equal(t, true, zeroScope["keeps_positions"])
	assert.Equal(t, true, zeroScope["keeps_protection"])
	assert.Equal(t, true, zeroPayload["positions_retained"])
	assert.Equal(t, true, zeroPayload["protection_retained"])
	assert.Equal(t, true, zeroPayload["cancel_changes_nothing"])

	// 2. Active grid round filters out foreign grid_id, reduce-only, non-risk, filled, and other-trader orders.
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, env.s.store.Grid().SaveGridExecutionRound(&store.GridExecutionRound{
		RoundID: "rnd-active", AccountKey: accountKey, TraderID: "trader-grid-active", RunID: 5,
		GridID: "grid-active", Status: store.GridRoundSucceeded, CreatedAt: now, UpdatedAt: now,
	}))
	seed := func(actionID, traderID, gridID, orderID, stage string, riskIncreasing, reduceOnly bool, filled, remaining float64) {
		require.NoError(t, env.s.store.GormDB().Create(&store.GridExecutionAction{
			ActionID: actionID, OperationID: "op-" + actionID, AccountKey: accountKey, TraderID: traderID,
			RunID: 5, GridID: gridID, Symbol: "ETHUSDT", Side: "buy", Price: 3200,
			RequestedQuantity: 0.1, FilledQuantity: filled, RemainingQuantity: remaining,
			RiskIncreasing: riskIncreasing, ReduceOnly: reduceOnly,
			ExchangeOrderID: orderID, Stage: stage, CreatedAt: now, UpdatedAt: now,
		}).Error)
		if !riskIncreasing {
			// GORM applies default:true when creating a zero-value bool field.
			require.NoError(t, env.s.store.GormDB().Model(&store.GridExecutionAction{}).
				Where("action_id = ?", actionID).Update("risk_increasing", false).Error)
		}
	}
	seed("a-own-open", "trader-grid-active", "grid-active", "ord-own-open", store.GridStageOpen, true, false, 0, 0.1)
	seed("a-old-grid", "trader-grid-active", "grid-old", "ord-old-grid", store.GridStageOpen, true, false, 0, 0.1)
	seed("a-reduce", "trader-grid-active", "grid-active", "ord-reduce", store.GridStageOpen, true, true, 0, 0.1)
	seed("a-nonrisk", "trader-grid-active", "grid-active", "ord-nonrisk", store.GridStageOpen, false, false, 0, 0.1)
	seed("a-other", "trader-grid-zero", "grid-active", "ord-other-trader", store.GridStageOpen, true, false, 0, 0.1)
	seed("a-filled", "trader-grid-active", "grid-active", "ord-filled", store.GridStageFilled, true, false, 0.1, 0)

	wActive := callHandlerAs(t, env.s.handleStopContext, authorityAPIUser, http.MethodGet,
		"/api/traders/trader-grid-active/stop-context", "", gin.Params{{Key: "id", Value: "trader-grid-active"}})
	require.Equal(t, http.StatusOK, wActive.Code, wActive.Body.String())
	activePayload := decodeStopBody(t, wActive)
	require.NotNil(t, activePayload["grid_cancel_scope"])
	scope := activePayload["grid_cancel_scope"].(map[string]any)
	assert.Equal(t, "grid-active", scope["grid_id"])
	assert.Equal(t, []any{"ord-own-open"}, scope["cancel_own_unfilled_risk_increasing_order_ids"])
	items := scope["cancel_items"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, "ord-own-open", items[0].(map[string]any)["order_id"])
	assert.Equal(t, store.GridCancelStatusPending, items[0].(map[string]any)["status"])
	assert.Equal(t, true, scope["keeps_positions"])
	assert.Equal(t, true, scope["keeps_protection"])
	assert.Equal(t, true, scope["in_flight_may_still_fill"])

	// 3. Stopping the grid trader records pending cancel status queryable via GET stop-operations.
	wStop := callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-grid-active/stop", `{"request_id":"op-grid-api-stop","run_id":5}`,
		gin.Params{{Key: "id", Value: "trader-grid-active"}})
	require.Equal(t, http.StatusOK, wStop.Code, wStop.Body.String())
	wOp := callHandlerAs(t, env.s.handleGetStopOperation, authorityAPIUser, http.MethodGet,
		"/api/traders/trader-grid-active/stop-operations/op-grid-api-stop", "",
		gin.Params{{Key: "id", Value: "trader-grid-active"}, {Key: "operation", Value: "op-grid-api-stop"}})
	require.Equal(t, http.StatusOK, wOp.Code, wOp.Body.String())
	opItems := decodeStopBody(t, wOp)["cancel_items"].([]any)
	require.Len(t, opItems, 1)
	assert.Equal(t, "ord-own-open", opItems[0].(map[string]any)["order_id"])
	assert.Equal(t, store.GridCancelStatusPending, opItems[0].(map[string]any)["status"])
}
