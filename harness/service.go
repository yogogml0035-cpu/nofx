package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"nofx/mcp"
)

// ServiceConfig wires the durable Harness core.
type ServiceConfig struct {
	Store           *Store
	Clock           func() time.Time
	Caller          ModelCaller
	MaxStepAttempts int
	BudgetPolicy    BudgetPolicy
	Credentials     CredentialProvider
	Backend         BackendClient
	AllowedRoles    map[TaskRole]bool
	NewCaller       func(Credential, Budget) (ModelCaller, error)
}

// Service is the Harness kernel: acceptance, progress, cancel and terminal
// commit. It never opens the business database.
type Service struct {
	store           *Store
	now             func() time.Time
	caller          ModelCaller
	maxStepAttempts int
	budgetPolicy    BudgetPolicy
	credentials     CredentialProvider
	credCache       *CredentialCache
	backend         BackendClient
	allowedRoles    map[TaskRole]bool
	newCaller       func(Credential, Budget) (ModelCaller, error)
	callersMu       sync.Mutex
	callers         map[string]ModelCaller
}

// NewService builds a Service from its explicit dependencies.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("harness: store is required")
	}
	now := cfg.Clock
	if now == nil {
		now = time.Now
	}
	maxAttempts := cfg.MaxStepAttempts
	if maxAttempts <= 0 {
		maxAttempts = 2
	}
	return &Service{
		store: cfg.Store, now: now, caller: cfg.Caller,
		maxStepAttempts: maxAttempts, budgetPolicy: cfg.BudgetPolicy,
		credentials: cfg.Credentials, credCache: NewCredentialCache(),
		backend: cfg.Backend, allowedRoles: cfg.AllowedRoles,
		newCaller: cfg.NewCaller, callers: map[string]ModelCaller{},
	}, nil
}

// Accept idempotently accepts a task. The same task ID and digest returns the
// original acceptance; a different digest is a conflict.
func (s *Service) Accept(ctx context.Context, req AcceptRequest) (Acceptance, error) {
	if req.ProtocolVersion != ProtocolVersion {
		err := &ProtocolError{
			Code:        "VERSION_MISMATCH",
			Message:     fmt.Sprintf("harness: protocol version %q is not supported (supported %q)", req.ProtocolVersion, ProtocolVersion),
			Supported:   ProtocolVersion,
			Got:         req.ProtocolVersion,
			Recoverable: true,
			Err:         ErrProtocolVersion,
		}
		_ = s.store.RecordProtocolReject(ctx, ProtocolReject{
			Version: req.ProtocolVersion, Supported: ProtocolVersion, TaskID: req.TaskID,
			FromRole: ServiceBackend, MessageType: MsgTaskAccept, Reason: err.Message,
			PayloadDigest: req.Digest, Recoverable: true, CreatedAt: s.now().UTC(),
		})
		return Acceptance{}, err
	}
	if req.TaskID == "" {
		return Acceptance{}, errors.New("harness: task_id is required")
	}
	if req.Attempt <= 0 {
		return Acceptance{}, errors.New("harness: attempt must be positive")
	}
	if req.Digest == "" {
		return Acceptance{}, errors.New("harness: digest is required")
	}
	if !validTaskRole(req.Role) {
		return Acceptance{}, fmt.Errorf("harness: invalid task role %q", req.Role)
	}
	if !s.roleAllowed(req.Role) {
		return Acceptance{}, ErrUnauthorizedRole
	}
	if len(req.Input) == 0 {
		return Acceptance{}, errors.New("harness: input is required")
	}
	if !json.Valid(req.Input) {
		return Acceptance{}, errors.New("harness: input must be valid JSON")
	}
	if scan := ScanCredentials(string(req.Input)); scan.Detected {
		return Acceptance{}, &CredentialDetectedError{Kinds: scan.Kinds}
	}
	if err := req.Budget.ValidateForTask(); err != nil {
		return Acceptance{}, err
	}
	if s.budgetPolicy != nil {
		if err := s.budgetPolicy.ValidateBudget(req.Role, req.Budget); err != nil {
			return Acceptance{}, err
		}
	}
	now := s.now().UTC()
	if !req.Deadline.After(now) {
		return Acceptance{}, errors.New("harness: deadline must be in the future")
	}
	task, duplicate, err := s.store.AcceptTask(ctx, Task{
		ID: req.TaskID, Attempt: req.Attempt, Digest: req.Digest, Role: req.Role,
		Input: req.Input, Budget: req.Budget, Deadline: req.Deadline,
		Status: TaskAccepted, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		return Acceptance{}, err
	}
	if !duplicate {
		payload, _ := json.Marshal(map[string]any{
			"task_id": task.ID,
			"attempt": task.Attempt,
			"status":  string(task.Status),
		})
		if _, err := s.store.AppendEvent(ctx, Event{
			TaskID: task.ID, Attempt: task.Attempt, Type: EventTaskAccepted,
			Payload: payload, CreatedAt: now,
		}); err != nil {
			return Acceptance{}, err
		}
	}
	return Acceptance{Task: task, Duplicate: duplicate}, nil
}

// Status returns the acceptance and progress state by task ID. It is the first
// call after a lost response, before any retry.
func (s *Service) Status(ctx context.Context, taskID string) (Task, error) {
	if taskID == "" {
		return Task{}, errors.New("harness: task_id is required")
	}
	return s.store.GetTask(ctx, taskID)
}

// AppendEvent records a durable event for later return.
func (s *Service) AppendEvent(ctx context.Context, event Event) (Event, error) {
	return s.store.AppendEvent(ctx, event)
}

// PendingEvents returns undelivered events after a checkpoint. It is read-only:
// replaying never re-executes a tool or a paid model call.
func (s *Service) PendingEvents(ctx context.Context, taskID string, attempt int, afterSeq int64) ([]Event, error) {
	return s.store.PendingEvents(ctx, taskID, attempt, afterSeq)
}

// AckEvents marks a checkpoint delivered.
func (s *Service) AckEvents(ctx context.Context, taskID string, attempt int, seqs []int64) (int64, error) {
	return s.store.AckEvents(ctx, taskID, attempt, seqs)
}

// PruneAckedEvents removes acknowledged events from the Harness volume.
func (s *Service) PruneAckedEvents(ctx context.Context, taskID string, attempt int, throughSeq int64) (int64, error) {
	return s.store.PruneAckedEvents(ctx, taskID, attempt, throughSeq)
}

// RecordProtocolReject persists a recoverable protocol rejection.
func (s *Service) RecordProtocolReject(ctx context.Context, r ProtocolReject) error {
	return s.store.RecordProtocolReject(ctx, r)
}

// Cancel marks a task cancelled before any further action executes.
func (s *Service) Cancel(ctx context.Context, req CancelRequest) (CancelResult, error) {
	if req.TaskID == "" || req.Attempt <= 0 {
		return CancelResult{}, errors.New("harness: task_id and attempt are required")
	}
	task, err := s.store.GetTask(ctx, req.TaskID)
	if err != nil {
		return CancelResult{}, err
	}
	if task.Attempt != req.Attempt {
		return CancelResult{}, ErrStepConflict
	}
	if task.Cleared {
		return CancelResult{TaskID: task.ID, Attempt: task.Attempt, Marked: false, Status: task.Status}, nil
	}
	if task.TerminalState == TaskInterrupted {
		// Interrupted is not terminal for 09, so a later cancel still has to
		// report an effective mark for cancelPending to seal it as cancelled.
		return CancelResult{TaskID: task.ID, Attempt: task.Attempt, Marked: true, Status: task.Status}, nil
	}
	if task.closed() {
		return CancelResult{TaskID: task.ID, Attempt: task.Attempt, Marked: false, Status: task.Status}, nil
	}
	marked, err := s.store.RequestCancel(ctx, req.TaskID)
	if err != nil {
		return CancelResult{}, err
	}
	if marked {
		s.credCache.Delete(req.TaskID)
		s.deleteCaller(req.TaskID)
		_, _ = s.store.AppendEvent(ctx, Event{
			TaskID: task.ID, Attempt: task.Attempt, Type: EventCancelRequested,
			Payload: mustJSON(map[string]any{"task_id": task.ID, "attempt": task.Attempt}),
		})
		task.CancelRequested = true
	}
	return CancelResult{TaskID: task.ID, Attempt: task.Attempt, Marked: marked, Status: task.Status}, nil
}

// Clear marks a task cleared before any further action.
func (s *Service) Clear(ctx context.Context, req CancelRequest) (CancelResult, error) {
	if req.TaskID == "" || req.Attempt <= 0 {
		return CancelResult{}, errors.New("harness: task_id and attempt are required")
	}
	task, err := s.store.GetTask(ctx, req.TaskID)
	if err != nil {
		return CancelResult{}, err
	}
	if task.Attempt != req.Attempt {
		return CancelResult{}, ErrStepConflict
	}
	if task.closed() {
		return CancelResult{TaskID: task.ID, Attempt: task.Attempt, Marked: false, Status: task.Status}, nil
	}
	marked, err := s.store.RequestClear(ctx, req.TaskID)
	if err != nil {
		return CancelResult{}, err
	}
	if marked {
		s.credCache.Delete(req.TaskID)
		s.deleteCaller(req.TaskID)
		_, _ = s.store.AppendEvent(ctx, Event{
			TaskID: task.ID, Attempt: task.Attempt, Type: EventCleared,
			Payload: mustJSON(map[string]any{"task_id": task.ID, "attempt": task.Attempt}),
		})
		task.Cleared = true
		task.Status = TaskCleared
	}
	return CancelResult{TaskID: task.ID, Attempt: task.Attempt, Marked: marked, Status: task.Status}, nil
}

// CommitTerminal commits a terminal state exactly once and appends the
// terminal event.
func (s *Service) CommitTerminal(ctx context.Context, taskID string, attempt int, state TaskStatus) (bool, error) {
	return s.CommitTerminalReason(ctx, taskID, attempt, state, "")
}

// CommitTerminalReason commits a terminal state exactly once and appends the
// terminal event atomically with any final events. before reaches the
// subscriber only together with the terminal event, so a held success
// conclusion is never published without a committed terminal.
func (s *Service) CommitTerminalReason(ctx context.Context, taskID string, attempt int, state TaskStatus, reason string, before ...Event) (bool, error) {
	return s.CommitTerminalResult(ctx, taskID, attempt, state, reason, "", before...)
}

// CommitTerminalResult is CommitTerminalReason with the completed model
// content. The content is part of the terminal event payload, so a backend
// that reads the task after a lost response gets the answer with the outcome.
func (s *Service) CommitTerminalResult(ctx context.Context, taskID string, attempt int, state TaskStatus, reason, result string, before ...Event) (bool, error) {
	if taskID == "" || attempt <= 0 {
		return false, errors.New("harness: task_id and attempt are required")
	}
	if !committableTerminal(state) {
		return false, errors.New("harness: terminal state must be terminal")
	}
	events := append([]Event(nil), before...)
	for i := range events {
		events[i].TaskID = taskID
		events[i].Attempt = attempt
	}
	payload := map[string]any{
		"task_id": taskID, "attempt": attempt, "state": string(state), "reason": reason,
	}
	if result != "" {
		payload["content"] = result
	}
	events = append(events, Event{
		TaskID: taskID, Attempt: attempt, Type: EventTerminal,
		Payload: mustJSON(payload),
	})
	committed, err := s.store.CommitTerminalEvents(ctx, taskID, attempt, state, events)
	if err != nil {
		return false, err
	}
	if committed {
		s.credCache.Delete(taskID)
		s.deleteCaller(taskID)
	}
	return committed, nil
}

func (s *Service) roleAllowed(role TaskRole) bool {
	if len(s.allowedRoles) == 0 {
		return true
	}
	return s.allowedRoles[role]
}

// Credential returns the task's model credential, fetching and validating it
// from the backend on a cache miss.
func (s *Service) Credential(ctx context.Context, taskID string, attempt int) (Credential, error) {
	if taskID == "" || attempt <= 0 {
		return Credential{}, errors.New("harness: task_id and attempt are required")
	}
	task, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return Credential{}, err
	}
	if task.Attempt != attempt {
		return Credential{}, ErrStepConflict
	}
	if !s.roleAllowed(task.Role) {
		return Credential{}, ErrActionNotExecutable
	}
	if task.closed() || task.CancelRequested || task.Cleared {
		return Credential{}, ErrActionNotExecutable
	}
	if !task.Deadline.After(s.now().UTC()) {
		return Credential{}, ErrActionNotExecutable
	}
	if cred, ok := s.credCache.Get(taskID); ok {
		return cred, nil
	}
	if s.credentials == nil {
		return Credential{}, errors.New("harness: credential provider is required")
	}
	cred, err := s.credentials.IssueCredential(ctx, task.Role, CredentialRequest{TaskID: taskID, Attempt: attempt})
	if err != nil {
		return Credential{}, err
	}
	if err := ValidateCredential(cred); err != nil {
		return Credential{}, err
	}
	s.credCache.Set(taskID, cred)
	return cred, nil
}

// ExecuteTool grants one tool call and returns its proven result. The same
// call ID never receives a second write grant.
func (s *Service) ExecuteTool(ctx context.Context, req ToolRequest) (ToolResult, bool, error) {
	if req.TaskID == "" || req.Attempt <= 0 || req.CallID == "" || req.Name == "" {
		return ToolResult{}, false, errors.New("harness: task_id, attempt, call_id and tool name are required")
	}
	var params map[string]any
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return ToolResult{}, false, fmt.Errorf("harness: tool params must be a JSON object: %w", err)
	}
	if scan := ScanCredentials(string(req.Params)); scan.Detected {
		return ToolResult{}, false, &CredentialDetectedError{Kinds: scan.Kinds}
	}
	task, err := s.store.GetTask(ctx, req.TaskID)
	if err != nil {
		return ToolResult{}, false, err
	}
	if task.Attempt != req.Attempt {
		return ToolResult{}, false, ErrStepConflict
	}
	if !s.roleAllowed(task.Role) {
		return ToolResult{}, false, ErrActionNotExecutable
	}
	// A call that already committed keeps its proven result even after the
	// cancel mark; only a new grant is fenced.
	existing, err := s.store.GetToolCall(ctx, req.TaskID, req.Attempt, req.CallID)
	if err == nil {
		if existing.Name != req.Name || existing.Args != string(req.Params) {
			return ToolResult{}, false, ErrToolCallConflict
		}
		if existing.State == ToolCallCompleted {
			if existing.Result != nil {
				return *existing.Result, true, nil
			}
			return ToolResult{CallID: req.CallID, OK: false, Error: "stored tool result missing"}, true, nil
		}
		if task.closed() || task.CancelRequested || task.Cleared {
			return ToolResult{}, false, ErrActionNotExecutable
		}
		return ToolResult{}, false, ErrAcceptanceUnknown
	}
	if !errors.Is(err, ErrToolCallNotFound) {
		return ToolResult{}, false, err
	}
	if task.closed() || task.CancelRequested || task.Cleared {
		return ToolResult{}, false, ErrActionNotExecutable
	}
	if !task.Deadline.After(s.now().UTC()) {
		return ToolResult{}, false, ErrActionNotExecutable
	}

	now := s.now().UTC()
	if err := task.Budget.CheckToolStep(BudgetUsage{
		Rounds: task.RoundsUsed, ToolCalls: task.ToolsUsed, Tokens: task.TokensUsed, StartedAt: task.CreatedAt,
	}, now); err != nil {
		return ToolResult{}, false, err
	}
	if s.backend == nil {
		return ToolResult{}, false, errors.New("harness: backend client is required")
	}
	call, created, err := s.store.BeginToolCall(ctx, ToolCall{
		TaskID: req.TaskID, Attempt: req.Attempt, CallID: req.CallID, Name: req.Name,
		Args: string(req.Params), State: ToolCallDispatching, GrantedAt: now, UpdatedAt: now,
	})
	if err != nil {
		return ToolResult{}, false, err
	}
	if !created {
		if call.State == ToolCallCompleted && call.Result != nil {
			return *call.Result, true, nil
		}
		return ToolResult{}, false, ErrAcceptanceUnknown
	}
	// The grant is durable before the backend call, so tool progress is real.
	_, _ = s.store.AppendEvent(ctx, Event{
		TaskID: req.TaskID, Attempt: req.Attempt, Type: EventToolGranted,
		Payload: mustJSON(map[string]any{"call_id": req.CallID, "name": req.Name}),
	})
	// The backend call can outlive the caller's context (API replacement,
	// timeout, cancel). Bookkeeping must still commit the proven outcome, so it
	// uses a context that is not cancelled with the request.
	bookkeeping := context.WithoutCancel(ctx)
	started := time.Now()
	toolCtx, cancel := s.callContext(ctx, task)
	defer cancel()
	result, err := s.backend.ExecuteTool(toolCtx, task.Role, req)
	if err != nil {
		call.State = ToolCallUnknown
		call.Error = redactErrorText(err)
		call.UpdatedAt = s.now().UTC()
		_ = s.store.UpdateToolCall(bookkeeping, call)
		_ = s.store.UpdateTaskProgress(bookkeeping, task.ID, task.Attempt, task.RoundsUsed, task.ToolsUsed, task.TokensUsed, TaskInterrupted)
		_, _ = s.store.AppendEvent(bookkeeping, Event{
			TaskID: task.ID, Attempt: task.Attempt, Type: EventToolResult,
			Payload: mustJSON(map[string]any{
				"call_id": req.CallID, "name": req.Name, "args": string(req.Params),
				"state": string(ToolCallUnknown), "reason": redactErrorText(err),
				"duration_ms": time.Since(started).Milliseconds(),
			}),
		})
		return ToolResult{}, false, fmt.Errorf("%w: %s", ErrAcceptanceUnknown, redactErrorText(err))
	}
	if scan := scanToolResult(result); scan.Detected {
		call.State = ToolCallUnknown
		call.Error = credentialDetectedMarker
		call.UpdatedAt = s.now().UTC()
		_ = s.store.UpdateToolCall(bookkeeping, call)
		_ = s.store.UpdateTaskProgress(bookkeeping, task.ID, task.Attempt, task.RoundsUsed, task.ToolsUsed, task.TokensUsed, TaskInterrupted)
		_, _ = s.store.AppendEvent(bookkeeping, Event{
			TaskID: task.ID, Attempt: task.Attempt, Type: EventToolResult,
			Payload: mustJSON(map[string]any{
				"call_id": req.CallID, "name": req.Name, "args": string(req.Params),
				"state": string(ToolCallUnknown), "reason": "credential_detected",
				"duration_ms": time.Since(started).Milliseconds(),
			}),
		})
		return ToolResult{}, false, &CredentialDetectedError{Kinds: scan.Kinds}
	}
	if result.CallID == "" {
		result.CallID = req.CallID
	}
	call.State = ToolCallCompleted
	call.Result = &result
	call.UpdatedAt = s.now().UTC()
	if err := s.store.UpdateToolCall(bookkeeping, call); err != nil {
		return ToolResult{}, false, err
	}
	if err := s.store.UpdateTaskProgress(bookkeeping, task.ID, task.Attempt, task.RoundsUsed, task.ToolsUsed+1, task.TokensUsed, TaskRunning); err != nil {
		return ToolResult{}, false, err
	}
	_, _ = s.store.AppendEvent(bookkeeping, Event{
		TaskID: task.ID, Attempt: task.Attempt, Type: EventToolResult,
		Payload: mustJSON(map[string]any{
			"call_id": req.CallID, "name": req.Name, "args": string(req.Params),
			"state": harnessToolResultEventState(result), "ok": result.OK,
			"result":      capToolResult(string(result.Payload), maxToolResultBytes),
			"duration_ms": time.Since(started).Milliseconds(),
		}),
	})
	return result, false, nil
}

// harnessToolResultEventState maps transport/business outcome to S2 tool state
// without importing store (store depends on harness for credential scanning).
func harnessToolResultEventState(result ToolResult) string {
	if !result.OK || strings.TrimSpace(result.Error) != "" {
		return "failed"
	}
	trimmed := strings.TrimSpace(string(result.Payload))
	if trimmed == "" || trimmed[0] != '{' {
		return "completed"
	}
	var m map[string]any
	if json.Unmarshal([]byte(trimmed), &m) != nil || m == nil {
		return "completed"
	}
	if raw, exists := m["error"]; exists && raw != nil {
		switch v := raw.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				return "failed"
			}
		case bool:
			if v {
				return "failed"
			}
		default:
			return "failed"
		}
	}
	return "completed"
}

// RunStep executes one bounded model step with a durable dispatch marker.
func (s *Service) RunStep(ctx context.Context, req StepRequest) (StepResult, error) {
	if req.Request == nil {
		return StepResult{}, stepErrorf("request is required")
	}
	if req.TaskID == "" || req.Attempt <= 0 || req.StepNo <= 0 {
		return StepResult{}, stepErrorf("task_id, attempt and step_no are required")
	}
	task, err := s.store.GetTask(ctx, req.TaskID)
	if err != nil {
		return StepResult{}, err
	}
	if task.Attempt != req.Attempt {
		return StepResult{}, ErrStepConflict
	}
	if !s.roleAllowed(task.Role) {
		return StepResult{}, ErrActionNotExecutable
	}
	if task.closed() {
		return StepResult{}, ErrActionNotExecutable
	}
	if task.CancelRequested || task.Cleared {
		return StepResult{}, ErrActionNotExecutable
	}
	now := s.now().UTC()
	if !task.Deadline.After(now) {
		return StepResult{}, ErrActionNotExecutable
	}
	// Replaying a proven completed step (identical request digest) spends zero
	// new upstream budget, so budget exhaustion on later turns must not block
	// durable replay before BeginStep.
	replayOnly := false
	if existingStep, getErr := s.store.GetStep(context.WithoutCancel(ctx), task.ID, task.Attempt, req.StepNo); getErr == nil &&
		existingStep.State == StepCompleted && existingStep.RequestDigest == hashRequest(req.Request) {
		replayOnly = true
	}
	if !req.skipModelBudget && !replayOnly {
		if err := task.Budget.CheckModelStep(BudgetUsage{
			Rounds: task.RoundsUsed, ToolCalls: task.ToolsUsed, Tokens: task.TokensUsed, StartedAt: task.CreatedAt,
		}, now); err != nil {
			return StepResult{}, err
		}
	}
	outputBudget := task.Budget.MaxTotalTokens
	if task.Budget.OutputBudget > 0 {
		outputBudget = task.Budget.OutputBudget
	}
	if s.caller == nil && s.newCaller != nil {
		if err := checkProcessOutputBudget(outputBudget); err != nil {
			return StepResult{}, err
		}
	}
	caller, err := s.callerFor(ctx, task)
	if err != nil {
		return StepResult{}, err
	}
	if err := checkCallerOutputBudget(caller, outputBudget); err != nil {
		return StepResult{}, err
	}

	step, start, err := s.store.BeginStep(ctx, Step{
		TaskID: req.TaskID, Attempt: req.Attempt, StepNo: req.StepNo, Kind: req.Kind,
		RequestDigest: hashRequest(req.Request),
	})
	if err != nil {
		return StepResult{}, err
	}
	bookkeeping := context.WithoutCancel(ctx)
	switch start {
	case StepStartReplay:
		return StepResult{Step: step, Response: step.Result, Replay: true}, nil
	case StepStartUnknown:
		_ = s.store.UpdateTaskProgress(bookkeeping, task.ID, task.Attempt, task.RoundsUsed, task.ToolsUsed, task.TokensUsed, TaskInterrupted)
		_, _ = s.store.AppendEvent(bookkeeping, Event{
			TaskID: task.ID, Attempt: task.Attempt, Type: EventStepUnknown,
			Payload: mustJSON(map[string]any{"step_no": step.StepNo, "state": string(step.State)}),
		})
		return StepResult{Step: step}, fmt.Errorf("%w: step %d is %s", ErrAcceptanceUnknown, req.StepNo, step.State)
	}

	approvedTokens := task.Budget.MaxTotalTokens
	if task.Budget.OutputBudget > 0 {
		approvedTokens = task.Budget.OutputBudget
	}
	for {
		callCtx, cancel := s.callContext(ctx, task)
		callCtx = withModelTrace(callCtx, req.TaskID, req.Attempt, req.StepNo)
		clone := *req.Request
		clone.Ctx = callCtx
		clone.MaxTokens = &approvedTokens
		var resp *mcp.LLMResponse
		var callErr error
		if req.Kind == StepStream {
			if req.OnEvent != nil {
				eventCaller, ok := caller.(EventModelCaller)
				if !ok {
					cancel()
					return StepResult{Step: step}, stepErrorf("model caller does not support stream events")
				}
				resp, callErr = eventCaller.CallWithRequestStreamEvents(callCtx, &clone, req.OnChunk, req.OnEvent)
			} else {
				streamCaller, ok := caller.(StreamModelCaller)
				if !ok {
					cancel()
					return StepResult{Step: step}, stepErrorf("model caller does not support streaming")
				}
				resp, callErr = streamCaller.CallWithRequestStreamFull(callCtx, &clone, req.OnChunk)
			}
		} else {
			resp, callErr = caller.CallWithRequestFull(&clone)
		}
		cancel()

		if callErr == nil {
			if scan := scanLLMResponse(resp); scan.Detected {
				step.State = StepFailed
				step.Result = nil
				step.ErrorText = credentialDetectedMarker
				step.UpdatedAt = s.now().UTC()
				_ = s.store.UpdateStep(bookkeeping, step)
				_ = s.store.UpdateTaskProgress(bookkeeping, task.ID, task.Attempt, task.RoundsUsed, task.ToolsUsed, task.TokensUsed, TaskFailed)
				_, _ = s.store.AppendEvent(bookkeeping, Event{
					TaskID: task.ID, Attempt: task.Attempt, Type: EventStepFailed,
					Payload: mustJSON(map[string]any{"step_no": step.StepNo, "attempt": step.Attempts, "reason": "credential_detected"}),
				})
				return StepResult{Step: step}, &CredentialDetectedError{Kinds: scan.Kinds}
			}
			step.State = StepCompleted
			step.Result = resp
			step.ErrorText = ""
			step.NotAccepted = false
			step.UpdatedAt = s.now().UTC()
			step.UsageTokens = responseTokens(resp, req.Request)
			if err := s.store.UpdateStep(bookkeeping, step); err != nil {
				return StepResult{Step: step}, err
			}
			_, _ = s.store.AppendEvent(bookkeeping, Event{
				TaskID: task.ID, Attempt: task.Attempt, Type: EventStepCompleted,
				Payload: mustJSON(map[string]any{"step_no": step.StepNo, "kind": string(step.Kind), "attempts": step.Attempts}),
			})
			return StepResult{Step: step, Response: resp}, nil
		}

		classified := ClassifyCallError(callErr)
		canRetry := !req.skipModelBudget && classified != nil && !classified.Accepted && !classified.Unknown &&
			!isUpstreamModelRejection(callErr) && step.Attempts < s.maxStepAttempts
		if canRetry {
			status, stopErr := s.retryForbidden(ctx, task)
			if stopErr != nil {
				return s.stopBeforeRetry(ctx, task, step, callErr, status, stopErr)
			}
			step.State = StepRetrying
			step.NotAccepted = true
			step.ErrorText = redactErrorText(callErr)
			step.UpdatedAt = s.now().UTC()
			if err := s.store.UpdateStep(bookkeeping, step); err != nil {
				return StepResult{Step: step}, err
			}
			_, _ = s.store.AppendEvent(bookkeeping, Event{
				TaskID: task.ID, Attempt: task.Attempt, Type: EventStepRetry,
				Payload: mustJSON(map[string]any{"step_no": step.StepNo, "attempt": step.Attempts, "reason": redactErrorText(callErr)}),
			})
			step.Attempts++
			step.MarkerAt = s.now().UTC()
			step.State = StepDispatching
			step.NotAccepted = false
			if err := s.store.UpdateStep(bookkeeping, step); err != nil {
				return StepResult{Step: step}, err
			}
			continue
		}

		if classified != nil && (classified.Unknown || classified.Accepted) {
			step.State = StepUnknown
			step.ErrorText = redactErrorText(callErr)
			step.UpdatedAt = s.now().UTC()
			_ = s.store.UpdateStep(bookkeeping, step)
			_ = s.store.UpdateTaskProgress(bookkeeping, task.ID, task.Attempt, task.RoundsUsed, task.ToolsUsed, task.TokensUsed, TaskInterrupted)
			_, _ = s.store.AppendEvent(bookkeeping, Event{
				TaskID: task.ID, Attempt: task.Attempt, Type: EventStepUnknown,
				Payload: mustJSON(map[string]any{"step_no": step.StepNo, "attempt": step.Attempts, "reason": redactErrorText(callErr)}),
			})
			return StepResult{Step: step}, fmt.Errorf("%w: %s", ErrAcceptanceUnknown, redactErrorText(callErr))
		}

		step.State = StepFailed
		step.ErrorText = redactErrorText(callErr)
		step.UpdatedAt = s.now().UTC()
		_ = s.store.UpdateStep(bookkeeping, step)
		_ = s.store.UpdateTaskProgress(bookkeeping, task.ID, task.Attempt, task.RoundsUsed, task.ToolsUsed, task.TokensUsed, TaskFailed)
		_, _ = s.store.AppendEvent(bookkeeping, Event{
			TaskID: task.ID, Attempt: task.Attempt, Type: EventStepFailed,
			Payload: mustJSON(map[string]any{"step_no": step.StepNo, "attempt": step.Attempts, "reason": redactErrorText(callErr)}),
		})
		return StepResult{Step: step}, redactError(callErr)
	}
}

// retryForbidden re-checks the caller context, the durable task state and the
// budget before any paid retry. A non-empty status is the state to record when
// the retry stops.
func (s *Service) retryForbidden(ctx context.Context, task Task) (TaskStatus, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	latest, err := s.store.GetTask(ctx, task.ID)
	if err != nil {
		return "", err
	}
	if latest.Attempt != task.Attempt {
		return "", ErrStepConflict
	}
	if latest.closed() || latest.CancelRequested || latest.Cleared {
		return "", ErrActionNotExecutable
	}
	now := s.now().UTC()
	if !latest.Deadline.After(now) {
		return TaskInterrupted, ErrActionNotExecutable
	}
	if err := latest.Budget.CheckModelStep(BudgetUsage{
		Rounds: latest.RoundsUsed, ToolCalls: latest.ToolsUsed, Tokens: latest.TokensUsed, StartedAt: latest.CreatedAt,
	}, now); err != nil {
		return TaskInterrupted, err
	}
	return "", nil
}

// stopBeforeRetry records the failed step without another upstream call. The
// task keeps its cancel/clear state; deadline and budget exhaustion become
// interrupted. The latest task is reloaded so consumed budget is preserved.
func (s *Service) stopBeforeRetry(ctx context.Context, task Task, step Step, callErr error, status TaskStatus, reason error) (StepResult, error) {
	bookkeeping := context.WithoutCancel(ctx)
	step.State = StepFailed
	step.NotAccepted = true
	step.ErrorText = redactErrorText(callErr)
	if reason != nil {
		step.ErrorText = strings.TrimSpace(step.ErrorText + "; retry stopped: " + redactErrorText(reason))
	}
	step.UpdatedAt = s.now().UTC()
	if err := s.store.UpdateStep(bookkeeping, step); err != nil {
		return StepResult{Step: step}, err
	}
	if latest, err := s.store.GetTask(bookkeeping, task.ID); err == nil {
		task = latest
	}
	if status != "" {
		_ = s.store.UpdateTaskProgress(bookkeeping, task.ID, task.Attempt, task.RoundsUsed, task.ToolsUsed, task.TokensUsed, status)
	}
	_, _ = s.store.AppendEvent(bookkeeping, Event{
		TaskID: task.ID, Attempt: task.Attempt, Type: EventStepFailed,
		Payload: mustJSON(map[string]any{"step_no": step.StepNo, "attempt": step.Attempts, "reason": step.ErrorText}),
	})
	return StepResult{Step: step}, reason
}

func (s *Service) callerFor(ctx context.Context, task Task) (ModelCaller, error) {
	if s.caller != nil {
		return s.caller, nil
	}
	s.callersMu.Lock()
	caller, ok := s.callers[task.ID]
	s.callersMu.Unlock()
	if ok {
		return caller, nil
	}
	if s.newCaller == nil {
		return nil, stepErrorf("model caller is required")
	}
	cred, err := s.Credential(ctx, task.ID, task.Attempt)
	if err != nil {
		return nil, err
	}
	caller, err = s.newCaller(cred, task.Budget)
	if err != nil {
		return nil, err
	}
	s.callersMu.Lock()
	s.callers[task.ID] = caller
	s.callersMu.Unlock()
	return caller, nil
}

func (s *Service) deleteCaller(taskID string) {
	s.callersMu.Lock()
	delete(s.callers, taskID)
	s.callersMu.Unlock()
}

func (s *Service) callContext(ctx context.Context, task Task) (context.Context, context.CancelFunc) {
	deadline := task.Deadline
	if task.Budget.WallTimeout > 0 {
		if wall := task.CreatedAt.Add(task.Budget.WallTimeout); wall.Before(deadline) {
			deadline = wall
		}
	}
	if !deadline.After(s.now()) {
		return context.WithCancel(ctx)
	}
	return context.WithDeadline(ctx, deadline)
}

func responseTokens(resp *mcp.LLMResponse, req *mcp.Request) int {
	if resp != nil && resp.Usage != nil && resp.Usage.Present {
		if resp.Usage.TotalTokens > 0 {
			return resp.Usage.TotalTokens
		}
		return resp.Usage.PromptTokens + resp.Usage.CompletionTokens
	}
	total := 0
	if req != nil {
		for _, msg := range req.Messages {
			total += len(msg.Content) + len(msg.ReasoningContent)
			for _, call := range msg.ToolCalls {
				total += len(call.Function.Name) + len(call.Function.Arguments)
			}
		}
	}
	if resp != nil {
		total += len(resp.Content)
	}
	return total / 4
}

// scanToolResult scans a backend tool result before it is returned or persisted.
func scanToolResult(result ToolResult) CredentialScan {
	if scan := ScanToolResultJSON(string(result.Payload)); scan.Detected {
		return scan
	}
	return ScanCredentials(result.Error)
}

// scanLLMResponse scans the decoded text of a response. Scanning its JSON
// encoding would turn a quoted value into api_key: \"...\" and hide it from the
// detector, so every string field is scanned as the text the model sent.
func scanLLMResponse(resp *mcp.LLMResponse) CredentialScan {
	if resp == nil {
		return CredentialScan{}
	}
	clone := *resp
	ids := make([]string, len(resp.ToolCalls))
	if len(resp.ToolCalls) > 0 {
		// Tool-call IDs are opaque correlation keys, not model prose: bare 64-hex provider
		// IDs are allowed while sk-/labelled credentials in IDs are still rejected below.
		clone.ToolCalls = append([]mcp.ToolCall(nil), resp.ToolCalls...)
		for i, tc := range resp.ToolCalls {
			ids[i] = tc.ID
			clone.ToolCalls[i].ID = ""
		}
	}
	data, err := json.Marshal(clone)
	if err != nil {
		return CredentialScan{}
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return CredentialScan{}
	}
	scan := CredentialScan{}
	seen := map[CredentialKind]bool{}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			if s := ScanCredentials(x); s.Detected {
				scan.Detected = true
				for _, kind := range s.Kinds {
					if !seen[kind] {
						seen[kind] = true
						scan.Kinds = append(scan.Kinds, kind)
					}
				}
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(decoded)
	for _, id := range ids {
		if s := scanPlainCredentials(id, false); s.Detected {
			scan.Detected = true
			for _, kind := range s.Kinds {
				if !seen[kind] {
					seen[kind] = true
					scan.Kinds = append(scan.Kinds, kind)
				}
			}
		}
	}
	return scan
}

func redactErrorText(err error) string {
	if err == nil {
		return ""
	}
	if scan := ScanCredentials(err.Error()); scan.Detected {
		return credentialDetectedMarker
	}
	if code, ok := safeModelErrorCode(err); ok {
		return code
	}
	return err.Error()
}

func redactError(err error) error {
	if err == nil {
		return nil
	}
	if scan := ScanCredentials(err.Error()); scan.Detected {
		return &CredentialDetectedError{Kinds: scan.Kinds}
	}
	return err
}

// checkProcessOutputBudget rejects a harness process whose explicit
// AI_MAX_TOKENS differs from the backend-approved value. An unset variable is
// not a mismatch: the approved value is the only source.
func checkProcessOutputBudget(approved int) error {
	raw := strings.TrimSpace(os.Getenv("AI_MAX_TOKENS"))
	if raw == "" {
		return nil
	}
	parsed, err := strconv.Atoi(raw)
	if err != nil || parsed != approved {
		return fmt.Errorf("%w: harness AI_MAX_TOKENS=%q, approved %d", ErrBudgetMismatch, raw, approved)
	}
	return nil
}

// checkCallerOutputBudget rejects a caller whose effective wire cap is below
// the approved value, because the request would silently run at the lower cap.
// A higher cap is not used: every request carries the approved max_tokens.
func checkCallerOutputBudget(caller ModelCaller, approved int) error {
	reporter, ok := caller.(mcp.OutputBudgetReporter)
	if !ok {
		return nil
	}
	if got := reporter.WireOutputBudget(); got < approved {
		return fmt.Errorf("%w: caller output budget %d is below approved %d", ErrBudgetMismatch, got, approved)
	}
	return nil
}

func mustJSON(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return data
}
