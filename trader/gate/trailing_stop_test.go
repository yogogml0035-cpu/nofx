package gate

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/gate/gateapi-go/v7"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/types"
)

type trailMockServer struct {
	mu             sync.Mutex
	positions      []map[string]interface{}
	priceOrders    []map[string]interface{}
	trailOrders    []map[string]interface{}
	createdPayload map[string]interface{}
	stoppedIDs     []int64
	nextTrailID    int64
	feeResp        string
	feeCalls       int
}

func newTrailMockServer() *trailMockServer {
	return &trailMockServer{
		nextTrailID: 7001,
		positions:   []map[string]interface{}{livePosition("BTC_USDT", "20", "100000")},
		priceOrders: []map[string]interface{}{
			{
				"id": 9001, "status": "open", "order_type": "close-long-position",
				"initial": map[string]interface{}{"contract": "BTC_USDT", "size": 0, "amount": "0", "close": false, "is_reduce_only": true, "price": "0", "tif": "ioc"},
				"trigger": map[string]interface{}{"price": "98000", "rule": 2, "price_type": 1},
			},
			{
				"id": 9002, "status": "open", "order_type": "close-long-position",
				"initial": map[string]interface{}{"contract": "BTC_USDT", "size": 0, "amount": "0", "close": false, "is_reduce_only": true, "price": "0", "tif": "ioc"},
				"trigger": map[string]interface{}{"price": "106000", "rule": 1, "price_type": 1},
			},
		},
		feeResp: `{"BTC_USDT":{"taker_fee":"0.00045","maker_fee":"0.00015"}}`,
	}
}

func (m *trailMockServer) handler(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	switch r.URL.Path {
	case "/futures/usdt/contracts/BTC_USDT":
		_, _ = fmt.Fprint(w, `{"name":"BTC_USDT","quanto_multiplier":"0.0001","order_size_min":"1","order_size_max":"1000000","order_price_round":"0.1","status":"trading","taker_fee_rate":"0.0005","maker_fee_rate":"0.0002"}`)
	case "/futures/usdt/tickers":
		_, _ = fmt.Fprint(w, `[{"contract":"BTC_USDT","last":"101500","highest_bid":"101499","lowest_ask":"101501","mark_price":"101500"}]`)
	case "/futures/usdt/positions":
		_ = json.NewEncoder(w).Encode(m.positions)
	case "/futures/usdt/price_orders":
		_ = json.NewEncoder(w).Encode(m.priceOrders)
	case "/futures/usdt/fee":
		m.feeCalls++
		_, _ = fmt.Fprint(w, m.feeResp)
	case "/futures/usdt/autoorder/v1/trail/list":
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"code":    0,
			"message": "ok",
			"data":    map[string]interface{}{"orders": m.trailOrders},
		})
	case "/futures/usdt/autoorder/v1/trail/create":
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.createdPayload = body
		id := fmt.Sprintf("%d", m.nextTrailID)
		m.nextTrailID++
		m.trailOrders = append(m.trailOrders, map[string]interface{}{
			"id":               id,
			"contract":         body["contract"],
			"amount":           body["amount"],
			"activation_price": body["activation_price"],
			"is_gte":           body["is_gte"],
			"price_type":       body["price_type"],
			"price_offset":     body["price_offset"],
			"reduce_only":      body["reduce_only"],
			"position_related": body["position_related"],
			"text":             body["text"],
			"status":           "open",
		})
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"code":    0,
			"message": "ok",
			"data":    map[string]interface{}{"id": id},
		})
	case "/futures/usdt/autoorder/v1/trail/stop":
		var body struct {
			ID int64 `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.stoppedIDs = append(m.stoppedIDs, body.ID)
		idStr := fmt.Sprintf("%d", body.ID)
		kept := m.trailOrders[:0]
		for _, o := range m.trailOrders {
			if o["id"] != idStr {
				kept = append(kept, o)
			}
		}
		m.trailOrders = kept
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"code":    0,
			"message": "ok",
			"data":    map[string]interface{}{"order": map[string]interface{}{"id": idStr}},
		})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func newTrailTestTrader(t *testing.T, m *trailMockServer) *GateTrader {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(m.handler))
	t.Cleanup(srv.Close)
	gt := NewGateTrader("k", "s")
	cfg := gateapi.NewConfiguration()
	cfg.BasePath = srv.URL
	cfg.HTTPClient = srv.Client()
	gt.client = gateapi.NewAPIClient(cfg)
	return gt
}

func TestTrailingStopLifecyclePreservesHardSLAndUsesMarkPriceType3(t *testing.T) {
	m := newTrailMockServer()
	// Pre-populate one manual user trail order (different text) and one prior NOFX trail order.
	m.trailOrders = []map[string]interface{}{
		{"id": "6001", "contract": "BTC_USDT", "amount": "-20", "price_offset": "1.2%", "price_type": 3, "is_gte": true, "text": trailStopText, "status": "open"},
		{"id": "6002", "contract": "BTC_USDT", "amount": "-20", "price_offset": "2.0%", "price_type": 3, "is_gte": true, "text": "t-user-manual", "status": "open"},
	}
	gt := newTrailTestTrader(t, m)

	res, err := gt.SetTrailingStop(types.TrailingStopRequest{
		Symbol:          "BTCUSDT",
		Side:            "long",
		CallbackPercent: 0.8,
		ActivationPrice: 102000.04,
		PriceType:       "", // default must map to Gate trail enum 3 (mark price)
	})
	require.NoError(t, err)
	assert.Equal(t, "7001", res.OrderID)
	assert.Equal(t, "0.8%", res.CallbackText)
	assert.Equal(t, "mark", res.PriceType)
	assert.Equal(t, []string{"6001"}, res.ReplacedIDs, "must replace old NOFX trail only, leaving user manual trail untouched")
	assert.InDelta(t, 102000.1, res.ActivationPrice, 1e-6, "LONG activation must align upward to 0.1 tick")

	m.mu.Lock()
	payload := m.createdPayload
	stopped := append([]int64(nil), m.stoppedIDs...)
	m.mu.Unlock()

	assert.Equal(t, []int64{6001}, stopped)
	assert.Equal(t, "BTC_USDT", payload["contract"])
	assert.Equal(t, "-20", payload["amount"], "LONG close trail must send negative contract amount")
	assert.Equal(t, true, payload["is_gte"], "LONG trail activates when price >= activation")
	assert.Equal(t, float64(3), payload["price_type"], "CRITICAL: Gate trail mark price enum is 3 (not 1)")
	assert.Equal(t, "0.8%", payload["price_offset"])
	assert.Equal(t, true, payload["reduce_only"])
	assert.Equal(t, true, payload["position_related"])
	assert.Equal(t, trailStopText, payload["text"])

	// List must return both active trail orders (user's 6002 + new 7001).
	listed, err := gt.ListTrailingStops("BTCUSDT")
	require.NoError(t, err)
	require.Len(t, listed, 2)

	// CancelTrailingStop must cancel only 7001 (t-nofx-trail) and leave manual 6002 alone.
	cancelled, err := gt.CancelTrailingStop("BTCUSDT", "long")
	require.NoError(t, err)
	assert.Equal(t, []string{"7001"}, cancelled)

	listedAfter, err := gt.ListTrailingStops("BTCUSDT")
	require.NoError(t, err)
	require.Len(t, listedAfter, 1)
	assert.Equal(t, "6002", listedAfter[0].OrderID)
}

func TestTrailingStopRefusesWithoutActiveHardSLAndRejectsInvalidInputs(t *testing.T) {
	t.Run("missing hard SL refuses to arm trailing stop", func(t *testing.T) {
		m := newTrailMockServer()
		m.priceOrders = nil // no hard SL/TP
		gt := newTrailTestTrader(t, m)

		_, err := gt.SetTrailingStop(types.TrailingStopRequest{
			Symbol: "BTCUSDT", Side: "long", CallbackPercent: 1.0,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "active hard stop loss")
	})

	t.Run("out-of-range callback percent rejected", func(t *testing.T) {
		m := newTrailMockServer()
		gt := newTrailTestTrader(t, m)

		_, err := gt.SetTrailingStop(types.TrailingStopRequest{
			Symbol: "BTCUSDT", Side: "long", CallbackPercent: 0.05,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "callback_percent")
	})

	t.Run("activation below hard SL rejected for LONG", func(t *testing.T) {
		m := newTrailMockServer()
		gt := newTrailTestTrader(t, m)

		_, err := gt.SetTrailingStop(types.TrailingStopRequest{
			Symbol: "BTCUSDT", Side: "long", CallbackPercent: 1.0, ActivationPrice: 97000,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "above active hard stop loss")
	})

	t.Run("short trailing stop sends positive amount and is_gte=false", func(t *testing.T) {
		m := newTrailMockServer()
		m.positions = []map[string]interface{}{livePosition("BTC_USDT", "-15", "102000")}
		m.priceOrders = []map[string]interface{}{
			{
				"id": 9101, "status": "open", "order_type": "close-short-position",
				"initial": map[string]interface{}{"contract": "BTC_USDT", "size": 0, "amount": "0", "close": false, "is_reduce_only": true, "price": "0", "tif": "ioc"},
				"trigger": map[string]interface{}{"price": "104000", "rule": 1, "price_type": 1},
			},
		}
		gt := newTrailTestTrader(t, m)

		res, err := gt.SetTrailingStop(types.TrailingStopRequest{
			Symbol: "BTCUSDT", Side: "short", CallbackPercent: 1.2, ActivationPrice: 100500, PriceType: "last",
		})
		require.NoError(t, err)
		assert.Equal(t, "short", res.Side)
		assert.Equal(t, "last", res.PriceType)

		m.mu.Lock()
		payload := m.createdPayload
		m.mu.Unlock()
		assert.Equal(t, "15", payload["amount"], "SHORT close trail must send positive contract amount")
		isGte, _ := payload["is_gte"].(bool)
		assert.False(t, isGte, "SHORT trail activates when price <= activation (false/omitted)")
		assert.Equal(t, float64(1), payload["price_type"], "last price maps to enum 1")
	})
}

func TestGetContractFeeCachesLiveAccountFee(t *testing.T) {
	m := newTrailMockServer()
	gt := newTrailTestTrader(t, m)

	taker1, maker1, err := gt.GetContractFee("BTCUSDT")
	require.NoError(t, err)
	assert.InDelta(t, 0.00045, taker1, 1e-9)
	assert.InDelta(t, 0.00015, maker1, 1e-9)

	// Second call must hit cache (feeCalls remains 1).
	taker2, maker2, err := gt.GetContractFee("BTC_USDT")
	require.NoError(t, err)
	assert.InDelta(t, 0.00045, taker2, 1e-9)
	assert.InDelta(t, 0.00015, maker2, 1e-9)

	m.mu.Lock()
	calls := m.feeCalls
	m.mu.Unlock()
	assert.Equal(t, 1, calls, "fee endpoint must be cached across repeated calls")
}
