package store

import (
	"fmt"
	"math"
	"strings"
)

// TraderStats trading statistics metrics
type TraderStats struct {
	TotalTrades    int     `json:"total_trades"`
	WinTrades      int     `json:"win_trades"`
	LossTrades     int     `json:"loss_trades"`
	WinRate        float64 `json:"win_rate"`
	ProfitFactor   float64 `json:"profit_factor"`
	SharpeRatio    float64 `json:"sharpe_ratio"`
	TotalPnL       float64 `json:"total_pnl"`
	TotalGross     float64 `json:"total_gross"`
	TotalFee       float64 `json:"total_fee"`
	ZeroTrades     int     `json:"zero_trades"`
	AvgWin         float64 `json:"avg_win"`
	AvgLoss        float64 `json:"avg_loss"`
	MaxDrawdownPct float64 `json:"max_drawdown_pct"`
	// PnLBasis 统计口径：net = 毛额 − 双边手续费 + 资金费（Item #31 / A2）。
	PnLBasis string `json:"pnl_basis"`
	// RunID 统计覆盖的运行段；空表示全部可归属记录。
	RunID string `json:"run_id,omitempty"`
	// 统计范围元数据（Item #31 / C2.1 R5）：页面必须能标明 trader、范围、窗口起止与资金基线口径。
	TraderID string `json:"trader_id,omitempty"`
	// Scope: all_closed（该 trader 全部已平仓记录）/ run（仅指定运行段）。
	Scope string `json:"scope,omitempty"`
	// WindowStartMs / WindowEndMs: 统计窗口的首笔入场与末笔退出（Unix ms，0=无记录）。
	WindowStartMs int64 `json:"window_start_ms,omitempty"`
	WindowEndMs   int64 `json:"window_end_ms,omitempty"`
	// InitialBalance: 该 trader 的资金基线（初始余额，USDT）；0 表示未配置/不可读。
	InitialBalance float64 `json:"initial_balance,omitempty"`
	// FundingRecorded / FundingUnavailable: 窗口内资金费来源为 ledger / unavailable 的记录数。
	FundingRecorded    int `json:"funding_recorded"`
	FundingUnavailable int `json:"funding_unavailable"`
	// FundingBasis 说明资金费口径：有流水才计入净额，无法确认的记录单列而不伪造 0。
	FundingBasis string `json:"funding_basis,omitempty"`
}

// effectiveNetPnL 返回一条已平仓记录的净额。
// 新记录与迁移后的记录由 net_pnl 提供；尚未迁移的旧记录按 毛额−费用 回退（不隐藏费用）。
func effectiveNetPnL(pos TraderPosition) float64 {
	if pos.PnLSource != "" {
		return pos.NetPnL
	}
	return pos.RealizedPnL - pos.Fee
}

// GetPositionStats gets position statistics
func (s *PositionStore) GetPositionStats(traderID string) (map[string]interface{}, error) {
	stats := make(map[string]interface{})

	var positions []TraderPosition
	if err := s.db.Where("trader_id = ? AND status = ?", traderID, "CLOSED").Find(&positions).Error; err != nil {
		return nil, err
	}

	var wins, total, zero int
	var totalNet, totalFee, totalGross float64
	for _, pos := range positions {
		total++
		net := effectiveNetPnL(pos)
		totalNet += net
		totalFee += pos.Fee
		totalGross += pos.GrossPnL
		if net > 0 {
			wins++
		} else if net == 0 {
			zero++
		}
	}

	stats["total_trades"] = total
	stats["win_trades"] = wins
	stats["total_pnl"] = totalNet
	stats["total_gross"] = totalGross
	stats["total_fee"] = totalFee
	stats["zero_trades"] = zero
	stats["pnl_basis"] = "net"
	if total > 0 {
		stats["win_rate"] = float64(wins) / float64(total) * 100
	} else {
		stats["win_rate"] = 0.0
	}

	return stats, nil
}

// GetFullStats gets complete trading statistics.
// 胜率、盈亏因子、夏普与回撤都以净额计算，并与提示词/页面标注同一口径（Item #31 / A2）。
func (s *PositionStore) GetFullStats(traderID string) (*TraderStats, error) {
	return s.GetFullStatsForRun(traderID, "")
}

// GetFullStatsForRun 只统计可归属指定运行段（runID 为空表示该 trader 全部记录）的已平仓记录。
func (s *PositionStore) GetFullStatsForRun(traderID, runID string) (*TraderStats, error) {
	stats := &TraderStats{PnLBasis: "net", RunID: runID, TraderID: traderID, Scope: "all_closed",
		FundingBasis: "funding included only from readable ledger; unavailable lifecycles are counted separately and never written as 0"}
	if runID != "" {
		stats.Scope = "run"
	}
	var traderBaseline struct {
		InitialBalance float64 `gorm:"column:initial_balance"`
	}
	if err := s.db.Table("traders").Select("initial_balance").Where("id = ?", traderID).Scan(&traderBaseline).Error; err == nil {
		stats.InitialBalance = traderBaseline.InitialBalance
	}

	query := s.db.Where("trader_id = ? AND status = ?", traderID, "CLOSED")
	if runID != "" {
		query = query.Where("run_id = ?", runID)
	}
	var count int64
	if err := query.Model(&TraderPosition{}).Count(&count).Error; err != nil {
		return nil, err
	}
	if count == 0 {
		return stats, nil
	}

	var positions []TraderPosition
	err := s.db.Where("trader_id = ? AND status = ?", traderID, "CLOSED").
		Order("exit_time ASC").
		Find(&positions).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query position statistics: %w", err)
	}

	var pnls []float64
	var totalWin, totalLoss float64

	for _, pos := range positions {
		if runID != "" && pos.RunID != runID {
			continue
		}
		net := effectiveNetPnL(pos)
		stats.TotalTrades++
		stats.TotalPnL += net
		stats.TotalGross += pos.GrossPnL
		stats.TotalFee += pos.Fee
		pnls = append(pnls, net)
		if pos.EntryTime > 0 && (stats.WindowStartMs == 0 || pos.EntryTime < stats.WindowStartMs) {
			stats.WindowStartMs = pos.EntryTime
		}
		if pos.ExitTime > 0 && pos.ExitTime > stats.WindowEndMs {
			stats.WindowEndMs = pos.ExitTime
		}
		switch pos.FundingSource {
		case "ledger":
			stats.FundingRecorded++
		case "unavailable":
			stats.FundingUnavailable++
		}

		if net > 0 {
			stats.WinTrades++
			totalWin += net
		} else if net < 0 {
			stats.LossTrades++
			totalLoss += -net
		} else {
			stats.ZeroTrades++
		}
	}

	if stats.TotalTrades > 0 {
		stats.WinRate = float64(stats.WinTrades) / float64(stats.TotalTrades) * 100
	}
	if totalLoss > 0 {
		stats.ProfitFactor = totalWin / totalLoss
	}
	if stats.WinTrades > 0 {
		stats.AvgWin = totalWin / float64(stats.WinTrades)
	}
	if stats.LossTrades > 0 {
		stats.AvgLoss = totalLoss / float64(stats.LossTrades)
	}
	if len(pnls) > 1 {
		stats.SharpeRatio = calculateSharpeRatioFromPnls(pnls)
	}
	if len(pnls) > 0 {
		stats.MaxDrawdownPct = calculateMaxDrawdownFromPnls(pnls)
	}

	return stats, nil
}

// RecentTrade recent trade record
type RecentTrade struct {
	Symbol     string  `json:"symbol"`
	Side       string  `json:"side"`
	EntryPrice float64 `json:"entry_price"`
	ExitPrice  float64 `json:"exit_price"`
	// RealizedPnL 沿用字段名承载净额（Profit = 净额，Item #31 / A2）；毛额单独给出。
	RealizedPnL float64 `json:"realized_pnl"`
	GrossPnL    float64 `json:"gross_pnl"`
	NetPnL      float64 `json:"net_pnl"`
	EntryFee    float64 `json:"entry_fee"`
	ExitFee     float64 `json:"exit_fee"`
	FundingFee  float64 `json:"funding_fee"`
	// PnLPct 保证金收益率（净额 ÷ 开仓保证金），口径随 PnLPctBasis 标注。
	PnLPct       float64 `json:"pnl_pct"`
	PnLPctBasis  string  `json:"pnl_pct_basis"`
	Leverage     int     `json:"leverage"`
	EntryTime    int64   `json:"entry_time"`
	ExitTime     int64   `json:"exit_time"`
	HoldDuration string  `json:"hold_duration"`
	HoldSeconds  int64   `json:"hold_seconds"`
	// ExitSource 退出来源：model / exchange_stop / manual / unknown。
	ExitSource string `json:"exit_source"`
	// CloseReason 平仓原因（同步/对账/模型等）。
	CloseReason string `json:"close_reason"`
	// OpenDecisionID / CloseDecisionID 对应决策记录 ID，0 = 未知。
	OpenDecisionID  int64 `json:"open_decision_id"`
	CloseDecisionID int64 `json:"close_decision_id"`
	// PnLSource 毛额来源，unknown 字段不伪造（Item #31 / A3）。
	PnLSource string `json:"pnl_source"`
}

// GetRecentTrades gets recent closed trades
func (s *PositionStore) GetRecentTrades(traderID string, limit int) ([]RecentTrade, error) {
	var positions []TraderPosition
	err := s.db.Where("trader_id = ? AND status = ?", traderID, "CLOSED").
		Order("exit_time DESC").
		Limit(limit).
		Find(&positions).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query recent trades: %w", err)
	}

	var trades []RecentTrade
	for _, pos := range positions {
		net := effectiveNetPnL(pos)
		t := RecentTrade{
			Symbol:          pos.Symbol,
			Side:            strings.ToLower(pos.Side),
			EntryPrice:      pos.EntryPrice,
			ExitPrice:       pos.ExitPrice,
			RealizedPnL:     net,
			GrossPnL:        pos.GrossPnL,
			NetPnL:          net,
			EntryFee:        pos.EntryFee,
			ExitFee:         pos.ExitFee,
			FundingFee:      pos.FundingFee,
			PnLPctBasis:     "margin",
			Leverage:        pos.Leverage,
			EntryTime:       pos.EntryTime / 1000, // Convert ms to seconds for API compatibility
			ExitSource:      pos.ExitSource,
			CloseReason:     pos.CloseReason,
			OpenDecisionID:  pos.OpenDecisionID,
			CloseDecisionID: pos.CloseDecisionID,
			PnLSource:       pos.PnLSource,
		}

		if pos.ExitTime > 0 {
			t.ExitTime = pos.ExitTime / 1000 // Convert ms to seconds
			durationMs := pos.ExitTime - pos.EntryTime
			t.HoldDuration = formatDurationMs(durationMs)
			t.HoldSeconds = durationMs / 1000
		}

		// 保证金收益率：盈亏 ÷ 开仓保证金（名义价值 ÷ 真实成交杠杆），与历史表标注一致。
		if pos.EntryPrice > 0 && pos.EntryQuantity > 0 && pos.Leverage > 0 {
			margin := pos.EntryPrice * pos.EntryQuantity / float64(pos.Leverage)
			if margin > 0 {
				t.PnLPct = net / margin * 100
			}
		}

		trades = append(trades, t)
	}

	return trades, nil
}

// calculateSharpeRatioFromPnls calculates Sharpe ratio
func calculateSharpeRatioFromPnls(pnls []float64) float64 {
	if len(pnls) < 2 {
		return 0
	}

	var sum float64
	for _, pnl := range pnls {
		sum += pnl
	}
	mean := sum / float64(len(pnls))

	var variance float64
	for _, pnl := range pnls {
		variance += (pnl - mean) * (pnl - mean)
	}
	stdDev := math.Sqrt(variance / float64(len(pnls)-1))

	if stdDev == 0 {
		return 0
	}

	return mean / stdDev
}

// calculateMaxDrawdownFromPnls calculates maximum drawdown
func calculateMaxDrawdownFromPnls(pnls []float64) float64 {
	if len(pnls) == 0 {
		return 0
	}

	const startingEquity = 10000.0
	equity := startingEquity
	peak := startingEquity
	var maxDD float64

	for _, pnl := range pnls {
		equity += pnl
		if equity > peak {
			peak = equity
		}
		if peak > 0 {
			dd := (peak - equity) / peak * 100
			if dd > maxDD {
				maxDD = dd
			}
		}
	}

	return maxDD
}

// SymbolStats per-symbol trading statistics
type SymbolStats struct {
	Symbol      string  `json:"symbol"`
	TotalTrades int     `json:"total_trades"`
	WinTrades   int     `json:"win_trades"`
	WinRate     float64 `json:"win_rate"`
	TotalPnL    float64 `json:"total_pnl"`
	AvgPnL      float64 `json:"avg_pnl"`
	AvgHoldMins float64 `json:"avg_hold_mins"`
}

// GetSymbolStats gets per-symbol trading statistics
func (s *PositionStore) GetSymbolStats(traderID string, limit int) ([]SymbolStats, error) {
	var positions []TraderPosition
	err := s.db.Where("trader_id = ? AND status = ?", traderID, "CLOSED").Find(&positions).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query symbol stats: %w", err)
	}

	// Group by symbol
	symbolMap := make(map[string]*SymbolStats)
	symbolHoldMins := make(map[string][]float64)

	for _, pos := range positions {
		if _, ok := symbolMap[pos.Symbol]; !ok {
			symbolMap[pos.Symbol] = &SymbolStats{Symbol: pos.Symbol}
			symbolHoldMins[pos.Symbol] = []float64{}
		}
		s := symbolMap[pos.Symbol]
		s.TotalTrades++
		s.TotalPnL += effectiveNetPnL(pos)
		if effectiveNetPnL(pos) > 0 {
			s.WinTrades++
		}

		if pos.ExitTime > 0 {
			holdMins := float64(pos.ExitTime-pos.EntryTime) / 60000.0 // ms to minutes
			symbolHoldMins[pos.Symbol] = append(symbolHoldMins[pos.Symbol], holdMins)
		}
	}

	var stats []SymbolStats
	for symbol, s := range symbolMap {
		if s.TotalTrades > 0 {
			s.WinRate = float64(s.WinTrades) / float64(s.TotalTrades) * 100
			s.AvgPnL = s.TotalPnL / float64(s.TotalTrades)
		}
		if len(symbolHoldMins[symbol]) > 0 {
			var totalMins float64
			for _, m := range symbolHoldMins[symbol] {
				totalMins += m
			}
			s.AvgHoldMins = totalMins / float64(len(symbolHoldMins[symbol]))
		}
		stats = append(stats, *s)
	}

	// Sort by TotalPnL descending and limit
	for i := 0; i < len(stats)-1; i++ {
		for j := i + 1; j < len(stats); j++ {
			if stats[j].TotalPnL > stats[i].TotalPnL {
				stats[i], stats[j] = stats[j], stats[i]
			}
		}
	}

	if limit > 0 && len(stats) > limit {
		stats = stats[:limit]
	}

	return stats, nil
}

// HoldingTimeStats holding duration analysis
type HoldingTimeStats struct {
	Range      string  `json:"range"`
	TradeCount int     `json:"trade_count"`
	WinRate    float64 `json:"win_rate"`
	AvgPnL     float64 `json:"avg_pnl"`
}

// GetHoldingTimeStats analyzes performance by holding duration
func (s *PositionStore) GetHoldingTimeStats(traderID string) ([]HoldingTimeStats, error) {
	var positions []TraderPosition
	err := s.db.Where("trader_id = ? AND status = ? AND exit_time > 0", traderID, "CLOSED").Find(&positions).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query holding time stats: %w", err)
	}

	rangeStats := map[string]*struct {
		count    int
		wins     int
		totalPnL float64
	}{
		"<1h":   {},
		"1-4h":  {},
		"4-24h": {},
		">24h":  {},
	}

	for _, pos := range positions {
		if pos.ExitTime == 0 {
			continue
		}
		holdHours := float64(pos.ExitTime-pos.EntryTime) / 3600000.0 // ms to hours

		var rangeKey string
		switch {
		case holdHours < 1:
			rangeKey = "<1h"
		case holdHours < 4:
			rangeKey = "1-4h"
		case holdHours < 24:
			rangeKey = "4-24h"
		default:
			rangeKey = ">24h"
		}

		r := rangeStats[rangeKey]
		r.count++
		r.totalPnL += effectiveNetPnL(pos)
		if effectiveNetPnL(pos) > 0 {
			r.wins++
		}
	}

	var stats []HoldingTimeStats
	for _, rangeKey := range []string{"<1h", "1-4h", "4-24h", ">24h"} {
		r := rangeStats[rangeKey]
		if r.count > 0 {
			stats = append(stats, HoldingTimeStats{
				Range:      rangeKey,
				TradeCount: r.count,
				WinRate:    float64(r.wins) / float64(r.count) * 100,
				AvgPnL:     r.totalPnL / float64(r.count),
			})
		}
	}

	return stats, nil
}

// DirectionStats long/short performance comparison
type DirectionStats struct {
	Side       string  `json:"side"`
	TradeCount int     `json:"trade_count"`
	WinRate    float64 `json:"win_rate"`
	TotalPnL   float64 `json:"total_pnl"`
	AvgPnL     float64 `json:"avg_pnl"`
}

// GetDirectionStats analyzes long vs short performance
func (s *PositionStore) GetDirectionStats(traderID string) ([]DirectionStats, error) {
	var positions []TraderPosition
	err := s.db.Where("trader_id = ? AND status = ?", traderID, "CLOSED").Find(&positions).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query direction stats: %w", err)
	}

	sideStats := make(map[string]*DirectionStats)
	for _, pos := range positions {
		if _, ok := sideStats[pos.Side]; !ok {
			sideStats[pos.Side] = &DirectionStats{Side: pos.Side}
		}
		s := sideStats[pos.Side]
		s.TradeCount++
		s.TotalPnL += effectiveNetPnL(pos)
		if effectiveNetPnL(pos) > 0 {
			s.WinRate++
		}
	}

	var stats []DirectionStats
	for _, s := range sideStats {
		if s.TradeCount > 0 {
			s.AvgPnL = s.TotalPnL / float64(s.TradeCount)
			s.WinRate = s.WinRate / float64(s.TradeCount) * 100
		}
		stats = append(stats, *s)
	}

	return stats, nil
}
