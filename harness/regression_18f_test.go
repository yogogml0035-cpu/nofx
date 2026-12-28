package harness

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func TestCompletedStepPersistsUsageBeforeReplay(t *testing.T) {
	path := tempDBPath(t)
	st, err := OpenStore(path)
	require.NoError(t, err)
	svc, err := NewService(ServiceConfig{Store: st})
	require.NoError(t, err)
	input := traderInput(12)
	task := acceptTraderTask(t, svc, input)

	step, _, err := st.BeginStep(context.Background(), Step{
		TaskID: task.ID, Attempt: 1, StepNo: 1, Kind: StepNonStream,
		RequestDigest: hashRequest(&mcp.Request{Messages: input.Messages, ToolChoice: input.ToolChoice}),
	})
	require.NoError(t, err)
	step.State = StepCompleted
	step.Result = &mcp.LLMResponse{
		Content: "<decision>[]</decision>", FinishReason: "stop",
		Usage: &mcp.UsageDetail{Present: true, PromptTokens: 900, CompletionTokens: 100, TotalTokens: 1000},
	}
	step.NotAccepted = false
	step.UpdatedAt = time.Now().UTC()
	require.NoError(t, st.UpdateStep(context.Background(), step))
	require.NoError(t, st.Close())

	st2, err := OpenStore(path)
	require.NoError(t, err)
	defer st2.Close()
	caller := &countingCaller{}
	svc2, err := NewService(ServiceConfig{Store: st2, Caller: caller})
	require.NoError(t, err)
	require.NoError(t, NewTraderTaskRunner(svc2, st2, time.Hour).RunOnce(context.Background()))

	got, err := st2.GetTask(context.Background(), task.ID)
	require.NoError(t, err)
	assert.Equal(t, TaskCompleted, got.TerminalState)
	assert.Zero(t, caller.calls)
	assert.Equal(t, 1, got.RoundsUsed, "the persisted completed step is one consumed round")
	assert.Equal(t, 1000, got.TokensUsed, "replay must charge the persisted usage, not reset it")
	assert.Equal(t, 1, got.UpstreamAccepts, "the persisted completed response proves one upstream acceptance")
}

func TestRunTaskWriteClearsReadCache(t *testing.T) {
	st, err := OpenStore(tempDBPath(t))
	require.NoError(t, err)
	defer st.Close()
	caller := &scriptedCaller{responses: []scriptedResponse{
		{resp: &mcp.LLMResponse{StreamTerminal: true, ToolCalls: []mcp.ToolCall{{
			ID: "read-1", Type: "function",
			Function: mcp.ToolCallFunction{Name: "read_state", Arguments: `{"symbol":"BTCUSDT"}`},
		}}}},
		{resp: &mcp.LLMResponse{StreamTerminal: true, ToolCalls: []mcp.ToolCall{
			{ID: "write-1", Type: "function", Function: mcp.ToolCallFunction{Name: "write_state", Arguments: `{"symbol":"BTCUSDT"}`}},
			{ID: "read-2", Type: "function", Function: mcp.ToolCallFunction{Name: "read_state", Arguments: `{"symbol":"BTCUSDT"}`}},
		}}},
		{resp: &mcp.LLMResponse{Content: "done", FinishReason: "stop", StreamTerminal: true}},
	}}
	backend := &fakeBackend{result: ToolResult{OK: true, Payload: json.RawMessage(`{"ok":true}`)}}
	svc, err := NewService(ServiceConfig{Store: st, Caller: caller})
	require.NoError(t, err)
	svc.backend = backend
	input := traderInput(11)
	task := acceptTraderTask(t, svc, input)
	require.NoError(t, svc.RunTask(context.Background(), task.ID, 1, TaskRunConfig{
		Messages: input.Messages, ToolChoice: "auto",
	}))

	reads, writes := 0, 0
	for _, req := range backend.requests {
		switch req.Name {
		case "read_state":
			reads++
		case "write_state":
			writes++
		}
	}
	assert.Equal(t, 1, writes)
	assert.Equal(t, 2, reads,
		"AC-10 requires a write to clear the read cache before the later read")
}
