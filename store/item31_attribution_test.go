package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Item #31 / A3：运行边界（trader.created_at）、开/平决策 ID、真实杠杆与退出来源必须可解释；
// 创建前历史保留并按证据标注，无法定位调用方的记录不改写成当前模型决策。
func TestMigratePositionAttribution(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "attribution.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	createdAt := time.Date(2026, 11, 26, 15, 38, 17, 0, time.UTC)
	require.NoError(t, st.gdb.Exec(`INSERT INTO traders (id, name, ai_model_id, exchange_id, initial_balance, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, "trader-1", "t", "m", "e", 100, createdAt).Error)

	base := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC).UnixMilli()

	// 1) 创建前历史：DOGE 07:22:08Z（2026-11-26）= 15:22 CST → imported_legacy
	legacyEntry := time.Date(2026, 11, 26, 7, 22, 8, 0, time.UTC).UnixMilli()
	legacy := &TraderPosition{
		TraderID: "trader-1", Symbol: "DOGEUSDT", Side: "LONG", Quantity: 1, EntryQuantity: 1,
		EntryPrice: 1, ExitPrice: 1, EntryTime: legacyEntry, ExitTime: legacyEntry + 15000,
		Status: PositionStatusClosed, Source: "sync", RealizedPnL: 0, Fee: 0.009,
	}
	require.NoError(t, st.gdb.Create(legacy).Error)

	// 2) 当前运行：模型开仓 + 模型平仓
	entry := base
	exit := base + 300_000
	modelPos := &TraderPosition{
		TraderID: "trader-1", Symbol: "BTCUSDT", Side: "SHORT", Quantity: 0.0001, EntryQuantity: 0.0001,
		EntryPrice: 60000, ExitPrice: 59900, EntryTime: entry, ExitTime: exit,
		Status: PositionStatusClosed, Source: "sync", RealizedPnL: 0, Fee: 0.006,
	}
	require.NoError(t, st.gdb.Create(modelPos).Error)

	// 3) 交易所止损：有开仓决策与保护，无平仓决策
	stopEntry := exit + 600_000
	stopExit := stopEntry + 60_000
	stopPos := &TraderPosition{
		TraderID: "trader-1", Symbol: "ETHUSDT", Side: "LONG", Quantity: 0.01, EntryQuantity: 0.01,
		EntryPrice: 3000, ExitPrice: 2990, EntryTime: stopEntry, ExitTime: stopExit,
		Status: PositionStatusClosed, Source: "sync", RealizedPnL: 0, Fee: 0.006,
	}
	require.NoError(t, st.gdb.Create(stopPos).Error)

	openRecord := func(symbol string, at time.Time, leverage int, stopLoss float64) int64 {
		record := &DecisionRecord{
			TraderID: "trader-1", CycleNumber: 1, Timestamp: at,
			Decisions: []DecisionAction{{
				Action: "open_short", Symbol: symbol, Leverage: leverage, StopLoss: stopLoss,
				Success: true, Timestamp: at,
			}},
		}
		require.NoError(t, st.Decision().LogDecision(record))
		return record.ID
	}
	openID := openRecord("BTCUSDT", time.UnixMilli(entry+10_000).UTC(), 5, 60500)
	stopOpenID := openRecord("ETHUSDT", time.UnixMilli(stopEntry+5_000).UTC(), 3, 2950)

	closeTime := time.UnixMilli(exit+20_000).UTC()
	closeRecord := &DecisionRecord{
		TraderID: "trader-1", CycleNumber: 2, Timestamp: closeTime,
		Decisions: []DecisionAction{{
			Action: "close_short", Symbol: "BTCUSDT", Success: true, Timestamp: closeTime,
		}},
	}
	require.NoError(t, st.Decision().LogDecision(closeRecord))
	closeID := closeRecord.ID

	require.NoError(t, st.Position().migratePositionAttribution())

	var gotLegacy, gotModel, gotStop TraderPosition
	require.NoError(t, st.gdb.First(&gotLegacy, legacy.ID).Error)
	require.NoError(t, st.gdb.First(&gotModel, modelPos.ID).Error)
	require.NoError(t, st.gdb.First(&gotStop, stopPos.ID).Error)

	assert.Equal(t, "legacy_pre_trader", gotLegacy.RunID)
	assert.Equal(t, "imported_legacy", gotLegacy.Source, "创建前 DOGE 15:22 按证据标 imported_legacy")
	assert.Contains(t, gotLegacy.SourceNote, "caller pending")

	assert.Equal(t, "run_"+itoa(createdAt.UnixMilli()), gotModel.RunID)
	assert.Equal(t, "model", gotModel.Source)
	assert.Equal(t, openID, gotModel.OpenDecisionID)
	assert.Equal(t, closeID, gotModel.CloseDecisionID)
	assert.Equal(t, 5, gotModel.Leverage, "历史表使用真实成交杠杆，不固定 1")
	assert.Equal(t, "decision", gotModel.LeverageSource)
	assert.Equal(t, "model", gotModel.ExitSource)

	assert.Equal(t, "model", gotStop.Source)
	assert.Equal(t, stopOpenID, gotStop.OpenDecisionID)
	assert.Equal(t, int64(0), gotStop.CloseDecisionID)
	assert.Equal(t, "exchange_stop", gotStop.ExitSource, "有保护、无平仓决策的退出归因交易所止损")
	assert.Equal(t, 3, gotStop.Leverage)

	// 幂等：再跑一次不改变结果
	require.NoError(t, st.Position().migratePositionAttribution())
	var again TraderPosition
	require.NoError(t, st.gdb.First(&again, modelPos.ID).Error)
	assert.Equal(t, gotModel.CloseDecisionID, again.CloseDecisionID)
	assert.Equal(t, gotModel.Leverage, again.Leverage)
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}