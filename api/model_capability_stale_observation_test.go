package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
	"nofx/trader"
)

func waitForLivePromptObservation(t *testing.T, instance *trader.AutoTrader) {
	t.Helper()
	require.Eventually(t, func() bool {
		inputTokens, hash := instance.LastPromptObservation()
		running, _ := instance.GetStatus()["is_running"].(bool)
		return running && inputTokens > 0 && hash == instance.PromptConfigFingerprint()
	}, 5*time.Second, 10*time.Millisecond,
		"running trader loop must publish its live prompt observation before seeding")
}

func smallBindingStrategy(t *testing.T, s *Server, id string, coins, timeframes, klineCount int) {
	t.Helper()
	cfg := store.GetDefaultStrategyConfig("zh")
	allCoins := []string{"BTCUSDT", "ETHUSDT", "SOLUSDT"}
	cfg.CoinSource.StaticCoins = allCoins[:coins]
	allTimeframes := []string{"5m", "15m", "1h", "4h"}
	cfg.Indicators.Klines.SelectedTimeframes = allTimeframes[:timeframes]
	cfg.Indicators.Klines.PrimaryTimeframe = "5m"
	cfg.Indicators.Klines.PrimaryCount = klineCount
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, s.store.Strategy().Create(&store.Strategy{
		ID: id, UserID: apiTestUser, Name: id, Config: string(raw),
	}))
}

func staleObservedHash(t *testing.T, s *Server, modelID string, klineCount int) string {
	t.Helper()
	cfg := estimateScenarioConfig()
	cfg.Indicators.Klines.PrimaryCount = klineCount
	model, err := s.store.AIModel().Get(apiTestUser, modelID)
	require.NoError(t, err)
	return kernel.PromptConfigFingerprintForModel(&cfg, model)
}

// F1: a stale in-memory observation (hash from the old, larger config) must not
// make the "already over budget before the change" shortcut skip the trader.
// The stale 995K makes the old 1M window look already-blocked, but the current
// compact 300-bar config renders ~6.1K (+10K output = ~16.1K), so shrinking to
// 14K is a new regression and must be rejected without writing or hot-reloading.
func TestModelShrinkIgnoresStaleMemoryObservation(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	smallBindingStrategy(t, s, "strategy-small", 2, 3, 300)
	createRunningLargeTrader(t, s, "trader-stale", "big", "strategy-small")

	instance, err := s.traderManager.GetTrader("trader-stale")
	require.NoError(t, err)
	waitForLivePromptObservation(t, instance)
	instance.SeedPromptBudget(995_000, 10_000, staleObservedHash(t, s, "big", 1457))

	contextWindow := 14_000
	maxOutput := 10_000
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &contextWindow, &maxOutput, false), nil)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS")
	var conflict struct {
		AffectedTraders []kernelImpact `json:"affected_traders"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &conflict))
	require.Len(t, conflict.AffectedTraders, 1)
	require.Equal(t, "trader-stale", conflict.AffectedTraders[0].TraderID)
	require.Less(t, conflict.AffectedTraders[0].InputTokens, 200_000,
		"the stale 995K observation must not be used as the input basis")

	model, err := s.store.AIModel().Get(apiTestUser, "big")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, model.ContextWindow, "rejected shrink must not be written")
	stored, err := s.store.Trader().GetByID("trader-stale")
	require.NoError(t, err)
	require.True(t, stored.IsRunning)
	ctx, _, _ := instance.ModelCapability()
	require.Equal(t, 1_000_000, ctx, "rejected shrink must not hot-reload a smaller client")
}

// F1 direction A: the same stale observation must not block a shrink that the
// current configuration actually fits (1M -> 800K with a 300-bar prompt).
func TestModelShrinkAllowsLegitShrinkWithStaleMemoryObservation(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	smallBindingStrategy(t, s, "strategy-small", 2, 3, 300)
	createRunningLargeTrader(t, s, "trader-legit", "big", "strategy-small")

	instance, err := s.traderManager.GetTrader("trader-legit")
	require.NoError(t, err)
	waitForLivePromptObservation(t, instance)
	instance.SeedPromptBudget(900_000, 10_000, staleObservedHash(t, s, "big", 1457))

	contextWindow := 800_000
	maxOutput := 65_536
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &contextWindow, &maxOutput, false), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	model, err := s.store.AIModel().Get(apiTestUser, "big")
	require.NoError(t, err)
	require.Equal(t, 800_000, model.ContextWindow)
	ctx, _, _ := instance.ModelCapability()
	require.Equal(t, 800_000, ctx, "legit shrink must hot-reload the client")
	stored, err := s.store.Trader().GetByID("trader-legit")
	require.NoError(t, err)
	require.True(t, stored.IsRunning)
}

// F1 control: an observation whose hash matches the current strategy + model
// remains a valid lower bound for the model-shrink gate.
func TestModelShrinkUsesMatchingMemoryObservation(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	smallBindingStrategy(t, s, "strategy-small", 2, 3, 300)
	createRunningLargeTrader(t, s, "trader-valid", "big", "strategy-small")

	instance, err := s.traderManager.GetTrader("trader-valid")
	require.NoError(t, err)
	waitForLivePromptObservation(t, instance)
	instance.SeedPromptBudget(900_000, 10_000, traderPromptConfigHash(t, s, "trader-valid"))

	contextWindow := 800_000
	maxOutput := 65_536
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &contextWindow, &maxOutput, false), nil)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	var conflict struct {
		AffectedTraders []kernelImpact `json:"affected_traders"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &conflict))
	require.Len(t, conflict.AffectedTraders, 1)
	require.GreaterOrEqual(t, conflict.AffectedTraders[0].InputTokens, 900_000,
		"a matching observation must still be used as the lower bound")
}

// F1: loading a trader must not seed a persisted observation from a different
// strategy/model configuration; a matching hash is still restored.
func TestLoadTraderDoesNotSeedStalePersistedObservation(t *testing.T) {
	t.Run("stale hash is ignored", func(t *testing.T) {
		s := newHotReloadEnv(t)
		createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
		smallBindingStrategy(t, s, "strategy-small", 2, 3, 300)
		bindTraderToStrategy352(t, s, "trader-seed-stale", "big", "strategy-small")
		require.NoError(t, s.store.GormDB().Model(&store.Trader{}).Where("id = ?", "trader-seed-stale").
			UpdateColumns(map[string]any{
				"last_prompt_input_tokens":  900_000,
				"last_prompt_output_budget": 10_000,
				"last_prompt_config_hash":   staleObservedHash(t, s, "big", 1457),
			}).Error)

		loadHotTraders(t, s)
		instance, err := s.traderManager.GetTrader("trader-seed-stale")
		require.NoError(t, err)
		require.Zero(t, instance.LastPromptInputTokens(), "stale persisted observation must not be seeded")
	})

	t.Run("matching hash is restored", func(t *testing.T) {
		s := newHotReloadEnv(t)
		createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
		smallBindingStrategy(t, s, "strategy-small", 2, 3, 300)
		bindTraderToStrategy352(t, s, "trader-seed-valid", "big", "strategy-small")
		require.NoError(t, s.store.GormDB().Model(&store.Trader{}).Where("id = ?", "trader-seed-valid").
			UpdateColumns(map[string]any{
				"last_prompt_input_tokens":  900_000,
				"last_prompt_output_budget": 10_000,
				"last_prompt_config_hash":   traderPromptConfigHash(t, s, "trader-seed-valid"),
			}).Error)

		loadHotTraders(t, s)
		instance, err := s.traderManager.GetTrader("trader-seed-valid")
		require.NoError(t, err)
		require.Equal(t, 900_000, instance.LastPromptInputTokens())
	})
}
