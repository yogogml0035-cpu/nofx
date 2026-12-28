package gate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

// AC-05 / A8b: a fill that arrives after its receipt was lost is receipted
// against the intent that produced the exchange order, exactly once. A replay
// of the same trade changes nothing and no order is sent again.
func TestSyncReceiptsLostFillAgainstIntentOnce(t *testing.T) {
	trade := myTrade(77, "DOGE_USDT", "t-nofx-ai", "17", "0")
	gt, st, _ := syncHarness(t, trade)

	orderID, _ := trade["order_id"].(string)
	intent, _, err := st.ExecutionIntent().Prepare(&store.ExecutionIntent{
		AccountKey: "acct-1", ActionID: "act-lost-receipt", Cause: store.IntentCauseAutoDecision,
		UserID: "user-1", TraderID: "trader-1", Symbol: "DOGEUSDT", Side: "LONG", Action: "open_long",
		AuthorizationMode: store.IntentAuthAutonomous, RequestedQuantity: 17, RiskBounded: true,
	})
	require.NoError(t, err)
	_, err = st.ExecutionIntent().CompareAndDispatch(intent.ID, 0, 0)
	require.NoError(t, err)
	require.NoError(t, st.ExecutionIntent().MarkSent(intent.ID, orderID))

	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	fill, err := st.Order().GetFillByExchangeTradeID("exchange-1", "77")
	require.NoError(t, err)
	require.NotNil(t, fill)

	row, err := st.ExecutionIntent().GetByAccountAction("acct-1", "act-lost-receipt")
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.True(t, row.ReceiptReconciled)
	assert.Equal(t, orderID, row.ExchangeOrderID)
	assert.Equal(t, "77", row.FillTradeID)
	assert.InDelta(t, fill.Quantity, row.FilledQuantity, 1e-9, "the receipt carries the ledger's fill quantity")
	assert.InDelta(t, fill.Commission, row.Fee, 1e-9)
	assert.Equal(t, fill.CommissionAsset, row.FeeCurrency)
	assert.Equal(t, store.IntentStageSent, row.Stage, "one observed fill does not prove the order finished")

	// The same trade replays without changing the receipt.
	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	again, err := st.ExecutionIntent().GetByAccountAction("acct-1", "act-lost-receipt")
	require.NoError(t, err)
	assert.InDelta(t, fill.Quantity, again.FilledQuantity, 1e-9)
	assert.InDelta(t, fill.Commission, again.Fee, 1e-9)
}
