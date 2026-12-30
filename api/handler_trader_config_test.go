package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader/types"
)

func TestCreateTraderPersistsExplicitFalseMarginAndIgnoresLegacyCompetitionFlag(t *testing.T) {
	s := newInitialBalanceAPITestEnv(t)
	stubExchangeProbe(t, &apiBalanceStub{balance: map[string]interface{}{
		types.BalanceKeyPrincipal: 100.0,
	}})

	body := fmt.Sprintf(
		`{"name":"isolated legacy","ai_model_id":%q,"exchange_id":%q,"strategy_id":%q,"show_in_competition":false,"is_cross_margin":false}`,
		apiTestAIModel, apiTestExchange, apiTestStrategy,
	)
	w := callHandler(t, s.handleCreateTrader, http.MethodPost, "/api/traders", body, nil)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var created struct {
		TraderID string `json:"trader_id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotEmpty(t, created.TraderID)

	record, err := s.store.Trader().GetByID(created.TraderID)
	require.NoError(t, err)
	assert.False(t, record.IsCrossMargin, "the create path must keep an explicit isolated choice")
}

func TestUpdateTraderClampsScanIntervalToManualRange(t *testing.T) {
	tests := []struct {
		name      string
		requested int
		initial   int
		want      int
	}{
		{name: "below minimum is raised", requested: 1, initial: 3, want: 3},
		{name: "above maximum is lowered", requested: 90, initial: 30, want: 60},
		{name: "zero keeps the stored value", requested: 0, initial: 30, want: 30},
		{name: "in range is kept", requested: 5, initial: 3, want: 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newInitialBalanceAPITestEnv(t)
			createStoredTrader(t, s, 100)
			require.NoError(t, s.store.GormDB().Model(&store.Trader{}).
				Where("id = ? AND user_id = ?", apiTestTraderID, apiTestUser).
				Update("scan_interval_minutes", tt.initial).Error)

			body := fmt.Sprintf(
				`{"name":"t","ai_model_id":%q,"exchange_id":%q,"scan_interval_minutes":%d}`,
				apiTestAIModel, apiTestExchange, tt.requested,
			)
			w := callHandler(t, s.handleUpdateTrader, http.MethodPut,
				"/api/traders/"+apiTestTraderID, body, traderPathParams)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Equal(t, tt.want, storedTrader(t, s).ScanIntervalMinutes)
		})
	}
}

func TestGetTraderConfigOmitsCompetitionVisibility(t *testing.T) {
	s := newInitialBalanceAPITestEnv(t)
	createStoredTrader(t, s, 100)

	w := callHandler(t, s.handleGetTraderConfig, http.MethodGet,
		"/api/traders/"+apiTestTraderID+"/config", "", traderPathParams)
	require.Equal(t, http.StatusOK, w.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	_, hasFlag := body["show_in_competition"]
	assert.False(t, hasFlag, "GET trader config must not expose show_in_competition")
}

func TestTraderListAndConfigEmitRuntimeStateContract(t *testing.T) {
	s := newInitialBalanceAPITestEnv(t)
	createStoredTrader(t, s, 100)
	require.NoError(t, s.store.GormDB().Model(&store.Trader{}).
		Where("id = ?", apiTestTraderID).
		Updates(map[string]any{
			"desired_state":        store.TraderDesiredRunning,
			"runtime_status":       store.TraderRuntimeRestricted,
			"reason":               "manual_review",
			"run_id":               int64(7),
			"run_strategy_id":      apiTestStrategy,
			"run_strategy_version": int64(3),
		}).Error)

	assertState := func(t *testing.T, body map[string]any) {
		t.Helper()
		assert.Equal(t, store.TraderDesiredRunning, body["desired_state"])
		assert.Equal(t, store.TraderRuntimeRestricted, body["runtime_status"])
		assert.Equal(t, "manual_review", body["reason"])
		assert.Equal(t, float64(7), body["run_id"])
		assert.Equal(t, apiTestStrategy, body["run_strategy_id"])
		assert.Equal(t, float64(3), body["run_strategy_version"])
	}

	listW := callHandler(t, s.handleTraderList, http.MethodGet, "/api/traders", "", nil)
	require.Equal(t, http.StatusOK, listW.Code, listW.Body.String())
	var list []map[string]any
	require.NoError(t, json.Unmarshal(listW.Body.Bytes(), &list))
	require.Len(t, list, 1)
	assertState(t, list[0])

	myW := callHandler(t, s.handleTraderList, http.MethodGet, "/api/my-traders", "", nil)
	require.Equal(t, http.StatusOK, myW.Code, myW.Body.String())
	var myList []map[string]any
	require.NoError(t, json.Unmarshal(myW.Body.Bytes(), &myList))
	require.Len(t, myList, 1)
	assertState(t, myList[0])

	cfgW := callHandler(t, s.handleGetTraderConfig, http.MethodGet, "/api/traders/"+apiTestTraderID+"/config", "", traderPathParams)
	require.Equal(t, http.StatusOK, cfgW.Code, cfgW.Body.String())
	var cfg map[string]any
	require.NoError(t, json.Unmarshal(cfgW.Body.Bytes(), &cfg))
	assertState(t, cfg)
}
