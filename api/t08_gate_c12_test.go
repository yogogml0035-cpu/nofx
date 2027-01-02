package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/agent"
	"nofx/auth"
	"nofx/harness"
	"nofx/manager"
	"nofx/store"
)

const t08GateMigID = "structured_v2_cutover_v1"

func t08gPGCfgForDB(dbName string) store.DBConfig {
	port := 5448
	if v := os.Getenv("NOFX_TEST_PG_PORT"); v != "" {
		fmt.Sscanf(v, "%d", &port)
	}
	return store.DBConfig{
		Type: store.DBTypePostgres, Host: os.Getenv("NOFX_TEST_PG_HOST"), Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: dbName, SSLMode: "disable",
	}
}

func t08gDualRun(t *testing.T, label string, fn func(t *testing.T, dialect string, st *store.Store, dbPath string, pgCfg store.DBConfig)) {
	t.Helper()
	dialects := []string{"sqlite"}
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		dialects = append(dialects, "postgres")
	}
	for _, d := range dialects {
		t.Run(d, func(t *testing.T) {
			var st *store.Store
			var dbPath string
			var pgCfg store.DBConfig
			if d == "postgres" {
				pgCfg = t08gPGCfgForDB(fmt.Sprintf("t08g_%s_%d", label, time.Now().UnixNano()))
				adminCfg := t08gPGCfgForDB(os.Getenv("NOFX_TEST_PG_DB"))
				adminDSN := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", adminCfg.Host, adminCfg.Port, adminCfg.User, adminCfg.Password, adminCfg.DBName)
				adminSQL, err := sql.Open("postgres", adminDSN)
				require.NoError(t, err)
				require.NoError(t, adminSQL.Ping())
				_, err = adminSQL.Exec(`CREATE DATABASE "` + pgCfg.DBName + `"`)
				require.NoError(t, err)
				t.Cleanup(func() {
					_, _ = adminSQL.Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, pgCfg.DBName)
					_, _ = adminSQL.Exec(`DROP DATABASE IF EXISTS "` + pgCfg.DBName + `"`)
					_ = adminSQL.Close()
				})
				st, err = store.NewWithConfig(pgCfg)
				require.NoError(t, err)
			} else {
				dbPath = filepath.Join(t.TempDir(), "t08g.db")
				var err error
				st, err = store.New(dbPath)
				require.NoError(t, err)
			}
			t.Cleanup(func() { _ = st.Close() })
			fn(t, d, st, dbPath, pgCfg)
		})
	}
}

func t08gExtraPool(t *testing.T, dialect, dbPath string, pgCfg store.DBConfig) *store.Store {
	t.Helper()
	var gdb *gorm.DB
	var err error
	if dialect == "postgres" {
		gdb, err = store.InitGormWithConfig(pgCfg)
	} else {
		gdb, err = store.InitGorm(dbPath)
	}
	require.NoError(t, err)
	pool, err := store.NewFromGorm(gdb)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

func t08gDo(srv *Server, method, path, token, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	srv.router.ServeHTTP(rec, req)
	return rec
}

func t08gDoHarness(t *testing.T, h *HarnessInternalHandler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	h.RegisterRoutes(router)
	data, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(method, path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func t08gBuildServer(t *testing.T, st *store.Store) (*Server, string) {
	t.Helper()
	t.Setenv("NOFX_HARNESS_URL", "")
	origSecret := append([]byte(nil), auth.JWTSecret...)
	auth.SetJWTSecret("t08-gate-test-secret-key-0123456789abcdef")
	t.Cleanup(func() { auth.JWTSecret = origSecret })
	u := &store.User{ID: "user-a", Email: "a@t08gate.example.com", PasswordHash: "x"}
	require.NoError(t, st.GormDB().Where(store.User{ID: "user-a"}).FirstOrCreate(u).Error)
	tok, err := auth.GenerateJWT("user-a", "a@t08gate.example.com")
	require.NoError(t, err)
	tm := manager.NewTraderManager()
	t.Cleanup(func() { tm.StopAll() })
	srv := NewServer(tm, st, nil, 0)
	ag := agent.New(tm, st, agent.DefaultConfig(), slog.Default())
	srv.RegisterAgentHandler(agent.NewWebHandler(ag, slog.Default()))
	srv.router.GET("/api/t08_post_probe", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	srv.router.GET("/t08_root_probe", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	return srv, tok
}

func t08gAssertMigrationGate503(t *testing.T, srv *Server, st *store.Store, token, label string) {
	t.Helper()
	type routeCase struct {
		method string
		path   string
		body   string
	}
	publicCases := []routeCase{
		{http.MethodGet, "/api/health", ""},
		{http.MethodPost, "/api/health", ""},
		{http.MethodGet, "/api/config", ""},
		{http.MethodGet, "/api/agent/health", ""},
		{http.MethodPost, "/api/agent/tasks", `{"request_id":"r1","message":"hi"}`},
		{http.MethodGet, "/api/agent/session", ""},
		{http.MethodPost, "/api/agent/proposals/prop_any/confirm", `{"option":"confirm","session_version":0}`},
		{http.MethodPost, "/api/agent/proposals/prop_any/cancel", `{"session_version":0}`},
		{http.MethodGet, "/api/t08_post_probe", ""},
		{http.MethodGet, "/t08_root_probe", ""},
	}
	for _, rc := range publicCases {
		rec := t08gDo(srv, rc.method, rc.path, token, rc.body)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s public route %s %s must return 503: %s", label, rc.method, rc.path, rec.Body.String())
		m := map[string]any{}
		if json.Unmarshal(rec.Body.Bytes(), &m) == nil {
			assert.Equal(t, "MIGRATION_INCOMPLETE", m["code"], "%s 503 body code on %s", label, rc.path)
			assert.Contains(t, m, "params")
			assert.NotContains(t, m, "error")
			assert.NotContains(t, m, "message")
		}
		assert.NotContains(t, rec.Body.String(), "id_broken")
		assert.NotContains(t, rec.Body.String(), "no such column")
		assert.NotContains(t, rec.Body.String(), "does not exist")
	}

	mtlsPaths := []routeCase{
		{http.MethodPost, "/api/internal/harness/tasks", "{}"},
		{http.MethodPost, "/api/internal/harness/tools/execute", "{}"},
		{http.MethodPost, "/api/internal/harness/credentials/issue", "{}"},
		{http.MethodPost, "/api/internal/harness/events", "{}"},
		{http.MethodGet, "/api/internal/harness/tasks/t_any/status", ""},
	}
	for _, rc := range mtlsPaths {
		rec := t08gDo(srv, rc.method, rc.path, "", rc.body)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s mTLS router route %s must return 503: %s", label, rc.path, rec.Body.String())
	}

	cfg := newAgentTaskHarnessConfig(st)
	cfg.Identity = fixedIdentity(harness.Identity{Service: harness.ServiceHarness})
	h := NewHarnessInternalHandler(cfg)
	toolBody := harnessEnvelope(harness.MsgToolExecute, "t_any", 1, harness.RoleAssistant, harness.ToolRequest{TaskID: "t_any", Attempt: 1, CallID: "c1", Name: "get_decisions", Params: json.RawMessage(`{}`)})
	directCases := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/tasks", harnessEnvelope(harness.MsgTaskAccept, "t_any", 1, harness.RoleAssistant, harnessTaskRegistration())},
		{http.MethodPost, "/tools/execute", toolBody},
		{http.MethodPost, "/credentials/issue", harnessEnvelope(harness.MsgCredentialIssue, "t_any", 1, harness.RoleAssistant, harness.CredentialRequest{TaskID: "t_any", Attempt: 1})},
		{http.MethodPost, "/events", harnessEnvelope(harness.MsgEventReturn, "t_any", 1, harness.RoleAssistant, harness.Event{TaskID: "t_any", Attempt: 1, Seq: 1, Type: "delta", Payload: json.RawMessage(`{"text":"x"}`)})},
		{http.MethodGet, "/tasks/t_any/status", nil},
	}
	for _, dc := range directCases {
		rec := t08gDoHarness(t, h, dc.method, dc.path, dc.body)
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code, "%s direct mTLS handler %s %s must return 503: %s", label, dc.method, dc.path, rec.Body.String())
		m := map[string]any{}
		if json.Unmarshal(rec.Body.Bytes(), &m) == nil {
			assert.Equal(t, "MIGRATION_INCOMPLETE", m["code"])
		}
	}
}

func TestT08MigrationGate503OnAllPublicAndMTLSRoutes(t *testing.T) {
	t08gDualRun(t, "gate503", func(t *testing.T, dialect string, st *store.Store, _ string, _ store.DBConfig) {
		srv, token := t08gBuildServer(t, st)
		healthy := t08gDo(srv, http.MethodGet, "/api/health", "", "")
		require.Equal(t, http.StatusOK, healthy.Code, "healthy baseline /api/health must be 200: %s", healthy.Body.String())
		healthyBody := map[string]any{}
		require.NoError(t, json.Unmarshal(healthy.Body.Bytes(), &healthyBody))
		require.Equal(t, "ok", healthyBody["status"], "healthy /api/health body contract preserved")

		t.Run("missing_migration_marker", func(t *testing.T) {
			require.NoError(t, st.GormDB().Exec(`DELETE FROM schema_migrations WHERE id = ?`, t08GateMigID).Error)
			t08gAssertMigrationGate503(t, srv, st, token, "missing_marker")
			missing, mErr := st.MissingMigrations()
			assert.NoError(t, mErr)
			assert.NotEmpty(t, missing, "MissingMigrations must report structured_v2_cutover_v1 missing")

			require.NoError(t, st.RunMigrations(), "re-applying migrations restores healthy gate")
			after := t08gDo(srv, http.MethodGet, "/api/health", "", "")
			assert.Equal(t, http.StatusOK, after.Code)
			ab := map[string]any{}
			require.NoError(t, json.Unmarshal(after.Body.Bytes(), &ab))
			assert.Equal(t, "ok", ab["status"])
			probe := t08gDo(srv, http.MethodGet, "/t08_root_probe", "", "")
			assert.Equal(t, http.StatusOK, probe.Code)
		})

		t.Run("missing_migrations_error_branch", func(t *testing.T) {
			require.NoError(t, st.GormDB().Exec(`ALTER TABLE schema_migrations RENAME COLUMN id TO id_broken`).Error)
			t08gAssertMigrationGate503(t, srv, st, token, "missing_migrations_err")
			_, mErr := st.MissingMigrations()
			assert.Error(t, mErr, "real MissingMigrations() returns non-nil error on broken marker table")

			require.NoError(t, st.GormDB().Exec(`ALTER TABLE schema_migrations RENAME COLUMN id_broken TO id`).Error)
			after := t08gDo(srv, http.MethodGet, "/api/health", "", "")
			assert.Equal(t, http.StatusOK, after.Code, "after restoring schema_migrations.id /api/health back to 200: %s", after.Body.String())
		})
	})
}

func t08gMakeV1Columns(t *testing.T, st *store.Store, deleteMarker bool) {
	t.Helper()
	db := st.GormDB()
	if db.Migrator().HasColumn("action_proposals", "target_name") {
		require.NoError(t, db.Exec(`ALTER TABLE action_proposals DROP COLUMN target_name`).Error)
	}
	legacy := map[string]string{
		"title": `TEXT NOT NULL DEFAULT ''`, "summary": `TEXT NOT NULL DEFAULT ''`,
		"data_reliability": `TEXT NOT NULL DEFAULT ''`, "lang": `TEXT NOT NULL DEFAULT 'zh'`,
	}
	for c, ddl := range legacy {
		if !db.Migrator().HasColumn("action_proposals", c) {
			require.NoError(t, db.Exec(`ALTER TABLE action_proposals ADD COLUMN `+c+` `+ddl).Error)
		}
	}
	if deleteMarker {
		require.NoError(t, db.Exec(`DELETE FROM schema_migrations WHERE id = ?`, t08GateMigID).Error)
	}
}

func t08gSeedStrategyAndTask(t *testing.T, st *store.Store) string {
	t.Helper()
	ctx := context.Background()
	u := &store.User{ID: "user-a", Email: "a@t08gate.example.com", PasswordHash: "x"}
	require.NoError(t, st.GormDB().Where(store.User{ID: "user-a"}).FirstOrCreate(u).Error)
	require.NoError(t, st.AIModel().Create("user-a", "model-user-a", "Model A", "deepseek", true, "sk-test-c12", ""))
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.RiskControl.BTCETHMaxLeverage = 5
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-c12", UserID: "user-a", Name: "C12 Strat", Config: string(rawCfg), Version: 1,
	}))
	taskID := "task_c12_" + uuid.NewString()[:8]
	gen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", store.AgentTaskChannelWeb)
	require.NoError(t, err)
	_, created, err := st.AgentTask().CreateTask(ctx, store.CreateAgentTaskRequest{
		ID: taskID, UserID: "user-a", Channel: store.AgentTaskChannelWeb, SessionGeneration: gen,
		RequestID: "req-" + taskID, RequestDigest: "dig-" + taskID, Role: store.AgentTaskRoleAssistant,
		ModelID: "model-user-a", InputJSON: `{"message":"调整杠杆","lang":"zh"}`,
		Deadline: time.Now().Add(10 * time.Minute).UTC(),
	})
	require.NoError(t, err)
	require.True(t, created)
	_, err = st.AgentTask().MarkRunning(ctx, taskID)
	require.NoError(t, err)
	return taskID
}

func t08gDraftRealStrategyUpdateCard(t *testing.T, st *store.Store, taskID string) (string, int64) {
	t.Helper()
	ctx := context.Background()
	ag := agent.New(nil, st, agent.DefaultConfig(), slog.Default())
	res, err := ag.ExecuteHarnessAssistantTool(ctx, harness.ToolRequest{
		TaskID: taskID, Attempt: 1, CallID: "call_" + uuid.NewString()[:8], Name: "manage_strategy",
		Params: json.RawMessage(`{"action":"update","strategy_id":"strat-c12","config":{"risk_control":{"btc_eth_max_leverage":12}}}`),
	})
	require.NoError(t, err)
	require.True(t, res.OK, "draft tool call OK: %s", string(res.Payload))
	gen, err := st.AgentTask().CurrentGeneration(ctx, "user-a", store.AgentTaskChannelWeb)
	require.NoError(t, err)
	pending, err := st.ActionProposal().ListPending(ctx, "user-a", store.AgentTaskChannelWeb, gen, 20)
	require.NoError(t, err)
	require.NotEmpty(t, pending, "real builder must persist pending strategy.update card")
	pid := pending[0].ID
	return pid, pending[0].ExpiresAt
}

func t08gSessionVersion(t *testing.T, srv *Server, token string) int64 {
	t.Helper()
	rec := performWorkspaceRequest(srv, http.MethodGet, "/api/agent/session", token, "")
	diag := ""
	if rec.Code != http.StatusOK {
		rows, lerr := srv.store.ActionProposal().ListRecentByGeneration(context.Background(), "user-a", store.AgentTaskChannelWeb, 0, 50)
		if lerr != nil {
			diag += " ListRecent err=" + lerr.Error()
		}
		for i := range rows {
			if _, perr := agent.ProjectProposalWire(srv.store, &rows[i], "user-a"); perr != nil {
				diag += fmt.Sprintf(" row %s project err=%v diff=%s warn=%s opt=%s res=%s", rows[i].ID, perr, rows[i].Diff, rows[i].Warnings, rows[i].Options, rows[i].Result)
			}
		}
	}
	require.Equal(t, http.StatusOK, rec.Code, "session fetch: %s diag=%s", rec.Body.String(), diag)
	m := map[string]any{}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &m))
	sv, _ := m["session_version"].(float64)
	return int64(sv)
}

func t08gInsertExecutingRowAndIntent(t *testing.T, st *store.Store, id, opID string) {
	t.Helper()
	_, _, err := st.ExecutionIntent().Prepare(&store.ExecutionIntent{
		ID: opID, ActionID: opID, AccountKey: "acct-c12-inflight", UserID: "user-a",
		Action: "close_long", Symbol: "ETHUSDT", Side: "LONG", AuthorizationMode: store.IntentAuthUserConfirmed,
	})
	require.NoError(t, err)
	resJSON, _ := json.Marshal(map[string]any{
		"operation_id": opID, "stage": store.IntentStageDispatching, "processed_at": time.Now().UnixMilli(),
		"payload": map[string]any{"operation_id": opID},
	})
	require.NoError(t, st.GormDB().Model(&store.ExecutionIntent{}).Where("id = ?", opID).Update("stage", store.IntentStageDispatching).Error)
	now := time.Now().UnixMilli()
	require.NoError(t, st.GormDB().Exec(
		`INSERT INTO action_proposals (id, user_id, channel, session_generation, task_id, object_type, object_id, object_version, action_kind, tool_name, args_json, diff, warnings, options, affected_set, parameter_digest, risk, expires_at, status, result, created_at, updated_at) VALUES (?, 'user-a', 'web', 0, '', 'trade', 'ex-c12', 1, 'trade.execute', 'draft_manual_trade', '{"symbol":"ETHUSDT"}', '[]', '[]', '[{"key":"confirm"}]', '[]', '', 'high', ?, 'executing', ?, ?, ?)`,
		id, now+300000, string(resJSON), now-100, now-50,
	).Error)
}

func t08gFreshSubStore(t *testing.T, dialect string) (*store.Store, string, store.DBConfig) {
	t.Helper()
	if dialect == "postgres" {
		cfg := t08gPGCfgForDB(fmt.Sprintf("t08g_sub_%d", time.Now().UnixNano()))
		adminCfg := t08gPGCfgForDB(os.Getenv("NOFX_TEST_PG_DB"))
		adminDSN := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", adminCfg.Host, adminCfg.Port, adminCfg.User, adminCfg.Password, adminCfg.DBName)
		adminSQL, err := sql.Open("postgres", adminDSN)
		require.NoError(t, err)
		_, err = adminSQL.Exec(`CREATE DATABASE "` + cfg.DBName + `"`)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = adminSQL.Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`, cfg.DBName)
			_, _ = adminSQL.Exec(`DROP DATABASE IF EXISTS "` + cfg.DBName + `"`)
			_ = adminSQL.Close()
		})
		st, err := store.NewWithConfig(cfg)
		require.NoError(t, err)
		return st, "", cfg
	}
	path := filepath.Join(t.TempDir(), "sub.db")
	st, err := store.New(path)
	require.NoError(t, err)
	return st, path, store.DBConfig{}
}

func TestT08C12MigrationFirstVsConfirmFirstOutcomes(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		t08gC12SeqBody(t, "sqlite")
	})
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		t.Run("postgres", func(t *testing.T) {
			t08gC12SeqBody(t, "postgres")
		})
	}
}

func t08gC12SeqBody(t *testing.T, dialect string) {
	t.Helper()
	t.Run("migration_first_then_late_confirm_and_cancel_409", func(t *testing.T) {
		st, path, cfg := t08gFreshSubStore(t, dialect)
		defer st.Close()
		srv, token := t08gBuildServer(t, st)
		stM := t08gExtraPool(t, dialect, path, cfg)
		taskID := t08gSeedStrategyAndTask(t, st)
		pid, origExp := t08gDraftRealStrategyUpdateCard(t, st, taskID)
		t08gInsertExecutingRowAndIntent(t, st, "p_c12_exec_1", "op_c12_exec_1")
		t08gMakeV1Columns(t, st, true)
		require.NoError(t, stM.RunMigrations())
		var statusAfterMig string
		require.NoError(t, st.GormDB().Raw(`SELECT status FROM action_proposals WHERE id = ?`, pid).Row().Scan(&statusAfterMig))
		assert.Equal(t, store.ProposalStatusSuperseded, statusAfterMig)

		sv := t08gSessionVersion(t, srv, token)
		var stratVerBefore int64
		require.NoError(t, st.GormDB().Raw(`SELECT version FROM strategies WHERE id = ?`, "strat-c12").Row().Scan(&stratVerBefore))
		proposalCountBefore := mustInt64Query(t, st, `SELECT COUNT(*) FROM action_proposals`)

		cRec := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pid+"/confirm", token,
			fmt.Sprintf(`{"option":"confirm","session_version":%d,"lang":"zh"}`, sv))
		assert.Equal(t, http.StatusConflict, cRec.Code, "late confirm on superseded card must be 409: %s", cRec.Body.String())
		cm := map[string]any{}
		require.NoError(t, json.Unmarshal(cRec.Body.Bytes(), &cm))
		assert.Equal(t, "PROPOSAL_ALREADY_RESOLVED", cm["code"])
		assert.Contains(t, cm, "params")
		assert.NotContains(t, cm, "error")

		caRec := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pid+"/cancel", token,
			fmt.Sprintf(`{"session_version":%d,"lang":"zh"}`, sv))
		assert.Equal(t, http.StatusConflict, caRec.Code, "late cancel on superseded card must be 409: %s", caRec.Body.String())

		var stratVerAfter int64
		require.NoError(t, st.GormDB().Raw(`SELECT version FROM strategies WHERE id = ?`, "strat-c12").Row().Scan(&stratVerAfter))
		expAfter := mustInt64Query(t, st, `SELECT expires_at FROM action_proposals WHERE id = ?`, pid)
		assert.Equal(t, stratVerBefore, stratVerAfter, "late confirm/cancel must not write strategy config")
		assert.Equal(t, origExp, expAfter, "superseded card expires_at unchanged")
		assert.Equal(t, proposalCountBefore, mustInt64Query(t, st, `SELECT COUNT(*) FROM action_proposals`), "late confirm/cancel creates zero new proposals")
		assert.Equal(t, int64(1), mustInt64Query(t, st, `SELECT COUNT(*) FROM action_proposals WHERE id = 'p_c12_exec_1' AND status = 'executing'`), "in-flight executing row preserved as executing")

		var evPayloads []string
		require.NoError(t, st.GormDB().Raw(`SELECT payload FROM agent_task_events WHERE type = 'action_proposal'`).Scan(&evPayloads).Error)
		for _, ep := range evPayloads {
			var em map[string]any
			if json.Unmarshal([]byte(ep), &em) == nil {
				assert.NotEqual(t, "pending", em["status"], "historical proposal event must not replay actionable pending status for superseded card")
			}
		}
	})

	t.Run("confirm_first_then_migration_preserves_result_and_operation_id", func(t *testing.T) {
		st, path, cfg := t08gFreshSubStore(t, dialect)
		defer st.Close()
		srv, token := t08gBuildServer(t, st)
		stM := t08gExtraPool(t, dialect, path, cfg)
		taskID := t08gSeedStrategyAndTask(t, st)
		pid, origExp := t08gDraftRealStrategyUpdateCard(t, st, taskID)
		sv := t08gSessionVersion(t, srv, token)
		t08gMakeV1Columns(t, st, true)
		stA := t08gExtraPool(t, dialect, path, cfg)
		agA := agent.New(nil, stA, agent.DefaultConfig(), slog.Default())
		resBefore, cErrBefore := agA.ConfirmProposal(t08gDomainCtx(), "user-a", pid, "confirm", "", "zh", sv)
		require.NoError(t, cErrBefore, "pre-migration confirm TX on pool A succeeds")
		require.NotNil(t, resBefore)
		require.Equal(t, agent.ProposalStatusConfirmed, resBefore.Status)
		opID := resBefore.OperationID
		require.NotEmpty(t, opID)

		require.NoError(t, stM.RunMigrations())
		var statusAfter, resultRaw string
		var expAfter int64
		require.NoError(t, st.GormDB().Raw(`SELECT status, COALESCE(result, ''), expires_at FROM action_proposals WHERE id = ?`, pid).Row().Scan(&statusAfter, &resultRaw, &expAfter))
		assert.Equal(t, store.ProposalStatusConfirmed, statusAfter, "migration preserves confirmed result")
		assert.Equal(t, origExp, expAfter)
		rm := map[string]any{}
		require.NoError(t, json.Unmarshal([]byte(resultRaw), &rm))
		assert.Equal(t, opID, rm["operation_id"], "stored operation_id matches first confirm result")
		assert.Equal(t, int64(2), mustInt64Query(t, st, `SELECT version FROM strategies WHERE id = ?`, "strat-c12"), "strategy version bumped once by confirm and untouched by migration")

		sv2 := t08gSessionVersion(t, srv, token)
		rRec := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pid+"/confirm", token,
			fmt.Sprintf(`{"option":"confirm","session_version":%d,"lang":"zh"}`, sv2))
		assert.Equal(t, http.StatusOK, rRec.Code, "repeat confirm after migration returns idempotent 200: %s", rRec.Body.String())
		rb := map[string]any{}
		require.NoError(t, json.Unmarshal(rRec.Body.Bytes(), &rb))
		assert.Equal(t, true, rb["already_processed"])
		assert.Equal(t, opID, rb["operation_id"])
	})
}

func TestT08C12ConcurrentConfirmAndMigrationBarrierRounds(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		t08gC12ConcurrentBody(t, "sqlite")
	})
	if os.Getenv("NOFX_TEST_PG_HOST") != "" {
		t.Run("postgres", func(t *testing.T) {
			t08gC12ConcurrentBody(t, "postgres")
		})
	}
}

func t08gC12ConcurrentBody(t *testing.T, dialect string) {
	t.Helper()
	for round := 0; round < 4; round++ {
		t.Run(fmt.Sprintf("round_%d", round), func(t *testing.T) {
			st, path, cfg := t08gFreshSubStore(t, dialect)
			defer st.Close()
			srv, token := t08gBuildServer(t, st)
			stM := t08gExtraPool(t, dialect, path, cfg)
			taskID := t08gSeedStrategyAndTask(t, st)
			pid, origExp := t08gDraftRealStrategyUpdateCard(t, st, taskID)
			t08gInsertExecutingRowAndIntent(t, st, "p_c12_exec_r", "op_c12_exec_r")
			sv := t08gSessionVersion(t, srv, token)
			t08gMakeV1Columns(t, st, true)
			stA := t08gExtraPool(t, dialect, path, cfg)
			agA := agent.New(nil, stA, agent.DefaultConfig(), slog.Default())

			verBefore := mustInt64Query(t, st, `SELECT version FROM strategies WHERE id = ?`, "strat-c12")

			startCh := make(chan struct{})
			var wg sync.WaitGroup
			wg.Add(2)
			var cRes *agent.ProposalExecutionResult
			var cErr error
			var migErr error
			go func() {
				defer wg.Done()
				<-startCh
				cRes, cErr = agA.ConfirmProposal(t08gDomainCtx(), "user-a", pid, "confirm", "", "zh", sv)
			}()
			go func() {
				defer wg.Done()
				<-startCh
				migErr = stM.RunMigrations()
			}()
			close(startCh)
			wg.Wait()

			require.NoError(t, migErr, "migration under concurrent confirm must succeed without error")
			var rowStatus string
			require.NoError(t, st.GormDB().Raw(`SELECT status FROM action_proposals WHERE id = ?`, pid).Row().Scan(&rowStatus))
			expAt := mustInt64Query(t, st, `SELECT expires_at FROM action_proposals WHERE id = ?`, pid)
			verAfter := mustInt64Query(t, st, `SELECT version FROM strategies WHERE id = ?`, "strat-c12")
			assert.Equal(t, origExp, expAt, "expires_at never rewritten during race")
			assert.Equal(t, int64(1), mustInt64Query(t, st, `SELECT COUNT(*) FROM action_proposals WHERE id = 'p_c12_exec_r' AND status = 'executing'`), "in-flight executing row stays executing")

			if cErr == nil {
				require.NotNil(t, cRes)
				assert.Equal(t, agent.ProposalStatusConfirmed, cRes.Status, "confirmed TX returns confirmed status, never fake confirmed")
				assert.Equal(t, store.ProposalStatusConfirmed, rowStatus, "committed confirm row must be confirmed (not superseded afterwards)")
				assert.Equal(t, verBefore+1, verAfter, "confirm-first commits exactly one config write")
			} else {
				assert.True(t, errors.Is(cErr, store.ErrProposalAlreadyResolved), "losing confirm returns ErrProposalAlreadyResolved, got %v", cErr)
				assert.Equal(t, store.ProposalStatusSuperseded, rowStatus, "migration-first row is superseded")
				assert.Equal(t, verBefore, verAfter, "migration-first rejects confirm with zero config writes")
			}
		})
	}
}

func mustInt64Query(t *testing.T, st *store.Store, q string, args ...any) int64 {
	t.Helper()
	var n int64
	require.NoError(t, st.GormDB().Raw(q, args...).Row().Scan(&n))
	return n
}

func TestT08C12UncommittedMigrationWindowGatesCallbacks(t *testing.T) {
	t08gDualRun(t, "c12window", func(t *testing.T, dialect string, st *store.Store, dbPath string, pgCfg store.DBConfig) {
		srv, _ := t08gBuildServer(t, st)
		stBlock := t08gExtraPool(t, dialect, dbPath, pgCfg)
		stMig := t08gExtraPool(t, dialect, dbPath, pgCfg)
		stRead := t08gExtraPool(t, dialect, dbPath, pgCfg)

		pid, _ := t08gSeedSimplePendingSQLRow(t, st, "p_c12_win_lock")
		t08gMakeV1Columns(t, st, true)

		txB := stBlock.GormDB().Begin()
		require.NoError(t, txB.Error)
		defer func() { _ = txB.Rollback().Error }()
		if dialect == "postgres" {
			require.NoError(t, txB.Exec(`SELECT id FROM action_proposals WHERE id = ? FOR UPDATE`, pid).Error)
		} else {
			require.NoError(t, txB.Exec(`UPDATE action_proposals SET updated_at = updated_at WHERE id = ?`, pid).Error)
		}

		done := make(chan error, 1)
		go func() {
			done <- stMig.RunMigrations()
		}()

		select {
		case mErr := <-done:
			t.Fatalf("migration finished while target pending row still locked by barrier tx (no mid-TX window created): err=%v", mErr)
		case <-time.After(250 * time.Millisecond):
		}

		missing, mErr := stRead.MissingMigrations()
		assert.NoError(t, mErr)
		assert.NotEmpty(t, missing, "during uncommitted migration MissingMigrations must be non-empty from other connection")

		healthRec := t08gDo(srv, http.MethodGet, "/api/health", "", "")
		assert.Equal(t, http.StatusServiceUnavailable, healthRec.Code, "GET /api/health must be 503 during uncommitted migration window")

		cfg := newAgentTaskHarnessConfig(stRead)
		cfg.Identity = fixedIdentity(harness.Identity{Service: harness.ServiceHarness})
		h := NewHarnessInternalHandler(cfg)
		toolRec := t08gDoHarness(t, h, http.MethodPost, "/tools/execute",
			harnessEnvelope(harness.MsgToolExecute, "t_late", 1, harness.RoleAssistant,
				harness.ToolRequest{TaskID: "t_late", Attempt: 1, CallID: "c_late", Name: "get_decisions", Params: json.RawMessage(`{}`)}))
		assert.Equal(t, http.StatusServiceUnavailable, toolRec.Code, "late Harness HandleToolExecute during uncommitted migration must be 503: %s", toolRec.Body.String())

		require.NoError(t, txB.Commit().Error)
		select {
		case mErr := <-done:
			require.NoError(t, mErr, "migration completes after lock release")
		case <-time.After(30 * time.Second):
			t.Fatal("migration did not complete within 30s after releasing row lock")
		}
		missingAfter, mErrAfter := stRead.MissingMigrations()
		assert.NoError(t, mErrAfter)
		assert.Empty(t, missingAfter)
		afterHealth := t08gDo(srv, http.MethodGet, "/api/health", "", "")
		assert.Equal(t, http.StatusOK, afterHealth.Code, "after commit /api/health returns 200 immediately")
	})
}

func t08gSeedSimplePendingSQLRow(t *testing.T, st *store.Store, id string) (string, int64) {
	t.Helper()
	now := time.Now().UnixMilli()
	exp := now + 300000
	cols := map[string]bool{}
	qProbe := `SELECT name FROM pragma_table_info('action_proposals')`
	if st.GormDB().Dialector.Name() == "postgres" {
		qProbe = `SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'action_proposals'`
	}
	rows, err := st.GormDB().Raw(qProbe).Rows()
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		cols[name] = true
	}
	require.NoError(t, rows.Err())
	vals := map[string]any{
		"id": id, "user_id": "user-a", "channel": "web", "session_generation": 0,
		"task_id": "", "object_type": "strategy", "object_id": "st_win", "object_version": 1,
		"action_kind": "strategy.create", "tool_name": "t", "args_json": `{"name":"WinCard"}`,
		"diff": "[]", "warnings": "[]", "options": `[{"key":"confirm"}]`, "affected_set": "[]",
		"parameter_digest": "dig-" + id, "risk": "low", "expires_at": exp, "status": "pending",
		"result": "", "created_at": now, "updated_at": now,
	}
	presentCols := make([]string, 0, len(vals))
	for k := range vals {
		if cols[k] {
			presentCols = append(presentCols, k)
		}
	}
	sort.Strings(presentCols)
	ph := make([]string, len(presentCols))
	args := make([]any, len(presentCols))
	for i, c := range presentCols {
		ph[i] = "?"
		args[i] = vals[c]
	}
	sqlQ := `INSERT INTO action_proposals (` + strings.Join(presentCols, ",") + `) VALUES (` + strings.Join(ph, ",") + `)`
	require.NoError(t, st.GormDB().Exec(sqlQ, args...).Error)
	return id, exp
}

func t08gDomainCtx() context.Context {
	ctx := context.Background()
	ctx = agent.WithStoreUserID(ctx, "user-a")
	ctx = agent.WithSessionPolicy(ctx, agent.SessionPolicy{Authenticated: true, CanExecuteTrade: true})
	ctx = agent.WithProposalChannel(ctx, store.AgentTaskChannelWeb)
	return ctx
}
