package manager

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/accountlock"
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

	tm := NewTraderManager()
	t.Cleanup(tm.StopAll)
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

func TestAccountHoldReadOwnerFailsClosedAndRestoresPriorOwner(t *testing.T) {
	t.Run("StartHandover fails closed on corrupt owner file", func(t *testing.T) {
		env := newAuthorityEnv(t)
		volDir := t.TempDir()
		require.NoError(t, accountlock.InitVolume(volDir, "vol-n6", "main"))
		t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
		t.Setenv("NOFX_DEPLOYMENT_ID", "main")
		ex := env.addExchange("key-n6-ho", 58000982, "gate")
		key := env.key("58000982")
		env.addTrader("trader-n6-ho", ex.ID, false)

		tm := NewTraderManager()
		t.Cleanup(tm.StopAll)
		require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
		atNew, err := tm.PrepareAdoptedTrader(env.st, authorityUser, "trader-n6-ho")
		require.NoError(t, err)
		require.NotNil(t, atNew)
		cfgNew, err := env.st.Trader().GetByID("trader-n6-ho")
		require.NoError(t, err)

		// Corrupt owner JSON so readOwner returns a non-ErrNotExist error.
		ownerPath := filepath.Join(volDir, accountlock.OwnersDir, key+".json")
		require.NoError(t, os.MkdirAll(filepath.Dir(ownerPath), 0o755))
		require.NoError(t, os.WriteFile(ownerPath, []byte("{corrupt"), 0o644))

		// Verify readOwner directly returns error when corrupt, andStartHandover fails closed.
		hold := &accountHold{key: key, domain: &accountlock.Domain{Dir: volDir, DeploymentID: "main"}}
		_, existed, rErr := hold.readOwner()
		require.Error(t, rErr)
		assert.False(t, existed)

		_, err = tm.StartHandover(context.Background(), env.st, cfgNew, atNew, func(tx *gorm.DB, _ string, _ int) error {
			return store.NewTraderStore(tx).MarkStartedAdopted(authorityUser, cfgNew.ID, atNew.AdoptedStrategy())
		})
		require.Error(t, err)
		raw, err := os.ReadFile(ownerPath)
		require.NoError(t, err)
		assert.Equal(t, "{corrupt", string(raw), "corrupt owner file must not be overwritten or deleted")
	})

	t.Run("restoreOwner preserves prior owner and removes only newly created file", func(t *testing.T) {
		volDir := t.TempDir()
		require.NoError(t, accountlock.InitVolume(volDir, "vol-n6-b", "main"))
		dom := &accountlock.Domain{Dir: volDir, DeploymentID: "main"}
		hold := &accountHold{key: "acct-n6", domain: dom}

		prev, existed, err := hold.readOwner()
		require.NoError(t, err)
		assert.Nil(t, prev)
		assert.False(t, existed)

		// When file did not exist beforehand, restoreOwner(nil, false) removes the created file.
		require.NoError(t, dom.RecordOwner(accountlock.Owner{
			AccountKey: "acct-n6", DeploymentID: "main", HolderUserID: "u1", HolderTraderID: "t1",
			Epoch: 1, State: accountlock.OwnerAssigned, GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))
		hold.restoreOwner(prev, existed)
		_, statErr := os.Stat(filepath.Join(volDir, accountlock.OwnersDir, "acct-n6.json"))
		assert.True(t, errors.Is(statErr, os.ErrNotExist), "newly created owner file must be removed on rollback")

		// When file existed beforehand, restoreOwner(prev, true) restores it instead of removing it.
		orig := accountlock.Owner{
			AccountKey: "acct-n6", DeploymentID: "main", HolderUserID: "u0", HolderTraderID: "t0",
			Epoch: 7, State: accountlock.OwnerAssigned, GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}
		require.NoError(t, dom.RecordOwner(orig))
		prev, existed, err = hold.readOwner()
		require.NoError(t, err)
		require.True(t, existed)
		require.NotNil(t, prev)

		require.NoError(t, dom.RecordOwner(accountlock.Owner{
			AccountKey: "acct-n6", DeploymentID: "main", HolderUserID: "u1", HolderTraderID: "t1",
			Epoch: 8, State: accountlock.OwnerAssigned, GrantedAt: time.Now().UTC().Format(time.RFC3339),
		}))
		hold.restoreOwner(prev, existed)
		got, err := dom.Owner("acct-n6")
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "t0", got.HolderTraderID)
		assert.Equal(t, int64(7), got.Epoch)
	})
}

func TestStartStopKeeperForRefusesWhenAnotherTraderHoldsAccount(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-n7", 58000983, "gate")
	key := env.key("58000983")
	require.NoError(t, env.st.Exchange().SetAccountKey(authorityUser, ex.ID, key, time.Now()))
	env.addTrader("trader-n7-holder", ex.ID, true)
	env.addTrader("trader-n7-stopped", ex.ID, false)

	tm := NewTraderManager()
	t.Cleanup(tm.StopAll)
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
