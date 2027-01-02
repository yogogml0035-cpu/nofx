package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/mcp"
	"nofx/store"
)

func seedTraderForFixTest(t *testing.T, env *tgTestEnv, stratID, traderID string, running bool) {
	t.Helper()
	require.NoError(t, env.st.Strategy().Create(&store.Strategy{
		ID: stratID, UserID: "user-a", Name: "Strat-" + stratID, Config: `{}`, Version: 1,
	}))
	desired := store.TraderDesiredStopped
	runtimeStatus := store.TraderRuntimeStopped
	var runID int64
	if running {
		desired = store.TraderDesiredRunning
		runtimeStatus = store.TraderRuntimeRunning
		runID = 1
	}
	require.NoError(t, env.st.Trader().Create(&store.Trader{
		ID: traderID, UserID: "user-a", Name: "Trader-" + traderID,
		AIModelID: "model-1", ExchangeID: "ex-1", StrategyID: stratID,
		DesiredState: desired, RuntimeStatus: runtimeStatus, IsRunning: running, RunID: runID,
	}))
}

func fixedEquityFn(eq *float64, mu *sync.Mutex) EquityFetcher {
	return func(_ context.Context, _ string, _ *store.Exchange, _ string) (float64, float64, float64, error) {
		mu.Lock()
		v := *eq
		mu.Unlock()
		return v, v, 100000, nil
	}
}

func TestFix26_B1_ResetBlocksOldStartStopAndTradeBeforeSideEffect(t *testing.T) {
	env := newTGTestEnv(t)
	seedTraderForFixTest(t, env, "s-rst-start", "t-rst-start", false)
	seedTraderForFixTest(t, env, "s-rst-stop", "t-rst-stop", true)

	var tradeCalls atomic.Int64
	eq := 1000.0
	var eqMu sync.Mutex
	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("st1", "draft_trader_action", `{"action":"start","trader_id":"t-rst-start"}`),
		fnCall("sp1", "draft_trader_action", `{"action":"stop","trader_id":"t-rst-stop"}`),
		fnCall("tr1", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-1","notional_usd":100,"stop_loss":90000,"take_profit":105000}`),
		textReply("ok"),
	}}
	mgr := env.newManager(llm,
		WithEquityFetcher(fixedEquityFn(&eq, &eqMu)),
		WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _ string, _, _ string, _ ManualTradeSpec) (map[string]any, error) {
			tradeCalls.Add(1)
			return map[string]any{"ok": true}, nil
		})),
	)
	out := mgr.RunWithHooks(context.Background(), 1001, "draft start stop trade", RunHooks{})
	require.Len(t, out.DraftedProposals, 3)
	startCard, stopCard, tradeCard := out.DraftedProposals[0], out.DraftedProposals[1], out.DraftedProposals[2]

	mgr.Reset(1001)

	_, _, startErr := mgr.HandleCallback(context.Background(), 1001, "user-a", startCard.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, startCard.ProposalID))
	_, _, stopErr := mgr.HandleCallback(context.Background(), 1001, "user-a", stopCard.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, stopCard.ProposalID))
	_, _, tradeErr := mgr.HandleCallback(context.Background(), 1001, "user-a", tradeCard.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, tradeCard.ProposalID))

	assert.ErrorIs(t, startErr, store.ErrProposalStale)
	assert.ErrorIs(t, stopErr, store.ErrProposalStale)
	assert.ErrorIs(t, tradeErr, store.ErrProposalStale)
	assert.Zero(t, env.startHits.Load(), "old-generation start card must trigger zero start calls")
	assert.Zero(t, env.stopHits.Load(), "old-generation stop card must trigger zero stop calls")
	assert.Zero(t, tradeCalls.Load(), "old-generation trade card must trigger zero trade calls")

	for _, id := range []string{startCard.ProposalID, stopCard.ProposalID, tradeCard.ProposalID} {
		row, err := env.st.ActionProposal().GetForUser(context.Background(), "user-a", id)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusSuperseded, row.Status, "proposal %s must be marked superseded", id)
	}
}

func TestFix26_B1_ExpiredStartStopAndTradeBlockedBeforeSideEffect(t *testing.T) {
	env := newTGTestEnv(t)
	seedTraderForFixTest(t, env, "s-exp-start", "t-exp-start", false)
	seedTraderForFixTest(t, env, "s-exp-stop", "t-exp-stop", true)

	var tradeCalls atomic.Int64
	eq := 1000.0
	var eqMu sync.Mutex
	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("st1", "draft_trader_action", `{"action":"start","trader_id":"t-exp-start"}`),
		fnCall("sp1", "draft_trader_action", `{"action":"stop","trader_id":"t-exp-stop"}`),
		fnCall("tr1", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-1","notional_usd":100,"stop_loss":90000,"take_profit":105000}`),
		textReply("ok"),
	}}
	mgr := env.newManager(llm,
		WithEquityFetcher(fixedEquityFn(&eq, &eqMu)),
		WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _ string, _, _ string, _ ManualTradeSpec) (map[string]any, error) {
			tradeCalls.Add(1)
			return map[string]any{"ok": true}, nil
		})),
	)
	out := mgr.RunWithHooks(context.Background(), 1001, "draft start stop trade", RunHooks{})
	require.Len(t, out.DraftedProposals, 3)
	startCard, stopCard, tradeCard := out.DraftedProposals[0], out.DraftedProposals[1], out.DraftedProposals[2]

	// Advance fake clock past 5-minute TTL while wall-clock status in DB stays "pending".
	env.now = env.now.Add(6 * time.Minute)

	_, _, startErr := mgr.HandleCallback(context.Background(), 1001, "user-a", startCard.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, startCard.ProposalID))
	_, _, stopErr := mgr.HandleCallback(context.Background(), 1001, "user-a", stopCard.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, stopCard.ProposalID))
	_, _, tradeErr := mgr.HandleCallback(context.Background(), 1001, "user-a", tradeCard.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, tradeCard.ProposalID))

	assert.ErrorIs(t, startErr, store.ErrProposalExpired)
	assert.ErrorIs(t, stopErr, store.ErrProposalExpired)
	assert.ErrorIs(t, tradeErr, store.ErrProposalExpired)
	assert.Zero(t, env.startHits.Load(), "expired start card must trigger zero start calls")
	assert.Zero(t, env.stopHits.Load(), "expired stop card must trigger zero stop calls")
	assert.Zero(t, tradeCalls.Load(), "expired trade card must trigger zero trade calls")

	for _, id := range []string{startCard.ProposalID, stopCard.ProposalID, tradeCard.ProposalID} {
		row, err := env.st.ActionProposal().GetForUser(context.Background(), "user-a", id)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusExpired, row.Status, "proposal %s must be marked expired", id)
	}
}

func TestFix26_B1_ConcurrentDualAgentClaimExecutesAtMostOnce(t *testing.T) {
	env := newTGTestEnv(t)
	seedTraderForFixTest(t, env, "s-race-start", "t-race-start", false)
	seedTraderForFixTest(t, env, "s-race-stop", "t-race-stop", true)

	// Custom HTTP server for start/stop that holds the first call open so a
	// second concurrent Agent instance would definitely collide without DB claim.
	var raceStartCalls, raceStopCalls atomic.Int64
	startEntered := make(chan struct{}, 2)
	startRelease := make(chan struct{})
	stopEntered := make(chan struct{}, 2)
	stopRelease := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/start"):
			if raceStartCalls.Add(1) == 1 {
				startEntered <- struct{}{}
				<-startRelease
			}
			_, _ = w.Write([]byte(`{"ok":true,"status":"running"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/stop"):
			if raceStopCalls.Add(1) == 1 {
				stopEntered <- struct{}{}
				<-stopRelease
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			opID, _ := body["request_id"].(string)
			_ = json.NewEncoder(w).Encode(&stopOperationResponse{
				OperationID: opID, Status: store.StopOperationSucceeded, IntentWritten: true, AuthorityRevoked: true,
			})
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/stop-context"):
			_, _ = w.Write([]byte(`{"trader_id":"t-race-stop","operation_id":"op_race_stop","in_flight_may_fill":true,"in_flight_warning":"warning","positions_retained":true,"protection_retained":true,"grid_cancel_scope":null,"cancel_changes_nothing":true}`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()
	var racePort int
	_, err := fmt.Sscanf(srv.Listener.Addr().String(), "127.0.0.1:%d", &racePort)
	require.NoError(t, err)

	var tradeExecCalls atomic.Int64
	tradeEntered := make(chan struct{}, 2)
	tradeRelease := make(chan struct{})
	eq := 1000.0
	var eqMu sync.Mutex
	eqFn := fixedEquityFn(&eq, &eqMu)
	execFn := manualTradeExecFunc(func(_ context.Context, _ string, _, _ string, _ ManualTradeSpec) (map[string]any, error) {
		n := tradeExecCalls.Add(1)
		if n == 1 {
			tradeEntered <- struct{}{}
			<-tradeRelease
		}
		return map[string]any{"call": n}, nil
	})

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("st1", "draft_trader_action", `{"action":"start","trader_id":"t-race-start"}`),
		fnCall("sp1", "draft_trader_action", `{"action":"stop","trader_id":"t-race-stop"}`),
		fnCall("m1", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-1","notional_usd":100,"stop_loss":90000,"take_profit":105000}`),
		textReply("ok"),
	}}
	SetTaskSubmitterFactory(func(a *Agent) TaskSubmitter {
		return newTestHarnessSubmitter(t, a)
	})
	t.Cleanup(func() { SetTaskSubmitterFactory(nil) })
	mgr := NewManager(racePort, "tok", "alice@example.com", "user-a", mockGetLLM(llm),
		WithStore(env.st),
		WithBotSelfID(testBotSelfID),
		WithClock(func() time.Time { return env.now }),
		WithLangFunc(func() string { return "zh" }),
		WithEquityFetcher(eqFn),
		WithManualTradeExecutor(execFn),
	)
	out := mgr.RunWithHooks(context.Background(), 1001, "draft all three", RunHooks{})
	require.Len(t, out.DraftedProposals, 3)
	startCard, stopCard, tradeCard := out.DraftedProposals[0], out.DraftedProposals[1], out.DraftedProposals[2]

	newReplica := func() *Agent {
		a := New(racePort, "tok", "user-a", mockGetLLM(llm), "")
		a.st, a.chatID, a.equityFn, a.tradeExec = env.st, 1001, eqFn, execFn
		a.SetBotSelfID(testBotSelfID)
		a.nowFn = func() time.Time { return env.now }
		return a
	}

	raceOne := func(name, proposalID string, entered chan struct{}, release chan struct{}, counter *atomic.Int64) {
		t.Helper()
		a1, a2 := newReplica(), newReplica()
		var err1, err2, cancelErr error
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err1 = a1.ConfirmProposal(context.Background(), "user-a", 1001, proposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(env.st, 1001, proposalID))
		}()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: first confirm did not enter external call", name)
		}
		// Second replica confirm AND cancel while first call is in-flight must both be rejected.
		// Run a2 in a goroutine so the pre-fix race cannot deadlock against release.
		a2Done := make(chan struct{})
		go func() {
			defer close(a2Done)
			_, err2 = a2.ConfirmProposal(context.Background(), "user-a", 1001, proposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(env.st, 1001, proposalID))
		}()
		select {
		case <-a2Done:
		case <-time.After(150 * time.Millisecond):
		}
		cancelDone := make(chan struct{})
		go func() {
			defer close(cancelDone)
			_, cancelErr = a2.CancelProposal(context.Background(), "user-a", 1001, proposalID, "zh", tgTestAuth(env.st, 1001, proposalID))
		}()
		select {
		case <-cancelDone:
		case <-time.After(150 * time.Millisecond):
		}
		close(release)
		<-a2Done
		<-cancelDone
		wg.Wait()

		assert.NoError(t, err1, "%s winner must succeed", name)
		assert.ErrorIs(t, err2, store.ErrProposalAlreadyResolved, "%s concurrent confirm must be rejected", name)
		assert.ErrorIs(t, cancelErr, store.ErrProposalAlreadyResolved, "%s cancel while executing must be rejected", name)
		assert.Equal(t, int64(1), counter.Load(), "%s must execute external side effect exactly once", name)

		row, getErr := env.st.ActionProposal().GetForUser(context.Background(), "user-a", proposalID)
		require.NoError(t, getErr)
		assert.Equal(t, store.ProposalStatusConfirmed, row.Status, "%s must converge to confirmed", name)
	}

	raceOne("trade.execute", tradeCard.ProposalID, tradeEntered, tradeRelease, &tradeExecCalls)
	raceOne("trader.start", startCard.ProposalID, startEntered, startRelease, &raceStartCalls)
	raceOne("trader.stop", stopCard.ProposalID, stopEntered, stopRelease, &raceStopCalls)
}

func TestFix26_B1_ExternalFailureMarksFailedNoDuplicateRetry(t *testing.T) {
	env := newTGTestEnv(t)
	eq := 1000.0
	var eqMu sync.Mutex
	var calls atomic.Int64
	boom := errors.New("exchange timeout after send")
	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("m1", "draft_manual_trade", `{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-1","notional_usd":100,"stop_loss":90000,"take_profit":105000}`),
		textReply("ok"),
	}}
	mgr := env.newManager(llm,
		WithEquityFetcher(fixedEquityFn(&eq, &eqMu)),
		WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _ string, _, _ string, _ ManualTradeSpec) (map[string]any, error) {
			calls.Add(1)
			return nil, boom
		})),
	)
	out := mgr.RunWithHooks(context.Background(), 1001, "trade", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	pid := out.DraftedProposals[0].ProposalID

	_, _, err := mgr.HandleCallback(context.Background(), 1001, "user-a", pid, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, pid))
	require.ErrorIs(t, err, boom)
	row, getErr := env.st.ActionProposal().GetForUser(context.Background(), "user-a", pid)
	require.NoError(t, getErr)
	assert.Equal(t, store.ProposalStatusFailed, row.Status)

	// Re-confirming after an unknown/failed external outcome must NOT re-execute.
	// AC-03 makes failed an idempotent terminal outcome rather than 409 already-resolved.
	_, repeatOut, err := mgr.HandleCallback(context.Background(), 1001, "user-a", pid, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, pid))
	require.NoError(t, err)
	require.NotNil(t, repeatOut)
	assert.Equal(t, nofxiagent.ProposalStatusFailed, repeatOut.Result.Status)
	assert.True(t, repeatOut.Result.AlreadyProcessed)
	assert.Equal(t, int64(1), calls.Load())
}

func TestFix26_H1_CredentialScannerJSONEscapedNewlineAndSkProj(t *testing.T) {
	bareHex := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	mustDetectToolArgs := []struct {
		name string
		args string
	}{
		{"json_escaped_newline_api_secret", `{"api_secret":"foo\nbar12345678"}`},
		{"json_escaped_short_before_newline", `{"api_secret":"ab\ncdefgh12345"}`},
		{"sk_proj_prefix", `{"note":"sk-proj-1234567890abcdef123456"}`},
		{"sk_ant_prefix", `{"note":"sk-ant-api03-1234567890abcdef"}`},
		{"unicode_escape_sk_token", `{"note":"\u0073k-1234567890abcdef1234"}`},
	}
	for _, tc := range mustDetectToolArgs {
		assert.True(t, ScanToolArgs(tc.args).Detected, "ScanToolArgs must detect %s: %s", tc.name, tc.args)
		assert.True(t, ScanCredentials(tc.args).Detected, "ScanCredentials must detect %s: %s", tc.name, tc.args)
	}
	assert.True(t, ScanCredentials("here is sk-proj-1234567890abcdef123456").Detected)

	// Redacted output must not leak raw secret fragments.
	redacted := ScanCredentials(`{"api_secret":"foo\nbar12345678"}`).Redacted
	assert.NotContains(t, redacted, "bar12345678")
	redactedProj := ScanCredentials("key sk-proj-1234567890abcdef123456").Redacted
	assert.NotContains(t, redactedProj, "sk-proj-1234567890abcdef123456")

	// Zero false positives on benign IDs/hashes/identifiers.
	mustAllow := []string{
		"确认 prop_" + bareHex,
		"确认 prop_0123456789abcdef01234567",
		"tx 0x" + bareHex,
		"tx 0X" + bareHex,
		`{"action":"create","name":"MyStrategy"}`,
		`{"note":"api_workspace_equity_history_batch"}`,
	}
	for _, s := range mustAllow {
		assert.False(t, ScanCredentials(s).Detected, "must not false-positive on %q", s)
		assert.False(t, ScanToolArgs(s).Detected, "ScanToolArgs must not false-positive on %q", s)
	}
}

func TestFix26_H2_EquityDropReChecksConfirmLargeTier(t *testing.T) {
	env := newTGTestEnv(t)
	eq := 1000.0
	var eqMu sync.Mutex
	var execCalls atomic.Int64
	llm := &mockLLM{}
	mgr := env.newManager(llm,
		WithEquityFetcher(fixedEquityFn(&eq, &eqMu)),
		WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _ string, _, _ string, _ ManualTradeSpec) (map[string]any, error) {
			execCalls.Add(1)
			return map[string]any{"ok": true}, nil
		})),
	)

	draft := func(notional int) nofxiagent.ActionProposal {
		llm.responses = []*mcp.LLMResponse{
			fnCall("m", "draft_manual_trade", fmt.Sprintf(`{"action":"open_long","symbol":"BTCUSDT","exchange_id":"ex-1","notional_usd":%d,"stop_loss":90000,"take_profit":105000}`, notional)),
			textReply("ok"),
		}
		llm.calls = 0
		out := mgr.RunWithHooks(context.Background(), 1001, "trade", RunHooks{})
		require.Len(t, out.DraftedProposals, 1)
		return out.DraftedProposals[0]
	}

	normal249 := draft(249)
	assert.Equal(t, nofxiagent.ProposalOptionConfirm, normal249.Options[0].Key)

	// Equity drops from 1000 -> 900: 249 / 900 = 27.7% >= 25%, must require confirm_large re-draft.
	eqMu.Lock()
	eq = 900.0
	eqMu.Unlock()
	_, _, err := mgr.HandleCallback(context.Background(), 1001, "user-a", normal249.ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, normal249.ProposalID))
	require.ErrorIs(t, err, store.ErrProposalStale)
	assert.Contains(t, err.Error(), "confirm_large")
	assert.Zero(t, execCalls.Load())

	row, getErr := env.st.ActionProposal().GetForUser(context.Background(), "user-a", normal249.ProposalID)
	require.NoError(t, getErr)
	assert.Equal(t, store.ProposalStatusSuperseded, row.Status)

	// Fresh 249 card at equity 900 requires confirm_large and succeeds once when confirmed with confirm_large.
	large249 := draft(249)
	assert.Equal(t, nofxiagent.ProposalOptionConfirmLarge, large249.Options[0].Key)
	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", large249.ProposalID, nofxiagent.ProposalOptionConfirmLarge, "zh", tgTestAuth(env.st, 1001, large249.ProposalID))
	require.NoError(t, err)
	assert.Equal(t, int64(1), execCalls.Load())
}

func TestFix26_L1_AllowlistRejectsEncodedTraversal(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	tool := newAPICallTool(0, "tok")
	tool.baseURL = srv.URL

	blocked := []string{
		"/api/traders/%2e%2e/config",
		"/api/traders/%2E%2E/config",
		"/api/traders/%252e%252e/config",
		"/api/traders/./config",
		"/api/traders/a%2fb/config",
	}
	for _, p := range blocked {
		resp := tool.execute(&apiRequest{Method: "GET", Path: p})
		assert.Contains(t, resp, "endpoint not allowed", "must reject %s", p)
	}
	assert.Zero(t, hits.Load(), "encoded traversal must trigger zero HTTP requests")

	resp := tool.execute(&apiRequest{Method: "GET", Path: "/api/traders/t1/config"})
	assert.Contains(t, resp, `"ok": true`)
	assert.Equal(t, int64(1), hits.Load())
}

func TestFix26_L2_StrategyUppercaseCreateAndStartError(t *testing.T) {
	env := newTGTestEnv(t)
	mgr := env.newManager(&mockLLM{})
	a, _ := mgr.getOrCreate(1001)
	res, card := a.executeToolCall(context.Background(), "task-l2", "zh", mcp.ToolCall{
		ID:       "c1",
		Function: mcp.ToolCallFunction{Name: "draft_strategy_action", Arguments: `{"action":"CREATE_AND_START","name":"S1"}`},
	})
	assert.Nil(t, card)
	assert.Contains(t, res, ErrChainedActionForbidden.Error())
}

func TestFix26_L3_ChainedTextWhitespaceAndAutoStartVariants(t *testing.T) {
	env := newTGTestEnv(t)
	llm := &mockLLM{}
	mgr := env.newManager(llm)

	for _, phrase := range []string{
		"create  and  start  directly",
		"创建策略 auto_start:true",
		"直接创建 并启动",
		"create\tand\nstart\timmediately",
	} {
		out := mgr.RunWithHooks(context.Background(), 1001, phrase, RunHooks{})
		assert.True(t, out.BlockedChained, "must block %q before LLM", phrase)
	}
	assert.Zero(t, llm.calls)

	for _, benign := range []string{"帮我创建一个策略", "查看 auto_start 说明"} {
		assert.False(t, isChainedCreateAndStartRequest(benign), "must allow benign text %q", benign)
	}
}

func TestFix26_L4_GridStopFallbackFiltersByActiveGridID(t *testing.T) {
	env := newTGTestEnv(t)
	gridCfg := `{"strategy_type":"grid_trading","grid_config":{"symbol":"BTCUSDT","grid_count":5,"total_investment":200,"leverage":2,"upper_price":100000,"lower_price":90000}}`
	require.NoError(t, env.st.Strategy().Create(&store.Strategy{
		ID: "sg-l4", UserID: "user-a", Name: "GridL4", Config: gridCfg, Version: 1,
	}))
	require.NoError(t, env.st.Trader().Create(&store.Trader{
		ID: "grid-l4", UserID: "user-a", Name: "GridL4",
		AIModelID: "model-1", ExchangeID: "ex-1", StrategyID: "sg-l4",
		DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRunning, IsRunning: true, RunID: 9,
	}))
	require.NoError(t, env.st.GormDB().Create(&store.GridExecutionRound{
		RoundID: "round-active", AccountKey: "acct-gate-1", TraderID: "grid-l4", RunID: 9,
		GridID: "g-new", Status: store.GridRoundSucceeded, CreatedAt: 200, UpdatedAt: 200,
	}).Error)
	actions := []store.GridExecutionAction{
		{ActionID: "a-new", OperationID: "op1", AccountKey: "acct-gate-1", TraderID: "grid-l4", RunID: 9, GridID: "g-new", Symbol: "BTCUSDT", Side: "buy", Price: 91000, RequestedQuantity: 0.01, RemainingQuantity: 0.01, RiskIncreasing: true, ExchangeOrderID: "ord-new", Stage: store.GridStageOpen, CreatedAt: 100, UpdatedAt: 100},
		{ActionID: "a-old", OperationID: "op2", AccountKey: "acct-gate-1", TraderID: "grid-l4", RunID: 9, GridID: "g-old", Symbol: "BTCUSDT", Side: "buy", Price: 90000, RequestedQuantity: 0.01, RemainingQuantity: 0.01, RiskIncreasing: true, ExchangeOrderID: "ord-old-grid", Stage: store.GridStageOpen, CreatedAt: 300, UpdatedAt: 300},
		{ActionID: "a-empty", OperationID: "op3", AccountKey: "acct-gate-1", TraderID: "grid-l4", RunID: 9, GridID: "", Symbol: "BTCUSDT", Side: "buy", Price: 92000, RequestedQuantity: 0.01, RemainingQuantity: 0.01, RiskIncreasing: true, ExchangeOrderID: "ord-empty-grid", Stage: store.GridStageOpen, CreatedAt: 150, UpdatedAt: 150},
	}
	for i := range actions {
		require.NoError(t, env.st.GormDB().Create(&actions[i]).Error)
	}

	preview := BuildStopPreview(context.Background(), env.st, newConfirmedActionClient(env.port, "tok"), "user-a", "grid-l4", "zh")
	require.NotNil(t, preview.GridScope)
	assert.Equal(t, "g-new", preview.GridScope.GridID)
	warnings := strings.Join(FormatStopWarnings(preview, "zh"), "\n")
	assert.Contains(t, warnings, "ord-new")
	assert.Contains(t, warnings, "ord-empty-grid")
	assert.NotContains(t, warnings, "ord-old-grid", "old grid_id orders from the same (trader_id, run_id) must be excluded")
}
