package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader"
	"nofx/trader/gate/gatefake"
	"nofx/trader/types"
)

type g03PartialCloseStub struct {
	*closePositionStub
	mode       string
	afterClose bool
}

func (s *g03PartialCloseStub) GetPositions() ([]map[string]interface{}, error) {
	if s.afterClose && s.mode == "read_err" {
		return nil, errors.New("injected post-close positions read failure")
	}
	return s.closePositionStub.GetPositions()
}

func (s *g03PartialCloseStub) CloseLong(symbol string, _ float64) (map[string]interface{}, error) {
	s.closeLongCalls++
	s.afterClose = true
	switch s.mode {
	case "remaining":
		s.positions = []map[string]interface{}{
			{"symbol": symbol, "side": "long", "positionAmt": 0.25, "entryPrice": 50000.0, "markPrice": 50100.0},
		}
	default:
		s.positions = nil
	}
	return map[string]interface{}{"orderId": "close-g03-partial-1", "status": "partial"}, types.ErrCloseIncomplete
}

func TestStaticFixG03PartialCloseReadFailureAndControls(t *testing.T) {
	cases := []struct {
		name      string
		mode      string
		wantOpen  bool
		wantRem   float64
		wantKnown bool
	}{
		{"read_error_keeps_open_unknown", "read_err", true, 0, false},
		{"remaining_quantity_keeps_open", "remaining", true, 0.25, true},
		{"verified_flat_closes_lifecycle", "flat", false, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newAuthorityAPIEnv(t)
			traderID := "trader-g03-partial"
			ex := env.handoverTrader(t, traderID)
			env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
				{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
			})
			seedP7LifecycleRow(t, env, traderID, ex.ID, "BTCUSDT", "LONG", 1.0, 50000, 50100)
			accountKey, position := reviewedClosePosition(t, env, traderID)
			require.InDelta(t, 1.0, position.Quantity, 1e-9)

			stub := &g03PartialCloseStub{
				closePositionStub: &closePositionStub{positions: []map[string]interface{}{
					{"symbol": "BTC_USDT", "side": "long", "positionAmt": position.Quantity, "entryPrice": 50000.0, "markPrice": 50100.0},
				}},
				mode: tc.mode,
			}
			prevProbe := buildExchangeProbeTrader
			buildExchangeProbeTrader = func(*store.Exchange, string) (trader.Trader, error) { return stub, nil }
			t.Cleanup(func() { buildExchangeProbeTrader = prevProbe })

			w := callClosePosition(t, env, traderID, closeBody(accountKey, position, "close-g03-"+tc.mode))
			require.Equal(t, http.StatusOK, w.Code, "partial close response: %s", w.Body.String())
			var body map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
			assert.Equal(t, "close_incomplete", body["stage"])
			rem, ok := body["remaining"].(map[string]any)
			require.True(t, ok, "remaining object required: %s", w.Body.String())
			assert.Equal(t, tc.wantKnown, rem["quantity_known"], "remaining.quantity_known")

			lc, err := env.s.store.PositionManagement().GetLifecycle(position.LifecycleID)
			require.NoError(t, err)
			require.NotNil(t, lc)
			if tc.wantOpen {
				assert.Zero(t, lc.EndAt, "lifecycle must stay open unless remaining quantity is proven")
			} else {
				assert.NotZero(t, lc.EndAt, "verified flat position must close lifecycle")
			}
			assert.Equal(t, 1, stub.closeLongCalls, "must never resend a full close")

			if tc.mode == "read_err" {
				assert.EqualValues(t, lc.Revision, body["revision"], "revision must not bump when quantity is unknown")
				assert.NotEqual(t, position.Quantity, body["filled_quantity"], "must not fabricate full requested fill")
				assert.NotContains(t, body, "filled_quantity", "unknown fill omits filled_quantity (UI renders to-be-verified)")
				assert.NotContains(t, rem, "filled_quantity", "unknown fill omits remaining.filled_quantity")
			} else {
				assert.InDelta(t, tc.wantRem, body["remaining_quantity"], 1e-9)
				assert.InDelta(t, 1.0-tc.wantRem, body["filled_quantity"], 1e-9)
			}
		})
	}
}
