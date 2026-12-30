package trader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"nofx/harness"
	"nofx/kernel"
	"nofx/mcp"
	"nofx/store"
)

// harnessTaskSubmitter is the backend-to-Harness boundary for one normal
// trading cycle. The Harness process owns the model connection.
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
	trader        *AutoTrader
	config        harness.LoopConfig
	cycle         int
	deadline      time.Time
	modelRevision string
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

// newHarnessClient returns the independent Harness client. Normal trading has
// no in-process fallback: an API process without Harness configuration fails
// closed instead of secretly running the model loop inside the API.
func newHarnessClient(*AutoTrader) (harnessTaskSubmitter, func(), error) {
	client, err := harness.NewTaskClientFromEnv()
	if err != nil {
		return nil, nil, err
	}
	if client == nil {
		return nil, nil, errors.New("NOFX_HARNESS_URL is required for normal trading")
	}
	return client, func() {}, nil
}

func unavailableTraderDecisionLoop() kernel.DecisionLoop {
	fail := func(context.Context, harness.LoopConfig) (harness.LoopResult, error) {
		return harness.LoopResult{}, errors.New("normal trader requires the independent Harness")
	}
	return kernel.DecisionLoop{Remote: true, Run: fail}
}

// traderDecisionLoop submits one rendered decision request to the Harness and
// reads the durable result. It never calls the model itself, so the upstream
// connection belongs to the Harness process.
type traderDecisionLoop struct {
	at     *AutoTrader
	client harnessTaskSubmitter
	mu     sync.Mutex
	cycle  *traderCycleState
}

type traderCycleState struct {
	taskID        string
	cycle         int
	deadline      time.Time
	budget        harness.Budget
	modelRevision string
}

func (l *traderDecisionLoop) setCycleState(state traderCycleState) {
	l.mu.Lock()
	l.cycle = &state
	l.mu.Unlock()
}

func (l *traderDecisionLoop) cycleState() traderCycleState {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cycle == nil {
		return traderCycleState{}
	}
	return *l.cycle
}

func (l *traderDecisionLoop) Run(ctx context.Context, cfg harness.LoopConfig) (harness.LoopResult, error) {
	if l == nil || l.client == nil {
		return harness.LoopResult{}, errors.New("trader harness client is not configured")
	}
	if l.at == nil {
		return harness.LoopResult{}, errors.New("trader decision loop has no trader")
	}
	at := l.at
	cycle := at.cycleNumber + 1
	taskID := harness.TraderTaskID(at.id, at.RunBatchID(), cycle)
	deadline := cfg.Deadline
	if deadline.IsZero() {
		deadline = time.Now().Add(cfg.Budget.WallTimeout)
	}
	modelRevision := at.ModelRevision()
	budget := cfg.Budget
	budget.OutputBudget = cfg.OutputBudget
	l.setCycleState(traderCycleState{
		taskID: taskID, cycle: cycle, deadline: deadline, budget: budget, modelRevision: modelRevision,
	})
	binding := &harnessTaskBinding{trader: at, config: cfg, cycle: cycle, deadline: deadline, modelRevision: modelRevision}
	registerHarnessBinding(taskID, binding)
	defer removeHarnessBinding(taskID)

	// Recovery reads the existing task before any new submission. This keeps
	// the original task/run/cycle identity even when the prompt would now
	// differ, and allows a result completed before its deadline to be
	// delivered after the deadline.
	if existing, err := l.client.TaskStatus(ctx, taskID); err == nil {
		if !existing.Deadline.IsZero() {
			deadline = existing.Deadline
			binding.deadline = deadline
		}
		if existing.Budget.MaxRounds > 0 {
			budget = existing.Budget
		}
		l.setCycleState(traderCycleState{
			taskID: taskID, cycle: cycle, deadline: deadline, budget: budget, modelRevision: modelRevision,
		})
		started := existing.CreatedAt
		if started.IsZero() {
			started = time.Now()
		}
		if existing.TerminalState != "" {
			events, fetchErr := l.client.FetchEvents(ctx, taskID, existing.Attempt, 0)
			if fetchErr == nil && len(events) == 0 {
				return harness.LoopResult{
					Messages: cfg.Messages, TaskID: existing.ID, ConnectionID: existing.ConnectionID,
					CycleKey: taskID, UpstreamAccepts: existing.UpstreamAccepts,
					TaskDeadline: deadline, TaskCompletedAt: existing.TerminalCommitted,
					BudgetStopReason: "cycle_already_processed",
				}, nil
			}
		}
		at.logInfof("♻️ Resuming Harness cycle %s by its original task identity", taskID)
		return l.readResult(ctx, taskID, taskID, cfg, deadline, started)
	} else if !errors.Is(err, harness.ErrTaskNotFound) {
		return harness.LoopResult{}, err
	}

	if !deadline.After(time.Now()) {
		return harness.LoopResult{
			Messages: cfg.Messages, WallTimedOut: true, BudgetStopReason: "wall_timeout",
			TaskDeadline: deadline, CycleKey: taskID,
		}, nil
	}

	input := harness.TraderTaskInput{
		Messages: cfg.Messages, Tools: cfg.Tools, ToolChoice: cfg.ToolChoice,
		TraderID: at.id, CycleKey: taskID, RunID: at.RunBatchID(), CycleNumber: cycle,
		ModelRevision: modelRevision,
	}
	digest, err := harness.TraderTaskDigest(input)
	if err != nil {
		return harness.LoopResult{}, err
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return harness.LoopResult{}, err
	}
	acc, err := l.client.SubmitTask(ctx, harness.AcceptRequest{
		ProtocolVersion: harness.ProtocolVersion, TaskID: taskID, Attempt: 1, Digest: digest,
		Role: harness.RoleTrader, Input: raw, Budget: budget, Deadline: deadline,
	})
	if err != nil {
		return harness.LoopResult{}, err
	}
	if acc.Task.Deadline.After(time.Now()) {
		deadline = acc.Task.Deadline
		binding.deadline = deadline
		l.setCycleState(traderCycleState{
			taskID: taskID, cycle: cycle, deadline: deadline, budget: budget, modelRevision: modelRevision,
		})
	}
	return l.readResult(ctx, taskID, taskID, cfg, deadline, time.Now())
}

func (l *traderDecisionLoop) Repair(ctx context.Context, cfg harness.LoopConfig) (harness.LoopResult, error) {
	if l == nil || l.client == nil || l.at == nil {
		return harness.LoopResult{}, errors.New("trader repair loop is not configured")
	}
	state := l.cycleState()
	if state.taskID == "" {
		return harness.LoopResult{}, errors.New("trader repair has no cycle task")
	}
	repairTaskID := harness.TraderRepairTaskID(state.taskID, 1)
	deadline := cfg.Deadline
	if deadline.IsZero() {
		deadline = state.deadline
	}
	budget := cfg.Budget
	budget.OutputBudget = cfg.OutputBudget
	if budget.MaxRounds <= 0 || budget.MaxToolCalls <= 0 || budget.MaxTotalTokens <= 0 {
		return harness.LoopResult{}, errors.New("trader repair budget is incomplete")
	}
	binding := &harnessTaskBinding{trader: l.at, config: cfg, cycle: state.cycle, deadline: deadline, modelRevision: state.modelRevision}
	registerHarnessBinding(repairTaskID, binding)
	defer removeHarnessBinding(repairTaskID)

	if existing, err := l.client.TaskStatus(ctx, repairTaskID); err == nil {
		if !existing.Deadline.IsZero() {
			deadline = existing.Deadline
		}
		started := existing.CreatedAt
		if started.IsZero() {
			started = time.Now()
		}
		return l.readResult(ctx, repairTaskID, state.taskID, cfg, deadline, started)
	} else if !errors.Is(err, harness.ErrTaskNotFound) {
		return harness.LoopResult{}, err
	}
	if !deadline.After(time.Now()) {
		return harness.LoopResult{
			Messages: cfg.Messages, WallTimedOut: true, BudgetStopReason: "wall_timeout",
			TaskID: repairTaskID, CycleKey: state.taskID, TaskDeadline: deadline,
		}, nil
	}
	input := harness.TraderTaskInput{
		Messages: cfg.Messages, Tools: cfg.Tools, ToolChoice: "none",
		TraderID: l.at.id, CycleKey: state.taskID, RunID: l.at.RunBatchID(),
		CycleNumber: state.cycle, ModelRevision: state.modelRevision,
	}
	digest, err := harness.TraderTaskDigest(input)
	if err != nil {
		return harness.LoopResult{}, err
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return harness.LoopResult{}, err
	}
	acc, err := l.client.SubmitTask(ctx, harness.AcceptRequest{
		ProtocolVersion: harness.ProtocolVersion, TaskID: repairTaskID, Attempt: 1, Digest: digest,
		Role: harness.RoleTrader, Input: raw, Budget: budget, Deadline: deadline,
	})
	if err != nil {
		return harness.LoopResult{}, err
	}
	if acc.Task.Deadline.After(time.Now()) {
		deadline = acc.Task.Deadline
	}
	return l.readResult(ctx, repairTaskID, state.taskID, cfg, deadline, time.Now())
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

func (u *harnessUsage) add(payload harnessUsage) {
	u.present = u.present || payload.present
	u.promptTokens += payload.promptTokens
	u.completionTokens += payload.completionTokens
	u.totalTokens += payload.totalTokens
	u.reasoningTokens += payload.reasoningTokens
	u.cachedTokens += payload.cachedTokens
	if payload.requestID != "" {
		u.requestID = payload.requestID
	}
	if payload.finishReason != "" {
		u.finishReason = payload.finishReason
	}
}

func (l *traderDecisionLoop) readResult(ctx context.Context, taskID, cycleKey string, cfg harness.LoopConfig, deadline time.Time, started time.Time) (harness.LoopResult, error) {
	var after int64
	var terminalSeq int64
	var content, state, reason string
	var usage harnessUsage
	var rounds []harness.RoundRecord
	var trace []harness.ToolTrace
	toolCalls := 0
	for {
		events, err := l.client.FetchEvents(ctx, taskID, 1, after)
		if err != nil {
			return harness.LoopResult{}, err
		}
		for _, event := range events {
			after = event.Seq
			switch event.Type {
			case harness.EventTerminal:
				terminalSeq = event.Seq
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
				roundUsage := harnessUsage{
					present:      payload.TotalTokens > 0 || payload.PromptTokens > 0 || payload.CompletionTokens > 0,
					promptTokens: payload.PromptTokens, completionTokens: payload.CompletionTokens,
					totalTokens: payload.TotalTokens, reasoningTokens: payload.ReasoningTokens,
					cachedTokens: payload.CachedTokens, requestID: payload.RequestID,
					finishReason: payload.FinishReason,
				}
				usage.add(roundUsage)
				rounds = append(rounds, harness.RoundRecord{
					Round: len(rounds) + 1, StartedAt: event.CreatedAt,
					Duration: event.CreatedAt.Sub(started),
					Resp: &mcp.LLMResponse{
						RequestID: payload.RequestID, FinishReason: payload.FinishReason,
						Usage: &mcp.UsageDetail{
							Present: roundUsage.present, PromptTokens: payload.PromptTokens,
							CompletionTokens: payload.CompletionTokens, TotalTokens: payload.TotalTokens,
							ReasoningTokens: payload.ReasoningTokens, CachedTokens: payload.CachedTokens,
						},
					},
				})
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
						ToolCallID: payload.CallID, Round: max(1, len(rounds)), ToolName: payload.Name,
						Arguments: payload.Args, ResultSummary: payload.Result,
						DurationMs: payload.DurationMs, Timestamp: event.CreatedAt.UTC().Format(time.RFC3339),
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

	result := harness.LoopResult{
		Messages: cfg.Messages, FinalContent: content, LastRawContent: content,
		ToolCalls: toolCalls, Trace: trace, Tokens: usage.totalTokens,
		TaskID: taskID, CycleKey: cycleKey, TaskDeadline: deadline, OfflineSeq: terminalSeq,
	}
	switch harness.TaskStatus(state) {
	case harness.TaskCompleted:
	case harness.TaskFailed, harness.TaskInterrupted, harness.TaskCancelled, harness.TaskCleared:
		result.BudgetStopReason = reason
		switch {
		case reason == "deadline_exceeded":
			result.WallTimedOut = true
		case reason == "tool_error", len(reason) >= len("budget_exhausted:") && reason[:len("budget_exhausted:")] == "budget_exhausted:":
			result.BudgetStopReason = trimBudgetPrefix(reason)
		default:
			result.CallErr = fmt.Errorf("harness task %s: %s", state, reason)
		}
	default:
		result.CallErr = fmt.Errorf("harness task %s ended without a terminal state", taskID)
	}
	if task, err := l.client.TaskStatus(ctx, taskID); err == nil {
		if task.ID != "" {
			result.TaskID = task.ID
		}
		result.ConnectionID = task.ConnectionID
		result.UpstreamAccepts = task.UpstreamAccepts
		if !task.Deadline.IsZero() {
			result.TaskDeadline = task.Deadline
		}
		result.TaskCompletedAt = task.TerminalCommitted
		if result.Tokens == 0 && task.TokensUsed > 0 {
			result.Tokens = task.TokensUsed
		}
		if len(rounds) == 0 && task.RoundsUsed > 0 {
			present := task.TokensUsed > 0
			rounds = append(rounds, harness.RoundRecord{
				Round: task.RoundsUsed, StartedAt: started, Duration: time.Since(started),
				Resp: &mcp.LLMResponse{Content: content, Usage: &mcp.UsageDetail{
					Present: present, TotalTokens: task.TokensUsed,
				}},
			})
		}
	}
	if cfg.OnRound != nil {
		for _, round := range rounds {
			if round.Resp != nil {
				round.Resp.Content = content
			}
			cfg.OnRound(round)
		}
	}
	return result, nil
}

func trimBudgetPrefix(reason string) string {
	const prefix = "budget_exhausted:"
	if len(reason) >= len(prefix) && reason[:len(prefix)] == prefix {
		return reason[len(prefix):]
	}
	return reason
}

// ackHarnessSummary confirms durable Harness events only after the backend
// decision record has been saved. Terminal content stays replayable if the API
// disappears before this point.
func (at *AutoTrader) ackHarnessSummary(summary *store.HarnessRunSummary) {
	if at == nil || at.harnessClient == nil || summary == nil {
		return
	}
	ack := func(taskID string, seq int64) {
		if taskID == "" || seq <= 0 {
			return
		}
		seqs := make([]int64, seq)
		for i := range seqs {
			seqs[i] = int64(i + 1)
		}
		if _, err := at.harnessClient.AckEvents(context.Background(), taskID, 1, seqs); err != nil {
			at.logWarnf("⚠️ Failed to acknowledge Harness task %s: %v", taskID, err)
		}
	}
	ack(summary.TaskID, summary.OfflineSeq)
	ack(summary.RepairTaskID, summary.RepairOfflineSeq)
}
