package agent

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/store"
)

// AC-06: clear advances the session generation and voids pending proposal
// authorizations along with the task content.
func TestTaskServiceClearVoidsPendingProposals(t *testing.T) {
	env := newProposalTestEnv(t)
	a := env.agent
	ctx := context.Background()
	channel, generation := a.CurrentProposalSession(ctx, "user-a")
	_, err := a.ensureProposals().Create(ctx, "user-a", proposalMeta{
		SessionGeneration: generationPtr(0),
		Channel:           channel, ObjectType: "strategy", ObjectID: "strat-a1", ObjectVersion: 1,
		ToolName: "manage_strategy", ArgsJSON: `{"action":"update","strategy_id":"strat-a1"}`, Lang: "zh",
	}, ActionProposal{
		ActionKind: ProposalActionStrategyUpdate, Title: "Pending", Summary: "Pending",
		Options: defaultConfirmCancelOptions("zh", "primary"),
	})
	require.NoError(t, err)
	_, pending := a.ensureProposals().LatestPendingForUser(ctx, "user-a", channel, generation)
	require.True(t, pending)

	svc := NewTaskService(a, slog.Default())
	result, err := svc.Clear(ctx, "user-a", 0)
	require.NoError(t, err)
	assert.Equal(t, int64(1), result.Generation)
	_, pending = a.ensureProposals().LatestPendingForUser(ctx, "user-a", channel, generation)
	assert.False(t, pending, "clear must supersede the old generation's pending cards")
	_, pending = a.ensureProposals().LatestPendingForUser(ctx, "user-a", channel, result.Generation)
	assert.False(t, pending, "clear must void pending proposal authorizations")
}

func TestTaskRunnerSweepExpiresOverdueWithoutRequest(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "task-sweep.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tasks := st.AgentTask()
	ctx := context.Background()

	task, created, err := tasks.CreateTask(ctx, store.CreateAgentTaskRequest{
		ID: "task-sweep", UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-sweep", RequestDigest: "digest-sweep", Role: store.AgentTaskRoleAssistant,
		InputJSON: `{"message":"hello"}`, Deadline: time.Now().Add(-time.Minute).UTC(),
	})
	require.NoError(t, err)
	require.True(t, created)
	_, err = tasks.MarkRunning(ctx, task.ID)
	require.NoError(t, err)

	runner := NewTaskRunner(st, tasks, slog.Default())
	runner.sweepEvery = 10 * time.Millisecond
	runner.Start()
	t.Cleanup(runner.Stop)

	require.Eventually(t, func() bool {
		got, err := tasks.GetTask(ctx, task.ID)
		return err == nil && got.Status == store.AgentTaskInterrupted &&
			got.TerminalReason == store.AgentTaskReasonDeadline
	}, 2*time.Second, 10*time.Millisecond, "the sweep must expire a past-deadline task without any request")
}

type stubTerminalNoEventsSubmitter struct {
	task harness.Task
}

func (s *stubTerminalNoEventsSubmitter) SubmitTask(context.Context, harness.AcceptRequest) (harness.Acceptance, error) {
	return harness.Acceptance{}, nil
}
func (s *stubTerminalNoEventsSubmitter) CancelTask(context.Context, harness.CancelRequest) (harness.CancelResult, error) {
	return harness.CancelResult{}, nil
}
func (s *stubTerminalNoEventsSubmitter) TaskStatus(context.Context, string) (harness.Task, error) {
	return s.task, nil
}
func (s *stubTerminalNoEventsSubmitter) FetchEvents(context.Context, string, int, int64) ([]harness.Event, error) {
	return nil, nil
}
func (s *stubTerminalNoEventsSubmitter) AckEvents(context.Context, string, int, []int64) (int64, error) {
	return 0, nil
}

func TestTaskRunnerExpireOverdueSettlesTerminalHarnessWithoutEvents(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "task-r1c-settle.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	tasks := st.AgentTask()
	ctx := context.Background()

	base := time.Now().UTC().Add(-10 * time.Minute)
	deadline := base.Add(5 * time.Minute)
	task, created, err := tasks.CreateTask(ctx, store.CreateAgentTaskRequest{
		ID: "task-r1c-empty", UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-r1c-empty", RequestDigest: "d-r1c-empty", Role: store.AgentTaskRoleAssistant,
		InputJSON: `{"message":"hi"}`, Deadline: deadline,
	})
	require.NoError(t, err)
	require.True(t, created)
	_, err = tasks.MarkRunning(ctx, task.ID)
	require.NoError(t, err)

	runner := NewTaskRunner(st, tasks, slog.Default())
	runner.submitter = &stubTerminalNoEventsSubmitter{
		task: harness.Task{
			ID:                task.ID,
			TerminalState:     harness.TaskCompleted,
			TerminalCommitted: base.Add(2 * time.Minute),
		},
	}

	runner.RunOnce(ctx)

	got, err := tasks.GetTask(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, store.AgentTaskCompleted, got.Status, "terminal Harness with no pending events must settle instead of staying running forever")
	require.NotNil(t, got.TerminalCommittedAt)
}
