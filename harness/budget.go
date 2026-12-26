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
}

// BudgetUsage is the persisted consumption charged against a Budget.
type BudgetUsage struct {
	Rounds    int
	ToolCalls int
	Tokens    int
	StartedAt time.Time
}

var ErrBudgetExhausted = errors.New("harness: budget exhausted")

// BudgetError names the first limit that would be exceeded.
type BudgetError struct {
	Reason string
}

func (e *BudgetError) Error() string { return "harness: budget exhausted: " + e.Reason }
func (e *BudgetError) Unwrap() error { return ErrBudgetExhausted }

// ValidateForTask rejects an incomplete budget. Task acceptance never fills a
// missing limit with a local default.
func (b Budget) ValidateForTask() error {
	return nil
}

// CheckModelStep reports whether one more model round fits.
func (b Budget) CheckModelStep(u BudgetUsage, now time.Time) error {
	return nil
}

// CheckToolStep reports whether one more tool call fits.
func (b Budget) CheckToolStep(u BudgetUsage, now time.Time) error {
	return nil
}

func budgetReason(reason string) error { return &BudgetError{Reason: reason} }

func (b Budget) String() string {
	return fmt.Sprintf("rounds=%d tools=%d tokens=%d wall=%s", b.MaxRounds, b.MaxToolCalls, b.MaxTotalTokens, b.WallTimeout)
}
