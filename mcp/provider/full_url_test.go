package provider

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func TestAllProvidersParseTrailingHashIntoUseFullURL(t *testing.T) {
	for _, name := range []string{
		mcp.ProviderOpenAI,
		mcp.ProviderDeepSeek,
		mcp.ProviderQwen,
		mcp.ProviderGemini,
		mcp.ProviderGrok,
		mcp.ProviderKimi,
		mcp.ProviderMiniMax,
		mcp.ProviderClaude,
	} {
		t.Run(name, func(t *testing.T) {
			client := mcp.NewAIClientByProvider(name, mcp.WithLogger(mcp.NewNoopLogger()))
			require.NotNil(t, client, "provider %s must be registered", name)
			client.SetAPIKey("test-key", "https://relay.test/v1/endpoint#", "test-model")

			base := client.(mcp.ClientEmbedder).BaseClient()
			assert.Equal(t, "https://relay.test/v1/endpoint", base.BaseURL)
			assert.True(t, base.UseFullURL, "a trailing # must mark the URL as complete")
			assert.Equal(t, "test-model", base.Model)
		})
	}
}

func TestOpenAIResponsesFullURLMarkerIsNotDoubled(t *testing.T) {
	var gotPath atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath.Store(r.URL.Path)
		_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant",
			"content":[{"type":"output_text","text":"ok"}]}]}`)
	}))
	defer srv.Close()

	client := NewOpenAIClientWithOptions(
		mcp.WithAPIProtocol(mcp.APIProtocolOpenAIResponses),
		mcp.WithHTTPClient(srv.Client()),
		mcp.WithLogger(mcp.NewNoopLogger()),
		mcp.WithMaxRetries(1),
		mcp.WithRetryWaitBase(time.Millisecond),
	)
	client.SetAPIKey("test-key", srv.URL+"/v1/responses#", "gpt-test")
	got, err := client.CallWithMessages("system", "user")
	require.NoError(t, err)
	assert.Equal(t, "ok", got)
	assert.Equal(t, "/v1/responses", gotPath.Load(), "a # URL must be used verbatim, without appending the protocol path again")
}

func TestClaudeFullURLMarkerIsNotDoubled(t *testing.T) {
	var gotPath atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath.Store(r.URL.Path)
		_, _ = io.WriteString(w, `{"id":"msg_1","content":[{"type":"text","text":"ok"}],
			"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer srv.Close()

	client := NewClaudeClientWithOptions(
		mcp.WithAPIProtocol(mcp.APIProtocolAnthropicMessages),
		mcp.WithHTTPClient(srv.Client()),
		mcp.WithLogger(mcp.NewNoopLogger()),
		mcp.WithMaxRetries(1),
		mcp.WithRetryWaitBase(time.Millisecond),
	)
	client.SetAPIKey("test-key", srv.URL+"/v1/messages#", "claude-test")
	got, err := client.CallWithMessages("system", "user")
	require.NoError(t, err)
	assert.Equal(t, "ok", got)
	assert.Equal(t, "/v1/messages", gotPath.Load(), "a # URL must be used verbatim, without appending the protocol path again")
}

func TestDefaultBaseURLStillAppendsTheProtocolPath(t *testing.T) {
	t.Run("openai responses", func(t *testing.T) {
		var gotPath atomic.Value
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath.Store(r.URL.Path)
			_, _ = io.WriteString(w, `{"id":"resp_2","status":"completed","output":[{"type":"message","role":"assistant",
				"content":[{"type":"output_text","text":"ok"}]}]}`)
		}))
		defer srv.Close()

		client := NewOpenAIClientWithOptions(
			mcp.WithAPIProtocol(mcp.APIProtocolOpenAIResponses),
			mcp.WithHTTPClient(srv.Client()),
			mcp.WithLogger(mcp.NewNoopLogger()),
			mcp.WithMaxRetries(1),
			mcp.WithRetryWaitBase(time.Millisecond),
		)
		client.SetAPIKey("test-key", srv.URL+"/v1", "gpt-test")
		_, err := client.CallWithMessages("system", "user")
		require.NoError(t, err)
		assert.Equal(t, "/v1/responses", gotPath.Load())
	})

	t.Run("claude messages", func(t *testing.T) {
		var gotPath atomic.Value
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath.Store(r.URL.Path)
			_, _ = io.WriteString(w, `{"id":"msg_2","content":[{"type":"text","text":"ok"}],
				"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
		}))
		defer srv.Close()

		client := NewClaudeClientWithOptions(
			mcp.WithAPIProtocol(mcp.APIProtocolAnthropicMessages),
			mcp.WithHTTPClient(srv.Client()),
			mcp.WithLogger(mcp.NewNoopLogger()),
			mcp.WithMaxRetries(1),
			mcp.WithRetryWaitBase(time.Millisecond),
		)
		client.SetAPIKey("test-key", srv.URL+"/v1", "claude-test")
		_, err := client.CallWithMessages("system", "user")
		require.NoError(t, err)
		assert.Equal(t, "/v1/messages", gotPath.Load())
	})
}
