package store

import (
	"fmt"
	"nofx/canonical"
	"strings"
	"time"

	"gorm.io/gorm"
)

// HistorySummary comprehensive trading history for AI context
type HistorySummary struct {
	TotalTrades    int     `json:"total_trades"`
	WinRate        float64 `json:"win_rate"`
	TotalPnL       float64 `json:"total_pnl"`
	AvgTradeReturn float64 `json:"avg_trade_return"`

	BestSymbols  []SymbolStats `json:"best_symbols"`
	WorstSymbols []SymbolStats `json:"worst_symbols"`

	LongWinRate  float64 `json:"long_win_rate"`
	ShortWinRate float64 `json:"short_win_rate"`
	LongPnL      float64 `json:"long_pnl"`
	ShortPnL     float64 `json:"short_pnl"`

	AvgHoldingMins float64 `json:"avg_holding_mins"`
	BestHoldRange  string  `json:"best_hold_range"`

	RecentWinRate float64 `json:"recent_win_rate"`
	RecentPnL     float64 `json:"recent_pnl"`

	CurrentStreak int `json:"current_streak"`
	MaxWinStreak  int `json:"max_win_streak"`
	MaxLoseStreak int `json:"max_lose_streak"`
}

// GetHistorySummary generates comprehensive AI context summary
func (s *PositionStore) GetHistorySummary(traderID string) (*HistorySummary, error) {
	summary := &HistorySummary{}

	fullStats, err := s.GetFullStats(traderID)
	if err != nil {
		return nil, err
	}
	summary.TotalTrades = fullStats.TotalTrades
	summary.WinRate = fullStats.WinRate
	summary.TotalPnL = fullStats.TotalPnL
	if fullStats.TotalTrades > 0 {
		summary.AvgTradeReturn = fullStats.TotalPnL / float64(fullStats.TotalTrades)
	}

	symbolStats, _ := s.GetSymbolStats(traderID, 20)
	if len(symbolStats) > 0 {
		for i := 0; i < len(symbolStats) && i < 3; i++ {
			if symbolStats[i].TotalPnL > 0 {
				summary.BestSymbols = append(summary.BestSymbols, symbolStats[i])
			}
		}
		for i := len(symbolStats) - 1; i >= 0 && len(summary.WorstSymbols) < 3; i-- {
			if symbolStats[i].TotalPnL < 0 {
				summary.WorstSymbols = append(summary.WorstSymbols, symbolStats[i])
			}
		}
	}

	dirStats, _ := s.GetDirectionStats(traderID)
	for _, d := range dirStats {
		if d.Side == "LONG" {
			summary.LongWinRate = d.WinRate
			summary.LongPnL = d.TotalPnL
		} else if d.Side == "SHORT" {
			summary.ShortWinRate = d.WinRate
			summary.ShortPnL = d.TotalPnL
		}
	}

	holdStats, _ := s.GetHoldingTimeStats(traderID)
	var bestHoldWinRate float64
	for _, h := range holdStats {
		if h.WinRate > bestHoldWinRate && h.TradeCount >= 3 {
			bestHoldWinRate = h.WinRate
			summary.BestHoldRange = h.Range
		}
	}

	// Calculate average holding time
	var positions []TraderPosition
	s.db.Where("trader_id = ? AND status = ? AND exit_time > 0", traderID, "CLOSED").Find(&positions)
	if len(positions) > 0 {
		var totalMins float64
		for _, pos := range positions {
			if pos.ExitTime > 0 {
				totalMins += float64(pos.ExitTime-pos.EntryTime) / 60000.0 // ms to minutes
			}
		}
		summary.AvgHoldingMins = totalMins / float64(len(positions))
	}

	// Recent 20 trades
	var recent []TraderPosition
	s.db.Where("trader_id = ? AND status = ?", traderID, "CLOSED").
		Order("exit_time DESC").Limit(20).Find(&recent)
	for _, pos := range recent {
		summary.RecentPnL += effectiveNetPnL(pos)
		if effectiveNetPnL(pos) > 0 {
			summary.RecentWinRate++
		}
	}
	if len(recent) > 0 {
		summary.RecentWinRate = summary.RecentWinRate / float64(len(recent)) * 100
	}

	// Calculate streaks
	s.calculateStreaks(traderID, summary)

	return summary, nil
}

// calculateStreaks calculates win/loss streaks
func (s *PositionStore) calculateStreaks(traderID string, summary *HistorySummary) {
	var positions []TraderPosition
	err := s.db.Where("trader_id = ? AND status = ?", traderID, "CLOSED").
		Order("exit_time DESC").
		Find(&positions).Error
	if err != nil || len(positions) == 0 {
		return
	}

	var currentStreak, maxWin, maxLose int
	var prevWin *bool
	isFirst := true

	for _, pos := range positions {
		isWin := effectiveNetPnL(pos) > 0

		if isFirst {
			if isWin {
				currentStreak = 1
			} else {
				currentStreak = -1
			}
			isFirst = false
		}

		if prevWin == nil {
			prevWin = &isWin
		} else if *prevWin == isWin {
			if isWin {
				currentStreak++
				if currentStreak > maxWin {
					maxWin = currentStreak
				}
			} else {
				currentStreak--
				if -currentStreak > maxLose {
					maxLose = -currentStreak
				}
			}
		} else {
			if isWin {
				currentStreak = 1
			} else {
				currentStreak = -1
			}
			*prevWin = isWin
		}
	}

	summary.CurrentStreak = currentStreak
	summary.MaxWinStreak = maxWin
	summary.MaxLoseStreak = maxLose
}

// ClosedPnLRecord represents a closed position record from exchange
// All time fields use int64 millisecond timestamps (UTC)
type ClosedPnLRecord struct {
	Symbol      string
	Side        string
	EntryPrice  float64
	ExitPrice   float64
	Quantity    float64
	RealizedPnL float64
	Fee         float64
	Leverage    int
	EntryTime   int64 // Unix milliseconds UTC
	ExitTime    int64 // Unix milliseconds UTC
	OrderID     string
	CloseType   string
	ExchangeID  string
}

// CreateFromClosedPnL creates a closed position record from exchange data
func (s *PositionStore) CreateFromClosedPnL(traderID, exchangeID, exchangeType string, record *ClosedPnLRecord) (bool, error) {
	if record.Symbol == "" {
		return false, nil
	}

	side := strings.ToUpper(record.Side)
	if side == "LONG" || side == "BUY" {
		side = "LONG"
	} else if side == "SHORT" || side == "SELL" {
		side = "SHORT"
	} else {
		return false, nil
	}

	if record.Quantity <= 0 || record.ExitPrice <= 0 || record.EntryPrice <= 0 {
		return false, nil
	}

	exchangePositionID := record.ExchangeID
	if exchangePositionID == "" {
		exchangePositionID = fmt.Sprintf("%s_%s_%d_%.8f", record.Symbol, side, record.ExitTime, record.RealizedPnL)
	}

	exists, err := s.ExistsWithExchangePositionID(exchangeID, exchangePositionID)
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}

	exitTimeMs := record.ExitTime
	entryTimeMs := record.EntryTime

	// Validate timestamps (must be after year 2000 = ~946684800000 ms)
	minValidTime := int64(946684800000) // 2000-01-01 UTC in milliseconds
	if exitTimeMs < minValidTime {
		return false, nil
	}
	if entryTimeMs < minValidTime {
		entryTimeMs = exitTimeMs
	}
	if entryTimeMs > exitTimeMs {
		entryTimeMs = exitTimeMs
	}

	nowMs := time.Now().UTC().UnixMilli()
	// 交易所已给已实现盈亏：按毛额入账；费用为合计值，无法拆到单边时标 legacy_aggregate，
	// 净额按 毛额 − 合计费用 计算（Item #31 / A2）。
	net := record.RealizedPnL - record.Fee
	pos := &TraderPosition{
		TraderID:           traderID,
		ExchangeID:         exchangeID,
		ExchangeType:       exchangeType,
		ExchangePositionID: exchangePositionID,
		Symbol:             record.Symbol,
		Side:               side,
		Quantity:           record.Quantity,
		EntryQuantity:      record.Quantity,
		EntryPrice:         record.EntryPrice,
		EntryTime:          entryTimeMs,
		ExitPrice:          record.ExitPrice,
		ExitOrderID:        record.OrderID,
		ExitTime:           exitTimeMs,
		RealizedPnL:        record.RealizedPnL,
		GrossPnL:           record.RealizedPnL,
		EntryFee:           record.Fee,
		ExitFee:            0,
		NetPnL:             net,
		Fee:                record.Fee,
		PnLSource:          "exchange_reported",
		FeeSource:          "legacy_aggregate",
		Leverage:           record.Leverage,
		Status:             "CLOSED",
		CloseReason:        record.CloseType,
		Source:             "sync",
		CreatedAt:          nowMs,
		UpdatedAt:          nowMs,
	}

	err = s.db.Create(pos).Error
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return false, nil
		}
		return false, fmt.Errorf("failed to create position from closed PnL: %w", err)
	}

	return true, nil
}

// GetLastClosedPositionTime gets the most recent exit time (Unix ms)
func (s *PositionStore) GetLastClosedPositionTime(traderID string) (int64, error) {
	var pos TraderPosition
	err := s.db.Where("trader_id = ? AND status = ? AND exit_time > 0", traderID, "CLOSED").
		Order("exit_time DESC").
		First(&pos).Error

	if err == gorm.ErrRecordNotFound || pos.ExitTime == 0 {
		return time.Now().UTC().Add(-30 * 24 * time.Hour).UnixMilli(), nil
	}
	if err != nil {
		return 0, fmt.Errorf("failed to get last closed position time: %w", err)
	}

	return pos.ExitTime, nil
}

// SyncClosedPositions syncs closed positions from exchange
func (s *PositionStore) SyncClosedPositions(traderID, exchangeID, exchangeType string, records []ClosedPnLRecord) (int, int, error) {
	created, skipped := 0, 0
	for _, record := range records {
		rec := record
		wasCreated, err := s.CreateFromClosedPnL(traderID, exchangeID, exchangeType, &rec)
		if err != nil {
			return created, skipped, fmt.Errorf("failed to sync position: %w", err)
		}
		if wasCreated {
			created++
		} else {
			skipped++
		}
	}
	return created, skipped, nil
}

// UpdateOpenPositionEntryContext 把开仓决策的原依据、失效条件与结构快照绑定到真实仓位生命周期
// （Item #31 / A5）。只更新 OPEN 记录，重启后仍可读。
func (s *PositionStore) UpdateOpenPositionEntryContext(traderID, symbol, side string, openDecisionID int64, reason, invalidation, structure string) error {
	symbol = canonical.Symbol(symbol)
	side = canonical.Side(side)
	updates := map[string]interface{}{
		"open_decision_id": openDecisionID,
		"entry_reason":     reason,
		"invalidation":     invalidation,
		"entry_structure":  structure,
		"updated_at":       time.Now().UTC().UnixMilli(),
	}
	result := s.db.Model(&TraderPosition{}).
		Where("trader_id = ? AND symbol = ? AND side = ? AND status = ?", traderID, symbol, side, PositionStatusOpen).
		Updates(updates)
	if result.Error != nil {
		return fmt.Errorf("failed to persist entry context: %w", result.Error)
	}
	return nil
}

// UpdateOpenPositionCloseDecision 记录平仓决策 ID 与退出来源（model）。
func (s *PositionStore) UpdateOpenPositionCloseDecision(traderID, symbol, side string, closeDecisionID int64, exitSource string) error {
	symbol = canonical.Symbol(symbol)
	side = canonical.Side(side)
	return s.db.Model(&TraderPosition{}).
		Where("trader_id = ? AND symbol = ? AND side = ? AND status = ?", traderID, symbol, side, PositionStatusOpen).
		Updates(map[string]interface{}{
			"close_decision_id": closeDecisionID,
			"exit_source":       exitSource,
			"updated_at":        time.Now().UTC().UnixMilli(),
		}).Error
}

// UpdatePositionProtectionResult 把最近一次保护动作的结构化结果写到真实仓位，供下一轮 prompt 读取。
func (s *PositionStore) UpdatePositionProtectionResult(traderID, symbol, side, summary string, atMs int64) error {
	symbol = canonical.Symbol(symbol)
	side = canonical.Side(side)
	return s.db.Model(&TraderPosition{}).
		Where("trader_id = ? AND symbol = ? AND side = ? AND status = ?", traderID, symbol, side, PositionStatusOpen).
		Updates(map[string]interface{}{
			"last_protection_result": summary,
			"protection_updated_at":  atMs,
			"updated_at":             time.Now().UTC().UnixMilli(),
		}).Error
}

// UpdateClosedPositionStopOrder 记录触发该仓位退出的交易所条件单 ID（Item #31 / A3，H2）。
// 只按真实平仓成交（exit_order_id）定位刚结束的生命周期，避免同一 symbol 的其它仓位串号。
// 已关闭与已对账（RECONCILED）结束的生命周期都可回填：迟到平仓成交走对账回填路径。
func (s *PositionStore) UpdateClosedPositionStopOrder(traderID, symbol, side, exitTradeID string, exitTimeMs int64, stopOrderID string) error {
	if strings.TrimSpace(stopOrderID) == "" {
		return nil
	}
	symbol = canonical.Symbol(symbol)
	side = canonical.Side(side)
	query := s.db.Model(&TraderPosition{}).
		Where("trader_id = ? AND symbol = ? AND side = ? AND status IN ?",
			traderID, symbol, side, []string{PositionStatusClosed, PositionStatusReconciled})
	if strings.TrimSpace(exitTradeID) != "" {
		query = query.Where("(exit_order_id = ? OR (exit_order_id = '' AND exit_time >= ? AND exit_time <= ?))",
			exitTradeID, exitTimeMs-60_000, exitTimeMs+5000)
	} else {
		query = query.Where("exit_time >= ? AND exit_time <= ?", exitTimeMs-60_000, exitTimeMs+5000)
	}
	return query.Updates(map[string]interface{}{
		"stop_order_id":     stopOrderID,
		"stop_order_source": "exchange_trigger",
		"updated_at":        time.Now().UTC().UnixMilli(),
	}).Error
}

// UpdatePositionFunding 写入按账户流水累计的资金费净收入（Item #31 / A2，H5）。
// 重算 net_pnl = gross − entry_fee − exit_fee + funding；source=ledger 表示流水可读。
// 不带完整性说明的旧调用保留 funding_note 不变；新调用用 UpdatePositionFundingWithNote。
func (s *PositionStore) UpdatePositionFunding(id int64, fundingFee float64, source string, checkedAtMs int64) error {
	return s.updatePositionFunding(id, fundingFee, source, nil, checkedAtMs)
}

// UpdatePositionFundingWithNote 写入资金费并附带查询窗口/完整性状态（C2.1 R2）。
func (s *PositionStore) UpdatePositionFundingWithNote(id int64, fundingFee float64, source, note string, checkedAtMs int64) error {
	return s.updatePositionFunding(id, fundingFee, source, &note, checkedAtMs)
}

func (s *PositionStore) updatePositionFunding(id int64, fundingFee float64, source string, note *string, checkedAtMs int64) error {
	var pos TraderPosition
	if err := s.db.First(&pos, id).Error; err != nil {
		return fmt.Errorf("failed to get position for funding update: %w", err)
	}
	net := pos.GrossPnL - pos.EntryFee - pos.ExitFee + fundingFee
	updates := map[string]interface{}{
		"funding_fee":        fundingFee,
		"funding_source":     source,
		"funding_checked_at": checkedAtMs,
		"net_pnl":            net,
		"updated_at":         time.Now().UTC().UnixMilli(),
	}
	if note != nil {
		updates["funding_note"] = *note
	}
	return s.db.Model(&TraderPosition{}).Where("id = ?", id).Updates(updates).Error
}

// UpdatePositionFundingCheck 只记录一次未改变资金费金额的查询结果（C2.1 R2）：
// 读取失败或空结果但窗口完整性无法确认时，保持原 funding_source/funding_fee
// （空来源显式标 unavailable），写入查询时刻与窗口/分页状态，供下一轮与页面核对。
func (s *PositionStore) UpdatePositionFundingCheck(id int64, note string, checkedAtMs int64) error {
	return s.db.Model(&TraderPosition{}).Where("id = ?", id).
		Updates(map[string]interface{}{
			"funding_source":     gorm.Expr("CASE WHEN funding_source = '' THEN 'unavailable' ELSE funding_source END"),
			"funding_checked_at": checkedAtMs,
			"funding_note":       note,
			"updated_at":         time.Now().UTC().UnixMilli(),
		}).Error
}

// PositionsNeedingFunding 返回需要刷新资金费的生命周期：流水来源为空/不可用且超过重试间隔，
// 或仍持仓且最近一次查询超过间隔（跨资金费时点的持仓需要继续累计）。
// 记录 funding_checked_at 后，不可用来源不会每个同步周期都重复请求同一历史窗口（R2）。
func (s *PositionStore) PositionsNeedingFunding(traderID string, nowMs, staleMs int64) ([]TraderPosition, error) {
	var positions []TraderPosition
	err := s.db.Where(
		"trader_id = ? AND entry_time > 0 AND ((funding_source IN ('', 'unavailable') AND (funding_checked_at = 0 OR funding_checked_at < ?)) OR (status = ? AND funding_checked_at < ?))",
		traderID, nowMs-staleMs, PositionStatusOpen, nowMs-staleMs,
	).Find(&positions).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query positions needing funding: %w", err)
	}
	return positions, nil
}

// UpdatePositionProtectionResultByID 按仓位记录 ID 写入保护结果（含已平仓生命周期）。
func (s *PositionStore) UpdatePositionProtectionResultByID(id int64, summary string, atMs int64) error {
	if id == 0 {
		return nil
	}
	return s.db.Model(&TraderPosition{}).Where("id = ?", id).
		Updates(map[string]interface{}{
			"last_protection_result": summary,
			"protection_updated_at":  atMs,
			"updated_at":             time.Now().UTC().UnixMilli(),
		}).Error
}

// UpdateOpenPositionLeverage 写入真实成交杠杆（开仓成交后由 trader 决策路径调用）。
func (s *PositionStore) UpdateOpenPositionLeverage(traderID, symbol, side string, leverage int) error {
	if leverage <= 0 {
		return nil
	}
	symbol = canonical.Symbol(symbol)
	side = canonical.Side(side)
	return s.db.Model(&TraderPosition{}).
		Where("trader_id = ? AND symbol = ? AND side = ? AND status = ?", traderID, symbol, side, PositionStatusOpen).
		Updates(map[string]interface{}{
			"leverage":        leverage,
			"leverage_source": "decision",
			"updated_at":      time.Now().UTC().UnixMilli(),
		}).Error
}
