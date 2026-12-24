package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/mcp"
	"nofx/store"
)

func newWorkspaceTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "nofxi-workspace.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func seedWorkspaceUsersAndResources(t *testing.T, st *store.Store) {
	t.Helper()
	cfgJSON, err := json.Marshal(store.GetDefaultStrategyConfig("zh"))
	require.NoError(t, err)

	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID:     "strat-a1",
		UserID: "user-a",
		Name:   "Alpha Trend",
		Config: string(cfgJSON),
	}))
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID:        "strat-default",
		UserID:    "system",
		Name:      "System Built-in Template",
		Config:    string(cfgJSON),
		IsDefault: true,
	}))
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID:     "strat-b1",
		UserID: "user-b",
		Name:   "User B Secret Strategy",
		Config: string(cfgJSON),
	}))

	require.NoError(t, st.Trader().Create(&store.Trader{
		ID:                  "trader-a1",
		UserID:              "user-a",
		Name:                "Alpha Runner",
		AIModelID:           "model-a1",
		ExchangeID:          "ex-a1",
		StrategyID:          "strat-a1",
		InitialBalance:      1000,
		ScanIntervalMinutes: 5,
		IsRunning:           true,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID:                  "trader-b1",
		UserID:              "user-b",
		Name:                "User B Secret Trader",
		AIModelID:           "model-b1",
		ExchangeID:          "ex-b1",
		StrategyID:          "strat-b1",
		InitialBalance:      5000,
		ScanIntervalMinutes: 5,
		IsRunning:           true,
	}))
}

func collectSystemPromptText(msgs []mcp.Message) string {
	var parts []string
	for _, m := range msgs {
		if m.Role == "system" {
			parts = append(parts, m.Content)
		}
	}
	return strings.Join(parts, "\n\n")
}

func TestWorkspaceContextRoundTripAndSanitization(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)

	t.Run("valid owned focus populates canonical names and resolves bound strategy when omitted", func(t *testing.T) {
		raw := &WorkspaceContext{
			ViewMode:     "trader",
			TraderID:     "trader-a1",
			TraderName:   "Spoofed Display Name",
			ActiveSymbol: " btcusdt ",
		}
		ctx := WithWorkspaceContext(context.Background(), raw)
		// Mutating raw after attaching must not mutate context value.
		raw.TraderID = "mutated"

		gotRaw := WorkspaceContextFromContext(ctx)
		require.NotNil(t, gotRaw)
		assert.Equal(t, "trader-a1", gotRaw.TraderID)

		client := &scriptedAIClient{
			fullResponses: []*mcp.LLMResponse{{Content: "已收到焦点上下文。"}},
		}
		a := New(nil, st, DefaultConfig(), slog.Default())
		a.SetAIClient(client)

		reply, handled, err := a.runAgenticTurn(ctx, "user-a", 101, "zh", "帮我看看当前这个交易员", nil)
		require.NoError(t, err)
		require.True(t, handled)
		assert.Equal(t, "已收到焦点上下文。", reply)
		require.Len(t, client.fullRequests, 1)

		sysText := collectSystemPromptText(client.fullRequests[0].Messages)
		assert.Contains(t, sysText, "trader-a1")
		assert.Contains(t, sysText, "Alpha Runner")
		assert.NotContains(t, sysText, "Spoofed Display Name")
		assert.Contains(t, sysText, "strat-a1")
		assert.Contains(t, sysText, "Alpha Trend")
		assert.Contains(t, sysText, "BTCUSDT")
		assert.Contains(t, sysText, "trader")
		// Must include explicit disambiguation rule against overriding explicit user targets.
		assert.Contains(t, sysText, "覆盖")

		// Context passed to LLM / tools must contain sanitized canonical values.
		sanitized := WorkspaceContextFromContext(client.fullRequests[0].Ctx)
		require.NotNil(t, sanitized)
		assert.Equal(t, "trader", sanitized.ViewMode)
		assert.Equal(t, "trader-a1", sanitized.TraderID)
		assert.Equal(t, "Alpha Runner", sanitized.TraderName)
		assert.Equal(t, "strat-a1", sanitized.StrategyID)
		assert.Equal(t, "Alpha Trend", sanitized.StrategyName)
		assert.Equal(t, "BTCUSDT", sanitized.ActiveSymbol)
	})

	t.Run("system built-in default strategy is allowed in workspace focus", func(t *testing.T) {
		ctx := WithWorkspaceContext(context.Background(), &WorkspaceContext{
			ViewMode:     "trader",
			TraderID:     "trader-a1",
			StrategyID:   "strat-default",
			StrategyName: "Fake Template Name",
			ActiveSymbol: "ETH-USDT",
		})
		client := &scriptedAIClient{
			fullResponses: []*mcp.LLMResponse{{Content: "ok"}},
		}
		a := New(nil, st, DefaultConfig(), slog.Default())
		a.SetAIClient(client)

		_, handled, err := a.runAgenticTurn(ctx, "user-a", 102, "en", "check this", nil)
		require.NoError(t, err)
		require.True(t, handled)

		sanitized := WorkspaceContextFromContext(client.fullRequests[0].Ctx)
		require.NotNil(t, sanitized)
		assert.Equal(t, "strat-default", sanitized.StrategyID)
		assert.Equal(t, "System Built-in Template", sanitized.StrategyName)
		assert.Equal(t, "ETH-USDT", sanitized.ActiveSymbol)
		sysText := collectSystemPromptText(client.fullRequests[0].Messages)
		assert.Contains(t, sysText, "System Built-in Template")
		assert.NotContains(t, sysText, "Fake Template Name")
	})

	t.Run("unauthorized other user trader and strategy are deterministically dropped with zero leak", func(t *testing.T) {
		ctx := WithWorkspaceContext(context.Background(), &WorkspaceContext{
			ViewMode:     "invalid-mode",
			TraderID:     "trader-b1",
			TraderName:   "Leaked Spoofed Trader",
			StrategyID:   "strat-b1",
			StrategyName: "Leaked Spoofed Strategy",
			ActiveSymbol: "BTC;DROP TABLE traders;--",
		})
		client := &scriptedAIClient{
			fullResponses: []*mcp.LLMResponse{{Content: "clean"}},
		}
		a := New(nil, st, DefaultConfig(), slog.Default())
		a.SetAIClient(client)

		_, handled, err := a.runAgenticTurn(ctx, "user-a", 103, "zh", "看看现状", nil)
		require.NoError(t, err)
		require.True(t, handled)
		require.Len(t, client.fullRequests, 1)

		sysText := collectSystemPromptText(client.fullRequests[0].Messages)
		for _, forbidden := range []string{
			"trader-b1",
			"User B Secret Trader",
			"Leaked Spoofed Trader",
			"strat-b1",
			"User B Secret Strategy",
			"Leaked Spoofed Strategy",
			"DROP TABLE",
			"invalid-mode",
		} {
			assert.NotContains(t, sysText, forbidden, "unauthorized workspace focus field must never reach LLM")
		}
		assert.Nil(t, WorkspaceContextFromContext(client.fullRequests[0].Ctx), "fully invalid/unauthorized context must be wiped from ctx")
	})

	t.Run("overview view_mode and omitted workspace_context work cleanly", func(t *testing.T) {
		clientOverview := &scriptedAIClient{
			fullResponses: []*mcp.LLMResponse{{Content: "overview ok"}},
		}
		a := New(nil, st, DefaultConfig(), slog.Default())
		a.SetAIClient(clientOverview)

		ctxOverview := WithWorkspaceContext(context.Background(), &WorkspaceContext{
			ViewMode:     "overview",
			ActiveSymbol: "solusdt",
		})
		reply, handled, err := a.runAgenticTurn(ctxOverview, "user-a", 104, "zh", "总览情况", nil)
		require.NoError(t, err)
		require.True(t, handled)
		assert.Equal(t, "overview ok", reply)
		sysOverview := collectSystemPromptText(clientOverview.fullRequests[0].Messages)
		assert.Contains(t, sysOverview, "overview")
		assert.Contains(t, sysOverview, "SOLUSDT")

		clientOmitted := &scriptedAIClient{
			fullResponses: []*mcp.LLMResponse{{Content: "omitted ok"}},
		}
		a.SetAIClient(clientOmitted)
		reply, handled, err = a.runAgenticTurn(context.Background(), "user-a", 105, "zh", "你好", nil)
		require.NoError(t, err)
		require.True(t, handled)
		assert.Equal(t, "omitted ok", reply)
		assert.Nil(t, WorkspaceContextFromContext(clientOmitted.fullRequests[0].Ctx))
	})
}

func TestWebHandlerChatAndStreamPropagateAndSanitizeWorkspaceContext(t *testing.T) {
	st := newWorkspaceTestStore(t)
	seedWorkspaceUsersAndResources(t, st)

	client := &scriptedAIClient{
		fullResponses: []*mcp.LLMResponse{
			{Content: "workspace verified chat"},
			{Content: "workspace verified stream"},
		},
	}

	a := New(nil, st, DefaultConfig(), slog.Default())
	a.SetAIClient(client)
	handler := NewWebHandler(a, slog.Default())

	t.Run("HandleChat forwards verified focus and drops unauthorized strategy", func(t *testing.T) {
		payload := map[string]any{
			"message": "分析一下当前交易员",
			"lang":    "zh",
			"workspace_context": map[string]any{
				"view_mode":     "trader",
				"trader_id":     "trader-a1",
				"trader_name":   "Forged Trader Name",
				"strategy_id":   "strat-b1",
				"strategy_name": "Forged User B Strategy",
				"active_symbol": "btcusdt",
			},
		}
		raw, err := json.Marshal(payload)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/agent/chat", bytes.NewReader(raw))
		req = req.WithContext(WithStoreUserID(req.Context(), "user-a"))
		rec := httptest.NewRecorder()

		handler.HandleChat(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

		var resp map[string]string
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
		assert.Equal(t, "workspace verified chat", resp["response"])

		require.Len(t, client.fullRequests, 1)
		sysText := collectSystemPromptText(client.fullRequests[0].Messages)
		assert.Contains(t, sysText, "trader-a1")
		assert.Contains(t, sysText, "Alpha Runner")
		assert.Contains(t, sysText, "BTCUSDT")
		assert.NotContains(t, sysText, "Forged Trader Name")
		assert.NotContains(t, sysText, "strat-b1")
		assert.NotContains(t, sysText, "Forged User B Strategy")
		assert.NotContains(t, sysText, "User B Secret Strategy")

		sanitized := WorkspaceContextFromContext(client.fullRequests[0].Ctx)
		require.NotNil(t, sanitized)
		assert.Equal(t, "trader-a1", sanitized.TraderID)
		assert.Equal(t, "Alpha Runner", sanitized.TraderName)
		assert.Empty(t, sanitized.StrategyID)
		assert.Empty(t, sanitized.StrategyName)
		assert.Equal(t, "BTCUSDT", sanitized.ActiveSymbol)
	})

	t.Run("HandleChatStream forwards verified focus and drops unauthorized trader", func(t *testing.T) {
		payload := map[string]any{
			"message": "看下当前状态",
			"lang":    "zh",
			"workspace_context": map[string]any{
				"view_mode":     "trader",
				"trader_id":     "trader-b1",
				"trader_name":   "Stolen Trader Name",
				"strategy_id":   "strat-a1",
				"active_symbol": "ethusdt",
			},
		}
		raw, err := json.Marshal(payload)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodPost, "/api/agent/chat/stream", bytes.NewReader(raw))
		req = req.WithContext(WithStoreUserID(req.Context(), "user-a"))
		rec := httptest.NewRecorder()

		handler.HandleChatStream(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "event: done")
		assert.Contains(t, rec.Body.String(), "workspace verified stream")

		require.Len(t, client.fullRequests, 2)
		sysText := collectSystemPromptText(client.fullRequests[1].Messages)
		assert.Contains(t, sysText, "strat-a1")
		assert.Contains(t, sysText, "Alpha Trend")
		assert.Contains(t, sysText, "ETHUSDT")
		assert.NotContains(t, sysText, "trader-b1")
		assert.NotContains(t, sysText, "Stolen Trader Name")
		assert.NotContains(t, sysText, "User B Secret Trader")

		sanitized := WorkspaceContextFromContext(client.fullRequests[1].Ctx)
		require.NotNil(t, sanitized)
		assert.Empty(t, sanitized.TraderID)
		assert.Empty(t, sanitized.TraderName)
		assert.Equal(t, "strat-a1", sanitized.StrategyID)
		assert.Equal(t, "Alpha Trend", sanitized.StrategyName)
		assert.Equal(t, "ETHUSDT", sanitized.ActiveSymbol)
	})
}
