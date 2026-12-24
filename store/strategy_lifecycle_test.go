package store

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStrategyDeleteAllowsLegacyActiveStrategy(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "strategy-delete.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.True(t, st.GormDB().Migrator().HasColumn(&Strategy{}, "is_active"),
		"strategies.is_active DB column must remain for zero-downtime compatibility")

	cfg, err := json.Marshal(GetDefaultStrategyConfig("zh"))
	require.NoError(t, err)
	strategy := &Strategy{
		ID:        "strat-legacy-active",
		UserID:    "user-1",
		Name:      "Legacy Active",
		IsDefault: false,
		Config:    string(cfg),
	}
	require.NoError(t, st.Strategy().Create(strategy))

	// Simulate a legacy DB row with is_active = 1.
	require.NoError(t, st.GormDB().Exec("UPDATE strategies SET is_active = 1 WHERE id = ?", strategy.ID).Error)

	loaded, err := st.Strategy().Get("user-1", strategy.ID)
	require.NoError(t, err)
	rawJSON, err := json.Marshal(loaded)
	require.NoError(t, err)
	var asMap map[string]any
	require.NoError(t, json.Unmarshal(rawJSON, &asMap))
	_, hasIsActive := asMap["is_active"]
	require.False(t, hasIsActive, "Strategy JSON must omit is_active, got: %s", string(rawJSON))

	require.NoError(t, st.Strategy().Delete("user-1", strategy.ID))
	_, err = st.Strategy().Get("user-1", strategy.ID)
	require.Error(t, err, "deleted strategy must no longer exist")
}

func TestStrategyDeleteRejectsSystemDefaultAndReferencedStrategy(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "strategy-delete-guards.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	cfg, err := json.Marshal(GetDefaultStrategyConfig("zh"))
	require.NoError(t, err)

	defaultStrat := &Strategy{
		ID:        "strat-default",
		UserID:    "system",
		Name:      "System Built-in",
		IsDefault: true,
		Config:    string(cfg),
	}
	require.NoError(t, st.Strategy().Create(defaultStrat))

	err = st.Strategy().Delete("user-1", defaultStrat.ID)
	require.Error(t, err)
	_, getErr := st.Strategy().Get("user-1", defaultStrat.ID)
	require.NoError(t, getErr, "system default strategy must remain after rejected delete")

	boundStrat := &Strategy{
		ID:        "strat-bound",
		UserID:    "user-1",
		Name:      "Bound Strategy",
		IsDefault: false,
		Config:    string(cfg),
	}
	require.NoError(t, st.Strategy().Create(boundStrat))
	require.NoError(t, st.Trader().Create(&Trader{
		ID:         "trader-1",
		UserID:     "user-1",
		Name:       "T1",
		AIModelID:  "model-1",
		ExchangeID: "ex-1",
		StrategyID: boundStrat.ID,
	}))

	err = st.Strategy().Delete("user-1", boundStrat.ID)
	require.Error(t, err)
	_, getErr = st.Strategy().Get("user-1", boundStrat.ID)
	require.NoError(t, getErr, "trader-referenced strategy must remain after rejected delete")
}

func TestTraderGetFullConfigEmptyStrategyFallsBackToDefaultIgnoringLegacyActive(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "trader-fallback.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	cfg, err := json.Marshal(GetDefaultStrategyConfig("zh"))
	require.NoError(t, err)

	defaultStrat := &Strategy{
		ID:        "strat-system-default",
		UserID:    "system",
		Name:      "Built-in Template",
		IsDefault: true,
		Config:    string(cfg),
	}
	require.NoError(t, st.Strategy().Create(defaultStrat))

	legacyActiveStrat := &Strategy{
		ID:        "strat-legacy-active",
		UserID:    "user-1",
		Name:      "Legacy Active User Strategy",
		IsDefault: false,
		Config:    string(cfg),
	}
	require.NoError(t, st.Strategy().Create(legacyActiveStrat))
	require.NoError(t, st.GormDB().Exec("UPDATE strategies SET is_active = 1 WHERE id = ?", legacyActiveStrat.ID).Error)

	require.NoError(t, st.AIModel().Create("user-1", "model-1", "M1", "deepseek", true, "sk-test", ""))
	exID, err := st.Exchange().Create("user-1", "gate", "Gate", true, "k", "s", "", false, "", "", "", "", "", "", 0)
	require.NoError(t, err)
	require.NoError(t, st.Trader().Create(&Trader{
		ID:         "trader-legacy",
		UserID:     "user-1",
		Name:       "Legacy Trader",
		AIModelID:  "model-1",
		ExchangeID: exID,
		StrategyID: "",
	}))

	fullCfg, err := st.Trader().GetFullConfig("user-1", "trader-legacy")
	require.NoError(t, err)
	require.NotNil(t, fullCfg.Strategy)
	require.Equal(t, defaultStrat.ID, fullCfg.Strategy.ID,
		"legacy trader with empty strategy_id must fall back to system default template, not legacy is_active row")
}
