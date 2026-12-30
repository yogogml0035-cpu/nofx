package gate

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/store"
)

// AC-05 / A8b and ticket 19: every fill of a multi-fill order is receipted
// against the intent that produced the exchange order. Quantity and fee
// accumulate; the stage only reaches confirmed on the final fill; a replay of
// the same trade changes nothing and no order is sent again.
func TestSyncReceiptsEveryFillAgainstIntentOnce(t *testing.T) {
	first := myTrade(77, "DOGE_USDT", "t-nofx-ai", "17", "0")
	first["order_id"] = "977"
	trades := []map[string]interface{}{first}
	gt, st, _ := syncHarnessWithTrades(t, &trades)
	accountKey := gt.ledgerAccountKey()
	require.NotEmpty(t, accountKey)

	intent, _, err := st.ExecutionIntent().Prepare(&store.ExecutionIntent{
		AccountKey: accountKey, ActionID: "act-lost-receipt", Cause: store.IntentCauseAutoDecision,
		UserID: "user-1", TraderID: "trader-1", Symbol: "DOGEUSDT", Side: "LONG", Action: "open_long",
		AuthorizationMode: store.IntentAuthAutonomous, RequestedQuantity: 340, RiskBounded: true,
	})
	require.NoError(t, err)
	_, err = st.ExecutionIntent().CompareAndDispatch(intent.ID, 0, 0)
	require.NoError(t, err)
	require.NoError(t, st.ExecutionIntent().MarkSent(intent.ID, "977"))

	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	fill, err := st.Order().GetFillByExchangeTradeID("exchange-1", "77")
	require.NoError(t, err)
	require.NotNil(t, fill)

	row, err := st.ExecutionIntent().GetByAccountAction(accountKey, "act-lost-receipt")
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.True(t, row.ReceiptReconciled)
	assert.Equal(t, "977", row.ExchangeOrderID)
	assert.Equal(t, "77", row.FillTradeID)
	assert.InDelta(t, fill.Quantity, row.FilledQuantity, 1e-9, "the first receipt carries its own fill quantity")
	assert.InDelta(t, fill.Commission, row.Fee, 1e-9)
	assert.Equal(t, fill.CommissionAsset, row.FeeCurrency)
	assert.Equal(t, store.IntentStageSent, row.Stage, "one observed fill does not prove the order finished")

	// The second fill of the same order accumulates and confirms.
	second := myTrade(78, "DOGE_USDT", "t-nofx-ai", "17", "0")
	second["order_id"] = "977"
	trades = append(trades, second)
	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	row, err = st.ExecutionIntent().GetByAccountAction(accountKey, "act-lost-receipt")
	require.NoError(t, err)
	assert.Equal(t, store.IntentStageConfirmed, row.Stage)
	assert.InDelta(t, 340, row.FilledQuantity, 1e-9, "both fills accumulate")
	assert.InDelta(t, 0.002, row.Fee, 1e-9, "both fees accumulate")
	assert.Equal(t, "78", row.FillTradeID)
	fills, err := st.ExecutionIntent().ListIntentFills(row.ID)
	require.NoError(t, err)
	require.Len(t, fills, 2, "each trade id is receipted exactly once")

	// The same trades replay without changing the receipt.
	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	again, err := st.ExecutionIntent().GetByAccountAction(accountKey, "act-lost-receipt")
	require.NoError(t, err)
	assert.InDelta(t, 340, again.FilledQuantity, 1e-9)
	assert.InDelta(t, 0.002, again.Fee, 1e-9)
}

func TestReconcileIntentReceiptIsScopedToFillAccount(t *testing.T) {
	st := newFundingStore(t)
	accountA := store.DeriveAccountKey("gate", "api.gateio.ws", "58000903")
	accountB := store.DeriveAccountKey("gate", "api.gateio.ws", "58000904")
	for _, item := range []struct {
		exchangeID string
		accountKey string
	}{
		{exchangeID: "exchange-a", accountKey: accountA},
		{exchangeID: "exchange-b", accountKey: accountB},
	} {
		require.NoError(t, st.GormDB().Create(&store.Exchange{
			ID: item.exchangeID, UserID: "user-shared", Name: item.exchangeID, Type: "cex",
			ExchangeType: "gate", AccountKey: item.accountKey,
		}).Error)
	}

	prepare := func(accountKey, actionID string) *store.ExecutionIntent {
		t.Helper()
		intent, _, err := st.ExecutionIntent().Prepare(&store.ExecutionIntent{
			AccountKey: accountKey, ActionID: actionID, Cause: store.IntentCauseAutoDecision,
			UserID: "user-shared", TraderID: "trader-shared", Symbol: "DOGEUSDT", Side: "LONG",
			Action: "open_long", AuthorizationMode: store.IntentAuthAutonomous,
			RequestedQuantity: 2, RiskBounded: true,
		})
		require.NoError(t, err)
		_, err = st.ExecutionIntent().CompareAndDispatch(intent.ID, 0, 0)
		require.NoError(t, err)
		require.NoError(t, st.ExecutionIntent().MarkSent(intent.ID, "shared-order"))
		return intent
	}
	intentA := prepare(accountA, "action-a")
	intentB := prepare(accountB, "action-b")
	require.NoError(t, st.GormDB().Model(&store.ExecutionIntent{}).Where("id = ?", intentB.ID).
		Update("created_at", time.Now().UnixMilli()+1000).Error)

	now := time.Now().UnixMilli()
	raw := store.RawFill{
		ExchangeID: "exchange-a", ExchangeType: "gate", AccountKey: accountA,
		Symbol: "DOGEUSDT", ExchangeOrderID: "shared-order", ExchangeTradeID: "intent-fill-a",
		Side: "BUY", Price: 0.05, RawPrice: "0.05", Quantity: 2, RawQuantity: "2",
		Fee: 0.001, RawFee: "-0.001", FeeSign: -1, FeeAsset: "USDT",
		ExecTimeNs: now * int64(time.Millisecond), CreateTimeRaw: "1700000000.123",
		OrderType: "MARKET", OrderAction: "open_long",
	}
	cursor, err := st.EvidenceLedger().BeginFillSync("exchange-a", accountA, store.FillSyncStreamDefault, now)
	require.NoError(t, err)
	_, err = st.EvidenceLedger().ApplyFillPage(store.FillPage{
		ExchangeID: "exchange-a", AccountKey: accountA, Stream: store.FillSyncStreamDefault,
		Limit: 10, Final: true, Cursor: cursor, Trades: []store.RawFill{raw},
		Link: func(tx *gorm.DB, applied store.AppliedFill) error {
			return reconcileIntentReceiptTx(tx, applied)
		},
	})
	require.NoError(t, err)

	reloadedA, err := st.ExecutionIntent().Get(intentA.ID)
	require.NoError(t, err)
	reloadedB, err := st.ExecutionIntent().Get(intentB.ID)
	require.NoError(t, err)
	assert.True(t, reloadedA.ReceiptReconciled,
		"account-a fill must reconcile account-a's intent")
	assert.False(t, reloadedB.ReceiptReconciled,
		"account-a fill must not reconcile account-b's intent with the same order id")
}
