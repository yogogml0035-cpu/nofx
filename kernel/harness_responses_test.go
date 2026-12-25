package kernel

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

// responsesHarnessServer records every Responses API body the Harness sends so
// the test can assert the exact wire shape of each round.
type responsesHarnessServer struct {
	mu        sync.Mutex
	bodies    []map[string]any
	paths     []string
	responder func(call int) string
}

func (s *responsesHarnessServer) body(t *testing.T, index int) map[string]any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Less(t, index, len(s.bodies), "request %d was never sent", index)
	return s.bodies[index]
}

func (s *responsesHarnessServer) path(index int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index >= len(s.paths) {
		return ""
	}
	return s.paths[index]
}

func newResponsesHarnessClient(t *testing.T, responder func(call int) string) (*mcp.Client, *responsesHarnessServer) {
	t.Helper()
	record := &responsesHarnessServer{responder: responder}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		record.mu.Lock()
		record.bodies = append(record.bodies, body)
		record.paths = append(record.paths, r.URL.Path)
		call := len(record.bodies)
		record.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, record.responder(call))
	}))
	t.Cleanup(srv.Close)

	client := mcp.NewClient(
		mcp.WithProvider(mcp.ProviderOpenAI),
		mcp.WithModel("gpt-test"),
		mcp.WithAPIKey("test-key"),
		mcp.WithBaseURL(srv.URL+"/v1"),
		mcp.WithHTTPClient(srv.Client()),
		mcp.WithLogger(mcp.NewNoopLogger()),
		mcp.WithMaxRetries(1),
		mcp.WithRetryWaitBase(time.Millisecond),
		mcp.WithAPIProtocol(mcp.APIProtocolOpenAIResponses),
	).(*mcp.Client)
	return client, record
}

func responsesMessageBody(id, text string, inputTokens, outputTokens int) string {
	raw, err := json.Marshal(map[string]any{
		"id":     id,
		"status": "completed",
		"output": []any{map[string]any{
			"type": "message",
			"role": "assistant",
			"content": []any{map[string]any{
				"type": "output_text",
				"text": text,
			}},
		}},
		"usage": map[string]any{
			"input_tokens": inputTokens, "output_tokens": outputTokens, "total_tokens": inputTokens + outputTokens,
		},
	})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func responsesFunctionCallBody(id, callID, name, arguments string) string {
	raw, err := json.Marshal(map[string]any{
		"id":     id,
		"status": "completed",
		"output": []any{map[string]any{
			"type": "function_call", "call_id": callID, "name": name, "arguments": arguments,
		}},
		"usage": map[string]any{"input_tokens": 100, "output_tokens": 20, "total_tokens": 120},
	})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestRunDecisionHarnessSpeaksResponsesWireThroughRepairRounds(t *testing.T) {
	ctx, engine, _ := harnessTestFixture()
	responder := func(call int) string {
		switch call {
		case 1:
			return responsesFunctionCallBody("resp_r1", "call_h1", ToolGetContractMetrics, `{"symbol":"BTCUSDT"}`)
		case 2:
			return responsesMessageBody("resp_r2",
				`<reasoning>Hold off</reasoning><decision>[{"symbol":"BTCUSDT","action":"wait"`, 200, 30)
		default:
			return responsesMessageBody("resp_r3",
				`<decision>[{"symbol":"BTCUSDT","action":"wait","reasoning":"repaired"}]</decision>`, 300, 40)
		}
	}
	client, record := newResponsesHarnessClient(t, responder)

	got, err := RunDecisionHarness(ctx, client, engine, "balanced", DefaultHarnessBudget())
	require.NoError(t, err)
	require.Len(t, got.Decisions, 1)
	assert.Equal(t, "wait", got.Decisions[0].Action)
	assert.Equal(t, "repaired", got.Decisions[0].Reasoning)
	assert.Equal(t, "Hold off", got.CoTTrace)
	assert.Equal(t, 3, got.HarnessSummary.Rounds)
	assert.Equal(t, 1, got.HarnessSummary.ToolCalls)
	assert.Equal(t, []string{"/v1/responses", "/v1/responses", "/v1/responses"},
		[]string{record.path(0), record.path(1), record.path(2)})

	first := record.body(t, 0)
	assert.Equal(t, false, first["store"])
	assert.Equal(t, "auto", first["tool_choice"])
	tools, ok := first["tools"].([]any)
	require.True(t, ok)
	assert.NotEmpty(t, tools)

	second := record.body(t, 1)
	input, ok := second["input"].([]any)
	require.True(t, ok, "input must be an array: %#v", second["input"])
	require.Len(t, input, 3)
	callItem, ok := input[1].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "function_call", callItem["type"])
	assert.Equal(t, "call_h1", callItem["call_id"])
	outputItem, ok := input[2].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "function_call_output", outputItem["type"])
	assert.Equal(t, "call_h1", outputItem["call_id"])

	repair := record.body(t, 2)
	assert.Equal(t, "none", repair["tool_choice"], "the format-repair round must disable tools")
	repairTools, ok := repair["tools"].([]any)
	require.True(t, ok)
	assert.NotEmpty(t, repairTools, "tool_choice none still needs the flat tool list")
}

func TestRunDecisionHarnessSpeaksResponsesWireThroughSemanticRepair(t *testing.T) {
	ctx, engine, closedAtISO := harnessTestFixture()
	ctx.Positions = nil
	ctx.Account.Principal = 10000
	ctx.Account.AvailableBalance = 9000
	ctx.IsCrossMargin = false
	ctx.MarketDataMap["BTCUSDT"].CurrentPrice = 50000

	responder := func(call int) string {
		switch call {
		case 1:
			return responsesMessageBody("resp_s1",
				`<reasoning>Strong breakout long.</reasoning><decision>[{"symbol":"BTCUSDT","action":"open_long","leverage":5,"stop_loss":35000,"take_profit":58000,"confidence":85,"structure_timeframe":"15m","structure_closed_at":"`+closedAtISO+`"}]</decision>`,
				200, 30)
		default:
			return responsesMessageBody("resp_s2",
				`<decision>[{"symbol":"BTCUSDT","action":"open_long","leverage":5,"stop_loss":48500,"take_profit":58000,"confidence":85,"structure_timeframe":"15m","structure_closed_at":"`+closedAtISO+`"}]</decision>`,
				300, 40)
		}
	}
	client, record := newResponsesHarnessClient(t, responder)

	got, err := RunDecisionHarness(ctx, client, engine, "balanced", DefaultHarnessBudget())
	require.NoError(t, err)
	require.Len(t, got.Decisions, 1)
	assert.Equal(t, "open_long", got.Decisions[0].Action)
	assert.InDelta(t, 48500.0, got.Decisions[0].StopLoss, 1e-6)
	assert.Equal(t, 2, got.HarnessSummary.Rounds)
	assert.Equal(t, "acted", got.HarnessSummary.DecisionKind)
	assert.Contains(t, got.CoTTrace, "Strong breakout long.")

	repair := record.body(t, 1)
	assert.Equal(t, "none", repair["tool_choice"], "the semantic-repair round must disable tools")
	repairTools, ok := repair["tools"].([]any)
	require.True(t, ok)
	assert.NotEmpty(t, repairTools, "tool_choice none still needs the flat tool list")
}
