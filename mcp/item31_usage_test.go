package mcp

import "testing"

// Item #31 / A8：provider 返回的 usage 按真实字段（输入/输出/总量/推理/cache）与 request ID 解析；
// 缺 usage 时保留 unavailable（Present=false），不填 0 冒充真实。
func TestParseMCPResponseFullCapturesUsageAndRequestID(t *testing.T) {
	client := NewClient().(*Client)
	body := []byte(`{
		"id": "req-abc-123",
		"choices": [{"message": {"content": "{\"decision\":[]}", "reasoning_content": "thinking"}, "finish_reason": "stop"}],
		"usage": {
			"prompt_tokens": 140130,
			"completion_tokens": 977,
			"total_tokens": 141107,
			"completion_tokens_details": {"reasoning_tokens": 512},
			"prompt_tokens_details": {"cached_tokens": 2048}
		}
	}`)
	resp, err := client.ParseMCPResponseFull(body)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if resp.RequestID != "req-abc-123" {
		t.Errorf("RequestID = %q", resp.RequestID)
	}
	if resp.FinishReason != "stop" {
		t.Errorf("FinishReason = %q", resp.FinishReason)
	}
	u := resp.Usage
	if u == nil || !u.Present {
		t.Fatalf("usage not captured: %+v", u)
	}
	if u.PromptTokens != 140130 || u.CompletionTokens != 977 || u.TotalTokens != 141107 {
		t.Errorf("token fields = %+v", u)
	}
	if u.ReasoningTokens != 512 || u.CachedTokens != 2048 {
		t.Errorf("reasoning/cached = %d/%d", u.ReasoningTokens, u.CachedTokens)
	}
	if u.RawSummary == "" {
		t.Error("raw usage summary must be kept for audit")
	}

	// usage 缺失：不得把 0 当真实值
	noUsage := []byte(`{"id":"req-2","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)
	resp2, err := client.ParseMCPResponseFull(noUsage)
	if err != nil {
		t.Fatalf("parse without usage: %v", err)
	}
	if resp2.Usage == nil {
		t.Fatal("usage object should exist with Present=false")
	}
	if resp2.Usage.Present {
		t.Fatal("missing usage must not be reported as present")
	}

	// LastResponse 供交易路径读取
	if got := client.LastResponse(); got == nil || got.RequestID != "req-2" {
		t.Fatalf("LastResponse not updated: %+v", got)
	}
}

// 逻辑调用尝试次数与最后错误必须可读（重试/超时留痕）。
func TestClientTracksCallAttempts(t *testing.T) {
	client := NewClient().(*Client)
	client.setCallOutcome(3, "timeout")
	if client.LastCallAttempts() != 3 {
		t.Errorf("attempts = %d", client.LastCallAttempts())
	}
	if client.LastCallError() != "timeout" {
		t.Errorf("error = %q", client.LastCallError())
	}
}