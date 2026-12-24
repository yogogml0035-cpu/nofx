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

func TestGateTradeFlowPremiumIndexADLRiskAndTiers(t *testing.T) {
	FlushGateCache()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Gate-Size-Decimal") != "1" {
			t.Errorf("missing X-Gate-Size-Decimal header on %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/futures/usdt/contracts/BTC_USDT":
			fmt.Fprint(w, `{
				"name":"BTC_USDT","status":"trading","in_delisting":false,"enable_circuit_breaker":false,
				"quanto_multiplier":"0.0001","order_price_round":"0.1",
				"order_size_min":"1","order_size_max":"12000000","market_order_size_max":"500000",
				"enable_decimal":false,"order_price_deviate":"0.03","market_order_slip_ratio":"0.01",
				"leverage_min":"1","leverage_max":"200","maintenance_rate":"0.003",
				"taker_fee_rate":"0.0005","maker_fee_rate":"0.0002",
				"mark_price":"50000","index_price":"50010","last_price":"50005",
				"funding_rate":"0.0001","funding_rate_indicative":"0.00025","funding_interval":28800,"funding_next_apply":1798070400
			}`)
		case "/futures/usdt/trades":
			fmt.Fprint(w, `[
				{"id":1,"create_time_ms":"1700000010000","contract":"BTC_USDT","size":"5000","price":"50010"},
				{"id":2,"create_time_ms":"1700000015000","contract":"BTC_USDT","size":"2000","price":"50020"},
				{"id":3,"create_time_ms":"1700000020000","contract":"BTC_USDT","size":"-1000","price":"50000"}
			]`)
		case "/futures/usdt/premium_index":
			fmt.Fprint(w, `[
				{"t":1700000000,"o":"0.0001","h":"0.0002","l":"0.00005","c":"0.0001"},
				{"t":1700000300,"o":"0.0001","h":"0.0005","l":"0.0001","c":"0.00045"}
			]`)
		case "/futures/usdt/adl_risk_states":
			fmt.Fprint(w, `{"settle":"usdt","states":{"BTC_USDT":{"state":"warning","calculated_at_ms":1700000000000}}}`)
		case "/futures/usdt/risk_limit_tiers":
			fmt.Fprint(w, `[
				{"tier":1,"risk_limit":"1000000","initial_rate":"0.005","maintenance_rate":"0.003","leverage_max":"200","deduction":"0"},
				{"tier":2,"risk_limit":"5000000","initial_rate":"0.01","maintenance_rate":"0.005","leverage_max":"100","deduction":"2000"}
			]`)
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
	if detail.MaintenanceRate != 0.003 || detail.FundingRateIndicative != 0.00025 || detail.FundingIntervalSec != 28800 {
		t.Fatalf("unexpected extended contract detail: %+v", detail)
	}

	flow, err := GetGateRecentTradeFlowContext(t.Context(), "BTCUSDT", 50)
	if err != nil {
		t.Fatalf("GetGateRecentTradeFlowContext: %v", err)
	}
	if flow.TradeCount != 3 || flow.FlowSignal != "aggressive_buying" || flow.NetDeltaUSD <= 0 || flow.WindowSeconds != 10 {
		t.Fatalf("unexpected trade flow: %+v", flow)
	}

	prem, err := GetGatePremiumIndexContext(t.Context(), "BTCUSDT", "5m", 12)
	if err != nil {
		t.Fatalf("GetGatePremiumIndexContext: %v", err)
	}
	if prem.BasisTrend != "premium_expanding" || prem.LatestBasisBps <= 4.0 {
		t.Fatalf("unexpected premium index: %+v", prem)
	}

	adl, err := GetGateADLRiskStateContext(t.Context(), "BTCUSDT")
	if err != nil {
		t.Fatalf("GetGateADLRiskStateContext: %v", err)
	}
	if adl.State != "warning" {
		t.Fatalf("expected warning ADL state, got %+v", adl)
	}
	adlNormal, err := GetGateADLRiskStateContext(t.Context(), "ETHUSDT")
	if err != nil || adlNormal.State != "normal" {
		t.Fatalf("expected normal default ADL state for unlisted ETH, got %+v err=%v", adlNormal, err)
	}

	tiers, err := GetGateRiskLimitTiersContext(t.Context(), "BTCUSDT")
	if err != nil || len(tiers) != 2 {
		t.Fatalf("unexpected risk tiers: %+v err=%v", tiers, err)
	}
	tier, ok := RiskLimitTierForNotional(tiers, 2_000_000)
	if !ok || tier.Tier != 2 || tier.MaintenanceRate != 0.005 {
		t.Fatalf("expected tier 2 for $2M notional, got %+v ok=%v", tier, ok)
	}
}

func TestGateIndexConstituentsAndOfficialAnnouncements(t *testing.T) {
	FlushGateCache()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/futures/usdt/index_constituents/BTC_USDT":
			fmt.Fprint(w, `{
				"index":"BTC_USDT","time":1798000000000,
				"constituents":[
					{"exchange":"binance","price":"100000","weight":"0.25"},
					{"exchange":"okx","price":"100010","weight":"0.25"},
					{"exchange":"bybit","price":"99990","weight":"0.25"},
					{"exchange":"gate","price":"100060","weight":"0.25"}
				]
			}`)
		case "/ann/list_article":
			if r.Method != http.MethodPost {
				t.Errorf("expected POST /ann/list_article, got %s", r.Method)
			}
			fmt.Fprint(w, `{
				"code":0,
				"data":{"list":[
					{"id":101,"title":"Gate Will Delist ABCUSDT Perpetual Contract","brief":"ABC contract settlement soon","release_time":"2026-12-24 08:00:00","release_timestamp":"1798099200","url":"/announcements/article/101"},
					{"id":102,"title":"Gate 将下线 XYZ 永续合约维护通知","brief":"系统维护暂停","release_time":"2026-12-24 07:00:00","release_timestamp":"1798095600","url":"/announcements/article/102"},
					{"id":103,"title":"Gate Initial Listing for SOLV Perpetual","brief":"New SOLV/USDT market","release_time":"2026-12-24 06:00:00","release_timestamp":"1798092000","url":"https://www.gate.com/announcements/article/103"}
				]}
			}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	overrideGateBaseURL(t, srv)

	idx, err := GetGateIndexConstituentsContext(t.Context(), "BTCUSDT")
	if err != nil {
		t.Fatalf("GetGateIndexConstituentsContext: %v", err)
	}
	// Sorted prices: [99990, 100000, 100010, 100060] -> median = 100005, gate = 100060 -> +5.50 bps, max spread = 7.00 bps.
	if math.Abs(idx.GlobalMedianPrice-100005) > 1e-6 || math.Abs(idx.GatePrice-100060) > 1e-6 {
		t.Fatalf("unexpected index constituent prices: %+v", idx)
	}
	if idx.GateVsGlobalBps < 5.4 || idx.GateVsGlobalBps > 5.6 || idx.MaxSpreadBps < 6.9 || idx.MaxSpreadBps > 7.1 {
		t.Fatalf("unexpected constituent bps: %+v", idx)
	}

	anns, err := GetGateOfficialAnnouncementsContext(t.Context(), "en", 10)
	if err != nil || len(anns) != 3 {
		t.Fatalf("GetGateOfficialAnnouncementsContext: %+v err=%v", anns, err)
	}
	if anns[0].Category != "delisting" || anns[0].URL != "https://www.gate.com/announcements/article/101" {
		t.Fatalf("unexpected delisting announcement: %+v", anns[0])
	}
	if anns[1].Category != "delisting" {
		t.Fatalf("expected ZH 下线 classified as delisting, got %+v", anns[1])
	}
	if anns[2].Category != "listing" {
		t.Fatalf("expected listing category, got %+v", anns[2])
	}

	// Whole-token matching: SOL must NOT match SOLV, ABC must match ABC.
	if got := MatchGateAnnouncementsForCoin(anns, "SOLUSDT"); len(got) != 0 {
		t.Fatalf("SOL must not falsely match SOLV: %+v", got)
	}
	if got := MatchGateAnnouncementsForCoin(anns, "ABCUSDT"); len(got) != 1 || got[0].ID != 101 {
		t.Fatalf("expected ABCUSDT to match announcement 101, got %+v", got)
	}
}
