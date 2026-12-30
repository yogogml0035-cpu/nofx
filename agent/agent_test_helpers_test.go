package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nofx/mcp"
	"nofx/store"
)

// scriptedAIClient returns queued LLMResponses (or errors) in order for
// CallWithRequestFull, and queued plain strings for CallWithRequest.
type scriptedAIClient struct {
	fullResponses []*mcp.LLMResponse
	fullErrs      []error
	fullCalls     int
	fullRequests  []*mcp.Request

	plainResponse string
	plainErr      error
	plainCalls    int
}

func (c *scriptedAIClient) SetAPIKey(apiKey string, customURL string, customModel string) {}
func (c *scriptedAIClient) SetTimeout(timeout time.Duration)                              {}
func (c *scriptedAIClient) CallWithMessages(systemPrompt, userPrompt string) (string, error) {
	return c.plainResponse, c.plainErr
}
func (c *scriptedAIClient) CallWithRequest(req *mcp.Request) (string, error) {
	c.plainCalls++
	return c.plainResponse, c.plainErr
}
func (c *scriptedAIClient) CallWithRequestStream(req *mcp.Request, onChunk func(string)) (string, error) {
	if onChunk != nil && c.plainErr == nil {
		onChunk(c.plainResponse)
	}
	return c.plainResponse, c.plainErr
}
func (c *scriptedAIClient) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	idx := c.fullCalls
	c.fullCalls++
	c.fullRequests = append(c.fullRequests, req)
	var err error
	if idx < len(c.fullErrs) {
		err = c.fullErrs[idx]
	}
	if err != nil {
		return nil, err
	}
	if idx < len(c.fullResponses) {
		return c.fullResponses[idx], nil
	}
	return &mcp.LLMResponse{Content: "fallthrough"}, nil
}

func newAgenticTestAgent(client mcp.AIClient) *Agent {
	a := New(nil, nil, DefaultConfig(), slog.Default())
	a.SetAIClient(client)
	return a
}

func toolCall(id, name, args string) mcp.ToolCall {
	return mcp.ToolCall{
		ID:   id,
		Type: "function",
		Function: mcp.ToolCallFunction{
			Name:      name,
			Arguments: args,
		},
	}
}

func toolNamesForTest(tools []mcp.Tool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Function.Name)
	}
	return names
}

func findToolForTest(tools []mcp.Tool, name string) *mcp.Tool {
	for i := range tools {
		if tools[i].Function.Name == name {
			return &tools[i]
		}
	}
	return nil
}

// callWriteTool runs a write tool the way a real turn does: the model calls
// it through handleToolCall and the gate answers. It returns the raw tool
// result and every card the gate emitted.
func callWriteTool(t *testing.T, a *Agent, storeUserID string, userID int64, lang, toolName, argsJSON string) (string, []ActionProposal) {
	t.Helper()
	var cards []ActionProposal
	ctx := withProposalEventEmitter(context.Background(), func(event, data string) {
		if event != StreamEventActionProposal {
			return
		}
		var p ActionProposal
		require.NoError(t, json.Unmarshal([]byte(data), &p), "action_proposal payload: %s", data)
		cards = append(cards, p)
	})
	raw := a.handleToolCall(ctx, storeUserID, userID, lang, toolCall("call_write", toolName, argsJSON))
	return raw, cards
}

// confirmToolWrite is callWriteTool followed by the user's confirm. It fails
// unless the gate emitted exactly one card.
func confirmToolWrite(t *testing.T, a *Agent, storeUserID string, userID int64, lang, toolName, argsJSON string) (ActionProposal, *ProposalExecutionResult, string) {
	t.Helper()
	raw, cards := callWriteTool(t, a, storeUserID, userID, lang, toolName, argsJSON)
	require.Len(t, cards, 1, "expected exactly one confirmation card, tool result: %s", raw)
	res, err := a.ConfirmProposal(context.Background(), storeUserID, cards[0].ProposalID, ProposalOptionConfirm, "", lang)
	require.NoError(t, err)
	return cards[0], res, raw
}

// findStrategyByName reads a strategy by display name; Strategy().Get is
// id-only.
func findStrategyByName(t *testing.T, st *store.Store, uid, name string) (*store.Strategy, bool) {
	t.Helper()
	rows, err := st.Strategy().List(uid)
	require.NoError(t, err)
	for _, row := range rows {
		if row != nil && row.Name == name {
			return row, true
		}
	}
	return nil, false
}

func listTradersNamed(t *testing.T, st *store.Store, uid, name string) []*store.Trader {
	t.Helper()
	rows, err := st.Trader().List(uid)
	require.NoError(t, err)
	var out []*store.Trader
	for _, row := range rows {
		if row != nil && row.Name == name {
			out = append(out, row)
		}
	}
	return out
}
