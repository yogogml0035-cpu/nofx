package trader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/kernel"
	"nofx/mcp"
	"nofx/store"
)

func TestRunGridCycleAuditsAcceptedTaskWithZeroUpstreamAcceptsAsNotSent(t *testing.T) {
	type seed struct {
		name      string
		status    harness.TaskStatus
		terminal  harness.TaskStatus
		reason    string
		deadline  time.Time
		completed time.Time
		wantStop  string
	}
	now := time.Now().UTC()
	cases := []seed{
		{
			name:   "deadline_exceeded after acceptance",
			status: harness.TaskInterrupted, terminal: harness.TaskInterrupted,
			reason: "deadline_exceeded", deadline: now.Add(-time.Second), completed: now,
			wantStop: "wall_timeout",
		},
		{
			name:   "budget exhausted before first model call",
			status: harness.TaskFailed, terminal: harness.TaskFailed,
			reason: "budget_exhausted:max_rounds", deadline: now.Add(time.Minute), completed: now,
			wantStop: "max_rounds",
		},
		{
			name:   "accepted task past deadline without terminal commit",
			status: harness.TaskAccepted, deadline: now.Add(-time.Second),
			wantStop: "wall_timeout",
		},
		{
			name:   "completed task with zero upstream accepts",
			status: harness.TaskCompleted, terminal: harness.TaskCompleted,
			deadline: now.Add(time.Minute), completed: now,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolateGridCycle(t)
			stub := newGridExecutionStub(t)
			at, st := newGridExecutionTestTrader(t, stub)
			fake := newFakeGridHarnessSubmitter()
			at.harnessClient = fake
			input := gridAuditTaskInput(t, at)
			task := seedGridAuditTask(t, fake, input, tc.status, tc.terminal, tc.reason, tc.deadline, tc.completed, 0)

			require.NoError(t, at.RunGridCycle())
			assert.Empty(t, fake.submits, "recovery must reuse the accepted task")
			assert.Empty(t, stub.placeRequests)
			records, err := st.Decision().GetLatestRecords(at.id, 1)
			require.NoError(t, err)
			require.Len(t, records, 1)
			require.NotNil(t, records[0].HarnessSummary)
			require.NotNil(t, records[0].MarketReference)
			assert.Equal(t, task.ID, records[0].HarnessSummary.TaskID)
			assert.Zero(t, records[0].HarnessSummary.UpstreamAccepts)
			assert.Zero(t, records[0].HarnessSummary.Rounds)
			assert.Equal(t, tc.wantStop, records[0].HarnessSummary.BudgetStopReason)
			assert.Equal(t, store.MarketRequestNotSent, records[0].MarketReference.RequestStatus,
				"a task with zero upstream accepts must be audited not_sent")
			assert.NotEqual(t, "ok", records[0].MarketReference.Receipt)
			assert.Contains(t, records[0].MarketReference.Receipt, "not sent")
			t.Logf("upstream_accepts=%d rounds=%d request_status=%s receipt=%q stop=%s",
				records[0].HarnessSummary.UpstreamAccepts,
				records[0].HarnessSummary.Rounds,
				records[0].MarketReference.RequestStatus,
				records[0].MarketReference.Receipt,
				records[0].HarnessSummary.BudgetStopReason)
		})
	}
}

func TestGridReferenceAuditRequestStatusMapping(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, _ := newGridExecutionTestTrader(t, stub)
	now := time.Now().UTC()
	cases := []struct {
		name        string
		summary     *store.HarnessRunSummary
		callErr     error
		wantStatus  string
		wantReceipt string
	}{
		{
			name: "upstream accepted",
			summary: &store.HarnessRunSummary{
				TaskID: "task-accepted", UpstreamAccepts: 1, TaskCompletedAt: now,
			},
			wantStatus:  store.MarketRequestSent,
			wantReceipt: "ok",
		},
		{
			name: "upstream accepted with later error remains sent",
			summary: &store.HarnessRunSummary{
				TaskID: "task-accepted-err", UpstreamAccepts: 1, TaskCompletedAt: now,
			},
			callErr:     errors.New("second round lost"),
			wantStatus:  store.MarketRequestSent,
			wantReceipt: "ok",
		},
		{
			name: "accepted task with unknown receipt is receipt_unknown",
			summary: &store.HarnessRunSummary{
				TaskID: "task-accepted-no-receipt", UpstreamAccepts: 0, TaskCompletedAt: now,
			},
			callErr:     errors.New("upstream response lost"),
			wantStatus:  store.MarketRequestReceiptUnknown,
			wantReceipt: "unknown: upstream response lost",
		},
		{
			name: "zero upstream accepts after completion without error is not_sent",
			summary: &store.HarnessRunSummary{
				TaskID: "task-accepted-completed-zero", UpstreamAccepts: 0, TaskCompletedAt: now,
			},
			wantStatus:  store.MarketRequestNotSent,
			wantReceipt: "not sent",
		},
		{
			name: "zero upstream accepts without completion is not_sent",
			summary: &store.HarnessRunSummary{
				TaskID: "task-accepted-incomplete", UpstreamAccepts: 0,
			},
			wantStatus:  store.MarketRequestNotSent,
			wantReceipt: "not sent",
		},
		{
			name:        "legacy direct call without error is not_sent",
			summary:     &store.HarnessRunSummary{},
			wantStatus:  store.MarketRequestNotSent,
			wantReceipt: "not sent",
		},
		{
			name:        "legacy direct call pre-send failure is not_sent",
			summary:     &store.HarnessRunSummary{},
			callErr:     fmt.Errorf("dial blocked: %w", mcp.ErrRequestNotSent),
			wantStatus:  store.MarketRequestNotSent,
			wantReceipt: "not sent: dial blocked",
		},
		{
			name:        "legacy direct call unknown receipt is receipt_unknown",
			summary:     &store.HarnessRunSummary{},
			callErr:     errors.New("upstream reset"),
			wantStatus:  store.MarketRequestReceiptUnknown,
			wantReceipt: "unknown: upstream reset",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			audit := at.gridReferenceAudit(nil, &kernel.FullDecision{HarnessSummary: tc.summary}, tc.callErr)
			require.NotNil(t, audit)
			assert.Equal(t, tc.wantStatus, audit.RequestStatus)
			assert.Contains(t, audit.Receipt, tc.wantReceipt)
			if tc.wantStatus != store.MarketRequestSent {
				assert.NotEqual(t, "ok", audit.Receipt)
			}
		})
	}
}

func TestGridDecisionLoopStaleObjectPreservesUpstreamAccepts(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name        string
		accepts     int
		wantStatus  string
		wantReceipt string
	}{
		{
			name:        "previously accepted task stays sent",
			accepts:     1,
			wantStatus:  store.MarketRequestSent,
			wantReceipt: "ok",
		},
		{
			name:        "unsent task stays not_sent",
			accepts:     0,
			wantStatus:  store.MarketRequestNotSent,
			wantReceipt: "not sent",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := newGridExecutionStub(t)
			at, _ := newGridExecutionTestTrader(t, stub)
			fake := newFakeGridHarnessSubmitter()
			input := gridAuditTaskInput(t, at)
			task := seedGridAuditTask(
				t, fake, input, harness.TaskCompleted, harness.TaskCompleted,
				"", now.Add(time.Minute), now, tc.accepts,
			)
			at.gridState.Levels[0].Price = 101

			state := &gridCycleState{cycle: 1}
			loop := &gridDecisionLoop{at: at, client: fake, state: state}
			res, err := loop.Run(context.Background(), harness.LoopConfig{Budget: harness.RoleGridBudget()})
			require.NoError(t, err)
			assert.Empty(t, fake.submits)
			assert.Equal(t, "stale_object", res.BudgetStopReason)
			assert.Equal(t, "grid object changed since task acceptance", state.staleReason)
			assert.Equal(t, task.ID, res.TaskID)
			assert.Equal(t, task.ConnectionID, res.ConnectionID)
			assert.Equal(t, tc.accepts, res.UpstreamAccepts)

			outcome := kernel.ConsumeGridHarnessResult(nil, res, nil, at.config.StrategyConfig.GridConfig)
			audit := at.gridReferenceAudit(nil, outcome.FullDecision(), nil)
			require.NotNil(t, audit)
			assert.Equal(t, tc.wantStatus, audit.RequestStatus)
			assert.Equal(t, tc.wantReceipt, audit.Receipt)
		})
	}
}

func gridAuditTaskInput(t *testing.T, at *AutoTrader) harness.GridTaskInput {
	t.Helper()
	digest, err := at.gridObjectDigest()
	require.NoError(t, err)
	evidence, err := json.Marshal(kernel.NewGridMarketEvidence(
		nil, &kernel.MarketReferenceSummary{Selection: []string{}},
	))
	require.NoError(t, err)
	return harness.GridTaskInput{
		Messages: []mcp.Message{
			mcp.NewSystemMessage("grid system"), mcp.NewUserMessage("grid user"),
		},
		ToolChoice: "auto", TraderID: at.id,
		CycleKey: harness.GridTaskID(at.id, at.RunBatchID(), 1),
		RunID:    at.RunBatchID(), CycleNumber: 1, ModelRevision: at.ModelRevision(),
		PromptInputTokens: 1, PromptOutputBudget: 1000,
		ObjectDigest: digest, Evidence: evidence,
	}
}

func seedGridAuditTask(
	t *testing.T,
	fake *fakeGridHarnessSubmitter,
	input harness.GridTaskInput,
	status, terminal harness.TaskStatus,
	reason string,
	deadline, completed time.Time,
	accepts int,
) harness.Task {
	t.Helper()
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	digest, err := harness.GridTaskDigest(input)
	require.NoError(t, err)
	acceptedAt := deadline.Add(-200 * time.Millisecond)
	if acceptedAt.After(completed) && !completed.IsZero() {
		acceptedAt = completed.Add(-200 * time.Millisecond)
	}
	updatedAt := completed
	if updatedAt.IsZero() {
		updatedAt = acceptedAt
	}
	task := harness.Task{
		ID: input.CycleKey, Attempt: 1, Digest: digest, Role: harness.RoleGrid,
		Input: raw, Budget: harness.RoleGridBudget(), Deadline: deadline,
		Status: status, TerminalState: terminal, TerminalCommitted: completed,
		ConnectionID: "conn-audit-zero", UpstreamAccepts: accepts,
		CreatedAt: acceptedAt, UpdatedAt: updatedAt,
	}
	events := []harness.Event{{
		TaskID: task.ID, Attempt: 1, Seq: 1, Type: "task_accepted",
		Payload: json.RawMessage(`{"attempt":1,"status":"accepted"}`), CreatedAt: acceptedAt,
	}}
	if terminal != "" {
		payload, err := json.Marshal(map[string]any{
			"state": string(terminal), "reason": reason, "content": "",
		})
		require.NoError(t, err)
		events = append(events, harness.Event{
			TaskID: task.ID, Attempt: 1, Seq: 2, Type: harness.EventTerminal,
			Payload: payload, CreatedAt: completed,
		})
	}
	fake.mu.Lock()
	fake.tasks[task.ID] = task
	fake.events[task.ID] = events
	fake.mu.Unlock()
	return task
}
