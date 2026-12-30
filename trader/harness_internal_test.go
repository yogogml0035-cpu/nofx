package trader

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/mcp"
	"nofx/store"
)

func TestIssueHarnessCredentialResolvesBuiltInDefaultsAndReasoningEffort(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "b5.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	cases := []struct {
		name     string
		id       string
		provider string
		protocol mcp.APIProtocol
		effort   string
		wantURL  string
	}{
		{
			name:     "deepseek default url and model with high effort",
			id:       "m-ds",
			provider: "deepseek",
			protocol: mcp.APIProtocolOpenAIChatCompletions,
			effort:   "high",
			wantURL:  mcp.DefaultDeepSeekBaseURL,
		},
		{
			name:     "openai default url and model with high effort",
			id:       "m-oai",
			provider: "openai",
			protocol: mcp.APIProtocolOpenAIResponses,
			effort:   "high",
			wantURL:  "https://api.openai.com/v1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, st.AIModel().Create("user-b5", tc.id, tc.name, tc.provider, true, "sk-test-key-123456", ""))
			require.NoError(t, st.AIModel().UpdateWithNameAndCapability(
				"user-b5", tc.id, tc.name, true, "sk-test-key-123456", "", "", tc.effort, store.ModelCapabilityUpdate{},
			))
			model, err := st.AIModel().GetOwned("user-b5", tc.id)
			require.NoError(t, err)
			require.Empty(t, model.CustomAPIURL)
			require.Empty(t, model.CustomModelName)
			require.Equal(t, tc.effort, model.ReasoningEffort)

			at := &AutoTrader{
				id:     "tr-" + tc.id,
				userID: "user-b5",
				store:  st,
				config: AutoTraderConfig{AIModelID: tc.id},
			}
			taskID := "task-" + tc.id
			registerHarnessBinding(taskID, &harnessTaskBinding{
				trader:        at,
				cycle:         1,
				deadline:      time.Now().Add(5 * time.Minute),
				modelRevision: ModelRevisionOf(model),
			})
			t.Cleanup(func() { removeHarnessBinding(taskID) })

			cred, err := IssueHarnessCredential(context.Background(), harness.CredentialRequest{TaskID: taskID, Attempt: 1})
			require.NoError(t, err)
			require.NoError(t, harness.ValidateCredential(cred))
			assert.Equal(t, tc.provider, cred.Provider)
			assert.Equal(t, tc.wantURL, cred.BaseURL)
			assert.NotEmpty(t, cred.Model)
			assert.Equal(t, tc.protocol, cred.Protocol)
			assert.Equal(t, tc.effort, cred.ReasoningEffort)
		})
	}
}
