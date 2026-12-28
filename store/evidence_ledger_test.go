package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func ledgerStore(t *testing.T) *Store {
	t.Helper()
	st, err := New(filepath.Join(t.TempDir(), "ledger.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func ledgerCursor(t *testing.T, st *Store, nowMs int64) FillSyncCursor {
	t.Helper()
	cursor, err := st.EvidenceLedger().BeginFillSync("ex-1", "acct-1", FillSyncStreamDefault, nowMs)
	require.NoError(t, err)
	return cursor
}

func rawFill(tradeID, orderID string, execNs int64, qty, price, fee float64, rawFee string, legs ...RawFillLeg) RawFill {
	sign := 1
	if strings.HasPrefix(rawFee, "-") {
		sign = -1
	}
	return RawFill{
		ExchangeID: "ex-1", ExchangeType: "gate", AccountKey: "acct-1", Symbol: "DOGEUSDT",
		ExchangeOrderID: orderID, ExchangeTradeID: tradeID, Side: "BUY",
		Price: price, RawPrice: "0.05", Quantity: qty, RawQuantity: "17",
		Fee: fee, RawFee: rawFee, FeeSign: sign, FeeAsset: "USDT",
		ExecTimeNs: execNs, CreateTimeRaw: "1700000000.123456", OrderType: "MARKET",
		OrderAction: "open_long", Legs: legs,
	}
}

func applyFillPage(t *testing.T, st *Store, cursor FillSyncCursor, limit int, trades ...RawFill) FillPageResult {
	t.Helper()
	result, err := st.EvidenceLedger().ApplyFillPage(FillPage{
		ExchangeID: "ex-1", AccountKey: "acct-1", Stream: FillSyncStreamDefault,
		Limit: limit, Trades: trades, Cursor: cursor,
	})
	require.NoError(t, err)
	return result
}

func storedFill(t *testing.T, st *Store, tradeID string) *TraderFill {
	t.Helper()
	fill, err := st.Order().GetFillByExchangeTradeID("ex-1", tradeID)
	require.NoError(t, err)
	return fill
}

// AC-01: orders dedupe by order id, fills by fill id; one order, many fills.
func TestLedgerDedupesOrdersAndFillsSeparately(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC().UnixMilli()
	cursor := ledgerCursor(t, st, now)
	applyFillPage(t, st, cursor, 10,
		rawFill("67", "967", now*int64(time.Millisecond), 17, 0.05, 0.001, "-0.001"),
		rawFill("68", "967", now*int64(time.Millisecond)+1, 17, 0.05, 0.001, "-0.001"),
	)

	var orders []TraderOrder
	require.NoError(t, st.GormDB().Find(&orders).Error)
	require.Len(t, orders, 1, "one real order, not one row per fill")
	assert.Equal(t, "967", orders[0].ExchangeOrderID)
	assert.InDelta(t, 34.0, orders[0].FilledQuantity, 1e-9, "order aggregates both fills")
	assert.InDelta(t, 0.002, orders[0].Commission, 1e-9)
	assert.Equal(t, "-0.002", orders[0].RawFee, "raw fee sum keeps sign and decimals")

	for _, tradeID := range []string{"67", "68"} {
		order, err := st.Order().GetOrderByExchangeID("ex-1", tradeID)
		require.NoError(t, err)
		assert.Nil(t, order, "a fill id must never become an order id: %s", tradeID)
	}
	var fills []TraderFill
	require.NoError(t, st.GormDB().Find(&fills).Error)
	assert.Len(t, fills, 2, "one row per fill id")
}

// AC-02: raw decimals, sign and highest time precision; no abs, no second
// truncation, no synthetic +1ms.
func TestLedgerKeepsRawDecimalsSignAndNanosecondTime(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC().UnixMilli()
	cursor := ledgerCursor(t, st, now)
	execNs := int64(1700000000123456000)
	applyFillPage(t, st, cursor, 10,
		rawFill("67", "967", execNs, 17, 0.05, 0.001, "-0.001"),
	)

	fill := storedFill(t, st, "67")
	require.NotNil(t, fill)
	assert.Equal(t, "-0.001", fill.RawFee, "raw fee keeps the exchange sign")
	assert.Equal(t, -1, fill.FeeSign)
	assert.InDelta(t, -0.001, fill.FeeSigned, 1e-12)
	assert.Equal(t, "0.05", fill.RawPrice)
	assert.Equal(t, "17", fill.RawQuantity)
	assert.Equal(t, execNs, fill.ExecTimeNs, "no second truncation")
	assert.Equal(t, "1700000000.123456", fill.CreateTimeRaw)

	// A reversal keeps one raw time; the leg index orders internally only.
	applyFillPage(t, st, ledgerCursor(t, st, now+1), 10,
		rawFill("68", "968", execNs, 5, 0.05, 0.10, "-0.10",
			RawFillLeg{Index: 0, Action: "close_long", Quantity: 2, RawQuantity: "2", Fee: 0.04, RawFee: "0.04"},
			RawFillLeg{Index: 1, Action: "open_short", Quantity: 3, RawQuantity: "3", Fee: 0.06, RawFee: "0.06"},
		),
	)
	legs, err := st.EvidenceLedger().ListFillLegs(storedFill(t, st, "68").ID)
	require.NoError(t, err)
	require.Len(t, legs, 2)
	assert.Equal(t, legs[0].CreatedAt, legs[1].CreatedAt, "no synthetic +1ms on the open leg")
	assert.Equal(t, execNs, storedFill(t, st, "68").ExecTimeNs)
}

// AC-03 and AC-16: one raw fill, two legs, same price and fee rate, 2+3 split
// into 0.04 and 0.06, quantity and fee conserved.
func TestLedgerReversalKeepsOneFillAndSplitsFee(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC().UnixMilli()
	cursor := ledgerCursor(t, st, now)
	applyFillPage(t, st, cursor, 10,
		rawFill("101", "9101", now*int64(time.Millisecond), 5, 0.05, 0.10, "-0.10",
			RawFillLeg{Index: 0, Action: "close_long", Quantity: 2, RawQuantity: "2", Fee: 0.04, RawFee: "0.04"},
			RawFillLeg{Index: 1, Action: "open_short", Quantity: 3, RawQuantity: "3", Fee: 0.06, RawFee: "0.06"},
		),
	)

	fill := storedFill(t, st, "101")
	require.NotNil(t, fill)
	assert.Equal(t, 2, fill.LegCount)
	assert.InDelta(t, 5.0, fill.Quantity, 1e-12)
	assert.InDelta(t, 0.10, fill.Commission, 1e-12)

	legs, err := st.EvidenceLedger().ListFillLegs(fill.ID)
	require.NoError(t, err)
	require.Len(t, legs, 2)
	assert.Equal(t, 0, legs[0].LegIndex)
	assert.Equal(t, 1, legs[1].LegIndex)
	assert.Equal(t, "close_long", legs[0].Action)
	assert.Equal(t, "open_short", legs[1].Action)
	assert.InDelta(t, 2.0, legs[0].Quantity, 1e-12)
	assert.InDelta(t, 3.0, legs[1].Quantity, 1e-12)
	assert.InDelta(t, 0.04, legs[0].Fee, 1e-12)
	assert.InDelta(t, 0.06, legs[1].Fee, 1e-12)
	assert.InDelta(t, 0.10, legs[0].Fee+legs[1].Fee, 1e-12, "fee conserved")
	assert.InDelta(t, 5.0, legs[0].Quantity+legs[1].Quantity, 1e-12, "quantity conserved")
}

// AC-04: continuous paging to a fixed upper bound; no 24h or 100-row cap.
func TestLedgerPagesToFixedUpperBound(t *testing.T) {
	st := ledgerStore(t)
	upper := time.Now().UTC().UnixMilli()
	cursor := ledgerCursor(t, st, upper)
	base := upper - 3*24*3600*1000 // older than 24h
	trades := []RawFill{
		rawFill("1", "901", base*int64(time.Millisecond), 1, 0.05, 0.001, "-0.001"),
		rawFill("2", "902", (base+1000)*int64(time.Millisecond), 1, 0.05, 0.001, "-0.001"),
		rawFill("3", "903", (base+2000)*int64(time.Millisecond), 1, 0.05, 0.001, "-0.001"),
		rawFill("4", "904", (base+3000)*int64(time.Millisecond), 1, 0.05, 0.001, "-0.001"),
		rawFill("5", "905", (base+4000)*int64(time.Millisecond), 1, 0.05, 0.001, "-0.001"),
	}
	result := applyFillPage(t, st, cursor, 2, trades[0], trades[1])
	assert.False(t, result.Done)
	assert.Equal(t, 2, result.Cursor.PageOffset)
	assert.Equal(t, upper, result.Cursor.UpperBoundMs, "later pages keep the same bound")

	result = applyFillPage(t, st, result.Cursor, 2, trades[2], trades[3])
	assert.False(t, result.Done)
	result = applyFillPage(t, st, result.Cursor, 2, trades[4])
	assert.True(t, result.Done)
	assert.Equal(t, FillSyncStatusOK, result.Cursor.Status)
	assert.Equal(t, upper, result.Cursor.CursorTimeMs)
	assert.Equal(t, 5, result.Cursor.PageOffset)
	assert.Equal(t, 3, result.Cursor.PagesRead)

	var fills []TraderFill
	require.NoError(t, st.GormDB().Find(&fills).Error)
	assert.Len(t, fills, 5, "a fill older than 24h on page 3 is not truncated")
}

// AC-05: same-time pages dedupe by stable external id; three pages with no new
// id are a stall.
func TestLedgerDedupesAcrossPagesAndDetectsStall(t *testing.T) {
	st := ledgerStore(t)
	upper := time.Now().UTC().UnixMilli()
	cursor := ledgerCursor(t, st, upper)
	page := []RawFill{
		rawFill("67", "967", upper*int64(time.Millisecond), 1, 0.05, 0.001, "-0.001"),
		rawFill("68", "968", upper*int64(time.Millisecond), 1, 0.05, 0.001, "-0.001"),
	}
	result := applyFillPage(t, st, cursor, 2, page...)
	assert.False(t, result.Done)
	for i := 0; i < 3; i++ {
		result = applyFillPage(t, st, result.Cursor, 2, page...)
	}
	assert.Equal(t, FillSyncStatusStalled, result.Cursor.Status)
	assert.True(t, result.Done)
	assert.Equal(t, int64(0), result.Cursor.CursorTimeMs, "a stall does not advance the continuous position")

	var fills []TraderFill
	require.NoError(t, st.GormDB().Find(&fills).Error)
	assert.Len(t, fills, 2, "repeated pages do not duplicate fills")
}

// AC-06: one page's facts, links, recalculation start and cursor commit in one
// transaction. A failure rolls back the whole page and a second connection sees
// none of it; the retry then becomes visible.
func TestLedgerPageTransactionRollsBackAndSecondConnectionReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "atomic.db")
	st, err := New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	second, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })

	countFills := func() int {
		var count int
		require.NoError(t, second.QueryRow(`SELECT COUNT(*) FROM trader_fills`).Scan(&count))
		return count
	}

	upper := time.Now().UTC().UnixMilli()
	cursor, err := st.EvidenceLedger().BeginFillSync("ex-1", "acct-1", FillSyncStreamDefault, upper)
	require.NoError(t, err)
	page := FillPage{
		ExchangeID: "ex-1", AccountKey: "acct-1", Stream: FillSyncStreamDefault,
		Limit: 10, Cursor: cursor,
		Trades: []RawFill{
			rawFill("67", "967", upper*int64(time.Millisecond), 1, 0.05, 0.001, "-0.001"),
			rawFill("68", "968", upper*int64(time.Millisecond), 1, 0.05, 0.001, "-0.001"),
		},
	}
	var secondView int
	page.Project = func(tx *gorm.DB, applied AppliedFill) error {
		if applied.Fill.ExchangeTradeID == "68" {
			secondView = countFills()
			return assert.AnError
		}
		return nil
	}
	_, err = st.EvidenceLedger().ApplyFillPage(page)
	require.Error(t, err)
	assert.Equal(t, 0, secondView, "the second connection must not see the uncommitted page")
	assert.Equal(t, 0, countFills(), "the failed page leaves no fill behind")
	var orders int
	require.NoError(t, second.QueryRow(`SELECT COUNT(*) FROM trader_orders`).Scan(&orders))
	assert.Zero(t, orders)
	after, err := st.EvidenceLedger().GetFillSyncCursor("ex-1", "acct-1", FillSyncStreamDefault)
	require.NoError(t, err)
	require.NotNil(t, after)
	assert.Equal(t, 0, after.PageOffset, "the cursor does not move for a rolled-back page")

	page.Project = nil
	result, err := st.EvidenceLedger().ApplyFillPage(page)
	require.NoError(t, err)
	assert.Equal(t, 2, result.NewFills)
	assert.Equal(t, 2, countFills(), "the committed page is visible from a second connection")
}

// AC-07: a conflicting replay never regresses the stored fact and keeps the
// conflict for a later recheck.
func TestLedgerConflictReplayKeepsTerminalFact(t *testing.T) {
	st := ledgerStore(t)
	upper := time.Now().UTC().UnixMilli()
	cursor := ledgerCursor(t, st, upper)
	applyFillPage(t, st, cursor, 10,
		rawFill("67", "967", upper*int64(time.Millisecond), 17, 0.05, 0.001, "-0.001"),
	)
	applyFillPage(t, st, ledgerCursor(t, st, upper+1), 10,
		rawFill("67", "967", upper*int64(time.Millisecond), 17, 0.05, 0.002, "-0.002"),
	)

	fill := storedFill(t, st, "67")
	require.NotNil(t, fill)
	assert.Equal(t, "-0.001", fill.RawFee, "the stored fact is not overwritten")
	var conflicts []FillConflict
	require.NoError(t, st.GormDB().Find(&conflicts).Error)
	require.Len(t, conflicts, 1)
	assert.Equal(t, "fee_changed", conflicts[0].Reason)
	assert.Equal(t, "67", conflicts[0].ExternalID)
}

// AC-08 and AC-09: funding flows are stored per flow id with account, currency,
// amount, sign, provable position, time and completeness. Same time and same
// amount with different ids are different entries; the cursor is continuous.
func TestFundingLedgerStoresPerFlowAndAdvancesContinuousCursor(t *testing.T) {
	st := ledgerStore(t)
	upper := time.Now().UTC().UnixMilli()
	cursor, err := st.EvidenceLedger().BeginFundingSync("ex-1", "acct-1", "USDT", FundingSyncStreamDefault, upper)
	require.NoError(t, err)
	entries := []RawFundingEntry{
		{ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", FlowID: "f1", Contract: "DOGE_USDT",
			RawAmount: "0.001", Amount: 0.001, Sign: 1, TimeNs: upper * int64(time.Millisecond), Text: "FUND"},
		{ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", FlowID: "f2", Contract: "DOGE_USDT",
			RawAmount: "0.001", Amount: 0.001, Sign: 1, TimeNs: upper * int64(time.Millisecond), Text: "FUND"},
	}
	result, err := st.EvidenceLedger().ApplyFundingPage(FundingPage{
		ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", Stream: FundingSyncStreamDefault,
		Limit: 2, Entries: entries, Complete: false, Cursor: cursor,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, result.NewEntries)
	assert.False(t, result.Done)

	result, err = st.EvidenceLedger().ApplyFundingPage(FundingPage{
		ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", Stream: FundingSyncStreamDefault,
		Limit: 2, Entries: entries[:1], Complete: true, Cursor: result.Cursor,
	})
	require.NoError(t, err)
	assert.True(t, result.Done)
	assert.Equal(t, upper, result.Cursor.CursorTimeMs)
	assert.Equal(t, FundingSyncStatusOK, result.Cursor.Status)

	stored, err := st.EvidenceLedger().ListFundingEntries("ex-1", "acct-1", 10)
	require.NoError(t, err)
	require.Len(t, stored, 2, "same time and amount are not the same flow")
	for _, entry := range stored {
		assert.Equal(t, "USDT", entry.Currency)
		assert.Equal(t, "acct-1", entry.AccountKey)
		assert.Equal(t, 1, entry.Sign)
		assert.True(t, entry.AmountKnown)
		assert.Equal(t, FundingCompletenessComplete, entry.Completeness)
		assert.NotEmpty(t, entry.FlowID)
	}
}

// AC-10: a lifecycle-only total is never allocated to a management period.
func TestFundingLifecycleTotalIsNeverAllocated(t *testing.T) {
	entries := []FundingEntry{
		{FlowID: "", Source: FundingSourceLifecycleTotal, Amount: 0.02, AmountKnown: true},
		{FlowID: "f1", Source: FundingSourceLedger, Amount: 0.01, AmountKnown: true, TimeMs: 1000},
	}
	result := AllocateFunding(entries, 500, 2000)
	assert.InDelta(t, 0.01, result.Amount, 1e-12, "only the flow-level entry is allocated")
	assert.Equal(t, 1, result.Count)
	assert.InDelta(t, 0.02, result.Unallocated, 1e-12, "the lifecycle total stays unallocated")
}

// AC-11: a window beyond the exchange retention marks the amount unknown, never
// a real zero.
func TestFundingBeyondRetentionIsUnknownNotZero(t *testing.T) {
	st := ledgerStore(t)
	upper := time.Now().UTC().UnixMilli()
	cursor, err := st.EvidenceLedger().BeginFundingSync("ex-1", "acct-1", "USDT", FundingSyncStreamDefault, upper)
	require.NoError(t, err)
	result, err := st.EvidenceLedger().ApplyFundingPage(FundingPage{
		ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", Stream: FundingSyncStreamDefault,
		Limit: 100, Entries: nil, Complete: false, GapReason: "window_before_retention",
		GapFromMs: 0, GapToMs: upper - 30*24*3600*1000, Cursor: cursor,
	})
	require.NoError(t, err)
	assert.True(t, result.Cursor.AmountUnknown)
	assert.Equal(t, FundingSyncStatusPartial, result.Cursor.Status)
	assert.Equal(t, "window_before_retention", result.Cursor.GapReason)
	entries, err := st.EvidenceLedger().ListFundingEntries("ex-1", "acct-1", 10)
	require.NoError(t, err)
	assert.Empty(t, entries, "an unknown amount is not written as a zero entry")
}

// AC-12: a late fact rebuilds the raw fact and emits a pending recalculation
// cursor with the earliest affected time. No contribution is computed here.
func TestLedgerLateFactEmitsRecalculationCursor(t *testing.T) {
	st := ledgerStore(t)
	upper := time.Now().UTC().UnixMilli()
	cursor := ledgerCursor(t, st, upper)
	cursor.CursorTimeMs = upper - 3600*1000
	lateNs := (upper - 7200*1000) * int64(time.Millisecond)
	result := applyFillPage(t, st, cursor, 10,
		rawFill("67", "967", lateNs, 17, 0.05, 0.001, "-0.001"),
	)
	require.NotNil(t, result.Recalc)
	assert.Equal(t, RecalcStatusPending, result.Recalc.Status)
	assert.Equal(t, RecalcReasonLateFill, result.Recalc.Reason)
	assert.Equal(t, lateNs/int64(time.Millisecond), result.Recalc.EarliestMs, "the earliest affected time, not arrival time")

	pending, err := st.EvidenceLedger().ListPendingRecalcCursors("ex-1", "acct-1", 10)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, lateNs/int64(time.Millisecond), pending[0].EarliestMs)
}

func TestLedgerLateFundingEmitsRecalculationCursor(t *testing.T) {
	st := ledgerStore(t)
	upper := time.Now().UTC().UnixMilli()
	cursor, err := st.EvidenceLedger().BeginFundingSync("ex-1", "acct-1", "USDT", FundingSyncStreamDefault, upper)
	require.NoError(t, err)
	cursor.CursorTimeMs = upper - 3600*1000
	lateNs := (upper - 7200*1000) * int64(time.Millisecond)
	result, err := st.EvidenceLedger().ApplyFundingPage(FundingPage{
		ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", Stream: FundingSyncStreamDefault,
		Limit: 10, Complete: true, Cursor: cursor,
		Entries: []RawFundingEntry{{
			ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", FlowID: "late-fee",
			Contract: "DOGE_USDT", RawAmount: "0.001", Amount: 0.001, Sign: 1, TimeNs: lateNs,
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, result.Recalc)
	assert.Equal(t, RecalcReasonLateFee, result.Recalc.Reason)
	assert.Equal(t, lateNs/int64(time.Millisecond), result.Recalc.EarliestMs, "the fee's real time, not arrival time")
}
