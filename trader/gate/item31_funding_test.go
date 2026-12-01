package gate

// Item #31 / C2.1 R2：资金费窗口完整性与空 contract 归属的 fake 用例。
// 真实 Gate account_book 未读取；这里按 Gate 线上响应格式模拟分页、空结果、
// 保留期外窗口与读取失败，核对写库语义（不把“无法确认的空窗口”写成 ledger+0）。

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func setFundingPageSize(t *testing.T, size int) {
	t.Helper()
	previous := fundingPageSize
	fundingPageSize = size
	t.Cleanup(func() { fundingPageSize = previous })
}

func newFundingStore(t *testing.T, positions ...*store.TraderPosition) *store.Store {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "funding-r2.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	for _, pos := range positions {
		require.NoError(t, st.GormDB().Create(pos).Error)
	}
	return st
}

func loadFundingPosition(t *testing.T, st *store.Store, id int64) store.TraderPosition {
	t.Helper()
	var loaded store.TraderPosition
	require.NoError(t, st.GormDB().First(&loaded, id).Error)
	return loaded
}

// 空 contract 的流水无法归属，必须跳过；正负号仍按账户流水累计。
func TestFundingFeeLifecycleSkipsUnattributableEmptyContract(t *testing.T) {
	entry := time.Now().Add(-2 * time.Hour).Unix()
	exit := time.Now().Unix()
	mock := newGateMock()
	mock.accountBook = []map[string]interface{}{
		fundingEntry("", entry+600, "0.5"),             // 空 contract：无法归属，不能计入
		fundingEntry("BTC_USDT", entry+900, "0.001"),   // 匹配：计入
		fundingEntry("BTC_USDT", entry+1800, "-0.004"), // 匹配：计入
		fundingEntry("ETH_USDT", entry+1200, "9.9"),    // 其它合约：不计入
	}
	gt := newLocalGateTrader(t, mock.handler)

	fee, matched, err := gt.FundingFeeForLifecycle("BTCUSDT", entry*1000, exit*1000)
	require.NoError(t, err)
	assert.Equal(t, 2, matched, "空 contract 与其它合约都不得计入匹配数")
	assert.InDelta(t, -0.003, fee, 1e-12, "只累计匹配合约的有符号流水")
}

// 分页正常结束 → Complete=true；达到页数上限仍有满页 → 标记截断。
func TestScanFundingWindowReportsPaginationCompleteness(t *testing.T) {
	entry := time.Now().Add(-2 * time.Hour).Unix()
	exit := time.Now().Unix()
	setFundingPageSize(t, 2)

	mock := newGateMock()
	mock.accountBook = []map[string]interface{}{
		fundingEntry("BTC_USDT", entry+60, "0.001"),
		fundingEntry("BTC_USDT", entry+120, "0.002"),
		fundingEntry("BTC_USDT", entry+180, "-0.001"),
	}
	gt := newLocalGateTrader(t, mock.handler)
	scan, err := gt.ScanFundingForLifecycle("BTCUSDT", entry*1000, exit*1000)
	require.NoError(t, err)
	assert.True(t, scan.Complete, "最后一页不足一页即正常结束")
	assert.Equal(t, "window_complete", scan.Reason)
	assert.Equal(t, 2, scan.Pages)
	assert.Equal(t, 3, scan.Matched)
	assert.InDelta(t, 0.002, scan.Fee, 1e-12)

	// 12 条 > 5 页 × 2 条：模拟分页截断。
	mock.mu.Lock()
	mock.accountBook = mock.accountBook[:0]
	for i := 0; i < 12; i++ {
		mock.accountBook = append(mock.accountBook, fundingEntry("BTC_USDT", entry+60+int64(i), "0.0001"))
	}
	mock.mu.Unlock()
	scan, err = gt.ScanFundingForLifecycle("BTCUSDT", entry*1000, exit*1000)
	require.NoError(t, err)
	assert.False(t, scan.Complete)
	assert.Equal(t, "pagination_truncated", scan.Reason)
	assert.Equal(t, 5, scan.Pages)
	assert.Equal(t, 10, scan.Matched, "只累计 5 页内实际返回的记录")
	assert.InDelta(t, 0.001, scan.Fee, 1e-12)
}

// 空结果 + 分页截断：不得写 ledger+0；保持 unavailable，记录窗口/页数/原因与检查时刻。
func TestSyncPositionFundingKeepsUnavailableForUnconfirmedEmptyWindow(t *testing.T) {
	setFundingPageSize(t, 2)
	now := time.Now().UTC().UnixMilli()
	pos := &store.TraderPosition{
		TraderID: "trader-1", Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.0001,
		EntryQuantity: 0.0001, EntryPrice: 60000, EntryTime: now - 2*3600*1000,
		Status: store.PositionStatusOpen, GrossPnL: 0, EntryFee: 0.01, NetPnL: -0.01,
	}
	st := newFundingStore(t, pos)

	mock := newGateMock()
	// 满页但全部是空 contract：成功响应、无匹配记录、窗口被截断。
	for i := 0; i < 12; i++ {
		mock.accountBook = append(mock.accountBook, fundingEntry("", (now-int64(i)*1000)/1000, "0.0001"))
	}
	gt := newLocalGateTrader(t, mock.handler)
	require.NoError(t, gt.SyncPositionFunding(st, "trader-1"))

	loaded := loadFundingPosition(t, st, pos.ID)
	assert.Equal(t, "unavailable", loaded.FundingSource, "无法确认完整性的空窗口不能写成 ledger+0")
	assert.Zero(t, loaded.FundingFee)
	assert.NotZero(t, loaded.FundingCheckedAt, "查询时刻必须留痕")
	assert.Contains(t, loaded.FundingNote, "pagination_truncated")
	assert.Contains(t, loaded.FundingNote, "empty result not provably complete")
	assert.InDelta(t, -0.01, loaded.NetPnL, 1e-12, "净额仍按毛额−费用，不因未确认的资金费改变")

	// 10 分钟内不重复请求同一历史窗口（funding_checked_at 已记录）。
	var needing []store.TraderPosition
	needing, err := st.Position().PositionsNeedingFunding("trader-1", now+1000, 10*60*1000)
	require.NoError(t, err)
	assert.Empty(t, needing)
}

// 窗口完整且成功无记录：写入真实 0 并标 ledger；保留查询窗口/分页状态。
func TestSyncPositionFundingWritesZeroOnlyForCompleteEmptyWindow(t *testing.T) {
	now := time.Now().UTC().UnixMilli()
	pos := &store.TraderPosition{
		TraderID: "trader-1", Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.0001,
		EntryQuantity: 0.0001, EntryPrice: 60000, EntryTime: now - 2*3600*1000,
		Status: store.PositionStatusOpen, GrossPnL: 0, EntryFee: 0.01,
	}
	st := newFundingStore(t, pos)

	mock := newGateMock() // accountBook 为空：成功读取、无记录
	gt := newLocalGateTrader(t, mock.handler)
	require.NoError(t, gt.SyncPositionFunding(st, "trader-1"))

	loaded := loadFundingPosition(t, st, pos.ID)
	assert.Equal(t, "ledger", loaded.FundingSource)
	assert.Zero(t, loaded.FundingFee)
	assert.NotZero(t, loaded.FundingCheckedAt)
	assert.Contains(t, loaded.FundingNote, "complete=true")
	assert.Contains(t, loaded.FundingNote, "window_complete")
	assert.InDelta(t, -0.01, loaded.NetPnL, 1e-12)
}

// 窗口早于保守保留期下界：即使分页正常结束，空结果也不能当成真实 0。
func TestSyncPositionFundingKeepsUnavailableWhenWindowExceedsRetention(t *testing.T) {
	now := time.Now().UTC().UnixMilli()
	entry := now - 40*24*3600*1000
	pos := &store.TraderPosition{
		TraderID: "trader-1", Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.0001,
		EntryQuantity: 0.0001, EntryPrice: 60000, EntryTime: entry, ExitTime: entry + 3600*1000,
		Status: store.PositionStatusClosed, GrossPnL: 0, EntryFee: 0.01,
	}
	st := newFundingStore(t, pos)

	mock := newGateMock()
	gt := newLocalGateTrader(t, mock.handler)
	require.NoError(t, gt.SyncPositionFunding(st, "trader-1"))

	loaded := loadFundingPosition(t, st, pos.ID)
	assert.Equal(t, "unavailable", loaded.FundingSource)
	assert.Zero(t, loaded.FundingFee)
	assert.Contains(t, loaded.FundingNote, "window_before_retention_lookback")
}

// 读取失败：保持原来源与金额（已有 ledger 不被清掉），记录检查时刻与错误。
func TestSyncPositionFundingReadFailureKeepsExistingLedger(t *testing.T) {
	now := time.Now().UTC().UnixMilli()
	pos := &store.TraderPosition{
		TraderID: "trader-1", Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.0001,
		EntryQuantity: 0.0001, EntryPrice: 60000, EntryTime: now - 2*3600*1000,
		Status: store.PositionStatusOpen, GrossPnL: 0, EntryFee: 0.01,
		FundingFee: -0.005, FundingSource: "ledger", NetPnL: -0.015,
	}
	st := newFundingStore(t, pos)

	mock := newGateMock()
	mock.accountBookFail = &gateAPIFailure{status: 500, label: "INTERNAL", message: "ledger unavailable"}
	gt := newLocalGateTrader(t, mock.handler)
	require.NoError(t, gt.SyncPositionFunding(st, "trader-1"))

	loaded := loadFundingPosition(t, st, pos.ID)
	assert.Equal(t, "ledger", loaded.FundingSource, "读取失败不能把已有 ledger 改成 unavailable/0")
	assert.InDelta(t, -0.005, loaded.FundingFee, 1e-12)
	assert.NotZero(t, loaded.FundingCheckedAt)
	assert.Contains(t, loaded.FundingNote, "read_error")
	assert.Contains(t, loaded.FundingNote, "ledger unavailable")
}

// 部分页有匹配记录：写入已读部分的 ledger，并在 note 明示 partial，不冒充完整窗口。
func TestSyncPositionFundingWritesPartialLedgerWithExplicitNote(t *testing.T) {
	setFundingPageSize(t, 2)
	now := time.Now().UTC().UnixMilli()
	pos := &store.TraderPosition{
		TraderID: "trader-1", Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.0001,
		EntryQuantity: 0.0001, EntryPrice: 60000, EntryTime: now - 2*3600*1000,
		Status: store.PositionStatusOpen, GrossPnL: 0, EntryFee: 0.01,
	}
	st := newFundingStore(t, pos)

	mock := newGateMock()
	for i := 0; i < 12; i++ {
		mock.accountBook = append(mock.accountBook, fundingEntry("BTC_USDT", (now-int64(i)*1000)/1000, "0.001"))
	}
	gt := newLocalGateTrader(t, mock.handler)
	require.NoError(t, gt.SyncPositionFunding(st, "trader-1"))

	loaded := loadFundingPosition(t, st, pos.ID)
	assert.Equal(t, "ledger", loaded.FundingSource)
	assert.InDelta(t, 0.01, loaded.FundingFee, 1e-12, "只累计实际读到的 5 页共 10 条")
	assert.Contains(t, loaded.FundingNote, "partial window")
	assert.Contains(t, loaded.FundingNote, "pagination_truncated")
}
