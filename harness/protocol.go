package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ProtocolVersion is the only internal protocol version this build speaks.
const ProtocolVersion = "1"

// ServiceRole identifies which service holds the certificate.
type ServiceRole string

const (
	ServiceBackend ServiceRole = "backend"
	ServiceHarness ServiceRole = "harness"
)

// TaskRole is the bounded role a task executes as.
type TaskRole string

const (
	RoleTrader    TaskRole = "trader"
	RoleGrid      TaskRole = "grid"
	RoleAssistant TaskRole = "assistant"
)

// Direction is the allowed way an envelope may travel.
type Direction string

const (
	BackendToHarness Direction = "backend_to_harness"
	HarnessToBackend Direction = "harness_to_backend"
)

// MessageType is the internal protocol message discriminator.
type MessageType string

const (
	MsgTaskAccept      MessageType = "task_accept"
	MsgTaskAccepted    MessageType = "task_accepted"
	MsgTaskStatus      MessageType = "task_status"
	MsgCancel          MessageType = "cancel"
	MsgProgress        MessageType = "progress"
	MsgToolExecute     MessageType = "tool_execute"
	MsgToolResult      MessageType = "tool_result"
	MsgCredentialIssue MessageType = "credential_issue"
	MsgCredential      MessageType = "credential"
	MsgEventReturn     MessageType = "event_return"
	MsgEventAck        MessageType = "event_ack"
	MsgError           MessageType = "error"
)

var (
	ErrProtocolVersion   = errors.New("harness: protocol version mismatch")
	ErrProtocolDirection = errors.New("harness: protocol direction mismatch")
	ErrProtocolRole      = errors.New("harness: protocol role rejected")
	ErrUnauthenticated   = errors.New("harness: unauthenticated")
	ErrSpoofedIdentity   = errors.New("harness: spoofed identity")
)

// ProtocolError is the structured rejection returned at the protocol boundary.
type ProtocolError struct {
	Code        string
	Message     string
	Supported   string
	Got         string
	Recoverable bool
	Err         error
}

func (e *ProtocolError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return "harness: protocol error"
}

func (e *ProtocolError) Unwrap() error { return e.Err }

// Identity is the mTLS peer identity extracted from a verified certificate.
type Identity struct {
	Service ServiceRole
	Subject string
	Serial  string
}

// Envelope is the fixed versioned frame for every internal protocol message.
type Envelope struct {
	Version   string          `json:"version"`
	Type      MessageType     `json:"type"`
	TaskID    string          `json:"task_id,omitempty"`
	Attempt   int             `json:"attempt,omitempty"`
	From      ServiceRole     `json:"from"`
	To        ServiceRole     `json:"to"`
	Role      TaskRole        `json:"role,omitempty"`
	RequestID string          `json:"request_id,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Timestamp time.Time       `json:"timestamp"`
}

// Validate checks the frame against the expected direction. It is deliberately
// strict: a version mismatch is a recoverable rejection, never a best-effort
// parse of a newer frame.
func (e Envelope) Validate(dir Direction) error {
	if e.Version != ProtocolVersion {
		return &ProtocolError{
			Code:        "VERSION_MISMATCH",
			Message:     fmt.Sprintf("harness: protocol version %q is not supported (supported %q)", e.Version, ProtocolVersion),
			Supported:   ProtocolVersion,
			Got:         e.Version,
			Recoverable: true,
			Err:         ErrProtocolVersion,
		}
	}
	if !knownMessageType(e.Type) {
		return protocolErrorf("UNKNOWN_MESSAGE_TYPE", "harness: unknown message type %q", e.Type)
	}
	if e.From == "" || e.To == "" {
		return protocolErrorf("MISSING_PARTICIPANT", "harness: envelope from/to are required")
	}
	switch dir {
	case BackendToHarness:
		if e.From != ServiceBackend || e.To != ServiceHarness {
			return &ProtocolError{
				Code:        "DIRECTION_MISMATCH",
				Message:     fmt.Sprintf("harness: expected backend->harness, got %s->%s", e.From, e.To),
				Recoverable: true,
				Err:         ErrProtocolDirection,
			}
		}
	case HarnessToBackend:
		if e.From != ServiceHarness || e.To != ServiceBackend {
			return &ProtocolError{
				Code:        "DIRECTION_MISMATCH",
				Message:     fmt.Sprintf("harness: expected harness->backend, got %s->%s", e.From, e.To),
				Recoverable: true,
				Err:         ErrProtocolDirection,
			}
		}
	default:
		return protocolErrorf("UNKNOWN_DIRECTION", "harness: unknown direction %q", dir)
	}
	if e.Timestamp.IsZero() {
		return protocolErrorf("MISSING_TIMESTAMP", "harness: envelope timestamp is required")
	}
	if taskScoped(e.Type) {
		if e.TaskID == "" {
			return protocolErrorf("MISSING_TASK_ID", "harness: task_id is required for %s", e.Type)
		}
		if e.Attempt <= 0 {
			return protocolErrorf("INVALID_ATTEMPT", "harness: attempt must be positive for %s", e.Type)
		}
		if !validTaskRole(e.Role) {
			return &ProtocolError{
				Code:        "INVALID_ROLE",
				Message:     fmt.Sprintf("harness: role %q is not a valid task role", e.Role),
				Recoverable: true,
				Err:         ErrProtocolRole,
			}
		}
	}
	return nil
}

// ValidatePeer additionally binds the frame's claimed sender to the verified
// mTLS peer, so a valid certificate cannot impersonate another service in the
// payload.
func (e Envelope) ValidatePeer(dir Direction, peer Identity) error {
	if err := e.Validate(dir); err != nil {
		return err
	}
	if peer.Service == "" {
		return &ProtocolError{Code: "UNAUTHENTICATED", Message: ErrUnauthenticated.Error(), Recoverable: true, Err: ErrUnauthenticated}
	}
	if peer.Service != e.From {
		return &ProtocolError{Code: "SPOOFED_IDENTITY", Message: ErrSpoofedIdentity.Error(), Recoverable: true, Err: ErrSpoofedIdentity}
	}
	return nil
}

func knownMessageType(t MessageType) bool {
	switch t {
	case MsgTaskAccept, MsgTaskAccepted, MsgTaskStatus, MsgCancel, MsgProgress,
		MsgToolExecute, MsgToolResult, MsgCredentialIssue, MsgCredential,
		MsgEventReturn, MsgEventAck, MsgError:
		return true
	default:
		return false
	}
}

func taskScoped(t MessageType) bool {
	switch t {
	case MsgTaskAccept, MsgTaskAccepted, MsgTaskStatus, MsgCancel, MsgProgress,
		MsgToolExecute, MsgToolResult, MsgCredentialIssue, MsgCredential,
		MsgEventReturn, MsgEventAck:
		return true
	default:
		return false
	}
}

func validTaskRole(r TaskRole) bool {
	switch r {
	case RoleTrader, RoleGrid, RoleAssistant:
		return true
	default:
		return false
	}
}

func digestBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func protocolErrorf(code, format string, args ...any) *ProtocolError {
	return &ProtocolError{Code: code, Message: fmt.Sprintf(format, args...), Recoverable: true}
}
