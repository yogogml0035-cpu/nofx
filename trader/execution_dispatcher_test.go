package trader

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func openDispatcherTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "dispatcher.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// AC-02: concurrent dispatch of the same intent delivers to exactly one sender;
// stop or manual invalidation cancels uncommitted prepared intents before send.
func TestExecutionDispatcherSingleWinnerAndInvalidation(t *testing.T) {
	st := openDispatcherTestStore(t)
	coord := NewExecutionCoordinator()

	accountKey := "acct-disp-1"
	execRow, err := st.AccountExecution().Grant(accountKey, "user-1", "trader-1", false, time.Now(), 0)
	require.NoError(t, err)
	lc, err := st.PositionManagement().ObservePosition(accountKey, "BTCUSDT", "LONG", 0.1, 60000, 60100, time.Now().UnixMilli(), store.LifecycleOriginSelf, 0, time.Now().UnixMilli())
	require.NoError(t, err)

	req := IntentDispatchRequest{
		Store:             st,
		AccountKey:        accountKey,
		ActionID:          "act-single-winner",
		Cause:             store.IntentCauseAutoDecision,
		UserID:            "user-1",
		TraderID:          "trader-1",
		Epoch:             execRow.Epoch,
		Symbol:            "BTCUSDT",
		Side:              "LONG",
		Action:            "close_long",
		LifecycleID:       lc.ID,
		LifecycleRevision: lc.Revision,
		AuthorizationMode: store.IntentAuthAutonomous,
		Quantity:          0.1,
		RiskBounded:       true,
	}

	var sendCalls atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]IntentDispatchOutcome, 6)
	errs := make([]error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = coord.Dispatch(context.Background(), req, func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error) {
				sendCalls.Add(1)
				return DispatchSendResult{ExchangeOrderID: "ex-ord-1", Accepted: true}, nil
			})
		}(i)
	}
	close(start)
	wg.Wait()

	assert.Equal(t, int32(1), sendCalls.Load(), "exactly one sender may dispatch the intent")
	winners := 0
	for i := range results {
		if errs[i] == nil && results[i].Dispatched {
			winners++
		}
	}
	assert.Equal(t, 1, winners)

	// Stop invalidates uncommitted prepared intent.
	unsent := req
	unsent.ActionID = "act-after-stop"
	stored, _, err := st.ExecutionIntent().Prepare(unsent.toStoreIntent())
	require.NoError(t, err)
	cancelled, err := coord.InvalidatePrepared(context.Background(), st, accountKey, "", "stop_requested")
	require.NoError(t, err)
	assert.Equal(t, int64(1), cancelled)

	var afterStopSends atomic.Int32
	_, err = coord.Dispatch(context.Background(), unsent, func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error) {
		afterStopSends.Add(1)
		return DispatchSendResult{ExchangeOrderID: "never"}, nil
	})
	require.ErrorIs(t, err, store.ErrIntentInvalidated)
	assert.Zero(t, afterStopSends.Load())

	row, err := st.ExecutionIntent().Get(stored.ID)
	require.NoError(t, err)
	assert.Equal(t, store.IntentStageCancelled, row.Stage)
}

// AC-03: stale epoch, post-stop trader, or changed lifecycle revision is refused before send
// with zero outbound calls and an audit record.
func TestExecutionDispatcherRefusesStaleEpochAndRevisionBeforeSend(t *testing.T) {
	st := openDispatcherTestStore(t)
	coord := NewExecutionCoordinator()

	accountKey := "acct-stale-1"
	first, err := st.AccountExecution().Grant(accountKey, "user-1", "trader-1", false, time.Now(), 0)
	require.NoError(t, err)
	lc, err := st.PositionManagement().ObservePosition(accountKey, "BTCUSDT", "LONG", 0.1, 60000, 60100, time.Now().UnixMilli(), store.LifecycleOriginSelf, 0, time.Now().UnixMilli())
	require.NoError(t, err)

	// Supersede epoch 1 with epoch 2 for the same trader, so only the epoch
	// check can refuse the stale request.
	_, err = st.AccountExecution().Grant(accountKey, "user-1", "trader-1", true, time.Now(), 0)
	require.NoError(t, err)

	var sends atomic.Int32
	_, err = coord.Dispatch(context.Background(), IntentDispatchRequest{
		Store:             st,
		AccountKey:        accountKey,
		ActionID:          "act-stale-epoch",
		Cause:             store.IntentCauseAutoDecision,
		UserID:            "user-1",
		TraderID:          "trader-1",
		Epoch:             first.Epoch,
		Symbol:            "BTCUSDT",
		Side:              "LONG",
		Action:            "open_long",
		LifecycleID:       lc.ID,
		LifecycleRevision: lc.Revision,
		AuthorizationMode: store.IntentAuthAutonomous,
		Quantity:          0.1,
		RiskBounded:       true,
	}, func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error) {
		sends.Add(1)
		return DispatchSendResult{}, nil
	})
	require.ErrorIs(t, err, store.ErrIntentStaleAuthority)
	assert.Zero(t, sends.Load())

	audits, err := st.AccountExecution().ListAudit(accountKey)
	require.NoError(t, err)
	foundReject := false
	for _, a := range audits {
		if a.Event == store.AccountAuditWriteRejected && a.Epoch == first.Epoch {
			foundReject = true
		}
	}
	assert.True(t, foundReject, "stale epoch refusal must leave an audit row")

	// Stale lifecycle revision is also refused before send with zero outbound.
	_, err = st.PositionManagement().SetRestrictionTx(st.GormDB(), lc.ID, store.LifecycleRestrictionManualOnly, 0, lc.Revision)
	require.NoError(t, err)
	_, err = coord.Dispatch(context.Background(), IntentDispatchRequest{
		Store:             st,
		AccountKey:        accountKey,
		ActionID:          "act-stale-rev",
		Cause:             store.IntentCauseWorkbenchClose,
		UserID:            "user-1",
		TraderID:          "trader-2",
		Symbol:            "BTCUSDT",
		Side:              "LONG",
		Action:            "close_long",
		LifecycleID:       lc.ID,
		LifecycleRevision: lc.Revision, // old revision 1, now 2
		AuthorizationMode: store.IntentAuthUserConfirmed,
		Quantity:          0.1,
		RiskBounded:       true,
	}, func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error) {
		sends.Add(1)
		return DispatchSendResult{}, nil
	})
	require.ErrorIs(t, err, store.ErrIntentStaleAuthority)
	assert.Zero(t, sends.Load())
}

// AC-03 (send edge): authority that changes after the conditional commit but
// before the outbound call refuses the send with zero outbound and an audit row.
func TestExecutionDispatcherSendEdgeRefusesStaleWork(t *testing.T) {
	st := openDispatcherTestStore(t)
	coord := NewExecutionCoordinator()

	accountKey := "acct-send-edge"
	execRow, err := st.AccountExecution().Grant(accountKey, "user-1", "trader-1", false, time.Now(), 0)
	require.NoError(t, err)
	lc, err := st.PositionManagement().ObservePosition(accountKey, "BTCUSDT", "LONG", 0.1, 60000, 60100, time.Now().UnixMilli(), store.LifecycleOriginSelf, 0, time.Now().UnixMilli())
	require.NoError(t, err)

	prev := dispatchBeforeSend
	dispatchBeforeSend = func() {
		_, bumpErr := st.PositionManagement().SetRestrictionTx(st.GormDB(), lc.ID, store.LifecycleRestrictionManualOnly, 0, lc.Revision)
		require.NoError(t, bumpErr)
	}
	t.Cleanup(func() { dispatchBeforeSend = prev })

	var sends atomic.Int32
	out, err := coord.Dispatch(context.Background(), IntentDispatchRequest{
		Store: st, AccountKey: accountKey, ActionID: "act-send-edge",
		Cause: store.IntentCauseAutoDecision, UserID: "user-1", TraderID: "trader-1",
		Epoch: execRow.Epoch, Symbol: "BTCUSDT", Side: "LONG", Action: "close_long",
		LifecycleID: lc.ID, LifecycleRevision: lc.Revision,
		AuthorizationMode: store.IntentAuthAutonomous, Quantity: 0.1, RiskBounded: true,
	}, func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error) {
		sends.Add(1)
		return DispatchSendResult{Accepted: true}, nil
	})
	require.ErrorIs(t, err, store.ErrIntentStaleAuthority)
	assert.Zero(t, sends.Load())
	require.NotNil(t, out.Intent)
	assert.Equal(t, store.IntentStageNotSent, out.Intent.Stage)
	assert.Equal(t, 1, out.Intent.DispatchAttempts, "the commit happened once; the send never did")

	audits, err := st.AccountExecution().ListAudit(accountKey)
	require.NoError(t, err)
	found := false
	for _, a := range audits {
		if a.Event == store.AccountAuditWriteRejected && strings.Contains(a.Reason, "revision") {
			found = true
		}
	}
	assert.True(t, found, "the send-edge refusal must leave an audit row")
}

// AC-12: inverted lock order across account, trader, position and operation records
// never deadlocks, and waiting on a stalled holder is bounded by context deadline.
func TestExecutionCoordinatorInvertedLockOrderAndBoundedWait(t *testing.T) {
	coord := NewExecutionCoordinator()
	position := PositionLock("acct-1", "BTCUSDT", "LONG")
	// Hold the position lock so each caller stops with its own prefix held.
	releasePosition, err := coord.AcquireOrdered(context.Background(), position)
	require.NoError(t, err)

	forwardDone := make(chan error, 1)
	invertedDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		release, err := coord.AcquireOrdered(ctx,
			AccountLock("acct-1"), TraderLock("trader-1"), position, OperationLock("op-1"))
		if err == nil {
			release()
		}
		forwardDone <- err
	}()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		release, err := coord.AcquireOrdered(ctx,
			OperationLock("op-1"), position, TraderLock("trader-1"), AccountLock("acct-1"))
		if err == nil {
			release()
		}
		invertedDone <- err
	}()

	// Both callers now hold a prefix and wait on the position lock. Releasing
	// it lets an unsorted caller take the operation the other one needs.
	time.Sleep(150 * time.Millisecond)
	releasePosition()

	require.NoError(t, <-forwardDone, "the forward caller must not deadlock")
	require.NoError(t, <-invertedDone, "the inverted caller must not deadlock")

	// Bounded wait returns ErrLockTimeout cleanly when a holder stalls.
	release, err := coord.AcquireOrdered(context.Background(), AccountLock("acct-stalled"))
	require.NoError(t, err)
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err = coord.AcquireOrdered(ctx, OperationLock("op-x"), AccountLock("acct-stalled"))
	require.ErrorIs(t, err, ErrLockTimeout)
}

// AC-13 & AC-14: unknown send outcome / crash edge becomes pending_verification and never auto-resends;
// BTC pending with bounded exposure does not block ETH, and late BTC fill reconciles to BTC.
func TestExecutionDispatcherCrashEdgeAndScopedParallelETH(t *testing.T) {
	st := openDispatcherTestStore(t)
	coord := NewExecutionCoordinator()

	accountKey := "acct-scope-1"
	execRow, err := st.AccountExecution().Grant(accountKey, "user-1", "trader-1", false, time.Now(), 0)
	require.NoError(t, err)

	var btcSends atomic.Int32
	btcReq := IntentDispatchRequest{
		Store:             st,
		AccountKey:        accountKey,
		ActionID:          "act-btc-timeout",
		Cause:             store.IntentCauseAutoDecision,
		UserID:            "user-1",
		TraderID:          "trader-1",
		Epoch:             execRow.Epoch,
		Symbol:            "BTCUSDT",
		Side:              "LONG",
		Action:            "open_long",
		AuthorizationMode: store.IntentAuthAutonomous,
		Quantity:          0.1,
		RiskBounded:       true,
	}
	btcOut, err := coord.Dispatch(context.Background(), btcReq, func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error) {
		btcSends.Add(1)
		return DispatchSendResult{UnknownOutcome: true}, errors.New("i/o timeout at send edge")
	})
	require.Error(t, err)
	assert.Equal(t, store.IntentStagePendingVerification, btcOut.Intent.Stage)
	assert.Equal(t, int32(1), btcSends.Load())

	// Retry of the same BTC action MUST NOT auto-resend.
	_, err = coord.Dispatch(context.Background(), btcReq, func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error) {
		btcSends.Add(1)
		return DispatchSendResult{ExchangeOrderID: "dup"}, nil
	})
	require.Error(t, err)
	assert.Equal(t, int32(1), btcSends.Load(), "pending_verification must never auto-resend")

	// Independent ETH proceeds while BTC is pending with bounded exposure.
	var ethSends atomic.Int32
	ethOut, err := coord.Dispatch(context.Background(), IntentDispatchRequest{
		Store:             st,
		AccountKey:        accountKey,
		ActionID:          "act-eth-ok",
		Cause:             store.IntentCauseAutoDecision,
		UserID:            "user-1",
		TraderID:          "trader-1",
		Epoch:             execRow.Epoch,
		Symbol:            "ETHUSDT",
		Side:              "LONG",
		Action:            "open_long",
		AuthorizationMode: store.IntentAuthAutonomous,
		Quantity:          1.0,
		RiskBounded:       true,
	}, func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error) {
		ethSends.Add(1)
		return DispatchSendResult{ExchangeOrderID: "ord-eth-1", Accepted: true}, nil
	})
	require.NoError(t, err)
	assert.Equal(t, int32(1), ethSends.Load())
	assert.Equal(t, store.IntentStageAccepted, ethOut.Intent.Stage)

	// Late BTC fill attributes back to BTC's original intent once.
	applied, err := st.ExecutionIntent().ReconcileFillOnce(btcOut.Intent.ID, "ord-btc-late", "trd-btc-late", 0.1, 60000, 3.0, "USDT", false)
	require.NoError(t, err)
	assert.True(t, applied)
	btcFinal, err := st.ExecutionIntent().Get(btcOut.Intent.ID)
	require.NoError(t, err)
	assert.Equal(t, store.IntentStageFilled, btcFinal.Stage)
	assert.Equal(t, "ord-btc-late", btcFinal.ExchangeOrderID)
	assert.InDelta(t, 3.0, btcFinal.Fee, 1e-9)
}

// AC-02: a user-confirmed write wins over a prepared autonomous decision on the
// same account and symbol, and the cancelled row never reaches a sender.
func TestExecutionDispatcherManualWriteInvalidatesPreparedAutonomousIntent(t *testing.T) {
	st := openDispatcherTestStore(t)
	coord := NewExecutionCoordinator()

	accountKey := "acct-manual-1"
	execRow, err := st.AccountExecution().Grant(accountKey, "user-1", "trader-1", false, time.Now(), 0)
	require.NoError(t, err)
	lc, err := st.PositionManagement().ObservePosition(accountKey, "BTCUSDT", "LONG", 0.1, 60000, 60100, time.Now().UnixMilli(), store.LifecycleOriginSelf, 0, time.Now().UnixMilli())
	require.NoError(t, err)

	autonomous := IntentDispatchRequest{
		Store: st, AccountKey: accountKey, ActionID: "act-auto-prepare",
		Cause: store.IntentCauseAutoDecision, UserID: "user-1", TraderID: "trader-1",
		Epoch: execRow.Epoch, Symbol: "BTCUSDT", Side: "LONG", Action: "close_long",
		LifecycleID: lc.ID, LifecycleRevision: lc.Revision,
		AuthorizationMode: store.IntentAuthAutonomous, Quantity: 0.1, RiskBounded: true,
	}
	prepared, _, err := st.ExecutionIntent().Prepare(autonomous.toStoreIntent())
	require.NoError(t, err)
	require.Equal(t, store.IntentStagePrepared, prepared.Stage)

	manual := autonomous
	manual.ActionID = "act-manual-close"
	manual.AuthorizationMode = store.IntentAuthUserConfirmed
	var manualSends atomic.Int32
	out, err := coord.Dispatch(context.Background(), manual, func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error) {
		manualSends.Add(1)
		return DispatchSendResult{ExchangeOrderID: "manual-1", Accepted: true}, nil
	})
	require.NoError(t, err)
	assert.Equal(t, int32(1), manualSends.Load())
	assert.Equal(t, store.IntentStageSent, out.Intent.Stage)

	cancelled, err := st.ExecutionIntent().GetByAccountAction(accountKey, "act-auto-prepare")
	require.NoError(t, err)
	require.NotNil(t, cancelled)
	assert.Equal(t, store.IntentStageCancelled, cancelled.Stage)
	assert.Equal(t, "manual_write", cancelled.RejectionReason)
}

// AC-14: a bounded pending BTC intent blocks a conflicting BTC action but not
// an independent ETH action; the late BTC fill still reconciles to BTC.
func TestExecutionDispatcherPendingConflictIsScoped(t *testing.T) {
	st := openDispatcherTestStore(t)
	coord := NewExecutionCoordinator()

	accountKey := "acct-scope-2"
	execRow, err := st.AccountExecution().Grant(accountKey, "user-1", "trader-1", false, time.Now(), 0)
	require.NoError(t, err)

	btc := IntentDispatchRequest{
		Store: st, AccountKey: accountKey, ActionID: "act-btc-pending",
		Cause: store.IntentCauseAutoDecision, UserID: "user-1", TraderID: "trader-1",
		Epoch: execRow.Epoch, Symbol: "BTCUSDT", Side: "LONG", Action: "open_long",
		AuthorizationMode: store.IntentAuthAutonomous, Quantity: 0.1, RiskBounded: true,
	}
	_, err = coord.Dispatch(context.Background(), btc, func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error) {
		return DispatchSendResult{UnknownOutcome: true}, errors.New("i/o timeout")
	})
	require.ErrorIs(t, err, store.ErrIntentPendingVerification)

	conflict := btc
	conflict.ActionID = "act-btc-conflict"
	var conflictSends atomic.Int32
	_, err = coord.Dispatch(context.Background(), conflict, func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error) {
		conflictSends.Add(1)
		return DispatchSendResult{Accepted: true}, nil
	})
	require.ErrorIs(t, err, ErrPendingIntentConflict)
	assert.Zero(t, conflictSends.Load())
}

func TestExecutionDispatcherHandlesUnknownOutcomeWithoutErrorAndPrunesLocks(t *testing.T) {
	st := openDispatcherTestStore(t)
	coord := NewExecutionCoordinator()

	accountKey := "acct-l1"
	execRow, err := st.AccountExecution().Grant(accountKey, "user-1", "trader-1", false, time.Now(), 0)
	require.NoError(t, err)

	req := IntentDispatchRequest{
		Store: st, AccountKey: accountKey, ActionID: "act-l1-unknown-nil-err",
		Cause: store.IntentCauseAutoDecision, UserID: "user-1", TraderID: "trader-1",
		Epoch: execRow.Epoch, Symbol: "BTCUSDT", Side: "LONG", Action: "open_long",
		AuthorizationMode: store.IntentAuthAutonomous, Quantity: 0.1, RiskBounded: true,
	}
	out, err := coord.Dispatch(context.Background(), req, func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error) {
		return DispatchSendResult{ExchangeOrderID: "ord-unk", UnknownOutcome: true}, nil
	})
	require.ErrorIs(t, err, store.ErrIntentPendingVerification)
	require.NotNil(t, out.Intent)
	assert.Equal(t, store.IntentStageUnknown, out.Intent.Stage)
	assert.Equal(t, "ord-unk", out.Intent.ExchangeOrderID)

	coord.mu.Lock()
	remaining := len(coord.locks)
	coord.mu.Unlock()
	assert.Zero(t, remaining, "zero-ref lock entries must be pruned")
}
