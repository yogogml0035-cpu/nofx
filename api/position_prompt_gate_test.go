package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/auth"
	"nofx/kernel"
	"nofx/store"
)

// traderPromptConfigHash computes the A5-02 observation fingerprint for the
// trader's current strategy and bound model.
func traderPromptConfigHash(t *testing.T, s *Server, traderID string) string {
	t.Helper()
	full, err := s.store.Trader().GetFullConfig(apiTestUser, traderID)
	require.NoError(t, err)
	require.NotNil(t, full.Strategy)
	var cfg store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(full.Strategy.Config), &cfg))
	return kernel.PromptConfigFingerprintForModel(&cfg, full.AIModel)
}

func insertOpenPosition(t *testing.T, s *Server, traderID, symbol string, index int) {
	t.Helper()
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, s.store.GormDB().Create(&store.TraderPosition{
		TraderID:        traderID,
		Symbol:          symbol,
		Side:            "LONG",
		Quantity:        0.05,
		EntryQuantity:   0.05,
		EntryPrice:      65000 + float64(index)*10,
		EntryTime:       now - 3_600_000,
		Status:          store.PositionStatusOpen,
		EntryTimeSource: "db_position",
		CreatedAt:       now,
		UpdatedAt:       now,
	}).Error)
}

func insertClosedOrder(t *testing.T, s *Server, traderID, symbol string, index int) {
	t.Helper()
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, s.store.GormDB().Create(&store.TraderPosition{
		TraderID:       traderID,
		Symbol:         symbol,
		Side:           "LONG",
		Quantity:       0.05,
		EntryQuantity:  0.05,
		EntryPrice:     64000 + float64(index),
		ExitPrice:      64500 + float64(index),
		EntryTime:      now - 7_200_000,
		ExitTime:       now - 3_600_000,
		Status:         store.PositionStatusClosed,
		RealizedPnL:    12.5,
		GrossPnL:       13.1,
		NetPnL:         12.5,
		EntryFee:       0.3,
		ExitFee:        0.3,
		Leverage:       5,
		ExitSource:     "model",
		OpenDecisionID: 1,
		PnLSource:      "exchange_prices",
		CreatedAt:      now,
		UpdatedAt:      now,
	}).Error)
}

func createStrategy352(t *testing.T, s *Server, id string) {
	t.Helper()
	cfg := estimateScenarioConfig()
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, s.store.Strategy().Create(&store.Strategy{
		ID: id, UserID: apiTestUser, Name: id, Config: string(raw),
	}))
}

func bindTraderToStrategy352(t *testing.T, s *Server, traderID, modelID, strategyID string, exchangeID ...string) {
	t.Helper()
	createHotTrader(t, s, traderID, modelID, exchangeID...)
	record, err := s.store.Trader().GetByID(traderID)
	require.NoError(t, err)
	record.StrategyID = strategyID
	require.NoError(t, s.store.Trader().Update(record))
}

func estimateTokensWithJWT(t *testing.T, s *Server, cfg store.StrategyConfig, strategyID string) *httptest.ResponseRecorder {
	t.Helper()
	oldSecret := auth.JWTSecret
	auth.SetJWTSecret("position-gate-test-secret")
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
	return w
}

// A4-03: strategy save/estimate must use the bound trader's real positions,
// including each position's market block.
func TestStrategyEstimateIncludesBoundTraderPositions(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	createStrategy352(t, s, "strategy-352")
	bindTraderToStrategy352(t, s, "trader-pos", "big", "strategy-352")
	insertOpenPosition(t, s, "trader-pos", "BTCUSDT", 0)
	insertOpenPosition(t, s, "trader-pos", "ETHUSDT", 1)
	insertOpenPosition(t, s, "trader-pos", "BTCUSDT", 2)

	cfg := estimateScenarioConfig()
	w := estimateTokensWithJWT(t, s, cfg, "strategy-352")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var estimate store.TokenEstimate
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &estimate))
	noPosEstimate := kernel.EstimateStrategyPromptTokens(&cfg)
	require.Greater(t, estimate.PromptTotal, noPosEstimate.InputTokens, "3 positions must increase compact prompt estimate")
	require.NotEmpty(t, estimate.ModelLimits)
	require.Greater(t, estimate.ModelLimits[0].Required, noPosEstimate.InputTokens+10_000)
	require.Equal(t, store.PromptBasisRenderedWithLiveContext, estimate.PromptBasis,
		"a rendered-dominated basis keeps the rendered label")
	require.Zero(t, estimate.ObservedInputTokens)
}

// A4-03: start gate counts live positions; tight 16.5K blocks 3 positions while 128K allows.
func TestStartGateCountsPositionMarketBlocks(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "winTight", "Win 16.5K", "deepseek", 16_500, 12_000)
	createHotModel(t, s, "big", "Big 128K", "qwen", 128_000, 65_536)
	createStrategy352(t, s, "strategy-352")
	bindTraderToStrategy352(t, s, "trader-400", "winTight", "strategy-352")
	bindTraderToStrategy352(t, s, "trader-1m", "big", "strategy-352")
	for _, id := range []string{"trader-400", "trader-1m"} {
		insertOpenPosition(t, s, id, "BTCUSDT", 0)
		insertOpenPosition(t, s, id, "ETHUSDT", 1)
		insertOpenPosition(t, s, id, "BTCUSDT", 2)
	}

	w := callHandler(t, s.handleStartTrader, http.MethodPost, "/api/traders/trader-400/start", "",
		gin.Params{{Key: "id", Value: "trader-400"}})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "trader.start.token_over_limit")
	require.Contains(t, w.Body.String(), `"position_count":3`)

	w = callHandler(t, s.handleStartTrader, http.MethodPost, "/api/traders/trader-1m/start", "",
		gin.Params{{Key: "id", Value: "trader-1m"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// A4-03: 10 open positions + 50 closed orders exceed a tight 17.5K window while fitting 128K.
func TestStartGateBlocksTenPositionsOnOneMillion(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "tight", "Tight 17.5K", "deepseek", 17_500, 12_000)
	createStrategy352(t, s, "strategy-352")
	bindTraderToStrategy352(t, s, "trader-ten", "tight", "strategy-352")
	for i := 0; i < 10; i++ {
		symbol := "BTCUSDT"
		if i%2 == 1 {
			symbol = "ETHUSDT"
		}
		insertOpenPosition(t, s, "trader-ten", symbol, i)
	}
	for i := 0; i < 50; i++ {
		insertClosedOrder(t, s, "trader-ten", "BTCUSDT", i)
	}

	w := callHandler(t, s.handleStartTrader, http.MethodPost, "/api/traders/trader-ten/start", "",
		gin.Params{{Key: "id", Value: "trader-ten"}})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"position_count":10`)
	require.Contains(t, w.Body.String(), "trader.start.token_over_limit")
}

// A4-03 + A3-01: a running trader with 3 positions cannot be shrunk to a window that only fits no positions.
func TestModelShrinkCountsRunningTraderPositions(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	createStrategy352(t, s, "strategy-352")
	bindTraderToStrategy352(t, s, "trader-pos", "big", "strategy-352")
	require.NoError(t, s.store.Trader().UpdateStatus(apiTestUser, "trader-pos", true))
	loadHotTraders(t, s)
	waitTraderRunning(t, s, "trader-pos")
	// The startup sync reconciles the account once before the first decision
	// cycle; record the positions after it so the gate counts what is in the DB.
	time.Sleep(500 * time.Millisecond)
	insertOpenPosition(t, s, "trader-pos", "BTCUSDT", 0)
	insertOpenPosition(t, s, "trader-pos", "ETHUSDT", 1)
	insertOpenPosition(t, s, "trader-pos", "BTCUSDT", 2)

	small, smallOut := 16_500, 12_000
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &small, &smallOut, false), nil)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS")
	require.Contains(t, w.Body.String(), `"position_count":3`)
	model, err := s.store.AIModel().Get(apiTestUser, "big")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, model.ContextWindow)
	stored, err := s.store.Trader().GetByID("trader-pos")
	require.NoError(t, err)
	require.True(t, stored.IsRunning)
}

// A4-03: no positions keeps the A3-03 400K/420K/1M behavior.
func TestNoPositionStartGateKeepsA303Windows(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "win400", "Win 400K", "deepseek", 400_000, 65_536)
	createHotModel(t, s, "win420", "Win 420K", "deepseek", 420_000, 65_536)
	createStrategy352(t, s, "strategy-352")
	bindTraderToStrategy352(t, s, "trader-400", "win400", "strategy-352")
	bindTraderToStrategy352(t, s, "trader-420", "win420", "strategy-352", "exchange-hot-2")
	for _, id := range []string{"trader-400", "trader-420"} {
		w := callHandler(t, s.handleStartTrader, http.MethodPost, "/api/traders/"+id+"/start", "",
			gin.Params{{Key: "id", Value: id}})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		// stop again to keep the test isolated
		require.NoError(t, s.store.Trader().MarkStopped(apiTestUser, id, store.TraderStopReasonManual))
	}
}

// A4-03: strategy save uses the bound trader's real positions. 352K + 3
// positions fits 1M (save 200) but not 400K (save 400 with required >500K).
func TestStrategySaveUsesBoundTraderPositionBlocks(t *testing.T) {
	t.Run("1M fits", func(t *testing.T) {
		s := newHotReloadEnv(t)
		createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
		createStrategy352(t, s, "strategy-352")
		bindTraderToStrategy352(t, s, "trader-pos", "big", "strategy-352")
		for i, symbol := range []string{"BTCUSDT", "ETHUSDT", "BTCUSDT"} {
			insertOpenPosition(t, s, "trader-pos", symbol, i)
		}
		w := updateStrategyViaAPI(t, s, "strategy-352", estimateScenarioConfig())
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})
	t.Run("400K blocked", func(t *testing.T) {
		s := newHotReloadEnv(t)
		createHotModel(t, s, "winTight", "Win 16.5K", "deepseek", 16_500, 12_000)
		createStrategy352(t, s, "strategy-352")
		bindTraderToStrategy352(t, s, "trader-pos", "winTight", "strategy-352")
		for i, symbol := range []string{"BTCUSDT", "ETHUSDT", "BTCUSDT"} {
			insertOpenPosition(t, s, "trader-pos", symbol, i)
		}
		w := updateStrategyViaAPI(t, s, "strategy-352", estimateScenarioConfig())
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "STRATEGY_TOKEN_OVER_LIMIT")
		var rejection struct {
			TokenEstimate store.TokenEstimate `json:"token_estimate"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rejection))
		require.Greater(t, rejection.TokenEstimate.PromptTotal, 6_500)
		require.NotEmpty(t, rejection.TokenEstimate.ModelLimits)
		require.Greater(t, rejection.TokenEstimate.ModelLimits[0].Required, 16_500)
	})
}

// A4-03: per-model bases. A position-heavy 1M trader must not block a tight
// model whose own trader has no positions; adding positions to that trader
// must warn only on that model.
func TestStrategySaveUsesPerModelPositionBasis(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	createHotModel(t, s, "winTight", "Win 16.5K", "deepseek", 16_500, 12_000)
	createStrategy352(t, s, "strategy-352")
	bindTraderToStrategy352(t, s, "trader-1m", "big", "strategy-352")
	bindTraderToStrategy352(t, s, "trader-400", "winTight", "strategy-352")
	for i, symbol := range []string{"BTCUSDT", "ETHUSDT", "BTCUSDT"} {
		insertOpenPosition(t, s, "trader-1m", symbol, i)
	}

	w := updateStrategyViaAPI(t, s, "strategy-352", estimateScenarioConfig())
	require.Equal(t, http.StatusOK, w.Code, "position-heavy 1M trader must not block the position-free 16.5K model: %s", w.Body.String())
	var saved struct {
		Warnings []string `json:"warnings"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &saved))
	require.Empty(t, saved.Warnings)

	for i, symbol := range []string{"BTCUSDT", "ETHUSDT", "BTCUSDT"} {
		insertOpenPosition(t, s, "trader-400", symbol, i)
	}
	w = updateStrategyViaAPI(t, s, "strategy-352", estimateScenarioConfig())
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &saved))
	require.Len(t, saved.Warnings, 1)
	require.Contains(t, saved.Warnings[0], "Win 16.5K")
	require.NotContains(t, saved.Warnings[0], "Big 1M")
}

// A4-03: the persisted last real prompt input is a lower bound for the start
// and restart gates, even when the live synthetic estimate fits.
func TestStartGateUsesPersistedPromptTokens(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "win400", "Win 400K", "deepseek", 400_000, 65_536)
	createStrategy352(t, s, "strategy-352")
	bindTraderToStrategy352(t, s, "trader-observed", "win400", "strategy-352")
	require.NoError(t, s.store.GormDB().Model(&store.Trader{}).Where("id = ?", "trader-observed").
		UpdateColumns(map[string]any{"last_prompt_input_tokens": 900_000, "last_prompt_output_budget": 10_000, "last_prompt_config_hash": traderPromptConfigHash(t, s, "trader-observed")}).Error)

	w := callHandler(t, s.handleStartTrader, http.MethodPost, "/api/traders/trader-observed/start", "",
		gin.Params{{Key: "id", Value: "trader-observed"}})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "trader.start.token_over_limit")
	require.Contains(t, w.Body.String(), "900000")

	// The manager auto-start path uses the same persisted lower bound.
	require.NoError(t, s.store.Trader().UpdateStatus(apiTestUser, "trader-observed", true))
	loadHotTraders(t, s)
	stored, err := s.store.Trader().GetByID("trader-observed")
	require.NoError(t, err)
	require.False(t, stored.IsRunning)
	require.Contains(t, stored.LastStopReason, store.TraderStopReasonTokenGate)
}

// A4-03: a model capability check also sees the persisted prompt lower bound
// when the running trader is not loaded in memory (restart window).
func TestModelCapabilityCheckUsesPersistedPromptTokens(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	createStrategy352(t, s, "strategy-352")
	bindTraderToStrategy352(t, s, "trader-unloaded", "big", "strategy-352")
	require.NoError(t, s.store.GormDB().Model(&store.Trader{}).Where("id = ?", "trader-unloaded").
		UpdateColumns(map[string]any{
			"desired_state":             store.TraderDesiredRunning,
			"runtime_status":            store.TraderRuntimeRunning,
			"last_prompt_input_tokens":  900_000,
			"last_prompt_output_budget": 10_000,
			"last_prompt_config_hash":   traderPromptConfigHash(t, s, "trader-unloaded"),
		}).Error)

	small := 800_000
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &small, nil, false), nil)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"input_tokens":900000`)
	require.Contains(t, w.Body.String(), "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS")
}
