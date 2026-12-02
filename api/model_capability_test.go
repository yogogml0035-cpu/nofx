package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/auth"
	"nofx/manager"
	"nofx/store"
)

func newModelCapabilityTestServer(t *testing.T) *Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	// config.Get() powers the transport-encryption branch of the model handler;
	// give the test process a valid secret so it initializes instead of nil.
	t.Setenv("JWT_SECRET", "model-capability-test-secret-0123456789abcdef")
	st, err := store.New(filepath.Join(t.TempDir(), "models.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return &Server{
		router:        gin.New(),
		traderManager: manager.NewTraderManager(),
		store:         st,
	}
}

func modelPayload(modelID string, contextWindow, maxOutputTokens *int) string {
	body := map[string]any{
		"models": map[string]any{
			modelID: map[string]any{
				"enabled":           true,
				"api_key":           "",
				"custom_api_url":    "https://relay.example/v1",
				"custom_model_name": "relay-model",
				"reasoning_effort":  "low",
			},
		},
	}
	entry := body["models"].(map[string]any)[modelID].(map[string]any)
	if contextWindow != nil {
		entry["context_window"] = *contextWindow
	}
	if maxOutputTokens != nil {
		entry["max_output_tokens"] = *maxOutputTokens
	}
	raw, _ := json.Marshal(body)
	return string(raw)
}

func TestGetModelConfigsReturnsEffectiveCapabilityForLegacyRows(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "default_deepseek", true, "sk-test", "", "deepseek-chat", "low"))
	// Simulate a row created before the columns existed.
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).
		Where("id = ?", "default_deepseek").
		UpdateColumns(map[string]any{"context_window": 0, "max_output_tokens": 0}).Error)

	w := callHandler(t, s.handleGetModelConfigs, http.MethodGet, "/api/models", "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var models []SafeModelConfig
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &models))
	require.Len(t, models, 1)
	require.Equal(t, store.DefaultContextWindow, models[0].ContextWindow)
	require.Equal(t, store.DefaultMaxOutputTokens, models[0].MaxOutputTokens)
}

func TestGetModelConfigsDefaultProvidersCarryDefaults(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	w := callHandler(t, s.handleGetModelConfigs, http.MethodGet, "/api/models", "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var models []SafeModelConfig
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &models))
	require.NotEmpty(t, models)
	for _, model := range models {
		require.Equal(t, store.DefaultContextWindow, model.ContextWindow, model.Provider)
		require.Equal(t, store.DefaultMaxOutputTokens, model.MaxOutputTokens, model.Provider)
	}
}

func TestUpdateModelConfigsPersistsCapability(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "default_deepseek", true, "sk-test", "https://relay.example/v1", "relay-model", "low"))

	contextWindow := 128_000
	maxOutput := 65_536
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("deepseek", &contextWindow, &maxOutput), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	stored, err := s.store.AIModel().Get(apiTestUser, "default_deepseek")
	require.NoError(t, err)
	require.Equal(t, 128_000, stored.ContextWindow)
	require.Equal(t, 65_536, stored.MaxOutputTokens)
}

func TestUpdateModelConfigsRejectsInvalidPairWithoutWriting(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "default_openai", true, "sk-test", "https://relay.example/v1", "relay-model", "low"))

	contextWindow := 128_000
	tooLarge := 128_001
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("openai", &contextWindow, &tooLarge), nil)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "INVALID_MODEL_CAPABILITY")

	stored, err := s.store.AIModel().Get(apiTestUser, "default_openai")
	require.NoError(t, err)
	require.Equal(t, store.DefaultContextWindow, stored.ContextWindow, "invalid payload must not be written")
	require.Equal(t, store.DefaultMaxOutputTokens, stored.MaxOutputTokens)
}

func TestUpdateModelConfigsPreservesCapabilityWhenFieldsOmitted(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "default_deepseek", true, "sk-test", "https://relay.example/v1", "relay-model", "low"))
	contextWindow := 128_000
	maxOutput := 32_000
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("deepseek", &contextWindow, &maxOutput), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Omitted capability fields keep the stored values; only the fields that
	// were actually sent (enabled/url/model/effort) are updated.
	w = callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("deepseek", nil, nil), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	stored, err := s.store.AIModel().Get(apiTestUser, "default_deepseek")
	require.NoError(t, err)
	require.Equal(t, 128_000, stored.ContextWindow)
	require.Equal(t, 32_000, stored.MaxOutputTokens)
}

func TestUpdateModelConfigsPartialUpdateValidatesAgainstStoredWindow(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "default_deepseek", true, "sk-test", "https://relay.example/v1", "relay-model", "low"))
	contextWindow := 128_000
	maxOutput := 32_000
	require.Equal(t, http.StatusOK, callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("deepseek", &contextWindow, &maxOutput), nil).Code)

	// Sending only a max output above the stored 128K window must fail.
	tooLarge := 200_000
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("deepseek", nil, &tooLarge), nil)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	stored, err := s.store.AIModel().Get(apiTestUser, "default_deepseek")
	require.NoError(t, err)
	require.Equal(t, 32_000, stored.MaxOutputTokens)
}

func estimateScenarioConfig() store.StrategyConfig {
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m", "1h"}
	cfg.Indicators.Klines.PrimaryTimeframe = "5m"
	// 2 coins x 3 timeframes x 1457 bars puts the config-level estimate in the
	// same ~352K range as the reported strategy.
	cfg.Indicators.Klines.PrimaryCount = 1457
	return cfg
}

func TestStrategyTokenWarningsNameOnlyEnabledModelsAndWindows(t *testing.T) {
	cfg := estimateScenarioConfig()
	estimate := cfg.EstimateTokens()
	require.Greater(t, estimate.Total, 300_000, "scenario estimate must be in the 352K range")
	require.Less(t, estimate.Total, 400_000, "scenario estimate must be in the 352K range")

	oneMillion := &store.AIModel{ID: "big", Name: "Big 1M", ContextWindow: 1_000_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"}
	small := &store.AIModel{ID: "small", Name: "Small 128K", ContextWindow: 128_000, MaxOutputTokens: 65_536, ReasoningEffort: "low"}

	withOneMillion := estimate.WithModelLimits([]*store.AIModel{oneMillion})
	require.Empty(t, strategyTokenWarnings(withOneMillion, "zh"), "352K must not warn on a 1M model")

	withBoth := estimate.WithModelLimits([]*store.AIModel{oneMillion, small})
	warnings := strategyTokenWarnings(withBoth, "zh")
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "Small 128K")
	require.Contains(t, warnings[0], "128000")
	require.NotContains(t, warnings[0], "Big 1M")
	require.NotContains(t, warnings[0], "openai")
	require.NotContains(t, warnings[0], "grok")
	require.NotContains(t, warnings[0], "qwen")
	require.NotContains(t, warnings[0], "kimi")
	require.NotContains(t, warnings[0], "claude")

	// Exact user-reported wording check: the warning names the model and window.
	exact := (store.TokenEstimate{Total: 352_469}).WithModelLimits([]*store.AIModel{small})
	exactWarning := strategyTokenWarnings(exact, "zh")
	require.Len(t, exactWarning, 1)
	require.Contains(t, exactWarning[0], "352469")
	require.Contains(t, exactWarning[0], "Small 128K")
	require.Contains(t, exactWarning[0], "128000")
}

func TestCreateStrategyTokenWarningsUseEnabledModelsOnly(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "big", "Big 1M", "deepseek", true, "sk-test", ""))
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "big").
		UpdateColumns(map[string]any{"context_window": 1_000_000, "max_output_tokens": 65_536}).Error)

	cfg := estimateScenarioConfig()
	body, err := json.Marshal(map[string]any{"name": "scenario", "description": "", "config": cfg})
	require.NoError(t, err)

	w := callHandler(t, s.handleCreateStrategy, http.MethodPost, "/api/strategies", string(body), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var created struct {
		ID       string   `json:"id"`
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotEmpty(t, created.ID)
	require.Empty(t, created.Warnings, "a 352K config must not warn for a 1M-only user")

	// A second enabled 128K model makes the same config warn and names it.
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "small", "Small 128K", "openai", true, "sk-test", ""))
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "small").
		UpdateColumns(map[string]any{"context_window": 128_000, "max_output_tokens": 65_536}).Error)

	body, err = json.Marshal(map[string]any{"name": "scenario-2", "description": "", "config": cfg})
	require.NoError(t, err)
	w = callHandler(t, s.handleCreateStrategy, http.MethodPost, "/api/strategies", string(body), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.Len(t, created.Warnings, 1)
	require.Contains(t, created.Warnings[0], "Small 128K")
	require.Contains(t, created.Warnings[0], "128000")
}

func TestCreateStrategyRejectsWhenAllEnabledModelsAreTooSmall(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "small", "Small 128K", "openai", true, "sk-test", ""))
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "small").
		UpdateColumns(map[string]any{"context_window": 128_000, "max_output_tokens": 65_536}).Error)

	cfg := estimateScenarioConfig()
	body, err := json.Marshal(map[string]any{"name": "blocked", "description": "", "config": cfg})
	require.NoError(t, err)
	w := callHandler(t, s.handleCreateStrategy, http.MethodPost, "/api/strategies", string(body), nil)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	strategies, err := s.store.Strategy().List(apiTestUser)
	require.NoError(t, err)
	for _, strategy := range strategies {
		require.NotEqual(t, "blocked", strategy.Name, "rejected config must not be stored")
	}
}

func TestEstimateTokensWithoutAuthUsesDefaultWindow(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	cfg := estimateScenarioConfig()
	body, err := json.Marshal(map[string]any{"config": cfg})
	require.NoError(t, err)

	w := callHandler(t, s.handleEstimateTokens, http.MethodPost, "/api/strategies/estimate-tokens", string(body), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var estimate store.TokenEstimate
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &estimate))
	require.Equal(t, store.DefaultContextWindow, estimate.DefaultContextLimit)
	require.Greater(t, estimate.DefaultOutputBudget, 0)
	require.Empty(t, estimate.ModelLimits)
}

func TestEstimateTokensWithAuthReturnsEnabledModelLimits(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "big", "Big 1M", "deepseek", true, "sk-test", ""))
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "small", "Small 128K", "openai", true, "sk-test", ""))
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "disabled", "Disabled 8K", "grok", false, "sk-test", ""))
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "big").
		UpdateColumns(map[string]any{"context_window": 1_000_000, "max_output_tokens": 65_536}).Error)
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "small").
		UpdateColumns(map[string]any{"context_window": 128_000, "max_output_tokens": 65_536}).Error)
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "disabled").
		UpdateColumns(map[string]any{"context_window": 8_000, "max_output_tokens": 4_000}).Error)

	oldSecret := auth.JWTSecret
	auth.SetJWTSecret("model-capability-test-secret")
	t.Cleanup(func() { auth.JWTSecret = oldSecret })
	token, err := auth.GenerateJWT(apiTestUser, "test@example.com")
	require.NoError(t, err)

	cfg := estimateScenarioConfig()
	body, err := json.Marshal(map[string]any{"config": cfg})
	require.NoError(t, err)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/strategies/estimate-tokens", strings.NewReader(string(body)))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("Authorization", "Bearer "+token)
	s.handleEstimateTokens(c)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var estimate store.TokenEstimate
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &estimate))
	require.Len(t, estimate.ModelLimits, 2, "only enabled models participate")
	names := []string{estimate.ModelLimits[0].Name, estimate.ModelLimits[1].Name}
	require.Contains(t, names, "Big 1M")
	require.Contains(t, names, "Small 128K")
	require.NotContains(t, names, "Disabled 8K")
	require.Equal(t, "danger", estimate.ModelLimits[0].Level, "the 128K model must be the worst entry")
}

// TestModelCapabilityErrorIsStructuredForUI documents the 400 shape the model
// editor relies on to show a clear message.
func TestModelCapabilityErrorIsStructuredForUI(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "default_deepseek", true, "sk-test", "", "m", "low"))
	contextWindow := 10_000
	maxOutput := 10_001
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("deepseek", &contextWindow, &maxOutput), nil)
	require.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "INVALID_MODEL_CAPABILITY", resp["code"])
	require.Contains(t, fmt.Sprint(resp["error"]), "max_output_tokens")
}

// User scenario: the same strategy warns while a bound model is 128K, then the
// warning disappears after that model is widened back to 1M.
func TestStrategyWarningDisappearsAfterWideningModelTo1M(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	// A 1M model makes the strategy runnable; the 128K model triggers the warning.
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "big", "Big 1M", "deepseek", true, "sk-test", ""))
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "small", "Small 128K", "openai", true, "sk-test", ""))
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "big").
		UpdateColumns(map[string]any{"context_window": 1_000_000, "max_output_tokens": 65_536}).Error)
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "small").
		UpdateColumns(map[string]any{"context_window": 128_000, "max_output_tokens": 65_536}).Error)

	cfg := estimateScenarioConfig()
	body, err := json.Marshal(map[string]any{"name": "widening", "description": "", "config": cfg})
	require.NoError(t, err)
	w := callHandler(t, s.handleCreateStrategy, http.MethodPost, "/api/strategies", string(body), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var created struct {
		ID       string   `json:"id"`
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.Len(t, created.Warnings, 1)
	require.Contains(t, created.Warnings[0], "Small 128K")
	require.Contains(t, created.Warnings[0], "128000")

	contextWindow := 1_000_000
	maxOutput := 65_536
	require.NoError(t, s.store.AIModel().UpdateWithNameAndCapability(
		apiTestUser, "small", "", true, "", "", "", "",
		store.ModelCapabilityUpdate{ContextWindow: &contextWindow, MaxOutputTokens: &maxOutput},
	))

	body, err = json.Marshal(map[string]any{"name": "widening", "description": "", "config": cfg})
	require.NoError(t, err)
	w = callHandler(t, s.handleUpdateStrategy, http.MethodPut, "/api/strategies/"+created.ID, string(body),
		gin.Params{{Key: "id", Value: created.ID}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated struct {
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	require.Empty(t, updated.Warnings, "warning must disappear after the model is widened to 1M")
}
