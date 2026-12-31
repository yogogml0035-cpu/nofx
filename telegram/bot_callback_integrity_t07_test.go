package telegram

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/config"
	"nofx/mcp"
	"nofx/store"
	tgagent "nofx/telegram/agent"
)

func reworkT07BotDialects() []string {
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		return []string{"sqlite", "postgres"}
	}
	return []string{"sqlite"}
}

func reworkT07BotForEachDialect(t *testing.T, fn func(t *testing.T, st, peer *store.Store)) {
	t.Helper()
	for _, dialect := range reworkT07BotDialects() {
		t.Run(dialect, func(t *testing.T) {
			var st, peer *store.Store
			if dialect == "postgres" {
				port, err := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
				require.NoError(t, err)
				baseCfg := store.DBConfig{
					Type: store.DBTypePostgres, Host: os.Getenv("NOFX_TEST_PG_HOST"), Port: port,
					User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
					DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
				}
				isoDB := baseCfg.DBName + "_t07rwcb_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
				adminGDB, err := store.InitGormWithConfig(baseCfg)
				require.NoError(t, err)
				admin, err := store.NewFromGorm(adminGDB)
				require.NoError(t, err)
				require.NoError(t, admin.GormDB().Exec(`CREATE DATABASE "`+isoDB+`"`).Error)
				t.Cleanup(func() {
					_, _ = admin.GormDB().Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, isoDB).Rows()
					_ = admin.GormDB().Exec(`DROP DATABASE IF EXISTS "` + isoDB + `"`).Error
					_ = admin.Close()
				})
				pgCfg := baseCfg
				pgCfg.DBName = isoDB
				st, err = store.NewWithConfig(pgCfg)
				require.NoError(t, err)
				peer, err = store.NewWithConfig(pgCfg)
				require.NoError(t, err)
			} else {
				path := t.TempDir() + "/cb-integrity.db"
				var err error
				st, err = store.New(path)
				require.NoError(t, err)
				peer, err = store.New(path)
				require.NoError(t, err)
			}
			t.Cleanup(func() {
				_ = peer.Close()
				_ = st.Close()
			})
			fn(t, st, peer)
		})
	}
}

func reworkT07StartRunBotLoop(t *testing.T, st *store.Store, fake *fakeBotClient) *atomic.Int64 {
	t.Helper()
	llmCalls := &atomic.Int64{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = RunBotLoop(ctx, fake, &config.Config{APIServerPort: 0}, st,
			WithLLMFactory(func(_ *store.Store, _ string) mcp.AIClient {
				llmCalls.Add(1)
				return nil
			}))
	}()
	var once sync.Once
	t.Cleanup(func() {
		once.Do(func() {
			close(fake.updates)
			cancel()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Error("RunBotLoop failed to stop in time")
			}
		})
	})
	return llmCalls
}

// reworkT07PushCallbackSync pushes one callback plus a /help barrier and returns only
// the callback's outbound records. The callback branch runs synchronously in the update
// loop and emits no Kind=="message", so the barrier message follows all its sends.
func reworkT07PushCallbackSync(t *testing.T, fake *fakeBotClient, chatID, senderID int64, u tgbotapi.Update) []recordedSend {
	t.Helper()
	n0 := len(fake.snapshot())
	fake.updates <- u
	fake.updates <- t07MsgUpdate(chatID, "private", senderID, "/help")
	var out []recordedSend
	require.Eventually(t, func() bool {
		recs := fake.snapshot()
		if len(recs) <= n0 {
			return false
		}
		sawCB := false
		for i := n0; i < len(recs); i++ {
			if recs[i].Kind == "callback" {
				sawCB = true
			}
			if sawCB && recs[i].Kind == "message" {
				out = append([]recordedSend(nil), recs[n0:i]...)
				return true
			}
		}
		return false
	}, 5*time.Second, 5*time.Millisecond, "callback and barrier must both complete")
	return out
}

func reworkT07VisibleMsg(recs []recordedSend, msgID int) (text string, buttons int, edits int) {
	for _, r := range recs {
		if r.MessageID != msgID {
			continue
		}
		switch r.Kind {
		case "message":
			text = r.Text
			buttons = len(r.Buttons)
		case "edit":
			text = r.Text
			buttons = 0
			edits++
		case "markup_edit":
			edits++
			if r.Text != "non-empty-markup" {
				buttons = 0
			}
		}
	}
	return text, buttons, edits
}

func reworkT07CallbackToasts(recs []recordedSend, callbackID string) []string {
	var out []string
	for _, r := range recs {
		if r.Kind == "callback" && (callbackID == "" || r.CallbackID == callbackID) {
			out = append(out, r.Text)
		}
	}
	return out
}

func reworkT07DeliverFreshCard(t *testing.T, st *store.Store, fake *fakeBotClient, name string, opts []string) (*store.ActionProposal, recordedSend) {
	t.Helper()
	row := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, name, opts, time.Now().Add(5*time.Minute))
	sent := t07DeliverCardWithSend(t, st, fake, 1001, row)
	require.Equal(t, 2, len(sent.Buttons), "fixture card must be delivered with confirm and cancel buttons")
	return row, sent
}

func reworkT07SingleToast(t *testing.T, recs []recordedSend, cbID string) string {
	t.Helper()
	toasts := reworkT07CallbackToasts(recs, cbID)
	require.Len(t, toasts, 1)
	assert.NotEqual(t, "Processed", toasts[0])
	assert.LessOrEqual(t, utf8.RuneCountInString(toasts[0]), 180)
	return toasts[0]
}

func TestT07ReworkL2CallbackPreservesOriginalCard(t *testing.T) {
	reworkT07BotForEachDialect(t, func(t *testing.T, st, peer *store.Store) {
		t.Run("cross_card_rejection_preserves_card_A_and_allows_valid_retry", func(t *testing.T) {
			t07SeedBotUser(t, st, "user-1", 1001, 1001, "zh")
			deliverFake := newFakeBotClient()
			deliverFake.selfID = t07BotID
			titleA := "ReworkTitleA_" + uuid.NewString()[:8]
			titleC := "ReworkTitleC_" + uuid.NewString()[:8]
			rowA, sentA := reworkT07DeliverFreshCard(t, st, deliverFake, titleA, []string{"confirm", "cancel"})
			rowC, sentC := reworkT07DeliverFreshCard(t, st, deliverFake, titleC, []string{"confirm", "cancel"})
			mA, mC := sentA.MessageID, sentC.MessageID
			require.NotEqual(t, mA, mC)

			fake := newFakeBotClient()
			fake.selfID = t07BotID
			llmCalls := reworkT07StartRunBotLoop(t, st, fake)

			dataC, err := tgagent.EncodeCallbackData(rowC.ID, "confirm")
			require.NoError(t, err)
			cb := t07MakeCallback(1001, "private", 1001, t07BotID, mA, dataC)
			cbID := cb.CallbackQuery.ID
			recs := reworkT07PushCallbackSync(t, fake, 1001, 1001, cb)

			_, _, editsA := reworkT07VisibleMsg(recs, mA)
			assert.Zero(t, editsA, "rejected cross-card callback must NOT edit or strip keyboard on card A mA")
			for _, r := range recs {
				assert.NotEqual(t, "markup_edit", r.Kind, "rejected callback must not send EditMessageReplyMarkup")
				assert.NotEqual(t, "⏳", strings.TrimSpace(r.Text))
			}
			toast := reworkT07SingleToast(t, recs, cbID)
			assert.NotEmpty(t, toast)
			assert.NotContains(t, toast, titleA)
			assert.NotContains(t, toast, titleC)

			assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, peer, "user-1", rowA.ID))
			assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, peer, "user-1", rowC.ID))
			assert.Zero(t, t07CountStrategyNamed(t, peer, "user-1", titleA))
			assert.Zero(t, t07CountStrategyNamed(t, peer, "user-1", titleC))
			assert.Zero(t, llmCalls.Load())

			// Positive control: card A is still genuinely clickable and confirmable once.
			dataA, err := tgagent.EncodeCallbackData(rowA.ID, "confirm")
			require.NoError(t, err)
			posRecs := reworkT07PushCallbackSync(t, fake, 1001, 1001, t07MakeCallback(1001, "private", 1001, t07BotID, mA, dataA))
			assert.Equal(t, store.ProposalStatusConfirmed, t07GetCardStatus(t, peer, "user-1", rowA.ID))
			assert.Equal(t, int64(1), t07CountStrategyNamed(t, peer, "user-1", titleA))
			posText, posBtns, posEdits := reworkT07VisibleMsg(posRecs, mA)
			assert.Equal(t, 1, posEdits, "valid confirm on A must edit A once with result")
			assert.Contains(t, posText, "策略已创建")
			assert.Zero(t, posBtns, "resolved card A must have inline keyboard removed")
		})

		t.Run("invalid_option_and_expired_and_unbind_preserve_own_card", func(t *testing.T) {
			t07SeedBotUser(t, st, "user-1", 1001, 1001, "zh")
			deliverFake := newFakeBotClient()
			deliverFake.selfID = t07BotID

			nameInv := "ReworkInvOpt_" + uuid.NewString()[:8]
			rowInv, sentInv := reworkT07DeliverFreshCard(t, st, deliverFake, nameInv, []string{"confirm", "cancel"})
			nameExp := "ReworkExpired_" + uuid.NewString()[:8]
			rowExp, sentExp := reworkT07DeliverFreshCard(t, st, deliverFake, nameExp, []string{"confirm", "cancel"})
			nameUB := "ReworkUnbind_" + uuid.NewString()[:8]
			rowUB, sentUB := reworkT07DeliverFreshCard(t, st, deliverFake, nameUB, []string{"confirm", "cancel"})

			fake := newFakeBotClient()
			fake.selfID = t07BotID
			llmCalls := reworkT07StartRunBotLoop(t, st, fake)
			baseDelivered := deliverFake.snapshot()

			// Invalid option via raw tgp code "lg" (confirm_large) on a plain card -> ErrProposalInvalidOption.
			cbInv := t07MakeCallback(1001, "private", 1001, t07BotID, sentInv.MessageID, fmt.Sprintf("tgp:%s:lg", rowInv.ID))
			recsInv := reworkT07PushCallbackSync(t, fake, 1001, 1001, cbInv)
			visTextInv, visBtnsInv, editsInv := reworkT07VisibleMsg(append(append([]recordedSend(nil), baseDelivered...), recsInv...), sentInv.MessageID)
			assert.Zero(t, editsInv, "invalid-option rejection must not edit card message")
			assert.Equal(t, sentInv.Text, visTextInv, "invalid-option rejection must preserve original card text")
			assert.Equal(t, 2, visBtnsInv, "invalid-option rejection must keep inline keyboard buttons")
			toastInv := reworkT07SingleToast(t, recsInv, cbInv.CallbackQuery.ID)
			assert.NotEmpty(t, toastInv)
			assert.NotContains(t, toastInv, nameInv)
			assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, peer, "user-1", rowInv.ID))
			assert.Zero(t, t07CountStrategyNamed(t, peer, "user-1", nameInv))

			// Expire row in DB before click -> ErrProposalExpired.
			require.NoError(t, st.GormDB().Model(&store.ActionProposal{}).Where("id = ?", rowExp.ID).
				Update("expires_at", time.Now().Add(-time.Minute).UnixMilli()).Error)
			dataExp, err := tgagent.EncodeCallbackData(rowExp.ID, "confirm")
			require.NoError(t, err)
			cbExp := t07MakeCallback(1001, "private", 1001, t07BotID, sentExp.MessageID, dataExp)
			recsExp := reworkT07PushCallbackSync(t, fake, 1001, 1001, cbExp)
			visTextExp, visBtnsExp, editsExp := reworkT07VisibleMsg(append(append([]recordedSend(nil), baseDelivered...), recsExp...), sentExp.MessageID)
			assert.Zero(t, editsExp, "expired-card rejection must not edit card message")
			assert.Equal(t, sentExp.Text, visTextExp)
			assert.Equal(t, 2, visBtnsExp, "expired-card rejection must leave inline keyboard buttons intact")
			toastExp := reworkT07SingleToast(t, recsExp, cbExp.CallbackQuery.ID)
			assert.Contains(t, toastExp, "过期")
			assert.Equal(t, store.ProposalStatusExpired, t07GetCardStatus(t, peer, "user-1", rowExp.ID))
			assert.Zero(t, t07CountStrategyNamed(t, peer, "user-1", nameExp))

			// Unbind then click -> access control rejects.
			require.NoError(t, st.TelegramConfig().Unbind())
			dataUB, err := tgagent.EncodeCallbackData(rowUB.ID, "confirm")
			require.NoError(t, err)
			cbUB := t07MakeCallback(1001, "private", 1001, t07BotID, sentUB.MessageID, dataUB)
			recsUB := reworkT07PushCallbackSync(t, fake, 1001, 1001, cbUB)
			visTextUB, visBtnsUB, editsUB := reworkT07VisibleMsg(append(append([]recordedSend(nil), baseDelivered...), recsUB...), sentUB.MessageID)
			assert.Zero(t, editsUB, "unbound callback must not edit card message")
			assert.Equal(t, sentUB.Text, visTextUB)
			assert.Equal(t, 2, visBtnsUB)
			toastUB := reworkT07SingleToast(t, recsUB, cbUB.CallbackQuery.ID)
			assert.Equal(t, "Unauthorized.", toastUB)
			assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, peer, "user-1", rowUB.ID))
			assert.Zero(t, t07CountStrategyNamed(t, peer, "user-1", nameUB))
			assert.Zero(t, llmCalls.Load())
		})

		t.Run("positive_confirm_cancel_and_idempotent_replay", func(t *testing.T) {
			t07SeedBotUser(t, st, "user-1", 1001, 1001, "zh")
			deliverFake := newFakeBotClient()
			deliverFake.selfID = t07BotID
			nameA2 := "ReworkPosA2_" + uuid.NewString()[:8]
			rowA2, sentA2 := reworkT07DeliverFreshCard(t, st, deliverFake, nameA2, []string{"confirm", "cancel"})
			nameK := "ReworkPosCancel_" + uuid.NewString()[:8]
			rowK, sentK := reworkT07DeliverFreshCard(t, st, deliverFake, nameK, []string{"confirm", "cancel"})

			fake := newFakeBotClient()
			fake.selfID = t07BotID
			llmCalls := reworkT07StartRunBotLoop(t, st, fake)

			dataA2, err := tgagent.EncodeCallbackData(rowA2.ID, "confirm")
			require.NoError(t, err)
			cb1 := t07MakeCallback(1001, "private", 1001, t07BotID, sentA2.MessageID, dataA2)
			recs1 := reworkT07PushCallbackSync(t, fake, 1001, 1001, cb1)
			txt1, btns1, edits1 := reworkT07VisibleMsg(append(append([]recordedSend(nil), deliverFake.snapshot()...), recs1...), sentA2.MessageID)
			assert.Equal(t, 1, edits1)
			assert.Contains(t, txt1, "策略已创建")
			assert.Zero(t, btns1)
			assert.Equal(t, "已完成", reworkT07SingleToast(t, recs1, cb1.CallbackQuery.ID))
			assert.Equal(t, store.ProposalStatusConfirmed, t07GetCardStatus(t, peer, "user-1", rowA2.ID))
			assert.Equal(t, int64(1), t07CountStrategyNamed(t, peer, "user-1", nameA2))

			cb2 := t07MakeCallback(1001, "private", 1001, t07BotID, sentA2.MessageID, dataA2)
			recs2 := reworkT07PushCallbackSync(t, fake, 1001, 1001, cb2)
			assert.Equal(t, "已返回原处理结果", reworkT07SingleToast(t, recs2, cb2.CallbackQuery.ID))
			assert.Equal(t, int64(1), t07CountStrategyNamed(t, peer, "user-1", nameA2), "idempotent replay must not execute twice")
			assert.Equal(t, store.ProposalStatusConfirmed, t07GetCardStatus(t, peer, "user-1", rowA2.ID))

			dataK, err := tgagent.EncodeCallbackData(rowK.ID, "cancel")
			require.NoError(t, err)
			cbK := t07MakeCallback(1001, "private", 1001, t07BotID, sentK.MessageID, dataK)
			recsK := reworkT07PushCallbackSync(t, fake, 1001, 1001, cbK)
			txtK, btnsK, editsK := reworkT07VisibleMsg(append(append([]recordedSend(nil), deliverFake.snapshot()...), recsK...), sentK.MessageID)
			assert.Equal(t, 1, editsK)
			assert.Contains(t, txtK, "零撤单")
			assert.Zero(t, btnsK)
			assert.Equal(t, "已完成", reworkT07SingleToast(t, recsK, cbK.CallbackQuery.ID))
			assert.Equal(t, store.ProposalStatusCancelled, t07GetCardStatus(t, peer, "user-1", rowK.ID))
			assert.Zero(t, t07CountStrategyNamed(t, peer, "user-1", nameK))
			assert.Zero(t, llmCalls.Load())
		})
	})
}
