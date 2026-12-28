package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"nofx/canonical"

	"gorm.io/gorm"
)

// CrossCheckItem is one discrepancy found by the legacy-row cross-check.
type CrossCheckItem struct {
	Kind     string `json:"kind"`
	Detail   string `json:"detail"`
	TraderID string `json:"trader_id,omitempty"`
	Symbol   string `json:"symbol,omitempty"`
	RefID    int64  `json:"ref_id,omitempty"`
}

// CrossCheckReport proves or disproves handover from orders, decisions,
// triggers, fills and fees. run_id, notes and current positions are not proof.
type CrossCheckReport struct {
	OrdersKeyedAsFills int              `json:"orders_keyed_as_fills"`
	BrokenFillLinks    int              `json:"broken_fill_links"`
	FeeMismatches      int              `json:"fee_mismatches"`
	UnprovenFees       int              `json:"unproven_fees"`
	UnprovenHandovers  int              `json:"unproven_handovers"`
	TriggerGaps        int              `json:"trigger_gaps"`
	Items              []CrossCheckItem `json:"items"`
}

// CrossCheckEvidence compares the stored legacy rows against each other. It
// reports discrepancies and never deletes or rewrites a row.
func (s *EvidenceLedgerStore) CrossCheckEvidence(traderID, accountKey string) (CrossCheckReport, error) {
	report := CrossCheckReport{}
	orderQuery := s.db.Model(&TraderOrder{})
	fillQuery := s.db.Model(&TraderFill{})
	positionQuery := s.db.Model(&TraderPosition{})
	if traderID != "" {
		orderQuery = orderQuery.Where("trader_id = ?", traderID)
		fillQuery = fillQuery.Where("trader_id = ?", traderID)
		positionQuery = positionQuery.Where("trader_id = ?", traderID)
	}
	if accountKey != "" {
		orderQuery = orderQuery.Where("account_key = ?", accountKey)
		fillQuery = fillQuery.Where("account_key = ?", accountKey)
		positionQuery = positionQuery.Where(
			"(exchange_id IN (?) OR exchange_id IN (?) OR exchange_id IN (?))",
			s.db.Model(&Exchange{}).Select("id").Where("account_key = ?", accountKey),
			s.db.Model(&TraderOrder{}).Select("exchange_id").Where("account_key = ?", accountKey),
			s.db.Model(&TraderFill{}).Select("exchange_id").Where("account_key = ?", accountKey))
	}

	var orders []TraderOrder
	if err := orderQuery.Find(&orders).Error; err != nil {
		return report, err
	}
	for _, order := range orders {
		var realFill, keyedFill int64
		if err := s.db.Model(&TraderFill{}).Where("exchange_id = ? AND exchange_order_id = ?", order.ExchangeID, order.ExchangeOrderID).
			Count(&realFill).Error; err != nil {
			return report, err
		}
		if err := s.db.Model(&TraderFill{}).Where("exchange_id = ? AND exchange_trade_id = ?", order.ExchangeID, order.ExchangeOrderID).
			Count(&keyedFill).Error; err != nil {
			return report, err
		}
		if realFill == 0 && keyedFill > 0 {
			report.OrdersKeyedAsFills++
			report.Items = append(report.Items, CrossCheckItem{
				Kind: "order_keyed_by_fill_id", TraderID: order.TraderID, Symbol: order.Symbol, RefID: order.ID,
				Detail: fmt.Sprintf("order %s matches a fill id, not an order id", order.ExchangeOrderID),
			})
		}
	}

	var fills []TraderFill
	if err := fillQuery.Find(&fills).Error; err != nil {
		return report, err
	}
	for _, fill := range fills {
		if fill.OrderID == 0 {
			continue
		}
		var order TraderOrder
		err := s.db.First(&order, fill.OrderID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			report.BrokenFillLinks++
			report.Items = append(report.Items, CrossCheckItem{
				Kind: "fill_order_missing", TraderID: fill.TraderID, Symbol: fill.Symbol, RefID: fill.ID,
				Detail: fmt.Sprintf("fill %s points at missing order row %d", fill.ExchangeTradeID, fill.OrderID),
			})
			continue
		}
		if err != nil {
			return report, err
		}
		if order.ExchangeOrderID != fill.ExchangeOrderID || order.ExchangeID != fill.ExchangeID {
			report.BrokenFillLinks++
			report.Items = append(report.Items, CrossCheckItem{
				Kind: "fill_order_mismatch", TraderID: fill.TraderID, Symbol: fill.Symbol, RefID: fill.ID,
				Detail: fmt.Sprintf("fill %s order %s != linked order %s", fill.ExchangeTradeID, fill.ExchangeOrderID, order.ExchangeOrderID),
			})
		} else if fill.TraderID != "" && order.TraderID != "" && fill.TraderID != order.TraderID {
			report.BrokenFillLinks++
			report.Items = append(report.Items, CrossCheckItem{
				Kind: "fill_order_owner_mismatch", TraderID: fill.TraderID, Symbol: fill.Symbol, RefID: fill.ID,
				Detail: fmt.Sprintf("fill %s owner %s != linked order owner %s", fill.ExchangeTradeID, fill.TraderID, order.TraderID),
			})
		}
	}

	var positions []TraderPosition
	if err := positionQuery.Find(&positions).Error; err != nil {
		return report, err
	}
	for _, pos := range positions {
		feeSum, err := s.positionFillFeeSum(pos)
		if err != nil {
			return report, err
		}
		if pos.FeeSource != "fills" {
			report.UnprovenFees++
			report.Items = append(report.Items, CrossCheckItem{
				Kind: "position_fee_unproven", TraderID: pos.TraderID, Symbol: pos.Symbol, RefID: pos.ID,
				Detail: "position fee has no per-fill source; an aggregate total cannot prove timing or allocation",
			})
		} else if math.Abs(feeSum-pos.Fee) > 1e-9 {
			report.FeeMismatches++
			report.Items = append(report.Items, CrossCheckItem{
				Kind: "position_fee_mismatch", TraderID: pos.TraderID, Symbol: pos.Symbol, RefID: pos.ID,
				Detail: fmt.Sprintf("position fee %.12f != fill sum %.12f", pos.Fee, feeSum),
			})
		}
		proven, err := s.positionHasOpenEvidence(pos, accountKey)
		if err != nil {
			return report, err
		}
		if !proven {
			report.UnprovenHandovers++
			report.Items = append(report.Items, CrossCheckItem{
				Kind: "handover_unproven", TraderID: pos.TraderID, Symbol: pos.Symbol, RefID: pos.ID,
				Detail: "position has no order or decision evidence near its entry; run_id, notes and the current position are not proof",
			})
		}
		closedLifecycle := pos.Status == PositionStatusClosed || pos.Status == PositionStatusReconciled
		if pos.StopOrderSource != "" && pos.StopOrderID == "" {
			report.TriggerGaps++
			report.Items = append(report.Items, CrossCheckItem{
				Kind: "trigger_origin_unproven", TraderID: pos.TraderID, Symbol: pos.Symbol, RefID: pos.ID,
				Detail: fmt.Sprintf("trigger source %q has no exchange trigger order id", pos.StopOrderSource),
			})
		}
		if (pos.StopOrderID != "" || pos.ExitOrderID != "") && closedLifecycle {
			var linked int64
			if pos.ExitOrderID != "" {
				if err := s.db.Model(&TraderFill{}).Where("exchange_id = ? AND exchange_order_id = ?", pos.ExchangeID, pos.ExitOrderID).
					Count(&linked).Error; err != nil {
					return report, err
				}
			}
			if linked == 0 {
				report.TriggerGaps++
				report.Items = append(report.Items, CrossCheckItem{
					Kind: "trigger_fill_gap", TraderID: pos.TraderID, Symbol: pos.Symbol, RefID: pos.ID,
					Detail: fmt.Sprintf("stop %s exited by order %s but no fill is linked", pos.StopOrderID, pos.ExitOrderID),
				})
			}
		}
	}
	return report, nil
}

func (s *EvidenceLedgerStore) positionFillFeeSum(pos TraderPosition) (float64, error) {
	fromNs := pos.EntryTime * int64(time.Millisecond)
	toMs := pos.ExitTime
	if toMs == 0 {
		toMs = time.Now().UTC().UnixMilli()
	}
	toNs := toMs * int64(time.Millisecond)
	if toNs < fromNs {
		toNs = fromNs
	}
	var feeSum struct{ Total float64 }
	err := s.db.Model(&TraderFill{}).
		Select("COALESCE(SUM(CASE WHEN fee_signed <> 0 THEN -fee_signed ELSE commission END), 0) AS total").
		Where("exchange_id = ? AND trader_id = ? AND symbol = ?", pos.ExchangeID, pos.TraderID, pos.Symbol).
		Where("(position_id = ? OR (position_id = 0 AND ((exec_time_ns > 0 AND exec_time_ns >= ? AND exec_time_ns <= ?) OR (exec_time_ns = 0 AND created_at >= ? AND created_at <= ?))))",
			pos.ID, fromNs, toNs, pos.EntryTime, toMs).
		Scan(&feeSum).Error
	return feeSum.Total, err
}

func (s *EvidenceLedgerStore) positionHasOpenEvidence(pos TraderPosition, accountKey string) (bool, error) {
	fromMs := pos.EntryTime - 10*60*1000
	toMs := pos.EntryTime + 10*60*1000
	orderQuery := s.db.Model(&TraderOrder{}).
		Where("exchange_id = ? AND trader_id = ? AND symbol = ? AND created_at BETWEEN ? AND ?",
			pos.ExchangeID, pos.TraderID, pos.Symbol, fromMs, toMs).
		Where(`EXISTS (SELECT 1 FROM trader_fills f
			WHERE f.exchange_id = trader_orders.exchange_id
			AND f.exchange_order_id = trader_orders.exchange_order_id
			AND (f.trader_id = trader_orders.trader_id OR f.trader_id = '')
			AND (f.account_key = trader_orders.account_key OR trader_orders.account_key = ''))`)
	if accountKey != "" {
		orderQuery = orderQuery.Where("account_key = ?", accountKey)
	}
	var orders int64
	if err := orderQuery.Count(&orders).Error; err != nil {
		return false, err
	}
	if orders > 0 {
		return true, nil
	}
	var rows []struct {
		Decisions string
	}
	if err := s.db.Table("decision_records").Select("decisions").
		Where("trader_id = ? AND timestamp BETWEEN ? AND ?", pos.TraderID,
			time.UnixMilli(fromMs).UTC(), time.UnixMilli(toMs).UTC()).
		Scan(&rows).Error; err != nil {
		return false, err
	}
	for _, row := range rows {
		var actions []DecisionAction
		if err := json.Unmarshal([]byte(row.Decisions), &actions); err != nil {
			continue
		}
		for _, action := range actions {
			if action.Success && strings.HasPrefix(action.Action, "open_") &&
				canonical.Symbol(action.Symbol) == canonical.Symbol(pos.Symbol) {
				actionOrderID := action.OrderIDString
				if actionOrderID == "" && action.OrderID > 0 {
					actionOrderID = fmt.Sprintf("%d", action.OrderID)
				}
				if pos.EntryOrderID != "" && actionOrderID != "" && actionOrderID != pos.EntryOrderID {
					continue
				}
				return true, nil
			}
		}
	}
	return false, nil
}

// EvidenceQuery is the typed read-only seam an assistant tool can call. It is
// scoped to one trader or account; an unscoped read is refused.
type EvidenceQuery struct {
	TraderID   string
	AccountKey string
	ExchangeID string
	Symbol     string
	FromMs     int64
	ToMs       int64
	Limit      int
}

// TriggerEvidence is the protection-trigger slice of the read seam.
type TriggerEvidence struct {
	PositionID      int64  `json:"position_id"`
	TraderID        string `json:"trader_id"`
	Symbol          string `json:"symbol"`
	Side            string `json:"side"`
	StopOrderID     string `json:"stop_order_id"`
	StopOrderSource string `json:"stop_order_source"`
	ExitOrderID     string `json:"exit_order_id"`
	EntryTime       int64  `json:"entry_time"`
	ExitTime        int64  `json:"exit_time"`
}

// EvidenceResult is the on-demand evidence answer. It contains no model output.
type EvidenceResult struct {
	Orders   []TraderOrder     `json:"orders"`
	Fills    []TraderFill      `json:"fills"`
	Legs     []TraderFillLeg   `json:"legs"`
	Funding  []FundingEntry    `json:"funding"`
	Triggers []TriggerEvidence `json:"triggers"`
}

// QueryEvidence reads orders, fills, legs, funding flows and protection trigger
// evidence for one trader or account. It never writes and never calls a model.
func (s *EvidenceLedgerStore) QueryEvidence(q EvidenceQuery) (EvidenceResult, error) {
	result := EvidenceResult{}
	if q.TraderID == "" && q.AccountKey == "" && q.ExchangeID == "" {
		return result, errors.New("evidence query needs a trader, account or exchange scope")
	}
	if q.Limit <= 0 {
		q.Limit = 200
	}
	if q.Limit > 1000 {
		q.Limit = 1000
	}
	baseScope := func(model interface{}) *gorm.DB {
		query := s.db.Model(model)
		if q.TraderID != "" {
			query = query.Where("trader_id = ?", q.TraderID)
		}
		if q.AccountKey != "" {
			query = query.Where("account_key = ?", q.AccountKey)
		}
		if q.ExchangeID != "" {
			query = query.Where("exchange_id = ?", q.ExchangeID)
		}
		if q.Symbol != "" {
			query = query.Where("symbol = ?", canonical.Symbol(q.Symbol))
		}
		return query
	}
	orderQuery := baseScope(&TraderOrder{})
	if q.FromMs > 0 {
		orderQuery = orderQuery.Where("created_at >= ?", q.FromMs)
	}
	if q.ToMs > 0 {
		orderQuery = orderQuery.Where("created_at < ?", q.ToMs)
	}
	if err := orderQuery.Order("created_at DESC, id DESC").Limit(q.Limit).Find(&result.Orders).Error; err != nil {
		return result, err
	}
	fillQuery := baseScope(&TraderFill{})
	if q.FromMs > 0 {
		fillQuery = fillQuery.Where("(exec_time_ns >= ? OR (exec_time_ns = 0 AND created_at >= ?))",
			q.FromMs*int64(time.Millisecond), q.FromMs)
	}
	if q.ToMs > 0 {
		fillQuery = fillQuery.Where("((exec_time_ns > 0 AND exec_time_ns < ?) OR (exec_time_ns = 0 AND created_at < ?))",
			q.ToMs*int64(time.Millisecond), q.ToMs)
	}
	if err := fillQuery.Order("exec_time_ns DESC, id DESC").Limit(q.Limit).Find(&result.Fills).Error; err != nil {
		return result, err
	}
	if len(result.Fills) > 0 {
		ids := make([]int64, 0, len(result.Fills))
		for _, fill := range result.Fills {
			ids = append(ids, fill.ID)
		}
		if err := s.db.Where("fill_id IN ?", ids).Order("leg_index ASC").Find(&result.Legs).Error; err != nil {
			return result, err
		}
	}
	fundingQuery := s.db.Model(&FundingEntry{})
	skipFunding := false
	if q.AccountKey != "" {
		fundingQuery = fundingQuery.Where("account_key = ?", q.AccountKey)
	} else if q.TraderID != "" {
		keys, err := s.accountKeysForTrader(q.TraderID)
		if err != nil {
			return result, err
		}
		if len(keys) > 0 {
			fundingQuery = fundingQuery.Where("account_key IN ?", keys)
		} else if q.ExchangeID == "" {
			skipFunding = true
		}
	}
	if !skipFunding {
		if q.ExchangeID != "" {
			fundingQuery = fundingQuery.Where("exchange_id = ?", q.ExchangeID)
		}
		if q.FromMs > 0 {
			fundingQuery = fundingQuery.Where("time_ms >= ?", q.FromMs)
		}
		if q.ToMs > 0 {
			fundingQuery = fundingQuery.Where("time_ms < ?", q.ToMs)
		}
		if q.Symbol != "" {
			fundingQuery = fundingQuery.Where(
				"UPPER(REPLACE(REPLACE(REPLACE(contract, '_', ''), '-', ''), '/', '')) = ?", canonical.Symbol(q.Symbol))
		}
		if err := fundingQuery.Order("time_ns DESC").Limit(q.Limit).Find(&result.Funding).Error; err != nil {
			return result, err
		}
	}
	triggerQuery := s.db.Model(&TraderPosition{}).Where("stop_order_id <> ''")
	if q.TraderID != "" {
		triggerQuery = triggerQuery.Where("trader_id = ?", q.TraderID)
	}
	if q.ExchangeID != "" {
		triggerQuery = triggerQuery.Where("exchange_id = ?", q.ExchangeID)
	}
	if q.AccountKey != "" {
		triggerQuery = triggerQuery.Where(
			"(exchange_id IN (?) OR exchange_id IN (?) OR exchange_id IN (?))",
			s.db.Model(&Exchange{}).Select("id").Where("account_key = ?", q.AccountKey),
			s.db.Model(&TraderOrder{}).Select("exchange_id").Where("account_key = ?", q.AccountKey),
			s.db.Model(&TraderFill{}).Select("exchange_id").Where("account_key = ?", q.AccountKey))
	}
	if q.Symbol != "" {
		triggerQuery = triggerQuery.Where("symbol = ?", canonical.Symbol(q.Symbol))
	}
	if q.FromMs > 0 {
		triggerQuery = triggerQuery.Where("(exit_time = 0 OR exit_time > ?)", q.FromMs)
	}
	if q.ToMs > 0 {
		triggerQuery = triggerQuery.Where("entry_time < ?", q.ToMs)
	}
	var positions []TraderPosition
	if err := triggerQuery.Order("entry_time DESC").Limit(q.Limit).Find(&positions).Error; err != nil {
		return result, err
	}
	for _, pos := range positions {
		result.Triggers = append(result.Triggers, TriggerEvidence{
			PositionID: pos.ID, TraderID: pos.TraderID, Symbol: pos.Symbol, Side: pos.Side,
			StopOrderID: pos.StopOrderID, StopOrderSource: pos.StopOrderSource, ExitOrderID: pos.ExitOrderID,
			EntryTime: pos.EntryTime, ExitTime: pos.ExitTime,
		})
	}
	return result, nil
}

func (s *EvidenceLedgerStore) accountKeysForTrader(traderID string) ([]string, error) {
	seen := map[string]struct{}{}
	add := func(keys []string) {
		for _, key := range keys {
			if key != "" {
				seen[key] = struct{}{}
			}
		}
	}
	var current []string
	if err := s.db.Table("traders").
		Select("exchanges.account_key").
		Joins("JOIN exchanges ON exchanges.id = traders.exchange_id").
		Where("traders.id = ? AND exchanges.account_key <> ''", traderID).
		Pluck("exchanges.account_key", &current).Error; err != nil {
		return nil, err
	}
	add(current)
	var fromOrders []string
	if err := s.db.Model(&TraderOrder{}).Where("trader_id = ? AND account_key <> ''", traderID).
		Distinct().Pluck("account_key", &fromOrders).Error; err != nil {
		return nil, err
	}
	add(fromOrders)
	var fromFills []string
	if err := s.db.Model(&TraderFill{}).Where("trader_id = ? AND account_key <> ''", traderID).
		Distinct().Pluck("account_key", &fromFills).Error; err != nil {
		return nil, err
	}
	add(fromFills)
	var fromPositions []string
	if err := s.db.Table("trader_positions").
		Select("exchanges.account_key").
		Joins("JOIN exchanges ON exchanges.id = trader_positions.exchange_id").
		Where("trader_positions.trader_id = ? AND exchanges.account_key <> ''", traderID).
		Distinct().Pluck("exchanges.account_key", &fromPositions).Error; err != nil {
		return nil, err
	}
	add(fromPositions)
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	return keys, nil
}

// EvidenceQueryForTrader is the trader-level read seam: it resolves the scope
// from the stored trader and account, so a caller does not need the account key.
func (s *EvidenceLedgerStore) EvidenceQueryForTrader(traderID string, q EvidenceQuery) (EvidenceResult, error) {
	if strings.TrimSpace(traderID) == "" {
		return EvidenceResult{}, errors.New("evidence query needs a trader")
	}
	q.TraderID = traderID
	return s.QueryEvidence(q)
}
