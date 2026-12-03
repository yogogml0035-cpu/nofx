package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

// F4: the stop response must tell the user that requests already delivered to
// the exchange cannot be recalled.
func TestStopTraderResponseWarnsInFlightOrders(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	smallBindingStrategy(t, s, "strategy-small", 2, 3, 300)
	createRunningLargeTrader(t, s, "trader-stopwarn", "big", "strategy-small")

	w := callHandler(t, s.handleStopTrader, http.MethodPost,
		"/api/traders/trader-stopwarn/stop?lang=en", "",
		gin.Params{{Key: "id", Value: "trader-stopwarn"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var payload struct {
		Message string `json:"message"`
		Warning string `json:"warning"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	require.Equal(t, "Trader stopped", payload.Message)
	require.Contains(t, payload.Warning, "cannot be recalled")

	stored, err := s.store.Trader().GetByID("trader-stopwarn")
	require.NoError(t, err)
	require.False(t, stored.IsRunning)
	require.Contains(t, stored.LastStopReason, store.TraderStopReasonManual)
}
