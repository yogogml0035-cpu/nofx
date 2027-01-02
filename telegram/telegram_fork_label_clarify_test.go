package telegram

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/store"
	tgagent "nofx/telegram/agent"
)

func assertFlBotClarifyRecords(t *testing.T, recs []recordedSend, cardMsgID int) {
	t.Helper()
	sawToast := false
	for _, r := range recs {
		if r.Kind == "callback" && (strings.Contains(r.Text, "改名") || strings.Contains(r.Text, "账户别名")) {
			sawToast = true
			assert.LessOrEqual(t, len([]rune(r.Text)), 180)
		}
		if r.MessageID == cardMsgID {
			assert.NotEqual(t, "edit", r.Kind, "ambiguous refusal must not EditMessageText over original card")
			assert.NotEqual(t, "markup_edit", r.Kind, "ambiguous refusal must not EditMessageReplyMarkup on original card")
		}
	}
	assert.True(t, sawToast, "bot loop must answerCallback with localized clarify toast, got %+v", recs)
}

func TestStaticFixForkBotLoopAmbiguousClarifiesToast(t *testing.T) {
	openT07BotDualStore(t, "fl-bot-clarify", func(t *testing.T, st *store.Store) {
		t07SeedBotUser(t, st, "user-1", 1001, 1001, "zh")
		require.NoError(t, st.AIModel().Create("user-1", "m1", "DS", "deepseek", true, "sk-bot-model", ""))
		require.NoError(t, st.GormDB().Create(&store.Exchange{
			ID: "ex-fl-bot", UserID: "user-1", Name: "Gate Main", AccountName: "",
			Type: "cex", ExchangeType: "gate", Enabled: true, Testnet: false,
			APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
		}).Error)
		require.NoError(t, st.GormDB().Model(&store.Exchange{}).Where("id = ?", "ex-fl-bot").
			Updates(map[string]any{"account_name": "", "testnet": false}).Error)
		sid := "s-fl-bot-" + uuid.NewString()[:8]
		cfgRaw, err := json.Marshal(store.GetDefaultStrategyConfig("zh"))
		require.NoError(t, err)
		require.NoError(t, st.Strategy().Create(&store.Strategy{
			ID: sid, UserID: "user-1", Name: "SharedG07FL", Version: 1, Config: string(cfgRaw),
		}))
		trIDs := []string{"tr-fl-a1", "tr-fl-a2", "tr-fl-c"}
		for _, tc := range []struct{ id, name string }{
			{trIDs[0], "Alpha"}, {trIDs[1], "Alpha"}, {trIDs[2], "Gamma"},
		} {
			require.NoError(t, st.Trader().Create(&store.Trader{
				ID: tc.id, UserID: "user-1", Name: tc.name, AIModelID: "m1", ExchangeID: "ex-fl-bot",
				StrategyID: sid, DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
			}))
		}

		h := startT07Bot(t, st, true)
		defer h.stop()
		row, msgID := g07BotDeliverForkCard(t, st, h, sid)
		count0 := g07BotStrategyCount(t, st)

		forkData, encErr := tgagent.EncodeCallbackData(row.ID, nofxiagent.ProposalOptionForkForTrader)
		require.NoError(t, encErr)
		step1Recs := reworkT07PushCallbackSync(t, h.fake, 1001, 1001,
			t07MakeCallback(1001, "private", 1001, t07BotID, msgID, forkData))
		assertFlBotClarifyRecords(t, step1Recs, msgID)
		assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, st, "user-1", row.ID))
		assert.Equal(t, count0, g07BotStrategyCount(t, st))

		targetData, encErr2 := tgagent.EncodeCallbackData(row.ID, "fork_target:0")
		require.NoError(t, encErr2)
		step2Recs := reworkT07PushCallbackSync(t, h.fake, 1001, 1001,
			t07MakeCallback(1001, "private", 1001, t07BotID, msgID, targetData))
		assertFlBotClarifyRecords(t, step2Recs, msgID)
		assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, st, "user-1", row.ID))
		assert.Equal(t, count0, g07BotStrategyCount(t, st), "bot-loop ambiguity refusal must create zero strategies")
		for _, id := range trIDs {
			tr, gErr := st.Trader().GetByID(id)
			require.NoError(t, gErr)
			assert.Equal(t, sid, tr.StrategyID)
		}
	})
}
