package agent

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// AC-06: clear advances the session generation and voids pending proposal
// authorizations along with the task content.
func TestTaskServiceClearVoidsPendingProposals(t *testing.T) {
	env := newProposalTestEnv(t)
	a := env.agent
	userID := SessionUserIDFromKey("user-a")
	a.ensureProposals().Create("user-a", userID, "zh", "manage_strategy", "{}", "strat-a1", ActionProposal{
		ActionKind: ProposalActionStrategyUpdate, Title: "Pending", Summary: "Pending",
	})
	_, pending := a.ensureProposals().LatestPendingForUser("user-a", userID)
	require.True(t, pending)

	svc := NewTaskService(a, slog.Default())
	result, err := svc.Clear(context.Background(), "user-a", 0)
	require.NoError(t, err)
	assert.Equal(t, int64(1), result.Generation)
	_, pending = a.ensureProposals().LatestPendingForUser("user-a", userID)
	assert.False(t, pending, "clear must void pending proposal authorizations")
}
