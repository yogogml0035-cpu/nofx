package gate

import (
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestGateTradeKeepsRawDecimalSignAndSubsecondTime(t *testing.T) {
	now := time.Now().Unix()
	mock := newGateMock()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v4/futures/usdt/my_trades_timerange" {
			writeJSON(w, []map[string]interface{}{{
				"trade_id": "67", "create_time": 1700000000.123456, "contract": "DOGE_USDT",
				"order_id": "967", "size": "17", "close_size": "0", "price": "0.00005000",
				"role": "taker", "text": "t-nofx-ai", "fee": "-0.001200",
			}})
			return
		}
		mock.handler(w, r)
	}))
	t.Cleanup(server.Close)
	gt := NewGateTrader("test_key", "test_secret")
	gt.client.GetConfig().BasePath = server.URL + "/api/v4"

	trades, err := gt.GetTrades(time.Unix(now-60, 0), 10)
	require.NoError(t, err)
	require.Len(t, trades, 1)
	trade := trades[0]
	assert.Equal(t, "67", trade.TradeID)
	assert.Equal(t, "967", trade.OrderID)
	assert.Equal(t, "0.00005000", trade.RawPrice)
	assert.Equal(t, "17", trade.RawQuantity)
	assert.Equal(t, "-0.001200", trade.RawFee)
	assert.Equal(t, -1, trade.FeeSign)
	assert.InDelta(t, -0.0012, trade.FeeSigned, 1e-15)
	assert.Equal(t, int64(math.Round(1700000000.123456*1e9)), trade.ExecTimeNs,
		"the highest available subsecond precision is preserved")
	assert.Equal(t, "1700000000.123456", trade.CreateTimeRaw)
}

func TestGateRebateKeepsSignedEconomicCostInLeg(t *testing.T) {
	now := time.Now().Unix()
	mock := newGateMock()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v4/futures/usdt/my_trades_timerange" {
			writeJSON(w, []map[string]interface{}{{
				"trade_id": "68", "create_time": float64(now), "contract": "DOGE_USDT",
				"order_id": "968", "size": "1", "close_size": "0", "price": "0.05",
				"role": "maker", "text": "t-nofx-ai", "fee": "0.030000",
			}})
			return
		}
		mock.handler(w, r)
	}))
	t.Cleanup(server.Close)
	gt := NewGateTrader("test_key", "test_secret")
	gt.client.GetConfig().BasePath = server.URL + "/api/v4"

	trades, err := gt.GetTrades(time.Unix(now-60, 0), 10)
	require.NoError(t, err)
	require.Len(t, trades, 1)
	assert.Equal(t, 1, trades[0].FeeSign)
	assert.InDelta(t, 0.03, trades[0].FeeSigned, 1e-12)
	require.Len(t, trades[0].Legs, 1)
	assert.Equal(t, "0.030000", trades[0].Legs[0].RawFee)
	assert.InDelta(t, -0.03, trades[0].Legs[0].Fee, 1e-12,
		"a rebate is a negative economic cost so net PnL adds it back")
}

func TestSyncReversalDoesNotCreatePositionUnderOldManagement(t *testing.T) {
	now := time.Now().Unix()
	open := myTrade(1, "DOGE_USDT", "t-nofx-ai", "2", "0")
	open["create_time"] = now - 10
	open["order_id"] = "91"
	reversal := myTrade(2, "DOGE_USDT", "t-nofx-ai", "-5", "-2")
	reversal["create_time"] = now - 5
	reversal["order_id"] = "92"
	reversal["fee"] = "-0.10"
	trades := []map[string]interface{}{open, reversal}
	gt, st, _ := syncHarnessWithTrades(t, &trades)
	seedOrderDecision(t, st, "trader-1", "open_long", "DOGEUSDT", 91)
	seedOrderDecision(t, st, "trader-1", "close_long", "DOGEUSDT", 92)

	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	require.Equal(t, 0, openPositionCount(t, st, "trader-1", "DOGEUSDT", "LONG"),
		"the reversal closes the old long")
	assert.Equal(t, 0, openPositionCount(t, st, "trader-1", "DOGEUSDT", "SHORT"),
		"the new leg is evidence only and must not inherit the old trader's management")
	closed, err := st.Position().GetClosedPositions("trader-1", 10)
	require.NoError(t, err)
	require.Len(t, closed, 1)
	assert.Equal(t, "LONG", closed[0].Side)
}

func TestSyncContinuesAfterFilteredRawRows(t *testing.T) {
	now := time.Now().Unix()
	invalid := myTrade(1, "DOGE_USDT", "t-nofx-ai", "1", "0")
	invalid["create_time"] = now
	invalid["price"] = "0"
	trades := make([]map[string]interface{}, 0, 101)
	trades = append(trades, invalid)
	for i := 2; i <= 101; i++ {
		trade := myTrade(int64(i), "DOGE_USDT", "t-nofx-ai", "1", "0")
		trade["create_time"] = now - int64(i)
		trades = append(trades, trade)
	}
	gt, st, requests := pagingHarness(t, &trades)

	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	var count int64
	require.NoError(t, st.GormDB().Model(&store.TraderFill{}).Count(&count).Error)
	assert.Equal(t, int64(100), count, "a filtered row on a full raw page must not stop the next page")
	require.Len(t, *requests, 2)
	assert.Contains(t, (*requests)[1], "offset=100")
}

func TestSyncSettlesOpenAndCloseAcrossReorderedPages(t *testing.T) {
	now := time.Now().Unix()
	trades := make([]map[string]interface{}, 0, 250)
	for i := 1; i <= 250; i++ {
		trade := myTrade(int64(i), "DOGE_USDT", "t-nofx-ai", "1", "0")
		trade["create_time"] = now - int64(300-i)
		trades = append(trades, trade)
	}
	trades[0]["size"] = "2"
	trades[0]["order_id"] = "1001"
	trades[len(trades)-1]["size"] = "-2"
	trades[len(trades)-1]["close_size"] = "-2"
	trades[len(trades)-1]["order_id"] = "1250"
	gt, st, requests := pagingHarness(t, &trades)
	seedOrderDecision(t, st, "trader-1", "open_long", "DOGEUSDT", 1001)
	seedOrderDecision(t, st, "trader-1", "close_long", "DOGEUSDT", 1250)

	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	require.Len(t, *requests, 3)
	assert.Equal(t, 0, openPositionCount(t, st, "trader-1", "DOGEUSDT", "LONG"),
		"the earliest open must be applied before the newest close even when the API pages newest-first")
	closed, err := st.Position().GetClosedPositions("trader-1", 10)
	require.NoError(t, err)
	require.Len(t, closed, 1)
	assert.InDelta(t, 20.0, closed[0].EntryQuantity, 1e-9)
	openFill, err := st.Order().GetFillByExchangeTradeID("exchange-1", "1")
	require.NoError(t, err)
	require.NotNil(t, openFill)
	assert.Equal(t, closed[0].ID, openFill.PositionID, "the first fill is linked to the lifecycle it opened")
}

func TestSyncReorderedWindowResumesAfterPageFailure(t *testing.T) {
	now := time.Now().Unix()
	trades := make([]map[string]interface{}, 0, 150)
	for i := 1; i <= 150; i++ {
		trade := myTrade(int64(i), "DOGE_USDT", "t-nofx-ai", "1", "0")
		trade["create_time"] = now - int64(200-i)
		trades = append(trades, trade)
	}
	trades[0]["size"] = "2"
	trades[0]["order_id"] = "1001"
	trades[len(trades)-1]["size"] = "-2"
	trades[len(trades)-1]["close_size"] = "-2"
	trades[len(trades)-1]["order_id"] = "1150"
	gt, st, requests := pagingHarness(t, &trades)
	seedOrderDecision(t, st, "trader-1", "open_long", "DOGEUSDT", 1001)
	seedOrderDecision(t, st, "trader-1", "close_long", "DOGEUSDT", 1150)
	require.NoError(t, st.GormDB().Exec(`
		CREATE TRIGGER fail_second_logical_page BEFORE INSERT ON trader_fills
		WHEN NEW.exchange_trade_id = '101'
		BEGIN SELECT RAISE(ABORT, 'forced second page failure'); END;
	`).Error)

	require.Error(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	var firstPageFills int64
	require.NoError(t, st.GormDB().Model(&store.TraderFill{}).Count(&firstPageFills).Error)
	assert.Equal(t, int64(100), firstPageFills, "the first logical page stays committed")
	cursor, err := st.EvidenceLedger().GetFillSyncCursor("exchange-1", gt.ledgerAccountKey(), store.FillSyncStreamDefault)
	require.NoError(t, err)
	require.NotNil(t, cursor)
	assert.True(t, cursor.Reordered)
	assert.Equal(t, 100, cursor.PageOffset)
	assert.Equal(t, store.FillSyncStatusRunning, cursor.Status)

	require.NoError(t, st.GormDB().Exec(`DROP TRIGGER fail_second_logical_page`).Error)
	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	var total int64
	require.NoError(t, st.GormDB().Model(&store.TraderFill{}).Count(&total).Error)
	assert.Equal(t, int64(150), total)
	assert.Equal(t, 0, openPositionCount(t, st, "trader-1", "DOGEUSDT", "LONG"))
	require.Len(t, *requests, 4, "the resumed sync refetches the fixed window and skips processed rows")
}

func TestSyncIntentReceiptFailureRollsBackTheWholePage(t *testing.T) {
	trade := myTrade(77, "DOGE_USDT", "t-nofx-ai", "17", "0")
	trade["order_id"] = "977"
	gt, st, _ := syncHarness(t, trade)
	seedOrderDecision(t, st, "trader-1", "open_long", "DOGEUSDT", 977)
	intent := ledgerIntent(t, st, gt.ledgerAccountKey(), "trader-1", "open_long", "DOGEUSDT", "977")
	require.NoError(t, st.GormDB().Exec(`
		CREATE TRIGGER fail_intent_fill BEFORE INSERT ON execution_intent_fills
		BEGIN SELECT RAISE(ABORT, 'forced intent link failure'); END;
	`).Error)

	syncErr := gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st)
	assert.Error(t, syncErr, "the page link failure must fail the page")
	var fills, orders, legs, positions int64
	st.GormDB().Model(&store.TraderFill{}).Count(&fills)
	st.GormDB().Model(&store.TraderOrder{}).Count(&orders)
	st.GormDB().Model(&store.TraderFillLeg{}).Count(&legs)
	st.GormDB().Model(&store.TraderPosition{}).Count(&positions)
	assert.Zero(t, fills)
	assert.Zero(t, orders)
	assert.Zero(t, legs)
	assert.Zero(t, positions)
	cursor, err := st.EvidenceLedger().GetFillSyncCursor("exchange-1", gt.ledgerAccountKey(), store.FillSyncStreamDefault)
	require.NoError(t, err)
	if cursor != nil {
		assert.Zero(t, cursor.PageOffset)
	}

	require.NoError(t, st.GormDB().Exec(`DROP TRIGGER fail_intent_fill`).Error)
	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	st.GormDB().Model(&store.TraderFill{}).Count(&fills)
	require.Equal(t, int64(1), fills, "the retried page commits after the link succeeds")
	intentFills, err := st.ExecutionIntent().ListIntentFills(intent.ID)
	require.NoError(t, err)
	assert.Len(t, intentFills, 1)
}

func TestSyncRefusesUnverifiedAccountIdentity(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path == "/api/v4/futures/usdt/my_trades_timerange" || r.URL.Path == "/api/v4/futures/usdt/account_book" {
			writeJSON(w, []map[string]interface{}{})
			return
		}
		http.Error(w, `{"label":"AUTHENTICATION_FAILED"}`, http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	gt := NewGateTrader("test_key", "test_secret")
	gt.client.GetConfig().BasePath = server.URL + "/api/v4"
	st, err := store.New(filepath.Join(t.TempDir(), "identity.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	err = gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st)
	require.Error(t, err, "evidence must not be written under an unverified empty account key")
	var cursors int64
	require.NoError(t, st.GormDB().Model(&store.FillSyncCursor{}).Count(&cursors).Error)
	assert.Zero(t, cursors)
	assert.Positive(t, requests)
}

func TestSyncLateCloseLinksClosedLifecycleAndLeavesNewerPosition(t *testing.T) {
	now := time.Now().UTC().UnixMilli()
	oldPos := store.TraderPosition{
		TraderID: "trader-1", ExchangeID: "exchange-1", ExchangeType: "gate",
		Symbol: "DOGEUSDT", Side: "LONG", Status: store.PositionStatusClosed,
		EntryTime: now - 2*3600*1000, ExitTime: now + 3600*1000, EntryPrice: 0.05, ExitPrice: 0.06,
		EntryQuantity: 20, Quantity: 0, EntryOrderID: "91",
	}
	newer := store.TraderPosition{
		TraderID: "trader-1", ExchangeID: "exchange-1", ExchangeType: "gate",
		Symbol: "DOGEUSDT", Side: "LONG", Status: store.PositionStatusOpen,
		EntryTime: now + 2*3600*1000, EntryPrice: 0.07, EntryQuantity: 20, Quantity: 20,
		EntryOrderID: "90",
	}
	st := newFundingStore(t)
	require.NoError(t, st.GormDB().Create(&oldPos).Error)
	require.NoError(t, st.GormDB().Create(&newer).Error)
	trade := myTrade(2, "DOGE_USDT", "t-nofx-ai", "-2", "-2")
	trade["order_id"] = "92"
	trade["create_time"] = now / 1000
	mock := newGateMock()
	mock.finishedPriceOrders = nil
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v4/futures/usdt/my_trades_timerange":
			writeJSON(w, pageMyTrades(r, []map[string]interface{}{trade}))
		case "/api/v4/futures/usdt/account_book":
			writeJSON(w, []map[string]interface{}{})
		default:
			mock.handler(w, r)
		}
	}))
	t.Cleanup(server.Close)
	gt := NewGateTrader("test_key", "test_secret")
	gt.client.GetConfig().BasePath = server.URL + "/api/v4"
	seedSyncExchange(t, st, server.URL, "exchange-1")
	seedOrderDecision(t, st, "trader-1", "close_long", "DOGEUSDT", 92)

	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	fill, err := st.Order().GetFillByExchangeTradeID("exchange-1", "2")
	require.NoError(t, err)
	require.NotNil(t, fill)
	assert.Equal(t, oldPos.ID, fill.PositionID, "the late close belongs to the lifecycle containing its time")
	var after store.TraderPosition
	require.NoError(t, st.GormDB().First(&after, newer.ID).Error)
	assert.Equal(t, store.PositionStatusOpen, after.Status)
	assert.InDelta(t, 20.0, after.Quantity, 1e-9, "a late historical close must not mutate the newer lifecycle")
}

func TestSyncFundingLedgerRecordsReadGap(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v4/futures/usdt/account_book" {
			http.Error(w, `{"label":"INTERNAL","message":"read failed"}`, http.StatusInternalServerError)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	gt := NewGateTrader("test_key", "test_secret")
	gt.client.GetConfig().BasePath = server.URL + "/api/v4"
	st := newFundingStore(t)

	require.Error(t, gt.SyncFundingLedger(st, "exchange-1", "acct-1"))
	cursor, err := st.EvidenceLedger().GetFundingSyncCursor("exchange-1", "acct-1", "USDT", store.FundingSyncStreamDefault)
	require.NoError(t, err)
	require.NotNil(t, cursor)
	assert.Equal(t, store.FundingSyncStatusUnavailable, cursor.Status)
	assert.Equal(t, "read_error", cursor.GapReason)
	assert.True(t, cursor.AmountUnknown)
	assert.Zero(t, cursor.CursorTimeMs, "a read gap must not advance the continuous cursor")
}

func ledgerIntent(t *testing.T, st *store.Store, accountKey, traderID, action, symbol, orderID string) *store.ExecutionIntent {
	t.Helper()
	intent, _, err := st.ExecutionIntent().Prepare(&store.ExecutionIntent{
		AccountKey: accountKey, ActionID: "act-" + accountKey + "-" + orderID, Cause: store.IntentCauseAutoDecision,
		UserID: "user-1", TraderID: traderID, Symbol: symbol, Side: "LONG", Action: action,
		AuthorizationMode: store.IntentAuthAutonomous, RequestedQuantity: 17, RiskBounded: true,
	})
	require.NoError(t, err)
	_, err = st.ExecutionIntent().CompareAndDispatch(intent.ID, 0, 0)
	require.NoError(t, err)
	require.NoError(t, st.ExecutionIntent().MarkSent(intent.ID, orderID))
	return intent
}
