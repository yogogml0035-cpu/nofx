package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPendingEventsReplayFromCheckpointWithoutDuplicatingWork(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness.db")
	st, err := OpenStore(path)
	require.NoError(t, err)
	svc, err := NewService(ServiceConfig{Store: st})
	require.NoError(t, err)
	ctx := context.Background()

	_, err = svc.Accept(ctx, acceptRequest("task-1", "digest-a"))
	require.NoError(t, err)
	for i := 0; i < 3; i++ {
		_, err = svc.AppendEvent(ctx, Event{
			TaskID: "task-1", Attempt: 1, Type: "progress",
			Payload: json.RawMessage(fmt.Sprintf(`{"n":%d}`, i)),
		})
		require.NoError(t, err)
	}

	pending, err := svc.PendingEvents(ctx, "task-1", 1, 0)
	require.NoError(t, err)
	require.Len(t, pending, 4, "one accepted event plus three progress events")
	assert.Equal(t, int64(1), pending[0].Seq)
	assert.Equal(t, int64(4), pending[3].Seq)

	acked, err := svc.AckEvents(ctx, "task-1", 1, []int64{1})
	require.NoError(t, err)
	assert.Equal(t, int64(1), acked)

	replay, err := svc.PendingEvents(ctx, "task-1", 1, 1)
	require.NoError(t, err)
	require.Len(t, replay, 3)
	for i := range replay {
		assert.Equal(t, pending[i+1].Seq, replay[i].Seq)
		assert.JSONEq(t, string(pending[i+1].Payload), string(replay[i].Payload))
	}

	// Reopen the store: the checkpoint and the pending events survive restart.
	require.NoError(t, st.Close())
	st2, err := OpenStore(path)
	require.NoError(t, err)
	defer st2.Close()
	svc2, err := NewService(ServiceConfig{Store: st2})
	require.NoError(t, err)
	replay2, err := svc2.PendingEvents(ctx, "task-1", 1, 1)
	require.NoError(t, err)
	require.Len(t, replay2, 3)
	for i := range replay2 {
		assert.Equal(t, replay[i].Seq, replay2[i].Seq)
		assert.JSONEq(t, string(replay[i].Payload), string(replay2[i].Payload))
	}

	// Replay is read-only: it must not append duplicates or redo work.
	again, err := svc2.PendingEvents(ctx, "task-1", 1, 1)
	require.NoError(t, err)
	assert.Len(t, again, 3)
	assert.Equal(t, replay2, again)
}
