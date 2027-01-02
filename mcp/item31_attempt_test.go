package mcp

// Item #31 / A8：实际重试链路中每个 attempt 独立留痕（开始/结束、结果、错误、
// 请求/响应 hash、provider request ID 与 usage），成功/失败/实际重试均可核对。

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func attemptTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := NewClient(
		WithProvider(ProviderCustom),
		WithHTTPClient(server.Client()),
		WithAPIKey("test-key"),
		WithBaseURL(server.URL),
		WithModel("deepseek-v4.1-flash"),
		WithMaxRetries(3),
		WithRetryWaitBase(0),
	).(*Client)
	return client
}

func TestCallAttemptsRecordEachRetry(t *testing.T) {
	var calls int32
	client := attemptTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"error":{"message":"upstream unavailable"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{
			"id": "chatcmpl-attempt-3",
			"choices": [{"message":{"content":"<decision>[]</decision>"},"finish_reason":"stop"}],
			"usage": {"prompt_tokens": 11, "completion_tokens": 5, "total_tokens": 16,
			          "completion_tokens_details":{"reasoning_tokens": 2},
			          "prompt_tokens_details":{"cached_tokens": 3}}
		}`)
	})

	content, err := client.CallWithMessages("system prompt", "user prompt")
	require.NoError(t, err)
	assert.Contains(t, content, "<decision>")

	records := client.LastCallAttemptRecords()
	require.Len(t, records, 3, "每次实际 HTTP 尝试必须独立留痕")
	assert.Equal(t, 3, client.LastCallAttempts())
	for i, record := range records[:2] {
		assert.Equal(t, i+1, record.Attempt)
		assert.Equal(t, "error", record.Result)
		assert.NotEmpty(t, record.ErrorMessage)
		assert.NotEmpty(t, record.RequestHash)
	}
	success := records[2]
	assert.Equal(t, "success", success.Result)
	assert.Equal(t, "chatcmpl-attempt-3", success.RequestID)
	assert.Equal(t, "stop", success.FinishReason)
	assert.Equal(t, 11, success.PromptTokens)
	assert.Equal(t, 5, success.CompletionTokens)
	assert.Equal(t, 16, success.TotalTokens)
	assert.Equal(t, 2, success.ReasoningTokens)
	assert.Equal(t, 3, success.CachedTokens)
	assert.True(t, success.UsagePresent)
	assert.Equal(t, "provider", success.UsageSource)
	assert.NotEmpty(t, success.ResponseHash)
	assert.Equal(t, records[0].RequestHash, success.RequestHash, "同一逻辑调用各 attempt 的请求内容 hash 相同")
}

// CallWithRequest 与 CallWithMessages 使用同一 runAttempt：重试的每个真实 HTTP attempt
// 都独立留痕，成功 attempt 也带 usage/request ID（Item #31 / C2.1 R4）。
func TestCallWithRequestRecordsEachAttempt(t *testing.T) {
	var calls int32
	client := attemptTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"error":{"message":"upstream unavailable"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{
			"id": "chatcmpl-request-2",
			"choices": [{"message":{"content":"<decision>[]</decision>"},"finish_reason":"stop"}],
			"usage": {"prompt_tokens": 7, "completion_tokens": 3, "total_tokens": 10}
		}`)
	})

	req := &Request{
		Model:    "deepseek-v4.1-flash",
		Messages: []Message{NewSystemMessage("system prompt"), NewUserMessage("user prompt")},
	}
	content, err := client.CallWithRequest(req)
	require.NoError(t, err)
	assert.Contains(t, content, "<decision>")

	records := client.LastCallAttemptRecords()
	require.Len(t, records, 2, "CallWithRequest 的每个实际 attempt 必须独立留痕")
	assert.Equal(t, 2, client.LastCallAttempts())
	assert.Empty(t, client.LastCallError())
	assert.Equal(t, 1, records[0].Attempt)
	assert.Equal(t, "error", records[0].Result)
	assert.NotEmpty(t, records[0].ErrorMessage)
	assert.NotEmpty(t, records[0].RequestHash)
	assert.Equal(t, records[0].RequestHash, records[1].RequestHash, "同一逻辑调用的重试请求 hash 相同")
	assert.Equal(t, "success", records[1].Result)
	assert.Equal(t, "chatcmpl-request-2", records[1].RequestID)
	assert.Equal(t, 7, records[1].PromptTokens)
	assert.Equal(t, 3, records[1].CompletionTokens)
	assert.Equal(t, "provider", records[1].UsageSource)
}

func TestCallAttemptsRecordFinalFailure(t *testing.T) {
	client := attemptTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"bad request"}}`)
	})
	_, err := client.CallWithMessages("system", "user")
	require.Error(t, err)
	records := client.LastCallAttemptRecords()
	require.Len(t, records, 1, "不可重试错误只记录一次真实 attempt")
	assert.Equal(t, "error", records[0].Result)
	assert.Contains(t, records[0].ErrorMessage, "400")
	assert.NotContains(t, records[0].ErrorMessage, "bad request", "raw upstream message must not persist in attempt records")
	assert.False(t, records[0].UsagePresent)
	assert.Equal(t, "unavailable", records[0].UsageSource)
	assert.Empty(t, records[0].ResponseHash)
}

func TestCallAttemptsRecordTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	t.Cleanup(server.Close)
	client := NewClient(
		WithProvider(ProviderCustom),
		WithHTTPClient(server.Client()),
		WithAPIKey("test-key"),
		WithBaseURL(server.URL),
		WithModel("deepseek-v4.1-flash"),
		WithMaxRetries(1),
		WithRetryWaitBase(0),
		WithTimeout(80*time.Millisecond),
	).(*Client)

	_, err := client.CallWithMessages("system", "user")
	require.Error(t, err)
	records := client.LastCallAttemptRecords()
	require.Len(t, records, 1)
	assert.Equal(t, "timeout", records[0].Result, "超时必须与普通错误区分并独立留痕")
	assert.NotEmpty(t, records[0].ErrorMessage)
	assert.NotEmpty(t, records[0].RequestHash)
	assert.False(t, records[0].UsagePresent)
}

func TestCallWithRequestFullRecordsEachAttempt(t *testing.T) {
	t.Run("retry succeeds with tool calls and usage", func(t *testing.T) {
		var calls int32
		client := attemptTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			n := atomic.AddInt32(&calls, 1)
			if n == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, `{"error":{"message":"transient 503"}}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{
				"id": "chatcmpl-full-2",
				"choices": [{
					"message": {
						"role": "assistant",
						"content": "",
						"tool_calls": [{"id":"call_1","type":"function","function":{"name":"get_closed_klines_slice","arguments":"{\"symbol\":\"BTCUSDT\",\"timeframe\":\"15m\"}"}}]
					},
					"finish_reason": "tool_calls"
				}],
				"usage": {
					"prompt_tokens": 21, "completion_tokens": 9, "total_tokens": 30,
					"prompt_tokens_details": {"cached_tokens": 5},
					"completion_tokens_details": {"reasoning_tokens": 4}
				}
			}`)
		})

		resp, err := client.CallWithRequestFull(&Request{
			Model:    "deepseek-v4.1-flash",
			Messages: []Message{NewSystemMessage("sys"), NewUserMessage("usr")},
		})
		require.NoError(t, err)
		require.Len(t, resp.ToolCalls, 1)
		assert.Equal(t, "get_closed_klines_slice", resp.ToolCalls[0].Function.Name)

		records := client.LastCallAttemptRecords()
		require.Len(t, records, 2)
		assert.Equal(t, "error", records[0].Result)
		assert.Equal(t, "success", records[1].Result)
		assert.Equal(t, "chatcmpl-full-2", records[1].RequestID)
		assert.Equal(t, "tool_calls", records[1].FinishReason)
		assert.Equal(t, 21, records[1].PromptTokens)
		assert.Equal(t, 9, records[1].CompletionTokens)
		assert.Equal(t, 5, records[1].CachedTokens)
		assert.Equal(t, 4, records[1].ReasoningTokens)
		assert.True(t, records[1].UsagePresent)
		assert.Equal(t, records[0].RequestHash, records[1].RequestHash)
	})

	t.Run("terminal 400 failure records single attempt", func(t *testing.T) {
		client := attemptTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"invalid tool schema"}}`)
		})
		_, err := client.CallWithRequestFull(&Request{
			Model:    "deepseek-v4.1-flash",
			Messages: []Message{NewUserMessage("hi")},
		})
		require.Error(t, err)
		records := client.LastCallAttemptRecords()
		require.Len(t, records, 1)
		assert.Equal(t, "error", records[0].Result)
		assert.Contains(t, records[0].ErrorMessage, "400")
		assert.False(t, records[0].UsagePresent)
	})

	t.Run("timeout records timeout result", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}))
		t.Cleanup(server.Close)
		client := NewClient(
			WithProvider(ProviderCustom),
			WithHTTPClient(server.Client()),
			WithAPIKey("test-key"),
			WithBaseURL(server.URL),
			WithModel("deepseek-v4.1-flash"),
			WithMaxRetries(1),
			WithRetryWaitBase(0),
			WithTimeout(80*time.Millisecond),
		).(*Client)
		_, err := client.CallWithRequestFull(&Request{
			Model:    "deepseek-v4.1-flash",
			Messages: []Message{NewUserMessage("hi")},
		})
		require.Error(t, err)
		records := client.LastCallAttemptRecords()
		require.Len(t, records, 1)
		assert.Equal(t, "timeout", records[0].Result)
	})

	t.Run("client timeout retries and succeeds on next attempt", func(t *testing.T) {
		var calls int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if atomic.AddInt32(&calls, 1) == 1 {
				select {
				case <-r.Context().Done():
				case <-time.After(2 * time.Second):
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"id":"req-2","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
		}))
		t.Cleanup(server.Close)
		client := NewClient(
			WithProvider(ProviderCustom),
			WithHTTPClient(server.Client()),
			WithAPIKey("test-key"),
			WithBaseURL(server.URL),
			WithModel("deepseek-v4.1-flash"),
			WithMaxRetries(2),
			WithRetryWaitBase(0),
			WithTimeout(80*time.Millisecond),
		).(*Client)
		resp, err := client.CallWithRequestFull(&Request{
			Model:    "deepseek-v4.1-flash",
			Messages: []Message{NewUserMessage("hi")},
		})
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, "ok", resp.Content)
		assert.Equal(t, 2, client.LastCallAttempts())
		records := client.LastCallAttemptRecords()
		require.Len(t, records, 2)
		assert.Equal(t, "timeout", records[0].Result)
		assert.Equal(t, "success", records[1].Result)
	})

	t.Run("caller deadline exceeded does not retry", func(t *testing.T) {
		var calls int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&calls, 1)
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		}))
		t.Cleanup(server.Close)
		client := NewClient(
			WithProvider(ProviderCustom),
			WithHTTPClient(server.Client()),
			WithAPIKey("test-key"),
			WithBaseURL(server.URL),
			WithModel("deepseek-v4.1-flash"),
			WithMaxRetries(3),
			WithRetryWaitBase(0),
			WithTimeout(5*time.Second),
		).(*Client)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
		defer cancel()
		_, err := client.CallWithRequestFull(&Request{
			Model:    "deepseek-v4.1-flash",
			Messages: []Message{NewUserMessage("hi")},
			Ctx:      ctx,
		})
		require.Error(t, err)
		assert.Equal(t, int32(1), atomic.LoadInt32(&calls))
		assert.Equal(t, 1, client.LastCallAttempts())
	})
}
