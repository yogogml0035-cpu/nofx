package store

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"gorm.io/gorm"
)

const (
	workspaceQueryMigrationID       = "workspace_query_v1"
	workspaceLatestContributionView = "workspace_latest_contribution_snapshots"
)

func init() {
	RegisterMigration(Migration{ID: workspaceQueryMigrationID, Run: migrateWorkspaceQuery})
}

// WorkspaceQueryStore owns the workspace read-side indexes, latest view and
// bounded local queries. Contribution math remains in contribution*.go.
type WorkspaceQueryStore struct {
	db *gorm.DB
}

// WorkspaceQuery returns the workspace query store.
func (s *Store) WorkspaceQuery() *WorkspaceQueryStore {
	return &WorkspaceQueryStore{db: s.gdb}
}

func migrateWorkspaceQuery(tx *gorm.DB) (int64, error) {
	applied := int64(0)
	indexes := []struct {
		table string
		sql   string
	}{
		{
			"position_lifecycles",
			`CREATE INDEX IF NOT EXISTS idx_workspace_lifecycles_open
				ON position_lifecycles(account_key, end_at, contract, side)`,
		},
		{
			"position_management_periods",
			`CREATE INDEX IF NOT EXISTS idx_workspace_periods_open
				ON position_management_periods(account_key, ended_at, lifecycle_id, trader_id)`,
		},
		{
			"trader_contribution_snapshots",
			`CREATE INDEX IF NOT EXISTS idx_workspace_contribution_latest
				ON trader_contribution_snapshots(account_key, scope_from_ms, scope_to_ms, segment_key, revision DESC)`,
		},
		{
			"trader_equity_snapshots",
			`CREATE INDEX IF NOT EXISTS idx_workspace_equity_latest
				ON trader_equity_snapshots(trader_id, timestamp DESC, id DESC)`,
		},
	}
	for _, index := range indexes {
		if !tx.Migrator().HasTable(index.table) {
			continue
		}
		if err := tx.Exec(index.sql).Error; err != nil {
			return 0, fmt.Errorf("workspace query index: %w", err)
		}
		applied++
	}
	required := []string{
		"position_lifecycles", "position_management_periods",
		"trader_contribution_snapshots", "trader_equity_snapshots",
	}
	for _, table := range required {
		if !tx.Migrator().HasTable(table) {
			return applied, nil
		}
	}
	if err := tx.Exec(`DROP VIEW IF EXISTS workspace_latest_contribution_snapshots`).Error; err != nil {
		return 0, fmt.Errorf("drop workspace latest contribution view: %w", err)
	}
	if tx.Dialector.Name() == "postgres" {
		// A normal PostgreSQL view depends on the base table and blocks
		// ticket 22's migration tests from dropping it. Dynamic SQL inside a
		// function keeps the view dependency on the function instead, while
		// still resolving trader_contribution_snapshots when queried.
		const functionSQL = `
			CREATE OR REPLACE FUNCTION workspace_latest_contribution_snapshots_rows()
			RETURNS SETOF record
			LANGUAGE plpgsql
			AS $fn$
			BEGIN
				RETURN QUERY EXECUTE $rows$
					SELECT s.*
					FROM trader_contribution_snapshots s
					WHERE s.id = (
						SELECT latest.id
						FROM trader_contribution_snapshots latest
						WHERE latest.account_key = s.account_key
						  AND latest.scope_from_ms = s.scope_from_ms
						  AND latest.scope_to_ms = s.scope_to_ms
						  AND latest.segment_key = s.segment_key
						ORDER BY latest.revision DESC, latest.id DESC
						LIMIT 1
					)
				$rows$;
			END
			$fn$`
		if err := tx.Exec(functionSQL).Error; err != nil {
			return 0, fmt.Errorf("create workspace latest contribution function: %w", err)
		}
		const pgViewSQL = `
			CREATE VIEW workspace_latest_contribution_snapshots AS
			SELECT *
			FROM workspace_latest_contribution_snapshots_rows() AS latest(
				id bigint,
				account_key text,
				exchange_id text,
				lifecycle_id text,
				period_id bigint,
				segment_key text,
				segment_kind text,
				segment_source text,
				trader_id text,
				from_ms bigint,
				to_ms bigint,
				scope_from_ms bigint,
				scope_to_ms bigint,
				revision bigint,
				pending_review boolean,
				complete boolean,
				amount_known boolean,
				state text,
				realized_gross text,
				floating_pnl text,
				fees text,
				funding text,
				opening_unrealized text,
				ending_unrealized text,
				known_subtotal text,
				net text,
				gaps_json text,
				evidence_ids_json text,
				operation_ids_json text,
				applied_cursor_ids_json text,
				calculated_at_ms bigint,
				supersedes_id bigint
			)`
		if err := tx.Exec(pgViewSQL).Error; err != nil {
			return 0, fmt.Errorf("create workspace latest contribution view: %w", err)
		}
		return applied + 1, nil
	}
	const viewSQL = `
		CREATE VIEW workspace_latest_contribution_snapshots AS
		SELECT s.*
		FROM trader_contribution_snapshots s
		WHERE s.id = (
			SELECT latest.id
			FROM trader_contribution_snapshots latest
			WHERE latest.account_key = s.account_key
			  AND latest.scope_from_ms = s.scope_from_ms
			  AND latest.scope_to_ms = s.scope_to_ms
			  AND latest.segment_key = s.segment_key
			ORDER BY latest.revision DESC, latest.id DESC
			LIMIT 1
		)`
	if err := tx.Exec(viewSQL).Error; err != nil {
		return 0, fmt.Errorf("create workspace latest contribution view: %w", err)
	}
	return applied + 1, nil
}

// WorkspacePositionSources is the bounded position-state read used by the
// workspace summary. It contains current lifecycles and their open management
// periods plus legacy trader_positions rows for un-migrated fixtures.
type WorkspacePositionSources struct {
	Lifecycles []PositionLifecycle
	Periods    []PositionManagementPeriod
	Positions  []TraderPosition
}

// AccountKeysForUser returns the real account keys evidenced for this user's
// exchanges and traders. It never returns an empty key because unverified
// identities must stay visibly unverified instead of collapsing together.
func (s *WorkspaceQueryStore) AccountKeysForUser(userID string, traderIDs, exchangeIDs []string) ([]string, error) {
	seen := map[string]struct{}{}
	add := func(values []string) {
		for _, value := range values {
			if value != "" {
				seen[value] = struct{}{}
			}
		}
	}
	var exchangeKeys []string
	if err := s.db.Model(&Exchange{}).
		Where("user_id = ? AND account_key <> ''", userID).
		Pluck("account_key", &exchangeKeys).Error; err != nil {
		return nil, fmt.Errorf("workspace account keys from exchanges: %w", err)
	}
	add(exchangeKeys)

	read := func(table, keyColumn, traderColumn, exchangeColumn string) error {
		query := s.db.Table(table).Where(keyColumn + " <> ''")
		switch {
		case traderColumn != "" && exchangeColumn != "":
			switch {
			case len(traderIDs) > 0 && len(exchangeIDs) > 0:
				query = query.Where("("+traderColumn+" IN ? OR "+exchangeColumn+" IN ?)", traderIDs, exchangeIDs)
			case len(traderIDs) > 0:
				query = query.Where(traderColumn+" IN ?", traderIDs)
			case len(exchangeIDs) > 0:
				query = query.Where(exchangeColumn+" IN ?", exchangeIDs)
			default:
				return nil
			}
		case traderColumn != "":
			if len(traderIDs) == 0 {
				return nil
			}
			query = query.Where(traderColumn+" IN ?", traderIDs)
		case exchangeColumn != "":
			if len(exchangeIDs) == 0 {
				return nil
			}
			query = query.Where(exchangeColumn+" IN ?", exchangeIDs)
		default:
			return nil
		}
		var values []string
		if err := query.Distinct().Pluck(keyColumn, &values).Error; err != nil {
			return err
		}
		add(values)
		return nil
	}
	for _, source := range []struct{ table, key, trader, exchange string }{
		{"trader_orders", "account_key", "trader_id", "exchange_id"},
		{"trader_fills", "account_key", "trader_id", "exchange_id"},
		{"trader_funding_entries", "account_key", "", "exchange_id"},
		{"position_management_periods", "account_key", "trader_id", ""},
		{"position_lifecycles", "account_key", "manager_trader_id", ""},
	} {
		if err := read(source.table, source.key, source.trader, source.exchange); err != nil {
			return nil, fmt.Errorf("workspace account keys from %s: %w", source.table, err)
		}
	}
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys, nil
}

// OpenPositionSources loads the bounded local rows used to project current
// positions without any exchange call.
func (s *WorkspaceQueryStore) OpenPositionSources(accountKeys, traderIDs []string) (WorkspacePositionSources, error) {
	out := WorkspacePositionSources{}
	if len(accountKeys) > 0 {
		if err := s.db.Where("account_key IN ? AND end_at = 0", accountKeys).
			Order("account_key ASC, contract ASC, side ASC, id ASC").
			Find(&out.Lifecycles).Error; err != nil {
			return out, fmt.Errorf("workspace open lifecycles: %w", err)
		}
	}
	if len(out.Lifecycles) > 0 {
		lifecycleIDs := make([]string, 0, len(out.Lifecycles))
		for _, lifecycle := range out.Lifecycles {
			lifecycleIDs = append(lifecycleIDs, lifecycle.ID)
		}
		if err := s.db.Where("lifecycle_id IN ? AND ended_at = 0", lifecycleIDs).
			Order("lifecycle_id ASC, started_at DESC, id DESC").
			Find(&out.Periods).Error; err != nil {
			return out, fmt.Errorf("workspace open management periods: %w", err)
		}
	}
	if len(traderIDs) > 0 {
		if err := s.db.Where("trader_id IN ? AND status = ?", traderIDs, PositionStatusOpen).
			Order("entry_time ASC, id ASC").
			Find(&out.Positions).Error; err != nil {
			return out, fmt.Errorf("workspace open positions: %w", err)
		}
	}
	return out, nil
}

// QueryRevision returns a deterministic local revision for the supplied user
// scope. Contribution snapshot IDs and equity snapshot IDs are monotonic, so
// their sum changes whenever either source publishes new evidence.
func (s *WorkspaceQueryStore) QueryRevision(accountKeys, traderIDs []string) (int64, error) {
	revision := int64(0)
	if len(accountKeys) > 0 {
		var contributionID int64
		if err := s.db.Table(workspaceLatestContributionView).
			Where("account_key IN ?", accountKeys).
			Select("COALESCE(MAX(id), 0)").
			Scan(&contributionID).Error; err != nil {
			return 0, fmt.Errorf("workspace contribution revision: %w", err)
		}
		revision += contributionID
	}
	if len(traderIDs) > 0 {
		var equityID int64
		if err := s.db.Model(&EquitySnapshot{}).
			Where("trader_id IN ?", traderIDs).
			Select("COALESCE(MAX(id), 0)").
			Scan(&equityID).Error; err != nil {
			return 0, fmt.Errorf("workspace equity revision: %w", err)
		}
		revision += equityID
	}
	// Raw ledger facts change the revision before the next contribution
	// recalculation. The assistant evidence read is read-only, so it uses
	// these monotonic maxima to reject a stale revision without writing.
	for _, table := range []struct {
		name     string
		account  string
		trader   string
		revision string
	}{
		{"trader_orders", "account_key", "trader_id", "COALESCE(MAX(id), 0)"},
		{"trader_fills", "account_key", "trader_id", "COALESCE(MAX(id), 0)"},
		{"trader_funding_entries", "account_key", "", "COALESCE(MAX(id), 0)"},
		{"position_lifecycles", "account_key", "manager_trader_id", "COALESCE(SUM(revision), 0) + COUNT(*)"},
		{"position_management_periods", "account_key", "trader_id", "COALESCE(MAX(id), 0)"},
	} {
		if !s.db.Migrator().HasTable(table.name) {
			continue
		}
		var maxID int64
		query := s.db.Table(table.name).Select(table.revision)
		switch {
		case len(accountKeys) > 0 && table.account != "":
			query = query.Where(table.account+" IN ?", accountKeys)
		case len(traderIDs) > 0 && table.trader != "":
			query = query.Where(table.trader+" IN ?", traderIDs)
		default:
			continue
		}
		if err := query.Scan(&maxID).Error; err != nil {
			return 0, fmt.Errorf("workspace %s revision: %w", table.name, err)
		}
		revision += maxID
	}
	return revision, nil
}

// EquitySnapshotsForInterval returns the latest snapshot at or before the
// lower boundary followed by snapshots inside (from, to]. It is used only to
// prove the exclusive-principal return condition; a missing opening snapshot
// returns an empty result rather than a fabricated baseline.
func (s *WorkspaceQueryStore) EquitySnapshotsForInterval(traderID string, fromMs, toMs int64) ([]EquitySnapshot, error) {
	if traderID == "" || toMs <= 0 || toMs < fromMs {
		return []EquitySnapshot{}, nil
	}
	from := time.UnixMilli(fromMs).UTC()
	to := time.UnixMilli(toMs).UTC()
	var opening EquitySnapshot
	err := s.db.Where("trader_id = ? AND timestamp <= ?", traderID, from).
		Order("timestamp DESC, id DESC").First(&opening).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return []EquitySnapshot{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("workspace opening equity snapshot: %w", err)
	}
	var rows []EquitySnapshot
	if err := s.db.Where("trader_id = ? AND timestamp > ? AND timestamp <= ?", traderID, from, to).
		Order("timestamp ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("workspace interval equity snapshots: %w", err)
	}
	return append([]EquitySnapshot{opening}, rows...), nil
}
