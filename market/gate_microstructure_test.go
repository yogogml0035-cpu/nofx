package market

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGetGateDerivativesMicrostructureParsedFromContractStats(t *testing.T) {
	FlushGateCache()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Gate-Size-Decimal") != "1" {
			t.Errorf("expected X-Gate-Size-Decimal: 1 header, got %q", r.Header.Get("X-Gate-Size-Decimal"))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[
			{"time":100,"open_interest_usd":3000000000,"last_funding_rate":"0.0001","lsr_taker":0.8,"lsr_account":1.4,"top_lsr_account":0.5,"top_lsr_size":0.9,"long_taker_size":"1000","short_taker_size":"1250","long_liq_usd_new":1200.5,"short_liq_usd_new":0,"mark_price":46500,"long_users":17000,"short_users":12000},
			{"time":400,"open_interest_usd":3060000000,"last_funding_rate":"0.00012","lsr_taker":2.5,"lsr_account":1.5,"top_lsr_account":0.4,"top_lsr_size":0.95,"long_taker_size":"3000","short_taker_size":"750","long_liq_usd_new":300,"short_liq_usd_new":5000,"mark_price":46700,"long_users":17800,"short_users":11800}
		]`)
	}))
	defer srv.Close()
	overrideGateBaseURL(t, srv)

	oi, fr, deriv, err := getGateOpenInterestAndFundingWithDerivatives("BTCUSDT")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if oi == nil || fr == nil || deriv == nil {
		t.Fatalf("expected non-nil oi/fr/deriv: %+v %+v %+v", oi, fr, deriv)
	}
	if math.Abs(deriv.OIChange1hPct-2.0) > 1e-6 {
		t.Errorf("OIChange1hPct = %v, want 2.0", deriv.OIChange1hPct)
	}
	if math.Abs(deriv.TakerLSR5m-2.5) > 1e-6 {
		t.Errorf("TakerLSR5m = %v, want 2.5", deriv.TakerLSR5m)
	}
	// Cumulative taker ratio = (1000+3000) / (1250+750) = 2.0
	if math.Abs(deriv.TakerLSR1h-2.0) > 1e-6 {
		t.Errorf("TakerLSR1h = %v, want 2.0", deriv.TakerLSR1h)
	}
	if math.Abs(deriv.TopLSRSize-0.95) > 1e-6 || math.Abs(deriv.TopLSRAccount-0.4) > 1e-6 {
		t.Errorf("top LSR mismatch: %+v", deriv)
	}
	if math.Abs(deriv.LiqLong1hUSD-1500.5) > 1e-6 || math.Abs(deriv.LiqShort1hUSD-5000) > 1e-6 {
		t.Errorf("1h liq USD mismatch: %+v", deriv)
	}
}

func TestGetGateOrderBookSummaryAndLiquidationsAndContractDetail(t *testing.T) {
	FlushGateCache()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Gate-Size-Decimal") != "1" {
			t.Errorf("missing X-Gate-Size-Decimal header on %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/futures/usdt/contracts/BTC_USDT":
			fmt.Fprint(w, `{
				"name":"BTC_USDT","status":"trading","in_delisting":false,
				"quanto_multiplier":"0.0001","order_price_round":"0.1",
				"order_size_min":"1","order_size_max":"12000000","market_order_size_max":"500000",
				"enable_decimal":false,"order_price_deviate":"0.03","market_order_slip_ratio":"0.05",
				"leverage_min":"1","leverage_max":"200","taker_fee_rate":"0.0005","maker_fee_rate":"0.0002",
				"mark_price":"46700","index_price":"46710","last_price":"46705",
				"funding_rate":"0.0001","funding_next_apply":1798070400
			}`)
		case "/futures/usdt/order_book":
			if r.URL.Query().Get("with_id") != "true" {
				t.Errorf("expected with_id=true")
			}
			fmt.Fprint(w, `{
				"id": 999001,
				"asks": [{"p":"46701","s":"100"},{"p":"46702","s":"500"},{"p":"46705","s":"2000"}],
				"bids": [{"p":"46700","s":"300"},{"p":"46699","s":"1500"},{"p":"46695","s":"500"}]
			}`)
		case "/futures/usdt/liq_orders":
			fmt.Fprint(w, `[
				{"contract":"BTC_USDT","size":"200","order_size":"-200","fill_price":"46600","time":1798041800},
				{"contract":"BTC_USDT","size":"-50","order_size":"50","fill_price":"46750","time":1798041850}
			]`)
		case "/futures/usdt/funding_rate":
			fmt.Fprint(w, `[{"t":1798041600,"r":"0.0001"},{"t":1798012800,"r":"0.00008"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	overrideGateBaseURL(t, srv)

	detail, err := GetGateContractDetail("BTCUSDT")
	if err != nil {
		t.Fatalf("GetGateContractDetail: %v", err)
	}
	if detail.OrderPriceRound != 0.1 || detail.QuantoMultiplier != 0.0001 || detail.OrderPriceDeviate != 0.03 {
		t.Fatalf("unexpected contract detail: %+v", detail)
	}

	ob, err := GetGateOrderBookSummary("BTCUSDT", 20, 1000)
	if err != nil {
		t.Fatalf("GetGateOrderBookSummary: %v", err)
	}
	if ob.BookID != 999001 || ob.BestBid != 46700 || ob.BestAsk != 46701 {
		t.Fatalf("unexpected book BBO: %+v", ob)
	}
	if ob.SpreadBps <= 0 || ob.BidDepthTotalUSD <= 0 || ob.AskDepthTotalUSD <= 0 {
		t.Fatalf("unexpected book metrics: %+v", ob)
	}
	if len(ob.TopBidWalls) == 0 || ob.TopBidWalls[0].Price != 46699 {
		t.Fatalf("expected largest bid wall at 46699, got %+v", ob.TopBidWalls)
	}
	if len(ob.TopAskWalls) == 0 || ob.TopAskWalls[0].Price != 46705 {
		t.Fatalf("expected largest ask wall at 46705, got %+v", ob.TopAskWalls)
	}

	liq, err := GetGateRecentLiquidations("BTCUSDT", 20)
	if err != nil {
		t.Fatalf("GetGateRecentLiquidations: %v", err)
	}
	if liq.LongLiqCount != 1 || liq.ShortLiqCount != 1 || liq.DominantSide != "longs_liquidated" {
		t.Fatalf("unexpected liquidation summary: %+v", liq)
	}

	hist, err := GetGateFundingHistory("BTCUSDT", 4)
	if err != nil || len(hist) != 2 || hist[0].Rate != 0.0001 {
		t.Fatalf("unexpected funding history: %+v, err=%v", hist, err)
	}

	// Huge notional exceeding total visible L2 depth must flag BookExhausted & UnfilledUSD.
	obExh, err := GetGateOrderBookSummary("BTCUSDT", 20, 50_000_000)
	if err != nil {
		t.Fatalf("GetGateOrderBookSummary exhausted check: %v", err)
	}
	if !obExh.BuyBookExhausted || obExh.BuyUnfilledUSD <= 0 {
		t.Fatalf("expected BuyBookExhausted with positive unfilled USD, got %+v", obExh)
	}
}

func TestGetGateOrderBookFailsClosedWhenContractSpecUnavailable(t *testing.T) {
	FlushGateCache()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/futures/usdt/contracts/BTC_USDT" {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"label":"INTERNAL","message":"boom"}`)
			return
		}
		fmt.Fprint(w, `{"id":1,"asks":[{"p":"50001","s":"10"}],"bids":[{"p":"50000","s":"10"}]}`)
	}))
	defer srv.Close()
	overrideGateBaseURL(t, srv)

	if _, err := GetGateOrderBookSummary("BTCUSDT", 10, 100); err == nil {
		t.Fatalf("expected fail-closed error when contract multiplier is unavailable")
	}
}
