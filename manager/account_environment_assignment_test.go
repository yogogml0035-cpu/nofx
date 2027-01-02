package manager

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/accountlock"
)

func TestCheckEnvironmentAssignment(t *testing.T) {
	t.Run("nil domain and empty key pass", func(t *testing.T) {
		assert.NoError(t, checkDomainOwner(nil, "any-key"))
	})

	t.Run("no shared volume configured passes", func(t *testing.T) {
		t.Setenv("NOFX_EXECUTION_VOLUME", "")
		assert.NoError(t, CheckEnvironmentAssignment("acct-x"))
	})

	t.Run("assigned to another environment refuses and never writes volume", func(t *testing.T) {
		vol := filepath.Join(t.TempDir(), "exec")
		require.NoError(t, accountlock.InitVolume(vol, "vol-x", "owner-a"))
		require.NoError(t, accountlock.RecordOwner(vol, accountlock.Owner{
			AccountKey: "acct-x", DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
		}))
		t.Setenv("NOFX_EXECUTION_VOLUME", vol)
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")

		err := CheckEnvironmentAssignment("acct-x")
		require.Error(t, err)
		var execErr *ExecutionError
		require.ErrorAs(t, err, &execErr)
		assert.Equal(t, ExecutionHandoffRequired, execErr.Code)
		assert.Equal(t, "owner-a", execErr.OwnerDeployment)

		files, globErr := filepath.Glob(filepath.Join(vol, accountlock.DeploymentsDir, "*.json"))
		require.NoError(t, globErr)
		assert.Equal(t, []string{filepath.Join(vol, accountlock.DeploymentsDir, "owner-a.json")}, files,
			"only pre-existing owner-a registration may exist; precheck must not write peer-b.json")
	})

	t.Run("assigned to self and released to self pass", func(t *testing.T) {
		vol := filepath.Join(t.TempDir(), "exec")
		require.NoError(t, accountlock.InitVolume(vol, "vol-x", "peer-b", "owner-a"))
		t.Setenv("NOFX_EXECUTION_VOLUME", vol)
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")

		require.NoError(t, accountlock.RecordOwner(vol, accountlock.Owner{
			AccountKey: "acct-self", DeploymentID: "peer-b", State: accountlock.OwnerAssigned,
		}))
		assert.NoError(t, CheckEnvironmentAssignment("acct-self"))

		require.NoError(t, accountlock.RecordOwner(vol, accountlock.Owner{
			AccountKey: "acct-ho", DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
		}))
		require.NoError(t, accountlock.Handoff(vol, "acct-ho", "owner-a", "peer-b", "h1", "ok"))
		assert.NoError(t, CheckEnvironmentAssignment("acct-ho"))
	})

	t.Run("released to third party returns receiver and missing handoff target passes", func(t *testing.T) {
		vol := filepath.Join(t.TempDir(), "exec")
		require.NoError(t, accountlock.InitVolume(vol, "vol-x", "owner-a", "peer-b"))
		t.Setenv("NOFX_EXECUTION_VOLUME", vol)
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")

		require.NoError(t, accountlock.RecordOwner(vol, accountlock.Owner{
			AccountKey: "acct-c", DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
		}))
		require.NoError(t, accountlock.Handoff(vol, "acct-c", "owner-a", "owner-c", "h-c", "ok"))
		err := CheckEnvironmentAssignment("acct-c")
		var execErr *ExecutionError
		require.ErrorAs(t, err, &execErr)
		assert.Equal(t, ExecutionHandoffRequired, execErr.Code)
		assert.Equal(t, "owner-c", execErr.OwnerDeployment)
	})

	t.Run("missing handoff file on released owner passes and corrupt handoff json is lock unavailable", func(t *testing.T) {
		vol := filepath.Join(t.TempDir(), "exec")
		require.NoError(t, accountlock.InitVolume(vol, "vol-x", "owner-a"))
		t.Setenv("NOFX_EXECUTION_VOLUME", vol)
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")

		require.NoError(t, accountlock.RecordOwner(vol, accountlock.Owner{
			AccountKey: "acct-rel", DeploymentID: "owner-a", State: accountlock.OwnerReleased,
		}))
		assert.NoError(t, CheckEnvironmentAssignment("acct-rel"))

		require.NoError(t, os.WriteFile(
			filepath.Join(vol, accountlock.OwnersDir, "acct-rel.handoff.json"),
			[]byte("{broken"), 0o600))
		err := CheckEnvironmentAssignment("acct-rel")
		var execErr *ExecutionError
		require.ErrorAs(t, err, &execErr)
		assert.Equal(t, ExecutionLockUnavailable, execErr.Code)
	})

	t.Run("mismatched existing self deployment registration returns lock unavailable", func(t *testing.T) {
		vol := filepath.Join(t.TempDir(), "exec")
		require.NoError(t, accountlock.InitVolume(vol, "vol-x", "owner-a"))
		require.NoError(t, accountlock.RecordOwner(vol, accountlock.Owner{
			AccountKey: "acct-x", DeploymentID: "owner-a", State: accountlock.OwnerAssigned,
		}))
		require.NoError(t, os.WriteFile(
			filepath.Join(vol, accountlock.DeploymentsDir, "peer-b.json"),
			[]byte(`{"deployment_id":"peer-b","volume_id":"other-vol","registered_at":"2027-01-01T00:00:00Z"}`), 0o600))
		t.Setenv("NOFX_EXECUTION_VOLUME", vol)
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")

		err := CheckEnvironmentAssignment("acct-x")
		var execErr *ExecutionError
		require.ErrorAs(t, err, &execErr)
		assert.Equal(t, ExecutionLockUnavailable, execErr.Code)

		raw, readErr := os.ReadFile(filepath.Join(vol, accountlock.DeploymentsDir, "peer-b.json"))
		require.NoError(t, readErr)
		assert.Contains(t, string(raw), "other-vol")
	})

	t.Run("bestEffortOwnerDeployment omits self on concurrent assignment TOCTOU", func(t *testing.T) {
		vol := filepath.Join(t.TempDir(), "exec")
		require.NoError(t, accountlock.InitVolume(vol, "vol-x", "peer-b"))
		require.NoError(t, accountlock.RecordOwner(vol, accountlock.Owner{
			AccountKey: "acct-self", DeploymentID: "peer-b", State: accountlock.OwnerAssigned,
		}))
		domain := &accountlock.Domain{Dir: vol, DeploymentID: "peer-b"}
		assert.Empty(t, bestEffortOwnerDeployment(domain, "acct-self"))
	})

	t.Run("invalid marker or empty deployment ID returns lock unavailable", func(t *testing.T) {
		t.Setenv("NOFX_EXECUTION_VOLUME", t.TempDir())
		t.Setenv("NOFX_DEPLOYMENT_ID", "peer-b")
		err := CheckEnvironmentAssignment("acct-x")
		var execErr *ExecutionError
		require.ErrorAs(t, err, &execErr)
		assert.Equal(t, ExecutionLockUnavailable, execErr.Code)

		vol := filepath.Join(t.TempDir(), "valid")
		require.NoError(t, accountlock.InitVolume(vol, "vol-x"))
		t.Setenv("NOFX_EXECUTION_VOLUME", vol)
		t.Setenv("NOFX_DEPLOYMENT_ID", "")
		err2 := CheckEnvironmentAssignment("acct-x")
		require.ErrorAs(t, err2, &execErr)
		assert.Equal(t, ExecutionLockUnavailable, execErr.Code)
	})
}
