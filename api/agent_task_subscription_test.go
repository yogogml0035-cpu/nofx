package api

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/agent"
	"nofx/auth"
	"nofx/harness"
	"nofx/manager"
	"nofx/store"
)

type taskSSEFrame struct {
	ID      string
	Event   string
	Data    string
	Comment string
}

func readTaskSSEFrames(r io.Reader) ([]taskSSEFrame, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	var frames []taskSSEFrame
	var cur taskSSEFrame
	hasField := false
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			if hasField {
				frames = append(frames, cur)
				cur = taskSSEFrame{}
				hasField = false
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			frames = append(frames, taskSSEFrame{Comment: strings.TrimSpace(line[1:])})
			continue
		}
		hasField = true
		switch {
		case strings.HasPrefix(line, "id:"):
			cur.ID = strings.TrimSpace(line[3:])
		case strings.HasPrefix(line, "event:"):
			cur.Event = strings.TrimSpace(line[6:])
		case strings.HasPrefix(line, "data:"):
			val := strings.TrimPrefix(line[5:], " ")
			if cur.Data != "" {
				cur.Data += "\n"
			}
			cur.Data += val
		}
	}
	if hasField {
		frames = append(frames, cur)
	}
	return frames, scanner.Err()
}

func sendInternalTaskEvent(t *testing.T, srv *Server, taskID string, sourceSeq int64, eventType, payload string) (int, map[string]any) {
	t.Helper()
	cfg := newAgentTaskHarnessConfig(srv.store)
	cfg.Identity = fixedIdentity(harness.Identity{Service: harness.ServiceHarness})
	internal := NewHarnessInternalHandler(cfg)
	env := harnessEnvelope(harness.MsgEventReturn, taskID, 1, harness.RoleAssistant, harness.Event{
		TaskID: taskID, Attempt: 1, Seq: sourceSeq, Type: eventType, Payload: json.RawMessage(payload),
	})
	rec := doHarnessJSON(t, internal, http.MethodPost, "/events", env)
	var envelope map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &envelope)
	decoded, ok := envelope["payload"].(map[string]any)
	if !ok {
		decoded = envelope
	}
	return rec.Code, decoded
}

func newTaskSSEServer(t *testing.T) (*Server, *agent.WebHandler, string, string, string) {
	t.Helper()
	t.Setenv("NOFX_HARNESS_URL", "")
	dbPath := filepath.Join(t.TempDir(), "sse.db")
	srv, handler, tokenA, tokenB := openTaskSSEServerOnDB(t, dbPath)
	return srv, handler, tokenA, tokenB, dbPath
}

func openTaskSSEServerOnDB(t *testing.T, dbPath string) (*Server, *agent.WebHandler, string, string) {
	t.Helper()
	st, err := store.New(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	_ = st.User().Create(&store.User{ID: "user-a", Email: "a@example.com", PasswordHash: "h"})
	_ = st.User().Create(&store.User{ID: "user-b", Email: "b@example.com", PasswordHash: "h"})
	_ = st.AIModel().Create("user-a", "model-user-a", "Model A", "openai", true, "sk-test-a", "https://example.invalid/v1")
	_ = st.AIModel().Create("user-b", "model-user-b", "Model B", "openai", true, "sk-test-b", "https://example.invalid/v1")

	tm := manager.NewTraderManager()
	origSecret := append([]byte(nil), auth.JWTSecret...)
	auth.SetJWTSecret("workspace-test-secret-key-0123456789")
	t.Cleanup(func() { auth.JWTSecret = origSecret })
	srv := NewServer(tm, st, nil, 0)
	ag := agent.New(tm, st, agent.DefaultConfig(), slog.Default())
	handler := agent.NewWebHandler(ag, slog.Default())
	handler.SetSSEIntervals(20*time.Millisecond, 60*time.Millisecond)
	srv.RegisterAgentHandler(handler)
	tokenA, err := auth.GenerateJWT("user-a", "a@example.com")
	require.NoError(t, err)
	tokenB, err := auth.GenerateJWT("user-b", "b@example.com")
	require.NoError(t, err)
	return srv, handler, tokenA, tokenB
}

func TestCORSMiddlewareAllowsLastEventID(t *testing.T) {
	srv, _, _, _, _ := newTaskSSEServer(t)
	req := httptest.NewRequest(http.MethodOptions, "/api/agent/tasks/t1/events", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	rec := httptest.NewRecorder()
	srv.router.ServeHTTP(rec, req)
	assert.Contains(t, rec.Header().Get("Access-Control-Allow-Headers"), "Last-Event-ID")
}

func TestAgentTaskSSESubscriptionSemantics(t *testing.T) {
	srv, _, tokenA, tokenB, _ := newTaskSSEServer(t)
	ts := httptest.NewServer(srv.router)
	t.Cleanup(ts.Close)

	w, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-sse-1", "hi", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
	taskID := created["task_id"].(string)
	_, err := srv.store.AgentTask().MarkRunning(context.Background(), taskID)
	require.NoError(t, err)

	status, _ := sendInternalTaskEvent(t, srv, taskID, 1, "delta", `{"text":"0."}`)
	require.Equal(t, http.StatusOK, status)
	status, _ = sendInternalTaskEvent(t, srv, taskID, 2, "delta", `{"text":"0"}`)
	require.Equal(t, http.StatusOK, status)

	doSSE := func(token, path, lastEventID string) *http.Response {
		req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		require.NoError(t, err)
		req.Header.Set("Accept", "text/event-stream")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if lastEventID != "" {
			req.Header.Set("Last-Event-ID", lastEventID)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		return resp
	}

	// 401 unauth, 404 foreign/missing, 400 invalid/out-of-range cursor.
	resp := doSSE("", "/api/agent/tasks/"+taskID+"/events", "")
	resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	resp = doSSE(tokenB, "/api/agent/tasks/"+taskID+"/events", "")
	resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	resp = doSSE(tokenA, "/api/agent/tasks/missing-id/events", "")
	resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	for _, bad := range []string{"abc", "-1", "999"} {
		resp = doSSE(tokenA, "/api/agent/tasks/"+taskID+"/events", bad)
		resp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "Last-Event-ID=%s", bad)
	}

	// Subscribe from Last-Event-ID: 1, observe heartbeat (without id), live event 3, and terminal 4.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/agent/tasks/"+taskID+"/events", nil)
	require.NoError(t, err)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tokenA)
	req.Header.Set("Last-Event-ID", "1")
	liveResp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer liveResp.Body.Close()
	require.Equal(t, http.StatusOK, liveResp.StatusCode)
	assert.Contains(t, liveResp.Header.Get("Content-Type"), "text/event-stream")
	assert.Equal(t, "no", liveResp.Header.Get("X-Accel-Buffering"))

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(110 * time.Millisecond)
		sendInternalTaskEvent(t, srv, taskID, 3, "delta", `{"text":"5 USDT\n"}`)
		time.Sleep(40 * time.Millisecond)
		sendInternalTaskEvent(t, srv, taskID, 4, "terminal", `{"state":"completed"}`)
	}()

	frames, err := readTaskSSEFrames(liveResp.Body)
	wg.Wait()
	require.NoError(t, err)

	var ids []string
	var events []string
	sawHeartbeat := false
	for _, f := range frames {
		if f.Comment != "" {
			sawHeartbeat = true
			assert.Empty(t, f.ID, "heartbeat must not carry an id")
			continue
		}
		ids = append(ids, f.ID)
		events = append(events, f.Event)
	}
	assert.True(t, sawHeartbeat, "expected heartbeat comment frame")
	assert.Equal(t, []string{"2", "3", "4", "4"}, ids, "frames=%+v", frames)
	assert.Equal(t, []string{"delta", "delta", "snapshot", "terminal"}, events, "frames=%+v", frames)
	assert.Contains(t, frames[len(frames)-2].Data, `0.05 USDT\n`)
	assert.NotContains(t, frames[len(frames)-1].Data, "0.05 USDT")

	// After terminal compaction, cursor behind snapshot_seq resumes via snapshot then terminal without duplicating text.
	snapResp := doSSE(tokenA, "/api/agent/tasks/"+taskID+"/events", "0")
	defer snapResp.Body.Close()
	require.Equal(t, http.StatusOK, snapResp.StatusCode)
	snapFrames, err := readTaskSSEFrames(snapResp.Body)
	require.NoError(t, err)
	require.Len(t, snapFrames, 2, "frames=%+v", snapFrames)
	assert.Equal(t, "snapshot", snapFrames[0].Event)
	assert.Equal(t, "4", snapFrames[0].ID)
	assert.Contains(t, snapFrames[0].Data, `0.05 USDT\n`)
	assert.Equal(t, "terminal", snapFrames[1].Event)
	assert.Equal(t, "4", snapFrames[1].ID)
	assert.NotContains(t, snapFrames[1].Data, "0.05 USDT")

	// Cursor already at LastSeq receives terminal state only (no duplicate snapshot/text).
	tailResp := doSSE(tokenA, "/api/agent/tasks/"+taskID+"/events", "4")
	defer tailResp.Body.Close()
	require.Equal(t, http.StatusOK, tailResp.StatusCode)
	tailFrames, err := readTaskSSEFrames(tailResp.Body)
	require.NoError(t, err)
	require.Len(t, tailFrames, 1, "frames=%+v", tailFrames)
	assert.Equal(t, "terminal", tailFrames[0].Event)
	assert.Equal(t, "4", tailFrames[0].ID)
}

func TestAgentTaskSSEClearPushesSessionExpiredAnd410After(t *testing.T) {
	srv, _, tokenA, _, _ := newTaskSSEServer(t)
	ts := httptest.NewServer(srv.router)
	t.Cleanup(ts.Close)

	w, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-clear-sse", "old", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	taskID := created["task_id"].(string)
	_, err := srv.store.AgentTask().MarkRunning(context.Background(), taskID)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/agent/tasks/"+taskID+"/events", nil)
	require.NoError(t, err)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tokenA)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(50 * time.Millisecond)
		w := performWorkspaceRequest(srv, http.MethodDelete, "/api/agent/session?session_version=0", tokenA, "")
		assert.Equal(t, http.StatusOK, w.Code)
	}()

	frames, err := readTaskSSEFrames(resp.Body)
	wg.Wait()
	require.NoError(t, err)
	var expired bool
	for _, f := range frames {
		if f.Event == "session_expired" {
			expired = true
			assert.Empty(t, f.ID, "session_expired must not advance cursor")
		}
	}
	assert.True(t, expired, "frames=%+v", frames)

	// Subsequent old subscription returns 410.
	w = performWorkspaceRequest(srv, http.MethodGet, "/api/agent/tasks/"+taskID+"/events", tokenA, "")
	assert.Equal(t, http.StatusGone, w.Code)

	// Late event after clear is rejected.
	status, body := sendInternalTaskEvent(t, srv, taskID, 1, "delta", `{"text":"late"}`)
	assert.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "TASK_CLEARED", body["code"])
}

func TestAgentTaskRecoveryAfterRestartReturnsFullReplyAndRealTimestamp(t *testing.T) {
	srv1, _, tokenA, _, dbPath := newTaskSSEServer(t)
	w, created := postAgentTask(t, srv1, tokenA, taskCreateBody("req-restart", "survive", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	taskID := created["task_id"].(string)
	_, err := srv1.store.AgentTask().MarkRunning(context.Background(), taskID)
	require.NoError(t, err)

	status, _ := sendInternalTaskEvent(t, srv1, taskID, 1, "delta", `{"text":"full recovered answer"}`)
	require.Equal(t, http.StatusOK, status)
	status, _ = sendInternalTaskEvent(t, srv1, taskID, 2, "terminal", `{"state":"completed"}`)
	require.Equal(t, http.StatusOK, status)

	stored, err := srv1.store.AgentTask().GetTask(context.Background(), taskID)
	require.NoError(t, err)
	require.NotNil(t, stored.TerminalCommittedAt)
	wantTime := stored.TerminalCommittedAt.UTC().Format(time.RFC3339Nano)
	require.NoError(t, srv1.store.Close())

	// Simulate API restart: fresh Server/WebHandler against the same DB.
	srv2, h2, tokenA2, _ := openTaskSSEServerOnDB(t, dbPath)
	fake := newFakeTaskSubmitter()
	h2.SetTaskSubmitter(fake)
	h2.RunTaskOnce(context.Background())
	ts2 := httptest.NewServer(srv2.router)
	t.Cleanup(ts2.Close)

	req, err := http.NewRequest(http.MethodGet, ts2.URL+"/api/agent/tasks/"+taskID+"/events", nil)
	require.NoError(t, err)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tokenA2)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	frames, err := readTaskSSEFrames(resp.Body)
	require.NoError(t, err)
	require.Len(t, frames, 2, "frames=%+v", frames)
	assert.Equal(t, "snapshot", frames[0].Event)
	assert.Contains(t, frames[0].Data, "full recovered answer")
	assert.Equal(t, "terminal", frames[1].Event)

	var term map[string]any
	require.NoError(t, json.Unmarshal([]byte(frames[1].Data), &term))
	assert.Equal(t, store.AgentTaskCompleted, term["state"])
	assert.Equal(t, wantTime, term["terminal_committed_at"])
	fake.mu.Lock()
	assert.Empty(t, fake.submitted, "recovery must not resubmit the completed task")
	fake.mu.Unlock()
}

func TestAgentTaskRetentionAndDeadlineFailExplicitlyOnSSE(t *testing.T) {
	srv, _, tokenA, _, _ := newTaskSSEServer(t)
	ts := httptest.NewServer(srv.router)
	t.Cleanup(ts.Close)

	readAll := func(taskID string) []taskSSEFrame {
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/api/agent/tasks/"+taskID+"/events", nil)
		require.NoError(t, err)
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Authorization", "Bearer "+tokenA)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		frames, err := readTaskSSEFrames(resp.Body)
		require.NoError(t, err)
		return frames
	}

	t.Run("deadline exceeded", func(t *testing.T) {
		_, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-dl", "dl", "model-user-a", 0))
		taskID := created["task_id"].(string)
		_, _ = srv.store.AgentTask().MarkRunning(context.Background(), taskID)
		require.NoError(t, srv.store.GormDB().Model(&store.AgentTask{}).Where("id = ?", taskID).
			Update("deadline_at", time.Now().Add(-time.Minute).UTC()).Error)
		frames := readAll(taskID)
		require.NotEmpty(t, frames)
		last := frames[len(frames)-1]
		assert.Equal(t, "terminal", last.Event)
		assert.Contains(t, last.Data, store.AgentTaskInterrupted)
		assert.Contains(t, last.Data, store.AgentTaskReasonDeadline)
	})

	t.Run("retention age exceeded", func(t *testing.T) {
		_, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-age", "age", "model-user-a", 0))
		taskID := created["task_id"].(string)
		_, _ = srv.store.AgentTask().MarkRunning(context.Background(), taskID)
		require.NoError(t, srv.store.GormDB().Model(&store.AgentTask{}).Where("id = ?", taskID).
			Updates(map[string]any{
				"created_at":  time.Now().Add(-25 * time.Hour).UTC(),
				"deadline_at": time.Now().Add(10 * time.Minute).UTC(),
			}).Error)
		status, body := sendInternalTaskEvent(t, srv, taskID, 1, "delta", `{"text":"late"}`)
		assert.Equal(t, http.StatusConflict, status)
		assert.Equal(t, "EVENT_RETENTION_AGE", body["code"])
		frames := readAll(taskID)
		last := frames[len(frames)-1]
		assert.Equal(t, "terminal", last.Event)
		assert.Contains(t, last.Data, store.AgentTaskFailed)
		assert.Contains(t, last.Data, store.AgentTaskReasonRetentionAge)
	})

	t.Run("retention bytes exceeded returns 413", func(t *testing.T) {
		_, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-bytes", "bytes", "model-user-a", 0))
		taskID := created["task_id"].(string)
		_, _ = srv.store.AgentTask().MarkRunning(context.Background(), taskID)
		require.NoError(t, srv.store.GormDB().Model(&store.AgentTask{}).Where("id = ?", taskID).
			Update("event_bytes", int64(store.AgentTaskEventMaxBytes)-4).Error)
		status, body := sendInternalTaskEvent(t, srv, taskID, 1, "delta", `{"text":"123456"}`)
		assert.Equal(t, http.StatusRequestEntityTooLarge, status)
		assert.Equal(t, "EVENT_RETENTION_BYTES", body["code"])
		frames := readAll(taskID)
		last := frames[len(frames)-1]
		assert.Equal(t, "terminal", last.Event)
		assert.Contains(t, last.Data, store.AgentTaskFailed)
		assert.Contains(t, last.Data, store.AgentTaskReasonRetentionBytes)
	})
}

func TestAgentTaskSSEMidReplyDisconnectAndReconnect(t *testing.T) {
	srv, _, tokenA, _, _ := newTaskSSEServer(t)
	ts := httptest.NewServer(srv.router)
	t.Cleanup(ts.Close)

	w, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-mid", "mid", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	taskID := created["task_id"].(string)
	_, err := srv.store.AgentTask().MarkRunning(context.Background(), taskID)
	require.NoError(t, err)

	status, _ := sendInternalTaskEvent(t, srv, taskID, 1, "delta", `{"text":"0."}`)
	require.Equal(t, http.StatusOK, status)

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/agent/tasks/"+taskID+"/events", nil)
	require.NoError(t, err)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tokenA)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, resp.Header.Get("Content-Type"), "text/event-stream")

	br := bufio.NewReader(resp.Body)
	var firstChunk strings.Builder
	for {
		line, err := br.ReadString('\n')
		require.NoError(t, err)
		firstChunk.WriteString(line)
		if line == "\n" || line == "\r\n" {
			break
		}
	}
	assert.Contains(t, firstChunk.String(), "id: 1")
	cancel()
	resp.Body.Close()

	// Task remains running (never falsely marked succeeded).
	got, err := srv.store.AgentTask().GetTask(context.Background(), taskID)
	require.NoError(t, err)
	assert.Equal(t, store.AgentTaskRunning, got.Status)

	// Reconnect from Last-Event-ID: 1 receives only seq 2..3.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(40 * time.Millisecond)
		sendInternalTaskEvent(t, srv, taskID, 2, "delta", `{"text":"05"}`)
		time.Sleep(30 * time.Millisecond)
		sendInternalTaskEvent(t, srv, taskID, 3, "terminal", `{"state":"completed"}`)
	}()

	req2, err := http.NewRequest(http.MethodGet, ts.URL+"/api/agent/tasks/"+taskID+"/events", nil)
	require.NoError(t, err)
	req2.Header.Set("Accept", "text/event-stream")
	req2.Header.Set("Authorization", "Bearer "+tokenA)
	req2.Header.Set("Last-Event-ID", "1")
	resp2, err := http.DefaultClient.Do(req2)
	require.NoError(t, err)
	defer resp2.Body.Close()
	frames, err := readTaskSSEFrames(resp2.Body)
	wg.Wait()
	require.NoError(t, err)
	var ids []string
	var events []string
	for _, f := range frames {
		if f.Comment == "" {
			ids = append(ids, f.ID)
			events = append(events, f.Event)
		}
	}
	assert.Equal(t, []string{"2", "3", "3"}, ids, "frames=%+v", frames)
	assert.Equal(t, []string{"delta", "snapshot", "terminal"}, events, "frames=%+v", frames)
}

func TestAgentTaskSSECancelMarksPendingAndFencesTools(t *testing.T) {
	srv, _, h, tokenA, _ := newAgentTaskTestEnv(t)
	h.SetSSEIntervals(20*time.Millisecond, 60*time.Millisecond)
	ts := httptest.NewServer(srv.router)
	t.Cleanup(ts.Close)

	w, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-cancel-sse", "stop", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	taskID := created["task_id"].(string)
	_, err := srv.store.AgentTask().MarkRunning(context.Background(), taskID)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/agent/tasks/"+taskID+"/events", nil)
	require.NoError(t, err)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tokenA)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, resp.Header.Get("Content-Type"), "text/event-stream")

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(40 * time.Millisecond)
		cw := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/tasks/"+taskID+"/cancel", tokenA, "")
		assert.Equal(t, http.StatusOK, cw.Code)
		assert.Contains(t, cw.Body.String(), `"pending":true`)

		// No new tool commit or late event may pass once cancel is requested.
		cfg := newAgentTaskHarnessConfig(srv.store)
		cfg.Identity = fixedIdentity(harness.Identity{Service: harness.ServiceHarness})
		internal := NewHarnessInternalHandler(cfg)
		env := harnessEnvelope(harness.MsgToolExecute, taskID, 1, harness.RoleAssistant, harness.ToolRequest{
			TaskID: taskID, Attempt: 1, CallID: "call-after-cancel", Name: "get_positions", Params: json.RawMessage(`{}`),
		})
		rec := doHarnessJSON(t, internal, http.MethodPost, "/tools/execute", env)
		assert.Equal(t, http.StatusConflict, rec.Code)

		status, body := sendInternalTaskEvent(t, srv, taskID, 1, "delta", `{"text":"late"}`)
		assert.Equal(t, http.StatusConflict, status)
		assert.Equal(t, "TASK_CANCELLED", body["code"])

		// Seal cancellation and verify subscriber receives cancelled terminal.
		h.SetTaskSubmitter(newFakeTaskSubmitter())
		h.RunTaskOnce(context.Background())
	}()

	frames, err := readTaskSSEFrames(resp.Body)
	wg.Wait()
	require.NoError(t, err)
	require.NotEmpty(t, frames)
	last := frames[len(frames)-1]
	assert.Equal(t, "terminal", last.Event)
	assert.Contains(t, last.Data, store.AgentTaskCancelled)
}

func TestLegacyAgentChatRoutesRemoved(t *testing.T) {
	srv, _, tokenA, _, _ := newTaskSSEServer(t)
	for _, path := range []string{"/api/agent/chat", "/api/agent/chat/stream"} {
		w := performWorkspaceRequest(srv, http.MethodPost, path, tokenA, `{"message":"hi","lang":"en"}`)
		assert.Equal(t, http.StatusNotFound, w.Code, "legacy route %s must be removed, got %d body=%s", path, w.Code, w.Body.String())
	}
}
