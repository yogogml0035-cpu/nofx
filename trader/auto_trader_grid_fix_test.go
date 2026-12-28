package trader

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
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

type cachedGridExecutionStub struct {
	*gridExecutionStub

	cacheMu         sync.Mutex
	cachedPositions []map[string]interface{}
	clearCalls      int
}

func (s *cachedGridExecutionStub) GetPositions() ([]map[string]interface{}, error) {
	s.cacheMu.Lock()
	if len(s.cachedPositions) > 0 {
		cached := cloneGridPositionMaps(s.cachedPositions)
		s.cacheMu.Unlock()
		return cached, nil
	}
	s.cacheMu.Unlock()

	positions, err := s.gridExecutionStub.GetPositions()
	if err != nil || len(positions) == 0 {
		return positions, err
	}
	s.cacheMu.Lock()
	s.cachedPositions = cloneGridPositionMaps(positions)
	s.cacheMu.Unlock()
	return positions, nil
}

func (s *cachedGridExecutionStub) ClearPositionsCache() {
	s.cacheMu.Lock()
	s.cachedPositions = nil
	s.clearCalls++
	s.cacheMu.Unlock()
}

func cloneGridPositionMaps(source []map[string]interface{}) []map[string]interface{} {
	result := make([]map[string]interface{}, 0, len(source))
	for _, item := range source {
		copied := make(map[string]interface{}, len(item))
		for key, value := range item {
			copied[key] = value
		}
		result = append(result, copied)
	}
	return result
}

func TestGridSecondFillProtectionCheckUsesFreshNetPosition(t *testing.T) {
	base := newGridExecutionStub(t)
	base.autoPartialFilled = 4
	stub := &cachedGridExecutionStub{gridExecutionStub: base}
	at, st := newGridExecutionTestTrader(t, stub)
	at.gridState.Levels = append(at.gridState.Levels, kernel.GridLevelInfo{
		Index: 1, Price: 90, Side: "buy", State: "empty", AllocatedUSD: 100,
	})

	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	}))
	base.autoPartialFilled = 0
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 1,
	}))
	require.Len(t, base.orders, 2)

	base.mu.Lock()
	second := base.orders[1]
	second.Status = "PARTIALLY_FILLED"
	second.Filled = 4
	second.Remaining = second.Quantity - second.Filled
	second.Fee = -0.04
	second.Fills = []map[string]interface{}{{
		"tradeId": "second-fill", "price": second.Price, "quantity": 4.0,
		"rawQuantity": "4", "rawPrice": "90", "fee": -0.04, "rawFee": "-0.04",
		"feeSign": -1, "execTimeNs": time.Now().UnixNano(), "role": "maker",
	}}
	base.positionQuantity = 8
	base.positionEntry = 95
	base.positionSide = "long"
	base.mu.Unlock()

	action, err := st.Grid().FindGridExecutionActionByOrder("acct-grid", "grid-1", second.OrderID)
	require.NoError(t, err)
	require.NotNil(t, action)
	require.NoError(t, at.reconcileGridAction(action.ActionID))

	checks, err := st.Grid().ListGridProtectionChecks(action.ActionID)
	require.NoError(t, err)
	require.NotEmpty(t, checks)
	assert.InDelta(t, 8, checks[len(checks)-1].NetQuantity, 1e-12,
		"post-fill protection check must use the fresh exchange net position")
	stub.cacheMu.Lock()
	clearCalls := stub.clearCalls
	stub.cacheMu.Unlock()
	assert.Positive(t, clearCalls)
}
