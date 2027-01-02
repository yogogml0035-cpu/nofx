package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader"
	gateadapter "nofx/trader/gate"
)

type t05GateHTTPServer struct {
	mu          sync.Mutex
	url         string
	orders      []map[string]interface{}
	nextID      int64
	amendIDs    []string
	cancelIDs   []string
	placeBodies []map[string]interface{}
}

func newT05GateHTTPServer(t *testing.T, initialOrders []map[string]interface{}) *t05GateHTTPServer {
	t.Helper()
	st := &t05GateHTTPServer{orders: initialOrders, nextID: 7000}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := strings.TrimPrefix(r.URL.Path, "/api/v4")
		st.mu.Lock()
		defer st.mu.Unlock()

		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch {
		case r.Method == http.MethodGet && path == "/futures/usdt/contracts/ETH_USDT":
			write(map[string]interface{}{
				"name": "ETH_USDT", "quanto_multiplier": "0.01", "order_size_min": "0.1",
				"order_size_max": "10000000", "market_order_size_max": "8000000",
				"enable_decimal": true, "order_price_round": "0.01",
			})
		case r.Method == http.MethodGet && path == "/futures/usdt/tickers":
			write([]map[string]interface{}{{"contract": "ETH_USDT", "last": "3000", "mark_price": "3000"}})
		case r.Method == http.MethodGet && path == "/futures/usdt/positions":
			write([]map[string]interface{}{
				{"user": 58001, "contract": "ETH_USDT", "size": "-128.5", "entry_price": "3050", "mark_price": "3000", "mode": "single", "pos_margin_mode": "cross", "lever": "5"},
			})
		case r.Method == http.MethodGet && path == "/futures/usdt/accounts":
			write(map[string]interface{}{"user": 58001, "currency": "USDT", "available": "1500", "total": "2000", "unrealised_pnl": "0"})
		case r.Method == http.MethodGet && path == "/wallet/total_balance":
			write(map[string]interface{}{"total": map[string]interface{}{"currency": "USDT", "amount": "2000", "borrowed": "0", "unrealised_pnl": "0"}})
		case r.Method == http.MethodGet && path == "/futures/usdt/orders":
			write([]interface{}{})
		case r.Method == http.MethodGet && path == "/futures/usdt/price_orders":
			out := make([]map[string]interface{}, 0, len(st.orders))
			for _, o := range st.orders {
				out = append(out, o)
			}
			write(out)
		case r.Method == http.MethodPut && strings.HasPrefix(path, "/futures/usdt/price_orders/amend/"):
			idText := strings.TrimPrefix(path, "/futures/usdt/price_orders/amend/")
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			st.amendIDs = append(st.amendIDs, idText)
			price, _ := body["trigger_price"].(string)
			for _, o := range st.orders {
				if fmt.Sprint(o["id"]) == idText {
					if trg, ok := o["trigger"].(map[string]interface{}); ok {
						trg["price"] = price
					}
				}
			}
			idNum, _ := strconv.ParseInt(idText, 10, 64)
			write(map[string]interface{}{"id": idNum, "id_string": idText})
		case r.Method == http.MethodPost && path == "/futures/usdt/price_orders":
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			st.placeBodies = append(st.placeBodies, body)
			st.nextID++
			id := st.nextID
			entry := map[string]interface{}{
				"id": id, "id_string": strconv.FormatInt(id, 10), "status": "open",
				"order_type": body["order_type"], "initial": body["initial"], "trigger": body["trigger"],
			}
			st.orders = append(st.orders, entry)
			write(map[string]interface{}{"id": id, "id_string": strconv.FormatInt(id, 10)})
		case r.Method == http.MethodDelete && strings.HasPrefix(path, "/futures/usdt/price_orders/"):
			idText := strings.TrimPrefix(path, "/futures/usdt/price_orders/")
			st.cancelIDs = append(st.cancelIDs, idText)
			kept := make([]map[string]interface{}, 0, len(st.orders))
			for _, o := range st.orders {
				if fmt.Sprint(o["id"]) != idText {
					kept = append(kept, o)
				}
			}
			st.orders = kept
			write(map[string]interface{}{})
		default:
			w.WriteHeader(http.StatusNotFound)
			write(map[string]interface{}{"label": "NOT_FOUND", "message": "unhandled " + r.Method + " " + path})
		}
	}))
	t.Cleanup(srv.Close)
	st.url = srv.URL
	return st
}

func (s *t05GateHTTPServer) counts() (amends []string, cancels []string, places int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.amendIDs...), append([]string(nil), s.cancelIDs...), len(s.placeBodies)
}

func t05GateOrderFixture(id int64, price, amount string, fullClose bool, rule int32) map[string]interface{} {
	initial := map[string]interface{}{
		"contract": "ETH_USDT", "size": 0, "price": "0", "tif": "ioc",
	}
	if fullClose {
		initial["close"] = true
	} else {
		initial["amount"] = amount
	}
	idStr := strconv.FormatInt(id, 10)
	return map[string]interface{}{
		"id": id, "id_string": idStr, "order_type": "close-short-order", "status": "open",
		"initial": initial,
		"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": price, "rule": rule},
	}
}

func newT05RealGateEnv(t *testing.T, orders []map[string]interface{}) (*uhta24TestEnv, *t05GateHTTPServer, string) {
	t.Helper()
	gateSrv := newT05GateHTTPServer(t, orders)
	t.Setenv("GATE_API_BASE_PATH", gateSrv.url+"/api/v4")

	env := newUHTA24TestEnv(t)
	exID := "ex-real-gate-t05"
	env.createExchange(t, "user-a", exID, "acct-real-gate-t05", 2000)
	require.NoError(t, env.store.GormDB().Model(&store.Exchange{}).
		Where("id = ?", exID).Update("account_key", "acct-real-gate-t05-key").Error)

	prevProbe := buildTraderExchangeProbe
	buildTraderExchangeProbe = func(ex *store.Exchange, _ string) (trader.Trader, error) {
		return gateadapter.NewGateTrader(string(ex.APIKey), string(ex.SecretKey)), nil
	}
	t.Cleanup(func() { buildTraderExchangeProbe = prevProbe })
	return env, gateSrv, exID
}

func TestT05WebUpdateStopLossRealGatePrincipalAndPartialTPDisclosure(t *testing.T) {
	orders := []map[string]interface{}{
		t05GateOrderFixture(801, "3100", "128.5", true, gateadapter.PriceRuleGE),
		t05GateOrderFixture(802, "2900", "64", false, gateadapter.PriceRuleLE),
	}
	env, gateSrv, exID := newT05RealGateEnv(t, orders)

	proposal := uhta24CreateProposal(t, env, "user-a",
		fmt.Sprintf(`{"action":"update_stop_loss","position_side":"short","exchange_id":%q,"symbol":"ETHUSDT","stop_loss":3080}`, exID))
	row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", proposal.ProposalID)
	require.NoError(t, err)
	var specMap map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.ArgsJSON), &specMap))

	assert.Equal(t, "short", specMap["position_side"])
	assert.InDelta(t, 1.285, specMap["position_quantity"], 1e-9)
	assert.InDelta(t, 2900.0, specMap["observed_take_profit_price"], 1e-9, "proposal payload discloses observed partial TP trigger price")
	assert.InDelta(t, 0.64, specMap["observed_take_profit_quantity"], 1e-9, "proposal payload discloses partial TP covered quantity 0.64")

	cardRaw, _ := json.Marshal(proposal)
	assert.Contains(t, string(cardRaw), "2900", "confirmation card discloses partial TP price 2900")
	assert.Contains(t, string(cardRaw), "0.64", "confirmation card discloses partial coverage 0.64")

	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	require.Equal(t, store.IntentStageSent, res.Stage, "real Gate update_stop_loss must pass Principal/MaxLossPercent risk check: result=%+v", res.Result)

	amends, cancels, places := gateSrv.counts()
	assert.Contains(t, amends, "801", "full-coverage SL order 801 is amended to tighter 3080")
	assert.NotContains(t, cancels, "801", "SL order must not be cancelled on full-coverage amend")
	assert.NotContains(t, cancels, "802", "SL-only update must not cancel existing TP order")
	assert.Zero(t, places, "full-coverage SL amend places no new protection order")
}

func TestT05WebUpdateTakeProfitPartialTPReplacesFullAndDisclosesImpact(t *testing.T) {
	orders := []map[string]interface{}{
		t05GateOrderFixture(811, "3100", "128.5", true, gateadapter.PriceRuleGE),
		t05GateOrderFixture(812, "2900", "64", false, gateadapter.PriceRuleLE),
	}
	env, gateSrv, exID := newT05RealGateEnv(t, orders)

	proposal := uhta24CreateProposal(t, env, "user-a",
		fmt.Sprintf(`{"action":"update_take_profit","position_side":"short","exchange_id":%q,"symbol":"ETHUSDT","take_profit":2880}`, exID))
	row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", proposal.ProposalID)
	require.NoError(t, err)
	var specMap map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.ArgsJSON), &specMap))

	assert.Equal(t, "cancel_all_partial_and_replace_full", specMap["protection_impact"], "proposal payload discloses cancel_all_partial_and_replace_full impact")
	assert.InDelta(t, 2900.0, specMap["observed_take_profit_price"], 1e-9)
	assert.InDelta(t, 0.64, specMap["observed_take_profit_quantity"], 1e-9)
	cardRaw, _ := json.Marshal(proposal)
	assert.Contains(t, string(cardRaw), "cancel_all_partial_and_replace_full", "card carries impact key for structured renderers")
	assert.Contains(t, string(cardRaw), "2900", "card shows original partial TP price")

	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	require.Equal(t, store.IntentStageSent, res.Stage, "partial TP replacement must succeed: result=%+v", res.Result)

	amends, cancels, places := gateSrv.counts()
	assert.NotContains(t, amends, "812", "partial TP order 812 must NOT be amended")
	assert.Contains(t, cancels, "812", "partial TP order 812 must be cancelled before full replacement")
	assert.NotContains(t, cancels, "811", "valid SL order 811 must remain active")
	require.Equal(t, 1, places, "one full-position replacement TP order placed")
}

func TestT05WebUpdateStopLossStillEnforcesPrincipalLossCap(t *testing.T) {
	orders := []map[string]interface{}{
		t05GateOrderFixture(821, "3200", "128.5", true, gateadapter.PriceRuleGE),
		t05GateOrderFixture(822, "2900", "64", false, gateadapter.PriceRuleLE),
	}
	env, gateSrv, exID := newT05RealGateEnv(t, orders)

	proposal := uhta24CreateProposal(t, env, "user-a",
		fmt.Sprintf(`{"action":"update_stop_loss","position_side":"short","exchange_id":%q,"symbol":"ETHUSDT","stop_loss":3105}`, exID))
	res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.NotEqual(t, store.IntentStageSent, res.Stage, "over-cap SL must be rejected by Gate risk cap: %+v", res.Result)
	assert.Contains(t, fmt.Sprint(res.Result["error"]), "exceeds", "rejection must come from loss-at-stop principal cap, got %+v", res.Result)

	amends, cancels, places := gateSrv.counts()
	assert.Empty(t, amends, "rejected SL update never reaches amend on exchange")
	assert.Empty(t, cancels, "rejected SL update never cancels existing SL/TP orders")
	assert.Zero(t, places, "rejected SL update places zero new orders")
}
