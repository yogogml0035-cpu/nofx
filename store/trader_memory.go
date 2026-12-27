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
// Optional predictive watchpoint fields (WatchAbove, WatchBelow, WatchZoneLow, WatchZoneHigh)
// allow the zero-LLM-cost watchpoint monitor to wake the decision Harness right when price
// reaches the planned entry/breakout zone instead of waiting for the next 15m candle close.
type TraderMemory struct {
	ID                int64   `gorm:"primaryKey;autoIncrement" json:"id"`
	TraderID          string  `gorm:"column:trader_id;not null;index:idx_trader_memory_lookup" json:"trader_id"`
	Symbol            string  `gorm:"column:symbol;not null;default:'';index:idx_trader_memory_lookup" json:"symbol"`
	Thesis            string  `gorm:"column:thesis;not null" json:"thesis"`
	KeyLevels         string  `gorm:"column:key_levels;not null;default:''" json:"key_levels"`
	TriggerCond       string  `gorm:"column:trigger_cond;not null;default:''" json:"trigger_cond"`
	InvalidationCond  string  `gorm:"column:invalidation_cond;not null;default:''" json:"invalidation_cond"`
	Bias              string  `gorm:"column:bias;not null;default:''" json:"bias,omitempty"`
	SetupType         string  `gorm:"column:setup_type;not null;default:''" json:"setup_type,omitempty"`
	WatchAbove        float64 `gorm:"column:watch_above;not null;default:0" json:"watch_above,omitempty"`
	WatchBelow        float64 `gorm:"column:watch_below;not null;default:0" json:"watch_below,omitempty"`
	WatchZoneLow      float64 `gorm:"column:watch_zone_low;not null;default:0" json:"watch_zone_low,omitempty"`
	WatchZoneHigh     float64 `gorm:"column:watch_zone_high;not null;default:0" json:"watch_zone_high,omitempty"`
	ConfirmTimeframe  string  `gorm:"column:confirm_timeframe;not null;default:''" json:"confirm_timeframe,omitempty"`
	InvalidateAbove   float64 `gorm:"column:invalidate_above;not null;default:0" json:"invalidate_above,omitempty"`
	InvalidateBelow   float64 `gorm:"column:invalidate_below;not null;default:0" json:"invalidate_below,omitempty"`
	PlannedEntry      float64 `gorm:"column:planned_entry;not null;default:0" json:"planned_entry,omitempty"`
	PlannedSL         float64 `gorm:"column:planned_sl;not null;default:0" json:"planned_sl,omitempty"`
	PlannedTP         float64 `gorm:"column:planned_tp;not null;default:0" json:"planned_tp,omitempty"`
	PlannedLeverage   int     `gorm:"column:planned_leverage;not null;default:0" json:"planned_leverage,omitempty"`
	LastTriggeredAtMs int64   `gorm:"column:last_triggered_at_ms;not null;default:0" json:"last_triggered_at_ms,omitempty"`
	TriggerCount      int     `gorm:"column:trigger_count;not null;default:0" json:"trigger_count,omitempty"`
	Status            string  `gorm:"column:status;not null;default:'active';index:idx_trader_memory_lookup" json:"status"`
	ExpiresAtMs       int64   `gorm:"column:expires_at_ms;not null;default:0" json:"expires_at_ms"`
	CreatedAtMs       int64   `gorm:"column:created_at_ms;not null" json:"created_at_ms"`
	UpdatedAtMs       int64   `gorm:"column:updated_at_ms;not null" json:"updated_at_ms"`
}

// HasWatchpoint reports whether this memory carries at least one armed numeric price watchpoint.
func (m *TraderMemory) HasWatchpoint() bool {
	if m == nil {
		return false
	}
	return m.WatchAbove > 0 || m.WatchBelow > 0 || (m.WatchZoneLow > 0 && m.WatchZoneHigh > 0 && m.WatchZoneLow <= m.WatchZoneHigh)
}

// HasInvalidation reports whether this memory carries an automatic price invalidation bound.
func (m *TraderMemory) HasInvalidation() bool {
	if m == nil {
		return false
	}
	return m.InvalidateAbove > 0 || m.InvalidateBelow > 0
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

	if mem.WatchZoneLow > 0 && mem.WatchZoneHigh > 0 && mem.WatchZoneLow > mem.WatchZoneHigh {
		mem.WatchZoneLow, mem.WatchZoneHigh = mem.WatchZoneHigh, mem.WatchZoneLow
	}
	if mem.ID != 0 {
		res := s.db.Model(&TraderMemory{}).
			Where("id = ? AND trader_id = ?", mem.ID, mem.TraderID).
			Updates(map[string]any{
				"symbol":            mem.Symbol,
				"thesis":            mem.Thesis,
				"key_levels":        mem.KeyLevels,
				"trigger_cond":      mem.TriggerCond,
				"invalidation_cond": mem.InvalidationCond,
				"bias":              mem.Bias,
				"setup_type":        mem.SetupType,
				"watch_above":       mem.WatchAbove,
				"watch_below":       mem.WatchBelow,
				"watch_zone_low":    mem.WatchZoneLow,
				"watch_zone_high":   mem.WatchZoneHigh,
				"confirm_timeframe": strings.ToLower(strings.TrimSpace(mem.ConfirmTimeframe)),
				"invalidate_above":  mem.InvalidateAbove,
				"invalidate_below":  mem.InvalidateBelow,
				"planned_entry":     mem.PlannedEntry,
				"planned_sl":        mem.PlannedSL,
				"planned_tp":        mem.PlannedTP,
				"planned_leverage":  mem.PlannedLeverage,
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

	mem.ConfirmTimeframe = strings.ToLower(strings.TrimSpace(mem.ConfirmTimeframe))
	if mem.Symbol != "" && mem.Status == MemoryStatusActive {
		var existing TraderMemory
		err := s.db.Where("trader_id = ? AND symbol = ? AND status = ?", mem.TraderID, mem.Symbol, MemoryStatusActive).
			Order("updated_at_ms DESC").
			First(&existing).Error
		if err == nil {
			watchChanged := existing.WatchAbove != mem.WatchAbove ||
				existing.WatchBelow != mem.WatchBelow ||
				existing.WatchZoneLow != mem.WatchZoneLow ||
				existing.WatchZoneHigh != mem.WatchZoneHigh ||
				existing.ConfirmTimeframe != mem.ConfirmTimeframe
			existing.Thesis = mem.Thesis
			existing.KeyLevels = mem.KeyLevels
			existing.TriggerCond = mem.TriggerCond
			existing.InvalidationCond = mem.InvalidationCond
			existing.Bias = mem.Bias
			existing.SetupType = mem.SetupType
			existing.WatchAbove = mem.WatchAbove
			existing.WatchBelow = mem.WatchBelow
			existing.WatchZoneLow = mem.WatchZoneLow
			existing.WatchZoneHigh = mem.WatchZoneHigh
			existing.ConfirmTimeframe = mem.ConfirmTimeframe
			existing.InvalidateAbove = mem.InvalidateAbove
			existing.InvalidateBelow = mem.InvalidateBelow
			existing.PlannedEntry = mem.PlannedEntry
			existing.PlannedSL = mem.PlannedSL
			existing.PlannedTP = mem.PlannedTP
			existing.PlannedLeverage = mem.PlannedLeverage
			if mem.LastTriggeredAtMs > 0 {
				existing.LastTriggeredAtMs = mem.LastTriggeredAtMs
			} else if watchChanged {
				existing.LastTriggeredAtMs = 0
				existing.TriggerCount = 0
			}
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

// MarkTriggered records the last time a predictive watchpoint woke the decision Harness and increments TriggerCount.
func (s *TraderMemoryStore) MarkTriggered(traderID string, id int64, nowMs int64) error {
	traderID = strings.TrimSpace(traderID)
	if traderID == "" || id <= 0 {
		return fmt.Errorf("trader_id and memory id are required")
	}
	if nowMs <= 0 {
		nowMs = time.Now().UTC().UnixMilli()
	}
	return s.db.Model(&TraderMemory{}).
		Where("id = ? AND trader_id = ?", id, traderID).
		Updates(map[string]any{
			"last_triggered_at_ms": nowMs,
			"trigger_count":        gorm.Expr("trigger_count + 1"),
			"updated_at_ms":        nowMs,
		}).Error
}

// ClearWatchpoint disarms numeric watchpoints for a symbol while preserving the thesis text.
func (s *TraderMemoryStore) ClearWatchpoint(traderID, symbol string) error {
	traderID = strings.TrimSpace(traderID)
	if traderID == "" || strings.TrimSpace(symbol) == "" {
		return nil
	}
	return s.db.Model(&TraderMemory{}).
		Where("trader_id = ? AND symbol = ? AND status = ?", traderID, canonical.Symbol(symbol), MemoryStatusActive).
		Updates(map[string]any{
			"watch_above":          0,
			"watch_below":          0,
			"watch_zone_low":       0,
			"watch_zone_high":      0,
			"confirm_timeframe":    "",
			"invalidate_above":     0,
			"invalidate_below":     0,
			"last_triggered_at_ms": 0,
			"trigger_count":        0,
			"updated_at_ms":        time.Now().UTC().UnixMilli(),
		}).Error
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

// CloseActive closes every active memory of a trader without deleting it. A new
// run batch calls it so old observation points and entry plans stop driving the
// new batch while the rows stay readable as history.
func (s *TraderMemoryStore) CloseActive(traderID string, nowMs int64) (int64, error) {
	traderID = strings.TrimSpace(traderID)
	if traderID == "" {
		return 0, fmt.Errorf("trader_id is required")
	}
	if nowMs <= 0 {
		nowMs = time.Now().UTC().UnixMilli()
	}
	res := s.db.Model(&TraderMemory{}).
		Where("trader_id = ? AND status = ?", traderID, MemoryStatusActive).
		Updates(map[string]any{"status": MemoryStatusClosed, "updated_at_ms": nowMs})
	return res.RowsAffected, res.Error
}
