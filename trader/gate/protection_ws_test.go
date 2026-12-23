package gate

import (
	"context"
	"encoding/json"
	"testing"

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

	// Malformed payload still yields a full-account wakeup event so REST reconciles.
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
