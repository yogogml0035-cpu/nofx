package mcp

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// realChatClient is a real client with one attempt. A nil httpClient keeps
// the SSRF-protected default; a loopback test server needs its own client.
func realChatClient(baseURL, apiKey string, httpClient *http.Client) *Client {
	opts := []ClientOption{
		WithProvider(ProviderOpenAI), WithModel("gpt-test"), WithBaseURL(baseURL), WithAPIKey(apiKey),
		WithMaxRetries(1), WithRetryWaitBase(time.Millisecond), WithLogger(NewNoopLogger()),
		WithAPIProtocol(APIProtocolOpenAIChatCompletions),
	}
	if httpClient != nil {
		opts = append(opts, WithHTTPClient(httpClient))
	}
	return NewClient(opts...).(*Client)
}

// A failure before any byte reaches the transport carries ErrRequestNotSent
// with its message unchanged, so a caller can record not_sent instead of a
// receipt it cannot vouch for.
func TestPreSendFailuresAreMarkedNotSent(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")

	noKey := realChatClient("http://127.0.0.1:9", "", nil)
	_, err := noKey.CallWithMessages("sys", "hi")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "AI API key not set, please call SetAPIKey first", "the message is unchanged")
	assert.ErrorIs(t, err, ErrRequestNotSent)

	dial := realChatClient("http://127.0.0.1:9", "test-key", nil)
	_, err = dial.CallWithMessages("sys", "hi")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to send request")
	assert.ErrorIs(t, err, ErrRequestNotSent, "a dial that never connected never wrote the request")

	_, err = dial.CallWithRequestFull(&Request{Model: "gpt-test", Messages: []Message{NewUserMessage("hi")}})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrRequestNotSent)
}

// A request that was written and then cut off, or that timed out after the
// write, is not marked: its receipt stays unknown.
func TestWrittenRequestFailuresAreNotMarkedNotSent(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"partial`))
		w.(http.Flusher).Flush()
		if hijacker, ok := w.(http.Hijacker); ok {
			if conn, _, err := hijacker.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	}))
	t.Cleanup(srv.Close)

	client := realChatClient(srv.URL, "test-key", srv.Client())
	_, err := client.CallWithMessages("sys", "hi")
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrRequestNotSent, "the request reached the server before the cut")
	assert.Equal(t, int32(1), atomic.LoadInt32(&hits), "no retry after a written request fails")
	assert.Equal(t, 1, client.LastCallAttempts())
}
