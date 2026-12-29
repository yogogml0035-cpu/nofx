package store

import (
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecoveryStateMigrationPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL recovery state test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	cfg := DBConfig{
		Type: DBTypePostgres, Host: host, Port: port, User: os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"), DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
	st, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.True(t, st.GormDB().Migrator().HasTable(&RecoveryState{}))
	require.True(t, st.GormDB().Migrator().HasTable(&RecoveryConflict{}))

	// Clean any rows left by a previous test run on the disposable database.
	require.NoError(t, st.GormDB().Where("trader_id IN ?", []string{"pg-rec-a", "pg-rec-b"}).Delete(&RecoveryState{}).Error)
	require.NoError(t, st.GormDB().Where("account_key = ?", "acct-pg-rec").Delete(&RecoveryConflict{}).Error)
	require.NoError(t, st.GormDB().Where("id IN ?", []string{"pg-rec-a", "pg-rec-b"}).Delete(&Trader{}).Error)
	require.NoError(t, st.GormDB().Where("id = ?", "ex-pg-rec").Delete(&Exchange{}).Error)

	require.NoError(t, st.GormDB().Create(&Exchange{
		ID: "ex-pg-rec", UserID: "user-pg-rec", ExchangeType: "gate", AccountName: "pg-acct",
		AccountKey: "acct-pg-rec", Enabled: true, APIKey: "k", SecretKey: "s",
	}).Error)
	require.NoError(t, st.Trader().Create(&Trader{
		ID: "pg-rec-a", UserID: "user-pg-rec", Name: "PGA", AIModelID: "m1", ExchangeID: "ex-pg-rec",
		StrategyID: "s1", DesiredState: TraderDesiredRunning, RuntimeStatus: TraderRuntimeRestricted,
		Reason: "multiple_desired_running", RunStrategyVersion: 0,
	}))
	require.NoError(t, st.Trader().Create(&Trader{
		ID: "pg-rec-b", UserID: "user-pg-rec", Name: "PGB", AIModelID: "m1", ExchangeID: "ex-pg-rec",
		StrategyID: "s1", DesiredState: TraderDesiredRunning, RuntimeStatus: TraderRuntimeRecovering,
		RunStrategyVersion: 1,
	}))

	// Re-run the registered migration against PostgreSQL and verify hit counts.
	require.NoError(t, st.GormDB().Exec(`DELETE FROM schema_migrations WHERE id = ?`, recoveryStateMigrationID).Error)
	require.NoError(t, st.RunMigrations())

	var rowsAffected int64
	require.NoError(t, st.GormDB().Raw(`SELECT rows_affected FROM schema_migrations WHERE id = ?`, recoveryStateMigrationID).Scan(&rowsAffected).Error)
	assert.GreaterOrEqual(t, rowsAffected, int64(4))

	states, err := st.Recovery().ListStatesByUser("user-pg-rec")
	require.NoError(t, err)
	assert.Len(t, states, 2)

	conflicts, err := st.Recovery().ListOpenConflictsByUser("user-pg-rec")
	require.NoError(t, err)
	assert.Len(t, conflicts, 2)

	// Verify strict phase order and idempotent resolve through a second PG connection.
	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })

	_, err = second.Recovery().AdvancePhase("pg-rec-b", "user-pg-rec", "acct-pg-rec", 5, RecoveryPhaseReconciled, RecoveryStatePatch{})
	require.ErrorIs(t, err, ErrRecoveryOrderViolation)
	row, err := second.Recovery().AdvancePhase("pg-rec-b", "user-pg-rec", "acct-pg-rec", 5, RecoveryPhaseLockEpoch, RecoveryStatePatch{
		DesiredState: TraderDesiredRunning, RuntimeStatus: TraderRuntimeRecovering,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, row.PhaseOrder)

	resolved, err := second.Recovery().ResolveConflict("acct-pg-rec", "user-pg-rec", "pg-req-1", "pg-rec-b", []string{"pg-rec-a"})
	require.NoError(t, err)
	assert.Equal(t, RecoveryConflictResolved, resolved.Status)
	replayed, err := st.Recovery().GetConflictByRequestID("user-pg-rec", "pg-req-1")
	require.NoError(t, err)
	require.NotNil(t, replayed)
	assert.Equal(t, resolved.ID, replayed.ID)

	t.Logf("postgres recovery migration rows_affected=%d states=%d conflicts=%d", rowsAffected, len(states), len(conflicts))
}
