package manager

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/accountlock"
)

// A stopped writer releases the kernel lock for the account but keeps the
// environment assignment: only the explicit handoff may move it.
func TestStopReleasesTheKernelLockButKeepsTheAssignment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NOFX_EXECUTION_VOLUME", dir)
	t.Setenv("NOFX_DEPLOYMENT_ID", "main")
	require.NoError(t, accountlock.InitVolume(dir, "vol-test", "main", "peer"))

	hold, err := acquireAccountLock("account-a")
	require.NoError(t, err)
	require.NoError(t, hold.recordOwner("user-a", "trader-a", 1))
	_, created, err := accountlock.AcquireExclusive(dir, "account-a")
	require.NoError(t, err)
	assert.False(t, created, "the same process shares its hold")

	hold.release()
	_, created, err = accountlock.AcquireExclusive(dir, "account-a")
	require.NoError(t, err)
	assert.True(t, created, "a stopped writer frees the kernel lock")

	owner, err := accountlock.ReadOwner(dir, "account-a")
	require.NoError(t, err)
	require.NotNil(t, owner)
	assert.Equal(t, "main", owner.DeploymentID)
	assert.Equal(t, accountlock.OwnerAssigned, owner.State)
}
