package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/store"
)

func t06LiveHTTPReq(ctx context.Context, method, target, body string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req.WithContext(ctx)
}

func t06LiveWebCtx() context.Context {
	return WithStoreUserID(uhta24TradeCtx(), "user-a")
}

func t06RawRow(t *testing.T, st *store.Store, id string) *store.ActionProposal {
	t.Helper()
	row, err := st.ActionProposal().GetForUser(context.Background(), "user-a", id)
	require.NoError(t, err)
	require.NotNil(t, row)
	return row
}

func t06IntentByOp(t *testing.T, st *store.Store, pid string) *store.ExecutionIntent {
	t.Helper()
	intent, err := st.ExecutionIntent().Get(manualOperationID(pid))
	require.NoError(t, err)
	require.NotNil(t, intent)
	return intent
}

func t06FindRecentCard(cards []ActionProposal, id string) *ActionProposal {
	for i := range cards {
		if cards[i].ProposalID == id {
			return &cards[i]
		}
	}
	return nil
}

type t06Gate struct {
	ch   chan struct{}
	once sync.Once
}

func newT06Gate() *t06Gate { return &t06Gate{ch: make(chan struct{})} }

func (g *t06Gate) Close() { g.once.Do(func() { close(g.ch) }) }

// t06ClaimBareStoreTx1 runs TX1 directly on the store without any Agent claim
// lifecycle, simulating a dead process's committed TX1 that left executing+prepared.
func t06ClaimBareStoreTx1(t *testing.T, st *store.Store, cardID string) *store.ActionProposal {
	t.Helper()
	ctx := context.Background()
	row, err := st.ActionProposal().GetForUser(ctx, "user-a", cardID)
	require.NoError(t, err)
	spec, err := decodeManualTradeSpec(row.ArgsJSON)
	require.NoError(t, err)
	claimed, _, already, err := st.ActionProposal().ClaimExecuting(
		ctx, "user-a", cardID, ProposalOptionConfirm, time.Now().UTC(), nil,
		store.WithClaimInTxHook(func(tx *gorm.DB, p *store.ActionProposal) error {
			res, perr := prepareManualTradeProposalIntentTx(tx, p, spec)
			if perr != nil {
				return perr
			}
			raw, merr := json.Marshal(res)
			if merr != nil {
				return merr
			}
			p.Result = string(raw)
			return nil
		}),
	)
	require.NoError(t, err)
	require.False(t, already)
	require.Equal(t, store.ProposalStatusExecuting, claimed.Status)
	return claimed
}

func t06InstallOnceConfirmedUpdateFailure(t *testing.T, st *store.Store, name string) {
	t.Helper()
	var fired atomic.Bool
	cbName := "t06_test_cb_" + name
	require.NoError(t, st.GormDB().Callback().Update().Before("gorm:update").Register(cbName, func(db *gorm.DB) {
		if fired.Load() {
			return
		}
		m, ok := db.Statement.Dest.(map[string]any)
		if !ok || m["status"] != store.ProposalStatusConfirmed {
			return
		}
		if fired.CompareAndSwap(false, true) {
			_ = db.AddError(errors.New("injected transient TX2 failure"))
		}
	}))
	t.Cleanup(func() {
		_ = st.GormDB().Callback().Update().Remove(cbName)
	})
}

type t06DispatchingStageExec struct {
	st        *store.Store
	dispCalls atomic.Int32
}

func (f *t06DispatchingStageExec) ExecuteTradeProposal(_ context.Context, tx *gorm.DB, p *store.ActionProposal, _ string) (store.ProposalResult, error) {
	spec, err := decodeManualTradeSpec(p.ArgsJSON)
	if err != nil {
		return store.ProposalResult{}, err
	}
	return prepareManualTradeProposalIntentTx(tx, p, spec)
}

func (f *t06DispatchingStageExec) DispatchTradeProposal(_ context.Context, _ string, row *store.ActionProposal) (store.ProposalResult, error) {
	f.dispCalls.Add(1)
	opID := manualOperationID(row.ID)
	intent, err := f.st.ExecutionIntent().Get(opID)
	if err != nil {
		return store.ProposalResult{}, err
	}
	if intent.Stage == store.IntentStagePrepared {
		if _, err := f.st.ExecutionIntent().CompareAndDispatch(opID, intent.Epoch, intent.LifecycleRevision); err != nil {
			return store.ProposalResult{}, err
		}
	}
	return store.ProposalResult{
		OperationID: opID, Stage: store.IntentStageDispatching, RefreshScopes: tradeRefreshScopes(),
		Payload: map[string]any{"operation_id": opID},
	}, nil
}

func TestT06LivePreparedTradeSurvivesConcurrentReadConfirmCancel(t *testing.T) {
	t.Run("reads_keep_live_executing", func(t *testing.T) {
		openT06TradeDualDB(t, "livespread", func(t *testing.T, primary, peer *store.Store) {
			a1, a2, adapter, exID, _ := setupT06TradeAgents(t, primary, peer)
			card := t06CreateCloseProposal(t, a1, exID)
			tx1Done := make(chan struct{})
			gate := newT06Gate()
			release := gate.ch
			proposalAfterClaimBeforeCoordinatorHook = func(_, _ string) {
				close(tx1Done)
				<-release
			}
			defer func() { proposalAfterClaimBeforeCoordinatorHook = nil }()

			type cres struct {
				r   *ProposalExecutionResult
				err error
			}
			ch := make(chan cres, 1)
			go func() {
				r, err := a1.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
				ch <- cres{r, err}
			}()

			select {
			case <-tx1Done:
			case <-time.After(10 * time.Second):
				t.Fatal("TX1 did not commit within 10s")
			}
			defer gate.Close()

			got, ok := a2.ensureProposals().Get(context.Background(), "user-a", card.ProposalID)
			assert.True(t, ok)
			assert.Equal(t, ProposalStatusExecuting, got.Status, "concurrent Get must not flip live executing card status")
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status,
				"raw DB row must stay executing during live prepared window")
			assert.Equal(t, store.IntentStagePrepared, t06IntentByOp(t, peer, card.ProposalID).Stage,
				"concurrent Get must not CAS live prepared intent to not_sent")

			_, recent, listErr := a2.ensureProposals().listSessionProposals(context.Background(), "user-a", store.AgentTaskChannelWeb, 0)
			require.NoError(t, listErr)
			recentCard := t06FindRecentCard(recent, card.ProposalID)
			require.NotNil(t, recentCard, "executing card must be visible in session recent list")
			assert.Equal(t, ProposalStatusExecuting, recentCard.Status, "session list read must keep live card executing")
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status)

			h2 := NewWebHandler(a2, slog.Default())
			rec := httptest.NewRecorder()
			h2.HandleGetSession(rec, t06LiveHTTPReq(t06LiveWebCtx(), http.MethodGet, "/api/agent/session", ""))
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var sessBody struct {
				RecentProposals []struct {
					ProposalID string `json:"proposal_id"`
					Status     string `json:"status"`
				} `json:"recent_proposals"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &sessBody))
			foundStatus := ""
			for _, c := range sessBody.RecentProposals {
				if c.ProposalID == card.ProposalID {
					foundStatus = c.Status
				}
			}
			assert.Equal(t, "executing", foundStatus, "GET /api/agent/session must report live prepared trade as executing")
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status,
				"session HTTP read must not write failed to DB")

			view, viewErr := a2.executionResultFromCard(context.Background(), "user-a",
				wireCardMust(t, t06RawRow(t, peer, card.ProposalID)), ProposalOptionConfirm, "zh", true)
			require.NoError(t, viewErr)
			assert.Equal(t, ProposalStatusExecuting, view.Status, "read model must keep live proposal status executing")

			gate.Close()
			var first cres
			select {
			case first = <-ch:
			case <-time.After(15 * time.Second):
				t.Fatal("first confirm hung after release")
			}
			require.NoError(t, first.err)
			require.NotNil(t, first.r)
			assert.Equal(t, ProposalStatusConfirmed, first.r.Status, "live in-process trade must NOT be aborted by concurrent read")
			assert.Equal(t, store.IntentStageSent, first.r.Stage)
			assert.Equal(t, int32(1), adapter.closeCalls.Load(), "live trade must dispatch once, not be killed to not_sent by read")
			finalRow := t06RawRow(t, peer, card.ProposalID)
			assert.Equal(t, store.ProposalStatusConfirmed, finalRow.Status)
			finalDec, err := finalRow.DecodeResult()
			require.NoError(t, err)
			assert.Equal(t, store.IntentStageSent, finalDec.Stage)
			assert.Equal(t, store.IntentStageSent, t06IntentByOp(t, peer, card.ProposalID).Stage)
			again, againErr := a2.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
			require.NoError(t, againErr)
			assert.True(t, again.AlreadyProcessed)
			assert.Equal(t, int32(1), adapter.closeCalls.Load())
		})
	})

	t.Run("repeat_confirm_and_cancel_rejected_409", func(t *testing.T) {
		openT06TradeDualDB(t, "liveprepcancel", func(t *testing.T, primary, peer *store.Store) {
			a1, a2, adapter, exID, _ := setupT06TradeAgents(t, primary, peer)
			card := t06CreateCloseProposal(t, a1, exID)
			tx1Done := make(chan struct{})
			gate := newT06Gate()
			release := gate.ch
			proposalAfterClaimBeforeCoordinatorHook = func(_, _ string) {
				close(tx1Done)
				<-release
			}
			defer func() { proposalAfterClaimBeforeCoordinatorHook = nil }()

			type cres struct {
				r   *ProposalExecutionResult
				err error
			}
			ch := make(chan cres, 1)
			go func() {
				r, err := a1.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
				ch <- cres{r, err}
			}()
			select {
			case <-tx1Done:
			case <-time.After(10 * time.Second):
				t.Fatal("TX1 did not commit within 10s")
			}
			defer gate.Close()

			r2, err2 := a2.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
			assert.ErrorIs(t, err2, ErrProposalAlreadyResolved, "concurrent Go confirm during live executing must return ErrProposalAlreadyResolved")
			assert.Nil(t, r2)
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status)
			assert.Equal(t, store.IntentStagePrepared, t06IntentByOp(t, peer, card.ProposalID).Stage)

			h2 := NewWebHandler(a2, slog.Default())
			confRec := httptest.NewRecorder()
			h2.HandleConfirmProposal(confRec, t06LiveHTTPReq(t06LiveWebCtx(), http.MethodPost,
				"/api/agent/proposals/"+card.ProposalID+"/confirm", `{"option":"confirm","session_version":0}`))
			assert.Equal(t, http.StatusConflict, confRec.Code, "HTTP repeat confirm on live executing: %s", confRec.Body.String())
			assert.Contains(t, confRec.Body.String(), `"code":"PROPOSAL_ALREADY_RESOLVED"`, confRec.Body.String())
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status)

			cancRec := httptest.NewRecorder()
			h2.HandleCancelProposal(cancRec, t06LiveHTTPReq(t06LiveWebCtx(), http.MethodPost,
				"/api/agent/proposals/"+card.ProposalID+"/cancel", `{"session_version":0}`))
			assert.Equal(t, http.StatusConflict, cancRec.Code, "HTTP cancel on live executing: %s", cancRec.Body.String())
			assert.Contains(t, cancRec.Body.String(), `"code":"PROPOSAL_ALREADY_RESOLVED"`, cancRec.Body.String())
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status,
				"cancel on live executing must not change proposal status")
			assert.Equal(t, store.IntentStagePrepared, t06IntentByOp(t, peer, card.ProposalID).Stage,
				"cancel on live executing must not CAS intent away from prepared")

			_, goCancErr := a2.CancelProposal(uhta24TradeCtx(), "user-a", card.ProposalID, "zh", int64(0))
			assert.ErrorIs(t, goCancErr, ErrProposalAlreadyResolved)
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status)

			gate.Close()
			select {
			case first := <-ch:
				require.NoError(t, first.err)
				require.NotNil(t, first.r)
				assert.Equal(t, ProposalStatusConfirmed, first.r.Status)
				assert.Equal(t, store.IntentStageSent, first.r.Stage)
			case <-time.After(15 * time.Second):
				t.Fatal("first confirm hung after release")
			}
			assert.Equal(t, int32(1), adapter.closeCalls.Load(), "exchange close count must be exactly 1 after release")
			assert.Equal(t, store.IntentStageSent, t06IntentByOp(t, peer, card.ProposalID).Stage)

			afterRec := httptest.NewRecorder()
			h2.HandleConfirmProposal(afterRec, t06LiveHTTPReq(t06LiveWebCtx(), http.MethodPost,
				"/api/agent/proposals/"+card.ProposalID+"/confirm", `{"option":"confirm","session_version":0}`))
			require.Equal(t, http.StatusOK, afterRec.Code, afterRec.Body.String())
			assert.Contains(t, afterRec.Body.String(), `"already_processed":true`)
			assert.Contains(t, afterRec.Body.String(), `"status":"confirmed"`)
			assert.Equal(t, int32(1), adapter.closeCalls.Load())
		})
	})
}

func wireCardMust(t *testing.T, row *store.ActionProposal) ActionProposal {
	t.Helper()
	card, err := wireProposalFromStore(row)
	require.NoError(t, err)
	return card
}

func TestT06ConcurrentClaimLosersDoNotUnregisterWinner(t *testing.T) {
	openT06TradeDualDB(t, "claimlosers", func(t *testing.T, primary, peer *store.Store) {
		const n = 5
		agents := make([]*Agent, n)
		a1, _, adapter, exID, _ := setupT06TradeAgents(t, primary, peer)
		agents[0] = a1
		for i := 1; i < n; i++ {
			st := primary
			if i%2 == 1 {
				st = peer
			}
			agents[i] = New(a1.traderManager, st, DefaultConfig(), slog.Default())
		}
		card := t06CreateCloseProposal(t, a1, exID)

		ready := make(chan struct{}, n)
		startAll := make(chan struct{})
		var beforeCount atomic.Int32
		proposalBeforeConfirmTxHook = func() {
			beforeCount.Add(1)
			ready <- struct{}{}
			<-startAll
		}
		defer func() { proposalBeforeConfirmTxHook = nil }()

		tx1Done := make(chan struct{})
		gate := newT06Gate()
		release := gate.ch
		proposalAfterClaimBeforeCoordinatorHook = func(_, _ string) {
			close(tx1Done)
			<-release
		}
		defer func() { proposalAfterClaimBeforeCoordinatorHook = nil }()

		type cres struct {
			idx int
			r   *ProposalExecutionResult
			err error
		}
		results := make(chan cres, n)
		for i := 0; i < n; i++ {
			go func(idx int, ag *Agent) {
				r, err := ag.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
				results <- cres{idx, r, err}
			}(i, agents[i])
		}

		for i := 0; i < n; i++ {
			select {
			case <-ready:
			case <-time.After(10 * time.Second):
				close(startAll)
				gate.Close()
				t.Fatal("not all goroutines reached pre-claim barrier")
			}
		}
		close(startAll)

		select {
		case <-tx1Done:
		case <-time.After(10 * time.Second):
			gate.Close()
			t.Fatal("no winner reached post-TX1 hook")
		}

		// Collect all loser results BEFORE releasing the live winner's coordinator.
		// Their deferred claim cleanup has therefore all executed while winner is live.
		losers := 0
		timeout := time.After(10 * time.Second)
		for losers < n-1 {
			select {
			case res := <-results:
				losers++
				if res.err == nil {
					t.Logf("loser idx=%d returned nil error status=%+v", res.idx, res.r)
				} else {
					assert.ErrorIs(t, res.err, ErrProposalAlreadyResolved, "loser idx=%d error", res.idx)
				}
			case <-timeout:
				gate.Close()
				t.Fatalf("only %d/%d losers returned while winner parked at post-TX1 hook", losers, n-1)
			}
		}

		assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status,
			"loser claim cleanups and pre-reads must not unregister or abort the live winner")
		gate.Close()

		var winner *cres
		// Winner's result was already buffered or will arrive immediately.
		select {
		case r := <-results:
			winner = &r
		case <-time.After(15 * time.Second):
			t.Fatal("winner confirm did not finish after release")
		}
		require.NotNil(t, winner)
		require.NoError(t, winner.err, "winner confirm must succeed after losers exited")
		require.NotNil(t, winner.r)
		assert.Equal(t, ProposalStatusConfirmed, winner.r.Status)
		assert.Equal(t, int32(1), adapter.closeCalls.Load(), "exactly one exchange close across concurrent claim storm")
	})
}

func TestT06CrashAfterTX1ReconcilesImmediatelyAndBlocksLateWake(t *testing.T) {
	t.Run("panic_after_tx1_immediate_cross_connection_reconcile", func(t *testing.T) {
		openT06TradeDualDB(t, "crashimmed", func(t *testing.T, primary, peer *store.Store) {
			a1, a2, adapter, exID, _ := setupT06TradeAgents(t, primary, peer)
			card := t06CreateCloseProposal(t, a1, exID)
			proposalAfterClaimBeforeCoordinatorHook = func(_, _ string) {
				panic("simulated crash after TX1 commit")
			}
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_, _ = a1.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
			}()
			proposalAfterClaimBeforeCoordinatorHook = nil
			require.NotNil(t, recovered)
			assert.Equal(t, int32(0), adapter.closeCalls.Load())

			// Before reconcile: TX1 state is durable and unowned.
			rawBefore := t06RawRow(t, peer, card.ProposalID)
			assert.Equal(t, store.ProposalStatusExecuting, rawBefore.Status)
			assert.Equal(t, store.IntentStagePrepared, t06IntentByOp(t, peer, card.ProposalID).Stage)

			// Immediate cross-connection Get (no sleep) must reconcile orphan to failed/not_sent.
			gotCard, ok := a2.ensureProposals().Get(context.Background(), "user-a", card.ProposalID)
			require.True(t, ok)
			assert.Equal(t, ProposalStatusFailed, gotCard.Status, "unowned executing+prepared must reconcile to failed on read")
			stored := t06RawRow(t, peer, card.ProposalID)
			assert.Equal(t, store.ProposalStatusFailed, stored.Status)
			dec, err := stored.DecodeResult()
			require.NoError(t, err)
			assert.Equal(t, store.IntentStageNotSent, dec.Stage, "orphaned prepared intent must persist result.stage=not_sent")
			assert.Equal(t, store.IntentStageNotSent, t06IntentByOp(t, peer, card.ProposalID).Stage)
			if dec.Payload != nil {
				assert.Equal(t, true, dec.Payload["error_user_safe"])
				assert.NotEmpty(t, dec.Payload["error"])
			}

			h2 := NewWebHandler(a2, slog.Default())
			for i := 0; i < 2; i++ {
				rec := httptest.NewRecorder()
				h2.HandleConfirmProposal(rec, t06LiveHTTPReq(t06LiveWebCtx(), http.MethodPost,
					"/api/agent/proposals/"+card.ProposalID+"/confirm", `{"option":"confirm","session_version":0}`))
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				var body map[string]any
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
				assert.Equal(t, "failed", body["status"], bodyString(body))
				assert.Equal(t, true, body["already_processed"], bodyString(body))
				assert.Equal(t, int32(0), adapter.closeCalls.Load(), "repeat confirm after crash must send zero orders")
			}
		})
	})

	t.Run("bare_store_tx1_session_list_reconcile_and_late_dispatch_blocked", func(t *testing.T) {
		openT06TradeDualDB(t, "baretx1late", func(t *testing.T, primary, peer *store.Store) {
			a1, a2, adapter, exID, _ := setupT06TradeAgents(t, primary, peer)
			card := t06CreateCloseProposal(t, a1, exID)
			claimed := t06ClaimBareStoreTx1(t, primary, card.ProposalID)
			assert.Equal(t, store.IntentStagePrepared, t06IntentByOp(t, peer, card.ProposalID).Stage)

			// Session list via second store/agent handle reconciles unowned executing+prepared.
			_, recent, err := a2.ensureProposals().listSessionProposals(context.Background(), "user-a", store.AgentTaskChannelWeb, 0)
			require.NoError(t, err)
			found := t06FindRecentCard(recent, card.ProposalID)
			require.NotNil(t, found)
			assert.Equal(t, ProposalStatusFailed, found.Status, "session list must reconcile unowned executing+prepared to failed")
			stored := t06RawRow(t, peer, card.ProposalID)
			assert.Equal(t, store.ProposalStatusFailed, stored.Status)
			dec, err := stored.DecodeResult()
			require.NoError(t, err)
			assert.Equal(t, store.IntentStageNotSent, dec.Stage)
			assert.Equal(t, store.IntentStageNotSent, t06IntentByOp(t, peer, card.ProposalID).Stage)

			// Late wake-up of the dead process's coordinator must not dispatch: intent already left prepared.
			lateRes, lateErr := newManualTradeExecutor(a1).DispatchTradeProposal(uhta24TradeCtx(), "user-a", claimed)
			require.NoError(t, lateErr)
			require.NotNil(t, lateRes)
			assert.Equal(t, store.IntentStageNotSent, lateRes.Stage)
			assert.Equal(t, int32(0), adapter.closeCalls.Load(), "late coordinator after CAS not_sent must send zero exchange orders")

			retry, retryErr := a2.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
			require.NoError(t, retryErr)
			require.NotNil(t, retry)
			assert.Equal(t, ProposalStatusFailed, retry.Status)
			assert.True(t, retry.AlreadyProcessed)
			assert.Equal(t, store.IntentStageNotSent, retry.Stage)
			assert.Equal(t, int32(0), adapter.closeCalls.Load())
		})
	})
}

func bodyString(v any) string {
	raw, _ := json.Marshal(v)
	return fmt.Sprintf("%s", raw)
}

func TestT06ExecutingDispatchingAndClearSessionProtectInFlightTrade(t *testing.T) {
	t.Run("live_dispatching_concurrent_confirm_cancel_409", func(t *testing.T) {
		openT06TradeDualDB(t, "livedisp", func(t *testing.T, primary, peer *store.Store) {
			a1, a2, adapter, exID, _ := setupT06TradeAgents(t, primary, peer)
			card := t06CreateCloseProposal(t, a1, exID)
			inFlight := make(chan struct{})
			gate := newT06Gate()
			release := gate.ch
			adapter.onClose = func() {
				close(inFlight)
				select {
				case <-release:
				case <-time.After(8 * time.Second):
				}
			}
			type cres struct {
				r   *ProposalExecutionResult
				err error
			}
			ch := make(chan cres, 1)
			go func() {
				r, err := a1.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
				ch <- cres{r, err}
			}()
			select {
			case <-inFlight:
			case <-time.After(10 * time.Second):
				gate.Close()
				t.Fatal("exchange round-trip did not start")
			}
			defer gate.Close()

			assert.Equal(t, store.IntentStageDispatching, t06IntentByOp(t, peer, card.ProposalID).Stage)
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status)

			h2 := NewWebHandler(a2, slog.Default())
			confRec := httptest.NewRecorder()
			h2.HandleConfirmProposal(confRec, t06LiveHTTPReq(t06LiveWebCtx(), http.MethodPost,
				"/api/agent/proposals/"+card.ProposalID+"/confirm", `{"option":"confirm","session_version":0}`))
			assert.Equal(t, http.StatusConflict, confRec.Code)
			assert.Contains(t, confRec.Body.String(), `"code":"PROPOSAL_ALREADY_RESOLVED"`)

			cancRec := httptest.NewRecorder()
			h2.HandleCancelProposal(cancRec, t06LiveHTTPReq(t06LiveWebCtx(), http.MethodPost,
				"/api/agent/proposals/"+card.ProposalID+"/cancel", `{"session_version":0}`))
			assert.Equal(t, http.StatusConflict, cancRec.Code)
			assert.Contains(t, cancRec.Body.String(), `"code":"PROPOSAL_ALREADY_RESOLVED"`)

			got, ok := a2.ensureProposals().Get(context.Background(), "user-a", card.ProposalID)
			require.True(t, ok)
			assert.Equal(t, ProposalStatusExecuting, got.Status)
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status)

			gate.Close()
			select {
			case first := <-ch:
				require.NoError(t, first.err)
				require.NotNil(t, first.r)
				assert.Equal(t, ProposalStatusConfirmed, first.r.Status)
				assert.Equal(t, store.IntentStageSent, first.r.Stage)
			case <-time.After(12 * time.Second):
				t.Fatal("confirm did not complete after release")
			}
			assert.Equal(t, int32(1), adapter.closeCalls.Load())
			assert.Equal(t, store.IntentStageSent, t06IntentByOp(t, peer, card.ProposalID).Stage)
		})
	})

	t.Run("crash_after_compare_and_dispatch_never_not_sent_or_confirmed", func(t *testing.T) {
		openT06TradeDualDB(t, "crashdisp", func(t *testing.T, primary, peer *store.Store) {
			a1, a2, adapter, exID, _ := setupT06TradeAgents(t, primary, peer)
			card := t06CreateCloseProposal(t, a1, exID)
			t06ClaimBareStoreTx1(t, primary, card.ProposalID)
			opID := manualOperationID(card.ProposalID)
			intent := t06IntentByOp(t, peer, card.ProposalID)
			_, err := primary.ExecutionIntent().CompareAndDispatch(opID, intent.Epoch, intent.LifecycleRevision)
			require.NoError(t, err)
			require.Equal(t, store.IntentStageDispatching, t06IntentByOp(t, peer, card.ProposalID).Stage)

			got, ok := a2.ensureProposals().Get(context.Background(), "user-a", card.ProposalID)
			require.True(t, ok)
			assert.Equal(t, ProposalStatusExecuting, got.Status, "dispatching intent must stay executing, never failed/not_sent or confirmed")
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status)
			assert.Equal(t, store.IntentStageDispatching, t06IntentByOp(t, peer, card.ProposalID).Stage,
				"read must never mark dispatching intent as not_sent")

			view, viewErr := a2.executionResultFromCard(context.Background(), "user-a", got, ProposalOptionConfirm, "zh", true)
			require.NoError(t, viewErr)
			assert.Equal(t, ProposalStatusExecuting, view.Status)
			assert.Equal(t, store.IntentStageDispatching, view.Stage,
				"live intent stage dispatching must override stale prepared snapshot on read model")
			assert.NotContains(t, FormatProposalResultText(*view, "zh"), "已成交")

			h2 := NewWebHandler(a2, slog.Default())
			confRec := httptest.NewRecorder()
			h2.HandleConfirmProposal(confRec, t06LiveHTTPReq(t06LiveWebCtx(), http.MethodPost,
				"/api/agent/proposals/"+card.ProposalID+"/confirm", `{"option":"confirm","session_version":0}`))
			assert.Equal(t, http.StatusConflict, confRec.Code)
			assert.Contains(t, confRec.Body.String(), `"code":"PROPOSAL_ALREADY_RESOLVED"`)
			cancRec := httptest.NewRecorder()
			h2.HandleCancelProposal(cancRec, t06LiveHTTPReq(t06LiveWebCtx(), http.MethodPost,
				"/api/agent/proposals/"+card.ProposalID+"/cancel", `{"session_version":0}`))
			assert.Equal(t, http.StatusConflict, cancRec.Code)
			assert.Contains(t, cancRec.Body.String(), `"code":"PROPOSAL_ALREADY_RESOLVED"`)
			assert.Equal(t, int32(0), adapter.closeCalls.Load())
		})
	})

	t.Run("clear_session_does_not_abort_live_executing_and_fences_gen0", func(t *testing.T) {
		openT06TradeDualDB(t, "clearlive", func(t *testing.T, primary, peer *store.Store) {
			a1, a2, adapter, exID, _ := setupT06TradeAgents(t, primary, peer)
			card := t06CreateCloseProposal(t, a1, exID)

			now := time.Now().UTC()
			pendingOther := &store.ActionProposal{
				ID: "prop_clear_pend_t06", UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
				ObjectType: "strategy", ObjectID: "strat-x", ActionKind: ProposalActionStrategyUpdate,
				Options: `[{"key":"confirm"}]`, Status: store.ProposalStatusPending,
				ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
			}
			require.NoError(t, primary.ActionProposal().Create(context.Background(), pendingOther))

			tx1Done := make(chan struct{})
			gate := newT06Gate()
			release := gate.ch
			proposalAfterClaimBeforeCoordinatorHook = func(_, _ string) {
				close(tx1Done)
				<-release
			}
			defer func() { proposalAfterClaimBeforeCoordinatorHook = nil }()

			type cres struct {
				r   *ProposalExecutionResult
				err error
			}
			ch := make(chan cres, 1)
			go func() {
				r, err := a1.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
				ch <- cres{r, err}
			}()
			select {
			case <-tx1Done:
			case <-time.After(10 * time.Second):
				t.Fatal("TX1 did not commit")
			}
			defer gate.Close()

			clearRes, clearErr := primary.AgentTask().ClearSession(context.Background(), "user-a", store.AgentTaskChannelWeb, 0)
			require.NoError(t, clearErr)
			assert.Equal(t, int64(1), clearRes.Generation)
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status,
				"ClearSession must not cancel or supersede an already-executing trade")
			assert.Equal(t, store.ProposalStatusSuperseded, t06RawRow(t, peer, pendingOther.ID).Status)

			got, ok := a2.ensureProposals().Get(context.Background(), "user-a", card.ProposalID)
			require.True(t, ok)
			assert.Equal(t, ProposalStatusExecuting, got.Status)

			_, staleConfErr := a2.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh", int64(0))
			assert.ErrorIs(t, staleConfErr, ErrProposalStale)
			_, curConfErr := a2.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh", int64(1))
			assert.ErrorIs(t, curConfErr, ErrProposalAlreadyResolved)
			_, legacyConfErr := a2.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
			assert.ErrorIs(t, legacyConfErr, ErrProposalAlreadyResolved)

			_, staleCancErr := a2.CancelProposal(uhta24TradeCtx(), "user-a", card.ProposalID, "zh", int64(0))
			assert.ErrorIs(t, staleCancErr, ErrProposalStale)
			_, curCancErr := a2.CancelProposal(uhta24TradeCtx(), "user-a", card.ProposalID, "zh", int64(1))
			assert.ErrorIs(t, curCancErr, ErrProposalAlreadyResolved)
			_, legacyCancErr := a2.CancelProposal(uhta24TradeCtx(), "user-a", card.ProposalID, "zh")
			assert.ErrorIs(t, legacyCancErr, ErrProposalAlreadyResolved)

			h2 := NewWebHandler(a2, slog.Default())
			rec0 := httptest.NewRecorder()
			h2.HandleConfirmProposal(rec0, t06LiveHTTPReq(t06LiveWebCtx(), http.MethodPost,
				"/api/agent/proposals/"+card.ProposalID+"/confirm", `{"option":"confirm","session_version":0}`))
			assert.Equal(t, http.StatusConflict, rec0.Code)
			assert.Contains(t, rec0.Body.String(), `"code":"PROPOSAL_STALE"`, rec0.Body.String())
			rec1 := httptest.NewRecorder()
			h2.HandleConfirmProposal(rec1, t06LiveHTTPReq(t06LiveWebCtx(), http.MethodPost,
				"/api/agent/proposals/"+card.ProposalID+"/confirm", `{"option":"confirm","session_version":1}`))
			assert.Equal(t, http.StatusConflict, rec1.Code)
			assert.Contains(t, rec1.Body.String(), `"code":"PROPOSAL_ALREADY_RESOLVED"`, rec1.Body.String())
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status)

			ghost := &store.ActionProposal{
				ID: "prop_late_gen0_live_t06", UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
				ObjectType: "strategy", ActionKind: ProposalActionStrategyUpdate,
				Options: `[{"key":"confirm"}]`, ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
			}
			ghostErr := peer.ActionProposal().Create(context.Background(), ghost)
			require.ErrorIs(t, ghostErr, store.ErrProposalStale)
			var ghostCount int64
			require.NoError(t, peer.GormDB().Model(&store.ActionProposal{}).Where("id = ?", ghost.ID).Count(&ghostCount).Error)
			assert.Equal(t, int64(0), ghostCount, "late gen-0 create after clear must write zero rows")

			gate.Close()
			select {
			case first := <-ch:
				require.NoError(t, first.err, "in-flight trade claimed before clear must still finalize cleanly")
				require.NotNil(t, first.r)
				assert.Equal(t, ProposalStatusConfirmed, first.r.Status)
			case <-time.After(15 * time.Second):
				t.Fatal("in-flight trade did not finish after ClearSession")
			}
			assert.Equal(t, int32(1), adapter.closeCalls.Load())
			assert.Equal(t, store.ProposalStatusConfirmed, t06RawRow(t, peer, card.ProposalID).Status)
			assert.Equal(t, store.IntentStageSent, t06IntentByOp(t, peer, card.ProposalID).Stage)
		})
	})

	t.Run("clear_session_winning_before_tx1_supersedes_and_sends_zero", func(t *testing.T) {
		openT06TradeDualDB(t, "clearwins", func(t *testing.T, primary, peer *store.Store) {
			a1, a2, adapter, exID, _ := setupT06TradeAgents(t, primary, peer)
			card := t06CreateCloseProposal(t, a1, exID)
			_, err := primary.AgentTask().ClearSession(context.Background(), "user-a", store.AgentTaskChannelWeb, 0)
			require.NoError(t, err)

			h2 := NewWebHandler(a2, slog.Default())
			confRec := httptest.NewRecorder()
			h2.HandleConfirmProposal(confRec, t06LiveHTTPReq(t06LiveWebCtx(), http.MethodPost,
				"/api/agent/proposals/"+card.ProposalID+"/confirm", `{"option":"confirm","session_version":0}`))
			assert.Equal(t, http.StatusConflict, confRec.Code, confRec.Body.String())
			assert.Contains(t, confRec.Body.String(), `"code":"PROPOSAL_STALE"`)
			assert.Equal(t, store.ProposalStatusSuperseded, t06RawRow(t, peer, card.ProposalID).Status)
			assert.Equal(t, int32(0), adapter.closeCalls.Load(), "clear before TX1 must result in zero exchange orders")
		})
	})
}

func TestT06Tx2FailureAfterExchangeOutcomeReadsRealIntentOnLaterRead(t *testing.T) {
	t.Run("tx2_fails_after_sent_intent_reconciles_to_sent", func(t *testing.T) {
		openT06TradeDualDB(t, "tx2sent", func(t *testing.T, primary, peer *store.Store) {
			a1, a2, adapter, exID, _ := setupT06TradeAgents(t, primary, peer)
			card := t06CreateCloseProposal(t, a1, exID)
			t06InstallOnceConfirmedUpdateFailure(t, primary, "t06cbSent")

			res, err := a1.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
			require.Error(t, err, "injected TX2 failure must surface as error")
			assert.Nil(t, res)
			assert.Equal(t, int32(1), adapter.closeCalls.Load(), "exchange already accepted close order once")

			rawRow := t06RawRow(t, peer, card.ProposalID)
			assert.Equal(t, store.ProposalStatusExecuting, rawRow.Status, "rolled-back TX2 leaves executing row")
			assert.Equal(t, store.IntentStageSent, t06IntentByOp(t, peer, card.ProposalID).Stage,
				"intent must already be sent after real exchange acceptance, never prepared")

			got, ok := a2.ensureProposals().Get(context.Background(), "user-a", card.ProposalID)
			require.True(t, ok)
			assert.Equal(t, ProposalStatusConfirmed, got.Status,
				"after claim ends, later read must reconcile executing row from real sent intent to confirmed, never not_sent")
			stored := t06RawRow(t, peer, card.ProposalID)
			assert.Equal(t, store.ProposalStatusConfirmed, stored.Status)
			dec, err := stored.DecodeResult()
			require.NoError(t, err)
			assert.Equal(t, store.IntentStageSent, dec.Stage)
			assert.Equal(t, store.IntentStageSent, t06IntentByOp(t, peer, card.ProposalID).Stage)

			again, againErr := a2.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
			require.NoError(t, againErr)
			assert.True(t, again.AlreadyProcessed)
			assert.Equal(t, ProposalStatusConfirmed, again.Status)
			assert.Equal(t, store.IntentStageSent, again.Stage)
			assert.NotContains(t, FormatProposalResultText(*again, "zh"), "未发送")
			assert.Equal(t, int32(1), adapter.closeCalls.Load(), "recovery must never resend")
		})
	})

	t.Run("tx2_fails_after_unknown_intent_reconciles_to_pending_verification", func(t *testing.T) {
		openT06TradeDualDB(t, "tx2unk", func(t *testing.T, primary, peer *store.Store) {
			a1, a2, adapter, exID, _ := setupT06TradeAgents(t, primary, peer)
			adapter.mu.Lock()
			adapter.closeErr = errors.New("request timed out")
			adapter.mu.Unlock()
			card := t06CreateCloseProposal(t, a1, exID)
			t06InstallOnceConfirmedUpdateFailure(t, primary, "t06cbUnk")

			_, err := a1.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
			require.Error(t, err)
			assert.Equal(t, store.IntentStageUnknown, t06IntentByOp(t, peer, card.ProposalID).Stage)
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status)

			got, ok := a2.ensureProposals().Get(context.Background(), "user-a", card.ProposalID)
			require.True(t, ok)
			assert.Equal(t, ProposalStatusConfirmed, got.Status)
			stored := t06RawRow(t, peer, card.ProposalID)
			dec, err := stored.DecodeResult()
			require.NoError(t, err)
			assert.Equal(t, "pending_verification", dec.Stage, "unknown intent reconciles to pending_verification, never not_sent or prepared")

			again, againErr := a2.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
			require.NoError(t, againErr)
			assert.Equal(t, ProposalStatusConfirmed, again.Status)
			assert.Equal(t, "pending_verification", again.Stage)
			assert.Contains(t, FormatProposalResultText(*again, "zh"), "待核")
			assert.NotContains(t, FormatProposalResultText(*again, "zh"), "已成交")
			assert.Equal(t, store.IntentStageUnknown, t06IntentByOp(t, peer, card.ProposalID).Stage)
			assert.Equal(t, int32(1), adapter.closeCalls.Load(), "unknown outcome must never blind-resend")
		})
	})

	t.Run("tx2_fails_after_dispatching_intent_never_marked_not_sent", func(t *testing.T) {
		openT06TradeDualDB(t, "tx2disp", func(t *testing.T, primary, peer *store.Store) {
			a1, a2, _, exID, _ := setupT06TradeAgents(t, primary, peer)
			card := t06CreateCloseProposal(t, a1, exID)
			exec := &t06DispatchingStageExec{st: primary}
			a1.SetTradeProposalExecutor(exec)
			t06InstallOnceConfirmedUpdateFailure(t, primary, "t06cbDisp")

			_, err := a1.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
			require.Error(t, err, "TX2 commit blocked after CompareAndDispatch")
			assert.Equal(t, int32(1), exec.dispCalls.Load())
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status)
			assert.Equal(t, store.IntentStageDispatching, t06IntentByOp(t, peer, card.ProposalID).Stage)

			got, ok := a2.ensureProposals().Get(context.Background(), "user-a", card.ProposalID)
			require.True(t, ok)
			assert.Equal(t, ProposalStatusExecuting, got.Status, "dispatching intent must stay executing in DB on later read")
			assert.Equal(t, store.ProposalStatusExecuting, t06RawRow(t, peer, card.ProposalID).Status)
			assert.Equal(t, store.IntentStageDispatching, t06IntentByOp(t, peer, card.ProposalID).Stage)

			view, viewErr := a2.executionResultFromCard(context.Background(), "user-a", got, ProposalOptionConfirm, "zh", true)
			require.NoError(t, viewErr)
			assert.Equal(t, ProposalStatusExecuting, view.Status)
			assert.Equal(t, store.IntentStageDispatching, view.Stage, "view stage must reflect live dispatching intent, not prepared/not_sent")

			_, confErr := a2.ConfirmProposal(uhta24TradeCtx(), "user-a", card.ProposalID, ProposalOptionConfirm, "", "zh")
			assert.ErrorIs(t, confErr, ErrProposalAlreadyResolved)
			assert.Equal(t, int32(1), exec.dispCalls.Load(), "must never re-enter DispatchTradeProposal for executing card")
		})
	})
}
