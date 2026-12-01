package store

// Item #31 复核修复（H1/H2/H4/H5/H7）的迁移与读取测试：真实记录可推导的字段被回填，
// 无法定位的字段标 unavailable，不伪造；迁移幂等；大整数订单 ID 以十进制字符串输出。

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func backfillPrompt(snapshot string, tfLast map[string]string) string {
	prompt := "Time: " + snapshot + " UTC | Period: #171 | Runtime: 500 minutes\n\n"
	prompt += "Account: Equity 107.30 | Balance 106.11 (98.9%) | PnL -0.03% | Margin 1.1% | Positions 1\n\n"
	prompt += "=== BTCUSDT Market Data ===\n\ncurrent_price = 59524.1000\n\n"
	for _, tf := range []string{"5M", "15M", "1H", "4H"} {
		last := tfLast[tf]
		prompt += "=== " + tf + " Timeframe (oldest → latest) ===\n\n"
		prompt += "Time(UTC)      Open      High      Low       Close     Volume(USDT)\n"
		prompt += last + " 1.0000 1.0000 1.0000 1.0000 100.00\n"
		prompt += "\n"
	}
	return prompt
}

func TestFindOpenDecisionContextFallsBackToCotTraceAndDecisionJSON(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "decision-context.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	entry := time.Date(2026, 11, 28, 16, 51, 44, 0, time.UTC)
	require.NoError(t, st.Decision().LogDecision(&DecisionRecord{
		TraderID: "trader-1", CycleNumber: 170, Timestamp: entry.Add(2 * time.Second),
		CoTTrace:     "**一、背景定性** 4H 偏空筑底；15M 未收线，按数据规则不当作已确认结构。",
		DecisionJSON: `[{"symbol":"BTCUSDT","action":"open_long","leverage":5,"stop_loss":59430,"take_profit":60100,"confidence":76,"reasoning":"","invalidation":"back below 59430"}]`,
		Decisions: []DecisionAction{{
			Action: "open_long", Symbol: "BTCUSDT", Leverage: 5, StopLoss: 59430, TakeProfit: 60100,
			Timestamp: entry, Success: true,
		}},
	}))

	id, reason, invalidation, ok := st.Decision().FindOpenDecisionContext("trader-1", "BTC_USDT", entry.UnixMilli())
	require.True(t, ok)
	assert.NotZero(t, id)
	assert.Contains(t, reason, "15M 未收线", "action 无 reasoning 时必须回退同一记录的 cot_trace 摘要")
	assert.Equal(t, "back below 59430", invalidation, "invalidation 从 decision_json 回退")
}

func TestMigratePositionBackfillPersistsRealContextAndMarksUnavailable(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "backfill.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	entry := time.Date(2026, 11, 28, 16, 51, 44, 0, time.UTC).UnixMilli()
	exit := entry + 291_000
	snapshot := "2026-11-28 16:55:08"
	tfLast := map[string]string{"5M": "11-28 16:50", "15M": "11-28 16:45", "1H": "11-28 15:00", "4H": "11-28 12:00"}

	// 开仓决策（cycle 170）：与 #175 相同的形态——action 没有 reasoning/invalidation，CoT 有正文。
	open := &DecisionRecord{
		TraderID: "trader-1", CycleNumber: 170, Timestamp: time.UnixMilli(entry + 2000).UTC(),
		CoTTrace:     "15M 未收线（16:45-17:00），按数据规则不当作已确认结构；5M 放量突破，一次性入场。",
		DecisionJSON: `[{"symbol":"BTCUSDT","action":"open_long","leverage":5,"stop_loss":59430,"take_profit":60100,"confidence":76,"reasoning":""}]`,
		Decisions: []DecisionAction{{
			Action: "open_long", Symbol: "BTCUSDT", Leverage: 5, StopLoss: 59430, TakeProfit: 60100,
			Timestamp: time.UnixMilli(entry + 2000).UTC(), Success: true,
		}},
		InputPrompt: backfillPrompt(snapshot, tfLast),
	}
	require.NoError(t, st.Decision().LogDecision(open))

	// 后续一轮保护更新被拒（AUTO_USER_EXIST_POSITION_ORDER），应回填为最近一次保护失败。
	failedAt := time.UnixMilli(entry + 60_000).UTC()
	require.NoError(t, st.Decision().LogDecision(&DecisionRecord{
		TraderID: "trader-1", CycleNumber: 171, Timestamp: failedAt,
		Decisions: []DecisionAction{{
			Action: "update_stop_loss", Symbol: "BTC_USDT", StopLoss: 59465, Success: false,
			Error: "failed to place protective order: label: AUTO_USER_EXIST_POSITION_ORDER", Timestamp: failedAt,
		}},
	}))

	pos := &TraderPosition{
		TraderID: "trader-1", Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.0001, EntryQuantity: 0.0001,
		EntryPrice: 59501.1, ExitPrice: 59528.2, EntryTime: entry, ExitTime: exit,
		Status: PositionStatusClosed, Source: "sync", OpenDecisionID: open.ID, ExitSource: "exchange_stop",
		EntryOrderID: "899737058", Fee: 0.005951465,
	}
	require.NoError(t, st.gdb.Create(pos).Error)
	// 真实成交在入场时刻，entry_order_id 能精确命中 -> entry_fill。
	require.NoError(t, st.gdb.Create(&TraderFill{
		TraderID: "trader-1", OrderID: 1, ExchangeOrderID: "36028841604892880", ExchangeTradeID: "899737058",
		Symbol: "BTCUSDT", Side: "BUY", Price: 59501.1, Quantity: 0.0001, QuoteQuantity: 5.95,
		Commission: 0.002975055, CommissionAsset: "USDT", CreatedAt: entry,
	}).Error)

	// 三笔调查证据里的止损条件单之一（position 8 的真实时刻）。
	stopEntry := int64(1795878694000)
	stopExit := int64(1795880868000)
	stopPos := &TraderPosition{
		TraderID: "trader-1", Symbol: "BTCUSDT", Side: "SHORT", Quantity: 0.0001, EntryQuantity: 0.0001,
		EntryPrice: 59325.7, ExitPrice: 59470.4, EntryTime: stopEntry, ExitTime: stopExit,
		Status: PositionStatusClosed, ExitSource: "exchange_stop",
	}
	require.NoError(t, st.gdb.Create(stopPos).Error)

	// 无法定位条件单 ID 的止损退出：保持空并标 unavailable。
	unknownStop := &TraderPosition{
		TraderID: "trader-1", Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.0001, EntryQuantity: 0.0001,
		EntryPrice: 59000, ExitPrice: 58900, EntryTime: exit + 1000, ExitTime: exit + 60_000,
		Status: PositionStatusClosed, ExitSource: "exchange_stop",
	}
	require.NoError(t, st.gdb.Create(unknownStop).Error)

	require.NoError(t, st.Position().migratePositionBackfill())

	var loaded TraderPosition
	require.NoError(t, st.gdb.First(&loaded, pos.ID).Error)
	assert.Equal(t, "entry_fill", loaded.EntryTimeSource)
	assert.Contains(t, loaded.EntryReason, "15M 未收线")
	assert.Contains(t, loaded.Invalidation, "59430")
	assert.Contains(t, loaded.EntryStructure, "15M open")
	assert.Contains(t, loaded.EntryStructure, "5M closed")
	assert.Contains(t, loaded.LastProtectionResult, "AUTO_USER_EXIST_POSITION_ORDER")
	assert.Contains(t, loaded.LastProtectionResult, "status=rejected")
	assert.Equal(t, failedAt.UnixMilli(), loaded.ProtectionUpdatedAt)
	assert.Equal(t, "unavailable", loaded.FundingSource)

	var matchedStop TraderPosition
	require.NoError(t, st.gdb.First(&matchedStop, stopPos.ID).Error)
	assert.Equal(t, "2126700339347329024", matchedStop.StopOrderID)
	assert.Equal(t, "investigation_evidence", matchedStop.StopOrderSource)

	var unknown TraderPosition
	require.NoError(t, st.gdb.First(&unknown, unknownStop.ID).Error)
	assert.Empty(t, unknown.StopOrderID, "无法确定的条件单 ID 不得伪造")
	assert.Equal(t, "unavailable", unknown.StopOrderSource)
	assert.Contains(t, unknown.LastProtectionResult, "unavailable")

	// 幂等：再次执行不改变已写入的真实值。
	require.NoError(t, st.Position().migratePositionBackfill())
	var again TraderPosition
	require.NoError(t, st.gdb.First(&again, pos.ID).Error)
	assert.Equal(t, loaded.EntryReason, again.EntryReason)
	assert.Equal(t, loaded.LastProtectionResult, again.LastProtectionResult)
	assert.Equal(t, loaded.EntryStructure, again.EntryStructure)
}

func TestDecisionOrderIDsBecomeDecimalStrings(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "ids.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	const bigID = int64(2126837518513999872) // > 2^53
	require.NoError(t, st.gdb.Exec(`INSERT INTO decision_records (trader_id, cycle_number, timestamp, decisions)
		VALUES (?, ?, ?, ?)`, "trader-1", 1, time.Now().UTC(),
		`[{"action":"close_long","symbol":"BTC_USDT","order_id":2126837518513999872,"success":true}]`).Error)

	records, err := st.Decision().GetLatestRecords("trader-1", 10)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Len(t, records[0].Decisions, 1)
	assert.Equal(t, bigID, records[0].Decisions[0].OrderID, "数字字段保留兼容")
	assert.Equal(t, "2126837518513999872", records[0].Decisions[0].OrderIDString, "API 读取路径生成规范十进制字符串")

	// 迁移把字符串写回持久化 JSON，重复执行幂等。
	require.NoError(t, st.Decision().migrateDecisionActionIDs())
	var raw string
	require.NoError(t, st.gdb.Table("decision_records").Select("decisions").Where("trader_id = ?", "trader-1").Scan(&raw).Error)
	var actions []DecisionAction
	require.NoError(t, json.Unmarshal([]byte(raw), &actions))
	assert.Equal(t, "2126837518513999872", actions[0].OrderIDString)
	require.NoError(t, st.Decision().migrateDecisionActionIDs())
	var rawAgain string
	require.NoError(t, st.gdb.Table("decision_records").Select("decisions").Where("trader_id = ?", "trader-1").Scan(&rawAgain).Error)
	assert.Equal(t, raw, rawAgain, "重复迁移不改变已规范化的 JSON")
}

func TestUpdatePositionFundingRecomputesNet(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "funding.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	pos := &TraderPosition{
		TraderID: "trader-1", Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.0001, EntryQuantity: 0.0001,
		EntryPrice: 60000, EntryTime: time.Now().UTC().UnixMilli(), Status: PositionStatusOpen,
		GrossPnL: 0.00271, EntryFee: 0.002975055, ExitFee: 0.002976410,
	}
	require.NoError(t, st.gdb.Create(pos).Error)
	require.NoError(t, st.Position().UpdatePositionFunding(pos.ID, -0.001, "ledger", time.Now().UnixMilli()))
	var loaded TraderPosition
	require.NoError(t, st.gdb.First(&loaded, pos.ID).Error)
	assert.InDelta(t, -0.001, loaded.FundingFee, 1e-12)
	assert.Equal(t, "ledger", loaded.FundingSource)
	assert.InDelta(t, 0.00271-0.002975055-0.002976410-0.001, loaded.NetPnL, 1e-12)
}
