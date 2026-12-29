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

func TestExecuteExternalManualTradeReturnsErrorOnPreSendRejection(t *testing.T) {
	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-rej", "acct-rej", 1000)
	adapter.price = 100
	accountKey, err := env.agent.verifyManualAccountIdentity(context.Background(), mustLoadExchange(t, env, "user-a", "ex-rej"), adapter)
	require.NoError(t, err)

	req := ExternalManualTradeRequest{
		ExchangeID: "ex-rej", AccountKey: accountKey, Action: "open_long", Symbol: "BTCUSDT",
		NotionalUSD: 5000, Leverage: 2, StopLoss: 90, TakeProfit: 120,
		EquityAtProposal: 1000, AvailableBalance: 1000, ReferencePrice: 100, EstimatedNotional: 5000,
	}
	payload, err := env.agent.ExecuteExternalManualTrade(context.Background(), "user-a", "prop_ext_rej", "confirm", req)
	require.Error(t, err, "pre-send not_sent rejection must return a non-nil error")
	assert.Contains(t, err.Error(), "exceeds hard safety cap")
	assert.Equal(t, store.IntentStageNotSent, payload["stage"])
	assert.Zero(t, adapter.openCalls)

	// Re-invoking the same rejected proposal stays an error with zero outbound orders.
	payload2, err2 := env.agent.ExecuteExternalManualTrade(context.Background(), "user-a", "prop_ext_rej", "confirm", req)
	require.Error(t, err2)
	assert.Equal(t, store.IntentStageNotSent, payload2["stage"])
	assert.Zero(t, adapter.openCalls)
}

func TestExecuteExternalManualTradeNonSubmittedStagesAndIdempotency(t *testing.T) {
	env := newUHTA24TestEnv(t)
	adapter := env.createExchange(t, "user-a", "ex-stages", "acct-stages", 1000)
	adapter.price = 100
	accountKey, err := env.agent.verifyManualAccountIdentity(context.Background(), mustLoadExchange(t, env, "user-a", "ex-stages"), adapter)
	require.NoError(t, err)

	seedIntent := func(propID, stage, lastErr string) {
		t.Helper()
		intent := manualExecutionIntent(&store.ActionProposal{ID: propID, UserID: "user-a"}, manualTradeSpec{
			Version: manualTradeSpecVersion, ExchangeID: "ex-stages", AccountKey: accountKey,
			Action: "open_long", Symbol: "BTCUSDT", PositionSide: "long", EstimatedNotional: 100,
		})
		_, _, err := env.store.ExecutionIntent().Prepare(intent)
		require.NoError(t, err)
		require.NoError(t, env.store.GormDB().Model(&store.ExecutionIntent{}).
			Where("id = ?", intent.ID).
			Updates(map[string]any{"stage": stage, "last_error": lastErr}).Error)
	}
	req := ExternalManualTradeRequest{
		ExchangeID: "ex-stages", AccountKey: accountKey, Action: "open_long", Symbol: "BTCUSDT",
		NotionalUSD: 100, Leverage: 2, StopLoss: 90, TakeProfit: 120,
		EquityAtProposal: 1000, AvailableBalance: 1000, ReferencePrice: 100, EstimatedNotional: 100,
	}

	for _, tc := range []struct {
		propID    string
		stage     string
		wantStage string
		wantErr   bool
	}{
		{"prop_st_not_sent", store.IntentStageNotSent, store.IntentStageNotSent, true},
		{"prop_st_failed", store.IntentStageFailed, store.IntentStageFailed, true},
		{"prop_st_cancelled", store.IntentStageCancelled, store.IntentStageCancelled, true},
		{"prop_st_sent", store.IntentStageSent, store.IntentStageSent, false},
		{"prop_st_unknown", store.IntentStageUnknown, "pending_verification", false},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			seedIntent(tc.propID, tc.stage, "reason-"+tc.stage)
			payload, err := env.agent.ExecuteExternalManualTrade(context.Background(), "user-a", tc.propID, "confirm", req)
			assert.Equal(t, tc.wantStage, payload["stage"])
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "reason-"+tc.stage)
			} else {
				require.NoError(t, err)
			}
			assert.Zero(t, adapter.openCalls)
		})
	}
}

func mustLoadExchange(t *testing.T, env *uhta24TestEnv, userID, exID string) *store.Exchange {
	t.Helper()
	ex, err := env.store.Exchange().GetByID(userID, exID)
	require.NoError(t, err)
	return ex
}
