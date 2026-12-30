package gate

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

// pagingHarness records the real my_trades_timerange query so a test can prove
// the sync passed from/to/offset/limit instead of silently reading one page.
func pagingHarness(t *testing.T, trades *[]map[string]interface{}) (*GateTrader, *store.Store, *[]string) {
	t.Helper()
	mock := newGateMock()
	requests := make([]string, 0, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v4/futures/usdt/my_trades_timerange" {
			requests = append(requests, r.URL.Query().Encode())
			writeJSON(w, pageMyTrades(r, *trades))
			return
		}
		mock.handler(w, r)
	}))
	t.Cleanup(server.Close)
	gt := NewGateTrader("test_key", "test_secret")
	gt.client.GetConfig().BasePath = server.URL + "/api/v4"
	st, err := store.New(t.TempDir() + "/paging.db")
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	seedSyncExchange(t, st, server.URL, "exchange-1")
	return gt, st, &requests
}

// AC-13 / E1: the order owner comes from the decision evidence, not from which
// trader syncs first.
func TestSyncOwnershipIsIndependentOfSyncOrder(t *testing.T) {
	for _, seq := range [][]string{{"long", "short"}, {"short", "long"}} {
		t.Run(seq[0]+"-first", func(t *testing.T) {
			trades := []map[string]interface{}{myTrade(67, "DOGE_USDT", "t-nofx-ai", "17", "0")}
			gt, st, _ := syncHarnessWithTrades(t, &trades)
			seedOrderDecision(t, st, "short", "open_long", "DOGEUSDT", 967)

			for _, traderID := range seq {
				require.NoError(t, gt.SyncOrdersFromGate(traderID, "exchange-1", "gate", st))
			}
			fill, err := st.Order().GetFillByExchangeTradeID("exchange-1", "67")
			require.NoError(t, err)
			require.NotNil(t, fill)
			assert.Equal(t, "short", fill.TraderID, "sync order %v must not change the owner", seq)
			assert.Equal(t, 1, openPositionCount(t, st, "short", "DOGEUSDT", "LONG"))
			assert.Equal(t, 0, openPositionCount(t, st, "long", "DOGEUSDT", "LONG"))
			shortOrders, err := st.Order().GetTraderOrders("short", 10)
			require.NoError(t, err)
			assert.Len(t, shortOrders, 1)
			longOrders, err := st.Order().GetTraderOrders("long", 10)
			require.NoError(t, err)
			assert.Empty(t, longOrders)
		})
	}
}

// AC-03 and AC-16: a 2+3 reversal keeps one raw fill and splits 0.10 into
// 0.04 and 0.06 at the same price and fee rate.
func TestSyncReversalSplitsFeeTwoPlusThree(t *testing.T) {
	trade := myTrade(101, "DOGE_USDT", "t-nofx-ai", "-5", "-2")
	trade["fee"] = "-0.10"
	trade["price"] = "100"
	trades := []map[string]interface{}{trade}
	gt, st, _ := syncHarnessWithTrades(t, &trades)
	seedOrderDecision(t, st, "trader-1", "close_long", "DOGEUSDT", 9101)

	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	fill, err := st.Order().GetFillByExchangeTradeID("exchange-1", "101")
	require.NoError(t, err)
	require.NotNil(t, fill)
	assert.Equal(t, "DOGEUSDT", fill.Symbol, "stored evidence uses the canonical contract key")
	assert.Equal(t, 2, fill.LegCount)
	assert.InDelta(t, 0.10, fill.Commission, 1e-12, "one raw fee")
	assert.Equal(t, "-0.10", fill.RawFee)

	legs, err := st.EvidenceLedger().ListFillLegs(fill.ID)
	require.NoError(t, err)
	require.Len(t, legs, 2)
	assert.Equal(t, "close_long", legs[0].Action)
	assert.Equal(t, "open_short", legs[1].Action)
	assert.InDelta(t, 20.0, legs[0].Quantity, 1e-9, "2 contracts * 10 DOGE")
	assert.InDelta(t, 30.0, legs[1].Quantity, 1e-9, "3 contracts * 10 DOGE")
	assert.InDelta(t, 0.04, legs[0].Fee, 1e-12)
	assert.InDelta(t, 0.06, legs[1].Fee, 1e-12)
	assert.InDelta(t, 0.10, legs[0].Fee+legs[1].Fee, 1e-12, "fee conserved")
	assert.InDelta(t, 50.0, legs[0].Quantity+legs[1].Quantity, 1e-9, "quantity conserved")
	assert.Equal(t, legs[0].Price, legs[1].Price, "same price")

	var orders []store.TraderOrder
	require.NoError(t, st.GormDB().Where("exchange_order_id = ?", "9101").Find(&orders).Error)
	assert.Len(t, orders, 1, "one real order, not one row per leg")
}

// AC-01 and the ticket 15 takeover: one order with two fills stores one order
// row and two fill rows, and a replay does not charge either fill twice.
func TestSyncStoresEveryFillOfOneOrder(t *testing.T) {
	first := myTrade(201, "DOGE_USDT", "t-nofx-ai", "1", "0")
	first["order_id"] = "9201"
	second := myTrade(202, "DOGE_USDT", "t-nofx-ai", "1", "0")
	second["order_id"] = "9201"
	trades := []map[string]interface{}{first, second}
	gt, st, _ := syncHarnessWithTrades(t, &trades)
	seedOrderDecision(t, st, "trader-1", "open_long", "DOGEUSDT", 9201)

	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	orders, err := st.Order().GetTraderOrders("trader-1", 10)
	require.NoError(t, err)
	require.Len(t, orders, 1, "one order row for two fills")
	assert.Equal(t, "9201", orders[0].ExchangeOrderID)
	assert.InDelta(t, 20.0, orders[0].FilledQuantity, 1e-9, "both fills aggregate")
	assert.InDelta(t, 0.002, orders[0].Commission, 1e-9)

	fills, err := st.EvidenceLedger().ListFillsByOrder("exchange-1", "9201")
	require.NoError(t, err)
	assert.Len(t, fills, 2)

	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	orders, err = st.Order().GetTraderOrders("trader-1", 10)
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.InDelta(t, 20.0, orders[0].FilledQuantity, 1e-9, "replay does not double charge")
	fills, err = st.EvidenceLedger().ListFillsByOrder("exchange-1", "9201")
	require.NoError(t, err)
	assert.Len(t, fills, 2, "replay does not duplicate fills")
}

// AC-04 and AC-05: page continuously to a fixed upper bound; a key fill on page
// two and older than 24 hours is still stored. The mock enforces the real
// from/to/offset/limit parameters.
func TestSyncPagesPastOneHundredRowsAndTwentyFourHours(t *testing.T) {
	trades := make([]map[string]interface{}, 0, 250)
	base := time.Now().Add(-time.Duration(249*1800) * time.Second).Unix()
	for i := 0; i < 250; i++ {
		trade := myTrade(int64(i+1), "DOGE_USDT", "t-nofx-ai", "1", "0")
		trade["create_time"] = base + int64(i)*1800 // 30 minutes apart, ~5 days
		trades = append(trades, trade)
	}
	gt, st, requests := pagingHarness(t, &trades)

	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))

	var count int64
	require.NoError(t, st.GormDB().Model(&store.TraderFill{}).Count(&count).Error)
	assert.Equal(t, int64(250), count, "all three pages are stored")
	key, err := st.Order().GetFillByExchangeTradeID("exchange-1", "150")
	require.NoError(t, err)
	require.NotNil(t, key, "the key fill on page two and older than 24h is not truncated")

	require.Len(t, *requests, 3, "three pages were requested")
	firstQuery, err := url.ParseQuery((*requests)[0])
	require.NoError(t, err)
	for _, request := range *requests {
		query, parseErr := url.ParseQuery(request)
		require.NoError(t, parseErr)
		assert.Equal(t, firstQuery.Get("to"), query.Get("to"), "every page keeps the bound fixed at sync start")
	}
	assert.Contains(t, (*requests)[0], "offset=0")
	assert.Contains(t, (*requests)[1], "offset=100")
	assert.Contains(t, (*requests)[2], "offset=200")
	assert.Contains(t, (*requests)[0], "limit=100")
	cursor, err := st.EvidenceLedger().GetFillSyncCursor("exchange-1", gt.ledgerAccountKey(), store.FillSyncStreamDefault)
	require.NoError(t, err)
	require.NotNil(t, cursor)
	assert.Equal(t, cursor.UpperBoundMs, cursor.CursorTimeMs)
	assert.Equal(t, 250, cursor.PageOffset)
	assert.Equal(t, 3, cursor.PagesRead)
}

// AC-15: the trader-level read seam returns orders, fills, legs, fees and
// protection trigger evidence, writes nothing, and never calls a model.
func TestGateTraderQueryEvidenceIsReadOnly(t *testing.T) {
	gt := NewGateTrader("test_key", "test_secret")
	st := newFundingStore(t)
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.GormDB().Create(&store.TraderOrder{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeOrderID: "967",
		Symbol: "DOGEUSDT", Side: "BUY", Type: "MARKET", Status: "FILLED", CreatedAt: now,
		AccountKey: "acct-1",
	}).Error)
	fill := store.TraderFill{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeOrderID: "967", ExchangeTradeID: "67",
		Symbol: "DOGEUSDT", Side: "BUY", Price: 0.05, Quantity: 1, QuoteQuantity: 0.05,
		Commission: 0.001, CommissionAsset: "USDT", CreatedAt: now, AccountKey: "acct-1",
	}
	require.NoError(t, st.GormDB().Create(&fill).Error)
	require.NoError(t, st.GormDB().Create(&store.TraderFillLeg{
		FillID: fill.ID, ExchangeID: "ex-1", ExchangeTradeID: "67", LegIndex: 0,
		Action: "open_long", Quantity: 1, RawQuantity: "1", Price: 0.05, RawPrice: "0.05",
		Fee: 0.001, RawFee: "-0.001", CreatedAt: now,
	}).Error)
	require.NoError(t, st.GormDB().Create(&store.FundingEntry{
		ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", FlowID: "f1",
		Contract: "DOGE_USDT", RawAmount: "0.001", Amount: 0.001, Sign: 1,
		TimeMs: now, TimeNs: now * int64(time.Millisecond), AmountKnown: true,
		Completeness: store.FundingCompletenessComplete, Source: store.FundingSourceLedger,
	}).Error)
	require.NoError(t, st.GormDB().Create(&store.TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", Symbol: "DOGEUSDT", Side: "LONG",
		Status: store.PositionStatusClosed, EntryTime: now - 1000, ExitTime: now,
		EntryPrice: 0.05, ExitPrice: 0.06, Quantity: 1, EntryQuantity: 1,
		StopOrderID: "700001", StopOrderSource: "exchange_trigger", ExitOrderID: "967",
	}).Error)
	counts := func() [4]int64 {
		var out [4]int64
		st.GormDB().Model(&store.TraderOrder{}).Count(&out[0])
		st.GormDB().Model(&store.TraderFill{}).Count(&out[1])
		st.GormDB().Model(&store.FundingEntry{}).Count(&out[2])
		st.GormDB().Model(&store.TraderPosition{}).Count(&out[3])
		return out
	}
	before := counts()
	result, err := gt.QueryEvidence(st, "trader-1", store.EvidenceQuery{AccountKey: "acct-1", Limit: 100})
	require.NoError(t, err)
	assert.Len(t, result.Orders, 1)
	assert.Len(t, result.Fills, 1)
	assert.Len(t, result.Legs, 1)
	assert.Len(t, result.Funding, 1)
	require.Len(t, result.Triggers, 1)
	assert.Equal(t, "700001", result.Triggers[0].StopOrderID)
	assert.Equal(t, before, counts(), "the read seam writes nothing")
}
