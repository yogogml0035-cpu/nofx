package store

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Item #31 / F1：交易所返回 BTC_USDT/long，存储在 BTCUSDT/LONG；查询入口必须归一化，
// 否则入场时间读不到、持仓时长回落到首次观察时间。
func TestGetOpenPositionBySymbolNormalizesExchangeSymbols(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "canonical.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.Position().Create(&TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", Symbol: "BTCUSDT", Side: "LONG",
		Quantity: 0.0001, EntryQuantity: 0.0001, EntryPrice: 60000, EntryTime: now - 204000,
		Status: "OPEN",
	}))

	for _, variant := range [][2]string{
		{"BTC_USDT", "long"},
		{"btc/usdt", "LONG"},
		{"BTCUSDT", "long"},
	} {
		pos, err := st.Position().GetOpenPositionBySymbol("trader-1", variant[0], variant[1])
		require.NoError(t, err, variant)
		require.NotNil(t, pos, "symbol=%q side=%q", variant[0], variant[1])
		assert.Equal(t, int64(now-204000), pos.EntryTime)
	}
}

// Item #31 / F2：真实成交价与逐笔手续费的净额不做 0.01 舍入。
// 样本为仓位 #10：#170 开多 0.0001 @59501.1，入场费 0.002975055；
// #171 平 0.0001 @59528.2，出场费 0.002976410。毛额 +0.00271，净额 −0.003241465。
func TestProcessTradeKeepsUnroundedGrossAndNet(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "net.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	pb := NewPositionBuilder(st.Position())
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, pb.ProcessTrade(
		"trader-1", "ex-1", "gate", "BTCUSDT", "LONG", "open_long",
		0.0001, 59501.1, 0.002975055, 0, now, "trade-open"))
	require.NoError(t, pb.ProcessTrade(
		"trader-1", "ex-1", "gate", "BTCUSDT", "LONG", "close_long",
		0.0001, 59528.2, 0.002976410, 0, now+291000, "trade-close"))

	closed, err := st.Position().GetClosedPositions("trader-1", 10)
	require.NoError(t, err)
	require.Len(t, closed, 1)
	pos := closed[0]
	assert.InDelta(t, 0.00271, pos.GrossPnL, 1e-9, "毛额保留原精度，不存成 0")
	assert.InDelta(t, 0.002975055, pos.EntryFee, 1e-12)
	assert.InDelta(t, 0.002976410, pos.ExitFee, 1e-12)
	assert.InDelta(t, -0.003241465, pos.NetPnL, 1e-12, "净额 = 毛额 − 双边费 + 资金费")
	assert.InDelta(t, 0.00271-0.002975055-0.002976410, pos.NetPnL, 1e-12)
	assert.Equal(t, "exchange_fills", pos.PnLSource)
	assert.Equal(t, "fills", pos.FeeSource)
}

// 迁移必须不改写历史行的事实字段，只按真实价格重算毛额并标注不确定的拆分：
// 没有成交明细时费用拆分标 legacy_aggregate，净额仍按合计费用计算。
func TestMigratePositionAmountsUsesExchangePricesAndLabelsUnknownSplit(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "migrate.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	now := time.Now().UTC().UnixMilli()
	pos := &TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", Symbol: "BTCUSDT", Side: "LONG",
		Quantity: 0.0001, EntryQuantity: 0.0001, EntryPrice: 59501.1, ExitPrice: 59528.2,
		EntryTime: now - 291000, ExitTime: now, RealizedPnL: 0, Fee: 0.005951465,
		Status: "CLOSED", Source: "sync",
	}
	require.NoError(t, st.gdb.Create(pos).Error)

	require.NoError(t, st.Position().migratePositionAmounts())

	var migrated TraderPosition
	require.NoError(t, st.gdb.First(&migrated, pos.ID).Error)
	assert.InDelta(t, 0.00271, migrated.GrossPnL, 1e-9)
	assert.InDelta(t, -0.003241465, migrated.NetPnL, 1e-9)
	assert.Equal(t, "exchange_prices", migrated.PnLSource)
	assert.Equal(t, "legacy_aggregate", migrated.FeeSource)
	assert.Equal(t, pos.Fee, migrated.EntryFee, "无法拆分时保留合计费用，不编造单边数")
	assert.Equal(t, 0.0, migrated.ExitFee)

	// 幂等：再跑一次不改变结果
	require.NoError(t, st.Position().migratePositionAmounts())
	var again TraderPosition
	require.NoError(t, st.gdb.First(&again, pos.ID).Error)
	assert.InDelta(t, migrated.NetPnL, again.NetPnL, 1e-12)
}

// 有逐笔成交时迁移必须还原单边手续费（合计与历史 fee 一致才采用）。
func TestMigratePositionAmountsSplitsFeesFromFills(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "migrate-fills.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	now := time.Now().UTC().UnixMilli()
	pos := &TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate", Symbol: "BTCUSDT", Side: "LONG",
		Quantity: 0.0001, EntryQuantity: 0.0001, EntryPrice: 59501.1, ExitPrice: 59528.2,
		EntryTime: now - 291000, ExitTime: now, RealizedPnL: 0,
		Fee:    0.002975055 + 0.002976410,
		Status: "CLOSED", Source: "sync",
	}
	require.NoError(t, st.gdb.Create(pos).Error)

	openOrder := &TraderOrder{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		ExchangeOrderID: "trade-open", Symbol: "BTCUSDT", Side: "BUY", PositionSide: "LONG",
		OrderAction: "open_long", Quantity: 0.0001, Price: 59501.1, Status: "FILLED",
		FilledQuantity: 0.0001, AvgFillPrice: 59501.1, Commission: 0.002975055,
		FilledAt: now - 291000, CreatedAt: now - 291000, UpdatedAt: now - 291000,
	}
	require.NoError(t, st.Order().CreateOrder(openOrder))
	require.NoError(t, st.Order().CreateFill(&TraderFill{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		OrderID: openOrder.ID, ExchangeOrderID: "order-open", ExchangeTradeID: "trade-open",
		Symbol: "BTCUSDT", Side: "BUY", Price: 59501.1, Quantity: 0.0001,
		QuoteQuantity: 5.95, Commission: 0.002975055, CommissionAsset: "USDT",
		CreatedAt: now - 291000,
	}))
	closeOrder := &TraderOrder{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		ExchangeOrderID: "trade-close", Symbol: "BTCUSDT", Side: "SELL", PositionSide: "LONG",
		OrderAction: "close_long", Quantity: 0.0001, Price: 59528.2, Status: "FILLED",
		FilledQuantity: 0.0001, AvgFillPrice: 59528.2, Commission: 0.002976410,
		FilledAt: now, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, st.Order().CreateOrder(closeOrder))
	require.NoError(t, st.Order().CreateFill(&TraderFill{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		OrderID: closeOrder.ID, ExchangeOrderID: "order-close", ExchangeTradeID: "trade-close",
		Symbol: "BTCUSDT", Side: "SELL", Price: 59528.2, Quantity: 0.0001,
		QuoteQuantity: 5.95, Commission: 0.002976410, CommissionAsset: "USDT",
		CreatedAt: now,
	}))

	require.NoError(t, st.Position().migratePositionAmounts())

	var migrated TraderPosition
	require.NoError(t, st.gdb.First(&migrated, pos.ID).Error)
	assert.Equal(t, "fills", migrated.FeeSource)
	assert.InDelta(t, 0.002975055, migrated.EntryFee, 1e-12)
	assert.InDelta(t, 0.002976410, migrated.ExitFee, 1e-12)
	assert.InDelta(t, -0.003241465, migrated.NetPnL, 1e-12)
}

// 80 小时场景：时长以真实秒计，不做分钟截断（204s 不能变成 0m）。由 kernel 的
// FormatHoldingDuration 保证，这里校验 store 的 hold_seconds 与计算结果一致。
func TestRecentTradesExposeNetFeesAndTrueLeverage(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "recent.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.gdb.Create(&TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", Symbol: "BTCUSDT", Side: "LONG",
		Quantity: 0.0001, EntryQuantity: 0.0001, EntryPrice: 59501.1, ExitPrice: 59528.2,
		EntryTime: now - 204000, ExitTime: now - 194000,
		RealizedPnL: 0.00271, GrossPnL: 0.00271,
		EntryFee: 0.002975055, ExitFee: 0.002976410,
		NetPnL:    0.00271 - 0.002975055 - 0.002976410,
		PnLSource: "exchange_fills", FeeSource: "fills", Leverage: 5,
		Status: "CLOSED", ExitSource: "model", OpenDecisionID: 175, CloseDecisionID: 176,
	}).Error)

	trades, err := st.Position().GetRecentTrades("trader-1", 10)
	require.NoError(t, err)
	require.Len(t, trades, 1)
	tr := trades[0]
	assert.InDelta(t, -0.003241465, tr.NetPnL, 1e-12)
	assert.InDelta(t, 0.00271, tr.GrossPnL, 1e-9)
	assert.InDelta(t, tr.NetPnL, tr.RealizedPnL, 1e-12, "Profit 字段承载净额")
	assert.Equal(t, int64(10), tr.HoldSeconds)
	assert.Equal(t, 5, tr.Leverage, "历史表使用真实成交杠杆，不能固定 1")
	assert.Equal(t, "model", tr.ExitSource)
	assert.InDelta(t, tr.NetPnL/(59501.1*0.0001/5)*100, tr.PnLPct, 1e-12)
	assert.True(t, math.Abs(tr.PnLPct) > 0)
}

// R5：统计卡的范围元数据必须能说明 trader、窗口起止与资金基线口径。
func TestFullStatsExposeScopeAndFundingBaseline(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "stats-scope.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.gdb.Exec(`INSERT INTO traders (id, name, ai_model_id, exchange_id, initial_balance, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, "trader-1", "t", "m", "e", 107.34, time.Now().UTC()).Error)

	base := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC).UnixMilli()
	positions := []TraderPosition{
		{TraderID: "trader-1", Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.0001, EntryQuantity: 0.0001,
			EntryPrice: 60000, ExitPrice: 60010, EntryTime: base, ExitTime: base + 60_000,
			NetPnL: 0.001, GrossPnL: 0.001, Status: PositionStatusClosed, FundingSource: "ledger"},
		{TraderID: "trader-1", Symbol: "ETHUSDT", Side: "SHORT", Quantity: 0.01, EntryQuantity: 0.01,
			EntryPrice: 3000, ExitPrice: 2999, EntryTime: base + 120_000, ExitTime: base + 240_000,
			NetPnL: -0.001, GrossPnL: -0.001, Status: PositionStatusClosed, FundingSource: "unavailable"},
	}
	for i := range positions {
		require.NoError(t, st.gdb.Create(&positions[i]).Error)
	}

	stats, err := st.Position().GetFullStats("trader-1")
	require.NoError(t, err)
	assert.Equal(t, "trader-1", stats.TraderID)
	assert.Equal(t, "all_closed", stats.Scope)
	assert.Equal(t, "net", stats.PnLBasis)
	assert.Equal(t, base, stats.WindowStartMs)
	assert.Equal(t, base+240_000, stats.WindowEndMs)
	assert.InDelta(t, 107.34, stats.InitialBalance, 1e-9)
	assert.Equal(t, 1, stats.FundingRecorded)
	assert.Equal(t, 1, stats.FundingUnavailable)
	assert.Contains(t, stats.FundingBasis, "never written as 0")
}
