package store

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var t08Base16MigrationIDs = []string{
	"action_proposal_v1", "agent_tasks_v1", "decision_market_reference_v1", "evidence_ledger_v1",
	"execution_intent_v1", "grid_execution_v1", "management_period_contribution_v1", "position_management_v1",
	"recovery_state_v1", "stop_persistence_v1", "strategy_run_snapshot_v1", "strategy_v2_market_reference",
	"strategy_version_v1", "trader_run_strategy_version_v1", "trader_runtime_state_v1", "workspace_query_v1",
}

const t08MigrationID = "structured_v2_cutover_v1"

type t08migSeedRow struct {
	ID        string
	Status    string
	ExpiresAt int64
	UpdatedAt int64
	ArgsJSON  string
}

type t08migFixture struct {
	rows                 []t08migSeedRow
	pendingCount         int64
	expectedTarget       map[string]string
	expectedTGMsg        map[string]int64
	idxNamesBefore       []string
	intentIDs            []string
	outboundHits         *atomic.Int32
	expectBoundNonceFill bool
}

func t08migColumns(t *testing.T, st *Store, table string) map[string]bool {
	t.Helper()
	q := `SELECT name FROM pragma_table_info(?)`
	if st.GormDB().Dialector.Name() == "postgres" {
		q = `SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ?`
	}
	rows, err := st.GormDB().Raw(q, table).Rows()
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		out[name] = true
	}
	require.NoError(t, rows.Err())
	return out
}

func t08migExecSQLInsert(t *testing.T, st *Store, table string, present map[string]bool, vals map[string]any) {
	t.Helper()
	cols := make([]string, 0, len(vals))
	for k := range vals {
		if present[k] {
			cols = append(cols, k)
		}
	}
	sort.Strings(cols)
	ph := make([]string, len(cols))
	args := make([]any, len(cols))
	for i, c := range cols {
		ph[i] = "?"
		args[i] = vals[c]
	}
	sqlStr := `INSERT INTO ` + table + ` (` + strings.Join(cols, ",") + `) VALUES (` + strings.Join(ph, ",") + `)`
	require.NoError(t, st.GormDB().Exec(sqlStr, args...).Error, "insert into %s failed", table)
}

func t08migNewTask(t *testing.T, st *Store, id string) AgentTask {
	t.Helper()
	task, _, err := st.AgentTask().CreateTask(context.Background(), CreateAgentTaskRequest{
		ID: id, UserID: "user-a", Channel: AgentTaskChannelWeb, SessionGeneration: 0,
		RequestID: "req-" + id, RequestDigest: "digest-" + id, Role: AgentTaskRoleAssistant,
		InputJSON: `{"message":"mig"}`, Deadline: time.Now().Add(10 * time.Minute).UTC(),
	})
	require.NoError(t, err)
	return task
}

func t08migBuildV1Fixture(t *testing.T, dialect string, st *Store, dropExtraCols bool) *t08migFixture {
	t.Helper()
	db := st.GormDB()
	if db.Migrator().HasColumn("action_proposals", "target_name") {
		require.NoError(t, db.Exec(`ALTER TABLE action_proposals DROP COLUMN target_name`).Error)
	}
	legacyCols := map[string]string{
		"title":            `TEXT NOT NULL DEFAULT ''`,
		"summary":          `TEXT NOT NULL DEFAULT ''`,
		"data_reliability": `TEXT NOT NULL DEFAULT ''`,
		"lang":             `TEXT NOT NULL DEFAULT 'zh'`,
	}
	for c, ddl := range legacyCols {
		if !db.Migrator().HasColumn("action_proposals", c) {
			require.NoError(t, db.Exec(`ALTER TABLE action_proposals ADD COLUMN `+c+` `+ddl).Error)
		}
	}
	if dropExtraCols {
		if db.Migrator().HasColumn("action_proposals", "telegram_message_id") {
			require.NoError(t, db.Exec(`ALTER TABLE action_proposals DROP COLUMN telegram_message_id`).Error)
		}
		if db.Migrator().HasTable("telegram_configs") {
			if db.Migrator().HasColumn("telegram_configs", "bound_sender_id") {
				require.NoError(t, db.Exec(`ALTER TABLE telegram_configs DROP COLUMN bound_sender_id`).Error)
			}
			if db.Migrator().HasColumn("telegram_configs", "bound_nonce") {
				require.NoError(t, db.Exec(`ALTER TABLE telegram_configs DROP COLUMN bound_nonce`).Error)
			}
		}
	}
	require.NoError(t, db.Exec(`DELETE FROM schema_migrations WHERE id = ?`, t08MigrationID).Error)

	nowTime := time.Now().UTC()
	for _, uid := range []string{"user-a", "user-b"} {
		u := &User{ID: uid, Email: uid + "@example.com", PasswordHash: "x"}
		require.NoError(t, db.Where(User{ID: uid}).FirstOrCreate(u).Error)
	}
	for _, pair := range [][2]string{{"user-a", "web"}, {"user-b", "web"}, {"user-a", "telegram"}} {
		require.NoError(t, db.Exec(`INSERT INTO agent_sessions (user_id, channel, generation, updated_at) VALUES (?, ?, 0, ?) ON CONFLICT (user_id, channel) DO NOTHING`,
			pair[0], pair[1], nowTime).Error)
	}

	colsNow := t08migColumns(t, st, "action_proposals")
	wantBaseCols := []string{
		"id", "user_id", "channel", "session_generation", "task_id", "object_type", "object_id", "object_version",
		"action_kind", "tool_name", "args_json", "lang", "title", "summary", "diff", "warnings", "options", "affected_set",
		"parameter_digest", "risk", "data_reliability", "expires_at", "status", "result", "created_at", "updated_at", "telegram_message_id",
	}
	if !dropExtraCols {
		require.Len(t, colsNow, 27, "fixture must have exact 27 base v1 columns")
		for _, c := range wantBaseCols {
			require.True(t, colsNow[c], "fixture missing base v1 column %s", c)
		}
	} else {
		assert.False(t, colsNow["telegram_message_id"])
	}

	hits := &atomic.Int32{}
	fx := &t08migFixture{
		expectedTarget:       map[string]string{},
		expectedTGMsg:        map[string]int64{},
		outboundHits:         hits,
		expectBoundNonceFill: !dropExtraCols,
	}

	countSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(countSrv.Close)
	t.Setenv("GATE_API_BASE_PATH", countSrv.URL)
	t.Setenv("GATE_API_URL", countSrv.URL)

	now := nowTime.UnixMilli()
	hex64 := strings.Repeat("a", 64)
	addRow := func(id, uid, channel, status, actionKind, objType, objID string, expires, ts int64, argsJSON, diff, warnings, options, result string, tgMsg *int64, title, taskID string) {
		vals := map[string]any{
			"id": id, "user_id": uid, "channel": channel, "session_generation": int64(0),
			"task_id": taskID, "object_type": objType, "object_id": objID, "object_version": 1,
			"action_kind": actionKind, "tool_name": "draft_tool", "args_json": argsJSON,
			"lang": "zh", "title": title, "summary": "legacy summary " + id,
			"diff": diff, "warnings": warnings, "options": options, "affected_set": `[]`,
			"parameter_digest": ProposalParameterDigest(argsJSON), "risk": "medium",
			"data_reliability": "旧可靠性文本", "expires_at": expires, "status": status,
			"result": result, "created_at": ts, "updated_at": ts,
		}
		if tgMsg != nil {
			vals["telegram_message_id"] = *tgMsg
		}
		t08migExecSQLInsert(t, st, "action_proposals", colsNow, vals)
		fx.rows = append(fx.rows, t08migSeedRow{ID: id, Status: status, ExpiresAt: expires, UpdatedAt: ts, ArgsJSON: argsJSON})
		if status == ProposalStatusPending {
			fx.pendingCount++
		}
	}

	diffLegacy := `[{"field":"leverage","label":"杠杆标签","before":"5","after":"10"}]`
	warnLegacy := `["旧自由文本警告", {"code":"initial_balance_reset","label":"旧警告标签","params":{}}]`
	optLegacy := `[{"key":"confirm","style":"primary","label":"确认标签","description":"旧描述"},{"key":"cancel","style":"secondary","label":"取消"}]`

	tgMsg1 := int64(88001)
	tgEnv, _ := json.Marshal(map[string]any{
		"binding": map[string]any{"user_id": "user-a", "chat_id": 1001, "bound_at_nano": nowTime.UnixNano(), "bound_sender_id": 1001, "bind_nonce": "nonce_in_envelope"},
		"payload": map[string]any{"symbol": "ETHUSDT"}, "bot_self_id": 999,
	})
	addRow("m_pend_web_a", "user-a", "web", ProposalStatusPending, "trade.execute", "trade", "ex-1",
		now+300001, now-1000, `{"action":"open_long","symbol":"BTCUSDT"}`, diffLegacy, warnLegacy, optLegacy, "", nil, "旧标题 BTC", "")
	fx.expectedTarget["m_pend_web_a"] = "BTCUSDT"
	addRow("m_pend_web_b", "user-b", "web", ProposalStatusPending, "strategy.create", "strategy", "st-new",
		now+300002, now-900, `{"action":"create","name":"趋势策略卡"}`, diffLegacy, warnLegacy, optLegacy, "", nil, "确认创建策略「趋势策略卡」", "")
	fx.expectedTarget["m_pend_web_b"] = "趋势策略卡"
	addRow("m_pend_tg", "user-a", "telegram", ProposalStatusPending, "trade.execute", "trade", "ex-1",
		now+300003, now-800, string(tgEnv), diffLegacy, warnLegacy, optLegacy, "", &tgMsg1, "电报旧卡标题", "")
	fx.expectedTarget["m_pend_tg"] = "ETHUSDT"
	if !dropExtraCols {
		fx.expectedTGMsg["m_pend_tg"] = 88001
	}
	addRow("m_pend_title_fb", "user-a", "web", ProposalStatusPending, "trader.start", "trader", "tr-renamed",
		now+300004, now-700, `{}`, diffLegacy, warnLegacy, optLegacy, "", nil, "确认启动交易员「原卡冻结显示名」", "")
	fx.expectedTarget["m_pend_title_fb"] = "原卡冻结显示名"
	addRow("m_pend_web_c", "user-a", "web", ProposalStatusPending, "strategy.create", "strategy", "st-c",
		now+300005, now-600, `{"action":"create","name":"多余待确认卡"}`, diffLegacy, warnLegacy, optLegacy, "", nil, "多余待确认卡", "")
	fx.expectedTarget["m_pend_web_c"] = "多余待确认卡"

	for _, ex := range []struct{ id, opID string }{{"m_exec_prep", "op_t08mig_exec_prep"}, {"m_exec_disp", "op_t08mig_exec_disp"}} {
		_, _, err := st.ExecutionIntent().Prepare(&ExecutionIntent{
			ID: ex.opID, ActionID: ex.opID, AccountKey: "acct-t08mig-" + ex.id, UserID: "user-a",
			Action: "close_long", Symbol: "ETHUSDT", Side: "LONG", AuthorizationMode: IntentAuthUserConfirmed,
		})
		require.NoError(t, err)
		fx.intentIDs = append(fx.intentIDs, ex.opID)
		resJSON, _ := json.Marshal(map[string]any{
			"operation_id": ex.opID, "stage": "prepared", "processed_at": now,
			"payload": map[string]any{"operation_id": ex.opID, "account_key": hex64},
		})
		addRow(ex.id, "user-a", "web", ProposalStatusExecuting, "trade.execute", "trade", "ex-1",
			now+300010, now-500, `{"action":"close_long","symbol":"ETHUSDT"}`, diffLegacy, warnLegacy, optLegacy, string(resJSON), nil, "执行中卡", "")
		fx.expectedTarget[ex.id] = "ETHUSDT"
	}
	require.NoError(t, db.Exec(`UPDATE execution_intents SET stage = ? WHERE id = ?`, IntentStageDispatching, "op_t08mig_exec_disp").Error)

	ciRes, _ := json.Marshal(map[string]any{
		"operation_id": "op_ci_mig", "stage": "close_incomplete", "processed_at": now,
		"payload": map[string]any{
			"symbol": "BTCUSDT", "remaining_quantity": 0.25, "account_key": hex64,
			"error": "RAW_CLOSE_ERR_LEAK", "protection_error": "RAW_PROT_ERR_LEAK",
			"remaining": map[string]any{"remaining_quantity": 0.25, "read_error": "RAW_READ_ERR"},
		},
	})
	addRow("m_conf_ci", "user-a", "web", ProposalStatusConfirmed, "trade.execute", "trade", "ex-1",
		now+100001, now-400, `{"symbol":"BTCUSDT"}`, diffLegacy, warnLegacy, optLegacy, string(ciRes), nil, "部分平仓旧卡", "task_comp_1")
	fx.expectedTarget["m_conf_ci"] = "BTCUSDT"

	duRes, _ := json.Marshal(map[string]any{
		"operation_id": "op_du_mig", "stage": "failed", "code": "delivery_unconfirmed", "processed_at": now,
		"payload": map[string]any{"code": "delivery_unconfirmed", "error": "zh / en bilingual", "error_user_safe": true, "account_key": hex64},
	})
	tgMsgDU := int64(88002)
	addRow("m_fail_du", "user-a", "telegram", ProposalStatusFailed, "trader.start", "trader", "tr-1",
		now+100002, now-390, `{"name":"短线"}`, diffLegacy, warnLegacy, optLegacy, string(duRes), &tgMsgDU, "短线", "task_comp_1")
	fx.expectedTarget["m_fail_du"] = "短线"
	if !dropExtraCols {
		fx.expectedTGMsg["m_fail_du"] = 88002
	}

	busyRes, _ := json.Marshal(map[string]any{
		"operation_id": "op_busy_mig", "stage": "failed", "processed_at": now,
		"payload": map[string]any{"error": "ACCOUNT_BUSY untrusted raw chain", "error_user_safe": false, "account_key": hex64},
	})
	addRow("m_fail_busy", "user-a", "web", ProposalStatusFailed, "trader.start", "trader", "tr-2",
		now+100003, now-380, `{"name":"Beta"}`, diffLegacy, warnLegacy, optLegacy, string(busyRes), nil, "Beta", "")
	fx.expectedTarget["m_fail_busy"] = "Beta"

	for i, stName := range []string{ProposalStatusCancelled, ProposalStatusExpired, ProposalStatusSuperseded} {
		addRow("m_term_"+stName, "user-a", "web", stName, "trader.stop", "trader", "tr-t",
			now+100020+int64(i), now-370+int64(i), `{"name":"终态"}`, diffLegacy, warnLegacy, optLegacy,
			`{"stage":"cancelled","payload":{"account_key":"`+hex64+`","note":"keep"}}`, nil, "终态卡", "")
		fx.expectedTarget["m_term_"+stName] = "终态"
	}

	require.NoError(t, db.Create(&Trader{
		ID: "tr-renamed", UserID: "user-a", Name: "现库后来改的名", AIModelID: "m1", ExchangeID: "e1", StrategyID: "s1",
	}).Error)

	if db.Migrator().HasTable("telegram_configs") {
		tgCols := t08migColumns(t, st, "telegram_configs")
		t08migExecSQLInsert(t, st, "telegram_configs", tgCols, map[string]any{
			"id": 1, "bot_token": "tok", "chat_id": 1001, "username": "u1", "bound_sender_id": int64(1001),
			"bound_nonce": "", "bound_at": nowTime, "language": "zh", "created_at": nowTime, "updated_at": nowTime,
		})
		t08migExecSQLInsert(t, st, "telegram_configs", tgCols, map[string]any{
			"id": 2, "bot_token": "tok2", "chat_id": 0, "username": "u2", "bound_sender_id": nil,
			"bound_nonce": "", "language": "zh", "created_at": nowTime, "updated_at": nowTime,
		})
		t08migExecSQLInsert(t, st, "telegram_configs", tgCols, map[string]any{
			"id": 3, "bot_token": "tok3", "chat_id": 1003, "username": "u3", "bound_sender_id": int64(1003),
			"bound_nonce": "existing_nonce_keep_me_01", "bound_at": nowTime, "language": "zh", "created_at": nowTime, "updated_at": nowTime,
		})
	}

	task2 := t08migNewTask(t, st, "task_uncomp_mig")
	evSeeds := []struct {
		seq  int
		typ  string
		body string
	}{
		{3, "tool_result", `{"call_id":"u2","name":"get_balance","args":"{\"a\":1}","ok":true,"state":"completed","result":"{\"error\":\"biz denied u2\"}"}`},
		{1, "tool_granted", `{"call_id":"u1","name":"get_decisions"}`},
		{4, "action_proposal", `{"proposal_id":"m_pend_web_a","status":"pending","title":"旧标题 BTC"}`},
		{2, "tool_result", `{"call_id":"u1","name":"get_decisions","ok":true,"state":"completed","result":"{\"count\":2}"}`},
		{5, "delta", `{"text":"正文 保留 "}`},
	}
	for _, ev := range evSeeds {
		require.NoError(t, db.Exec(
			`INSERT INTO agent_task_events (task_id, seq, attempt, source_seq, type, payload, size_bytes, created_at) VALUES (?, ?, 1, ?, ?, ?, ?, ?)`,
			task2.ID, ev.seq, int64(100+ev.seq), ev.typ, ev.body, len(ev.body), nowTime.Add(time.Duration(ev.seq)*time.Millisecond),
		).Error)
	}
	require.NoError(t, db.Exec(`UPDATE agent_tasks SET last_seq = 5, event_count = 5, snapshot_seq = 0 WHERE id = ?`, task2.ID).Error)

	t08migNewTask(t, st, "task_comp_1")
	require.NoError(t, db.Exec(
		`UPDATE agent_tasks SET status = ?, terminal_committed_at = ?, snapshot_seq = 8, last_seq = 8, event_count = 8, snapshot_json = ? WHERE id = ?`,
		AgentTaskCompleted, nowTime, t08LegacySnapshotGolden, "task_comp_1",
	).Error)

	var idxRows []string
	if dialect == "postgres" {
		require.NoError(t, db.Raw(`SELECT indexname FROM pg_indexes WHERE tablename = 'action_proposals'`).Scan(&idxRows).Error)
	} else {
		require.NoError(t, db.Raw(`SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='action_proposals' AND name NOT LIKE 'sqlite_%'`).Scan(&idxRows).Error)
	}
	sort.Strings(idxRows)
	fx.idxNamesBefore = idxRows
	return fx
}
