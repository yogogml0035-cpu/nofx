package agent

import (
	"bytes"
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

// decodeChatRequest reads the request body. user_id and user_key in the body
// are ignored: the turn's user always comes from the authenticated session.
func decodeChatRequest(rw http.ResponseWriter, r *http.Request) (*ChatRequest, bool) {
	var req ChatRequest
	// Limit request body to 64KB to prevent abuse
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSON(rw, 400, map[string]string{"error": "invalid request"})
		return nil, false
	}
	if req.Message == "" {
		writeJSON(rw, 400, map[string]string{"error": "message required"})
		return nil, false
	}
	return &req, true
}

// rejectTurn maps PrepareTurn's model gate errors to their HTTP status and
// code; anything else is an internal failure. A gate rejection is the user's
// configuration, so it is logged at warn rather than error.
func (w *WebHandler) rejectTurn(rw http.ResponseWriter, err error) {
	if errors.Is(err, ErrModelNotConfigured) || errors.Is(err, ErrModelUnavailable) {
		w.logger.Warn("agent turn rejected by model gate", "error", err)
	} else {
		w.logger.Error("agent PrepareTurn failed", "error", err)
	}
	status, code, message := http.StatusInternalServerError, "AGENT_TURN_FAILED", "I ran into a problem while handling that message. Please try again."
	switch {
	case errors.Is(err, ErrModelNotConfigured):
		status, code, message = http.StatusUnprocessableEntity, "MODEL_NOT_CONFIGURED", "no usable AI model is configured for this account"
	case errors.Is(err, ErrModelUnavailable):
		status, code, message = http.StatusBadRequest, "MODEL_UNAVAILABLE", "the selected AI model is not available for this account"
	}
	writeJSON(rw, status, map[string]string{"error": message, "code": code})
}

// HandleChat handles POST /api/agent/chat.
func (w *WebHandler) HandleChat(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(rw, "method not allowed", 405)
		return
	}
	req, ok := decodeChatRequest(rw, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
	defer cancel()
	turn, err := w.agent.PrepareTurn(ctx, storeUserIDFromContext(r.Context()), req)
	if err != nil {
		w.rejectTurn(rw, err)
		return
	}

	resp, err := w.agent.ExecutePreparedTurn(ctx, turn, nil)
	if err != nil {
		w.logger.Error("agent HandleMessage failed", "error", err, "user_id", turn.UserID)
		writeJSON(rw, 500, map[string]string{"error": "I ran into a problem while handling that message. Please try again."})
		return
	}
	writeJSON(rw, 200, map[string]string{"response": resp})
}

// HandleChatStream handles POST /api/agent/chat/stream — SSE streaming chat.
// Sends server-sent events with types including planning, plan, step_start,
// step_complete, replan, tool, delta, done, error.
func (w *WebHandler) HandleChatStream(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(rw, "method not allowed", 405)
		return
	}
	req, ok := decodeChatRequest(rw, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	// The model gate runs before the first byte so a rejected turn is still a
	// JSON 4xx, never a 200 text/event-stream.
	turn, err := w.agent.PrepareTurn(ctx, storeUserIDFromContext(r.Context()), req)
	if err != nil {
		w.rejectTurn(rw, err)
		return
	}

	// Set SSE headers
	rw.Header().Set("Content-Type", "text/event-stream")
	rw.Header().Set("Cache-Control", "no-cache")
	rw.Header().Set("Connection", "keep-alive")
	rw.Header().Set("X-Accel-Buffering", "no") // Disable nginx buffering
	rw.WriteHeader(200)

	flusher, ok := rw.(http.Flusher)
	if !ok {
		writeSSE(rw, nil, "error", "streaming not supported")
		return
	}

	resp, err := w.agent.ExecutePreparedTurn(ctx, turn, func(event, data string) {
		if ctx.Err() != nil {
			return
		}
		writeSSE(rw, flusher, event, data)
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			w.logger.Info("agent stream cancelled", "user_id", turn.UserID, "error", err)
			return
		}
		w.logger.Error("agent HandleMessageStream failed", "error", err, "user_id", turn.UserID)
		writeSSE(rw, flusher, "error", "I ran into a problem while handling that message. Please try again.")
		return
	}
	if ctx.Err() != nil {
		return
	}
	// Send final done event with complete response
	writeSSE(rw, flusher, "done", resp)
}

func isRawJSONSSEEvent(event string) bool {
	switch event {
	case StreamEventActionProposal, StreamEventActionProposalResolved:
		return true
	default:
		return false
	}
}

func writeSSEFrame(w http.ResponseWriter, flusher http.Flusher, event, payload string) {
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
	if flusher != nil {
		flusher.Flush()
	}
}

func writeSSEText(w http.ResponseWriter, flusher http.Flusher, event, text string) {
	writeSSEFrame(w, flusher, event, sseEscape(text))
}

func writeSSEJSON(w http.ResponseWriter, flusher http.Flusher, event, rawJSON string) {
	if json.Valid([]byte(rawJSON)) {
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(rawJSON)); err == nil {
			writeSSEFrame(w, flusher, event, compact.String())
			return
		}
	}
	writeSSEText(w, flusher, event, rawJSON)
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, event, data string) {
	if isRawJSONSSEEvent(event) {
		writeSSEJSON(w, flusher, event, data)
		return
	}
	writeSSEText(w, flusher, event, data)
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

func writeProposalError(rw http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrProposalNotFound):
		writeJSON(rw, http.StatusNotFound, map[string]string{
			"error": "action proposal not found",
			"code":  "PROPOSAL_NOT_FOUND",
		})
	case errors.Is(err, ErrProposalForbidden):
		writeJSON(rw, http.StatusForbidden, map[string]string{
			"error": "action proposal does not belong to current user",
			"code":  "PROPOSAL_FORBIDDEN",
		})
	case errors.Is(err, ErrProposalExpired):
		writeJSON(rw, http.StatusGone, map[string]string{
			"error": "action proposal has expired",
			"code":  "PROPOSAL_EXPIRED",
		})
	case errors.Is(err, ErrProposalAlreadyResolved):
		writeJSON(rw, http.StatusConflict, map[string]string{
			"error": "action proposal has already been resolved",
			"code":  "PROPOSAL_ALREADY_RESOLVED",
		})
	case errors.Is(err, ErrProposalInvalidOption):
		writeJSON(rw, http.StatusBadRequest, map[string]string{
			"error": err.Error(),
			"code":  "PROPOSAL_INVALID_OPTION",
		})
	case errors.Is(err, ErrProposalValidation):
		writeJSON(rw, http.StatusBadRequest, map[string]string{
			"error": err.Error(),
			"code":  "PROPOSAL_VALIDATION_FAILED",
		})
	default:
		writeJSON(rw, http.StatusInternalServerError, map[string]string{
			"error": "failed to process action proposal",
			"code":  "PROPOSAL_INTERNAL_ERROR",
		})
	}
}

// HandleConfirmProposal handles POST /api/agent/proposals/:id/confirm.
func (w *WebHandler) HandleConfirmProposal(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	proposalID := extractProposalIDFromPath(r.URL.Path, "/confirm")
	if proposalID == "" {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "proposal id required"})
		return
	}

	var req struct {
		Option         string `json:"option"`
		TargetTraderID string `json:"target_trader_id"`
		Lang           string `json:"lang"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "invalid request"})
			return
		}
	}

	res, err := w.agent.ConfirmProposal(r.Context(), storeUserIDFromContext(r.Context()), proposalID, req.Option, req.TargetTraderID, req.Lang)
	if err != nil {
		writeProposalError(rw, err)
		return
	}
	writeJSON(rw, http.StatusOK, res)
}

// HandleCancelProposal handles POST /api/agent/proposals/:id/cancel.
func (w *WebHandler) HandleCancelProposal(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	proposalID := extractProposalIDFromPath(r.URL.Path, "/cancel")
	if proposalID == "" {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "proposal id required"})
		return
	}

	var req struct {
		Lang string `json:"lang"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "invalid request"})
			return
		}
	}

	res, err := w.agent.CancelProposal(r.Context(), storeUserIDFromContext(r.Context()), proposalID, req.Lang)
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
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		RequestID        string            `json:"request_id"`
		Message          string            `json:"message"`
		ModelID          string            `json:"model_id"`
		Lang             string            `json:"lang"`
		SessionVersion   *int64            `json:"session_version"`
		WorkspaceContext *WorkspaceContext `json:"workspace_context"`
	}
	if !decodeTaskBody(rw, r, &body) {
		return
	}
	if body.SessionVersion == nil {
		writeJSON(rw, http.StatusBadRequest, map[string]string{
			"error": "session_version is required", "code": "SESSION_VERSION_REQUIRED",
		})
		return
	}
	result, err := w.tasks.Create(r.Context(), storeUserIDFromContext(r.Context()), CreateTaskRequest{
		RequestID: body.RequestID, Message: body.Message, Lang: body.Lang, ModelID: body.ModelID,
		SessionVersion: *body.SessionVersion, WorkspaceContext: body.WorkspaceContext,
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
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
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
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	taskID := extractTaskIDFromPath(r.URL.Path, "/events")
	if taskID == "" {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "task id required", "code": "INVALID_TASK_REQUEST"})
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
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "invalid event cursor", "code": "INVALID_CURSOR"})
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
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	taskID := extractTaskIDFromPath(r.URL.Path, "/cancel")
	if taskID == "" {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "task id required", "code": "INVALID_TASK_REQUEST"})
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
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("session_version"))
	if raw == "" {
		writeJSON(rw, http.StatusBadRequest, map[string]string{
			"error": "session_version is required", "code": "SESSION_VERSION_REQUIRED",
		})
		return
	}
	expected, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || expected < 0 {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "invalid session_version", "code": "SESSION_VERSION_REQUIRED"})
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
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "invalid request", "code": "INVALID_TASK_REQUEST"})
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
	status, code, message := http.StatusInternalServerError, "AGENT_TASK_FAILED", "failed to process the assistant task"
	switch {
	case errors.Is(err, ErrModelNotConfigured):
		status, code, message = http.StatusBadRequest, "MODEL_NOT_CONFIGURED", "no usable AI model is configured for this account"
	case errors.Is(err, ErrModelUnavailable):
		status, code, message = http.StatusUnprocessableEntity, "MODEL_UNAVAILABLE", "the selected AI model is not available for this account"
	case errors.Is(err, ErrCredentialInput):
		status, code, message = http.StatusBadRequest, "CREDENTIAL_INPUT", "credential-like input is not accepted"
	case errors.Is(err, ErrInvalidTaskRequest):
		status, code, message = http.StatusBadRequest, "INVALID_TASK_REQUEST", err.Error()
	case errors.Is(err, store.ErrAgentTaskRequestConflict):
		status, code, message = http.StatusConflict, "REQUEST_CONFLICT", "request_id was already used with a different payload"
	case errors.Is(err, store.ErrAgentTaskStaleGeneration):
		status = http.StatusConflict
		if staleStatus > 0 {
			status = staleStatus
		}
		code, message = "SESSION_EXPIRED", "the session generation is no longer current"
	case errors.Is(err, store.ErrAgentTaskNotFound):
		status, code, message = http.StatusNotFound, "TASK_NOT_FOUND", "assistant task not found"
	case errors.Is(err, store.ErrAgentTaskInvalidCursor):
		status, code, message = http.StatusBadRequest, "INVALID_CURSOR", "event cursor is invalid"
	}
	writeJSON(rw, status, map[string]string{"error": message, "code": code})
}

// sseEscape escapes newlines in SSE data (each line needs a "data: " prefix).
func sseEscape(s string) string {
	// SSE spec: multi-line data uses multiple "data:" lines
	// But we use JSON encoding to avoid this complexity
	b, _ := json.Marshal(s)
	return string(b)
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
