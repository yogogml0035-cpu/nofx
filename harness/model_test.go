package harness

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func modelCredential(url string) Credential {
	return Credential{
		Provider: mcp.ProviderDeepSeek,
		Model:    "deepseek-chat",
		BaseURL:  url,
		APIKey:   "test-key",
		Protocol: mcp.APIProtocolOpenAIChatCompletions,
	}
}

func TestMCPModelCallerDoesNotRetryInTransport(t *testing.T) {
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream exploded"}}`))
	}))
	defer srv.Close()

	caller, err := NewMCPModelCaller(modelCredential(srv.URL),
		mcp.WithHTTPClient(srv.Client()), mcp.WithRetryWaitBase(time.Millisecond))
	require.NoError(t, err)
	assert.Equal(t, 1, caller.Client.Cfg.MaxRetries, "the task client must pin transport attempts to one")

	_, err = caller.CallWithRequestFull(&mcp.Request{
		Model:    "deepseek-chat",
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	})
	require.Error(t, err)
	assert.Equal(t, int32(1), atomic.LoadInt32(&requests), "transport must not silently retry a paid call")
}

func TestMCPModelCallerKeepsCumulativeStreamCallbacks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n" +
				"data: {\"choices\":[{\"delta\":{\"content\":\" world\"}}]}\n\n" +
				"data: [DONE]\n\n"))
	}))
	defer srv.Close()

	caller, err := NewMCPModelCaller(modelCredential(srv.URL), mcp.WithHTTPClient(srv.Client()))
	require.NoError(t, err)
	var chunks []string
	resp, err := caller.CallWithRequestStreamFull(context.Background(), &mcp.Request{
		Model:    "deepseek-chat",
		Messages: []mcp.Message{mcp.NewUserMessage("hi")},
	}, func(accumulated string) {
		chunks = append(chunks, accumulated)
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"Hello", "Hello world"}, chunks,
		"the cumulative callback contract must be preserved for existing callers")
	assert.Equal(t, "Hello world", resp.Content)
	assert.True(t, strings.HasSuffix(resp.Content, "world"))
}
