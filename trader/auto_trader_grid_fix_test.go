package trader

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestGridSettingsAuthorizationRejectsSentIntentWithoutVisibleOrder(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)

	intent, _, err := st.ExecutionIntent().Prepare(&store.ExecutionIntent{
		AccountKey: "acct-grid", ActionID: "prior-sent-intent", Cause: store.IntentCauseAutoDecision,
		UserID: "user-grid", TraderID: "other-grid", RunID: 9, Epoch: 0,
		StrategyVersion: 1, Symbol: "DOGEUSDT", Side: "long", Action: "open_long",
		AuthorizationMode: store.IntentAuthAutonomous, RequestedQuantity: 1,
		RiskBounded: true, RiskReserved: 100, ExpectedPosition: "DOGEUSDT/long",
	})
	require.NoError(t, err)
	require.NoError(t, st.ExecutionIntent().MarkSent(intent.ID, "777"))

	err = at.applyMarginSettings("DOGEUSDT", 10)
	require.Error(t, err, "a sent intent on the affected contract must block settings before its order is visible")
	assert.Contains(t, err.Error(), "in-flight intent")
	assert.Zero(t, stub.marginCalls, "blocked settings authorization must issue zero margin writes")
}
