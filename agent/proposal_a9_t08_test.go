package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nofxcrypto "nofx/crypto"
	"nofx/manager"
	"nofx/mcp"
	"nofx/store"
	"nofx/trader/gate/gatefake"
)

type t08A9Env struct {
	agent *Agent
	st    *store.Store
	tm    *manager.TraderManager
	fake  *gatefake.Server
}

func t08A9SetupEnv(t *testing.T, st *store.Store) *t08A9Env {
	t.Helper()
	fake := gatefake.New()
	t.Cleanup(fake.Close)
	t.Setenv("GATE_API_BASE_PATH", fake.URL)
	t.Setenv("GATE_WS_URL", fake.WSURL)
	t.Setenv("NOFX_EXECUTION_LOCK_DIR", t.TempDir())
	fake.SetAccount("0123456789abcdef0123456789abcdef", 58000903)

	tm := manager.NewTraderManager()
	t.Cleanup(func() {
		drainAgentTraderManager(tm)
		revokeAgentTraderAuthorities(tm, "trader-a-running", "trader-a-stopped")
		running := tm.GetAllTraders()
		for _, tr := range running {
			tr.Stop()
		}
		for id := range running {
			cfg, err := st.Trader().GetFullConfig("user-a", id)
			if err != nil || cfg == nil || cfg.Exchange == nil || cfg.Exchange.AccountKey == "" {
				continue
			}
			key := cfg.Exchange.AccountKey
			_ = t08Eventually(func() bool {
				grant, err := st.AccountExecution().Get(key)
				return err == nil && grant != nil && grant.Status == store.AccountExecutionRevoked
			})
		}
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
		ID: "strat-b1", UserID: "user-b", Name: "User B Strategy", Config: string(smallCfgJSON),
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-a-stopped", UserID: "user-a", Name: "短线", AIModelID: "model-user-a",
		ExchangeID: "ex-user-a", StrategyID: "strat-a1", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
	}))
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-a-running", UserID: "user-a", Name: "长线", AIModelID: "model-user-a",
		ExchangeID: "ex-user-a", StrategyID: "strat-a1", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: true, IsCrossMargin: true,
	}))
	row := &store.Trader{}
	require.NoError(t, st.GormDB().Where("id = ?", "trader-a-running").First(row).Error)
	snapshot, err := st.Strategy().Adopt(row.UserID, row.StrategyID)
	require.NoError(t, err)
	require.NoError(t, st.Trader().MarkStartedAdopted(row.UserID, row.ID, store.RunStrategyRef{ID: row.StrategyID, Version: snapshot.Version}))

	a := New(tm, st, DefaultConfig(), slog.Default())
	require.NoError(t, tm.LoadUserTradersFromStore(st, "user-a"))
	require.Eventually(t, func() bool {
		inst, err := tm.GetTrader("trader-a-running")
		return err == nil && inst != nil && inst.GetStatus()["is_running"] == true
	}, 5*time.Second, 20*time.Millisecond)
	return &t08A9Env{agent: a, st: st, tm: tm, fake: fake}
}

func t08Eventually(cond func() bool) bool {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cond()
}

func t08A9CallTool(t *testing.T, a *Agent, ctx context.Context, uid, lang, toolName, argsJSON string) (string, []map[string]any) {
	t.Helper()
	var cards []map[string]any
	base := ctx
	if base == nil {
		base = context.Background()
	}
	ctx = WithStoreUserID(base, uid)
	ctx = WithProposalChannel(ctx, "web")
	ctx = withProposalEventEmitter(ctx, func(event, data string) {
		if event == StreamEventActionProposal {
			var m map[string]any
			require.NoError(t, json.Unmarshal([]byte(data), &m))
			cards = append(cards, m)
		}
	})
	call := mcp.ToolCall{ID: "call_t08_a9", Type: "function", Function: mcp.ToolCallFunction{Name: toolName, Arguments: argsJSON}}
	raw := a.handleToolCall(ctx, uid, 101, lang, call)
	return raw, cards
}

func t08WarningMaps(t *testing.T, card map[string]any) []map[string]any {
	t.Helper()
	if card["warnings"] == nil {
		return []map[string]any{}
	}
	wRaw, ok := card["warnings"].([]any)
	require.True(t, ok, "warnings must be JSON array, got %T", card["warnings"])
	out := make([]map[string]any, 0, len(wRaw))
	for _, item := range wRaw {
		m, isObj := item.(map[string]any)
		require.Truef(t, isObj, "warning must be {code,params} object, got %T (%v)", item, item)
		out = append(out, m)
	}
	return out
}

func t08FindWarning(codes []map[string]any, code string) map[string]any {
	for _, m := range codes {
		if m["code"] == code {
			return m
		}
	}
	return nil
}

func countWarningsCode(ws []map[string]any, code string) int {
	n := 0
	for _, w := range ws {
		if w["code"] == code {
			n++
		}
	}
	return n
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func t08SetProposalDisplayName(st *store.Store, id, name string) {
	if st.GormDB().Migrator().HasColumn("action_proposals", "target_name") {
		if err := st.GormDB().Exec("UPDATE action_proposals SET target_name = ? WHERE id = ?", name, id).Error; err != nil {
			panic(err)
		}
		return
	}
	if err := st.GormDB().Exec("UPDATE action_proposals SET title = ? WHERE id = ?", name, id).Error; err != nil {
		panic(err)
	}
}

func t08DraftStartCard(t *testing.T, a *Agent, ctx context.Context, uid, lang, traderID string) (map[string]any, string, string) {
	t.Helper()
	raw, cards := t08A9CallTool(t, a, ctx, uid, lang, "manage_trader", `{"action":"start","trader_id":"`+traderID+`"}`)
	require.Len(t, cards, 1, "expected 1 start card, raw=%s", raw)
	pid, _ := cards[0]["proposal_id"].(string)
	require.NotEmpty(t, pid, "card missing proposal_id: %v", cards[0])
	return cards[0], pid, raw
}

func t08ConfirmHTTP(a *Agent, uid, pid, lang string) (*httptest.ResponseRecorder, map[string]any) {
	wh := NewWebHandler(a, slog.Default())
	rw, req := t08AgentHTTPReq(uid, "web", http.MethodPost, "/api/agent/proposals/"+pid+"/confirm",
		`{"option":"confirm","session_version":0,"lang":"`+lang+`"}`)
	wh.HandleConfirmProposal(rw, req)
	var body map[string]any
	_ = json.Unmarshal(rw.Body.Bytes(), &body)
	return rw, body
}

func t08SessionCard(t *testing.T, a *Agent, uid, pid string) (map[string]any, string) {
	t.Helper()
	wh := NewWebHandler(a, slog.Default())
	rw, req := t08AgentHTTPReq(uid, "web", http.MethodGet, "/api/agent/session", "")
	wh.HandleGetSession(rw, req)
	require.Equal(t, http.StatusOK, rw.Code, "session must return 200: %s", rw.Body.String())
	raw := rw.Body.String()
	var body map[string]any
	require.NoError(t, json.Unmarshal(rw.Body.Bytes(), &body))
	for _, key := range []string{"pending_proposals", "recent_proposals"} {
		arr, _ := body[key].([]any)
		for _, item := range arr {
			if m, ok := item.(map[string]any); ok && m["proposal_id"] == pid {
				return m, raw
			}
		}
	}
	return nil, raw
}

func t08AssertSafeParamsOnly(t *testing.T, params map[string]any) {
	t.Helper()
	allowed := map[string]bool{
		"occupant_name": true, "with_positions": true, "reason_key": true, "safe_reason": true,
		"other_trader_name": true, "count": true, "notional": true, "unit": true, "field": true,
		"before": true, "after": true, "basis": true, "symbol": true, "kind": true,
		"lifecycle_id": true, "revision": true, "current_revision": true,
		"tag": true,
	}
	for k := range params {
		assert.Truef(t, allowed[k], "unsafe param key %s on wire params", k)
	}
	for _, k := range []string{"occupant_owner_user_id", "occupant_name_at_failure", "occupant_trader_id", "account_key", "error"} {
		assert.NotContains(t, params, k)
	}
}

func TestT08A9Scenario1SameUserOccupant(t *testing.T) {
	t08AgentDualStores(t, "sc1", func(t *testing.T, dialect string, st *store.Store) {
		_ = dialect
		env := t08A9SetupEnv(t, st)
		card, _, toolRaw := t08DraftStartCard(t, env.agent, context.Background(), "user-a", "zh", "trader-a-stopped")
		assert.Equal(t, "短线", card["target_name"])
		assert.NotContains(t, card, "title")
		assert.NotContains(t, card, "summary")
		ws := t08WarningMaps(t, card)
		w := t08FindWarning(ws, "account_occupied_running")
		require.NotNil(t, w, "same-user live occupant warning code missing: %v", ws)
		params, ok := w["params"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "长线", params["occupant_name"])
		assert.Contains(t, string(mustJSON(card)), "长线")
		assert.Contains(t, toolRaw, "account_occupied_running")
		assert.NotContains(t, toolRaw, "请先停止")
		occ, err := st.Trader().GetByID("trader-a-running")
		require.NoError(t, err)
		assert.True(t, occ.ActiveDesire(), "occupant must not be stopped")
	})
}

func TestT08A9Scenario2CrossUserOpaque(t *testing.T) {
	t08AgentDualStores(t, "sc2", func(t *testing.T, dialect string, st *store.Store) {
		_ = dialect
		env := t08A9SetupEnv(t, st)
		key := "key-user-b-real"
		env.fake.SetAccount(key, 770001)
		t.Setenv("GATE_API_BASE_PATH", env.fake.URL)
		exB := &store.Exchange{
			ID: "ex-b-shared-acct", UserID: "user-b", Name: "B Shared Gate", Type: "cex", ExchangeType: "gate",
			Enabled: true, APIKey: nofxcrypto.EncryptedString(key), SecretKey: "0123456789abcdef0123456789abcdef",
		}
		require.NoError(t, st.GormDB().Create(exB).Error)
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: "trader-b-hidden-holder", UserID: "user-b", Name: "B私密交易员名称", AIModelID: "model-user-b",
			ExchangeID: exB.ID, StrategyID: "strat-b1", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
		}))
		fullB, err := st.Trader().GetFullConfig("user-b", "trader-b-hidden-holder")
		require.NoError(t, err)
		atB, err := env.tm.PrepareAdoptedTrader(st, "user-b", "trader-b-hidden-holder")
		require.NoError(t, err)
		authority, err := env.tm.AcquireExecutionIfFlat(context.Background(), st, fullB.Trader, atB)
		require.NoError(t, err)
		require.NotNil(t, authority)
		t.Cleanup(func() { _ = env.tm.RevokeAuthority(authority, "trader-b-hidden-holder", "cleanup") })
		exBRead, err := st.Exchange().GetByID("user-b", exB.ID)
		require.NoError(t, err)
		require.NotEmpty(t, exBRead.AccountKey)

		require.NoError(t, st.GormDB().Create(&store.Exchange{
			ID: "ex-a-same-acct", UserID: "user-a", Name: "A Same Account Config", Type: "cex", ExchangeType: "gate",
			Enabled: true, APIKey: nofxcrypto.EncryptedString(key), SecretKey: "0123456789abcdef0123456789abcdef",
			AccountKey: exBRead.AccountKey,
		}).Error)
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: "trader-a-wants-account", UserID: "user-a", Name: "A目标交易员", AIModelID: "model-user-a",
			ExchangeID: "ex-a-same-acct", StrategyID: "strat-a1", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
		}))

		card, _, toolRaw := t08DraftStartCard(t, env.agent, context.Background(), "user-a", "zh", "trader-a-wants-account")
		ws := t08WarningMaps(t, card)
		w := t08FindWarning(ws, "account_occupied_opaque")
		require.NotNil(t, w, "opaque occupancy warning missing: %v", ws)
		params, ok := w["params"].(map[string]any)
		require.True(t, ok)
		assert.Empty(t, params, "opaque warning params must be empty so no identity leaks")
		joined := string(mustJSON(card)) + toolRaw
		for _, forbidden := range []string{"B私密交易员名称", "trader-b-hidden-holder", "user-b"} {
			assert.NotContains(t, joined, forbidden, "cross-user identity must never leak in card or tool result")
		}
	})
}

func TestT08A9Scenario3SameSessionMutex(t *testing.T) {
	t08AgentDualStores(t, "sc3", func(t *testing.T, dialect string, st *store.Store) {
		_ = dialect
		env := t08A9SetupEnv(t, st)
		require.NoError(t, st.GormDB().Create(&store.Exchange{
			ID: "ex-pair-1", UserID: "user-a", Name: "Pair Gate 1", Type: "cex", ExchangeType: "gate",
			Enabled: true, APIKey: "pair-key-1", SecretKey: "pair-sec-1", AccountKey: "acct_pair_shared_1",
		}).Error)
		require.NoError(t, st.GormDB().Create(&store.Exchange{
			ID: "ex-pair-2", UserID: "user-a", Name: "Pair Gate 2", Type: "cex", ExchangeType: "gate",
			Enabled: true, APIKey: "pair-key-2", SecretKey: "pair-sec-2", AccountKey: "acct_pair_shared_1",
		}).Error)
		for _, tr := range []struct{ id, name, ex string }{
			{"tr-iso-1", "短线一号", "ex-pair-1"}, {"tr-iso-2", "短线二号", "ex-pair-2"},
		} {
			require.NoError(t, st.Trader().Create(&store.Trader{
				ID: tr.id, UserID: "user-a", Name: tr.name, AIModelID: "model-user-a",
				ExchangeID: tr.ex, StrategyID: "strat-a1", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
			}))
		}
		ctx := WithProposalTaskBinding(context.Background(), "", 0)
		card1, pid1, _ := t08DraftStartCard(t, env.agent, ctx, "user-a", "zh", "tr-iso-1")
		assert.Equal(t, "pending", card1["status"])
		ws1 := t08WarningMaps(t, card1)
		if w1 := t08FindWarning(ws1, "account_start_card_mutex"); w1 != nil {
			p := w1["params"].(map[string]any)
			assert.NotEqual(t, "短线二号", p["other_trader_name"])
		}

		card2, pid2, raw2 := t08DraftStartCard(t, env.agent, ctx, "user-a", "zh", "tr-iso-2")
		require.NotEqual(t, pid1, pid2, "both start cards must be created")
		assert.Equal(t, "pending", card2["status"])
		ws2 := t08WarningMaps(t, card2)
		mw := t08FindWarning(ws2, "account_start_card_mutex")
		require.NotNil(t, mw, "second start card must carry mutex warning code distinct from live occupancy: %v", ws2)
		mp, ok := mw["params"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "短线一号", mp["other_trader_name"])
		assert.Contains(t, raw2, "account_start_card_mutex")
		assert.Contains(t, raw2, "短线一号")
	})
}

func TestT08A9Scenario4IndependentAccountB(t *testing.T) {
	t08AgentDualStores(t, "sc4", func(t *testing.T, dialect string, st *store.Store) {
		_ = dialect
		env := t08A9SetupEnv(t, st)
		// Account A already has running occupant 长线; draft another start on A (positive control).
		_, _, _ = t08DraftStartCard(t, env.agent, context.Background(), "user-a", "zh", "trader-a-stopped")
		require.NoError(t, st.GormDB().Create(&store.Exchange{
			ID: "ex-indep-b", UserID: "user-a", Name: "独立账户B", Type: "cex", ExchangeType: "gate",
			Enabled: true, APIKey: "indep-b-key", SecretKey: "indep-b-sec", AccountKey: "independent_acct_b_key_999",
		}).Error)
		require.NoError(t, st.Trader().Create(&store.Trader{
			ID: "tr-indep-b", UserID: "user-a", Name: "独立B交易员", AIModelID: "model-user-a",
			ExchangeID: "ex-indep-b", StrategyID: "strat-a1", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
		}))
		cardB, _, rawB := t08DraftStartCard(t, env.agent, context.Background(), "user-a", "zh", "tr-indep-b")
		assert.Equal(t, "独立B交易员", cardB["target_name"])
		wsB := t08WarningMaps(t, cardB)
		for _, code := range []string{"account_occupied_running", "account_occupied_opaque", "account_start_card_mutex"} {
			assert.Nil(t, t08FindWarning(wsB, code), "independent account B must not carry warning %s", code)
			assert.NotContains(t, rawB, code)
		}
	})
}

func TestT08A9Scenario5AndA9Lifecycle(t *testing.T) {
	t08AgentDualStores(t, "sc5", func(t *testing.T, dialect string, st *store.Store) {
		_ = dialect
		env := t08A9SetupEnv(t, st)
		env.fake.SetPositions("0123456789abcdef0123456789abcdef", []gatefake.Position{
			{Contract: "BTC_USDT", Size: "2", EntryPrice: "50000", MarkPrice: "50000", Leverage: "5", User: 58000903},
		})
		exRow, err := st.Exchange().GetByID("user-a", "ex-user-a")
		require.NoError(t, err)
		require.NotEmpty(t, exRow.AccountKey, "exchange AccountKey must be verified in setup")
		holderID := env.tm.LiveAuthorityTraderID(exRow.AccountKey, "trader-a-stopped")
		require.Equal(t, "trader-a-running", holderID, "长线 must hold live authority before confirm")

		_, pid, _ := t08DraftStartCard(t, env.agent, context.Background(), "user-a", "zh", "trader-a-stopped")

		rw, body := t08ConfirmHTTP(env.agent, "user-a", pid, "zh")
		require.Equal(t, http.StatusConflict, rw.Code, "expected first busy 409, body=%s", rw.Body.String())
		assert.Equal(t, "ACCOUNT_BUSY", body["code"], "open positions + live occupant must prioritize ACCOUNT_BUSY over HANDOVER_REQUIRED")
		params, ok := body["params"].(map[string]any)
		require.Truef(t, ok, "body.params must be object: %s", rw.Body.String())
		assert.Equal(t, "长线", params["occupant_name"])
		assert.Equal(t, true, params["with_positions"], "params must express open-position handover context")
		t08AssertSafeParamsOnly(t, params)
		assert.NotContains(t, body, "error")

		card, ok := body["proposal"].(map[string]any)
		require.True(t, ok, "error response must include failed proposal card")
		assert.Equal(t, "failed", card["status"])
		assert.Equal(t, "ACCOUNT_BUSY", card["code"])
		cparams, ok := card["params"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "长线", cparams["occupant_name"])
		assert.NotContains(t, card, "error_message")
		cres, ok := card["result"].(map[string]any)
		require.True(t, ok, "card result allowlist object expected: %v", card)
		scopes, _ := cres["refresh_scopes"].([]any)
		assert.NotEmpty(t, scopes, "failed card must preserve non-empty refresh_scopes in result")
		assert.NotContains(t, rw.Body.String(), "trader-a-running", "occupant internal trader ID must not leak on wire")
		assert.NotContains(t, rw.Body.String(), "occupant_owner_user_id")
		assert.NotContains(t, rw.Body.String(), "occupant_name_at_failure")

		occBefore, err := st.Trader().GetByID("trader-a-running")
		require.NoError(t, err)
		assert.True(t, occBefore.ActiveDesire(), "occupant 长线 must NOT be stopped by failed confirm")
		targetBefore, err := st.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err)
		assert.False(t, targetBefore.ActiveDesire(), "target 短线 must remain stopped")

		row, err := st.ActionProposal().GetForUser(context.Background(), "user-a", pid)
		require.NoError(t, err)
		assert.Contains(t, row.Result, `"occupant_owner_user_id"`, "DB result must persist occupant_owner_user_id internally: %s", row.Result)
		assert.Contains(t, row.Result, `"occupant_name_at_failure"`, "DB result must persist occupant_name_at_failure internally")
		dec, err := row.DecodeResult()
		require.NoError(t, err)
		assert.Equal(t, "长线", dec.Payload["occupant_name_at_failure"])

		require.NoError(t, st.GormDB().Exec("UPDATE traders SET name = ?, desired_state = ?, runtime_status = ? WHERE id = ?",
			"改名后的长线", "stopped", "stopped", "trader-a-running").Error)
		sc, sraw := t08SessionCard(t, env.agent, "user-a", pid)
		require.NotNil(t, sc, "failed card must be in session recent_proposals")
		assert.Equal(t, "failed", sc["status"])
		assert.Equal(t, "ACCOUNT_BUSY", sc["code"])
		sp := sc["params"].(map[string]any)
		assert.Equal(t, "长线", sp["occupant_name"], "rename must not overwrite frozen name on reload")
		assert.Equal(t, card["expires_at"], sc["expires_at"], "expires_at must never change on reload/repeat confirm")
		assert.NotContains(t, sraw, "改名后的长线", "current renamed value must not replace historical frozen name")
		assert.NotContains(t, sraw, "occupant_owner_user_id")

		rwR, bodyR := t08ConfirmHTTP(env.agent, "user-a", pid, "en")
		require.Equal(t, http.StatusOK, rwR.Code, "repeat failed confirm must return HTTP 200: %s", rwR.Body.String())
		assert.Equal(t, "failed", bodyR["status"])
		assert.Equal(t, true, bodyR["already_processed"])
		rp, ok := bodyR["params"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "长线", rp["occupant_name"], "repeat confirm in en must return same frozen name param")
		t08AssertSafeParamsOnly(t, rp)

		require.NoError(t, st.GormDB().Exec("UPDATE traders SET user_id = ? WHERE id = ?", "user-b", "trader-a-running").Error)
		scLoss, sLossRaw := t08SessionCard(t, env.agent, "user-a", pid)
		require.NotNil(t, scLoss)
		lp := scLoss["params"].(map[string]any)
		_, hasNameAfterLoss := lp["occupant_name"]
		assert.False(t, hasNameAfterLoss, "after trader ownership loss frozen name must not be disclosed: %v", lp)
		assert.NotContains(t, sLossRaw, `"occupant_name":"长线"`)
		t08AssertSafeParamsOnly(t, lp)
		require.NoError(t, st.GormDB().Exec("UPDATE traders SET user_id = ? WHERE id = ?", "user-a", "trader-a-running").Error)

		rawMod := strings.Replace(row.Result, `"occupant_owner_user_id":"user-a"`, `"occupant_owner_user_id":"user-b"`, 1)
		require.NotEqual(t, row.Result, rawMod, "fixture must replace owner ID value to exercise mismatch")
		require.NoError(t, st.GormDB().Exec("UPDATE action_proposals SET result = ? WHERE id = ?", rawMod, pid).Error)
		scOwnerLoss, _ := t08SessionCard(t, env.agent, "user-a", pid)
		require.NotNil(t, scOwnerLoss)
		olp := scOwnerLoss["params"].(map[string]any)
		_, hasOwnerName := olp["occupant_name"]
		assert.False(t, hasOwnerName, "owner mismatch must hide frozen name")

		var propCount int64
		require.NoError(t, st.GormDB().Model(&store.ActionProposal{}).Where("user_id = ?", "user-a").Count(&propCount).Error)
		assert.Equal(t, int64(1), propCount, "replays/reloads must never create new proposals")
		tRow, err := st.Trader().GetByID("trader-a-stopped")
		require.NoError(t, err)
		assert.False(t, tRow.ActiveDesire(), "replays must never start target trader")
	})
}

func TestT08A9HandoverOccupancyPriorityAndDomainCodes(t *testing.T) {
	t.Run("cross-user live occupant on handover branch returns generic ACCOUNT_BUSY not handover takeover", func(t *testing.T) {
		t08AgentDualStores(t, "hov", func(t *testing.T, dialect string, st *store.Store) {
			_ = dialect
			env := t08A9SetupEnv(t, st)
			key := "key-user-b-handover-9911"
			env.fake.SetAccount(key, 770002)
			t.Setenv("GATE_API_BASE_PATH", env.fake.URL)
			exB := &store.Exchange{
				ID: "ex-b-ho", UserID: "user-b", Name: "B HO", Type: "cex", ExchangeType: "gate",
				Enabled: true, APIKey: nofxcrypto.EncryptedString(key), SecretKey: "0123456789abcdef0123456789abcdef",
			}
			require.NoError(t, st.GormDB().Create(exB).Error)
			require.NoError(t, st.Trader().Create(&store.Trader{
				ID: "tr-b-ho-occ", UserID: "user-b", Name: "B私密占用者HO", AIModelID: "model-user-b",
				ExchangeID: exB.ID, StrategyID: "strat-b1", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
			}))
			fullB, err := st.Trader().GetFullConfig("user-b", "tr-b-ho-occ")
			require.NoError(t, err)
			atB, err := env.tm.PrepareAdoptedTrader(st, "user-b", "tr-b-ho-occ")
			require.NoError(t, err)
			authority, err := env.tm.AcquireExecutionIfFlat(context.Background(), st, fullB.Trader, atB)
			require.NoError(t, err)
			t.Cleanup(func() { _ = env.tm.RevokeAuthority(authority, "tr-b-ho-occ", "cleanup") })
			exBRead, err := st.Exchange().GetByID("user-b", exB.ID)
			require.NoError(t, err)
			env.fake.SetPositions(key, []gatefake.Position{
				{Contract: "BTC_USDT", Size: "1", EntryPrice: "50000", MarkPrice: "50000", Leverage: "5", User: 770002},
			})
			require.NoError(t, st.GormDB().Create(&store.Exchange{
				ID: "ex-a-ho-shared", UserID: "user-a", Name: "A HO shared", Type: "cex", ExchangeType: "gate",
				Enabled: true, APIKey: nofxcrypto.EncryptedString(key), SecretKey: "0123456789abcdef0123456789abcdef", AccountKey: exBRead.AccountKey,
			}).Error)
			require.NoError(t, st.Trader().Create(&store.Trader{
				ID: "tr-a-ho-target", UserID: "user-a", Name: "A启动目标", AIModelID: "model-user-a",
				ExchangeID: "ex-a-ho-shared", StrategyID: "strat-a1", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
			}))
			_, pid, _ := t08DraftStartCard(t, env.agent, context.Background(), "user-a", "zh", "tr-a-ho-target")
			rw, body := t08ConfirmHTTP(env.agent, "user-a", pid, "zh")
			require.Equal(t, http.StatusConflict, rw.Code, "body=%s", rw.Body.String())
			assert.Equal(t, "ACCOUNT_BUSY", body["code"], "cross-user live occupant on open-position branch must report occupancy, not handover takeover")
			p, ok := body["params"].(map[string]any)
			require.True(t, ok)
			t08AssertSafeParamsOnly(t, p)
			assert.NotContains(t, p, "occupant_name")
			assert.NotContains(t, rw.Body.String(), "B私密占用者HO")
			assert.NotContains(t, rw.Body.String(), "tr-b-ho-occ")
			assert.NotContains(t, rw.Body.String(), `"user-b"`)
		})
	})

	t.Run("no live occupant with open positions returns HANDOVER_REQUIRED domain 409 with failed card and structured params", func(t *testing.T) {
		t08AgentDualStores(t, "hn", func(t *testing.T, dialect string, st *store.Store) {
			_ = dialect
			env := t08A9SetupEnv(t, st)
			key := "key-flat-handover-no-holder"
			env.fake.SetAccount(key, 770003)
			env.fake.SetPositions(key, []gatefake.Position{
				{Contract: "ETH_USDT", Size: "3", EntryPrice: "3000", MarkPrice: "3000", Leverage: "5", User: 770003},
			})
			t.Setenv("GATE_API_BASE_PATH", env.fake.URL)
			require.NoError(t, st.GormDB().Create(&store.Exchange{
				ID: "ex-no-holder-ho", UserID: "user-a", Name: "No holder HO", Type: "cex", ExchangeType: "gate",
				Enabled: true, APIKey: nofxcrypto.EncryptedString(key), SecretKey: "0123456789abcdef0123456789abcdef",
			}).Error)
			require.NoError(t, st.Trader().Create(&store.Trader{
				ID: "tr-no-holder-ho", UserID: "user-a", Name: "无占用持仓目标", AIModelID: "model-user-a",
				ExchangeID: "ex-no-holder-ho", StrategyID: "strat-a1", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true,
			}))
			_, pid, _ := t08DraftStartCard(t, env.agent, context.Background(), "user-a", "zh", "tr-no-holder-ho")
			rw, body := t08ConfirmHTTP(env.agent, "user-a", pid, "zh")
			require.Equal(t, http.StatusConflict, rw.Code, "HANDOVER_REQUIRED domain status must stay 409: %s", rw.Body.String())
			assert.Equal(t, "HANDOVER_REQUIRED", body["code"])
			require.IsType(t, map[string]any{}, body["params"])
			card, ok := body["proposal"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "failed", card["status"])
			assert.Equal(t, "HANDOVER_REQUIRED", card["code"])
		})
	})
}

func TestT08A9IdempotentFailedAndDeliveryUnconfirmedCodes(t *testing.T) {
	t08AgentDualStores(t, "idem", func(t *testing.T, dialect string, st *store.Store) {
		_ = dialect
		now := time.Now().UTC().UnixMilli()
		for _, spec := range []struct{ id, ch, code string }{
			{"prop_du_t08", "telegram", "delivery_unconfirmed"},
			{"prop_busy_failed_t08", "web", "ACCOUNT_BUSY"},
		} {
			res := store.ProposalResult{
				OperationID: "op_" + spec.id, Stage: "failed", Code: spec.code, RefreshScopes: []string{"traders"},
				ProcessedAt: now,
				Payload: map[string]any{
					"code": spec.code, "error_code": spec.code,
					"error": "冻结的旧语言错误文本不应直接当 wire error_message", "error_user_safe": true,
					"account_key": strings.Repeat("e", 64), "protection_error": "raw prot",
				},
			}
			raw, err := json.Marshal(res)
			require.NoError(t, err)
			p := &store.ActionProposal{
				ID: spec.id, UserID: "user-a", Channel: spec.ch, SessionGeneration: 0,
				ObjectType: "trader", ObjectID: "tr-1", ActionKind: ProposalActionTraderStart,
				Options: `[{"key":"confirm"}]`, Status: store.ProposalStatusFailed,
				Result: string(raw), ExpiresAt: now + 300000, CreatedAt: now, UpdatedAt: now,
			}
			require.NoError(t, st.GormDB().Create(p).Error)
			t08SetProposalDisplayName(st, spec.id, "短线")
		}
		row, err := st.ActionProposal().GetForUser(context.Background(), "user-a", "prop_busy_failed_t08")
		require.NoError(t, err)
		wireCard, err := wireProposalFromStore(row)
		require.NoError(t, err)
		wm := map[string]any{}
		require.NoError(t, json.Unmarshal(mustJSON(wireCard), &wm))
		assert.Equal(t, "ACCOUNT_BUSY", wm["code"], "failed card must expose structured code")
		pm, ok := wm["params"].(map[string]any)
		require.True(t, ok)
		t08AssertSafeParamsOnly(t, pm)
		assert.NotContains(t, string(mustJSON(wm)), strings.Repeat("e", 64))
		assert.NotContains(t, string(mustJSON(wm)), "冻结的旧语言错误文本")

		rowDU, err := st.ActionProposal().GetForUser(context.Background(), "user-a", "prop_du_t08")
		require.NoError(t, err)
		wireDU, err := wireProposalFromStore(rowDU)
		require.NoError(t, err)
		wdu := map[string]any{}
		require.NoError(t, json.Unmarshal(mustJSON(wireDU), &wdu))
		assert.Equal(t, "delivery_unconfirmed", wdu["code"], "T07 delivery_unconfirmed code must be preserved on wire")
		assert.NotContains(t, string(mustJSON(wdu)), "冻结的旧语言错误文本")

		ag := New(nil, st, DefaultConfig(), slog.Default())
		res, cErr := ag.ConfirmProposal(WithProposalChannel(context.Background(), "web"), "user-a", "prop_busy_failed_t08", ProposalOptionConfirm, "", "en", int64(0))
		require.NoError(t, cErr, "repeat failed confirm must be idempotent success (err nil), got %v", cErr)
		resJSON := map[string]any{}
		require.NoError(t, json.Unmarshal(mustJSON(res), &resJSON))
		assert.Equal(t, "failed", resJSON["status"])
		assert.Equal(t, true, resJSON["already_processed"])
		assert.Equal(t, "ACCOUNT_BUSY", resJSON["code"])
		resMap, ok := resJSON["result"].(map[string]any)
		require.True(t, ok)
		assert.NotContains(t, resMap, "account_key")
		for k := range resMap {
			assert.False(t, strings.HasSuffix(k, "_error"), "no *_error raw key on result: %s", k)
		}
	})
}
