package manager

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"nofx/logger"
	"nofx/store"
	"nofx/trader"
)

var (
	// ErrStopTraderNotFound is returned for a trader that does not exist or
	// belongs to another user; callers must not distinguish the two.
	ErrStopTraderNotFound = errors.New("trader not found")
	// ErrStopOperationMismatch is returned when a request reuses an operation id
	// that belongs to another user or trader.
	ErrStopOperationMismatch = errors.New("stop operation belongs to another request")
	// ErrStopDBUnconfirmed is returned when the stop intent transaction did not
	// commit. The operation row carries pending (mark written) or severe (mark
	// and database both unwritable).
	ErrStopDBUnconfirmed = errors.New("stop intent not confirmed in the database")
)

// RestrictedStopPendingUnconfirmed is the account restriction reason recorded
// when a restart finds an unconfirmed stop-pending mark for the current batch.
const RestrictedStopPendingUnconfirmed = "stop_pending_unconfirmed"

// StopRequest is one deterministic stop. ExpectedRunID names the batch the
// caller reviewed; 0 stops whatever batch is current.
type StopRequest struct {
	OperationID   string
	ExpectedRunID int64
	Reason        string
}

// StopTrader is the single stop orchestration behind the API and the agent
// tools. Order (D2): check the reviewed batch, freeze the in-process write
// gate, write the stop-pending mark on the execution volume, commit the stop
// intent with the epoch revoke and the operation result in one transaction,
// clear the mark, then signal the loop. Nothing here waits on a model, the
// exchange or a protection read, and nothing places a close order.
//
// The returned operation is the read-back row. The error classifies the
// outcome: nil for succeeded, store.ErrStaleRunBatch for a late stop of an old
// batch, ErrStopDBUnconfirmed for pending/severe, which the operation's Status
// tells apart (StopOperationPending or StopOperationSevere).
func (tm *TraderManager) StopTrader(st *store.Store, userID, traderID string, req StopRequest) (*store.StopOperation, error) {
	row, err := tm.ownedTraderRow(st, userID, traderID)
	if err != nil {
		return nil, err
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = store.TraderStopReasonManual
	}
	opID := strings.TrimSpace(req.OperationID)
	if opID == "" {
		opID = uuid.NewString()
	} else if err := store.ValidateStopPendingOperationID(opID); err != nil {
		return nil, err
	}

	// AC-09: a repeated operation id returns its stored result. A pending or
	// severe row is retried under the same id until it reaches a final state.
	var existing *store.StopOperation
	existing, err = st.StopOperation().Get(opID)
	if err == nil {
		if existing.UserID != userID || existing.TraderID != traderID {
			return nil, ErrStopOperationMismatch
		}
		if existing.Status == store.StopOperationSucceeded || existing.Status == store.StopOperationFailed {
			return existing, nil
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	retriedUnconfirmed := existing != nil

	accountKey := "unverified-" + row.ExchangeID
	if ex, exErr := st.Exchange().GetByID(userID, row.ExchangeID); exErr == nil && ex != nil && ex.AccountKey != "" {
		accountKey = ex.AccountKey
	}

	// AC-09: a late stop of an old batch must never touch the running batch.
	if req.ExpectedRunID > 0 && row.RunID != req.ExpectedRunID {
		return tm.recordStaleStop(st, opID, userID, traderID, accountKey, row.RunID)
	}

	op := &store.StopOperation{
		ID: opID, UserID: userID, TraderID: traderID, AccountKey: accountKey,
		RunID: row.RunID, Status: store.StopOperationPending,
	}
	if existing != nil {
		op = existing
		op.AccountKey, op.RunID, op.Status = accountKey, row.RunID, store.StopOperationPending
	}
	stored, _, opErr := st.StopOperation().GetOrCreate(op)
	if opErr == nil {
		op = stored
	} else {
		logger.Warnf("⚠️ Stop %s: cannot record the operation row: %v", traderID, opErr)
	}

	// Freeze the in-process write gate before anything else can fail, unless a
	// newer run batch has already taken over this trader.
	authority, stale := tm.freezeExecution(traderID, req.ExpectedRunID)
	if stale {
		currentRunID := row.RunID
		if latest, latestErr := st.Trader().GetByID(traderID); latestErr == nil && latest != nil {
			currentRunID = latest.RunID
		}
		return tm.recordStaleStop(st, opID, userID, traderID, accountKey, currentRunID)
	}

	markWritten := false
	if _, markErr := store.WriteStopPending(store.StopPendingMark{
		OperationID: op.ID, TraderID: traderID, UserID: userID, AccountKey: accountKey, RunID: row.RunID,
	}); markErr != nil {
		logger.Warnf("⚠️ Stop %s: stop-pending mark not written: %v", traderID, markErr)
	} else {
		markWritten = true
	}

	outcome, txErr := st.Trader().StopTx(userID, traderID, req.ExpectedRunID, reason, op)
	if txErr == nil {
		clearErr := store.ClearStopPending(accountKey, op.ID)
		if clearErr != nil {
			logger.Warnf("⚠️ Stop %s: stop-pending mark left for the confirmed intent: %v", traderID, clearErr)
		}
		if read, readErr := st.StopOperation().Get(op.ID); readErr == nil {
			op = read
			if retriedUnconfirmed {
				reconcileRevokedStopAuthority(st, op)
			}
		}
		op.MarkWritten = markWritten && clearErr != nil
		op.UpdatedAt = time.Now().UTC().UnixMilli()
		if updateErr := st.StopOperation().Update(op); updateErr != nil {
			logger.Warnf("⚠️ Stop %s: cannot finalise the operation row: %v", traderID, updateErr)
		}
		tm.releaseStoppedAuthority(traderID, authority, reason)
		if at, getErr := tm.GetTrader(traderID); getErr == nil && at != nil && at.RunBatchID() == outcome.RunID {
			at.RequestStop()
		}
		// AC-03/AC-16: the stopped trader keeps reconciliation, protection
		// checks and the authorized emergency close, and never runs a decision.
		tm.StartStopKeeper(st, userID, traderID)
		op = tm.cancelGridAfterStop(st, userID, traderID, row, op)
		return op, nil
	}

	if errors.Is(txErr, store.ErrStaleRunBatch) {
		_ = store.ClearStopPending(accountKey, op.ID)
		tm.dropFrozenAuthority(traderID, authority, false)
		return tm.recordStaleStop(st, opID, userID, traderID, accountKey, row.RunID)
	}

	// AC-06/AC-07: the database did not record the stop. The mark stays when it
	// was written; when neither could be written the stop is a severe fault.
	if markWritten && opErr == nil {
		op.Status = store.StopOperationPending
	} else {
		op.Status = store.StopOperationSevere
	}
	op.IntentWritten, op.AuthorityRevoked, op.MarkWritten = false, false, markWritten
	op.Reason = "stop_unconfirmed"
	op.UpdatedAt = time.Now().UTC().UnixMilli()
	if opErr == nil {
		_ = st.StopOperation().Update(op)
	}
	at, getErr := tm.GetTrader(traderID)
	running := getErr == nil && isAutoTraderRunning(at)
	tm.dropFrozenAuthority(traderID, authority, markWritten && !running)
	if getErr == nil && at != nil && at.RunBatchID() == row.RunID {
		at.RequestStop()
	}
	logger.Errorf("⛔ Stop %s (operation %s) not confirmed: %v", traderID, op.ID, txErr)
	return op, fmt.Errorf("%w: %v", ErrStopDBUnconfirmed, txErr)
}

func (tm *TraderManager) cancelGridAfterStop(st *store.Store, userID, traderID string, row *store.Trader, op *store.StopOperation) *store.StopOperation {
	if st == nil || row == nil || op == nil {
		return op
	}
	var strat *store.Strategy
	if row.StrategyID != "" {
		if s, err := st.Strategy().Get(userID, row.StrategyID); err == nil {
			strat = s
		}
	}
	var ex *store.Exchange
	if row.ExchangeID != "" {
		if e, err := st.Exchange().GetByID(userID, row.ExchangeID); err == nil {
			ex = e
		}
	}
	at, _ := tm.GetTrader(traderID)
	isGrid := store.IsGridStrategy(strat) || (at != nil && at.IsGridStrategy())
	if !isGrid {
		return op
	}
	if at != nil && at.IsGridStrategy() {
		var cancelAdapter trader.Trader
		tm.mu.RLock()
		factory := tm.adapterFactory
		tm.mu.RUnlock()
		if factory != nil && ex != nil && ex.Enabled {
			built, err := factory(ex, userID)
			if err != nil {
				logger.Warnf("⚠️ Stop %s: cannot build ungated grid cancel adapter: %v", traderID, err)
				scope := at.GridStopScope()
				for i := range scope.CancelItems {
					scope.CancelItems[i].Status = store.GridCancelStatusPending
					scope.CancelItems[i].Reason = "cannot build stop cancel adapter: " + err.Error()
				}
				_ = st.Grid().UpdateStopOperationCancelItems(op.ID, scope.CancelItems)
				if updated, readErr := st.StopOperation().Get(op.ID); readErr == nil && updated != nil {
					return updated
				}
				return op
			}
			cancelAdapter = built
		}
		if _, cancelErr := at.CancelGridForStopWithTrader(op.ID, cancelAdapter); cancelErr != nil {
			logger.Warnf("⚠️ Stop %s: grid cancel completed with non-final items (operation %s): %v", traderID, op.ID, cancelErr)
		}
		if updated, readErr := st.StopOperation().Get(op.ID); readErr == nil && updated != nil {
			return updated
		}
		return op
	}
	scope := store.BuildGridStopScope(st, &store.TraderFullConfig{Trader: row, Exchange: ex, Strategy: strat})
	for i := range scope.CancelItems {
		if scope.CancelItems[i].Reason == "" {
			scope.CancelItems[i].Reason = "trader instance is not loaded; grid cancel pending"
		}
	}
	if err := st.Grid().UpdateStopOperationCancelItems(op.ID, scope.CancelItems); err != nil {
		logger.Warnf("⚠️ Stop %s: cannot record pending grid cancel items (operation %s): %v", traderID, op.ID, err)
		return op
	}
	if updated, readErr := st.StopOperation().Get(op.ID); readErr == nil && updated != nil {
		return updated
	}
	return op
}

func (tm *TraderManager) ownedTraderRow(st *store.Store, userID, traderID string) (*store.Trader, error) {
	if st == nil {
		return nil, fmt.Errorf("store unavailable")
	}
	row, err := st.Trader().GetByID(traderID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrStopTraderNotFound
		}
		return nil, err
	}
	if row == nil || row.UserID != userID {
		return nil, ErrStopTraderNotFound
	}
	return row, nil
}

// recordStaleStop stores the failed result of a late stop. It never writes a
// mark, never freezes an authority and never signals the loop.
func (tm *TraderManager) recordStaleStop(st *store.Store, opID, userID, traderID, accountKey string, currentRunID int64) (*store.StopOperation, error) {
	op := &store.StopOperation{
		ID: opID, UserID: userID, TraderID: traderID, AccountKey: accountKey, RunID: currentRunID,
		Status: store.StopOperationFailed, Reason: store.StopReasonStaleRunBatch,
	}
	stored, _, err := st.StopOperation().GetOrCreate(op)
	if err != nil {
		logger.Warnf("⚠️ Stale stop %s: cannot record the operation row: %v", traderID, err)
		return op, store.ErrStaleRunBatch
	}
	if stored.Status != store.StopOperationFailed || stored.Reason != store.StopReasonStaleRunBatch {
		stored.Status, stored.Reason = store.StopOperationFailed, store.StopReasonStaleRunBatch
		stored.IntentWritten, stored.AuthorityRevoked, stored.MarkWritten = false, false, false
		stored.RunID = currentRunID
		stored.UpdatedAt = time.Now().UTC().UnixMilli()
		if err := st.StopOperation().Update(stored); err != nil {
			logger.Warnf("⚠️ Stale stop %s: cannot finalise the operation row: %v", traderID, err)
		}
	}
	return stored, store.ErrStaleRunBatch
}

// A failed first stop can leave its authority for the run-exit path to revoke.
// A successful retry then commits the intent without a granted row to revoke,
// so record the already-persisted revoke without issuing a second one.
func reconcileRevokedStopAuthority(st *store.Store, op *store.StopOperation) {
	if op == nil || op.AuthorityRevoked || op.AccountKey == "" {
		return
	}
	grant, err := st.AccountExecution().Get(op.AccountKey)
	if err != nil {
		logger.Warnf("⚠️ Stop %s: cannot read authority for retried operation %s: %v", op.TraderID, op.ID, err)
		return
	}
	if grant != nil && grant.TraderID == op.TraderID && grant.Status == store.AccountExecutionRevoked {
		op.AuthorityRevoked = true
	}
}

// freezeExecution closes the in-process write gate of one trader without
// touching its account row. When expectedRunID > 0 and the runtime instance is
// already bound to a different batch, nothing is frozen so a stale stop cannot
// disturb a newer batch.
func (tm *TraderManager) freezeExecution(traderID string, expectedRunID int64) (*store.ExecutionAuthority, bool) {
	tm.mu.RLock()
	authority := tm.authorities[traderID]
	at := tm.traders[traderID]
	tm.mu.RUnlock()
	if expectedRunID > 0 && at != nil && at.RunBatchID() != expectedRunID {
		return nil, at.RunBatchID() > 0
	}
	if authority != nil {
		authority.Freeze()
	}
	return authority, false
}

// releaseStoppedAuthority drops the frozen grant from the registry after the
// stop transaction revoked its row, releasing the kernel lock when it was the
// account's last holder. The row revoke is a no-op: StopTx already wrote it.
func (tm *TraderManager) releaseStoppedAuthority(traderID string, authority *store.ExecutionAuthority, reason string) {
	if authority == nil {
		return
	}
	if err := tm.RevokeAuthority(authority, traderID, reason); err != nil {
		logger.Warnf("⚠️ Stop %s: authority cleanup failed: %v", traderID, err)
	}
}

func isAutoTraderRunning(at *trader.AutoTrader) bool {
	if at == nil {
		return false
	}
	running, _ := at.GetStatus()["is_running"].(bool)
	return running
}

// dropFrozenAuthority removes a frozen grant from this process's registry
// without writing the database, used when the stop transaction did not commit.
// The kernel flock stays held whenever markWritten is false or the loop has
// not stopped; run exit releases it under execMu via RevokeAuthority.
func (tm *TraderManager) dropFrozenAuthority(traderID string, authority *store.ExecutionAuthority, releaseFlock bool) {
	if authority == nil {
		return
	}
	tm.execMu.Lock()
	defer tm.execMu.Unlock()
	tm.mu.Lock()
	if tm.authorities[traderID] == authority {
		delete(tm.authorities, traderID)
	}
	if releaseFlock && !tm.accountHeld(authority.AccountKey()) {
		releaseAccountLock(authority.AccountKey())
	}
	tm.mu.Unlock()
}

// SetAdapterFactory installs the exchange adapter builder the stop keeper uses.
// api.NewServer installs the same probe builder the identity checks use, so a
// stopped trader's keeper is a separate ungated adapter. The stopped decision
// instance keeps its revoked authority and can never write.
func (tm *TraderManager) SetAdapterFactory(f func(ex *store.Exchange, userID string) (trader.Trader, error)) {
	tm.mu.Lock()
	tm.adapterFactory = f
	tm.mu.Unlock()
}

// StartStopKeeper starts the post-stop protection keeper for one trader: order
// and fill reconciliation, protection checks and the already authorized
// emergency close. It never runs a decision cycle. A keeper already running
// for the trader is left in place; RemoveTrader and DetachTrader stop it.
func (tm *TraderManager) StartStopKeeper(st *store.Store, userID, traderID string) {
	if st == nil {
		return
	}
	at, err := tm.GetTrader(traderID)
	if err != nil || at == nil {
		return
	}
	tm.StartStopKeeperFor(at, st, userID, traderID)
}

// StartStopKeeperFor starts the keeper on an explicit instance. A trader that
// was detached from memory (model disabled/deleted or force-shrunk) keeps its
// protection duties on the detached instance.
func (tm *TraderManager) StartStopKeeperFor(at *trader.AutoTrader, st *store.Store, userID, traderID string) {
	if st == nil || at == nil {
		return
	}
	tm.execMu.Lock()
	defer tm.execMu.Unlock()
	tm.startStopKeeperLocked(at, st, userID, traderID)
}

func (tm *TraderManager) startStopKeeperLocked(at *trader.AutoTrader, st *store.Store, userID, traderID string) {
	if st == nil || at == nil {
		return
	}
	row, err := st.Trader().GetByID(traderID)
	if err != nil || row == nil || row.UserID != userID {
		return
	}
	interval := trader.StopKeeperSyncInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	intervalMs := interval.Milliseconds()

	tm.mu.RLock()
	factory := tm.adapterFactory
	existing, already := tm.keepers[traderID]
	tm.mu.RUnlock()
	if already && existing.at == at {
		return
	}

	tm.mu.Lock()
	if current, running := tm.keepers[traderID]; running && current.at == at {
		tm.mu.Unlock()
		return
	}
	if _, running := tm.keepers[traderID]; running {
		tm.stopKeeperLocked(traderID)
	}
	gen := tm.nextKeeperGenerationLocked()
	tm.keeperTelemetry[traderID] = keeperTelemetryRecord{
		instanceGeneration: gen, state: KeeperStateUnknown, checkIntervalMs: intervalMs, reason: "not_checked_yet",
	}
	tm.mu.Unlock()

	if factory == nil {
		tm.setKeeperStateForGeneration(traderID, gen, KeeperStateInterrupted, "probe_factory_unavailable")
		logger.Warnf("⚠️ Stop keeper for %s not started: probe adapter factory unavailable", traderID)
		return
	}
	ex, err := st.Exchange().GetByID(userID, row.ExchangeID)
	if err != nil || ex == nil || !ex.Enabled {
		tm.setKeeperStateForGeneration(traderID, gen, KeeperStateInterrupted, "exchange_unavailable")
		logger.Warnf("⚠️ Stop keeper for %s not started: exchange configuration is unavailable", traderID)
		return
	}
	accountKey := strings.TrimSpace(ex.AccountKey)
	if accountKey != "" {
		grant, grantErr := st.AccountExecution().Get(accountKey)
		if grantErr != nil {
			tm.setKeeperStateForGeneration(traderID, gen, KeeperStateUnknown, "account_authority_unreadable")
			logger.Warnf("⚠️ Stop keeper for %s not started: account execution lookup failed for %s: %v", traderID, accountKey, grantErr)
			return
		}
		if grant != nil && grant.Status == store.AccountExecutionGranted && grant.TraderID != traderID {
			tm.setKeeperStateForGeneration(traderID, gen, KeeperStateInterrupted, "account_held_by_another_trader")
			logger.Warnf("⚠️ Stop keeper for %s not started: account %s is held by trader %s", traderID, accountKey, grant.TraderID)
			return
		}
		tm.mu.RLock()
		heldInProcess := false
		for otherID, auth := range tm.authorities {
			if otherID != traderID && auth != nil && strings.TrimSpace(auth.AccountKey()) == accountKey {
				heldInProcess = true
				break
			}
		}
		tm.mu.RUnlock()
		if heldInProcess {
			tm.setKeeperStateForGeneration(traderID, gen, KeeperStateInterrupted, "account_held_by_another_trader")
			logger.Warnf("⚠️ Stop keeper for %s not started: account %s is held in-process by another trader", traderID, accountKey)
			return
		}
	}
	adapter, err := factory(ex, userID)
	if err != nil {
		tm.setKeeperStateForGeneration(traderID, gen, KeeperStateInterrupted, "probe_adapter_start_failed")
		logger.Warnf("⚠️ Stop keeper for %s not started: cannot build the probe adapter: %v", traderID, err)
		return
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	tm.mu.Lock()
	if tm.keepers == nil {
		tm.keepers = make(map[string]stopKeeper)
	}
	tm.keepers[traderID] = stopKeeper{at: at, accountKey: accountKey, stop: stop, done: done}
	tm.mu.Unlock()
	at.StartStopKeeperWithDone(adapter, stop, done, func(checkErr error) {
		tm.recordKeeperCheck(traderID, gen, checkErr)
	})
	logger.Infof("🛡️ [%s] Protection keeper started for the stopped trader", at.GetName())
}

// stopAccountKeepers stops every post-stop protection keeper bound to
// accountKey and returns their done channels so callers can wait outside locks.
func (tm *TraderManager) stopAccountKeepers(accountKey string) []chan struct{} {
	accountKey = strings.TrimSpace(accountKey)
	if accountKey == "" {
		return nil
	}
	tm.mu.Lock()
	defer tm.mu.Unlock()
	var dones []chan struct{}
	for id, keeper := range tm.keepers {
		keeperKey := strings.TrimSpace(keeper.accountKey)
		if keeperKey == "" && keeper.at != nil {
			keeperKey = strings.TrimSpace(keeper.at.AccountKey())
		}
		if keeperKey != accountKey {
			continue
		}
		if done := tm.stopKeeperLocked(id); done != nil {
			dones = append(dones, done)
		}
	}
	return dones
}

func waitKeeperDones(doneChs []chan struct{}) {
	if len(doneChs) == 0 {
		return
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for _, done := range doneChs {
		select {
		case <-done:
		case <-deadline.C:
			logger.Warnf("⚠️ Post-stop keeper did not finish before rotation timeout")
			return
		}
	}
}

// stopKeeperLocked closes the keeper's stop channel and returns its done
// channel; the caller holds tm.mu.
func (tm *TraderManager) stopKeeperLocked(traderID string) chan struct{} {
	if keeper, ok := tm.keepers[traderID]; ok {
		prev := tm.keeperTelemetry[traderID]
		delete(tm.keepers, traderID)
		close(keeper.stop)
		gen := tm.nextKeeperGenerationLocked()
		checkIntervalMs := prev.checkIntervalMs
		if checkIntervalMs <= 0 {
			interval := trader.StopKeeperSyncInterval
			if interval <= 0 {
				interval = 30 * time.Second
			}
			checkIntervalMs = interval.Milliseconds()
		}
		tm.keeperTelemetry[traderID] = keeperTelemetryRecord{
			instanceGeneration: gen,
			state:              KeeperStateInterrupted,
			lastCheckedAtMs:    prev.lastCheckedAtMs,
			checkIntervalMs:    checkIntervalMs,
			reason:             "keeper_stopped",
		}
		return keeper.done
	}
	return nil
}

// removeTraderKeepingProtection replaces a decision instance removed because
// its model is disabled or deleted: the loop is stopped and the grant revoked
// as usual, and the detached instance keeps the protection keeper running.
func (tm *TraderManager) removeTraderKeepingProtection(st *store.Store, userID, traderID string) {
	at, _ := tm.GetTrader(traderID)
	tm.RemoveTrader(traderID)
	if at != nil {
		tm.StartStopKeeperFor(at, st, userID, traderID)
	}
}

// reconcileStopPendingMarks clears the marks a restart can now settle and
// leaves the unconfirmed ones for the restore to honour. The caller holds
// tm.mu (loadUserTraders).
func (tm *TraderManager) reconcileStopPendingMarks(st *store.Store, userID string, traders []*store.Trader, exchanges []*store.Exchange) {
	keyByExchange := make(map[string]string, len(exchanges))
	for _, ex := range exchanges {
		if ex != nil && ex.AccountKey != "" {
			keyByExchange[ex.ID] = ex.AccountKey
		}
	}
	byID := make(map[string]*store.Trader, len(traders))
	keys := make([]string, 0, len(traders))
	seen := make(map[string]bool, len(traders))
	for _, t := range traders {
		if t == nil {
			continue
		}
		byID[t.ID] = t
		for _, key := range []string{keyByExchange[t.ExchangeID], unverifiedAccountKey(t.ExchangeID)} {
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			keys = append(keys, key)
		}
	}
	for _, key := range keys {
		marks, err := store.ListStopPending(key)
		if err != nil {
			logger.Warnf("⚠️ Stop-pending marks for account %s are unreadable; restore will fail closed: %v", key, err)
			continue
		}
		for _, mark := range marks {
			if mark.UserID != userID {
				continue // another stack's mark is confirmed or cleared by its own database
			}
			owner := byID[mark.TraderID]
			switch {
			case owner == nil:
				logger.Infof("✓ Clearing stop-pending mark %s: trader %s no longer exists", mark.OperationID, mark.TraderID)
			case owner.RunID != mark.RunID:
				logger.Infof("✓ Clearing stop-pending mark %s: batch %d was superseded by batch %d", mark.OperationID, mark.RunID, owner.RunID)
			case owner.DesiredState == store.TraderDesiredStopped:
				logger.Infof("✓ Clearing stop-pending mark %s: the stop intent of batch %d is confirmed", mark.OperationID, owner.RunID)
			default:
				continue // running desire for the marked batch: the restore must refuse
			}
			if err := store.ClearStopPending(key, mark.OperationID); err != nil {
				logger.Warnf("⚠️ Cannot clear stop-pending mark %s: %v", mark.OperationID, err)
			}
		}
	}
}

func unverifiedAccountKey(exchangeID string) string {
	if exchangeID == "" {
		return ""
	}
	return "unverified-" + exchangeID
}

// clearConfirmedStopMarks settles this user's marks for one account after an
// explicit start opened a new batch or a stop was confirmed. Marks of other
// stacks stay.
func (tm *TraderManager) clearConfirmedStopMarks(st *store.Store, userID, accountKey string, row *store.Trader) {
	if st == nil || accountKey == "" || row == nil {
		return
	}
	keys := []string{accountKey}
	if unverified := unverifiedAccountKey(row.ExchangeID); unverified != "" && unverified != accountKey {
		keys = append(keys, unverified)
	}
	for _, key := range keys {
		marks, err := store.ListStopPending(key)
		if err != nil {
			logger.Warnf("⚠️ Stop-pending marks for account %s are unreadable: %v", key, err)
			continue
		}
		for _, mark := range marks {
			if mark.UserID != userID || mark.TraderID != row.ID {
				continue
			}
			if mark.RunID == row.RunID && row.DesiredState == store.TraderDesiredRunning {
				continue
			}
			if err := store.ClearStopPending(key, mark.OperationID); err != nil {
				logger.Warnf("⚠️ Cannot clear stop-pending mark %s: %v", mark.OperationID, err)
			}
		}
	}
}
