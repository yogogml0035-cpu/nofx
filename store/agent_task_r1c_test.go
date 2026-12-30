package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// R1c: an answer completed before the task deadline and delivered after the
// deadline must still commit for an un-cleared, un-cancelled session using the
// original Harness completion timestamp.
func TestAgentTaskR1cLatePreDeadlineCompletionAndRetentionSweep(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "r1c.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tasks := st.AgentTask()
	ctx := context.Background()

	base := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	deadline := base.Add(10 * time.Minute)
	completedAt := base.Add(8 * time.Minute)
	deliveredAt := base.Add(12 * time.Minute) // after deadline!

	tasks.now = func() time.Time { return base }
	_, created, err := tasks.CreateTask(ctx, CreateAgentTaskRequest{
		ID: "task-r1c", UserID: "user-a", Channel: AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-r1c", RequestDigest: "d-r1c", Role: AgentTaskRoleAssistant,
		ModelID: "m1", InputJSON: `{"message":"hi"}`, Deadline: deadline,
	})
	require.NoError(t, err)
	require.True(t, created)
	ok, err := tasks.MarkRunning(ctx, "task-r1c")
	require.NoError(t, err)
	require.True(t, ok)

	// Deliver pre-deadline delta and terminal after deadline passed.
	tasks.now = func() time.Time { return deliveredAt }
	_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: "task-r1c", Attempt: 1, SourceSeq: 1, Type: AgentTaskEventTypeDelta,
		Payload: `{"text":"completed before deadline"}`, CompletedAt: completedAt,
	})
	require.NoError(t, err)
	_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: "task-r1c", Attempt: 1, SourceSeq: 2, Type: "terminal",
		Payload: `{"state":"completed"}`, CompletedAt: completedAt,
	})
	require.NoError(t, err)

	got, err := tasks.GetTask(ctx, "task-r1c")
	require.NoError(t, err)
	assert.Equal(t, AgentTaskCompleted, got.Status)
	require.NotNil(t, got.TerminalCommittedAt)
	assert.Equal(t, completedAt.UTC(), got.TerminalCommittedAt.UTC())
	assert.Contains(t, got.SnapshotJSON, "completed before deadline")

	// Still-running task past deadline with NO pre-deadline completion seals deadline_exceeded.
	tasks.now = func() time.Time { return base }
	_, _, err = tasks.CreateTask(ctx, CreateAgentTaskRequest{
		ID: "task-late", UserID: "user-a", Channel: AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-late", RequestDigest: "d-late", Role: AgentTaskRoleAssistant,
		ModelID: "m1", InputJSON: `{"message":"late"}`, Deadline: deadline,
	})
	require.NoError(t, err)
	_, err = tasks.MarkRunning(ctx, "task-late")
	require.NoError(t, err)

	tasks.now = func() time.Time { return deliveredAt }
	_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: "task-late", Attempt: 1, SourceSeq: 1, Type: "terminal",
		Payload: `{"state":"completed"}`, CompletedAt: deliveredAt,
	})
	require.ErrorIs(t, err, ErrAgentTaskDeadline)
	late, err := tasks.GetTask(ctx, "task-late")
	require.NoError(t, err)
	assert.Equal(t, AgentTaskInterrupted, late.Status)
	assert.Equal(t, AgentTaskReasonDeadline, late.TerminalReason)

	// 24h post-terminal retention sweep clears snapshot_json while keeping dedup row.
	tasks.now = func() time.Time { return completedAt.Add(24*time.Hour + time.Minute) }
	_, clearedSnaps, err := tasks.SweepRetention(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), clearedSnaps, "only task-r1c completed >24h ago; task-late sealed at deliveredAt is still <24h")
	afterSweep, err := tasks.GetTask(ctx, "task-r1c")
	require.NoError(t, err)
	assert.Empty(t, afterSweep.SnapshotJSON)
	assert.Equal(t, "req-r1c", afterSweep.RequestID)
	assert.Equal(t, AgentTaskCompleted, afterSweep.Status)
	stillFresh, err := tasks.GetTask(ctx, "task-late")
	require.NoError(t, err)
	assert.NotEmpty(t, stillFresh.SnapshotJSON)

	tasks.now = func() time.Time { return deliveredAt.Add(24*time.Hour + time.Minute) }
	_, clearedSnaps, err = tasks.SweepRetention(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), clearedSnaps)
	lateAfterSweep, err := tasks.GetTask(ctx, "task-late")
	require.NoError(t, err)
	assert.Empty(t, lateAfterSweep.SnapshotJSON)
}

func TestAgentTaskR1cRejectsCompletedAtBeforeCreatedAt(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "r1c-lower.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tasks := st.AgentTask()
	ctx := context.Background()

	base := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	deadline := base.Add(10 * time.Minute)
	beforeCreated := base.Add(-24 * time.Hour)
	deliveredAt := base.Add(12 * time.Minute)

	// 1) Past deadline, bogus CompletedAt before CreatedAt must NOT trigger R1c grace.
	tasks.now = func() time.Time { return base }
	_, _, err = tasks.CreateTask(ctx, CreateAgentTaskRequest{
		ID: "task-bogus-late", UserID: "user-a", Channel: AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-bogus-late", RequestDigest: "d-bogus-late", Role: AgentTaskRoleAssistant,
		ModelID: "m1", InputJSON: `{"message":"bogus"}`, Deadline: deadline,
	})
	require.NoError(t, err)
	_, err = tasks.MarkRunning(ctx, "task-bogus-late")
	require.NoError(t, err)

	tasks.now = func() time.Time { return deliveredAt }
	_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: "task-bogus-late", Attempt: 1, SourceSeq: 1, Type: "terminal",
		Payload: `{"state":"completed"}`, CompletedAt: beforeCreated,
	})
	require.ErrorIs(t, err, ErrAgentTaskDeadline)
	gotLate, err := tasks.GetTask(ctx, "task-bogus-late")
	require.NoError(t, err)
	assert.Equal(t, AgentTaskInterrupted, gotLate.Status)
	assert.Equal(t, AgentTaskReasonDeadline, gotLate.TerminalReason)

	// 2) Before deadline, bogus CompletedAt before CreatedAt must be ignored so
	// snapshot_at and dedup_until are never pushed into the past.
	tasks.now = func() time.Time { return base }
	_, _, err = tasks.CreateTask(ctx, CreateAgentTaskRequest{
		ID: "task-bogus-early", UserID: "user-a", Channel: AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-bogus-early", RequestDigest: "d-bogus-early", Role: AgentTaskRoleAssistant,
		ModelID: "m1", InputJSON: `{"message":"early"}`, Deadline: deadline,
	})
	require.NoError(t, err)
	_, err = tasks.MarkRunning(ctx, "task-bogus-early")
	require.NoError(t, err)

	commitAt := base.Add(2 * time.Minute)
	tasks.now = func() time.Time { return commitAt }
	_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: "task-bogus-early", Attempt: 1, SourceSeq: 1, Type: "terminal",
		Payload: `{"state":"completed"}`, CompletedAt: beforeCreated,
	})
	require.NoError(t, err)
	gotEarly, err := tasks.GetTask(ctx, "task-bogus-early")
	require.NoError(t, err)
	require.NotNil(t, gotEarly.SnapshotAt)
	assert.False(t, gotEarly.SnapshotAt.Before(commitAt), "snapshot_at must not be backdated before CreatedAt/now")
	require.NotNil(t, gotEarly.DedupUntil)
	assert.False(t, gotEarly.DedupUntil.Before(commitAt.Add(AgentTaskDedupWindow)), "dedup_until must not expire prematurely")
}
