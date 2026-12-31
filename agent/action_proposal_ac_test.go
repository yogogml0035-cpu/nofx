package agent

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/manager"
	"nofx/mcp"
	"nofx/store"

	"gorm.io/gorm"
)

// AC-10/AC-12: strategy create, trader create (stopped by default) and start
// are three separate cards with full target, data reliability and risk. A
// shared strategy save shows affected_traders; fork rebinds only the target.
func TestStepwiseCreateCardsAndSharedStrategySave(t *testing.T) {
	t.Run("strategy create card shows data reliability and writes only after confirm", func(t *testing.T) {
		env := newProposalTestEnv(t)
		p := oneProposal(t, env, "manage_strategy",
			`{"action":"create","name":"New Trend","config":{"risk_control":{"btc_eth_max_leverage":8}}}`)
		assert.Equal(t, ProposalActionStrategyCreate, p.ActionKind)
		assert.Equal(t, "low", p.Risk)
		assert.Equal(t, "New Trend", p.TargetName)
		assert.NotEmpty(t, p.Diff)
		_, exists := findStrategyByName(t, env.store, "user-a", "New Trend")
		require.False(t, exists, "nothing may be created before confirm")
		_, err := env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		created, exists := findStrategyByName(t, env.store, "user-a", "New Trend")
		require.True(t, exists)
		assert.False(t, created.IsDefault)
	})

	t.Run("trader create card is stopped by default and start is a separate card", func(t *testing.T) {
		env := newProposalTestEnv(t)
		p := oneProposal(t, env, "manage_trader",
			`{"action":"create","name":"New Trader","ai_model_id":"model-user-a","exchange_id":"ex-user-a","strategy_id":"strat-a1","scan_interval_minutes":5}`)
		assert.Equal(t, ProposalActionTraderCreate, p.ActionKind)
		assert.Equal(t, "medium", p.Risk)
		assert.Equal(t, "New Trader", p.TargetName)
		assert.Contains(t, t08WarningsText(p.Warnings, "zh"), "默认保持停止")
		require.Empty(t, listTradersNamed(t, env.store, "user-a", "New Trader"), "nothing may be created before confirm")

		res, err := env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		createdPayload, ok := res.Result["trader"].(map[string]any)
		require.True(t, ok, "%+v", res.Result)
		createdID, _ := createdPayload["id"].(string)
		require.NotEmpty(t, createdID, "%+v", res.Result)
		created, err := env.store.Trader().GetByID(createdID)
		require.NoError(t, err)
		assert.Equal(t, store.TraderDesiredStopped, created.DesiredState)
		assert.False(t, created.Running())

		// Stop the existing occupant on ex-user-a so the new trader can acquire execution authority.
		_, err = env.tm.StopTrader(env.store, "user-a", "trader-a-running", manager.StopRequest{Reason: store.TraderStopReasonManual})
		require.NoError(t, err)

		start := oneProposal(t, env, "manage_trader", `{"action":"start","trader_id":"`+createdID+`"}`)
		assert.Equal(t, ProposalActionTraderStart, start.ActionKind)
		assert.Equal(t, "high", start.Risk)
		_, err = env.agent.ConfirmProposal(context.Background(), "user-a", start.ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		waitAgentTraderRunning(t, env.agent, createdID)
	})

	t.Run("shared strategy save shows affected traders and fork rebinds only the target", func(t *testing.T) {
		env := newProposalTestEnv(t)
		p := oneProposal(t, env, "manage_strategy",
			`{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
		require.Len(t, p.AffectedTraders, 2)
		optionKeys := map[string]bool{}
		for _, opt := range p.Options {
			optionKeys[opt.Key] = true
		}
		assert.Contains(t, optionKeys, ProposalOptionApplyShared)
		assert.Contains(t, optionKeys, ProposalOptionForkForTrader)

		res, err := env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionForkForTrader, "trader-a-stopped", "zh")
		require.NoError(t, err)
		assert.Equal(t, "forked", res.Stage)
		orig, err := env.store.Strategy().Get("user-a", "strat-a1")
		require.NoError(t, err)
		origCfg, err := orig.ParseConfig()
		require.NoError(t, err)
		assert.Equal(t, 5, origCfg.RiskControl.BTCETHMaxLeverage)
		sibling, err := env.store.Trader().GetByID("trader-a-running")
		require.NoError(t, err)
		assert.Equal(t, "strat-a1", sibling.StrategyID)
		rebound, err := env.store.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err)
		assert.NotEqual(t, "strat-a1", rebound.StrategyID)
	})

	t.Run("duplicate is a create card, not a direct write", func(t *testing.T) {
		env := newProposalTestEnv(t)
		raw, cards := callWriteTool(t, env.agent, "user-a", 101, "zh", "manage_strategy",
			`{"action":"duplicate","strategy_id":"strat-a1","name":"Alpha Copy"}`)
		require.Len(t, cards, 1, "duplicate must go through a card: %s", raw)
		assert.Equal(t, ProposalActionStrategyCreate, cards[0].ActionKind)
		assert.Contains(t, RenderProposalTitle(cards[0].ActionKind, cards[0].TargetName, false, "zh"), "Alpha Copy")
		_, exists := findStrategyByName(t, env.store, "user-a", "Alpha Copy")
		require.False(t, exists, "nothing may be created before confirm")

		res, err := env.agent.ConfirmProposal(context.Background(), "user-a", cards[0].ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.Equal(t, "created", res.Stage)
		copyOf, exists := findStrategyByName(t, env.store, "user-a", "Alpha Copy")
		require.True(t, exists)
		source, err := env.store.Strategy().Get("user-a", "strat-a1")
		require.NoError(t, err)
		sourceCfg, err := source.ParseConfig()
		require.NoError(t, err)
		copyCfg, err := copyOf.ParseConfig()
		require.NoError(t, err)
		assert.Equal(t, sourceCfg.RiskControl.BTCETHMaxLeverage, copyCfg.RiskControl.BTCETHMaxLeverage)
		assert.Equal(t, sourceCfg.CoinSource.StaticCoins, copyCfg.CoinSource.StaticCoins)
	})
}

type fakeTradeExecutor struct {
	mu    sync.Mutex
	calls int
}

func (f *fakeTradeExecutor) ExecuteTradeProposal(ctx context.Context, tx *gorm.DB, p *store.ActionProposal, option string) (store.ProposalResult, error) {
	return store.ProposalResult{OperationID: manualOperationID(p.ID), Stage: store.IntentStagePrepared, RefreshScopes: tradeRefreshScopes()}, nil
}

func (f *fakeTradeExecutor) DispatchTradeProposal(ctx context.Context, uid string, row *store.ActionProposal) (store.ProposalResult, error) {
	f.mu.Lock()
	f.calls = f.calls + 1
	f.mu.Unlock()
	return store.ProposalResult{OperationID: manualOperationID(row.ID), Stage: store.IntentStageSent, RefreshScopes: []string{"positions", "account"}}, nil
}

// AC-09: a trade card returns a stable operation id and its actual stage,
// without another model call. The executor seam is ticket 15's handoff.
func TestTradeProposalReturnsStableOperationID(t *testing.T) {
	env := newProposalTestEnv(t)
	fake := &fakeTradeExecutor{}
	env.agent.SetTradeProposalExecutor(fake)
	p, err := env.agent.ensureProposals().Create(context.Background(), "user-a", proposalMeta{
		SessionGeneration: generationPtr(0),
		ObjectType:        "trade", Risk: "high", ToolName: "execute_trade",
		ArgsJSON: `{"action":"open_long","symbol":"BTCUSDT","quantity":0.01}`,
	}, ActionProposal{
		ActionKind: ProposalActionTradeExecute, TargetName: "BTCUSDT",
		Options: defaultConfirmCancelOptions("zh", "primary"),
	})
	require.NoError(t, err)
	tradeCtx := WithSessionPolicy(context.Background(), SessionPolicy{Authenticated: true, CanExecuteTrade: true})
	res, err := env.agent.ConfirmProposal(tradeCtx, "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.NotEmpty(t, res.OperationID)
	assert.Equal(t, store.IntentStageSent, res.Stage)
	again, err := env.agent.ConfirmProposal(tradeCtx, "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.Equal(t, res.OperationID, again.OperationID)
	assert.True(t, again.AlreadyProcessed)
	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Equal(t, 1, fake.calls, "the trade executor ran exactly once")
}

// AC-17: the model-visible exchange and model tools expose no raw credential
// parameters, and the read tools return only has_* status flags.
func TestToolSchemasExposeNoCredentials(t *testing.T) {
	for _, name := range []string{"manage_exchange_config", "manage_model_config"} {
		tool := findToolForTest(agentTools(), name)
		require.NotNil(t, tool, "missing tool %s", name)
		props, ok := tool.Function.Parameters["properties"].(map[string]any)
		require.True(t, ok, "%s parameters", name)
		for _, forbidden := range []string{"api_key", "secret_key", "passphrase", "private_key", "aster_private_key", "lighter_private_key", "lighter_api_key_private_key"} {
			_, exposed := props[forbidden]
			assert.False(t, exposed, "%s must not expose %s", name, forbidden)
		}
	}
	env := newProposalTestEnv(t)
	raw := env.agent.handleToolCall(context.Background(), "user-a", 101, "zh", toolCall("call_list", "get_exchange_configs", `{}`))
	assert.NotContains(t, raw, "0123456789abcdef0123456789abcdef", "the stored secret must never be echoed")
	assert.Contains(t, raw, "has_api_key")
}

// After text-confirm removal, a bare 确认 is a normal conversational message:
// with a scripted model it reaches the model and never resolves any card.
func TestBareConfirmTextNeverExecutesProposals(t *testing.T) {
	env := newProposalTestEnv(t)
	_ = oneProposal(t, env, "manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
	_ = oneProposal(t, env, "manage_trader", `{"action":"update","trader_id":"trader-a-stopped","scan_interval_minutes":12}`)

	env.agent.SetAIClient(&scriptedAIClient{
		fullResponses: []*mcp.LLMResponse{{Content: "请点击具体确认卡上的按钮。"}},
	})
	var resolvedEvents int
	reply, err := env.agent.HandleMessageStreamForStoreUser(context.Background(), "user-a", SessionUserIDFromKey("user-a"), "确认", func(event, _ string) {
		if event == "action_proposal_resolved" {
			resolvedEvents++
		}
	})
	require.NoError(t, err)
	assert.Contains(t, reply, "按钮")
	assert.Equal(t, 0, resolvedEvents)
	pendings, err := env.store.ActionProposal().ListPending(context.Background(), "user-a", "web", 0, 10)
	require.NoError(t, err)
	assert.Len(t, pendings, 2, "bare 确认 must leave all pending cards untouched")
}

// Explicit "确认 prop_..." text never authorizes a proposal and never bypasses
// the model gate.
func TestExplicitTextConfirmNeverResolvesWithoutModel(t *testing.T) {
	env := newProposalTestEnv(t)
	p := oneProposal(t, env, "manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)

	// With zero models, "确认 <id>" goes through the normal model gate and fails.
	models, listErr := env.store.AIModel().List("user-a")
	require.NoError(t, listErr)
	for _, m := range models {
		_ = env.store.AIModel().Delete("user-a", m.ID)
	}
	env.agent.SetAIClient(nil)
	_, err := env.agent.HandleMessageStreamForStoreUser(context.Background(), "user-a", SessionUserIDFromKey("user-a"), "确认 "+p.ProposalID, nil)
	require.ErrorIs(t, err, ErrModelNotConfigured)
	_, err = env.store.Strategy().Get("user-a", "strat-a-unused")
	require.NoError(t, err, "text confirm must not delete the strategy")
	stored, getErr := env.store.ActionProposal().GetForUser(context.Background(), "user-a", p.ProposalID)
	require.NoError(t, getErr)
	assert.Equal(t, store.ProposalStatusPending, stored.Status)
}

func TestSinglePendingCardTextConfirmDoesNotExecute(t *testing.T) {
	env := newProposalTestEnv(t)
	p := oneProposal(t, env, "manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
	env.agent.SetAIClient(&scriptedAIClient{
		fullResponses: []*mcp.LLMResponse{{Content: "请点击按钮确认。"}},
	})
	_, err := env.agent.HandleMessageStreamForStoreUser(context.Background(), "user-a", SessionUserIDFromKey("user-a"), "确认", nil)
	require.NoError(t, err)
	_, err = env.store.Strategy().Get("user-a", "strat-a-unused")
	require.NoError(t, err, "even with a single pending card text confirm must not execute")
	stored, _ := env.store.ActionProposal().GetForUser(context.Background(), "user-a", p.ProposalID)
	assert.Equal(t, store.ProposalStatusPending, stored.Status)
}

// AC-13: the native loop is the only turn path; a first-round model failure is
// returned to the caller instead of falling back to a legacy router.
func TestAgenticTurnHasNoLegacyFallback(t *testing.T) {
	client := &scriptedAIClient{fullErrs: []error{errors.New("upstream 500")}}
	a := newAgenticTestAgent(client)
	_, err := a.thinkAndActStream(context.Background(), "user-a", 1, "zh", "你好", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "upstream 500")
}
