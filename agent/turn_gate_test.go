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
	// then removed so the account has nothing usable at all. Text directives
	// must never execute or cancel cards without a model (or with one).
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

	t.Run("text confirm or cancel never authorizes with zero models", func(t *testing.T) {
		for _, msg := range []string{"确认 " + confirmTargets[0].ProposalID, "确认", "confirm", "取消", "cancel", "确认 fork"} {
			resolvedEvents := 0
			_, err := runPreparedTurn(context.Background(), a, "user-a", &ChatRequest{Message: msg, Lang: "zh"}, func(event, _ string) {
				if event == "action_proposal_resolved" {
					resolvedEvents++
				}
			})
			assert.ErrorIs(t, err, ErrModelNotConfigured, "%s must fall through to normal model gate", msg)
			assert.Equal(t, 0, resolvedEvents)
		}
		for _, p := range []ActionProposal{cancelTargets[0], confirmTargets[0]} {
			card, ok := a.ensureProposals().Get(context.Background(), "user-a", p.ProposalID)
			require.True(t, ok)
			assert.Equal(t, ProposalStatusPending, card.Status, "text directive must not change card status")
		}
		_, err := env.store.Strategy().Get("user-a", "strat-a-unused")
		require.NoError(t, err, "text confirm must not delete strategy")
	})

	t.Run("retired in-memory trade text confirmation has no special path", func(t *testing.T) {
		_, err := runPreparedTurn(context.Background(), a, "user-a", &ChatRequest{Message: "确认 trade_zero_model", Lang: "zh"}, nil)
		assert.ErrorIs(t, err, ErrModelNotConfigured, "old trade_xxx text must not authorize or bypass the model gate")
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
			SessionGeneration: generationPtr(0),
			ObjectType:        "strategy", ObjectID: "strat-a1", ObjectVersion: 1,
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
