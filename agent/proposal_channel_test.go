package agent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestActionProposalRejectsCrossChannelConfirmAndCancel(t *testing.T) {
	env := newProposalTestEnv(t)

	// Web proposal confirmed/cancelled from telegram must be rejected with no mutation.
	webCard := oneProposal(t, env, "manage_strategy",
		`{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
	require.Equal(t, store.AgentTaskChannelWeb, webCard.Channel)

	tgCtx := WithProposalChannel(context.Background(), "telegram")
	_, err := env.agent.ConfirmProposal(tgCtx, "user-a", webCard.ProposalID, ProposalOptionApplyShared, "", "zh")
	require.ErrorIs(t, err, ErrProposalNotFound, "telegram must not confirm a web proposal")

	_, err = env.agent.CancelProposal(tgCtx, "user-a", webCard.ProposalID, "zh")
	require.ErrorIs(t, err, ErrProposalNotFound, "telegram must not cancel a web proposal")

	// Web proposal stays pending and untouched; strategy version stays 1.
	row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", webCard.ProposalID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusPending, row.Status)
	strat, err := env.store.Strategy().Get("user-a", "strat-a1")
	require.NoError(t, err)
	assert.Equal(t, int64(1), strat.Version)

	// Telegram proposal confirmed/cancelled from web must be rejected with no mutation.
	tgCard, err := env.agent.ensureProposals().Create(tgCtx, "user-a", proposalMeta{
		SessionGeneration: generationPtr(0),
		Channel:           "telegram",
		ObjectType:        "strategy",
		ObjectID:          "strat-a1",
		ObjectVersion:     1,
		Risk:              "medium",
		ToolName:          "manage_strategy",
		ArgsJSON:          `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":8}}}`,
		Lang:              "zh",
	}, ActionProposal{
		ActionKind: ProposalActionStrategyUpdate,
		Title:      "Telegram proposal",
		Options:    defaultConfirmCancelOptions("zh", "primary"),
	})
	require.NoError(t, err)
	require.Equal(t, "telegram", tgCard.Channel)

	webCtx := WithProposalChannel(context.Background(), store.AgentTaskChannelWeb)
	_, err = env.agent.ConfirmProposal(webCtx, "user-a", tgCard.ProposalID, ProposalOptionConfirm, "", "zh")
	require.ErrorIs(t, err, ErrProposalNotFound, "web must not confirm a telegram proposal")

	_, err = env.agent.CancelProposal(webCtx, "user-a", tgCard.ProposalID, "zh")
	require.ErrorIs(t, err, ErrProposalNotFound, "web must not cancel a telegram proposal")

	// Default context (web) must also reject telegram proposal.
	_, err = env.agent.ConfirmProposal(context.Background(), "user-a", tgCard.ProposalID, ProposalOptionConfirm, "", "zh")
	require.ErrorIs(t, err, ErrProposalNotFound, "default web channel must not confirm a telegram proposal")

	tgRow, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", tgCard.ProposalID)
	require.NoError(t, err)
	assert.Equal(t, store.ProposalStatusPending, tgRow.Status)
}
