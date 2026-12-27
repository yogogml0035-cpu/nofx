package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"nofx/canonical"

	"gorm.io/gorm"
)

const positionManagementMigrationID = "position_management_v1"

// One position lifecycle is the interval in which one real account holds a
// non-zero position on one contract and side. It starts at the zero -> non-zero
// boundary and ends when the position returns to zero. A close and a reopen on
// the same contract therefore produce two lifecycles with different ids.
const (
	LifecycleOriginPredecessor = "predecessor"
	LifecycleOriginManual      = "manual"
	LifecycleOriginExternal    = "external"
	LifecycleOriginSelf        = "self"
	LifecycleOriginUnknown     = "unknown"

	LifecycleRestrictionNone       = ""
	LifecycleRestrictionManualOnly = "manual_only"
	LifecycleRestrictionNoTouch    = "no_touch"

	PeriodEndManualOnly    = "manual_only"
	PeriodEndRotated       = "rotated"
	PeriodEndClosed        = "position_closed"
	PeriodStartTakeover    = "takeover"
	PeriodStartAutoAdopt   = "auto_adopt"
	PeriodStartPredecessor = "predecessor"
)

func init() {
	RegisterMigration(Migration{ID: positionManagementMigrationID, Run: migratePositionManagement})
}

// PositionLifecycle is the current row of one lifecycle interval. It carries
// the management permission, the restriction and the revision that every
// autonomous action is checked against.
type PositionLifecycle struct {
	ID               string  `gorm:"primaryKey;column:id" json:"id"`
	AccountKey       string  `gorm:"column:account_key;not null;index:idx_lifecycle_account" json:"account_key"`
	Contract         string  `gorm:"column:contract;not null" json:"contract"`
	Side             string  `gorm:"column:side;not null" json:"side"`
	StartAt          int64   `gorm:"column:start_at;not null" json:"start_at"`
	StartPrecision   string  `gorm:"column:start_precision;not null;default:'observed'" json:"start_precision"`
	EndAt            int64   `gorm:"column:end_at;not null;default:0" json:"end_at"`
	EndReason        string  `gorm:"column:end_reason;not null;default:''" json:"end_reason"`
	Quantity         float64 `gorm:"column:quantity;not null;default:0" json:"quantity"`
	EntryPrice       float64 `gorm:"column:entry_price;not null;default:0" json:"entry_price"`
	MarkPrice        float64 `gorm:"column:mark_price;not null;default:0" json:"mark_price"`
	MarkTime         int64   `gorm:"column:mark_time;not null;default:0" json:"mark_time"`
	Origin           string  `gorm:"column:origin;not null;default:'unknown'" json:"origin"`
	ManagerTraderID  string  `gorm:"column:manager_trader_id;not null;default:''" json:"manager_trader_id"`
	CanManage        bool    `gorm:"column:can_manage;not null;default:false" json:"can_manage"`
	CanAddRisk       bool    `gorm:"column:can_add_risk;not null;default:false" json:"can_add_risk"`
	Restriction      string  `gorm:"column:restriction;not null;default:''" json:"restriction"`
	RestrictionUntil int64   `gorm:"column:restriction_until;not null;default:0" json:"restriction_until"`
	ExposureKnown    bool    `gorm:"column:exposure_known;not null;default:true" json:"exposure_known"`
	ConflictPending  bool    `gorm:"column:conflict_pending;not null;default:false" json:"conflict_pending"`
	PendingChoice    string  `gorm:"column:pending_choice;not null;default:''" json:"pending_choice"`
	Revision         int64   `gorm:"column:revision;not null;default:1" json:"revision"`
	CreatedAt        int64   `gorm:"column:created_at" json:"created_at"`
	UpdatedAt        int64   `gorm:"column:updated_at" json:"updated_at"`
}

func (PositionLifecycle) TableName() string { return "position_lifecycles" }

// RestrictionActive reports whether the lifecycle currently blocks autonomous
// action. A manual-only restriction never expires; a timed no-touch ends at
// its deadline.
func (l *PositionLifecycle) RestrictionActive(nowMs int64) bool {
	if l == nil {
		return false
	}
	switch l.Restriction {
	case LifecycleRestrictionManualOnly:
		return true
	case LifecycleRestrictionNoTouch:
		return l.RestrictionUntil <= 0 || nowMs < l.RestrictionUntil
	default:
		return false
	}
}

// PositionManagementPeriod records who managed one lifecycle between two
// instants. It is append-only: closing a period only writes ended_at and
// end_reason, never rewrites its start or its handover mark. A period with
// ended_at = 0 is the open one.
type PositionManagementPeriod struct {
	ID            int64   `gorm:"primaryKey;autoIncrement" json:"id"`
	LifecycleID   string  `gorm:"column:lifecycle_id;not null;uniqueIndex:idx_period_lifecycle_start,priority:1" json:"lifecycle_id"`
	AccountKey    string  `gorm:"column:account_key;not null;index:idx_period_account" json:"account_key"`
	TraderID      string  `gorm:"column:trader_id;not null;default:''" json:"trader_id"`
	UserID        string  `gorm:"column:user_id;not null;default:''" json:"user_id"`
	StartedAt     int64   `gorm:"column:started_at;not null;uniqueIndex:idx_period_lifecycle_start,priority:2" json:"started_at"`
	EndedAt       int64   `gorm:"column:ended_at;not null;default:0" json:"ended_at"`
	EndReason     string  `gorm:"column:end_reason;not null;default:''" json:"end_reason"`
	Origin        string  `gorm:"column:origin;not null;default:''" json:"origin"`
	Authorization string  `gorm:"column:authorization;not null;default:''" json:"authorization"`
	MarkPrice     float64 `gorm:"column:mark_price;not null;default:0" json:"mark_price"`
	MarkTime      int64   `gorm:"column:mark_time;not null;default:0" json:"mark_time"`
	MarkQuantity  float64 `gorm:"column:mark_quantity;not null;default:0" json:"mark_quantity"`
	MarkSource    string  `gorm:"column:mark_source;not null;default:''" json:"mark_source"`
	CreatedAt     int64   `gorm:"column:created_at" json:"created_at"`
}

func (PositionManagementPeriod) TableName() string { return "position_management_periods" }

// PositionManagementStore stores lifecycles and management periods.
type PositionManagementStore struct {
	db *gorm.DB
}

// PositionManagement returns the lifecycle and management-period store.
func (s *Store) PositionManagement() *PositionManagementStore {
	return &PositionManagementStore{db: s.gdb}
}

// NewPositionManagementStore builds the store on a caller-owned connection,
// which may be a transaction.
func NewPositionManagementStore(db *gorm.DB) *PositionManagementStore {
	return &PositionManagementStore{db: db}
}

// LifecycleID derives the stable id of one lifecycle interval from the real
// account, the contract, the side and the zero -> non-zero start instant.
func LifecycleID(accountKey, contract, side string, startAt int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x1f%s\x1f%s\x1f%d",
		accountKey, canonical.Symbol(contract), canonical.Side(side), startAt)))
	return "lc_" + hex.EncodeToString(sum[:16])
}

// PositionLifecycleKey is the in-memory key of one contract and side.
func PositionLifecycleKey(contract, side string) string {
	return canonical.Symbol(contract) + "_" + canonical.Side(side)
}

func migratePositionManagement(tx *gorm.DB) (int64, error) {
	models := []interface{}{&PositionLifecycle{}, &PositionManagementPeriod{}}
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

// GetLifecycle reads one lifecycle by id.
func (s *PositionManagementStore) GetLifecycle(id string) (*PositionLifecycle, error) {
	if id == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var row PositionLifecycle
	err := s.db.Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// OpenLifecycleByKey returns the lifecycle of contract/side that is still open.
func (s *PositionManagementStore) OpenLifecycleByKey(accountKey, contract, side string) (*PositionLifecycle, error) {
	var row PositionLifecycle
	err := s.db.Where("account_key = ? AND contract = ? AND side = ? AND end_at = 0",
		accountKey, canonical.Symbol(contract), canonical.Side(side)).
		Order("start_at DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// ObservePosition records one non-zero position. It opens a lifecycle when
// none is open and refreshes quantity, entry and mark. A change of quantity or
// entry price bumps the revision, which invalidates every action that was
// prepared against the previous state.
func (s *PositionManagementStore) ObservePosition(accountKey, contract, side string, quantity, entryPrice, markPrice float64, markTime int64, origin string, startAt, now int64) (*PositionLifecycle, error) {
	return observePosition(s.db, accountKey, contract, side, quantity, entryPrice, markPrice, markTime, origin, startAt, now)
}

// ObservePositionTx is ObservePosition inside a caller-owned transaction.
func (s *PositionManagementStore) ObservePositionTx(tx *gorm.DB, accountKey, contract, side string, quantity, entryPrice, markPrice float64, markTime int64, origin string, startAt, now int64) (*PositionLifecycle, error) {
	return observePosition(tx, accountKey, contract, side, quantity, entryPrice, markPrice, markTime, origin, startAt, now)
}

func observePosition(db *gorm.DB, accountKey, contract, side string, quantity, entryPrice, markPrice float64, markTime int64, origin string, startAt, now int64) (*PositionLifecycle, error) {
	if accountKey == "" || canonical.Symbol(contract) == "" || canonical.Side(side) == "" {
		return nil, errors.New("lifecycle observation needs account, contract and side")
	}
	if quantity <= 0 {
		return nil, errors.New("lifecycle observation needs a non-zero quantity")
	}
	if startAt <= 0 || startAt > now {
		startAt = now
	}
	symbol, direction := canonical.Symbol(contract), canonical.Side(side)
	var row PositionLifecycle
	err := db.Where("account_key = ? AND contract = ? AND side = ? AND end_at = 0", accountKey, symbol, direction).
		Order("start_at DESC").First(&row).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		row = PositionLifecycle{
			ID: LifecycleID(accountKey, symbol, direction, startAt), AccountKey: accountKey,
			Contract: symbol, Side: direction, StartAt: startAt, StartPrecision: "observed",
			Quantity: quantity, EntryPrice: entryPrice, MarkPrice: markPrice, MarkTime: markTime,
			Origin: origin, ExposureKnown: true, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		if err := db.Create(&row).Error; err != nil {
			return nil, fmt.Errorf("open lifecycle %s %s: %w", direction, symbol, err)
		}
		return &row, nil
	case err != nil:
		return nil, err
	}
	updates := map[string]interface{}{
		"quantity": quantity, "entry_price": entryPrice,
		"mark_price": markPrice, "mark_time": markTime, "updated_at": now,
	}
	if origin != "" && row.Origin == LifecycleOriginUnknown {
		updates["origin"] = origin
		row.Origin = origin
	}
	if !nearlyEqual(row.Quantity, quantity) || !nearlyEqual(row.EntryPrice, entryPrice) {
		updates["revision"] = gorm.Expr("revision + 1")
		row.Revision++
	}
	if err := db.Model(&PositionLifecycle{}).Where("id = ?", row.ID).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("refresh lifecycle %s: %w", row.ID, err)
	}
	row.Quantity, row.EntryPrice, row.MarkPrice, row.MarkTime, row.UpdatedAt = quantity, entryPrice, markPrice, markTime, now
	return &row, nil
}

// CloseMissingLifecycles ends every open lifecycle of the account whose
// contract/side is not in the observed set. It returns how many were closed.
func (s *PositionManagementStore) CloseMissingLifecycles(accountKey string, observed map[string]bool, now int64, reason string) (int64, error) {
	return closeMissingLifecycles(s.db, accountKey, observed, now, reason)
}

// CloseMissingLifecyclesTx is CloseMissingLifecycles inside a transaction.
func (s *PositionManagementStore) CloseMissingLifecyclesTx(tx *gorm.DB, accountKey string, observed map[string]bool, now int64, reason string) (int64, error) {
	return closeMissingLifecycles(tx, accountKey, observed, now, reason)
}

func closeMissingLifecycles(db *gorm.DB, accountKey string, observed map[string]bool, now int64, reason string) (int64, error) {
	var open []PositionLifecycle
	if err := db.Where("account_key = ? AND end_at = 0", accountKey).Find(&open).Error; err != nil {
		return 0, err
	}
	closed := int64(0)
	for _, row := range open {
		if observed[PositionLifecycleKey(row.Contract, row.Side)] {
			continue
		}
		res := db.Model(&PositionLifecycle{}).Where("id = ? AND end_at = 0", row.ID).
			Updates(map[string]interface{}{"end_at": now, "end_reason": reason, "revision": gorm.Expr("revision + 1"), "updated_at": now})
		if res.Error != nil {
			return closed, res.Error
		}
		if res.RowsAffected == 1 {
			if err := closeOpenPeriod(db, row.ID, "", now, PeriodEndClosed); err != nil {
				return closed, err
			}
			closed++
		}
	}
	return closed, nil
}

// OpenPeriodTx appends one management period. The previous open period of the
// lifecycle is closed first, so at most one period is open at a time.
func (s *PositionManagementStore) OpenPeriodTx(tx *gorm.DB, period *PositionManagementPeriod) error {
	return openPeriod(tx, period)
}

// OpenPeriod appends one management period outside a transaction.
func (s *PositionManagementStore) OpenPeriod(period *PositionManagementPeriod) error {
	return openPeriod(s.db, period)
}

func openPeriod(db *gorm.DB, period *PositionManagementPeriod) error {
	if period == nil || period.LifecycleID == "" || period.StartedAt <= 0 {
		return errors.New("management period needs a lifecycle and a start")
	}
	if period.CreatedAt == 0 {
		period.CreatedAt = period.StartedAt
	}
	if err := closeOpenPeriod(db, period.LifecycleID, "", period.StartedAt, PeriodEndRotated); err != nil {
		return err
	}
	if err := db.Create(period).Error; err != nil {
		return fmt.Errorf("open management period for %s: %w", period.LifecycleID, err)
	}
	return nil
}

// CloseOpenPeriodTx ends the open period of one lifecycle.
func (s *PositionManagementStore) CloseOpenPeriodTx(tx *gorm.DB, lifecycleID, traderID string, endedAt int64, reason string) error {
	return closeOpenPeriod(tx, lifecycleID, traderID, endedAt, reason)
}

// CloseOpenPeriod ends the open period of one lifecycle outside a transaction.
func (s *PositionManagementStore) CloseOpenPeriod(lifecycleID, traderID string, endedAt int64, reason string) error {
	return closeOpenPeriod(s.db, lifecycleID, traderID, endedAt, reason)
}

// CloseLifecycle ends one lifecycle interval.
func (s *PositionManagementStore) CloseLifecycle(id string, endAt int64, reason string) error {
	res := s.db.Model(&PositionLifecycle{}).Where("id = ? AND end_at = 0", id).
		Updates(map[string]interface{}{"end_at": endAt, "end_reason": reason, "revision": gorm.Expr("revision + 1"), "updated_at": endAt})
	if res.Error != nil {
		return res.Error
	}
	return closeOpenPeriod(s.db, id, "", endAt, PeriodEndClosed)
}

// SetPendingChoice records a handover choice that is executed after the start
// transaction commits (add protection or close).
func (s *PositionManagementStore) SetPendingChoice(id, choice string) error {
	return s.db.Model(&PositionLifecycle{}).Where("id = ?", id).
		Updates(map[string]interface{}{"pending_choice": choice, "updated_at": time.Now().UTC().UnixMilli()}).Error
}

func closeOpenPeriod(db *gorm.DB, lifecycleID, traderID string, endedAt int64, reason string) error {
	query := db.Model(&PositionManagementPeriod{}).
		Where("lifecycle_id = ? AND ended_at = 0", lifecycleID)
	if traderID != "" {
		query = query.Where("trader_id = ?", traderID)
	}
	return query.Updates(map[string]interface{}{"ended_at": endedAt, "end_reason": reason}).Error
}

// OpenPeriodForTrader reports the open period a trader holds on one
// contract/side, if any.
func (s *PositionManagementStore) OpenPeriodForTrader(traderID, contract, side string) (*PositionManagementPeriod, error) {
	if traderID == "" {
		return nil, nil
	}
	var period PositionManagementPeriod
	err := s.db.Table("position_management_periods AS p").
		Select("p.*").
		Joins("JOIN position_lifecycles l ON l.id = p.lifecycle_id").
		Where("p.trader_id = ? AND p.ended_at = 0 AND l.contract = ? AND l.side = ? AND l.end_at = 0",
			traderID, canonical.Symbol(contract), canonical.Side(side)).
		Order("p.started_at DESC").First(&period).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &period, nil
}

// ManagedLifecycle returns the open lifecycle a trader currently holds an open
// management period on, or nil. It is the runtime ownership lookup.
func (s *PositionManagementStore) ManagedLifecycle(traderID, contract, side string) (*PositionLifecycle, error) {
	if traderID == "" {
		return nil, nil
	}
	var lifecycle PositionLifecycle
	err := s.db.Table("position_lifecycles AS l").
		Select("l.*").
		Joins("JOIN position_management_periods p ON p.lifecycle_id = l.id").
		Where("p.trader_id = ? AND p.ended_at = 0 AND l.contract = ? AND l.side = ? AND l.end_at = 0",
			traderID, canonical.Symbol(contract), canonical.Side(side)).
		Order("p.started_at DESC").First(&lifecycle).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &lifecycle, nil
}

// ListPeriods returns every period of one lifecycle, oldest first.
func (s *PositionManagementStore) ListPeriods(lifecycleID string) ([]PositionManagementPeriod, error) {
	var periods []PositionManagementPeriod
	err := s.db.Where("lifecycle_id = ?", lifecycleID).Order("started_at ASC").Find(&periods).Error
	return periods, err
}

// ErrLifecycleRevisionConflict reports a management change made against a
// lifecycle revision that is no longer current.
var ErrLifecycleRevisionConflict = errors.New("position lifecycle revision changed")

// SetRestrictionTx writes a manual-only or timed no-touch restriction. The
// conditional revision update makes a stale request fail instead of
// overwriting a newer state, and the new revision invalidates old plans.
func (s *PositionManagementStore) SetRestrictionTx(tx *gorm.DB, lifecycleID, restriction string, until, expectedRevision int64) (*PositionLifecycle, error) {
	now := time.Now().UTC().UnixMilli()
	res := tx.Model(&PositionLifecycle{}).
		Where("id = ? AND revision = ? AND end_at = 0", lifecycleID, expectedRevision).
		Updates(map[string]interface{}{
			"restriction": restriction, "restriction_until": until,
			"revision": gorm.Expr("revision + 1"), "updated_at": now,
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected != 1 {
		return nil, ErrLifecycleRevisionConflict
	}
	var row PositionLifecycle
	if err := tx.Where("id = ?", lifecycleID).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// ListOpenByAccount returns every open lifecycle of one real account.
func (s *PositionManagementStore) ListOpenByAccount(accountKey string) ([]PositionLifecycle, error) {
	var rows []PositionLifecycle
	err := s.db.Where("account_key = ? AND end_at = 0", accountKey).Order("contract ASC, side ASC").Find(&rows).Error
	return rows, err
}

// AccountExposureUnknown reports whether any open lifecycle of the account
// carries an exposure that could not be bounded. New risk is then refused for
// the whole account, not only for the affected contract.
func (s *PositionManagementStore) AccountExposureUnknown(accountKey string) (bool, error) {
	var count int64
	err := s.db.Model(&PositionLifecycle{}).
		Where("account_key = ? AND end_at = 0 AND exposure_known = ?", accountKey, false).
		Count(&count).Error
	return count > 0, err
}

func nearlyEqual(a, b float64) bool {
	if a == b {
		return true
	}
	scale := a
	if scale < 0 {
		scale = -scale
	}
	if b > scale {
		scale = b
	} else if -b > scale {
		scale = -b
	}
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff <= scale*1e-9
}
