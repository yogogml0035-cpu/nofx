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
	CreatedAt         time.Time
	UpdatedAt         time.Time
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
