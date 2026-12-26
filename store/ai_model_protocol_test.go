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

	"nofx/crypto"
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
		('legacy_openai_mixedcase', 'default', 'Mixed Case GPT', 'OpenAI', 1, 'sk-openai-3', '', 'gpt-4o'),
		('legacy_claude', 'default', 'Claude', 'claude', 1, 'sk-claude', '', 'claude-sonnet'),
		('legacy_claude_mixedcase', 'default', 'Mixed Case Claude', 'Claude', 1, 'sk-claude-2', '', 'claude-sonnet'),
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
		// Create never lowercased the provider, so legacy rows can be mixed
		// case; the backfill must resolve them like mcp.DefaultAPIProtocol does.
		"legacy_openai_mixedcase": mcp.APIProtocolOpenAIResponses,
		"legacy_claude":           mcp.APIProtocolAnthropicMessages,
		"legacy_claude_mixedcase": mcp.APIProtocolAnthropicMessages,
		"legacy_deepseek":         mcp.APIProtocolOpenAIChatCompletions,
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

func newProtocolStore(t *testing.T) *Store {
	t.Helper()
	st, err := New(filepath.Join(t.TempDir(), "protocol.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestAIModelProtocolCreateDefaultsByProvider(t *testing.T) {
	st := newProtocolStore(t)
	cases := []struct {
		id, provider string
		want         mcp.APIProtocol
	}{
		{"openai", "openai", mcp.APIProtocolOpenAIResponses},
		{"claude", "claude", mcp.APIProtocolAnthropicMessages},
		{"deepseek", "deepseek", mcp.APIProtocolOpenAIChatCompletions},
	}
	for _, tc := range cases {
		id, err := st.AIModel().UpsertWithProvider("user-1", tc.id, tc.provider, tc.provider, true, "sk-"+tc.id, "", "m", "", ModelCapabilityUpdate{})
		require.NoError(t, err)
		stored, err := st.AIModel().GetOwned("user-1", id)
		require.NoError(t, err)
		assert.Equal(t, string(tc.want), stored.APIProtocol, tc.provider)
	}

	// The plain Create path writes the same default.
	require.NoError(t, st.AIModel().Create("user-1", "qwen-row", "Qwen", "qwen", true, "sk-qwen", ""))
	stored, err := st.AIModel().GetOwned("user-1", "qwen-row")
	require.NoError(t, err)
	assert.Equal(t, string(mcp.APIProtocolOpenAIChatCompletions), stored.APIProtocol)
}

func TestAIModelProtocolUpdateKeepsStoredWhenOmitted(t *testing.T) {
	st := newProtocolStore(t)
	explicit := string(mcp.APIProtocolOpenAIChatCompletions)
	_, err := st.AIModel().UpsertWithProvider("user-1", "openai", "openai", "OpenAI", true, "sk", "", "gpt", "", ModelCapabilityUpdate{APIProtocol: &explicit})
	require.NoError(t, err)

	// Omitted through every update entry point: the stored protocol stays.
	require.NoError(t, st.AIModel().Update("user-1", "user-1_openai", false, "", "", "", ""))
	require.NoError(t, st.AIModel().UpdateWithName("user-1", "user-1_openai", "", true, "", "", "", ""))
	require.NoError(t, st.AIModel().UpdateWithNameAndCapability("user-1", "user-1_openai", "", true, "", "", "", "", ModelCapabilityUpdate{}))
	stored, err := st.AIModel().GetOwned("user-1", "user-1_openai")
	require.NoError(t, err)
	assert.Equal(t, explicit, stored.APIProtocol)

	// An explicit value replaces it.
	switched := string(mcp.APIProtocolOpenAIResponses)
	require.NoError(t, st.AIModel().UpdateWithNameAndCapability("user-1", "user-1_openai", "", true, "", "", "", "", ModelCapabilityUpdate{APIProtocol: &switched}))
	stored, err = st.AIModel().GetOwned("user-1", "user-1_openai")
	require.NoError(t, err)
	assert.Equal(t, switched, stored.APIProtocol)
}

func TestAIModelProtocolRejectsInvalidWithoutWriting(t *testing.T) {
	st := newProtocolStore(t)
	_, err := st.AIModel().UpsertWithProvider("user-1", "openai", "openai", "OpenAI", true, "sk-openai", "", "gpt", "", ModelCapabilityUpdate{})
	require.NoError(t, err)
	_, err = st.AIModel().UpsertWithProvider("user-1", "claude", "claude", "Claude", true, "sk-claude", "", "opus", "", ModelCapabilityUpdate{})
	require.NoError(t, err)
	openaiBefore, err := st.AIModel().GetOwned("user-1", "user-1_openai")
	require.NoError(t, err)
	claudeBefore, err := st.AIModel().GetOwned("user-1", "user-1_claude")
	require.NoError(t, err)

	cases := []struct {
		name, id, provider, protocol string
	}{
		{"empty", "user-1_openai", "openai", ""},
		{"unknown", "user-1_openai", "openai", "openai_legacy"},
		{"anthropic on openai", "user-1_openai", "openai", string(mcp.APIProtocolAnthropicMessages)},
		{"responses on claude", "user-1_claude", "claude", string(mcp.APIProtocolOpenAIResponses)},
		{"chat on claude", "user-1_claude", "claude", string(mcp.APIProtocolOpenAIChatCompletions)},
		{"anthropic on a new deepseek row", "deepseek", "deepseek", string(mcp.APIProtocolAnthropicMessages)},
		{"unknown on a new deepseek row", "deepseek", "deepseek", "grpc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			protocol := tc.protocol
			_, err := st.AIModel().UpsertWithProvider("user-1", tc.id, tc.provider, "", true, "sk-changed", "", "m-changed", "",
				ModelCapabilityUpdate{APIProtocol: &protocol})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "api_protocol")
		})
	}

	// Existing rows keep every field; a rejected create leaves no row.
	openaiAfter, err := st.AIModel().GetOwned("user-1", "user-1_openai")
	require.NoError(t, err)
	assert.Equal(t, openaiBefore.APIProtocol, openaiAfter.APIProtocol)
	assert.Equal(t, openaiBefore.APIKey, openaiAfter.APIKey)
	assert.Equal(t, openaiBefore.CustomModelName, openaiAfter.CustomModelName)
	claudeAfter, err := st.AIModel().GetOwned("user-1", "user-1_claude")
	require.NoError(t, err)
	assert.Equal(t, claudeBefore.APIProtocol, claudeAfter.APIProtocol)
	assert.Equal(t, claudeBefore.APIKey, claudeAfter.APIKey)
	_, err = st.AIModel().GetOwned("user-1", "user-1_deepseek")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestGetOwnedNeverFallsBackToDefaultUser(t *testing.T) {
	st := newProtocolStore(t)
	require.NoError(t, st.AIModel().Create("default", "shared", "Shared", "openai", true, "sk", ""))

	// Get keeps its documented cross-user fallback for existing callers.
	viaGet, err := st.AIModel().Get("user-1", "shared")
	require.NoError(t, err)
	assert.Equal(t, "default", viaGet.UserID)

	// GetOwned is strictly owner-scoped.
	_, err = st.AIModel().GetOwned("user-1", "shared")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	owned, err := st.AIModel().GetOwned("default", "shared")
	require.NoError(t, err)
	assert.Equal(t, "shared", owned.ID)
	_, err = st.AIModel().GetOwned("default", "")
	require.Error(t, err)

	// Delete is owner-scoped too: another user cannot remove the row.
	require.Error(t, st.AIModel().Delete("user-1", "shared"))
	_, err = st.AIModel().GetOwned("default", "shared")
	require.NoError(t, err)
}

// applyModelUpdates is only reachable with a target resolved under the same
// user, so the user_id predicate is defense in depth. This guards it with a
// forged target through the package-private seam.
func TestApplyModelUpdatesIsOwnerScoped(t *testing.T) {
	st := newProtocolStore(t)
	require.NoError(t, st.AIModel().Create("default", "m1", "M1", "openai", true, "sk", ""))

	require.NoError(t, st.AIModel().applyModelUpdates(&AIModel{ID: "m1", UserID: "user-1"}, "Hijacked", false, "", "", "", "", ModelCapabilityUpdate{}))
	stored, err := st.AIModel().GetOwned("default", "m1")
	require.NoError(t, err)
	assert.Equal(t, "M1", stored.Name)
	assert.True(t, stored.Enabled)

	contextWindow := 200_000
	err = st.AIModel().applyModelUpdates(&AIModel{ID: "m1", UserID: "user-1"}, "Hijacked", false, "", "", "", "", ModelCapabilityUpdate{ContextWindow: &contextWindow})
	require.ErrorIs(t, err, ErrModelCapabilityConflict)
	stored, err = st.AIModel().GetOwned("default", "m1")
	require.NoError(t, err)
	assert.Equal(t, "M1", stored.Name)
	assert.Equal(t, DefaultContextWindow, stored.ContextWindow)
}

func TestAIModelUsableRequiresEnabledAndValidCredential(t *testing.T) {
	for _, key := range []string{"OPENAI_API_KEY", "DEEPSEEK_API_KEY"} {
		t.Setenv(key, "")
	}
	var nilModel *AIModel
	assert.False(t, nilModel.Usable())

	row := func(enabled bool, provider, key, protocol string) *AIModel {
		return &AIModel{Enabled: enabled, Provider: provider, APIKey: crypto.EncryptedString(key), APIProtocol: protocol}
	}
	assert.True(t, row(true, "openai", "sk-x", string(mcp.APIProtocolOpenAIResponses)).Usable())
	assert.False(t, row(false, "openai", "sk-x", string(mcp.APIProtocolOpenAIResponses)).Usable(), "disabled row")
	assert.False(t, row(true, "openai", "", string(mcp.APIProtocolOpenAIResponses)).Usable(), "no credential")
	assert.False(t, row(true, "openai", "   ", string(mcp.APIProtocolOpenAIResponses)).Usable(), "blank credential")

	// A provider environment variable is a valid credential, same as hasUsableAPIKey.
	t.Setenv("DEEPSEEK_API_KEY", "sk-from-env")
	assert.True(t, row(true, "deepseek", "", string(mcp.APIProtocolOpenAIChatCompletions)).Usable())
	t.Setenv("DEEPSEEK_API_KEY", "")
	assert.False(t, row(true, "deepseek", "", string(mcp.APIProtocolOpenAIChatCompletions)).Usable())
}

func TestAIModelUsableFailsClosedOnMissingOrUnknownProtocol(t *testing.T) {
	// A row with a key but no persisted protocol is unusable: nothing guesses
	// a protocol from the provider name at runtime.
	assert.False(t, (&AIModel{Enabled: true, Provider: "openai", APIKey: "sk", APIProtocol: ""}).Usable(), "empty protocol")
	assert.False(t, (&AIModel{Enabled: true, Provider: "openai", APIKey: "sk", APIProtocol: "openai_legacy"}).Usable(), "unknown protocol")
	assert.False(t, (&AIModel{Enabled: true, Provider: "openai", APIKey: "sk", APIProtocol: string(mcp.APIProtocolAnthropicMessages)}).Usable(), "cross-family protocol")
}

func TestAIModelUsableNeverBorrowsTheDefaultUserCredential(t *testing.T) {
	st := newProtocolStore(t)
	t.Setenv("OPENAI_API_KEY", "")
	require.NoError(t, st.AIModel().Create("default", "rich", "Rich", "openai", true, "sk-default", ""))
	require.NoError(t, st.AIModel().Create("user-1", "poor", "Poor", "openai", true, "", ""))
	stored, err := st.AIModel().GetOwned("user-1", "poor")
	require.NoError(t, err)
	assert.False(t, stored.Usable(), "the default user's key must not make another user's row usable")
}

func TestFirstEnabledUsableDelegatesToUsable(t *testing.T) {
	st := newProtocolStore(t)
	t.Setenv("DEEPSEEK_API_KEY", "")
	require.NoError(t, st.AIModel().Create("user-1", "env-only", "Env", "deepseek", true, "", ""))
	require.NoError(t, st.AIModel().Create("user-1", "disabled", "Off", "openai", true, "sk-off", ""))
	require.NoError(t, st.AIModel().Update("user-1", "disabled", false, "", "", "", ""))

	// Without the env credential nothing is usable, and GetDefault's "default"
	// user fallback has nothing to offer either.
	_, err := st.AIModel().GetDefault("user-1")
	require.Error(t, err)

	// The env-var credential makes the row usable through the shared predicate.
	t.Setenv("DEEPSEEK_API_KEY", "sk-env")
	got, err := st.AIModel().GetDefault("user-1")
	require.NoError(t, err)
	assert.Equal(t, "env-only", got.ID)
}

func TestAIModelClientOptionsCarryProtocol(t *testing.T) {
	model := &AIModel{Provider: "openai", APIProtocol: string(mcp.APIProtocolOpenAIResponses)}
	cfg := &mcp.Config{}
	for _, opt := range model.ClientOptions() {
		opt(cfg)
	}
	assert.Equal(t, mcp.APIProtocolOpenAIResponses, cfg.Protocol)

	// Passthrough is literal: an empty stored value reaches the client empty
	// and is never replaced by a provider-based guess.
	cfg = &mcp.Config{}
	for _, opt := range (&AIModel{Provider: "openai"}).ClientOptions() {
		opt(cfg)
	}
	assert.Equal(t, mcp.APIProtocol(""), cfg.Protocol)
}
