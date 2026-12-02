package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/auth"
	"nofx/config"
	"nofx/kernel"
	"nofx/manager"
	"nofx/store"
)

func newModelCapabilityTestServer(t *testing.T) *Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	// config.Get() powers the transport-encryption branch of the model handler;
	// give the test process a valid secret so it initializes instead of nil.
	t.Setenv("JWT_SECRET", "model-capability-test-secret-0123456789abcdef")
	// Initialize the process-global config once before any concurrent handler
	// goroutine; config.Get() lazily initializes and is not concurrency-safe.
	_ = config.Get()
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

func createCapabilityModel(t *testing.T, s *Server, id, name, provider string, contextWindow, maxOutput int, enabled bool) {
	t.Helper()
	apiKey := "sk-test"
	require.NoError(t, s.store.AIModel().Create(apiTestUser, id, name, provider, enabled, apiKey, ""))
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", id).
		UpdateColumns(map[string]any{"context_window": contextWindow, "max_output_tokens": maxOutput}).Error)
}

func bindTraderToStrategy(t *testing.T, s *Server, traderID, strategyID, modelID string) {
	t.Helper()
	require.NoError(t, s.store.Trader().Create(&store.Trader{
		ID: traderID, UserID: apiTestUser, Name: traderID,
		AIModelID: modelID, ExchangeID: "exchange-item52", StrategyID: strategyID,
		InitialBalance: 100, ScanIntervalMinutes: 3,
	}))
}

func updateTraderModel(t *testing.T, s *Server, traderID, modelID string) {
	t.Helper()
	record, err := s.store.Trader().GetByID(traderID)
	require.NoError(t, err)
	record.AIModelID = modelID
	require.NoError(t, s.store.Trader().Update(record))
}

func createStrategyViaAPI(t *testing.T, s *Server, name string, cfg store.StrategyConfig) (string, []string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"name": name, "description": "", "config": cfg})
	require.NoError(t, err)
	w := callHandler(t, s.handleCreateStrategy, http.MethodPost, "/api/strategies", string(body), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var created struct {
		ID       string   `json:"id"`
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotEmpty(t, created.ID)
	return created.ID, created.Warnings
}

func updateStrategyViaAPI(t *testing.T, s *Server, strategyID string, cfg store.StrategyConfig) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"name": "bound", "description": "", "config": cfg})
	require.NoError(t, err)
	return callHandler(t, s.handleUpdateStrategy, http.MethodPut, "/api/strategies/"+strategyID, string(body),
		gin.Params{{Key: "id", Value: strategyID}})
}

func TestStrategyTokenWarningsNameModelsAndWindows(t *testing.T) {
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

func TestStrategyWarningsUseOnlyBoundModels(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	createCapabilityModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536, true)
	createCapabilityModel(t, s, "small", "Small 128K", "openai", 128_000, 65_536, true)
	createCapabilityModel(t, s, "unbound", "Unbound 128K", "grok", 128_000, 65_536, true)

	cfg := estimateScenarioConfig()
	strategyID, warnings := createStrategyViaAPI(t, s, "bound", cfg)
	require.Empty(t, warnings, "an unbound strategy must not warn")

	// Bind two traders: a 1M model keeps the strategy runnable while the other
	// trader is switched to the 128K model.
	bindTraderToStrategy(t, s, "trader-big", strategyID, "big")
	bindTraderToStrategy(t, s, "trader-small", strategyID, "big")
	w := updateStrategyViaAPI(t, s, strategyID, cfg)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var fitOneMillion struct {
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &fitOneMillion))
	require.Empty(t, fitOneMillion.Warnings, "352K fits the bound 1M model")

	// Re-binding the same trader to the 128K model warns only about that model;
	// the enabled-but-unbound 128K grok model is not named.
	updateTraderModel(t, s, "trader-small", "small")
	w = updateStrategyViaAPI(t, s, strategyID, cfg)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var rebound struct {
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rebound))
	require.Len(t, rebound.Warnings, 1)
	require.Contains(t, rebound.Warnings[0], "Small 128K")
	require.Contains(t, rebound.Warnings[0], "128000")
	require.NotContains(t, rebound.Warnings[0], "Big 1M")
	require.NotContains(t, rebound.Warnings[0], "Unbound 128K")
}

func TestCreateStrategyWithoutBindingsIsAllowedThenBound128KRejects(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	createCapabilityModel(t, s, "small", "Small 128K", "openai", 128_000, 65_536, true)

	cfg := estimateScenarioConfig()
	strategyID, warnings := createStrategyViaAPI(t, s, "blocked", cfg)
	require.Empty(t, warnings, "creating an unbound template must not warn or block")

	// Bind a trader to the 128K model: the same config now exceeds every bound
	// model and must be rejected without overwriting the stored config.
	bindTraderToStrategy(t, s, "trader-small", strategyID, "small")
	w := updateStrategyViaAPI(t, s, strategyID, oversizedConfigWithMoreBars())
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "STRATEGY_TOKEN_OVER_LIMIT")
	require.Contains(t, w.Body.String(), "Small 128K")
	require.Contains(t, w.Body.String(), "128000")

	stored, err := s.store.Strategy().Get(apiTestUser, strategyID)
	require.NoError(t, err)
	var got store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(stored.Config), &got))
	require.NotEqual(t, oversizedConfigWithMoreBars().Indicators.Klines.PrimaryCount, got.Indicators.Klines.PrimaryCount,
		"rejected config must not be stored")
}

func oversizedConfigWithMoreBars() store.StrategyConfig {
	cfg := estimateScenarioConfig()
	cfg.Indicators.Klines.PrimaryCount = 2000
	return cfg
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

func TestEstimateTokensWithAuthReturnsBoundModelLimits(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	createCapabilityModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536, true)
	createCapabilityModel(t, s, "small", "Small 128K", "openai", 128_000, 65_536, true)
	createCapabilityModel(t, s, "unbound", "Unbound 8K", "grok", 8_000, 4_000, true)

	cfg := estimateScenarioConfig()
	strategyID, _ := createStrategyViaAPI(t, s, "estimate-bound", cfg)
	bindTraderToStrategy(t, s, "trader-big", strategyID, "big")
	bindTraderToStrategy(t, s, "trader-small", strategyID, "small")

	oldSecret := auth.JWTSecret
	auth.SetJWTSecret("model-capability-test-secret")
	t.Cleanup(func() { auth.JWTSecret = oldSecret })
	token, err := auth.GenerateJWT(apiTestUser, "test@example.com")
	require.NoError(t, err)

	body, err := json.Marshal(map[string]any{"config": cfg, "strategy_id": strategyID})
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
	require.Len(t, estimate.ModelLimits, 2, "only bound models participate")
	names := []string{estimate.ModelLimits[0].Name, estimate.ModelLimits[1].Name}
	require.Contains(t, names, "Big 1M")
	require.Contains(t, names, "Small 128K")
	require.NotContains(t, names, "Unbound 8K")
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
	createCapabilityModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536, true)
	createCapabilityModel(t, s, "small", "Small 128K", "openai", 128_000, 65_536, true)

	cfg := estimateScenarioConfig()
	strategyID, warnings := createStrategyViaAPI(t, s, "widening", cfg)
	require.Empty(t, warnings)
	bindTraderToStrategy(t, s, "trader-big", strategyID, "big")
	bindTraderToStrategy(t, s, "trader-small", strategyID, "small")

	w := updateStrategyViaAPI(t, s, strategyID, cfg)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated struct {
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	require.Len(t, updated.Warnings, 1)
	require.Contains(t, updated.Warnings[0], "Small 128K")
	require.Contains(t, updated.Warnings[0], "128000")

	contextWindow := 1_000_000
	maxOutput := 65_536
	require.NoError(t, s.store.AIModel().UpdateWithNameAndCapability(
		apiTestUser, "small", "", true, "", "", "", "",
		store.ModelCapabilityUpdate{ContextWindow: &contextWindow, MaxOutputTokens: &maxOutput},
	))
	widened, err := s.store.AIModel().Get(apiTestUser, "small")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, widened.ContextWindow, "test setup: model must be widened")

	w = updateStrategyViaAPI(t, s, strategyID, cfg)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var afterWidening struct {
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &afterWidening))
	require.Empty(t, afterWidening.Warnings, "warning must disappear after the model is widened to 1M")
}

func TestConcurrentModelUpdatesNeverPersistInvalidPair(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "default_deepseek", true, "sk-test", "", "m", "low"))

	fullContext := 1_000_000
	fullMax := 900_000
	contextOnly := 100_000
	const rounds = 40
	var wg sync.WaitGroup
	var statusMu sync.Mutex
	statuses := map[int]int{}
	record := func(w *httptest.ResponseRecorder) {
		statusMu.Lock()
		statuses[w.Code]++
		statusMu.Unlock()
	}
	start := make(chan struct{})
	for i := 0; i < rounds; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
				modelPayload("default_deepseek", &fullContext, &fullMax), nil)
			record(w)
		}()
		go func() {
			defer wg.Done()
			<-start
			w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
				modelPayload("default_deepseek", &contextOnly, nil), nil)
			record(w)
		}()
	}
	close(start)
	wg.Wait()

	statusMu.Lock()
	defer statusMu.Unlock()
	require.NotContains(t, statuses, http.StatusInternalServerError,
		"concurrent capability conflict must be 400/409, never 500: %v", statuses)
	for code := range statuses {
		require.Contains(t, []int{http.StatusOK, http.StatusBadRequest, http.StatusConflict}, code,
			"unexpected status in concurrent PUT: %v", statuses)
	}
	require.NotEmpty(t, statuses[http.StatusOK], "at least one concurrent write must succeed")
	t.Logf("concurrent model PUT statuses: %v", statuses)

	stored, err := s.store.AIModel().Get(apiTestUser, "default_deepseek")
	require.NoError(t, err)
	require.Greater(t, stored.ContextWindow, 0)
	require.Greater(t, stored.MaxOutputTokens, 0)
	require.LessOrEqual(t, stored.MaxOutputTokens, stored.ContextWindow,
		"concurrent PUTs must not persist max_output > context (%d/%d)",
		stored.MaxOutputTokens, stored.ContextWindow)
}

func TestStrategySaveWarnsWhenOutputBudgetIsCapped(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	createCapabilityModel(t, s, "small", "Small 8K", "deepseek", 1_000_000, 8_000, true)
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "small").
		UpdateColumn("reasoning_effort", store.ReasoningEffortHigh).Error)

	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.PrimaryCount = 20
	strategyID, warnings := createStrategyViaAPI(t, s, "cap-warning", cfg)
	require.Empty(t, warnings)
	bindTraderToStrategy(t, s, "trader-small", strategyID, "small")

	w := updateStrategyViaAPI(t, s, strategyID, cfg)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated struct {
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	require.Len(t, updated.Warnings, 1)
	require.Contains(t, updated.Warnings[0], "Small 8K")
	require.Contains(t, updated.Warnings[0], "16000")
	require.Contains(t, updated.Warnings[0], "8000")

	// The start gate uses the same effective budget and must not block.
	strategy, err := s.store.Strategy().Get(apiTestUser, strategyID)
	require.NoError(t, err)
	model, err := s.store.AIModel().Get(apiTestUser, "small")
	require.NoError(t, err)
	gate := kernel.CheckStrategyTokenGate(&store.TraderFullConfig{Strategy: strategy, AIModel: model})
	require.False(t, gate.Blocked)
	require.Equal(t, 8_000, gate.OutputBudget)
	require.True(t, gate.OutputCapped)
}

func TestUpdateModelConfigsContextOnlyPreservesMaxOutput(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "default_deepseek", true, "sk-test", "https://relay.example/v1", "relay", "low"))
	contextWindow := 128_000
	maxOutput := 32_000
	require.Equal(t, http.StatusOK, callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("deepseek", &contextWindow, &maxOutput), nil).Code)

	widerContext := 200_000
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("deepseek", &widerContext, nil), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	stored, err := s.store.AIModel().Get(apiTestUser, "default_deepseek")
	require.NoError(t, err)
	require.Equal(t, 200_000, stored.ContextWindow)
	require.Equal(t, 32_000, stored.MaxOutputTokens, "omitted max_output must be preserved")
}

func TestDisabledBoundModelsAreExcludedAndAllDisabledDoesNotBlock(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	createCapabilityModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536, true)
	createCapabilityModel(t, s, "small", "Small 128K", "openai", 128_000, 65_536, true)
	cfg := estimateScenarioConfig()
	strategyID, warnings := createStrategyViaAPI(t, s, "disabled-bound", cfg)
	require.Empty(t, warnings)
	bindTraderToStrategy(t, s, "trader-small", strategyID, "small")

	// Enabled bound 128K: hard rejection because every bound model is too small.
	w := updateStrategyViaAPI(t, s, strategyID, cfg)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// Disable the only bound model: it must disappear from the warning set and
	// the save must fall back to the default without a hard rejection.
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "small", false, "", "", "", ""))
	w = updateStrategyViaAPI(t, s, strategyID, cfg)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var updated struct {
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &updated))
	require.Len(t, updated.Warnings, 1)
	require.Contains(t, updated.Warnings[0], "绑定模型均已禁用")
	require.NotContains(t, updated.Warnings[0], "Small 128K")
	require.NotContains(t, updated.Warnings[0], "128000")

	// Re-enable: the model is named again.
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "small", true, "", "", "", ""))
	w = updateStrategyViaAPI(t, s, strategyID, cfg)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "Small 128K")

	// With a disabled small model plus an enabled 1M model, the disabled model is
	// not named and the enabled 1M model fits.
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "small", false, "", "", "", ""))
	bindTraderToStrategy(t, s, "trader-big", strategyID, "big")
	w = updateStrategyViaAPI(t, s, strategyID, cfg)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var withBig struct {
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &withBig))
	require.Empty(t, withBig.Warnings, "disabled bound model must not be named; enabled 1M fits")

	// Deleting a bound model must not leave it in the bound set at all.
	require.NoError(t, s.store.AIModel().Delete(apiTestUser, "small"))
	bound, err := s.store.StrategyBoundModels(apiTestUser, strategyID)
	require.NoError(t, err)
	require.Equal(t, 1, bound.Total, "deleted model must not be counted as a binding")
	require.Len(t, bound.Enabled, 1)
	require.Equal(t, "big", bound.Enabled[0].ID)
	w = updateStrategyViaAPI(t, s, strategyID, cfg)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "Small 128K", "deleted model must not be named again")
}

func TestEstimateTokensAllDisabledBoundNotice(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	createCapabilityModel(t, s, "small", "Small 128K", "openai", 128_000, 65_536, true)
	cfg := estimateScenarioConfig()
	strategyID, _ := createStrategyViaAPI(t, s, "estimate-disabled", cfg)
	bindTraderToStrategy(t, s, "trader-small", strategyID, "small")
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "small", false, "", "", "", ""))

	oldSecret := auth.JWTSecret
	auth.SetJWTSecret("model-capability-test-secret")
	t.Cleanup(func() { auth.JWTSecret = oldSecret })
	token, err := auth.GenerateJWT(apiTestUser, "test@example.com")
	require.NoError(t, err)
	body, err := json.Marshal(map[string]any{"config": cfg, "strategy_id": strategyID})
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
	require.Empty(t, estimate.ModelLimits, "disabled bound models must not be returned")
	require.Len(t, estimate.Notices, 1)
	require.Contains(t, estimate.Notices[0], "绑定模型均已禁用")
}

func TestStartGateRenderedEstimateCloses370KGapAndAllows400K(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	cfg := estimateScenarioConfig()
	estimate := cfg.EstimateTokens()
	prompt := kernel.EstimateStrategyPromptTokens(&cfg)
	require.True(t, prompt.Rendered)
	require.Greater(t, prompt.InputTokens, estimate.Total)
	// The real 370K case: the raw config estimate + output fit, but the rendered
	// prompt did not. The rendered gate must reject it.
	require.LessOrEqual(t, estimate.Total+10_000, 370_000)
	require.Greater(t, prompt.InputTokens+10_000, 370_000)
	// The rendered prompt fits 400K/420K, so the new basis must allow them.
	require.LessOrEqual(t, prompt.InputTokens+10_000, 400_000)

	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	gate := func(window int) kernel.StrategyTokenGateResult {
		return kernel.CheckStrategyTokenGate(&store.TraderFullConfig{
			Strategy: &store.Strategy{Config: string(raw)},
			AIModel: &store.AIModel{
				Name: "Window", Provider: "deepseek", Enabled: true, ContextWindow: window,
				MaxOutputTokens: 65_536, ReasoningEffort: "low",
			},
		})
	}
	gate370 := gate(370_000)
	t.Logf("370K gate=%+v config=%d rendered=%d", gate370, estimate.Total, prompt.InputTokens)
	require.True(t, gate370.Blocked, "370K window must be blocked by the rendered estimate")
	require.Contains(t, gate370.Reason, "策略渲染 prompt 估算")
	require.NotContains(t, gate370.Reason, "120%")
	require.Equal(t, prompt.InputTokens, gate370.PromptEstimate)

	require.False(t, gate(1_000_000).Blocked, "1M/352K must remain allowed")
	require.False(t, gate(420_000).Blocked, "420K must be allowed when the rendered prompt fits")
	require.False(t, gate(400_000).Blocked, "400K must be allowed when the rendered prompt fits")
	require.True(t, gate(128_000).Blocked, "128K/352K must be blocked")

	// 128K/485K remains blocked.
	cfg485 := estimateScenarioConfig()
	cfg485.Indicators.Klines.PrimaryCount = 2000
	raw485, err := json.Marshal(cfg485)
	require.NoError(t, err)
	gate128 := kernel.CheckStrategyTokenGate(&store.TraderFullConfig{
		Strategy: &store.Strategy{Config: string(raw485)},
		AIModel: &store.AIModel{
			Name: "128K", Provider: "deepseek", Enabled: true, ContextWindow: 128_000,
			MaxOutputTokens: 65_536, ReasoningEffort: "low",
		},
	})
	require.True(t, gate128.Blocked)
}
