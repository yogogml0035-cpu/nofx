package agent

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
	"nofx/trader"
)

// seedPromptBudgetAfterFirstCycle waits until cycle 1's RecordPromptBudget has
// landed before seeding: startAgentTestTrader only waits for is_running, so an
// in-flight first cycle can otherwise overwrite SeedPromptBudget between seed
// and the shrink gate under parallel ./... load. Cycle 2 is ScanInterval (3m) away.
func seedPromptBudgetAfterFirstCycle(t *testing.T, instance *trader.AutoTrader, inputTokens int, hash string) {
	t.Helper()
	require.Eventually(t, func() bool {
		observed, _ := instance.LastPromptObservation()
		return observed > 0
	}, 15*time.Second, 10*time.Millisecond, "first cycle prompt observation not recorded")
	instance.SeedPromptBudget(inputTokens, 10_000, hash)
}

func setAgentTestStrategyShape(t *testing.T, st *store.Store, klineCount int) store.StrategyConfig {
	t.Helper()
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m", "1h"}
	cfg.Indicators.Klines.PrimaryTimeframe = "5m"
	cfg.Indicators.Klines.PrimaryCount = klineCount
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Update(&store.Strategy{
		ID: "strategy-1", UserID: "default", Name: "strategy-1", Config: string(raw),
	}))
	return cfg
}

func agentStaleObservationHash(t *testing.T, st *store.Store, klineCount int) string {
	t.Helper()
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m", "1h"}
	cfg.Indicators.Klines.PrimaryTimeframe = "5m"
	cfg.Indicators.Klines.PrimaryCount = klineCount
	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	return kernel.PromptConfigFingerprintForModel(&cfg, model)
}

func agentValidObservationHash(t *testing.T, st *store.Store, cfg *store.StrategyConfig) string {
	t.Helper()
	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	return kernel.PromptConfigFingerprintForModel(cfg, model)
}

// F1: the Agent model-shrink gate must ignore an in-memory observation whose
// config hash belongs to the old, larger strategy. Stale 995K makes the old 1M
// look already-blocked, which used to skip the trader; the current 300-bar
// config fits 1M but not 20K, so the shrink must be blocked.
func TestAgentModelShrinkIgnoresStaleMemoryObservation(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	setAgentTestStrategyShape(t, st, 300)
	startAgentTestTrader(t, a, st)
	instance, err := a.traderManager.GetTrader("trader-1")
	require.NoError(t, err)
	seedPromptBudgetAfterFirstCycle(t, instance, 995_000, agentStaleObservationHash(t, st, 1457))

	result := a.toolManageModelConfig("default", `{"action":"update","model_id":"model-1","context_window":14000,"max_output_tokens":10000}`)
	require.Contains(t, result, `"blocked":true`, result)
	require.Contains(t, result, "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS", result)

	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, model.ContextWindow, "rejected shrink must not be written")
	ctx, _, _ := instance.ModelCapability()
	require.Equal(t, 1_000_000, ctx, "rejected shrink must not hot-reload")
	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.True(t, trader.IsRunning)
}

// F1 direction A: a stale observation must not block an 800K shrink that the
// current 300-bar prompt fits.
func TestAgentModelShrinkAllowsLegitShrinkWithStaleObservation(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	setAgentTestStrategyShape(t, st, 300)
	startAgentTestTrader(t, a, st)
	instance, err := a.traderManager.GetTrader("trader-1")
	require.NoError(t, err)
	seedPromptBudgetAfterFirstCycle(t, instance, 900_000, agentStaleObservationHash(t, st, 1457))

	result := a.toolManageModelConfig("default", `{"action":"update","model_id":"model-1","context_window":800000,"max_output_tokens":65536}`)
	require.NotContains(t, result, `"blocked":true`, result)
	require.NotContains(t, result, `"error"`, result)

	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, 800_000, model.ContextWindow)
	ctx, _, _ := instance.ModelCapability()
	require.Equal(t, 800_000, ctx, "legit shrink must hot-reload")
}

// F1 control: a matching observation is still a valid lower bound.
func TestAgentModelShrinkUsesMatchingObservation(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	cfg := setAgentTestStrategyShape(t, st, 300)
	startAgentTestTrader(t, a, st)
	instance, err := a.traderManager.GetTrader("trader-1")
	require.NoError(t, err)
	seedPromptBudgetAfterFirstCycle(t, instance, 900_000, agentValidObservationHash(t, st, &cfg))

	result := a.toolManageModelConfig("default", `{"action":"update","model_id":"model-1","context_window":800000,"max_output_tokens":65536}`)
	require.Contains(t, result, `"blocked":true`, result)
	require.Contains(t, result, "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS", result)
}

// F4: the Agent stop response also carries the in-flight request warning.
func TestAgentStopResponseWarnsInFlightOrders(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)
	card, res, result := confirmToolWrite(t, a, "default", 7, "zh", "manage_trader", `{"action":"stop","trader_id":"trader-1"}`)
	require.NotContains(t, result, `"error"`, result)
	require.Equal(t, ProposalActionTraderStop, card.ActionKind)
	require.Contains(t, strings.Join(card.Warnings, "\n"), "无法撤回", "the card must show the in-flight warning before confirm")
	require.Equal(t, ProposalStatusConfirmed, res.Status, "%+v", res)
	warning, _ := res.Result["warning"].(string)
	require.Contains(t, warning, "无法撤回", "the confirmed stop result carries the same warning")
}

// B P3: provider-only create with multiple same-provider rows must be rejected
// instead of silently updating the first row.
func TestAgentCreateProviderOnlyAmbiguityRejected(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, false)
	require.NoError(t, st.AIModel().Create("default", "deepseek-2", "Second", "deepseek", true, "sk-test2", ""))
	before, err := st.AIModel().List("default")
	require.NoError(t, err)

	result := a.toolManageModelConfig("default", `{"action":"create","provider":"deepseek","name":"Third","api_key":"sk-test3"}`)
	require.Contains(t, result, `"error"`, result)
	require.Contains(t, result, "matches multiple configured models", result)

	after, err := st.AIModel().List("default")
	require.NoError(t, err)
	require.Len(t, after, len(before), "ambiguous create must not write a row")
	for _, model := range after {
		require.NotEqual(t, "Third", model.Name)
	}
}
