package gate

// 资金费采集（Item #31 / A2，H5）：Gate 合约账户流水的 fund 类型记录按仓位生命周期累计，
// 正负号沿用账户流水的真实符号（收入为正、支出为负）。读不到流水时保持 unavailable，
// 不把 0 当成真实资金费。历史迁移无法自动取得的行由 store 标 unavailable。

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"nofx/logger"
	"nofx/store"

	"github.com/antihax/optional"
	"github.com/gate/gateapi-go/v7"
)

// FundingEntry 是一条账户资金费流水。
type FundingEntry struct {
	TimeMs   int64
	Change   float64
	Contract string
	Text     string
}

// ListFundingEntries 读取指定合约在 [fromMs, toMs] 内的资金费流水（只读）。
// 分页上限 5 页（5000 条）；超过时返回已读取部分并记录警告，不静默截断。
func (t *GateTrader) ListFundingEntries(contract string, fromMs, toMs int64) ([]FundingEntry, error) {
	if fromMs <= 0 || toMs <= 0 || toMs < fromMs {
		return nil, fmt.Errorf("invalid funding window [%d, %d]", fromMs, toMs)
	}
	contract = t.convertSymbol(contract)
	const pageSize = 1000
	entries := make([]FundingEntry, 0)
	for page := 0; page < 5; page++ {
		opts := &gateapi.ListFuturesAccountBookOpts{
			Contract: optional.NewString(contract),
			Type_:    optional.NewString("fund"),
			From:     optional.NewInt64(fromMs / 1000),
			To:       optional.NewInt64(toMs / 1000),
			Limit:    optional.NewInt32(pageSize),
			Offset:   optional.NewInt32(int32(page * pageSize)),
		}
		rows, _, err := t.client.FuturesApi.ListFuturesAccountBook(t.ctx, "usdt", opts)
		if err != nil {
			return nil, fmt.Errorf("failed to read account book funding entries: %w", err)
		}
		for _, row := range rows {
			change, err := strconv.ParseFloat(row.Change, 64)
			if err != nil || math.IsNaN(change) || math.IsInf(change, 0) {
				return nil, fmt.Errorf("invalid funding change %q at %v", row.Change, row.Time)
			}
			entries = append(entries, FundingEntry{
				TimeMs: int64(row.Time * 1000), Change: change, Contract: row.Contract, Text: row.Text,
			})
		}
		if len(rows) < pageSize {
			return entries, nil
		}
	}
	logger.Warnf("  [Gate] Funding entries for %s exceed 5 pages in [%d, %d]; window truncated", contract, fromMs, toMs)
	return entries, nil
}

// FundingFeeForLifecycle 累计该仓位生命周期内的资金费净收入。
// 只统计合约匹配（为空的历史流水无法归属，跳过而不猜测）。
func (t *GateTrader) FundingFeeForLifecycle(contract string, entryMs, exitMs int64) (fee float64, matched int, err error) {
	contract = t.convertSymbol(contract)
	if exitMs <= 0 {
		exitMs = time.Now().UTC().UnixMilli()
	}
	entries, err := t.ListFundingEntries(contract, entryMs, exitMs)
	if err != nil {
		return 0, 0, err
	}
	for _, entry := range entries {
		if entry.Contract != "" && entry.Contract != contract {
			continue
		}
		if entry.TimeMs < entryMs || entry.TimeMs > exitMs {
			continue
		}
		fee += entry.Change
		matched++
	}
	return fee, matched, nil
}

// SyncPositionFunding 为需要刷新的仓位读取账户流水并累计资金费（只读）。
// 读取失败的仓位保持 unavailable（不写 0），成功但无记录的仓位记 ledger + 0。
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
		fee, _, err := t.FundingFeeForLifecycle(pos.Symbol, pos.EntryTime, exitMs)
		if err != nil {
			logger.Infof("  ⚠️ Funding fees unavailable for position %d (%s): %v", pos.ID, pos.Symbol, err)
			continue
		}
		if err := st.Position().UpdatePositionFunding(pos.ID, fee, "ledger", nowMs); err != nil {
			logger.Infof("  ⚠️ Failed to persist funding fee for position %d: %v", pos.ID, err)
		}
	}
	return nil
}
