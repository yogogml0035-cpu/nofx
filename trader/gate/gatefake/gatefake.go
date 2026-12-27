// Package gatefake is a controlled Gate APIv4 stand-in for tests. It answers the
// signed account reads per API key, records every write request and can park a
// positions read so a test can observe what happens before it returns.
package gatefake

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"

	"github.com/gorilla/websocket"
)

// Write is one mutating request a trader sent to the fake exchange.
type Write struct {
	Key    string
	Method string
	Path   string
}

type hold struct {
	after   int
	release chan struct{}
	reached chan struct{}
}

// Server serves a Gate APIv4 base path and a futures WebSocket endpoint.
type Server struct {
	URL   string
	WSURL string

	mu             sync.Mutex
	users          map[string]int64
	positionsUsers map[string]int64
	failIdentity   map[string]int
	positionsReads map[string]int
	holds          map[string]*hold
	writes         []Write
	reads          map[string]int
	signs          map[string]string

	rest *httptest.Server
	ws   *httptest.Server
}

// New starts the fake on loopback ports.
func New() *Server {
	s := &Server{
		users:          make(map[string]int64),
		positionsUsers: make(map[string]int64),
		failIdentity:   make(map[string]int),
		positionsReads: make(map[string]int),
		holds:          make(map[string]*hold),
		reads:          make(map[string]int),
		signs:          make(map[string]string),
	}
	s.rest = httptest.NewServer(http.HandlerFunc(s.handle))
	s.URL = s.rest.URL + "/api/v4"
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	s.ws = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			var req struct {
				Time    int64  `json:"time"`
				Channel string `json:"channel"`
				Event   string `json:"event"`
			}
			if err := conn.ReadJSON(&req); err != nil {
				return
			}
			_ = conn.WriteJSON(map[string]interface{}{
				"time":    req.Time,
				"channel": req.Channel,
				"event":   req.Event,
				"result":  map[string]string{"status": "success"},
			})
		}
	}))
	s.WSURL = "ws" + strings.TrimPrefix(s.ws.URL, "http")
	return s
}

// Close stops both endpoints.
func (s *Server) Close() {
	s.rest.Close()
	s.ws.Close()
}

// SetAccount maps an API key to the Gate user id its signed reads return.
func (s *Server) SetAccount(apiKey string, uid int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[apiKey] = uid
}

// SetPositionsUser makes the key's positions carry another user id, the shape
// of a master key that sees sub-account positions.
func (s *Server) SetPositionsUser(apiKey string, uid int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.positionsUsers[apiKey] = uid
}

// FailIdentity makes the key's account and position reads answer with status.
func (s *Server) FailIdentity(apiKey string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failIdentity[apiKey] = status
}

// HoldPositionsRead parks the nth GET /futures/usdt/positions of apiKey, counted
// from this call, until release is called. reached closes once a request is
// parked. Only that path counts: the identity proof's account read and every
// other GET pass through untouched.
func (s *Server) HoldPositionsRead(apiKey string, nth int) (release func(), reached <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := &hold{after: nth, release: make(chan struct{}), reached: make(chan struct{})}
	s.holds[apiKey] = h
	s.positionsReads[apiKey] = 0
	var once sync.Once
	return func() { once.Do(func() { close(h.release) }) }, h.reached
}

// Writes returns every mutating request, oldest first.
func (s *Server) Writes() []Write {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Write, len(s.writes))
	copy(out, s.writes)
	return out
}

// WriteCount counts the mutating requests sent with apiKey.
func (s *Server) WriteCount(apiKey string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, w := range s.writes {
		if w.Key == apiKey {
			n++
		}
	}
	return n
}

// Reads counts the requests a key sent to method and path.
func (s *Server) Reads(apiKey, method, path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads[apiKey+" "+method+" "+path]
}

// Signed reports whether the key's request to path carried a SIGN header.
func (s *Server) Signed(apiKey, path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.signs[apiKey+" "+path] != ""
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("KEY")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		s.mu.Lock()
		s.writes = append(s.writes, Write{Key: key, Method: r.Method, Path: r.URL.Path})
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v4/futures/usdt/orders"):
			_, _ = fmt.Fprint(w, `[]`)
			return
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/futures/usdt/orders":
			_, _ = fmt.Fprint(w, `{"id":123,"status":"filled","finish_as":"filled","left":"0","fill_price":"50000","size":"10","contract":"BTC_USDT"}`)
			return
		case strings.HasSuffix(r.URL.Path, "/set_leverage"):
			// Echo the requested leverage so the setting reads back as applied.
			leverage := r.URL.Query().Get("leverage")
			_, _ = fmt.Fprintf(w, `{"user":1,"contract":"BTC_USDT","size":"0","mode":"single","pos_margin_mode":%q,"leverage":%q,"lever":%q,"cross_leverage_limit":"0"}`,
				r.URL.Query().Get("margin_mode"), leverage, leverage)
			return
		}
		_, _ = fmt.Fprint(w, `{"id":123}`)
		return
	}
	s.mu.Lock()
	s.reads[key+" "+r.Method+" "+r.URL.Path]++
	if sign := r.Header.Get("SIGN"); sign != "" {
		s.signs[key+" "+r.URL.Path] = sign
	}
	uid, known := s.users[key]
	posUser := s.positionsUsers[key]
	if posUser == 0 {
		posUser = uid
	}
	fail, failIdentity := s.failIdentity[key]
	var parked *hold
	if r.URL.Path == "/api/v4/futures/usdt/positions" {
		s.positionsReads[key]++
		if h, ok := s.holds[key]; ok && s.positionsReads[key] == h.after {
			delete(s.holds, key)
			parked = h
		}
	}
	s.mu.Unlock()

	if parked != nil {
		close(parked.reached)
		<-parked.release
	}

	if failIdentity {
		w.WriteHeader(fail)
		_, _ = fmt.Fprintf(w, `{"label":"FORBIDDEN","message":"identity read refused"}`)
		return
	}
	// Gate's public endpoints are never signed, so only private routes need a key.
	private := r.URL.Path == "/api/v4/futures/usdt/accounts" || r.URL.Path == "/api/v4/account/detail" ||
		r.URL.Path == "/api/v4/wallet/total_balance" || r.URL.Path == "/api/v4/futures/usdt/fee" ||
		strings.HasPrefix(r.URL.Path, "/api/v4/futures/usdt/positions")
	if private && !known {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"label":"INVALID_KEY","message":"unknown api key"}`)
		return
	}

	switch {
	case r.URL.Path == "/api/v4/futures/usdt/positions":
		_, _ = fmt.Fprintf(w, `[{"user":%d,"contract":"BTC_USDT","size":"0","entry_price":"0"}]`, posUser)
	case r.URL.Path == "/api/v4/futures/usdt/positions/BTC_USDT":
		// Isolated 3x: an order asking for another leverage must first write.
		_, _ = fmt.Fprintf(w, `{"user":%d,"contract":"BTC_USDT","size":"0","mode":"single","pos_margin_mode":"isolated","leverage":"3","lever":"3","cross_leverage_limit":"0"}`, uid)
	case r.URL.Path == "/api/v4/futures/usdt/accounts":
		_, _ = fmt.Fprintf(w, `{"user":%d,"currency":"USDT","available":"1000","total":"1000"}`, uid)
	case r.URL.Path == "/api/v4/account/detail":
		_, _ = fmt.Fprintf(w, `{"user_id":%d}`, uid)
	case r.URL.Path == "/api/v4/wallet/total_balance":
		_, _ = fmt.Fprint(w, `{"total":{"currency":"USDT","amount":"1000","borrowed":"0","unrealised_pnl":"0"}}`)
	case strings.HasPrefix(r.URL.Path, "/api/v4/futures/usdt/contracts/"):
		_, _ = fmt.Fprint(w, `{"name":"BTC_USDT","type":"direct","quanto_multiplier":"0.0001","leverage_min":"1","leverage_max":"100","maintenance_rate":"0.005","order_price_round":"0.1","order_size_min":"1","order_size_max":"1000000","market_order_size_max":"100000","enable_decimal":true,"mark_price":"50000","last_price":"50000","maker_fee_rate":"-0.0001","taker_fee_rate":"0.0005"}`)
	case strings.HasPrefix(r.URL.Path, "/api/v4/futures/usdt/tickers"):
		_, _ = fmt.Fprint(w, `[{"contract":"BTC_USDT","last":"50000","mark_price":"50000","index_price":"50000","bid_1":"50000","ask_1":"50000"}]`)
	case strings.HasPrefix(r.URL.Path, "/api/v4/futures/usdt/contract_stats"):
		// Public market data for the offline rig: one 5m stat with a valid
		// open interest so the derivatives snapshot renders from a controlled
		// source instead of failing on blocked public egress.
		_, _ = fmt.Fprint(w, `[{"time":1700000000,"open_interest_usd":"123456.5","last_funding_rate":"0.0001","lsr_taker":"1.2","lsr_account":"1.1","top_lsr_account":"2.0","top_lsr_size":"3.0","long_taker_size":"100","short_taker_size":"80","long_liq_usd":"10","long_liq_usd_new":"10","short_liq_usd":"5","short_liq_usd_new":"5","mark_price":"50000","long_users":"100","short_users":"90"}]`)
	case strings.HasPrefix(r.URL.Path, "/api/v4/futures/usdt/liq_orders"):
		_, _ = fmt.Fprint(w, `[]`)
	case strings.HasPrefix(r.URL.Path, "/api/v4/futures/usdt/fee"):
		_, _ = fmt.Fprint(w, `{"BTC_USDT":{"taker_fee":"0.0005","maker_fee":"0.0002"}}`)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"label":"NOT_FOUND","message":"no route in gatefake for `+strconv.Quote(r.URL.Path)+`"}`)
	}
}
