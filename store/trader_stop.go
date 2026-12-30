package store

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// ErrTraderRunning is returned when a rebind is attempted while the trader
// still holds an autonomous run batch. Stop it first.
var ErrTraderRunning = errors.New("stop the trader before rebinding its account")

// StopOutcome is what one stop commit actually wrote. The API reports these
// two facts as read back from the rows, never as a claim.
type StopOutcome struct {
	IntentWritten    bool
	AuthorityRevoked bool
	AlreadyStopped   bool
	RunID            int64
	AccountKey       string
}

// StopTx writes the stop intent, revokes the trader's account epoch and brings
// its operation row to "succeeded" in one transaction. A stop that names a
// batch the trader no longer runs is refused before any write; a row that is
// already stopped confirms the existing intent.
func (s *TraderStore) StopTx(userID, traderID string, expectedRunID int64, reason string, op *StopOperation) (StopOutcome, error) {
	var outcome StopOutcome
	if op == nil || op.ID == "" {
		return outcome, ErrStopOperationMissing
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row Trader
		if err := tx.Where("id = ? AND user_id = ?", traderID, userID).First(&row).Error; err != nil {
			return err
		}
		outcome.RunID = row.RunID
		if expectedRunID > 0 && row.RunID != expectedRunID {
			return ErrStaleRunBatch
		}
		var exchange Exchange
		if err := tx.Select("account_key").Where("id = ? AND user_id = ?", row.ExchangeID, userID).First(&exchange).Error; err == nil {
			outcome.AccountKey = exchange.AccountKey
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		now := time.Now().UTC()
		switch row.DesiredState {
		case TraderDesiredStopped:
			outcome.AlreadyStopped = true
			outcome.IntentWritten = true
		case TraderDesiredRunning:
			res := tx.Model(&Trader{}).
				Where("id = ? AND user_id = ? AND desired_state = ? AND run_id = ?", traderID, userID, TraderDesiredRunning, row.RunID).
				Updates(map[string]interface{}{
					"desired_state":    TraderDesiredStopped,
					"runtime_status":   runtimeStatusForStopReason(reason),
					"reason":           reason,
					"last_stopped_at":  now,
					"last_stop_reason": reason,
					"updated_at":       now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return fmt.Errorf("trader %s changed while stopping", traderID)
			}
			outcome.IntentWritten = true
		default:
			return fmt.Errorf("trader %s has no stop-able desire %q", traderID, row.DesiredState)
		}
		// Revoking the epoch is keyed by the trader, not the exchange config:
		// a rebind cannot leave an old grant alive under a new row. Capture the
		// currently granted rows first so auditing never lands on a previously
		// revoked grant of another account whose key sorts earlier.
		var granted []AccountExecution
		if err := tx.Where("trader_id = ? AND status = ?", traderID, AccountExecutionGranted).Find(&granted).Error; err != nil {
			return err
		}
		for _, grant := range granted {
			revoke := tx.Model(&AccountExecution{}).
				Where("account_key = ? AND trader_id = ? AND status = ?", grant.AccountKey, traderID, AccountExecutionGranted).
				Updates(map[string]interface{}{
					"status":         AccountExecutionRevoked,
					"revoked_at":     now,
					"revoked_reason": reason,
					"updated_at":     now,
				})
			if revoke.Error != nil {
				return revoke.Error
			}
			if revoke.RowsAffected > 0 {
				outcome.AuthorityRevoked = true
				if _, err := NewExecutionIntentStore(tx).invalidatePrepared(grant.AccountKey, "", "", "authority_revoked: "+reason); err != nil {
					return err
				}
				if err := NewAccountExecutionStore(tx).Audit(grant.AccountKey, "", traderID, grant.Epoch, AccountAuditRevoked, "", reason); err != nil {
					return err
				}
				if outcome.AccountKey == "" || len(granted) == 1 || grant.AccountKey == outcome.AccountKey {
					outcome.AccountKey = grant.AccountKey
				}
			}
		}
		opReason := reason
		if outcome.AlreadyStopped {
			opReason = StopReasonAlreadyStopped
		}
		opRes := tx.Model(&StopOperation{}).Where("id = ?", op.ID).Updates(map[string]interface{}{
			"status":            StopOperationSucceeded,
			"reason":            opReason,
			"account_key":       outcome.AccountKey,
			"run_id":            outcome.RunID,
			"intent_written":    outcome.IntentWritten,
			"authority_revoked": outcome.AuthorityRevoked,
			"updated_at":        now.UnixMilli(),
		})
		if opRes.Error != nil {
			return opRes.Error
		}
		if opRes.RowsAffected != 1 {
			return ErrStopOperationMissing
		}
		return nil
	})
	return outcome, err
}

// ResponsibilityReport lists what a trader still holds that a destructive
// change (delete, rebind, removing the last credential) would drop.
type ResponsibilityReport struct {
	OpenLifecycles   int64 `json:"open_position_lifecycles"`
	OpenPeriods      int64 `json:"open_management_periods"`
	OpenOrders       int64 `json:"open_orders"`
	OpenPositions    int64 `json:"open_position_records"`
	PendingStops     int64 `json:"pending_stop_operations"`
	StopPendingMarks int64 `json:"stop_pending_marks"`
	ActiveRun        bool  `json:"active_run,omitempty"`
}

// traderUpdateFields is the column set TraderStore.Update writes. Update and
// UpdateWithSegment share it so a rebind writes exactly the same row.
func traderUpdateFields(trader *Trader) map[string]interface{} {
	updates := map[string]interface{}{
		"name":                   trader.Name,
		"ai_model_id":            trader.AIModelID,
		"exchange_id":            trader.ExchangeID,
		"strategy_id":            trader.StrategyID,
		"is_cross_margin":        trader.IsCrossMargin,
		"show_in_competition":    trader.ShowInCompetition,
		"btc_eth_leverage":       trader.BTCETHLeverage,
		"altcoin_leverage":       trader.AltcoinLeverage,
		"trading_symbols":        trader.TradingSymbols,
		"custom_prompt":          trader.CustomPrompt,
		"override_base_prompt":   trader.OverrideBasePrompt,
		"system_prompt_template": trader.SystemPromptTemplate,
	}
	if trader.InitialBalance > 0 {
		updates["initial_balance"] = trader.InitialBalance
	}
	if trader.ScanIntervalMinutes > 0 {
		updates["scan_interval_minutes"] = trader.ScanIntervalMinutes
	}
	return updates
}

// UpdateWithSegment writes a trader update and the account-change boundary it
// opens in one transaction, after proving ownership and that the trader is not
// running (AC-13: stop the old autonomous run before rebinding).
func (s *TraderStore) UpdateWithSegment(trader *Trader, seg *TraderAccountSegment) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var row Trader
		if err := tx.Where("id = ? AND user_id = ?", trader.ID, trader.UserID).First(&row).Error; err != nil {
			return err
		}
		if row.DesiredState == TraderDesiredRunning {
			return ErrTraderRunning
		}
		updates := traderUpdateFields(trader)
		if seg != nil && seg.InitialBalanceReset {
			updates["initial_balance"] = 0
		}
		if err := tx.Model(&Trader{}).Where("id = ? AND user_id = ?", trader.ID, trader.UserID).
			Updates(updates).Error; err != nil {
			return err
		}
		if seg != nil {
			if seg.ChangedAt == 0 {
				seg.ChangedAt = time.Now().UTC().UnixMilli()
			}
			return tx.Create(seg).Error
		}
		return nil
	})
}

// Blocking reports whether any responsibility would be lost.
func (r ResponsibilityReport) Blocking() bool {
	return r.ActiveRun || r.OpenLifecycles > 0 || r.OpenPeriods > 0 || r.OpenOrders > 0 ||
		r.OpenPositions > 0 || r.PendingStops > 0 || r.StopPendingMarks > 0
}

// Reasons names each blocking responsibility in a stable order.
func (r ResponsibilityReport) Reasons() []string {
	var reasons []string
	if r.ActiveRun {
		reasons = append(reasons, "active run")
	}
	if r.OpenLifecycles > 0 {
		reasons = append(reasons, "open position lifecycles")
	}
	if r.OpenPeriods > 0 {
		reasons = append(reasons, "open management periods")
	}
	if r.OpenOrders > 0 {
		reasons = append(reasons, "open orders")
	}
	if r.OpenPositions > 0 {
		reasons = append(reasons, "open position records")
	}
	if r.PendingStops > 0 {
		reasons = append(reasons, "pending stop operations")
	}
	if r.StopPendingMarks > 0 {
		reasons = append(reasons, "stop-pending marks")
	}
	return reasons
}

var terminalOrderStatuses = []string{"FILLED", "CANCELED", "CANCELLED", "REJECTED", "EXPIRED", "CLOSED"}

func responsibilityReport(tx *gorm.DB, traderID string, stopPendingMarks int64) (ResponsibilityReport, error) {
	report := ResponsibilityReport{StopPendingMarks: stopPendingMarks}
	counts := []struct {
		dest  *int64
		model interface{}
		where string
		args  []interface{}
	}{
		{&report.OpenLifecycles, &PositionLifecycle{}, "manager_trader_id = ? AND end_at = 0", []interface{}{traderID}},
		{&report.OpenPeriods, &PositionManagementPeriod{}, "trader_id = ? AND ended_at = 0", []interface{}{traderID}},
		{&report.OpenOrders, &TraderOrder{}, "trader_id = ? AND status NOT IN ?", []interface{}{traderID, terminalOrderStatuses}},
		{&report.OpenPositions, &TraderPosition{}, "trader_id = ? AND status = ?", []interface{}{traderID, PositionStatusOpen}},
		{&report.PendingStops, &StopOperation{}, "trader_id = ? AND status IN ?", []interface{}{traderID, []string{StopOperationPending, StopOperationSevere}}},
	}
	for _, c := range counts {
		if err := tx.Model(c.model).Where(c.where, c.args...).Count(c.dest).Error; err != nil {
			return ResponsibilityReport{}, err
		}
	}
	return report, nil
}

// Responsibilities is the read-only report used before a destructive change.
func (s *TraderStore) Responsibilities(traderID string, stopPendingMarks int64) (ResponsibilityReport, error) {
	return responsibilityReport(s.db, traderID, stopPendingMarks)
}

// DeleteTx deletes one trader only after proving ownership and that no
// responsibility is left. The trader row is the first and conditional write:
// another user's call, or a refused one, never reaches the history tables.
func (s *TraderStore) DeleteTx(userID, traderID string, stopPendingMarks int64) (ResponsibilityReport, error) {
	var report ResponsibilityReport
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row Trader
		if err := tx.Where("id = ? AND user_id = ?", traderID, userID).First(&row).Error; err != nil {
			return err
		}
		var err error
		report, err = responsibilityReport(tx, traderID, stopPendingMarks)
		if err != nil {
			return err
		}
		report.ActiveRun = row.DesiredState == TraderDesiredRunning
		if report.Blocking() {
			return ErrResponsibilityPending
		}
		res := tx.Where("id = ? AND user_id = ?", traderID, userID).Delete(&Trader{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		return tx.Where("trader_id = ?", traderID).Delete(&EquitySnapshot{}).Error
	})
	if err != nil {
		return report, err
	}
	return report, nil
}
