package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/manager"
	"nofx/market"
	"nofx/mcp"
	"nofx/store"
	"nofx/trader/types"
)

type stubAgentWorkspaceRuntime struct {
	isRunning      bool
	safeMode       bool
	safeModeReason string
	health         types.ProtectionMonitorHealth
	snapshots      map[string]types.EffectiveProtectionSnapshot
	onCall         func()
}

func (s *stubAgentWorkspaceRuntime) GetStatus() map[string]interface{} {
	if s.onCall != nil {
		s.onCall()
	}
	return map[string]interface{}{"is_running": s.isRunning}
}

func (s *stubAgentWorkspaceRuntime) IsSafeMode() (bool, string) {
	return s.safeMode, s.safeModeReason
}

func (s *stubAgentWorkspaceRuntime) ProtectionMonitorHealth() types.ProtectionMonitorHealth {
	return s.health
}

func (s *stubAgentWorkspaceRuntime) EffectiveProtectionSnapshots() map[string]types.EffectiveProtectionSnapshot {
	return s.snapshots
}

func TestToolGetWorkspaceSummaryZeroRESTAndUserIsolation(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	require.NoError(t, st.Trader().Create(&store.Trader{
		ID:                  "trader-a2",
		UserID:              "user-a",
		Name:                "Beta Stopped",
		AIModelID:           "model-a1",
		ExchangeID:          "ex-a1",
		StrategyID:          "strat-default",
		InitialBalance:      500,
		ScanIntervalMinutes: 5,
		IsRunning:           false,
	}))
	require.NoError(t, st.Equity().Save(&store.EquitySnapshot{
		TraderID: "trader-a1", Timestamp: now,
		TotalEquity: 1250, Balance: 1100, UnrealizedPnL: 150, PositionCount: 1, MarginUsedPct: 18,
	}))
	require.NoError(t, st.Equity().Save(&store.EquitySnapshot{
		TraderID: "trader-b1", Timestamp: now,
		TotalEquity: 99999, Balance: 5000, UnrealizedPnL: 94999, PositionCount: 1, MarginUsedPct: 40,
	}))
	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "trader-a1", ExchangeID: "ex-a1", ExchangeType: "gate",
		Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.02, EntryPrice: 60000,
		Leverage: 5, EntryTime: now.Add(-time.Hour).UnixMilli(),
		EntryReason: "1h breakout",
	}))
	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "trader-b1", ExchangeID: "ex-b1", ExchangeType: "gate",
		Symbol: "DOGEUSDT", Side: "SHORT", Quantity: 1000, EntryPrice: 0.2,
		Leverage: 3, EntryTime: now.UnixMilli(),
	}))

	// Guarantee zero live exchange REST calls: fail if assistantGetTicker is ever touched.
	prevTicker := assistantGetTicker
	t.Cleanup(func() { assistantGetTicker = prevTicker })
	var restCalls atomic.Int32
	assistantGetTicker = func(symbol string) (marketTicker market.GateTicker, err error) {
		restCalls.Add(1)
		t.Fatalf("get_workspace_summary must not make live exchange REST calls (symbol=%s)", symbol)
		return marketTicker, nil
	}

	tm := manager.NewTraderManager()
	tm.SetWorkspaceRuntimeLookup(func(traderID string) (manager.WorkspaceTraderRuntime, bool) {
		if traderID == "trader-a1" {
			return &stubAgentWorkspaceRuntime{
				isRunning:      true,
				safeMode:       true,
				safeModeReason: "AI failed 3 times",
				health: types.ProtectionMonitorHealth{
					State:           "degraded",
					AlertLevel:      "critical",
					AlertMessage:    "protection check degraded",
					OpenBlocked:     true,
					OpenBlockReason: "protection monitor blocked",
				},
				snapshots: map[string]types.EffectiveProtectionSnapshot{
					"BTCUSDT_long": {
						Symbol:     "BTCUSDT",
						Side:       "long",
						StopLoss:   58500,
						TakeProfit: 63500,
						Status:     types.ProtectionStatusBothActive,
					},
				},
			}, true
		}
		return nil, false
	})

	assert.Contains(t, toolNamesForTest(agentTools()), "get_workspace_summary")
	assert.True(t, isReadOnlyAgentTool("get_workspace_summary"))

	a := New(tm, st, DefaultConfig(), slog.Default())
	raw := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("c-ws", "get_workspace_summary", `{}`))

	var summary manager.WorkspaceSummary
	require.NoError(t, json.Unmarshal([]byte(raw), &summary), "raw=%s", raw)
	assert.Equal(t, int32(0), restCalls.Load())
	assert.Equal(t, 1, summary.RunningCount)
	assert.Equal(t, 1, summary.TotalPositions)
	assert.Equal(t, 1, summary.AlertCount)
	assert.InDelta(t, 1250.0, summary.TotalEquity, 1e-9)
	require.Len(t, summary.Traders, 2)
	assert.Equal(t, "trader-a1", summary.Traders[0].TraderID)
	assert.Equal(t, "Alpha Runner", summary.Traders[0].TraderName)
	assert.True(t, summary.Traders[0].OpenBlocked)
	assert.True(t, summary.Traders[0].SafeMode)
	assert.Equal(t, "trader-a2", summary.Traders[1].TraderID)

	// User B's trader and position must never appear.
	assert.NotContains(t, raw, "trader-b1")
	assert.NotContains(t, raw, "User B Secret Trader")
	assert.NotContains(t, raw, "DOGEUSDT")

	// Also verify invalid JSON args are rejected cleanly.
	errRaw := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("c-bad", "get_workspace_summary", `{bad`))
	assert.Contains(t, errRaw, `"error"`)
}

func TestToolGetTraderProtectionStatusHealthSnapshotsFocusFallbackAndOwnership(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)
	now := time.Date(2026, 12, 24, 10, 30, 0, 0, time.UTC)

	require.NoError(t, st.Trader().Create(&store.Trader{
		ID:                  "trader-a-offline",
		UserID:              "user-a",
		Name:                "Offline Trader",
		AIModelID:           "model-a1",
		ExchangeID:          "ex-a1",
		StrategyID:          "strat-a1",
		InitialBalance:      500,
		ScanIntervalMinutes: 5,
		IsRunning:           false,
		LastStopReason:      store.TraderStopReasonManual,
	}))

	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "trader-a1", ExchangeID: "ex-a1", ExchangeType: "gate",
		Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.03, EntryPrice: 61000,
		Leverage: 5, EntryTime: now.Add(-30 * time.Minute).UnixMilli(),
	}))
	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "trader-a1", ExchangeID: "ex-a1", ExchangeType: "gate",
		Symbol: "ETHUSDT", Side: "SHORT", Quantity: 1.0, EntryPrice: 3100,
		Leverage: 3, EntryTime: now.Add(-10 * time.Minute).UnixMilli(),
	}))
	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "trader-a-offline", ExchangeID: "ex-a1", ExchangeType: "gate",
		Symbol: "SOLUSDT", Side: "LONG", Quantity: 2.0, EntryPrice: 150,
		Leverage: 2, EntryTime: now.Add(-2 * time.Hour).UnixMilli(),
	}))

	assert.Contains(t, toolNamesForTest(agentTools()), "get_trader_protection_status")
	assert.True(t, isReadOnlyAgentTool("get_trader_protection_status"))

	tm := manager.NewTraderManager()
	tm.SetWorkspaceRuntimeLookup(func(traderID string) (manager.WorkspaceTraderRuntime, bool) {
		if traderID == "trader-a1" {
			return &stubAgentWorkspaceRuntime{
				isRunning:      true,
				safeMode:       true,
				safeModeReason: "AI timeout 3 consecutive cycles",
				health: types.ProtectionMonitorHealth{
					State:                 "degraded",
					WSState:               "reconnecting",
					ReconcileIntervalMs:   30000,
					LastReconcileAtMs:     now.UnixMilli(),
					LastReconcileError:    "exchange read timeout",
					ConsecutiveReadErrors: 2,
					OpenBlocked:           true,
					OpenBlockReason:       "missing stop-loss incident latched",
					AlertLevel:            "critical",
					AlertMessage:          "ETHUSDT short has no stop-loss",
				},
				snapshots: map[string]types.EffectiveProtectionSnapshot{
					"BTCUSDT_long": {
						Symbol:            "BTCUSDT",
						Side:              "long",
						StopLoss:          59500,
						TakeProfit:        64000,
						StopLossOrderID:   "sl-btc-1",
						TakeProfitOrderID: "tp-btc-1",
						Status:            types.ProtectionStatusBothActive,
						CoverageValid:     true,
						CapturedAtMs:      now.UnixMilli(),
						StaleAfterMs:      90000,
					},
				},
			}, true
		}
		return nil, false
	})
	a := New(tm, st, DefaultConfig(), slog.Default())

	t.Run("focus fallback returns running protection health, safe_mode, open_blocked, and snapshots", func(t *testing.T) {
		ctx := ensureSanitizedWorkspaceContext(
			WithWorkspaceContext(context.Background(), &WorkspaceContext{
				ViewMode: "trader",
				TraderID: "trader-a1",
			}),
			st,
			"user-a",
		)
		raw := a.handleToolCall(ctx, "user-a", 1, "zh", toolCall("c-prot-1", "get_trader_protection_status", `{}`))

		var resp struct {
			TraderID          string                        `json:"trader_id"`
			TraderName        string                        `json:"trader_name"`
			IsRunning         bool                          `json:"is_running"`
			RuntimeLoaded     bool                          `json:"runtime_loaded"`
			SafeMode          bool                          `json:"safe_mode"`
			SafeModeReason    string                        `json:"safe_mode_reason"`
			OpenBlocked       bool                          `json:"open_blocked"`
			OpenBlockReason   string                        `json:"open_block_reason"`
			ProtectionMonitor types.ProtectionMonitorHealth `json:"protection_monitor"`
			OpenPositionCount int                           `json:"open_position_count"`
			Positions         []struct {
				Symbol           string  `json:"symbol"`
				Side             string  `json:"side"`
				ProtectionStatus string  `json:"protection_status"`
				StopLoss         float64 `json:"stop_loss"`
				TakeProfit       float64 `json:"take_profit"`
				StopLossOrderID  string  `json:"stop_loss_order_id"`
				CoverageValid    bool    `json:"coverage_valid"`
			} `json:"positions"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &resp), "raw=%s", raw)
		assert.Equal(t, "trader-a1", resp.TraderID)
		assert.Equal(t, "Alpha Runner", resp.TraderName)
		assert.True(t, resp.IsRunning)
		assert.True(t, resp.RuntimeLoaded)
		assert.True(t, resp.SafeMode)
		assert.Equal(t, "AI timeout 3 consecutive cycles", resp.SafeModeReason)
		assert.True(t, resp.OpenBlocked)
		assert.Equal(t, "missing stop-loss incident latched", resp.OpenBlockReason)
		assert.Equal(t, "degraded", resp.ProtectionMonitor.State)
		assert.Equal(t, "reconnecting", resp.ProtectionMonitor.WSState)
		assert.Equal(t, "critical", resp.ProtectionMonitor.AlertLevel)
		assert.Equal(t, 2, resp.OpenPositionCount)
		require.Len(t, resp.Positions, 2)

		bySym := map[string]struct {
			status string
			sl     float64
			tp     float64
			slID   string
			cov    bool
		}{}
		for _, p := range resp.Positions {
			bySym[p.Symbol] = struct {
				status string
				sl     float64
				tp     float64
				slID   string
				cov    bool
			}{p.ProtectionStatus, p.StopLoss, p.TakeProfit, p.StopLossOrderID, p.CoverageValid}
		}
		assert.Equal(t, string(types.ProtectionStatusBothActive), bySym["BTCUSDT"].status)
		assert.InDelta(t, 59500.0, bySym["BTCUSDT"].sl, 1e-9)
		assert.InDelta(t, 64000.0, bySym["BTCUSDT"].tp, 1e-9)
		assert.Equal(t, "sl-btc-1", bySym["BTCUSDT"].slID)
		assert.True(t, bySym["BTCUSDT"].cov)
		assert.Equal(t, string(types.ProtectionStatusNotCaptured), bySym["ETHUSDT"].status)
	})

	t.Run("offline trader surfaces cold-start protection state and DB positions", func(t *testing.T) {
		raw := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("c-prot-2", "get_trader_protection_status", `{"trader_id":"trader-a-offline"}`))
		var resp map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &resp), "raw=%s", raw)
		assert.Equal(t, "trader-a-offline", resp["trader_id"])
		assert.Equal(t, false, resp["runtime_loaded"])
		assert.Equal(t, false, resp["is_running"])
		assert.Equal(t, store.TraderStopReasonManual, resp["last_stop_reason"])
		assert.Contains(t, raw, "SOLUSDT")
		assert.Contains(t, raw, string(types.ProtectionStatusNotCaptured))
	})

	t.Run("ambiguous multi-trader without focus returns validation error", func(t *testing.T) {
		raw := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("c-prot-amb", "get_trader_protection_status", `{}`))
		assert.Contains(t, raw, `"error"`)
		assert.Contains(t, raw, "multiple traders")
	})

	t.Run("single trader user falls back cleanly when trader_id omitted", func(t *testing.T) {
		raw := a.handleToolCall(context.Background(), "user-b", 2, "en", toolCall("c-prot-b", "get_trader_protection_status", `{}`))
		assert.Contains(t, raw, `"trader_id":"trader-b1"`)
		assert.NotContains(t, raw, `"error"`)
	})

	t.Run("unauthorized trader_id is rejected deterministically", func(t *testing.T) {
		raw := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("c-prot-unauth", "get_trader_protection_status", `{"trader_id":"trader-b1"}`))
		assert.Contains(t, raw, `"error"`)
		assert.Contains(t, raw, "not found for current user")
		assert.NotContains(t, raw, "User B Secret Trader")
	})
}

func TestToolGetTraderMemoryActiveWatchpointsFilteringValidationAndOwnership(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)
	nowMs := time.Now().UTC().UnixMilli()

	require.NoError(t, st.TraderMemory().Upsert(&store.TraderMemory{
		TraderID:          "trader-a1",
		Symbol:            "BTCUSDT",
		Thesis:            "Wait for 15m close above 65000 resistance",
		KeyLevels:         "support 63200 / resistance 65000",
		TriggerCond:       "15m close > 65000 with volume",
		InvalidationCond:  "close below 62800",
		Bias:              "long",
		SetupType:         "breakout",
		WatchAbove:        65000,
		WatchBelow:        62800,
		WatchZoneLow:      63500,
		WatchZoneHigh:     64100,
		ConfirmTimeframe:  "15m",
		InvalidateAbove:   69000,
		InvalidateBelow:   62800,
		PlannedEntry:      65050,
		PlannedSL:         63800,
		PlannedTP:         68200,
		PlannedLeverage:   5,
		LastTriggeredAtMs: nowMs - 60_000,
		TriggerCount:      2,
		Status:            store.MemoryStatusActive,
		ExpiresAtMs:       nowMs + 3_600_000,
	}))
	require.NoError(t, st.TraderMemory().Upsert(&store.TraderMemory{
		TraderID:    "trader-a1",
		Symbol:      "ETHUSDT",
		Thesis:      "Range fade near 3300",
		Bias:        "short",
		SetupType:   "range_fade",
		WatchAbove:  3300,
		Status:      store.MemoryStatusActive,
		ExpiresAtMs: nowMs + 3_600_000,
	}))
	// Expired memory must be excluded.
	require.NoError(t, st.TraderMemory().Upsert(&store.TraderMemory{
		TraderID:    "trader-a1",
		Symbol:      "SOLUSDT",
		Thesis:      "Expired old thesis",
		Status:      store.MemoryStatusActive,
		ExpiresAtMs: nowMs - 10_000,
	}))
	// User B's memory must never leak to User A.
	require.NoError(t, st.TraderMemory().Upsert(&store.TraderMemory{
		TraderID:    "trader-b1",
		Symbol:      "BTCUSDT",
		Thesis:      "User B private watchpoint thesis",
		Status:      store.MemoryStatusActive,
		ExpiresAtMs: nowMs + 3_600_000,
	}))

	assert.Contains(t, toolNamesForTest(agentTools()), "get_trader_memory")
	assert.True(t, isReadOnlyAgentTool("get_trader_memory"))

	a := New(nil, st, DefaultConfig(), slog.Default())
	focusCtx := ensureSanitizedWorkspaceContext(
		WithWorkspaceContext(context.Background(), &WorkspaceContext{
			ViewMode: "trader",
			TraderID: "trader-a1",
		}),
		st,
		"user-a",
	)

	t.Run("focus fallback returns active cross-cycle memories and watchpoints excluding expired", func(t *testing.T) {
		raw := a.handleToolCall(focusCtx, "user-a", 1, "zh", toolCall("c-mem-1", "get_trader_memory", `{}`))
		var resp struct {
			TraderID   string `json:"trader_id"`
			TraderName string `json:"trader_name"`
			Count      int    `json:"count"`
			Memories   []struct {
				Symbol            string  `json:"symbol"`
				Thesis            string  `json:"thesis"`
				KeyLevels         string  `json:"key_levels"`
				TriggerCond       string  `json:"trigger_cond"`
				InvalidationCond  string  `json:"invalidation_cond"`
				Bias              string  `json:"bias"`
				SetupType         string  `json:"setup_type"`
				WatchAbove        float64 `json:"watch_above"`
				WatchBelow        float64 `json:"watch_below"`
				WatchZoneLow      float64 `json:"watch_zone_low"`
				WatchZoneHigh     float64 `json:"watch_zone_high"`
				ConfirmTimeframe  string  `json:"confirm_timeframe"`
				InvalidateAbove   float64 `json:"invalidate_above"`
				InvalidateBelow   float64 `json:"invalidate_below"`
				PlannedEntry      float64 `json:"planned_entry"`
				PlannedSL         float64 `json:"planned_sl"`
				PlannedTP         float64 `json:"planned_tp"`
				PlannedLeverage   int     `json:"planned_leverage"`
				TriggerCount      int     `json:"trigger_count"`
				LastTriggeredAtMs int64   `json:"last_triggered_at_ms"`
				Status            string  `json:"status"`
				ExpiresAtMs       int64   `json:"expires_at_ms"`
			} `json:"memories"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &resp), "raw=%s", raw)
		assert.Equal(t, "trader-a1", resp.TraderID)
		assert.Equal(t, "Alpha Runner", resp.TraderName)
		assert.Equal(t, 2, resp.Count)
		require.Len(t, resp.Memories, 2)
		assert.NotContains(t, raw, "Expired old thesis")
		assert.NotContains(t, raw, "User B private watchpoint thesis")

		var foundBTC bool
		for _, m := range resp.Memories {
			if m.Symbol == "BTCUSDT" {
				foundBTC = true
				assert.Equal(t, "Wait for 15m close above 65000 resistance", m.Thesis)
				assert.Equal(t, "support 63200 / resistance 65000", m.KeyLevels)
				assert.Equal(t, "15m close > 65000 with volume", m.TriggerCond)
				assert.Equal(t, "close below 62800", m.InvalidationCond)
				assert.Equal(t, "long", m.Bias)
				assert.Equal(t, "breakout", m.SetupType)
				assert.InDelta(t, 65000.0, m.WatchAbove, 1e-9)
				assert.InDelta(t, 62800.0, m.WatchBelow, 1e-9)
				assert.InDelta(t, 63500.0, m.WatchZoneLow, 1e-9)
				assert.InDelta(t, 64100.0, m.WatchZoneHigh, 1e-9)
				assert.Equal(t, "15m", m.ConfirmTimeframe)
				assert.InDelta(t, 69000.0, m.InvalidateAbove, 1e-9)
				assert.InDelta(t, 62800.0, m.InvalidateBelow, 1e-9)
				assert.InDelta(t, 65050.0, m.PlannedEntry, 1e-9)
				assert.InDelta(t, 63800.0, m.PlannedSL, 1e-9)
				assert.InDelta(t, 68200.0, m.PlannedTP, 1e-9)
				assert.Equal(t, 5, m.PlannedLeverage)
				assert.Equal(t, 2, m.TriggerCount)
				assert.Equal(t, nowMs-60_000, m.LastTriggeredAtMs)
				assert.Equal(t, store.MemoryStatusActive, m.Status)
				assert.Equal(t, nowMs+3_600_000, m.ExpiresAtMs)
			}
		}
		assert.True(t, foundBTC)
	})

	t.Run("symbol filter narrows results cleanly", func(t *testing.T) {
		raw := a.handleToolCall(focusCtx, "user-a", 1, "zh", toolCall("c-mem-sym", "get_trader_memory", `{"symbol":"BTC","limit":1}`))
		assert.Contains(t, raw, `"count":1`)
		assert.Contains(t, raw, `"BTCUSDT"`)
		assert.NotContains(t, raw, `"ETHUSDT"`)
	})

	t.Run("invalid limit is rejected cleanly", func(t *testing.T) {
		for _, args := range []string{`{"limit":0}`, `{"limit":-3}`, `{"limit":51}`} {
			raw := a.handleToolCall(focusCtx, "user-a", 1, "zh", toolCall("c-mem-bad", "get_trader_memory", args))
			assert.Contains(t, raw, `"error"`, "args=%s", args)
			assert.Contains(t, raw, "limit", "args=%s", args)
		}
	})

	t.Run("unauthorized trader_id is rejected deterministically", func(t *testing.T) {
		raw := a.handleToolCall(focusCtx, "user-a", 1, "zh", toolCall("c-mem-unauth", "get_trader_memory", `{"trader_id":"trader-b1"}`))
		assert.Contains(t, raw, `"error"`)
		assert.Contains(t, raw, "not found for current user")
		assert.NotContains(t, raw, "User B private watchpoint thesis")
	})
}

func TestToolGetDecisionsFocusDefaultFailureReasonsAndStatistics(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)
	now := time.Now().UTC()

	require.NoError(t, st.Decision().LogDecision(&store.DecisionRecord{
		TraderID:            "trader-a1",
		CycleNumber:         10,
		Timestamp:           now.Add(-5 * time.Minute),
		Success:             true,
		AIRequestDurationMs: 1400,
		CandidateCoins:      []string{"BTCUSDT"},
		ExecutionLog:        []string{"BTCUSDT: wait — below breakout confirmation"},
		Decisions: []store.DecisionAction{
			{Symbol: "BTCUSDT", Action: "wait", Success: true, Reasoning: "awaiting 15m close"},
		},
		HarnessSummary: &store.HarnessRunSummary{
			Rounds:       1,
			ToolCalls:    2,
			TotalTokens:  1800,
			DecisionKind: "wait",
		},
	}))
	require.NoError(t, st.Decision().LogDecision(&store.DecisionRecord{
		TraderID:            "trader-a1",
		CycleNumber:         11,
		Timestamp:           now,
		Success:             false,
		ErrorMessage:        "open blocked by protection monitor",
		AIRequestDurationMs: 2100,
		CandidateCoins:      []string{"BTCUSDT", "ETHUSDT"},
		ExecutionLog:        []string{"gate rejected: structure evidence stale"},
		Decisions: []store.DecisionAction{
			{
				Symbol:             "BTCUSDT",
				Action:             "open_long",
				Success:            false,
				Error:              "closed-bar structure evidence rejected",
				StructureTimeframe: "15m",
			},
		},
		HarnessSummary: &store.HarnessRunSummary{
			Rounds:       2,
			ToolCalls:    4,
			TotalTokens:  3100,
			DecisionKind: "failed",
		},
		ToolTrace: []store.ToolTraceEntry{
			{Round: 1, ToolName: "get_kline", DurationMs: 85},
		},
	}))
	require.NoError(t, st.Decision().LogDecision(&store.DecisionRecord{
		TraderID:    "trader-b1",
		CycleNumber: 1,
		Timestamp:   now,
		Success:     true,
		Decisions:   []store.DecisionAction{{Symbol: "SOLUSDT", Action: "wait", Success: true}},
	}))

	a := New(nil, st, DefaultConfig(), slog.Default())
	focusCtx := ensureSanitizedWorkspaceContext(
		WithWorkspaceContext(context.Background(), &WorkspaceContext{
			ViewMode: "trader",
			TraderID: "trader-a1",
		}),
		st,
		"user-a",
	)

	t.Run("defaults to focus trader and includes failure reasons and statistics", func(t *testing.T) {
		raw := a.handleToolCall(focusCtx, "user-a", 1, "zh", toolCall("c-dec-1", "get_decisions", `{}`))
		var resp struct {
			TraderID   string            `json:"trader_id"`
			TraderName string            `json:"trader_name"`
			Count      int               `json:"count"`
			Statistics *store.Statistics `json:"statistics"`
			Records    []struct {
				CycleNumber    int                      `json:"cycle_number"`
				Success        bool                     `json:"success"`
				ErrorMessage   string                   `json:"error_message"`
				ExecutionLog   []string                 `json:"execution_log"`
				FailureReasons []string                 `json:"failure_reasons"`
				Decisions      []store.DecisionAction   `json:"decisions"`
				HarnessSummary *store.HarnessRunSummary `json:"harness_summary"`
				ToolTrace      []map[string]any         `json:"tool_trace"`
			} `json:"records"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &resp), "raw=%s", raw)
		assert.Equal(t, "trader-a1", resp.TraderID)
		assert.Equal(t, "Alpha Runner", resp.TraderName)
		assert.Equal(t, 2, resp.Count)
		require.NotNil(t, resp.Statistics)
		assert.Equal(t, 2, resp.Statistics.TotalCycles)
		assert.Equal(t, 1, resp.Statistics.SuccessfulCycles)
		assert.Equal(t, 1, resp.Statistics.FailedCycles)

		require.Len(t, resp.Records, 2)
		last := resp.Records[1]
		assert.Equal(t, 11, last.CycleNumber)
		assert.False(t, last.Success)
		assert.Contains(t, last.ErrorMessage, "protection monitor")
		assert.Contains(t, last.FailureReasons, "open blocked by protection monitor")
		assert.Contains(t, last.FailureReasons, "BTCUSDT open_long: closed-bar structure evidence rejected")
		require.NotNil(t, last.HarnessSummary)
		assert.Equal(t, "failed", last.HarnessSummary.DecisionKind)
		assert.Len(t, last.ToolTrace, 1)
		assert.NotContains(t, raw, "trader-b1")
	})

	t.Run("rejects invalid limit and unauthorized trader_id", func(t *testing.T) {
		for _, args := range []string{`{"limit":0}`, `{"limit":-2}`, `{"limit":21}`} {
			raw := a.handleToolCall(focusCtx, "user-a", 1, "zh", toolCall("c-dec-lim", "get_decisions", args))
			assert.Contains(t, raw, `"error"`, "args=%s", args)
			assert.Contains(t, raw, "limit", "args=%s", args)
		}
		raw := a.handleToolCall(focusCtx, "user-a", 1, "zh", toolCall("c-dec-unauth", "get_decisions", `{"trader_id":"trader-b1"}`))
		assert.Contains(t, raw, `"error"`)
		assert.Contains(t, raw, "not found for current user")
	})
}

func TestToolGetTradeHistoryIsolatesUsersAndValidatesArgs(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)
	nowMs := time.Now().UTC().UnixMilli()

	posA := &store.TraderPosition{
		TraderID: "trader-a1", ExchangeID: "ex-a1", ExchangeType: "gate",
		Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.01, EntryPrice: 60000,
		Leverage: 5, EntryTime: nowMs - 3600_000,
	}
	require.NoError(t, st.Position().CreateOpenPosition(posA))
	require.NoError(t, st.Position().ClosePositionWithAccurateData(posA.ID, 62000, "exit-a1", nowMs-60_000, 20.0, 0.5, "take_profit"))

	posB := &store.TraderPosition{
		TraderID: "trader-b1", ExchangeID: "ex-b1", ExchangeType: "gate",
		Symbol: "DOGEUSDT", Side: "SHORT", Quantity: 500, EntryPrice: 0.2,
		Leverage: 3, EntryTime: nowMs - 1800_000,
	}
	require.NoError(t, st.Position().CreateOpenPosition(posB))
	require.NoError(t, st.Position().ClosePositionWithAccurateData(posB.ID, 0.18, "exit-b1", nowMs-10_000, 10.0, 0.1, "manual_close"))

	a := New(nil, st, DefaultConfig(), slog.Default())

	rawA := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("c-hist-a", "get_trade_history", `{"limit":10}`))
	assert.Contains(t, rawA, "BTCUSDT")
	assert.Contains(t, rawA, "Alpha Runner")
	assert.NotContains(t, rawA, "DOGEUSDT")
	assert.NotContains(t, rawA, "User B Secret Trader")

	rawUnauth := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("c-hist-unauth", "get_trade_history", `{"trader_id":"trader-b1"}`))
	assert.Contains(t, rawUnauth, `"error"`)
	assert.Contains(t, rawUnauth, "not found for current user")

	for _, args := range []string{`{"limit":0}`, `{"limit":51}`} {
		rawBad := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("c-hist-bad", "get_trade_history", args))
		assert.Contains(t, rawBad, `"error"`, "args=%s", args)
		assert.Contains(t, rawBad, "limit", "args=%s", args)
	}
}

func TestAgenticLoopDiagnosticGuardsDedupTimeoutAndTruncation(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)

	t.Run("same-round duplicate read-only diagnostic calls deduplicate via canonicalAgentToolKey", func(t *testing.T) {
		var runtimeCalls atomic.Int32
		tm := manager.NewTraderManager()
		tm.SetWorkspaceRuntimeLookup(func(traderID string) (manager.WorkspaceTraderRuntime, bool) {
			if traderID == "trader-a1" {
				return &stubAgentWorkspaceRuntime{
					isRunning: true,
					health:    types.ProtectionMonitorHealth{State: "running", WSState: "connected"},
					onCall: func() {
						runtimeCalls.Add(1)
						time.Sleep(15 * time.Millisecond)
					},
				}, true
			}
			return nil, false
		})
		a := New(tm, st, DefaultConfig(), slog.Default())
		client := &scriptedAIClient{
			fullResponses: []*mcp.LLMResponse{
				{
					ToolCalls: []mcp.ToolCall{
						toolCall("dup-1", "get_trader_protection_status", `{"trader_id":"trader-a1"}`),
						toolCall("dup-2", "get_trader_protection_status", `{ "trader_id" : "trader-a1" }`),
					},
				},
				{Content: "dedup verified"},
			},
		}
		a.SetAIClient(client)

		reply, handled, err := a.runAgenticTurn(context.Background(), "user-a", 301, "zh", "检查保护状态", nil)
		require.NoError(t, err)
		assert.True(t, handled)
		assert.Equal(t, "dedup verified", reply)
		assert.Equal(t, int32(1), runtimeCalls.Load(), "duplicate same-round read-only calls must execute once")
	})

	t.Run("per-tool timeout cancels slow read-only tool cleanly without stalling turn", func(t *testing.T) {
		prevTimeout := agenticPerToolTimeout
		agenticPerToolTimeout = 40 * time.Millisecond
		t.Cleanup(func() { agenticPerToolTimeout = prevTimeout })

		unblock := make(chan struct{})
		t.Cleanup(func() { close(unblock) })

		tm := manager.NewTraderManager()
		tm.SetWorkspaceRuntimeLookup(func(traderID string) (manager.WorkspaceTraderRuntime, bool) {
			<-unblock
			return nil, false
		})
		a := New(tm, st, DefaultConfig(), slog.Default())
		client := &scriptedAIClient{
			fullResponses: []*mcp.LLMResponse{
				{ToolCalls: []mcp.ToolCall{toolCall("slow-1", "get_trader_protection_status", `{"trader_id":"trader-a1"}`)}},
				{Content: "timeout handled gracefully"},
			},
		}
		a.SetAIClient(client)

		start := time.Now()
		reply, handled, err := a.runAgenticTurn(context.Background(), "user-a", 302, "zh", "慢工具测试", nil)
		elapsed := time.Since(start)
		require.NoError(t, err)
		assert.True(t, handled)
		assert.Equal(t, "timeout handled gracefully", reply)
		assert.Less(t, elapsed, 2*time.Second, "per-tool timeout must bound slow read-only tool")

		require.Len(t, client.fullRequests, 2)
		var toolOutput string
		for _, m := range client.fullRequests[1].Messages {
			if m.Role == "tool" && m.ToolCallID == "slow-1" {
				toolOutput = m.Content
			}
		}
		assert.Contains(t, toolOutput, `"error"`)
		assert.Contains(t, toolOutput, "timed out")
	})

	t.Run("oversized read-only tool output is truncated to agenticMaxToolBytes by capAgentToolResult", func(t *testing.T) {
		nowMs := time.Now().UTC().UnixMilli()
		hugeThesis := strings.Repeat("breakout-resistance-evidence-", 700) // ~20KB > 12288 bytes
		require.NoError(t, st.TraderMemory().Upsert(&store.TraderMemory{
			TraderID:    "trader-a1",
			Symbol:      "BTCUSDT",
			Thesis:      hugeThesis,
			Status:      store.MemoryStatusActive,
			ExpiresAtMs: nowMs + 3_600_000,
		}))

		a := New(nil, st, DefaultConfig(), slog.Default())
		client := &scriptedAIClient{
			fullResponses: []*mcp.LLMResponse{
				{ToolCalls: []mcp.ToolCall{toolCall("big-1", "get_trader_memory", `{"trader_id":"trader-a1"}`)}},
				{Content: "truncated cleanly"},
			},
		}
		a.SetAIClient(client)

		reply, handled, err := a.runAgenticTurn(context.Background(), "user-a", 303, "zh", "读取记忆", nil)
		require.NoError(t, err)
		assert.True(t, handled)
		assert.Equal(t, "truncated cleanly", reply)

		require.Len(t, client.fullRequests, 2)
		var toolOutput string
		for _, m := range client.fullRequests[1].Messages {
			if m.Role == "tool" && m.ToolCallID == "big-1" {
				toolOutput = m.Content
			}
		}
		assert.LessOrEqual(t, len(toolOutput), agenticMaxToolBytes)
		var parsed map[string]any
		require.NoError(t, json.Unmarshal([]byte(toolOutput), &parsed), "truncated output must stay valid JSON")
		assert.Equal(t, true, parsed["truncated"])
		assert.Equal(t, float64(agenticMaxToolBytes), parsed["max_bytes"])
	})

	t.Run("panic inside bounded read-only tool is recovered into valid JSON error", func(t *testing.T) {
		tm := manager.NewTraderManager()
		tm.SetWorkspaceRuntimeLookup(func(traderID string) (manager.WorkspaceTraderRuntime, bool) {
			panic("simulated runtime boom")
		})
		a := New(tm, st, DefaultConfig(), slog.Default())
		client := &scriptedAIClient{
			fullResponses: []*mcp.LLMResponse{
				{ToolCalls: []mcp.ToolCall{toolCall("panic-1", "get_trader_protection_status", `{"trader_id":"trader-a1"}`)}},
				{Content: "recovered cleanly"},
			},
		}
		a.SetAIClient(client)

		reply, handled, err := a.runAgenticTurn(context.Background(), "user-a", 304, "zh", "触发 panic 恢复测试", nil)
		require.NoError(t, err)
		assert.True(t, handled)
		assert.Equal(t, "recovered cleanly", reply)
		require.Len(t, client.fullRequests, 2)

		var toolOutput string
		for _, m := range client.fullRequests[1].Messages {
			if m.Role == "tool" && m.ToolCallID == "panic-1" {
				toolOutput = m.Content
			}
		}
		require.True(t, json.Valid([]byte(toolOutput)), "recovered panic must return valid JSON: %s", toolOutput)
		assert.Contains(t, toolOutput, `"error"`)
		assert.Contains(t, toolOutput, "simulated runtime boom")
	})
}

func TestToolGetBackendLogsUsesWorkspaceFocusAndEnforcesOwnership(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-a2", UserID: "user-a", Name: "Beta Runner",
		AIModelID: "model-a1", ExchangeID: "ex-a1", StrategyID: "strat-a1",
		InitialBalance: 500, ScanIntervalMinutes: 5,
	}))

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o755))
	logContent := strings.Join([]string{
		"2026-12-24 10:00:01 [ERRO] [trader_id=trader-a1 trader_name=Alpha Runner] gate request failed: timeout",
		"2026-12-24 10:00:02 [ERRO] [trader_id=trader-b1 trader_name=User B Runner] secret cross-user error",
		"2026-12-24 10:00:03 [ERRO] [trader_id=trader-a2 trader_name=Beta Runner] second trader error",
	}, "\n") + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "nofx_20261224.log"), []byte(logContent), 0o600))

	origWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(tmpDir))
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	a := New(nil, st, DefaultConfig(), slog.Default())

	t.Run("omitted trader_id resolves from verified workspace focus", func(t *testing.T) {
		focusCtx := ensureSanitizedWorkspaceContext(
			WithWorkspaceContext(context.Background(), &WorkspaceContext{
				ViewMode: "trader",
				TraderID: "trader-a1",
			}),
			st,
			"user-a",
		)
		raw := a.handleToolCall(focusCtx, "user-a", 1, "zh", toolCall("log-1", "get_backend_logs", `{}`))
		require.True(t, json.Valid([]byte(raw)), raw)

		var resp struct {
			TraderID   string   `json:"trader_id"`
			TraderName string   `json:"trader_name"`
			Entries    []string `json:"entries"`
			Count      int      `json:"count"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &resp))
		assert.Equal(t, "trader-a1", resp.TraderID)
		assert.Equal(t, "Alpha Runner", resp.TraderName)
		require.Equal(t, 1, resp.Count)
		assert.Contains(t, resp.Entries[0], "gate request failed: timeout")
		assert.NotContains(t, raw, "secret cross-user error")
	})

	t.Run("unauthorized cross-user trader_id is rejected with zero leak", func(t *testing.T) {
		raw := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("log-2", "get_backend_logs", `{"trader_id":"trader-b1"}`))
		require.True(t, json.Valid([]byte(raw)), raw)
		assert.Contains(t, raw, `"error"`)
		assert.NotContains(t, raw, "secret cross-user error")
	})

	t.Run("multiple traders without focus or explicit id returns clear error", func(t *testing.T) {
		raw := a.handleToolCall(context.Background(), "user-a", 1, "zh", toolCall("log-3", "get_backend_logs", `{}`))
		require.True(t, json.Valid([]byte(raw)), raw)
		assert.Contains(t, raw, `"error"`)
		assert.Contains(t, raw, "multiple traders exist")
	})
}

func TestAgenticLoopMultiStepDiagnosticFromFocusContextOnly(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)
	now := time.Now().UTC()
	nowMs := now.UnixMilli()

	require.NoError(t, st.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "trader-a1", ExchangeID: "ex-a1", ExchangeType: "gate",
		Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.02, EntryPrice: 60500,
		Leverage: 5, EntryTime: now.Add(-45 * time.Minute).UnixMilli(),
	}))
	require.NoError(t, st.TraderMemory().Upsert(&store.TraderMemory{
		TraderID:         "trader-a1",
		Symbol:           "BTCUSDT",
		Thesis:           "Waiting for 15m close above 64800 before adding",
		Bias:             "long",
		WatchAbove:       64800,
		ConfirmTimeframe: "15m",
		Status:           store.MemoryStatusActive,
		ExpiresAtMs:      nowMs + 3_600_000,
	}))
	require.NoError(t, st.Decision().LogDecision(&store.DecisionRecord{
		TraderID:            "trader-a1",
		CycleNumber:         22,
		Timestamp:           now,
		Success:             false,
		ErrorMessage:        "open blocked: protection monitor latched missing stop-loss",
		AIRequestDurationMs: 1950,
		CandidateCoins:      []string{"BTCUSDT"},
		ExecutionLog:        []string{"blocked by protection monitor"},
		Decisions: []store.DecisionAction{
			{Symbol: "BTCUSDT", Action: "open_long", Success: false, Error: "protection monitor open_blocked"},
		},
	}))

	tm := manager.NewTraderManager()
	tm.SetWorkspaceRuntimeLookup(func(traderID string) (manager.WorkspaceTraderRuntime, bool) {
		if traderID == "trader-a1" {
			return &stubAgentWorkspaceRuntime{
				isRunning: true,
				health: types.ProtectionMonitorHealth{
					State:           "degraded",
					WSState:         "connected",
					OpenBlocked:     true,
					OpenBlockReason: "protection monitor latched missing stop-loss",
					AlertLevel:      "critical",
					AlertMessage:    "BTCUSDT long stop-loss missing",
				},
				snapshots: map[string]types.EffectiveProtectionSnapshot{
					"BTCUSDT_long": {
						Symbol:       "BTCUSDT",
						Side:         "long",
						Status:       types.ProtectionStatusMissing,
						CapturedAtMs: nowMs,
						StaleAfterMs: 90000,
					},
				},
			}, true
		}
		return nil, false
	})
	a := New(tm, st, DefaultConfig(), slog.Default())

	client := &scriptedAIClient{
		fullResponses: []*mcp.LLMResponse{
			{
				ToolCalls: []mcp.ToolCall{
					toolCall("diag-1", "get_trader_protection_status", `{}`),
					toolCall("diag-2", "get_trader_memory", `{}`),
				},
			},
			{
				ToolCalls: []mcp.ToolCall{
					toolCall("diag-3", "get_decisions", `{}`),
				},
			},
			{
				Content: "Alpha Runner 当前处于保护监控禁止开仓状态（BTCUSDT 多单有效保护快照缺失止损），同时跨周期交易记忆正在等待 15m 收盘突破 64800，因此最近周期未能开单。",
			},
		},
	}
	a.SetAIClient(client)

	// User prompt intentionally contains NO trader ID or name; only workspace_context provides focus.
	ctx := WithWorkspaceContext(context.Background(), &WorkspaceContext{
		ViewMode:     "trader",
		TraderID:     "trader-a1",
		ActiveSymbol: "BTCUSDT",
	})
	var emittedTools []string
	onEvent := func(event, data string) {
		if event == StreamEventTool {
			emittedTools = append(emittedTools, data)
		}
	}

	reply, handled, err := a.runAgenticTurn(ctx, "user-a", 401, "zh", "为什么最近没开单，当前保护状态健康吗？", onEvent)
	require.NoError(t, err)
	assert.True(t, handled)
	assert.Contains(t, reply, "Alpha Runner")
	assert.Contains(t, reply, "有效保护快照")

	assert.Equal(t, []string{"get_trader_protection_status", "get_trader_memory", "get_decisions"}, emittedTools)
	for _, toolName := range emittedTools {
		assert.True(t, isReadOnlyAgentTool(toolName), "diagnostic turn must use only read-only tools, got %s", toolName)
	}

	require.Len(t, client.fullRequests, 3)
	// Verify every chained diagnostic tool returned real evidence for focus trader-a1.
	toolContents := map[string]string{}
	for _, m := range client.fullRequests[2].Messages {
		if m.Role == "tool" {
			toolContents[m.ToolCallID] = m.Content
		}
	}
	assert.Contains(t, toolContents["diag-1"], `"open_blocked":true`)
	assert.Contains(t, toolContents["diag-1"], `"protection_status":"missing"`)
	assert.Contains(t, toolContents["diag-2"], `"watch_above":64800`)
	assert.Contains(t, toolContents["diag-3"], `"protection monitor open_blocked"`)
	assert.Contains(t, toolContents["diag-3"], `"statistics"`)
}

func TestNOFXiPromptsAlignWithGlossaryAndDiagnosticTools(t *testing.T) {
	a := New(nil, nil, DefaultConfig(), slog.Default())

	zhPrompt := a.buildSystemPromptForStoreUser("zh", "user-a")
	for _, want := range []string{
		"工作台",
		"NOFXi",
		"交易员",
		"系统内置模板",
		"有效保护快照",
		"跨周期交易记忆",
		"get_workspace_summary",
		"get_trader_protection_status",
		"get_trader_memory",
		"get_decisions",
	} {
		assert.Contains(t, zhPrompt, want, "zh prompt missing glossary/diagnostic term %q", want)
	}
	for _, forbidden := range []string{"Agent (Beta)", "AI 交易 Agent"} {
		assert.NotContains(t, zhPrompt, forbidden, "zh prompt contains stale term %q", forbidden)
	}

	enPrompt := a.buildSystemPromptForStoreUser("en", "user-a")
	for _, want := range []string{
		"Workspace",
		"NOFXi",
		"system built-in templates",
		"effective protection",
		"cross-cycle trading memory",
		"get_workspace_summary",
		"get_trader_protection_status",
		"get_trader_memory",
		"get_decisions",
	} {
		assert.Contains(t, enPrompt, want, "en prompt missing glossary/diagnostic term %q", want)
	}
	for _, forbidden := range []string{"Agent (Beta)", "AI trading agent"} {
		assert.NotContains(t, enPrompt, forbidden, "en prompt contains stale term %q", forbidden)
	}
}
