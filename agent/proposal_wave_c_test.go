package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/provider/gate"
	"nofx/store"
)

func TestWaveC_StopConfirmClaimsBeforeSideEffectAndRaceCancel(t *testing.T) {
	env := newProposalTestEnv(t)
	p := oneProposal(t, env, "manage_trader", `{"action":"stop","trader_id":"trader-a-running"}`)

	origHook := proposalBeforeConfirmTxHook
	t.Cleanup(func() { proposalBeforeConfirmTxHook = origHook })
	fired := false
	proposalBeforeConfirmTxHook = func() {
		if fired {
			return
		}
		fired = true
		_, cancelErr := env.agent.CancelProposal(context.Background(), "user-a", p.ProposalID, "zh")
		require.NoError(t, cancelErr)
	}

	_, err := env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.ErrorIs(t, err, ErrProposalAlreadyResolved)
	assert.True(t, fired)

	tr, getErr := env.store.Trader().GetByID("trader-a-running")
	require.NoError(t, getErr)
	assert.True(t, tr.Running(), "cancelled stop proposal must not stop the running trader")
}

func TestWaveC_StopResultCarriesCancelItemsReasonAndExpectedRunID(t *testing.T) {
	env := newProposalTestEnv(t)
	before, err := env.store.Trader().GetByID("trader-a-running")
	require.NoError(t, err)
	p := oneProposal(t, env, "manage_trader", `{"action":"stop","trader_id":"trader-a-running"}`)

	// Simulate a stop + restart to a newer run_id before confirm.
	require.NoError(t, env.store.GormDB().Model(&store.Trader{}).
		Where("id = ?", "trader-a-running").
		Update("run_id", before.RunID+1).Error)
	runningTr, err := env.tm.GetTrader("trader-a-running")
	require.NoError(t, err)
	runningTr.SetRunBatch(before.RunID + 1)

	_, err = env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.ErrorIs(t, err, ErrProposalStale, "old stop card must not stop a newer run batch")

	// Fresh card against the current run batch succeeds and exposes reason + cancel_items key.
	p2 := oneProposal(t, env, "manage_trader", `{"action":"stop","trader_id":"trader-a-running"}`)
	res, err := env.agent.ConfirmProposal(context.Background(), "user-a", p2.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	_, hasReason := res.Result["reason"]
	_, hasCancelItems := res.Result["cancel_items"]
	assert.True(t, hasReason, "stop result payload must include reason")
	assert.True(t, hasCancelItems, "stop result payload must include cancel_items")
}

func TestWaveC_StartRoutesThroughAcquireExecutionIfFlat(t *testing.T) {
	env := newProposalTestEnv(t)
	// trader-a-running already holds ex-user-a; starting trader-a-stopped on the same account must fail.
	p := oneProposal(t, env, "manage_trader", `{"action":"start","trader_id":"trader-a-stopped"}`)
	_, err := env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.Error(t, err, "starting a second trader on an occupied account must fail")

	trStopped, getErr := env.store.Trader().GetByID("trader-a-stopped")
	require.NoError(t, getErr)
	assert.False(t, trStopped.Running(), "rejected start must keep the second trader stopped")
	assert.Equal(t, store.TraderDesiredStopped, trStopped.DesiredState)
}

func TestWaveC_ForkStrategyDoesNotStopRunningTrader(t *testing.T) {
	env := newProposalTestEnv(t)
	runningBefore, err := env.tm.GetTrader("trader-a-running")
	require.NoError(t, err)
	rowBefore, err := env.store.Trader().GetByID("trader-a-running")
	require.NoError(t, err)

	p := oneProposal(t, env, "manage_strategy",
		`{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
	res, err := env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionForkForTrader, "trader-a-running", "zh")
	require.NoError(t, err)
	assert.Equal(t, "forked", res.Stage)

	runningAfter, err := env.tm.GetTrader("trader-a-running")
	require.NoError(t, err)
	assert.Same(t, runningBefore, runningAfter, "fork_for_trader must not remove/reload the running trader instance")
	rowAfter, err := env.store.Trader().GetByID("trader-a-running")
	require.NoError(t, err)
	assert.NotEqual(t, "strat-a1", rowAfter.StrategyID, "pending strategy binding must move to the forked strategy")
	assert.Equal(t, rowBefore.RunID, rowAfter.RunID, "running batch must stay intact")
}

func TestWaveC_ExchangeRebindRejectedWhileActiveOrResponsible(t *testing.T) {
	env := newProposalTestEnv(t)
	require.NoError(t, env.store.GormDB().Create(&store.Exchange{
		ID: "ex-user-a-2", UserID: "user-a", Name: "Gate 2", Type: "cex",
		ExchangeType: "gate", Enabled: true,
		APIKey: "fedcba9876543210fedcba9876543210", SecretKey: "fedcba9876543210fedcba9876543210",
	}).Error)

	// Proposing exchange rebind for running trader must fail.
	raw, cards := callWriteTool(t, env.agent, "user-a", 101, "zh", "manage_trader",
		`{"action":"update","trader_id":"trader-a-running","exchange_id":"ex-user-a-2"}`)
	assert.Empty(t, cards, "active trader exchange rebind must not produce a confirmable card: %s", raw)
	assert.Contains(t, strings.ToUpper(raw), "STOP")

	// Stopped trader with an open position responsibility must also reject rebind.
	require.NoError(t, env.store.GormDB().Create(&store.TraderPosition{
		TraderID: "trader-a-stopped", Symbol: "BTCUSDT", Side: "long", Quantity: 0.1, EntryPrice: 100000, Status: "OPEN",
	}).Error)
	raw2, cards2 := callWriteTool(t, env.agent, "user-a", 101, "zh", "manage_trader",
		`{"action":"update","trader_id":"trader-a-stopped","exchange_id":"ex-user-a-2"}`)
	assert.Empty(t, cards2, "trader with pending responsibilities must not rebind exchange: %s", raw2)
	assert.Contains(t, strings.ToLower(raw2), "responsibilit")
}

func TestWaveC_PrepareTraderStartChecksExchangeEnabled(t *testing.T) {
	env := newProposalTestEnv(t)
	require.NoError(t, env.store.GormDB().Model(&store.Exchange{}).
		Where("id = ?", "ex-user-a").Update("enabled", false).Error)

	_, errPayload := env.agent.prepareTraderStart("user-a", "trader-a-stopped")
	require.NotEmpty(t, errPayload)
	assert.Contains(t, errPayload, "exchange_disabled")
}

func TestWaveC_ProposalCopyLocalizationAndAffectedRuntimeFields(t *testing.T) {
	env := newProposalTestEnv(t)
	// Make a single-trader strategy bound to trader-a-running.
	origStrat, err := env.store.Strategy().Get("user-a", "strat-a1")
	require.NoError(t, err)
	require.NoError(t, env.store.Strategy().Create(&store.Strategy{
		ID: "strat-single-run", UserID: "user-a", Name: "Single Run", Config: origStrat.Config,
	}))
	require.NoError(t, env.store.GormDB().Model(&store.Trader{}).
		Where("id = ?", "trader-a-running").Update("strategy_id", "strat-single-run").Error)

	pEn := oneProposalLang(t, env, "en", "manage_strategy",
		`{"action":"update","strategy_id":"strat-single-run","config":{"risk_control":{"btc_eth_max_leverage":8}}}`)
	joined := t08WarningsText(pEn.Warnings, "en")
	assert.NotContains(t, strings.ToLower(joined), "next cycle")
	assert.Contains(t, strings.ToLower(joined), "next explicit start")
	assert.NotContains(t, joined, "Local saved config", "no generic local-config reliability text in warnings")
	for _, w := range pEn.Warnings {
		assert.NotEmpty(t, w.Code)
	}
	require.Len(t, pEn.AffectedTraders, 1)
	assert.Equal(t, store.TraderDesiredRunning, pEn.AffectedTraders[0].DesiredState)
	assert.Equal(t, store.TraderRuntimeRunning, pEn.AffectedTraders[0].RuntimeStatus)

	stopEn := oneProposalLang(t, env, "en", "manage_trader", `{"action":"stop","trader_id":"trader-a-running"}`)
	stopEnWarn := t08WarningsText(stopEn.Warnings, "en")
	assert.NotContains(t, strings.ToLower(stopEnWarn), "ticket 13")
	assert.Contains(t, stopEnWarn, "cannot be recalled")

	stopZh := oneProposalLang(t, env, "zh", "manage_trader", `{"action":"stop","trader_id":"trader-a-running"}`)
	assert.NotContains(t, strings.ToLower(t08WarningsText(stopZh.Warnings, "zh")), "ticket 13")
}

func oneProposalLang(t *testing.T, env *proposalTestEnv, lang, toolName, argsJSON string) ActionProposal {
	t.Helper()
	raw, cards := callWriteTool(t, env.agent, "user-a", 101, lang, toolName, argsJSON)
	require.Len(t, cards, 1, "expected 1 card, got raw: %s", raw)
	return cards[0]
}

func TestWaveC_StrategyV2SchemaAndMarketReferenceTool(t *testing.T) {
	tool := findToolForTest(agentTools(), "manage_strategy")
	require.NotNil(t, tool)
	props := tool.Function.Parameters["properties"].(map[string]any)
	cfgProps := props["config"].(map[string]any)["properties"].(map[string]any)
	assert.Contains(t, cfgProps, "schema_version")
	assert.Contains(t, cfgProps, "market_reference")
	aiProps := cfgProps["ai_config"].(map[string]any)["properties"].(map[string]any)
	assert.NotContains(t, aiProps, "market_context", "retired ai_config.market_context must be removed from tool schema")
	refItems := cfgProps["market_reference"].(map[string]any)["items"].(map[string]any)
	assert.Equal(t, store.MarketReferenceKeys, refItems["enum"])

	assert.True(t, isReadOnlyAgentTool("get_market_reference"))
	require.NotNil(t, findToolForTest(agentTools(), "get_market_reference"))

	origFn := assistantBuildMarketReference
	t.Cleanup(func() { assistantBuildMarketReference = origFn })
	asOf := time.Unix(1700000000, 0).UTC()
	assistantBuildMarketReference = func(_ context.Context, key string) (gate.MarketReference, error) {
		if key == "boom" {
			return gate.MarketReference{}, errors.New("unexpected")
		}
		return gate.MarketReference{Key: key, Source: "gate", AsOf: &asOf, Status: "ok"}, nil
	}

	env := newProposalTestEnv(t)
	bad := env.agent.handleToolCall(context.Background(), "user-a", 101, "zh", toolCall("mr-bad", "get_market_reference", `{"key":"unknown"}`))
	assert.Contains(t, bad, "error")

	good := env.agent.handleToolCall(context.Background(), "user-a", 101, "zh", toolCall("mr-ok", "get_market_reference", `{"key":"gainers"}`))
	var parsed gate.MarketReference
	require.NoError(t, json.Unmarshal([]byte(good), &parsed))
	assert.Equal(t, "gainers", parsed.Key)
	assert.Equal(t, gate.ReferenceStatus("ok"), parsed.Status)
}

func TestWaveC_ProtectionStatusIncludesRuntimeStateFields(t *testing.T) {
	env := newProposalTestEnv(t)
	require.NoError(t, env.store.GormDB().Model(&store.Trader{}).
		Where("id = ?", "trader-a-stopped").
		Updates(map[string]any{
			"desired_state":  store.TraderDesiredRunning,
			"runtime_status": store.TraderRuntimeRestricted,
			"reason":         "account_state_check_failed",
			"run_id":         int64(7),
		}).Error)

	raw := env.agent.handleToolCall(context.Background(), "user-a", 101, "zh",
		toolCall("prot-c", "get_trader_protection_status", `{"trader_id":"trader-a-stopped"}`))
	var resp map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &resp))
	assert.Equal(t, store.TraderDesiredRunning, resp["desired_state"])
	assert.Equal(t, store.TraderRuntimeRestricted, resp["runtime_status"])
	assert.Equal(t, "account_state_check_failed", resp["reason"])
	assert.Equal(t, float64(7), resp["run_id"])
}

func TestWaveC_SystemPromptSecurityAndCopy(t *testing.T) {
	env := newProposalTestEnv(t)
	for _, lang := range []string{"zh", "en"} {
		prompt := env.agent.buildSystemPromptForStoreUser(lang, "user-a")
		assert.NotContains(t, prompt, "create + start", "prompt must not instruct chaining create + start (%s)", lang)
		assert.NotContains(t, prompt, "绑定 API Key", "prompt must not ask to bind plaintext API keys (%s)", lang)
		assert.NotContains(t, prompt, "设置 API Key", "prompt must not ask to set plaintext API keys (%s)", lang)
		assert.NotContains(t, prompt, "store them, but never echo", "prompt must not instruct storing plaintext secrets (%s)", lang)
		assert.NotContains(t, prompt, "只保存，不要在最终回复中完整回显", "prompt must not instruct storing plaintext secrets (%s)", lang)
		assert.NotContains(t, prompt, "最新净值/盈亏快照", "prompt must use trader real contribution wording")
		assert.NotContains(t, prompt, "latest equity/PnL snapshots", "prompt must use trader real contribution wording")
		assert.Contains(t, prompt, "get_market_reference", "prompt must document get_market_reference (%s)", lang)
	}
}
