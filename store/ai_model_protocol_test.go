package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"nofx/logger"
	"nofx/mcp"
)

// createLegacyAIModelDB writes the pre-03a ai_models shape (no api_protocol)
// and seeds one row per provider family, including an openai row behind a
// custom relay URL.
func createLegacyAIModelDB(t *testing.T, path string) {
	t.Helper()
	legacy, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, legacy.Exec(`CREATE TABLE ai_models (
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL DEFAULT 'default',
		name TEXT NOT NULL,
		provider TEXT NOT NULL,
		enabled INTEGER DEFAULT 0,
		api_key TEXT DEFAULT '',
		custom_api_url TEXT DEFAULT '',
		custom_model_name TEXT DEFAULT '',
		reasoning_effort TEXT NOT NULL DEFAULT 'low',
		context_window INTEGER NOT NULL DEFAULT 1000000,
		max_output_tokens INTEGER NOT NULL DEFAULT 65536,
		created_at DATETIME,
		updated_at DATETIME
	)`).Error)
	require.NoError(t, legacy.Exec(`INSERT INTO ai_models
		(id, user_id, name, provider, enabled, api_key, custom_api_url, custom_model_name)
	VALUES
		('legacy_openai_relay', 'default', 'Relay GPT', 'openai', 1, 'sk-openai', 'https://relay.example/v1', 'gpt-4o'),
		('legacy_openai_plain', 'default', 'OpenAI', 'openai', 1, 'sk-openai-2', '', 'gpt-4o-mini'),
		('legacy_claude', 'default', 'Claude', 'claude', 1, 'sk-claude', '', 'claude-sonnet'),
		('legacy_deepseek', 'default', 'DeepSeek', 'deepseek', 1, 'sk-deepseek', 'https://api.deepseek.com', 'deepseek-chat')`).Error)
	sqlDB, err := legacy.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
}

func TestAIModelProtocolMigrationBackfillsLegacyRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-protocol.db")
	createLegacyAIModelDB(t, path)

	var logs bytes.Buffer
	logger.Log.SetOutput(&logs)
	t.Cleanup(func() { logger.Log.SetOutput(os.Stdout) })

	st, err := New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	// Column definition: NOT NULL with a safe default so an old binary's
	// INSERT (which omits the column) still executes.
	require.True(t, st.GormDB().Migrator().HasColumn(&AIModel{}, "APIProtocol"))
	type pragmaColumn struct {
		Name      string  `gorm:"column:name"`
		Notnull   int     `gorm:"column:notnull"`
		DfltValue *string `gorm:"column:dflt_value"`
	}
	var cols []pragmaColumn
	require.NoError(t, st.GormDB().Raw(`PRAGMA table_info(ai_models)`).Scan(&cols).Error)
	var found bool
	for _, col := range cols {
		if col.Name != "api_protocol" {
			continue
		}
		found = true
		assert.Equal(t, 1, col.Notnull, "api_protocol must be NOT NULL: %+v", col)
		require.NotNil(t, col.DfltValue, "api_protocol must have a default: %+v", col)
		// The sqlite driver quotes string defaults with double quotes for every
		// column (api_key, reasoning_effort), so accept either spelling here.
		assert.Contains(t, []string{"''", `""`}, *col.DfltValue, "api_protocol must default to an empty string: %+v", col)
	}
	require.True(t, found, "api_protocol column missing from %+v", cols)

	want := map[string]mcp.APIProtocol{
		"legacy_openai_relay": mcp.APIProtocolOpenAIResponses,
		"legacy_openai_plain": mcp.APIProtocolOpenAIResponses,
		"legacy_claude":       mcp.APIProtocolAnthropicMessages,
		"legacy_deepseek":     mcp.APIProtocolOpenAIChatCompletions,
	}
	for id, protocol := range want {
		model, err := st.AIModel().Get("default", id)
		require.NoError(t, err, id)
		assert.Equal(t, string(protocol), model.APIProtocol, id)
	}
	// The backfill touches only api_protocol.
	relay, err := st.AIModel().Get("default", "legacy_openai_relay")
	require.NoError(t, err)
	assert.Equal(t, "Relay GPT", relay.Name)
	assert.Equal(t, "https://relay.example/v1", relay.CustomAPIURL)
	assert.Equal(t, "sk-openai", string(relay.APIKey))

	// Compat risk flag: openai rows behind a custom relay are counted before
	// the backfill and named in one warning.
	assert.Contains(t, logs.String(), "count=1 openai rows with custom_api_url")
	assert.Contains(t, logs.String(), "openai_responses")

	// Re-running initTables is idempotent.
	require.NoError(t, st.AIModel().initTables())
	for id, protocol := range want {
		model, err := st.AIModel().Get("default", id)
		require.NoError(t, err, id)
		assert.Equal(t, string(protocol), model.APIProtocol, id)
	}

	// A row the user switched to chat completions must survive a restart.
	require.NoError(t, st.GormDB().Exec(`UPDATE ai_models SET api_protocol = ? WHERE id = 'legacy_openai_relay'`,
		string(mcp.APIProtocolOpenAIChatCompletions)).Error)
	require.NoError(t, st.Close())
	st, err = New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	relay, err = st.AIModel().Get("default", "legacy_openai_relay")
	require.NoError(t, err)
	assert.Equal(t, string(mcp.APIProtocolOpenAIChatCompletions), relay.APIProtocol)

	// An old binary's INSERT omits the column: it must execute, read back
	// empty until the next startup, and then receive the provider default.
	require.NoError(t, st.GormDB().Exec(`INSERT INTO ai_models (id, user_id, name, provider, enabled, api_key)
		VALUES ('legacy_qwen', 'default', 'Qwen', 'qwen', 1, 'sk-qwen')`).Error)
	inserted, err := st.AIModel().Get("default", "legacy_qwen")
	require.NoError(t, err)
	assert.Equal(t, "", inserted.APIProtocol)
	require.NoError(t, st.Close())
	st, err = New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	inserted, err = st.AIModel().Get("default", "legacy_qwen")
	require.NoError(t, err)
	assert.Equal(t, string(mcp.APIProtocolOpenAIChatCompletions), inserted.APIProtocol)
}
