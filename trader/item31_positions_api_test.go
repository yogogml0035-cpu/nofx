package trader

// Item #31 / C2.1 R5：/api/positions 返回的当前仓位字段必须有真实来源：
// 已付费用、有效保护与采集时刻、保证金口径（估算）、首见时间、entry_time_source。
// 这里直接调用 AutoTrader.GetPositions（API handler 使用的同一方法），用 fake 交易所返回。

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader/types"
)

type positionsOnlyStub struct {
	types.Trader
	positions []map[string]interface{}
}

func (s *positionsOnlyStub) GetPositions() ([]map[string]interface{}, error) {
	return s.positions, nil
}

func TestGetPositionsExposesR5Fields(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "positions-r5.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeType: "gate",
		Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.0001, EntryQuantity: 0.0001,
		EntryPrice: 59501.1, EntryTime: now - 204000, EntryTimeSource: "entry_fill",
		EntryFee: 0.002975055, ExitFee: 0.002976410, FundingFee: 0,
		FundingSource: "unavailable", FundingCheckedAt: now - 1000,
		FundingNote:    "window=[...] pages=1 complete=false reason=pagination_truncated",
		OpenDecisionID: 175, CreatedAt: now - 200000,
	}))

	stub := &positionsOnlyStub{positions: []map[string]interface{}{
		{
			"symbol": "BTCUSDT", "side": "long", "entryPrice": 59501.1, "markPrice": 59528.2,
			"positionAmt": 0.0001, "unRealizedProfit": 0.00271, "liquidationPrice": 0.0, "leverage": float64(5),
		},
	}}
	at := &AutoTrader{
		id: "trader-1", store: st, trader: stub,
		positionFirstSeenTime: map[string]int64{},
		protectionSnapshots:   map[string]positionProtectionSnapshot{},
	}
	at.setPositionFirstSeen(positionCacheKey("BTCUSDT", "long"), now-201000)
	at.setPositionProtectionSnapshot(positionCacheKey("BTCUSDT", "long"), positionProtectionSnapshot{
		StopLoss: 59430, TakeProfit: 60100,
		StopLossOrderID: "2126700339347329024", TakeProfitOrderID: "2126700339347329025",
		StopLossStatus: "open", TakeProfitStatus: "open",
		Status: types.ProtectionStatusBothActive, CoverageValid: true, CapturedAtMs: now - 500, StaleAfterMs: types.DefaultProtectionStaleAfterMs,
	})

	positions, err := at.GetPositions()
	require.NoError(t, err)
	require.Len(t, positions, 1)
	item := positions[0]

	assert.InDelta(t, 0.002975055, item["entry_fee"], 1e-12)
	assert.InDelta(t, 0.002976410, item["exit_fee"], 1e-12)
	assert.Equal(t, "unavailable", item["funding_source"])
	assert.Contains(t, item["funding_note"], "pagination_truncated")
	assert.Equal(t, "entry_fill", item["entry_time_source"])
	assert.Equal(t, int64(175), item["open_decision_id"])
	assert.Equal(t, "estimated", item["margin_basis"], "保证金为估算口径，页面必须能标“估算”")
	assert.Equal(t, int64(now-201000), item["first_seen_ms"])
	assert.Equal(t, "runtime", item["first_seen_source"])

	assert.InDelta(t, 59430.0, item["stop_loss"], 1e-9)
	assert.InDelta(t, 60100.0, item["take_profit"], 1e-9)
	assert.Equal(t, "2126700339347329024", item["stop_order_id"])
	assert.Equal(t, "both_active", item["protection_status"])
	assert.Equal(t, true, item["protection_coverage_valid"])
	assert.Equal(t, types.DefaultProtectionStaleAfterMs, item["protection_stale_after_ms"])
	_, hasLegacy := item["protection_confirmed"]
	assert.False(t, hasLegacy, "legacy protection_confirmed must be removed")
	assert.Equal(t, int64(now-500), item["protection_captured_at_ms"])
}

// 运行循环还没读过该仓位时，保护状态必须明确“未采集”，不得显示 0 为有效保护。
func TestGetPositionsMarksUncapturedProtection(t *testing.T) {
	at := &AutoTrader{
		id: "trader-1",
		trader: &positionsOnlyStub{positions: []map[string]interface{}{
			{
				"symbol": "ETHUSDT", "side": "long", "entryPrice": 3000.0, "markPrice": 3001.0,
				"positionAmt": 0.01, "unRealizedProfit": 0.0, "liquidationPrice": 0.0, "leverage": float64(3),
			},
		}},
		positionFirstSeenTime: map[string]int64{},
		protectionSnapshots:   map[string]positionProtectionSnapshot{},
	}
	positions, err := at.GetPositions()
	require.NoError(t, err)
	require.Len(t, positions, 1)
	assert.Equal(t, "not_captured", positions[0]["protection_status"])
	assert.Equal(t, false, positions[0]["protection_coverage_valid"])
	assert.Equal(t, types.DefaultProtectionStaleAfterMs, positions[0]["protection_stale_after_ms"])
	assert.Contains(t, positions[0]["protection_reason"], "not captured yet")
	assert.Zero(t, positions[0]["protection_captured_at_ms"])
	assert.Zero(t, positions[0]["stop_loss"])
}
