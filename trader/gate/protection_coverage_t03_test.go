package gate

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/types"
)

func ethShortTriggerOrder(id int64, amount, price string, rule int32) map[string]interface{} {
	return map[string]interface{}{
		"id": id, "id_string": strconv.FormatInt(id, 10), "order_type": "close-short-order", "status": "open",
		"initial": map[string]interface{}{
			"contract": "ETH_USDT", "size": 0, "amount": amount, "price": "0", "tif": "ioc", "is_reduce_only": true,
		},
		"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": price, "rule": rule},
	}
}

func TestPositionProtectionPartialTakeProfitRetainsObservedTrigger(t *testing.T) {
	mock := newGateMock()
	mock.mu.Lock()
	mock.positions = []map[string]interface{}{livePosition("ETH_USDT", "-128.5", "3000")}
	mock.tickerOverride = map[string]string{"ETH_USDT": "3000"}
	mock.priceOrders = []map[string]interface{}{
		ethShortTriggerOrder(901, "128.5", "3300", PriceRuleGE),
		ethShortTriggerOrder(902, "64", "2900", PriceRuleLE),
	}
	mock.mu.Unlock()
	gt := newLocalGateTrader(t, mock.handler)

	p, err := gt.PositionProtection("ETH_USDT", "SHORT")
	require.NoError(t, err)

	assert.InDelta(t, 1.285, p.PositionQuantity, 1e-9, "position_quantity")
	assert.InDelta(t, 1.285, p.StopLossCoveredQuantity, 1e-9, "SL covered quantity")
	assert.InDelta(t, 0.64, p.TakeProfitCoveredQuantity, 1e-9, "TP covered quantity")
	assert.InDelta(t, 3300.0, p.StopLoss, 1e-9, "full-coverage SL trigger price")
	assert.Zero(t, p.TakeProfit, "partial TP must not be reported as full-coverage effective take_profit")
	assert.InDelta(t, 2900.0, p.ObservedTakeProfitPrice, 1e-9, "observed partial TP trigger price must be retained separately")
	assert.InDelta(t, 0.64, p.ObservedTakeProfitQuantity, 1e-9)
	assert.Equal(t, []types.ProtectionIssue{
		{Code: "coverage_short", Params: map[string]string{"kind": "take_profit"}},
	}, p.Issues, "only TP insufficiency, never missing_stop_loss")
	assert.NotContains(t, p.Issues, types.ProtectionIssue{Code: "missing", Params: map[string]string{"kind": "stop_loss"}})

	for _, req := range mock.requests {
		method := strings.Fields(req)[0]
		assert.True(t, method == "GET", "read evaluation must not issue writes, got %s", req)
	}
}

func ethLongTriggerOrder(id int64, amount, price string, rule int32) map[string]interface{} {
	return map[string]interface{}{
		"id": id, "id_string": strconv.FormatInt(id, 10), "order_type": "close-long-order", "status": "open",
		"initial": map[string]interface{}{
			"contract": "ETH_USDT", "size": 0, "amount": amount, "price": "0", "tif": "ioc", "is_reduce_only": true,
		},
		"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": price, "rule": rule},
	}
}

func TestPositionProtectionP5BoundaryClassesAndJSON(t *testing.T) {
	runShort := func(t *testing.T, orders []map[string]interface{}) (types.PositionProtection, []string) {
		t.Helper()
		mock := newGateMock()
		mock.mu.Lock()
		mock.positions = []map[string]interface{}{livePosition("ETH_USDT", "-128.5", "3000")}
		mock.tickerOverride = map[string]string{"ETH_USDT": "3000"}
		mock.priceOrders = orders
		mock.mu.Unlock()
		gt := newLocalGateTrader(t, mock.handler)
		p, err := gt.PositionProtection("ETH_USDT", "SHORT")
		require.NoError(t, err)
		return p, mock.requests
	}

	t.Run("both sides full coverage", func(t *testing.T) {
		p, reqs := runShort(t, []map[string]interface{}{
			ethShortTriggerOrder(911, "128.5", "3300", PriceRuleGE),
			ethShortTriggerOrder(912, "128.5", "2900", PriceRuleLE),
		})
		assert.Equal(t, types.ProtectionStatusBothActive, p.Status)
		assert.True(t, p.CoverageValid)
		assert.True(t, p.Known)
		assert.InDelta(t, 1.285, p.PositionQuantity, 1e-9)
		assert.InDelta(t, 1.285, p.StopLossCoveredQuantity, 1e-9)
		assert.InDelta(t, 1.285, p.TakeProfitCoveredQuantity, 1e-9)
		assert.InDelta(t, 3300, p.ObservedStopLossPrice, 1e-9)
		assert.InDelta(t, 2900, p.ObservedTakeProfitPrice, 1e-9)
		require.NotNil(t, p.Issues)
		assert.Empty(t, p.Issues)

		raw, err := json.Marshal(p)
		require.NoError(t, err)
		body := string(raw)
		assert.Contains(t, body, `"position_quantity":1.285`)
		assert.Contains(t, body, `"stop_loss_covered_quantity":1.285`)
		assert.Contains(t, body, `"take_profit_covered_quantity":1.285`)
		assert.Contains(t, body, `"issues":[]`)
		assert.Contains(t, body, `"observed_take_profit_price":2900`)
		for _, req := range reqs {
			assert.Equal(t, "GET", strings.Fields(req)[0])
		}
	})

	t.Run("partial SL and no TP emits two independent gaps", func(t *testing.T) {
		p, _ := runShort(t, []map[string]interface{}{
			ethShortTriggerOrder(921, "64", "3300", PriceRuleGE),
		})
		assert.InDelta(t, 0.64, p.StopLossCoveredQuantity, 1e-9)
		assert.Zero(t, p.TakeProfitCoveredQuantity)
		assert.InDelta(t, 1.285, p.PositionQuantity, 1e-9)
		assert.Zero(t, p.StopLoss, "partial SL is not a full-coverage effective price")
		assert.InDelta(t, 3300, p.ObservedStopLossPrice, 1e-9, "observed partial SL price retained")
		assert.InDelta(t, 0.64, p.ObservedStopLossQuantity, 1e-9)
		assert.Zero(t, p.TakeProfit)
		assert.False(t, p.CoverageValid)
		assert.Equal(t, []types.ProtectionIssue{
			{Code: "coverage_short", Params: map[string]string{"kind": "stop_loss"}},
			{Code: "missing", Params: map[string]string{"kind": "take_profit"}},
		}, p.Issues)
	})

	t.Run("wrong-side SL price invalid not missing", func(t *testing.T) {
		p, _ := runShort(t, []map[string]interface{}{
			ethShortTriggerOrder(931, "128.5", "2900", PriceRuleGE),
			ethShortTriggerOrder(932, "128.5", "2850", PriceRuleLE),
		})
		assert.Equal(t, types.ProtectionStatusTPOnly, p.Status)
		assert.Zero(t, p.StopLoss)
		assert.InDelta(t, 2850, p.TakeProfit, 1e-9)
		assert.Contains(t, p.Reason, "wrong side of market price")
		assert.Equal(t, []types.ProtectionIssue{
			{Code: "wrong_side", Params: map[string]string{"kind": "stop_loss"}},
		}, p.Issues)
	})

	t.Run("wrong-side TP price on ETH long invalid not missing", func(t *testing.T) {
		mock := newGateMock()
		mock.mu.Lock()
		mock.positions = []map[string]interface{}{livePosition("ETH_USDT", "128.5", "3000")}
		mock.tickerOverride = map[string]string{"ETH_USDT": "3000"}
		mock.priceOrders = []map[string]interface{}{
			ethLongTriggerOrder(941, "128.5", "2900", PriceRuleLE),
			ethLongTriggerOrder(942, "128.5", "2950", PriceRuleGE),
		}
		mock.mu.Unlock()
		gt := newLocalGateTrader(t, mock.handler)
		p, err := gt.PositionProtection("ETH_USDT", "LONG")
		require.NoError(t, err)
		assert.Equal(t, types.ProtectionStatusSLOnly, p.Status)
		assert.Equal(t, []types.ProtectionIssue{
			{Code: "wrong_side", Params: map[string]string{"kind": "take_profit"}},
		}, p.Issues)
	})

	t.Run("unreadable TP quantity yields unreadable not missing", func(t *testing.T) {
		p, _ := runShort(t, []map[string]interface{}{
			ethShortTriggerOrder(951, "128.5", "3300", PriceRuleGE),
			ethShortTriggerOrder(952, "not-a-number", "2900", PriceRuleLE),
		})
		assert.Equal(t, types.ProtectionStatusUnreadable, p.Status)
		assert.False(t, p.CoverageValid)
		assert.False(t, p.Known)
		assert.InDelta(t, 1.285, p.PositionQuantity, 1e-9)
		assert.InDelta(t, 1.285, p.StopLossCoveredQuantity, 1e-9)
		assert.Zero(t, p.TakeProfitCoveredQuantity)
		assert.Equal(t, []types.ProtectionIssue{
			{Code: "unreadable_quantity", Params: map[string]string{"kind": "take_profit"}},
		}, p.Issues)
	})

	t.Run("unfetched contract spec leaves partial quantity unreadable", func(t *testing.T) {
		views := []TriggerOrderView{{
			Kind: ProtectiveTakeProfit, OrderType: "close-short-order",
			TriggerPrice: 2900, InitialSize: 64, Status: "open",
		}}
		p := evaluateEffectiveProtection(views, "SHORT", 3000, 1.285, nil)
		assert.Equal(t, types.ProtectionStatusUnreadable, p.Status)
		assert.Contains(t, p.Issues, types.ProtectionIssue{
			Code: "unreadable_quantity", Params: map[string]string{"kind": "take_profit"},
		})
	})
}
