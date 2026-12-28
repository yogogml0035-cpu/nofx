package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const stopTestUser = "user-stop"

func newStopStore(t *testing.T) *Store {
	t.Helper()
	st, err := New(filepath.Join(t.TempDir(), "stop.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// seedStopTrader writes a trader that wants to run in batch runID and a
// granted account row held by it, the state an explicit stop acts on.
func seedStopTrader(t *testing.T, st *Store, id string, runID int64, granted bool) *Trader {
	t.Helper()
	row := &Trader{
		ID: id, UserID: stopTestUser, Name: id, AIModelID: "model-x", ExchangeID: "ex-" + id,
		StrategyID: "strategy-x", DesiredState: TraderDesiredRunning, RuntimeStatus: TraderRuntimeRunning, RunID: runID,
	}
	require.NoError(t, st.Trader().Create(row))
	if granted {
		_, err := st.AccountExecution().Grant("acct-"+id, stopTestUser, id, false, time.Now().UTC(), 0)
		require.NoError(t, err)
	}
	return row
}

func stopTraderRow(t *testing.T, st *Store, id string) *Trader {
	t.Helper()
	row, err := st.Trader().GetByID(id)
	require.NoError(t, err)
	require.NotNil(t, row)
	return row
}

// AC-05/AC-17: a fresh process creates the stop operation and account segment
// storage through the registered migration, and a second run is a no-op.
func TestStopPersistenceMigrationCreatesTables(t *testing.T) {
	st := newStopStore(t)
	require.True(t, st.GormDB().Migrator().HasTable(&StopOperation{}), "missing stop_operations")
	require.True(t, st.GormDB().Migrator().HasTable(&TraderAccountSegment{}), "missing trader_account_segments")
	var applied int64
	require.NoError(t, st.GormDB().Table("schema_migrations").
		Where("id = ?", stopPersistenceMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied)
	require.NoError(t, st.RunMigrations())
	require.NoError(t, st.GormDB().Table("schema_migrations").
		Where("id = ?", stopPersistenceMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied, "the migration does not run twice")
}

// AC-05: every operation id has one row; a repeated create returns the stored
// one, and an update keeps the observable facts.
func TestStopOperationIsKeyedByOperationID(t *testing.T) {
	st := newStopStore(t)
	ops := st.StopOperation()
	first, created, err := ops.GetOrCreate(&StopOperation{ID: "op-1", UserID: stopTestUser, TraderID: "trader-a", Status: StopOperationPending})
	require.NoError(t, err)
	assert.True(t, created)
	require.Equal(t, "trader-a", first.TraderID)
	again, created, err := ops.GetOrCreate(&StopOperation{ID: "op-1", UserID: "someone-else", TraderID: "trader-b", Status: StopOperationPending})
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, stopTestUser, again.UserID, "the stored operation wins")

	again.Status, again.IntentWritten, again.AuthorityRevoked = StopOperationSucceeded, true, true
	require.NoError(t, ops.Update(again))
	read, err := ops.Get("op-1")
	require.NoError(t, err)
	assert.Equal(t, StopOperationSucceeded, read.Status)
	assert.True(t, read.IntentWritten)
	assert.True(t, read.AuthorityRevoked)

	_, err = ops.Get("missing")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

// AC-06: the stop intent, the account epoch and the operation's final status
// are one commit. Every fact the response reports is read back from the rows.
func TestStopTxCommitsIntentEpochAndOperationTogether(t *testing.T) {
	st := newStopStore(t)
	seedStopTrader(t, st, "trader-a", 2, true)
	ops := st.StopOperation()
	op := &StopOperation{ID: "op-stop", UserID: stopTestUser, TraderID: "trader-a", RunID: 2, Status: StopOperationPending}
	_, _, err := ops.GetOrCreate(op)
	require.NoError(t, err)

	outcome, err := st.Trader().StopTx(stopTestUser, "trader-a", 2, TraderStopReasonManual, op)
	require.NoError(t, err)
	assert.True(t, outcome.IntentWritten)
	assert.True(t, outcome.AuthorityRevoked)
	assert.False(t, outcome.AlreadyStopped)

	row := stopTraderRow(t, st, "trader-a")
	assert.Equal(t, TraderDesiredStopped, row.DesiredState)
	assert.Equal(t, TraderRuntimeStopped, row.RuntimeStatus)
	assert.Equal(t, TraderStopReasonManual, row.Reason)
	assert.Equal(t, int64(2), row.RunID, "a stop closes the batch and issues no new one")
	grant, err := st.AccountExecution().Get("acct-trader-a")
	require.NoError(t, err)
	assert.Equal(t, AccountExecutionRevoked, grant.Status)
	assert.Equal(t, TraderStopReasonManual, grant.RevokedReason)
	events, err := st.AccountExecution().ListAudit("acct-trader-a")
	require.NoError(t, err)
	require.NotEmpty(t, events)
	assert.Equal(t, AccountAuditRevoked, events[len(events)-1].Event)

	read, err := ops.Get("op-stop")
	require.NoError(t, err)
	assert.Equal(t, StopOperationSucceeded, read.Status)
	assert.True(t, read.IntentWritten)
	assert.True(t, read.AuthorityRevoked)
	assert.Equal(t, "acct-trader-a", read.AccountKey)
}

// AC-06: a stop whose operation row cannot be recorded rolls the intent and
// the epoch back with it, so nothing is half-stopped.
func TestStopTxRollsBackWhenTheOperationIsMissing(t *testing.T) {
	st := newStopStore(t)
	seedStopTrader(t, st, "trader-b", 3, true)

	_, err := st.Trader().StopTx(stopTestUser, "trader-b", 3, TraderStopReasonManual,
		&StopOperation{ID: "never-created", UserID: stopTestUser, TraderID: "trader-b"})
	require.ErrorIs(t, err, ErrStopOperationMissing)
	row := stopTraderRow(t, st, "trader-b")
	assert.Equal(t, TraderDesiredRunning, row.DesiredState, "the intent rolled back")
	grant, err := st.AccountExecution().Get("acct-trader-b")
	require.NoError(t, err)
	assert.Equal(t, AccountExecutionGranted, grant.Status, "the epoch rolled back")
}

// AC-09: a stop that names the previous batch is refused and changes nothing.
func TestStopTxRefusesAStaleBatch(t *testing.T) {
	st := newStopStore(t)
	seedStopTrader(t, st, "trader-c", 4, true)

	_, err := st.Trader().StopTx(stopTestUser, "trader-c", 3, TraderStopReasonManual,
		&StopOperation{ID: "op-stale", UserID: stopTestUser, TraderID: "trader-c"})
	require.ErrorIs(t, err, ErrStaleRunBatch)
	row := stopTraderRow(t, st, "trader-c")
	assert.Equal(t, TraderDesiredRunning, row.DesiredState)
	assert.Equal(t, int64(4), row.RunID)
	grant, err := st.AccountExecution().Get("acct-trader-c")
	require.NoError(t, err)
	assert.Equal(t, AccountExecutionGranted, grant.Status)
}

// AC-09: a stop of an already stopped trader is a confirmed no-op: the intent
// exists, nothing was revoked, and the operation is still a result.
func TestStopTxOnAnAlreadyStoppedTraderConfirmsTheIntent(t *testing.T) {
	st := newStopStore(t)
	seedStopTrader(t, st, "trader-d", 5, false)
	require.NoError(t, st.Trader().MarkStopped(stopTestUser, "trader-d", TraderStopReasonManual))
	ops := st.StopOperation()
	op := &StopOperation{ID: "op-again", UserID: stopTestUser, TraderID: "trader-d", Status: StopOperationPending}
	_, _, err := ops.GetOrCreate(op)
	require.NoError(t, err)

	outcome, err := st.Trader().StopTx(stopTestUser, "trader-d", 5, TraderStopReasonManual, op)
	require.NoError(t, err)
	assert.True(t, outcome.IntentWritten)
	assert.True(t, outcome.AlreadyStopped)
	assert.False(t, outcome.AuthorityRevoked)
	read, err := ops.Get("op-again")
	require.NoError(t, err)
	assert.Equal(t, StopOperationSucceeded, read.Status)
	assert.Equal(t, StopReasonAlreadyStopped, read.Reason)
}

// AC-10: another user's stop is a no-op that reads as not found.
func TestStopTxForAnotherUserChangesNothing(t *testing.T) {
	st := newStopStore(t)
	seedStopTrader(t, st, "trader-e", 6, true)
	_, err := st.Trader().StopTx("someone-else", "trader-e", 6, TraderStopReasonManual,
		&StopOperation{ID: "op-other", UserID: "someone-else", TraderID: "trader-e"})
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	assert.Equal(t, TraderDesiredRunning, stopTraderRow(t, st, "trader-e").DesiredState)
}

// AC-10/AC-12: the delete proves ownership before it touches any snapshot, so
// another user's trader keeps its row, its history and its grant.
func TestDeleteTxChecksOwnershipBeforeSnapshots(t *testing.T) {
	st := newStopStore(t)
	seedStopTrader(t, st, "trader-f", 0, true)
	require.NoError(t, st.Trader().MarkStopped(stopTestUser, "trader-f", TraderStopReasonManual))
	require.NoError(t, st.GormDB().Create(&EquitySnapshot{TraderID: "trader-f", Timestamp: time.Now(), TotalEquity: 5}).Error)

	report, err := st.Trader().DeleteTx("someone-else", "trader-f", 0)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	assert.Equal(t, ResponsibilityReport{}, report)
	var snapshots int64
	require.NoError(t, st.GormDB().Model(&EquitySnapshot{}).Where("trader_id = ?", "trader-f").Count(&snapshots).Error)
	assert.Equal(t, int64(1), snapshots, "another user's call deleted no history")
	_, err = st.Trader().GetByID("trader-f")
	require.NoError(t, err)

	_, err = st.Trader().DeleteTx(stopTestUser, "trader-f", 0)
	require.NoError(t, err)
	_, err = st.Trader().GetByID("trader-f")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.NoError(t, st.GormDB().Model(&EquitySnapshot{}).Where("trader_id = ?", "trader-f").Count(&snapshots).Error)
	assert.Zero(t, snapshots)
}

// AC-11: a trader that still holds responsibilities cannot be deleted; the
// report names what blocks and nothing is removed.
func TestDeleteTxRefusesWhileResponsibilitiesRemain(t *testing.T) {
	st := newStopStore(t)
	seedStopTrader(t, st, "trader-g", 0, false)
	require.NoError(t, st.Trader().MarkStopped(stopTestUser, "trader-g", TraderStopReasonManual))
	lifecycle, err := st.PositionManagement().ObservePosition("acct-g", "BTC_USDT", "long", 1, 50000, 50100, 1, LifecycleOriginSelf, 0, 1)
	require.NoError(t, err)
	require.NoError(t, st.GormDB().Model(&PositionLifecycle{}).Where("id = ?", lifecycle.ID).
		Update("manager_trader_id", "trader-g").Error)
	ops := st.StopOperation()
	_, _, err = ops.GetOrCreate(&StopOperation{ID: "op-pending", UserID: stopTestUser, TraderID: "trader-g", Status: StopOperationPending})
	require.NoError(t, err)

	report, err := st.Trader().DeleteTx(stopTestUser, "trader-g", 2)
	require.ErrorIs(t, err, ErrResponsibilityPending)
	assert.Equal(t, int64(1), report.OpenLifecycles)
	assert.Zero(t, report.OpenPeriods, "the lifecycle has no open period")
	assert.Equal(t, int64(1), report.PendingStops)
	assert.Equal(t, int64(2), report.StopPendingMarks, "the account's stop-pending marks count")
	assert.True(t, report.Blocking())
	assert.Contains(t, report.Reasons(), "open position lifecycles")
	_, err = st.Trader().GetByID("trader-g")
	require.NoError(t, err, "the trader stays")
}

// AC-13: an account change is recorded as one segment per trader, so the old
// and the new account history are told apart and the balance difference is
// never counted as profit.
func TestRecordAccountSegment(t *testing.T) {
	st := newStopStore(t)
	seedStopTrader(t, st, "trader-h", 0, false)
	require.NoError(t, st.Trader().RecordAccountSegment(&TraderAccountSegment{
		TraderID: "trader-h", UserID: stopTestUser, FromAccountKey: "acct-old", ToAccountKey: "acct-new",
		FromExchangeID: "ex-old", ToExchangeID: "ex-new", InitialBalanceReset: true,
	}))
	require.NoError(t, st.Trader().RecordAccountSegment(&TraderAccountSegment{
		TraderID: "trader-h", UserID: stopTestUser, FromAccountKey: "acct-new", ToAccountKey: "acct-third",
	}))
	segments, err := st.Trader().ListAccountSegments(stopTestUser, "trader-h")
	require.NoError(t, err)
	require.Len(t, segments, 2)
	assert.Equal(t, "acct-old", segments[0].FromAccountKey)
	assert.Equal(t, "acct-new", segments[0].ToAccountKey)
	assert.True(t, segments[0].InitialBalanceReset)
	assert.Equal(t, "acct-third", segments[1].ToAccountKey)
	assert.False(t, segments[1].InitialBalanceReset)
}

func TestStopTxMultiAccountAuditsRevokedAccountWhenOldKeySortsFirst(t *testing.T) {
	st := newStopStore(t)
	row := &Trader{
		ID: "trader-multi", UserID: stopTestUser, Name: "multi", AIModelID: "model-x", ExchangeID: "ex-b",
		StrategyID: "strategy-x", DesiredState: TraderDesiredRunning, RuntimeStatus: TraderRuntimeRunning, RunID: 2,
	}
	require.NoError(t, st.Trader().Create(row))
	// Seed a previously revoked grant whose key sorts before the live grant.
	_, err := st.AccountExecution().Grant("acct-aaa", stopTestUser, "trader-multi", false, time.Now().UTC(), 0)
	require.NoError(t, err)
	require.NoError(t, st.AccountExecution().Revoke("acct-aaa", "trader-multi", 1, TraderStopReasonManual))
	_, err = st.AccountExecution().Grant("acct-zzz", stopTestUser, "trader-multi", false, time.Now().UTC(), 0)
	require.NoError(t, err)

	op, _, err := st.StopOperation().GetOrCreate(&StopOperation{
		ID: "op-zzz", UserID: stopTestUser, TraderID: "trader-multi", Status: StopOperationPending,
	})
	require.NoError(t, err)
	outcome, err := st.Trader().StopTx(stopTestUser, "trader-multi", 2, TraderStopReasonManual, op)
	require.NoError(t, err)
	assert.True(t, outcome.AuthorityRevoked)
	assert.Equal(t, "acct-zzz", outcome.AccountKey)

	readOp, err := st.StopOperation().Get("op-zzz")
	require.NoError(t, err)
	assert.Equal(t, "acct-zzz", readOp.AccountKey)
	auditsA, err := st.AccountExecution().ListAudit("acct-aaa")
	require.NoError(t, err)
	auditsZ, err := st.AccountExecution().ListAudit("acct-zzz")
	require.NoError(t, err)
	assert.Len(t, auditsA, 2, "old revoked account must not receive the new revoke audit")
	assert.Len(t, auditsZ, 2, "live revoked account must receive the revoke audit")
}

func TestUpdateWithSegmentGuardsDesiredRunningAndResetsBalanceAtomically(t *testing.T) {
	st := newStopStore(t)
	row := &Trader{
		ID: "trader-upd", UserID: stopTestUser, Name: "upd", AIModelID: "model-x", ExchangeID: "ex-old",
		StrategyID: "strategy-x", InitialBalance: 1000, DesiredState: TraderDesiredRunning, RuntimeStatus: TraderRuntimeRestricted, RunID: 1,
	}
	require.NoError(t, st.Trader().Create(row))
	row.ExchangeID = "ex-new"
	err := st.Trader().UpdateWithSegment(row, &TraderAccountSegment{
		UserID: stopTestUser, TraderID: "trader-upd", FromExchangeID: "ex-old", ToExchangeID: "ex-new", InitialBalanceReset: true,
	})
	assert.ErrorIs(t, err, ErrTraderRunning, "desired_state=running with runtime_status=restricted must refuse rebind")

	require.NoError(t, st.Trader().MarkStopped(stopTestUser, "trader-upd", TraderStopReasonManual))
	row.InitialBalance = 0
	require.NoError(t, st.Trader().UpdateWithSegment(row, &TraderAccountSegment{
		UserID: stopTestUser, TraderID: "trader-upd", FromExchangeID: "ex-old", ToExchangeID: "ex-new", InitialBalanceReset: true,
	}))
	after := stopTraderRow(t, st, "trader-upd")
	assert.Equal(t, "ex-new", after.ExchangeID)
	assert.Zero(t, after.InitialBalance, "UpdateWithSegment must reset initial_balance atomically")
}

func TestDeleteTxRefusesDesiredRunningWithoutDeletingSnapshots(t *testing.T) {
	st := newStopStore(t)
	seedStopTrader(t, st, "trader-run-del", 1, false)
	require.NoError(t, st.GormDB().Create(&EquitySnapshot{TraderID: "trader-run-del", Timestamp: time.Now(), TotalEquity: 12}).Error)

	report, err := st.Trader().DeleteTx(stopTestUser, "trader-run-del", 0)
	require.ErrorIs(t, err, ErrResponsibilityPending)
	assert.Contains(t, report.Reasons(), "active run")
	var snapshots int64
	require.NoError(t, st.GormDB().Model(&EquitySnapshot{}).Where("trader_id = ?", "trader-run-del").Count(&snapshots).Error)
	assert.Equal(t, int64(1), snapshots)
	_, err = st.Trader().GetByID("trader-run-del")
	require.NoError(t, err)
}
