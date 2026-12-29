package trader

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"nofx/harness"
	"nofx/kernel"
	"nofx/market"
	"nofx/mcp"
	"nofx/store"
)

const gridHarnessChannel = "grid"

type gridHarnessBinding struct {
	at            *AutoTrader
	objectDigest  string
	objectRunID   int64
	deadline      time.Time
	budget        harness.Budget
	modelRevision string
	executeTool   func(context.Context, int, mcp.ToolCall) (string, harness.ToolTrace)
}

var gridHarnessBindings = struct {
	mu     sync.RWMutex
	byTask map[string]*gridHarnessBinding
}{byTask: map[string]*gridHarnessBinding{}}

func registerGridHarnessBinding(taskID string, binding *gridHarnessBinding) {
	gridHarnessBindings.mu.Lock()
	gridHarnessBindings.byTask[taskID] = binding
	gridHarnessBindings.mu.Unlock()
}

func lookupGridHarnessBinding(taskID string) *gridHarnessBinding {
	gridHarnessBindings.mu.RLock()
	defer gridHarnessBindings.mu.RUnlock()
	return gridHarnessBindings.byTask[taskID]
}

func removeGridHarnessBinding(taskID string) {
	gridHarnessBindings.mu.Lock()
	delete(gridHarnessBindings.byTask, taskID)
	gridHarnessBindings.mu.Unlock()
}

func (b *gridHarnessBinding) valid() bool {
	if b == nil || b.at == nil {
		return false
	}
	b.at.isRunningMutex.RLock()
	running := b.at.isRunning
	b.at.isRunningMutex.RUnlock()
	if !running {
		return false
	}
	digest, err := b.at.gridObjectDigestForRun(b.objectRunID)
	return err == nil && digest == b.objectDigest
}

// GetGridHarnessTask resolves a RoleGrid task from the backend binding. The
// binding is the proof of ownership and is revalidated on every tool/credential
// request by the mTLS handler.
func GetGridHarnessTask(taskID string) (HarnessTaskIdentity, error) {
	binding := lookupGridHarnessBinding(taskID)
	if binding == nil || binding.at == nil {
		return HarnessTaskIdentity{}, harness.ErrTaskNotFound
	}
	at := binding.at
	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	stale := !binding.valid()
	return HarnessTaskIdentity{
		TaskID: taskID, Attempt: 1, Role: harness.RoleGrid,
		UserID: at.userID, Channel: gridHarnessChannel,
		Budget: binding.budget, Deadline: binding.deadline,
		Status: harness.TaskRunning, CancelRequested: !running || stale,
	}, nil
}

// ExecuteGridHarnessTool executes a read-only tool through the frozen grid
// request closure; it never receives business context from the Harness.
func ExecuteGridHarnessTool(ctx context.Context, req harness.ToolRequest) (harness.ToolResult, error) {
	binding := lookupGridHarnessBinding(req.TaskID)
	if binding == nil || binding.at == nil {
		return harness.ToolResult{}, harness.ErrTaskNotFound
	}
	if !binding.valid() {
		return harness.ToolResult{}, fmt.Errorf("%w: grid task object changed or trader is stopped", harness.ErrActionNotExecutable)
	}
	if binding.executeTool == nil {
		return harness.ToolResult{}, errors.New("grid task read-only tool executor is unavailable")
	}
	call := mcp.ToolCall{
		ID: req.CallID, Type: "function",
		Function: mcp.ToolCallFunction{Name: req.Name, Arguments: string(req.Params)},
	}
	payload, trace := binding.executeTool(ctx, 1, call)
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

// IssueGridHarnessCredential returns the grid trader's current model
// credential after revalidating the task binding.
func IssueGridHarnessCredential(_ context.Context, req harness.CredentialRequest) (harness.Credential, error) {
	binding := lookupGridHarnessBinding(req.TaskID)
	if binding == nil || binding.at == nil {
		return harness.Credential{}, harness.ErrTaskNotFound
	}
	if !binding.valid() {
		return harness.Credential{}, fmt.Errorf("%w: grid task object changed or trader is stopped", harness.ErrActionNotExecutable)
	}
	client, model, err := revalidateModelCredential(binding.at, binding.modelRevision)
	if err != nil {
		return harness.Credential{}, err
	}
	if model != nil {
		return harness.Credential{
			Provider: model.Provider, Model: model.CustomModelName, BaseURL: model.CustomAPIURL,
			APIKey: string(model.APIKey), Protocol: mcp.APIProtocol(model.APIProtocol),
			ExpiresAt: time.Now().Add(10 * time.Minute),
		}, nil
	}
	embedder, ok := client.(mcp.ClientEmbedder)
	if !ok {
		return harness.Credential{}, errors.New("grid model client has no base client")
	}
	base := embedder.BaseClient()
	if base == nil {
		return harness.Credential{}, errors.New("grid model client is nil")
	}
	return harness.Credential{
		Provider: base.Provider, Model: base.Model, BaseURL: base.BaseURL, APIKey: base.APIKey,
		Protocol: base.Cfg.Protocol, ExpiresAt: time.Now().Add(10 * time.Minute),
	}, nil
}

// gridObjectDigest pins the config, run version, grid cells, risk state and
// persisted action snapshot used by one grid suggestion. It is compared before
// every write so a late suggestion cannot act on a changed object.
func (at *AutoTrader) gridObjectDigest() (string, error) {
	return at.gridObjectDigestForRun(at.RunBatchID())
}

func (at *AutoTrader) gridObjectDigestForRun(runID int64) (string, error) {
	if at == nil || at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return "", errors.New("grid configuration is unavailable")
	}
	if at.gridState == nil {
		return "", errors.New("grid state is unavailable")
	}
	gridID := at.gridIDForDigest(runID)
	at.gridState.mu.RLock()
	if at.gridState.Config == nil {
		at.gridState.mu.RUnlock()
		return "", errors.New("grid state configuration is unavailable")
	}
	cfg := *at.gridState.Config
	upper, lower, spacing := at.gridState.UpperPrice, at.gridState.LowerPrice, at.gridState.GridSpacing
	paused, riskPaused, riskReason := at.gridState.IsPaused, at.gridState.RiskPaused, at.gridState.RiskPauseReason
	protectionBlocked, protectionReason := at.gridState.ProtectionBlocked, at.gridState.ProtectionReason
	levels := append([]kernel.GridLevelInfo(nil), at.gridState.Levels...)
	at.gridState.mu.RUnlock()

	ref := at.AdoptedStrategy()
	actions := []gridDigestAction{}
	if at.store != nil && at.AccountKey() != "" {
		stored, err := at.store.Grid().ListGridExecutionActions(at.AccountKey(), at.id, runID)
		if err != nil {
			return "", fmt.Errorf("read grid actions for object digest: %w", err)
		}
		for _, action := range stored {
			actions = append(actions, gridDigestAction{
				ActionID: action.ActionID, RunID: action.RunID, GridID: action.GridID,
				CellIndex: action.CellIndex, Stage: action.Stage,
				ExchangeOrderID: action.ExchangeOrderID, Price: action.Price,
				RequestedQuantity: action.RequestedQuantity, FilledQuantity: action.FilledQuantity,
				RemainingQuantity: action.RemainingQuantity, RiskReserved: action.RiskReserved,
				ReduceOnly: action.ReduceOnly, RiskIncreasing: action.RiskIncreasing,
			})
		}
	}
	payload := struct {
		AccountKey        string
		TraderID          string
		RunID             int64
		StrategyID        string
		StrategyVersion   int64
		ModelRevision     string
		GridID            string
		Config            store.GridStrategyConfig
		UpperPrice        float64
		LowerPrice        float64
		GridSpacing       float64
		IsPaused          bool
		RiskPaused        bool
		RiskPauseReason   string
		ProtectionBlocked bool
		ProtectionReason  string
		Levels            []kernel.GridLevelInfo
		Actions           []gridDigestAction
	}{
		AccountKey: at.AccountKey(), TraderID: at.id, RunID: runID,
		StrategyID: ref.ID, StrategyVersion: ref.Version, ModelRevision: at.ModelRevision(),
		GridID: gridID, Config: cfg, UpperPrice: upper, LowerPrice: lower, GridSpacing: spacing,
		IsPaused: paused, RiskPaused: riskPaused, RiskPauseReason: riskReason,
		ProtectionBlocked: protectionBlocked, ProtectionReason: protectionReason,
		Levels: levels, Actions: actions,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func (at *AutoTrader) gridIDForDigest(runID int64) string {
	if runID == at.RunBatchID() {
		return at.currentGridID()
	}
	at.gridState.mu.RLock()
	defer at.gridState.mu.RUnlock()
	if at.gridState.Config == nil {
		return ""
	}
	cfg := at.gridState.Config
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x1f%s\x1f%d\x1f%s\x1f%t\x1f%.17g\x1f%.17g\x1f%d\x1f%s",
		at.AccountKey(), at.id, runID, positionSymbolKey(cfg.Symbol),
		cfg.UseATRBounds, at.gridState.LowerPrice, at.gridState.UpperPrice, cfg.GridCount, cfg.Distribution)))
	return "grid_" + fmt.Sprintf("%x", sum[:8])
}

type gridDigestAction struct {
	ActionID          string
	RunID             int64
	GridID            string
	CellIndex         int
	Stage             string
	ExchangeOrderID   string
	Price             float64
	RequestedQuantity float64
	FilledQuantity    float64
	RemainingQuantity float64
	RiskReserved      float64
	ReduceOnly        bool
	RiskIncreasing    bool
}

type gridCycleState struct {
	taskID              string
	cycle               int
	deadline            time.Time
	budget              harness.Budget
	modelRevision       string
	objectDigest        string
	objectRunID         int64
	evidenceJSON        json.RawMessage
	promptInputTokens   int
	promptOutputBudget  int
	promptContextWindow int
	existingInput       *harness.GridTaskInput
	resumedAudit        *store.MarketReferenceAudit
	staleReason         string
}

type gridDecisionLoop struct {
	at     *AutoTrader
	client harnessTaskSubmitter
	state  *gridCycleState
}

func (l *gridDecisionLoop) Run(ctx context.Context, cfg harness.LoopConfig) (harness.LoopResult, error) {
	if l == nil || l.at == nil || l.client == nil || l.state == nil {
		return harness.LoopResult{}, errors.New("grid harness loop is not configured")
	}
	at, state := l.at, l.state
	existing, existingInput, err := at.findExistingGridHarnessTask(ctx, l.client, state.cycle)
	if err == nil {
		input := existingInput
		state.taskID = existing.ID
		if existing.Role != "" && existing.Role != harness.RoleGrid {
			return harness.LoopResult{}, fmt.Errorf("harness task %s has role %s, want grid", existing.ID, existing.Role)
		}
		state.existingInput = &input
		state.objectDigest = input.ObjectDigest
		state.objectRunID = input.RunID
		state.deadline = existing.Deadline
		state.budget = existing.Budget
		state.modelRevision = input.ModelRevision
		state.cycle = input.CycleNumber
		var evidence kernel.GridMarketEvidence
		if len(input.Evidence) > 0 {
			if err := json.Unmarshal(input.Evidence, &evidence); err != nil {
				return harness.LoopResult{}, fmt.Errorf("decode grid task evidence: %w", err)
			}
			state.resumedAudit = evidence.Audit
		}
		currentDigest, err := at.gridObjectDigestForRun(input.RunID)
		if err != nil {
			return harness.LoopResult{}, err
		}
		if currentDigest != input.ObjectDigest {
			state.staleReason = "grid object changed since task acceptance"
			return harness.LoopResult{
				Messages: input.Messages, TaskID: existing.ID, ConnectionID: existing.ConnectionID,
				CycleKey: input.CycleKey, BudgetStopReason: "stale_object",
				TaskDeadline: existing.Deadline, TaskCompletedAt: existing.TerminalCommitted,
				UpstreamAccepts: existing.UpstreamAccepts, OfflineSeq: 0,
			}, nil
		}
		binding := &gridHarnessBinding{
			at: at, objectDigest: input.ObjectDigest, deadline: existing.Deadline,
			objectRunID: input.RunID, budget: existing.Budget, modelRevision: input.ModelRevision,
			executeTool: cfg.ExecuteTool,
		}
		registerGridHarnessBinding(state.taskID, binding)
		defer removeGridHarnessBinding(state.taskID)
		started := existing.CreatedAt
		if started.IsZero() {
			started = time.Now().Add(-cfg.Budget.WallTimeout)
		}
		return l.readResult(ctx, existing, input, existing.Deadline, started)
	}
	if !gridTaskNotFound(err) {
		return harness.LoopResult{}, err
	}

	deadline := cfg.Deadline
	if deadline.IsZero() {
		deadline = time.Now().Add(cfg.Budget.WallTimeout)
	}
	if !deadline.After(time.Now()) {
		return harness.LoopResult{
			Messages: cfg.Messages, TaskID: state.taskID, CycleKey: state.taskID,
			TaskDeadline: deadline, WallTimedOut: true, BudgetStopReason: "wall_timeout",
		}, nil
	}
	budget := cfg.Budget
	if state.budget.MaxRounds > 0 {
		budget = state.budget
	}
	budget.OutputBudget = cfg.OutputBudget
	input := harness.GridTaskInput{
		Messages: cfg.Messages, Tools: cfg.Tools, ToolChoice: cfg.ToolChoice,
		TraderID: at.id, CycleKey: state.taskID, RunID: at.RunBatchID(),
		CycleNumber: state.cycle, ModelRevision: at.ModelRevision(),
		PromptInputTokens: state.promptInputTokens, PromptOutputBudget: state.promptOutputBudget,
		PromptContextWindow: state.promptContextWindow,
		ObjectDigest:        state.objectDigest,
		Evidence:            state.evidenceJSON,
	}
	digest, err := harness.GridTaskDigest(input)
	if err != nil {
		return harness.LoopResult{}, err
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return harness.LoopResult{}, err
	}
	objectRunID := state.objectRunID
	if objectRunID == 0 {
		objectRunID = at.RunBatchID()
		state.objectRunID = objectRunID
	}
	binding := &gridHarnessBinding{
		at: at, objectDigest: state.objectDigest, objectRunID: objectRunID, deadline: deadline,
		budget: budget, modelRevision: input.ModelRevision, executeTool: cfg.ExecuteTool,
	}
	registerGridHarnessBinding(state.taskID, binding)
	defer removeGridHarnessBinding(state.taskID)
	acc, err := l.client.SubmitTask(ctx, harness.AcceptRequest{
		ProtocolVersion: harness.ProtocolVersion, TaskID: state.taskID, Attempt: 1,
		Digest: digest, Role: harness.RoleGrid, Input: raw, Budget: budget, Deadline: deadline,
	})
	if err != nil {
		return harness.LoopResult{}, err
	}
	if !acc.Task.Deadline.IsZero() {
		deadline = acc.Task.Deadline
		binding.deadline = deadline
	}
	if acc.Task.Budget.MaxRounds > 0 {
		budget = acc.Task.Budget
		binding.budget = budget
	}
	return l.readResult(ctx, acc.Task, input, deadline, time.Now())
}

// gridTaskNotFound accepts both the typed harness error and the legacy
// INTERNAL envelope returned by older status routes with the same message.
func gridTaskNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, harness.ErrTaskNotFound) {
		return true
	}
	var protocolErr *harness.ProtocolError
	if errors.As(err, &protocolErr) {
		if protocolErr.Code == "TASK_NOT_FOUND" ||
			strings.Contains(strings.ToLower(protocolErr.Message), "task not found") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(err.Error()), "task not found")
}

// findExistingGridHarnessTask resumes an accepted task across an API process
// replacement. Auto-restore opens a new run batch, so the prior run batch's
// task at the same cycle is checked, but only when that run has no explicit
// user stop operation proving the old batch was retired.
func (at *AutoTrader) findExistingGridHarnessTask(
	ctx context.Context,
	client harnessTaskSubmitter,
	cycle int,
) (harness.Task, harness.GridTaskInput, error) {
	if at == nil || client == nil || cycle <= 0 {
		return harness.Task{}, harness.GridTaskInput{}, harness.ErrTaskNotFound
	}
	runID := at.RunBatchID()
	candidates := []int64{runID}
	if at.store != nil {
		ops, err := at.store.StopOperation().ListByTrader(at.id)
		if err != nil {
			return harness.Task{}, harness.GridTaskInput{}, err
		}
		stopped := make(map[int64]bool, len(ops))
		for _, op := range ops {
			stopped[op.RunID] = true
		}
		const maxRecoveryRunGap = 8
		for previous := runID - 1; previous >= 1 && previous >= runID-maxRecoveryRunGap; previous-- {
			if !stopped[previous] {
				candidates = append(candidates, previous)
			}
		}
	}
	for _, candidateRun := range candidates {
		taskID := harness.GridTaskID(at.id, candidateRun, cycle)
		task, err := client.TaskStatus(ctx, taskID)
		if err != nil {
			if gridTaskNotFound(err) {
				continue
			}
			return harness.Task{}, harness.GridTaskInput{}, err
		}
		input, err := harness.DecodeGridTaskInput(task.Input)
		if err != nil {
			return harness.Task{}, harness.GridTaskInput{}, err
		}
		if input.RunID != candidateRun || input.CycleNumber != cycle {
			continue
		}
		return task, input, nil
	}
	return harness.Task{}, harness.GridTaskInput{}, harness.ErrTaskNotFound
}

func (l *gridDecisionLoop) readResult(
	ctx context.Context,
	task harness.Task,
	input harness.GridTaskInput,
	deadline time.Time,
	started time.Time,
) (harness.LoopResult, error) {
	taskID := input.CycleKey
	if task.ID != "" {
		taskID = task.ID
	}
	var after, terminalSeq int64
	var state, reason, content string
	var tokens, toolCalls int
	var trace []harness.ToolTrace
	var rounds []harness.RoundRecord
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
				tokens += payload.TotalTokens
				rounds = append(rounds, harness.RoundRecord{
					Round: len(rounds) + 1, StartedAt: event.CreatedAt,
					Duration: event.CreatedAt.Sub(started),
					Resp: &mcp.LLMResponse{
						RequestID: payload.RequestID, FinishReason: payload.FinishReason,
						Usage: &mcp.UsageDetail{
							Present:      payload.TotalTokens > 0 || payload.PromptTokens > 0 || payload.CompletionTokens > 0,
							PromptTokens: payload.PromptTokens, CompletionTokens: payload.CompletionTokens,
							TotalTokens: payload.TotalTokens, ReasoningTokens: payload.ReasoningTokens,
							CachedTokens: payload.CachedTokens,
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
						ToolCallID: payload.CallID, Round: max(1, toolCalls),
						ToolName: payload.Name, Arguments: payload.Args,
						ResultSummary: payload.Result, DurationMs: payload.DurationMs,
						Timestamp: event.CreatedAt.UTC().Format(time.RFC3339),
					})
				}
			}
		}
		if state != "" {
			break
		}
		if !deadline.IsZero() && !deadline.After(time.Now()) {
			state, reason = string(harness.TaskInterrupted), "deadline_exceeded"
			break
		}
		select {
		case <-ctx.Done():
			if !deadline.IsZero() && !deadline.After(time.Now()) {
				state, reason = string(harness.TaskInterrupted), "deadline_exceeded"
				break
			}
			return harness.LoopResult{
				Messages: input.Messages, TaskID: taskID, CycleKey: input.CycleKey,
				TaskDeadline: deadline, BudgetStopReason: "stopped",
			}, nil
		case <-time.After(50 * time.Millisecond):
		}
	}
	result := harness.LoopResult{
		Messages: input.Messages, FinalContent: content, LastRawContent: content,
		Rounds: rounds, ToolCalls: toolCalls, Trace: trace, Tokens: tokens, TaskID: taskID,
		CycleKey: input.CycleKey, ConnectionID: task.ConnectionID,
		UpstreamAccepts: task.UpstreamAccepts, TaskDeadline: deadline,
		TaskCompletedAt: task.TerminalCommitted, OfflineSeq: terminalSeq,
	}
	if latest, err := l.client.TaskStatus(context.WithoutCancel(ctx), taskID); err == nil {
		if latest.ID != "" {
			result.TaskID = latest.ID
		}
		result.ConnectionID = latest.ConnectionID
		result.UpstreamAccepts = latest.UpstreamAccepts
		if !latest.Deadline.IsZero() {
			result.TaskDeadline = latest.Deadline
		}
		result.TaskCompletedAt = latest.TerminalCommitted
		if result.Tokens == 0 {
			result.Tokens = latest.TokensUsed
		}
		if len(result.Rounds) == 0 && latest.RoundsUsed > 0 {
			result.Rounds = append(result.Rounds, harness.RoundRecord{
				Round: latest.RoundsUsed, StartedAt: started, Duration: time.Since(started),
				Resp: &mcp.LLMResponse{Content: content, Usage: &mcp.UsageDetail{
					Present: latest.TokensUsed > 0, TotalTokens: latest.TokensUsed,
				}},
			})
		}
	}
	switch harness.TaskStatus(state) {
	case harness.TaskCompleted:
	case harness.TaskFailed, harness.TaskInterrupted, harness.TaskCancelled, harness.TaskCleared:
		result.BudgetStopReason = reason
		if reason == "deadline_exceeded" {
			result.WallTimedOut = true
			result.BudgetStopReason = "wall_timeout"
		} else if strings.HasPrefix(reason, "budget_exhausted:") {
			result.BudgetStopReason = strings.TrimPrefix(reason, "budget_exhausted:")
		} else if reason != "tool_error" {
			result.CallErr = fmt.Errorf("harness grid task %s: %s", state, reason)
		}
	default:
		result.CallErr = fmt.Errorf("harness grid task %s ended without a terminal state", taskID)
	}
	return result, nil
}

// gridHarnessRequestFromExisting rebuilds only the backend-side view of an
// already accepted task. It does not render a new prompt or collect new market
// evidence; subsequent tool calls lazily use the shared read-only registry.
func (at *AutoTrader) gridHarnessRequestFromExisting(
	input harness.GridTaskInput,
	task harness.Task,
	evidence *kernel.GridMarketEvidence,
) *kernel.GridHarnessRequest {
	systemPrompt, userPrompt := "", ""
	if len(input.Messages) > 0 {
		systemPrompt = input.Messages[0].Content
	}
	if len(input.Messages) > 1 {
		userPrompt = input.Messages[1].Content
	}
	budget := task.Budget
	if budget.MaxRounds <= 0 {
		budget = harness.RoleGridBudget()
	}
	audit := &store.MarketReferenceAudit{Selection: []string{}}
	if evidence != nil && evidence.Audit != nil {
		audit = evidence.Audit
	}
	return &kernel.GridHarnessRequest{
		SystemPrompt: systemPrompt, UserPrompt: userPrompt,
		Messages: input.Messages, Tools: input.Tools, ToolChoice: input.ToolChoice,
		PromptInputTokens:   input.PromptInputTokens,
		PromptOutputBudget:  input.PromptOutputBudget,
		PromptContextWindow: input.PromptContextWindow,
		Budget:              budget, Deadline: task.Deadline, MarketReference: audit,
		ExecuteTool: at.lazyGridToolExecutor(input.ObjectDigest, evidence),
	}
}

func (at *AutoTrader) lazyGridToolExecutor(
	objectDigest string,
	evidence *kernel.GridMarketEvidence,
) func(context.Context, int, mcp.ToolCall) (string, harness.ToolTrace) {
	var mu sync.Mutex
	var registry *kernel.ReadOnlyToolRegistry
	return func(callCtx context.Context, round int, call mcp.ToolCall) (string, harness.ToolTrace) {
		mu.Lock()
		if registry == nil {
			gridCtx, err := at.buildGridContextBefore(callCtx)
			if err != nil {
				mu.Unlock()
				return "", harness.ToolTrace{ToolCallID: call.ID, ToolName: call.Function.Name, Error: err.Error()}
			}
			gridCtx.MarketReferenceSnapshot = evidence.Snapshot(marketReferenceSource())
			gridCtx.MarketReference = evidence.Summary()
			registry = kernel.GridReadOnlyToolRegistry(gridCtx, at.config.StrategyConfig.GridConfig)
			_ = objectDigest
		}
		current := registry
		mu.Unlock()
		payload, trace := current.Execute(callCtx, round, call)
		return payload, harness.ToolTrace{
			ToolCallID: trace.ToolCallID, Round: trace.Round, ToolName: trace.ToolName,
			Arguments: trace.Arguments, ResultSummary: trace.ResultSummary,
			Truncated: trace.Truncated, DurationMs: trace.DurationMs,
			Error: trace.Error, Timestamp: trace.Timestamp,
		}
	}
}

// applyGridSuggestion is the sole bridge from model suggestions to program
// actions. It never interprets model prices or quantities and never clears
// program-owned risk state.
func (at *AutoTrader) applyGridSuggestion(suggestion kernel.GridSuggestion) error {
	if at == nil || at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return fmt.Errorf("grid configuration is unavailable")
	}
	cfg := at.config.StrategyConfig.GridConfig
	if positionSymbolKey(suggestion.Symbol) != positionSymbolKey(cfg.Symbol) {
		return fmt.Errorf("grid suggestion symbol %q is outside configured symbol %s", suggestion.Symbol, cfg.Symbol)
	}
	action := strings.ToLower(strings.TrimSpace(suggestion.Action))
	if action == "hold" {
		action = kernel.GridActionWait
	}
	switch action {
	case kernel.GridActionWait:
		return nil
	case kernel.GridActionPause:
		return at.pauseGrid(suggestion.Reasoning)
	case kernel.GridActionResume:
		if at.gridState != nil {
			at.gridState.mu.RLock()
			riskPaused := at.gridState.RiskPaused
			riskReason := at.gridState.RiskPauseReason
			protectionBlocked := at.gridState.ProtectionBlocked
			protectionReason := at.gridState.ProtectionReason
			at.gridState.mu.RUnlock()
			if riskPaused {
				return fmt.Errorf("grid risk pause cannot be cleared by a model suggestion: %s", riskReason)
			}
			if protectionBlocked {
				return fmt.Errorf("grid protection gap blocks resume: %s", protectionReason)
			}
		}
		if err := at.resumeGrid(); err != nil {
			return err
		}
		return at.runProgramGridCellPlan()
	case kernel.GridActionAdjust:
		if at.gridState != nil {
			at.gridState.mu.RLock()
			riskPaused := at.gridState.RiskPaused
			riskReason := at.gridState.RiskPauseReason
			protectionBlocked := at.gridState.ProtectionBlocked
			protectionReason := at.gridState.ProtectionReason
			at.gridState.mu.RUnlock()
			if riskPaused {
				return fmt.Errorf("grid risk pause blocks adjustment: %s", riskReason)
			}
			if protectionBlocked {
				return fmt.Errorf("grid protection gap blocks adjustment: %s", protectionReason)
			}
		}
		if err := at.adjustGrid(&kernel.Decision{Symbol: cfg.Symbol, Action: action, Reasoning: suggestion.Reasoning}); err != nil {
			return err
		}
		return at.runProgramGridCellPlan()
	case kernel.GridActionAdjustDirection:
		if at.gridState != nil {
			at.gridState.mu.RLock()
			riskPaused := at.gridState.RiskPaused
			riskReason := at.gridState.RiskPauseReason
			protectionBlocked := at.gridState.ProtectionBlocked
			protectionReason := at.gridState.ProtectionReason
			at.gridState.mu.RUnlock()
			if riskPaused {
				return fmt.Errorf("grid risk pause blocks direction adjustment: %s", riskReason)
			}
			if protectionBlocked {
				return fmt.Errorf("grid protection gap blocks direction adjustment: %s", protectionReason)
			}
		}
		if !cfg.EnableDirectionAdjust {
			return fmt.Errorf("grid direction adjustment is disabled by configuration")
		}
		if err := at.executeDirectionAdjustment(market.GridDirection(suggestion.Direction)); err != nil {
			return err
		}
		return at.runProgramGridCellPlan()
	default:
		return fmt.Errorf("unsupported grid suggestion action %q", suggestion.Action)
	}
}

// runProgramGridCellPlan turns the configured cell state into per-cell
// decisions. The model is absent from every value that can become an order.
func (at *AutoTrader) runProgramGridCellPlan() error {
	decisions, err := at.programGridCellDecisions()
	if err != nil {
		return err
	}
	round := at.executeGridDecisions(decisions)
	if round.Status != store.GridRoundSucceeded {
		return fmt.Errorf("%s", roundReason(round))
	}
	return nil
}

func (at *AutoTrader) programGridCellDecisions() ([]kernel.Decision, error) {
	if at == nil || at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return nil, fmt.Errorf("grid configuration is unavailable")
	}
	cfg := at.config.StrategyConfig.GridConfig
	if at.gridState == nil {
		return nil, fmt.Errorf("grid state is unavailable")
	}
	at.gridState.mu.RLock()
	defer at.gridState.mu.RUnlock()
	if at.gridState.RiskPaused {
		return nil, fmt.Errorf("grid risk pause blocks new cell orders: %s", at.gridState.RiskPauseReason)
	}
	if at.gridState.ProtectionBlocked {
		return nil, fmt.Errorf("%w: %s", errGridProtectionGap, at.gridState.ProtectionReason)
	}
	if at.gridState.IsPaused {
		return nil, fmt.Errorf("grid is paused; no cell orders are planned")
	}
	decisions := make([]kernel.Decision, 0, len(at.gridState.Levels))
	for _, level := range at.gridState.Levels {
		if level.State != "empty" {
			continue
		}
		side := strings.ToLower(strings.TrimSpace(level.Side))
		if side != "buy" && side != "sell" {
			return nil, fmt.Errorf("grid level %d has invalid side %q", level.Index, level.Side)
		}
		action := "place_buy_limit"
		if side == "sell" {
			action = "place_sell_limit"
		}
		// Price and quantity remain zero on purpose; ticket 23 recomputes them
		// from the configured level and contract precision.
		decisions = append(decisions, kernel.Decision{
			Symbol: cfg.Symbol, Action: action, LevelIndex: level.Index,
		})
	}
	return decisions, nil
}
