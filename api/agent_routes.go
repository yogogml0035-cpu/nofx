package api

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"nofx/agent"
	"nofx/harness"
	"nofx/store"
	tgagent "nofx/telegram/agent"
	"nofx/trader"

	"github.com/gin-gonic/gin"
)

// RegisterAgentHandler registers NOFXi agent API routes on the main router.
// Chat and proposal endpoints require authentication; market data endpoints are public.
func (s *Server) RegisterAgentHandler(h *agent.WebHandler) {
	if h != nil && s.store != nil {
		assistantRouterForStore(s.store).setAgent(h.Agent())
	}
	wrapAuthed := func(fn func(http.ResponseWriter, *http.Request)) gin.HandlerFunc {
		return func(c *gin.Context) {
			isAdmin := c.GetString("user_id") == "admin"
			ctx := agent.WithStoreUserID(c.Request.Context(), c.GetString("user_id"))
			ctx = agent.WithSessionPolicy(ctx, agent.SessionPolicy{
				Authenticated:           true,
				IsAdmin:                 isAdmin,
				CanExecuteTrade:         true,
				CanViewSensitiveSecrets: false,
			})
			req := c.Request.WithContext(ctx)
			fn(c.Writer, req)
		}
	}

	// Assistant task routes (09/16). Proposals are 17.
	s.router.POST("/api/agent/tasks", s.authMiddleware(), wrapAuthed(h.HandleCreateTask))
	s.router.GET("/api/agent/session", s.authMiddleware(), wrapAuthed(h.HandleGetSession))
	s.router.GET("/api/agent/tasks/:id/events", s.authMiddleware(), wrapAuthed(h.HandleGetTaskEvents))
	s.router.POST("/api/agent/tasks/:id/cancel", s.authMiddleware(), wrapAuthed(h.HandleCancelTask))
	s.router.DELETE("/api/agent/session", s.authMiddleware(), wrapAuthed(h.HandleClearSession))

	s.router.POST("/api/agent/proposals/:id/confirm", s.authMiddleware(), wrapAuthed(h.HandleConfirmProposal))
	s.router.POST("/api/agent/proposals/:id/cancel", s.authMiddleware(), wrapAuthed(h.HandleCancelProposal))
	// Public endpoints — read-only market data
	s.router.GET("/api/agent/health", gin.WrapF(h.HandleHealth))
	s.router.GET("/api/agent/tickers", gin.WrapF(h.HandleTickers))
}

var storeAssistantRouters sync.Map // *store.Store -> *assistantHarnessRouter

func assistantRouterForStore(st *store.Store) *assistantHarnessRouter {
	if v, ok := storeAssistantRouters.Load(st); ok {
		return v.(*assistantHarnessRouter)
	}
	r := &assistantHarnessRouter{store: st}
	actual, _ := storeAssistantRouters.LoadOrStore(st, r)
	return actual.(*assistantHarnessRouter)
}

// newAgentTaskHarnessConfig wires the business task store and RoleAssistant
// tool/credential dispatchers into the mTLS internal protocol. Normal and grid
// trading tasks resolve the trader's in-memory binding; assistant tasks route
// by stored channel ("web" to Web NOFXi, "telegram" to the Telegram registry).
func newAgentTaskHarnessConfig(st *store.Store) HarnessInternalConfig {
	if st == nil {
		return HarnessInternalConfig{}
	}
	tasks := st.AgentTask()
	router := assistantRouterForStore(st)
	return HarnessInternalConfig{
		Tasks: &roleHarnessTaskStore{
			assistant: &agentTaskHarnessStore{tasks: tasks},
			trader:    &traderHarnessTaskStore{},
		},
		Tools:             router,
		Credentials:       router,
		Events:            &agentTaskEventSink{tasks: tasks},
		MissingMigrations: st.MissingMigrations,
	}
}

type assistantHarnessRouter struct {
	store *store.Store
	mu    sync.RWMutex
	web   *agent.Agent
}

func (r *assistantHarnessRouter) setAgent(a *agent.Agent) {
	r.mu.Lock()
	r.web = a
	r.mu.Unlock()
}

func (r *assistantHarnessRouter) webAgent() *agent.Agent {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.web
}

func (r *assistantHarnessRouter) ExecuteTool(ctx context.Context, req harness.ToolRequest, _ harness.Identity) (harness.ToolResult, error) {
	task, err := r.store.AgentTask().GetTask(ctx, req.TaskID)
	if err != nil {
		return harness.ToolResult{}, harness.ErrTaskNotFound
	}
	switch task.Channel {
	case tgagent.ChannelTelegram:
		return tgagent.ExecuteHarnessTool(ctx, r.store, req)
	case store.AgentTaskChannelWeb:
		ag := r.webAgent()
		if ag == nil {
			return harness.ToolResult{}, harness.ErrNotImplemented
		}
		return ag.ExecuteHarnessAssistantTool(ctx, req)
	default:
		return harness.ToolResult{}, harness.ErrNotImplemented
	}
}

func (r *assistantHarnessRouter) IssueCredential(ctx context.Context, req harness.CredentialRequest, _ harness.Identity) (harness.Credential, error) {
	task, err := r.store.AgentTask().GetTask(ctx, req.TaskID)
	if err != nil {
		return harness.Credential{}, harness.ErrTaskNotFound
	}
	switch task.Channel {
	case tgagent.ChannelTelegram:
		return tgagent.IssueHarnessCredential(ctx, r.store, req)
	case store.AgentTaskChannelWeb:
		ag := r.webAgent()
		if ag == nil {
			return harness.Credential{}, harness.ErrNotImplemented
		}
		return ag.IssueHarnessAssistantCredential(ctx, req)
	default:
		return harness.Credential{}, harness.ErrNotImplemented
	}
}

// traderHarnessTaskStore resolves a normal-trading task from the binding the
// trader registered before submitting it. The binding is the only proof that
// the task belongs to a running trader of this backend.
type traderHarnessTaskStore struct{}

func (s *traderHarnessTaskStore) GetTask(_ context.Context, taskID string) (HarnessTaskRecord, error) {
	id, err := trader.GetHarnessTask(taskID)
	if err != nil {
		id, err = trader.GetGridHarnessTask(taskID)
	}
	if err != nil {
		return HarnessTaskRecord{}, err
	}
	return HarnessTaskRecord{
		TaskID: id.TaskID, Attempt: id.Attempt, Digest: id.Digest, Role: id.Role,
		UserID: id.UserID, Channel: id.Channel, Budget: id.Budget, Deadline: id.Deadline,
		Status: id.Status, CancelRequested: id.CancelRequested, Cleared: id.Cleared,
		Identity: harness.Identity{Service: harness.ServiceBackend, Subject: id.UserID},
	}, nil
}

func (s *traderHarnessTaskStore) PutTask(context.Context, HarnessTaskRecord) error { return nil }

// roleHarnessTaskStore routes assistant tasks to 09's store and normal-trading
// tasks to the trader binding. A task ID is globally unique, so the first
// successful lookup wins.
type roleHarnessTaskStore struct {
	assistant HarnessTaskStore
	trader    HarnessTaskStore
}

func (s *roleHarnessTaskStore) GetTask(ctx context.Context, taskID string) (HarnessTaskRecord, error) {
	if rec, err := s.trader.GetTask(ctx, taskID); err == nil {
		return rec, nil
	}
	return s.assistant.GetTask(ctx, taskID)
}

func (s *roleHarnessTaskStore) PutTask(ctx context.Context, rec HarnessTaskRecord) error {
	if rec.Role == harness.RoleTrader || rec.Role == harness.RoleGrid {
		return s.trader.PutTask(ctx, rec)
	}
	return s.assistant.PutTask(ctx, rec)
}

type agentTaskHarnessStore struct {
	tasks *store.AgentTaskStore
}

func (a *agentTaskHarnessStore) GetTask(ctx context.Context, taskID string) (HarnessTaskRecord, error) {
	task, err := a.tasks.GetTask(ctx, taskID)
	if err != nil {
		return HarnessTaskRecord{}, harness.ErrTaskNotFound
	}
	return harnessTaskRecord(task), nil
}

func (a *agentTaskHarnessStore) PutTask(ctx context.Context, rec HarnessTaskRecord) error {
	generation, err := a.tasks.CurrentGeneration(ctx, rec.UserID, rec.Channel)
	if err != nil {
		return err
	}
	_, _, err = a.tasks.CreateTask(ctx, store.CreateAgentTaskRequest{
		ID: rec.TaskID, UserID: rec.UserID, Channel: rec.Channel,
		SessionGeneration: generation, RequestID: "harness-accept:" + rec.TaskID,
		RequestDigest: rec.Digest, Role: string(rec.Role), InputJSON: "{}",
		Deadline: rec.Deadline,
	})
	if errors.Is(err, store.ErrAgentTaskRequestConflict) {
		return harness.ErrTaskConflict
	}
	return err
}

func harnessTaskRecord(task store.AgentTask) HarnessTaskRecord {
	return HarnessTaskRecord{
		TaskID: task.ID, Attempt: 1, Digest: task.RequestDigest,
		Role: harness.TaskRole(task.Role), UserID: task.UserID, Channel: task.Channel,
		Deadline: task.DeadlineAt, Status: harnessTaskStatus(task.Status),
		CancelRequested: task.CancelRequested, Cleared: task.Cleared,
		Identity: harness.Identity{Service: harness.ServiceBackend, Subject: task.UserID},
	}
}

func harnessTaskStatus(status string) harness.TaskStatus {
	switch status {
	case store.AgentTaskQueued:
		return harness.TaskAccepted
	case store.AgentTaskRunning:
		return harness.TaskRunning
	case store.AgentTaskCompleted:
		return harness.TaskCompleted
	case store.AgentTaskFailed:
		return harness.TaskFailed
	case store.AgentTaskInterrupted:
		return harness.TaskInterrupted
	case store.AgentTaskCancelled:
		return harness.TaskCancelled
	default:
		return harness.TaskAccepted
	}
}

type agentTaskEventSink struct {
	tasks *store.AgentTaskStore
}

func (a *agentTaskEventSink) ReturnEvent(ctx context.Context, event harness.Event) (int64, error) {
	payload := string(event.Payload)
	if norm, changed := store.NormalizeAgentToolEventPayload(event.Type, event.Payload); changed {
		payload = string(norm)
	}
	appendEvent, duplicate, err := a.tasks.AppendTaskEvent(ctx, store.AppendAgentTaskEvent{
		TaskID: event.TaskID, Attempt: event.Attempt, SourceSeq: event.Seq,
		Type: event.Type, Payload: payload,
	})
	if err != nil {
		return 0, mapAgentTaskEventError(err)
	}
	_ = duplicate
	return appendEvent.Seq, nil
}

func mapAgentTaskEventError(err error) error {
	if err == nil {
		return nil
	}
	code := "TASK_EVENT_REJECTED"
	switch {
	case errors.Is(err, store.ErrAgentTaskNotFound):
		code = "TASK_NOT_FOUND"
	case errors.Is(err, store.ErrAgentTaskAttemptConflict):
		code = "TASK_ATTEMPT_CONFLICT"
	case errors.Is(err, store.ErrAgentTaskTerminal):
		code = "TASK_TERMINAL"
	case errors.Is(err, store.ErrAgentTaskCancelled):
		code = "TASK_CANCELLED"
	case errors.Is(err, store.ErrAgentTaskCleared):
		code = "TASK_CLEARED"
	case errors.Is(err, store.ErrAgentTaskStaleGeneration):
		code = "SESSION_EXPIRED"
	case errors.Is(err, store.ErrAgentTaskDeadline):
		code = "TASK_DEADLINE_EXCEEDED"
	case errors.Is(err, store.ErrAgentTaskRetentionBytes):
		code = "EVENT_RETENTION_BYTES"
	case errors.Is(err, store.ErrAgentTaskRetention):
		code = "EVENT_RETENTION_AGE"
	case errors.Is(err, store.ErrAgentTaskSeqConflict):
		code = "EVENT_SEQ_CONFLICT"
	case errors.Is(err, store.ErrAgentTaskInvalidTask):
		code = "INVALID_EVENT"
	}
	return &harness.ProtocolError{
		Code: code, Message: err.Error(), Recoverable: code == "EVENT_SEQ_CONFLICT",
	}
}
