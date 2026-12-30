package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/mcp"
	"nofx/store"
	"nofx/trader"
)

type fakeAssistantCaller struct {
	mu      sync.Mutex
	calls   int
	lastReq *mcp.Request
	steps   []*mcp.LLMResponse
}

func (c *fakeAssistantCaller) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastReq = req
	if c.calls >= len(c.steps) {
		return &mcp.LLMResponse{Content: "done"}, nil
	}
	r := c.steps[c.calls]
	c.calls++
	return r, nil
}

type fakeAssistantBackend struct {
	ag    *Agent
	creds int
	tools int
}

func (b *fakeAssistantBackend) ExecuteTool(ctx context.Context, _ harness.TaskRole, req harness.ToolRequest) (harness.ToolResult, error) {
	b.tools++
	return b.ag.ExecuteHarnessAssistantTool(ctx, req)
}

func (b *fakeAssistantBackend) IssueCredential(ctx context.Context, _ harness.TaskRole, req harness.CredentialRequest) (harness.Credential, error) {
	b.creds++
	return b.ag.IssueHarnessAssistantCredential(ctx, req)
}

func (b *fakeAssistantBackend) ReturnEvent(context.Context, harness.TaskRole, harness.Event) error {
	return nil
}

type inProcessWebHarness struct {
	svc    *harness.Service
	store  *harness.Store
	runner *harness.TaskRunner
}

func (s *inProcessWebHarness) SubmitTask(ctx context.Context, req harness.AcceptRequest) (harness.Acceptance, error) {
	return s.svc.Accept(ctx, req)
}

func (s *inProcessWebHarness) CancelTask(ctx context.Context, req harness.CancelRequest) (harness.CancelResult, error) {
	return s.svc.Cancel(ctx, req)
}

func (s *inProcessWebHarness) TaskStatus(ctx context.Context, taskID string) (harness.Task, error) {
	return s.svc.Status(ctx, taskID)
}

func (s *inProcessWebHarness) FetchEvents(ctx context.Context, taskID string, attempt int, after int64) ([]harness.Event, error) {
	return s.svc.PendingEvents(ctx, taskID, attempt, after)
}

func (s *inProcessWebHarness) AckEvents(ctx context.Context, taskID string, attempt int, seqs []int64) (int64, error) {
	acked, err := s.svc.AckEvents(ctx, taskID, attempt, seqs)
	if err != nil {
		return 0, err
	}
	var maxSeq int64
	for _, seq := range seqs {
		if seq > maxSeq {
			maxSeq = seq
		}
	}
	_, _ = s.svc.PruneAckedEvents(ctx, taskID, attempt, maxSeq)
	return acked, nil
}

func TestAssistantHarnessEndToEndWebFlow(t *testing.T) {
	env := newProposalTestEnv(t)
	ag := env.agent
	st := ag.store
	ctx := context.Background()

	// Configure a standard built-in OpenAI model with empty URL/model and high reasoning effort.
	require.NoError(t, st.AIModel().Create("user-a", "m-web", "OpenAI Default", "openai", true, "sk-web-model-key", ""))
	require.NoError(t, st.AIModel().UpdateWithNameAndCapability(
		"user-a", "m-web", "OpenAI Default", true, "sk-web-model-key", "", "", "high", store.ModelCapabilityUpdate{},
	))
	model, err := st.AIModel().GetOwned("user-a", "m-web")
	require.NoError(t, err)
	require.Equal(t, trader.ModelRevisionOf(model), modelRevision(model))

	hStore, err := harness.OpenStore(filepath.Join(t.TempDir(), "web-harness.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = hStore.Close() })

	caller := &fakeAssistantCaller{steps: []*mcp.LLMResponse{
		{
			ToolCalls: []mcp.ToolCall{{
				ID: "c1", Type: "function",
				Function: mcp.ToolCallFunction{Name: "get_strategies", Arguments: `{}`},
			}},
		},
		{
			Content: "I checked your strategies and drafted nothing yet.",
		},
	}}
	backend := &fakeAssistantBackend{ag: ag}
	hSvc, err := harness.NewService(harness.ServiceConfig{
		Store:        hStore,
		Caller:       caller,
		Backend:      backend,
		BudgetPolicy: harness.AssistantBudgetPolicy{},
		AllowedRoles: map[harness.TaskRole]bool{harness.RoleAssistant: true},
	})
	require.NoError(t, err)
	sub := &inProcessWebHarness{
		svc: hSvc, store: hStore,
		runner: harness.NewAssistantTaskRunner(hSvc, hStore, 10*time.Millisecond),
	}

	taskSvc := NewTaskService(ag, slog.Default())
	taskSvc.runner.Stop()
	taskSvc.SetSubmitter(sub)

	res, err := taskSvc.Create(ctx, "user-a", CreateTaskRequest{
		RequestID: "req-e2e-1", Message: "List my strategies", Lang: "en",
		ModelID: "m-web", SessionVersion: 0,
	})
	require.NoError(t, err)
	require.True(t, res.Created)

	// Run 1: submit task to Harness (Create also kicks async RunOnce, so wait until Harness accepts).
	taskSvc.RunOnce(ctx)
	require.Eventually(t, func() bool {
		_, err := sub.svc.Status(ctx, res.Task.ID)
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	// Verify credential issuer resolves defaults & preserves high reasoning effort.
	cred, err := ag.IssueHarnessAssistantCredential(ctx, harness.CredentialRequest{TaskID: res.Task.ID, Attempt: 1})
	require.NoError(t, err)
	require.NoError(t, harness.ValidateCredential(cred))
	assert.Equal(t, "high", cred.ReasoningEffort)
	assert.Equal(t, "https://api.openai.com/v1", cred.BaseURL)
	assert.NotEmpty(t, cred.Model)

	// Run Harness RoleAssistant runner -> executes get_strategies tool via backend and commits terminal.
	require.NoError(t, sub.runner.RunOnce(ctx))
	require.Equal(t, 1, backend.tools)
	require.Equal(t, 2, caller.calls)
	require.NotNil(t, caller.lastReq)

	// Verify tool output and system prompt reached the model call.
	var sawToolResult bool
	for _, msg := range caller.lastReq.Messages {
		if msg.Role == "tool" && msg.ToolCallID == "c1" {
			sawToolResult = true
		}
	}
	assert.True(t, sawToolResult)

	// Run 2: relay Harness events into agent_task_events, ack/prune Harness, commit terminal and history.
	taskSvc.RunOnce(ctx)
	stored, err := taskSvc.Tasks().GetTask(ctx, res.Task.ID)
	require.NoError(t, err)
	assert.Equal(t, store.AgentTaskCompleted, stored.Status)
	assert.Contains(t, stored.SnapshotJSON, "I checked your strategies")

	pending, err := hStore.PendingEvents(ctx, res.Task.ID, 1, 0)
	require.NoError(t, err)
	assert.Empty(t, pending, "acked Harness events must be pruned after backend DB commit")

	hist := ag.history.Get(SessionUserIDFromKey("user-a"))
	require.Len(t, hist, 2)
	assert.Equal(t, "List my strategies", hist[0].Content)
	assert.Contains(t, hist[1].Content, "I checked your strategies")

	// Credential mismatch on edited model revision must fail closed.
	require.NoError(t, st.AIModel().UpdateWithNameAndCapability(
		"user-a", "m-web", "OpenAI Default", true, "sk-rotated-key", "", "", "low", store.ModelCapabilityUpdate{},
	))
	_, err = ag.IssueHarnessAssistantCredential(ctx, harness.CredentialRequest{TaskID: res.Task.ID, Attempt: 1})
	require.Error(t, err)
}

func TestAssistantHarnessActionProposalEventAndR1cDelivery(t *testing.T) {
	env := newProposalTestEnv(t)
	ag := env.agent
	ctx := context.Background()

	require.NoError(t, ag.store.AIModel().Create("user-a", "m-prop", "DS", "deepseek", true, "sk-prop-key", ""))
	taskSvc := NewTaskService(ag, slog.Default())
	taskSvc.runner.Stop()

	res, err := taskSvc.Create(ctx, "user-a", CreateTaskRequest{
		RequestID: "req-prop-1", Message: "Update my strategy", Lang: "en",
		ModelID: "m-prop", SessionVersion: 0,
	})
	require.NoError(t, err)
	_, err = taskSvc.Tasks().MarkRunning(ctx, res.Task.ID)
	require.NoError(t, err)

	// Calling manage_strategy:update via ExecuteHarnessAssistantTool emits action_proposal into agent_task_events.
	toolRes, err := ag.ExecuteHarnessAssistantTool(ctx, harness.ToolRequest{
		TaskID: res.Task.ID, Attempt: 1, CallID: "call-prop", Name: "manage_strategy",
		Params: json.RawMessage(`{"action":"update","strategy_id":"strat-a1","description":"updated via harness"}`),
	})
	require.NoError(t, err)
	assert.True(t, toolRes.OK)
	events, err := taskSvc.Tasks().ListTaskEvents(ctx, "user-a", store.AgentTaskChannelWeb, res.Task.ID, 0, 50)
	require.NoError(t, err)
	var sawProposal bool
	for _, ev := range events {
		if ev.Type == StreamEventActionProposal {
			sawProposal = true
		}
	}
	assert.True(t, sawProposal, "expected action_proposal event in agent_task_events, got %+v", events)
}
