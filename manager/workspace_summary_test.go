package manager

import (
	"path/filepath"
	"strings"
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

	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-a-stopped", UserID: "user-a", Name: "Alpha Stopped",
		AIModelID: "m1", ExchangeID: "ex1", StrategyID: "strat-a1",
		InitialBalance: 0, ScanIntervalMinutes: 5, IsRunning: false,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-a-running", UserID: "user-a", Name: "Zeta Running",
		AIModelID: "m2", ExchangeID: "ex2", StrategyID: "strat-a1",
		InitialBalance: 1000, ScanIntervalMinutes: 3, IsRunning: true, ShowInCompetition: false,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-a-cold", UserID: "user-a", Name: "Beta Cold",
		AIModelID: "m1", ExchangeID: "ex1", StrategyID: "",
		InitialBalance: 500, ScanIntervalMinutes: 3, IsRunning: false,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-b-other", UserID: "user-b", Name: "User B Trader",
		AIModelID: "mb", ExchangeID: "exb", StrategyID: "strat-b1",
		InitialBalance: 9000, ScanIntervalMinutes: 3, IsRunning: true,
	}))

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

	require.Len(t, summary.Traders, 3)
	assert.Equal(t, 1, summary.RunningCount)
	assert.Equal(t, 3, summary.TotalPositions)
	assert.Equal(t, 1, summary.AlertCount)
	assert.InDelta(t, 1650.0, summary.TotalEquity, 1e-9)
	assert.InDelta(t, 150.0, summary.TotalPnL, 1e-9)

	assert.Equal(t, "t-a-running", summary.Traders[0].TraderID)
	assert.Equal(t, "t-a-stopped", summary.Traders[1].TraderID)
	assert.Equal(t, "t-a-cold", summary.Traders[2].TraderID)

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

	stopped := summary.Traders[1]
	assert.False(t, stopped.IsRunning)
	assert.True(t, stopped.SnapshotAvailable)
	require.NotNil(t, stopped.TotalPnL)
	assert.InDelta(t, -50.0, *stopped.TotalPnL, 1e-9)
	require.NotNil(t, stopped.TotalPnLPct)
	assert.InDelta(t, -10.0, *stopped.TotalPnLPct, 1e-9)

	cold := summary.Traders[2]
	assert.False(t, cold.SnapshotAvailable)
	assert.Nil(t, cold.TotalEquity)
	assert.Nil(t, cold.TotalPnL)
	assert.Nil(t, cold.TotalPnLPct)
	assert.Nil(t, cold.MarginUsedPct)
	assert.Nil(t, cold.LastUpdatedAt)
	assert.Equal(t, 0, cold.PositionCount)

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

func createWorkspaceExchange(t *testing.T, st *store.Store, id, name, accountName string) {
	t.Helper()
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: id, UserID: "user-a", Name: name, AccountName: accountName, Type: "cex",
		ExchangeType: "gate", Enabled: true, APIKey: "k", SecretKey: "s",
	}).Error)
}

func TestBuildWorkspaceSummary_SharedAccountCountsOnceWithStableBaseline(t *testing.T) {
	st := newWorkspaceSummaryTestStore(t)
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)

	createWorkspaceExchange(t, st, "ex-shared", "Gate", "sub-alpha")
	createWorkspaceExchange(t, st, "ex-second", "Bybit", "")

	// The earlier trader carries the lower initial balance that anchors the account baseline.
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-early", UserID: "user-a", Name: "Early",
		AIModelID: "m1", ExchangeID: "ex-shared", InitialBalance: 107.27,
		ScanIntervalMinutes: 5, CreatedAt: now.Add(-2 * time.Hour),
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-late", UserID: "user-a", Name: "Late",
		AIModelID: "m1", ExchangeID: "ex-shared", InitialBalance: 107.49,
		ScanIntervalMinutes: 5, CreatedAt: now.Add(-time.Hour),
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-other", UserID: "user-a", Name: "Other",
		AIModelID: "m1", ExchangeID: "ex-second", InitialBalance: 500,
		ScanIntervalMinutes: 5, CreatedAt: now,
	}))

	require.NoError(t, st.Equity().Save(&store.EquitySnapshot{
		TraderID: "t-early", Timestamp: now.Add(-time.Minute), TotalEquity: 107.49, Balance: 107.40,
	}))
	require.NoError(t, st.Equity().Save(&store.EquitySnapshot{
		TraderID: "t-late", Timestamp: now, TotalEquity: 107.51, Balance: 107.42,
	}))
	require.NoError(t, st.Equity().Save(&store.EquitySnapshot{
		TraderID: "t-other", Timestamp: now, TotalEquity: 500, Balance: 500,
	}))

	// Only the early trader holds a position; a shared account must not duplicate it.
	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "t-early", ExchangeID: "ex-shared", ExchangeType: "gate",
		Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.01, EntryPrice: 60000, Leverage: 5,
		EntryTime: now.Add(-time.Hour).UnixMilli(),
	}))

	summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
	require.NoError(t, err)
	require.NotNil(t, summary)

	assert.InDelta(t, 607.51, summary.TotalEquity, 1e-9, "shared account equity counted once plus the second account")
	assert.InDelta(t, 0.24, summary.TotalPnL, 1e-9, "shared account pnl = 107.51-107.27; second account is flat")
	assert.True(t, summary.EquityAvailable)
	assert.Equal(t, 2, summary.AccountCount)
	assert.Equal(t, 1, summary.TotalPositions)
	require.Len(t, summary.Positions, 1)
	assert.Equal(t, "t-early", summary.Positions[0].TraderID)

	byID := map[string]WorkspaceTraderSummary{}
	for _, tr := range summary.Traders {
		byID[tr.TraderID] = tr
	}
	assert.Equal(t, "Gate（sub-alpha）", byID["t-early"].ExchangeName)
	assert.Equal(t, "Gate（sub-alpha）", byID["t-late"].ExchangeName)
	assert.True(t, byID["t-early"].SharedAccount)
	assert.True(t, byID["t-late"].SharedAccount)
	assert.Equal(t, "Bybit", byID["t-other"].ExchangeName)
	assert.False(t, byID["t-other"].SharedAccount)
}

func createWorkspaceTrader(t *testing.T, st *store.Store, id, exchangeID string, initial float64, createdAt time.Time) {
	t.Helper()
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: id, UserID: "user-a", Name: strings.ToUpper(id), AIModelID: "m1", ExchangeID: exchangeID,
		InitialBalance: initial, ScanIntervalMinutes: 5, CreatedAt: createdAt,
	}))
}

func saveWorkspaceEquity(t *testing.T, st *store.Store, traderID string, at time.Time, equity, balance float64) {
	t.Helper()
	require.NoError(t, st.Equity().Save(&store.EquitySnapshot{
		TraderID: traderID, Timestamp: at, TotalEquity: equity, Balance: balance,
	}))
}

func TestBuildWorkspaceSummary_ColdStartBaselinesTiesAndAccountFallbacks(t *testing.T) {
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)

	t.Run("stopped earliest trader anchors the baseline without a snapshot", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		createWorkspaceTrader(t, st, "t-stopped", "ex-a", 200, now.Add(-2*time.Hour))
		createWorkspaceTrader(t, st, "t-live", "ex-a", 150, now.Add(-time.Hour))
		saveWorkspaceEquity(t, st, "t-live", now, 210, 205)
		createWorkspaceTrader(t, st, "t-anchor", "ex-b", 107.27, now.Add(-2*time.Hour))
		createWorkspaceTrader(t, st, "t-newer", "ex-b", 107.49, now.Add(-time.Hour))
		saveWorkspaceEquity(t, st, "t-newer", now, 107.51, 107.42)

		summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
		require.NoError(t, err)
		assert.True(t, summary.EquityAvailable)
		assert.Equal(t, 2, summary.AccountCount)
		assert.InDelta(t, 317.51, summary.TotalEquity, 1e-9)
		assert.InDelta(t, 10.24, summary.TotalPnL, 1e-9, "210-200 plus 107.51-107.27, not the snapshot owner's own balance")
	})

	t.Run("non-positive initial balances fall back to the earliest snapshot balance", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		createWorkspaceTrader(t, st, "t-zero", "ex-fallback", 0, now.Add(-2*time.Hour))
		createWorkspaceTrader(t, st, "t-negative", "ex-fallback", -5, now.Add(-time.Hour))
		saveWorkspaceEquity(t, st, "t-zero", now.Add(-time.Minute), 300, 290)
		saveWorkspaceEquity(t, st, "t-negative", now, 330, 320)

		summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
		require.NoError(t, err)
		assert.Equal(t, 1, summary.AccountCount)
		assert.InDelta(t, 330, summary.TotalEquity, 1e-9)
		assert.InDelta(t, 40, summary.TotalPnL, 1e-9, "330 minus the earliest snapshot balance 290")
	})

	t.Run("tied timestamps resolve by trader id and stay stable across calls", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		createWorkspaceTrader(t, st, "t-a", "ex-tie", 0, now.Add(-2*time.Hour))
		createWorkspaceTrader(t, st, "t-b", "ex-tie", 0, now.Add(-time.Hour))
		saveWorkspaceEquity(t, st, "t-a", now, 100, 90)
		saveWorkspaceEquity(t, st, "t-b", now, 130, 120)

		for i := 0; i < 3; i++ {
			summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
			require.NoError(t, err)
			assert.Equal(t, 1, summary.AccountCount)
			assert.InDelta(t, 130, summary.TotalEquity, 1e-9, "latest tie goes to the higher trader id")
			assert.InDelta(t, 40, summary.TotalPnL, 1e-9, "earliest tie goes to the lower trader id: 130-90")
		}
	})

	t.Run("all-cold user reports no equity and counts bound accounts", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		createWorkspaceTrader(t, st, "t-1", "ex-1", 100, now)
		createWorkspaceTrader(t, st, "t-2", "ex-1", 100, now)
		createWorkspaceTrader(t, st, "t-3", "ex-2", 100, now)

		summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
		require.NoError(t, err)
		assert.False(t, summary.EquityAvailable)
		assert.Zero(t, summary.TotalEquity)
		assert.Zero(t, summary.TotalPnL)
		assert.Equal(t, 2, summary.AccountCount, "falls back to the number of bound accounts")
	})

	t.Run("partial cold start counts only snapshotted accounts", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		createWorkspaceTrader(t, st, "t-live", "ex-1", 1000, now.Add(-3*time.Hour))
		saveWorkspaceEquity(t, st, "t-live", now, 1000, 1000)
		createWorkspaceTrader(t, st, "t-cold", "ex-2", 500, now.Add(-2*time.Hour))
		createWorkspaceTrader(t, st, "t-cold-shared-1", "ex-3", 500, now.Add(-time.Hour))
		createWorkspaceTrader(t, st, "t-cold-shared-2", "ex-3", 500, now)

		summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
		require.NoError(t, err)
		assert.True(t, summary.EquityAvailable)
		assert.Equal(t, 1, summary.AccountCount)
		assert.InDelta(t, 1000, summary.TotalEquity, 1e-9)
		assert.Zero(t, summary.TotalPnL)
	})

	t.Run("traders without an exchange id keep separate buckets", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		createWorkspaceTrader(t, st, "t-x", "", 0, now.Add(-2*time.Hour))
		createWorkspaceTrader(t, st, "t-y", "", 0, now.Add(-time.Hour))
		saveWorkspaceEquity(t, st, "t-x", now, 100, 100)
		saveWorkspaceEquity(t, st, "t-y", now, 50, 50)

		summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
		require.NoError(t, err)
		assert.Equal(t, 2, summary.AccountCount)
		assert.InDelta(t, 150, summary.TotalEquity, 1e-9, "two exchange-less traders are never merged")
		for _, tr := range summary.Traders {
			assert.Equal(t, "未知账户", tr.ExchangeName)
			assert.False(t, tr.SharedAccount)
		}
	})

	t.Run("missing or unnamed exchange rows fall back to the exchange id", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		createWorkspaceExchange(t, st, "ex-blank", "", "")
		createWorkspaceTrader(t, st, "t-blank", "ex-blank", 0, now)
		createWorkspaceTrader(t, st, "t-gone", "ex-gone", 0, now)
		saveWorkspaceEquity(t, st, "t-blank", now, 10, 10)
		saveWorkspaceEquity(t, st, "t-gone", now, 20, 20)

		summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
		require.NoError(t, err)
		byID := map[string]WorkspaceTraderSummary{}
		for _, tr := range summary.Traders {
			byID[tr.TraderID] = tr
		}
		assert.Equal(t, "ex-blank", byID["t-blank"].ExchangeName)
		assert.Equal(t, "ex-gone", byID["t-gone"].ExchangeName)
		assert.False(t, byID["t-gone"].SharedAccount)
	})
}
