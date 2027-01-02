package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/agent"
	"nofx/auth"
)

const (
	codeModelNotConfigured = "MODEL_NOT_CONFIGURED"
	codeModelUnavailable   = "MODEL_UNAVAILABLE"
)

func newAgentGateAPITestEnv(t *testing.T) (*Server, *agent.Agent, string, string) {
	t.Helper()
	t.Setenv("NOFX_HARNESS_URL", "")
	srv, tokenA, tokenB := newWorkspaceAPITestEnv(t)
	ag := agent.New(srv.traderManager, srv.store, agent.DefaultConfig(), slog.Default())
	srv.RegisterAgentHandler(agent.NewWebHandler(ag, slog.Default()))
	return srv, ag, tokenA, tokenB
}

// createGateModel writes a model row through the store API, so it carries the
// provider's default protocol and is Usable when enabled with a key.
func createGateModel(t *testing.T, srv *Server, userID, id, provider string, enabled bool, apiKey, apiURL string) {
	t.Helper()
	require.NoError(t, srv.store.AIModel().Create(userID, id, "Model "+id, provider, enabled, apiKey, apiURL))
}

func TestAgentModelGateRejectsInvalidModelsOnTaskCreate(t *testing.T) {
	srv, _, tokenA, _ := newAgentGateAPITestEnv(t)
	tokenC, err := auth.GenerateJWT("user-c", "c@example.com")
	require.NoError(t, err)

	createGateModel(t, srv, "user-a", "model-a-usable", "deepseek", true, "sk-a", "https://model-a.invalid/v1")
	createGateModel(t, srv, "user-a", "model-a-disabled", "deepseek", false, "sk-a", "")
	createGateModel(t, srv, "user-a", "model-a-nokey", "deepseek", true, "", "")
	createGateModel(t, srv, "user-b", "model-b-usable", "openai", true, "sk-b", "https://model-b.invalid/v1")
	createGateModel(t, srv, "default", "model-default-usable", "deepseek", true, "sk-default", "https://model-default.invalid/v1")

	cases := []struct {
		name       string
		token      string
		modelID    string
		wantStatus int
		wantCode   string
	}{
		{"no model_id", tokenC, "", http.StatusBadRequest, codeModelNotConfigured},
		{"no usable model, garbage model_id", tokenC, "does-not-exist", http.StatusUnprocessableEntity, codeModelUnavailable},
		{"no usable model, another user's usable model_id", tokenC, "model-a-usable", http.StatusUnprocessableEntity, codeModelUnavailable},
		{"usable model exists, missing model_id", tokenA, "", http.StatusBadRequest, codeModelNotConfigured},
		{"usable model exists, unknown model_id", tokenA, "does-not-exist", http.StatusUnprocessableEntity, codeModelUnavailable},
		{"disabled model", tokenA, "model-a-disabled", http.StatusUnprocessableEntity, codeModelUnavailable},
		{"credential-less model", tokenA, "model-a-nokey", http.StatusUnprocessableEntity, codeModelUnavailable},
		{"other user's model", tokenA, "model-b-usable", http.StatusUnprocessableEntity, codeModelUnavailable},
		{"default user's model", tokenA, "model-default-usable", http.StatusUnprocessableEntity, codeModelUnavailable},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{
				"request_id":      "gate-" + tc.name + "-" + string(rune('a'+i)),
				"message":         "你好，帮我看看 BTC",
				"lang":            "zh",
				"session_version": 0,
			}
			if tc.modelID != "" {
				body["model_id"] = tc.modelID
			}
			w, decoded := postAgentTask(t, srv, tc.token, body)
			assert.Equal(t, tc.wantStatus, w.Code, "body: %s", w.Body.String())
			assert.Contains(t, w.Header().Get("Content-Type"), "application/json")
			assert.Equal(t, tc.wantCode, decoded["code"], "body: %s", w.Body.String())
			assert.NotNil(t, decoded["params"], "v2 error body must carry structured params: %s", w.Body.String())
			assert.NotContains(t, decoded, "error", "v2 agent error body must not carry raw error strings")
		})
	}
}

func TestAgentModelGateRejectsForgedBodyUserID(t *testing.T) {
	srv, _, tokenA, tokenB := newAgentGateAPITestEnv(t)
	createGateModel(t, srv, "user-a", "model-a-usable", "openai", true, "sk-a", "https://model-a.invalid/v1")
	createGateModel(t, srv, "user-b", "model-b-usable", "deepseek", true, "sk-b", "https://model-b.invalid/v1")

	body := map[string]any{
		"request_id":      "forged-1",
		"message":         "你好",
		"lang":            "zh",
		"session_version": 0,
		"model_id":        "model-b-usable",
		"user_id":         "user-b",
		"user_key":        "user-b",
	}
	w, decoded := postAgentTask(t, srv, tokenA, body)
	assert.Equal(t, http.StatusBadRequest, w.Code, "unknown identity fields must be rejected, body: %s", w.Body.String())
	assert.Equal(t, "INVALID_TASK_REQUEST", decoded["code"])

	w, created := postAgentTask(t, srv, tokenB, taskCreateBody("b-own", "B message", "model-b-usable", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	bTaskID := created["task_id"].(string)

	// A cannot read B's task.
	w = performWorkspaceRequest(srv, http.MethodGet, "/api/agent/tasks/"+bTaskID+"/events", tokenA, "")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestAgentModelGateConcurrentUsersKeepTheirOwnModel(t *testing.T) {
	srv, _, tokenA, tokenB := newAgentGateAPITestEnv(t)
	createGateModel(t, srv, "user-a", "model-a-chat", "deepseek", true, "sk-a", "https://model-a.invalid/v1")
	createGateModel(t, srv, "user-b", "model-b-responses", "openai", true, "sk-b", "https://model-b.invalid/v1")

	const rounds = 4
	var wg sync.WaitGroup
	start := make(chan struct{})
	type result struct {
		user, model, taskID string
		code                int
	}
	results := make([]result, rounds*2)
	for i := 0; i < rounds; i++ {
		for j, tc := range []struct{ user, token, modelID, reqPrefix string }{
			{"user-a", tokenA, "model-a-chat", "conc-a-"},
			{"user-b", tokenB, "model-b-responses", "conc-b-"},
		} {
			wg.Add(1)
			go func(idx int, user, token, modelID, reqID string) {
				defer wg.Done()
				<-start
				w, decoded := postAgentTask(t, srv, token, taskCreateBody(reqID, "并发提问", modelID, 0))
				taskID, _ := decoded["task_id"].(string)
				results[idx] = result{user: user, model: modelID, taskID: taskID, code: w.Code}
			}(i*2+j, tc.user, tc.token, tc.modelID, tc.reqPrefix+string(rune('0'+i)))
		}
	}
	close(start)
	wg.Wait()

	for _, r := range results {
		require.Equal(t, http.StatusAccepted, r.code)
		got, err := srv.store.AgentTask().GetTask(context.Background(), r.taskID)
		require.NoError(t, err)
		assert.Equal(t, r.user, got.UserID)
		assert.Equal(t, r.model, got.ModelID)
		assert.True(t, json.Valid([]byte(got.InputJSON)))
	}
}
