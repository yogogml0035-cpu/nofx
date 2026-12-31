package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"nofx/harness"
	"nofx/store"
)

func t08evPGCfg(dbName string) store.DBConfig {
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	if port <= 0 {
		port = 5448
	}
	return store.DBConfig{
		Type: store.DBTypePostgres, Host: os.Getenv("NOFX_TEST_PG_HOST"), Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: dbName, SSLMode: "disable",
	}
}

func t08evOpenPG(t *testing.T, label string) *store.Store {
	t.Helper()
	adminCfg := t08evPGCfg(os.Getenv("NOFX_TEST_PG_DB"))
	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable",
		adminCfg.Host, adminCfg.Port, adminCfg.User, adminCfg.Password, adminCfg.DBName)
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	name := fmt.Sprintf("t08ev_%s_%d", label, time.Now().UnixNano())
	require.NoError(t, admin.Exec(`CREATE DATABASE "`+name+`"`).Error)
	st, err := store.NewWithConfig(t08evPGCfg(name))
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = st.Close()
		_ = admin.Exec(`DROP DATABASE IF EXISTS "` + name + `" WITH (FORCE)`).Error
		if sqlDB, derr := admin.DB(); derr == nil {
			_ = sqlDB.Close()
		}
	})
	return st
}

func TestT08ReturnEventRouteAndSinkSanitizeToolEvents(t *testing.T) {
	dialects := []string{"sqlite"}
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		dialects = append(dialects, "postgres")
	}
	for _, d := range dialects {
		t.Run(d, func(t *testing.T) {
			var st *store.Store
			if d == "postgres" {
				st = t08evOpenPG(t, "ret")
			} else {
				var err error
				st, err = store.New(filepath.Join(t.TempDir(), "ret.db"))
				require.NoError(t, err)
				t.Cleanup(func() { _ = st.Close() })
			}
			ctx := context.Background()
			taskID := "task-ret-v2-" + d
			_, _, err := st.AgentTask().CreateTask(ctx, store.CreateAgentTaskRequest{
				ID: taskID, UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
				RequestID: "req-" + taskID, RequestDigest: "dig-" + taskID, Role: store.AgentTaskRoleAssistant,
				InputJSON: `{"message":"hi"}`, Deadline: time.Now().Add(5 * time.Minute).UTC(),
			})
			require.NoError(t, err)
			_, err = st.AgentTask().MarkRunning(ctx, taskID)
			require.NoError(t, err)

			cfg := newAgentTaskHarnessConfig(st)
			cfg.Identity = fixedIdentity(harness.Identity{Service: harness.ServiceHarness})
			internal := NewHarnessInternalHandler(cfg)

			hex64 := strings.Repeat("e", 64)
			rawToolResult := `{"call_id":"c_ret","name":"get_decisions","args":"{\"file\":\"/srv/t08-host/private.log\"}","ok":true,"state":"completed","result":"{\"error\":\"denied by policy\",\"account_key\":\"` + hex64 + `\"}"}`
			ev1 := harness.Event{
				TaskID: taskID, Attempt: 1, Seq: 1, Type: "tool_result",
				Payload: json.RawMessage(rawToolResult),
			}
			rec := doHarnessJSON(t, internal, http.MethodPost, "/events",
				harnessEnvelope(harness.MsgEventReturn, taskID, 1, harness.RoleAssistant, ev1))
			require.Equal(t, http.StatusOK, rec.Code, "mTLS HandleEventReturn status: %s", rec.Body.String())

			rows, err := st.AgentTask().ListTaskEvents(ctx, "user-a", store.AgentTaskChannelWeb, taskID, 0, 50)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, int64(len(rows[0].Payload)), rows[0].SizeBytes)
			pm := map[string]any{}
			require.NoError(t, json.Unmarshal([]byte(rows[0].Payload), &pm))
			assert.Equal(t, "failed", pm["state"], "HandleEventReturn OK:true + error business JSON must store state=failed")
			assert.Equal(t, "decisions", pm["kind"])
			for _, k := range []string{"name", "args", "result", "ok", "reason"} {
				assert.NotContains(t, pm, k, "ReturnEvent persisted payload must strip %s", k)
			}
			assert.NotContains(t, rows[0].Payload, "/srv/t08-host")
			assert.NotContains(t, rows[0].Payload, "denied by policy")
			assert.NotContains(t, rows[0].Payload, hex64)

			// Exact source_seq replay via HandleEventReturn must not bump last_seq/event_count.
			rec2 := doHarnessJSON(t, internal, http.MethodPost, "/events",
				harnessEnvelope(harness.MsgEventReturn, taskID, 1, harness.RoleAssistant, ev1))
			require.Equal(t, http.StatusOK, rec2.Code)
			gotTask, err := st.AgentTask().GetTask(ctx, taskID)
			require.NoError(t, err)
			assert.Equal(t, int64(1), gotTask.LastSeq, "replay must not increase last_seq")
			assert.Equal(t, 1, gotTask.EventCount, "replay must not increase event_count")
			rows2, err := st.AgentTask().ListTaskEvents(ctx, "user-a", store.AgentTaskChannelWeb, taskID, 0, 50)
			require.NoError(t, err)
			assert.Len(t, rows2, 1)

			// Non-tool events (action_proposal) pass through unchanged for proposal card flow.
			cardPayload := `{"proposal_id":"prop_ret_1","status":"pending","target_name":"Alpha"}`
			evCard := harness.Event{
				TaskID: taskID, Attempt: 1, Seq: 2, Type: "action_proposal",
				Payload: json.RawMessage(cardPayload),
			}
			recCard := doHarnessJSON(t, internal, http.MethodPost, "/events",
				harnessEnvelope(harness.MsgEventReturn, taskID, 1, harness.RoleAssistant, evCard))
			require.Equal(t, http.StatusOK, recCard.Code, recCard.Body.String())
			rows3, err := st.AgentTask().ListTaskEvents(ctx, "user-a", store.AgentTaskChannelWeb, taskID, 0, 50)
			require.NoError(t, err)
			require.Len(t, rows3, 2)
			assert.JSONEq(t, cardPayload, rows3[1].Payload, "action_proposal events are not rewritten by tool normalizer")
		})
	}
}
