package gate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gate/gateapi-go/v7"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/trader/types"
)

func TestDecodeProtectionWSEvents(t *testing.T) {
	raw := json.RawMessage(`[{"contract":"BTC_USDT"},{"initial":{"contract":"ETH_USDT"}}]`)
	events := decodeProtectionWSEvents("futures.autoorders", "update", raw, 1795884995)
	require.Len(t, events, 2)
	assert.Equal(t, "BTC_USDT", events[0].Symbol)
	assert.Equal(t, "ETH_USDT", events[1].Symbol)
	assert.Equal(t, int64(1795884995000), events[0].RawTimeMs)

	single := decodeProtectionWSEvents("futures.adl_warning", "update", json.RawMessage(`{"contract":"SOL_USDT"}`), 1795884995000)
	require.Len(t, single, 1)
	assert.Equal(t, "SOL_USDT", single[0].Symbol)
	assert.Equal(t, int64(1795884995000), single[0].RawTimeMs)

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

func TestResolveAccountUserIDUsesFuturesAccountWhenFlatAndAccountForbidden(t *testing.T) {
	var detailCalls int
	var gotSizeDecimal string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/futures/usdt/positions":
			_, _ = fmt.Fprint(w, `[]`)
		case "/futures/usdt/accounts":
			gotSizeDecimal = r.Header.Get("X-Gate-Size-Decimal")
			_, _ = fmt.Fprint(w, `{"user":58000903,"currency":"USDT","available":"107.27"}`)
		default:
			detailCalls++
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"label":"FORBIDDEN","message":"no account permission"}`)
		}
	}))
	t.Cleanup(srv.Close)

	gt := NewGateTrader("futures-only-key", "futures-only-secret")
	cfg := gateapi.NewConfiguration()
	cfg.BasePath = srv.URL
	cfg.HTTPClient = srv.Client()
	gt.client = gateapi.NewAPIClient(cfg)

	userID, err := gt.resolveAccountUserID(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "58000903", userID)
	assert.Equal(t, "1", gotSizeDecimal)
	assert.Zero(t, detailCalls, "must resolve user_id from /futures/usdt/accounts without touching /account/detail")
}

func TestSubscribeProtectionEventsNativeWSDialSubscribeCancelNoGhostReconnect(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	var (
		mu              sync.Mutex
		dialCount       int
		gotSizeDecimal  string
		subscribedChans []string
	)
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		dialCount++
		gotSizeDecimal = r.Header.Get("X-Gate-Size-Decimal")
		mu.Unlock()

		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		for i := 0; i < 3; i++ {
			var req gateWSRequest
			if err := conn.ReadJSON(&req); err != nil {
				return
			}
			mu.Lock()
			subscribedChans = append(subscribedChans, req.Channel)
			mu.Unlock()
			_ = conn.WriteJSON(map[string]interface{}{
				"time":    req.Time,
				"channel": req.Channel,
				"event":   "subscribe",
				"result":  map[string]string{"status": "success"},
			})
		}

		// Push a live autoorder event.
		_ = conn.WriteJSON(map[string]interface{}{
			"time_ms": 1795884995123,
			"channel": "futures.autoorders",
			"event":   "update",
			"result":  []map[string]interface{}{{"initial": map[string]string{"contract": "BTC_USDT"}}},
		})

		// Keep reading until client cancels & closes.
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(wsSrv.Close)

	gt := NewGateTrader("ws-key", "ws-secret")
	gt.cachedUserID = "58000903"
	gt.wsURL = "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		statesMu sync.Mutex
		states   []string
		gotEvCh  = make(chan types.ProtectionMonitorEvent, 4)
	)
	errCh := make(chan error, 1)
	go func() {
		errCh <- gt.SubscribeProtectionEvents(
			ctx,
			func(ev types.ProtectionMonitorEvent) { gotEvCh <- ev },
			func(state string) {
				statesMu.Lock()
				states = append(states, state)
				statesMu.Unlock()
			},
		)
	}()

	select {
	case ev := <-gotEvCh:
		assert.Equal(t, "BTC_USDT", ev.Symbol)
		assert.Equal(t, "futures.autoorders", ev.Channel)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for protection WS event")
	}

	// Cancel context and verify clean return with zero ghost reconnect dials.
	cancel()
	select {
	case err := <-errCh:
		assert.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("SubscribeProtectionEvents did not exit promptly on context cancel")
	}

	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	assert.Equal(t, 1, dialCount, "must never spawn ghost reconnects after context cancel")
	assert.Equal(t, "1", gotSizeDecimal, "must send X-Gate-Size-Decimal: 1 in WS handshake")
	assert.ElementsMatch(t, []string{
		"futures.autoorders",
		"futures.positions",
		"futures.orders",
	}, subscribedChans)
	mu.Unlock()

	statesMu.Lock()
	require.NotEmpty(t, states)
	assert.Equal(t, "connected", states[0])
	assert.Equal(t, "disconnected", states[len(states)-1])
	statesMu.Unlock()
}

func TestSubscribeProtectionEventsHandlesSystemUpgradeNotice(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for i := 0; i < 3; i++ {
			var req gateWSRequest
			if err := conn.ReadJSON(&req); err != nil {
				return
			}
		}
		_ = conn.WriteJSON(map[string]interface{}{
			"channel": "futures.system",
			"event":   "update",
			"result":  map[string]string{"type": "upgrade"},
		})
	}))
	t.Cleanup(wsSrv.Close)

	gt := NewGateTrader("ws-key", "ws-secret")
	gt.cachedUserID = "58000903"
	gt.wsURL = "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	err := gt.SubscribeProtectionEvents(context.Background(), nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "futures.system")
}

func TestSubscribeProtectionEventsFailsOnPrivateChannelError(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		// The client writes every subscribe frame before it reads. Answer each
		// frame and keep the connection open so the error is always read, never
		// a broken pipe from a frame the server discarded.
		for {
			var req gateWSRequest
			if err := conn.ReadJSON(&req); err != nil {
				return
			}
			_ = conn.WriteJSON(map[string]interface{}{
				"time":    req.Time,
				"channel": req.Channel,
				"event":   "subscribe",
				"error":   map[string]interface{}{"code": 2, "message": "invalid auth"},
			})
		}
	}))
	t.Cleanup(wsSrv.Close)

	gt := NewGateTrader("ws-key", "ws-secret")
	gt.cachedUserID = "58000903"
	gt.wsURL = "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	var states []string
	err := gt.SubscribeProtectionEvents(context.Background(), nil, func(state string) {
		states = append(states, state)
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid auth")
	assert.NotContains(t, states, "connected", "must not report connected when a private channel fails subscribe")
}
