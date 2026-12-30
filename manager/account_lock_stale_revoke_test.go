package manager

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nofx/accountlock"
	"nofx/store"
)

// A late run exit of an old grant must not release the kernel lock held by a
// newer grant on the same account. The child process is the second acquirer:
// on the defect it takes the lock, after the fix it is refused with
// ACCOUNT_BUSY.
func TestStaleRevokeDoesNotReleaseTheNewerGrant(t *testing.T) {
	if os.Getenv("NOFX_TEST_LOCK_PROBE") == "1" {
		_, created, err := accountlock.AcquireExclusive(
			os.Getenv("NOFX_TEST_LOCK_DIR"), os.Getenv("NOFX_TEST_LOCK_KEY"))
		switch {
		case err != nil:
			fmt.Println("ACCOUNT_BUSY")
		case created:
			fmt.Println("ACQUIRED")
		default:
			fmt.Println("SHARED")
		}
		os.Exit(0)
	}

	dir := t.TempDir()
	t.Setenv("NOFX_EXECUTION_VOLUME", dir)
	t.Setenv("NOFX_DEPLOYMENT_ID", "main")
	require.NoError(t, accountlock.InitVolume(dir, "vol-test", "main", "peer"))

	st, err := store.New(filepath.Join(t.TempDir(), "stale.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	key := "acct"
	oldGrant, err := st.AccountExecution().Grant(key, "user", "t1", false, time.Now().UTC(), 0)
	require.NoError(t, err)
	oldAuthority := st.AccountExecution().Authority(oldGrant)

	holdOld, err := acquireAccountLock(key)
	require.NoError(t, err)
	require.True(t, holdOld.created)

	// The old grant stops normally and releases its kernel lock.
	releaseAccountLock(key)

	// A newer grant takes the account and its own kernel hold.
	newGrant, err := st.AccountExecution().Grant(key, "user", "t2", true, time.Now().UTC(), 0)
	require.NoError(t, err)
	newAuthority := st.AccountExecution().Authority(newGrant)
	holdNew, err := acquireAccountLock(key)
	require.NoError(t, err)
	require.True(t, holdNew.created)

	// The old run returns late. Its revoke must not release the newer hold.
	tm := NewTraderManager()
	tm.setAuthority("t1", oldAuthority)
	tm.setAuthority("t2", newAuthority)
	require.NoError(t, tm.RevokeAuthority(oldAuthority, "t1", "run_exited"))

	cmd := exec.Command(os.Args[0], "-test.run=^TestStaleRevokeDoesNotReleaseTheNewerGrant$")
	cmd.Env = append(os.Environ(),
		"NOFX_TEST_LOCK_PROBE=1",
		"NOFX_TEST_LOCK_DIR="+dir,
		"NOFX_TEST_LOCK_KEY="+key,
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "lock probe: %s", out)
	require.Contains(t, string(out), "ACCOUNT_BUSY",
		"the second acquirer took the lock: %s", out)
	require.True(t, newAuthority.Valid(), "the newer grant is still live")
}
