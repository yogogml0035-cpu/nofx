package mcp

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/security"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// realChatClient is a real client with one attempt. A nil httpClient keeps
// the SSRF-protected default; a loopback test server needs its own client.
func realChatClient(baseURL, apiKey string, httpClient *http.Client) *Client {
	return realChatClientWithRetries(baseURL, apiKey, 1, httpClient)
}

func realChatClientWithRetries(baseURL, apiKey string, maxRetries int, httpClient *http.Client) *Client {
	opts := []ClientOption{
		WithProvider(ProviderOpenAI), WithModel("gpt-test"), WithBaseURL(baseURL), WithAPIKey(apiKey),
		WithMaxRetries(maxRetries), WithRetryWaitBase(time.Millisecond), WithLogger(NewNoopLogger()),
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

// security.SafeHTTPClient's CheckRedirect reuses the "SSRF protection:" prefix
// after the initial POST has already reached the server, so only its
// dial-stage errors may mark a failure as not sent.
func TestSSRFRedirectAfterPostWrittenIsNotMarkedNotSent(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		http.Redirect(w, r, "http://127.0.0.1:9/internal", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)

	hc := srv.Client()
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := security.ValidateURL(req.URL.String()); err != nil {
			return fmt.Errorf("SSRF protection: redirect blocked - %w", err)
		}
		return nil
	}

	client := realChatClient(srv.URL, "test-key", hc)
	_, err := client.CallWithMessages("sys", "hi")
	require.Error(t, err)
	assert.Equal(t, int32(1), atomic.LoadInt32(&hits), "server received the POST before returning 307")
	assert.NotErrorIs(t, err, ErrRequestNotSent, "redirect blocked after POST must keep receipt unknown")

	assert.True(t, isDialFailure(&url.Error{Op: "Post", URL: "http://x", Err: errors.New("SSRF protection: failed to resolve host x: no such host")}))
	assert.True(t, isDialFailure(&url.Error{Op: "Post", URL: "http://x", Err: errors.New("SSRF protection: blocked connection to private IP 127.0.0.1")}))
	assert.False(t, isDialFailure(&url.Error{Op: "Post", URL: "http://x", Err: errors.New("SSRF protection: redirect blocked - blocked hostname: 127.0.0.1")}))
}

func TestIsDialFailureNilURLErrorErr(t *testing.T) {
	assert.NotPanics(t, func() {
		assert.False(t, isDialFailure(&url.Error{Op: "Post", URL: "http://example.com", Err: nil}))
	})
}

func TestMixedRetryWrittenThenNotSentIsNotMarkedNotSent(t *testing.T) {
	t.Setenv("AI_MAX_TOKENS", "")
	newCutoff := func(t *testing.T) (*httptest.Server, *int32) {
		t.Helper()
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
		return srv, &hits
	}
	callers := []struct {
		name string
		call func(c *Client) error
	}{
		{name: "CallWithMessages", call: func(c *Client) error { _, err := c.CallWithMessages("sys", "hi"); return err }},
		{name: "CallWithRequest", call: func(c *Client) error {
			_, err := c.CallWithRequest(&Request{Model: "gpt-test", Messages: []Message{NewUserMessage("hi")}})
			return err
		}},
		{name: "CallWithRequestFull", call: func(c *Client) error {
			_, err := c.CallWithRequestFull(&Request{Model: "gpt-test", Messages: []Message{NewUserMessage("hi")}})
			return err
		}},
	}
	dialRefused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: connection refused")}
	ssrfPrivateIP := errors.New("SSRF protection: blocked connection to private IP 127.0.0.1")

	for _, caller := range callers {
		t.Run(caller.name+"/eof_then_dial_refused", func(t *testing.T) {
			srv, hits := newCutoff(t)
			var roundTrips int32
			baseRT := srv.Client().Transport
			hc := &http.Client{
				Timeout: 5 * time.Second,
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if atomic.AddInt32(&roundTrips, 1) == 1 {
						return baseRT.RoundTrip(req)
					}
					return nil, dialRefused
				}),
			}
			client := realChatClientWithRetries(srv.URL, "test-key", 2, hc)
			err := caller.call(client)
			require.Error(t, err)
			assert.Equal(t, int32(1), atomic.LoadInt32(hits))
			assert.Equal(t, 2, client.LastCallAttempts())
			assert.NotErrorIs(t, err, ErrRequestNotSent)
		})

		t.Run(caller.name+"/eof_then_non_retryable_ssrf_private_ip", func(t *testing.T) {
			srv, hits := newCutoff(t)
			var roundTrips int32
			baseRT := srv.Client().Transport
			hc := &http.Client{
				Timeout: 5 * time.Second,
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if atomic.AddInt32(&roundTrips, 1) == 1 {
						return baseRT.RoundTrip(req)
					}
					return nil, ssrfPrivateIP
				}),
			}
			client := realChatClientWithRetries(srv.URL, "test-key", 2, hc)
			err := caller.call(client)
			require.Error(t, err)
			assert.Equal(t, int32(1), atomic.LoadInt32(hits))
			assert.Equal(t, 2, client.LastCallAttempts())
			assert.NotErrorIs(t, err, ErrRequestNotSent)
		})

		t.Run(caller.name+"/all_attempts_dial_refused", func(t *testing.T) {
			var roundTrips int32
			hc := &http.Client{
				Timeout: 5 * time.Second,
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					atomic.AddInt32(&roundTrips, 1)
					return nil, dialRefused
				}),
			}
			client := realChatClientWithRetries("http://127.0.0.1:9", "test-key", 2, hc)
			err := caller.call(client)
			require.Error(t, err)
			assert.Equal(t, int32(2), atomic.LoadInt32(&roundTrips))
			assert.Equal(t, 2, client.LastCallAttempts())
			assert.ErrorIs(t, err, ErrRequestNotSent)
		})
	}
}
