package manager

import (
	"fmt"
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
	assert.Equal(t, 3, summary.AlertCount, "P1/AC-02: stopped traders with unverified position snapshots surface warnings alongside the running alert")
	assert.InDelta(t, 1650.0, summary.TotalEquity, 1e-9)
	assert.InDelta(t, 0.0, summary.TotalPnL, 1e-9, "deposits/snapshot deltas are not trader contribution")
	require.NotNil(t, summary.TraderContribution.Net)
	assert.Equal(t, "0", *summary.TraderContribution.Net)
	assert.Equal(t, "known_zero", summary.TraderContribution.State)

	assert.Equal(t, "t-a-running", summary.Traders[0].TraderID)
	assert.Equal(t, "t-a-stopped", summary.Traders[1].TraderID)
	assert.Equal(t, "t-a-cold", summary.Traders[2].TraderID)

	run := summary.Traders[0]
	assert.True(t, run.IsRunning)
	assert.Equal(t, "Trend Alpha", run.StrategyName)
	require.NotNil(t, run.Net)
	assert.Equal(t, "0", *run.Net)
	assert.Equal(t, "known_zero", run.State)
	assert.True(t, run.Complete)
	assert.Equal(t, 3, run.PositionCount)
	assert.True(t, run.SafeMode)
	assert.Equal(t, "AI failed 3 consecutive times", run.SafeModeReason)
	assert.Equal(t, "critical", run.ProtectionAlertLevel)
	assert.Equal(t, "ETHUSDT protection missing", run.ProtectionAlertMessage)
	assert.True(t, run.OpenBlocked)
	assert.Equal(t, "protection monitor blocked", run.OpenBlockReason)

	stopped := summary.Traders[1]
	assert.False(t, stopped.IsRunning)
	require.NotNil(t, stopped.Net)
	assert.Equal(t, "0", *stopped.Net)
	assert.Equal(t, "known_zero", stopped.State)

	cold := summary.Traders[2]
	require.NotNil(t, cold.Net)
	assert.Equal(t, "0", *cold.Net)
	assert.Equal(t, "known_zero", cold.State)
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
	assert.InDelta(t, 0.0, summary.TotalPnL, 1e-9, "snapshot deltas are not trader contribution")
	assert.True(t, summary.EquityAvailable)
	assert.Equal(t, 2, summary.AccountCount)
	assert.Equal(t, "2/2", summary.AccountCoverage.Coverage)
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

	t.Run("initial balance never anchors contribution totals", func(t *testing.T) {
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
		assert.InDelta(t, 0.0, summary.TotalPnL, 1e-9)
	})

	t.Run("non-positive initial balances do not create profit", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		createWorkspaceTrader(t, st, "t-zero", "ex-fallback", 0, now.Add(-2*time.Hour))
		createWorkspaceTrader(t, st, "t-negative", "ex-fallback", -5, now.Add(-time.Hour))
		saveWorkspaceEquity(t, st, "t-zero", now.Add(-time.Minute), 300, 290)
		saveWorkspaceEquity(t, st, "t-negative", now, 330, 320)

		summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
		require.NoError(t, err)
		assert.Equal(t, 1, summary.AccountCount)
		assert.InDelta(t, 330, summary.TotalEquity, 1e-9)
		assert.InDelta(t, 0, summary.TotalPnL, 1e-9)
	})

	t.Run("tied timestamps resolve by stable snapshot record id", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		createWorkspaceTrader(t, st, "t-a", "ex-tie", 0, now.Add(-2*time.Hour))
		createWorkspaceTrader(t, st, "t-b", "ex-tie", 0, now.Add(-time.Hour))
		saveWorkspaceEquity(t, st, "t-a", now, 100, 90)
		saveWorkspaceEquity(t, st, "t-b", now, 130, 120)

		for i := 0; i < 3; i++ {
			summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
			require.NoError(t, err)
			assert.Equal(t, 1, summary.AccountCount)
			assert.InDelta(t, 130, summary.TotalEquity, 1e-9, "latest tie goes to the newer snapshot record")
			assert.InDelta(t, 0, summary.TotalPnL, 1e-9)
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
		assert.True(t, summary.AccountCoverage.ColdStartFallback)
		assert.Equal(t, "0/2", summary.AccountCoverage.Coverage)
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
		assert.Equal(t, "1/3", summary.AccountCoverage.Coverage)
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

func TestSampleWorkspaceSegmentsSpreadsOverLimitAndKeepsEnds(t *testing.T) {
	base := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	segments := make([]WorkspaceContributionSegment, 0, 602)
	for i := 0; i < 600; i++ {
		if i == 10 || i == 550 {
			// Empty segments must not shift non-empty segment indexing.
			segments = append(segments, WorkspaceContributionSegment{
				Start: base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano),
				End:   base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano),
			})
		}
		ts := base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano)
		segments = append(segments, WorkspaceContributionSegment{
			Start: ts,
			End:   ts,
			Points: []WorkspaceContributionPoint{{
				Timestamp: ts,
				Net:       fmt.Sprintf("%d", i),
			}},
		})
	}

	sampled := sampleWorkspaceSegments(segments, WorkspacePointLimit)
	require.Len(t, sampled, len(segments))

	keptIndices := make([]int, 0, WorkspacePointLimit)
	for i, seg := range sampled {
		if len(seg.Points) > 0 {
			keptIndices = append(keptIndices, i)
		}
	}
	require.Len(t, keptIndices, WorkspacePointLimit)
	assert.Equal(t, 0, keptIndices[0], "first non-empty segment must be kept")
	assert.Equal(t, len(segments)-1, keptIndices[len(keptIndices)-1], "last non-empty segment must be kept")
	trailing := 0
	for _, idx := range keptIndices {
		if idx >= WorkspacePointLimit {
			trailing++
		}
	}
	assert.Greater(t, trailing, 50, "trailing segments past 501 must be proportionally preserved")
}

func TestBuildWorkspaceSummary_RunningCountAndSortUseRuntimeStatus(t *testing.T) {
	st := newWorkspaceSummaryTestStore(t)
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)

	seed := []struct {
		id, name, desired, status string
	}{
		{"t-stopped-b", "Alpha Stopped B", store.TraderDesiredStopped, store.TraderRuntimeStopped},
		{"t-stopped-a", "Alpha Stopped A", store.TraderDesiredStopped, store.TraderRuntimeStopped},
		{"t-failed", "Bravo Failed", store.TraderDesiredRunning, store.TraderRuntimeFailed},
		{"t-restricted", "Charlie Restricted", store.TraderDesiredRunning, store.TraderRuntimeRestricted},
		{"t-recovering", "Delta Recovering", store.TraderDesiredRunning, store.TraderRuntimeRecovering},
		{"t-running", "Echo Running", store.TraderDesiredRunning, store.TraderRuntimeRunning},
	}
	for _, tc := range seed {
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: tc.id, UserID: "user-a", Name: tc.name,
			AIModelID: "m1", ExchangeID: "ex1", InitialBalance: 100,
			ScanIntervalMinutes: 3, DesiredState: tc.desired, RuntimeStatus: tc.status,
			CreatedAt: now,
		}))
	}

	// Disagreeing live is_running flags prove RunningCount and sort use RuntimeStatus.
	tm := NewTraderManager()
	tm.SetWorkspaceRuntimeLookup(func(traderID string) (WorkspaceTraderRuntime, bool) {
		switch traderID {
		case "t-running":
			return &stubWorkspaceRuntime{isRunning: false}, true
		case "t-recovering", "t-restricted":
			return &stubWorkspaceRuntime{isRunning: true}, true
		default:
			return nil, false
		}
	})

	summary, err := BuildWorkspaceSummary(st, tm, "user-a")
	require.NoError(t, err)
	assert.Equal(t, 1, summary.RunningCount, "RunningCount must count strictly RuntimeStatus == running")

	gotIDs := make([]string, 0, len(summary.Traders))
	for _, tr := range summary.Traders {
		gotIDs = append(gotIDs, tr.TraderID)
	}
	assert.Equal(t, []string{
		"t-running",
		"t-recovering",
		"t-restricted",
		"t-failed",
		"t-stopped-a",
		"t-stopped-b",
	}, gotIDs, "sort must follow running < recovering < restricted < failed < stopped with name tie-break")
}

func TestBuildWorkspaceSummary_TakenOverManualPositionIsAttributedToTrader(t *testing.T) {
	st := newWorkspaceSummaryTestStore(t)
	now := time.Now().UTC().UnixMilli()
	exID, err := st.Exchange().Create("user-a", "gate", "ex1", true, "k", "s", "", false, "", "", "", "", "", "", 0)
	require.NoError(t, err)
	require.NoError(t, st.Exchange().SetAccountKey("user-a", exID, "acct-takeover", time.Now().UTC()))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-mgr", UserID: "user-a", Name: "Manager",
		AIModelID: "m1", ExchangeID: exID, InitialBalance: 100,
		ScanIntervalMinutes: 3, DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRunning,
	}))

	lcTaken, err := st.PositionManagement().ObservePosition("acct-takeover", "BTCUSDT", "LONG", 1, 100, 105, now, store.LifecycleOriginManual, now, now)
	require.NoError(t, err)
	require.NoError(t, st.PositionManagement().OpenPeriod(&store.PositionManagementPeriod{
		LifecycleID: lcTaken.ID, AccountKey: "acct-takeover", TraderID: "t-mgr", UserID: "user-a",
		StartedAt: now, Origin: store.PeriodStartTakeover, Authorization: "manage",
		MarkPrice: 105, MarkTime: now, MarkQuantity: 1, MarkSource: store.ContributionMarkSourceExchangePositions,
	}))

	lcManual, err := st.PositionManagement().ObservePosition("acct-takeover", "ETHUSDT", "LONG", 2, 200, 210, now, store.LifecycleOriginManual, now, now)
	require.NoError(t, err)
	_, err = st.PositionManagement().SetRestrictionTx(st.GormDB(), lcManual.ID, store.LifecycleRestrictionManualOnly, 0, lcManual.Revision)
	require.NoError(t, err)

	summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
	require.NoError(t, err)
	bySym := map[string]WorkspacePositionSummary{}
	for _, pos := range summary.Positions {
		bySym[pos.Symbol] = pos
	}
	require.Contains(t, bySym, "BTCUSDT")
	assert.Equal(t, "trader", bySym["BTCUSDT"].ManagementStatus)
	assert.False(t, bySym["BTCUSDT"].Manual)
	assert.Equal(t, store.LifecycleOriginManual, bySym["BTCUSDT"].Origin)

	require.Contains(t, bySym, "ETHUSDT")
	assert.Equal(t, "manual", bySym["ETHUSDT"].ManagementStatus)
	assert.True(t, bySym["ETHUSDT"].Manual)
}

func TestBuildWorkspaceSummary_RecoveryAttentionNeeded(t *testing.T) {
	t.Run("clean_stopped_trader_is_false", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: "t-clean", UserID: "user-a", Name: "Clean",
			AIModelID: "m1", ExchangeID: "ex1", DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
		}))
		summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
		require.NoError(t, err)
		assert.False(t, summary.RecoveryAttentionNeeded)
	})

	t.Run("open_version_unverified_conflict_on_stopped_trader_is_true", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: "t-stop", UserID: "user-a", Name: "Stop",
			AIModelID: "m1", ExchangeID: "ex1", DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
		}))
		_, err := st.Recovery().UpsertOpenConflict(&store.RecoveryConflict{
			UserID: "user-a", AccountKey: "acct-1", ConflictKind: store.RecoveryConflictVersionUnverified,
			Reason: "version_unverified", Impact: "acct-1:new_risk", CandidateTraderIDs: []string{"t-stop"},
		})
		require.NoError(t, err)
		summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
		require.NoError(t, err)
		assert.True(t, summary.RecoveryAttentionNeeded)
	})

	t.Run("unfinished_protection_replacement_on_stopped_trader_is_true", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		exID, err := st.Exchange().Create("user-a", "gate", "ex1", true, "k", "s", "", false, "", "", "", "", "", "", 0)
		require.NoError(t, err)
		require.NoError(t, st.Exchange().SetAccountKey("user-a", exID, "acct-pr", time.Now().UTC()))
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: "t-pr", UserID: "user-a", Name: "PR",
			AIModelID: "m1", ExchangeID: exID, DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
		}))
		_, err = st.ProtectionReplacement().CreateOrGetProtectionReplacement(&store.ProtectionReplacement{
			ID: "pr-open", IntentID: "intent-pr-open", AccountKey: "acct-pr", TraderID: "t-pr",
			Symbol: "BTCUSDT", Side: "LONG", Kind: "stop_loss", Stage: store.ProtectionStagePlanned,
		})
		require.NoError(t, err)
		summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
		require.NoError(t, err)
		assert.True(t, summary.RecoveryAttentionNeeded)
	})

	t.Run("pending_stop_operation_on_stopped_trader_is_true", func(t *testing.T) {
		st := newWorkspaceSummaryTestStore(t)
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: "t-so", UserID: "user-a", Name: "SO",
			AIModelID: "m1", ExchangeID: "ex1", DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
		}))
		_, _, err := st.StopOperation().GetOrCreate(&store.StopOperation{
			ID: "op-pend", UserID: "user-a", TraderID: "t-so", Status: store.StopOperationPending,
		})
		require.NoError(t, err)
		summary, err := BuildWorkspaceSummary(st, NewTraderManager(), "user-a")
		require.NoError(t, err)
		assert.True(t, summary.RecoveryAttentionNeeded)
	})
}
