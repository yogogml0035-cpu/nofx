package trader

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
	"nofx/trader/types"
)

// AC-15: the normal close is one durable execution intent. The adapter is
// called once and the intent row proves the action went through the boundary.
func TestNormalCloseGoesThroughTheIntentBoundary(t *testing.T) {
	stub := &ownershipStub{positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 2)}}
	at := newOwnershipTrader(stub)
	at.markSelfOpened("DOGE_USDT", "long")
	grantOpenExecution(t, at)

	decision := &kernel.Decision{Symbol: "DOGEUSDT", Action: "close_long"}
	actionRecord := &store.DecisionAction{Action: "close_long", Symbol: "DOGEUSDT"}
	require.NoError(t, at.executeDecisionWithRecord(decision, actionRecord))

	assert.Equal(t, []string{"DOGEUSDT"}, stub.closeLongs)
	intents, err := at.store.ExecutionIntent().ListByAccount(at.AccountKey())
	require.NoError(t, err)
	require.Len(t, intents, 1)
	assert.Equal(t, "close_long", intents[0].Action)
	assert.Equal(t, store.IntentStageSent, intents[0].Stage)
	assert.Equal(t, "1", intents[0].ExchangeOrderID)
}

// AC-15: a revoked account grant is refused at the send edge with zero
// outbound calls and an audit row.
func TestNormalCloseRefusesAStaleEpoch(t *testing.T) {
	stub := &ownershipStub{positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 2)}}
	at := newOwnershipTrader(stub)
	at.markSelfOpened("DOGE_USDT", "long")
	grantOpenExecution(t, at)
	grant, err := at.store.AccountExecution().Get(at.AccountKey())
	require.NoError(t, err)
	require.NoError(t, at.store.AccountExecution().Revoke(at.AccountKey(), at.id, grant.Epoch, "test revoke"))

	decision := &kernel.Decision{Symbol: "DOGEUSDT", Action: "close_long"}
	actionRecord := &store.DecisionAction{Action: "close_long", Symbol: "DOGEUSDT"}
	err = at.executeDecisionWithRecord(decision, actionRecord)
	require.Error(t, err)
	assert.ErrorIs(t, err, store.ErrIntentStaleAuthority)
	assert.Empty(t, stub.closeLongs, "a revoked grant must not reach the exchange")
}

// AC-15: without a durable store no account authority can be proven, so a
// normal close fails closed instead of calling the exchange directly.
func TestNormalCloseWithoutStoreFailsClosed(t *testing.T) {
	stub := &ownershipStub{positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 2)}}
	at := newOwnershipTrader(stub)
	at.id = "trader-no-store"
	at.markSelfOpened("DOGE_USDT", "long")

	err := at.executeDecisionWithRecord(
		&kernel.Decision{Symbol: "DOGEUSDT", Action: "close_long"},
		&store.DecisionAction{Action: "close_long", Symbol: "DOGEUSDT"},
	)
	require.ErrorIs(t, err, store.ErrExecutionStale)
	assert.Empty(t, stub.closeLongs)
}

// AC-15: an update_stop_loss suggestion is sent only after the execution
// coordinator re-checks the current account epoch.
func TestProtectionUpdateRefusesRevokedGrantBeforeAdapter(t *testing.T) {
	stub := &protectionStub{
		positions:    longPosition(),
		updateResult: types.ProtectionUpdateResult{OrderID: "700001", Status: "applied"},
	}
	at := newProtectionAutoTrader(t, stub)
	grantOpenExecution(t, at)
	grant, err := at.store.AccountExecution().Get(at.AccountKey())
	require.NoError(t, err)
	require.NoError(t, at.store.AccountExecution().Revoke(at.AccountKey(), at.id, grant.Epoch, "test revoke"))

	err = at.executeDecisionWithRecord(
		&kernel.Decision{Symbol: "DOGE_USDT", Action: "update_stop_loss", StopLoss: 0.052},
		&store.DecisionAction{Action: "update_stop_loss", Symbol: "DOGE_USDT"},
	)
	require.Error(t, err)
	assert.Empty(t, stub.updateRequests, "a revoked epoch must not reach the protection adapter")
}

// AC-15: a protection replacement keeps the intent's terminal stage and
// effective order id from the adapter's proven result.
func TestProtectionUpdateIntentFollowsAdapterResult(t *testing.T) {
	cases := []struct {
		name       string
		status     string
		wantStage  string
		wantOrder  string
		wantReason bool
	}{
		{name: "applied", status: "applied", wantStage: store.IntentStageConfirmed, wantOrder: "700001"},
		{name: "unchanged", status: "unchanged", wantStage: store.IntentStageConfirmed, wantOrder: "700001"},
		{name: "empty rejected", status: "", wantStage: store.IntentStageFailed, wantReason: true},
		{name: "explicit rejected", status: "rejected", wantStage: store.IntentStageFailed, wantReason: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			updateResult := types.ProtectionUpdateResult{Status: tc.status}
			if tc.wantOrder != "" {
				updateResult.OrderID = tc.wantOrder
				updateResult.EffectiveOrderID = tc.wantOrder
			}
			stub := &protectionStub{
				positions:    longPosition(),
				updateResult: updateResult,
			}
			at := newProtectionAutoTrader(t, stub)

			err := at.executeDecisionWithRecord(
				&kernel.Decision{Symbol: "DOGE_USDT", Action: "update_stop_loss", StopLoss: 0.052},
				&store.DecisionAction{Action: "update_stop_loss", Symbol: "DOGE_USDT"},
			)
			require.NoError(t, err)

			intents, err := at.store.ExecutionIntent().ListByAccount(at.AccountKey())
			require.NoError(t, err)
			require.Len(t, intents, 1)
			assert.Equal(t, tc.wantStage, intents[0].Stage)
			assert.Equal(t, tc.wantOrder, intents[0].ExchangeOrderID)
			if tc.wantReason {
				assert.Contains(t, intents[0].LastError, "protection update returned")
			}
		})
	}
}

type trailingOwnershipStub struct {
	ownershipStub
	setCalls    []types.TrailingStopRequest
	cancelCalls []string
}

func (s *trailingOwnershipStub) SetTrailingStop(req types.TrailingStopRequest) (types.TrailingStopResult, error) {
	s.setCalls = append(s.setCalls, req)
	return types.TrailingStopResult{OrderID: "trail-1", ActivationPrice: req.ActivationPrice, PriceType: req.PriceType}, nil
}

func (s *trailingOwnershipStub) CancelTrailingStop(symbol, side string) ([]string, error) {
	s.cancelCalls = append(s.cancelCalls, symbol+"/"+side)
	return []string{"trail-1"}, nil
}

func (s *trailingOwnershipStub) ListTrailingStops(string) ([]types.TrailingStopView, error) {
	return nil, nil
}

// AC-15: trailing-stop suggestions from the normal cycle also cross the
// durable execution intent boundary, once each.
func TestTrailingStopActionsUseExecutionIntents(t *testing.T) {
	stub := &trailingOwnershipStub{ownershipStub: ownershipStub{
		positions: []map[string]interface{}{ownPosition("DOGE_USDT", "long", 2)},
	}}
	at := newOwnershipTrader(&stub.ownershipStub)
	at.trader = stub
	at.id = "trader-trailing"
	at.markSelfOpened("DOGE_USDT", "long")
	grantOpenExecution(t, at)

	err := at.executeDecisionWithRecord(
		&kernel.Decision{
			Symbol: "DOGEUSDT", Action: "set_trailing_stop",
			TrailingOffsetPct: 1, TrailingActivationPrice: 0.06, TrailingPriceType: "mark",
		},
		&store.DecisionAction{Action: "set_trailing_stop", Symbol: "DOGEUSDT"},
	)
	require.NoError(t, err)
	require.Len(t, stub.setCalls, 1)

	err = at.executeDecisionWithRecord(
		&kernel.Decision{Symbol: "DOGEUSDT", Action: "cancel_trailing_stop"},
		&store.DecisionAction{Action: "cancel_trailing_stop", Symbol: "DOGEUSDT"},
	)
	require.NoError(t, err)
	require.Len(t, stub.cancelCalls, 1)

	intents, err := at.store.ExecutionIntent().ListByAccount(at.AccountKey())
	require.NoError(t, err)
	require.Len(t, intents, 2)
	actions := []string{intents[0].Action, intents[1].Action}
	assert.ElementsMatch(t, []string{"set_trailing_stop", "cancel_trailing_stop"}, actions)
	for _, intent := range intents {
		assert.Equal(t, store.IntentStageSent, intent.Stage)
		assert.Equal(t, "trail-1", intent.ExchangeOrderID)
		assert.Positive(t, intent.CreatedAt)
	}
}
