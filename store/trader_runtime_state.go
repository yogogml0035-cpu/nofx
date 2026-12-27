package store

import (
	"fmt"

	"gorm.io/gorm"
)

const traderRuntimeStateMigrationID = "trader_runtime_state_v1"

// TraderRuntimeStateMigrationReviewReason marks a legacy row whose running flag
// contradicts its own stop evidence. The row keeps the flag and is left for the
// user to review; it is never woken as running.
const TraderRuntimeStateMigrationReviewReason = "legacy_flag_conflict"

func init() {
	RegisterMigration(Migration{
		ID:  traderRuntimeStateMigrationID,
		Run: migrateTraderRuntimeState,
	})
}

// migrateTraderRuntimeState derives the split state from the frozen running
// flag. Only rows that have no derived state yet are touched, so a rerun or a
// later rebuild can never overwrite what the user or the runtime has since
// written.
func migrateTraderRuntimeState(tx *gorm.DB) (int64, error) {
	if !tx.Migrator().HasTable("traders") {
		return 0, nil
	}
	legacy, err := hasLegacyRunningColumn(tx)
	if err != nil {
		return 0, err
	}
	if !legacy {
		// A schema created by this version never had the old flag, so there is
		// nothing to derive.
		return 0, verifyTraderRuntimeState(tx, false)
	}
	// A row that says running while its own stop evidence says stopped is a
	// conflict: keep the flag, do not wake it, and flag it for review.
	conflicts := tx.Exec(`UPDATE traders SET
		desired_state = ?, runtime_status = ?, reason = ?, run_strategy_id = strategy_id
		WHERE desired_state = '' AND is_running = ?
		AND (last_stopped_at IS NOT NULL OR last_stop_reason <> '')`,
		TraderDesiredStopped, TraderRuntimeRestricted, TraderRuntimeStateMigrationReviewReason, true)
	if conflicts.Error != nil {
		return 0, fmt.Errorf("review conflicting running flags: %w", conflicts.Error)
	}
	derived := tx.Exec(`UPDATE traders SET
		desired_state = CASE WHEN is_running = ? THEN ? ELSE ? END,
		runtime_status = CASE WHEN is_running = ? THEN ? ELSE ? END,
		reason = '',
		run_strategy_id = CASE WHEN is_running = ? THEN strategy_id ELSE '' END
		WHERE desired_state = ''`,
		true, TraderDesiredRunning, TraderDesiredStopped,
		true, TraderRuntimeRecovering, TraderRuntimeStopped,
		true)
	if derived.Error != nil {
		return conflicts.RowsAffected, fmt.Errorf("derive trader runtime state: %w", derived.Error)
	}
	converted := conflicts.RowsAffected + derived.RowsAffected
	if err := verifyTraderRuntimeState(tx, true); err != nil {
		return converted, err
	}
	return converted, nil
}

// hasLegacyRunningColumn reports whether the pre-split flag still exists.
func hasLegacyRunningColumn(tx *gorm.DB) (bool, error) {
	if tx.Dialector.Name() == "postgres" {
		var count int64
		if err := tx.Raw(`SELECT COUNT(*) FROM information_schema.columns
			WHERE table_name = 'traders' AND column_name = 'is_running'`).Scan(&count).Error; err != nil {
			return false, err
		}
		return count > 0, nil
	}
	var columns []struct {
		Name string `gorm:"column:name"`
	}
	if err := tx.Raw(`PRAGMA table_info(traders)`).Scan(&columns).Error; err != nil {
		return false, err
	}
	for _, column := range columns {
		if column.Name == "is_running" {
			return true, nil
		}
	}
	return false, nil
}

// verifyTraderRuntimeState refuses to commit a half-converted table. The
// conflict check only applies where the old flag exists.
func verifyTraderRuntimeState(tx *gorm.DB, legacy bool) error {
	var unconverted int64
	if err := tx.Raw(`SELECT COUNT(*) FROM traders WHERE desired_state = '' OR runtime_status = ''`).
		Scan(&unconverted).Error; err != nil {
		return err
	}
	if unconverted > 0 {
		return fmt.Errorf("%d trader rows still carry no runtime state", unconverted)
	}
	var unknown int64
	if err := tx.Raw(`SELECT COUNT(*) FROM traders
		WHERE desired_state NOT IN (?, ?) OR runtime_status NOT IN (?, ?, ?, ?, ?)`,
		TraderDesiredRunning, TraderDesiredStopped,
		TraderRuntimeStopped, TraderRuntimeRecovering, TraderRuntimeRunning,
		TraderRuntimeRestricted, TraderRuntimeFailed).Scan(&unknown).Error; err != nil {
		return err
	}
	if unknown > 0 {
		return fmt.Errorf("%d trader rows carry an unknown state", unknown)
	}
	if !legacy {
		return nil
	}
	var forged int64
	if err := tx.Raw(`SELECT COUNT(*) FROM traders
		WHERE is_running = ? AND (last_stopped_at IS NOT NULL OR last_stop_reason <> '')
		AND desired_state = ?`, true, TraderDesiredRunning).Scan(&forged).Error; err != nil {
		return err
	}
	if forged > 0 {
		return fmt.Errorf("%d conflicting rows were written as running", forged)
	}
	return nil
}
