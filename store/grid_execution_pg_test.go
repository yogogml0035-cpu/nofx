package store

import (
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gridExecutionPGConfig(t *testing.T) DBConfig {
	t.Helper()
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL grid execution migration skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	return DBConfig{
		Type: DBTypePostgres, Host: host, Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
}

func TestGridExecutionMigrationPostgres(t *testing.T) {
	cfg := gridExecutionPGConfig(t)
	first, err := NewWithConfig(cfg)
	require.NoError(t, err)
	require.NoError(t, first.GormDB().Exec("DELETE FROM schema_migrations WHERE id = ?", gridExecutionMigrationID).Error)
	for _, table := range []string{
		"grid_execution_actions", "grid_action_audits",
		"grid_protection_checks", "grid_execution_rounds",
	} {
		require.NoError(t, first.GormDB().Exec("DROP TABLE IF EXISTS "+table).Error)
	}
	require.NoError(t, first.Close())

	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })
	for _, model := range []interface{}{
		&GridExecutionAction{}, &GridActionAudit{},
		&GridProtectionCheck{}, &GridExecutionRound{},
	} {
		assert.True(t, second.GormDB().Migrator().HasTable(model), "missing %T after PG migration", model)
	}
	var marker struct {
		RowsAffected int64
	}
	require.NoError(t, second.GormDB().Table("schema_migrations").
		Select("rows_affected").Where("id = ?", gridExecutionMigrationID).Scan(&marker).Error)
	assert.Equal(t, int64(4), marker.RowsAffected)

	action := &GridExecutionAction{
		ActionID: "run-pg:grid:g-pg:cell:0:buy", AccountKey: "acct-pg-grid", TraderID: "trader-pg-grid",
		RunID: 11, GridID: "g-pg", CellIndex: 0, RoundID: "round-pg",
		OperationID: "op-pg-grid", ClientOrderID: "g23-pg",
		ExchangeOrderID: "pg-order-1", Symbol: "DOGEUSDT", Side: "BUY", Action: "open_long",
		Stage: GridStagePartiallyFilled, Price: 100, RequestedQuantity: 10,
		FilledQuantity: 4, RemainingQuantity: 6, RiskReserved: 100, RiskIncreasing: true,
	}
	require.NoError(t, second.Grid().SaveGridExecutionAction(action))
	require.NoError(t, second.Grid().AppendGridActionAudit(&GridActionAudit{
		ActionID: action.ActionID, OperationID: action.OperationID,
		ExchangeOrderID: action.ExchangeOrderID, Phase: GridAuditAccepted,
		Status: GridStageAccepted, Price: 100, Quantity: 10,
	}))
	require.NoError(t, second.Grid().SaveGridProtectionCheck(&GridProtectionCheck{
		ActionID: action.ActionID, OperationID: action.OperationID,
		ExchangeOrderID: action.ExchangeOrderID, Symbol: "DOGEUSDT", Side: "long",
		Status: GridProtectionCheckProtected, NetQuantity: 4, StopLoss: 95, TakeProfit: 110,
		CoverageValid: true,
	}))
	require.NoError(t, second.Grid().SaveGridExecutionRound(&GridExecutionRound{
		RoundID: action.RoundID, AccountKey: action.AccountKey, TraderID: action.TraderID,
		RunID: 11, GridID: "g-pg", Status: GridRoundPartialFailed,
		AcceptedCount: 1, RejectedCount: 1, ActionsJSON: "[]",
	}))
	_, _, err = second.StopOperation().GetOrCreate(&StopOperation{
		ID: "op-stop-pg-grid", UserID: "user-pg-grid", TraderID: "trader-pg-grid",
		AccountKey: "acct-pg-grid", RunID: 11, Status: StopOperationSucceeded,
	})
	require.NoError(t, err)
	require.NoError(t, second.Grid().UpdateStopOperationCancelItems("op-stop-pg-grid", []GridCancelItem{{
		ActionID: action.ActionID, OperationID: action.OperationID, OrderID: action.ExchangeOrderID,
		Status: GridCancelStatusPending, Symbol: "DOGEUSDT",
	}}))

	third, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	loaded, err := third.Grid().FindGridExecutionActionByOrder("acct-pg-grid", "trader-pg-grid", "pg-order-1")
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, GridStagePartiallyFilled, loaded.Stage)
	assert.InDelta(t, 4, loaded.FilledQuantity, 1e-12)
	audits, err := third.Grid().ListGridActionAudits(action.ActionID)
	require.NoError(t, err)
	require.Len(t, audits, 1)
	checks, err := third.Grid().ListGridProtectionChecks(action.ActionID)
	require.NoError(t, err)
	require.Len(t, checks, 1)
	round, err := third.Grid().LoadGridExecutionRound("round-pg")
	require.NoError(t, err)
	require.NotNil(t, round)
	assert.Equal(t, GridRoundPartialFailed, round.Status)
	stopOp, err := third.StopOperation().Get("op-stop-pg-grid")
	require.NoError(t, err)
	assert.Contains(t, stopOp.CancelItems, "pg-order-1")

	require.NoError(t, third.RunMigrations())
	var count int64
	require.NoError(t, third.GormDB().Table("schema_migrations").
		Where("id = ?", gridExecutionMigrationID).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}
