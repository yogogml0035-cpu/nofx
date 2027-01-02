package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"gorm.io/gorm/clause"

	"nofx/auth"
	"nofx/kernel"
	"nofx/manager"
	"nofx/mcp"
	"nofx/store"
	gateadapter "nofx/trader/gate"
	"nofx/trader/gate/gatefake"
)

func t06F01Rand(n int) string {
	s := strings.ReplaceAll(uuid.NewString(), "-", "")
	if len(s) > n {
		return s[:n]
	}
	return s
}

func t06F01Stores(t *testing.T, fn func(t *testing.T, primary, peer *store.Store)) {
	t.Helper()
	t.Setenv("NOFX_EXECUTION_VOLUME", "")
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())

	t.Run("sqlite", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "t06f01.db")
		st1, err := store.New(dbPath)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st1.Close() })
		gdb2, err := store.InitGorm(dbPath)
		require.NoError(t, err)
		st2, err := store.NewFromGorm(gdb2)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st2.Close() })
		fn(t, st1, st2)
	})

	t.Run("postgres", func(t *testing.T) {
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
		adminGDB, err := store.InitGormWithConfig(baseCfg)
		require.NoError(t, err)
		isoDB := "t06f01_" + t06F01Rand(16)
		require.NoError(t, adminGDB.Exec(`CREATE DATABASE "`+isoDB+`"`).Error)
		adminSQL, err := adminGDB.DB()
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = adminGDB.Exec(`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = ? AND pid <> pg_backend_pid()`, isoDB).Error
			_ = adminGDB.Exec(`DROP DATABASE IF EXISTS "` + isoDB + `"`).Error
			_ = adminSQL.Close()
		})
		pgCfg := baseCfg
		pgCfg.DBName = isoDB
		st1, err := store.NewWithConfig(pgCfg)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st1.Close() })
		gdb2, err := store.InitGormWithConfig(pgCfg)
		require.NoError(t, err)
		st2, err := store.NewFromGorm(gdb2)
		require.NoError(t, err)
		t.Cleanup(func() { _ = st2.Close() })
		for _, st := range []*store.Store{st1, st2} {
			sdb, derr := st.GormDB().DB()
			require.NoError(t, derr)
			sdb.SetMaxOpenConns(30)
			sdb.SetMaxIdleConns(5)
		}
		fn(t, st1, st2)
	})
}

type t06F01GateConfig struct {
	Contract    string
	Size        string
	Entry       string
	Mark        string
	Quanto      string
	AcctTotal   string
	PriceOrders []map[string]interface{}
}

type t06F01GateServer struct {
	srv *httptest.Server
	cfg t06F01GateConfig

	mu              sync.Mutex
	posFailStatus   int
	posFailBody     string
	orderRejectBody string
	orderPosts      atomic.Int32
	amends          atomic.Int32
	pricePosts      atomic.Int32
	cancels         atomic.Int32
}

func newT06F01GateServer(t *testing.T, cfg t06F01GateConfig) *t06F01GateServer {
	t.Helper()
	fakeWS := gatefake.New()
	t.Cleanup(fakeWS.Close)
	g := &t06F01GateServer{cfg: cfg}
	g.srv = httptest.NewServer(http.HandlerFunc(g.handle))
	t.Cleanup(g.srv.Close)
	t.Setenv("GATE_API_BASE_PATH", g.srv.URL+"/api/v4")
	t.Setenv("GATE_WS_URL", fakeWS.WSURL)
	return g
}

func (g *t06F01GateServer) setPosFail(status int, body string) {
	g.mu.Lock()
	g.posFailStatus, g.posFailBody = status, body
	g.mu.Unlock()
}

func (g *t06F01GateServer) setOrderReject(body string) {
	g.mu.Lock()
	g.orderRejectBody = body
	g.mu.Unlock()
}

func (g *t06F01GateServer) writeCounts() (orderPosts, amends, pricePosts, cancels int32) {
	return g.orderPosts.Load(), g.amends.Load(), g.pricePosts.Load(), g.cancels.Load()
}

func (g *t06F01GateServer) posMap() map[string]interface{} {
	return map[string]interface{}{
		"user": 58001, "contract": g.cfg.Contract, "size": g.cfg.Size,
		"entry_price": g.cfg.Entry, "mark_price": g.cfg.Mark,
		"leverage": "5", "lever": "5", "mode": "single", "pos_margin_mode": "cross",
		"open_time": 1700000000, "liq_price": "0", "unrealised_pnl": "0",
	}
}

func (g *t06F01GateServer) handle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	p := strings.TrimPrefix(r.URL.Path, "/api/v4")
	write := func(v interface{}) { _ = json.NewEncoder(w).Encode(v) }

	switch {
	case r.Method == http.MethodPost && p == "/futures/usdt/orders":
		g.orderPosts.Add(1)
		g.mu.Lock()
		reject := g.orderRejectBody
		g.mu.Unlock()
		if reject != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, reject)
			return
		}
		write(map[string]interface{}{
			"id": 123, "status": "filled", "finish_as": "filled", "left": "0",
			"fill_price": g.cfg.Mark, "size": g.cfg.Size, "contract": g.cfg.Contract,
		})
	case r.Method == http.MethodGet && p == "/futures/usdt/positions":
		g.mu.Lock()
		st, body := g.posFailStatus, g.posFailBody
		g.mu.Unlock()
		if st != 0 {
			w.WriteHeader(st)
			_, _ = io.WriteString(w, body)
			return
		}
		write([]map[string]interface{}{g.posMap()})
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/futures/usdt/positions/"):
		write(g.posMap())
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/futures/usdt/contracts/"):
		write(map[string]interface{}{
			"name": g.cfg.Contract, "type": "direct", "quanto_multiplier": g.cfg.Quanto,
			"order_size_min": "0.1", "order_size_max": "10000000", "market_order_size_max": "8000000",
			"enable_decimal": true, "order_price_round": "0.01", "leverage_min": "1", "leverage_max": "100",
			"mark_price": g.cfg.Mark, "last_price": g.cfg.Mark,
		})
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/futures/usdt/tickers"):
		write([]map[string]interface{}{{
			"contract": g.cfg.Contract, "last": g.cfg.Mark, "mark_price": g.cfg.Mark,
			"index_price": g.cfg.Mark, "highest_bid": g.cfg.Mark, "lowest_ask": g.cfg.Mark,
		}})
	case r.Method == http.MethodGet && p == "/futures/usdt/accounts":
		write(map[string]interface{}{
			"user": 58001, "currency": "USDT", "available": g.cfg.AcctTotal,
			"total": g.cfg.AcctTotal, "unrealised_pnl": "0",
		})
	case r.Method == http.MethodGet && p == "/account/detail":
		write(map[string]interface{}{"user_id": 58001})
	case r.Method == http.MethodGet && p == "/wallet/total_balance":
		write(map[string]interface{}{
			"total": map[string]interface{}{
				"currency": "USDT", "amount": g.cfg.AcctTotal, "borrowed": "0", "unrealised_pnl": "0",
			},
		})
	case r.Method == http.MethodGet && p == "/futures/usdt/orders":
		write([]interface{}{})
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/futures/usdt/orders/"):
		write(map[string]interface{}{
			"id": 123, "status": "finished", "finish_as": "filled", "left": "0",
			"fill_price": g.cfg.Mark, "size": g.cfg.Size, "contract": g.cfg.Contract,
		})
	case r.Method == http.MethodGet && p == "/futures/usdt/price_orders":
		out := g.cfg.PriceOrders
		if out == nil {
			out = []map[string]interface{}{}
		}
		write(out)
	case r.Method == http.MethodPost && p == "/futures/usdt/price_orders":
		g.pricePosts.Add(1)
		write(map[string]interface{}{"id": 9901, "id_string": "9901"})
	case r.Method == http.MethodPut && strings.HasPrefix(p, "/futures/usdt/price_orders/amend/"):
		g.amends.Add(1)
		write(map[string]interface{}{"id": 821, "id_string": "821"})
	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/futures/usdt/price_orders"):
		g.cancels.Add(1)
		write(map[string]interface{}{})
	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/futures/usdt/orders"):
		g.cancels.Add(1)
		write([]interface{}{})
	default:
		w.WriteHeader(http.StatusNotFound)
		write(map[string]interface{}{"label": "NOT_FOUND", "message": "unhandled " + r.Method + " " + p})
	}
}

func t06F01SeedAndAgent(t *testing.T, st *store.Store, exID string) (*Agent, string) {
	t.Helper()
	uid := "user-a"
	require.NoError(t, st.GormDB().Clauses(clause.OnConflict{DoNothing: true}).Create(&store.User{
		ID: uid, Email: uid + "@t06f01.local", PasswordHash: "x",
	}).Error)
	modelID := "model-" + uid
	require.NoError(t, st.AIModel().Create(uid, modelID, "T06F01Model", "deepseek", true, "sk-test-t06f01-key", ""))
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", modelID).
		UpdateColumns(map[string]interface{}{"context_window": 1000000, "max_output_tokens": 65536}).Error)
	require.NoError(t, st.GormDB().Clauses(clause.OnConflict{DoNothing: true}).Create(&store.Exchange{
		ID: exID, UserID: uid, Name: "Gate " + exID, Type: "cex", ExchangeType: "gate", Enabled: true,
		AccountKey: "t06f01-acct-key-" + t06F01Rand(8),
		APIKey:     "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT"}
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-" + exID, UserID: uid, Name: "T06F01 Strat " + exID, Config: string(raw),
	}))

	tm := manager.NewTraderManager()
	ag := New(tm, st, DefaultConfig(), slog.Default())
	t.Cleanup(func() {
		ag.Stop()
		for _, tr := range tm.GetAllTraders() {
			tr.Stop()
		}
		tm.StopAll()
	})
	return ag, uid
}

func t06F01WebHTTPServer(t *testing.T, ag *Agent) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	origSecret := append([]byte(nil), auth.JWTSecret...)
	auth.SetJWTSecret("t06f01-jwt-secret-0123456789abcdef")
	t.Cleanup(func() { auth.JWTSecret = origSecret })

	jwtAuth := func(c *gin.Context) {
		parts := strings.Split(c.GetHeader("Authorization"), " ")
		if len(parts) != 2 || parts[0] != "Bearer" || auth.IsTokenBlacklisted(parts[1]) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
			c.Abort()
			return
		}
		claims, err := auth.ValidateJWT(parts[1])
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid token"})
			c.Abort()
			return
		}
		c.Set("user_id", claims.UserID)
		c.Next()
	}
	wrapAuthed := func(fn func(http.ResponseWriter, *http.Request)) gin.HandlerFunc {
		return func(c *gin.Context) {
			uid := c.GetString("user_id")
			ctx := WithStoreUserID(c.Request.Context(), uid)
			ctx = WithSessionPolicy(ctx, SessionPolicy{Authenticated: true, CanExecuteTrade: true})
			fn(c.Writer, c.Request.WithContext(ctx))
		}
	}
	wh := NewWebHandler(ag, slog.Default())
	r := gin.New()
	r.POST("/api/agent/proposals/:id/confirm", jwtAuth, wrapAuthed(wh.HandleConfirmProposal))
	r.GET("/api/agent/session", jwtAuth, wrapAuthed(wh.HandleGetSession))
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv
}

func t06F01JWT(t *testing.T, uid string) string {
	t.Helper()
	tok, err := auth.GenerateJWT(uid, uid+"@t06f01.local")
	require.NoError(t, err)
	return tok
}

func t06F01HTTP(t *testing.T, srv *httptest.Server, method, path, token string, body any) (int, string, map[string]interface{}) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		rd = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, srv.URL+path, rd)
	require.NoError(t, err)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	m := map[string]interface{}{}
	require.NoError(t, json.Unmarshal(data, &m), "HTTP body must be JSON: %s", string(data))
	return resp.StatusCode, string(data), m
}

func t06F01CreateCard(t *testing.T, ag *Agent, st *store.Store, uid, lang string, args map[string]any) string {
	t.Helper()
	rawArgs, err := json.Marshal(args)
	require.NoError(t, err)
	ctx := WithStoreUserID(context.Background(), uid)
	ctx = WithSessionPolicy(ctx, SessionPolicy{Authenticated: true, CanExecuteTrade: true})
	raw := ag.handleToolCall(ctx, uid, SessionUserIDFromKey(uid), lang, mcp.ToolCall{
		ID: "call_" + t06F01Rand(8), Type: "function",
		Function: mcp.ToolCallFunction{Name: "execute_trade", Arguments: string(rawArgs)},
	})
	var parsed struct {
		Status   string         `json:"status"`
		Proposal ActionProposal `json:"proposal"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &parsed), "tool raw=%s", raw)
	require.Equal(t, "pending_confirmation", parsed.Status, "tool raw=%s", raw)
	require.NotEmpty(t, parsed.Proposal.ProposalID)
	row, err := st.ActionProposal().GetForUser(context.Background(), uid, parsed.Proposal.ProposalID)
	require.NoError(t, err)
	require.Equal(t, store.ProposalStatusPending, row.Status)
	return row.ID
}

func t06F01ConfirmBody(lang string) map[string]any {
	return map[string]any{"option": "confirm", "session_version": 0, "lang": lang}
}

func t06F01SessionCard(t *testing.T, sessionBody map[string]interface{}, pid string) map[string]interface{} {
	t.Helper()
	recent, _ := sessionBody["recent_proposals"].([]interface{})
	for _, item := range recent {
		m, ok := item.(map[string]interface{})
		if ok && m["proposal_id"] == pid {
			return m
		}
	}
	return nil
}

func TestT06F01FailedTradeRawMarkerNeverLeaksHTTPOrModelContext(t *testing.T) {
	t06F01Stores(t, func(t *testing.T, primary, peer *store.Store) {
		uid := "user-a"
		exID := "ex-f01-" + t06F01Rand(6)
		gw := newT06F01GateServer(t, t06F01GateConfig{
			Contract: "BTC_USDT", Size: "12850", Entry: "50000", Mark: "50000",
			Quanto: "0.0001", AcctTotal: "500000",
		})
		ag, _ := t06F01SeedAndAgent(t, primary, exID)
		srv := t06F01WebHTTPServer(t, ag)
		tok := t06F01JWT(t, uid)
		ctx := context.Background()
		t.Cleanup(func() { manualTradeBeforeSendCheckHook = nil })

		assertFailedWire := func(t *testing.T, body map[string]interface{}, raw, wantMsg string) {
			t.Helper()
			assert.Equal(t, "failed", body["status"], "body=%s", raw)
			assert.NotContains(t, body, "message")
			assert.NotContains(t, body, "error")
			lang := "zh"
			if strings.Contains(wantMsg, "The trade") {
				lang = "en"
			}
			resMap, ok := body["result"].(map[string]interface{})
			require.True(t, ok, "result must be an object: %s", raw)
			assert.Equal(t, wantMsg, resMap["error"], "result.error must equal clean message: %s", raw)
			bodyRaw, _ := json.Marshal(body)
			var pr ProposalExecutionResult
			require.NoError(t, json.Unmarshal(bodyRaw, &pr))
			assert.Equal(t, wantMsg, FormatProposalResultText(pr, lang), "v2 structured fields must render exact clean text: %s", raw)
			for k := range resMap {
				assert.False(t, strings.HasSuffix(k, "_error"), "failed wire result must not carry raw *_error key %q: %s", k, raw)
			}
		}

		assertSessionAndModel := func(t *testing.T, pid, marker, wantMsg string, forbidden ...string) {
			t.Helper()
			stSess, rawSess, mSess := t06F01HTTP(t, srv, http.MethodGet, "/api/agent/session", tok, nil)
			require.Equal(t, http.StatusOK, stSess, rawSess)
			assert.NotContains(t, rawSess, marker)
			for _, f := range forbidden {
				assert.NotContains(t, rawSess, f)
			}
			card := t06F01SessionCard(t, mSess, pid)
			require.NotNil(t, card, "failed card must appear in recent_proposals: %s", rawSess)
			assert.Equal(t, "failed", card["status"])
			assert.NotContains(t, card, "error_message")
			cardRaw, _ := json.Marshal(card)
			var wc ActionProposal
			require.NoError(t, json.Unmarshal(cardRaw, &wc))
			lang := "zh"
			if strings.Contains(wantMsg, "The trade") {
				lang = "en"
			}
			assert.Equal(t, wantMsg, RenderCardReasonText(wc, lang), "session structured code/params must render clean reason: %s", rawSess)

			row, err := peer.ActionProposal().GetForUser(ctx, uid, pid)
			require.NoError(t, err)
			require.Equal(t, store.ProposalStatusFailed, row.Status)
			modelCtx := ag.buildRecentProposalsContext(store.AgentTask{
				UserID: row.UserID, Channel: row.Channel, SessionGeneration: row.SessionGeneration,
			}, lang)
			assert.Contains(t, modelCtx, "[failed]")
			assert.Contains(t, modelCtx, wantMsg, "model context must carry the clean failure line: %s", modelCtx)
			assert.NotContains(t, modelCtx, marker)
			for _, f := range forbidden {
				assert.NotContains(t, modelCtx, f)
			}
		}

		t.Run("exchange_close_reject_failed_stage", func(t *testing.T) {
			marker := "F01RawMarker" + t06F01Rand(8) + "SQLHTTPDetail"
			gw.setOrderReject(`{"label":"INVALID_PARAM","message":"` + marker + `"}`)
			gw.setPosFail(0, "")
			cardID := t06F01CreateCard(t, ag, primary, uid, "zh", map[string]any{
				"action": "close_long", "position_side": "long", "symbol": "BTCUSDT", "exchange_id": exID,
			})
			orderBefore, _, _, _ := gw.writeCounts()

			st1, raw1, m1 := t06F01HTTP(t, srv, http.MethodPost, "/api/agent/proposals/"+cardID+"/confirm", tok, t06F01ConfirmBody("zh"))
			require.Equal(t, http.StatusOK, st1, raw1)
			wantMsg := "交易执行失败。"
			assertFailedWire(t, m1, raw1, wantMsg)
			assert.NotContains(t, raw1, marker)
			assert.NotContains(t, raw1, "INVALID_PARAM")
			orderAfterFirst, _, _, _ := gw.writeCounts()
			assert.Equal(t, int32(1), orderAfterFirst-orderBefore, "failed close attempt must place exactly one order POST")

			dbRow, err := peer.ActionProposal().GetForUser(ctx, uid, cardID)
			require.NoError(t, err)
			require.Equal(t, store.ProposalStatusFailed, dbRow.Status)
			dec, err := dbRow.DecodeResult()
			require.NoError(t, err)
			assert.Equal(t, wantMsg, dec.Payload["error"], "stored failed payload.error must also be clean")

			for i := 0; i < 2; i++ {
				stR, rawR, mR := t06F01HTTP(t, srv, http.MethodPost, "/api/agent/proposals/"+cardID+"/confirm", tok, t06F01ConfirmBody("zh"))
				require.Equal(t, http.StatusOK, stR, rawR)
				assert.Equal(t, true, mR["already_processed"])
				assertFailedWire(t, mR, rawR, wantMsg)
				assert.NotContains(t, rawR, marker)
				assert.NotContains(t, rawR, "INVALID_PARAM")
			}
			orderAfterRepeats, _, _, _ := gw.writeCounts()
			assert.Equal(t, orderAfterFirst, orderAfterRepeats, "repeat confirm on failed card must never resend orders")
			assertSessionAndModel(t, cardID, marker, wantMsg, "INVALID_PARAM")
			gw.setOrderReject("")
		})

		t.Run("pre_send_positions_read_fails_not_sent_stage", func(t *testing.T) {
			marker := "F01PreSendRawMarker" + t06F01Rand(8) + "SQLHTTPDetail"
			gw.setOrderReject("")
			gw.setPosFail(0, "")
			cardID := t06F01CreateCard(t, ag, primary, uid, "zh", map[string]any{
				"action": "close_long", "position_side": "long", "symbol": "BTCUSDT", "exchange_id": exID,
			})
			orderBefore, _, _, _ := gw.writeCounts()
			manualTradeBeforeSendCheckHook = func() {
				gw.setPosFail(500, `{"label":"SERVER_ERROR","message":"`+marker+`"}`)
			}

			st1, raw1, m1 := t06F01HTTP(t, srv, http.MethodPost, "/api/agent/proposals/"+cardID+"/confirm", tok, t06F01ConfirmBody("zh"))
			manualTradeBeforeSendCheckHook = nil
			gw.setPosFail(0, "")
			require.Equal(t, http.StatusOK, st1, raw1)
			wantMsg := "提交前校验未通过，交易未发送。"
			assertFailedWire(t, m1, raw1, wantMsg)
			resErr1, _ := m1["result"].(map[string]interface{})["error"].(string)
			assert.Contains(t, resErr1, "未发送")
			assert.Equal(t, "not_sent", m1["stage"], "body=%s", raw1)
			assert.NotContains(t, raw1, marker)
			assert.NotContains(t, raw1, "SERVER_ERROR")
			orderAfterFirst, _, _, _ := gw.writeCounts()
			assert.Equal(t, orderBefore, orderAfterFirst, "pre-send failure must place zero order POSTs")

			for i := 0; i < 2; i++ {
				stR, rawR, mR := t06F01HTTP(t, srv, http.MethodPost, "/api/agent/proposals/"+cardID+"/confirm", tok, t06F01ConfirmBody("zh"))
				require.Equal(t, http.StatusOK, stR, rawR)
				assert.Equal(t, true, mR["already_processed"])
				assertFailedWire(t, mR, rawR, wantMsg)
				resErrR, _ := mR["result"].(map[string]interface{})["error"].(string)
				assert.Contains(t, resErrR, "未发送")
				assert.NotContains(t, rawR, marker)
				assert.NotContains(t, rawR, "SERVER_ERROR")
			}
			orderAfterRepeats, _, _, _ := gw.writeCounts()
			assert.Equal(t, orderBefore, orderAfterRepeats)
			assertSessionAndModel(t, cardID, marker, wantMsg, "SERVER_ERROR")
		})

		t.Run("english_close_reject_clean_english_text", func(t *testing.T) {
			marker := "F01EnRawMarker" + t06F01Rand(8) + "SQLHTTPDetail"
			gw.setOrderReject(`{"label":"INVALID_PARAM","message":"` + marker + `"}`)
			gw.setPosFail(0, "")
			cardID := t06F01CreateCard(t, ag, primary, uid, "en", map[string]any{
				"action": "close_long", "position_side": "long", "symbol": "BTCUSDT", "exchange_id": exID,
			})
			st1, raw1, m1 := t06F01HTTP(t, srv, http.MethodPost, "/api/agent/proposals/"+cardID+"/confirm", tok, t06F01ConfirmBody("en"))
			require.Equal(t, http.StatusOK, st1, raw1)
			wantMsg := "The trade was not executed."
			assertFailedWire(t, m1, raw1, wantMsg)
			assert.NotContains(t, raw1, marker)

			_, rawR, mR := t06F01HTTP(t, srv, http.MethodPost, "/api/agent/proposals/"+cardID+"/confirm", tok, t06F01ConfirmBody("en"))
			assert.Equal(t, true, mR["already_processed"])
			assertFailedWire(t, mR, rawR, wantMsg)
			assert.NotContains(t, rawR, marker)
			assertSessionAndModel(t, cardID, marker, wantMsg, "INVALID_PARAM")
			gw.setOrderReject("")
		})
	})
}

func TestT06F01FailedFixturePayloadErrorKeysFilteredOnWire(t *testing.T) {
	t06F01Stores(t, func(t *testing.T, primary, peer *store.Store) {
		uid := "user-a"
		ag, _ := t06F01SeedAndAgent(t, primary, "ex-fixture-unused")
		srv := t06F01WebHTTPServer(t, ag)
		tok := t06F01JWT(t, uid)
		ctx := context.Background()

		intentMarker := "F01FixtureIntentError" + t06F01Rand(8) + "SQLDetail"
		protMarker := "F01FixtureProtectionError" + t06F01Rand(8) + "HTTPDetail"
		nestedMarker := "F01FixtureNestedVerification" + t06F01Rand(8) + "Detail"
		now := time.Now().UTC().UnixMilli()
		rawResult, err := json.Marshal(store.ProposalResult{
			OperationID: "op_t06f01_fixture", Stage: "failed", ProcessedAt: now,
			RefreshScopes: []string{"positions", "account"},
			Payload: map[string]any{
				"error": "交易执行失败。", "error_user_safe": true,
				"action": "close_long", "symbol": "BTCUSDT", "side": "long",
				"intent_error":     intentMarker,
				"protection_error": protMarker,
				"read_error":       intentMarker,
				"safe_reason":      "",
				"account_key":      "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				"verification": map[string]any{
					"orders_error": nestedMarker, "positions_error": nestedMarker,
				},
				"remaining": map[string]any{"read_error": nestedMarker},
			},
		})
		require.NoError(t, err)
		pid := "prop_t06f01_fixture_" + t06F01Rand(6)
		require.NoError(t, primary.ActionProposal().Create(ctx, &store.ActionProposal{
			ID: pid, UserID: uid, Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
			ObjectType: "trade", ObjectID: "ex-fixture", ActionKind: ProposalActionTradeExecute,
			TargetName: "BTCUSDT", Status: store.ProposalStatusFailed,
			Options: `[{"key":"confirm"}]`, Result: string(rawResult),
			ExpiresAt: now + 300000, CreatedAt: now, UpdatedAt: now,
		}))

		markers := []string{intentMarker, protMarker, nestedMarker, "orders_error", "protection_error", "intent_error"}
		for i := 0; i < 2; i++ {
			st, raw, m := t06F01HTTP(t, srv, http.MethodPost, "/api/agent/proposals/"+pid+"/confirm", tok, t06F01ConfirmBody("zh"))
			require.Equal(t, http.StatusOK, st, raw)
			assert.Equal(t, "failed", m["status"])
			assert.Equal(t, true, m["already_processed"])
			assert.NotContains(t, m, "message")
			resMap, ok := m["result"].(map[string]interface{})
			require.True(t, ok)
			assert.Equal(t, "交易执行失败。", resMap["error"])
			assert.Equal(t, "close_long", resMap["action"], "clean metadata survives allowlist: %s", raw)
			for _, mk := range markers {
				assert.NotContains(t, raw, mk)
			}
		}
		_, rawSess, mSess := t06F01HTTP(t, srv, http.MethodGet, "/api/agent/session", tok, nil)
		for _, mk := range markers {
			assert.NotContains(t, rawSess, mk)
		}
		card := t06F01SessionCard(t, mSess, pid)
		require.NotNil(t, card, "fixture card in session: %s", rawSess)
		cardRaw2, _ := json.Marshal(card)
		var wc2 ActionProposal
		require.NoError(t, json.Unmarshal(cardRaw2, &wc2))
		assert.Equal(t, "交易执行失败。", RenderCardReasonText(wc2, "zh"))
		modelCtx := ag.buildRecentProposalsContext(store.AgentTask{
			UserID: uid, Channel: store.AgentTaskChannelWeb, SessionGeneration: 0,
		}, "zh")
		assert.Contains(t, modelCtx, "交易执行失败。")
		for _, mk := range markers {
			assert.NotContains(t, modelCtx, mk)
		}
		dbRow, err := peer.ActionProposal().GetForUser(ctx, uid, pid)
		require.NoError(t, err)
		require.Equal(t, store.ProposalStatusFailed, dbRow.Status)
	})
}

func TestT06F01LossAtStopCapSafeReasonPreservedOverHTTP(t *testing.T) {
	t06F01Stores(t, func(t *testing.T, primary, peer *store.Store) {
		uid := "user-a"
		exID := "ex-sl-cap-" + t06F01Rand(6)
		orders := []map[string]interface{}{
			t05GateOrderFixture(821, "3200", "128.5", true, gateadapter.PriceRuleGE),
			t05GateOrderFixture(822, "2900", "64", false, gateadapter.PriceRuleLE),
		}
		gw := newT06F01GateServer(t, t06F01GateConfig{
			Contract: "ETH_USDT", Size: "-128.5", Entry: "3050", Mark: "3000",
			Quanto: "0.01", AcctTotal: "2000", PriceOrders: orders,
		})
		ag, _ := t06F01SeedAndAgent(t, primary, exID)
		srv := t06F01WebHTTPServer(t, ag)
		tok := t06F01JWT(t, uid)

		cardID := t06F01CreateCard(t, ag, primary, uid, "zh", map[string]any{
			"action": "update_stop_loss", "position_side": "short", "symbol": "ETHUSDT",
			"exchange_id": exID, "stop_loss": 3105,
		})
		st1, raw1, m1 := t06F01HTTP(t, srv, http.MethodPost, "/api/agent/proposals/"+cardID+"/confirm", tok, t06F01ConfirmBody("zh"))
		require.Equal(t, http.StatusOK, st1, raw1)
		assert.Equal(t, "failed", m1["status"], raw1)
		resMap1, ok := m1["result"].(map[string]interface{})
		require.True(t, ok, raw1)
		msg1, _ := resMap1["error"].(string)
		assert.Contains(t, fmt.Sprint(resMap1["error"]), "exceeds", "loss-at-stop principal cap reason must reach result.error: %s", raw1)
		assert.Contains(t, msg1, "exceeds", "loss-at-stop principal cap reason must reach card message: %s", raw1)
		assert.Contains(t, msg1, "loss at stop")
		assert.Equal(t, msg1, resMap1["error"])

		stR, rawR, mR := t06F01HTTP(t, srv, http.MethodPost, "/api/agent/proposals/"+cardID+"/confirm", tok, t06F01ConfirmBody("zh"))
		require.Equal(t, http.StatusOK, stR, rawR)
		assert.Equal(t, true, mR["already_processed"])
		msgR, _ := mR["result"].(map[string]interface{})["error"].(string)
		assert.Equal(t, msg1, msgR)
		assert.Contains(t, msgR, "exceeds")

		_, rawSess, mSess := t06F01HTTP(t, srv, http.MethodGet, "/api/agent/session", tok, nil)
		card := t06F01SessionCard(t, mSess, cardID)
		require.NotNil(t, card, rawSess)
		cardRaw3, _ := json.Marshal(card)
		var wc3 ActionProposal
		require.NoError(t, json.Unmarshal(cardRaw3, &wc3))
		assert.Contains(t, RenderCardReasonText(wc3, "zh"), "exceeds")

		row, err := peer.ActionProposal().GetForUser(context.Background(), uid, cardID)
		require.NoError(t, err)
		modelCtx := ag.buildRecentProposalsContext(store.AgentTask{
			UserID: row.UserID, Channel: row.Channel, SessionGeneration: row.SessionGeneration,
		}, "zh")
		assert.Contains(t, modelCtx, "exceeds", "model context should carry safe local cap reason: %s", modelCtx)

		orderPosts, amends, pricePosts, cancels := gw.writeCounts()
		assert.Zero(t, orderPosts, "rejected cap never places orders")
		assert.Zero(t, amends, "rejected cap never amends existing SL")
		assert.Zero(t, pricePosts, "rejected cap never places new protection")
		assert.Zero(t, cancels, "rejected cap never cancels existing SL/TP")
	})
}

func TestT06F01SafeReasonTypeBoundaryRejectsUntypedStrings(t *testing.T) {
	exec := &manualTradeExecutor{}
	spec := manualTradeSpec{Action: "close_long", Symbol: "BTCUSDT", PositionSide: "long"}
	row := &store.ActionProposal{ID: "prop_t06f01_unit"}
	intent := &store.ExecutionIntent{ID: manualOperationID(row.ID), Stage: store.IntentStageFailed}

	rawKeywordErr := errors.New(`label: INVALID_PARAM, message: raw exchange detail loss at stop 99 USDT exceeds cap: SQL SELECT failed`)
	resRaw := exec.resultFromIntent(row, spec, intent, nil, rawKeywordErr)
	_, hasSafe := resRaw.Payload["safe_reason"]
	assert.False(t, hasSafe, "untyped error containing 'exceeds' must never populate safe_reason")
	assert.Equal(t, "交易执行失败。", tradeProposalMessage("zh", resRaw.Stage, resRaw.Payload, false))
	assert.Equal(t, "提交前校验未通过，交易未发送。", tradeProposalMessage("zh", store.IntentStageNotSent, map[string]any{
		"error": rawKeywordErr.Error(), "protection_error": rawKeywordErr.Error(), "intent_error": rawKeywordErr.Error(),
	}, false))
	assert.Equal(t, "The trade was not executed.", tradeProposalMessage("en", store.IntentStageFailed, resRaw.Payload, false))

	capErr := kernel.ValidatePositionStopLossLoss(kernel.PositionInfo{Side: "short", EntryPrice: 3050, Quantity: 1.285}, 3105, 2000)
	require.NotNil(t, capErr)
	wrapped := fmt.Errorf("pre-send validation: %w", capErr)
	resCap := exec.resultFromIntent(row, spec, intent, nil, wrapped)
	assert.NotEmpty(t, resCap.Payload["safe_reason"], "typed local cap error must populate safe_reason")
	msgZh := tradeProposalMessage("zh", resCap.Stage, resCap.Payload, false)
	assert.Contains(t, msgZh, "exceeds")
	assert.Contains(t, msgZh, "交易执行失败。")
	assert.Contains(t, tradeProposalMessage("en", resCap.Stage, resCap.Payload, false), "exceeds")

}
