package trader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nofx/harness"
	"nofx/mcp"
)

// harnessTaskSubmitter is the backend-to-Harness boundary for one normal
// trading cycle. The remote client and the in-process fallback share it.
type harnessTaskSubmitter interface {
	SubmitTask(ctx context.Context, req harness.AcceptRequest) (harness.Acceptance, error)
	TaskStatus(ctx context.Context, taskID string) (harness.Task, error)
	FetchEvents(ctx context.Context, taskID string, attempt int, after int64) ([]harness.Event, error)
	AckEvents(ctx context.Context, taskID string, attempt int, seqs []int64) (int64, error)
}

// harnessTaskBinding is the in-memory link between a Harness task and the
// backend request that produced it. The Harness never sees the business
// context; the backend executes each tool through the frozen request closure.
type harnessTaskBinding struct {
	trader   *AutoTrader
	config   harness.LoopConfig
	cycle    int
	deadline time.Time
}

var harnessBindings = struct {
	mu     sync.Mutex
	byTask map[string]*harnessTaskBinding
}{byTask: map[string]*harnessTaskBinding{}}

func registerHarnessBinding(taskID string, binding *harnessTaskBinding) {
	harnessBindings.mu.Lock()
	harnessBindings.byTask[taskID] = binding
	harnessBindings.mu.Unlock()
}

func lookupHarnessBinding(taskID string) *harnessTaskBinding {
	harnessBindings.mu.Lock()
	defer harnessBindings.mu.Unlock()
	return harnessBindings.byTask[taskID]
}

func removeHarnessBinding(taskID string) {
	harnessBindings.mu.Lock()
	delete(harnessBindings.byTask, taskID)
	harnessBindings.mu.Unlock()
}

// localHarnessBackend executes tools and issues model credentials inside the
// backend process for deployments without an independent Harness service.
type localHarnessBackend struct{}

func (b *localHarnessBackend) ExecuteTool(ctx context.Context, _ harness.TaskRole, req harness.ToolRequest) (harness.ToolResult, error) {
	binding := lookupHarnessBinding(req.TaskID)
	if binding == nil {
		return harness.ToolResult{}, harness.ErrTaskNotFound
	}
	call := mcp.ToolCall{
		ID: req.CallID, Type: "function",
		Function: mcp.ToolCallFunction{Name: req.Name, Arguments: string(req.Params)},
	}
	payload, trace := binding.config.ExecuteTool(ctx, 1, call)
	if trace.Error != "" {
		return harness.ToolResult{CallID: req.CallID, OK: false, Error: trace.Error}, nil
	}
	if !json.Valid([]byte(payload)) {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return harness.ToolResult{}, err
		}
		payload = string(encoded)
	}
	return harness.ToolResult{CallID: req.CallID, OK: true, Payload: json.RawMessage(payload)}, nil
}

func (b *localHarnessBackend) IssueCredential(_ context.Context, _ harness.TaskRole, req harness.CredentialRequest) (harness.Credential, error) {
	binding := lookupHarnessBinding(req.TaskID)
	if binding == nil {
		return harness.Credential{}, harness.ErrTaskNotFound
	}
	client := binding.trader.currentAIClient()
	embedder, ok := client.(mcp.ClientEmbedder)
	if !ok {
		return harness.Credential{}, errors.New("trader model client has no base client")
	}
	base := embedder.BaseClient()
	if base == nil {
		return harness.Credential{}, errors.New("trader model client is nil")
	}
	return harness.Credential{
		Provider: base.Provider, Model: base.Model, BaseURL: base.BaseURL, APIKey: base.APIKey,
		Protocol: base.Cfg.Protocol, ExpiresAt: time.Now().Add(10 * time.Minute),
	}, nil
}

func (b *localHarnessBackend) ReturnEvent(context.Context, harness.TaskRole, harness.Event) error {
	return nil
}

// localHarnessClient runs the accepted task synchronously in the backend
// process. It keeps the durable task, budget and result semantics of the
// service kernel without requiring a second process.
type localHarnessClient struct {
	service *harness.Service
	store   *harness.Store
}

func (c *localHarnessClient) SubmitTask(ctx context.Context, req harness.AcceptRequest) (harness.Acceptance, error) {
	acc, err := c.service.Accept(ctx, req)
	if err != nil || acc.Duplicate {
		return acc, err
	}
	input, err := harness.DecodeTraderTaskInput(req.Input)
	if err != nil {
		return acc, err
	}
	_ = c.service.RunTask(ctx, req.TaskID, req.Attempt, harness.TaskRunConfig{
		Messages: input.Messages, Tools: input.Tools, ToolChoice: input.ToolChoice,
	})
	return acc, nil
}

func (c *localHarnessClient) TaskStatus(ctx context.Context, taskID string) (harness.Task, error) {
	return c.service.Status(ctx, taskID)
}

func (c *localHarnessClient) FetchEvents(ctx context.Context, taskID string, attempt int, after int64) ([]harness.Event, error) {
	return c.store.PendingEvents(ctx, taskID, attempt, after)
}

func (c *localHarnessClient) AckEvents(ctx context.Context, taskID string, attempt int, seqs []int64) (int64, error) {
	return c.store.AckEvents(ctx, taskID, attempt, seqs)
}

func sanitizeHarnessID(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "trader"
	}
	return b.String()
}

// newHarnessClient returns the remote Harness client when the deployment
// configures one, and a durable in-process service otherwise. The remote path
// is the one that survives an API replacement mid-request (AC-02).
func newHarnessClient(at *AutoTrader) (harnessTaskSubmitter, func(), error) {
	client, err := harness.NewTaskClientFromEnv()
	if err != nil {
		at.logWarnf("⚠ Harness task client unavailable, using the in-process service: %v", err)
	} else if client != nil {
		return client, func() {}, nil
	}
	path := filepath.Join(os.TempDir(), "nofx-harness-"+sanitizeHarnessID(at.id)+".db")
	st, err := harness.OpenStore(path)
	if err != nil {
		return nil, nil, err
	}
	backend := &localHarnessBackend{}
	svc, err := harness.NewService(harness.ServiceConfig{
		Store: st, Backend: backend, Credentials: backend,
		NewCaller: func(cred harness.Credential, budget harness.Budget) (harness.ModelCaller, error) {
			return harness.NewMCPModelCaller(cred, mcp.WithMaxTokens(budget.MaxTotalTokens))
		},
	})
	if err != nil {
		_ = st.Close()
		return nil, nil, err
	}
	return &localHarnessClient{service: svc, store: st}, func() { _ = st.Close() }, nil
}

// traderDecisionLoop submits one rendered decision request to the Harness and
// reads the durable result. It never calls the model itself, so the upstream
// connection belongs to the Harness process.
type traderDecisionLoop struct {
	at     *AutoTrader
	client harnessTaskSubmitter
}

func (l *traderDecisionLoop) Run(ctx context.Context, cfg harness.LoopConfig) (harness.LoopResult, error) {
	if l == nil || l.client == nil {
		return harness.LoopResult{}, errors.New("trader harness client is not configured")
	}
	at := l.at
	cycle := at.cycleNumber + 1
	taskID := harness.TraderTaskID(at.id, at.RunBatchID(), cycle)
	input := harness.TraderTaskInput{
		Messages: cfg.Messages, Tools: cfg.Tools, ToolChoice: cfg.ToolChoice,
		TraderID: at.id, CycleKey: taskID, RunID: at.RunBatchID(), CycleNumber: cycle,
	}
	digest, err := harness.TraderTaskDigest(input)
	if err != nil {
		return harness.LoopResult{}, err
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return harness.LoopResult{}, err
	}
	deadline := time.Now().Add(cfg.Budget.WallTimeout)
	registerHarnessBinding(taskID, &harnessTaskBinding{trader: at, config: cfg, cycle: cycle, deadline: deadline})
	defer removeHarnessBinding(taskID)

	acc, err := l.client.SubmitTask(ctx, harness.AcceptRequest{
		ProtocolVersion: harness.ProtocolVersion, TaskID: taskID, Attempt: 1, Digest: digest,
		Role: harness.RoleTrader, Input: raw, Budget: cfg.Budget, Deadline: deadline,
	})
	if err != nil {
		return harness.LoopResult{}, err
	}
	if acc.Duplicate {
		at.logInfof("♻️ Harness cycle %s was already accepted; reading its durable result", taskID)
		events, fetchErr := l.client.FetchEvents(ctx, taskID, 1, 0)
		if fetchErr == nil && len(events) == 0 {
			if task, statusErr := l.client.TaskStatus(ctx, taskID); statusErr == nil && task.TerminalState != "" {
				// The result was already delivered and acknowledged. This
				// cycle must not pay again; the caller records a wait.
				return harness.LoopResult{
					Messages: cfg.Messages, BudgetStopReason: "cycle_already_processed",
				}, nil
			}
		}
	}
	return l.readResult(ctx, taskID, cfg, deadline, time.Now())
}

type harnessUsage struct {
	present          bool
	promptTokens     int
	completionTokens int
	totalTokens      int
	reasoningTokens  int
	cachedTokens     int
	requestID        string
	finishReason     string
}

func (l *traderDecisionLoop) readResult(ctx context.Context, taskID string, cfg harness.LoopConfig, deadline time.Time, started time.Time) (harness.LoopResult, error) {
	var after int64
	var seqs []int64
	var content, state, reason string
	var usage harnessUsage
	var trace []harness.ToolTrace
	toolCalls := 0
	for {
		events, err := l.client.FetchEvents(ctx, taskID, 1, after)
		if err != nil {
			return harness.LoopResult{}, err
		}
		for _, event := range events {
			after = event.Seq
			seqs = append(seqs, event.Seq)
			switch event.Type {
			case harness.EventTerminal:
				var payload struct {
					State   string `json:"state"`
					Reason  string `json:"reason"`
					Content string `json:"content"`
				}
				_ = json.Unmarshal(event.Payload, &payload)
				state, reason, content = payload.State, payload.Reason, payload.Content
			case "usage":
				var payload struct {
					PromptTokens     int    `json:"prompt_tokens"`
					CompletionTokens int    `json:"completion_tokens"`
					TotalTokens      int    `json:"total_tokens"`
					ReasoningTokens  int    `json:"reasoning_tokens"`
					CachedTokens     int    `json:"cached_tokens"`
					RequestID        string `json:"request_id"`
					FinishReason     string `json:"finish_reason"`
				}
				_ = json.Unmarshal(event.Payload, &payload)
				usage.present = true
				usage.promptTokens += payload.PromptTokens
				usage.completionTokens += payload.CompletionTokens
				usage.totalTokens += payload.TotalTokens
				usage.reasoningTokens += payload.ReasoningTokens
				usage.cachedTokens += payload.CachedTokens
				if payload.RequestID != "" {
					usage.requestID = payload.RequestID
				}
				if payload.FinishReason != "" {
					usage.finishReason = payload.FinishReason
				}
			case harness.EventToolResult:
				var payload struct {
					CallID     string `json:"call_id"`
					Name       string `json:"name"`
					Args       string `json:"args"`
					State      string `json:"state"`
					Result     string `json:"result"`
					DurationMs int64  `json:"duration_ms"`
				}
				_ = json.Unmarshal(event.Payload, &payload)
				if payload.State == string(harness.ToolCallCompleted) {
					toolCalls++
					trace = append(trace, harness.ToolTrace{
						ToolCallID: payload.CallID, Round: 1, ToolName: payload.Name,
						Arguments: payload.Args, ResultSummary: payload.Result,
						DurationMs: payload.DurationMs, Timestamp: time.Now().UTC().Format(time.RFC3339),
					})
				}
			}
		}
		if state != "" {
			break
		}
		if time.Now().After(deadline) {
			state, reason = string(harness.TaskInterrupted), "deadline_exceeded"
			break
		}
		select {
		case <-ctx.Done():
			return harness.LoopResult{}, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	if len(seqs) > 0 {
		_, _ = l.client.AckEvents(ctx, taskID, 1, seqs)
	}

	result := harness.LoopResult{
		Messages: cfg.Messages, FinalContent: content, LastRawContent: content,
		ToolCalls: toolCalls, Trace: trace, Tokens: usage.totalTokens,
	}
	switch harness.TaskStatus(state) {
	case harness.TaskCompleted:
	case harness.TaskFailed, harness.TaskInterrupted, harness.TaskCancelled, harness.TaskCleared:
		result.CallErr = fmt.Errorf("harness task %s: %s", state, reason)
		result.BudgetStopReason = reason
		if reason == "wall_timeout" || reason == "deadline_exceeded" {
			result.WallTimedOut = true
		}
	default:
		result.CallErr = fmt.Errorf("harness task %s ended without a terminal state", taskID)
	}
	if task, err := l.client.TaskStatus(ctx, taskID); err == nil {
		result.TaskID = task.ID
		result.ConnectionID = task.ConnectionID
		result.CycleKey = taskID
		result.UpstreamAccepts = task.UpstreamAccepts
		result.TaskDeadline = task.Deadline
		result.TaskCompletedAt = task.TerminalCommitted
	}
	if cfg.OnRound != nil {
		cfg.OnRound(harness.RoundRecord{
			Round: 1, StartedAt: started, Duration: time.Since(started),
			Resp: &mcp.LLMResponse{
				Content: content, RequestID: usage.requestID, FinishReason: usage.finishReason,
				Usage: &mcp.UsageDetail{
					Present: usage.present, PromptTokens: usage.promptTokens,
					CompletionTokens: usage.completionTokens, TotalTokens: usage.totalTokens,
					ReasoningTokens: usage.reasoningTokens, CachedTokens: usage.cachedTokens,
				},
			},
		})
	}
	return result, nil
}
