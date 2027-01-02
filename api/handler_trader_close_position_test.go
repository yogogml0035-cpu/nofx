package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader"
	"nofx/trader/gate/gatefake"
	"nofx/trader/types"
)

// closePositionStub counts the outbound closes the handler performs.
type closePositionStub struct {
	types.Trader
	closeLongCalls  int
	closeShortCalls int
	closeSymbol     string
	closeQuantity   float64
	closeErr        error
	positions       []map[string]interface{}
}

func (s *closePositionStub) GetPositions() ([]map[string]interface{}, error) {
	return s.positions, nil
}

func (s *closePositionStub) CloseLong(symbol string, quantity float64) (map[string]interface{}, error) {
	s.closeLongCalls++
	s.closeSymbol, s.closeQuantity = symbol, quantity
	if s.closeErr != nil {
		return nil, s.closeErr
	}
	return map[string]interface{}{"orderId": "close-1", "status": "FILLED"}, nil
}

func (s *closePositionStub) CloseShort(symbol string, quantity float64) (map[string]interface{}, error) {
	s.closeShortCalls++
	s.closeSymbol, s.closeQuantity = symbol, quantity
	if s.closeErr != nil {
		return nil, s.closeErr
	}
	return map[string]interface{}{"orderId": "close-1", "status": "FILLED"}, nil
}

func withClosePositionStub(t *testing.T, stub *closePositionStub) {
	t.Helper()
	original := buildExchangeProbeTrader
	buildExchangeProbeTrader = func(*store.Exchange, string) (trader.Trader, error) { return stub, nil }
	t.Cleanup(func() { buildExchangeProbeTrader = original })
}

func callClosePosition(t *testing.T, env *authorityAPIEnv, traderID, body string) *httptest.ResponseRecorder {
	t.Helper()
	return callHandlerAs(t, env.s.handleClosePosition, authorityAPIUser, http.MethodPost,
		"/api/traders/"+traderID+"/close-position", body,
		gin.Params{{Key: "id", Value: traderID}})
}

type closeContextPosition struct {
	LifecycleID string  `json:"lifecycle_id"`
	Revision    int64   `json:"revision"`
	Contract    string  `json:"contract"`
	Side        string  `json:"side"`
	Quantity    float64 `json:"quantity"`
}

// reviewedClosePosition fetches the real start context so the lifecycle row,
// its revision and the account key are the ones the workspace shows.
func reviewedClosePosition(t *testing.T, env *authorityAPIEnv, traderID string) (string, closeContextPosition) {
	t.Helper()
	w := callHandlerAs(t, env.s.handleStartContext, authorityAPIUser, http.MethodGet,
		"/api/traders/"+traderID+"/start-context", "", gin.Params{{Key: "id", Value: traderID}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var response struct {
		Account struct {
			AccountKey string `json:"account_key"`
		} `json:"account"`
		Positions []closeContextPosition `json:"positions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	require.Len(t, response.Positions, 1)
	return response.Account.AccountKey, response.Positions[0]
}

func closeBody(accountKey string, position closeContextPosition, requestID string) string {
	return fmt.Sprintf(
		`{"account_key":%q,"lifecycle_id":%q,"lifecycle_revision":%d,"quantity":%g,"request_id":%q,"symbol":%q,"side":%q}`,
		accountKey, position.LifecycleID, position.Revision, position.Quantity, requestID, position.Contract, position.Side)
}

// AC-10: the workspace close names the account, lifecycle, revision and
// quantity the user reviewed, goes through the execution intent boundary, and
// a retried request id never sends a second close.
func TestClosePositionGoesThroughExecutionIntent(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-close")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	accountKey, position := reviewedClosePosition(t, env, "trader-close")
	require.NotEmpty(t, accountKey)

	stub := &closePositionStub{positions: []map[string]interface{}{
		{"symbol": "BTC_USDT", "side": "long", "positionAmt": position.Quantity, "entryPrice": 50000, "markPrice": 50100},
	}}
	withClosePositionStub(t, stub)
	body := closeBody(accountKey, position, "close-1")

	w := callClosePosition(t, env, "trader-close", body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var first map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &first))
	assert.Equal(t, store.IntentStageSent, first["stage"])
	assert.NotEmpty(t, first["operation_id"])
	assert.NotEmpty(t, first["lifecycle_id"], "the close names the durable lifecycle it committed against")
	assert.Equal(t, position.LifecycleID, first["lifecycle_id"])
	assert.Equal(t, 1, stub.closeLongCalls, "exactly one outbound close")
	assert.Equal(t, "BTCUSDT", stub.closeSymbol)
	assert.Zero(t, stub.closeQuantity, "the reviewed close is a full close")

	intent, err := env.s.store.ExecutionIntent().GetByAccountAction(accountKey, "close-1")
	require.NoError(t, err)
	require.NotNil(t, intent)
	assert.Equal(t, store.IntentStageSent, intent.Stage)
	assert.Equal(t, store.IntentCauseWorkbenchClose, intent.Cause)
	assert.Equal(t, "close_long", intent.Action)
	assert.Equal(t, first["lifecycle_id"], intent.LifecycleID)
	assert.Equal(t, position.Revision, intent.LifecycleRevision)
	assert.InDelta(t, position.Quantity, intent.RequestedQuantity, 1e-9)
	assert.Equal(t, "trader-close", intent.TraderID)

	// The same request id is idempotent: the first outcome is returned and no
	// second close leaves the process.
	w = callClosePosition(t, env, "trader-close", body)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var again map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &again))
	assert.Equal(t, first["operation_id"], again["operation_id"])
	assert.Equal(t, 1, stub.closeLongCalls)
}

// AC-10: a stale lifecycle revision, a changed account and the legacy
// symbol-only body are all refused before any exchange call.
func TestClosePositionRefusesStaleAndLegacyRequests(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-close-stale")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	accountKey, position := reviewedClosePosition(t, env, "trader-close-stale")

	stub := &closePositionStub{positions: []map[string]interface{}{
		{"symbol": "BTC_USDT", "side": "long", "positionAmt": position.Quantity, "entryPrice": 50000, "markPrice": 50100},
	}}
	withClosePositionStub(t, stub)

	stale := fmt.Sprintf(
		`{"account_key":%q,"lifecycle_id":%q,"lifecycle_revision":%d,"quantity":%g,"request_id":"close-stale"}`,
		accountKey, position.LifecycleID, position.Revision+1, position.Quantity)
	w := callClosePosition(t, env, "trader-close-stale", stale)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "STATE_CHANGED")

	w = callClosePosition(t, env, "trader-close-stale", closeBody("acct-someone-else", position, "close-account"))
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "STATE_CHANGED")

	w = callClosePosition(t, env, "trader-close-stale", `{"symbol":"BTCUSDT","side":"LONG"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// A position whose live size no longer matches the reviewed quantity is
	// refused before any exchange call.
	stub.positions = []map[string]interface{}{
		{"symbol": "BTC_USDT", "side": "long", "positionAmt": position.Quantity * 0.9, "entryPrice": 50000, "markPrice": 50100},
	}
	w = callClosePosition(t, env, "trader-close-stale", closeBody(accountKey, position, "close-resized"))
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "STATE_CHANGED")

	assert.Zero(t, stub.closeLongCalls+stub.closeShortCalls, "a refused close never reaches the exchange")

	intents, err := env.s.store.ExecutionIntent().ListByAccount(accountKey)
	require.NoError(t, err)
	assert.Empty(t, intents, "a refused request leaves no intent behind")
}

// AC-10/AC-13: an unproven close outcome is reported as pending verification,
// and the same request id does not send again.
func TestClosePositionUnknownOutcomeStaysPending(t *testing.T) {
	env := newAuthorityAPIEnv(t)
	env.handoverTrader(t, "trader-close-unknown")
	env.fake.SetPositions(handoverAPIKey, []gatefake.Position{
		{Contract: "BTC_USDT", Size: "10000", EntryPrice: "50000", MarkPrice: "50100", Leverage: "3"},
	})
	accountKey, position := reviewedClosePosition(t, env, "trader-close-unknown")

	stub := &closePositionStub{
		closeErr: errors.New("dial tcp: i/o timeout"),
		positions: []map[string]interface{}{
			{"symbol": "BTC_USDT", "side": "long", "positionAmt": position.Quantity, "entryPrice": 50000, "markPrice": 50100},
		},
	}
	withClosePositionStub(t, stub)
	body := closeBody(accountKey, position, "close-unknown")

	w := callClosePosition(t, env, "trader-close-unknown", body)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	var response map[string]interface{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	assert.Equal(t, store.IntentStagePendingVerification, response["stage"])
	assert.Equal(t, 1, stub.closeLongCalls)

	w = callClosePosition(t, env, "trader-close-unknown", body)
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	assert.Equal(t, 1, stub.closeLongCalls, "pending verification never resends")

	intent, err := env.s.store.ExecutionIntent().GetByAccountAction(accountKey, "close-unknown")
	require.NoError(t, err)
	require.NotNil(t, intent)
	assert.Equal(t, store.IntentStageUnknown, intent.Stage)
}
