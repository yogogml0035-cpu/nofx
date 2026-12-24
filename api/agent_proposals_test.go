package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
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
func (c *apiScriptedAIClient) CallWithRequestFull(*mcp.Request) (*mcp.LLMResponse, error) {
	idx := c.fullCalls
	c.fullCalls++
	if idx < len(c.fullResponses) {
		return c.fullResponses[idx], nil
	}
	return &mcp.LLMResponse{Content: "请确认操作卡片。"}, nil
}

type sseFrame struct {
	Event string
	Data  string
}

func parseSSEFrames(body string) []sseFrame {
	var frames []sseFrame
	var curEvent string
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case strings.HasPrefix(line, "event: "):
			curEvent = strings.TrimSpace(strings.TrimPrefix(line, "event: "))
		case strings.HasPrefix(line, "data: "):
			if curEvent != "" {
				frames = append(frames, sseFrame{
					Event: curEvent,
					Data:  strings.TrimPrefix(line, "data: "),
				})
				curEvent = ""
			}
		}
	}
	return frames
}

func newAgentProposalAPITestEnv(t *testing.T) (*Server, *agent.Agent, string, string) {
	t.Helper()
	t.Setenv("NOFX_AGENT_V2", "1")
	srv, tokenA, tokenB := newWorkspaceAPITestEnv(t)

	// Seed a second strategy and valid-format exchange/model capabilities for user-a.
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

func triggerProposalViaStream(t *testing.T, srv *Server, ag *agent.Agent, token, toolName, argsJSON string) agent.ActionProposal {
	t.Helper()
	ag.SetAIClient(&apiScriptedAIClient{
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
	})

	w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/chat/stream", token, `{"message":"帮我改策略","lang":"zh"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	frames := parseSSEFrames(w.Body.String())
	var found *agent.ActionProposal
	for _, f := range frames {
		if f.Event == agent.StreamEventActionProposal {
			var p agent.ActionProposal
			require.NoError(t, json.Unmarshal([]byte(f.Data), &p), "SSE action_proposal data must decode cleanly with a single JSON.parse: %s", f.Data)
			found = &p
		}
	}
	require.NotNil(t, found, "expected event: action_proposal in SSE stream:\n%s", w.Body.String())
	return *found
}

func TestAgentProposalEndpoints_AuthIsolationLifecycleAndSSEWireContract(t *testing.T) {
	srv, ag, tokenA, tokenB := newAgentProposalAPITestEnv(t)

	// 1. Stream emits valid single-parse JSON action_proposal frame without mutating DB.
	prop := triggerProposalViaStream(t, srv, ag, tokenA, "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-a","config":{"risk_control":{"btc_eth_max_leverage":12}}}`)
	assert.NotEmpty(t, prop.ProposalID)
	assert.Equal(t, agent.ProposalActionStrategyUpdate, prop.ActionKind)
	assert.Equal(t, agent.ProposalStatusPending, prop.Status)
	assert.NotEmpty(t, prop.Diff)

	// DB still untouched before confirm.
	stBefore, err := srv.store.Strategy().Get("user-a", "strat-user-a")
	require.NoError(t, err)
	cfgBefore, err := stBefore.ParseConfig()
	require.NoError(t, err)
	assert.Equal(t, 5, cfgBefore.RiskControl.BTCETHMaxLeverage)

	// 2. Unauthenticated confirm & cancel -> 401.
	w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", "", `{}`)
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/cancel", "", `{}`)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// 3. Another user's JWT -> 403 Forbidden with zero side effects.
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenB, `{"option":"confirm"}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/cancel", tokenB, `{}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// 4. Unknown proposal ID -> 404 Not Found.
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/prop_does_not_exist/confirm", tokenA, `{}`)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// 5. Valid owner confirm -> 200 OK with ProposalExecutionResult + refresh_scopes, and DB updated.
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

	// 6. Replay confirm -> 409 Conflict.
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenA, `{"option":"confirm"}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())

	// 7. Cancel endpoint -> 200 OK, then confirm -> 409 Conflict.
	propCancel := triggerProposalViaStream(t, srv, ag, tokenA, "manage_strategy",
		`{"action":"delete","strategy_id":"strat-user-a-unused"}`)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+propCancel.ProposalID+"/cancel", tokenA, `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var cancelRes agent.ProposalExecutionResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cancelRes))
	assert.Equal(t, agent.ProposalStatusCancelled, cancelRes.Status)

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+propCancel.ProposalID+"/confirm", tokenA, `{"option":"confirm"}`)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())

	// 8. Expired proposal -> 410 Gone.
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	ag.SetProposalClock(func() time.Time { return now })
	propExp := triggerProposalViaStream(t, srv, ag, tokenA, "manage_strategy",
		`{"action":"delete","strategy_id":"strat-user-a-unused"}`)
	now = now.Add(5*time.Minute + time.Second)
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+propExp.ProposalID+"/confirm", tokenA, `{"option":"confirm"}`)
	assert.Equal(t, http.StatusGone, w.Code, w.Body.String())
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+propExp.ProposalID+"/cancel", tokenA, `{}`)
	assert.Equal(t, http.StatusGone, w.Code, w.Body.String())
}

func TestAgentProposalEndpoints_SharedStrategyForkOverHTTP(t *testing.T) {
	srv, ag, tokenA, _ := newAgentProposalAPITestEnv(t)

	// Bind a second trader to strat-user-a so updating strat-user-a triggers the shared-strategy fork branch.
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "trader-a2", UserID: "user-a", Name: "Trader A2",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 2000, ScanIntervalMinutes: 5, IsRunning: false,
	}))

	prop := triggerProposalViaStream(t, srv, ag, tokenA, "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-a","config":{"risk_control":{"position_percent":16}}}`)
	require.Len(t, prop.AffectedTraders, 2)

	// Invalid option -> 400 Bad Request, proposal remains pending.
	w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenA, `{"option":"bogus"}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())

	// Confirm fork_for_trader targeting trader-a1 explicitly -> 200 OK.
	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/proposals/"+prop.ProposalID+"/confirm", tokenA,
		`{"option":"fork_for_trader","target_trader_id":"trader-a1","lang":"zh"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var res agent.ProposalExecutionResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &res))
	assert.Equal(t, agent.ProposalStatusConfirmed, res.Status)
	assert.Equal(t, agent.ProposalOptionForkForTrader, res.Option)
	assert.Contains(t, res.RefreshScopes, "trader:trader-a1")
	assert.Contains(t, res.RefreshScopes, "strategies")

	// Original shared strategy & trader-a2 stay untouched; trader-a1 points to new forked strategy.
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

func TestAgentProposalTextConfirmAndCancelEmitSSEActionProposalResolved(t *testing.T) {
	srv, ag, tokenA, _ := newAgentProposalAPITestEnv(t)

	// 1. Text "确认" emits compact single-line JSON event: action_proposal_resolved.
	prop := triggerProposalViaStream(t, srv, ag, tokenA, "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-a","config":{"risk_control":{"btc_eth_max_leverage":11}}}`)

	w := performWorkspaceRequest(srv, http.MethodPost, "/api/agent/chat/stream", tokenA, `{"message":"确认","lang":"zh"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	frames := parseSSEFrames(w.Body.String())
	var resolved *agent.ProposalExecutionResult
	for _, f := range frames {
		if f.Event == agent.StreamEventActionProposalResolved {
			var res agent.ProposalExecutionResult
			require.NoError(t, json.Unmarshal([]byte(f.Data), &res), "action_proposal_resolved must decode with a single JSON.parse: %s", f.Data)
			resolved = &res
		}
	}
	require.NotNil(t, resolved, "expected event: action_proposal_resolved in SSE stream:\n%s", w.Body.String())
	assert.Equal(t, prop.ProposalID, resolved.ProposalID)
	assert.Equal(t, agent.ProposalStatusConfirmed, resolved.Status)
	assert.Equal(t, agent.ProposalActionStrategyUpdate, resolved.ActionKind)
	assert.Equal(t, agent.ProposalOptionConfirm, resolved.Option)
	assert.Contains(t, resolved.RefreshScopes, "strategies")
	assert.Contains(t, resolved.RefreshScopes, "trader:trader-a1")

	// 2. English "confirm fork" on shared strategy emits action_proposal_resolved with fork_for_trader.
	require.NoError(t, srv.store.Trader().Create(&store.Trader{
		ID: "trader-a2", UserID: "user-a", Name: "Trader A2",
		AIModelID: "model-user-a", ExchangeID: "ex-user-a", StrategyID: "strat-user-a",
		InitialBalance: 2000, ScanIntervalMinutes: 5, IsRunning: false,
	}))
	sharedProp := triggerProposalViaStream(t, srv, ag, tokenA, "manage_strategy",
		`{"action":"update","strategy_id":"strat-user-a","config":{"risk_control":{"position_percent":17}}}`)
	require.Len(t, sharedProp.AffectedTraders, 2)

	w = performWorkspaceRequest(srv, http.MethodPost, "/api/agent/chat/stream", tokenA,
		`{"message":"confirm fork","lang":"en","workspace_context":{"view_mode":"trader","trader_id":"trader-a1"}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	frames = parseSSEFrames(w.Body.String())
	resolved = nil
	for _, f := range frames {
		if f.Event == agent.StreamEventActionProposalResolved {
			var res agent.ProposalExecutionResult
			require.NoError(t, json.Unmarshal([]byte(f.Data), &res), "action_proposal_resolved must decode with a single JSON.parse: %s", f.Data)
			resolved = &res
		}
	}
	require.NotNil(t, resolved, "expected event: action_proposal_resolved for confirm fork:\n%s", w.Body.String())
	assert.Equal(t, sharedProp.ProposalID, resolved.ProposalID)
	assert.Equal(t, agent.ProposalStatusConfirmed, resolved.Status)
	assert.Equal(t, agent.ProposalOptionForkForTrader, resolved.Option)
	assert.Contains(t, resolved.RefreshScopes, "trader:trader-a1")
	assert.Contains(t, resolved.RefreshScopes, "strategies")
}
