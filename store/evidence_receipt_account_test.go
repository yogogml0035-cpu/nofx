package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLedgerDecisionOwnershipIsScopedToFillAccount(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC()
	require.NoError(t, st.GormDB().Create(&Exchange{
		ID: "ex-account-a", UserID: "user-a", Name: "account-a", Type: "cex",
		ExchangeType: "gate", AccountKey: "acct-account-a",
	}).Error)
	require.NoError(t, st.GormDB().Create(&Exchange{
		ID: "ex-account-b", UserID: "user-b", Name: "account-b", Type: "cex",
		ExchangeType: "gate", AccountKey: "acct-account-b",
	}).Error)
	require.NoError(t, st.GormDB().Create(&Trader{
		ID: "trader-a", UserID: "user-a", Name: "trader-a", AIModelID: "model-a",
		ExchangeID: "ex-account-a", StrategyID: "strategy-a", InitialBalance: 100,
	}).Error)
	require.NoError(t, st.GormDB().Create(&Trader{
		ID: "trader-b", UserID: "user-b", Name: "trader-b", AIModelID: "model-b",
		ExchangeID: "ex-account-b", StrategyID: "strategy-b", InitialBalance: 100,
	}).Error)
	for _, record := range []DecisionRecord{
		{
			TraderID: "trader-b", CycleNumber: 1, Timestamp: now, Success: true,
			Decisions: []DecisionAction{{
				Action: "open_long", Symbol: "DOGEUSDT", OrderIDString: "shared-4242",
				Success: true, Timestamp: now,
			}},
		},
		{
			TraderID: "trader-a", CycleNumber: 1, Timestamp: now, Success: true,
			Decisions: []DecisionAction{{
				Action: "open_long", Symbol: "DOGEUSDT", OrderIDString: "shared-4242",
				Success: true, Timestamp: now,
			}},
		},
	} {
		require.NoError(t, st.Decision().LogDecision(&record))
	}

	trade := rawFill("trade-account-b", "shared-4242", time.Now().UnixNano(), 1, 0.05, 0.001, "-0.001")
	trade.ExchangeID, trade.AccountKey = "ex-account-b", "acct-account-b"
	cursor, err := st.EvidenceLedger().BeginFillSync("ex-account-b", "acct-account-b", FillSyncStreamDefault, time.Now().UnixMilli())
	require.NoError(t, err)
	_, err = st.EvidenceLedger().ApplyFillPage(FillPage{
		ExchangeID: "ex-account-b", AccountKey: "acct-account-b", Stream: FillSyncStreamDefault,
		Limit: 10, Final: true, Cursor: cursor, Trades: []RawFill{trade},
	})
	require.NoError(t, err)

	fill, err := st.Order().GetFillByExchangeTradeID("ex-account-b", "trade-account-b")
	require.NoError(t, err)
	require.NotNil(t, fill)
	require.Equal(t, "trader-b", fill.TraderID,
		"account-b's fill must not use account-a's decision with the same external order id")
}

func TestLedgerLegacyIntentReceiptReplayDoesNotAccumulate(t *testing.T) {
	t.Run("fresh legacy receipt", func(t *testing.T) {
		st := ledgerStore(t)
		intent, _, err := st.ExecutionIntent().Prepare(&ExecutionIntent{
			AccountKey: "acct-legacy", ActionID: "action-legacy", Cause: IntentCauseAutoDecision,
			UserID: "user-legacy", TraderID: "trader-legacy", Symbol: "DOGEUSDT", Side: "LONG",
			Action: "open_long", AuthorizationMode: IntentAuthAutonomous,
			RequestedQuantity: 340, RiskBounded: true,
		})
		require.NoError(t, err)
		_, err = st.ExecutionIntent().CompareAndDispatch(intent.ID, 0, 0)
		require.NoError(t, err)
		require.NoError(t, st.ExecutionIntent().MarkSent(intent.ID, "legacy-order"))
		require.NoError(t, st.GormDB().Model(&ExecutionIntent{}).Where("id = ?", intent.ID).Updates(map[string]interface{}{
			"stage":              IntentStageSent,
			"exchange_order_id":  "legacy-order",
			"fill_trade_id":      "legacy-trade",
			"filled_quantity":    170.0,
			"fill_price":         0.05,
			"fee":                0.001,
			"fee_currency":       "USDT",
			"receipt_reconciled": true,
		}).Error)
		legacyFills, err := st.ExecutionIntent().ListIntentFills(intent.ID)
		require.NoError(t, err)
		require.Empty(t, legacyFills, "ticket 15 stored the receipt on the intent, not in the new per-fill table")

		applied, err := st.ExecutionIntent().ReconcileFillOnce(
			intent.ID, "legacy-order", "legacy-trade", 170, 0.05, 0.001, "USDT", true)
		require.NoError(t, err)
		assert.False(t, applied, "a pre-ticket-19 receipt already recorded this trade id")
		reloaded, err := st.ExecutionIntent().Get(intent.ID)
		require.NoError(t, err)
		assert.InDelta(t, 170, reloaded.FilledQuantity, 1e-12)
		assert.InDelta(t, 0.001, reloaded.Fee, 1e-12)
		newFills, err := st.ExecutionIntent().ListIntentFills(intent.ID)
		require.NoError(t, err)
		assert.Empty(t, newFills)
	})

	t.Run("legacy receipt with one new-table fill", func(t *testing.T) {
		st := ledgerStore(t)
		intent, _, err := st.ExecutionIntent().Prepare(&ExecutionIntent{
			AccountKey: "acct-legacy-mixed", ActionID: "action-legacy-mixed", Cause: IntentCauseAutoDecision,
			UserID: "user-legacy", TraderID: "trader-legacy", Symbol: "DOGEUSDT", Side: "LONG",
			Action: "open_long", AuthorizationMode: IntentAuthAutonomous,
			RequestedQuantity: 340, RiskBounded: true,
		})
		require.NoError(t, err)
		_, err = st.ExecutionIntent().CompareAndDispatch(intent.ID, 0, 0)
		require.NoError(t, err)
		require.NoError(t, st.ExecutionIntent().MarkSent(intent.ID, "legacy-order"))
		require.NoError(t, st.GormDB().Model(&ExecutionIntent{}).Where("id = ?", intent.ID).Updates(map[string]interface{}{
			"stage":              IntentStageSent,
			"exchange_order_id":  "legacy-order",
			"fill_trade_id":      "newer-trade",
			"filled_quantity":    180.0,
			"fill_price":         0.05,
			"fee":                0.0011,
			"fee_currency":       "USDT",
			"receipt_reconciled": true,
		}).Error)
		require.NoError(t, st.GormDB().Create(&ExecutionIntentFill{
			IntentID: intent.ID, TradeID: "newer-trade", OrderID: "legacy-order",
			Quantity: 10, Price: 0.05, Fee: 0.0001, Currency: "USDT",
			Partial: true, CreatedAt: time.Now().UTC().UnixMilli(),
		}).Error)

		applied, err := st.ExecutionIntent().ReconcileFillOnce(
			intent.ID, "legacy-order", "legacy-trade", 170, 0.05, 0.001, "USDT", true)
		require.NoError(t, err)
		assert.False(t, applied, "a legacy receipt cannot be replayed after a newer per-fill row exists")
		reloaded, err := st.ExecutionIntent().Get(intent.ID)
		require.NoError(t, err)
		assert.InDelta(t, 180, reloaded.FilledQuantity, 1e-12)
		assert.InDelta(t, 0.0011, reloaded.Fee, 1e-12)
		fills, err := st.ExecutionIntent().ListIntentFills(intent.ID)
		require.NoError(t, err)
		require.Len(t, fills, 1)
	})
}
