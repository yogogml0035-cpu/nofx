package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

type runtimeStateResponse struct {
	DesiredState  string `json:"desired_state"`
	RuntimeStatus string `json:"runtime_status"`
	Reason        string `json:"reason"`
	RunID         int64  `json:"run_id"`
	RunStrategyID string `json:"run_strategy_id"`
	IsRunning     bool   `json:"is_running"`
}

func decodeRuntimeState(t *testing.T, w *httptest.ResponseRecorder) runtimeStateResponse {
	t.Helper()
	var state runtimeStateResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &state), w.Body.String())
	return state
}

// AC-03: the lifecycle responses carry the whole state contract, and the
// compatibility field is derived from it.
func TestStartAndStopResponsesCarryRuntimeState(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
	env.addTrader(authorityAPIUser, "trader-state", ex.ID, "state")

	w := startTraderAs(t, env.s, authorityAPIUser, "trader-state")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	state := decodeRuntimeState(t, w)
	assert.Equal(t, store.TraderDesiredRunning, state.DesiredState)
	assert.Equal(t, store.TraderRuntimeRunning, state.RuntimeStatus)
	assert.Empty(t, state.Reason)
	assert.Equal(t, int64(1), state.RunID, "the first batch is issued on start")
	assert.Equal(t, "strategy-"+authorityAPIUser, state.RunStrategyID)
	assert.True(t, state.IsRunning, "the derived field follows the new state")

	waitAPIRunning(t, env.s, "trader-state")

	w = callHandlerAs(t, env.s.handleStopTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-state/stop", "", gin.Params{{Key: "id", Value: "trader-state"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	state = decodeRuntimeState(t, w)
	assert.Equal(t, store.TraderDesiredStopped, state.DesiredState)
	assert.Equal(t, store.TraderRuntimeStopped, state.RuntimeStatus)
	assert.Equal(t, store.TraderStopReasonManual, state.Reason)
	assert.Equal(t, int64(1), state.RunID, "a stop closes the batch and issues no new one")
	assert.False(t, state.IsRunning)
}

// AC-03 mutation guard: removing any of the four fields from the response must
// fail here, not only in a consumer that happens to tolerate an absent value.
func TestTraderRuntimeStateContractNamesEveryField(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
	env.addTrader(authorityAPIUser, "trader-contract", ex.ID, "contract")

	w := startTraderAs(t, env.s, authorityAPIUser, "trader-contract")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	for _, key := range []string{"desired_state", "runtime_status", "reason", "run_id", "run_strategy_id", "is_running"} {
		assert.Contains(t, payload, key, "the start response must carry %s", key)
	}
}

func TestCreateTraderResponseCarriesRuntimeState(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
	body := fmt.Sprintf(`{"name":"state","ai_model_id":"model-%s","exchange_id":"%s","strategy_id":"strategy-%s"}`,
		authorityAPIUser, ex.ID, authorityAPIUser)
	w := callHandlerAs(t, env.s.handleCreateTrader, authorityAPIUser, http.MethodPost, "/api/traders", body, nil)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	state := decodeRuntimeState(t, w)
	assert.Equal(t, store.TraderDesiredStopped, state.DesiredState)
	assert.Equal(t, store.TraderRuntimeStopped, state.RuntimeStatus)
	assert.Empty(t, state.Reason)
	assert.Zero(t, state.RunID, "a trader that never ran has no batch")
	assert.False(t, state.IsRunning)
}

func TestUpdateTraderResponseCarriesRuntimeState(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
	env.addTrader(authorityAPIUser, "trader-state", ex.ID, "state")
	body := fmt.Sprintf(`{"name":"renamed","ai_model_id":"model-%s","exchange_id":"%s","strategy_id":"strategy-%s","scan_interval_minutes":3}`,
		authorityAPIUser, ex.ID, authorityAPIUser)
	w := callHandlerAs(t, env.s.handleUpdateTrader, authorityAPIUser, http.MethodPut,
		"/api/traders/trader-state", body, gin.Params{{Key: "id", Value: "trader-state"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	state := decodeRuntimeState(t, w)
	assert.Equal(t, store.TraderDesiredStopped, state.DesiredState)
	assert.Equal(t, store.TraderRuntimeStopped, state.RuntimeStatus)
	assert.Zero(t, state.RunID)
	assert.False(t, state.IsRunning)
}

// AC-09: another user can neither start nor stop the trader, and the refusal
// leaks no state.
func TestTraderRuntimeStateRejectsAnotherUser(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.addExchange(authorityAPIUser, "exchange-a", "key-a", 58000903, "gate")
	env.addTrader(authorityAPIUser, "trader-state", ex.ID, "state")

	w := startTraderAs(t, env.s, authorityOtherUser, "trader-state")
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "desired_state")
	assert.NotContains(t, w.Body.String(), "runtime_status")

	w = callHandlerAs(t, env.s.handleStopTrader, authorityOtherUser, http.MethodPost,
		"/api/traders/trader-state/stop", "", gin.Params{{Key: "id", Value: "trader-state"}})
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	row, err := env.s.store.Trader().GetByID("trader-state")
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredStopped, row.DesiredState)
	assert.Equal(t, store.TraderRuntimeStopped, row.RuntimeStatus)
	assert.Zero(t, row.RunID, "another user cannot open a batch")
	assert.Zero(t, env.fake.WriteCount("key-a"))
}
