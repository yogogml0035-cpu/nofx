package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader"
	"nofx/trader/gate/gatefake"
	"nofx/trader/types"
)

const handoverAPIKey = "key-handover"

// fullStopOrder is a close-long-position trigger that covers the whole
// position, the shape Gate returns for a full stop.
func fullStopOrder(id int64, contract, price string) map[string]interface{} {
	return map[string]interface{}{
		"id": id, "id_string": fmt.Sprintf("%d", id), "order_type": "close-long-position", "status": "open",
		"initial": map[string]interface{}{
			"contract": contract, "size": 10000, "amount": "", "price": "0", "tif": "ioc",
			"is_reduce_only": true, "close": true,
		},
		"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": price, "rule": 2},
	}
}

// fullTakeProfitOrder is the matching full take-profit trigger.
func fullTakeProfitOrder(id int64, contract, price string) map[string]interface{} {
	return map[string]interface{}{
		"id": id, "id_string": fmt.Sprintf("%d", id), "order_type": "close-long-position", "status": "open",
		"initial": map[string]interface{}{
			"contract": contract, "size": 10000, "amount": "", "price": "0", "tif": "ioc",
			"is_reduce_only": true, "close": true,
		},
		"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": price, "rule": 1},
	}
}

type handoverContextResponse struct {
	ContextID       string `json:"context_id"`
	RequestID       string `json:"request_id"`
	ExpiresAt       int64  `json:"expires_at"`
	ValidForSeconds int64  `json:"valid_for_seconds"`
	Strategy        struct {
		ID      string `json:"id"`
		Version int64  `json:"version"`
	} `json:"strategy"`
	Account struct {
		ExposureKnown    bool               `json:"exposure_known"`
		PositionNotional float64            `json:"position_notional"`
		BySymbol         map[string]float64 `json:"by_symbol"`
	} `json:"account"`
	Positions []struct {
		LifecycleID string  `json:"lifecycle_id"`
		Symbol      string  `json:"symbol"`
		Contract    string  `json:"contract"`
		Side        string  `json:"side"`
		Quantity    float64 `json:"quantity"`
		EntryPrice  float64 `json:"entry_price"`
		MarkPrice   float64 `json:"mark_price"`
		MarkTime    int64   `json:"mark_time"`
		Origin      string  `json:"origin"`
		Protection  struct {
			Status        string  `json:"status"`
			StopLoss      float64 `json:"stop_loss"`
			TakeProfit    float64 `json:"take_profit"`
			CoverageValid bool    `json:"coverage_valid"`
			Readable      bool    `json:"readable"`
		} `json:"protection"`
		PendingOrders []struct {
			OrderID           string  `json:"order_id"`
			WorstCaseExposure float64 `json:"worst_case_exposure"`
		} `json:"pending_orders"`
		Permissions struct {
			Visible bool `json:"visible"`
			Manage  bool `json:"manage"`
			AddRisk bool `json:"add_risk"`
		} `json:"permissions"`
		Restriction struct {
			Type   string `json:"type"`
			Active bool   `json:"active"`
		} `json:"restriction"`
		Handover struct {
			Candidate bool     `json:"candidate"`
			Default   string   `json:"default"`
			Choices   []string `json:"choices"`
		} `json:"handover"`
		ExposureKnown   bool `json:"exposure_known"`
		ConflictPending bool `json:"conflict_pending"`
	} `json:"positions"`
	Risk struct {
		ExposureKnown  bool `json:"exposure_known"`
		AddRiskAllowed bool `json:"add_risk_allowed"`
	} `json:"risk"`
}

func (e *authorityAPIEnv) handoverTrader(t *testing.T, traderID string) *store.Exchange {
	t.Helper()
	resetStartContextCache()
	e.hermeticModel(t)
	ex := e.addExchange(authorityAPIUser, "ex-"+traderID, handoverAPIKey, 58000910, "gate")
	e.addTrader(authorityAPIUser, traderID, ex.ID, "Handover "+traderID)
	return ex
}

// hermeticModel points the test model at a local server that always fails, so
// a started trader never reaches a real provider from a test.
func (e *authorityAPIEnv) hermeticModel(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, e.s.store.GormDB().Model(&store.AIModel{}).
		Where("id = ?", "model-"+authorityAPIUser).Update("custom_api_url", srv.URL).Error)
}

func fetchStartContext(t *testing.T, e *authorityAPIEnv, traderID string) handoverContextResponse {
	t.Helper()
	w := callHandlerAs(t, e.s.handleStartContext, authorityAPIUser, http.MethodGet,
		"/api/traders/"+traderID+"/start-context", "", gin.Params{{Key: "id", Value: traderID}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var response handoverContextResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	return response
}

func confirmStart(t *testing.T, e *authorityAPIEnv, traderID, body string) int {
	t.Helper()
	w := callHandlerAs(t, e.s.handleStartTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/"+traderID+"/start", body, gin.Params{{Key: "id", Value: traderID}})
	return w.Code
}

// stopStartedTrader joins the loop a confirmation started before the test's
// temp dir goes away. RemoveTrader only stops a loop that already reports
// running, so the helper waits for the loop, stops it, and then waits for the
// run-exited revoke the start goroutine writes after Run returns.
func stopStartedTrader(t *testing.T, env *authorityAPIEnv, traderID string) {
	t.Helper()
	at, err := env.s.traderManager.GetTrader(traderID)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		running, _ := at.GetStatus()["is_running"].(bool)
		return running
	}, 10*time.Second, 10*time.Millisecond, "the started loop never went live")
	at.Stop()
	cfg, err := env.s.store.Trader().GetFullConfig(authorityAPIUser, traderID)
	require.NoError(t, err)
	require.NotEmpty(t, cfg.Exchange.AccountKey, "the start bound the account")
	require.Eventually(t, func() bool {
		grant, err := env.s.store.AccountExecution().Get(cfg.Exchange.AccountKey)
		return err == nil && grant != nil && grant.Status == store.AccountExecutionRevoked
	}, 10*time.Second, 10*time.Millisecond, "the run-exited revoke was not written")
	env.s.traderManager.RemoveTrader(traderID)
}

// failReadBackProxy forwards every request to the fake but answers each
// trigger-order read after the first trigger-order placement with 500, so no
// read-back can prove the stop that was just placed.
func failReadBackProxy(t *testing.T, target string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(target)
	require.NoError(t, err)
	var placed atomic.Bool
	proxy := httputil.NewSingleHostReverseProxy(parsed)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/price_orders") {
			placed.Store(true)
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/price_orders") && placed.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"label":"SERVER_ERROR","message":"trigger order read refused"}`))
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	proxyURL, err := url.Parse(srv.URL)
	require.NoError(t, err)
	return proxyURL
}

// AC-01/AC-02/AC-16: the context lists the account's position with its origin,
// protection, pending orders, permissions, choices, risk and the pending
// strategy version; the confirmation takes it over in one transaction and adds
// only a management period, never a fill or an order.
func TestStartContextAndConfirmTakeOverAPosition(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-handover")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
		fullStopOrder(9001, "BTC_USDT", "49000"), fullTakeProfitOrder(9002, "BTC_USDT", "52000"),
	})
	env.fake.SetOpenOrders(handoverAPIKey, []map[string]interface{}{
		{"id": 7001, "contract": "BTC_USDT", "size": "1000", "left": "1000", "price": "48000", "status": "open", "is_reduce_only": false},
	})

	response := fetchStartContext(t, env, "trader-handover")
	assert.NotEmpty(t, response.ContextID)
	assert.NotEmpty(t, response.RequestID)
	assert.Equal(t, int64(60), response.ValidForSeconds)
	assert.Equal(t, int64(1), response.Strategy.Version)
	require.Len(t, response.Positions, 1)
	position := response.Positions[0]
	assert.Equal(t, "BTCUSDT", position.Contract)
	assert.Equal(t, "external", position.Origin)
	assert.Equal(t, "both_active", position.Protection.Status)
	assert.True(t, position.Protection.CoverageValid)
	assert.True(t, position.Protection.Readable)
	assert.Equal(t, 49000.0, position.Protection.StopLoss)
	require.Len(t, position.PendingOrders, 1)
	assert.Equal(t, "7001", position.PendingOrders[0].OrderID)
	assert.True(t, position.Permissions.Visible)
	assert.True(t, position.Permissions.Manage)
	assert.True(t, position.Permissions.AddRisk)
	assert.Equal(t, "take_over", position.Handover.Default)
	assert.Contains(t, position.Handover.Choices, "take_over")
	assert.Contains(t, position.Handover.Choices, "manual_only")
	assert.Contains(t, position.Handover.Choices, "close")
	assert.True(t, response.Risk.ExposureKnown)
	assert.True(t, response.Risk.AddRiskAllowed)
	assert.InDelta(t, 50100.0, response.Account.PositionNotional, 0.001)

	body := fmt.Sprintf(`{"request_id":"req-1","context_id":%q,"decisions":[]}`, response.ContextID)
	assert.Equal(t, http.StatusOK, confirmStart(t, env, "trader-handover", body))

	// The lifecycle carries one open period with the handover mark.
	lifecycles, err := env.s.store.PositionManagement().ListOpenByAccount(env.key("58000910"))
	require.NoError(t, err)
	require.Len(t, lifecycles, 1)
	assert.Equal(t, "trader-handover", lifecycles[0].ManagerTraderID)
	assert.True(t, lifecycles[0].CanManage)
	periods, err := env.s.store.PositionManagement().ListPeriods(lifecycles[0].ID)
	require.NoError(t, err)
	require.Len(t, periods, 1)
	assert.Equal(t, "trader-handover", periods[0].TraderID)
	assert.Equal(t, store.PeriodStartTakeover, periods[0].Origin)
	assert.InDelta(t, 50100.0, periods[0].MarkPrice, 0.001)
	assert.InDelta(t, 1.0, periods[0].MarkQuantity, 0.001)
	assert.Positive(t, periods[0].MarkTime)

	// AC-16: no fill and no order record were fabricated by the handover.
	var orders, fills int64
	require.NoError(t, env.s.store.GormDB().Table("trader_orders").Count(&orders).Error)
	require.NoError(t, env.s.store.GormDB().Table("trader_fills").Count(&fills).Error)
	assert.Zero(t, orders)
	assert.Zero(t, fills)

	// The run intent and the adopted snapshot were written in the same commit.
	row, err := env.s.store.Trader().GetByID("trader-handover")
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredRunning, row.DesiredState)
	assert.Equal(t, int64(1), row.RunStrategyVersion)
	grant, err := env.s.store.AccountExecution().Get(env.key("58000910"))
	require.NoError(t, err)
	require.NotNil(t, grant)
	assert.Equal(t, store.AccountExecutionGranted, grant.Status)
	// AC-02: the start transaction leaves the same audit rows as a standalone grant.
	events, err := env.s.store.AccountExecution().ListAudit(env.key("58000910"))
	require.NoError(t, err)
	require.Len(t, events, 1, "the start transaction records the grant it wrote")
	assert.Equal(t, store.AccountAuditGranted, events[0].Event)
	assert.Equal(t, "trader-handover", events[0].TraderID)
	assert.Equal(t, grant.Epoch, events[0].Epoch)

	stopStartedTrader(t, env, "trader-handover")
}

// AC-03: a position, a strategy version or the 60-second window changing
// refuses the old confirmation with 409 STATE_CHANGED and executes nothing.
func TestStartConfirmationRefusesDrift(t *testing.T) {
	t.Run("position changed", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-drift")
		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
		})
		env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{fullStopOrder(9001, "BTC_USDT", "49000"), fullTakeProfitOrder(9002, "BTC_USDT", "52000")})
		response := fetchStartContext(t, env, "trader-drift")
		beforeLifecycles := listOpenLifecycles(t, env, "58000910")

		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "20000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
		})
		body := fmt.Sprintf(`{"request_id":"req-drift","context_id":%q,"decisions":[]}`, response.ContextID)
		w := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
			"/api/traders/trader-drift/start", body, gin.Params{{Key: "id", Value: "trader-drift"}})
		assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "STATE_CHANGED")
		assert.Contains(t, w.Body.String(), "positions_changed")
		lifecycles, err := env.s.store.PositionManagement().ListOpenByAccount(env.key("58000910"))
		require.NoError(t, err)
		assert.Equal(t, beforeLifecycles, lifecycles, "refused confirmation wrote no lifecycle changes")
		grant, err := env.s.store.AccountExecution().Get(env.key("58000910"))
		require.NoError(t, err)
		assert.Nil(t, grant)
		assert.Zero(t, env.fake.WriteCount(handoverAPIKey), "no exchange write was sent")
	})

	t.Run("expired", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-expired")
		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
		})
		env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{fullStopOrder(9001, "BTC_USDT", "49000"), fullTakeProfitOrder(9002, "BTC_USDT", "52000")})
		response := fetchStartContext(t, env, "trader-expired")
		snapshot, ok := getStartContext(response.ContextID)
		require.True(t, ok)
		snapshot.CreatedAt = time.Now().Add(-2 * startContextTTL)

		body := fmt.Sprintf(`{"request_id":"req-expired","context_id":%q,"decisions":[]}`, response.ContextID)
		w := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
			"/api/traders/trader-expired/start", body, gin.Params{{Key: "id", Value: "trader-expired"}})
		assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "expired")
	})

	t.Run("strategy version changed", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-version")
		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
		})
		env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
			fullStopOrder(9601, "BTC_USDT", "49000"), fullTakeProfitOrder(9602, "BTC_USDT", "52000"),
		})
		response := fetchStartContext(t, env, "trader-version")
		require.NoError(t, env.s.store.GormDB().Exec("UPDATE strategies SET version = version + 1 WHERE id = ?",
			"strategy-"+authorityAPIUser).Error)

		body := fmt.Sprintf(`{"request_id":"req-version","context_id":%q,"decisions":[]}`, response.ContextID)
		w := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
			"/api/traders/trader-version/start", body, gin.Params{{Key: "id", Value: "trader-version"}})
		assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "version_changed")
	})
}

func listOpenLifecycles(t *testing.T, env *authorityAPIEnv, uid string) []store.PositionLifecycle {
	t.Helper()
	lifecycles, err := env.s.store.PositionManagement().ListOpenByAccount(env.key(uid))
	require.NoError(t, err)
	return lifecycles
}

// assertDriftWroteNothing checks that a refused confirmation made no lifecycle
// or period changes and left no grant or exchange write on the account, beyond
// the observations start-context already persisted.
func assertDriftWroteNothing(t *testing.T, env *authorityAPIEnv, apiKey, uid string, beforeLifecycles []store.PositionLifecycle) {
	t.Helper()
	lifecycles := listOpenLifecycles(t, env, uid)
	assert.Equal(t, beforeLifecycles, lifecycles, "no lifecycle was written or changed by confirmation")
	for _, lc := range lifecycles {
		periods, err := env.s.store.PositionManagement().ListPeriods(lc.ID)
		require.NoError(t, err)
		assert.Empty(t, periods, "no management period was opened by confirmation")
	}
	grant, err := env.s.store.AccountExecution().Get(env.key(uid))
	require.NoError(t, err)
	assert.Nil(t, grant, "no grant was written")
	assert.Zero(t, env.fake.WriteCount(apiKey), "no exchange write was sent")
}

// AC-03: the protection, the pending orders and the bound account are part of
// the reviewed state. A drift on any of them refuses the old confirmation
// with 409 STATE_CHANGED and leaves the account untouched.
func TestStartConfirmationRefusesProtectionPendingAndAccountDrift(t *testing.T) {
	position := []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	}
	protected := []map[string]interface{}{
		fullStopOrder(9801, "BTC_USDT", "49000"), fullTakeProfitOrder(9802, "BTC_USDT", "52000"),
	}
	cases := []struct {
		name   string
		reason string
		drift  func(env *authorityAPIEnv)
	}{
		{name: "stop removed", reason: "protection_changed", drift: func(env *authorityAPIEnv) {
			env.fake.SetPriceOrders(handoverAPIKey, nil)
		}},
		{name: "stop moved", reason: "protection_changed", drift: func(env *authorityAPIEnv) {
			env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
				fullStopOrder(9801, "BTC_USDT", "48500"), fullTakeProfitOrder(9802, "BTC_USDT", "52000"),
			})
		}},
		{name: "protection unreadable", reason: "protection_changed", drift: func(env *authorityAPIEnv) {
			env.fake.FailPriceOrders(handoverAPIKey, http.StatusInternalServerError)
		}},
		{name: "pending order added", reason: "pending_orders_changed", drift: func(env *authorityAPIEnv) {
			env.fake.SetOpenOrders(handoverAPIKey, []map[string]interface{}{
				{"id": 7101, "contract": "BTC_USDT", "size": "1000", "left": "1000", "price": "48000", "status": "open"},
			})
		}},
		{name: "pending orders unreadable", reason: "pending_orders_changed", drift: func(env *authorityAPIEnv) {
			env.fake.FailOpenOrders(handoverAPIKey, http.StatusInternalServerError)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newAuthorityAPIEnv(t)
			env.handoverTrader(t, "trader-drift")
			env.fake.SetPositions(handoverAPIKey, position)
			env.fake.SetPriceOrders(handoverAPIKey, protected)
			response := fetchStartContext(t, env, "trader-drift")
			beforeLifecycles := listOpenLifecycles(t, env, "58000910")
			tc.drift(env)

			body := fmt.Sprintf(`{"request_id":"req-drift","context_id":%q,"decisions":[]}`, response.ContextID)
			w := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
				"/api/traders/trader-drift/start", body, gin.Params{{Key: "id", Value: "trader-drift"}})
			assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), "STATE_CHANGED")
			assert.Contains(t, w.Body.String(), tc.reason)
			assertDriftWroteNothing(t, env, handoverAPIKey, "58000910", beforeLifecycles)
		})
	}

	t.Run("trader rebound to another account", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-rebound")
		env.fake.SetPositions(handoverAPIKey, position)
		env.fake.SetPriceOrders(handoverAPIKey, protected)
		response := fetchStartContext(t, env, "trader-rebound")
		beforeOriginal := listOpenLifecycles(t, env, "58000910")
		beforeOther := listOpenLifecycles(t, env, "58000911")

		// The trader is rebound to another exchange account that holds the
		// same position, so only the account key tells the two apart.
		const otherKey = "key-handover-other"
		other := env.addExchange(authorityAPIUser, "ex-rebound-other", otherKey, 58000911, "gate")
		env.fake.SetPositions(otherKey, position)
		env.fake.SetPriceOrders(otherKey, protected)
		require.NoError(t, env.s.store.GormDB().Model(&store.Trader{}).
			Where("id = ?", "trader-rebound").Update("exchange_id", other.ID).Error)

		body := fmt.Sprintf(`{"request_id":"req-rebound","context_id":%q,"decisions":[]}`, response.ContextID)
		w := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
			"/api/traders/trader-rebound/start", body, gin.Params{{Key: "id", Value: "trader-rebound"}})
		assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "account_changed")
		assertDriftWroteNothing(t, env, handoverAPIKey, "58000910", beforeOriginal)
		assertDriftWroteNothing(t, env, otherKey, "58000911", beforeOther)
	})
}

// AC-04: a BTC-only trader may manage a verified, protected ETH position but
// may not add ETH risk.
func TestStartContextManageWithoutAddRisk(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	resetStartContextCache()
	env.hermeticModel(t)
	ex := env.addExchange(authorityAPIUser, "ex-mixed", handoverAPIKey, 58000910, "gate")
	env.addTrader(authorityAPIUser, "trader-mixed", ex.ID, "Mixed")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "ETH_USDT", Size: "10000", EntryPrice: "3000", MarkPrice: "3010", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
		fullStopOrder(9101, "ETH_USDT", "2900"), fullTakeProfitOrder(9102, "ETH_USDT", "3200"),
	})

	response := fetchStartContext(t, env, "trader-mixed")
	require.Len(t, response.Positions, 1)
	position := response.Positions[0]
	assert.True(t, position.Permissions.Visible)
	assert.True(t, position.Permissions.Manage, "a verified stop makes the position manageable")
	assert.False(t, position.Permissions.AddRisk, "ETH is outside the BTC-only candidate universe")

	body := fmt.Sprintf(`{"request_id":"req-mixed","context_id":%q,"decisions":[]}`, response.ContextID)
	assert.Equal(t, http.StatusOK, confirmStart(t, env, "trader-mixed", body))

	lifecycles, err := env.s.store.PositionManagement().ListOpenByAccount(env.key("58000910"))
	require.NoError(t, err)
	require.Len(t, lifecycles, 1)
	assert.Equal(t, "trader-mixed", lifecycles[0].ManagerTraderID)
	assert.True(t, lifecycles[0].CanManage)
	assert.False(t, lifecycles[0].CanAddRisk)
	stopStartedTrader(t, env, "trader-mixed")
}

// AC-05: a manual-only restriction follows the lifecycle across a trader
// rotation, and the position still counts in account risk.
func TestManualOnlySurvivesTraderRotation(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	resetStartContextCache()
	env.hermeticModel(t)
	ex := env.addExchange(authorityAPIUser, "ex-rotation", handoverAPIKey, 58000910, "gate")
	env.addTrader(authorityAPIUser, "trader-first", ex.ID, "First")
	env.addTrader(authorityAPIUser, "trader-second", ex.ID, "Second")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "ETH_USDT", Size: "10000", EntryPrice: "3000", MarkPrice: "3010", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
		fullStopOrder(9201, "ETH_USDT", "2900"), fullTakeProfitOrder(9202, "ETH_USDT", "3200"),
	})

	first := fetchStartContext(t, env, "trader-first")
	require.Len(t, first.Positions, 1)
	body := fmt.Sprintf(`{"request_id":"req-manual","context_id":%q,"decisions":[{"lifecycle_id":%q,"choice":"manual_only"}]}`,
		first.ContextID, first.Positions[0].LifecycleID)
	assert.Equal(t, http.StatusOK, confirmStart(t, env, "trader-first", body))
	stopStartedTrader(t, env, "trader-first")

	// The next trader sees the same restriction and may not take the position over.
	second := fetchStartContext(t, env, "trader-second")
	require.Len(t, second.Positions, 1)
	position := second.Positions[0]
	assert.Equal(t, store.LifecycleRestrictionManualOnly, position.Restriction.Type)
	assert.True(t, position.Restriction.Active)
	assert.Equal(t, "manual_only", position.Handover.Default)
	assert.Equal(t, []string{"manual_only"}, position.Handover.Choices)
	assert.False(t, position.Permissions.Manage)
	assert.InDelta(t, 3010.0, second.Account.PositionNotional, 0.001, "ETH still counts in account risk")

	body = fmt.Sprintf(`{"request_id":"req-manual-2","context_id":%q,"decisions":[]}`, second.ContextID)
	assert.Equal(t, http.StatusOK, confirmStart(t, env, "trader-second", body))
	lifecycles, err := env.s.store.PositionManagement().ListOpenByAccount(env.key("58000910"))
	require.NoError(t, err)
	require.Len(t, lifecycles, 1)
	assert.Equal(t, store.LifecycleRestrictionManualOnly, lifecycles[0].Restriction)
	periods, err := env.s.store.PositionManagement().ListPeriods(lifecycles[0].ID)
	require.NoError(t, err)
	for _, period := range periods {
		assert.NotEqual(t, "trader-second", period.TraderID, "the restriction was not silently taken over")
	}
	stopStartedTrader(t, env, "trader-second")
}

// AC-06: a first external position with no valid stop allows the start, counts
// the risk and is neither taken over nor closed when the user does not choose.
func TestFirstExternalNoStopWaitsForAChoice(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-nostop")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, nil)

	response := fetchStartContext(t, env, "trader-nostop")
	require.Len(t, response.Positions, 1)
	position := response.Positions[0]
	assert.Equal(t, "missing", position.Protection.Status)
	assert.Empty(t, position.Handover.Default)
	assert.ElementsMatch(t, []string{"add_protection", "close", "manual_only"}, position.Handover.Choices)
	assert.False(t, position.Permissions.Manage)
	assert.True(t, response.Risk.ExposureKnown)
	assert.InDelta(t, 50100.0, response.Account.PositionNotional, 0.001)

	body := fmt.Sprintf(`{"request_id":"req-nostop","context_id":%q,"decisions":[]}`, response.ContextID)
	assert.Equal(t, http.StatusOK, confirmStart(t, env, "trader-nostop", body))
	lifecycles, err := env.s.store.PositionManagement().ListOpenByAccount(env.key("58000910"))
	require.NoError(t, err)
	require.Len(t, lifecycles, 1)
	assert.Empty(t, lifecycles[0].ManagerTraderID, "no automatic takeover")
	periods, err := env.s.store.PositionManagement().ListPeriods(lifecycles[0].ID)
	require.NoError(t, err)
	assert.Empty(t, periods)
	assert.Zero(t, env.fake.WriteCount(handoverAPIKey), "no close or protection order was sent")
	stopStartedTrader(t, env, "trader-nostop")
}

// AC-07: added protection hands over only after a read-back proves coverage.
func TestAddProtectionHandsOverAfterReadBack(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-protect")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, nil)

	response := fetchStartContext(t, env, "trader-protect")
	require.Len(t, response.Positions, 1)
	body := fmt.Sprintf(`{"request_id":"req-protect","context_id":%q,"decisions":[{"lifecycle_id":%q,"choice":"add_protection","stop_loss":49000}]}`,
		response.ContextID, response.Positions[0].LifecycleID)
	assert.Equal(t, http.StatusOK, confirmStart(t, env, "trader-protect", body))

	lifecycles, err := env.s.store.PositionManagement().ListOpenByAccount(env.key("58000910"))
	require.NoError(t, err)
	require.Len(t, lifecycles, 1)
	assert.Equal(t, "trader-protect", lifecycles[0].ManagerTraderID)
	assert.Empty(t, lifecycles[0].PendingChoice)
	periods, err := env.s.store.PositionManagement().ListPeriods(lifecycles[0].ID)
	require.NoError(t, err)
	require.Len(t, periods, 1, "the handover happened after the read-back proved coverage")
	assert.Positive(t, env.fake.WriteCount(handoverAPIKey), "the protective order was submitted")
	stopStartedTrader(t, env, "trader-protect")
}

// AC-02: a period opened after the protection read-back is anchored on a mark
// read at handover time, never on the reviewed snapshot's mark.
func TestAddProtectionMarkStaleness(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-stale-mark")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, nil)
	response := fetchStartContext(t, env, "trader-stale-mark")
	require.Len(t, response.Positions, 1)
	// The user reviewed the context 31048 ms ago: that mark is too old to
	// anchor a handover.
	snapshot, ok := getStartContext(response.ContextID)
	require.True(t, ok)
	snapshot.Positions[0].MarkTime = time.Now().Add(-31048 * time.Millisecond).UnixMilli()

	body := fmt.Sprintf(`{"request_id":"req-stale-mark","context_id":%q,"decisions":[{"lifecycle_id":%q,"choice":"add_protection","stop_loss":49000}]}`,
		response.ContextID, response.Positions[0].LifecycleID)
	assert.Equal(t, http.StatusOK, confirmStart(t, env, "trader-stale-mark", body))

	lifecycles, err := env.s.store.PositionManagement().ListOpenByAccount(env.key("58000910"))
	require.NoError(t, err)
	require.Len(t, lifecycles, 1)
	assert.Equal(t, "trader-stale-mark", lifecycles[0].ManagerTraderID)
	periods, err := env.s.store.PositionManagement().ListPeriods(lifecycles[0].ID)
	require.NoError(t, err)
	require.Len(t, periods, 1, "the protection was covered, so the position was handed over")
	age := time.Now().UnixMilli() - periods[0].MarkTime
	assert.LessOrEqual(t, age, handoverMarkMaxStalenessMs, "the period is anchored on a mark read at handover time")
	assert.InDelta(t, 50100.0, periods[0].MarkPrice, 0.001)
	stopStartedTrader(t, env, "trader-stale-mark")
}

// AC-07: a protection read-back that cannot prove coverage leaves the position
// pending and does not change who manages it. The trigger-order read answers
// while the context and the confirmation are reviewed and fails once the stop
// has been placed.
func TestAddProtectionStaysPendingWhenTheReadBackFails(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-protect-fail")
	proxyURL := failReadBackProxy(t, env.fake.URL)
	t.Setenv("GATE_API_BASE_PATH", proxyURL.String())
	key := store.DeriveAccountKey("gate", proxyURL.Host, "58000910")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, nil)
	response := fetchStartContext(t, env, "trader-protect-fail")
	require.Len(t, response.Positions, 1)

	body := fmt.Sprintf(`{"request_id":"req-protect-fail","context_id":%q,"decisions":[{"lifecycle_id":%q,"choice":"add_protection","stop_loss":49000}]}`,
		response.ContextID, response.Positions[0].LifecycleID)
	w := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-protect-fail/start", body, gin.Params{{Key: "id", Value: "trader-protect-fail"}})
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var confirmed struct {
		Handover struct {
			TakenOver     []string `json:"taken_over"`
			AddProtection []string `json:"add_protection"`
			Protections   []string `json:"protection_results"`
		} `json:"handover"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &confirmed))
	assert.Equal(t, []string{response.Positions[0].LifecycleID}, confirmed.Handover.AddProtection, "the choice stays pending")
	assert.Empty(t, confirmed.Handover.TakenOver)
	require.Len(t, confirmed.Handover.Protections, 1)
	assert.True(t, strings.HasPrefix(confirmed.Handover.Protections[0], response.Positions[0].LifecycleID+": "),
		"the failure is reported for the lifecycle: %v", confirmed.Handover.Protections)
	lifecycles, err := env.s.store.PositionManagement().ListOpenByAccount(key)
	require.NoError(t, err)
	require.Len(t, lifecycles, 1)
	assert.Empty(t, lifecycles[0].ManagerTraderID, "the management right is unchanged")
	assert.Equal(t, "add_protection", lifecycles[0].PendingChoice)
	assert.Positive(t, env.fake.WriteCount(handoverAPIKey), "the protective order was submitted")
	periods, err := env.s.store.PositionManagement().ListPeriods(lifecycles[0].ID)
	require.NoError(t, err)
	assert.Empty(t, periods)
	stopStartedTrader(t, env, "trader-protect-fail")
}

// AC-08: a confirmed close submits only against the reviewed position, checks
// the fill and keeps the original lifecycle readable. Cancelling writes nothing.
func TestConfirmedCloseAndCancel(t *testing.T) {
	t.Run("close", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-close")
		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
		})
		env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
			fullStopOrder(9301, "BTC_USDT", "49000"), fullTakeProfitOrder(9302, "BTC_USDT", "52000"),
		})
		response := fetchStartContext(t, env, "trader-close")
		require.Len(t, response.Positions, 1)
		body := fmt.Sprintf(`{"request_id":"req-close","context_id":%q,"decisions":[{"lifecycle_id":%q,"choice":"close"}]}`,
			response.ContextID, response.Positions[0].LifecycleID)
		assert.Equal(t, http.StatusOK, confirmStart(t, env, "trader-close", body))

		lifecycles, err := env.s.store.PositionManagement().ListOpenByAccount(env.key("58000910"))
		require.NoError(t, err)
		assert.Empty(t, lifecycles, "the closed lifecycle is no longer open")
		var closed []store.PositionLifecycle
		require.NoError(t, env.s.store.GormDB().Where("account_key = ?", env.key("58000910")).Find(&closed).Error)
		require.Len(t, closed, 1)
		assert.Equal(t, "confirmed_close", closed[0].EndReason)
		periods, err := env.s.store.PositionManagement().ListPeriods(closed[0].ID)
		require.NoError(t, err)
		assert.Empty(t, periods, "a close never fabricates a management period")
		assert.Positive(t, env.fake.WriteCount(handoverAPIKey), "the close order was submitted")
		stopStartedTrader(t, env, "trader-close")
	})

	t.Run("cancel", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-cancel")
		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
		})
		env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
			fullStopOrder(9401, "BTC_USDT", "49000"), fullTakeProfitOrder(9402, "BTC_USDT", "52000"),
		})
		response := fetchStartContext(t, env, "trader-cancel")
		beforeLifecycles := listOpenLifecycles(t, env, "58000910")
		body := fmt.Sprintf(`{"request_id":"req-cancel","context_id":%q,"cancel":true}`, response.ContextID)
		assert.Equal(t, http.StatusOK, confirmStart(t, env, "trader-cancel", body))
		lifecycles, err := env.s.store.PositionManagement().ListOpenByAccount(env.key("58000910"))
		require.NoError(t, err)
		assert.Equal(t, beforeLifecycles, lifecycles, "cancel writes no lifecycle changes")
		grant, err := env.s.store.AccountExecution().Get(env.key("58000910"))
		require.NoError(t, err)
		assert.Nil(t, grant)
		assert.Zero(t, env.fake.WriteCount(handoverAPIKey))
	})

	t.Run("unfilled close stays open", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-unfilled")
		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
		})
		env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
			fullStopOrder(9701, "BTC_USDT", "49000"), fullTakeProfitOrder(9702, "BTC_USDT", "52000"),
		})
		env.fake.SetOrderStatus(handoverAPIKey,
			`{"id":123,"status":"open","finish_as":"","left":"10","size":"10","fill_price":"0"}`)
		response := fetchStartContext(t, env, "trader-unfilled")
		body := fmt.Sprintf(`{"request_id":"req-unfilled","context_id":%q,"decisions":[{"lifecycle_id":%q,"choice":"close"}]}`,
			response.ContextID, response.Positions[0].LifecycleID)
		assert.Equal(t, http.StatusOK, confirmStart(t, env, "trader-unfilled", body))

		lifecycles, err := env.s.store.PositionManagement().ListOpenByAccount(env.key("58000910"))
		require.NoError(t, err)
		require.Len(t, lifecycles, 1, "an unfilled close does not end the lifecycle")
		assert.Equal(t, "close", lifecycles[0].PendingChoice)
		stopStartedTrader(t, env, "trader-unfilled")
	})
}

// AC-15: a pending BTC order makes that contract conflict-pending while ETH
// stays independently verifiable; an unbounded exposure blocks new risk for
// the whole account.
func TestPendingOrdersLimitTheScope(t *testing.T) {
	t.Run("boundable BTC order", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-pending")
		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
			{Contract: "ETH_USDT", Size: "10000", EntryPrice: "3000", MarkPrice: "3010", Leverage: "3"},
		})
		env.fake.SetOpenOrders(handoverAPIKey, []map[string]interface{}{
			{"id": 7001, "contract": "BTC_USDT", "size": "1000", "left": "1000", "price": "48000", "status": "open"},
		})
		response := fetchStartContext(t, env, "trader-pending")
		require.Len(t, response.Positions, 2)
		conflict := map[string]bool{}
		for _, position := range response.Positions {
			conflict[position.Contract] = position.ConflictPending
		}
		assert.True(t, conflict["BTCUSDT"], "the pending BTC order makes the contract conflict-pending")
		assert.False(t, conflict["ETHUSDT"], "ETH has no pending order")
		assert.True(t, response.Risk.ExposureKnown)
		assert.True(t, response.Risk.AddRiskAllowed)
	})

	t.Run("unbounded exposure", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, "trader-unknown")
		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
		})
		env.fake.SetOpenOrders(handoverAPIKey, []map[string]interface{}{
			{"id": 7002, "contract": "BTC_USDT", "size": "1000", "left": "1000", "price": "0", "status": "open"},
		})
		env.fake.FailOpenOrders(handoverAPIKey, http.StatusInternalServerError)
		response := fetchStartContext(t, env, "trader-unknown")
		require.Len(t, response.Positions, 1)
		assert.False(t, response.Positions[0].ExposureKnown)
		assert.False(t, response.Risk.ExposureKnown)
		assert.False(t, response.Risk.AddRiskAllowed, "an unknown account exposure forbids new risk account-wide")
	})
}

// AC-02: a handover mark must exist and be no older than 30 seconds.
func TestHandoverMarkStaleness(t *testing.T) {
	now := time.Now().UnixMilli()
	assert.True(t, handoverMarkUsable(50100, now, now))
	assert.True(t, handoverMarkUsable(50100, now-30_000, now))
	assert.False(t, handoverMarkUsable(50100, now-30_001, now), "a stale mark is not used")
	assert.False(t, handoverMarkUsable(0, now, now), "a missing mark is not used")
	assert.False(t, handoverMarkUsable(50100, 0, now), "an unknown mark time is not used")
	assert.False(t, handoverMarkUsable(50100, now+1, now), "a future mark time is not used")
}

// AC-12: a timed no-touch survives a re-read, can be lifted early, and the
// lift bumps the revision so an old plan never revives.
func TestPositionManagementNoTouchAndLift(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-manage")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
		fullStopOrder(9501, "BTC_USDT", "49000"), fullTakeProfitOrder(9502, "BTC_USDT", "52000"),
	})
	response := fetchStartContext(t, env, "trader-manage")
	require.Len(t, response.Positions, 1)
	lifecycleID := response.Positions[0].LifecycleID
	body := fmt.Sprintf(`{"request_id":"req-manage","context_id":%q,"decisions":[]}`, response.ContextID)
	require.Equal(t, http.StatusOK, confirmStart(t, env, "trader-manage", body))
	lifecycle, err := env.s.store.PositionManagement().GetLifecycle(lifecycleID)
	require.NoError(t, err)
	require.NotNil(t, lifecycle)
	revisionBefore := lifecycle.Revision

	callManagement := func(body string) int {
		w := callHandlerAs(t, env.s.handlePositionManagement, authorityAPIUser, http.MethodPost,
			"/api/traders/trader-manage/positions/"+lifecycleID+"/management", body,
			gin.Params{{Key: "id", Value: "trader-manage"}, {Key: "lifecycle", Value: lifecycleID}})
		return w.Code
	}

	// A one-hour no-touch is stored on the lifecycle.
	until := time.Now().Add(time.Hour).UnixMilli()
	assert.Equal(t, http.StatusOK, callManagement(fmt.Sprintf(
		`{"request_id":"m1","restriction":"no_touch","until":%d,"expected_revision":%d}`, until, revisionBefore)))
	lifecycle, err = env.s.store.PositionManagement().GetLifecycle(lifecycleID)
	require.NoError(t, err)
	assert.Equal(t, store.LifecycleRestrictionNoTouch, lifecycle.Restriction)
	assert.Equal(t, until, lifecycle.RestrictionUntil)
	assert.True(t, lifecycle.RestrictionActive(time.Now().UnixMilli()))
	assert.Equal(t, revisionBefore+1, lifecycle.Revision)

	// A lift against a stale revision is refused.
	assert.Equal(t, http.StatusConflict, callManagement(
		`{"request_id":"m2","restriction":"none","expected_revision":1}`))

	// The lift re-reads the position and bumps the revision again.
	assert.Equal(t, http.StatusOK, callManagement(fmt.Sprintf(
		`{"request_id":"m3","restriction":"none","expected_revision":%d}`, lifecycle.Revision)))
	lifecycle, err = env.s.store.PositionManagement().GetLifecycle(lifecycleID)
	require.NoError(t, err)
	assert.Equal(t, store.LifecycleRestrictionNone, lifecycle.Restriction)
	assert.Equal(t, revisionBefore+2, lifecycle.Revision, "an old plan made against the old revision stays dead")
	stopStartedTrader(t, env, "trader-manage")
}

// handoverMarkStub replaces the probe adapter for one handler call. The start
// context is still read through the real Gate adapter against the fake, so the
// reviewed snapshot is the real one.
type handoverMarkStub struct {
	types.Trader
	positions  []map[string]interface{}
	protection types.PositionProtection
	placed     bool
}

func (s *handoverMarkStub) GetPositions() ([]map[string]interface{}, error) { return s.positions, nil }
func (s *handoverMarkStub) GetOpenOrders(string) ([]types.OpenOrder, error) { return nil, nil }
func (s *handoverMarkStub) GetBalance() (map[string]interface{}, error) {
	return map[string]interface{}{
		"totalWalletBalance": 1000.0, "totalUnrealizedProfit": 0.0, "availableBalance": 1000.0,
	}, nil
}
func (s *handoverMarkStub) PositionProtection(string, string) (types.PositionProtection, error) {
	if !s.placed {
		return types.PositionProtection{Status: types.ProtectionStatusMissing}, nil
	}
	return s.protection, nil
}
func (s *handoverMarkStub) UpdateProtection(types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	s.placed = true
	return types.ProtectionUpdateResult{}, nil
}

func withHandoverMarkStub(t *testing.T, stub *handoverMarkStub) (restore func()) {
	t.Helper()
	original := buildExchangeProbeTrader
	buildExchangeProbeTrader = func(*store.Exchange, string) (trader.Trader, error) { return stub, nil }
	restore = func() { buildExchangeProbeTrader = original }
	t.Cleanup(restore)
	return restore
}

func callPositionManagement(t *testing.T, env *authorityAPIEnv, traderID, lifecycleID, body string) *httptest.ResponseRecorder {
	t.Helper()
	return callHandlerAs(t, env.s.handlePositionManagement, authorityAPIUser, http.MethodPost,
		"/api/traders/"+traderID+"/positions/"+lifecycleID+"/management", body,
		gin.Params{{Key: "id", Value: traderID}, {Key: "lifecycle", Value: lifecycleID}})
}

// setRestrictionAtRevision changes one lifecycle's restriction through the
// management route against its current revision.
func setRestrictionAtRevision(t *testing.T, env *authorityAPIEnv, traderID, lifecycleID, restriction string, until int64) {
	t.Helper()
	lifecycle, err := env.s.store.PositionManagement().GetLifecycle(lifecycleID)
	require.NoError(t, err)
	w := callPositionManagement(t, env, traderID, lifecycleID, fmt.Sprintf(
		`{"request_id":"restrict-%d","restriction":%q,"until":%d,"expected_revision":%d}`,
		time.Now().UnixNano(), restriction, until, lifecycle.Revision))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// liftRestrictionAtRevision lifts one lifecycle's restriction against its
// current revision and returns the response.
func liftRestrictionAtRevision(t *testing.T, env *authorityAPIEnv, traderID, lifecycleID string) *httptest.ResponseRecorder {
	t.Helper()
	lifecycle, err := env.s.store.PositionManagement().GetLifecycle(lifecycleID)
	require.NoError(t, err)
	w := callPositionManagement(t, env, traderID, lifecycleID, fmt.Sprintf(
		`{"request_id":"lift-%d","restriction":"none","expected_revision":%d}`,
		time.Now().UnixNano(), lifecycle.Revision))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	return w
}

// AC-02: lifting a restriction hands the position back to the trader, so the
// period it opens carries a handover mark under the same bound as the start
// confirmation. A mark that is missing or stale leaves the position
// unattributed; the lift itself still takes effect.
func TestLiftRefusesAMissingHandoverMark(t *testing.T) {
	startTakenOver := func(t *testing.T, traderID string) (*authorityAPIEnv, string) {
		t.Helper()
		env := newAuthorityAPIEnv(t)
		env.handoverTrader(t, traderID)
		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
		})
		env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
			fullStopOrder(9811, "BTC_USDT", "49000"), fullTakeProfitOrder(9812, "BTC_USDT", "52000"),
		})
		response := fetchStartContext(t, env, traderID)
		require.Len(t, response.Positions, 1)
		body := fmt.Sprintf(`{"request_id":"lift-start","context_id":%q,"decisions":[]}`, response.ContextID)
		assert.Equal(t, http.StatusOK, confirmStart(t, env, traderID, body))
		lifecycleID := response.Positions[0].LifecycleID
		setRestrictionAtRevision(t, env, traderID, lifecycleID, store.LifecycleRestrictionManualOnly, 0)
		return env, lifecycleID
	}

	t.Run("a fresh mark opens the period", func(t *testing.T) {
		env, lifecycleID := startTakenOver(t, "trader-lift-fresh")
		liftRestrictionAtRevision(t, env, "trader-lift-fresh", lifecycleID)

		lifecycle, err := env.s.store.PositionManagement().GetLifecycle(lifecycleID)
		require.NoError(t, err)
		assert.Equal(t, store.LifecycleRestrictionNone, lifecycle.Restriction)
		periods, err := env.s.store.PositionManagement().ListPeriods(lifecycleID)
		require.NoError(t, err)
		require.Len(t, periods, 2, "the takeover, then the lift's period")
		assert.Zero(t, periods[1].EndedAt)
		assert.InDelta(t, 50100.0, periods[1].MarkPrice, 0.001)
		assert.Positive(t, periods[1].MarkTime)
		stopStartedTrader(t, env, "trader-lift-fresh")
	})

	t.Run("a missing mark opens no period", func(t *testing.T) {
		env, lifecycleID := startTakenOver(t, "trader-lift-nomark")
		stub := &handoverMarkStub{positions: []map[string]interface{}{{
			"symbol": "BTC_USDT", "side": "long", "positionAmt": 1.0, "entryPrice": 50000.0,
		}}, protection: types.PositionProtection{
			StopLoss: 49000, TakeProfit: 52000, CoverageValid: true, Known: true,
			Status: types.ProtectionStatusBothActive, PositionQuantity: 1, StopLossCoveredQuantity: 1,
		}, placed: true}
		restore := withHandoverMarkStub(t, stub)
		liftRestrictionAtRevision(t, env, "trader-lift-nomark", lifecycleID)
		restore()

		lifecycle, err := env.s.store.PositionManagement().GetLifecycle(lifecycleID)
		require.NoError(t, err)
		assert.Equal(t, store.LifecycleRestrictionNone, lifecycle.Restriction, "the lift still takes effect")
		periods, err := env.s.store.PositionManagement().ListPeriods(lifecycleID)
		require.NoError(t, err)
		require.Len(t, periods, 1, "no period was opened on a missing mark")
		assert.NotZero(t, periods[0].EndedAt, "the earlier takeover period stays closed")
		assert.NotZero(t, periods[0].MarkPrice, "no period carries mark 0")
		stopStartedTrader(t, env, "trader-lift-nomark")
	})

	t.Run("a stale mark opens no period", func(t *testing.T) {
		env, lifecycleID := startTakenOver(t, "trader-lift-stale")
		stub := &handoverMarkStub{positions: []map[string]interface{}{{
			"symbol": "BTC_USDT", "side": "long", "positionAmt": 1.0, "entryPrice": 50000.0,
			"markPrice": 50100.0, "markTime": time.Now().Add(-31 * time.Second).UnixMilli(),
		}}, protection: types.PositionProtection{
			StopLoss: 49000, TakeProfit: 52000, CoverageValid: true, Known: true,
			Status: types.ProtectionStatusBothActive, PositionQuantity: 1, StopLossCoveredQuantity: 1,
		}, placed: true}
		restore := withHandoverMarkStub(t, stub)
		liftRestrictionAtRevision(t, env, "trader-lift-stale", lifecycleID)
		restore()

		lifecycle, err := env.s.store.PositionManagement().GetLifecycle(lifecycleID)
		require.NoError(t, err)
		assert.Equal(t, store.LifecycleRestrictionNone, lifecycle.Restriction)
		periods, err := env.s.store.PositionManagement().ListPeriods(lifecycleID)
		require.NoError(t, err)
		assert.Len(t, periods, 1, "no period was opened on a 31 second old mark")
		stopStartedTrader(t, env, "trader-lift-stale")
	})
}

// AC-12: a timed no-touch outlives a trader rotation with its deadline. The
// next trader's default decision keeps it; only an explicit manual_only
// choice turns it into a permanent manual-only restriction.
func TestNoTouchSurvivesTraderRotation(t *testing.T) {
	type rotation struct {
		env         *authorityAPIEnv
		lifecycleID string
		until       int64
	}
	startWithNoTouch := func(t *testing.T, firstTrader string) rotation {
		t.Helper()
		env := newAuthorityAPIEnv(t)
		resetStartContextCache()
		env.hermeticModel(t)
		ex := env.addExchange(authorityAPIUser, "ex-rotation", handoverAPIKey, 58000910, "gate")
		env.addTrader(authorityAPIUser, firstTrader, ex.ID, "First")
		env.addTrader(authorityAPIUser, "trader-second", ex.ID, "Second")
		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
		})
		env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
			fullStopOrder(9831, "BTC_USDT", "49000"), fullTakeProfitOrder(9832, "BTC_USDT", "52000"),
		})
		first := fetchStartContext(t, env, firstTrader)
		require.Len(t, first.Positions, 1)
		lifecycleID := first.Positions[0].LifecycleID
		body := fmt.Sprintf(`{"request_id":"rotation-1","context_id":%q,"decisions":[]}`, first.ContextID)
		require.Equal(t, http.StatusOK, confirmStart(t, env, firstTrader, body))
		until := time.Now().Add(time.Hour).UnixMilli()
		setRestrictionAtRevision(t, env, firstTrader, lifecycleID, store.LifecycleRestrictionNoTouch, until)
		stopStartedTrader(t, env, firstTrader)
		return rotation{env: env, lifecycleID: lifecycleID, until: until}
	}

	t.Run("the default keeps the timed restriction", func(t *testing.T) {
		r := startWithNoTouch(t, "trader-rv-first")
		second := fetchStartContext(t, r.env, "trader-second")
		require.Len(t, second.Positions, 1)
		require.Equal(t, store.LifecycleRestrictionNoTouch, second.Positions[0].Restriction.Type)
		require.True(t, second.Positions[0].Restriction.Active)
		assert.Equal(t, []string{handoverManualOnly}, second.Positions[0].Handover.Choices)

		body := fmt.Sprintf(`{"request_id":"rotation-2","context_id":%q,"decisions":[]}`, second.ContextID)
		w := callHandlerAs(t, r.env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
			"/api/traders/trader-second/start", body, gin.Params{{Key: "id", Value: "trader-second"}})
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var confirmed struct {
			Handover struct {
				TakenOver  []string `json:"taken_over"`
				ManualOnly []string `json:"manual_only"`
			} `json:"handover"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &confirmed))
		assert.Empty(t, confirmed.Handover.TakenOver)

		lifecycle, err := r.env.s.store.PositionManagement().GetLifecycle(r.lifecycleID)
		require.NoError(t, err)
		assert.Equal(t, store.LifecycleRestrictionNoTouch, lifecycle.Restriction,
			"a rotation does not turn a timed no-touch into manual-only")
		assert.Equal(t, r.until, lifecycle.RestrictionUntil, "the deadline the user set is kept")
		assert.True(t, lifecycle.RestrictionActive(time.Now().UnixMilli()))
		periods, err := r.env.s.store.PositionManagement().ListPeriods(r.lifecycleID)
		require.NoError(t, err)
		require.Len(t, periods, 1, "only the predecessor's period exists")
		assert.Equal(t, "trader-rv-first", periods[0].TraderID, "the restricted position was not taken over")
		assert.Equal(t, store.PeriodEndRotated, periods[0].EndReason, "the rotation ends the predecessor's period")
		assert.NotZero(t, periods[0].EndedAt)
		stopStartedTrader(t, r.env, "trader-second")
	})

	t.Run("an explicit manual_only choice rewrites it", func(t *testing.T) {
		r := startWithNoTouch(t, "trader-explicit-first")
		second := fetchStartContext(t, r.env, "trader-second")
		require.Len(t, second.Positions, 1)
		body := fmt.Sprintf(`{"request_id":"rotation-3","context_id":%q,"decisions":[{"lifecycle_id":%q,"choice":"manual_only"}]}`,
			second.ContextID, second.Positions[0].LifecycleID)
		assert.Equal(t, http.StatusOK, confirmStart(t, r.env, "trader-second", body))

		lifecycle, err := r.env.s.store.PositionManagement().GetLifecycle(r.lifecycleID)
		require.NoError(t, err)
		assert.Equal(t, store.LifecycleRestrictionManualOnly, lifecycle.Restriction,
			"the user's explicit choice is honoured")
		assert.Zero(t, lifecycle.RestrictionUntil)
		stopStartedTrader(t, r.env, "trader-second")
	})
}

func TestStartConfirmResultIsolationAndOwnerCheckBeforeCancel(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	resetStartContextCache()
	env.hermeticModel(t)
	exA := env.addExchange(authorityAPIUser, "ex-h6-a", "key-h6-a", 58000991, "gate")
	exB := env.addExchange(authorityOtherUser, "ex-h6-b", "key-h6-b", 58000992, "gate")
	env.addTrader(authorityAPIUser, "trader-h6-a", exA.ID, "A")
	env.addTrader(authorityOtherUser, "trader-h6-b", exB.ID, "B")
	env.fake.SetPositions("key-h6-a", []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders("key-h6-a", []map[string]interface{}{
		fullStopOrder(9951, "BTC_USDT", "49000"), fullTakeProfitOrder(9952, "BTC_USDT", "52000"),
	})

	ctxA := fetchStartContext(t, env, "trader-h6-a")
	// User B tries to cancel User A's context using the same request_id.
	cancelW := callHandlerAs(t, env.s.handleStartTrader, authorityOtherUser, http.MethodPost,
		"/api/traders/trader-h6-b/start",
		fmt.Sprintf(`{"request_id":"shared-req-id","context_id":%q,"cancel":true}`, ctxA.ContextID),
		gin.Params{{Key: "id", Value: "trader-h6-b"}})
	require.Equal(t, http.StatusConflict, cancelW.Code, cancelW.Body.String())
	assert.Contains(t, cancelW.Body.String(), "scope_changed")

	// User A confirms with the exact same request_id and must succeed (not poisoned by B).
	confirmW := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-h6-a/start",
		fmt.Sprintf(`{"request_id":"shared-req-id","context_id":%q,"decisions":[]}`, ctxA.ContextID),
		gin.Params{{Key: "id", Value: "trader-h6-a"}})
	require.Equal(t, http.StatusOK, confirmW.Code, confirmW.Body.String())
	assert.Contains(t, confirmW.Body.String(), "trader-h6-a")

	// User B replaying User A's request_id must NOT receive User A's cached start result.
	leakW := callHandlerAs(t, env.s.handleStartTrader, authorityOtherUser, http.MethodPost,
		"/api/traders/trader-h6-b/start",
		fmt.Sprintf(`{"request_id":"shared-req-id","context_id":"nonexistent","decisions":[]}`),
		gin.Params{{Key: "id", Value: "trader-h6-b"}})
	require.Equal(t, http.StatusConflict, leakW.Code, leakW.Body.String())
	assert.NotContains(t, leakW.Body.String(), "trader-h6-a")
	stopStartedTrader(t, env, "trader-h6-a")
}

func TestStartConfirmDoesNotRemoveRunningTraderOnFailure(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	resetStartContextCache()
	env.hermeticModel(t)
	ex := env.addExchange(authorityAPIUser, "ex-h6-run", handoverAPIKey, 58000910, "gate")
	env.addTrader(authorityAPIUser, "trader-h6-run", ex.ID, "Run")
	require.Equal(t, http.StatusOK, startTraderAs(t, env.s, authorityAPIUser, "trader-h6-run").Code)
	waitAPIRunning(t, env.s, "trader-h6-run")

	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
		fullStopOrder(9961, "BTC_USDT", "49000"), fullTakeProfitOrder(9962, "BTC_USDT", "52000"),
	})
	ctx := fetchStartContext(t, env, "trader-h6-run")
	// Tamper snapshot.AccountKey so StartHandover fails with errHandoverAccountChanged.
	snap, ok := getStartContext(ctx.ContextID)
	require.True(t, ok)
	snap.AccountKey = "different-account-key"

	w := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-h6-run/start",
		fmt.Sprintf(`{"request_id":"req-h6-fail","context_id":%q,"decisions":[]}`, ctx.ContextID),
		gin.Params{{Key: "id", Value: "trader-h6-run"}})
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())

	inst, err := env.s.traderManager.GetTrader("trader-h6-run")
	require.NoError(t, err)
	assert.True(t, inst.GetStatus()["is_running"].(bool), "failed handover confirmation must not kill the running trader")
	stopStartedTrader(t, env, "trader-h6-run")
}

func TestHandoverStaleMarkRefetchesAndClosesPredecessorWhenStillUnusable(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	resetStartContextCache()
	env.hermeticModel(t)
	ex := env.addExchange(authorityAPIUser, "ex-w4", handoverAPIKey, 58000910, "gate")
	env.addTrader(authorityAPIUser, "trader-w4-prev", ex.ID, "Prev")
	env.addTrader(authorityAPIUser, "trader-w4-next", ex.ID, "Next")
	key := env.key("58000910")
	require.NoError(t, env.s.store.Exchange().SetAccountKey(authorityAPIUser, ex.ID, key, time.Now()))

	startMs := time.Now().Add(-5 * time.Minute).UnixMilli()
	lc, err := env.s.store.PositionManagement().ObservePosition(key, "BTC_USDT", "long", 1, 50000, 50100, startMs, store.LifecycleOriginSelf, startMs, startMs)
	require.NoError(t, err)
	require.NoError(t, env.s.store.PositionManagement().OpenPeriod(&store.PositionManagementPeriod{
		LifecycleID: lc.ID, AccountKey: key, TraderID: "trader-w4-prev", UserID: authorityAPIUser,
		StartedAt: startMs, Origin: store.PeriodStartTakeover, Authorization: "manage",
		MarkPrice: 50100, MarkTime: startMs, MarkQuantity: 1, MarkSource: "exchange_positions",
	}))

	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
		fullStopOrder(9971, "BTC_USDT", "49000"), fullTakeProfitOrder(9972, "BTC_USDT", "52000"),
	})
	ctx := fetchStartContext(t, env, "trader-w4-next")
	require.Len(t, ctx.Positions, 1)

	// Stub returns a persistently stale mark (31s old) on both initial read and retry.
	staleTime := time.Now().Add(-31 * time.Second).UnixMilli()
	stub := &handoverMarkStub{
		positions: []map[string]interface{}{{
			"symbol": "BTC_USDT", "side": "long", "positionAmt": 1.0, "entryPrice": 50000.0,
			"markPrice": 50200.0, "markTime": staleTime,
		}},
		protection: types.PositionProtection{
			StopLoss: 49000, TakeProfit: 52000, CoverageValid: true, Known: true,
			Status: types.ProtectionStatusBothActive, PositionQuantity: 1, StopLossCoveredQuantity: 1,
		},
		placed: true,
	}
	restore := withHandoverMarkStub(t, stub)
	defer restore()

	w := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
		"/api/traders/trader-w4-next/start",
		fmt.Sprintf(`{"request_id":"req-w4-stale","context_id":%q,"decisions":[{"lifecycle_id":%q,"choice":"take_over"}]}`,
			ctx.ContextID, ctx.Positions[0].LifecycleID),
		gin.Params{{Key: "id", Value: "trader-w4-next"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	periods, err := env.s.store.PositionManagement().ListPeriods(lc.ID)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(periods), 2, "must close predecessor period and open a missing-mark handover period")
	assert.NotZero(t, periods[0].EndedAt, "predecessor open period must be closed on stale-mark handover")
	assert.Equal(t, store.PeriodEndRotated, periods[0].EndReason)
	assert.Equal(t, "", periods[1].TraderID, "missing-mark period must not attribute subsequent PnL to predecessor or successor")
	assert.Zero(t, periods[1].MarkPrice, "must not fabricate a mark price")
	stopStartedTrader(t, env, "trader-w4-next")
}

func TestEmptyBodyStartRequiresHandoverWhenAccountHasOpenPositions(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-w1-empty")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
		fullStopOrder(9981, "BTC_USDT", "49000"), fullTakeProfitOrder(9982, "BTC_USDT", "52000"),
	})

	w := startTraderAs(t, env.s, authorityAPIUser, "trader-w1-empty")
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "HANDOVER_REQUIRED")
	row, err := env.s.store.Trader().GetByID("trader-w1-empty")
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredStopped, row.DesiredState, "empty-body start must not bypass handover when positions exist")
}
