package agent

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func TestAIServiceFailureTypedUpstreamErrorsUseSafeBusinessLanguage(t *testing.T) {
	cases := []struct {
		name          string
		body          string
		wantZh        string
		wantEn        string
		forbidZhExtra string
	}{
		{
			name:   "structured reasoning effort rejection",
			body:   `{"error":{"type":"invalid_request_error","code":"unsupported_value","param":"reasoning_effort","message":"max rejected SECRET_BODY_TEXT http://10.99.7.7/v1"}}`,
			wantZh: "思考强度",
			wantEn: "thinking effort",
		},
		{
			name:          "max_tokens 400 must not blame thinking effort",
			body:          `{"error":{"type":"invalid_request_error","param":"max_tokens","message":"max_tokens invalid SECRET_BODY_TEXT http://10.99.7.8/v1"}}`,
			wantZh:        "拒绝了本次请求",
			wantEn:        "rejected this request",
			forbidZhExtra: "思考强度",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			client := mcp.NewClient(
				mcp.WithProvider(mcp.ProviderOpenAI),
				mcp.WithModel("gpt-test"),
				mcp.WithBaseURL(srv.URL),
				mcp.WithAPIKey("test-key"),
				mcp.WithAPIProtocol(mcp.APIProtocolOpenAIChatCompletions),
				mcp.WithReasoningEffort(mcp.ReasoningEffortMax),
				mcp.WithHTTPClient(srv.Client()),
				mcp.WithLogger(mcp.NewNoopLogger()),
			)
			_, err := client.CallWithRequestFull(&mcp.Request{Messages: []mcp.Message{mcp.NewUserMessage("hi")}})
			require.Error(t, err)

			zh := aiServiceFailureMessage("zh", err)
			en := aiServiceFailureMessage("en", err)
			assert.Contains(t, zh, tc.wantZh)
			assert.Contains(t, en, tc.wantEn)
			if tc.forbidZhExtra != "" {
				assert.NotContains(t, zh, tc.forbidZhExtra)
			}
			for _, text := range []string{zh, en} {
				for _, forbidden := range []string{
					"SECRET_BODY_TEXT", "http://", "10.99.7.", "custom_api_url", "AI_MAX_TOKENS",
					"max_tokens", "finish_reason", "MODEL_REQUEST_REJECTED", "REASONING_EFFORT_UNSUPPORTED",
				} {
					assert.NotContains(t, text, forbidden, "user-facing failure message must not echo internal field names, codes, or raw text")
				}
			}
		})
	}
}
