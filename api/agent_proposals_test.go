package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/agent"
	"nofx/mcp"
	"nofx/store"
)

type apiScriptedAIClient struct {
	fullResponses []*mcp.LLMResponse
	fullCalls     int
	fullRequests  []*mcp.Request
}

func (c *apiScriptedAIClient) SetAPIKey(string, string, string) {}
func (c *apiScriptedAIClient) SetTimeout(time.Duration)         {}
func (c *apiScriptedAIClient) CallWithMessages(string, string) (string, error) {
	return "ok", nil
}
func (c *apiScriptedAIClient) CallWithRequest(*mcp.Request) (string, error) {
	return "ok", nil
}
func (c *apiScriptedAIClient) CallWithRequestStream(_ *mcp.Request, onChunk func(string)) (string, error) {
	if onChunk != nil {
		onChunk("ok")
	}
	return "ok", nil
}
func (c *apiScriptedAIClient) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	c.fullRequests = append(c.fullRequests, req)
	idx := c.fullCalls
	c.fullCalls++
	if idx < len(c.fullResponses) {
		return c.fullResponses[idx], nil
	}
	return &mcp.LLMResponse{Content: "请确认操作卡片。"}, nil
}

func newAgentProposalAPITestEnv(t *testing.T) (*Server, *agent.Agent, string, string) {
	t.Helper()
	srv, tokenA, tokenB := newWorkspaceAPITestEnv(t)

	require.NoError(t, srv.store.GormDB().Model(&store.Exchange{}).Where("id = ?", "ex-user-a").
		UpdateColumns(map[string]any{
			"api_key":    "0123456789abcdef0123456789abcdef",
			"secret_key": "0123456789abcdef0123456789abcdef",
		}).Error)
	require.NoError(t, srv.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "model-user-a").
		UpdateColumns(map[string]any{
			"context_window":    1_000_000,
			"max_output_tokens": 65_536,
		}).Error)

	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.PrimaryCount = 20
	cfg.RiskControl.BTCETHMaxLeverage = 5
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, srv.store.Strategy().Update(&store.Strategy{
		ID: "strat-user-a", UserID: "user-a", Name: "Strategy user-a", Config: string(rawCfg),
	}))
	require.NoError(t, srv.store.Strategy().Create(&store.Strategy{
		ID: "strat-user-a-unused", UserID: "user-a", Name: "Unused A", Config: string(rawCfg),
	}))
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "trader-a1", UserID: "user-a", Name: "Trader A1",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false,
	}))

	ag := agent.New(srv.traderManager, srv.store, agent.DefaultConfig(), slog.Default())
	srv.RegisterAgentHandler(agent.NewWebHandler(ag, slog.Default()))
	return srv, ag, tokenA, tokenB
}

func triggerProposalViaTurn(t *testing.T, ag *agent.Agent, toolName, argsJSON string) agent.ActionProposal {
	t.Helper()
	return triggerProposalViaTurnAs(t, ag, "user-a", toolName, argsJSON)
}

func triggerProposalViaTurnAs(t *testing.T, ag *agent.Agent, storeUserID, toolName, argsJSON string) agent.ActionProposal {
	t.Helper()
	client := &apiScriptedAIClient{
		fullResponses: []*mcp.LLMResponse{
			{ToolCalls: []mcp.ToolCall{{
				ID:   "call_api_1",
				Type: "function",
				Function: mcp.ToolCallFunction{
					Name:      toolName,
					Arguments: argsJSON,
				},
			}}},
			{Content: "已发送确认卡片，请点击确认。"},
		},
	}
	ag.SetAIClient(client)

	var found *agent.ActionProposal
	reply, err := ag.HandleMessageStreamForStoreUser(context.Background(), storeUserID, agent.SessionUserIDFromKey(storeUserID), "帮我改策略", func(event, data string) {
		t.Logf("turn event %s: %s", event, data)
		if event == agent.StreamEventActionProposal {
			var p agent.ActionProposal
			require.NoError(t, json.Unmarshal([]byte(data), &p), "action_proposal payload must decode cleanly: %s", data)
			found = &p
		}
	})
	require.NoError(t, err)
	t.Logf("turn reply: %s", reply)
	for _, req := range client.fullRequests {
		for _, m := range req.Messages {
			if m.Role == "tool" {
				t.Logf("tool result %s: %s", m.ToolCallID, m.Content)
			}
		}
	}
	require.NotNil(t, found, "expected action_proposal event")
	return *found
}

func TestAgentProposalEndpoints_AuthIsolationLifecycleAndWireContract(t *testing.T) {
	srv, ag, tokenA, tokenB := newAgentProposalAPITestEnv(t)

	prop := triggerProposalViaTurn(t, ag, "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-a","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
	assert.NotEmpty(t, prop.ProposalID)
	assert.Equal(t, agent.ProposalActionStrategyUpdate, prop.ActionKind)
	assert.Equal(t, agent.ProposalStatusPending, prop.Status)
	assert.NotEmpty(t, prop.Diff)

	stBefore, err := srv.store.Strategy().Get("user-a", "strat-user-a")
	require.NoError(t, err)
	cfgBefore, err := stBefore.ParseConfig()
	require.NoError(t, err)
	assert.Equal(t, 5, cfgBefore.RiskControl.BTCETHMaxLeverage)

	w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", "", `{}`)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/cancel", "", `{}`)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenB, `{"option":"confirm"}`)
	// AC-06: another user's card is indistinguishable from a missing one.
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/cancel", tokenB, `{}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/prop_does_not_exist/confirm", tokenA, `{}`)
	assert.Equal(t, http.StatusNotFound, w.Code)

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenA, `{"option":"confirm","lang":"zh"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var execRes agent.ProposalExecutionResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &execRes))
	assert.Equal(t, prop.ProposalID, execRes.ProposalID)
	assert.Equal(t, agent.ProposalStatusConfirmed, execRes.Status)
	assert.Contains(t, execRes.RefreshScopes, "strategies")
	assert.Contains(t, execRes.RefreshScopes, "trader:trader-a1")

	stAfter, err := srv.store.Strategy().Get("user-a", "strat-user-a")
	require.NoError(t, err)
	cfgAfter, err := stAfter.ParseConfig()
	require.NoError(t, err)
	assert.Equal(t, 12, cfgAfter.RiskControl.BTCETHMaxLeverage)

	// AC-02/AC-03: a repeated confirm returns the original result and
	// operation id instead of a conflict.
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenA, `{"option":"confirm"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var repeatRes agent.ProposalExecutionResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &repeatRes))
	assert.True(t, repeatRes.AlreadyProcessed)
	assert.Equal(t, execRes.OperationID, repeatRes.OperationID)
	assert.Equal(t, execRes.ProcessedAt, repeatRes.ProcessedAt)

	propCancel := triggerProposalViaTurn(t, ag, "manage_strategy",
		`{"action":"delete","strategy_id":"strat-user-a-unused"}`)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+propCancel.ProposalID+"/cancel", tokenA, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var cancelRes agent.ProposalExecutionResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cancelRes))
	assert.Equal(t, agent.ProposalStatusCancelled, cancelRes.Status)

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+propCancel.ProposalID+"/confirm", tokenA, `{"option":"confirm"}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())

	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	ag.SetProposalClock(func() time.Time { return now })
	propExp := triggerProposalViaTurn(t, ag, "manage_strategy",
		`{"action":"delete","strategy_id":"strat-user-a-unused"}`)
	now = now.Add(5*time.Minute + time.Second)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+propExp.ProposalID+"/confirm", tokenA, `{"option":"confirm"}`)
	assert.Equal(t, http.StatusGone, w.Code, w.Body.String())
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+propExp.ProposalID+"/cancel", tokenA, `{}`)
	assert.Equal(t, http.StatusGone, w.Code, w.Body.String())
}

func TestAgentProposalEndpoints_SharedStrategyForkOverHTTP(t *testing.T) {
	srv, ag, tokenA, _ := newAgentProposalAPITestEnv(t)

	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "trader-a2", UserID: "user-a", Name: "Trader A2",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 2000, ScanIntervalMinutes: 5, IsRunning: false,
	}))

	prop := triggerProposalViaTurn(t, ag, "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-a","config":{"risk_control":{"position_percent":16}}}`)
	require.Len(t, prop.AffectedTraders, 2)

	w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenA, `{"option":"bogus"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenA,
		`{"option":"fork_for_trader","target_trader_id":"trader-a1","lang":"zh"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var res agent.ProposalExecutionResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	assert.Equal(t, agent.ProposalStatusConfirmed, res.Status)
	assert.Equal(t, agent.ProposalOptionForkForTrader, res.Option)
	assert.Contains(t, res.RefreshScopes, "trader:trader-a1")
	assert.Contains(t, res.RefreshScopes, "strategies")

	orig, err := srv.store.Strategy().Get("user-a", "strat-user-a")
	require.NoError(t, err)
	origCfg, err := orig.ParseConfig()
	require.NoError(t, err)
	assert.Equal(t, 10.0, origCfg.RiskControl.PositionPercent)

	tr2, err := srv.store.Trader().GetByID("trader-a2")
	require.NoError(t, err)
	assert.Equal(t, "strat-user-a", tr2.StrategyID)

	tr1, err := srv.store.Trader().GetByID("trader-a1")
	require.NoError(t, err)
	assert.NotEqual(t, "strat-user-a", tr1.StrategyID)
	forked, err := srv.store.Strategy().Get("user-a", tr1.StrategyID)
	require.NoError(t, err)
	forkedCfg, err := forked.ParseConfig()
	require.NoError(t, err)
	assert.Equal(t, 16.0, forkedCfg.RiskControl.PositionPercent)
}

func TestAgentProposalTextConfirmAndCancelEmitActionProposalResolved(t *testing.T) {
	srv, ag, _, _ := newAgentProposalAPITestEnv(t)

	prop := triggerProposalViaTurn(t, ag, "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-a","config":{"risk_control":{"btc_eth_max_leverage":11}}}`)

	var resolved *agent.ProposalExecutionResult
	_, err := ag.HandleMessageStreamForStoreUser(context.Background(), "user-a", agent.SessionUserIDFromKey("user-a"), "[lang:zh] 确认", func(event, data string) {
		if event == agent.StreamEventActionProposalResolved {
			var res agent.ProposalExecutionResult
			require.NoError(t, json.Unmarshal([]byte(data), &res), "action_proposal_resolved must decode cleanly: %s", data)
			resolved = &res
		}
	})
	require.NoError(t, err)
	require.NotNil(t, resolved, "expected action_proposal_resolved event")
	assert.Equal(t, prop.ProposalID, resolved.ProposalID)
	assert.Equal(t, agent.ProposalStatusConfirmed, resolved.Status)
	assert.Equal(t, agent.ProposalActionStrategyUpdate, resolved.ActionKind)
	assert.Equal(t, agent.ProposalOptionConfirm, resolved.Option)
	assert.Contains(t, resolved.RefreshScopes, "strategies")
	assert.Contains(t, resolved.RefreshScopes, "trader:trader-a1")

	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "trader-a2", UserID: "user-a", Name: "Trader A2",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 2000, ScanIntervalMinutes: 5, IsRunning: false,
	}))
	sharedProp := triggerProposalViaTurn(t, ag, "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-a","config":{"risk_control":{"position_percent":17}}}`)
	require.Len(t, sharedProp.AffectedTraders, 2)

	resolved = nil
	turn, err := ag.PrepareTurn(context.Background(), "user-a", &agent.ChatRequest{
		Message: "confirm fork",
		Lang:    "en",
		WorkspaceContext: &agent.WorkspaceContext{
			ViewMode: "trader",
			TraderID: "trader-a1",
		},
	})
	require.NoError(t, err)
	_, err = ag.ExecutePreparedTurn(context.Background(), turn, func(event, data string) {
		if event == agent.StreamEventActionProposalResolved {
			var res agent.ProposalExecutionResult
			require.NoError(t, json.Unmarshal([]byte(data), &res), "action_proposal_resolved must decode cleanly: %s", data)
			resolved = &res
		}
	})
	require.NoError(t, err)
	require.NotNil(t, resolved, "expected action_proposal_resolved for confirm fork")
	assert.Equal(t, sharedProp.ProposalID, resolved.ProposalID)
	assert.Equal(t, agent.ProposalStatusConfirmed, resolved.Status)
	assert.Equal(t, agent.ProposalOptionForkForTrader, resolved.Option)
	assert.Contains(t, resolved.RefreshScopes, "trader:trader-a1")
	assert.Contains(t, resolved.RefreshScopes, "strategies")
}
