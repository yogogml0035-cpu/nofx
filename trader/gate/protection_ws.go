package gate

import (
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gate/gateapi-go/v7"
	"github.com/gorilla/websocket"
	"nofx/logger"
	"nofx/trader/types"
)

const (
	gateFuturesUsdtWSURL = "wss://fx-ws.gateio.ws/v4/ws/usdt"

	channelFuturesAutoOrders = "futures.autoorders"
	channelFuturesPositions  = "futures.positions"
	channelFuturesOrders     = "futures.orders"
	channelFuturesSystem     = "futures.system"
	channelFuturesPing       = "futures.ping"
	channelFuturesPong       = "futures.pong"

	wsHandshakeTimeout = 15 * time.Second
	wsPingInterval     = 15 * time.Second
	wsReadTimeout      = 45 * time.Second
	wsWriteTimeout     = 10 * time.Second
)

type gateWSAuth struct {
	Method string `json:"method"`
	Key    string `json:"KEY"`
	Sign   string `json:"SIGN"`
}

type gateWSRequest struct {
	Time    int64       `json:"time"`
	Channel string      `json:"channel"`
	Event   string      `json:"event,omitempty"`
	Payload []string    `json:"payload,omitempty"`
	Auth    *gateWSAuth `json:"auth,omitempty"`
}

type gateWSError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type gateWSMessage struct {
	Time    int64           `json:"time"`
	TimeMs  int64           `json:"time_ms"`
	Channel string          `json:"channel"`
	Event   string          `json:"event"`
	Error   *gateWSError    `json:"error"`
	Result  json.RawMessage `json:"result"`
}

func signGateWS(secret, channel, event string, ts int64) string {
	msg := fmt.Sprintf("channel=%s&event=%s&time=%d", channel, event, ts)
	mac := hmac.New(sha512.New, []byte(secret))
	_, _ = mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil))
}

func signGateREST(secret, method, fullPath, query, body string, ts string) string {
	bodyHash := sha512.Sum512([]byte(body))
	payload := fmt.Sprintf("%s\n%s\n%s\n%s\n%s",
		strings.ToUpper(method),
		fullPath,
		query,
		hex.EncodeToString(bodyHash[:]),
		ts,
	)
	mac := hmac.New(sha512.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// SubscribeProtectionEvents connects directly to Gate Futures USDT private WebSocket v4
// (futures.autoorders, futures.positions, futures.orders) with
// X-Gate-Size-Decimal: 1, strict context cancellation (zero ghost reconnects after stop),
// explicit ping/read-deadline liveness checks, and rolling upgrade handling.
// REST remains the sole authority for protection state.
func (t *GateTrader) SubscribeProtectionEvents(
	ctx context.Context,
	onEvent func(types.ProtectionMonitorEvent),
	onState func(state string),
) error {
	if t.apiKey == "" || t.secretKey == "" {
		if onState != nil {
			onState("disconnected")
		}
		return errors.New("gate credentials are empty; cannot open protection WebSocket")
	}

	userID, err := t.resolveAccountUserID(ctx)
	if err != nil {
		if onState != nil {
			onState("disconnected")
		}
		return err
	}

	wsEndpoint := t.wsURL
	if wsEndpoint == "" {
		wsEndpoint = gateFuturesUsdtWSURL
		if override := os.Getenv("GATE_WS_URL"); override != "" {
			wsEndpoint = override
		}
	}

	dialer := websocket.Dialer{
		Proxy:            http.ProxyFromEnvironment,
		HandshakeTimeout: wsHandshakeTimeout,
	}
	headers := http.Header{}
	headers.Set("X-Gate-Size-Decimal", "1")
	headers.Set("X-Gate-Channel-Id", "nofx")

	conn, _, err := dialer.DialContext(ctx, wsEndpoint, headers)
	if err != nil {
		if onState != nil {
			onState("disconnected")
		}
		return fmt.Errorf("gate protection WebSocket dial failed: %w", err)
	}

	var writeMu sync.Mutex
	writeJSON := func(v interface{}) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
		return conn.WriteJSON(v)
	}

	// Ensure cancellation unblocks ReadMessage immediately without leaking sockets.
	doneCh := make(chan struct{})
	var closeOnce sync.Once
	closeConn := func() {
		closeOnce.Do(func() {
			_ = conn.Close()
		})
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

	channels := []string{
		channelFuturesAutoOrders,
		channelFuturesPositions,
		channelFuturesOrders,
	}
	payload := []string{userID, "!all"}
	nowSec := time.Now().Unix()
	pendingAck := make(map[string]bool, len(channels))
	for _, ch := range channels {
		pendingAck[ch] = true
		req := gateWSRequest{
			Time:    nowSec,
			Channel: ch,
			Event:   "subscribe",
			Payload: payload,
			Auth: &gateWSAuth{
				Method: "api_key",
				Key:    t.apiKey,
				Sign:   signGateWS(t.secretKey, ch, "subscribe", nowSec),
			},
		}
		if err := writeJSON(req); err != nil {
			if onState != nil {
				onState("disconnected")
			}
			return fmt.Errorf("gate protection WebSocket subscribe %s failed: %w", ch, err)
		}
	}

	connectedEmitted := false
	markConnected := func() {
		if connectedEmitted {
			return
		}
		connectedEmitted = true
		if onState != nil {
			onState("connected")
		}
		logger.Infof("[gatews] Connected protection streams (%s, %s, %s) user=%s",
			channelFuturesAutoOrders, channelFuturesPositions, channelFuturesOrders, userID)
	}

	// Periodic application-level heartbeat per Gate Futures WS v4 spec.
	pingErrCh := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(wsPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-doneCh:
				return
			case <-ticker.C:
				if err := writeJSON(gateWSRequest{
					Time:    time.Now().Unix(),
					Channel: channelFuturesPing,
				}); err != nil {
					select {
					case pingErrCh <- err:
					default:
					}
					closeConn()
					return
				}
			}
		}
	}()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				if onState != nil {
					onState("disconnected")
				}
				return nil
			}
			select {
			case pingErr := <-pingErrCh:
				return fmt.Errorf("gate protection WebSocket heartbeat failed: %w", pingErr)
			default:
			}
			return fmt.Errorf("gate protection WebSocket read failed: %w", err)
		}

		var msg gateWSMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			logger.Warnf("[gatews] Malformed frame ignored: %v", err)
			continue
		}

		if msg.Channel == channelFuturesPong {
			continue
		}

		if msg.Channel == channelFuturesSystem {
			if isGateSystemUpgrade(msg.Result) {
				logger.Infof("[gatews] Received futures.system upgrade notice; recycling connection cleanly")
				return errors.New("gate futures.system requested graceful reconnect")
			}
			continue
		}

		if msg.Error != nil && msg.Error.Code != 0 {
			logger.Warnf("[gatews] channel %s error: code=%d msg=%s", msg.Channel, msg.Error.Code, msg.Error.Message)
			return fmt.Errorf("gate protection WebSocket channel %s error (code=%d): %s", msg.Channel, msg.Error.Code, msg.Error.Message)
		}

		if msg.Event == "subscribe" {
			delete(pendingAck, msg.Channel)
			if len(pendingAck) == 0 {
				markConnected()
			}
			continue
		}
		if msg.Event == "unsubscribe" {
			continue
		}
		// Any valid update frame confirms the stream is live even if an ACK frame was omitted.
		markConnected()

		if onEvent == nil {
			continue
		}
		rawTs := msg.TimeMs
		if rawTs <= 0 {
			rawTs = msg.Time
		}
		for _, ev := range decodeProtectionWSEvents(msg.Channel, msg.Event, msg.Result, rawTs) {
			onEvent(ev)
		}
	}
}

func isGateSystemUpgrade(result json.RawMessage) bool {
	if len(result) == 0 {
		return false
	}
	var notice struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(result, &notice); err == nil && strings.EqualFold(notice.Type, "upgrade") {
		return true
	}
	return false
}

func (t *GateTrader) resolveAccountUserID(ctx context.Context) (string, error) {
	t.userIDMu.Lock()
	cached := t.cachedUserID
	t.userIDMu.Unlock()
	if cached != "" {
		return cached, nil
	}

	authCtx, cancel := t.signedContext(ctx)
	defer cancel()

	cacheUID := func(id int64) string {
		uid := strconv.FormatInt(id, 10)
		t.userIDMu.Lock()
		t.cachedUserID = uid
		t.userIDMu.Unlock()
		return uid
	}

	// 1. Prefer FuturesApi.ListPositions (int64 User) when any position entry is present.
	var posErr error
	if positions, _, err := t.client.FuturesApi.ListPositions(authCtx, "usdt", nil); err == nil {
		for _, pos := range positions {
			if pos.User > 0 {
				return cacheUID(pos.User), nil
			}
		}
	} else {
		posErr = err
	}

	// 2. Query GET /futures/usdt/accounts directly: Gate always returns `"user": <int64>`
	// even when the account is flat (0 positions) and works with futures-only API keys
	// that receive 403 FORBIDDEN on AccountApi.GetAccountDetail.
	var futuresAccErr error
	if uid, err := t.resolveUserIDFromFuturesAccount(authCtx); err == nil && uid > 0 {
		return cacheUID(uid), nil
	} else if err != nil {
		futuresAccErr = err
	}

	// 3. Final fallback: AccountApi.GetAccountDetail (works on general keys).
	accountDetail, _, err := t.client.AccountApi.GetAccountDetail(authCtx)
	if err != nil {
		if posErr != nil || futuresAccErr != nil {
			return "", fmt.Errorf("failed to resolve gate user_id (positions: %v; futures_account: %v; account: %w)", posErr, futuresAccErr, err)
		}
		return "", fmt.Errorf("failed to resolve gate user_id for protection WebSocket: %w", err)
	}
	if accountDetail.UserId <= 0 {
		return "", errors.New("gate account detail returned empty user_id for protection WebSocket")
	}
	return cacheUID(accountDetail.UserId), nil
}

// signedContext carries the Gate V4 credentials the SDK needs for signed calls.
func (t *GateTrader) signedContext(ctx context.Context) (context.Context, context.CancelFunc) {
	authCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	return context.WithValue(authCtx, gateapi.ContextGateAPIV4, gateapi.GateAPIV4{
		Key:    t.apiKey,
		Secret: t.secretKey,
	}), cancel
}

// resolveUserIDFromFuturesAccount reads the raw JSON from GET /futures/usdt/accounts because
// gateapi-go/v7's FuturesAccount struct omits the `user` field even though Gate APIv4 always sends it.
func (t *GateTrader) resolveUserIDFromFuturesAccount(ctx context.Context) (int64, error) {
	cfg := t.client.GetConfig()
	basePath := strings.TrimRight(cfg.BasePath, "/")
	if basePath == "" {
		basePath = "https://api.gateio.ws/api/v4"
	}
	endpoint := basePath + "/futures/usdt/accounts"
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return 0, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("KEY", t.apiKey)
	req.Header.Set("Timestamp", ts)
	req.Header.Set("SIGN", signGateREST(t.secretKey, http.MethodGet, parsed.Path, parsed.RawQuery, "", ts))
	req.Header.Set("X-Gate-Size-Decimal", "1")
	req.Header.Set("X-Gate-Channel-Id", "nofx")

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var payload struct {
		User   int64 `json:"user"`
		UserID int64 `json:"user_id"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return 0, err
	}
	if payload.User > 0 {
		return payload.User, nil
	}
	if payload.UserID > 0 {
		return payload.UserID, nil
	}
	return 0, errors.New("futures account response omitted user field")
}

func decodeProtectionWSEvents(channel, event string, result json.RawMessage, rawTime int64) []types.ProtectionMonitorEvent {
	tsMs := rawTime
	if tsMs > 0 && tsMs < 1_000_000_000_000 {
		tsMs *= 1000
	}
	if tsMs <= 0 {
		tsMs = time.Now().UTC().UnixMilli()
	}
	type wsContractItem struct {
		Contract string `json:"contract"`
		Initial  struct {
			Contract string `json:"contract"`
		} `json:"initial"`
	}
	if len(result) > 0 {
		var items []wsContractItem
		if err := json.Unmarshal(result, &items); err == nil && len(items) > 0 {
			events := make([]types.ProtectionMonitorEvent, 0, len(items))
			for _, item := range items {
				contract := item.Contract
				if contract == "" {
					contract = item.Initial.Contract
				}
				events = append(events, types.ProtectionMonitorEvent{
					Symbol:    contract,
					Channel:   channel,
					Event:     event,
					RawTimeMs: tsMs,
				})
			}
			return events
		}
		var single wsContractItem
		if err := json.Unmarshal(result, &single); err == nil && (single.Contract != "" || single.Initial.Contract != "") {
			contract := single.Contract
			if contract == "" {
				contract = single.Initial.Contract
			}
			return []types.ProtectionMonitorEvent{{
				Symbol:    contract,
				Channel:   channel,
				Event:     event,
				RawTimeMs: tsMs,
			}}
		}
	}
	return []types.ProtectionMonitorEvent{{
		Channel:   channel,
		Event:     event,
		RawTimeMs: tsMs,
	}}
}

var _ types.ProtectionEventSubscriber = (*GateTrader)(nil)
