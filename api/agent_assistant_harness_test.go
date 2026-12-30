package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/store"
	tgagent "nofx/telegram/agent"
	"nofx/trader"
)

func TestRoleAssistantInternalRoutingWebAndTelegram(t *testing.T) {
	srv, _, _, tokenA, _ := newAgentTaskTestEnv(t)
	ctx := context.Background()

	// Web NOFXi task routed through api/agent_routes.go internal handler.
	w, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-route-web", "list strategies", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	webTaskID := created["task_id"].(string)
	_, err := srv.store.AgentTask().MarkRunning(ctx, webTaskID)
	require.NoError(t, err)

	cfg := newAgentTaskHarnessConfig(srv.store)
	cfg.Identity = fixedIdentity(harness.Identity{Service: harness.ServiceHarness})
	internal := NewHarnessInternalHandler(cfg)

	rec := doHarnessJSON(t, internal, http.MethodPost, "/credentials/issue",
		harnessEnvelope(harness.MsgCredentialIssue, webTaskID, 1, harness.RoleAssistant,
			harness.CredentialRequest{TaskID: webTaskID, Attempt: 1}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var credEnv harness.Envelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &credEnv))
	var cred harness.Credential
	require.NoError(t, json.Unmarshal(credEnv.Payload, &cred))
	assert.Equal(t, "sk-test", cred.APIKey)

	rec = doHarnessJSON(t, internal, http.MethodPost, "/tools/execute",
		harnessEnvelope(harness.MsgToolExecute, webTaskID, 1, harness.RoleAssistant,
			harness.ToolRequest{
				TaskID: webTaskID, Attempt: 1, CallID: "c-web-1",
				Name: "get_strategies", Params: json.RawMessage(`{}`),
			}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Mismatched role must be rejected on credential issue too.
	rec = doHarnessJSON(t, internal, http.MethodPost, "/credentials/issue",
		harnessEnvelope(harness.MsgCredentialIssue, webTaskID, 1, harness.RoleTrader,
			harness.CredentialRequest{TaskID: webTaskID, Attempt: 1}))
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())

	// Telegram task routed through api/agent_routes.go to Telegram credential & tool handlers.
	require.NoError(t, srv.store.AIModel().Create("user-a", "model-tg", "DS TG", "deepseek", true, "sk-tg-key-1234", ""))
	tgModel, err := srv.store.AIModel().GetOwned("user-a", "model-tg")
	require.NoError(t, err)
	tgTaskID := "tg-route-task-1"
	_, _, err = srv.store.AgentTask().CreateTask(ctx, store.CreateAgentTaskRequest{
		ID: tgTaskID, UserID: "user-a", Channel: tgagent.ChannelTelegram, SessionGeneration: 0,
		RequestID: "req-tg-route", RequestDigest: "digest-tg-route", Role: store.AgentTaskRoleAssistant,
		ModelID: "model-tg", ModelRevision: trader.ModelRevisionOf(tgModel),
		InputJSON: `{"message":"hi","lang":"zh","channel":"telegram","chat_id":777}`,
		Deadline:  time.Now().Add(5 * time.Minute).UTC(),
	})
	require.NoError(t, err)
	_, err = srv.store.AgentTask().MarkRunning(ctx, tgTaskID)
	require.NoError(t, err)

	rec = doHarnessJSON(t, internal, http.MethodPost, "/credentials/issue",
		harnessEnvelope(harness.MsgCredentialIssue, tgTaskID, 1, harness.RoleAssistant,
			harness.CredentialRequest{TaskID: tgTaskID, Attempt: 1}))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var tgCredEnv harness.Envelope
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &tgCredEnv))
	var tgCred harness.Credential
	require.NoError(t, json.Unmarshal(tgCredEnv.Payload, &tgCred))
	assert.Equal(t, "deepseek", tgCred.Provider)
	assert.NotEmpty(t, tgCred.BaseURL)
	assert.NotEmpty(t, tgCred.Model)
	assert.Equal(t, "sk-tg-key-1234", tgCred.APIKey)

	// Unregistered Telegram agent returns 404 rather than cross-routing to Web NOFXi.
	rec = doHarnessJSON(t, internal, http.MethodPost, "/tools/execute",
		harnessEnvelope(harness.MsgToolExecute, tgTaskID, 1, harness.RoleAssistant,
			harness.ToolRequest{
				TaskID: tgTaskID, Attempt: 1, CallID: "c-tg-1",
				Name: "api_request", Params: json.RawMessage(`{"method":"GET","path":"/api/health","body":{}}`),
			}))
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
}
