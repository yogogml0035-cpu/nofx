package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"nofx/harness"
	"nofx/store"
)

type fakeTaskSubmitter struct {
	mu          sync.Mutex
	submitted   []harness.AcceptRequest
	cancels     []harness.CancelRequest
	statuses    map[string]harness.Task
	submitErr   error
	submittedCh chan harness.AcceptRequest
	cancelCh    chan harness.CancelRequest
}

func newFakeTaskSubmitter() *fakeTaskSubmitter {
	return &fakeTaskSubmitter{
		statuses:    map[string]harness.Task{},
		submittedCh: make(chan harness.AcceptRequest, 10),
		cancelCh:    make(chan harness.CancelRequest, 10),
	}
}

func (f *fakeTaskSubmitter) SubmitTask(_ context.Context, req harness.AcceptRequest) (harness.Acceptance, error) {
	f.mu.Lock()
	f.submitted = append(f.submitted, req)
	f.mu.Unlock()
	f.submittedCh <- req
	if f.submitErr != nil {
		return harness.Acceptance{}, f.submitErr
	}
	return harness.Acceptance{Task: harness.Task{
		ID: req.TaskID, Attempt: req.Attempt, Digest: req.Digest, Role: req.Role, Status: harness.TaskAccepted,
	}}, nil
}

func (f *fakeTaskSubmitter) CancelTask(_ context.Context, req harness.CancelRequest) (harness.CancelResult, error) {
	f.mu.Lock()
	f.cancels = append(f.cancels, req)
	f.mu.Unlock()
	f.cancelCh <- req
	return harness.CancelResult{TaskID: req.TaskID, Attempt: req.Attempt, Marked: true, Status: harness.TaskCancelled}, nil
}

func (f *fakeTaskSubmitter) TaskStatus(_ context.Context, taskID string) (harness.Task, error) {
	if task, ok := f.statuses[taskID]; ok {
		return task, nil
	}
	return harness.Task{}, harness.ErrTaskNotFound
}

func newAgentTaskTestEnv(t *testing.T) (*Server, *agent.Agent, *agent.WebHandler, string, string) {
	t.Helper()
	t.Setenv("NOFX_HARNESS_URL", "")
	srv, tokenA, tokenB := newWorkspaceAPITestEnv(t)
	ag := agent.New(srv.traderManager, srv.store, agent.DefaultConfig(), slog.Default())
	h := agent.NewWebHandler(ag, slog.Default())
	srv.RegisterAgentHandler(h)
	return srv, ag, h, tokenA, tokenB
}

func postAgentTask(t *testing.T, srv *Server, token string, body map[string]any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/tasks", token, string(raw))
	var decoded map[string]any
	if strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &decoded), "body: %s", w.Body.String())
	}
	return w, decoded
}

func taskCreateBody(requestID, message, modelID string, sessionVersion int64) map[string]any {
	return map[string]any{
		"request_id": requestID, "message": message, "model_id": modelID,
		"lang": "zh", "session_version": sessionVersion,
	}
}

func TestAgentTaskCreateIsIdempotentAndModelGate(t *testing.T) {
	srv, _, _, tokenA, tokenB := newAgentTaskTestEnv(t)
	body := taskCreateBody("req-1", "分析一下当前持仓", "model-user-a", 0)

	w, first := postAgentTask(t, srv, tokenA, body)
	require.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())
	taskID, _ := first["task_id"].(string)
	require.NotEmpty(t, taskID)
	assert.Equal(t, store.AgentTaskQueued, first["state"])
	assert.Equal(t, float64(0), first["session_version"])

	w, second := postAgentTask(t, srv, tokenA, body)
	require.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, taskID, second["task_id"], "the same request_id and payload return the original task")

	conflict := taskCreateBody("req-1", "不同的载荷", "model-user-a", 0)
	w, decoded := postAgentTask(t, srv, tokenA, conflict)
	assert.Equal(t, http.StatusConflict, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "REQUEST_CONFLICT", decoded["code"])

	w, decoded = postAgentTask(t, srv, tokenA, taskCreateBody("req-2", "你好", "", 0))
	assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "MODEL_NOT_CONFIGURED", decoded["code"])

	w, decoded = postAgentTask(t, srv, tokenA, taskCreateBody("req-3", "你好", "model-user-b", 0))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "MODEL_UNAVAILABLE", decoded["code"])

	w, decoded = postAgentTask(t, srv, tokenB, taskCreateBody("req-4", "你好", "model-user-a", 0))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "MODEL_UNAVAILABLE", decoded["code"], "another user's model is never a fallback")

	w, decoded = postAgentTask(t, srv, tokenA, taskCreateBody("req-5", "sk-ABCDEFGHIJKLMNOPQRSTUVWXYZ", "model-user-a", 0))
	assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "CREDENTIAL_INPUT", decoded["code"])

	w, _ = postAgentTask(t, srv, tokenA, taskCreateBody("req-6", "你好", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	w, _ = postAgentTask(t, srv, "", taskCreateBody("req-7", "你好", "model-user-a", 0))
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	tasks, err := srv.store.AgentTask().ListSessionTasks(context.Background(), "user-a", store.AgentTaskChannelWeb, 0, 100)
	require.NoError(t, err)
	assert.Len(t, tasks, 2, "rejected creates must not leave tasks behind")
}

func TestAgentTaskUserIsolation(t *testing.T) {
	srv, _, _, tokenA, tokenB := newAgentTaskTestEnv(t)
	w, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-iso", "user-a-secret-message", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	taskID, _ := created["task_id"].(string)
	require.NotEmpty(t, taskID)

	w = performWorkspaceRequest(srv, http.MethodGet, "/api/agent/tasks/"+taskID+"/events", tokenB, "")
	assert.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())
	assert.NotContains(t, w.Body.String(), "user-a-secret-message")
	assert.NotContains(t, w.Body.String(), taskID)

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/tasks/"+taskID+"/cancel", tokenB, "")
	assert.Equal(t, http.StatusNotFound, w.Code, "body: %s", w.Body.String())

	w = performWorkspaceRequest(srv, http.MethodDelete, "/api/agent/session?session_version=0", tokenB, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	surviving, err := srv.store.AgentTask().GetTaskForUser(context.Background(), "user-a", store.AgentTaskChannelWeb, taskID)
	require.NoError(t, err, "another user's clear must not touch this task")
	assert.Equal(t, store.AgentTaskQueued, surviving.Status)

	w = performWorkspaceRequest(srv, http.MethodGet, "/api/agent/tasks/"+taskID+"/events", tokenA, "")
	assert.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), taskID)
}

func TestAgentTaskCancelIdempotentAndToolFence(t *testing.T) {
	srv, _, h, tokenA, _ := newAgentTaskTestEnv(t)
	w, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-cancel", "停止我", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	taskID, _ := created["task_id"].(string)
	require.NotEmpty(t, taskID)
	// Keep the task running so the first cancel's background kick cannot seal
	// it before the second cancel. The runner pass below owns the seal.
	_, markErr := srv.store.AgentTask().MarkRunning(context.Background(), taskID)
	require.NoError(t, markErr)

	w, decoded := postAgentTask(t, srv, tokenA, map[string]any{"request_id": "req-cancel", "message": "停止我", "model_id": "model-user-a", "lang": "zh", "session_version": 0})
	_ = w
	_ = decoded
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/tasks/"+taskID+"/cancel", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var cancelBody map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cancelBody))
	assert.Equal(t, true, cancelBody["pending"])
	assert.Equal(t, true, cancelBody["cancel_requested"])

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/tasks/"+taskID+"/cancel", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cancelBody))
	assert.Equal(t, true, cancelBody["pending"], "a second cancel while unsealed is still pending")

	// The runner seals a running cancel through the Harness.
	h.SetTaskSubmitter(newFakeTaskSubmitter())
	h.RunTaskOnce(context.Background())
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/tasks/"+taskID+"/cancel", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cancelBody))
	assert.Equal(t, false, cancelBody["pending"])
	assert.Equal(t, true, cancelBody["already_terminal"])
	assert.Equal(t, store.AgentTaskCancelled, cancelBody["state"])

	// A queued cancel still seals without a Harness.
	h.SetTaskSubmitter(nil)
	w, created = postAgentTask(t, srv, tokenA, taskCreateBody("req-cancel-queued", "排队取消", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	queuedID, _ := created["task_id"].(string)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/tasks/"+queuedID+"/cancel", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	h.RunTaskOnce(context.Background())
	queued, getErr := srv.store.AgentTask().GetTask(context.Background(), queuedID)
	require.NoError(t, getErr)
	assert.Equal(t, store.AgentTaskCancelled, queued.Status)

	// A completed task's cancel is a no-op that reports the original terminal.
	w, created = postAgentTask(t, srv, tokenA, taskCreateBody("req-complete", "完成我", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	completedID, _ := created["task_id"].(string)
	_, err := srv.store.AgentTask().MarkRunning(context.Background(), completedID)
	require.NoError(t, err)
	ok, err := srv.store.AgentTask().CommitTerminal(context.Background(), completedID, 1, store.AgentTaskCompleted, "")
	require.NoError(t, err)
	require.True(t, ok)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/tasks/"+completedID+"/cancel", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cancelBody))
	assert.Equal(t, store.AgentTaskCompleted, cancelBody["state"])
	assert.Equal(t, true, cancelBody["already_terminal"])

	// A failed task's cancel is also a no-op that reports the original terminal.
	w, created = postAgentTask(t, srv, tokenA, taskCreateBody("req-failed", "失败我", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	failedID, _ := created["task_id"].(string)
	_, err = srv.store.AgentTask().MarkRunning(context.Background(), failedID)
	require.NoError(t, err)
	ok, err = srv.store.AgentTask().CommitTerminal(context.Background(), failedID, 1, store.AgentTaskFailed, "")
	require.NoError(t, err)
	require.True(t, ok)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/tasks/"+failedID+"/cancel", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cancelBody))
	assert.Equal(t, store.AgentTaskFailed, cancelBody["state"])
	assert.Equal(t, false, cancelBody["pending"])
	assert.Equal(t, true, cancelBody["already_terminal"])

	// A cancel-marked task rejects a new tool commit before the nil executor
	// could answer 501.
	w, created = postAgentTask(t, srv, tokenA, taskCreateBody("req-tool", "查一下", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	toolTaskID, _ := created["task_id"].(string)
	_, err = srv.store.AgentTask().RequestCancel(context.Background(), "user-a", store.AgentTaskChannelWeb, toolTaskID)
	require.NoError(t, err)
	cfg := newAgentTaskHarnessConfig(srv.store)
	cfg.Identity = fixedIdentity(harness.Identity{Service: harness.ServiceHarness})
	internal := NewHarnessInternalHandler(cfg)
	env := harnessEnvelope(harness.MsgToolExecute, toolTaskID, 1, harness.RoleAssistant, harness.ToolRequest{
		TaskID: toolTaskID, Attempt: 1, CallID: "call-1", Name: "get_positions", Params: json.RawMessage(`{}`),
	})
	rec := doHarnessJSON(t, internal, http.MethodPost, "/tools/execute", env)
	assert.Equal(t, http.StatusConflict, rec.Code, "body: %s", rec.Body.String())
	assert.Contains(t, rec.Body.String(), "not executable")
}

func TestAgentTaskClearAdvancesGenerationAndBlocksOldEvents(t *testing.T) {
	srv, _, _, tokenA, tokenB := newAgentTaskTestEnv(t)
	w, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-clear", "清空前的消息", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	taskID, _ := created["task_id"].(string)
	require.NotEmpty(t, taskID)

	// Another user's task is independent.
	w, otherCreated := postAgentTask(t, srv, tokenB, taskCreateBody("req-other", "user-b message", "model-user-b", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	otherID, _ := otherCreated["task_id"].(string)

	require.NoError(t, srv.store.SetSystemConfig(agent.PreferencesConfigKey(agent.SessionUserIDFromKey("user-a")),
		`[{"key":"lang","value":"zh"}]`))

	w = performWorkspaceRequest(srv, http.MethodDelete, "/api/agent/session?session_version=0", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var cleared map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cleared))
	assert.Equal(t, true, cleared["cleared"])
	assert.Equal(t, float64(1), cleared["session_version"])
	assert.Equal(t, float64(1), cleared["cancelled_tasks"])

	// Old-generation reads and creates are fenced.
	w = performWorkspaceRequest(srv, http.MethodGet, "/api/agent/tasks/"+taskID+"/events", tokenA, "")
	assert.Equal(t, http.StatusGone, w.Code, "body: %s", w.Body.String())
	w, decoded := postAgentTask(t, srv, tokenA, taskCreateBody("req-old", "旧会话重试", "model-user-a", 0))
	assert.Equal(t, http.StatusConflict, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "SESSION_EXPIRED", decoded["code"])

	w, _ = postAgentTask(t, srv, tokenA, taskCreateBody("req-new", "新会话", "model-user-a", 1))
	assert.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())

	// Preferences and the other user's task survive.
	raw, err := srv.store.GetSystemConfig(agent.PreferencesConfigKey(agent.SessionUserIDFromKey("user-a")))
	require.NoError(t, err)
	assert.Contains(t, raw, "lang")
	other, err := srv.store.AgentTask().GetTaskForUser(context.Background(), "user-b", store.AgentTaskChannelWeb, otherID)
	require.NoError(t, err)
	assert.Equal(t, store.AgentTaskQueued, other.Status)

	// A delayed clear for the old generation cannot wipe the new session.
	w = performWorkspaceRequest(srv, http.MethodDelete, "/api/agent/session?session_version=0", tokenA, "")
	assert.Equal(t, http.StatusConflict, w.Code, "body: %s", w.Body.String())
}

func TestAgentTaskInternalEventSeqAckAndTerminal(t *testing.T) {
	srv, _, _, tokenA, _ := newAgentTaskTestEnv(t)
	w, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-events", "事件", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	taskID, _ := created["task_id"].(string)
	_, err := srv.store.AgentTask().MarkRunning(context.Background(), taskID)
	require.NoError(t, err)

	cfg := newAgentTaskHarnessConfig(srv.store)
	cfg.Identity = fixedIdentity(harness.Identity{Service: harness.ServiceHarness})
	internal := NewHarnessInternalHandler(cfg)

	ack := func(source int64, payload string) (int, map[string]any) {
		env := harnessEnvelope(harness.MsgEventReturn, taskID, 1, harness.RoleAssistant, harness.Event{
			TaskID: taskID, Attempt: 1, Seq: source, Type: "delta", Payload: json.RawMessage(payload),
		})
		rec := doHarnessJSON(t, internal, http.MethodPost, "/events", env)
		var envelope map[string]any
		if strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
			_ = json.Unmarshal(rec.Body.Bytes(), &envelope)
		}
		decoded, ok := envelope["payload"].(map[string]any)
		if !ok {
			decoded = envelope
		}
		return rec.Code, decoded
	}
	sendTerminal := func(source int64, payload string) (int, map[string]any) {
		env := harnessEnvelope(harness.MsgEventReturn, taskID, 1, harness.RoleAssistant, harness.Event{
			TaskID: taskID, Attempt: 1, Seq: source, Type: "terminal", Payload: json.RawMessage(payload),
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

	status, body := ack(1, `{"text":"hello "}`)
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	assert.Equal(t, float64(1), body["ack"])
	assert.Equal(t, float64(1), body["source_seq"])

	status, body = ack(2, `{"text":"world"}`)
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	assert.Equal(t, float64(2), body["ack"])

	// A resend is acknowledged with the original seq and persists once.
	status, body = ack(1, `{"text":"hello "}`)
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	assert.Equal(t, float64(1), body["ack"])
	events, err := srv.store.AgentTask().ListTaskEvents(context.Background(), "user-a", store.AgentTaskChannelWeb, taskID, 0, 100)
	require.NoError(t, err)
	require.Len(t, events, 2, "resend must not persist twice")

	// Unknown task, attempt mismatch and terminal are explicit.
	env := harnessEnvelope(harness.MsgEventReturn, "no-such-task", 1, harness.RoleAssistant, harness.Event{
		TaskID: "no-such-task", Attempt: 1, Seq: 1, Type: "delta", Payload: json.RawMessage(`{}`),
	})
	rec := doHarnessJSON(t, internal, http.MethodPost, "/events", env)
	assert.Equal(t, http.StatusNotFound, rec.Code, "body: %s", rec.Body.String())

	env = harnessEnvelope(harness.MsgEventReturn, taskID, 2, harness.RoleAssistant, harness.Event{
		TaskID: taskID, Attempt: 2, Seq: 3, Type: "delta", Payload: json.RawMessage(`{}`),
	})
	rec = doHarnessJSON(t, internal, http.MethodPost, "/events", env)
	assert.Equal(t, http.StatusForbidden, rec.Code, "body: %s", rec.Body.String())

	status, body = sendTerminal(3, `{"state":"completed"}`)
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	assert.Equal(t, float64(3), body["ack"])
	status, body = ack(4, `{"text":"late"}`)
	assert.Equal(t, http.StatusConflict, status, "body: %v", body)
	assert.Equal(t, "TASK_TERMINAL", body["code"])

	w = performWorkspaceRequest(srv, http.MethodGet, "/api/agent/tasks/"+taskID+"/events", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), `"state":"completed"`)
	assert.Contains(t, w.Body.String(), "hello world")
	assert.Contains(t, w.Body.String(), `"snapshot"`)
}

func TestAgentTaskRunnerSubmitsAndDoesNotResetDeadline(t *testing.T) {
	srv, _, h, tokenA, _ := newAgentTaskTestEnv(t)
	fake := newFakeTaskSubmitter()
	h.SetTaskSubmitter(fake)

	w, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-run", "跑起来", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())
	taskID, _ := created["task_id"].(string)
	require.NotEmpty(t, taskID)

	select {
	case req := <-fake.submittedCh:
		var input map[string]any
		require.NoError(t, json.Unmarshal(req.Input, &input))
		assert.Equal(t, "model-user-a", input["model_id"], "the task carries its own model")
		assert.Equal(t, taskID, req.TaskID)
		assert.Equal(t, harness.RoleAssistant, req.Role)
	case <-time.After(10 * time.Second):
		t.Fatal("runner did not submit the task")
	}
	task, err := srv.store.AgentTask().GetTask(context.Background(), taskID)
	require.NoError(t, err)
	assert.Equal(t, store.AgentTaskRunning, task.Status)
	assert.Equal(t, "model-user-a", task.ModelID)
	assert.NotEmpty(t, task.ModelRevision)

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/tasks/"+taskID+"/cancel", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code)
	select {
	case req := <-fake.cancelCh:
		assert.Equal(t, taskID, req.TaskID)
	case <-time.After(10 * time.Second):
		t.Fatal("runner did not cancel the task at the Harness")
	}
	h.RunTaskOnce(context.Background())
	task, err = srv.store.AgentTask().GetTask(context.Background(), taskID)
	require.NoError(t, err)
	assert.Equal(t, store.AgentTaskCancelled, task.Status)

	// A deadline that passes while the backend waits is an absolute failure.
	w, created = postAgentTask(t, srv, tokenA, taskCreateBody("req-late", "等待后端", "model-user-a", 0))
	require.Equal(t, http.StatusAccepted, w.Code)
	lateID, _ := created["task_id"].(string)
	select {
	case <-fake.submittedCh:
	case <-time.After(10 * time.Second):
		t.Fatal("runner did not submit the late task")
	}
	past := time.Now().Add(-time.Minute).UTC()
	require.NoError(t, srv.store.GormDB().Model(&store.AgentTask{}).Where("id = ?", lateID).
		Update("deadline_at", past).Error)
	h.RunTaskOnce(context.Background())
	late, err := srv.store.AgentTask().GetTask(context.Background(), lateID)
	require.NoError(t, err)
	assert.Equal(t, store.AgentTaskInterrupted, late.Status)
	assert.Equal(t, store.AgentTaskReasonDeadline, late.TerminalReason)
	assert.Equal(t, past.UTC(), late.DeadlineAt.UTC(), "the deadline is not reset")
}

func TestAgentTaskLostSubmitResponseKeepsHarnessAnswer(t *testing.T) {
	srv, _, h, tokenA, _ := newAgentTaskTestEnv(t)
	taskID := "task-lost-submit"
	_, created, err := srv.store.AgentTask().CreateTask(context.Background(), store.CreateAgentTaskRequest{
		ID: taskID, UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-lost", RequestDigest: "digest-lost", Role: store.AgentTaskRoleAssistant,
		ModelID: "model-user-a", InputJSON: `{"message":"hello"}`,
		Deadline: time.Now().Add(store.AgentTaskTimeout).UTC(),
	})
	require.NoError(t, err)
	require.True(t, created)

	fake := newFakeTaskSubmitter()
	fake.submitErr = errors.New("submit response lost")
	fake.statuses[taskID] = harness.Task{ID: taskID, Status: harness.TaskCompleted}
	h.SetTaskSubmitter(fake)
	h.RunTaskOnce(context.Background())

	task, err := srv.store.AgentTask().GetTask(context.Background(), taskID)
	require.NoError(t, err)
	assert.Equal(t, store.AgentTaskRunning, task.Status, "a status poll must not invent a local completion")

	cfg := newAgentTaskHarnessConfig(srv.store)
	cfg.Identity = fixedIdentity(harness.Identity{Service: harness.ServiceHarness})
	internal := NewHarnessInternalHandler(cfg)
	send := func(source int64, eventType, payload string) (int, map[string]any) {
		env := harnessEnvelope(harness.MsgEventReturn, taskID, 1, harness.RoleAssistant, harness.Event{
			TaskID: taskID, Attempt: 1, Seq: source, Type: eventType, Payload: json.RawMessage(payload),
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

	status, body := send(1, "delta", `{"text":"real answer"}`)
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	assert.Equal(t, float64(1), body["ack"])
	status, body = send(2, "terminal", `{"state":"completed"}`)
	require.Equal(t, http.StatusOK, status, "body: %v", body)
	assert.Equal(t, float64(2), body["ack"])

	task, err = srv.store.AgentTask().GetTask(context.Background(), taskID)
	require.NoError(t, err)
	assert.Equal(t, store.AgentTaskCompleted, task.Status)

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/agent/tasks/"+taskID+"/events", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), "real answer")
	assert.Contains(t, w.Body.String(), `"state":"completed"`)
}

func TestAgentTaskOverdueDeadlineIsEnforcedOnReadPaths(t *testing.T) {
	srv, _, _, tokenA, _ := newAgentTaskTestEnv(t)
	taskID := "task-overdue-read"
	_, created, err := srv.store.AgentTask().CreateTask(context.Background(), store.CreateAgentTaskRequest{
		ID: taskID, UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-overdue", RequestDigest: "digest-overdue", Role: store.AgentTaskRoleAssistant,
		ModelID: "model-user-a", InputJSON: `{"message":"hello"}`,
		Deadline: time.Now().Add(-time.Minute).UTC(),
	})
	require.NoError(t, err)
	require.True(t, created)
	_, err = srv.store.AgentTask().MarkRunning(context.Background(), taskID)
	require.NoError(t, err)

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/agent/session", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var session map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &session))
	tasks, _ := session["tasks"].([]any)
	require.Len(t, tasks, 1)
	assert.Equal(t, store.AgentTaskInterrupted, tasks[0].(map[string]any)["state"],
		"the session read path must not report an overdue task as running")

	w = performWorkspaceRequest(srv, http.MethodGet, "/api/agent/tasks/"+taskID+"/events", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var view map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &view))
	assert.Equal(t, store.AgentTaskInterrupted, view["state"])
	snapshot, ok := view["snapshot"].(map[string]any)
	require.True(t, ok, "body: %s", w.Body.String())
	assert.Equal(t, store.AgentTaskReasonDeadline, snapshot["terminal_reason"])
}

func TestAgentTaskConcurrentTasksKeepTheirOwnModel(t *testing.T) {
	srv, _, h, tokenA, tokenB := newAgentTaskTestEnv(t)
	createGateModel(t, srv, "user-a", "model-user-a-2", "openai", true, "sk-a2", "https://model-a2.invalid/v1")
	fake := newFakeTaskSubmitter()
	h.SetTaskSubmitter(fake)

	_, first := postAgentTask(t, srv, tokenA, taskCreateBody("req-m1", "模型一", "model-user-a", 0))
	_, second := postAgentTask(t, srv, tokenA, taskCreateBody("req-m2", "模型二", "model-user-a-2", 0))
	_, other := postAgentTask(t, srv, tokenB, taskCreateBody("req-m3", "用户B", "model-user-b", 0))
	firstID, _ := first["task_id"].(string)
	secondID, _ := second["task_id"].(string)
	otherID, _ := other["task_id"].(string)
	require.NotEmpty(t, firstID)
	require.NotEmpty(t, secondID)
	require.NotEmpty(t, otherID)

	seen := map[string]string{}
	for i := 0; i < 3; i++ {
		select {
		case req := <-fake.submittedCh:
			var input map[string]any
			require.NoError(t, json.Unmarshal(req.Input, &input))
			seen[req.TaskID], _ = input["model_id"].(string)
		case <-time.After(10 * time.Second):
			t.Fatal("runner did not submit all tasks")
		}
	}
	assert.Equal(t, "model-user-a", seen[firstID])
	assert.Equal(t, "model-user-a-2", seen[secondID])
	assert.Equal(t, "model-user-b", seen[otherID])

	// A foreign model is rejected and never becomes a blind fallback.
	w, _ := postAgentTask(t, srv, tokenA, taskCreateBody("req-bad", "偷模型", "model-user-b", 0))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code, "body: %s", w.Body.String())
}

func TestAgentTaskFocusIsDroppedAndLogged(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "trader-a1", UserID: "user-a", Name: "Alpha", AIModelID: "model-user-a",
		ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
	}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "trader-b1", UserID: "user-b", Name: "Beta", AIModelID: "model-user-b",
		ExchangeID: "ex-user-b", StrategyID: "strat-user-b",
	}))
	var logs bytes.Buffer
	ag := agent.New(srv.traderManager, srv.store, agent.DefaultConfig(), slog.New(slog.NewTextHandler(&logs, nil)))
	h := agent.NewWebHandler(ag, slog.New(slog.NewTextHandler(&logs, nil)))
	srv.RegisterAgentHandler(h)

	body := taskCreateBody("req-focus", "分析一下当前交易员", "model-user-a", 0)
	body["workspace_context"] = map[string]any{
		"view_mode": "trader", "trader_id": "trader-b1", "trader_name": "Forged",
		"strategy_id": "strat-user-b", "active_symbol": "not a symbol!!",
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/tasks", tokenA, string(raw))
	require.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())
	var created map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	taskID, _ := created["task_id"].(string)
	task, err := srv.store.AgentTask().GetTask(context.Background(), taskID)
	require.NoError(t, err)
	assert.NotContains(t, task.WorkspaceFocusJSON, "trader-b1", "an invalid trader focus is dropped")
	assert.NotContains(t, task.WorkspaceFocusJSON, "strat-user-b", "an invalid strategy focus is dropped")
	assert.NotContains(t, task.WorkspaceFocusJSON, "not a symbol", "an invalid symbol focus is dropped")
	assert.Contains(t, task.WorkspaceFocusJSON, "view_mode", "a valid view mode survives")
	assert.Contains(t, logs.String(), "workspace focus dropped")
	assert.Contains(t, logs.String(), "trader_id")
	assert.Contains(t, logs.String(), "active_symbol")

	// A valid owned focus is kept and the prompt keeps the explicit-mention rule.
	body = taskCreateBody("req-focus-valid", "看一下这个交易员", "model-user-a", 0)
	body["workspace_context"] = map[string]any{
		"view_mode": "trader", "trader_id": "trader-a1", "active_symbol": "btcusdt",
	}
	raw, err = json.Marshal(body)
	require.NoError(t, err)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/tasks", tokenA, string(raw))
	require.Equal(t, http.StatusAccepted, w.Code, "body: %s", w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	validID, _ := created["task_id"].(string)
	valid, err := srv.store.AgentTask().GetTask(context.Background(), validID)
	require.NoError(t, err)
	assert.Contains(t, valid.WorkspaceFocusJSON, "trader-a1")
	assert.Contains(t, valid.WorkspaceFocusJSON, "BTCUSDT")
	assert.Contains(t, agent.FormatWorkspaceContextForPrompt("zh", &agent.WorkspaceContext{
		ViewMode: "trader", TraderID: "trader-a1", ActiveSymbol: "BTCUSDT",
	}), "绝不得覆盖")
	assert.Contains(t, agent.FormatWorkspaceContextForPrompt("en", &agent.WorkspaceContext{
		ViewMode: "trader", TraderID: "trader-a1", ActiveSymbol: "BTCUSDT",
	}), "NEVER override")
}

func TestAgentTaskClearWorksWithNoModel(t *testing.T) {
	srv, _, _, tokenA, _ := newAgentTaskTestEnv(t)
	require.NoError(t, srv.store.AIModel().Delete("user-a", "model-user-a"))

	w, decoded := postAgentTask(t, srv, tokenA, map[string]any{
		"request_id": "req-clear-command", "message": "/clear", "lang": "zh", "session_version": 0,
	})
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, true, decoded["cleared"])
	assert.Equal(t, float64(1), decoded["session_version"])

	w = performWorkspaceRequest(srv, http.MethodDelete, "/api/agent/session?session_version=1", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var cleared map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cleared))
	assert.Equal(t, float64(2), cleared["session_version"])

	// A conversational create without a model still fails; only clear bypasses it.
	w, decoded = postAgentTask(t, srv, tokenA, map[string]any{
		"request_id": "req-no-model", "message": "你好", "lang": "zh", "session_version": 2,
	})
	assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	assert.Equal(t, "MODEL_NOT_CONFIGURED", decoded["code"])
}

func TestAgentTaskSessionAndEventsReadModels(t *testing.T) {
	srv, _, _, tokenA, _ := newAgentTaskTestEnv(t)
	w := performWorkspaceRequest(srv, http.MethodGet, "/api/agent/session", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	var session map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &session))
	assert.Equal(t, float64(0), session["session_version"])

	_, created := postAgentTask(t, srv, tokenA, taskCreateBody("req-read", "读我", "model-user-a", 0))
	taskID, _ := created["task_id"].(string)
	w = performWorkspaceRequest(srv, http.MethodGet, "/api/agent/session", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &session))
	tasks, _ := session["tasks"].([]any)
	require.Len(t, tasks, 1)

	w = performWorkspaceRequest(srv, http.MethodGet, "/api/agent/tasks/"+taskID+"/events?after=999", tokenA, "")
	assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	w = performWorkspaceRequest(srv, http.MethodGet, "/api/agent/tasks/"+taskID+"/events?after=-1", tokenA, "")
	assert.Equal(t, http.StatusBadRequest, w.Code, "body: %s", w.Body.String())
	w = performWorkspaceRequest(srv, http.MethodGet, "/api/agent/tasks/"+taskID+"/events", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	assert.Contains(t, w.Body.String(), `"last_seq":0`)
}
