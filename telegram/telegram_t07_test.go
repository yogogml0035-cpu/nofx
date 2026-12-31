package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/config"
	"nofx/mcp"
	"nofx/store"
	tgagent "nofx/telegram/agent"
)

const t07BotID int64 = 100001

func openT07BotDualStore(t *testing.T, tag string, fn func(t *testing.T, st *store.Store)) {
	t.Helper()
	t.Run(tag+"/sqlite", func(t *testing.T) {
		st, err := store.New(t.TempDir() + "/t07-bot.db")
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		fn(t, st)
	})
	t.Run(tag+"/postgres", func(t *testing.T) {
		host := os.Getenv("NOFX_TEST_PG_HOST")
		if host == "" {
			t.Skip("NOFX_TEST_PG_HOST not set")
		}
		port := 5432
		if p, err := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT")); err == nil && p > 0 {
			port = p
		}
		baseCfg := store.DBConfig{
			Type: store.DBTypePostgres, Host: host, Port: port,
			User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
			DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
		}
		isoDB := baseCfg.DBName + "_t07b_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
		adminGDB, err := store.InitGormWithConfig(baseCfg)
		require.NoError(t, err)
		admin, err := store.NewFromGorm(adminGDB)
		require.NoError(t, err)
		require.NoError(t, admin.GormDB().Exec(`CREATE DATABASE `+isoDB).Error)
		t.Cleanup(func() {
			_, _ = admin.GormDB().Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, isoDB).Rows()
			_ = admin.GormDB().Exec(`DROP DATABASE IF EXISTS ` + isoDB).Error
			_ = admin.Close()
		})
		cfg := baseCfg
		cfg.DBName = isoDB
		st, err := store.NewWithConfig(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		fn(t, st)
	})
}

func t07SeedBotUser(t *testing.T, st *store.Store, userID string, chatID, boundSenderID int64, lang string) store.TelegramConfig {
	t.Helper()
	require.NoError(t, st.GormDB().Where("id = ?", userID).FirstOrCreate(&store.User{
		ID: userID, Email: userID + "@example.com", PasswordHash: "x",
	}).Error)
	require.NoError(t, st.TelegramConfig().Save("123456:bot-token-t07", ""))
	updates := map[string]any{"chat_id": chatID, "username": "@t07user", "language": lang}
	if boundSenderID != 0 {
		updates["bound_sender_id"] = boundSenderID
		updates["bound_nonce"] = strings.ReplaceAll(uuid.NewString(), "-", "")
	} else {
		updates["bound_sender_id"] = nil
		updates["bound_nonce"] = ""
	}
	if chatID != 0 {
		updates["bound_at"] = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	} else {
		updates["bound_at"] = time.Time{}
	}
	require.NoError(t, st.GormDB().Model(&store.TelegramConfig{}).Where("id = 1").Updates(updates).Error)
	if chatID == 0 {
		require.NoError(t, st.GormDB().Model(&store.TelegramConfig{}).Where("id = 1").Update("chat_id", int64(0)).Error)
	}
	cfg, err := st.TelegramConfig().Get()
	require.NoError(t, err)
	return *cfg
}

func t07GetTgConfig(t *testing.T, st *store.Store) *store.TelegramConfig {
	t.Helper()
	cfg, err := st.TelegramConfig().Get()
	require.NoError(t, err)
	return cfg
}

type t07BotHandle struct {
	fake     *fakeBotClient
	llmCalls *atomic.Int64
	llm      *scriptedBotLLM
	stop     func()
}

func startT07Bot(t *testing.T, st *store.Store, withNonNilLLM bool) *t07BotHandle {
	t.Helper()
	fake := newFakeBotClient()
	fake.selfID = t07BotID
	h := &t07BotHandle{fake: fake, llmCalls: &atomic.Int64{}, llm: &scriptedBotLLM{}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runBotLoop(context.Background(), fake, &config.Config{APIServerPort: 0}, st,
			WithLLMFactory(func(_ *store.Store, _ string) mcp.AIClient {
				h.llmCalls.Add(1)
				if withNonNilLLM {
					return h.llm
				}
				return nil
			}),
		)
	}()
	var once sync.Once
	h.stop = func() {
		once.Do(func() {
			close(fake.updates)
			<-done
		})
	}
	t.Cleanup(h.stop)
	return h
}

func (h *t07BotHandle) pushSync(t *testing.T, u tgbotapi.Update) {
	t.Helper()
	n0 := len(h.fake.snapshot())
	h.fake.updates <- u
	require.Eventually(t, func() bool {
		return len(h.fake.snapshot()) > n0
	}, 5*time.Second, 5*time.Millisecond, "update must emit deterministic reply/callback record")
}

func (h *t07BotHandle) sentSince(n int) []recordedSend {
	all := h.fake.snapshot()
	if n >= len(all) {
		return nil
	}
	return all[n:]
}

func t07MsgUpdate(chatID int64, chatType string, senderID int64, text string) tgbotapi.Update {
	return tgbotapi.Update{Message: &tgbotapi.Message{
		MessageID: int(chatID%10000 + 100), Chat: &tgbotapi.Chat{ID: chatID, Type: chatType},
		From: &tgbotapi.User{ID: senderID, UserName: "u"}, Text: text,
	}}
}

func t07ReplyUpdate(chatID int64, chatType string, senderID, replyToMsgID, replyToSenderID int64, text string) tgbotapi.Update {
	u := t07MsgUpdate(chatID, chatType, senderID, text)
	u.Message.MessageID = int(replyToMsgID) + 5000
	u.Message.ReplyToMessage = &tgbotapi.Message{
		MessageID: int(replyToMsgID), Chat: &tgbotapi.Chat{ID: chatID, Type: chatType},
		From: &tgbotapi.User{ID: replyToSenderID},
	}
	return u
}

func t07MakeCallback(chatID int64, chatType string, senderID, msgSenderID int64, msgID int, data string) tgbotapi.Update {
	return tgbotapi.Update{CallbackQuery: &tgbotapi.CallbackQuery{
		ID: "cb-" + uuid.NewString()[:8], Data: data, From: &tgbotapi.User{ID: senderID},
		Message: &tgbotapi.Message{MessageID: msgID, Chat: &tgbotapi.Chat{ID: chatID, Type: chatType}, From: &tgbotapi.User{ID: msgSenderID}},
	}}
}

func t07SeedPendingStrategyCard(t *testing.T, st *store.Store, userID string, chatID, boundSenderID int64, name string, opts []string, expiresAt time.Time) *store.ActionProposal {
	t.Helper()
	ctx := context.Background()
	cfg := t07GetTgConfig(t, st)
	if chatID == 0 {
		chatID = cfg.ChatID
	}
	if boundSenderID == 0 {
		boundSenderID = chatID
	}
	gen, err := st.AgentTask().CurrentGeneration(ctx, userID, "telegram")
	require.NoError(t, err)
	stratID := "strat_t07_" + uuid.NewString()[:10]
	cfgJSONBytes, err := json.Marshal(store.GetDefaultStrategyConfig("zh"))
	require.NoError(t, err)
	payloadRaw, err := json.Marshal(map[string]any{
		"strategy_id": stratID, "name": name, "description": "", "config_json": string(cfgJSONBytes),
	})
	require.NoError(t, err)
	envRaw, err := json.Marshal(map[string]any{
		"binding": map[string]any{
			"user_id": userID, "chat_id": cfg.ChatID, "bound_at_nano": cfg.BoundAt.UTC().UnixNano(),
			"bound_sender_id": boundSenderID,
			"bind_nonce":      cfg.BoundNonce,
		},
		"payload":     json.RawMessage(payloadRaw),
		"bot_self_id": t07BotID,
	})
	require.NoError(t, err)
	optObjs := make([]map[string]string, 0, len(opts))
	for _, k := range opts {
		optObjs = append(optObjs, map[string]string{"key": k, "label": k})
	}
	optRaw, err := json.Marshal(optObjs)
	require.NoError(t, err)
	row := &store.ActionProposal{
		UserID: userID, Channel: "telegram", SessionGeneration: gen,
		ObjectType: "strategy", ObjectID: stratID, ActionKind: nofxiagent.ProposalActionStrategyCreate,
		ToolName: "draft_strategy_action", ArgsJSON: string(envRaw), Lang: "zh",
		Title: name, Summary: "t07 summary " + name, Diff: `[]`, Warnings: `[]`,
		Options: string(optRaw), AffectedSet: `[]`, Risk: "low",
		ExpiresAt: expiresAt.UnixMilli(),
	}
	require.NoError(t, st.ActionProposal().Create(ctx, row))
	return row
}

func t07CountStrategyNamed(t *testing.T, st *store.Store, userID, name string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, st.GormDB().Model(&store.Strategy{}).Where("user_id = ? AND name = ?", userID, name).Count(&n).Error)
	return n
}

func t07GetCardStatus(t *testing.T, st *store.Store, userID, id string) string {
	t.Helper()
	p, err := st.ActionProposal().GetForUser(context.Background(), userID, id)
	require.NoError(t, err)
	return p.Status
}

func t07WireCard(row *store.ActionProposal) nofxiagent.ActionProposal {
	var opts []nofxiagent.ProposalOption
	_ = json.Unmarshal([]byte(row.Options), &opts)
	return nofxiagent.ActionProposal{
		ProposalID: row.ID, Title: row.Title, Summary: row.Summary, Options: opts,
		Channel: row.Channel, Status: nofxiagent.ProposalStatus(row.Status), ExpiresAt: time.UnixMilli(row.ExpiresAt).UTC(),
	}
}

func t07DeliverCardWithSend(t *testing.T, st *store.Store, fake *fakeBotClient, chatID int64, row *store.ActionProposal) recordedSend {
	t.Helper()
	n0 := len(fake.snapshot())
	sendProposalCard(context.Background(), fake, nil, st, row.UserID, chatID, t07WireCard(row), "zh")
	for _, rec := range fake.snapshot()[n0:] {
		if rec.Kind == "message" && rec.ChatID == chatID {
			return rec
		}
	}
	t.Fatal("sendProposalCard did not emit a card message")
	return recordedSend{}
}

func t07EnsureRowMsgID(t *testing.T, st *store.Store, rowID string, msgID int) int64 {
	t.Helper()
	m := int64(msgID)
	require.NoError(t, st.GormDB().Model(&store.ActionProposal{}).Where("id = ?", rowID).Updates(map[string]any{
		"telegram_message_id": m,
	}).Error)
	return m
}

func TestT07BotUnauthorizedLangHelpAndCallbackIsolation(t *testing.T) {
	openT07BotDualStore(t, "t07-ac01-auth-hoist", func(t *testing.T, st *store.Store) {
		t07SeedBotUser(t, st, "user-1", 1001, 1001, "en")
		h := startT07Bot(t, st, false)
		defer h.stop()

		n0 := len(h.fake.snapshot())
		h.pushSync(t, t07MsgUpdate(9999, "private", 9999, "/lang"))
		for _, rec := range h.sentSince(n0) {
			assert.NotContains(t, rec.Text, "Choose your language", "stranger /lang must not get language menu")
		}

		n1 := len(h.fake.snapshot())
		h.pushSync(t, t07MsgUpdate(9999, "private", 9999, "/help"))
		for _, rec := range h.sentSince(n1) {
			assert.NotContains(t, rec.Text, "NOFX Help")
			assert.NotContains(t, rec.Text, "使用指南")
		}

		// Stranger /lang must NOT pollute owner's awaitingLang: owner's next "2" must NOT set language zh.
		h.pushSync(t, t07MsgUpdate(1001, "private", 1001, "2"))
		cfg := t07GetTgConfig(t, st)
		assert.Equal(t, "en", cfg.Language, "stranger /lang hijacked owner's next reply and changed language")

		// Stranger callback never touches binding or business objects and gets generic toast only.
		cardRow := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, "StrangerCbCard", []string{"confirm", "cancel"}, time.Now().Add(5*time.Minute))
		sent := t07DeliverCardWithSend(t, st, h.fake, 1001, cardRow)
		cbData, err := tgagent.EncodeCallbackData(cardRow.ID, "confirm")
		require.NoError(t, err)
		h.pushSync(t, t07MakeCallback(1001, "private", 9999, t07BotID, sent.MessageID, cbData))
		assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, st, "user-1", cardRow.ID), "stranger callback must not confirm")
		assert.Zero(t, t07CountStrategyNamed(t, st, "user-1", "StrangerCbCard"))

		// Legit owner /lang works and is scoped to owner sender.
		h.pushSync(t, t07MsgUpdate(1001, "private", 1001, "/lang"))
		h.pushSync(t, t07MsgUpdate(1001, "private", 1001, "1"))
		cfg2 := t07GetTgConfig(t, st)
		assert.Equal(t, "en", cfg2.Language)
	})
}

func TestT07BotRestartOriginalCardReplyAndButtonIdempotent(t *testing.T) {
	openT07BotDualStore(t, "t07-ac01-restart-nomodel", func(t *testing.T, st *store.Store) {
		t07SeedBotUser(t, st, "user-1", 1001, 1001, "zh")
		cardRow := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, "RestartReplyStrat", []string{"confirm", "cancel"}, time.Now().Add(5*time.Minute))
		// Pre-deliver outside loop with nil manager so in-memory proposalMessages stays empty.
		fakeDeliver := newFakeBotClient()
		sent := t07DeliverCardWithSend(t, st, fakeDeliver, 1001, cardRow)
		_ = t07EnsureRowMsgID(t, st, cardRow.ID, sent.MessageID)

		h := startT07Bot(t, st, false) // fresh runBotLoop -> fresh Manager with empty proposalMessages
		defer h.stop()

		n0 := len(h.fake.snapshot())
		h.pushSync(t, t07ReplyUpdate(1001, "private", 1001, int64(sent.MessageID), t07BotID, "确认"))
		require.Eventually(t, func() bool {
			return t07GetCardStatus(t, st, "user-1", cardRow.ID) == store.ProposalStatusConfirmed
		}, 5*time.Second, 10*time.Millisecond, "valid original-card reply must confirm even with llmFactory nil and after restart")
		assert.Equal(t, int64(1), t07CountStrategyNamed(t, st, "user-1", "RestartReplyStrat"))
		for _, rec := range h.sentSince(n0) {
			assert.NotEqual(t, "⏳", strings.TrimSpace(rec.Text), "original-card reply must not send hourglass placeholder")
		}
		assert.Equal(t, int64(0), h.llmCalls.Load(), "original-card reply must not call llmFactory")

		// Second action on same card via original button returns idempotent result, zero extra effect.
		cbData, err := tgagent.EncodeCallbackData(cardRow.ID, "confirm")
		require.NoError(t, err)
		n1 := len(h.fake.snapshot())
		h.pushSync(t, t07MakeCallback(1001, "private", 1001, t07BotID, sent.MessageID, cbData))
		assert.Equal(t, int64(1), t07CountStrategyNamed(t, st, "user-1", "RestartReplyStrat"), "repeat button click after reply must have single business effect")
		assert.Equal(t, int64(0), h.llmCalls.Load(), "repeat callback still zero llmFactory calls")
		sawAlready := false
		for _, rec := range h.sentSince(n1) {
			assert.NotEqual(t, "⏳", strings.TrimSpace(rec.Text))
			if strings.Contains(rec.Text, "已处理") || strings.Contains(strings.ToLower(rec.Text), "already") {
				sawAlready = true
			}
		}
		assert.True(t, sawAlready, "repeat button click returns idempotent already-processed message")
	})
}

func TestT07BotForgedCallbackAndReplyRejectionMatrix(t *testing.T) {
	openT07BotDualStore(t, "t07-ac03-bot-matrix", func(t *testing.T, st *store.Store) {
		t07SeedBotUser(t, st, "user-1", 1001, 1001, "zh")
		h := startT07Bot(t, st, true)
		defer h.stop()

		type builder func(cardID string, msgID int) tgbotapi.Update
		cases := []struct {
			name string
			b    builder
		}{
			{"callback wrong msgID", func(cardID string, msgID int) tgbotapi.Update {
				d, _ := tgagent.EncodeCallbackData(cardID, "confirm")
				return t07MakeCallback(1001, "private", 1001, t07BotID, msgID+777, d)
			}},
			{"callback wrong msgSenderID author not bot", func(cardID string, msgID int) tgbotapi.Update {
				d, _ := tgagent.EncodeCallbackData(cardID, "confirm")
				return t07MakeCallback(1001, "private", 1001, 1001, msgID, d)
			}},
			{"callback wrong clicker senderID", func(cardID string, msgID int) tgbotapi.Update {
				d, _ := tgagent.EncodeCallbackData(cardID, "confirm")
				return t07MakeCallback(1001, "private", 2002, t07BotID, msgID, d)
			}},
			{"callback from group chat", func(cardID string, msgID int) tgbotapi.Update {
				d, _ := tgagent.EncodeCallbackData(cardID, "confirm")
				return t07MakeCallback(-100123, "supergroup", 1001, t07BotID, msgID, d)
			}},
			{"callback on forwarded message", func(cardID string, msgID int) tgbotapi.Update {
				d, _ := tgagent.EncodeCallbackData(cardID, "confirm")
				u := t07MakeCallback(1001, "private", 1001, t07BotID, msgID, d)
				u.CallbackQuery.Message.ForwardDate = 1700000000
				return u
			}},
			{"reply to another message ID", func(cardID string, msgID int) tgbotapi.Update {
				return t07ReplyUpdate(1001, "private", 1001, int64(msgID)+333, t07BotID, "确认")
			}},
			{"reply with card author from user not bot (swapped From)", func(cardID string, msgID int) tgbotapi.Update {
				return t07ReplyUpdate(1001, "private", 1001, int64(msgID), 1001, "确认")
			}},
			{"reply to forwarded card", func(cardID string, msgID int) tgbotapi.Update {
				u := t07ReplyUpdate(1001, "private", 1001, int64(msgID), t07BotID, "确认")
				u.Message.ForwardFrom = &tgbotapi.User{ID: 777}
				return u
			}},
		}
		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				name := fmt.Sprintf("SecretForged_%d_%s", i, uuid.NewString()[:5])
				row := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, name, []string{"confirm", "cancel"}, time.Now().Add(5*time.Minute))
				sent := t07DeliverCardWithSend(t, st, h.fake, 1001, row)
				msgID := int(t07EnsureRowMsgID(t, st, row.ID, sent.MessageID))

				n0 := len(h.fake.snapshot())
				calls0 := h.llmCalls.Load()
				h.pushSync(t, tc.b(row.ID, msgID))
				recs := h.sentSince(n0)
				assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, st, "user-1", row.ID), "forged update must leave card pending")
				assert.Zero(t, t07CountStrategyNamed(t, st, "user-1", name), "forged update must create zero strategies")
				assert.Equal(t, calls0, h.llmCalls.Load(), "forged card action must not call llmFactory")
				for _, r := range recs {
					assert.NotEqual(t, "⏳", strings.TrimSpace(r.Text), "forged card action must not send hourglass")
					assert.NotContains(t, r.Text, name, "forged update reply must not leak card content")
					assert.NotContains(t, r.Text, "策略已创建", "forged update must not report success")
				}
			})
		}

		t.Run("valid reply mapping replier sender and bot msgSenderID positive control", func(t *testing.T) {
			row := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, "PosReplyCtrl", []string{"confirm", "cancel"}, time.Now().Add(5*time.Minute))
			sent := t07DeliverCardWithSend(t, st, h.fake, 1001, row)
			_ = t07EnsureRowMsgID(t, st, row.ID, sent.MessageID)
			n0 := len(h.fake.snapshot())
			h.pushSync(t, t07ReplyUpdate(1001, "private", 1001, int64(sent.MessageID), t07BotID, "confirm。"))
			require.Eventually(t, func() bool {
				return t07GetCardStatus(t, st, "user-1", row.ID) == store.ProposalStatusConfirmed
			}, 5*time.Second, 10*time.Millisecond)
			assert.Equal(t, int64(1), t07CountStrategyNamed(t, st, "user-1", "PosReplyCtrl"))
			for _, r := range h.sentSince(n0) {
				assert.NotEqual(t, "⏳", strings.TrimSpace(r.Text))
			}
		})

		t.Run("ordinary reply cannot confirm large/shared/fork while explicit button can", func(t *testing.T) {
			for _, opts := range [][]string{
				{"confirm_large", "cancel"},
				{"apply_shared", "fork_for_trader", "cancel"},
			} {
				name := "SpecialReply_" + uuid.NewString()[:6]
				row := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, name, opts, time.Now().Add(5*time.Minute))
				sent := t07DeliverCardWithSend(t, st, h.fake, 1001, row)
				_ = t07EnsureRowMsgID(t, st, row.ID, sent.MessageID)
				calls0 := h.llmCalls.Load()
				h.pushSync(t, t07ReplyUpdate(1001, "private", 1001, int64(sent.MessageID), t07BotID, "确认"))
				assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, st, "user-1", row.ID), "ordinary reply must not confirm special options %v", opts)
				assert.Zero(t, t07CountStrategyNamed(t, st, "user-1", name))
				assert.Equal(t, calls0, h.llmCalls.Load(), "special-option refusal must not call LLM")

				// Explicit button with special option on original card IS an explicit choice.
				specialOpt := opts[0]
				d, encErr := tgagent.EncodeCallbackData(row.ID, specialOpt)
				require.NoError(t, encErr)
				h.pushSync(t, t07MakeCallback(1001, "private", 1001, t07BotID, sent.MessageID, d))
				assert.Equal(t, store.ProposalStatusConfirmed, t07GetCardStatus(t, st, "user-1", row.ID), "explicit button %s on original card allowed", specialOpt)
				assert.Equal(t, int64(1), t07CountStrategyNamed(t, st, "user-1", name))
			}
		})
	})
}

func TestT07BotBindTokenStartBackfillAndUnbindMidLoop(t *testing.T) {
	t.Run("bare start never binds unbound bot and token flow works in private only", func(t *testing.T) {
		openT07BotDualStore(t, "t07-ac02-bind", func(t *testing.T, st *store.Store) {
			t07SeedBotUser(t, st, "user-1", 0, 0, "zh")
			h := startT07Bot(t, st, false)
			defer h.stop()

			// Stranger bare /start on unbound bot must NOT bind.
			h.pushSync(t, t07MsgUpdate(9999, "private", 9999, "/start"))
			cfg := t07GetTgConfig(t, st)
			assert.Equal(t, int64(0), cfg.ChatID, "bare /start must never bind unbound bot")
			assert.Nil(t, cfg.BoundSenderID)

			// Valid token in group chat must NOT bind group.
			raw, _, err := st.TelegramConfig().IssueBindToken("user-1")
			require.NoError(t, err)
			require.NotEmpty(t, raw)
			h.pushSync(t, t07MsgUpdate(-100888, "supergroup", 1001, "/start "+raw))
			cfg = t07GetTgConfig(t, st)
			assert.Equal(t, int64(0), cfg.ChatID, "token in group chat must never bind")

			// Same token in private chat binds chat_id and bound_sender_id.
			h.pushSync(t, t07MsgUpdate(1001, "private", 1001, "/start "+raw))
			cfg = t07GetTgConfig(t, st)
			assert.Equal(t, int64(1001), cfg.ChatID, "valid private /start <token> binds chat_id")
			require.NotNil(t, cfg.BoundSenderID)
			assert.Equal(t, int64(1001), *cfg.BoundSenderID)

			// Replay token from attacker chat cannot rebind or steal.
			h.pushSync(t, t07MsgUpdate(9999, "private", 9999, "/start "+raw))
			cfg = t07GetTgConfig(t, st)
			assert.Equal(t, int64(1001), cfg.ChatID)
			assert.Equal(t, int64(1001), *cfg.BoundSenderID)

			// Extra args /start a b rejected.
			h.pushSync(t, t07MsgUpdate(8888, "private", 8888, "/start a b"))
			cfg = t07GetTgConfig(t, st)
			assert.Equal(t, int64(1001), cfg.ChatID)

			// Unbind clears everything; new outstanding token invalidated; expired token after fresh issue cannot bind.
			tokBeforeUnbind, _, err := st.TelegramConfig().IssueBindToken("user-1")
			require.NoError(t, err)
			require.NoError(t, st.TelegramConfig().Unbind())
			cfg = t07GetTgConfig(t, st)
			assert.Equal(t, int64(0), cfg.ChatID)
			assert.Nil(t, cfg.BoundSenderID)
			assert.True(t, cfg.BoundAt.IsZero())

			h.pushSync(t, t07MsgUpdate(9999, "private", 9999, "/start "+tokBeforeUnbind))
			h.pushSync(t, t07MsgUpdate(9999, "private", 9999, "/start"))
			cfg = t07GetTgConfig(t, st)
			assert.Equal(t, int64(0), cfg.ChatID, "neither pre-unbind token nor bare /start can rebind after Unbind")
			assert.Nil(t, cfg.BoundSenderID)

			// Expired token (clock advanced without Unbind) refused.
			var clockMu sync.Mutex
			now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
			st.TelegramConfig().SetBindTokenNowFunc(func() time.Time {
				clockMu.Lock()
				defer clockMu.Unlock()
				return now
			})
			defer st.TelegramConfig().SetBindTokenNowFunc(nil)
			tokExp, _, err := st.TelegramConfig().IssueBindToken("user-1")
			require.NoError(t, err)
			clockMu.Lock()
			now = now.Add(store.BindTokenTTL + time.Second)
			clockMu.Unlock()
			n0 := len(h.fake.snapshot())
			h.pushSync(t, t07MsgUpdate(7777, "private", 7777, "/start "+tokExp))
			cfg = t07GetTgConfig(t, st)
			assert.Equal(t, int64(0), cfg.ChatID, "expired token must not bind")
			for _, rec := range h.sentSince(n0) {
				assert.NotContains(t, rec.Text, tokExp, "reply must never echo raw bind token back")
			}
		})
	})

	t.Run("legacy backfill exact predicate and unbind mid-loop fresh read", func(t *testing.T) {
		openT07BotDualStore(t, "t07-ac02-backfill", func(t *testing.T, st *store.Store) {
			// Legacy row: chat_id bound but bound_sender_id NULL.
			t07SeedBotUser(t, st, "user-1", 1001, 0, "zh")
			cardRow := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, "LegacyCbCard", []string{"confirm", "cancel"}, time.Now().Add(5*time.Minute))
			fakeD := newFakeBotClient()
			sent := t07DeliverCardWithSend(t, st, fakeD, 1001, cardRow)
			msgID := int(t07EnsureRowMsgID(t, st, cardRow.ID, sent.MessageID))

			h := startT07Bot(t, st, true)
			defer h.stop()

			// Callback on legacy un-backfilled sender must NOT backfill and must NOT confirm card.
			cbData, err := tgagent.EncodeCallbackData(cardRow.ID, "confirm")
			require.NoError(t, err)
			h.pushSync(t, t07MakeCallback(1001, "private", 1001, t07BotID, msgID, cbData))
			cfg := t07GetTgConfig(t, st)
			assert.Nil(t, cfg.BoundSenderID, "CallbackQuery must never backfill bound_sender_id")
			assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, st, "user-1", cardRow.ID), "legacy callback cannot confirm before backfill")

			// Group text message (even chatID == senderID == 1001, or mismatched) never backfills.
			h.pushSync(t, t07MsgUpdate(1001, "group", 1001, "/help"))
			cfg = t07GetTgConfig(t, st)
			assert.Nil(t, cfg.BoundSenderID, "group message must never backfill")

			// Username spoof cannot backfill: private chat 1001 with From.ID 2002 (not chatID).
			u := t07MsgUpdate(1001, "private", 2002, "/help")
			u.Message.From.UserName = "alice"
			h.pushSync(t, u)
			cfg = t07GetTgConfig(t, st)
			assert.Nil(t, cfg.BoundSenderID, "username match / wrong senderID must not backfill")

			// Exact predicate: private, non-forwarded, chatID > 0, From.ID == chatID == cfg.ChatID -> backfills and serves /help.
			h.pushSync(t, t07MsgUpdate(1001, "private", 1001, "/help"))
			cfg = t07GetTgConfig(t, st)
			require.NotNil(t, cfg.BoundSenderID, "exact private predicate backfills bound_sender_id")
			assert.Equal(t, int64(1001), *cfg.BoundSenderID)

			// Now bound_sender_id set; Web Unbind on another goroutine takes effect immediately on next message.
			require.NoError(t, st.TelegramConfig().Unbind())
			calls0 := h.llmCalls.Load()
			n0 := len(h.fake.snapshot())
			h.pushSync(t, t07MsgUpdate(1001, "private", 1001, "查我的持仓"))
			assert.Equal(t, calls0, h.llmCalls.Load(), "after Unbind old bound sender cannot reach LLM")
			for _, r := range h.sentSince(n0) {
				assert.NotEqual(t, "⏳", strings.TrimSpace(r.Text))
			}
		})
	})
}

func TestT07SendProposalCardDeliveryFailureAndDBReceiptFailure(t *testing.T) {
	openT07BotDualStore(t, "t07-ac04-delivery", func(t *testing.T, st *store.Store) {
		t07SeedBotUser(t, st, "user-1", 1001, 1001, "zh")

		t.Run("bot.Send timeout immediately marks failed delivery_unconfirmed", func(t *testing.T) {
			row := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, "SendTimeoutCard", []string{"confirm", "cancel"}, time.Now().Add(5*time.Minute))
			fake := newFakeBotClient()
			fake.sendErr = errors.New("dial tcp timeout MARKER_RAW_TRANSPORT_SECRET")
			sendProposalCard(context.Background(), fake, nil, st, "user-1", 1001, t07WireCard(row), "zh")

			got, err := st.ActionProposal().GetForUser(context.Background(), "user-1", row.ID)
			require.NoError(t, err)
			assert.Equal(t, store.ProposalStatusFailed, got.Status, "bot.Send error must not leave pending ghost")
			assert.Nil(t, got.TelegramMessageID)
			assert.Contains(t, got.Result, "delivery_unconfirmed")
			assert.NotContains(t, got.Result, "MARKER_RAW_TRANSPORT_SECRET", "stored result must not contain raw transport error string")
			pendings, err := st.ActionProposal().ListPending(context.Background(), "user-1", "telegram", got.SessionGeneration, 20)
			require.NoError(t, err)
			for _, p := range pendings {
				assert.NotEqual(t, row.ID, p.ID, "no pending row remains for failed card")
			}
		})

		t.Run("SetTelegramMessageID CAS RowsAffected==0 while still pending strips keyboard and fails", func(t *testing.T) {
			row := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, "CASConflictCard", []string{"confirm", "cancel"}, time.Now().Add(5*time.Minute))
			// Pre-existing different telegram_message_id while row still status='pending' forces RowsAffected==0 on IS NULL CAS.
			require.NoError(t, st.GormDB().Model(&store.ActionProposal{}).Where("id = ?", row.ID).Update("telegram_message_id", int64(999888)).Error)
			fake := newFakeBotClient()
			mgr := tgagent.NewManager(0, "tok", "u@example.com", "user-1", nil, tgagent.WithStore(st))
			sendProposalCard(context.Background(), fake, mgr, st, "user-1", 1001, t07WireCard(row), "zh")

			got, err := st.ActionProposal().GetForUser(context.Background(), "user-1", row.ID)
			require.NoError(t, err)
			assert.Equal(t, store.ProposalStatusFailed, got.Status, "RowsAffected==0 while pending must converge to failed")
			assert.Contains(t, got.Result, "delivery_unconfirmed")

			recs := fake.snapshot()
			sentMsgID := 0
			sawStrip := false
			for _, r := range recs {
				if r.Kind == "message" && strings.Contains(r.Text, "CASConflictCard") {
					sentMsgID = r.MessageID
				}
				if r.Kind == "markup_edit" && r.MessageID == sentMsgID && r.Text == "" {
					sawStrip = true
				}
			}
			require.NotZero(t, sentMsgID, "proposal message was sent before CAS failure")
			assert.True(t, sawStrip, "keyboard strip edit with 0 buttons must be attempted after CAS failure")
			_, _, found := mgr.ProposalMessage(row.ID)
			assert.False(t, found, "failed delivery card must not be recorded as active card message")

			// Account mutex / pending-by-action sees zero pending cards from failed delivery.
			byAct, err := st.ActionProposal().ListPendingByAction(context.Background(), "user-1", "telegram", row.ActionKind, row.SessionGeneration, "", 20)
			require.NoError(t, err)
			for _, p := range byAct {
				assert.NotEqual(t, row.ID, p.ID)
			}
		})

		t.Run("CAS failure after concurrent cancel preserves cancelled and strips keyboard", func(t *testing.T) {
			row := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, "ConcurrentCancelCard", []string{"confirm", "cancel"}, time.Now().Add(5*time.Minute))
			_, err := st.ActionProposal().Cancel(context.Background(), "user-1", row.ID, time.Now().UTC())
			require.NoError(t, err)
			fake := newFakeBotClient()
			sendProposalCard(context.Background(), fake, nil, st, "user-1", 1001, t07WireCard(row), "zh")
			got, err := st.ActionProposal().GetForUser(context.Background(), "user-1", row.ID)
			require.NoError(t, err)
			assert.Equal(t, store.ProposalStatusCancelled, got.Status, "delivery failure CAS must never overwrite cancelled")
			sawStrip := false
			for _, r := range fake.snapshot() {
				if r.Kind == "markup_edit" && r.Text == "" {
					sawStrip = true
				}
			}
			assert.True(t, sawStrip, "keyboard stripped even if row became terminal concurrently")
		})

		t.Run("successful delivery persists telegram_message_id synchronously", func(t *testing.T) {
			row := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, "NormalDeliveryCard", []string{"confirm", "cancel"}, time.Now().Add(5*time.Minute))
			fake := newFakeBotClient()
			sendProposalCard(context.Background(), fake, nil, st, "user-1", 1001, t07WireCard(row), "zh")
			got, err := st.ActionProposal().GetForUser(context.Background(), "user-1", row.ID)
			require.NoError(t, err)
			require.NotNil(t, got.TelegramMessageID, "telegram_message_id persisted before chat lane released")
			require.NotEmpty(t, fake.snapshot())
			assert.Equal(t, int64(fake.snapshot()[len(fake.snapshot())-1].MessageID), *got.TelegramMessageID)
		})
	})
}

func TestT07BotExpiredCardReplyAndStandaloneNeverExecuteRemaining(t *testing.T) {
	openT07BotDualStore(t, "t07-ac05-no-fallback", func(t *testing.T, st *store.Store) {
		t07SeedBotUser(t, st, "user-1", 1001, 1001, "zh")

		for _, mode := range []string{"standalone confirm", "prop id command", "reply to expired card", "standalone cancel"} {
			t.Run(mode, func(t *testing.T) {
				h := startT07Bot(t, st, true) // non-nil LLM -> fallthrough would send ⏳ and run model
				defer h.stop()
				keepName := "KeepPending_" + uuid.NewString()[:6]
				keepRow := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, keepName, []string{"confirm", "cancel"}, time.Now().Add(5*time.Minute))
				keepSent := t07DeliverCardWithSend(t, st, h.fake, 1001, keepRow)
				_ = keepSent
				_ = t07EnsureRowMsgID(t, st, keepRow.ID, keepSent.MessageID)

				expRow := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, "ExpiredCard", []string{"confirm", "cancel"}, time.Now().Add(5*time.Minute))
				expSent := t07DeliverCardWithSend(t, st, h.fake, 1001, expRow)
				_ = t07EnsureRowMsgID(t, st, expRow.ID, expSent.MessageID)
				require.NoError(t, st.GormDB().Model(&store.ActionProposal{}).Where("id = ?", expRow.ID).Updates(map[string]any{
					"status": store.ProposalStatusExpired, "expires_at": time.Now().Add(-time.Minute).UnixMilli(),
				}).Error)

				var tasksBefore int64
				require.NoError(t, st.GormDB().Model(&store.AgentTask{}).Where("user_id = ? AND channel = ?", "user-1", "telegram").Count(&tasksBefore).Error)
				calls0 := h.llmCalls.Load()
				n0 := len(h.fake.snapshot())

				switch mode {
				case "standalone confirm":
					h.pushSync(t, t07MsgUpdate(1001, "private", 1001, "确认"))
				case "prop id command":
					h.pushSync(t, t07MsgUpdate(1001, "private", 1001, "prop_"+strings.TrimPrefix(keepRow.ID, "prop_")))
				case "reply to expired card":
					h.pushSync(t, t07ReplyUpdate(1001, "private", 1001, int64(expSent.MessageID), t07BotID, "确认"))
				case "standalone cancel":
					h.pushSync(t, t07MsgUpdate(1001, "private", 1001, "取消"))
				}

				assert.Equal(t, store.ProposalStatusPending, t07GetCardStatus(t, st, "user-1", keepRow.ID), "%s must NOT execute remaining card", mode)
				assert.Equal(t, store.ProposalStatusExpired, t07GetCardStatus(t, st, "user-1", expRow.ID))
				assert.Zero(t, t07CountStrategyNamed(t, st, "user-1", keepName), "%s must create zero strategies", mode)
				assert.Equal(t, calls0, h.llmCalls.Load(), "%s must NOT call llmFactory", mode)
				var tasksAfter int64
				require.NoError(t, st.GormDB().Model(&store.AgentTask{}).Where("user_id = ? AND channel = ?", "user-1", "telegram").Count(&tasksAfter).Error)
				assert.Equal(t, tasksBefore, tasksAfter, "%s must not create agent task rows", mode)
				for _, r := range h.sentSince(n0) {
					assert.NotEqual(t, "⏳", strings.TrimSpace(r.Text), "%s must NOT send ⏳", mode)
				}
			})
		}
	})
}

func TestT07ConcurrentButtonAndReplyRaceSingleEffectDualDB(t *testing.T) {
	openT07BotDualStore(t, "t07-ac06-concurrency", func(t *testing.T, st *store.Store) {
		t07SeedBotUser(t, st, "user-1", 1001, 1001, "zh")
		row := t07SeedPendingStrategyCard(t, st, "user-1", 1001, 1001, "RaceOnceStrategy", []string{"confirm", "cancel"}, time.Now().Add(5*time.Minute))
		fake := newFakeBotClient()
		sent := t07DeliverCardWithSend(t, st, fake, 1001, row)
		msgID := t07EnsureRowMsgID(t, st, row.ID, sent.MessageID)

		mgrA := tgagent.NewManager(0, "tok", "a@example.com", "user-1", nil, tgagent.WithStore(st), tgagent.WithBotSelfID(t07BotID))
		mgrB := tgagent.NewManager(0, "tok", "a@example.com", "user-1", nil, tgagent.WithStore(st), tgagent.WithBotSelfID(t07BotID))

		validBtn := tgagent.TelegramCardAuth{ChatID: 1001, ChatType: "private", SenderID: 1001, MsgSenderID: t07BotID, BotSelfID: t07BotID, MsgID: msgID, IsCallback: true}
		validRep := validBtn
		validRep.IsCallback = false
		validRep.OrdinaryReply = true
		forged := validBtn
		forged.MsgID = msgID + 777

		type res struct {
			idx    int
			forged bool
			out    *tgagent.ConfirmOutcome
			err    error
		}
		start := make(chan struct{})
		resCh := make(chan res, 12)
		var wg sync.WaitGroup
		for i := 0; i < 12; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				ctx := context.Background()
				switch i % 3 {
				case 0:
					_, out, err := mgrA.HandleCallback(ctx, 1001, "user-1", row.ID, nofxiagent.ProposalOptionConfirm, "zh", validBtn)
					resCh <- res{idx: i, forged: false, out: out, err: err}
				case 1:
					_, out, err := mgrB.HandleCardReply(ctx, 1001, "user-1", row.ID, "confirm", "zh", validRep)
					resCh <- res{idx: i, forged: false, out: out, err: err}
				default:
					_, out, err := mgrB.HandleCallback(ctx, 1001, "user-1", row.ID, nofxiagent.ProposalOptionConfirm, "zh", forged)
					resCh <- res{idx: i, forged: true, out: out, err: err}
				}
			}(i)
		}
		close(start)
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("concurrent callback/reply race deadlocked")
		}
		close(resCh)

		var results []res
		for r := range resCh {
			results = append(results, r)
		}
		require.Len(t, results, 12)
		assert.Equal(t, int64(1), t07CountStrategyNamed(t, st, "user-1", "RaceOnceStrategy"), "exactly one strategy row created")
		fresh, err := st.ActionProposal().GetForUser(context.Background(), "user-1", row.ID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusConfirmed, fresh.Status)

		winners := 0
		for _, r := range results {
			if r.forged {
				assert.Error(t, r.err, "forged msgID caller must be rejected even in race")
				assert.Nil(t, r.out, "forged msgID caller must never receive card result")
				continue
			}
			if r.err == nil && r.out != nil && r.out.Result != nil {
				if r.out.Result.AlreadyProcessed {
					continue
				}
				winners++
			}
		}
		assert.Equal(t, 1, winners, "exactly one non-forged caller executes first effect; rest idempotent")
	})
}
