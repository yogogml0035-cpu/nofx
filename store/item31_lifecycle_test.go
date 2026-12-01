package store

// Item #31 / C2.1 R1：入场时间回退的生命周期下界必须锚定当前仓位自己的生命周期。
// 冻结库的真实场景：position 8 缺失 entry_time，position 9–14 在其后退出。
// 旧实现用 now 取下界，会取到 position 14 的 exit（1795914067000），排除 position 8
// 自己的开仓成交（1795878694000）并返回 0；本文件固定这两个回归场景。

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	lifecyclePos7EntryMs int64 = 1795860993000
	lifecyclePos7ExitMs  int64 = 1795876854000
	lifecyclePos8EntryMs int64 = 1795878694000
	lifecyclePos8ExitMs  int64 = 1795880868000
	lifecyclePos9EntryMs int64 = 1795882302000
	lifecyclePos9ExitMs  int64 = 1795882760000
	lifecyclePos14ExitMs int64 = 1795914067000
)

// seedLifecyclePositions 建立与冻结库同形的生命周期顺序：7 在 8 之前结束，9 与 14 在 8
// 之后结束。只用于 store 级查询，字段取真实毫秒值。
func seedLifecyclePositions(t *testing.T) *Store {
	t.Helper()
	st, err := New(filepath.Join(t.TempDir(), "lifecycle.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	positions := []TraderPosition{
		{TraderID: "trader-1", Symbol: "BTCUSDT", Side: "SHORT", Quantity: 0.0001, EntryQuantity: 0.0001,
			EntryPrice: 60000, ExitPrice: 59900, EntryTime: lifecyclePos7EntryMs, ExitTime: lifecyclePos7ExitMs,
			Status: PositionStatusClosed, ExitSource: "model"},
		{TraderID: "trader-1", Symbol: "BTCUSDT", Side: "SHORT", Quantity: 0.0001, EntryQuantity: 0.0001,
			EntryPrice: 59900, ExitPrice: 59800, EntryTime: lifecyclePos8EntryMs, ExitTime: lifecyclePos8ExitMs,
			CreatedAt: 1795878709906, Status: PositionStatusClosed, ExitSource: "exchange_stop"},
		{TraderID: "trader-1", Symbol: "BTCUSDT", Side: "SHORT", Quantity: 0.0001, EntryQuantity: 0.0001,
			EntryPrice: 59800, ExitPrice: 59700, EntryTime: lifecyclePos9EntryMs, ExitTime: lifecyclePos9ExitMs,
			Status: PositionStatusClosed, ExitSource: "model"},
		{TraderID: "trader-1", Symbol: "BTCUSDT", Side: "SHORT", Quantity: 0.0001, EntryQuantity: 0.0001,
			EntryPrice: 59500, ExitPrice: 59400, EntryTime: lifecyclePos14ExitMs - 2105000, ExitTime: lifecyclePos14ExitMs,
			Status: PositionStatusClosed, ExitSource: "model"},
	}
	for i := range positions {
		require.NoError(t, st.gdb.Create(&positions[i]).Error)
	}

	// 7 与 8 的真实开仓成交；9 的开仓成交在 8 退出之后，验证上界不跨生命周期。
	seedOpenFill := func(orderID int64, tradeID string, createdAt int64) {
		order := &TraderOrder{
			TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
			ExchangeOrderID: tradeID, Symbol: "BTCUSDT", Side: "SELL", PositionSide: "SHORT",
			OrderAction: "open_short", Quantity: 0.0001, Price: 60000, Status: "FILLED",
			FilledQuantity: 0.0001, AvgFillPrice: 60000, Commission: 0.003,
			FilledAt: createdAt, CreatedAt: createdAt, UpdatedAt: createdAt,
		}
		require.NoError(t, st.Order().CreateOrder(order))
		require.NoError(t, st.Order().CreateFill(&TraderFill{
			TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
			OrderID: order.ID, ExchangeOrderID: tradeID, ExchangeTradeID: tradeID,
			Symbol: "BTCUSDT", Side: "SELL", Price: 60000, Quantity: 0.0001,
			QuoteQuantity: 6, Commission: 0.003, CommissionAsset: "USDT", CreatedAt: createdAt,
		}))
	}
	seedOpenFill(1, "899516294", lifecyclePos7EntryMs)
	seedOpenFill(2, "899689828", lifecyclePos8EntryMs)
	seedOpenFill(3, "899718406", lifecyclePos9EntryMs)
	return st
}

// 下界必须锚定当前仓位自己（position 8）的生命周期：取 position 7 的退出而不是
// 其后 position 14 的退出。
func TestPositionLifecycleLowerBoundAnchorsAtCurrentLifecycle(t *testing.T) {
	st := seedLifecyclePositions(t)

	var pos8 TraderPosition
	require.NoError(t, st.gdb.Where("trader_id = ? AND entry_time = ?", "trader-1", lifecyclePos8EntryMs).
		First(&pos8).Error)

	got := st.Position().PositionLifecycleLowerBound("trader-1", "BTCUSDT", pos8.ID, pos8.ExitTime)
	assert.Equal(t, lifecyclePos7ExitMs, got, "已平仓历史仓位以自身 exit_time 为锚点，下界是上一生命周期（7）的退出")

	// 旧实现的错误语义：以 now（晚于 9–14 退出）为锚点会取到 14 的退出，高于 8 的入场。
	stale := st.Position().PositionLifecycleLowerBound("trader-1", "BTCUSDT", pos8.ID, lifecyclePos14ExitMs+60_000)
	assert.Equal(t, lifecyclePos14ExitMs, stale, "以 now 为锚点的旧语义确实会跨过当前仓位生命周期")
}

// position 8 缺失 entry_time 时，回退查询必须返回自己的成交（1795878694000），
// 不能返回 0，也不能返回 position 7 的 1795860993000。
func TestGetEarliestEntryFillTimeStaysInsideCurrentLifecycle(t *testing.T) {
	st := seedLifecyclePositions(t)

	var pos8 TraderPosition
	require.NoError(t, st.gdb.Where("trader_id = ? AND entry_time = ?", "trader-1", lifecyclePos8EntryMs).
		First(&pos8).Error)

	lower := st.Position().PositionLifecycleLowerBound("trader-1", "BTCUSDT", pos8.ID, pos8.ExitTime)
	earliest, err := st.Position().GetEarliestEntryFillTime(
		"trader-1", "BTCUSDT", "short", pos8.EntryOrderID, lower, pos8.ExitTime)
	require.NoError(t, err)
	assert.Equal(t, lifecyclePos8EntryMs, earliest, "缺失 entry_time 的 position 8 返回自己的开仓成交")
	assert.NotEqual(t, int64(0), earliest)
	assert.NotEqual(t, lifecyclePos7EntryMs, earliest, "不能跨生命周期取到 position 7 的成交")

	// 以 now 为锚点的旧语义下界会排除本仓位成交，查询为 0。
	staleLower := st.Position().PositionLifecycleLowerBound("trader-1", "BTCUSDT", pos8.ID, lifecyclePos14ExitMs+60_000)
	none, err := st.Position().GetEarliestEntryFillTime(
		"trader-1", "BTCUSDT", "short", pos8.EntryOrderID, staleLower, pos8.ExitTime)
	require.NoError(t, err)
	assert.Zero(t, none, "旧语义（now 取界）返回 0 的回归事实")
}

// 上界同样限制在本生命周期：即使本仓位成交缺失，也不能把 9 之后的开仓成交当成本仓位入场。
func TestGetEarliestEntryFillTimeDoesNotUseLaterLifecycleFill(t *testing.T) {
	st := seedLifecyclePositions(t)

	var pos8 TraderPosition
	require.NoError(t, st.gdb.Where("trader_id = ? AND entry_time = ?", "trader-1", lifecyclePos8EntryMs).
		First(&pos8).Error)

	lower := st.Position().PositionLifecycleLowerBound("trader-1", "BTCUSDT", pos8.ID, pos8.ExitTime)
	// 故意不按 entry_order_id 过滤（模拟关联 ID 丢失），窗口仍须排除 9 的成交。
	earliest, err := st.Position().GetEarliestEntryFillTime(
		"trader-1", "BTCUSDT", "short", "", lower, pos8.ExitTime)
	require.NoError(t, err)
	assert.Equal(t, lifecyclePos8EntryMs, earliest)

	// 若把上界放宽到之后的生命周期且自己的成交缺失，就会跨仓位取到 9——用删除 8 的成交验证。
	require.NoError(t, st.gdb.Where("exchange_trade_id = ?", "899689828").Delete(&TraderFill{}).Error)
	none, err := st.Position().GetEarliestEntryFillTime(
		"trader-1", "BTCUSDT", "short", "", lower, pos8.ExitTime)
	require.NoError(t, err)
	assert.Zero(t, none, "生命周期内没有自己的成交时返回 0，而不是取 9 的成交")
	crossed, err := st.Position().GetEarliestEntryFillTime(
		"trader-1", "BTCUSDT", "short", "", lower, time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	assert.Equal(t, lifecyclePos9EntryMs, crossed, "放宽上界后确实会跨到 9（证明上界限制的必要性）")
}
