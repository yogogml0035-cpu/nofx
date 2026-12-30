package store

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func contributionSeedRevisionScenario(t *testing.T, st *Store, account, exchange string) ContributionQuery {
	t.Helper()
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: exchange, TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionOpenPeriod(t, st, lc, "successor", 2000, 106, 1990, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: exchange, TradeID: "close", OrderID: "o-close",
		Action: "close_long", Quantity: 1, Price: 103, ExecMs: 3000,
	})
	contributionCloseAt(t, st, account, 3000)
	q := ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000}
	first, err := st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 4000})
	require.NoError(t, err)
	require.Equal(t, int64(1), first.Revision)

	cursor, err := st.EvidenceLedger().BeginFundingSync(exchange, account, "USDT", FundingSyncStreamDefault, 4000)
	require.NoError(t, err)
	cursor.CursorTimeMs = 2500
	require.NoError(t, st.GormDB().Save(&cursor).Error)
	result, err := st.EvidenceLedger().ApplyFundingPage(FundingPage{
		ExchangeID: exchange, AccountKey: account, Currency: "USDT",
		Stream: FundingSyncStreamDefault, Limit: 10, Complete: true, Cursor: cursor,
		Entries: []RawFundingEntry{{
			ExchangeID: exchange, AccountKey: account, Currency: "USDT", FlowID: "pg-late-fee",
			Contract: "BTC_USDT", RawAmount: "-0.02", Amount: -0.02, Sign: -1,
			TimeNs: 1500 * int64(1_000_000),
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, result.Recalc)

	second, err := st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 4500})
	require.NoError(t, err)
	assert.Equal(t, int64(2), second.Revision)
	row := contributionTraderSummary(t, second, "former")
	assert.Equal(t, "5.98", row.Net)
	assert.True(t, row.PendingReview)
	return q
}

func contributionIndexNames() []string {
	return []string{
		"idx_contribution_snapshots_unique",
		"idx_contribution_snapshots_scope",
		"idx_contribution_snapshots_trader",
		"idx_contribution_boundary_unique",
		"idx_contribution_boundary_account",
	}
}

// AC-20 SQLite: the registered migration creates both tables, five indexes and
// the one-shot marker; recalculation publishes revisions and keeps both.
func TestContributionMigrationAndRecalculationSQLite(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "contribution-migration.db"))
	require.NoError(t, err)
	require.NoError(t, st.RunMigrations())
	require.True(t, st.GormDB().Migrator().HasTable(&contributionSnapshotRecord{}))
	require.True(t, st.GormDB().Migrator().HasTable(&contributionBoundaryMarkRecord{}))
	for _, column := range []string{
		"revision", "pending_review", "realized_gross", "floating_pnl", "fees", "funding", "net",
		"evidence_ids_json", "operation_ids_json", "applied_cursor_ids_json",
	} {
		assert.True(t, st.GormDB().Migrator().HasColumn(&contributionSnapshotRecord{}, column), "missing %s", column)
	}
	var markerCount int64
	require.NoError(t, st.GormDB().Table("schema_migrations").
		Where("id = ?", contributionMigrationID).Count(&markerCount).Error)
	assert.Equal(t, int64(1), markerCount)
	var rowsAffected int64
	require.NoError(t, st.GormDB().Table("schema_migrations").
		Where("id = ?", contributionMigrationID).Select("rows_affected").Scan(&rowsAffected).Error)
	assert.Equal(t, int64(2), rowsAffected)
	var indexCount int64
	require.NoError(t, st.GormDB().Raw(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name IN ?`, contributionIndexNames(),
	).Scan(&indexCount).Error)
	assert.Equal(t, int64(5), indexCount)

	q := contributionSeedRevisionScenario(t, st, "acct-sqlite-22", "ex-sqlite-22")
	all, err := st.Contribution().ListSnapshots(q)
	require.NoError(t, err)
	assert.Len(t, all, 4)
	var snapshotRows int64
	require.NoError(t, st.GormDB().Model(&contributionSnapshotRecord{}).Count(&snapshotRows).Error)
	assert.Equal(t, int64(4), snapshotRows)
	t.Logf("SQLite contribution hit counts: tables=2 indexes=5 revisions=2 snapshots=%d", snapshotRows)
	require.NoError(t, st.Close())
}

// AC-20 PostgreSQL: a fresh process migrates both contribution tables and
// indexes, publishes revisions, and a second connection reads every snapshot.
func TestContributionMigrationAndRecalculationPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL contribution test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	cfg := DBConfig{
		Type: DBTypePostgres, Host: host, Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
	first, err := NewWithConfig(cfg)
	require.NoError(t, err)
	const (
		account  = "acct-pg-22"
		exchange = "ex-pg-22"
	)
	require.NoError(t, first.GormDB().Exec(
		"DELETE FROM trader_fill_legs WHERE fill_id IN (SELECT id FROM trader_fills WHERE account_key = ? OR exchange_id = ?)",
		account, exchange).Error)
	for _, statement := range []struct {
		sql  string
		args []interface{}
	}{
		{"DELETE FROM trader_fills WHERE account_key = ? OR exchange_id = ?", []interface{}{account, exchange}},
		{"DELETE FROM trader_orders WHERE account_key = ? OR exchange_id = ?", []interface{}{account, exchange}},
		{"DELETE FROM trader_recalc_cursors WHERE account_key = ? OR exchange_id = ?", []interface{}{account, exchange}},
		{"DELETE FROM trader_funding_entries WHERE account_key = ? OR exchange_id = ?", []interface{}{account, exchange}},
		{"DELETE FROM trader_funding_cursors WHERE account_key = ? OR exchange_id = ?", []interface{}{account, exchange}},
		{"DELETE FROM trader_fill_sync_cursors WHERE account_key = ? OR exchange_id = ?", []interface{}{account, exchange}},
		{"DELETE FROM position_management_periods WHERE account_key = ?", []interface{}{account}},
		{"DELETE FROM position_lifecycles WHERE account_key = ?", []interface{}{account}},
	} {
		require.NoError(t, first.GormDB().Exec(statement.sql, statement.args...).Error)
	}
	require.NoError(t, first.GormDB().Exec("DELETE FROM schema_migrations WHERE id = ?", contributionMigrationID).Error)
	require.NoError(t, first.GormDB().Exec("DROP TABLE IF EXISTS trader_contribution_snapshots").Error)
	require.NoError(t, first.GormDB().Exec("DROP TABLE IF EXISTS trader_contribution_boundary_marks").Error)
	require.NoError(t, first.Close())

	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	require.True(t, second.GormDB().Migrator().HasTable(&contributionSnapshotRecord{}), "missing contribution snapshots")
	require.True(t, second.GormDB().Migrator().HasTable(&contributionBoundaryMarkRecord{}), "missing contribution boundary marks")
	for _, column := range []string{
		"revision", "pending_review", "realized_gross", "floating_pnl", "fees", "funding", "net",
		"evidence_ids_json", "operation_ids_json", "applied_cursor_ids_json",
	} {
		assert.True(t, second.GormDB().Migrator().HasColumn(&contributionSnapshotRecord{}, column), "missing %s", column)
	}
	var applied, rowsAffected int64
	require.NoError(t, second.GormDB().Table("schema_migrations").
		Where("id = ?", contributionMigrationID).Select("rows_affected").Scan(&rowsAffected).Error)
	require.NoError(t, second.GormDB().Table("schema_migrations").
		Where("id = ?", contributionMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied)
	assert.Equal(t, int64(2), rowsAffected, "the migration creates both contribution tables")
	var indexCount int64
	require.NoError(t, second.GormDB().Raw(
		`SELECT COUNT(*) FROM pg_indexes WHERE schemaname = current_schema() AND indexname IN ?`,
		contributionIndexNames(),
	).Scan(&indexCount).Error)
	assert.Equal(t, int64(5), indexCount)

	q := contributionSeedRevisionScenario(t, second, account, exchange)
	third, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	all, err := third.Contribution().ListSnapshots(q)
	require.NoError(t, err)
	require.Len(t, all, 4, "the second PostgreSQL connection reads two revisions of two segments")
	former := contributionSnapshotAtRevision(t, all, "period:"+strconv.FormatInt(mustContributionPeriodID(t, third, "former", account), 10), 2)
	assert.Equal(t, "5.98", former.Net)
	assert.True(t, former.PendingReview)
	assert.NotEmpty(t, former.AppliedCursorIDs)

	require.NoError(t, third.RunMigrations())
	require.NoError(t, third.GormDB().Table("schema_migrations").
		Where("id = ?", contributionMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied, "rerunning migrations leaves one marker")
	t.Logf("PG contribution hit counts: tables=2 columns=%d indexes=5 revisions=2 snapshots=%d zero_skip=0",
		len(contributionSnapshotRecordColumnsForTest()), len(all))
	require.NoError(t, second.Close())
}

func mustContributionPeriodID(t *testing.T, st *Store, traderID, account string) int64 {
	t.Helper()
	var period PositionManagementPeriod
	require.NoError(t, st.GormDB().Where("account_key = ? AND trader_id = ?", account, traderID).
		Order("started_at ASC").First(&period).Error)
	return period.ID
}

func contributionSnapshotRecordColumnsForTest() []string {
	// Mirrors the persisted public breakdown; kept here so the PG hit count is
	// explicit instead of inferred from GORM internals.
	return []string{
		"id", "account_key", "exchange_id", "lifecycle_id", "period_id", "segment_key",
		"segment_kind", "segment_source", "trader_id", "from_ms", "to_ms", "scope_from_ms",
		"scope_to_ms", "revision", "pending_review", "complete", "amount_known", "state",
		"realized_gross", "floating_pnl", "fees", "funding", "opening_unrealized",
		"ending_unrealized", "known_subtotal", "net", "gaps_json", "evidence_ids_json",
		"operation_ids_json", "applied_cursor_ids_json", "calculated_at_ms", "supersedes_id",
	}
}
