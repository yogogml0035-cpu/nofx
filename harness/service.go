package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ServiceConfig wires the durable Harness core.
type ServiceConfig struct {
	Store *Store
	Clock func() time.Time
}

// Service is the Harness kernel: acceptance, progress, cancel and terminal
// commit. It never opens the business database.
type Service struct {
	store *Store
	now   func() time.Time
}

// NewService builds a Service from its explicit dependencies.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("harness: store is required")
	}
	now := cfg.Clock
	if now == nil {
		now = time.Now
	}
	return &Service{store: cfg.Store, now: now}, nil
}

// Accept idempotently accepts a task. The same task ID and digest returns the
// original acceptance; a different digest is a conflict.
func (s *Service) Accept(ctx context.Context, req AcceptRequest) (Acceptance, error) {
	if req.ProtocolVersion != ProtocolVersion {
		err := &ProtocolError{
			Code:        "VERSION_MISMATCH",
			Message:     fmt.Sprintf("harness: protocol version %q is not supported (supported %q)", req.ProtocolVersion, ProtocolVersion),
			Supported:   ProtocolVersion,
			Got:         req.ProtocolVersion,
			Recoverable: true,
			Err:         ErrProtocolVersion,
		}
		_ = s.store.RecordProtocolReject(ctx, ProtocolReject{
			Version: req.ProtocolVersion, Supported: ProtocolVersion, TaskID: req.TaskID,
			FromRole: ServiceBackend, MessageType: MsgTaskAccept, Reason: err.Message,
			PayloadDigest: req.Digest, Recoverable: true, CreatedAt: s.now().UTC(),
		})
		return Acceptance{}, err
	}
	if req.TaskID == "" {
		return Acceptance{}, errors.New("harness: task_id is required")
	}
	if req.Attempt <= 0 {
		return Acceptance{}, errors.New("harness: attempt must be positive")
	}
	if req.Digest == "" {
		return Acceptance{}, errors.New("harness: digest is required")
	}
	if !validTaskRole(req.Role) {
		return Acceptance{}, fmt.Errorf("harness: invalid task role %q", req.Role)
	}
	if len(req.Input) == 0 {
		return Acceptance{}, errors.New("harness: input is required")
	}
	if err := req.Budget.ValidateForTask(); err != nil {
		return Acceptance{}, err
	}
	now := s.now().UTC()
	if !req.Deadline.After(now) {
		return Acceptance{}, errors.New("harness: deadline must be in the future")
	}
	task, duplicate, err := s.store.AcceptTask(ctx, Task{
		ID: req.TaskID, Attempt: req.Attempt, Digest: req.Digest, Role: req.Role,
		Input: req.Input, Budget: req.Budget, Deadline: req.Deadline,
		Status: TaskAccepted, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		return Acceptance{}, err
	}
	if !duplicate {
		payload, _ := json.Marshal(map[string]any{
			"task_id": task.ID,
			"attempt": task.Attempt,
			"status":  string(task.Status),
		})
		if _, err := s.store.AppendEvent(ctx, Event{
			TaskID: task.ID, Attempt: task.Attempt, Type: EventTaskAccepted,
			Payload: payload, CreatedAt: now,
		}); err != nil {
			return Acceptance{}, err
		}
	}
	return Acceptance{Task: task, Duplicate: duplicate}, nil
}

// Status returns the acceptance and progress state by task ID. It is the first
// call after a lost response, before any retry.
func (s *Service) Status(ctx context.Context, taskID string) (Task, error) {
	if taskID == "" {
		return Task{}, errors.New("harness: task_id is required")
	}
	return s.store.GetTask(ctx, taskID)
}

// AppendEvent records a durable event for later return.
func (s *Service) AppendEvent(ctx context.Context, event Event) (Event, error) {
	return s.store.AppendEvent(ctx, event)
}

// PendingEvents returns undelivered events after a checkpoint. It is read-only:
// replaying never re-executes a tool or a paid model call.
func (s *Service) PendingEvents(ctx context.Context, taskID string, attempt int, afterSeq int64) ([]Event, error) {
	return s.store.PendingEvents(ctx, taskID, attempt, afterSeq)
}

// AckEvents marks a checkpoint delivered.
func (s *Service) AckEvents(ctx context.Context, taskID string, attempt int, seqs []int64) (int64, error) {
	return s.store.AckEvents(ctx, taskID, attempt, seqs)
}
