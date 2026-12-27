package store

import (
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

// AC-01 on PostgreSQL: a legacy traders table gains the five columns on
// startup, the migration derives the state from the old flag, a conflicting row
// is never written as running, and another connection reads the same values.
// Skipped unless the harness points NOFX_TEST_PG_* at a disposable database.
func TestTraderRuntimeStateMigrationPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL migration test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	cfg := DBConfig{
		Type: DBTypePostgres, Host: host, Port: port, User: os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"), DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
	st, err := NewWithConfig(cfg)
	require.NoError(t, err)
	require.NoError(t, st.GormDB().Exec("DELETE FROM schema_migrations WHERE id = ?", traderRuntimeStateMigrationID).Error)
	for _, column := range []string{"desired_state", "runtime_status", "reason", "run_id", "run_strategy_id"} {
		require.NoError(t, st.GormDB().Exec("ALTER TABLE traders DROP COLUMN IF EXISTS "+column).Error)
	}
	seedLegacyRuntimeRows(t, st.GormDB())
	require.NoError(t, st.Close())

	// A fresh process finds the legacy table, adds the columns and derives.
	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })
	for _, column := range []string{"desired_state", "runtime_status", "reason", "run_id", "run_strategy_id"} {
		require.True(t, second.GormDB().Migrator().HasColumn(&Trader{}, column), "missing migrated column %s", column)
	}
	assertLegacyRuntimeRows(t, second.GormDB())

	// A second connection reads the same rows, columns and derived values.
	third, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	assertLegacyRuntimeRows(t, third.GormDB())
}
