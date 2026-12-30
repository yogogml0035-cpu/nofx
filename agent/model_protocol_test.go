package agent

import (
	"encoding/json"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"nofx/mcp"
	"nofx/store"
)

func newModelProtocolAgent(t *testing.T) (*Agent, *store.Store) {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "model-protocol.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return New(nil, st, DefaultConfig(), slog.Default()), st
}

type toolModelConfig struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Enabled     bool   `json:"enabled"`
	APIProtocol string `json:"api_protocol"`
	Usable      bool   `json:"usable"`
}

func modelConfigsFromTool(t *testing.T, raw string) []toolModelConfig {
	t.Helper()
	var payload struct {
		ModelConfigs []toolModelConfig `json:"model_configs"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &payload))
	return payload.ModelConfigs
}

func TestToolGetModelConfigsExposesAPIProtocolAndSameSourceUsable(t *testing.T) {
	a, st := newModelProtocolAgent(t)
	t.Setenv("OPENAI_API_KEY", "sk-env-key")
	require.NoError(t, st.AIModel().Create("default", "default_openai", "OpenAI", "openai", true, "", ""))
	require.NoError(t, st.AIModel().Create("default", "default_claude", "Claude", "claude", false, "sk-ant-test", ""))

	configs := modelConfigsFromTool(t, a.toolGetModelConfigs("default"))
	byID := make(map[string]toolModelConfig, len(configs))
	for _, config := range configs {
		byID[config.ID] = config
	}
	require.Equal(t, "openai_responses", byID["default_openai"].APIProtocol)
	require.True(t, byID["default_openai"].Usable, "the provider env key must satisfy the same credential rule")
	require.Equal(t, "anthropic_messages", byID["default_claude"].APIProtocol)
	require.False(t, byID["default_claude"].Usable, "a disabled row is unusable")
}

func TestToolManageModelConfigEnableAgreesWithUsableUnderProviderEnvKey(t *testing.T) {
	a, st := newModelProtocolAgent(t)
	t.Setenv("OPENAI_API_KEY", "sk-env-key")
	// The custom URL keeps the disabled row visible; the credential comes only
	// from the provider environment variable.
	require.NoError(t, st.AIModel().Create("default", "default_openai", "OpenAI", "openai", false, "", "https://relay.example/v1"))

	configs := modelConfigsFromTool(t, a.toolGetModelConfigs("default"))
	require.False(t, configs[0].Usable, "a disabled row is unusable")

	resp := a.toolManageModelConfig("default", `{"action":"update","model_id":"default_openai","enabled":true}`)
	require.NotContains(t, resp, `"error"`)

	configs = modelConfigsFromTool(t, a.toolGetModelConfigs("default"))
	require.True(t, configs[0].Usable, "list, enable and tool must agree on the provider env key")
	stored, err := st.AIModel().GetOwned("default", "default_openai")
	require.NoError(t, err)
	require.True(t, stored.Usable())
}

func TestToolManageModelConfigRejectsInvalidAPIProtocolWithoutWriting(t *testing.T) {
	a, st := newModelProtocolAgent(t)
	require.NoError(t, st.AIModel().Create("default", "default_claude", "Claude", "claude", true, "sk-ant-test", ""))

	resp := a.toolManageModelConfig("default", `{"action":"update","model_id":"default_claude","api_protocol":"openai_chat_completions"}`)
	require.Contains(t, resp, `"error"`)
	require.Contains(t, resp, "api_protocol")
	stored, err := st.AIModel().GetOwned("default", "default_claude")
	require.NoError(t, err)
	require.Equal(t, "anthropic_messages", stored.APIProtocol, "a rejected update must keep the stored protocol")

	resp = a.toolManageModelConfig("default", `{"action":"create","provider":"deepseek","name":"DeepSeek","api_key":"sk-test","api_protocol":"anthropic_messages"}`)
	require.Contains(t, resp, `"error"`)
	models, err := st.AIModel().List("default")
	require.NoError(t, err)
	require.Len(t, models, 1, "a rejected create must not leave a row behind")
}

func TestToolManageModelConfigCreatesAndUpdatesAPIProtocol(t *testing.T) {
	a, st := newModelProtocolAgent(t)

	resp := a.toolManageModelConfig("default", `{"action":"create","provider":"deepseek","name":"DeepSeek","api_key":"sk-test","api_protocol":"openai_responses"}`)
	require.NotContains(t, resp, `"error"`)
	stored, err := st.AIModel().GetOwned("default", "default_deepseek")
	require.NoError(t, err)
	require.Equal(t, "openai_responses", stored.APIProtocol)

	resp = a.toolManageModelConfig("default", `{"action":"update","model_id":"default_deepseek","api_protocol":"openai_chat_completions"}`)
	require.NotContains(t, resp, `"error"`)
	stored, err = st.AIModel().GetOwned("default", "default_deepseek")
	require.NoError(t, err)
	require.Equal(t, "openai_chat_completions", stored.APIProtocol)

	// Omitting the protocol on a later update keeps the stored value.
	resp = a.toolManageModelConfig("default", `{"action":"update","model_id":"default_deepseek","name":"Renamed"}`)
	require.NotContains(t, resp, `"error"`)
	stored, err = st.AIModel().GetOwned("default", "default_deepseek")
	require.NoError(t, err)
	require.Equal(t, "openai_chat_completions", stored.APIProtocol)
	require.Equal(t, "Renamed", stored.Name)
}

func TestToolManageModelConfigUsesOwnerScopedLookup(t *testing.T) {
	a, st := newModelProtocolAgent(t)
	require.NoError(t, st.AIModel().Create("default", "default_openai", "OpenAI", "openai", true, "sk-owner-key", ""))

	resp := a.toolManageModelConfig("user-2", `{"action":"update","model_id":"default_openai","name":"Stolen"}`)
	require.Contains(t, resp, `"error"`)
	require.Contains(t, resp, "failed to load model config", "the owner-scoped lookup must refuse before any write")
	_, err := st.AIModel().GetOwned("user-2", "default_openai")
	require.Error(t, err, "another user's model id must not be materialized for the caller")

	resp = a.toolManageModelConfig("user-2", `{"action":"delete","model_id":"default_openai"}`)
	require.Contains(t, resp, `"error"`)
	require.Contains(t, resp, "failed to load model config")
	stored, err := st.AIModel().GetOwned("default", "default_openai")
	require.NoError(t, err)
	require.Equal(t, "OpenAI", stored.Name)
}

func TestManageModelConfigSchemaExposesAPIProtocol(t *testing.T) {
	found := false
	for _, tool := range buildAgentTools() {
		if tool.Function.Name != "manage_model_config" {
			continue
		}
		found = true
		props, ok := tool.Function.Parameters["properties"].(map[string]any)
		require.True(t, ok)
		field, ok := props["api_protocol"].(map[string]any)
		require.True(t, ok, "manage_model_config must expose api_protocol")
		enum, ok := field["enum"].([]string)
		require.True(t, ok)
		require.Equal(t, []string{
			string(mcp.APIProtocolOpenAIResponses),
			string(mcp.APIProtocolOpenAIChatCompletions),
			string(mcp.APIProtocolAnthropicMessages),
		}, enum)
	}
	require.True(t, found, "manage_model_config tool not found")
}

func TestValidateTraderDraftRejectsAnotherUsersModel(t *testing.T) {
	a, st := newModelProtocolAgent(t)
	require.NoError(t, st.AIModel().Create("default", "default_openai", "OpenAI", "openai", true, "sk-owner-key", ""))

	err := (traderBindingValidator{
		store:       a.store,
		storeUserID: "user-2",
		aiModelID:   "default_openai",
		exchangeID:  "exchange-1",
	}).Validate()
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid ai_model_id")
}
