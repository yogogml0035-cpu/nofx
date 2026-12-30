package accountlock

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func flock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func unflock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

// A2: one account, one lock. The same process shares its hold; a lock held
// through another open file description, which is what another process looks
// like to flock, is refused.
func TestAcquireIsExclusivePerAccount(t *testing.T) {
	dir := t.TempDir()

	first, err := Acquire(dir, "account-a")
	require.NoError(t, err)
	second, err := Acquire(dir, "account-a")
	require.NoError(t, err)
	assert.Same(t, first, second, "a process shares its own hold")
	other, err := Acquire(dir, "account-b")
	require.NoError(t, err)
	assert.NotSame(t, first, other, "another real account has its own lock")
	_, err = os.Stat(filepath.Join(dir, "account-a.lock"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, "account-b.lock"))
	require.NoError(t, err)

	heldPath := filepath.Join(dir, "account-held.lock")
	foreign, err := os.OpenFile(heldPath, os.O_CREATE|os.O_RDWR, 0o600)
	require.NoError(t, err)
	require.NoError(t, flock(foreign))
	_, err = Acquire(dir, "account-held")
	require.ErrorIs(t, err, ErrBusy, "a lock held elsewhere is busy, never shared")
	require.NoError(t, unflock(foreign))
	require.NoError(t, foreign.Close())
	freed, err := Acquire(dir, "account-held")
	require.NoError(t, err, "the lock is free once its holder is gone")
	require.NoError(t, freed.Release())
	again, err := Acquire(dir, "account-held")
	require.NoError(t, err)
	assert.NotSame(t, freed, again, "a released hold is not reused")
}

// AC-12: a missing, unwritable or unlockable lock directory refuses the write.
func TestAcquireRefusesUnavailableLockDirectory(t *testing.T) {
	t.Run("configured directory is missing", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "not-mounted")
		_, err := Acquire(missing, "account-a")
		require.ErrorIs(t, err, ErrDirUnavailable)
		_, statErr := os.Stat(missing)
		require.True(t, os.IsNotExist(statErr), "a missing mount is never created")
	})
	t.Run("directory path is a file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "locks")
		require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
		_, err := Acquire(path, "account-a")
		require.ErrorIs(t, err, ErrDirUnavailable)
	})
	t.Run("lock file cannot be opened", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, "account-a.lock"), 0o700))
		_, err := Acquire(dir, "account-a")
		require.ErrorIs(t, err, ErrDirUnavailable)
	})
	t.Run("nothing is registered on failure", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "missing")
		_, err := Acquire(dir, "account-x")
		require.ErrorIs(t, err, ErrDirUnavailable)
		require.NoError(t, os.Mkdir(dir, 0o700))
		lock, err := Acquire(dir, "account-x")
		require.NoError(t, err, "a failed attempt leaves no phantom hold behind")
		require.NoError(t, lock.Release())
	})
}

func TestDirPrefersTheConfiguredDirectory(t *testing.T) {
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", " /srv/nofx/execution ")
	dir, configured := Dir()
	assert.Equal(t, "/srv/nofx/execution", dir)
	assert.True(t, configured)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", "")
	dir, configured = Dir()
	assert.Equal(t, "data/execution-locks", dir)
	assert.False(t, configured)
}

// Concurrent acquirers in one process all see the same hold.
func TestAcquireIsSafeForConcurrentCallers(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	locks := make([]*Lock, 16)
	for i := range locks {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			lock, err := Acquire(dir, "account-race")
			if err != nil {
				t.Errorf("acquire: %v", err)
			}
			locks[i] = lock
		}(i)
	}
	wg.Wait()
	for _, lock := range locks[1:] {
		assert.Same(t, locks[0], lock)
	}
}

func TestLockReleaseConcurrentSafety(t *testing.T) {
	dir := t.TempDir()
	lock, err := Acquire(dir, "account-release-race")
	require.NoError(t, err)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = lock.Release()
		}()
	}
	wg.Wait()
	reacquired, err := Acquire(dir, "account-release-race")
	require.NoError(t, err)
	require.NoError(t, reacquired.Release())
}
