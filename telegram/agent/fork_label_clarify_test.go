package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/store"
)

type forkLabelExSpec struct {
	id, name, accountName string
	testnet               bool
}

type forkLabelTraderSpec struct {
	id, name, exID string
}

func seedForkLabelShared(t *testing.T, st *store.Store, exs []forkLabelExSpec, trs []forkLabelTraderSpec) (string, []string) {
	t.Helper()
	seedT07TelegramBound(t, st, "user-a", 1001, 1001)
	require.NoError(t, st.AIModel().Create("user-a", "model-1", "DeepSeek", "deepseek", true, "model-key-for-test-only", ""))
	for _, ex := range exs {
		require.NoError(t, st.GormDB().Create(&store.Exchange{
			ID: ex.id, UserID: "user-a", Name: ex.name, AccountName: ex.accountName,
			Type: "cex", ExchangeType: "gate", Enabled: true, Testnet: ex.testnet,
			APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
		}).Error)
		require.NoError(t, st.GormDB().Model(&store.Exchange{}).Where("id = ?", ex.id).
			Updates(map[string]any{"account_name": ex.accountName, "testnet": ex.testnet}).Error)
	}
	sid := "s-fl-" + uuid.NewString()[:8]
	cfgJSON := mustJSON(t, store.GetDefaultStrategyConfig("zh"))
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: sid, UserID: "user-a", Name: "SharedFL_" + sid, Version: 1, Config: cfgJSON,
	}))
	ids := make([]string, 0, len(trs))
	for _, tr := range trs {
		id := tr.id + "-" + sid
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: id, UserID: "user-a", Name: tr.name, AIModelID: "model-1", ExchangeID: tr.exID,
			StrategyID: sid, DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
		}))
		ids = append(ids, id)
	}
	return sid, ids
}

func assertForkLabelUntouched(t *testing.T, st *store.Store, sid string, trIDs []string, count0 int64, cardID string) {
	t.Helper()
	assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, st, "user-a", cardID))
	assert.Equal(t, count0, g07StrategyCount(t, st, "user-a"))
	for _, id := range trIDs {
		tr, err := st.Trader().GetByID(id)
		require.NoError(t, err)
		assert.Equal(t, sid, tr.StrategyID)
	}
}

func assertForkLabelsPairwiseDistinct(t *testing.T, buttons []ProposalTargetButton) {
	t.Helper()
	seen := map[string]bool{}
	for _, b := range buttons {
		require.NotEmpty(t, b.Text)
		require.False(t, seen[b.Text], "labels must be pairwise distinct, got duplicate %q", b.Text)
		seen[b.Text] = true
	}
}

func assertZhClarifyMsg(t *testing.T, msg string) {
	t.Helper()
	require.NotEmpty(t, msg)
	assert.True(t, strings.Contains(msg, "改名") || strings.Contains(msg, "名称") || strings.Contains(msg, "账户别名"),
		"clarification must explain rename/account alias: %q", msg)
	assert.Less(t, len([]rune(msg)), 180, "toast reply must fit 180-rune toast limit without truncation")
}

func TestStaticFixForkAmbiguousSameNameSameExchangeClarifies(t *testing.T) {
	openT07TelegramDualStore(t, "fl-ambiguous", func(t *testing.T, st *store.Store) {
		sid, ids := seedForkLabelShared(t, st,
			[]forkLabelExSpec{{id: "ex-gm-same", name: "Gate Main", accountName: "", testnet: false}},
			[]forkLabelTraderSpec{
				{id: "t-a1", name: "Alpha", exID: "ex-gm-same"},
				{id: "t-a2", name: "Alpha", exID: "ex-gm-same"},
				{id: "t-g", name: "Gamma", exID: "ex-gm-same"},
			})
		ctx := context.Background()
		llm := &mockLLM{}
		mgr := newT07TestManager(t, st, llm)
		count0 := g07StrategyCount(t, st, "user-a")

		t.Run("step1_zh_refuses_colliding_labels", func(t *testing.T) {
			card := g07DraftSharedUpdate(t, mgr, llm, sid)
			msg, out, err := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID,
				nofxiagent.ProposalOptionForkForTrader, "zh", tgTestAuth(st, 1001, card.ProposalID))
			require.Error(t, err, "step 1 must refuse indistinguishable fork target labels")
			assertZhClarifyMsg(t, msg)
			if out != nil {
				assert.Empty(t, out.TargetButtons, "ambiguous step 1 must not expose clickable fork buttons")
			}
			assertForkLabelUntouched(t, st, sid, ids, count0, card.ProposalID)
		})

		t.Run("step2_forged_indices_refused", func(t *testing.T) {
			card := g07DraftSharedUpdate(t, mgr, llm, sid)
			for _, opt := range []string{"fork_target:0", "fork_target:1"} {
				msg, out, err := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID,
					opt, "zh", tgTestAuth(st, 1001, card.ProposalID))
				require.Error(t, err, "step 2 forged callback %s must be refused on ambiguous card", opt)
				assertZhClarifyMsg(t, msg)
				if out != nil {
					assert.Empty(t, out.TargetButtons)
				}
				assertForkLabelUntouched(t, st, sid, ids, count0, card.ProposalID)
			}
		})

		t.Run("step1_and_step2_en_refuse", func(t *testing.T) {
			card := g07DraftSharedUpdate(t, mgr, llm, sid)
			msg1, out1, err1 := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID,
				nofxiagent.ProposalOptionForkForTrader, "en", tgTestAuth(st, 1001, card.ProposalID))
			require.Error(t, err1)
			assert.Contains(t, strings.ToLower(msg1), "rename")
			assert.Contains(t, strings.ToLower(msg1), "account alias")
			assert.Less(t, len([]rune(msg1)), 180)
			if out1 != nil {
				assert.Empty(t, out1.TargetButtons)
			}
			assertForkLabelUntouched(t, st, sid, ids, count0, card.ProposalID)

			msg2, out2, err2 := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID,
				"fork_target:0", "en", tgTestAuth(st, 1001, card.ProposalID))
			require.Error(t, err2)
			assert.Contains(t, strings.ToLower(msg2), "rename")
			assert.NotContains(t, msg2, "改名")
			if out2 != nil {
				assert.Empty(t, out2.TargetButtons)
			}
			assertForkLabelUntouched(t, st, sid, ids, count0, card.ProposalID)
		})
	})
}

func TestStaticFixForkLabelsDistinguishedByAccountAlias(t *testing.T) {
	openT07TelegramDualStore(t, "fl-alias", func(t *testing.T, st *store.Store) {
		sid, ids := seedForkLabelShared(t, st,
			[]forkLabelExSpec{
				{id: "ex-gm-main", name: "Gate Main", accountName: "主账户", testnet: false},
				{id: "ex-gm-sub", name: "Gate Main", accountName: "备用账户", testnet: false},
			},
			[]forkLabelTraderSpec{
				{id: "t-a1", name: "Alpha", exID: "ex-gm-main"},
				{id: "t-a2", name: "Alpha", exID: "ex-gm-sub"},
				{id: "t-g", name: "Gamma", exID: "ex-gm-main"},
			})
		ctx := context.Background()
		llm := &mockLLM{}
		mgr := newT07TestManager(t, st, llm)
		card := g07DraftSharedUpdate(t, mgr, llm, sid)
		count0 := g07StrategyCount(t, st, "user-a")

		_, out, err := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID,
			nofxiagent.ProposalOptionForkForTrader, "zh", tgTestAuth(st, 1001, card.ProposalID))
		require.NoError(t, err, "distinct account aliases must disambiguate Tier 1 labels without refusal")
		require.NotNil(t, out)
		require.Len(t, out.TargetButtons, 3)
		assertForkLabelsPairwiseDistinct(t, out.TargetButtons)

		subIdx := -1
		for i, b := range out.TargetButtons {
			assert.NotContains(t, b.Text, "ex-gm-", "label must not leak internal exchange IDs")
			for _, id := range ids {
				assert.NotContains(t, b.Text, id, "label must not leak trader IDs")
			}
			if strings.Contains(b.Text, "Alpha") && strings.Contains(b.Text, "备用账户") {
				subIdx = i
			}
		}
		require.Greater(t, subIdx, 0, "expected non-first alias button to select")
		pid, opt, ok := DecodeCallbackData(out.TargetButtons[subIdx].CallbackData)
		require.True(t, ok)
		require.Equal(t, card.ProposalID, pid)

		_, forkOut, step2Err := mgr.HandleCallback(ctx, 1001, "user-a", pid, opt,
			"zh", tgTestAuth(st, 1001, card.ProposalID))
		require.NoError(t, step2Err, "clicking disambiguated alias button must succeed")
		require.NotNil(t, forkOut)
		assert.Equal(t, store.ProposalStatusConfirmed, t07ProposalStatus(t, st, "user-a", card.ProposalID))
		assert.Equal(t, count0+1, g07StrategyCount(t, st, "user-a"))

		for i, id := range ids {
			tr, tErr := st.Trader().GetByID(id)
			require.NoError(t, tErr)
			if i != 1 {
				assert.Equal(t, sid, tr.StrategyID, "unselected trader %d must stay on original strategy", i)
				continue
			}
			require.NotEqual(t, sid, tr.StrategyID, "selected alias trader must switch strategy")
			forkStrat, sErr := st.Strategy().Get("user-a", tr.StrategyID)
			require.NoError(t, sErr)
			assert.Equal(t, "g07 updated desc", forkStrat.Description)
		}
	})
}

func TestStaticFixForkLabelsDistinguishedByTestnetFlag(t *testing.T) {
	openT07TelegramDualStore(t, "fl-testnet", func(t *testing.T, st *store.Store) {
		sid, ids := seedForkLabelShared(t, st,
			[]forkLabelExSpec{
				{id: "ex-gm-live", name: "Gate Main", accountName: "", testnet: false},
				{id: "ex-gm-test", name: "Gate Main", accountName: "", testnet: true},
			},
			[]forkLabelTraderSpec{
				{id: "t-a1", name: "Alpha", exID: "ex-gm-live"},
				{id: "t-a2", name: "Alpha", exID: "ex-gm-test"},
			})
		ctx := context.Background()
		llm := &mockLLM{}
		mgr := newT07TestManager(t, st, llm)
		card := g07DraftSharedUpdate(t, mgr, llm, sid)
		count0 := g07StrategyCount(t, st, "user-a")
		_, outZh, errZh := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID,
			nofxiagent.ProposalOptionForkForTrader, "zh", tgTestAuth(st, 1001, card.ProposalID))
		require.NoError(t, errZh, "Tier 2 testnet/live suffix must disambiguate same-name same-label traders")
		require.NotNil(t, outZh)
		require.Len(t, outZh.TargetButtons, 2)
		assertForkLabelsPairwiseDistinct(t, outZh.TargetButtons)
		assert.Contains(t, outZh.TargetButtons[0].Text, "实盘")
		assert.NotContains(t, outZh.TargetButtons[0].Text, "模拟盘")
		assert.Contains(t, outZh.TargetButtons[1].Text, "模拟盘")
		assert.Contains(t, outZh.TargetButtons[0].Text, "Gate Main")
		assert.Contains(t, outZh.TargetButtons[1].Text, "Gate Main")

		_, outEn, errEn := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID,
			nofxiagent.ProposalOptionForkForTrader, "en", tgTestAuth(st, 1001, card.ProposalID))
		require.NoError(t, errEn)
		require.NotNil(t, outEn)
		require.Len(t, outEn.TargetButtons, 2)
		assertForkLabelsPairwiseDistinct(t, outEn.TargetButtons)
		assert.Contains(t, outEn.TargetButtons[0].Text, "Live")
		assert.NotContains(t, outEn.TargetButtons[0].Text, "Testnet")
		assert.Contains(t, outEn.TargetButtons[1].Text, "Testnet")
		assert.NotContains(t, outEn.TargetButtons[1].Text, "实盘")
		pid, opt, ok := DecodeCallbackData(outZh.TargetButtons[1].CallbackData)
		require.True(t, ok)
		require.Equal(t, card.ProposalID, pid)

		_, forkOut, step2Err := mgr.HandleCallback(ctx, 1001, "user-a", pid, opt,
			"zh", tgTestAuth(st, 1001, card.ProposalID))
		require.NoError(t, step2Err, "selecting non-first testnet button must fork only that trader")
		require.NotNil(t, forkOut)
		assert.Equal(t, store.ProposalStatusConfirmed, t07ProposalStatus(t, st, "user-a", card.ProposalID))
		assert.Equal(t, count0+1, g07StrategyCount(t, st, "user-a"))
		trA, errA := st.Trader().GetByID(ids[0])
		require.NoError(t, errA)
		assert.Equal(t, sid, trA.StrategyID, "unselected live trader must stay on original strategy")
		trB, errB := st.Trader().GetByID(ids[1])
		require.NoError(t, errB)
		require.NotEqual(t, sid, trB.StrategyID)
		forkStrat, sErr := st.Strategy().Get("user-a", trB.StrategyID)
		require.NoError(t, sErr)
		assert.Equal(t, "g07 updated desc", forkStrat.Description)
	})
}

func TestStaticFixForkStaleButtonRefusedAfterLabelCollision(t *testing.T) {
	openT07TelegramDualStore(t, "fl-stale", func(t *testing.T, st *store.Store) {
		sid, ids := seedForkLabelShared(t, st,
			[]forkLabelExSpec{
				{id: "ex-st-1", name: "Gate Main", accountName: "主账户", testnet: false},
				{id: "ex-st-2", name: "Gate Main", accountName: "备用账户", testnet: false},
			},
			[]forkLabelTraderSpec{
				{id: "t-a1", name: "Alpha", exID: "ex-st-1"},
				{id: "t-a2", name: "Alpha", exID: "ex-st-2"},
			})
		ctx := context.Background()
		llm := &mockLLM{}
		mgr := newT07TestManager(t, st, llm)
		card := g07DraftSharedUpdate(t, mgr, llm, sid)
		count0 := g07StrategyCount(t, st, "user-a")

		_, out, err := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID,
			nofxiagent.ProposalOptionForkForTrader, "zh", tgTestAuth(st, 1001, card.ProposalID))
		require.NoError(t, err)
		require.NotNil(t, out)
		require.Len(t, out.TargetButtons, 2)
		assertForkLabelsPairwiseDistinct(t, out.TargetButtons)

		require.NoError(t, st.GormDB().Model(&store.Exchange{}).
			Where("id IN ?", []string{"ex-st-1", "ex-st-2"}).Update("account_name", "").Error)
		for _, opt := range []string{"fork_target:0", "fork_target:1"} {
			msg, out2, sErr := mgr.HandleCallback(ctx, 1001, "user-a", card.ProposalID,
				opt, "zh", tgTestAuth(st, 1001, card.ProposalID))
			require.Error(t, sErr, "stale button %s must be refused once labels collide", opt)
			assertZhClarifyMsg(t, msg)
			if out2 != nil {
				assert.Empty(t, out2.TargetButtons)
			}
			assertForkLabelUntouched(t, st, sid, ids, count0, card.ProposalID)
		}
	})
}
