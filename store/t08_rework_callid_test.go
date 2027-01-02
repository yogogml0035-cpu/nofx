package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func t08rwCallIDStrings() (string, string, string, string) {
	return "550e8400-e29b-41d4-a716-446655440000",
		"7c9e6679-7425-40de-944b-e07fc1f90ae7",
		"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
}

func TestT08ReworkCallIDNormalizeFormatMatrix(t *testing.T) {
	uuidA, uuidB, hexA, hexB := t08rwCallIDStrings()
	inputs := []string{
		"call_normal_123",
		"call_abc-DEF-789",
		uuidA,
		uuidB,
		hexA,
		hexB,
		"0123456789abcdef0123456789abcdef",
	}
	for _, cid := range inputs {
		t.Run(cid[:min(12, len(cid))], func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{
				"call_id": cid, "name": "get_positions", "ok": true,
				"args":   `{"secret":"must-strip"}`,
				"result": `{"positions":[]}`,
			})
			require.NoError(t, err)
			norm, changed := NormalizeAgentToolEventPayload("tool_result", raw)
			require.True(t, changed)
			require.True(t, json.Valid(norm), "normalized payload must be valid JSON")
			m := map[string]any{}
			require.NoError(t, json.Unmarshal(norm, &m))
			assert.Equal(t, cid, m["call_id"], "correlation call_id must be preserved verbatim, not scrubbed like a display label")
			assert.Equal(t, "positions", m["kind"])
			assert.Equal(t, "completed", m["state"])
			for _, forbidden := range []string{"args", "result", "name", "ok"} {
				assert.NotContains(t, m, forbidden, "v2 payload whitelist must not carry raw %s", forbidden)
			}
		})
	}

	t.Run("non_string_and_corrupt_inputs_produce_valid_fallback_json", func(t *testing.T) {
		for _, badID := range []any{float64(123), true, nil, []any{"x"}, map[string]any{"a": "b"}} {
			raw, err := json.Marshal(map[string]any{"call_id": badID, "kind": "positions", "state": "completed"})
			require.NoError(t, err)
			norm, changed := NormalizeAgentToolEventPayload("tool_result", raw)
			require.True(t, changed)
			require.True(t, json.Valid(norm), "non-string call_id must still yield valid JSON")
			m := map[string]any{}
			require.NoError(t, json.Unmarshal(norm, &m))
			s, isStr := m["call_id"].(string)
			assert.True(t, isStr, "normalized call_id must remain a JSON string, got %T", m["call_id"])
			assert.Equal(t, "", s, "non-string call_id must normalize to empty string")
		}
		norm, changed := NormalizeAgentToolEventPayload("tool_result", []byte(`{broken_json`))
		require.True(t, changed)
		require.True(t, json.Valid(norm), "corrupt JSON input must produce valid fallback JSON")
		m := map[string]any{}
		require.NoError(t, json.Unmarshal(norm, &m))
		assert.Equal(t, "", m["call_id"])
		assert.Equal(t, "unknown", m["state"])

		untouched, changed := NormalizeAgentToolEventPayload("delta", []byte(`{"text":"hi"}`))
		assert.False(t, changed)
		assert.Equal(t, `{"text":"hi"}`, string(untouched))
	})
}

func TestT08ReworkCallIDAppendCompressAndReplayDual(t *testing.T) {
	t08teDual(t, "callid_persist", func(t *testing.T, dialect string, st *Store) {
		ctx := context.Background()
		task := t08teNewTask(t, st, "task_rw_callid_"+dialect)
		uuidA, uuidB, hexA, hexB := t08rwCallIDStrings()

		events := []AppendAgentTaskEvent{
			{TaskID: task.ID, Attempt: 1, SourceSeq: 1, Type: "tool_granted", Payload: fmt.Sprintf(`{"call_id":%q,"name":"get_positions","args":"{\"x\":1}"}`, uuidA)},
			{TaskID: task.ID, Attempt: 1, SourceSeq: 2, Type: "tool_result", Payload: fmt.Sprintf(`{"call_id":%q,"name":"get_positions","ok":true,"result":"{\"positions\":[]}"}`, uuidA)},
			{TaskID: task.ID, Attempt: 1, SourceSeq: 3, Type: "tool_result", Payload: fmt.Sprintf(`{"call_id":%q,"name":"execute_trade","ok":true,"result":"{\"error\":\"denied\"}"}`, uuidB)},
			{TaskID: task.ID, Attempt: 1, SourceSeq: 4, Type: "tool_result", Payload: fmt.Sprintf(`{"call_id":%q,"name":"get_balance","ok":true,"result":"{\"total\":100}"}`, hexA)},
			{TaskID: task.ID, Attempt: 1, SourceSeq: 5, Type: "tool_result", Payload: fmt.Sprintf(`{"call_id":%q,"name":"get_watchlist","ok":true,"result":"{\"symbols\":[]}"}`, hexB)},
			// Replay of uuidA with a new source_seq must not add a new snapshot tool entry.
			{TaskID: task.ID, Attempt: 1, SourceSeq: 6, Type: "tool_result", Payload: fmt.Sprintf(`{"call_id":%q,"name":"get_positions","ok":true,"result":"{\"positions\":[]}"}`, uuidA)},
		}
		for _, ev := range events {
			_, _, err := st.AgentTask().AppendTaskEvent(ctx, ev)
			require.NoError(t, err)
		}
		// Exact (task, attempt, source_seq) resend must be a storage-level no-op.
		_, dup, err := st.AgentTask().AppendTaskEvent(ctx, events[1])
		require.NoError(t, err)
		assert.True(t, dup, "exact source_seq resend must be reported duplicate")

		rows, err := st.AgentTask().ListTaskEvents(ctx, "user-a", AgentTaskChannelWeb, task.ID, 0, 100)
		require.NoError(t, err)
		require.Len(t, rows, len(events), "exact resend must not insert a duplicate event row")

		gotEventCallIDs := []string{}
		for _, r := range rows {
			require.Equal(t, int64(len(r.Payload)), r.SizeBytes, "size_bytes must match normalized payload length")
			m := map[string]any{}
			require.NoError(t, json.Unmarshal([]byte(r.Payload), &m))
			cid, _ := m["call_id"].(string)
			gotEventCallIDs = append(gotEventCallIDs, cid)
			for _, forbidden := range []string{"args", "result", "name", "ok"} {
				assert.NotContains(t, m, forbidden)
			}
		}
		expectedEventIDs := []string{uuidA, uuidA, uuidB, hexA, hexB, uuidA}
		assert.Equal(t, expectedEventIDs, gotEventCallIDs, "DB event call_id values must equal original correlation IDs verbatim")

		snap := CompressAgentTaskEvents(rowsToTaskSnapshotInput(t, st, task.ID), rows, AgentTaskCompleted, "completed")
		byCall := map[string]AgentTaskSnapshotTool{}
		snapIDs := []string{}
		for _, tl := range snap.Tools {
			_, seen := byCall[tl.CallID]
			require.False(t, seen, "snapshot must not contain duplicate call_id %s", tl.CallID)
			byCall[tl.CallID] = tl
			snapIDs = append(snapIDs, tl.CallID)
		}
		assert.Len(t, snap.Tools, 4, "4 distinct call_ids (2 UUID + 2 hex64) must each appear once; replay must not add count")
		assert.ElementsMatch(t, []string{uuidA, uuidB, hexA, hexB}, snapIDs, "snapshot tools must carry exact UUID and 64-hex call_ids")
		assert.Equal(t, "completed", byCall[uuidA].State)
		assert.Equal(t, "failed", byCall[uuidB].State)
		assert.Equal(t, "completed", byCall[hexA].State)
		assert.Equal(t, "completed", byCall[hexB].State)
		assert.False(t, strings.Contains(snap.Text, "[REDACTED"))
	})
}

func rowsToTaskSnapshotInput(t *testing.T, st *Store, id string) AgentTask {
	t.Helper()
	task, err := st.AgentTask().GetTask(context.Background(), id)
	require.NoError(t, err)
	return task
}

func TestT08ReworkMigrationPreservesUUIDAndHexCallID(t *testing.T) {
	t08teDual(t, "mig_callid", func(t *testing.T, dialect string, st *Store) {
		t08migBuildV1Fixture(t, dialect, st, false)
		uuidA, uuidB, hexA, hexB := t08rwCallIDStrings()
		ctx := context.Background()

		require.NoError(t, st.GormDB().Exec(
			`UPDATE agent_task_events SET payload = ?, size_bytes = ? WHERE task_id = 'task_uncomp_mig' AND seq = 1`,
			fmt.Sprintf(`{"call_id":%q,"name":"get_decisions"}`, uuidA),
			len(fmt.Sprintf(`{"call_id":%q,"name":"get_decisions"}`, uuidA)),
		).Error)
		p2 := fmt.Sprintf(`{"call_id":%q,"name":"get_decisions","args":"{\"q\":\"/tmp/x\"}","ok":true,"result":"{\"count\":2}"}`, uuidA)
		require.NoError(t, st.GormDB().Exec(
			`UPDATE agent_task_events SET payload = ?, size_bytes = ? WHERE task_id = 'task_uncomp_mig' AND seq = 2`,
			p2, len(p2),
		).Error)
		p3 := fmt.Sprintf(`{"call_id":%q,"name":"get_balance","ok":true,"result":"{\"total\":5}"}`, hexA)
		require.NoError(t, st.GormDB().Exec(
			`UPDATE agent_task_events SET payload = ?, size_bytes = ? WHERE task_id = 'task_uncomp_mig' AND seq = 3`,
			p3, len(p3),
		).Error)
		legacySnap := fmt.Sprintf(`{"task_id":"task_comp_1","state":"completed","terminal_reason":"completed","text":"旧正文","tools":[{"seq":1,"call_id":%q,"name":"get_decisions","ok":true},{"seq":2,"call_id":%q,"name":"get_balance","ok":false},{"seq":3,"call_id":%q,"name":"get_decisions","ok":true}],"prompt_tokens":10,"completion_tokens":5,"event_count":8,"last_seq":8}`,
			uuidB, hexB, uuidB)
		require.NoError(t, st.GormDB().Exec(
			`UPDATE agent_tasks SET snapshot_json = ? WHERE id = 'task_comp_1'`, legacySnap,
		).Error)

		require.NoError(t, st.RunMigrations())
		missing, err := st.MissingMigrations()
		require.NoError(t, err)
		require.Empty(t, missing)

		rows, err := st.AgentTask().ListTaskEvents(ctx, "user-a", AgentTaskChannelWeb, "task_uncomp_mig", 0, 50)
		require.NoError(t, err)
		require.Len(t, rows, 5)
		bySeq := map[int64]map[string]any{}
		for _, r := range rows {
			require.Equal(t, int64(len(r.Payload)), r.SizeBytes)
			m := map[string]any{}
			require.NoError(t, json.Unmarshal([]byte(r.Payload), &m))
			if r.Type == "tool_granted" || r.Type == "tool_result" {
				bySeq[r.Seq] = m
			}
		}
		require.Contains(t, bySeq, int64(1))
		require.Contains(t, bySeq, int64(2))
		require.Contains(t, bySeq, int64(3))
		assert.Equal(t, uuidA, bySeq[1]["call_id"], "migrated historical tool_granted must keep UUID call_id")
		assert.Equal(t, uuidA, bySeq[2]["call_id"], "migrated historical tool_result must keep UUID call_id")
		assert.Equal(t, hexA, bySeq[3]["call_id"], "migrated historical tool_result must keep 64-hex call_id")
		assert.NotContains(t, bySeq[2], "args")
		assert.NotContains(t, bySeq[2], "result")

		compTask, err := st.AgentTask().GetTask(ctx, "task_comp_1")
		require.NoError(t, err)
		var snap AgentTaskSnapshot
		require.NoError(t, json.Unmarshal([]byte(compTask.SnapshotJSON), &snap))
		require.Len(t, snap.Tools, 2, "legacy snapshot dedups uuidB and preserves hexB")
		seen := map[string]AgentTaskSnapshotTool{}
		for _, tl := range snap.Tools {
			seen[tl.CallID] = tl
		}
		assert.Equal(t, "completed", seen[uuidB].State)
		assert.Equal(t, "failed", seen[hexB].State)
	})
}
