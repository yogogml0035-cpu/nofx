package store

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func stopPGConfig(t *testing.T) DBConfig {
	t.Helper()
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL stop persistence test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	return DBConfig{
		Type: DBTypePostgres, Host: host, Port: port, User: os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"), DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
}

// AC-17 on PostgreSQL: a fresh process creates the stop operation and account
// segment storage through the registered migration, records the completion
// marker, and a second connection reads the rows back. The stop-pending mark
// round-trips on the configured execution volume too.
func TestStopPersistenceMigrationsPostgres(t *testing.T) {
	cfg := stopPGConfig(t)
	first, err := NewWithConfig(cfg)
	require.NoError(t, err)
	require.NoError(t, first.GormDB().Exec("DELETE FROM schema_migrations WHERE id = ?", stopPersistenceMigrationID).Error)
	require.NoError(t, first.GormDB().Exec("DROP TABLE IF EXISTS stop_operations").Error)
	require.NoError(t, first.GormDB().Exec("DROP TABLE IF EXISTS trader_account_segments").Error)
	require.NoError(t, first.Close())

	// A fresh process runs the migration and records its marker.
	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })
	require.True(t, second.GormDB().Migrator().HasTable(&StopOperation{}), "missing stop_operations")
	require.True(t, second.GormDB().Migrator().HasTable(&TraderAccountSegment{}), "missing trader_account_segments")
	var applied int64
	require.NoError(t, second.GormDB().Table("schema_migrations").
		Where("id = ?", stopPersistenceMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied)
	var rows int64
	require.NoError(t, second.GormDB().Table("schema_migrations").
		Where("id = ?", stopPersistenceMigrationID).Select("rows_affected").Scan(&rows).Error)
	assert.Equal(t, int64(2), rows, "the migration created both tables")

	// The stop operation row and its facts commit and read back.
	op, created, err := second.StopOperation().GetOrCreate(&StopOperation{
		ID: "op-pg", UserID: "user-pg", TraderID: "trader-pg", Status: StopOperationPending,
	})
	require.NoError(t, err)
	require.True(t, created)
	op.Status, op.IntentWritten, op.AuthorityRevoked, op.AccountKey = StopOperationSucceeded, true, true, "acct-pg"
	require.NoError(t, second.StopOperation().Update(op))

	// The account segment row commits and reads back.
	require.NoError(t, second.Trader().RecordAccountSegment(&TraderAccountSegment{
		UserID: "user-pg", TraderID: "trader-pg", FromAccountKey: "acct-old", ToAccountKey: "acct-pg",
		FromExchangeID: "ex-old", ToExchangeID: "ex-new", InitialBalanceReset: true,
	}))

	// A third connection reads the same rows from the real database.
	third, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	readOp, err := third.StopOperation().Get("op-pg")
	require.NoError(t, err)
	assert.Equal(t, StopOperationSucceeded, readOp.Status)
	assert.True(t, readOp.IntentWritten)
	assert.True(t, readOp.AuthorityRevoked)
	assert.Equal(t, "acct-pg", readOp.AccountKey)
	segments, err := third.Trader().ListAccountSegments("user-pg", "trader-pg")
	require.NoError(t, err)
	require.Len(t, segments, 1)
	assert.Equal(t, "acct-old", segments[0].FromAccountKey)
	assert.Equal(t, "acct-pg", segments[0].ToAccountKey)
	assert.True(t, segments[0].InitialBalanceReset)

	// The same migration does not run twice on the same database.
	require.NoError(t, third.RunMigrations())
	var count int64
	require.NoError(t, third.GormDB().Table("schema_migrations").
		Where("id = ?", stopPersistenceMigrationID).Count(&count).Error)
	assert.Equal(t, int64(1), count)

	// The stop-pending mark lives beside the locks in the configured directory.
	dir := filepath.Join(t.TempDir(), "execution")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", dir)
	path, err := WriteStopPending(StopPendingMark{OperationID: "op-pg", TraderID: "trader-pg", UserID: "user-pg", AccountKey: "acct-pg", RunID: 3})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "stop-pending", "acct-pg", "op-pg.json"), path)
	marks, err := ListStopPending("acct-pg")
	require.NoError(t, err)
	require.Len(t, marks, 1)
	assert.Equal(t, int64(3), marks[0].RunID)
	require.NoError(t, ClearStopPending("acct-pg", "op-pg"))
}
