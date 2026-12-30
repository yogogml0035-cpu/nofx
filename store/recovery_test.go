package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newRecoveryTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := New(filepath.Join(t.TempDir(), "recovery.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestRecoveryPhaseSequenceEnforcesOrder(t *testing.T) {
	st := newRecoveryTestStore(t)
	rs := st.Recovery()

	// Starting at any phase after lock_epoch must fail.
	_, err := rs.AdvancePhase("tr-1", "user-1", "acct-1", 1, RecoveryPhaseIdentityVerified, RecoveryStatePatch{})
	require.ErrorIs(t, err, ErrRecoveryOrderViolation)

	// Walk the exact fixed order 1 -> 2 -> 3 -> 4 -> 5 -> 6.
	order := []string{
		RecoveryPhaseLockEpoch,
		RecoveryPhaseIdentityVerified,
		RecoveryPhaseIntentAndVersionLoaded,
		RecoveryPhaseReconciled,
		RecoveryPhaseProtectionRestored,
		RecoveryPhaseReady,
	}
	for idx, phase := range order {
		row, advErr := rs.AdvancePhase("tr-1", "user-1", "acct-1", 2, phase, RecoveryStatePatch{
			DesiredState:       TraderDesiredRunning,
			RuntimeStatus:      TraderRuntimeRecovering,
			RunStrategyID:      "strat-1",
			RunStrategyVersion: 3,
		})
		require.NoError(t, advErr, "step %d (%s)", idx+1, phase)
		assert.Equal(t, phase, row.Phase)
		assert.Equal(t, idx+1, row.PhaseOrder)
		assert.Equal(t, int64(2), row.Epoch)
	}

	// Going backwards after ready must fail.
	_, err = rs.AdvancePhase("tr-1", "user-1", "acct-1", 2, RecoveryPhaseReconciled, RecoveryStatePatch{})
	require.ErrorIs(t, err, ErrRecoveryOrderViolation)

	// A brand-new recovery epoch restarts cleanly at lock_epoch.
	row, err := rs.AdvancePhase("tr-1", "user-1", "acct-1", 3, RecoveryPhaseLockEpoch, RecoveryStatePatch{
		DesiredState:  TraderDesiredRunning,
		RuntimeStatus: TraderRuntimeRecovering,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(3), row.Epoch)
	assert.Equal(t, RecoveryPhaseLockEpoch, row.Phase)
	assert.Equal(t, 1, row.PhaseOrder)

	// Skipping from lock_epoch directly to reconciled must fail.
	_, err = rs.AdvancePhase("tr-1", "user-1", "acct-1", 3, RecoveryPhaseReconciled, RecoveryStatePatch{})
	require.ErrorIs(t, err, ErrRecoveryOrderViolation)
}

func TestRecoveryConflictPersistenceAndIdempotentResolve(t *testing.T) {
	st := newRecoveryTestStore(t)
	rs := st.Recovery()

	conflict, err := rs.UpsertOpenConflict(&RecoveryConflict{
		AccountKey:             "acct-1",
		UserID:                 "user-1",
		ConflictKind:           RecoveryConflictMultipleDesiredRunning,
		Reason:                 "two traders marked running",
		Impact:                 "acct-1:new_risk",
		AutonomousWritesPaused: true,
		CandidateTraderIDs:     []string{"tr-a", "tr-b"},
	})
	require.NoError(t, err)
	assert.Equal(t, RecoveryConflictOpen, conflict.Status)
	assert.True(t, conflict.AutonomousWritesPaused)

	// Re-upserting an open conflict for the same account+kind updates instead of duplicating.
	again, err := rs.UpsertOpenConflict(&RecoveryConflict{
		AccountKey:             "acct-1",
		UserID:                 "user-1",
		ConflictKind:           RecoveryConflictMultipleDesiredRunning,
		Reason:                 "two traders still marked running",
		Impact:                 "acct-1:new_risk",
		AutonomousWritesPaused: true,
		CandidateTraderIDs:     []string{"tr-a", "tr-b"},
	})
	require.NoError(t, err)
	assert.Equal(t, conflict.ID, again.ID)

	openA, err := rs.ListOpenConflictsByUser("user-1")
	require.NoError(t, err)
	require.Len(t, openA, 1)
	assert.Equal(t, []string{"tr-a", "tr-b"}, openA[0].CandidateTraderIDs)

	openB, err := rs.ListOpenConflictsByUser("user-2")
	require.NoError(t, err)
	assert.Empty(t, openB, "conflicts are isolated per user")

	// Resolve with request_id is idempotent and clears the open conflict.
	resolved, err := rs.ResolveConflict("acct-1", "user-1", "req-1", "tr-a", []string{"tr-b"})
	require.NoError(t, err)
	assert.Equal(t, RecoveryConflictResolved, resolved.Status)
	assert.Equal(t, "tr-a", resolved.KeptTraderID)
	assert.Equal(t, []string{"tr-b"}, resolved.StoppedTraderIDs)

	openAfter, err := rs.ListOpenConflictsByUser("user-1")
	require.NoError(t, err)
	assert.Empty(t, openAfter)

	replayed, err := rs.GetConflictByRequestID("user-1", "req-1")
	require.NoError(t, err)
	require.NotNil(t, replayed)
	assert.Equal(t, resolved.ID, replayed.ID)
}

func TestRecoveryStateMigrationBackfillsAndIsIdempotent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "migrate.db")
	st, err := New(dbPath)
	require.NoError(t, err)

	require.NoError(t, st.GormDB().Create(&Exchange{
		ID: "ex-1", UserID: "user-1", ExchangeType: "gate", AccountName: "acct",
		AccountKey: "acct-mig", Enabled: true, APIKey: "k", SecretKey: "s",
	}).Error)
	require.NoError(t, st.Trader().Create(&Trader{
		ID: "tr-m1", UserID: "user-1", Name: "M1", AIModelID: "m1", ExchangeID: "ex-1",
		StrategyID: "s1", DesiredState: TraderDesiredRunning, RuntimeStatus: TraderRuntimeRestricted,
		Reason: "multiple_desired_running", RunStrategyVersion: 0,
	}))
	require.NoError(t, st.Trader().Create(&Trader{
		ID: "tr-m2", UserID: "user-1", Name: "M2", AIModelID: "m1", ExchangeID: "ex-1",
		StrategyID: "s1", DesiredState: TraderDesiredRunning, RuntimeStatus: TraderRuntimeRecovering,
		RunStrategyVersion: 1,
	}))

	// Delete the marker so we can prove the migration backfills rows_affected accurately.
	require.NoError(t, st.GormDB().Exec(`DELETE FROM schema_migrations WHERE id = ?`, recoveryStateMigrationID).Error)
	require.NoError(t, st.GormDB().Exec(`DELETE FROM recovery_states`).Error)
	require.NoError(t, st.GormDB().Exec(`DELETE FROM recovery_conflicts`).Error)

	require.NoError(t, st.RunMigrations())

	var rowsAffected int64
	require.NoError(t, st.GormDB().Raw(`SELECT rows_affected FROM schema_migrations WHERE id = ?`, recoveryStateMigrationID).Scan(&rowsAffected).Error)
	assert.Equal(t, int64(4), rowsAffected, "2 recovery states + 1 version_unverified conflict + 1 multiple_desired_running conflict")

	states, err := st.Recovery().ListStatesByUser("user-1")
	require.NoError(t, err)
	assert.Len(t, states, 2)

	conflicts, err := st.Recovery().ListOpenConflictsByUser("user-1")
	require.NoError(t, err)
	assert.Len(t, conflicts, 2)

	// Re-running is a no-op.
	require.NoError(t, st.RunMigrations())
	statesAgain, err := st.Recovery().ListStatesByUser("user-1")
	require.NoError(t, err)
	assert.Len(t, statesAgain, 2)
	_ = st.Close()
}

func TestRecoveryStateMigrationCreatesMissingTablesAndBackfills(t *testing.T) {
	gdb, err := InitGorm(filepath.Join(t.TempDir(), "legacy-no-recovery-tables.db"))
	require.NoError(t, err)
	st, err := NewFromGorm(gdb)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.Exchange().initTables())
	require.NoError(t, st.Trader().initTables())
	require.NoError(t, st.Strategy().initTables())
	require.NoError(t, st.GormDB().Create(&Exchange{
		ID: "ex-leg", UserID: "user-leg", ExchangeType: "gate", AccountName: "leg",
		AccountKey: "acct-leg", Enabled: true, APIKey: "k", SecretKey: "s",
	}).Error)
	require.NoError(t, st.Trader().Create(&Trader{
		ID: "tr-leg", UserID: "user-leg", Name: "Leg", AIModelID: "m1", ExchangeID: "ex-leg",
		StrategyID: "s1", DesiredState: TraderDesiredRunning, RuntimeStatus: TraderRuntimeRecovering,
		RunStrategyVersion: 0,
	}))
	require.False(t, st.GormDB().Migrator().HasTable(&RecoveryState{}))
	require.False(t, st.GormDB().Migrator().HasTable(&RecoveryConflict{}))

	require.NoError(t, st.RunMigrations())
	assert.True(t, st.GormDB().Migrator().HasTable(&RecoveryState{}))
	assert.True(t, st.GormDB().Migrator().HasTable(&RecoveryConflict{}))

	states, err := st.Recovery().ListStatesByUser("user-leg")
	require.NoError(t, err)
	require.Len(t, states, 1)
	conflicts, err := st.Recovery().ListOpenConflictsByUser("user-leg")
	require.NoError(t, err)
	require.Len(t, conflicts, 1)
	assert.Equal(t, RecoveryConflictVersionUnverified, conflicts[0].ConflictKind)
}

func TestRecoveryStateMigrationMergesMultipleLegacyFlagConflictsAndEmptyAccountKey(t *testing.T) {
	st := newRecoveryTestStore(t)

	require.NoError(t, st.GormDB().Create(&Exchange{
		ID: "ex-shared", UserID: "user-cf", ExchangeType: "gate", AccountName: "shared",
		AccountKey: "acct-shared", Enabled: true, APIKey: "k", SecretKey: "s",
	}).Error)
	require.NoError(t, st.GormDB().Create(&Exchange{
		ID: "ex-empty", UserID: "user-cf", ExchangeType: "gate", AccountName: "empty",
		AccountKey: "", Enabled: true, APIKey: "k", SecretKey: "s",
	}).Error)
	for _, tr := range []*Trader{
		{
			ID: "tr-c1", UserID: "user-cf", Name: "C1", AIModelID: "m1", ExchangeID: "ex-shared",
			StrategyID: "s1", DesiredState: TraderDesiredStopped, RuntimeStatus: TraderRuntimeRestricted,
			Reason: RecoveryConflictLegacyFlag,
		},
		{
			ID: "tr-c2", UserID: "user-cf", Name: "C2", AIModelID: "m1", ExchangeID: "ex-shared",
			StrategyID: "s1", DesiredState: TraderDesiredStopped, RuntimeStatus: TraderRuntimeRestricted,
			Reason: RecoveryConflictLegacyFlag,
		},
		{
			ID: "tr-c3", UserID: "user-cf", Name: "C3", AIModelID: "m1", ExchangeID: "ex-empty",
			StrategyID: "s1", DesiredState: TraderDesiredStopped, RuntimeStatus: TraderRuntimeRestricted,
			Reason: RecoveryConflictLegacyFlag,
		},
		{
			ID: "tr-c4", UserID: "user-cf", Name: "C4", AIModelID: "m1", ExchangeID: "ex-empty",
			StrategyID: "s1", DesiredState: TraderDesiredRunning, RuntimeStatus: TraderRuntimeRecovering,
			RunStrategyVersion: 0,
		},
	} {
		require.NoError(t, st.Trader().Create(tr))
	}

	require.NoError(t, st.GormDB().Exec(`DELETE FROM schema_migrations WHERE id = ?`, recoveryStateMigrationID).Error)
	require.NoError(t, st.GormDB().Exec(`DELETE FROM recovery_states`).Error)
	require.NoError(t, st.GormDB().Exec(`DELETE FROM recovery_conflicts`).Error)

	require.NoError(t, st.RunMigrations())

	conflicts, err := st.Recovery().ListOpenConflictsByUser("user-cf")
	require.NoError(t, err)
	byKey := map[string]RecoveryConflict{}
	for _, c := range conflicts {
		byKey[c.AccountKey+"|"+c.ConflictKind] = c
	}
	shared, ok := byKey["acct-shared|"+RecoveryConflictLegacyFlag]
	require.True(t, ok, "shared legacy_flag_conflict must exist")
	assert.Equal(t, []string{"tr-c1", "tr-c2"}, shared.CandidateTraderIDs)

	emptyLegacy, ok := byKey["trader:tr-c3|"+RecoveryConflictLegacyFlag]
	require.True(t, ok, "empty account_key legacy_flag_conflict must not be dropped")
	assert.Equal(t, []string{"tr-c3"}, emptyLegacy.CandidateTraderIDs)

	emptyVersion, ok := byKey["trader:tr-c4|"+RecoveryConflictVersionUnverified]
	require.True(t, ok, "empty account_key version_unverified must not be dropped")
	assert.Equal(t, []string{"tr-c4"}, emptyVersion.CandidateTraderIDs)

	// Rerunning migration is idempotent and keeps merged candidates intact.
	require.NoError(t, st.GormDB().Exec(`DELETE FROM schema_migrations WHERE id = ?`, recoveryStateMigrationID).Error)
	require.NoError(t, st.RunMigrations())
	conflictsAfter, err := st.Recovery().ListOpenConflictsByUser("user-cf")
	require.NoError(t, err)
	assert.Len(t, conflictsAfter, len(conflicts))
}

func TestUpsertOpenConflictScopedByUserID(t *testing.T) {
	st := newRecoveryTestStore(t)
	first, err := st.Recovery().UpsertOpenConflict(&RecoveryConflict{
		AccountKey: "shared-acct", UserID: "user-a",
		ConflictKind: RecoveryConflictMultipleDesiredRunning,
		Reason: "reason-a", CandidateTraderIDs: []string{"tr-a1", "tr-a2"},
	})
	require.NoError(t, err)
	second, err := st.Recovery().UpsertOpenConflict(&RecoveryConflict{
		AccountKey: "shared-acct", UserID: "user-b",
		ConflictKind: RecoveryConflictMultipleDesiredRunning,
		Reason: "reason-b", CandidateTraderIDs: []string{"tr-b1", "tr-b2"},
	})
	require.NoError(t, err)
	assert.NotEqual(t, first.ID, second.ID, "different users must not share/overwrite one conflict row")

	listA, err := st.Recovery().ListOpenConflictsByUser("user-a")
	require.NoError(t, err)
	require.Len(t, listA, 1)
	assert.Equal(t, "reason-a", listA[0].Reason)
	assert.Equal(t, []string{"tr-a1", "tr-a2"}, listA[0].CandidateTraderIDs)

	listB, err := st.Recovery().ListOpenConflictsByUser("user-b")
	require.NoError(t, err)
	require.Len(t, listB, 1)
	assert.Equal(t, "reason-b", listB[0].Reason)
	assert.Equal(t, []string{"tr-b1", "tr-b2"}, listB[0].CandidateTraderIDs)

	// Migration helper ensureOpenConflictTx must also scope by user_id.
	created, err := ensureOpenConflictTx(st.GormDB(), "shared-acct", "user-c", RecoveryConflictLegacyFlag, "reason-c", "impact-c", []string{"tr-c1"}, time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	assert.True(t, created)
	created, err = ensureOpenConflictTx(st.GormDB(), "shared-acct", "user-d", RecoveryConflictLegacyFlag, "reason-d", "impact-d", []string{"tr-d1"}, time.Now().UTC().UnixMilli())
	require.NoError(t, err)
	assert.True(t, created)
	listC, err := st.Recovery().ListOpenConflictsByUser("user-c")
	require.NoError(t, err)
	require.Len(t, listC, 1)
	assert.Equal(t, []string{"tr-c1"}, listC[0].CandidateTraderIDs)
	listD, err := st.Recovery().ListOpenConflictsByUser("user-d")
	require.NoError(t, err)
	require.Len(t, listD, 1)
	assert.Equal(t, []string{"tr-d1"}, listD[0].CandidateTraderIDs)
}
