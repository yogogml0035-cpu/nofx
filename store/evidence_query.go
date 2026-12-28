package store

import (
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
	UnprovenHandovers  int              `json:"unproven_handovers"`
	TriggerGaps        int              `json:"trigger_gaps"`
	Items              []CrossCheckItem `json:"items"`
}

// CrossCheckEvidence compares the stored legacy rows against each other. It
// reports discrepancies and never deletes or rewrites a row.
func (s *EvidenceLedgerStore) CrossCheckEvidence(traderID, accountKey string) (CrossCheckReport, error) {
	report := CrossCheckReport{}
	scope := func(q *gorm.DB) *gorm.DB {
		if traderID != "" {
			q = q.Where("trader_id = ?", traderID)
		}
		if accountKey != "" {
			q = q.Where("account_key = ?", accountKey)
		}
		return q
	}

	var orders []TraderOrder
	if err := scope(s.db.Find(&orders)).Error; err != nil {
		return report, err
	}
	for _, order := range orders {
		var realFill, keyedFill int64
		s.db.Model(&TraderFill{}).Where("exchange_id = ? AND exchange_order_id = ?", order.ExchangeID, order.ExchangeOrderID).Count(&realFill)
		s.db.Model(&TraderFill{}).Where("exchange_id = ? AND exchange_trade_id = ?", order.ExchangeID, order.ExchangeOrderID).Count(&keyedFill)
		if realFill == 0 && keyedFill > 0 {
			report.OrdersKeyedAsFills++
			report.Items = append(report.Items, CrossCheckItem{
				Kind: "order_keyed_by_fill_id", TraderID: order.TraderID, Symbol: order.Symbol, RefID: order.ID,
				Detail: fmt.Sprintf("order %s matches a fill id, not an order id", order.ExchangeOrderID),
			})
		}
	}

	var fills []TraderFill
	if err := scope(s.db.Find(&fills)).Error; err != nil {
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
		if order.ExchangeOrderID != fill.ExchangeOrderID {
			report.BrokenFillLinks++
			report.Items = append(report.Items, CrossCheckItem{
				Kind: "fill_order_mismatch", TraderID: fill.TraderID, Symbol: fill.Symbol, RefID: fill.ID,
				Detail: fmt.Sprintf("fill %s order %s != linked order %s", fill.ExchangeTradeID, fill.ExchangeOrderID, order.ExchangeOrderID),
			})
		}
	}

	var positions []TraderPosition
	if err := scope(s.db.Find(&positions)).Error; err != nil {
		return report, err
	}
	for _, pos := range positions {
		var feeSum struct{ Total float64 }
		s.db.Model(&TraderFill{}).Select("COALESCE(SUM(commission), 0) AS total").
			Where("trader_id = ? AND symbol = ? AND exec_time_ns >= ? AND exec_time_ns <= ?",
				pos.TraderID, pos.Symbol, pos.EntryTime*int64(1e6), maxInt64(pos.ExitTime, pos.EntryTime)*int64(1e6)).
			Scan(&feeSum)
		if pos.FeeSource == "fills" && math.Abs(feeSum.Total-pos.Fee) > 1e-9 {
			report.FeeMismatches++
			report.Items = append(report.Items, CrossCheckItem{
				Kind: "position_fee_mismatch", TraderID: pos.TraderID, Symbol: pos.Symbol, RefID: pos.ID,
				Detail: fmt.Sprintf("position fee %.12f != fill sum %.12f", pos.Fee, feeSum.Total),
			})
		}
		var evidence int64
		s.db.Model(&TraderOrder{}).Where("trader_id = ? AND symbol = ? AND created_at BETWEEN ? AND ?",
			pos.TraderID, pos.Symbol, pos.EntryTime-10*60*1000, pos.EntryTime+10*60*1000).Count(&evidence)
		if evidence == 0 {
			var decisions int64
			s.db.Table("decision_records").Where("trader_id = ? AND timestamp BETWEEN ? AND ?",
				pos.TraderID, time.UnixMilli(pos.EntryTime-10*60*1000), time.UnixMilli(pos.EntryTime+10*60*1000)).Count(&decisions)
			if decisions == 0 {
				report.UnprovenHandovers++
				report.Items = append(report.Items, CrossCheckItem{
					Kind: "handover_unproven", TraderID: pos.TraderID, Symbol: pos.Symbol, RefID: pos.ID,
					Detail: "position has no order or decision evidence near its entry; run_id, notes and the current position are not proof",
				})
			}
		}
		if pos.StopOrderID != "" && pos.ExitOrderID != "" {
			var linked int64
			s.db.Model(&TraderFill{}).Where("exchange_id = ? AND exchange_order_id = ?", pos.ExchangeID, pos.ExitOrderID).Count(&linked)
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
	scope := func(model interface{}) *gorm.DB {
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
		if q.FromMs > 0 {
			query = query.Where("created_at >= ?", q.FromMs)
		}
		if q.ToMs > 0 {
			query = query.Where("created_at <= ?", q.ToMs)
		}
		return query.Limit(q.Limit)
	}
	if err := scope(&TraderOrder{}).Order("created_at DESC").Find(&result.Orders).Error; err != nil {
		return result, err
	}
	if err := scope(&TraderFill{}).Order("exec_time_ns DESC, id DESC").Find(&result.Fills).Error; err != nil {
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
	if q.AccountKey != "" || q.TraderID != "" {
		fundingQuery := s.db.Model(&FundingEntry{})
		if q.AccountKey != "" {
			fundingQuery = fundingQuery.Where("account_key = ?", q.AccountKey)
		}
		if q.ExchangeID != "" {
			fundingQuery = fundingQuery.Where("exchange_id = ?", q.ExchangeID)
		}
		if q.FromMs > 0 {
			fundingQuery = fundingQuery.Where("time_ms >= ?", q.FromMs)
		}
		if q.ToMs > 0 {
			fundingQuery = fundingQuery.Where("time_ms <= ?", q.ToMs)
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
	if q.Symbol != "" {
		triggerQuery = triggerQuery.Where("symbol = ?", canonical.Symbol(q.Symbol))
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

// EvidenceQueryForTrader is the trader-level read seam: it resolves the scope
// from the stored trader and account, so a caller does not need the account key.
func (s *EvidenceLedgerStore) EvidenceQueryForTrader(traderID string, q EvidenceQuery) (EvidenceResult, error) {
	if strings.TrimSpace(traderID) == "" {
		return EvidenceResult{}, errors.New("evidence query needs a trader")
	}
	q.TraderID = traderID
	return s.QueryEvidence(q)
}
