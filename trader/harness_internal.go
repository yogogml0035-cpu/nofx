package trader

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"nofx/harness"
	"nofx/mcp"
)

// HarnessTaskIdentity is the backend-side identity of a normal-trading task.
// The mTLS handler re-authorizes it before every tool call and credential
// issue, so a Harness process can never act as another trader or user.
type HarnessTaskIdentity struct {
	TaskID          string
	Attempt         int
	Digest          string
	Role            harness.TaskRole
	UserID          string
	Channel         string
	Budget          harness.Budget
	Deadline        time.Time
	Status          harness.TaskStatus
	CancelRequested bool
	Cleared         bool
}

// GetHarnessTask resolves a normal-trading task from the in-memory binding
// the trader registered before submitting it. A missing binding is a task the
// backend cannot prove, so the caller must refuse it.
func GetHarnessTask(taskID string) (HarnessTaskIdentity, error) {
	binding := lookupHarnessBinding(taskID)
	if binding == nil {
		return HarnessTaskIdentity{}, harness.ErrTaskNotFound
	}
	at := binding.trader
	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	return HarnessTaskIdentity{
		TaskID: taskID, Attempt: 1, Role: harness.RoleTrader,
		UserID: at.userID, Channel: "trader",
		Budget: binding.config.Budget, Deadline: binding.deadline,
		Status: harness.TaskRunning, CancelRequested: !running,
	}, nil
}

// ExecuteHarnessTool runs one read-only tool through the frozen request that
// produced the task. The Harness never receives the business context.
func ExecuteHarnessTool(ctx context.Context, req harness.ToolRequest) (harness.ToolResult, error) {
	binding := lookupHarnessBinding(req.TaskID)
	if binding == nil {
		return harness.ToolResult{}, harness.ErrTaskNotFound
	}
	call := mcp.ToolCall{
		ID: req.CallID, Type: "function",
		Function: mcp.ToolCallFunction{Name: req.Name, Arguments: string(req.Params)},
	}
	payload, trace := binding.config.ExecuteTool(ctx, 1, call)
	if trace.Error != "" {
		return harness.ToolResult{CallID: req.CallID, OK: false, Error: trace.Error}, nil
	}
	if !json.Valid([]byte(payload)) {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return harness.ToolResult{}, err
		}
		payload = string(encoded)
	}
	return harness.ToolResult{CallID: req.CallID, OK: true, Payload: json.RawMessage(payload)}, nil
}

// IssueHarnessCredential returns the trader's current model credential for one
// task. It is re-read on every issue so a model reload or a key rotation takes
// effect on the next task, never from a stale cache.
func IssueHarnessCredential(_ context.Context, req harness.CredentialRequest) (harness.Credential, error) {
	binding := lookupHarnessBinding(req.TaskID)
	if binding == nil {
		return harness.Credential{}, harness.ErrTaskNotFound
	}
	client, model, err := revalidateModelCredential(binding.trader, binding.modelRevision)
	if err != nil {
		return harness.Credential{}, err
	}
	if model != nil {
		return harness.Credential{
			Provider: model.Provider, Model: model.CustomModelName, BaseURL: model.CustomAPIURL,
			APIKey: string(model.APIKey), Protocol: mcp.APIProtocol(model.APIProtocol),
			ExpiresAt: time.Now().Add(10 * time.Minute),
		}, nil
	}
	embedder, ok := client.(mcp.ClientEmbedder)
	if !ok {
		return harness.Credential{}, errors.New("trader model client has no base client")
	}
	base := embedder.BaseClient()
	if base == nil {
		return harness.Credential{}, errors.New("trader model client is nil")
	}
	return harness.Credential{
		Provider: base.Provider, Model: base.Model, BaseURL: base.BaseURL, APIKey: base.APIKey,
		Protocol: base.Cfg.Protocol, ExpiresAt: time.Now().Add(10 * time.Minute),
	}, nil
}
