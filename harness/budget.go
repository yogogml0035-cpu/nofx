package harness

import (
	"errors"
	"fmt"
	"time"
)

// Budget is the effective budget supplied by the backend. The Harness uses it
// verbatim and never widens a zero field with a process default.
type Budget struct {
	MaxRounds      int
	MaxToolCalls   int
	MaxTotalTokens int
	WallTimeout    time.Duration
	// OutputBudget is the per-request output cap the backend approved. It is
	// zero when the caller uses MaxTotalTokens as the output cap. A model whose
	// own ceiling is lower than the total budget is a legitimate smaller cap,
	// not a mismatch.
	OutputBudget int
}

// BudgetUsage is the persisted consumption charged against a Budget.
type BudgetUsage struct {
	Rounds    int
	ToolCalls int
	Tokens    int
	StartedAt time.Time
}

var ErrBudgetExhausted = errors.New("harness: budget exhausted")
var ErrBudgetMismatch = errors.New("harness: budget mismatch")

// BudgetError names the first limit that would be exceeded.
type BudgetError struct {
	Reason string
}

func (e *BudgetError) Error() string { return "harness: budget exhausted: " + e.Reason }
func (e *BudgetError) Unwrap() error { return ErrBudgetExhausted }

// ValidateForTask rejects an incomplete budget. Task acceptance never fills a
// missing limit with a local default.
func (b Budget) ValidateForTask() error {
	if b.MaxRounds <= 0 {
		return fmt.Errorf("harness: budget max_rounds must be positive")
	}
	if b.MaxToolCalls <= 0 {
		return fmt.Errorf("harness: budget max_tool_calls must be positive")
	}
	if b.MaxTotalTokens <= 0 {
		return fmt.Errorf("harness: budget max_total_tokens must be positive")
	}
	if b.WallTimeout <= 0 {
		return fmt.Errorf("harness: budget wall_timeout must be positive")
	}
	return nil
}

// CheckModelStep reports whether one more model round fits.
func (b Budget) CheckModelStep(u BudgetUsage, now time.Time) error {
	if b.MaxRounds > 0 && u.Rounds+1 > b.MaxRounds {
		return budgetReason("max_rounds")
	}
	if b.MaxTotalTokens > 0 && u.Tokens >= b.MaxTotalTokens {
		return budgetReason("max_total_tokens")
	}
	if b.WallTimeout > 0 && !u.StartedAt.IsZero() && now.Sub(u.StartedAt) > b.WallTimeout {
		return budgetReason("wall_timeout")
	}
	return nil
}

// CheckToolStep reports whether one more tool call fits.
func (b Budget) CheckToolStep(u BudgetUsage, now time.Time) error {
	if b.MaxToolCalls > 0 && u.ToolCalls+1 > b.MaxToolCalls {
		return budgetReason("max_tool_calls")
	}
	if b.MaxTotalTokens > 0 && u.Tokens >= b.MaxTotalTokens {
		return budgetReason("max_total_tokens")
	}
	if b.WallTimeout > 0 && !u.StartedAt.IsZero() && now.Sub(u.StartedAt) > b.WallTimeout {
		return budgetReason("wall_timeout")
	}
	return nil
}

func budgetReason(reason string) error { return &BudgetError{Reason: reason} }

// BudgetPolicy is the local guard the backend's effective budget must pass.
// The Harness still uses the accepted value verbatim; the policy only rejects
// a value that does not match the deployment's expectation.
type BudgetPolicy interface {
	ValidateBudget(role TaskRole, b Budget) error
}

// ExactBudgetPolicy pins the expected budget per role.
type ExactBudgetPolicy struct {
	ByRole map[TaskRole]Budget
}

// ValidateBudget rejects a role budget that differs from the pinned value.
func (p ExactBudgetPolicy) ValidateBudget(role TaskRole, b Budget) error {
	want, ok := p.ByRole[role]
	if !ok {
		return nil
	}
	if b != want {
		return fmt.Errorf("%w: role %s got %s want %s", ErrBudgetMismatch, role, b, want)
	}
	return nil
}

func (b Budget) String() string {
	return fmt.Sprintf("rounds=%d tools=%d tokens=%d wall=%s", b.MaxRounds, b.MaxToolCalls, b.MaxTotalTokens, b.WallTimeout)
}
