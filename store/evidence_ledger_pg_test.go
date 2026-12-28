package store

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// AC-16 on PostgreSQL: the evidence ledger migration creates its tables and
// columns, a page transaction commits, and a second connection reads the raw
// facts, the split legs, the funding flows, the cursor and the recalculation
// start back. The PG env is mandatory: the harness counts skip in the -json
// stream and must find zero.
func TestEvidenceLedgerMigrationAndPageTransactionPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL evidence ledger test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	cfg := DBConfig{
		Type: DBTypePostgres, Host: host, Port: port, User: os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"), DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
	st, err := NewWithConfig(cfg)
	require.NoError(t, err)
	require.NoError(t, st.GormDB().Exec("DELETE FROM schema_migrations WHERE id = ?", evidenceLedgerMigrationID).Error)
	for _, table := range []string{
		"trader_fill_legs", "trader_fill_sync_cursors", "trader_funding_entries",
		"trader_funding_cursors", "trader_recalc_cursors", "trader_fill_conflicts", "execution_intent_fills",
	} {
		require.NoError(t, st.GormDB().Exec("DROP TABLE IF EXISTS "+table).Error)
	}
	for _, column := range []string{"account_key", "operation_id", "raw_quantity", "raw_price", "raw_fee", "fee_sign", "exec_time_ns"} {
		require.NoError(t, st.GormDB().Exec("ALTER TABLE trader_orders DROP COLUMN IF EXISTS "+column).Error)
	}
	for _, column := range []string{"account_key", "operation_id", "position_id", "leg_count", "raw_price", "raw_quantity", "raw_fee", "fee_sign", "fee_signed", "exec_time_ns", "create_time_raw"} {
		require.NoError(t, st.GormDB().Exec("ALTER TABLE trader_fills DROP COLUMN IF EXISTS "+column).Error)
	}
	require.NoError(t, st.GormDB().Exec("DELETE FROM trader_fills WHERE exchange_id = ?", "ex-pg-19").Error)
	require.NoError(t, st.GormDB().Exec("DELETE FROM trader_orders WHERE exchange_id = ?", "ex-pg-19").Error)
	require.NoError(t, st.GormDB().Exec("DELETE FROM trader_fills WHERE exchange_trade_id IN ?", []string{"pg-67", "pg-68", "pg-101"}).Error)
	require.NoError(t, st.GormDB().Exec("DELETE FROM trader_orders WHERE exchange_order_id IN ?", []string{"pg-967", "pg-9101"}).Error)
	require.NoError(t, st.Close())

	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })
	for _, model := range []interface{}{
		&TraderFillLeg{}, &FillSyncCursor{}, &FundingEntry{}, &FundingSyncCursor{},
		&RecalcCursor{}, &FillConflict{}, &ExecutionIntentFill{},
	} {
		assert.True(t, second.GormDB().Migrator().HasTable(model), "missing %T", model)
	}
	for _, column := range []string{"AccountKey", "OperationID", "RawQuantity", "RawPrice", "RawFee", "FeeSign", "ExecTimeNs"} {
		assert.True(t, second.GormDB().Migrator().HasColumn(&TraderOrder{}, column), "missing trader_orders.%s", column)
	}
	for _, column := range []string{"AccountKey", "OperationID", "PositionID", "LegCount", "RawPrice", "RawQuantity", "RawFee", "FeeSign", "FeeSigned", "ExecTimeNs", "CreateTimeRaw"} {
		assert.True(t, second.GormDB().Migrator().HasColumn(&TraderFill{}, column), "missing trader_fills.%s", column)
	}
	assert.True(t, second.GormDB().Migrator().HasColumn(&FillSyncCursor{}, "Reordered"), "missing trader_fill_sync_cursors.reordered")
	for _, index := range []string{
		"idx_orders_exchange_unique", "idx_fills_exchange_unique", "idx_funding_flow_unique",
		"idx_fill_legs_trade", "idx_recalc_pending", "idx_recalc_pending_unique", "idx_orders_account",
		"idx_fills_account", "idx_fills_position",
	} {
		var count int64
		require.NoError(t, second.GormDB().Raw(
			`SELECT COUNT(*) FROM pg_indexes WHERE schemaname = current_schema() AND indexname = ?`, index).Scan(&count).Error)
		assert.Equal(t, int64(1), count, "missing PostgreSQL index %s", index)
	}
	t.Logf("PG evidence hit counts: tables=7 columns=19 indexes=9")
	var applied int64
	require.NoError(t, second.GormDB().Table("schema_migrations").
		Where("id = ?", evidenceLedgerMigrationID).Count(&applied).Error)
	require.Equal(t, int64(1), applied)
	var rows int64
	require.NoError(t, second.GormDB().Table("schema_migrations").
		Where("id = ?", evidenceLedgerMigrationID).Select("rows_affected").Scan(&rows).Error)
	assert.Equal(t, int64(7), rows, "the migration created seven tables")

	now := time.Now().UTC().UnixMilli()
	cursor, err := second.EvidenceLedger().BeginFillSync("ex-pg-19", "acct-pg-19", FillSyncStreamDefault, now)
	require.NoError(t, err)
	cursor.CursorTimeMs = now - 3600*1000
	rolledBack := rawFill("pg-rollback", "pg-rollback-order", now*int64(time.Millisecond), 1, 0.05, 0.001, "-0.001")
	rolledBack.ExchangeID, rolledBack.AccountKey = "ex-pg-19", "acct-pg-19"
	_, err = second.EvidenceLedger().ApplyFillPage(FillPage{
		ExchangeID: "ex-pg-19", AccountKey: "acct-pg-19", Stream: FillSyncStreamDefault,
		Limit: 10, Trades: []RawFill{rolledBack}, Cursor: cursor,
		Project: func(tx *gorm.DB, applied AppliedFill) error { return assert.AnError },
	})
	require.Error(t, err)
	observer, err := NewWithConfig(cfg)
	require.NoError(t, err)
	var rollbackCount int64
	require.NoError(t, observer.GormDB().Model(&TraderFill{}).Where("exchange_trade_id = ?", "pg-rollback").Count(&rollbackCount).Error)
	assert.Zero(t, rollbackCount, "PostgreSQL must roll back the whole page")
	require.NoError(t, observer.Close())
	trades := []RawFill{
		rawFill("pg-67", "pg-967", now*int64(time.Millisecond), 17, 0.05, 0.001, "-0.001"),
		rawFill("pg-68", "pg-967", now*int64(time.Millisecond)+1, 17, 0.05, 0.001, "-0.001"),
		rawFill("pg-101", "pg-9101", (now-7200*1000)*int64(time.Millisecond), 5, 0.05, 0.10, "-0.10",
			RawFillLeg{Index: 0, Action: "close_long", Quantity: 2, RawQuantity: "2", Fee: 0.04, RawFee: "0.04"},
			RawFillLeg{Index: 1, Action: "open_short", Quantity: 3, RawQuantity: "3", Fee: 0.06, RawFee: "0.06"},
		),
	}
	for i := range trades {
		trades[i].ExchangeID = "ex-pg-19"
		trades[i].AccountKey = "acct-pg-19"
	}
	result, err := second.EvidenceLedger().ApplyFillPage(FillPage{
		ExchangeID: "ex-pg-19", AccountKey: "acct-pg-19", Stream: FillSyncStreamDefault,
		Limit: 10, Cursor: cursor,
		Trades: trades,
	})
	require.NoError(t, err)
	assert.Equal(t, 3, result.NewFills)
	assert.Equal(t, 2, result.NewOrders, "one order for two fills, one for the reversal")
	require.NotNil(t, result.Recalc, "the late reversal emits a recalculation cursor")
	assert.Equal(t, RecalcReasonLateFill, result.Recalc.Reason)

	fundingCursor, err := second.EvidenceLedger().BeginFundingSync("ex-pg-19", "acct-pg-19", "USDT", FundingSyncStreamDefault, now)
	require.NoError(t, err)
	_, err = second.EvidenceLedger().ApplyFundingPage(FundingPage{
		ExchangeID: "ex-pg-19", AccountKey: "acct-pg-19", Currency: "USDT", Stream: FundingSyncStreamDefault,
		Limit: 10, Complete: true, Cursor: fundingCursor,
		Entries: []RawFundingEntry{
			{ExchangeID: "ex-pg-19", AccountKey: "acct-pg-19", Currency: "USDT", FlowID: "pg-f1",
				Contract: "DOGE_USDT", RawAmount: "0.001", Amount: 0.001, Sign: 1, TimeNs: now * int64(time.Millisecond)},
			{ExchangeID: "ex-pg-19", AccountKey: "acct-pg-19", Currency: "USDT", FlowID: "pg-f2",
				Contract: "DOGE_USDT", RawAmount: "0.001", Amount: 0.001, Sign: 1, TimeNs: now * int64(time.Millisecond)},
		},
	})
	require.NoError(t, err)

	third, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	fills, err := third.EvidenceLedger().ListFillsByOrder("ex-pg-19", "pg-967")
	require.NoError(t, err)
	assert.Len(t, fills, 2, "a second connection reads both fills of one order")
	if len(fills) == 2 {
		assert.Equal(t, "-0.001", fills[0].RawFee)
		assert.Equal(t, now*int64(time.Millisecond), fills[0].ExecTimeNs)
	}
	reversal, err := third.Order().GetFillByExchangeTradeID("ex-pg-19", "pg-101")
	require.NoError(t, err)
	require.NotNil(t, reversal)
	legs, err := third.EvidenceLedger().ListFillLegs(reversal.ID)
	require.NoError(t, err)
	require.Len(t, legs, 2)
	assert.InDelta(t, 0.04, legs[0].Fee, 1e-12)
	assert.InDelta(t, 0.06, legs[1].Fee, 1e-12)
	entries, err := third.EvidenceLedger().ListFundingEntries("ex-pg-19", "acct-pg-19", 10)
	require.NoError(t, err)
	assert.Len(t, entries, 2, "a second connection reads both funding flows")
	recalcs, err := third.EvidenceLedger().ListPendingRecalcCursors("ex-pg-19", "acct-pg-19", 10)
	require.NoError(t, err)
	assert.Len(t, recalcs, 1)
}
