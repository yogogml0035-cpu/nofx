package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/mcp"
	"nofx/store"
)

func specPayloadMapFromTelegramRow(t *testing.T, env *tgTestEnv, card nofxiagent.ActionProposal) map[string]any {
	t.Helper()
	row, err := env.st.ActionProposal().GetForUser(context.Background(), "user-a", card.ProposalID)
	require.NoError(t, err)
	var envelope proposalEnvelope
	require.NoError(t, json.Unmarshal([]byte(row.ArgsJSON), &envelope))
	var m map[string]any
	require.NoError(t, json.Unmarshal(envelope.Payload, &m), string(envelope.Payload))
	return m
}

func specRevisionFromMap(t *testing.T, m map[string]any) float64 {
	t.Helper()
	if v, ok := m["lifecycle_revision"]; ok {
		return v.(float64)
	}
	if v, ok := m["revision"]; ok {
		return v.(float64)
	}
	t.Fatalf("payload has neither lifecycle_revision nor revision: %v", m)
	return 0
}

func TestT05TelegramDraftNonOpenCanonicalSpecAndSide(t *testing.T) {
	nowMs := time.Now().UTC().UnixMilli()

	t.Run("hedge short binds short side qty lifecycle revision and trailing fields", func(t *testing.T) {
		env := newTGTestEnv(t)
		_, err := env.st.PositionManagement().ObservePosition(
			"acct-gate-1", "ETHUSDT", "LONG", 2.0, 100, 100, nowMs, store.LifecycleOriginExternal, nowMs, nowMs,
		)
		require.NoError(t, err)
		shortLc, err := env.st.PositionManagement().ObservePosition(
			"acct-gate-1", "ETHUSDT", "SHORT", 1.5, 100, 100, nowMs, store.LifecycleOriginExternal, nowMs, nowMs,
		)
		require.NoError(t, err)

		llm := &mockLLM{responses: []*mcp.LLMResponse{
			fnCall("tg-t05-1", "draft_manual_trade", `{"action":"set_trailing_stop","symbol":"ETHUSDT","exchange_id":"ex-1","position_side":"short","position_quantity":1.5,"trailing_offset_pct":1.5,"trailing_activation_price":95,"trailing_price_type":"mark"}`),
			textReply("追踪止损确认卡已生成。"),
		}}
		mgr := env.newManager(llm,
			WithEquityFetcher(func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
				return 1000, 1000, 100, nil
			}),
		)
		out := mgr.RunWithHooks(context.Background(), 1001, "给 ETH 空仓设追踪止损", RunHooks{})
		require.Len(t, out.DraftedProposals, 1, "draft must succeed for explicit short side")
		m := specPayloadMapFromTelegramRow(t, env, out.DraftedProposals[0])
		assert.Equal(t, "short", m["position_side"])
		assert.Equal(t, shortLc.ID, m["lifecycle_id"])
		assert.Equal(t, float64(shortLc.Revision), specRevisionFromMap(t, m))
		assert.Equal(t, 1.5, m["position_quantity"])
		assert.Equal(t, 1.5, m["trailing_offset_pct"])
		assert.Equal(t, 95.0, m["trailing_activation_price"])
		assert.Equal(t, "mark", m["trailing_price_type"])
	})

	t.Run("non-open missing position_side rejected before equity read with zero cards", func(t *testing.T) {
		env := newTGTestEnv(t)
		_, err := env.st.PositionManagement().ObservePosition(
			"acct-gate-1", "ETHUSDT", "SHORT", 1.5, 100, 100, nowMs, store.LifecycleOriginExternal, nowMs, nowMs,
		)
		require.NoError(t, err)

		actions := []string{
			"close_long", "close_short", "close_long_partial", "close_short_partial",
			"update_stop_loss", "update_take_profit", "set_trailing_stop", "cancel_trailing_stop",
		}
		for i, action := range actions {
			extra := ``
			switch action {
			case "close_long_partial", "close_short_partial":
				extra = `,"close_percent":50`
			case "update_stop_loss":
				extra = `,"stop_loss":110`
			case "update_take_profit":
				extra = `,"take_profit":90`
			case "set_trailing_stop":
				extra = `,"trailing_offset_pct":1.2`
			}
			equityCalls := 0
			llm := &mockLLM{responses: []*mcp.LLMResponse{
				fnCall(fmt.Sprintf("tg-missing-%d", i), "draft_manual_trade",
					fmt.Sprintf(`{"action":%q,"symbol":"ETHUSDT","exchange_id":"ex-1"%s}`, action, extra)),
				textReply("已拒绝。"),
			}}
			mgr := env.newManager(llm,
				WithEquityFetcher(func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
					equityCalls++
					return 1000, 1000, 100, nil
				}),
			)
			before := env.writeHits.Load()
			out := mgr.RunWithHooks(context.Background(), 1001, "手动操作", RunHooks{})
			assert.Empty(t, out.DraftedProposals, "%s without position_side must create zero cards", action)
			assert.Zero(t, equityCalls, "%s without position_side must fail before any equity/account read", action)
			assert.Equal(t, before, env.writeHits.Load(), "zero exchange writes")
			sawSideError := false
			for _, msg := range llm.lastMsgs {
				if msg.Role == "tool" && strings.Contains(msg.Content, "position_side") {
					sawSideError = true
				}
			}
			assert.True(t, sawSideError, "tool error must name position_side for %s", action)
		}
	})

	t.Run("contradictory action side and stale lifecycle rejected at draft", func(t *testing.T) {
		env := newTGTestEnv(t)
		lc, err := env.st.PositionManagement().ObservePosition(
			"acct-gate-1", "ETHUSDT", "SHORT", 1.5, 100, 100, nowMs, store.LifecycleOriginExternal, nowMs, nowMs,
		)
		require.NoError(t, err)

		draftOne := func(id, args string) RunOutcome {
			llm := &mockLLM{responses: []*mcp.LLMResponse{fnCall(id, "draft_manual_trade", args), textReply("ok")}}
			mgr := env.newManager(llm,
				WithEquityFetcher(func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
					return 1000, 1000, 100, nil
				}),
			)
			return mgr.RunWithHooks(context.Background(), 1001, "draft", RunHooks{})
		}

		out := draftOne("c1", `{"action":"close_long","symbol":"ETHUSDT","exchange_id":"ex-1","position_side":"short"}`)
		assert.Empty(t, out.DraftedProposals, "close_long with position_side short is contradictory and must not create a card")

		require.NoError(t, env.st.PositionManagement().CloseLifecycle(lc.ID, nowMs+10, "test_close"))
		_, err = env.st.PositionManagement().ObservePosition(
			"acct-gate-1", "ETHUSDT", "SHORT", 1.5, 100, 100, nowMs+20, store.LifecycleOriginExternal, nowMs+20, nowMs+20,
		)
		require.NoError(t, err)
		out = draftOne("c2", fmt.Sprintf(`{"action":"close_short","symbol":"ETHUSDT","exchange_id":"ex-1","position_side":"short","lifecycle_id":%q,"revision":%d}`, lc.ID, lc.Revision))
		assert.Empty(t, out.DraftedProposals, "stale lifecycle_id from closed position must not create a card on new position")
	})
}

func TestT05TelegramConfirmReopenedSameSizeShortRejected(t *testing.T) {
	env := newTGTestEnv(t)
	nowMs := time.Now().UTC().UnixMilli()
	lc1, err := env.st.PositionManagement().ObservePosition(
		"acct-gate-1", "ETHUSDT", "SHORT", 1.5, 100, 100, nowMs, store.LifecycleOriginExternal, nowMs, nowMs,
	)
	require.NoError(t, err)

	execCalls := 0
	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("tg-conf-1", "draft_manual_trade", `{"action":"close_short","symbol":"ETHUSDT","exchange_id":"ex-1","position_side":"short"}`),
		textReply("确认卡已生成。"),
	}}
	mgr := env.newManager(llm,
		WithEquityFetcher(func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
			return 1000, 1000, 100, nil
		}),
		WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _ string, _, _ string, spec ManualTradeSpec) (map[string]any, error) {
			execCalls++
			raw, _ := json.Marshal(spec)
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			assert.Equal(t, "short", m["position_side"], "executor receives canonical short side")
			return map[string]any{"stage": "sent"}, nil
		})),
	)
	out := mgr.RunWithHooks(context.Background(), 1001, "平 ETH 空仓", RunHooks{})
	require.Len(t, out.DraftedProposals, 1, "draft must create card on verified open short position")
	card := out.DraftedProposals[0]

	require.NoError(t, env.st.PositionManagement().CloseLifecycle(lc1.ID, nowMs+100, "manual_close"))
	_, err = env.st.PositionManagement().ObservePosition(
		"acct-gate-1", "ETHUSDT", "SHORT", 1.5, 100, 100, nowMs+200, store.LifecycleOriginExternal, nowMs+200, nowMs+200,
	)
	require.NoError(t, err)

	beforeWrites := env.writeHits.Load()
	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", card.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, card.ProposalID))
	require.Error(t, err, "confirming old close card against reopened same-size short must be rejected")
	assert.Zero(t, execCalls, "executor must not be invoked on stale position identity")
	assert.Equal(t, beforeWrites, env.writeHits.Load(), "zero exchange writes on stale close confirmation")

	llm2 := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("tg-conf-2", "draft_manual_trade", `{"action":"close_short","symbol":"ETHUSDT","exchange_id":"ex-1","position_side":"short"}`),
		textReply("新确认卡已生成。"),
	}}
	mgr2 := env.newManager(llm2,
		WithEquityFetcher(func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
			return 1000, 1000, 100, nil
		}),
		WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _ string, _, _ string, _ ManualTradeSpec) (map[string]any, error) {
			execCalls++
			return map[string]any{"stage": "sent"}, nil
		})),
	)
	out2 := mgr2.RunWithHooks(context.Background(), 1001, "平当前 ETH 空仓", RunHooks{})
	require.Len(t, out2.DraftedProposals, 1)
	_, _, err = mgr2.HandleCallback(context.Background(), 1001, "user-a", out2.DraftedProposals[0].ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, out2.DraftedProposals[0].ProposalID))
	require.NoError(t, err)
	assert.Equal(t, 1, execCalls, "fresh card confirms exactly once")
}
