package store

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func t08wmRunDual(t *testing.T, label string, fn func(t *testing.T, st *Store, dialect string)) {
	t.Helper()
	dialects := []string{"sqlite"}
	if strings.TrimSpace(os.Getenv("NOFX_TEST_PG_HOST")) != "" {
		dialects = append(dialects, "postgres")
	}
	for _, dialect := range dialects {
		t.Run(dialect+"/"+label, func(t *testing.T) {
			if dialect == "postgres" {
				st, _ := t08migOpenPGIsolated(t, "wm"+label)
				t.Cleanup(func() { _ = st.Close() })
				fn(t, st, dialect)
				return
			}
			st, err := New(t.TempDir() + "/wm.db")
			require.NoError(t, err)
			t.Cleanup(func() { _ = st.Close() })
			fn(t, st, dialect)
		})
	}
}

func t08wmInsertProposal(t *testing.T, st *Store, id, uid, status, digest, opID string) {
	t.Helper()
	now := time.Now().UTC().UnixMilli()
	res := ""
	if opID != "" {
		b, err := json.Marshal(map[string]any{"operation_id": opID, "stage": "done", "processed_at": now})
		require.NoError(t, err)
		res = string(b)
	}
	row := map[string]any{
		"id":                 id,
		"user_id":            uid,
		"channel":            AgentTaskChannelWeb,
		"session_generation": 0,
		"object_type":        "trader",
		"object_id":          "trader-1",
		"object_version":     1,
		"action_kind":        "trader.start",
		"tool_name":          "manage_trader",
		"args_json":          `{"payload":{"trader_id":"trader-1","symbol":"BTCUSDT"}}`,
		"diff":               `[{"field":"symbol","before":"","after":"BTCUSDT"}]`,
		"warnings":           `[]`,
		"options":            `[{"key":"confirm","style":"primary"},{"key":"cancel","style":"secondary"}]`,
		"affected_set":       `[]`,
		"parameter_digest":   digest,
		"risk":               "medium",
		"expires_at":         now + 300000,
		"status":             status,
		"result":             res,
		"created_at":         now,
		"updated_at":         now,
	}
	require.NoError(t, st.GormDB().Table("action_proposals").Create(row).Error)
}

func t08wmSeedBase(t *testing.T, st *Store) {
	t.Helper()
	t08wmInsertProposal(t, st, "prop-wm-pend", "user-wm", ProposalStatusPending, "digest-pend", "")
	t08wmInsertProposal(t, st, "prop-wm-conf", "user-wm", ProposalStatusConfirmed, "digest-conf", "op-wm-conf")
	t08wmInsertProposal(t, st, "prop-wm-fail", "user-wm", ProposalStatusFailed, "digest-fail", "op-wm-fail")
	now := time.Now().UTC()
	task := AgentTask{
		ID: "task_wm", UserID: "user-wm", Channel: AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-wm", RequestDigest: "rd-wm", Role: "assistant", InputJSON: `{"input":"hi"}`,
		Status: AgentTaskRunning, DeadlineAt: now.Add(24 * time.Hour),
		CreatedAt: now.Add(-time.Minute), UpdatedAt: now,
	}
	require.NoError(t, st.GormDB().Create(&task).Error)
	_, _, err := st.AgentTask().AppendTaskEvent(context.Background(), AppendAgentTaskEvent{
		TaskID: "task_wm", Attempt: 1, SourceSeq: 1, Type: "delta", Payload: `{"text":"hello"}`,
	})
	require.NoError(t, err)
	grant := AccountExecution{
		AccountKey: "acct-wm-1", UserID: "user-wm", TraderID: "trader-1",
		Epoch: 1, Status: AccountExecutionGranted,
	}
	require.NoError(t, st.GormDB().Create(&grant).Error)
}

func TestT08UpgradeWatermarkCleanUpgradeAllowsRollbackBaselineDiffersFromCheckRollbackSafety(t *testing.T) {
	t08wmRunDual(t, "clean_upgrade", func(t *testing.T, st *Store, dialect string) {
		t08migBuildV1Fixture(t, dialect, st, false)
		grant := AccountExecution{AccountKey: "acct-wm-v1", UserID: "user-v1", TraderID: "trader-v1", Epoch: 2, Status: AccountExecutionGranted}
		require.NoError(t, st.GormDB().Create(&grant).Error)

		wm, err := CaptureUpgradeWatermark(st.GormDB())
		require.NoError(t, err)
		require.Equal(t, 1, wm.Version)
		require.NotEmpty(t, wm.Proposals)
		require.NotNil(t, wm.AccountGrants)
		require.Contains(t, wm.AccountGrants, "acct-wm-v1")

		// Legacy CheckRollbackSafety treats historical rows as new writes -> false.
		legacyReport, legacyErr := CheckRollbackSafety(st.GormDB())
		require.NoError(t, legacyErr)
		require.False(t, legacyReport.SafeToRollback, "control: CheckRollbackSafety must refuse baseline with historical writer rows")

		require.NoError(t, st.RunMigrations())

		report, err := VerifyUpgradeWatermark(st.GormDB(), wm)
		require.NoError(t, err)
		assert.True(t, report.SafeToRollback, "watermark must allow rollback after clean migration: %+v", report.Differences)
		assert.Equal(t, "rollback_to_backup", report.Action)
		assert.Empty(t, report.Differences)

		// Store method wrappers behave identically.
		wm2, err := st.CaptureUpgradeWatermark()
		require.NoError(t, err)
		rep2, err := st.VerifyUpgradeWatermark(wm2)
		require.NoError(t, err)
		assert.True(t, rep2.SafeToRollback)
		assert.Equal(t, "rollback_to_backup", rep2.Action)

		// Round-trip JSON marshaling of baseline preserves verification.
		raw, err := json.Marshal(wm)
		require.NoError(t, err)
		var decoded UpgradeWatermark
		require.NoError(t, json.Unmarshal(raw, &decoded))
		rep3, err := VerifyUpgradeWatermark(st.GormDB(), decoded)
		require.NoError(t, err)
		assert.True(t, rep3.SafeToRollback, "JSON round-trip baseline differences: %+v", rep3.Differences)
	})
}

func TestT08UpgradeWatermarkBlocksEveryNewWriteIntentGrantAndTamperDual(t *testing.T) {
	cases := []struct {
		name string
		fn   func(t *testing.T, st *Store)
	}{
		{"a_new_pending_proposal", func(t *testing.T, st *Store) {
			t08wmInsertProposal(t, st, "prop-wm-new", "user-wm", ProposalStatusPending, "digest-new", "")
		}},
		{"b_new_execution_intent_without_orders", func(t *testing.T, st *Store) {
			nowMs := time.Now().UTC().UnixMilli()
			intent := ExecutionIntent{
				ID: "intent-wm-new", AccountKey: "acct-wm-1", ActionID: "act-wm-new",
				RequestDigest: "req-digest-wm", Symbol: "BTCUSDT", Side: "buy", Action: "open",
				Stage: "prepared", CreatedAt: nowMs, UpdatedAt: nowMs,
			}
			require.NoError(t, st.GormDB().Create(&intent).Error)
			// No exchange order was placed, yet watermark must still forbid rollback.
			var orders int64
			require.NoError(t, st.GormDB().Table("execution_intents").Where("id = ? AND exchange_order_id <> ''", intent.ID).Count(&orders).Error)
			assert.Equal(t, int64(0), orders)
		}},
		{"c_account_grant_epoch_change", func(t *testing.T, st *Store) {
			require.NoError(t, st.GormDB().Table("account_execution").Where("account_key = ?", "acct-wm-1").Update("epoch", 2).Error)
		}},
		{"c2_account_grant_new_row", func(t *testing.T, st *Store) {
			grant := AccountExecution{AccountKey: "acct-wm-2", UserID: "user-wm2", TraderID: "trader-2", Epoch: 1, Status: AccountExecutionGranted}
			require.NoError(t, st.GormDB().Create(&grant).Error)
		}},
		{"d_new_task_event_cursor_change", func(t *testing.T, st *Store) {
			_, _, err := st.AgentTask().AppendTaskEvent(context.Background(), AppendAgentTaskEvent{
				TaskID: "task_wm", Attempt: 1, SourceSeq: 2, Type: "delta", Payload: `{"text":"more"}`,
			})
			require.NoError(t, err)
		}},
		{"d2_session_clear_generation_change", func(t *testing.T, st *Store) {
			_, err := st.AgentTask().ClearSession(context.Background(), "user-wm", AgentTaskChannelWeb, -1)
			require.NoError(t, err)
		}},
		{"e_baseline_proposal_deleted", func(t *testing.T, st *Store) {
			require.NoError(t, st.GormDB().Exec("DELETE FROM action_proposals WHERE id = ?", "prop-wm-conf").Error)
		}},
		{"f_baseline_confirmed_status_tampered", func(t *testing.T, st *Store) {
			require.NoError(t, st.GormDB().Table("action_proposals").Where("id = ?", "prop-wm-conf").Update("status", ProposalStatusSuperseded).Error)
		}},
		{"f2_pending_wrong_terminal_cancelled", func(t *testing.T, st *Store) {
			require.NoError(t, st.GormDB().Table("action_proposals").Where("id = ?", "prop-wm-pend").Update("status", ProposalStatusCancelled).Error)
		}},
		{"f3_pending_superseded_digest_tampered", func(t *testing.T, st *Store) {
			require.NoError(t, st.GormDB().Table("action_proposals").Where("id = ?", "prop-wm-pend").Updates(map[string]any{"status": ProposalStatusSuperseded, "parameter_digest": "tampered-digest"}).Error)
		}},
		{"f4_operation_id_changed_in_result", func(t *testing.T, st *Store) {
			require.NoError(t, st.GormDB().Table("action_proposals").Where("id = ?", "prop-wm-conf").Update("result", `{"operation_id":"op-tampered","stage":"done","processed_at":1}`).Error)
		}},
		{"f5_task_session_generation_tampered", func(t *testing.T, st *Store) {
			require.NoError(t, st.GormDB().Table("agent_tasks").Where("id = ?", "task_wm").Update("session_generation", 9).Error)
		}},
		{"f6_account_grant_revoked_status", func(t *testing.T, st *Store) {
			require.NoError(t, st.GormDB().Table("account_execution").Where("account_key = ?", "acct-wm-1").Update("status", "revoked").Error)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t08wmRunDual(t, tc.name, func(t *testing.T, st *Store, _ string) {
				t08wmSeedBase(t, st)
				wm, err := CaptureUpgradeWatermark(st.GormDB())
				require.NoError(t, err)
				// Control on untouched DB must be safe.
				ctrl, err := VerifyUpgradeWatermark(st.GormDB(), wm)
				require.NoError(t, err)
				require.True(t, ctrl.SafeToRollback, "unmodified control must pass: %+v", ctrl.Differences)

				tc.fn(t, st)

				rep, err := VerifyUpgradeWatermark(st.GormDB(), wm)
				require.NoError(t, err, "real detected difference must be reported without query error")
				assert.False(t, rep.SafeToRollback, "mutation must forbid rollback")
				assert.Equal(t, "forward_repair_only", rep.Action)
				assert.NotEmpty(t, rep.Differences)
			})
		})
	}
}

func TestT08UpgradeWatermarkUnprovableInputsFailClosedWithError(t *testing.T) {
	t08wmRunDual(t, "unprovable", func(t *testing.T, st *Store, _ string) {
		t08wmSeedBase(t, st)

		repNilDB, errNilDB := VerifyUpgradeWatermark(nil, UpgradeWatermark{Version: 1})
		assert.Error(t, errNilDB)
		assert.False(t, repNilDB.SafeToRollback)
		assert.Equal(t, "forward_repair_only", repNilDB.Action)

		_, errCapNil := CaptureUpgradeWatermark(nil)
		assert.Error(t, errCapNil)

		repZero, errZero := VerifyUpgradeWatermark(st.GormDB(), UpgradeWatermark{})
		assert.Error(t, errZero)
		assert.False(t, repZero.SafeToRollback)
		assert.Equal(t, "forward_repair_only", repZero.Action)

		valid, err := CaptureUpgradeWatermark(st.GormDB())
		require.NoError(t, err)

		badVer := valid
		badVer.Version = 99
		rBadVer, eBadVer := VerifyUpgradeWatermark(st.GormDB(), badVer)
		assert.Error(t, eBadVer)
		assert.False(t, rBadVer.SafeToRollback)

		badNilMap := valid
		badNilMap.AccountGrants = nil
		rBadMap, eBadMap := VerifyUpgradeWatermark(st.GormDB(), badNilMap)
		assert.Error(t, eBadMap)
		assert.False(t, rBadMap.SafeToRollback)

		// Nil Store method wrappers also fail closed.
		var nilStore *Store
		_, errStoreCap := nilStore.CaptureUpgradeWatermark()
		assert.Error(t, errStoreCap)
		rStore, errStoreVer := nilStore.VerifyUpgradeWatermark(valid)
		assert.Error(t, errStoreVer)
		assert.False(t, rStore.SafeToRollback)

		// DB query error (renamed table) -> fail closed with error, then restore.
		require.NoError(t, st.GormDB().Exec("ALTER TABLE action_proposals RENAME TO action_proposals_wm_hidden").Error)
		rQuery, eQuery := VerifyUpgradeWatermark(st.GormDB(), valid)
		restoreErr := st.GormDB().Exec("ALTER TABLE action_proposals_wm_hidden RENAME TO action_proposals").Error
		require.NoError(t, restoreErr)
		assert.Error(t, eQuery)
		assert.False(t, rQuery.SafeToRollback)
		assert.Equal(t, "forward_repair_only", rQuery.Action)
	})
}
