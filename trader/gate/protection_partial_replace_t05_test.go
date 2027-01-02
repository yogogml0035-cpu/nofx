package gate

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/types"
)

func t05ShortTrigger(id int64, price, amount string, fullClose bool, rule int32) map[string]interface{} {
	initial := map[string]interface{}{
		"contract": "ETH_USDT", "size": 0, "price": "0", "tif": "ioc",
	}
	if fullClose {
		initial["close"] = true
	} else {
		initial["amount"] = amount
	}
	idStr := strconv.FormatInt(id, 10)
	return map[string]interface{}{
		"id": id, "id_string": idStr, "order_type": "close-short-order", "status": "open",
		"initial": initial,
		"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": price, "rule": rule},
	}
}

func countAmendRequests(reqs []string) int {
	n := 0
	for _, r := range reqs {
		if strings.HasPrefix(r, "PUT /futures/usdt/price_orders/amend/") {
			n++
		}
	}
	return n
}

func indexOfRequest(reqs []string, want string) int {
	for i, r := range reqs {
		if strings.HasPrefix(r, want) {
			return i
		}
	}
	return -1
}

func TestT05UpdateProtectionPartialTPSkipsAmendAndReplacesFull(t *testing.T) {
	mock := newGateMock()
	mock.mu.Lock()
	mock.tickerOverride = map[string]string{"ETH_USDT": "3000"}
	mock.positions = []map[string]interface{}{
		{"contract": "ETH_USDT", "size": "-128.5", "entry_price": "3050", "mark_price": "3000", "mode": "single", "pos_margin_mode": "cross", "lever": "5", "user": 58001},
	}
	mock.priceOrders = []map[string]interface{}{
		t05ShortTrigger(801, "3100", "128.5", true, PriceRuleGE),
		t05ShortTrigger(802, "2900", "64", false, PriceRuleLE),
	}
	mock.mu.Unlock()
	gt := newLocalGateTrader(t, mock.handler)

	before, err := gt.PositionProtection("ETHUSDT", "short")
	require.NoError(t, err)
	require.Equal(t, types.ProtectionStatusSLOnly, before.Status)
	assert.Equal(t, 2900.0, before.ObservedTakeProfitPrice)
	assert.InDelta(t, 0.64, before.TakeProfitCoveredQuantity, 1e-9)
	assert.InDelta(t, 1.285, before.PositionQuantity, 1e-9)

	res, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "ETHUSDT", Side: "short", Kind: types.ProtectionTakeProfit,
		Price: 2880, Principal: 2000, MaxLossPercent: 2,
	})
	require.NoError(t, err, "partial TP update must succeed via cancel-partial + full replace")

	mock.mu.Lock()
	reqs := append([]string(nil), mock.requests...)
	mock.mu.Unlock()
	assert.Zero(t, countAmendRequests(reqs), "partial TP coverage must SKIP amendProtection: requests=%v", reqs)
	cancelIdx := indexOfRequest(reqs, "DELETE /futures/usdt/price_orders/802")
	postIdx := indexOfRequest(reqs, "POST /futures/usdt/price_orders")
	require.GreaterOrEqual(t, cancelIdx, 0, "partial TP order 802 must be cancelled: %v", reqs)
	require.GreaterOrEqual(t, postIdx, 0, "full replacement TP order must be placed: %v", reqs)
	assert.Less(t, cancelIdx, postIdx, "cancel partial orders before placing full replacement")
	assert.Equal(t, -1, indexOfRequest(reqs, "DELETE /futures/usdt/price_orders/801"), "valid SL order 801 must not be cancelled")

	assert.Equal(t, 2900.0, res.OldPrice, "OldPrice reports observed partial trigger price 2900")
	assert.Contains(t, res.ReplacedOrderIDs, "802")
	assert.NotContains(t, res.ReplacedOrderIDs, "801")
	assert.Equal(t, "cancel_all_partial_and_replace_full", res.ProtectionImpact)
	assert.Equal(t, "applied", res.Status)

	after, err := gt.PositionProtection("ETHUSDT", "short")
	require.NoError(t, err)
	assert.Equal(t, types.ProtectionStatusBothActive, after.Status, "both SL and TP must be effective full coverage after replacement: %+v", after)
	assert.Equal(t, 3100.0, after.StopLoss)
	assert.Equal(t, 2880.0, after.TakeProfit)
	assert.GreaterOrEqual(t, after.TakeProfitCoveredQuantity, after.PositionQuantity*0.999999)
}

func TestT05UpdateProtectionPartialSLSkipsAmendKeepsFullTP(t *testing.T) {
	mock := newGateMock()
	mock.mu.Lock()
	mock.tickerOverride = map[string]string{"ETH_USDT": "3000"}
	mock.positions = []map[string]interface{}{
		{"contract": "ETH_USDT", "size": "-128.5", "entry_price": "3100", "mark_price": "3000", "mode": "single", "pos_margin_mode": "cross", "lever": "5", "user": 58001},
	}
	mock.priceOrders = []map[string]interface{}{
		t05ShortTrigger(803, "3105", "64", false, PriceRuleGE),
		t05ShortTrigger(804, "2900", "128.5", true, PriceRuleLE),
	}
	mock.mu.Unlock()
	gt := newLocalGateTrader(t, mock.handler)

	res, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "ETHUSDT", Side: "short", Kind: types.ProtectionStopLoss,
		Price: 3070, Principal: 2000, MaxLossPercent: 2,
	})
	require.NoError(t, err)

	mock.mu.Lock()
	reqs := append([]string(nil), mock.requests...)
	mock.mu.Unlock()
	assert.Zero(t, countAmendRequests(reqs), "partial SL coverage must SKIP amendProtection: %v", reqs)
	assert.Equal(t, "cancel_all_partial_and_replace_full", res.ProtectionImpact)
	assert.Equal(t, 3105.0, res.OldPrice)
	assert.Contains(t, res.ReplacedOrderIDs, "803")
	assert.NotContains(t, res.ReplacedOrderIDs, "804")
	assert.Equal(t, -1, indexOfRequest(reqs, "DELETE /futures/usdt/price_orders/804"), "valid full TP must not be cancelled")

	after, err := gt.PositionProtection("ETHUSDT", "short")
	require.NoError(t, err)
	assert.Equal(t, types.ProtectionStatusBothActive, after.Status, "protection: %+v", after)
	assert.Equal(t, 3070.0, after.StopLoss)
	assert.Equal(t, 2900.0, after.TakeProfit)
}

func TestT05UpdateProtectionFullCoverageStillAmends(t *testing.T) {
	mock := newGateMock()
	mock.mu.Lock()
	mock.tickerOverride = map[string]string{"ETH_USDT": "3000"}
	mock.positions = []map[string]interface{}{
		{"contract": "ETH_USDT", "size": "-128.5", "entry_price": "3050", "mark_price": "3000", "mode": "single", "pos_margin_mode": "cross", "lever": "5", "user": 58001},
	}
	mock.priceOrders = []map[string]interface{}{
		t05ShortTrigger(805, "3100", "128.5", true, PriceRuleGE),
		t05ShortTrigger(806, "2900", "128.5", true, PriceRuleLE),
	}
	mock.mu.Unlock()
	gt := newLocalGateTrader(t, mock.handler)

	res, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "ETHUSDT", Side: "short", Kind: types.ProtectionTakeProfit,
		Price: 2880, Principal: 2000, MaxLossPercent: 2,
	})
	require.NoError(t, err)

	mock.mu.Lock()
	reqs := append([]string(nil), mock.requests...)
	mock.mu.Unlock()
	assert.Equal(t, 1, countAmendRequests(reqs), "full-coverage TP still uses amend path: %v", reqs)
	assert.Equal(t, -1, indexOfRequest(reqs, "DELETE /futures/usdt/price_orders/806"))
	assert.NotEqual(t, "cancel_all_partial_and_replace_full", res.ProtectionImpact)
	assert.Equal(t, "806", res.EffectiveOrderID)
}
