package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

// A5-15: the estimate endpoint uses the same provenance contract as the save
// gate; an observed-dominated basis must be labelled observed_runtime_prompt.
func TestEstimateEndpointLabelsObservedBasis(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "win400", "Win 400K", "deepseek", 400_000, 65_536)
	createStrategy352(t, s, "strategy-big")
	bindTraderToStrategy352(t, s, "trader-observed", "win400", "strategy-big")
	require.NoError(t, s.store.GormDB().Model(&store.Trader{}).Where("id = ?", "trader-observed").
		UpdateColumns(map[string]any{
			"last_prompt_input_tokens":  900_000,
			"last_prompt_output_budget": 10_000,
			"last_prompt_config_hash":   traderPromptConfigHash(t, s, "trader-observed"),
		}).Error)

	w := estimateTokensWithJWT(t, s, estimateScenarioConfig(), "strategy-big")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var estimate store.TokenEstimate
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &estimate))
	require.Equal(t, store.PromptBasisObservedRuntime, estimate.PromptBasis)
	require.Equal(t, 900_000, estimate.PromptTotal)
	require.Equal(t, 900_000, estimate.ObservedInputTokens)
}

// A5-02: the persisted runtime observation is bound to the configuration that
// produced it. A stopped trader whose strategy is shrunk to fit a smaller model
// must be able to save and start; the observation from the old, larger config
// may not be reused as the new config's lower bound. An unchanged config keeps
// using the observation (next test), so this is not a blanket removal.
func TestStoppedTraderCanSaveAndStartShrunkStrategy(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "win400", "Win 400K", "deepseek", 400_000, 65_536)
	createStrategy352(t, s, "strategy-big")
	bindTraderToStrategy352(t, s, "trader-stopped", "win400", "strategy-big")
	require.NoError(t, s.store.GormDB().Model(&store.Trader{}).Where("id = ?", "trader-stopped").
		UpdateColumns(map[string]any{
			"last_prompt_input_tokens":  900_000,
			"last_prompt_output_budget": 10_000,
			"last_prompt_config_hash":   traderPromptConfigHash(t, s, "trader-stopped"),
		}).Error)

	// Control: re-saving the unchanged config still uses the observed lower
	// bound and is rejected. The reason must call it an observed runtime input,
	// not a configuration-rendered estimate (A5-15).
	w := updateStrategyViaAPI(t, s, "strategy-big", estimateScenarioConfig())
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "STRATEGY_TOKEN_OVER_LIMIT")
	require.Contains(t, w.Body.String(), "最近真实运行时观测的 prompt 输入 900000")
	require.NotContains(t, w.Body.String(), "策略渲染 prompt 估算 900000")
	var rejection struct {
		TokenEstimate store.TokenEstimate `json:"token_estimate"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rejection))
	require.Equal(t, store.PromptBasisObservedRuntime, rejection.TokenEstimate.PromptBasis,
		"an observed-dominated basis must not be labelled as rendered")
	require.Equal(t, 900_000, rejection.TokenEstimate.ObservedInputTokens)
	require.Equal(t, 900_000, rejection.TokenEstimate.PromptTotal)

	// Shrink the strategy: the new configuration has a different fingerprint, so
	// the 900K observation from the old config must not block the save.
	small := estimateScenarioConfig()
	small.Indicators.Klines.PrimaryCount = 300
	w = updateStrategyViaAPI(t, s, "strategy-big", small)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "STRATEGY_TOKEN_OVER_LIMIT")

	// The start gate uses the saved (small) config; the stale persisted
	// observation must not block the start either.
	w = callHandler(t, s.handleStartTrader, http.MethodPost, "/api/traders/trader-stopped/start", "",
		gin.Params{{Key: "id", Value: "trader-stopped"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// A5-02: a running trader keeps the old strategy in memory until the new one is
// saved. The proposed (smaller) config must be gated on its own rendered shape,
// not on the observation produced by the in-memory large config.
func TestRunningTraderCanSaveShrunkStrategy(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "win400", "Win 400K", "deepseek", 400_000, 65_536)
	createStrategy352(t, s, "strategy-big")
	bindTraderToStrategy352(t, s, "trader-running", "win400", "strategy-big")
	hash := traderPromptConfigHash(t, s, "trader-running")

	loadHotTraders(t, s)
	instance, err := s.traderManager.GetTrader("trader-running")
	require.NoError(t, err)
	instance.SeedPromptBudget(900_000, 10_000, hash)
	require.Equal(t, 900_000, instance.LastPromptInputTokens())

	small := estimateScenarioConfig()
	small.Indicators.Klines.PrimaryCount = 300
	w := updateStrategyViaAPI(t, s, "strategy-big", small)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "STRATEGY_TOKEN_OVER_LIMIT")

	// The in-memory observation is untouched (the running cycle still uses the
	// old config) but no longer matches the saved configuration.
	require.Equal(t, 900_000, instance.LastPromptInputTokens())
}

// A5-02: a model/binding change also invalidates the observation. Rebinding the
// same strategy to a smaller model must not be blocked by the old model's
// observation.
func TestModelBindingChangeInvalidatesObservedPrompt(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "win400", "Win 400K", "deepseek", 400_000, 65_536)
	createStrategy352(t, s, "strategy-352")
	bindTraderToStrategy352(t, s, "trader-rebind", "win400", "strategy-352")
	hashForWin400 := traderPromptConfigHash(t, s, "trader-rebind")
	createHotModel(t, s, "win1m", "Win 1M", "deepseek", 1_000_000, 65_536)

	require.NoError(t, s.store.GormDB().Model(&store.Trader{}).Where("id = ?", "trader-rebind").
		UpdateColumns(map[string]any{
			"last_prompt_input_tokens":  995_000,
			"last_prompt_output_budget": 10_000,
			"last_prompt_config_hash":   hashForWin400,
		}).Error)

	// The observation belongs to the 400K model. Switching to the 1M row must
	// ignore it: 995K + 10K would overflow 1M if the stale value were reused,
	// while the rendered shape fits comfortably.
	require.NoError(t, s.store.Trader().Update(&store.Trader{
		ID: "trader-rebind", UserID: apiTestUser, Name: "trader-rebind",
		AIModelID: "win1m", ExchangeID: "exchange-hot", StrategyID: "strategy-352",
		InitialBalance: 100, ScanIntervalMinutes: 3,
	}))
	w := callHandler(t, s.handleStartTrader, http.MethodPost, "/api/traders/trader-rebind/start", "",
		gin.Params{{Key: "id", Value: "trader-rebind"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "token_over_limit")
}
