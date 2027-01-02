package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"nofx/mcp"
)

// StepKind identifies the model call or tool step being bounded.
type StepKind string

const (
	StepNormal    StepKind = "normal"
	StepStream    StepKind = "stream"
	StepNonStream StepKind = "non_stream"
	StepRepair    StepKind = "repair"
	StepTool      StepKind = "tool"
)

// StepState is the durable lifecycle of one step.
type StepState string

const (
	StepDispatching StepState = "dispatching"
	StepRetrying    StepState = "retrying"
	StepCompleted   StepState = "completed"
	StepFailed      StepState = "failed"
	StepUnknown     StepState = "unknown"
)

// Step is one bounded model or tool step.
type Step struct {
	TaskID        string
	Attempt       int
	StepNo        int
	Kind          StepKind
	State         StepState
	RequestDigest string
	Attempts      int
	MarkerAt      time.Time
	Result        *mcp.LLMResponse
	ErrorText     string
	NotAccepted   bool
	UpdatedAt     time.Time
	// UsageTokens is the exact budget charge committed with the first
	// completed step. Replays and duplicate updates do not charge it again.
	UsageTokens int
}

// StepStart tells the runner how to treat an existing step row.
type StepStart int

const (
	StepStartNew StepStart = iota
	StepStartReplay
	StepStartRetry
	StepStartUnknown
)

// StepRequest is one model call or tool step.
type StepRequest struct {
	TaskID  string
	Attempt int
	StepNo  int
	Kind    StepKind
	Request *mcp.Request
	OnChunk func(string)
	// OnEvent receives raw protocol deltas for a stream step. When set, the
	// caller must implement EventModelCaller.
	OnEvent mcp.StreamObserver
	// skipModelBudget is set only by the assistant budget wrap-up step to run
	// one tool-free final summary after round/token budget is spent. It also
	// disables paid retries so wrap-up performs at most one upstream call.
	skipModelBudget bool
}

// StepResult is the proven outcome of a step.
type StepResult struct {
	Step     Step
	Response *mcp.LLMResponse
	Replay   bool
}

// ModelCaller is the minimum surface the bounded loop needs. The concrete
// mcp.Client satisfies it; fakes implement it directly.
type ModelCaller interface {
	CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error)
}

// StreamModelCaller is the optional streaming surface with full usage detail.
type StreamModelCaller interface {
	CallWithRequestStreamFull(ctx context.Context, req *mcp.Request, onChunk func(string)) (*mcp.LLMResponse, error)
}

// EventModelCaller is the optional streaming surface that also yields raw
// protocol deltas. Stream events are built from these deltas, never from the
// cumulative callback.
type EventModelCaller interface {
	CallWithRequestStreamEvents(ctx context.Context, req *mcp.Request, onChunk func(string), onEvent mcp.StreamObserver) (*mcp.LLMResponse, error)
}

var (
	ErrAcceptanceUnknown   = errors.New("harness: upstream acceptance unknown")
	ErrActionNotExecutable = errors.New("harness: action not executable")
	ErrStepConflict        = errors.New("harness: step request conflict")
)

// CallError carries whether the upstream may have accepted a paid request.
// Accepted=false is proof the request never reached the upstream; Unknown=true
// is the conservative default and forbids an automatic paid retry.
type CallError struct {
	Err      error
	Accepted bool
	Unknown  bool
}

func (e *CallError) Error() string {
	if e.Err == nil {
		return "harness: call failed"
	}
	return e.Err.Error()
}

func (e *CallError) Unwrap() error { return e.Err }

// ClassifyCallError maps a transport error to the acceptance knowledge the
// retry decision needs.
func ClassifyCallError(err error) *CallError {
	if err == nil {
		return nil
	}
	var callErr *CallError
	if errors.As(err, &callErr) {
		return callErr
	}
	var upstreamErr *mcp.UpstreamError
	if errors.As(err, &upstreamErr) {
		return &CallError{Err: err, Accepted: false, Unknown: false}
	}
	if errors.Is(err, mcp.ErrRequestNotSent) {
		return &CallError{Err: err, Accepted: false, Unknown: false}
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return &CallError{Err: err, Accepted: false}
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "connection refused"),
		strings.Contains(lower, "no such host"),
		strings.Contains(lower, "dial tcp"):
		return &CallError{Err: err, Accepted: false}
	default:
		return &CallError{Err: err, Unknown: true}
	}
}

func isUpstreamModelRejection(err error) bool {
	var upstreamErr *mcp.UpstreamError
	return errors.As(err, &upstreamErr)
}

func safeModelErrorCode(err error) (string, bool) {
	var upstreamErr *mcp.UpstreamError
	if errors.As(err, &upstreamErr) {
		return upstreamErr.Code, true
	}
	var transportErr *mcp.TransportError
	if errors.As(err, &transportErr) {
		return transportErr.Code, true
	}
	return "", false
}

func hashRequest(req *mcp.Request) string {
	if req == nil {
		return ""
	}
	data, err := json.Marshal(req)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func stepErrorf(format string, args ...any) error {
	return fmt.Errorf("harness: "+format, args...)
}
