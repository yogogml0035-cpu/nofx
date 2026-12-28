package gate

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func setFundingLedgerPageSize(t *testing.T, size int) {
	t.Helper()
	previous := fundingLedgerPageSize
	fundingLedgerPageSize = size
	t.Cleanup(func() { fundingLedgerPageSize = previous })
}

func seedRecentFundingCursor(t *testing.T, st *store.Store, nowMs int64) {
	t.Helper()
	cursor, err := st.EvidenceLedger().BeginFundingSync("exchange-1", "acct-1", "USDT", store.FundingSyncStreamDefault, nowMs)
	require.NoError(t, err)
	cursor.CursorTimeMs = nowMs - 3600*1000
	require.NoError(t, st.GormDB().Save(cursor).Error)
}

// AC-08 and AC-09: same time and same amount with different flow ids are two
// entries; the continuous cursor reaches the fixed bound.
func TestSyncFundingLedgerStoresSameTimeSameAmountAsDistinctFlows(t *testing.T) {
	setFundingLedgerPageSize(t, 2)
	now := time.Now().UTC().UnixMilli()
	first := fundingEntry("DOGE_USDT", now/1000-10, "0.001")
	first["id"] = "f1"
	second := fundingEntry("DOGE_USDT", now/1000-10, "0.001")
	second["id"] = "f2"
	mock := newGateMock()
	mock.accountBook = []map[string]interface{}{first, second}
	gt := newLocalGateTrader(t, mock.handler)
	st := newFundingStore(t)

	require.NoError(t, gt.SyncFundingLedger(st, "exchange-1", "acct-1"))
	entries, err := st.EvidenceLedger().ListFundingEntries("exchange-1", "acct-1", 10)
	require.NoError(t, err)
	require.Len(t, entries, 2, "same time and amount are not the same flow")
	for _, entry := range entries {
		assert.Equal(t, "acct-1", entry.AccountKey)
		assert.Equal(t, "USDT", entry.Currency)
		assert.NotEmpty(t, entry.FlowID)
		assert.Equal(t, "0.001", entry.RawAmount)
		assert.Equal(t, 1, entry.Sign)
		assert.True(t, entry.AmountKnown)
		assert.Equal(t, store.FundingCompletenessComplete, entry.Completeness)
	}
	cursor, err := st.EvidenceLedger().GetFundingSyncCursor("exchange-1", "acct-1", "USDT", store.FundingSyncStreamDefault)
	require.NoError(t, err)
	require.NotNil(t, cursor)
	assert.Equal(t, store.FundingSyncStatusPartial, cursor.Status)
	assert.True(t, cursor.AmountUnknown, "a first sync from history start keeps the beyond-retention portion unknown")
	assert.Greater(t, cursor.CursorTimeMs, int64(0))
}

// AC-09: paging continues to the fixed bound; each page's flows and cursor are
// committed.
func TestSyncFundingLedgerPagesToFixedBound(t *testing.T) {
	setFundingLedgerPageSize(t, 2)
	now := time.Now().UTC().UnixMilli()
	mock := newGateMock()
	for i := 0; i < 3; i++ {
		entry := fundingEntry("DOGE_USDT", now/1000-3+int64(i), "0.001")
		entry["id"] = "flow-" + string(rune('a'+i))
		mock.accountBook = append(mock.accountBook, entry)
	}
	gt := newLocalGateTrader(t, mock.handler)
	st := newFundingStore(t)
	seedRecentFundingCursor(t, st, now)

	require.NoError(t, gt.SyncFundingLedger(st, "exchange-1", "acct-1"))
	entries, err := st.EvidenceLedger().ListFundingEntries("exchange-1", "acct-1", 10)
	require.NoError(t, err)
	assert.Len(t, entries, 3)
	cursor, err := st.EvidenceLedger().GetFundingSyncCursor("exchange-1", "acct-1", "USDT", store.FundingSyncStreamDefault)
	require.NoError(t, err)
	require.NotNil(t, cursor)
	assert.Equal(t, 2, cursor.PagesRead)
	assert.Equal(t, 3, cursor.PageOffset)
	assert.Equal(t, store.FundingSyncStatusOK, cursor.Status)
}

// AC-09: three pages with no new flow id are a stall; the cursor does not move.
func TestSyncFundingLedgerDetectsStall(t *testing.T) {
	setFundingLedgerPageSize(t, 2)
	now := time.Now().UTC().UnixMilli()
	first := fundingEntry("DOGE_USDT", now/1000, "0.001")
	first["id"] = "f1"
	second := fundingEntry("DOGE_USDT", now/1000, "0.001")
	second["id"] = "f2"
	page := []map[string]interface{}{first, second}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v4/futures/usdt/account_book" {
			writeJSON(w, page)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	gt := NewGateTrader("test_key", "test_secret")
	gt.client.GetConfig().BasePath = server.URL + "/api/v4"
	st := newFundingStore(t)
	seedRecentFundingCursor(t, st, now)

	require.NoError(t, gt.SyncFundingLedger(st, "exchange-1", "acct-1"))
	cursor, err := st.EvidenceLedger().GetFundingSyncCursor("exchange-1", "acct-1", "USDT", store.FundingSyncStreamDefault)
	require.NoError(t, err)
	require.NotNil(t, cursor)
	assert.Equal(t, store.FundingSyncStatusStalled, cursor.Status)
	assert.Less(t, cursor.CursorTimeMs, cursor.UpperBoundMs, "a stall does not advance the continuous position")
	assert.LessOrEqual(t, cursor.PagesRead, 4, "three no-new pages stop the sync")
	entries, err := st.EvidenceLedger().ListFundingEntries("exchange-1", "acct-1", 10)
	require.NoError(t, err)
	assert.Len(t, entries, 2, "a repeated page does not duplicate flows")
}

// AC-11: a first sync from the beginning of history marks the portion beyond
// the exchange retention as unknown, never as a real zero.
func TestSyncFundingLedgerMarksBeyondRetentionUnknown(t *testing.T) {
	setFundingLedgerPageSize(t, 100)
	mock := newGateMock() // empty account book
	gt := newLocalGateTrader(t, mock.handler)
	st := newFundingStore(t)

	require.NoError(t, gt.SyncFundingLedger(st, "exchange-1", "acct-1"))
	cursor, err := st.EvidenceLedger().GetFundingSyncCursor("exchange-1", "acct-1", "USDT", store.FundingSyncStreamDefault)
	require.NoError(t, err)
	require.NotNil(t, cursor)
	assert.True(t, cursor.AmountUnknown, "the portion beyond retention is unknown, not zero")
	assert.Equal(t, store.FundingSyncStatusPartial, cursor.Status, "a truncated history window is partial, not complete")
	assert.Equal(t, "window_before_retention", cursor.GapReason)
	entries, err := st.EvidenceLedger().ListFundingEntries("exchange-1", "acct-1", 10)
	require.NoError(t, err)
	assert.Empty(t, entries, "no zero entry is written for an unknown amount")
}
