package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"nofx/mcp"
)

// RoleTraderBudget is the backend-approved normal-trading budget: 4 model
// rounds, 8 tool calls, 96000 tokens and 180 seconds. Market collection, tool
// time and backend waits all run inside the task's wall clock; the Harness
// never widens a field and a restart reuses the persisted usage.
func RoleTraderBudget() Budget {
	return Budget{MaxRounds: 4, MaxToolCalls: 8, MaxTotalTokens: 96000, WallTimeout: 180 * time.Second}
}

// TraderBudgetPolicy pins the role limits owned by the Harness while allowing
// the backend to send a smaller model output cap for this task.
type TraderBudgetPolicy struct{}

func (TraderBudgetPolicy) ValidateBudget(role TaskRole, b Budget) error {
	if role != RoleTrader {
		return nil
	}
	want := RoleTraderBudget()
	if b.MaxRounds <= 0 || b.MaxRounds > want.MaxRounds ||
		b.MaxToolCalls <= 0 || b.MaxToolCalls > want.MaxToolCalls ||
		b.MaxTotalTokens <= 0 || b.MaxTotalTokens > want.MaxTotalTokens ||
		b.WallTimeout <= 0 || b.WallTimeout > want.WallTimeout ||
		b.OutputBudget < 0 || b.OutputBudget > b.MaxTotalTokens {
		return fmt.Errorf("%w: trader budget %s want rounds<=%d tools<=%d tokens<=%d wall<=%s",
			ErrBudgetMismatch, b, want.MaxRounds, want.MaxToolCalls, want.MaxTotalTokens, want.WallTimeout)
	}
	return nil
}

// TraderTaskInput is the prompt-agnostic input of one normal-trading cycle.
// The backend renders the prompts and tool definitions; the Harness only runs
// the bounded model loop and calls the backend back for each tool.
type TraderTaskInput struct {
	Messages            []mcp.Message `json:"messages"`
	Tools               []mcp.Tool    `json:"tools"`
	ToolChoice          string        `json:"tool_choice"`
	TraderID            string        `json:"trader_id"`
	CycleKey            string        `json:"cycle_key"`
	RunID               int64         `json:"run_id"`
	CycleNumber         int           `json:"cycle_number"`
	ModelRevision       string        `json:"model_revision,omitempty"`
	PromptInputTokens   int           `json:"prompt_input_tokens"`
	PromptOutputBudget  int           `json:"prompt_output_budget"`
	PromptContextWindow int           `json:"prompt_context_window"`
}

// DecodeTraderTaskInput parses the task input and rejects a non-object or an
// empty model request.
func DecodeTraderTaskInput(raw json.RawMessage) (TraderTaskInput, error) {
	var input TraderTaskInput
	if len(raw) == 0 {
		return input, errors.New("harness: trader task input is required")
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return input, fmt.Errorf("harness: trader task input: %w", err)
	}
	if len(input.Messages) == 0 {
		return input, errors.New("harness: trader task input has no messages")
	}
	if input.TraderID == "" || input.CycleKey == "" {
		return input, errors.New("harness: trader task input needs trader_id and cycle_key")
	}
	return input, nil
}

// TraderTaskID is the stable schedule identity of one normal-trading cycle.
// The same (trader, run batch, cycle) always maps to the same task ID, so a
// duplicate submission is deduplicated by Accept instead of paying twice.
func TraderTaskID(traderID string, runID int64, cycle int) string {
	return fmt.Sprintf("trader:%s:run:%d:cycle:%d", traderID, runID, cycle)
}

// TraderTaskDigest binds the task to its exact model request. A retry with a
// different prompt or tool set is a conflict, never a silent second paid call.
func TraderTaskDigest(input TraderTaskInput) (string, error) {
	data, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// TraderRepairTaskID is a deterministic continuation of one cycle. It is not
// a second scheduled cycle; it shares the main task's cycle key and deadline.
func TraderRepairTaskID(cycleTaskID string, repair int) string {
	return fmt.Sprintf("%s:repair:%d", cycleTaskID, repair)
}
