package store

import (
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

// A4-03: a PostgreSQL deployment with an existing traders table must gain the
// persisted prompt-budget columns on startup instead of ignoring them.
// Skipped unless the test harness points NOFX_TEST_PG_* at a disposable DB.
func TestTraderSchemaAddsPromptBudgetColumnsPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL migration test skipped")
	}
	cfg := DBConfig{
		Type: DBTypePostgres, Host: host, Port: 15437, User: os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"), DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
	if port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT")); port > 0 {
		cfg.Port = port
	}
	st, err := NewWithConfig(cfg)
	require.NoError(t, err)
	require.NoError(t, st.GormDB().Exec("ALTER TABLE traders DROP COLUMN IF EXISTS last_prompt_input_tokens").Error)
	require.NoError(t, st.GormDB().Exec("ALTER TABLE traders DROP COLUMN IF EXISTS last_prompt_output_budget").Error)
	require.NoError(t, st.GormDB().Exec("ALTER TABLE traders DROP COLUMN IF EXISTS last_prompt_at").Error)
	require.NoError(t, st.GormDB().Exec("ALTER TABLE traders DROP COLUMN IF EXISTS last_prompt_config_hash").Error)
	require.NoError(t, st.Close())

	st, err = NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	for _, column := range []string{"last_prompt_input_tokens", "last_prompt_output_budget", "last_prompt_at", "last_prompt_config_hash"} {
		require.True(t, st.GormDB().Migrator().HasColumn(&Trader{}, column), "missing migrated column %s", column)
	}
}
