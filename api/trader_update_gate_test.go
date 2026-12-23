package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
)

// waitTraderRunning waits for the manager's auto-start goroutine to publish the
// running state. GetStatus is race-free since statusMu also guards startTime.
func waitTraderRunning(t *testing.T, s *Server, traderID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		instance, err := s.traderManager.GetTrader(traderID)
		if err != nil {
			return false
		}
		running, _ := instance.GetStatus()["is_running"].(bool)
		return running
	}, 3*time.Second, 10*time.Millisecond, "trader %s must enter the running state", traderID)
}

func largeBindingStrategy(t *testing.T, s *Server, id, name string, coins, timeframes int) {
	t.Helper()
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{
		"BTCUSDT", "ETHUSDT", "SOLUSDT", "DOGEUSDT", "XRPUSDT", "BNBUSDT",
		"ADAUSDT", "LTCUSDT", "TRXUSDT", "DOTUSDT",
	}[:coins]
	allTimeframes := []string{"5m", "15m", "1h", "4h"}
	cfg.Indicators.Klines.SelectedTimeframes = allTimeframes[:timeframes]
	cfg.Indicators.Klines.PrimaryTimeframe = "5m"
	cfg.Indicators.Klines.PrimaryCount = 2000
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, s.store.Strategy().Create(&store.Strategy{
		ID: id, UserID: apiTestUser, Name: name, Config: string(raw),
	}))
}

func updateTraderBody(name, modelID, exchangeID, strategyID string) string {
	raw, _ := json.Marshal(map[string]any{
		"name": name, "ai_model_id": modelID, "exchange_id": exchangeID,
		"strategy_id": strategyID, "scan_interval_minutes": 3,
	})
	return string(raw)
}

func TestUpdateTraderBindingBlockedKeepsOriginalState(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	createHotModel(t, s, "small", "Small 14K", "openai", 14_000, 12_000)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createHotTrader(t, s, "trader-gate", "big")
	require.NoError(t, s.store.Trader().UpdateStatus(apiTestUser, "trader-gate", true))
	loadHotTraders(t, s)
	waitTraderRunning(t, s, "trader-gate")
	before, err := s.traderManager.GetTrader("trader-gate")
	require.NoError(t, err)
	require.True(t, before.GetStatus()["is_running"].(bool), "test setup: trader must be running")

	w := callHandler(t, s.handleUpdateTrader, http.MethodPut, "/api/traders/trader-gate",
		updateTraderBody("gate", "small", "exchange-hot", "strategy-large"),
		gin.Params{{Key: "id", Value: "trader-gate"}})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "trader.update.token_over_limit")
	require.Contains(t, w.Body.String(), "Small 14K")
	require.Contains(t, w.Body.String(), `"token_gate"`, "blocked update must return the structured gate result")
	require.Contains(t, w.Body.String(), `"context_window":14000`)
	require.Contains(t, w.Body.String(), `"prompt_estimate":`)

	stored, err := s.store.Trader().GetByID("trader-gate")
	require.NoError(t, err)
	require.Equal(t, "big", stored.AIModelID, "blocked update must keep the original model binding")
	require.True(t, stored.IsRunning, "blocked update must keep the original running flag")

	after, err := s.traderManager.GetTrader("trader-gate")
	require.NoError(t, err)
	require.Same(t, before, after, "blocked update must not rebuild the runtime instance")
	require.True(t, after.GetStatus()["is_running"].(bool), "blocked update must not stop the running trader")
	ctx, _, _ := after.ModelCapability()
	require.Equal(t, 1_000_000, ctx, "trader must still use the original 1M client")
}

func TestUpdateTraderBindingGateCoversModelAndStrategyChanges(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	createHotModel(t, s, "mid", "Mid 18K", "deepseek", 18_000, 12_000)
	createHotModel(t, s, "small", "Small 14K", "openai", 14_000, 12_000)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	largeBindingStrategy(t, s, "strategy-huge", "huge", 10, 4)
	createHotTrader(t, s, "trader-a", "big")
	require.NoError(t, s.store.Trader().UpdateStatus(apiTestUser, "trader-a", false))

	cases := []struct {
		name      string
		baseModel string
		modelID   string
		strategy  string
		wantBlock bool
	}{
		{"only model", "big", "small", "strategy-large", true},
		{"only strategy", "mid", "mid", "strategy-huge", true},
		{"both", "big", "small", "strategy-huge", true},
		{"allowed small strategy on 1M", "big", "big", "strategy-hot", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record, err := s.store.Trader().GetByID("trader-a")
			require.NoError(t, err)
			record.AIModelID = tc.baseModel
			record.StrategyID = "strategy-hot"
			require.NoError(t, s.store.Trader().Update(record))

			w := callHandler(t, s.handleUpdateTrader, http.MethodPut, "/api/traders/trader-a",
				updateTraderBody("a", tc.modelID, "exchange-hot", tc.strategy),
				gin.Params{{Key: "id", Value: "trader-a"}})
			if tc.wantBlock {
				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				require.Contains(t, w.Body.String(), "trader.update.token_over_limit")
				stored, err := s.store.Trader().GetByID("trader-a")
				require.NoError(t, err)
				require.Equal(t, tc.baseModel, stored.AIModelID)
				require.Equal(t, "strategy-hot", stored.StrategyID)
				return
			}
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			stored, err := s.store.Trader().GetByID("trader-a")
			require.NoError(t, err)
			require.Equal(t, tc.modelID, stored.AIModelID)
			require.Equal(t, tc.strategy, stored.StrategyID)
		})
	}
}

func TestUpdateTraderRunningAllowedBindingRestartsWithNewModel(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	createHotModel(t, s, "big2", "Big2 1M", "qwen", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-run-ok", "big")
	require.NoError(t, s.store.Trader().UpdateStatus(apiTestUser, "trader-run-ok", true))
	loadHotTraders(t, s)
	waitTraderRunning(t, s, "trader-run-ok")
	before, err := s.traderManager.GetTrader("trader-run-ok")
	require.NoError(t, err)
	// The DB flag is the running precondition; load auto-starts the instance.
	storedBefore, err := s.store.Trader().GetByID("trader-run-ok")
	require.NoError(t, err)
	require.True(t, storedBefore.IsRunning)
	require.True(t, before.GetStatus()["is_running"].(bool), "test setup: trader must be running")

	w := callHandler(t, s.handleUpdateTrader, http.MethodPut, "/api/traders/trader-run-ok",
		updateTraderBody("run-ok", "big2", "exchange-hot", "strategy-hot"),
		gin.Params{{Key: "id", Value: "trader-run-ok"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	stored, err := s.store.Trader().GetByID("trader-run-ok")
	require.NoError(t, err)
	require.Equal(t, "big2", stored.AIModelID)
	require.True(t, stored.IsRunning, "a passing update must keep the running state")

	after, err := s.traderManager.GetTrader("trader-run-ok")
	require.NoError(t, err)
	waitTraderRunning(t, s, "trader-run-ok")
	require.NotSame(t, before, after, "a binding change reloads the trader with the new client")
	require.True(t, after.GetStatus()["is_running"].(bool), "a passing update must restart the trader")
	ctx, _, _ := after.ModelCapability()
	require.Equal(t, 1_000_000, ctx, "the restarted trader must use the new model client")
}

func TestStartTraderDisabledModelReturnsModelDisabledNotTokenGate(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "small", "Small 128K", "openai", 128_000, 65_536)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createHotTrader(t, s, "trader-disabled", "small")
	require.NoError(t, s.store.AIModel().Update(apiTestUser, "small", false, "", "", "", ""))

	w := callHandler(t, s.handleStartTrader, http.MethodPost, "/api/traders/trader-disabled/start", "",
		gin.Params{{Key: "id", Value: "trader-disabled"}})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "trader.start.model_disabled")
	require.NotContains(t, w.Body.String(), "trader.start.token_over_limit")
	require.Contains(t, w.Body.String(), "Small 128K")
}

func TestGateDoesNotTokenBlockDisabledModel(t *testing.T) {
	model := &store.AIModel{Name: "Disabled 128K", Provider: "openai", Enabled: false, ContextWindow: 128_000, MaxOutputTokens: 65_536}
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m", "1h"}
	cfg.Indicators.Klines.PrimaryCount = 2000
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	gate := kernel.CheckStrategyTokenGate(&store.TraderFullConfig{
		Strategy: &store.Strategy{Config: string(raw)},
		AIModel:  model,
	})
	require.False(t, gate.Blocked)
	require.NotEmpty(t, gate.Notices)
	require.Contains(t, gate.Notices[0], "模型已禁用")
}
