package harness

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

type loopFakeCaller struct {
	responses []*mcp.LLMResponse
	calls     int
}

func (c *loopFakeCaller) CallWithRequestFull(*mcp.Request) (*mcp.LLMResponse, error) {
	if c.calls >= len(c.responses) {
		return &mcp.LLMResponse{Content: "fallthrough"}, nil
	}
	resp := c.responses[c.calls]
	c.calls++
	return resp, nil
}

func toolCall(id, args string) mcp.ToolCall {
	return mcp.ToolCall{ID: id, Type: "function", Function: mcp.ToolCallFunction{Name: "get", Arguments: args}}
}

func TestRunLoopDeduplicatesAndCachesTools(t *testing.T) {
	caller := &loopFakeCaller{responses: []*mcp.LLMResponse{
		{ToolCalls: []mcp.ToolCall{toolCall("a", `{"x":1}`), toolCall("b", `{"x":1}`), toolCall("c", `{"x":2}`)}},
		{ToolCalls: []mcp.ToolCall{toolCall("d", `{"x":1}`)}},
		{Content: "done"},
	}}
	executions := map[string]int{}
	var mu sync.Mutex
	result, err := RunLoop(context.Background(), LoopConfig{
		Budget: Budget{MaxRounds: 4, MaxToolCalls: 8, MaxTotalTokens: 1000, WallTimeout: time.Minute},
		Caller: caller,
		ExecuteTool: func(_ context.Context, _ int, call mcp.ToolCall) (string, ToolTrace) {
			mu.Lock()
			executions[call.Function.Arguments]++
			mu.Unlock()
			return "result-" + call.Function.Arguments, ToolTrace{ToolCallID: call.ID, ToolName: call.Function.Name, Arguments: call.Function.Arguments}
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 3, len(result.Rounds))
	assert.Equal(t, 4, result.ToolCalls)
	mu.Lock()
	assert.Equal(t, 1, executions[`{"x":1}`], "duplicate calls in a round execute once")
	assert.Equal(t, 1, executions[`{"x":2}`])
	mu.Unlock()
	assert.True(t, result.Trace[1].Dedup)
	assert.True(t, result.Trace[3].Cached, "a later round reuses the cached result")
	assert.Equal(t, 1, result.Trace[0].Round)
	assert.Equal(t, 2, result.Trace[3].Round)
	assert.Equal(t, "done", result.FinalContent)
}

func TestRunLoopStopsAtMaxRounds(t *testing.T) {
	caller := &loopFakeCaller{}
	for i := 0; i < 5; i++ {
		caller.responses = append(caller.responses, &mcp.LLMResponse{ToolCalls: []mcp.ToolCall{toolCall(fmt.Sprintf("c%d", i), `{}`)}})
	}
	result, err := RunLoop(context.Background(), LoopConfig{
		Budget: Budget{MaxRounds: 2, MaxToolCalls: 8, MaxTotalTokens: 1000, WallTimeout: time.Minute},
		Caller: caller,
		ExecuteTool: func(_ context.Context, _ int, call mcp.ToolCall) (string, ToolTrace) {
			return "ok", ToolTrace{ToolCallID: call.ID, ToolName: call.Function.Name, Arguments: call.Function.Arguments}
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "max_rounds", result.BudgetStopReason)
	assert.Equal(t, 2, len(result.Rounds))
}

func TestRunLoopWallTimeout(t *testing.T) {
	caller := &loopFakeCaller{responses: []*mcp.LLMResponse{{ToolCalls: []mcp.ToolCall{toolCall("slow", `{}`)}}}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	result, err := RunLoop(ctx, LoopConfig{
		Budget: Budget{MaxRounds: 4, MaxToolCalls: 8, MaxTotalTokens: 1000, WallTimeout: time.Minute},
		Caller: caller,
		ExecuteTool: func(ctx context.Context, _ int, call mcp.ToolCall) (string, ToolTrace) {
			<-ctx.Done()
			return "", ToolTrace{ToolCallID: call.ID, ToolName: call.Function.Name, Arguments: call.Function.Arguments}
		},
	})
	require.NoError(t, err)
	assert.Equal(t, "wall_timeout", result.BudgetStopReason)
	assert.True(t, result.WallTimedOut)
}

// AC-10: a non-parallel-safe write invalidates previously cached reads, so a
// later read in the same round observes the write instead of the stale cache.
func TestRunLoopWriteToolClearsReadCache(t *testing.T) {
	caller := &loopFakeCaller{responses: []*mcp.LLMResponse{
		{ToolCalls: []mcp.ToolCall{{ID: "read-1", Type: "function", Function: mcp.ToolCallFunction{Name: "read", Arguments: `{"x":1}`}}}},
		{ToolCalls: []mcp.ToolCall{
			{ID: "write-1", Type: "function", Function: mcp.ToolCallFunction{Name: "write", Arguments: `{"x":1}`}},
			{ID: "read-2", Type: "function", Function: mcp.ToolCallFunction{Name: "read", Arguments: `{"x":1}`}},
		}},
		{Content: "done"},
	}}
	executions := map[string]int{}
	result, err := RunLoop(context.Background(), LoopConfig{
		Budget:       Budget{MaxRounds: 4, MaxToolCalls: 8, MaxTotalTokens: 1000, WallTimeout: time.Minute},
		Caller:       caller,
		ParallelSafe: func(name string) bool { return name == "read" },
		ExecuteTool: func(_ context.Context, _ int, call mcp.ToolCall) (string, ToolTrace) {
			executions[call.Function.Name]++
			return call.Function.Name + "-" + call.Function.Arguments, ToolTrace{
				ToolCallID: call.ID, ToolName: call.Function.Name, Arguments: call.Function.Arguments,
			}
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, executions["read"], "a write must clear cached reads")
	assert.Equal(t, 1, executions["write"])
	assert.Equal(t, "done", result.FinalContent)
}
