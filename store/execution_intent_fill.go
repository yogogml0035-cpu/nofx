package store

import (
	"errors"
	"fmt"
	"math"
	"time"

	"gorm.io/gorm"
)

// ReconcileFillAccumulate records one exchange fill against an intent and
// accumulates quantity, fee and price across all of the order's fills. A
// repeated trade id returns false and changes nothing. The stage stays "sent"
// while partial fills remain and only reaches "confirmed" on the final fill.
func (s *ExecutionIntentStore) ReconcileFillAccumulate(id, orderID, tradeID string, quantity, price, fee float64, currency string, partial bool) (bool, error) {
	var applied bool
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		applied, err = reconcileFillAccumulateTx(tx, id, orderID, tradeID, quantity, price, fee, currency, partial)
		return err
	})
	return applied, err
}

// ReconcileFillAccumulateTx is the caller-transaction form used when a fill
// page and its intent link must commit or roll back atomically.
func (s *ExecutionIntentStore) ReconcileFillAccumulateTx(tx *gorm.DB, id, orderID, tradeID string, quantity, price, fee float64, currency string, partial bool) (bool, error) {
	return reconcileFillAccumulateTx(tx, id, orderID, tradeID, quantity, price, fee, currency, partial)
}

func reconcileFillAccumulateTx(tx *gorm.DB, id, orderID, tradeID string, quantity, price, fee float64, currency string, partial bool) (bool, error) {
	if id == "" || tradeID == "" {
		return false, errors.New("execution intent fill needs intent id and trade id")
	}
	applied := false
	var existing ExecutionIntentFill
	err := tx.Where("intent_id = ? AND trade_id = ?", id, tradeID).First(&existing).Error
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}
	var intent ExecutionIntent
	if err := tx.First(&intent, "id = ?", id).Error; err != nil {
		return false, fmt.Errorf("load execution intent %s: %w", id, err)
	}
	if intent.ReceiptReconciled {
		var fills []ExecutionIntentFill
		if err := tx.Where("intent_id = ?", id).Order("id ASC").Find(&fills).Error; err != nil {
			return false, fmt.Errorf("load execution intent fills %s: %w", id, err)
		}
		if len(fills) == 0 {
			return false, nil
		}
		var quantity, fee float64
		for _, fill := range fills {
			quantity += fill.Quantity
			fee += fill.Fee
		}
		if !sameIntentAmount(quantity, intent.FilledQuantity) || !sameIntentAmount(fee, intent.Fee) {
			return false, nil
		}
	}
	now := time.Now().UTC().UnixMilli()
	row := ExecutionIntentFill{
		IntentID: id, TradeID: tradeID, OrderID: orderID, Quantity: quantity,
		Price: price, Fee: fee, Currency: currency, Partial: partial, CreatedAt: now,
	}
	if err := tx.Create(&row).Error; err != nil {
		return false, fmt.Errorf("record execution intent fill %s: %w", tradeID, err)
	}
	newQty := intent.FilledQuantity + quantity
	newFee := intent.Fee + fee
	newPrice := price
	if newQty > 0 {
		newPrice = (intent.FillPrice*intent.FilledQuantity + price*quantity) / newQty
	}
	stage := IntentStageSent
	if !partial || intent.RequestedQuantity <= 0 || newQty >= intent.RequestedQuantity-1e-12 {
		stage = IntentStageConfirmed
	}
	updates := map[string]interface{}{
		"stage":              stage,
		"exchange_order_id":  orderID,
		"fill_trade_id":      tradeID,
		"filled_quantity":    newQty,
		"fill_price":         newPrice,
		"fee":                newFee,
		"fee_currency":       currency,
		"receipt_reconciled": true,
		"updated_at":         now,
	}
	if err := tx.Model(&ExecutionIntent{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return false, fmt.Errorf("accumulate execution intent fill %s: %w", tradeID, err)
	}
	applied = true
	return applied, nil
}

func sameIntentAmount(a, b float64) bool {
	scale := math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
	return math.Abs(a-b) <= 1e-12*scale
}

// ListIntentFills returns the per-fill rows of one intent.
func (s *ExecutionIntentStore) ListIntentFills(intentID string) ([]ExecutionIntentFill, error) {
	var rows []ExecutionIntentFill
	err := s.db.Where("intent_id = ?", intentID).Order("created_at ASC, id ASC").Find(&rows).Error
	return rows, err
}
