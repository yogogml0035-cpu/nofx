package harness

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// ToolRequest is the only shape the Harness sends to the backend for a tool
// call: task, attempt, call ID, tool name and structured params. Identity is
// never carried on this wire; the backend re-authorizes the stored identity.
type ToolRequest struct {
	TaskID  string          `json:"task_id"`
	Attempt int             `json:"attempt"`
	CallID  string          `json:"call_id"`
	Name    string          `json:"name"`
	Params  json.RawMessage `json:"params"`
}

// ToolResult is the proven outcome of a backend tool execution.
type ToolResult struct {
	CallID  string          `json:"call_id"`
	OK      bool            `json:"ok"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// ToolCallState is the durable state of one tool grant.
type ToolCallState string

const (
	ToolCallDispatching ToolCallState = "dispatching"
	ToolCallCompleted   ToolCallState = "completed"
	ToolCallUnknown     ToolCallState = "unknown"
)

// ToolCall is one idempotent tool grant.
type ToolCall struct {
	TaskID    string
	Attempt   int
	CallID    string
	Name      string
	Args      string
	State     ToolCallState
	Result    *ToolResult
	Error     string
	GrantedAt time.Time
	UpdatedAt time.Time
}

var (
	ErrToolCallNotFound = errors.New("harness: tool call not found")
	ErrToolCallConflict = errors.New("harness: tool call conflict")
)

// BackendClient is the Harness-to-backend protocol client.
type BackendClient interface {
	ExecuteTool(ctx context.Context, role TaskRole, req ToolRequest) (ToolResult, error)
	IssueCredential(ctx context.Context, role TaskRole, req CredentialRequest) (Credential, error)
	ReturnEvent(ctx context.Context, role TaskRole, event Event) error
}
