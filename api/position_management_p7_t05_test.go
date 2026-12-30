package api

import (
	"encoding/json"
	"fmt"
	"net/http"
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

type p7PositionView struct {
	LifecycleID string  `json:"lifecycle_id"`
	Revision    int64   `json:"revision"`
	EntryPrice  float64 `json:"entry_price"`
	Quantity    float64 `json:"quantity"`
	Restriction struct {
		Type        string `json:"type"`
		Until       int64  `json:"until"`
		Active      bool   `json:"active"`
		RemainingMs int64  `json:"remaining_ms"`
	} `json:"restriction"`
}

func fetchP7Positions(t *testing.T, env *authorityAPIEnv, traderID string) []p7PositionView {
	t.Helper()
	resetStartContextCache()
	w := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
		"/api/traders/"+traderID+"/start-context", "", gin.Params{{Key: "id", Value: traderID}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp struct {
		Positions []p7PositionView `json:"positions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp.Positions
}

func findP7Position(t *testing.T, list []p7PositionView, lifecycleID string) p7PositionView {
	t.Helper()
	for _, p := range list {
		if p.LifecycleID == lifecycleID {
			return p
		}
	}
	t.Fatalf("lifecycle %s not found in %+v", lifecycleID, list)
	return p7PositionView{}
}

func seedP7LifecycleRow(t *testing.T, env *authorityAPIEnv, traderID, exchangeID, contract, side string, quantity, entry, mark float64) *store.PositionLifecycle {
	t.Helper()
	_ = fetchP7Positions(t, env, traderID)
	ex, err := env.s.store.Exchange().GetByID(authorityAPIUser, exchangeID)
	require.NoError(t, err)
	require.NotEmpty(t, ex.AccountKey, "start context binds exchange account key")
	nowMs := time.Now().UTC().UnixMilli()
	lc, err := env.s.store.PositionManagement().ObservePosition(
		ex.AccountKey, contract, side, quantity, entry, mark, nowMs, store.LifecycleOriginExternal, nowMs, nowMs,
	)
	require.NoError(t, err)
	return lc
}

func TestT05P7RestrictionsPersistAcrossTraderSwapAndDoNotTransfer(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	exA := env.handoverTrader(t, "trader-p7-a")
	env.handoverTrader(t, "trader-p7-b")
	otherEx := env.addExchange(authorityAPIUser, "ex-p7-other-acct", "key-p7-other-acct", 58007777, "gate")
	env.addTrader(authorityAPIUser, "trader-p7-c", otherEx.ID, "Other Account Trader")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	env.fake.SetPriceOrders(handoverAPIKey, []map[string]interface{}{
		fullStopOrder(9601, "BTC_USDT", "49000"), fullTakeProfitOrder(9602, "BTC_USDT", "52000"),
	})
	seedP7LifecycleRow(t, env, "trader-p7-a", exA.ID, "BTCUSDT", "LONG", 1.0, 50000, 50100)

	viewA := fetchP7Positions(t, env, "trader-p7-a")
	require.NotEmpty(t, viewA)
	lifecycleID := viewA[0].LifecycleID

	w := callPositionManagement(t, env, "trader-p7-a", lifecycleID,
		fmt.Sprintf(`{"request_id":"p7-manual-only","restriction":"manual_only","expected_revision":%d}`, viewA[0].Revision))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var manualResp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &manualResp))
	assert.Equal(t, store.LifecycleRestrictionManualOnly, manualResp["restriction"])
	assert.Equal(t, lifecycleID, manualResp["lifecycle_id"])
	assert.Equal(t, true, manualResp["active"])
	_, hasRemainingKey := manualResp["remaining_ms"]
	assert.True(t, hasRemainingKey, "management response exposes remaining_ms field for expiry/duration readback")

	// Switch selected trader to trader B on same account -> restriction keyed by lifecycle_id is still there.
	viewB := fetchP7Positions(t, env, "trader-p7-b")
	pInB := findP7Position(t, viewB, lifecycleID)
	assert.Equal(t, store.LifecycleRestrictionManualOnly, pInB.Restriction.Type, "manual_only survives switching trader A -> B")
	assert.True(t, pInB.Restriction.Active)

	// Now set timed no-touch with explicit expiry and verify remaining duration on B and C views.
	lcNow, err := env.s.store.PositionManagement().GetLifecycle(lifecycleID)
	require.NoError(t, err)
	until := time.Now().Add(45 * time.Minute).UnixMilli()
	w = callPositionManagement(t, env, "trader-p7-a", lifecycleID,
		fmt.Sprintf(`{"request_id":"p7-no-touch","restriction":"no_touch","until":%d,"expected_revision":%d}`, until, lcNow.Revision))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var ntResp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ntResp))
	assert.Equal(t, store.LifecycleRestrictionNoTouch, ntResp["restriction"])
	assert.Equal(t, float64(until), ntResp["restriction_until"])
	assert.InDelta(t, float64(until-time.Now().UnixMilli()), ntResp["remaining_ms"], 5000, "remaining_ms reflects remaining no-touch duration")

	viewB2 := fetchP7Positions(t, env, "trader-p7-b")
	pInB2 := findP7Position(t, viewB2, lifecycleID)
	assert.Equal(t, store.LifecycleRestrictionNoTouch, pInB2.Restriction.Type)
	assert.Equal(t, until, pInB2.Restriction.Until)
	assert.True(t, pInB2.Restriction.Active)
	assert.Positive(t, pInB2.Restriction.RemainingMs, "start-context readback includes positive remaining_ms for active no_touch")

	// Cross-account trader C on another account cannot query or mutate this lifecycle via its own trader id.
	w = callPositionManagement(t, env, "trader-p7-c", lifecycleID,
		`{"request_id":"p7-cross-acct","restriction":"none"}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// Cross-user access is refused.
	wUserB := callHandlerAs(t, env.s.handlePositionManagement, "user-b", http.MethodPost,
		"/api/traders/trader-p7-a/positions/"+lifecycleID+"/management",
		`{"request_id":"p7-cross-user","restriction":"none"}`, gin.Params{{Key: "id", Value: "trader-p7-a"}, {Key: "lifecycle", Value: lifecycleID}})
	assert.Equal(t, http.StatusNotFound, wUserB.Code, wUserB.Body.String())

	// Restrictions on original lifecycle are untouched by the rejected cross-account/cross-user requests.
	lcAfter, err := env.s.store.PositionManagement().GetLifecycle(lifecycleID)
	require.NoError(t, err)
	assert.Equal(t, store.LifecycleRestrictionNoTouch, lcAfter.Restriction)
	assert.Equal(t, until, lcAfter.RestrictionUntil)
}

func TestT05P7CloseRejectsReopenedPositionWithZeroExchangeWrites(t *testing.T) {
	t.Run("old lifecycle closed and new same-side same-qty lifecycle opened -> old request refused", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		ex := env.handoverTrader(t, "trader-p7-close-reopen")
		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
		})
		seedP7LifecycleRow(t, env, "trader-p7-close-reopen", ex.ID, "BTCUSDT", "LONG", 1.0, 50000, 50100)
		accountKey, position := reviewedClosePosition(t, env, "trader-p7-close-reopen")
		stub := &closePositionStub{positions: []map[string]interface{}{
			{"symbol": "BTC_USDT", "side": "long", "positionAmt": position.Quantity, "entryPrice": 50000.0, "markPrice": 50100.0},
		}}
		withClosePositionStub(t, stub)

		nowMs := time.Now().UTC().UnixMilli()
		require.NoError(t, env.s.store.PositionManagement().CloseLifecycle(position.LifecycleID, nowMs+100, "external_close"))
		newLc, err := env.s.store.PositionManagement().ObservePosition(
			accountKey, position.Contract, position.Side, position.Quantity, 50000, 50100,
			nowMs+200, store.LifecycleOriginExternal, nowMs+200, nowMs+200,
		)
		require.NoError(t, err)
		require.NotEqual(t, position.LifecycleID, newLc.ID)

		w := callClosePosition(t, env, "trader-p7-close-reopen", closeBody(accountKey, position, "close-old-lifecycle"))
		assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "STATE_CHANGED")
		assert.Zero(t, stub.closeLongCalls+stub.closeShortCalls, "old close request never touches new lifecycle")
	})

	t.Run("old position closed and new same-side same-qty position opened on exchange before close send", func(t *testing.T) {
		env := newAuthorityAPIEnv(t)
		ex := env.handoverTrader(t, "trader-p7-close-live")
		env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
			{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
		})
		seedP7LifecycleRow(t, env, "trader-p7-close-live", ex.ID, "BTCUSDT", "LONG", 1.0, 50000, 50100)
		accountKey, position := reviewedClosePosition(t, env, "trader-p7-close-live")
		stub := &closePositionStub{positions: []map[string]interface{}{
			{"symbol": "BTC_USDT", "side": "long", "positionAmt": position.Quantity, "entryPrice": 50000.0, "markPrice": 50100.0},
		}}
		withClosePositionStub(t, stub)
		body := closeBody(accountKey, position, "close-before-reopen")

		// Between review and execution, old closes and new same-side same-size opens at a new entry (53000 vs 50000).
		stub.positions = []map[string]interface{}{
			{"symbol": "BTC_USDT", "side": "long", "positionAmt": position.Quantity, "entryPrice": 53000.0, "markPrice": 53100.0},
		}
		w := callClosePosition(t, env, "trader-p7-close-live", body)
		assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		assert.Contains(t, w.Body.String(), "STATE_CHANGED")
		assert.Zero(t, stub.closeLongCalls+stub.closeShortCalls, "must send zero close orders to replacement position")
	})
}

type partialClosePositionStub struct {
	*closePositionStub
	remainingQty float64
}

func (s *partialClosePositionStub) CloseLong(symbol string, _ float64) (map[string]interface{}, error) {
	s.closeLongCalls++
	s.positions = []map[string]interface{}{
		{"symbol": symbol, "side": "long", "positionAmt": s.remainingQty, "entryPrice": 50000.0, "markPrice": 50100.0},
	}
	return map[string]interface{}{"orderId": "close-partial-1"}, fmt.Errorf("%w: ioc partial fill", types.ErrCloseIncomplete)
}

func TestT05P7ClosePartialFillReturnsRemainingWithoutFullCloseRetry(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	ex := env.handoverTrader(t, "trader-p7-close-partial")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	seedP7LifecycleRow(t, env, "trader-p7-close-partial", ex.ID, "BTCUSDT", "LONG", 1.0, 50000, 50100)
	accountKey, position := reviewedClosePosition(t, env, "trader-p7-close-partial")
	require.InDelta(t, 1.0, position.Quantity, 1e-9)

	baseStub := &closePositionStub{}
	stub := &partialClosePositionStub{closePositionStub: baseStub, remainingQty: 0.25}
	baseStub.positions = []map[string]interface{}{
		{"symbol": "BTC_USDT", "side": "long", "positionAmt": position.Quantity, "entryPrice": 50000.0, "markPrice": 50100.0},
	}
	prevProbe := buildExchangeProbeTrader
	buildExchangeProbeTrader = func(*store.Exchange, string) (trader.Trader, error) { return stub, nil }
	t.Cleanup(func() { buildExchangeProbeTrader = prevProbe })

	body := closeBody(accountKey, position, "close-partial-once")
	w := callClosePosition(t, env, "trader-p7-close-partial", body)
	require.Equal(t, http.StatusOK, w.Code, "partial close must not surface as a generic 500: %s", w.Body.String())
	var first map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &first))
	assert.Equal(t, "close_incomplete", first["stage"])
	assert.InDelta(t, 0.25, first["remaining_quantity"], 1e-9, "remaining quantity comes from live readback after partial fill")
	assert.Equal(t, 1, stub.closeLongCalls, "exactly one close submission, zero blind full-close retries")

	lc, err := env.s.store.PositionManagement().GetLifecycle(position.LifecycleID)
	require.NoError(t, err)
	require.NotNil(t, lc)
	assert.Zero(t, lc.EndAt, "partially filled position lifecycle remains open")
	assert.InDelta(t, 0.25, lc.Quantity, 1e-9, "stored lifecycle reflects observed 0.25 remainder")
	assert.Greater(t, lc.Revision, position.Revision)

	// Repeating the same request_id is idempotent and never sends a second close.
	w2 := callClosePosition(t, env, "trader-p7-close-partial", body)
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
	var second map[string]interface{}
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &second))
	assert.Equal(t, first["operation_id"], second["operation_id"])
	assert.Equal(t, "close_incomplete", second["stage"])
	assert.InDelta(t, 0.25, second["remaining_quantity"], 1e-9)
	assert.Equal(t, 1, stub.closeLongCalls, "retry of partial close request_id sends zero additional orders")
}
