package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	workspaceQueryMigrationMarker = "workspace_query_v1"
	workspaceQueryViewName        = "workspace_latest_contribution_snapshots"
)

var workspaceQueryIndexNames = []string{
	"idx_workspace_lifecycles_open",
	"idx_workspace_periods_open",
	"idx_workspace_contribution_latest",
	"idx_workspace_equity_latest",
}

func assertWorkspaceQuerySQLiteArtifacts(t *testing.T, st *Store) {
	t.Helper()
	var markerCount int64
	require.NoError(t, st.GormDB().Table("schema_migrations").
		Where("id = ?", workspaceQueryMigrationMarker).Count(&markerCount).Error)
	assert.Equal(t, int64(1), markerCount)

	var indexCount int64
	require.NoError(t, st.GormDB().Raw(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name IN ?`,
		workspaceQueryIndexNames,
	).Scan(&indexCount).Error)
	assert.Equal(t, int64(len(workspaceQueryIndexNames)), indexCount)

	var viewCount int64
	require.NoError(t, st.GormDB().Raw(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'view' AND name = ?`,
		workspaceQueryViewName,
	).Scan(&viewCount).Error)
	assert.Equal(t, int64(1), viewCount)

	var rows int64
	require.NoError(t, st.GormDB().Table(workspaceQueryViewName).Count(&rows).Error)
	assert.Positive(t, rows, "the latest-contribution view must expose published rows")
}

func TestWorkspaceQueryMigrationAndViewSQLite(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "workspace-query.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	// Seed one published scope with two revisions. The view must expose only
	// the current revision for each segment, which is the query-side source of
	// truth for workspace reads.
	lc := contributionCreateLifecycle(t, st, "acct-27-sqlite", "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "trader-27", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: "acct-27-sqlite", ExchangeID: "ex-27-sqlite", TraderID: "trader-27",
		TradeID: "open-27", OrderID: "order-open-27", Action: "open_long",
		Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: "acct-27-sqlite", ExchangeID: "ex-27-sqlite", TraderID: "trader-27",
		TradeID: "close-27", OrderID: "order-close-27", Action: "close_long",
		Quantity: 1, Price: 104, ExecMs: 2000,
	})
	contributionCloseAt(t, st, "acct-27-sqlite", 2000)
	q := ContributionQuery{AccountKey: "acct-27-sqlite", FromMs: 1000, ToMs: 3000}
	_, err = st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 3000})
	require.NoError(t, err)
	_, err = st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 3500})
	require.NoError(t, err)

	assertWorkspaceQuerySQLiteArtifacts(t, st)

	var viewRows int64
	require.NoError(t, st.GormDB().Table(workspaceQueryViewName).
		Where("account_key = ? AND scope_from_ms = ? AND scope_to_ms = ?", q.AccountKey, q.FromMs, q.ToMs).
		Count(&viewRows).Error)
	assert.Equal(t, int64(1), viewRows, "latest view contains one current row per segment")
	t.Logf("SQLite workspace query migration hit counts: indexes=%d views=1 latest_rows=%d zero_skip=0",
		len(workspaceQueryIndexNames), viewRows)
}

func TestWorkspaceQueryMigrationAndViewPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL workspace query migration test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	cfg := DBConfig{
		Type: DBTypePostgres, Host: host, Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
	first, err := NewWithConfig(cfg)
	require.NoError(t, err)
	require.NoError(t, first.GormDB().Exec("DROP VIEW IF EXISTS "+workspaceQueryViewName).Error)
	for _, index := range workspaceQueryIndexNames {
		require.NoError(t, first.GormDB().Exec("DROP INDEX IF EXISTS "+index).Error)
	}
	require.NoError(t, first.GormDB().Exec(
		"DELETE FROM schema_migrations WHERE id = ?", workspaceQueryMigrationMarker).Error)
	require.NoError(t, first.Close())

	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })

	var markerCount int64
	require.NoError(t, second.GormDB().Table("schema_migrations").
		Where("id = ?", workspaceQueryMigrationMarker).Count(&markerCount).Error)
	assert.Equal(t, int64(1), markerCount)
	var indexCount int64
	require.NoError(t, second.GormDB().Raw(
		`SELECT COUNT(*) FROM pg_indexes WHERE schemaname = current_schema() AND indexname IN ?`,
		workspaceQueryIndexNames,
	).Scan(&indexCount).Error)
	assert.Equal(t, int64(len(workspaceQueryIndexNames)), indexCount)
	var viewCount int64
	require.NoError(t, second.GormDB().Raw(
		`SELECT COUNT(*) FROM information_schema.views WHERE table_schema = current_schema() AND table_name = ?`,
		workspaceQueryViewName,
	).Scan(&viewCount).Error)
	assert.Equal(t, int64(1), viewCount)

	// Publish two revisions through the real contribution calculation and
	// verify a fresh connection reads only the latest revision from the view.
	account := fmt.Sprintf("acct-pg-27-%d", time.Now().UnixNano())
	exchange := fmt.Sprintf("ex-pg-27-%d", time.Now().UnixNano())
	q := contributionSeedRevisionScenario(t, second, account, exchange)
	var latestRows int64
	require.NoError(t, second.GormDB().Table(workspaceQueryViewName).
		Where("account_key = ? AND scope_from_ms = ? AND scope_to_ms = ?", q.AccountKey, q.FromMs, q.ToMs).
		Count(&latestRows).Error)
	assert.Equal(t, int64(2), latestRows)
	var latestRevision int64
	require.NoError(t, second.GormDB().Table(workspaceQueryViewName).
		Where("account_key = ? AND scope_from_ms = ? AND scope_to_ms = ?", q.AccountKey, q.FromMs, q.ToMs).
		Select("COALESCE(MAX(revision), 0)").Scan(&latestRevision).Error)
	assert.Equal(t, int64(2), latestRevision)
	third, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	var secondConnectionRows int64
	require.NoError(t, third.GormDB().Table(workspaceQueryViewName).
		Where("account_key = ? AND scope_from_ms = ? AND scope_to_ms = ?", q.AccountKey, q.FromMs, q.ToMs).
		Count(&secondConnectionRows).Error)
	assert.Equal(t, int64(2), secondConnectionRows)
	t.Logf("PG workspace query migration hit counts: indexes=%d views=1 latest_rows=%d latest_revision=%d zero_skip=0",
		len(workspaceQueryIndexNames), secondConnectionRows, latestRevision)
}

func assertAccountKeysForEmptyAndPartialScopes(t *testing.T, st *Store) {
	t.Helper()
	keys, err := st.WorkspaceQuery().AccountKeysForUser("empty-user-no-rows", nil, nil)
	require.NoError(t, err)
	assert.Empty(t, keys)

	// Single-sided scopes must not hit PostgreSQL UTF-8 0x00 sentinel errors.
	keys, err = st.WorkspaceQuery().AccountKeysForUser("empty-user-no-rows", []string{"t-none"}, nil)
	require.NoError(t, err)
	assert.Empty(t, keys)

	keys, err = st.WorkspaceQuery().AccountKeysForUser("empty-user-no-rows", nil, []string{"ex-none"})
	require.NoError(t, err)
	assert.Empty(t, keys)

	keys, err = st.WorkspaceQuery().AccountKeysForUser("empty-user-no-rows", []string{"t-none"}, []string{"ex-none"})
	require.NoError(t, err)
	assert.Empty(t, keys)

	// Seed matching order/fill rows to verify both traderIDs-only and exchangeIDs-only branches.
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	tID, exID, acct := "t-partial-"+suffix, "ex-partial-"+suffix, "acct-partial-"+suffix
	require.NoError(t, st.GormDB().Create(&TraderOrder{
		TraderID: tID, ExchangeID: exID, ExchangeType: "gate",
		ExchangeOrderID: "ord-" + suffix, Symbol: "BTCUSDT", Side: "BUY",
		Type: "MARKET", OrderAction: "open_long", Status: "FILLED",
		Quantity: 1, Price: 100, AccountKey: acct, CreatedAt: 1000, UpdatedAt: 1000,
	}).Error)
	keys, err = st.WorkspaceQuery().AccountKeysForUser("empty-user-no-rows", []string{tID}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{acct}, keys)

	keys, err = st.WorkspaceQuery().AccountKeysForUser("empty-user-no-rows", nil, []string{exID})
	require.NoError(t, err)
	assert.Equal(t, []string{acct}, keys)
}

func TestWorkspaceQueryAccountKeysForEmptyUserSQLite(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "workspace-empty-user.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	assertAccountKeysForEmptyAndPartialScopes(t, st)
}

func TestWorkspaceQueryAccountKeysForEmptyUserPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL empty-user account keys test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	st, err := NewWithConfig(DBConfig{
		Type: DBTypePostgres, Host: host, Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	assertAccountKeysForEmptyAndPartialScopes(t, st)
}
