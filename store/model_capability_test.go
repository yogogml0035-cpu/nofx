package store

import (
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	if len(options) != 5 {
		t.Fatalf("client options = %d, want 5 (effort + context + max output + max context + protocol)", len(options))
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

func TestExceedsAllModelLimitsOnlyBlocksBoundModels(t *testing.T) {
	// A strategy template with no bound trader must never be blocked, even if a
	// default 1M reference would overflow.
	noBindings := (TokenEstimate{Total: 3_000_000}).WithModelLimits(nil)
	if noBindings.ExceedsAllModelLimits() {
		t.Fatal("an unbound strategy must not be blocked by the default reference")
	}

	oneMillion := &AIModel{ID: "m", Name: "1M", ContextWindow: 1_000_000, MaxOutputTokens: 65_536}
	if !(TokenEstimate{Total: 1_000_000}).WithModelLimits([]*AIModel{oneMillion}).ExceedsAllModelLimits() {
		t.Fatal("1M input + output budget must exceed a bound 1M model")
	}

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

func TestConcurrentCapabilityUpdatesNeverPersistInvalidPair(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "models.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.AIModel().UpdateWithName(apiUserForStoreTest(), "default_deepseek", "DeepSeek", true, "sk-test", "", "m", "low"))
	contextWindow := 1_000_000
	maxOutput := 65_536
	require.NoError(t, st.AIModel().UpdateWithNameAndCapability(
		apiUserForStoreTest(), "default_deepseek", "", true, "", "", "", "",
		ModelCapabilityUpdate{ContextWindow: &contextWindow, MaxOutputTokens: &maxOutput},
	))

	const rounds = 80
	var wg sync.WaitGroup
	start := make(chan struct{})
	var expectedRejections int32
	var failures int32
	for i := 0; i < rounds; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			var update ModelCapabilityUpdate
			if i%2 == 0 {
				ctx := 1_000_000
				max := 900_000
				update = ModelCapabilityUpdate{ContextWindow: &ctx, MaxOutputTokens: &max}
			} else {
				ctx := 100_000
				update = ModelCapabilityUpdate{ContextWindow: &ctx}
			}
			if err := st.AIModel().UpdateWithNameAndCapability(
				apiUserForStoreTest(), "default_deepseek", "", true, "", "", "", "", update,
			); err != nil {
				if errors.Is(err, ErrModelCapabilityConflict) || strings.Contains(err.Error(), "must not exceed") {
					// A context-only update can legitimately become invalid when the
					// concurrent full-pair request already raised max_output.
					atomic.AddInt32(&expectedRejections, 1)
				} else {
					atomic.AddInt32(&failures, 1)
					t.Logf("unexpected update error: %v", err)
				}
			}
		}(i)
	}
	close(start)
	wg.Wait()

	stored, err := st.AIModel().Get(apiUserForStoreTest(), "default_deepseek")
	require.NoError(t, err)
	require.Greater(t, stored.ContextWindow, 0)
	require.Greater(t, stored.MaxOutputTokens, 0)
	require.LessOrEqual(t, stored.MaxOutputTokens, stored.ContextWindow,
		"concurrent partial updates must not persist max_output > context (%d/%d)",
		stored.MaxOutputTokens, stored.ContextWindow)
	t.Logf("concurrent capability rounds=%d expected_rejections=%d other_failures=%d final=%d/%d",
		rounds, expectedRejections, failures, stored.ContextWindow, stored.MaxOutputTokens)
}

func TestBuildModelLimitsCapsOutputBudgetAtModelMax(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	models := []*AIModel{{ID: "small", Name: "8K out", ContextWindow: 1_000_000, MaxOutputTokens: 8_000, ReasoningEffort: "high"}}
	limits := BuildModelLimits(100, models)
	if len(limits) != 1 {
		t.Fatalf("limits = %d", len(limits))
	}
	limit := limits[0]
	if limit.DesiredOutputBudget != 16_000 || limit.OutputBudget != 8_000 || !limit.OutputCapped {
		t.Fatalf("output cap = %+v, want desired 16000 capped to 8000", limit)
	}
	if limit.ContextExceeded {
		t.Fatalf("small prompt must not be context-exceeded: %+v", limit)
	}
}

func TestBuildModelLimitsExactWindowIsWarningNotDanger(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	model := &AIModel{ID: "exact", Name: "exact", ContextWindow: 100_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"}
	// desired=10000, so total 90000 makes required exactly 100000.
	limits := BuildModelLimits(90_000, []*AIModel{model})
	if len(limits) != 1 {
		t.Fatalf("limits = %d", len(limits))
	}
	if limits[0].Level != "warning" || limits[0].ContextExceeded || limits[0].UsagePct != 100 {
		t.Fatalf("exact window = %+v, want warning/not-exceeded/100%%", limits[0])
	}
	exact := (TokenEstimate{Total: 75_000, PromptTotal: 90_000}).WithModelLimits([]*AIModel{model})
	if exact.GateBasis() != 90_000 {
		t.Fatalf("gate basis = %d, want 90000", exact.GateBasis())
	}
	if len(exact.ExceededModelLimits()) != 0 {
		t.Fatal("exact window must not be reported as exceeded")
	}
}

func TestStrategyTokenWarningsIncludeOutputCapWithoutBlocking(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	model := &AIModel{ID: "small", Name: "Small 8K", ContextWindow: 1_000_000, MaxOutputTokens: 8_000, ReasoningEffort: "high"}
	estimate := (TokenEstimate{Total: 10_000}).WithModelLimits([]*AIModel{model})
	if estimate.ExceedsAllModelLimits() {
		t.Fatal("output cap must not block a strategy that fits the context window")
	}
	warnings := estimate.StrategyTokenWarnings("zh")
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want one output-cap warning", warnings)
	}
	if !strings.Contains(warnings[0], "Small 8K") || !strings.Contains(warnings[0], "8000") || !strings.Contains(warnings[0], "16000") {
		t.Fatalf("warning must name the model, desired and effective budgets: %q", warnings[0])
	}
}

func TestStrategyTokenWarningsExactWindowIsNotAWarning(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	model := &AIModel{ID: "exact", Name: "Exact", ContextWindow: 100_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"}
	estimate := (TokenEstimate{Total: 75_000, PromptTotal: 90_000}).WithModelLimits([]*AIModel{model})
	if estimate.GateBasis() != 90_000 {
		t.Fatalf("gate basis = %d, want 90000", estimate.GateBasis())
	}
	if warnings := estimate.StrategyTokenWarnings("zh"); len(warnings) != 0 {
		t.Fatalf("exact-window config must not warn, got %v", warnings)
	}
	if estimate.ExceedsAllModelLimits() {
		t.Fatal("exact-window config must not be blocked")
	}
}

// B3-2: every language must show the actual rendered comparison, not a bare
// config total that looks like it fits the window.
func TestStrategyTokenRejectionMessageShowsRenderedBasisInAllLanguages(t *testing.T) {
	model := &AIModel{ID: "small", Name: "Small 128K", ContextWindow: 128_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"}
	estimate := (TokenEstimate{Total: 117_341, PromptTotal: 150_809}).WithModelLimits([]*AIModel{model})
	zh := estimate.StrategyTokenRejectionMessage("zh")
	require.Contains(t, zh, "策略渲染 prompt 估算 150809")
	require.Contains(t, zh, "输出预算 10000")
	require.Contains(t, zh, "所需 160809")
	require.Contains(t, zh, "窗口 128000")
	en := estimate.StrategyTokenRejectionMessage("en")
	require.Contains(t, en, "Rendered prompt estimate 150809")
	require.Contains(t, en, "output budget 10000")
	require.Contains(t, en, "required 160809")
	id := estimate.StrategyTokenRejectionMessage("id")
	require.Contains(t, id, "Estimasi prompt hasil render 150809")
	require.Contains(t, id, "anggaran output 10000")
	require.Contains(t, id, "diperlukan 160809")
}

// A5-18: the per-model over-window label must be localized for Indonesian too,
// not only the surrounding sentence.
func TestStrategyTokenWarningsIndonesianExceededLabel(t *testing.T) {
	small := &AIModel{ID: "small", Name: "Small 128K", ContextWindow: 128_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"}
	estimate := (TokenEstimate{Total: 117_341, PromptTotal: 150_809}).WithModelLimits([]*AIModel{small})
	warnings := estimate.StrategyTokenWarnings("id")
	require.NotEmpty(t, warnings)
	joined := strings.Join(warnings, "\n")
	require.Contains(t, joined, "Small 128K (jendela 128000")
	require.Contains(t, joined, "anggaran output")
	require.Contains(t, joined, "diperlukan")
	require.NotContains(t, joined, "(window 128000")
}

// A5-15: the shared basis helper owns the REST/Agent/UI provenance contract.
func TestApplyPromptBasisLabelsProvenance(t *testing.T) {
	var base TokenEstimate
	observed := base.ApplyPromptBasis(900_000, 900_000, true, false)
	require.Equal(t, PromptBasisObservedRuntime, observed.PromptBasis)
	require.Equal(t, 900_000, observed.PromptTotal)
	require.Equal(t, 900_000, observed.ObservedInputTokens)

	rendered := base.ApplyPromptBasis(150_000, 0, true, false)
	require.Equal(t, PromptBasisRenderedWithLiveContext, rendered.PromptBasis)
	require.Equal(t, 150_000, rendered.PromptTotal)
	require.Zero(t, rendered.ObservedInputTokens)

	upper := base.ApplyPromptBasis(932_813, 0, true, true)
	require.Equal(t, PromptBasisConservativeUpperBound, upper.PromptBasis)

	// An unrendered basis keeps whatever PromptTotal the caller already had.
	unchanged := base.ApplyPromptBasis(0, 0, false, false)
	require.Empty(t, unchanged.PromptBasis)
	require.Zero(t, unchanged.PromptTotal)
}

// A5-15: when the observed runtime input dominates, save-time rejection and
// warning text must say so and must not call the value a configuration render.
func TestObservedBasisMessagesDoNotCallItRendered(t *testing.T) {
	small := &AIModel{ID: "small", Name: "Small 128K", ContextWindow: 128_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"}
	observed := (TokenEstimate{Total: 75_001, PromptTotal: 900_000, ObservedInputTokens: 900_000}).WithModelLimits([]*AIModel{small})
	cases := []struct {
		lang      string
		wantText  string
		forbidden string
	}{
		{"zh", "最近真实运行时观测的 prompt 输入 900000", "策略渲染 prompt 估算"},
		{"en", "Last observed runtime prompt input 900000", "Rendered prompt estimate"},
		{"id", "Input prompt nyata terakhir yang diamati runtime 900000", "Estimasi prompt hasil render"},
	}
	for _, tc := range cases {
		t.Run(tc.lang, func(t *testing.T) {
			rejection := observed.StrategyTokenRejectionMessage(tc.lang)
			require.Contains(t, rejection, tc.wantText)
			require.NotContains(t, rejection, tc.forbidden)

			warnings := strings.Join(observed.StrategyTokenWarnings(tc.lang), "\n")
			require.Contains(t, warnings, tc.wantText)
			require.NotContains(t, warnings, tc.forbidden)
		})
	}

	// Control: a rendered-dominated basis keeps the rendered wording.
	rendered := (TokenEstimate{Total: 75_001, PromptTotal: 150_000}).WithModelLimits([]*AIModel{small})
	rejection := rendered.StrategyTokenRejectionMessage("en")
	require.Contains(t, rejection, "Rendered prompt estimate 150000")
	require.NotContains(t, rejection, "observed runtime")
}

// A4-06: output-cap and invalid-capability warnings must be localized in
// Indonesian, matching the zh/en branches.
func TestStrategyTokenWarningsIndonesian(t *testing.T) {
	cappedModel := &AIModel{ID: "small", Name: "Small 8K", ContextWindow: 1_000_000, MaxOutputTokens: 8_000, ReasoningEffort: "high"}
	capped := (TokenEstimate{Total: 10_000}).WithModelLimits([]*AIModel{cappedModel})
	warnings := capped.StrategyTokenWarnings("id")
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "Anggaran output")
	require.Contains(t, warnings[0], "Small 8K")

	invalidModel := &AIModel{ID: "bad", Name: "Bad", ContextWindow: 100_000, MaxOutputTokens: 200_000, ReasoningEffort: "low"}
	invalid := (TokenEstimate{Total: 10_000}).WithModelLimits([]*AIModel{invalidModel})
	warnings = invalid.StrategyTokenWarnings("id")
	require.NotEmpty(t, warnings)
	found := false
	for _, warning := range warnings {
		if strings.Contains(warning, "Konfigurasi output maksimum") {
			found = true
			require.Contains(t, warning, "Bad")
		}
	}
	require.True(t, found, "invalid-capability warning missing id translation: %v", warnings)
}
