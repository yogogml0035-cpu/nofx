package gate

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gate/gateapi-go/v7"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/types"
)

func TestOpenProtectedRejectsDelistingAndCircuitBreakerContracts(t *testing.T) {
	cases := []struct {
		name     string
		override map[string]interface{}
		wantErr  string
	}{
		{
			name: "in_delisting contract rejected",
			override: map[string]interface{}{
				"name": "DOGE_USDT", "quanto_multiplier": "10", "order_size_min": "1",
				"order_size_max": "1000000", "market_order_size_max": "0", "enable_decimal": false,
				"order_price_round": "0.00001", "in_delisting": true, "status": "trading",
			},
			wantErr: "in delisting",
		},
		{
			name: "circuit_breaker contract rejected",
			override: map[string]interface{}{
				"name": "DOGE_USDT", "quanto_multiplier": "10", "order_size_min": "1",
				"order_size_max": "1000000", "market_order_size_max": "0", "enable_decimal": false,
				"order_price_round": "0.00001", "status": "circuit_breaker",
			},
			wantErr: "circuit_breaker",
		},
		{
			name: "leverage exceeding contract max rejected before exchange call",
			override: map[string]interface{}{
				"name": "DOGE_USDT", "quanto_multiplier": "10", "order_size_min": "1",
				"order_size_max": "1000000", "market_order_size_max": "0", "enable_decimal": false,
				"order_price_round": "0.00001", "status": "trading", "leverage_min": "1", "leverage_max": "5",
			},
			wantErr: "exceeds contract maximum 5x",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mock := newGateMock()
			mock.mu.Lock()
			mock.contractOverride = map[string]map[string]interface{}{"DOGE_USDT": c.override}
			mock.mu.Unlock()
			gt := newLocalGateTrader(t, mock.handler)

			_, err := gt.OpenLongProtected(longRequest(95.5))
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.wantErr)
			mock.assertNoOrder(t)
		})
	}
}

func TestUpdateProtectionCachesUnsupportedAmendRoute(t *testing.T) {
	mock, gt := protectionMock(t)
	mock.mu.Lock()
	mock.amendPriceOrderFail = &gateAPIFailure{status: 404, label: "NOT_FOUND", message: "amend route not deployed"}
	mock.mu.Unlock()

	// First update hits PUT /price_orders/amend/551, gets 404, caches unsupported, falls back to cancel+create.
	res1, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "LONG", Kind: types.ProtectionStopLoss,
		Price: 0.50, Principal: 1000, MaxLossPercent: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, "applied", res1.Status)

	reqsAfterFirst := mock.requestsSnapshot(t)
	amendCount1 := 0
	for _, r := range reqsAfterFirst {
		if len(r) >= 4 && r[:4] == "PUT " {
			amendCount1++
		}
	}
	assert.Equal(t, 1, amendCount1, "first update probes amend once")

	// Second update within TTL skips amend and goes straight to controlled cancel+create.
	res2, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "LONG", Kind: types.ProtectionStopLoss,
		Price: 0.52, Principal: 1000, MaxLossPercent: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, "applied", res2.Status)

	reqsAfterSecond := mock.requestsSnapshot(t)
	amendCount2 := 0
	for _, r := range reqsAfterSecond {
		if len(r) >= 4 && r[:4] == "PUT " {
			amendCount2++
		}
	}
	assert.Equal(t, 1, amendCount2, "second update within TTL must skip doomed amend round trip")
}

func TestGetTradesKeepsFlipAsOneRawFillWithTwoLegs(t *testing.T) {
	// Flip trade: long 10 contracts flipped to short 5 contracts via a single
	// -15 fill with close_size=-10. One raw fill, two legs, same price and rate.
	gt, _, _ := syncHarness(t,
		myTrade(101, "DOGE_USDT", "t-nofx-ai", "-15", "-10"),
	)
	trades, err := gt.GetTrades(time.Now().Add(-time.Hour), 50)
	require.NoError(t, err)
	require.Len(t, trades, 1, "flip trade stays one raw fill; the legs are internal")

	trade := trades[0]
	assert.Equal(t, "101", trade.TradeID)
	assert.Equal(t, "9101", trade.OrderID)
	assert.Equal(t, "close_long", trade.OrderAction)
	assert.Len(t, trade.Legs, 2)
	assert.Equal(t, "close_long", trade.Legs[0].Action)
	assert.Equal(t, 0, trade.Legs[0].Index, "leg index only orders internally")
	assert.InDelta(t, 100.0, trade.Legs[0].Quantity, 1e-9, "10 contracts * 10 DOGE/contract")
	assert.Equal(t, "open_short", trade.Legs[1].Action)
	assert.Equal(t, 1, trade.Legs[1].Index)
	assert.InDelta(t, 50.0, trade.Legs[1].Quantity, 1e-9, "5 contracts * 10 DOGE/contract")
	assert.InDelta(t, 0.001, trade.Legs[0].Fee+trade.Legs[1].Fee, 1e-12, "split fees must sum to original fee")
	assert.Equal(t, "-0.001", trade.RawFee, "raw fee keeps the exchange sign")
	assert.Equal(t, -1, trade.FeeSign)
}

func TestOpenProtectedAllowsWideTPDespiteOrderPriceDeviate(t *testing.T) {
	// Live Gate BTC_USDT / ETH_USDT contracts report order_price_deviate=0.03 (3%), which
	// applies only to active limit orders — NOT market-triggered close-position SL/TP orders.
	mock := newGateMock()
	mock.mu.Lock()
	mock.contractOverride = map[string]map[string]interface{}{
		"DOGE_USDT": {
			"name": "DOGE_USDT", "quanto_multiplier": "10", "order_size_min": "1",
			"order_size_max": "1000000", "market_order_size_max": "0", "enable_decimal": false,
			"order_price_round": "0.00001", "status": "trading", "order_price_deviate": "0.03",
		},
	}
	mock.mu.Unlock()
	gt := newLocalGateTrader(t, mock.handler)

	// Entry 0.5625, TP 0.65 (+15.5% > 3%), SL 0.545 (-3.1% > 3%) must succeed.
	req := longRequest(95.5)
	req.StopLoss = 0.545
	req.TakeProfit = 0.65
	res, err := gt.OpenLongProtected(req)
	require.NoError(t, err)
	assert.NotEmpty(t, res.OrderID)
	assert.InDelta(t, 0.545, res.StopLoss, 1e-6)
	assert.InDelta(t, 0.65, res.TakeProfit, 1e-6)
}

func TestPositionProtectionRecognizesLiveGateZeroAmountCloseOrders(t *testing.T) {
	// Live Gate APIv4 with X-Gate-Size-Decimal: 1 reads back close-long-position auto orders
	// created with {close:true, size:0} as {close:false, size:0, amount:"0", is_reduce_only:true}.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/futures/usdt/tickers":
			_, _ = fmt.Fprint(w, `[{"contract":"BTC_USDT","last":"47000"}]`)
		case "/futures/usdt/contracts/BTC_USDT":
			_, _ = fmt.Fprint(w, `{"name":"BTC_USDT","quanto_multiplier":"0.0001","order_size_min":"1","order_size_max":"1000000","order_price_round":"0.1","status":"trading"}`)
		case "/futures/usdt/positions":
			_, _ = fmt.Fprint(w, `[{"contract":"BTC_USDT","size":"20","entry_price":"47000","mark_price":"47000","leverage":"10","mode":"single"}]`)
		case "/futures/usdt/price_orders":
			_, _ = fmt.Fprint(w, `[
				{
					"id": 9001,
					"status": "open",
					"order_type": "close-long-position",
					"initial": {"contract": "BTC_USDT", "size": 0, "amount": "0", "close": false, "is_reduce_only": true, "price": "0", "tif": "ioc"},
					"trigger": {"price": "45000", "rule": 2, "price_type": 1}
				},
				{
					"id": 9002,
					"status": "open",
					"order_type": "close-long-position",
					"initial": {"contract": "BTC_USDT", "size": 0, "amount": "0", "close": false, "is_reduce_only": true, "price": "0", "tif": "ioc"},
					"trigger": {"price": "50000", "rule": 1, "price_type": 1}
				}
			]`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	gt := NewGateTrader("k", "s")
	cfg := gateapi.NewConfiguration()
	cfg.BasePath = srv.URL
	cfg.HTTPClient = srv.Client()
	gt.client = gateapi.NewAPIClient(cfg)

	prot, err := gt.PositionProtection("BTC_USDT", "long")
	require.NoError(t, err)
	assert.Equal(t, types.ProtectionStatusBothActive, prot.Status)
	assert.True(t, prot.CoverageValid)
	assert.Equal(t, 45000.0, prot.StopLoss)
	assert.Equal(t, 50000.0, prot.TakeProfit)
}

func TestIsAmendRouteUnsupportedNotPoisonedByOrderIDOrNotFoundOrder(t *testing.T) {
	assert.False(t, isAmendRouteUnsupported(fmt.Errorf("gate error updating order 4041077")))
	assert.False(t, isAmendRouteUnsupported(gateapi.GateAPIError{Label: "ORDER_NOT_FOUND", Message: "order 4041077 not found"}))
	assert.False(t, isAmendRouteUnsupported(gateapi.GateAPIError{Label: "AUTO_ORDER_NOT_FOUND", Message: "auto order not found"}))
	assert.True(t, isAmendRouteUnsupported(gateapi.GateAPIError{Label: "NOT_FOUND", Message: "404 page not found"}))
	assert.True(t, isAmendRouteUnsupported(gateapi.GateAPIError{Label: "METHOD_NOT_ALLOWED", Message: "405 method not allowed"}))
}

func TestOpenProtectedRejectsIsolatedSLPastLiquidationAndCrossedBBO(t *testing.T) {
	t.Run("isolated SL beyond liquidation price is rejected before order", func(t *testing.T) {
		mock := newGateMock()
		mock.mu.Lock()
		mock.contractOverride = map[string]map[string]interface{}{
			"DOGE_USDT": {
				"name": "DOGE_USDT", "quanto_multiplier": "10", "order_size_min": "1",
				"order_size_max": "1000000", "market_order_size_max": "0", "enable_decimal": false,
				"order_price_round": "0.00001", "status": "trading",
				"maintenance_rate": "0.005", "taker_fee_rate": "0.0005", "leverage_max": "50",
			},
		}
		mock.mu.Unlock()
		gt := newLocalGateTrader(t, mock.handler)

		// 20x isolated long @ 0.56 (worst 1% fill ~0.5656), liq ~ 0.5656*(1 - 0.05 + 0.0055) ≈ 0.5404.
		// StopLoss at 0.53 is behind liquidation and MUST be rejected.
		req := longRequest(95.5)
		req.Leverage = 20
		req.IsCrossMargin = false
		req.StopLoss = 0.53
		req.TakeProfit = 0.62
		_, err := gt.OpenLongProtected(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "estimated liquidation price")
		mock.assertNoOrder(t)

		// Tightening SL to 0.55 (safely above ~0.5404 liq) succeeds.
		req.StopLoss = 0.55
		res, err := gt.OpenLongProtected(req)
		require.NoError(t, err)
		assert.NotEmpty(t, res.OrderID)
	})

	t.Run("live ask past planned TP rejects long open before order", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/futures/usdt/contracts/DOGE_USDT":
				_, _ = fmt.Fprint(w, `{"name":"DOGE_USDT","quanto_multiplier":"10","order_size_min":"1","order_size_max":"1000000","order_price_round":"0.00001","status":"trading"}`)
			case "/futures/usdt/tickers":
				// last is 0.56, but best ask spiked to 0.61 -> TP 0.60 would already be crossed on fill!
				_, _ = fmt.Fprint(w, `[{"contract":"DOGE_USDT","last":"0.56","highest_bid":"0.559","lowest_ask":"0.61"}]`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(srv.Close)

		gt := NewGateTrader("k", "s")
		cfg := gateapi.NewConfiguration()
		cfg.BasePath = srv.URL
		cfg.HTTPClient = srv.Client()
		gt.client = gateapi.NewAPIClient(cfg)

		req := longRequest(95.5)
		req.TakeProfit = 0.60
		_, err := gt.OpenLongProtected(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "against live ask")
	})
}

func TestUpdateProtectionHealsSLOnlyByRestoringMissingTakeProfit(t *testing.T) {
	mock := newGateMock()
	mock.mu.Lock()
	mock.positions = []map[string]interface{}{livePosition("DOGE_USDT", "17", "0.56")}
	// Only stop-loss exists (sl_only state); take profit is missing.
	mock.priceOrders = []map[string]interface{}{
		positionLevelTriggerOrder(551, "DOGE_USDT", "LONG", "SL"),
	}
	mock.mu.Unlock()
	gt := newLocalGateTrader(t, mock.handler)

	res, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "LONG", Kind: types.ProtectionTakeProfit,
		Price: 0.64, Principal: 1000, MaxLossPercent: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, "applied", res.Status)
	assert.InDelta(t, 0.64, res.NewPrice, 1e-9)
	assert.NotEmpty(t, res.EffectiveOrderID)

	// Position protection must now read back as both_active!
	prot, err := gt.PositionProtection("DOGE_USDT", "LONG")
	require.NoError(t, err)
	assert.Equal(t, types.ProtectionStatusBothActive, prot.Status)
	assert.InDelta(t, 0.48, prot.StopLoss, 1e-9)
	assert.InDelta(t, 0.64, prot.TakeProfit, 1e-9)
}

func TestGetOpenOrdersClassifiesFullClosePositionTriggerSides(t *testing.T) {
	mock := newGateMock()
	mock.mu.Lock()
	mock.priceOrders = []map[string]interface{}{
		positionLevelTriggerOrder(801, "DOGE_USDT", "LONG", "SL"),
		positionLevelTriggerOrder(802, "DOGE_USDT", "SHORT", "TP"),
	}
	mock.mu.Unlock()
	gt := newLocalGateTrader(t, mock.handler)

	orders, err := gt.GetOpenOrders("DOGEUSDT")
	require.NoError(t, err)
	require.Len(t, orders, 2)

	assert.Equal(t, "SELL", orders[0].Side, "closing a long position is a SELL")
	assert.Equal(t, "LONG", orders[0].PositionSide)
	assert.Equal(t, "STOP_MARKET", orders[0].Type)

	assert.Equal(t, "BUY", orders[1].Side, "closing a short position is a BUY")
	assert.Equal(t, "SHORT", orders[1].PositionSide)
	assert.Equal(t, "TAKE_PROFIT_MARKET", orders[1].Type)
}

func TestOpenProtectedRejectsToxicSpreadAndMarkDislocation(t *testing.T) {
	t.Run("toxic bid-ask spread > 100 bps refused before order", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/futures/usdt/contracts/DOGE_USDT":
				_, _ = fmt.Fprint(w, `{"name":"DOGE_USDT","quanto_multiplier":"10","order_size_min":"1","order_size_max":"1000000","order_price_round":"0.00001","status":"trading"}`)
			case "/futures/usdt/tickers":
				// 200 bps spread (0.55 vs 0.561), SL=0.48, TP=0.65 are both valid-sided.
				_, _ = fmt.Fprint(w, `[{"contract":"DOGE_USDT","last":"0.555","highest_bid":"0.550","lowest_ask":"0.561","mark_price":"0.555"}]`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(srv.Close)

		gt := NewGateTrader("k", "s")
		cfg := gateapi.NewConfiguration()
		cfg.BasePath = srv.URL
		cfg.HTTPClient = srv.Client()
		gt.client = gateapi.NewAPIClient(cfg)

		req := longRequest(95.5)
		req.StopLoss = 0.48
		req.TakeProfit = 0.65
		_, err := gt.OpenLongProtected(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "toxic bid-ask spread")
	})

	t.Run("extreme mark-vs-last dislocation > 2% refused before order", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/futures/usdt/contracts/DOGE_USDT":
				_, _ = fmt.Fprint(w, `{"name":"DOGE_USDT","quanto_multiplier":"10","order_size_min":"1","order_size_max":"1000000","order_price_round":"0.00001","status":"trading"}`)
			case "/futures/usdt/tickers":
				// Tight spread, but last (0.58) is +3.57% above mark (0.56).
				_, _ = fmt.Fprint(w, `[{"contract":"DOGE_USDT","last":"0.58","highest_bid":"0.5799","lowest_ask":"0.5801","mark_price":"0.56"}]`)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		t.Cleanup(srv.Close)

		gt := NewGateTrader("k", "s")
		cfg := gateapi.NewConfiguration()
		cfg.BasePath = srv.URL
		cfg.HTTPClient = srv.Client()
		gt.client = gateapi.NewAPIClient(cfg)

		req := longRequest(95.5)
		req.StopLoss = 0.50
		req.TakeProfit = 0.68
		_, err := gt.OpenLongProtected(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "last-vs-mark dislocation")
	})
}
