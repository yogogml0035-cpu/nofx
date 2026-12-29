package agent

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestExecuteExternalManualTradeWiringAndGuards(t *testing.T) {
	var nilAgent *Agent
	_, err := nilAgent.ExecuteExternalManualTrade(context.Background(), "user-a", "prop_1", "confirm", ExternalManualTradeRequest{})
	require.Error(t, err)

	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-bridge", "acct-bridge", 1000)
	adapter.price = 100
	accountKey, err := env.agent.verifyManualAccountIdentity(context.Background(), mustLoadExchange(t, env, "user-a", "ex-bridge"), adapter)
	require.NoError(t, err)

	// Rejects missing account key instead of trading an unverified account.
	_, err = env.agent.ExecuteExternalManualTrade(context.Background(), "user-a", "prop_empty", "confirm", ExternalManualTradeRequest{
		ExchangeID: "ex-bridge", Action: "open_long", Symbol: "BTCUSDT", NotionalUSD: 100, StopLoss: 90, TakeProfit: 120,
	})
	require.Error(t, err)
	assert.Zero(t, adapter.openCalls)

	// Rejects mismatched account key.
	_, err = env.agent.ExecuteExternalManualTrade(context.Background(), "user-a", "prop_mismatch", "confirm", ExternalManualTradeRequest{
		ExchangeID: "ex-bridge", AccountKey: "wrong-key", Action: "open_long", Symbol: "BTCUSDT",
		NotionalUSD: 100, StopLoss: 90, TakeProfit: 120,
	})
	require.Error(t, err)
	assert.Zero(t, adapter.openCalls)

	// Rejects when AllowTradeExecution is disabled.
	env.agent.config.AllowTradeExecution = false
	_, err = env.agent.ExecuteExternalManualTrade(context.Background(), "user-a", "prop_disabled", "confirm", ExternalManualTradeRequest{
		ExchangeID: "ex-bridge", AccountKey: accountKey, Action: "open_long", Symbol: "BTCUSDT",
		NotionalUSD: 100, StopLoss: 90, TakeProfit: 120,
	})
	require.Error(t, err)
	assert.Zero(t, adapter.openCalls)

	// Routes a valid confirmed request through the real ExecutionIntent + DispatchTradeProposal path.
	env.agent.config.AllowTradeExecution = true
	payload, err := env.agent.ExecuteExternalManualTrade(context.Background(), "user-a", "prop_ext_ok", "confirm", ExternalManualTradeRequest{
		ExchangeID: "ex-bridge", AccountKey: accountKey, Action: "open_long", Symbol: "BTCUSDT",
		NotionalUSD: 100, Leverage: 2, StopLoss: 90, TakeProfit: 120,
		EquityAtProposal: 1000, AvailableBalance: 1000, ReferencePrice: 100, EstimatedNotional: 100,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, adapter.openCalls)
	assert.Equal(t, "sent", payload["stage"])
	assert.Equal(t, "op_ext_ok", payload["operation_id"])
}

func mustLoadExchange(t *testing.T, env *uhta24TestEnv, userID, exID string) *store.Exchange {
	t.Helper()
	ex, err := env.store.Exchange().GetByID(userID, exID)
	require.NoError(t, err)
	return ex
}
