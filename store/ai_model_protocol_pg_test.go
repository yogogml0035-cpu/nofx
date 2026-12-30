package store

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

// TestAIModelSchemaAddsProtocolColumnPostgres checks the PostgreSQL branch of
// initTables against a real instance: a deployment whose ai_models table
// predates api_protocol must gain the column and the provider-default
// backfill on startup, without touching a value the user already chose.
// Skipped unless the harness points NOFX_TEST_PG_* at a disposable database.
func TestAIModelSchemaAddsProtocolColumnPostgres(t *testing.T) {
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

	legacy := map[string]mcp.APIProtocol{
		"pg_legacy_openai":    mcp.APIProtocolOpenAIResponses,
		"pg_legacy_mixedcase": mcp.APIProtocolOpenAIResponses,
		"pg_legacy_claude":    mcp.APIProtocolAnthropicMessages,
		"pg_legacy_deepseek":  mcp.APIProtocolOpenAIChatCompletions,
	}

	// First open makes sure the table exists, then the test rewinds it to the
	// pre-03a shape and seeds rows the way an old binary would.
	st, err := NewWithConfig(cfg)
	require.NoError(t, err)
	db := st.GormDB()
	require.NoError(t, db.Exec(`DELETE FROM ai_models WHERE id IN ('pg_legacy_openai', 'pg_legacy_mixedcase', 'pg_legacy_claude', 'pg_legacy_deepseek', 'pg_legacy_keep', 'pg_legacy_qwen')`).Error)
	require.NoError(t, db.Exec(`ALTER TABLE ai_models DROP COLUMN IF EXISTS api_protocol`).Error)
	require.NoError(t, db.Exec(`INSERT INTO ai_models (id, user_id, name, provider, enabled, api_key, custom_api_url, custom_model_name) VALUES
		('pg_legacy_openai', 'default', 'PG Relay GPT', 'openai', true, 'sk-openai', 'https://relay.example/v1', 'gpt-4o'),
		('pg_legacy_mixedcase', 'default', 'PG Mixed Case GPT', 'OpenAI', true, 'sk-openai-2', '', 'gpt-4o'),
		('pg_legacy_claude', 'default', 'PG Claude', 'claude', true, 'sk-claude', '', 'claude-sonnet'),
		('pg_legacy_deepseek', 'default', 'PG DeepSeek', 'deepseek', true, 'sk-deepseek', '', 'deepseek-chat')`).Error)
	require.NoError(t, st.Close())

	st, err = NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	db = st.GormDB()

	require.True(t, db.Migrator().HasColumn(&AIModel{}, "APIProtocol"), "api_protocol column was not added")
	var col struct {
		IsNullable    string `gorm:"column:is_nullable"`
		ColumnDefault string `gorm:"column:column_default"`
	}
	require.NoError(t, db.Raw(`SELECT is_nullable, column_default FROM information_schema.columns
		WHERE table_name = 'ai_models' AND column_name = 'api_protocol'`).Scan(&col).Error)
	assert.Equal(t, "NO", col.IsNullable, "api_protocol must be NOT NULL")
	assert.True(t, strings.Contains(col.ColumnDefault, "''"), "api_protocol must default to an empty string, got %q", col.ColumnDefault)

	for id, protocol := range legacy {
		model, err := st.AIModel().GetOwned("default", id)
		require.NoError(t, err, id)
		assert.Equal(t, string(protocol), model.APIProtocol, id)
	}
	relay, err := st.AIModel().GetOwned("default", "pg_legacy_openai")
	require.NoError(t, err)
	assert.Equal(t, "PG Relay GPT", relay.Name)
	assert.Equal(t, "sk-openai", string(relay.APIKey))

	// A value the user chose survives a restart.
	require.NoError(t, db.Exec(`UPDATE ai_models SET api_protocol = ? WHERE id = 'pg_legacy_openai'`,
		string(mcp.APIProtocolOpenAIChatCompletions)).Error)
	require.NoError(t, st.Close())
	st, err = NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	relay, err = st.AIModel().GetOwned("default", "pg_legacy_openai")
	require.NoError(t, err)
	assert.Equal(t, string(mcp.APIProtocolOpenAIChatCompletions), relay.APIProtocol)

	// An old binary's INSERT omits the column: it executes, reads back empty,
	// and receives the provider default on the next startup.
	require.NoError(t, st.GormDB().Exec(`INSERT INTO ai_models (id, user_id, name, provider, enabled, api_key)
		VALUES ('pg_legacy_qwen', 'default', 'PG Qwen', 'qwen', true, 'sk-qwen')`).Error)
	inserted, err := st.AIModel().GetOwned("default", "pg_legacy_qwen")
	require.NoError(t, err)
	assert.Equal(t, "", inserted.APIProtocol)
	require.NoError(t, st.Close())
	st, err = NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	inserted, err = st.AIModel().GetOwned("default", "pg_legacy_qwen")
	require.NoError(t, err)
	assert.Equal(t, string(mcp.APIProtocolOpenAIChatCompletions), inserted.APIProtocol)
}
