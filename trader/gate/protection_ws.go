package gate

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"time"

	gatews "github.com/gateio/gatews/go"
	"nofx/trader/types"
)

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

	conf := gatews.NewConnConfFromOption(&gatews.ConfOptions{
		App:           "futures",
		URL:           gatews.FuturesUsdtUrl,
		Key:           t.apiKey,
		Secret:        t.secretKey,
		MaxRetryConn:  3,
		SkipTlsVerify: false,
		PingInterval:  "15s",
	})
	wsLogger := log.New(os.Stdout, "[gatews] ", log.LstdFlags)
	ws, err := gatews.NewWsService(ctx, wsLogger, conf)
	if err != nil {
		if onState != nil {
			onState("disconnected")
		}
		return err
	}
	defer func() {
		if conn := ws.GetConnection(); conn != nil {
			_ = conn.Close()
		}
	}()

	emit := func(channel string) gatews.CallBack {
		return gatews.NewCallBack(func(msg *gatews.UpdateMsg) {
			if msg == nil || onEvent == nil {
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
	for _, ch := range channels {
		ws.SetCallBack(ch, emit(ch))
		if err := ws.Subscribe(ch, []string{"!all"}); err != nil {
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
		}
	}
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
