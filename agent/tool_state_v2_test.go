package agent

import (
	"context"
	"encoding/json"
	"errors"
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

	"nofx/harness"
	"nofx/mcp"
	"nofx/store"
)

type t08ToolScriptCaller struct {
	mu    sync.Mutex
	reqs  []*mcp.Request
	steps []*mcp.LLMResponse
}

func (c *t08ToolScriptCaller) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	clone := *req
	clone.Messages = append([]mcp.Message(nil), req.Messages...)
	c.reqs = append(c.reqs, &clone)
	if len(c.steps) == 0 {
		return &mcp.LLMResponse{Content: "done", FinishReason: "stop", StreamTerminal: true}, nil
	}
	resp := c.steps[0]
	c.steps = c.steps[1:]
	return resp, nil
}

func (c *t08ToolScriptCaller) recorded() []*mcp.Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*mcp.Request, len(c.reqs))
	copy(out, c.reqs)
	return out
}

type t08ToolBackendBridge struct {
	ag *Agent
}

func (b *t08ToolBackendBridge) ExecuteTool(ctx context.Context, role harness.TaskRole, req harness.ToolRequest) (harness.ToolResult, error) {
	return b.ag.ExecuteHarnessAssistantTool(ctx, req)
}

func (b *t08ToolBackendBridge) IssueCredential(ctx context.Context, role harness.TaskRole, req harness.CredentialRequest) (harness.Credential, error) {
	return harness.Credential{}, errors.New("credential issue not expected with pinned caller")
}

func (b *t08ToolBackendBridge) ReturnEvent(ctx context.Context, role harness.TaskRole, event harness.Event) error {
	return nil
}

type t08ToolPollBridge struct {
	hs              *harness.Store
	includeTerminal bool
	skipAck         bool
}

func (b *t08ToolPollBridge) SubmitTask(ctx context.Context, req harness.AcceptRequest) (harness.Acceptance, error) {
	return harness.Acceptance{}, errors.New("not used")
}

func (b *t08ToolPollBridge) CancelTask(ctx context.Context, req harness.CancelRequest) (harness.CancelResult, error) {
	return harness.CancelResult{}, nil
}

func (b *t08ToolPollBridge) TaskStatus(ctx context.Context, taskID string) (harness.Task, error) {
	return b.hs.GetTask(ctx, taskID)
}

func (b *t08ToolPollBridge) FetchEvents(ctx context.Context, taskID string, attempt int, after int64) ([]harness.Event, error) {
	evs, err := b.hs.PendingEvents(ctx, taskID, attempt, 0)
	if err != nil {
		return nil, err
	}
	if b.includeTerminal {
		return evs, nil
	}
	out := make([]harness.Event, 0, len(evs))
	for _, ev := range evs {
		if ev.Type != harness.EventTerminal {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (b *t08ToolPollBridge) AckEvents(ctx context.Context, taskID string, attempt int, seqs []int64) (int64, error) {
	if b.skipAck {
		return 0, nil
	}
	return b.hs.AckEvents(ctx, taskID, attempt, seqs)
}

func t08MakeAgentForToolTest(st *store.Store) *Agent {
	cfg := DefaultConfig()
	cfg.AllowTradeExecution = true
	return New(nil, st, cfg, slog.Default())
}

func t08CreateRunningWebTask(t *testing.T, st *store.Store, id string) store.AgentTask {
	t.Helper()
	ctx := context.Background()
	gen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", store.AgentTaskChannelWeb)
	require.NoError(t, err)
	task, created, err := st.AgentTask().CreateTask(ctx, store.CreateAgentTaskRequest{
		ID: id, UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: gen,
		RequestID: "req-" + id, RequestDigest: "digest-" + id, Role: store.AgentTaskRoleAssistant,
		ModelID: "model-user-a", InputJSON: `{"message":"查一下偏好并核对状态","lang":"zh"}`,
		Deadline: time.Now().Add(5 * time.Minute).UTC(),
	})
	require.NoError(t, err)
	require.True(t, created)
	_, err = st.AgentTask().MarkRunning(ctx, task.ID)
	require.NoError(t, err)
	got, err := st.AgentTask().GetTask(ctx, task.ID)
	require.NoError(t, err)
	return got
}

func TestT08ExecuteHarnessAssistantToolBusinessErrorMapsOKFalseAndScrubs(t *testing.T) {
	t08rcDualRun(t, "cbiz", func(t *testing.T, dialect string, st *store.Store, _ *Agent) {
		ag := t08MakeAgentForToolTest(st)
		task := t08CreateRunningWebTask(t, st, "task-tool-cbiz-"+dialect)
		hex64 := strings.Repeat("b", 64)
		badArgs, err := json.Marshal(map[string]any{"action": "denied " + hex64})
		require.NoError(t, err)
		rawUnscrubbed := `{"error":"invalid action: denied ` + hex64 + `"}`
		require.True(t, harness.ScanToolResultJSON(rawUnscrubbed).Detected, "control: raw unredacted error string would trip Harness credential detector")

		res, err := ag.ExecuteHarnessAssistantTool(context.Background(), harness.ToolRequest{
			TaskID: task.ID, Attempt: 1, CallID: "c_bad", Name: "execute_trade", Params: badArgs,
		})
		require.NoError(t, err)
		assert.False(t, res.OK, "business rejection JSON {\"error\":...} must map to ToolResult.OK=false (%s)", dialect)
		assert.Empty(t, res.Error, "business rejection uses Payload with OK=false, not transport Error")
		m := map[string]any{}
		require.NoError(t, json.Unmarshal(res.Payload, &m))
		assert.Contains(t, m, "error")
		assert.NotContains(t, string(res.Payload), hex64, "credential-shaped hex fragment must be redacted before Harness scan")
		assert.False(t, harness.ScanToolResultJSON(string(res.Payload)).Detected, "scrubbed tool payload must pass ScanToolResultJSON (no credential_detected abort)")

		okRes, err := ag.ExecuteHarnessAssistantTool(context.Background(), harness.ToolRequest{
			TaskID: task.ID, Attempt: 1, CallID: "c_ok", Name: "get_preferences", Params: json.RawMessage(`{}`),
		})
		require.NoError(t, err)
		assert.True(t, okRes.OK, "normal read tool stays OK=true")
		okMap := map[string]any{}
		require.NoError(t, json.Unmarshal(okRes.Payload, &okMap))
		_, hasErr := okMap["error"]
		assert.False(t, hasErr, "success tool result must not carry error key")
	})
}

func TestT08RealHarnessLoopToolFailedLiveSSEAndV2Snapshot(t *testing.T) {
	t08rcDualRun(t, "hloop", func(t *testing.T, dialect string, st *store.Store, _ *Agent) {
		t.Setenv("NOFX_HARNESS_URL", "")
		ag := t08MakeAgentForToolTest(st)
		task := t08CreateRunningWebTask(t, st, "task-tool-loop-"+dialect)
		hex64 := strings.Repeat("c", 64)
		_ = hex64
		badArgs, err := json.Marshal(map[string]any{"action": "denied_action"})
		require.NoError(t, err)

		caller := &t08ToolScriptCaller{steps: []*mcp.LLMResponse{
			{
				FinishReason: "tool_calls", StreamTerminal: true,
				ToolCalls: []mcp.ToolCall{
					{ID: "call_ok", Type: "function", Function: mcp.ToolCallFunction{Name: "get_preferences", Arguments: `{}`}},
					{ID: "call_bad", Type: "function", Function: mcp.ToolCallFunction{Name: "execute_trade", Arguments: string(badArgs)}},
				},
				Usage: &mcp.UsageDetail{Present: true, PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50},
			},
			{
				Content: "已核对偏好；其中一项操作被业务规则拒绝。", FinishReason: "stop", StreamTerminal: true,
				Usage: &mcp.UsageDetail{Present: true, PromptTokens: 80, CompletionTokens: 12, TotalTokens: 92},
			},
		}}
		hs, err := harness.OpenStore(filepath.Join(t.TempDir(), "h-loop.db"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = hs.Close() })
		svc, err := harness.NewService(harness.ServiceConfig{
			Store: hs, Caller: caller, Backend: &t08ToolBackendBridge{ag: ag},
		})
		require.NoError(t, err)

		acceptReq, err := ag.BuildAssistantAcceptRequest(task)
		require.NoError(t, err)
		_, err = svc.Accept(context.Background(), acceptReq)
		require.NoError(t, err)
		var envelope harness.AssistantTaskInput
		require.NoError(t, json.Unmarshal(acceptReq.Input, &envelope))

		ctx := context.Background()
		runErr := svc.RunTask(ctx, task.ID, 1, harness.TaskRunConfig{
			Messages: envelope.Messages, Tools: envelope.Tools, ToolChoice: "auto", Lang: "zh",
		})
		require.NoError(t, runErr, "business tool failure must not abort Harness task")

		hTask, err := svc.Status(ctx, task.ID)
		require.NoError(t, err)
		assert.Equal(t, harness.TaskCompleted, hTask.TerminalState, "RoleAssistant non-strict tool failure finishes answer normally")
		assert.Equal(t, harness.TaskCompleted, hTask.Status)

		reqs := caller.recorded()
		require.Len(t, reqs, 2, "model called exactly twice (tool round + final answer), never aborted by credential scan")
		toolMsgs := map[string]string{}
		for _, m := range reqs[1].Messages {
			if m.Role == "tool" {
				toolMsgs[m.ToolCallID] = m.Content
			}
		}
		require.Contains(t, toolMsgs, "call_ok")
		require.Contains(t, toolMsgs, "call_bad", "model received business failure tool result")
		assert.Contains(t, toolMsgs["call_bad"], "denied_action", "model receives business error reason text in tool message")
		assert.NotContains(t, toolMsgs["call_bad"], "credential_detected")

		// Harness local events must also carry accurate state for tool_result.
		hEvents, err := hs.PendingEvents(ctx, task.ID, 1, 0)
		require.NoError(t, err)
		foundHarnessBad := false
		for _, ev := range hEvents {
			if ev.Type == "tool_result" {
				m := map[string]any{}
				require.NoError(t, json.Unmarshal(ev.Payload, &m))
				if m["call_id"] == "call_bad" {
					foundHarnessBad = true
					assert.Equal(t, "failed", m["state"], "harness tool_result event state for failed tool must be failed")
				}
			}
		}
		assert.True(t, foundHarnessBad, "Harness store has call_bad tool_result event")

		// Poll non-terminal events into backend store (replay without ack must not duplicate).
		runner := NewTaskRunner(st, st.AgentTask(), slog.Default())
		runner.agent = ag
		bridge := &t08ToolPollBridge{hs: hs, includeTerminal: false, skipAck: true}
		runner.SetSubmitter(bridge)
		runner.pollHarnessEvents(ctx)
		rows1, err := st.AgentTask().ListTaskEvents(ctx, "user-a", store.AgentTaskChannelWeb, task.ID, 0, 100)
		require.NoError(t, err)
		t1, err := st.AgentTask().GetTask(ctx, task.ID)
		require.NoError(t, err)
		runner.pollHarnessEvents(ctx)
		rows2, err := st.AgentTask().ListTaskEvents(ctx, "user-a", store.AgentTaskChannelWeb, task.ID, 0, 100)
		require.NoError(t, err)
		t2, err := st.AgentTask().GetTask(ctx, task.ID)
		require.NoError(t, err)
		assert.Len(t, rows2, len(rows1), "poller replay must not insert duplicate event rows")
		assert.Equal(t, t1.LastSeq, t2.LastSeq, "poller replay must not increase last_seq")
		assert.Equal(t, t1.EventCount, t2.EventCount, "poller replay must not increase event_count")

		// Live SSE on running task must show failed tool state and v2-only fields.
		wh := NewWebHandler(ag, slog.Default())
		sseCtx, cancelSSE := context.WithTimeout(WithStoreUserID(context.Background(), "user-a"), 450*time.Millisecond)
		defer cancelSSE()
		sseReq := httptest.NewRequest(http.MethodGet, "/api/agent/tasks/"+task.ID+"/events", nil).WithContext(sseCtx)
		sseReq.Header.Set("Accept", "text/event-stream")
		sseRec := httptest.NewRecorder()
		wh.HandleGetTaskEvents(sseRec, sseReq)
		require.Equal(t, http.StatusOK, sseRec.Code)

		liveToolResults := map[string]map[string]any{}
		for _, line := range strings.Split(sseRec.Body.String(), "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			frame := map[string]any{}
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &frame) != nil {
				continue
			}
			if frame["type"] != "tool_result" {
				continue
			}
			ps, _ := frame["payload"].(string)
			pm := map[string]any{}
			if json.Unmarshal([]byte(ps), &pm) == nil {
				if cid, ok := pm["call_id"].(string); ok {
					liveToolResults[cid] = pm
				}
			}
		}
		require.Contains(t, liveToolResults, "call_bad", "live SSE emitted tool_result frame for call_bad; body=%s", sseRec.Body.String())
		require.Contains(t, liveToolResults, "call_ok", "live SSE emitted tool_result frame for call_ok")
		assert.Equal(t, "failed", liveToolResults["call_bad"]["state"], "live SSE tool_result state must be failed for business rejection")
		assert.Equal(t, "completed", liveToolResults["call_ok"]["state"])
		for cid, tm := range liveToolResults {
			assert.NotEmpty(t, tm["kind"], "live tool item %s carries kind", cid)
			for _, forbidden := range []string{"name", "args", "result", "ok"} {
				assert.NotContains(t, tm, forbidden, "live tool item %s must not carry raw %s", cid, forbidden)
			}
		}

		// Now deliver terminal event through poller -> real compression into snapshot_json.
		bridge.includeTerminal = true
		bridge.skipAck = false
		runner.pollHarnessEvents(ctx)
		terminalTask, err := st.AgentTask().GetTask(ctx, task.ID)
		require.NoError(t, err)
		assert.Equal(t, store.AgentTaskCompleted, terminalTask.Status, "backend task commits completed via poller")
		require.NotEmpty(t, terminalTask.SnapshotJSON, "terminal event compresses snapshot")

		sm := map[string]any{}
		require.NoError(t, json.Unmarshal([]byte(terminalTask.SnapshotJSON), &sm))
		assert.Contains(t, sm, "proposals")
		assert.NotNil(t, sm["proposals"])
		sTools, ok := sm["tools"].([]any)
		require.True(t, ok, "v2 snapshot tools array: %s", terminalTask.SnapshotJSON)
		sByCall := map[string]map[string]any{}
		for _, item := range sTools {
			tm := item.(map[string]any)
			sByCall[tm["call_id"].(string)] = tm
		}
		require.Len(t, sByCall, 2, "two tool progress entries deduped by distinct call_id")
		assert.Equal(t, "failed", sByCall["call_bad"]["state"], "compressed v2 snapshot marks business rejection failed")
		assert.Equal(t, "completed", sByCall["call_ok"]["state"])
		for _, tm := range sByCall {
			assert.NotEmpty(t, tm["kind"])
			assert.NotContains(t, tm, "name")
			assert.NotContains(t, tm, "ok")
		}
		assert.Contains(t, sm["text"], "已核对偏好")

		// Reload from GET /api/agent/tasks/:id/events JSON must show identical v2 tool states.
		jsonReq := httptest.NewRequest(http.MethodGet, "/api/agent/tasks/"+task.ID+"/events?after=0", nil).WithContext(WithStoreUserID(ctx, "user-a"))
		jsonRec := httptest.NewRecorder()
		wh.HandleGetTaskEvents(jsonRec, jsonReq)
		require.Equal(t, http.StatusOK, jsonRec.Code, jsonRec.Body.String())
		bodyMap := map[string]any{}
		require.NoError(t, json.Unmarshal(jsonRec.Body.Bytes(), &bodyMap))
		snapMap := bodyMap["snapshot"].(map[string]any)
		jTools := snapMap["tools"].([]any)
		jByCall := map[string]map[string]any{}
		for _, item := range jTools {
			tm := item.(map[string]any)
			jByCall[tm["call_id"].(string)] = tm
		}
		require.Len(t, jByCall, 2)
		assert.Equal(t, "failed", jByCall["call_bad"]["state"], "session/event reload preserves failed tool state")
		assert.Equal(t, "completed", jByCall["call_ok"]["state"])
	})
}

func TestT08ReadEventsCorruptSnapshotReturnsNon2xx(t *testing.T) {
	t08rcDualRun(t, "corruptsnap", func(t *testing.T, dialect string, st *store.Store, _ *Agent) {
		t.Setenv("NOFX_HARNESS_URL", "")
		ag := t08MakeAgentForToolTest(st)
		task := t08CreateRunningWebTask(t, st, "task-corrupt-snap-"+dialect)
		ctx := context.Background()
		_, _, err := st.AgentTask().AppendTaskEvent(ctx, store.AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: 1, Type: "delta", Payload: `{"text":"x"}`,
		})
		require.NoError(t, err)
		require.NoError(t, st.GormDB().Exec(`UPDATE agent_tasks SET snapshot_json = ?, snapshot_seq = 1 WHERE id = ?`, `{corrupt-snapshot-json`, task.ID).Error)

		wh := NewWebHandler(ag, slog.Default())
		req := httptest.NewRequest(http.MethodGet, "/api/agent/tasks/"+task.ID+"/events?after=0", nil).WithContext(WithStoreUserID(ctx, "user-a"))
		rec := httptest.NewRecorder()
		wh.HandleGetTaskEvents(rec, req)
		assert.GreaterOrEqual(t, rec.Code, 400, "corrupt snapshot_json must surface non-2xx instead of silently dropping snapshot: %s", rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "corrupt-snapshot-json")
		body := map[string]any{}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.NotEmpty(t, body["code"])
		assert.Contains(t, body, "params")
	})
}
