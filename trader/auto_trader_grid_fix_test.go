package trader

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
	"nofx/trader/types"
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

func TestGridCancelFailedLateFillReconcilesAndLeavesStopScope(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	at.gridState.Levels = append(at.gridState.Levels, kernel.GridLevelInfo{
		Index: 1, Price: 110, Side: "sell", State: "empty", AllocatedUSD: 100,
	})

	stub.autoPartialFilled = 4
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	}))
	stub.autoPartialFilled = 0
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_sell_limit", LevelIndex: 1,
	}))
	require.Len(t, stub.orders, 2)
	partialID := stub.orders[0].OrderID
	failedID := stub.orders[1].OrderID

	stub.mu.Lock()
	stub.orders = append(stub.orders, &gridOrderState{
		OrderID: "manual-stop", Symbol: "DOGEUSDT", Side: "BUY",
		Price: 100, Quantity: 2, Remaining: 2, Status: "NEW",
	})
	stub.cancelErrors = map[string]error{
		failedID: errors.New("exchange rejected cancel"),
	}
	stub.mu.Unlock()

	_, _, err := st.StopOperation().GetOrCreate(&store.StopOperation{
		ID: "op-grid-late-fill", UserID: "user-grid", TraderID: "grid-1",
		AccountKey: "acct-grid", RunID: 7, Status: store.StopOperationSucceeded,
	})
	require.NoError(t, err)

	result, err := at.CancelGridForStop("op-grid-late-fill")
	require.Error(t, err)
	statusByOrder := map[string]string{}
	for _, item := range result.CancelItems {
		statusByOrder[item.OrderID] = item.Status
	}
	assert.Equal(t, store.GridCancelStatusCancelled, statusByOrder[partialID])
	assert.Equal(t, store.GridCancelStatusFailed, statusByOrder[failedID])
	assert.NotContains(t, result.CancelOwnUnfilledRiskIncreasingOrderIDs, "manual-stop")
	assert.Equal(t, "NEW", stub.orders[2].Status)

	execNs := time.Now().UnixNano()
	stub.mu.Lock()
	late := stub.orders[1]
	late.Status = "FILLED"
	late.Filled = late.Quantity
	late.Remaining = 0
	late.Fee = -0.01 * late.Quantity
	late.Fills = []map[string]interface{}{{
		"tradeId": "late-fill", "price": late.Price, "quantity": late.Filled,
		"rawQuantity": "9", "rawPrice": "110", "fee": late.Fee, "rawFee": "-0.09",
		"feeSign": -1, "execTimeNs": execNs, "role": "maker",
	}}
	stub.positionQuantity = 5
	stub.positionEntry = 110
	stub.positionSide = "short"
	stub.mu.Unlock()

	var before int64
	require.NoError(t, st.GormDB().Model(&store.TraderFill{}).
		Where("exchange_order_id = ?", failedID).Count(&before).Error)
	assert.Zero(t, before)
	assert.Contains(t, at.GridStopScope().CancelOwnUnfilledRiskIncreasingOrderIDs, failedID,
		"cancel_failed must stay in scope while its real outcome is unresolved")

	at.syncGridState()

	var after int64
	require.NoError(t, st.GormDB().Model(&store.TraderFill{}).
		Where("exchange_order_id = ?", failedID).Count(&after).Error)
	assert.Greater(t, after, int64(0),
		"a failed cancel that later fills must reconcile into the ledger exactly once")

	action, err := st.Grid().FindGridExecutionActionByOrder("acct-grid", "grid-1", failedID)
	require.NoError(t, err)
	require.NotNil(t, action)
	assert.Equal(t, store.GridStageFilled, action.Stage)

	scope := at.GridStopScope()
	assert.NotContains(t, scope.CancelOwnUnfilledRiskIncreasingOrderIDs, failedID,
		"a terminal filled order must leave the stop cancel scope")
	assert.Empty(t, scope.CancelItems, "a terminal filled order must not remain in cancel_items")
	assert.False(t, scope.InFlightMayStillFill)
	assert.NotContains(t, scope.CancelOwnUnfilledRiskIncreasingOrderIDs, partialID)
	assert.NotContains(t, scope.CancelOwnUnfilledRiskIncreasingOrderIDs, "manual-stop")

	checks, err := st.Grid().ListGridProtectionChecks(at.gridActionIDForOrder(t, failedID))
	require.NoError(t, err)
	require.NotEmpty(t, checks)
	assert.Equal(t, store.GridProtectionCheckProtected, checks[len(checks)-1].Status)
	assert.InDelta(t, 5, checks[len(checks)-1].NetQuantity, 1e-12)

	at.syncGridState()
	require.NoError(t, st.GormDB().Model(&store.TraderFill{}).
		Where("exchange_order_id = ?", failedID).Count(&after).Error)
	assert.Equal(t, int64(1), after, "a repeated sync must not count the late fill twice")
}

func TestGridCancelPendingConfirmedCancelledLeavesStopScope(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	}))
	require.Len(t, stub.orders, 1)
	orderID := stub.orders[0].OrderID

	stub.mu.Lock()
	stub.cancelErr = errors.New("timeout waiting for cancel acknowledgement")
	stub.mu.Unlock()
	err := at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "cancel_order", OrderID: orderID,
	})
	require.Error(t, err)

	action, err := st.Grid().FindGridExecutionActionByOrder("acct-grid", "grid-1", orderID)
	require.NoError(t, err)
	require.NotNil(t, action)
	assert.Equal(t, store.GridStageCancelPending, action.Stage)

	scope := at.GridStopScope()
	require.Contains(t, scope.CancelOwnUnfilledRiskIncreasingOrderIDs, orderID)
	require.Len(t, scope.CancelItems, 1)
	assert.Equal(t, store.GridCancelStatusPending, scope.CancelItems[0].Status)
	assert.True(t, scope.InFlightMayStillFill)

	stub.mu.Lock()
	stub.orders[0].Status = "CANCELED"
	stub.orders[0].Remaining = 0
	stub.mu.Unlock()
	require.NoError(t, at.reconcileGridAction(action.ActionID))

	action, err = st.Grid().FindGridExecutionActionByOrder("acct-grid", "grid-1", orderID)
	require.NoError(t, err)
	require.NotNil(t, action)
	assert.Equal(t, store.GridStageCancelled, action.Stage)

	scope = at.GridStopScope()
	assert.NotContains(t, scope.CancelOwnUnfilledRiskIncreasingOrderIDs, orderID,
		"a confirmed cancelled order must leave the stop cancel scope")
	assert.Empty(t, scope.CancelItems)
	assert.False(t, scope.InFlightMayStillFill)
}

func TestGridCancelFailureRemainsFailedWhileOrderStillOpen(t *testing.T) {
	stub := newGridExecutionStub(t)
	at, st := newGridExecutionTestTrader(t, stub)
	require.NoError(t, at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "place_buy_limit", LevelIndex: 0,
	}))
	require.Len(t, stub.orders, 1)
	orderID := stub.orders[0].OrderID

	stub.mu.Lock()
	stub.cancelErrors = map[string]error{
		orderID: errors.New("exchange rejected cancel"),
	}
	stub.mu.Unlock()
	err := at.executeGridDecision(&kernel.Decision{
		Symbol: "DOGEUSDT", Action: "cancel_order", OrderID: orderID,
	})
	require.Error(t, err)

	at.syncGridState()

	action, err := st.Grid().FindGridExecutionActionByOrder("acct-grid", "grid-1", orderID)
	require.NoError(t, err)
	require.NotNil(t, action)
	assert.Equal(t, store.GridStageCancelFailed, action.Stage,
		"an order still open after a rejected cancel must retain its failed-cancel state")

	scope := at.GridStopScope()
	require.Contains(t, scope.CancelOwnUnfilledRiskIncreasingOrderIDs, orderID)
	require.Len(t, scope.CancelItems, 1)
	assert.Equal(t, store.GridCancelStatusFailed, scope.CancelItems[0].Status)
	assert.True(t, scope.InFlightMayStillFill)
}

// revokedWriteTrader mirrors GateTrader's writeGuard after StopTrader revokes
// execution authority: reads pass, every write returns ErrExecutionStale.
type revokedWriteTrader struct {
	*gridExecutionStub
	mu            sync.Mutex
	blockedWrites []string
}

func (r *revokedWriteTrader) PlaceLimitOrder(*types.LimitOrderRequest) (*types.LimitOrderResult, error) {
	r.mu.Lock()
	r.blockedWrites = append(r.blockedWrites, "place_limit")
	r.mu.Unlock()
	return nil, fmt.Errorf("%w: PlaceLimitOrder refused", store.ErrExecutionStale)
}

func (r *revokedWriteTrader) CancelOrder(_, orderID string) error {
	r.mu.Lock()
	r.blockedWrites = append(r.blockedWrites, "cancel_order:"+orderID)
	r.mu.Unlock()
	return fmt.Errorf("%w: CancelOrder refused", store.ErrExecutionStale)
}

func (r *revokedWriteTrader) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	r.mu.Lock()
	r.blockedWrites = append(r.blockedWrites, "update_protection:"+string(req.Kind))
	r.mu.Unlock()
	return types.ProtectionUpdateResult{}, fmt.Errorf("%w: UpdateProtection refused", store.ErrExecutionStale)
}

func (r *revokedWriteTrader) blocked() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.blockedWrites...)
}

func seedLateFillStopFixture(t *testing.T, shared *gridExecutionStub, nilGridState bool) (*AutoTrader, *store.Store, *revokedWriteTrader) {
	t.Helper()
	shared.positionQuantity = 100
	shared.positionEntry = 100
	shared.positionSide = "long"
	shared.orders = []*gridOrderState{
		{
			OrderID: "ord-latefill", Symbol: "DOGEUSDT", Side: "BUY",
			Price: 100, Quantity: 100, Filled: 100, Remaining: 0,
			Fee: -0.05, Status: "FILLED",
			Fills: []map[string]interface{}{
				{
					"tradeId": "tf-late-1", "price": 100.0, "quantity": 100.0,
					"rawQuantity": "100", "rawPrice": "100",
					"fee": -0.05, "rawFee": "-0.05", "feeSign": -1,
					"execTimeNs": time.Now().UTC().UnixNano(), "role": "maker",
				},
			},
		},
		{
			OrderID: "ord-second", Symbol: "DOGEUSDT", Side: "BUY",
			Price: 95, Quantity: 100, Filled: 0, Remaining: 100,
			Status: "NEW",
		},
	}

	revoked := &revokedWriteTrader{gridExecutionStub: shared}
	at, st := newGridExecutionTestTrader(t, revoked)
	grant, err := st.AccountExecution().Get("acct-grid")
	require.NoError(t, err)
	require.NotNil(t, grant)
	require.NoError(t, st.AccountExecution().Revoke("acct-grid", "grid-1", grant.Epoch, "manual_stop"))

	gridID := at.currentGridID()
	require.NotEmpty(t, gridID)
	now := time.Now().UTC().UnixMilli()
	if nilGridState {
		at.gridState = nil
		require.NoError(t, st.Grid().SaveGridExecutionRound(&store.GridExecutionRound{
			RoundID: "rnd-nilgs", AccountKey: "acct-grid", TraderID: "grid-1",
			RunID: at.RunBatchID(), GridID: gridID, Status: store.GridRoundSucceeded,
			CreatedAt: now, UpdatedAt: now,
		}))
	}
	_, _, err = st.StopOperation().GetOrCreate(&store.StopOperation{
		ID: "op-latefill", UserID: "user-grid", TraderID: "grid-1",
		AccountKey: "acct-grid", RunID: at.RunBatchID(), Status: store.StopOperationSucceeded,
		IntentWritten: true, AuthorityRevoked: true, CreatedAt: now, UpdatedAt: now,
	})
	require.NoError(t, err)

	seedAction := func(actionID, orderID, intentID string, remaining float64) {
		require.NoError(t, st.GormDB().Create(&store.ExecutionIntent{
			ID: intentID, ActionID: actionID, RequestDigest: "dig-" + actionID,
			AccountKey: "acct-grid", TraderID: "grid-1", UserID: "user-grid",
			RunID: at.RunBatchID(), Action: "open_long", Symbol: "DOGEUSDT", Side: "BUY",
			RequestedQuantity: 100, Stage: store.IntentStageSent, ExchangeOrderID: orderID,
			CreatedAt: now, UpdatedAt: now,
		}).Error)
		require.NoError(t, st.GormDB().Create(&store.GridExecutionAction{
			ActionID: actionID, OperationID: "op-" + actionID, AccountKey: "acct-grid",
			TraderID: "grid-1", RunID: at.RunBatchID(), GridID: gridID,
			Symbol: "DOGEUSDT", Side: "BUY", Action: "open_long", Price: 100,
			RequestedQuantity: 100, RemainingQuantity: remaining,
			RiskIncreasing: true, ReduceOnly: false,
			ExchangeOrderID: orderID, Stage: store.GridStageOpen,
			CreatedAt: now, UpdatedAt: now,
		}).Error)
	}
	seedAction("act-latefill", "ord-latefill", "intent-latefill", 100)
	seedAction("act-second", "ord-second", "intent-second", 100)
	return at, st, revoked
}

func TestCancelGridForStopLateFillProtectsViaUngatedAdapter(t *testing.T) {
	shared := newGridExecutionStub(t)
	at, st, revoked := seedLateFillStopFixture(t, shared, false)

	scope, cancelErr := at.CancelGridForStopWithTrader("op-latefill", shared)
	require.Error(t, cancelErr, "filled order was not cancelled")
	assert.NotErrorIs(t, cancelErr, errGridProtectionGap)
	assert.Empty(t, revoked.blocked(), "stop cancel/protection must use the ungated adapter, never revoked at.trader")

	_, revokedErr := at.trader.(types.GridTrader).PlaceLimitOrder(&types.LimitOrderRequest{Symbol: "DOGEUSDT"})
	assert.ErrorIs(t, revokedErr, store.ErrExecutionStale, "at.trader must remain permanently revoked")

	shared.mu.Lock()
	protUpdates := len(shared.protectionUpdates)
	stopLoss, takeProfit, protected := shared.stopLoss, shared.takeProfit, shared.protected
	cancelReqs := append([][2]string(nil), shared.cancelRequests...)
	shared.mu.Unlock()
	assert.Equal(t, 2, protUpdates, "late fill must place both SL and TP via ungated adapter")
	assert.Positive(t, stopLoss)
	assert.Positive(t, takeProfit)
	assert.True(t, protected)
	assert.Equal(t, [][2]string{{"DOGEUSDT", "ord-second"}}, cancelReqs)

	var fillCount int64
	require.NoError(t, st.GormDB().Model(&store.TraderFill{}).
		Where("exchange_order_id = ?", "ord-latefill").Count(&fillCount).Error)
	assert.Equal(t, int64(1), fillCount)

	actLate, err := st.Grid().LoadGridExecutionAction("act-latefill")
	require.NoError(t, err)
	assert.Equal(t, store.GridStageFilled, actLate.Stage)
	assert.Empty(t, actLate.Reason)
	actSecond, err := st.Grid().LoadGridExecutionAction("act-second")
	require.NoError(t, err)
	assert.Equal(t, store.GridStageCancelled, actSecond.Stage)

	statusByOrder := map[string]store.GridCancelItem{}
	for _, item := range scope.CancelItems {
		statusByOrder[item.OrderID] = item
	}
	assert.Equal(t, store.GridIssueOrderStatusFilled, statusByOrder["ord-latefill"].Status)
	assert.Equal(t, "order filled during cancel race", statusByOrder["ord-latefill"].Reason)
	assert.Equal(t, store.GridCancelStatusCancelled, statusByOrder["ord-second"].Status)

	var checks []store.GridProtectionCheck
	require.NoError(t, st.GormDB().Where("action_id = ?", "act-latefill").Find(&checks).Error)
	require.NotEmpty(t, checks)
	last := checks[len(checks)-1]
	assert.False(t, last.Gap)
	assert.Equal(t, store.GridProtectionCheckProtected, last.Status)

	at.gridState.mu.RLock()
	assert.False(t, at.gridState.ProtectionBlocked)
	at.gridState.mu.RUnlock()

	shared.mu.Lock()
	protReadsBefore := 0
	for _, call := range shared.requests {
		if call == "position_protection" {
			protReadsBefore++
		}
	}
	shared.mu.Unlock()

	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	at.StartStopKeeperWithDone(shared, stopCh, doneCh)
	require.Eventually(t, func() bool {
		shared.mu.Lock()
		defer shared.mu.Unlock()
		reads := 0
		for _, call := range shared.requests {
			if call == "position_protection" {
				reads++
			}
		}
		return reads > protReadsBefore
	}, 2*time.Second, 10*time.Millisecond, "keeper must run a protection reconcile pass")
	close(stopCh)
	<-doneCh

	shared.mu.Lock()
	closeCalls := len(shared.closeCalls)
	shared.mu.Unlock()
	assert.Zero(t, closeCalls, "keeper must not emergency-close a late fill whose SL/TP was placed via ungated adapter")
}

func TestCancelGridForStopLateFillProtectionFailureSurfacesGap(t *testing.T) {
	shared := newGridExecutionStub(t)
	shared.updateProtectErr = errors.New("exchange refused stop loss")
	at, st, revoked := seedLateFillStopFixture(t, shared, false)

	scope, cancelErr := at.CancelGridForStopWithTrader("op-latefill", shared)
	require.ErrorIs(t, cancelErr, errGridProtectionGap, "protection failure must not be swallowed on filled order")
	assert.Contains(t, cancelErr.Error(), "exchange refused stop loss")
	assert.Empty(t, revoked.blocked(), "remaining order cancel and protection must use ungated adapter")

	statusByOrder := map[string]store.GridCancelItem{}
	for _, item := range scope.CancelItems {
		statusByOrder[item.OrderID] = item
	}
	assert.Equal(t, store.GridIssueOrderStatusFilled, statusByOrder["ord-latefill"].Status)
	assert.Contains(t, statusByOrder["ord-latefill"].Reason, "exchange refused stop loss")
	assert.Equal(t, store.GridCancelStatusCancelled, statusByOrder["ord-second"].Status)

	shared.mu.Lock()
	cancelReqs := append([][2]string(nil), shared.cancelRequests...)
	shared.mu.Unlock()
	assert.Equal(t, [][2]string{{"DOGEUSDT", "ord-second"}}, cancelReqs)

	var checks []store.GridProtectionCheck
	require.NoError(t, st.GormDB().Where("action_id = ?", "act-latefill").Find(&checks).Error)
	require.NotEmpty(t, checks)
	assert.True(t, checks[len(checks)-1].Gap)
	assert.Equal(t, store.GridProtectionCheckBlocked, checks[len(checks)-1].Status)

	// Genuinely unprotected fill is still handled by the post-stop keeper.
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	at.StartStopKeeperWithDone(shared, stopCh, doneCh)
	require.Eventually(t, func() bool {
		shared.mu.Lock()
		defer shared.mu.Unlock()
		return len(shared.closeCalls) >= 1
	}, 2*time.Second, 10*time.Millisecond, "keeper must emergency-close a genuinely unprotected fill")
	close(stopCh)
	<-doneCh
}

func TestCancelGridForStopLateFillNilGridStateNoPanic(t *testing.T) {
	t.Run("protection_success", func(t *testing.T) {
		shared := newGridExecutionStub(t)
		at, _, revoked := seedLateFillStopFixture(t, shared, true)
		var (
			err      error
			panicked any
		)
		func() {
			defer func() { panicked = recover() }()
			_, err = at.CancelGridForStopWithTrader("op-latefill", shared)
		}()
		require.Nil(t, panicked, "nil gridState must not panic when recording successful protection")
		require.Error(t, err)
		assert.NotErrorIs(t, err, errGridProtectionGap)
		assert.Empty(t, revoked.blocked())
		shared.mu.Lock()
		assert.True(t, shared.protected)
		shared.mu.Unlock()
	})
	t.Run("protection_failure", func(t *testing.T) {
		shared := newGridExecutionStub(t)
		shared.updateProtectErr = errors.New("exchange refused stop loss")
		at, _, revoked := seedLateFillStopFixture(t, shared, true)
		var (
			err      error
			panicked any
		)
		func() {
			defer func() { panicked = recover() }()
			_, err = at.CancelGridForStopWithTrader("op-latefill", shared)
		}()
		require.Nil(t, panicked, "nil gridState must not panic when recording a protection gap")
		require.ErrorIs(t, err, errGridProtectionGap)
		assert.Empty(t, revoked.blocked())
	})
}
