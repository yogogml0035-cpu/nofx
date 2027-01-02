package agent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

// AC-05: losing the trade permission after the card was drawn is 409 stale,
// supersedes the row and never reaches the executor.
func TestProposalPermissionLossIsStaleSupersededAndDoesNotExecute(t *testing.T) {
	env := newProposalTestEnv(t)
	fake := &fakeTradeExecutor{}
	env.agent.SetTradeProposalExecutor(fake)
	p, err := env.agent.ensureProposals().Create(context.Background(), "user-a", proposalMeta{
		SessionGeneration: generationPtr(0),
		ObjectType:        "trade", Risk: "high", ToolName: "execute_trade",
		ArgsJSON: `{"action":"open_long","symbol":"BTCUSDT","quantity":0.01}`,
	}, ActionProposal{
		ActionKind: ProposalActionTradeExecute, TargetName: "BTCUSDT",
		Options: defaultConfirmCancelOptions("zh", "primary"),
	})
	require.NoError(t, err)

	_, err = env.agent.ConfirmProposal(
		WithSessionPolicy(context.Background(), SessionPolicy{Authenticated: true}),
		"user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.ErrorIs(t, err, ErrProposalStale)
	row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", p.ProposalID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusSuperseded, row.Status)
	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Equal(t, 0, fake.calls, "a stale card must not reach the executor")
}
