package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/config"
	"nofx/harness"
	"nofx/mcp"
	"nofx/store"
	tgagent "nofx/telegram/agent"
)

type botHarnessSubmitter struct {
	svc    *harness.Service
	runner *harness.TaskRunner
	wg     sync.WaitGroup
}

func (s *botHarnessSubmitter) SubmitTask(ctx context.Context, req harness.AcceptRequest) (harness.Acceptance, error) {
	acc, err := s.svc.Accept(ctx, req)
	if err != nil {
		return harness.Acceptance{}, err
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		_ = s.runner.RunOnce(context.Background())
	}()
	return acc, nil
}
func (s *botHarnessSubmitter) CancelTask(ctx context.Context, req harness.CancelRequest) (harness.CancelResult, error) {
	return s.svc.Cancel(ctx, req)
}
func (s *botHarnessSubmitter) TaskStatus(ctx context.Context, taskID string) (harness.Task, error) {
	return s.svc.Status(ctx, taskID)
}
func (s *botHarnessSubmitter) FetchEvents(ctx context.Context, taskID string, attempt int, after int64) ([]harness.Event, error) {
	return s.svc.PendingEvents(ctx, taskID, attempt, after)
}
func (s *botHarnessSubmitter) AckEvents(ctx context.Context, taskID string, attempt int, seqs []int64) (int64, error) {
	acked, err := s.svc.AckEvents(ctx, taskID, attempt, seqs)
	if err != nil {
		return 0, err
	}
	var maxSeq int64
	for _, seq := range seqs {
		if seq > maxSeq {
			maxSeq = seq
		}
	}
	_, _ = s.svc.PruneAckedEvents(ctx, taskID, attempt, maxSeq)
	return acked, nil
}

type botCaller struct{ llm mcp.AIClient }

func (c botCaller) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	return c.llm.CallWithRequestFull(req)
}

type botBackend struct {
	ag   *tgagent.Agent
	lang func() string
}

func (b botBackend) ExecuteTool(ctx context.Context, _ harness.TaskRole, req harness.ToolRequest) (harness.ToolResult, error) {
	return b.ag.ExecuteToolForHarness(ctx, req.TaskID, b.lang(), req)
}
func (b botBackend) IssueCredential(context.Context, harness.TaskRole, harness.CredentialRequest) (harness.Credential, error) {
	return harness.Credential{
		Provider: "deepseek", Model: "deepseek-chat", BaseURL: "https://model.invalid/v1",
		APIKey: "sk-bot-test", Protocol: mcp.APIProtocolOpenAIChatCompletions,
		ExpiresAt: time.Now().Add(time.Hour),
	}, nil
}
func (b botBackend) ReturnEvent(context.Context, harness.TaskRole, harness.Event) error { return nil }

func installTestBotHarness(t *testing.T, llm mcp.AIClient, st *store.Store) {
	t.Helper()
	tgagent.SetTaskSubmitterFactory(func(a *tgagent.Agent) tgagent.TaskSubmitter {
		hs, err := harness.OpenStore(filepath.Join(t.TempDir(), "bot-harness.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = hs.Close() })
		svc, err := harness.NewService(harness.ServiceConfig{
			Store:        hs,
			Caller:       botCaller{llm: llm},
			Backend:      botBackend{ag: a, lang: func() string { return st.TelegramConfig().GetLanguage() }},
			BudgetPolicy: harness.AssistantBudgetPolicy{},
			AllowedRoles: map[harness.TaskRole]bool{harness.RoleAssistant: true},
		})
		require.NoError(t, err)
		sub := &botHarnessSubmitter{svc: svc, runner: harness.NewAssistantTaskRunner(svc, hs, 10*time.Millisecond)}
		t.Cleanup(func() { sub.wg.Wait() })
		return sub
	})
	t.Cleanup(func() { tgagent.SetTaskSubmitterFactory(nil) })
}

type recordedSend struct {
	Kind       string // "message" | "edit" | "markup_edit" | "callback"
	ChatID     int64
	MessageID  int
	Text       string
	Buttons    []tgbotapi.InlineKeyboardButton
	CallbackID string
}

type fakeBotClient struct {
	mu      sync.Mutex
	nextID  int
	selfID  int64
	updates chan tgbotapi.Update
	sent    []recordedSend
	sendErr error
}

func newFakeBotClient() *fakeBotClient {
	return &fakeBotClient{updates: make(chan tgbotapi.Update, 32), nextID: 1, selfID: 100001}
}

func (f *fakeBotClient) SelfUserName() string { return "nofx_test_bot" }

func (f *fakeBotClient) SelfID() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.selfID
}

func (f *fakeBotClient) GetUpdatesChan(_ tgbotapi.UpdateConfig) tgbotapi.UpdatesChannel {
	return f.updates
}

func (f *fakeBotClient) Send(c tgbotapi.Chattable) (tgbotapi.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sendErr != nil {
		if _, isMsg := c.(tgbotapi.MessageConfig); isMsg {
			return tgbotapi.Message{}, f.sendErr
		}
	}
	switch v := c.(type) {
	case tgbotapi.MessageConfig:
		id := f.nextID
		f.nextID++
		rec := recordedSend{Kind: "message", ChatID: v.ChatID, MessageID: id, Text: v.Text}
		if km, ok := v.ReplyMarkup.(tgbotapi.InlineKeyboardMarkup); ok {
			for _, row := range km.InlineKeyboard {
				rec.Buttons = append(rec.Buttons, row...)
			}
		}
		f.sent = append(f.sent, rec)
		return tgbotapi.Message{MessageID: id, Chat: &tgbotapi.Chat{ID: v.ChatID}, Text: v.Text}, nil
	case tgbotapi.EditMessageTextConfig:
		f.sent = append(f.sent, recordedSend{Kind: "edit", ChatID: v.ChatID, MessageID: v.MessageID, Text: v.Text})
		return tgbotapi.Message{MessageID: v.MessageID, Chat: &tgbotapi.Chat{ID: v.ChatID}, Text: v.Text}, nil
	case tgbotapi.EditMessageReplyMarkupConfig:
		nButtons := 0
		var buttons []tgbotapi.InlineKeyboardButton
		if v.ReplyMarkup != nil {
			for _, row := range v.ReplyMarkup.InlineKeyboard {
				nButtons += len(row)
				buttons = append(buttons, row...)
			}
		}
		rec := recordedSend{Kind: "markup_edit", ChatID: v.ChatID, MessageID: v.MessageID, Buttons: buttons}
		if nButtons > 0 {
			rec.Text = "non-empty-markup"
		}
		f.sent = append(f.sent, rec)
		return tgbotapi.Message{MessageID: v.MessageID, Chat: &tgbotapi.Chat{ID: v.ChatID}}, nil
	case tgbotapi.CallbackConfig:
		f.sent = append(f.sent, recordedSend{Kind: "callback", Text: v.Text, CallbackID: v.CallbackQueryID})
		return tgbotapi.Message{}, nil
	default:
		return tgbotapi.Message{}, nil
	}
}

func (f *fakeBotClient) snapshot() []recordedSend {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedSend, len(f.sent))
	copy(out, f.sent)
	return out
}

type scriptedBotLLM struct {
	mu        sync.Mutex
	responses []*mcp.LLMResponse
	calls     int
}

func (s *scriptedBotLLM) SetAPIKey(_, _, _ string)                     {}
func (s *scriptedBotLLM) SetTimeout(_ time.Duration)                   {}
func (s *scriptedBotLLM) CallWithMessages(_, _ string) (string, error) { return "", nil }
func (s *scriptedBotLLM) CallWithRequest(_ *mcp.Request) (string, error) {
	return "OK", nil
}
func (s *scriptedBotLLM) CallWithRequestStream(_ *mcp.Request, onChunk func(string)) (string, error) {
	if onChunk != nil {
		onChunk("OK")
	}
	return "OK", nil
}
func (s *scriptedBotLLM) CallWithRequestFull(_ *mcp.Request) (*mcp.LLMResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls < len(s.responses) {
		r := s.responses[s.calls]
		s.calls++
		return r, nil
	}
	return &mcp.LLMResponse{Content: "OK"}, nil
}
func (s *scriptedBotLLM) set(resps ...*mcp.LLMResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.responses = resps
	s.calls = 0
}
func (s *scriptedBotLLM) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func botToolCall(id, name, args string) *mcp.LLMResponse {
	return &mcp.LLMResponse{ToolCalls: []mcp.ToolCall{{
		ID: id, Type: "function", Function: mcp.ToolCallFunction{Name: name, Arguments: args},
	}}}
}

// AC-10: Bot test double records messages, inline buttons, callbacks, and edits across
// credential interception, draft, confirm, cancel, cross-channel rejection, grid stop,
// pending cancellation update, and unbind rejection.
func TestBotLoopEndToEndEvidenceDouble(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "bot-e2e.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.GormDB().Create(&store.User{
		ID: "user-1", Email: "bob@example.com", PasswordHash: "x",
	}).Error)
	require.NoError(t, st.AIModel().Create("user-1", "m1", "DS", "deepseek", true, "sk-bot-model", ""))
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex1", UserID: "user-1", Name: "Gate", AccountName: "Gate",
		Type: "cex", ExchangeType: "gate", Enabled: true, AccountKey: "acct-1",
		APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)
	require.NoError(t, st.TelegramConfig().Save("bot-tok", ""))
	require.NoError(t, st.TelegramConfig().SetLanguage("zh"))

	// Seed a web proposal to prove cross-channel button/text rejection inside the bot loop.
	webProp := &store.ActionProposal{
		ID: "prop_web_btn", UserID: "user-1", Channel: store.AgentTaskChannelWeb,
		SessionGeneration: 0, ObjectType: "strategy", ObjectID: "s-web",
		ActionKind: nofxiagent.ProposalActionStrategyCreate, ArgsJSON: `{}`,
		Options: `[{"key":"confirm","label":"Confirm"}]`, ExpiresAt: time.Now().Add(5 * time.Minute).UnixMilli(),
	}
	require.NoError(t, st.ActionProposal().Create(context.Background(), webProp))

	// Seed grid strategy & running trader.
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "sg1", UserID: "user-1", Name: "GridS", Version: 1,
		Config: `{"strategy_type":"grid_trading","grid_config":{"symbol":"ETHUSDT","grid_count":5,"total_investment":200,"leverage":2,"upper_price":4000,"lower_price":3000}}`,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "tg1", UserID: "user-1", Name: "GridBot", AIModelID: "m1", ExchangeID: "ex1", StrategyID: "sg1",
		DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRunning, IsRunning: true, RunID: 3,
	}))
	require.NoError(t, st.GormDB().Create(&store.GridExecutionAction{
		ActionID: "gact-1", OperationID: "op-g1", AccountKey: "acct-1", TraderID: "tg1", RunID: 3,
		Symbol: "ETHUSDT", Side: "buy", Price: 3200, RequestedQuantity: 0.1, RemainingQuantity: 0.1,
		RiskIncreasing: true, ReduceOnly: false, ExchangeOrderID: "eth-ord-1", Stage: store.GridStageOpen,
	}).Error)

	var stopHits atomic.Int64
	var curOp atomic.Value
	curOp.Store(map[string]any{
		"operation_id": "op_tg_grid_1", "trader_id": "tg1",
		"status": store.StopOperationSucceeded, "intent_written": true, "authority_revoked": true,
		"cancel_items": []map[string]any{{"order_id": "eth-ord-1", "status": store.GridCancelStatusPending}},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/models":
			_, _ = w.Write([]byte(`[{"id":"m1","name":"DS","provider":"deepseek","enabled":true}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/exchanges":
			_, _ = w.Write([]byte(`[{"id":"ex1","name":"Gate","exchange_type":"gate","account_name":"Gate","enabled":true}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/strategies":
			_, _ = w.Write([]byte(`[{"id":"sg1","name":"GridS"}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/my-traders":
			_, _ = w.Write([]byte(`[{"trader_id":"tg1","trader_name":"GridBot","is_running":true}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/account":
			_, _ = w.Write([]byte(`{"total_equity":1000}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/statistics":
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/traders/tg1/stop-context":
			_, _ = w.Write([]byte(`{"trader_id":"tg1","operation_id":"op_tg_grid_1","in_flight_may_fill":true,"in_flight_warning":"已停止。检查点之后已经送达交易所的订单/请求无法撤回，可能仍会成交。","positions_retained":true,"protection_retained":true,"grid_cancel_scope":null,"cancel_changes_nothing":true}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/traders/tg1/stop":
			stopHits.Add(1)
			_ = json.NewEncoder(w).Encode(curOp.Load())
		case r.Method == http.MethodGet && r.URL.Path == "/api/traders/tg1/stop-operations/op_tg_grid_1":
			_ = json.NewEncoder(w).Encode(curOp.Load())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	var port int
	_, err = fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &port)
	require.NoError(t, err)

	fake := newFakeBotClient()
	llm := &scriptedBotLLM{}
	installTestBotHarness(t, llm, st)
	var allowPerm atomic.Bool
	allowPerm.Store(true)

	done := make(chan struct{})
	go func() {
		defer close(done)
		runBotLoop(context.Background(), fake, &config.Config{APIServerPort: port}, st,
			func(rc *botRuntimeConfig) {
				rc.asyncUpdates = false
				rc.pollInterval = 15 * time.Millisecond
				rc.enableStopPolling = true
				rc.llmFactory = func(_ *store.Store, _ string) mcp.AIClient { return llm }
				rc.managerOpts = []tgagent.ManagerOption{
					tgagent.WithPermissionProvider(func(_ string, _ int64, _ string) (bool, string) { return allowPerm.Load(), "revoked" }),
				}
			},
		)
	}()

	// 1. Bind private chat 42 via Web-issued one-time bind token.
	bindTok, _, err := st.TelegramConfig().IssueBindToken("user-1")
	require.NoError(t, err)
	fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: 42, Type: "private"}, From: &tgbotapi.User{ID: 42, UserName: "bob"}, Text: "/start " + bindTok}}
	// 2. Credential message is intercepted BEFORE LLM or tasks.
	fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: 42, Type: "private"}, From: &tgbotapi.User{ID: 42, UserName: "bob"}, Text: "api_key=leak_me_1234567890"}}
	// 3. Draft strategy card sent with inline buttons.
	llm.set(botToolCall("s1", "draft_strategy_action", `{"action":"create","name":"BotStrat"}`), &mcp.LLMResponse{Content: "草案已发送"})
	fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: 42, Type: "private"}, From: &tgbotapi.User{ID: 42, UserName: "bob"}, Text: "起草 BotStrat"}}
	// 4. Text prop_ command is list-only non-executing; Web proposal button callback rejected as cross-channel.
	fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: 42, Type: "private"}, From: &tgbotapi.User{ID: 42, UserName: "bob"}, Text: "确认 prop_web_btn"}}
	webCbData, encErr := tgagent.EncodeCallbackData(webProp.ID, nofxiagent.ProposalOptionConfirm)
	require.NoError(t, encErr)
	fake.updates <- tgbotapi.Update{CallbackQuery: &tgbotapi.CallbackQuery{
		ID: "cb-web-cross", Data: webCbData, From: &tgbotapi.User{ID: 42},
		Message: &tgbotapi.Message{MessageID: 77777, Chat: &tgbotapi.Chat{ID: 42, Type: "private"}, From: &tgbotapi.User{ID: fake.SelfID()}},
	}}

	// Wait briefly by closing updates only after deterministic roundtrips via sync barrier.
	require.Eventually(t, func() bool {
		return len(fake.snapshot()) >= 6
	}, 5*time.Second, 10*time.Millisecond)

	// Confirm the drafted strategy card via inline button callback.
	var stratCard recordedSend
	for _, s := range fake.snapshot() {
		if s.Kind == "message" && len(s.Buttons) == 2 && strings.Contains(s.Text, "BotStrat") {
			stratCard = s
			break
		}
	}
	require.NotZero(t, stratCard.MessageID, "expected inline proposal card for BotStrat")
	assert.Contains(t, stratCard.Text, "确认创建策略")
	assert.NotContains(t, stratCard.Text, "数据可靠性", "v2 cards omit generic data reliability block")
	fake.updates <- tgbotapi.Update{CallbackQuery: &tgbotapi.CallbackQuery{
		ID: "cb-1", Data: *stratCard.Buttons[0].CallbackData, From: &tgbotapi.User{ID: 42},
		Message: &tgbotapi.Message{MessageID: stratCard.MessageID, Chat: &tgbotapi.Chat{ID: 42, Type: "private"}, From: &tgbotapi.User{ID: fake.SelfID()}},
	}}
	require.Eventually(t, func() bool {
		list, _ := st.Strategy().List("user-1")
		return len(list) == 2
	}, 5*time.Second, 10*time.Millisecond)

	// 5. Draft grid stop preview -> cancel via button (0 stop hits).
	llm.set(botToolCall("g1", "draft_trader_action", `{"action":"stop","trader_id":"tg1"}`), &mcp.LLMResponse{Content: "预览已发送"})
	fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: 42, Type: "private"}, From: &tgbotapi.User{ID: 42, UserName: "bob"}, Text: "停止 GridBot"}}
	var stopCard1 recordedSend
	require.Eventually(t, func() bool {
		for _, s := range fake.snapshot() {
			if s.Kind == "message" && len(s.Buttons) == 2 && strings.Contains(s.Text, "eth-ord-1") {
				stopCard1 = s
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	fake.updates <- tgbotapi.Update{CallbackQuery: &tgbotapi.CallbackQuery{
		ID: "cb-cancel", Data: *stopCard1.Buttons[1].CallbackData, From: &tgbotapi.User{ID: 42},
		Message: &tgbotapi.Message{MessageID: stopCard1.MessageID, Chat: &tgbotapi.Chat{ID: 42, Type: "private"}, From: &tgbotapi.User{ID: fake.SelfID()}},
	}}
	require.Eventually(t, func() bool {
		for _, s := range fake.snapshot() {
			if s.Kind == "edit" && s.MessageID == stopCard1.MessageID && strings.Contains(s.Text, "零撤单") {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	assert.Zero(t, stopHits.Load())

	// 6. Draft grid stop again -> confirm via button -> original message updated with pending status,
	// then pollStopUpdates edits the SAME message in place once cancel resolves (no duplicate message!).
	llm.set(botToolCall("g2", "draft_trader_action", `{"action":"stop","trader_id":"tg1"}`), &mcp.LLMResponse{Content: "再次预览"})
	fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: 42, Type: "private"}, From: &tgbotapi.User{ID: 42, UserName: "bob"}, Text: "停止 GridBot"}}
	var stopCard2 recordedSend
	require.Eventually(t, func() bool {
		for _, s := range fake.snapshot() {
			if s.Kind == "message" && s.MessageID > stopCard1.MessageID && len(s.Buttons) == 2 && strings.Contains(s.Text, "eth-ord-1") {
				stopCard2 = s
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	msgCountBeforeStop := 0
	for _, s := range fake.snapshot() {
		if s.Kind == "message" {
			msgCountBeforeStop++
		}
	}
	fake.updates <- tgbotapi.Update{CallbackQuery: &tgbotapi.CallbackQuery{
		ID: "cb-stop-ok", Data: *stopCard2.Buttons[0].CallbackData, From: &tgbotapi.User{ID: 42},
		Message: &tgbotapi.Message{MessageID: stopCard2.MessageID, Chat: &tgbotapi.Chat{ID: 42, Type: "private"}, From: &tgbotapi.User{ID: fake.SelfID()}},
	}}
	require.Eventually(t, func() bool {
		return stopHits.Load() == 1
	}, 5*time.Second, 10*time.Millisecond)
	curOp.Store(map[string]any{
		"operation_id": "op_tg_grid_1", "trader_id": "tg1",
		"status": store.StopOperationSucceeded, "intent_written": true, "authority_revoked": true,
		"cancel_items": []map[string]any{{"order_id": "eth-ord-1", "status": store.GridCancelStatusCancelled}},
	})
	require.Eventually(t, func() bool {
		for _, s := range fake.snapshot() {
			if s.Kind == "edit" && s.MessageID == stopCard2.MessageID && strings.Contains(s.Text, "eth-ord-1: cancelled") {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	msgCountAfterStop := 0
	for _, s := range fake.snapshot() {
		if s.Kind == "message" {
			msgCountAfterStop++
		}
	}
	assert.Equal(t, msgCountBeforeStop, msgCountAfterStop, "pending cancel resolution must edit in place without new messages")

	// 7. Draft another strategy, revoke permission, confirm button must be rejected!
	llm.set(botToolCall("s2", "draft_strategy_action", `{"action":"create","name":"BlockedStrat"}`), &mcp.LLMResponse{Content: "ok"})
	fake.updates <- tgbotapi.Update{Message: &tgbotapi.Message{Chat: &tgbotapi.Chat{ID: 42, Type: "private"}, From: &tgbotapi.User{ID: 42, UserName: "bob"}, Text: "起草 BlockedStrat"}}
	var blockedCard recordedSend
	require.Eventually(t, func() bool {
		for _, s := range fake.snapshot() {
			if s.Kind == "message" && len(s.Buttons) == 2 && strings.Contains(s.Text, "BlockedStrat") {
				blockedCard = s
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	allowPerm.Store(false)
	fake.updates <- tgbotapi.Update{CallbackQuery: &tgbotapi.CallbackQuery{
		ID: "cb-perm-denied", Data: *blockedCard.Buttons[0].CallbackData, From: &tgbotapi.User{ID: 42},
		Message: &tgbotapi.Message{MessageID: blockedCard.MessageID, Chat: &tgbotapi.Chat{ID: 42, Type: "private"}, From: &tgbotapi.User{ID: fake.SelfID()}},
	}}
	require.Eventually(t, func() bool {
		for _, s := range fake.snapshot() {
			if s.Kind == "callback" && s.CallbackID == "cb-perm-denied" && strings.Contains(s.Text, "绑定或权限已变化") {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond)
	blockedEdits := 0
	for _, s := range fake.snapshot() {
		if (s.Kind == "edit" || s.Kind == "markup_edit") && s.MessageID == blockedCard.MessageID {
			blockedEdits++
		}
	}
	assert.Zero(t, blockedEdits, "rejected permission callback must leave original card message and keyboard untouched")
	blockedPID, _, cbOK := tgagent.DecodeCallbackData(*blockedCard.Buttons[0].CallbackData)
	require.True(t, cbOK)
	blockedRow, err := st.ActionProposal().GetForUser(context.Background(), "user-1", blockedPID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusPending, blockedRow.Status)

	// 8. Close updates channel and assert full bot evidence transcript.
	close(fake.updates)
	<-done

	records := fake.snapshot()
	var sawRedirect, sawCrossReject bool
	for _, r := range records {
		if strings.Contains(r.Text, "交易所配置") && !strings.Contains(r.Text, "leak_me_1234567890") {
			sawRedirect = true
		}
		if strings.Contains(r.Text, "跨渠道确认") {
			sawCrossReject = true
		}
		assert.NotContains(t, r.Text, "leak_me_1234567890")
	}
	assert.True(t, sawRedirect, "credential message must be redirected to Exchange configuration page")
	assert.True(t, sawCrossReject, "web proposal reference in Telegram must be rejected")

	// Web proposal untouched.
	gotWeb, err := st.ActionProposal().GetForUser(context.Background(), "user-1", webProp.ID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusPending, gotWeb.Status)
}
