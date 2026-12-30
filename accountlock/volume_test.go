package accountlock

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInitVolumeAndOpen(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, InitVolume(dir, "vol-a", "main", "peer"))
	marker, err := ReadMarker(dir)
	require.NoError(t, err)
	assert.Equal(t, MarkerSchema, marker.Schema)
	assert.Equal(t, "vol-a", marker.VolumeID)
	for _, id := range []string{"main", "peer"} {
		_, err := os.Stat(filepath.Join(dir, DeploymentsDir, id+".json"))
		require.NoError(t, err)
	}
	// Re-initialising with the same ID is idempotent.
	require.NoError(t, InitVolume(dir, "vol-a", "main", "peer"))
	// A different ID is refused.
	require.ErrorIs(t, InitVolume(dir, "vol-b", "main"), ErrNoMarker)

	domain, err := Open(dir, "main")
	require.NoError(t, err)
	assert.Equal(t, "vol-a", domain.Marker.VolumeID)
	// A missing deployment ID is refused.
	_, err = Open(dir, "")
	require.ErrorIs(t, err, ErrNoMarker)
	// A directory without a marker is refused.
	_, err = Open(t.TempDir(), "main")
	require.ErrorIs(t, err, ErrNoMarker)
}

func TestDomainAcquireRecordAndRelease(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, InitVolume(dir, "vol-a", "main", "peer"))
	domain, err := Open(dir, "main")
	require.NoError(t, err)
	_, created, err := domain.AcquireExclusive("account-a")
	require.NoError(t, err)
	require.True(t, created)
	require.NoError(t, domain.RecordOwner(Owner{
		AccountKey: "account-a", DeploymentID: "main", HolderTraderID: "trader-a", Epoch: 1, State: OwnerAssigned,
	}))
	owner, err := domain.Owner("account-a")
	require.NoError(t, err)
	require.NotNil(t, owner)
	assert.Equal(t, "main", owner.DeploymentID)
	assert.Equal(t, "trader-a", owner.HolderTraderID)
	// A marker that disappears refuses the next acquisition.
	require.NoError(t, os.Remove(filepath.Join(dir, MarkerName)))
	_, _, err = domain.AcquireExclusive("account-a")
	require.ErrorIs(t, err, ErrNoMarker)
	// Release the hold and restore the marker.
	require.NoError(t, ReleaseHeld(dir, "account-a"))
	require.NoError(t, InitVolume(dir, "vol-a", "main", "peer"))
	_, created, err = domain.AcquireExclusive("account-a")
	require.NoError(t, err)
	assert.True(t, created, "the hold was released")
}

func TestHandoffRequiresAssignedOwner(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, InitVolume(dir, "vol-a", "main", "peer"))
	require.NoError(t, RecordOwner(dir, Owner{
		AccountKey: "account-a", DeploymentID: "main", State: OwnerAssigned,
	}))
	// Wrong source deployment.
	require.Error(t, Handoff(dir, "account-a", "peer", "main", "h1", ""))
	// Missing handoff ID.
	require.Error(t, Handoff(dir, "account-a", "main", "peer", "", ""))
	// Unknown account.
	require.ErrorIs(t, Handoff(dir, "account-b", "main", "peer", "h2", ""), ErrNoOwner)
	require.NoError(t, Handoff(dir, "account-a", "main", "peer", "h3", "verified"))
	owner, err := ReadOwner(dir, "account-a")
	require.NoError(t, err)
	require.NotNil(t, owner)
	assert.Equal(t, OwnerReleased, owner.State)
	assert.Equal(t, "h3", owner.HandoffID)
	// A released account cannot be handed off again from main.
	require.Error(t, Handoff(dir, "account-a", "main", "peer", "h4", ""))
}

func TestReleaseHeldLeavesAnUnknownKeyAlone(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, ReleaseHeld(dir, "never-held"))
}

func TestCheckOwnerEnforcesHandoffRecipientAndHandoffRequiresUnlocked(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, InitVolume(dir, "vol-a", "main", "peer", "other"))
	mainDomain, err := Open(dir, "main")
	require.NoError(t, err)
	lock, created, err := mainDomain.AcquireExclusive("account-ho")
	require.NoError(t, err)
	require.True(t, created)
	require.NoError(t, mainDomain.RecordOwner(Owner{
		AccountKey: "account-ho", DeploymentID: "main", State: OwnerAssigned,
	}))

	// Cannot hand off while kernel flock is still held.
	require.ErrorIs(t, Handoff(dir, "account-ho", "main", "peer", "h-busy", "still running"), ErrBusy)

	require.NoError(t, lock.Release())
	require.NoError(t, Handoff(dir, "account-ho", "main", "peer", "h-ok", "stopped"))

	otherDomain, err := Open(dir, "other")
	require.NoError(t, err)
	require.ErrorIs(t, otherDomain.CheckOwner("account-ho"), ErrHandoffRequired)

	peerDomain, err := Open(dir, "peer")
	require.NoError(t, err)
	require.NoError(t, peerDomain.CheckOwner("account-ho"))
}
