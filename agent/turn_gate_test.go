package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// postTurn drives the real WebHandler with the session context the auth
// middleware installs, without any model pinned on the Agent.
func postTurn(t *testing.T, h *WebHandler, storeUserID, endpoint string, body map[string]any) (*httptest.ResponseRecorder, map[string]string) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(WithStoreUserID(req.Context(), storeUserID))
	rec := httptest.NewRecorder()
	if endpoint == "/api/agent/chat/stream" {
		h.HandleChatStream(rec, req)
	} else {
		h.HandleChat(rec, req)
	}
	var decoded map[string]string
	if bytes.HasPrefix(rec.Body.Bytes(), []byte("{")) {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &decoded), "body: %s", rec.Body.String())
	}
	return rec, decoded
}

func TestDeterministicTurnsRunWithZeroModels(t *testing.T) {
	env := newProposalTestEnv(t)
	a := env.agent
	h := NewWebHandler(a, slog.Default())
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
		{"user-a", "model-user-a"}, {"user-a", "model-user-a-2"}, {"user-b", "model-user-b"},
	} {
		require.NoError(t, env.store.AIModel().Delete(m.user, m.id))
	}
	a.SetAIClient(nil)
	models, err := env.store.AIModel().List("user-a")
	require.NoError(t, err)
	require.Empty(t, models, "the account must have zero models for this test")

	t.Run("conversational message is rejected with 422", func(t *testing.T) {
		rec, decoded := postTurn(t, h, "user-a", "/api/agent/chat", map[string]any{"message": "你好", "lang": "zh"})
		assert.Equal(t, http.StatusUnprocessableEntity, rec.Code, "body: %s", rec.Body.String())
		assert.Equal(t, "MODEL_NOT_CONFIGURED", decoded["code"])
	})

	t.Run("proposal text confirm resolves without a model", func(t *testing.T) {
		rec, _ := postTurn(t, h, "user-a", "/api/agent/chat/stream", map[string]any{"message": "确认", "lang": "zh"})
		require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
		assert.Contains(t, rec.Header().Get("Content-Type"), "text/event-stream")
		assert.Contains(t, rec.Body.String(), "event: action_proposal_resolved")
		assert.Contains(t, rec.Body.String(), confirmTargets[0].ProposalID)
		_, err := env.store.Strategy().Get("user-a", "strat-a-unused")
		assert.Error(t, err, "confirmed delete must have executed")
	})

	t.Run("proposal text cancel resolves without a model", func(t *testing.T) {
		rec, _ := postTurn(t, h, "user-a", "/api/agent/chat", map[string]any{"message": "取消", "lang": "zh"})
		require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "MODEL_NOT_CONFIGURED")
		cancelled, ok := a.ensureProposals().Get(cancelTargets[0].ProposalID)
		require.True(t, ok)
		assert.Equal(t, ProposalStatusCancelled, cancelled.Status)
		pending, ok := a.ensureProposals().LatestPendingForUser("user-a", userID)
		assert.False(t, ok, "no proposal may stay pending after cancel, got %+v", pending)
	})

	t.Run("trade confirmation runs without a model", func(t *testing.T) {
		a.pending.Add(&TradeAction{ID: "trade_zero_model", Action: "close_long", Symbol: "BTCUSDT", TraderID: "no-such-trader"})
		rec, decoded := postTurn(t, h, "user-a", "/api/agent/chat", map[string]any{"message": "确认 trade_zero_model", "lang": "zh"})
		require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
		assert.Contains(t, decoded["response"], "交易执行失败", "the deterministic trade path must run, not the model gate")
		assert.Nil(t, a.pending.Get("trade_zero_model"), "a handled confirmation consumes the pending trade")
	})

	t.Run("/status reports no usable model", func(t *testing.T) {
		rec, decoded := postTurn(t, h, "user-a", "/api/agent/chat", map[string]any{"message": "/status", "lang": "zh"})
		require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
		assert.Contains(t, decoded["response"], "NOFXi 状态")
		assert.Contains(t, decoded["response"], "AI: ❌")
	})

	t.Run("[lang:zh] /clear clears memory and pending proposals", func(t *testing.T) {
		a.history.Add(userID, "user", "清除前的消息")
		a.ensureProposals().Create("user-a", userID, "zh", "manage_strategy", "{}", "strat-a1", ActionProposal{
			ActionKind: ProposalActionStrategyUpdate, Title: "Pending", Summary: "Pending",
		})
		rec, decoded := postTurn(t, h, "user-a", "/api/agent/chat", map[string]any{"message": "[lang:zh] /clear"})
		require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
		assert.Equal(t, "🧹 对话记忆已清除。", decoded["response"], "the zh prefix must be honoured")
		assert.Empty(t, a.history.Get(userID))
		_, pending := a.ensureProposals().LatestPendingForUser("user-a", userID)
		assert.False(t, pending, "/clear must cancel pending proposals")
	})
}
