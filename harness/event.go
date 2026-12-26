package harness

import (
	"encoding/json"
	"time"
)

// Event is a durable progress record awaiting return to the backend.
type Event struct {
	TaskID    string
	Attempt   int
	Seq       int64
	Type      string
	Payload   json.RawMessage
	Delivered bool
	CreatedAt time.Time
}

// Event types emitted by the Harness core.
const (
	EventTaskAccepted    = "task_accepted"
	EventStepStarted     = "step_started"
	EventStepCompleted   = "step_completed"
	EventStepRetry       = "step_retry"
	EventStepUnknown     = "step_unknown"
	EventStepFailed      = "step_failed"
	EventToolGranted     = "tool_granted"
	EventToolResult      = "tool_result"
	EventCancelRequested = "cancel_requested"
	EventCleared         = "cleared"
	EventTerminal        = "terminal"
)
