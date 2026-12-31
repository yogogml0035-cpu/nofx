package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
	"nofx/auth"
	"nofx/config"
	"nofx/manager"
	"nofx/mcp"
	"nofx/store"
	telegrambot "nofx/telegram"
)

func openT07APIDualStore(t *testing.T, tag string, fn func(t *testing.T, st *store.Store)) {
	t.Helper()
	t.Run(tag+"/sqlite", func(t *testing.T) {
		st, err := store.New(t.TempDir() + "/t07-api.db")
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
		isoDB := baseCfg.DBName + "_t07api_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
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

type apiFakeBot struct {
	mu      sync.Mutex
	updates chan tgbotapi.Update
	nextID  int
	sent    []tgbotapi.Message
	texts   []string
}

func newAPIFakeBot() *apiFakeBot {
	return &apiFakeBot{updates: make(chan tgbotapi.Update, 64), nextID: 1000}
}

func (b *apiFakeBot) SelfUserName() string { return "api_t07_bot" }
func (b *apiFakeBot) SelfID() int64        { return 100001 }
func (b *apiFakeBot) GetUpdatesChan(_ tgbotapi.UpdateConfig) tgbotapi.UpdatesChannel {
	return b.updates
}

func (b *apiFakeBot) Send(c tgbotapi.Chattable) (tgbotapi.Message, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	switch v := c.(type) {
	case tgbotapi.MessageConfig:
		b.texts = append(b.texts, v.Text)
		m := tgbotapi.Message{MessageID: b.nextID, Chat: &tgbotapi.Chat{ID: v.ChatID, Type: "private"}, Text: v.Text}
		b.sent = append(b.sent, m)
		return m, nil
	default:
		return tgbotapi.Message{MessageID: b.nextID}, nil
	}
}

func (b *apiFakeBot) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.sent)
}

func doJWTRequest(router http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestT07BindTokenHTTPIssueAndSameStoreBotConsumption(t *testing.T) {
	openT07APIDualStore(t, "t07-bind-e2e", func(t *testing.T, st *store.Store) {
		require.NoError(t, st.GormDB().Create(&store.User{
			ID: "user-a", Email: "a@example.com", PasswordHash: "x",
		}).Error)
		jwt, err := auth.GenerateJWT("user-a", "a@example.com")
		require.NoError(t, err)

		tm := manager.NewTraderManager()
		t.Cleanup(tm.StopAll)
		srv := NewServer(tm, st, nil, 0)

		// Unauthenticated request rejected by real JWT middleware.
		unauth := doJWTRequest(srv.router, http.MethodPost, "/api/telegram/bind-token", "", nil)
		assert.Equal(t, http.StatusUnauthorized, unauth.Code, "bind-token endpoint must require authentication")

		// Authenticated HTTP issues token contract.
		issueRec := doJWTRequest(srv.router, http.MethodPost, "/api/telegram/bind-token", jwt, nil)
		require.Equal(t, http.StatusOK, issueRec.Code, "body: %s", issueRec.Body.String())
		var issueBody map[string]any
		require.NoError(t, json.Unmarshal(issueRec.Body.Bytes(), &issueBody))
		raw1, _ := issueBody["token"].(string)
		cmd1, _ := issueBody["command"].(string)
		expStr, _ := issueBody["expires_at"].(string)
		assert.Len(t, raw1, 64)
		assert.Equal(t, "/start "+raw1, cmd1)
		assert.EqualValues(t, 120, issueBody["expires_in_seconds"])
		expTime, parseErr := time.Parse(time.RFC3339, expStr)
		require.NoError(t, parseErr, "expires_at is RFC3339")
		assert.WithinDuration(t, time.Now().UTC().Add(120*time.Second), expTime, 10*time.Second)

		// Start real bot update handler on the SAME *store.Store (matches main.go wiring).
		fake := newAPIFakeBot()
		var llmCalls atomic.Int64
		done := make(chan struct{})
		go func() {
			defer close(done)
			telegrambot.RunBotLoop(context.Background(), fake, &config.Config{}, st,
				telegrambot.WithLLMFactory(func(_ *store.Store, _ string) mcp.AIClient {
					llmCalls.Add(1)
					return nil
				}))
		}()
		defer func() {
			close(fake.updates)
			<-done
		}()

		// Consume token via private /start <token> on bot.
		n0 := fake.count()
		fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{
			MessageID: 10, Chat: &tgbotapi.Chat{ID: 4242, Type: "private"},
			From: &tgbotapi.User{ID: 4242, UserName: "alice_tg"}, Text: fmt.Sprintf("/start %s", raw1),
		}}
		require.Eventually(t, func() bool {
			cfg, gerr := st.TelegramConfig().Get()
			return gerr == nil && cfg.ChatID == 4242
		}, 5*time.Second, 10*time.Millisecond)
		require.Eventually(t, func() bool { return fake.count() > n0 }, 5*time.Second, 5*time.Millisecond)
		cfg, err := st.TelegramConfig().Get()
		require.NoError(t, err)
		require.NotNil(t, cfg.BoundSenderID)
		assert.Equal(t, int64(4242), *cfg.BoundSenderID)
		assert.False(t, cfg.BoundAt.IsZero())
		assert.Equal(t, int64(0), llmCalls.Load(), "binding never calls LLM")

		// Replay same token from attacker chat cannot hijack already bound bot.
		n1 := fake.count()
		fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{
			MessageID: 11, Chat: &tgbotapi.Chat{ID: 9999, Type: "private"},
			From: &tgbotapi.User{ID: 9999}, Text: fmt.Sprintf("/start %s", raw1),
		}}
		require.Eventually(t, func() bool { return fake.count() > n1 }, 5*time.Second, 5*time.Millisecond)
		cfg, err = st.TelegramConfig().Get()
		require.NoError(t, err)
		assert.Equal(t, int64(4242), cfg.ChatID)

		// Issue token 2 via HTTP, then real HTTP Unbind invalidates it and clears binding.
		issue2 := doJWTRequest(srv.router, http.MethodPost, "/api/telegram/bind-token", jwt, nil)
		require.Equal(t, http.StatusOK, issue2.Code)
		var body2 map[string]any
		require.NoError(t, json.Unmarshal(issue2.Body.Bytes(), &body2))
		raw2 := body2["token"].(string)

		delRec := doJWTRequest(srv.router, http.MethodDelete, "/api/telegram/binding", jwt, nil)
		require.Equal(t, http.StatusOK, delRec.Code)
		cfg, err = st.TelegramConfig().Get()
		require.NoError(t, err)
		assert.Equal(t, int64(0), cfg.ChatID)
		assert.Equal(t, "", cfg.Username)
		assert.Nil(t, cfg.BoundSenderID)
		assert.True(t, cfg.BoundAt.IsZero())

		n2 := fake.count()
		fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{
			MessageID: 12, Chat: &tgbotapi.Chat{ID: 8888, Type: "private"},
			From: &tgbotapi.User{ID: 8888}, Text: "/start " + raw2,
		}}
		fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{
			MessageID: 13, Chat: &tgbotapi.Chat{ID: 8888, Type: "private"},
			From: &tgbotapi.User{ID: 8888}, Text: "/start",
		}}
		require.Eventually(t, func() bool { return fake.count() >= n2+2 }, 5*time.Second, 10*time.Millisecond)
		cfg, err = st.TelegramConfig().Get()
		require.NoError(t, err)
		assert.Equal(t, int64(0), cfg.ChatID, "neither token invalidated by HTTP Unbind nor bare /start can bind")
		assert.Nil(t, cfg.BoundSenderID)
	})
}

func TestT07WebHTTPChannelIsolationAndTelegramCallbackRefusal(t *testing.T) {
	openT07APIDualStore(t, "t07-channel-http", func(t *testing.T, st *store.Store) {
		require.NoError(t, st.GormDB().Create(&store.User{ID: "user-a", Email: "a@example.com", PasswordHash: "x"}).Error)
		jwt, err := auth.GenerateJWT("user-a", "a@example.com")
		require.NoError(t, err)

		tm := manager.NewTraderManager()
		t.Cleanup(tm.StopAll)
		srv := NewServer(tm, st, nil, 0)
		ag := nofxiagent.New(tm, st, nofxiagent.DefaultConfig(), slog.Default())
		srv.RegisterAgentHandler(nofxiagent.NewWebHandler(ag, slog.Default()))

		ctx := context.Background()
		webGen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", "web")
		require.NoError(t, err)
		tgGen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", "telegram")
		require.NoError(t, err)
		cfgJSON, _ := json.Marshal(store.GetDefaultStrategyConfig("zh"))

		mkCard := func(channel, name string) *store.ActionProposal {
			env, _ := json.Marshal(map[string]any{
				"binding": map[string]any{"user_id": "user-a", "chat_id": 0, "bound_at_nano": 0},
				"payload": map[string]any{"strategy_id": "s-" + uuid.NewString()[:8], "name": name, "config_json": string(cfgJSON)},
			})
			p := &store.ActionProposal{
				UserID: "user-a", Channel: channel, SessionGeneration: tgGen,
				ObjectType: "strategy", ObjectID: name, ActionKind: nofxiagent.ProposalActionStrategyCreate,
				ArgsJSON: string(env), Lang: "zh", Title: name, Summary: name,
				Options:   `[{"key":"confirm","label":"确认"},{"key":"cancel","label":"取消"}]`,
				ExpiresAt: time.Now().Add(5 * time.Minute).UnixMilli(),
			}
			if channel == store.AgentTaskChannelWeb {
				p.SessionGeneration = webGen
			}
			require.NoError(t, st.ActionProposal().Create(ctx, p))
			return p
		}

		tgCard := mkCard("telegram", "TgOnlyCardT07")

		// Telegram card via Web HTTP confirm -> 404, 0 side effects, card stays pending.
		cRec := doJWTRequest(srv.router, http.MethodPost, "/api/agent/proposals/"+tgCard.ID+"/confirm", jwt,
			map[string]any{"option": "confirm", "session_version": webGen})
		assert.Equal(t, http.StatusNotFound, cRec.Code, "body: %s", cRec.Body.String())
		got, err := st.ActionProposal().GetForUser(ctx, "user-a", tgCard.ID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusPending, got.Status)

		// Telegram card via Web HTTP cancel -> 404, card stays pending.
		kRec := doJWTRequest(srv.router, http.MethodPost, "/api/agent/proposals/"+tgCard.ID+"/cancel", jwt,
			map[string]any{"session_version": webGen})
		assert.Equal(t, http.StatusNotFound, kRec.Code, "body: %s", kRec.Body.String())
		got, err = st.ActionProposal().GetForUser(ctx, "user-a", tgCard.ID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusPending, got.Status)
		var created int64
		require.NoError(t, st.GormDB().Model(&store.Strategy{}).Where("user_id = ? AND name = ?", "user-a", "TgOnlyCardT07").Count(&created).Error)
		assert.Zero(t, created)

		// Positive control: Web card via Web HTTP cancel works (200), proving endpoints & auth are functional.
		webCard := mkCard(store.AgentTaskChannelWeb, "WebCtrlCardT07")
		wcRec := doJWTRequest(srv.router, http.MethodPost, "/api/agent/proposals/"+webCard.ID+"/cancel", jwt,
			map[string]any{"session_version": webGen})
		require.Equal(t, http.StatusOK, wcRec.Code, "body: %s", wcRec.Body.String())
		wGot, err := st.ActionProposal().GetForUser(ctx, "user-a", webCard.ID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusCancelled, wGot.Status)
	})
}
