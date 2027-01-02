package manager

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/accountlock"
	"nofx/store"
	"nofx/trader"
	gateadapter "nofx/trader/gate"
	"nofx/trader/gate/gatefake"
	"nofx/trader/types"
)

// restoredRunner brings one trader up through the restore path so it holds a
// live grant, a running loop and a current batch id.
func restoredRunner(t *testing.T, env *authorityEnv, tm *TraderManager, id string, uid int64) (*store.Trader, *store.ExecutionAuthority) {
	t.Helper()
	ex := env.addExchange("key-"+id, uid, "gate")
	env.addTrader(id, ex.ID, true)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	waitAuthorityRunning(t, tm, id)
	row, err := env.st.Trader().GetByID(id)
	require.NoError(t, err)
	require.NotNil(t, row)
	grant, err := env.st.AccountExecution().Get(env.key(strconv.FormatInt(uid, 10)))
	require.NoError(t, err)
	require.NotNil(t, grant)
	return row, env.st.AccountExecution().Authority(grant)
}

// AC-01/AC-02/AC-05: the deterministic stop freezes the instance, writes the
// intent, revokes the epoch and finalises the operation in one commit, clears
// its mark, and sends no close to the exchange.
func TestStopTraderWritesIntentEpochAndOperationAndClosesNothing(t *testing.T) {
	env := newAuthorityEnv(t)
	tm := newStoppedOnCleanupManager(t)
	row, _ := restoredRunner(t, env, tm, "trader-stop", 58000903)
	instance, err := tm.GetTrader("trader-stop")
	require.NoError(t, err)
	adapter := instance.GetUnderlyingTrader()
	env.fake.SetPositions("key-trader-stop", nil)

	op, err := tm.StopTrader(env.st, authorityUser, "trader-stop", StopRequest{OperationID: "op-stop", ExpectedRunID: row.RunID})
	require.NoError(t, err)
	require.NotNil(t, op)
	assert.Equal(t, store.StopOperationSucceeded, op.Status)
	assert.True(t, op.IntentWritten)
	assert.True(t, op.AuthorityRevoked)
	assert.Equal(t, row.RunID, op.RunID)
	assert.Equal(t, env.key("58000903"), op.AccountKey)

	after, err := env.st.Trader().GetByID("trader-stop")
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredStopped, after.DesiredState)
	assert.Equal(t, store.TraderRuntimeStopped, after.RuntimeStatus)
	assert.Equal(t, store.TraderStopReasonManual, after.Reason)
	assert.Equal(t, row.RunID, after.RunID, "a stop opens no new batch")
	grant, err := env.st.AccountExecution().Get(env.key("58000903"))
	require.NoError(t, err)
	assert.Equal(t, store.AccountExecutionRevoked, grant.Status)
	assert.Equal(t, store.TraderStopReasonManual, grant.RevokedReason)

	marks, err := store.ListStopPending(env.key("58000903"))
	require.NoError(t, err)
	assert.Empty(t, marks, "a confirmed stop clears its mark")
	assert.Zero(t, env.fake.WriteCount("key-trader-stop"), "the stop itself places no order and closes nothing")

	// AC-01: the frozen instance can no longer reach the exchange.
	err = adapter.(interface{ CancelProtectiveOrder(string) error }).CancelProtectiveOrder("123")
	assert.ErrorIs(t, err, store.ErrExecutionStale)
	assert.Zero(t, env.fake.WriteCount("key-trader-stop"), "the stopped instance writes nothing")
}

// AC-09: a repeated operation id returns the stored result without a second
// effect; a stop that names an older batch leaves the running batch alone.
func TestStopTraderIsIdempotentAndRefusesAStaleBatch(t *testing.T) {
	env := newAuthorityEnv(t)
	tm := newStoppedOnCleanupManager(t)
	row, _ := restoredRunner(t, env, tm, "trader-idem", 58000904)

	first, err := tm.StopTrader(env.st, authorityUser, "trader-idem", StopRequest{OperationID: "op-same", ExpectedRunID: row.RunID})
	require.NoError(t, err)
	again, err := tm.StopTrader(env.st, authorityUser, "trader-idem", StopRequest{OperationID: "op-same", ExpectedRunID: row.RunID})
	require.NoError(t, err)
	assert.Equal(t, first.ID, again.ID)
	assert.Equal(t, first.Status, again.Status)
	assert.Equal(t, first.CreatedAt, again.CreatedAt)
	assert.Equal(t, first.UpdatedAt, again.UpdatedAt, "the repeated call rewrites nothing")
	ops, err := env.st.StopOperation().ListByTrader("trader-idem")
	require.NoError(t, err)
	assert.Len(t, ops, 1)

	// A newer batch is now running. A late stop for the old batch is refused.
	require.NoError(t, env.st.Trader().MarkStarted(authorityUser, "trader-idem"))
	newRow, err := env.st.Trader().GetByID("trader-idem")
	require.NoError(t, err)
	require.Equal(t, row.RunID+1, newRow.RunID)
	require.Equal(t, store.TraderDesiredRunning, newRow.DesiredState)

	stale, err := tm.StopTrader(env.st, authorityUser, "trader-idem", StopRequest{OperationID: "op-late", ExpectedRunID: row.RunID})
	require.ErrorIs(t, err, store.ErrStaleRunBatch)
	require.NotNil(t, stale)
	assert.Equal(t, store.StopOperationFailed, stale.Status)
	assert.Equal(t, store.StopReasonStaleRunBatch, stale.Reason)
	assert.False(t, stale.IntentWritten)
	assert.False(t, stale.AuthorityRevoked)
	assert.Equal(t, newRow.RunID, stale.RunID)
	current, err := env.st.Trader().GetByID("trader-idem")
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredRunning, current.DesiredState, "the new batch keeps its desire")
	assert.Equal(t, newRow.RunID, current.RunID)
}

// AC-06: when the intent transaction fails, the response facts say so, the
// mark stays on the volume and the instance can no longer write.
func TestStopTraderReturnsPendingWhenTheDBFails(t *testing.T) {
	env := newAuthorityEnv(t)
	tm := newStoppedOnCleanupManager(t)
	row, _ := restoredRunner(t, env, tm, "trader-pending", 58000905)
	instance, err := tm.GetTrader("trader-pending")
	require.NoError(t, err)
	adapter := instance.GetUnderlyingTrader()
	// Fail only the operation UPDATE inside the stop transaction; the trader
	// row and the operation insert still work.
	require.NoError(t, env.st.GormDB().Exec(`CREATE TRIGGER stop_op_update_fail BEFORE UPDATE ON stop_operations
		BEGIN SELECT RAISE(ABORT, 'injected stop failure'); END`).Error)

	op, err := tm.StopTrader(env.st, authorityUser, "trader-pending", StopRequest{OperationID: "op-pending", ExpectedRunID: row.RunID})
	require.ErrorIs(t, err, ErrStopDBUnconfirmed)
	require.NotNil(t, op)
	assert.Equal(t, store.StopOperationPending, op.Status)
	assert.False(t, op.IntentWritten)
	assert.False(t, op.AuthorityRevoked)
	assert.True(t, op.MarkWritten, "the mark stays when the database did not confirm")
	marks, markErr := store.ListStopPending(env.key("58000905"))
	require.NoError(t, markErr)
	require.Len(t, marks, 1)
	assert.Equal(t, "op-pending", marks[0].OperationID)
	assert.Equal(t, row.RunID, marks[0].RunID)

	still, err := env.st.Trader().GetByID("trader-pending")
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredRunning, still.DesiredState, "the intent rolled back")
	grant, err := env.st.AccountExecution().Get(env.key("58000905"))
	require.NoError(t, err)
	assert.NotEqual(t, store.TraderStopReasonManual, grant.RevokedReason,
		"the stop transaction wrote no epoch revoke of its own")

	// The instance is frozen even though the database failed.
	err = adapter.(interface{ CancelProtectiveOrder(string) error }).CancelProtectiveOrder("9")
	assert.ErrorIs(t, err, store.ErrExecutionStale)
}

// AC-07: when neither the mark nor the database can record the stop, the
// result is severe and no fact claims the stop took effect.
func TestStopTraderReturnsSevereWhenMarkAndDBBothFail(t *testing.T) {
	env := newAuthorityEnv(t)
	tm := newStoppedOnCleanupManager(t)
	row, _ := restoredRunner(t, env, tm, "trader-severe", 58000906)
	require.NoError(t, env.st.GormDB().Exec(`CREATE TRIGGER stop_op_insert_fail BEFORE INSERT ON stop_operations
		BEGIN SELECT RAISE(ABORT, 'injected stop failure'); END`).Error)
	require.NoError(t, env.st.GormDB().Exec(`CREATE TRIGGER stop_op_update_fail BEFORE UPDATE ON stop_operations
		BEGIN SELECT RAISE(ABORT, 'injected stop failure'); END`).Error)
	// The mark directory cannot be created: a file occupies its place.
	lockDir, _ := os.LookupEnv("NOFX_EXECUTION_LOCK_DIR")
	require.NotEmpty(t, lockDir)
	require.NoError(t, os.WriteFile(filepath.Join(lockDir, "stop-pending"), []byte("blocked"), 0o600))

	op, err := tm.StopTrader(env.st, authorityUser, "trader-severe", StopRequest{OperationID: "op-severe", ExpectedRunID: row.RunID})
	require.ErrorIs(t, err, ErrStopDBUnconfirmed)
	require.NotNil(t, op)
	assert.Equal(t, store.StopOperationSevere, op.Status)
	assert.False(t, op.IntentWritten)
	assert.False(t, op.AuthorityRevoked)
	assert.False(t, op.MarkWritten)
}

// AC-08: a restart that finds an unconfirmed stop-pending mark for the current
// batch does not restore new risk, even though the row still says running.
func TestRestoreRefusesAnUnconfirmedStopMark(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-mark", 58000907, "gate")
	env.addTrader("trader-mark", ex.ID, true)
	row, err := env.st.Trader().GetByID("trader-mark")
	require.NoError(t, err)
	key := env.key("58000907")
	_, err = store.WriteStopPending(store.StopPendingMark{
		OperationID: "op-unconfirmed", TraderID: "trader-mark", UserID: authorityUser, AccountKey: key, RunID: row.RunID,
	})
	require.NoError(t, err)

	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	assertNotRunning(t, tm, "trader-mark")
	marked, err := env.st.Trader().GetByID("trader-mark")
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredRunning, marked.DesiredState, "the old running desire stays unconfirmed")
	assert.Equal(t, store.TraderRuntimeRestricted, marked.RuntimeStatus)
	assert.Equal(t, RestrictedStopPendingUnconfirmed, marked.Reason)
	grant, err := env.st.AccountExecution().Get(key)
	require.NoError(t, err)
	assert.Nil(t, grant, "no epoch was granted while the mark stood")
	marks, err := store.ListStopPending(key)
	require.NoError(t, err)
	assert.Len(t, marks, 1, "the unconfirmed mark stays for the next check")
	events, err := env.st.AccountExecution().ListAudit(key)
	require.NoError(t, err)
	require.NotEmpty(t, events)
	assert.Equal(t, store.AccountAuditStopPending, events[len(events)-1].Event)

	// The stop intent is confirmed in the database: the next load clears the
	// mark and never restores a stopped trader.
	require.NoError(t, env.st.Trader().MarkStopped(authorityUser, "trader-mark", store.TraderStopReasonManual))
	tm2 := newStoppedOnCleanupManager(t)
	require.NoError(t, tm2.LoadUserTradersFromStore(env.st, authorityUser))
	assertNotRunning(t, tm2, "trader-mark")
	marks, err = store.ListStopPending(key)
	require.NoError(t, err)
	assert.Empty(t, marks, "a confirmed intent clears the mark")

	// A later explicit batch supersedes nothing old: the restore runs again.
	require.NoError(t, env.st.Trader().MarkStarted(authorityUser, "trader-mark"))
	tm3 := newStoppedOnCleanupManager(t)
	require.NoError(t, tm3.LoadUserTradersFromStore(env.st, authorityUser))
	waitAuthorityRunning(t, tm3, "trader-mark")
}

// AC-14: the stop never waits on an exchange read or a model response.
func TestStopTraderDoesNotWaitOnTheExchange(t *testing.T) {
	env := newAuthorityEnv(t)
	tm := newStoppedOnCleanupManager(t)
	row, _ := restoredRunner(t, env, tm, "trader-fast", 58000908)
	// Any positions read now blocks until release; the stop itself must not
	// perform one (the keeper it starts may block on it).
	release, _ := env.fake.HoldPositionsRead("key-trader-fast", 1)
	defer release()

	done := make(chan error, 1)
	var op *store.StopOperation
	go func() {
		var stopErr error
		op, stopErr = tm.StopTrader(env.st, authorityUser, "trader-fast", StopRequest{OperationID: "op-fast", ExpectedRunID: row.RunID})
		done <- stopErr
	}()
	select {
	case stopErr := <-done:
		require.NoError(t, stopErr)
		require.NotNil(t, op)
		assert.Equal(t, store.StopOperationSucceeded, op.Status)
	case <-time.After(2 * time.Second):
		t.Fatal("StopTrader blocked on the exchange")
	}
}

type keeperProbeStub struct {
	types.Trader
	mu    sync.Mutex
	calls int
}

func (s *keeperProbeStub) GetPositions() ([]map[string]interface{}, error) { return nil, nil }
func (s *keeperProbeStub) GetOpenOrders(string) ([]types.OpenOrder, error) { return nil, nil }
func (s *keeperProbeStub) SyncOrdersFromGate(string, string, string, *store.Store) error {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return nil
}

func (s *keeperProbeStub) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// AC-16: disabling a bound model takes the decision instance away and keeps
// the detached instance's protection keeper reconciling.
func TestModelDisableKeepsTheProtectionKeeper(t *testing.T) {
	env := newAuthorityEnv(t)
	tm := newStoppedOnCleanupManager(t)
	restoredRunner(t, env, tm, "trader-model", 58000929)
	stub := &keeperProbeStub{}
	tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) { return stub, nil })
	prev := trader.StopKeeperSyncInterval
	trader.StopKeeperSyncInterval = 5 * time.Millisecond
	t.Cleanup(func() { trader.StopKeeperSyncInterval = prev })

	require.NoError(t, env.st.GormDB().Model(&store.AIModel{}).Where("id = ?", authorityModel).Update("enabled", false).Error)
	require.NoError(t, tm.ReloadTradersUsingModels(env.st, authorityUser, []string{authorityModel}))
	row, err := env.st.Trader().GetByID("trader-model")
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredStopped, row.DesiredState, "the model deny takes the decision authority")
	require.Eventually(t, func() bool { return stub.callCount() >= 1 }, 2*time.Second, 5*time.Millisecond,
		"the detached instance keeps its protection and reconciliation keeper")
}

type keeperCriticalStub struct {
	types.Trader
	mu     sync.Mutex
	calls  int
	closed bool
}

func (s *keeperCriticalStub) GetPositions() ([]map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil
	}
	return []map[string]interface{}{{
		"symbol": "BTC_USDT", "side": "long", "positionAmt": 1.0, "entryPrice": 50000.0, "markPrice": 50100.0,
	}}, nil
}
func (s *keeperCriticalStub) GetOpenOrders(string) ([]types.OpenOrder, error) { return nil, nil }
func (s *keeperCriticalStub) PositionProtection(string, string) (types.PositionProtection, error) {
	return types.PositionProtection{Status: types.ProtectionStatusTPOnly, TakeProfit: 52000}, nil
}
func (s *keeperCriticalStub) UpdateProtection(types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	return types.ProtectionUpdateResult{}, nil
}
func (s *keeperCriticalStub) CloseLong(string, float64) (map[string]interface{}, error) {
	s.mu.Lock()
	s.calls++
	s.closed = true
	s.mu.Unlock()
	return map[string]interface{}{"orderId": "ec-1"}, nil
}
func (s *keeperCriticalStub) CloseShort(string, float64) (map[string]interface{}, error) {
	s.mu.Lock()
	s.calls++
	s.closed = true
	s.mu.Unlock()
	return map[string]interface{}{"orderId": "ec-2"}, nil
}
func (s *keeperCriticalStub) SyncOrdersFromGate(string, string, string, *store.Store) error {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return nil
}
func (s *keeperCriticalStub) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// AC-15/AC-16: detached keepers remain visible in WorkspaceSummary (with
// is_running=false) and are stopped cleanly by StopAll.
func TestDetachedKeeperSurfacedInWorkspaceSummaryAndStoppedByStopAll(t *testing.T) {
	env := newAuthorityEnv(t)
	tm := newStoppedOnCleanupManager(t)
	env.fake.SetPositions("key-trader-dk", []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders("key-trader-dk", []map[string]interface{}{
		{"id": 9101, "status": "open", "order_type": "close-long-position", "trigger": map[string]interface{}{"price": "49000", "rule": 2}, "initial": map[string]interface{}{"contract": "BTC_USDT", "size": 0, "price": "0", "tif": "ioc", "auto_size": "close_long", "reduce_only": true}},
	})
	restoredRunner(t, env, tm, "trader-dk", 58000930)
	// Seed an own open position matching the exchange position so the initial
	// sync keeps it open and the detached keeper monitors it.
	require.NoError(t, env.st.GormDB().Create(&store.TraderPosition{
		TraderID: "trader-dk", ExchangeType: "gate", Symbol: "BTCUSDT", Side: "LONG",
		Quantity: 1, EntryPrice: 50000, Leverage: 3, Status: store.PositionStatusOpen,
		EntryTime: time.Now().UTC().UnixMilli(), CreatedAt: time.Now().UTC().UnixMilli(),
	}).Error)
	stub := &keeperCriticalStub{}
	tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) { return stub, nil })
	prev := trader.StopKeeperSyncInterval
	trader.StopKeeperSyncInterval = 10 * time.Millisecond
	t.Cleanup(func() { trader.StopKeeperSyncInterval = prev })

	require.NoError(t, env.st.GormDB().Model(&store.AIModel{}).Where("id = ?", authorityModel).Update("enabled", false).Error)
	require.NoError(t, tm.ReloadTradersUsingModels(env.st, authorityUser, []string{authorityModel}))
	var summary *WorkspaceSummary
	var found *WorkspaceTraderSummary
	require.Eventually(t, func() bool {
		var err error
		summary, err = BuildWorkspaceSummary(env.st, tm, authorityUser)
		if err != nil {
			return false
		}
		for i := range summary.Traders {
			if summary.Traders[i].TraderID == "trader-dk" && summary.Traders[i].ProtectionAlertLevel != "" {
				found = &summary.Traders[i]
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond)
	require.NotNil(t, found)
	assert.False(t, found.IsRunning, "detached keeper must not claim AI decisions are running")
	assert.Equal(t, "critical", found.ProtectionAlertLevel)
	assert.Contains(t, found.ProtectionAlertMessage, "lost stop loss")
	assert.Equal(t, 1, summary.AlertCount)

	// StopAll must stop the detached keeper goroutine so no further ticks fire.
	tm.StopAll()
	afterStop := stub.count()
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, afterStop, stub.count(), "StopAll must stop detached keepers")
}

// AC-08: an unconfirmed mark written under unverified-<exchangeID> must still
// block restore after identity verification binds the real account key.
func TestRestoreRefusesUnverifiedExchangeStopMark(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-unv", 58000931, "gate")
	env.addTrader("trader-unv", ex.ID, true)
	row, err := env.st.Trader().GetByID("trader-unv")
	require.NoError(t, err)
	_, err = store.WriteStopPending(store.StopPendingMark{
		OperationID: "op-unv-mark", TraderID: "trader-unv", UserID: authorityUser, AccountKey: "unverified-" + ex.ID, RunID: row.RunID,
	})
	require.NoError(t, err)

	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	assertNotRunning(t, tm, "trader-unv")
	marked, err := env.st.Trader().GetByID("trader-unv")
	require.NoError(t, err)
	assert.Equal(t, store.TraderRuntimeRestricted, marked.RuntimeStatus)
	assert.Equal(t, RestrictedStopPendingUnconfirmed, marked.Reason)

	// Once stopped intent is confirmed, reconcile clears the unverified mark.
	require.NoError(t, env.st.Trader().MarkStopped(authorityUser, "trader-unv", store.TraderStopReasonManual))
	tm2 := newStoppedOnCleanupManager(t)
	require.NoError(t, tm2.LoadUserTradersFromStore(env.st, authorityUser))
	marks, err := store.ListStopPending("unverified-" + ex.ID)
	require.NoError(t, err)
	assert.Empty(t, marks, "reconcileStopPendingMarks must clear settled unverified marks")
}

// AC-09: a late stop for an old batch racing with a newer batch between
// reading the trader row and freezing must never freeze or drop the new batch.
func TestStopTraderStaleBatchRaceLeavesNewAuthorityIntact(t *testing.T) {
	env := newAuthorityEnv(t)
	tm := newStoppedOnCleanupManager(t)
	row, auth := restoredRunner(t, env, tm, "trader-race", 58000932)
	t.Cleanup(func() { tm.RemoveTrader("trader-race") })

	// Capture the live authority registered in TraderManager (batch 2 stand-in).
	tm.mu.RLock()
	liveAuth := tm.authorities["trader-race"]
	tm.mu.RUnlock()
	require.NotNil(t, liveAuth)
	require.NotNil(t, auth)
	inst, err := tm.GetTrader("trader-race")
	require.NoError(t, err)
	inst.SetRunBatch(row.RunID + 1)
	require.NoError(t, env.st.GormDB().Exec(`CREATE TRIGGER bump_run_race AFTER INSERT ON stop_operations
		BEGIN UPDATE traders SET run_id = run_id + 1 WHERE id = NEW.trader_id; END`).Error)

	op, stopErr := tm.StopTrader(env.st, authorityUser, "trader-race", StopRequest{
		OperationID: "op-race", ExpectedRunID: row.RunID,
	})
	require.ErrorIs(t, stopErr, store.ErrStaleRunBatch)
	require.NotNil(t, op)
	assert.Equal(t, store.StopOperationFailed, op.Status)
	assert.Equal(t, store.StopReasonStaleRunBatch, op.Reason)
	assert.True(t, liveAuth.Valid(), "stale stop must never freeze the newer batch authority")
	tm.mu.RLock()
	stillRegistered := tm.authorities["trader-race"]
	tm.mu.RUnlock()
	assert.Same(t, liveAuth, stillRegistered, "stale stop must never drop the newer batch authority")
}

type gridStopCancelStub struct {
	types.Trader
	mu        sync.Mutex
	cancelled []string
	orders    map[string]string
}

func (s *gridStopCancelStub) GetPositions() ([]map[string]interface{}, error) { return nil, nil }
func (s *gridStopCancelStub) GetOpenOrders(symbol string) ([]types.OpenOrder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]types.OpenOrder, 0, len(s.orders))
	for id, status := range s.orders {
		if status == "NEW" {
			out = append(out, types.OpenOrder{OrderID: id, Symbol: symbol, Status: "NEW"})
		}
	}
	return out, nil
}
func (s *gridStopCancelStub) PlaceLimitOrder(*types.LimitOrderRequest) (*types.LimitOrderResult, error) {
	return nil, nil
}
func (s *gridStopCancelStub) GetOrderBook(string, int) ([][]float64, [][]float64, error) {
	return nil, nil, nil
}
func (s *gridStopCancelStub) CancelOrder(_, orderID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelled = append(s.cancelled, orderID)
	s.orders[orderID] = "CANCELLED"
	return nil
}
func (s *gridStopCancelStub) GetContractSpec(string) (gateadapter.ContractSpec, error) {
	return gateadapter.ContractSpec{Name: "ETH_USDT", QuantoMultiplier: "1", PriceTick: "0.1"}, nil
}
func (s *gridStopCancelStub) GetGridOrderStatus(symbol, orderID string) (map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return map[string]interface{}{
		"order_id": orderID, "symbol": symbol, "status": s.orders[orderID],
		"quantity": 0.1, "filled": 0.0, "remaining": 0.0,
	}, nil
}
func (s *gridStopCancelStub) SyncOrdersFromGate(string, string, string, *store.Store) error {
	return nil
}

func TestStopTraderGridInvokesCancelGridForStop(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-grid-stop", 58000955, "gate")
	accountKey := env.key("58000955")
	gridCfg := store.GetDefaultStrategyConfig("zh")
	gridCfg.StrategyType = "grid_trading"
	gridCfg.GridConfig = &store.GridStrategyConfig{
		Symbol: "ETHUSDT", GridCount: 4, TotalInvestment: 200, Leverage: 2,
		UpperPrice: 4000, LowerPrice: 3000, Distribution: "arithmetic",
	}
	gridCfg.CoinSource.StaticCoins = []string{"ETHUSDT"}
	gridCfg.Indicators.Klines.PrimaryCount = 20
	gridCfgJSON, err := json.Marshal(gridCfg)
	require.NoError(t, err)
	require.NoError(t, env.st.Strategy().Create(&store.Strategy{
		ID: "strat-grid-stop", UserID: authorityUser, Name: "Grid Stop", Version: 1,
		Config: string(gridCfgJSON),
	}))
	require.NoError(t, env.st.Trader().Create(&store.Trader{
		ID: "trader-grid-stop", UserID: authorityUser, Name: "Grid Stop Trader",
		AIModelID: authorityModel, ExchangeID: ex.ID, StrategyID: "strat-grid-stop",
		InitialBalance: 200, ScanIntervalMinutes: 3, IsRunning: true,
	}))
	snapshot, err := env.st.Strategy().Adopt(authorityUser, "strat-grid-stop")
	require.NoError(t, err)
	require.NoError(t, env.st.Trader().MarkStartedAdopted(authorityUser, "trader-grid-stop",
		store.RunStrategyRef{ID: "strat-grid-stop", Version: snapshot.Version}))
	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	waitAuthorityRunning(t, tm, "trader-grid-stop")
	row, err := env.st.Trader().GetByID("trader-grid-stop")
	require.NoError(t, err)
	instance, err := tm.GetTrader("trader-grid-stop")
	require.NoError(t, err)
	gatedAdapter := instance.GetUnderlyingTrader()

	var activeGridID string
	require.Eventually(t, func() bool {
		activeGridID = instance.GridStopScope().GridID
		return activeGridID != ""
	}, 5*time.Second, 10*time.Millisecond, "grid trader must establish its active grid id")
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, env.st.Grid().SaveGridExecutionRound(&store.GridExecutionRound{
		RoundID: "rnd-stop", AccountKey: accountKey, TraderID: "trader-grid-stop", RunID: row.RunID,
		GridID: activeGridID, Status: store.GridRoundSucceeded, CreatedAt: now, UpdatedAt: now,
	}))
	seed := func(actionID, gridID, orderID string) {
		require.NoError(t, env.st.GormDB().Create(&store.GridExecutionAction{
			ActionID: actionID, OperationID: "op-" + actionID, AccountKey: accountKey,
			TraderID: "trader-grid-stop", RunID: row.RunID, GridID: gridID,
			Symbol: "ETHUSDT", Side: "buy", Price: 3200,
			RequestedQuantity: 0.1, RemainingQuantity: 0.1,
			RiskIncreasing: true, ReduceOnly: false,
			ExchangeOrderID: orderID, Stage: store.GridStageOpen, CreatedAt: now, UpdatedAt: now,
		}).Error)
	}
	seed("gs-own", activeGridID, "ord-live-own")
	seed("gs-foreign", "grid-old", "ord-live-foreign")

	stub := &gridStopCancelStub{orders: map[string]string{"ord-live-own": "NEW", "ord-live-foreign": "NEW"}}
	tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) { return stub, nil })

	op, err := tm.StopTrader(env.st, authorityUser, "trader-grid-stop", StopRequest{
		OperationID: "op-grid-live-stop", ExpectedRunID: row.RunID,
	})
	require.NoError(t, err)
	require.NotNil(t, op)
	assert.Equal(t, store.StopOperationSucceeded, op.Status)
	assert.True(t, op.IntentWritten)
	assert.True(t, op.AuthorityRevoked)

	stub.mu.Lock()
	cancelled := append([]string(nil), stub.cancelled...)
	stub.mu.Unlock()
	assert.Equal(t, []string{"ord-live-own"}, cancelled, "only the active grid's own order is cancelled")

	assert.Contains(t, op.CancelItems, `"order_id":"ord-live-own"`)
	assert.Contains(t, op.CancelItems, `"status":"cancelled"`)
	assert.NotContains(t, op.CancelItems, "ord-live-foreign")

	// Stopped decision instance remains permanently revoked.
	err = gatedAdapter.(interface{ CancelProtectiveOrder(string) error }).CancelProtectiveOrder("123")
	assert.ErrorIs(t, err, store.ErrExecutionStale)
}

func probeFlockHeld(t *testing.T, lockDir, accountKey string) bool {
	t.Helper()
	path := filepath.Join(lockDir, accountKey+".lock")
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		return true
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

func TestDropFrozenAuthorityKeepsFlockWhenMarkNotWrittenOrRunning(t *testing.T) {
	env := newAuthorityEnv(t)
	tm := newStoppedOnCleanupManager(t)
	row, auth := restoredRunner(t, env, tm, "trader-h4-drop", 58000981)
	key := env.key("58000981")
	lockDir := os.Getenv("NOFX_EXECUTION_LOCK_DIR")
	require.True(t, probeFlockHeld(t, lockDir, key))

	// Force StopTx to fail and stop-pending mark write to fail (markWritten=false).
	require.NoError(t, env.st.GormDB().Exec(`CREATE TRIGGER stop_h4_fail BEFORE UPDATE ON stop_operations
		BEGIN SELECT RAISE(ABORT, 'injected stop failure'); END`).Error)
	require.NoError(t, os.WriteFile(filepath.Join(lockDir, "stop-pending"), []byte("blocked"), 0o600))

	op, err := tm.StopTrader(env.st, authorityUser, "trader-h4-drop", StopRequest{
		OperationID: "op-h4-drop", ExpectedRunID: row.RunID,
	})
	require.ErrorIs(t, err, ErrStopDBUnconfirmed)
	require.False(t, op.MarkWritten)
	assert.True(t, probeFlockHeld(t, lockDir, key), "flock must stay held while markWritten=false or trader is still running")

	require.NoError(t, tm.RevokeAuthority(auth, "trader-h4-drop", "run_exited"))
	assert.False(t, probeFlockHeld(t, lockDir, key), "flock releases once RevokeAuthority runs")
}

func TestAcquireAndStartHandoverSetAccountKeyStopKeeperAndRollbackOnRecordOwnerFail(t *testing.T) {
	t.Run("AcquireExecution sets AccountKey and stops prior keeper", func(t *testing.T) {
		env := newAuthorityEnv(t)
		ex := env.addExchange("key-b1-acq", 58000982, "gate")
		key := env.key("58000982")
		require.NoError(t, env.st.Exchange().SetAccountKey(authorityUser, ex.ID, key, time.Now()))
		env.addTrader("trader-old", ex.ID, false)
		env.addTrader("trader-new", ex.ID, false)
		tm := newStoppedOnCleanupManager(t)
		tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) {
			return &gridStopCancelStub{}, nil
		})
		require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
		tm.StartStopKeeper(env.st, authorityUser, "trader-old")
		tm.mu.RLock()
		_, keeperBefore := tm.keepers["trader-old"]
		tm.mu.RUnlock()
		require.True(t, keeperBefore)

		cfgNew, err := env.st.Trader().GetByID("trader-new")
		require.NoError(t, err)
		atNew, err := tm.GetTrader("trader-new")
		require.NoError(t, err)
		auth, err := tm.AcquireExecution(context.Background(), env.st, cfgNew, atNew)
		require.NoError(t, err)
		t.Cleanup(func() { _ = tm.RevokeAuthority(auth, "trader-new", "test_done") })

		assert.Equal(t, key, atNew.AccountKey(), "AcquireExecution must set AutoTrader.accountKey")
		tm.mu.RLock()
		_, keeperAfter := tm.keepers["trader-old"]
		tm.mu.RUnlock()
		assert.False(t, keeperAfter, "AcquireExecution must stop prior trader's keeper for the same accountKey")
	})

	t.Run("StartHandover sets AccountKey, stops prior keeper, and rolls back on recordOwner failure", func(t *testing.T) {
		env := newAuthorityEnv(t)
		volDir := t.TempDir()
		require.NoError(t, accountlock.InitVolume(volDir, "vol-h7-ho", "main"))
		t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
		t.Setenv("NOFX_DEPLOYMENT_ID", "main")
		ex := env.addExchange("key-h7-ho", 58000983, "gate")
		key := env.key("58000983")
		require.NoError(t, env.st.Exchange().SetAccountKey(authorityUser, ex.ID, key, time.Now()))
		env.addTrader("trader-ho-old", ex.ID, false)
		env.addTrader("trader-ho-new", ex.ID, false)
		tm := newStoppedOnCleanupManager(t)
		tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) {
			return &gridStopCancelStub{}, nil
		})
		require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
		tm.StartStopKeeper(env.st, authorityUser, "trader-ho-old")

		cfgNew, err := env.st.Trader().GetByID("trader-ho-new")
		require.NoError(t, err)
		atNew, err := tm.PrepareAdoptedTrader(env.st, authorityUser, "trader-ho-new")
		require.NoError(t, err)
		require.NotNil(t, atNew)

		// First fail recordOwner inside the commit transaction.
		prevHook := beforeRecordOwner
		beforeRecordOwner = func(string) error { return errors.New("injected recordOwner failure") }
		t.Cleanup(func() { beforeRecordOwner = prevHook })

		_, err = tm.StartHandover(context.Background(), env.st, cfgNew, atNew, func(tx *gorm.DB, accountKey string, _ int) error {
			return store.NewTraderStore(tx).MarkStartedAdopted(authorityUser, cfgNew.ID, atNew.AdoptedStrategy())
		})
		require.Error(t, err)
		row, err := env.st.Trader().GetByID("trader-ho-new")
		require.NoError(t, err)
		assert.Equal(t, store.TraderDesiredStopped, row.DesiredState, "StartHandover must roll back desired_state when recordOwner fails")
		grant, err := env.st.AccountExecution().Get(key)
		require.NoError(t, err)
		assert.Nil(t, grant, "StartHandover must roll back grant when recordOwner fails")

		// Restore recordOwner and verify success sets AccountKey and stops prior keeper.
		beforeRecordOwner = prevHook
		auth, err := tm.StartHandover(context.Background(), env.st, cfgNew, atNew, func(tx *gorm.DB, accountKey string, _ int) error {
			return store.NewTraderStore(tx).MarkStartedAdopted(authorityUser, cfgNew.ID, atNew.AdoptedStrategy())
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = tm.RevokeAuthority(auth, "trader-ho-new", "test_done") })
		assert.Equal(t, key, atNew.AccountKey(), "StartHandover must set AutoTrader.accountKey")
		tm.mu.RLock()
		_, keeperAfter := tm.keepers["trader-ho-old"]
		tm.mu.RUnlock()
		assert.False(t, keeperAfter, "StartHandover must stop prior trader's keeper for the same accountKey")
	})
}

func TestRevokeAuthoritySerializedWithAcquireExecution(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-h4-race", 58000984, "gate")
	key := env.key("58000984")
	lockDir := os.Getenv("NOFX_EXECUTION_LOCK_DIR")
	env.addTrader("trader-r1", ex.ID, false)
	env.addTrader("trader-r2", ex.ID, false)
	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	cfg1, _ := env.st.Trader().GetByID("trader-r1")
	cfg2, _ := env.st.Trader().GetByID("trader-r2")
	at1, _ := tm.GetTrader("trader-r1")
	at2, _ := tm.GetTrader("trader-r2")

	for i := 0; i < 20; i++ {
		auth1, err := tm.AcquireExecution(context.Background(), env.st, cfg1, at1)
		require.NoError(t, err)
		var wg sync.WaitGroup
		wg.Add(2)
		var auth2 *store.ExecutionAuthority
		var err2 error
		go func() {
			defer wg.Done()
			_ = tm.RevokeAuthority(auth1, "trader-r1", "exit")
		}()
		go func() {
			defer wg.Done()
			auth2, err2 = tm.AcquireExecution(context.Background(), env.st, cfg2, at2)
		}()
		wg.Wait()
		if err2 == nil {
			assert.True(t, probeFlockHeld(t, lockDir, key), "winning trader must still hold kernel flock (iter %d)", i)
			require.NoError(t, tm.RevokeAuthority(auth2, "trader-r2", "cleanup"))
		}
	}
}
