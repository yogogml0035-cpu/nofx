package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func ticket27Exchange(t *testing.T, srv *Server, id, userID, name, accountName, accountKey string) {
	t.Helper()
	require.NoError(t, srv.store.GormDB().Create(&store.Exchange{
		ID: id, UserID: userID, Name: name, AccountName: accountName, Type: "cex",
		ExchangeType: "gate", Enabled: true, APIKey: "k", SecretKey: "s",
		AccountKey: accountKey,
	}).Error)
}

func ticket27Trader(t *testing.T, srv *Server, id, userID, name, exchangeID string, initial float64, createdAt time.Time) {
	t.Helper()
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: id, UserID: userID, Name: name, AIModelID: "model-" + userID,
		ExchangeID: exchangeID, StrategyID: "strat-" + userID,
		InitialBalance: initial, ScanIntervalMinutes: 3, CreatedAt: createdAt,
	}))
}

func ticket27SaveEquity(t *testing.T, srv *Server, traderID string, at time.Time, equity, balance float64) {
	t.Helper()
	require.NoError(t, srv.store.Equity().Save(&store.EquitySnapshot{
		TraderID: traderID, Timestamp: at.UTC(), TotalEquity: equity, Balance: balance,
	}))
}

func decodeTicket27JSON(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var raw map[string]any
	require.NoError(t, json.Unmarshal(body, &raw), "body=%s", string(body))
	return raw
}

func TestWorkspaceTicket27AC01SummaryDefaultsAndHoursValidation(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw := decodeTicket27JSON(t, w.Body.Bytes())

	assert.Equal(t, float64(168), raw["hours"], "workspace summary must default to 7 days")
	require.Contains(t, raw, "from")
	require.Contains(t, raw, "to")
	require.Contains(t, raw, "revision")
	require.Contains(t, raw, "account_coverage")
	require.Contains(t, raw, "trader_contribution")
	require.Contains(t, raw, "known_unattributed")
	require.Contains(t, raw, "manual_independent")
	require.Contains(t, raw, "manual_only")
	require.Contains(t, raw, "completeness")

	from, err := time.Parse(time.RFC3339Nano, raw["from"].(string))
	require.NoError(t, err)
	to, err := time.Parse(time.RFC3339Nano, raw["to"].(string))
	require.NoError(t, err)
	assert.Equal(t, 168*time.Hour, to.Sub(from))

	for _, hours := range []string{"-1", "8761", "not-a-number"} {
		t.Run("hours="+hours, func(t *testing.T) {
			w := performWorkspaceRequest(srv, http.MethodGet,
				"/api/workspace/summary?hours="+hours, tokenA, "")
			assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		})
	}

	w = performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary?hours=0", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw = decodeTicket27JSON(t, w.Body.Bytes())
	assert.Equal(t, float64(0), raw["hours"])
}

func TestWorkspaceTicket27AC040506AccountDedupCoverageAndSharedMarkers(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)
	now := time.Now().UTC().Truncate(time.Millisecond)

	ticket27Exchange(t, srv, "ex-a", "user-a", "Gate A", "main", "acct-a")
	ticket27Exchange(t, srv, "ex-a-copy", "user-a", "Gate A Copy", "secondary-key", "acct-a")
	ticket27Exchange(t, srv, "ex-b", "user-a", "Bybit B", "main", "acct-b")
	ticket27Exchange(t, srv, "ex-c", "user-a", "Gate C", "cold", "acct-c")

	ticket27Trader(t, srv, "a-newer-record", "user-a", "Newer Record", "ex-a", 107.49, now.Add(-3*time.Hour))
	ticket27Trader(t, srv, "z-older-record", "user-a", "Older Record", "ex-a-copy", 107.49, now.Add(-2*time.Hour))
	ticket27Trader(t, srv, "t-other", "user-a", "Other Account", "ex-b", 500, now.Add(-time.Hour))
	ticket27Trader(t, srv, "t-cold", "user-a", "Cold Account", "ex-c", 100, now)

	// Both rows have the same timestamp. Record ID, not trader ID, decides the
	// latest value: the second insert carries 107.51 even though its trader ID
	// sorts before the first insert.
	ticket27SaveEquity(t, srv, "z-older-record", now, 107.49, 107.40)
	ticket27SaveEquity(t, srv, "a-newer-record", now, 107.51, 107.42)
	ticket27SaveEquity(t, srv, "t-other", now, 500, 500)

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary?hours=168", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw := decodeTicket27JSON(t, w.Body.Bytes())
	assert.InDelta(t, 607.51, raw["total_equity"], 1e-9, "shared account counted once plus the independent account")
	assert.Equal(t, float64(2), raw["account_count"])
	assert.Equal(t, true, raw["equity_available"])

	require.Contains(t, raw, "account_coverage")
	coverage, ok := raw["account_coverage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(2), coverage["covered"])
	assert.Equal(t, float64(3), coverage["total"])
	assert.Equal(t, "2/3", coverage["coverage"])
	assert.Equal(t, false, coverage["cold_start_fallback"])

	byID := map[string]map[string]any{}
	for _, entry := range raw["traders"].([]any) {
		trader := entry.(map[string]any)
		byID[trader["trader_id"].(string)] = trader
	}
	assert.Equal(t, "Gate A（main）", byID["a-newer-record"]["exchange_name"])
	assert.Equal(t, "Gate A Copy（secondary-key）", byID["z-older-record"]["exchange_name"])
	assert.Equal(t, true, byID["a-newer-record"]["shared_account"])
	assert.Equal(t, true, byID["z-older-record"]["shared_account"])
	assert.Equal(t, false, byID["t-other"]["shared_account"])

	t.Run("all cold falls back to bound account count and says so", func(t *testing.T) {
		srv, tokenA, _ := newWorkspaceAPITestEnv(t)
		forbidExchangeProbes(t)
		ticket27Exchange(t, srv, "cold-a1", "user-a", "Cold A", "main", "acct-cold-a")
		ticket27Exchange(t, srv, "cold-a2", "user-a", "Cold A copy", "copy", "acct-cold-a")
		ticket27Exchange(t, srv, "cold-b", "user-a", "Cold B", "main", "acct-cold-b")
		ticket27Trader(t, srv, "cold-1", "user-a", "Cold 1", "cold-a1", 100, now)
		ticket27Trader(t, srv, "cold-2", "user-a", "Cold 2", "cold-a2", 100, now)
		ticket27Trader(t, srv, "cold-3", "user-a", "Cold 3", "cold-b", 100, now)

		w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary", tokenA, "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		raw := decodeTicket27JSON(t, w.Body.Bytes())
		assert.Equal(t, false, raw["equity_available"])
		assert.Equal(t, float64(2), raw["account_count"])
		require.Contains(t, raw, "account_coverage")
		coverage, ok := raw["account_coverage"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, float64(0), coverage["covered"])
		assert.Equal(t, float64(2), coverage["total"])
		assert.Equal(t, "0/2", coverage["coverage"])
		assert.Equal(t, true, coverage["cold_start_fallback"])
	})
}

func TestWorkspaceTicket27AC08PureDepositNeverFabricatesTraderProfit(t *testing.T) {
	for _, reverseCreation := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse_creation=%t", reverseCreation), func(t *testing.T) {
			srv, tokenA, _ := newWorkspaceAPITestEnv(t)
			forbidExchangeProbes(t)
			now := time.Now().UTC().Truncate(time.Millisecond)
			ticket27Exchange(t, srv, "ex-deposit", "user-a", "Gate Deposit", "main", "acct-deposit")
			traders := []struct{ id, name string }{{"deposit-a", "First"}, {"deposit-b", "Second"}}
			if reverseCreation {
				traders[0], traders[1] = traders[1], traders[0]
			}
			ticket27Trader(t, srv, traders[0].id, "user-a", traders[0].name, "ex-deposit", 200, now.Add(-2*time.Hour))
			ticket27Trader(t, srv, traders[1].id, "user-a", traders[1].name, "ex-deposit", 200, now.Add(-time.Hour))
			ticket27SaveEquity(t, srv, traders[0].id, now.Add(-time.Hour), 200, 200)
			ticket27SaveEquity(t, srv, traders[1].id, now.Add(-time.Minute), 210, 210)

			w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary?hours=168", tokenA, "")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			raw := decodeTicket27JSON(t, w.Body.Bytes())
			assert.InDelta(t, 210.0, raw["total_equity"], 1e-9)
			assert.InDelta(t, 0.0, raw["total_pnl"], 1e-9)
			require.Contains(t, raw, "trader_contribution")
			contribution, ok := raw["trader_contribution"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "0", contribution["net"])
			assert.Equal(t, "known_zero", contribution["state"])
			for _, entry := range raw["traders"].([]any) {
				trader := entry.(map[string]any)
				assert.Equal(t, "0", trader["net"], "pure deposit is not trader contribution")
				assert.Equal(t, "known_zero", trader["state"])
				assert.Equal(t, "0", trader["known_subtotal"])
				assert.NotContains(t, trader, "total_pnl", "old snapshot P&L output is removed")
				assert.NotContains(t, trader, "total_pnl_pct", "old snapshot percentage output is removed")
			}
		})
	}
}

func TestWorkspaceTicket27AC08LegacyEquityHistoryRouteIsRetired(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	ticket27Exchange(t, srv, "ex-legacy-deposit", "user-a", "Gate Legacy Deposit", "main", "acct-legacy-deposit")
	ticket27Trader(t, srv, "deposit-legacy", "user-a", "Legacy Deposit", "ex-legacy-deposit", 200, now.Add(-2*time.Hour))
	ticket27SaveEquity(t, srv, "deposit-legacy", now.Add(-time.Hour), 200, 200)
	ticket27SaveEquity(t, srv, "deposit-legacy", now, 210, 210)

	for _, tc := range []struct {
		name  string
		token string
	}{
		{name: "unauthenticated"},
		{name: "authenticated", token: tokenA},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := performWorkspaceRequest(srv, http.MethodGet,
				"/api/equity-history?trader_id=deposit-legacy", tc.token, "")
			assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
			assert.Empty(t, w.Header().Get("X-Equity-Baseline"))
			assert.NotContains(t, w.Body.String(), "total_pnl")
			assert.NotContains(t, w.Body.String(), "total_pnl_pct")
		})
	}

	summary := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary?hours=168", tokenA, "")
	require.Equal(t, http.StatusOK, summary.Code, summary.Body.String())
	rawSummary := decodeTicket27JSON(t, summary.Body.Bytes())
	traderContribution := rawSummary["trader_contribution"].(map[string]any)
	assert.Equal(t, "0", traderContribution["net"])
	assert.Equal(t, "known_zero", traderContribution["state"])

	batchBody := fmt.Sprintf(`{"trader_ids":["deposit-legacy"],"hours":168,"to":%q}`,
		rawSummary["to"].(string))
	batch := performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, batchBody)
	require.Equal(t, http.StatusOK, batch.Code, batch.Body.String())
	series := decodeTicket27JSON(t, batch.Body.Bytes())["traders"].(map[string]any)["deposit-legacy"].(map[string]any)
	assert.Equal(t, "0", series["net"])
	assert.NotContains(t, series, "return")
}

func ticket27SeedFill(
	t *testing.T,
	srv *Server,
	accountKey, exchangeID, traderID, tradeID, orderID, symbol, action string,
	qty, price float64,
	execMs int64,
) {
	t.Helper()
	side := "SELL"
	if strings.HasSuffix(action, "_long") && strings.HasPrefix(action, "open_") ||
		strings.HasSuffix(action, "_short") && strings.HasPrefix(action, "close_") {
		side = "BUY"
	}
	order := &store.TraderOrder{
		TraderID: traderID, ExchangeID: exchangeID, ExchangeType: "gate",
		ExchangeOrderID: orderID, Symbol: symbol, Side: side, Type: "MARKET",
		OrderAction: action, Status: "FILLED", Quantity: qty, Price: price,
		AccountKey: accountKey, CreatedAt: execMs, UpdatedAt: execMs,
		FilledAt: execMs, ExecTimeNs: execMs * int64(time.Millisecond),
	}
	require.NoError(t, srv.store.GormDB().Create(order).Error)
	raw := strconv.FormatFloat(price, 'f', -1, 64)
	rawQty := strconv.FormatFloat(qty, 'f', -1, 64)
	fill := &store.TraderFill{
		TraderID: traderID, ExchangeID: exchangeID, ExchangeType: "gate",
		OrderID: order.ID, ExchangeOrderID: orderID, ExchangeTradeID: tradeID,
		Symbol: symbol, Side: side, Price: price, Quantity: qty, QuoteQuantity: price * qty,
		CommissionAsset: "USDT", CreatedAt: execMs, AccountKey: accountKey,
		LegCount: 1, RawPrice: raw, RawQuantity: rawQty, RawFee: "0", FeeSign: 1,
		ExecTimeNs: execMs * int64(time.Millisecond),
	}
	require.NoError(t, srv.store.GormDB().Create(fill).Error)
	leg := &store.TraderFillLeg{
		FillID: fill.ID, ExchangeID: exchangeID, ExchangeTradeID: tradeID,
		LegIndex: 0, Action: action, Quantity: qty, RawQuantity: rawQty,
		Price: price, RawPrice: raw, Fee: 0, RawFee: "0", CreatedAt: execMs,
	}
	require.NoError(t, srv.store.GormDB().Create(leg).Error)
}

func ticket27OpenPeriod(t *testing.T, srv *Server, lc *store.PositionLifecycle, traderID string, startedAt int64, markPrice float64, markTime int64, markQty float64) {
	t.Helper()
	require.NoError(t, srv.store.PositionManagement().OpenPeriod(&store.PositionManagementPeriod{
		LifecycleID: lc.ID, AccountKey: lc.AccountKey, TraderID: traderID, UserID: "user-a",
		StartedAt: startedAt, Origin: store.PeriodStartTakeover, Authorization: "manage",
		MarkPrice: markPrice, MarkTime: markTime, MarkQuantity: markQty,
		MarkSource: store.ContributionMarkSourceExchangePositions,
	}))
}

func TestWorkspaceTicket27AC07PositionsDedupeByLifecycleWithoutMergingHedges(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	base := now.Add(-6 * time.Hour).UnixMilli()
	ticket27Exchange(t, srv, "ex-pos", "user-a", "Gate Positions", "main", "acct-pos")
	ticket27Trader(t, srv, "manager-a", "user-a", "Manager A", "ex-pos", 0, now.Add(-3*time.Hour))
	ticket27Trader(t, srv, "manager-b", "user-a", "Manager B", "ex-pos", 0, now.Add(-2*time.Hour))

	openLifecycle := func(contract, side string, qty, entry float64, at int64, origin string) *store.PositionLifecycle {
		lc, err := srv.store.PositionManagement().ObservePosition(
			"acct-pos", contract, side, qty, entry, entry, at, origin, at, at,
		)
		require.NoError(t, err)
		return lc
	}
	btcLong := openLifecycle("BTCUSDT", "LONG", 1, 60000, base, store.LifecycleOriginSelf)
	ticket27OpenPeriod(t, srv, btcLong, "manager-a", base, 60000, base, 1)
	ticket27OpenPeriod(t, srv, btcLong, "manager-b", base+int64(2*time.Hour/time.Millisecond), 61000, base+int64(2*time.Hour/time.Millisecond)-1000, 1)
	btcShort := openLifecycle("BTCUSDT", "SHORT", 2, 61000, base+int64(time.Hour/time.Millisecond), store.LifecycleOriginSelf)
	ticket27OpenPeriod(t, srv, btcShort, "manager-a", base+int64(time.Hour/time.Millisecond), 61000, base+int64(time.Hour/time.Millisecond), 2)
	ethLong := openLifecycle("ETHUSDT", "LONG", 3, 3200, base+int64(2*time.Hour/time.Millisecond), store.LifecycleOriginSelf)
	ticket27OpenPeriod(t, srv, ethLong, "manager-b", base+int64(2*time.Hour/time.Millisecond), 3200, base+int64(2*time.Hour/time.Millisecond), 3)
	manual := openLifecycle("DOGEUSDT", "LONG", 4, 0.2, base+int64(3*time.Hour/time.Millisecond), store.LifecycleOriginManual)
	pending, err := srv.store.PositionManagement().ObservePosition(
		"acct-pos", "SOLUSDT", "SHORT", 5, 200, 200, base+int64(4*time.Hour/time.Millisecond),
		store.LifecycleOriginExternal, base+int64(4*time.Hour/time.Millisecond), base+int64(4*time.Hour/time.Millisecond),
	)
	require.NoError(t, err)
	require.NoError(t, srv.store.GormDB().Model(&store.PositionLifecycle{}).
		Where("id = ?", pending.ID).
		Updates(map[string]interface{}{"conflict_pending": true, "pending_choice": "add_protection"}).Error)

	// Duplicate legacy rows for the same real lifecycle must not add positions.
	for _, item := range []struct {
		traderID, orderID string
		entryAt           int64
		symbol, side      string
		qty, price        float64
	}{
		{"manager-a", "entry-shared", btcLong.StartAt, "BTCUSDT", "LONG", 1, 60000},
		{"manager-b", "entry-shared", btcLong.StartAt, "BTCUSDT", "LONG", 1, 60000},
		{"manager-a", "entry-btc-short", btcShort.StartAt, "BTCUSDT", "SHORT", 2, 61000},
		{"manager-b", "entry-eth", ethLong.StartAt, "ETHUSDT", "LONG", 3, 3200},
	} {
		require.NoError(t, srv.store.GormDB().Create(&store.TraderPosition{
			TraderID: item.traderID, ExchangeID: "ex-pos", ExchangeType: "gate",
			Symbol: item.symbol, Side: item.side, Quantity: item.qty, EntryPrice: item.price,
			EntryOrderID: item.orderID, EntryTime: item.entryAt, Status: store.PositionStatusOpen,
			Leverage: 5, Source: "system",
		}).Error)
	}

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary?hours=168", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw := decodeTicket27JSON(t, w.Body.Bytes())
	assert.Equal(t, float64(5), raw["total_positions"], "two duplicate snapshots collapse to one lifecycle")
	assert.Equal(t, float64(3), raw["managed_position_count"])
	assert.Equal(t, float64(1), raw["manual_position_count"])
	assert.Equal(t, float64(1), raw["pending_position_count"])

	positions := raw["positions"].([]any)
	require.Len(t, positions, 5)
	byLifecycle := map[string]map[string]any{}
	bySide := map[string][]map[string]any{}
	for _, rawPosition := range positions {
		position := rawPosition.(map[string]any)
		if id, _ := position["lifecycle_id"].(string); id != "" {
			byLifecycle[id] = position
		}
		bySide[position["symbol"].(string)] = append(bySide[position["symbol"].(string)], position)
	}
	assert.Equal(t, "manager-b", byLifecycle[btcLong.ID]["trader_id"])
	assert.Equal(t, true, byLifecycle[btcLong.ID]["shared_account"])
	assert.Equal(t, "trader", byLifecycle[btcLong.ID]["management_status"])
	assert.Equal(t, "manual", byLifecycle[manual.ID]["management_status"])
	assert.Equal(t, "pending", byLifecycle[pending.ID]["management_status"])
	require.Len(t, bySide["BTCUSDT"], 2, "LONG and SHORT hedges are not merged")
	traders := map[string]map[string]any{}
	for _, rawTrader := range raw["traders"].([]any) {
		trader := rawTrader.(map[string]any)
		traders[trader["trader_id"].(string)] = trader
	}
	assert.Equal(t, float64(1), traders["manager-a"]["position_count"])
	assert.Equal(t, float64(2), traders["manager-b"]["position_count"])
}

func TestWorkspaceTicket27AC09ContributionStatesAndSeparateBuckets(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	base := now.Add(-2 * time.Hour).UnixMilli()

	ticket27Exchange(t, srv, "ex-known", "user-a", "Gate Known", "main", "acct-known")
	ticket27Exchange(t, srv, "ex-unknown", "user-a", "Gate Unknown", "main", "acct-unknown")
	ticket27Exchange(t, srv, "ex-unattr", "user-a", "Gate Unattributed", "main", "acct-unattr")
	ticket27Exchange(t, srv, "ex-manual", "user-a", "Gate Manual", "main", "acct-manual")
	for _, item := range []struct{ id, name, exchange string }{
		{"t-known", "Known Profit", "ex-known"},
		{"t-zero", "Known Zero", "ex-known"},
		{"t-unknown", "Unknown Mark", "ex-unknown"},
		{"t-unattr-a", "Unattributed A", "ex-unattr"},
		{"t-unattr-b", "Unattributed B", "ex-unattr"},
		{"t-manual-anchor", "Manual Anchor", "ex-manual"},
	} {
		ticket27Trader(t, srv, item.id, "user-a", item.name, item.exchange, 0, now.Add(-time.Hour))
	}

	// Known traded trader on a shared account; the second trader has no
	// contribution evidence and must surface as an explicit known zero.
	lcKnown, err := srv.store.PositionManagement().ObservePosition(
		"acct-known", "BTCUSDT", "LONG", 1, 100, 100, base, store.LifecycleOriginSelf, base, base,
	)
	require.NoError(t, err)
	ticket27OpenPeriod(t, srv, lcKnown, "t-known", base, 100, base, 1)
	ticket27SeedFill(t, srv, "acct-known", "ex-known", "t-known", "known-open", "known-order-open", "BTCUSDT", "open_long", 1, 100, base)
	ticket27SeedFill(t, srv, "acct-known", "ex-known", "t-known", "known-close", "known-order-close", "BTCUSDT", "close_long", 1, 105, base+1000)
	_, err = srv.store.PositionManagement().CloseMissingLifecycles("acct-known", map[string]bool{}, base+1000, store.PositionStatusClosed)
	require.NoError(t, err)

	// Open lifecycle whose last mark is stale for the query end: the amount is
	// unknown and must remain null with a gap, never a substituted zero.
	lcUnknown, err := srv.store.PositionManagement().ObservePosition(
		"acct-unknown", "ETHUSDT", "LONG", 1, 200, 200, base, store.LifecycleOriginSelf, base, base,
	)
	require.NoError(t, err)
	ticket27OpenPeriod(t, srv, lcUnknown, "t-unknown", base, 200, base, 1)
	ticket27SeedFill(t, srv, "acct-unknown", "ex-unknown", "t-unknown", "unknown-open", "unknown-order-open", "ETHUSDT", "open_long", 1, 200, base)

	// Missing handover mark: whole +3 is known unattributed and separate from
	// both involved traders.
	lcUnattr, err := srv.store.PositionManagement().ObservePosition(
		"acct-unattr", "SOLUSDT", "LONG", 1, 100, 100, base, store.LifecycleOriginSelf, base, base,
	)
	require.NoError(t, err)
	ticket27OpenPeriod(t, srv, lcUnattr, "t-unattr-a", base, 100, base, 1)
	ticket27SeedFill(t, srv, "acct-unattr", "ex-unattr", "t-unattr-a", "unattr-open", "unattr-order-open", "SOLUSDT", "open_long", 1, 100, base)
	ticket27OpenPeriod(t, srv, lcUnattr, "t-unattr-b", base+1000, 0, 0, 1)
	ticket27SeedFill(t, srv, "acct-unattr", "ex-unattr", "t-unattr-b", "unattr-close", "unattr-order-close", "SOLUSDT", "close_long", 1, 103, base+2000)
	_, err = srv.store.PositionManagement().CloseMissingLifecycles("acct-unattr", map[string]bool{}, base+2000, store.PositionStatusClosed)
	require.NoError(t, err)

	// Independent manual lifecycle: contribution is visible in its own bucket
	// and excluded from trader totals.
	lcManual, err := srv.store.PositionManagement().ObservePosition(
		"acct-manual", "DOGEUSDT", "LONG", 1, 10, 10, base, store.LifecycleOriginManual, base, base,
	)
	require.NoError(t, err)
	ticket27SeedFill(t, srv, "acct-manual", "ex-manual", "", "manual-open", "manual-order-open", "DOGEUSDT", "open_long", 1, 10, base)
	ticket27SeedFill(t, srv, "acct-manual", "ex-manual", "", "manual-close", "manual-order-close", "DOGEUSDT", "close_long", 1, 15, base+1000)
	_, err = srv.store.PositionManagement().CloseMissingLifecycles("acct-manual", map[string]bool{}, base+1000, store.PositionStatusClosed)
	require.NoError(t, err)
	_ = lcManual

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary?hours=168", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	raw := decodeTicket27JSON(t, w.Body.Bytes())

	rows := map[string]map[string]any{}
	for _, entry := range raw["traders"].([]any) {
		row := entry.(map[string]any)
		rows[row["trader_id"].(string)] = row
	}
	assert.Equal(t, "5", rows["t-known"]["net"])
	assert.Equal(t, "known", rows["t-known"]["state"])
	assert.Equal(t, "0", rows["t-zero"]["net"])
	assert.Equal(t, "known_zero", rows["t-zero"]["state"])
	assert.Nil(t, rows["t-unknown"]["net"])
	assert.Equal(t, "unknown", rows["t-unknown"]["state"])
	assert.NotEmpty(t, rows["t-unknown"]["gaps"])
	unattributed := raw["known_unattributed"].(map[string]any)
	assert.Equal(t, "3", unattributed["net"])
	assert.Equal(t, "known_unattributed", unattributed["state"])
	manual := raw["manual_independent"].(map[string]any)
	assert.Equal(t, "5", manual["net"])
	assert.Equal(t, "known", manual["state"])

	traderTotal := raw["trader_contribution"].(map[string]any)
	assert.Nil(t, traderTotal["net"], "one unknown trader keeps the total null")
	assert.Equal(t, "5", traderTotal["known_subtotal"])
	assert.Equal(t, "unknown", traderTotal["state"])
	assert.Equal(t, float64(0), raw["total_equity"], "manual contribution is not account equity")
}
