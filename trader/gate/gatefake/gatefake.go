// Package gatefake is a controlled Gate APIv4 stand-in for tests. It answers the
// signed account reads per API key, records every write request and can park a
// positions read so a test can observe what happens before it returns.
package gatefake

import (
	"encoding/json"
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

// Position is one futures position fixture. Size is the signed contract count
// as the exchange returns it; a negative size is a short.
type Position struct {
	Contract   string
	Size       string
	EntryPrice string
	MarkPrice  string
	Leverage   string
	User       int64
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
	positions      map[string][]Position
	priceOrders    map[string][]map[string]interface{}
	priceOrderFail map[string]int
	openOrders     map[string][]map[string]interface{}
	openOrderFail  map[string]int
	orderResponse  map[string]string
	orderStatus    map[string]string
	nextTriggerID  int64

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
		positions:      make(map[string][]Position),
		priceOrders:    make(map[string][]map[string]interface{}),
		priceOrderFail: make(map[string]int),
		openOrders:     make(map[string][]map[string]interface{}),
		openOrderFail:  make(map[string]int),
		orderResponse:  make(map[string]string),
		orderStatus:    make(map[string]string),
		nextTriggerID:  9100,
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

// SetPositions replaces the positions the key's positions read returns.
func (s *Server) SetPositions(apiKey string, positions []Position) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.positions[apiKey] = append([]Position(nil), positions...)
}

// SetPriceOrders replaces the key's open trigger orders (stop/take-profit).
func (s *Server) SetPriceOrders(apiKey string, orders []map[string]interface{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.priceOrders[apiKey] = append([]map[string]interface{}(nil), orders...)
}

// FailPriceOrders makes the key's trigger-order read answer with status.
func (s *Server) FailPriceOrders(apiKey string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.priceOrderFail[apiKey] = status
}

// SetOpenOrders replaces the key's open ordinary orders.
func (s *Server) SetOpenOrders(apiKey string, orders []map[string]interface{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.openOrders[apiKey] = append([]map[string]interface{}(nil), orders...)
}

// FailOpenOrders makes the key's open-order read answer with status.
func (s *Server) FailOpenOrders(apiKey string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.openOrderFail[apiKey] = status
}

// SetOrderResponse replaces the JSON the key's order submission returns.
func (s *Server) SetOrderResponse(apiKey, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.orderResponse[apiKey] = body
}

// SetOrderStatus replaces the JSON the key's order-status read returns.
func (s *Server) SetOrderStatus(apiKey, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.orderStatus[apiKey] = body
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
		orderResponse := s.orderResponse[key]
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v4/futures/usdt/orders"):
			_, _ = fmt.Fprint(w, `[]`)
			return
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/futures/usdt/orders":
			if orderResponse != "" {
				_, _ = fmt.Fprint(w, orderResponse)
				return
			}
			_, _ = fmt.Fprint(w, `{"id":123,"status":"filled","finish_as":"filled","left":"0","fill_price":"50000","size":"10","contract":"BTC_USDT"}`)
			return
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/futures/usdt/price_orders":
			var order map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&order); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = fmt.Fprint(w, `{"label":"INVALID_PARAM","message":"bad trigger order"}`)
				return
			}
			s.mu.Lock()
			s.nextTriggerID++
			id := s.nextTriggerID
			order["id"] = id
			order["id_string"] = strconv.FormatInt(id, 10)
			order["status"] = "open"
			s.priceOrders[key] = append(s.priceOrders[key], order)
			s.mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"id":%d,"id_string":"%d"}`, id, id)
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
	positions := s.positions[key]
	priceOrders := s.priceOrders[key]
	priceOrderFail := s.priceOrderFail[key]
	openOrders := s.openOrders[key]
	openOrderFail := s.openOrderFail[key]
	orderStatus := s.orderStatus[key]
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
		if positions != nil {
			rows := make([]map[string]interface{}, 0, len(positions))
			for _, pos := range positions {
				user := pos.User
				if user == 0 {
					user = posUser
				}
				rows = append(rows, map[string]interface{}{
					"user": user, "contract": pos.Contract, "size": pos.Size,
					"entry_price": pos.EntryPrice, "mark_price": pos.MarkPrice, "leverage": pos.Leverage,
					"mode": "single", "pos_margin_mode": "isolated",
				})
			}
			_ = json.NewEncoder(w).Encode(rows)
			return
		}
		_, _ = fmt.Fprintf(w, `[{"user":%d,"contract":"BTC_USDT","size":"0","entry_price":"0"}]`, posUser)
	case r.URL.Path == "/api/v4/futures/usdt/price_orders":
		if priceOrderFail != 0 {
			w.WriteHeader(priceOrderFail)
			_, _ = fmt.Fprint(w, `{"label":"SERVER_ERROR","message":"trigger order read refused"}`)
			return
		}
		_ = json.NewEncoder(w).Encode(priceOrders)
	case r.URL.Path == "/api/v4/futures/usdt/orders":
		if openOrderFail != 0 {
			w.WriteHeader(openOrderFail)
			_, _ = fmt.Fprint(w, `{"label":"SERVER_ERROR","message":"open order read refused"}`)
			return
		}
		contract := r.URL.Query().Get("contract")
		filtered := make([]map[string]interface{}, 0, len(openOrders))
		for _, order := range openOrders {
			if contract != "" && order["contract"] != contract {
				continue
			}
			filtered = append(filtered, order)
		}
		_ = json.NewEncoder(w).Encode(filtered)
	case strings.HasPrefix(r.URL.Path, "/api/v4/futures/usdt/orders/"):
		if orderStatus != "" {
			_, _ = fmt.Fprint(w, orderStatus)
			return
		}
		_, _ = fmt.Fprint(w, `{"id":123,"status":"finished","finish_as":"filled","left":"0","fill_price":"50000","size":"10","contract":"BTC_USDT"}`)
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
		contract := r.URL.Query().Get("contract")
		price := "50000"
		for _, pos := range positions {
			if pos.Contract == contract && pos.MarkPrice != "" {
				price = pos.MarkPrice
				break
			}
		}
		_, _ = fmt.Fprintf(w, `[{"contract":%q,"last":%q,"mark_price":%q,"index_price":%q,"bid_1":%q,"ask_1":%q}]`,
			contract, price, price, price, price, price)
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
