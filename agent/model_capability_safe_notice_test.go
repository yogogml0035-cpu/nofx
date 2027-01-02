package agent

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentForceModelUpdateReturnsStructuredWarningNotice(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)

	raw := a.toolManageModelConfig("default", `{"action":"update","model_id":"model-1","context_window":14000,"max_output_tokens":12000,"force":true}`)
	var payload struct {
		Status         string `json:"status"`
		StoppedTraders int    `json:"stopped_traders"`
		Warning        struct {
			Code   string         `json:"code"`
			Params map[string]int `json:"params"`
		} `json:"warning"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &payload), raw)
	require.Equal(t, "ok", payload.Status, raw)
	require.Equal(t, 1, payload.StoppedTraders)
	assert.Equal(t, "MODEL_FORCED_STOP_APPLIED", payload.Warning.Code)
	assert.Equal(t, 1, payload.Warning.Params["stopped_traders"])
	for _, forbidden := range []string{"desired_state", "runtime_status", "restricted", "model_capability_reduced"} {
		assert.NotContains(t, raw, forbidden)
	}
}
