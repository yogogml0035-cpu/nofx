package store

import (
	"encoding/json"
	"fmt"
	"math"
	"time"

	"nofx/canonical"
)

// A3 来源与基线（Item #31）：为每一笔仓位补齐运行归属、开平决策 ID、进退来源与真实杠杆。
//
// 规则（可解释、可复核）：
//   - 运行边界：trader 的 created_at。遗留在创建之前结束的仓位属于 legacy_pre_trader，
//     不计作创建后新发生的决策；其余归属 run_<created_at ms>。
//   - 开仓决策：同一规范化 symbol、open_long/open_short 成功、决策时刻落在入场后
//     [-60s, +180s]（决策记录在成交之后写入，入场同步滞后 5–29s）。
//   - 退出来源：同 symbol/side 的 close_* 成功决策落在出场 ±180s 内 → model，并记录
//     平仓决策 ID；否则若入场时已有保护（开仓决策带 stop_loss 或此前有成功止损更新）
//     → exchange_stop；两者都无 → unattributed，标注“调用方待定位”。
//   - 创建前 6 笔按 historical-evidence.md 的逐笔证据标注（时间/品种/时长核对通过才命中）；
//     无法定位调用方的两笔 DOGE 标 imported_legacy 并保留“调用方待定位”。
//   - 大整数 ID 保持十进制字符串；order_id 列实际保存 TradeID 的真实合同不在这里改写。
func (s *PositionStore) migratePositionAttribution() error {
	var positions []TraderPosition
	if err := s.db.Where("run_id = '' AND status IN ?", []string{PositionStatusClosed, PositionStatusReconciled, PositionStatusOpen}).
		Order("id ASC").Find(&positions).Error; err != nil {
		return fmt.Errorf("failed to query positions for attribution migration: %w", err)
	}
	if len(positions) == 0 {
		return nil
	}

	records := s.loadDecisionActions()
	createdMsByTrader := s.traderCreationTimes(positions)

	for _, pos := range positions {
		createdMs := createdMsByTrader[pos.TraderID]
		legacy := createdMs > 0 && pos.ExitTime > 0 && pos.ExitTime < createdMs
		runID := "run_unknown"
		if createdMs > 0 {
			runID = fmt.Sprintf("run_%d", createdMs)
		}
		if legacy {
			runID = "legacy_pre_trader"
		}

		updates := map[string]interface{}{"run_id": runID}
		source := pos.Source
		sourceNote := ""

		if legacy {
			evidenceSource, note := legacyAttribution(pos)
			source = evidenceSource
			sourceNote = note
			updates["source"] = source
			updates["source_note"] = sourceNote
			updates["exit_source"] = evidenceSource
			if pos.LeverageSource == "" {
				updates["leverage_source"] = "unknown"
			}
		} else {
			openAction, openDecisionID := findOpenDecisionAction(records, pos)
			if openDecisionID > 0 {
				updates["open_decision_id"] = openDecisionID
			}
			if openAction != nil && openAction.Leverage > 0 {
				updates["leverage"] = openAction.Leverage
				updates["leverage_source"] = "decision"
			} else if pos.LeverageSource == "" {
				updates["leverage_source"] = "unknown"
			}
			source = "model"
			updates["source"] = source

			closeDecisionID := findCloseDecisionID(records, pos)
			if closeDecisionID > 0 {
				updates["close_decision_id"] = closeDecisionID
				updates["exit_source"] = "model"
			} else if hasProtectionEvidence(records, pos, openAction) {
				updates["exit_source"] = "exchange_stop"
			} else {
				updates["exit_source"] = "unattributed"
				sourceNote = "exit caller not identified in stored records"
				updates["source_note"] = sourceNote
			}
		}
		if err := s.db.Model(&TraderPosition{}).Where("id = ?", pos.ID).Updates(updates).Error; err != nil {
			return fmt.Errorf("failed to attribute position %d: %w", pos.ID, err)
		}
	}
	return nil
}

// decisionActionRow 是 decision_records.decisions JSON 里的一项（只取归因需要的字段）。
type decisionActionRow struct {
	Action    string    `json:"action"`
	Symbol    string    `json:"symbol"`
	Leverage  int       `json:"leverage"`
	StopLoss  float64   `json:"stop_loss"`
	OrderID   int64     `json:"order_id"`
	Timestamp time.Time `json:"timestamp"`
	Success   bool      `json:"success"`
}

type decisionEvent struct {
	RecordID int64
	Action   decisionActionRow
}

func (s *PositionStore) loadDecisionActions() []decisionEvent {
	var rows []struct {
		ID       int64
		Decisions string
	}
	// 兼容旧表：只按时间倒序取最近的一批，归因只关心仓位生命周期附近的事件。
	if err := s.db.Table("decision_records").Select("id, decisions").Order("id ASC").Scan(&rows).Error; err != nil {
		return nil
	}
	events := make([]decisionEvent, 0, len(rows))
	for _, row := range rows {
		var actions []decisionActionRow
		if err := json.Unmarshal([]byte(row.Decisions), &actions); err != nil {
			continue
		}
		for _, a := range actions {
			events = append(events, decisionEvent{RecordID: row.ID, Action: a})
		}
	}
	return events
}

func (s *PositionStore) traderCreationTimes(positions []TraderPosition) map[string]int64 {
	result := make(map[string]int64)
	seen := make(map[string]bool)
	for _, pos := range positions {
		if seen[pos.TraderID] {
			continue
		}
		seen[pos.TraderID] = true
		var trader struct {
			CreatedAt time.Time
		}
		if err := s.db.Table("traders").Select("created_at").Where("id = ?", pos.TraderID).Scan(&trader).Error; err != nil {
			continue
		}
		if !trader.CreatedAt.IsZero() {
			result[pos.TraderID] = trader.CreatedAt.UnixMilli()
		}
	}
	return result
}

func symbolMatches(actionSymbol, positionSymbol string) bool {
	if actionSymbol == "" {
		return false
	}
	return canonical.Symbol(actionSymbol) == canonical.Symbol(positionSymbol)
}

// findOpenDecisionAction 找到建立该生命周期的开仓决策与决策记录 ID。
func findOpenDecisionAction(events []decisionEvent, pos TraderPosition) (*decisionActionRow, int64) {
	if pos.EntryTime <= 0 {
		return nil, 0
	}
	var best *decisionActionRow
	var bestID int64
	var bestDelta int64 = math.MaxInt64
	for _, ev := range events {
		a := ev.Action
		if !isOpenAction(a.Action) || !a.Success {
			continue
		}
		if !symbolMatches(a.Symbol, pos.Symbol) {
			continue
		}
		ts := a.Timestamp.UnixMilli()
		if ts == 0 {
			continue
		}
		delta := ts - pos.EntryTime
		if delta < -60_000 || delta > 180_000 {
			continue
		}
		abs := delta
		if abs < 0 {
			abs = -abs
		}
		if abs < bestDelta {
			copy := a
			best, bestID, bestDelta = &copy, ev.RecordID, abs
		}
	}
	return best, bestID
}

// findCloseDecisionID 找到平掉该仓位的模型决策记录 ID（动作成功、时间在出场附近）。
func findCloseDecisionID(events []decisionEvent, pos TraderPosition) int64 {
	if pos.ExitTime <= 0 {
		return 0
	}
	for _, ev := range events {
		a := ev.Action
		if !isCloseAction(a.Action) || !a.Success {
			continue
		}
		if !symbolMatches(a.Symbol, pos.Symbol) {
			continue
		}
		ts := a.Timestamp.UnixMilli()
		if ts == 0 {
			continue
		}
		if ts < pos.ExitTime-180_000 || ts > pos.ExitTime+180_000 {
			continue
		}
		if !sideMatchesAction(a.Action, pos.Side) {
			continue
		}
		return ev.RecordID
	}
	return 0
}

// hasProtectionEvidence 判断该仓位在出场前是否有有效保护（随单保护或成功止损更新）。
func hasProtectionEvidence(events []decisionEvent, pos TraderPosition, open *decisionActionRow) bool {
	if open != nil && open.StopLoss > 0 {
		return true
	}
	if pos.EntryTime <= 0 || pos.ExitTime <= 0 {
		return false
	}
	for _, ev := range events {
		a := ev.Action
		ts := a.Timestamp.UnixMilli()
		if ts < pos.EntryTime || ts > pos.ExitTime {
			continue
		}
		if !symbolMatches(a.Symbol, pos.Symbol) {
			continue
		}
		if a.Action == "update_stop_loss" && a.Success {
			return true
		}
	}
	return false
}

func isOpenAction(action string) bool {
	return action == "open_long" || action == "open_short"
}

func isCloseAction(action string) bool {
	switch action {
	case "close_long", "close_short", "close_long_partial", "close_short_partial":
		return true
	}
	return false
}

func sideMatchesAction(action, side string) bool {
	if action == "close_long" || action == "close_long_partial" {
		return canonical.Side(side) == "LONG"
	}
	if action == "close_short" || action == "close_short_partial" {
		return canonical.Side(side) == "SHORT"
	}
	return false
}

// legacyAttribution 依据 historical-evidence.md 的逐笔证据标注创建前的 6 笔。
// 命中条件是「品种 + 入场时刻（UTC，2026-11-26）±2 分钟 + 创建前」，避免只按 id 猜测；
// 未命中任何一条时保留 imported_legacy 与“调用方待定位”，不伪造。
func legacyAttribution(pos TraderPosition) (string, string) {
	type evidence struct {
		symbol  string
		entryMs int64
		source  string
		note    string
	}
	mk := func(symbol string, utcHour, utcMin, utcSec int) int64 {
		return time.Date(2026, 11, 26, utcHour, utcMin, utcSec, 0, time.UTC).UnixMilli()
	}
	evidenceRows := []evidence{
		{"DOGEUSDT", mk("DOGEUSDT", 7, 17, 11), "imported_legacy", "2026-11-26 DOGE 15:17 CST: t-nofx-ai open / t-nofx-close; exact caller pending (evidence B)"},
		{"DOGEUSDT", mk("DOGEUSDT", 7, 22, 8), "imported_legacy", "2026-11-26 DOGE 15:22 CST: t-nofx-ai open / t-nofx-close; exact caller pending (evidence B)"},
		{"DOGEUSDT", mk("DOGEUSDT", 7, 23, 34), "dev_validation", "W2 final livecheck: 1s hold, raw ts and order IDs matched (evidence A)"},
		{"BTCUSDT", mk("BTCUSDT", 9, 2, 20), "dev_validation", "old dev trader decision id16/#16 BTC open long, controlled partial + close (evidence A)"},
		{"ETHUSDT", mk("ETHUSDT", 9, 5, 24), "dev_validation", "old dev trader decision id17/#17 ETH open long, one order split into two fills (evidence A)"},
		{"BTCUSDT", mk("BTCUSDT", 9, 35, 43), "dev_validation", "live_close_probe: open 2 contracts, close 50%, close remainder (evidence A)"},
	}
	bestNote, bestSource := "", ""
	bestDelta := int64(2*60*1000 + 1)
	for _, row := range evidenceRows {
		if canonical.Symbol(pos.Symbol) != row.symbol {
			continue
		}
		delta := pos.EntryTime - row.entryMs
		if delta < 0 {
			delta = -delta
		}
		if delta < bestDelta {
			bestDelta, bestSource, bestNote = delta, row.source, row.note
		}
	}
	if bestNote != "" {
		return bestSource, bestNote
	}
	return "imported_legacy", "pre-trader creation import; caller not identified in stored records"
}