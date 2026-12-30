package trader

// ExecutionCoordinator is the single send edge of every trading action. It
// owns the ordered lock registry (account -> trader -> position -> operation),
// prepares the durable intent, re-checks the epoch and the lifecycle revision
// immediately before the conditional commit, and hands the committed intent to
// exactly one sender. A stop or a manual write wins over a prepared autonomous
// decision; an unproven send outcome is recorded and never resent.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"nofx/store"
)

// DefaultLockWait bounds every lock acquisition, so an inverted caller can
// never deadlock the process.
const DefaultLockWait = 2 * time.Second

var (
	// ErrLockTimeout reports a bounded wait that expired before every lock
	// was acquired. The caller keeps its work unstarted.
	ErrLockTimeout = errors.New("execution lock wait timed out")
	// ErrPendingIntentConflict reports a new action on a symbol whose earlier
	// intent is still pending verification (H5a/H5b).
	ErrPendingIntentConflict = errors.New("a pending execution intent conflicts with this action")
)

// LockKey is one entry of the global lock order.
type LockKey struct {
	kind int
	key  string
}

const (
	lockKindAccount = iota
	lockKindTrader
	lockKindPosition
	lockKindOperation
)

// AccountLock keys the account-level mutex.
func AccountLock(accountKey string) LockKey {
	return LockKey{kind: lockKindAccount, key: strings.TrimSpace(accountKey)}
}

// TraderLock keys the trader-level mutex.
func TraderLock(traderID string) LockKey {
	return LockKey{kind: lockKindTrader, key: strings.TrimSpace(traderID)}
}

// PositionLock keys one contract and side of one account.
func PositionLock(accountKey, symbol, side string) LockKey {
	return LockKey{
		kind: lockKindPosition,
		key:  strings.TrimSpace(accountKey) + "\x1f" + store.PositionLifecycleKey(symbol, side),
	}
}

// OperationLock keys one action id.
func OperationLock(actionID string) LockKey {
	return LockKey{kind: lockKindOperation, key: strings.TrimSpace(actionID)}
}

func (k LockKey) String() string { return fmt.Sprintf("%d:%s", k.kind, k.key) }

type lockEntry struct {
	key  string
	ch   chan struct{}
	refs int
}

// ExecutionCoordinator owns the ordered lock registry and the dispatch edge.
type ExecutionCoordinator struct {
	mu    sync.Mutex
	locks map[string]*lockEntry
}

// NewExecutionCoordinator builds an empty coordinator.
func NewExecutionCoordinator() *ExecutionCoordinator {
	return &ExecutionCoordinator{locks: make(map[string]*lockEntry)}
}

var defaultExecutionCoordinator = NewExecutionCoordinator()

// DefaultExecutionCoordinator is the process-wide coordinator used by every
// production entry.
func DefaultExecutionCoordinator() *ExecutionCoordinator { return defaultExecutionCoordinator }

// AcquireOrdered takes the keys in the global order, whatever order the caller
// passed. Every wait is bounded by DefaultLockWait (or an earlier caller
// deadline). The returned release must be called exactly once.
func (c *ExecutionCoordinator) AcquireOrdered(ctx context.Context, keys ...LockKey) (func(), error) {
	if c == nil {
		return nil, errors.New("execution coordinator is nil")
	}
	ordered := make([]LockKey, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		if key.key == "" || seen[key.String()] {
			continue
		}
		seen[key.String()] = true
		ordered = append(ordered, key)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].kind != ordered[j].kind {
			return ordered[i].kind < ordered[j].kind
		}
		return ordered[i].key < ordered[j].key
	})
	waitCtx, cancel := context.WithTimeout(ctx, DefaultLockWait)
	defer cancel()

	acquired := make([]*lockEntry, 0, len(ordered))
	release := func() {
		for i := len(acquired) - 1; i >= 0; i-- {
			<-acquired[i].ch
		}
		c.mu.Lock()
		for _, entry := range acquired {
			entry.refs--
			if entry.refs == 0 && c.locks[entry.key] == entry {
				delete(c.locks, entry.key)
			}
		}
		c.mu.Unlock()
		acquired = nil
	}
	for _, key := range ordered {
		keyStr := key.String()
		c.mu.Lock()
		entry := c.locks[keyStr]
		if entry == nil {
			entry = &lockEntry{key: keyStr, ch: make(chan struct{}, 1)}
			c.locks[keyStr] = entry
		}
		entry.refs++
		c.mu.Unlock()
		select {
		case entry.ch <- struct{}{}:
			acquired = append(acquired, entry)
		case <-waitCtx.Done():
			c.mu.Lock()
			entry.refs--
			if entry.refs == 0 && c.locks[entry.key] == entry {
				delete(c.locks, entry.key)
			}
			c.mu.Unlock()
			release()
			if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				return nil, fmt.Errorf("%w: %s", ErrLockTimeout, keyStr)
			}
			return nil, waitCtx.Err()
		}
	}
	return release, nil
}

// IntentDispatchRequest is the durable content of one action. ActionID is the
// stable idempotency key the caller chose; the store derives the digest.
type IntentDispatchRequest struct {
	Store             *store.Store
	AccountKey        string
	ActionID          string
	Cause             string
	UserID            string
	TraderID          string
	RunID             int64
	Epoch             int64
	StrategyVersion   int64
	ModelRevision     string
	Symbol            string
	Side              string
	Action            string
	LifecycleID       string
	LifecycleRevision int64
	AuthorizationMode string
	Quantity          float64
	RiskBounded       bool
	RiskReserved      float64
	ExpectedPosition  string
}

func (r IntentDispatchRequest) toStoreIntent() *store.ExecutionIntent {
	return &store.ExecutionIntent{
		AccountKey: r.AccountKey, ActionID: r.ActionID, Cause: r.Cause,
		UserID: r.UserID, TraderID: r.TraderID, RunID: r.RunID, Epoch: r.Epoch,
		StrategyVersion: r.StrategyVersion, ModelRevision: r.ModelRevision,
		Symbol: r.Symbol, Side: r.Side, Action: r.Action,
		LifecycleID: r.LifecycleID, LifecycleRevision: r.LifecycleRevision,
		AuthorizationMode: r.AuthorizationMode, RequestedQuantity: r.Quantity,
		RiskBounded: r.RiskBounded, RiskReserved: r.RiskReserved,
		ExpectedPosition: r.ExpectedPosition,
	}
}

// DispatchSendResult reports what the sender observed. UnknownOutcome means
// the request may or may not have reached the exchange.
type DispatchSendResult struct {
	ExchangeOrderID string
	Accepted        bool
	UnknownOutcome  bool
}

// IntentDispatchOutcome is the durable result of one dispatch.
type IntentDispatchOutcome struct {
	Intent     *store.ExecutionIntent
	Dispatched bool
}

// Dispatch prepares, authorizes, commits and sends one action. The send
// function is called at most once per intent.
func (c *ExecutionCoordinator) Dispatch(ctx context.Context, req IntentDispatchRequest, send func(context.Context, *store.ExecutionIntent) (DispatchSendResult, error)) (IntentDispatchOutcome, error) {
	if req.Store == nil {
		return IntentDispatchOutcome{}, errors.New("execution dispatch needs a store")
	}
	if strings.TrimSpace(req.AccountKey) == "" || strings.TrimSpace(req.ActionID) == "" {
		return IntentDispatchOutcome{}, errors.New("execution dispatch needs account_key and action_id")
	}
	if send == nil {
		return IntentDispatchOutcome{}, errors.New("execution dispatch needs a sender")
	}

	keys := []LockKey{AccountLock(req.AccountKey)}
	if req.TraderID != "" {
		keys = append(keys, TraderLock(req.TraderID))
	}
	if req.Symbol != "" && req.Side != "" {
		keys = append(keys, PositionLock(req.AccountKey, req.Symbol, req.Side))
	}
	keys = append(keys, OperationLock(req.ActionID))
	release, err := c.AcquireOrdered(ctx, keys...)
	if err != nil {
		return IntentDispatchOutcome{}, err
	}
	unlock := sync.OnceFunc(release)
	defer unlock()

	// A manual or protection write wins over an uncommitted autonomous
	// decision on the same account and symbol, but never cancels its own retry.
	// It runs inside the account lock so the invalidation and this request's
	// conditional commit are ordered, not raced.
	if req.AuthorizationMode == store.IntentAuthUserConfirmed || req.AuthorizationMode == store.IntentAuthProtection {
		if _, err := req.Store.ExecutionIntent().InvalidatePreparedByMode(
			req.AccountKey, req.Symbol, store.IntentAuthAutonomous, "manual_write"); err != nil {
			return IntentDispatchOutcome{}, err
		}
	}

	prepared, _, err := req.Store.ExecutionIntent().Prepare(req.toStoreIntent())
	if err != nil {
		return IntentDispatchOutcome{}, err
	}
	switch prepared.Stage {
	case store.IntentStagePrepared:
	case store.IntentStageCancelled:
		return IntentDispatchOutcome{Intent: prepared},
			fmt.Errorf("%w: %s", store.ErrIntentInvalidated, prepared.RejectionReason)
	case store.IntentStageUnknown:
		return IntentDispatchOutcome{Intent: prepared},
			fmt.Errorf("%w: %s", store.ErrIntentPendingVerification, prepared.ID)
	default:
		return IntentDispatchOutcome{Intent: prepared},
			fmt.Errorf("%w: %s is %s", store.ErrIntentAlreadyProcessed, prepared.ID, prepared.Stage)
	}

	if err := c.authorize(req); err != nil {
		return IntentDispatchOutcome{Intent: prepared}, err
	}
	dispatched, err := req.Store.ExecutionIntent().CompareAndDispatch(prepared.ID, req.Epoch, req.LifecycleRevision)
	if err != nil {
		return IntentDispatchOutcome{Intent: prepared}, err
	}
	// The short mutex zone ends at the conditional commit. The exchange call
	// runs outside it so a slow adapter never holds up a stop or another
	// account action.
	unlock()

	// Send edge: the grant or the lifecycle may have changed while the lock was
	// released. Stale work is refused with zero outbound calls and an audit row.
	if dispatchBeforeSend != nil {
		dispatchBeforeSend()
	}
	if err := c.authorize(req); err != nil {
		_ = req.Store.ExecutionIntent().MarkNotSent(dispatched.ID, err.Error())
		updated, _ := req.Store.ExecutionIntent().Get(dispatched.ID)
		return IntentDispatchOutcome{Intent: updated}, err
	}

	result, sendErr := send(ctx, dispatched)
	if sendErr != nil {
		if result.UnknownOutcome || isUnknownProtectionOutcome(sendErr) {
			_ = req.Store.ExecutionIntent().MarkPendingVerification(dispatched.ID, result.ExchangeOrderID, sendErr.Error())
			updated, _ := req.Store.ExecutionIntent().Get(dispatched.ID)
			return IntentDispatchOutcome{Intent: updated, Dispatched: true},
				fmt.Errorf("%w: %v", store.ErrIntentPendingVerification, sendErr)
		}
		_ = req.Store.ExecutionIntent().MarkFailed(dispatched.ID, sendErr.Error())
		updated, _ := req.Store.ExecutionIntent().Get(dispatched.ID)
		return IntentDispatchOutcome{Intent: updated, Dispatched: true}, sendErr
	}
	if result.UnknownOutcome {
		_ = req.Store.ExecutionIntent().MarkPendingVerification(dispatched.ID, result.ExchangeOrderID, "sender reported unknown outcome")
		updated, _ := req.Store.ExecutionIntent().Get(dispatched.ID)
		return IntentDispatchOutcome{Intent: updated, Dispatched: true},
			fmt.Errorf("%w: %s", store.ErrIntentPendingVerification, dispatched.ID)
	}
	if !result.Accepted {
		_ = req.Store.ExecutionIntent().MarkNotSent(dispatched.ID, "sender returned without acceptance")
		updated, _ := req.Store.ExecutionIntent().Get(dispatched.ID)
		return IntentDispatchOutcome{Intent: updated, Dispatched: true},
			fmt.Errorf("%w: %s", store.ErrIntentNotSent, dispatched.ID)
	}
	if err := req.Store.ExecutionIntent().MarkSent(dispatched.ID, result.ExchangeOrderID); err != nil {
		return IntentDispatchOutcome{}, err
	}
	updated, err := req.Store.ExecutionIntent().Get(dispatched.ID)
	if err != nil {
		return IntentDispatchOutcome{}, err
	}
	return IntentDispatchOutcome{Intent: updated, Dispatched: true}, nil
}

// dispatchBeforeSend is a test seam between the conditional commit and the
// send-edge authority re-check. It is nil in production.
var dispatchBeforeSend func()

// authorize re-reads the account epoch and the lifecycle revision at the send
// edge. A stale request leaves an audit row and zero outbound calls.
func (c *ExecutionCoordinator) authorize(req IntentDispatchRequest) error {
	if req.AuthorizationMode == store.IntentAuthAutonomous {
		row, err := req.Store.AccountExecution().Get(req.AccountKey)
		if err != nil {
			return err
		}
		reason := ""
		switch {
		case row == nil:
			reason = "account has no execution grant"
		case row.Status != store.AccountExecutionGranted:
			reason = "account execution grant is no longer active"
		case row.Epoch != req.Epoch:
			reason = fmt.Sprintf("epoch %d is no longer current (now %d)", req.Epoch, row.Epoch)
		case row.TraderID != req.TraderID:
			reason = "trader is no longer the account holder"
		}
		if reason != "" {
			_ = req.Store.AccountExecution().Audit(req.AccountKey, req.UserID, req.TraderID, req.Epoch,
				store.AccountAuditWriteRejected, req.Action, reason)
			return fmt.Errorf("%w: %s", store.ErrIntentStaleAuthority, reason)
		}
	}
	if req.LifecycleID != "" {
		lifecycle, err := req.Store.PositionManagement().GetLifecycle(req.LifecycleID)
		if err != nil {
			return err
		}
		reason := ""
		switch {
		case lifecycle == nil:
			reason = fmt.Sprintf("lifecycle %s does not exist", req.LifecycleID)
		case lifecycle.EndAt != 0:
			reason = fmt.Sprintf("lifecycle %s already ended", req.LifecycleID)
		case lifecycle.Revision != req.LifecycleRevision:
			reason = fmt.Sprintf("lifecycle %s revision %d is no longer current (now %d)",
				req.LifecycleID, req.LifecycleRevision, lifecycle.Revision)
		}
		if reason != "" {
			_ = req.Store.AccountExecution().Audit(req.AccountKey, req.UserID, req.TraderID, req.Epoch,
				store.AccountAuditWriteRejected, req.Action, reason)
			return fmt.Errorf("%w: %s", store.ErrIntentStaleAuthority, reason)
		}
	}
	blocked, reason, err := req.Store.ExecutionIntent().HasPendingConflict(req.AccountKey, req.Symbol)
	if err != nil {
		return err
	}
	if blocked {
		return fmt.Errorf("%w: %s", ErrPendingIntentConflict, reason)
	}
	return nil
}

// InvalidatePrepared cancels the uncommitted intents of an account under the
// account lock. A stop passes an empty symbol to invalidate the whole account.
func (c *ExecutionCoordinator) InvalidatePrepared(ctx context.Context, st *store.Store, accountKey, symbol, reason string) (int64, error) {
	if st == nil || strings.TrimSpace(accountKey) == "" {
		return 0, errors.New("intent invalidation needs a store and an account")
	}
	release, err := c.AcquireOrdered(ctx, AccountLock(accountKey))
	if err != nil {
		return 0, err
	}
	defer release()
	return st.ExecutionIntent().InvalidatePrepared(accountKey, symbol, reason)
}

// IsUnknownSendOutcome reports whether an exchange write may have reached the
// exchange despite the returned error. Callers use it at the send edge to
// decide between failed and pending verification.
func IsUnknownSendOutcome(err error) bool { return isUnknownProtectionOutcome(err) }
