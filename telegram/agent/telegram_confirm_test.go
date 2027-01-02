package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/mcp"
	"nofx/store"
)

type tgTestEnv struct {
	t         *testing.T
	st        *store.Store
	srv       *httptest.Server
	port      int
	startHits atomic.Int64
	stopHits  atomic.Int64
	writeHits atomic.Int64
	stopResp  atomic.Value // *stopOperationResponse
	stopOpID  string
	now       time.Time
}

func newTGTestEnv(t *testing.T) *tgTestEnv {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "tg-confirm.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	// Seed bound user and Telegram binding.
	require.NoError(t, st.GormDB().Create(&store.User{
		ID: "user-a", Email: "alice@example.com", PasswordHash: "x",
	}).Error)
	require.NoError(t, st.TelegramConfig().Save("bot-token-test", ""))
	require.NoError(t, st.TelegramConfig().BindUser(1001, "@alice"))
	require.NoError(t, st.TelegramConfig().SetLanguage("zh"))

	// Seed enabled model & exchange (with verified account_key).
	require.NoError(t, st.AIModel().Create("user-a", "model-1", "DeepSeek", "deepseek", true, "model-key-for-test-only", ""))
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-1", UserID: "user-a", Name: "Gate Main", AccountName: "Gate Main",
		Type: "cex", ExchangeType: "gate", Enabled: true, AccountKey: "acct-gate-1",
		APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)

	env := &tgTestEnv{t: t, st: st, now: time.Now().UTC()}
	env.stopResp.Store(&stopOperationResponse{})

	env.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/models":
			_, _ = w.Write([]byte(`[{"id":"model-1","name":"DeepSeek","provider":"deepseek","enabled":true}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/exchanges":
			_, _ = w.Write([]byte(`[{"id":"ex-1","name":"Gate Main","exchange_type":"gate","account_name":"Gate Main","enabled":true}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/strategies":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/my-traders":
			_, _ = w.Write([]byte(`[]`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start"):
			env.startHits.Add(1)
			_, _ = w.Write([]byte(`{"ok":true,"status":"running"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/stop"):
			env.stopHits.Add(1)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			opID, _ := body["request_id"].(string)
			resp := env.stopResp.Load().(*stopOperationResponse)
			if resp == nil || resp.OperationID == "" {
				resp = &stopOperationResponse{
					OperationID: opID, Status: store.StopOperationSucceeded,
					IntentWritten: true, AuthorityRevoked: true,
				}
			}
			_ = json.NewEncoder(w).Encode(resp)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/stop-context"):
			_, _ = w.Write([]byte(`{"trader_id":"grid-1","operation_id":"op_grid_1","in_flight_may_fill":true,"in_flight_warning":"已停止。检查点之后已经送达交易所的订单/请求无法撤回，可能仍会成交。","positions_retained":true,"protection_retained":true,"grid_cancel_scope":null,"cancel_changes_nothing":true}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/stop-operations/"):
			resp := env.stopResp.Load().(*stopOperationResponse)
			_ = json.NewEncoder(w).Encode(resp)
		default:
			if r.Method != http.MethodGet {
				env.writeHits.Add(1)
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}
	}))
	t.Cleanup(env.srv.Close)
	_, err = fmt.Sscanf(env.srv.Listener.Addr().String(), "127.0.0.1:%d", &env.port)
	require.NoError(t, err)
	return env
}

func (e *tgTestEnv) newManager(llm *mockLLM, extraOpts ...ManagerOption) *Manager {
	t := e.t
	opts := append([]ManagerOption{
		WithStore(e.st),
		WithBotSelfID(testBotSelfID),
		WithClock(func() time.Time { return e.now }),
		WithLangFunc(func() string { return "zh" }),
	}, extraOpts...)
	mgr := NewManager(e.port, "tok", "alice@example.com", "user-a", mockGetLLM(llm), opts...)
	SetTaskSubmitterFactory(func(a *Agent) TaskSubmitter {
		return newTestHarnessSubmitter(t, a)
	})
	t.Cleanup(func() { SetTaskSubmitterFactory(nil) })
	return mgr
}

func fnCall(id, name, args string) *mcp.LLMResponse {
	return &mcp.LLMResponse{
		ToolCalls: []mcp.ToolCall{{
			ID:   id,
			Type: "function",
			Function: mcp.ToolCallFunction{
				Name:      name,
				Arguments: args,
			},
		}},
	}
}

// AC-01, AC-02, AC-03: Channel isolation, draft -> confirm create (stopped by default),
// and separate start confirmation with re-verification.
func TestTelegramChannelIsolationDraftCreateStoppedAndSeparateStart(t *testing.T) {
	env := newTGTestEnv(t)

	// Seed a web-channel session & pending proposal that must remain completely untouched.
	_, _, err := env.st.AgentTask().CreateTask(context.Background(), store.CreateAgentTaskRequest{
		ID: "web-task-1", UserID: "user-a", Channel: store.AgentTaskChannelWeb,
		SessionGeneration: 0, RequestID: "web-req-1", RequestDigest: "d1",
		Role: store.AgentTaskRoleAssistant, InputJSON: `{"msg":"web"}`,
		Deadline: env.now.Add(10 * time.Minute),
	})
	require.NoError(t, err)
	webProp := &store.ActionProposal{
		ID: "prop_web_only", UserID: "user-a", Channel: store.AgentTaskChannelWeb,
		SessionGeneration: 0, ObjectType: "strategy", ObjectID: "s-web",
		ActionKind: nofxiagent.ProposalActionStrategyCreate, ArgsJSON: `{}`,
		Options: `[{"key":"confirm","label":"Confirm"}]`, ExpiresAt: env.now.Add(5 * time.Minute).UnixMilli(),
	}
	require.NoError(t, env.st.ActionProposal().Create(context.Background(), webProp))

	// Step 1: Draft strategy (zero write until confirmed).
	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("s1", "draft_strategy_action", `{"action":"create","name":"TG Trend","confirmed":true}`),
		textReply("策略草案已生成。"),
	}}
	mgr := env.newManager(llm)
	out := mgr.RunWithHooks(context.Background(), 1001, "帮我起草 TG Trend 策略", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	stratCard := out.DraftedProposals[0]
	assert.Equal(t, ChannelTelegram, stratCard.Channel)
	assert.NotEmpty(t, stratCard.TargetName)
	assert.NotEmpty(t, stratCard.Diff)
	assert.NotEmpty(t, stratCard.Risk)
	assert.NotEmpty(t, out.TaskID)

	// Verify task persisted on telegram channel only.
	tgTask, err := env.st.AgentTask().GetTaskForUser(context.Background(), "user-a", ChannelTelegram, out.TaskID)
	require.NoError(t, err)
	assert.Equal(t, store.AgentTaskCompleted, tgTask.Status)

	// Model-supplied confirmed=true must NOT write strategy before user confirms.
	strats, err := env.st.Strategy().List("user-a")
	require.NoError(t, err)
	assert.Empty(t, strats)

	// Confirm strategy via Telegram callback.
	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", stratCard.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, stratCard.ProposalID))
	require.NoError(t, err)
	strats, err = env.st.Strategy().List("user-a")
	require.NoError(t, err)
	require.Len(t, strats, 1)
	stratID := strats[0].ID

	// Step 2: Draft trader (must default to stopped, never start automatically).
	llm.responses = []*mcp.LLMResponse{
		fnCall("t1", "draft_trader_action", fmt.Sprintf(`{"action":"create","name":"TG Bot","ai_model_id":"model-1","exchange_id":"ex-1","strategy_id":%q,"confirmed":true}`, stratID)),
		textReply("交易员草案已生成。"),
	}
	llm.calls = 0
	out = mgr.RunWithHooks(context.Background(), 1001, "起草交易员 TG Bot", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	traderCard := out.DraftedProposals[0]
	assert.Contains(t, FormatProposalCard(traderCard, "zh"), "默认停止")
	assert.Equal(t, "TG Bot", traderCard.TargetName)
	assert.Zero(t, env.startHits.Load())

	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", traderCard.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, traderCard.ProposalID))
	require.NoError(t, err)
	traders, err := env.st.Trader().List("user-a")
	require.NoError(t, err)
	require.Len(t, traders, 1)
	assert.Equal(t, store.TraderDesiredStopped, traders[0].DesiredState)
	assert.Equal(t, store.TraderRuntimeStopped, traders[0].RuntimeStatus)
	assert.False(t, traders[0].IsRunning)
	assert.Zero(t, env.startHits.Load())

	// Step 3: Draft separate start card. Verify re-verification blocks start if model is disabled.
	llm.responses = []*mcp.LLMResponse{
		fnCall("st1", "draft_trader_action", fmt.Sprintf(`{"action":"start","trader_id":%q}`, traders[0].ID)),
		textReply("启动确认卡片已生成。"),
	}
	llm.calls = 0
	out = mgr.RunWithHooks(context.Background(), 1001, "启动 TG Bot", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	startCard := out.DraftedProposals[0]
	assert.Zero(t, env.startHits.Load())

	// Disable model between draft and confirm -> re-verification rejects start!
	require.NoError(t, env.st.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-1").Update("enabled", false).Error)
	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", startCard.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, startCard.ProposalID))
	require.Error(t, err)
	assert.Zero(t, env.startHits.Load())

	// Re-enable model -> confirm succeeds once.
	require.NoError(t, env.st.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-1").Update("enabled", true).Error)
	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", startCard.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, startCard.ProposalID))
	require.NoError(t, err)
	assert.Equal(t, int64(1), env.startHits.Load())

	// Resetting Telegram only advances "telegram" session generation; "web" is untouched!
	mgr.Reset(1001)
	webGen, err := env.st.AgentTask().CurrentGeneration(context.Background(), "user-a", store.AgentTaskChannelWeb)
	require.NoError(t, err)
	assert.Equal(t, int64(0), webGen)
	tgGen, err := env.st.AgentTask().CurrentGeneration(context.Background(), "user-a", ChannelTelegram)
	require.NoError(t, err)
	assert.Equal(t, int64(1), tgGen)
	gotWeb, err := env.st.ActionProposal().GetForUser(context.Background(), "user-a", webProp.ID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusPending, gotWeb.Status)
}

// AC-04: Reject cross-channel web confirmation references and chained create+start requests.
func TestTelegramRejectsCrossChannelConfirmationAndChainedCreateStart(t *testing.T) {
	env := newTGTestEnv(t)
	webProp := &store.ActionProposal{
		ID: "prop_web_cross", UserID: "user-a", Channel: store.AgentTaskChannelWeb,
		SessionGeneration: 0, ObjectType: "strategy", ObjectID: "s-web",
		ActionKind: nofxiagent.ProposalActionStrategyCreate, ArgsJSON: `{}`,
		Options: `[{"key":"confirm","label":"Confirm"}]`, ExpiresAt: env.now.Add(5 * time.Minute).UnixMilli(),
	}
	require.NoError(t, env.st.ActionProposal().Create(context.Background(), webProp))

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("ch1", "draft_trader_action", `{"action":"create_and_start","name":"BadBot"}`),
		fnCall("ch2", "draft_trader_action", `{"action":"create","name":"BadBot2","auto_start":true}`),
		textReply("已拒绝连建连启。"),
	}}
	mgr := env.newManager(llm)

	// Text prop_ commands never execute on T07 (C4 list-only); cross-channel button callbacks below stay rejected.
	out := mgr.RunWithHooks(context.Background(), 1001, "确认 prop_web_cross", RunHooks{})
	assert.Nil(t, out.ConfirmOutcome)
	assert.Empty(t, out.TaskID)
	assert.Zero(t, llm.calls)
	row, err := env.st.ActionProposal().GetForUser(context.Background(), "user-a", webProp.ID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusPending, row.Status)

	// Callback cross-channel rejected.
	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", webProp.ID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, webProp.ID))
	require.ErrorIs(t, err, ErrCrossChannelProposal)
	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", webProp.ID, nofxiagent.ProposalOptionCancel, "zh", tgTestAuth(env.st, 1001, webProp.ID))
	require.ErrorIs(t, err, ErrCrossChannelProposal)

	// Direct text demand for chained create+start rejected with zero LLM calls.
	out = mgr.RunWithHooks(context.Background(), 1001, "直接创建并启动 BTC 网格", RunHooks{})
	assert.True(t, out.BlockedChained)
	assert.Zero(t, llm.calls)

	// Tool-level chained actions rejected with zero proposals and zero starts.
	out = mgr.RunWithHooks(context.Background(), 1001, "帮我配置策略", RunHooks{})
	assert.Empty(t, out.DraftedProposals)
	assert.Zero(t, env.startHits.Load())
	assert.Zero(t, env.writeHits.Load())
}

// AC-06 & AC-07: Grid stop preview lists only own unfilled risk-increasing orders,
// cancel sends zero cancel requests, and pending cancel updates edit the original
// message by operation_id without duplicate notifications.
func TestTelegramGridStopPreviewCancelZeroAndPendingInPlaceUpdate(t *testing.T) {
	env := newTGTestEnv(t)

	// Seed grid strategy & running trader.
	gridCfg := `{"strategy_type":"grid_trading","grid_config":{"symbol":"BTCUSDT","grid_count":5,"total_investment":200,"leverage":2,"upper_price":100000,"lower_price":90000}}`
	require.NoError(t, env.st.Strategy().Create(&store.Strategy{
		ID: "strat-grid", UserID: "user-a", Name: "BTC Grid", Config: gridCfg, Version: 1,
	}))
	require.NoError(t, env.st.Trader().Create(&store.Trader{
		ID: "grid-1", UserID: "user-a", Name: "GridOne",
		AIModelID: "model-1", ExchangeID: "ex-1", StrategyID: "strat-grid",
		DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRunning, IsRunning: true,
		RunID: 7,
	}))
	require.NoError(t, env.st.GormDB().Create(&store.PositionLifecycle{
		ID: "lc-1", AccountKey: "acct-gate-1", Contract: "BTCUSDT", Side: "LONG",
		ManagerTraderID: "grid-1", Quantity: 0.1, StartAt: 1, EndAt: 0, Revision: 1,
	}).Error)

	// Seed grid actions: 1 own risk-increasing open order (MUST appear), 1 reduce-only (excluded),
	// 1 filled (excluded), 1 other-trader order (excluded).
	require.NoError(t, env.st.GormDB().Create(&store.GridExecutionAction{
		ActionID: "act-own-open", OperationID: "op-a", AccountKey: "acct-gate-1",
		TraderID: "grid-1", RunID: 7, Symbol: "BTCUSDT", Side: "buy",
		Price: 91000, RequestedQuantity: 0.01, RemainingQuantity: 0.01,
		RiskIncreasing: true, ReduceOnly: false, ExchangeOrderID: "ord-own-1",
		Stage: store.GridStageOpen,
	}).Error)
	require.NoError(t, env.st.GormDB().Create(&store.GridExecutionAction{
		ActionID: "act-reduce", OperationID: "op-b", AccountKey: "acct-gate-1",
		TraderID: "grid-1", RunID: 7, Symbol: "BTCUSDT", Side: "sell",
		Price: 99000, RequestedQuantity: 0.01, RemainingQuantity: 0.01,
		RiskIncreasing: false, ReduceOnly: true, ExchangeOrderID: "ord-reduce-1",
		Stage: store.GridStageOpen,
	}).Error)
	require.NoError(t, env.st.GormDB().Create(&store.GridExecutionAction{
		ActionID: "act-filled", OperationID: "op-c", AccountKey: "acct-gate-1",
		TraderID: "grid-1", RunID: 7, Symbol: "BTCUSDT", Side: "buy",
		Price: 92000, RequestedQuantity: 0.01, FilledQuantity: 0.01, RemainingQuantity: 0,
		RiskIncreasing: true, ReduceOnly: false, ExchangeOrderID: "ord-filled-1",
		Stage: store.GridStageFilled,
	}).Error)
	require.NoError(t, env.st.GormDB().Create(&store.GridExecutionAction{
		ActionID: "act-other", OperationID: "op-d", AccountKey: "acct-gate-1",
		TraderID: "other-trader", RunID: 1, Symbol: "BTCUSDT", Side: "buy",
		Price: 90500, RequestedQuantity: 0.01, RemainingQuantity: 0.01,
		RiskIncreasing: true, ReduceOnly: false, ExchangeOrderID: "ord-other-1",
		Stage: store.GridStageOpen,
	}).Error)

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("stop1", "draft_trader_action", `{"action":"stop","trader_id":"grid-1"}`),
		textReply("停止预览已发送。"),
	}}
	mgr := env.newManager(llm)
	out := mgr.RunWithHooks(context.Background(), 1001, "停止网格交易员", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	stopCard := out.DraftedProposals[0]
	warnTextParts := make([]string, 0, len(stopCard.Warnings))
	codes := map[string]bool{}
	gridCount := ""
	for _, w := range stopCard.Warnings {
		codes[w.Code] = true
		warnTextParts = append(warnTextParts, nofxiagent.RenderProposalWarning(w, "zh"))
		if w.Code == "grid_cancel_scope" {
			gridCount = fmt.Sprint(w.Params["count"])
		}
	}
	joined := strings.Join(warnTextParts, "\n")
	assert.True(t, codes["grid_cancel_scope"], "grid cancel scope warning code required")
	assert.Equal(t, "1", gridCount, "only the 1 own unfilled risk-increasing order is in scope (reduce-only, filled and other-trader orders excluded)")
	assert.True(t, codes["positions_protection_retained"])
	assert.True(t, codes["in_flight_order_stop"])
	assert.True(t, codes["emergency_action_notice"])
	assert.True(t, codes["cancel_confirmation_noop"])
	assert.Contains(t, joined, "ord-own-1", "preview must list own unfilled risk-increasing order")
	assert.NotContains(t, joined, "ord-reduce-1", "preview must exclude reduce-only/protective order")
	assert.NotContains(t, joined, "ord-filled-1", "preview must exclude filled order")
	assert.NotContains(t, joined, "ord-other-1", "preview must exclude other trader order")
	assert.Contains(t, joined, "只撤本人增险单")
	assert.Contains(t, joined, "保留持仓与保护单")
	assert.Contains(t, joined, "无法撤回")
	assert.Contains(t, joined, "已授权应急动作")
	assert.Contains(t, joined, "零撤单")

	// Cancel -> ZERO stop/cancel calls.
	_, _, err := mgr.HandleCallback(context.Background(), 1001, "user-a", stopCard.ProposalID, nofxiagent.ProposalOptionCancel, "zh", tgTestAuth(env.st, 1001, stopCard.ProposalID))
	require.NoError(t, err)
	assert.Zero(t, env.stopHits.Load())

	// Draft stop again and confirm with cancel_pending result.
	env.stopResp.Store(&stopOperationResponse{
		OperationID: "op_grid_1", TraderID: "grid-1",
		Status: store.StopOperationSucceeded, IntentWritten: true, AuthorityRevoked: true,
		CancelItems: []store.GridCancelItem{{OrderID: "ord-own-1", Status: store.GridCancelStatusPending}},
	})
	llm.responses = []*mcp.LLMResponse{
		fnCall("stop2", "draft_trader_action", `{"action":"stop","trader_id":"grid-1"}`),
		textReply("再次确认停止预览。"),
	}
	llm.calls = 0
	out = mgr.RunWithHooks(context.Background(), 1001, "停止网格交易员", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	_, confirmOut, err := mgr.HandleCallback(context.Background(), 1001, "user-a", out.DraftedProposals[0].ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, out.DraftedProposals[0].ProposalID))
	require.NoError(t, err)
	require.NotNil(t, confirmOut.StopOp)
	assert.Equal(t, int64(1), env.stopHits.Load())
	// Single warning merged once (no duplicate warning text).
	assert.Equal(t, 1, strings.Count(confirmOut.DisplayText, "检查点之后已经送达交易所"))

	mgr.StopTracker().Track(StopMessageRef{
		OperationID: "op_grid_1", TraderID: "grid-1", ChatID: 1001, MessageID: 77, Lang: "zh",
		LastDigest: DigestText(confirmOut.DisplayText), LastStatus: store.StopOperationSucceeded,
	})

	var edits []string
	editFn := func(cid int64, mid int, text string) error {
		assert.Equal(t, int64(1001), cid)
		assert.Equal(t, 77, mid, "must update original message id in place")
		edits = append(edits, text)
		return nil
	}

	// Unchanged pending status -> 0 edits.
	updated, resolved, err := mgr.SyncStopOperation(context.Background(), 1001, "op_grid_1", editFn)
	require.NoError(t, err)
	assert.False(t, updated)
	assert.False(t, resolved)
	assert.Empty(t, edits)

	// Transition pending -> cancelled -> exactly 1 in-place edit.
	env.stopResp.Store(&stopOperationResponse{
		OperationID: "op_grid_1", TraderID: "grid-1",
		Status: store.StopOperationSucceeded, IntentWritten: true, AuthorityRevoked: true,
		CancelItems: []store.GridCancelItem{{OrderID: "ord-own-1", Status: store.GridCancelStatusCancelled}},
	})
	updated, resolved, err = mgr.SyncStopOperation(context.Background(), 1001, "op_grid_1", editFn)
	require.NoError(t, err)
	assert.True(t, updated)
	assert.True(t, resolved)
	require.Len(t, edits, 1)
	assert.Contains(t, edits[0], "ord-own-1: cancelled")

	// Subsequent sync after resolution -> 0 extra edits.
	updated, resolved, err = mgr.SyncStopOperation(context.Background(), 1001, "op_grid_1", editFn)
	require.NoError(t, err)
	assert.False(t, updated)
	assert.True(t, resolved)
	assert.Len(t, edits, 1)
}

// AC-09: Binding or permission change after proposal creation rejects confirm immediately.
func TestTelegramRejectsConfirmationAfterBindingOrPermissionChange(t *testing.T) {
	env := newTGTestEnv(t)
	allow := true
	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("s1", "draft_strategy_action", `{"action":"create","name":"PermStrat"}`),
		textReply("ok"),
	}}
	mgr := env.newManager(llm, WithPermissionProvider(func(userID string, chatID int64, actionKind string) (bool, string) {
		return allow, "role revoked"
	}))

	// 1. Permission revoked after draft -> immediate rejection.
	out := mgr.RunWithHooks(context.Background(), 1001, "起草 PermStrat", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	p1 := out.DraftedProposals[0]
	allow = false
	_, _, err := mgr.HandleCallback(context.Background(), 1001, "user-a", p1.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, p1.ProposalID))
	require.ErrorIs(t, err, ErrBindingChanged)
	strats, _ := env.st.Strategy().List("user-a")
	assert.Empty(t, strats)

	// 2. Unbind/rebind after draft (even to same chatID -> BoundAt changed) -> immediate rejection.
	allow = true
	llm.responses = []*mcp.LLMResponse{
		fnCall("s2", "draft_strategy_action", `{"action":"create","name":"BindStrat"}`),
		textReply("ok"),
	}
	llm.calls = 0
	out = mgr.RunWithHooks(context.Background(), 1001, "起草 BindStrat", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	p2 := out.DraftedProposals[0]
	require.NoError(t, env.st.TelegramConfig().Unbind())
	time.Sleep(2 * time.Millisecond)
	require.NoError(t, env.st.TelegramConfig().BindUser(1001, "@alice"))
	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", p2.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, p2.ProposalID))
	require.ErrorIs(t, err, ErrBindingChanged)
	strats, _ = env.st.Strategy().List("user-a")
	assert.Empty(t, strats)
}

// AC-11: Credential interception catches api_key, secret_key, passphrase, sk-..., bare 64-hex,
// and escaped credentials in tool arguments. Zero tasks, history, logs, or LLM calls.
func TestTelegramCredentialInterceptionBlocksTaskHistoryLogAndLLM(t *testing.T) {
	env := newTGTestEnv(t)
	bareHex := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	samples := []string{
		"api_key=gate_test_key_1234567890",
		"secret_key: supersecretvalue123456",
		"passphrase=my_exchange_pass_999",
		"sk-abcdefghijklmnopqrstuvwx",
		"my secret is " + bareHex,
	}

	// Verify task log/error output doesn't leak intercepted credentials.
	llm := &mockLLM{}
	mgr := env.newManager(llm)
	for _, msg := range samples {
		out := mgr.RunWithHooks(context.Background(), 1001, msg, RunHooks{})
		assert.True(t, out.BlockedCredential, "expected credential block for %q", msg)
		assert.Contains(t, out.Reply, "交易所配置")
		assert.NotContains(t, out.Reply, "gate_test_key_1234567890")
		assert.NotContains(t, out.Reply, "supersecretvalue123456")
		assert.NotContains(t, out.Reply, bareHex)
		assert.Empty(t, out.TaskID)
	}
	assert.Zero(t, llm.calls, "credential-bearing messages must never reach upstream LLM")
	tasks, err := env.st.AgentTask().ListSessionTasks(context.Background(), "user-a", ChannelTelegram, 0, 50)
	require.NoError(t, err)
	assert.Empty(t, tasks, "credential-bearing messages must never create agent tasks")
	a, _ := mgr.getOrCreate(1001)
	assert.Empty(t, a.memory.ShortTerm, "credential-bearing messages must never enter session memory")
	assert.Empty(t, a.memory.LongTerm, "credential-bearing messages must never enter long-term memory")

	// Tool arguments carrying escaped credentials are also blocked before execution.
	llm.responses = []*mcp.LLMResponse{
		fnCall("bad1", "draft_strategy_action", `{"action":"create","name":"`+bareHex+`"}`),
		textReply("已阻止包含凭证的参数。"),
	}
	llm.calls = 0
	out := mgr.RunWithHooks(context.Background(), 1001, "帮我起草策略", RunHooks{})
	assert.Empty(t, out.DraftedProposals)
	// Confirm benign hex IDs (like proposal IDs and 0x tx hashes) do NOT false-positive.
	assert.False(t, ScanCredentials("确认 prop_0123456789abcdef01234567").Detected)
	assert.False(t, ScanCredentials("tx 0x"+bareHex).Detected)
}

// Ticket 24 handoff: manual trade account clarification and confirm_large tiers (249/250/1001).
func TestTelegramManualTradeClarificationAndConfirmLargeTiers(t *testing.T) {
	env := newTGTestEnv(t)
	// Add a second usable exchange -> omitting exchange_id triggers account_clarification_required.
	require.NoError(t, env.st.GormDB().Create(&store.Exchange{
		ID: "ex-2", UserID: "user-a", Name: "Gate Sub", AccountName: "Gate Sub",
		Type: "cex", ExchangeType: "gate", Enabled: true, AccountKey: "acct-gate-2",
		APIKey: "fedcba9876543210fedcba9876543210", SecretKey: "fedcba9876543210fedcba9876543210",
	}).Error)

	equity := 1000.0
	var execCalls int
	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("m0", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","notional_usd":200,"stop_loss":90000,"take_profit":105000}`),
		textReply("请选择账户。"),
	}}
	mgr := env.newManager(llm,
		WithEquityFetcher(func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
			return equity, equity, 100000, nil
		}),
		WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _ string, _, option string, spec ManualTradeSpec) (map[string]any, error) {
			execCalls++
			return map[string]any{"option": option, "notional": spec.EstimatedNotional}, nil
		})),
	)

	// Multiple accounts without exchange_id -> clarification, zero proposal.
	out := mgr.RunWithHooks(context.Background(), 1001, "开多 BTC 200U", RunHooks{})
	assert.Empty(t, out.DraftedProposals)
	foundClarification := false
	for _, m := range llm.lastMsgs {
		if m.Role == "tool" && strings.Contains(m.Content, `"account_clarification_required"`) && strings.Contains(m.Content, `"ex-2"`) {
			foundClarification = true
		}
	}
	assert.True(t, foundClarification, "expected account_clarification_required tool payload")

	// 1001 USDT at equity 1000 -> rejected before card creation.
	llm.responses = []*mcp.LLMResponse{
		fnCall("m1", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-1","notional_usd":1001,"stop_loss":90000,"take_profit":105000}`),
		textReply("超限已拒。"),
	}
	llm.calls = 0
	out = mgr.RunWithHooks(context.Background(), 1001, "开多 BTC 1001U", RunHooks{})
	assert.Empty(t, out.DraftedProposals)

	// 249 USDT at equity 1000 -> normal confirm option.
	llm.responses = []*mcp.LLMResponse{
		fnCall("m2", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-1","notional_usd":249,"stop_loss":90000,"take_profit":105000}`),
		textReply("普通确认卡已生成。"),
	}
	llm.calls = 0
	out = mgr.RunWithHooks(context.Background(), 1001, "开多 BTC 249U", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	normalCard := out.DraftedProposals[0]
	assert.Equal(t, nofxiagent.ProposalOptionConfirm, normalCard.Options[0].Key)

	// 250 USDT at equity 1000 -> confirm_large option; bare confirm is rejected!
	llm.responses = []*mcp.LLMResponse{
		fnCall("m3", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-1","notional_usd":250,"stop_loss":90000,"take_profit":105000}`),
		textReply("大额确认卡已生成。"),
	}
	llm.calls = 0
	out = mgr.RunWithHooks(context.Background(), 1001, "开多 BTC 250U", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	largeCard := out.DraftedProposals[0]
	assert.Equal(t, nofxiagent.ProposalOptionConfirmLarge, largeCard.Options[0].Key)

	_, _, err := mgr.HandleCallback(context.Background(), 1001, "user-a", largeCard.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, largeCard.ProposalID))
	require.ErrorIs(t, err, store.ErrProposalInvalidOption)
	assert.Zero(t, execCalls)

	// Confirm large succeeds once when equity still supports it.
	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", largeCard.ProposalID, nofxiagent.ProposalOptionConfirmLarge, "zh", tgTestAuth(env.st, 1001, largeCard.ProposalID))
	require.NoError(t, err)
	assert.Equal(t, 1, execCalls)

	// Callback encoding stays <= 64 bytes for every option.
	for _, opt := range []string{
		nofxiagent.ProposalOptionConfirm,
		nofxiagent.ProposalOptionConfirmLarge,
		nofxiagent.ProposalOptionApplyShared,
		nofxiagent.ProposalOptionForkForTrader,
		nofxiagent.ProposalOptionCancel,
	} {
		data, err := EncodeCallbackData(largeCard.ProposalID, opt)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(data), 64)
		id, decoded, ok := DecodeCallbackData(data)
		assert.True(t, ok)
		assert.Equal(t, largeCard.ProposalID, id)
		assert.Equal(t, opt, decoded)
	}

	// Equity dropping to 200 before confirm rejects the 249 USDT card (execCalls stays 1).
	equity = 200
	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", normalCard.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, normalCard.ProposalID))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "equity dropped")
	assert.Equal(t, 1, execCalls)
}

type manualTradeExecFunc func(ctx context.Context, userID string, proposalID, option string, spec ManualTradeSpec) (map[string]any, error)

func (f manualTradeExecFunc) ExecuteManualTrade(ctx context.Context, userID string, proposalID, option string, spec ManualTradeSpec) (map[string]any, error) {
	return f(ctx, userID, proposalID, option, spec)
}

func TestConfirmProposalTradeRejectedStagesMarkFailed(t *testing.T) {
	for _, tc := range []struct {
		stage   string
		wantErr bool
	}{
		{"not_sent", true},
		{"failed", true},
		{"rejected", true},
		{"cancelled", true},
		{"sent", false},
		{"pending_verification", false},
		{"submitted", false},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			env := newTGTestEnv(t)
			llm := &mockLLM{responses: []*mcp.LLMResponse{
				fnCall("t1", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-1","notional_usd":100,"stop_loss":90000,"take_profit":105000}`),
				textReply("确认卡已生成。"),
			}}
			mgr := env.newManager(llm,
				WithEquityFetcher(func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
					return 1000, 1000, 100000, nil
				}),
				WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _ string, _, _ string, _ ManualTradeSpec) (map[string]any, error) {
					return map[string]any{"stage": tc.stage, "error": "detail-" + tc.stage}, nil
				})),
			)
			out := mgr.RunWithHooks(context.Background(), 1001, "开多 BTC 100U", RunHooks{})
			require.Len(t, out.DraftedProposals, 1)
			card := out.DraftedProposals[0]

			msg, outcome, err := mgr.HandleCallback(context.Background(), 1001, "user-a", card.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, card.ProposalID))
			stored, getErr := env.st.ActionProposal().GetForUser(context.Background(), "user-a", card.ProposalID)
			require.NoError(t, getErr)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "detail-"+tc.stage)
				assert.Contains(t, msg, "操作失败")
				assert.NotContains(t, msg, "detail-")
				assert.Nil(t, outcome)
				assert.Equal(t, store.ProposalStatusFailed, stored.Status)
			} else {
				require.NoError(t, err)
				require.NotNil(t, outcome)
				assert.Equal(t, store.ProposalStatusConfirmed, stored.Status)
			}
		})
	}
}
