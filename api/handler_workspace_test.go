package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/auth"
	"nofx/manager"
	"nofx/mcp"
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

	for _, u := range []string{"user-a", "user-b"} {
		require.NoError(t, st.GormDB().Create(&store.Exchange{
			ID: "ex-" + u, UserID: u, Name: "Gate " + u, Type: "cex",
			ExchangeType: "gate", Enabled: true, APIKey: "k", SecretKey: "s",
		}).Error)
		require.NoError(t, st.GormDB().Create(&store.AIModel{
			ID: "model-" + u, UserID: u, Name: "Model " + u, Provider: "deepseek",
			Enabled: true, APIKey: "sk-test", CustomModelName: "deepseek-chat",
			APIProtocol: string(mcp.DefaultAPIProtocol("deepseek")),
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

	snapA, err := srv.store.Strategy().Adopt("user-a", "strat-user-a")
	require.NoError(t, err)
	snapB, err := srv.store.Strategy().Adopt("user-b", "strat-user-b")
	require.NoError(t, err)

	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "a-run", UserID: "user-a", Name: "Alpha Runner",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 1000, ScanIntervalMinutes: 3, ShowInCompetition: false,
		CreatedAt: now.Add(-2 * time.Hour),
	}))
	require.NoError(t, srv.store.Trader().MarkStartedAdopted("user-a", "a-run",
		store.RunStrategyRef{ID: snapA.StrategyID, Version: snapA.Version}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "a-cold", UserID: "user-a", Name: "Cold Starter",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 500, ScanIntervalMinutes: 3, IsRunning: false, ShowInCompetition: false,
		CreatedAt: now.Add(-time.Hour),
	}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "b-secret", UserID: "user-b", Name: "User B Trader",
		AIModelID: "model-user-b", ExchangeID: "ex-user-b", StrategyID: "strat-user-b",
		InitialBalance: 5000, ScanIntervalMinutes: 3, ShowInCompetition: true,
	}))
	require.NoError(t, srv.store.Trader().MarkStartedAdopted("user-b", "b-secret",
		store.RunStrategyRef{ID: snapB.StrategyID, Version: snapB.Version}))

	// Skip LoadUserTradersFromStore: auto-restore probes live Gate REST with dummy keys and refuses running traders.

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

	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	rawTraders, ok := raw["traders"].([]any)
	require.True(t, ok)
	require.Len(t, rawTraders, 2)

	coldMap := rawTraders[1].(map[string]any)
	assert.Equal(t, "a-cold", coldMap["trader_id"])
	assert.Equal(t, "known_zero", coldMap["state"])
	assert.Equal(t, "0", coldMap["net"])
	assert.Equal(t, "0", coldMap["known_subtotal"])
	assert.NotContains(t, coldMap, "total_pnl_pct")

	var resp manager.WorkspaceSummary
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Traders, 2)
	assert.True(t, resp.EquityAvailable)
	assert.Equal(t, 1, resp.AccountCount, "both traders bind the same account")
	assert.Equal(t, 1, resp.RunningCount)
	assert.Equal(t, 1, resp.TotalPositions)
	assert.Equal(t, 2, resp.AlertCount, "P1/AC-02: a-cold is stopped with an unverified position snapshot and must not be silently hidden")
	assert.InDelta(t, 1120.0, resp.TotalEquity, 1e-9)
	assert.InDelta(t, 0.0, resp.TotalPnL, 1e-9)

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

func TestWorkspaceSummary_SharedAccountDedupContractOverHTTP(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)

	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, srv.store.GormDB().Create(&store.Exchange{
		ID: "ex-user-a-2", UserID: "user-a", Name: "Gate user-a 2", Type: "cex",
		ExchangeType: "gate", Enabled: true, APIKey: "k", SecretKey: "s",
	}).Error)

	for _, tr := range []*store.Trader{
		{ID: "a-early", Name: "Early", AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
			InitialBalance: 107.27, ScanIntervalMinutes: 3, CreatedAt: now.Add(-2 * time.Hour)},
		{ID: "a-late", Name: "Late", AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
			InitialBalance: 107.49, ScanIntervalMinutes: 3, CreatedAt: now.Add(-time.Hour)},
		{ID: "a-other", Name: "Other", AIModelID: "model-user-a", ExchangeID: "ex-user-a-2", StrategyID: "strat-user-a",
			InitialBalance: 500, ScanIntervalMinutes: 3, CreatedAt: now},
	} {
		tr.UserID = "user-a"
		require.NoError(t, srv.store.Trader().Create(tr))
	}
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "b-secret", UserID: "user-b", Name: "User B Trader",
		AIModelID: "model-user-b", ExchangeID: "ex-user-b", StrategyID: "strat-user-b",
		InitialBalance: 5000, ScanIntervalMinutes: 3, CreatedAt: now,
	}))

	require.NoError(t, srv.store.Equity().Save(&store.EquitySnapshot{
		TraderID: "a-early", Timestamp: now.Add(-time.Minute), TotalEquity: 107.49, Balance: 107.40,
	}))
	require.NoError(t, srv.store.Equity().Save(&store.EquitySnapshot{
		TraderID: "a-late", Timestamp: now, TotalEquity: 107.51, Balance: 107.42,
	}))
	require.NoError(t, srv.store.Equity().Save(&store.EquitySnapshot{
		TraderID: "a-other", Timestamp: now, TotalEquity: 500, Balance: 500,
	}))
	require.NoError(t, srv.store.Equity().Save(&store.EquitySnapshot{
		TraderID: "b-secret", Timestamp: now, TotalEquity: 8888, Balance: 5000,
	}))

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.InDelta(t, 607.51, raw["total_equity"], 1e-9, "shared account counted once")
	assert.InDelta(t, 0.0, raw["total_pnl"], 1e-9, "snapshot baseline is no longer profit")
	assert.Equal(t, float64(2), raw["account_count"])
	assert.Equal(t, true, raw["equity_available"])
	assert.NotContains(t, w.Body.String(), "8888")
	assert.NotContains(t, w.Body.String(), "Gate user-b")

	exchangeNames := map[string]any{}
	shared := map[string]any{}
	for _, item := range raw["traders"].([]any) {
		trader := item.(map[string]any)
		exchangeNames[trader["trader_id"].(string)] = trader["exchange_name"]
		shared[trader["trader_id"].(string)] = trader["shared_account"]
	}
	assert.Equal(t, map[string]any{
		"a-early": "Gate user-a", "a-late": "Gate user-a", "a-other": "Gate user-a 2",
	}, exchangeNames)
	assert.Equal(t, map[string]any{
		"a-early": true, "a-late": true, "a-other": false,
	}, shared)
}

func TestWorkspaceSummary_ColdStartReportsEquityUnavailable(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	forbidExchangeProbes(t)

	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "a-cold", UserID: "user-a", Name: "Cold Starter",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 500, ScanIntervalMinutes: 3,
	}))

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary", tokenA, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, false, raw["equity_available"])
	assert.Equal(t, float64(0), raw["total_equity"])
	assert.Equal(t, float64(0), raw["total_pnl"])
	assert.Equal(t, float64(1), raw["account_count"], "falls back to the bound account count")
	coverage := raw["account_coverage"].(map[string]any)
	assert.Equal(t, true, coverage["cold_start_fallback"])

	trader := raw["traders"].([]any)[0].(map[string]any)
	assert.Equal(t, "Gate user-a", trader["exchange_name"])
	assert.Equal(t, false, trader["shared_account"])
	assert.Equal(t, "known_zero", trader["state"])
	assert.Equal(t, "0", trader["net"])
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

	w := performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", "", `{}`)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA,
		`{"trader_ids":["a-hidden","b-other"],"hours":24}`)
	assert.Equal(t, http.StatusForbidden, w.Code)

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var defaultResp WorkspaceEquityHistoryBatchResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &defaultResp))
	assert.Equal(t, 2, defaultResp.Count)
	assert.Equal(t, 168, defaultResp.Hours)
	assert.NotContains(t, defaultResp.Traders, "b-other")
	require.Contains(t, defaultResp.Traders, "a-hidden")
	assert.Equal(t, "0", *defaultResp.Traders["a-hidden"].Net)
	require.Contains(t, defaultResp.Traders, "a-shown")
	assert.Equal(t, "0", *defaultResp.Traders["a-shown"].Net)

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/workspace/equity-history-batch", tokenA,
		`{"trader_ids":["a-hidden"],"hours":0}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var allResp WorkspaceEquityHistoryBatchResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &allResp))
	assert.Equal(t, 1, allResp.Count)
	assert.Equal(t, 0, allResp.Hours)
	assert.Equal(t, "0", *allResp.Traders["a-hidden"].Net)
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

func TestEquityHistoryRouteIsRetired(t *testing.T) {
	srv, tokenA, tokenB := newWorkspaceAPITestEnv(t)

	for _, token := range []string{"", tokenA, tokenB} {
		w := performWorkspaceRequest(srv, http.MethodGet,
			"/api/equity-history?trader_id=a-private", token, "")
		assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		assert.Empty(t, w.Header().Get("X-Equity-Baseline"))
	}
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

func TestWorkspaceSummaryEmptyUserPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL empty-user summary test skipped")
	}
	gin.SetMode(gin.TestMode)
	origSecret := append([]byte(nil), auth.JWTSecret...)
	auth.SetJWTSecret("workspace-test-secret-key-0123456789")
	t.Cleanup(func() { auth.JWTSecret = origSecret })

	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	st, err := store.NewWithConfig(store.DBConfig{
		Type: store.DBTypePostgres, Host: host, Port: port,
		User: os.Getenv("NOFX_TEST_PG_USER"), Password: os.Getenv("NOFX_TEST_PG_PASSWORD"),
		DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	srv := NewServer(manager.NewTraderManager(), st, nil, 0)
	token, err := auth.GenerateJWT("empty-user-pg-bridge", "empty@example.com")
	require.NoError(t, err)

	w := performWorkspaceRequest(srv, http.MethodGet, "/api/workspace/summary", token, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestCreateTraderSameSecondNoCollision(t *testing.T) {
	srv, tokenA, _ := newWorkspaceAPITestEnv(t)
	stubExchangeProbe(t, &apiBalanceStub{balance: map[string]interface{}{
		types.BalanceKeyPrincipal:     500.0,
		types.BalanceKeyUnrealizedPnL: 0.0,
		types.BalanceKeyAvailable:     500.0,
	}})

	body1 := `{"name":"Same Sec A","ai_model_id":"model-user-a","exchange_id":"ex-user-a","strategy_id":"strat-user-a"}`
	body2 := `{"name":"Same Sec B","ai_model_id":"model-user-a","exchange_id":"ex-user-a","strategy_id":"strat-user-a"}`
	// Start just after a second boundary so both creates share the same Unix second.
	now := time.Now()
	time.Sleep(time.Until(now.Truncate(time.Second).Add(time.Second + 20*time.Millisecond)))
	secBefore := time.Now().Unix()
	w1 := performWorkspaceRequest(srv, http.MethodPost, "/api/traders", tokenA, body1)
	w2 := performWorkspaceRequest(srv, http.MethodPost, "/api/traders", tokenA, body2)
	secAfter := time.Now().Unix()
	require.Equal(t, secBefore, secAfter, "both creates must execute in the same Unix second")
	require.Equal(t, http.StatusCreated, w1.Code, w1.Body.String())
	require.Equal(t, http.StatusCreated, w2.Code, w2.Body.String())

	var c1, c2 struct {
		TraderID string `json:"trader_id"`
	}
	require.NoError(t, json.Unmarshal(w1.Body.Bytes(), &c1))
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &c2))
	require.NotEmpty(t, c1.TraderID)
	require.NotEmpty(t, c2.TraderID)
	assert.NotEqual(t, c1.TraderID, c2.TraderID)
}
