package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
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
)

func t08tePGCfg(dbName string) DBConfig {
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	if port <= 0 {
		port = 5448
	}
	return DBConfig{
		Type: DBTypePostgres, Host: os.Getenv("NOFX_TEST_PG_HOST"), Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: dbName, SSLMode: "disable",
	}
}

func t08teOpenPG(t *testing.T, label string) *Store {
	t.Helper()
	adminCfg := t08tePGCfg(os.Getenv("NOFX_TEST_PG_DB"))
	dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable",
		adminCfg.Host, adminCfg.Port, adminCfg.User, adminCfg.Password, adminCfg.DBName)
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	name := "t08te_" + label + "_" + hex.EncodeToString(b)
	require.NoError(t, admin.Exec(`CREATE DATABASE "`+name+`"`).Error)
	st, err := NewWithConfig(t08tePGCfg(name))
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

func t08teDual(t *testing.T, label string, fn func(t *testing.T, dialect string, st *Store)) {
	t.Helper()
	dialects := []string{"sqlite"}
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		dialects = append(dialects, "postgres")
	}
	for _, d := range dialects {
		t.Run(d, func(t *testing.T) {
			var st *Store
			if d == "postgres" {
				st = t08teOpenPG(t, label)
			} else {
				var err error
				st, err = New(filepath.Join(t.TempDir(), "te.db"))
				require.NoError(t, err)
				t.Cleanup(func() { _ = st.Close() })
			}
			fn(t, d, st)
		})
	}
}

func t08teNewTask(t *testing.T, st *Store, id string) AgentTask {
	t.Helper()
	ctx := context.Background()
	task, created, err := st.AgentTask().CreateTask(ctx, CreateAgentTaskRequest{
		ID: id, UserID: "user-a", Channel: AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-" + id, RequestDigest: "digest-" + id, Role: AgentTaskRoleAssistant,
		InputJSON: `{"message":"hi","lang":"zh"}`, Deadline: time.Now().Add(5 * time.Minute).UTC(),
	})
	require.NoError(t, err)
	require.True(t, created)
	_, err = st.AgentTask().MarkRunning(ctx, task.ID)
	require.NoError(t, err)
	got, err := st.AgentTask().GetTask(ctx, task.ID)
	require.NoError(t, err)
	return got
}

func t08teMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	m := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(raw), &m), "raw=%s", raw)
	return m
}

func t08teAssertToolPayloadClean(t *testing.T, m map[string]any) {
	t.Helper()
	for _, forbidden := range []string{"name", "args", "result", "ok", "reason", "duration_ms", "error", "account_key"} {
		assert.NotContains(t, m, forbidden, "tool event payload must not expose %q: %v", forbidden, m)
	}
	state, _ := m["state"].(string)
	assert.Contains(t, []string{"running", "completed", "failed", "unknown", "pending_confirmation"}, state, "valid explicit tool state required")
	kind, _ := m["kind"].(string)
	assert.NotEmpty(t, kind, "tool kind required")
}

func TestT08ToolEventAppendNormalizesAndSizeAndDedup(t *testing.T) {
	t08teDual(t, "append", func(t *testing.T, dialect string, st *Store) {
		ctx := context.Background()
		task := t08teNewTask(t, st, "task-te-1")
		hex64 := strings.Repeat("f", 64)
		rawResult := `{"call_id":"c1","name":"get_decisions","args":"{\"path\":\"/srv/t08-private/secret\"}","state":"completed","ok":true,"result":"{\"error\":\"denied detail\",\"account_key\":\"` + hex64 + `\"}"}`

		ev, dup, err := st.AgentTask().AppendTaskEvent(ctx, AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: 11, Type: "tool_result", Payload: rawResult,
		})
		require.NoError(t, err)
		assert.False(t, dup)
		m := t08teMap(t, ev.Payload)
		t08teAssertToolPayloadClean(t, m)
		assert.Equal(t, "failed", m["state"], "OK:true with business error JSON must be failed (%s)", dialect)
		assert.Equal(t, "decisions", m["kind"])
		assert.Equal(t, "c1", m["call_id"])
		assert.Equal(t, int64(len(ev.Payload)), ev.SizeBytes, "size_bytes must reflect sanitized stored bytes")
		assert.NotContains(t, ev.Payload, hex64)
		assert.NotContains(t, ev.Payload, "/srv/t08-private")

		beforeTask, err := st.AgentTask().GetTask(ctx, task.ID)
		require.NoError(t, err)
		// Exact replay on (task_id, attempt, source_seq) is a no-op for seq/count/bytes.
		_, dup2, err := st.AgentTask().AppendTaskEvent(ctx, AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: 11, Type: "tool_result", Payload: rawResult,
		})
		require.NoError(t, err)
		assert.True(t, dup2, "same source_seq replay must be marked duplicate")
		afterTask, err := st.AgentTask().GetTask(ctx, task.ID)
		require.NoError(t, err)
		assert.Equal(t, beforeTask.LastSeq, afterTask.LastSeq)
		assert.Equal(t, beforeTask.EventCount, afterTask.EventCount)
		assert.Equal(t, beforeTask.EventBytes, afterTask.EventBytes, "duplicate replay must not double-count event_bytes")

		_, _, err = st.AgentTask().AppendTaskEvent(ctx, AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: 12, Type: "tool_granted", Payload: `{"call_id":"c1","name":"get_decisions"}`,
		})
		require.NoError(t, err)
		_, _, err = st.AgentTask().AppendTaskEvent(ctx, AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: 13, Type: "tool_result",
			Payload: `{"call_id":"c_ok","name":"get_balance","ok":true,"result":"{\"total_equity\":100}"}`,
		})
		require.NoError(t, err)
		_, _, err = st.AgentTask().AppendTaskEvent(ctx, AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: 14, Type: "tool_granted", Payload: `{"call_id":"c_ok","name":"get_balance"}`,
		})
		require.NoError(t, err)
		_, _, err = st.AgentTask().AppendTaskEvent(ctx, AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: 15, Type: "tool_result",
			Payload: `{"call_id":"c_pick","name":"get_positions","ok":true,"result":"{\"status\":\"account_clarification_required\",\"requires_account_selection\":true,\"accounts\":[{\"exchange_id\":\"ex-1\",\"exchange\":\"gate\",\"name\":\"Main\",\"account_name\":\"Main\",\"testnet\":false,\"account_key\":\"` + hex64 + `\"}]}"}`,
		})
		require.NoError(t, err)
		_, _, err = st.AgentTask().AppendTaskEvent(ctx, AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: 16, Type: "tool_result",
			Payload: `{"call_id":"c_draft","name":"manage_strategy","ok":true,"result":"{\"status\":\"pending_confirmation\",\"pending_action\":true}"}`,
		})
		require.NoError(t, err)
		_, _, err = st.AgentTask().AppendTaskEvent(ctx, AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: 17, Type: "tool_result", Payload: `{"call_id":"c_orphan","name":"get_kline"}`,
		})
		require.NoError(t, err)
		_, _, err = st.AgentTask().AppendTaskEvent(ctx, AppendAgentTaskEvent{
			TaskID: task.ID, Attempt: 1, SourceSeq: 18, Type: "tool_granted", Payload: `{"call_id":"c_run_left","name":"get_balance"}`,
		})
		require.NoError(t, err)

		rows, err := st.AgentTask().ListTaskEvents(ctx, "user-a", AgentTaskChannelWeb, task.ID, 0, 100)
		require.NoError(t, err)
		var sumBytes int64
		for _, r := range rows {
			sumBytes += r.SizeBytes
			rm := t08teMap(t, r.Payload)
			t08teAssertToolPayloadClean(t, rm)
			assert.Equal(t, r.SizeBytes, int64(len(r.Payload)))
			if r.SourceSeq == 12 {
				assert.Equal(t, "running", rm["state"])
			}
		}
		finalTask, err := st.AgentTask().GetTask(ctx, task.ID)
		require.NoError(t, err)
		assert.Equal(t, sumBytes, finalTask.EventBytes, "agent_tasks.event_bytes equals sum of stored size_bytes")

		snap := CompressAgentTaskEvents(finalTask, rows, AgentTaskCompleted, "completed")
		snapRaw, err := json.Marshal(snap)
		require.NoError(t, err)
		sm := t08teMap(t, string(snapRaw))
		assert.Contains(t, sm, "proposals")
		assert.NotNil(t, sm["proposals"], "snapshot proposals must be non-null array")

		toolsArr, ok := sm["tools"].([]any)
		require.True(t, ok, "snapshot tools array required: %s", string(snapRaw))
		byCall := map[string]map[string]any{}
		for _, item := range toolsArr {
			tm := item.(map[string]any)
			for _, forbidden := range []string{"name", "ok", "args", "result"} {
				assert.NotContains(t, tm, forbidden, "snapshot tool item must not expose %q", forbidden)
			}
			cid, _ := tm["call_id"].(string)
			_, seen := byCall[cid]
			assert.False(t, seen, "duplicate call_id %s in snapshot tools", cid)
			byCall[cid] = tm
		}
		require.Len(t, byCall, 6, "6 distinct call_ids counted once each")
		assert.Equal(t, "failed", byCall["c1"]["state"], "late replayed grant must not overwrite failed result")
		assert.Equal(t, "completed", byCall["c_ok"]["state"], "late grant must not overwrite completed state")
		assert.Equal(t, "completed", byCall["c_pick"]["state"])
		assert.Equal(t, "pending_confirmation", byCall["c_draft"]["state"])
		assert.Equal(t, "unknown", byCall["c_orphan"]["state"], "terminal task must settle leftover running tool to unknown")
		assert.Equal(t, "unknown", byCall["c_run_left"]["state"], "terminal task settles running tool without result to unknown")
		runningSnap := CompressAgentTaskEvents(finalTask, rows, AgentTaskRunning, "")
		rRaw, rErr := json.Marshal(runningSnap)
		require.NoError(t, rErr)
		rTools := t08teMap(t, string(rRaw))["tools"].([]any)
		for _, item := range rTools {
			tm := item.(map[string]any)
			if tm["call_id"] == "c_run_left" {
				assert.Equal(t, "running", tm["state"], "non-terminal running tool stays running before task terminal")
			}
		}
		choices, ok := byCall["c_pick"]["account_choices"].([]any)
		require.True(t, ok, "account_choices preserved in snapshot tool item: %v", byCall["c_pick"])
		require.Len(t, choices, 1)
		choiceMap := choices[0].(map[string]any)
		assert.Len(t, choiceMap, 5, "account_choices item uses exact 5-field whitelist")
		assert.Equal(t, "ex-1", choiceMap["exchange_id"])
	})
}

func TestT08CompressAgentTaskEventsMergePriorityAndProposals(t *testing.T) {
	task := AgentTask{ID: "task-merge", LastSeq: 6}
	events := []AgentTaskEvent{
		{Seq: 1, Type: "tool_result", Payload: `{"call_id":"a","name":"execute_trade","ok":true,"result":"{\"status\":\"pending_confirmation\",\"pending_action\":true}"}`},
		{Seq: 2, Type: "tool_result", Payload: `{"call_id":"a","name":"execute_trade","ok":true,"result":"{\"error\":\"denied\"}"}`},
		{Seq: 3, Type: "action_proposal", Payload: `{"proposal_id":"prop_1","status":"pending"}`},
		{Seq: 4, Type: "action_proposal", Payload: `{"proposal_id":"prop_1","status":"pending"}`},
		{Seq: 5, Type: "action_proposal", Payload: `{"proposal_id":"prop_2","status":"pending"}`},
		{Seq: 6, Type: "delta", Payload: `{"text":"answer text"}`},
	}
	snap := CompressAgentTaskEvents(task, events, AgentTaskCompleted, "completed")
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	sm := t08teMap(t, string(raw))
	assert.Equal(t, "answer text", sm["text"])
	props, ok := sm["proposals"].([]any)
	require.True(t, ok, "proposals array required: %s", string(raw))
	require.Len(t, props, 2)
	assert.Equal(t, "prop_1", props[0].(map[string]any)["proposal_id"])
	assert.Equal(t, "prop_2", props[1].(map[string]any)["proposal_id"])
	if steps, ok := sm["steps"].([]any); ok {
		for _, s := range steps {
			assert.NotEqual(t, "action_proposal", s.(map[string]any)["type"], "proposal cards belong in proposals, not steps")
		}
	}
	tools := sm["tools"].([]any)
	require.Len(t, tools, 1)
	assert.Equal(t, "pending_confirmation", tools[0].(map[string]any)["state"], "first non-running outcome wins over later replay of same call_id")
}

const t08LegacySnapshotGolden = `{"task_id":"task_comp_1","state":"completed","terminal_reason":"completed","text":"旧正文 保留空格 \n","tools":[{"seq":1,"call_id":"call_ok","name":"get_decisions","ok":true},{"seq":3,"call_id":"call_bad","name":"unknown_legacy_tool_xyz","ok":false},{"seq":5,"call_id":"call_nil","name":"get_balance"}],"prompt_tokens":777,"completion_tokens":88,"event_count":8,"last_seq":8}`

func TestT08LegacySnapshotAndEventMigrationFallback(t *testing.T) {
	t08teDual(t, "legacy", func(t *testing.T, dialect string, st *Store) {
		ctx := context.Background()
		task := t08teNewTask(t, st, "task_comp_1")
		nowMS := time.Now().UnixMilli()
		require.NoError(t, st.ActionProposal().Create(ctx, &ActionProposal{
			ID: "prop_legacy_task", UserID: "user-a", Channel: AgentTaskChannelWeb, SessionGeneration: 0,
			ObjectType: "trader", ObjectID: "tr-1", ActionKind: "trader.start", Status: ProposalStatusConfirmed,
			Options: `[{"key":"confirm"}]`, ExpiresAt: time.Now().Add(time.Hour).UnixMilli(), CreatedAt: nowMS, UpdatedAt: nowMS,
		}))
		require.NoError(t, st.GormDB().Exec(`UPDATE action_proposals SET task_id = ? WHERE id = ?`, task.ID, "prop_legacy_task").Error)
		require.NoError(t, st.GormDB().Exec(
			`UPDATE agent_tasks SET status = ?, terminal_committed_at = ?, snapshot_seq = 8, last_seq = 8, event_count = 8, snapshot_json = ? WHERE id = ?`,
			AgentTaskCompleted, time.Now().UTC(), t08LegacySnapshotGolden, task.ID,
		).Error)

		// Also seed an uncompressed task with dirty legacy tool events (contiguous seq 1..3).
		task2 := t08teNewTask(t, st, "task_uncomp_t08")
		inserts := []string{
			`{"call_id":"u1","name":"get_decisions","args":"{\"q\":\"/srv/t08-x\"}","ok":true,"state":"completed","result":"{\"ok\":true}"}`,
			`{"call_id":"u2","name":"get_balance","args":"{}","ok":true,"state":"completed","result":"{\"error\":\"RAW_ERR_LEAK\",\"account_key\":\"` + strings.Repeat("a", 64) + `\"}"}`,
			`{"call_id":"u3","name":"custom_unknown_tool","args":"{}"}`,
		}
		for i, p := range inserts {
			require.NoError(t, st.GormDB().Exec(
				`INSERT INTO agent_task_events (task_id, seq, attempt, source_seq, type, payload, size_bytes, created_at) VALUES (?, ?, 1, ?, ?, ?, ?, ?)`,
				task2.ID, i+1, i+1, "tool_result", p, len(p), time.Now().UTC(),
			).Error)
		}
		require.NoError(t, st.GormDB().Exec(`UPDATE agent_tasks SET last_seq = 3, event_count = 3 WHERE id = ?`, task2.ID).Error)

		// Re-run migration idempotently after deleting ONLY the T08 marker.
		require.NoError(t, st.GormDB().Exec(`DELETE FROM schema_migrations WHERE id = ?`, "structured_v2_cutover_v1").Error)
		require.NoError(t, st.RunMigrations(), "migration re-run on already-migrated schema must succeed (%s)", dialect)

		var snapJSON string
		require.NoError(t, st.GormDB().Raw(`SELECT snapshot_json FROM agent_tasks WHERE id = ?`, task.ID).Row().Scan(&snapJSON))
		sm := t08teMap(t, snapJSON)
		assert.Equal(t, "旧正文 保留空格 \n", sm["text"], "legacy snapshot text preserved verbatim")
		assert.Equal(t, float64(777), sm["prompt_tokens"])
		assert.Equal(t, float64(88), sm["completion_tokens"])
		assert.Equal(t, float64(8), sm["event_count"], "legacy event_count preserved (not recomputed from 0 rows)")
		assert.Equal(t, float64(8), sm["last_seq"])
		assert.Equal(t, "completed", sm["state"])
		tools, ok := sm["tools"].([]any)
		require.True(t, ok, "v2 tools array in migrated snapshot: %s", snapJSON)
		require.Len(t, tools, 3)
		t0 := tools[0].(map[string]any)
		t1 := tools[1].(map[string]any)
		t2 := tools[2].(map[string]any)
		assert.Equal(t, "decisions", t0["kind"])
		assert.Equal(t, "completed", t0["state"], "legacy OK==true maps to completed")
		assert.Equal(t, "other", t1["kind"], "unknown legacy tool maps to kind other")
		assert.Equal(t, "failed", t1["state"], "legacy OK==false maps to failed")
		assert.Equal(t, "balance", t2["kind"])
		assert.Equal(t, "unknown", t2["state"], "legacy OK==nil maps to unknown (never completed)")
		for _, tm := range []map[string]any{t0, t1, t2} {
			assert.NotContains(t, tm, "name")
			assert.NotContains(t, tm, "ok")
		}
		props, ok := sm["proposals"].([]any)
		require.True(t, ok, "proposals array in migrated snapshot")
		require.Len(t, props, 1)
		assert.Equal(t, "prop_legacy_task", props[0].(map[string]any)["proposal_id"])

		var snapSeq int64
		require.NoError(t, st.GormDB().Raw(`SELECT snapshot_seq FROM agent_tasks WHERE id = ?`, task.ID).Row().Scan(&snapSeq))
		assert.Equal(t, int64(8), snapSeq)

		// Event rows must be converted in place: row count, seqs unchanged, payloads sanitized.
		evs, err := st.AgentTask().ListTaskEvents(ctx, "user-a", AgentTaskChannelWeb, task2.ID, 0, 100)
		require.NoError(t, err)
		require.Len(t, evs, 3, "migration must NOT delete agent_task_events rows")
		for i, ev := range evs {
			assert.Equal(t, int64(i+1), ev.Seq, "seq continuity preserved")
			assert.Equal(t, int64(len(ev.Payload)), ev.SizeBytes)
			m := t08teMap(t, ev.Payload)
			t08teAssertToolPayloadClean(t, m)
		}
		m2 := t08teMap(t, evs[1].Payload)
		assert.Equal(t, "failed", m2["state"], "business error inside legacy result must map to failed")
		assert.Equal(t, "unknown", t08teMap(t, evs[2].Payload)["state"])
	})
}
