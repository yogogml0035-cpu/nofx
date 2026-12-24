package trader

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestEvaluateWatchpointTrigger(t *testing.T) {
	mem := &store.TraderMemory{
		Symbol:        "BTCUSDT",
		WatchZoneLow:  46200,
		WatchZoneHigh: 46400,
		WatchAbove:    47000,
		WatchBelow:    45000,
	}

	kind, hit := evaluateWatchpointTrigger(mem, 46300)
	assert.True(t, hit)
	assert.Equal(t, "zone_hit", kind)

	kind, hit = evaluateWatchpointTrigger(mem, 47050)
	assert.True(t, hit)
	assert.Equal(t, "break_above", kind)

	kind, hit = evaluateWatchpointTrigger(mem, 44900)
	assert.True(t, hit)
	assert.Equal(t, "break_below", kind)

	_, hit = evaluateWatchpointTrigger(mem, 46600)
	assert.False(t, hit)

	// Self-enclosing watch_zone wrapping [watch_below, watch_above] must NOT false-trigger inside chop range,
	// while real break_above and break_below still trigger cleanly.
	corridor := &store.TraderMemory{
		Symbol:        "BTCUSDT",
		WatchBelow:    46700,
		WatchAbove:    46940,
		WatchZoneLow:  46700,
		WatchZoneHigh: 46960,
	}
	_, hit = evaluateWatchpointTrigger(corridor, 46868.2)
	assert.False(t, hit, "self-enclosing corridor watch_zone must not false-trigger in middle of chop")
	kind, hit = evaluateWatchpointTrigger(corridor, 46945)
	assert.True(t, hit)
	assert.Equal(t, "break_above", kind)
	kind, hit = evaluateWatchpointTrigger(corridor, 46690)
	assert.True(t, hit)
	assert.Equal(t, "break_below", kind)
}

func TestWatchpointMonitorWakesHarnessWithCooldownAndSkipsHeldPositions(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "watchpoint.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	stub := &ownershipStub{}
	at := newOwnershipTrader(stub)
	at.store = st
	at.watchpointCooldownMs = 60_000

	var (
		mu      sync.Mutex
		reasons []string
	)
	at.onHighPriorityDecisionEvent = func(reason string) {
		mu.Lock()
		reasons = append(reasons, reason)
		mu.Unlock()
	}

	priceCalls := 0
	currentPrice := 46600.0
	at.watchpointPriceFn = func(symbol string) (float64, error) {
		priceCalls++
		return currentPrice, nil
	}

	// No armed watchpoints: zero network calls.
	assert.False(t, at.evaluateWatchpointsOnce(nil))
	assert.Equal(t, 0, priceCalls)

	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.TraderMemory().Upsert(&store.TraderMemory{
		TraderID:      at.id,
		Symbol:        "BTCUSDT",
		Thesis:        "Wait for pullback into supply zone",
		Bias:          "short",
		SetupType:     "pullback",
		WatchZoneLow:  46200,
		WatchZoneHigh: 46400,
		ExpiresAtMs:   now + 60*60*1000,
		CreatedAtMs:   now,
	}))

	// Outside zone: fetches price, does not trigger.
	assert.False(t, at.evaluateWatchpointsOnce(nil))
	assert.Equal(t, 1, priceCalls)

	// Enters zone: triggers high-priority decision wakeup.
	currentPrice = 46320.0
	assert.True(t, at.evaluateWatchpointsOnce(nil))
	mu.Lock()
	require.Len(t, reasons, 1)
	assert.Contains(t, reasons[0], "watchpoint_hit:BTCUSDT:zone_hit@46320(bias=short,setup=pullback)")
	mu.Unlock()

	// Immediate re-evaluation respects cooldown: zero extra wakeups or price calls.
	assert.False(t, at.evaluateWatchpointsOnce(nil))
	assert.Equal(t, 2, priceCalls, "cooldown must skip re-polling the same watchpoint")

	// When opening is blocked (e.g. protection anomaly), skip watchpoints with zero price calls.
	at.watchpointCooldownMs = 1
	time.Sleep(5 * time.Millisecond)
	at.setCycleOpenBlockReason("protection unreadable")
	assert.False(t, at.evaluateWatchpointsOnce(nil))
	assert.Equal(t, 2, priceCalls)
	at.setCycleOpenBlockReason("")

	// When trader opens a position on that symbol, watchpoint monitor skips it even after cooldown.
	at.markSelfOpened("BTCUSDT", "short")
	assert.False(t, at.evaluateWatchpointsOnce(nil))
}

func TestWatchpointAutoInvalidationZeroLLMCost(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "watchpoint_inv.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	stub := &ownershipStub{}
	at := newOwnershipTrader(stub)
	at.store = st

	wakeups := 0
	at.onHighPriorityDecisionEvent = func(string) { wakeups++ }
	livePrice := 44800.0
	at.watchpointPriceFn = func(string) (float64, error) { return livePrice, nil }

	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.TraderMemory().Upsert(&store.TraderMemory{
		TraderID:        at.id,
		Symbol:          "BTCUSDT",
		Thesis:          "Long pullback above 45000 support",
		Bias:            "long",
		WatchZoneLow:    45100,
		WatchZoneHigh:   45300,
		InvalidateBelow: 44900,
		ExpiresAtMs:     now + 60*60*1000,
		CreatedAtMs:     now,
	}))

	// Price breached InvalidateBelow -> auto-invalidated with ZERO LLM wakeups.
	assert.False(t, at.evaluateWatchpointsOnce(nil))
	assert.Equal(t, 0, wakeups)

	active, err := st.TraderMemory().ListActive(at.id, now+1000, 10)
	require.NoError(t, err)
	assert.Empty(t, active, "breached thesis must be auto-invalidated out of active memories")
}

func TestWatchpointClosedBarConfirmationSuppressesIntrabarWick(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "watchpoint_confirm.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	stub := &ownershipStub{}
	at := newOwnershipTrader(stub)
	at.store = st
	at.watchpointCooldownMs = 10

	var reasons []string
	at.onHighPriorityDecisionEvent = func(r string) { reasons = append(reasons, r) }

	livePrice := 47100.0   // Intrabar wick above WatchAbove (47000)
	closedPrice := 46920.0 // Latest closed 15m candle is STILL below 47000
	at.watchpointPriceFn = func(string) (float64, error) { return livePrice, nil }
	at.watchpointClosedPriceFn = func(string, string) (float64, int64, error) {
		return closedPrice, time.Now().UTC().UnixMilli(), nil
	}

	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.TraderMemory().Upsert(&store.TraderMemory{
		TraderID:         at.id,
		Symbol:           "BTCUSDT",
		Thesis:           "Wait for 15m close above 47000",
		Bias:             "long",
		SetupType:        "breakout",
		WatchAbove:       47000,
		WatchZoneLow:     46200,
		WatchZoneHigh:    46350,
		ConfirmTimeframe: "15m",
		PlannedSL:        46500,
		PlannedTP:        48200,
		ExpiresAtMs:      now + 60*60*1000,
		CreatedAtMs:      now,
	}))

	// Intrabar wick alone must NOT wake the Harness when ConfirmTimeframe is set.
	assert.False(t, at.evaluateWatchpointsOnce(nil))
	assert.Empty(t, reasons)

	// Once the 15m closed candle confirms above 47000, it wakes with close_above_15m and plan metadata.
	closedPrice = 47050.0
	assert.True(t, at.evaluateWatchpointsOnce(nil))
	require.Len(t, reasons, 1)
	assert.Contains(t, reasons[0], "watchpoint_hit:BTCUSDT:close_above_15m@47050")
	assert.Contains(t, reasons[0], "plan=46500/48200")

	// Zone hit still fires immediately on live tick even when ConfirmTimeframe is set.
	mem := &store.TraderMemory{
		Symbol:           "BTCUSDT",
		WatchAbove:       47000,
		WatchZoneLow:     46200,
		WatchZoneHigh:    46350,
		ConfirmTimeframe: "15m",
	}
	kind, hit := evaluateWatchpointTriggerWithClosed(mem, 46280, 46500)
	assert.True(t, hit)
	assert.Equal(t, "zone_hit", kind)
}

func TestWatchpointTriggerCapAndEscalatingCooldown(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "watchpoint_cap.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	stub := &ownershipStub{}
	at := newOwnershipTrader(stub)
	at.store = st
	at.watchpointCooldownMs = 20 // 20ms base -> 40ms after 1st trigger

	wakeups := 0
	at.onHighPriorityDecisionEvent = func(string) { wakeups++ }
	at.watchpointPriceFn = func(string) (float64, error) { return 47050, nil }

	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.TraderMemory().Upsert(&store.TraderMemory{
		TraderID:    at.id,
		Symbol:      "BTCUSDT",
		Thesis:      "Breakout watch",
		WatchAbove:  47000,
		ExpiresAtMs: now + 60*60*1000,
		CreatedAtMs: now,
	}))

	// 1st trigger fires immediately.
	assert.True(t, at.evaluateWatchpointsOnce(nil))
	assert.Equal(t, 1, wakeups)

	// After 25ms (> 20ms base cooldown, but < 40ms escalated 2x cooldown), must STILL be throttled.
	time.Sleep(25 * time.Millisecond)
	assert.False(t, at.evaluateWatchpointsOnce(nil))
	assert.Equal(t, 1, wakeups)

	// After waiting past 40ms escalated cooldown, 2nd trigger fires (hitting maxUnmodifiedWatchpointTriggers = 2).
	time.Sleep(25 * time.Millisecond)
	assert.True(t, at.evaluateWatchpointsOnce(nil))
	assert.Equal(t, 2, wakeups)

	// Even after waiting far past cooldown, unmodified watchpoint is capped at 2 triggers (no spam loop).
	time.Sleep(120 * time.Millisecond)
	assert.False(t, at.evaluateWatchpointsOnce(nil))
	assert.Equal(t, 2, wakeups)
}

func TestOpenPositionMilestoneWakeupsProfit12RAndNearTP(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "milestone.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	stub := &ownershipStub{}
	at := newOwnershipTrader(stub)
	at.store = st
	at.milestoneCooldownMs = 60_000

	var reasons []string
	at.onHighPriorityDecisionEvent = func(r string) { reasons = append(reasons, r) }

	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.Position().Create(&store.TraderPosition{
		TraderID:   at.id,
		Symbol:     "BTCUSDT",
		Side:       "LONG",
		Quantity:   0.01,
		EntryPrice: 100000,
		Status:     "OPEN",
		EntryTime:  now,
		CreatedAt:  now,
		UpdatedAt:  now,
	}))
	// Hard SL=99000 (risk=1000), TP=104000 (reward=4000).
	at.setPositionProtectionSnapshot(positionCacheKey("BTCUSDT", "LONG"), positionProtectionSnapshot{
		StopLoss:   99000,
		TakeProfit: 104000,
	})

	livePrice := 100800.0 // +0.8R: below 1.2R threshold -> no wakeup.
	at.watchpointPriceFn = func(string) (float64, error) { return livePrice, nil }
	assert.False(t, at.evaluateWatchpointsOnce(nil))
	assert.Empty(t, reasons)

	// Hit +1.3R (101300) while SL (99000) is still below breakeven (100100) -> fires profit_1.2r_move_sl_be!
	livePrice = 101300.0
	assert.True(t, at.evaluateWatchpointsOnce(nil))
	require.Len(t, reasons, 1)
	assert.Contains(t, reasons[0], "position_milestone:BTCUSDT:profit_1.2r_move_sl_be@101300")

	// Immediate re-evaluation respects cooldown for the same stage.
	assert.False(t, at.evaluateWatchpointsOnce(nil))

	// Move SL to breakeven (100200) and price reaches 88% of TP distance (103520) -> fires near_tp!
	at.setPositionProtectionSnapshot(positionCacheKey("BTCUSDT", "LONG"), positionProtectionSnapshot{
		StopLoss:   100200,
		TakeProfit: 104000,
	})
	livePrice = 103520.0
	assert.True(t, at.evaluateWatchpointsOnce(nil))
	require.Len(t, reasons, 2)
	assert.Contains(t, reasons[1], "position_milestone:BTCUSDT:near_tp@103520")

	// Already at breakeven & below 85% TP -> zero wakeups even after cooldown resets.
	at.milestoneCooldownMs = 1
	time.Sleep(5 * time.Millisecond)
	livePrice = 102000.0
	assert.False(t, at.evaluateWatchpointsOnce(nil))
}
