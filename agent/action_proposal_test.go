package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/manager"
	"nofx/mcp"
	"nofx/store"
	"nofx/trader/gate/gatefake"
)

type proposalTestEnv struct {
	agent *Agent
	store *store.Store
	tm    *manager.TraderManager
}

func newProposalTestEnv(t *testing.T) *proposalTestEnv {
	t.Helper()
	fake := gatefake.New()
	t.Cleanup(fake.Close)
	t.Setenv("GATE_API_BASE_PATH", fake.URL)
	t.Setenv("GATE_WS_URL", fake.WSURL)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())
	t.Setenv("NOFX_EXECUTION_VOLUME", "")
	fake.SetAccount("0123456789abcdef0123456789abcdef", 58000903)

	st, err := store.New(filepath.Join(t.TempDir(), "action-proposal.db"))
	require.NoError(t, err)

	tm := manager.NewTraderManager()
	t.Cleanup(func() {
		drainAgentTraderManager(tm)
		revokeAgentTraderAuthorities(tm, "trader-a-running", "trader-a-stopped")
		running := tm.GetAllTraders()
		for _, tr := range running {
			tr.Stop()
		}
		// Stop joins the loop, but the restore goroutine writes the run-exited
		// revoke after Run returns; wait for it before the store and TempDir go
		// away, otherwise -race fails the cleanup with "directory not empty".
		for id := range running {
			cfg, err := st.Trader().GetFullConfig("user-a", id)
			if err != nil || cfg.Exchange.AccountKey == "" {
				continue
			}
			key := cfg.Exchange.AccountKey
			require.Eventually(t, func() bool {
				grant, err := st.AccountExecution().Get(key)
				return err == nil && grant != nil && grant.Status == store.AccountExecutionRevoked
			}, 10*time.Second, 10*time.Millisecond, "the run-exited revoke was not written for %s", id)
		}
		_ = st.Close()
	})

	for _, uid := range []string{"user-a", "user-b"} {
		require.NoError(t, st.AIModel().Create(uid, "model-"+uid, "Model "+uid, "deepseek", true, "sk-test-"+uid, ""))
		require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-"+uid).
			UpdateColumns(map[string]any{"context_window": 1_000_000, "max_output_tokens": 65_536}).Error)
		require.NoError(t, st.GormDB().Create(&store.Exchange{
			ID: "ex-" + uid, UserID: uid, Name: "Gate " + uid, Type: "cex",
			ExchangeType: "gate", Enabled: true,
			APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
		}).Error)
	}

	smallCfg := store.GetDefaultStrategyConfig("zh")
	smallCfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	smallCfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m"}
	smallCfg.Indicators.Klines.PrimaryTimeframe = "5m"
	smallCfg.Indicators.Klines.PrimaryCount = 20
	smallCfg.RiskControl.BTCETHMaxLeverage = 5
	smallCfg.RiskControl.PositionPercent = 10
	smallCfgJSON, err := json.Marshal(smallCfg)
	require.NoError(t, err)

	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-a1", UserID: "user-a", Name: "Alpha Trend", Description: "initial desc", Config: string(smallCfgJSON),
	}))
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-a-unused", UserID: "user-a", Name: "Unused Strategy", Config: string(smallCfgJSON),
	}))
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-default", UserID: "system", Name: "Built-in Default", Config: string(smallCfgJSON), IsDefault: true,
	}))
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-b1", UserID: "user-b", Name: "User B Strategy", Config: string(smallCfgJSON),
	}))

	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-a-stopped", UserID: "user-a", Name: "Alpha Stopped",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-a1",
		InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-a-running", UserID: "user-a", Name: "Alpha Running",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-a1",
		InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: true, IsCrossMargin: true,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-b1", UserID: "user-b", Name: "User B Trader",
		AIModelID: "model-user-b", ExchangeID: "ex-user-b", StrategyID: "strat-b1",
		InitialBalance: 2000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
	}))
	adoptAgentTrader(t, st, "trader-a-running")

	a := New(tm, st, DefaultConfig(), slog.Default())
	require.NoError(t, tm.LoadUserTradersFromStore(st, "user-a"))
	waitAgentTraderRunning(t, a, "trader-a-running")

	return &proposalTestEnv{agent: a, store: st, tm: tm}
}

func runScriptedToolTurn(t *testing.T, a *Agent, ctx context.Context, storeUserID string, userID int64, lang, toolName, argsJSON string) ([]ActionProposal, string, string) {
	t.Helper()
	client := &scriptedAIClient{
		fullResponses: []*mcp.LLMResponse{
			{ToolCalls: []mcp.ToolCall{toolCall("call_write_1", toolName, argsJSON)}},
			{Content: "已生成确认卡片，请确认后再执行。"},
		},
	}
	a.SetAIClient(client)

	var proposals []ActionProposal
	onEvent := func(event, data string) {
		if event == StreamEventActionProposal {
			var p ActionProposal
			require.NoError(t, json.Unmarshal([]byte(data), &p), "action_proposal SSE payload must be valid JSON: %s", data)
			proposals = append(proposals, p)
		}
	}

	reply, handled, err := a.runAgenticTurn(ctx, storeUserID, userID, lang, "执行修改", onEvent)
	require.NoError(t, err)
	require.True(t, handled)

	var toolResult string
	if len(client.fullRequests) >= 2 {
		for _, m := range client.fullRequests[1].Messages {
			if m.Role == "tool" && m.ToolCallID == "call_write_1" {
				toolResult = m.Content
			}
		}
	}
	return proposals, toolResult, reply
}

func oneProposal(t *testing.T, env *proposalTestEnv, toolName, argsJSON string) ActionProposal {
	t.Helper()
	proposals, toolResult, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 101, "zh", toolName, argsJSON)
	require.Len(t, proposals, 1, "expected exactly one proposal, tool result: %s", toolResult)
	return proposals[0]
}

// AC-01/AC-03/AC-08: the row carries identity, object version, affected set,
// options and expiry; a rebuilt process confirms the same card once, writes the
// config in the same transaction and returns the same operation id on retry.
func TestProposalPersistsAndRebuildConfirmsOnce(t *testing.T) {
	env := newProposalTestEnv(t)
	p := oneProposal(t, env, "manage_strategy",
		`{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
	assert.Equal(t, ProposalActionStrategyUpdate, p.ActionKind)
	assert.Equal(t, ProposalStatusPending, p.Status)
	assert.Equal(t, "web", p.Channel)
	assert.Equal(t, int64(1), p.ObjectVersion)
	assert.NotEmpty(t, p.Diff)
	assert.Len(t, p.AffectedTraders, 2)
	assert.True(t, p.ExpiresAt.After(time.Now().Add(4*time.Minute)))

	rebuilt := New(env.tm, env.store, DefaultConfig(), slog.Default())
	// strat-a1 is shared by two traders, so the card offers apply_shared /
	// fork_for_trader instead of a bare confirm.
	res, err := rebuilt.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionApplyShared, "", "zh")
	require.NoError(t, err)
	assert.Equal(t, ProposalStatusConfirmed, res.Status)
	assert.Equal(t, ProposalOptionApplyShared, res.Option, "the result reports the resolved option")
	assert.NotEmpty(t, res.OperationID)
	assert.Equal(t, "saved", res.Stage, "the result carries the executor's actual stage")
	assert.Contains(t, res.RefreshScopes, "strategies")
	assert.Contains(t, res.RefreshScopes, "workspace_summary")

	updated, err := env.store.Strategy().Get("user-a", "strat-a1")
	require.NoError(t, err)
	cfg, err := updated.ParseConfig()
	require.NoError(t, err)
	assert.Equal(t, 12, cfg.RiskControl.BTCETHMaxLeverage)

	again, err := rebuilt.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionApplyShared, "", "zh")
	require.NoError(t, err)
	assert.True(t, again.AlreadyProcessed)
	assert.Equal(t, res.OperationID, again.OperationID, "the original operation id is returned")
	updated2, err := env.store.Strategy().Get("user-a", "strat-a1")
	require.NoError(t, err)
	assert.Equal(t, updated.Version, updated2.Version, "the write executed exactly once")
}

// AC-02: concurrent confirms have one winner; the rest report already
// processed and never execute again.
func TestProposalConcurrentConfirmExecutesOnce(t *testing.T) {
	env := newProposalTestEnv(t)
	p := oneProposal(t, env, "manage_trader",
		`{"action":"update","trader_id":"trader-a-stopped","scan_interval_minutes":10}`)

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err, "every concurrent confirm resolves to the same committed result")
	}
	tr, err := env.store.Trader().GetByID("trader-a-stopped")
	require.NoError(t, err)
	assert.Equal(t, 10, tr.ScanIntervalMinutes)
}

// AC-02: a cancel that wins the race blocks a later confirm with 409 semantics.
func TestProposalCancelBlocksConfirm(t *testing.T) {
	env := newProposalTestEnv(t)
	p := oneProposal(t, env, "manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
	res, err := env.agent.CancelProposal(context.Background(), "user-a", p.ProposalID, "zh")
	require.NoError(t, err)
	assert.Equal(t, ProposalStatusCancelled, res.Status)
	_, err = env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.ErrorIs(t, err, ErrProposalAlreadyResolved)
	_, err = env.store.Strategy().Get("user-a", "strat-a-unused")
	require.NoError(t, err, "cancel must not delete the strategy")
}

// AC-04: a card that says 5 -> 12 cannot overwrite a newer web save of 7.
func TestProposalRejectsStaleObjectVersion(t *testing.T) {
	env := newProposalTestEnv(t)
	p := oneProposal(t, env, "manage_strategy",
		`{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)

	saved, err := env.store.Strategy().Get("user-a", "strat-a1")
	require.NoError(t, err)
	savedCfg, err := saved.ParseConfig()
	require.NoError(t, err)
	savedCfg.RiskControl.BTCETHMaxLeverage = 7
	raw, err := json.Marshal(savedCfg)
	require.NoError(t, err)
	saved.Config = string(raw)
	_, err = env.store.Strategy().SaveVersion(saved, saved.Version)
	require.NoError(t, err)

	_, err = env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionApplyShared, "", "zh")
	require.ErrorIs(t, err, ErrProposalStale)
	kept, err := env.store.Strategy().Get("user-a", "strat-a1")
	require.NoError(t, err)
	cfg, err := kept.ParseConfig()
	require.NoError(t, err)
	assert.Equal(t, 7, cfg.RiskControl.BTCETHMaxLeverage)
	stored, ok := env.agent.ensureProposals().Get(context.Background(), "user-a", p.ProposalID)
	require.True(t, ok)
	assert.Equal(t, ProposalStatusSuperseded, stored.Status)
}

// AC-05: expiry is 410 semantics and never executes; the original expiry is
// not extended by a retry.
func TestProposalExpiryIsNotExtended(t *testing.T) {
	env := newProposalTestEnv(t)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	env.agent.SetProposalClock(func() time.Time { return now })
	p := oneProposal(t, env, "manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
	originalExpiry := p.ExpiresAt

	env.agent.SetProposalClock(func() time.Time { return now.Add(6 * time.Minute) })
	_, err := env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.ErrorIs(t, err, ErrProposalExpired)
	stored, ok := env.agent.ensureProposals().Get(context.Background(), "user-a", p.ProposalID)
	require.True(t, ok)
	assert.Equal(t, ProposalStatusExpired, stored.Status)
	assert.Equal(t, originalExpiry.UnixMilli(), stored.ExpiresAt.UnixMilli())
	_, err = env.store.Strategy().Get("user-a", "strat-a-unused")
	require.NoError(t, err)
}

// AC-05/AC-06: a foreign card is invisible (404), and an option the card never
// showed is a 400 semantic validation error.
func TestProposalVisibilityAndInvalidOption(t *testing.T) {
	env := newProposalTestEnv(t)
	p := oneProposal(t, env, "manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
	_, err := env.agent.ConfirmProposal(context.Background(), "user-b", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.ErrorIs(t, err, ErrProposalNotFound)
	_, err = env.agent.CancelProposal(context.Background(), "user-b", p.ProposalID, "zh")
	require.ErrorIs(t, err, ErrProposalNotFound)
	_, err = env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, "yolo", "", "zh")
	require.ErrorIs(t, err, ErrProposalInvalidOption)
}

// AC-15: clearing the session fences a late confirm; no write happens.
func TestClearSessionFencesLateConfirm(t *testing.T) {
	env := newProposalTestEnv(t)
	p := oneProposal(t, env, "manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
	_, err := env.agent.HandleMessageStreamForStoreUser(context.Background(), "user-a", SessionUserIDFromKey("user-a"), "/clear", nil)
	require.NoError(t, err)
	_, err = env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	// Clear supersedes the pending card; a late confirm is refused with 409
	// semantics either as stale or as already resolved.
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrProposalStale) || errors.Is(err, ErrProposalAlreadyResolved), "got %v", err)
	_, err = env.store.Strategy().Get("user-a", "strat-a-unused")
	require.NoError(t, err)
}

// AC-07: a model-supplied confirmed flag or a tool return never authorizes.
func TestModelSuppliedConfirmedNeverAuthorizes(t *testing.T) {
	env := newProposalTestEnv(t)
	proposals, toolResult, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 101, "zh",
		"manage_strategy", `{"action":"create","name":"Ghost Strategy","confirmed":true}`)
	require.Len(t, proposals, 1, "the create must produce a card, tool result: %s", toolResult)
	assert.Equal(t, ProposalActionStrategyCreate, proposals[0].ActionKind)
	_, exists := findStrategyByName(t, env.store, "user-a", "Ghost Strategy")
	require.False(t, exists, "nothing may be written before the deterministic confirm")

	pending, _ := env.agent.ensureProposals().Get(context.Background(), "user-a", proposals[0].ProposalID)
	assert.Equal(t, ProposalStatusPending, pending.Status)
	raw := env.agent.handleToolCall(context.Background(), "user-a", 101, "zh", toolCall("call_fake", "manage_strategy", `{"action":"list"}`))
	assert.NotContains(t, raw, proposals[0].ProposalID)
	still, _ := env.agent.ensureProposals().Get(context.Background(), "user-a", proposals[0].ProposalID)
	assert.Equal(t, ProposalStatusPending, still.Status)
}

// AC-11: the stop card carries ticket 13's non-grid stop explanation; cancel
// performs zero cancellations and confirm returns the stop operation id.
func TestStopProposalSameSourceAndCancelZeroCancellations(t *testing.T) {
	env := newProposalTestEnv(t)
	p := oneProposal(t, env, "manage_trader", `{"action":"stop","trader_id":"trader-a-running"}`)
	assert.Equal(t, ProposalActionTraderStop, p.ActionKind)
	renderedStopWarnings := make([]string, 0, len(p.Warnings))
	for _, w := range p.Warnings {
		renderedStopWarnings = append(renderedStopWarnings, RenderProposalWarning(w, "zh"))
	}
	assert.Contains(t, renderedStopWarnings, kernel.InFlightOrderStopWarning("zh"))

	_, err := env.agent.CancelProposal(context.Background(), "user-a", p.ProposalID, "zh")
	require.NoError(t, err)
	tr, err := env.store.Trader().GetByID("trader-a-running")
	require.NoError(t, err)
	assert.True(t, tr.Running(), "cancel must not stop or cancel anything")

	p2 := oneProposal(t, env, "manage_trader", `{"action":"stop","trader_id":"trader-a-running"}`)
	res, err := env.agent.ConfirmProposal(context.Background(), "user-a", p2.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	assert.NotEmpty(t, res.OperationID)
	assert.Contains(t, []string{"succeeded", "pending", "severe"}, res.Stage)
	tr, err = env.store.Trader().GetByID("trader-a-running")
	require.NoError(t, err)
	assert.False(t, tr.Running())
}

func TestProposalNotFoundIncludesReproposeGuidance(t *testing.T) {
	rw := httptest.NewRecorder()
	writeProposalError(rw, ErrProposalNotFound)
	require.Equal(t, http.StatusNotFound, rw.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rw.Body.Bytes(), &body))
	assert.Equal(t, "PROPOSAL_NOT_FOUND", body["code"])
	assert.NotContains(t, body, "error", "v2 wire errors never carry raw error strings")
	assert.Contains(t, body, "params")
	params, _ := body["params"].(map[string]any)
	assert.Contains(t, RenderProposalCodeText("PROPOSAL_NOT_FOUND", params, "zh"), "重新发起")
	assert.Contains(t, RenderProposalCodeText("PROPOSAL_NOT_FOUND", params, "en"), "propose again")

}
