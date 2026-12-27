package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader/gate/gatefake"
)

// hotReloadGate is the fake the current hot-reload test runs against. Tests
// are sequential, so one package-level reference is enough.
var hotReloadGate *gatefake.Server

func newHotReloadEnv(t *testing.T) *Server {
	t.Helper()
	s := newModelCapabilityTestServer(t)
	// The hot-reload suites start flagged-running traders, and a start now has
	// to prove the real account before it can run. Point the adapter at a
	// controlled Gate and register the fixture key.
	fake := gatefake.New()
	t.Cleanup(fake.Close)
	hotReloadGate = fake
	t.Setenv("GATE_API_BASE_PATH", fake.URL)
	t.Setenv("GATE_WS_URL", fake.WSURL)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())
	fake.SetAccount("k", 58000903)
	fake.SetAccount("k2", 58000904)
	require.NoError(t, s.store.GormDB().Create(&store.Exchange{
		ID: "exchange-hot", UserID: apiTestUser, Name: "Gate fake", Type: "cex",
		ExchangeType: "gate", Enabled: true, APIKey: "k", SecretKey: "s",
	}).Error)
	require.NoError(t, s.store.GormDB().Create(&store.Exchange{
		ID: "exchange-hot-2", UserID: apiTestUser, Name: "Gate fake 2", Type: "cex",
		ExchangeType: "gate", Enabled: true, APIKey: "k2", SecretKey: "s2",
	}).Error)

	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.PrimaryCount = 20
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, s.store.Strategy().Create(&store.Strategy{
		ID: "strategy-hot", UserID: apiTestUser, Name: "hot", Config: string(raw),
	}))
	return s
}

func createHotModel(t *testing.T, s *Server, id, name, provider string, contextWindow, maxOutput int) {
	t.Helper()
	require.NoError(t, s.store.AIModel().Create(apiTestUser, id, name, provider, true, "sk-test", ""))
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", id).
		UpdateColumns(map[string]any{"context_window": contextWindow, "max_output_tokens": maxOutput}).Error)
}

func createHotTrader(t *testing.T, s *Server, traderID, modelID string, exchangeID ...string) {
	t.Helper()
	exID := "exchange-hot"
	if len(exchangeID) > 0 {
		exID = exchangeID[0]
	}
	require.NoError(t, s.store.Trader().Create(&store.Trader{
		ID: traderID, UserID: apiTestUser, Name: traderID, AIModelID: modelID,
		ExchangeID: exID, StrategyID: "strategy-hot",
		InitialBalance: 100, ScanIntervalMinutes: 3, IsRunning: false,
	}))
}

func loadHotTraders(t *testing.T, s *Server) {
	t.Helper()
	require.NoError(t, s.traderManager.LoadUserTradersFromStore(s.store, apiTestUser))
}

// adoptHotTrader pins the strategy's current version and opens a batch, the
// way an explicit start does. A flagged-running fixture needs it because a
// restore continues the adopted snapshot and never the latest saved config.
func adoptHotTrader(t *testing.T, s *Server, traderID string) {
	t.Helper()
	row, err := s.store.Trader().GetByID(traderID)
	require.NoError(t, err)
	snapshot, err := s.store.Strategy().Adopt(apiTestUser, row.StrategyID)
	require.NoError(t, err)
	require.NoError(t, s.store.Trader().MarkStartedAdopted(apiTestUser, traderID,
		store.RunStrategyRef{ID: row.StrategyID, Version: snapshot.Version}))
}

func modelCapabilityOf(t *testing.T, s *Server, traderID string) (int, int, int) {
	t.Helper()
	instance, err := s.traderManager.GetTrader(traderID)
	require.NoError(t, err)
	return instance.ModelCapability()
}

func TestModelUpdateHotReloadsTradersByStableID(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "a_deepseek", "A", "deepseek", 1_000_000, 65_536)
	createHotModel(t, s, "b_deepseek", "B", "deepseek", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-a", "a_deepseek")
	createHotTrader(t, s, "trader-b", "b_deepseek")
	loadHotTraders(t, s)

	beforeA, err := s.traderManager.GetTrader("trader-a")
	require.NoError(t, err)
	beforeB, err := s.traderManager.GetTrader("trader-b")
	require.NoError(t, err)
	ctx, maxOut, _ := beforeA.ModelCapability()
	require.Equal(t, 1_000_000, ctx)
	require.Equal(t, 65_536, maxOut)

	contextWindow := 128_000
	maxOutput := 65_536
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("a_deepseek", &contextWindow, &maxOutput), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	afterA, err := s.traderManager.GetTrader("trader-a")
	require.NoError(t, err)
	require.Same(t, beforeA, afterA, "the running trader instance must be kept; only its AI client is hot-swapped")
	ctx, _, _ = afterA.ModelCapability()
	require.Equal(t, 128_000, ctx, "trader-a must use the updated 128K window")

	afterB, err := s.traderManager.GetTrader("trader-b")
	require.NoError(t, err)
	require.Same(t, beforeB, afterB, "an unrelated same-provider trader must not be rebuilt")
	ctx, _, _ = afterB.ModelCapability()
	require.Equal(t, 1_000_000, ctx)
}

func TestModelUpdateProviderKeyIsAmbiguousWithTwoSameProviderModels(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "a_deepseek", "A", "deepseek", 1_000_000, 65_536)
	createHotModel(t, s, "b_deepseek", "B", "deepseek", 1_000_000, 65_536)

	contextWindow := 128_000
	maxOutput := 65_536
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("deepseek", &contextWindow, &maxOutput), nil)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "AMBIGUOUS_MODEL_PROVIDER")

	for _, id := range []string{"a_deepseek", "b_deepseek"} {
		stored, err := s.store.AIModel().Get(apiTestUser, id)
		require.NoError(t, err)
		require.Equal(t, 1_000_000, stored.ContextWindow)
	}
}

func TestModelUpdateProviderKeyStillWorksWhenUnique(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "default_qwen", "Qwen", "qwen", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-qwen", "default_qwen")
	loadHotTraders(t, s)

	contextWindow := 128_000
	maxOutput := 65_536
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("qwen", &contextWindow, &maxOutput), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	stored, err := s.store.AIModel().Get(apiTestUser, "default_qwen")
	require.NoError(t, err)
	require.Equal(t, 128_000, stored.ContextWindow)
}

func TestModelUpdateHotReloadKeepsOtherProvidersUntouched(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "a_deepseek", "A", "deepseek", 1_000_000, 65_536)
	createHotModel(t, s, "b_qwen", "B", "qwen", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-a", "a_deepseek")
	createHotTrader(t, s, "trader-b", "b_qwen")
	loadHotTraders(t, s)

	beforeA, err := s.traderManager.GetTrader("trader-a")
	require.NoError(t, err)
	beforeB, err := s.traderManager.GetTrader("trader-b")
	require.NoError(t, err)

	contextWindow := 128_000
	maxOutput := 65_536
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("b_qwen", &contextWindow, &maxOutput), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	afterA, err := s.traderManager.GetTrader("trader-a")
	require.NoError(t, err)
	require.Same(t, beforeA, afterA, "trader-a does not use the updated model")
	afterB, err := s.traderManager.GetTrader("trader-b")
	require.NoError(t, err)
	require.Same(t, beforeB, afterB)
	ctx, _, _ := afterB.ModelCapability()
	require.Equal(t, 128_000, ctx)
}
func TestModelUpdateProviderKeyIsCaseInsensitive(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "a_deepseek", "A", "deepseek", 1_000_000, 65_536)
	contextWindow := 128_000
	maxOutput := 65_536
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayload("DeepSeek", &contextWindow, &maxOutput), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	models, err := s.store.AIModel().List(apiTestUser)
	require.NoError(t, err)
	require.Len(t, models, 1, "case-insensitive provider fallback must not create a duplicate")
	require.Equal(t, 128_000, models[0].ContextWindow)
}

func TestDisablingModelRemovesBoundTraderFromMemory(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "a_deepseek", "A", "deepseek", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-a", "a_deepseek")
	loadHotTraders(t, s)
	_, err := s.traderManager.GetTrader("trader-a")
	require.NoError(t, err)

	body := `{"models":{"a_deepseek":{"enabled":false,"api_key":"","custom_api_url":"","custom_model_name":"","reasoning_effort":"low"}}}`
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models", body, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	_, err = s.traderManager.GetTrader("trader-a")
	require.Error(t, err, "a trader bound to a disabled model must leave memory")
}

func TestDisableModelPersistsStoppedAndReenableLoadsStopped(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "a_deepseek", "A", "deepseek", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-a", "a_deepseek")
	loadHotTraders(t, s)
	adoptHotTrader(t, s, "trader-a")

	// Disable the bound model: the trader leaves memory and the DB must stop it.
	disableBody := `{"models":{"a_deepseek":{"enabled":false,"api_key":"","custom_api_url":"","custom_model_name":"","reasoning_effort":"low"}}}`
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models", disableBody, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, err := s.traderManager.GetTrader("trader-a")
	require.Error(t, err, "disabled model must remove the trader from memory")

	stored, err := s.store.Trader().GetByID("trader-a")
	require.NoError(t, err)
	require.False(t, stored.IsRunning, "disable must persist is_running=false")
	require.NotNil(t, stored.LastStoppedAt)
	require.Contains(t, stored.LastStopReason, store.TraderStopReasonModelDisabled)

	// The trader list must fall back to the persisted row when the trader is no
	// longer in memory; it must not keep showing a stale "running".
	listW := callHandler(t, s.handleTraderList, http.MethodGet, "/api/traders", "", nil)
	require.Equal(t, http.StatusOK, listW.Code, listW.Body.String())
	var list []map[string]interface{}
	require.NoError(t, json.Unmarshal(listW.Body.Bytes(), &list))
	found := false
	for _, item := range list {
		if item["trader_id"] == "trader-a" {
			found = true
			require.Equal(t, false, item["is_running"], "list must match the persisted stopped state")
			require.Contains(t, item["last_stop_reason"], store.TraderStopReasonModelDisabled,
				"list must expose why the trader stopped (B4 P3-1)")
		}
	}
	require.True(t, found, "disabled trader must remain listed from the DB")

	// Re-enable: the trader is loaded back in stopped state, not auto-started.
	enableBody := `{"models":{"a_deepseek":{"enabled":true,"api_key":"","custom_api_url":"","custom_model_name":"","reasoning_effort":"low"}}}`
	w = callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models", enableBody, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	instance, err := s.traderManager.GetTrader("trader-a")
	require.NoError(t, err, "re-enable must load the bound trader back into memory")
	require.False(t, instance.GetStatus()["is_running"].(bool) == true, "re-enable must not auto-start")
	stored, err = s.store.Trader().GetByID("trader-a")
	require.NoError(t, err)
	require.False(t, stored.IsRunning, "re-enabled trader stays stopped until manually started")
}

func TestManagerAutoStartTokenGateBlocksBlockedConfig(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "small", "Small 14K", "openai", 14_000, 12_000)
	largeBindingStrategy(t, s, "strategy-auto-blocked", "blocked", 2, 3)
	createHotTrader(t, s, "trader-auto", "small")
	record, err := s.store.Trader().GetByID("trader-auto")
	require.NoError(t, err)
	record.StrategyID = "strategy-auto-blocked"
	record.IsRunning = true
	require.NoError(t, s.store.Trader().Update(record))
	adoptHotTrader(t, s, "trader-auto")

	require.NoError(t, s.traderManager.LoadUserTradersFromStore(s.store, apiTestUser))
	stored, err := s.store.Trader().GetByID("trader-auto")
	require.NoError(t, err)
	require.False(t, stored.IsRunning, "auto-start blocked by the token gate must persist is_running=false")
	require.Contains(t, stored.LastStopReason, store.TraderStopReasonTokenGate)
}
