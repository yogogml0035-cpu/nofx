package store

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// ReconcileFillAccumulate records one exchange fill against an intent and
// accumulates quantity, fee and price across all of the order's fills. A
// repeated trade id returns false and changes nothing. The stage stays "sent"
// while partial fills remain and only reaches "confirmed" on the final fill.
func (s *ExecutionIntentStore) ReconcileFillAccumulate(id, orderID, tradeID string, quantity, price, fee float64, currency string, partial bool) (bool, error) {
	if id == "" || tradeID == "" {
		return false, errors.New("execution intent fill needs intent id and trade id")
	}
	applied := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var existing ExecutionIntentFill
		err := tx.Where("intent_id = ? AND trade_id = ?", id, tradeID).First(&existing).Error
		if err == nil {
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var intent ExecutionIntent
		if err := tx.First(&intent, "id = ?", id).Error; err != nil {
			return fmt.Errorf("load execution intent %s: %w", id, err)
		}
		now := time.Now().UTC().UnixMilli()
		row := ExecutionIntentFill{
			IntentID: id, TradeID: tradeID, OrderID: orderID, Quantity: quantity,
			Price: price, Fee: fee, Currency: currency, Partial: partial, CreatedAt: now,
		}
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("record execution intent fill %s: %w", tradeID, err)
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
			return fmt.Errorf("accumulate execution intent fill %s: %w", tradeID, err)
		}
		applied = true
		return nil
	})
	return applied, err
}

// ListIntentFills returns the per-fill rows of one intent.
func (s *ExecutionIntentStore) ListIntentFills(intentID string) ([]ExecutionIntentFill, error) {
	var rows []ExecutionIntentFill
	err := s.db.Where("intent_id = ?", intentID).Order("created_at ASC, id ASC").Find(&rows).Error
	return rows, err
}
