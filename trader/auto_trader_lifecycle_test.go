package trader

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
	"nofx/trader/types"
)

// lifecycleStub is the exchange stand-in for the handover tests: positions,
// protection, protection writes, closes and opens are all recorded.
type lifecycleStub struct {
	types.Trader
	positions     []map[string]interface{}
	closeLongs    []string
	closeShorts   []string
	openLongs     []types.ProtectedOpenRequest
	openShorts    []types.ProtectedOpenRequest
	updates       []types.ProtectionUpdateRequest
	protection    *types.PositionProtection
	protectionErr error
	openOrders    []types.OpenOrder
	openOrdersErr error
}

func (s *lifecycleStub) GetPositions() ([]map[string]interface{}, error) { return s.positions, nil }

func (s *lifecycleStub) GetBalance() (map[string]interface{}, error) {
	return map[string]interface{}{
		"totalWalletBalance": 1000.0, "totalUnrealizedProfit": 0.0, "availableBalance": 1000.0,
	}, nil
}

func (s *lifecycleStub) PositionProtection(symbol, side string) (types.PositionProtection, error) {
	if s.protectionErr != nil {
		return types.PositionProtection{}, s.protectionErr
	}
	if s.protection != nil {
		return *s.protection, nil
	}
	return types.PositionProtection{StopLoss: 0.04, TakeProfit: 0.07,
		Status: types.ProtectionStatusBothActive, CoverageValid: true, Known: true}, nil
}

func (s *lifecycleStub) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	s.updates = append(s.updates, req)
	return types.ProtectionUpdateResult{}, nil
}

func (s *lifecycleStub) CloseLong(symbol string, quantity float64) (map[string]interface{}, error) {
	s.closeLongs = append(s.closeLongs, symbol)
	return map[string]interface{}{"orderId": "1"}, nil
}

func (s *lifecycleStub) CloseShort(symbol string, quantity float64) (map[string]interface{}, error) {
	s.closeShorts = append(s.closeShorts, symbol)
	return map[string]interface{}{"orderId": "2"}, nil
}

func (s *lifecycleStub) OpenLongProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	s.openLongs = append(s.openLongs, req)
	return completedOpenResult(req), nil
}

func (s *lifecycleStub) OpenShortProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	s.openShorts = append(s.openShorts, req)
	return completedOpenResult(req), nil
}

func (s *lifecycleStub) PlanProtectedOpen(req types.ProtectedOpenRequest, side string) (types.ProtectedOpenPlan, error) {
	result := completedOpenResult(req)
	return types.ProtectedOpenPlan{Contracts: result.Contracts, Quantity: result.Quantity}, nil
}

func (s *lifecycleStub) VerifyOrderProtection(symbol, orderID string) error { return nil }

func (s *lifecycleStub) PartialCloseStatus(symbol, side string) (types.PartialCloseStatus, error) {
	return types.PartialCloseStatus{Supported: true}, nil
}

func (s *lifecycleStub) ClosePartial(req types.PartialCloseRequest) (types.PartialCloseResult, error) {
	return types.PartialCloseResult{}, nil
}

func (s *lifecycleStub) GetOpenOrders(symbol string) ([]types.OpenOrder, error) {
	return s.openOrders, s.openOrdersErr
}

func lifecyclePosition(symbol, side string, quantity, entry, mark float64) map[string]interface{} {
	return map[string]interface{}{
		"symbol": symbol, "side": side, "entryPrice": entry, "markPrice": mark,
		"positionAmt": quantity, "unRealizedProfit": 0.5, "liquidationPrice": 0.0, "leverage": 10.0,
	}
}

func newLifecycleTrader(t *testing.T, stub *lifecycleStub) (*AutoTrader, *store.Store) {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "lifecycle.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	cfg := store.GetDefaultStrategyConfig("en")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	at := &AutoTrader{
		id: "trader-lifecycle", name: "lifecycle-test", exchange: "gate", exchangeID: "ex-1",
		userID: "user-1", trader: stub, store: st,
		config: AutoTraderConfig{StrategyConfig: &cfg}, strategyEngine: kernel.NewStrategyEngine(&cfg),
		initialBalance: 1000, positionFirstSeenTime: map[string]int64{}, peakPnLCache: map[string]float64{},
		isRunning: true, startTime: time.Now(), lastResetTime: time.Now(),
	}
	at.SetAccountKey("acct-1")
	return at, st
}

func openLifecycleFor(t *testing.T, at *AutoTrader, st *store.Store, symbol, side string) *store.PositionLifecycle {
	t.Helper()
	lifecycle, err := st.PositionManagement().OpenLifecycleByKey("acct-1", symbol, side)
	require.NoError(t, err)
	require.NotNil(t, lifecycle)
	return lifecycle
}

// AC-09: a managed position whose second read shows only a take-profit left
// goes to the authorised emergency close.
func TestProtectionInvariantClosesAManagedPositionThatLostItsStop(t *testing.T) {
	stub := &lifecycleStub{protection: &types.PositionProtection{
		Status: types.ProtectionStatusTPOnly, TakeProfit: 0.07,
	}}
	at, _ := newLifecycleTrader(t, stub)

	remaining, closed, failures := at.enforceProtectionInvariant([]kernel.PositionInfo{{
		Symbol: "BTC_USDT", Side: "long", ProtectionStatus: string(types.ProtectionStatusTPOnly), TakeProfit: 0.07,
	}})
	assert.Equal(t, 1, closed)
	assert.Empty(t, remaining)
	assert.Empty(t, failures)
	assert.Equal(t, []string{"BTC_USDT"}, stub.closeLongs)
}

// AC-09: a failed protection read is marked unknown with an alert and is never
// closed on a timeout.
func TestProtectionInvariantNeverClosesOnAReadFailure(t *testing.T) {
	stub := &lifecycleStub{protectionErr: errors.New("protection read refused")}
	at, _ := newLifecycleTrader(t, stub)

	remaining, closed, failures := at.enforceProtectionInvariant([]kernel.PositionInfo{{
		Symbol: "BTC_USDT", Side: "long",
		ProtectionStatus: string(types.ProtectionStatusUnreadable), ProtectionUnavailableReason: "protection read refused",
	}})
	assert.Zero(t, closed)
	require.Len(t, remaining, 1)
	require.Len(t, failures, 1)
	assert.Contains(t, failures[0].Error(), "not closing it")
	assert.Empty(t, stub.closeLongs)
}

// AC-10: a manual close-and-reopen voids the old action. The fresh read no
// longer matches the observed lifecycle, so nothing reaches the exchange.
func TestManualReopenVoidsTheOldAction(t *testing.T) {
	stub := &lifecycleStub{positions: []map[string]interface{}{
		lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100),
	}}
	at, _ := newLifecycleTrader(t, stub)
	at.observePositionLifecycles(stub.positions)

	// The user closes and reopens the same side and quantity at a new price.
	stub.positions = []map[string]interface{}{
		lifecyclePosition("BTC_USDT", "long", 1, 51000, 51100),
	}
	_, err := at.requireOwnOpenPosition("BTCUSDT", "long")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing to act on a new position")
	assert.Empty(t, stub.closeLongs, "no close reached the exchange")
	assert.Empty(t, stub.updates, "no protection replacement reached the exchange")
}

// AC-11: a manual position inside the authorized add-risk scope is recorded as
// taken over once its stop is verified; a no-stop position stays manual.
func TestManualPositionIsAdoptedOnlyWithProtection(t *testing.T) {
	stub := &lifecycleStub{positions: []map[string]interface{}{
		lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100),
	}}
	at, st := newLifecycleTrader(t, stub)
	at.observePositionLifecycles(stub.positions)
	assert.False(t, at.isOwnPosition("BTC_USDT", "long"))

	require.NoError(t, at.adoptManualPosition("BTC_USDT", "long", stub.positions[0], types.PositionProtection{
		StopLoss: 49000, CoverageValid: true, PositionQuantity: 1, StopLossCoveredQuantity: 1,
	}))
	assert.True(t, at.isOwnPosition("BTC_USDT", "long"))
	lifecycle := openLifecycleFor(t, at, st, "BTC_USDT", "long")
	periods, err := st.PositionManagement().ListPeriods(lifecycle.ID)
	require.NoError(t, err)
	require.Len(t, periods, 1)
	assert.Equal(t, store.PeriodStartAutoAdopt, periods[0].Origin)
	assert.InDelta(t, 50100.0, periods[0].MarkPrice, 0.001)

	// A no-stop manual position is never adopted.
	stub.positions = []map[string]interface{}{lifecyclePosition("ETH_USDT", "long", 1, 3000, 3010)}
	at.observePositionLifecycles(stub.positions)
	err = at.adoptManualPosition("ETH_USDT", "long", stub.positions[0], types.PositionProtection{})
	require.Error(t, err)
	assert.False(t, at.isOwnPosition("ETH_USDT", "long"))
	assert.False(t, at.canAutoAdoptManualPosition("ETH_USDT", "long"), "ETH is outside the BTC-only scope")
	assert.True(t, at.canAutoAdoptManualPosition("BTC_USDT", "long"))
}

// fullStop is a verified stop that covers the whole one-contract position.
func fullStop() types.PositionProtection {
	return types.PositionProtection{StopLoss: 49000, CoverageValid: true, PositionQuantity: 1, StopLossCoveredQuantity: 1}
}

// AC-05: a manual-only restriction keeps the running loop out of the position
// on every cycle. It is not re-adopted, the model never sees it and its
// protection is left alone.
func TestManualOnlyLeavesProtectionAlone(t *testing.T) {
	stub := &lifecycleStub{positions: []map[string]interface{}{
		lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100),
	}}
	at, st := newLifecycleTrader(t, stub)
	at.observePositionLifecycles(stub.positions)
	lifecycle := openLifecycleFor(t, at, st, "BTC_USDT", "long")
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.PositionManagement().OpenPeriod(&store.PositionManagementPeriod{
		LifecycleID: lifecycle.ID, AccountKey: "acct-1", TraderID: at.id, UserID: at.userID,
		StartedAt: now, Origin: store.PeriodStartTakeover, Authorization: "manage",
		MarkPrice: 50100, MarkTime: now, MarkQuantity: 1, MarkSource: "exchange_positions",
	}))
	// The user then chooses manual-only: the restriction is written and the
	// takeover period ends, exactly as the management endpoint does.
	restricted, err := st.PositionManagement().SetRestrictionTx(st.GormDB(), lifecycle.ID,
		store.LifecycleRestrictionManualOnly, 0, lifecycle.Revision)
	require.NoError(t, err)
	require.NoError(t, st.PositionManagement().CloseOpenPeriod(restricted.ID, "", now, store.PeriodEndManualOnly))

	for cycle := 1; cycle <= 3; cycle++ {
		ctx, err := at.buildTradingContext()
		require.NoError(t, err)
		assert.Empty(t, ctx.Positions, "cycle %d: a manual-only position stays out of the model's view", cycle)
	}
	periods, err := st.PositionManagement().ListPeriods(lifecycle.ID)
	require.NoError(t, err)
	require.Len(t, periods, 1, "no auto_adopt period was appended")
	assert.Equal(t, store.PeriodStartTakeover, periods[0].Origin)
	assert.Equal(t, store.PeriodEndManualOnly, periods[0].EndReason)
	current, err := st.PositionManagement().GetLifecycle(lifecycle.ID)
	require.NoError(t, err)
	assert.Equal(t, store.LifecycleRestrictionManualOnly, current.Restriction, "the restriction survives the cycles")
	assert.Empty(t, stub.closeLongs, "a manual-only position is never closed")
	assert.Empty(t, stub.updates, "a manual-only position keeps its protection")
	assert.Empty(t, stub.openLongs)
	assert.Empty(t, stub.openShorts)
}

// AC-05/AC-12: a timed no-touch is not auto-adopted while it runs. Once it
// lapses the position still waits for an explicit takeover: the start context
// offers one but, like any restriction, grants no management permission.
func TestNoTouchIsNotAutoAdopted(t *testing.T) {
	stub := &lifecycleStub{positions: []map[string]interface{}{
		lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100),
	}}
	at, st := newLifecycleTrader(t, stub)
	at.observePositionLifecycles(stub.positions)
	lifecycle := openLifecycleFor(t, at, st, "BTC_USDT", "long")
	now := time.Now().UTC().UnixMilli()
	_, err := st.PositionManagement().SetRestrictionTx(st.GormDB(), lifecycle.ID,
		store.LifecycleRestrictionNoTouch, now+3_600_000, lifecycle.Revision)
	require.NoError(t, err)

	for cycle := 1; cycle <= 3; cycle++ {
		ctx, err := at.buildTradingContext()
		require.NoError(t, err)
		assert.Empty(t, ctx.Positions, "cycle %d: a no-touch position stays out of the model's view", cycle)
	}
	periods, err := st.PositionManagement().ListPeriods(lifecycle.ID)
	require.NoError(t, err)
	assert.Empty(t, periods, "no auto_adopt period was appended")
	assert.Empty(t, stub.closeLongs)
	assert.Empty(t, stub.updates)

	require.NoError(t, st.GormDB().Model(&store.PositionLifecycle{}).Where("id = ?", lifecycle.ID).
		Update("restriction_until", now-1000).Error)
	ctx, err := at.buildTradingContext()
	require.NoError(t, err)
	assert.Empty(t, ctx.Positions, "a lapsed no-touch is not adopted without a new confirmation")
	periods, err = st.PositionManagement().ListPeriods(lifecycle.ID)
	require.NoError(t, err)
	assert.Empty(t, periods)
}

// AC-05/AC-15: a pending ordinary order on the contract may still change the
// position, so the running loop leaves it manual. Trigger orders are
// protection and do not block the adoption.
func TestAdoptionRefusesAPendingOrder(t *testing.T) {
	stub := &lifecycleStub{
		positions:  []map[string]interface{}{lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100)},
		openOrders: []types.OpenOrder{{OrderID: "7001", Symbol: "BTC_USDT", Type: "LIMIT", Price: 48000, Quantity: 1}},
	}
	at, st := newLifecycleTrader(t, stub)
	at.observePositionLifecycles(stub.positions)
	lifecycle := openLifecycleFor(t, at, st, "BTC_USDT", "long")

	ctx, err := at.buildTradingContext()
	require.NoError(t, err)
	assert.Empty(t, ctx.Positions, "a position with a pending order is not adopted")
	require.Error(t, at.adoptManualPosition("BTC_USDT", "long", stub.positions[0], fullStop()),
		"the adoption itself refuses a pending order")
	periods, err := st.PositionManagement().ListPeriods(lifecycle.ID)
	require.NoError(t, err)
	assert.Empty(t, periods)

	// An unreadable open-order read proves nothing and refuses as well.
	stub.openOrdersErr = errors.New("open orders refused")
	require.Error(t, at.adoptManualPosition("BTC_USDT", "long", stub.positions[0], fullStop()))
	periods, err = st.PositionManagement().ListPeriods(lifecycle.ID)
	require.NoError(t, err)
	assert.Empty(t, periods)

	// A stop trigger is the protection itself, not pending risk.
	stub.openOrdersErr = nil
	stub.openOrders = []types.OpenOrder{{OrderID: "9001", Symbol: "BTC_USDT", Type: "STOP_MARKET", StopPrice: 49000, Quantity: 1}}
	require.NoError(t, at.adoptManualPosition("BTC_USDT", "long", stub.positions[0], fullStop()))
	periods, err = st.PositionManagement().ListPeriods(lifecycle.ID)
	require.NoError(t, err)
	assert.Len(t, periods, 1)
}

// AC-11: an adoption appends one period. A lifecycle that already has an open
// period is not adopted again, so the trail keeps one segment per handover.
func TestAdoptionNeverAppendsASecondPeriod(t *testing.T) {
	stub := &lifecycleStub{positions: []map[string]interface{}{
		lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100),
	}}
	at, st := newLifecycleTrader(t, stub)
	at.observePositionLifecycles(stub.positions)
	require.NoError(t, at.adoptManualPosition("BTC_USDT", "long", stub.positions[0], fullStop()))
	lifecycle := openLifecycleFor(t, at, st, "BTC_USDT", "long")

	require.Error(t, at.adoptManualPosition("BTC_USDT", "long", stub.positions[0], fullStop()),
		"a lifecycle with an open period is not adopted again")
	periods, err := st.PositionManagement().ListPeriods(lifecycle.ID)
	require.NoError(t, err)
	require.Len(t, periods, 1)
	assert.Zero(t, periods[0].EndedAt, "the first period was not rotated by a second adoption")
}

// AC-02: a runtime adoption is anchored on the mark of this cycle. A stale
// mark leaves the position unattributed and opens no period.
func TestAdoptionNeedsAFreshMark(t *testing.T) {
	stub := &lifecycleStub{positions: []map[string]interface{}{
		lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100),
	}}
	at, st := newLifecycleTrader(t, stub)
	at.observePositionLifecycles(stub.positions)
	lifecycle := openLifecycleFor(t, at, st, "BTC_USDT", "long")

	stale := lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100)
	stale["markTime"] = time.Now().Add(-31 * time.Second).UnixMilli()
	require.Error(t, at.adoptManualPosition("BTC_USDT", "long", stale, fullStop()),
		"a mark older than 30 seconds is not an attribution boundary")
	periods, err := st.PositionManagement().ListPeriods(lifecycle.ID)
	require.NoError(t, err)
	assert.Empty(t, periods)

	// A mark read in this cycle anchors the period on its own time.
	fresh := lifecyclePosition("BTC_USDT", "long", 1, 50000, 50250)
	fresh["markTime"] = time.Now().UTC().UnixMilli()
	require.NoError(t, at.adoptManualPosition("BTC_USDT", "long", fresh, fullStop()))
	periods, err = st.PositionManagement().ListPeriods(lifecycle.ID)
	require.NoError(t, err)
	require.Len(t, periods, 1)
	assert.InDelta(t, 50250.0, periods[0].MarkPrice, 0.001)
	assert.Equal(t, fresh["markTime"], periods[0].MarkTime)
}

// AC-02: a position read without a mark never opens a period with mark 0.
func TestAdoptionNeverWritesAZeroMark(t *testing.T) {
	stub := &lifecycleStub{positions: []map[string]interface{}{
		lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100),
	}}
	at, st := newLifecycleTrader(t, stub)
	at.observePositionLifecycles(stub.positions)
	lifecycle := openLifecycleFor(t, at, st, "BTC_USDT", "long")

	noMark := lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100)
	delete(noMark, "markPrice")
	require.Error(t, at.adoptManualPosition("BTC_USDT", "long", noMark, fullStop()),
		"a missing mark leaves the position unattributed")
	periods, err := st.PositionManagement().ListPeriods(lifecycle.ID)
	require.NoError(t, err)
	assert.Empty(t, periods, "no period with mark 0 was written")
}

// AC-05/AC-12: a takeover survives a restore, and a timed no-touch freezes the
// position until it expires.
func TestRestrictionFollowsTheLifecycleAcrossRestore(t *testing.T) {
	stub := &lifecycleStub{positions: []map[string]interface{}{
		lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100),
	}}
	at, st := newLifecycleTrader(t, stub)
	at.observePositionLifecycles(stub.positions)
	lifecycle := openLifecycleFor(t, at, st, "BTC_USDT", "long")
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.PositionManagement().OpenPeriod(&store.PositionManagementPeriod{
		LifecycleID: lifecycle.ID, AccountKey: "acct-1", TraderID: at.id, UserID: at.userID,
		StartedAt: now, Origin: store.PeriodStartTakeover, Authorization: "manage",
		MarkPrice: 50100, MarkTime: now, MarkQuantity: 1, MarkSource: "exchange_positions",
	}))

	// A restore builds a new instance on the same store and keeps the takeover.
	restored := &AutoTrader{id: at.id, store: st}
	restored.SetAccountKey("acct-1")
	assert.True(t, restored.isOwnPosition("BTC_USDT", "long"), "a restore never resets a takeover")

	// A timed no-touch freezes autonomous action and survives the same restore.
	updated, err := st.PositionManagement().SetRestrictionTx(st.GormDB(), lifecycle.ID,
		store.LifecycleRestrictionNoTouch, now+3_600_000, lifecycle.Revision)
	require.NoError(t, err)
	assert.False(t, restored.isOwnPosition("BTC_USDT", "long"))
	assert.False(t, at.isOwnPosition("BTC_USDT", "long"))

	// After the deadline the position is manageable again on the same lifecycle.
	require.NoError(t, st.GormDB().Model(&store.PositionLifecycle{}).Where("id = ?", updated.ID).
		Update("restriction_until", now-1000).Error)
	assert.True(t, restored.isOwnPosition("BTC_USDT", "long"))

	// Manual-only never expires.
	_, err = st.PositionManagement().SetRestrictionTx(st.GormDB(), updated.ID,
		store.LifecycleRestrictionManualOnly, 0, updated.Revision)
	require.NoError(t, err)
	assert.False(t, restored.isOwnPosition("BTC_USDT", "long"))
}

// AC-13: a partial close or an unfilled close does not satisfy the reversal
// precondition; once the old position is fully closed the open check runs again.
func TestReversalRequiresAFullClose(t *testing.T) {
	stub := &lifecycleStub{positions: []map[string]interface{}{
		lifecyclePosition("BTC_USDT", "long", 0.5, 50000, 50100),
	}}
	at, _ := newLifecycleTrader(t, stub)
	at.observePositionLifecycles(stub.positions)

	decision := &kernel.Decision{Action: "open_short", Symbol: "BTCUSDT", NotionalUSD: 100, Leverage: 5, StopLoss: 51000, TakeProfit: 49000}
	_, _, err := at.prepareOpen(decision)
	require.Error(t, err, "a remaining position refuses the reversal")
	assert.Empty(t, stub.openShorts)

	// The old position is fully closed; the same open is validated again.
	stub.positions = nil
	at.observePositionLifecycles(stub.positions)
	size, principal, err := at.prepareOpen(decision)
	require.NoError(t, err)
	assert.InDelta(t, 100.0, size, 0.001)
	assert.InDelta(t, 1000.0, principal, 0.001)
}

// AC-14: a normal trader may not add into a contract that already holds a
// position. The refusal happens before any exchange write.
func TestNormalTraderRefusesToAddIntoAnExistingContract(t *testing.T) {
	stub := &lifecycleStub{positions: []map[string]interface{}{
		lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100),
	}}
	at, _ := newLifecycleTrader(t, stub)
	at.observePositionLifecycles(stub.positions)

	err := at.executeOpenLongWithRecord(&kernel.Decision{
		Action: "open_long", Symbol: "BTCUSDT", NotionalUSD: 100, Leverage: 5, StopLoss: 49000, TakeProfit: 52000,
	}, &store.DecisionAction{})
	require.Error(t, err)
	assert.Empty(t, stub.openLongs, "no order reached the exchange")
	assert.Empty(t, stub.updates)
}

// AC-04/AC-05: a taken-over position stays manageable even when its symbol is
// outside the static candidate universe, and a manual-only restriction removes
// it from the manageable set.
func TestTakenOverPositionIsManagedOutsideTheCandidateUniverse(t *testing.T) {
	stub := &lifecycleStub{positions: []map[string]interface{}{
		lifecyclePosition("ETH_USDT", "long", 1, 3000, 3010),
	}}
	at, st := newLifecycleTrader(t, stub)
	at.observePositionLifecycles(stub.positions)
	assert.False(t, at.isOwnPosition("ETH_USDT", "long"))

	lifecycle := openLifecycleFor(t, at, st, "ETH_USDT", "long")
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.PositionManagement().OpenPeriod(&store.PositionManagementPeriod{
		LifecycleID: lifecycle.ID, AccountKey: "acct-1", TraderID: at.id, UserID: at.userID,
		StartedAt: now, Origin: store.PeriodStartTakeover, Authorization: "manage",
		MarkPrice: 3010, MarkTime: now, MarkQuantity: 1, MarkSource: "exchange_positions",
	}))
	assert.True(t, at.isOwnPosition("ETH_USDT", "long"))

	_, err := st.PositionManagement().SetRestrictionTx(st.GormDB(), lifecycle.ID,
		store.LifecycleRestrictionManualOnly, 0, lifecycle.Revision)
	require.NoError(t, err)
	assert.False(t, at.isOwnPosition("ETH_USDT", "long"))
}

// AC-06: a first external position with no stop is not handed to the model and
// therefore never reaches the emergency-close path. It waits for the user's
// choice instead.
func TestExternalNoStopPositionIsNotManaged(t *testing.T) {
	stub := &lifecycleStub{
		positions:  []map[string]interface{}{lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100)},
		protection: &types.PositionProtection{Status: types.ProtectionStatusMissing},
	}
	at, _ := newLifecycleTrader(t, stub)

	ctx, err := at.buildTradingContext()
	require.NoError(t, err)
	assert.Empty(t, ctx.Positions, "an external no-stop position is not managed")
	assert.Empty(t, stub.closeLongs)
}

// AC-15: a pending order on a contract refuses new risk on that contract before
// any exchange write, while the account-wide exposure stays readable.
func TestPendingOrderRefusesNewRiskOnThatContract(t *testing.T) {
	stub := &lifecycleStub{
		openOrders: []types.OpenOrder{{OrderID: "7001", Symbol: "ETH_USDT", Type: "LIMIT", Price: 3000, Quantity: 1}},
	}
	at, _ := newLifecycleTrader(t, stub)

	allowed, reason := at.canAddRiskOn("ETH_USDT", "long")
	assert.False(t, allowed)
	assert.Contains(t, reason, "pending order")

	err := at.executeOpenLongWithRecord(&kernel.Decision{
		Action: "open_long", Symbol: "ETHUSDT", NotionalUSD: 100, Leverage: 5, StopLoss: 2900, TakeProfit: 3200,
	}, &store.DecisionAction{})
	require.Error(t, err)
	assert.Empty(t, stub.openLongs, "no order reached the exchange")
}

func TestIsOwnPositionChecksRestrictionAndManagerBeforeGridSelfAndDB(t *testing.T) {
	stub := &lifecycleStub{positions: []map[string]interface{}{
		lifecyclePosition("BTC_USDT", "long", 1, 50000, 50100),
	}}
	at, st := newLifecycleTrader(t, stub)
	at.config.StrategyConfig.StrategyType = "grid_trading"
	at.config.StrategyConfig.GridConfig = &store.GridStrategyConfig{Symbol: "BTCUSDT"}
	at.markSelfOpened("BTC_USDT", "long")
	at.observePositionLifecycles(stub.positions)
	lifecycle := openLifecycleFor(t, at, st, "BTC_USDT", "long")
	now := time.Now().UTC().UnixMilli()

	// Seed an open trader_positions row for at.id as well.
	require.NoError(t, st.GormDB().Create(&store.TraderPosition{
		TraderID: at.id, Symbol: "BTCUSDT", Side: "LONG", Status: store.PositionStatusOpen,
		Quantity: 1, EntryPrice: 50000, EntryTime: now,
	}).Error)

	// manual_only must override grid mode, selfOpened, and trader_positions.
	updated, err := st.PositionManagement().SetRestrictionTx(st.GormDB(), lifecycle.ID,
		store.LifecycleRestrictionManualOnly, 0, lifecycle.Revision)
	require.NoError(t, err)
	assert.False(t, at.isOwnPosition("BTC_USDT", "long"), "manual_only must override grid/selfOpened/trader_positions")

	// active no_touch must also override grid mode, selfOpened, and trader_positions.
	updated, err = st.PositionManagement().SetRestrictionTx(st.GormDB(), updated.ID,
		store.LifecycleRestrictionNoTouch, now+3_600_000, updated.Revision)
	require.NoError(t, err)
	assert.False(t, at.isOwnPosition("BTC_USDT", "long"), "active no_touch must override grid/selfOpened/trader_positions")

	// Lifting restriction and assigning ManagerTraderID to another trader must block at.id
	// even though selfOpened and trader_positions still point to at.id.
	_, err = st.PositionManagement().SetRestrictionTx(st.GormDB(), updated.ID,
		store.LifecycleRestrictionNone, 0, updated.Revision)
	require.NoError(t, err)
	require.NoError(t, st.GormDB().Model(&store.PositionLifecycle{}).Where("id = ?", updated.ID).
		Update("manager_trader_id", "trader-other").Error)
	assert.False(t, at.isOwnPosition("BTC_USDT", "long"), "lifecycle managed by another trader must not be owned")

	// Even with empty ManagerTraderID and no restriction, an open lifecycle blocks falling back to trader_positions.
	at.config.StrategyConfig.StrategyType = "ai_trading"
	at.config.StrategyConfig.GridConfig = nil
	at.selfOpenedMutex.Lock()
	at.selfOpenedPositions = nil
	at.selfOpenedMutex.Unlock()
	require.NoError(t, st.GormDB().Model(&store.PositionLifecycle{}).Where("id = ?", updated.ID).
		Updates(map[string]any{"manager_trader_id": "", "origin": store.LifecycleOriginExternal}).Error)
	assert.False(t, at.isOwnPosition("BTC_USDT", "long"), "must not fall back to trader_positions when an open lifecycle exists")
}

func TestHandoverMarkUsableRejectsFutureMarkTime(t *testing.T) {
	now := time.Now().UnixMilli()
	assert.False(t, handoverMarkUsable(50100, now+1, now))
}
