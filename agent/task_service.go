package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"nofx/harness"
	"nofx/store"
	"nofx/trader"
)

var (
	// ErrCredentialInput rejects a message that carries credential-like input
	// before a task is persisted or sent to inference.
	ErrCredentialInput = errors.New("message contains credential-like input")
	// ErrInvalidTaskRequest rejects a malformed task create body.
	ErrInvalidTaskRequest = errors.New("invalid assistant task request")
	// ErrTaskStoreUnavailable means the task domain is not wired.
	ErrTaskStoreUnavailable = errors.New("assistant task store is not configured")
	// ErrProposalTargetRequired rejects standalone confirm directives that do
	// not point to a specific confirmation card.
	ErrProposalTargetRequired = errors.New("standalone confirm directive requires a specific proposal card")
)

// isStandaloneProposalDirective matches narrow standalone directives only:
// exact 确认, case-insensitive confirm, or anchored prop_<id> (after trimming and
// stripping at most one trailing ./。/!/！). Normal questions never match.
func isStandaloneProposalDirective(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" {
		return false
	}
	r := []rune(s)
	switch r[len(r)-1] {
	case '.', '。', '!', '！':
		s = strings.TrimSpace(string(r[:len(r)-1]))
	}
	if s == "确认" || strings.EqualFold(s, "confirm") {
		return true
	}
	if !strings.HasPrefix(s, "prop_") {
		return false
	}
	rest := s[len("prop_"):]
	if rest == "" {
		return false
	}
	for _, c := range rest {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// CreateTaskRequest is the validated public create payload.
type CreateTaskRequest struct {
	RequestID        string
	Message          string
	Lang             string
	ModelID          string
	SessionVersion   int64
	WorkspaceContext *WorkspaceContext
	PositionRefRaw   json.RawMessage
}

// CreateTaskResult is the create response body source.
type CreateTaskResult struct {
	Task           store.AgentTask
	Created        bool
	Cleared        bool
	SessionVersion int64
	CancelledTasks int64
}

// AgentTaskView is the public task summary.
type AgentTaskView struct {
	TaskID              string     `json:"task_id"`
	State               string     `json:"state"`
	TerminalReason      string     `json:"terminal_reason,omitempty"`
	TerminalCommittedAt *time.Time `json:"terminal_committed_at,omitempty"`
	SessionVersion      int64      `json:"session_version"`
	CancelRequested     bool       `json:"cancel_requested"`
	LastSeq             int64      `json:"last_seq"`
	ModelID             string     `json:"model_id"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// AgentSessionView is the current session and its tasks.
type AgentSessionView struct {
	SessionVersion int64           `json:"session_version"`
	Channel        string          `json:"channel"`
	Tasks          []AgentTaskView `json:"tasks"`
	// PendingProposals are the caller's unexpired cards, so a rebuilt API or a
	// reloaded page can restore them.
	PendingProposals []ActionProposal `json:"pending_proposals"`
	// RecentProposals are the latest cards (any status) in this session
	// generation, so the client can reconcile stale local pending cards.
	RecentProposals []ActionProposal `json:"recent_proposals"`
}

// AgentTaskEventsView is the events read model. Snapshot is set when the
// client cursor is behind the compressed terminal snapshot.
type AgentTaskEventsView struct {
	TaskID              string                   `json:"task_id"`
	SessionVersion      int64                    `json:"session_version"`
	State               string                   `json:"state"`
	TerminalReason      string                   `json:"terminal_reason,omitempty"`
	TerminalCommittedAt *time.Time               `json:"terminal_committed_at,omitempty"`
	CancelRequested     bool                     `json:"cancel_requested"`
	LastSeq             int64                    `json:"last_seq"`
	SnapshotSeq         int64                    `json:"snapshot_seq"`
	ResumeFrom          int64                    `json:"resume_from"`
	Snapshot            *store.AgentTaskSnapshot `json:"snapshot,omitempty"`
	Events              []store.AgentTaskEvent   `json:"events"`
}

type agentTaskInput struct {
	Message          string            `json:"message"`
	Lang             string            `json:"lang"`
	ModelID          string            `json:"model_id"`
	ModelRevision    string            `json:"model_revision"`
	ReasoningEffort  string            `json:"reasoning_effort,omitempty"`
	WorkspaceContext *WorkspaceContext `json:"workspace_context,omitempty"`
}

type agentTaskDigest struct {
	Message string `json:"message"`
	Lang    string `json:"lang"`
	ModelID string `json:"model_id"`
	Focus   string `json:"focus,omitempty"`
}

// TaskService is the assistant task domain: persistence, session generation,
// model binding and the Harness runner. The HTTP layer only translates status
// codes and bodies.
type TaskService struct {
	agent  *Agent
	tasks  *store.AgentTaskStore
	runner *TaskRunner
	log    *slog.Logger
}

// NewTaskService builds the task domain for an Agent.
func NewTaskService(a *Agent, logger *slog.Logger) *TaskService {
	if logger == nil {
		logger = slog.Default()
	}
	svc := &TaskService{agent: a, log: logger}
	if a != nil && a.store != nil {
		svc.tasks = a.store.AgentTask()
		svc.runner = NewTaskRunner(a.store, svc.tasks, logger)
		svc.runner.agent = a
		svc.runner.done = a.stopCh
		svc.runner.Start()
	}
	return svc
}

// SetSubmitter wires the Harness boundary. A nil submitter leaves tasks queued.
func (s *TaskService) SetSubmitter(sub harness.TaskSubmitter) {
	if s == nil || s.runner == nil {
		return
	}
	s.runner.SetSubmitter(sub)
}

// Tasks exposes the store for tests and internal adapters.
func (s *TaskService) Tasks() *store.AgentTaskStore {
	if s == nil {
		return nil
	}
	return s.tasks
}

// RunOnce drives one runner pass synchronously. It is the test seam and the
// body of Kick.
func (s *TaskService) RunOnce(ctx context.Context) {
	if s == nil || s.runner == nil {
		return
	}
	s.runner.RunOnce(ctx)
}

// Create persists one idempotent task and kicks the runner. A `/clear` message
// clears the session without requiring a model.
func (s *TaskService) Create(ctx context.Context, storeUserID string, req CreateTaskRequest) (CreateTaskResult, error) {
	if s == nil || s.agent == nil || s.agent.store == nil || s.tasks == nil {
		return CreateTaskResult{}, ErrTaskStoreUnavailable
	}
	userID := normalizeWorkspaceStoreUserID(storeUserID)
	if strings.TrimSpace(req.RequestID) == "" {
		return CreateTaskResult{}, fmt.Errorf("%w: request_id is required", ErrInvalidTaskRequest)
	}
	if len(req.RequestID) > 128 {
		return CreateTaskResult{}, fmt.Errorf("%w: request_id is too long", ErrInvalidTaskRequest)
	}
	current, err := s.tasks.CurrentGeneration(ctx, userID, store.AgentTaskChannelWeb)
	if err != nil {
		return CreateTaskResult{}, err
	}
	if req.SessionVersion != current {
		return CreateTaskResult{}, store.ErrAgentTaskStaleGeneration
	}
	lang, text := splitLangPrefix(req.Message, s.defaultLang(req.Lang))
	if strings.TrimSpace(text) == "/clear" {
		result, err := s.tasks.ClearSession(ctx, userID, store.AgentTaskChannelWeb, current)
		if err != nil {
			return CreateTaskResult{}, err
		}
		s.agent.clearConversationState(userID, SessionUserIDFromKey(userID))
		s.kick()
		return CreateTaskResult{
			Cleared: true, SessionVersion: result.Generation, CancelledTasks: result.Cancelled,
		}, nil
	}
	if isStandaloneProposalDirective(text) {
		return CreateTaskResult{}, ErrProposalTargetRequired
	}
	if strings.TrimSpace(text) == "" {
		return CreateTaskResult{}, fmt.Errorf("%w: message is required", ErrInvalidTaskRequest)
	}
	if strings.TrimSpace(req.ModelID) == "" {
		return CreateTaskResult{}, ErrModelNotConfigured
	}
	if scan := harness.ScanCredentials(text); scan.Detected {
		return CreateTaskResult{}, ErrCredentialInput
	}
	model, err := s.agent.store.AIModel().GetOwned(userID, strings.TrimSpace(req.ModelID))
	if err != nil || model == nil || !model.Usable() {
		return CreateTaskResult{}, ErrModelUnavailable
	}
	var rawRef *PositionRef
	if req.PositionRefRaw != nil {
		parsed, perr := parsePositionRefRaw(req.PositionRefRaw)
		if perr != nil {
			return CreateTaskResult{}, perr
		}
		rawRef = parsed
	} else if req.WorkspaceContext != nil && req.WorkspaceContext.PositionRef != nil {
		cp := *req.WorkspaceContext.PositionRef
		rawRef = &cp
	}
	wcForFocus := req.WorkspaceContext
	if rawRef != nil {
		verifiedRef, lc, verr := validatePositionRef(s.agent.store, userID, req.WorkspaceContext, rawRef)
		if verr != nil {
			return CreateTaskResult{}, verr
		}
		if wcForFocus != nil {
			cp := *wcForFocus
			cp.ActiveSymbol = lc.Contract
			cp.PositionRef = verifiedRef
			wcForFocus = &cp
		}
	}
	focus := sanitizeWorkspaceContextLogged(s.agent.store, userID, wcForFocus, s.log)
	revision := modelRevision(model)
	input, err := json.Marshal(agentTaskInput{
		Message: text, Lang: lang, ModelID: model.ID, ModelRevision: revision,
		ReasoningEffort: model.ReasoningEffort, WorkspaceContext: focus,
	})
	if err != nil {
		return CreateTaskResult{}, err
	}
	focusJSON, err := json.Marshal(focus)
	if err != nil {
		return CreateTaskResult{}, err
	}
	digest := taskRequestDigest(text, lang, model.ID, focus)
	task, created, err := s.tasks.CreateTask(ctx, store.CreateAgentTaskRequest{
		ID: store.NewAgentTaskID(), UserID: userID, Channel: store.AgentTaskChannelWeb,
		SessionGeneration: current, RequestID: req.RequestID, RequestDigest: digest,
		Role: store.AgentTaskRoleAssistant, ModelID: model.ID, ModelRevision: revision,
		ReasoningEffort: model.ReasoningEffort, InputJSON: string(input),
		WorkspaceFocusJSON: string(focusJSON), Deadline: time.Now().Add(store.AgentTaskTimeout).UTC(),
	})
	if err != nil {
		return CreateTaskResult{}, err
	}
	if created {
		s.kick()
	}
	return CreateTaskResult{Task: task, Created: created}, nil
}

// Session returns the current generation and its tasks.
func (s *TaskService) Session(ctx context.Context, storeUserID string) (AgentSessionView, error) {
	if s == nil || s.tasks == nil {
		return AgentSessionView{}, ErrTaskStoreUnavailable
	}
	if s.runner != nil {
		s.runner.expireOverdue(ctx)
	} else if _, err := s.tasks.ExpireOverdue(ctx); err != nil {
		return AgentSessionView{}, err
	}
	userID := normalizeWorkspaceStoreUserID(storeUserID)
	generation, err := s.tasks.CurrentGeneration(ctx, userID, store.AgentTaskChannelWeb)
	if err != nil {
		return AgentSessionView{}, err
	}
	tasks, err := s.tasks.ListSessionTasks(ctx, userID, store.AgentTaskChannelWeb, generation, 50)
	if err != nil {
		return AgentSessionView{}, err
	}
	view := AgentSessionView{
		SessionVersion: generation, Channel: store.AgentTaskChannelWeb,
		Tasks:            make([]AgentTaskView, 0, len(tasks)),
		PendingProposals: []ActionProposal{},
		RecentProposals:  []ActionProposal{},
	}
	if s.agent != nil {
		pending, recent, propErr := s.agent.ensureProposals().listSessionProposals(ctx, userID, store.AgentTaskChannelWeb, generation)
		if propErr != nil {
			return AgentSessionView{}, propErr
		}
		view.PendingProposals = pending
		view.RecentProposals = recent
	}
	for _, task := range tasks {
		view.Tasks = append(view.Tasks, AgentTaskView{
			TaskID: task.ID, State: task.Status, TerminalReason: task.TerminalReason,
			TerminalCommittedAt: task.TerminalCommittedAt, SessionVersion: task.SessionGeneration,
			CancelRequested: task.CancelRequested, LastSeq: task.LastSeq, ModelID: task.ModelID,
			CreatedAt: task.CreatedAt, UpdatedAt: task.UpdatedAt,
		})
	}
	return view, nil
}

// Events enforces overdue deadlines once on entry and returns the task read
// model after a contiguous cursor.
func (s *TaskService) Events(ctx context.Context, storeUserID, taskID string, after int64) (AgentTaskEventsView, error) {
	if s == nil || s.tasks == nil {
		return AgentTaskEventsView{}, ErrTaskStoreUnavailable
	}
	if s.runner != nil {
		s.runner.expireOverdue(ctx)
	} else if _, err := s.tasks.ExpireOverdue(ctx); err != nil {
		return AgentTaskEventsView{}, err
	}
	return s.ReadEventsAfter(ctx, storeUserID, taskID, after)
}

// ReadEventsAfter returns the task read model without running expiry sweeps,
// keeping TaskRunner's ticker as the single sweeper during SSE subscriptions.
func (s *TaskService) ReadEventsAfter(ctx context.Context, storeUserID, taskID string, after int64) (AgentTaskEventsView, error) {
	if s == nil || s.tasks == nil {
		return AgentTaskEventsView{}, ErrTaskStoreUnavailable
	}
	userID := normalizeWorkspaceStoreUserID(storeUserID)
	task, err := s.tasks.GetTaskForUser(ctx, userID, store.AgentTaskChannelWeb, taskID)
	if err != nil {
		return AgentTaskEventsView{}, err
	}
	generation, err := s.tasks.CurrentGeneration(ctx, userID, store.AgentTaskChannelWeb)
	if err != nil {
		return AgentTaskEventsView{}, err
	}
	if task.SessionGeneration != generation {
		return AgentTaskEventsView{}, store.ErrAgentTaskStaleGeneration
	}
	if after < 0 || after > task.LastSeq {
		return AgentTaskEventsView{}, store.ErrAgentTaskInvalidCursor
	}
	resumeFrom := after
	if after < task.SnapshotSeq {
		resumeFrom = task.SnapshotSeq
	}
	events, err := s.tasks.ListTaskEvents(ctx, userID, store.AgentTaskChannelWeb, taskID, resumeFrom, 500)
	if err != nil {
		return AgentTaskEventsView{}, err
	}
	view := AgentTaskEventsView{
		TaskID: task.ID, SessionVersion: generation, State: task.Status,
		TerminalReason: task.TerminalReason, TerminalCommittedAt: task.TerminalCommittedAt,
		CancelRequested: task.CancelRequested, LastSeq: task.LastSeq,
		SnapshotSeq: task.SnapshotSeq, ResumeFrom: resumeFrom,
		Events: make([]store.AgentTaskEvent, 0, len(events)),
	}
	view.Events = append(view.Events, events...)
	if after < task.SnapshotSeq && task.SnapshotJSON != "" {
		var snapshot store.AgentTaskSnapshot
		if err := json.Unmarshal([]byte(task.SnapshotJSON), &snapshot); err != nil {
			return AgentTaskEventsView{}, fmt.Errorf("decode task snapshot: %w", err)
		}
		view.Snapshot = &snapshot
	}
	return view, nil
}

// Cancel marks the task first and kicks the cancellation seal.
func (s *TaskService) Cancel(ctx context.Context, storeUserID, taskID string) (store.CancelAgentTaskResult, error) {
	if s == nil || s.tasks == nil {
		return store.CancelAgentTaskResult{}, ErrTaskStoreUnavailable
	}
	result, err := s.tasks.RequestCancel(ctx, normalizeWorkspaceStoreUserID(storeUserID), store.AgentTaskChannelWeb, taskID)
	if err != nil {
		return result, err
	}
	if result.Marked {
		s.kick()
	}
	return result, nil
}

// Clear advances the session generation and clears the agent's in-memory
// session content. It never needs a model.
func (s *TaskService) Clear(ctx context.Context, storeUserID string, expected int64) (store.ClearAgentSessionResult, error) {
	if s == nil || s.tasks == nil {
		return store.ClearAgentSessionResult{}, ErrTaskStoreUnavailable
	}
	userID := normalizeWorkspaceStoreUserID(storeUserID)
	result, err := s.tasks.ClearSession(ctx, userID, store.AgentTaskChannelWeb, expected)
	if err != nil {
		return result, err
	}
	if s.agent != nil {
		s.agent.clearConversationState(userID, SessionUserIDFromKey(userID))
	}
	s.kick()
	return result, nil
}

func (s *TaskService) kick() {
	if s == nil || s.runner == nil {
		return
	}
	s.runner.Kick()
}

func (s *TaskService) defaultLang(lang string) string {
	lang = strings.TrimSpace(lang)
	if lang == "zh" || lang == "en" {
		return lang
	}
	if s.agent != nil && s.agent.config != nil && strings.TrimSpace(s.agent.config.Language) != "" {
		return s.agent.config.Language
	}
	return "zh"
}

// modelRevision binds the task to the exact model row it was created with. A
// later model edit changes the revision; the task keeps the original.
func modelRevision(model *store.AIModel) string {
	return trader.ModelRevisionOf(model)
}

func taskRequestDigest(message, lang, modelID string, focus *WorkspaceContext) string {
	focusKey := ""
	if focus != nil {
		focusKey = strings.Join([]string{focus.ViewMode, focus.TraderID, focus.StrategyID, focus.ActiveSymbol}, "\x1f")
		if focus.PositionRef != nil {
			focusKey = strings.Join([]string{
				focusKey, focus.PositionRef.PositionSide, focus.PositionRef.LifecycleID,
				strconv.FormatInt(focus.PositionRef.Revision, 10),
			}, "\x1f")
		}
	}
	raw, _ := json.Marshal(agentTaskDigest{Message: message, Lang: lang, ModelID: modelID, Focus: focusKey})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type harnessEventPoller interface {
	FetchEvents(ctx context.Context, taskID string, attempt int, after int64) ([]harness.Event, error)
	AckEvents(ctx context.Context, taskID string, attempt int, seqs []int64) (int64, error)
}

// TaskRunner submits queued tasks, polls Harness events, seals cancels,
// enforces retention, and expires overdue tasks. It holds no model client and
// no per-task state beyond the single-flight flag.
type TaskRunner struct {
	store     *store.Store
	tasks     *store.AgentTaskStore
	agent     *Agent
	log       *slog.Logger
	mu        sync.Mutex
	submitter harness.TaskSubmitter
	running   bool
	pending   bool

	sweepEvery time.Duration
	pollEvery  time.Duration
	done       <-chan struct{}
	stopCh     chan struct{}
	stopOnce   sync.Once
	startOnce  sync.Once
}

func NewTaskRunner(st *store.Store, tasks *store.AgentTaskStore, logger *slog.Logger) *TaskRunner {
	if logger == nil {
		logger = slog.Default()
	}
	return &TaskRunner{
		store: st, tasks: tasks, log: logger,
		sweepEvery: 30 * time.Second, pollEvery: 200 * time.Millisecond, stopCh: make(chan struct{}),
	}
}

// Start begins the periodic sweep and event relay loop. It covers running
// tasks whose events arrive from Harness and tasks whose deadline passes while
// no request touches them.
func (r *TaskRunner) Start() {
	if r == nil || r.tasks == nil {
		return
	}
	r.startOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(r.sweepEvery)
			defer ticker.Stop()
			pollEvery := r.pollEvery
			if pollEvery <= 0 {
				pollEvery = 200 * time.Millisecond
			}
			poller := time.NewTicker(pollEvery)
			defer poller.Stop()
			for {
				select {
				case <-r.stopCh:
					return
				case <-r.done:
					return
				case <-ticker.C:
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					r.RunOnce(ctx)
					cancel()
				case <-poller.C:
					if sub := r.submitterSnapshot(); sub == nil {
						continue
					}
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					r.pollHarnessEvents(ctx)
					cancel()
				}
			}
		}()
	})
}

// Stop ends the periodic sweep. It is safe to call more than once.
func (r *TaskRunner) Stop() {
	if r == nil {
		return
	}
	r.stopOnce.Do(func() { close(r.stopCh) })
}

func (r *TaskRunner) SetSubmitter(sub harness.TaskSubmitter) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.submitter = sub
	r.mu.Unlock()
}

func (r *TaskRunner) submitterSnapshot() harness.TaskSubmitter {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.submitter
}

// Kick runs one pass in the background. Concurrent kicks collapse into one.
func (r *TaskRunner) Kick() {
	if r == nil || r.tasks == nil {
		return
	}
	r.mu.Lock()
	if r.running {
		r.pending = true
		r.mu.Unlock()
		return
	}
	r.running = true
	r.mu.Unlock()
	go func() {
		defer func() {
			r.mu.Lock()
			r.running = false
			r.mu.Unlock()
		}()
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			r.RunOnce(ctx)
			cancel()
			r.mu.Lock()
			if !r.pending {
				r.running = false
				r.mu.Unlock()
				return
			}
			r.pending = false
			r.mu.Unlock()
		}
	}()
}

// RunOnce performs one event relay, expiry, retention, submit, and cancel pass.
func (r *TaskRunner) RunOnce(ctx context.Context) {
	if r == nil || r.tasks == nil {
		return
	}
	r.pollHarnessEvents(ctx)
	r.expireOverdue(ctx)
	if _, _, err := r.tasks.SweepRetention(ctx); err != nil {
		r.log.Warn("agent task retention sweep failed", "error", err)
	}
	r.submitPending(ctx)
	r.cancelPending(ctx)
}

func (r *TaskRunner) expireOverdue(ctx context.Context) {
	sub := r.submitterSnapshot()
	if sub == nil {
		if _, err := r.tasks.ExpireOverdue(ctx); err != nil {
			r.log.Error("agent task expiry failed", "error", err)
		}
		return
	}
	overdue, err := r.tasks.ListOverdue(ctx, 50)
	if err != nil {
		r.log.Error("agent task list overdue failed", "error", err)
		return
	}
	for _, task := range overdue {
		if task.Status == store.AgentTaskRunning {
			if ht, err := sub.TaskStatus(ctx, task.ID); err == nil &&
				ht.TerminalState != "" &&
				!ht.TerminalCommitted.IsZero() &&
				!ht.TerminalCommitted.After(task.DeadlineAt) {
				noPending := true
				if poller, ok := sub.(harnessEventPoller); ok {
					events, fetchErr := poller.FetchEvents(ctx, task.ID, 1, 0)
					noPending = fetchErr == nil && len(events) == 0
				}
				if noPending {
					state, reason := string(ht.TerminalState), "recovered_from_harness"
					if ht.TerminalState == harness.TaskCancelled && !task.CancelRequested {
						state, reason = store.AgentTaskInterrupted, store.AgentTaskReasonCancelled
					}
					if _, commitErr := r.tasks.CommitTerminal(ctx, task.ID, 1, state, reason); commitErr != nil {
						r.log.Error("agent task settle terminal from harness failed", "task_id", task.ID, "error", commitErr)
					}
				}
				// R1c: completed before the deadline; leave open when events still await delivery.
				continue
			}
		}
		if _, err := r.tasks.CommitTerminal(ctx, task.ID, 1, store.AgentTaskInterrupted, store.AgentTaskReasonDeadline); err != nil {
			r.log.Error("agent task overdue seal failed", "task_id", task.ID, "error", err)
		}
	}
}

func (r *TaskRunner) pollHarnessEvents(ctx context.Context) {
	sub := r.submitterSnapshot()
	poller, ok := sub.(harnessEventPoller)
	if !ok || sub == nil {
		return
	}
	active, err := r.tasks.ListActiveByChannel(ctx, store.AgentTaskChannelWeb, 50)
	if err != nil {
		r.log.Warn("agent task list active failed", "error", err)
		return
	}
	for _, task := range active {
		if task.Role != store.AgentTaskRoleAssistant {
			continue
		}
		events, err := poller.FetchEvents(ctx, task.ID, 1, 0)
		if err != nil || len(events) == 0 {
			continue
		}
		var completedAt time.Time
		if !task.DeadlineAt.After(time.Now().UTC()) {
			if ht, err := sub.TaskStatus(ctx, task.ID); err == nil &&
				ht.TerminalState != "" &&
				!ht.TerminalCommitted.IsZero() &&
				!ht.TerminalCommitted.After(task.DeadlineAt) {
				completedAt = ht.TerminalCommitted.UTC()
			}
		}
		var acked []int64
		var terminalContent string
		completed := false
		for _, ev := range events {
			evTime := completedAt
			if evTime.IsZero() && ev.Type == harness.EventTerminal {
				if ht, err := sub.TaskStatus(ctx, task.ID); err == nil && !ht.TerminalCommitted.IsZero() {
					evTime = ht.TerminalCommitted.UTC()
				}
			}
			_, _, appendErr := r.tasks.AppendTaskEvent(ctx, store.AppendAgentTaskEvent{
				TaskID: task.ID, Attempt: ev.Attempt, SourceSeq: ev.Seq,
				Type: ev.Type, Payload: string(ev.Payload), CompletedAt: evTime,
			})
			if appendErr == nil {
				acked = append(acked, ev.Seq)
				if ev.Type == harness.EventTerminal {
					var p struct {
						State   string `json:"state"`
						Content string `json:"content"`
					}
					if json.Unmarshal(ev.Payload, &p) == nil && p.State == store.AgentTaskCompleted {
						completed = true
						terminalContent = p.Content
					}
				}
				continue
			}
			if errors.Is(appendErr, store.ErrAgentTaskTerminal) ||
				errors.Is(appendErr, store.ErrAgentTaskCancelled) ||
				errors.Is(appendErr, store.ErrAgentTaskCleared) ||
				errors.Is(appendErr, store.ErrAgentTaskStaleGeneration) {
				acked = append(acked, ev.Seq)
				continue
			}
			r.log.Warn("agent task append harness event failed", "task_id", task.ID, "seq", ev.Seq, "error", appendErr)
			break
		}
		if len(acked) > 0 {
			if _, err := poller.AckEvents(ctx, task.ID, 1, acked); err != nil {
				r.log.Warn("agent task ack harness events failed", "task_id", task.ID, "error", err)
			}
		}
		if completed && r.agent != nil && r.agent.history != nil {
			r.recordWebCompletionHistory(ctx, task, terminalContent)
		}
	}
}

func (r *TaskRunner) recordWebCompletionHistory(ctx context.Context, task store.AgentTask, fallbackContent string) {
	var in agentTaskInput
	if err := json.Unmarshal([]byte(task.InputJSON), &in); err != nil || strings.TrimSpace(in.Message) == "" {
		return
	}
	reply := strings.TrimSpace(fallbackContent)
	if fresh, err := r.tasks.GetTask(ctx, task.ID); err == nil && fresh.SnapshotJSON != "" {
		var snap store.AgentTaskSnapshot
		if json.Unmarshal([]byte(fresh.SnapshotJSON), &snap) == nil && strings.TrimSpace(snap.Text) != "" {
			reply = strings.TrimSpace(snap.Text)
		}
	}
	if reply == "" {
		return
	}
	uid := SessionUserIDFromKey(task.UserID)
	r.agent.history.Add(uid, "user", in.Message)
	r.agent.history.Add(uid, "assistant", reply)
}

func (r *TaskRunner) submitPending(ctx context.Context) {
	sub := r.submitterSnapshot()
	if sub == nil {
		return
	}
	queued, err := r.tasks.ListQueued(ctx, 50)
	if err != nil {
		r.log.Error("agent task list queued failed", "error", err)
		return
	}
	for _, task := range queued {
		generation, err := r.tasks.CurrentGeneration(ctx, task.UserID, task.Channel)
		if err != nil || generation != task.SessionGeneration {
			continue
		}
		if !task.DeadlineAt.After(time.Now().UTC()) {
			_, _ = r.tasks.CommitTerminal(ctx, task.ID, 1, store.AgentTaskInterrupted, store.AgentTaskReasonDeadline)
			continue
		}
		ok, err := r.tasks.MarkRunning(ctx, task.ID)
		if err != nil || !ok {
			continue
		}
		req, err := buildAcceptRequestForAgent(r.agent, task)
		if err != nil {
			_, _ = r.tasks.CommitTerminal(ctx, task.ID, 1, store.AgentTaskFailed, store.AgentTaskReasonSubmitFailed)
			continue
		}
		if _, err := sub.SubmitTask(ctx, req); err != nil {
			if _, statusErr := sub.TaskStatus(ctx, task.ID); statusErr != nil {
				// Acceptance is unknown: never auto-resubmit a possibly paid call.
				_, _ = r.tasks.CommitTerminal(ctx, task.ID, 1, store.AgentTaskInterrupted, store.AgentTaskReasonSubmitUnknown)
			}
			// A status poll must not invent a local terminal. The Harness owns
			// the pending delta and terminal events.
			continue
		}
	}
}

func (r *TaskRunner) cancelPending(ctx context.Context) {
	pending, err := r.tasks.ListCancelPending(ctx, 50)
	if err != nil {
		r.log.Error("agent task list cancel pending failed", "error", err)
		return
	}
	for _, task := range pending {
		if task.Status == store.AgentTaskQueued {
			_, _ = r.tasks.SealCancelled(ctx, task.ID, 1, store.AgentTaskReasonCancelled)
			continue
		}
		sub := r.submitterSnapshot()
		if sub == nil {
			continue
		}
		result, err := sub.CancelTask(ctx, harness.CancelRequest{TaskID: task.ID, Attempt: 1})
		if err != nil {
			r.log.Warn("agent task harness cancel failed", "task_id", task.ID, "error", err)
			continue
		}
		if result.Marked || result.Status.Terminal() {
			_, _ = r.tasks.SealCancelled(ctx, task.ID, 1, store.AgentTaskReasonCancelled)
		}
	}
}

func buildAcceptRequestForAgent(a *Agent, task store.AgentTask) (harness.AcceptRequest, error) {
	if a != nil {
		return a.BuildAssistantAcceptRequest(task)
	}
	return buildAcceptRequest(task), nil
}

func buildAcceptRequest(task store.AgentTask) harness.AcceptRequest {
	return harness.AcceptRequest{
		ProtocolVersion: harness.ProtocolVersion,
		TaskID:          task.ID,
		Attempt:         1,
		Digest:          task.RequestDigest,
		Role:            harness.RoleAssistant,
		Input:           json.RawMessage(task.InputJSON),
		Budget:          harness.RoleAssistantBudget(),
		Deadline:        task.DeadlineAt,
	}
}
