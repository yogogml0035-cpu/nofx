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

func testBudget() Budget {
	return Budget{MaxRounds: 4, MaxToolCalls: 8, MaxTotalTokens: 96000, WallTimeout: 180 * time.Second}
}

func TestProtocolVersionMismatchIsRejectedAndRecordedWithoutCascade(t *testing.T) {
	st, err := OpenStore(filepath.Join(t.TempDir(), "harness.db"))
	require.NoError(t, err)
	defer st.Close()

	seeded, _, err := st.AcceptTask(context.Background(), Task{
		ID: "task-ok", Attempt: 1, Digest: "digest-ok", Role: RoleTrader,
		Input: json.RawMessage(`{}`), Budget: testBudget(),
		Deadline: time.Now().Add(time.Hour), Status: TaskAccepted,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	})
	require.NoError(t, err)
	require.Equal(t, "task-ok", seeded.ID)

	env := Envelope{
		Version: "2", Type: MsgTaskAccept, TaskID: "task-bad", Attempt: 1,
		From: ServiceBackend, To: ServiceHarness, Role: RoleTrader,
		Timestamp: time.Now().UTC(),
	}
	err = env.Validate(BackendToHarness)
	require.Error(t, err)
	var pe *ProtocolError
	require.ErrorAs(t, err, &pe)
	assert.Equal(t, "VERSION_MISMATCH", pe.Code)
	assert.Equal(t, ProtocolVersion, pe.Supported)
	assert.Equal(t, "2", pe.Got)
	assert.True(t, pe.Recoverable)

	require.NoError(t, st.RecordProtocolReject(context.Background(), ProtocolReject{
		Version: "2", Supported: ProtocolVersion, TaskID: "task-bad",
		FromRole: ServiceBackend, MessageType: MsgTaskAccept, Reason: pe.Message,
		Recoverable: true, CreatedAt: time.Now().UTC(),
	}))
	rejects, err := st.ListProtocolRejects(context.Background())
	require.NoError(t, err)
	require.Len(t, rejects, 1)
	assert.Equal(t, "task-bad", rejects[0].TaskID)
	assert.True(t, rejects[0].Recoverable)

	got, err := st.GetTask(context.Background(), "task-ok")
	require.NoError(t, err)
	assert.Equal(t, TaskAccepted, got.Status, "a rejected frame must not disturb an unrelated task")
}
