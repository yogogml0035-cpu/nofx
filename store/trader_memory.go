package store

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"nofx/canonical"

	"gorm.io/gorm"
)

const (
	MemoryStatusActive      = "active"
	MemoryStatusExpired     = "expired"
	MemoryStatusInvalidated = "invalidated"
	MemoryStatusClosed      = "closed"
)

// TraderMemory stores a structured, time-bounded trading hypothesis scoped strictly to one trader.
type TraderMemory struct {
	ID               int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	TraderID         string `gorm:"column:trader_id;not null;index:idx_trader_memory_lookup" json:"trader_id"`
	Symbol           string `gorm:"column:symbol;not null;default:'';index:idx_trader_memory_lookup" json:"symbol"`
	Thesis           string `gorm:"column:thesis;not null" json:"thesis"`
	KeyLevels        string `gorm:"column:key_levels;not null;default:''" json:"key_levels"`
	TriggerCond      string `gorm:"column:trigger_cond;not null;default:''" json:"trigger_cond"`
	InvalidationCond string `gorm:"column:invalidation_cond;not null;default:''" json:"invalidation_cond"`
	Status           string `gorm:"column:status;not null;default:'active';index:idx_trader_memory_lookup" json:"status"`
	ExpiresAtMs      int64  `gorm:"column:expires_at_ms;not null;default:0" json:"expires_at_ms"`
	CreatedAtMs      int64  `gorm:"column:created_at_ms;not null" json:"created_at_ms"`
	UpdatedAtMs      int64  `gorm:"column:updated_at_ms;not null" json:"updated_at_ms"`
}

func (TraderMemory) TableName() string { return "trader_memories" }

type TraderMemoryStore struct {
	db *gorm.DB
}

func NewTraderMemoryStore(db *gorm.DB) *TraderMemoryStore {
	return &TraderMemoryStore{db: db}
}

func (s *TraderMemoryStore) initTables() error {
	return s.db.AutoMigrate(&TraderMemory{})
}

// Upsert inserts a new active memory or updates an existing record scoped strictly by TraderID.
func (s *TraderMemoryStore) Upsert(mem *TraderMemory) error {
	if mem == nil {
		return fmt.Errorf("trader memory is nil")
	}
	mem.TraderID = strings.TrimSpace(mem.TraderID)
	if mem.TraderID == "" {
		return fmt.Errorf("trader_id is required")
	}
	mem.Thesis = strings.TrimSpace(mem.Thesis)
	if mem.Thesis == "" {
		return fmt.Errorf("thesis is required")
	}
	mem.Symbol = canonical.Symbol(mem.Symbol)
	if mem.Status == "" {
		mem.Status = MemoryStatusActive
	}
	nowMs := time.Now().UTC().UnixMilli()
	if mem.CreatedAtMs <= 0 {
		mem.CreatedAtMs = nowMs
	}
	mem.UpdatedAtMs = nowMs

	if mem.ID != 0 {
		res := s.db.Model(&TraderMemory{}).
			Where("id = ? AND trader_id = ?", mem.ID, mem.TraderID).
			Updates(map[string]any{
				"symbol":            mem.Symbol,
				"thesis":            mem.Thesis,
				"key_levels":        mem.KeyLevels,
				"trigger_cond":      mem.TriggerCond,
				"invalidation_cond": mem.InvalidationCond,
				"status":            mem.Status,
				"expires_at_ms":     mem.ExpiresAtMs,
				"updated_at_ms":     nowMs,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("trader memory %d not found for trader %s", mem.ID, mem.TraderID)
		}
		return nil
	}

	if mem.Symbol != "" && mem.Status == MemoryStatusActive {
		var existing TraderMemory
		err := s.db.Where("trader_id = ? AND symbol = ? AND status = ?", mem.TraderID, mem.Symbol, MemoryStatusActive).
			Order("updated_at_ms DESC").
			First(&existing).Error
		if err == nil {
			existing.Thesis = mem.Thesis
			existing.KeyLevels = mem.KeyLevels
			existing.TriggerCond = mem.TriggerCond
			existing.InvalidationCond = mem.InvalidationCond
			existing.ExpiresAtMs = mem.ExpiresAtMs
			existing.UpdatedAtMs = nowMs
			if err := s.db.Save(&existing).Error; err != nil {
				return err
			}
			mem.ID = existing.ID
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	return s.db.Create(mem).Error
}

// ExpireStale marks active memories whose TTL elapsed as expired.
func (s *TraderMemoryStore) ExpireStale(traderID string, nowMs int64) (int64, error) {
	if nowMs <= 0 {
		nowMs = time.Now().UTC().UnixMilli()
	}
	q := s.db.Model(&TraderMemory{}).
		Where("status = ? AND expires_at_ms > 0 AND expires_at_ms <= ?", MemoryStatusActive, nowMs)
	if strings.TrimSpace(traderID) != "" {
		q = q.Where("trader_id = ?", strings.TrimSpace(traderID))
	}
	res := q.Updates(map[string]any{
		"status":        MemoryStatusExpired,
		"updated_at_ms": nowMs,
	})
	return res.RowsAffected, res.Error
}

// ListActive expires stale entries first and returns active memories strictly for traderID.
func (s *TraderMemoryStore) ListActive(traderID string, nowMs int64, limit int) ([]*TraderMemory, error) {
	traderID = strings.TrimSpace(traderID)
	if traderID == "" {
		return nil, fmt.Errorf("trader_id is required")
	}
	if nowMs <= 0 {
		nowMs = time.Now().UTC().UnixMilli()
	}
	if _, err := s.ExpireStale(traderID, nowMs); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	var rows []*TraderMemory
	err := s.db.Where("trader_id = ? AND status = ?", traderID, MemoryStatusActive).
		Order("updated_at_ms DESC").
		Limit(limit).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// InvalidateSymbol deterministically clears active memories for a symbol (e.g. position closed or thesis invalidated).
func (s *TraderMemoryStore) InvalidateSymbol(traderID, symbol, status string, nowMs int64) (int64, error) {
	traderID = strings.TrimSpace(traderID)
	if traderID == "" {
		return 0, fmt.Errorf("trader_id is required")
	}
	if status != MemoryStatusClosed && status != MemoryStatusInvalidated && status != MemoryStatusExpired {
		status = MemoryStatusInvalidated
	}
	if nowMs <= 0 {
		nowMs = time.Now().UTC().UnixMilli()
	}
	q := s.db.Model(&TraderMemory{}).
		Where("trader_id = ? AND symbol = ? AND status = ?", traderID, canonical.Symbol(symbol), MemoryStatusActive)
	res := q.Updates(map[string]any{
		"status":        status,
		"updated_at_ms": nowMs,
	})
	return res.RowsAffected, res.Error
}
