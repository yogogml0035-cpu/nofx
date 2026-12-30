package store

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newAgentTaskTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent-task.db")
	st, err := New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st, path
}

func agentTaskCreateRequest(id, userID, requestID, digest string) CreateAgentTaskRequest {
	return CreateAgentTaskRequest{
		ID:                id,
		UserID:            userID,
		Channel:           AgentTaskChannelWeb,
		SessionGeneration: 0,
		RequestID:         requestID,
		RequestDigest:     digest,
		Role:              AgentTaskRoleAssistant,
		ModelID:           "model-a",
		ModelRevision:     "rev-1",
		InputJSON:         `{"message":"hello"}`,
		Deadline:          time.Now().Add(AgentTaskTimeout).UTC(),
	}
}

func TestAgentTaskCreateIsIdempotentAndRejectsPayloadConflict(t *testing.T) {
	st, path := newAgentTaskTestStore(t)
	tasks := st.AgentTask()
	ctx := context.Background()

	req := agentTaskCreateRequest("task-1", "user-a", "req-1", "digest-a")
	first, created, err := tasks.CreateTask(ctx, req)
	require.NoError(t, err)
	require.True(t, created)
	assert.Equal(t, AgentTaskQueued, first.Status)
	assert.Equal(t, "task-1", first.ID)
	assert.Equal(t, int64(0), first.SessionGeneration)

	second, created, err := tasks.CreateTask(ctx, req)
	require.NoError(t, err)
	assert.False(t, created, "the same request_id and payload must return the original task")
	assert.Equal(t, first.ID, second.ID)
	assert.Equal(t, first.RequestDigest, second.RequestDigest)

	conflict := req
	conflict.RequestDigest = "digest-b"
	_, _, err = tasks.CreateTask(ctx, conflict)
	require.ErrorIs(t, err, ErrAgentTaskRequestConflict)

	// A second connection reads the same task back.
	st2, err := New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st2.Close() })
	reread, err := st2.AgentTask().GetTask(ctx, "task-1")
	require.NoError(t, err)
	assert.Equal(t, "req-1", reread.RequestID)
	assert.Equal(t, "digest-a", reread.RequestDigest)
}

func TestAgentTaskConcurrentCreateReturnsOneTask(t *testing.T) {
	st, _ := newAgentTaskTestStore(t)
	tasks := st.AgentTask()
	ctx := context.Background()
	req := agentTaskCreateRequest("task-race", "user-a", "req-race", "digest-race")

	var wg sync.WaitGroup
	var createdCount atomic.Int64
	ids := make(chan string, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			task, created, err := tasks.CreateTask(ctx, req)
			if err != nil {
				t.Errorf("concurrent create: %v", err)
				return
			}
			if created {
				createdCount.Add(1)
			}
			ids <- task.ID
		}()
	}
	wg.Wait()
	close(ids)
	for id := range ids {
		assert.Equal(t, "task-race", id)
	}
	assert.Equal(t, int64(1), createdCount.Load(), "exactly one create may win")
}

func TestAgentTaskStateMachineCommitsOneTerminal(t *testing.T) {
	st, _ := newAgentTaskTestStore(t)
	tasks := st.AgentTask()
	ctx := context.Background()
	task, created, err := tasks.CreateTask(ctx, agentTaskCreateRequest("task-state", "user-a", "req-state", "digest-state"))
	require.NoError(t, err)
	require.True(t, created)

	ok, err := tasks.MarkRunning(ctx, task.ID)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = tasks.MarkRunning(ctx, task.ID)
	require.NoError(t, err)
	assert.False(t, ok, "running may only be entered once")

	// queued -> completed is not a legal transition; only running may complete.
	_, _, err = tasks.CreateTask(ctx, agentTaskCreateRequest("task-queued", "user-a", "req-queued", "digest-queued"))
	require.NoError(t, err)
	blocked, err := tasks.CommitTerminal(ctx, "task-queued", 1, AgentTaskCompleted, "")
	require.NoError(t, err)
	assert.False(t, blocked, "a queued task cannot complete without running")

	ok, err = tasks.CommitTerminal(ctx, task.ID, 1, AgentTaskCompleted, "")
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = tasks.CommitTerminal(ctx, task.ID, 1, AgentTaskFailed, "")
	require.NoError(t, err)
	assert.False(t, ok, "a second terminal state must not take effect")
	ok, err = tasks.CommitTerminal(ctx, task.ID, 1, AgentTaskCompleted, "")
	require.NoError(t, err)
	assert.False(t, ok)

	final, err := tasks.GetTask(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, AgentTaskCompleted, final.Status)
	require.NotNil(t, final.TerminalCommittedAt)
	assert.Equal(t, int64(1), final.LastSeq, "the terminal commit records one snapshot cursor")
	assert.NotEmpty(t, final.SnapshotJSON)
}

func TestAgentTaskCancelMarksBeforeTerminalAndFencesCompletion(t *testing.T) {
	st, _ := newAgentTaskTestStore(t)
	tasks := st.AgentTask()
	ctx := context.Background()
	task, _, err := tasks.CreateTask(ctx, agentTaskCreateRequest("task-cancel", "user-a", "req-cancel", "digest-cancel"))
	require.NoError(t, err)
	_, err = tasks.MarkRunning(ctx, task.ID)
	require.NoError(t, err)

	result, err := tasks.RequestCancel(ctx, "user-a", AgentTaskChannelWeb, task.ID)
	require.NoError(t, err)
	assert.True(t, result.Marked)
	assert.True(t, result.Pending)
	assert.Equal(t, AgentTaskRunning, result.State)

	ok, err := tasks.CommitTerminal(ctx, task.ID, 1, AgentTaskCompleted, "")
	require.NoError(t, err)
	assert.False(t, ok, "a completion after the cancel mark must not take effect")

	ok, err = tasks.SealCancelled(ctx, task.ID, 1, AgentTaskReasonCancelled)
	require.NoError(t, err)
	assert.True(t, ok)

	final, err := tasks.GetTask(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, AgentTaskCancelled, final.Status)
	assert.Equal(t, AgentTaskReasonCancelled, final.TerminalReason)
	assert.True(t, final.CancelRequested)
}

func TestAgentTaskConcurrentCancelReportsPendingTruthfully(t *testing.T) {
	st, _ := newAgentTaskTestStore(t)
	tasks := st.AgentTask()
	ctx := context.Background()

	for i := 0; i < 50; i++ {
		id := fmt.Sprintf("task-cancel-race-%d", i)
		_, created, err := tasks.CreateTask(ctx, agentTaskCreateRequest(id, "user-a", "req-"+id, "digest-"+id))
		require.NoError(t, err)
		require.True(t, created)
		_, err = tasks.MarkRunning(ctx, id)
		require.NoError(t, err)

		start := make(chan struct{})
		results := make(chan CancelAgentTaskResult, 2)
		var wg sync.WaitGroup
		for j := 0; j < 2; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				result, err := tasks.RequestCancel(ctx, "user-a", AgentTaskChannelWeb, id)
				if err != nil {
					t.Errorf("concurrent cancel: %v", err)
					return
				}
				results <- result
			}()
		}
		close(start)
		wg.Wait()
		close(results)

		marked, pending := 0, 0
		for result := range results {
			if result.Marked {
				marked++
			}
			if result.Pending {
				pending++
			}
		}
		assert.Equal(t, 1, marked, "iteration %d: exactly one caller may win the mark", i)
		assert.Equal(t, 2, pending, "iteration %d: both callers must report the still-pending cancel", i)

		task, err := tasks.GetTask(ctx, id)
		require.NoError(t, err)
		assert.True(t, task.CancelRequested, "iteration %d", i)
		assert.Nil(t, task.TerminalCommittedAt, "iteration %d", i)
	}
}

func TestAgentTaskEventSeqIsContiguousAndResendIsIdempotent(t *testing.T) {
	st, _ := newAgentTaskTestStore(t)
	tasks := st.AgentTask()
	ctx := context.Background()
	task, _, err := tasks.CreateTask(ctx, agentTaskCreateRequest("task-events", "user-a", "req-events", "digest-events"))
	require.NoError(t, err)
	_, err = tasks.MarkRunning(ctx, task.ID)
	require.NoError(t, err)

	for i := 1; i <= 5; i++ {
		event, duplicate, err := tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: int64(i), Type: AgentTaskEventTypeDelta,
			Payload: `{"text":"` + string(rune('0'+i)) + `"}`,
		})
		require.NoError(t, err)
		assert.False(t, duplicate)
		assert.Equal(t, int64(i), event.Seq, "the backend assigns contiguous seq")
	}

	resend, duplicate, err := tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: task.ID, Attempt: 1, SourceSeq: 3, Type: AgentTaskEventTypeDelta,
		Payload: `{"text":"3"}`,
	})
	require.NoError(t, err)
	assert.True(t, duplicate, "a Harness resend must not persist twice")
	assert.Equal(t, int64(3), resend.Seq)

	events, err := tasks.ListTaskEvents(ctx, "user-a", AgentTaskChannelWeb, task.ID, 0, 100)
	require.NoError(t, err)
	require.Len(t, events, 5)
	for i, event := range events {
		assert.Equal(t, int64(i+1), event.Seq)
		assert.Equal(t, int64(i+1), event.SourceSeq)
	}
	updated, err := tasks.GetTask(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(5), updated.LastSeq)
	assert.Equal(t, 5, updated.EventCount)
	assert.True(t, updated.EventBytes > 0)

	_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: task.ID, Attempt: 2, SourceSeq: 6, Type: AgentTaskEventTypeDelta, Payload: `{"text":"x"}`,
	})
	require.ErrorIs(t, err, ErrAgentTaskAttemptConflict)
}

func TestAgentTaskConcurrentEventsHaveUniqueSeq(t *testing.T) {
	st, _ := newAgentTaskTestStore(t)
	tasks := st.AgentTask()
	ctx := context.Background()
	task, _, err := tasks.CreateTask(ctx, agentTaskCreateRequest("task-race-events", "user-a", "req-race-events", "digest-race-events"))
	require.NoError(t, err)
	_, err = tasks.MarkRunning(ctx, task.ID)
	require.NoError(t, err)

	var wg sync.WaitGroup
	seqs := make(chan int64, 16)
	for i := 1; i <= 16; i++ {
		wg.Add(1)
		go func(source int64) {
			defer wg.Done()
			event, _, err := tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
				TaskID: task.ID, Attempt: 1, SourceSeq: source, Type: AgentTaskEventTypeDelta,
				Payload: `{"text":"x"}`,
			})
			if err != nil {
				t.Errorf("concurrent append source %d: %v", source, err)
				return
			}
			seqs <- event.Seq
		}(int64(i))
	}
	wg.Wait()
	close(seqs)
	seen := map[int64]bool{}
	for seq := range seqs {
		assert.False(t, seen[seq], "seq %d assigned twice", seq)
		seen[seq] = true
	}
	assert.Len(t, seen, 16)
	updated, err := tasks.GetTask(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(16), updated.LastSeq)
	assert.Equal(t, 16, updated.EventCount)
}

func TestAgentTaskTerminalEventCommitsOnceAndFencesLateEvents(t *testing.T) {
	st, _ := newAgentTaskTestStore(t)
	tasks := st.AgentTask()
	ctx := context.Background()
	task, _, err := tasks.CreateTask(ctx, agentTaskCreateRequest("task-terminal-event", "user-a", "req-terminal-event", "digest-terminal-event"))
	require.NoError(t, err)
	_, err = tasks.MarkRunning(ctx, task.ID)
	require.NoError(t, err)

	_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: task.ID, Attempt: 1, SourceSeq: 1, Type: AgentTaskEventTypeDelta,
		Payload: `{"text":"hello "}`,
	})
	require.NoError(t, err)
	_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: task.ID, Attempt: 1, SourceSeq: 2, Type: AgentTaskEventTypeDelta,
		Payload: `{"text":"world"}`,
	})
	require.NoError(t, err)
	terminal, duplicate, err := tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: task.ID, Attempt: 1, SourceSeq: 3, Type: "terminal",
		Payload: `{"state":"completed"}`,
	})
	require.NoError(t, err)
	assert.False(t, duplicate)
	assert.Equal(t, int64(3), terminal.Seq)

	_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: task.ID, Attempt: 1, SourceSeq: 4, Type: AgentTaskEventTypeDelta,
		Payload: `{"text":"late"}`,
	})
	require.ErrorIs(t, err, ErrAgentTaskTerminal)

	final, err := tasks.GetTask(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, AgentTaskCompleted, final.Status)
	assert.Equal(t, int64(3), final.LastSeq)
	assert.Equal(t, int64(3), final.SnapshotSeq)
	assert.Contains(t, final.SnapshotJSON, `"text":"hello world"`)
	assert.Contains(t, final.SnapshotJSON, `"state":"completed"`)

	// Compression pruned the raw events; the snapshot is the durable copy.
	events, err := tasks.ListTaskEvents(ctx, "user-a", AgentTaskChannelWeb, task.ID, 0, 100)
	require.NoError(t, err)
	assert.Empty(t, events)
}

func TestAgentTaskClearAdvancesGenerationAndBlocksOldEvents(t *testing.T) {
	st, _ := newAgentTaskTestStore(t)
	tasks := st.AgentTask()
	ctx := context.Background()
	task, _, err := tasks.CreateTask(ctx, agentTaskCreateRequest("task-clear", "user-a", "req-clear", "digest-clear"))
	require.NoError(t, err)
	_, err = tasks.MarkRunning(ctx, task.ID)
	require.NoError(t, err)
	_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: task.ID, Attempt: 1, SourceSeq: 1, Type: AgentTaskEventTypeDelta, Payload: `{"text":"old"}`,
	})
	require.NoError(t, err)

	// Long-term preferences are not session content and must survive.
	require.NoError(t, st.SetSystemConfig("agent_preferences_user-a", `[{"key":"lang","value":"zh"}]`))

	result, err := tasks.ClearSession(ctx, "user-a", AgentTaskChannelWeb, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(1), result.Generation)
	assert.Equal(t, int64(1), result.Cancelled)
	assert.GreaterOrEqual(t, result.DeletedEvents, int64(1))

	// The task row survives as audit and dedup credential.
	surviving, err := tasks.GetTaskForUser(ctx, "user-a", AgentTaskChannelWeb, task.ID)
	require.NoError(t, err)
	assert.Equal(t, "req-clear", surviving.RequestID)
	assert.Equal(t, "digest-clear", surviving.RequestDigest)
	assert.Equal(t, AgentTaskCancelled, surviving.Status)
	assert.True(t, surviving.Cleared)
	assert.Empty(t, surviving.SnapshotJSON)

	// Old-generation events cannot publish.
	_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: task.ID, Attempt: 1, SourceSeq: 2, Type: AgentTaskEventTypeDelta, Payload: `{"text":"late"}`,
	})
	require.Error(t, err)

	raw, err := st.GetSystemConfig("agent_preferences_user-a")
	require.NoError(t, err)
	assert.Contains(t, raw, `"lang"`, "long-term preferences survive clear")

	// A new task in the new generation is allowed; a create with the old
	// generation is a stale-generation error at the store boundary.
	_, _, err = tasks.CreateTask(ctx, CreateAgentTaskRequest{
		ID: "task-after-clear", UserID: "user-a", Channel: AgentTaskChannelWeb,
		SessionGeneration: 1, RequestID: "req-after-clear", RequestDigest: "digest-after-clear",
		Role: AgentTaskRoleAssistant, InputJSON: `{}`, Deadline: time.Now().Add(AgentTaskTimeout).UTC(),
	})
	require.NoError(t, err)
	_, _, err = tasks.CreateTask(ctx, CreateAgentTaskRequest{
		ID: "task-stale", UserID: "user-a", Channel: AgentTaskChannelWeb,
		SessionGeneration: 0, RequestID: "req-stale", RequestDigest: "digest-stale",
		Role: AgentTaskRoleAssistant, InputJSON: `{}`, Deadline: time.Now().Add(AgentTaskTimeout).UTC(),
	})
	require.ErrorIs(t, err, ErrAgentTaskStaleGeneration)
}

func TestAgentTaskDeadlineFailsExplicitlyAndRestartDoesNotReset(t *testing.T) {
	st, path := newAgentTaskTestStore(t)
	tasks := st.AgentTask()
	ctx := context.Background()
	past := time.Now().Add(-time.Minute).UTC()
	task, _, err := tasks.CreateTask(ctx, CreateAgentTaskRequest{
		ID: "task-expired", UserID: "user-a", Channel: AgentTaskChannelWeb,
		SessionGeneration: 0, RequestID: "req-expired", RequestDigest: "digest-expired",
		Role: AgentTaskRoleAssistant, InputJSON: `{}`, Deadline: past,
	})
	require.NoError(t, err)
	_, err = tasks.MarkRunning(ctx, task.ID)
	require.NoError(t, err)

	// A new process over the same database sees the same absolute deadline.
	st2, err := New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st2.Close() })
	expired, err := st2.AgentTask().ExpireOverdue(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), expired)

	final, err := st2.AgentTask().GetTask(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, AgentTaskInterrupted, final.Status)
	assert.Equal(t, AgentTaskReasonDeadline, final.TerminalReason)
	assert.Equal(t, past.UTC(), final.DeadlineAt.UTC(), "restart must not reset the deadline")

	_, _, err = st2.AgentTask().AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: task.ID, Attempt: 1, SourceSeq: 1, Type: AgentTaskEventTypeDelta, Payload: `{"text":"late"}`,
	})
	require.ErrorIs(t, err, ErrAgentTaskTerminal)
}

func TestAgentTaskEventRetentionAgeAndBytesFailExplicitly(t *testing.T) {
	t.Run("age", func(t *testing.T) {
		st, _ := newAgentTaskTestStore(t)
		tasks := st.AgentTask()
		ctx := context.Background()
		task, _, err := tasks.CreateTask(ctx, agentTaskCreateRequest("task-age", "user-a", "req-age", "digest-age"))
		require.NoError(t, err)
		_, err = tasks.MarkRunning(ctx, task.ID)
		require.NoError(t, err)
		old := time.Now().Add(-AgentTaskEventMaxAge - time.Hour).UTC()
		require.NoError(t, st.GormDB().Model(&AgentTask{}).Where("id = ?", task.ID).
			Updates(map[string]any{"created_at": old, "deadline_at": time.Now().Add(time.Hour).UTC()}).Error)

		_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: 1, Type: AgentTaskEventTypeDelta, Payload: `{"text":"x"}`,
		})
		require.ErrorIs(t, err, ErrAgentTaskRetention)
		final, err := tasks.GetTask(ctx, task.ID)
		require.NoError(t, err)
		assert.Equal(t, AgentTaskFailed, final.Status)
		assert.Equal(t, AgentTaskReasonRetentionAge, final.TerminalReason)
	})

	t.Run("bytes", func(t *testing.T) {
		st, _ := newAgentTaskTestStore(t)
		tasks := st.AgentTask()
		ctx := context.Background()
		task, _, err := tasks.CreateTask(ctx, agentTaskCreateRequest("task-bytes", "user-a", "req-bytes", "digest-bytes"))
		require.NoError(t, err)
		_, err = tasks.MarkRunning(ctx, task.ID)
		require.NoError(t, err)
		require.NoError(t, st.GormDB().Model(&AgentTask{}).Where("id = ?", task.ID).
			Update("event_bytes", AgentTaskEventMaxBytes-8).Error)

		_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: 1, Type: AgentTaskEventTypeDelta, Payload: `{"text":"too large"}`,
		})
		require.ErrorIs(t, err, ErrAgentTaskRetention)
		final, err := tasks.GetTask(ctx, task.ID)
		require.NoError(t, err)
		assert.Equal(t, AgentTaskFailed, final.Status)
		assert.Equal(t, AgentTaskReasonRetentionBytes, final.TerminalReason)
		assert.Equal(t, 1, final.EventCount, "only the terminal record is kept")
		assert.Equal(t, int64(0), final.EventBytes, "the rejected payload is not buffered")
		assert.NotContains(t, final.SnapshotJSON, "too large")
	})
}

func TestAgentTaskCompressionIsDeterministicAndDedupSurvives(t *testing.T) {
	st, _ := newAgentTaskTestStore(t)
	tasks := st.AgentTask()
	ctx := context.Background()
	task, _, err := tasks.CreateTask(ctx, agentTaskCreateRequest("task-snap", "user-a", "req-snap", "digest-snap"))
	require.NoError(t, err)
	_, err = tasks.MarkRunning(ctx, task.ID)
	require.NoError(t, err)
	for _, ev := range []AppendAgentTaskEvent{
		{TaskID: task.ID, Attempt: 1, SourceSeq: 1, Type: AgentTaskEventTypeDelta, Payload: `{"text":"0."}`},
		{TaskID: task.ID, Attempt: 1, SourceSeq: 2, Type: AgentTaskEventTypeDelta, Payload: `{"text":"0"}`},
		{TaskID: task.ID, Attempt: 1, SourceSeq: 3, Type: AgentTaskEventTypeDelta, Payload: `{"text":"5"}`},
		{TaskID: task.ID, Attempt: 1, SourceSeq: 4, Type: AgentTaskEventTypeDelta, Payload: `{"text":" USDT\n"}`},
		{TaskID: task.ID, Attempt: 1, SourceSeq: 5, Type: "tool_granted", Payload: `{"call_id":"call-1","name":"get_positions"}`},
		{TaskID: task.ID, Attempt: 1, SourceSeq: 6, Type: "tool_result", Payload: `{"call_id":"call-1","ok":true}`},
		{TaskID: task.ID, Attempt: 1, SourceSeq: 7, Type: AgentTaskEventTypeUsage, Payload: `{"prompt_tokens":3,"completion_tokens":4}`},
	} {
		_, _, err := tasks.AppendTaskEvent(ctx, ev)
		require.NoError(t, err)
	}

	events, err := tasks.ListTaskEvents(ctx, "user-a", AgentTaskChannelWeb, task.ID, 0, 100)
	require.NoError(t, err)
	before, _ := tasks.GetTask(ctx, task.ID)
	first := CompressAgentTaskEvents(before, events, AgentTaskCompleted, "")
	second := CompressAgentTaskEvents(before, events, AgentTaskCompleted, "")
	firstJSON, err := json.Marshal(first)
	require.NoError(t, err)
	secondJSON, err := json.Marshal(second)
	require.NoError(t, err)
	assert.JSONEq(t, string(firstJSON), string(secondJSON), "compression must be deterministic")
	assert.Equal(t, "0.05 USDT\n", first.Text, "compression preserves every delta including whitespace")
	assert.Equal(t, 3, first.PromptTokens)
	assert.Equal(t, 4, first.CompletionTokens)
	require.Len(t, first.Tools, 1)
	assert.Equal(t, "get_positions", first.Tools[0].Name)
	require.NotNil(t, first.Tools[0].OK)
	assert.True(t, *first.Tools[0].OK)

	ok, err := tasks.CommitTerminal(ctx, task.ID, 1, AgentTaskCompleted, "")
	require.NoError(t, err)
	require.True(t, ok)

	// The dedup credential survives compression and terminal pruning.
	again, created, err := tasks.CreateTask(ctx, agentTaskCreateRequest("task-snap", "user-a", "req-snap", "digest-snap"))
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, "task-snap", again.ID)
	assert.NotEmpty(t, again.SnapshotJSON)
	assert.Contains(t, again.SnapshotJSON, "0.05 USDT")
	assert.Equal(t, int64(8), again.SnapshotSeq, "seven events plus the terminal record")
}
