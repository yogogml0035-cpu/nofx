package gate

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/types"
)

type gridGateMock struct {
	mu       sync.Mutex
	requests []string
	order    map[string]interface{}
	fills    []map[string]interface{}
	body     map[string]interface{}
}

func newGridGateMock() *gridGateMock {
	return &gridGateMock{
		order: map[string]interface{}{
			"id": 501, "contract": "DOGE_USDT", "size": "10", "left": "6",
			"price": "100.0", "fill_price": "100.0", "status": "open",
		},
		fills: []map[string]interface{}{{
			"id": 9001, "order_id": "501", "contract": "DOGE_USDT", "size": "4",
			"price": "100.0", "fee": "-0.04", "role": "maker", "create_time": 1730000000.25,
		}},
	}
}

func (m *gridGateMock) handler(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v4")
	m.mu.Lock()
	request := r.Method + " " + path
	if r.URL.RawQuery != "" {
		request += "?" + r.URL.RawQuery
	}
	m.requests = append(m.requests, request)
	m.mu.Unlock()

	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/futures/usdt/contracts/"):
		writeJSON(w, map[string]interface{}{
			"name": "DOGE_USDT", "quanto_multiplier": "1", "order_size_min": "1",
			"order_size_max": "10000", "market_order_size_max": "10000",
			"enable_decimal": true, "order_price_round": "0.1",
		})
	case r.Method == http.MethodPost && path == "/futures/usdt/orders":
		var body map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			writeJSON(w, map[string]interface{}{"label": "BAD_BODY", "message": err.Error()})
			return
		}
		m.mu.Lock()
		m.body = body
		m.mu.Unlock()
		writeJSON(w, m.order)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/futures/usdt/orders/"):
		writeJSON(w, m.order)
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/futures/usdt/orders/"):
		cancelled := map[string]interface{}{}
		for key, value := range m.order {
			cancelled[key] = value
		}
		cancelled["status"] = "finished"
		cancelled["finish_as"] = "cancelled"
		cancelled["left"] = "6"
		writeJSON(w, cancelled)
	case r.Method == http.MethodGet && path == "/futures/usdt/my_trades":
		writeJSON(w, m.fills)
	default:
		w.WriteHeader(http.StatusNotFound)
		writeJSON(w, map[string]interface{}{"label": "NOT_FOUND", "message": path})
	}
}

func (m *gridGateMock) snapshot() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.requests...)
}

func TestGateNativeLimitOrderAndExactPartialFillReadback(t *testing.T) {
	mock := newGridGateMock()
	gt := newLocalGateTrader(t, mock.handler)

	native, ok := any(gt).(interface {
		PlaceLimitOrder(*types.LimitOrderRequest) (*types.LimitOrderResult, error)
		CancelOrder(string, string) error
	})
	require.True(t, ok, "GateTrader must implement native GridTrader operations")
	result, err := native.PlaceLimitOrder(&types.LimitOrderRequest{
		Symbol: "DOGEUSDT", Side: "BUY", Price: 99.94, Quantity: 10,
		PostOnly: true, ClientID: "g23-0123456789abcdef0123",
	})
	require.NoError(t, err)
	assert.Equal(t, "501", result.OrderID)

	mock.mu.Lock()
	body := mock.body
	mock.mu.Unlock()
	assert.Equal(t, "DOGE_USDT", body["contract"])
	assert.Equal(t, "10", body["size"], "size is recomputed and signed in contracts")
	assert.Equal(t, "99.9", body["price"], "buy price is floored to the contract tick")
	assert.Equal(t, "poc", body["tif"], "maker-only uses Gate post-only time in force")
	text, _ := body["text"].(string)
	assert.True(t, strings.HasPrefix(text, "t-g23-"), "Grid text carries the stable client action id")
	assert.LessOrEqual(t, len(text), 30, "Gate text fits its 28-byte payload rule with t- prefix")

	reader, ok := any(gt).(interface {
		GetGridOrderStatus(string, string) (map[string]interface{}, error)
	})
	require.True(t, ok, "GateTrader must read exact fills by confirmed order id")
	status, err := reader.GetGridOrderStatus("DOGEUSDT", "501")
	require.NoError(t, err)
	assert.Equal(t, "501", status["orderId"])
	assert.Equal(t, "PARTIALLY_FILLED", status["status"])
	assert.InDelta(t, 4.0, status["executedQty"], 1e-12)
	assert.InDelta(t, 6.0, status["remainingQty"], 1e-12)
	fills, _ := status["fills"].([]map[string]interface{})
	require.Len(t, fills, 1)
	assert.Equal(t, "9001", fills[0]["tradeId"])
	assert.InDelta(t, 4.0, fills[0]["quantity"], 1e-12)
	assert.Equal(t, "4", fills[0]["rawQuantity"])
	assert.InDelta(t, -0.04, fills[0]["fee"], 1e-12)

	require.NoError(t, native.CancelOrder("DOGEUSDT", "501"))
	requests := mock.snapshot()
	deleteCount := 0
	for _, request := range requests {
		if strings.HasPrefix(request, "DELETE ") {
			deleteCount++
			assert.Equal(t, "DELETE /futures/usdt/orders/501", request)
		}
		assert.NotContains(t, request, "price_orders")
		assert.NotContains(t, request, "DELETE /futures/usdt/orders?")
	}
	assert.Equal(t, 1, deleteCount, "cancel uses exactly one confirmed order id")
}

func TestGateCancelRejectsContractMismatchWithoutAnyDelete(t *testing.T) {
	mock := newGridGateMock()
	mock.order["contract"] = "ETH_USDT"
	gt := newLocalGateTrader(t, mock.handler)
	native, ok := any(gt).(interface{ CancelOrder(string, string) error })
	require.True(t, ok)

	err := native.CancelOrder("DOGEUSDT", "501")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "belongs to ETH_USDT")
	for _, request := range mock.snapshot() {
		assert.False(t, strings.HasPrefix(request, "DELETE "), "contract mismatch must issue zero cancel")
	}
}
