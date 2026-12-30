package trader

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"nofx/harness"
	"nofx/mcp"
	"nofx/store"
)

// CredentialFromModel resolves provider defaults (base URL and model name) and
// preserves reasoning effort for any stored AI model row.
func CredentialFromModel(model *store.AIModel, apiKeyOverride string) (harness.Credential, error) {
	if model == nil {
		return harness.Credential{}, errors.New("model is nil")
	}
	provider := strings.ToLower(strings.TrimSpace(model.Provider))
	apiKey := strings.TrimSpace(apiKeyOverride)
	if apiKey == "" {
		apiKey = strings.TrimSpace(string(model.APIKey))
	}
	customURL := strings.TrimSpace(model.CustomAPIURL)
	customModel := strings.TrimSpace(model.CustomModelName)
	opts := model.ClientOptions()
	client := mcp.NewAIClientByProvider(provider, opts...)
	if client == nil {
		client = mcp.NewClient(opts...)
	}
	client.SetAPIKey(apiKey, customURL, customModel)
	base, err := baseClientOf(client)
	if err != nil {
		return harness.Credential{}, err
	}
	resolvedProvider := provider
	if resolvedProvider == "" {
		resolvedProvider = base.Provider
	}
	return harness.Credential{
		Provider:        resolvedProvider,
		Model:           base.Model,
		BaseURL:         base.BaseURL,
		APIKey:          base.APIKey,
		Protocol:        mcp.APIProtocol(model.APIProtocol),
		ReasoningEffort: mcp.NormalizeReasoningEffort(model.ReasoningEffort),
		ExpiresAt:       time.Now().Add(10 * time.Minute),
	}, nil
}

func baseClientOf(client mcp.AIClient) (*mcp.Client, error) {
	if embedder, ok := client.(mcp.ClientEmbedder); ok {
		if base := embedder.BaseClient(); base != nil {
			return base, nil
		}
	}
	if base, ok := client.(*mcp.Client); ok && base != nil {
		return base, nil
	}
	return nil, errors.New("model client has no base client")
}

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
		return CredentialFromModel(model, "")
	}
	base, err := baseClientOf(client)
	if err != nil {
		return harness.Credential{}, err
	}
	return harness.Credential{
		Provider: base.Provider, Model: base.Model, BaseURL: base.BaseURL, APIKey: base.APIKey,
		Protocol: base.Cfg.Protocol, ReasoningEffort: mcp.NormalizeReasoningEffort(base.Cfg.ReasoningEffort),
		ExpiresAt: time.Now().Add(10 * time.Minute),
	}, nil
}
