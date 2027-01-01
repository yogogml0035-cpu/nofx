package store

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	g06UUID1 = "3f6c2a4e-1234-4abc-8def-0123456789ab"
	g06UUID2 = "8b9d0e1f-5678-4cde-9abc-abcdef012345"
)

func g06ToolResultPayload(ex1, ex2 string) string {
	m := map[string]any{
		"call_id": "call-g06-1",
		"name":    "execute_trade",
		"ok":      true,
		"result": map[string]any{
			"status":                     "account_clarification_required",
			"requires_account_selection": true,
			"accounts": []map[string]any{
				{"exchange_id": ex1, "exchange": "gate", "name": g06UUID1, "account_name": "Gate 主账户", "testnet": false},
				{"exchange_id": ex2, "exchange": "binance", "name": "Binance Sub", "account_name": "sub-2", "testnet": true},
			},
		},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func g06ChoicesFromJSON(t *testing.T, raw string) []map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &m))
	arr, ok := m["account_choices"].([]any)
	require.True(t, ok, "account_choices array must be present: %s", raw)
	out := make([]map[string]any, 0, len(arr))
	for _, v := range arr {
		cm, ok := v.(map[string]any)
		require.True(t, ok)
		out = append(out, cm)
	}
	return out
}

func TestStaticFixG06UUIDExchangeIDSurvivesPersistAndProjection(t *testing.T) {
	st, _ := newAgentTaskTestStore(t)
	tasks := st.AgentTask()
	ctx := context.Background()
	task, _, err := tasks.CreateTask(ctx, agentTaskCreateRequest("task-g06", "user-a", "req-g06", "digest-g06"))
	require.NoError(t, err)
	_, err = tasks.MarkRunning(ctx, task.ID)
	require.NoError(t, err)

	_, _, err = tasks.AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: task.ID, Attempt: 1, SourceSeq: 1, Type: "tool_result",
		Payload: g06ToolResultPayload(g06UUID1, g06UUID2),
	})
	require.NoError(t, err)
	events, err := tasks.ListTaskEvents(ctx, "user-a", AgentTaskChannelWeb, task.ID, 0, 10)
	require.NoError(t, err)
	require.Len(t, events, 1)

	choices := g06ChoicesFromJSON(t, events[0].Payload)
	require.Len(t, choices, 2)
	assert.Equal(t, g06UUID1, choices[0]["exchange_id"], "persisted choice 0 must keep UUID exchange_id")
	assert.Equal(t, g06UUID2, choices[1]["exchange_id"], "persisted choice 1 must keep UUID exchange_id")
	assert.Equal(t, "", choices[0]["name"], "bare UUID display name must stay hidden")
	assert.Equal(t, "Gate 主账户", choices[0]["account_name"])
	assert.Equal(t, "Binance Sub", choices[1]["name"])

	snap := CompressAgentTaskEvents(task, events, "completed", "")
	require.Len(t, snap.Tools, 1)
	require.Len(t, snap.Tools[0].AccountChoices, 2)
	assert.Equal(t, g06UUID1, snap.Tools[0].AccountChoices[0].ExchangeID, "snapshot projection must keep UUID exchange_id")
	assert.Equal(t, g06UUID2, snap.Tools[0].AccountChoices[1].ExchangeID, "snapshot projection must keep UUID exchange_id")
	assert.Equal(t, "", snap.Tools[0].AccountChoices[0].Name)
}

func TestStaticFixG06IdentifierRedactsSecretsAndControlChars(t *testing.T) {
	raw := g06ToolResultPayload("acct\n-1\r", "api_key=ABCDEFGHIJKLMNOP123456")
	norm, changed := NormalizeAgentToolEventPayload("tool_result", []byte(raw))
	require.True(t, changed)
	require.Contains(t, string(norm), "account_choices")
	assert.NotContains(t, string(norm), "ABCDEFGHIJKLMNOP123456", "api_key secret must be stripped from exchange_id")
	choices := g06ChoicesFromJSON(t, string(norm))
	require.NotEmpty(t, choices)
	assert.Equal(t, "acct-1", choices[0]["exchange_id"])
	assert.NotContains(t, choices[0]["exchange_id"], "\n")
	assert.NotContains(t, choices[0]["exchange_id"], "\r")

	idsRaw := g06ToolResultPayload(g06UUID1, g06UUID2)
	pass1, _ := NormalizeAgentToolEventPayload("tool_result", []byte(idsRaw))
	pass2, _ := NormalizeAgentToolEventPayload("tool_result", pass1)
	c1 := g06ChoicesFromJSON(t, string(pass1))
	c2 := g06ChoicesFromJSON(t, string(pass2))
	require.Len(t, c1, 2)
	require.Len(t, c2, 2)
	assert.Equal(t, g06UUID1, c1[0]["exchange_id"])
	assert.Equal(t, g06UUID1, c2[0]["exchange_id"], "re-normalized replay must keep UUID exchange_id")
	assert.False(t, strings.ContainsAny(string(c2[0]["exchange_id"].(string)), "\r\n"))
}
