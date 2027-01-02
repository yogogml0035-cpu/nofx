package agent

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/store"
)

type g05HookedManualExec struct {
	*manualTradeExecutor
	beforeDispatch func(*store.ActionProposal)
}

func (e *g05HookedManualExec) DispatchTradeProposal(ctx context.Context, uid string, row *store.ActionProposal) (store.ProposalResult, error) {
	if e.beforeDispatch != nil {
		e.beforeDispatch(row)
	}
	return e.manualTradeExecutor.DispatchTradeProposal(ctx, uid, row)
}

func TestStaticFixG05FailedIntentRefreshKeepsNonNilCurrent(t *testing.T) {
	t06F01Stores(t, func(t *testing.T, primary, peer *store.Store) {
		uid := "user-a"
		exID := "ex-g05-" + t06F01Rand(6)
		gw := newT06F01GateServer(t, t06F01GateConfig{
			Contract: "BTC_USDT", Size: "12850", Entry: "50000", Mark: "50000",
			Quanto: "0.0001", AcctTotal: "500000",
		})
		ag, _ := t06F01SeedAndAgent(t, primary, exID)
		srv := t06F01WebHTTPServer(t, ag)
		tok := t06F01JWT(t, uid)
		t.Cleanup(func() { manualTradeBeforeSendCheckHook = nil })

		var armed, failGet atomic.Bool
		gdb := primary.GormDB()
		require.NoError(t, gdb.Callback().Update().After("gorm:update").Register("test:g05_markns", func(tx *gorm.DB) {
			if !armed.Load() || tx.Statement.Table != "execution_intents" {
				return
			}
			if m, ok := tx.Statement.Dest.(map[string]interface{}); ok {
				if stg, ok := m["stage"].(string); ok && stg == store.IntentStageNotSent {
					failGet.Store(true)
				}
			}
		}))
		t.Cleanup(func() { _ = gdb.Callback().Update().Remove("test:g05_markns") })
		require.NoError(t, gdb.Callback().Query().Before("gorm:query").Register("test:g05_failget", func(tx *gorm.DB) {
			if failGet.Load() && tx.Statement.Table == "execution_intents" {
				_ = tx.AddError(errors.New("injected intent Get failure after MarkNotSent"))
			}
		}))
		t.Cleanup(func() { _ = gdb.Callback().Query().Remove("test:g05_failget") })

		inner := newManualTradeExecutor(ag)
		hooked := &g05HookedManualExec{
			manualTradeExecutor: inner,
			beforeDispatch: func(row *store.ActionProposal) {
				spec, decErr := decodeManualTradeSpec(row.ArgsJSON)
				require.NoError(t, decErr)
				conflictID := "act-g05-cf-" + t06F01Rand(6)
				prep, _, pErr := primary.ExecutionIntent().Prepare(&store.ExecutionIntent{
					ActionID: conflictID, AccountKey: spec.AccountKey, UserID: row.UserID,
					Symbol: "BTCUSDT", Side: "LONG", Action: "open_long",
					AuthorizationMode: store.IntentAuthUserConfirmed, RiskBounded: true,
				})
				require.NoError(t, pErr)
				require.NoError(t, gdb.Model(&store.ExecutionIntent{}).Where("id = ?", prep.ID).
					Updates(map[string]interface{}{"stage": store.IntentStageUnknown}).Error)
				armed.Store(true)
			},
		}
		ag.SetTradeProposalExecutor(hooked)

		cardID := t06F01CreateCard(t, ag, primary, uid, "zh", map[string]any{
			"action": "close_long", "position_side": "long", "symbol": "BTCUSDT", "exchange_id": exID,
		})
		orderBefore, _, _, _ := gw.writeCounts()
		st1, raw1, m1 := t06F01HTTP(t, srv, "POST", "/api/agent/proposals/"+cardID+"/confirm", tok, t06F01ConfirmBody("zh"))
		failGet.Store(false)
		require.Equal(t, 200, st1, raw1)
		opID := manualOperationID(cardID)
		intentRow, gErr := primary.ExecutionIntent().Get(opID)
		require.NoError(t, gErr)
		require.NotNil(t, intentRow)
		assert.Equal(t, store.IntentStageNotSent, intentRow.Stage, "DB intent must be not_sent (precondition)")
		assert.Equal(t, "failed", m1["status"], "not_sent pre-dispatch intent surfaces failed proposal status")
		assert.Equal(t, "not_sent", m1["stage"], "failed post-MarkNotSent refresh must not misreport not_sent as failed: %s", raw1)
		orderAfter, _, _, _ := gw.writeCounts()
		assert.Equal(t, orderBefore, orderAfter, "refused dispatch must place zero orders")
	})
}
