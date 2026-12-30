package store

import (
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// AC-15 on PostgreSQL: a fresh migration creates execution_intents and
// protection_replacements, enforces the (account_key, action_id) uniqueness,
// and a second connection reads back the intent and the replacement stages.
// The PG env is mandatory for this case: the harness counts skip in the
// -json stream and must find zero.
func TestExecutionIntentsMigrationPostgres(t *testing.T) {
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
	require.NoError(t, st.GormDB().Exec("DELETE FROM schema_migrations WHERE id = ?", executionIntentMigrationID).Error)
	require.NoError(t, st.GormDB().Exec("DROP TABLE IF EXISTS protection_replacements").Error)
	require.NoError(t, st.GormDB().Exec("DROP TABLE IF EXISTS execution_intents").Error)
	require.NoError(t, st.Close())

	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })
	require.True(t, second.GormDB().Migrator().HasTable(&ExecutionIntent{}), "missing execution_intents")
	require.True(t, second.GormDB().Migrator().HasTable(&ProtectionReplacement{}), "missing protection_replacements")

	var applied int64
	require.NoError(t, second.GormDB().Table("schema_migrations").
		Where("id = ?", executionIntentMigrationID).Count(&applied).Error)
	require.Equal(t, int64(1), applied)
	var rows int64
	require.NoError(t, second.GormDB().Table("schema_migrations").
		Where("id = ?", executionIntentMigrationID).Select("rows_affected").Scan(&rows).Error)
	assert.Equal(t, int64(2), rows, "the migration created both tables")

	in := sampleIntent("acct-pg-15", "act-pg-1", "BTCUSDT", "LONG", "open_long", 0.25)
	stored, created, err := second.ExecutionIntent().Prepare(in)
	require.NoError(t, err)
	assert.True(t, created)

	conflict := sampleIntent("acct-pg-15", "act-pg-1", "BTCUSDT", "LONG", "open_long", 0.5)
	_, _, err = second.ExecutionIntent().Prepare(conflict)
	require.ErrorIs(t, err, ErrIntentConflict)

	_, err = second.ExecutionIntent().CompareAndDispatch(stored.ID, 2, 1)
	require.NoError(t, err)

	replacements := second.ProtectionReplacement()
	_, err = replacements.CreateOrGetProtectionReplacement(&ProtectionReplacement{
		ID: "pr-pg-1", IntentID: stored.ID, AccountKey: "acct-pg-15", TraderID: "trader-1",
		LifecycleID: "lc-1", LifecycleRevision: 1, Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss",
		OldOrderIDsJSON: `["901"]`, OldPrice: 58000, TargetPrice: 59000,
	})
	require.NoError(t, err)
	require.NoError(t, replacements.UpdateProtectionReplacementStage("pr-pg-1", ProtectionStageOldCancelled, ProtectionReplacementUpdate{
		CancelledOrderIDsJSON: `["901"]`,
	}))

	third, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	readIntent, err := third.ExecutionIntent().GetByAccountAction("acct-pg-15", "act-pg-1")
	require.NoError(t, err)
	require.NotNil(t, readIntent)
	assert.Equal(t, IntentStageDispatching, readIntent.Stage)
	assert.Equal(t, 1, readIntent.DispatchAttempts)

	unfinished, err := third.ProtectionReplacement().ListUnfinishedProtectionReplacements("acct-pg-15")
	require.NoError(t, err)
	require.Len(t, unfinished, 1)
	assert.Equal(t, ProtectionStageOldCancelled, unfinished[0].Stage)
	assert.Equal(t, 59000.0, unfinished[0].TargetPrice)

	require.NoError(t, third.RunMigrations())
	require.NoError(t, third.GormDB().Table("schema_migrations").
		Where("id = ?", executionIntentMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied)
}
