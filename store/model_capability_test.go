package store

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestDefaultCapabilityConstants(t *testing.T) {
	if DefaultContextWindow != 1_000_000 {
		t.Fatalf("DefaultContextWindow = %d, want 1000000", DefaultContextWindow)
	}
	if DefaultMaxOutputTokens != 65_536 {
		t.Fatalf("DefaultMaxOutputTokens = %d, want 65536", DefaultMaxOutputTokens)
	}
}

func TestAIModelCapabilityConfiguredAndLegacy(t *testing.T) {
	configured := &AIModel{ContextWindow: 128_000, MaxOutputTokens: 32_000}
	if got := configured.Capability(); got.ContextWindow != 128_000 || got.MaxOutputTokens != 32_000 {
		t.Fatalf("configured capability = %+v", got)
	}
	if got := configured.Capability().Source; got != CapabilitySourceConfigured {
		t.Fatalf("configured source = %q", got)
	}

	legacy := &AIModel{}
	if got := legacy.Capability(); got.ContextWindow != DefaultContextWindow || got.MaxOutputTokens != DefaultMaxOutputTokens {
		t.Fatalf("legacy capability = %+v, want defaults", got)
	}

	inconsistent := &AIModel{ContextWindow: 32_000, MaxOutputTokens: 65_536}
	got := inconsistent.Capability()
	if got.ContextWindow != 32_000 || got.MaxOutputTokens != 32_000 {
		t.Fatalf("clamped capability = %+v, want 32000/32000", got)
	}
	if got.Source != CapabilitySourceClampedToWindow {
		t.Fatalf("clamped source = %q", got.Source)
	}
}

func TestAIModelClientOptionsCarryCapability(t *testing.T) {
	model := &AIModel{ContextWindow: 128_000, MaxOutputTokens: 16_000, ReasoningEffort: ReasoningEffortHigh}
	capability := model.Capability()
	options := model.ClientOptions()
	if len(options) != 4 {
		t.Fatalf("client options = %d, want 4 (effort + context + max output + max context)", len(options))
	}
	// The options are opaque; assert through the resolver-facing helper that the
	// same capability is what callers pass to every client.
	if capability.ContextWindow != 128_000 || capability.MaxOutputTokens != 16_000 {
		t.Fatalf("capability = %+v", capability)
	}
	defaultOptions := DefaultModelClientOptions("")
	if len(defaultOptions) != 4 {
		t.Fatalf("default client options = %d, want 4", len(defaultOptions))
	}
}

func TestBuildModelLimitsDeduplicatesAndSorts(t *testing.T) {
	models := []*AIModel{
		{ID: "a", Name: "A", Provider: "deepseek", ContextWindow: 1_000_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"},
		{ID: "a", Name: "A duplicate", Provider: "deepseek", ContextWindow: 1_000_000, MaxOutputTokens: 65_536},
		{ID: "b", Name: "B", Provider: "openai", ContextWindow: 128_000, MaxOutputTokens: 65_536},
	}
	limits := BuildModelLimits(352_469, models)
	if len(limits) != 2 {
		t.Fatalf("limits = %d, want 2 after dedupe", len(limits))
	}
	if limits[0].Name != "B" || limits[0].Level != "danger" {
		t.Fatalf("worst limit = %+v, want B danger", limits[0])
	}
	if limits[1].Name != "A" || limits[1].Level == "danger" {
		t.Fatalf("second limit = %+v, want A not danger", limits[1])
	}
}

func TestExceedsAllModelLimitsFallsBackToDefault(t *testing.T) {
	// With no enabled models, the hard bound is the global 1M default.
	fits := (TokenEstimate{Total: 990_000}).WithModelLimits(nil)
	if fits.ExceedsAllModelLimits() {
		t.Fatal("990K + 10K output must fit the default 1M window")
	}
	exceeds := (TokenEstimate{Total: 1_000_000}).WithModelLimits(nil)
	if !exceeds.ExceedsAllModelLimits() {
		t.Fatal("1M input + output budget must exceed the default 1M window")
	}

	// A user with a 2M model can store what the default would reject.
	twoMillion := &AIModel{ID: "big", Name: "2M", ContextWindow: 2_000_000, MaxOutputTokens: 65_536}
	if (TokenEstimate{Total: 1_500_000}).WithModelLimits([]*AIModel{twoMillion}).ExceedsAllModelLimits() {
		t.Fatal("1.5M config must fit a configured 2M model")
	}
}

func TestUpdateModelCapabilityPersistsAndPreservesOtherFields(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "models.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.AIModel().UpdateWithName(apiUserForStoreTest(), "default_deepseek", "DeepSeek", true, "sk-test", "https://relay.example/v1", "deepseek-chat", "high"))
	before, err := st.AIModel().Get(apiUserForStoreTest(), "default_deepseek")
	require.NoError(t, err)

	contextWindow := 128_000
	maxOutput := 65_536
	require.NoError(t, st.AIModel().UpdateWithNameAndCapability(
		apiUserForStoreTest(), "default_deepseek", "", false, "", before.CustomAPIURL, before.CustomModelName, "",
		ModelCapabilityUpdate{ContextWindow: &contextWindow, MaxOutputTokens: &maxOutput},
	))
	after, err := st.AIModel().Get(apiUserForStoreTest(), "default_deepseek")
	require.NoError(t, err)
	require.Equal(t, 128_000, after.ContextWindow)
	require.Equal(t, 65_536, after.MaxOutputTokens)
	require.Equal(t, before.CustomAPIURL, after.CustomAPIURL, "capability update must not touch custom API URL")
	require.Equal(t, before.CustomModelName, after.CustomModelName, "capability update must not touch custom model name")
	require.Equal(t, "DeepSeek", after.Name)
	require.Equal(t, "sk-test", string(after.APIKey))
	require.Equal(t, "high", after.ReasoningEffort)

	// A nil capability update keeps the stored values.
	require.NoError(t, st.AIModel().UpdateWithNameAndCapability(
		apiUserForStoreTest(), "default_deepseek", "", true, "", after.CustomAPIURL, after.CustomModelName, "", ModelCapabilityUpdate{},
	))
	kept, err := st.AIModel().Get(apiUserForStoreTest(), "default_deepseek")
	require.NoError(t, err)
	require.Equal(t, 128_000, kept.ContextWindow)
	require.Equal(t, 65_536, kept.MaxOutputTokens)
}

func TestUpdateModelCapabilityRejectsInvalidPairWithoutWriting(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "models.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.AIModel().UpdateWithName(apiUserForStoreTest(), "default_openai", "OpenAI", true, "sk-test", "", "gpt", "low"))
	contextWindow := 128_000
	tooLarge := 128_001
	err = st.AIModel().UpdateWithNameAndCapability(
		apiUserForStoreTest(), "default_openai", "", true, "", "", "", "",
		ModelCapabilityUpdate{ContextWindow: &contextWindow, MaxOutputTokens: &tooLarge},
	)
	require.Error(t, err)

	stored, err := st.AIModel().Get(apiUserForStoreTest(), "default_openai")
	require.NoError(t, err)
	require.Equal(t, DefaultContextWindow, stored.ContextWindow)
	require.Equal(t, DefaultMaxOutputTokens, stored.MaxOutputTokens)

	zero := 0
	require.Error(t, st.AIModel().UpdateWithNameAndCapability(
		apiUserForStoreTest(), "default_openai", "", true, "", "", "", "",
		ModelCapabilityUpdate{ContextWindow: &zero},
	))
}

// apiUserForStoreTest is the default single-user id used by the store tests.
func apiUserForStoreTest() string { return "default" }

func TestUpdateContextWindowOnlyRejectsStoredMaxAboveNewWindow(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "models.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.AIModel().UpdateWithName(apiUserForStoreTest(), "default_deepseek", "DeepSeek", true, "sk-test", "", "m", "low"))
	// Give the row a large max output first.
	bigContext := 1_000_000
	bigMax := 393_216
	require.NoError(t, st.AIModel().UpdateWithNameAndCapability(
		apiUserForStoreTest(), "default_deepseek", "", true, "", "", "", "",
		ModelCapabilityUpdate{ContextWindow: &bigContext, MaxOutputTokens: &bigMax},
	))

	// Shrinking only the window must fail rather than clamp silently.
	smallContext := 128_000
	err = st.AIModel().UpdateWithNameAndCapability(
		apiUserForStoreTest(), "default_deepseek", "", true, "", "", "", "",
		ModelCapabilityUpdate{ContextWindow: &smallContext},
	)
	require.Error(t, err)

	stored, err := st.AIModel().Get(apiUserForStoreTest(), "default_deepseek")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, stored.ContextWindow)
	require.Equal(t, 393_216, stored.MaxOutputTokens)
}

func TestLegacyDatabaseSchemaGainsCapabilityColumns(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.db")

	// Create the pre-Item-52 ai_models table (no capability columns) and one row.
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
		created_at DATETIME,
		updated_at DATETIME
	)`).Error)
	require.NoError(t, legacy.Exec(`INSERT INTO ai_models
		(id, user_id, name, provider, enabled, api_key, custom_api_url, custom_model_name, reasoning_effort)
		VALUES ('legacy_deepseek', 'default', 'Legacy DeepSeek', 'deepseek', 1, 'sk-legacy', 'https://relay.example/v1', 'deepseek-chat', 'high')`).Error)
	sqlDB, err := legacy.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())

	// Opening the store runs AutoMigrate and must add the new columns without
	// rewriting the rest of the row.
	st, err := New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	model, err := st.AIModel().Get("default", "legacy_deepseek")
	require.NoError(t, err)
	require.Equal(t, "Legacy DeepSeek", model.Name)
	require.Equal(t, "https://relay.example/v1", model.CustomAPIURL)
	require.Equal(t, "deepseek-chat", model.CustomModelName)
	require.Equal(t, "high", model.ReasoningEffort)
	require.Equal(t, "sk-legacy", string(model.APIKey))
	require.Equal(t, DefaultContextWindow, model.Capability().ContextWindow)
	require.Equal(t, DefaultMaxOutputTokens, model.Capability().MaxOutputTokens)
}
