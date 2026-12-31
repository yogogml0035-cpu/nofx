package store

import (
	"context"
	"encoding/json"
	"errors"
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
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func t08rwRawGDB(t *testing.T, dialect, sqlitePath string, pgCfg DBConfig) *gorm.DB {
	t.Helper()
	if dialect == "postgres" {
		dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable",
			pgCfg.Host, pgCfg.Port, pgCfg.User, pgCfg.Password, pgCfg.DBName)
		gdb, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		require.NoError(t, err)
		sqlDB, err := gdb.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sqlDB.Close() })
		return gdb
	}
	gdb, err := gorm.Open(sqlite.Open(sqlitePath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := gdb.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return gdb
}

func t08rwSeedWMProposal(t *testing.T, tx *gorm.DB, id, status, result string, ts int64) {
	t.Helper()
	if ts == 0 {
		ts = time.Now().UTC().UnixMilli()
	}
	row := map[string]any{
		"id": id, "user_id": "user-wm-rw", "channel": AgentTaskChannelWeb, "session_generation": 0,
		"object_type": "trader", "object_id": "trader-rw-1", "object_version": 1,
		"action_kind": "trader.start", "tool_name": "manage_trader", "args_json": `{"trader_id":"trader-rw-1"}`,
		"target_name": "Alpha", "diff": `[]`, "warnings": `[]`, "options": `[{"key":"confirm"}]`, "affected_set": `[]`,
		"parameter_digest": "pdig-" + id, "risk": "low", "expires_at": ts + 300000, "status": status,
		"result": result, "created_at": ts, "updated_at": ts,
	}
	require.NoError(t, tx.Table("action_proposals").Create(row).Error)
}

func t08rwSeedWMBase(t *testing.T, st *Store) {
	t.Helper()
	nowMs := time.Now().UTC().UnixMilli()
	hex64 := strings.Repeat("c", 64)
	t08rwSeedWMProposal(t, st.GormDB(), "wm_p1", ProposalStatusPending,
		`{"operation_id":"op_wm_p1","stage":"pending","payload":{"symbol":"BTCUSDT","legacy_extra":"drop","account_key":"`+hex64+`"}}`, nowMs)
	t08rwSeedWMProposal(t, st.GormDB(), "wm_e1", ProposalStatusExecuting,
		`{"operation_id":"op_wm_e1","stage":"running","processed_at":`+strconv.FormatInt(nowMs, 10)+`,"payload":{"symbol":"BTCUSDT","filled_quantity":1,"remaining_quantity":2}}`, nowMs)
	t08rwSeedWMProposal(t, st.GormDB(), "wm_c1", ProposalStatusConfirmed,
		`{"operation_id":"op_wm_c1","stage":"confirmed","payload":{"filled_quantity":3}}`, nowMs)

	for _, in := range []ExecutionIntent{
		{ID: "wm_int_base", AccountKey: "wm-rw-acct-1", ActionID: "wm-rw-act-base", Symbol: "BTCUSDT", Action: "open_long", RequestedQuantity: 2, RiskBounded: true, CreatedAt: nowMs, UpdatedAt: nowMs},
		{ID: "wm_int_done", AccountKey: "wm-rw-acct-2", ActionID: "wm-rw-act-done", Symbol: "ETHUSDT", Action: "open_short", RequestedQuantity: 1, RiskBounded: true, CreatedAt: nowMs, UpdatedAt: nowMs},
	} {
		_, _, err := st.ExecutionIntent().Prepare(&in)
		require.NoError(t, err)
	}
	require.NoError(t, st.GormDB().Exec(`UPDATE execution_intents SET stage='sent', exchange_order_id='ORD-EXISTING-1', filled_quantity=1 WHERE id='wm_int_done'`).Error)

	require.NoError(t, st.GormDB().Create(&AccountExecution{
		AccountKey: "wm-rw-acct-1", UserID: "user-wm-rw", TraderID: "trader-rw-1", Epoch: 1, Status: AccountExecutionGranted,
	}).Error)
	ctx := context.Background()
	task, _, err := st.AgentTask().CreateTask(ctx, CreateAgentTaskRequest{
		ID: "task_wm_rw", UserID: "user-wm-rw", Channel: AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-wm-rw", RequestDigest: "rdig-wm-rw", Role: AgentTaskRoleAssistant,
		InputJSON: `{"message":"hi"}`, Deadline: time.Now().Add(10 * time.Minute).UTC(),
	})
	require.NoError(t, err)
	_, _, err = st.AgentTask().AppendTaskEvent(ctx, AppendAgentTaskEvent{
		TaskID: task.ID, Attempt: 1, SourceSeq: 1, Type: "delta", Payload: `{"text":"hi"}`,
	})
	require.NoError(t, err)
}

func wmHasCol(t *testing.T, gdb *gorm.DB, table, col string) bool {
	t.Helper()
	q := `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?`
	if gdb.Dialector.Name() == "postgres" {
		q = `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`
	}
	var n int64
	require.NoError(t, gdb.Raw(q, table, col).Scan(&n).Error)
	return n > 0
}

func TestT08ReworkWatermarkPreMigrationCleanMigrateVerifySafeDual(t *testing.T) {
	runDialect := func(t *testing.T, dialect string) {
		var st *Store
		var err error
		sqlitePath := ""
		pgCfg := DBConfig{}
		if dialect == "postgres" {
			st, pgCfg = t08migOpenPGIsolated(t, "rwclean")
		} else {
			sqlitePath = filepath.Join(t.TempDir(), "pre-v1.db")
			st, err = New(sqlitePath)
			require.NoError(t, err)
		}
		t.Cleanup(func() { _ = st.Close() })

		t08migBuildV1Fixture(t, dialect, st, false)
		require.NoError(t, st.GormDB().Exec(`UPDATE action_proposals SET result = ? WHERE id = ?`,
			`{"operation_id":"op_pend_legacy_1","stage":"preparing","payload":{"symbol":"BTCUSDT","account_key":"`+strings.Repeat("b", 64)+`","legacy_extra":"drop"}}`,
			"m_pend_web_a").Error)

		rawGDB := t08rwRawGDB(t, dialect, sqlitePath, pgCfg)
		wmBefore, err := CaptureUpgradeWatermark(rawGDB)
		require.NoError(t, err)
		require.True(t, wmHasCol(t, rawGDB, "action_proposals", "title"), "fixture must be pre-upgrade v1 with title column")

		rawJSON, err := json.Marshal(wmBefore)
		require.NoError(t, err)
		wmFile := filepath.Join(t.TempDir(), "baseline-watermark.json")
		require.NoError(t, os.WriteFile(wmFile, rawJSON, 0o600))
		readBack, err := os.ReadFile(wmFile)
		require.NoError(t, err)
		var decoded UpgradeWatermark
		require.NoError(t, json.Unmarshal(readBack, &decoded))

		require.NoError(t, st.RunMigrations())
		missing, mErr := st.MissingMigrations()
		require.NoError(t, mErr)
		require.Empty(t, missing)
		require.False(t, wmHasCol(t, st.GormDB(), "action_proposals", "title"), "migration must drop title column")

		rep, verErr := VerifyUpgradeWatermark(st.GormDB(), decoded)
		t.Logf("pre-migration capture -> real migrate -> verify (%s): safe=%v action=%s err=%v diffs=%v", dialect, rep.SafeToRollback, rep.Action, verErr, rep.Differences)
		require.NoError(t, verErr)
		assert.True(t, rep.SafeToRollback, "clean cutover with zero new business writes must allow rollback to pre-upgrade backup: diffs=%v", rep.Differences)
		assert.Equal(t, "rollback_to_backup", rep.Action)
		assert.Empty(t, rep.Differences)

		wmAfter, err := CaptureUpgradeWatermark(st.GormDB())
		require.NoError(t, err)
		repAfter, err := VerifyUpgradeWatermark(st.GormDB(), wmAfter)
		require.NoError(t, err)
		assert.True(t, repAfter.SafeToRollback)

		var resList []string
		require.NoError(t, st.GormDB().Raw(`SELECT COALESCE(result, '') FROM action_proposals`).Scan(&resList).Error)
		for _, raw := range resList {
			if strings.TrimSpace(raw) == "" {
				continue
			}
			var pr ProposalResult
			require.NoError(t, json.Unmarshal([]byte(raw), &pr))
			s1 := SanitizeStoredProposalResult(pr)
			s2 := SanitizeStoredProposalResult(s1)
			b1, e1 := json.Marshal(s1)
			b2, e2 := json.Marshal(s2)
			require.NoError(t, e1)
			require.NoError(t, e2)
			assert.Equal(t, string(b1), string(b2), "SanitizeStoredProposalResult must be idempotent")
		}
	}

	t.Run("sqlite", func(t *testing.T) { runDialect(t, "sqlite") })
	if strings.TrimSpace(os.Getenv("NOFX_TEST_PG_HOST")) != "" {
		t.Run("postgres", func(t *testing.T) { runDialect(t, "postgres") })
	}
}

func TestT08ReworkWatermarkGranularNegativesDual(t *testing.T) {
	runDialect := func(t *testing.T, dialect string) {
		var st *Store
		var err error
		if dialect == "postgres" {
			st, _ = t08migOpenPGIsolated(t, "rwgran")
		} else {
			st, err = New(filepath.Join(t.TempDir(), "wm-gran.db"))
			require.NoError(t, err)
		}
		t.Cleanup(func() { _ = st.Close() })
		t08rwSeedWMBase(t, st)

		errRollback := errors.New("t08_rw_test_rollback")
		inTx := func(fn func(tx *gorm.DB)) {
			t.Helper()
			txErr := st.GormDB().Transaction(func(tx *gorm.DB) error {
				fn(tx)
				return errRollback
			})
			require.True(t, errors.Is(txErr, errRollback), "transaction rollback expected, got %v", txErr)
		}

		inTx(func(tx *gorm.DB) {
			wm, err := CaptureUpgradeWatermark(tx)
			require.NoError(t, err)
			rep, verr := VerifyUpgradeWatermark(tx, wm)
			assert.NoError(t, verr)
			assert.True(t, rep.SafeToRollback, "untouched control must be safe")

			require.NoError(t, tx.Exec(`UPDATE action_proposals SET status = 'superseded' WHERE id = 'wm_p1'`).Error)
			repS, errS := VerifyUpgradeWatermark(tx, wm)
			assert.NoError(t, errS)
			assert.True(t, repS.SafeToRollback, "pure pending->superseded with unchanged digest/result must be tolerated")
		})

		cases := []struct {
			name string
			fn   func(tx *gorm.DB)
		}{
			{"repro_a_existing_intent_prepared_to_sent", func(tx *gorm.DB) {
				require.NoError(t, tx.Exec(`UPDATE execution_intents SET stage='sent', exchange_order_id='ORD-NEW-999', filled_quantity=1 WHERE id='wm_int_base'`).Error)
			}},
			{"repro_b_executing_result_fills_same_status", func(tx *gorm.DB) {
				require.NoError(t, tx.Exec(`UPDATE action_proposals SET result = '{"operation_id":"op_wm_e1","stage":"running","payload":{"filled_quantity":5,"remaining_quantity":0}}' WHERE id='wm_e1'`).Error)
			}},
			{"intent_only_filled_quantity_timestamp_unchanged", func(tx *gorm.DB) {
				require.NoError(t, tx.Exec(`UPDATE execution_intents SET filled_quantity=0.25 WHERE id='wm_int_base'`).Error)
			}},
			{"intent_epoch_change", func(tx *gorm.DB) {
				require.NoError(t, tx.Exec(`UPDATE execution_intents SET epoch=epoch+1 WHERE id='wm_int_base'`).Error)
			}},
			{"intent_row_replaced_same_count_and_stage", func(tx *gorm.DB) {
				var row ExecutionIntent
				require.NoError(t, tx.Where("id = ?", "wm_int_base").First(&row).Error)
				require.NoError(t, tx.Exec(`DELETE FROM execution_intents WHERE id = ?`, "wm_int_base").Error)
				row.ID = "wm_int_replaced"
				row.AccountKey = "wm-rw-acct-replaced"
				row.ActionID = "wm-rw-act-replaced"
				require.NoError(t, tx.Create(&row).Error)
			}},
			{"proposal_row_replaced_same_count", func(tx *gorm.DB) {
				var row ActionProposal
				require.NoError(t, tx.Where("id = ?", "wm_e1").First(&row).Error)
				require.NoError(t, tx.Exec(`DELETE FROM action_proposals WHERE id = ?`, "wm_e1").Error)
				row.ID = "wm_e1_replaced"
				require.NoError(t, tx.Create(&row).Error)
			}},
			{"new_pending_proposal_backdated_one_week", func(tx *gorm.DB) {
				ts := time.Now().AddDate(0, 0, -7).UnixMilli()
				t08rwSeedWMProposal(t, tx, "wm_new_backdated_p", ProposalStatusPending, `{"operation_id":"op_new_bp","stage":"pending"}`, ts)
			}},
			{"new_confirmed_proposal", func(tx *gorm.DB) {
				t08rwSeedWMProposal(t, tx, "wm_new_c", ProposalStatusConfirmed, `{"operation_id":"op_new_c","stage":"done"}`, 0)
			}},
			{"new_prepared_intent_backdated_one_week", func(tx *gorm.DB) {
				ts := time.Now().AddDate(0, 0, -7).UnixMilli()
				require.NoError(t, tx.Create(&ExecutionIntent{
					ID: "wm_int_backdated", AccountKey: "wm-rw-acct-bd", ActionID: "wm-act-bd",
					Symbol: "BTCUSDT", Action: "open_long", RequestedQuantity: 1, RiskBounded: true, Stage: "prepared",
					CreatedAt: ts, UpdatedAt: ts,
				}).Error)
			}},
			{"executing_to_confirmed_status", func(tx *gorm.DB) {
				require.NoError(t, tx.Exec(`UPDATE action_proposals SET status='confirmed' WHERE id='wm_e1'`).Error)
			}},
			{"confirmed_result_only_change_same_opid_status_ts", func(tx *gorm.DB) {
				require.NoError(t, tx.Exec(`UPDATE action_proposals SET result = '{"operation_id":"op_wm_c1","stage":"confirmed","payload":{"filled_quantity":9}}' WHERE id='wm_c1'`).Error)
			}},
			{"grant_added", func(tx *gorm.DB) {
				require.NoError(t, tx.Create(&AccountExecution{
					AccountKey: "wm-rw-acct-new", UserID: "user-wm-rw2", TraderID: "trader-rw-2", Epoch: 1, Status: AccountExecutionGranted,
				}).Error)
			}},
			{"grant_revoked", func(tx *gorm.DB) {
				require.NoError(t, tx.Exec(`UPDATE account_execution SET status='revoked' WHERE account_key='wm-rw-acct-1'`).Error)
			}},
			{"grant_epoch_changed", func(tx *gorm.DB) {
				require.NoError(t, tx.Exec(`UPDATE account_execution SET epoch=epoch+1 WHERE account_key='wm-rw-acct-1'`).Error)
			}},
			{"task_cursor_changed", func(tx *gorm.DB) {
				require.NoError(t, tx.Exec(`UPDATE agent_tasks SET last_seq = last_seq + 1 WHERE id='task_wm_rw'`).Error)
			}},
			{"pending_to_superseded_with_result_change", func(tx *gorm.DB) {
				require.NoError(t, tx.Exec(`UPDATE action_proposals SET status='superseded', result='{"operation_id":"op_wm_p1","stage":"done","payload":{"filled_quantity":1}}' WHERE id='wm_p1'`).Error)
			}},
			{"pending_to_confirmed_not_superseded", func(tx *gorm.DB) {
				require.NoError(t, tx.Exec(`UPDATE action_proposals SET status='confirmed' WHERE id='wm_p1'`).Error)
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				inTx(func(tx *gorm.DB) {
					wm, err := CaptureUpgradeWatermark(tx)
					require.NoError(t, err)
					b, mErr := json.Marshal(wm)
					require.NoError(t, mErr)
					var decoded UpgradeWatermark
					require.NoError(t, json.Unmarshal(b, &decoded))

					tc.fn(tx)

					rep, verr := VerifyUpgradeWatermark(tx, decoded)
					t.Logf("negative %s: safe=%v action=%s err=%v diff_count=%d", tc.name, rep.SafeToRollback, rep.Action, verr, len(rep.Differences))
					assert.NoError(t, verr, "detected business difference must report in report without SQL error")
					assert.False(t, rep.SafeToRollback, "expected SafeToRollback=false for %s, got %+v", tc.name, rep)
					assert.Equal(t, "forward_repair_only", rep.Action)
					assert.NotEmpty(t, rep.Differences)
				})
			})
		}

		t.Run("unprovable_and_forged_baselines_fail_closed", func(t *testing.T) {
			wm, err := CaptureUpgradeWatermark(st.GormDB())
			require.NoError(t, err)
			validRaw, err := json.Marshal(wm)
			require.NoError(t, err)
			var baseObj map[string]any
			require.NoError(t, json.Unmarshal(validRaw, &baseObj))

			knownV1Keys := map[string]bool{
				"version": true, "captured_at": true, "present_tables": true, "table_counts": true,
				"proposals": true, "task_cursors": true, "account_grants": true,
			}
			newMapKeys := []string{}
			for k := range baseObj {
				if !knownV1Keys[k] {
					newMapKeys = append(newMapKeys, k)
				}
			}
			require.GreaterOrEqual(t, len(newMapKeys), 2, "baseline JSON must carry new per-row execution-intent and proposal-result fingerprint maps")

			for _, k := range newMapKeys {
				var missingObj map[string]any
				require.NoError(t, json.Unmarshal(validRaw, &missingObj))
				delete(missingObj, k)
				rawM, _ := json.Marshal(missingObj)
				var wMissing UpgradeWatermark
				require.NoError(t, json.Unmarshal(rawM, &wMissing))
				rM, eM := VerifyUpgradeWatermark(st.GormDB(), wMissing)
				assert.Error(t, eM, "baseline missing map %s must return error", k)
				assert.False(t, rM.SafeToRollback)
				assert.Equal(t, "forward_repair_only", rM.Action)

				var nullObj map[string]any
				require.NoError(t, json.Unmarshal(validRaw, &nullObj))
				nullObj[k] = nil
				rawN, _ := json.Marshal(nullObj)
				var wNull UpgradeWatermark
				require.NoError(t, json.Unmarshal(rawN, &wNull))
				rN, eN := VerifyUpgradeWatermark(st.GormDB(), wNull)
				assert.Error(t, eN, "baseline null map %s must return error", k)
				assert.False(t, rN.SafeToRollback)
			}

			forgedObj := map[string]any{}
			require.NoError(t, json.Unmarshal(validRaw, &forgedObj))
			for k, v := range forgedObj {
				if _, isMap := v.(map[string]any); isMap {
					forgedObj[k] = map[string]any{}
				}
			}
			forgedRaw, _ := json.Marshal(forgedObj)
			var forged UpgradeWatermark
			require.NoError(t, json.Unmarshal(forgedRaw, &forged))
			rF, _ := VerifyUpgradeWatermark(st.GormDB(), forged)
			assert.False(t, rF.SafeToRollback, "forged empty-map baseline on populated DB must forbid rollback")
			assert.Equal(t, "forward_repair_only", rF.Action)
			assert.NotEmpty(t, fmt.Sprint(rF.Differences))
		})
	}

	t.Run("sqlite", func(t *testing.T) { runDialect(t, "sqlite") })
	if strings.TrimSpace(os.Getenv("NOFX_TEST_PG_HOST")) != "" {
		t.Run("postgres", func(t *testing.T) { runDialect(t, "postgres") })
	}
}
