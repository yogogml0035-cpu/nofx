package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"nofx/harness"
	"nofx/mcp"
	"nofx/store"
	"nofx/trader"
)

const assistantProposalSourceSeqBase int64 = 1 << 50

// BuildAssistantAcceptRequest renders the full RoleAssistant prompt, toolset,
// and output budget for Harness execution without losing task identity.
func (a *Agent) BuildAssistantAcceptRequest(task store.AgentTask) (harness.AcceptRequest, error) {
	budget := harness.RoleAssistantBudget()
	if a == nil {
		return harness.AcceptRequest{
			ProtocolVersion: harness.ProtocolVersion,
			TaskID:          task.ID,
			Attempt:         1,
			Digest:          task.RequestDigest,
			Role:            harness.RoleAssistant,
			Input:           json.RawMessage(task.InputJSON),
			Budget:          budget,
			Deadline:        task.DeadlineAt,
		}, nil
	}
	var in agentTaskInput
	if err := json.Unmarshal([]byte(task.InputJSON), &in); err != nil {
		return harness.AcceptRequest{}, fmt.Errorf("decode assistant task input: %w", err)
	}
	lang := strings.TrimSpace(in.Lang)
	if lang != "zh" && lang != "en" {
		lang = "zh"
	}
	numericUserID := SessionUserIDFromKey(task.UserID)
	messages := []mcp.Message{mcp.NewSystemMessage(a.buildSystemPromptForStoreUser(lang, task.UserID))}
	if wc := in.WorkspaceContext; wc != nil {
		if wcPrompt := formatWorkspaceContextForPrompt(lang, wc); wcPrompt != "" {
			messages = append(messages, mcp.NewSystemMessage(wcPrompt))
		}
	}
	if prefs := a.buildPersistentPreferencesContext(numericUserID); prefs != "" {
		messages = append(messages, mcp.NewSystemMessage(prefs))
	}
	if taskCtx := buildTaskStateContext(a.getTaskState(numericUserID)); taskCtx != "" {
		messages = append(messages, mcp.NewSystemMessage(taskCtx))
	}
	messages = append(messages, a.recentHistoryMessages(numericUserID, in.Message)...)
	messages = append(messages, mcp.NewUserMessage(in.Message))

	effort := task.ReasoningEffort
	if effort == "" {
		effort = in.ReasoningEffort
	}
	modelMaxOutput := 0
	if a.store != nil && task.ModelID != "" {
		if model, err := a.store.AIModel().GetOwned(task.UserID, task.ModelID); err == nil && model != nil {
			modelMaxOutput = model.Capability().MaxOutputTokens
			if model.ReasoningEffort != "" {
				effort = model.ReasoningEffort
			}
		}
	}
	outputBudget := mcp.EffectiveOutputTokenBudget(effort, modelMaxOutput)
	if outputBudget > budget.MaxTotalTokens {
		outputBudget = budget.MaxTotalTokens
	}
	budget.OutputBudget = outputBudget

	envelope := harness.AssistantTaskInput{
		Messages:        messages,
		Tools:           agentTools(),
		ToolChoice:      "auto",
		Lang:            lang,
		ModelID:         task.ModelID,
		ModelRevision:   task.ModelRevision,
		ReasoningEffort: effort,
		Channel:         task.Channel,
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		return harness.AcceptRequest{}, err
	}
	return harness.AcceptRequest{
		ProtocolVersion: harness.ProtocolVersion,
		TaskID:          task.ID,
		Attempt:         1,
		Digest:          task.RequestDigest,
		Role:            harness.RoleAssistant,
		Input:           raw,
		Budget:          budget,
		Deadline:        task.DeadlineAt,
	}, nil
}

// ExecuteHarnessAssistantTool re-authorizes a stored Web NOFXi task and runs
// one tool call, forwarding any drafted ActionProposal into agent_task_events.
func (a *Agent) ExecuteHarnessAssistantTool(ctx context.Context, req harness.ToolRequest) (harness.ToolResult, error) {
	if a == nil || a.store == nil {
		return harness.ToolResult{}, harness.ErrNotImplemented
	}
	tasks := a.store.AgentTask()
	task, err := tasks.GetTask(ctx, req.TaskID)
	if err != nil {
		if errors.Is(err, store.ErrAgentTaskNotFound) {
			return harness.ToolResult{}, harness.ErrTaskNotFound
		}
		return harness.ToolResult{}, err
	}
	if task.Channel != store.AgentTaskChannelWeb {
		return harness.ToolResult{}, harness.ErrActionNotExecutable
	}
	if task.Cleared || task.CancelRequested || task.TerminalCommittedAt != nil {
		return harness.ToolResult{}, harness.ErrActionNotExecutable
	}
	generation, err := tasks.CurrentGeneration(ctx, task.UserID, task.Channel)
	if err != nil {
		return harness.ToolResult{}, err
	}
	if generation != task.SessionGeneration {
		return harness.ToolResult{}, harness.ErrActionNotExecutable
	}

	var in agentTaskInput
	_ = json.Unmarshal([]byte(task.InputJSON), &in)
	lang := strings.TrimSpace(in.Lang)
	if lang != "zh" && lang != "en" {
		lang = "zh"
	}
	var focus *WorkspaceContext
	if strings.TrimSpace(task.WorkspaceFocusJSON) != "" && task.WorkspaceFocusJSON != "null" {
		var rawFocus WorkspaceContext
		if err := json.Unmarshal([]byte(task.WorkspaceFocusJSON), &rawFocus); err == nil {
			focus = sanitizeWorkspaceContextLogged(a.store, task.UserID, &rawFocus, a.log())
		}
	}
	callCtx := WithStoreUserID(ctx, task.UserID)
	callCtx = WithSessionPolicy(callCtx, SessionPolicy{
		Authenticated:           true,
		IsAdmin:                 task.UserID == "admin",
		CanExecuteTrade:         true,
		CanViewSensitiveSecrets: false,
	})
	callCtx = WithProposalChannel(callCtx, task.Channel)
	if focus != nil {
		callCtx = WithWorkspaceContext(callCtx, focus)
	}
	callCtx = withProposalEventEmitter(callCtx, func(event, data string) {
		if event != StreamEventActionProposal || !json.Valid([]byte(data)) {
			return
		}
		if _, _, err := tasks.AppendTaskEvent(callCtx, store.AppendAgentTaskEvent{
			TaskID:    task.ID,
			Attempt:   1,
			SourceSeq: proposalSourceSeq(data),
			Type:      event,
			Payload:   data,
		}); err != nil {
			a.log().Warn("append harness action_proposal event failed", "task_id", task.ID, "error", err)
		}
	})

	call := mcp.ToolCall{
		ID:       req.CallID,
		Type:     "function",
		Function: mcp.ToolCallFunction{Name: req.Name, Arguments: string(req.Params)},
	}
	payload := capAgentToolResult(a.handleToolCall(callCtx, task.UserID, SessionUserIDFromKey(task.UserID), lang, call), agenticMaxToolBytes)
	if !json.Valid([]byte(payload)) {
		encoded, err := json.Marshal(map[string]string{"result": payload})
		if err != nil {
			return harness.ToolResult{}, err
		}
		payload = string(encoded)
	}
	return harness.ToolResult{CallID: req.CallID, OK: true, Payload: json.RawMessage(payload)}, nil
}

// IssueHarnessAssistantCredential re-authorizes a stored Web NOFXi task and
// issues its bound model credential with provider defaults and reasoning effort.
func (a *Agent) IssueHarnessAssistantCredential(ctx context.Context, req harness.CredentialRequest) (harness.Credential, error) {
	if a == nil || a.store == nil {
		return harness.Credential{}, harness.ErrNotImplemented
	}
	tasks := a.store.AgentTask()
	task, err := tasks.GetTask(ctx, req.TaskID)
	if err != nil {
		if errors.Is(err, store.ErrAgentTaskNotFound) {
			return harness.Credential{}, harness.ErrTaskNotFound
		}
		return harness.Credential{}, err
	}
	if task.Channel != store.AgentTaskChannelWeb || task.Cleared || task.CancelRequested || task.TerminalCommittedAt != nil {
		return harness.Credential{}, harness.ErrActionNotExecutable
	}
	generation, err := tasks.CurrentGeneration(ctx, task.UserID, task.Channel)
	if err != nil {
		return harness.Credential{}, err
	}
	if generation != task.SessionGeneration {
		return harness.Credential{}, harness.ErrActionNotExecutable
	}
	model, err := a.store.AIModel().GetOwned(task.UserID, task.ModelID)
	if err != nil || model == nil || !model.Usable() {
		return harness.Credential{}, fmt.Errorf("model authorization revoked: model %s is unavailable", task.ModelID)
	}
	if task.ModelRevision != "" && trader.ModelRevisionOf(model) != task.ModelRevision {
		return harness.Credential{}, fmt.Errorf("model authorization changed: task revision %s no longer matches %s", task.ModelRevision, trader.ModelRevisionOf(model))
	}
	apiKey := strings.TrimSpace(string(model.APIKey))
	if apiKey == "" {
		apiKey = providerEnvAPIKey(strings.ToLower(strings.TrimSpace(model.Provider)))
	}
	return trader.CredentialFromModel(model, apiKey)
}

func proposalSourceSeq(payload string) int64 {
	var meta struct {
		ProposalID string `json:"proposal_id"`
	}
	_ = json.Unmarshal([]byte(payload), &meta)
	h := fnv.New64a()
	if meta.ProposalID != "" {
		_, _ = h.Write([]byte(meta.ProposalID))
	} else {
		_, _ = h.Write([]byte(payload))
		_, _ = fmt.Fprintf(h, "%d", time.Now().UnixNano())
	}
	const mask = (int64(1) << 50) - 1
	return assistantProposalSourceSeqBase + (int64(h.Sum64()) & mask)
}
