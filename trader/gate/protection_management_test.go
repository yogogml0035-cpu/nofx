package gate

// 止损止盈管理（保护读取与撤旧建新改单）的单元测试。httptest 服务按 Gate 线上格式响应：
// 未触发条件单列表、持仓条目、条件单创建与撤销；价格步长来自合约的 order_price_round。
// 真实写操作与线上形态的证据放在 scratch/ 目录，不进单元测试。

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/types"
)

// protectionMock 一组合法的多头持仓与随单保护单（DOGE：17 张 × 10 币，入场 0.56）
func protectionMock(t *testing.T) (*gateMock, *GateTrader) {
	t.Helper()
	mock := newGateMock()
	mock.mu.Lock()
	mock.positions = []map[string]interface{}{livePosition("DOGE_USDT", "17", "0.56")}
	mock.priceOrders = []map[string]interface{}{
		positionLevelTriggerOrder(551, "DOGE_USDT", "LONG", "SL"),
		positionLevelTriggerOrder(552, "DOGE_USDT", "LONG", "TP"),
	}
	mock.mu.Unlock()
	return mock, newLocalGateTrader(t, mock.handler)
}

func (m *gateMock) priceOrdersSnapshot(t *testing.T) []map[string]interface{} {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]map[string]interface{}(nil), m.priceOrders...)
}

func (m *gateMock) lastPriceOrderBody(t *testing.T) map[string]interface{} {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	require.NotEmpty(t, m.priceOrderBodies, "no trigger order submitted")
	return m.priceOrderBodies[len(m.priceOrderBodies)-1]
}

func TestPositionProtectionReadsEffectiveOrders(t *testing.T) {
	cases := []struct {
		name           string
		orders         func(m *gateMock)
		wantSL, wantTP float64
		wantSLActions  int
		wantTPActions  int
		wantKnown      bool
		wantReason     string
	}{
		{
			name: "合格的一对",
			orders: func(m *gateMock) {
				m.attachAttachedTriggers("DOGE_USDT", "17", "0.48", "0.65", 1)
			},
			wantSL: 0.48, wantTP: 0.65, wantSLActions: 1, wantTPActions: 1, wantKnown: true,
		},
		{
			name: "同类多条取距现价最近（最先触发）",
			orders: func(m *gateMock) {
				m.priceOrders = []map[string]interface{}{
					positionLevelTriggerOrder(551, "DOGE_USDT", "LONG", "SL"),
					positionLevelTriggerOrder(552, "DOGE_USDT", "LONG", "TP"),
				}
			},
			// positionLevelTriggerOrder 的止损价 0.48；再接一条更近的止损
			wantSL: 0.52, wantTP: 0.65, wantSLActions: 2, wantTPActions: 1, wantKnown: true,
		},
		{
			name: "缺止盈",
			orders: func(m *gateMock) {
				m.priceOrders = []map[string]interface{}{positionLevelTriggerOrder(551, "DOGE_USDT", "LONG", "SL")}
			},
			wantSL: 0.48, wantSLActions: 1, wantKnown: false, wantReason: "no open take-profit",
		},
		{
			name:       "两者都缺",
			orders:     func(m *gateMock) {},
			wantKnown:  false,
			wantReason: "no open stop-loss or take-profit",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mock := newGateMock()
			mock.mu.Lock()
			mock.priceOrders = nil
			c.orders(mock)
			if c.name == "同类多条取距现价最近（最先触发）" {
				// 更近的止损：0.52
				mock.priceOrders = append(mock.priceOrders, map[string]interface{}{
					"id": 554, "order_type": "close-long-position", "status": "open",
					"initial": map[string]interface{}{"contract": "DOGE_USDT", "size": 0, "price": "0", "close": true, "tif": "ioc"},
					"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": "0.52", "rule": PriceRuleLE},
				})
			}
			mock.mu.Unlock()
			gt := newLocalGateTrader(t, mock.handler)

			protection, err := gt.PositionProtection("DOGEUSDT", "LONG")
			require.NoError(t, err)
			assert.InDelta(t, c.wantSL, protection.StopLoss, 1e-9)
			assert.InDelta(t, c.wantTP, protection.TakeProfit, 1e-9)
			assert.Equal(t, c.wantSLActions, protection.StopLossOrders)
			assert.Equal(t, c.wantTPActions, protection.TakeProfitOrders)
			assert.Equal(t, c.wantKnown, protection.Known)
			if !c.wantKnown {
				assert.Contains(t, protection.Reason, c.wantReason)
			}
		})
	}
}

func TestPositionProtectionShortSide(t *testing.T) {
	mock := newGateMock()
	mock.mu.Lock()
	mock.positions = []map[string]interface{}{livePosition("DOGE_USDT", "-17", "0.56")}
	// 空头：止损在上（0.65，rule 1）、止盈在下（0.48，rule 2）
	shortOrder := func(id int64, price string, rule int32) map[string]interface{} {
		return map[string]interface{}{
			"id": id, "order_type": "close-short-position", "status": "open",
			"initial": map[string]interface{}{"contract": "DOGE_USDT", "size": 0, "price": "0", "close": true, "tif": "ioc"},
			"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": price, "rule": rule},
		}
	}
	mock.priceOrders = []map[string]interface{}{
		shortOrder(551, "0.65", PriceRuleGE),
		shortOrder(552, "0.48", PriceRuleLE),
	}
	mock.mu.Unlock()
	gt := newLocalGateTrader(t, mock.handler)

	protection, err := gt.PositionProtection("DOGE_USDT", "SHORT")
	require.NoError(t, err)
	assert.True(t, protection.Known)
	assert.Equal(t, types.ProtectionStatusBothActive, protection.Status)
	assert.True(t, protection.CoverageValid)
	assert.InDelta(t, 0.65, protection.StopLoss, 1e-9, "空头止损在上")
	assert.InDelta(t, 0.48, protection.TakeProfit, 1e-9, "空头止盈在下")
}

func TestPositionProtectionCoverageAndWrongSideMatrix(t *testing.T) {
	t.Run("tp_only missing stop loss", func(t *testing.T) {
		mock := newGateMock()
		mock.mu.Lock()
		mock.positions = []map[string]interface{}{livePosition("DOGE_USDT", "17", "0.56")}
		mock.priceOrders = []map[string]interface{}{positionLevelTriggerOrder(552, "DOGE_USDT", "LONG", "TP")}
		mock.mu.Unlock()
		gt := newLocalGateTrader(t, mock.handler)

		p, err := gt.PositionProtection("DOGE_USDT", "LONG")
		require.NoError(t, err)
		assert.Equal(t, types.ProtectionStatusTPOnly, p.Status)
		assert.False(t, p.Known)
		assert.False(t, p.CoverageValid)
		assert.Zero(t, p.StopLoss)
		assert.InDelta(t, 0.65, p.TakeProfit, 1e-9)
	})

	t.Run("sl_only missing take profit", func(t *testing.T) {
		mock := newGateMock()
		mock.mu.Lock()
		mock.positions = []map[string]interface{}{livePosition("DOGE_USDT", "17", "0.56")}
		mock.priceOrders = []map[string]interface{}{positionLevelTriggerOrder(551, "DOGE_USDT", "LONG", "SL")}
		mock.mu.Unlock()
		gt := newLocalGateTrader(t, mock.handler)

		p, err := gt.PositionProtection("DOGE_USDT", "LONG")
		require.NoError(t, err)
		assert.Equal(t, types.ProtectionStatusSLOnly, p.Status)
		assert.False(t, p.Known)
		assert.False(t, p.CoverageValid)
		assert.InDelta(t, 0.48, p.StopLoss, 1e-9)
		assert.Zero(t, p.TakeProfit)
	})

	t.Run("insufficient stop-loss quantity coverage yields tp_only", func(t *testing.T) {
		mock := newGateMock()
		mock.mu.Lock()
		mock.positions = []map[string]interface{}{livePosition("DOGE_USDT", "17", "0.56")}
		mock.priceOrders = []map[string]interface{}{
			{
				"id": 601, "order_type": "close-long-order", "status": "open",
				"initial": map[string]interface{}{"contract": "DOGE_USDT", "size": -5, "price": "0", "tif": "ioc"},
				"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": "0.48", "rule": PriceRuleLE},
			},
			positionLevelTriggerOrder(552, "DOGE_USDT", "LONG", "TP"),
		}
		mock.mu.Unlock()
		gt := newLocalGateTrader(t, mock.handler)

		p, err := gt.PositionProtection("DOGE_USDT", "LONG")
		require.NoError(t, err)
		assert.Equal(t, types.ProtectionStatusTPOnly, p.Status)
		assert.False(t, p.CoverageValid)
		assert.Contains(t, p.Reason, "stop-loss quantity coverage")
		assert.Zero(t, p.StopLoss)
	})

	t.Run("wrong-side trigger price is excluded", func(t *testing.T) {
		mock := newGateMock()
		mock.mu.Lock()
		mock.positions = []map[string]interface{}{livePosition("DOGE_USDT", "17", "0.56")}
		// LONG stop-loss at 0.70 (above market 0.56) is invalid
		mock.priceOrders = []map[string]interface{}{
			{
				"id": 602, "order_type": "close-long-position", "status": "open",
				"initial": map[string]interface{}{"contract": "DOGE_USDT", "size": 0, "price": "0", "close": true, "tif": "ioc"},
				"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": "0.70", "rule": PriceRuleLE},
			},
			positionLevelTriggerOrder(552, "DOGE_USDT", "LONG", "TP"),
		}
		mock.mu.Unlock()
		gt := newLocalGateTrader(t, mock.handler)

		p, err := gt.PositionProtection("DOGE_USDT", "LONG")
		require.NoError(t, err)
		assert.Equal(t, types.ProtectionStatusTPOnly, p.Status)
		assert.Contains(t, p.Reason, "wrong side of market price")
		assert.Zero(t, p.StopLoss)
	})

	t.Run("opposite-direction orders do not satisfy coverage", func(t *testing.T) {
		mock := newGateMock()
		mock.mu.Lock()
		mock.positions = []map[string]interface{}{livePosition("DOGE_USDT", "17", "0.56")}
		mock.priceOrders = []map[string]interface{}{
			positionLevelTriggerOrder(701, "DOGE_USDT", "SHORT", "SL"),
			positionLevelTriggerOrder(702, "DOGE_USDT", "SHORT", "TP"),
		}
		mock.mu.Unlock()
		gt := newLocalGateTrader(t, mock.handler)

		p, err := gt.PositionProtection("DOGE_USDT", "LONG")
		require.NoError(t, err)
		assert.Equal(t, types.ProtectionStatusMissing, p.Status)
		assert.False(t, p.CoverageValid)
	})
}

func TestUpdateProtectionStopLoss(t *testing.T) {
	mock, gt := protectionMock(t)

	// 0.56 → 止损 0.55：数量 170 × 距离 0.01 = 1.7 USDT ≤ 本金 100 的 2%
	result, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGEUSDT", Side: "long", Kind: types.ProtectionStopLoss,
		Price: 0.55, Principal: 100, MaxLossPercent: 2,
	})
	require.NoError(t, err)

	body := mock.lastPriceOrderBody(t)
	assert.Equal(t, "0.55", body["trigger_price"], "同 ID amend 只提交新触发价（原保护单身份不变）")

	assert.Equal(t, "551", result.OrderID)
	assert.Equal(t, "551", result.RequestedOrderID)
	assert.Equal(t, "551", result.EffectiveOrderID)
	assert.Equal(t, "applied", result.Status)
	assert.InDelta(t, 0.48, result.OldPrice, 1e-9)
	assert.InDelta(t, 0.55, result.NewPrice, 1e-9)
	assert.Empty(t, result.ReplacedOrderIDs, "同 ID 恢复不得撤掉实际有效单")

	orders := mock.priceOrdersSnapshot(t)
	ids := map[int64]bool{}
	for _, order := range orders {
		if id, ok := order["id"].(int64); ok {
			ids[id] = true
		}
	}
	assert.True(t, ids[552], "止盈单不受影响")
	assert.True(t, ids[551], "原止损单以其身份继续生效")
	assert.False(t, ids[700001], "未新建第二张止损单")
	for _, request := range mock.requestsSnapshot(t) {
		assert.NotContains(t, request, "DELETE /futures/usdt/price_orders", "amend 成功时不得撤单")
	}
}

func TestUpdateProtectionTakeProfitMovesAwayFromPrice(t *testing.T) {
	mock, gt := protectionMock(t)

	// 止盈从 0.65 向上移（不更近）；同 ID amend 成功，不撤单
	result, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionTakeProfit,
		Price: 0.67, Principal: 100, MaxLossPercent: 2,
	})
	if err != nil {
		t.Fatalf("update error: %v; requests=%v", err, mock.requestsSnapshot(t))
	}
	assert.InDelta(t, 0.65, result.OldPrice, 1e-9)
	assert.Equal(t, "applied", result.Status)
	assert.Equal(t, "552", result.EffectiveOrderID, "同 ID 恢复：继续使用原保护单身份")
	body := mock.lastPriceOrderBody(t)
	triggerPrice, _ := body["trigger_price"].(string)
	assert.Equal(t, "0.67", triggerPrice, "amend 只带触发价")
	orders := mock.priceOrdersSnapshot(t)
	assert.Len(t, orders, 2, "amend 不撤旧单、不新增单")
	assert.Empty(t, result.ReplacedOrderIDs)
	assert.Contains(t, mock.requestsSnapshot(t), "PUT /futures/usdt/price_orders/amend/552")
}

func TestUpdateProtectionRejectsRiskWidening(t *testing.T) {
	cases := []struct {
		name    string
		req     types.ProtectionUpdateRequest
		wantErr string
	}{
		{
			name: "多头止损放宽被拒",
			req: types.ProtectionUpdateRequest{Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionStopLoss,
				Price: 0.47, Principal: 100, MaxLossPercent: 2},
			wantErr: "loosen the effective stop",
		},
		{
			name: "多头止盈更近被拒",
			req: types.ProtectionUpdateRequest{Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionTakeProfit,
				Price: 0.62, Principal: 100, MaxLossPercent: 2},
			wantErr: "move closer",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mock, gt := protectionMock(t)
			_, err := gt.UpdateProtection(c.req)
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.wantErr)
			assert.Empty(t, mock.priceOrderBodies, "被拒绝的改单不得发出任何条件单请求")
			assert.Len(t, mock.priceOrdersSnapshot(t), 2, "原保护保持")
		})
	}
}

func TestUpdateProtectionSamePriceIsNoChange(t *testing.T) {
	mock, gt := protectionMock(t)

	result, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionStopLoss,
		Price: 0.48, Principal: 100, MaxLossPercent: 2,
	})
	if err != nil {
		t.Fatalf("update error: %v", err)
	}
	assert.True(t, result.NoChange)
	assert.Equal(t, "unchanged", result.Status)
	assert.Equal(t, "551", result.EffectiveOrderID)
	assert.Empty(t, mock.priceOrderBodies, "无需修改时不得改单")
	for _, request := range mock.requestsSnapshot(t) {
		assert.NotContains(t, request, "DELETE /futures/usdt/price_orders", "无需修改时不得撤单")
	}
}

func TestUpdateProtectionEmptyAmendIDConvergesToOriginal(t *testing.T) {
	mock, gt := protectionMock(t)
	mock.mu.Lock()
	mock.omitAmendID = true
	mock.mu.Unlock()

	result, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionStopLoss,
		Price: 0.55, Principal: 100, MaxLossPercent: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, "", result.GatewayOrderID, "响应无 ID 时如实留空，不把入参当结果")
	assert.Equal(t, "551", result.EffectiveOrderID, "按原 ID 回读收敛实际生效身份")
}

func TestUpdateProtectionUnknownResultFallsBackControlled(t *testing.T) {
	// amend 返回成功但列表价格不变：回读不通过 -> 按受控顺序撤旧建新，最终以回读为准。
	mock, gt := protectionMock(t)
	mock.mu.Lock()
	mock.amendIneffective = true
	mock.mu.Unlock()

	result, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionStopLoss,
		Price: 0.55, Principal: 100, MaxLossPercent: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, "applied", result.Status)
	assert.NotEmpty(t, result.EffectiveOrderID)
	assert.Contains(t, result.ReplacedOrderIDs, "551")
	orders := mock.priceOrdersSnapshot(t)
	assert.Len(t, orders, 2, "旧止损被替换，止盈保持")
}

func TestUpdateProtectionRestoresOnFailures(t *testing.T) {
	t.Run("新价创建被拒：撤旧后按原价恢复", func(t *testing.T) {
		mock, gt := protectionMock(t)
		mock.mu.Lock()
		mock.amendPriceOrderFail = &gateAPIFailure{status: 400, label: "APIOrderNotSupportUpdateTouchOrder", message: "amend unsupported"}
		mock.priceOrderFailAtPrice = "0.55"
		mock.mu.Unlock()

		_, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
			Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionStopLoss,
			Price: 0.55, Principal: 100, MaxLossPercent: 2,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "INVALID_PARAM_VALUE")
		orders := mock.priceOrdersSnapshot(t)
		require.Len(t, orders, 2, "止损与止盈都保持有效")
		var slPrice string
		for _, order := range orders {
			if id, _ := order["id"].(int64); id != 552 {
				if trigger, ok := order["trigger"].(map[string]interface{}); ok {
					slPrice, _ = trigger["price"].(string)
					assert.NotEqual(t, "0", slPrice)
				}
			}
		}
		assert.Equal(t, "0.48", slPrice, "恢复旧止损价")
	})

	t.Run("新单未出现在列表：撤新并按原价恢复", func(t *testing.T) {
		mock, gt := protectionMock(t)
		mock.mu.Lock()
		mock.amendPriceOrderFail = &gateAPIFailure{status: 404, label: "NOT_FOUND", message: "no amend route"}
		mock.omitPlacedPriceAtPrice = "0.55"
		mock.mu.Unlock()

		_, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
			Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionStopLoss,
			Price: 0.55, Principal: 100, MaxLossPercent: 2,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not visible in the open trigger order list")
		orders := mock.priceOrdersSnapshot(t)
		require.Len(t, orders, 2, "旧止损与止盈仍在（旧价恢复）")
	})

	t.Run("撤旧单失败：保护连续、失败可见", func(t *testing.T) {
		mock, gt := protectionMock(t)
		mock.mu.Lock()
		mock.amendPriceOrderFail = &gateAPIFailure{status: 400, label: "APIOrderNotSupportUpdateTouchOrder", message: "amend unsupported"}
		mock.cancelPriceOrderFail = &gateAPIFailure{status: 400, label: "ORDER_NOT_FOUND", message: "cancel failed"}
		mock.mu.Unlock()

		_, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
			Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionStopLoss,
			Price: 0.55, Principal: 100, MaxLossPercent: 2,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to cancel old")
		assert.Len(t, mock.priceOrdersSnapshot(t), 2, "旧止损、止盈都仍在")
	})

	t.Run("撤销成功但旧单仍在列表：报错且不建新", func(t *testing.T) {
		mock, gt := protectionMock(t)
		mock.mu.Lock()
		mock.amendPriceOrderFail = &gateAPIFailure{status: 400, label: "APIOrderNotSupportUpdateTouchOrder", message: "amend unsupported"}
		mock.cancelIneffective = true
		mock.mu.Unlock()

		_, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
			Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionStopLoss,
			Price: 0.55, Principal: 100, MaxLossPercent: 2,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "still visible after cancellation")
		assert.Len(t, mock.priceOrdersSnapshot(t), 2, "撤销接口不生效：旧保护仍完整")
	})
}

func TestWithinLossCapTolerance(t *testing.T) {
	limit := big.NewRat(2, 1) // 本金 100 的 2%
	cases := []struct {
		name string
		loss *big.Rat
		want bool
	}{
		{name: "等于上限", loss: big.NewRat(2, 1), want: true},
		{name: "上限内极小浮点噪声（0.5e-12）", loss: new(big.Rat).Mul(limit, big.NewRat(2_000_000_000_001, 2_000_000_000_000)), want: true},
		{name: "超出容差（2e-12）", loss: new(big.Rat).Mul(limit, big.NewRat(1_000_000_000_002, 1_000_000_000_000)), want: false},
		{name: "明显超出", loss: big.NewRat(3, 1), want: false},
		{name: "上限非正", loss: big.NewRat(0, 1), want: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "上限非正" {
				assert.False(t, withinLossCap(c.loss, new(big.Rat)))
				return
			}
			assert.Equal(t, c.want, withinLossCap(c.loss, limit))
		})
	}
}

func TestUpdateProtectionKeepsUnprotectedSentinel(t *testing.T) {
	// 极端场景：新单未进列表，恢复时撤销新单触发的钩子把全部条件单清空，恢复也挂不上单。
	// 外层错误必须保留 types.ErrPositionUnprotected，交易路径才能识别并立即平仓。
	mock, gt := protectionMock(t)
	mock.mu.Lock()
	mock.amendPriceOrderFail = &gateAPIFailure{status: 400, label: "APIOrderNotSupportUpdateTouchOrder", message: "amend unsupported"}
	mock.omitPlacedPriceOrders = true
	mock.afterPriceOrderDelete = func(m *gateMock) {
		m.priceOrders = nil
	}
	mock.mu.Unlock()

	_, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionStopLoss,
		Price: 0.55, Principal: 100, MaxLossPercent: 2,
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, types.ErrPositionUnprotected, "恢复失败且保护不存在时必须保留哨兵")
}
