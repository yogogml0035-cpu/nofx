package harness

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestService(t *testing.T) (*Service, *Store) {
	t.Helper()
	st, err := OpenStore(filepath.Join(t.TempDir(), "harness.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	svc, err := NewService(ServiceConfig{Store: st})
	require.NoError(t, err)
	return svc, st
}

func acceptRequest(taskID, digest string) AcceptRequest {
	return AcceptRequest{
		ProtocolVersion: ProtocolVersion,
		TaskID:          taskID,
		Attempt:         1,
		Digest:          digest,
		Role:            RoleTrader,
		Input:           json.RawMessage(`{"prompt":"analyze BTCUSDT"}`),
		Budget:          testBudget(),
		Deadline:        time.Now().Add(time.Hour),
	}
}

func TestAcceptTaskSameDigestReturnsOriginalAndDifferentDigestConflicts(t *testing.T) {
	svc, st := newTestService(t)
	ctx := context.Background()

	first, err := svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)
	assert.False(t, first.Duplicate)
	require.Equal(t, "task-1", first.Task.ID)

	// Lost response: query acceptance by task ID before resubmitting.
	status, err := svc.Status(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, TaskAccepted, status.Status)
	assert.Equal(t, "digest-a", status.Digest)

	second, err := svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)
	assert.True(t, second.Duplicate, "same key and digest must return the original task")
	assert.Equal(t, first.Task.ID, second.Task.ID)
	assert.Equal(t, first.Task.Digest, second.Task.Digest)

	conflicting := acceptRequest("task-1", "digest-b")
	_, err = svc.Accept(ctx, conflicting)
	require.ErrorIs(t, err, ErrTaskConflict)

	// The conflict must not overwrite the original acceptance.
	after, err := st.GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, "digest-a", after.Digest)
	assert.Equal(t, TaskAccepted, after.Status)
}

func TestAcceptRejectsMalformedInputWithoutPersisting(t *testing.T) {
	svc, st := newTestService(t)
	req := acceptRequest("task-1", "digest-a")
	req.Input = json.RawMessage(`{"prompt":`)
	_, err := svc.Accept(context.Background(), req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "valid JSON")
	_, err = st.GetTask(context.Background(), "task-1")
	require.ErrorIs(t, err, ErrTaskNotFound)
}
