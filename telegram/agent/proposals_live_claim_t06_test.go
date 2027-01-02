package agent

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/store"
)

func tgRawProposal(t *testing.T, st *store.Store, id string) *store.ActionProposal {
	t.Helper()
	row, err := st.ActionProposal().GetForUser(context.Background(), "user-a", id)
	require.NoError(t, err)
	require.NotNil(t, row)
	return row
}

func TestT06TelegramLivePreparedSurvivesConfirmCancelAndReadStage(t *testing.T) {
	openT06TelegramDualStore(t, "tgliveprep", func(t *testing.T, st *store.Store) {
		llm := &mockLLM{}
		entered := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
		defer releaseFn()
		var calls atomic.Int32
		var enterOnce sync.Once
		mgr := newT06TelegramManager(t, st, llm,
			WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _, proposalID, _ string, _ ManualTradeSpec) (map[string]any, error) {
				calls.Add(1)
				enterOnce.Do(func() { close(entered) })
				select {
				case <-release:
				case <-time.After(8 * time.Second):
					return map[string]any{"stage": "not_sent", "error": "barrier timeout"}, nil
				}
				opID := manualOperationIDForTest(proposalID)
				if err := st.ExecutionIntent().MarkSent(opID, "ord-tg-live-1"); err != nil {
					return nil, err
				}
				return map[string]any{"stage": "sent", "order_id": "ord-tg-live-1"}, nil
			})))
		card := t06DraftTradeCard(t, mgr, llm)
		a, _ := mgr.getOrCreate(1001)

		type tgRes struct {
			out *ConfirmOutcome
			err error
		}
		firstCh := make(chan tgRes, 1)
		go func() {
			out, err := a.ConfirmProposal(context.Background(), "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, card.ProposalID))
			firstCh <- tgRes{out, err}
		}()

		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			releaseFn()
			t.Fatal("telegram trade executor was not entered within 10s")
		}

		opID := manualOperationIDForTest(card.ProposalID)
		rawRow := tgRawProposal(t, st, card.ProposalID)
		require.Equal(t, store.ProposalStatusExecuting, rawRow.Status)
		prev, err := rawRow.DecodeResult()
		require.NoError(t, err)
		require.Equal(t, store.IntentStagePrepared, prev.Stage)
		intentBefore, err := st.ExecutionIntent().Get(opID)
		require.NoError(t, err)
		require.Equal(t, store.IntentStagePrepared, intentBefore.Stage)

		stage := a.reconciledTelegramTradeStage(rawRow, prev)
		assert.Equal(t, store.IntentStagePrepared, stage, "live prepared read projection must not report not_sent")
		assert.Equal(t, store.ProposalStatusExecuting, tgRawProposal(t, st, card.ProposalID).Status,
			"reconciledTelegramTradeStage must not abort live executing proposal")
		intentAfterStage, err := st.ExecutionIntent().Get(opID)
		require.NoError(t, err)
		assert.Equal(t, store.IntentStagePrepared, intentAfterStage.Stage,
			"reconciledTelegramTradeStage must not CAS live prepared intent to not_sent")

		confOut, confErr := a.ConfirmProposal(context.Background(), "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, card.ProposalID))
		assert.ErrorIs(t, confErr, store.ErrProposalAlreadyResolved, "Telegram concurrent confirm on live executing must return ErrProposalAlreadyResolved")
		assert.Nil(t, confOut)
		assert.Equal(t, store.ProposalStatusExecuting, tgRawProposal(t, st, card.ProposalID).Status)

		cancRes, cancErr := a.CancelProposal(context.Background(), "user-a", 1001, card.ProposalID, "zh", tgTestAuth(st, 1001, card.ProposalID))
		assert.ErrorIs(t, cancErr, store.ErrProposalAlreadyResolved, "Telegram cancel on live executing must return ErrProposalAlreadyResolved")
		assert.Nil(t, cancRes)
		assert.Equal(t, store.ProposalStatusExecuting, tgRawProposal(t, st, card.ProposalID).Status)
		intentFinalLive, err := st.ExecutionIntent().Get(opID)
		require.NoError(t, err)
		assert.Equal(t, store.IntentStagePrepared, intentFinalLive.Stage)

		releaseFn()
		var first tgRes
		select {
		case first = <-firstCh:
		case <-time.After(10 * time.Second):
			t.Fatal("first Telegram confirm hung after release")
		}
		require.NoError(t, first.err)
		require.NotNil(t, first.out)
		assert.Equal(t, nofxiagent.ProposalStatusConfirmed, first.out.Result.Status)
		assert.Equal(t, store.IntentStageSent, first.out.Result.Stage)
		assert.Equal(t, int32(1), calls.Load(), "Telegram trade executor invoked exactly once")

		stored := tgRawProposal(t, st, card.ProposalID)
		assert.Equal(t, store.ProposalStatusConfirmed, stored.Status)
		dec, err := stored.DecodeResult()
		require.NoError(t, err)
		assert.Equal(t, store.IntentStageSent, dec.Stage)
		intentFinal, err := st.ExecutionIntent().Get(opID)
		require.NoError(t, err)
		assert.Equal(t, store.IntentStageSent, intentFinal.Stage)

		repeatOut, repeatErr := a.ConfirmProposal(context.Background(), "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, card.ProposalID))
		require.NoError(t, repeatErr)
		require.NotNil(t, repeatOut)
		assert.True(t, repeatOut.Result.AlreadyProcessed)
		assert.Equal(t, nofxiagent.ProposalStatusConfirmed, repeatOut.Result.Status)
		assert.Equal(t, int32(1), calls.Load(), "repeat Telegram confirm after sent must not re-dispatch")
	})
}

func TestT06TelegramCrashWindowsReconcileAndNeverRedispatch(t *testing.T) {
	t.Run("panic_after_tx1_prepared_reconciles_to_failed_idempotent", func(t *testing.T) {
		openT06TelegramDualStore(t, "tgcrashprep", func(t *testing.T, st *store.Store) {
			llm := &mockLLM{}
			var calls atomic.Int32
			mgr := newT06TelegramManager(t, st, llm,
				WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _, _, _ string, _ ManualTradeSpec) (map[string]any, error) {
					calls.Add(1)
					panic("simulated telegram crash after TX1 before exchange send")
				})))
			card := t06DraftTradeCard(t, mgr, llm)
			a, _ := mgr.getOrCreate(1001)

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_, _ = a.ConfirmProposal(context.Background(), "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, card.ProposalID))
			}()
			require.NotNil(t, recovered)
			assert.Equal(t, int32(1), calls.Load())

			rawAfterPanic := tgRawProposal(t, st, card.ProposalID)
			assert.Equal(t, store.ProposalStatusExecuting, rawAfterPanic.Status, "TX1 executing must be durable after panic unwind")
			intentAfterPanic, err := st.ExecutionIntent().Get(manualOperationIDForTest(card.ProposalID))
			require.NoError(t, err)
			assert.Equal(t, store.IntentStagePrepared, intentAfterPanic.Stage)

			out1, err1 := a.ConfirmProposal(context.Background(), "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, card.ProposalID))
			assert.NoError(t, err1, "repeat confirm on unowned crash-reconciled failed card must be idempotent, not 409: err=%v", err1)
			if assert.NotNil(t, out1) && assert.NotNil(t, out1.Result) {
				assert.Equal(t, nofxiagent.ProposalStatusFailed, out1.Result.Status)
				assert.True(t, out1.Result.AlreadyProcessed)
			}
			stored := tgRawProposal(t, st, card.ProposalID)
			assert.Equal(t, store.ProposalStatusFailed, stored.Status, "orphan Telegram executing+prepared must become failed in DB")
			dec, decErr := stored.DecodeResult()
			require.NoError(t, decErr)
			assert.Equal(t, store.IntentStageNotSent, dec.Stage, "stored result.stage must be not_sent after orphan CAS")
			intentAfter, err := st.ExecutionIntent().Get(manualOperationIDForTest(card.ProposalID))
			require.NoError(t, err)
			assert.Equal(t, store.IntentStageNotSent, intentAfter.Stage)

			for i := 0; i < 2; i++ {
				outN, errN := a.ConfirmProposal(context.Background(), "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, card.ProposalID))
				require.NoError(t, errN)
				require.NotNil(t, outN)
				assert.Equal(t, nofxiagent.ProposalStatusFailed, outN.Result.Status)
				assert.True(t, outN.Result.AlreadyProcessed)
			}
			assert.Equal(t, int32(1), calls.Load(), "crash reconcile + repeats must cause zero additional trade executor calls")
		})
	})

	t.Run("crash_after_compare_and_dispatch_stays_dispatching_never_resent", func(t *testing.T) {
		openT06TelegramDualStore(t, "tgcrashdisp", func(t *testing.T, st *store.Store) {
			llm := &mockLLM{}
			var calls atomic.Int32
			mgr := newT06TelegramManager(t, st, llm,
				WithManualTradeExecutor(manualTradeExecFunc(func(_ context.Context, _, proposalID, _ string, _ ManualTradeSpec) (map[string]any, error) {
					calls.Add(1)
					opID := manualOperationIDForTest(proposalID)
					intent, err := st.ExecutionIntent().Get(opID)
					if err != nil || intent == nil {
						return nil, errors.New("intent missing before CompareAndDispatch")
					}
					if _, err := st.ExecutionIntent().CompareAndDispatch(opID, intent.Epoch, intent.LifecycleRevision); err != nil {
						return nil, err
					}
					panic("simulated telegram crash after CompareAndDispatch before exchange response")
				})))
			card := t06DraftTradeCard(t, mgr, llm)
			a, _ := mgr.getOrCreate(1001)

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				_, _ = a.ConfirmProposal(context.Background(), "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, card.ProposalID))
			}()
			require.NotNil(t, recovered)
			opID := manualOperationIDForTest(card.ProposalID)
			intent, err := st.ExecutionIntent().Get(opID)
			require.NoError(t, err)
			require.Equal(t, store.IntentStageDispatching, intent.Stage)

			rawRow := tgRawProposal(t, st, card.ProposalID)
			prev, err := rawRow.DecodeResult()
			require.NoError(t, err)
			stage := a.reconciledTelegramTradeStage(rawRow, prev)
			assert.NotEqual(t, store.IntentStageNotSent, stage, "dispatching intent must never be reported as not_sent")

			out, confErr := a.ConfirmProposal(context.Background(), "user-a", 1001, card.ProposalID, nofxiagent.ProposalOptionConfirm, "", "zh", tgTestAuth(st, 1001, card.ProposalID))
			assert.ErrorIs(t, confErr, store.ErrProposalAlreadyResolved)
			assert.Nil(t, out)
			_, cancErr := a.CancelProposal(context.Background(), "user-a", 1001, card.ProposalID, "zh", tgTestAuth(st, 1001, card.ProposalID))
			assert.ErrorIs(t, cancErr, store.ErrProposalAlreadyResolved)

			assert.Equal(t, store.ProposalStatusExecuting, tgRawProposal(t, st, card.ProposalID).Status,
				"proposal with dispatching intent must stay executing (not failed/not_sent and not confirmed)")
			intentAfter, err := st.ExecutionIntent().Get(opID)
			require.NoError(t, err)
			assert.Equal(t, store.IntentStageDispatching, intentAfter.Stage, "dispatching intent must never be CASed to not_sent")
			assert.Equal(t, int32(1), calls.Load(), "dispatching crash must never re-enter trade executor")
		})
	})
}
