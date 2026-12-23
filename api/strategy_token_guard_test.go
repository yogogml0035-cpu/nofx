package api

// Token 契约回归：超大 K 线配置不得先落库再报错；试运行在取数前拒绝；
// 启动时按绑定模型预检，避免进入永久 safe mode。

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
)

func oversizedAIConfig() store.StrategyConfig {
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{
		"BTCUSDT", "ETHUSDT", "SOLUSDT", "DOGEUSDT", "XRPUSDT",
		"BNBUSDT", "ADAUSDT", "LTCUSDT", "TRXUSDT", "DOTUSDT",
	}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m", "1h", "4h"}
	cfg.Indicators.Klines.PrimaryTimeframe = "5m"
	cfg.Indicators.Klines.PrimaryCount = 2000
	return cfg
}

func TestStrategyTestRunRejectsOversizedPrompt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st, err := store.New(filepath.Join(t.TempDir(), "testrun.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.AIModel().Create(apiTestUser, "tiny", "Tiny 14K", "deepseek", true, "sk-test", ""))
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "tiny").
		UpdateColumns(map[string]any{"context_window": 14_000, "max_output_tokens": 12_000}).Error)

	s := &Server{store: st}
	body, err := json.Marshal(map[string]any{"config": oversizedAIConfig(), "ai_model_id": "tiny"})
	require.NoError(t, err)

	w := callHandler(t, s.handleStrategyTestRun, http.MethodPost, "/api/strategies/test-run", string(body), nil)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	var resp struct {
		TokenEstimate store.TokenEstimate `json:"token_estimate"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Greater(t, resp.TokenEstimate.Total, 0)
}

func TestUpdateStrategyRejectsOversizedConfigWithoutWriting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	st, err := store.New(filepath.Join(t.TempDir(), "api.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	base := store.GetDefaultStrategyConfig("zh")
	baseJSON, err := json.Marshal(base)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strategy-1", UserID: apiTestUser, Name: "s", Config: string(baseJSON),
	}))
	require.NoError(t, st.AIModel().Create(apiTestUser, "small", "Small 14K", "deepseek", true, "sk-test", ""))
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "small").
		UpdateColumns(map[string]any{"context_window": 14_000, "max_output_tokens": 12_000}).Error)
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-1", UserID: apiTestUser, Name: "t", AIModelID: "small",
		ExchangeID: "exchange-1", StrategyID: "strategy-1", InitialBalance: 100, ScanIntervalMinutes: 3,
	}))

	s := &Server{store: st}
	body, err := json.Marshal(map[string]any{"name": "s", "description": "", "config": oversizedAIConfig()})
	require.NoError(t, err)

	w := callHandler(t, s.handleUpdateStrategy, http.MethodPut, "/api/strategies/strategy-1", string(body),
		gin.Params{{Key: "id", Value: "strategy-1"}})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	stored, err := st.Strategy().Get(apiTestUser, "strategy-1")
	require.NoError(t, err)
	var got store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(stored.Config), &got))
	require.Equal(t, base.Indicators.Klines.PrimaryCount, got.Indicators.Klines.PrimaryCount,
		"400 must not persist the oversized config")
	require.Equal(t, len(base.CoinSource.StaticCoins), len(got.CoinSource.StaticCoins))
}

func TestStrategyTokenBlockerRejectsTraderOverModelLimit(t *testing.T) {
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m", "1h"}
	cfg.Indicators.Klines.PrimaryTimeframe = "5m"
	cfg.Indicators.Klines.PrimaryCount = 2000
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)

	fullCfg := &store.TraderFullConfig{
		Strategy: &store.Strategy{Config: string(raw)},
		AIModel:  &store.AIModel{Name: "qwen", Provider: "qwen", Enabled: true, ContextWindow: 12_000, MaxOutputTokens: 10_000},
	}
	reason, blocked := strategyTokenBlocker(fullCfg)
	require.True(t, blocked)
	require.Contains(t, reason, "12000")
	require.Contains(t, reason, "qwen")

	// Under the compact Harness projection, a 128K model comfortably fits even 2000 bars.
	fullCfg.AIModel = &store.AIModel{
		Name:            "DeepSeek-V4.1-Flash-1017",
		Provider:        "deepseek",
		CustomModelName: "DeepSeek-V4.1-Flash-1017",
		ContextWindow:   128_000,
		MaxOutputTokens: 65_536,
	}
	if reason, blocked := strategyTokenBlocker(fullCfg); blocked {
		t.Fatalf("compact Harness projection must fit 128K, got blocked: %s", reason)
	}

	cfg.Indicators.Klines.PrimaryCount = 200
	raw, err = json.Marshal(cfg)
	require.NoError(t, err)
	fullCfg.Strategy.Config = string(raw)
	fullCfg.AIModel = &store.AIModel{Name: "qwen", Provider: "qwen", ContextWindow: 128_000, MaxOutputTokens: 65_536}
	if reason, blocked := strategyTokenBlocker(fullCfg); blocked {
		t.Fatalf("200 bars should fit qwen, got blocked: %s", reason)
	}
}

// 启动预检必须和运行时一样预留输出预算：否则估算刚好放下的配置会在启动后
// 每轮被 kernel.CheckPromptBudget 拒绝，进入永久失败。
func TestStrategyTokenBlockerReservesOutputBudget(t *testing.T) {
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m", "1h"}
	cfg.Indicators.Klines.PrimaryTimeframe = "5m"
	cfg.Indicators.Klines.PrimaryCount = 1000
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)

	fullCfg := &store.TraderFullConfig{
		Strategy: &store.Strategy{Config: string(raw)},
		AIModel:  &store.AIModel{Name: "qwen", Provider: "qwen", Enabled: true, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: 25_000, MaxOutputTokens: 32_000},
	}
	if reason, blocked := strategyTokenBlocker(fullCfg); blocked {
		t.Fatalf("default output budget must fit the 25K model under compact Harness, got blocked: %s", reason)
	}

	fullCfg.AIModel.ReasoningEffort = store.ReasoningEffortMax
	reason, blocked := strategyTokenBlocker(fullCfg)
	require.True(t, blocked, "max effort reserves effective output capped by context and must not start")
	require.Contains(t, reason, "期望 32000")
}

// A-F4/A-F5：模型最大输出是请求上限；effort floor 超过它时按上限运行并给出
// notice，不再把模型变成永久不可启动。
func TestStrategyTokenGateClampsOutputBudgetToModelMax(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "8000")
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m"}
	cfg.Indicators.Klines.PrimaryCount = store.MinKlineCount
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)

	fullCfg := &store.TraderFullConfig{
		Strategy: &store.Strategy{Config: string(raw)},
		AIModel: &store.AIModel{
			Name: "Small 8K", Provider: "claude", Enabled: true, ReasoningEffort: store.ReasoningEffortHigh,
			ContextWindow: 200_000, MaxOutputTokens: 8_000,
		},
	}
	gate := kernel.CheckStrategyTokenGate(fullCfg)
	require.False(t, gate.Blocked, "a small output model must run at its cap")
	require.Equal(t, 8_000, gate.OutputBudget)
	require.Equal(t, 16_000, gate.DesiredOutputBudget)
	require.True(t, gate.OutputCapped)
	require.NotEmpty(t, gate.Notices)
	require.Contains(t, gate.Notices[0], "8000")

	// Claude max effort with a 32000 cap now sends 32000 (thinking is clamped
	// inside the provider), instead of the old thinking+4096 = 36864 wire value.
	t.Setenv("AI_MAX_TOKENS", "")
	fullCfg.AIModel = &store.AIModel{
		Name: "Claude", Provider: "claude", Enabled: true, ReasoningEffort: store.ReasoningEffortMax,
		ContextWindow: 200_000, MaxOutputTokens: 32_000,
	}
	gate = kernel.CheckStrategyTokenGate(fullCfg)
	require.False(t, gate.Blocked)
	require.Equal(t, 32_000, gate.OutputBudget)
	require.Equal(t, 32_000, gate.DesiredOutputBudget)
	require.False(t, gate.OutputCapped)
}
