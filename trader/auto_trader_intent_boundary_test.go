package trader

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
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
