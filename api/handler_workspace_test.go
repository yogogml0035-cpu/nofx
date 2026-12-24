package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/auth"
	"nofx/manager"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

type workspaceRuntimeSpy struct {
	isRunning      bool
	safeMode       bool
	safeModeReason string
	health         types.ProtectionMonitorHealth
	snapshots      map[string]types.EffectiveProtectionSnapshot
}

func (s *workspaceRuntimeSpy) GetStatus() map[string]interface{} {
	return map[string]interface{}{"is_running": s.isRunning}
}

func (s *workspaceRuntimeSpy) IsSafeMode() (bool, string) {
	return s.safeMode, s.safeModeReason
}

func (s *workspaceRuntimeSpy) ProtectionMonitorHealth() types.ProtectionMonitorHealth {
	return s.health
}

func (s *workspaceRuntimeSpy) EffectiveProtectionSnapshots() map[string]types.EffectiveProtectionSnapshot {
	return s.snapshots
}

func newWorkspaceAPITestEnv(t *testing.T) (*Server, string, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	origSecret := append([]byte(nil), auth.JWTSecret...)
	auth.SetJWTSecret("workspace-test-secret-key-0123456789")
	t.Cleanup(func() { auth.JWTSecret = origSecret })

	st, err := store.New(filepath.Join(t.TempDir(), "workspace-api.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	tm := manager.NewTraderManager()
	srv := NewServer(tm, st, nil, 0)

	tokenA, err := auth.GenerateJWT("user-a", "a@example.com")
	require.NoError(t, err)
	tokenB, err := auth.GenerateJWT("user-b", "b@example.com")
	require.NoError(t, err)

	// Seed basic resources for user-a and user-b
	for _, u := range []string{"user-a", "user-b"} {
		require.NoError(t, st.GormDB().Create(&store.Exchange{
			ID: "ex-" + u, UserID: u, Name: "Gate " + u, Type: "cex",
			ExchangeType: "gate", Enabled: true, APIKey: "k", SecretKey: "s",
		}).Error)
		require.NoError(t, st.GormDB().Create(&store.AIModel{
			ID: "model-" + u, UserID: u, Name: "Model " + u, Provider: "deepseek",
			Enabled: true, APIKey: "sk-test", CustomModelName: "deepseek-chat",
		}).Error)
		cfg := store.GetDefaultStrategyConfig("zh")
		cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
		cfg.Indicators.Klines.PrimaryCount = 20
		rawCfg, err := json.Marshal(cfg)
		require.NoError(t, err)
		require.NoError(t, st.Strategy().Create(&store.Strategy{
			ID: "strat-" + u, UserID: u, Name: "Strategy " + u, Config: string(rawCfg),
		}))
	}

	return srv, tokenA, tokenB
}

func performWorkspaceRequest(srv *Server, method, target, token, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	srv.router.ServeHTTP(w, req)
	return w
}

func forbidExchangeProbes(t *testing.T) {
	t.Helper()
	original := buildExchangeProbeTrader
	buildExchangeProbeTrader = func(*store.Exchange, string) (trader.Trader, error) {
		t.Fatalf("unexpected live exchange probe call during zero-REST workspace request")
		return nil, nil
	}
	t.Cleanup(func() { buildExchangeProbeTrader = original })
}

func TestWorkspaceSummary_RequiresAuth(t *testing.T) {
	srv, _, _ := newWorkspaceAPITestEnv(t)

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary", "", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestWorkspaceSummary_UserIsolationColdStartRuntimeAndZeroREST(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)

	now := time.Now().UTC().Truncate(time.Second)

	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "a-run", UserID: "user-a", Name: "Alpha Runner",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 1000, ScanIntervalMinutes: 3, IsRunning: true, ShowInCompetition: false,
	}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "a-cold", UserID: "user-a", Name: "Cold Starter",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 500, ScanIntervalMinutes: 3, IsRunning: false, ShowInCompetition: false,
	}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "b-secret", UserID: "user-b", Name: "User B Trader",
		AIModelID: "model-user-b", ExchangeID: "ex-user-b", StrategyID: "strat-user-b",
		InitialBalance: 5000, ScanIntervalMinutes: 3, IsRunning: true, ShowInCompetition: true,
	}))

	// Load real AutoTrader instances into TraderManager (proves no live exchange REST call is made on them).
	require.NoError(t, srv.traderManager.LoadUserTradersFromStore(srv.store, "user-a"))
	require.NoError(t, srv.traderManager.LoadUserTradersFromStore(srv.store, "user-b"))

	require.NoError(t, srv.store.Equity().Save(&store.EquitySnapshot{
		TraderID: "a-run", Timestamp: now, TotalEquity: 1120, Balance: 1050,
		UnrealizedPnL: 70, PositionCount: 1, MarginUsedPct: 18.5,
	}))
	require.NoError(t, srv.store.Equity().Save(&store.EquitySnapshot{
		TraderID: "b-secret", Timestamp: now, TotalEquity: 8888, Balance: 5000,
		UnrealizedPnL: 3888, PositionCount: 1, MarginUsedPct: 40,
	}))

	require.NoError(t, srv.store.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "a-run", ExchangeID: "ex-user-a", ExchangeType: "gate",
		Symbol: "BTCUSDT", Side: "LONG", Quantity: 0.02, EntryPrice: 60000,
		Leverage: 5, EntryTime: now.Add(-time.Hour).UnixMilli(),
		EntryReason: "4h trend", Invalidation: "below 58500",
	}))
	require.NoError(t, srv.store.Position().CreateOpenPosition(&store.TraderPosition{
		TraderID: "b-secret", ExchangeID: "ex-user-b", ExchangeType: "gate",
		Symbol: "SOLUSDT", Side: "SHORT", Quantity: 5, EntryPrice: 200,
		Leverage: 3, EntryTime: now.UnixMilli(),
	}))

	srv.traderManager.SetWorkspaceRuntimeLookup(func(traderID string) (manager.WorkspaceTraderRuntime, bool) {
		if traderID == "a-run" {
			return &workspaceRuntimeSpy{
				isRunning:      true,
				safeMode:       true,
				safeModeReason: "AI failed 3 consecutive times",
				health: types.ProtectionMonitorHealth{
					State:           "degraded",
					AlertLevel:      "critical",
					AlertMessage:    "protection check degraded",
					OpenBlocked:     true,
					OpenBlockReason: "emergency close cooldown",
				},
				snapshots: map[string]types.EffectiveProtectionSnapshot{
					"BTCUSDT_long": {
						Symbol:     "BTCUSDT",
						Side:       "long",
						StopLoss:   58500,
						TakeProfit: 64000,
						Status:     types.ProtectionStatusBothActive,
					},
				},
			}, true
		}
		return nil, false
	})

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Inspect raw JSON to confirm nullable cold-start fields serialize as explicit null.
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	rawTraders, ok := raw["traders"].([]any)
	require.True(t, ok)
	require.Len(t, rawTraders, 2)

	coldMap := rawTraders[1].(map[string]any)
	assert.Equal(t, "a-cold", coldMap["trader_id"])
	assert.Equal(t, false, coldMap["snapshot_available"])
	assert.Nil(t, coldMap["total_equity"])
	assert.Nil(t, coldMap["total_pnl"])
	assert.Nil(t, coldMap["total_pnl_pct"])
	assert.Nil(t, coldMap["margin_used_pct"])
	assert.Nil(t, coldMap["last_updated_at"])

	var resp manager.WorkspaceSummary
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Traders, 2)
	assert.Equal(t, 1, resp.RunningCount)
	assert.Equal(t, 1, resp.TotalPositions)
	assert.Equal(t, 1, resp.AlertCount)
	assert.InDelta(t, 1120.0, resp.TotalEquity, 1e-9)
	assert.InDelta(t, 120.0, resp.TotalPnL, 1e-9)

	run := resp.Traders[0]
	assert.Equal(t, "a-run", run.TraderID)
	assert.True(t, run.SafeMode)
	assert.Equal(t, "AI failed 3 consecutive times", run.SafeModeReason)
	assert.Equal(t, "critical", run.ProtectionAlertLevel)
	assert.Equal(t, "protection check degraded", run.ProtectionAlertMessage)
	assert.True(t, run.OpenBlocked)
	assert.Equal(t, "emergency close cooldown", run.OpenBlockReason)

	require.Len(t, resp.Positions, 1)
	assert.Equal(t, "a-run", resp.Positions[0].TraderID)
	assert.Equal(t, "BTCUSDT", resp.Positions[0].Symbol)
	assert.Equal(t, "both_active", resp.Positions[0].ProtectionStatus)
	assert.InDelta(t, 58500.0, resp.Positions[0].StopLoss, 1e-9)
	assert.InDelta(t, 64000.0, resp.Positions[0].TakeProfit, 1e-9)
}

func TestWorkspaceEquityHistoryBatch_AuthOwnershipAndHours(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)

	now := time.Now().UTC().Truncate(time.Second)

	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "a-hidden", UserID: "user-a", Name: "Hidden Trader",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 1000, ScanIntervalMinutes: 3, ShowInCompetition: false,
	}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "a-shown", UserID: "user-a", Name: "Shown Trader",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 2000, ScanIntervalMinutes: 3, ShowInCompetition: true,
	}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "b-other", UserID: "user-b", Name: "Other User Trader",
		AIModelID: "model-user-b", ExchangeID: "ex-user-b", StrategyID: "strat-user-b",
		InitialBalance: 5000, ScanIntervalMinutes: 3, ShowInCompetition: true,
	}))

	// 48h old point + 2h old point for a-hidden; 1h old point for a-shown & b-other
	require.NoError(t, srv.store.Equity().Save(&store.EquitySnapshot{
		TraderID: "a-hidden", Timestamp: now.Add(-48 * time.Hour), TotalEquity: 1050, Balance: 1000,
	}))
	require.NoError(t, srv.store.Equity().Save(&store.EquitySnapshot{
		TraderID: "a-hidden", Timestamp: now.Add(-2 * time.Hour), TotalEquity: 1150, Balance: 1100,
	}))
	require.NoError(t, srv.store.Equity().Save(&store.EquitySnapshot{
		TraderID: "a-shown", Timestamp: now.Add(-time.Hour), TotalEquity: 2200, Balance: 2100,
	}))
	require.NoError(t, srv.store.Equity().Save(&store.EquitySnapshot{
		TraderID: "b-other", Timestamp: now.Add(-time.Hour), TotalEquity: 9999, Balance: 5000,
	}))

	// 1. Unauthenticated -> 401
	w := performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", "", `{}`)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// 2. Requesting another user's trader_id -> 403
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA,
		`{"trader_ids":["a-hidden","b-other"],"hours":24}`)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// 3. Omitted trader_ids & hours -> all owned traders (including show_in_competition=false), default 24h
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var defaultResp WorkspaceEquityHistoryBatchResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &defaultResp))
	assert.Equal(t, 2, defaultResp.Count)
	assert.Equal(t, 24, defaultResp.Hours)
	assert.NotContains(t, defaultResp.Histories, "b-other")
	require.Len(t, defaultResp.Histories["a-hidden"], 1)
	assert.InDelta(t, 1150.0, defaultResp.Histories["a-hidden"][0].TotalEquity, 1e-9)
	assert.InDelta(t, 15.0, defaultResp.Histories["a-hidden"][0].TotalPnLPct, 1e-9)
	require.Len(t, defaultResp.Histories["a-shown"], 1)
	assert.InDelta(t, 10.0, defaultResp.Histories["a-shown"][0].TotalPnLPct, 1e-9)

	// 4. Explicit trader_ids + hours=0 -> returns full history including 48h point
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA,
		`{"trader_ids":["a-hidden"],"hours":0}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var allResp WorkspaceEquityHistoryBatchResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &allResp))
	assert.Equal(t, 1, allResp.Count)
	assert.Equal(t, 0, allResp.Hours)
	require.Len(t, allResp.Histories["a-hidden"], 2)
	assert.InDelta(t, 1050.0, allResp.Histories["a-hidden"][0].TotalEquity, 1e-9)
	assert.InDelta(t, 1150.0, allResp.Histories["a-hidden"][1].TotalEquity, 1e-9)
}

func TestRetiredCompetitionRoutesReturn404(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)

	retired := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/competition", ""},
		{http.MethodGet, "/api/top-traders", ""},
		{http.MethodGet, "/api/traders", ""},
		{http.MethodPost, "/api/equity-history-batch", `{"trader_ids":[]}`},
		{http.MethodGet, "/api/traders/any-id/public-config", ""},
		{http.MethodPut, "/api/traders/any-id/competition", `{"show_in_competition":false}`},
	}

	for _, tc := range retired {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			wUnauth := performWorkspaceRequest(srv, tc.method, tc.path, "", tc.body)
			assert.Equal(t, http.StatusNotFound, wUnauth.Code, "unauthenticated request must 404")

			wAuth := performWorkspaceRequest(srv, tc.method, tc.path, tokenA, tc.body)
			assert.Equal(t, http.StatusNotFound, wAuth.Code, "authenticated request must 404")
		})
	}
}

func TestEquityHistory_RequiresAuthAndIgnoresShowInCompetition(t *testing.T) {
	srv, tokenA, tokenB := newWorkspaceAPITestEnv(t)

	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "a-private", UserID: "user-a", Name: "Private Trader",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 1000, ScanIntervalMinutes: 3, ShowInCompetition: false,
	}))
	require.NoError(t, srv.store.Equity().Save(&store.EquitySnapshot{
		TraderID: "a-private", Timestamp: time.Now().UTC(), TotalEquity: 1250, Balance: 1100,
	}))

	// Unauthenticated -> 401
	w := performWorkspaceRequest(srv, http.MethodGet, "/api/equity-history?trader_id=a-private", "", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// Other user -> rejected (no leak)
	w = performWorkspaceRequest(srv, http.MethodGet, "/api/equity-history?trader_id=a-private", tokenB, "")
	assert.NotEqual(t, http.StatusOK, w.Code)

	// Owner -> 200 even with show_in_competition = false
	w = performWorkspaceRequest(srv, http.MethodGet, "/api/equity-history?trader_id=a-private", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var points []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &points))
	require.Len(t, points, 1)
	assert.InDelta(t, 1250.0, points[0]["total_equity"], 1e-9)
	assert.InDelta(t, 25.0, points[0]["total_pnl_pct"], 1e-9)
}

func TestDecisionRoutesRemainRegisteredUnderAuth(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)

	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "a-dec", UserID: "user-a", Name: "Decision Trader",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 1000, ScanIntervalMinutes: 3,
	}))
	require.NoError(t, srv.traderManager.LoadUserTradersFromStore(srv.store, "user-a"))

	for _, path := range []string{
		"/api/decisions?trader_id=a-dec",
		"/api/decisions/latest?trader_id=a-dec&limit=5",
		"/api/statistics?trader_id=a-dec",
	} {
		t.Run(path, func(t *testing.T) {
			wUnauth := performWorkspaceRequest(srv, http.MethodGet, path, "", "")
			assert.Equal(t, http.StatusUnauthorized, wUnauth.Code)

			wAuth := performWorkspaceRequest(srv, http.MethodGet, path, tokenA, "")
			assert.Equal(t, http.StatusOK, wAuth.Code, wAuth.Body.String())
		})
	}
}

func TestCreateAndUpdateTraderIgnoreLegacyShowInCompetition(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	stubExchangeProbe(t, &apiBalanceStub{balance: map[string]interface{}{
		types.BalanceKeyPrincipal: 500.0,
	}})

	createBody := fmt.Sprintf(
		`{"name":"Legacy Payload","ai_model_id":"model-user-a","exchange_id":"ex-user-a","strategy_id":"strat-user-a","is_cross_margin":false,"show_in_competition":false}`,
	)
	w := performWorkspaceRequest(srv, http.MethodPost, "/api/traders", tokenA, createBody)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	var created struct {
		TraderID string `json:"trader_id"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	require.NotEmpty(t, created.TraderID)

	updateBody := `{"name":"Legacy Updated","ai_model_id":"model-user-a","exchange_id":"ex-user-a","strategy_id":"strat-user-a","is_cross_margin":true,"show_in_competition":false}`
	w = performWorkspaceRequest(srv, http.MethodPut, "/api/traders/"+created.TraderID, tokenA, updateBody)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Neither /api/my-traders nor /api/traders/:id/config exposes show_in_competition.
	wList := performWorkspaceRequest(srv, http.MethodGet, "/api/my-traders", tokenA, "")
	require.Equal(t, http.StatusOK, wList.Code)
	var list []map[string]any
	require.NoError(t, json.Unmarshal(wList.Body.Bytes(), &list))
	require.Len(t, list, 1)
	assert.NotContains(t, list[0], "show_in_competition")

	wCfg := performWorkspaceRequest(srv, http.MethodGet, "/api/traders/"+created.TraderID+"/config", tokenA, "")
	require.Equal(t, http.StatusOK, wCfg.Code)
	var cfg map[string]any
	require.NoError(t, json.Unmarshal(wCfg.Body.Bytes(), &cfg))
	assert.NotContains(t, cfg, "show_in_competition")
}
