package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/gate/gateapi-go/v7"
	gatews "github.com/gateio/gatews/go"
	"nofx/logger"
	"nofx/trader/types"
)

type gatewsLogWriter struct{}

func (gatewsLogWriter) Write(p []byte) (int, error) {
	msg := strings.TrimSpace(string(p))
	if msg != "" {
		logger.Infof("[gatews] %s", msg)
	}
	return len(p), nil
}

// SubscribeProtectionEvents connects to Gate Futures USDT private WebSocket streams
// (futures.autoorders, futures.positions, futures.orders) via the official gatews SDK
// and emits lightweight wakeup events. REST remains the sole authority for protection state.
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

	wsCtx, wsCancel := context.WithCancel(ctx)
	defer wsCancel()

	conf := gatews.NewConnConfFromOption(&gatews.ConfOptions{
		App:           "futures",
		URL:           gatews.FuturesUsdtUrl,
		Key:           t.apiKey,
		Secret:        t.secretKey,
		MaxRetryConn:  3,
		SkipTlsVerify: false,
		PingInterval:  "15s",
	})
	wsLogger := log.New(gatewsLogWriter{}, "", 0)
	ws, err := gatews.NewWsService(wsCtx, wsLogger, conf)
	if err != nil {
		if onState != nil {
			onState("disconnected")
		}
		return err
	}
	defer func() {
		wsCancel()
		if conn := ws.GetConnection(); conn != nil {
			_ = conn.Close()
		}
	}()

	emit := func(channel string) gatews.CallBack {
		return gatews.NewCallBack(func(msg *gatews.UpdateMsg) {
			if msg == nil {
				return
			}
			if msg.Error != nil {
				logger.Warnf("[gatews] channel %s error: code=%d msg=%s", channel, msg.Error.Code, msg.Error.Message)
				if onState != nil {
					onState("degraded")
				}
				return
			}
			if msg.Event == "subscribe" || msg.Event == "unsubscribe" {
				return
			}
			if onEvent == nil {
				return
			}
			for _, ev := range decodeProtectionWSEvents(channel, msg.Event, msg.Result, msg.Time) {
				onEvent(ev)
			}
		})
	}

	channels := []string{
		gatews.ChannelFutureAutoOrders,
		gatews.ChannelFuturePositions,
		gatews.ChannelFutureOrder,
	}
	payload := []string{userID, "!all"}
	for _, ch := range channels {
		ws.SetCallBack(ch, emit(ch))
		if err := ws.Subscribe(ch, payload); err != nil {
			if onState != nil {
				onState("disconnected")
			}
			return err
		}
	}

	lastState := "connected"
	if onState != nil {
		onState(lastState)
	}
	logger.Infof("[gatews] Subscribed protection streams (%s, %s, %s)",
		gatews.ChannelFutureAutoOrders, gatews.ChannelFuturePositions, gatews.ChannelFutureOrder)

	// gatews leaves Status()=="reconnecting" indefinitely once MaxRetryConn is exhausted,
	// so return an error after a bounded grace period to let the monitor rebuild the client.
	const staleReconnectLimit = 10 * time.Second
	var nonConnectedSince time.Time
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			if onState != nil {
				onState("disconnected")
			}
			return nil
		case <-ticker.C:
			state := ws.Status()
			if state == "" {
				state = "disconnected"
			}
			if state != lastState {
				lastState = state
				if onState != nil {
					onState(state)
				}
			}
			if state == "connected" {
				nonConnectedSince = time.Time{}
				continue
			}
			if nonConnectedSince.IsZero() {
				nonConnectedSince = time.Now()
			} else if time.Since(nonConnectedSince) >= staleReconnectLimit {
				return fmt.Errorf("protection WebSocket remained %s for over %v; restarting", state, staleReconnectLimit)
			}
		}
	}
}

func (t *GateTrader) resolveAccountUserID(ctx context.Context) (string, error) {
	t.userIDMu.Lock()
	cached := t.cachedUserID
	t.userIDMu.Unlock()
	if cached != "" {
		return cached, nil
	}

	// Gate's SDK requires ContextGateAPIV4 on the call context; a bare context omits KEY/SIGN headers.
	authCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	authCtx = context.WithValue(authCtx, gateapi.ContextGateAPIV4, gateapi.GateAPIV4{
		Key:    t.apiKey,
		Secret: t.secretKey,
	})

	// Prefer FuturesApi.ListPositions (int64 User) so futures-only API keys connect
	// without requiring high-privilege Account read permission.
	var posErr error
	if positions, _, err := t.client.FuturesApi.ListPositions(authCtx, "usdt", nil); err == nil {
		for _, pos := range positions {
			if pos.User > 0 {
				uid := strconv.FormatInt(pos.User, 10)
				t.userIDMu.Lock()
				t.cachedUserID = uid
				t.userIDMu.Unlock()
				return uid, nil
			}
		}
	} else {
		posErr = err
	}

	accountDetail, _, err := t.client.AccountApi.GetAccountDetail(authCtx)
	if err != nil {
		if posErr != nil {
			return "", fmt.Errorf("failed to resolve gate user_id (positions: %v; account: %w)", posErr, err)
		}
		return "", fmt.Errorf("failed to resolve gate user_id for protection WebSocket: %w", err)
	}
	if accountDetail.UserId <= 0 {
		return "", errors.New("gate account detail returned empty user_id for protection WebSocket")
	}
	uid := strconv.FormatInt(accountDetail.UserId, 10)
	t.userIDMu.Lock()
	t.cachedUserID = uid
	t.userIDMu.Unlock()
	return uid, nil
}

func decodeProtectionWSEvents(channel, event string, result json.RawMessage, rawTime int64) []types.ProtectionMonitorEvent {
	tsMs := rawTime
	if tsMs > 0 && tsMs < 1_000_000_000_000 {
		tsMs *= 1000
	}
	if tsMs <= 0 {
		tsMs = time.Now().UTC().UnixMilli()
	}
	var items []struct {
		Contract string `json:"contract"`
		Initial  struct {
			Contract string `json:"contract"`
		} `json:"initial"`
	}
	if len(result) > 0 {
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
	}
	return []types.ProtectionMonitorEvent{{
		Channel:   channel,
		Event:     event,
		RawTimeMs: tsMs,
	}}
}

var _ types.ProtectionEventSubscriber = (*GateTrader)(nil)
