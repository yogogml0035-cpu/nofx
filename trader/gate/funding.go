package gate

// 资金费采集（Item #31 / A2，H5；C2.1 R2）：Gate 合约账户流水的 fund 类型记录按仓位生命周期累计，
// 正负号沿用账户流水的真实符号（收入为正、支出为负）。
//
// 完整性口径：只有分页正常结束、且查询窗口不早于可保守确认的保留期下界时，才把
// “成功但无记录”当作真实 0（ledger）；分页截断、窗口早于保留期下界或查询失败时保持
// unavailable，并记录查询窗口、页数与完整性原因（funding_note / funding_checked_at）。
// 真实 Gate account_book 未在本次修复中读取；证据以 fake 覆盖（见 item31_funding_test.go）。

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"nofx/logger"
	"nofx/store"

	"github.com/antihax/optional"
	"github.com/gate/gateapi-go/v7"
)

// 分页与保留期口径。PageSize/MaxPages 为变量只为测试模拟截断；生产值固定为 1000/5。
var (
	fundingPageSize = 1000
	fundingMaxPages = 5
)

// fundingRetentionLookback 是“窗口完整性可确认”的保守下界：早于该回溯范围的窗口即使
// 分页正常结束，也可能已超出交易所流水保留期，空结果不能当作真实 0。该值是本实现的
// 保守保护阈值，不是 Gate 官方保留期承诺（未在本次修复中读取真实流水验证）。
const fundingRetentionLookback = 30 * 24 * time.Hour

// FundingEntry 是一条账户资金费流水。
type FundingEntry struct {
	TimeMs   int64
	Change   float64
	Contract string
	Text     string
}

// FundingWindowScan 是一次资金费窗口读取的结果与完整性元数据（R2）。
type FundingWindowScan struct {
	Entries  []FundingEntry
	Fee      float64
	Matched  int
	FromMs   int64
	ToMs     int64
	Pages    int
	Complete bool
	// Reason: window_complete / pagination_truncated / window_before_retention_lookback /
	// invalid_window（具体取值见 scanFundingEntries）。
	Reason string
}

// ListFundingEntries 读取指定合约在 [fromMs, toMs] 内的资金费流水（只读）。
// 保留原签名给只关心流水的调用方；完整性元数据用 ScanFundingEntries。
func (t *GateTrader) ListFundingEntries(contract string, fromMs, toMs int64) ([]FundingEntry, error) {
	scan, err := t.ScanFundingEntries(contract, fromMs, toMs)
	return scan.Entries, err
}

// ScanFundingEntries 读取资金费流水并报告分页/保留期完整性（R2）。
// 分页上限 5 页（5000 条）；达到上限时标记 pagination_truncated，不静默当作完整窗口。
func (t *GateTrader) ScanFundingEntries(contract string, fromMs, toMs int64) (FundingWindowScan, error) {
	scan := FundingWindowScan{FromMs: fromMs, ToMs: toMs, Reason: "window_complete"}
	if fromMs <= 0 || toMs <= 0 || toMs < fromMs {
		scan.Reason = "invalid_window"
		return scan, fmt.Errorf("invalid funding window [%d, %d]", fromMs, toMs)
	}
	contract = t.convertSymbol(contract)
	pageSize := fundingPageSize
	if pageSize <= 0 {
		pageSize = 1000
	}
	maxPages := fundingMaxPages
	if maxPages <= 0 {
		maxPages = 5
	}
	entries := make([]FundingEntry, 0)
	for page := 0; page < maxPages; page++ {
		opts := &gateapi.ListFuturesAccountBookOpts{
			Contract: optional.NewString(contract),
			Type_:    optional.NewString("fund"),
			From:     optional.NewInt64(fromMs / 1000),
			To:       optional.NewInt64(toMs / 1000),
			Limit:    optional.NewInt32(int32(pageSize)),
			Offset:   optional.NewInt32(int32(page * pageSize)),
		}
		rows, _, err := t.client.FuturesApi.ListFuturesAccountBook(t.ctx, "usdt", opts)
		if err != nil {
			scan.Entries = entries
			scan.Pages = page + 1
			scan.Complete = false
			scan.Reason = "read_error"
			return scan, fmt.Errorf("failed to read account book funding entries: %w", err)
		}
		scan.Pages = page + 1
		for _, row := range rows {
			change, err := strconv.ParseFloat(row.Change, 64)
			if err != nil || math.IsNaN(change) || math.IsInf(change, 0) {
				scan.Entries = entries
				scan.Pages = page + 1
				scan.Complete = false
				scan.Reason = "invalid_change"
				return scan, fmt.Errorf("invalid funding change %q at %v", row.Change, row.Time)
			}
			entries = append(entries, FundingEntry{
				TimeMs: int64(row.Time * 1000), Change: change, Contract: row.Contract, Text: row.Text,
			})
		}
		if len(rows) < pageSize {
			scan.Complete = true
			break
		}
		if page == maxPages-1 {
			scan.Complete = false
			scan.Reason = "pagination_truncated"
			logger.Warnf("  [Gate] Funding entries for %s exceed %d pages in [%d, %d]; window truncated",
				contract, maxPages, fromMs, toMs)
		}
	}
	if scan.Complete {
		retentionFloor := time.Now().UTC().Add(-fundingRetentionLookback).UnixMilli()
		if fromMs < retentionFloor {
			scan.Complete = false
			scan.Reason = "window_before_retention_lookback"
		}
	}
	scan.Entries = entries
	return scan, nil
}

// ScanFundingForLifecycle 累计该仓位生命周期内的资金费净收入并保留完整性元数据（R2）。
// 只统计合约非空且完全匹配的流水（空 contract 无法归属，跳过而不猜测）。
func (t *GateTrader) ScanFundingForLifecycle(contract string, entryMs, exitMs int64) (FundingWindowScan, error) {
	contract = t.convertSymbol(contract)
	if exitMs <= 0 {
		exitMs = time.Now().UTC().UnixMilli()
	}
	scan, err := t.ScanFundingEntries(contract, entryMs, exitMs)
	if err != nil {
		return scan, err
	}
	for _, entry := range scan.Entries {
		if strings.TrimSpace(entry.Contract) == "" || entry.Contract != contract {
			continue
		}
		if entry.TimeMs < entryMs || entry.TimeMs > exitMs {
			continue
		}
		scan.Fee += entry.Change
		scan.Matched++
	}
	return scan, nil
}

// FundingFeeForLifecycle 累计该仓位生命周期内的资金费净收入（保留原签名）。
// 只统计合约匹配的流水；空 contract 跳过（与注释一致，C2.1 R2）。
func (t *GateTrader) FundingFeeForLifecycle(contract string, entryMs, exitMs int64) (fee float64, matched int, err error) {
	scan, err := t.ScanFundingForLifecycle(contract, entryMs, exitMs)
	if err != nil {
		return 0, 0, err
	}
	return scan.Fee, scan.Matched, nil
}

// fundingWindowNote 是写入 funding_note 的结构化完整性说明（R2）。
func fundingWindowNote(scan FundingWindowScan, emptyKeptSource bool, readErr error) string {
	parts := []string{fmt.Sprintf("window=[%d,%d] pages=%d complete=%t reason=%s",
		scan.FromMs, scan.ToMs, scan.Pages, scan.Complete, scan.Reason)}
	if readErr != nil {
		parts = append(parts, "read_error="+readErr.Error())
	}
	if emptyKeptSource {
		parts = append(parts, "empty result not provably complete; funding_source kept unavailable, ledger+0 not written")
	}
	if scan.Matched > 0 && !scan.Complete {
		parts = append(parts, fmt.Sprintf("partial window: fee sums %d matched ledger entries only", scan.Matched))
	}
	return strings.Join(parts, "; ")
}

// SyncPositionFunding 为需要刷新的仓位读取账户流水并累计资金费（只读）。
//
// 语义（R2）：
//   - 读取失败：保持原来源（unavailable），记录 funding_checked_at/窗口/错误；
//   - 成功但无匹配记录且窗口不完整：保持 unavailable，不写 ledger+0；
//   - 成功且窗口完整（含空结果）：写 ledger（空结果为真实 0）；
//   - 成功但仅读到部分页：写入已读部分的 ledger，并在 funding_note 标明 partial。
//
// 真实 Gate 流水未在本次修复中读取，报告按未验证处理。
func (t *GateTrader) SyncPositionFunding(st *store.Store, traderID string) error {
	if st == nil {
		return nil
	}
	nowMs := time.Now().UTC().UnixMilli()
	positions, err := st.Position().PositionsNeedingFunding(traderID, nowMs, 10*60*1000)
	if err != nil {
		return err
	}
	for _, pos := range positions {
		exitMs := pos.ExitTime
		if exitMs <= 0 {
			exitMs = nowMs
		}
		scan, scanErr := t.ScanFundingForLifecycle(pos.Symbol, pos.EntryTime, exitMs)
		if scanErr != nil {
			logger.Infof("  ⚠️ Funding fees unavailable for position %d (%s): %v", pos.ID, pos.Symbol, scanErr)
			if noteErr := st.Position().UpdatePositionFundingCheck(pos.ID, fundingWindowNote(scan, false, scanErr), nowMs); noteErr != nil {
				logger.Infof("  ⚠️ Failed to persist funding check for position %d: %v", pos.ID, noteErr)
			}
			continue
		}
		if scan.Matched == 0 && !scan.Complete {
			// “成功但无记录”且窗口完整性无法确认：保持 unavailable，不伪造 ledger+0。
			if noteErr := st.Position().UpdatePositionFundingCheck(pos.ID, fundingWindowNote(scan, true, nil), nowMs); noteErr != nil {
				logger.Infof("  ⚠️ Failed to persist funding check for position %d: %v", pos.ID, noteErr)
			}
			continue
		}
		if err := st.Position().UpdatePositionFundingWithNote(pos.ID, scan.Fee, "ledger", fundingWindowNote(scan, false, nil), nowMs); err != nil {
			logger.Infof("  ⚠️ Failed to persist funding fee for position %d: %v", pos.ID, err)
		}
	}
	return nil
}
