package manager

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader"
)

func TestBuildWorkspaceRecoverySurfacesPostCancelFailedReplacement(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-n1-rec", 58000981, "gate")
	key := env.key("58000981")
	require.NoError(t, env.st.Exchange().SetAccountKey(authorityUser, ex.ID, key, time.Now()))
	env.addTrader("trader-n1-rec", ex.ID, false)

	_, err := env.st.ProtectionReplacement().CreateOrGetProtectionReplacement(&store.ProtectionReplacement{
		ID: "pr-n1-post", IntentID: "int-n1-post", AccountKey: key, TraderID: "trader-n1-rec",
		Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss", Stage: store.ProtectionStageFailed,
		CancelledOrderIDsJSON: `["old-sl-n1"]`,
		FailureReason:         "restore stop loss protection failed (position is not protected)",
	})
	require.NoError(t, err)

	tm := newStoppedOnCleanupManager(t)
	resp, err := BuildWorkspaceRecovery(env.st, tm, authorityUser)
	require.NoError(t, err)
	assert.Equal(t, "failed", resp.Status, "post-old_cancelled failed replacement must surface as failed")
	assert.Equal(t, 1, resp.FailedCount)
	require.NotEmpty(t, resp.Reasons)
	assert.Contains(t, resp.Reasons[0], "pr-n1-post")

	row, err := env.st.Trader().GetByID("trader-n1-rec")
	require.NoError(t, err)
	tm.ensureStoppedKeeperIfNeeded(env.st, row)
	rs, err := env.st.Recovery().GetState("trader-n1-rec")
	require.NoError(t, err)
	require.NotNil(t, rs, "post-old_cancelled failed replacement must trigger stopped protection keeper")
	assert.Equal(t, store.RecoveryPhaseStoppedOnly, rs.Phase)
}

func TestStartStopKeeperForRefusesWhenAnotherTraderHoldsAccount(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-n7", 58000983, "gate")
	key := env.key("58000983")
	require.NoError(t, env.st.Exchange().SetAccountKey(authorityUser, ex.ID, key, time.Now()))
	env.addTrader("trader-n7-holder", ex.ID, true)
	env.addTrader("trader-n7-stopped", ex.ID, false)

	tm := newStoppedOnCleanupManager(t)
	tm.SetAdapterFactory(func(*store.Exchange, string) (trader.Trader, error) {
		return &gridStopCancelStub{}, nil
	})
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	waitAuthorityRunning(t, tm, "trader-n7-holder")

	stoppedAt, err := tm.GetTrader("trader-n7-stopped")
	require.NoError(t, err)
	tm.StartStopKeeperFor(stoppedAt, env.st, authorityUser, "trader-n7-stopped")

	tm.mu.RLock()
	_, keeperStarted := tm.keepers["trader-n7-stopped"]
	tm.mu.RUnlock()
	assert.False(t, keeperStarted, "must refuse to start a stop keeper while another trader holds the accountKey")

	tm.StopAll()
	require.Eventually(t, func() bool {
		grant, err := env.st.AccountExecution().Get(key)
		return err == nil && grant != nil && grant.Status == store.AccountExecutionRevoked
	}, 5*time.Second, 10*time.Millisecond, "wait for run-exited revoke before closing store")
}

func TestLoadWorkspaceReadModelSkipsEmptyTraderID(t *testing.T) {
	st := newWorkspaceSummaryTestStore(t)
	createWorkspaceExchange(t, st, "ex-w4", "Gate W4", "Main")
	require.NoError(t, st.Exchange().SetAccountKey("user-a", "ex-w4", "acct-w4", time.Now()))
	createWorkspaceTrader(t, st, "trader-w4", "ex-w4", 1000, time.Now().Add(-time.Hour))

	// Insert a boundary-only trader snapshot with empty TraderID directly into storage.
	err := st.GormDB().Table("trader_contribution_snapshots").Create(map[string]any{
		"account_key":    "acct-w4",
		"segment_key":    "boundary-only-w4",
		"segment_kind":   store.ContributionSegmentTrader,
		"segment_source": store.ContributionSourceManagementPeriod,
		"trader_id":      "",
		"from_ms":        1000,
		"to_ms":          2000,
		"scope_from_ms":  1000,
		"scope_to_ms":    2000,
		"revision":       1,
		"state":          store.ContributionStateUnknown,
		"amount_known":   false,
		"complete":       false,
	}).Error
	require.NoError(t, err)

	model, err := loadWorkspaceReadModel(st, "user-a", WorkspaceWindow{FromMs: 1000, ToMs: 2000})
	require.NoError(t, err)
	assert.False(t, model.accountTraderIDs["acct-w4"][""], "empty TraderID must never enter model.accountTraderIDs")
}
