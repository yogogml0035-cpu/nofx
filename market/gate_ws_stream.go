package market

// Demand-driven shared Gate Futures v4 public WebSocket stream (futures.tickers + futures.candlesticks).
// Zero idle overhead: connects ONLY when >= 1 symbol is actively watched, shares one socket across all
// traders/watchpoints in the process, automatically disconnects when the last watcher unsubscribes,
// and degrades seamlessly to cached REST GetGateTicker whenever WS data is not yet fresh.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"nofx/logger"
)

const (
	gatePublicWSDefaultURL   = "wss://fx-ws.gateio.ws/v4/ws/usdt"
	gatePublicWSHandshake    = 12 * time.Second
	gatePublicWSPingInterval = 15 * time.Second
	gatePublicWSReadTimeout  = 45 * time.Second
	gatePublicWSWriteTimeout = 8 * time.Second
)

var gatePublicWSURL = gatePublicWSDefaultURL

// GateWSTickerTick holds the latest live price tick pushed over Gate Futures public WS.
type GateWSTickerTick struct {
	Contract    string
	Last        float64
	MarkPrice   float64
	IndexPrice  float64
	FundingRate float64
	UpdatedAt   time.Time
}

// GateWSClosedCandle holds the most recent verified CLOSED candle (`w: true`) from futures.candlesticks.
type GateWSClosedCandle struct {
	Contract   string
	Interval   string
	OpenTimeMs int64
	Open       float64
	High       float64
	Low        float64
	Close      float64
	Volume     float64
	ReceivedAt time.Time
}

type gatePublicWSReq struct {
	Time    int64    `json:"time"`
	Channel string   `json:"channel"`
	Event   string   `json:"event,omitempty"`
	Payload []string `json:"payload,omitempty"`
}

type gatePublicWSResp struct {
	Time    int64           `json:"time"`
	Channel string          `json:"channel"`
	Event   string          `json:"event"`
	Result  json.RawMessage `json:"result"`
}

type gatePublicStream struct {
	mu            sync.RWMutex
	tickerRefs    map[string]int                // contract -> refcount
	candleRefs    map[string]int                // "interval|contract" -> refcount
	tickers       map[string]GateWSTickerTick   // contract -> latest tick
	closedCandles map[string]GateWSClosedCandle // "interval|contract" -> latest closed bar
	running       bool
	cancel        context.CancelFunc
	subNotify     chan struct{}
}

func newGatePublicStream() *gatePublicStream {
	return &gatePublicStream{
		tickerRefs:    make(map[string]int),
		candleRefs:    make(map[string]int),
		tickers:       make(map[string]GateWSTickerTick),
		closedCandles: make(map[string]GateWSClosedCandle),
		subNotify:     make(chan struct{}, 1),
	}
}

var (
	sharedPublicStreamOnce sync.Once
	sharedPublicStream     *gatePublicStream
)

func getSharedGatePublicStream() *gatePublicStream {
	sharedPublicStreamOnce.Do(func() {
		sharedPublicStream = newGatePublicStream()
	})
	return sharedPublicStream
}

// SubscribeGatePublicTicker adds a reference for live futures.tickers updates on symbol.
// Call the returned cleanup function when no longer watching; when total refs hit 0 the WS closes.
func SubscribeGatePublicTicker(symbol string) func() {
	contract := toGateContractSymbol(symbol)
	if contract == "" || contract == "_USDT" {
		return func() {}
	}
	return getSharedGatePublicStream().subscribeTicker(contract)
}

// SubscribeGatePublicCandle adds a reference for live futures.candlesticks (`w: true` closed bar) updates.
func SubscribeGatePublicCandle(symbol, interval string) func() {
	contract := toGateContractSymbol(symbol)
	tf := strings.ToLower(strings.TrimSpace(interval))
	if contract == "" || contract == "_USDT" {
		return func() {}
	}
	if _, err := GateIntervalDuration(tf); err != nil {
		return func() {}
	}
	return getSharedGatePublicStream().subscribeCandle(contract, tf)
}

// LatestGateWSTicker returns the latest WS tick if fresher than maxAge.
func LatestGateWSTicker(symbol string, maxAge time.Duration) (GateWSTickerTick, bool) {
	return getSharedGatePublicStream().latestTicker(toGateContractSymbol(symbol), maxAge)
}

// LatestGateWSClosedCandle returns the latest WS closed candle (`w: true`) if fresher than maxAge.
func LatestGateWSClosedCandle(symbol, interval string, maxAge time.Duration) (GateWSClosedCandle, bool) {
	return getSharedGatePublicStream().latestClosedCandle(toGateContractSymbol(symbol), strings.ToLower(strings.TrimSpace(interval)), maxAge)
}

func (s *gatePublicStream) totalRefsLocked() int {
	return len(s.tickerRefs) + len(s.candleRefs)
}

func (s *gatePublicStream) signalSubChange() {
	select {
	case s.subNotify <- struct{}{}:
	default:
	}
}

func (s *gatePublicStream) ensureRunningLocked() {
	if s.running || s.totalRefsLocked() == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.running = true
	go s.runLoop(ctx)
}

func (s *gatePublicStream) stopIfIdleLocked() {
	if !s.running || s.totalRefsLocked() > 0 {
		return
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.running = false
}

func (s *gatePublicStream) subscribeTicker(contract string) func() {
	var once sync.Once
	s.mu.Lock()
	s.tickerRefs[contract]++
	s.ensureRunningLocked()
	s.mu.Unlock()
	s.signalSubChange()

	return func() {
		once.Do(func() {
			s.mu.Lock()
			if c := s.tickerRefs[contract]; c <= 1 {
				delete(s.tickerRefs, contract)
			} else {
				s.tickerRefs[contract] = c - 1
			}
			s.stopIfIdleLocked()
			s.mu.Unlock()
			s.signalSubChange()
		})
	}
}

func (s *gatePublicStream) subscribeCandle(contract, interval string) func() {
	key := interval + "|" + contract
	var once sync.Once
	s.mu.Lock()
	s.candleRefs[key]++
	s.ensureRunningLocked()
	s.mu.Unlock()
	s.signalSubChange()

	return func() {
		once.Do(func() {
			s.mu.Lock()
			if c := s.candleRefs[key]; c <= 1 {
				delete(s.candleRefs, key)
			} else {
				s.candleRefs[key] = c - 1
			}
			s.stopIfIdleLocked()
			s.mu.Unlock()
			s.signalSubChange()
		})
	}
}

func (s *gatePublicStream) latestTicker(contract string, maxAge time.Duration) (GateWSTickerTick, bool) {
	s.mu.RLock()
	tick, ok := s.tickers[contract]
	s.mu.RUnlock()
	if !ok || tick.Last <= 0 {
		return GateWSTickerTick{}, false
	}
	if maxAge > 0 && time.Since(tick.UpdatedAt) > maxAge {
		return GateWSTickerTick{}, false
	}
	return tick, true
}

func (s *gatePublicStream) latestClosedCandle(contract, interval string, maxAge time.Duration) (GateWSClosedCandle, bool) {
	key := interval + "|" + contract
	s.mu.RLock()
	bar, ok := s.closedCandles[key]
	s.mu.RUnlock()
	if !ok || bar.Close <= 0 {
		return GateWSClosedCandle{}, false
	}
	if maxAge > 0 && time.Since(bar.ReceivedAt) > maxAge {
		return GateWSClosedCandle{}, false
	}
	return bar, true
}

func (s *gatePublicStream) snapshotDesired() (tickers map[string]bool, candles map[string]bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tickers = make(map[string]bool, len(s.tickerRefs))
	for k := range s.tickerRefs {
		tickers[k] = true
	}
	candles = make(map[string]bool, len(s.candleRefs))
	for k := range s.candleRefs {
		candles[k] = true
	}
	return tickers, candles
}

func (s *gatePublicStream) runLoop(ctx context.Context) {
	backoff := 2 * time.Second
	const maxBackoff = 30 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		err := s.runSession(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			logger.Debugf("[gate-pub-ws] session ended (%v); reconnecting in %v", err, backoff)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (s *gatePublicStream) runSession(ctx context.Context) error {
	dialer := websocket.Dialer{
		Proxy:            http.ProxyFromEnvironment,
		HandshakeTimeout: gatePublicWSHandshake,
	}
	headers := http.Header{}
	headers.Set("X-Gate-Size-Decimal", "1")
	headers.Set("X-Gate-Channel-Id", "nofx")

	conn, _, err := dialer.DialContext(ctx, gatePublicWSURL, headers)
	if err != nil {
		return err
	}

	var writeMu sync.Mutex
	writeJSON := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(gatePublicWSWriteTimeout))
		return conn.WriteJSON(v)
	}

	doneCh := make(chan struct{})
	var closeOnce sync.Once
	closeConn := func() {
		closeOnce.Do(func() { _ = conn.Close() })
	}
	defer func() {
		close(doneCh)
		closeConn()
	}()

	go func() {
		select {
		case <-ctx.Done():
			closeConn()
		case <-doneCh:
		}
	}()

	activeTickers := make(map[string]bool)
	activeCandles := make(map[string]bool)
	syncSubs := func() error {
		wantTickers, wantCandles := s.snapshotDesired()
		now := time.Now().Unix()

		var addTickers, remTickers []string
		for c := range wantTickers {
			if !activeTickers[c] {
				addTickers = append(addTickers, c)
			}
		}
		for c := range activeTickers {
			if !wantTickers[c] {
				remTickers = append(remTickers, c)
			}
		}
		if len(addTickers) > 0 {
			if err := writeJSON(gatePublicWSReq{Time: now, Channel: "futures.tickers", Event: "subscribe", Payload: addTickers}); err != nil {
				return err
			}
			for _, c := range addTickers {
				activeTickers[c] = true
			}
		}
		if len(remTickers) > 0 {
			if err := writeJSON(gatePublicWSReq{Time: now, Channel: "futures.tickers", Event: "unsubscribe", Payload: remTickers}); err != nil {
				return err
			}
			for _, c := range remTickers {
				delete(activeTickers, c)
			}
		}

		for key := range wantCandles {
			if activeCandles[key] {
				continue
			}
			parts := strings.SplitN(key, "|", 2)
			if len(parts) != 2 {
				continue
			}
			if err := writeJSON(gatePublicWSReq{Time: now, Channel: "futures.candlesticks", Event: "subscribe", Payload: []string{parts[0], parts[1]}}); err != nil {
				return err
			}
			activeCandles[key] = true
		}
		for key := range activeCandles {
			if wantCandles[key] {
				continue
			}
			parts := strings.SplitN(key, "|", 2)
			if len(parts) != 2 {
				continue
			}
			if err := writeJSON(gatePublicWSReq{Time: now, Channel: "futures.candlesticks", Event: "unsubscribe", Payload: []string{parts[0], parts[1]}}); err != nil {
				return err
			}
			delete(activeCandles, key)
		}
		return nil
	}

	if err := syncSubs(); err != nil {
		return err
	}

	// Background control loop: periodic ping + dynamic subscription sync.
	ctrlErrCh := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(gatePublicWSPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-doneCh:
				return
			case <-s.subNotify:
				if err := syncSubs(); err != nil {
					select {
					case ctrlErrCh <- err:
					default:
					}
					closeConn()
					return
				}
			case <-ticker.C:
				if err := writeJSON(gatePublicWSReq{Time: time.Now().Unix(), Channel: "futures.ping"}); err != nil {
					select {
					case ctrlErrCh <- err:
					default:
					}
					closeConn()
					return
				}
			}
		}
	}()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(gatePublicWSReadTimeout))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			select {
			case ctrlErr := <-ctrlErrCh:
				return ctrlErr
			default:
			}
			return err
		}
		var msg gatePublicWSResp
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		if msg.Channel == "futures.pong" {
			continue
		}
		if msg.Channel == "futures.system" {
			var notice struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(msg.Result, &notice) == nil && strings.EqualFold(notice.Type, "upgrade") {
				return fmt.Errorf("gate public ws system upgrade")
			}
			continue
		}
		if msg.Event != "update" && msg.Event != "all" {
			continue
		}
		switch msg.Channel {
		case "futures.tickers":
			s.handleTickerFrame(msg.Result)
		case "futures.candlesticks":
			s.handleCandleFrame(msg.Result)
		}
	}
}

func (s *gatePublicStream) handleTickerFrame(result json.RawMessage) {
	if len(result) == 0 {
		return
	}
	type rawTick struct {
		Contract    string      `json:"contract"`
		Last        json.Number `json:"last"`
		MarkPrice   json.Number `json:"mark_price"`
		IndexPrice  json.Number `json:"index_price"`
		FundingRate json.Number `json:"funding_rate"`
	}
	var items []rawTick
	if err := json.Unmarshal(result, &items); err != nil {
		var single rawTick
		if err2 := json.Unmarshal(result, &single); err2 != nil || single.Contract == "" {
			return
		}
		items = []rawTick{single}
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range items {
		if it.Contract == "" {
			continue
		}
		last, err := strconv.ParseFloat(string(it.Last), 64)
		if err != nil || last <= 0 {
			continue
		}
		mark, _ := strconv.ParseFloat(string(it.MarkPrice), 64)
		index, _ := strconv.ParseFloat(string(it.IndexPrice), 64)
		funding, _ := strconv.ParseFloat(string(it.FundingRate), 64)
		s.tickers[it.Contract] = GateWSTickerTick{
			Contract:    it.Contract,
			Last:        last,
			MarkPrice:   mark,
			IndexPrice:  index,
			FundingRate: funding,
			UpdatedAt:   now,
		}
	}
}

func (s *gatePublicStream) handleCandleFrame(result json.RawMessage) {
	if len(result) == 0 {
		return
	}
	// Gate futures.candlesticks frame: [{t, o, c, h, l, v, n: "5m_BTC_USDT", a, w: true}]
	type rawCandle struct {
		T json.Number `json:"t"`
		O json.Number `json:"o"`
		H json.Number `json:"h"`
		L json.Number `json:"l"`
		C json.Number `json:"c"`
		A json.Number `json:"a"`
		V json.Number `json:"v"`
		N string      `json:"n"`
		W bool        `json:"w"`
	}
	var items []rawCandle
	if err := json.Unmarshal(result, &items); err != nil {
		var single rawCandle
		if err2 := json.Unmarshal(result, &single); err2 != nil || single.N == "" {
			return
		}
		items = []rawCandle{single}
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range items {
		if !it.W {
			continue // Only record verified CLOSED candles (w: true)
		}
		parts := strings.SplitN(it.N, "_", 2)
		if len(parts) != 2 {
			continue
		}
		tf := strings.ToLower(parts[0])
		contract := parts[1]
		sec, errT := strconv.ParseInt(string(it.T), 10, 64)
		o, errO := strconv.ParseFloat(string(it.O), 64)
		h, errH := strconv.ParseFloat(string(it.H), 64)
		l, errL := strconv.ParseFloat(string(it.L), 64)
		c, errC := strconv.ParseFloat(string(it.C), 64)
		if errT != nil || errO != nil || errH != nil || errL != nil || errC != nil || c <= 0 {
			continue
		}
		vol, _ := strconv.ParseFloat(string(it.A), 64)
		if vol <= 0 {
			vol, _ = strconv.ParseFloat(string(it.V), 64)
		}
		s.closedCandles[tf+"|"+contract] = GateWSClosedCandle{
			Contract:   contract,
			Interval:   tf,
			OpenTimeMs: sec * 1000,
			Open:       o,
			High:       h,
			Low:        l,
			Close:      c,
			Volume:     vol,
			ReceivedAt: now,
		}
	}
}
