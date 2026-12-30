package trader

// 开仓路径 fail-closed 的单元测试：适配器未实现随单保护开仓能力（ProtectedOpener）时，
// AI 开仓直接被拒绝，不允许无保护开仓（保护不变量）。
// stub 经接口嵌入满足 Trader，但不实现 ProtectedOpener —— 与真实适配器的能力边界一致。

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
	"nofx/trader/types"
)

// openRefusalStub 不实现 ProtectedOpener 的适配器桩
type openRefusalStub struct {
	types.Trader
}

func (s *openRefusalStub) GetPositions() ([]map[string]interface{}, error) {
	return nil, nil
}

func (s *openRefusalStub) GetBalance() (map[string]interface{}, error) {
	return map[string]interface{}{
		"availableBalance":      100.0,
		"totalWalletBalance":    100.0,
		"totalUnrealizedProfit": 0.0,
		"totalEquity":           100.0,
	}, nil
}

func newRefusalTrader() *AutoTrader {
	return &AutoTrader{
		exchange:              "binance",
		config:                AutoTraderConfig{},
		trader:                &openRefusalStub{},
		positionFirstSeenTime: map[string]int64{},
	}
}

func TestOpenRefusedWithoutProtectedOpener(t *testing.T) {
	at := newRefusalTrader()

	decision := &kernel.Decision{
		Action:      "open_long",
		Symbol:      "DOGEUSDT",
		Leverage:    10,
		NotionalUSD: 15,
		StopLoss:    0.48,
		TakeProfit:  0.65,
	}
	actionRecord := &store.DecisionAction{}

	err := at.executeOpenLongWithRecord(decision, actionRecord)
	require.Error(t, err, "无随单保护能力的适配器不得开仓")
	assert.Contains(t, err.Error(), "does not support protected open")
	assert.Contains(t, err.Error(), "binance")
	assert.Zero(t, actionRecord.OrderID, "被拒绝的开仓不得记录订单")

	decision.Action = "open_short"
	err = at.executeOpenShortWithRecord(decision, actionRecord)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not support protected open")
}

// 交易路径没有金额下限：本金 × 百分比算出的名义价值原样交给适配器，够不够合约的
// 最小张数由适配器判断。策略配置直接从存量 JSON 反序列化——旧版本把最小下单金额 12
// 固化在里面，本金 107.34 × 10% 的 10.73 USDT 曾因此每次开仓都被拦下
func TestProtectedOpenPassesSmallNotionalToAdapter(t *testing.T) {
	var strategyCfg store.StrategyConfig
	require.NoError(t, json.Unmarshal(
		[]byte(`{"schema_version":2,"market_reference":[],"ai_config":{"risk_control":{"position_percent":10,"min_position_size":12}}}`), &strategyCfg))

	stub := &protectedCaptureStub{}
	at := &AutoTrader{
		exchange:              "gate",
		config:                AutoTraderConfig{StrategyConfig: &strategyCfg},
		trader:                stub,
		positionFirstSeenTime: map[string]int64{},
	}
	grantOpenExecution(t, at)
	decision := &kernel.Decision{
		Action: "open_short", Symbol: "BTCUSDT", Leverage: 5,
		NotionalUSD: 10.73, StopLoss: 59860, TakeProfit: 59200,
	}

	err := at.executeOpenShortWithRecord(decision, &store.DecisionAction{})
	require.NoError(t, err)

	require.Len(t, stub.requests, 1)
	assert.InDelta(t, 10.73, stub.requests[0].NotionalUSD, 1e-9)
}

// protectedCaptureStub 实现随单保护开仓的适配器桩：记录收到的开仓请求
type protectedCaptureStub struct {
	types.Trader
	requests        []types.ProtectedOpenRequest
	marginModeCalls int // 交易路径不应再单独调用 SetMarginMode
}

func (s *protectedCaptureStub) GetPositions() ([]map[string]interface{}, error) {
	return nil, nil
}

func (s *protectedCaptureStub) GetOpenOrders(symbol string) ([]types.OpenOrder, error) {
	return nil, nil
}

func (s *protectedCaptureStub) GetBalance() (map[string]interface{}, error) {
	return map[string]interface{}{
		"availableBalance":      100.0,
		"totalWalletBalance":    100.0,
		"totalUnrealizedProfit": 0.0,
		"totalEquity":           100.0,
	}, nil
}

func (s *protectedCaptureStub) SetMarginMode(symbol string, isCrossMargin bool) error {
	s.marginModeCalls++
	return nil
}

func (s *protectedCaptureStub) OpenLongProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	s.requests = append(s.requests, req)
	return types.ProtectedOpenResult{OrderID: "123", Contracts: "17", Notional: 15, FillPrice: 0.5, Quantity: 170}, nil
}

func (s *protectedCaptureStub) OpenShortProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	s.requests = append(s.requests, req)
	return types.ProtectedOpenResult{OrderID: "124", Contracts: "17", Notional: 15, FillPrice: 0.5, Quantity: 170}, nil
}

func (s *protectedCaptureStub) PlanProtectedOpen(req types.ProtectedOpenRequest, side string) (types.ProtectedOpenPlan, error) {
	return types.ProtectedOpenPlan{Contracts: "17", Quantity: 170}, nil
}

func (s *protectedCaptureStub) VerifyOrderProtection(symbol, orderID string) error {
	return nil
}

// AC-15: an autonomous open intent must record the base-asset quantity that a
// fill receipt carries, while the risk reservation stays in USDT notional.
func TestAutonomousOpenIntentUsesBaseAssetQuantityForFillReconciliation(t *testing.T) {
	stub := &plannedOpenStub{
		plan: types.ProtectedOpenPlan{Contracts: "50", Quantity: 0.5},
		result: types.ProtectedOpenResult{
			OrderID: "900001", Contracts: "50", Quantity: 0.5,
			Notional: 50, FillPrice: 100, StopLoss: 90, TakeProfit: 120,
		},
	}
	at := &AutoTrader{
		id: "trader-open-unit", name: "open-unit", exchange: "gate", userID: "user-1",
		config:                AutoTraderConfig{StrategyConfig: &store.StrategyConfig{}},
		trader:                stub,
		positionFirstSeenTime: map[string]int64{},
	}
	grantOpenExecution(t, at)

	decision := &kernel.Decision{
		Action: "open_long", Symbol: "BTCUSDT", Leverage: 5,
		NotionalUSD: 50, StopLoss: 90, TakeProfit: 120,
	}
	require.NoError(t, at.executeOpenLongWithRecord(decision, &store.DecisionAction{}))

	intents, err := at.store.ExecutionIntent().ListByAccount(at.AccountKey())
	require.NoError(t, err)
	require.Len(t, intents, 1)
	intent := intents[0]
	assert.Equal(t, store.IntentStageSent, intent.Stage)
	assert.InDelta(t, 0.5, intent.RequestedQuantity, 1e-12,
		"requested quantity must be the base-asset size, not the 50 USDT notional")
	assert.InDelta(t, 50, intent.RiskReserved, 1e-12,
		"risk reservation must stay in USDT notional")
	assert.Equal(t, "900001", intent.ExchangeOrderID)
	require.Len(t, stub.requests, 1)
	assert.Equal(t, "50", stub.requests[0].PlannedContracts)
	assert.InDelta(t, 0.5, stub.requests[0].PlannedQuantity, 1e-12)

	accumulator, ok := any(at.store.ExecutionIntent()).(intentFillAccumulator)
	if !ok {
		t.Skip("ticket 19 ReconcileFillAccumulate is not present on this ticket-18 base")
	}
	applied, err := accumulator.ReconcileFillAccumulate(
		intent.ID, "900001", "trade-base-1", 0.5, 100, 0.025, "USDT", true,
	)
	require.NoError(t, err)
	assert.True(t, applied)
	confirmed, err := at.store.ExecutionIntent().Get(intent.ID)
	require.NoError(t, err)
	require.NotNil(t, confirmed)
	assert.InDelta(t, 0.5, confirmed.FilledQuantity, 1e-12)
	assert.Equal(t, store.IntentStageConfirmed, confirmed.Stage,
		"one full base-asset fill must confirm the intent requested in the same unit")
	replayed, err := accumulator.ReconcileFillAccumulate(
		intent.ID, "900001", "trade-base-1", 0.5, 100, 0.025, "USDT", true,
	)
	require.NoError(t, err)
	assert.False(t, replayed)
}

type intentFillAccumulator interface {
	ReconcileFillAccumulate(id, orderID, tradeID string, quantity, price, fee float64, currency string, partial bool) (bool, error)
}

type plannedOpenStub struct {
	ownershipStub
	plan     types.ProtectedOpenPlan
	result   types.ProtectedOpenResult
	requests []types.ProtectedOpenRequest
}

func (s *plannedOpenStub) PlanProtectedOpen(req types.ProtectedOpenRequest, side string) (types.ProtectedOpenPlan, error) {
	return s.plan, nil
}

func (s *plannedOpenStub) OpenLongProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	s.requests = append(s.requests, req)
	return s.result, nil
}

func (s *plannedOpenStub) OpenShortProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	s.requests = append(s.requests, req)
	return s.result, nil
}

func TestProtectedOpenCarriesTraderMarginMode(t *testing.T) {
	// trader 界面的全仓 / 逐仓设置随开仓请求交给适配器，与杠杆一并生效；
	// 交易路径不再单独设置保证金模式（分开设置时模式不知道杠杆，F16）
	cases := []struct {
		name   string
		cross  bool
		action string
	}{
		{name: "全仓开多", cross: true, action: "open_long"},
		{name: "逐仓开多", cross: false, action: "open_long"},
		{name: "全仓开空", cross: true, action: "open_short"},
		{name: "逐仓开空", cross: false, action: "open_short"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stub := &protectedCaptureStub{}
			at := &AutoTrader{
				exchange:              "gate",
				config:                AutoTraderConfig{IsCrossMargin: c.cross},
				trader:                stub,
				positionFirstSeenTime: map[string]int64{},
			}
			grantOpenExecution(t, at)
			// 杠杆用一个不常见的值：断言必须来自决策，而不是恰好与桩里的常量相同
			decision := &kernel.Decision{
				Action: c.action, Symbol: "DOGEUSDT", Leverage: 7,
				NotionalUSD: 15, StopLoss: 0.48, TakeProfit: 0.65,
			}

			var err error
			if c.action == "open_short" {
				err = at.executeOpenShortWithRecord(decision, &store.DecisionAction{})
			} else {
				err = at.executeOpenLongWithRecord(decision, &store.DecisionAction{})
			}
			require.NoError(t, err)

			require.Len(t, stub.requests, 1)
			assert.Equal(t, c.cross, stub.requests[0].IsCrossMargin, "trader 的保证金模式设置必须随开仓请求传出")
			assert.Equal(t, 7, stub.requests[0].Leverage, "杠杆取自决策")
			assert.Equal(t, "DOGEUSDT", stub.requests[0].Symbol)
			assert.Zero(t, stub.marginModeCalls, "保证金模式由适配器与杠杆一并生效，交易路径不再单独设置")
		})
	}
}

type mockProtectManagerStub struct {
	types.Trader
	result types.ProtectionUpdateResult
	err    error
}

func (m *mockProtectManagerStub) GetPositions() ([]map[string]interface{}, error) {
	return []map[string]interface{}{
		{"symbol": "BTC_USDT", "side": "long", "positionAmt": 1.0, "entryPrice": 50000.0, "markPrice": 50100.0},
	}, nil
}

func (m *mockProtectManagerStub) GetBalance() (map[string]interface{}, error) {
	return map[string]interface{}{"availableBalance": 1000.0, "totalWalletBalance": 1000.0, "totalUnrealizedProfit": 0.0, "totalEquity": 1000.0}, nil
}

func (m *mockProtectManagerStub) PositionProtection(symbol, side string) (types.PositionProtection, error) {
	return types.PositionProtection{Status: types.ProtectionStatusBothActive, StopLoss: 49000, TakeProfit: 52000, CoverageValid: true, Known: true}, nil
}

func (m *mockProtectManagerStub) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	return m.result, m.err
}

func TestUpdateProtectionDoesNotLeavePlannedReplacementOnNonReplacementExit(t *testing.T) {
	stub := &mockProtectManagerStub{
		result: types.ProtectionUpdateResult{Status: "unchanged", EffectiveOrderID: "old-1", OldPrice: 49000, NewPrice: 49000, ConfirmSource: "trigger_list+position"},
	}
	at := &AutoTrader{
		id:                    "tr-h3",
		exchange:              "gate",
		trader:                stub,
		positionFirstSeenTime: map[string]int64{},
	}
	grantOpenExecution(t, at)
	at.markSelfOpened("BTC_USDT", "long")

	err := at.executeProtectionUpdateWithRecord(&kernel.Decision{
		Action: "update_stop_loss", Symbol: "BTCUSDT", StopLoss: 49000,
	}, &store.DecisionAction{}, types.ProtectionStopLoss)
	require.NoError(t, err)
	unfinished, err := at.store.ProtectionReplacement().ListUnfinishedProtectionReplacements(at.AccountKey())
	require.NoError(t, err)
	assert.Empty(t, unfinished, "unchanged UpdateProtection must not leave an orphaned planned replacement row")
}
