package agent

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/mcp"
	"nofx/store"
)

func g07SeedShared3(t *testing.T, st *store.Store) (sid, tA, tB, tC string) {
	t.Helper()
	seedT07TelegramBound(t, st, "user-a", 1001, 1001)
	require.NoError(t, st.AIModel().Create("user-a", "model-1", "DeepSeek", "deepseek", true, "model-key-for-test-only", ""))
	require.NoError(t, st.GormDB().Where("id = ?", "ex-1").FirstOrCreate(&store.Exchange{
		ID: "ex-1", UserID: "user-a", Name: "Gate Main", AccountName: "Gate Main",
		Type: "cex", ExchangeType: "gate", Enabled: true, AccountKey: "acct-gate-g07",
		APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)
	sid = "s-g07-" + uuid.NewString()[:8]
	cfgJSON := mustJSON(t, store.GetDefaultStrategyConfig("zh"))
	require.NoError(t, st.Strategy().Create(&store.Strategy{ID: sid, UserID: "user-a", Name: "SharedG07_" + sid, Version: 1, Config: cfgJSON}))
	tA, tB, tC = "t-a-"+sid, "t-b-"+sid, "t-c-"+sid
	for _, tc := range []struct{ id, name string }{{tA, "Alpha"}, {tB, "Beta"}, {tC, "Gamma"}} {
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: tc.id, UserID: "user-a", Name: tc.name, AIModelID: "model-1", ExchangeID: "ex-1",
			StrategyID: sid, DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
		}))
	}
	return sid, tA, tB, tC
}

func g07DraftSharedUpdate(t *testing.T, mgr *Manager, llm *mockLLM, sid string) nofxiagent.ActionProposal {
	t.Helper()
	llm.responses = []*mcp.LLMResponse{
		fnCall("g07-"+uuid.NewString()[:6], "draft_strategy_action", fmt.Sprintf(`{"action":"update","strategy_id":%q,"description":"g07 updated desc"}`, sid)),
		textReply("草案已生成"),
	}
	llm.calls = 0
	out := mgr.RunWithHooks(context.Background(), 1001, "修改共享策略", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	card := out.DraftedProposals[0]
	_ = tgTestDeliverRow(mgr.st, card.ProposalID)
	return card
}

func g07StrategyCount(t *testing.T, st *store.Store, userID string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, st.GormDB().Model(&store.Strategy{}).Where("user_id = ?", userID).Count(&n).Error)
	return n
}

func TestStaticFixG07ForkTargetShortCodeStrictFormat(t *testing.T) {
	for _, opt := range []string{"fork_target:01", "fork_target:-1", "fork_target:abc", "fork_target:1000", "fork_target:"} {
		assert.Empty(t, shortOptionCode(opt), "non-canonical option must not get short code: %q", opt)
		_, err := EncodeCallbackData("prop_abc", opt)
		assert.Error(t, err, "EncodeCallbackData must reject %q", opt)
	}
	for _, code := range []string{"fk01", "fk-1", "fkabc", "fk100", "fkx"} {
		assert.Empty(t, expandOptionCode(code), "non-canonical short code must not expand: %q", code)
		_, _, ok := DecodeCallbackData("tgp:prop_abc:" + code)
		assert.False(t, ok, "DecodeCallbackData must reject code %q", code)
	}
	existing := map[string]string{"ok": "confirm", "lg": "confirm_large", "sh": "apply_shared", "fk": "fork_for_trader", "no": "cancel"}
	for code, want := range existing {
		assert.Equal(t, want, expandOptionCode(code))
	}
	seenCodes := map[string]bool{}
	for i := 0; i < 100; i++ {
		opt := fmt.Sprintf("fork_target:%d", i)
		code := shortOptionCode(opt)
		require.NotEmpty(t, code, "shortOptionCode must support %s", opt)
		assert.Equal(t, opt, expandOptionCode(code))
		_, dup := seenCodes[code]
		assert.False(t, dup)
		seenCodes[code] = true
		for oldCode := range existing {
			assert.NotEqual(t, oldCode, code)
		}
		data, err := EncodeCallbackData("prop_0123456789abcdef", opt)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(data), 64)
		pid, gotOpt, ok := DecodeCallbackData(data)
		require.True(t, ok)
		assert.Equal(t, "prop_0123456789abcdef", pid)
		assert.Equal(t, opt, gotOpt)
	}
}

func TestStaticFixG07DraftAndDirectEmptyTarget(t *testing.T) {
	openT07TelegramDualStore(t, "g07-direct-empty", func(t *testing.T, st *store.Store) {
		sid, tA, _, _ := g07SeedShared3(t, st)
		llm := &mockLLM{}
		mgr := newT07TestManager(t, st, llm)
		a := t07AuthAgent(t, mgr)
		card := g07DraftSharedUpdate(t, mgr, llm, sid)
		ctx := context.Background()

		var forkOpt *nofxiagent.ProposalOption
		for i := range card.Options {
			if card.Options[i].Key == nofxiagent.ProposalOptionForkForTrader {
				forkOpt = &card.Options[i]
			}
		}
		require.NotNil(t, forkOpt)
		assert.Empty(t, forkOpt.TargetTraderID, "fork option must not prebind affected[0] TraderID")
		assert.Empty(t, forkOpt.TargetTraderName, "fork option must not prebind affected[0] TraderName")

		count0 := g07StrategyCount(t, st, "user-a")
		_, err := a.ConfirmProposal(ctx, "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionForkForTrader, "", "zh", tgTestAuth(st, 1001, card.ProposalID))
		require.ErrorIs(t, err, store.ErrProposalInvalidOption, "direct confirm with empty targetTraderID must be rejected")
		assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", card.ProposalID))
		assert.Equal(t, count0, g07StrategyCount(t, st, "user-a"), "rejected empty-target confirm must create zero strategies")
		trA, trErr := st.Trader().GetByID(tA)
		require.NoError(t, trErr)
		assert.Equal(t, sid, trA.StrategyID)
	})
}

func TestStaticFixG07ManagerTwoStepAndInvalidTargets(t *testing.T) {
	openT07TelegramDualStore(t, "g07-mgr-twostep", func(t *testing.T, st *store.Store) {
		sid, tA, tB, tC := g07SeedShared3(t, st)
		llm := &mockLLM{}
		mgr := newT07TestManager(t, st, llm)
		card := g07DraftSharedUpdate(t, mgr, llm, sid)
		ctx := context.Background()
		count0 := g07StrategyCount(t, st, "user-a")

		for _, badOpt := range []string{"fork_target:3", "fork_target:99", "fork_target:-1", "fork_target:01", "fork_target:abc", "fork_target:1000"} {
			_, _, err := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID, badOpt, "zh", tgTestAuth(st, 1001, card.ProposalID))
			assert.Error(t, err, "invalid target option %s must be rejected", badOpt)
		}
		assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", card.ProposalID))

		auth0 := tgTestAuth(st, 1001, card.ProposalID)
		attacks := []func(*TelegramCardAuth){
			func(a *TelegramCardAuth) { a.SenderID = 2002 },
			func(a *TelegramCardAuth) { a.MsgID += 9 },
			func(a *TelegramCardAuth) { a.BotSelfID = 999999 },
			func(a *TelegramCardAuth) { a.MsgSenderID = 1001 },
		}
		for i, mut := range attacks {
			badAuth := auth0
			mut(&badAuth)
			_, _, err := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID, "fork_target:1", "zh", badAuth)
			assert.ErrorIs(t, err, ErrBindingChanged, "envelope attack #%d on target button must fail envelope", i)
		}
		ordAuth := auth0
		ordAuth.OrdinaryReply = true
		ordAuth.IsCallback = false
		_, _, ordErr := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID, nofxiagent.ProposalOptionForkForTrader, "zh", ordAuth)
		assert.ErrorIs(t, ordErr, ErrSpecialOptionRequiresButton)

		assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", card.ProposalID))
		assert.Equal(t, count0, g07StrategyCount(t, st, "user-a"))

		_, _, step1Err := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID, nofxiagent.ProposalOptionForkForTrader, "zh", tgTestAuth(st, 1001, card.ProposalID))
		require.NoError(t, step1Err)
		assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", card.ProposalID), "step 1 must keep card pending")
		assert.Equal(t, count0, g07StrategyCount(t, st, "user-a"), "step 1 must create zero strategies")

		origBefore, err := st.Strategy().Get("user-a", sid)
		require.NoError(t, err)
		_, forkOut, step2Err := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID, "fork_target:1", "zh", tgTestAuth(st, 1001, card.ProposalID))
		require.NoError(t, step2Err)
		require.NotNil(t, forkOut)
		assert.Equal(t, store.ProposalStatusConfirmed, t07ProposalStatus(t, st, "user-a", card.ProposalID))

		trA, err := st.Trader().GetByID(tA)
		require.NoError(t, err)
		trB, err := st.Trader().GetByID(tB)
		require.NoError(t, err)
		trC, err := st.Trader().GetByID(tC)
		require.NoError(t, err)
		assert.Equal(t, sid, trA.StrategyID, "unselected trader A must stay on original strategy")
		assert.Equal(t, sid, trC.StrategyID, "unselected trader C must stay on original strategy")
		require.NotEqual(t, sid, trB.StrategyID, "selected trader B must switch to forked strategy")
		forkStrat, err := st.Strategy().Get("user-a", trB.StrategyID)
		require.NoError(t, err)
		assert.Equal(t, "g07 updated desc", forkStrat.Description)
		origAfter, err := st.Strategy().Get("user-a", sid)
		require.NoError(t, err)
		assert.Equal(t, origBefore.Config, origAfter.Config)
		assert.Equal(t, origBefore.Version, origAfter.Version)
	})
}
