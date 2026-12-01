package store

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nofx/canonical"
)

// Item #31 复核修复的增量回填（H1/H2/H4/H5）。全部幂等：只填空字段，不删除、不改写真实值。
// 数据来源分两类：
//   - 真实交易记录（trader_positions/trader_fills/decision_records）可推导的字段；
//   - 冻结调查证据（trade-attribution-all.csv）给出的三笔交易所止损条件单 ID，
//     按真实 entry/exit 时刻精确命中才写入，并标注来源 investigation_evidence。

// item31StopOrderEvidence 是调查证据中「交易所止损触发」的三笔真实条件单 ID
// （derived/trade-attribution-all.csv 的 stop_trigger_ids 列，按 position 8/9/12 的真实
// entry_ms/exit_ms 精确匹配；不按序号猜测）。
var item31StopOrderEvidence = []struct {
	Symbol      string
	EntryTimeMs int64
	ExitTimeMs  int64
	StopOrderID string
}{
	{"BTCUSDT", 1795878694000, 1795880868000, "2126700339347329024"},
	{"BTCUSDT", 1795882302000, 1795882760000, "2126710637382864896"},
	{"BTCUSDT", 1795893677000, 1795895293000, "2126758347351789568"},
}

// migratePositionBackfill 补齐 A1/A3/A5 的持久字段（Item #31 复核 H1/H2/H4/H5）。
func (s *PositionStore) migratePositionBackfill() error {
	if err := s.migrateEntryTimeSources(); err != nil {
		return err
	}
	if err := s.migrateStopOrderSources(); err != nil {
		return err
	}
	if err := s.migrateEntryContextFromDecisions(); err != nil {
		return err
	}
	if err := s.migrateProtectionResultsFromDecisions(); err != nil {
		return err
	}
	return s.migrateFundingSources()
}

// migrateEntryTimeSources 为已有行回填真实入场时间来源（H4）：
//   - 有 entry_order_id 且能在成交表精确命中同一时刻的成交 -> entry_fill；
//   - 仅有 DB entry_time（无关联成交）-> db_position；
//   - 没有 entry_time 的行保持空（运行时按回退链解析，不冒充来源）。
func (s *PositionStore) migrateEntryTimeSources() error {
	var positions []TraderPosition
	if err := s.db.Where("entry_time_source = '' AND entry_time > 0").Find(&positions).Error; err != nil {
		return fmt.Errorf("failed to query positions for entry source migration: %w", err)
	}
	for _, pos := range positions {
		source := "db_position"
		if pos.EntryOrderID != "" {
			var count int64
			err := s.db.Raw(`
				SELECT COUNT(*) FROM trader_fills
				WHERE trader_id = ? AND symbol = ? AND exchange_trade_id = ?
				  AND created_at >= ? AND created_at <= ?
			`, pos.TraderID, canonical.Symbol(pos.Symbol), pos.EntryOrderID,
				pos.EntryTime-5000, pos.EntryTime+5000).Scan(&count).Error
			if err == nil && count > 0 {
				source = "entry_fill"
			}
		}
		if err := s.db.Model(&TraderPosition{}).Where("id = ?", pos.ID).
			Update("entry_time_source", source).Error; err != nil {
			return fmt.Errorf("failed to migrate entry time source for position %d: %w", pos.ID, err)
		}
	}
	return nil
}

// migrateStopOrderSources 回填三笔交易所止损退出的条件单 ID（H2）。
// 命中证据行的仓位写入真实 ID 并标 investigation_evidence；其余 exchange_stop 行标 unavailable，
// 不伪造条件单 ID。
func (s *PositionStore) migrateStopOrderSources() error {
	var positions []TraderPosition
	if err := s.db.Where("stop_order_id = '' AND status IN ?", []string{PositionStatusClosed, PositionStatusReconciled}).
		Find(&positions).Error; err != nil {
		return fmt.Errorf("failed to query positions for stop order migration: %w", err)
	}
	for _, pos := range positions {
		matched := ""
		for _, ev := range item31StopOrderEvidence {
			if canonical.Symbol(pos.Symbol) != ev.Symbol {
				continue
			}
			if pos.EntryTime == ev.EntryTimeMs && pos.ExitTime == ev.ExitTimeMs {
				matched = ev.StopOrderID
				break
			}
		}
		updates := map[string]interface{}{}
		if matched != "" {
			updates["stop_order_id"] = matched
			updates["stop_order_source"] = "investigation_evidence"
		} else if pos.ExitSource == "exchange_stop" {
			updates["stop_order_source"] = "unavailable"
		}
		if len(updates) == 0 {
			continue
		}
		if err := s.db.Model(&TraderPosition{}).Where("id = ?", pos.ID).Updates(updates).Error; err != nil {
			return fmt.Errorf("failed to migrate stop order for position %d: %w", pos.ID, err)
		}
	}
	return nil
}

// backfillDecision 是回填需要的决策记录原文。
type backfillDecision struct {
	ID           int64
	Timestamp    time.Time
	CoTTrace     string
	DecisionJSON string
	Decisions    string
	InputPrompt  string
}

// migrateEntryContextFromDecisions 按开仓决策 ID 回填 entry_reason/invalidation/entry_structure（H1）。
// 源库开仓动作没有 reasoning/invalidation 字段时，用同一记录的 cot_trace 摘要与 decision_json /
// 保护止损价补足；结构快照只从该决策当时的输入 prompt 推导，不做事后 K 线。
func (s *PositionStore) migrateEntryContextFromDecisions() error {
	var positions []TraderPosition
	if err := s.db.Where("open_decision_id > 0 AND (entry_reason = '' OR invalidation = '' OR entry_structure = '')").
		Order("id ASC").Find(&positions).Error; err != nil {
		return fmt.Errorf("failed to query positions for entry context migration: %w", err)
	}
	if len(positions) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(positions))
	seen := map[int64]bool{}
	for _, pos := range positions {
		if !seen[pos.OpenDecisionID] {
			seen[pos.OpenDecisionID] = true
			ids = append(ids, pos.OpenDecisionID)
		}
	}
	decisions, err := s.loadBackfillDecisions(ids)
	if err != nil {
		return err
	}
	for _, pos := range positions {
		record, ok := decisions[pos.OpenDecisionID]
		if !ok {
			continue
		}
		action := findOpenActionInRecord(record.Decisions, pos.Symbol)
		updates := map[string]interface{}{}
		if pos.EntryReason == "" {
			reason := ""
			if action != nil {
				reason = strings.TrimSpace(action.Reasoning)
			}
			if reason == "" {
				reason = cotExcerptForBackfill(record.CoTTrace, 600)
			}
			if reason != "" {
				updates["entry_reason"] = reason
			}
		}
		if pos.Invalidation == "" {
			invalidation := ""
			if action != nil {
				invalidation = strings.TrimSpace(action.Invalidation)
				if invalidation == "" && action.StopLoss > 0 {
					invalidation = fmt.Sprintf("price reaches the protective stop at %s",
						strconv.FormatFloat(action.StopLoss, 'f', -1, 64))
				}
			}
			if invalidation == "" {
				invalidation = invalidationFromDecisionJSON(record.DecisionJSON, pos.Symbol)
			}
			if invalidation != "" {
				updates["invalidation"] = invalidation
			}
		}
		if pos.EntryStructure == "" {
			if snapshot := structureSnapshotFromPrompt(record.InputPrompt, pos.Symbol); snapshot != "" {
				updates["entry_structure"] = snapshot
			}
		}
		if len(updates) == 0 {
			continue
		}
		if err := s.db.Model(&TraderPosition{}).Where("id = ?", pos.ID).Updates(updates).Error; err != nil {
			return fmt.Errorf("failed to migrate entry context for position %d: %w", pos.ID, err)
		}
	}
	return nil
}

// migrateProtectionResultsFromDecisions 从 decision_records 的动作结果回填最近一次保护动作（H1）。
// 优先最近一次失败（含错误码与时间），没有失败时用最近一次成功；两者都没有则标 unavailable。
func (s *PositionStore) migrateProtectionResultsFromDecisions() error {
	var positions []TraderPosition
	if err := s.db.Where("last_protection_result = '' AND entry_time > 0").Find(&positions).Error; err != nil {
		return fmt.Errorf("failed to query positions for protection result migration: %w", err)
	}
	if len(positions) == 0 {
		return nil
	}
	events, err := s.loadProtectionEvents()
	if err != nil {
		return err
	}
	for _, pos := range positions {
		end := pos.ExitTime
		if end <= 0 {
			end = time.Now().UTC().UnixMilli()
		}
		var lastFailure *protectionEvent
		var lastSuccess *protectionEvent
		for i := range events {
			ev := &events[i]
			if !symbolMatches(ev.Symbol, pos.Symbol) {
				continue
			}
			if ev.AtMs < pos.EntryTime || ev.AtMs > end+5000 {
				continue
			}
			if ev.Success {
				lastSuccess = ev
			} else {
				lastFailure = ev
			}
		}
		summary := ""
		switch {
		case lastFailure != nil:
			summary = fmt.Sprintf(
				"status=rejected kind=%s requested_price=%s result=error effective_id= old_effective=0 new_effective=0 confirm_source=decision_record at=%s error=%s; source=decision_record#%d (historical backfill)",
				evKind(lastFailure.Kind), formatFloatCompact(lastFailure.Price),
				lastFailure.At.UTC().Format(time.RFC3339), lastFailure.Error, lastFailure.RecordID)
		case lastSuccess != nil:
			summary = fmt.Sprintf(
				"status=applied kind=%s requested_price=%s result=applied confirm_source=decision_record at=%s; source=decision_record#%d (historical backfill)",
				evKind(lastSuccess.Kind), formatFloatCompact(lastSuccess.Price),
				lastSuccess.At.UTC().Format(time.RFC3339), lastSuccess.RecordID)
		default:
			summary = "status=unavailable result=unavailable confirm_source=none error=no protection action recorded for this lifecycle; source=decision_records"
		}
		atMs := pos.ProtectionUpdatedAt
		if lastFailure != nil {
			atMs = lastFailure.AtMs
		} else if lastSuccess != nil {
			atMs = lastSuccess.AtMs
		}
		if err := s.db.Model(&TraderPosition{}).Where("id = ?", pos.ID).Updates(map[string]interface{}{
			"last_protection_result": summary,
			"protection_updated_at":  atMs,
		}).Error; err != nil {
			return fmt.Errorf("failed to migrate protection result for position %d: %w", pos.ID, err)
		}
	}
	return nil
}

// migrateFundingSources 给没有流水记录的历史行标 unavailable（不把 0 当真实资金费，H5）。
func (s *PositionStore) migrateFundingSources() error {
	return s.db.Model(&TraderPosition{}).Where("funding_source = ''").
		Update("funding_source", "unavailable").Error
}

func (s *PositionStore) loadBackfillDecisions(ids []int64) (map[int64]backfillDecision, error) {
	result := make(map[int64]backfillDecision, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	var rows []struct {
		ID           int64     `gorm:"column:id"`
		Timestamp    time.Time `gorm:"column:timestamp"`
		CoTTrace     string    `gorm:"column:cot_trace"`
		DecisionJSON string    `gorm:"column:decision_json"`
		Decisions    string    `gorm:"column:decisions"`
		InputPrompt  string    `gorm:"column:input_prompt"`
	}
	if err := s.db.Table("decision_records").
		Select("id, timestamp, cot_trace, decision_json, decisions, input_prompt").
		Where("id IN ?", ids).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to load decisions for backfill: %w", err)
	}
	for _, row := range rows {
		result[row.ID] = backfillDecision{
			ID: row.ID, Timestamp: row.Timestamp, CoTTrace: row.CoTTrace,
			DecisionJSON: row.DecisionJSON, Decisions: row.Decisions, InputPrompt: row.InputPrompt,
		}
	}
	return result, nil
}

// backfillAction 是 decision_records.decisions JSON 的一项（只取回填需要的字段）。
type backfillAction struct {
	Action       string  `json:"action"`
	Symbol       string  `json:"symbol"`
	StopLoss     float64 `json:"stop_loss"`
	TakeProfit   float64 `json:"take_profit"`
	Reasoning    string  `json:"reasoning"`
	Invalidation string  `json:"invalidation"`
	Success      bool    `json:"success"`
	Error        string  `json:"error"`
}

func findOpenActionInRecord(decisionsJSON, positionSymbol string) *backfillAction {
	var actions []backfillAction
	if err := json.Unmarshal([]byte(decisionsJSON), &actions); err != nil {
		return nil
	}
	for i := range actions {
		action := &actions[i]
		if action.Action != "open_long" && action.Action != "open_short" {
			continue
		}
		if canonical.Symbol(action.Symbol) != canonical.Symbol(positionSymbol) {
			continue
		}
		return action
	}
	return nil
}

func invalidationFromDecisionJSON(decisionJSON, positionSymbol string) string {
	var actions []backfillAction
	if err := json.Unmarshal([]byte(decisionJSON), &actions); err != nil {
		return ""
	}
	for _, action := range actions {
		if canonical.Symbol(action.Symbol) != canonical.Symbol(positionSymbol) {
			continue
		}
		if strings.TrimSpace(action.Invalidation) != "" {
			return strings.TrimSpace(action.Invalidation)
		}
	}
	return ""
}

func cotExcerptForBackfill(cot string, maxRunes int) string {
	cot = strings.TrimSpace(cot)
	if cot == "" {
		return ""
	}
	runes := []rune(cot)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return cot
}

type protectionEvent struct {
	RecordID int64
	At       time.Time
	AtMs     int64
	Action   string
	Kind     string
	Symbol   string
	Price    float64
	Success  bool
	Error    string
}

func evKind(kind string) string {
	switch kind {
	case "stop_loss":
		return "stop_loss"
	case "take_profit":
		return "take_profit"
	}
	return "protection"
}

func formatFloatCompact(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func (s *PositionStore) loadProtectionEvents() ([]protectionEvent, error) {
	var rows []struct {
		ID        int64  `gorm:"column:id"`
		Decisions string `gorm:"column:decisions"`
	}
	if err := s.db.Table("decision_records").Select("id, decisions").Order("id ASC").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("failed to load decision actions for protection backfill: %w", err)
	}
	events := make([]protectionEvent, 0)
	for _, row := range rows {
		var actions []backfillAction
		if err := json.Unmarshal([]byte(row.Decisions), &actions); err != nil {
			continue
		}
		for i := range actions {
			action := actions[i]
			kind := ""
			price := 0.0
			switch action.Action {
			case "update_stop_loss":
				kind = "stop_loss"
				price = action.StopLoss
			case "update_take_profit":
				kind = "take_profit"
				price = action.TakeProfit
			default:
				continue
			}
			at := actionTimestamp(row.Decisions, i)
			if at.IsZero() {
				continue
			}
			events = append(events, protectionEvent{
				RecordID: row.ID, At: at, AtMs: at.UnixMilli(),
				Action: action.Action, Kind: kind, Symbol: action.Symbol,
				Price: price, Success: action.Success, Error: action.Error,
			})
		}
	}
	return events, nil
}

// actionTimestamp 解析 decisions JSON 中该动作的 timestamp（与动作同序的原始字段）。
func actionTimestamp(decisionsJSON string, index int) time.Time {
	var raw []struct {
		Timestamp time.Time `json:"timestamp"`
	}
	if err := json.Unmarshal([]byte(decisionsJSON), &raw); err != nil {
		return time.Time{}
	}
	if index < 0 || index >= len(raw) {
		return time.Time{}
	}
	return raw[index].Timestamp
}

// ============================================================================
// Prompt 结构快照（仅用于历史回填；只读取决策当时保存的输入，不做事后 K 线）
// ============================================================================

var rePromptClock = regexp.MustCompile(`Time:\s*([0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}) UTC`)
var reKlineRow = regexp.MustCompile(`^([0-9]{2})-([0-9]{2}) ([0-9]{2}):([0-9]{2})\s`)
var reTFSection = regexp.MustCompile(`^=== ([A-Z0-9]+) Timeframe`)

var promptTimeframeDuration = map[string]time.Duration{
	"10s": 10 * time.Second,
	"1m":  time.Minute,
	"5m":  5 * time.Minute,
	"15m": 15 * time.Minute,
	"30m": 30 * time.Minute,
	"1h":  time.Hour,
	"4h":  4 * time.Hour,
	"8h":  8 * time.Hour,
	"1d":  24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"1w":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
}

// structureSnapshotFromPrompt 从决策当时保存的 user prompt 推导每个周期最后一根是否已收线。
// 结构文字与运行时 structureSnapshot 同格式（周期 + 状态 + 最近已收线时间），只使用该快照。
func structureSnapshotFromPrompt(prompt, positionSymbol string) string {
	if prompt == "" {
		return ""
	}
	clock := rePromptClock.FindStringSubmatch(prompt)
	if clock == nil {
		return ""
	}
	snapshot, err := time.ParseInLocation("2006-01-02 15:04:05", clock[1], time.UTC)
	if err != nil {
		return ""
	}
	block := marketDataBlockForSymbol(prompt, positionSymbol)
	if block == "" {
		return ""
	}
	order := []string{"10s", "1m", "5m", "15m", "30m", "1h", "4h", "8h", "1d", "7d", "1w", "30d"}
	lines := strings.Split(block, "\n")
	parts := make([]string, 0, len(order))
	for _, tf := range order {
		upper := strings.ToUpper(tf)
		state, lastClosed, ok := promptTimeframeState(lines, upper, snapshot)
		if !ok {
			continue
		}
		part := fmt.Sprintf("%s %s", upper, state)
		if lastClosed > 0 {
			part += fmt.Sprintf(" (last closed %s UTC)", time.UnixMilli(lastClosed).UTC().Format("2006-01-02 15:04"))
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

func marketDataBlockForSymbol(prompt, positionSymbol string) string {
	want := canonical.Symbol(positionSymbol)
	lines := strings.Split(prompt, "\n")
	start := -1
	for i, line := range lines {
		if !strings.HasPrefix(line, "=== ") || !strings.Contains(line, " Market Data ===") {
			continue
		}
		symbol := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "=== "), " Market Data ==="))
		if canonical.Symbol(symbol) != want {
			continue
		}
		start = i
		break
	}
	if start < 0 {
		return ""
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "=== ") && strings.Contains(lines[i], " Market Data ===") {
			end = i
			break
		}
	}
	return strings.Join(lines[start:end], "\n")
}

func promptTimeframeState(lines []string, tfUpper string, snapshot time.Time) (string, int64, bool) {
	tf := strings.ToLower(tfUpper)
	duration, ok := promptTimeframeDuration[tf]
	if !ok {
		return "", 0, false
	}
	header := "=== " + tfUpper + " Timeframe"
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(line, header) {
			start = i
			break
		}
	}
	if start < 0 {
		return "", 0, false
	}
	var barTimes []int64
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "=== ") {
			break
		}
		match := reKlineRow.FindStringSubmatch(lines[i])
		if match == nil {
			continue
		}
		month, _ := strconv.Atoi(match[1])
		day, _ := strconv.Atoi(match[2])
		hour, _ := strconv.Atoi(match[3])
		minute, _ := strconv.Atoi(match[4])
		year := snapshot.Year()
		if month > int(snapshot.Month())+1 {
			year--
		}
		bar := time.Date(year, time.Month(month), day, hour, minute, 0, 0, time.UTC)
		barTimes = append(barTimes, bar.UnixMilli())
	}
	if len(barTimes) == 0 {
		return "", 0, false
	}
	last := barTimes[len(barTimes)-1]
	closeAt := last + duration.Milliseconds()
	if snapshot.UnixMilli() >= closeAt {
		return "closed", last, true
	}
	lastClosed := int64(0)
	if len(barTimes) >= 2 {
		lastClosed = barTimes[len(barTimes)-2]
	}
	return "open", lastClosed, true
}
