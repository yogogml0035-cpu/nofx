package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Account execution states for one real funding account.
const (
	AccountExecutionGranted    = "granted"
	AccountExecutionRevoked    = "revoked"
	AccountExecutionRestricted = "restricted"
)

// Audit events recorded on account_execution_audit.
const (
	AccountAuditGranted         = "granted"
	AccountAuditRevoked         = "revoked"
	AccountAuditRestricted      = "restricted"
	AccountAuditSuperseded      = "superseded"
	AccountAuditStartRejected   = "start_rejected"
	AccountAuditWriteRejected   = "write_rejected"
	AccountAuditIdentityChanged = "identity_changed"
	// AccountAuditStopPending records a stop whose stop-pending mark kept a
	// restart from restoring new risk before the intent was confirmed.
	AccountAuditStopPending = "stop_pending"
)

// ErrAccountBusy is wrapped by AccountBusyError when a live occupant holds the account.
var ErrAccountBusy = errors.New("account is busy")

// ErrExecutionStale rejects an autonomous write whose grant is no longer current.
var ErrExecutionStale = errors.New("execution authority is no longer valid")

// errAccountGrantRace marks a lost insert race inside the grant transaction.
var errAccountGrantRace = errors.New("account execution: grant race")

// AccountBusyError names the occupant that holds an account.
type AccountBusyError struct {
	Occupant AccountOccupant
}

func (e *AccountBusyError) Error() string {
	return ErrAccountBusy.Error() + ": held by trader " + e.Occupant.TraderID
}

func (e *AccountBusyError) Unwrap() error { return ErrAccountBusy }

// IsAccountBusy reports whether err says a live occupant holds the account.
func IsAccountBusy(err error) bool { return errors.Is(err, ErrAccountBusy) }

// AccountOccupant is the trader currently holding an account's execution.
type AccountOccupant struct {
	UserID   string
	TraderID string
	Epoch    int64
}

// AccountExecution is the single row that records who may trade autonomously on
// one real account: the occupying user and trader, a monotonic epoch, the run
// batch of the current grant and the progress of the account state check.
type AccountExecution struct {
	AccountKey       string     `gorm:"primaryKey;column:account_key" json:"account_key"`
	UserID           string     `gorm:"column:user_id;not null;default:''" json:"user_id"`
	TraderID         string     `gorm:"column:trader_id;not null;default:''" json:"trader_id"`
	Epoch            int64      `gorm:"column:epoch;not null;default:0" json:"epoch"`
	RunBatch         string     `gorm:"column:run_batch;not null;default:''" json:"run_batch"`
	Status           string     `gorm:"column:status;not null;default:''" json:"status"`
	RestrictedReason string     `gorm:"column:restricted_reason;not null;default:''" json:"restricted_reason"`
	StateCheckedAt   *time.Time `gorm:"column:state_checked_at" json:"state_checked_at,omitempty"`
	OpenPositions    int        `gorm:"column:open_positions;not null;default:0" json:"open_positions"`
	GrantedAt        *time.Time `gorm:"column:granted_at" json:"granted_at,omitempty"`
	RevokedAt        *time.Time `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
	RevokedReason    string     `gorm:"column:revoked_reason;not null;default:''" json:"revoked_reason,omitempty"`
	UpdatedAt        time.Time  `gorm:"column:updated_at;autoUpdateTime" json:"updated_at"`
}

func (AccountExecution) TableName() string { return "account_execution" }

// AccountExecutionAudit keeps every grant, revoke, restriction and rejected write.
type AccountExecutionAudit struct {
	ID         int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	AccountKey string    `gorm:"column:account_key;not null;index" json:"account_key"`
	UserID     string    `gorm:"column:user_id;not null;default:''" json:"user_id"`
	TraderID   string    `gorm:"column:trader_id;not null;default:''" json:"trader_id"`
	Epoch      int64     `gorm:"column:epoch;not null;default:0" json:"epoch"`
	Event      string    `gorm:"column:event;not null" json:"event"`
	Action     string    `gorm:"column:action;not null;default:''" json:"action"`
	Reason     string    `gorm:"column:reason;not null;default:''" json:"reason"`
	CreatedAt  time.Time `gorm:"column:created_at;autoCreateTime" json:"created_at"`
}

func (AccountExecutionAudit) TableName() string { return "account_execution_audit" }

// AccountExecutionStore stores autonomous execution authority per real account.
type AccountExecutionStore struct {
	db *gorm.DB
}

func NewAccountExecutionStore(db *gorm.DB) *AccountExecutionStore {
	return &AccountExecutionStore{db: db}
}

// DeriveAccountKey folds a verified exchange identity into the internal account
// key shared by every credential of the same funding account. It is a digest so
// the key (and the lock file named after it) carries no plaintext account id.
func DeriveAccountKey(venue, environment, accountID string) string {
	parts := []string{strings.ToLower(strings.TrimSpace(venue)), strings.ToLower(strings.TrimSpace(environment)), strings.TrimSpace(accountID)}
	for _, part := range parts {
		if part == "" {
			return ""
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return hex.EncodeToString(sum[:])
}

func (s *AccountExecutionStore) initTables() error {
	models := []interface{}{&AccountExecution{}, &AccountExecutionAudit{}}
	if s.db.Dialector.Name() != "postgres" {
		return s.db.AutoMigrate(models...)
	}
	// An existing PostgreSQL table is altered column by column, never rebuilt.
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

// Get returns the account's execution row, or nil when the account was never granted.
func (s *AccountExecutionStore) Get(accountKey string) (*AccountExecution, error) {
	var row AccountExecution
	err := s.db.Where("account_key = ?", accountKey).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// Grant gives traderID the account at the next epoch. A live occupant refuses
// the grant unless takeover says its holder is gone (the caller owns the
// account's process lock and found nobody running for it).
func (s *AccountExecutionStore) Grant(accountKey, userID, traderID string, takeover bool, stateCheckedAt time.Time, openPositions int) (*AccountExecution, error) {
	if accountKey == "" || traderID == "" {
		return nil, errors.New("account execution grant needs account_key and trader_id")
	}
	var (
		granted  AccountExecution
		busy     *AccountBusyError
		previous *AccountExecution
	)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var grantErr error
		granted, previous, busy, grantErr = grantInTx(tx, accountKey, userID, traderID, takeover, stateCheckedAt, openPositions)
		return grantErr
	})
	if errors.Is(err, errAccountGrantRace) {
		// A concurrent grant inserted the row first: it is the occupant.
		row, readErr := s.Get(accountKey)
		switch {
		case readErr != nil:
			return nil, readErr
		case row == nil:
			return nil, errAccountGrantRace
		default:
			busy = &AccountBusyError{Occupant: AccountOccupant{UserID: row.UserID, TraderID: row.TraderID, Epoch: row.Epoch}}
			err = nil
		}
	}
	if busy != nil {
		_ = s.Audit(accountKey, userID, traderID, 0, AccountAuditStartRejected, "", "account busy: held by trader "+busy.Occupant.TraderID)
		return nil, busy
	}
	if err != nil {
		return nil, err
	}
	if previous != nil {
		_ = s.Audit(accountKey, previous.UserID, previous.TraderID, previous.Epoch, AccountAuditSuperseded, "", "holder gone; superseded by trader "+traderID)
	}
	_ = s.Audit(accountKey, userID, traderID, granted.Epoch, AccountAuditGranted, "", "")
	return &granted, nil
}

// GrantTx performs the grant inside a caller-owned transaction so an explicit
// start can write the account authority, the run intent and the handover in one
// commit. A busy account is returned to the caller, whose transaction rolls back.
func (s *AccountExecutionStore) GrantTx(tx *gorm.DB, accountKey, userID, traderID string, takeover bool, stateCheckedAt time.Time, openPositions int) (*AccountExecution, *AccountExecution, *AccountBusyError, error) {
	granted, previous, busy, err := grantInTx(tx, accountKey, userID, traderID, takeover, stateCheckedAt, openPositions)
	if err != nil {
		return nil, previous, busy, err
	}
	if busy != nil {
		return nil, previous, busy, nil
	}
	// The same trail as Grant, written in the start transaction so the audit
	// commits or rolls back with the grant it describes.
	audit := NewAccountExecutionStore(tx)
	if previous != nil {
		_ = audit.Audit(accountKey, previous.UserID, previous.TraderID, previous.Epoch, AccountAuditSuperseded, "", "holder gone; superseded by trader "+traderID)
	}
	_ = audit.Audit(accountKey, userID, traderID, granted.Epoch, AccountAuditGranted, "", "")
	return &granted, previous, nil, nil
}

func grantInTx(tx *gorm.DB, accountKey, userID, traderID string, takeover bool, stateCheckedAt time.Time, openPositions int) (AccountExecution, *AccountExecution, *AccountBusyError, error) {
	var (
		granted  AccountExecution
		busy     *AccountBusyError
		previous *AccountExecution
	)
	now := time.Now().UTC()
	checked := stateCheckedAt.UTC()
	// Free, revoked, restricted and re-granted accounts move to the next epoch in one conditional write.
	res := tx.Exec(`UPDATE account_execution SET user_id=?, trader_id=?, epoch=epoch+1, run_batch=?, status=?, restricted_reason='', state_checked_at=?, open_positions=?, granted_at=?, revoked_at=NULL, revoked_reason='', updated_at=? WHERE account_key=? AND (status<>? OR trader_id=?)`,
		userID, traderID, uuid.NewString(), AccountExecutionGranted, checked, openPositions, now, now,
		accountKey, AccountExecutionGranted, traderID)
	if res.Error != nil {
		return granted, nil, nil, res.Error
	}
	if res.RowsAffected == 1 {
		if err := tx.Where("account_key = ?", accountKey).First(&granted).Error; err != nil {
			return granted, nil, nil, err
		}
		if _, err := NewExecutionIntentStore(tx).InvalidatePreparedByMode(accountKey, "", IntentAuthAutonomous, "authority_superseded"); err != nil {
			return granted, nil, nil, err
		}
		return granted, nil, nil, nil
	}

	err := tx.Where("account_key = ?", accountKey).First(&granted).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		granted = AccountExecution{
			AccountKey: accountKey, UserID: userID, TraderID: traderID, Epoch: 1,
			RunBatch: uuid.NewString(), Status: AccountExecutionGranted,
			StateCheckedAt: &checked, OpenPositions: openPositions, GrantedAt: &now, UpdatedAt: now,
		}
		if err := tx.Create(&granted).Error; err != nil {
			return granted, nil, nil, errAccountGrantRace
		}
	case err != nil:
		return granted, nil, nil, err
	case granted.Status == AccountExecutionGranted && granted.TraderID != traderID && !takeover:
		busy = &AccountBusyError{Occupant: AccountOccupant{UserID: granted.UserID, TraderID: granted.TraderID, Epoch: granted.Epoch}}
	default:
		previous = &AccountExecution{UserID: granted.UserID, TraderID: granted.TraderID, Epoch: granted.Epoch}
		granted = AccountExecution{
			AccountKey: accountKey, UserID: userID, TraderID: traderID, Epoch: granted.Epoch + 1,
			RunBatch: uuid.NewString(), Status: AccountExecutionGranted,
			StateCheckedAt: &checked, OpenPositions: openPositions, GrantedAt: &now, UpdatedAt: now,
		}
		if err := tx.Save(&granted).Error; err != nil {
			return granted, nil, nil, err
		}
		if _, err := NewExecutionIntentStore(tx).InvalidatePreparedByMode(accountKey, "", IntentAuthAutonomous, "authority_superseded"); err != nil {
			return granted, nil, nil, err
		}
	}
	return granted, previous, busy, nil
}

// Revoke ends the grant of one trader at one epoch. A late revoke from an older
// epoch leaves the current holder untouched.
func (s *AccountExecutionStore) Revoke(accountKey, traderID string, epoch int64, reason string) error {
	now := time.Now().UTC()
	res := s.db.Model(&AccountExecution{}).
		Where("account_key = ? AND trader_id = ? AND epoch = ? AND status = ?", accountKey, traderID, epoch, AccountExecutionGranted).
		Updates(map[string]interface{}{
			"status":         AccountExecutionRevoked,
			"revoked_at":     now,
			"revoked_reason": reason,
			"updated_at":     now,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 1 {
		// A revoked grant kills every decision that was only prepared: a stop
		// or a takeover wins over an uncommitted old action (AC-02/AC-03).
		if _, err := (&ExecutionIntentStore{db: s.db}).invalidatePrepared(
			accountKey, "", "", "authority_revoked: "+reason); err != nil {
			return err
		}
		return s.Audit(accountKey, "", traderID, epoch, AccountAuditRevoked, "", reason)
	}
	return nil
}

// Restrict freezes an account that has no live runner: nobody is picked and
// the next explicit grant still gets the next epoch.
func (s *AccountExecutionStore) Restrict(accountKey, reason string, stateCheckedAt *time.Time, openPositions int) error {
	now := time.Now().UTC()
	res := s.db.Model(&AccountExecution{}).
		Where("account_key = ? AND status <> ?", accountKey, AccountExecutionGranted).
		Updates(map[string]interface{}{
			"user_id":           "",
			"trader_id":         "",
			"run_batch":         "",
			"status":            AccountExecutionRestricted,
			"restricted_reason": reason,
			"state_checked_at":  stateCheckedAt,
			"open_positions":    openPositions,
			"granted_at":        nil,
			"revoked_at":        nil,
			"revoked_reason":    "",
			"updated_at":        now,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		var count int64
		if err := s.db.Model(&AccountExecution{}).Where("account_key = ?", accountKey).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return nil // a live grant is never displaced
		}
		if err := s.db.Create(&AccountExecution{
			AccountKey: accountKey, Status: AccountExecutionRestricted, RestrictedReason: reason,
			StateCheckedAt: stateCheckedAt, OpenPositions: openPositions, UpdatedAt: now,
		}).Error; err != nil {
			return err
		}
	}
	return s.Audit(accountKey, "", "", 0, AccountAuditRestricted, "", reason)
}

// Audit appends one account execution event.
func (s *AccountExecutionStore) Audit(accountKey, userID, traderID string, epoch int64, event, action, reason string) error {
	return s.db.Create(&AccountExecutionAudit{
		AccountKey: accountKey, UserID: userID, TraderID: traderID, Epoch: epoch,
		Event: event, Action: action, Reason: reason,
	}).Error
}

// ExecutionAuthority is the in-process handle of one grant. It rejects every
// autonomous exchange write once the account row no longer carries this epoch.
type ExecutionAuthority struct {
	store    *AccountExecutionStore
	grant    AccountExecution
	revoked  atomic.Bool
	settled  atomic.Bool
	rejected atomic.Bool
}

// Authority returns the write guard for a granted row.
func (s *AccountExecutionStore) Authority(grant *AccountExecution) *ExecutionAuthority {
	return &ExecutionAuthority{store: s, grant: *grant}
}

// AccountKey names the real account this grant belongs to.
func (a *ExecutionAuthority) AccountKey() string {
	if a == nil {
		return ""
	}
	return a.grant.AccountKey
}

// Valid reports whether this grant was never revoked or superseded in this process.
func (a *ExecutionAuthority) Valid() bool {
	return a != nil && !a.revoked.Load() && !a.rejected.Load()
}

// AuthorizeWrite lets a write through while the grant is current.
func (a *ExecutionAuthority) AuthorizeWrite(action string) error {
	if a == nil {
		return nil
	}
	if !a.revoked.Load() && !a.rejected.Load() {
		current, err := a.store.Get(a.grant.AccountKey)
		if err != nil {
			// An unreadable account row cannot prove exclusivity: refuse the write.
			return fmt.Errorf("%w: account state unreadable: %v", ErrExecutionStale, err)
		}
		if current == nil || current.Status != AccountExecutionGranted ||
			current.Epoch != a.grant.Epoch || current.TraderID != a.grant.TraderID {
			a.rejected.Store(true)
		}
	}
	if a.revoked.Load() || a.rejected.Load() {
		_ = a.store.Audit(a.grant.AccountKey, a.grant.UserID, a.grant.TraderID, a.grant.Epoch,
			AccountAuditWriteRejected, action, "epoch no longer current")
		return fmt.Errorf("%w: trader %s epoch %d may not %s", ErrExecutionStale,
			a.grant.TraderID, a.grant.Epoch, action)
	}
	return nil
}

// Revoke ends this grant and makes every later write of the instance fail.
// A second revoke is a no-op: a stop transaction or an earlier revoke already
// wrote the row, and the late run-exited call must not write it again.
func (a *ExecutionAuthority) Revoke(reason string) error {
	a.revoked.Store(true)
	if !a.settled.CompareAndSwap(false, true) {
		return nil
	}
	return a.store.Revoke(a.grant.AccountKey, a.grant.TraderID, a.grant.Epoch, reason)
}

// Freeze closes the in-process write gate without touching the row. A stop
// freezes the instance first, then commits the intent and the epoch revoke in
// one transaction; a failed commit still leaves this instance unable to write.
func (a *ExecutionAuthority) Freeze() {
	if a == nil {
		return
	}
	a.revoked.Store(true)
}

func (s *AccountExecutionStore) ListAudit(accountKey string) ([]AccountExecutionAudit, error) {
	var rows []AccountExecutionAudit
	err := s.db.Where("account_key = ?", accountKey).Order("id ASC").Find(&rows).Error
	return rows, err
}
