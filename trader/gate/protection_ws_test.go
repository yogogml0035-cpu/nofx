package gate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gate/gateapi-go/v7"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeProtectionWSEvents(t *testing.T) {
	raw := json.RawMessage(`[{"contract":"BTC_USDT"},{"initial":{"contract":"ETH_USDT"}}]`)
	events := decodeProtectionWSEvents("futures.autoorders", "update", raw, 1795884995)
	require.Len(t, events, 2)
	assert.Equal(t, "BTC_USDT", events[0].Symbol)
	assert.Equal(t, "ETH_USDT", events[1].Symbol)
	assert.Equal(t, int64(1795884995000), events[0].RawTimeMs)

	fallback := decodeProtectionWSEvents("futures.positions", "update", json.RawMessage(`{bad`), 0)
	require.Len(t, fallback, 1)
	assert.Equal(t, "", fallback[0].Symbol)
	assert.Equal(t, "futures.positions", fallback[0].Channel)
}

func TestSubscribeProtectionEventsRejectsEmptyCredentials(t *testing.T) {
	gt := NewGateTrader("", "")
	var lastState string
	err := gt.SubscribeProtectionEvents(context.Background(), nil, func(state string) {
		lastState = state
	})
	require.Error(t, err)
	assert.Equal(t, "disconnected", lastState)
}

func TestResolveAccountUserIDSendsGateV4AuthHeaders(t *testing.T) {
	var gotKey, gotSign, gotTimestamp string
	var accountCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("KEY")
		gotSign = r.Header.Get("SIGN")
		gotTimestamp = r.Header.Get("Timestamp")
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/futures/usdt/positions" {
			_, _ = fmt.Fprint(w, `[]`)
			return
		}
		accountCalls++
		_, _ = fmt.Fprint(w, `{"user_id":12345678}`)
	}))
	t.Cleanup(srv.Close)

	gt := NewGateTrader("test-api-key", "test-secret-key")
	cfg := gateapi.NewConfiguration()
	cfg.BasePath = srv.URL
	cfg.HTTPClient = srv.Client()
	gt.client = gateapi.NewAPIClient(cfg)

	userID, err := gt.resolveAccountUserID(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "12345678", userID)
	assert.Equal(t, 1, accountCalls)
	assert.Equal(t, "test-api-key", gotKey, "Gate V4 KEY header must be sent")
	assert.NotEmpty(t, gotSign, "Gate V4 SIGN header must be sent")
	assert.NotEmpty(t, gotTimestamp, "Gate V4 Timestamp header must be sent")

	cached, err := gt.resolveAccountUserID(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "12345678", cached)
	assert.Equal(t, 1, accountCalls, "cached user_id must avoid extra REST calls")
}

func TestResolveAccountUserIDPrefersFuturesPositionUser(t *testing.T) {
	var accountCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/futures/usdt/positions" {
			_, _ = fmt.Fprint(w, `[{"user":99887766,"contract":"BTC_USDT","size":"0"}]`)
			return
		}
		accountCalls++
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"label":"FORBIDDEN","message":"no account permission"}`)
	}))
	t.Cleanup(srv.Close)

	gt := NewGateTrader("futures-only-key", "futures-only-secret")
	cfg := gateapi.NewConfiguration()
	cfg.BasePath = srv.URL
	cfg.HTTPClient = srv.Client()
	gt.client = gateapi.NewAPIClient(cfg)

	userID, err := gt.resolveAccountUserID(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "99887766", userID)
	assert.Zero(t, accountCalls, "futures-only key must not depend on AccountApi when ListPositions carries user")
}
