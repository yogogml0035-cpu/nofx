package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader"
	gateadapter "nofx/trader/gate"
	"nofx/trader/gate/gatefake"
)

func TestCrossEndpointPartialTPCoverageAndKeeperProjectionT03(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.hermeticModel(t)

	fakeURL, err := url.Parse(env.fake.URL)
	require.NoError(t, err)
	proxy := httputil.NewSingleHostReverseProxy(fakeURL)
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/api/v4")
		if p == "/futures/usdt/contracts/ETH_USDT" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"ETH_USDT","type":"direct","quanto_multiplier":"0.01","order_price_round":"0.01","order_size_min":"0.1","order_size_max":"10000000","market_order_size_max":"100000","enable_decimal":true}`))
			return
		}
		if p == "/futures/usdt/my_trades_timerange" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(proxySrv.Close)
	t.Setenv("GATE_API_BASE_PATH", proxySrv.URL)

	apiKey := "key-t03-eth-partial"
	uid := int64(58001201)
	ex := env.addExchange(authorityAPIUser, "ex-t03-cov", apiKey, uid, "gate")
	const traderID = "t03-eth-cov-full-id"
	env.addTrader(authorityAPIUser, traderID, ex.ID, "AlphaCov")

	nowMs := time.Now().UTC().UnixMilli()
	require.NoError(t, env.s.store.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: traderID, ExchangeID: ex.ID, ExchangeType: "gate",
		Symbol: "ETHUSDT", Side: "SHORT", Quantity: 1.285, EntryPrice: 3000, Leverage: 5,
		Status: store.PositionStatusOpen, EntryTime: nowMs, CreatedAt: nowMs,
	}))

	env.fake.SetPositions(apiKey, []gatefake.Position{
		{Contract: "ETH_USDT", Size: "-128.5", EntryPrice: "3000", MarkPrice: "3000", Leverage: "5"},
	})
	env.fake.SetPriceOrders(apiKey, []map[string]interface{}{
		{
			"id": 801, "id_string": "801", "order_type": "close-short-order", "status": "open",
			"initial": map[string]interface{}{"contract": "ETH_USDT", "size": 0, "amount": "128.5", "price": "0", "tif": "ioc", "is_reduce_only": true},
			"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": "51000", "rule": gateadapter.PriceRuleGE},
		},
		{
			"id": 802, "id_string": "802", "order_type": "close-short-order", "status": "open",
			"initial": map[string]interface{}{"contract": "ETH_USDT", "size": 0, "amount": "64", "price": "0", "tif": "ioc", "is_reduce_only": true},
			"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": "49000", "rule": gateadapter.PriceRuleLE},
		},
	})

	prevInterval := trader.StopKeeperSyncInterval
	trader.StopKeeperSyncInterval = time.Hour
	t.Cleanup(func() { trader.StopKeeperSyncInterval = prevInterval })
	require.NoError(t, env.s.traderManager.LoadUserTradersFromStore(env.s.store, authorityAPIUser))
	env.s.traderManager.StartStopKeeper(env.s.store, authorityAPIUser, traderID)
	t.Cleanup(env.s.traderManager.StopAll)

	require.Eventually(t, func() bool {
		kt, ok := env.s.traderManager.KeeperTelemetry(traderID)
		return ok && kt.KeeperState == "active"
	}, 3*time.Second, 5*time.Millisecond, "post-stop keeper must complete a successful check")
	require.Zero(t, env.fake.WriteCount(apiKey), "keeper read evaluation must not place, cancel or close any orders")

	assertPartial := func(t *testing.T, obj map[string]any, label string) {
		t.Helper()
		assert.InDelta(t, 0.64, obj["take_profit_covered_quantity"], 1e-9, label+" take_profit_covered_quantity")
		assert.InDelta(t, 1.285, obj["position_quantity"], 1e-9, label+" position_quantity")
		assert.InDelta(t, 1.285, obj["stop_loss_covered_quantity"], 1e-9, label+" stop_loss_covered_quantity")
		assert.InDelta(t, 49000.0, obj["observed_take_profit_price"], 1e-9, label+" observed_take_profit_price")
		assert.Zero(t, obj["take_profit"], label+" full-coverage effective take_profit must be 0 for partial TP")
		assert.InDelta(t, 51000.0, obj["stop_loss"], 1e-9, label+" stop_loss")
		issues, ok := obj["issues"].([]any)
		require.True(t, ok, label+" issues must be a JSON array, got %T", obj["issues"])
		require.Len(t, issues, 1, label+" issues must contain only TP insufficiency")
		iss := issues[0].(map[string]any)
		assert.Equal(t, "coverage_short", iss["code"])
		params := iss["params"].(map[string]any)
		assert.Equal(t, "take_profit", params["kind"])
	}

	wPos := callHandlerAs(t, env.s.handlePositions, authorityAPIUser, http.MethodGet,
		"/api/positions?trader_id="+traderID, "", nil)
	require.Equal(t, http.StatusOK, wPos.Code, wPos.Body.String())
	var posList []map[string]any
	require.NoError(t, json.Unmarshal(wPos.Body.Bytes(), &posList))
	require.Len(t, posList, 1)
	assertPartial(t, posList[0], "/positions")

	wSum := callHandlerAs(t, env.s.handleWorkspaceSummary, authorityAPIUser, http.MethodGet,
		"/api/workspace/summary", "", nil)
	require.Equal(t, http.StatusOK, wSum.Code, wSum.Body.String())
	var summary map[string]any
	require.NoError(t, json.Unmarshal(wSum.Body.Bytes(), &summary))
	sumPositions := summary["positions"].([]any)
	require.Len(t, sumPositions, 1)
	assertPartial(t, sumPositions[0].(map[string]any), "/workspace/summary position")

	sumTrader := summary["traders"].([]any)[0].(map[string]any)
	assert.Equal(t, "active", sumTrader["keeper_state"])
	assert.Equal(t, "degraded", sumTrader["protection_monitor_state"])
	assert.False(t, sumTrader["quiet_stopped"].(bool), "stopped trader with an open position is not quiet-stopped")

	wStatus := callHandlerAs(t, env.s.handleStatus, authorityAPIUser, http.MethodGet,
		"/api/status?trader_id="+traderID, "", nil)
	require.Equal(t, http.StatusOK, wStatus.Code, wStatus.Body.String())
	var status map[string]any
	require.NoError(t, json.Unmarshal(wStatus.Body.Bytes(), &status))
	assert.Equal(t, sumTrader["keeper_state"], status["keeper_state"], "keeper_state must be same-source between summary and /status")
	assert.Equal(t, sumTrader["instance_generation"], status["instance_generation"])
	assert.Equal(t, sumTrader["check_interval"], status["check_interval"])
	assert.Equal(t, sumTrader["keeper_checked_at_ms"], status["keeper_checked_at_ms"])
	assert.Equal(t, sumTrader["quiet_stopped"], status["quiet_stopped"])
	assert.Equal(t, sumTrader["protection_monitor_state"], status["protection_monitor_state"])

	wStart := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
		"/api/traders/"+traderID+"/start-context", "", gin.Params{{Key: "id", Value: traderID}})
	require.Equal(t, http.StatusOK, wStart.Code, wStart.Body.String())
	var startCtx map[string]any
	require.NoError(t, json.Unmarshal(wStart.Body.Bytes(), &startCtx))
	assert.Equal(t, sumTrader["keeper_state"], startCtx["keeper_state"], "keeper_state same-source on start-context")
	startPositions := startCtx["positions"].([]any)
	require.Len(t, startPositions, 1)
	sp := startPositions[0].(map[string]any)
	assertPartial(t, sp["protection"].(map[string]any), "start-context protection")
	handover := sp["handover"].(map[string]any)
	assert.NotEqual(t, "add_protection", handover["default"], "P4: partial TP with sufficient SL must not offer add_protection")
	for _, choice := range handover["choices"].([]any) {
		assert.NotEqual(t, "add_protection", choice, "P4: choices must not include add_protection when SL is sufficient")
	}
}
