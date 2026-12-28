package manager

import (
	"context"
	"errors"
	"fmt"
	"nofx/accountlock"
	"nofx/logger"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
	"os"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Execution refusal codes. The API maps them to HTTP responses.
const (
	ExecutionIdentityUnverified  = "ACCOUNT_IDENTITY_UNVERIFIED"
	ExecutionIdentityUnsupported = "ACCOUNT_IDENTITY_UNSUPPORTED"
	ExecutionLockUnavailable     = "ACCOUNT_LOCK_UNAVAILABLE"
	ExecutionStateUnavailable    = "ACCOUNT_STATE_UNAVAILABLE"
	ExecutionBusy                = "ACCOUNT_BUSY"
	ExecutionHandoffRequired     = "ACCOUNT_HANDOFF_REQUIRED"
)

// Reasons an account is left restricted.
const (
	RestrictedMultipleDesiredRunning = "multiple_desired_running"
	RestrictedStateCheckFailed       = "state_check_failed"
)

// ExecutionError refuses an autonomous start with a stable code. Occupant is
// set only when the caller may see who holds the account.
type ExecutionError struct {
	Code     string
	Err      error
	Occupant *store.AccountOccupant
}

func (e *ExecutionError) Error() string { return e.Code + ": " + e.Err.Error() }
func (e *ExecutionError) Unwrap() error { return e.Err }

// denyAuthority blocks every exchange write of a trader that holds no grant.
type denyAuthority struct {
	traderID string
}

func (d denyAuthority) AuthorizeWrite(action string) error {
	return fmt.Errorf("%w: trader %s has no execution grant, %s refused", store.ErrExecutionStale, d.traderID, action)
}

// armDenyByDefault gives a freshly loaded trader a guard that refuses every
// write until a grant replaces it, so no entry can run a trader ungated.
func armDenyByDefault(at *trader.AutoTrader, traderID string) {
	if bearer, ok := at.GetUnderlyingTrader().(types.ExecutionAuthorityBearer); ok {
		bearer.SetExecutionAuthority(denyAuthority{traderID: traderID})
	}
}

// VerifyAndBindAccount proves the real account behind an exchange configuration
// from a fresh signed response and records it on the configuration. A credential
// that now funds another account revokes the grants its traders held on the old
// one; trade history is never rewritten.
func (tm *TraderManager) VerifyAndBindAccount(ctx context.Context, st *store.Store, ex *store.Exchange, adapter trader.Trader) (string, error) {
	verifier, ok := adapter.(types.AccountIdentityVerifier)
	if !ok {
		return "", &ExecutionError{Code: ExecutionIdentityUnsupported,
			Err: fmt.Errorf("%s adapter cannot prove which account its credential controls", ex.ExchangeType)}
	}
	identity, err := verifier.VerifyAccountIdentity(ctx)
	if err != nil {
		return "", &ExecutionError{Code: ExecutionIdentityUnverified, Err: err}
	}
	key := store.DeriveAccountKey(identity.Venue, identity.Environment, identity.AccountID)
	if key == "" {
		return "", &ExecutionError{Code: ExecutionIdentityUnverified, Err: errors.New("identity is incomplete")}
	}
	if err := tm.bindAccountKey(st, ex, key); err != nil {
		return "", err
	}
	return key, nil
}

func (tm *TraderManager) bindAccountKey(st *store.Store, ex *store.Exchange, key string) error {
	// The previous key is read from the row, never from the caller's copy.
	stored, err := st.Exchange().GetByID(ex.UserID, ex.ID)
	if err != nil {
		return err
	}
	previous := stored.AccountKey
	if err := st.Exchange().SetAccountKey(ex.UserID, ex.ID, key, time.Now().UTC()); err != nil {
		return err
	}
	ex.AccountKey = key
	if previous == "" || previous == key {
		return nil
	}
	logger.Warnf("⛔ exchange %s now funds another account: %s -> %s", ex.ID, previous, key)
	_ = st.AccountExecution().Audit(previous, ex.UserID, "", 0, store.AccountAuditIdentityChanged,
		"exchange "+ex.ID, "credential now funds account "+key)
	return tm.RevokeExchangeGrants(st, ex, previous, "identity_changed")
}

// RevokeExchangeGrants ends the grant on accountKey held by any trader still
// bound to ex. A grant that belongs to another trader on that account is left
// alone: this exchange no longer speaks for it.
func (tm *TraderManager) RevokeExchangeGrants(st *store.Store, ex *store.Exchange, accountKey, reason string) error {
	traders, err := st.Trader().ListByExchangeID(ex.UserID, ex.ID)
	if err != nil {
		return err
	}
	grant, err := st.AccountExecution().Get(accountKey)
	if err != nil {
		return err
	}
	if grant == nil {
		return nil
	}
	for _, row := range traders {
		if row == nil {
			continue
		}
		if grant != nil && grant.TraderID == row.ID {
			tm.mu.RLock()
			authority := tm.authorities[row.ID]
			tm.mu.RUnlock()
			if authority != nil {
				if err := authority.Revoke(reason); err != nil {
					logger.Warnf("⚠️ Failed to revoke trader %s after an identity change: %v", row.ID, err)
				}
			} else if err := st.AccountExecution().Revoke(accountKey, row.ID, grant.Epoch, reason); err != nil {
				return err
			}
		}
	}
	return nil
}

// AcquireExecution gives a loaded trader the autonomous execution right on its
// real account: it proves the account identity, takes the account's cross-process
// lock, checks the account state under that lock and grants a new epoch.
func (tm *TraderManager) AcquireExecution(ctx context.Context, st *store.Store, cfg *store.Trader, at *trader.AutoTrader) (*store.ExecutionAuthority, error) {
	key, adapter, err := tm.verifyBoundAccount(ctx, st, cfg, at)
	if err != nil {
		return nil, err
	}

	tm.execMu.Lock()
	defer tm.execMu.Unlock()

	hold, err := acquireAccountLock(key)
	if err != nil {
		logger.Errorf("⛔ account %s: execution lock unavailable, nothing granted: %v", key, err)
		if errors.Is(err, accountlock.ErrBusy) {
			// The holder is another process; its occupant cannot be verified from here.
			return nil, &ExecutionError{Code: ExecutionBusy, Err: err}
		}
		return nil, &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
	}
	if err := hold.checkEnvironmentOwner(); err != nil {
		hold.release()
		logger.Warnf("⛔ account %s: environment handoff required, nothing granted to trader %s: %v", key, cfg.ID, err)
		return nil, err
	}

	openPositions, err := checkAccountState(adapter)
	if err != nil {
		checked := time.Now().UTC()
		_ = st.AccountExecution().Restrict(key, RestrictedStateCheckFailed, &checked, 0)
		logger.Errorf("⛔ account %s: state check failed, nothing granted to trader %s: %v", key, cfg.ID, err)
		hold.release()
		return nil, &ExecutionError{Code: ExecutionStateUnavailable, Err: err}
	}
	grant, err := tm.grantUnderLock(st, cfg, key, openPositions)
	if err != nil {
		hold.release()
		return nil, err
	}
	if err := hold.recordOwner(cfg.UserID, cfg.ID, grant.Epoch); err != nil {
		_ = tm.RevokeAuthority(st.AccountExecution().Authority(grant), cfg.ID, "environment_record_failed")
		hold.release()
		logger.Errorf("⛔ account %s: environment ownership not recorded, trader %s not granted: %v", key, cfg.ID, err)
		return nil, &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
	}
	authority := st.AccountExecution().Authority(grant)
	// An explicit start opened a new batch; any stop-pending mark this user left
	// for the account is now either confirmed or superseded.
	if row, rowErr := st.Trader().GetByID(cfg.ID); rowErr == nil && row != nil {
		tm.clearConfirmedStopMarks(st, cfg.UserID, key, row)
	}
	if bearer, ok := adapter.(types.ExecutionAuthorityBearer); ok {
		bearer.SetExecutionAuthority(authority)
	}
	tm.setAuthority(cfg.ID, authority)
	return authority, nil
}

// verifyBoundAccount loads the exchange configuration, proves the real account
// behind it and binds the account key. It performs no lock and no write grant.
func (tm *TraderManager) verifyBoundAccount(ctx context.Context, st *store.Store, cfg *store.Trader, at *trader.AutoTrader) (string, trader.Trader, error) {
	ex, err := st.Exchange().GetByID(cfg.UserID, cfg.ExchangeID)
	if err != nil {
		return "", nil, fmt.Errorf("load exchange %s: %w", cfg.ExchangeID, err)
	}
	adapter := at.GetUnderlyingTrader()
	key, err := tm.VerifyAndBindAccount(ctx, st, ex, adapter)
	if err != nil {
		return "", nil, err
	}
	return key, adapter, nil
}

// lockAndCheckAccount takes the cross-process account lock, proves the account
// is assigned to this deployment and reads the account state under it. The
// returned hold is kept on success and must be recorded or released by the
// caller. The caller holds execMu.
func lockAndCheckAccount(st *store.Store, key, traderID string, adapter trader.Trader) (*accountHold, int, error) {
	hold, err := acquireAccountLock(key)
	if err != nil {
		logger.Errorf("⛔ account %s: execution lock unavailable, nothing granted: %v", key, err)
		if errors.Is(err, accountlock.ErrBusy) {
			// The holder is another process; its occupant cannot be verified from here.
			return nil, 0, &ExecutionError{Code: ExecutionBusy, Err: err}
		}
		return nil, 0, &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
	}
	if err := hold.checkEnvironmentOwner(); err != nil {
		hold.release()
		logger.Warnf("⛔ account %s: environment handoff required, nothing granted to trader %s: %v", key, traderID, err)
		return nil, 0, err
	}
	openPositions, err := checkAccountState(adapter)
	if err != nil {
		checked := time.Now().UTC()
		_ = st.AccountExecution().Restrict(key, RestrictedStateCheckFailed, &checked, 0)
		logger.Errorf("⛔ account %s: state check failed, nothing granted to trader %s: %v", key, traderID, err)
		hold.release()
		return nil, 0, &ExecutionError{Code: ExecutionStateUnavailable, Err: err}
	}
	return hold, openPositions, nil
}

// StartHandover is the explicit-start path. It proves and locks the account
// exactly like AcquireExecution, then runs one transaction that grants the
// account and applies the caller's run-intent and handover writes. Any failure
// rolls back the grant together with the handover, so nothing is handed over.
func (tm *TraderManager) StartHandover(ctx context.Context, st *store.Store, cfg *store.Trader, at *trader.AutoTrader, apply func(tx *gorm.DB, accountKey string, openPositions int) error) (*store.ExecutionAuthority, error) {
	key, adapter, err := tm.verifyBoundAccount(ctx, st, cfg, at)
	if err != nil {
		return nil, err
	}

	tm.execMu.Lock()
	defer tm.execMu.Unlock()

	hold, openPositions, err := lockAndCheckAccount(st, key, cfg.ID, adapter)
	if err != nil {
		return nil, err
	}
	takeover, err := tm.takeoverUnderLock(st, cfg, key)
	if err != nil {
		hold.release()
		return nil, err
	}

	var (
		grant *store.AccountExecution
		busy  *store.AccountBusyError
	)
	err = st.GormDB().Transaction(func(tx *gorm.DB) error {
		var grantErr error
		grant, _, busy, grantErr = store.NewAccountExecutionStore(tx).GrantTx(tx, key, cfg.UserID, cfg.ID,
			takeover, time.Now().UTC(), openPositions)
		if grantErr != nil {
			return grantErr
		}
		if busy != nil {
			return busy
		}
		return apply(tx, key, openPositions)
	})
	if busy != nil {
		hold.release()
		_ = st.AccountExecution().Audit(key, cfg.UserID, cfg.ID, 0, store.AccountAuditStartRejected, "",
			"account busy: held by trader "+busy.Occupant.TraderID)
		logger.Warnf("⛔ account %s: trader %s refused, held by trader %s (epoch %d)",
			key, cfg.ID, busy.Occupant.TraderID, busy.Occupant.Epoch)
		var occupant *store.AccountOccupant
		if busy.Occupant.UserID == cfg.UserID {
			occupant = &busy.Occupant
		}
		return nil, &ExecutionError{Code: ExecutionBusy, Err: busy, Occupant: occupant}
	}
	if err != nil {
		hold.release()
		return nil, err
	}
	if err := hold.recordOwner(cfg.UserID, cfg.ID, grant.Epoch); err != nil {
		_ = tm.RevokeAuthority(st.AccountExecution().Authority(grant), cfg.ID, "environment_record_failed")
		hold.release()
		logger.Errorf("⛔ account %s: environment ownership not recorded, trader %s not granted: %v", key, cfg.ID, err)
		return nil, &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
	}

	authority := st.AccountExecution().Authority(grant)
	if bearer, ok := adapter.(types.ExecutionAuthorityBearer); ok {
		bearer.SetExecutionAuthority(authority)
	}
	tm.setAuthority(cfg.ID, authority)
	return authority, nil
}

// takeoverUnderLock reports whether a granted row held by another trader may be
// superseded: only when that holder is not live in this process (the account
// lock proves every other holder is gone).
func (tm *TraderManager) takeoverUnderLock(st *store.Store, cfg *store.Trader, key string) (bool, error) {
	current, err := st.AccountExecution().Get(key)
	if err != nil {
		return false, err
	}
	takeover := true
	if current != nil && current.Status == store.AccountExecutionGranted && current.TraderID != cfg.ID {
		takeover = !tm.isLive(current.TraderID)
	}
	return takeover, nil
}

// grantUnderLock reads the account row under the process lock and grants the
// trader the next epoch. A granted row is stale unless its holder is live in
// this process: the file lock proves every other holder is gone.
func (tm *TraderManager) grantUnderLock(st *store.Store, cfg *store.Trader, key string, openPositions int) (*store.AccountExecution, error) {
	takeover, err := tm.takeoverUnderLock(st, cfg, key)
	if err != nil {
		return nil, err
	}
	grant, err := st.AccountExecution().Grant(key, cfg.UserID, cfg.ID, takeover, time.Now().UTC(), openPositions)
	if err == nil {
		return grant, nil
	}
	var busy *store.AccountBusyError
	if !errors.As(err, &busy) {
		return nil, err
	}
	logger.Warnf("⛔ account %s: trader %s refused, held by trader %s (epoch %d)",
		key, cfg.ID, busy.Occupant.TraderID, busy.Occupant.Epoch)
	var occupant *store.AccountOccupant
	if busy.Occupant.UserID == cfg.UserID {
		occupant = &busy.Occupant
	}
	return nil, &ExecutionError{Code: ExecutionBusy, Err: err, Occupant: occupant}
}

// RevokeAuthority ends one exact grant when its run returns, so a late exit
// never revokes a newer instance of the same trader. The kernel lock is
// released only when this grant is the account's last holder in this process:
// a stale revoke must leave the newer grant's lock alone.
func (tm *TraderManager) RevokeAuthority(authority *store.ExecutionAuthority, traderID, reason string) error {
	if authority == nil {
		return nil
	}
	err := authority.Revoke(reason)
	tm.mu.Lock()
	if tm.authorities[traderID] == authority {
		delete(tm.authorities, traderID)
	}
	// Compare and release under the registry lock so a newer grant for the
	// same account is still visible here and keeps its kernel lock.
	if !tm.accountHeld(authority.AccountKey()) {
		// A stopped writer releases the kernel lock but keeps the environment
		// assignment: only an explicit handoff may move the account elsewhere.
		releaseAccountLock(authority.AccountKey())
	}
	tm.mu.Unlock()
	return err
}

// accountHeld reports whether another grant in this process still holds the
// account.
func (tm *TraderManager) accountHeld(accountKey string) bool {
	for _, held := range tm.authorities {
		if held != nil && held.AccountKey() == accountKey {
			return true
		}
	}
	return false
}

// RevokeExecution ends the live grant of a trader (user stop).
func (tm *TraderManager) RevokeExecution(traderID, reason string) error {
	tm.mu.RLock()
	authority := tm.authorities[traderID]
	tm.mu.RUnlock()
	if authority == nil {
		return nil
	}
	return tm.RevokeAuthority(authority, traderID, reason)
}

func (tm *TraderManager) setAuthority(traderID string, authority *store.ExecutionAuthority) {
	tm.mu.Lock()
	if tm.authorities == nil {
		tm.authorities = make(map[string]*store.ExecutionAuthority)
	}
	tm.authorities[traderID] = authority
	tm.mu.Unlock()
}

func (tm *TraderManager) isLive(traderID string) bool {
	tm.mu.RLock()
	authority := tm.authorities[traderID]
	tm.mu.RUnlock()
	return authority.Valid()
}

// accountHold is this process's hold on one real account and, when a shared
// execution volume is configured, the domain that owns its ownership record.
type accountHold struct {
	domain  *accountlock.Domain
	dir     string
	key     string
	created bool
}

func acquireAccountLock(accountKey string) (*accountHold, error) {
	dir, configured := accountlock.Dir()
	if !configured {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("%w: cannot create %s: %v", accountlock.ErrDirUnavailable, dir, err)
		}
	}
	hold := &accountHold{dir: dir, key: accountKey}
	if volume, ok := accountlock.SharedVolume(); ok {
		domain, err := accountlock.Open(volume, strings.TrimSpace(os.Getenv("NOFX_DEPLOYMENT_ID")))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", accountlock.ErrDirUnavailable, err)
		}
		hold.domain = domain
	}
	_, created, err := accountlock.AcquireExclusive(dir, accountKey)
	if err != nil {
		return nil, err
	}
	hold.created = created
	return hold, nil
}

// checkEnvironmentOwner refuses an account still assigned to another
// deployment. The kernel lock only proves that process is gone; an explicit
// handoff proves its responsibilities and pending work were checked.
func (h *accountHold) checkEnvironmentOwner() error {
	if h.domain == nil {
		return nil
	}
	if err := h.domain.CheckOwner(h.key); err != nil {
		if errors.Is(err, accountlock.ErrHandoffRequired) {
			return &ExecutionError{Code: ExecutionHandoffRequired, Err: err}
		}
		return &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
	}
	return nil
}

// recordOwner persists the environment assignment before the holder may write.
func (h *accountHold) recordOwner(userID, traderID string, epoch int64) error {
	if h.domain == nil {
		return nil
	}
	return h.domain.RecordOwner(accountlock.Owner{
		AccountKey: h.key, DeploymentID: h.domain.DeploymentID,
		HolderUserID: userID, HolderTraderID: traderID, Epoch: epoch,
		State: accountlock.OwnerAssigned, GrantedAt: time.Now().UTC().Format(time.RFC3339),
	})
}

// release drops this process's hold. A shared hold that another live trader in
// this process still needs is left alone.
func (h *accountHold) release() {
	if h == nil || !h.created {
		return
	}
	_ = accountlock.ReleaseHeld(h.dir, h.key)
	h.created = false
}

// releaseAccountLock drops a stopped trader's hold without changing the
// environment ownership record.
func releaseAccountLock(accountKey string) {
	if accountKey == "" {
		return
	}
	dir, _ := accountlock.Dir()
	_ = accountlock.ReleaseHeld(dir, accountKey)
}

// checkAccountState reads the account as it is now, under the account lock and
// before a new holder may write. Positions are read fresh: a cached picture from
// before the previous holder stopped is not a state check.
func checkAccountState(adapter trader.Trader) (int, error) {
	if refresher, ok := adapter.(interface{ ClearPositionsCache() }); ok {
		refresher.ClearPositionsCache()
	}
	positions, err := adapter.GetPositions()
	if err != nil {
		return 0, fmt.Errorf("positions unreadable: %w", err)
	}
	return len(positions), nil
}

type restoreCandidate struct {
	cfg *store.Trader
	at  *trader.AutoTrader
}

// restoreDesiredRunning gives every trader that was flagged running a fresh
// epoch before it runs again. Identities are re-proven first so the runners of
// one real account are grouped correctly.
func (tm *TraderManager) restoreDesiredRunning(st *store.Store, candidates []restoreCandidate) {
	keys := make([]string, len(candidates))
	for i, candidate := range candidates {
		keys[i] = tm.restoreIdentity(st, candidate)
	}
	restricted := make(map[string]bool)
	for i, candidate := range candidates {
		if keys[i] == "" {
			continue
		}
		if err := tm.restoreOne(st, candidate, keys[i], restricted); err != nil {
			logger.Warnf("%s ⛔ auto-restore refused, trader left stopped: %v",
				traderLogTag(candidate.cfg.ID, candidate.cfg.Name), err)
		}
	}
}

// restoreIdentity re-proves and binds the account of one flagged trader. It
// returns "" when the trader cannot be restored.
func (tm *TraderManager) restoreIdentity(st *store.Store, candidate restoreCandidate) string {
	cfg := candidate.cfg
	ex, err := st.Exchange().GetByID(cfg.UserID, cfg.ExchangeID)
	if err != nil {
		logger.Warnf("%s ⛔ auto-restore refused: %v", traderLogTag(cfg.ID, cfg.Name), err)
		return ""
	}
	key, err := tm.VerifyAndBindAccount(context.Background(), st, ex, candidate.at.GetUnderlyingTrader())
	if err != nil {
		var execErr *ExecutionError
		if errors.As(err, &execErr) && execErr.Code == ExecutionIdentityUnsupported {
			// Without an identity capability the adapter can never be granted.
			markTraderStoppedIfRunning(st, cfg, store.TraderStopReasonAccountIdentityUnsupported)
		}
		logger.Warnf("%s ⛔ auto-restore refused, trader left stopped: %v", traderLogTag(cfg.ID, cfg.Name), err)
		return ""
	}
	return key
}

// restoreOne takes the account lock, checks the account state and either runs
// the trader under a new epoch or leaves it stopped.
func (tm *TraderManager) restoreOne(st *store.Store, candidate restoreCandidate, key string, restricted map[string]bool) error {
	cfg, at := candidate.cfg, candidate.at
	if restricted[key] {
		persistRestricted(st, cfg, key, RestrictedMultipleDesiredRunning)
		return nil
	}
	tm.execMu.Lock()
	defer tm.execMu.Unlock()

	hold, err := acquireAccountLock(key)
	if err != nil {
		logger.Errorf("⛔ account %s: execution lock unavailable, trader %s not restored: %v", key, cfg.ID, err)
		if errors.Is(err, accountlock.ErrBusy) {
			return &ExecutionError{Code: ExecutionBusy, Err: err}
		}
		return &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
	}
	keep := false
	defer func() {
		if !keep {
			hold.release()
		}
	}()
	if err := hold.checkEnvironmentOwner(); err != nil {
		logger.Warnf("⛔ account %s: environment handoff required, trader %s not restored: %v", key, cfg.ID, err)
		return err
	}
	// AC-08: an unconfirmed stop-pending mark for this account (or written
	// under unverified-<exchangeID> before identity verification) blocks the
	// restore. The old running flag is not trusted until a reliable intent
	// confirms the stop; the mark stays for the next check.
	checkKeys := []string{key}
	if unverified := unverifiedAccountKey(cfg.ExchangeID); unverified != "" && unverified != key {
		checkKeys = append(checkKeys, unverified)
	}
	for _, checkKey := range checkKeys {
		if marks, markErr := st.StopPendingMarks(checkKey); markErr != nil {
			hold.release()
			return &ExecutionError{Code: ExecutionStateUnavailable, Err: markErr}
		} else if len(marks) > 0 {
			persistRestricted(st, cfg, key, RestrictedStopPendingUnconfirmed)
			_ = st.AccountExecution().Audit(key, cfg.UserID, cfg.ID, 0, store.AccountAuditStopPending, "restore",
				fmt.Sprintf("stop-pending mark %s (%s) for run batch %d is unconfirmed", marks[0].OperationID, checkKey, marks[0].RunID))
			logger.Errorf("⛔ account %s: stop-pending mark %s (%s) for batch %d is unconfirmed; trader %s is not restored and new risk stays paused",
				key, marks[0].OperationID, checkKey, marks[0].RunID, cfg.ID)
			return &ExecutionError{Code: ExecutionStateUnavailable, Err: fmt.Errorf("stop pending: operation %s not confirmed", marks[0].OperationID)}
		}
	}
	adapter := at.GetUnderlyingTrader()
	openPositions, err := checkAccountState(adapter)
	if err != nil {
		checked := time.Now().UTC()
		_ = st.AccountExecution().Restrict(key, RestrictedStateCheckFailed, &checked, 0)
		logger.Errorf("⛔ account %s: state check failed, trader %s not restored: %v", key, cfg.ID, err)
		return &ExecutionError{Code: ExecutionStateUnavailable, Err: err}
	}
	if current, err := st.AccountExecution().Get(key); err != nil {
		return err
	} else if current != nil && current.Status == store.AccountExecutionGranted && current.TraderID != cfg.ID && tm.isLive(current.TraderID) {
		_ = st.AccountExecution().Audit(key, cfg.UserID, cfg.ID, 0, store.AccountAuditStartRejected, "restore",
			"account busy: held by trader "+current.TraderID)
		return &ExecutionError{Code: ExecutionBusy, Err: fmt.Errorf("held by trader %s", current.TraderID)}
	}
	flagged, err := st.Trader().CountDesiredRunningByAccountKey(key)
	if err != nil {
		return err
	}
	if flagged > 1 {
		restricted[key] = true
		checked := time.Now().UTC()
		if err := st.AccountExecution().Restrict(key, RestrictedMultipleDesiredRunning, &checked, openPositions); err != nil {
			return err
		}
		persistRestricted(st, cfg, key, RestrictedMultipleDesiredRunning)
		logger.Errorf("⛔ account %s: %d traders are flagged running; the account is restricted, nobody was started, new risk is paused", key, flagged)
		return nil
	}
	grant, err := tm.grantUnderLock(st, cfg, key, openPositions)
	if err != nil {
		return err
	}
	authority := st.AccountExecution().Authority(grant)
	// The batch is persisted before the loop runs. A failed persist hands the
	// grant back, so a restored trader never runs without a recorded batch.
	if err := st.Trader().MarkStarted(cfg.UserID, cfg.ID); err != nil {
		_ = authority.Revoke("restore_persist_failed")
		return err
	}
	if restored, err := st.Trader().GetByID(cfg.ID); err == nil && restored != nil {
		tm.clearConfirmedStopMarks(st, cfg.UserID, key, restored)
	}
	if err := hold.recordOwner(cfg.UserID, cfg.ID, grant.Epoch); err != nil {
		_ = authority.Revoke("environment_record_failed")
		logger.Errorf("⛔ account %s: environment ownership not recorded, trader %s not restored: %v", key, cfg.ID, err)
		return &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
	}
	if row, err := st.Trader().GetByID(cfg.ID); err == nil && row != nil {
		at.SetRunBatch(row.RunID)
	}
	if bearer, ok := adapter.(types.ExecutionAuthorityBearer); ok {
		bearer.SetExecutionAuthority(authority)
	}
	tm.setAuthority(cfg.ID, authority)
	logger.Infof("%s 🔄 Auto-restored with account epoch %d", traderLogTag(cfg.ID, cfg.Name), grant.Epoch)
	keep = true
	go tm.runGranted(st, cfg, at, authority)
	return nil
}

// persistRestricted records on the trader row why its account is restricted, so
// the workspace can show it and recovery can act on it. The desire is kept.
func persistRestricted(st *store.Store, cfg *store.Trader, key, fallback string) {
	reason := fallback
	if row, err := st.AccountExecution().Get(key); err == nil && row != nil && row.RestrictedReason != "" {
		reason = row.RestrictedReason
	}
	if err := st.Trader().MarkRestricted(cfg.UserID, cfg.ID, reason); err != nil {
		logger.Warnf("⚠️ Failed to persist the restricted state for trader %s: %v", cfg.ID, err)
	}
}

// runGranted runs a restored trader and revokes its exact grant when the loop returns.
func (tm *TraderManager) runGranted(st *store.Store, cfg *store.Trader, at *trader.AutoTrader, authority *store.ExecutionAuthority) {
	if err := at.Run(); err != nil {
		logger.Warnf("%s runtime error: %v", traderLogTag(cfg.ID, cfg.Name), err)
		if st != nil {
			_ = st.Trader().MarkStopped(cfg.UserID, cfg.ID, store.TraderStopReasonRuntimeError+": "+err.Error())
		}
	}
	if err := tm.RevokeAuthority(authority, cfg.ID, "run_exited"); err != nil {
		logger.Warnf("⚠️ Failed to revoke execution of trader %s: %v", cfg.ID, err)
	}
}
