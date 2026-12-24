package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/manager"
	"nofx/mcp"
	"nofx/store"
)

type proposalTestEnv struct {
	agent *Agent
	store *store.Store
	tm    *manager.TraderManager
}

func newProposalTestEnv(t *testing.T) *proposalTestEnv {
	t.Helper()
	t.Setenv("NOFX_AGENT_V2", "1")

	st, err := store.New(filepath.Join(t.TempDir(), "action-proposal.db"))
	require.NoError(t, err)

	tm := manager.NewTraderManager()
	t.Cleanup(func() {
		for _, tr := range tm.GetAllTraders() {
			tr.Stop()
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

	// Second model for user-a so trader update can switch models cleanly.
	require.NoError(t, st.AIModel().Create("user-a", "model-user-a-2", "Model A2", "qwen", true, "sk-test-a2", ""))
	require.NoError(t, st.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-user-a-2").
		UpdateColumns(map[string]any{"context_window": 1_000_000, "max_output_tokens": 65_536}).Error)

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

func TestAgenticWriteGateBlocksAllSixWriteActionsAndEmitsProposal(t *testing.T) {
	cases := []struct {
		name           string
		toolName       string
		argsJSON       string
		wantActionKind string
		checkUnchanged func(t *testing.T, env *proposalTestEnv)
		checkProposal  func(t *testing.T, p ActionProposal)
	}{
		{
			name:           "manage_strategy update",
			toolName:       "manage_strategy",
			argsJSON:       `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":12}}}`,
			wantActionKind: ProposalActionStrategyUpdate,
			checkUnchanged: func(t *testing.T, env *proposalTestEnv) {
				s, err := env.store.Strategy().Get("user-a", "strat-a1")
				require.NoError(t, err)
				cfg, err := s.ParseConfig()
				require.NoError(t, err)
				assert.Equal(t, 5, cfg.RiskControl.BTCETHMaxLeverage, "strategy leverage must stay unchanged before confirmation")
			},
			checkProposal: func(t *testing.T, p ActionProposal) {
				assert.NotEmpty(t, p.Diff)
				assert.Len(t, p.AffectedTraders, 2)
			},
		},
		{
			name:           "manage_strategy delete",
			toolName:       "manage_strategy",
			argsJSON:       `{"action":"delete","strategy_id":"strat-a-unused"}`,
			wantActionKind: ProposalActionStrategyDelete,
			checkUnchanged: func(t *testing.T, env *proposalTestEnv) {
				s, err := env.store.Strategy().Get("user-a", "strat-a-unused")
				require.NoError(t, err)
				assert.Equal(t, "Unused Strategy", s.Name)
			},
			checkProposal: func(t *testing.T, p ActionProposal) {
				assert.NotEmpty(t, p.Diff)
				assert.Empty(t, p.AffectedTraders)
			},
		},
		{
			name:           "manage_trader update",
			toolName:       "manage_trader",
			argsJSON:       `{"action":"update","trader_id":"trader-a-stopped","scan_interval_minutes":15,"is_cross_margin":false}`,
			wantActionKind: ProposalActionTraderUpdate,
			checkUnchanged: func(t *testing.T, env *proposalTestEnv) {
				tr, err := env.store.Trader().GetByID("trader-a-stopped")
				require.NoError(t, err)
				assert.Equal(t, 5, tr.ScanIntervalMinutes)
				assert.True(t, tr.IsCrossMargin)
			},
			checkProposal: func(t *testing.T, p ActionProposal) {
				assert.GreaterOrEqual(t, len(p.Diff), 2)
				require.Len(t, p.AffectedTraders, 1)
				assert.Equal(t, "trader-a-stopped", p.AffectedTraders[0].TraderID)
				assert.False(t, p.AffectedTraders[0].IsRunning)
			},
		},
		{
			name:           "manage_trader start",
			toolName:       "manage_trader",
			argsJSON:       `{"action":"start","trader_id":"trader-a-stopped"}`,
			wantActionKind: ProposalActionTraderStart,
			checkUnchanged: func(t *testing.T, env *proposalTestEnv) {
				tr, err := env.store.Trader().GetByID("trader-a-stopped")
				require.NoError(t, err)
				assert.False(t, tr.IsRunning, "trader must remain stopped before confirmation")
			},
			checkProposal: func(t *testing.T, p ActionProposal) {
				assert.NotEmpty(t, p.Diff)
				require.Len(t, p.AffectedTraders, 1)
				assert.Equal(t, "trader-a-stopped", p.AffectedTraders[0].TraderID)
				assert.False(t, p.AffectedTraders[0].IsRunning)
			},
		},
		{
			name:           "manage_trader stop",
			toolName:       "manage_trader",
			argsJSON:       `{"action":"stop","trader_id":"trader-a-running"}`,
			wantActionKind: ProposalActionTraderStop,
			checkUnchanged: func(t *testing.T, env *proposalTestEnv) {
				tr, err := env.store.Trader().GetByID("trader-a-running")
				require.NoError(t, err)
				assert.True(t, tr.IsRunning, "trader must remain running before confirmation")
				inst, err := env.tm.GetTrader("trader-a-running")
				require.NoError(t, err)
				assert.Equal(t, true, inst.GetStatus()["is_running"])
			},
			checkProposal: func(t *testing.T, p ActionProposal) {
				assert.NotEmpty(t, p.Diff)
				require.Len(t, p.AffectedTraders, 1)
				assert.Equal(t, "trader-a-running", p.AffectedTraders[0].TraderID)
				assert.True(t, p.AffectedTraders[0].IsRunning)
				assert.Contains(t, p.Warnings, kernel.InFlightOrderStopWarning("zh"))
			},
		},
		{
			name:           "manage_trader delete",
			toolName:       "manage_trader",
			argsJSON:       `{"action":"delete","trader_id":"trader-a-stopped"}`,
			wantActionKind: ProposalActionTraderDelete,
			checkUnchanged: func(t *testing.T, env *proposalTestEnv) {
				tr, err := env.store.Trader().GetByID("trader-a-stopped")
				require.NoError(t, err)
				assert.Equal(t, "Alpha Stopped", tr.Name)
			},
			checkProposal: func(t *testing.T, p ActionProposal) {
				assert.NotEmpty(t, p.Diff)
				require.Len(t, p.AffectedTraders, 1)
				assert.Equal(t, "trader-a-stopped", p.AffectedTraders[0].TraderID)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newProposalTestEnv(t)

			proposals, toolResult, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 101, "zh", tc.toolName, tc.argsJSON)
			require.Len(t, proposals, 1, "expected exactly 1 action_proposal SSE event")

			p := proposals[0]
			assert.NotEmpty(t, p.ProposalID)
			assert.Equal(t, tc.wantActionKind, p.ActionKind)
			assert.Equal(t, ProposalStatusPending, p.Status)
			assert.NotEmpty(t, p.Title)
			assert.NotEmpty(t, p.Summary)
			assert.NotEmpty(t, p.Options)
			assert.True(t, p.ExpiresAt.After(time.Now().Add(4*time.Minute)), "proposal TTL should be 5 minutes")

			var toolPayload map[string]any
			require.NoError(t, json.Unmarshal([]byte(toolResult), &toolPayload), toolResult)
			assert.Equal(t, "pending_confirmation", toolPayload["status"])
			assert.Equal(t, false, toolPayload["executed"])

			tc.checkUnchanged(t, env)
			tc.checkProposal(t, p)
		})
	}
}

func TestActionProposalValidationRejectsBeforeCreatingProposal(t *testing.T) {
	t.Run("delete system default strategy rejected with no proposal", func(t *testing.T) {
		env := newProposalTestEnv(t)
		proposals, toolResult, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 201, "zh",
			"manage_strategy", `{"action":"delete","strategy_id":"strat-default"}`)
		assert.Empty(t, proposals)
		assert.Contains(t, toolResult, "cannot delete system default strategy")
		_, hasPending := env.agent.ensureProposals().LatestPendingForUser("user-a", 201)
		assert.False(t, hasPending)
	})

	t.Run("delete strategy referenced by trader rejected with no proposal", func(t *testing.T) {
		env := newProposalTestEnv(t)
		proposals, toolResult, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 202, "zh",
			"manage_strategy", `{"action":"delete","strategy_id":"strat-a1"}`)
		assert.Empty(t, proposals)
		assert.Contains(t, toolResult, "cannot delete strategy in use")
		_, hasPending := env.agent.ensureProposals().LatestPendingForUser("user-a", 202)
		assert.False(t, hasPending)
	})

	t.Run("update system default strategy rejected with no proposal", func(t *testing.T) {
		env := newProposalTestEnv(t)
		proposals, toolResult, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 203, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-default","name":"hacked"}`)
		assert.Empty(t, proposals)
		assert.Contains(t, toolResult, "cannot modify system default strategy")
	})

	t.Run("delete running trader rejected with no proposal", func(t *testing.T) {
		env := newProposalTestEnv(t)
		proposals, toolResult, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 204, "zh",
			"manage_trader", `{"action":"delete","trader_id":"trader-a-running"}`)
		assert.Empty(t, proposals)
		assert.Contains(t, toolResult, "trader is running; stop it before deleting")
	})

	t.Run("update strategy with unknown field or unclamped out-of-range leverage rejected with no proposal", func(t *testing.T) {
		env := newProposalTestEnv(t)
		proposals, toolResult, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 205, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"min_position_size":20}}}`)
		assert.Empty(t, proposals)
		assert.Contains(t, toolResult, "unsupported strategy config field")

		proposals, toolResult, _ = runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 205, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":100}}}`)
		assert.Empty(t, proposals)
		assert.Contains(t, toolResult, `"error"`)

		// With allow_clamped_update=true, proposal is created with clamped value and warning.
		proposals, _, _ = runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 205, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","allow_clamped_update":true,"config":{"risk_control":{"btc_eth_max_leverage":100}}}`)
		require.Len(t, proposals, 1)
		assert.NotEmpty(t, proposals[0].Warnings)
		var foundLev bool
		for _, d := range proposals[0].Diff {
			if d.Field == "ai_config.risk_control.btc_eth_max_leverage" || d.Field == "risk_control.btc_eth_max_leverage" {
				foundLev = true
				assert.Equal(t, "BTC/ETH 最大杠杆", d.Label)
				assert.Equal(t, "5", d.Before)
				assert.Equal(t, "20", d.After)
			}
		}
		assert.True(t, foundLev, "expected clamped leverage diff 5 -> 20, got %+v", proposals[0].Diff)
	})

	t.Run("start trader blocked by token gate rejected with no proposal", func(t *testing.T) {
		env := newProposalTestEnv(t)
		require.NoError(t, env.store.AIModel().Create("user-a", "model-tiny", "Tiny 14k", "deepseek", true, "sk-tiny", ""))
		require.NoError(t, env.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-tiny").
			UpdateColumns(map[string]any{"context_window": 14_000, "max_output_tokens": 12_000}).Error)
		bigCfg := store.GetDefaultStrategyConfig("zh")
		bigCfg.CoinSource.StaticCoins = []string{"BTCUSDT", "ETHUSDT"}
		bigCfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m", "1h"}
		bigCfg.Indicators.Klines.PrimaryCount = 2000
		rawBig, err := json.Marshal(bigCfg)
		require.NoError(t, err)
		require.NoError(t, env.store.Strategy().Create(&store.Strategy{
			ID: "strat-big", UserID: "user-a", Name: "Huge Strategy", Config: string(rawBig),
		}))
		require.NoError(t, env.store.Trader().Create(&store.Trader{
			ID: "trader-overlimit", UserID: "user-a", Name: "Overlimit Trader",
			AIModelID: "model-tiny", ExchangeID: "ex-user-a", StrategyID: "strat-big",
			InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false,
		}))

		proposals, toolResult, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 206, "zh",
			"manage_trader", `{"action":"start","trader_id":"trader-overlimit"}`)
		assert.Empty(t, proposals)
		assert.Contains(t, toolResult, "trader.start.token_over_limit")
	})

	t.Run("cross-user strategy and trader writes rejected with no proposal", func(t *testing.T) {
		env := newProposalTestEnv(t)
		proposals, toolResult, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 207, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-b1","name":"pwned"}`)
		assert.Empty(t, proposals)
		assert.Contains(t, toolResult, `"error"`)

		proposals, toolResult, _ = runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 207, "zh",
			"manage_trader", `{"action":"delete","trader_id":"trader-b1"}`)
		assert.Empty(t, proposals)
		assert.Contains(t, toolResult, `"error"`)
	})
}

func TestSharedStrategyProposalImpactAndForkBranch(t *testing.T) {
	t.Run("fork_for_trader duplicates strategy and rebinds only focused trader", func(t *testing.T) {
		env := newProposalTestEnv(t)
		ctx := WithWorkspaceContext(context.Background(), &WorkspaceContext{
			ViewMode: "trader",
			TraderID: "trader-a-stopped",
		})

		proposals, _, _ := runScriptedToolTurn(t, env.agent, ctx, "user-a", 301, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
		require.Len(t, proposals, 1)
		p := proposals[0]

		require.Len(t, p.AffectedTraders, 2)
		byID := map[string]ProposalAffectedTrader{}
		for _, tr := range p.AffectedTraders {
			byID[tr.TraderID] = tr
		}
		assert.True(t, byID["trader-a-running"].IsRunning)
		assert.False(t, byID["trader-a-stopped"].IsRunning)

		optByKey := map[string]ProposalOption{}
		for _, opt := range p.Options {
			optByKey[opt.Key] = opt
		}
		require.Contains(t, optByKey, ProposalOptionApplyShared)
		require.Contains(t, optByKey, ProposalOptionForkForTrader)
		require.Contains(t, optByKey, ProposalOptionCancel)
		assert.Equal(t, "trader-a-stopped", optByKey[ProposalOptionForkForTrader].TargetTraderID)

		// Empty option must not silently mutate a shared strategy.
		_, err := env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, "", "", "zh")
		require.ErrorIs(t, err, ErrProposalInvalidOption)

		// Confirm fork_for_trader (uses default focused target trader-a-stopped).
		res, err := env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionForkForTrader, "", "zh")
		require.NoError(t, err)
		assert.Equal(t, ProposalStatusConfirmed, res.Status)
		assert.Equal(t, ProposalOptionForkForTrader, res.Option)
		assert.Contains(t, res.RefreshScopes, "workspace_summary")
		assert.Contains(t, res.RefreshScopes, "traders")
		assert.Contains(t, res.RefreshScopes, "strategies")
		assert.Contains(t, res.RefreshScopes, "trader:trader-a-stopped")
		assert.Contains(t, res.RefreshScopes, "status")
		assert.Contains(t, res.RefreshScopes, "decisions")

		// Original shared strategy must remain untouched.
		origStrat, err := env.store.Strategy().Get("user-a", "strat-a1")
		require.NoError(t, err)
		origCfg, err := origStrat.ParseConfig()
		require.NoError(t, err)
		assert.Equal(t, 5, origCfg.RiskControl.BTCETHMaxLeverage)

		// Running sibling trader must stay on the original shared strategy.
		sibling, err := env.store.Trader().GetByID("trader-a-running")
		require.NoError(t, err)
		assert.Equal(t, "strat-a1", sibling.StrategyID)

		// Focused trader must now be bound to a brand-new strategy carrying leverage=12.
		rebound, err := env.store.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err)
		assert.NotEqual(t, "strat-a1", rebound.StrategyID)
		forkedStrat, err := env.store.Strategy().Get("user-a", rebound.StrategyID)
		require.NoError(t, err)
		forkedCfg, err := forkedStrat.ParseConfig()
		require.NoError(t, err)
		assert.Equal(t, 12, forkedCfg.RiskControl.BTCETHMaxLeverage)
	})

	t.Run("fork_for_trader without workspace focus requires valid owned bound target_trader_id", func(t *testing.T) {
		env := newProposalTestEnv(t)
		proposals, _, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 302, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"position_percent":15}}}`)
		require.Len(t, proposals, 1)
		p := proposals[0]

		// Omitted target_trader_id fails validation without resolving the proposal.
		_, err := env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionForkForTrader, "", "zh")
		require.ErrorIs(t, err, ErrProposalValidation)

		// Cross-user target_trader_id fails without mutating anything.
		_, err = env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionForkForTrader, "trader-b1", "zh")
		require.Error(t, err)

		// Explicit valid target_trader_id succeeds on the still-pending proposal.
		res, err := env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionForkForTrader, "trader-a-stopped", "zh")
		require.NoError(t, err)
		assert.Equal(t, ProposalStatusConfirmed, res.Status)
		rebound, err := env.store.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err)
		assert.NotEqual(t, "strat-a1", rebound.StrategyID)
	})

	t.Run("apply_shared updates shared strategy for all bound traders", func(t *testing.T) {
		env := newProposalTestEnv(t)
		proposals, _, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 303, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":15}}}`)
		require.Len(t, proposals, 1)

		res, err := env.agent.ConfirmProposal(context.Background(), "user-a", proposals[0].ProposalID, ProposalOptionApplyShared, "", "zh")
		require.NoError(t, err)
		assert.Equal(t, ProposalStatusConfirmed, res.Status)
		assert.Equal(t, ProposalOptionApplyShared, res.Option)
		assert.Contains(t, res.RefreshScopes, "strategies")
		assert.Contains(t, res.RefreshScopes, "workspace_summary")
		assert.Contains(t, res.RefreshScopes, "traders")
		assert.Contains(t, res.RefreshScopes, "trader:trader-a-running")
		assert.Contains(t, res.RefreshScopes, "trader:trader-a-stopped")

		updated, err := env.store.Strategy().Get("user-a", "strat-a1")
		require.NoError(t, err)
		cfg, err := updated.ParseConfig()
		require.NoError(t, err)
		assert.Equal(t, 15, cfg.RiskControl.BTCETHMaxLeverage)
	})
}

func TestActionProposalLifecycleSecurityConcurrencyAndTextFallback(t *testing.T) {
	t.Run("confirm executes all actions and surfaces stop warning", func(t *testing.T) {
		env := newProposalTestEnv(t)

		// 1. trader.update
		props, _, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 401, "zh",
			"manage_trader", `{"action":"update","trader_id":"trader-a-stopped","scan_interval_minutes":15,"is_cross_margin":false}`)
		require.Len(t, props, 1)
		res, err := env.agent.ConfirmProposal(context.Background(), "user-a", props[0].ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.Equal(t, ProposalStatusConfirmed, res.Status)
		assert.Contains(t, res.RefreshScopes, "trader:trader-a-stopped")
		tr, err := env.store.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err)
		assert.Equal(t, 15, tr.ScanIntervalMinutes)
		assert.False(t, tr.IsCrossMargin)

		// 2. trader.stop -> includes InFlightOrderStopWarning
		props, _, _ = runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 401, "en",
			"manage_trader", `{"action":"stop","trader_id":"trader-a-running"}`)
		require.Len(t, props, 1)
		res, err = env.agent.ConfirmProposal(context.Background(), "user-a", props[0].ProposalID, ProposalOptionConfirm, "", "en")
		require.NoError(t, err)
		assert.Contains(t, res.Warnings, kernel.InFlightOrderStopWarning("en"))
		trRun, err := env.store.Trader().GetByID("trader-a-running")
		require.NoError(t, err)
		assert.False(t, trRun.IsRunning)

		// 3. trader.start
		props, _, _ = runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 401, "zh",
			"manage_trader", `{"action":"start","trader_id":"trader-a-stopped"}`)
		require.Len(t, props, 1)
		res, err = env.agent.ConfirmProposal(context.Background(), "user-a", props[0].ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.Equal(t, ProposalStatusConfirmed, res.Status)
		waitAgentTraderRunning(t, env.agent, "trader-a-stopped")

		// 4. trader.delete (on now-stopped trader-a-running)
		props, _, _ = runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 401, "zh",
			"manage_trader", `{"action":"delete","trader_id":"trader-a-running"}`)
		require.Len(t, props, 1)
		res, err = env.agent.ConfirmProposal(context.Background(), "user-a", props[0].ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.Contains(t, res.RefreshScopes, "traders")
		_, err = env.store.Trader().GetByID("trader-a-running")
		require.Error(t, err)

		// 5. strategy.delete
		props, _, _ = runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 401, "zh",
			"manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
		require.Len(t, props, 1)
		res, err = env.agent.ConfirmProposal(context.Background(), "user-a", props[0].ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.Contains(t, res.RefreshScopes, "strategies")
		_, err = env.store.Strategy().Get("user-a", "strat-a-unused")
		require.Error(t, err)
	})

	t.Run("cancel blocks subsequent confirm", func(t *testing.T) {
		env := newProposalTestEnv(t)
		props, _, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 402, "zh",
			"manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
		require.Len(t, props, 1)

		cancelRes, err := env.agent.CancelProposal(context.Background(), "user-a", props[0].ProposalID, "zh")
		require.NoError(t, err)
		assert.Equal(t, ProposalStatusCancelled, cancelRes.Status)

		_, err = env.agent.ConfirmProposal(context.Background(), "user-a", props[0].ProposalID, ProposalOptionConfirm, "", "zh")
		require.ErrorIs(t, err, ErrProposalAlreadyResolved)

		// Strategy still intact.
		_, err = env.store.Strategy().Get("user-a", "strat-a-unused")
		require.NoError(t, err)
	})

	t.Run("TTL expiration rejects confirm and cancel", func(t *testing.T) {
		env := newProposalTestEnv(t)
		now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
		env.agent.ensureProposals().nowFunc = func() time.Time { return now }

		props, _, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 403, "zh",
			"manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
		require.Len(t, props, 1)

		now = now.Add(5*time.Minute + time.Second)
		_, err := env.agent.ConfirmProposal(context.Background(), "user-a", props[0].ProposalID, ProposalOptionConfirm, "", "zh")
		require.ErrorIs(t, err, ErrProposalExpired)

		_, err = env.agent.CancelProposal(context.Background(), "user-a", props[0].ProposalID, "zh")
		require.ErrorIs(t, err, ErrProposalExpired)

		stored, ok := env.agent.ensureProposals().Get(props[0].ProposalID)
		require.True(t, ok)
		assert.Equal(t, ProposalStatusExpired, stored.Status)
	})

	t.Run("duplicate and concurrent confirm execute strictly once", func(t *testing.T) {
		env := newProposalTestEnv(t)
		props, _, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 404, "zh",
			"manage_trader", `{"action":"update","trader_id":"trader-a-stopped","scan_interval_minutes":10}`)
		require.Len(t, props, 1)

		const workers = 8
		errs := make(chan error, workers)
		for i := 0; i < workers; i++ {
			go func() {
				_, err := env.agent.ConfirmProposal(context.Background(), "user-a", props[0].ProposalID, ProposalOptionConfirm, "", "zh")
				errs <- err
			}()
		}
		var okCount, alreadyCount int
		for i := 0; i < workers; i++ {
			err := <-errs
			switch {
			case err == nil:
				okCount++
			case err == ErrProposalAlreadyResolved:
				alreadyCount++
			default:
				t.Fatalf("unexpected error from concurrent confirm: %v", err)
			}
		}
		assert.Equal(t, 1, okCount)
		assert.Equal(t, workers-1, alreadyCount)

		// Sequential replay also fails with ErrProposalAlreadyResolved.
		_, err := env.agent.ConfirmProposal(context.Background(), "user-a", props[0].ProposalID, ProposalOptionConfirm, "", "zh")
		require.ErrorIs(t, err, ErrProposalAlreadyResolved)
	})

	t.Run("cross-user confirm and cancel rejected with zero side effects", func(t *testing.T) {
		env := newProposalTestEnv(t)
		props, _, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 405, "zh",
			"manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
		require.Len(t, props, 1)

		_, err := env.agent.ConfirmProposal(context.Background(), "user-b", props[0].ProposalID, ProposalOptionConfirm, "", "zh")
		require.ErrorIs(t, err, ErrProposalForbidden)

		_, err = env.agent.CancelProposal(context.Background(), "user-b", props[0].ProposalID, "zh")
		require.ErrorIs(t, err, ErrProposalForbidden)

		// Proposal remains pending and strategy remains intact for user-a.
		stored, ok := env.agent.ensureProposals().Get(props[0].ProposalID)
		require.True(t, ok)
		assert.Equal(t, ProposalStatusPending, stored.Status)
		_, err = env.store.Strategy().Get("user-a", "strat-a-unused")
		require.NoError(t, err)
	})

	t.Run("text fallback confirms cancels and preserves trade confirmation and /clear", func(t *testing.T) {
		env := newProposalTestEnv(t)

		// Bare "确认" executes latest pending single-option proposal.
		props, _, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 406, "zh",
			"manage_trader", `{"action":"update","trader_id":"trader-a-stopped","scan_interval_minutes":20}`)
		require.Len(t, props, 1)

		reply, err := env.agent.HandleMessageForStoreUser(context.Background(), "user-a", 406, "确认")
		require.NoError(t, err)
		assert.NotEmpty(t, reply)
		tr, err := env.store.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err)
		assert.Equal(t, 20, tr.ScanIntervalMinutes)

		// Explicit "确认 <proposal_id>" works and is NOT swallowed by handleTradeConfirmation.
		props, _, _ = runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 406, "zh",
			"manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
		require.Len(t, props, 1)
		reply, err = env.agent.HandleMessageForStoreUser(context.Background(), "user-a", 406, "确认 "+props[0].ProposalID)
		require.NoError(t, err)
		assert.NotContains(t, reply, "交易已过期或不存在")
		_, err = env.store.Strategy().Get("user-a", "strat-a-unused")
		require.Error(t, err)

		// "确认 trade_xxx" still goes through handleTradeConfirmation.
		tradeReply, err := env.agent.HandleMessageForStoreUser(context.Background(), "user-a", 406, "确认 trade_missing_999")
		require.NoError(t, err)
		assert.Contains(t, tradeReply, "交易已过期或不存在")

		// Shared strategy text fallback: "确认独立" forks for focused trader; "取消" cancels.
		focusCtx := WithWorkspaceContext(context.Background(), &WorkspaceContext{
			ViewMode: "trader",
			TraderID: "trader-a-stopped",
		})
		props, _, _ = runScriptedToolTurn(t, env.agent, focusCtx, "user-a", 407, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"position_percent":14}}}`)
		require.Len(t, props, 1)

		// Bare "确认" on shared strategy asks user to choose shared vs fork instead of mutating.
		ambigReply, err := env.agent.HandleMessageForStoreUser(focusCtx, "user-a", 407, "确认")
		require.NoError(t, err)
		assert.Contains(t, ambigReply, "确认共用")
		assert.Contains(t, ambigReply, "确认独立")

		// Streamed "取消" cancels the pending proposal cleanly.
		var streamed string
		cancelReply, err := env.agent.HandleMessageStreamForStoreUser(focusCtx, "user-a", 407, "取消", func(event, data string) {
			if event == StreamEventDelta {
				streamed += data
			}
		})
		require.NoError(t, err)
		assert.NotEmpty(t, cancelReply)
		assert.NotEmpty(t, streamed)
		stored, ok := env.agent.ensureProposals().Get(props[0].ProposalID)
		require.True(t, ok)
		assert.Equal(t, ProposalStatusCancelled, stored.Status)

		// "确认共用" updates the shared strategy directly via text fallback.
		props, _, _ = runScriptedToolTurn(t, env.agent, focusCtx, "user-a", 407, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"position_percent":14}}}`)
		require.Len(t, props, 1)
		sharedReply, err := env.agent.HandleMessageForStoreUser(focusCtx, "user-a", 407, "确认共用")
		require.NoError(t, err)
		assert.NotEmpty(t, sharedReply)
		stShared, err := env.store.Strategy().Get("user-a", "strat-a1")
		require.NoError(t, err)
		cfgShared, err := stShared.ParseConfig()
		require.NoError(t, err)
		assert.Equal(t, 14.0, cfgShared.RiskControl.PositionPercent)

		// "确认独立" forks an independent strategy for the focused trader via text fallback.
		props, _, _ = runScriptedToolTurn(t, env.agent, focusCtx, "user-a", 407, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"position_percent":18}}}`)
		require.Len(t, props, 1)
		forkReply, err := env.agent.HandleMessageForStoreUser(focusCtx, "user-a", 407, "确认独立")
		require.NoError(t, err)
		assert.NotEmpty(t, forkReply)
		reboundText, err := env.store.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err)
		assert.NotEqual(t, "strat-a1", reboundText.StrategyID)
		stStillOrig, err := env.store.Strategy().Get("user-a", "strat-a1")
		require.NoError(t, err)
		cfgStillOrig, err := stStillOrig.ParseConfig()
		require.NoError(t, err)
		assert.Equal(t, 14.0, cfgStillOrig.RiskControl.PositionPercent)

		// /clear cancels pending proposals for that user.
		props, _, _ = runScriptedToolTurn(t, env.agent, focusCtx, "user-a", 408, "zh",
			"manage_trader", `{"action":"update","trader_id":"trader-a-stopped","scan_interval_minutes":30}`)
		require.Len(t, props, 1)
		_, err = env.agent.HandleMessageForStoreUser(context.Background(), "user-a", 408, "/clear")
		require.NoError(t, err)
		stored, ok = env.agent.ensureProposals().Get(props[0].ProposalID)
		require.True(t, ok)
		assert.Equal(t, ProposalStatusCancelled, stored.Status)
	})
}

type queuedFallbackAIClient struct {
	fullErr        error
	plainResponses []string
	plainCalls     int
}

func (c *queuedFallbackAIClient) SetAPIKey(string, string, string) {}
func (c *queuedFallbackAIClient) SetTimeout(time.Duration)         {}
func (c *queuedFallbackAIClient) CallWithMessages(string, string) (string, error) {
	return c.nextPlain(), nil
}
func (c *queuedFallbackAIClient) CallWithRequest(*mcp.Request) (string, error) {
	return c.nextPlain(), nil
}
func (c *queuedFallbackAIClient) CallWithRequestStream(_ *mcp.Request, onChunk func(string)) (string, error) {
	resp := c.nextPlain()
	if onChunk != nil {
		onChunk(resp)
	}
	return resp, nil
}
func (c *queuedFallbackAIClient) CallWithRequestFull(*mcp.Request) (*mcp.LLMResponse, error) {
	return nil, c.fullErr
}
func (c *queuedFallbackAIClient) nextPlain() string {
	idx := c.plainCalls
	c.plainCalls++
	if idx < len(c.plainResponses) {
		return c.plainResponses[idx]
	}
	return ""
}

func TestActionProposalTextConfirmSharedAndForkNotInterceptedByTradeConfirm(t *testing.T) {
	t.Run("English confirm shared and confirm fork reach proposal handler while trade confirm still works", func(t *testing.T) {
		env := newProposalTestEnv(t)
		focusCtx := WithWorkspaceContext(context.Background(), &WorkspaceContext{
			ViewMode: "trader",
			TraderID: "trader-a-stopped",
		})

		// English "confirm shared" via HandleMessageForStoreUser
		props, _, _ := runScriptedToolTurn(t, env.agent, focusCtx, "user-a", 501, "en",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":11}}}`)
		require.Len(t, props, 1)

		reply, err := env.agent.HandleMessageForStoreUser(focusCtx, "user-a", 501, "[lang:en] confirm shared")
		require.NoError(t, err)
		assert.NotContains(t, reply, "Trade expired or not found")
		assert.Contains(t, reply, "Strategy updated.")
		stShared, err := env.store.Strategy().Get("user-a", "strat-a1")
		require.NoError(t, err)
		cfgShared, err := stShared.ParseConfig()
		require.NoError(t, err)
		assert.Equal(t, 11, cfgShared.RiskControl.BTCETHMaxLeverage)

		// English "confirm fork" via HandleMessageStreamForStoreUser
		props, _, _ = runScriptedToolTurn(t, env.agent, focusCtx, "user-a", 501, "en",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":13}}}`)
		require.Len(t, props, 1)

		reply, err = env.agent.HandleMessageStreamForStoreUser(focusCtx, "user-a", 501, "[lang:en] confirm fork", nil)
		require.NoError(t, err)
		assert.NotContains(t, reply, "Trade expired or not found")
		assert.Contains(t, reply, "Forked independent strategy")
		rebound, err := env.store.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err)
		assert.NotEqual(t, "strat-a1", rebound.StrategyID)
		stOrig, err := env.store.Strategy().Get("user-a", "strat-a1")
		require.NoError(t, err)
		cfgOrig, err := stOrig.ParseConfig()
		require.NoError(t, err)
		assert.Equal(t, 11, cfgOrig.RiskControl.BTCETHMaxLeverage)

		// Trade confirmation with trade_ ID still routes to handleTradeConfirmation.
		tradeReply, err := env.agent.HandleMessageForStoreUser(context.Background(), "user-a", 501, "[lang:en] confirm trade_missing_123")
		require.NoError(t, err)
		assert.Contains(t, tradeReply, "Trade expired or not found")
	})

	t.Run("Chinese 确认 共用 and 确认 独立 with space reach proposal handler", func(t *testing.T) {
		env := newProposalTestEnv(t)
		focusCtx := WithWorkspaceContext(context.Background(), &WorkspaceContext{
			ViewMode: "trader",
			TraderID: "trader-a-stopped",
		})

		props, _, _ := runScriptedToolTurn(t, env.agent, focusCtx, "user-a", 502, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":9}}}`)
		require.Len(t, props, 1)

		reply, err := env.agent.HandleMessageForStoreUser(focusCtx, "user-a", 502, "确认 共用")
		require.NoError(t, err)
		assert.NotContains(t, reply, "交易已过期或不存在")
		stShared, err := env.store.Strategy().Get("user-a", "strat-a1")
		require.NoError(t, err)
		cfgShared, err := stShared.ParseConfig()
		require.NoError(t, err)
		assert.Equal(t, 9, cfgShared.RiskControl.BTCETHMaxLeverage)

		props, _, _ = runScriptedToolTurn(t, env.agent, focusCtx, "user-a", 502, "zh",
			"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":14}}}`)
		require.Len(t, props, 1)

		reply, err = env.agent.HandleMessageStreamForStoreUser(focusCtx, "user-a", 502, "确认 独立", nil)
		require.NoError(t, err)
		assert.NotContains(t, reply, "交易已过期或不存在")
		rebound, err := env.store.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err)
		assert.NotEqual(t, "strat-a1", rebound.StrategyID)
	})
}

func TestActionProposalTextStreamEmitsActionProposalResolved(t *testing.T) {
	env := newProposalTestEnv(t)
	focusCtx := WithWorkspaceContext(context.Background(), &WorkspaceContext{
		ViewMode: "trader",
		TraderID: "trader-a-stopped",
	})

	// 1. Single-option "确认" emits action_proposal_resolved with confirmed result + refresh_scopes.
	props, _, _ := runScriptedToolTurn(t, env.agent, focusCtx, "user-a", 503, "zh",
		"manage_trader", `{"action":"update","trader_id":"trader-a-stopped","scan_interval_minutes":12}`)
	require.Len(t, props, 1)

	var resolved []ProposalExecutionResult
	_, err := env.agent.HandleMessageStreamForStoreUser(focusCtx, "user-a", 503, "确认", func(event, data string) {
		if event == StreamEventActionProposalResolved {
			var r ProposalExecutionResult
			require.NoError(t, json.Unmarshal([]byte(data), &r), "invalid resolved JSON: %s", data)
			resolved = append(resolved, r)
		}
	})
	require.NoError(t, err)
	require.Len(t, resolved, 1)
	assert.Equal(t, props[0].ProposalID, resolved[0].ProposalID)
	assert.Equal(t, ProposalStatusConfirmed, resolved[0].Status)
	assert.Equal(t, ProposalActionTraderUpdate, resolved[0].ActionKind)
	assert.Equal(t, ProposalOptionConfirm, resolved[0].Option)
	assert.Contains(t, resolved[0].RefreshScopes, "trader:trader-a-stopped")

	// 2. Ambiguous "确认" on shared strategy does NOT emit action_proposal_resolved.
	props, _, _ = runScriptedToolTurn(t, env.agent, focusCtx, "user-a", 503, "en",
		"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"position_percent":16}}}`)
	require.Len(t, props, 1)

	resolved = nil
	_, err = env.agent.HandleMessageStreamForStoreUser(focusCtx, "user-a", 503, "[lang:en] confirm", func(event, data string) {
		if event == StreamEventActionProposalResolved {
			var r ProposalExecutionResult
			require.NoError(t, json.Unmarshal([]byte(data), &r))
			resolved = append(resolved, r)
		}
	})
	require.NoError(t, err)
	assert.Empty(t, resolved)

	// 3. "confirm fork" emits action_proposal_resolved with option=fork_for_trader and refresh_scopes.
	_, err = env.agent.HandleMessageStreamForStoreUser(focusCtx, "user-a", 503, "[lang:en] confirm fork", func(event, data string) {
		if event == StreamEventActionProposalResolved {
			var r ProposalExecutionResult
			require.NoError(t, json.Unmarshal([]byte(data), &r))
			resolved = append(resolved, r)
		}
	})
	require.NoError(t, err)
	require.Len(t, resolved, 1)
	assert.Equal(t, props[0].ProposalID, resolved[0].ProposalID)
	assert.Equal(t, ProposalStatusConfirmed, resolved[0].Status)
	assert.Equal(t, ProposalOptionForkForTrader, resolved[0].Option)
	assert.Contains(t, resolved[0].RefreshScopes, "strategies")
	assert.Contains(t, resolved[0].RefreshScopes, "trader:trader-a-stopped")

	// 4. "取消" emits action_proposal_resolved with status=cancelled.
	props, _, _ = runScriptedToolTurn(t, env.agent, focusCtx, "user-a", 503, "zh",
		"manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
	require.Len(t, props, 1)

	resolved = nil
	_, err = env.agent.HandleMessageStreamForStoreUser(focusCtx, "user-a", 503, "取消", func(event, data string) {
		if event == StreamEventActionProposalResolved {
			var r ProposalExecutionResult
			require.NoError(t, json.Unmarshal([]byte(data), &r))
			resolved = append(resolved, r)
		}
	})
	require.NoError(t, err)
	require.Len(t, resolved, 1)
	assert.Equal(t, props[0].ProposalID, resolved[0].ProposalID)
	assert.Equal(t, ProposalStatusCancelled, resolved[0].Status)
	assert.Equal(t, ProposalOptionCancel, resolved[0].Option)
}

func TestProposalRiskClampRefusalProducesValidJSONInEnglishAndChinese(t *testing.T) {
	env := newProposalTestEnv(t)

	enCfg := store.GetDefaultStrategyConfig("en")
	enCfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	enCfg.Indicators.Klines.PrimaryCount = 20
	enRaw, err := json.Marshal(enCfg)
	require.NoError(t, err)
	require.NoError(t, env.store.Strategy().Create(&store.Strategy{
		ID: "strat-a-en", UserID: "user-a", Name: "English Strategy", Config: string(enRaw),
	}))

	// Chinese risk-clamp refusal -> valid JSON containing "确认应用".
	props, toolResultZh, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 504, "zh",
		"manage_strategy", `{"action":"update","strategy_id":"strat-a1","config":{"risk_control":{"btc_eth_max_leverage":100}}}`)
	assert.Empty(t, props)
	require.True(t, json.Valid([]byte(toolResultZh)), "zh refusal must be valid JSON, got: %s", toolResultZh)
	var zhParsed map[string]string
	require.NoError(t, json.Unmarshal([]byte(toolResultZh), &zhParsed))
	assert.Contains(t, zhParsed["error"], "确认应用")

	// English risk-clamp refusal -> valid JSON containing "confirm apply" and no hardcoded Chinese.
	props, toolResultEn, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 504, "en",
		"manage_strategy", `{"action":"update","strategy_id":"strat-a-en","config":{"risk_control":{"btc_eth_max_leverage":100}}}`)
	assert.Empty(t, props)
	require.True(t, json.Valid([]byte(toolResultEn)), "en refusal must be valid JSON, got: %s", toolResultEn)
	var enParsed map[string]string
	require.NoError(t, json.Unmarshal([]byte(toolResultEn), &enParsed))
	assert.Contains(t, enParsed["error"], "confirm apply")
	assert.NotContains(t, enParsed["error"], "确认应用")

	// Direct toolManageStrategy update also returns valid JSON in both languages.
	directEn := env.agent.toolManageStrategy("user-a", `{"action":"update","strategy_id":"strat-a-en","config":{"risk_control":{"btc_eth_max_leverage":100}}}`)
	require.True(t, json.Valid([]byte(directEn)), "direct en refusal must be valid JSON, got: %s", directEn)
	assert.Contains(t, directEn, "confirm apply")
	assert.NotContains(t, directEn, "确认应用")
}

func TestClearDoesNotCancelOtherUsersPendingProposals(t *testing.T) {
	env := newProposalTestEnv(t)

	props, _, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 777, "zh",
		"manage_strategy", `{"action":"delete","strategy_id":"strat-a-unused"}`)
	require.Len(t, props, 1)

	// Attacker user-b sends /clear reusing victim's sessionUserID=777.
	_, err := env.agent.HandleMessageForStoreUser(context.Background(), "user-b", 777, "/clear")
	require.NoError(t, err)
	_, err = env.agent.HandleMessageStreamForStoreUser(context.Background(), "user-b", 777, "/clear", nil)
	require.NoError(t, err)

	stored, ok := env.agent.ensureProposals().Get(props[0].ProposalID)
	require.True(t, ok)
	assert.Equal(t, ProposalStatusPending, stored.Status, "other user's /clear must not cancel victim's pending proposal")

	// Victim user-a sending /clear cancels their own pending proposal.
	_, err = env.agent.HandleMessageForStoreUser(context.Background(), "user-a", 777, "/clear")
	require.NoError(t, err)
	stored, ok = env.agent.ensureProposals().Get(props[0].ProposalID)
	require.True(t, ok)
	assert.Equal(t, ProposalStatusCancelled, stored.Status)
}

func TestAgenticLoopRoundZeroFallbackDoesNotBypassProposalGate(t *testing.T) {
	t.Run("fallback to trader_management stop creates proposal instead of stopping trader", func(t *testing.T) {
		env := newProposalTestEnv(t)
		env.agent.SetAIClient(&queuedFallbackAIClient{
			fullErr: errors.New("transient round-0 503"),
			plainResponses: []string{
				`{"topic_intent":"start_new","business_action":"new_skill","target_skill":"trader_management:stop","context_mode":"fresh_context","extracted_data":{"target_name":"Alpha Running"},"confidence":0.95}`,
				`{"route":"execute_skill","extracted_data":{}}`,
			},
		})

		var proposals []ActionProposal
		reply, err := env.agent.HandleMessageStreamForStoreUser(context.Background(), "user-a", 601, "停止 Alpha Running", func(event, data string) {
			if event == StreamEventActionProposal {
				var p ActionProposal
				require.NoError(t, json.Unmarshal([]byte(data), &p))
				proposals = append(proposals, p)
			}
		})
		require.NoError(t, err)
		assert.NotEmpty(t, reply)
		require.Len(t, proposals, 1, "fallback write must emit an action_proposal")
		assert.Equal(t, ProposalActionTraderStop, proposals[0].ActionKind)

		// Trader must still be running until explicitly confirmed.
		tr, err := env.store.Trader().GetByID("trader-a-running")
		require.NoError(t, err)
		assert.True(t, tr.IsRunning, "trader must NOT be stopped during fallback before confirmation")

		// Confirming the emitted proposal executes the stop.
		res, err := env.agent.ConfirmProposal(context.Background(), "user-a", proposals[0].ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.Equal(t, ProposalStatusConfirmed, res.Status)
		tr, err = env.store.Trader().GetByID("trader-a-running")
		require.NoError(t, err)
		assert.False(t, tr.IsRunning)
	})

	t.Run("fallback to trader_management update creates proposal instead of mutating DB", func(t *testing.T) {
		env := newProposalTestEnv(t)
		env.agent.SetAIClient(&queuedFallbackAIClient{
			fullErr: errors.New("transient round-0 503"),
			plainResponses: []string{
				`{"topic_intent":"start_new","business_action":"new_skill","target_skill":"trader_management:update","context_mode":"fresh_context","extracted_data":{"target_name":"Alpha Stopped","scan_interval_minutes":15},"confidence":0.95}`,
				`{"route":"execute_skill","extracted_data":{"scan_interval_minutes":15}}`,
			},
		})

		var proposals []ActionProposal
		_, err := env.agent.HandleMessageStreamForStoreUser(context.Background(), "user-a", 602, "把 Alpha Stopped 扫描间隔改成 15 分钟", func(event, data string) {
			if event == StreamEventActionProposal {
				var p ActionProposal
				require.NoError(t, json.Unmarshal([]byte(data), &p))
				proposals = append(proposals, p)
			}
		})
		require.NoError(t, err)
		require.Len(t, proposals, 1)
		assert.Equal(t, ProposalActionTraderUpdate, proposals[0].ActionKind)

		tr, err := env.store.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err)
		assert.Equal(t, 5, tr.ScanIntervalMinutes, "scan interval must remain unchanged before confirmation")
	})

	t.Run("fallback to strategy_management update_config creates proposal instead of mutating DB", func(t *testing.T) {
		env := newProposalTestEnv(t)
		env.agent.SetAIClient(&queuedFallbackAIClient{
			fullErr: errors.New("transient round-0 503"),
			plainResponses: []string{
				`{"topic_intent":"start_new","business_action":"new_skill","target_skill":"strategy_management:update_config","context_mode":"fresh_context","extracted_data":{"target_name":"Alpha Trend","config_patch":{"risk_control":{"btc_eth_max_leverage":12}}},"confidence":0.95}`,
				`{"route":"execute_skill","extracted_data":{"config_patch":{"risk_control":{"btc_eth_max_leverage":12}}}}`,
			},
		})

		var proposals []ActionProposal
		_, err := env.agent.HandleMessageStreamForStoreUser(context.Background(), "user-a", 603, "把策略 Alpha Trend 的 BTC 杠杆改成 12", func(event, data string) {
			if event == StreamEventActionProposal {
				var p ActionProposal
				require.NoError(t, json.Unmarshal([]byte(data), &p))
				proposals = append(proposals, p)
			}
		})
		require.NoError(t, err)
		require.Len(t, proposals, 1)
		assert.Equal(t, ProposalActionStrategyUpdate, proposals[0].ActionKind)

		strat, err := env.store.Strategy().Get("user-a", "strat-a1")
		require.NoError(t, err)
		cfg, err := strat.ParseConfig()
		require.NoError(t, err)
		assert.Equal(t, 5, cfg.RiskControl.BTCETHMaxLeverage, "strategy config must remain unchanged before confirmation")
	})

	t.Run("fallback to strategy_management delete creates proposal instead of deleting", func(t *testing.T) {
		env := newProposalTestEnv(t)
		env.agent.SetAIClient(&queuedFallbackAIClient{
			fullErr: errors.New("transient round-0 503"),
			plainResponses: []string{
				`{"topic_intent":"start_new","business_action":"new_skill","target_skill":"strategy_management:delete","context_mode":"fresh_context","extracted_data":{"target_name":"Unused Strategy"},"confidence":0.95}`,
				`{"route":"execute_skill","extracted_data":{}}`,
			},
		})

		var proposals []ActionProposal
		_, err := env.agent.HandleMessageStreamForStoreUser(context.Background(), "user-a", 604, "删除 Unused Strategy", func(event, data string) {
			if event == StreamEventActionProposal {
				var p ActionProposal
				require.NoError(t, json.Unmarshal([]byte(data), &p))
				proposals = append(proposals, p)
			}
		})
		require.NoError(t, err)
		require.Len(t, proposals, 1)
		assert.Equal(t, ProposalActionStrategyDelete, proposals[0].ActionKind)

		_, err = env.store.Strategy().Get("user-a", "strat-a-unused")
		require.NoError(t, err, "strategy must remain intact before confirmation")
	})

	t.Run("fallback to trader_management start creates proposal instead of starting trader", func(t *testing.T) {
		env := newProposalTestEnv(t)
		env.agent.SetAIClient(&queuedFallbackAIClient{
			fullErr: errors.New("transient round-0 503"),
			plainResponses: []string{
				`{"topic_intent":"start_new","business_action":"new_skill","target_skill":"trader_management:start","context_mode":"fresh_context","extracted_data":{"target_name":"Alpha Stopped"},"confidence":0.95}`,
				`{"route":"execute_skill","extracted_data":{}}`,
			},
		})

		var proposals []ActionProposal
		_, err := env.agent.HandleMessageStreamForStoreUser(context.Background(), "user-a", 605, "启动 Alpha Stopped", func(event, data string) {
			if event == StreamEventActionProposal {
				var p ActionProposal
				require.NoError(t, json.Unmarshal([]byte(data), &p))
				proposals = append(proposals, p)
			}
		})
		require.NoError(t, err)
		require.Len(t, proposals, 1)
		assert.Equal(t, ProposalActionTraderStart, proposals[0].ActionKind)

		tr, err := env.store.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err)
		assert.False(t, tr.IsRunning, "trader must remain stopped before confirmation")
	})

	t.Run("fallback to trader_management delete creates proposal instead of deleting trader", func(t *testing.T) {
		env := newProposalTestEnv(t)
		env.agent.SetAIClient(&queuedFallbackAIClient{
			fullErr: errors.New("transient round-0 503"),
			plainResponses: []string{
				`{"topic_intent":"start_new","business_action":"new_skill","target_skill":"trader_management:delete","context_mode":"fresh_context","extracted_data":{"target_name":"Alpha Stopped"},"confidence":0.95}`,
				`{"route":"execute_skill","extracted_data":{}}`,
			},
		})

		var proposals []ActionProposal
		_, err := env.agent.HandleMessageStreamForStoreUser(context.Background(), "user-a", 606, "删除 Alpha Stopped", func(event, data string) {
			if event == StreamEventActionProposal {
				var p ActionProposal
				require.NoError(t, json.Unmarshal([]byte(data), &p))
				proposals = append(proposals, p)
			}
		})
		require.NoError(t, err)
		require.Len(t, proposals, 1)
		assert.Equal(t, ProposalActionTraderDelete, proposals[0].ActionKind)

		_, err = env.store.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err, "trader must remain intact before confirmation")
	})
}
