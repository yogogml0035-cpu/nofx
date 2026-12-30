package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/agent"
	"nofx/auth"
)

const (
	codeModelNotConfigured = "MODEL_NOT_CONFIGURED"
	codeModelUnavailable   = "MODEL_UNAVAILABLE"
)

var agentChatEndpoints = []string{"/api/agent/chat", "/api/agent/chat/stream"}

// recordedUpstream is a fake model endpoint that records every request body
// and answers with the given envelope for its wire protocol.
type recordedUpstream struct {
	server  *httptest.Server
	mu      sync.Mutex
	bodies  []string
	replies []string
	delay   time.Duration
}

func newRecordedUpstream(t *testing.T, path string, replies ...string) *recordedUpstream {
	t.Helper()
	up := &recordedUpstream{replies: replies}
	up.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if up.delay > 0 {
			time.Sleep(up.delay)
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read upstream body: %v", err)
		}
		if r.URL.Path != path {
			t.Errorf("upstream path = %q, want %q", r.URL.Path, path)
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		up.mu.Lock()
		idx := len(up.bodies)
		up.bodies = append(up.bodies, string(raw))
		reply := up.replies[len(up.replies)-1]
		if idx < len(up.replies) {
			reply = up.replies[idx]
		}
		up.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(up.server.Close)
	return up
}

func (up *recordedUpstream) requests() []string {
	up.mu.Lock()
	defer up.mu.Unlock()
	return append([]string(nil), up.bodies...)
}

const (
	chatCompletionsReply = `{"id":"chatcmpl-1","choices":[{"index":0,"message":{"role":"assistant","content":"ANSWER"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
	responsesReply       = `{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ANSWER"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`
)

func newAgentGateAPITestEnv(t *testing.T) (*Server, *agent.Agent, string, string) {
	t.Helper()
	t.Setenv("NOFX_AGENT_V2", "1")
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

func postAgentChat(t *testing.T, srv *Server, endpoint, token string, body map[string]any) (*httptest.ResponseRecorder, map[string]string) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	w := performWorkspaceRequest(srv, http.MethodPost, endpoint, token, string(raw))
	var decoded map[string]string
	if strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &decoded), "body: %s", w.Body.String())
	}
	return w, decoded
}

func TestAgentModelGateRejectsConversationalTurnsBeforeAnySSEHeader(t *testing.T) {
	srv, _, tokenA, _ := newAgentGateAPITestEnv(t)
	tokenC, err := auth.GenerateJWT("user-c", "c@example.com")
	require.NoError(t, err)

	// user-a owns one usable model plus every rejected shape.
	createGateModel(t, srv, "user-a", "model-a-usable", "deepseek", true, "sk-a", "https://model-a.invalid/v1")
	createGateModel(t, srv, "user-a", "model-a-disabled", "deepseek", false, "sk-a", "")
	createGateModel(t, srv, "user-a", "model-a-nokey", "deepseek", true, "", "")
	// user-b owns a usable model too, so A reaching B's row is the only way to succeed.
	createGateModel(t, srv, "user-b", "model-b-usable", "openai", true, "sk-b", "https://model-b.invalid/v1")
	// The "default" user's model must never satisfy another user's turn.
	createGateModel(t, srv, "default", "model-default-usable", "deepseek", true, "sk-default", "https://model-default.invalid/v1")

	cases := []struct {
		name       string
		token      string
		modelID    string
		wantStatus int
		wantCode   string
	}{
		{"no usable model and no model_id", tokenC, "", http.StatusUnprocessableEntity, codeModelNotConfigured},
		{"no usable model, garbage model_id", tokenC, "does-not-exist", http.StatusUnprocessableEntity, codeModelNotConfigured},
		{"no usable model, another user's usable model_id", tokenC, "model-a-usable", http.StatusUnprocessableEntity, codeModelNotConfigured},
		{"usable model exists, missing model_id", tokenA, "", http.StatusBadRequest, codeModelUnavailable},
		{"usable model exists, unknown model_id", tokenA, "does-not-exist", http.StatusBadRequest, codeModelUnavailable},
		{"disabled model", tokenA, "model-a-disabled", http.StatusBadRequest, codeModelUnavailable},
		{"credential-less model", tokenA, "model-a-nokey", http.StatusBadRequest, codeModelUnavailable},
		{"other user's model", tokenA, "model-b-usable", http.StatusBadRequest, codeModelUnavailable},
		{"default user's model", tokenA, "model-default-usable", http.StatusBadRequest, codeModelUnavailable},
	}

	for _, endpoint := range agentChatEndpoints {
		for _, tc := range cases {
			name := strings.TrimPrefix(endpoint, "/api/agent/chat") + "/" + tc.name
			t.Run(strings.TrimPrefix(name, "/"), func(t *testing.T) {
				body := map[string]any{"message": "你好，帮我看看 BTC", "lang": "zh"}
				if tc.modelID != "" {
					body["model_id"] = tc.modelID
				}
				w, decoded := postAgentChat(t, srv, endpoint, tc.token, body)

				assert.Equal(t, tc.wantStatus, w.Code, "body: %s", w.Body.String())
				assert.Contains(t, w.Header().Get("Content-Type"), "application/json")
				assert.NotContains(t, w.Header().Get("Content-Type"), "text/event-stream")
				assert.Equal(t, tc.wantCode, decoded["code"], "body: %s", w.Body.String())
				assert.NotEmpty(t, decoded["error"])
				assert.NotContains(t, w.Body.String(), "event:", "a rejected turn must never write SSE frames")
			})
		}
	}
}

func TestAgentModelGateRoutesEachTurnToItsOwnModelAndKeepsContext(t *testing.T) {
	srv, ag, tokenA, _ := newAgentGateAPITestEnv(t)
	ag.SetTurnHTTPClient(&http.Client{Timeout: 10 * time.Second})

	modelA := newRecordedUpstream(t, "/v1/chat/completions", strings.ReplaceAll(chatCompletionsReply, "ANSWER", "answer from model A"))
	modelB := newRecordedUpstream(t, "/v1/responses", strings.ReplaceAll(responsesReply, "ANSWER", "answer from model B"))
	createGateModel(t, srv, "user-a", "model-a-chat", "deepseek", true, "sk-a", modelA.server.URL+"/v1")
	createGateModel(t, srv, "user-a", "model-b-responses", "openai", true, "sk-b", modelB.server.URL+"/v1")

	focus := map[string]any{"view_mode": "trader", "active_symbol": "DOGEUSDT"}

	// Turn 1 on the non-stream endpoint with model A.
	w, resp := postAgentChat(t, srv, "/api/agent/chat", tokenA, map[string]any{
		"message": "第一轮：记住 BTC 关键位 60000", "lang": "zh", "model_id": "model-a-chat", "workspace_context": focus,
	})
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	require.Equal(t, "answer from model A", resp["response"])
	require.Len(t, modelA.requests(), 1, "turn 1 must hit model A exactly once")
	require.Len(t, modelB.requests(), 0, "turn 1 must not touch model B")
	require.Contains(t, modelA.requests()[0], "60000")
	require.Contains(t, modelA.requests()[0], "DOGEUSDT", "focus context must reach model A")

	// Turn 2 on the stream endpoint switches to model B in the same session.
	raw, err := json.Marshal(map[string]any{
		"message": "追问：我刚才记的关键位是多少？", "lang": "zh", "model_id": "model-b-responses", "workspace_context": focus,
	})
	require.NoError(t, err)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/chat/stream", tokenA, string(raw))
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	require.Contains(t, w.Header().Get("Content-Type"), "text/event-stream")
	require.Contains(t, w.Body.String(), "answer from model B")
	require.Contains(t, w.Body.String(), "event: done")
	require.Len(t, modelA.requests(), 1, "turn 2 must not fall back to model A")
	bRequests := modelB.requests()
	require.Len(t, bRequests, 1, "turn 2 must hit model B exactly once")
	require.Contains(t, bRequests[0], "60000", "turn-1 user text must be replayed to model B")
	require.Contains(t, bRequests[0], "answer from model A", "turn-1 assistant reply must be replayed to model B")
	require.Contains(t, bRequests[0], "DOGEUSDT", "focus context must reach model B")
}

func TestAgentModelGateIgnoresForgedBodyUserID(t *testing.T) {
	srv, ag, tokenA, tokenB := newAgentGateAPITestEnv(t)
	ag.SetTurnHTTPClient(&http.Client{Timeout: 10 * time.Second})
	forged := agent.SessionUserIDFromKey("user-b")

	chatText := func(text string) string {
		return strings.ReplaceAll(chatCompletionsReply, "ANSWER", text)
	}
	modelB := newRecordedUpstream(t, "/v1/chat/completions",
		chatText("B 的暗号已记住"),
		`{"id":"chatcmpl-2","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_b_1","type":"function","function":{"name":"manage_strategy","arguments":"{\"action\":\"update\",\"strategy_id\":\"strat-user-b\",\"config\":{\"risk_control\":{\"btc_eth_max_leverage\":12}}}"}}]},"finish_reason":"tool_calls"}]}`,
		chatText("已发送确认卡片，请点击确认。"),
		chatText("你的暗号是 7788"),
	)
	modelA := newRecordedUpstream(t, "/v1/responses", strings.ReplaceAll(responsesReply, "ANSWER", "A 的暗号已记住"))
	createGateModel(t, srv, "user-b", "model-b-chat", "deepseek", true, "sk-b", modelB.server.URL+"/v1")
	createGateModel(t, srv, "user-a", "model-a-responses", "openai", true, "sk-a", modelA.server.URL+"/v1")

	// B owns a secret and a pending proposal.
	w, resp := postAgentChat(t, srv, "/api/agent/chat", tokenB, map[string]any{"message": "B 记住暗号 7788", "lang": "zh", "model_id": "model-b-chat"})
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	require.Equal(t, "B 的暗号已记住", resp["response"])

	raw, err := json.Marshal(map[string]any{"message": "把我的策略杠杆改成 12", "lang": "zh", "model_id": "model-b-chat"})
	require.NoError(t, err)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/chat/stream", tokenB, string(raw))
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var pending string
	for _, frame := range parseSSEFrames(w.Body.String()) {
		if frame.Event == agent.StreamEventActionProposal {
			var p agent.ActionProposal
			require.NoError(t, json.Unmarshal([]byte(frame.Data), &p))
			pending = p.ProposalID
		}
	}
	require.NotEmpty(t, pending, "expected B's action_proposal:\n%s", w.Body.String())

	// A forges B's session identity in the body. The turn still runs as A.
	forgedBody := map[string]any{"message": "A 记住暗号 1122", "lang": "zh", "model_id": "model-a-responses", "user_id": forged, "user_key": "user-b"}
	w, resp = postAgentChat(t, srv, "/api/agent/chat", tokenA, forgedBody)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	require.Equal(t, "A 的暗号已记住", resp["response"])
	aRequests := modelA.requests()
	require.Len(t, aRequests, 1)
	require.Contains(t, aRequests[0], "1122")
	require.NotContains(t, aRequests[0], "7788", "a forged user_id must not read another user's history")
	require.Len(t, modelB.requests(), 3, "a forged user_id must not route A's turn through B's model")

	// A forged body cannot borrow B's model either.
	w, decoded := postAgentChat(t, srv, "/api/agent/chat/stream", tokenA, map[string]any{
		"message": "你好", "lang": "zh", "model_id": "model-b-chat", "user_id": forged, "user_key": "user-b",
	})
	require.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	require.Equal(t, codeModelUnavailable, decoded["code"])

	// A forged "确认" must not resolve B's pending proposal.
	w, decoded = postAgentChat(t, srv, "/api/agent/chat/stream", tokenA, map[string]any{
		"message": "确认", "lang": "zh", "user_id": forged, "user_key": "user-b",
	})
	require.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	require.Equal(t, codeModelUnavailable, decoded["code"], "A has no pending proposal, so the forged confirm is a conversational turn without model_id")
	require.Len(t, modelB.requests(), 3, "B's model must not be called by A's forged confirm")

	// B's own history was not written by A, and B's own confirm still resolves the proposal.
	w, resp = postAgentChat(t, srv, "/api/agent/chat", tokenB, map[string]any{"message": "我的暗号是多少", "lang": "zh", "model_id": "model-b-chat"})
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	require.Equal(t, "你的暗号是 7788", resp["response"])
	bRequests := modelB.requests()
	require.Len(t, bRequests, 4)
	require.Contains(t, bRequests[3], "7788")
	require.NotContains(t, bRequests[3], "1122", "a forged user_id must not write into another user's history")

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/chat/stream", tokenB, `{"message":"确认","lang":"zh"}`)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	require.Contains(t, w.Body.String(), "event: action_proposal_resolved")
	require.Contains(t, w.Body.String(), pending)
}

// Two different users are not serialised by the per-user flowLock, so their
// turns overlap in time. Each must still reach only its own model.
func TestAgentModelGateConcurrentUsersEachHitTheirOwnModel(t *testing.T) {
	srv, ag, tokenA, tokenB := newAgentGateAPITestEnv(t)
	ag.SetTurnHTTPClient(&http.Client{Timeout: 10 * time.Second})

	modelA := newRecordedUpstream(t, "/v1/chat/completions", strings.ReplaceAll(chatCompletionsReply, "ANSWER", "answer for A"))
	modelA.delay = 80 * time.Millisecond
	modelB := newRecordedUpstream(t, "/v1/responses", strings.ReplaceAll(responsesReply, "ANSWER", "answer for B"))
	modelB.delay = 120 * time.Millisecond
	createGateModel(t, srv, "user-a", "model-a-chat", "deepseek", true, "sk-a", modelA.server.URL+"/v1")
	createGateModel(t, srv, "user-b", "model-b-responses", "openai", true, "sk-b", modelB.server.URL+"/v1")

	const rounds = 4
	var wg sync.WaitGroup
	start := make(chan struct{})
	statuses := make([]int, rounds*2)
	for i := 0; i < rounds; i++ {
		for j, tc := range []struct {
			token, modelID, text string
		}{
			{tokenA, "model-a-chat", "A 并发提问"},
			{tokenB, "model-b-responses", "B 并发提问"},
		} {
			wg.Add(1)
			go func(idx int, token, modelID, text string) {
				defer wg.Done()
				<-start
				raw, err := json.Marshal(map[string]any{"message": text, "lang": "zh", "model_id": modelID})
				if err != nil {
					t.Errorf("marshal: %v", err)
					return
				}
				w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/chat", token, string(raw))
				statuses[idx] = w.Code
			}(i*2+j, tc.token, tc.modelID, tc.text)
		}
	}
	close(start)
	wg.Wait()

	for i, status := range statuses {
		require.Equal(t, http.StatusOK, status, "request %d", i)
	}
	aRequests := modelA.requests()
	bRequests := modelB.requests()
	require.Len(t, aRequests, rounds, "every A turn must hit model A exactly once")
	require.Len(t, bRequests, rounds, "every B turn must hit model B exactly once")
	for _, body := range aRequests {
		require.Contains(t, body, "A 并发提问")
		require.NotContains(t, body, "B 并发提问", "B's turn leaked into A's model request")
	}
	for _, body := range bRequests {
		require.Contains(t, body, "B 并发提问")
		require.NotContains(t, body, "A 并发提问", "A's turn leaked into B's model request")
	}
}
