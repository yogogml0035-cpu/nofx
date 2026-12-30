package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"nofx/mcp"
)

func TestRunAgenticTurnDirectAnswer(t *testing.T) {
	client := &scriptedAIClient{
		fullResponses: []*mcp.LLMResponse{{Content: "你好，我是 NOFX 助手。"}},
	}
	a := newAgenticTestAgent(client)

	answer, handled, err := a.runAgenticTurn(context.Background(), "default", 1, "zh", "你好", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !handled {
		t.Fatal("expected turn to be handled")
	}
	if answer != "你好，我是 NOFX 助手。" {
		t.Fatalf("answer = %q", answer)
	}
	if client.fullCalls != 1 {
		t.Fatalf("fullCalls = %d, want 1", client.fullCalls)
	}
	// Tools must be offered on the request.
	if len(client.fullRequests[0].Tools) == 0 {
		t.Fatal("expected tools to be attached to the LLM request")
	}
	// Conversation must be recorded in history.
	msgs := a.history.Get(1)
	if len(msgs) != 2 || msgs[0].Role != "user" || msgs[1].Role != "assistant" {
		t.Fatalf("history = %+v, want user+assistant turns", msgs)
	}
}

func TestRunAgenticTurnToolRoundTrip(t *testing.T) {
	client := &scriptedAIClient{
		fullResponses: []*mcp.LLMResponse{
			{ToolCalls: []mcp.ToolCall{toolCall("call_1", "definitely_not_a_tool", "{}")}},
			{Content: "done"},
		},
	}
	a := newAgenticTestAgent(client)

	var toolEvents []string
	onEvent := func(event, data string) {
		if event == StreamEventTool {
			toolEvents = append(toolEvents, data)
		}
	}

	answer, handled, err := a.runAgenticTurn(context.Background(), "default", 2, "en", "do something", onEvent)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !handled || answer != "done" {
		t.Fatalf("handled=%v answer=%q", handled, answer)
	}
	if client.fullCalls != 2 {
		t.Fatalf("fullCalls = %d, want 2", client.fullCalls)
	}
	if len(toolEvents) != 1 || toolEvents[0] != "definitely_not_a_tool" {
		t.Fatalf("toolEvents = %v", toolEvents)
	}

	// The second request must carry the assistant tool-call message and the
	// tool result message with matching ToolCallID.
	second := client.fullRequests[1]
	var sawAssistantToolCall, sawToolResult bool
	for _, m := range second.Messages {
		if m.Role == "assistant" && len(m.ToolCalls) == 1 && m.ToolCalls[0].ID == "call_1" {
			sawAssistantToolCall = true
		}
		if m.Role == "tool" && m.ToolCallID == "call_1" {
			sawToolResult = true
			if !strings.Contains(m.Content, "unknown tool") {
				t.Fatalf("tool result = %q, want unknown-tool error payload", m.Content)
			}
		}
	}
	if !sawAssistantToolCall || !sawToolResult {
		t.Fatalf("tool round-trip messages missing: assistant=%v tool=%v", sawAssistantToolCall, sawToolResult)
	}
}

func TestRunAgenticTurnFirstCallFailureReturnsError(t *testing.T) {
	upstreamErr := errors.New("upstream 500")
	client := &scriptedAIClient{
		fullErrs: []error{upstreamErr},
	}
	a := newAgenticTestAgent(client)

	_, handled, err := a.runAgenticTurn(context.Background(), "default", 3, "zh", "hi", nil)
	if !errors.Is(err, upstreamErr) {
		t.Fatalf("first-round model failure must surface as the turn error, got %v", err)
	}
	if !handled {
		t.Fatal("a failed first round must not be handed to a keyword fallback (handled=false)")
	}
	if got := a.history.Get(3); len(got) != 0 {
		t.Fatalf("history should stay empty when nothing was answered, got %+v", got)
	}
}

func TestRunAgenticTurnMidLoopFailureReportsExecutedTools(t *testing.T) {
	client := &scriptedAIClient{
		fullResponses: []*mcp.LLMResponse{
			{ToolCalls: []mcp.ToolCall{toolCall("call_1", "definitely_not_a_tool", "{}")}},
		},
		fullErrs: []error{nil, errors.New("upstream timeout")},
	}
	a := newAgenticTestAgent(client)

	answer, handled, err := a.runAgenticTurn(context.Background(), "default", 4, "zh", "do it", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !handled {
		t.Fatal("mid-loop failure must be handled (tools already executed)")
	}
	if !strings.Contains(answer, "definitely_not_a_tool") {
		t.Fatalf("answer should mention the executed tool, got %q", answer)
	}
}

func TestRunAgenticTurnUsesTurnClientOverPinnedClient(t *testing.T) {
	turnClient := &scriptedAIClient{fullResponses: []*mcp.LLMResponse{{Content: "answer from this turn's model"}}}
	pinned := &scriptedAIClient{fullResponses: []*mcp.LLMResponse{{Content: "answer from the pinned client"}}}
	a := newAgenticTestAgent(pinned)

	ctx := WithTurnAIClient(context.Background(), turnClient)
	answer, handled, err := a.runAgenticTurn(ctx, "default", 7, "zh", "hi", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !handled {
		t.Fatal("direct answer must be handled")
	}
	if answer != "answer from this turn's model" {
		t.Fatalf("answer must come from the turn client, got %q", answer)
	}
	if turnClient.fullCalls != 1 {
		t.Fatalf("turn client calls = %d, want 1", turnClient.fullCalls)
	}
	if pinned.fullCalls != 0 {
		t.Fatalf("pinned client must not be used when the turn carries its own client, got %d calls", pinned.fullCalls)
	}
}

func TestRunAgenticTurnRoundLimitTriggersWrapUp(t *testing.T) {
	responses := make([]*mcp.LLMResponse, 0, agenticMaxToolRounds)
	for i := 0; i < agenticMaxToolRounds; i++ {
		responses = append(responses, &mcp.LLMResponse{
			ToolCalls: []mcp.ToolCall{toolCall("call_x", "definitely_not_a_tool", "{}")},
		})
	}
	client := &scriptedAIClient{
		fullResponses: responses,
		plainResponse: "summary of what happened",
	}
	a := newAgenticTestAgent(client)

	answer, handled, err := a.runAgenticTurn(context.Background(), "default", 5, "en", "loop forever", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !handled {
		t.Fatal("expected handled=true at round limit")
	}
	if answer != "summary of what happened" {
		t.Fatalf("answer = %q, want wrap-up summary", answer)
	}
	if client.fullCalls != agenticMaxToolRounds {
		t.Fatalf("fullCalls = %d, want %d", client.fullCalls, agenticMaxToolRounds)
	}
	if client.plainCalls != 1 {
		t.Fatalf("plainCalls = %d, want 1 wrap-up call", client.plainCalls)
	}
}

func TestRunAgenticTurnIncludesRecentHistory(t *testing.T) {
	client := &scriptedAIClient{
		fullResponses: []*mcp.LLMResponse{{Content: "answer"}},
	}
	a := newAgenticTestAgent(client)
	a.history.Add(6, "user", "前一个问题")
	a.history.Add(6, "assistant", "前一个回答")

	if _, handled, err := a.runAgenticTurn(context.Background(), "default", 6, "zh", "新问题", nil); err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}

	req := client.fullRequests[0]
	var sawPrevUser, sawPrevAssistant bool
	for _, m := range req.Messages {
		if m.Role == "user" && m.Content == "前一个问题" {
			sawPrevUser = true
		}
		if m.Role == "assistant" && m.Content == "前一个回答" {
			sawPrevAssistant = true
		}
	}
	if !sawPrevUser || !sawPrevAssistant {
		t.Fatalf("recent history missing from request: user=%v assistant=%v", sawPrevUser, sawPrevAssistant)
	}
}

// AC-13: the turn path has one entry point. A reply that promises background
// work is corrected because no background task exists. Ported from the
// retired unified router guards.
func TestGuardUnsupportedAsyncPromiseBlocksFakeProgress(t *testing.T) {
	for _, tc := range []struct {
		lang  string
		reply string
	}{
		{"zh", "诊断正在进行中，请稍等，我一两分钟后告诉你亏损原因。"},
		{"en", "I'm still running the diagnosis, please wait and I'll let you know."},
	} {
		guarded, blocked := guardUnsupportedAsyncPromise(tc.lang, tc.reply)
		if !blocked {
			t.Fatalf("a fake background promise must be blocked: %q", tc.reply)
		}
		if guarded == tc.reply {
			t.Fatalf("the promise must be replaced with the truth, got %q", guarded)
		}
	}
	plain := "当前账户没有开仓。"
	if guarded, blocked := guardUnsupportedAsyncPromise("zh", plain); blocked || guarded != plain {
		t.Fatalf("a plain answer must pass through, blocked=%v guarded=%q", blocked, guarded)
	}
}
