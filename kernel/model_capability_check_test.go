package kernel

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestForcedStopNoticesUseStructuredBusinessCodes(t *testing.T) {
	success := ForcedStopSuccessMessage(2)
	assert.Equal(t, "MODEL_FORCED_STOP_APPLIED", success.Code)
	assert.Equal(t, 2, success.Params["stopped_traders"])

	failure := ForcedStopFailureWarning(3)
	assert.Equal(t, "MODEL_FORCED_STOP_WRITE_FAILED", failure.Code)
	assert.Equal(t, 3, failure.Params["stopped_traders"])

	for _, notice := range []ModelCapabilityNotice{success, failure} {
		raw, err := json.Marshal(notice)
		require.NoError(t, err)
		for _, forbidden := range []string{"desired_state", "runtime_status", "restricted", "is_running", "model_capability_reduced"} {
			assert.NotContains(t, string(raw), forbidden)
		}
	}
}

func TestCheckModelCapabilityChangeIncludesRecoveringAndRestrictedDesiredRunning(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "cap-check.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT"}
	cfg.Indicators.Klines.PrimaryCount = 300
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "s1", UserID: "u1", Name: "s1", Config: string(rawCfg),
	}))
	oldModel := &store.AIModel{ID: "m1", Name: "Big", Provider: "openai", Enabled: true, ContextWindow: 1_000_000, MaxOutputTokens: 65_536}
	newModel := &store.AIModel{ID: "m1", Name: "Tiny", Provider: "openai", Enabled: true, ContextWindow: 14_000, MaxOutputTokens: 12_000}
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-recovering", UserID: "u1", Name: "Rec", AIModelID: "m1", ExchangeID: "e1",
		StrategyID: "s1", DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRecovering,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-restricted", UserID: "u1", Name: "Res", AIModelID: "m1", ExchangeID: "e1",
		StrategyID: "s1", DesiredState: store.TraderDesiredRunning, RuntimeStatus: store.TraderRuntimeRestricted,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "t-stopped", UserID: "u1", Name: "Stop", AIModelID: "m1", ExchangeID: "e1",
		StrategyID: "s1", DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
	}))

	impacts, err := CheckModelCapabilityChange(st, "u1", oldModel, newModel, nil)
	require.NoError(t, err)
	var ids []string
	for _, imp := range impacts {
		ids = append(ids, imp.TraderID)
	}
	assert.ElementsMatch(t, []string{"t-recovering", "t-restricted"}, ids)
}
