package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/manager"
	"nofx/mcp"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/gate/gatefake"
)

func waitAgentTraderRunning(t *testing.T, a *Agent, traderID string) {
	t.Helper()
	require.Eventually(t, func() bool {
		instance, err := a.traderManager.GetTrader(traderID)
		if err != nil {
			return false
		}
		running, _ := instance.GetStatus()["is_running"].(bool)
		return running
	}, 3*time.Second, 10*time.Millisecond, "trader %s must enter the running state", traderID)
}

// adoptAgentTrader pins the strategy's current version and opens a batch, the
// way an explicit start does. A flagged-running fixture needs it because a
// restore continues the adopted snapshot (08).
func adoptAgentTrader(t *testing.T, st *store.Store, traderID string) {
	t.Helper()
	row, err := st.Trader().GetByID(traderID)
	require.NoError(t, err)
	snapshot, err := st.Strategy().Adopt(row.UserID, row.StrategyID)
	require.NoError(t, err)
	require.NoError(t, st.Trader().MarkStartedAdopted(row.UserID, traderID,
		store.RunStrategyRef{ID: row.StrategyID, Version: snapshot.Version}))
}

func drainAgentTraderManager(tm *manager.TraderManager, known ...*trader.AutoTrader) {
	tm.StopAll()
	seen := make(map[*trader.AutoTrader]bool)
	stop := func(at *trader.AutoTrader) {
		if at != nil && !seen[at] {
			seen[at] = true
			at.Stop()
		}
	}
	for _, at := range tm.GetAllTraders() {
		stop(at)
	}
	for _, at := range known {
		stop(at)
	}
}

func revokeAgentTraderAuthorities(tm *manager.TraderManager, extraIDs ...string) {
	seen := make(map[string]bool)
	revoke := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			_ = tm.RevokeExecution(id, "test_cleanup")
		}
	}
	for _, id := range tm.GetTraderIDs() {
		revoke(id)
	}
	for _, id := range extraIDs {
		revoke(id)
	}
}

func newAgentTokenGateEnv(t *testing.T, contextWindow int, exchangeEnabled bool) (*Agent, *store.Store) {
	t.Helper()
	// Starts go through the account authority, which proves the real account
	// before a trader may run. Point the adapter at a controlled Gate.
	fake := gatefake.New()
	t.Cleanup(fake.Close)
	t.Setenv("GATE_API_BASE_PATH", fake.URL)
	t.Setenv("GATE_WS_URL", fake.WSURL)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())
	fake.SetAccount("0123456789abcdef0123456789abcdef", 58000901)
	st, err := store.New(filepath.Join(t.TempDir(), "agent-gate.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	require.NoError(t, st.AIModel().Create("default", "model-1", "Model", "deepseek", true, "sk-test", ""))
	maxOut := 65_536
	if contextWindow > 0 && contextWindow <= 65_536 {
		maxOut = 12_000
	}
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-1").
		UpdateColumns(map[string]any{"context_window": contextWindow, "max_output_tokens": maxOut}).Error)

	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m", "1h"}
	cfg.Indicators.Klines.PrimaryTimeframe = "5m"
	cfg.Indicators.Klines.PrimaryCount = 2000
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strategy-1", UserID: "default", Name: "oversized", Config: string(raw),
	}))

	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "exchange-1", UserID: "default", Name: "Gate fake", Type: "cex",
		ExchangeType: "gate", Enabled: exchangeEnabled,
		APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
	}).Error)
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-1", UserID: "default", Name: "trader-1", AIModelID: "model-1",
		ExchangeID: "exchange-1", StrategyID: "strategy-1",
		InitialBalance: 100, ScanIntervalMinutes: 3,
	}))

	tm := manager.NewTraderManager()
	a := New(tm, st, DefaultConfig(), slog.Default())
	// Registered after st.Close so LIFO drains loops, keepers and reload work
	// before the store closes and t.TempDir removes the database directory.
	t.Cleanup(func() {
		a.modelReloadWg.Wait()
		drainAgentTraderManager(tm)
		revokeAgentTraderAuthorities(tm, "trader-1")
	})
	return a, st
}

func TestAgentStartTraderReusesTokenGate(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 14_000, true)

	result, cards := callWriteTool(t, a, "default", 7, "zh", "manage_trader", `{"action":"start","trader_id":"trader-1"}`)
	require.Empty(t, cards, "a blocked start must not leave a card: %s", result)
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(result), &payload))
	require.Equal(t, true, payload["blocked"])
	require.Equal(t, "trader.start.token_over_limit", payload["error_key"])
	require.Contains(t, result, "14000")
	require.Contains(t, result, "model-1")
	require.NotContains(t, result, "Trader started")

	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.False(t, trader.IsRunning, "a blocked start must not mark the trader running")
}

func TestAgentStartTraderGatePassesOnOneMillionContext(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)

	result, cards := callWriteTool(t, a, "default", 7, "zh", "manage_trader", `{"action":"start","trader_id":"trader-1"}`)
	require.False(t, strings.Contains(result, "trader.start.token_over_limit"), result)
	require.False(t, strings.Contains(result, `"blocked":true`), result)
	require.Len(t, cards, 1, "a passing gate emits the start card: %s", result)

	// Confirming against a disabled exchange must fail before starting.
	require.NoError(t, st.GormDB().Model(&store.Exchange{}).Where("id = ?", "exchange-1").Update("enabled", false).Error)
	_, err := a.ConfirmProposal(context.Background(), "default", cards[0].ProposalID, ProposalOptionConfirm, "", "zh")
	require.Error(t, err, "the disabled exchange must fail start instead of silently passing")

	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.False(t, trader.IsRunning)
}
func TestAgentModelUpdateReloadsBoundTrader(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	// The strategy is intentionally small for this test.
	small := store.GetDefaultStrategyConfig("zh")
	small.CoinSource.StaticCoins = []string{"BTCUSDT"}
	small.Indicators.Klines.PrimaryCount = 20
	raw, err := json.Marshal(small)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Update(&store.Strategy{ID: "strategy-1", UserID: "default", Name: "oversized", Config: string(raw)}))

	require.NoError(t, a.traderManager.LoadUserTradersFromStore(st, "default"))
	before, err := a.traderManager.GetTrader("trader-1")
	require.NoError(t, err)
	ctx, _, _ := before.ModelCapability()
	require.Equal(t, 1_000_000, ctx)

	result := a.toolManageModelConfig("default", `{"action":"update","model_id":"model-1","context_window":128000,"max_output_tokens":65536}`)
	require.NotContains(t, result, `"error"`, result)

	stored, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, 128_000, stored.ContextWindow)

	after, err := a.traderManager.GetTrader("trader-1")
	require.NoError(t, err)
	require.Same(t, before, after, "the trader instance is kept; only its AI client is hot-swapped")
	ctx, _, _ = after.ModelCapability()
	require.Equal(t, 128_000, ctx)
}

func TestAgentModelDeleteRemovesBoundTraderFromMemory(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	require.NoError(t, a.traderManager.LoadUserTradersFromStore(st, "default"))
	_, err := a.traderManager.GetTrader("trader-1")
	require.NoError(t, err)
	adoptAgentTrader(t, st, "trader-1")

	result := a.toolManageModelConfig("default", `{"action":"delete","model_id":"model-1"}`)
	require.NotContains(t, string(result), `"error"`, string(result))

	_, err = a.traderManager.GetTrader("trader-1")
	require.Error(t, err, "a trader bound to a deleted model must leave memory")
	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.False(t, trader.IsRunning)
	require.Contains(t, trader.LastStopReason, store.TraderStopReasonModelDeleted)
}

func TestAgentUpdateTraderBindingBlockedKeepsOriginalState(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 14_000, true)
	// Add a 1M model and start the trader on it, then try to rebound to the small model.
	require.NoError(t, st.AIModel().Create("default", "big", "Big 1M", "deepseek", true, "sk-big", ""))
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "big").
		UpdateColumns(map[string]any{"context_window": 1_000_000, "max_output_tokens": 65_536}).Error)
	require.NoError(t, st.Trader().Update(&store.Trader{
		ID: "trader-1", UserID: "default", Name: "trader-1", AIModelID: "big",
		ExchangeID: "exchange-1", StrategyID: "strategy-1",
		InitialBalance: 100, ScanIntervalMinutes: 3, IsRunning: false,
	}))
	adoptAgentTrader(t, st, "trader-1")
	require.NoError(t, a.traderManager.LoadUserTradersFromStore(st, "default"))
	before, err := a.traderManager.GetTrader("trader-1")
	require.NoError(t, err)
	waitAgentTraderRunning(t, a, "trader-1")
	require.True(t, before.GetStatus()["is_running"].(bool), "test setup: trader must be running on the 1M model")

	result, cards := callWriteTool(t, a, "default", 7, "zh", "manage_trader", `{"action":"update","trader_id":"trader-1","ai_model_id":"model-1","exchange_id":"exchange-1","strategy_id":"strategy-1"}`)
	require.Contains(t, result, `"blocked":true`, result)
	require.Contains(t, result, `"error_key":"trader.update.token_over_limit"`, result)
	require.Empty(t, cards, "a blocked update must not leave a card")

	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.Equal(t, "big", trader.AIModelID, "blocked update must keep the original binding")
	require.True(t, trader.IsRunning, "blocked update must keep the running flag")

	after, err := a.traderManager.GetTrader("trader-1")
	require.NoError(t, err)
	require.Same(t, before, after)
	require.True(t, after.GetStatus()["is_running"].(bool), "blocked update must not stop the running trader")
	ctx, _, _ := after.ModelCapability()
	require.Equal(t, 1_000_000, ctx)
}

func TestAgentUpdateTraderBindingAllowedAppliesUpdate(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 128_000, true)
	require.NoError(t, st.AIModel().Create("default", "big", "Big 1M", "deepseek", true, "sk-big", ""))
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "big").
		UpdateColumns(map[string]any{"context_window": 1_000_000, "max_output_tokens": 65_536}).Error)
	require.NoError(t, st.Trader().Update(&store.Trader{
		ID: "trader-1", UserID: "default", Name: "trader-1", AIModelID: "model-1",
		ExchangeID: "exchange-1", StrategyID: "strategy-1",
		InitialBalance: 100, ScanIntervalMinutes: 3, IsRunning: false,
	}))

	_, res, result := confirmToolWrite(t, a, "default", 7, "zh", "manage_trader", `{"action":"update","trader_id":"trader-1","ai_model_id":"big","exchange_id":"exchange-1","strategy_id":"strategy-1"}`)
	require.NotContains(t, result, `"blocked":true`, result)
	require.NotContains(t, result, `"error"`, result)
	updated, ok := res.Result["trader"].(map[string]any)
	require.True(t, ok, "%+v", res.Result)
	require.Equal(t, "big", updated["ai_model_id"], "%+v", res.Result)

	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.Equal(t, "big", trader.AIModelID)
}

func TestAgentStartTraderDisabledModelReturnsModelDisabled(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 128_000, true)
	require.NoError(t, st.AIModel().Update("default", "model-1", false, "", "", "", ""))
	result, cards := callWriteTool(t, a, "default", 7, "zh", "manage_trader", `{"action":"start","trader_id":"trader-1"}`)
	require.Contains(t, result, `"error_key":"trader.start.model_disabled"`, result)
	require.NotContains(t, result, `"error_key":"trader.start.token_over_limit"`, result)
	require.Empty(t, cards)
}

func startAgentTestTrader(t *testing.T, a *Agent, st *store.Store) {
	t.Helper()
	adoptAgentTrader(t, st, "trader-1")
	require.NoError(t, a.traderManager.LoadUserTradersFromStore(st, "default"))
	waitAgentTraderRunning(t, a, "trader-1")
	startedInstance, err := a.traderManager.GetTrader("trader-1")
	require.NoError(t, err)

	// Stop joins the loop and its monitors, but the restore goroutine writes the
	// run-exited revoke only after Run returns. Under a loaded -race run that
	// write can land after the store closed and the temp dir is being removed,
	// so the fixture waits for it before its cleanups run. An update may have
	// restarted the trader under a new instance and epoch, so the current one
	// is resolved at cleanup time.
	t.Cleanup(func() {
		a.modelReloadWg.Wait()
		drainAgentTraderManager(a.traderManager, startedInstance)
		instance, err := a.traderManager.GetTrader("trader-1")
		if err != nil {
			return
		}
		instance.Stop()
		cfg, err := st.Trader().GetFullConfig("default", "trader-1")
		if err != nil || cfg.Exchange.AccountKey == "" {
			return
		}
		require.Eventually(t, func() bool {
			grant, err := st.AccountExecution().Get(cfg.Exchange.AccountKey)
			return err == nil && grant != nil && grant.Status == store.AccountExecutionRevoked
		}, 10*time.Second, 10*time.Millisecond, "the run-exited revoke was not written")
	})
}

func TestAgentUpdateTraderScanIntervalDoesNotBypassLoadGate(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)

	// Simulate a capability shrink applied outside A3-01: the running instance
	// still has the 1M client, the next load must gate on 14K.
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-1").
		UpdateColumns(map[string]any{"context_window": 14_000, "max_output_tokens": 12_000}).Error)

	_, res, result := confirmToolWrite(t, a, "default", 7, "zh", "manage_trader", `{"action":"update","trader_id":"trader-1","scan_interval_minutes":5}`)
	traderPayload, ok := res.Result["trader"].(map[string]any)
	require.True(t, ok, "Agent must report the persisted trader state: %s / %+v", result, res.Result)
	require.Equal(t, false, traderPayload["is_running"], "Agent must report the persisted stopped state: %s", result)
	require.Equal(t, true, res.Result["start_blocked"], "%+v", res.Result)
	require.Contains(t, res.Result["last_stop_reason"], store.TraderStopReasonTokenGate, "%+v", res.Result)
	foundBlockedWarning := false
	for _, w := range res.Warnings {
		if w.Code == "trader_update_start_blocked" {
			foundBlockedWarning = true
		}
	}
	require.True(t, foundBlockedWarning, "start-blocked update must report structured warning code: %+v", res.Warnings)

	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.False(t, trader.IsRunning)
	require.Contains(t, trader.LastStopReason, store.TraderStopReasonTokenGate)
	instance, err := a.traderManager.GetTrader("trader-1")
	require.NoError(t, err)
	require.False(t, instance.GetStatus()["is_running"].(bool), "load-gate block must not be bypassed by Run()")
}

func TestAgentUpdateTraderReportsActualRunningState(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)

	_, res, result := confirmToolWrite(t, a, "default", 7, "zh", "manage_trader", `{"action":"update","trader_id":"trader-1","scan_interval_minutes":5}`)
	traderPayload, ok := res.Result["trader"].(map[string]any)
	require.True(t, ok, "%s / %+v", result, res.Result)
	require.Equal(t, true, traderPayload["is_running"], "%+v", res.Result)
	require.NotContains(t, res.Result, "start_blocked", "%+v", res.Result)
	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.True(t, trader.IsRunning)
	waitAgentTraderRunning(t, a, "trader-1")
}

func TestAgentModelCapabilityShrinkRequiresForce(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)

	result := a.toolManageModelConfig("default", `{"action":"update","model_id":"model-1","context_window":14000,"max_output_tokens":12000}`)
	var payload struct {
		Blocked         bool             `json:"blocked"`
		ErrorKey        string           `json:"error_key"`
		Code            string           `json:"code"`
		AffectedTraders []kernelImpactA3 `json:"affected_traders"`
	}
	require.NoError(t, json.Unmarshal([]byte(result), &payload), result)
	require.True(t, payload.Blocked, result)
	require.Equal(t, "model.update.token_over_limit", payload.ErrorKey)
	require.Equal(t, "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS", payload.Code)
	require.Len(t, payload.AffectedTraders, 1)
	require.Equal(t, "trader-1", payload.AffectedTraders[0].TraderID)

	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, model.ContextWindow)
	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.True(t, trader.IsRunning)

	forced := a.toolManageModelConfig("default", `{"action":"update","model_id":"model-1","context_window":14000,"max_output_tokens":12000,"force":true}`)
	require.Contains(t, forced, `"forced":true`, forced)
	require.Contains(t, forced, `"reload_pending":true`, forced)
	a.modelReloadWg.Wait()
	model, err = st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, 14_000, model.ContextWindow)
	trader, err = st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.False(t, trader.IsRunning)
	require.Contains(t, trader.LastStopReason, store.TraderStopReasonModelCapabilityReduced)
}

type kernelImpactA3 struct {
	TraderID string `json:"trader_id"`
}

// N5: updating an already-disabled model must still run the shrink gate when a
// trader bound to it is running (for example a row disabled outside the normal
// flow). The check blocks without force and stops the trader with force,
// matching the REST surface.
func TestAgentUpdateDisabledModelCapabilityShrinkRequiresForce(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-1").
		UpdateColumns(map[string]any{"enabled": false}).Error)

	result := a.toolManageModelConfig("default", `{"action":"update","model_id":"model-1","context_window":14000,"max_output_tokens":12000}`)
	var blocked struct {
		Blocked         bool             `json:"blocked"`
		ErrorKey        string           `json:"error_key"`
		Code            string           `json:"code"`
		AffectedTraders []kernelImpactA3 `json:"affected_traders"`
	}
	require.NoError(t, json.Unmarshal([]byte(result), &blocked), result)
	require.True(t, blocked.Blocked, result)
	require.Equal(t, "model.update.token_over_limit", blocked.ErrorKey)
	require.Equal(t, "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS", blocked.Code)
	require.Len(t, blocked.AffectedTraders, 1)
	require.Equal(t, "trader-1", blocked.AffectedTraders[0].TraderID)

	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.False(t, model.Enabled, "the disabled state must be preserved")
	require.Equal(t, 1_000_000, model.ContextWindow, "a blocked disabled-model shrink must not be written")
	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.True(t, trader.IsRunning, "a blocked shrink must not stop the trader")

	forced := a.toolManageModelConfig("default", `{"action":"update","model_id":"model-1","context_window":14000,"max_output_tokens":12000,"force":true}`)
	require.Contains(t, forced, `"forced":true`, forced)
	require.Contains(t, forced, `"reload_pending":true`, forced)
	a.modelReloadWg.Wait()
	model, err = st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.False(t, model.Enabled)
	require.Equal(t, 14_000, model.ContextWindow, "force must apply the shrink for a disabled model")
	trader, err = st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.False(t, trader.IsRunning)
	require.Contains(t, trader.LastStopReason, store.TraderStopReasonModelCapabilityReduced)
}

func TestAgentRunStartedTraderPersistsRuntimeError(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	require.NoError(t, st.Trader().MarkStarted("default", "trader-1"))
	a.runStartedTrader("default", "trader-1", func() error { return errFakeRun })
	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.False(t, trader.IsRunning)
	require.Contains(t, trader.LastStopReason, store.TraderStopReasonRuntimeError)
	require.NotNil(t, trader.LastStoppedAt)
}

var errFakeRun = &simpleError{"grid init failed"}

type simpleError struct{ msg string }

func (e *simpleError) Error() string { return e.msg }

// B3-6: an Agent update with a legacy provider-slug binding resolves to the
// exact model id and heals the row instead of failing validation.
func TestAgentUpdateTraderLegacySlugHealsBinding(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	small := store.GetDefaultStrategyConfig("zh")
	small.CoinSource.StaticCoins = []string{"BTCUSDT"}
	small.Indicators.Klines.PrimaryCount = 20
	raw, err := json.Marshal(small)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Update(&store.Strategy{ID: "strategy-1", UserID: "default", Name: "small", Config: string(raw)}))
	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	trader.AIModelID = "deepseek"
	require.NoError(t, st.Trader().Update(trader))

	_, res, result := confirmToolWrite(t, a, "default", 7, "zh", "manage_trader", `{"action":"update","trader_id":"trader-1","strategy_id":"strategy-1"}`)
	require.NotContains(t, result, `"error"`, result)
	_ = res
	updated, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.Equal(t, "model-1", updated.AIModelID, "legacy slug must heal to the exact model id")
}

// A4-01: Agent `create` with an existing provider is an upsert and must run the
// same running-trader capability gate as `update`.
func TestAgentCreateUpsertCapabilityShrinkRequiresForce(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)

	result := a.toolManageModelConfig("default", `{"action":"create","provider":"deepseek","name":"Model","api_key":"sk-test","context_window":14000,"max_output_tokens":12000}`)
	var blocked struct {
		Blocked         bool             `json:"blocked"`
		Code            string           `json:"code"`
		ErrorKey        string           `json:"error_key"`
		AffectedTraders []kernelImpactA3 `json:"affected_traders"`
		RetryWithForce  bool             `json:"retry_with_force"`
	}
	require.NoError(t, json.Unmarshal([]byte(result), &blocked), result)
	require.True(t, blocked.Blocked, result)
	require.Equal(t, "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS", blocked.Code)
	require.Equal(t, "model.update.token_over_limit", blocked.ErrorKey)
	require.True(t, blocked.RetryWithForce)
	require.Len(t, blocked.AffectedTraders, 1)
	require.Equal(t, "trader-1", blocked.AffectedTraders[0].TraderID)

	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, model.ContextWindow, "blocked create-upsert must not write the smaller window")
	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.True(t, trader.IsRunning)

	forced := a.toolManageModelConfig("default", `{"action":"create","provider":"deepseek","name":"Model","api_key":"sk-test","context_window":14000,"max_output_tokens":12000,"force":true}`)
	require.Contains(t, forced, `"forced":true`, forced)
	require.Contains(t, forced, `"action":"create"`, forced)
	require.Contains(t, forced, `"reload_pending":true`, forced)
	a.modelReloadWg.Wait()
	model, err = st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, 14_000, model.ContextWindow)
	trader, err = st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.False(t, trader.IsRunning)
	require.Contains(t, trader.LastStopReason, store.TraderStopReasonModelCapabilityReduced)
}

// A4-01: a brand-new provider has no running trader bound to it, so no forced
// confirmation is required.
func TestAgentCreateNewProviderDoesNotRequireForce(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	result := a.toolManageModelConfig("default", `{"action":"create","provider":"qwen","name":"Qwen","api_key":"sk-test-qwen-123456","custom_model_name":"qwen3-max","context_window":128000,"max_output_tokens":65536}`)
	require.NotContains(t, result, `"blocked":true`, result)
	require.NotContains(t, result, `"error"`, result)
	model, err := st.AIModel().Get("default", "default_qwen")
	require.NoError(t, err)
	require.Equal(t, 128_000, model.ContextWindow)
}

// A4-01: a name/key-only create-upsert must not stop a running trader.
func TestAgentCreateUpsertNameOnlyDoesNotStopTrader(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)
	result := a.toolManageModelConfig("default", `{"action":"create","provider":"deepseek","name":"Renamed Model","api_key":"sk-test","custom_model_name":"deepseek-chat"}`)
	require.NotContains(t, result, `"blocked":true`, result)
	require.NotContains(t, result, `"error"`, result)
	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.True(t, trader.IsRunning)
}

// A4-02: the LLM tool schema must expose the force opt-in; otherwise the
// blocked response's retry_with_force is not actionable from a real chat turn.
func TestManageModelConfigSchemaExposesForce(t *testing.T) {
	var found bool
	for _, tool := range agentTools() {
		if tool.Function.Name != "manage_model_config" {
			continue
		}
		found = true
		props, ok := tool.Function.Parameters["properties"].(map[string]any)
		require.True(t, ok, "manage_model_config properties must be an object")
		force, ok := props["force"].(map[string]any)
		require.True(t, ok, "manage_model_config schema must expose force")
		require.Equal(t, "boolean", force["type"])
		desc, _ := force["description"].(string)
		require.Contains(t, desc, "running traders")
		require.Contains(t, desc, "force")
	}
	require.True(t, found, "manage_model_config tool not found")
}

// A4-01/A4-02: exercise the LLM tool dispatch exactly as a model tool call
// would: the schema-declared manage_model_config call must be blocked by
// default and force must be usable from the same path.
func TestAgentCreateUpsertGateThroughToolDispatch(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)

	call := func(args string) string {
		return a.handleToolCall(context.Background(), "default", 0, "zh", mcp.ToolCall{
			ID: "call-1", Type: "function",
			Function: mcp.ToolCallFunction{Name: "manage_model_config", Arguments: args},
		})
	}
	blocked := call(`{"action":"create","provider":"deepseek","name":"Model","api_key":"sk-test","context_window":14000,"max_output_tokens":12000}`)
	require.Contains(t, blocked, `"blocked":true`, blocked)
	require.Contains(t, blocked, `"force_schema_available":true`, blocked)
	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.True(t, trader.IsRunning)

	forced := call(`{"action":"create","provider":"deepseek","name":"Model","api_key":"sk-test","context_window":14000,"max_output_tokens":12000,"force":true}`)
	require.Contains(t, forced, `"forced":true`, forced)
	require.Contains(t, forced, `"action":"create"`, forced)
	a.modelReloadWg.Wait()
	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, 14_000, model.ContextWindow)
	trader, err = st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.False(t, trader.IsRunning)
}

// A4-05 safety side: a duplicate name must fail before force can stop any
// running trader, so an unwritable request has no side effect.
func TestAgentCreateUpsertForceDuplicateNameDoesNotStopTrader(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)
	require.NoError(t, st.AIModel().Create("default", "other-1", "Taken", "qwen", true, "sk-test-qwen-123456", ""))

	result := a.toolManageModelConfig("default", `{"action":"create","provider":"deepseek","name":"Taken","api_key":"sk-test","context_window":128000,"max_output_tokens":65536,"force":true}`)
	require.Contains(t, result, `"error"`, result)
	require.NotContains(t, result, `"forced":true`, result)
	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.True(t, trader.IsRunning, "a duplicate-name failure must not stop the running trader")
	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, model.ContextWindow)
}

// A5-01: create with a model_id that resolves to another provider's row must
// be rejected before any write. The store would otherwise update that row while
// the probe only looked at provider==args.Provider.
func TestAgentCreateModelIDCrossProviderRejected(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)

	cases := []struct {
		name string
		args string
	}{
		{"exact other provider id", `{"action":"create","provider":"qwen","model_id":"model-1","name":"Qwen","api_key":"sk-test-qwen-123456","custom_model_name":"qwen3-max","context_window":128000,"max_output_tokens":65536}`},
		{"legacy provider slug", `{"action":"create","provider":"qwen","model_id":"deepseek","name":"Qwen","api_key":"sk-test-qwen-123456","custom_model_name":"qwen3-max","context_window":128000,"max_output_tokens":65536}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := a.toolManageModelConfig("default", tc.args)
			var payload struct {
				Code              string `json:"code"`
				ModelID           string `json:"model_id"`
				ExistingProvider  string `json:"existing_provider"`
				RequestedProvider string `json:"requested_provider"`
			}
			require.NoError(t, json.Unmarshal([]byte(result), &payload), result)
			require.Equal(t, "MODEL_PROVIDER_MISMATCH", payload.Code, result)
			require.Equal(t, "model-1", payload.ModelID)
			require.Equal(t, "deepseek", payload.ExistingProvider)
			require.Equal(t, "qwen", payload.RequestedProvider)

			model, err := st.AIModel().Get("default", "model-1")
			require.NoError(t, err)
			require.Equal(t, 1_000_000, model.ContextWindow, "cross-provider create must not rewrite the row")
			require.Equal(t, "deepseek", model.Provider)
			trader, err := st.Trader().GetByID("trader-1")
			require.NoError(t, err)
			require.True(t, trader.IsRunning)
			instance, err := a.traderManager.GetTrader("trader-1")
			require.NoError(t, err)
			ctx, _, _ := instance.ModelCapability()
			require.Equal(t, 1_000_000, ctx, "the running client must keep its window")
		})
	}
}

// A5-01: the same conflict through the real LLM tool dispatch path.
func TestAgentCreateModelIDCrossProviderRejectedThroughToolDispatch(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)
	result := a.handleToolCall(context.Background(), "default", 0, "zh", mcp.ToolCall{
		ID: "call-1", Type: "function",
		Function: mcp.ToolCallFunction{Name: "manage_model_config", Arguments: `{"action":"create","provider":"qwen","model_id":"model-1","name":"Qwen","api_key":"sk-test-qwen-123456","custom_model_name":"qwen3-max","context_window":128000,"max_output_tokens":65536}`},
	})
	require.Contains(t, result, `"code":"MODEL_PROVIDER_MISMATCH"`, result)
	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, model.ContextWindow)
	require.NotContains(t, result, `"status":"ok"`, result)
}

// A5-01 X1d: after a rejected cross-provider create, a benign rename must not
// hot-swap a smaller window into the running trader.
func TestAgentCreateRejectedThenRenameKeepsRunningWindow(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)

	_ = a.toolManageModelConfig("default", `{"action":"create","provider":"qwen","model_id":"model-1","name":"Qwen","api_key":"sk-test-qwen-123456","custom_model_name":"qwen3-max","context_window":128000,"max_output_tokens":65536}`)
	result := a.toolManageModelConfig("default", `{"action":"update","model_id":"model-1","name":"Renamed"}`)
	require.NotContains(t, result, `"error"`, result)

	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, model.ContextWindow)
	instance, err := a.traderManager.GetTrader("trader-1")
	require.NoError(t, err)
	ctx, _, _ := instance.ModelCapability()
	require.Equal(t, 1_000_000, ctx, "a rename must not apply the rejected smaller window")
}

// A5-03: a custom model_id on a genuinely new row must use the explicit
// provider instead of guessing it from the id.
func TestAgentCreateCustomModelIDUsesExplicitProvider(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	result := a.toolManageModelConfig("default", `{"action":"create","provider":"qwen","model_id":"my-model","name":"My Model","api_key":"sk-test-qwen-123456","custom_model_name":"qwen3-max","context_window":128000,"max_output_tokens":65536}`)
	require.NotContains(t, result, `"error"`, result)
	model, err := st.AIModel().Get("default", "my-model")
	require.NoError(t, err)
	require.Equal(t, "qwen", model.Provider)
	require.Equal(t, 128_000, model.ContextWindow)
}

// A5-04: a name/key-only create-upsert must keep the stored reasoning effort.
func TestAgentCreateUpsertKeepsReasoningEffort(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, false)
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-1").
		UpdateColumns(map[string]any{"reasoning_effort": "high"}).Error)

	result := a.toolManageModelConfig("default", `{"action":"create","provider":"deepseek","name":"Renamed","api_key":"sk-test"}`)
	require.NotContains(t, result, `"error"`, result)
	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, "high", model.ReasoningEffort)
}

// A5-02: the Agent strategy save gate must ignore a persisted observation that
// was produced by a different (larger) strategy configuration. Without the
// config binding, a 995K observation on a 1M model permanently blocks the user
// from shrinking the strategy to fit.
func TestAgentStrategySaveIgnoresObservedFromOldConfig(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)

	row, err := st.Strategy().Get("default", "strategy-1")
	require.NoError(t, err)
	var cfg store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(row.Config), &cfg))
	cfg.Indicators.Klines.PrimaryCount = 1457
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Update(&store.Strategy{ID: "strategy-1", UserID: "default", Name: "oversized", Config: string(raw)}))

	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	hash := kernel.PromptConfigFingerprintForModel(&cfg, model)
	require.NoError(t, st.GormDB().Model(&store.Trader{}).Where("id = ?", "trader-1").
		UpdateColumns(map[string]any{
			"last_prompt_input_tokens":  995_000,
			"last_prompt_output_budget": 8_000,
			"last_prompt_config_hash":   hash,
		}).Error)

	// Control: the unchanged config still uses the observation and is rejected.
	control, _ := callWriteTool(t, a, "default", 7, "zh", "manage_strategy", `{"action":"update","strategy_id":"strategy-1","config":{"ai_config":{"indicators":{"klines":{"primary_count":1457}}}},"allow_clamped_update":true}`)
	require.Contains(t, control, "STRATEGY_TOKEN_OVER_LIMIT", control)
	require.Contains(t, control, "最近真实运行时观测的 prompt 输入 995000", control)
	require.NotContains(t, control, "策略渲染 prompt 估算", control)
	var controlPayload struct {
		TokenEstimate store.TokenEstimate `json:"token_estimate"`
	}
	require.NoError(t, json.Unmarshal([]byte(control), &controlPayload), control)
	require.Equal(t, store.PromptBasisObservedRuntime, controlPayload.TokenEstimate.PromptBasis,
		"Agent observed-dominated basis must not be labelled as rendered")
	require.Equal(t, 995_000, controlPayload.TokenEstimate.ObservedInputTokens)

	// Shrinking the strategy changes the fingerprint, so the stale observation
	// no longer blocks the save.
	_, _, result := confirmToolWrite(t, a, "default", 7, "zh", "manage_strategy", `{"action":"update","strategy_id":"strategy-1","config":{"ai_config":{"indicators":{"klines":{"primary_count":300}}}},"allow_clamped_update":true}`)
	require.NotContains(t, result, "STRATEGY_TOKEN_OVER_LIMIT", result)
	require.NotContains(t, result, `"error"`, result)

	updated, err := st.Strategy().Get("default", "strategy-1")
	require.NoError(t, err)
	var saved store.StrategyConfig
	require.NoError(t, json.Unmarshal([]byte(updated.Config), &saved))
	require.Equal(t, 300, saved.Indicators.Klines.PrimaryCount)
}

// A4-05: an Agent force write failure must report that affected traders were
// already stopped, not just a generic store error.
func TestAgentForceWriteFailureReportsStoppedTraders(t *testing.T) {
	a, st := newAgentTokenGateEnv(t, 1_000_000, true)
	startAgentTestTrader(t, a, st)
	require.NoError(t, st.GormDB().Exec(
		`CREATE TRIGGER fail_ai_model_update BEFORE UPDATE ON ai_models BEGIN SELECT RAISE(ABORT, 'injected model write failure'); END;`).Error)

	result := a.toolManageModelConfig("default", `{"action":"update","model_id":"model-1","context_window":14000,"max_output_tokens":12000,"force":true}`)
	require.NotContains(t, result, "injected model write failure")
	require.NotContains(t, result, "desired_state")
	require.NotContains(t, result, "runtime_status")
	var payload struct {
		Code           string `json:"code"`
		StoppedTraders int    `json:"stopped_traders"`
		Warning        struct {
			Code   string         `json:"code"`
			Params map[string]int `json:"params"`
		} `json:"warning"`
	}
	require.NoError(t, json.Unmarshal([]byte(result), &payload), result)
	require.Equal(t, "MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS", payload.Code)
	require.Equal(t, 1, payload.StoppedTraders)
	require.Equal(t, "MODEL_FORCED_STOP_WRITE_FAILED", payload.Warning.Code)
	require.Equal(t, 1, payload.Warning.Params["stopped_traders"])

	model, err := st.AIModel().Get("default", "model-1")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, model.ContextWindow)
	trader, err := st.Trader().GetByID("trader-1")
	require.NoError(t, err)
	require.False(t, trader.IsRunning)
	require.Contains(t, trader.LastStopReason, store.TraderStopReasonModelCapabilityReduced)
}
