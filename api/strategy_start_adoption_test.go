package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func stopTrader(t *testing.T, s *Server, traderID string) {
	t.Helper()
	w := callHandler(t, s.handleStopTrader, http.MethodPost, "/api/traders/"+traderID+"/stop", "",
		gin.Params{{Key: "id", Value: traderID}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func startedVersion(t *testing.T, s *Server, traderID string) (int64, *store.StrategyRunSnapshot) {
	t.Helper()
	row, err := s.store.Trader().GetByID(traderID)
	require.NoError(t, err)
	snapshot, err := s.store.Strategy().RunSnapshot(apiTestUser, row.RunStrategyID, row.RunStrategyVersion)
	require.NoError(t, err)
	return row.RunStrategyVersion, snapshot
}

func coinsOf(t *testing.T, config string) string {
	t.Helper()
	var cfg store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(config), &cfg))
	return cfg.CoinSource.StaticCoins[0]
}

// AC-02/AC-05: an explicit stop and start adopts the last saved version and
// pins it as the batch's snapshot.
func TestExplicitStartAdoptsTheLastSavedVersion(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "m_start", "Start", "openai", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-start", "m_start")
	loadHotTraders(t, s)

	w := startTraderAs(t, s, apiTestUser, "trader-start")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	waitTraderRunning(t, s, "trader-start")
	version, first := startedVersion(t, s, "trader-start")
	require.Equal(t, int64(1), version)
	require.Equal(t, "BTCUSDT", coinsOf(t, first.Config))
	stopTrader(t, s, "trader-start")

	// Save a new pending version while the trader is stopped, then start again.
	save := putStrategy(t, s, "strategy-hot", versionedConfig(t, "ETHUSDT"), 1)
	require.Equal(t, http.StatusOK, save.Code, save.Body.String())
	require.Equal(t, int64(2), decodeStrategyVersion(t, save).Version)

	w = startTraderAs(t, s, apiTestUser, "trader-start")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	waitTraderRunning(t, s, "trader-start")
	version, second := startedVersion(t, s, "trader-start")
	require.Equal(t, int64(2), version, "the restart adopts the last saved version")
	require.Equal(t, "ETHUSDT", coinsOf(t, second.Config))
	instance, err := s.traderManager.GetTrader("trader-start")
	require.NoError(t, err)
	require.Equal(t, store.RunStrategyRef{ID: "strategy-hot", Version: 2}, instance.AdoptedStrategy())
	require.Equal(t, int64(2), instance.RunBatchID())
}

// AC-12: a restart that fails the new version stays stopped, keeps the old
// snapshot, and never falls back to the old strategy or touches the exchange.
func TestRestartBlockedByTheNewVersionStaysStopped(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "m_restart", "Restart 30K", "openai", 30_000, 12_000)
	createHotTrader(t, s, "trader-restart", "m_restart")
	loadHotTraders(t, s)
	require.Equal(t, http.StatusOK, startTraderAs(t, s, apiTestUser, "trader-restart").Code)
	waitTraderRunning(t, s, "trader-restart")
	stopTrader(t, s, "trader-restart")
	before, _ := startedVersion(t, s, "trader-restart")
	require.Equal(t, int64(1), before)

	// The save is allowed (a 1M model of another bound trader can adopt it),
	// but this trader's 30K window cannot.
	createHotModel(t, s, "m_big", "Big 1M", "openai", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-big", "m_big")
	save := putStrategy(t, s, "strategy-hot", oversizedAIConfig(), 1)
	require.Equal(t, http.StatusOK, save.Code, save.Body.String())
	require.False(t, affectedByID(t, decodeStrategyVersion(t, save), "trader-restart").CanStart)

	w := startTraderAs(t, s, apiTestUser, "trader-restart")
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "token")

	row, err := s.store.Trader().GetByID("trader-restart")
	require.NoError(t, err)
	require.Equal(t, store.TraderDesiredStopped, row.DesiredState, "a failed restart stays stopped")
	require.Equal(t, before, row.RunStrategyVersion, "no new version was adopted")
	if instance, err := s.traderManager.GetTrader("trader-restart"); err == nil {
		running, _ := instance.GetStatus()["is_running"].(bool)
		require.False(t, running, "nothing runs on the old strategy")
		require.Equal(t, int64(1), instance.AdoptedStrategy().Version, "the stopped instance is not re-adopted")
	}
	_, err = s.store.Strategy().RunSnapshot(apiTestUser, "strategy-hot", 2)
	require.Error(t, err, "a refused start pins no snapshot")
	for _, key := range []string{"k", "k2"} {
		require.Zero(t, hotReloadGate.WriteCount(key), "no order was sent or cancelled")
	}
}

// 05's verifier: a restricted or recovering row that still wants to run is not
// "running", so a config update must not report start_blocked with a stale
// last_stop_reason.
func TestUpdateTraderDoesNotReportStartBlockedForARestrictedRow(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "m_restricted", "Restricted", "openai", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-restricted", "m_restricted")
	createHotTrader(t, s, "trader-rival", "m_restricted")
	loadHotTraders(t, s)
	adoptHotTrader(t, s, "trader-restricted")
	adoptHotTrader(t, s, "trader-rival")
	// Two desired runners on one account: every load leaves both restricted.
	s.traderManager.RemoveTrader("trader-restricted")
	s.traderManager.RemoveTrader("trader-rival")
	require.NoError(t, s.traderManager.LoadUserTradersFromStore(s.store, apiTestUser))
	row, err := s.store.Trader().GetByID("trader-restricted")
	require.NoError(t, err)
	require.Equal(t, store.TraderRuntimeRestricted, row.RuntimeStatus, "test setup: the row is restricted, not running")

	w := callHandler(t, s.handleUpdateTrader, http.MethodPut, "/api/traders/trader-restricted",
		updateTraderBody("restricted", "m_restricted", "exchange-hot", "strategy-hot"),
		gin.Params{{Key: "id", Value: "trader-restricted"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.NotContains(t, body, "start_blocked", "the row was not running before the update: %s", w.Body.String())
	require.Equal(t, "restricted", body["runtime_status"])
	require.Equal(t, "multiple_desired_running", body["reason"], "the state row's reason is reported")
}
