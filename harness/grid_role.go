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

// RoleGridBudget is the backend-approved grid-suggestion budget. It deliberately
// shares the normal-trading envelope so collection, tools and API waits cannot
// widen a grid round beyond the same bounded task contract.
func RoleGridBudget() Budget {
	return Budget{MaxRounds: 4, MaxToolCalls: 8, MaxTotalTokens: 96000, WallTimeout: 180 * time.Second}
}

// GridBudgetPolicy validates the grid role cap while delegating every other
// role to the configured base policy.
type GridBudgetPolicy struct {
	Base BudgetPolicy
}

func (p GridBudgetPolicy) ValidateBudget(role TaskRole, b Budget) error {
	if p.Base != nil {
		if err := p.Base.ValidateBudget(role, b); err != nil {
			return err
		}
	}
	if role != RoleGrid {
		return nil
	}
	want := RoleGridBudget()
	if b.MaxRounds <= 0 || b.MaxRounds > want.MaxRounds ||
		b.MaxToolCalls <= 0 || b.MaxToolCalls > want.MaxToolCalls ||
		b.MaxTotalTokens <= 0 || b.MaxTotalTokens > want.MaxTotalTokens ||
		b.WallTimeout <= 0 || b.WallTimeout > want.WallTimeout ||
		b.OutputBudget < 0 || b.OutputBudget > b.MaxTotalTokens {
		return fmt.Errorf("%w: grid budget %s want rounds<=%d tools<=%d tokens<=%d wall<=%s",
			ErrBudgetMismatch, b, want.MaxRounds, want.MaxToolCalls, want.MaxTotalTokens, want.WallTimeout)
	}
	return nil
}

// GridTaskInput is the durable prompt-agnostic envelope for one grid cycle.
// Evidence is the frozen ticket-11 market-reference evidence needed to audit
// and resume the same task without re-collecting it.
type GridTaskInput struct {
	Messages            []mcp.Message   `json:"messages"`
	Tools               []mcp.Tool      `json:"tools,omitempty"`
	ToolChoice          string          `json:"tool_choice"`
	TraderID            string          `json:"trader_id"`
	CycleKey            string          `json:"cycle_key"`
	RunID               int64           `json:"run_id"`
	CycleNumber         int             `json:"cycle_number"`
	ModelRevision       string          `json:"model_revision,omitempty"`
	PromptInputTokens   int             `json:"prompt_input_tokens"`
	PromptOutputBudget  int             `json:"prompt_output_budget"`
	PromptContextWindow int             `json:"prompt_context_window"`
	ObjectDigest        string          `json:"object_digest"`
	Evidence            json.RawMessage `json:"evidence,omitempty"`
}

// DecodeGridTaskInput parses the task envelope and rejects incomplete requests.
func DecodeGridTaskInput(raw json.RawMessage) (GridTaskInput, error) {
	var input GridTaskInput
	if len(raw) == 0 {
		return input, errors.New("harness: grid task input is required")
	}
	if err := json.Unmarshal(raw, &input); err != nil {
		return input, fmt.Errorf("harness: grid task input: %w", err)
	}
	if len(input.Messages) == 0 {
		return input, errors.New("harness: grid task input has no messages")
	}
	if input.TraderID == "" || input.CycleKey == "" {
		return input, errors.New("harness: grid task input needs trader_id and cycle_key")
	}
	if input.ObjectDigest == "" {
		return input, errors.New("harness: grid task input needs object_digest")
	}
	if len(input.Evidence) > 0 && !json.Valid(input.Evidence) {
		return input, errors.New("harness: grid task evidence must be valid JSON")
	}
	return input, nil
}

// GridTaskID is the stable schedule identity of one grid cycle.
func GridTaskID(traderID string, runID int64, cycle int) string {
	return fmt.Sprintf("grid:%s:run:%d:cycle:%d", traderID, runID, cycle)
}

// GridTaskDigest binds the exact prompt, tools, object snapshot and evidence.
func GridTaskDigest(input GridTaskInput) (string, error) {
	data, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// NewGridTaskRunner builds the RoleGrid runner using the same durable task
// loop as normal trading.
func NewGridTaskRunner(svc *Service, store *Store, interval time.Duration) *TaskRunner {
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	return &TaskRunner{
		service: svc, store: store, role: RoleGrid, interval: interval,
		decode: func(raw json.RawMessage) (TaskRunConfig, error) {
			input, err := DecodeGridTaskInput(raw)
			if err != nil {
				return TaskRunConfig{}, err
			}
			return TaskRunConfig{Messages: input.Messages, Tools: input.Tools, ToolChoice: input.ToolChoice}, nil
		},
	}
}
