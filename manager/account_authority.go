package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"nofx/accountlock"
	"nofx/logger"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
	"os"
	"path/filepath"
	"sort"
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
	ExecutionHandoverRequired    = "HANDOVER_REQUIRED"
)

// Reasons an account is left restricted.
const (
	RestrictedMultipleDesiredRunning = "multiple_desired_running"
	RestrictedStateCheckFailed       = "state_check_failed"
)

// ExecutionError refuses an autonomous start with a stable code. Occupant is
// set only when the caller may see who holds the account.
type ExecutionError struct {
	Code            string
	Err             error
	Occupant        *store.AccountOccupant
	OwnerDeployment string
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
	return tm.acquireExecution(ctx, st, cfg, at, false)
}

// AcquireExecutionIfFlat is AcquireExecution for empty-body starts: after
// taking the account lock and reading live positions, it refuses to grant
// when any open position exists so handover review cannot be bypassed.
func (tm *TraderManager) AcquireExecutionIfFlat(ctx context.Context, st *store.Store, cfg *store.Trader, at *trader.AutoTrader) (*store.ExecutionAuthority, error) {
	return tm.acquireExecution(ctx, st, cfg, at, true)
}

func (tm *TraderManager) acquireExecution(ctx context.Context, st *store.Store, cfg *store.Trader, at *trader.AutoTrader, requireFlat bool) (*store.ExecutionAuthority, error) {
	key, adapter, err := tm.verifyBoundAccount(ctx, st, cfg, at)
	if err != nil {
		return nil, err
	}

	var keeperDones []chan struct{}
	defer func() { waitKeeperDones(keeperDones) }()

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
	if requireFlat && openPositions > 0 {
		hold.release()
		return nil, &ExecutionError{
			Code: ExecutionHandoverRequired,
			Err:  fmt.Errorf("account has %d open position(s); handover confirmation required", openPositions),
		}
	}
	grant, err := tm.grantUnderLock(st, cfg, key, openPositions)
	if err != nil {
		hold.release()
		return nil, err
	}
	if err := hold.recordOwner(cfg.UserID, cfg.ID, grant.Epoch); err != nil {
		_ = tm.revokeAuthorityLocked(st.AccountExecution().Authority(grant), cfg.ID, "environment_record_failed")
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
	at.SetAccountKey(key)
	keeperDones = tm.stopAccountKeepers(key)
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

	var keeperDones []chan struct{}
	defer func() { waitKeeperDones(keeperDones) }()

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
	prevOwner, prevOwnerExisted, err := hold.readOwner()
	if err != nil {
		hold.release()
		return nil, &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
	}
	ownerWritten := false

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
		if err := apply(tx, key, openPositions); err != nil {
			return err
		}
		if err := hold.recordOwner(cfg.UserID, cfg.ID, grant.Epoch); err != nil {
			logger.Errorf("⛔ account %s: environment ownership not recorded, trader %s not granted: %v", key, cfg.ID, err)
			return &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
		}
		ownerWritten = true
		return nil
	})
	if err != nil && ownerWritten {
		hold.restoreOwner(prevOwner, prevOwnerExisted)
	}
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

	authority := st.AccountExecution().Authority(grant)
	at.SetAccountKey(key)
	keeperDones = tm.stopAccountKeepers(key)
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
// never revokes a newer instance of the same trader. It serializes with
// AcquireExecution, StartHandover and restoreOne on execMu so a concurrent
// start can never lose its kernel flock to an exiting older holder.
func (tm *TraderManager) RevokeAuthority(authority *store.ExecutionAuthority, traderID, reason string) error {
	if authority == nil {
		return nil
	}
	tm.execMu.Lock()
	defer tm.execMu.Unlock()
	return tm.revokeAuthorityLocked(authority, traderID, reason)
}

func (tm *TraderManager) revokeAuthorityLocked(authority *store.ExecutionAuthority, traderID, reason string) error {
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

// LiveAuthorityTraderID returns a live in-process authority holder trader ID
// for accountKey (excluding excludeTraderID), or "" when none is live. It is a
// read-only hint for proposal warnings; authoritative exclusivity is still
// enforced under file lock and DB transaction by AcquireExecution.
func (tm *TraderManager) LiveAuthorityTraderID(accountKey, excludeTraderID string) string {
	if tm == nil || accountKey == "" {
		return ""
	}
	type holderCandidate struct {
		id        string
		authority *store.ExecutionAuthority
	}
	tm.mu.RLock()
	candidates := make([]holderCandidate, 0, len(tm.authorities))
	for id, authority := range tm.authorities {
		if id != excludeTraderID && authority != nil && authority.AccountKey() == accountKey {
			candidates = append(candidates, holderCandidate{id: id, authority: authority})
		}
	}
	tm.mu.RUnlock()
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].id < candidates[j].id })
	for _, c := range candidates {
		if c.authority.Valid() {
			return c.id
		}
	}
	return ""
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
	return checkDomainOwner(h.domain, h.key)
}

// checkDomainOwner is the shared read-only environment-ownership verdict used
// by both execution grants and precheck hints. It never takes flock or writes files.
func checkDomainOwner(domain *accountlock.Domain, key string) error {
	if domain == nil {
		return nil
	}
	if err := domain.CheckOwner(key); err != nil {
		if errors.Is(err, accountlock.ErrHandoffRequired) {
			return &ExecutionError{
				Code:            ExecutionHandoffRequired,
				Err:             err,
				OwnerDeployment: bestEffortOwnerDeployment(domain, key),
			}
		}
		return &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
	}
	return nil
}

// bestEffortOwnerDeployment reads the environment an account belongs to (or is
// being handed off to) for user-facing messages. A failed supplementary read
// never downgrades an already-decided handoff refusal.
func bestEffortOwnerDeployment(domain *accountlock.Domain, key string) string {
	owner, err := domain.Owner(key)
	if err != nil || owner == nil {
		return ""
	}
	switch owner.State {
	case accountlock.OwnerAssigned:
		dep := strings.TrimSpace(owner.DeploymentID)
		if dep != "" && dep != domain.DeploymentID {
			return dep
		}
	case accountlock.OwnerReleased:
		raw, readErr := os.ReadFile(filepath.Join(domain.Dir, accountlock.OwnersDir, key+".handoff.json"))
		if readErr != nil {
			return ""
		}
		var handoff struct {
			To string `json:"to"`
		}
		if json.Unmarshal(raw, &handoff) != nil {
			return ""
		}
		to := strings.TrimSpace(handoff.To)
		if to != "" && to != domain.DeploymentID {
			return to
		}
	}
	return ""
}

// CheckEnvironmentAssignment is a pure read-only check of environment ownership
// on a configured shared execution volume. Unlike accountlock.Open it never
// registers a deployment or writes any file on the volume.
func CheckEnvironmentAssignment(accountKey string) error {
	key := strings.TrimSpace(accountKey)
	volume, configured := accountlock.SharedVolume()
	if key == "" || !configured {
		return nil
	}
	deploymentID := strings.TrimSpace(os.Getenv("NOFX_DEPLOYMENT_ID"))
	if deploymentID == "" {
		return &ExecutionError{Code: ExecutionLockUnavailable,
			Err: errors.New("deployment id is required on shared execution volume")}
	}
	marker, err := accountlock.ReadMarker(volume)
	if err != nil {
		return &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
	}
	// Mirror RegisterDeployment's consistency check read-only: never register or write files.
	regPath := filepath.Join(volume, accountlock.DeploymentsDir, deploymentID+".json")
	if raw, readErr := os.ReadFile(regPath); readErr == nil {
		var reg accountlock.Deployment
		if json.Unmarshal(raw, &reg) != nil || reg.DeploymentID != deploymentID || reg.VolumeID != marker.VolumeID {
			return &ExecutionError{Code: ExecutionLockUnavailable,
				Err: fmt.Errorf("deployment record %s does not match volume marker", regPath)}
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return &ExecutionError{Code: ExecutionLockUnavailable, Err: readErr}
	}
	domain := &accountlock.Domain{Dir: volume, DeploymentID: deploymentID, Marker: marker}
	return checkDomainOwner(domain, key)
}

// beforeRecordOwner is a test seam run immediately before writing the
// environment ownership record so rollback paths can be exercised reliably.
var beforeRecordOwner func(accountKey string) error

// recordOwner persists the environment assignment before the holder may write.
func (h *accountHold) recordOwner(userID, traderID string, epoch int64) error {
	if h.domain == nil {
		return nil
	}
	if beforeRecordOwner != nil {
		if err := beforeRecordOwner(h.key); err != nil {
			return err
		}
	}
	return h.domain.RecordOwner(accountlock.Owner{
		AccountKey: h.key, DeploymentID: h.domain.DeploymentID,
		HolderUserID: userID, HolderTraderID: traderID, Epoch: epoch,
		State: accountlock.OwnerAssigned, GrantedAt: time.Now().UTC().Format(time.RFC3339),
	})
}

func (h *accountHold) readOwner() (*accountlock.Owner, bool, error) {
	if h == nil || h.domain == nil {
		return nil, false, nil
	}
	owner, err := h.domain.Owner(h.key)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return owner, owner != nil, nil
}

func (h *accountHold) restoreOwner(prev *accountlock.Owner, existed bool) {
	if h == nil || h.domain == nil {
		return
	}
	if !existed {
		_ = os.Remove(filepath.Join(h.domain.Dir, accountlock.OwnersDir, h.key+".json"))
		return
	}
	if prev != nil {
		_ = h.domain.RecordOwner(*prev)
	}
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

// restoreDesiredRunning runs the fixed 6-step recovery sequence (AC-01) for
// every trader flagged desired_state=running:
// 1 lock_epoch -> 2 identity_verified -> 3 intent_and_version_loaded ->
// 4 reconciled -> 5 protection_restored -> 6 ready.
func (tm *TraderManager) restoreDesiredRunning(st *store.Store, candidates []restoreCandidate) {
	restricted := make(map[string]bool)
	for _, candidate := range candidates {
		if candidate.cfg != nil && candidate.cfg.DesiredState == store.TraderDesiredStopped {
			tm.ensureStoppedKeeperIfNeeded(st, candidate.cfg)
			continue
		}
		if err := tm.restoreOne(st, candidate, restricted); err != nil {
			logger.Warnf("%s ⛔ auto-restore refused, trader left stopped: %v",
				traderLogTag(candidate.cfg.ID, candidate.cfg.Name), err)
		}
	}
}

// restoreOne executes the fixed recovery sequence for one trader. Write
// authority stays deny-by-default until step 6 completes and confirms the
// user still wants this trader running.
func (tm *TraderManager) restoreOne(st *store.Store, candidate restoreCandidate, restricted map[string]bool) error {
	cfg, at := candidate.cfg, candidate.at
	seq := NewRecoverySequence()

	ex, err := st.Exchange().GetByID(cfg.UserID, cfg.ExchangeID)
	if err != nil {
		tm.recordRestrictedRecovery(st, cfg, "", nextRecoveryEpoch(st, cfg.ID, ""), ExecutionIdentityUnverified)
		return fmt.Errorf("load exchange %s: %w", cfg.ExchangeID, err)
	}
	previousKey := strings.TrimSpace(ex.AccountKey)
	lockKey := previousKey
	if lockKey == "" {
		lockKey = unverifiedAccountKey(ex.ID)
	}

	var keeperDones []chan struct{}
	defer func() { waitKeeperDones(keeperDones) }()

	tm.execMu.Lock()
	defer tm.execMu.Unlock()

	// Step 1: lock account & allocate a monotonic recovery epoch fence (no write grant yet).
	hold, err := acquireAccountLock(lockKey)
	if err != nil {
		logger.Errorf("⛔ account %s: execution lock unavailable, trader %s not restored: %v", lockKey, cfg.ID, err)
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
	if previousKey != "" {
		if err := hold.checkEnvironmentOwner(); err != nil {
			logger.Warnf("⛔ account %s: environment handoff required, trader %s not restored: %v", previousKey, cfg.ID, err)
			return err
		}
	}
	epoch := nextRecoveryEpoch(st, cfg.ID, previousKey)
	if err := seq.Advance(store.RecoveryPhaseLockEpoch); err != nil {
		return err
	}
	_, _ = st.Recovery().AdvancePhase(cfg.ID, cfg.UserID, previousKey, epoch, store.RecoveryPhaseLockEpoch, store.RecoveryStatePatch{
		DesiredState:       cfg.DesiredState,
		RuntimeStatus:      store.TraderRuntimeRecovering,
		RunStrategyID:      cfg.RunStrategyID,
		RunStrategyVersion: cfg.RunStrategyVersion,
	})

	// Step 2: fresh signed identity re-verification before any write authority.
	adapter := at.GetUnderlyingTrader()
	key, err := tm.VerifyAndBindAccount(context.Background(), st, ex, adapter)
	if err != nil {
		reason := ExecutionIdentityUnverified
		var execErr *ExecutionError
		if errors.As(err, &execErr) {
			reason = execErr.Code
		}
		if reason == ExecutionIdentityUnsupported {
			markTraderStoppedIfRunning(st, cfg, store.TraderStopReasonAccountIdentityUnsupported)
		}
		tm.recordRestrictedRecovery(st, cfg, previousKey, epoch, reason)
		return err
	}
	if lockKey != key {
		hold.release()
		hold, err = acquireAccountLock(key)
		if err != nil {
			logger.Errorf("⛔ account %s: execution lock unavailable, trader %s not restored: %v", key, cfg.ID, err)
			if errors.Is(err, accountlock.ErrBusy) {
				return &ExecutionError{Code: ExecutionBusy, Err: err}
			}
			return &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
		}
		if err := hold.checkEnvironmentOwner(); err != nil {
			logger.Warnf("⛔ account %s: environment handoff required, trader %s not restored: %v", key, cfg.ID, err)
			return err
		}
		if next := nextRecoveryEpoch(st, cfg.ID, key); next > epoch {
			epoch = next
			_, _ = st.Recovery().AdvancePhase(cfg.ID, cfg.UserID, key, epoch, store.RecoveryPhaseLockEpoch, store.RecoveryStatePatch{
				DesiredState:       cfg.DesiredState,
				RuntimeStatus:      store.TraderRuntimeRecovering,
				RunStrategyID:      cfg.RunStrategyID,
				RunStrategyVersion: cfg.RunStrategyVersion,
			})
		}
	}
	if previousKey != "" && previousKey != key {
		// Identity changed: old grants are revoked by bindAccountKey; treat the
		// new account separately and never carry history or start old batch.
		_ = st.Trader().MarkRestricted(cfg.UserID, cfg.ID, RestrictedAccountIdentityChanged)
		tm.recordRestrictedRecovery(st, cfg, key, epoch, RestrictedAccountIdentityChanged)
		logger.Warnf("%s ⛔ account identity changed (%s -> %s); treated as a new account and left restricted",
			traderLogTag(cfg.ID, cfg.Name), previousKey, key)
		return nil
	}
	if err := seq.Advance(store.RecoveryPhaseIdentityVerified); err != nil {
		return err
	}
	_, _ = st.Recovery().AdvancePhase(cfg.ID, cfg.UserID, key, epoch, store.RecoveryPhaseIdentityVerified, store.RecoveryStatePatch{
		DesiredState:       cfg.DesiredState,
		RuntimeStatus:      store.TraderRuntimeRecovering,
		RunStrategyID:      cfg.RunStrategyID,
		RunStrategyVersion: cfg.RunStrategyVersion,
	})

	// Step 3: re-read fresh desired state, binding, original running version, model auth and conflicts.
	freshRow, err := st.Trader().GetByID(cfg.ID)
	if err != nil {
		return err
	}
	if freshRow == nil || freshRow.DesiredState != store.TraderDesiredRunning {
		if freshRow != nil {
			_, _ = st.Recovery().AdvancePhase(cfg.ID, cfg.UserID, key, epoch, store.RecoveryPhaseStoppedOnly, store.RecoveryStatePatch{
				DesiredState:       store.TraderDesiredStopped,
				RuntimeStatus:      store.TraderRuntimeStopped,
				RunStrategyID:      freshRow.RunStrategyID,
				RunStrategyVersion: freshRow.RunStrategyVersion,
				Reason:             freshRow.Reason,
				SetRestrictions:    true,
			})
			tm.ensureStoppedKeeperIfNeededLocked(st, freshRow)
		}
		return nil
	}

	checkKeys := []string{key}
	if unverified := unverifiedAccountKey(freshRow.ExchangeID); unverified != "" && unverified != key {
		checkKeys = append(checkKeys, unverified)
	}
	for _, checkKey := range checkKeys {
		if marks, markErr := st.StopPendingMarks(checkKey); markErr != nil {
			return &ExecutionError{Code: ExecutionStateUnavailable, Err: markErr}
		} else if len(marks) > 0 {
			persistRestricted(st, freshRow, key, RestrictedStopPendingUnconfirmed)
			tm.recordRestrictedRecovery(st, freshRow, key, epoch, RestrictedStopPendingUnconfirmed)
			_ = st.AccountExecution().Audit(key, freshRow.UserID, freshRow.ID, 0, store.AccountAuditStopPending, "restore",
				fmt.Sprintf("stop-pending mark %s (%s) for run batch %d is unconfirmed", marks[0].OperationID, checkKey, marks[0].RunID))
			logger.Errorf("⛔ account %s: stop-pending mark %s (%s) for batch %d is unconfirmed; trader %s is not restored and new risk stays paused",
				key, marks[0].OperationID, checkKey, marks[0].RunID, freshRow.ID)
			return &ExecutionError{Code: ExecutionStateUnavailable, Err: fmt.Errorf("stop pending: operation %s not confirmed", marks[0].OperationID)}
		}
	}

	if freshRow.RunStrategyVersion <= 0 {
		_ = st.Trader().MarkRestricted(freshRow.UserID, freshRow.ID, RestrictedStrategyVersionUnproven)
		tm.recordRestrictedRecovery(st, freshRow, key, epoch, RestrictedStrategyVersionUnproven)
		_, _ = st.Recovery().UpsertOpenConflict(&store.RecoveryConflict{
			AccountKey:             key,
			UserID:                 freshRow.UserID,
			ConflictKind:           store.RecoveryConflictVersionUnverified,
			Reason:                 RestrictedStrategyVersionUnproven,
			Impact:                 freshRow.ID + ":new_risk",
			AutonomousWritesPaused: true,
			CandidateTraderIDs:     []string{freshRow.ID},
		})
		return nil
	}
	if _, snapErr := st.Strategy().RunSnapshot(freshRow.UserID, freshRow.RunStrategyID, freshRow.RunStrategyVersion); snapErr != nil {
		_ = st.Trader().MarkRestricted(freshRow.UserID, freshRow.ID, RestrictedStrategyVersionUnproven)
		tm.recordRestrictedRecovery(st, freshRow, key, epoch, RestrictedStrategyVersionUnproven)
		_, _ = st.Recovery().UpsertOpenConflict(&store.RecoveryConflict{
			AccountKey:             key,
			UserID:                 freshRow.UserID,
			ConflictKind:           store.RecoveryConflictVersionUnverified,
			Reason:                 RestrictedStrategyVersionUnproven,
			Impact:                 freshRow.ID + ":new_risk",
			AutonomousWritesPaused: true,
			CandidateTraderIDs:     []string{freshRow.ID},
		})
		return nil
	}
	adopted := at.AdoptedStrategy()
	if adopted.Version != freshRow.RunStrategyVersion || (freshRow.RunStrategyID != "" && adopted.ID != freshRow.RunStrategyID) {
		_ = st.Trader().MarkRestricted(freshRow.UserID, freshRow.ID, RestrictedStrategyVersionMismatch)
		tm.recordRestrictedRecovery(st, freshRow, key, epoch, RestrictedStrategyVersionMismatch)
		return nil
	}

	if modelReason, modelErr := verifyModelAuthorized(st, freshRow, at.ModelID(), at.ModelRevision()); modelErr != nil {
		if modelReason == store.TraderStopReasonModelDisabled || modelReason == store.TraderStopReasonModelMissing {
			markTraderStoppedIfRunning(st, freshRow, modelReason)
		} else {
			_ = st.Trader().MarkRestricted(freshRow.UserID, freshRow.ID, modelReason)
		}
		tm.recordRestrictedRecovery(st, freshRow, key, epoch, modelReason)
		return modelErr
	}

	if current, err := st.AccountExecution().Get(key); err != nil {
		return err
	} else if current != nil && current.Status == store.AccountExecutionGranted && current.TraderID != freshRow.ID && tm.isLive(current.TraderID) {
		_ = st.AccountExecution().Audit(key, freshRow.UserID, freshRow.ID, 0, store.AccountAuditStartRejected, "restore",
			"account busy: held by trader "+current.TraderID)
		return &ExecutionError{Code: ExecutionBusy, Err: fmt.Errorf("held by trader %s", current.TraderID)}
	}
	if restricted[key] {
		persistRestricted(st, freshRow, key, RestrictedMultipleDesiredRunning)
		tm.recordRestrictedRecovery(st, freshRow, key, epoch, RestrictedMultipleDesiredRunning)
		return nil
	}
	flagged, err := st.Trader().CountDesiredRunningByAccountKey(key)
	if err != nil {
		return err
	}
	if flagged > 1 {
		restricted[key] = true
		checked := time.Now().UTC()
		openPos := 0
		if count, posErr := checkAccountState(adapter); posErr == nil {
			openPos = count
		}
		if err := st.AccountExecution().Restrict(key, RestrictedMultipleDesiredRunning, &checked, openPos); err != nil {
			return err
		}
		ownerCandidates, _ := desiredRunningTraderIDsOnAccount(st, freshRow.UserID, key)
		if len(ownerCandidates) == 0 {
			ownerCandidates = []string{freshRow.ID}
		}
		_, _ = st.Recovery().UpsertOpenConflict(&store.RecoveryConflict{
			AccountKey:             key,
			UserID:                 freshRow.UserID,
			ConflictKind:           store.RecoveryConflictMultipleDesiredRunning,
			Reason:                 RestrictedMultipleDesiredRunning,
			Impact:                 key + ":new_risk",
			AutonomousWritesPaused: true,
			CandidateTraderIDs:     ownerCandidates,
		})
		for _, cid := range ownerCandidates {
			if row, rErr := st.Trader().GetByID(cid); rErr == nil && row != nil {
				persistRestricted(st, row, key, RestrictedMultipleDesiredRunning)
				tm.recordRestrictedRecovery(st, row, key, nextRecoveryEpoch(st, row.ID, key), RestrictedMultipleDesiredRunning)
			}
		}
		logger.Errorf("⛔ account %s: %d traders are flagged running; the account is restricted, nobody was started, new risk is paused", key, flagged)
		return nil
	}
	if err := seq.Advance(store.RecoveryPhaseIntentAndVersionLoaded); err != nil {
		return err
	}
	_, _ = st.Recovery().AdvancePhase(freshRow.ID, freshRow.UserID, key, epoch, store.RecoveryPhaseIntentAndVersionLoaded, store.RecoveryStatePatch{
		DesiredState:       freshRow.DesiredState,
		RuntimeStatus:      store.TraderRuntimeRecovering,
		RunStrategyID:      freshRow.RunStrategyID,
		RunStrategyVersion: freshRow.RunStrategyVersion,
	})

	// Step 4: reconcile unfinished protection replacements and pending intents before slow history sync.
	reconcileHook, historySyncHook := tm.getRecoveryHooks()
	unboundedPending := false
	err = trader.RunRecoveryReconcileProtectionFirst(
		context.Background(),
		func(ctx context.Context) error {
			posReader, hasPos := adapter.(trader.RecoveryPositionReader)
			protReader, hasProt := adapter.(trader.RecoveryProtectionReader)
			if hasPos && hasProt {
				outcomes, replErr := trader.ReconcileProtectionReplacements(ctx, st, key, posReader, protReader, nil)
				if replErr != nil {
					return replErr
				}
				for _, out := range outcomes {
					if out.Action == "unhandled_missing" || out.Action == "position_mismatch" {
						unboundedPending = true
					}
				}
			}
			pending, pendErr := st.ExecutionIntent().ListPendingVerification(key)
			if pendErr != nil {
				return pendErr
			}
			for _, intent := range pending {
				if !intent.RiskBounded {
					unboundedPending = true
					break
				}
			}
			if reconcileHook != nil {
				// Release execMu around the test hook so a synchronous StopTrader
				// simulating a concurrent user stop can serialize its keeper start.
				func() {
					tm.execMu.Unlock()
					defer tm.execMu.Lock()
					reconcileHook(freshRow.ID)
				}()
			}
			return nil
		},
		func(ctx context.Context) error {
			if historySyncHook != nil {
				return historySyncHook(ctx, freshRow.ID)
			}
			return nil
		},
	)
	if err != nil {
		checked := time.Now().UTC()
		_ = st.AccountExecution().Restrict(key, RestrictedStateCheckFailed, &checked, 0)
		persistRestricted(st, freshRow, key, RestrictedStateCheckFailed)
		tm.recordRestrictedRecovery(st, freshRow, key, epoch, RestrictedStateCheckFailed)
		return &ExecutionError{Code: ExecutionStateUnavailable, Err: err}
	}
	if err := seq.Advance(store.RecoveryPhaseReconciled); err != nil {
		return err
	}
	_, _ = st.Recovery().AdvancePhase(freshRow.ID, freshRow.UserID, key, epoch, store.RecoveryPhaseReconciled, store.RecoveryStatePatch{
		DesiredState:       freshRow.DesiredState,
		RuntimeStatus:      store.TraderRuntimeRecovering,
		RunStrategyID:      freshRow.RunStrategyID,
		RunStrategyVersion: freshRow.RunStrategyVersion,
	})

	// Check mid-recovery stop right after reconciliation before probing protection/granting.
	latestRow, err := st.Trader().GetByID(freshRow.ID)
	if err != nil {
		return err
	}
	if latestRow == nil || latestRow.DesiredState != store.TraderDesiredRunning || latestRow.RunID != freshRow.RunID {
		if latestRow != nil {
			_, _ = st.Recovery().AdvancePhase(latestRow.ID, latestRow.UserID, key, epoch, store.RecoveryPhaseStoppedOnly, store.RecoveryStatePatch{
				DesiredState:       store.TraderDesiredStopped,
				RuntimeStatus:      store.TraderRuntimeStopped,
				RunStrategyID:      latestRow.RunStrategyID,
				RunStrategyVersion: latestRow.RunStrategyVersion,
				Reason:             latestRow.Reason,
				SetRestrictions:    true,
			})
			tm.ensureStoppedKeeperIfNeededLocked(st, latestRow)
		}
		logger.Infof("%s ⏹ user stop won mid-recovery; keeping stopped", traderLogTag(freshRow.ID, freshRow.Name))
		return nil
	}

	if unboundedPending {
		checked := time.Now().UTC()
		_ = st.AccountExecution().Restrict(key, RestrictedPendingVerificationUnbound, &checked, 0)
		persistRestricted(st, latestRow, key, RestrictedPendingVerificationUnbound)
		tm.recordRestrictedRecovery(st, latestRow, key, epoch, RestrictedPendingVerificationUnbound)
		return &ExecutionError{Code: ExecutionStateUnavailable, Err: errors.New("unbounded pending verification pauses new risk")}
	}

	// Step 5: verify live account state and protection readiness before granting decisions.
	openPositions, err := checkAccountState(adapter)
	if err != nil {
		checked := time.Now().UTC()
		_ = st.AccountExecution().Restrict(key, RestrictedStateCheckFailed, &checked, 0)
		persistRestricted(st, latestRow, key, RestrictedStateCheckFailed)
		tm.recordRestrictedRecovery(st, latestRow, key, epoch, RestrictedStateCheckFailed)
		logger.Errorf("⛔ account %s: state check failed, trader %s not restored: %v", key, latestRow.ID, err)
		return &ExecutionError{Code: ExecutionStateUnavailable, Err: err}
	}
	if err := seq.Advance(store.RecoveryPhaseProtectionRestored); err != nil {
		return err
	}
	_, _ = st.Recovery().AdvancePhase(latestRow.ID, latestRow.UserID, key, epoch, store.RecoveryPhaseProtectionRestored, store.RecoveryStatePatch{
		DesiredState:       latestRow.DesiredState,
		RuntimeStatus:      store.TraderRuntimeRecovering,
		RunStrategyID:      latestRow.RunStrategyID,
		RunStrategyVersion: latestRow.RunStrategyVersion,
	})

	// Step 6: final stop/mark/model check, then grant epoch and resume decisions.
	finalRow, err := st.Trader().GetByID(latestRow.ID)
	if err != nil {
		return err
	}
	if finalRow == nil || finalRow.DesiredState != store.TraderDesiredRunning || finalRow.RunID != freshRow.RunID {
		if finalRow != nil {
			_, _ = st.Recovery().AdvancePhase(finalRow.ID, finalRow.UserID, key, epoch, store.RecoveryPhaseStoppedOnly, store.RecoveryStatePatch{
				DesiredState:       store.TraderDesiredStopped,
				RuntimeStatus:      store.TraderRuntimeStopped,
				RunStrategyID:      finalRow.RunStrategyID,
				RunStrategyVersion: finalRow.RunStrategyVersion,
				Reason:             finalRow.Reason,
				SetRestrictions:    true,
			})
			tm.ensureStoppedKeeperIfNeededLocked(st, finalRow)
		}
		return nil
	}
	for _, checkKey := range checkKeys {
		if marks, markErr := st.StopPendingMarks(checkKey); markErr != nil {
			return &ExecutionError{Code: ExecutionStateUnavailable, Err: markErr}
		} else if len(marks) > 0 {
			persistRestricted(st, finalRow, key, RestrictedStopPendingUnconfirmed)
			tm.recordRestrictedRecovery(st, finalRow, key, epoch, RestrictedStopPendingUnconfirmed)
			return &ExecutionError{Code: ExecutionStateUnavailable, Err: fmt.Errorf("stop pending: operation %s not confirmed", marks[0].OperationID)}
		}
	}
	if modelReason, modelErr := verifyModelAuthorized(st, finalRow, at.ModelID(), at.ModelRevision()); modelErr != nil {
		if modelReason == store.TraderStopReasonModelDisabled || modelReason == store.TraderStopReasonModelMissing {
			markTraderStoppedIfRunning(st, finalRow, modelReason)
		} else {
			_ = st.Trader().MarkRestricted(finalRow.UserID, finalRow.ID, modelReason)
		}
		tm.recordRestrictedRecovery(st, finalRow, key, epoch, modelReason)
		return modelErr
	}
	if current, err := st.AccountExecution().Get(key); err != nil {
		return err
	} else if current != nil && current.Status == store.AccountExecutionGranted && current.TraderID != finalRow.ID && tm.isLive(current.TraderID) {
		_ = st.AccountExecution().Audit(key, finalRow.UserID, finalRow.ID, 0, store.AccountAuditStartRejected, "restore",
			"account busy: held by trader "+current.TraderID)
		return &ExecutionError{Code: ExecutionBusy, Err: fmt.Errorf("held by trader %s", current.TraderID)}
	}
	takeover, err := tm.takeoverUnderLock(st, finalRow, key)
	if err != nil {
		return err
	}
	prevOwner, prevOwnerExisted, err := hold.readOwner()
	if err != nil {
		return &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
	}
	ownerWritten := false
	var (
		grant    *store.AccountExecution
		busy     *store.AccountBusyError
		restored *store.Trader
	)
	err = st.GormDB().Transaction(func(tx *gorm.DB) error {
		var grantErr error
		grant, _, busy, grantErr = store.NewAccountExecutionStore(tx).GrantTx(tx, key, finalRow.UserID, finalRow.ID,
			takeover, time.Now().UTC(), openPositions)
		if grantErr != nil {
			return grantErr
		}
		if busy != nil {
			return busy
		}
		if err := store.NewTraderStore(tx).MarkStarted(finalRow.UserID, finalRow.ID); err != nil {
			return err
		}
		restored, err = store.NewTraderStore(tx).GetByID(finalRow.ID)
		if err != nil {
			return err
		}
		if err := hold.recordOwner(finalRow.UserID, finalRow.ID, grant.Epoch); err != nil {
			logger.Errorf("⛔ account %s: environment ownership not recorded, trader %s not restored: %v", key, finalRow.ID, err)
			return &ExecutionError{Code: ExecutionLockUnavailable, Err: err}
		}
		ownerWritten = true
		return nil
	})
	if err != nil && ownerWritten {
		hold.restoreOwner(prevOwner, prevOwnerExisted)
	}
	if busy != nil {
		_ = st.AccountExecution().Audit(key, finalRow.UserID, finalRow.ID, 0, store.AccountAuditStartRejected, "restore",
			"account busy: held by trader "+busy.Occupant.TraderID)
		var occupant *store.AccountOccupant
		if busy.Occupant.UserID == finalRow.UserID {
			occupant = &busy.Occupant
		}
		return &ExecutionError{Code: ExecutionBusy, Err: busy, Occupant: occupant}
	}
	if err != nil {
		return err
	}
	authority := st.AccountExecution().Authority(grant)
	if restored != nil {
		tm.clearConfirmedStopMarks(st, finalRow.UserID, key, restored)
		at.SetRunBatch(restored.RunID)
	}
	at.SetAccountKey(key)
	keeperDones = tm.stopAccountKeepers(key)
	if bearer, ok := adapter.(types.ExecutionAuthorityBearer); ok {
		bearer.SetExecutionAuthority(authority)
	}
	tm.setAuthority(finalRow.ID, authority)
	if err := seq.Advance(store.RecoveryPhaseReady); err != nil {
		_ = authority.Revoke("recovery_order_violation")
		return err
	}
	_, _ = st.Recovery().AdvancePhase(finalRow.ID, finalRow.UserID, key, epoch, store.RecoveryPhaseReady, store.RecoveryStatePatch{
		DesiredState:       store.TraderDesiredRunning,
		RuntimeStatus:      store.TraderRuntimeRunning,
		RunStrategyID:      finalRow.RunStrategyID,
		RunStrategyVersion: finalRow.RunStrategyVersion,
		SetRestrictions:    true,
	})
	logger.Infof("%s 🔄 Auto-restored with account epoch %d", traderLogTag(finalRow.ID, finalRow.Name), grant.Epoch)
	keep = true
	at.PrepareStart()
	go tm.runGranted(st, finalRow, at, authority)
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
