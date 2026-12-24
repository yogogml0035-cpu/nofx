package market

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestGatePublicWSStreamReceivesTicksAndClosedCandlesAndStopsWhenIdle(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	closedCh := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Gate-Size-Decimal") != "1" {
			t.Errorf("expected X-Gate-Size-Decimal: 1 header")
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() {
			_ = conn.Close()
			select {
			case closedCh <- struct{}{}:
			default:
			}
		}()
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req gatePublicWSReq
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			switch req.Channel {
			case "futures.tickers":
				if req.Event == "subscribe" {
					_ = conn.WriteJSON(map[string]any{
						"channel": "futures.tickers",
						"event":   "update",
						"result": []map[string]any{
							{"contract": "BTC_USDT", "last": "47123.5", "mark_price": "47120.0", "funding_rate": "0.0001"},
						},
					})
				}
			case "futures.candlesticks":
				if req.Event == "subscribe" {
					// Send an open bar (w=false, must be ignored) followed by a closed bar (w=true).
					_ = conn.WriteJSON(map[string]any{
						"channel": "futures.candlesticks",
						"event":   "update",
						"result": []map[string]any{
							{"t": 1798071000, "o": "47000", "h": "47200", "l": "46950", "c": "47180", "a": "500000", "n": "5m_BTC_USDT", "w": false},
							{"t": 1798070700, "o": "46900", "h": "47150", "l": "46880", "c": "47100", "a": "900000", "n": "5m_BTC_USDT", "w": true},
						},
					})
				}
			}
		}
	}))
	defer srv.Close()

	prevURL := gatePublicWSURL
	gatePublicWSURL = "ws" + strings.TrimPrefix(srv.URL, "http")
	t.Cleanup(func() { gatePublicWSURL = prevURL })

	stream := newGatePublicStream()
	unsubTick := stream.subscribeTicker("BTC_USDT")
	unsubCandle := stream.subscribeCandle("BTC_USDT", "5m")

	deadline := time.Now().Add(3 * time.Second)
	var tick GateWSTickerTick
	var candle GateWSClosedCandle
	for time.Now().Before(deadline) {
		var ok1, ok2 bool
		tick, ok1 = stream.latestTicker("BTC_USDT", 5*time.Second)
		candle, ok2 = stream.latestClosedCandle("BTC_USDT", "5m", 5*time.Second)
		if ok1 && ok2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if tick.Last != 47123.5 || tick.MarkPrice != 47120.0 {
		t.Fatalf("expected live WS tick 47123.5, got %+v", tick)
	}
	if candle.Close != 47100 || candle.OpenTimeMs != 1798070700000 {
		t.Fatalf("expected closed WS candle close=47100 (ignoring w=false 47180), got %+v", candle)
	}

	// Unsubscribing all references must close the WS cleanly (zero idle overhead).
	unsubTick()
	unsubCandle()
	select {
	case <-closedCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("expected public WS connection to close when all subscribers unsubscribed")
	}
}
