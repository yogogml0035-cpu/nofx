package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Assistant task states. A task is queued until the runner submits it, then
// running until exactly one terminal state is committed.
const (
	AgentTaskQueued      = "queued"
	AgentTaskRunning     = "running"
	AgentTaskCompleted   = "completed"
	AgentTaskFailed      = "failed"
	AgentTaskInterrupted = "interrupted"
	AgentTaskCancelled   = "cancelled"
)

// Terminal reasons kept on the task row for audit and client display.
const (
	AgentTaskReasonCancelled       = "cancelled"
	AgentTaskReasonCleared         = "cleared"
	AgentTaskReasonDeadline        = "deadline_exceeded"
	AgentTaskReasonRetentionAge    = "event_retention_age"
	AgentTaskReasonRetentionBytes  = "event_retention_bytes"
	AgentTaskReasonSubmitFailed    = "submit_failed"
	AgentTaskReasonSubmitUnknown   = "submit_unknown"
	AgentTaskReasonTerminalInvalid = "terminal_invalid"
)

const (
	// AgentTaskTimeout is the confirmed maximum assistant task runtime.
	AgentTaskTimeout = 10 * time.Minute
	// AgentTaskEventMaxAge is the confirmed per-task event retention window.
	AgentTaskEventMaxAge = 24 * time.Hour
	// AgentTaskEventMaxBytes is the confirmed per-task event byte ceiling.
	AgentTaskEventMaxBytes = 16 << 20
	// AgentTaskDedupWindow keeps the create dedup credential after a terminal
	// state so a lost response retry still returns the original task.
	AgentTaskDedupWindow = 24 * time.Hour

	AgentTaskChannelWeb     = "web"
	AgentTaskRoleAssistant  = "assistant"
	AgentTaskEventTypeDelta = "delta"
	AgentTaskEventTypeUsage = "usage"
)

var (
	ErrAgentTaskNotFound        = errors.New("agent task not found")
	ErrAgentTaskRequestConflict = errors.New("agent task request_id conflicts with a different payload")
	ErrAgentTaskAttemptConflict = errors.New("agent task attempt mismatch")
	ErrAgentTaskTerminal        = errors.New("agent task is already terminal")
	ErrAgentTaskCancelled       = errors.New("agent task is cancelled")
	ErrAgentTaskCleared         = errors.New("agent task is cleared")
	ErrAgentTaskStaleGeneration = errors.New("agent task session generation is stale")
	ErrAgentTaskDeadline        = errors.New("agent task deadline exceeded")
	ErrAgentTaskRetention       = errors.New("agent task event retention exceeded")
	// ErrAgentTaskRetentionAge and ErrAgentTaskRetentionBytes name the two
	// independent retention limits; both satisfy errors.Is(ErrAgentTaskRetention).
	ErrAgentTaskRetentionAge   = fmt.Errorf("%w: age", ErrAgentTaskRetention)
	ErrAgentTaskRetentionBytes = fmt.Errorf("%w: bytes", ErrAgentTaskRetention)
	ErrAgentTaskSeqConflict    = errors.New("agent task event sequence conflict")
	ErrAgentTaskInvalidCursor  = errors.New("agent task event cursor is invalid")
	ErrAgentTaskInvalidTask    = errors.New("agent task request is invalid")
	errDuplicateAgentTaskEvent = errors.New("agent task event is a resend")
)

// AgentSession is the per-user, per-channel session generation fence. Clear
// advances it; tasks and events carry the generation they belong to.
type AgentSession struct {
	UserID     string    `gorm:"column:user_id;primaryKey" json:"user_id"`
	Channel    string    `gorm:"column:channel;primaryKey" json:"channel"`
	Generation int64     `gorm:"column:generation;not null" json:"generation"`
	UpdatedAt  time.Time `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (AgentSession) TableName() string { return "agent_sessions" }

// AgentTask is one persisted assistant question. The row is also the create
// dedup credential: it keeps request_id and request_digest after compression.
type AgentTask struct {
	ID                  string     `gorm:"column:id;primaryKey" json:"id"`
	UserID              string     `gorm:"column:user_id;not null" json:"user_id"`
	Channel             string     `gorm:"column:channel;not null" json:"channel"`
	SessionGeneration   int64      `gorm:"column:session_generation;not null" json:"session_generation"`
	RequestID           string     `gorm:"column:request_id;not null" json:"request_id"`
	RequestDigest       string     `gorm:"column:request_digest;not null" json:"request_digest"`
	Role                string     `gorm:"column:role;not null" json:"role"`
	ModelID             string     `gorm:"column:model_id;not null;default:''" json:"model_id"`
	ModelRevision       string     `gorm:"column:model_revision;not null;default:''" json:"model_revision"`
	ReasoningEffort     string     `gorm:"column:reasoning_effort;not null;default:''" json:"reasoning_effort"`
	InputJSON           string     `gorm:"column:input_json;not null" json:"input_json"`
	WorkspaceFocusJSON  string     `gorm:"column:workspace_focus_json;not null;default:''" json:"workspace_focus_json"`
	Status              string     `gorm:"column:status;not null" json:"status"`
	CancelRequested     bool       `gorm:"column:cancel_requested;not null;default:false" json:"cancel_requested"`
	Cleared             bool       `gorm:"column:cleared;not null;default:false" json:"cleared"`
	TerminalReason      string     `gorm:"column:terminal_reason;not null;default:''" json:"terminal_reason"`
	TerminalCommittedAt *time.Time `gorm:"column:terminal_committed_at" json:"terminal_committed_at,omitempty"`
	DeadlineAt          time.Time  `gorm:"column:deadline_at;not null" json:"deadline_at"`
	LastSeq             int64      `gorm:"column:last_seq;not null;default:0" json:"last_seq"`
	EventBytes          int64      `gorm:"column:event_bytes;not null;default:0" json:"event_bytes"`
	EventCount          int        `gorm:"column:event_count;not null;default:0" json:"event_count"`
	SnapshotJSON        string     `gorm:"column:snapshot_json;not null;default:''" json:"snapshot_json"`
	SnapshotSeq         int64      `gorm:"column:snapshot_seq;not null;default:0" json:"snapshot_seq"`
	SnapshotAt          *time.Time `gorm:"column:snapshot_at" json:"snapshot_at,omitempty"`
	DedupUntil          *time.Time `gorm:"column:dedup_until" json:"dedup_until,omitempty"`
	CreatedAt           time.Time  `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt           time.Time  `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (AgentTask) TableName() string { return "agent_tasks" }

// AgentTaskEvent is one backend-assigned event in a task's contiguous seq.
// SourceSeq is the Harness-local sequence and is the resend dedup key.
type AgentTaskEvent struct {
	TaskID    string    `gorm:"column:task_id;primaryKey" json:"task_id"`
	Seq       int64     `gorm:"column:seq;primaryKey" json:"seq"`
	Attempt   int       `gorm:"column:attempt;not null" json:"attempt"`
	SourceSeq int64     `gorm:"column:source_seq;not null" json:"source_seq"`
	Type      string    `gorm:"column:type;not null" json:"type"`
	Payload   string    `gorm:"column:payload;not null" json:"payload"`
	SizeBytes int64     `gorm:"column:size_bytes;not null" json:"size_bytes"`
	CreatedAt time.Time `gorm:"column:created_at;not null" json:"created_at"`
}

func (AgentTaskEvent) TableName() string { return "agent_task_events" }

// CreateAgentTaskRequest is the validated create payload. The public HTTP
// handler resolves the model before calling this; the internal Harness accept
// path may leave ModelID empty for non-assistant roles.
type CreateAgentTaskRequest struct {
	ID                 string
	UserID             string
	Channel            string
	SessionGeneration  int64
	RequestID          string
	RequestDigest      string
	Role               string
	ModelID            string
	ModelRevision      string
	ReasoningEffort    string
	InputJSON          string
	WorkspaceFocusJSON string
	Deadline           time.Time
}

func (r CreateAgentTaskRequest) validate() error {
	if strings.TrimSpace(r.ID) == "" {
		return fmt.Errorf("%w: id is required", ErrAgentTaskInvalidTask)
	}
	if strings.TrimSpace(r.UserID) == "" {
		return fmt.Errorf("%w: user_id is required", ErrAgentTaskInvalidTask)
	}
	if strings.TrimSpace(r.Channel) == "" {
		return fmt.Errorf("%w: channel is required", ErrAgentTaskInvalidTask)
	}
	if r.SessionGeneration < 0 {
		return fmt.Errorf("%w: session generation must not be negative", ErrAgentTaskInvalidTask)
	}
	if strings.TrimSpace(r.RequestID) == "" {
		return fmt.Errorf("%w: request_id is required", ErrAgentTaskInvalidTask)
	}
	if strings.TrimSpace(r.RequestDigest) == "" {
		return fmt.Errorf("%w: request_digest is required", ErrAgentTaskInvalidTask)
	}
	if strings.TrimSpace(r.Role) == "" {
		return fmt.Errorf("%w: role is required", ErrAgentTaskInvalidTask)
	}
	if strings.TrimSpace(r.InputJSON) == "" || !json.Valid([]byte(r.InputJSON)) {
		return fmt.Errorf("%w: input_json must be valid JSON", ErrAgentTaskInvalidTask)
	}
	if r.Deadline.IsZero() {
		return fmt.Errorf("%w: deadline is required", ErrAgentTaskInvalidTask)
	}
	return nil
}

// CancelAgentTaskResult reports whether the cancel mark was newly applied.
type CancelAgentTaskResult struct {
	TaskID          string
	State           string
	Marked          bool
	Pending         bool
	AlreadyTerminal bool
}

// ClearAgentSessionResult reports the generation fence and what clear touched.
type ClearAgentSessionResult struct {
	Generation    int64
	Cancelled     int64
	DeletedEvents int64
}

// AgentTaskSnapshot is the deterministic terminal compression of a task's
// events. It is built without a model call.
type AgentTaskSnapshot struct {
	TaskID           string                      `json:"task_id"`
	State            string                      `json:"state"`
	TerminalReason   string                      `json:"terminal_reason,omitempty"`
	Text             string                      `json:"text"`
	Steps            []AgentTaskSnapshotStep     `json:"steps,omitempty"`
	Tools            []AgentTaskSnapshotTool     `json:"tools,omitempty"`
	Proposals        []AgentTaskSnapshotProposal `json:"proposals"`
	PromptTokens     int                         `json:"prompt_tokens"`
	CompletionTokens int                         `json:"completion_tokens"`
	EventCount       int                         `json:"event_count"`
	LastSeq          int64                       `json:"last_seq"`
}

type AgentTaskSnapshotStep struct {
	Seq  int64  `json:"seq"`
	Type string `json:"type"`
}

type AgentTaskSnapshotTool struct {
	Seq            int64                `json:"seq"`
	CallID         string               `json:"call_id"`
	Kind           string               `json:"kind"`
	State          string               `json:"state"`
	TargetLabel    string               `json:"target_label,omitempty"`
	AccountChoices []AgentAccountChoice `json:"account_choices,omitempty"`
}

type AgentTaskSnapshotProposal struct {
	ProposalID string `json:"proposal_id"`
}

// AgentTaskStore stores assistant tasks, their session generation and their
// contiguous event sequence.
type AgentTaskStore struct {
	db  *gorm.DB
	now func() time.Time
}

func NewAgentTaskStore(db *gorm.DB) *AgentTaskStore {
	return &AgentTaskStore{db: db, now: time.Now}
}

// AgentTask returns the assistant task store. It is stateless beyond the
// database handle, so no shared mutable client is kept on Store.
func (s *Store) AgentTask() *AgentTaskStore {
	return NewAgentTaskStore(s.gdb)
}

const agentTaskMigrationID = "agent_tasks_v1"

func init() {
	RegisterMigration(Migration{ID: agentTaskMigrationID, Run: migrateAgentTasks})
}

func migrateAgentTasks(tx *gorm.DB) (int64, error) {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS agent_sessions (
			user_id TEXT NOT NULL,
			channel TEXT NOT NULL,
			generation BIGINT NOT NULL DEFAULT 0,
			updated_at TIMESTAMP NOT NULL,
			PRIMARY KEY (user_id, channel)
		)`,
		`CREATE TABLE IF NOT EXISTS agent_tasks (
			id TEXT PRIMARY KEY,
			user_id TEXT NOT NULL,
			channel TEXT NOT NULL,
			session_generation BIGINT NOT NULL DEFAULT 0,
			request_id TEXT NOT NULL,
			request_digest TEXT NOT NULL,
			role TEXT NOT NULL,
			model_id TEXT NOT NULL DEFAULT '',
			model_revision TEXT NOT NULL DEFAULT '',
			reasoning_effort TEXT NOT NULL DEFAULT '',
			input_json TEXT NOT NULL,
			workspace_focus_json TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			cancel_requested BOOLEAN NOT NULL DEFAULT FALSE,
			cleared BOOLEAN NOT NULL DEFAULT FALSE,
			terminal_reason TEXT NOT NULL DEFAULT '',
			terminal_committed_at TIMESTAMP,
			deadline_at TIMESTAMP NOT NULL,
			last_seq BIGINT NOT NULL DEFAULT 0,
			event_bytes BIGINT NOT NULL DEFAULT 0,
			event_count INTEGER NOT NULL DEFAULT 0,
			snapshot_json TEXT NOT NULL DEFAULT '',
			snapshot_seq BIGINT NOT NULL DEFAULT 0,
			snapshot_at TIMESTAMP,
			dedup_until TIMESTAMP,
			created_at TIMESTAMP NOT NULL,
			updated_at TIMESTAMP NOT NULL,
			UNIQUE (user_id, channel, session_generation, request_id)
		)`,
		`CREATE TABLE IF NOT EXISTS agent_task_events (
			task_id TEXT NOT NULL,
			seq BIGINT NOT NULL,
			attempt INTEGER NOT NULL,
			source_seq BIGINT NOT NULL,
			type TEXT NOT NULL,
			payload TEXT NOT NULL,
			size_bytes BIGINT NOT NULL,
			created_at TIMESTAMP NOT NULL,
			PRIMARY KEY (task_id, seq),
			UNIQUE (task_id, attempt, source_seq)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_tasks_session
			ON agent_tasks (user_id, channel, session_generation, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_agent_task_events_task
			ON agent_task_events (task_id, seq)`,
	}
	for _, stmt := range stmts {
		if err := tx.Exec(stmt).Error; err != nil {
			return 0, fmt.Errorf("agent task migration: %w", err)
		}
	}
	return 0, nil
}

// CreateTask inserts a queued task. The unique key is the user, channel,
// session generation and request_id. A retry with the same digest returns the
// original row; a different digest is a conflict.
func (s *AgentTaskStore) CreateTask(ctx context.Context, req CreateAgentTaskRequest) (AgentTask, bool, error) {
	if err := req.validate(); err != nil {
		return AgentTask{}, false, err
	}
	current, err := s.CurrentGeneration(ctx, req.UserID, req.Channel)
	if err != nil {
		return AgentTask{}, false, err
	}
	if req.SessionGeneration != current {
		return AgentTask{}, false, ErrAgentTaskStaleGeneration
	}
	now := s.now().UTC()
	task := AgentTask{
		ID: req.ID, UserID: req.UserID, Channel: req.Channel,
		SessionGeneration: req.SessionGeneration, RequestID: req.RequestID,
		RequestDigest: req.RequestDigest, Role: req.Role, ModelID: req.ModelID,
		ModelRevision: req.ModelRevision, ReasoningEffort: req.ReasoningEffort,
		InputJSON: req.InputJSON, WorkspaceFocusJSON: req.WorkspaceFocusJSON,
		Status: AgentTaskQueued, DeadlineAt: req.Deadline.UTC(),
		CreatedAt: now, UpdatedAt: now,
	}
	res := s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&task)
	if res.Error != nil {
		return AgentTask{}, false, res.Error
	}
	if res.RowsAffected == 1 {
		return task, true, nil
	}
	existing, err := s.getByRequest(ctx, req.UserID, req.Channel, req.SessionGeneration, req.RequestID)
	if err != nil {
		return AgentTask{}, false, err
	}
	if existing.RequestDigest != req.RequestDigest {
		return AgentTask{}, false, ErrAgentTaskRequestConflict
	}
	return existing, false, nil
}

func (s *AgentTaskStore) getByRequest(ctx context.Context, userID, channel string, generation int64, requestID string) (AgentTask, error) {
	var task AgentTask
	err := s.db.WithContext(ctx).Where(
		"user_id = ? AND channel = ? AND session_generation = ? AND request_id = ?",
		userID, channel, generation, requestID,
	).First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return AgentTask{}, ErrAgentTaskNotFound
	}
	return task, err
}

// GetTask loads a task by ID without a user filter. It is for the mTLS
// Harness boundary only; public handlers use GetTaskForUser.
func (s *AgentTaskStore) GetTask(ctx context.Context, taskID string) (AgentTask, error) {
	var task AgentTask
	err := s.db.WithContext(ctx).Where("id = ?", taskID).First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return AgentTask{}, ErrAgentTaskNotFound
	}
	return task, err
}

// GetTaskForUser loads a task only when it belongs to the user and channel.
// A foreign task is reported as not found so no content leaks.
func (s *AgentTaskStore) GetTaskForUser(ctx context.Context, userID, channel, taskID string) (AgentTask, error) {
	var task AgentTask
	err := s.db.WithContext(ctx).Where(
		"id = ? AND user_id = ? AND channel = ?", taskID, userID, channel,
	).First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return AgentTask{}, ErrAgentTaskNotFound
	}
	return task, err
}

// MarkRunning performs the single queued -> running transition.
func (s *AgentTaskStore) MarkRunning(ctx context.Context, taskID string) (bool, error) {
	res := s.db.WithContext(ctx).Model(&AgentTask{}).Where(
		"id = ? AND status = ? AND terminal_committed_at IS NULL AND cleared = ? AND cancel_requested = ?",
		taskID, AgentTaskQueued, false, false,
	).Updates(map[string]any{"status": AgentTaskRunning, "updated_at": s.now().UTC()})
	return res.RowsAffected == 1, res.Error
}

// RequestCancel marks a task cancelled before any terminal state. It never
// rewrites a terminal task; the caller reports already_terminal instead.
func (s *AgentTaskStore) RequestCancel(ctx context.Context, userID, channel, taskID string) (CancelAgentTaskResult, error) {
	task, err := s.GetTaskForUser(ctx, userID, channel, taskID)
	if err != nil {
		return CancelAgentTaskResult{}, err
	}
	if task.TerminalCommittedAt != nil {
		return CancelAgentTaskResult{
			TaskID: task.ID, State: task.Status, Marked: false, Pending: false, AlreadyTerminal: true,
		}, nil
	}
	res := s.db.WithContext(ctx).Model(&AgentTask{}).Where(
		"id = ? AND terminal_committed_at IS NULL AND cancel_requested = ? AND cleared = ?",
		taskID, false, false,
	).Updates(map[string]any{"cancel_requested": true, "updated_at": s.now().UTC()})
	if res.Error != nil {
		return CancelAgentTaskResult{}, res.Error
	}
	marked := res.RowsAffected == 1
	// A concurrent cancel may have won the mark. Re-read so the answer reports
	// the pending state instead of the stale pre-update row.
	fresh, err := s.GetTaskForUser(ctx, userID, channel, taskID)
	if err != nil {
		return CancelAgentTaskResult{}, err
	}
	return CancelAgentTaskResult{
		TaskID: fresh.ID, State: fresh.Status, Marked: marked,
		Pending:         fresh.CancelRequested && fresh.TerminalCommittedAt == nil,
		AlreadyTerminal: fresh.TerminalCommittedAt != nil,
	}, nil
}

// SealCancelled commits the cancelled terminal state only after the cancel
// mark exists. It is the fence that stops a late completion from winning.
func (s *AgentTaskStore) SealCancelled(ctx context.Context, taskID string, attempt int, reason string) (bool, error) {
	return s.commitTerminal(ctx, taskID, attempt, AgentTaskCancelled, reason)
}

// AppendAgentTaskEvent is one Harness progress event. SourceSeq is the
// Harness-local sequence and the resend dedup key; the backend assigns Seq.
type AppendAgentTaskEvent struct {
	TaskID      string
	Attempt     int
	SourceSeq   int64
	Type        string
	Payload     string
	CompletedAt time.Time
}

// AppendTaskEvent validates the task fence, allocates the next contiguous seq
// and persists the event in one transaction. A resend returns the original seq
// without inserting a second row. A terminal event also commits the terminal
// state in the same transaction.
func (s *AgentTaskStore) AppendTaskEvent(ctx context.Context, input AppendAgentTaskEvent) (AgentTaskEvent, bool, error) {
	if strings.TrimSpace(input.TaskID) == "" || input.Attempt <= 0 || input.SourceSeq <= 0 || strings.TrimSpace(input.Type) == "" {
		return AgentTaskEvent{}, false, fmt.Errorf("%w: task_id, attempt, source_seq and type are required", ErrAgentTaskInvalidTask)
	}
	if !json.Valid([]byte(input.Payload)) {
		return AgentTaskEvent{}, false, fmt.Errorf("%w: payload must be valid JSON", ErrAgentTaskInvalidTask)
	}
	if norm, changed := NormalizeAgentToolEventPayload(input.Type, []byte(input.Payload)); changed {
		input.Payload = string(norm)
	}
	task, err := s.GetTask(ctx, input.TaskID)
	if err != nil {
		return AgentTaskEvent{}, false, err
	}
	if input.Attempt != 1 {
		return AgentTaskEvent{}, false, ErrAgentTaskAttemptConflict
	}
	if task.Cleared {
		return AgentTaskEvent{}, false, ErrAgentTaskCleared
	}
	if task.TerminalCommittedAt != nil {
		return AgentTaskEvent{}, false, ErrAgentTaskTerminal
	}
	if task.CancelRequested {
		return AgentTaskEvent{}, false, ErrAgentTaskCancelled
	}
	generation, err := s.CurrentGeneration(ctx, task.UserID, task.Channel)
	if err != nil {
		return AgentTaskEvent{}, false, err
	}
	if task.SessionGeneration != generation {
		return AgentTaskEvent{}, false, ErrAgentTaskStaleGeneration
	}
	now := s.now().UTC()
	createdAt := task.CreatedAt.UTC()
	eventTime := now
	completedAt := input.CompletedAt.UTC()
	// Ignore CompletedAt timestamps before task creation so bogus/epoch clocks
	// cannot bypass deadlines or backdate retention/dedup windows.
	completedValid := !input.CompletedAt.IsZero() && !completedAt.Before(createdAt)
	completedBeforeDeadline := completedValid && !completedAt.After(task.DeadlineAt.UTC())
	if completedValid {
		eventTime = completedAt
	}
	if eventTime.Before(createdAt) {
		eventTime = createdAt
	}
	if !task.DeadlineAt.After(now) && !completedBeforeDeadline {
		_, _ = s.CommitTerminal(ctx, task.ID, input.Attempt, AgentTaskInterrupted, AgentTaskReasonDeadline)
		return AgentTaskEvent{}, false, ErrAgentTaskDeadline
	}
	if eventTime.Sub(task.CreatedAt) > AgentTaskEventMaxAge {
		_, _ = s.CommitTerminal(ctx, task.ID, input.Attempt, AgentTaskFailed, AgentTaskReasonRetentionAge)
		return AgentTaskEvent{}, false, ErrAgentTaskRetentionAge
	}
	size := int64(len(input.Payload))
	if task.EventBytes+size > AgentTaskEventMaxBytes {
		_, _ = s.CommitTerminal(ctx, task.ID, input.Attempt, AgentTaskFailed, AgentTaskReasonRetentionBytes)
		return AgentTaskEvent{}, false, ErrAgentTaskRetentionBytes
	}

	var existing AgentTaskEvent
	err = s.db.WithContext(ctx).Where(
		"task_id = ? AND attempt = ? AND source_seq = ?", input.TaskID, input.Attempt, input.SourceSeq,
	).First(&existing).Error
	if err == nil {
		return existing, true, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return AgentTaskEvent{}, false, err
	}

	var out AgentTaskEvent
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current AgentTask
		if err := tx.Where("id = ?", input.TaskID).First(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAgentTaskNotFound
			}
			return err
		}
		if current.TerminalCommittedAt != nil {
			return ErrAgentTaskTerminal
		}
		if current.Cleared {
			return ErrAgentTaskCleared
		}
		if current.CancelRequested {
			return ErrAgentTaskCancelled
		}
		terminalState, terminalReason := "", ""
		if input.Type == "terminal" {
			var p struct {
				State  string `json:"state"`
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal([]byte(input.Payload), &p); err != nil {
				return fmt.Errorf("%w: terminal payload must be JSON", ErrAgentTaskInvalidTask)
			}
			if !validAgentTaskTerminal(p.State) {
				return fmt.Errorf("%w: terminal state %q", ErrAgentTaskInvalidTask, p.State)
			}
			terminalState, terminalReason = p.State, p.Reason
		}
		res := tx.Model(&AgentTask{}).Where(
			"id = ? AND last_seq = ? AND terminal_committed_at IS NULL AND cleared = ?",
			input.TaskID, current.LastSeq, false,
		).Updates(map[string]any{
			"last_seq": current.LastSeq + 1, "event_bytes": current.EventBytes + size,
			"event_count": current.EventCount + 1, "updated_at": now,
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrAgentTaskSeqConflict
		}
		out = AgentTaskEvent{
			TaskID: input.TaskID, Seq: current.LastSeq + 1, Attempt: input.Attempt,
			SourceSeq: input.SourceSeq, Type: input.Type, Payload: input.Payload,
			SizeBytes: size, CreatedAt: eventTime,
		}
		if err := tx.Create(&out).Error; err != nil {
			var dup AgentTaskEvent
			if err2 := tx.Where(
				"task_id = ? AND attempt = ? AND source_seq = ?", input.TaskID, input.Attempt, input.SourceSeq,
			).First(&dup).Error; err2 == nil {
				out = dup
				return errDuplicateAgentTaskEvent
			}
			return err
		}
		if input.Type != "terminal" {
			return nil
		}
		q := tx.Model(&AgentTask{}).Where("id = ? AND terminal_committed_at IS NULL AND cleared = ?", input.TaskID, false)
		if terminalState == AgentTaskCancelled {
			q = q.Where("cancel_requested = ?", true)
		} else {
			q = q.Where("cancel_requested = ?", false)
		}
		if terminalState == AgentTaskCompleted {
			q = q.Where("status = ?", AgentTaskRunning)
		}
		res = q.Updates(map[string]any{
			"status": terminalState, "terminal_reason": terminalReason,
			"terminal_committed_at": eventTime, "updated_at": now,
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrAgentTaskTerminal
		}
		current.LastSeq = out.Seq
		current.EventCount++
		current.EventBytes += size
		events, err := listAgentTaskEventsTx(tx, input.TaskID)
		if err != nil {
			return err
		}
		snapshot := CompressAgentTaskEvents(current, events, terminalState, terminalReason)
		raw, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}
		if err := tx.Model(&AgentTask{}).Where("id = ?", input.TaskID).Updates(map[string]any{
			"snapshot_json": string(raw), "snapshot_seq": current.LastSeq, "snapshot_at": eventTime,
			"dedup_until": eventTime.Add(AgentTaskDedupWindow), "event_bytes": 0,
		}).Error; err != nil {
			return err
		}
		return tx.Where("task_id = ?", input.TaskID).Delete(&AgentTaskEvent{}).Error
	})
	if err != nil {
		if errors.Is(err, errDuplicateAgentTaskEvent) {
			return out, true, nil
		}
		return AgentTaskEvent{}, false, err
	}
	return out, false, nil
}

// CurrentGeneration returns the session generation for a user and channel.
// A missing session row is generation zero.
func (s *AgentTaskStore) CurrentGeneration(ctx context.Context, userID, channel string) (int64, error) {
	var session AgentSession
	err := s.db.WithContext(ctx).Where("user_id = ? AND channel = ?", userID, channel).First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	return session.Generation, err
}

// ListTaskEvents returns events after a contiguous cursor. Once the terminal
// snapshot exists, a cursor behind it resumes from the snapshot boundary.
func (s *AgentTaskStore) ListTaskEvents(ctx context.Context, userID, channel, taskID string, after int64, limit int) ([]AgentTaskEvent, error) {
	task, err := s.GetTaskForUser(ctx, userID, channel, taskID)
	if err != nil {
		return nil, err
	}
	if after < 0 || after > task.LastSeq {
		return nil, ErrAgentTaskInvalidCursor
	}
	start := after
	if after < task.SnapshotSeq {
		start = task.SnapshotSeq
	}
	if limit <= 0 {
		limit = 500
	}
	var events []AgentTaskEvent
	err = s.db.WithContext(ctx).Where("task_id = ? AND seq > ?", taskID, start).
		Order("seq ASC").Limit(limit).Find(&events).Error
	return events, err
}

// ListSessionTasks returns the current generation's tasks, newest first.
func (s *AgentTaskStore) ListSessionTasks(ctx context.Context, userID, channel string, generation int64, limit int) ([]AgentTask, error) {
	if limit <= 0 {
		limit = 50
	}
	var tasks []AgentTask
	err := s.db.WithContext(ctx).Where(
		"user_id = ? AND channel = ? AND session_generation = ?", userID, channel, generation,
	).Order("created_at DESC").Limit(limit).Find(&tasks).Error
	return tasks, err
}

// ListQueued returns tasks waiting for their first Harness submission.
func (s *AgentTaskStore) ListQueued(ctx context.Context, limit int) ([]AgentTask, error) {
	if limit <= 0 {
		limit = 50
	}
	var tasks []AgentTask
	err := s.db.WithContext(ctx).Where(
		"status = ? AND terminal_committed_at IS NULL", AgentTaskQueued,
	).Order("created_at ASC").Limit(limit).Find(&tasks).Error
	return tasks, err
}

// ListCancelPending returns cancel-marked tasks that still need the Harness
// cancellation or the local terminal seal.
func (s *AgentTaskStore) ListCancelPending(ctx context.Context, limit int) ([]AgentTask, error) {
	if limit <= 0 {
		limit = 50
	}
	var tasks []AgentTask
	err := s.db.WithContext(ctx).Where(
		"cancel_requested = ? AND terminal_committed_at IS NULL", true,
	).Order("updated_at ASC").Limit(limit).Find(&tasks).Error
	return tasks, err
}

// ListActiveByChannel returns running non-terminal tasks for one channel.
func (s *AgentTaskStore) ListActiveByChannel(ctx context.Context, channel string, limit int) ([]AgentTask, error) {
	if limit <= 0 {
		limit = 50
	}
	var tasks []AgentTask
	err := s.db.WithContext(ctx).Where(
		"channel = ? AND status = ? AND terminal_committed_at IS NULL AND cleared = ?",
		channel, AgentTaskRunning, false,
	).Order("created_at ASC").Limit(limit).Find(&tasks).Error
	return tasks, err
}

// ListOverdue returns non-terminal tasks whose absolute deadline has passed.
func (s *AgentTaskStore) ListOverdue(ctx context.Context, limit int) ([]AgentTask, error) {
	if limit <= 0 {
		limit = 50
	}
	var tasks []AgentTask
	err := s.db.WithContext(ctx).Where(
		"deadline_at < ? AND terminal_committed_at IS NULL", s.now().UTC(),
	).Order("deadline_at ASC").Limit(limit).Find(&tasks).Error
	return tasks, err
}

// SweepRetention deletes event payloads older than AgentTaskEventMaxAge and
// clears expired terminal snapshots while keeping task rows as dedup records.
func (s *AgentTaskStore) SweepRetention(ctx context.Context) (deletedEvents, clearedSnapshots int64, err error) {
	cutoff := s.now().UTC().Add(-AgentTaskEventMaxAge)
	evRes := s.db.WithContext(ctx).Where("created_at < ?", cutoff).Delete(&AgentTaskEvent{})
	if evRes.Error != nil {
		return 0, 0, evRes.Error
	}
	snapRes := s.db.WithContext(ctx).Model(&AgentTask{}).Where(
		"terminal_committed_at IS NOT NULL AND snapshot_json <> '' AND snapshot_at IS NOT NULL AND snapshot_at < ?",
		cutoff,
	).Updates(map[string]any{
		"snapshot_json": "",
		"event_bytes":   0,
		"updated_at":    s.now().UTC(),
	})
	if snapRes.Error != nil {
		return evRes.RowsAffected, 0, snapRes.Error
	}
	return evRes.RowsAffected, snapRes.RowsAffected, nil
}

// ExpireOverdue commits interrupted for every non-terminal task whose absolute
// deadline has passed. The deadline is read from the row, so a restart does not
// reset the clock.
func (s *AgentTaskStore) ExpireOverdue(ctx context.Context) (int64, error) {
	now := s.now().UTC()
	var tasks []AgentTask
	if err := s.db.WithContext(ctx).Where(
		"deadline_at < ? AND terminal_committed_at IS NULL", now,
	).Find(&tasks).Error; err != nil {
		return 0, err
	}
	var count int64
	for _, task := range tasks {
		ok, err := s.commitTerminal(ctx, task.ID, 1, AgentTaskInterrupted, AgentTaskReasonDeadline)
		if err != nil {
			return count, err
		}
		if ok {
			count++
		}
	}
	return count, nil
}

// ClearSession advances the session generation, cancels every uncommitted task
// in older generations and deletes their event/snapshot content. Task rows stay
// as audit and dedup credentials. A stale expected generation is rejected so a
// delayed clear cannot wipe a newer session.
func (s *AgentTaskStore) ClearSession(ctx context.Context, userID, channel string, expected int64) (ClearAgentSessionResult, error) {
	now := s.now().UTC()
	var result ClearAgentSessionResult
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := ensureProposalSessionRow(tx, userID, channel, now); err != nil {
			return err
		}
		var session AgentSession
		if err := lockProposalRow(tx).Where("user_id = ? AND channel = ?", userID, channel).First(&session).Error; err != nil {
			return err
		}
		if expected >= 0 && session.Generation != expected {
			return ErrAgentTaskStaleGeneration
		}
		newGeneration := session.Generation + 1
		if err := tx.Model(&AgentSession{}).Where("user_id = ? AND channel = ?", userID, channel).
			Updates(map[string]any{"generation": newGeneration, "updated_at": now}).Error; err != nil {
			return err
		}
		var tasks []AgentTask
		if err := tx.Where(
			"user_id = ? AND channel = ? AND session_generation < ? AND terminal_committed_at IS NULL",
			userID, channel, newGeneration,
		).Find(&tasks).Error; err != nil {
			return err
		}
		for _, task := range tasks {
			res := tx.Model(&AgentTask{}).Where("id = ? AND terminal_committed_at IS NULL", task.ID).
				Updates(map[string]any{
					"status": AgentTaskCancelled, "terminal_reason": AgentTaskReasonCleared,
					"cancel_requested": true, "cleared": true,
					"terminal_committed_at": now, "updated_at": now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 1 {
				result.Cancelled++
			}
		}
		var taskIDs []string
		if err := tx.Model(&AgentTask{}).Where(
			"user_id = ? AND channel = ? AND session_generation < ?", userID, channel, newGeneration,
		).Pluck("id", &taskIDs).Error; err != nil {
			return err
		}
		if len(taskIDs) > 0 {
			res := tx.Where("task_id IN ?", taskIDs).Delete(&AgentTaskEvent{})
			if res.Error != nil {
				return res.Error
			}
			result.DeletedEvents = res.RowsAffected
			if err := tx.Model(&AgentTask{}).Where("id IN ?", taskIDs).Updates(map[string]any{
				"snapshot_json": "", "snapshot_seq": 0, "snapshot_at": nil, "event_bytes": 0,
			}).Error; err != nil {
				return err
			}
		}
		if _, err := invalidateSessionTx(tx, userID, channel, newGeneration, now); err != nil {
			return err
		}
		result.Generation = newGeneration
		return nil
	})
	return result, err
}

// CommitTerminal commits one terminal state. A completion requires the task to
// be running and not cancel-marked; a cancellation requires the mark.
func (s *AgentTaskStore) CommitTerminal(ctx context.Context, taskID string, attempt int, state, reason string) (bool, error) {
	return s.commitTerminal(ctx, taskID, attempt, state, reason)
}

func validAgentTaskTerminal(state string) bool {
	switch state {
	case AgentTaskCompleted, AgentTaskFailed, AgentTaskInterrupted, AgentTaskCancelled:
		return true
	default:
		return false
	}
}

func (s *AgentTaskStore) commitTerminal(ctx context.Context, taskID string, attempt int, state, reason string) (bool, error) {
	if !validAgentTaskTerminal(state) {
		return false, fmt.Errorf("%w: %q", ErrAgentTaskInvalidTask, state)
	}
	if attempt <= 0 {
		return false, ErrAgentTaskAttemptConflict
	}
	now := s.now().UTC()
	committed := false
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task AgentTask
		if err := tx.Where("id = ?", taskID).First(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAgentTaskNotFound
			}
			return err
		}
		if task.TerminalCommittedAt != nil {
			return nil
		}
		if task.Cleared {
			return nil
		}
		q := tx.Model(&AgentTask{}).Where("id = ? AND terminal_committed_at IS NULL AND cleared = ?", taskID, false)
		switch state {
		case AgentTaskCancelled:
			q = q.Where("cancel_requested = ?", true)
		case AgentTaskCompleted:
			q = q.Where("cancel_requested = ? AND status = ?", false, AgentTaskRunning)
		default:
			q = q.Where("cancel_requested = ?", false)
		}
		res := q.Updates(map[string]any{
			"status": state, "terminal_reason": reason,
			"terminal_committed_at": now, "updated_at": now,
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return nil
		}
		if err := s.appendTerminalEventTx(tx, &task, state, reason, now); err != nil {
			return err
		}
		events, err := listAgentTaskEventsTx(tx, taskID)
		if err != nil {
			return err
		}
		snapshot := CompressAgentTaskEvents(task, events, state, reason)
		raw, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}
		if err := tx.Model(&AgentTask{}).Where("id = ?", taskID).Updates(map[string]any{
			"snapshot_json": string(raw), "snapshot_seq": task.LastSeq, "snapshot_at": now,
			"dedup_until": now.Add(AgentTaskDedupWindow), "event_bytes": 0,
		}).Error; err != nil {
			return err
		}
		if err := tx.Where("task_id = ?", taskID).Delete(&AgentTaskEvent{}).Error; err != nil {
			return err
		}
		committed = true
		return nil
	})
	return committed, err
}

func (s *AgentTaskStore) appendTerminalEventTx(tx *gorm.DB, task *AgentTask, state, reason string, now time.Time) error {
	events, err := listAgentTaskEventsTx(tx, task.ID)
	if err != nil {
		return err
	}
	if len(events) > 0 && events[len(events)-1].Type == "terminal" {
		return nil
	}
	payload, err := json.Marshal(map[string]string{"state": state, "reason": reason})
	if err != nil {
		return err
	}
	event := AgentTaskEvent{
		TaskID: task.ID, Seq: task.LastSeq + 1, Attempt: 1, SourceSeq: 0,
		Type: "terminal", Payload: string(payload), SizeBytes: int64(len(payload)), CreatedAt: now,
	}
	if err := tx.Create(&event).Error; err != nil {
		return err
	}
	task.LastSeq = event.Seq
	task.EventCount++
	task.EventBytes += event.SizeBytes
	return tx.Model(&AgentTask{}).Where("id = ?", task.ID).Updates(map[string]any{
		"last_seq": task.LastSeq, "event_count": task.EventCount, "event_bytes": task.EventBytes,
	}).Error
}

func listAgentTaskEventsTx(tx *gorm.DB, taskID string) ([]AgentTaskEvent, error) {
	var events []AgentTaskEvent
	err := tx.Where("task_id = ?", taskID).Order("seq ASC").Find(&events).Error
	return events, err
}

// CompressAgentTaskEvents builds the terminal snapshot from the event order.
// It never calls a model and produces identical bytes for identical events.
func CompressAgentTaskEvents(task AgentTask, events []AgentTaskEvent, state, reason string) AgentTaskSnapshot {
	snapshot := AgentTaskSnapshot{
		TaskID: task.ID, State: state, TerminalReason: reason,
		LastSeq: task.LastSeq, EventCount: len(events),
		Proposals: make([]AgentTaskSnapshotProposal, 0),
	}
	tools := map[string]*AgentTaskSnapshotTool{}
	var order []string
	seenProps := map[string]bool{}
	for _, event := range events {
		switch event.Type {
		case AgentTaskEventTypeDelta:
			var p struct {
				Text string `json:"text"`
			}
			if json.Unmarshal([]byte(event.Payload), &p) == nil {
				snapshot.Text += p.Text
			}
		case "tool_granted", "tool_result":
			norm, _ := NormalizeAgentToolEventPayload(event.Type, []byte(event.Payload))
			var p struct {
				CallID         string               `json:"call_id"`
				Kind           string               `json:"kind"`
				State          string               `json:"state"`
				TargetLabel    string               `json:"target_label"`
				AccountChoices []AgentAccountChoice `json:"account_choices"`
			}
			if json.Unmarshal(norm, &p) != nil || p.CallID == "" {
				continue
			}
			tool, ok := tools[p.CallID]
			if !ok {
				tool = &AgentTaskSnapshotTool{Seq: event.Seq, CallID: p.CallID}
				tools[p.CallID] = tool
				order = append(order, p.CallID)
			}
			if p.Kind != "" && (tool.Kind == "" || (tool.Kind == "other" && p.Kind != "other")) {
				tool.Kind = p.Kind
			}
			if tool.State == "" || tool.State == "running" {
				if tool.State == "" || p.State != "running" {
					tool.State = p.State
				}
			}
			if p.TargetLabel != "" {
				tool.TargetLabel = p.TargetLabel
			}
			if len(p.AccountChoices) > 0 {
				tool.AccountChoices = p.AccountChoices
			}
		case "action_proposal":
			var p struct {
				ProposalID string `json:"proposal_id"`
			}
			if json.Unmarshal([]byte(event.Payload), &p) == nil && p.ProposalID != "" && !seenProps[p.ProposalID] {
				seenProps[p.ProposalID] = true
				snapshot.Proposals = append(snapshot.Proposals, AgentTaskSnapshotProposal{ProposalID: p.ProposalID})
			}
		case AgentTaskEventTypeUsage:
			var p struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
			}
			if json.Unmarshal([]byte(event.Payload), &p) == nil {
				snapshot.PromptTokens += p.PromptTokens
				snapshot.CompletionTokens += p.CompletionTokens
			}
		case "terminal":
			var p struct {
				State  string `json:"state"`
				Reason string `json:"reason"`
			}
			if json.Unmarshal([]byte(event.Payload), &p) == nil {
				if p.State != "" {
					snapshot.State = p.State
				}
				if p.Reason != "" {
					snapshot.TerminalReason = p.Reason
				}
			}
		default:
			snapshot.Steps = append(snapshot.Steps, AgentTaskSnapshotStep{Seq: event.Seq, Type: event.Type})
		}
	}
	for _, callID := range order {
		if tools[callID].State == "" {
			tools[callID].State = "unknown"
		}
		snapshot.Tools = append(snapshot.Tools, *tools[callID])
	}
	switch snapshot.State {
	case AgentTaskCompleted, AgentTaskFailed, AgentTaskInterrupted, AgentTaskCancelled:
		for i := range snapshot.Tools {
			if snapshot.Tools[i].State == "running" {
				snapshot.Tools[i].State = "unknown"
			}
		}
	}
	return snapshot
}

// NewAgentTaskID returns a fresh task ID.
func NewAgentTaskID() string { return uuid.NewString() }
