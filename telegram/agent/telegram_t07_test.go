package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	nofxiagent "nofx/agent"
	"nofx/mcp"
	"nofx/store"
)

func t07DraftStrategyCard(t *testing.T, mgr *Manager, llm *mockLLM, name string) nofxiagent.ActionProposal {
	t.Helper()
	llm.responses = []*mcp.LLMResponse{
		fnCall("s-"+uuid.NewString()[:8], "draft_strategy_action", fmt.Sprintf(`{"action":"create","name":%q}`, name)),
		textReply("草案已生成"),
	}
	llm.calls = 0
	out := mgr.RunWithHooks(context.Background(), 1001, "起草 "+name, RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	card := out.DraftedProposals[0]
	_ = tgTestDeliverRow(mgr.st, card.ProposalID)
	return card
}

func t07CountStrategyByName(t *testing.T, st *store.Store, userID, name string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, st.GormDB().Model(&store.Strategy{}).Where("user_id = ? AND name = ?", userID, name).Count(&n).Error)
	return n
}

func t07ProposalStatus(t *testing.T, st *store.Store, userID, id string) string {
	t.Helper()
	row, err := st.ActionProposal().GetForUser(context.Background(), userID, id)
	require.NoError(t, err)
	return row.Status
}

func TestT07TelegramCardEnvelopeAuthMatrix(t *testing.T) {
	openT07TelegramDualStore(t, "t07-envelope-matrix", func(t *testing.T, st *store.Store) {
		seedT07TelegramBound(t, st, "user-a", 1001, 1001)
		require.NoError(t, st.GormDB().Create(&store.User{ID: "user-b", Email: "b@example.com", PasswordHash: "x"}).Error)

		type mutateFn func(*TelegramCardAuth)
		cases := []struct {
			name      string
			mutate    mutateFn
			wantErrIs error
		}{
			{"positive button on original card", func(a *TelegramCardAuth) {}, nil},
			{"wrong msgID forged callback", func(a *TelegramCardAuth) { a.MsgID += 1 }, ErrBindingChanged},
			{"wrong msgSenderID (author is user not bot)", func(a *TelegramCardAuth) { a.MsgSenderID = 1001 }, ErrBindingChanged},
			{"botSelfID mismatch", func(a *TelegramCardAuth) { a.BotSelfID = 999999 }, ErrBindingChanged},
			{"wrong senderID not bound sender", func(a *TelegramCardAuth) { a.SenderID = 2002 }, ErrBindingChanged},
			{"wrong chatID", func(a *TelegramCardAuth) { a.ChatID = 2002 }, ErrBindingChanged},
			{"group chatType rejected", func(a *TelegramCardAuth) { a.ChatType = "group" }, ErrBindingChanged},
			{"forwarded rejected", func(a *TelegramCardAuth) { a.IsForwarded = true }, ErrBindingChanged},
			{"zero sender rejected", func(a *TelegramCardAuth) { a.SenderID = 0 }, ErrBindingChanged},
		}
		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				name := fmt.Sprintf("EnvCard_%d_%s", i, uuid.NewString()[:6])
				llm := &mockLLM{}
				mgr := newT07TestManager(t, st, llm)
				card := t07DraftStrategyCard(t, mgr, llm, name)

				callerChat := int64(1001)
				auth := tgTestAuth(st, 1001, card.ProposalID)
				tc.mutate(&auth)
				out, err := t07AuthAgent(t, mgr).ConfirmProposal(context.Background(), "user-a", callerChat, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", auth)
				if tc.wantErrIs != nil {
					require.ErrorIs(t, err, tc.wantErrIs)
					assert.Nil(t, out)
					assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", card.ProposalID), "rejected card stays pending")
					assert.Zero(t, t07CountStrategyByName(t, st, "user-a", name), "rejected card must create zero strategies")
					return
				}
				require.NoError(t, err)
				require.NotNil(t, out)
				assert.Equal(t, store.ProposalStatusConfirmed, t07ProposalStatus(t, st, "user-a", card.ProposalID))
				assert.Equal(t, int64(1), t07CountStrategyByName(t, st, "user-a", name))
			})
		}

		t.Run("nil telegram_message_id undelivered card cannot confirm", func(t *testing.T) {
			llm := &mockLLM{}
			mgr := newT07TestManager(t, st, llm)
			name := "Undelivered_" + uuid.NewString()[:8]
			card := t07DraftStrategyCard(t, mgr, llm, name)
			require.NoError(t, st.GormDB().Model(&store.ActionProposal{}).Where("id = ?", card.ProposalID).
				Update("telegram_message_id", nil).Error)
			auth := tgTestAuthWithoutDeliver(st, 1001, card.ProposalID, 888001)
			out, err := t07AuthAgent(t, mgr).ConfirmProposal(context.Background(), "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", auth)
			require.ErrorIs(t, err, ErrBindingChanged)
			assert.Nil(t, out)
			assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", card.ProposalID))
			assert.Zero(t, t07CountStrategyByName(t, st, "user-a", name))
		})

		t.Run("cancel enforces original card msgID and leaves pending on mismatch", func(t *testing.T) {
			llm := &mockLLM{}
			mgr := newT07TestManager(t, st, llm)
			card := t07DraftStrategyCard(t, mgr, llm, "CancelEnv_"+uuid.NewString()[:6])
			auth := tgTestAuth(st, 1001, card.ProposalID)
			bad := auth
			bad.MsgID += 10
			cres, err := t07AuthAgent(t, mgr).CancelProposal(context.Background(), "user-a", 1001, card.ProposalID, "zh", bad)
			require.ErrorIs(t, err, ErrBindingChanged)
			assert.Nil(t, cres)
			assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", card.ProposalID))

			okRes, okErr := t07AuthAgent(t, mgr).CancelProposal(context.Background(), "user-a", 1001, card.ProposalID, "zh", auth)
			require.NoError(t, okErr)
			require.NotNil(t, okRes)
			assert.Equal(t, store.ProposalStatusCancelled, t07ProposalStatus(t, st, "user-a", card.ProposalID))
		})

		t.Run("cross user returns not found without card content", func(t *testing.T) {
			llm := &mockLLM{}
			mgr := newT07TestManager(t, st, llm)
			secretTitle := "SecretStrategy_" + uuid.NewString()[:6]
			card := t07DraftStrategyCard(t, mgr, llm, secretTitle)
			auth := tgTestAuth(st, 1001, card.ProposalID)
			out, err := t07AuthAgent(t, mgr).ConfirmProposal(context.Background(), "user-b", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", auth)
			require.ErrorIs(t, err, store.ErrProposalNotFound)
			assert.Nil(t, out)
			assert.NotContains(t, err.Error(), secretTitle)
			assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", card.ProposalID))
		})

		t.Run("web card via telegram confirm and cancel refused", func(t *testing.T) {
			ctx := context.Background()
			webRow := &store.ActionProposal{
				ID: "prop_t07_web_" + uuid.NewString()[:8], UserID: "user-a", Channel: store.AgentTaskChannelWeb,
				SessionGeneration: 0, ObjectType: "strategy", ObjectID: "s-web-x",
				ActionKind: nofxiagent.ProposalActionStrategyCreate, ArgsJSON: `{}`,
				Options:   `[{"key":"confirm","label":"确认"},{"key":"cancel","label":"取消"}]`,
				ExpiresAt: time.Now().Add(5 * time.Minute).UnixMilli(),
			}
			require.NoError(t, st.ActionProposal().Create(ctx, webRow))
			llm := &mockLLM{}
			mgr := newT07TestManager(t, st, llm)
			a := t07AuthAgent(t, mgr)
			_, err := a.ConfirmProposal(ctx, "user-a", 1001, webRow.ID, nofxiagent.ProposalOptionConfirm, "", "zh", TelegramCardAuth{ChatID: 1001, ChatType: "private", SenderID: 1001})
			require.ErrorIs(t, err, ErrCrossChannelProposal)
			_, err = a.CancelProposal(ctx, "user-a", 1001, webRow.ID, "zh", TelegramCardAuth{ChatID: 1001, ChatType: "private", SenderID: 1001})
			require.ErrorIs(t, err, ErrCrossChannelProposal)
			assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", webRow.ID))
		})
	})
}

func tgTestAuthWithoutDeliver(st *store.Store, chatID int64, proposalID string, fallbackMsgID int64) TelegramCardAuth {
	a := tgTestAuth(st, chatID, proposalID)
	a.MsgID = fallbackMsgID
	return a
}

func newT07TestManager(t *testing.T, st *store.Store, llm *mockLLM, opts ...ManagerOption) *Manager {
	t.Helper()
	base := []ManagerOption{
		WithStore(st),
		WithBotSelfID(testBotSelfID),
		WithLangFunc(func() string { return "zh" }),
		WithEquityFetcher(func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
			return 1000, 1000, 100000, nil
		}),
	}
	mgr := NewManager(0, "tok", "alice@example.com", "user-a", mockGetLLM(llm), append(base, opts...)...)
	SetTaskSubmitterFactory(func(a *Agent) TaskSubmitter {
		return newTestHarnessSubmitter(t, a)
	})
	t.Cleanup(func() { SetTaskSubmitterFactory(nil) })
	return mgr
}

func t07AuthAgent(t *testing.T, m *Manager) *Agent {
	t.Helper()
	a, _ := m.getOrCreate(1001)
	a.SetBotSelfID(testBotSelfID)
	return a
}

func TestT07UnbindRebindRejectsPendingAndTerminalCardReplays(t *testing.T) {
	openT07TelegramDualStore(t, "t07-unbind-rebind", func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		seedT07TelegramBound(t, st, "user-a", 1001, 1001)
		llm := &mockLLM{}
		mgr := newT07TestManager(t, st, llm)
		a := t07AuthAgent(t, mgr)

		pendName := "PendOld_" + uuid.NewString()[:6]
		pendCard := t07DraftStrategyCard(t, mgr, llm, pendName)
		confCard := t07DraftStrategyCard(t, mgr, llm, "ConfOld_"+uuid.NewString()[:6])
		_, err := a.ConfirmProposal(ctx, "user-a", 1001, confCard.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, confCard.ProposalID))
		require.NoError(t, err)

		require.NoError(t, st.TelegramConfig().Unbind())
		// Immediately after Unbind, old button clicks are refused with no card payload returned.
		outU, errU := a.ConfirmProposal(ctx, "user-a", 1001, pendCard.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, pendCard.ProposalID))
		require.Error(t, errU)
		assert.Nil(t, outU)

		// Rebind to the SAME chat and SAME sender without any sleep.
		raw, _, err := st.TelegramConfig().IssueBindToken("user-a")
		require.NoError(t, err)
		require.NoError(t, st.TelegramConfig().ConsumeBindToken(raw, "user-a", 1001, 1001, "alice"))
		cfg, err := st.TelegramConfig().Get()
		require.NoError(t, err)
		require.NotNil(t, cfg.BoundSenderID)

		// Old pending card refused after rebind to same sender.
		pendAuth := tgTestAuth(st, 1001, pendCard.ProposalID)
		outP, errP := a.ConfirmProposal(ctx, "user-a", 1001, pendCard.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", pendAuth)
		require.ErrorIs(t, errP, ErrBindingChanged)
		assert.Nil(t, outP)
		assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", pendCard.ProposalID))

		// Old already-confirmed card replay after rebind is ALSO refused (no original result leak).
		confAuth := tgTestAuth(st, 1001, confCard.ProposalID)
		outC, errC := a.ConfirmProposal(ctx, "user-a", 1001, confCard.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", confAuth)
		require.Error(t, errC, "terminal card replay after unbind+rebind must be rejected, not return card result")
		assert.Nil(t, outC)
		assert.Zero(t, t07CountStrategyByName(t, st, "user-a", pendName))
	})
}

func TestT07OrdinaryReplySpecialOptionMatrixAndButtonControl(t *testing.T) {
	openT07TelegramDualStore(t, "t07-special-options", func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		seedT07TelegramBound(t, st, "user-a", 1001, 1001)
		require.NoError(t, st.AIModel().Create("user-a", "model-1", "DeepSeek", "deepseek", true, "model-key-for-test-only", ""))
		require.NoError(t, st.GormDB().Where("id = ?", "ex-1").FirstOrCreate(&store.Exchange{
			ID: "ex-1", UserID: "user-a", Name: "Gate Main", AccountName: "Gate Main",
			Type: "cex", ExchangeType: "gate", Enabled: true, AccountKey: "acct-gate-t07",
			APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
		}).Error)

		// 1. confirm_large card: ordinary reply cannot confirm; explicit button confirm_large can.
		execCalls := int64(0)
		var execMu sync.Mutex
		llm := &mockLLM{}
		mgr := newT07TestManager(t, st, llm,
			WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _, _, _ string, spec ManualTradeSpec) (map[string]any, error) {
				execMu.Lock()
				defer execMu.Unlock()
				atomic.AddInt64(&execCalls, 1)
				return map[string]any{"stage": "sent", "symbol": spec.Symbol}, nil
			})),
		)
		llm.responses = []*mcp.LLMResponse{
			fnCall("m-large", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-1","notional_usd":250,"stop_loss":90000,"take_profit":105000}`),
			textReply("大额确认卡已生成"),
		}
		llm.calls = 0
		out := mgr.RunWithHooks(ctx, 1001, "开多 250U", RunHooks{})
		require.Len(t, out.DraftedProposals, 1)
		largeCard := out.DraftedProposals[0]
		_ = tgTestDeliverRow(st, largeCard.ProposalID)
		a := t07AuthAgent(t, mgr)

		ordAuth := tgTestAuth(st, 1001, largeCard.ProposalID)
		ordAuth.OrdinaryReply = true
		ordAuth.IsCallback = false
		_, err := a.ConfirmProposal(ctx, "user-a", 1001, largeCard.ProposalID, nofxiagent.ProposalOptionConfirmLarge, "", "zh", ordAuth)
		require.ErrorIs(t, err, ErrSpecialOptionRequiresButton, "ordinary reply must never pass confirm_large")
		assert.Equal(t, int64(0), atomic.LoadInt64(&execCalls))

		msg, _, hErr := mgr.HandleCardReply(ctx, 1001, "user-a", largeCard.ProposalID, "confirm", "zh", ordAuth)
		require.Error(t, hErr, "HandleCardReply narrow confirm on large-only card must refuse")
		require.ErrorIs(t, hErr, ErrSpecialOptionRequiresButton)
		assert.NotEmpty(t, msg)
		assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", largeCard.ProposalID))
		assert.Equal(t, int64(0), atomic.LoadInt64(&execCalls))

		// Explicit button with confirm_large option on original card succeeds once.
		btnOut, btnErr := a.ConfirmProposal(ctx, "user-a", 1001, largeCard.ProposalID, nofxiagent.ProposalOptionConfirmLarge, "", "zh", tgTestAuth(st, 1001, largeCard.ProposalID))
		require.NoError(t, btnErr)
		require.NotNil(t, btnOut)
		assert.Equal(t, int64(1), atomic.LoadInt64(&execCalls))

		// 2. Shared strategy card: ordinary reply cannot choose apply_shared / fork_for_trader; buttons can.
		cfgJSON := mustJSON(t, store.GetDefaultStrategyConfig("zh"))
		sid := "s-t07-sh-" + uuid.NewString()[:6]
		require.NoError(t, st.Strategy().Create(&store.Strategy{ID: sid, UserID: "user-a", Name: "SharedBase_" + sid, Version: 1, Config: cfgJSON}))
		t1ID, t2ID := "t-alpha-"+sid, "t-zeta-"+sid
		require.NoError(t, st.Trader().Create(&store.Trader{ID: t1ID, UserID: "user-a", Name: "Alpha", AIModelID: "model-1", ExchangeID: "ex-1", StrategyID: sid, DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped}))
		require.NoError(t, st.Trader().Create(&store.Trader{ID: t2ID, UserID: "user-a", Name: "Zeta", AIModelID: "model-1", ExchangeID: "ex-1", StrategyID: sid, DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped}))

		llmShared := &mockLLM{responses: []*mcp.LLMResponse{
			fnCall("sh-1", "draft_strategy_action", fmt.Sprintf(`{"action":"update","strategy_id":%q,"description":"changed"}`, sid)),
			textReply("共用策略卡已生成"),
		}}
		mgrShared := newT07TestManager(t, st, llmShared)
		outS := mgrShared.RunWithHooks(ctx, 1001, "修改共用策略", RunHooks{})
		require.Len(t, outS.DraftedProposals, 1)
		shCard := outS.DraftedProposals[0]
		_ = tgTestDeliverRow(st, shCard.ProposalID)

		for _, opt := range []string{nofxiagent.ProposalOptionApplyShared, nofxiagent.ProposalOptionForkForTrader} {
			badAuth := tgTestAuth(st, 1001, shCard.ProposalID)
			badAuth.OrdinaryReply = true
			badAuth.IsCallback = false
			_, oErr := a.ConfirmProposal(ctx, "user-a", 1001, shCard.ProposalID, opt, "", "zh", badAuth)
			require.ErrorIs(t, oErr, ErrSpecialOptionRequiresButton, "ordinary reply must not select %s", opt)
		}
		// Narrow reply confirm on shared-only card also refused without side effects.
		_, _, rErr := mgrShared.HandleCardReply(ctx, 1001, "user-a", shCard.ProposalID, "confirm", "zh", tgTestAuth(st, 1001, shCard.ProposalID))
		require.ErrorIs(t, rErr, ErrSpecialOptionRequiresButton)
		assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", shCard.ProposalID))
		tr1Before, err := st.Trader().GetByID(t1ID)
		require.NoError(t, err)
		assert.Equal(t, sid, tr1Before.StrategyID)

		// Explicit fork_for_trader button selects target first; target button confirms only that target.
		_, _, pickErr := mgrShared.HandleCallback(ctx, 1001, "user-a", shCard.ProposalID, nofxiagent.ProposalOptionForkForTrader, "zh", tgTestAuth(st, 1001, shCard.ProposalID))
		require.NoError(t, pickErr)
		assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", shCard.ProposalID), "fork target picker step must keep card pending")
		_, forkOut, forkErr := mgrShared.HandleCallback(ctx, 1001, "user-a", shCard.ProposalID, "fork_target:0", "zh", tgTestAuth(st, 1001, shCard.ProposalID))
		require.NoError(t, forkErr)
		require.NotNil(t, forkOut)
		tr1After, err := st.Trader().GetByID(t1ID)
		require.NoError(t, err)
		assert.NotEqual(t, sid, tr1After.StrategyID, "fork button switches target trader to forked strategy")
		tr2After, err := st.Trader().GetByID(t2ID)
		require.NoError(t, err)
		assert.Equal(t, sid, tr2After.StrategyID, "fork button leaves other trader on original strategy")
	})
}

func TestT07TextDirectivesListOnlyNoExecutionNoLLMNoTask(t *testing.T) {
	openT07TelegramDualStore(t, "t07-text-list-only", func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		seedT07TelegramBound(t, st, "user-a", 1001, 1001)
		llm := &mockLLM{responses: []*mcp.LLMResponse{
			fnCall("d1", "draft_strategy_action", `{"action":"create","name":"KeepPendingT07"}`),
			textReply("草案已生成"),
		}}
		mgr := newT07TestManager(t, st, llm)
		draftOut := mgr.RunWithHooks(ctx, 1001, "起草 KeepPendingT07", RunHooks{})
		require.Len(t, draftOut.DraftedProposals, 1)
		validCard := draftOut.DraftedProposals[0]
		_ = tgTestDeliverRow(st, validCard.ProposalID)

		expRow := &store.ActionProposal{
			ID: "prop_t07_exp_" + uuid.NewString()[:8], UserID: "user-a", Channel: ChannelTelegram,
			SessionGeneration: validCard.SessionGeneration, ObjectType: "strategy", ObjectID: "strat-exp",
			ActionKind: nofxiagent.ProposalActionStrategyCreate, ArgsJSON: `{}`,
			Options: `[{"key":"confirm","label":"确认"}]`, ExpiresAt: time.Now().Add(-time.Minute).UnixMilli(),
		}
		require.NoError(t, st.ActionProposal().Create(ctx, expRow))
		require.NoError(t, st.GormDB().Model(&store.ActionProposal{}).Where("id = ?", expRow.ID).Updates(map[string]any{
			"status": store.ProposalStatusExpired, "telegram_message_id": int64(777123),
		}).Error)

		var tasksBefore int64
		require.NoError(t, st.GormDB().Model(&store.AgentTask{}).Where("user_id = ? AND channel = ?", "user-a", ChannelTelegram).Count(&tasksBefore).Error)

		texts := []string{"确认", "confirm", "confirm。", "prop_0123456789abcdef", "确认 prop_0123456789abcdef", "取消 prop_0123456789abcdef", "取消"}
		for _, text := range texts {
			t.Run("directive_"+uuid.NewString()[:4], func(t *testing.T) {
				freshCard := t07DraftStrategyCard(t, mgr, llm, "FreshPend_"+uuid.NewString()[:6])
				var tBefore int64
				require.NoError(t, st.GormDB().Model(&store.AgentTask{}).Where("user_id = ? AND channel = ?", "user-a", ChannelTelegram).Count(&tBefore).Error)
				callsBefore := llm.calls
				out := mgr.RunWithHooks(ctx, 1001, text, RunHooks{})
				assert.Nil(t, out.ConfirmOutcome, "text %q must not produce a confirm/cancel outcome", text)
				assert.Equal(t, "", out.TaskID, "text %q must not create an agent task", text)
				assert.Empty(t, out.DraftedProposals)
				assert.NotEmpty(t, out.Reply)
				assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", freshCard.ProposalID), "remaining card untouched by %q", text)
				assert.Equal(t, store.ProposalStatusExpired, t07ProposalStatus(t, st, "user-a", expRow.ID))
				assert.Equal(t, callsBefore, llm.calls, "list-only directives must not invoke LLM")
				var tAfter int64
				require.NoError(t, st.GormDB().Model(&store.AgentTask{}).Where("user_id = ? AND channel = ?", "user-a", ChannelTelegram).Count(&tAfter).Error)
				assert.Equal(t, tBefore, tAfter, "no agent_tasks rows created for directives")
			})
		}
		_ = tasksBefore

		// Normal business question containing "确认" is NOT a standalone directive (C4).
		qCard := t07DraftStrategyCard(t, mgr, llm, "BizQ_"+uuid.NewString()[:6])
		llm.responses = []*mcp.LLMResponse{textReply("当前未查到止损设置")}
		llm.calls = 0
		outQ := mgr.RunWithHooks(ctx, 1001, "帮我确认一下 ETH 止损在不在", RunHooks{})
		assert.NotEmpty(t, outQ.Reply)
		assert.GreaterOrEqual(t, llm.calls, 1, "normal business question still reaches model path")
		assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", qCard.ProposalID), "business question never confirms card")
	})
}

func TestT07FirstFailureCallbackSafeErrorAndFailedIdempotency(t *testing.T) {
	openT07TelegramDualStore(t, "t07-fail-safe", func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		seedT07TelegramBound(t, st, "user-a", 1001, 1001)
		require.NoError(t, st.AIModel().Create("user-a", "model-1", "DeepSeek", "deepseek", true, "model-key-for-test-only", ""))
		require.NoError(t, st.GormDB().Where("id = ?", "ex-1").FirstOrCreate(&store.Exchange{
			ID: "ex-1", UserID: "user-a", Name: "Gate Main", AccountName: "Gate Main",
			Type: "cex", ExchangeType: "gate", Enabled: true, AccountKey: "acct-gate-t07",
			APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
		}).Error)

		const marker = "RAW_MARKER_7f3a9c_UNSAFE_DETAIL"
		var execCalls atomic.Int64
		llm := &mockLLM{responses: []*mcp.LLMResponse{
			fnCall("t1", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-1","notional_usd":100,"stop_loss":90000,"take_profit":105000}`),
			textReply("确认卡已生成"),
		}}
		mgr := newT07TestManager(t, st, llm,
			WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _, _, _ string, _ ManualTradeSpec) (map[string]any, error) {
				execCalls.Add(1)
				return nil, errors.New(marker + " upstream tcp 10.0.0.1")
			})),
		)
		out := mgr.RunWithHooks(ctx, 1001, "开多", RunHooks{})
		require.Len(t, out.DraftedProposals, 1)
		card := out.DraftedProposals[0]
		_ = tgTestDeliverRow(st, card.ProposalID)
		auth := tgTestAuth(st, 1001, card.ProposalID)
		a := t07AuthAgent(t, mgr)

		// FIRST failure callback reply must contain zero raw err.Error() text.
		msg1, out1, err1 := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", auth)
		require.Error(t, err1)
		assert.Nil(t, out1)
		assert.NotContains(t, msg1, marker, "first failed Telegram callback must not leak raw err.Error()")
		assert.Equal(t, store.ProposalStatusFailed, t07ProposalStatus(t, st, "user-a", card.ProposalID))

		// Repeat button click on failed card is idempotent failure with clean DisplayText.
		msg2, out2, err2 := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", auth)
		require.NoError(t, err2)
		require.NotNil(t, out2)
		require.NotNil(t, out2.Result)
		assert.True(t, out2.Result.AlreadyProcessed)
		assert.Equal(t, nofxiagent.ProposalStatusFailed, out2.Result.Status)
		assert.NotContains(t, msg2, marker)
		assert.Equal(t, int64(1), execCalls.Load(), "failed repeat must not re-dispatch trade")

		// Forged replay on failed card is refused, never returns stored failure/card details.
		forged := auth
		forged.MsgID += 99
		outF, errF := a.ConfirmProposal(ctx, "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", forged)
		require.ErrorIs(t, errF, ErrBindingChanged)
		assert.Nil(t, outF)

		// formatProposalErr default branch never appends err.Error().
		fmsg, _ := formatProposalErr(errors.New("boom "+marker), "en")
		assert.NotContains(t, fmsg, marker)
	})
}

func TestT07InTxCardAuthValidatorChecksLiveDBState(t *testing.T) {
	openT07TelegramDualStore(t, "t07-intx-validator", func(t *testing.T, st *store.Store) {
		ctx := context.Background()
		seedT07TelegramBound(t, st, "user-a", 1001, 1001)
		llm := &mockLLM{}
		mgr := newT07TestManager(t, st, llm)
		card := t07DraftStrategyCard(t, mgr, llm, "InTxCard_"+uuid.NewString()[:6])
		auth := tgTestAuth(st, 1001, card.ProposalID)

		// Binding changes after outer pre-check but before store arbitration TX runs.
		newSender := int64(5555)
		require.NoError(t, st.GormDB().Model(&store.TelegramConfig{}).Where("id = 1").Update("bound_sender_id", newSender).Error)

		a := t07AuthAgent(t, mgr)
		validator := a.cardAuthTxValidator("user-a", 1001, auth, false)
		_, err := st.ActionProposal().Cancel(ctx, "user-a", card.ProposalID, time.Now().UTC(), store.WithProposalTxValidation(validator))
		require.ErrorIs(t, err, ErrBindingChanged, "in-TX validator must read live telegram_configs inside arbitration TX")
		assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", card.ProposalID), "failed TX validator rolls back with 0 row mutations")

		// Ordinary reply special option rejection inside TX validator.
		row, err := st.ActionProposal().GetForUser(ctx, "user-a", card.ProposalID)
		require.NoError(t, err)
		require.NoError(t, st.GormDB().Model(&store.ActionProposal{}).Where("id = ?", row.ID).
			Update("options", `[{"key":"apply_shared","label":"全部修改"},{"key":"cancel","label":"取消"}]`).Error)
		require.NoError(t, st.GormDB().Model(&store.TelegramConfig{}).Where("id = 1").Update("bound_sender_id", int64(1001)).Error)
		ordAuth := auth
		ordAuth.OrdinaryReply = true
		err = st.GormDB().Transaction(func(tx *gorm.DB) error {
			var fresh store.ActionProposal
			if qerr := tx.Where("id = ?", row.ID).First(&fresh).Error; qerr != nil {
				return qerr
			}
			return a.cardAuthTxValidator("user-a", 1001, ordAuth, true)(tx, &fresh)
		})
		require.ErrorIs(t, err, ErrSpecialOptionRequiresButton, "in-TX validator enforces ordinary reply special option block")
	})
}
