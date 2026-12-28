package store

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGridExecutionMigrationCreatesOrderCancelAndProtectionTables(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "grid-execution-store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	for _, model := range []interface{}{
		&GridExecutionAction{}, &GridActionAudit{},
		&GridProtectionCheck{}, &GridExecutionRound{},
	} {
		assert.True(t, st.GormDB().Migrator().HasTable(model), "missing %T", model)
	}
	var marker struct {
		RowsAffected int64
	}
	require.NoError(t, st.GormDB().Table("schema_migrations").
		Select("rows_affected").Where("id = ?", gridExecutionMigrationID).Scan(&marker).Error)
	assert.Equal(t, int64(4), marker.RowsAffected)
	require.NoError(t, st.RunMigrations())
	var count int64
	require.NoError(t, st.GormDB().Table("schema_migrations").
		Where("id = ?", gridExecutionMigrationID).Count(&count).Error)
	assert.Equal(t, int64(1), count, "migration marker is one-shot")

	action := &GridExecutionAction{
		ActionID: "run1:grid:g1:cell:0:buy", AccountKey: "acct-sqlite", TraderID: "trader-sqlite",
		RunID: 1, GridID: "g1", CellIndex: 0, RoundID: "round-1",
		OperationID: "op-1", ClientOrderID: "g23-sqlite",
		ExchangeOrderID: "9001", Symbol: "DOGEUSDT", Side: "BUY", Action: "open_long",
		Stage: GridStageOpen, Price: 100, RequestedQuantity: 10, RemainingQuantity: 10,
		RiskReserved: 100, RiskIncreasing: true,
	}
	require.NoError(t, st.Grid().SaveGridExecutionAction(action))
	require.NoError(t, st.Grid().AppendGridActionAudit(&GridActionAudit{
		ActionID: action.ActionID, RoundID: action.RoundID, OperationID: action.OperationID,
		ExchangeOrderID: action.ExchangeOrderID, Phase: GridAuditAccepted,
		Status: GridStageAccepted, Price: 100, Quantity: 10,
	}))
	require.NoError(t, st.Grid().SaveGridProtectionCheck(&GridProtectionCheck{
		ActionID: action.ActionID, OperationID: action.OperationID,
		ExchangeOrderID: action.ExchangeOrderID, Symbol: "DOGEUSDT", Side: "long",
		Status: GridProtectionCheckProtected, NetQuantity: 4, StopLoss: 95, TakeProfit: 110,
		CoverageValid: true,
	}))
	require.NoError(t, st.Grid().SaveGridExecutionRound(&GridExecutionRound{
		RoundID: action.RoundID, AccountKey: action.AccountKey, TraderID: action.TraderID,
		RunID: 1, GridID: "g1", Status: GridRoundPartialFailed,
		AcceptedCount: 1, RejectedCount: 1, ActionsJSON: "[]",
	}))

	loaded, err := st.Grid().FindGridExecutionActionByOrder("acct-sqlite", "trader-sqlite", "9001")
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, action.ActionID, loaded.ActionID)
	audits, err := st.Grid().ListGridActionAudits(action.ActionID)
	require.NoError(t, err)
	require.Len(t, audits, 1)
	checks, err := st.Grid().ListGridProtectionChecks(action.ActionID)
	require.NoError(t, err)
	require.Len(t, checks, 1)
	round, err := st.Grid().LoadGridExecutionRound(action.RoundID)
	require.NoError(t, err)
	require.NotNil(t, round)
	assert.Equal(t, GridRoundPartialFailed, round.Status)

	_, _, err = st.StopOperation().GetOrCreate(&StopOperation{
		ID: "op-stop-sqlite", UserID: "user-sqlite", TraderID: "trader-sqlite",
		Status: StopOperationSucceeded,
	})
	require.NoError(t, err)
	require.NoError(t, st.Grid().UpdateStopOperationCancelItems("op-stop-sqlite", []GridCancelItem{{
		ActionID: action.ActionID, OperationID: action.OperationID, OrderID: "9001",
		Status: GridCancelStatusPending, Symbol: "DOGEUSDT",
	}}))
	stopOp, err := st.StopOperation().Get("op-stop-sqlite")
	require.NoError(t, err)
	assert.Contains(t, stopOp.CancelItems, "9001")
}
