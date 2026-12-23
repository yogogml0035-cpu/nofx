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
