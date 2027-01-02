package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxiagent "nofx/agent"
	"nofx/mcp"
	"nofx/store"
)

func TestWaveC_DeleteChecksLiveStopPendingMarks(t *testing.T) {
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())
	env := newTGTestEnv(t)
	seedTraderForFixTest(t, env, "s-del-mark", "t-del-mark", false)

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("d1", "draft_trader_action", `{"action":"delete","trader_id":"t-del-mark"}`),
		textReply("ok"),
	}}
	mgr := env.newManager(llm)
	out := mgr.RunWithHooks(context.Background(), 1001, "delete", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)

	// Write a live stop-pending mark after the card was drafted; DeleteTx must block commit.
	_, err := store.WriteStopPending(store.StopPendingMark{
		OperationID: "op-live-mark", TraderID: "t-del-mark", UserID: "user-a", AccountKey: "acct-gate-1", RunID: 1,
	})
	require.NoError(t, err)

	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", out.DraftedProposals[0].ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, out.DraftedProposals[0].ProposalID))
	require.Error(t, err, "trader delete must fail when a live stop-pending mark exists")

	row, getErr := env.st.Trader().GetByID("t-del-mark")
	require.NoError(t, getErr)
	require.NotNil(t, row)
}

func TestWaveC_StrategyUpdateChecksAffectedSetStaleness(t *testing.T) {
	env := newTGTestEnv(t)
	require.NoError(t, env.st.Strategy().Create(&store.Strategy{
		ID: "s-aff", UserID: "user-a", Name: "AffStrat", Config: mustJSON(t, store.GetDefaultStrategyConfig("zh")), Version: 1,
	}))
	require.NoError(t, env.st.Trader().Create(&store.Trader{
		ID: "t-aff-1", UserID: "user-a", Name: "Alpha",
		AIModelID: "model-1", ExchangeID: "ex-1", StrategyID: "s-aff",
		DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
	}))

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("u1", "draft_strategy_action", `{"action":"update","strategy_id":"s-aff","description":"updated"}`),
		textReply("ok"),
	}}
	mgr := env.newManager(llm)
	out := mgr.RunWithHooks(context.Background(), 1001, "update", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)

	// Attach a second trader before confirm so affected_set drifts while version stays 1.
	require.NoError(t, env.st.Trader().Create(&store.Trader{
		ID: "t-aff-2", UserID: "user-a", Name: "Beta",
		AIModelID: "model-1", ExchangeID: "ex-1", StrategyID: "s-aff",
		DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
	}))

	_, _, err := mgr.HandleCallback(context.Background(), 1001, "user-a", out.DraftedProposals[0].ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, out.DraftedProposals[0].ProposalID))
	require.ErrorIs(t, err, store.ErrProposalStale)
}

func TestWaveC_TraderVersionTracksAllConfigFieldsAndRunID(t *testing.T) {
	base := &store.Trader{
		ID: "t-ver", Name: "Alpha", AIModelID: "m1", ExchangeID: "ex1", StrategyID: "s1",
		ScanIntervalMinutes: 5, IsCrossMargin: true, InitialBalance: 100, TradingSymbols: "BTCUSDT",
		CustomPrompt: "p1", OverrideBasePrompt: false, SystemPromptTemplate: "default",
		BTCETHLeverage: 10, AltcoinLeverage: 5, ShowInCompetition: false, RunID: 1,
	}
	v0 := traderVersion(base)

	mutations := []func(*store.Trader){
		func(tr *store.Trader) { tr.CustomPrompt = "p2" },
		func(tr *store.Trader) { tr.OverrideBasePrompt = true },
		func(tr *store.Trader) { tr.SystemPromptTemplate = "alt" },
		func(tr *store.Trader) { tr.BTCETHLeverage = 15 },
		func(tr *store.Trader) { tr.AltcoinLeverage = 8 },
		func(tr *store.Trader) { tr.ShowInCompetition = true },
		func(tr *store.Trader) { tr.RunID = 2 },
	}
	for i, mutate := range mutations {
		cp := *base
		mutate(&cp)
		assert.NotEqual(t, v0, traderVersion(&cp), "mutation %d must change traderVersion", i)
	}
}

func TestWaveC_RebindResetsInitialBalanceAndWritesSegment(t *testing.T) {
	env := newTGTestEnv(t)
	require.NoError(t, env.st.GormDB().Create(&store.Exchange{
		ID: "ex-2", UserID: "user-a", Name: "Gate 2", AccountName: "Gate 2",
		Type: "cex", ExchangeType: "gate", Enabled: true, AccountKey: "acct-gate-2",
		APIKey: "fedcba9876543210fedcba9876543210", SecretKey: "fedcba9876543210fedcba9876543210",
	}).Error)
	require.NoError(t, env.st.Strategy().Create(&store.Strategy{
		ID: "s-rebind", UserID: "user-a", Name: "RebindStrat", Config: mustJSON(t, store.GetDefaultStrategyConfig("zh")), Version: 1,
	}))
	require.NoError(t, env.st.Trader().Create(&store.Trader{
		ID: "t-rebind", UserID: "user-a", Name: "Rebind",
		AIModelID: "model-1", ExchangeID: "ex-1", StrategyID: "s-rebind",
		InitialBalance: 500, DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
	}))

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("rb1", "draft_trader_action", `{"action":"update","trader_id":"t-rebind","exchange_id":"ex-2"}`),
		textReply("ok"),
	}}
	mgr := env.newManager(llm)
	out := mgr.RunWithHooks(context.Background(), 1001, "rebind", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)

	_, _, err := mgr.HandleCallback(context.Background(), 1001, "user-a", out.DraftedProposals[0].ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, out.DraftedProposals[0].ProposalID))
	require.NoError(t, err)

	updated, err := env.st.Trader().GetByID("t-rebind")
	require.NoError(t, err)
	assert.Equal(t, "ex-2", updated.ExchangeID)
	assert.Equal(t, float64(0), updated.InitialBalance, "exchange rebind must reset initial_balance to 0")

	var segs []store.TraderAccountSegment
	require.NoError(t, env.st.GormDB().Where("trader_id = ?", "t-rebind").Find(&segs).Error)
	require.Len(t, segs, 1)
	assert.Equal(t, "ex-1", segs[0].FromExchangeID)
	assert.Equal(t, "ex-2", segs[0].ToExchangeID)
	assert.True(t, segs[0].InitialBalanceReset)
}

func TestWaveC_ForkNameUniquenessScanClampAndSort(t *testing.T) {
	env := newTGTestEnv(t)
	cfg := mustJSON(t, store.GetDefaultStrategyConfig("zh"))
	require.NoError(t, env.st.Strategy().Create(&store.Strategy{
		ID: "s-fk", UserID: "user-a", Name: "Base", Config: cfg, Version: 1,
	}))
	// Seed colliding fork names.
	require.NoError(t, env.st.Strategy().Create(&store.Strategy{
		ID: "s-fk-clash1", UserID: "user-a", Name: "Base (fork)", Config: cfg, Version: 1,
	}))
	require.NoError(t, env.st.Strategy().Create(&store.Strategy{
		ID: "s-fk-clash2", UserID: "user-a", Name: "Base (Alpha)", Config: cfg, Version: 1,
	}))
	require.NoError(t, env.st.Trader().Create(&store.Trader{
		ID: "t-z", UserID: "user-a", Name: "Alpha",
		AIModelID: "model-1", ExchangeID: "ex-1", StrategyID: "s-fk",
		DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
	}))
	require.NoError(t, env.st.Trader().Create(&store.Trader{
		ID: "t-a", UserID: "user-a", Name: "Zeta",
		AIModelID: "model-1", ExchangeID: "ex-1", StrategyID: "s-fk",
		DesiredState: store.TraderDesiredStopped, RuntimeStatus: store.TraderRuntimeStopped,
	}))

	affected, err := listAffectedTraders(env.st, "user-a", "s-fk")
	require.NoError(t, err)
	require.Len(t, affected, 2)
	assert.Equal(t, "Alpha", affected[0].TraderName, "listAffectedTraders must sort by TraderName then TraderID")
	assert.Equal(t, "Zeta", affected[1].TraderName)

	// Draft trader create with scan=1 clamps to 3; scan=120 clamps to 60.
	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("c1", "draft_trader_action", `{"action":"create","name":"Fast","ai_model_id":"model-1","exchange_id":"ex-1","strategy_id":"s-fk","scan_interval_minutes":1}`),
		textReply("ok"),
	}}
	mgr := env.newManager(llm)
	out := mgr.RunWithHooks(context.Background(), 1001, "create", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)
	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", out.DraftedProposals[0].ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, out.DraftedProposals[0].ProposalID))
	require.NoError(t, err)
	var fast store.Trader
	require.NoError(t, env.st.GormDB().Where("name = ?", "Fast").First(&fast).Error)
	assert.Equal(t, 3, fast.ScanIntervalMinutes, "scan interval must clamp to >= 3")

	// Fork strategy chooses a unique non-colliding name.
	llm.responses = []*mcp.LLMResponse{
		fnCall("f1", "draft_strategy_action", `{"action":"update","strategy_id":"s-fk","description":"forked"}`),
		textReply("ok"),
	}
	llm.calls = 0
	out2 := mgr.RunWithHooks(context.Background(), 1001, "fork", RunHooks{})
	require.Len(t, out2.DraftedProposals, 1)
	_, _, pickErr := mgr.HandleCallback(context.Background(), 1001, "user-a", out2.DraftedProposals[0].ProposalID, nofxiagent.ProposalOptionForkForTrader, "zh", tgTestAuth(env.st, 1001, out2.DraftedProposals[0].ProposalID))
	require.NoError(t, pickErr)
	assert.Equal(t, store.ProposalStatusPending, t07ProposalStatus(t, env.st, "user-a", out2.DraftedProposals[0].ProposalID), "fork picker must keep card pending before explicit target click")
	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", out2.DraftedProposals[0].ProposalID, "fork_target:0", "zh", tgTestAuth(env.st, 1001, out2.DraftedProposals[0].ProposalID))
	require.NoError(t, err)
	rebound, err := env.st.Trader().GetByID("t-z")
	require.NoError(t, err)
	forkedStrat, err := env.st.Strategy().Get("user-a", rebound.StrategyID)
	require.NoError(t, err)
	assert.Equal(t, "Base (Alpha) - 2", forkedStrat.Name)
}

func TestWaveC_HandoverRequiredMessageOnTelegramStart(t *testing.T) {
	env := newTGTestEnv(t)
	seedTraderForFixTest(t, env, "s-ho", "t-ho", false)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"HANDOVER_REQUIRED","error":"open positions require handover review"}`))
	}))
	defer srv.Close()
	var port int
	_, err := json.Marshal(srv.URL)
	require.NoError(t, err)
	port = mustPort(t, srv.Listener.Addr().String())

	llm := &mockLLM{responses: []*mcp.LLMResponse{
		fnCall("st1", "draft_trader_action", `{"action":"start","trader_id":"t-ho"}`),
		textReply("ok"),
	}}
	SetTaskSubmitterFactory(func(a *Agent) TaskSubmitter {
		return newTestHarnessSubmitter(t, a)
	})
	t.Cleanup(func() { SetTaskSubmitterFactory(nil) })
	mgr := NewManager(port, "tok", "alice@example.com", "user-a", mockGetLLM(llm),
		WithStore(env.st),
		WithBotSelfID(testBotSelfID),
		WithLangFunc(func() string { return "zh" }),
	)
	out := mgr.RunWithHooks(context.Background(), 1001, "start", RunHooks{})
	require.Len(t, out.DraftedProposals, 1)

	_, _, err = mgr.HandleCallback(context.Background(), 1001, "user-a", out.DraftedProposals[0].ProposalID, nofxiagent.ProposalOptionConfirm, "zh", tgTestAuth(env.st, 1001, out.DraftedProposals[0].ProposalID))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Web")
	assert.Contains(t, err.Error(), "交接")
}

func TestWaveC_AllowlistMarketReferencesAndAccountStateStatesMap(t *testing.T) {
	assert.True(t, isPathAllowed(http.MethodGet, "/api/market/references/gainers"))
	assert.True(t, isPathAllowed(http.MethodGet, "/api/market/references/gate_announcements"))
	assert.False(t, isPathAllowed(http.MethodGet, "/api/market/references/unknown"))
	assert.False(t, isPathAllowed(http.MethodGet, "/api/market/references/gainers/extra"))
	assert.False(t, isPathAllowed(http.MethodPost, "/api/market/references/gainers"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/exchanges/account-state", r.URL.Path)
		_, _ = w.Write([]byte(`{"states":{"ex-1":{"exchange_id":"ex-1","status":"ok","total_equity":1234.5,"available_balance":900.25}}}`))
	}))
	defer srv.Close()

	client := newConfirmedActionClient(mustPort(t, srv.Listener.Addr().String()), "tok")
	a := &Agent{execClient: client}
	eq, avail, _, err := a.fetchManualEquity(context.Background(), &store.Exchange{ID: "ex-1"}, "BTCUSDT")
	require.NoError(t, err)
	assert.Equal(t, 1234.5, eq)
	assert.Equal(t, 900.25, avail)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}

func mustPort(t *testing.T, addr string) int {
	t.Helper()
	var host string
	var port int
	require.NotEmpty(t, addr)
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			host = addr[:i]
			break
		}
	}
	require.NotEmpty(t, host)
	for _, ch := range addr[len(host)+1:] {
		port = port*10 + int(ch-'0')
	}
	require.Greater(t, port, 0)
	return port
}
