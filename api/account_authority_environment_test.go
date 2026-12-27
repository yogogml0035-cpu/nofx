package api

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/accountlock"
	"nofx/store"
)

// startEnvironmentHelper starts one real backend handler process bound to one
// deployment ID on the shared execution lock volume.
func startEnvironmentHelper(t *testing.T, mode, sharedDir, name, apiKey string, uid int64, deploymentID, volume string) *helperProcess {
	t.Helper()
	t.Setenv("NOFX_EXECUTION_VOLUME", volume)
	t.Setenv("NOFX_DEPLOYMENT_ID", deploymentID)
	return startHelper(t, mode, sharedDir, name, apiKey, uid)
}

// A2d/AC-06/AC-07 at the lock layer: two backend processes, two databases and
// one shared lock volume. Only the assigned environment may write one real
// account; an independent sub-account runs in parallel; a container exit never
// preempts the account, and only an explicit handoff moves it.
func TestCrossEnvironmentLockRequiresExplicitHandoff(t *testing.T) {
	fake, shared, _ := newProcessEnv(t)
	volume := filepath.Join(shared, "execution")
	require.NoError(t, accountlock.InitVolume(volume, "vol-test", "main", "peer"))
	u, err := url.Parse(fake.URL)
	require.NoError(t, err)
	accountKey := store.DeriveAccountKey("gate", u.Host, "58000903")
	fake.SetAccount("key-a", 58000903)
	fake.SetAccount("key-b", 58000903)
	fake.SetAccount("key-sub", 58000904)

	mainHolder := startEnvironmentHelper(t, "hold", shared, "main-holder", "key-a", 58000903, "main", volume)
	mainHolder.waitReady(30 * time.Second)
	mainResult := mainHolder.waitResult(5 * time.Second)
	require.Equal(t, 200, mainResult.Status)
	require.True(t, mainResult.Running)
	owner, err := accountlock.ReadOwner(volume, accountKey)
	require.NoError(t, err)
	require.NotNil(t, owner)
	assert.Equal(t, "main", owner.DeploymentID)
	assert.Equal(t, accountlock.OwnerAssigned, owner.State)

	// The peer environment holds no lock on the same account and writes nothing.
	peerRefused := startEnvironmentHelper(t, "start", shared, "peer-refused", "key-b", 58000903, "peer", volume)
	peerResult := peerRefused.waitResult(30 * time.Second)
	require.Equal(t, 409, peerResult.Status)
	require.Equal(t, "ACCOUNT_BUSY", peerResult.Code)
	assert.False(t, peerResult.Running)
	assert.Zero(t, fake.WriteCount("key-b"), "the refused environment produced zero exchange writes")
	peerRefused.finish()

	// An independent sub-account is a different digest and runs in parallel.
	peerSub := startEnvironmentHelper(t, "hold", shared, "peer-sub", "key-sub", 58000904, "peer", volume)
	peerSub.waitReady(30 * time.Second)
	peerSubResult := peerSub.waitResult(5 * time.Second)
	require.Equal(t, 200, peerSubResult.Status)
	require.True(t, peerSubResult.Running)
	peerSub.finish()

	// The holder dies without a stop. The kernel frees its flock, but the
	// ownership record still names main: the peer may not take over.
	mainHolder.kill()
	peerAfterCrash := startEnvironmentHelper(t, "start", shared, "peer-after-crash", "key-b", 58000903, "peer", volume)
	afterCrash := peerAfterCrash.waitResult(30 * time.Second)
	require.Equal(t, 409, afterCrash.Status)
	require.Equal(t, "ACCOUNT_HANDOFF_REQUIRED", afterCrash.Code)
	assert.False(t, afterCrash.Running)
	assert.Zero(t, fake.WriteCount("key-b"))
	peerAfterCrash.finish()

	// The operator verifies the original writer is gone and releases the
	// assignment explicitly. Only then may the peer start the account.
	evidence := filepath.Join(shared, "handoff-evidence.json")
	require.NoError(t, os.WriteFile(evidence, []byte(`{"account_key":"`+accountKey+`","from_deployment":"main",`+
		`"live_writers":0,"pending_actions":0,"open_positions":0,"open_orders":0,`+
		`"verified_from":"test-db","verified_at":"2026-12-27T00:00:00Z"}`), 0o600))
	require.NoError(t, accountlock.Handoff(volume, accountKey, "main", "peer", "handoff-1", "test"))
	peerAfterHandoff := startEnvironmentHelper(t, "hold", shared, "peer-after-handoff", "key-b", 58000903, "peer", volume)
	peerAfterHandoff.waitReady(30 * time.Second)
	afterHandoff := peerAfterHandoff.waitResult(5 * time.Second)
	require.Equal(t, 200, afterHandoff.Status)
	require.True(t, afterHandoff.Running)
	peerAfterHandoff.finish()

	owner, err = accountlock.ReadOwner(volume, accountKey)
	require.NoError(t, err)
	require.NotNil(t, owner)
	assert.Equal(t, "peer", owner.DeploymentID)
	assert.Equal(t, accountlock.OwnerAssigned, owner.State)
}
