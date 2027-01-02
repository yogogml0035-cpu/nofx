package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/mcp"
	"nofx/store"
)

func TestT08ReworkHarnessLoopUUIDAndHexCallIDsEndToEndDual(t *testing.T) {
	uuidA := "550e8400-e29b-41d4-a716-446655440000"
	uuidB := "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	hexA := strings.Repeat("0123456789abcdef", 4)
	hexB := strings.Repeat("fedcba9876543210", 4)
	wantIDs := []string{uuidA, uuidB, hexA, hexB}

	t08rcDualRun(t, "rwcallid", func(t *testing.T, dialect string, st *store.Store, _ *Agent) {
		t.Setenv("NOFX_HARNESS_URL", "")
		ag := t08MakeAgentForToolTest(st)
		task := t08CreateRunningWebTask(t, st, "task_rw_ids_"+dialect)

		caller := &t08ToolScriptCaller{steps: []*mcp.LLMResponse{
			{
				FinishReason: "tool_calls", StreamTerminal: true,
				ToolCalls: []mcp.ToolCall{
					{ID: uuidA, Type: "function", Function: mcp.ToolCallFunction{Name: "get_preferences", Arguments: `{}`}},
					{ID: uuidB, Type: "function", Function: mcp.ToolCallFunction{Name: "get_watchlist", Arguments: `{}`}},
					{ID: hexA, Type: "function", Function: mcp.ToolCallFunction{Name: "get_exchange_configs", Arguments: `{}`}},
					{ID: hexB, Type: "function", Function: mcp.ToolCallFunction{Name: "get_model_configs", Arguments: `{}`}},
				},
				Usage: &mcp.UsageDetail{Present: true, PromptTokens: 40, CompletionTokens: 10, TotalTokens: 50},
			},
			{
				Content: "四项查询已完成。", FinishReason: "stop", StreamTerminal: true,
				Usage: &mcp.UsageDetail{Present: true, PromptTokens: 80, CompletionTokens: 12, TotalTokens: 92},
			},
		}}
		hs, err := harness.OpenStore(filepath.Join(t.TempDir(), "h-rw-id.db"))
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
		require.NoError(t, runErr)

		hTask, err := svc.Status(ctx, task.ID)
		require.NoError(t, err)
		assert.Equal(t, harness.TaskCompleted, hTask.TerminalState, "64-hex/UUID call_id must not cause credential_detected, interrupted or failed terminal; status=%s", hTask.Status)
		assert.Equal(t, harness.TaskCompleted, hTask.Status)

		hEvents, err := hs.PendingEvents(ctx, task.ID, 1, 0)
		require.NoError(t, err)
		for _, ev := range hEvents {
			assert.NotContains(t, string(ev.Payload), "credential_detected", "event %s must not become credential_detected marker due to call_id format", ev.Type)
		}
		grantedCallIDs := map[string]bool{}
		resultCallIDs := map[string]bool{}
		harnessResultStates := map[string]string{}
		termReason := ""
		termState := ""
		for _, ev := range hEvents {
			switch ev.Type {
			case "tool_granted":
				m := map[string]any{}
				require.NoError(t, json.Unmarshal(ev.Payload, &m))
				if cid, ok := m["call_id"].(string); ok {
					grantedCallIDs[cid] = true
				}
			case "tool_result":
				m := map[string]any{}
				require.NoError(t, json.Unmarshal(ev.Payload, &m))
				if cid, ok := m["call_id"].(string); ok {
					resultCallIDs[cid] = true
					if stStr, ok := m["state"].(string); ok {
						harnessResultStates[cid] = stStr
					}
				}
			case harness.EventTerminal:
				m := map[string]any{}
				require.NoError(t, json.Unmarshal(ev.Payload, &m))
				termReason, _ = m["reason"].(string)
				termState, _ = m["state"].(string)
			}
		}
		for _, id := range wantIDs {
			assert.True(t, grantedCallIDs[id], "Harness tool_granted event must preserve exact call_id %s", id)
			assert.True(t, resultCallIDs[id], "Harness tool_result event must preserve exact call_id %s", id)
		}
		assert.Equal(t, "completed", termState, "terminal state must be completed, not credential_detected/interrupted; reason=%s", termReason)

		reqs := caller.recorded()
		require.Len(t, reqs, 2, "model called twice with both rounds completed")
		modelToolMsgIDs := map[string]bool{}
		for _, m := range reqs[1].Messages {
			if m.Role == "tool" {
				modelToolMsgIDs[m.ToolCallID] = true
				assert.NotContains(t, m.Content, "credential_detected")
			}
		}
		for _, id := range wantIDs {
			assert.True(t, modelToolMsgIDs[id], "model round-2 tool message must carry native ToolCallID %s verbatim", id)
		}

		runner := NewTaskRunner(st, st.AgentTask(), slog.Default())
		runner.agent = ag
		bridge := &t08ToolPollBridge{hs: hs, includeTerminal: false, skipAck: true}
		runner.SetSubmitter(bridge)
		runner.pollHarnessEvents(ctx)
		rows1, err := st.AgentTask().ListTaskEvents(ctx, "user-a", store.AgentTaskChannelWeb, task.ID, 0, 200)
		require.NoError(t, err)
		runner.pollHarnessEvents(ctx)
		rows2, err := st.AgentTask().ListTaskEvents(ctx, "user-a", store.AgentTaskChannelWeb, task.ID, 0, 200)
		require.NoError(t, err)
		assert.Len(t, rows2, len(rows1), "poller replay must not duplicate event rows")

		wh := NewWebHandler(ag, slog.Default())
		liveToolResults := map[string]map[string]any{}
		for _, r := range rows2 {
			if r.Type != "tool_result" {
				continue
			}
			pm := map[string]any{}
			require.NoError(t, json.Unmarshal([]byte(r.Payload), &pm))
			cid, _ := pm["call_id"].(string)
			liveToolResults[cid] = pm
		}
		sseCtx, cancelSSE := context.WithTimeout(WithStoreUserID(context.Background(), "user-a"), 300*time.Millisecond)
		defer cancelSSE()
		sseReq := httptest.NewRequest(http.MethodGet, "/api/agent/tasks/"+task.ID+"/events", nil).WithContext(sseCtx)
		sseReq.Header.Set("Accept", "text/event-stream")
		sseRec := httptest.NewRecorder()
		wh.HandleGetTaskEvents(sseRec, sseReq)
		require.Equal(t, http.StatusOK, sseRec.Code)
		sseToolIDs := map[string]bool{}
		for _, line := range strings.Split(sseRec.Body.String(), "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			frame := map[string]any{}
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &frame) != nil || frame["type"] != "tool_result" {
				continue
			}
			ps, _ := frame["payload"].(string)
			pm := map[string]any{}
			if json.Unmarshal([]byte(ps), &pm) == nil {
				if cid, ok := pm["call_id"].(string); ok && cid != "" {
					sseToolIDs[cid] = true
				}
			}
		}
		for _, id := range wantIDs {
			assert.Contains(t, liveToolResults, id, "persisted live tool_result must carry exact call_id %s", id)
			assert.True(t, sseToolIDs[id], "SSE tool_result frame must carry exact call_id %s", id)
			if tm, ok := liveToolResults[id]; ok {
				assert.Equal(t, harnessResultStates[id], tm["state"], "persisted live tool_result state must match Harness tool_result state for %s", id)
				for _, forbidden := range []string{"args", "result", "name", "ok"} {
					assert.NotContains(t, tm, forbidden)
				}
			}
		}
		assert.Equal(t, "completed", harnessResultStates[uuidA], "get_preferences with %q must succeed cleanly", uuidA)
		assert.NotEqual(t, "unknown", harnessResultStates[hexA])
		assert.NotEqual(t, "unknown", harnessResultStates[hexB])

		bridge.includeTerminal = true
		bridge.skipAck = false
		runner.pollHarnessEvents(ctx)
		terminalTask, err := st.AgentTask().GetTask(ctx, task.ID)
		require.NoError(t, err)
		assert.Equal(t, store.AgentTaskCompleted, terminalTask.Status)
		require.NotEmpty(t, terminalTask.SnapshotJSON)
		var snap store.AgentTaskSnapshot
		require.NoError(t, json.Unmarshal([]byte(terminalTask.SnapshotJSON), &snap))
		snapIDs := make([]string, 0, len(snap.Tools))
		snapByID := map[string]store.AgentTaskSnapshotTool{}
		for _, tl := range snap.Tools {
			snapIDs = append(snapIDs, tl.CallID)
			snapByID[tl.CallID] = tl
		}
		t.Logf("terminal snapshot tool call_ids (%s): %v", dialect, snapIDs)
		assert.ElementsMatch(t, wantIDs, snapIDs, "compressed v2 snapshot must contain each exact UUID and 64-hex call_id once")
		for _, id := range wantIDs {
			assert.Equal(t, harnessResultStates[id], snapByID[id].State, "compressed snapshot state must match Harness/live state for %s", id)
		}
	})
}
