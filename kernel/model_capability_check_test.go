package kernel

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestForcedStopMessagesUseUnifiedRuntimeState(t *testing.T) {
	for _, lang := range []string{"zh", "en", "id"} {
		success := ForcedStopSuccessMessage(lang, 2)
		assert.NotContains(t, success, "is_running=false", "lang=%s", lang)
		assert.Contains(t, success, "desired_state=stopped", "lang=%s", lang)
		assert.Contains(t, success, "runtime_status=restricted", "lang=%s", lang)

		failure := ForcedStopFailureWarning(lang, 2)
		assert.NotContains(t, failure, "is_running=false", "lang=%s", lang)
		assert.Contains(t, failure, "desired_state=stopped", "lang=%s", lang)
		assert.Contains(t, failure, "runtime_status=restricted", "lang=%s", lang)
	}
	assert.Contains(t, ForcedStopSuccessMessage("zh", 2), "运行中交易员")
	assert.NotContains(t, ForcedStopSuccessMessage("zh", 2), "运行中机器人")
	assert.Contains(t, ForcedStopFailureWarning("zh", 2), "运行中交易员")
	assert.NotContains(t, ForcedStopFailureWarning("zh", 2), "运行中机器人")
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
