package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func stopPendingVolume(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "execution")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", dir)
	return dir
}

// AC-08: the mark lives at stop-pending/<account_key>/<operation_id>.json under
// the configured execution lock directory and survives a process restart.
func TestStopPendingMarkRoundTrip(t *testing.T) {
	dir := stopPendingVolume(t)
	mark := StopPendingMark{OperationID: "op-1", TraderID: "trader-a", UserID: "user-a", AccountKey: "acct-a", RunID: 7, CreatedAt: 1000}
	path, err := WriteStopPending(mark)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "stop-pending", "acct-a", "op-1.json"), path)

	// A new process reads the same mark back.
	marks, err := ListStopPending("acct-a")
	require.NoError(t, err)
	require.Len(t, marks, 1)
	assert.Equal(t, mark, marks[0])
	other, err := ListStopPending("acct-b")
	require.NoError(t, err)
	assert.Empty(t, other, "marks are keyed by account")

	require.NoError(t, ClearStopPending("acct-a", "op-1"))
	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err))
	marks, err = ListStopPending("acct-a")
	require.NoError(t, err)
	assert.Empty(t, marks)
	assert.NoError(t, ClearStopPending("acct-a", "op-1"), "clearing a missing mark is a no-op")
}

// AC-08: an unreadable mark fails closed instead of being skipped.
func TestStopPendingMarkFailsClosedOnACorruptFile(t *testing.T) {
	dir := stopPendingVolume(t)
	target := filepath.Join(dir, "stop-pending", "acct-c")
	require.NoError(t, os.MkdirAll(target, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(target, "bad.json"), []byte("{not json"), 0o600))
	_, err := ListStopPending("acct-c")
	require.Error(t, err)
}

// AC-07: a mark that cannot be written is reported, never silently dropped.
func TestStopPendingMarkReportsAnUnwritableVolume(t *testing.T) {
	dir := stopPendingVolume(t)
	blocked := filepath.Join(dir, "stop-pending")
	require.NoError(t, os.WriteFile(blocked, []byte("not a directory"), 0o600))
	_, err := WriteStopPending(StopPendingMark{OperationID: "op-x", AccountKey: "acct-x"})
	require.Error(t, err)
}

func TestStopPendingRejectsTraversalAndSymlinks(t *testing.T) {
	dir := stopPendingVolume(t)
	badIDs := []string{"", " ", ".", "..", "../escape", "../../escaped", "a/b", `a\b`, "op\x00bad"}
	for _, bad := range badIDs {
		_, err := WriteStopPending(StopPendingMark{OperationID: bad, AccountKey: "acct-safe", TraderID: "t", UserID: "u", RunID: 1})
		assert.Error(t, err, "WriteStopPending must reject operation id %q", bad)
		assert.Error(t, ClearStopPending("acct-safe", bad), "ClearStopPending must reject operation id %q", bad)
		_, err = WriteStopPending(StopPendingMark{OperationID: "op-safe", AccountKey: bad, TraderID: "t", UserID: "u", RunID: 1})
		assert.Error(t, err, "WriteStopPending must reject account key %q", bad)
		_, err = ListStopPending(bad)
		assert.Error(t, err, "ListStopPending must reject account key %q", bad)
		assert.Error(t, ClearStopPending(bad, "op-safe"), "ClearStopPending must reject account key %q", bad)
	}
	_, statErr := os.Stat(filepath.Join(dir, "escaped.json"))
	assert.True(t, os.IsNotExist(statErr), "traversal must never write outside stop-pending")

	outside := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "stop-pending"), 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "stop-pending", "acct-link")))
	_, err := WriteStopPending(StopPendingMark{OperationID: "op-link", AccountKey: "acct-link", TraderID: "t", UserID: "u", RunID: 1})
	assert.Error(t, err, "WriteStopPending must refuse symlinked account dir")
	_, err = ListStopPending("acct-link")
	assert.Error(t, err, "ListStopPending must refuse symlinked account dir")
	assert.Error(t, ClearStopPending("acct-link", "op-link"), "ClearStopPending must refuse symlinked account dir")
	_, statErr = os.Stat(filepath.Join(outside, "op-link.json"))
	assert.True(t, os.IsNotExist(statErr))

	realDir := filepath.Join(dir, "stop-pending", "acct-filelink")
	require.NoError(t, os.MkdirAll(realDir, 0o755))
	outsideFile := filepath.Join(outside, "target.json")
	require.NoError(t, os.WriteFile(outsideFile, []byte(`{"operation_id":"op-fl","account_key":"acct-filelink"}`), 0o600))
	require.NoError(t, os.Symlink(outsideFile, filepath.Join(realDir, "op-fl.json")))
	_, err = WriteStopPending(StopPendingMark{OperationID: "op-fl", AccountKey: "acct-filelink", TraderID: "t", UserID: "u", RunID: 1})
	assert.Error(t, err, "WriteStopPending must refuse symlinked mark file")
	_, err = ListStopPending("acct-filelink")
	assert.Error(t, err, "ListStopPending must refuse symlinked mark file")
}
