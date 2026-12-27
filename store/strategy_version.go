package store

import (
	"fmt"

	"gorm.io/gorm"
)

const (
	strategyVersionMigrationID          = "strategy_version_v1"
	strategyRunSnapshotMigrationID      = "strategy_run_snapshot_v1"
	traderRunStrategyVersionMigrationID = "trader_run_strategy_version_v1"
)

func init() {
	RegisterMigration(Migration{ID: strategyVersionMigrationID, Run: migrateStrategyVersion})
	RegisterMigration(Migration{ID: strategyRunSnapshotMigrationID, Run: migrateStrategyRunSnapshots})
	RegisterMigration(Migration{ID: traderRunStrategyVersionMigrationID, Run: migrateTraderRunStrategyVersion})
}

// migrateStrategyVersion gives every existing strategy its first revision.
func migrateStrategyVersion(tx *gorm.DB) (int64, error) {
	if !tx.Migrator().HasTable(&Strategy{}) {
		return 0, nil
	}
	if !tx.Migrator().HasColumn(&Strategy{}, "Version") {
		if err := tx.Migrator().AddColumn(&Strategy{}, "Version"); err != nil {
			return 0, fmt.Errorf("add strategies.version: %w", err)
		}
	}
	backfilled := tx.Exec(`UPDATE strategies SET version = 1 WHERE version IS NULL OR version < 1`)
	if backfilled.Error != nil {
		return 0, fmt.Errorf("backfill strategies.version: %w", backfilled.Error)
	}
	var invalid int64
	if err := tx.Raw(`SELECT COUNT(*) FROM strategies WHERE version IS NULL OR version < 1`).Scan(&invalid).Error; err != nil {
		return backfilled.RowsAffected, err
	}
	if invalid > 0 {
		return backfilled.RowsAffected, fmt.Errorf("%d strategy rows still carry no version", invalid)
	}
	return backfilled.RowsAffected, nil
}

// migrateStrategyRunSnapshots creates the immutable snapshot table.
func migrateStrategyRunSnapshots(tx *gorm.DB) (int64, error) {
	if tx.Migrator().HasTable(&StrategyRunSnapshot{}) {
		return 0, nil
	}
	if err := tx.Migrator().CreateTable(&StrategyRunSnapshot{}); err != nil {
		return 0, fmt.Errorf("create strategy_run_snapshots: %w", err)
	}
	return 0, nil
}

// migrateTraderRunStrategyVersion adds the adopted version of the run batch.
// Legacy rows stay at 0: their running config cannot be proven, so a restore
// restricts them instead of silently adopting the latest saved config.
func migrateTraderRunStrategyVersion(tx *gorm.DB) (int64, error) {
	if !tx.Migrator().HasTable(&Trader{}) {
		return 0, nil
	}
	if !tx.Migrator().HasColumn(&Trader{}, "RunStrategyVersion") {
		if err := tx.Migrator().AddColumn(&Trader{}, "RunStrategyVersion"); err != nil {
			return 0, fmt.Errorf("add traders.run_strategy_version: %w", err)
		}
	}
	var invalid int64
	if err := tx.Raw(`SELECT COUNT(*) FROM traders WHERE run_strategy_version IS NULL OR run_strategy_version < 0`).
		Scan(&invalid).Error; err != nil {
		return 0, err
	}
	if invalid > 0 {
		return 0, fmt.Errorf("%d trader rows carry an invalid run strategy version", invalid)
	}
	return 0, nil
}
