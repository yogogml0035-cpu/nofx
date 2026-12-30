package main

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func newTestFake(t *testing.T) *fake {
	f := newFake([]string{"test-gate-key"}, 4242)
	t.Cleanup(f.gate.Close)
	return f
}

func do(f *fake, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	f.ServeHTTP(rec, req)
	return rec
}

func counts(t *testing.T, f *fake) struct {
	Total   int            `json:"total"`
	ByKind  map[string]int `json:"by_kind"`
	Accepts []Accept       `json:"accepts"`
} {
	t.Helper()
	rec := do(f, "GET", "/counts", "", nil)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var out struct {
		Total   int            `json:"total"`
		ByKind  map[string]int `json:"by_kind"`
		Accepts []Accept       `json:"accepts"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out
}

func TestModelProtocolsAndCounting(t *testing.T) {
	f := newTestFake(t)
	for _, tc := range []struct {
		path     string
		protocol string
		assert   func(t *testing.T, body string)
	}{
		{"/v1/chat/completions", "openai_chat_completions", func(t *testing.T, body string) {
			var out struct {
				Choices []struct {
					Message struct {
						Content string `json:"content"`
					} `json:"message"`
				} `json:"choices"`
			}
			require.NoError(t, json.Unmarshal([]byte(body), &out))
			require.Equal(t, "ok", out.Choices[0].Message.Content)
		}},
		{"/v1/responses", "openai_responses", func(t *testing.T, body string) {
			var out struct {
				Output []struct {
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"output"`
			}
			require.NoError(t, json.Unmarshal([]byte(body), &out))
			require.Equal(t, "ok", out.Output[0].Content[0].Text)
		}},
		{"/v1/messages", "anthropic_messages", func(t *testing.T, body string) {
			var out struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			}
			require.NoError(t, json.Unmarshal([]byte(body), &out))
			require.Equal(t, "ok", out.Content[0].Text)
		}},
	} {
		rec := do(f, "POST", tc.path, `{"model":"m1","messages":[{"role":"user","content":"hi"}]}`,
			map[string]string{"Authorization": "Bearer model-secret", "X-NOFX-Task-ID": "task-1", "X-NOFX-Step-No": "2"})
		require.Equal(t, 200, rec.Code, tc.path)
		tc.assert(t, rec.Body.String())
	}
	got := counts(t, f)
	require.Equal(t, 3, got.Total)
	require.Equal(t, 3, got.ByKind["model"])
	for i, protocol := range []string{"openai_chat_completions", "openai_responses", "anthropic_messages"} {
		require.Equal(t, protocol, got.Accepts[i].Protocol)
		require.Equal(t, "task-1", got.Accepts[i].TaskID)
		require.Equal(t, "2", got.Accepts[i].StepNo)
		require.False(t, got.Accepts[i].At.IsZero())
		require.NotEmpty(t, got.Accepts[i].KeyFP)
		require.NotContains(t, got.Accepts[i].KeyFP, "model-secret")
	}
}

func TestChatStream(t *testing.T) {
	f := newTestFake(t)
	rec := do(f, "POST", "/v1/chat/completions", `{"model":"m1","stream":true,"messages":[]}`, nil)
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), "data: ")
	require.Contains(t, rec.Body.String(), `"content":"ok"`)
	require.Contains(t, rec.Body.String(), "data: [DONE]")
}

func TestGateProxyRecordsSignedReads(t *testing.T) {
	f := newTestFake(t)
	rec := do(f, "GET", "/api/v4/futures/usdt/accounts", "", map[string]string{"KEY": "test-gate-key", "SIGN": "sig"})
	require.Equal(t, 200, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), `"user":4242`)
	got := counts(t, f)
	require.Equal(t, 1, got.Total)
	require.Equal(t, 1, got.ByKind["exchange"])
	require.Equal(t, "/api/v4/futures/usdt/accounts", got.Accepts[0].Path)
	require.NotEmpty(t, got.Accepts[0].KeyFP)
	require.NotContains(t, got.Accepts[0].KeyFP, "test-gate-key")
}

func TestGridCandlesticksAreAscendingAndCenteredForGridBounds(t *testing.T) {
	f := newTestFake(t)
	rec := do(f, "GET", "/api/v4/futures/usdt/candlesticks?contract=BTC_USDT&interval=5m&limit=3", "", nil)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &rows))
	require.Len(t, rows, 3)
	require.Less(t, rows[0]["t"].(float64), rows[1]["t"].(float64))
	require.Less(t, rows[1]["t"].(float64), rows[2]["t"].(float64))
	require.Equal(t, "/api/v4/futures/usdt/candlesticks", counts(t, f).Accepts[0].Path)
}

func TestInjectedStatusAndReset(t *testing.T) {
	f := newTestFake(t)
	rec := do(f, "POST", "/admin/status", `{"code":503,"times":1}`, nil)
	require.Equal(t, 204, rec.Code)
	rec = do(f, "POST", "/v1/chat/completions", `{"model":"m1","messages":[]}`, nil)
	require.Equal(t, 503, rec.Code)
	rec = do(f, "POST", "/v1/chat/completions", `{"model":"m1","messages":[]}`, nil)
	require.Equal(t, 200, rec.Code)
	rec = do(f, "POST", "/admin/reset", "", nil)
	require.Equal(t, 204, rec.Code)
	require.Equal(t, 0, counts(t, f).Total)
}

func TestEgressSink(t *testing.T) {
	f := newTestFake(t)
	req := httptest.NewRequest("CONNECT", "http://api.gateio.ws:443", nil)
	rec := httptest.NewRecorder()
	f.ServeHTTP(rec, req)
	require.Equal(t, 502, rec.Code)
	require.Equal(t, 1, counts(t, f).ByKind["egress_blocked"])
}

func TestRequestsExportBodies(t *testing.T) {
	f := newTestFake(t)
	do(f, "POST", "/v1/messages", `{"model":"m1","messages":[{"role":"user","content":"echo me"}]}`, nil)
	rec := do(f, "GET", "/requests?limit=1", "", nil)
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), "echo me")
}
