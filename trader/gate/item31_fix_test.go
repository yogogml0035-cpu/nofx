package gate

// Item #31 复核修复（H2/H5/H8）的 fake 用例：已完结条件单与止损触发关联、资金费账户流水、
// pending 收敛所需的读回、amend 有效保护判定、V7/V9/V10 场景。全部使用 httptest 的 Gate 线上格式。

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader/types"
)

func finishedTriggerOrder(id int64, contract, side, kind string, tradeID int64, finishAs string) map[string]interface{} {
	order := positionLevelTriggerOrder(id, contract, side, kind)
	order["status"] = "finished"
	order["finish_as"] = finishAs
	order["finish_time"] = float64(time.Now().Unix())
	order["trade_id"] = tradeID
	return order
}

func fundingEntry(contract string, unixSeconds int64, change string) map[string]interface{} {
	return map[string]interface{}{
		"time": float64(unixSeconds), "change": change, "type": "fund",
		"contract": contract, "text": "FUND", "id": strconv.FormatInt(unixSeconds, 10),
	}
}

func TestFinishedTriggerOrderLinksStopExitByTradeID(t *testing.T) {
	mock := newGateMock()
	mock.finishedPriceOrders = []map[string]interface{}{
		finishedTriggerOrder(700001, "BTC_USDT", "LONG", "SL", 920, "succeeded"),
		finishedTriggerOrder(700002, "BTC_USDT", "LONG", "TP", 921, "succeeded"),
	}
	gt := newLocalGateTrader(t, mock.handler)

	stopID, err := gt.FindTriggeredStopOrderID("BTCUSDT", "long", "920")
	require.NoError(t, err)
	assert.Equal(t, "700001", stopID, "触发后普通委托 ID 与已完结止损单 trade_id 精确对应")

	// 模型主动平仓（没有对应触发单）不得误记为交易所止损。
	none, err := gt.FindTriggeredStopOrderID("BTCUSDT", "long", "999")
	require.NoError(t, err)
	assert.Empty(t, none)

	// 未成功的触发单（failed/expired）不算止损触发。
	mock.mu.Lock()
	mock.finishedPriceOrders = []map[string]interface{}{
		finishedTriggerOrder(700003, "BTC_USDT", "LONG", "SL", 922, "failed"),
	}
	mock.mu.Unlock()
	none, err = gt.FindTriggeredStopOrderID("BTCUSDT", "long", "922")
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestSyncOrdersPersistsStopTriggerOrderID(t *testing.T) {
	gt, st, mock := syncHarness(t,
		myTrade(10, "DOGE_USDT", "t-nofx-ai", "17", "0"),
		myTrade(20, "DOGE_USDT", "t-nofx-close", "-17", "-17"),
	)
	mock.mu.Lock()
	mock.finishedPriceOrders = []map[string]interface{}{
		finishedTriggerOrder(700001, "DOGE_USDT", "LONG", "SL", 920, "succeeded"),
	}
	mock.mu.Unlock()

	seedOrderDecision(t, st, "trader-1", "open_long", "DOGEUSDT", 910)
	seedOrderDecision(t, st, "trader-1", "close_long", "DOGEUSDT", 920)
	require.NoError(t, gt.SyncOrdersFromGate("trader-1", "exchange-1", "gate", st))
	var pos store.TraderPosition
	require.NoError(t, st.GormDB().Where("trader_id = ?", "trader-1").First(&pos).Error)
	assert.Equal(t, "700001", pos.StopOrderID)
	assert.Equal(t, "exchange_trigger", pos.StopOrderSource)
}

func TestFundingFeeLifecycleSumsSignedLedgerEntries(t *testing.T) {
	entry := time.Now().Add(-2 * time.Hour).Unix()
	exit := time.Now().Unix()
	mock := newGateMock()
	mock.accountBook = []map[string]interface{}{
		fundingEntry("BTC_USDT", entry+600, "0.001200"),
		fundingEntry("BTC_USDT", entry+7200, "-0.004000"),
		fundingEntry("ETH_USDT", entry+900, "9.9"), // 其它合约不计入
		fundingEntry("", entry+1200, "9.9"),        // 空 contract 无法归属，不计入（C2.1 R2）
	}
	gt := newLocalGateTrader(t, mock.handler)

	fee, matched, err := gt.FundingFeeForLifecycle("BTCUSDT", entry*1000, exit*1000)
	require.NoError(t, err)
	assert.Equal(t, 2, matched)
	assert.InDelta(t, -0.0028, fee, 1e-12, "正负资金费按账户流水符号累计")

	// 无流水：成功读取即真实 0（不能标 unavailable）。
	mock.mu.Lock()
	mock.accountBook = nil
	mock.mu.Unlock()
	fee, matched, err = gt.FundingFeeForLifecycle("BTCUSDT", entry*1000, exit*1000)
	require.NoError(t, err)
	assert.Zero(t, matched)
	assert.Zero(t, fee)

	// 读取失败：返回错误，调用方保持 unavailable，不得写 0 当真实值。
	mock.mu.Lock()
	mock.accountBookFail = &gateAPIFailure{status: 500, label: "INTERNAL", message: "ledger unavailable"}
	mock.mu.Unlock()
	_, _, err = gt.FundingFeeForLifecycle("BTCUSDT", entry*1000, exit*1000)
	assert.Error(t, err)
}

func TestSyncPositionFundingWritesLedgerAndKeepsUnavailableOnError(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "funding.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	now := time.Now().UTC().UnixMilli()
	pos := &store.TraderPosition{
		TraderID: "trader-1", Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.0001,
		EntryQuantity: 0.0001, EntryPrice: 60000, EntryTime: now - 2*3600*1000,
		Status: store.PositionStatusOpen, GrossPnL: 0, EntryFee: 0.01,
	}
	require.NoError(t, st.Position().CreateOpenPosition(pos))

	mock := newGateMock()
	mock.accountBook = []map[string]interface{}{
		fundingEntry("BTC_USDT", (now-3600*1000)/1000, "-0.005"),
	}
	gt := newLocalGateTrader(t, mock.handler)
	require.NoError(t, gt.SyncPositionFunding(st, "trader-1"))

	var loaded store.TraderPosition
	require.NoError(t, st.GormDB().First(&loaded, pos.ID).Error)
	assert.Equal(t, "ledger", loaded.FundingSource)
	assert.InDelta(t, -0.005, loaded.FundingFee, 1e-12)
	assert.InDelta(t, -0.015, loaded.NetPnL, 1e-12, "净额 = 毛额 − 开仓费 − 平仓费 + 资金费")

	// 读取失败：来源保持/回到 unavailable，不写 0 冒充真实资金费。
	var failing store.TraderPosition
	require.NoError(t, st.GormDB().First(&failing, pos.ID).Error)
	mock.mu.Lock()
	mock.accountBookFail = &gateAPIFailure{status: 500, label: "INTERNAL", message: "ledger unavailable"}
	mock.mu.Unlock()
	require.NoError(t, st.GormDB().Model(&store.TraderPosition{}).Where("id = ?", pos.ID).
		Updates(map[string]interface{}{"funding_source": "unavailable", "funding_checked_at": 0}).Error)
	require.NoError(t, gt.SyncPositionFunding(st, "trader-1"))
	require.NoError(t, st.GormDB().First(&failing, pos.ID).Error)
	assert.Equal(t, "unavailable", failing.FundingSource)
}

// V9：撤旧时条件单已不存在（205 / ORDER_NOT_FOUND）应按“旧保护已消失”继续受控重建。
func TestUpdateProtectionTreatsMissingOldOrderAsGone(t *testing.T) {
	mock, gt := protectionMock(t)
	mock.mu.Lock()
	mock.amendPriceOrderFail = &gateAPIFailure{status: 400, label: "APIOrderNotSupportUpdateTouchOrder", message: "cannot amend"}
	mock.cancelPriceOrderGone = true
	mock.mu.Unlock()

	result, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "LONG", Kind: types.ProtectionStopLoss, Price: 0.50,
		Principal: 1000, MaxLossPercent: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, "applied", result.Status)
	assert.NotEmpty(t, result.EffectiveOrderID)
	assert.NotEqual(t, "551", result.EffectiveOrderID, "旧单已消失，生效单必须是新创建的条件单")
}

// V7：更新过程中仓位被触发/消失：不得把动作记为 applied。
func TestUpdateProtectionTriggerRaceIsNotApplied(t *testing.T) {
	mock, gt := protectionMock(t)
	mock.mu.Lock()
	mock.amendPriceOrderFail = &gateAPIFailure{status: 400, label: "APIOrderNotSupportUpdateTouchOrder", message: "cannot amend"}
	mock.afterPriceOrderDelete = func(m *gateMock) {
		// 撤旧后仓位被止损触发：后续仓位回读失败。
		m.positions = nil
	}
	mock.mu.Unlock()

	result, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "LONG", Kind: types.ProtectionStopLoss, Price: 0.50,
		Principal: 1000, MaxLossPercent: 2,
	})
	require.Error(t, err)
	assert.NotEqual(t, "applied", result.Status, "仓位消失/触发竞态下不得记成功")
}

// V10：分批平仓后更新保护仍作用于剩余仓位（整仓条件单 size=0/close=true），并确认真实生效价。
func TestUpdateProtectionAfterPartialCloseCoversRemainingPosition(t *testing.T) {
	mock, gt := protectionMock(t)
	mock.mu.Lock()
	// 部分平仓后交易所返回 9 张剩余仓位
	mock.positions = []map[string]interface{}{livePosition("DOGE_USDT", "9", "0.56")}
	mock.amendPriceOrderFail = &gateAPIFailure{status: 400, label: "APIOrderNotSupportUpdateTouchOrder", message: "cannot amend"}
	mock.mu.Unlock()

	result, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "LONG", Kind: types.ProtectionStopLoss, Price: 0.52,
		Principal: 1000, MaxLossPercent: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, "applied", result.Status)

	// 新条件单必须是整仓（size=0 + close=true），不是旧数量。
	body := mock.lastPriceOrderBody(t)
	initial, ok := body["initial"].(map[string]interface{})
	require.True(t, ok, "protective order body missing initial: %+v", body)
	if size, present := initial["size"]; present {
		assert.EqualValues(t, 0, size, "整仓保护 size 必须为 0（全平）；小数张走 amount")
	} else {
		assert.NotContains(t, initial, "amount", "整仓保护不得带部分数量")
	}
	assert.Equal(t, true, initial["close"])
}

// 同侧多张同类单：被 amend 的单不再是有效价时，不得记 applied（改走受控替换）。
func TestAmendMustBecomeEffectiveProtection(t *testing.T) {
	// 多头 0.36 仓位：SL 两张（A 距现价更近），TP 两张。把最近的 TP 上调后，
	// 另一张 TP 反而更近 -> 目标价不是有效保护，必须替换而不是记 applied。
	mock := newGateMock()
	mock.mu.Lock()
	mock.positions = []map[string]interface{}{livePosition("DOGE_USDT", "17", "0.56")}
	closerTP := positionLevelTriggerOrder(661, "DOGE_USDT", "LONG", "TP")
	closerTP["trigger"].(map[string]interface{})["price"] = "0.60"
	fartherTP := positionLevelTriggerOrder(662, "DOGE_USDT", "LONG", "TP")
	fartherTP["trigger"].(map[string]interface{})["price"] = "0.70"
	sl := positionLevelTriggerOrder(660, "DOGE_USDT", "LONG", "SL")
	mock.priceOrders = []map[string]interface{}{sl, closerTP, fartherTP}
	mock.nextTriggerID = 700000
	mock.mu.Unlock()
	gt := newLocalGateTrader(t, mock.handler)

	result, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "LONG", Kind: types.ProtectionTakeProfit, Price: 0.72,
		Principal: 1000, MaxLossPercent: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, "applied", result.Status)
	assert.NotEqual(t, "661", result.EffectiveOrderID, "amend 未让目标价成为有效保护时必须替换")
	assert.NotEmpty(t, mock.requestsSnapshot(t))
}
