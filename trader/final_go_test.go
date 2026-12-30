package trader

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestIsOwnPositionFailsClosedOnUnassignedOpenLifecycle(t *testing.T) {
	nowMs := time.Now().UTC().UnixMilli()
	st := newRiskTestStore(t, &store.TraderPosition{
		Symbol: "DOGEUSDT", Side: "LONG", Quantity: 10, EntryPrice: 100, Leverage: 10,
	})
	require.NoError(t, st.GormDB().Create(&store.PositionLifecycle{
		ID: "lc-unassigned", AccountKey: "acct-trader-risk-1",
		Contract: "DOGEUSDT", Side: "LONG", StartAt: nowMs - 1000,
		Quantity: 10, EntryPrice: 100, ManagerTraderID: "",
	}).Error)

	stub := &riskStub{}
	at := newRiskTestTrader(t, stub)
	at.store = st
	at.strategyType = "grid_trading"
	at.config.StrategyConfig = &store.StrategyConfig{GridConfig: &store.GridStrategyConfig{Symbol: "DOGEUSDT"}}
	at.markSelfOpened("DOGEUSDT", "long")

	assert.False(t, at.isOwnPosition("DOGEUSDT", "long"),
		"open lifecycle with empty ManagerTraderID and no managed period must fail closed even for grid/self-opened positions")

	// Also fail closed when ManagedLifecycle errors (table dropped).
	require.NoError(t, st.GormDB().Migrator().DropTable(&store.PositionManagementPeriod{}))
	assert.False(t, at.isOwnPosition("DOGEUSDT", "long"),
		"ManagedLifecycle error must fail closed instead of falling through to grid/self-opened")
}

func TestRunRespectsStopRequestedBeforeEntryAndAllowsFreshStart(t *testing.T) {
	at := &AutoTrader{
		id:                    "trader-start-stop-race",
		name:                  "trader-start-stop-race",
		config:                AutoTraderConfig{ScanInterval: 3 * time.Minute},
		stopUntil:             time.Now().Add(time.Hour),
		positionFirstSeenTime: map[string]int64{},
		peakPnLCache:          map[string]float64{},
		lastResetTime:         time.Now(),
	}

	// Simulate startTrackedTrader preparing start, then Stop() arriving before goroutine enters Run().
	at.PrepareStart()
	at.Stop()

	require.NoError(t, at.Run())
	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	assert.False(t, running, "Run must not overwrite stopRequested=true set before Run entered")

	// A subsequent explicit fresh start on the same instance clears stopRequested and runs.
	at.PrepareStart()
	done := make(chan error, 1)
	go func() {
		done <- at.Run()
	}()
	require.Eventually(t, func() bool {
		at.isRunningMutex.RLock()
		defer at.isRunningMutex.RUnlock()
		return at.isRunning
	}, time.Second, 5*time.Millisecond, "fresh PrepareStart followed by Run must enter running state")

	at.Stop()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit after Stop")
	}
}
