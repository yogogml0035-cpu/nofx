package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTraderMemoryLifecycleAndIsolation(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "memory.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC).UnixMilli()
	ms := st.TraderMemory()

	require.NoError(t, ms.Upsert(&TraderMemory{
		TraderID: "trader-a", Symbol: "BTC_USDT",
		Thesis: "Range breakdown watch", KeyLevels: "94200,95800",
		TriggerCond: "15m close below 94200", InvalidationCond: "15m close above 95800",
		ExpiresAtMs: now + 30*60*1000, CreatedAtMs: now,
	}))
	require.NoError(t, ms.Upsert(&TraderMemory{
		TraderID: "trader-b", Symbol: "BTCUSDT",
		Thesis: "Long bias", KeyLevels: "95000",
		ExpiresAtMs: now + 60*60*1000, CreatedAtMs: now,
	}))

	aList, err := ms.ListActive("trader-a", now+1000, 10)
	require.NoError(t, err)
	require.Len(t, aList, 1)
	assert.Equal(t, "BTCUSDT", aList[0].Symbol)
	assert.Equal(t, "Range breakdown watch", aList[0].Thesis)

	require.NoError(t, ms.Upsert(&TraderMemory{
		TraderID: "trader-a", Symbol: "BTCUSDT",
		Thesis: "Updated short watch", ExpiresAtMs: now + 10*60*1000,
	}))
	aList, err = ms.ListActive("trader-a", now+2000, 10)
	require.NoError(t, err)
	require.Len(t, aList, 1)
	assert.Equal(t, "Updated short watch", aList[0].Thesis)

	aExpired, err := ms.ListActive("trader-a", now+11*60*1000, 10)
	require.NoError(t, err)
	assert.Empty(t, aExpired)
	bStillActive, err := ms.ListActive("trader-b", now+11*60*1000, 10)
	require.NoError(t, err)
	require.Len(t, bStillActive, 1)

	n, err := ms.InvalidateSymbol("trader-b", "BTC_USDT", MemoryStatusClosed, now+12*60*1000)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	bAfterClose, err := ms.ListActive("trader-b", now+12*60*1000, 10)
	require.NoError(t, err)
	assert.Empty(t, bAfterClose)

	// Watchpoint fields persist, normalize inverted zone, track LastTriggeredAtMs, and clear cleanly.
	require.NoError(t, ms.Upsert(&TraderMemory{
		TraderID: "trader-c", Symbol: "ETH_USDT", Thesis: "Pullback short zone",
		Bias: "short", SetupType: "pullback", WatchZoneLow: 2150, WatchZoneHigh: 2120,
		WatchAbove: 2200, ExpiresAtMs: now + 60*60*1000, CreatedAtMs: now,
	}))
	cList, err := ms.ListActive("trader-c", now+1000, 10)
	require.NoError(t, err)
	require.Len(t, cList, 1)
	assert.True(t, cList[0].HasWatchpoint())
	assert.Equal(t, "short", cList[0].Bias)
	assert.Equal(t, "pullback", cList[0].SetupType)
	assert.Equal(t, 2120.0, cList[0].WatchZoneLow)
	assert.Equal(t, 2150.0, cList[0].WatchZoneHigh)
	assert.Equal(t, 2200.0, cList[0].WatchAbove)

	require.NoError(t, ms.MarkTriggered("trader-c", cList[0].ID, now+5000))
	cList, err = ms.ListActive("trader-c", now+6000, 10)
	require.NoError(t, err)
	assert.Equal(t, now+5000, cList[0].LastTriggeredAtMs)

	require.NoError(t, ms.ClearWatchpoint("trader-c", "ETHUSDT"))
	cList, err = ms.ListActive("trader-c", now+7000, 10)
	require.NoError(t, err)
	require.Len(t, cList, 1)
	assert.False(t, cList[0].HasWatchpoint())
	assert.Equal(t, "Pullback short zone", cList[0].Thesis)
}

func TestTraderMemoryPredictiveBlueprintAndTriggerCount(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "memory_blueprint.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	now := time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC).UnixMilli()
	ms := st.TraderMemory()

	require.NoError(t, ms.Upsert(&TraderMemory{
		TraderID:         "trader-p",
		Symbol:           "SOL_USDT",
		Thesis:           "15m breakout above range high with pullback blueprint",
		Bias:             "long",
		SetupType:        "breakout",
		WatchAbove:       150.5,
		ConfirmTimeframe: "15M",
		InvalidateBelow:  142.0,
		PlannedEntry:     150.6,
		PlannedSL:        147.2,
		PlannedTP:        158.0,
		PlannedLeverage:  5,
		ExpiresAtMs:      now + 2*60*60*1000,
		CreatedAtMs:      now,
	}))

	list, err := ms.ListActive("trader-p", now+1000, 10)
	require.NoError(t, err)
	require.Len(t, list, 1)
	m := list[0]
	assert.Equal(t, "SOLUSDT", m.Symbol)
	assert.Equal(t, "15m", m.ConfirmTimeframe)
	assert.Equal(t, 142.0, m.InvalidateBelow)
	assert.True(t, m.HasInvalidation())
	assert.Equal(t, 150.6, m.PlannedEntry)
	assert.Equal(t, 147.2, m.PlannedSL)
	assert.Equal(t, 158.0, m.PlannedTP)
	assert.Equal(t, 5, m.PlannedLeverage)
	assert.Equal(t, 0, m.TriggerCount)

	// MarkTriggered increments TriggerCount deterministically.
	require.NoError(t, ms.MarkTriggered("trader-p", m.ID, now+5000))
	require.NoError(t, ms.MarkTriggered("trader-p", m.ID, now+10000))
	list, err = ms.ListActive("trader-p", now+11000, 10)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, 2, list[0].TriggerCount)
	assert.Equal(t, now+10000, list[0].LastTriggeredAtMs)

	// Updating watchpoint levels resets TriggerCount and LastTriggeredAtMs.
	require.NoError(t, ms.Upsert(&TraderMemory{
		TraderID:         "trader-p",
		Symbol:           "SOLUSDT",
		Thesis:           "Raised breakout trigger",
		Bias:             "long",
		SetupType:        "breakout",
		WatchAbove:       152.0,
		ConfirmTimeframe: "15m",
		InvalidateBelow:  144.0,
		PlannedSL:        148.5,
		PlannedTP:        160.0,
		ExpiresAtMs:      now + 2*60*60*1000,
	}))
	list, err = ms.ListActive("trader-p", now+12000, 10)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, 152.0, list[0].WatchAbove)
	assert.Equal(t, 0, list[0].TriggerCount)
	assert.Equal(t, int64(0), list[0].LastTriggeredAtMs)

	// ClearWatchpoint disarms confirm timeframe, invalidation bounds, and trigger counters.
	require.NoError(t, ms.ClearWatchpoint("trader-p", "SOL_USDT"))
	list, err = ms.ListActive("trader-p", now+13000, 10)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.False(t, list[0].HasWatchpoint())
	assert.False(t, list[0].HasInvalidation())
	assert.Empty(t, list[0].ConfirmTimeframe)
	assert.Equal(t, 0, list[0].TriggerCount)
}
