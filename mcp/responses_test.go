package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newResponsesTestClient(t *testing.T, baseURL string, opts ...ClientOption) *Client {
	t.Helper()
	t.Setenv("AI_MAX_TOKENS", "")
	all := append([]ClientOption{
		WithProvider(ProviderOpenAI),
		WithModel("gpt-test"),
		WithAPIKey("test-key"),
		WithBaseURL(baseURL),
		WithLogger(NewNoopLogger()),
		WithMaxRetries(1),
		WithRetryWaitBase(time.Millisecond),
		WithAPIProtocol(APIProtocolOpenAIResponses),
	}, opts...)
	return NewClient(all...).(*Client)
}

// responsesTextBody builds a minimal completed Responses envelope with one
// assistant message, the shape the wire tests use as a canned success.
func responsesTextBody(text, id string) string {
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
	})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func TestResponsesCallWithMessagesSendsStatelessWire(t *testing.T) {
	var gotPath atomic.Value
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath.Store(r.URL.Path)
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &gotBody))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, responsesTextBody("hello from responses", "resp_1"))
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1", WithHTTPClient(srv.Client()))
	got, err := client.CallWithMessages("system prompt", "user prompt")
	require.NoError(t, err)
	assert.Equal(t, "hello from responses", got)

	assert.Equal(t, "/v1/responses", gotPath.Load())
	assert.Equal(t, false, gotBody["store"])
	assert.Equal(t, "system prompt", gotBody["instructions"])
	input, ok := gotBody["input"].([]any)
	require.True(t, ok, "input must be an array: %#v", gotBody["input"])
	require.Len(t, input, 1)
	assert.Equal(t, map[string]any{
		"role": "user",
		"content": []any{map[string]any{
			"type": "input_text",
			"text": "user prompt",
		}},
	}, input[0])
	assert.Equal(t, float64(8000), gotBody["max_output_tokens"])
	assert.NotContains(t, gotBody, "messages")
	assert.NotContains(t, gotBody, "temperature")
}

func TestResponsesCallWithRequestMergesInstructionsAndPassesReasoning(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &gotBody))
		_, _ = io.WriteString(w, responsesTextBody("ok", "resp_2"))
	}))
	defer srv.Close()

	client := newResponsesTestClient(t, srv.URL+"/v1",
		WithHTTPClient(srv.Client()),
		WithReasoningEffort(ReasoningEffortMax),
	)
	maxTokens := 1234
	_, err := client.CallWithRequest(&Request{
		Model:     "gpt-test",
		MaxTokens: &maxTokens,
		Messages: []Message{
			NewSystemMessage("first system"),
			NewSystemMessage("second system"),
			NewUserMessage("hello"),
		},
	})
	require.NoError(t, err)

	assert.Equal(t, "first system\n\nsecond system", gotBody["instructions"])
	assert.Equal(t, map[string]any{"effort": "max"}, gotBody["reasoning"])
	assert.Equal(t, float64(1234), gotBody["max_output_tokens"])
	assert.Equal(t, false, gotBody["store"])
	assert.NotContains(t, gotBody, "messages")
	assert.NotContains(t, gotBody, "reasoning_effort")
}

func TestResponsesFailsClosedWithoutAProtocol(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, responsesTextBody("should not be reached", "resp_x"))
	}))
	defer srv.Close()

	cases := []struct {
		name     string
		protocol APIProtocol
		want     string
	}{
		{"empty protocol", "", "api_protocol is empty"},
		{"unknown protocol", "openai_legacy", "unknown api_protocol"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls.Store(0)
			client := newResponsesTestClient(t, srv.URL+"/v1",
				WithHTTPClient(srv.Client()),
				WithAPIProtocol(tc.protocol),
			)
			_, err := client.CallWithMessages("system", "user")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Zero(t, calls.Load(), "no request may be sent without a declared protocol")
		})
	}
}
