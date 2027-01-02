package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func t08migAssertV2State(t *testing.T, dialect string, st *Store, fx *t08migFixture) {
	t.Helper()
	db := st.GormDB()
	assert.True(t, db.Migrator().HasColumn("action_proposals", "target_name"), "target_name added")
	for _, c := range []string{"title", "summary", "data_reliability", "lang"} {
		assert.False(t, db.Migrator().HasColumn("action_proposals", c), "dropped column %s must be absent", c)
	}
	assert.True(t, db.Migrator().HasColumn("action_proposals", "telegram_message_id"), "telegram_message_id column kept/added")
	if db.Migrator().HasTable("telegram_configs") {
		assert.True(t, db.Migrator().HasColumn("telegram_configs", "bound_sender_id"), "bound_sender_id added/kept")
		assert.True(t, db.Migrator().HasColumn("telegram_configs", "bound_nonce"), "bound_nonce added/kept")
	}

	markerCount := int64(0)
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM schema_migrations WHERE id = ?`, t08MigrationID).Row().Scan(&markerCount))
	assert.Equal(t, int64(1), markerCount, "exactly one completion marker for %s", t08MigrationID)

	hasTargetCol := db.Migrator().HasColumn("action_proposals", "target_name")
	for _, r := range fx.rows {
		var status string
		var expAt int64
		var updAt int64
		var args string
		var digest string
		var resultStr string
		require.NoError(t, db.Raw(`SELECT status, expires_at, updated_at, args_json, parameter_digest, COALESCE(result, '') FROM action_proposals WHERE id = ?`, r.ID).
			Row().Scan(&status, &expAt, &updAt, &args, &digest, &resultStr))
		target := ""
		if hasTargetCol {
			require.NoError(t, db.Raw(`SELECT COALESCE(target_name, '') FROM action_proposals WHERE id = ?`, r.ID).Row().Scan(&target))
		}
		wantStatus := r.Status
		if r.Status == ProposalStatusPending {
			wantStatus = ProposalStatusSuperseded
			assert.Equal(t, r.UpdatedAt, updAt, "pending->superseded must not rewrite updated_at on %s", r.ID)
		}
		assert.Equal(t, wantStatus, status, "status of %s (%s)", r.ID, dialect)
		assert.Equal(t, r.ExpiresAt, expAt, "expires_at preserved on %s", r.ID)
		assert.Equal(t, r.ArgsJSON, args, "args_json envelope preserved byte-for-byte on %s", r.ID)
		assert.Equal(t, ProposalParameterDigest(r.ArgsJSON), digest, "parameter_digest unchanged on %s", r.ID)
		assert.Equal(t, fx.expectedTarget[r.ID], target, "target_name backfilled from original args/legacy title, not current trader rename, on %s", r.ID)
		assert.NotContains(t, resultStr, strings.Repeat("a", 64), "stored result account_key stripped on %s", r.ID)
		assert.NotContains(t, resultStr, "RAW_CLOSE_ERR_LEAK", "stored result raw error stripped on %s", r.ID)
		assert.NotContains(t, resultStr, "RAW_PROT_ERR_LEAK", "stored result protection_error stripped on %s", r.ID)
		assert.NotContains(t, resultStr, "RAW_READ_ERR", "stored nested read_error stripped on %s", r.ID)

		var diffRaw, warnRaw, optRaw string
		require.NoError(t, db.Raw(`SELECT diff, warnings, options FROM action_proposals WHERE id = ?`, r.ID).Row().Scan(&diffRaw, &warnRaw, &optRaw))
		var diffItems []map[string]any
		require.NoError(t, json.Unmarshal([]byte(diffRaw), &diffItems), "diff valid JSON array of objects")
		for _, d := range diffItems {
			assert.NotContains(t, d, "label", "diff label stripped")
		}
		var warnItems []any
		require.NoError(t, json.Unmarshal([]byte(warnRaw), &warnItems))
		for _, w := range warnItems {
			wm, ok := w.(map[string]any)
			assert.True(t, ok, "warnings items are structured objects not strings")
			if ok {
				assert.Contains(t, wm, "code")
				assert.NotContains(t, wm, "label")
			}
		}
		var optItems []map[string]any
		require.NoError(t, json.Unmarshal([]byte(optRaw), &optItems))
		for _, o := range optItems {
			assert.Contains(t, o, "key")
			assert.NotContains(t, o, "label")
			assert.NotContains(t, o, "description")
		}
	}

	var duRaw string
	require.NoError(t, db.Raw(`SELECT result FROM action_proposals WHERE id = 'm_fail_du'`).Row().Scan(&duRaw))
	duMap := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(duRaw), &duMap))
	assert.Equal(t, "delivery_unconfirmed", duMap["code"], "delivery_unconfirmed code preserved in stored result")

	for _, r := range fx.rows {
		if r.Status != ProposalStatusExecuting {
			continue
		}
		var stStr string
		require.NoError(t, db.Raw(`SELECT status FROM action_proposals WHERE id = ?`, r.ID).Row().Scan(&stStr))
		assert.Equal(t, ProposalStatusExecuting, stStr, "executing row stays executing")
	}
	require.NotEmpty(t, fx.intentIDs)
	for i, opID := range fx.intentIDs {
		var istage string
		require.NoError(t, db.Raw(`SELECT stage FROM execution_intents WHERE id = ?`, opID).Row().Scan(&istage))
		wantStage := IntentStagePrepared
		if i == 1 {
			wantStage = IntentStageDispatching
		}
		assert.Equal(t, wantStage, istage, "execution_intents stage untouched by migration")
	}
	intentCount := int64(0)
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM execution_intents`).Row().Scan(&intentCount))
	assert.Equal(t, int64(len(fx.intentIDs)), intentCount, "migration creates zero new execution_intents")

	for id, wantMsg := range fx.expectedTGMsg {
		var gotMsg *int64
		require.NoError(t, db.Raw(`SELECT telegram_message_id FROM action_proposals WHERE id = ?`, id).Row().Scan(&gotMsg))
		require.NotNil(t, gotMsg, "telegram_message_id non-null for %s", id)
		assert.Equal(t, wantMsg, *gotMsg)
	}

	if db.Migrator().HasColumn("telegram_configs", "bound_nonce") {
		var n1, n2, n3 string
		require.NoError(t, db.Raw(`SELECT COALESCE(bound_nonce, '') FROM telegram_configs WHERE id = 1`).Row().Scan(&n1))
		require.NoError(t, db.Raw(`SELECT COALESCE(bound_nonce, '') FROM telegram_configs WHERE id = 2`).Row().Scan(&n2))
		require.NoError(t, db.Raw(`SELECT COALESCE(bound_nonce, '') FROM telegram_configs WHERE id = 3`).Row().Scan(&n3))
		if fx.expectBoundNonceFill {
			assert.Regexp(t, regexp.MustCompile(`^[0-9a-f]{32}$`), n1, "bound row with empty nonce gets fresh 32-hex nonce")
			assert.Equal(t, "", n2, "unbound row (bound_sender_id IS NULL) keeps empty nonce")
			assert.Equal(t, "existing_nonce_keep_me_01", n3, "already non-empty nonce preserved")
		} else {
			assert.Equal(t, "", n1, "row whose bound_sender_id column was just added NULL gets no backfill yet")
			assert.Equal(t, "", n3, "row whose bound_nonce column was just added gets column default empty string")
		}
	}

	type evMeta struct {
		Seq       int64
		Type      string
		SourceSeq int64
		Payload   string
		SizeBytes int64
	}
	var evs []evMeta
	require.NoError(t, db.Raw(`SELECT seq, type, source_seq, payload, size_bytes FROM agent_task_events WHERE task_id = ? ORDER BY seq ASC`, "task_uncomp_mig").Scan(&evs).Error)
	require.Len(t, evs, 5, "agent_task_events rows never deleted by migration")
	wantTypes := []string{"tool_granted", "tool_result", "tool_result", "action_proposal", "delta"}
	var sumBytes int64
	for i, ev := range evs {
		assert.Equal(t, int64(i+1), ev.Seq, "contiguous seq preserved")
		assert.Equal(t, wantTypes[i], ev.Type)
		assert.Equal(t, int64(100+i+1), ev.SourceSeq, "source_seq unchanged")
		assert.Equal(t, ev.SizeBytes, int64(len(ev.Payload)))
		sumBytes += ev.SizeBytes
		switch ev.Type {
		case "tool_granted", "tool_result":
			m := map[string]any{}
			require.NoError(t, json.Unmarshal([]byte(ev.Payload), &m))
			for _, f := range []string{"name", "args", "result", "ok"} {
				assert.NotContains(t, m, f)
			}
			assert.Contains(t, m, "state")
			assert.Contains(t, m, "kind")
			if i == 2 {
				assert.Equal(t, "failed", m["state"])
			}
		case "action_proposal":
			m := map[string]any{}
			require.NoError(t, json.Unmarshal([]byte(ev.Payload), &m))
			assert.Equal(t, "m_pend_web_a", m["proposal_id"])
			assert.Equal(t, ProposalStatusSuperseded, m["status"], "old pending proposal event converted to authoritative superseded v2 card")
			assert.Contains(t, m, "target_name")
			assert.NotContains(t, m, "title")
		case "delta":
			assert.JSONEq(t, `{"text":"正文 保留 "}`, ev.Payload)
		}
	}
	var eventBytes int64
	require.NoError(t, db.Raw(`SELECT event_bytes FROM agent_tasks WHERE id = ?`, "task_uncomp_mig").Row().Scan(&eventBytes))
	assert.Equal(t, sumBytes, eventBytes, "agent_tasks.event_bytes updated to match converted payloads")

	var snapJSON string
	require.NoError(t, db.Raw(`SELECT snapshot_json FROM agent_tasks WHERE id = ?`, "task_comp_1").Row().Scan(&snapJSON))
	sm := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(snapJSON), &sm))
	assert.Equal(t, "旧正文 保留空格 \n", sm["text"])
	assert.Equal(t, float64(777), sm["prompt_tokens"])
	assert.Equal(t, float64(88), sm["completion_tokens"])
	assert.Equal(t, float64(8), sm["event_count"])
	assert.Equal(t, float64(8), sm["last_seq"])
	props, ok := sm["proposals"].([]any)
	require.True(t, ok, "migrated snapshot has proposals array")
	propIDs := map[string]bool{}
	for _, p := range props {
		propIDs[p.(map[string]any)["proposal_id"].(string)] = true
	}
	assert.True(t, propIDs["m_conf_ci"] && propIDs["m_fail_du"], "snapshot proposals reference authoritative task proposal IDs")
	tools, ok := sm["tools"].([]any)
	require.True(t, ok)
	require.Len(t, tools, 3)
	assert.Equal(t, "completed", tools[0].(map[string]any)["state"])
	assert.Equal(t, "failed", tools[1].(map[string]any)["state"])
	assert.Equal(t, "unknown", tools[2].(map[string]any)["state"])
	assert.Equal(t, "other", tools[1].(map[string]any)["kind"])

	if dialect != "postgres" {
		fkRows, err := db.Raw(`PRAGMA foreign_key_check`).Rows()
		require.NoError(t, err)
		violations := 0
		for fkRows.Next() {
			violations++
		}
		fkRows.Close()
		assert.Equal(t, 0, violations, "PRAGMA foreign_key_check must return 0 rows")
	}
	var idxAfter []string
	if dialect == "postgres" {
		require.NoError(t, db.Raw(`SELECT indexname FROM pg_indexes WHERE tablename = 'action_proposals'`).Scan(&idxAfter).Error)
	} else {
		require.NoError(t, db.Raw(`SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='action_proposals' AND name NOT LIKE 'sqlite_%'`).Scan(&idxAfter).Error)
	}
	sort.Strings(idxAfter)
	assert.Equal(t, fx.idxNamesBefore, idxAfter, "indexes on action_proposals preserved")
	assert.Equal(t, int32(0), fx.outboundHits.Load(), "migration makes zero outbound HTTP calls")
}

func t08migOpenPGIsolated(t *testing.T, label string) (*Store, DBConfig) {
	t.Helper()
	pgCfg := t08tePGCfg(fmt.Sprintf("t08mig_%s_%d", label, time.Now().UnixNano()))
	adminCfg := t08tePGCfg(os.Getenv("NOFX_TEST_PG_DB"))
	adminDSN := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", adminCfg.Host, adminCfg.Port, adminCfg.User, adminCfg.Password, adminCfg.DBName)
	adminSQL, aErr := sql.Open("postgres", adminDSN)
	require.NoError(t, aErr)
	require.NoError(t, adminSQL.Ping())
	_, cErr := adminSQL.Exec(`CREATE DATABASE "` + pgCfg.DBName + `"`)
	require.NoError(t, cErr)
	t.Cleanup(func() {
		_, _ = adminSQL.Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, pgCfg.DBName)
		_, _ = adminSQL.Exec(`DROP DATABASE IF EXISTS "` + pgCfg.DBName + `"`)
		_ = adminSQL.Close()
	})
	st, err := NewWithConfig(pgCfg)
	require.NoError(t, err)
	return st, pgCfg
}

func t08migOpenFreshForDialect(t *testing.T, dialect string) (*Store, string, DBConfig) {
	t.Helper()
	if dialect == "postgres" {
		st, pgCfg := t08migOpenPGIsolated(t, "gen")
		return st, "", pgCfg
	}
	path := filepath.Join(t.TempDir(), "mig.db")
	st, err := New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st, path, DBConfig{}
}

func TestT08MigrationV1UpgradeInvariantsDualDB(t *testing.T) {
	dialects := []string{"sqlite"}
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		dialects = append(dialects, "postgres")
	}
	for _, dialect := range dialects {
		t.Run(dialect, func(t *testing.T) {
			for _, dropExtra := range []bool{false, true} {
				name := "full_cols"
				if dropExtra {
					name = "missing_optional_cols_added_idempotently"
				}
				t.Run(name, func(t *testing.T) {
					st, path, pgCfg := t08migOpenFreshForDialect(t, dialect)
					fx := t08migBuildV1Fixture(t, dialect, st, dropExtra)
					err := st.RunMigrations()
					require.NoError(t, err, "first migration run must succeed")
					t08migAssertV2State(t, dialect, st, fx)
					require.NoError(t, st.Close())

					var err2 error
					if dialect == "postgres" {
						st, err2 = NewWithConfig(pgCfg)
					} else {
						st, err2 = New(path)
					}
					require.NoError(t, err2, "store restart after migration must succeed")
					t08migAssertV2State(t, dialect, st, fx)

					missing, mErr := st.MissingMigrations()
					assert.NoError(t, mErr)
					assert.Empty(t, missing, "MissingMigrations returns empty slice after upgrade")

					ctx := context.Background()
					newExp := time.Now().Add(7 * time.Minute).UnixMilli()
					newRow := &ActionProposal{
						ID: "m_post_new_pending", UserID: "user-a", Channel: AgentTaskChannelWeb, SessionGeneration: 0,
						ObjectType: "strategy", ObjectID: "st_post", ActionKind: "strategy.create", Options: `[{"key":"confirm"}]`,
						Diff: `[]`, Warnings: `[]`, ExpiresAt: newExp, Status: ProposalStatusPending,
						CreatedAt: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli(),
					}
					require.NoError(t, st.ActionProposal().Create(ctx, newRow))
					require.NoError(t, st.GormDB().Exec(`UPDATE action_proposals SET target_name = ? WHERE id = ?`, "升级后新卡Alpha", newRow.ID).Error)

					require.NoError(t, st.RunMigrations())
					require.NoError(t, st.GormDB().Exec(`DELETE FROM schema_migrations WHERE id = ?`, t08MigrationID).Error)
					require.NoError(t, st.RunMigrations())
					require.NoError(t, st.Close())
					if dialect == "postgres" {
						st, err2 = NewWithConfig(pgCfg)
					} else {
						st, err2 = New(path)
					}
					require.NoError(t, err2)
					t.Cleanup(func() { _ = st.Close() })

					var newStatus string
					var gotExp int64
					require.NoError(t, st.GormDB().Raw(`SELECT status, expires_at FROM action_proposals WHERE id = ?`, newRow.ID).Row().Scan(&newStatus, &gotExp))
					assert.Equal(t, ProposalStatusPending, newStatus, "post-migration new pending card must not be superseded by migration rerun/restart")
					assert.Equal(t, newExp, gotExp, "new card expires_at unchanged by migration rerun and restart")
					missingAfter, errAfter := st.MissingMigrations()
					assert.NoError(t, errAfter)
					assert.Len(t, missingAfter, 0)

					_, _, _, cErr := st.ActionProposal().ClaimExecuting(ctx, "user-a", "m_pend_web_a", "confirm", time.Now(), func(tx *gorm.DB, p *ActionProposal) error { return nil })
					assert.ErrorIs(t, cErr, ErrProposalAlreadyResolved, "superseded old card rejected on confirm/claim")
					_, canErr := st.ActionProposal().Cancel(ctx, "user-a", "m_pend_web_a", time.Now())
					assert.ErrorIs(t, canErr, ErrProposalAlreadyResolved, "superseded old card rejected on cancel")
				})
			}
		})
	}
}

func t08migDropFaultTrigger(dialect string, st *Store, name string, onEvents bool) {
	if dialect == "postgres" {
		tbl := "action_proposals"
		if onEvents {
			tbl = "agent_task_events"
		}
		_ = st.GormDB().Exec(`DROP TRIGGER IF EXISTS ` + name + ` ON ` + tbl).Error
		_ = st.GormDB().Exec(`DROP FUNCTION IF EXISTS ` + name + `()`).Error
	} else {
		_ = st.GormDB().Exec(`DROP TRIGGER IF EXISTS ` + name).Error
	}
}

func TestT08MigrationMidRunFaultRollsBackAllDDLAndDMADualDB(t *testing.T) {
	dialects := []string{"sqlite"}
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		dialects = append(dialects, "postgres")
	}
	for _, dialect := range dialects {
		t.Run(dialect, func(t *testing.T) {
			for _, faultPhase := range []string{"pending_supersede", "after_column_drops_events"} {
				t.Run(faultPhase, func(t *testing.T) {
					st, _, _ := t08migOpenFreshForDialect(t, dialect)
					_ = t08migBuildV1Fixture(t, dialect, st, false)
					trigName := "t08_fault_" + faultPhase
					onEvents := faultPhase != "pending_supersede"
					if !onEvents {
						if dialect == "postgres" {
							require.NoError(t, st.GormDB().Exec(`CREATE FUNCTION `+trigName+`() RETURNS trigger AS $fn$ BEGIN RAISE EXCEPTION 't08_injected_fault'; END; $fn$ LANGUAGE plpgsql`).Error)
							require.NoError(t, st.GormDB().Exec(`CREATE TRIGGER `+trigName+` BEFORE UPDATE ON action_proposals FOR EACH ROW WHEN (OLD.status = 'pending' AND NEW.status = 'superseded') EXECUTE FUNCTION `+trigName+`()`).Error)
						} else {
							require.NoError(t, st.GormDB().Exec(`CREATE TRIGGER `+trigName+` BEFORE UPDATE ON action_proposals WHEN OLD.status = 'pending' AND NEW.status = 'superseded' BEGIN SELECT RAISE(ABORT, 't08_injected_fault'); END`).Error)
						}
					} else {
						if dialect == "postgres" {
							require.NoError(t, st.GormDB().Exec(`CREATE FUNCTION `+trigName+`() RETURNS trigger AS $fn$ BEGIN RAISE EXCEPTION 't08_injected_fault_events'; END; $fn$ LANGUAGE plpgsql`).Error)
							require.NoError(t, st.GormDB().Exec(`CREATE TRIGGER `+trigName+` BEFORE UPDATE ON agent_task_events FOR EACH ROW WHEN (NEW.payload <> OLD.payload) EXECUTE FUNCTION `+trigName+`()`).Error)
						} else {
							require.NoError(t, st.GormDB().Exec(`CREATE TRIGGER `+trigName+` BEFORE UPDATE ON agent_task_events WHEN NEW.payload <> OLD.payload BEGIN SELECT RAISE(ABORT, 't08_injected_fault_events'); END`).Error)
						}
					}

					migErr := st.RunMigrations()
					require.Error(t, migErr, "injected mid-migration fault must make RunMigrations return error")
					assert.Contains(t, migErr.Error(), "t08_injected_fault")

					assert.False(t, st.GormDB().Migrator().HasColumn("action_proposals", "target_name"), "target_name column add rolled back")
					for _, c := range []string{"title", "summary", "data_reliability", "lang"} {
						assert.True(t, st.GormDB().Migrator().HasColumn("action_proposals", c), "legacy column %s restored by rollback", c)
					}
					marker := int64(0)
					require.NoError(t, st.GormDB().Raw(`SELECT COUNT(*) FROM schema_migrations WHERE id = ?`, t08MigrationID).Row().Scan(&marker))
					assert.Equal(t, int64(0), marker, "failed migration leaves zero completion markers")

					pendStatus := ""
					require.NoError(t, st.GormDB().Raw(`SELECT status FROM action_proposals WHERE id = 'm_pend_web_a'`).Row().Scan(&pendStatus))
					assert.Equal(t, ProposalStatusPending, pendStatus, "pending supersede rolled back")
					if st.GormDB().Migrator().HasColumn("telegram_configs", "bound_nonce") {
						n1 := ""
						require.NoError(t, st.GormDB().Raw(`SELECT COALESCE(bound_nonce, '') FROM telegram_configs WHERE id = 1`).Row().Scan(&n1))
						assert.Equal(t, "", n1, "nonce backfill rolled back")
					}
					evRows := int64(0)
					require.NoError(t, st.GormDB().Raw(`SELECT COUNT(*) FROM agent_task_events WHERE task_id = ?`, "task_uncomp_mig").Row().Scan(&evRows))
					assert.Equal(t, int64(5), evRows, "event rows untouched after rollback")
					var ev1Payload string
					require.NoError(t, st.GormDB().Raw(`SELECT payload FROM agent_task_events WHERE task_id = ? AND seq = 1`, "task_uncomp_mig").Row().Scan(&ev1Payload))
					assert.Contains(t, ev1Payload, `"name":"get_decisions"`, "legacy event payload unchanged after rollback")

					if dialect != "postgres" {
						fkRows, fkErr := st.GormDB().Raw(`PRAGMA foreign_key_check`).Rows()
						require.NoError(t, fkErr)
						n := 0
						for fkRows.Next() {
							n++
						}
						fkRows.Close()
						assert.Equal(t, 0, n)
					}

					t08migDropFaultTrigger(dialect, st, trigName, onEvents)
					require.NoError(t, st.RunMigrations(), "retry after fault removal succeeds")
					markerAfter := int64(0)
					require.NoError(t, st.GormDB().Raw(`SELECT COUNT(*) FROM schema_migrations WHERE id = ?`, t08MigrationID).Row().Scan(&markerAfter))
					assert.Equal(t, int64(1), markerAfter)
					assert.False(t, st.GormDB().Migrator().HasColumn("action_proposals", "title"))
					assert.True(t, st.GormDB().Migrator().HasColumn("action_proposals", "target_name"))
					missing, mErr := st.MissingMigrations()
					assert.NoError(t, mErr)
					assert.Len(t, missing, 0)
				})
			}
		})
	}
}

func TestT08MigrationTwoProcChildHelper(t *testing.T) {
	if os.Getenv("T08_MIG_CHILD") != "1" {
		return
	}
	barrier := os.Getenv("T08_MIG_BARRIER")
	counterFile := os.Getenv("T08_MIG_COUNTER")
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(barrier); err == nil {
			break
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(os.Stderr, "child barrier timeout")
			os.Exit(3)
		}
		time.Sleep(5 * time.Millisecond)
	}

	var st *Store
	var err error
	if sqlitePath := os.Getenv("T08_MIG_CHILD_SQLITE"); sqlitePath != "" {
		gdb, gerr := InitGorm(sqlitePath)
		if gerr != nil {
			fmt.Fprintln(os.Stderr, "child InitGorm:", gerr)
			os.Exit(4)
		}
		st, err = NewFromGorm(gdb)
	} else {
		cfg := DBConfig{
			Type: DBTypePostgres, Host: os.Getenv("NOFX_TEST_PG_HOST"), Port: 5448,
			User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
			DBName: os.Getenv("T08_MIG_CHILD_PG_DB"), SSLMode: "disable",
		}
		if p := os.Getenv("NOFX_TEST_PG_PORT"); p != "" {
			fmt.Sscanf(p, "%d", &cfg.Port)
		}
		gdb, gerr := InitGormWithConfig(cfg)
		if gerr != nil {
			fmt.Fprintln(os.Stderr, "child InitGormWithConfig:", gerr)
			os.Exit(4)
		}
		st, err = NewFromGorm(gdb)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "child NewFromGorm:", err)
		os.Exit(5)
	}

	migrationRegistryMu.Lock()
	for i, m := range migrationRegistry {
		if m.ID == t08MigrationID {
			origRun := m.Run
			m.Run = func(tx *gorm.DB) (int64, error) {
				f, ferr := os.OpenFile(counterFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
				if ferr == nil {
					_, _ = f.WriteString("run\n")
					_ = f.Close()
				}
				return origRun(tx)
			}
			migrationRegistry[i] = m
		}
	}
	migrationRegistryMu.Unlock()

	if rErr := st.RunMigrations(); rErr != nil {
		fmt.Fprintln(os.Stderr, "child RunMigrations error:", rErr)
		os.Exit(6)
	}
	_ = st.Close()
	fmt.Println("CHILD_MIGRATION_OK")
}

func TestT08MigrationTwoProcessesConcurrentRunOnce(t *testing.T) {
	dialects := []string{"sqlite"}
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		dialects = append(dialects, "postgres")
	}
	for _, d := range dialects {
		t.Run(d, func(t *testing.T) {
			var dbPath, pgDB string
			var st *Store
			if d == "postgres" {
				var pgCfg DBConfig
				st, pgCfg = t08migOpenPGIsolated(t, "2proc")
				pgDB = pgCfg.DBName
			} else {
				dbPath = filepath.Join(t.TempDir(), "two-proc.db")
				var err error
				st, err = New(dbPath)
				require.NoError(t, err)
			}
			_ = t08migBuildV1Fixture(t, d, st, false)
			require.NoError(t, st.Close())

			barrierFile := filepath.Join(t.TempDir(), "start.barrier")
			counterFile := filepath.Join(t.TempDir(), "body-counter.log")
			bin, err := os.Executable()
			require.NoError(t, err)

			mkCmd := func(outFile string) *exec.Cmd {
				cmd := exec.Command(bin, "-test.run=^TestT08MigrationTwoProcChildHelper$", "-test.v", "-test.timeout=90s")
				env := append(os.Environ(), "T08_MIG_CHILD=1", "T08_MIG_BARRIER="+barrierFile, "T08_MIG_COUNTER="+counterFile)
				if d == "postgres" {
					env = append(env, "T08_MIG_CHILD_PG_DB="+pgDB)
				} else {
					env = append(env, "T08_MIG_CHILD_SQLITE="+dbPath)
				}
				cmd.Env = env
				f, ferr := os.Create(outFile)
				require.NoError(t, ferr)
				cmd.Stdout = f
				cmd.Stderr = f
				return cmd
			}
			o1 := filepath.Join(t.TempDir(), "c1.out")
			o2 := filepath.Join(t.TempDir(), "c2.out")
			c1, c2 := mkCmd(o1), mkCmd(o2)
			require.NoError(t, c1.Start())
			require.NoError(t, c2.Start())
			require.NoError(t, os.WriteFile(barrierFile, []byte("go"), 0644))
			e1 := c1.Wait()
			e2 := c2.Wait()
			b1, _ := os.ReadFile(o1)
			b2, _ := os.ReadFile(o2)
			assert.NoError(t, e1, "child process 1 must exit 0; out=%s", string(b1))
			assert.NoError(t, e2, "child process 2 must exit 0; out=%s", string(b2))

			data, _ := os.ReadFile(counterFile)
			lines := strings.Count(strings.TrimSpace(string(data)), "run")
			assert.Equal(t, 1, lines, "migration.Run must execute EXACTLY ONCE across two concurrent OS processes")

			var st2 *Store
			if d == "postgres" {
				st2, err = NewWithConfig(t08tePGCfg(pgDB))
			} else {
				st2, err = New(dbPath)
			}
			require.NoError(t, err)
			defer st2.Close()
			var mCount int64
			require.NoError(t, st2.GormDB().Raw(`SELECT COUNT(*) FROM schema_migrations WHERE id = ?`, t08MigrationID).Row().Scan(&mCount))
			assert.Equal(t, int64(1), mCount)
			var rAffNull sql.NullInt64
			_ = st2.GormDB().Raw(`SELECT rows_affected FROM schema_migrations WHERE id = ?`, t08MigrationID).Row().Scan(&rAffNull)
			rAff := int64(-1)
			if rAffNull.Valid {
				rAff = rAffNull.Int64
			}
			assert.Equal(t, int64(5), rAff, "rows_affected records single conversion of 5 pending rows")
			var pendLeft int64
			require.NoError(t, st2.GormDB().Raw(`SELECT COUNT(*) FROM action_proposals WHERE status = 'pending'`).Row().Scan(&pendLeft))
			assert.Equal(t, int64(0), pendLeft)
		})
	}
}

func TestT08FreshDatabaseRegistersExactOneNewMigration17Total(t *testing.T) {
	dialects := []string{"sqlite"}
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		dialects = append(dialects, "postgres")
	}
	for _, d := range dialects {
		t.Run(d, func(t *testing.T) {
			st, _, _ := t08migOpenFreshForDialect(t, d)
			got := RegisteredMigrationIDs()
			want := append([]string{}, t08Base16MigrationIDs...)
			want = append(want, t08MigrationID)
			sort.Strings(got)
			sort.Strings(want)
			assert.Equal(t, 17, len(got), "exactly one new migration ID registered")
			assert.Equal(t, want, got, "registered migration IDs = base 16 + structured_v2_cutover_v1")

			applied := int64(0)
			require.NoError(t, st.GormDB().Raw(`SELECT COUNT(*) FROM schema_migrations`).Row().Scan(&applied))
			assert.Equal(t, int64(17), applied, "all 17 migrations applied on fresh DB")
			missing, mErr := st.MissingMigrations()
			assert.NoError(t, mErr)
			assert.Empty(t, missing)

			assert.True(t, st.GormDB().Migrator().HasColumn("action_proposals", "target_name"))
			assert.True(t, st.GormDB().Migrator().HasColumn("action_proposals", "telegram_message_id"))
			for _, c := range []string{"title", "summary", "data_reliability", "lang"} {
				assert.False(t, st.GormDB().Migrator().HasColumn("action_proposals", c), "fresh v2 DB never creates dropped column %s", c)
			}
		})
	}
}
