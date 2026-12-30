package agent

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"nofx/store"
)

// AC-02: the agent's explicit start adopts the last saved version and pins it
// as the batch's snapshot.
func TestAgentStartAdoptsTheLastSavedVersion(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	// The env's strategy is intentionally oversized; replace it with a small
	// one so the start gate passes.
	small := store.GetDefaultStrategyConfig("zh")
	small.CoinSource.StaticCoins = []string{"BTCUSDT"}
	small.Indicators.Klines.PrimaryCount = 20
	raw, err := json.Marshal(small)
	require.NoError(t, err)
	row, err := st.Strategy().Get("default", "strategy-1")
	require.NoError(t, err)
	row.Config = string(raw)
	_, err = st.Strategy().SaveVersion(row, row.Version)
	require.NoError(t, err)

	// Save a new pending version before the start.
	small.CoinSource.StaticCoins = []string{"ETHUSDT"}
	raw, err = json.Marshal(small)
	require.NoError(t, err)
	row, err = st.Strategy().Get("default", "strategy-1")
	require.NoError(t, err)
	row.Config = string(raw)
	latest, err := st.Strategy().SaveVersion(row, row.Version)
	require.NoError(t, err)

	_, res, result := confirmToolWrite(t, a, "default", 7, "zh", "manage_trader", `{"action":"start","trader_id":"trader-1"}`)
	require.NotContains(t, result, `"error"`, result)
	require.Equal(t, ProposalStatusConfirmed, res.Status, "%+v", res)
	stored, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.Equal(t, latest, stored.RunStrategyVersion, "the start adopts the last saved version")
	snapshot, err := st.Strategy().RunSnapshot("default", "strategy-1", latest)
	require.NoError(t, err)
	require.Equal(t, row.Config, snapshot.Config)
	instance, err := a.traderManager.GetTrader("trader-1")
	require.NoError(t, err)
	require.Equal(t, store.RunStrategyRef{ID: "strategy-1", Version: latest}, instance.AdoptedStrategy())
	require.Equal(t, stored.RunID, instance.RunBatchID())
}

// 05's verifier: an update of a restricted row (it wants to run but is not
// running) must not report start_blocked with a stale reason.
func TestAgentUpdateDoesNotReportStartBlockedForARestrictedRow(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	small := store.GetDefaultStrategyConfig("zh")
	small.CoinSource.StaticCoins = []string{"BTCUSDT"}
	small.Indicators.Klines.PrimaryCount = 20
	raw, err := json.Marshal(small)
	require.NoError(t, err)
	row, err := st.Strategy().Get("default", "strategy-1")
	require.NoError(t, err)
	row.Config = string(raw)
	_, err = st.Strategy().SaveVersion(row, row.Version)
	require.NoError(t, err)
	// Two desired runners on one account: every load leaves both restricted.
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-2", UserID: "default", Name: "trader-2", AIModelID: "model-1",
		ExchangeID: "exchange-1", StrategyID: "strategy-1", InitialBalance: 100, ScanIntervalMinutes: 3,
	}))
	adoptAgentTrader(t, st, "trader-1")
	adoptAgentTrader(t, st, "trader-2")
	a.traderManager.RemoveTrader("trader-1")
	a.traderManager.RemoveTrader("trader-2")
	require.NoError(t, a.traderManager.LoadUserTradersFromStore(st, "default"))
	traderRow, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.Equal(t, store.TraderRuntimeRestricted, traderRow.RuntimeStatus, "test setup")
	require.Equal(t, "multiple_desired_running", traderRow.Reason, "test setup")

	_, res, result := confirmToolWrite(t, a, "default", 7, "zh", "manage_trader",
		`{"action":"update","trader_id":"trader-1","ai_model_id":"model-1","exchange_id":"exchange-1","strategy_id":"strategy-1"}`)
	require.NotContains(t, result, `"error"`, result)
	require.NotContains(t, res.Result, "start_blocked", "%+v", res.Result)
	trader, ok := res.Result["trader"].(map[string]any)
	require.True(t, ok, "%+v", res.Result)
	require.Equal(t, false, trader["is_running"], "%+v", res.Result)
}
