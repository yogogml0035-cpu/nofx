package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"nofx/mcp"
)

// RoleAssistantBudget is the backend-approved interactive assistant budget
// shared by Web NOFXi and Telegram.
func RoleAssistantBudget() Budget {
	return Budget{MaxRounds: 12, MaxToolCalls: 12, MaxTotalTokens: 96000, WallTimeout: 10 * time.Minute}
}

// AssistantBudgetPolicy validates the assistant role cap while delegating every
// other role to the configured base policy.
type AssistantBudgetPolicy struct {
	Base BudgetPolicy
}

func (p AssistantBudgetPolicy) ValidateBudget(role TaskRole, b Budget) error {
	if p.Base != nil {
		if err := p.Base.ValidateBudget(role, b); err != nil {
			return err
		}
	}
	if role != RoleAssistant {
		return nil
	}
	want := RoleAssistantBudget()
	if b.MaxRounds <= 0 || b.MaxRounds > want.MaxRounds ||
		b.MaxToolCalls <= 0 || b.MaxToolCalls > want.MaxToolCalls ||
		b.MaxTotalTokens <= 0 || b.MaxTotalTokens > want.MaxTotalTokens ||
		b.WallTimeout <= 0 || b.WallTimeout > want.WallTimeout ||
		b.OutputBudget < 0 || b.OutputBudget > b.MaxTotalTokens {
		return fmt.Errorf("%w: assistant budget %s want rounds<=%d tools<=%d tokens<=%d wall<=%s",
			ErrBudgetMismatch, b, want.MaxRounds, want.MaxToolCalls, want.MaxTotalTokens, want.WallTimeout)
	}
	return nil
}

// AssistantTaskInput is the prompt-agnostic envelope for one interactive
// assistant turn (Web NOFXi or Telegram).
type AssistantTaskInput struct {
	Messages        []mcp.Message `json:"messages"`
	Tools           []mcp.Tool    `json:"tools,omitempty"`
	ToolChoice      string        `json:"tool_choice,omitempty"`
	Lang            string        `json:"lang,omitempty"`
	ModelID         string        `json:"model_id,omitempty"`
	ModelRevision   string        `json:"model_revision,omitempty"`
	ReasoningEffort string        `json:"reasoning_effort,omitempty"`
	Channel         string        `json:"channel,omitempty"`
}

// DecodeAssistantTaskInput parses an assistant task envelope and rejects empty
// or malformed payloads.
func DecodeAssistantTaskInput(raw json.RawMessage) (AssistantTaskInput, error) {
	var input AssistantTaskInput
	if len(raw) == 0 {
		return input, errors.New("harness: assistant task input is required")
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return input, fmt.Errorf("harness: assistant task input: %w", err)
	}
	if len(input.Messages) == 0 {
		return input, errors.New("harness: assistant task input has no messages")
	}
	return input, nil
}

// NewAssistantTaskRunner builds the RoleAssistant runner using the same durable
// task loop as normal and grid trading.
func NewAssistantTaskRunner(svc *Service, store *Store, interval time.Duration) *TaskRunner {
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	return &TaskRunner{
		service: svc, store: store, role: RoleAssistant, interval: interval,
		decode: func(raw json.RawMessage) (TaskRunConfig, error) {
			input, err := DecodeAssistantTaskInput(raw)
			if err != nil {
				return TaskRunConfig{}, err
			}
			choice := input.ToolChoice
			if choice == "" && len(input.Tools) > 0 {
				choice = "auto"
			}
			return TaskRunConfig{
				Messages: input.Messages, Tools: input.Tools, ToolChoice: choice, Lang: input.Lang,
				// Telegram keeps its maxIterations=10 total model-call hard cap.
				DisableBudgetWrapUp: input.Channel == "telegram",
			}, nil
		},
	}
}
