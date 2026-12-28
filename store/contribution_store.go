package store

import (
	"encoding/json"
	"fmt"
	"time"

	"gorm.io/gorm"
)

const contributionMigrationID = "management_period_contribution_v1"

func init() {
	RegisterMigration(Migration{ID: contributionMigrationID, Run: migrateContribution})
}

type contributionSnapshotRecord struct {
	ID                int64  `gorm:"primaryKey;autoIncrement"`
	AccountKey        string `gorm:"column:account_key;not null;default:''"`
	ExchangeID        string `gorm:"column:exchange_id;not null;default:''"`
	LifecycleID       string `gorm:"column:lifecycle_id;not null;default:''"`
	PeriodID          int64  `gorm:"column:period_id;not null;default:0"`
	SegmentKey        string `gorm:"column:segment_key;not null;default:''"`
	SegmentKind       string `gorm:"column:segment_kind;not null;default:''"`
	SegmentSource     string `gorm:"column:segment_source;not null;default:''"`
	TraderID          string `gorm:"column:trader_id;not null;default:''"`
	FromMs            int64  `gorm:"column:from_ms;not null;default:0"`
	ToMs              int64  `gorm:"column:to_ms;not null;default:0"`
	ScopeFromMs       int64  `gorm:"column:scope_from_ms;not null;default:0"`
	ScopeToMs         int64  `gorm:"column:scope_to_ms;not null;default:0"`
	Revision          int64  `gorm:"column:revision;not null;default:1"`
	PendingReview     bool   `gorm:"column:pending_review;not null;default:false"`
	Complete          bool   `gorm:"column:complete;not null;default:false"`
	AmountKnown       bool   `gorm:"column:amount_known;not null;default:false"`
	State             string `gorm:"column:state;not null;default:''"`
	RealizedGross     string `gorm:"column:realized_gross;not null;default:'0'"`
	FloatingPnL       string `gorm:"column:floating_pnl;not null;default:'0'"`
	Fees              string `gorm:"column:fees;not null;default:'0'"`
	Funding           string `gorm:"column:funding;not null;default:'0'"`
	OpeningUnrealized string `gorm:"column:opening_unrealized;not null;default:'0'"`
	EndingUnrealized  string `gorm:"column:ending_unrealized;not null;default:'0'"`
	KnownSubtotal     string `gorm:"column:known_subtotal;not null;default:'0'"`
	Net               string `gorm:"column:net;not null;default:''"`
	GapsJSON          string `gorm:"column:gaps_json;not null;default:'[]'"`
	EvidenceIDsJSON   string `gorm:"column:evidence_ids_json;not null;default:'[]'"`
	OperationIDsJSON  string `gorm:"column:operation_ids_json;not null;default:'[]'"`
	AppliedCursorJSON string `gorm:"column:applied_cursor_ids_json;not null;default:'[]'"`
	CalculatedAtMs    int64  `gorm:"column:calculated_at_ms;not null;default:0"`
	SupersedesID      int64  `gorm:"column:supersedes_id;not null;default:0"`
}

func (contributionSnapshotRecord) TableName() string {
	return "trader_contribution_snapshots"
}

type contributionBoundaryMarkRecord struct {
	ID           int64  `gorm:"primaryKey;autoIncrement"`
	AccountKey   string `gorm:"column:account_key;not null;default:''"`
	ExchangeID   string `gorm:"column:exchange_id;not null;default:''"`
	LifecycleID  string `gorm:"column:lifecycle_id;not null;default:''"`
	BoundaryMs   int64  `gorm:"column:boundary_ms;not null;default:0"`
	Price        string `gorm:"column:price;not null;default:''"`
	Quantity     string `gorm:"column:quantity;not null;default:''"`
	MarkTimeMs   int64  `gorm:"column:mark_time_ms;not null;default:0"`
	Source       string `gorm:"column:source;not null;default:''"`
	EvidenceID   string `gorm:"column:evidence_id;not null;default:''"`
	ResolvedAtMs int64  `gorm:"column:resolved_at_ms;not null;default:0"`
}

func (contributionBoundaryMarkRecord) TableName() string {
	return "trader_contribution_boundary_marks"
}

func migrateContribution(tx *gorm.DB) (int64, error) {
	models := []interface{}{&contributionSnapshotRecord{}, &contributionBoundaryMarkRecord{}}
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
	ddl := []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_contribution_snapshots_unique
			ON trader_contribution_snapshots(account_key, scope_from_ms, scope_to_ms, revision, segment_key)`,
		`CREATE INDEX IF NOT EXISTS idx_contribution_snapshots_scope
			ON trader_contribution_snapshots(account_key, scope_from_ms, scope_to_ms, revision)`,
		`CREATE INDEX IF NOT EXISTS idx_contribution_snapshots_trader
			ON trader_contribution_snapshots(trader_id, from_ms, to_ms)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_contribution_boundary_unique
			ON trader_contribution_boundary_marks(lifecycle_id, boundary_ms)`,
		`CREATE INDEX IF NOT EXISTS idx_contribution_boundary_account
			ON trader_contribution_boundary_marks(account_key, boundary_ms)`,
	}
	for _, statement := range ddl {
		if err := tx.Exec(statement).Error; err != nil {
			return created, fmt.Errorf("contribution index: %w", err)
		}
	}
	return created, nil
}

func contributionMarshalJSON(value interface{}, fallback string) string {
	raw, err := json.Marshal(value)
	if err != nil {
		return fallback
	}
	return string(raw)
}

func contributionUnmarshalStrings(raw string) []string {
	var out []string
	if raw == "" || json.Unmarshal([]byte(raw), &out) != nil {
		return []string{}
	}
	if out == nil {
		return []string{}
	}
	return out
}

func contributionUnmarshalInt64s(raw string) []int64 {
	var out []int64
	if raw == "" || json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

func contributionUnmarshalGaps(raw string) []ContributionGap {
	var out []ContributionGap
	if raw == "" || json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

func (row contributionSnapshotRecord) public() ContributionSnapshot {
	return ContributionSnapshot{
		ID: row.ID, AccountKey: row.AccountKey, ExchangeID: row.ExchangeID,
		LifecycleID: row.LifecycleID, PeriodID: row.PeriodID, SegmentKey: row.SegmentKey,
		SegmentKind: row.SegmentKind, SegmentSource: row.SegmentSource, TraderID: row.TraderID,
		FromMs: row.FromMs, ToMs: row.ToMs, ScopeFromMs: row.ScopeFromMs, ScopeToMs: row.ScopeToMs,
		Revision: row.Revision, PendingReview: row.PendingReview, Complete: row.Complete,
		AmountKnown: row.AmountKnown, State: row.State, RealizedGross: row.RealizedGross,
		FloatingPnL: row.FloatingPnL, Fees: row.Fees, Funding: row.Funding,
		OpeningUnrealized: row.OpeningUnrealized, EndingUnrealized: row.EndingUnrealized,
		KnownSubtotal: row.KnownSubtotal, Net: row.Net,
		Gaps:             contributionUnmarshalGaps(row.GapsJSON),
		EvidenceIDs:      contributionUnmarshalStrings(row.EvidenceIDsJSON),
		OperationIDs:     contributionUnmarshalStrings(row.OperationIDsJSON),
		AppliedCursorIDs: contributionUnmarshalInt64s(row.AppliedCursorJSON),
		CalculatedAtMs:   row.CalculatedAtMs, SupersedesID: row.SupersedesID,
	}
}

func contributionRecordFrom(snapshot ContributionSnapshot) contributionSnapshotRecord {
	return contributionSnapshotRecord{
		ID: snapshot.ID, AccountKey: snapshot.AccountKey, ExchangeID: snapshot.ExchangeID,
		LifecycleID: snapshot.LifecycleID, PeriodID: snapshot.PeriodID,
		SegmentKey: snapshot.SegmentKey, SegmentKind: snapshot.SegmentKind,
		SegmentSource: snapshot.SegmentSource, TraderID: snapshot.TraderID,
		FromMs: snapshot.FromMs, ToMs: snapshot.ToMs,
		ScopeFromMs: snapshot.ScopeFromMs, ScopeToMs: snapshot.ScopeToMs,
		Revision: snapshot.Revision, PendingReview: snapshot.PendingReview,
		Complete: snapshot.Complete, AmountKnown: snapshot.AmountKnown, State: snapshot.State,
		RealizedGross: snapshot.RealizedGross, FloatingPnL: snapshot.FloatingPnL,
		Fees: snapshot.Fees, Funding: snapshot.Funding,
		OpeningUnrealized: snapshot.OpeningUnrealized, EndingUnrealized: snapshot.EndingUnrealized,
		KnownSubtotal: snapshot.KnownSubtotal, Net: snapshot.Net,
		GapsJSON:          contributionMarshalJSON(snapshot.Gaps, "[]"),
		EvidenceIDsJSON:   contributionMarshalJSON(contributionUniqueSorted(snapshot.EvidenceIDs), "[]"),
		OperationIDsJSON:  contributionMarshalJSON(contributionUniqueSorted(snapshot.OperationIDs), "[]"),
		AppliedCursorJSON: contributionMarshalJSON(contributionUniqueInt64(snapshot.AppliedCursorIDs), "[]"),
		CalculatedAtMs:    snapshot.CalculatedAtMs, SupersedesID: snapshot.SupersedesID,
	}
}

func contributionLatestRows(db *gorm.DB, q ContributionQuery) ([]contributionSnapshotRecord, error) {
	query := db.Model(&contributionSnapshotRecord{}).
		Where("scope_from_ms = ? AND scope_to_ms = ?", q.FromMs, q.ToMs)
	if q.AccountKey != "" {
		query = query.Where("account_key = ?", q.AccountKey)
	}
	if q.ExchangeID != "" {
		query = query.Where("exchange_id = ?", q.ExchangeID)
	}
	if q.TraderID != "" {
		query = query.Where("trader_id = ?", q.TraderID)
	}
	var all []contributionSnapshotRecord
	if err := query.Order("account_key ASC, segment_key ASC, revision DESC, id DESC").Find(&all).Error; err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	out := make([]contributionSnapshotRecord, 0, len(all))
	for _, row := range all {
		key := row.AccountKey + "\x1f" + row.SegmentKey
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, row)
	}
	return out, nil
}

func contributionNowMs(requested int64) int64 {
	if requested > 0 {
		return requested
	}
	return time.Now().UTC().UnixMilli()
}
