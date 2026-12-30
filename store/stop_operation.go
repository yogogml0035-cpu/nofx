package store

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

const stopPersistenceMigrationID = "stop_persistence_v1"

// Stop outcomes. A stop is only "succeeded" when the stop intent and the epoch
// revoke are both committed; "pending" keeps the stop-pending mark, "severe"
// means neither the mark nor the database could record the request.
const (
	StopOperationSucceeded = "succeeded"
	StopOperationFailed    = "failed"
	StopOperationPending   = "pending"
	StopOperationSevere    = "severe"
)

const (
	// StopReasonAlreadyStopped marks a confirmed no-op stop: the intent is
	// already persisted, so there is nothing left to revoke.
	StopReasonAlreadyStopped = "already_stopped"
	// StopReasonStaleRunBatch marks a stop that named a batch the trader no
	// longer runs. It must never touch the newer batch.
	StopReasonStaleRunBatch = "stale_run_batch"
)

var (
	// ErrStaleRunBatch is returned when a stop names a run batch the trader is
	// no longer running.
	ErrStaleRunBatch = errors.New("stop names a run batch that is no longer current")
	// ErrStopOperationMissing is returned when the stop's own record cannot be
	// brought to a final state, so the whole stop transaction rolls back.
	ErrStopOperationMissing = errors.New("stop operation row is missing")
	// ErrResponsibilityPending is returned when a destructive change would drop
	// a responsibility that cannot be preserved (A4d).
	ErrResponsibilityPending = errors.New("pending responsibilities cannot be preserved")
)

// StopOperation is the one result row of a stop request. Every field the API
// reports is read back from this row, so a repeated query returns the same
// answer and the response never claims a fact the commit did not produce.
type StopOperation struct {
	ID               string `gorm:"primaryKey;column:id" json:"operation_id"`
	UserID           string `gorm:"column:user_id;not null;index:idx_stop_op_trader,priority:1" json:"-"`
	TraderID         string `gorm:"column:trader_id;not null;index:idx_stop_op_trader,priority:2" json:"trader_id"`
	AccountKey       string `gorm:"column:account_key;not null;default:''" json:"account_key,omitempty"`
	RunID            int64  `gorm:"column:run_id;not null;default:0" json:"run_id"`
	Status           string `gorm:"column:status;not null" json:"status"`
	Reason           string `gorm:"column:reason;not null;default:''" json:"reason,omitempty"`
	IntentWritten    bool   `gorm:"column:intent_written;not null;default:false" json:"intent_written"`
	AuthorityRevoked bool   `gorm:"column:authority_revoked;not null;default:false" json:"authority_revoked"`
	MarkWritten      bool   `gorm:"column:mark_written;not null;default:false" json:"mark_written"`
	// CancelItems is the grid cancel part of the result (ticket 23 fills it as
	// a JSON array of {order_id,status}); the stop itself never cancels here.
	CancelItems string `gorm:"column:cancel_items;not null;default:''" json:"-"`
	CreatedAt   int64  `gorm:"column:created_at;not null;default:0" json:"created_at"`
	UpdatedAt   int64  `gorm:"column:updated_at;not null;default:0" json:"updated_at"`
}

func (StopOperation) TableName() string { return "stop_operations" }

// TraderAccountSegment marks the boundary of one trader's account change. The
// contribution ledger (ticket 19) segments history on these rows; the balance
// difference across the boundary is never counted as profit (L7b).
type TraderAccountSegment struct {
	ID                  int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID              string `gorm:"column:user_id;not null;index:idx_segment_trader,priority:1" json:"-"`
	TraderID            string `gorm:"column:trader_id;not null;index:idx_segment_trader,priority:2" json:"trader_id"`
	FromAccountKey      string `gorm:"column:from_account_key;not null;default:''" json:"from_account_key"`
	ToAccountKey        string `gorm:"column:to_account_key;not null;default:''" json:"to_account_key"`
	FromExchangeID      string `gorm:"column:from_exchange_id;not null;default:''" json:"from_exchange_id"`
	ToExchangeID        string `gorm:"column:to_exchange_id;not null;default:''" json:"to_exchange_id"`
	InitialBalanceReset bool   `gorm:"column:initial_balance_reset;not null;default:false" json:"initial_balance_reset"`
	ChangedAt           int64  `gorm:"column:changed_at;not null;default:0" json:"changed_at"`
}

func (TraderAccountSegment) TableName() string { return "trader_account_segments" }

func migrateStopPersistence(tx *gorm.DB) (int64, error) {
	models := []interface{}{&StopOperation{}, &TraderAccountSegment{}}
	created := int64(0)
	for _, model := range models {
		if tx.Migrator().HasTable(model) {
			continue
		}
		if err := tx.Migrator().CreateTable(model); err != nil {
			return created, fmt.Errorf("create %T: %w", model, err)
		}
		created++
	}
	return created, nil
}

func init() {
	RegisterMigration(Migration{ID: stopPersistenceMigrationID, Run: migrateStopPersistence})
}

// StopOperationStore reads and writes the stop result rows.
type StopOperationStore struct {
	db *gorm.DB
}

func (s *Store) StopOperation() *StopOperationStore {
	return &StopOperationStore{db: s.gdb}
}

// GetOrCreate inserts the operation when its id is new. A repeated id returns
// the stored row so repeated stops and repeated queries share one result.
func (s *StopOperationStore) GetOrCreate(op *StopOperation) (*StopOperation, bool, error) {
	if op == nil || strings.TrimSpace(op.ID) == "" {
		return nil, false, errors.New("stop operation needs an id")
	}
	existing, err := s.Get(op.ID)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	now := time.Now().UTC().UnixMilli()
	if op.CreatedAt == 0 {
		op.CreatedAt = now
	}
	if op.UpdatedAt == 0 {
		op.UpdatedAt = now
	}
	if err := s.db.Create(op).Error; err != nil {
		// A concurrent request with the same id inserted first: return its row.
		if existing, getErr := s.Get(op.ID); getErr == nil {
			return existing, false, nil
		}
		return nil, false, err
	}
	return op, true, nil
}

func (s *StopOperationStore) Get(id string) (*StopOperation, error) {
	var row StopOperation
	if err := s.db.Where("id = ?", id).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// Update writes every observable fact of the operation back to its row.
func (s *StopOperationStore) Update(op *StopOperation) error {
	if op == nil || op.ID == "" {
		return errors.New("stop operation needs an id")
	}
	op.UpdatedAt = time.Now().UTC().UnixMilli()
	return s.db.Save(op).Error
}

// ListByTrader returns one trader's operations, newest first.
func (s *StopOperationStore) ListByTrader(traderID string) ([]StopOperation, error) {
	var rows []StopOperation
	err := s.db.Where("trader_id = ?", traderID).Order("created_at DESC, id DESC").Find(&rows).Error
	return rows, err
}

// RecordAccountSegment appends the boundary of one account change.
func (s *TraderStore) RecordAccountSegment(seg *TraderAccountSegment) error {
	if seg == nil || seg.TraderID == "" {
		return errors.New("account segment needs a trader")
	}
	if seg.ChangedAt == 0 {
		seg.ChangedAt = time.Now().UTC().UnixMilli()
	}
	return s.db.Create(seg).Error
}

// ListAccountSegments returns one trader's account boundaries in order.
func (s *TraderStore) ListAccountSegments(userID, traderID string) ([]TraderAccountSegment, error) {
	var rows []TraderAccountSegment
	err := s.db.Where("user_id = ? AND trader_id = ?", userID, traderID).Order("id ASC").Find(&rows).Error
	return rows, err
}
