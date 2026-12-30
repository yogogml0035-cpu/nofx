package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const recoveryStateMigrationID = "recovery_state_v1"

// Fixed recovery sequence phases (AC-01). Active recovery must traverse 1..6
// strictly in order within one epoch; restricted, failed and stopped_only halt
// autonomous startup without granting decision authority.
const (
	RecoveryPhaseLockEpoch              = "lock_epoch"
	RecoveryPhaseIdentityVerified       = "identity_verified"
	RecoveryPhaseIntentAndVersionLoaded = "intent_and_version_loaded"
	RecoveryPhaseReconciled             = "reconciled"
	RecoveryPhaseProtectionRestored     = "protection_restored"
	RecoveryPhaseReady                  = "ready"

	RecoveryPhaseRestricted  = "restricted"
	RecoveryPhaseFailed      = "failed"
	RecoveryPhaseStoppedOnly = "stopped_only"
)

// Recovery conflict kinds match the typed workspace recovery contract.
const (
	RecoveryConflictMultipleDesiredRunning = "multiple_desired_running"
	RecoveryConflictLegacyFlag             = "legacy_flag_conflict"
	RecoveryConflictVersionUnverified      = "version_unverified"
)

const (
	RecoveryConflictOpen     = "open"
	RecoveryConflictResolved = "resolved"
)

// ErrRecoveryOrderViolation rejects any skipped or out-of-order phase transition.
var ErrRecoveryOrderViolation = errors.New("recovery phase order violation")

var recoveryPhaseOrder = map[string]int{
	RecoveryPhaseLockEpoch:              1,
	RecoveryPhaseIdentityVerified:       2,
	RecoveryPhaseIntentAndVersionLoaded: 3,
	RecoveryPhaseReconciled:             4,
	RecoveryPhaseProtectionRestored:     5,
	RecoveryPhaseReady:                  6,
}

func init() {
	RegisterMigration(Migration{
		ID:    recoveryStateMigrationID,
		After: []string{traderRuntimeStateMigrationID, traderRunStrategyVersionMigrationID},
		Run:   runRecoveryStateMigration,
	})
}

// RecoveryPhaseOrder returns 1..6 for ordered recovery phases, or 0 for non-ordered states.
func RecoveryPhaseOrder(phase string) int {
	return recoveryPhaseOrder[strings.TrimSpace(phase)]
}

// RecoveryState persists the latest recovery step and restriction details for one trader.
type RecoveryState struct {
	TraderID              string   `gorm:"primaryKey;column:trader_id" json:"trader_id"`
	UserID                string   `gorm:"column:user_id;not null;default:'';index" json:"user_id"`
	AccountKey            string   `gorm:"column:account_key;not null;default:'';index" json:"account_key"`
	Epoch                 int64    `gorm:"column:epoch;not null;default:0" json:"epoch"`
	Phase                 string   `gorm:"column:phase;not null;default:''" json:"phase"`
	PhaseOrder            int      `gorm:"column:phase_order;not null;default:0" json:"phase_order"`
	DesiredState          string   `gorm:"column:desired_state;not null;default:''" json:"desired_state"`
	RuntimeStatus         string   `gorm:"column:runtime_status;not null;default:''" json:"runtime_status"`
	RunStrategyID         string   `gorm:"column:run_strategy_id;not null;default:''" json:"run_strategy_id"`
	RunStrategyVersion    int64    `gorm:"column:run_strategy_version;not null;default:0" json:"run_strategy_version"`
	Reason                string   `gorm:"column:reason;not null;default:''" json:"reason"`
	Impact                string   `gorm:"column:impact;not null;default:''" json:"impact"`
	RestrictedActionsJSON string   `gorm:"column:restricted_actions_json;not null;default:'[]'" json:"-"`
	RestrictedActions     []string `gorm:"-" json:"restricted_actions,omitempty"`
	UpdatedAt             int64    `gorm:"column:updated_at;not null;default:0" json:"updated_at"`
}

func (RecoveryState) TableName() string { return "recovery_states" }

func (r *RecoveryState) AfterFind(_ *gorm.DB) error {
	r.RestrictedActions = unmarshalStringSlice(r.RestrictedActionsJSON)
	return nil
}

// RecoveryConflict persists an account-level recovery conflict awaiting explicit user choice.
type RecoveryConflict struct {
	ID                     string   `gorm:"primaryKey;column:id" json:"id"`
	AccountKey             string   `gorm:"column:account_key;not null;index" json:"account_key"`
	UserID                 string   `gorm:"column:user_id;not null;default:'';index" json:"user_id"`
	ConflictKind           string   `gorm:"column:conflict_kind;not null" json:"conflict_kind"`
	Status                 string   `gorm:"column:status;not null;index" json:"status"`
	Reason                 string   `gorm:"column:reason;not null;default:''" json:"reason"`
	Impact                 string   `gorm:"column:impact;not null;default:''" json:"impact"`
	AutonomousWritesPaused bool     `gorm:"column:autonomous_writes_paused;not null;default:true" json:"autonomous_writes_paused"`
	CandidateTraderIDsJSON string   `gorm:"column:candidate_trader_ids_json;not null;default:'[]'" json:"-"`
	CandidateTraderIDs     []string `gorm:"-" json:"candidate_trader_ids"`
	ResolutionRequestID    string   `gorm:"column:resolution_request_id;not null;default:'';index" json:"resolution_request_id,omitempty"`
	KeptTraderID           string   `gorm:"column:kept_trader_id;not null;default:''" json:"kept_trader_id,omitempty"`
	StoppedTraderIDsJSON   string   `gorm:"column:stopped_trader_ids_json;not null;default:'[]'" json:"-"`
	StoppedTraderIDs       []string `gorm:"-" json:"stopped_trader_ids,omitempty"`
	ResolvedBy             string   `gorm:"column:resolved_by;not null;default:''" json:"resolved_by,omitempty"`
	ResolvedAt             int64    `gorm:"column:resolved_at;not null;default:0" json:"resolved_at,omitempty"`
	CreatedAt              int64    `gorm:"column:created_at;not null;default:0" json:"created_at"`
	UpdatedAt              int64    `gorm:"column:updated_at;not null;default:0" json:"updated_at"`
}

func (RecoveryConflict) TableName() string { return "recovery_conflicts" }

func (c *RecoveryConflict) AfterFind(_ *gorm.DB) error {
	c.CandidateTraderIDs = unmarshalStringSlice(c.CandidateTraderIDsJSON)
	c.StoppedTraderIDs = unmarshalStringSlice(c.StoppedTraderIDsJSON)
	return nil
}

// RecoveryStatePatch carries optional fields updated during a phase transition.
type RecoveryStatePatch struct {
	DesiredState       string
	RuntimeStatus      string
	RunStrategyID      string
	RunStrategyVersion int64
	Reason             string
	Impact             string
	RestrictedActions  []string
	SetRestrictions    bool
}

// RecoveryStore persists recovery states and unresolved account conflicts.
type RecoveryStore struct {
	db *gorm.DB
}

func NewRecoveryStore(db *gorm.DB) *RecoveryStore {
	return &RecoveryStore{db: db}
}

func (s *RecoveryStore) initTables() error {
	models := []interface{}{&RecoveryState{}, &RecoveryConflict{}}
	if s.db.Dialector.Name() != "postgres" {
		return s.db.AutoMigrate(models...)
	}
	for _, model := range models {
		if !s.db.Migrator().HasTable(model) {
			if err := s.db.AutoMigrate(model); err != nil {
				return err
			}
			continue
		}
		stmt := &gorm.Statement{DB: s.db}
		if err := stmt.Parse(model); err != nil {
			return err
		}
		for _, field := range stmt.Schema.FieldsByDBName {
			if field.DBName == "" || s.db.Migrator().HasColumn(model, field.DBName) {
				continue
			}
			if err := s.db.Migrator().AddColumn(model, field.DBName); err != nil {
				return fmt.Errorf("failed to add %s.%s: %w", stmt.Schema.Table, field.DBName, err)
			}
		}
	}
	return nil
}

// AdvancePhase enforces the strict 1->2->3->4->5->6 phase order within an epoch.
// Non-ordered terminal states (restricted, failed, stopped_only) may be entered
// from any phase so safety stops and restrictions always take precedence.
func (s *RecoveryStore) AdvancePhase(traderID, userID, accountKey string, epoch int64, phase string, patch RecoveryStatePatch) (*RecoveryState, error) {
	traderID = strings.TrimSpace(traderID)
	phase = strings.TrimSpace(phase)
	if traderID == "" || phase == "" {
		return nil, fmt.Errorf("recovery state requires trader_id and phase")
	}
	targetOrder, isOrdered := recoveryPhaseOrder[phase]
	if !isOrdered && phase != RecoveryPhaseRestricted && phase != RecoveryPhaseFailed && phase != RecoveryPhaseStoppedOnly {
		return nil, fmt.Errorf("%w: unknown phase %q", ErrRecoveryOrderViolation, phase)
	}

	var out RecoveryState
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var existing RecoveryState
		err := tx.Where("trader_id = ?", traderID).First(&existing).Error
		exists := err == nil
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if isOrdered {
			if !exists || epoch > existing.Epoch {
				if targetOrder != 1 {
					return fmt.Errorf("%w: trader %s epoch %d must start at %s, got %s",
						ErrRecoveryOrderViolation, traderID, epoch, RecoveryPhaseLockEpoch, phase)
				}
			} else if epoch < existing.Epoch {
				return fmt.Errorf("%w: trader %s stale epoch %d < %d",
					ErrRecoveryOrderViolation, traderID, epoch, existing.Epoch)
			} else {
				if existing.PhaseOrder <= 0 {
					if targetOrder != 1 {
						return fmt.Errorf("%w: trader %s epoch %d must start at %s, got %s",
							ErrRecoveryOrderViolation, traderID, epoch, RecoveryPhaseLockEpoch, phase)
					}
				} else if targetOrder != existing.PhaseOrder+1 {
					return fmt.Errorf("%w: trader %s cannot jump from %s (%d) to %s (%d)",
						ErrRecoveryOrderViolation, traderID, existing.Phase, existing.PhaseOrder, phase, targetOrder)
				}
			}
		}

		now := time.Now().UTC().UnixMilli()
		row := existing
		if !exists {
			row = RecoveryState{TraderID: traderID, RestrictedActionsJSON: "[]"}
		}
		row.UserID = firstNonEmpty(userID, row.UserID)
		row.AccountKey = firstNonEmpty(accountKey, row.AccountKey)
		if epoch > 0 && epoch >= row.Epoch {
			row.Epoch = epoch
		}
		row.Phase = phase
		row.PhaseOrder = targetOrder
		if patch.DesiredState != "" {
			row.DesiredState = patch.DesiredState
		}
		if patch.RuntimeStatus != "" {
			row.RuntimeStatus = patch.RuntimeStatus
		}
		if patch.RunStrategyID != "" {
			row.RunStrategyID = patch.RunStrategyID
		}
		if patch.RunStrategyVersion > 0 {
			row.RunStrategyVersion = patch.RunStrategyVersion
		}
		row.Reason = patch.Reason
		row.Impact = patch.Impact
		if patch.SetRestrictions || len(patch.RestrictedActions) > 0 || phase == RecoveryPhaseReady || phase == RecoveryPhaseStoppedOnly {
			row.RestrictedActionsJSON = marshalStringSlice(patch.RestrictedActions)
			row.RestrictedActions = append([]string(nil), patch.RestrictedActions...)
		}
		row.UpdatedAt = now
		if !exists {
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Save(&row).Error; err != nil {
				return err
			}
		}
		out = row
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetState returns the recovery state of one trader, or nil if absent.
func (s *RecoveryStore) GetState(traderID string) (*RecoveryState, error) {
	var row RecoveryState
	err := s.db.Where("trader_id = ?", strings.TrimSpace(traderID)).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// ListStatesByUser returns recovery states visible to one user.
func (s *RecoveryStore) ListStatesByUser(userID string) ([]RecoveryState, error) {
	var rows []RecoveryState
	err := s.db.Where("user_id = ?", strings.TrimSpace(userID)).
		Order("trader_id ASC").Find(&rows).Error
	return rows, err
}

// UpsertOpenConflict creates or updates the open conflict record for (account_key, conflict_kind).
func (s *RecoveryStore) UpsertOpenConflict(conflict *RecoveryConflict) (*RecoveryConflict, error) {
	if conflict == nil || strings.TrimSpace(conflict.AccountKey) == "" || strings.TrimSpace(conflict.ConflictKind) == "" {
		return nil, errors.New("recovery conflict requires account_key and conflict_kind")
	}
	userID := strings.TrimSpace(conflict.UserID)
	accountKey := strings.TrimSpace(conflict.AccountKey)
	conflictKind := strings.TrimSpace(conflict.ConflictKind)
	now := time.Now().UTC().UnixMilli()
	candidates := sortedUniqueStrings(conflict.CandidateTraderIDs)
	var out RecoveryConflict
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var existing RecoveryConflict
		err := tx.Where("user_id = ? AND account_key = ? AND conflict_kind = ? AND status = ?",
			userID, accountKey, conflictKind, RecoveryConflictOpen).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			row := *conflict
			if row.ID == "" {
				row.ID = "rc-" + uuid.NewString()
			}
			row.UserID = userID
			row.AccountKey = accountKey
			row.ConflictKind = conflictKind
			row.Status = RecoveryConflictOpen
			row.CandidateTraderIDs = candidates
			row.CandidateTraderIDsJSON = marshalStringSlice(candidates)
			row.StoppedTraderIDsJSON = marshalStringSlice(nil)
			row.CreatedAt = now
			row.UpdatedAt = now
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			out = row
			return nil
		}
		if err != nil {
			return err
		}
		existing.UserID = firstNonEmpty(conflict.UserID, existing.UserID)
		existing.Reason = conflict.Reason
		existing.Impact = conflict.Impact
		existing.AutonomousWritesPaused = conflict.AutonomousWritesPaused
		existing.CandidateTraderIDs = candidates
		existing.CandidateTraderIDsJSON = marshalStringSlice(candidates)
		existing.UpdatedAt = now
		if err := tx.Save(&existing).Error; err != nil {
			return err
		}
		out = existing
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ListOpenConflictsByUser returns unresolved conflicts belonging to one user.
func (s *RecoveryStore) ListOpenConflictsByUser(userID string) ([]RecoveryConflict, error) {
	var rows []RecoveryConflict
	err := s.db.Where("user_id = ? AND status = ?", strings.TrimSpace(userID), RecoveryConflictOpen).
		Order("account_key ASC, conflict_kind ASC").Find(&rows).Error
	return rows, err
}

// ListOpenConflictsForAccount returns unresolved conflicts for one account owned by userID.
func (s *RecoveryStore) ListOpenConflictsForAccount(userID, accountKey string) ([]RecoveryConflict, error) {
	var rows []RecoveryConflict
	err := s.db.Where("user_id = ? AND account_key = ? AND status = ?",
		strings.TrimSpace(userID), strings.TrimSpace(accountKey), RecoveryConflictOpen).
		Order("conflict_kind ASC").Find(&rows).Error
	return rows, err
}

// GetConflictByRequestID looks up a previously resolved conflict by request_id.
func (s *RecoveryStore) GetConflictByRequestID(userID, requestID string) (*RecoveryConflict, error) {
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return nil, nil
	}
	var row RecoveryConflict
	err := s.db.Where("user_id = ? AND resolution_request_id = ?", strings.TrimSpace(userID), requestID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// ResolveConflict marks the account's open multi-flag conflict(s) as resolved.
func (s *RecoveryStore) ResolveConflict(accountKey, userID, requestID, keptTraderID string, stoppedTraderIDs []string) (*RecoveryConflict, error) {
	accountKey = strings.TrimSpace(accountKey)
	userID = strings.TrimSpace(userID)
	requestID = strings.TrimSpace(requestID)
	if accountKey == "" || userID == "" {
		return nil, errors.New("resolve conflict requires account_key and user_id")
	}
	stopped := sortedUniqueStrings(stoppedTraderIDs)
	now := time.Now().UTC().UnixMilli()
	var out RecoveryConflict
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if requestID != "" {
			var existing RecoveryConflict
			err := tx.Where("user_id = ? AND resolution_request_id = ?", userID, requestID).First(&existing).Error
			if err == nil {
				out = existing
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		var opens []RecoveryConflict
		if err := tx.Where("account_key = ? AND user_id = ? AND status = ? AND conflict_kind IN ?",
			accountKey, userID, RecoveryConflictOpen,
			[]string{RecoveryConflictMultipleDesiredRunning, RecoveryConflictLegacyFlag}).
			Order("created_at ASC").Find(&opens).Error; err != nil {
			return err
		}
		if len(opens) == 0 {
			return gorm.ErrRecordNotFound
		}
		for i := range opens {
			opens[i].Status = RecoveryConflictResolved
			opens[i].AutonomousWritesPaused = false
			opens[i].ResolutionRequestID = requestID
			opens[i].KeptTraderID = strings.TrimSpace(keptTraderID)
			opens[i].StoppedTraderIDs = stopped
			opens[i].StoppedTraderIDsJSON = marshalStringSlice(stopped)
			opens[i].ResolvedBy = userID
			opens[i].ResolvedAt = now
			opens[i].UpdatedAt = now
			if err := tx.Save(&opens[i]).Error; err != nil {
				return err
			}
		}
		out = opens[0]
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ResolveVersionConflicts resolves open version_unverified conflicts for one account.
func (s *RecoveryStore) ResolveVersionConflicts(accountKey, userID string) error {
	now := time.Now().UTC().UnixMilli()
	return s.db.Model(&RecoveryConflict{}).
		Where("account_key = ? AND user_id = ? AND status = ? AND conflict_kind = ?",
			strings.TrimSpace(accountKey), strings.TrimSpace(userID), RecoveryConflictOpen, RecoveryConflictVersionUnverified).
		Updates(map[string]interface{}{
			"status":                   RecoveryConflictResolved,
			"autonomous_writes_paused": false,
			"resolved_by":              strings.TrimSpace(userID),
			"resolved_at":              now,
			"updated_at":               now,
		}).Error
}

func runRecoveryStateMigration(tx *gorm.DB) (int64, error) {
	for _, model := range []interface{}{&RecoveryState{}, &RecoveryConflict{}} {
		if tx.Migrator().HasTable(model) {
			continue
		}
		if err := tx.Migrator().CreateTable(model); err != nil {
			return 0, fmt.Errorf("create %T: %w", model, err)
		}
	}
	if !tx.Migrator().HasTable("traders") || !tx.Migrator().HasTable("exchanges") {
		return 0, nil
	}
	var traders []Trader
	if err := tx.Find(&traders).Error; err != nil {
		return 0, err
	}
	var exchanges []Exchange
	if err := tx.Find(&exchanges).Error; err != nil {
		return 0, err
	}
	accountByEx := make(map[string]string, len(exchanges))
	for _, ex := range exchanges {
		accountByEx[ex.UserID+"\x1f"+ex.ID] = strings.TrimSpace(ex.AccountKey)
	}

	now := time.Now().UTC().UnixMilli()
	var affected int64
	runningByAccount := make(map[string][]Trader)

	for _, t := range traders {
		accountKey := accountByEx[t.UserID+"\x1f"+t.ExchangeID]
		if t.DesiredState == TraderDesiredRunning && accountKey != "" {
			runningByAccount[t.UserID+"\x1f"+accountKey] = append(runningByAccount[t.UserID+"\x1f"+accountKey], t)
		}
		needsState := t.RuntimeStatus == TraderRuntimeRecovering ||
			t.RuntimeStatus == TraderRuntimeRestricted ||
			t.RuntimeStatus == TraderRuntimeFailed ||
			(t.DesiredState == TraderDesiredRunning && t.RunStrategyVersion <= 0)
		if needsState {
			phase := RecoveryPhaseRestricted
			if t.RuntimeStatus == TraderRuntimeFailed {
				phase = RecoveryPhaseFailed
			} else if t.RuntimeStatus == TraderRuntimeRecovering {
				phase = RecoveryPhaseLockEpoch
			}
			reason := firstNonEmpty(t.Reason, t.RuntimeStatus)
			if t.DesiredState == TraderDesiredRunning && t.RunStrategyVersion <= 0 && reason == "" {
				reason = TraderStopReasonStrategyVersionUnproven
			}
			var count int64
			if err := tx.Model(&RecoveryState{}).Where("trader_id = ?", t.ID).Count(&count).Error; err != nil {
				return affected, err
			}
			if count == 0 {
				row := RecoveryState{
					TraderID:              t.ID,
					UserID:                t.UserID,
					AccountKey:            accountKey,
					Epoch:                 0,
					Phase:                 phase,
					PhaseOrder:            recoveryPhaseOrder[phase],
					DesiredState:          t.DesiredState,
					RuntimeStatus:         t.RuntimeStatus,
					RunStrategyID:         t.RunStrategyID,
					RunStrategyVersion:    t.RunStrategyVersion,
					Reason:                reason,
					Impact:                "trader:" + t.ID + ":new_risk",
					RestrictedActionsJSON: marshalStringSlice([]string{"open_long", "open_short", "add_position", "autonomous_decision"}),
					UpdatedAt:             now,
				}
				if err := tx.Create(&row).Error; err != nil {
					return affected, err
				}
				affected++
			}
		}
		conflictAccountKey := firstNonEmpty(accountKey, "trader:"+t.ID)
		if t.DesiredState == TraderDesiredRunning && t.RunStrategyVersion <= 0 {
			created, err := ensureOpenConflictTx(tx, conflictAccountKey, t.UserID, RecoveryConflictVersionUnverified,
				TraderStopReasonStrategyVersionUnproven, "trader:"+t.ID+":new_risk", []string{t.ID}, now)
			if err != nil {
				return affected, err
			}
			if created {
				affected++
			}
		}
		if t.Reason == RecoveryConflictLegacyFlag {
			created, err := ensureOpenConflictTx(tx, conflictAccountKey, t.UserID, RecoveryConflictLegacyFlag,
				RecoveryConflictLegacyFlag, "trader:"+t.ID+":new_risk", []string{t.ID}, now)
			if err != nil {
				return affected, err
			}
			if created {
				affected++
			}
		}
	}

	for key, candidates := range runningByAccount {
		if len(candidates) <= 1 {
			continue
		}
		parts := strings.SplitN(key, "\x1f", 2)
		userID, accountKey := parts[0], parts[1]
		ids := make([]string, 0, len(candidates))
		for _, c := range candidates {
			ids = append(ids, c.ID)
		}
		created, err := ensureOpenConflictTx(tx, accountKey, userID, RecoveryConflictMultipleDesiredRunning,
			"multiple_desired_running", accountKey+":new_risk", ids, now)
		if err != nil {
			return affected, err
		}
		if created {
			affected++
		}
	}
	return affected, nil
}

func ensureOpenConflictTx(tx *gorm.DB, accountKey, userID, kind, reason, impact string, candidates []string, now int64) (bool, error) {
	incoming := sortedUniqueStrings(candidates)
	var existing RecoveryConflict
	err := tx.Where("user_id = ? AND account_key = ? AND conflict_kind = ? AND status = ?", userID, accountKey, kind, RecoveryConflictOpen).
		First(&existing).Error
	if err == nil {
		merged := sortedUniqueStrings(append(append([]string(nil), existing.CandidateTraderIDs...), incoming...))
		if slices.Equal(merged, existing.CandidateTraderIDs) {
			return false, nil
		}
		existing.UserID = firstNonEmpty(existing.UserID, userID)
		existing.CandidateTraderIDs = merged
		existing.CandidateTraderIDsJSON = marshalStringSlice(merged)
		if len(merged) > 1 {
			existing.Impact = accountKey + ":new_risk"
		}
		existing.UpdatedAt = now
		if err := tx.Save(&existing).Error; err != nil {
			return false, err
		}
		return true, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	row := RecoveryConflict{
		ID:                     "rc-" + uuid.NewString(),
		AccountKey:             accountKey,
		UserID:                 userID,
		ConflictKind:           kind,
		Status:                 RecoveryConflictOpen,
		Reason:                 reason,
		Impact:                 impact,
		AutonomousWritesPaused: true,
		CandidateTraderIDsJSON: marshalStringSlice(incoming),
		StoppedTraderIDsJSON:   "[]",
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if err := tx.Create(&row).Error; err != nil {
		return false, err
	}
	return true, nil
}

func marshalStringSlice(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func unmarshalStringSlice(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func sortedUniqueStrings(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	sort.Strings(out)
	return out
}
