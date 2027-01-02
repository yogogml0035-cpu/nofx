package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestStatusAndPositionsStrictOwnedTraderIDT03(t *testing.T) {
	srv, tokenA, tokenB := newWorkspaceAPITestEnv(t)

	var restCalls atomic.Int32
	exchangeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		restCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/api/v4") {
		case "/futures/usdt/positions":
			_, _ = w.Write([]byte(`[{"contract":"BTC_USDT","size":"1000","entry_price":"50000","mark_price":"50100","leverage":"3"}]`))
		case "/futures/usdt/contracts/BTC_USDT":
			_, _ = w.Write([]byte(`{"name":"BTC_USDT","type":"direct","quanto_multiplier":"0.0001","order_price_round":"0.1","order_size_min":"1","order_size_max":"1000000","enable_decimal":true}`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	t.Cleanup(exchangeSrv.Close)
	t.Setenv("GATE_API_BASE_PATH", exchangeSrv.URL)

	const firstID = "7d277b34-full-trader-id-aaaa"
	const secondID = "second-full-trader-id-bbbb"
	const name = "Alpha"
	const foreignID = "b-full-trader-id-cccc"
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: firstID, UserID: "user-a", Name: name, AIModelID: "model-user-a",
		ExchangeID: "ex-user-a", StrategyID: "strat-user-a", InitialBalance: 1000, ScanIntervalMinutes: 3, IsRunning: false,
	}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: secondID, UserID: "user-a", Name: "Beta", AIModelID: "model-user-a",
		ExchangeID: "ex-user-a", StrategyID: "strat-user-a", InitialBalance: 1000, ScanIntervalMinutes: 3, IsRunning: false,
	}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: foreignID, UserID: "user-b", Name: "ForeignAlpha", AIModelID: "model-user-b",
		ExchangeID: "ex-user-b", StrategyID: "strat-user-b", InitialBalance: 1000, ScanIntervalMinutes: 3, IsRunning: false,
	}))

	rejectQueries := []string{
		"",                          // missing trader_id -> must not fall back to userTraders[0]
		"?trader_id=",               // explicit empty
		"?trader_id=%20%20",         // whitespace only
		"?trader_id=" + name,        // name
		"?trader_id=7d277b34",       // short prefix
		"?trader_id=second-full",    // prefix of second
		"?trader_id=" + foreignID,   // another user's full ID
		"?trader_id=does-not-exist", // nonexistent full ID
		"?trader_id=" + firstID + "&trader_id=" + secondID, // duplicate query param
		"?trader_id=%20" + firstID + "%20",                 // padded ID
		"?trader=" + name,                                  // legacy trader param with name
		"?trader=7d277b34",                                 // legacy trader param with short prefix
		"?trader=" + foreignID,                             // legacy trader param with foreign ID
		"?trader_id=" + firstID + "&trader=Alpha",          // mixed valid id + legacy param
	}

	for _, basePath := range []string{"/api/status", "/api/positions"} {
		t.Run(basePath, func(t *testing.T) {
			for _, q := range rejectQueries {
				restBefore := restCalls.Load()
				w := performWorkspaceRequest(srv, http.MethodGet, basePath+q, tokenA, "")
				assert.Equal(t, http.StatusBadRequest, w.Code, "query %q must be rejected: %s", q, w.Body.String())
				assert.Contains(t, w.Body.String(), `"error"`)
				assert.Equal(t, restBefore, restCalls.Load(), "rejected query must not reach exchange REST")
			}

			wFull := performWorkspaceRequest(srv, http.MethodGet, basePath+"?trader_id="+firstID, tokenA, "")
			require.Equal(t, http.StatusOK, wFull.Code, wFull.Body.String())
			if basePath == "/api/status" {
				var st map[string]any
				require.NoError(t, json.Unmarshal(wFull.Body.Bytes(), &st))
				assert.Equal(t, firstID, st["trader_id"])
				assert.Equal(t, false, st["is_running"])
			}

			wSecond := performWorkspaceRequest(srv, http.MethodGet, basePath+"?trader_id="+secondID, tokenA, "")
			require.Equal(t, http.StatusOK, wSecond.Code, wSecond.Body.String())
			if basePath == "/api/status" {
				var st map[string]any
				require.NoError(t, json.Unmarshal(wSecond.Body.Bytes(), &st))
				assert.Equal(t, secondID, st["trader_id"], "must select requested second trader, not userTraders[0]")
			}

			wForeignUser := performWorkspaceRequest(srv, http.MethodGet, basePath+"?trader_id="+firstID, tokenB, "")
			assert.Equal(t, http.StatusBadRequest, wForeignUser.Code, "user-b must not read user-a's trader by ID")
		})
	}

	t.Run("all shared getTraderFromQuery endpoints refuse silent fallback", func(t *testing.T) {
		paths := []string{
			"/api/status", "/api/account", "/api/positions", "/api/positions/history",
			"/api/trades", "/api/orders", "/api/orders/1/fills", "/api/open-orders?symbol=BTCUSDT",
			"/api/decisions", "/api/decisions/latest", "/api/statistics",
		}
		for _, p := range paths {
			sep := "?"
			if strings.Contains(p, "?") {
				sep = "&"
			}
			for _, q := range []string{"", "?trader_id=Alpha", "?trader_id=7d277b34", "?trader_id=" + foreignID} {
				rawQ := q
				if q != "" {
					rawQ = sep + strings.TrimPrefix(q, "?")
				}
				w := performWorkspaceRequest(srv, http.MethodGet, p+rawQ, tokenA, "")
				assert.Equal(t, http.StatusBadRequest, w.Code, "%s%s must reject without fallback: %s", p, rawQ, w.Body.String())
			}
		}
	})

	t.Run("unauthenticated still rejected before trader resolution", func(t *testing.T) {
		w := performWorkspaceRequest(srv, http.MethodGet, "/api/status?trader_id="+firstID, "", "")
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})
}
