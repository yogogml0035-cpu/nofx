package agent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func runPreparedTurn(ctx context.Context, a *Agent, storeUserID string, req *ChatRequest, onEvent func(event, data string)) (string, error) {
	turn, err := a.PrepareTurn(ctx, storeUserID, req)
	if err != nil {
		return "", err
	}
	return a.ExecutePreparedTurn(ctx, turn, onEvent)
}

func TestDeterministicTurnsRunWithZeroModels(t *testing.T) {
	env := newProposalTestEnv(t)
	a := env.agent
	userID := SessionUserIDFromKey("user-a")

	// Pending proposals are created while a model still exists; the model is
	// then removed so the account has nothing usable at all. "确认" resolves the
	// latest pending proposal, so the cancel target is created first.
	cancelTargets, _, _ := runScriptedToolTurn(t, a, context.Background(), "user-a", userID, "zh",
		"manage_trader", `{"action":"update","trader_id":"trader-a-stopped","scan_interval_minutes":15,"is_cross_margin":false}`)
	require.Len(t, cancelTargets, 1)
	confirmTargets, _, _ := runScriptedToolTurn(t, a, context.Background(), "user-a", userID, "zh",
		"manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
	require.Len(t, confirmTargets, 1)
	for _, m := range []struct{ user, id string }{
		{"user-a", "model-user-a"}, {"user-b", "model-user-b"},
	} {
		require.NoError(t, env.store.AIModel().Delete(m.user, m.id))
	}
	// An id that was never seeded only matters when it exists.
	_ = env.store.AIModel().Delete("user-a", "model-user-a-2")
	a.SetAIClient(nil)
	models, err := env.store.AIModel().List("user-a")
	require.NoError(t, err)
	require.Empty(t, models, "the account must have zero models for this test")

	t.Run("conversational message is rejected with ErrModelNotConfigured", func(t *testing.T) {
		_, err := runPreparedTurn(context.Background(), a, "user-a", &ChatRequest{Message: "你好", Lang: "zh"}, nil)
		assert.ErrorIs(t, err, ErrModelNotConfigured)
	})

	t.Run("proposal text confirm resolves without a model", func(t *testing.T) {
		var resolvedPayload string
		// Two cards are pending, so a bare "确认" is ambiguous (AC-06) and
		// re-displays a card; the explicit id form resolves without a model.
		_, err := runPreparedTurn(context.Background(), a, "user-a", &ChatRequest{Message: "确认 " + confirmTargets[0].ProposalID, Lang: "zh"}, func(event, data string) {
			if event == StreamEventActionProposalResolved {
				resolvedPayload = data
			}
		})
		require.NoError(t, err)
		assert.Contains(t, resolvedPayload, confirmTargets[0].ProposalID)
		_, err = env.store.Strategy().Get("user-a", "strat-a-unused")
		assert.Error(t, err, "confirmed delete must have executed")
	})

	t.Run("proposal text cancel resolves without a model", func(t *testing.T) {
		_, err := runPreparedTurn(context.Background(), a, "user-a", &ChatRequest{Message: "取消", Lang: "zh"}, nil)
		require.NoError(t, err)
		cancelled, ok := a.ensureProposals().Get(context.Background(), "user-a", cancelTargets[0].ProposalID)
		require.True(t, ok)
		assert.Equal(t, ProposalStatusCancelled, cancelled.Status)
		pending, ok := a.ensureProposals().LatestPendingForUser(context.Background(), "user-a", store.AgentTaskChannelWeb, 0)
		assert.False(t, ok, "no proposal may stay pending after cancel, got %+v", pending)
	})

	t.Run("trade confirmation runs without a model", func(t *testing.T) {
		a.pending.Add(&TradeAction{ID: "trade_zero_model", Action: "close_long", Symbol: "BTCUSDT", TraderID: "no-such-trader"})
		reply, err := runPreparedTurn(context.Background(), a, "user-a", &ChatRequest{Message: "确认 trade_zero_model", Lang: "zh"}, nil)
		require.NoError(t, err)
		assert.Contains(t, reply, "交易执行失败", "the deterministic trade path must run, not the model gate")
		assert.Nil(t, a.pending.Get("trade_zero_model"), "a handled confirmation consumes the pending trade")
	})

	t.Run("/status reports no usable model", func(t *testing.T) {
		reply, err := runPreparedTurn(context.Background(), a, "user-a", &ChatRequest{Message: "/status", Lang: "zh"}, nil)
		require.NoError(t, err)
		assert.Contains(t, reply, "NOFXi 状态")
		assert.Contains(t, reply, "AI: ❌")
	})

	t.Run("[lang:zh] /clear clears memory and pending proposals", func(t *testing.T) {
		a.history.Add(userID, "user", "清除前的消息")
		_, err := a.ensureProposals().Create(context.Background(), "user-a", proposalMeta{
			ObjectType: "strategy", ObjectID: "strat-a1", ObjectVersion: 1,
			ToolName: "manage_strategy", ArgsJSON: `{"action":"update","strategy_id":"strat-a1"}`, Lang: "zh",
		}, ActionProposal{
			ActionKind: ProposalActionStrategyUpdate, Title: "Pending", Summary: "Pending",
			Options: defaultConfirmCancelOptions("zh", "primary"),
		})
		require.NoError(t, err)
		reply, err := runPreparedTurn(context.Background(), a, "user-a", &ChatRequest{Message: "[lang:zh] /clear"}, nil)
		require.NoError(t, err)
		assert.Equal(t, "🧹 对话记忆已清除。", reply, "the zh prefix must be honoured")
		assert.Empty(t, a.history.Get(userID))
		_, pending := a.ensureProposals().LatestPendingForUser(context.Background(), "user-a", store.AgentTaskChannelWeb, 0)
		assert.False(t, pending, "/clear must cancel pending proposals")
	})
}
