package trader

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/mcp"
	"nofx/store"
	"nofx/trader/types"
)

type stubRecoveryAdapter struct {
	mu          sync.Mutex
	positions   []map[string]interface{}
	protection  map[string]types.PositionProtection
	placeCalls  int
	closeCalls  int
	protReads   atomic.Int32
	onProtRead  func()
}

func (s *stubRecoveryAdapter) ClearPositionsCache() {}

func (s *stubRecoveryAdapter) GetPositions() ([]map[string]interface{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]interface{}, len(s.positions))
	copy(out, s.positions)
	return out, nil
}

func (s *stubRecoveryAdapter) PositionProtection(symbol, side string) (types.PositionProtection, error) {
	s.protReads.Add(1)
	if s.onProtRead != nil {
		s.onProtRead()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.protection[ownPositionKey(symbol, side)], nil
}

func (s *stubRecoveryAdapter) SetStopLoss(string, string, float64, float64) error {
	s.mu.Lock()
	s.placeCalls++
	s.mu.Unlock()
	return nil
}

func (s *stubRecoveryAdapter) CloseLong(string, float64) (map[string]interface{}, error) {
	s.mu.Lock()
	s.closeCalls++
	s.mu.Unlock()
	return map[string]interface{}{"orderId": "close-1"}, nil
}

func (s *stubRecoveryAdapter) CloseShort(string, float64) (map[string]interface{}, error) {
	s.mu.Lock()
	s.closeCalls++
	s.mu.Unlock()
	return map[string]interface{}{"orderId": "close-1"}, nil
}

func newTraderRecoveryTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "trader-recovery.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestReconcileProtectionReplacementsE18ThreeExitPoints(t *testing.T) {
	now := time.Now().UTC().UnixMilli()

	t.Run("before_cancel keeps live old stop without duplicates or close", func(t *testing.T) {
		st := newTraderRecoveryTestStore(t)
		require.NoError(t, st.GormDB().Create(&store.PositionLifecycle{
			ID: "lc-1", AccountKey: "acct-e18", Contract: "BTCUSDT", Side: "LONG",
			StartAt: now - 10000, Quantity: 1, EntryPrice: 50000,
		}).Error)
		_, err := st.ProtectionReplacement().CreateOrGetProtectionReplacement(&store.ProtectionReplacement{
			ID: "repl-1", IntentID: "int-1", AccountKey: "acct-e18", TraderID: "tr-1",
			LifecycleID: "lc-1", Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss",
			Stage: store.ProtectionStagePlanned, OldOrderIDsJSON: `["old-sl-1"]`,
			OldPrice: 49000, TargetPrice: 49500,
		})
		require.NoError(t, err)

		adapter := &stubRecoveryAdapter{
			positions: []map[string]interface{}{{"symbol": "BTCUSDT", "side": "long", "positionAmt": 1.0, "entryPrice": 50000.0}},
			protection: map[string]types.PositionProtection{
				ownPositionKey("BTCUSDT", "long"): {Status: types.ProtectionStatusSLOnly, StopLoss: 49000, StopLossOrderID: "old-sl-1"},
			},
		}
		var emergencyCalls int
		results, err := ReconcileProtectionReplacements(context.Background(), st, "acct-e18", adapter, adapter, func(context.Context, store.ProtectionReplacement, map[string]interface{}) error {
			emergencyCalls++
			return nil
		})
		require.NoError(t, err)
		require.Len(t, results, 1)
		assert.Equal(t, "confirmed", results[0].Action)
		assert.Equal(t, "recovery_old_active", results[0].Source)
		assert.Zero(t, emergencyCalls)
		assert.Zero(t, adapter.placeCalls)
		assert.Zero(t, adapter.closeCalls)

		row, err := st.ProtectionReplacement().Get("repl-1")
		require.NoError(t, err)
		assert.Equal(t, store.ProtectionStageConfirmed, row.Stage)
		assert.Equal(t, "old-sl-1", row.EffectiveOrderID)
	})

	t.Run("after_cancel_before_new invokes emergency handler only for missing original leg", func(t *testing.T) {
		st := newTraderRecoveryTestStore(t)
		require.NoError(t, st.GormDB().Create(&store.PositionLifecycle{
			ID: "lc-2", AccountKey: "acct-e18", Contract: "BTCUSDT", Side: "LONG",
			StartAt: now - 10000, Quantity: 1, EntryPrice: 50000,
		}).Error)
		_, err := st.ProtectionReplacement().CreateOrGetProtectionReplacement(&store.ProtectionReplacement{
			ID: "repl-2", IntentID: "int-2", AccountKey: "acct-e18", TraderID: "tr-1",
			LifecycleID: "lc-2", Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss",
			Stage: store.ProtectionStageOldCancelled, OldOrderIDsJSON: `["old-sl-2"]`,
			CancelledOrderIDsJSON: `["old-sl-2"]`, OldPrice: 49000, TargetPrice: 49500,
		})
		require.NoError(t, err)

		adapter := &stubRecoveryAdapter{
			positions: []map[string]interface{}{{"symbol": "BTCUSDT", "side": "long", "positionAmt": 1.0, "entryPrice": 50000.0}},
			protection: map[string]types.PositionProtection{
				ownPositionKey("BTCUSDT", "long"): {Status: types.ProtectionStatusMissing},
			},
		}
		var missingIDs []string
		results, err := ReconcileProtectionReplacements(context.Background(), st, "acct-e18", adapter, adapter, func(_ context.Context, repl store.ProtectionReplacement, _ map[string]interface{}) error {
			missingIDs = append(missingIDs, repl.ID)
			return nil
		})
		require.NoError(t, err)
		require.Len(t, results, 1)
		assert.Equal(t, "emergency_handled", results[0].Action)
		assert.Equal(t, []string{"repl-2"}, missingIDs)
	})

	t.Run("after_cancel_before_new does not blind close same-symbol new position", func(t *testing.T) {
		st := newTraderRecoveryTestStore(t)
		require.NoError(t, st.GormDB().Create(&store.PositionLifecycle{
			ID: "lc-old", AccountKey: "acct-e18", Contract: "BTCUSDT", Side: "LONG",
			StartAt: now - 20000, EndAt: now - 5000, Quantity: 1, EntryPrice: 50000,
		}).Error)
		_, err := st.ProtectionReplacement().CreateOrGetProtectionReplacement(&store.ProtectionReplacement{
			ID: "repl-mismatch", IntentID: "int-mismatch", AccountKey: "acct-e18", TraderID: "tr-1",
			LifecycleID: "lc-old", Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss",
			Stage: store.ProtectionStageOldCancelled, OldPrice: 49000, TargetPrice: 49500,
		})
		require.NoError(t, err)

		adapter := &stubRecoveryAdapter{
			positions: []map[string]interface{}{{"symbol": "BTCUSDT", "side": "long", "positionAmt": 1.0, "entryPrice": 52000.0}},
			protection: map[string]types.PositionProtection{
				ownPositionKey("BTCUSDT", "long"): {Status: types.ProtectionStatusMissing},
			},
		}
		var emergencyCalls int
		results, err := ReconcileProtectionReplacements(context.Background(), st, "acct-e18", adapter, adapter, func(context.Context, store.ProtectionReplacement, map[string]interface{}) error {
			emergencyCalls++
			return nil
		})
		require.NoError(t, err)
		require.Len(t, results, 1)
		assert.Equal(t, "position_mismatch", results[0].Action)
		assert.Zero(t, emergencyCalls, "new same-symbol position must never be blind closed")
		assert.Zero(t, adapter.closeCalls)

		row, err := st.ProtectionReplacement().Get("repl-mismatch")
		require.NoError(t, err)
		assert.Equal(t, store.ProtectionStageFailed, row.Stage)
		assert.Contains(t, row.FailureReason, "position_mismatch")
	})

	t.Run("after_new_active confirms live new stop without duplicates or close", func(t *testing.T) {
		st := newTraderRecoveryTestStore(t)
		require.NoError(t, st.GormDB().Create(&store.PositionLifecycle{
			ID: "lc-3", AccountKey: "acct-e18", Contract: "BTCUSDT", Side: "LONG",
			StartAt: now - 10000, Quantity: 1, EntryPrice: 50000,
		}).Error)
		_, err := st.ProtectionReplacement().CreateOrGetProtectionReplacement(&store.ProtectionReplacement{
			ID: "repl-3", IntentID: "int-3", AccountKey: "acct-e18", TraderID: "tr-1",
			LifecycleID: "lc-3", Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss",
			Stage: store.ProtectionStageNewPlaced, OldOrderIDsJSON: `["old-sl-3"]`,
			NewOrderID: "new-sl-3", OldPrice: 49000, TargetPrice: 49500,
		})
		require.NoError(t, err)

		adapter := &stubRecoveryAdapter{
			positions: []map[string]interface{}{{"symbol": "BTCUSDT", "side": "long", "positionAmt": 1.0, "entryPrice": 50000.0}},
			protection: map[string]types.PositionProtection{
				ownPositionKey("BTCUSDT", "long"): {Status: types.ProtectionStatusSLOnly, StopLoss: 49500, StopLossOrderID: "new-sl-3"},
			},
		}
		var emergencyCalls int
		results, err := ReconcileProtectionReplacements(context.Background(), st, "acct-e18", adapter, adapter, func(context.Context, store.ProtectionReplacement, map[string]interface{}) error {
			emergencyCalls++
			return nil
		})
		require.NoError(t, err)
		require.Len(t, results, 1)
		assert.Equal(t, "confirmed", results[0].Action)
		assert.Equal(t, "recovery_new_active", results[0].Source)
		assert.Zero(t, emergencyCalls)
		assert.Zero(t, adapter.placeCalls)
		assert.Zero(t, adapter.closeCalls)

		row, err := st.ProtectionReplacement().Get("repl-3")
		require.NoError(t, err)
		assert.Equal(t, store.ProtectionStageConfirmed, row.Stage)
		assert.Equal(t, "new-sl-3", row.EffectiveOrderID)
	})
}

func TestProtectionVerificationCompletesBeforeSlowHistoryPagination(t *testing.T) {
	protectionDone := make(chan struct{})
	releaseHistory := make(chan struct{})
	historyDone := make(chan struct{})

	err := RunRecoveryReconcileProtectionFirst(
		context.Background(),
		func(context.Context) error {
			close(protectionDone)
			return nil
		},
		func(context.Context) error {
			<-releaseHistory
			close(historyDone)
			return nil
		},
	)
	require.NoError(t, err)

	select {
	case <-protectionDone:
	default:
		t.Fatal("protection verification must complete before returning while history pagination is still blocked")
	}
	select {
	case <-historyDone:
		t.Fatal("history pagination should still be blocked until released")
	default:
	}

	close(releaseHistory)
	select {
	case <-historyDone:
	case <-time.After(2 * time.Second):
		t.Fatal("history pagination did not complete after release")
	}
}

func TestHarnessCredentialRevalidationRejectsDisabledOrRotatedModel(t *testing.T) {
	st := newTraderRecoveryTestStore(t)
	require.NoError(t, st.AIModel().Create("user-1", "m-auth", "Model Auth", "openai", true, "sk-initial", "https://example.invalid/v1"))
	model, err := st.AIModel().GetOwned("user-1", "m-auth")
	require.NoError(t, err)
	initialRev := ModelRevisionOf(model)

	client := mcp.NewClient()
	client.SetAPIKey("sk-initial", "https://example.invalid/v1", "gpt-test")
	at := &AutoTrader{
		id:            "tr-auth",
		userID:        "user-1",
		store:         st,
		config:        AutoTraderConfig{AIModelID: "m-auth", ModelRevision: initialRev},
		mcpClient:     client,
		modelRevision: initialRev,
	}

	at.SetRunBatch(1)
	registerHarnessBinding("task-auth", &harnessTaskBinding{trader: at, modelRevision: initialRev})
	t.Cleanup(func() { removeHarnessBinding("task-auth") })
	at.isRunning = true

	// Enabled model with matching revision succeeds.
	cred, err := IssueHarnessCredential(context.Background(), harness.CredentialRequest{TaskID: "task-auth", Attempt: 1})
	require.NoError(t, err)
	assert.Equal(t, "sk-initial", cred.APIKey)

	// Rotate API key -> revision changes -> old task must not reuse cached key or downgrade.
	rotatedTime := time.Now().UTC().Add(2 * time.Second)
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "m-auth").
		Updates(map[string]any{"api_key": "sk-rotated", "updated_at": rotatedTime}).Error)
	_, err = IssueHarnessCredential(context.Background(), harness.CredentialRequest{TaskID: "task-auth", Attempt: 1})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "authorization")

	// Disable model -> must also refuse.
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "m-auth").
		Update("enabled", false).Error)
	_, err = IssueHarnessCredential(context.Background(), harness.CredentialRequest{TaskID: "task-auth", Attempt: 1})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "authorization")

	// Grid role enforces the exact same model re-verification on credential issue.
	gridStub := newGridExecutionStub(t)
	gridAT, _ := newGridExecutionTestTrader(t, gridStub)
	require.NoError(t, gridAT.store.AIModel().Create(gridAT.userID, "m-grid-auth", "Grid Auth", "openai", true, "sk-grid-init", "https://example.invalid/v1"))
	gridModel, err := gridAT.store.AIModel().GetOwned(gridAT.userID, "m-grid-auth")
	require.NoError(t, err)
	gridRev := ModelRevisionOf(gridModel)
	gridAT.config.AIModelID = "m-grid-auth"
	gridAT.modelRevision = gridRev
	gridTaskID := harness.GridTaskID(gridAT.id, gridAT.RunBatchID(), 1)
	registerGridHarnessBinding(gridTaskID, &gridHarnessBinding{
		at: gridAT, objectDigest: mustGridObjectDigest(t, gridAT), objectRunID: gridAT.RunBatchID(),
		deadline: time.Now().Add(time.Minute), budget: harness.RoleGridBudget(), modelRevision: gridRev,
	})
	t.Cleanup(func() { removeGridHarnessBinding(gridTaskID) })
	gridCred, err := IssueGridHarnessCredential(context.Background(), harness.CredentialRequest{TaskID: gridTaskID, Attempt: 1})
	require.NoError(t, err)
	assert.Equal(t, "sk-grid-init", gridCred.APIKey)
	require.NoError(t, gridAT.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "m-grid-auth").
		Updates(map[string]any{"api_key": "sk-grid-rotated", "updated_at": time.Now().UTC().Add(2 * time.Second)}).Error)
	_, err = IssueGridHarnessCredential(context.Background(), harness.CredentialRequest{TaskID: gridTaskID, Attempt: 1})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "authorization")
}

func TestSyncOrdersLateReceiptAndLateFeeOriginalTimestamp(t *testing.T) {
	st := newTraderRecoveryTestStore(t)
	now := time.Now().UTC().UnixMilli()
	intent, _, err := st.ExecutionIntent().Prepare(&store.ExecutionIntent{
		ID: "int-late", AccountKey: "acct-late", ActionID: "act-late",
		RequestDigest: "digest-late", Symbol: "BTCUSDT", Side: "LONG", Action: "open_long",
		RequestedQuantity: 0.5, RiskBounded: true, Stage: store.IntentStageUnknown,
		CreatedAt: now - 60_000,
	})
	require.NoError(t, err)

	// First backfill records the fill once.
	applied, err := st.ExecutionIntent().ReconcileFillAccumulate(intent.ID, "ord-late-1", "trade-late-1", 0.5, 60000, 0.25, "USDT", false)
	require.NoError(t, err)
	assert.True(t, applied)

	// Second backfill of the same trade id is a no-op (no duplicate fill/order).
	appliedAgain, err := st.ExecutionIntent().ReconcileFillAccumulate(intent.ID, "ord-late-1", "trade-late-1", 0.5, 60000, 0.25, "USDT", false)
	require.NoError(t, err)
	assert.False(t, appliedAgain)

	fills, err := st.ExecutionIntent().ListIntentFills(intent.ID)
	require.NoError(t, err)
	require.Len(t, fills, 1)
	updated, err := st.ExecutionIntent().Get(intent.ID)
	require.NoError(t, err)
	assert.Equal(t, store.IntentStageConfirmed, updated.Stage)
	assert.InDelta(t, 0.5, updated.FilledQuantity, 1e-9)
	assert.InDelta(t, 0.25, updated.Fee, 1e-9)

	// Late funding fee posted at its original event timestamp.
	originalTimeMs := now - 2*3600*1000
	page := store.FundingPage{
		ExchangeID: "ex-late", AccountKey: "acct-late", Currency: "USDT", Stream: store.FundingSyncStreamDefault,
		Limit: 100, Complete: true,
		Entries: []store.RawFundingEntry{{
			ExchangeID: "ex-late", AccountKey: "acct-late", Currency: "USDT",
			FlowID: "fund-late-1", Contract: "BTCUSDT", RawAmount: "-1.75", Amount: -1.75, Sign: -1,
			TimeNs: originalTimeMs * 1_000_000,
		}},
		Cursor: store.FundingSyncCursor{
			ExchangeID: "ex-late", AccountKey: "acct-late", Currency: "USDT",
			Stream: store.FundingSyncStreamDefault, CursorTimeMs: originalTimeMs - 1000, UpperBoundMs: now,
		},
	}
	_, err = st.EvidenceLedger().ApplyFundingPage(page)
	require.NoError(t, err)
	var stored store.FundingEntry
	require.NoError(t, st.GormDB().Where("flow_id = ?", "fund-late-1").First(&stored).Error)
	assert.Equal(t, originalTimeMs, stored.TimeMs, "late fee must preserve original event timestamp")
	assert.InDelta(t, -1.75, stored.Amount, 1e-9)
}

func TestNoCatchUpCyclesOnRecovery(t *testing.T) {
	// With 10 missed intervals since the last decision, recovery computes
	// zero catch-up cycles and runs at most the single current cycle.
	lastDecision := time.Now().UTC().Add(-30 * time.Minute)
	assert.Equal(t, 0, RecoveryCatchUpCycles(lastDecision, time.Now().UTC(), 3*time.Minute))
}
