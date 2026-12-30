package harness

import (
	"context"
	"encoding/json"
	"time"
)

// TaskRunner drives accepted tasks of one role inside the Harness process.
// It owns the model connection for the life of the task, so an API replacement
// cannot interrupt an in-flight upstream request.
type TaskRunner struct {
	service  *Service
	store    *Store
	role     TaskRole
	interval time.Duration
	decode   func(json.RawMessage) (TaskRunConfig, error)
}

// NewTraderTaskRunner builds the normal-trading runner. The interval is the
// poll cadence for tasks that were accepted while the runner was down.
func NewTraderTaskRunner(svc *Service, store *Store, interval time.Duration) *TaskRunner {
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	return &TaskRunner{
		service: svc, store: store, role: RoleTrader, interval: interval,
		decode: func(raw json.RawMessage) (TaskRunConfig, error) {
			input, err := DecodeTraderTaskInput(raw)
			if err != nil {
				return TaskRunConfig{}, err
			}
			return TaskRunConfig{Messages: input.Messages, Tools: input.Tools, ToolChoice: input.ToolChoice}, nil
		},
	}
}

// RunOnce runs every currently runnable task once. It is safe to call from a
// ticker or from a test.
func (r *TaskRunner) RunOnce(ctx context.Context) error {
	if r == nil || r.service == nil || r.store == nil {
		return nil
	}
	_, _ = r.store.SweepEventRetention(ctx)
	tasks, err := r.store.ListRunnableTasks(ctx, r.role, 50)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		cfg, err := r.decode(task.Input)
		if err != nil {
			_, _ = r.service.CommitTerminalReason(context.WithoutCancel(ctx), task.ID, task.Attempt, TaskFailed, "invalid_task_input")
			continue
		}
		if err := r.service.RunTask(ctx, task.ID, task.Attempt, cfg); err != nil {
			// RunTask records its own terminal state. A store-level error
			// leaves the task accepted so the next pass can retry it.
			continue
		}
	}
	return nil
}

// Start polls until the context ends. The first pass runs immediately so a
// task accepted just before a restart is picked up without waiting a tick.
func (r *TaskRunner) Start(ctx context.Context) {
	if r == nil {
		return
	}
	go func() {
		_ = r.RunOnce(ctx)
		ticker := time.NewTicker(r.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = r.RunOnce(ctx)
			}
		}
	}()
}
