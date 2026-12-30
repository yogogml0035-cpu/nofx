package agent

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/mcp"
)

type inProcessHarnessSubmitter struct {
	svc    *harness.Service
	store  *harness.Store
	runner *harness.TaskRunner
	wg     sync.WaitGroup
}

func (s *inProcessHarnessSubmitter) SubmitTask(ctx context.Context, req harness.AcceptRequest) (harness.Acceptance, error) {
	acc, err := s.svc.Accept(ctx, req)
	if err != nil {
		return harness.Acceptance{}, err
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		_ = s.runner.RunOnce(context.Background())
	}()
	return acc, nil
}

func (s *inProcessHarnessSubmitter) CancelTask(ctx context.Context, req harness.CancelRequest) (harness.CancelResult, error) {
	return s.svc.Cancel(ctx, req)
}

func (s *inProcessHarnessSubmitter) TaskStatus(ctx context.Context, taskID string) (harness.Task, error) {
	return s.svc.Status(ctx, taskID)
}

func (s *inProcessHarnessSubmitter) FetchEvents(ctx context.Context, taskID string, attempt int, after int64) ([]harness.Event, error) {
	return s.svc.PendingEvents(ctx, taskID, attempt, after)
}

func (s *inProcessHarnessSubmitter) AckEvents(ctx context.Context, taskID string, attempt int, seqs []int64) (int64, error) {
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

type tgModelCaller struct {
	getLLM func() mcp.AIClient
}

func (c tgModelCaller) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	llm := c.getLLM()
	if llm == nil {
		return &mcp.LLMResponse{Content: "unavailable"}, nil
	}
	return llm.CallWithRequestFull(req)
}

type tgBackendClient struct {
	agent *Agent
}

func (b tgBackendClient) ExecuteTool(ctx context.Context, _ harness.TaskRole, req harness.ToolRequest) (harness.ToolResult, error) {
	return b.agent.ExecuteToolForHarness(ctx, req.TaskID, b.agent.currentLang(), req)
}

func (b tgBackendClient) IssueCredential(context.Context, harness.TaskRole, harness.CredentialRequest) (harness.Credential, error) {
	return harness.Credential{
		Provider: "deepseek", Model: "deepseek-chat", BaseURL: "https://model.invalid/v1",
		APIKey: "sk-test-tg", Protocol: mcp.APIProtocolOpenAIChatCompletions,
		ExpiresAt: time.Now().Add(time.Hour),
	}, nil
}

func (b tgBackendClient) ReturnEvent(context.Context, harness.TaskRole, harness.Event) error {
	return nil
}

func newTestHarnessSubmitter(t *testing.T, a *Agent) TaskSubmitter {
	t.Helper()
	st, err := harness.OpenStore(filepath.Join(t.TempDir(), "tg-harness.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	svc, err := harness.NewService(harness.ServiceConfig{
		Store:        st,
		Caller:       tgModelCaller{getLLM: a.getLLM},
		Backend:      tgBackendClient{agent: a},
		BudgetPolicy: harness.AssistantBudgetPolicy{},
		AllowedRoles: map[harness.TaskRole]bool{harness.RoleAssistant: true},
	})
	require.NoError(t, err)
	runner := harness.NewAssistantTaskRunner(svc, st, 10*time.Millisecond)
	sub := &inProcessHarnessSubmitter{svc: svc, store: st, runner: runner}
	t.Cleanup(func() { sub.wg.Wait() })
	return sub
}
