package gate

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader/types"
)

// AC-11: the cancel-old -> place-new replacement persists its original order,
// target, cancelled order, new order, effective order and confirmation source.
// A second connection reads the same rows back.
func TestProtectionReplacementPersistsStages(t *testing.T) {
	mock, gt := protectionMock(t)
	mock.mu.Lock()
	mock.amendIneffective = true
	mock.mu.Unlock()

	dbPath := filepath.Join(t.TempDir(), "replacement.db")
	st, err := store.New(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	gt.SetProtectionStageRecorder(st.ProtectionReplacement())

	result, err := gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionStopLoss,
		Price: 0.55, Principal: 100, MaxLossPercent: 2,
		ReplacementID: "pr-1", IntentID: "intent-1", AccountKey: "acct-1", TraderID: "trader-1",
		LifecycleID: "lc-1", LifecycleRevision: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, "applied", result.Status)
	assert.Contains(t, result.ReplacedOrderIDs, "551")

	second, err := store.New(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })
	repl, err := second.ProtectionReplacement().Get("pr-1")
	require.NoError(t, err)
	require.NotNil(t, repl)
	assert.Equal(t, store.ProtectionStageConfirmed, repl.Stage)
	assert.Equal(t, "intent-1", repl.IntentID)
	assert.Equal(t, "acct-1", repl.AccountKey)
	assert.Equal(t, "lc-1", repl.LifecycleID)
	assert.Equal(t, int64(2), repl.LifecycleRevision)
	assert.Contains(t, repl.OldOrderIDsJSON, "551")
	assert.Contains(t, repl.CancelledOrderIDsJSON, "551")
	assert.NotEmpty(t, repl.NewOrderID)
	assert.Equal(t, repl.NewOrderID, repl.EffectiveOrderID)
	assert.Equal(t, "trigger_list+position", repl.ConfirmSource)
	assert.InDelta(t, 0.55, repl.TargetPrice, 1e-9)

	unfinished, err := second.ProtectionReplacement().ListUnfinishedProtectionReplacements("acct-1")
	require.NoError(t, err)
	assert.Empty(t, unfinished)
}

// A replacement that fails after the old order is cancelled records failed and
// leaves the unfinished row for recovery to read back.
func TestProtectionReplacementRecordsFailure(t *testing.T) {
	mock, gt := protectionMock(t)
	mock.mu.Lock()
	mock.amendIneffective = true
	mock.priceOrderFailAtPrice = "0.55"
	mock.mu.Unlock()

	dbPath := filepath.Join(t.TempDir(), "replacement-failed.db")
	st, err := store.New(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	gt.SetProtectionStageRecorder(st.ProtectionReplacement())

	_, err = gt.UpdateProtection(types.ProtectionUpdateRequest{
		Symbol: "DOGE_USDT", Side: "long", Kind: types.ProtectionStopLoss,
		Price: 0.55, Principal: 100, MaxLossPercent: 2,
		ReplacementID: "pr-fail", IntentID: "intent-fail", AccountKey: "acct-1",
	})
	require.Error(t, err)
	repl, err := st.ProtectionReplacement().Get("pr-fail")
	require.NoError(t, err)
	require.NotNil(t, repl)
	assert.Equal(t, store.ProtectionStageFailed, repl.Stage)
	assert.NotEmpty(t, repl.FailureReason)
}
