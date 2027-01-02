package api

import (
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"nofx/agent"
	"nofx/store"
	"sync/atomic"
	"testing"
	"time"
)

func t06ProposalReqBody(m map[string]any) string {
	raw, _ := json.Marshal(m)
	return string(raw)
}
func TestT06WebConfirmCancelSessionVersionPresenceAndStale(t *testing.T) {
	srv, ag, tokenA, tokenB := newAgentProposalAPITestEnv(t)
	_ = tokenB
	t.Run("confirm_missing_and_null_session_version_return_400", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body map[string]any
		}{
			{"missing", map[string]any{"option": "confirm"}},
			{"explicit_null", map[string]any{"option": "confirm", "session_version": nil}},
			{"negative", map[string]any{"option": "confirm", "session_version": -1}},
		} {
			p := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"update","strategy_id":"strat-user-a-unused","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
			w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ProposalID+"/confirm", tokenA, t06ProposalReqBody(tc.body))
			assert.Equal(t, http.StatusBadRequest, w.Code, "%s: body=%s", tc.name, w.Body.String())
			row, err := srv.store.ActionProposal().GetForUser(context.Background(), "user-a", p.ProposalID)
			require.NoError(t, err)
			assert.Equal(t, store.ProposalStatusPending, row.Status, "%s rejected confirm must not write proposal status", tc.name)
		}
	})
	t.Run("confirm_zero_session_version_succeeds", func(t *testing.T) {
		p := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"update","strategy_id":"strat-user-a-unused","config":{"risk_control":{"btc_eth_max_leverage":13}}}`)
		w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ProposalID+"/confirm", tokenA, `{"option":"confirm","session_version":0}`)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})
	t.Run("confirm_missing_option_returns_400", func(t *testing.T) {
		p := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"update","strategy_id":"strat-user-a-unused","config":{"risk_control":{"btc_eth_max_leverage":14}}}`)
		w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ProposalID+"/confirm", tokenA, `{"session_version":0}`)
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	})
	t.Run("stale_session_version_confirm_returns_409_proposal_stale_without_write", func(t *testing.T) {
		p := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"update","strategy_id":"strat-user-a-unused","config":{"risk_control":{"btc_eth_max_leverage":15}}}`)
		w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ProposalID+"/confirm", tokenA, `{"option":"confirm","session_version":99}`)
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.Equal(t, "PROPOSAL_STALE", body["code"], w.Body.String())
		row, err := srv.store.ActionProposal().GetForUser(context.Background(), "user-a", p.ProposalID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusPending, row.Status)
	})
	t.Run("stale_old_page_session_version_after_clear_returns_409", func(t *testing.T) {
		p := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"delete","strategy_id":"strat-user-a-unused"}`)
		cw := performWorkspaceRequest(srv, http.MethodDelete, "/api/agent/session?session_version=0", tokenA, "")
		require.Equal(t, http.StatusOK, cw.Code, cw.Body.String())
		// Old tab sends session_version 0 after session advanced to 1.
		w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ProposalID+"/confirm", tokenA, `{"option":"confirm","session_version":0}`)
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		// Client with fresh session_version 1 confirming old generation card also refused 409.
		pNew := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"create","name":"T06 Gen1 Card"}`)
		w2 := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pNew.ProposalID+"/confirm", tokenA, `{"option":"confirm","session_version":99}`)
		require.Equal(t, http.StatusConflict, w2.Code, w2.Body.String())
	})
	t.Run("cancel_session_version_and_option_target_rejection", func(t *testing.T) {
		curGen, err := srv.store.AgentTask().CurrentGeneration(context.Background(), "user-a", store.AgentTaskChannelWeb)
		require.NoError(t, err)
		pMissing := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"create","name":"T06 Cancel Missing"}`)
		w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pMissing.ProposalID+"/cancel", tokenA, `{}`)
		assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		pNull := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"create","name":"T06 Cancel Null"}`)
		wNull := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pNull.ProposalID+"/cancel", tokenA, `{"session_version":null}`)
		assert.Equal(t, http.StatusBadRequest, wNull.Code, wNull.Body.String())
		pOpt := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"create","name":"T06 Cancel Option"}`)
		wOpt := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pOpt.ProposalID+"/cancel", tokenA, t06ProposalReqBody(map[string]any{"session_version": curGen, "option": "confirm"}))
		assert.Equal(t, http.StatusBadRequest, wOpt.Code, wOpt.Body.String())
		pTgt := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"create","name":"T06 Cancel Target"}`)
		wTgt := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pTgt.ProposalID+"/cancel", tokenA, t06ProposalReqBody(map[string]any{"session_version": curGen, "target_trader_id": "trader-a1"}))
		assert.Equal(t, http.StatusBadRequest, wTgt.Code, wTgt.Body.String())
		row, err := srv.store.ActionProposal().GetForUser(context.Background(), "user-a", pOpt.ProposalID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusPending, row.Status)
		pOK := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"create","name":"T06 Cancel OK"}`)
		wOK := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pOK.ProposalID+"/cancel", tokenA, t06ProposalReqBody(map[string]any{"session_version": curGen, "lang": "zh"}))
		require.Equal(t, http.StatusOK, wOK.Code, wOK.Body.String())
		assert.Contains(t, wOK.Body.String(), `"status":"cancelled"`)
		wStale := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pMissing.ProposalID+"/cancel", tokenA, t06ProposalReqBody(map[string]any{"session_version": curGen + 99}))
		assert.Equal(t, http.StatusConflict, wStale.Code, wStale.Body.String())
		assert.Contains(t, wStale.Body.String(), `"PROPOSAL_STALE"`)
	})
}

type t06APIBlockingTradeExec struct {
	started   chan struct{}
	release   chan struct{}
	dispCalls atomic.Int32
	st        *store.Store
}

func (f *t06APIBlockingTradeExec) ExecuteTradeProposal(_ context.Context, tx *gorm.DB, p *store.ActionProposal, _ string) (store.ProposalResult, error) {
	opID := "op_" + p.ID
	if len(p.ID) > 5 && p.ID[:5] == "prop_" {
		opID = "op_" + p.ID[5:]
	}
	_, _, err := store.NewExecutionIntentStore(tx).PrepareTx(tx, &store.ExecutionIntent{
		ID: opID, ActionID: opID, AccountKey: "acct-api-t06", UserID: p.UserID,
		Action: "open_long", Symbol: "BTCUSDT", Side: "LONG", AuthorizationMode: store.IntentAuthUserConfirmed,
	})
	return store.ProposalResult{OperationID: opID, Stage: store.IntentStagePrepared}, err
}
func (f *t06APIBlockingTradeExec) DispatchTradeProposal(_ context.Context, _ string, row *store.ActionProposal) (store.ProposalResult, error) {
	f.dispCalls.Add(1)
	res, _ := row.DecodeResult()
	// Move intent past CompareAndDispatch into dispatching, matching a real
	// exchange round-trip in flight.
	_, _ = f.st.ExecutionIntent().CompareAndDispatch(res.OperationID, 0, 0)
	close(f.started)
	<-f.release
	return store.ProposalResult{OperationID: res.OperationID, Stage: store.IntentStageSent, RefreshScopes: []string{"positions"}}, nil
}

func TestT06WebFailedRepeatConfirmAndExecutingConcurrentHTTPS(t *testing.T) {
	srv, ag, tokenA, _ := newAgentProposalAPITestEnv(t)
	t.Run("failed_repeat_confirm_returns_200_failed_already_processed", func(t *testing.T) {
		now := time.Now().UTC()
		rawResult, _ := json.Marshal(store.ProposalResult{
			OperationID: "op_failed_http_1", Stage: "failed", ProcessedAt: now.UnixMilli(),
			RefreshScopes: []string{"traders"},
			Payload:       map[string]any{"error": "占用原因冻结文案", "error_user_safe": true},
		})
		p := &store.ActionProposal{
			ID: "prop_failed_http_t06", UserID: "user-a", Channel: store.AgentTaskChannelWeb,
			SessionGeneration: 0, ObjectType: "trader", ObjectID: "trader-a1",
			ActionKind: agent.ProposalActionTraderStart, Options: `[{"key":"confirm"}]`,
			Status: store.ProposalStatusFailed, Result: string(rawResult),
			ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
		}
		require.NoError(t, srv.store.ActionProposal().Create(context.Background(), p))
		for i := 0; i < 2; i++ {
			w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ID+"/confirm", tokenA, `{"option":"confirm","session_version":0}`)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var body map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			assert.Equal(t, "failed", body["status"], w.Body.String())
			assert.Equal(t, true, body["already_processed"], w.Body.String())
		}
	})
	t.Run("executing_concurrent_confirm_and_cancel_return_409_already_resolved", func(t *testing.T) {
		now := time.Now().UTC()
		p := &store.ActionProposal{
			ID: "prop_exec_concurrent_t06", UserID: "user-a", Channel: store.AgentTaskChannelWeb,
			SessionGeneration: 0, ObjectType: "trade", ObjectID: "ex-user-a",
			ActionKind: agent.ProposalActionTradeExecute, Options: `[{"key":"confirm"}]`,
			ArgsJSON:  `{"action":"open_long"}`,
			Status:    store.ProposalStatusPending,
			ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
		}
		require.NoError(t, srv.store.ActionProposal().Create(context.Background(), p))
		exec := &t06APIBlockingTradeExec{
			started: make(chan struct{}), release: make(chan struct{}), st: srv.store,
		}
		ag.SetTradeProposalExecutor(exec)
		firstCh := make(chan int, 1)
		go func() {
			w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ID+"/confirm", tokenA, `{"option":"confirm","session_version":0}`)
			firstCh <- w.Code
		}()
		select {
		case <-exec.started:
		case <-time.After(5 * time.Second):
			t.Fatal("coordinator did not start")
		}
		confCh := make(chan *httptest.ResponseRecorder, 1)
		cancCh := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			confCh <- performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ID+"/confirm", tokenA, `{"option":"confirm","session_version":0}`)
		}()
		go func() {
			cancCh <- performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ID+"/cancel", tokenA, `{"session_version":0}`)
		}()
		for _, ch := range []<-chan *httptest.ResponseRecorder{confCh, cancCh} {
			select {
			case w := <-ch:
				require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
				assert.Contains(t, w.Body.String(), `"PROPOSAL_ALREADY_RESOLVED"`, w.Body.String())
			case <-time.After(3 * time.Second):
				t.Fatal("concurrent HTTP confirm/cancel blocked on executing card")
			}
		}
		close(exec.release)
		select {
		case code := <-firstCh:
			assert.Equal(t, http.StatusOK, code)
		case <-time.After(5 * time.Second):
			t.Fatal("first confirm did not complete")
		}
		assert.Equal(t, int32(1), exec.dispCalls.Load())
	})
}

func TestT06TaskCreateStandaloneDirectiveInterceptorHTTP(t *testing.T) {
	srv, _, h, tokenA, _ := newAgentTaskTestEnv(t)
	sub := newFakeTaskSubmitter()
	h.SetTaskSubmitter(sub)
	ctx := context.Background()

	countTasks := func() int {
		tasks, err := srv.store.AgentTask().ListSessionTasks(ctx, "user-a", store.AgentTaskChannelWeb, 0, 100)
		require.NoError(t, err)
		return len(tasks)
	}
	submittedCount := func() int {
		sub.mu.Lock()
		defer sub.mu.Unlock()
		return len(sub.submitted)
	}

	directives := []string{"确认", "confirm", "Confirm", "CONFIRM", "prop_test123", "prop_abc-DEF_09", "  确认。  ", "confirm!"}
	for _, msg := range directives {
		for _, modelID := range []string{"model-user-a", ""} {
			beforeTasks := countTasks()
			beforeSubmits := submittedCount()
			w, decoded := postAgentTask(t, srv, tokenA, taskCreateBody("req-dir-"+uuid.NewString(), msg, modelID, 0))
			require.Equal(t, http.StatusBadRequest, w.Code, "directive %q (model=%q) must return 400, body=%s", msg, modelID, w.Body.String())
			assert.Equal(t, "PROPOSAL_TARGET_REQUIRED", decoded["code"], "directive %q (model=%q) got body %s", msg, modelID, w.Body.String())
			assert.Equal(t, beforeTasks, countTasks(), "intercepted directive must create zero agent_tasks rows")
			h.RunTaskOnce(ctx)
			assert.Equal(t, beforeSubmits, submittedCount(), "intercepted directive must cause zero model submissions")
		}
	}

	// Positive controls: normal questions containing confirm words must NOT be intercepted.
	positiveQuestions := []string{"帮我确认一下 ETH 止损在不在", "确认一下", "confirm ETH stop", "确认 prop_abc123", "1"}
	for _, msg := range positiveQuestions {
		beforeTasks := countTasks()
		w, decoded := postAgentTask(t, srv, tokenA, taskCreateBody("req-pos-"+uuid.NewString(), msg, "model-user-a", 0))
		require.Equal(t, http.StatusAccepted, w.Code, "normal question %q must pass interceptor: %s", msg, w.Body.String())
		assert.NotEqual(t, "PROPOSAL_TARGET_REQUIRED", decoded["code"])
		assert.Equal(t, beforeTasks+1, countTasks(), "normal question must create a task row")
	}
	h.RunTaskOnce(ctx)
	require.Eventually(t, func() bool {
		return submittedCount() >= len(positiveQuestions)
	}, 5*time.Second, 10*time.Millisecond, "normal questions must reach Harness/model submitter boundary")

	// Without model, normal question hits model gate while standalone directive still gets PROPOSAL_TARGET_REQUIRED.
	wNoModelQ, decNoModelQ := postAgentTask(t, srv, tokenA, taskCreateBody("req-nm-q", "帮我确认一下 ETH 止损在不在", "", 0))
	require.Equal(t, http.StatusBadRequest, wNoModelQ.Code)
	assert.Equal(t, "MODEL_NOT_CONFIGURED", decNoModelQ["code"])

	// /clear special case still bypasses model gate and advances session once.
	wClear, decClear := postAgentTask(t, srv, tokenA, taskCreateBody("req-clear-t06", "/clear", "", 0))
	require.Equal(t, http.StatusOK, wClear.Code, wClear.Body.String())
	assert.Equal(t, true, decClear["cleared"])
	assert.Equal(t, float64(1), decClear["session_version"])
}
