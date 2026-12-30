package manager

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"nofx/logger"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

// Recovery restriction codes added by ticket 31.
const (
	RestrictedAccountIdentityChanged     = "account_identity_changed"
	RestrictedPendingVerificationUnbound = "pending_verification_unbounded"
	RestrictedModelAuthorizationChanged  = "model_authorization_changed"
	RestrictedStrategyVersionUnproven    = store.TraderStopReasonStrategyVersionUnproven
	RestrictedStrategyVersionMismatch    = "strategy_version_mismatch"
)

// Alias matching test and API references.
const RestrictedPendingVerificationUnbounded = RestrictedPendingVerificationUnbound

var (
	// ErrRecoveryConflictNotFound hides cross-user and missing conflicts alike.
	ErrRecoveryConflictNotFound = errors.New("recovery conflict not found")
	// ErrRecoveryConflictInvalid rejects incomplete or contradictory conflict choices.
	ErrRecoveryConflictInvalid = errors.New("invalid recovery conflict resolution")
)

var orderedRecoveryPhases = []string{
	store.RecoveryPhaseLockEpoch,
	store.RecoveryPhaseIdentityVerified,
	store.RecoveryPhaseIntentAndVersionLoaded,
	store.RecoveryPhaseReconciled,
	store.RecoveryPhaseProtectionRestored,
	store.RecoveryPhaseReady,
}

// OrderedRecoveryPhases returns a copy of the fixed 6-step recovery order (AC-01).
func OrderedRecoveryPhases() []string {
	out := make([]string, len(orderedRecoveryPhases))
	copy(out, orderedRecoveryPhases)
	return out
}

// RecoverySequence enforces the fixed 1->6 recovery step order in memory.
type RecoverySequence struct {
	step int
}

// NewRecoverySequence constructs a sequence ready for lock_epoch.
func NewRecoverySequence() *RecoverySequence { return &RecoverySequence{} }

// Advance moves strictly to the next phase or returns store.ErrRecoveryOrderViolation.
func (s *RecoverySequence) Advance(phase string) error {
	target := store.RecoveryPhaseOrder(phase)
	if target <= 0 || target != s.step+1 {
		return fmt.Errorf("%w: expected step %d, got %s (%d)", store.ErrRecoveryOrderViolation, s.step+1, phase, target)
	}
	s.step = target
	return nil
}

// RestrictedActionsFor returns the blocked action set for one restriction reason (AC-15).
// Alerts, reconciliation, stop and risk-reducing actions remain permitted even when
// account-wide risk is unknown.
func RestrictedActionsFor(reason string) []string {
	switch reason {
	case ExecutionIdentityUnverified, ExecutionIdentityUnsupported, RestrictedAccountIdentityChanged:
		return []string{"open_long", "open_short", "add_position", "autonomous_decision", "cancel_order"}
	case RestrictedMultipleDesiredRunning,
		store.RecoveryConflictLegacyFlag,
		RestrictedStrategyVersionUnproven,
		RestrictedStrategyVersionMismatch,
		RestrictedStateCheckFailed,
		RestrictedStopPendingUnconfirmed,
		RestrictedPendingVerificationUnbound,
		RestrictedModelAuthorizationChanged,
		store.TraderStopReasonModelDisabled,
		store.TraderStopReasonModelMissing:
		return []string{"open_long", "open_short", "add_position", "autonomous_decision"}
	default:
		if strings.TrimSpace(reason) == "" {
			return nil
		}
		return []string{"open_long", "open_short", "add_position", "autonomous_decision"}
	}
}

// WorkspaceRecoveryCandidate matches ticket 28's typed client contract.
type WorkspaceRecoveryCandidate struct {
	TraderID           string `json:"trader_id"`
	TraderName         string `json:"trader_name"`
	DesiredState       string `json:"desired_state"`
	RuntimeStatus      string `json:"runtime_status"`
	RunStrategyVersion int64  `json:"run_strategy_version,omitempty"`
	Reason             string `json:"reason,omitempty"`
}

// WorkspaceRecoveryConflict matches ticket 28's typed client contract.
type WorkspaceRecoveryConflict struct {
	AccountKey             string                       `json:"account_key"`
	ExchangeName           string                       `json:"exchange_name,omitempty"`
	ConflictKind           string                       `json:"conflict_kind"`
	Reason                 string                       `json:"reason"`
	Impact                 string                       `json:"impact,omitempty"`
	AutonomousWritesPaused bool                         `json:"autonomous_writes_paused"`
	Candidates             []WorkspaceRecoveryCandidate `json:"candidates"`
}

// WorkspaceRecoveryItem matches ticket 28's typed client contract.
type WorkspaceRecoveryItem struct {
	TraderID          string   `json:"trader_id"`
	TraderName        string   `json:"trader_name,omitempty"`
	AccountKey        string   `json:"account_key,omitempty"`
	Phase             string   `json:"phase"`
	RuntimeStatus     string   `json:"runtime_status"`
	Reason            string   `json:"reason"`
	Impact            string   `json:"impact,omitempty"`
	RestrictedActions []string `json:"restricted_actions,omitempty"`
}

// WorkspaceRecoveryResponse satisfies both ticket 28's typed UI contract and
// scripts/deploy's recovery check fields without maintaining two endpoints.
type WorkspaceRecoveryResponse struct {
	Status           string                      `json:"status"` // ready | recovering | restricted | failed
	Phase            string                      `json:"phase"`
	Expected         int                         `json:"expected"`
	Recovered        int                         `json:"recovered"`
	StoppedByUser    int                         `json:"stopped_by_user"`
	WronglyRestarted int                         `json:"wrongly_restarted"`
	RestrictedCount  int                         `json:"restricted_count"`
	FailedCount      int                         `json:"failed_count"`
	ConflictCount    int                         `json:"conflict_count"`
	PendingCount     int                         `json:"pending_count"`
	Items            []WorkspaceRecoveryItem     `json:"items"`
	Conflicts        []WorkspaceRecoveryConflict `json:"conflicts"`
	Pending          []string                    `json:"pending"`
	Restricted       []string                    `json:"restricted"`
	Reasons          []string                    `json:"reasons"`
}

// RecoveryResolveRequest matches ticket 28's WorkspaceRecoveryResolveRequest.
type RecoveryResolveRequest struct {
	AccountKey    string   `json:"account_key"`
	KeepTraderID  *string  `json:"keep_trader_id,omitempty"`
	StopTraderIDs []string `json:"stop_trader_ids"`
	RequestID     string   `json:"request_id"`
}

// KeepTraderIDValue returns the kept trader ID or empty string for stop-all.
func (r RecoveryResolveRequest) KeepTraderIDValue() string {
	if r.KeepTraderID == nil {
		return ""
	}
	return strings.TrimSpace(*r.KeepTraderID)
}

// WorkspaceRecoveryResolveResponse matches ticket 28's typed response.
type WorkspaceRecoveryResolveResponse struct {
	AccountKey       string   `json:"account_key"`
	KeptTraderID     *string  `json:"kept_trader_id"`
	StoppedTraderIDs []string `json:"stopped_trader_ids"`
	Status           string   `json:"status"`
	Message          string   `json:"message,omitempty"`
}

// SetRecoveryReconcileHook registers a callback invoked during recovery step 4
// (reconciled), enabling deterministic mid-recovery stop and ordering tests.
func (tm *TraderManager) SetRecoveryReconcileHook(fn func(traderID string)) {
	tm.mu.Lock()
	tm.recoveryReconcileHook = fn
	tm.mu.Unlock()
}

// SetRecoveryHistorySyncHook registers an optional deferred history pagination
// callback executed after protection verification finishes (AC-09).
func (tm *TraderManager) SetRecoveryHistorySyncHook(fn func(ctx context.Context, traderID string) error) {
	tm.mu.Lock()
	tm.recoveryHistorySyncHook = fn
	tm.mu.Unlock()
}

func (tm *TraderManager) getRecoveryHooks() (func(string), func(context.Context, string) error) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	return tm.recoveryReconcileHook, tm.recoveryHistorySyncHook
}

// ResolveRecoveryConflict applies an authorized user's explicit choice for a
// multi-flag account conflict (AC-06). Zero autonomous writes happen before the
// user stops extra candidates; only when one verified candidate remains does
// recovery proceed through the fixed 6-step sequence.
func (tm *TraderManager) ResolveRecoveryConflict(st *store.Store, userID string, req RecoveryResolveRequest) (*WorkspaceRecoveryResolveResponse, error) {
	if st == nil {
		return nil, errors.New("store unavailable")
	}
	userID = strings.TrimSpace(userID)
	accountKey := strings.TrimSpace(req.AccountKey)
	requestID := strings.TrimSpace(req.RequestID)
	if userID == "" || accountKey == "" || requestID == "" {
		return nil, fmt.Errorf("%w: account_key and request_id are required", ErrRecoveryConflictInvalid)
	}
	if prev, err := st.Recovery().GetConflictByRequestID(userID, requestID); err != nil {
		return nil, err
	} else if prev != nil {
		var keptPtr *string
		if prev.KeptTraderID != "" {
			v := prev.KeptTraderID
			keptPtr = &v
		}
		return &WorkspaceRecoveryResolveResponse{
			AccountKey:       prev.AccountKey,
			KeptTraderID:     keptPtr,
			StoppedTraderIDs: append([]string(nil), prev.StoppedTraderIDs...),
			Status:           store.RecoveryConflictResolved,
			Message:          "conflict already resolved for this request_id",
		}, nil
	}

	opens, err := st.Recovery().ListOpenConflictsForAccount(userID, accountKey)
	if err != nil {
		return nil, err
	}
	candidateSet := map[string]struct{}{}
	hasFlagConflict := false
	for _, c := range opens {
		if c.ConflictKind != store.RecoveryConflictMultipleDesiredRunning && c.ConflictKind != store.RecoveryConflictLegacyFlag {
			continue
		}
		hasFlagConflict = true
		for _, id := range c.CandidateTraderIDs {
			candidateSet[id] = struct{}{}
		}
	}
	if !hasFlagConflict {
		return nil, ErrRecoveryConflictNotFound
	}

	keepID := req.KeepTraderIDValue()
	stopSet := map[string]struct{}{}
	for _, raw := range req.StopTraderIDs {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, ok := candidateSet[id]; !ok {
			return nil, fmt.Errorf("%w: trader %s is not a candidate of this conflict", ErrRecoveryConflictInvalid, id)
		}
		if keepID != "" && id == keepID {
			return nil, fmt.Errorf("%w: kept trader %s cannot also be stopped", ErrRecoveryConflictInvalid, id)
		}
		stopSet[id] = struct{}{}
	}
	if keepID != "" {
		if _, ok := candidateSet[keepID]; !ok {
			return nil, fmt.Errorf("%w: kept trader %s is not a candidate of this conflict", ErrRecoveryConflictInvalid, keepID)
		}
	}
	for id := range candidateSet {
		if id == keepID {
			continue
		}
		if _, ok := stopSet[id]; !ok {
			return nil, fmt.Errorf("%w: extra candidate %s must be explicitly stopped", ErrRecoveryConflictInvalid, id)
		}
	}

	stoppedIDs := make([]string, 0, len(stopSet))
	for id := range stopSet {
		stoppedIDs = append(stoppedIDs, id)
	}
	sort.Strings(stoppedIDs)

	for i, id := range stoppedIDs {
		opID := fmt.Sprintf("rc-%d-%s", i, requestID)
		if err := store.ValidateStopPendingOperationID(opID); err != nil {
			opID = fmt.Sprintf("rc-stop-%d", time.Now().UTC().UnixNano())
		}
		if _, err := tm.StopTrader(st, userID, id, StopRequest{
			OperationID: opID,
			Reason:      store.TraderStopReasonManual,
		}); err != nil {
			return nil, fmt.Errorf("stop extra candidate %s: %w", id, err)
		}
	}

	if _, err := st.Recovery().ResolveConflict(accountKey, userID, requestID, keepID, stoppedIDs); err != nil {
		return nil, err
	}

	var keptPtr *string
	msg := "all conflict candidates stopped"
	if keepID != "" {
		v := keepID
		keptPtr = &v
		msg = "extra candidates stopped; kept trader queued for recovery"
		count, countErr := st.Trader().CountDesiredRunningByAccountKey(accountKey)
		if countErr == nil && count == 1 {
			if loadErr := tm.LoadUserTradersFromStore(st, userID); loadErr != nil {
				logger.Warnf("⚠️ Failed to recover kept trader %s after conflict resolution: %v", keepID, loadErr)
				msg = "extra candidates stopped; recovery failed: " + loadErr.Error()
			} else if row, getErr := st.Trader().GetByID(keepID); getErr == nil && row != nil && row.DesiredState == store.TraderDesiredRunning {
				// LoadUserTradersFromStore skips already-loaded traders; explicitly restore the kept candidate.
				if inst, err := tm.GetTrader(keepID); err == nil && inst != nil && !tm.isLive(keepID) {
					tm.restoreDesiredRunning(st, []restoreCandidate{{cfg: row, at: inst}})
				}
			}
		}
	}

	return &WorkspaceRecoveryResolveResponse{
		AccountKey:       accountKey,
		KeptTraderID:     keptPtr,
		StoppedTraderIDs: stoppedIDs,
		Status:           store.RecoveryConflictResolved,
		Message:          msg,
	}, nil
}

// BuildWorkspaceRecovery returns the authenticated user's layered recovery status (AC-10).
func BuildWorkspaceRecovery(st *store.Store, tm *TraderManager, userID string) (*WorkspaceRecoveryResponse, error) {
	if st == nil {
		return nil, errors.New("store unavailable")
	}
	traders, err := st.Trader().List(userID)
	if err != nil {
		return nil, err
	}
	exchanges, err := st.Exchange().List(userID)
	if err != nil {
		return nil, err
	}
	exByID := make(map[string]*store.Exchange, len(exchanges))
	for _, ex := range exchanges {
		if ex != nil {
			exByID[ex.ID] = ex
		}
	}
	states, err := st.Recovery().ListStatesByUser(userID)
	if err != nil {
		return nil, err
	}
	stateByTrader := make(map[string]store.RecoveryState, len(states))
	for _, s := range states {
		stateByTrader[s.TraderID] = s
	}
	traderByID := make(map[string]*store.Trader, len(traders))
	for _, t := range traders {
		if t != nil {
			traderByID[t.ID] = t
		}
	}
	conflicts, err := st.Recovery().ListOpenConflictsByUser(userID)
	if err != nil {
		return nil, err
	}

	resp := &WorkspaceRecoveryResponse{
		Status:     "ready",
		Phase:      "ready",
		Items:      []WorkspaceRecoveryItem{},
		Conflicts:  []WorkspaceRecoveryConflict{},
		Pending:    []string{},
		Restricted: []string{},
		Reasons:    []string{},
	}

	seenAccountKeys := map[string]bool{}
	for _, t := range traders {
		if t == nil {
			continue
		}
		accountKey := ""
		if ex := exByID[t.ExchangeID]; ex != nil {
			accountKey = strings.TrimSpace(ex.AccountKey)
		}
		if accountKey != "" {
			seenAccountKeys[accountKey] = true
		}
		runningLive := false
		if tm != nil {
			if rt, ok := tm.LookupWorkspaceRuntime(t.ID); ok && rt != nil {
				if status := rt.GetStatus(); status != nil {
					runningLive, _ = status["is_running"].(bool)
				}
			}
		}
		switch t.DesiredState {
		case store.TraderDesiredRunning:
			resp.Expected++
			if t.RuntimeStatus == store.TraderRuntimeRunning || runningLive {
				resp.Recovered++
			}
		case store.TraderDesiredStopped:
			resp.StoppedByUser++
			if runningLive {
				resp.WronglyRestarted++
				resp.Reasons = append(resp.Reasons, fmt.Sprintf("stopped trader %s is running", t.ID))
			}
		}

		rs, hasRS := stateByTrader[t.ID]
		phase := rs.Phase
		reason := firstNonEmpty(rs.Reason, t.Reason)
		impact := rs.Impact
		restrictedActions := rs.RestrictedActions
		runtimeStatus := t.RuntimeStatus
		if phase == "" {
			switch runtimeStatus {
			case store.TraderRuntimeRunning:
				phase = store.RecoveryPhaseReady
			case store.TraderRuntimeRecovering:
				phase = store.RecoveryPhaseLockEpoch
			case store.TraderRuntimeRestricted:
				phase = store.RecoveryPhaseRestricted
			case store.TraderRuntimeFailed:
				phase = store.RecoveryPhaseFailed
			default:
				phase = store.RecoveryPhaseStoppedOnly
			}
		}
		if impact == "" && (runtimeStatus == store.TraderRuntimeRestricted || runtimeStatus == store.TraderRuntimeFailed) {
			scope := accountKey
			if scope == "" {
				scope = t.ID
			}
			impact = scope + ":new_risk"
		}
		if len(restrictedActions) == 0 && (runtimeStatus == store.TraderRuntimeRestricted || runtimeStatus == store.TraderRuntimeFailed) {
			restrictedActions = RestrictedActionsFor(reason)
		}
		if hasRS || runtimeStatus == store.TraderRuntimeRestricted || runtimeStatus == store.TraderRuntimeFailed || runtimeStatus == store.TraderRuntimeRecovering {
			resp.Items = append(resp.Items, WorkspaceRecoveryItem{
				TraderID:          t.ID,
				TraderName:        t.Name,
				AccountKey:        accountKey,
				Phase:             phase,
				RuntimeStatus:     runtimeStatus,
				Reason:            reason,
				Impact:            impact,
				RestrictedActions: restrictedActions,
			})
		}
		switch {
		case runtimeStatus == store.TraderRuntimeRestricted || (runtimeStatus == store.TraderRuntimeRecovering && phase == store.RecoveryPhaseRestricted):
			resp.RestrictedCount++
			resp.Restricted = append(resp.Restricted, t.ID)
			if reason != "" {
				resp.Reasons = append(resp.Reasons, t.ID+": "+reason)
			}
		case runtimeStatus == store.TraderRuntimeFailed || phase == store.RecoveryPhaseFailed:
			resp.FailedCount++
			if reason != "" {
				resp.Reasons = append(resp.Reasons, t.ID+": "+reason)
			}
		case runtimeStatus == store.TraderRuntimeRecovering:
			resp.PendingCount++
			resp.Pending = append(resp.Pending, t.ID)
		}
	}

	for accountKey := range seenAccountKeys {
		if pending, err := st.ExecutionIntent().ListPendingVerification(accountKey); err == nil {
			for _, intent := range pending {
				resp.PendingCount++
				resp.Pending = append(resp.Pending, "intent:"+intent.ID)
				if !intent.RiskBounded {
					resp.Reasons = append(resp.Reasons, "unbounded pending intent "+intent.ID)
				}
			}
		}
		if unfinished, err := st.ProtectionReplacement().ListUnfinishedProtectionReplacements(accountKey); err == nil {
			for _, repl := range unfinished {
				if repl.Stage == store.ProtectionStageFailed {
					resp.FailedCount++
					reason := repl.FailureReason
					if reason == "" {
						reason = "post-cancel failure"
					}
					resp.Reasons = append(resp.Reasons, "protection:"+repl.ID+": "+reason)
				} else {
					resp.PendingCount++
					resp.Pending = append(resp.Pending, "protection:"+repl.ID)
				}
			}
		}
	}

	exNameByAccount := map[string]string{}
	for _, ex := range exchanges {
		if ex != nil && ex.AccountKey != "" && exNameByAccount[ex.AccountKey] == "" {
			exNameByAccount[ex.AccountKey] = ex.DisplayName(ex.ID)
		}
	}
	for _, c := range conflicts {
		candidates := make([]WorkspaceRecoveryCandidate, 0, len(c.CandidateTraderIDs))
		for _, id := range c.CandidateTraderIDs {
			row := traderByID[id]
			if row == nil {
				continue
			}
			candidates = append(candidates, WorkspaceRecoveryCandidate{
				TraderID:           row.ID,
				TraderName:         row.Name,
				DesiredState:       row.DesiredState,
				RuntimeStatus:      row.RuntimeStatus,
				RunStrategyVersion: row.RunStrategyVersion,
				Reason:             row.Reason,
			})
		}
		resp.Conflicts = append(resp.Conflicts, WorkspaceRecoveryConflict{
			AccountKey:             c.AccountKey,
			ExchangeName:           exNameByAccount[c.AccountKey],
			ConflictKind:           c.ConflictKind,
			Reason:                 c.Reason,
			Impact:                 c.Impact,
			AutonomousWritesPaused: c.AutonomousWritesPaused,
			Candidates:             candidates,
		})
		resp.ConflictCount++
		if c.Reason != "" {
			resp.Reasons = append(resp.Reasons, c.AccountKey+": "+c.Reason)
		}
	}

	switch {
	case resp.FailedCount > 0:
		resp.Status = "failed"
		resp.Phase = "failed"
	case resp.RestrictedCount > 0 || resp.ConflictCount > 0:
		resp.Status = "restricted"
		resp.Phase = "restricted"
	case resp.PendingCount > 0:
		resp.Status = "recovering"
		resp.Phase = "recovering"
	default:
		resp.Status = "ready"
		resp.Phase = "ready"
	}
	return resp, nil
}

func desiredRunningTraderIDsOnAccount(st *store.Store, userID, accountKey string) ([]string, error) {
	var ids []string
	err := st.GormDB().Raw(`SELECT t.id FROM traders t
		JOIN exchanges e ON e.id = t.exchange_id AND e.user_id = t.user_id
		WHERE t.desired_state = ? AND e.account_key = ? AND t.user_id = ?
		ORDER BY t.id ASC`, store.TraderDesiredRunning, accountKey, userID).Scan(&ids).Error
	return ids, err
}

func nextRecoveryEpoch(st *store.Store, traderID, accountKey string) int64 {
	var maxEpoch int64
	if st == nil {
		return 1
	}
	if accountKey != "" {
		if row, err := st.AccountExecution().Get(accountKey); err == nil && row != nil && row.Epoch > maxEpoch {
			maxEpoch = row.Epoch
		}
	}
	if rs, err := st.Recovery().GetState(traderID); err == nil && rs != nil && rs.Epoch > maxEpoch {
		maxEpoch = rs.Epoch
	}
	return maxEpoch + 1
}

func verifyModelAuthorized(st *store.Store, row *store.Trader, expectedModelID, expectedRevision string) (string, error) {
	if st == nil || row == nil {
		return "", nil
	}
	model, err := st.AIModel().GetOwned(row.UserID, row.AIModelID)
	expectedModelID = strings.TrimSpace(expectedModelID)
	if errors.Is(err, gorm.ErrRecordNotFound) && expectedModelID != "" && expectedModelID != row.AIModelID {
		// Legacy trader rows may store a provider slug (e.g. "deepseek") while the
		// loaded instance is bound strictly to the user's resolved model row ID.
		if candidate, candErr := st.AIModel().GetOwned(row.UserID, expectedModelID); candErr == nil && candidate != nil &&
			strings.EqualFold(strings.TrimSpace(candidate.Provider), strings.TrimSpace(row.AIModelID)) {
			model, err = candidate, nil
		}
	}
	if err != nil {
		return store.TraderStopReasonModelMissing, fmt.Errorf("model %s missing: %w", row.AIModelID, err)
	}
	if model == nil || !model.Enabled {
		return store.TraderStopReasonModelDisabled, fmt.Errorf("model %s disabled", row.AIModelID)
	}
	if strings.TrimSpace(string(model.APIKey)) == "" {
		return RestrictedModelAuthorizationChanged, fmt.Errorf("model %s api key missing", model.ID)
	}
	if expectedRevision != "" && trader.ModelRevisionOf(model) != expectedRevision {
		return RestrictedModelAuthorizationChanged, fmt.Errorf("model %s authorization changed", model.ID)
	}
	return "", nil
}

func (tm *TraderManager) ensureStoppedKeeperIfNeeded(st *store.Store, cfg *store.Trader) {
	tm.ensureStoppedKeeper(st, cfg, false)
}

func (tm *TraderManager) ensureStoppedKeeperIfNeededLocked(st *store.Store, cfg *store.Trader) {
	tm.ensureStoppedKeeper(st, cfg, true)
}

func (tm *TraderManager) ensureStoppedKeeper(st *store.Store, cfg *store.Trader, execLocked bool) {
	if st == nil || cfg == nil || cfg.DesiredState != store.TraderDesiredStopped {
		return
	}
	needsKeeper := false
	if positions, err := st.Position().GetOpenPositions(cfg.ID); err == nil && len(positions) > 0 {
		needsKeeper = true
	}
	accountKey := ""
	if ex, err := st.Exchange().GetByID(cfg.UserID, cfg.ExchangeID); err == nil && ex != nil {
		accountKey = strings.TrimSpace(ex.AccountKey)
	}
	if !needsKeeper && accountKey != "" {
		if pending, err := st.ExecutionIntent().ListPendingVerification(accountKey); err == nil && len(pending) > 0 {
			needsKeeper = true
		}
		if unfinished, err := st.ProtectionReplacement().ListUnfinishedProtectionReplacements(accountKey); err == nil && len(unfinished) > 0 {
			needsKeeper = true
		}
	}
	if !needsKeeper {
		return
	}
	if execLocked {
		if at, err := tm.GetTrader(cfg.ID); err == nil && at != nil {
			tm.startStopKeeperLocked(at, st, cfg.UserID, cfg.ID)
		}
	} else {
		tm.StartStopKeeper(st, cfg.UserID, cfg.ID)
	}
	epoch := nextRecoveryEpoch(st, cfg.ID, accountKey)
	_, _ = st.Recovery().AdvancePhase(cfg.ID, cfg.UserID, accountKey, epoch, store.RecoveryPhaseStoppedOnly, store.RecoveryStatePatch{
		DesiredState:       store.TraderDesiredStopped,
		RuntimeStatus:      store.TraderRuntimeStopped,
		RunStrategyID:      cfg.RunStrategyID,
		RunStrategyVersion: cfg.RunStrategyVersion,
		Reason:             "stopped_protection_active",
		SetRestrictions:    true,
	})
}

func (tm *TraderManager) recordRestrictedRecovery(st *store.Store, cfg *store.Trader, accountKey string, epoch int64, reason string) {
	if st == nil || cfg == nil {
		return
	}
	scope := accountKey
	if scope == "" {
		scope = cfg.ID
	}
	_, _ = st.Recovery().AdvancePhase(cfg.ID, cfg.UserID, accountKey, epoch, store.RecoveryPhaseRestricted, store.RecoveryStatePatch{
		DesiredState:       cfg.DesiredState,
		RuntimeStatus:      store.TraderRuntimeRestricted,
		RunStrategyID:      cfg.RunStrategyID,
		RunStrategyVersion: cfg.RunStrategyVersion,
		Reason:             reason,
		Impact:             scope + ":new_risk",
		RestrictedActions:  RestrictedActionsFor(reason),
		SetRestrictions:    true,
	})
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

var _ = types.ProtectionMonitorHealth{}
