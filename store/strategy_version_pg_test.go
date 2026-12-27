package store

import (
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

// AC-15 on PostgreSQL: the version, snapshot and binding migrations run on a
// legacy database, existing strategies get their first revision, and another
// connection reads the version and the snapshot rows back. Skipped unless the
// harness points NOFX_TEST_PG_* at a disposable database.
func TestStrategyVersionMigrationPostgres(t *testing.T) {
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
	for _, id := range []string{strategyVersionMigrationID, strategyRunSnapshotMigrationID, traderRunStrategyVersionMigrationID} {
		require.NoError(t, st.GormDB().Exec("DELETE FROM schema_migrations WHERE id = ?", id).Error)
	}
	require.NoError(t, st.GormDB().Exec("DROP TABLE IF EXISTS strategy_run_snapshots").Error)
	require.NoError(t, st.GormDB().Exec("ALTER TABLE strategies DROP COLUMN IF EXISTS version").Error)
	require.NoError(t, st.GormDB().Exec("ALTER TABLE traders DROP COLUMN IF EXISTS run_strategy_version").Error)
	require.NoError(t, st.GormDB().Exec("DELETE FROM strategies WHERE id = ?", "strategy-pg-legacy").Error)
	require.NoError(t, st.GormDB().Exec("DELETE FROM traders WHERE id = ?", "trader-pg-legacy").Error)
	require.NoError(t, st.GormDB().Exec(`INSERT INTO strategies (id, user_id, name, description, is_active, is_default, config, created_at, updated_at)
		VALUES ('strategy-pg-legacy', 'user-pg', 'legacy', '', false, false, ?, now(), now())`,
		strategyConfigJSON(t, "BTCUSDT")).Error)
	require.NoError(t, st.Close())

	// A fresh process finds the legacy schema and runs the three migrations.
	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })
	require.True(t, second.GormDB().Migrator().HasColumn(&Strategy{}, "Version"))
	require.True(t, second.GormDB().Migrator().HasColumn(&Trader{}, "RunStrategyVersion"))
	require.True(t, second.GormDB().Migrator().HasTable(&StrategyRunSnapshot{}))
	for _, id := range []string{strategyVersionMigrationID, strategyRunSnapshotMigrationID, traderRunStrategyVersionMigrationID} {
		var applied int64
		require.NoError(t, second.GormDB().Table("schema_migrations").Where("id = ?", id).Count(&applied).Error)
		require.Equal(t, int64(1), applied, "migration %s must be recorded", id)
	}
	var legacyVersion int64
	require.NoError(t, second.GormDB().Raw(`SELECT version FROM strategies WHERE id = 'strategy-pg-legacy'`).Scan(&legacyVersion).Error)
	require.Equal(t, int64(1), legacyVersion, "an existing strategy gets its first revision")

	// An adoption on this connection is read back on another connection.
	snapshot, err := second.Strategy().Adopt("user-pg", "strategy-pg-legacy")
	require.NoError(t, err)
	require.Equal(t, int64(1), snapshot.Version)
	third, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	readBack, err := third.Strategy().RunSnapshot("user-pg", "strategy-pg-legacy", 1)
	require.NoError(t, err)
	require.Equal(t, snapshot.ConfigHash, readBack.ConfigHash)
	require.Equal(t, snapshot.Config, readBack.Config)

	// The binding migration keeps a legacy row unproven instead of inventing a version.
	require.NoError(t, third.GormDB().Exec(`INSERT INTO traders (id, user_id, name, ai_model_id, exchange_id, strategy_id, initial_balance, scan_interval_minutes, is_cross_margin, show_in_competition, desired_state, runtime_status, created_at, updated_at)
		VALUES ('trader-pg-legacy', 'user-pg', 'legacy', 'm', 'e', 'strategy-pg-legacy', 100, 3, true, true, 'stopped', 'stopped', now(), now())`).Error)
	var adopted int64
	require.NoError(t, third.GormDB().Raw(`SELECT run_strategy_version FROM traders WHERE id = 'trader-pg-legacy'`).Scan(&adopted).Error)
	require.Zero(t, adopted)
}
