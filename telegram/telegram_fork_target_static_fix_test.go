package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/mcp"
	"nofx/store"
	tgagent "nofx/telegram/agent"
)

func g07BotSeedShared(t *testing.T, st *store.Store) (sid, tA, tB, tC string) {
	t.Helper()
	t07SeedBotUser(t, st, "user-1", 1001, 1001, "zh")
	require.NoError(t, st.AIModel().Create("user-1", "m1", "DS", "deepseek", true, "sk-bot-model", ""))
	for _, ex := range []*store.Exchange{
		{ID: "ex-g07-a", UserID: "user-1", Name: "Gate A", AccountName: "Gate A", Type: "cex", ExchangeType: "gate", Enabled: true, AccountKey: "acct-g07-a", APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef"},
		{ID: "ex-g07-b", UserID: "user-1", Name: "Binance B", AccountName: "Binance B", Type: "cex", ExchangeType: "gate", Enabled: true, AccountKey: "acct-g07-b", APIKey: "fedcba9876543210fedcba9876543210", SecretKey: "fedcba9876543210fedcba9876543210"},
	} {
		require.NoError(t, st.GormDB().Create(ex).Error)
	}
	sid = "s-g07-bot-" + uuid.NewString()[:8]
	cfgRaw, err := json.Marshal(store.GetDefaultStrategyConfig("zh"))
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{ID: sid, UserID: "user-1", Name: "SharedG07", Version: 1, Config: string(cfgRaw)}))
	tA, tB, tC = "tr-g07-a", "tr-g07-b", "tr-g07-c"
	for _, tc := range []struct {
		id, name, exID string
	}{{tA, "Alpha", "ex-g07-a"}, {tB, "Beta", "ex-g07-b"}, {tC, "Gamma", "ex-g07-a"}} {
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: tc.id, UserID: "user-1", Name: tc.name, AIModelID: "m1", ExchangeID: tc.exID,
			StrategyID: sid, DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
		}))
	}
	return sid, tA, tB, tC
}

func g07BotDeliverForkCard(t *testing.T, st *store.Store, h *t07BotHandle, sid string) (*store.ActionProposal, int) {
	t.Helper()
	installTestBotHarness(t, h.llm, st)
	h.llm.set(
		botToolCall("c-"+uuid.NewString()[:6], "draft_strategy_action", fmt.Sprintf(`{"action":"update","strategy_id":%q,"description":"g07 bot fork desc"}`, sid)),
		&mcp.LLMResponse{Content: "草案已发送"},
	)
	n0 := len(h.fake.snapshot())
	h.fake.updates <- t07MsgUpdate(1001, "private", 1001, "修改共享策略")
	var sent recordedSend
	require.Eventually(t, func() bool {
		for _, s := range h.fake.snapshot()[n0:] {
			if s.Kind == "message" && len(s.Buttons) == 3 && strings.Contains(s.Text, "SharedG07") {
				sent = s
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "drafted card message with 3 buttons must be delivered")

	pid := ""
	for _, b := range sent.Buttons {
		if b.CallbackData == nil {
			continue
		}
		if id, opt, ok := tgagent.DecodeCallbackData(*b.CallbackData); ok && opt == nofxiagent.ProposalOptionForkForTrader {
			pid = id
		}
	}
	require.NotEmpty(t, pid, "delivered card must carry fork_for_trader callback")
	var row *store.ActionProposal
	require.Eventually(t, func() bool {
		r, err := st.ActionProposal().GetForUser(context.Background(), "user-1", pid)
		if err != nil || r.TelegramMessageID == nil || *r.TelegramMessageID != int64(sent.MessageID) {
			return false
		}
		row = r
		return true
	}, 5*time.Second, 10*time.Millisecond, "telegram_message_id must be persisted on original card row")
	return row, sent.MessageID
}

func g07BotStrategyCount(t *testing.T, st *store.Store) int64 {
	t.Helper()
	var n int64
	require.NoError(t, st.GormDB().Model(&store.Strategy{}).Where("user_id = ?", "user-1").Count(&n).Error)
	return n
}

func g07LastMarkupEdit(recs []recordedSend, msgID int) (recordedSend, bool) {
	for i := len(recs) - 1; i >= 0; i-- {
		if recs[i].Kind == "markup_edit" && recs[i].MessageID == msgID {
			return recs[i], true
		}
	}
	return recordedSend{}, false
}

func TestStaticFixG07TelegramCallbackTwoStepSelectsBNotA(t *testing.T) {
	openT07BotDualStore(t, "g07-bot-twostep", func(t *testing.T, st *store.Store) {
		sid, tA, tB, tC := g07BotSeedShared(t, st)
		h := startT07Bot(t, st, true)
		defer h.stop()
		row, msgID := g07BotDeliverForkCard(t, st, h, sid)
		ctx := context.Background()

		rowBefore, err := st.ActionProposal().GetForUser(ctx, "user-1", row.ID)
		require.NoError(t, err)
		require.NotNil(t, rowBefore.TelegramMessageID)
		msgIDBefore := *rowBefore.TelegramMessageID

		var opts []nofxiagent.ProposalOption
		require.NoError(t, json.Unmarshal([]byte(rowBefore.Options), &opts))
		for _, o := range opts {
			if o.Key == nofxiagent.ProposalOptionForkForTrader {
				assert.Empty(t, o.TargetTraderID)
				assert.Empty(t, o.TargetTraderName)
			}
		}
		origStrat, err := st.Strategy().Get("user-1", sid)
		require.NoError(t, err)
		origCfgBefore := origStrat.Config
		count0 := g07BotStrategyCount(t, st)

		forkData, err := tgagent.EncodeCallbackData(row.ID, nofxiagent.ProposalOptionForkForTrader)
		require.NoError(t, err)
		step1Recs := reworkT07PushCallbackSync(t, h.fake, 1001, 1001,
			t07MakeCallback(1001, "private", 1001, t07BotID, msgID, forkData))

		rowAfter1, err := st.ActionProposal().GetForUser(ctx, "user-1", row.ID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusPending, rowAfter1.Status, "step 1 must keep proposal pending")
		require.NotNil(t, rowAfter1.TelegramMessageID)
		assert.Equal(t, msgIDBefore, *rowAfter1.TelegramMessageID, "telegram_message_id must stay unchanged")
		assert.Equal(t, count0, g07BotStrategyCount(t, st), "step 1 must create zero new strategies")

		for _, r := range step1Recs {
			if r.MessageID == msgID {
				assert.NotEqual(t, "edit", r.Kind, "step 1 must not EditMessageText over original card")
			}
		}
		mkRec, foundMk := g07LastMarkupEdit(step1Recs, msgID)
		require.True(t, foundMk, "step 1 must edit original card inline keyboard via EditMessageReplyMarkup")
		require.Len(t, mkRec.Buttons, 3, "target keyboard must list 3 affected traders")
		wantLabels := [][2]string{{"Alpha", "Gate A"}, {"Beta", "Binance B"}, {"Gamma", "Gate A"}}
		for i, b := range mkRec.Buttons {
			assert.Contains(t, b.Text, wantLabels[i][0])
			assert.Contains(t, b.Text, wantLabels[i][1])
			require.NotNil(t, b.CallbackData)
			assert.LessOrEqual(t, len(*b.CallbackData), 64)
			assert.True(t, strings.HasPrefix(*b.CallbackData, "tgp:"))
			pid, opt, ok := tgagent.DecodeCallbackData(*b.CallbackData)
			assert.True(t, ok)
			assert.Equal(t, row.ID, pid)
			assert.Equal(t, fmt.Sprintf("fork_target:%d", i), opt)
		}

		step2Data := *mkRec.Buttons[1].CallbackData
		step2Recs := reworkT07PushCallbackSync(t, h.fake, 1001, 1001,
			t07MakeCallback(1001, "private", 1001, t07BotID, msgID, step2Data))
		rowAfter2, err := st.ActionProposal().GetForUser(ctx, "user-1", row.ID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusConfirmed, rowAfter2.Status, "explicit target button must confirm fork")

		trA, err := st.Trader().GetByID(tA)
		require.NoError(t, err)
		trB, err := st.Trader().GetByID(tB)
		require.NoError(t, err)
		trC, err := st.Trader().GetByID(tC)
		require.NoError(t, err)
		assert.Equal(t, sid, trA.StrategyID, "trader A must remain on original strategy")
		assert.Equal(t, sid, trC.StrategyID, "trader C must remain on original strategy")
		require.NotEqual(t, sid, trB.StrategyID, "trader B must switch to new fork strategy")

		forkStrat, err := st.Strategy().Get("user-1", trB.StrategyID)
		require.NoError(t, err)
		assert.Equal(t, "g07 bot fork desc", forkStrat.Description)
		origAfter, err := st.Strategy().Get("user-1", sid)
		require.NoError(t, err)
		assert.Equal(t, origCfgBefore, origAfter.Config)
		assert.Equal(t, int64(1), origAfter.Version)
		require.NotNil(t, rowAfter2.TelegramMessageID)
		assert.Equal(t, msgIDBefore, *rowAfter2.TelegramMessageID)
		sawEdit := false
		for _, r := range step2Recs {
			if r.Kind == "edit" && r.MessageID == msgID {
				sawEdit = true
			}
		}
		assert.True(t, sawEdit, "confirmed target click must edit original card message with result")
	})
}

func TestStaticFixG07TelegramCallbackInvalidTargetsAndEnvelope(t *testing.T) {
	openT07BotDualStore(t, "g07-bot-invalid", func(t *testing.T, st *store.Store) {
		sid, tA, tB, tC := g07BotSeedShared(t, st)
		h := startT07Bot(t, st, true)
		defer h.stop()
		row, msgID := g07BotDeliverForkCard(t, st, h, sid)
		count0 := g07BotStrategyCount(t, st)

		invalidData := []string{
			fmt.Sprintf("tgp:%s:fk3", row.ID),
			fmt.Sprintf("tgp:%s:fk99", row.ID),
			fmt.Sprintf("tgp:%s:fk-1", row.ID),
			fmt.Sprintf("tgp:%s:fkabc", row.ID),
			fmt.Sprintf("tgp:%s:fk01", row.ID),
			fmt.Sprintf("tgp:%s:fk100", row.ID),
			fmt.Sprintf("tgp:%s:fork_target:-1", row.ID),
		}
		for _, data := range invalidData {
			recs := reworkT07PushCallbackSync(t, h.fake, 1001, 1001,
				t07MakeCallback(1001, "private", 1001, t07BotID, msgID, data))
			for _, r := range recs {
				if r.MessageID == msgID {
					assert.NotEqual(t, "edit", r.Kind, "invalid callback %s must not edit card text", data)
					assert.NotEqual(t, "markup_edit", r.Kind, "invalid callback %s must not edit card keyboard", data)
				}
			}
		}
		assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, st, "user-1", row.ID))
		assert.Equal(t, count0, g07BotStrategyCount(t, st))

		targetData, encErr := tgagent.EncodeCallbackData(row.ID, "fork_target:1")
		if encErr != nil {
			targetData = fmt.Sprintf("tgp:%s:fk1", row.ID)
		}
		cbs := []tgbotapi.Update{
			t07MakeCallback(1001, "private", 2002, t07BotID, msgID, targetData),
			t07MakeCallback(1001, "private", 1001, t07BotID, msgID+500, targetData),
			t07MakeCallback(1001, "private", 1001, 999999, msgID, targetData),
			t07MakeCallback(9999, "private", 9999, t07BotID, msgID, targetData),
		}
		for i, cb := range cbs {
			recs := reworkT07PushCallbackSync(t, h.fake, 1001, 1001, cb)
			for _, r := range recs {
				if r.MessageID == msgID {
					assert.NotEqual(t, "edit", r.Kind, "envelope attack #%d must not edit card text", i)
					assert.NotEqual(t, "markup_edit", r.Kind, "envelope attack #%d must not edit card keyboard", i)
				}
			}
		}
		assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, st, "user-1", row.ID), "attacks must leave card pending")
		assert.Equal(t, count0, g07BotStrategyCount(t, st), "attacks must create zero strategies")

		trA, err := st.Trader().GetByID(tA)
		require.NoError(t, err)
		trB, err := st.Trader().GetByID(tB)
		require.NoError(t, err)
		trC, err := st.Trader().GetByID(tC)
		require.NoError(t, err)
		assert.Equal(t, sid, trA.StrategyID)
		assert.Equal(t, sid, trB.StrategyID)
		assert.Equal(t, sid, trC.StrategyID)
	})
}
