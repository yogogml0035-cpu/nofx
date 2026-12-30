package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ledgerIntent(t *testing.T, st *Store, accountKey, traderID, action, symbol, orderID string) *ExecutionIntent {
	t.Helper()
	intent, _, err := st.ExecutionIntent().Prepare(&ExecutionIntent{
		AccountKey: accountKey, ActionID: "act-" + accountKey + "-" + orderID, Cause: IntentCauseAutoDecision,
		UserID: "user-1", TraderID: traderID, Symbol: symbol, Side: "LONG", Action: action,
		AuthorizationMode: IntentAuthAutonomous, RequestedQuantity: 10, RiskBounded: true,
	})
	require.NoError(t, err)
	_, err = st.ExecutionIntent().CompareAndDispatch(intent.ID, 0, 0)
	require.NoError(t, err)
	require.NoError(t, st.ExecutionIntent().MarkSent(intent.ID, orderID))
	return intent
}

func TestLedgerScopesExternalIDsByExchange(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC().UnixMilli()
	for _, item := range []struct{ exchangeID, accountKey string }{
		{"ex-a", "acct-a"},
		{"ex-b", "acct-b"},
	} {
		cursor, err := st.EvidenceLedger().BeginFillSync(item.exchangeID, item.accountKey, FillSyncStreamDefault, now)
		require.NoError(t, err)
		trade := rawFill("67", "967", now*int64(time.Millisecond), 1, 0.05, 0.001, "-0.001")
		trade.ExchangeID = item.exchangeID
		trade.AccountKey = item.accountKey
		_, err = st.EvidenceLedger().ApplyFillPage(FillPage{
			ExchangeID: item.exchangeID, AccountKey: item.accountKey, Stream: FillSyncStreamDefault,
			Limit: 10, Trades: []RawFill{trade}, Cursor: cursor,
		})
		require.NoError(t, err)
	}
	var fills, orders int64
	require.NoError(t, st.GormDB().Model(&TraderFill{}).Count(&fills).Error)
	require.NoError(t, st.GormDB().Model(&TraderOrder{}).Count(&orders).Error)
	assert.Equal(t, int64(2), fills, "the same exchange trade id on another exchange is a different fact")
	assert.Equal(t, int64(2), orders, "the same exchange order id on another exchange is a different order")
}

func TestLedgerIncompleteFundingWindowIsNotMarkedComplete(t *testing.T) {
	st := ledgerStore(t)
	upper := time.Now().UTC().UnixMilli()
	cursor, err := st.EvidenceLedger().BeginFundingSync("ex-1", "acct-1", "USDT", FundingSyncStreamDefault, upper)
	require.NoError(t, err)
	result, err := st.EvidenceLedger().ApplyFundingPage(FundingPage{
		ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", Stream: FundingSyncStreamDefault,
		Limit: 100, Complete: false, GapReason: "window_before_retention",
		GapFromMs: 0, GapToMs: upper - 30*24*3600*1000, Cursor: cursor,
	})
	require.NoError(t, err)
	assert.True(t, result.Cursor.AmountUnknown)
	assert.NotEqual(t, FundingSyncStatusOK, result.Cursor.Status,
		"a funding window with a recorded coverage gap must not be marked complete")
}

func TestLedgerLateFillLinksContainingLifecycleAndMergesEarliestRecalc(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC().UnixMilli()
	oldPos := TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		Symbol: "DOGEUSDT", Side: "LONG", Status: PositionStatusClosed,
		EntryTime: now - 7200*1000, ExitTime: now - 3600*1000, EntryPrice: 0.05, ExitPrice: 0.06,
		EntryQuantity: 170, Quantity: 0, EntryOrderID: "7000",
	}
	require.NoError(t, st.GormDB().Create(&oldPos).Error)
	newerPos := TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		Symbol: "DOGEUSDT", Side: "LONG", Status: PositionStatusOpen,
		EntryTime: now - 1800*1000, EntryPrice: 0.07, EntryQuantity: 17, Quantity: 17,
		EntryOrderID: "7003",
	}
	require.NoError(t, st.GormDB().Create(&newerPos).Error)
	seedLedgerDecision(t, st, "trader-1", "close_long", "DOGEUSDT", 7001)
	seedLedgerDecision(t, st, "trader-1", "close_long", "DOGEUSDT", 7002)

	cursor := ledgerCursor(t, st, now)
	cursor.CursorTimeMs = now - 1000
	first := rawFill("late-close-1", "7001", (now-4000*1000)*int64(time.Millisecond), 17, 0.06, 0.001, "-0.001")
	first.OrderAction = "close_long"
	first.Side = "SELL"
	result := applyFillPage(t, st, cursor, 10, first)
	fill := storedFill(t, st, "late-close-1")
	require.NotNil(t, fill)
	assert.Equal(t, oldPos.ID, fill.PositionID,
		"a late fill links the closed lifecycle whose time range contains it, not the newer open position")
	require.NotNil(t, result.Recalc)
	assert.Equal(t, now-4000*1000, result.Recalc.EarliestMs)

	nextCursor, err := st.EvidenceLedger().BeginFillSync("ex-1", "acct-1", FillSyncStreamDefault, now+1)
	require.NoError(t, err)
	second := rawFill("late-close-2", "7002", (now-5000*1000)*int64(time.Millisecond), 17, 0.06, 0.001, "-0.001")
	second.OrderAction = "close_long"
	second.Side = "SELL"
	applyFillPage(t, st, nextCursor, 10, second)

	pending, err := st.EvidenceLedger().ListPendingRecalcCursors("ex-1", "acct-1", 10)
	require.NoError(t, err)
	require.Len(t, pending, 1, "late facts in one scope coalesce to the earliest affected time")
	assert.Equal(t, now-5000*1000, pending[0].EarliestMs)
}

func TestLedgerReplayRepairsLateLinkAndEmitsRecalc(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC().UnixMilli()
	firstCursor := ledgerCursor(t, st, now)
	trade := rawFill("late-replay", "7001", (now-3000)*int64(time.Millisecond), 17, 0.06, 0.001, "-0.001")
	trade.OrderAction = "close_long"
	trade.Side = "SELL"
	applyFillPage(t, st, firstCursor, 10, trade)
	before := storedFill(t, st, "late-replay")
	require.NotNil(t, before)
	assert.Empty(t, before.TraderID)
	assert.Zero(t, before.PositionID)

	position := TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		Symbol: "DOGEUSDT", Side: "LONG", Status: PositionStatusClosed,
		EntryTime: now - 4000, ExitTime: now - 2000, EntryPrice: 0.05, ExitPrice: 0.06,
		EntryQuantity: 17, Quantity: 0,
	}
	require.NoError(t, st.GormDB().Create(&position).Error)
	seedLedgerDecision(t, st, "trader-1", "close_long", "DOGEUSDT", 7001)

	nextCursor, err := st.EvidenceLedger().BeginFillSync("ex-1", "acct-1", FillSyncStreamDefault, now+1)
	require.NoError(t, err)
	result := applyFillPage(t, st, nextCursor, 10, trade)
	after := storedFill(t, st, "late-replay")
	require.NotNil(t, after)
	assert.Equal(t, "trader-1", after.TraderID)
	assert.Equal(t, position.ID, after.PositionID)
	assert.Contains(t, after.OperationID, "decision:")
	require.NotNil(t, result.Recalc)
	assert.Equal(t, now-3000, result.Recalc.EarliestMs)
}

func TestLedgerOwnerAndOperationAreScopedByAccount(t *testing.T) {
	st := ledgerStore(t)
	first := ledgerIntent(t, st, "acct-b", "trader-b", "open_long", "DOGEUSDT", "967")
	second := ledgerIntent(t, st, "acct-a", "trader-a", "open_long", "DOGEUSDT", "967")
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.GormDB().Model(&ExecutionIntent{}).Where("id = ?", first.ID).Update("created_at", now-1000).Error)
	require.NoError(t, st.GormDB().Model(&ExecutionIntent{}).Where("id = ?", second.ID).Update("created_at", now).Error)

	cursor := ledgerCursor(t, st, now)
	trade := rawFill("67", "967", now*int64(time.Millisecond), 17, 0.05, 0.001, "-0.001")
	trade.AccountKey = "acct-b"
	applyFillPage(t, st, cursor, 10, trade)

	fill := storedFill(t, st, "67")
	require.NotNil(t, fill)
	assert.Equal(t, "trader-b", fill.TraderID, "the matching account intent owns the order")
	assert.Equal(t, first.ID, fill.OperationID)
	order, err := st.Order().GetOrderByExchangeID("ex-1", "967")
	require.NoError(t, err)
	require.NotNil(t, order)
	assert.Equal(t, first.ID, order.OperationID)
	assert.Equal(t, "acct-b", order.AccountKey)
}

func TestLedgerDecisionOwnerMatchesOrderShape(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC().UnixMilli()
	seedLedgerDecision(t, st, "trader-correct", "open_long", "DOGEUSDT", 967)
	seedLedgerDecision(t, st, "trader-wrong", "open_short", "DOGEUSDT", 967)
	applyFillPage(t, st, ledgerCursor(t, st, now), 10,
		rawFill("67", "967", now*int64(time.Millisecond), 17, 0.05, 0.001, "-0.001"))

	fill := storedFill(t, st, "67")
	require.NotNil(t, fill)
	assert.Equal(t, "trader-correct", fill.TraderID, "a same-id decision for another action is not ownership")
	assert.Contains(t, fill.OperationID, "decision:")
}

func TestFundingEntryLinksProvenPositionAndCarriesOperationID(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC().UnixMilli()
	for _, item := range []struct {
		exchangeID, accountKey, positionID, orderID, operationID, traderID string
	}{
		{"ex-1", "acct-1", "pos-1", "entry-1", "op-1", "trader-1"},
		{"ex-2", "acct-2", "pos-2", "entry-2", "op-2", "trader-2"},
	} {
		require.NoError(t, st.GormDB().Create(&TraderPosition{
			TraderID: item.traderID, ExchangeID: item.exchangeID, ExchangeType: "gate",
			ExchangePositionID: item.positionID, Symbol: "DOGEUSDT", Side: "LONG",
			EntryTime: now - 3600*1000, EntryPrice: 0.05, EntryQuantity: 10, Quantity: 10,
			EntryOrderID: item.orderID, Status: PositionStatusOpen,
		}).Error)
		require.NoError(t, st.GormDB().Create(&TraderOrder{
			TraderID: item.traderID, ExchangeID: item.exchangeID, ExchangeType: "gate",
			ExchangeOrderID: item.orderID, Symbol: "DOGEUSDT", Side: "BUY", Type: "MARKET",
			Status: "FILLED", AccountKey: item.accountKey, OperationID: item.operationID, CreatedAt: now,
		}).Error)
	}
	cursor, err := st.EvidenceLedger().BeginFundingSync("ex-1", "acct-1", "USDT", FundingSyncStreamDefault, now)
	require.NoError(t, err)
	_, err = st.EvidenceLedger().ApplyFundingPage(FundingPage{
		ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", Stream: FundingSyncStreamDefault,
		Limit: 10, Complete: true, Cursor: cursor,
		Entries: []RawFundingEntry{{
			ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", FlowID: "f1",
			Contract: "DOGE_USDT", RawAmount: "-0.001", Amount: -0.001, Sign: -1,
			TimeNs: now * int64(time.Millisecond),
		}},
	})
	require.NoError(t, err)
	entries, err := st.EvidenceLedger().ListFundingEntries("ex-1", "acct-1", 10)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	var positionID int64
	require.NoError(t, st.GormDB().Model(&TraderPosition{}).Where("exchange_position_id = ?", "pos-1").Pluck("id", &positionID).Error)
	assert.Equal(t, positionID, entries[0].PositionID, "funding links only the provable account position")
	assert.Equal(t, "op-1", entries[0].OperationID)
}

func TestCrossCheckEvidenceScopesByAccountAndReportsAllKinds(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC().UnixMilli()
	for _, ex := range []Exchange{
		{ID: "ex-1", UserID: "user-1", Name: "one", Type: "cex", AccountKey: "acct-1"},
		{ID: "ex-2", UserID: "user-1", Name: "two", Type: "cex", AccountKey: "acct-2"},
	} {
		require.NoError(t, st.GormDB().Create(&ex).Error)
	}
	require.NoError(t, st.GormDB().Create(&TraderOrder{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		ExchangeOrderID: "67", Symbol: "DOGEUSDT", Side: "BUY", Type: "MARKET",
		Status: "FILLED", AccountKey: "acct-1", CreatedAt: now,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderFill{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		ExchangeOrderID: "967", ExchangeTradeID: "67", Symbol: "DOGEUSDT", Side: "BUY",
		Price: 0.05, Quantity: 1, QuoteQuantity: 0.05, Commission: 0.001,
		CommissionAsset: "USDT", AccountKey: "acct-1", CreatedAt: now,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderFill{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate", OrderID: 999999,
		ExchangeOrderID: "968", ExchangeTradeID: "68", Symbol: "DOGEUSDT", Side: "BUY",
		Price: 0.05, Quantity: 1, QuoteQuantity: 0.05, Commission: 0.001,
		CommissionAsset: "USDT", AccountKey: "acct-1", CreatedAt: now,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderFill{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		ExchangeOrderID: "fee-order", ExchangeTradeID: "fee-fill", Symbol: "ETHUSDT", Side: "BUY",
		Price: 1, Quantity: 1, QuoteQuantity: 1, Commission: 0.001,
		CommissionAsset: "USDT", AccountKey: "acct-1", CreatedAt: now - 3600*1000,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderOrder{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		ExchangeOrderID: "fee-entry", Symbol: "ETHUSDT", Side: "BUY", Type: "MARKET",
		Status: "FILLED", AccountKey: "acct-1", CreatedAt: now - 2*3600*1000,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderFill{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		ExchangeOrderID: "fee-entry", ExchangeTradeID: "fee-entry-fill", Symbol: "ETHUSDT", Side: "BUY",
		Price: 1, Quantity: 1, QuoteQuantity: 1, Commission: 0,
		CommissionAsset: "USDT", AccountKey: "acct-1", CreatedAt: now - 2*3600*1000,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate", ExchangePositionID: "fee-pos",
		Symbol: "ETHUSDT", Side: "LONG", Status: PositionStatusClosed,
		EntryTime: now - 2*3600*1000, ExitTime: now, EntryPrice: 1, ExitPrice: 1, Quantity: 0,
		Fee: 0.009, FeeSource: "fills",
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate", ExchangePositionID: "handover-pos",
		Symbol: "BTCUSDT", Side: "LONG", Status: PositionStatusOpen,
		EntryTime: now - 3*3600*1000, EntryPrice: 1, Quantity: 1, RunID: "run-1", SourceNote: "note",
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate", ExchangePositionID: "trigger-pos",
		Symbol: "SOLUSDT", Side: "LONG", Status: PositionStatusClosed,
		EntryTime: now - 4*3600*1000, ExitTime: now - 3*3600*1000, EntryPrice: 1, ExitPrice: 1,
		Quantity: 0, StopOrderID: "stop-1", ExitOrderID: "exit-missing",
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderFill{
		TraderID: "trader-2", ExchangeID: "ex-2", ExchangeType: "gate", OrderID: 999999,
		ExchangeOrderID: "968", ExchangeTradeID: "68", Symbol: "DOGEUSDT", Side: "BUY",
		Price: 0.05, Quantity: 1, QuoteQuantity: 0.05, Commission: 0.001,
		CommissionAsset: "USDT", AccountKey: "acct-2", CreatedAt: now,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderPosition{
		TraderID: "trader-2", ExchangeID: "ex-2", ExchangeType: "gate", ExchangePositionID: "other-pos",
		Symbol: "ADAUSDT", Side: "LONG", Status: PositionStatusOpen,
		EntryTime: now, EntryPrice: 1, Quantity: 1, RunID: "run-2",
	}).Error)

	report, err := st.EvidenceLedger().CrossCheckEvidence("", "acct-1")
	require.NoError(t, err)
	assert.Equal(t, 1, report.OrdersKeyedAsFills)
	assert.Equal(t, 1, report.BrokenFillLinks)
	assert.Equal(t, 1, report.FeeMismatches)
	assert.Positive(t, report.UnprovenFees)
	assert.Equal(t, 2, report.UnprovenHandovers)
	assert.Equal(t, 1, report.TriggerGaps)
	for _, item := range report.Items {
		assert.NotEqual(t, "trader-2", item.TraderID, "another account's rows are not in this report")
	}
}

func TestEvidenceQueryResolvesStoredAccountAndDoesNotLeakAnotherAccount(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.GormDB().Create(&Exchange{
		ID: "ex-1", UserID: "user-1", Name: "one", Type: "cex", AccountKey: "acct-1",
	}).Error)
	require.NoError(t, st.GormDB().Create(&Trader{
		ID: "trader-1", UserID: "user-1", Name: "trader", AIModelID: "model-1",
		ExchangeID: "ex-1", StrategyID: "strategy-1", InitialBalance: 100,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderOrder{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeOrderID: "967",
		Symbol: "DOGEUSDT", Side: "BUY", Type: "MARKET", Status: "FILLED",
		AccountKey: "acct-1", CreatedAt: now,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderFill{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeOrderID: "967",
		ExchangeTradeID: "67", Symbol: "DOGEUSDT", Side: "BUY",
		Price: 0.05, Quantity: 1, QuoteQuantity: 0.05, Commission: 0.001,
		CommissionAsset: "USDT", AccountKey: "acct-1", CreatedAt: now, ExecTimeNs: now * int64(time.Millisecond),
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", Symbol: "DOGEUSDT", Side: "LONG",
		Status: PositionStatusClosed, EntryTime: now - 1000, ExitTime: now,
		EntryPrice: 0.05, ExitPrice: 0.06, Quantity: 0, EntryQuantity: 1,
		StopOrderID: "700001", StopOrderSource: "exchange_trigger", ExitOrderID: "967",
	}).Error)
	for _, entry := range []FundingEntry{
		{ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", FlowID: "f1",
			Contract: "DOGE_USDT", RawAmount: "0.001", Amount: 0.001, Sign: 1, TimeMs: now, TimeNs: now * int64(time.Millisecond),
			AmountKnown: true, Completeness: FundingCompletenessComplete, Source: FundingSourceLedger},
		{ExchangeID: "ex-2", AccountKey: "acct-2", Currency: "USDT", FlowID: "f2",
			Contract: "DOGE_USDT", RawAmount: "9.000", Amount: 9, Sign: 1, TimeMs: now, TimeNs: now * int64(time.Millisecond),
			AmountKnown: true, Completeness: FundingCompletenessComplete, Source: FundingSourceLedger},
	} {
		require.NoError(t, st.GormDB().Create(&entry).Error)
	}

	result, err := st.EvidenceLedger().EvidenceQueryForTrader("trader-1", EvidenceQuery{
		Symbol: "DOGE_USDT", FromMs: now - 1000, ToMs: now + 1000, Limit: 100,
	})
	require.NoError(t, err)
	require.Len(t, result.Orders, 1)
	require.Len(t, result.Fills, 1)
	require.Len(t, result.Funding, 1)
	assert.Equal(t, "acct-1", result.Funding[0].AccountKey)
	require.Len(t, result.Triggers, 1)

	exclusive, err := st.EvidenceLedger().EvidenceQueryForTrader("trader-1", EvidenceQuery{
		ToMs: now, Limit: 100,
	})
	require.NoError(t, err)
	assert.Empty(t, exclusive.Orders, "the query range is half-open at the upper bound")
	assert.Empty(t, exclusive.Fills)
	assert.Empty(t, exclusive.Funding)

	direct, err := st.EvidenceLedger().QueryEvidence(EvidenceQuery{TraderID: "trader-1", Limit: 100})
	require.NoError(t, err)
	for _, entry := range direct.Funding {
		assert.Equal(t, "acct-1", entry.AccountKey, "a trader-only query must not leak another account's funding")
	}
}
