package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/gate/gatefake"
	"nofx/trader/types"
)

func g02BaseProtection() startContextProtection {
	return startContextProtection{
		Status: "sl_only", StopLoss: 49000, TakeProfit: 0, CoverageValid: false,
		StopLossOrderID: "sl-1", TakeProfitOrderID: "tp-1", Readable: true, Reason: "partial tp",
		PositionQuantity: 1.285, StopLossCoveredQuantity: 1.285, TakeProfitCoveredQuantity: 0.64,
		ObservedStopLossPrice: 49000, ObservedTakeProfitPrice: 49000,
		ObservedStopLossQuantity: 1.285, ObservedTakeProfitQuantity: 0.64,
		Issues: []types.ProtectionIssue{{Code: "coverage_short", Params: map[string]string{"kind": "take_profit"}}},
	}
}

func TestStaticFixG02ProtectionStateChangedFullFields(t *testing.T) {
	mutateCopy := func(base startContextProtection) startContextProtection {
		raw, err := json.Marshal(base)
		require.NoError(t, err)
		var out startContextProtection
		require.NoError(t, json.Unmarshal(raw, &out))
		return out
	}
	cases := []struct {
		name string
		fn   func(p *startContextProtection)
	}{
		{"position_quantity", func(p *startContextProtection) { p.PositionQuantity = 2 }},
		{"sl_covered_quantity", func(p *startContextProtection) { p.StopLossCoveredQuantity = 1 }},
		{"tp_covered_quantity", func(p *startContextProtection) { p.TakeProfitCoveredQuantity = 0.32 }},
		{"observed_sl_price", func(p *startContextProtection) { p.ObservedStopLossPrice = 48800 }},
		{"observed_tp_price", func(p *startContextProtection) { p.ObservedTakeProfitPrice = 48000 }},
		{"observed_sl_qty", func(p *startContextProtection) { p.ObservedStopLossQuantity = 1 }},
		{"observed_tp_qty", func(p *startContextProtection) { p.ObservedTakeProfitQuantity = 0.32 }},
		{"issues_code", func(p *startContextProtection) { p.Issues[0].Code = "missing" }},
		{"issues_params", func(p *startContextProtection) { p.Issues[0].Params["kind"] = "stop_loss" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reviewed := g02BaseProtection()
			fresh := mutateCopy(reviewed)
			tc.fn(&fresh)
			beforeR, beforeF := mutateCopy(reviewed), mutateCopy(fresh)
			assert.True(t, protectionStateChanged(reviewed, fresh), "expected %s drift to change protection state", tc.name)
			assert.Equal(t, beforeR, reviewed, "protectionStateChanged must not mutate reviewed input")
			assert.Equal(t, beforeF, fresh, "protectionStateChanged must not mutate fresh input")
		})
	}
	t.Run("negative_ignored_fields", func(t *testing.T) {
		reviewed := g02BaseProtection()
		fresh := mutateCopy(reviewed)
		fresh.StopLossOrderID = "sl-replaced"
		fresh.TakeProfitOrderID = "tp-replaced"
		fresh.Reason = "reworded reason"
		assert.False(t, protectionStateChanged(reviewed, fresh), "order id and reason changes alone must not count as drift")
	})
}

func partialTPOrderBTC(id int64, amount, price string) map[string]interface{} {
	return map[string]interface{}{
		"id": id, "id_string": fmt.Sprintf("%d", id), "order_type": "close-long-order", "status": "open",
		"initial": map[string]interface{}{
			"contract": "BTC_USDT", "size": 0, "amount": amount, "price": "0", "tif": "ioc", "is_reduce_only": true,
		},
		"trigger": map[string]interface{}{"strategy_type": 0, "price_type": 0, "price": price, "rule": 1},
	}
}

func TestStaticFixG02StartConfirmRejectsPartialProtectionDrift(t *testing.T) {
	cases := []struct {
		name  string
		drift []map[string]interface{}
	}{
		{"tp_covered_quantity", []map[string]interface{}{
			fullStopOrder(9901, "BTC_USDT", "49000"), partialTPOrderBTC(9902, "3200", "52000"),
		}},
		{"observed_tp_price", []map[string]interface{}{
			fullStopOrder(9901, "BTC_USDT", "49000"), partialTPOrderBTC(9902, "6400", "53000"),
		}},
		{"issues_set", []map[string]interface{}{
			fullStopOrder(9901, "BTC_USDT", "49000"), partialTPOrderBTC(9902, "6400", "49000"),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newAuthorityAPIEnv(t)
			env.handoverTrader(t, "trader-g02-drift")
			env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
				{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
			})
			env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
				fullStopOrder(9901, "BTC_USDT", "49000"), partialTPOrderBTC(9902, "6400", "52000"),
			})
			wCtx := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
				"/api/traders/trader-g02-drift/start-context", "", gin.Params{{Key: "id", Value: "trader-g02-drift"}})
			require.Equal(t, http.StatusOK, wCtx.Code, wCtx.Body.String())
			var ctxBody map[string]any
			require.NoError(t, json.Unmarshal(wCtx.Body.Bytes(), &ctxBody))
			pos0 := ctxBody["positions"].([]any)[0].(map[string]any)
			prot0 := pos0["protection"].(map[string]any)
			require.Equal(t, "sl_only", prot0["status"], "fixture precondition: full SL + partial TP must be sl_only")
			require.InDelta(t, 0.64, prot0["take_profit_covered_quantity"], 1e-9)
			require.InDelta(t, 52000.0, prot0["observed_take_profit_price"], 1e-9)

			env.fake.SetPriceOrders(handoverAPIKey, tc.drift)
			body := fmt.Sprintf(`{"request_id":"req-g02-drift","context_id":%q,"decisions":[]}`, ctxBody["context_id"])
			w := callHandlerAs(t, env.s.handleStartTrader, authorityAPIUser, http.MethodPost,
				"/api/traders/trader-g02-drift/start", body, gin.Params{{Key: "id", Value: "trader-g02-drift"}})
			assert.Equal(t, http.StatusConflict, w.Code, "partial protection drift must be refused: %s", w.Body.String())
			assert.Contains(t, w.Body.String(), "STATE_CHANGED")
			assert.Contains(t, w.Body.String(), "protection_changed")
			assertDriftWroteNothing(t, env, handoverAPIKey, "58000910")
		})
	}
}
