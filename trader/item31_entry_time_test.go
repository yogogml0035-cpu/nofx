package trader

// Item #31 / C2.1 R1：resolvePositionEntryTime 在 DB entry_time 缺失时只用当前仓位自己的
// 生命周期取成交（锚点=该仓位 exit_time/created_at，不是 now），并保留真实来源标签。
// 场景取冻结库 position 8：entry_time 缺失、9–14 在其后退出，自己的开仓成交是
// 1795878694000，上一笔 position 7 的成交是 1795860993000。

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

const (
	r1Pos7EntryMs int64 = 1795860993000
	r1Pos7ExitMs  int64 = 1795876854000
	r1Pos8EntryMs int64 = 1795878694000
	r1Pos8ExitMs  int64 = 1795880868000
	r1Pos9EntryMs int64 = 1795882302000
	r1Pos9ExitMs  int64 = 1795882760000
	r1Pos14ExitMs int64 = 1795914067000
)

type r1Fixture struct {
	store *store.Store
	pos8  *store.TraderPosition
}

func seedR1Fixture(t *testing.T) *r1Fixture {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "entry-time.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	positions := []store.TraderPosition{
		{TraderID: "trader-1", Symbol: "BTCUSDT", Side: "SHORT", Quantity: 0.0001, EntryQuantity: 0.0001,
			EntryPrice: 60000, ExitPrice: 59900, EntryTime: r1Pos7EntryMs, ExitTime: r1Pos7ExitMs,
			Status: store.PositionStatusClosed, ExitSource: "model"},
		{TraderID: "trader-1", Symbol: "BTCUSDT", Side: "SHORT", Quantity: 0.0001, EntryQuantity: 0.0001,
			EntryPrice: 59900, ExitPrice: 59800, EntryTime: 0, ExitTime: r1Pos8ExitMs,
			CreatedAt: 1795878709906, Status: store.PositionStatusClosed, ExitSource: "exchange_stop",
			EntryOrderID: "899689828"},
		{TraderID: "trader-1", Symbol: "BTCUSDT", Side: "SHORT", Quantity: 0.0001, EntryQuantity: 0.0001,
			EntryPrice: 59800, ExitPrice: 59700, EntryTime: r1Pos9EntryMs, ExitTime: r1Pos9ExitMs,
			Status: store.PositionStatusClosed, ExitSource: "model"},
		{TraderID: "trader-1", Symbol: "BTCUSDT", Side: "SHORT", Quantity: 0.0001, EntryQuantity: 0.0001,
			EntryPrice: 59500, ExitPrice: 59400, EntryTime: r1Pos14ExitMs - 2105000, ExitTime: r1Pos14ExitMs,
			Status: store.PositionStatusClosed, ExitSource: "model"},
	}
	var pos8 *store.TraderPosition
	for i := range positions {
		require.NoError(t, st.GormDB().Create(&positions[i]).Error)
		if positions[i].EntryTime == 0 {
			pos8 = &positions[i]
		}
	}
	require.NotNil(t, pos8)

	seed := func(orderID int64, tradeID string, createdAt int64) {
		order := &store.TraderOrder{
			TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
			ExchangeOrderID: tradeID, Symbol: "BTCUSDT", Side: "SELL", PositionSide: "SHORT",
			OrderAction: "open_short", Quantity: 0.0001, Price: 60000, Status: "FILLED",
			FilledQuantity: 0.0001, AvgFillPrice: 60000, Commission: 0.003,
			FilledAt: createdAt, CreatedAt: createdAt, UpdatedAt: createdAt,
		}
		require.NoError(t, st.Order().CreateOrder(order))
		require.NoError(t, st.Order().CreateFill(&store.TraderFill{
			TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
			OrderID: order.ID, ExchangeOrderID: tradeID, ExchangeTradeID: tradeID,
			Symbol: "BTCUSDT", Side: "SELL", Price: 60000, Quantity: 0.0001,
			QuoteQuantity: 6, Commission: 0.003, CommissionAsset: "USDT", CreatedAt: createdAt,
		}))
	}
	seed(1, "899516294", r1Pos7EntryMs)
	seed(2, "899689828", r1Pos8EntryMs)
	seed(3, "899718406", r1Pos9EntryMs)
	return &r1Fixture{store: st, pos8: pos8}
}

// 缺失 entry_time 的 position 8 在 9–14 之后退出时，仍返回自己的成交。
func TestResolvePositionEntryTimeUsesOwnLifecycleFill(t *testing.T) {
	f := seedR1Fixture(t)
	at := &AutoTrader{
		id:                    "trader-1",
		store:                 f.store,
		positionFirstSeenTime: map[string]int64{},
	}
	got, source := at.resolvePositionEntryTime(
		f.pos8, map[string]interface{}{"symbol": "BTCUSDT", "side": "short"}, positionCacheKey("BTCUSDT", "SHORT"))
	assert.Equal(t, r1Pos8EntryMs, got, "position 8 缺失 DB entry_time 时返回自身成交，不是 0、不是 position 7 的成交")
	assert.NotEqual(t, r1Pos7EntryMs, got)
	assert.Equal(t, "entry_fill", source)
}

// DB entry_time 存在且来源为空 → db_position；显式 entry_fill 保留，不改成 db_position。
func TestResolvePositionEntryTimePreservesExplicitSource(t *testing.T) {
	f := seedR1Fixture(t)
	at := &AutoTrader{
		id:                    "trader-1",
		store:                 f.store,
		positionFirstSeenTime: map[string]int64{},
	}
	exchangePos := map[string]interface{}{"symbol": "BTCUSDT", "side": "long"}

	dbPosition := &store.TraderPosition{ID: 91001, EntryTime: r1Pos9EntryMs, EntryTimeSource: ""}
	got, source := at.resolvePositionEntryTime(dbPosition, exchangePos, "BTCUSDT_long")
	assert.Equal(t, r1Pos9EntryMs, got)
	assert.Equal(t, "db_position", source, "有 DB entry_time、来源为空时标 db_position")

	fillSource := &store.TraderPosition{ID: 91002, EntryTime: r1Pos9EntryMs, EntryTimeSource: "entry_fill"}
	got, source = at.resolvePositionEntryTime(fillSource, exchangePos, "BTCUSDT_long")
	assert.Equal(t, r1Pos9EntryMs, got)
	assert.Equal(t, "entry_fill", source, "显式 entry_fill 必须保留")
}

// 锚点选择：已平仓用自身 exit_time，活动记录用 created_at，无记录用首见时刻。
func TestPositionLifecycleAnchorMs(t *testing.T) {
	closed := &store.TraderPosition{ID: 1, EntryTime: 0, ExitTime: r1Pos8ExitMs, CreatedAt: 2000}
	assert.Equal(t, r1Pos8ExitMs, positionLifecycleAnchorMs(closed, 1000, 9000),
		"已平仓记录以自身 exit_time 为生命周期锚点，不受导入时间影响")

	open := &store.TraderPosition{ID: 2, EntryTime: 0, ExitTime: 0, CreatedAt: 5000}
	assert.Equal(t, int64(5000), positionLifecycleAnchorMs(open, 4000, 9000), "活动记录用 created_at")

	assert.Equal(t, int64(4000), positionLifecycleAnchorMs(nil, 4000, 9000), "无 DB 记录用首见时刻")
	assert.Equal(t, int64(9000), positionLifecycleAnchorMs(nil, 0, 9000), "仍无锚点时回退 now")
}
