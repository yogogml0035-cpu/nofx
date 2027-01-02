package manager

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
	"nofx/trader"
)

func setStrategyCoins(t *testing.T, env *authorityEnv, coin string) int64 {
	t.Helper()
	row, err := env.st.Strategy().Get(authorityUser, authorityStrategy)
	require.NoError(t, err)
	var cfg store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(row.Config), &cfg))
	cfg.CoinSource.StaticCoins = []string{coin}
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	row.Config = string(raw)
	version, err := env.st.Strategy().SaveVersion(row, row.Version)
	require.NoError(t, err)
	return version
}

// adoptedTrader leaves a trader that adopted version 1 at an explicit start
// and wants to run (a crashed runner).
func adoptedTrader(t *testing.T, env *authorityEnv, id, exchangeID string) {
	t.Helper()
	env.addTrader(id, exchangeID, true)
}

// adoptedSnapshotCoins reads the config pinned by the instance's adopted
// reference. It proves which version the batch runs, not the live engine
// config; the restore test reads the engine config without starting the loop.
func adoptedSnapshotCoins(t *testing.T, env *authorityEnv, instance *trader.AutoTrader) []string {
	t.Helper()
	ref := instance.AdoptedStrategy()
	snapshot, err := env.st.Strategy().RunSnapshot(authorityUser, ref.ID, ref.Version)
	require.NoError(t, err)
	var cfg store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(snapshot.Config), &cfg))
	return cfg.CoinSource.StaticCoins
}

// AC-03 and the "rebuild secretly uses the latest config" mutation: after a
// save, a crash restore keeps the adopted snapshot.
func TestRestoreKeepsTheAdoptedSnapshotAfterSave(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-a", 58000903, "gate")
	adoptedTrader(t, env, "trader-a", ex.ID)
	require.Equal(t, int64(2), setStrategyCoins(t, env, "ETHUSDT"))

	tm := newStoppedOnCleanupManager(t)
	candidates, err := tm.loadUserTraders(env.st, authorityUser, "")
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	// The instance is built by the restore path but not started, so the
	// engine config is stable and the read is race-free.
	require.Equal(t, []string{"BTCUSDT"}, candidates[0].at.GetStrategyConfig().CoinSource.StaticCoins,
		"a restore must not read the pending save")
	require.Equal(t, store.RunStrategyRef{ID: authorityStrategy, Version: 1}, candidates[0].at.AdoptedStrategy())
}

// AC-02/AC-05: an explicit start adopts the last saved version.
func TestExplicitAdoptUsesTheLastSavedVersion(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-a", 58000903, "gate")
	adoptedTrader(t, env, "trader-a", ex.ID)
	require.Equal(t, int64(2), setStrategyCoins(t, env, "ETHUSDT"))
	require.Equal(t, int64(3), setStrategyCoins(t, env, "SOLUSDT"))

	tm := newStoppedOnCleanupManager(t)
	candidates, err := tm.loadUserTraders(env.st, authorityUser, "")
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	require.Equal(t, []string{"BTCUSDT"}, adoptedSnapshotCoins(t, env, candidates[0].at))
	tm.RemoveTrader("trader-a")

	instance, err := tm.AdoptUserTraderFromStore(env.st, authorityUser, "trader-a")
	require.NoError(t, err)
	require.Equal(t, []string{"SOLUSDT"}, instance.GetStrategyConfig().CoinSource.StaticCoins,
		"the explicit start adopts the last save")
	require.Equal(t, int64(3), instance.AdoptedStrategy().Version)

	snapshot, err := env.st.Strategy().RunSnapshot(authorityUser, authorityStrategy, 3)
	require.NoError(t, err, "adoption pins the version it runs")
	var cfg store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(snapshot.Config), &cfg))
	require.Equal(t, []string{"SOLUSDT"}, cfg.CoinSource.StaticCoins)
}

// A legacy row that wants to run but never adopted a version is restricted,
// never rebuilt on the latest saved config.
func TestRestoreWithoutAnAdoptedVersionIsRestricted(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-a", 58000903, "gate")
	// A legacy row: it wants to run but never adopted a version.
	require.NoError(t, env.st.Trader().Create(&store.Trader{
		ID: "trader-legacy", UserID: authorityUser, Name: "trader-legacy", AIModelID: authorityModel,
		ExchangeID: ex.ID, StrategyID: authorityStrategy, InitialBalance: 100, ScanIntervalMinutes: 3, IsRunning: true,
	}))
	setStrategyCoins(t, env, "ETHUSDT")

	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	_, err := tm.GetTrader("trader-legacy")
	require.Error(t, err, "an unproven runner gets no instance")
	row, err := env.st.Trader().GetByID("trader-legacy")
	require.NoError(t, err)
	require.Equal(t, store.TraderDesiredRunning, row.DesiredState, "the desire is kept")
	require.Equal(t, store.TraderRuntimeRestricted, row.RuntimeStatus)
	require.Equal(t, store.TraderStopReasonStrategyVersionUnproven, row.Reason)
	require.Zero(t, row.RunID, "no batch is opened for an unproven version")
	require.Zero(t, env.fake.WriteCount("key-a"))
}

// The restore gate checks the adopted snapshot, not the pending save: a save
// that no longer fits the model must not stop a runner whose adopted version
// still fits.
func TestRestoreGateChecksTheAdoptedSnapshot(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-a", 58000903, "gate")
	// A minimal adopted version that fits a small window.
	row, err := env.st.Strategy().Get(authorityUser, authorityStrategy)
	require.NoError(t, err)
	var minimal store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(row.Config), &minimal))
	minimal.Indicators.Klines.SelectedTimeframes = []string{"15m"}
	minimal.Indicators.Klines.PrimaryTimeframe = "15m"
	minimal.Indicators.Klines.PrimaryCount = 10
	minimal.Indicators.Klines.LongerTimeframe = ""
	raw, err := json.Marshal(minimal)
	require.NoError(t, err)
	row.Config = string(raw)
	_, err = env.st.Strategy().SaveVersion(row, row.Version)
	require.NoError(t, err)
	adoptedTrader(t, env, "trader-a", ex.ID)

	// Shrink the model so the pending save overflows it while the adopted
	// version still fits.
	require.NoError(t, env.st.GormDB().Model(&store.AIModel{}).Where("id = ?", authorityModel).
		UpdateColumns(map[string]any{"context_window": 30_000, "max_output_tokens": 12_000}).Error)
	row, err = env.st.Strategy().Get(authorityUser, authorityStrategy)
	require.NoError(t, err)
	cfg := minimal
	cfg.CoinSource.StaticCoins = []string{
		"BTCUSDT", "ETHUSDT", "SOLUSDT", "DOGEUSDT", "XRPUSDT",
		"ADAUSDT", "AVAXUSDT", "LINKUSDT", "DOTUSDT", "LTCUSDT",
	}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m", "1h", "4h"}
	cfg.Indicators.Klines.PrimaryCount = 2000
	cfg.Indicators.EnableEMA = true
	cfg.Indicators.EnableMACD = true
	cfg.Indicators.EnableRSI = true
	cfg.Indicators.EnableBOLL = true
	raw, err = json.Marshal(cfg)
	require.NoError(t, err)
	row.Config = string(raw)
	_, err = env.st.Strategy().SaveVersion(row, row.Version)
	require.NoError(t, err)

	// The pending save must really be blocked, otherwise this test cannot
	// tell "the restore checked the adopted snapshot" from "it checked the
	// pending save".
	traderRow, err := env.st.Trader().GetByID("trader-a")
	require.NoError(t, err)
	model, err := env.st.AIModel().Get(authorityUser, authorityModel)
	require.NoError(t, err)
	exchange, err := env.st.Exchange().GetByID(authorityUser, ex.ID)
	require.NoError(t, err)
	gate := kernel.CheckStrategyTokenGateWithContext(&store.TraderFullConfig{
		Trader: traderRow, AIModel: model, Exchange: exchange, Strategy: &store.Strategy{Config: string(raw)},
	}, nil, 0, "")
	require.True(t, gate.Blocked, "the pending save must overflow the shrunk model")

	tm := newStoppedOnCleanupManager(t)
	candidates, err := tm.loadUserTraders(env.st, authorityUser, "")
	require.NoError(t, err)
	require.Len(t, candidates, 1, "the adopted version still fits; the pending save is not gated here")
	stored, err := env.st.Trader().GetByID("trader-a")
	require.NoError(t, err)
	require.Empty(t, stored.LastStopReason)
}
