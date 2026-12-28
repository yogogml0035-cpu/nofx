package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"nofx/mcp"
)

// ToolTrace is the loop's provider-neutral tool trace.
type ToolTrace struct {
	ToolCallID    string
	Round         int
	ToolName      string
	Arguments     string
	ResultSummary string
	Truncated     bool
	Error         string
	DurationMs    int64
	Timestamp     string
	Cached        bool
	Dedup         bool
}

// LoopConfig wires one bounded model/tool loop.
type LoopConfig struct {
	Budget Budget
	// Deadline is the absolute end of the cycle. When set, it includes time
	// already spent preparing the input before this loop was submitted.
	Deadline   time.Time
	Messages   []mcp.Message
	Tools      []mcp.Tool
	ToolChoice string
	Caller     ModelCaller
	// OutputBudget is the per-request output cap the backend approved. It is
	// forwarded to a remote Harness so the model's own ceiling is not mistaken
	// for a budget mismatch.
	OutputBudget int
	// ExecuteTool may be called concurrently for parallel-safe tools; it must
	// be safe for concurrent use.
	ExecuteTool  func(ctx context.Context, round int, call mcp.ToolCall) (payload string, trace ToolTrace)
	ParallelSafe func(name string) bool
	Summarize    func(payload string, maxRunes int) string
	Cache        *ToolResultCache
	OnRound      func(round RoundRecord)
}

// RoundRecord is one model round and its timing.
type RoundRecord struct {
	Round     int
	Resp      *mcp.LLMResponse
	Err       error
	StartedAt time.Time
	Duration  time.Duration
}

// LoopResult is the outcome of the bounded loop.
type LoopResult struct {
	Rounds           []RoundRecord
	Messages         []mcp.Message
	Trace            []ToolTrace
	FinalContent     string
	LastRawContent   string
	ToolCalls        int
	Tokens           int
	BudgetStopReason string
	WallTimedOut     bool
	CallErr          error
	// TaskID/ConnectionID/CycleKey identify the durable Harness task that
	// produced this result. They are empty for the in-process loop.
	TaskID          string
	ConnectionID    string
	CycleKey        string
	UpstreamAccepts int
	TaskDeadline    time.Time
	TaskCompletedAt time.Time
	// OfflineSeq is the last durable Harness event sequence delivered for this
	// task. The terminal event carries the final content.
	OfflineSeq int64
}

// ToolResultCache is the per-loop tool result cache.
type ToolResultCache struct {
	mu      sync.RWMutex
	results map[string]string
}

// NewToolResultCache builds an empty cache.
func NewToolResultCache() *ToolResultCache {
	return &ToolResultCache{results: map[string]string{}}
}

// CanonicalToolKey normalizes a tool name and JSON arguments for deduplication.
func CanonicalToolKey(name, argsJSON string) string {
	trimmed := strings.TrimSpace(argsJSON)
	if trimmed == "" {
		return name + ":{}"
	}
	var obj any
	if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
		if norm, err := json.Marshal(obj); err == nil {
			return name + ":" + string(norm)
		}
	}
	return name + ":" + trimmed
}

// Get returns a cached payload.
func (c *ToolResultCache) Get(key string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	payload, ok := c.results[key]
	return payload, ok
}

// Put stores a successful payload.
func (c *ToolResultCache) Put(key, payload string) {
	c.mu.Lock()
	c.results[key] = payload
	c.mu.Unlock()
}

// Clear drops all cached payloads.
func (c *ToolResultCache) Clear() {
	c.mu.Lock()
	c.results = map[string]string{}
	c.mu.Unlock()
}

// EstimateMessagesTokens is the loop's rough token estimate when the provider
// does not return usage.
func EstimateMessagesTokens(messages []mcp.Message) int {
	totalChars := 0
	for _, msg := range messages {
		totalChars += len(msg.Content) + len(msg.ReasoningContent)
		for _, call := range msg.ToolCalls {
			totalChars += len(call.Function.Name) + len(call.Function.Arguments)
		}
	}
	return totalChars / 4
}

// RunLoop executes the bounded model/tool loop. It is provider-neutral; the
// caller supplies the model call, tool execution and summary rendering.
func RunLoop(ctx context.Context, cfg LoopConfig) (LoopResult, error) {
	if cfg.Caller == nil {
		return LoopResult{}, errors.New("harness: loop caller is required")
	}
	cache := cfg.Cache
	if cache == nil {
		cache = NewToolResultCache()
	}
	summarize := cfg.Summarize
	if summarize == nil {
		summarize = defaultSummarize
	}
	messages := append([]mcp.Message(nil), cfg.Messages...)
	result := LoopResult{Messages: messages}
	tokens := 0

	for round := 1; cfg.Budget.MaxRounds <= 0 || round <= cfg.Budget.MaxRounds; round++ {
		if ctx.Err() != nil {
			result.BudgetStopReason = "wall_timeout"
			result.WallTimedOut = true
			break
		}
		if cfg.Budget.MaxTotalTokens > 0 && tokens >= cfg.Budget.MaxTotalTokens {
			result.BudgetStopReason = "max_total_tokens"
			break
		}

		req := &mcp.Request{Messages: messages, Tools: cfg.Tools, ToolChoice: cfg.ToolChoice, Ctx: ctx}
		started := time.Now()
		resp, err := cfg.Caller.CallWithRequestFull(req)
		record := RoundRecord{Round: round, Resp: resp, Err: err, StartedAt: started, Duration: time.Since(started)}
		result.Rounds = append(result.Rounds, record)
		if cfg.OnRound != nil {
			cfg.OnRound(record)
		}
		if err != nil {
			result.CallErr = err
			break
		}
		if resp == nil {
			resp = &mcp.LLMResponse{}
		}
		if resp.Usage != nil && resp.Usage.Present {
			roundTokens := resp.Usage.TotalTokens
			if roundTokens <= 0 {
				roundTokens = resp.Usage.PromptTokens + resp.Usage.CompletionTokens
			}
			tokens += roundTokens
		} else {
			tokens += EstimateMessagesTokens(messages) + len(resp.Content)/4
		}
		if resp.Content != "" {
			result.LastRawContent = resp.Content
		}
		if len(resp.ToolCalls) == 0 {
			result.FinalContent = resp.Content
			break
		}

		messages = append(messages, mcp.Message{
			Role: "assistant", Content: resp.Content, ReasoningContent: resp.ReasoningContent,
			RawThinkingBlocks: resp.RawThinkingBlocks, ToolCalls: resp.ToolCalls,
		})
		result.Messages = messages

		remaining := len(resp.ToolCalls)
		if cfg.Budget.MaxToolCalls > 0 {
			remaining = cfg.Budget.MaxToolCalls - result.ToolCalls
		}
		eligible := len(resp.ToolCalls)
		hitCap := false
		if eligible > remaining {
			eligible = remaining
			hitCap = true
		}
		execResults := make([]toolExecResult, eligible)
		firstIndex := map[string]int{}
		allParallel := true
		parallelSafe := func(name string) bool {
			return cfg.ParallelSafe == nil || cfg.ParallelSafe(name)
		}
		for _, call := range resp.ToolCalls[:eligible] {
			if !parallelSafe(call.Function.Name) {
				allParallel = false
			}
		}
		if allParallel {
			var wg sync.WaitGroup
			for i := 0; i < eligible; i++ {
				call := resp.ToolCalls[i]
				key := CanonicalToolKey(call.Function.Name, call.Function.Arguments)
				if cached, ok := cache.Get(key); ok {
					execResults[i] = toolExecResult{payload: cached, trace: cachedTrace(round, call, cached, summarize), cached: true, dupOf: -1}
					continue
				}
				if prev, exists := firstIndex[key]; exists {
					execResults[i] = toolExecResult{cached: true, dupOf: prev}
					continue
				}
				firstIndex[key] = i
				wg.Add(1)
				go func(idx int, call mcp.ToolCall) {
					defer wg.Done()
					payload, trace := cfg.ExecuteTool(ctx, round, call)
					trace.Round = round
					execResults[idx] = toolExecResult{payload: payload, trace: trace, dupOf: -1}
				}(i, call)
			}
			wg.Wait()
		} else {
			for i := 0; i < eligible; i++ {
				call := resp.ToolCalls[i]
				key := CanonicalToolKey(call.Function.Name, call.Function.Arguments)
				safe := parallelSafe(call.Function.Name)
				if safe {
					if cached, ok := cache.Get(key); ok {
						execResults[i] = toolExecResult{payload: cached, trace: cachedTrace(round, call, cached, summarize), cached: true, dupOf: -1}
						continue
					}
					if prev, exists := firstIndex[key]; exists {
						execResults[i] = toolExecResult{cached: true, dupOf: prev}
						continue
					}
					firstIndex[key] = i
				}
				payload, trace := cfg.ExecuteTool(ctx, round, call)
				trace.Round = round
				execResults[i] = toolExecResult{payload: payload, trace: trace, dupOf: -1}
				if !safe {
					cache.Clear()
					firstIndex = map[string]int{}
				}
			}
		}

		for i := 0; i < eligible; i++ {
			res := execResults[i]
			call := resp.ToolCalls[i]
			if res.dupOf >= 0 {
				orig := execResults[res.dupOf]
				res.payload = orig.payload
				res.trace = dedupTrace(round, call, orig, summarize)
			} else if !res.cached && res.trace.Error == "" && parallelSafe(call.Function.Name) {
				cache.Put(CanonicalToolKey(call.Function.Name, call.Function.Arguments), res.payload)
			}
			result.Trace = append(result.Trace, res.trace)
			result.ToolCalls++
			messages = append(messages, mcp.Message{Role: "tool", ToolCallID: call.ID, Content: res.payload})
		}
		result.Messages = messages

		if ctx.Err() != nil {
			result.BudgetStopReason = "wall_timeout"
			result.WallTimedOut = true
			break
		}
		if hitCap {
			result.BudgetStopReason = "max_tool_calls"
			result.Trace = append(result.Trace, blockedTrace(round, resp.ToolCalls[eligible]))
			break
		}
		if cfg.Budget.MaxRounds > 0 && round == cfg.Budget.MaxRounds {
			result.BudgetStopReason = "max_rounds"
		}
	}
	result.Tokens = tokens
	return result, nil
}

type toolExecResult struct {
	payload string
	trace   ToolTrace
	cached  bool
	dupOf   int
}

func cachedTrace(round int, call mcp.ToolCall, payload string, summarize func(string, int) string) ToolTrace {
	return ToolTrace{
		ToolCallID: call.ID, Round: round, ToolName: call.Function.Name, Arguments: call.Function.Arguments,
		ResultSummary: "[cached] " + summarize(payload, 220), Timestamp: time.Now().UTC().Format(time.RFC3339),
		Cached: true,
	}
}

func dedupTrace(round int, call mcp.ToolCall, orig toolExecResult, summarize func(string, int) string) ToolTrace {
	return ToolTrace{
		ToolCallID: call.ID, Round: round, ToolName: call.Function.Name, Arguments: call.Function.Arguments,
		ResultSummary: "[dedup] " + summarize(orig.payload, 220), Error: orig.trace.Error,
		Timestamp: time.Now().UTC().Format(time.RFC3339), Dedup: true,
	}
}

func blockedTrace(round int, call mcp.ToolCall) ToolTrace {
	return ToolTrace{
		ToolCallID: call.ID, Round: round, ToolName: call.Function.Name, Arguments: call.Function.Arguments,
		ResultSummary: "blocked: max_tool_calls budget exceeded", Error: "budget_exceeded:max_tool_calls",
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
}

func defaultSummarize(raw string, maxRunes int) string {
	runes := []rune(raw)
	if len(runes) <= maxRunes {
		return raw
	}
	return string(runes[:maxRunes]) + "…"
}
