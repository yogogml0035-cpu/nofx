package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/agent"
	"nofx/auth"
	"nofx/manager"
	"nofx/mcp"
	"nofx/store"
)

func t06APILogPGConn(t *testing.T, st *store.Store, label string) {
	t.Helper()
	if st.GormDB().Dialector.Name() != "postgres" {
		return
	}
	var rows []map[string]any
	require.NoError(t, st.GormDB().Raw(
		`SELECT current_database() AS db_name, COALESCE(inet_server_addr()::text, 'local') AS addr, COALESCE(inet_server_port(), 0) AS port, pg_backend_pid() AS pid`,
	).Scan(&rows).Error)
	require.NotEmpty(t, rows)
	t.Logf("PG_LIVE_CONN label=%s database=%v server_addr=%v server_port=%v backend_pid=%v",
		label, rows[0]["db_name"], rows[0]["addr"], rows[0]["port"], rows[0]["pid"])
}

// openT06APIDualDBEnv builds a real Gin+JWT Server backed by an isolated SQLite
// file pair or an isolated PostgreSQL database pair (never shared PG DB).
func openT06APIDualDBEnv(t *testing.T, tag string, fn func(t *testing.T, srv *Server, peer *store.Store, ag *agent.Agent, tokenA string)) {
	t.Helper()
	runWithStore := func(t *testing.T, st, peer *store.Store) {
		t.Helper()
		gin.SetMode(gin.TestMode)
		origSecret := append([]byte(nil), auth.JWTSecret...)
		auth.SetJWTSecret("workspace-test-secret-key-0123456789")
		t.Cleanup(func() { auth.JWTSecret = origSecret })

		tokenA, err := auth.GenerateJWT("user-a", "a@example.com")
		require.NoError(t, err)
		for _, u := range []string{"user-a", "user-b"} {
			require.NoError(t, st.GormDB().Create(&store.User{
				ID: u, Email: u + "@example.com", PasswordHash: "x",
			}).Error)
			require.NoError(t, st.GormDB().Create(&store.Exchange{
				ID: "ex-" + u, UserID: u, Name: "Gate " + u, Type: "cex",
				ExchangeType: "gate", Enabled: true, AccountKey: "acct-" + u,
				APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
			}).Error)
			require.NoError(t, st.GormDB().Create(&store.AIModel{
				ID: "model-" + u, UserID: u, Name: "Model " + u, Provider: "deepseek",
				Enabled: true, APIKey: "sk-test", CustomModelName: "deepseek-chat",
				APIProtocol:     string(mcp.DefaultAPIProtocol("deepseek")),
				ContextWindow:   1_000_000,
				MaxOutputTokens: 65_536,
			}).Error)
			cfg := store.GetDefaultStrategyConfig("zh")
			cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
			cfg.Indicators.Klines.PrimaryCount = 20
			cfg.RiskControl.BTCETHMaxLeverage = 5
			rawCfg, err := json.Marshal(cfg)
			require.NoError(t, err)
			require.NoError(t, st.Strategy().Create(&store.Strategy{
				ID: "strat-" + u, UserID: u, Name: "Strategy " + u, Config: string(rawCfg),
			}))
			require.NoError(t, st.Strategy().Create(&store.Strategy{
				ID: "strat-" + u + "-unused", UserID: u, Name: "Unused " + u, Config: string(rawCfg),
			}))
		}
		require.NoError(t, st.GormDB().Create(&store.Trader{
			ID: "trader-a1", UserID: "user-a", Name: "Trader A1",
			AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
			InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false,
		}).Error)

		tm := manager.NewTraderManager()
		t.Cleanup(tm.StopAll)
		srv := NewServer(tm, st, nil, 0)
		ag := agent.New(tm, st, agent.DefaultConfig(), slog.Default())
		srv.RegisterAgentHandler(agent.NewWebHandler(ag, slog.Default()))
		t06APILogPGConn(t, st, tag)
		fn(t, srv, peer, ag, tokenA)
	}

	t.Run(tag+"/sqlite", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "t06-api-live.db")
		st1, err := store.New(dbPath)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st1.Close() })
		gdb2, err := store.InitGorm(dbPath)
		require.NoError(t, err)
		st2, err := store.NewFromGorm(gdb2)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st2.Close() })
		runWithStore(t, st1, st2)
	})
	t.Run(tag+"/postgres", func(t *testing.T) {
		host := os.Getenv("NOFX_TEST_PG_HOST")
		if host == "" {
			t.Skip("NOFX_TEST_PG_HOST not set")
		}
		port := 5432
		if p, err := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT")); err == nil && p > 0 {
			port = p
		}
		baseCfg := store.DBConfig{
			Type: store.DBTypePostgres, Host: host, Port: port,
			User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
			DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
		}
		isoDB := baseCfg.DBName + "_t06api_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
		adminGDB, err := store.InitGormWithConfig(baseCfg)
		require.NoError(t, err)
		admin, err := store.NewFromGorm(adminGDB)
		require.NoError(t, err)
		require.NoError(t, admin.GormDB().Exec(`CREATE DATABASE `+isoDB).Error)
		t.Cleanup(func() {
			_, _ = admin.GormDB().Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, isoDB).Rows()
			_ = admin.GormDB().Exec(`DROP DATABASE IF EXISTS ` + isoDB).Error
			_ = admin.Close()
		})
		cfg := baseCfg
		cfg.DBName = isoDB
		st1, err := store.NewWithConfig(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st1.Close() })
		st2, err := store.NewWithConfig(cfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st2.Close() })
		runWithStore(t, st1, st2)
	})
}

// t06APIParkedPreparedExec parks the live coordinator after TX1 commit while
// the execution intent is still 'prepared' (before CompareAndDispatch).
type t06APIParkedPreparedExec struct {
	st        *store.Store
	entered   chan struct{}
	release   chan struct{}
	enterOne  sync.Once
	relOne    sync.Once
	dispCalls atomic.Int32
}

func (f *t06APIParkedPreparedExec) releaseOnce() {
	f.relOne.Do(func() { close(f.release) })
}

func (f *t06APIParkedPreparedExec) ExecuteTradeProposal(_ context.Context, tx *gorm.DB, p *store.ActionProposal, _ string) (store.ProposalResult, error) {
	opID := "op_" + strings.TrimPrefix(p.ID, "prop_")
	_, _, err := store.NewExecutionIntentStore(tx).PrepareTx(tx, &store.ExecutionIntent{
		ID: opID, ActionID: opID, AccountKey: "acct-api-t06-park", UserID: p.UserID,
		Action: "close_long", Symbol: "ETHUSDT", Side: "LONG", AuthorizationMode: store.IntentAuthUserConfirmed,
	})
	return store.ProposalResult{OperationID: opID, Stage: store.IntentStagePrepared, RefreshScopes: []string{"positions"}}, err
}

func (f *t06APIParkedPreparedExec) DispatchTradeProposal(_ context.Context, _ string, row *store.ActionProposal) (store.ProposalResult, error) {
	f.dispCalls.Add(1)
	opID := "op_" + strings.TrimPrefix(row.ID, "prop_")
	f.enterOne.Do(func() { close(f.entered) })
	select {
	case <-f.release:
		if err := f.st.ExecutionIntent().MarkSent(opID, "ord-api-t06-live-1"); err != nil {
			return store.ProposalResult{}, err
		}
		return store.ProposalResult{
			OperationID: opID, Stage: store.IntentStageSent, RefreshScopes: []string{"positions"},
			Payload: map[string]any{"stage": store.IntentStageSent, "order_id": "ord-api-t06-live-1"},
		}, nil
	case <-time.After(15 * time.Second):
		return store.ProposalResult{OperationID: opID, Stage: store.IntentStageNotSent}, fmt.Errorf("parked live trade barrier timed out")
	}
}

func TestT06WebHTTPLivePreparedSurvivesSessionConfirmAndCancel(t *testing.T) {
	openT06APIDualDBEnv(t, "httpliveprep", func(t *testing.T, srv *Server, peer *store.Store, ag *agent.Agent, tokenA string) {
		exec := &t06APIParkedPreparedExec{
			st: srv.store, entered: make(chan struct{}), release: make(chan struct{}),
		}
		ag.SetTradeProposalExecutor(exec)

		now := time.Now().UTC()
		p := &store.ActionProposal{
			ID: "prop_http_live_prep_t06", UserID: "user-a", Channel: store.AgentTaskChannelWeb,
			SessionGeneration: 0, ObjectType: "trade", ObjectID: "ex-user-a",
			ActionKind: agent.ProposalActionTradeExecute, Options: `[{"key":"confirm"}]`,
			ArgsJSON: `{"action":"close_long"}`, Status: store.ProposalStatusPending,
			ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
		}
		require.NoError(t, srv.store.ActionProposal().Create(context.Background(), p))

		firstCh := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			firstCh <- performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ID+"/confirm", tokenA,
				`{"option":"confirm","session_version":0}`)
		}()
		select {
		case <-exec.entered:
		case <-time.After(10 * time.Second):
			exec.releaseOnce()
			t.Fatal("live coordinator did not enter DispatchTradeProposal")
		}
		defer exec.releaseOnce()

		opID := "op_" + strings.TrimPrefix(p.ID, "prop_")
		rawBefore, err := peer.ActionProposal().GetForUser(context.Background(), "user-a", p.ID)
		require.NoError(t, err)
		require.Equal(t, store.ProposalStatusExecuting, rawBefore.Status)
		intentBefore, err := peer.ExecutionIntent().Get(opID)
		require.NoError(t, err)
		require.NotNil(t, intentBefore)
		require.Equal(t, store.IntentStagePrepared, intentBefore.Stage)

		wSess := performWorkspaceRequest(srv, http.MethodGet, "/api/agent/session", tokenA, "")
		require.Equal(t, http.StatusOK, wSess.Code, wSess.Body.String())
		var sess struct {
			RecentProposals []struct {
				ProposalID string `json:"proposal_id"`
				Status     string `json:"status"`
			} `json:"recent_proposals"`
		}
		require.NoError(t, json.Unmarshal(wSess.Body.Bytes(), &sess))
		sessStatus := ""
		for _, c := range sess.RecentProposals {
			if c.ProposalID == p.ID {
				sessStatus = c.Status
			}
		}
		assert.Equal(t, "executing", sessStatus, "GET /api/agent/session must report live prepared trade executing")
		rawAfterSess, err := peer.ActionProposal().GetForUser(context.Background(), "user-a", p.ID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusExecuting, rawAfterSess.Status, "session read must not abort live trade in DB")
		intentAfterSess, err := peer.ExecutionIntent().Get(opID)
		require.NoError(t, err)
		assert.Equal(t, store.IntentStagePrepared, intentAfterSess.Stage, "session read must not CAS live prepared intent")

		confCh := make(chan *httptest.ResponseRecorder, 1)
		cancCh := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			confCh <- performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ID+"/confirm", tokenA,
				`{"option":"confirm","session_version":0}`)
		}()
		go func() {
			cancCh <- performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ID+"/cancel", tokenA,
				`{"session_version":0}`)
		}()
		for _, pair := range []struct {
			name string
			ch   <-chan *httptest.ResponseRecorder
		}{{"repeat_confirm", confCh}, {"cancel", cancCh}} {
			select {
			case w := <-pair.ch:
				assert.Equal(t, http.StatusConflict, w.Code, "%s during live prepared: %s", pair.name, w.Body.String())
				var body map[string]any
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
				assert.Equal(t, "PROPOSAL_ALREADY_RESOLVED", body["code"], "%s body=%s", pair.name, w.Body.String())
			case <-time.After(4 * time.Second):
				t.Fatalf("%s did not return promptly during live prepared", pair.name)
			}
			rawNow, gErr := peer.ActionProposal().GetForUser(context.Background(), "user-a", p.ID)
			require.NoError(t, gErr)
			assert.Equal(t, store.ProposalStatusExecuting, rawNow.Status, "DB status must remain executing after %s", pair.name)
		}

		exec.releaseOnce()
		select {
		case wFirst := <-firstCh:
			require.Equal(t, http.StatusOK, wFirst.Code, wFirst.Body.String())
			assert.Contains(t, wFirst.Body.String(), `"status":"confirmed"`, wFirst.Body.String())
			assert.Contains(t, wFirst.Body.String(), `"stage":"sent"`, wFirst.Body.String())
		case <-time.After(10 * time.Second):
			t.Fatal("first HTTP confirm did not finish after release")
		}
		assert.Equal(t, int32(1), exec.dispCalls.Load(), "live trade must dispatch exactly once")
		finalRow, err := peer.ActionProposal().GetForUser(context.Background(), "user-a", p.ID)
		require.NoError(t, err)
		assert.Equal(t, store.ProposalStatusConfirmed, finalRow.Status)
		dec, err := finalRow.DecodeResult()
		require.NoError(t, err)
		assert.Equal(t, store.IntentStageSent, dec.Stage)
		intentAfter, err := peer.ExecutionIntent().Get(opID)
		require.NoError(t, err)
		assert.Equal(t, store.IntentStageSent, intentAfter.Stage)

		wRepeat := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+p.ID+"/confirm", tokenA,
			`{"option":"confirm","session_version":0}`)
		require.Equal(t, http.StatusOK, wRepeat.Code, wRepeat.Body.String())
		assert.Contains(t, wRepeat.Body.String(), `"already_processed":true`)
		assert.Equal(t, int32(1), exec.dispCalls.Load())
	})
}

type t06CardFixture struct {
	id     string
	status string
	gen    int64
	opID   string
}

func createT06MatrixFixture(t *testing.T, st *store.Store, status string, gen int64) t06CardFixture {
	t.Helper()
	now := time.Now().UTC()
	fx := t06CardFixture{
		id:     "prop_mx_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16],
		status: status, gen: gen, opID: "op_mx_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12],
	}
	actionKind := agent.ProposalActionTraderStart
	objType, objID := "trader", "trader-a1"
	argsJSON := `{"trader_id":"trader-a1"}`
	if status == store.ProposalStatusExecuting {
		actionKind = agent.ProposalActionTradeExecute
		objType, objID = "trade", "ex-user-a"
		argsJSON = `{"action":"close_long"}`
	}
	res := store.ProposalResult{
		OperationID: fx.opID, Stage: store.IntentStageSent, ProcessedAt: now.UnixMilli(),
		RefreshScopes: []string{"traders"},
		Payload:       map[string]any{"status": "ok"},
	}
	switch status {
	case store.ProposalStatusFailed:
		res.Stage = store.IntentStageFailed
		res.Payload = map[string]any{"error": "账户已被占用，未启动", "error_user_safe": true}
	case store.ProposalStatusExecuting:
		res.Stage = store.IntentStagePrepared
		res.Payload = map[string]any{"operation_id": fx.opID}
	}
	rawRes, err := json.Marshal(res)
	require.NoError(t, err)
	if status == store.ProposalStatusPending {
		rawRes = nil
	}
	p := &store.ActionProposal{
		ID: fx.id, UserID: "user-a", Channel: store.AgentTaskChannelWeb,
		SessionGeneration: gen, ObjectType: objType, ObjectID: objID, ObjectVersion: 1,
		ActionKind: actionKind, Options: `[{"key":"confirm"}]`,
		ArgsJSON: argsJSON, Status: status, ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
	}
	if rawRes != nil {
		p.Result = string(rawRes)
	}
	require.NoError(t, st.ActionProposal().Create(context.Background(), p))
	if status == store.ProposalStatusExecuting {
		_, _, err := st.ExecutionIntent().Prepare(&store.ExecutionIntent{
			ID: fx.opID, ActionID: fx.opID, AccountKey: "acct-matrix-t06", UserID: "user-a",
			Action: "close_long", Symbol: "ETHUSDT", Side: "LONG", AuthorizationMode: store.IntentAuthUserConfirmed,
		})
		require.NoError(t, err)
	}
	return fx
}

func assertT06RowState(t *testing.T, st *store.Store, fx t06CardFixture, wantStatus, wantResult string, wantSessionGen int64, checkIntent bool) {
	t.Helper()
	row, err := st.ActionProposal().GetForUser(context.Background(), "user-a", fx.id)
	require.NoError(t, err)
	assert.Equal(t, wantStatus, row.Status, "card %s unexpected status", fx.id)
	assert.Equal(t, wantResult, row.Result, "card %s stored result changed unexpectedly", fx.id)
	assert.Equal(t, fx.gen, row.SessionGeneration, "card %s session_generation changed", fx.id)
	assert.Equal(t, wantSessionGen, mustCurrentGen(t, st), "session generation must not change")
	if checkIntent {
		intent, iErr := st.ExecutionIntent().Get(fx.opID)
		require.NoError(t, iErr)
		require.NotNil(t, intent)
		assert.Equal(t, store.IntentStagePrepared, intent.Stage, "executing card intent stage must stay prepared")
	}
}

func mustCurrentGen(t *testing.T, st *store.Store) int64 {
	t.Helper()
	gen, err := st.AgentTask().CurrentGeneration(context.Background(), "user-a", store.AgentTaskChannelWeb)
	require.NoError(t, err)
	return gen
}

func TestT06WebHTTPSessionVersionMatrixAcrossCardStatuses(t *testing.T) {
	openT06APIDualDBEnv(t, "svpmatrix", func(t *testing.T, srv *Server, peer *store.Store, ag *agent.Agent, tokenA string) {
		statuses := []string{
			store.ProposalStatusPending, store.ProposalStatusConfirmed, store.ProposalStatusFailed,
			store.ProposalStatusExpired, store.ProposalStatusSuperseded,
			store.ProposalStatusExecuting, store.ProposalStatusCancelled,
		}

		t.Run("presence_missing_null_negative_return_400_zero_mutation", func(t *testing.T) {
			for _, status := range statuses {
				t.Run(status, func(t *testing.T) {
					fx := createT06MatrixFixture(t, srv.store, status, 0)
					before, err := srv.store.ActionProposal().GetForUser(context.Background(), "user-a", fx.id)
					require.NoError(t, err)
					bodies := []string{
						`{"option":"confirm"}`,
						`{"option":"confirm","session_version":null}`,
						`{"option":"confirm","session_version":-1}`,
					}
					cancelBodies := []string{
						`{}`,
						`{"session_version":null}`,
						`{"session_version":-2}`,
					}
					for i := range bodies {
						wc := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+fx.id+"/confirm", tokenA, bodies[i])
						assert.Equal(t, http.StatusBadRequest, wc.Code, "confirm status=%s body=%s got: %s", status, bodies[i], wc.Body.String())
						assert.Contains(t, wc.Body.String(), `"SESSION_VERSION_REQUIRED"`)
						wk := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+fx.id+"/cancel", tokenA, cancelBodies[i])
						assert.Equal(t, http.StatusBadRequest, wk.Code, "cancel status=%s got: %s", status, wk.Body.String())
						assertT06RowState(t, peer, fx, before.Status, before.Result, 0, status == store.ProposalStatusExecuting)
					}
				})
			}
		})

		t.Run("stale_session_version_all_statuses_409_proposal_stale_zero_mutation", func(t *testing.T) {
			curGen := mustCurrentGen(t, srv.store)
			staleSV := curGen + 5
			for _, status := range statuses {
				t.Run(status+"_future_stale_sv", func(t *testing.T) {
					fx := createT06MatrixFixture(t, srv.store, status, curGen)
					before, err := peer.ActionProposal().GetForUser(context.Background(), "user-a", fx.id)
					require.NoError(t, err)
					wc := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+fx.id+"/confirm", tokenA,
						t06ProposalReqBody(map[string]any{"option": "confirm", "session_version": staleSV}))
					require.Equal(t, http.StatusConflict, wc.Code, "stale confirm status=%s body=%s", status, wc.Body.String())
					assert.Contains(t, wc.Body.String(), `"code":"PROPOSAL_STALE"`, wc.Body.String())
					assertT06RowState(t, peer, fx, before.Status, before.Result, curGen, status == store.ProposalStatusExecuting)

					wk := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+fx.id+"/cancel", tokenA,
						t06ProposalReqBody(map[string]any{"session_version": staleSV}))
					require.Equal(t, http.StatusConflict, wk.Code, "stale cancel status=%s body=%s", status, wk.Body.String())
					assert.Contains(t, wk.Body.String(), `"code":"PROPOSAL_STALE"`, wk.Body.String())
					assertT06RowState(t, peer, fx, before.Status, before.Result, curGen, status == store.ProposalStatusExecuting)
				})
			}
		})

		t.Run("valid_current_session_version_status_matrix", func(t *testing.T) {
			curGen := mustCurrentGen(t, srv.store)

			pConf := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"update","strategy_id":"strat-user-a-unused","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
			wConf := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pConf.ProposalID+"/confirm", tokenA,
				t06ProposalReqBody(map[string]any{"option": "confirm", "session_version": curGen}))
			require.Equal(t, http.StatusOK, wConf.Code, wConf.Body.String())
			assert.Contains(t, wConf.Body.String(), `"status":"confirmed"`)
			assert.NotContains(t, wConf.Body.String(), `"already_processed":true`)

			pCanc := triggerProposalViaTurn(t, ag, "manage_strategy", `{"action":"update","strategy_id":"strat-user-a-unused","config":{"risk_control":{"btc_eth_max_leverage":13}}}`)
			beforeCancRow, err := srv.store.ActionProposal().GetForUser(context.Background(), "user-a", pCanc.ProposalID)
			require.NoError(t, err)
			wCanc := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pCanc.ProposalID+"/cancel", tokenA,
				t06ProposalReqBody(map[string]any{"session_version": curGen}))
			require.Equal(t, http.StatusOK, wCanc.Code, wCanc.Body.String())
			assert.Contains(t, wCanc.Body.String(), `"status":"cancelled"`)
			assertT06RowState(t, peer, t06CardFixture{id: pCanc.ProposalID, gen: curGen},
				store.ProposalStatusCancelled, beforeCancRow.Result, curGen, false)

			type expectCase struct {
				status     string
				confCode   int
				confStatus string
				confCodeV  string
				cancCode   int
				cancCodeV  string
			}
			cases := []expectCase{
				{store.ProposalStatusConfirmed, 200, "confirmed", "", 409, "PROPOSAL_ALREADY_RESOLVED"},
				{store.ProposalStatusFailed, 200, "failed", "", 409, "PROPOSAL_ALREADY_RESOLVED"},
				{store.ProposalStatusExpired, 410, "", "PROPOSAL_EXPIRED", 410, "PROPOSAL_EXPIRED"},
				{store.ProposalStatusSuperseded, 409, "", "PROPOSAL_ALREADY_RESOLVED", 409, "PROPOSAL_ALREADY_RESOLVED"},
				{store.ProposalStatusExecuting, 409, "", "PROPOSAL_ALREADY_RESOLVED", 409, "PROPOSAL_ALREADY_RESOLVED"},
				{store.ProposalStatusCancelled, 409, "", "PROPOSAL_ALREADY_RESOLVED", 409, "PROPOSAL_ALREADY_RESOLVED"},
			}
			for _, tc := range cases {
				t.Run(tc.status, func(t *testing.T) {
					fx := createT06MatrixFixture(t, srv.store, tc.status, curGen)
					before, err := peer.ActionProposal().GetForUser(context.Background(), "user-a", fx.id)
					require.NoError(t, err)

					wc := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+fx.id+"/confirm", tokenA,
						t06ProposalReqBody(map[string]any{"option": "confirm", "session_version": curGen}))
					require.Equal(t, tc.confCode, wc.Code, "valid sv confirm on %s: %s", tc.status, wc.Body.String())
					if tc.confStatus != "" {
						var body map[string]any
						require.NoError(t, json.Unmarshal(wc.Body.Bytes(), &body))
						assert.Equal(t, tc.confStatus, body["status"], wc.Body.String())
						assert.Equal(t, true, body["already_processed"], wc.Body.String())
						if tc.status == store.ProposalStatusFailed {
							resMap, ok := body["result"].(map[string]any)
							require.True(t, ok, "failed repeat confirm result map required: %s", wc.Body.String())
							assert.Equal(t, "账户已被占用，未启动", resMap["error"], "failed repeat confirm must keep same clean reason")
						}
					}
					if tc.confCodeV != "" {
						assert.Contains(t, wc.Body.String(), `"code":"`+tc.confCodeV+`"`, wc.Body.String())
					}

					wc2 := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+fx.id+"/confirm", tokenA,
						t06ProposalReqBody(map[string]any{"option": "confirm", "session_version": curGen}))
					assert.Equal(t, tc.confCode, wc2.Code, "second confirm on %s: %s", tc.status, wc2.Body.String())
					if tc.confStatus == "failed" {
						assert.Equal(t, wc.Body.String(), wc2.Body.String(), "repeated failed confirms must return identical body")
					}

					wk := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+fx.id+"/cancel", tokenA,
						t06ProposalReqBody(map[string]any{"session_version": curGen}))
					require.Equal(t, tc.cancCode, wk.Code, "valid sv cancel on %s: %s", tc.status, wk.Body.String())
					if tc.cancCodeV != "" {
						assert.Contains(t, wk.Body.String(), `"code":"`+tc.cancCodeV+`"`, wk.Body.String())
					}
					assertT06RowState(t, peer, fx, before.Status, before.Result, curGen, tc.status == store.ProposalStatusExecuting)
				})
			}
		})

		t.Run("after_clear_stale_old_sv_and_superseded_code_mapping", func(t *testing.T) {
			curGen := mustCurrentGen(t, srv.store)
			preFixtures := make(map[string]t06CardFixture, len(statuses))
			for _, status := range statuses {
				preFixtures[status] = createT06MatrixFixture(t, srv.store, status, curGen)
			}
			wClear := performWorkspaceRequest(srv, http.MethodDelete,
				"/api/agent/session?session_version="+strconv.FormatInt(curGen, 10), tokenA, "")
			require.Equal(t, http.StatusOK, wClear.Code, wClear.Body.String())
			newGen := curGen + 1
			require.Equal(t, newGen, mustCurrentGen(t, srv.store))

			for _, status := range statuses {
				fx := preFixtures[status]
				before, err := peer.ActionProposal().GetForUser(context.Background(), "user-a", fx.id)
				require.NoError(t, err)
				if status == store.ProposalStatusPending {
					assert.Equal(t, store.ProposalStatusSuperseded, before.Status, "ClearSession must supersede gen-0 pending card")
				} else {
					assert.Equal(t, status, before.Status, "ClearSession must not alter non-pending card status %s", status)
				}
				wc := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+fx.id+"/confirm", tokenA,
					t06ProposalReqBody(map[string]any{"option": "confirm", "session_version": curGen}))
				require.Equal(t, http.StatusConflict, wc.Code, "stale sv=old confirm on %s must be 409: %s", status, wc.Body.String())
				assert.Contains(t, wc.Body.String(), `"code":"PROPOSAL_STALE"`, wc.Body.String())
				wk := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+fx.id+"/cancel", tokenA,
					t06ProposalReqBody(map[string]any{"session_version": curGen}))
				require.Equal(t, http.StatusConflict, wk.Code, "stale sv=old cancel on %s must be 409: %s", status, wk.Body.String())
				assert.Contains(t, wk.Body.String(), `"code":"PROPOSAL_STALE"`, wk.Body.String())
				assertT06RowState(t, peer, fx, before.Status, before.Result, newGen, status == store.ProposalStatusExecuting)
			}

			// Superseded-by-clear card with current session_version: confirm 409 PROPOSAL_STALE (card gen != session gen),
			// cancel 409 PROPOSAL_ALREADY_RESOLVED (non-pending switch default). Both HTTP 409.
			pBeforeClear := preFixtures[store.ProposalStatusPending]
			wcNew := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pBeforeClear.id+"/confirm", tokenA,
				t06ProposalReqBody(map[string]any{"option": "confirm", "session_version": newGen}))
			require.Equal(t, http.StatusConflict, wcNew.Code, wcNew.Body.String())
			assert.Contains(t, wcNew.Body.String(), `"code":"PROPOSAL_STALE"`, wcNew.Body.String())
			wkNew := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+pBeforeClear.id+"/cancel", tokenA,
				t06ProposalReqBody(map[string]any{"session_version": newGen}))
			require.Equal(t, http.StatusConflict, wkNew.Code, wkNew.Body.String())
			assert.Contains(t, wkNew.Body.String(), `"code":"PROPOSAL_ALREADY_RESOLVED"`, wkNew.Body.String())
		})
	})
}

func TestT06LegacyGoConfirmWithoutSessionVersionKeepsBehavior(t *testing.T) {
	openT06APIDualDBEnv(t, "legacygo", func(t *testing.T, srv *Server, _ *store.Store, ag *agent.Agent, _ string) {
		conf := createT06MatrixFixture(t, srv.store, store.ProposalStatusConfirmed, 0)
		r, err := ag.ConfirmProposal(context.Background(), "user-a", conf.id, agent.ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.True(t, r.AlreadyProcessed)
		assert.Equal(t, agent.ProposalStatusConfirmed, r.Status)

		fail := createT06MatrixFixture(t, srv.store, store.ProposalStatusFailed, 0)
		rf, err := ag.ConfirmProposal(context.Background(), "user-a", fail.id, agent.ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.True(t, rf.AlreadyProcessed)
		assert.Equal(t, agent.ProposalStatusFailed, rf.Status)

		exp := createT06MatrixFixture(t, srv.store, store.ProposalStatusExpired, 0)
		_, err = ag.ConfirmProposal(context.Background(), "user-a", exp.id, agent.ProposalOptionConfirm, "", "zh")
		assert.ErrorIs(t, err, store.ErrProposalExpired)

		exec := createT06MatrixFixture(t, srv.store, store.ProposalStatusExecuting, 0)
		_, err = ag.ConfirmProposal(context.Background(), "user-a", exec.id, agent.ProposalOptionConfirm, "", "zh")
		assert.ErrorIs(t, err, store.ErrProposalAlreadyResolved)
	})
}
