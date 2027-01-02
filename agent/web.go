package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"nofx/harness"
	"nofx/market"
	"nofx/store"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type storeUserIDContextKey struct{}
type sessionPolicyContextKey struct{}

type SessionPolicy struct {
	Authenticated           bool
	IsAdmin                 bool
	CanExecuteTrade         bool
	CanViewSensitiveSecrets bool
}

// WithStoreUserID annotates an HTTP request context with the authenticated store user ID.
func WithStoreUserID(ctx context.Context, storeUserID string) context.Context {
	return context.WithValue(ctx, storeUserIDContextKey{}, storeUserID)
}

func storeUserIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(storeUserIDContextKey{}).(string); ok && v != "" {
		return v
	}
	return "default"
}

func WithSessionPolicy(ctx context.Context, policy SessionPolicy) context.Context {
	return context.WithValue(ctx, sessionPolicyContextKey{}, policy)
}

func sessionPolicyFromContext(ctx context.Context) SessionPolicy {
	if v, ok := ctx.Value(sessionPolicyContextKey{}).(SessionPolicy); ok {
		return v
	}
	return SessionPolicy{}
}

// validSymbolRe matches only alphanumeric trading symbols (e.g. BTCUSDT, ETH-USD).
var validSymbolRe = regexp.MustCompile(`^[A-Za-z0-9\-_]{1,20}$`)

type taskWorkspaceContextBody struct {
	ViewMode     string          `json:"view_mode"`
	TraderID     string          `json:"trader_id"`
	TraderName   string          `json:"trader_name"`
	StrategyID   string          `json:"strategy_id"`
	StrategyName string          `json:"strategy_name"`
	ActiveSymbol string          `json:"active_symbol"`
	PositionRef  json.RawMessage `json:"position_ref"`
}

// WebHandler provides HTTP endpoints for the NOFXi agent.
type WebHandler struct {
	agent                *Agent
	logger               *slog.Logger
	tasks                *TaskService
	ssePollInterval      time.Duration
	sseHeartbeatInterval time.Duration
}

// SetSSEIntervals overrides SSE poll and heartbeat cadence (used by tests).
func (w *WebHandler) SetSSEIntervals(poll, heartbeat time.Duration) {
	if w == nil {
		return
	}
	if poll > 0 {
		w.ssePollInterval = poll
	}
	if heartbeat > 0 {
		w.sseHeartbeatInterval = heartbeat
	}
}

func NewWebHandler(agent *Agent, logger *slog.Logger) *WebHandler {
	tasks := NewTaskService(agent, logger)
	client, err := harness.NewTaskClientFromEnv()
	if err != nil {
		if logger != nil {
			logger.Error("agent task harness client unavailable", "error", err)
		}
	} else if client != nil {
		tasks.SetSubmitter(client)
	}
	return &WebHandler{agent: agent, logger: logger, tasks: tasks}
}

// Agent returns the underlying NOFXi agent core.
func (w *WebHandler) Agent() *Agent {
	if w == nil {
		return nil
	}
	return w.agent
}

// SetTaskSubmitter wires the Harness boundary for tests and deployment.
func (w *WebHandler) SetTaskSubmitter(sub harness.TaskSubmitter) {
	if w != nil && w.tasks != nil {
		w.tasks.SetSubmitter(sub)
	}
}

// RunTaskOnce drives one synchronous runner pass for tests.
func (w *WebHandler) RunTaskOnce(ctx context.Context) {
	if w != nil && w.tasks != nil {
		w.tasks.RunOnce(ctx)
	}
}

// HandleHealth handles GET /api/agent/health.
func (w *WebHandler) HandleHealth(rw http.ResponseWriter, r *http.Request) {
	writeJSON(rw, 200, map[string]string{"status": "ok", "agent": "NOFXi", "time": time.Now().Format(time.RFC3339)})
}

func extractProposalIDFromPath(path, suffix string) string {
	const prefix = "/api/agent/proposals/"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return ""
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "/") {
		return ""
	}
	return id
}

func writeAgentError(rw http.ResponseWriter, status int, code string, params map[string]any, extra ...map[string]any) {
	if code == "" {
		code = "AGENT_TASK_FAILED"
	}
	if params == nil {
		params = map[string]any{}
	}
	body := map[string]any{"code": code, "params": params}
	for _, ex := range extra {
		for k, v := range ex {
			if k != "code" && k != "params" && v != nil {
				body[k] = v
			}
		}
	}
	writeJSON(rw, status, body)
}

func writeProposalError(rw http.ResponseWriter, err error) {
	if code, params, card, httpStatus, opID, ok := ProposalFailureWireInfo(err); ok {
		extra := map[string]any{}
		if card != nil {
			extra["proposal"] = *card
		}
		if opID != "" {
			extra["operation_id"] = opID
		}
		writeAgentError(rw, httpStatus, code, params, extra)
		return
	}
	switch {
	case errors.Is(err, ErrProposalNotFound):
		writeAgentError(rw, http.StatusNotFound, "PROPOSAL_NOT_FOUND", map[string]any{})
	case errors.Is(err, ErrProposalForbidden):
		writeAgentError(rw, http.StatusForbidden, "PROPOSAL_FORBIDDEN", map[string]any{})
	case errors.Is(err, ErrProposalExpired):
		writeAgentError(rw, http.StatusGone, "PROPOSAL_EXPIRED", map[string]any{})
	case errors.Is(err, ErrProposalAlreadyResolved):
		writeAgentError(rw, http.StatusConflict, "PROPOSAL_ALREADY_RESOLVED", map[string]any{})
	case errors.Is(err, ErrProposalStale):
		extra := map[string]any{}
		var stale *ProposalStaleError
		if errors.As(err, &stale) && stale.Card != nil {
			extra["proposal"] = *stale.Card
		}
		writeAgentError(rw, http.StatusConflict, "PROPOSAL_STALE", map[string]any{}, extra)
	case errors.Is(err, ErrProposalInvalidOption):
		writeAgentError(rw, http.StatusBadRequest, "PROPOSAL_INVALID_OPTION", map[string]any{})
	case errors.Is(err, ErrProposalValidation):
		writeAgentError(rw, http.StatusBadRequest, "PROPOSAL_VALIDATION_FAILED", map[string]any{})
	case errors.Is(err, ErrProposalExecution):
		writeAgentError(rw, http.StatusInternalServerError, "PROPOSAL_EXECUTION_FAILED", map[string]any{})
	case errors.Is(err, store.ErrProposalInvalid):
		writeAgentError(rw, http.StatusBadRequest, "PROPOSAL_INVALID", map[string]any{})
	default:
		writeAgentError(rw, http.StatusInternalServerError, "PROPOSAL_INTERNAL_ERROR", map[string]any{})
	}
}

func decodeProposalBody(r *http.Request) (map[string]json.RawMessage, bool) {
	m := map[string]json.RawMessage{}
	if r.Body == nil {
		return m, true
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 16*1024))
	err := dec.Decode(&m)
	if errors.Is(err, io.EOF) {
		return m, true
	}
	if err != nil {
		return nil, false
	}
	return m, true
}

func decodeSessionVersionField(m map[string]json.RawMessage) (int64, bool) {
	raw, ok := m["session_version"]
	if !ok {
		return 0, false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || strings.HasPrefix(trimmed, `"`) {
		return 0, false
	}
	var sv int64
	if err := json.Unmarshal(raw, &sv); err != nil || sv < 0 {
		return 0, false
	}
	return sv, true
}

func decodeOptionalStringField(m map[string]json.RawMessage, key string) string {
	raw, ok := m[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

// HandleConfirmProposal handles POST /api/agent/proposals/:id/confirm.
func (w *WebHandler) HandleConfirmProposal(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAgentError(rw, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", map[string]any{})
		return
	}
	proposalID := extractProposalIDFromPath(r.URL.Path, "/confirm")
	if proposalID == "" {
		writeAgentError(rw, http.StatusBadRequest, "PROPOSAL_INVALID", map[string]any{"field": "proposal_id"})
		return
	}
	bodyMap, ok := decodeProposalBody(r)
	if !ok {
		writeAgentError(rw, http.StatusBadRequest, "INVALID_TASK_REQUEST", map[string]any{})
		return
	}
	sessionVersion, ok := decodeSessionVersionField(bodyMap)
	if !ok {
		writeAgentError(rw, http.StatusBadRequest, "SESSION_VERSION_REQUIRED", map[string]any{})
		return
	}
	option := decodeOptionalStringField(bodyMap, "option")
	if strings.TrimSpace(option) == "" {
		writeAgentError(rw, http.StatusBadRequest, "PROPOSAL_INVALID_OPTION", map[string]any{})
		return
	}
	targetTraderID := decodeOptionalStringField(bodyMap, "target_trader_id")
	lang := decodeOptionalStringField(bodyMap, "lang")

	res, err := w.agent.ConfirmProposal(r.Context(), storeUserIDFromContext(r.Context()), proposalID, option, targetTraderID, lang, sessionVersion)
	if err != nil {
		writeProposalError(rw, err)
		return
	}
	writeJSON(rw, http.StatusOK, res)
}

// HandleCancelProposal handles POST /api/agent/proposals/:id/cancel.
func (w *WebHandler) HandleCancelProposal(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAgentError(rw, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", map[string]any{})
		return
	}
	proposalID := extractProposalIDFromPath(r.URL.Path, "/cancel")
	if proposalID == "" {
		writeAgentError(rw, http.StatusBadRequest, "PROPOSAL_INVALID", map[string]any{"field": "proposal_id"})
		return
	}
	bodyMap, ok := decodeProposalBody(r)
	if !ok {
		writeAgentError(rw, http.StatusBadRequest, "INVALID_TASK_REQUEST", map[string]any{})
		return
	}
	sessionVersion, ok := decodeSessionVersionField(bodyMap)
	if !ok {
		writeAgentError(rw, http.StatusBadRequest, "SESSION_VERSION_REQUIRED", map[string]any{})
		return
	}
	if _, exists := bodyMap["option"]; exists {
		writeAgentError(rw, http.StatusBadRequest, "PROPOSAL_VALIDATION_FAILED", map[string]any{"field": "option"})
		return
	}
	if _, exists := bodyMap["target_trader_id"]; exists {
		writeAgentError(rw, http.StatusBadRequest, "PROPOSAL_VALIDATION_FAILED", map[string]any{"field": "target_trader_id"})
		return
	}
	lang := decodeOptionalStringField(bodyMap, "lang")

	res, err := w.agent.CancelProposal(r.Context(), storeUserIDFromContext(r.Context()), proposalID, lang, sessionVersion)
	if err != nil {
		writeProposalError(rw, err)
		return
	}
	writeJSON(rw, http.StatusOK, res)
}

// HandleCreateTask handles POST /api/agent/tasks. The create is idempotent on
// request_id within the session generation; `/clear` bypasses the model gate.
func (w *WebHandler) HandleCreateTask(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAgentError(rw, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", map[string]any{})
		return
	}
	var body struct {
		RequestID        string                    `json:"request_id"`
		Message          string                    `json:"message"`
		ModelID          string                    `json:"model_id"`
		Lang             string                    `json:"lang"`
		SessionVersion   *int64                    `json:"session_version"`
		WorkspaceContext *taskWorkspaceContextBody `json:"workspace_context"`
	}
	if !decodeTaskBody(rw, r, &body) {
		return
	}
	if body.SessionVersion == nil {
		writeAgentError(rw, http.StatusBadRequest, "SESSION_VERSION_REQUIRED", map[string]any{})
		return
	}
	var wc *WorkspaceContext
	var positionRefRaw json.RawMessage
	if body.WorkspaceContext != nil {
		wc = &WorkspaceContext{
			ViewMode: body.WorkspaceContext.ViewMode, TraderID: body.WorkspaceContext.TraderID,
			TraderName: body.WorkspaceContext.TraderName, StrategyID: body.WorkspaceContext.StrategyID,
			StrategyName: body.WorkspaceContext.StrategyName, ActiveSymbol: body.WorkspaceContext.ActiveSymbol,
		}
		positionRefRaw = body.WorkspaceContext.PositionRef
	}
	result, err := w.tasks.Create(r.Context(), storeUserIDFromContext(r.Context()), CreateTaskRequest{
		RequestID: body.RequestID, Message: body.Message, Lang: body.Lang, ModelID: body.ModelID,
		SessionVersion: *body.SessionVersion, WorkspaceContext: wc, PositionRefRaw: positionRefRaw,
	})
	if err != nil {
		w.writeTaskError(rw, err, 0)
		return
	}
	if result.Cleared {
		writeJSON(rw, http.StatusOK, map[string]any{
			"cleared": true, "session_version": result.SessionVersion, "cancelled_tasks": result.CancelledTasks,
		})
		return
	}
	writeJSON(rw, http.StatusAccepted, map[string]any{
		"task_id": result.Task.ID, "state": result.Task.Status, "session_version": result.Task.SessionGeneration,
	})
}

// HandleGetSession handles GET /api/agent/session.
func (w *WebHandler) HandleGetSession(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAgentError(rw, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", map[string]any{})
		return
	}
	view, err := w.tasks.Session(r.Context(), storeUserIDFromContext(r.Context()))
	if err != nil {
		w.writeTaskError(rw, err, 0)
		return
	}
	writeJSON(rw, http.StatusOK, view)
}

const (
	defaultSSEPollInterval      = 200 * time.Millisecond
	defaultSSEHeartbeatInterval = 15 * time.Second
)

func acceptsEventStream(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream")
}

func isTerminalAgentTaskState(state string) bool {
	switch state {
	case store.AgentTaskCompleted, store.AgentTaskFailed, store.AgentTaskInterrupted, store.AgentTaskCancelled:
		return true
	default:
		return false
	}
}

func formatTaskCommittedAt(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func writeTaskSSEFrame(rw http.ResponseWriter, flusher http.Flusher, id int64, eventName string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if id > 0 {
		if _, err := fmt.Fprintf(rw, "id: %d\n", id); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(rw, "event: %s\ndata: %s\n\n", eventName, raw); err != nil {
		return err
	}
	if flusher != nil {
		flusher.Flush()
	}
	return nil
}

func (w *WebHandler) sseIntervals() (time.Duration, time.Duration) {
	poll := w.ssePollInterval
	if poll <= 0 {
		poll = defaultSSEPollInterval
	}
	hb := w.sseHeartbeatInterval
	if hb <= 0 {
		hb = defaultSSEHeartbeatInterval
	}
	return poll, hb
}

// HandleGetTaskEvents handles GET /api/agent/tasks/:id/events. When Accept
// requests text/event-stream it replays persisted events (or snapshot when
// compacted) and tails live updates over SSE; otherwise it returns JSON.
func (w *WebHandler) HandleGetTaskEvents(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAgentError(rw, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", map[string]any{})
		return
	}
	taskID := extractTaskIDFromPath(r.URL.Path, "/events")
	if taskID == "" {
		writeAgentError(rw, http.StatusBadRequest, "INVALID_TASK_REQUEST", map[string]any{})
		return
	}
	rawAfter := strings.TrimSpace(r.URL.Query().Get("after"))
	if rawAfter == "" {
		rawAfter = strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	}
	after := int64(0)
	if rawAfter != "" {
		parsed, err := strconv.ParseInt(rawAfter, 10, 64)
		if err != nil || parsed < 0 {
			writeAgentError(rw, http.StatusBadRequest, "INVALID_CURSOR", map[string]any{})
			return
		}
		after = parsed
	}
	userID := storeUserIDFromContext(r.Context())
	view, err := w.tasks.Events(r.Context(), userID, taskID, after)
	if err != nil {
		w.writeTaskError(rw, err, http.StatusGone)
		return
	}
	if !acceptsEventStream(r) {
		writeJSON(rw, http.StatusOK, view)
		return
	}
	w.streamTaskEvents(rw, r, userID, taskID, after, view)
}

func (w *WebHandler) streamTaskEvents(rw http.ResponseWriter, r *http.Request, userID, taskID string, after int64, initial AgentTaskEventsView) {
	rw.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	rw.Header().Set("Cache-Control", "no-cache, no-transform")
	rw.Header().Set("Connection", "keep-alive")
	rw.Header().Set("X-Accel-Buffering", "no")
	rw.WriteHeader(http.StatusOK)

	flusher, _ := rw.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	cursor := after
	terminalSent := false
	emitView := func(view AgentTaskEventsView) bool {
		if view.Snapshot != nil && cursor < view.SnapshotSeq {
			payload := map[string]any{
				"task_id":         view.TaskID,
				"session_version": view.SessionVersion,
				"seq":             view.SnapshotSeq,
				"state":           view.State,
				"snapshot":        view.Snapshot,
			}
			if view.TerminalReason != "" {
				payload["terminal_reason"] = view.TerminalReason
			}
			if ts := formatTaskCommittedAt(view.TerminalCommittedAt); ts != "" {
				payload["terminal_committed_at"] = ts
			}
			if err := writeTaskSSEFrame(rw, flusher, view.SnapshotSeq, "snapshot", payload); err != nil {
				return false
			}
			cursor = view.SnapshotSeq
		}
		for _, ev := range view.Events {
			if ev.Seq <= cursor {
				continue
			}
			payload := map[string]any{
				"task_id":         ev.TaskID,
				"session_version": view.SessionVersion,
				"seq":             ev.Seq,
				"attempt":         ev.Attempt,
				"source_seq":      ev.SourceSeq,
				"type":            ev.Type,
				"payload":         ev.Payload,
				"size_bytes":      ev.SizeBytes,
				"created_at":      ev.CreatedAt.UTC().Format(time.RFC3339Nano),
			}
			if ev.Type == "terminal" {
				payload["state"] = view.State
				if view.TerminalReason != "" {
					payload["terminal_reason"] = view.TerminalReason
				}
				if ts := formatTaskCommittedAt(view.TerminalCommittedAt); ts != "" {
					payload["terminal_committed_at"] = ts
				}
				terminalSent = true
			}
			if err := writeTaskSSEFrame(rw, flusher, ev.Seq, ev.Type, payload); err != nil {
				return false
			}
			cursor = ev.Seq
		}
		if isTerminalAgentTaskState(view.State) && !terminalSent {
			payload := map[string]any{
				"task_id":         view.TaskID,
				"session_version": view.SessionVersion,
				"seq":             view.LastSeq,
				"state":           view.State,
			}
			if view.TerminalReason != "" {
				payload["terminal_reason"] = view.TerminalReason
			}
			if ts := formatTaskCommittedAt(view.TerminalCommittedAt); ts != "" {
				payload["terminal_committed_at"] = ts
			}
			if err := writeTaskSSEFrame(rw, flusher, view.LastSeq, "terminal", payload); err != nil {
				return false
			}
			terminalSent = true
		}
		return true
	}

	if !emitView(initial) || terminalSent {
		return
	}

	pollEvery, heartbeatEvery := w.sseIntervals()
	pollTicker := time.NewTicker(pollEvery)
	defer pollTicker.Stop()
	heartbeatTicker := time.NewTicker(heartbeatEvery)
	defer heartbeatTicker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeatTicker.C:
			if _, err := fmt.Fprint(rw, ": ping\n\n"); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		case <-pollTicker.C:
			for {
				next, err := w.tasks.ReadEventsAfter(r.Context(), userID, taskID, cursor)
				if err != nil {
					if errors.Is(err, store.ErrAgentTaskStaleGeneration) {
						_ = writeTaskSSEFrame(rw, flusher, 0, "session_expired", map[string]any{
							"task_id": taskID,
							"code":    "SESSION_EXPIRED",
						})
						return
					}
					if errors.Is(err, store.ErrAgentTaskNotFound) {
						_ = writeTaskSSEFrame(rw, flusher, 0, "error", map[string]any{
							"task_id": taskID,
							"code":    "TASK_NOT_FOUND",
						})
						return
					}
					if errors.Is(err, store.ErrAgentTaskInvalidCursor) {
						_ = writeTaskSSEFrame(rw, flusher, 0, "error", map[string]any{
							"task_id": taskID,
							"code":    "INVALID_CURSOR",
						})
						return
					}
					if r.Context().Err() != nil {
						return
					}
					if w.logger != nil {
						w.logger.Warn("agent task SSE read failed", "task_id", taskID, "error", err)
					}
					break
				}
				if !emitView(next) || terminalSent {
					return
				}
				if len(next.Events) < 500 {
					break
				}
			}
		}
	}
}

// HandleCancelTask handles POST /api/agent/tasks/:id/cancel. It is idempotent
// and reports pending until the terminal state is committed.
func (w *WebHandler) HandleCancelTask(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAgentError(rw, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", map[string]any{})
		return
	}
	taskID := extractTaskIDFromPath(r.URL.Path, "/cancel")
	if taskID == "" {
		writeAgentError(rw, http.StatusBadRequest, "INVALID_TASK_REQUEST", map[string]any{})
		return
	}
	result, err := w.tasks.Cancel(r.Context(), storeUserIDFromContext(r.Context()), taskID)
	if err != nil {
		w.writeTaskError(rw, err, 0)
		return
	}
	writeJSON(rw, http.StatusOK, map[string]any{
		"task_id": result.TaskID, "state": result.State,
		"cancel_requested": result.Marked || result.Pending, "pending": result.Pending,
		"already_terminal": result.AlreadyTerminal,
	})
}

// HandleClearSession handles DELETE /api/agent/session. The session generation
// prevents a delayed clear from wiping a newer session.
func (w *WebHandler) HandleClearSession(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeAgentError(rw, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", map[string]any{})
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("session_version"))
	if raw == "" {
		writeAgentError(rw, http.StatusBadRequest, "SESSION_VERSION_REQUIRED", map[string]any{})
		return
	}
	expected, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || expected < 0 {
		writeAgentError(rw, http.StatusBadRequest, "SESSION_VERSION_REQUIRED", map[string]any{})
		return
	}
	result, err := w.tasks.Clear(r.Context(), storeUserIDFromContext(r.Context()), expected)
	if err != nil {
		w.writeTaskError(rw, err, 0)
		return
	}
	writeJSON(rw, http.StatusOK, map[string]any{
		"session_version": result.Generation, "cleared": true,
		"cancelled_tasks": result.Cancelled, "deleted_events": result.DeletedEvents,
	})
}

func decodeTaskBody(rw http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 64*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeAgentError(rw, http.StatusBadRequest, "INVALID_TASK_REQUEST", map[string]any{})
		return false
	}
	return true
}

func extractTaskIDFromPath(path, suffix string) string {
	const prefix = "/api/agent/tasks/"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return ""
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "/") {
		return ""
	}
	return id
}

func (w *WebHandler) writeTaskError(rw http.ResponseWriter, err error, staleStatus int) {
	var refErr *PositionRefError
	if errors.As(err, &refErr) {
		writeAgentError(rw, refErr.HTTPStatus, refErr.Code, refErr.Params)
		return
	}
	status, code := http.StatusInternalServerError, "AGENT_TASK_FAILED"
	switch {
	case errors.Is(err, ErrProposalTargetRequired):
		status, code = http.StatusBadRequest, "PROPOSAL_TARGET_REQUIRED"
	case errors.Is(err, ErrModelNotConfigured):
		status, code = http.StatusBadRequest, "MODEL_NOT_CONFIGURED"
	case errors.Is(err, ErrModelUnavailable):
		status, code = http.StatusUnprocessableEntity, "MODEL_UNAVAILABLE"
	case errors.Is(err, ErrCredentialInput):
		status, code = http.StatusBadRequest, "CREDENTIAL_INPUT"
	case errors.Is(err, ErrInvalidTaskRequest):
		status, code = http.StatusBadRequest, "INVALID_TASK_REQUEST"
	case errors.Is(err, store.ErrAgentTaskRequestConflict):
		status, code = http.StatusConflict, "REQUEST_CONFLICT"
	case errors.Is(err, store.ErrAgentTaskStaleGeneration):
		status = http.StatusConflict
		if staleStatus > 0 {
			status = staleStatus
		}
		code = "SESSION_EXPIRED"
	case errors.Is(err, store.ErrAgentTaskNotFound):
		status, code = http.StatusNotFound, "TASK_NOT_FOUND"
	case errors.Is(err, store.ErrAgentTaskInvalidCursor):
		status, code = http.StatusBadRequest, "INVALID_CURSOR"
	}
	writeAgentError(rw, status, code, map[string]any{})
}

// HandleTickers 返回请求币种的 24h 行情（Gate 公开接口，成交量=USDT 成交额，D6）。
// 一次 ListGateTickers + 过滤，保持请求顺序；找不到的币种跳过。
func (w *WebHandler) HandleTickers(rw http.ResponseWriter, r *http.Request) {
	symbolsParam := r.URL.Query().Get("symbols")
	if symbolsParam == "" {
		symbolsParam = "BTCUSDT,ETHUSDT,SOLUSDT"
	}

	var symbols []string
	for _, s := range splitComma(symbolsParam) {
		upper := strings.ToUpper(strings.TrimSpace(s))
		if validSymbolRe.MatchString(upper) {
			symbols = append(symbols, upper)
		}
	}
	if len(symbols) == 0 {
		writeJSON(rw, 400, map[string]string{"error": "no valid symbols"})
		return
	}
	if len(symbols) > 20 {
		writeJSON(rw, 400, map[string]string{"error": "max 20 symbols"})
		return
	}

	tickers, err := assistantListTickers()
	if err != nil {
		writeJSON(rw, 502, map[string]string{"error": "gate tickers unavailable"})
		return
	}
	bySymbol := make(map[string]market.GateTicker, len(tickers))
	for _, t := range tickers {
		bySymbol[t.Symbol] = t
	}

	format := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	out := make([]map[string]string, 0, len(symbols))
	for _, sym := range symbols {
		ticker, ok := bySymbol[sym]
		if !ok {
			continue
		}
		out = append(out, map[string]string{
			"symbol":             sym,
			"lastPrice":          format(ticker.Last),
			"priceChangePercent": format(ticker.ChangePercent24h),
			"highPrice":          format(ticker.High24h),
			"lowPrice":           format(ticker.Low24h),
			"volume":             format(ticker.QuoteVolume24h),
		})
	}

	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(out)
}

// commaRe is pre-compiled for splitComma — avoids recompiling on every call.
var commaRe = regexp.MustCompile(`\s*,\s*`)

// splitComma splits a comma-separated string, trims whitespace, skips empty.
func splitComma(s string) []string {
	var parts []string
	for _, p := range commaRe.Split(s, -1) {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return parts
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	// CORS is handled by the gin middleware — no need to set it here
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
