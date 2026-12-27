package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newStrategyVersionStore(t *testing.T) *Store {
	t.Helper()
	st, err := New(filepath.Join(t.TempDir(), "strategy-version.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func strategyConfigJSON(t *testing.T, coin string) string {
	t.Helper()
	cfg := GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{coin}
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	return string(raw)
}

func createVersionedStrategy(t *testing.T, st *Store, id, coin string) *Strategy {
	t.Helper()
	row := &Strategy{ID: id, UserID: "user-1", Name: id, Config: strategyConfigJSON(t, coin)}
	require.NoError(t, st.Strategy().Create(row))
	return row
}

// AC-01/AC-08: the version is monotonic and a stale expectation writes nothing.
func TestStrategySaveVersionIsMonotonicAndRejectsStaleExpectation(t *testing.T) {
	st := newStrategyVersionStore(t)
	row := createVersionedStrategy(t, st, "strategy-v", "BTCUSDT")
	require.Equal(t, int64(1), row.Version, "a new strategy starts at version 1")

	next := *row
	next.Config = strategyConfigJSON(t, "ETHUSDT")
	version, err := st.Strategy().SaveVersion(&next, 1)
	require.NoError(t, err)
	require.Equal(t, int64(2), version)

	stale := next
	stale.Config = strategyConfigJSON(t, "SOLUSDT")
	_, err = st.Strategy().SaveVersion(&stale, 1)
	require.True(t, errors.Is(err, ErrStrategyVersionConflict), "a stale expectation must be rejected: %v", err)

	stored, err := st.Strategy().Get("user-1", "strategy-v")
	require.NoError(t, err)
	require.Equal(t, int64(2), stored.Version, "the rejected save must not bump the version")
	var cfg StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(stored.Config), &cfg))
	require.Equal(t, []string{"ETHUSDT"}, cfg.CoinSource.StaticCoins, "the rejected save must not write")

	// Another user cannot write the row at all.
	foreign := next
	foreign.UserID = "user-2"
	_, err = st.Strategy().SaveVersion(&foreign, 2)
	require.True(t, errors.Is(err, ErrStrategyVersionConflict), "a foreign writer is a conflict: %v", err)
}

// AC-03: an adopted snapshot is immutable and keyed by strategy and version.
func TestStrategyAdoptPinsAnImmutableRunSnapshot(t *testing.T) {
	st := newStrategyVersionStore(t)
	row := createVersionedStrategy(t, st, "strategy-snap", "BTCUSDT")

	snap, err := st.Strategy().Adopt("user-1", row.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), snap.Version)
	require.Equal(t, row.Config, snap.Config, "the snapshot is a copy of the adopted config")
	require.Equal(t, StrategyConfigHash(row.Config), snap.ConfigHash)
	require.False(t, snap.AdoptedAt.IsZero())

	again, err := st.Strategy().Adopt("user-1", row.ID)
	require.NoError(t, err, "adopting the same version again is idempotent")
	require.Equal(t, snap.AdoptedAt.Unix(), again.AdoptedAt.Unix(), "the first adoption time is kept")

	// A row rewritten in place (no version bump) must never overwrite the snapshot.
	require.NoError(t, st.GormDB().Exec("UPDATE strategies SET config = ? WHERE id = ?",
		strategyConfigJSON(t, "ETHUSDT"), row.ID).Error)
	_, err = st.Strategy().Adopt("user-1", row.ID)
	require.ErrorContains(t, err, "snapshot conflict")

	kept, err := st.Strategy().RunSnapshot("user-1", row.ID, 1)
	require.NoError(t, err)
	require.Equal(t, row.Config, kept.Config, "the snapshot still holds the adopted config")

	_, err = st.Strategy().RunSnapshot("user-2", row.ID, 1)
	require.Error(t, err, "another user cannot read the snapshot")
}

// AC-07: equal normalized content is equal regardless of key order.
func TestEqualStrategyConfigsComparesNormalizedContent(t *testing.T) {
	st := newStrategyVersionStore(t)
	_ = st
	a := strategyConfigJSON(t, "BTCUSDT")
	var loose map[string]any
	require.NoError(t, json.Unmarshal([]byte(a), &loose))
	reordered, err := json.Marshal(loose)
	require.NoError(t, err)
	require.True(t, EqualStrategyConfigs(a, string(reordered)))
	require.False(t, EqualStrategyConfigs(a, strategyConfigJSON(t, "ETHUSDT")))
	require.Equal(t, StrategyConfigHash(a), StrategyConfigHash(string(reordered)))
}

// AC-13/AC-14: the adopted batch records the strategy version, and the next
// batch keeps it on restore while an explicit adoption records the new one.
func TestRunBatchRecordsTheAdoptedStrategyVersion(t *testing.T) {
	st := newStrategyVersionStore(t)
	row := createVersionedStrategy(t, st, "strategy-batch", "BTCUSDT")
	require.NoError(t, st.Trader().Create(&Trader{
		ID: "trader-batch", UserID: "user-1", Name: "batch", AIModelID: "m",
		ExchangeID: "e", StrategyID: row.ID, InitialBalance: 100, ScanIntervalMinutes: 3,
	}))
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.TraderMemory().Upsert(&TraderMemory{
		TraderID: "trader-batch", Symbol: "BTCUSDT", Thesis: "old thesis",
		Status: MemoryStatusActive, CreatedAtMs: now, UpdatedAtMs: now,
	}))

	_, err := st.Strategy().Adopt("user-1", row.ID)
	require.NoError(t, err)
	require.NoError(t, st.Trader().MarkStartedAdopted("user-1", "trader-batch", RunStrategyRef{ID: row.ID, Version: 1}))
	first, err := st.Trader().GetByID("trader-batch")
	require.NoError(t, err)
	require.Equal(t, int64(1), first.RunID)
	require.Equal(t, row.ID, first.RunStrategyID)
	require.Equal(t, int64(1), first.RunStrategyVersion)

	// A second batch (restore) continues the same adopted version.
	require.NoError(t, st.Trader().MarkStarted("user-1", "trader-batch"))
	second, err := st.Trader().GetByID("trader-batch")
	require.NoError(t, err)
	require.Equal(t, int64(2), second.RunID)
	require.Equal(t, int64(1), second.RunStrategyVersion, "restore keeps the adopted version")

	active, err := st.TraderMemory().ListActive("trader-batch", now+1, 20)
	require.NoError(t, err)
	require.Empty(t, active, "a new batch isolates the previous batch's active memories")
	var kept int64
	require.NoError(t, st.GormDB().Model(&TraderMemory{}).
		Where("trader_id = ? AND status = ?", "trader-batch", MemoryStatusClosed).Count(&kept).Error)
	require.Equal(t, int64(1), kept, "the closed memory is kept as history")

	// An adoption without a snapshot is refused.
	require.NoError(t, st.Trader().Create(&Trader{
		ID: "trader-nosnap", UserID: "user-1", Name: "nosnap", AIModelID: "m",
		ExchangeID: "e", StrategyID: row.ID, InitialBalance: 100, ScanIntervalMinutes: 3,
	}))
	err = st.Trader().MarkStartedAdopted("user-1", "trader-nosnap", RunStrategyRef{ID: row.ID, Version: 9})
	require.ErrorContains(t, err, "no run snapshot")
	none, err := st.Trader().GetByID("trader-nosnap")
	require.NoError(t, err)
	require.Zero(t, none.RunID, "a refused adoption opens no batch")
}

// AC-13: decisions and orders carry the strategy version of their batch.
func TestDecisionAndOrderCarryStrategyVersion(t *testing.T) {
	st := newStrategyVersionStore(t)
	require.NoError(t, st.Decision().LogDecision(&DecisionRecord{
		TraderID: "trader-ev", CycleNumber: 1, RunID: 3,
		StrategyID: "strategy-ev", StrategyVersion: 2, ModelRevision: "model-1@1700000000",
	}))
	records, err := st.Decision().GetLatestRecords("trader-ev", 1)
	require.NoError(t, err)
	require.Equal(t, "strategy-ev", records[0].StrategyID)
	require.Equal(t, int64(2), records[0].StrategyVersion)
	require.Equal(t, "model-1@1700000000", records[0].ModelRevision)

	require.NoError(t, st.Order().CreateOrder(&TraderOrder{
		TraderID: "trader-ev", ExchangeID: "e", ExchangeOrderID: "o-1", Symbol: "BTCUSDT",
		Side: "BUY", Type: "MARKET", Quantity: 1, RunID: 3, StrategyVersion: 2,
	}))
	orders, err := st.Order().GetTraderOrders("trader-ev", 10)
	require.NoError(t, err)
	require.Equal(t, int64(2), orders[0].StrategyVersion)
}
