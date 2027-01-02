package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/store"
	"nofx/trader/gate/gatefake"
)

func writeLegacyAgentOwnerFixture(t *testing.T, volDir, accountKey, ownerDeployment string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(volDir, "owners"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(volDir, "deployments"), 0o755))
	marker := `{"schema":1,"volume_id":"vol-legacy","created_at":"2026-12-30T00:00:00Z"}`
	require.NoError(t, os.WriteFile(filepath.Join(volDir, ".nofx-execution-volume"), []byte(marker), 0o644))
	dep := `{"deployment_id":"` + ownerDeployment + `","volume_id":"vol-legacy","registered_at":"2026-12-30T00:00:00Z"}`
	require.NoError(t, os.WriteFile(filepath.Join(volDir, "deployments", ownerDeployment+".json"), []byte(dep), 0o644))
	owner := `{"account_key":"` + accountKey + `","deployment_id":"` + ownerDeployment + `","state":"assigned","granted_at":"2026-12-30T10:51:32Z"}`
	require.NoError(t, os.WriteFile(filepath.Join(volDir, "owners", accountKey+".json"), []byte(owner), 0o644))
}

func TestCrossEnvironmentOwnershipIgnored(t *testing.T) {
	setup := func(t *testing.T) (*proposalTestEnv, *TaskService, string, string) {
		t.Helper()
		env := newProposalTestEnv(t)
		fake := gatefake.New()
		t.Cleanup(fake.Close)
		fake.SetAccount("key-ignore-env-1", 880088)
		t.Setenv("GATE_API_BASE_PATH", fake.URL)

		u, err := url.Parse(fake.URL)
		require.NoError(t, err)
		accountKey := store.DeriveAccountKey("gate", u.Host, "880088")
		require.NotEmpty(t, accountKey)

		require.NoError(t, env.store.GormDB().Create(&store.Exchange{
			ID: "ex-ignore-env", UserID: "user-a", Name: "Gate Ignore", Type: "cex",
			ExchangeType: "gate", Enabled: true, APIKey: "key-ignore-env-1",
			SecretKey: "0123456789abcdef0123456789abcdef", AccountKey: accountKey,
		}).Error)
		require.NoError(t, env.store.Trader().Create(&store.Trader{
			ID: "trader-ignore-env", UserID: "user-a", Name: "短线交易员",
			AIModelID: "model-user-a", ExchangeID: "ex-ignore-env", StrategyID: "strat-a1",
			InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
		}))

		volDir := filepath.Join(t.TempDir(), "exec")
		writeLegacyAgentOwnerFixture(t, volDir, accountKey, "nofx-main")
		t.Setenv("NOFX_EXECUTION_VOLUME", volDir)
		t.Setenv("NOFX_DEPLOYMENT_ID", "nofx-dev-offline")

		taskSvc := NewTaskService(env.agent, slog.Default())
		taskSvc.runner.Stop()
		res, err := taskSvc.Create(context.Background(), "user-a", CreateTaskRequest{
			RequestID: fmt.Sprintf("req-ignore-%d", time.Now().UnixNano()), Message: "帮我启动短线", Lang: "zh",
			ModelID: "model-user-a", SessionVersion: 0,
		})
		require.NoError(t, err)
		require.True(t, res.Created)
		_, err = taskSvc.Tasks().MarkRunning(context.Background(), res.Task.ID)
		require.NoError(t, err)
		return env, taskSvc, res.Task.ID, accountKey
	}

	t.Run("NOFXi manage_trader start ignores legacy cross-env owner and creates confirmation card", func(t *testing.T) {
		env, _, taskID, _ := setup(t)
		toolRes, err := env.agent.ExecuteHarnessAssistantTool(context.Background(), harness.ToolRequest{
			TaskID: taskID, Attempt: 1, CallID: "call-ignore-1", Name: "manage_trader",
			Params: json.RawMessage(`{"action":"start","trader_id":"trader-ignore-env"}`),
		})
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(toolRes.Payload, &m), "payload: %s", string(toolRes.Payload))
		assert.Equal(t, "pending_confirmation", m["status"], "payload: %s", string(toolRes.Payload))
		assert.NotEqual(t, "ACCOUNT_HANDOFF_REQUIRED", m["code"], "payload: %s", string(toolRes.Payload))

		var count int64
		require.NoError(t, env.store.GormDB().Model(&store.ActionProposal{}).
			Where("object_id = ?", "trader-ignore-env").Count(&count).Error)
		assert.Equal(t, int64(1), count)
	})

	t.Run("manual trade authority check ignores legacy cross-env owner", func(t *testing.T) {
		env, _, _, accountKey := setup(t)
		assert.NoError(t, env.agent.checkManualAccountAuthority("user-a", accountKey, "open_long"))
	})
}
