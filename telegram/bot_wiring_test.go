package telegram

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/config"
	"nofx/manager"
	"nofx/mcp"
	"nofx/store"
	tgagent "nofx/telegram/agent"
)

type spyManualTradeExecutor struct {
	calls atomic.Int64
}

func (s *spyManualTradeExecutor) ExecuteManualTrade(_ context.Context, _, _, _ string, spec tgagent.ManualTradeSpec) (map[string]any, error) {
	s.calls.Add(1)
	return map[string]any{"status": "submitted", "symbol": spec.Symbol, "stage": "sent"}, nil
}

func TestWithManualTradeExecutorWiring(t *testing.T) {
	assert.Nil(t, NewAgentManualTradeExecutor(nil), "nil agent must yield nil executor instead of panicking")

	st, err := store.New(filepath.Join(t.TempDir(), "tg-wiring.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	cfg := &botRuntimeConfig{}
	WithManualTradeExecutor(nil)(cfg)
	assert.Empty(t, cfg.managerOpts, "nil executor must not register an option")

	coreAgent := nofxiagent.New(manager.NewTraderManager(), st, nofxiagent.DefaultConfig(), slog.Default())
	adapted := NewAgentManualTradeExecutor(coreAgent)
	require.NotNil(t, adapted)
	WithManualTradeExecutor(adapted)(cfg)
	assert.Len(t, cfg.managerOpts, 1, "non-nil agent executor must be registered on botRuntimeConfig")

	// Prove WithManualTradeExecutor passed into runBotLoop actually reaches the agent manager.
	require.NoError(t, st.GormDB().Create(&store.User{
		ID: "user-w", Email: "w@example.com", PasswordHash: "x",
	}).Error)
	require.NoError(t, st.AIModel().Create("user-w", "mw", "DS", "deepseek", true, "sk-wire", ""))
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-w", UserID: "user-w", Name: "Gate", AccountName: "Gate",
		Type: "cex", ExchangeType: "gate", Enabled: true, AccountKey: "acct-w",
		APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)
	require.NoError(t, st.TelegramConfig().Save("tok-w", ""))
	require.NoError(t, st.TelegramConfig().SetLanguage("zh"))

	spy := &spyManualTradeExecutor{}
	fake := newFakeBotClient()
	llm := &scriptedBotLLM{}
	installTestBotHarness(t, llm, st)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runBotLoop(context.Background(), fake, &config.Config{APIServerPort: 0}, st,
			WithManualTradeExecutor(spy),
			func(rc *botRuntimeConfig) {
				rc.asyncUpdates = false
				rc.llmFactory = func(_ *store.Store, _ string) mcp.AIClient { return llm }
				rc.managerOpts = append(rc.managerOpts,
					tgagent.WithPermissionProvider(func(_ string, _ int64, _ string) (bool, string) { return true, "" }),
					tgagent.WithEquityFetcher(func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
						return 1000, 1000, 100000, nil
					}),
				)
			},
		)
	}()

	bindTokW, _, tokErrW := st.TelegramConfig().IssueBindToken("user-w")
	require.NoError(t, tokErrW)
	fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: 77, Type: "private"}, From: &tgbotapi.User{ID: 77, UserName: "wire"}, Text: "/start " + bindTokW}}
	require.Eventually(t, func() bool {
		return len(fake.snapshot()) >= 1
	}, 5*time.Second, 10*time.Millisecond)

	llm.set(botToolCall("t1", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-w","notional_usd":100,"stop_loss":90000,"take_profit":105000}`),
		&mcp.LLMResponse{Content: "已起草"})
	fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: 77, Type: "private"}, From: &tgbotapi.User{ID: 77, UserName: "wire"}, Text: "手动开多"}}
	var card recordedSend
	require.Eventually(t, func() bool {
		for _, s := range fake.snapshot() {
			if s.Kind == "message" && len(s.Buttons) == 2 && strings.Contains(s.Text, "BTCUSDT") {
				card = s
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)

	fake.updates <- tgbotapi.Update{CallbackQuery: &tgbotapi.CallbackQuery{
		ID: "cb-trade-ok", Data: *card.Buttons[0].CallbackData, From: &tgbotapi.User{ID: 77},
		Message: &tgbotapi.Message{MessageID: card.MessageID, Chat: &tgbotapi.Chat{ID: 77, Type: "private"}, From: &tgbotapi.User{ID: fake.SelfID()}},
	}}
	require.Eventually(t, func() bool { return spy.calls.Load() == 1 }, 5*time.Second, 10*time.Millisecond)

	close(fake.updates)
	<-done
}

func TestDefaultEquityFetcherWiringReadsStatesMap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/exchanges/account-state" {
			assert.True(t, strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "))
			_, _ = w.Write([]byte(`{"states":{"ex-w":{"exchange_id":"ex-w","status":"ok","total_equity":1000,"available_balance":850}}}`))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	_, portStr, _ := strings.Cut(srv.Listener.Addr().String(), ":")
	port, err := strconv.Atoi(portStr)
	require.NoError(t, err)

	st, err := store.New(filepath.Join(t.TempDir(), "tg-eq-wiring.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.GormDB().Create(&store.User{
		ID: "user-eq", Email: "eq@example.com", PasswordHash: "x",
	}).Error)
	require.NoError(t, st.AIModel().Create("user-eq", "meq", "DS", "deepseek", true, "sk-eq", ""))
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-w", UserID: "user-eq", Name: "Gate", AccountName: "Gate",
		Type: "cex", ExchangeType: "gate", Enabled: true, AccountKey: "acct-eq",
		APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)
	require.NoError(t, st.TelegramConfig().Save("tok-eq", ""))
	require.NoError(t, st.TelegramConfig().SetLanguage("zh"))

	fake := newFakeBotClient()
	llm := &scriptedBotLLM{}
	installTestBotHarness(t, llm, st)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runBotLoop(context.Background(), fake, &config.Config{APIServerPort: port}, st,
			func(rc *botRuntimeConfig) {
				rc.asyncUpdates = false
				rc.llmFactory = func(_ *store.Store, _ string) mcp.AIClient { return llm }
				rc.managerOpts = append(rc.managerOpts,
					tgagent.WithPermissionProvider(func(_ string, _ int64, _ string) (bool, string) { return true, "" }),
				)
			},
		)
	}()

	bindTokE, _, tokErrE := st.TelegramConfig().IssueBindToken("user-eq")
	require.NoError(t, tokErrE)
	fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: 88, Type: "private"}, From: &tgbotapi.User{ID: 88, UserName: "eq"}, Text: "/start " + bindTokE}}
	require.Eventually(t, func() bool {
		return len(fake.snapshot()) >= 1
	}, 5*time.Second, 10*time.Millisecond)

	llm.set(botToolCall("t1", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-w","notional_usd":100,"stop_loss":90000,"take_profit":105000}`),
		&mcp.LLMResponse{Content: "已起草"})
	fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: 88, Type: "private"}, From: &tgbotapi.User{ID: 88, UserName: "eq"}, Text: "手动开多"}}
	require.Eventually(t, func() bool {
		for _, s := range fake.snapshot() {
			if s.Kind == "message" && len(s.Buttons) == 2 && strings.Contains(s.Text, "BTCUSDT") && strings.Contains(s.Text, "1000.00") {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)

	close(fake.updates)
	<-done
}
