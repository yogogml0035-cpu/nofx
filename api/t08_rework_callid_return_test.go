package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/harness"
	"nofx/store"
)

func TestT08ReworkReturnEventSinkAndHTTPPreserveCallIDDual(t *testing.T) {
	uuidA := "550e8400-e29b-41d4-a716-446655440000"
	hexA := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	dialects := []string{"sqlite"}
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		dialects = append(dialects, "postgres")
	}
	for _, d := range dialects {
		t.Run(d, func(t *testing.T) {
			var st *store.Store
			if d == "postgres" {
				st = t08evOpenPG(t, "rwret")
			} else {
				var err error
				st, err = store.New(filepath.Join(t.TempDir(), "rwret.db"))
				require.NoError(t, err)
			}
			t.Cleanup(func() { _ = st.Close() })
			ctx := context.Background()
			taskID := "task_rw_ret_" + d
			_, _, err := st.AgentTask().CreateTask(ctx, store.CreateAgentTaskRequest{
				ID: taskID, UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
				RequestID: "req-" + taskID, RequestDigest: "dig-" + taskID, Role: store.AgentTaskRoleAssistant,
				InputJSON: `{"message":"hi"}`, Deadline: time.Now().Add(5 * time.Minute).UTC(),
			})
			require.NoError(t, err)
			_, err = st.AgentTask().MarkRunning(ctx, taskID)
			require.NoError(t, err)

			sink := &agentTaskEventSink{tasks: st.AgentTask()}
			rawUUID := fmt.Sprintf(`{"call_id":%q,"name":"get_positions","args":"{\"a\":1}","ok":true,"state":"completed","result":"{\"positions\":[]}"}`, uuidA)
			seq1, err := sink.ReturnEvent(ctx, harness.Event{
				TaskID: taskID, Attempt: 1, Seq: 11, Type: "tool_result", Payload: json.RawMessage(rawUUID),
			})
			require.NoError(t, err)
			assert.Equal(t, int64(1), seq1)

			cfg := newAgentTaskHarnessConfig(st)
			cfg.Identity = fixedIdentity(harness.Identity{Service: harness.ServiceHarness})
			internal := NewHarnessInternalHandler(cfg)
			evHex := harness.Event{
				TaskID: taskID, Attempt: 1, Seq: 12, Type: "tool_result",
				Payload: json.RawMessage(fmt.Sprintf(`{"call_id":%q,"name":"get_balance","args":"{}","ok":true,"state":"completed","result":"{\"total\":1}"}`, hexA)),
			}
			rec := doHarnessJSON(t, internal, http.MethodPost, "/events",
				harnessEnvelope(harness.MsgEventReturn, taskID, 1, harness.RoleAssistant, evHex))
			require.Equal(t, http.StatusOK, rec.Code, "HandleEventReturn status: %s", rec.Body.String())

			rows, err := st.AgentTask().ListTaskEvents(ctx, "user-a", store.AgentTaskChannelWeb, taskID, 0, 50)
			require.NoError(t, err)
			require.Len(t, rows, 2)
			gotIDs := []string{}
			for _, r := range rows {
				assert.Equal(t, int64(len(r.Payload)), r.SizeBytes)
				pm := map[string]any{}
				require.NoError(t, json.Unmarshal([]byte(r.Payload), &pm))
				gotIDs = append(gotIDs, fmt.Sprint(pm["call_id"]))
				for _, k := range []string{"name", "args", "result", "ok"} {
					assert.NotContains(t, pm, k)
				}
			}
			assert.Equal(t, []string{uuidA, hexA}, gotIDs, "both ReturnEvent sink and HTTP route must persist call_id verbatim")

			task, err := st.AgentTask().GetTask(ctx, taskID)
			require.NoError(t, err)
			snap := store.CompressAgentTaskEvents(task, rows, store.AgentTaskCompleted, "completed")
			require.Len(t, snap.Tools, 2)
			assert.ElementsMatch(t, []string{uuidA, hexA}, []string{snap.Tools[0].CallID, snap.Tools[1].CallID})
		})
	}
}
