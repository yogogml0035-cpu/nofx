package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
	"nofx/mcp/provider"
)

const (
	codeReasoningUnsupported = "REASONING_EFFORT_UNSUPPORTED"
	codeModelRequestRejected = "MODEL_REQUEST_REJECTED"
)

func newProtocolClient(protocol mcp.APIProtocol, baseURL string, httpClient *http.Client, effort string) mcp.AIClient {
	opts := []mcp.ClientOption{
		mcp.WithModel("gpt-test"),
		mcp.WithBaseURL(baseURL),
		mcp.WithAPIKey("test-key"),
		mcp.WithAPIProtocol(protocol),
		mcp.WithReasoningEffort(effort),
		mcp.WithHTTPClient(httpClient),
		mcp.WithMaxRetries(3),
		mcp.WithRetryWaitBase(time.Millisecond),
		mcp.WithLogger(mcp.NewNoopLogger()),
	}
	if protocol == mcp.APIProtocolAnthropicMessages {
		opts = append(opts, mcp.WithProvider(mcp.ProviderClaude))
		return provider.NewClaudeClientWithOptions(opts...)
	}
	opts = append(opts, mcp.WithProvider(mcp.ProviderOpenAI))
	return mcp.NewClient(opts...)
}

func lastCallErrorOf(t *testing.T, client mcp.AIClient) string {
	t.Helper()
	reporter, ok := client.(interface{ LastCallError() string })
	require.True(t, ok, "client must expose LastCallError")
	return reporter.LastCallError()
}

func assertSafeErrorText(t *testing.T, text, wantCode string, forbidden ...string) {
	t.Helper()
	assert.Contains(t, text, wantCode, "expected safe business code in %q", text)
	for _, bad := range append([]string{"http://", "https://", "127.0.0.1", "10.99."}, forbidden...) {
		assert.NotContains(t, text, bad, "unsafe raw upstream text or endpoint leaked in %q", text)
	}
}

func assertWireEffort(t *testing.T, protocol mcp.APIProtocol, raw []byte, effort string) {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body), string(raw))
	switch protocol {
	case mcp.APIProtocolOpenAIResponses:
		reasoning, ok := body["reasoning"].(map[string]any)
		require.True(t, ok, "responses wire body missing reasoning object: %s", raw)
		assert.Equal(t, effort, reasoning["effort"], "effort must pass through verbatim")
	case mcp.APIProtocolOpenAIChatCompletions:
		assert.Equal(t, effort, body["reasoning_effort"], "effort must pass through verbatim")
	case mcp.APIProtocolAnthropicMessages:
		thinking, ok := body["thinking"].(map[string]any)
		require.True(t, ok, "anthropic wire body missing thinking block: %s", raw)
		wantBudget := float64(16384)
		if effort == mcp.ReasoningEffortMax {
			wantBudget = 30976
		}
		assert.Equal(t, wantBudget, thinking["budget_tokens"], "thinking budget must follow configured tier, not high tier 8192")
		assert.Greater(t, thinking["budget_tokens"], float64(8192), "xhigh/max must never be capped at high budget")
	}
}

func successBody(protocol mcp.APIProtocol) string {
	switch protocol {
	case mcp.APIProtocolOpenAIResponses:
		return `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}`
	case mcp.APIProtocolAnthropicMessages:
		return `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":3}}`
	default:
		return `{"id":"chatcmpl_1","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`
	}
}

func successSSE(protocol mcp.APIProtocol) string {
	switch protocol {
	case mcp.APIProtocolOpenAIResponses:
		return `data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}}` + "\n\n"
	case mcp.APIProtocolAnthropicMessages:
		return "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":5,\"output_tokens\":1}}}\n\n" +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	default:
		return "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n" +
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	}
}

func TestThreeProtocolEffortPassthroughWithoutDowngradeOrRetry(t *testing.T) {
	protocols := []mcp.APIProtocol{
		mcp.APIProtocolOpenAIResponses,
		mcp.APIProtocolOpenAIChatCompletions,
		mcp.APIProtocolAnthropicMessages,
	}
	efforts := []string{mcp.ReasoningEffortXHigh, mcp.ReasoningEffortMax}

	for _, protocol := range protocols {
		for _, effort := range efforts {
			for _, entrypoint := range []string{"full", "stream", "messages"} {
				t.Run(string(protocol)+"/"+effort+"/"+entrypoint, func(t *testing.T) {
					var calls atomic.Int32
					var lastRaw []byte
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						calls.Add(1)
						raw, _ := io.ReadAll(r.Body)
						lastRaw = raw
						if entrypoint == "stream" {
							w.Header().Set("Content-Type", "text/event-stream")
							_, _ = io.WriteString(w, successSSE(protocol))
							return
						}
						w.Header().Set("Content-Type", "application/json")
						_, _ = io.WriteString(w, successBody(protocol))
					}))
					defer srv.Close()

					client := newProtocolClient(protocol, srv.URL, srv.Client(), effort)
					switch entrypoint {
					case "full":
						resp, err := client.CallWithRequestFull(&mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("hi")}})
						require.NoError(t, err)
						assert.Equal(t, "ok", resp.Content)
					case "stream":
						streamer, ok := client.(mcp.StreamFullAIClient)
						require.True(t, ok)
						resp, err := streamer.CallWithRequestStreamFull(context.Background(), &mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("hi")}}, nil)
						require.NoError(t, err)
						assert.Equal(t, "ok", resp.Content)
					case "messages":
						text, err := client.CallWithMessages("system", "hi")
						require.NoError(t, err)
						assert.Equal(t, "ok", text)
					}

					assert.Equal(t, int32(1), calls.Load(), "upstream_calls must be exactly 1")
					assertWireEffort(t, protocol, lastRaw, effort)
				})
			}
		}
	}
}

func TestReasoningEffortErrorAllowlistAcrossProtocols(t *testing.T) {
	type errCase struct {
		name     string
		protocol mcp.APIProtocol
		body     string
		want     string
	}
	rawSecret := "RAW_UPSTREAM_SECRET_MARKER"
	cases := []errCase{
		// openai_responses structured error.param names reasoning.effort or reasoning_effort
		{"responses param reasoning.effort", mcp.APIProtocolOpenAIResponses,
			`{"error":{"type":"invalid_request_error","code":"unsupported_value","param":"reasoning.effort","message":"Unsupported value max at http://10.99.1.2:8080/v1 ` + rawSecret + `"}}`,
			codeReasoningUnsupported},
		{"responses param reasoning_effort", mcp.APIProtocolOpenAIResponses,
			`{"error":{"type":"invalid_request_error","code":"unsupported_value","param":"reasoning_effort","message":"bad effort ` + rawSecret + `"}}`,
			codeReasoningUnsupported},
		// openai_chat_completions structured error.param
		{"chat param reasoning_effort", mcp.APIProtocolOpenAIChatCompletions,
			`{"error":{"type":"invalid_request_error","code":"unsupported_value","param":"reasoning_effort","message":"Unsupported value: max ` + rawSecret + `"}}`,
			codeReasoningUnsupported},
		{"chat param reasoning.effort", mcp.APIProtocolOpenAIChatCompletions,
			`{"error":{"type":"invalid_request_error","code":"unsupported_value","param":"reasoning.effort","message":"Unsupported value: max"}}`,
			codeReasoningUnsupported},
		// anthropic_messages structured error.param / error.field (native envelope, explicit param/field)
		{"anthropic param thinking.budget_tokens", mcp.APIProtocolAnthropicMessages,
			`{"type":"error","error":{"type":"invalid_request_error","param":"thinking.budget_tokens","code":"invalid_value","message":"thinking.budget_tokens rejected ` + rawSecret + ` http://10.99.1.3:9000"}}`,
			codeReasoningUnsupported},
		{"anthropic field thinking.budget_tokens", mcp.APIProtocolAnthropicMessages,
			`{"type":"error","error":{"type":"invalid_request_error","field":"thinking.budget_tokens","message":"budget invalid"}}`,
			codeReasoningUnsupported},

		// Counterexamples: max_tokens / context_length while reasoning_effort=max
		{"chat param max_tokens with reasoning message", mcp.APIProtocolOpenAIChatCompletions,
			`{"error":{"type":"invalid_request_error","code":"invalid_value","param":"max_tokens","message":"max_tokens too small for reasoning_effort max ` + rawSecret + `"}}`,
			codeModelRequestRejected},
		{"responses param max_tokens", mcp.APIProtocolOpenAIResponses,
			`{"error":{"type":"invalid_request_error","code":"max_output_tokens_exceeded","param":"max_tokens","message":"max_tokens limit ` + rawSecret + ` http://10.99.2.2/v1"}}`,
			codeModelRequestRejected},
		{"anthropic param max_tokens", mcp.APIProtocolAnthropicMessages,
			`{"type":"error","error":{"type":"invalid_request_error","param":"max_tokens","message":"max_tokens must exceed thinking budget ` + rawSecret + `"}}`,
			codeModelRequestRejected},
		{"chat param context_length", mcp.APIProtocolOpenAIChatCompletions,
			`{"error":{"type":"invalid_request_error","code":"context_length_exceeded","param":"context_length","message":"context_length exceeded ` + rawSecret + `"}}`,
			codeModelRequestRejected},
		{"message mentions context_length only", mcp.APIProtocolOpenAIChatCompletions,
			`{"error":{"type":"invalid_request_error","message":"This model's maximum context_length is exceeded for reasoning_effort=max ` + rawSecret + `"}}`,
			codeModelRequestRejected},

		// Counterexamples: message/code mentions reasoning_effort without exact structured field
		{"unstructured message mentions reasoning_effort", mcp.APIProtocolOpenAIChatCompletions,
			`{"error":{"type":"invalid_request_error","param":null,"message":"max is not supported for reasoning_effort ` + rawSecret + ` http://10.99.3.3:8443/upstream"}}`,
			codeModelRequestRejected},
		{"responses message-only max not supported", mcp.APIProtocolOpenAIResponses,
			`{"error":{"type":"invalid_request_error","code":"unsupported_value","message":"max is not supported by this model ` + rawSecret + `"}}`,
			codeModelRequestRejected},
		{"code names reasoning_effort but param null", mcp.APIProtocolOpenAIChatCompletions,
			`{"error":{"type":"invalid_request_error","code":"reasoning_effort","param":null,"message":"invalid value ` + rawSecret + `"}}`,
			codeModelRequestRejected},
		{"anthropic message-only thinking budget", mcp.APIProtocolAnthropicMessages,
			`{"type":"error","error":{"type":"invalid_request_error","message":"thinking.budget_tokens is too high ` + rawSecret + `"}}`,
			codeModelRequestRejected},
		{"near-miss param name", mcp.APIProtocolOpenAIChatCompletions,
			`{"error":{"type":"invalid_request_error","param":"reasoning_effort_level","message":"bad level"}}`,
			codeModelRequestRejected},
		{"generic unclassified 400", mcp.APIProtocolOpenAIChatCompletions,
			`{"error":{"type":"invalid_request_error","message":"bad request ` + rawSecret + `"}}`,
			codeModelRequestRejected},
		{"non-json HTML 400 with internal URL", mcp.APIProtocolOpenAIChatCompletions,
			`<html>Bad Gateway proxy at http://10.99.4.4:8080 ` + rawSecret + `</html>`,
			codeModelRequestRejected},
	}

	for _, tc := range cases {
		for _, entrypoint := range []string{"full", "request", "stream", "messages"} {
			t.Run(tc.name+"/"+entrypoint, func(t *testing.T) {
				var calls atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					_, _ = io.Copy(io.Discard, r.Body)
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("x-request-id", "req_safe_123")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, tc.body)
				}))
				defer srv.Close()

				effort := mcp.ReasoningEffortMax
				if tc.protocol == mcp.APIProtocolAnthropicMessages {
					effort = mcp.ReasoningEffortXHigh
				}
				client := newProtocolClient(tc.protocol, srv.URL, srv.Client(), effort)
				var err error
				switch entrypoint {
				case "full":
					_, err = client.CallWithRequestFull(&mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("hi")}})
				case "request":
					_, err = client.CallWithRequest(&mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("hi")}})
				case "stream":
					_, err = client.CallWithRequestStream(&mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("hi")}}, nil)
				case "messages":
					_, err = client.CallWithMessages("system", "hi")
				}

				require.Error(t, err, "400 must fail")
				assertSafeErrorText(t, err.Error(), tc.want, rawSecret, "max is not supported", "context_length")
				assertSafeErrorText(t, lastCallErrorOf(t, client), tc.want, rawSecret)
				var upstreamErr *mcp.UpstreamError
				require.True(t, errors.As(err, &upstreamErr), "400 must return typed *mcp.UpstreamError, got %T", err)
				assert.Equal(t, 400, upstreamErr.StatusCode)
				assert.Equal(t, "req_safe_123", upstreamErr.RequestID, "safe operation/request id header must be preserved")
				assert.Equal(t, int32(1), calls.Load(), "400 rejection must send exactly one upstream request")
			})
		}
	}
}

func protocolLetter(i int) string { return string(rune('a' + i)) }

func TestReasoningEffortClassifierParamPriorityOverField(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "param max_tokens beats field reasoning_effort",
			body: `{"error":{"type":"invalid_request_error","param":"max_tokens","field":"reasoning_effort","message":"max_tokens invalid"}}`,
			want: codeModelRequestRejected,
		},
		{
			name: "param max_tokens beats field thinking.budget_tokens",
			body: `{"type":"error","error":{"type":"invalid_request_error","param":"max_tokens","field":"thinking.budget_tokens"}}`,
			want: codeModelRequestRejected,
		},
		{
			name: "param context_length beats field reasoning.effort",
			body: `{"error":{"param":"context_length","field":"reasoning.effort"}}`,
			want: codeModelRequestRejected,
		},
		{
			name: "param reasoning_effort beats field max_tokens",
			body: `{"error":{"type":"invalid_request_error","param":"reasoning_effort","field":"max_tokens","message":"effort rejected"}}`,
			want: codeReasoningUnsupported,
		},
		{
			name: "param reasoning_effort beats field context_length",
			body: `{"error":{"param":"reasoning_effort","field":"context_length"}}`,
			want: codeReasoningUnsupported,
		},
		{
			name: "param reasoning.effort beats field max_tokens",
			body: `{"type":"error","error":{"param":"reasoning.effort","field":"max_tokens"}}`,
			want: codeReasoningUnsupported,
		},
		{
			name: "top-level param max_tokens beats field reasoning_effort",
			body: `{"param":"max_tokens","field":"reasoning_effort"}`,
			want: codeModelRequestRejected,
		},
		{
			name: "top-level param reasoning_effort beats field max_tokens",
			body: `{"param":"reasoning_effort","field":"max_tokens"}`,
			want: codeReasoningUnsupported,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			uerr := mcp.NewUpstreamErrorFromBody(http.StatusBadRequest, []byte(tc.body))
			require.NotNil(t, uerr)
			assert.Equal(t, http.StatusBadRequest, uerr.StatusCode)
			assert.Equal(t, tc.want, uerr.Code, "non-empty param must win over conflicting field")
		})
	}
}

func TestStreamEmbeddedErrorsNeverLeakUpstreamText(t *testing.T) {
	rawSecret := "RAW_SSE_ERROR_BODY_MARKER"
	cases := []struct {
		protocol mcp.APIProtocol
		sse      string
		want     string
	}{
		{
			protocol: mcp.APIProtocolOpenAIResponses,
			sse:      "data: {\"type\":\"error\",\"code\":\"rate_limit_exceeded\",\"message\":\"" + rawSecret + " http://10.99.5.1\"}\n\n",
			want:     "MODEL_RATE_LIMITED",
		},
		{
			protocol: mcp.APIProtocolOpenAIResponses,
			sse:      "data: {\"type\":\"response.failed\",\"response\":{\"id\":\"r1\",\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"" + rawSecret + "\"}}}\n\n",
			want:     "MODEL_REQUEST_REJECTED",
		},
		{
			protocol: mcp.APIProtocolOpenAIResponses,
			sse:      "data: {\"type\":\"response.failed\",\"response\":{\"id\":\"r2\",\"status\":\"failed\",\"error\":{\"code\":\"unsupported_value\",\"param\":\"reasoning.effort\",\"message\":\"" + rawSecret + "\"}}}\n\n",
			want:     codeReasoningUnsupported,
		},
		{
			protocol: mcp.APIProtocolAnthropicMessages,
			sse:      "data: {\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"message\":\"" + rawSecret + "\"}}\n\n",
			want:     codeModelRequestRejected,
		},
		{
			protocol: mcp.APIProtocolAnthropicMessages,
			sse:      "data: {\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"param\":\"thinking.budget_tokens\",\"message\":\"" + rawSecret + "\"}}\n\n",
			want:     codeReasoningUnsupported,
		},
	}
	for i, tc := range cases {
		t.Run(tc.want+"/case_"+strconv.Itoa(i), func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.sse)
			}))
			defer srv.Close()

			client := newProtocolClient(tc.protocol, srv.URL, srv.Client(), mcp.ReasoningEffortMax)
			streamer, ok := client.(mcp.StreamFullAIClient)
			require.True(t, ok)
			_, err := streamer.CallWithRequestStreamFull(context.Background(), &mcp.Request{
				Messages: []mcp.Message{mcp.NewUserMessage("hi")},
			}, nil)
			require.Error(t, err)
			assertSafeErrorText(t, err.Error(), tc.want, rawSecret)
			assert.Equal(t, int32(1), calls.Load())
		})
	}
}

func TestTransportErrorOmitsInternalEndpointURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	baseURL := srv.URL
	srv.Close()

	client := newProtocolClient(mcp.APIProtocolOpenAIChatCompletions, baseURL, &http.Client{Timeout: 2 * time.Second}, mcp.ReasoningEffortMax)
	_, err := client.CallWithRequest(&mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("hi")}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to send request")
	assert.NotContains(t, err.Error(), "127.0.0.1")
	assert.NotContains(t, err.Error(), baseURL)
	assert.ErrorIs(t, err, mcp.ErrRequestNotSent, "dial refusal must still prove request not sent")

	lastErr := lastCallErrorOf(t, client)
	assert.NotContains(t, lastErr, "127.0.0.1")
	assert.NotContains(t, lastErr, baseURL)
}

func TestUpstreamRequestIDRejectsUnsafeHeaderText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-request-id", "http://10.99.1.9/raw request id")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"param":"max_tokens","message":"bad"}}`)
	}))
	defer srv.Close()

	client := newProtocolClient(mcp.APIProtocolOpenAIChatCompletions, srv.URL, srv.Client(), mcp.ReasoningEffortMax)
	_, err := client.CallWithRequestFull(&mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("hi")}})
	require.Error(t, err)
	var upstreamErr *mcp.UpstreamError
	require.True(t, errors.As(err, &upstreamErr))
	assert.Empty(t, upstreamErr.RequestID, "untrusted header containing URL/spaces must not become a safe detail ID")
}
