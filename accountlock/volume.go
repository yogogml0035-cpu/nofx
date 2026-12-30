package accountlock

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// A controlled execution lock volume carries one marker, one registration per
// deployment that shares it and one environment ownership record per real
// account. The per-account lock files stay beside them and are never replaced.
const (
	// MarkerName identifies a controlled execution volume.
	MarkerName = ".nofx-execution-volume"
	// MarkerSchema is the only marker layout this build reads.
	MarkerSchema = 1
	// OwnersDir holds the environment ownership record of each real account.
	OwnersDir = "owners"
	// DeploymentsDir holds one registration per deployment sharing the volume.
	DeploymentsDir = "deployments"

	// OwnerAssigned means the account belongs to that deployment until an
	// explicit handoff releases it. A stopped writer keeps the assignment.
	OwnerAssigned = "assigned"
	// OwnerReleased means an explicit handoff released the account for another
	// deployment to take over.
	OwnerReleased = "released"
)

var (
	// ErrNoMarker reports a missing or unreadable volume identity marker.
	ErrNoMarker = errors.New("execution volume marker is missing or invalid")
	// ErrDeploymentMismatch reports a registration copied from another volume.
	ErrDeploymentMismatch = errors.New("execution volume deployment record does not match the marker")
	// ErrHandoffRequired reports an account still assigned to another environment.
	ErrHandoffRequired = errors.New("account is assigned to another environment and needs an explicit handoff")
	// ErrNoOwner reports a handoff for an account that was never assigned.
	ErrNoOwner = errors.New("account has no environment ownership record")
)

// Marker is the volume identity. volume_id names the controlled volume so a
// copied directory cannot silently join another lock domain.
type Marker struct {
	Schema    int    `json:"schema"`
	VolumeID  string `json:"volume_id"`
	CreatedAt string `json:"created_at"`
}

// Deployment records that one deployment ID is allowed to use the volume.
type Deployment struct {
	DeploymentID string `json:"deployment_id"`
	VolumeID     string `json:"volume_id"`
	RegisteredAt string `json:"registered_at"`
}

// Owner is the environment ownership record of one real account. The live
// grant (holder, epoch) lives in the business database; this record answers
// which environment may hold the account at all.
type Owner struct {
	AccountKey     string `json:"account_key"`
	DeploymentID   string `json:"deployment_id"`
	HolderUserID   string `json:"holder_user_id,omitempty"`
	HolderTraderID string `json:"holder_trader_id,omitempty"`
	Epoch          int64  `json:"epoch,omitempty"`
	State          string `json:"state"`
	GrantedAt      string `json:"granted_at,omitempty"`
	ReleasedAt     string `json:"released_at,omitempty"`
	HandoffID      string `json:"handoff_id,omitempty"`
	ReleaseReason  string `json:"release_reason,omitempty"`
}

// Domain is one backend's view of the shared lock volume.
type Domain struct {
	Dir          string
	DeploymentID string
	Marker       Marker
}

// InitVolume writes the volume marker and registers every deployment ID. It is
// idempotent and never changes an existing marker's volume ID.
func InitVolume(dir, volumeID string, deployments ...string) error {
	if strings.TrimSpace(dir) == "" || strings.TrimSpace(volumeID) == "" {
		return fmt.Errorf("%w: directory and volume id are required", ErrNoMarker)
	}
	if err := os.MkdirAll(filepath.Join(dir, OwnersDir), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(dir, DeploymentsDir), 0o755); err != nil {
		return err
	}
	markerPath := filepath.Join(dir, MarkerName)
	if raw, err := os.ReadFile(markerPath); err == nil {
		var existing Marker
		if err := json.Unmarshal(raw, &existing); err != nil || existing.Schema != MarkerSchema || existing.VolumeID == "" {
			return fmt.Errorf("%w: %s is not a valid marker", ErrNoMarker, markerPath)
		}
		if existing.VolumeID != volumeID {
			return fmt.Errorf("%w: volume %s is already %q, not %q", ErrNoMarker, dir, existing.VolumeID, volumeID)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else {
		marker := Marker{Schema: MarkerSchema, VolumeID: volumeID, CreatedAt: time.Now().UTC().Format(time.RFC3339)}
		if err := writeJSONAtomic(markerPath, marker, 0o644); err != nil {
			return err
		}
	}
	for _, deploymentID := range deployments {
		if err := RegisterDeployment(dir, deploymentID); err != nil {
			return err
		}
	}
	return nil
}

// RegisterDeployment records deploymentID on the volume. A record copied from
// another volume is refused.
func RegisterDeployment(dir, deploymentID string) error {
	if strings.TrimSpace(deploymentID) == "" {
		return fmt.Errorf("%w: deployment id is required", ErrNoMarker)
	}
	marker, err := ReadMarker(dir)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, DeploymentsDir, deploymentID+".json")
	if raw, err := os.ReadFile(path); err == nil {
		var existing Deployment
		if err := json.Unmarshal(raw, &existing); err != nil || existing.DeploymentID != deploymentID {
			return fmt.Errorf("%w: %s is not a valid deployment record", ErrDeploymentMismatch, path)
		}
		if existing.VolumeID != marker.VolumeID {
			return fmt.Errorf("%w: %s belongs to volume %q, not %q", ErrDeploymentMismatch, path, existing.VolumeID, marker.VolumeID)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	record := Deployment{DeploymentID: deploymentID, VolumeID: marker.VolumeID, RegisteredAt: time.Now().UTC().Format(time.RFC3339)}
	return writeJSONAtomic(path, record, 0o644)
}

// ReadMarker reads and validates the volume identity marker.
func ReadMarker(dir string) (Marker, error) {
	var marker Marker
	raw, err := os.ReadFile(filepath.Join(dir, MarkerName))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return marker, fmt.Errorf("%w: %s has no %s", ErrNoMarker, dir, MarkerName)
		}
		return marker, err
	}
	if err := json.Unmarshal(raw, &marker); err != nil {
		return marker, fmt.Errorf("%w: %s is not valid JSON: %v", ErrNoMarker, dir, err)
	}
	if marker.Schema != MarkerSchema || marker.VolumeID == "" {
		return marker, fmt.Errorf("%w: unsupported schema %d or empty volume id in %s", ErrNoMarker, marker.Schema, dir)
	}
	return marker, nil
}

// Open validates the volume marker and registers deploymentID on it. A
// missing, unreadable or foreign marker refuses the whole lock domain.
func Open(dir, deploymentID string) (*Domain, error) {
	if strings.TrimSpace(dir) == "" || strings.TrimSpace(deploymentID) == "" {
		return nil, fmt.Errorf("%w: directory and deployment id are required", ErrNoMarker)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%w: %s is not a directory: %v", ErrNoMarker, dir, err)
	}
	marker, err := ReadMarker(dir)
	if err != nil {
		return nil, err
	}
	if err := RegisterDeployment(dir, deploymentID); err != nil {
		return nil, err
	}
	return &Domain{Dir: dir, DeploymentID: deploymentID, Marker: marker}, nil
}

// Acquire re-checks the marker and takes the exclusive lock on accountKey.
func (d *Domain) Acquire(accountKey string) (*Lock, error) {
	lock, _, err := d.AcquireExclusive(accountKey)
	return lock, err
}

// AcquireExclusive re-checks the marker and takes the exclusive lock on
// accountKey. False means another holder in this process already had it.
func (d *Domain) AcquireExclusive(accountKey string) (*Lock, bool, error) {
	if d == nil {
		return nil, false, fmt.Errorf("%w: no execution domain", ErrDirUnavailable)
	}
	if _, err := ReadMarker(d.Dir); err != nil {
		return nil, false, err
	}
	return AcquireExclusive(d.Dir, accountKey)
}

// Owner reads the environment ownership record of accountKey, or nil when the
// account was never assigned on this volume.
func (d *Domain) Owner(accountKey string) (*Owner, error) {
	return ReadOwner(d.Dir, accountKey)
}

// CheckOwner refuses an account still assigned to another deployment. The
// kernel lock only proves that process is gone; an explicit handoff proves its
// responsibilities and pending work were checked.
func (d *Domain) CheckOwner(accountKey string) error {
	owner, err := d.Owner(accountKey)
	if err != nil {
		return err
	}
	if owner != nil && owner.State == OwnerAssigned && owner.DeploymentID != d.DeploymentID {
		return fmt.Errorf("%w: assigned to %s", ErrHandoffRequired, owner.DeploymentID)
	}
	if owner != nil && owner.State == OwnerReleased {
		if raw, readErr := os.ReadFile(filepath.Join(d.Dir, OwnersDir, accountKey+".handoff.json")); readErr == nil {
			var handoff struct {
				To string `json:"to"`
			}
			if err := json.Unmarshal(raw, &handoff); err != nil {
				return fmt.Errorf("invalid handoff record for %s: %w", accountKey, err)
			}
			if to := strings.TrimSpace(handoff.To); to != "" && to != d.DeploymentID {
				return fmt.Errorf("%w: handed off to %s", ErrHandoffRequired, to)
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return readErr
		}
	}
	return nil
}

// ReadOwner reads one account's ownership record.
func ReadOwner(dir, accountKey string) (*Owner, error) {
	raw, err := os.ReadFile(filepath.Join(dir, OwnersDir, accountKey+".json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var owner Owner
	if err := json.Unmarshal(raw, &owner); err != nil {
		return nil, fmt.Errorf("invalid ownership record for %s: %w", accountKey, err)
	}
	if owner.AccountKey != accountKey {
		return nil, fmt.Errorf("ownership record %s names account %s", accountKey, owner.AccountKey)
	}
	return &owner, nil
}

// RecordOwner atomically replaces the ownership record. It is written under
// the account lock after a grant, before the holder may write.
func RecordOwner(dir string, owner Owner) error {
	if strings.TrimSpace(owner.AccountKey) == "" || strings.TrimSpace(owner.DeploymentID) == "" {
		return fmt.Errorf("ownership record needs account_key and deployment_id")
	}
	owner.AccountKey = strings.TrimSpace(owner.AccountKey)
	owner.DeploymentID = strings.TrimSpace(owner.DeploymentID)
	return writeJSONAtomic(filepath.Join(dir, OwnersDir, owner.AccountKey+".json"), owner, 0o644)
}

// RecordOwner atomically replaces the ownership record of one account.
func (d *Domain) RecordOwner(owner Owner) error {
	return RecordOwner(d.Dir, owner)
}

// Handoff releases an assigned account for another deployment after the
// operator verified the original writer stopped and its responsibilities and
// pending work were checked. It refuses an account that is not assigned to
// fromDeployment, so a stale record cannot be moved by mistake.
func Handoff(dir, accountKey, fromDeployment, toDeployment, handoffID, reason string) error {
	if strings.TrimSpace(handoffID) == "" {
		return fmt.Errorf("handoff id is required")
	}
	owner, err := ReadOwner(dir, accountKey)
	if err != nil {
		return err
	}
	if owner == nil {
		return fmt.Errorf("%w: %s", ErrNoOwner, accountKey)
	}
	if owner.State != OwnerAssigned || owner.DeploymentID != fromDeployment {
		return fmt.Errorf("account %s is %s to %q, not assigned to %q", accountKey, owner.State, owner.DeploymentID, fromDeployment)
	}
	if err := ensureLockFree(dir, accountKey); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	owner.State = OwnerReleased
	owner.ReleasedAt = now
	owner.HandoffID = handoffID
	owner.ReleaseReason = strings.TrimSpace(reason)
	if err := RecordOwner(dir, *owner); err != nil {
		return err
	}
	// The release record names the intended receiver; the next grant in that
	// deployment reassigns the account to itself.
	return writeJSONAtomic(filepath.Join(dir, OwnersDir, accountKey+".handoff.json"), map[string]string{
		"account_key": accountKey, "from": fromDeployment, "to": toDeployment,
		"handoff_id": handoffID, "released_at": now, "reason": owner.ReleaseReason,
	}, 0o644)
}

// ensureLockFree probes the kernel flock so a handoff cannot proceed while
// the previous writer still holds the account lock.
func ensureLockFree(dir, accountKey string) error {
	path := filepath.Join(dir, accountKey+".lock")
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("%w: cannot probe %s: %v", ErrDirUnavailable, path, err)
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("%w: %s", ErrBusy, path)
		}
		return fmt.Errorf("%w: cannot probe lock %s: %v", ErrDirUnavailable, path, err)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return nil
}

// ReleaseHeld drops this process's hold on accountKey without changing the
// environment ownership record: a stopped writer keeps the assignment until an
// explicit handoff.
func ReleaseHeld(dir, accountKey string) error {
	path := filepath.Join(dir, accountKey+".lock")
	registry.Lock()
	lock := registry.held[path]
	if lock != nil {
		delete(registry.held, path)
	}
	registry.Unlock()
	if lock == nil {
		return nil
	}
	return lock.Release()
}

// writeJSONAtomic writes a file whole through a temp file and rename, so a
// reader never sees a partial record and the lock file is never replaced.
func writeJSONAtomic(path string, value any, mode os.FileMode) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}
