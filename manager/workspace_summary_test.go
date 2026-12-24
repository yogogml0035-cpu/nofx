package manager

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader/types"
)

type stubWorkspaceRuntime struct {
	isRunning      bool
	safeMode       bool
	safeModeReason string
	health         types.ProtectionMonitorHealth
	snapshots      map[string]types.EffectiveProtectionSnapshot
}

func (s *stubWorkspaceRuntime) GetStatus() map[string]interface{} {
	return map[string]interface{}{"is_running": s.isRunning}
}

func (s *stubWorkspaceRuntime) IsSafeMode() (bool, string) {
	return s.safeMode, s.safeModeReason
}

func (s *stubWorkspaceRuntime) ProtectionMonitorHealth() types.ProtectionMonitorHealth {
	return s.health
}

func (s *stubWorkspaceRuntime) EffectiveProtectionSnapshots() map[string]types.EffectiveProtectionSnapshot {
	return s.snapshots
}

func newWorkspaceSummaryTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "workspace.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestBuildWorkspaceSummary_IsolatesUsersAndAggregatesSnapshotsAndRuntime(t *testing.T) {
	st := newWorkspaceSummaryTestStore(t)
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)

	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-a1", UserID: "user-a", Name: "Trend Alpha", Config: "{}",
	}))
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-b1", UserID: "user-b", Name: "Secret B", Config: "{}",
	}))

	// User A: stopped trader with snapshot (should sort after running trader)
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-a-stopped", UserID: "user-a", Name: "Alpha Stopped",
		AIModelID: "m1", ExchangeID: "ex1", StrategyID: "strat-a1",
		InitialBalance: 0, ScanIntervalMinutes: 5, IsRunning: false,
	}))
	// User A: running trader with snapshot, safe mode, protection alert, and open positions
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-a-running", UserID: "user-a", Name: "Zeta Running",
		AIModelID: "m2", ExchangeID: "ex2", StrategyID: "strat-a1",
		InitialBalance: 1000, ScanIntervalMinutes: 3, IsRunning: true, ShowInCompetition: false,
	}))
	// User A: cold-start trader with NO equity snapshot yet
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-a-cold", UserID: "user-a", Name: "Beta Cold",
		AIModelID: "m1", ExchangeID: "ex1", StrategyID: "",
		InitialBalance: 500, ScanIntervalMinutes: 3, IsRunning: false,
	}))
	// User B: must never appear in User A's summary
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-b-other", UserID: "user-b", Name: "User B Trader",
		AIModelID: "mb", ExchangeID: "exb", StrategyID: "strat-b1",
		InitialBalance: 9000, ScanIntervalMinutes: 3, IsRunning: true,
	}))

	// Equity snapshots (using InitialBalance for t-a-running, falling back to Balance for t-a-stopped)
	require.NoError(t, st.Equity().Save(&store.EquitySnapshot{
		TraderID: "t-a-running", Timestamp: now.Add(-10 * time.Minute),
		TotalEquity: 1050, Balance: 1000, UnrealizedPnL: 50, PositionCount: 1, MarginUsedPct: 12.5,
	}))
	require.NoError(t, st.Equity().Save(&store.EquitySnapshot{
		TraderID: "t-a-running", Timestamp: now,
		TotalEquity: 1200, Balance: 1100, UnrealizedPnL: 100, PositionCount: 2, MarginUsedPct: 25.0,
	}))
	require.NoError(t, st.Equity().Save(&store.EquitySnapshot{
		TraderID: "t-a-stopped", Timestamp: now.Add(-time.Minute),
		TotalEquity: 450, Balance: 500, UnrealizedPnL: -50, PositionCount: 0, MarginUsedPct: 0,
	}))
	require.NoError(t, st.Equity().Save(&store.EquitySnapshot{
		TraderID: "t-b-other", Timestamp: now,
		TotalEquity: 99999, Balance: 9000, UnrealizedPnL: 90999, PositionCount: 1, MarginUsedPct: 50,
	}))

	// Open positions for User A and User B
	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "t-a-running", ExchangeID: "ex2", ExchangeType: "gate",
		Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.05, EntryPrice: 60000,
		Leverage: 5, EntryTime: now.Add(-2 * time.Hour).UnixMilli(),
		EntryReason: "breakout 1h", Invalidation: "close below 59000",
	}))
	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "t-a-running", ExchangeID: "ex2", ExchangeType: "gate",
		Symbol: "ETHUSDT", Side: "SHORT", Quantity: 1.5, EntryPrice: 3200,
		Leverage: 3, EntryTime: now.Add(-time.Hour).UnixMilli(),
	}))
	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "t-a-running", ExchangeID: "ex2", ExchangeType: "gate",
		Symbol: "DOGEUSDT", Side: "LONG", Quantity: 1000, EntryPrice: 0.2,
		Leverage: 2, EntryTime: now.Add(-30 * time.Minute).UnixMilli(),
	}))
	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "t-b-other", ExchangeID: "exb", ExchangeType: "gate",
		Symbol: "SOLUSDT", Side: "LONG", Quantity: 10, EntryPrice: 150,
		Leverage: 2, EntryTime: now.UnixMilli(),
	}))

	tm := NewTraderManager()
	tm.SetWorkspaceRuntimeLookup(func(traderID string) (WorkspaceTraderRuntime, bool) {
		if traderID == "t-a-running" {
			return &stubWorkspaceRuntime{
				isRunning:      true,
				safeMode:       true,
				safeModeReason: "AI failed 3 consecutive times",
				health: types.ProtectionMonitorHealth{
					State:           "degraded",
					AlertLevel:      "critical",
					AlertMessage:    "ETHUSDT protection missing",
					OpenBlocked:     true,
					OpenBlockReason: "protection monitor blocked",
				},
				snapshots: map[string]types.EffectiveProtectionSnapshot{
					"BTCUSDT_long": {
						Symbol:        "BTCUSDT",
						Side:          "long",
						StopLoss:      59000,
						TakeProfit:    63000,
						Status:        types.ProtectionStatusBothActive,
						CoverageValid: true,
						CapturedAtMs:  now.UnixMilli(),
						StaleAfterMs:  types.DefaultProtectionStaleAfterMs,
					},
					"ETHUSDT_short": {
						Symbol:        "ETHUSDT",
						Side:          "short",
						Status:        types.ProtectionStatusUnreadable,
						CoverageValid: false,
						Reason:        "exchange trigger-order read timeout",
						CapturedAtMs:  now.Add(-2 * time.Minute).UnixMilli(),
						StaleAfterMs:  types.DefaultProtectionStaleAfterMs,
					},
				},
			}, true
		}
		return nil, false
	})

	summary, err := BuildWorkspaceSummary(st, tm, "user-a")
	require.NoError(t, err)
	require.NotNil(t, summary)

	// User isolation & aggregates
	require.Len(t, summary.Traders, 3)
	assert.Equal(t, 1, summary.RunningCount)
	assert.Equal(t, 3, summary.TotalPositions)
	assert.Equal(t, 1, summary.AlertCount)
	assert.InDelta(t, 1650.0, summary.TotalEquity, 1e-9) // 1200 + 450 (cold start excluded)
	assert.InDelta(t, 150.0, summary.TotalPnL, 1e-9)     // (1200-1000) + (450-500) = 200 - 50

	// Ordering: running first, then stopped sorted by name ("Alpha Stopped" before "Beta Cold")
	assert.Equal(t, "t-a-running", summary.Traders[0].TraderID)
	assert.Equal(t, "t-a-stopped", summary.Traders[1].TraderID)
	assert.Equal(t, "t-a-cold", summary.Traders[2].TraderID)

	// Running trader details
	run := summary.Traders[0]
	assert.True(t, run.IsRunning)
	assert.Equal(t, "Trend Alpha", run.StrategyName)
	assert.True(t, run.SnapshotAvailable)
	require.NotNil(t, run.TotalEquity)
	assert.InDelta(t, 1200.0, *run.TotalEquity, 1e-9)
	require.NotNil(t, run.TotalPnL)
	assert.InDelta(t, 200.0, *run.TotalPnL, 1e-9)
	require.NotNil(t, run.TotalPnLPct)
	assert.InDelta(t, 20.0, *run.TotalPnLPct, 1e-9)
	require.NotNil(t, run.MarginUsedPct)
	assert.InDelta(t, 25.0, *run.MarginUsedPct, 1e-9)
	require.NotNil(t, run.LastUpdatedAt)
	assert.True(t, run.LastUpdatedAt.Equal(now))
	assert.Equal(t, 3, run.PositionCount)
	assert.True(t, run.SafeMode)
	assert.Equal(t, "AI failed 3 consecutive times", run.SafeModeReason)
	assert.Equal(t, "critical", run.ProtectionAlertLevel)
	assert.Equal(t, "ETHUSDT protection missing", run.ProtectionAlertMessage)
	assert.True(t, run.OpenBlocked)
	assert.Equal(t, "protection monitor blocked", run.OpenBlockReason)

	// Stopped trader fallback to eq.Balance when InitialBalance == 0
	stopped := summary.Traders[1]
	assert.False(t, stopped.IsRunning)
	assert.True(t, stopped.SnapshotAvailable)
	require.NotNil(t, stopped.TotalPnL)
	assert.InDelta(t, -50.0, *stopped.TotalPnL, 1e-9)
	require.NotNil(t, stopped.TotalPnLPct)
	assert.InDelta(t, -10.0, *stopped.TotalPnLPct, 1e-9)

	// Cold-start trader has nullable snapshot fields
	cold := summary.Traders[2]
	assert.False(t, cold.SnapshotAvailable)
	assert.Nil(t, cold.TotalEquity)
	assert.Nil(t, cold.TotalPnL)
	assert.Nil(t, cold.TotalPnLPct)
	assert.Nil(t, cold.MarginUsedPct)
	assert.Nil(t, cold.LastUpdatedAt)
	assert.Equal(t, 0, cold.PositionCount)

	// Positions enriched with EffectiveProtectionSnapshots and default not_captured
	require.Len(t, summary.Positions, 3)
	bySym := map[string]WorkspacePositionSummary{}
	for _, p := range summary.Positions {
		bySym[p.Symbol] = p
	}
	btc := bySym["BTCUSDT"]
	assert.Equal(t, "t-a-running", btc.TraderID)
	assert.Equal(t, "Zeta Running", btc.TraderName)
	assert.Equal(t, "long", btc.Side)
	assert.Equal(t, string(types.ProtectionStatusBothActive), btc.ProtectionStatus)
	assert.True(t, btc.ProtectionCoverageValid)
	assert.Equal(t, now.UnixMilli(), btc.ProtectionCapturedAtMs)
	assert.Equal(t, types.DefaultProtectionStaleAfterMs, btc.ProtectionStaleAfterMs)
	assert.Empty(t, btc.ProtectionReason)
	assert.InDelta(t, 59000.0, btc.StopLoss, 1e-9)
	assert.InDelta(t, 63000.0, btc.TakeProfit, 1e-9)
	assert.Equal(t, "breakout 1h", btc.EntryReason)
	assert.Equal(t, "close below 59000", btc.Invalidation)

	eth := bySym["ETHUSDT"]
	assert.Equal(t, "short", eth.Side)
	assert.Equal(t, string(types.ProtectionStatusUnreadable), eth.ProtectionStatus)
	assert.False(t, eth.ProtectionCoverageValid)
	assert.Equal(t, now.Add(-2*time.Minute).UnixMilli(), eth.ProtectionCapturedAtMs)
	assert.Equal(t, types.DefaultProtectionStaleAfterMs, eth.ProtectionStaleAfterMs)
	assert.Equal(t, "exchange trigger-order read timeout", eth.ProtectionReason)
	assert.Zero(t, eth.StopLoss)
	assert.Zero(t, eth.TakeProfit)

	doge := bySym["DOGEUSDT"]
	assert.Equal(t, "long", doge.Side)
	assert.Equal(t, string(types.ProtectionStatusNotCaptured), doge.ProtectionStatus)
	assert.False(t, doge.ProtectionCoverageValid)
	assert.Zero(t, doge.ProtectionCapturedAtMs)
	assert.Zero(t, doge.ProtectionStaleAfterMs)
	assert.Empty(t, doge.ProtectionReason)
	assert.Zero(t, doge.StopLoss)
	assert.Zero(t, doge.TakeProfit)
}

func TestBuildWorkspaceSummary_EmptyUserReturnsEmptySlices(t *testing.T) {
	st := newWorkspaceSummaryTestStore(t)
	summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "nobody")
	require.NoError(t, err)
	require.NotNil(t, summary)
	assert.NotNil(t, summary.Traders)
	assert.NotNil(t, summary.Positions)
	assert.Empty(t, summary.Traders)
	assert.Empty(t, summary.Positions)
}
