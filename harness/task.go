// Package harness is the shared, business-DB-free core for the independent
// Harness process and the in-process bounded loops that reuse its mechanics.
package harness

import (
	"encoding/json"
	"errors"
	"time"
)

// TaskStatus is the lifecycle of a Harness task.
type TaskStatus string

const (
	TaskAccepted    TaskStatus = "accepted"
	TaskRunning     TaskStatus = "running"
	TaskCompleted   TaskStatus = "completed"
	TaskFailed      TaskStatus = "failed"
	TaskInterrupted TaskStatus = "interrupted"
	TaskCancelled   TaskStatus = "cancelled"
	TaskCleared     TaskStatus = "cleared"
)

// Terminal reports whether no further action may execute for the task.
func (s TaskStatus) Terminal() bool {
	switch s {
	case TaskCompleted, TaskFailed, TaskCancelled, TaskCleared:
		return true
	default:
		return false
	}
}

// committableTerminal reports whether a status may be committed as the task's
// terminal state. Interrupted is committable (09's backend accepts it as a
// terminal event state) even though Terminal() stays false, so a step marker
// can still answer a replayed step with ErrAcceptanceUnknown instead of a
// generic not-executable.
func committableTerminal(s TaskStatus) bool {
	return s.Terminal() || s == TaskInterrupted
}

// Task is the durable unit of work accepted by the Harness. Credentials are
// deliberately absent: they live only in memory and are re-fetched per task.
type Task struct {
	ID                string
	Attempt           int
	Digest            string
	Role              TaskRole
	Input             json.RawMessage
	Budget            Budget
	Deadline          time.Time
	Status            TaskStatus
	CancelRequested   bool
	Cleared           bool
	TerminalState     TaskStatus
	TerminalCommitted time.Time
	RoundsUsed        int
	ToolsUsed         int
	TokensUsed        int
	// ConnectionID identifies the model connection this task was first run on.
	// It is assigned at acceptance and survives a Harness restart, so 34 can
	// correlate the original upstream request with the task and its events.
	ConnectionID string
	// UpstreamAccepts counts model steps the Harness proved the upstream
	// accepted (a completed step). An unknown acceptance is not counted here;
	// its step stays unknown and is never retried automatically.
	UpstreamAccepts int
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// closed reports whether the task accepts no further model step or tool
// grant. A committed terminal state closes the task even when the status is
// only interrupted; a status alone (09's progress bookkeeping) does not, so a
// replayed step still reaches its durable marker.
func (t Task) closed() bool {
	return t.TerminalState != "" || t.Status.Terminal()
}

// AcceptRequest is the backend-supplied task envelope payload.
type AcceptRequest struct {
	ProtocolVersion string
	TaskID          string
	Attempt         int
	Digest          string
	Role            TaskRole
	Input           json.RawMessage
	Budget          Budget
	Deadline        time.Time
}

// Acceptance is the idempotent result of accepting a task.
type Acceptance struct {
	Task      Task
	Duplicate bool
}

// CancelRequest asks the Harness to mark a task cancelled before any further
// action executes.
type CancelRequest struct {
	TaskID  string
	Attempt int
}

// CancelResult reports whether the cancel mark was newly applied.
type CancelResult struct {
	TaskID  string
	Attempt int
	Marked  bool
	Status  TaskStatus
}

// AckRequest acknowledges a delivered event checkpoint.
type AckRequest struct {
	Attempt int
	Seqs    []int64
}

// ProtocolReject is the recoverable record kept when a peer speaks an
// incompatible protocol version.
type ProtocolReject struct {
	ID            int64
	Version       string
	Supported     string
	TaskID        string
	FromRole      ServiceRole
	MessageType   MessageType
	Reason        string
	PayloadDigest string
	Recoverable   bool
	CreatedAt     time.Time
}

var (
	ErrTaskNotFound     = errors.New("harness: task not found")
	ErrTaskConflict     = errors.New("harness: task digest conflict")
	ErrStepNotFound     = errors.New("harness: step not found")
	ErrUnauthorizedRole = errors.New("harness: task role not authorized")
	ErrNotImplemented   = errors.New("harness: not implemented")
)
