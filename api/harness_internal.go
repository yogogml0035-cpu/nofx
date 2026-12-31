package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"nofx/harness"
	"nofx/trader"
)

// HarnessTaskRecord is the backend's stored task identity. The assistant task
// domain (09) replaces this in-memory skeleton with the business store.
type HarnessTaskRecord struct {
	TaskID          string             `json:"task_id"`
	Attempt         int                `json:"attempt"`
	Digest          string             `json:"digest"`
	Role            harness.TaskRole   `json:"role"`
	UserID          string             `json:"user_id"`
	Channel         string             `json:"channel"`
	Budget          harness.Budget     `json:"budget"`
	Deadline        time.Time          `json:"deadline"`
	Status          harness.TaskStatus `json:"status"`
	CancelRequested bool               `json:"cancel_requested"`
	Cleared         bool               `json:"cleared"`
	Identity        harness.Identity   `json:"-"`
}

// HarnessTaskStore stores task identity for re-authorization.
type HarnessTaskStore interface {
	GetTask(ctx context.Context, taskID string) (HarnessTaskRecord, error)
	PutTask(ctx context.Context, task HarnessTaskRecord) error
}

// InMemoryHarnessTaskStore is the skeleton store used until 09 wires the
// business task domain.
type InMemoryHarnessTaskStore struct {
	mu    sync.RWMutex
	tasks map[string]HarnessTaskRecord
}

// NewInMemoryHarnessTaskStore builds an empty task store.
func NewInMemoryHarnessTaskStore() *InMemoryHarnessTaskStore {
	return &InMemoryHarnessTaskStore{tasks: map[string]HarnessTaskRecord{}}
}

// GetTask loads a stored task.
func (s *InMemoryHarnessTaskStore) GetTask(_ context.Context, taskID string) (HarnessTaskRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	task, ok := s.tasks[taskID]
	if !ok {
		return HarnessTaskRecord{}, harness.ErrTaskNotFound
	}
	return task, nil
}

// PutTask stores a task.
func (s *InMemoryHarnessTaskStore) PutTask(_ context.Context, task HarnessTaskRecord) error {
	s.mu.Lock()
	s.tasks[task.TaskID] = task
	s.mu.Unlock()
	return nil
}

// HarnessTaskRegistration is the 09-facing task accept payload.
type HarnessTaskRegistration struct {
	ProtocolVersion string           `json:"protocol_version"`
	TaskID          string           `json:"task_id"`
	Attempt         int              `json:"attempt"`
	Digest          string           `json:"digest"`
	Role            harness.TaskRole `json:"role"`
	UserID          string           `json:"user_id"`
	Channel         string           `json:"channel"`
	Budget          harness.Budget   `json:"budget"`
	Deadline        time.Time        `json:"deadline"`
}

// HarnessToolExecutor executes a tool under the stored task identity.
type HarnessToolExecutor interface {
	ExecuteTool(ctx context.Context, req harness.ToolRequest, identity harness.Identity) (harness.ToolResult, error)
}

// HarnessCredentialIssuer issues a model credential under the stored identity.
type HarnessCredentialIssuer interface {
	IssueCredential(ctx context.Context, req harness.CredentialRequest, identity harness.Identity) (harness.Credential, error)
}

// HarnessEventSink receives durable Harness progress events.
type HarnessEventSink interface {
	ReturnEvent(ctx context.Context, event harness.Event) (int64, error)
}

// HarnessInternalConfig wires the backend skeleton.
type HarnessInternalConfig struct {
	ProtocolVersion string
	Tasks           HarnessTaskStore
	Tools           HarnessToolExecutor
	Credentials     HarnessCredentialIssuer
	Events          HarnessEventSink
	Identity        func(*http.Request) (harness.Identity, error)
	// MissingMigrations gates every mTLS callback with 503 until all migrations apply.
	MissingMigrations func() ([]string, error)
}

// HarnessInternalHandler serves the backend side of the Harness protocol.
type HarnessInternalHandler struct {
	cfg HarnessInternalConfig
}

// NewHarnessInternalHandler builds a handler with safe defaults.
func NewHarnessInternalHandler(cfg HarnessInternalConfig) *HarnessInternalHandler {
	if cfg.ProtocolVersion == "" {
		cfg.ProtocolVersion = harness.ProtocolVersion
	}
	if cfg.Tasks == nil {
		cfg.Tasks = NewInMemoryHarnessTaskStore()
	}
	if cfg.Identity == nil {
		cfg.Identity = harness.IdentityFromRequest
	}
	return &HarnessInternalHandler{cfg: cfg}
}

// RegisterRoutes mounts the internal protocol endpoints.
func (h *HarnessInternalHandler) RegisterRoutes(group gin.IRouter) {
	group.POST("/tasks", h.HandleTaskAccept)
	group.POST("/tools/execute", h.HandleToolExecute)
	group.POST("/credentials/issue", h.HandleCredentialIssue)
	group.POST("/events", h.HandleEventReturn)
	group.GET("/tasks/:id/status", h.HandleTaskStatus)
}

func (h *HarnessInternalHandler) requireMigrationsReady(c *gin.Context) bool {
	if h == nil || h.cfg.MissingMigrations == nil {
		return true
	}
	missing, err := h.cfg.MissingMigrations()
	if err != nil || len(missing) > 0 {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "MIGRATION_INCOMPLETE", "params": gin.H{}})
		return false
	}
	return true
}

// HandleTaskAccept registers a task and stores its identity for re-authorization.
func (h *HarnessInternalHandler) HandleTaskAccept(c *gin.Context) {
	if !h.requireMigrationsReady(c) {
		return
	}
	if _, ok := h.peer(c, harness.ServiceBackend); !ok {
		return
	}
	var req HarnessTaskRegistration
	if err := decodeStrictBody(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.ProtocolVersion != h.cfg.ProtocolVersion {
		c.JSON(http.StatusBadRequest, gin.H{"error": "protocol version mismatch"})
		return
	}
	if req.TaskID == "" || req.Attempt <= 0 || req.Digest == "" || req.UserID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "task_id, attempt, digest and user_id are required"})
		return
	}
	if err := req.Budget.ValidateForTask(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if !req.Deadline.After(time.Now()) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "deadline must be in the future"})
		return
	}
	existing, err := h.cfg.Tasks.GetTask(c.Request.Context(), req.TaskID)
	if err == nil {
		if existing.Digest != req.Digest {
			c.JSON(http.StatusConflict, gin.H{"error": "task digest conflict"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"task_id": existing.TaskID, "status": existing.Status, "duplicate": true})
		return
	}
	record := HarnessTaskRecord{
		TaskID: req.TaskID, Attempt: req.Attempt, Digest: req.Digest, Role: req.Role,
		UserID: req.UserID, Channel: req.Channel, Budget: req.Budget, Deadline: req.Deadline,
		Status:   harness.TaskAccepted,
		Identity: harness.Identity{Service: harness.ServiceBackend, Subject: req.UserID},
	}
	if err := h.cfg.Tasks.PutTask(c.Request.Context(), record); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"task_id": record.TaskID, "status": record.Status, "duplicate": false})
}

// HandleToolExecute re-authorizes the stored identity and executes a tool.
func (h *HarnessInternalHandler) HandleToolExecute(c *gin.Context) {
	if !h.requireMigrationsReady(c) {
		return
	}
	peer, ok := h.peer(c, harness.ServiceHarness)
	if !ok {
		return
	}
	env, err := readHarnessEnvelope(c, harness.HarnessToBackend, peer)
	if err != nil {
		writeHarnessProtocolError(c, err)
		return
	}
	var req harness.ToolRequest
	if err := decodeStrictJSON(env.Payload, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.TaskID == "" || req.Attempt <= 0 || req.CallID == "" || req.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "task_id, attempt, call_id and name are required"})
		return
	}
	var params map[string]any
	if err := json.Unmarshal(req.Params, &params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "params must be a JSON object"})
		return
	}
	if scan := harness.ScanCredentials(string(req.Params)); scan.Detected {
		c.JSON(http.StatusBadRequest, gin.H{"error": "credential-like params are not allowed"})
		return
	}
	task, err := h.cfg.Tasks.GetTask(c.Request.Context(), req.TaskID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
		return
	}
	if task.Attempt != req.Attempt || (env.Role != "" && task.Role != env.Role) {
		c.JSON(http.StatusConflict, gin.H{"error": "task attempt or role mismatch"})
		return
	}
	if task.Status.Terminal() || task.CancelRequested || task.Cleared || !task.Deadline.After(time.Now()) {
		c.JSON(http.StatusConflict, gin.H{"error": "task is not executable"})
		return
	}
	if task.UserID == "" || task.Channel == "" {
		c.JSON(http.StatusForbidden, gin.H{"error": "stored task identity is not authorized"})
		return
	}
	var result harness.ToolResult
	if task.Role == harness.RoleTrader {
		result, err = trader.ExecuteHarnessTool(c.Request.Context(), req)
	} else if task.Role == harness.RoleGrid {
		result, err = trader.ExecuteGridHarnessTool(c.Request.Context(), req)
	} else if h.cfg.Tools == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": "tool executor not configured"})
		return
	} else {
		result, err = h.cfg.Tools.ExecuteTool(c.Request.Context(), req, task.Identity)
	}
	if err != nil {
		writeHarnessExecutorError(c, err)
		return
	}
	writeHarnessEnvelope(c, http.StatusOK, harness.Envelope{
		Version: harness.ProtocolVersion, Type: harness.MsgToolResult,
		TaskID: task.TaskID, Attempt: task.Attempt,
		From: harness.ServiceBackend, To: harness.ServiceHarness, Role: task.Role,
		Payload: mustHarnessJSON(result), Timestamp: time.Now().UTC(),
	})
}

// HandleCredentialIssue re-authorizes the stored identity and issues a credential.
func (h *HarnessInternalHandler) HandleCredentialIssue(c *gin.Context) {
	if !h.requireMigrationsReady(c) {
		return
	}
	peer, ok := h.peer(c, harness.ServiceHarness)
	if !ok {
		return
	}
	env, err := readHarnessEnvelope(c, harness.HarnessToBackend, peer)
	if err != nil {
		writeHarnessProtocolError(c, err)
		return
	}
	var req harness.CredentialRequest
	if err := decodeStrictJSON(env.Payload, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	task, err := h.cfg.Tasks.GetTask(c.Request.Context(), req.TaskID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
		return
	}
	if task.Attempt != req.Attempt || (env.Role != "" && task.Role != env.Role) ||
		task.Status.Terminal() || task.CancelRequested || task.Cleared ||
		!task.Deadline.After(time.Now()) {
		c.JSON(http.StatusConflict, gin.H{"error": "task is not executable"})
		return
	}
	if task.UserID == "" || task.Channel == "" {
		c.JSON(http.StatusForbidden, gin.H{"error": "stored task identity is not authorized"})
		return
	}
	var cred harness.Credential
	if task.Role == harness.RoleTrader {
		cred, err = trader.IssueHarnessCredential(c.Request.Context(), req)
	} else if task.Role == harness.RoleGrid {
		cred, err = trader.IssueGridHarnessCredential(c.Request.Context(), req)
	} else if h.cfg.Credentials == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": "credential issuer not configured"})
		return
	} else {
		cred, err = h.cfg.Credentials.IssueCredential(c.Request.Context(), req, task.Identity)
	}
	if err != nil {
		writeHarnessExecutorError(c, err)
		return
	}
	if err := harness.ValidateCredential(cred); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	writeHarnessEnvelope(c, http.StatusOK, harness.Envelope{
		Version: harness.ProtocolVersion, Type: harness.MsgCredential,
		TaskID: task.TaskID, Attempt: task.Attempt,
		From: harness.ServiceBackend, To: harness.ServiceHarness, Role: task.Role,
		Payload: mustHarnessJSON(cred), Timestamp: time.Now().UTC(),
	})
}

// HandleEventReturn receives a durable progress event.
func (h *HarnessInternalHandler) HandleEventReturn(c *gin.Context) {
	if !h.requireMigrationsReady(c) {
		return
	}
	peer, ok := h.peer(c, harness.ServiceHarness)
	if !ok {
		return
	}
	env, err := readHarnessEnvelope(c, harness.HarnessToBackend, peer)
	if err != nil {
		writeHarnessProtocolError(c, err)
		return
	}
	var event harness.Event
	if err := decodeStrictJSON(env.Payload, &event); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if event.TaskID == "" || event.Attempt <= 0 || event.Seq <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "event task_id, attempt and seq are required"})
		return
	}
	task, err := h.cfg.Tasks.GetTask(c.Request.Context(), event.TaskID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
		return
	}
	if task.Attempt != event.Attempt || task.UserID == "" || task.Channel == "" {
		c.JSON(http.StatusForbidden, gin.H{"error": "stored task identity is not authorized"})
		return
	}
	if h.cfg.Events == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": "event sink not configured"})
		return
	}
	ackSeq, err := h.cfg.Events.ReturnEvent(c.Request.Context(), event)
	if err != nil {
		status := http.StatusConflict
		var pe *harness.ProtocolError
		if errors.As(err, &pe) {
			switch pe.Code {
			case "TASK_NOT_FOUND":
				status = http.StatusNotFound
			case "SESSION_EXPIRED":
				status = http.StatusGone
			case "EVENT_RETENTION_BYTES":
				status = http.StatusRequestEntityTooLarge
			}
			c.JSON(status, gin.H{"code": pe.Code, "message": pe.Message, "recoverable": pe.Recoverable})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	writeHarnessEnvelope(c, http.StatusOK, harness.Envelope{
		Version: harness.ProtocolVersion, Type: harness.MsgEventAck,
		TaskID: task.TaskID, Attempt: event.Attempt,
		From: harness.ServiceBackend, To: harness.ServiceHarness, Role: task.Role,
		Payload: mustHarnessJSON(map[string]any{
			"attempt": event.Attempt, "source_seq": event.Seq, "ack": ackSeq,
		}),
		Timestamp: time.Now().UTC(),
	})
}

// HandleTaskStatus returns the stored task state for recovery revalidation.
func (h *HarnessInternalHandler) HandleTaskStatus(c *gin.Context) {
	if !h.requireMigrationsReady(c) {
		return
	}
	peer, ok := h.peerAny(c, harness.ServiceBackend, harness.ServiceHarness)
	if !ok {
		return
	}
	task, err := h.cfg.Tasks.GetTask(c.Request.Context(), c.Param("id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
		return
	}
	writeHarnessEnvelope(c, http.StatusOK, harness.Envelope{
		Version: harness.ProtocolVersion, Type: harness.MsgTaskStatus,
		TaskID: task.TaskID, Attempt: task.Attempt, Role: task.Role,
		From: harness.ServiceBackend, To: peer.Service,
		Payload: mustHarnessJSON(task), Timestamp: time.Now().UTC(),
	})
}

func (h *HarnessInternalHandler) peer(c *gin.Context, role harness.ServiceRole) (harness.Identity, bool) {
	id, err := h.cfg.Identity(c.Request)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "mTLS peer identity required"})
		c.Abort()
		return id, false
	}
	if id.Service != role {
		c.JSON(http.StatusForbidden, gin.H{"error": "peer role not allowed"})
		c.Abort()
		return id, false
	}
	return id, true
}

func (h *HarnessInternalHandler) peerAny(c *gin.Context, roles ...harness.ServiceRole) (harness.Identity, bool) {
	id, err := h.cfg.Identity(c.Request)
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "mTLS peer identity required"})
		c.Abort()
		return id, false
	}
	for _, role := range roles {
		if id.Service == role {
			return id, true
		}
	}
	c.JSON(http.StatusForbidden, gin.H{"error": "peer role not allowed"})
	c.Abort()
	return id, false
}

func readHarnessEnvelope(c *gin.Context, dir harness.Direction, peer harness.Identity) (harness.Envelope, error) {
	var env harness.Envelope
	if err := decodeStrictBody(c, &env); err != nil {
		return env, err
	}
	if err := env.ValidatePeer(dir, peer); err != nil {
		return env, err
	}
	return env, nil
}

func decodeStrictBody(c *gin.Context, v any) error {
	data, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return err
	}
	return decodeStrictJSON(data, v)
}

func decodeStrictJSON(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("unexpected trailing JSON")
	}
	return nil
}

func writeHarnessEnvelope(c *gin.Context, status int, env harness.Envelope) {
	c.JSON(status, env)
}

func writeHarnessProtocolError(c *gin.Context, err error) {
	status := http.StatusBadRequest
	var pe *harness.ProtocolError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "UNAUTHENTICATED", "SPOOFED_IDENTITY", "UNAUTHORIZED_PEER":
			status = http.StatusUnauthorized
		}
		c.JSON(status, gin.H{"code": pe.Code, "message": pe.Message, "recoverable": pe.Recoverable})
		return
	}
	c.JSON(status, gin.H{"error": err.Error()})
}

func writeHarnessExecutorError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, harness.ErrNotImplemented):
		c.JSON(http.StatusNotImplemented, gin.H{"error": err.Error()})
	case errors.Is(err, harness.ErrTaskNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
	case errors.Is(err, harness.ErrActionNotExecutable):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
	}
}

func mustHarnessJSON(v any) json.RawMessage {
	data, _ := json.Marshal(v)
	return data
}
