package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const actionProposalMigrationID = "action_proposal_v1"

// Proposal statuses. pending is the only state a confirm can act on; executing
// is a transient in-flight claim held while external side effects run outside
// the transaction; every other state is terminal and reports without writing.
const (
	ProposalStatusPending    = "pending"
	ProposalStatusExecuting  = "executing"
	ProposalStatusConfirmed  = "confirmed"
	ProposalStatusCancelled  = "cancelled"
	ProposalStatusExpired    = "expired"
	ProposalStatusFailed     = "failed"
	ProposalStatusSuperseded = "superseded"
)

var (
	ErrProposalNotFound        = errors.New("action proposal not found")
	ErrProposalExpired         = errors.New("action proposal has expired")
	ErrProposalAlreadyResolved = errors.New("action proposal has already been resolved")
	ErrProposalInvalidOption   = errors.New("invalid action proposal option")
	ErrProposalStale           = errors.New("action proposal no longer matches the current object")
	ErrProposalExecution       = errors.New("action proposal execution failed")
	ErrProposalInvalid         = errors.New("invalid action proposal")
)

// ActionProposal is one persisted confirmation card. It records who saw which
// content, on which channel and session generation, and the exact parameters a
// confirm is allowed to replay. Status and result are only written by the
// arbitration transaction in Confirm.
type ActionProposal struct {
	ID                string `gorm:"primaryKey;column:id" json:"id"`
	UserID            string `gorm:"column:user_id;not null;index:idx_action_proposal_user,priority:1" json:"-"`
	Channel           string `gorm:"column:channel;not null;default:'web'" json:"channel"`
	SessionGeneration int64  `gorm:"column:session_generation;not null;default:0" json:"session_generation"`
	TaskID            string `gorm:"column:task_id;not null;default:''" json:"task_id,omitempty"`
	ObjectType        string `gorm:"column:object_type;not null" json:"object_type"`
	ObjectID          string `gorm:"column:object_id;not null;default:''" json:"object_id"`
	ObjectVersion     int64  `gorm:"column:object_version;not null;default:0" json:"object_version"`
	ActionKind        string `gorm:"column:action_kind;not null" json:"action_kind"`
	ToolName          string `gorm:"column:tool_name;not null;default:''" json:"-"`
	ArgsJSON          string `gorm:"column:args_json;not null;default:'{}'" json:"-"`
	Lang              string `gorm:"column:lang;not null;default:'zh'" json:"lang"`
	Title             string `gorm:"column:title;not null;default:''" json:"title"`
	Summary           string `gorm:"column:summary;not null;default:''" json:"summary"`
	Diff              string `gorm:"column:diff;not null;default:'[]'" json:"diff"`
	Warnings          string `gorm:"column:warnings;not null;default:'[]'" json:"warnings"`
	Options           string `gorm:"column:options;not null;default:'[]'" json:"options"`
	AffectedSet       string `gorm:"column:affected_set;not null;default:'[]'" json:"affected_traders"`
	ParameterDigest   string `gorm:"column:parameter_digest;not null;default:''" json:"parameter_digest,omitempty"`
	Risk              string `gorm:"column:risk;not null;default:'medium'" json:"risk"`
	DataReliability   string `gorm:"column:data_reliability;not null;default:''" json:"data_reliability,omitempty"`
	ExpiresAt         int64  `gorm:"column:expires_at;not null" json:"expires_at"`
	Status            string `gorm:"column:status;not null;index:idx_action_proposal_user,priority:2" json:"status"`
	Result            string `gorm:"column:result;not null;default:''" json:"result,omitempty"`
	CreatedAt         int64  `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt         int64  `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (ActionProposal) TableName() string { return "action_proposals" }

// ProposalResult is the committed outcome. OperationID is stable across
// retries, so a client that lost the response can read the same id back.
type ProposalResult struct {
	OperationID   string         `json:"operation_id"`
	Stage         string         `json:"stage"`
	RefreshScopes []string       `json:"refresh_scopes,omitempty"`
	ProcessedAt   int64          `json:"processed_at"`
	Payload       map[string]any `json:"payload,omitempty"`
}

// DecodeResult parses the stored result. An empty result decodes to zero.
func (p *ActionProposal) DecodeResult() (ProposalResult, error) {
	var result ProposalResult
	if p == nil || strings.TrimSpace(p.Result) == "" {
		return result, nil
	}
	if err := json.Unmarshal([]byte(p.Result), &result); err != nil {
		return ProposalResult{}, fmt.Errorf("decode proposal result: %w", err)
	}
	return result, nil
}

// ProposalValidator re-checks the object inside the confirm transaction. A
// non-nil error means the content the user saw is no longer current.
type ProposalValidator func(tx *gorm.DB, p *ActionProposal) error

// ProposalExecutor performs the deterministic write inside the confirm
// transaction. It must use tx for every write so the config change and the
// processed state commit together.
type ProposalExecutor func(tx *gorm.DB, p *ActionProposal, option string) (ProposalResult, error)

func migrateActionProposals(tx *gorm.DB) (int64, error) {
	if tx.Migrator().HasTable(&ActionProposal{}) {
		return 0, nil
	}
	if err := tx.Migrator().CreateTable(&ActionProposal{}); err != nil {
		return 0, fmt.Errorf("create action_proposals: %w", err)
	}
	return 1, nil
}

func init() {
	RegisterMigration(Migration{ID: actionProposalMigrationID, Run: migrateActionProposals})
}

// ActionProposalStore owns proposal persistence and the confirm arbitration.
type ActionProposalStore struct {
	db *gorm.DB
}

// ActionProposal returns the proposal store. It is deliberately not cached on
// Store so no shared Store field is added for this ticket.
func (s *Store) ActionProposal() *ActionProposalStore {
	return &ActionProposalStore{db: s.gdb}
}

// ProposalParameterDigest is the canonical fingerprint of the effective
// parameters a user saw. It is stored with the row and can be compared later.
func ProposalParameterDigest(argsJSON string) string {
	var canonical any
	if err := json.Unmarshal([]byte(argsJSON), &canonical); err != nil {
		canonical = strings.TrimSpace(argsJSON)
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		raw = []byte(argsJSON)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func generateActionProposalID() string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return "prop_" + hex.EncodeToString(buf[:])
	}
	return fmt.Sprintf("prop_%d", time.Now().UnixNano())
}

// Create validates and inserts a new pending proposal.
func (s *ActionProposalStore) Create(ctx context.Context, p *ActionProposal) error {
	if s == nil || s.db == nil {
		return ErrProposalInvalid
	}
	if p == nil {
		return ErrProposalInvalid
	}
	if strings.TrimSpace(p.UserID) == "" || strings.TrimSpace(p.ActionKind) == "" {
		return fmt.Errorf("%w: user_id and action_kind are required", ErrProposalInvalid)
	}
	if p.ID == "" {
		p.ID = generateActionProposalID()
	}
	if p.Channel == "" {
		p.Channel = AgentTaskChannelWeb
	}
	if p.Status == "" {
		p.Status = ProposalStatusPending
	}
	if p.ExpiresAt <= 0 {
		return fmt.Errorf("%w: expires_at is required", ErrProposalInvalid)
	}
	now := time.Now().UTC().UnixMilli()
	if p.CreatedAt == 0 {
		p.CreatedAt = now
	}
	if p.UpdatedAt == 0 {
		p.UpdatedAt = now
	}
	if p.ParameterDigest == "" {
		p.ParameterDigest = ProposalParameterDigest(p.ArgsJSON)
	}
	return s.db.WithContext(ctx).Create(p).Error
}

// GetForUser returns one proposal. Another user's id is indistinguishable from
// a missing id (404, not 403).
func (s *ActionProposalStore) GetForUser(ctx context.Context, userID, id string) (*ActionProposal, error) {
	if s == nil || s.db == nil {
		return nil, ErrProposalInvalid
	}
	var p ActionProposal
	if err := s.db.WithContext(ctx).Where("id = ?", strings.TrimSpace(id)).First(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProposalNotFound
		}
		return nil, err
	}
	if p.UserID != strings.TrimSpace(userID) {
		return nil, ErrProposalNotFound
	}
	if p.Status == ProposalStatusPending && time.Now().UTC().UnixMilli() >= p.ExpiresAt {
		if err := s.db.WithContext(ctx).Model(&ActionProposal{}).
			Where("id = ? AND status = ?", p.ID, ProposalStatusPending).
			Updates(map[string]any{"status": ProposalStatusExpired, "updated_at": time.Now().UTC().UnixMilli()}).Error; err != nil {
			return nil, err
		}
		p.Status = ProposalStatusExpired
	}
	return &p, nil
}

// LatestPending returns the newest still-pending proposal for a session.
func (s *ActionProposalStore) LatestPending(ctx context.Context, userID, channel string, generation int64) (*ActionProposal, error) {
	if s == nil || s.db == nil {
		return nil, ErrProposalInvalid
	}
	if _, err := s.ExpireDue(ctx, time.Now().UTC()); err != nil {
		return nil, err
	}
	var p ActionProposal
	err := s.db.WithContext(ctx).
		Where("user_id = ? AND channel = ? AND session_generation = ? AND status = ?",
			strings.TrimSpace(userID), strings.TrimSpace(channel), generation, ProposalStatusPending).
		Order("created_at DESC").First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrProposalNotFound
	}
	return &p, err
}

// ListPending returns the session's pending cards newest first, so an
// ambiguous text confirmation can be answered with the actual cards instead of
// guessing one.
func (s *ActionProposalStore) ListPending(ctx context.Context, userID, channel string, generation int64, limit int) ([]ActionProposal, error) {
	if s == nil || s.db == nil {
		return nil, ErrProposalInvalid
	}
	if limit <= 0 {
		limit = 10
	}
	var rows []ActionProposal
	err := s.db.WithContext(ctx).
		Where("user_id = ? AND channel = ? AND session_generation = ? AND status = ?",
			strings.TrimSpace(userID), strings.TrimSpace(channel), generation, ProposalStatusPending).
		Order("created_at DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// ListPendingByAction returns pending rows of one action kind for the session,
// excluding a specific object, so SQL filtering cannot be crowded out by other
// proposal kinds. Callers should run ExpireDue first.
func (s *ActionProposalStore) ListPendingByAction(ctx context.Context, userID, channel, actionKind string, generation int64, excludeObjectID string, limit int) ([]ActionProposal, error) {
	if s == nil || s.db == nil {
		return nil, ErrProposalInvalid
	}
	if limit <= 0 {
		limit = 50
	}
	query := s.db.WithContext(ctx).
		Where("user_id = ? AND channel = ? AND session_generation = ? AND status = ? AND action_kind = ?",
			strings.TrimSpace(userID), strings.TrimSpace(channel), generation, ProposalStatusPending, strings.TrimSpace(actionKind))
	if strings.TrimSpace(excludeObjectID) != "" {
		query = query.Where("object_id <> ?", strings.TrimSpace(excludeObjectID))
	}
	var rows []ActionProposal
	err := query.Order("created_at ASC").Limit(limit).Find(&rows).Error
	return rows, err
}

// ListRecentByGeneration returns the most recently updated proposals of the
// exact (user, channel, generation) scope. Session generation changes isolate
// cleared history from new turns.
func (s *ActionProposalStore) ListRecentByGeneration(ctx context.Context, userID, channel string, generation int64, limit int) ([]ActionProposal, error) {
	if s == nil || s.db == nil {
		return nil, ErrProposalInvalid
	}
	if limit <= 0 {
		limit = 8
	}
	if limit > 50 {
		limit = 50
	}
	var rows []ActionProposal
	err := s.db.WithContext(ctx).
		Where("user_id = ? AND channel = ? AND session_generation = ?",
			strings.TrimSpace(userID), strings.TrimSpace(channel), generation).
		Order("updated_at DESC, created_at DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// ExpireDue marks overdue pending proposals expired. It never extends expiry.
func (s *ActionProposalStore) ExpireDue(ctx context.Context, now time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, ErrProposalInvalid
	}
	res := s.db.WithContext(ctx).Model(&ActionProposal{}).
		Where("status = ? AND expires_at <= ?", ProposalStatusPending, now.UnixMilli()).
		Updates(map[string]any{"status": ProposalStatusExpired, "updated_at": now.UnixMilli()})
	return res.RowsAffected, res.Error
}

// Cancel resolves a pending proposal as cancelled. It shares the row lock with
// Confirm, so a confirm/cancel race has exactly one winner.
func (s *ActionProposalStore) Cancel(ctx context.Context, userID, id string, now time.Time) (*ActionProposal, error) {
	if s == nil || s.db == nil {
		return nil, ErrProposalInvalid
	}
	var out *ActionProposal
	var cancelErr error
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		p, err := loadProposalForUpdate(tx, userID, id)
		if err != nil {
			return err
		}
		switch p.Status {
		case ProposalStatusPending:
		case ProposalStatusExpired:
			return ErrProposalExpired
		default:
			return ErrProposalAlreadyResolved
		}
		if now.UnixMilli() >= p.ExpiresAt {
			if err := tx.Model(&ActionProposal{}).Where("id = ?", p.ID).
				Updates(map[string]any{"status": ProposalStatusExpired, "updated_at": now.UnixMilli()}).Error; err != nil {
				return err
			}
			p.Status = ProposalStatusExpired
			out = p
			cancelErr = ErrProposalExpired
			return nil
		}
		if err := tx.Model(&ActionProposal{}).Where("id = ?", p.ID).
			Updates(map[string]any{"status": ProposalStatusCancelled, "updated_at": now.UnixMilli()}).Error; err != nil {
			return err
		}
		p.Status = ProposalStatusCancelled
		p.UpdatedAt = now.UnixMilli()
		out = p
		return nil
	})
	if err != nil {
		return nil, err
	}
	if cancelErr != nil {
		return out, cancelErr
	}
	return out, nil
}

// Confirm is the single arbitration point for a proposal. It locks the
// proposal row and the (user, channel) session row, re-checks expiry, session
// generation and the object through validate, runs exec in the SAME
// transaction and stores the processed state. A repeated confirm on a
// confirmed row returns the stored result with already=true.
func (s *ActionProposalStore) Confirm(
	ctx context.Context,
	userID, id, option string,
	now time.Time,
	validate ProposalValidator,
	exec ProposalExecutor,
) (*ActionProposal, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, ErrProposalInvalid
	}
	var (
		out        *ActionProposal
		already    bool
		confirmErr error
	)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var peek ActionProposal
		if err := tx.Where("id = ?", strings.TrimSpace(id)).First(&peek).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrProposalNotFound
			}
			return err
		}
		if peek.UserID != strings.TrimSpace(userID) {
			return ErrProposalNotFound
		}
		// The session row is the shared arbiter with clear-session. Ensuring it
		// exists before locking closes the "no row yet" race on both engines.
		if err := ensureProposalSessionRow(tx, peek.UserID, peek.Channel, now); err != nil {
			return err
		}
		var session AgentSession
		if err := lockProposalRow(tx).Where("user_id = ? AND channel = ?", peek.UserID, peek.Channel).
			First(&session).Error; err != nil {
			return err
		}
		p, err := loadProposalForUpdate(tx, userID, id)
		if err != nil {
			return err
		}
		switch p.Status {
		case ProposalStatusConfirmed:
			out = p
			already = true
			return nil
		case ProposalStatusExpired:
			return ErrProposalExpired
		case ProposalStatusPending:
		default:
			return ErrProposalAlreadyResolved
		}
		if now.UnixMilli() >= p.ExpiresAt {
			if err := tx.Model(&ActionProposal{}).Where("id = ?", p.ID).
				Updates(map[string]any{"status": ProposalStatusExpired, "updated_at": now.UnixMilli()}).Error; err != nil {
				return err
			}
			p.Status = ProposalStatusExpired
			out = p
			confirmErr = ErrProposalExpired
			return nil
		}
		if session.Generation != p.SessionGeneration {
			if err := markProposalSuperseded(tx, p, now); err != nil {
				return err
			}
			out = p
			confirmErr = ErrProposalStale
			return nil
		}
		resolved, err := resolveProposalOption(p.Options, option)
		if err != nil {
			return err
		}
		if validate != nil {
			if err := validate(tx, p); err != nil {
				if err := markProposalSuperseded(tx, p, now); err != nil {
					return err
				}
				out = p
				confirmErr = fmt.Errorf("%w: %v", ErrProposalStale, err)
				return nil
			}
		}
		if err := tx.SavePoint("action_proposal_exec").Error; err != nil {
			return err
		}
		result, execErr := ProposalResult{}, error(nil)
		if exec != nil {
			result, execErr = exec(tx, p, resolved)
		}
		if execErr != nil {
			if err := tx.RollbackTo("action_proposal_exec").Error; err != nil {
				return err
			}
			raw, err := marshalFailedProposalResult(result, execErr, now)
			if err != nil {
				return err
			}
			if err := tx.Model(&ActionProposal{}).Where("id = ?", p.ID).Updates(map[string]any{
				"status": ProposalStatusFailed, "result": string(raw), "updated_at": now.UnixMilli(),
			}).Error; err != nil {
				return err
			}
			p.Status = ProposalStatusFailed
			p.Result = string(raw)
			out = p
			confirmErr = fmt.Errorf("%w: %v", ErrProposalExecution, execErr)
			return nil
		}
		if result.OperationID == "" {
			result.OperationID = "op_" + strings.TrimPrefix(p.ID, "prop_")
		}
		if result.Stage == "" {
			result.Stage = "committed"
		}
		result.ProcessedAt = now.UnixMilli()
		raw, err := json.Marshal(result)
		if err != nil {
			return err
		}
		if err := tx.Model(&ActionProposal{}).Where("id = ?", p.ID).Updates(map[string]any{
			"status": ProposalStatusConfirmed, "result": string(raw), "updated_at": now.UnixMilli(),
		}).Error; err != nil {
			return err
		}
		p.Status = ProposalStatusConfirmed
		p.Result = string(raw)
		p.UpdatedAt = now.UnixMilli()
		out = p
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	if confirmErr != nil {
		return out, false, confirmErr
	}
	return out, already, nil
}

// ClaimExecuting atomically transitions a pending proposal to executing under
// the shared (user, channel) session row lock so external side effects run
// outside the DB transaction without racing cancel, clear-session, or expiry.
// When validate returns ErrProposalStale the row is marked superseded; any
// other validation error is returned directly without mutating status.
func (s *ActionProposalStore) ClaimExecuting(
	ctx context.Context,
	userID, id, option string,
	now time.Time,
	validate ProposalValidator,
) (*ActionProposal, string, bool, error) {
	if s == nil || s.db == nil {
		return nil, "", false, ErrProposalInvalid
	}
	var (
		out         *ActionProposal
		resolvedOpt string
		already     bool
		claimErr    error
	)
	uid := strings.TrimSpace(userID)
	pid := strings.TrimSpace(id)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var peek ActionProposal
		if err := tx.Where("id = ?", pid).First(&peek).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrProposalNotFound
			}
			return err
		}
		if peek.UserID != uid {
			return ErrProposalNotFound
		}
		if err := ensureProposalSessionRow(tx, peek.UserID, peek.Channel, now); err != nil {
			return err
		}
		var session AgentSession
		if err := lockProposalRow(tx).Where("user_id = ? AND channel = ?", peek.UserID, peek.Channel).
			First(&session).Error; err != nil {
			return err
		}
		p, err := loadProposalForUpdate(tx, uid, pid)
		if err != nil {
			return err
		}
		switch p.Status {
		case ProposalStatusConfirmed:
			out = p
			already = true
			return nil
		case ProposalStatusExpired:
			return ErrProposalExpired
		case ProposalStatusPending:
		default:
			return ErrProposalAlreadyResolved
		}
		if now.UnixMilli() >= p.ExpiresAt {
			if err := tx.Model(&ActionProposal{}).Where("id = ?", p.ID).
				Updates(map[string]any{"status": ProposalStatusExpired, "updated_at": now.UnixMilli()}).Error; err != nil {
				return err
			}
			p.Status = ProposalStatusExpired
			out = p
			claimErr = ErrProposalExpired
			return nil
		}
		if session.Generation != p.SessionGeneration {
			if err := markProposalSuperseded(tx, p, now); err != nil {
				return err
			}
			out = p
			claimErr = ErrProposalStale
			return nil
		}
		resolved, err := resolveProposalOption(p.Options, option)
		if err != nil {
			return err
		}
		if validate != nil {
			if err := validate(tx, p); err != nil {
				if errors.Is(err, ErrProposalStale) {
					if markErr := markProposalSuperseded(tx, p, now); markErr != nil {
						return markErr
					}
					out = p
					claimErr = err
					return nil
				}
				return err
			}
		}
		res := tx.Model(&ActionProposal{}).
			Where("id = ? AND user_id = ? AND status = ?", p.ID, uid, ProposalStatusPending).
			Updates(map[string]any{"status": ProposalStatusExecuting, "updated_at": now.UnixMilli()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrProposalAlreadyResolved
		}
		p.Status = ProposalStatusExecuting
		p.UpdatedAt = now.UnixMilli()
		out = p
		resolvedOpt = resolved
		return nil
	})
	if err != nil {
		return nil, "", false, err
	}
	if claimErr != nil {
		return out, "", false, claimErr
	}
	return out, resolvedOpt, already, nil
}

// FinalizeExecuting transitions an executing proposal to confirmed (when
// execErr == nil) or failed (never back to pending, so uncertain outcomes do
// not retry blindly).
func (s *ActionProposalStore) FinalizeExecuting(
	ctx context.Context,
	userID, id string,
	now time.Time,
	result ProposalResult,
	execErr error,
) (*ActionProposal, error) {
	if s == nil || s.db == nil {
		return nil, ErrProposalInvalid
	}
	uid := strings.TrimSpace(userID)
	pid := strings.TrimSpace(id)
	status := ProposalStatusConfirmed
	if execErr != nil {
		status = ProposalStatusFailed
	} else {
		if result.OperationID == "" {
			result.OperationID = "op_" + strings.TrimPrefix(pid, "prop_")
		}
		if result.Stage == "" {
			result.Stage = "committed"
		}
		result.ProcessedAt = now.UnixMilli()
	}
	var raw string
	var err error
	if execErr != nil {
		raw, err = marshalFailedProposalResult(result, execErr, now)
	} else {
		var encoded []byte
		encoded, err = json.Marshal(result)
		raw = string(encoded)
	}
	if err != nil {
		return nil, err
	}
	var out ActionProposal
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&ActionProposal{}).
			Where("id = ? AND user_id = ? AND status = ?", pid, uid, ProposalStatusExecuting).
			Updates(map[string]any{"status": status, "result": string(raw), "updated_at": now.UnixMilli()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrProposalAlreadyResolved
		}
		return tx.Where("id = ? AND user_id = ?", pid, uid).First(&out).Error
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// marshalFailedProposalResult builds the terminal failed result while keeping
// refresh scopes. Only typed errors exposing UserSafeMessage are marked safe
// for verbatim UI/model display; raw errors are retained for audit but masked
// on read by the wire mapper.
func marshalFailedProposalResult(result ProposalResult, execErr error, now time.Time) (string, error) {
	payload := make(map[string]any, len(result.Payload)+2)
	for key, value := range result.Payload {
		payload[key] = value
	}
	var safe interface{ UserSafeMessage() string }
	if execErr != nil && errors.As(execErr, &safe) {
		payload["error"] = safe.UserSafeMessage()
		payload["error_user_safe"] = true
	} else if execErr != nil {
		payload["error"] = execErr.Error()
	}
	out := ProposalResult{
		OperationID:   result.OperationID,
		Stage:         "failed",
		RefreshScopes: result.RefreshScopes,
		ProcessedAt:   now.UnixMilli(),
		Payload:       payload,
	}
	raw, err := json.Marshal(out)
	return string(raw), err
}

// InvalidateSession marks every pending proposal from an older generation as
// superseded. The generation fence in Confirm is authoritative; this keeps the
// stored state honest for display and audits.
func (s *ActionProposalStore) InvalidateSession(ctx context.Context, userID, channel string, keepGeneration int64, now time.Time) (int64, error) {
	if s == nil || s.db == nil {
		return 0, ErrProposalInvalid
	}
	res := s.db.WithContext(ctx).Model(&ActionProposal{}).
		Where("user_id = ? AND channel = ? AND status = ? AND session_generation < ?",
			strings.TrimSpace(userID), strings.TrimSpace(channel), ProposalStatusPending, keepGeneration).
		Updates(map[string]any{"status": ProposalStatusSuperseded, "updated_at": now.UnixMilli()})
	return res.RowsAffected, res.Error
}

// Update persists changes to a proposal that is still pending.
func (s *ActionProposalStore) Update(ctx context.Context, p *ActionProposal) error {
	if s == nil || s.db == nil || p == nil {
		return ErrProposalInvalid
	}
	p.UpdatedAt = time.Now().UTC().UnixMilli()
	return s.db.WithContext(ctx).Save(p).Error
}

func ensureProposalSessionRow(tx *gorm.DB, userID, channel string, now time.Time) error {
	row := AgentSession{UserID: strings.TrimSpace(userID), Channel: strings.TrimSpace(channel), Generation: 0, UpdatedAt: now.UTC()}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}

func lockProposalRow(tx *gorm.DB) *gorm.DB {
	if tx.Dialector != nil && tx.Dialector.Name() == "postgres" {
		return tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	return tx
}

// ProposalLock applies the row lock the confirm transaction uses. Callers that
// run inside that transaction use it so a concurrent writer serializes on the
// same row on PostgreSQL; SQLite serializes writers by connection.
func ProposalLock(tx *gorm.DB) *gorm.DB {
	return lockProposalRow(tx)
}

func loadProposalForUpdate(tx *gorm.DB, userID, id string) (*ActionProposal, error) {
	var p ActionProposal
	if err := lockProposalRow(tx).Where("id = ?", strings.TrimSpace(id)).First(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProposalNotFound
		}
		return nil, err
	}
	if p.UserID != strings.TrimSpace(userID) {
		return nil, ErrProposalNotFound
	}
	return &p, nil
}

func markProposalSuperseded(tx *gorm.DB, p *ActionProposal, now time.Time) error {
	if err := tx.Model(&ActionProposal{}).Where("id = ?", p.ID).
		Updates(map[string]any{"status": ProposalStatusSuperseded, "updated_at": now.UnixMilli()}).Error; err != nil {
		return err
	}
	p.Status = ProposalStatusSuperseded
	p.UpdatedAt = now.UnixMilli()
	return nil
}

// ResolveProposalOption accepts only an option the card showed. The cancel
// option is handled by Cancel, never by Confirm.
func ResolveProposalOption(optionsJSON, requested string) (string, error) {
	return resolveProposalOption(optionsJSON, requested)
}

func resolveProposalOption(optionsJSON, requested string) (string, error) {
	var options []struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal([]byte(optionsJSON), &options); err != nil {
		return "", fmt.Errorf("%w: stored options are invalid", ErrProposalInvalidOption)
	}
	req := strings.TrimSpace(requested)
	allowed := make([]string, 0, len(options))
	for _, opt := range options {
		if opt.Key == "" || opt.Key == "cancel" {
			continue
		}
		allowed = append(allowed, opt.Key)
	}
	if req == "" {
		for _, key := range allowed {
			if key == "confirm" {
				return key, nil
			}
		}
		if len(allowed) == 0 {
			return "", fmt.Errorf("%w: the proposal has no executable option", ErrProposalInvalidOption)
		}
		return "", fmt.Errorf("%w: option is required (%s)", ErrProposalInvalidOption, strings.Join(allowed, " | "))
	}
	for _, key := range allowed {
		if req == key {
			return key, nil
		}
	}
	return "", fmt.Errorf("%w: unsupported option %q", ErrProposalInvalidOption, req)
}
