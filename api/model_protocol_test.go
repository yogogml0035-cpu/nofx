package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"nofx/mcp"
)

func TestGetModelConfigsReturnsAPIProtocolAndSameSourceUsable(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "a_deepseek", "A", "deepseek", true, "sk-test", ""))
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "b_openai", "B", "openai", false, "sk-test", ""))
	t.Setenv("OPENAI_API_KEY", "sk-env-key")
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "c_openai_env", "C", "openai", true, "", ""))

	w := callHandler(t, s.handleGetModelConfigs, http.MethodGet, "/api/models", "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var models []SafeModelConfig
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &models))
	byID := make(map[string]SafeModelConfig, len(models))
	for _, model := range models {
		byID[model.ID] = model
	}
	require.Equal(t, "openai_chat_completions", byID["a_deepseek"].APIProtocol)
	require.True(t, byID["a_deepseek"].Usable)
	require.Equal(t, "openai_responses", byID["b_openai"].APIProtocol)
	require.False(t, byID["b_openai"].Usable, "disabled row is unusable")
	require.Equal(t, "openai_responses", byID["c_openai_env"].APIProtocol)
	require.True(t, byID["c_openai_env"].Usable, "provider env var must satisfy the same credential rule as Usable()")
}

func TestGetModelConfigsDefaultProvidersCarryDefaultProtocol(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	w := callHandler(t, s.handleGetModelConfigs, http.MethodGet, "/api/models", "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var models []SafeModelConfig
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &models))
	require.NotEmpty(t, models)
	for _, model := range models {
		require.Equal(t, string(mcp.DefaultAPIProtocol(model.Provider)), model.APIProtocol, model.Provider)
		require.False(t, model.Usable, "an unconfigured default entry must fail closed")
	}
}

func TestGetSupportedModelsReturnsDefaultAPIProtocol(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	w := callHandler(t, s.handleGetSupportedModels, http.MethodGet, "/api/supported-models", "", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var models []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &models))
	require.NotEmpty(t, models)
	for _, model := range models {
		provider, _ := model["provider"].(string)
		require.Equal(t, string(mcp.DefaultAPIProtocol(provider)), model["default_api_protocol"], provider)
	}
}

func TestUpdateModelConfigsRejectsInvalidAPIProtocolBeforeAnyWrite(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "a_deepseek", "A", "deepseek", true, "sk-test", ""))
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "b_claude", "B", "claude", true, "sk-test", ""))

	// The first entry is valid and would change the stored protocol; the second
	// is a Claude cross-protocol request. The whole batch must be rejected and
	// the first entry must not be written.
	body := `{"models":{` +
		`"a_deepseek":{"api_protocol":"openai_responses"},` +
		`"b_claude":{"api_protocol":"openai_chat_completions"}` +
		`}}`
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models", body, nil)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "INVALID_API_PROTOCOL")

	first, err := s.store.AIModel().Get(apiTestUser, "a_deepseek")
	require.NoError(t, err)
	require.Equal(t, "openai_chat_completions", first.APIProtocol, "a rejected batch must not write the valid entry")
	second, err := s.store.AIModel().Get(apiTestUser, "b_claude")
	require.NoError(t, err)
	require.Equal(t, "anthropic_messages", second.APIProtocol)
}

func TestUpdateModelConfigsRejectsNonClaudeAnthropicProtocol(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "a_deepseek", "A", "deepseek", true, "sk-test", ""))

	body := `{"models":{"a_deepseek":{"api_protocol":"anthropic_messages"}}}`
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models", body, nil)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "INVALID_API_PROTOCOL")

	stored, err := s.store.AIModel().Get(apiTestUser, "a_deepseek")
	require.NoError(t, err)
	require.Equal(t, "openai_chat_completions", stored.APIProtocol)
}

func TestUpdateModelConfigsKeepsStoredProtocolWhenOmitted(t *testing.T) {
	s := newModelCapabilityTestServer(t)
	require.NoError(t, s.store.AIModel().Create(apiTestUser, "a_deepseek", "A", "deepseek", true, "sk-test", ""))

	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		`{"models":{"a_deepseek":{"api_protocol":"openai_responses"}}}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w = callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		`{"models":{"a_deepseek":{"enabled":true,"reasoning_effort":"high"}}}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	stored, err := s.store.AIModel().Get(apiTestUser, "a_deepseek")
	require.NoError(t, err)
	require.Equal(t, "openai_responses", stored.APIProtocol, "omitting api_protocol must keep the stored value")
	require.Equal(t, "high", stored.ReasoningEffort)
}

func TestUpdateModelConfigsCreatesRowWithExplicitOrDefaultProtocol(t *testing.T) {
	s := newModelCapabilityTestServer(t)

	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		`{"models":{"default_qwen":{"enabled":true,"api_key":"sk-test-qwen-123456","custom_model_name":"qwen3-max"}}}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	created, err := s.store.AIModel().Get(apiTestUser, "default_qwen")
	require.NoError(t, err)
	require.Equal(t, "openai_chat_completions", created.APIProtocol, "a new row takes the provider default")

	// A Claude row addressed by a prefixed id must be validated against the
	// provider the store derives from that id, not against the raw key.
	w = callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		`{"models":{"default_claude":{"enabled":true,"api_key":"sk-test-claude-123456","api_protocol":"openai_chat_completions"}}}`, nil)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "INVALID_API_PROTOCOL")
	_, err = s.store.AIModel().Get(apiTestUser, "default_claude")
	require.Error(t, err, "a rejected create must not leave a row behind")

	w = callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		`{"models":{"default_claude":{"enabled":true,"api_key":"sk-test-claude-123456","api_protocol":"anthropic_messages"}}}`, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	created, err = s.store.AIModel().Get(apiTestUser, "default_claude")
	require.NoError(t, err)
	require.Equal(t, "claude", created.Provider)
	require.Equal(t, "anthropic_messages", created.APIProtocol)
}
