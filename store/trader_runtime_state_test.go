package store

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const legacyRuntimeUser = "user-legacy"

// seedLegacyRuntimeRows writes the three legacy shapes the migration has to
// tell apart: a clean running flag, a clean stop and a flag that contradicts its
// own stop evidence. The new columns are left at their unconverted default.
func seedLegacyRuntimeRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Exec(`DELETE FROM traders WHERE user_id = ?`, legacyRuntimeUser).Error)
	require.NoError(t, db.Exec(`DELETE FROM schema_migrations WHERE id = ?`, traderRuntimeStateMigrationID).Error)
	legacy, err := hasLegacyRunningColumn(db)
	require.NoError(t, err)
	if !legacy {
		// A schema written by the pre-split version still carries the old flag.
		require.NoError(t, db.Exec(`ALTER TABLE traders ADD COLUMN is_running BOOLEAN NOT NULL DEFAULT false`).Error)
	}
	for _, row := range []struct {
		id       string
		running  bool
		stopped  bool
		reason   string
		strategy string
	}{
		{"legacy-running", true, false, "", "strategy-running"},
		{"legacy-stopped", false, true, TraderStopReasonManual, "strategy-stopped"},
		{"legacy-conflict", true, true, TraderStopReasonManual, "strategy-conflict"},
	} {
		stopAt := "NULL"
		if row.stopped {
			stopAt = "CURRENT_TIMESTAMP"
		}
		require.NoError(t, db.Exec(`INSERT INTO traders
			(id, user_id, name, ai_model_id, exchange_id, strategy_id, initial_balance,
			 is_running, last_stopped_at, last_stop_reason, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, `+stopAt+`, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
			row.id, legacyRuntimeUser, row.id, "model-legacy", "exchange-legacy", row.strategy,
			100.0, row.running, row.reason).Error)
	}
}

func assertLegacyRuntimeRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	read := func(id string) Trader {
		var row Trader
		require.NoError(t, db.Where("id = ?", id).First(&row).Error)
		return row
	}

	running := read("legacy-running")
	assert.Equal(t, TraderDesiredRunning, running.DesiredState)
	assert.Equal(t, TraderRuntimeRecovering, running.RuntimeStatus)
	assert.Empty(t, running.Reason)
	assert.Equal(t, "strategy-running", running.RunStrategyID)
	assert.Zero(t, running.RunID)
	assert.False(t, running.Running(), "a recovering trader is not running yet")

	stopped := read("legacy-stopped")
	assert.Equal(t, TraderDesiredStopped, stopped.DesiredState)
	assert.Equal(t, TraderRuntimeStopped, stopped.RuntimeStatus)
	assert.Empty(t, stopped.Reason)
	assert.Empty(t, stopped.RunStrategyID)

	conflict := read("legacy-conflict")
	assert.Equal(t, TraderDesiredStopped, conflict.DesiredState, "a conflicting flag is never woken as running")
	assert.Equal(t, TraderRuntimeRestricted, conflict.RuntimeStatus)
	assert.Equal(t, TraderRuntimeStateMigrationReviewReason, conflict.Reason)
	assert.Equal(t, "strategy-conflict", conflict.RunStrategyID)

	// The frozen flag is evidence: the migration derives from it and never rewrites it.
	var flagged int64
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM traders WHERE id = ? AND is_running = ?`,
		"legacy-conflict", true).Scan(&flagged).Error)
	assert.Equal(t, int64(1), flagged, "the original flag is kept for review")
}

// AC-01/AC-08: legacy rows derive their desire and runtime status from the old
// flag, a conflicting row is never written as running, and a rerun changes
// nothing (including a stop the user made after the first run).
func TestTraderRuntimeStateMigrationDerivesLegacyRows(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "runtime-state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	seedLegacyRuntimeRows(t, st.GormDB())
	require.NoError(t, st.RunMigrations())
	assertLegacyRuntimeRows(t, st.GormDB())

	// The user stops the recovering trader; a rerun must not wake it again.
	require.NoError(t, st.Trader().UpdateStatus(legacyRuntimeUser, "legacy-running", false))
	seedRerun(t, st.GormDB())
	require.NoError(t, st.RunMigrations())

	row, err := st.Trader().GetByID("legacy-running")
	require.NoError(t, err)
	assert.Equal(t, TraderDesiredStopped, row.DesiredState, "a rerun must not overwrite the user's stop")
	assert.Equal(t, TraderRuntimeStopped, row.RuntimeStatus)
	conflict, err := st.Trader().GetByID("legacy-conflict")
	require.NoError(t, err)
	assert.Equal(t, TraderRuntimeStateMigrationReviewReason, conflict.Reason)
}

// seedRerun clears the completion marker without touching any row.
func seedRerun(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Exec(`DELETE FROM schema_migrations WHERE id = ?`, traderRuntimeStateMigrationID).Error)
}

// AC-06: every run batch takes the next run_id, and a stop does not reuse it.
func TestMarkStartedIssuesMonotonicRunID(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "run-id.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Trader().Create(&Trader{
		ID: "trader-batch", UserID: "user-1", Name: "batch", AIModelID: "m", ExchangeID: "e",
		StrategyID: "strategy-batch",
	}))

	runID := func() int64 {
		row, err := st.Trader().GetByID("trader-batch")
		require.NoError(t, err)
		return row.RunID
	}
	assert.Zero(t, runID(), "a trader that never ran has no batch")

	require.NoError(t, st.Trader().MarkStarted("user-1", "trader-batch"))
	assert.Equal(t, int64(1), runID())
	require.NoError(t, st.Trader().MarkStopped("user-1", "trader-batch", TraderStopReasonManual))
	require.NoError(t, st.Trader().MarkStarted("user-1", "trader-batch"))
	assert.Equal(t, int64(2), runID(), "a restart opens a new batch")

	row, err := st.Trader().GetByID("trader-batch")
	require.NoError(t, err)
	assert.Equal(t, "strategy-batch", row.RunStrategyID, "the batch records the strategy it runs")
	assert.Equal(t, TraderDesiredRunning, row.DesiredState)
	assert.Equal(t, TraderRuntimeRunning, row.RuntimeStatus)
	assert.True(t, row.Running())
	assert.Empty(t, row.LastStopReason, "a new batch clears the previous stop lifecycle")
}

// AC-05: a restricted runtime status carries its reason code, and a failed or
// cleanly stopped one is distinguishable from it.
func TestMarkStoppedMapsReasonToRuntimeStatus(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "stop-reason.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Trader().Create(&Trader{
		ID: "trader-reason", UserID: "user-1", Name: "reason", AIModelID: "m", ExchangeID: "e",
	}))

	for _, tc := range []struct {
		reason string
		status string
	}{
		{TraderStopReasonManual, TraderRuntimeStopped},
		{TraderStopReasonAgent, TraderRuntimeStopped},
		{TraderStopReasonTokenGate + ": too large", TraderRuntimeRestricted},
		{TraderStopReasonModelCapabilityReduced, TraderRuntimeRestricted},
		{TraderStopReasonRuntimeError + ": boom", TraderRuntimeFailed},
		{TraderStopReasonModelMissing, TraderRuntimeFailed},
	} {
		require.NoError(t, st.Trader().MarkStarted("user-1", "trader-reason"))
		require.NoError(t, st.Trader().MarkStopped("user-1", "trader-reason", tc.reason))
		row, err := st.Trader().GetByID("trader-reason")
		require.NoError(t, err)
		assert.Equal(t, TraderDesiredStopped, row.DesiredState, tc.reason)
		assert.Equal(t, tc.status, row.RuntimeStatus, tc.reason)
		assert.Equal(t, tc.reason, row.Reason, tc.reason)
		assert.Equal(t, tc.reason, row.LastStopReason, tc.reason)
		assert.False(t, row.Running(), tc.reason)
	}
}

// AC-04/AC-05: recovering and restricted keep the desire, so a rebuild retries
// the first and shows the reason for the second.
func TestRuntimeStatusTransitionsKeepTheDesire(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "transitions.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Trader().Create(&Trader{
		ID: "trader-trans", UserID: "user-1", Name: "trans", AIModelID: "m", ExchangeID: "e",
	}))
	require.NoError(t, st.Trader().UpdateStatus("user-1", "trader-trans", true))

	require.NoError(t, st.Trader().MarkRecovering("user-1", "trader-trans"))
	row, err := st.Trader().GetByID("trader-trans")
	require.NoError(t, err)
	assert.Equal(t, TraderDesiredRunning, row.DesiredState)
	assert.Equal(t, TraderRuntimeRecovering, row.RuntimeStatus)

	require.NoError(t, st.Trader().MarkRestricted("user-1", "trader-trans", "multiple_desired_running"))
	row, err = st.Trader().GetByID("trader-trans")
	require.NoError(t, err)
	assert.Equal(t, TraderDesiredRunning, row.DesiredState)
	assert.Equal(t, TraderRuntimeRestricted, row.RuntimeStatus)
	assert.Equal(t, "multiple_desired_running", row.Reason)

	// A stopped trader has no run to restrict: the write must not touch it.
	require.NoError(t, st.Trader().MarkStopped("user-1", "trader-trans", TraderStopReasonManual))
	require.NoError(t, st.Trader().MarkRestricted("user-1", "trader-trans", "multiple_desired_running"))
	row, err = st.Trader().GetByID("trader-trans")
	require.NoError(t, err)
	assert.Equal(t, TraderDesiredStopped, row.DesiredState)
	assert.Equal(t, TraderRuntimeStopped, row.RuntimeStatus)
	assert.Equal(t, TraderStopReasonManual, row.Reason)
}

// AC-09: every state write is scoped to the owning user.
func TestRuntimeStateWritesAreUserScoped(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "scoped.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Trader().Create(&Trader{
		ID: "trader-owned", UserID: "user-1", Name: "owned", AIModelID: "m", ExchangeID: "e",
	}))

	require.NoError(t, st.Trader().MarkStarted("user-2", "trader-owned"))
	require.NoError(t, st.Trader().MarkRecovering("user-2", "trader-owned"))
	require.NoError(t, st.Trader().MarkRestricted("user-2", "trader-owned", "multiple_desired_running"))
	require.NoError(t, st.Trader().MarkStopped("user-2", "trader-owned", TraderStopReasonManual))
	require.NoError(t, st.Trader().UpdateStatus("user-2", "trader-owned", true))

	row, err := st.Trader().GetByID("trader-owned")
	require.NoError(t, err)
	assert.Equal(t, TraderDesiredStopped, row.DesiredState, "another user cannot start the trader")
	assert.Equal(t, TraderRuntimeStopped, row.RuntimeStatus)
	assert.Zero(t, row.RunID, "another user cannot open a run batch")
	assert.Empty(t, row.Reason)

	_, err = st.Trader().GetFullConfig("user-2", "trader-owned")
	assert.Error(t, err, "another user cannot read the configuration")
}

// AC-06: a decision and an order can reference the run batch that produced them.
func TestDecisionAndOrderRunIDReferenceTheBatch(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "batch-ref.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Trader().Create(&Trader{
		ID: "trader-ref", UserID: "user-1", Name: "ref", AIModelID: "m", ExchangeID: "e",
	}))
	require.NoError(t, st.Trader().MarkStarted("user-1", "trader-ref"))
	row, err := st.Trader().GetByID("trader-ref")
	require.NoError(t, err)

	require.NoError(t, st.Decision().LogDecision(&DecisionRecord{
		TraderID: "trader-ref", CycleNumber: 1, RunID: row.RunID,
	}))
	records, err := st.Decision().GetLatestRecords("trader-ref", 1)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, row.RunID, records[0].RunID)

	require.NoError(t, st.Order().CreateOrder(&TraderOrder{
		TraderID: "trader-ref", ExchangeID: "e", ExchangeOrderID: "order-ref",
		Symbol: "BTCUSDT", Side: "BUY", Type: "MARKET", Quantity: 1, RunID: row.RunID,
	}))
	order, err := st.Order().GetOrderByExchangeID("e", "order-ref")
	require.NoError(t, err)
	require.NotNil(t, order)
	assert.Equal(t, row.RunID, order.RunID)
}
