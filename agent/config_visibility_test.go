package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func newVisibilityTestEnv(t *testing.T) (*Agent, *store.Store) {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "visibility.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.AIModel().UpdateWithName("default", "default_deepseek", "DeepSeek", true, "sk-test-12345", "", "deepseek-chat", ""))
	a := New(nil, st, DefaultConfig(), slog.Default())
	return a, st
}

// AC-17: the tool never takes a key. Reusing an existing provider row keeps
// its stored credential and enabled state instead of disabling a working model.
func TestToolManageModelConfigCreateReusesExistingProviderRecord(t *testing.T) {
	a, st := newVisibilityTestEnv(t)
	require.NoError(t, st.AIModel().UpdateWithName("default", "default_qwen", "qwen1", true, "sk-old-qwen-123456", "", "qwen3-max", ""))

	resp := a.toolManageModelConfig("default", `{"action":"create","provider":"qwen","name":"Qwen","custom_model_name":"qwen3-max"}`)
	if strings.Contains(resp, `"error"`) {
		t.Fatalf("expected create to reuse existing qwen config instead of failing, got: %s", resp)
	}
	var parsed struct {
		CredentialRequired bool   `json:"credential_required"`
		CredentialRef      string `json:"credential_ref"`
	}
	require.NoError(t, json.Unmarshal([]byte(resp), &parsed))
	assert.False(t, parsed.CredentialRequired, "the reused row already has a key")
	assert.Equal(t, "model:default_qwen", parsed.CredentialRef)

	models, err := st.AIModel().List("default")
	require.NoError(t, err)
	qwenCount := 0
	for _, model := range models {
		if model != nil && model.Provider == "qwen" {
			qwenCount++
			assert.Equal(t, "default_qwen", model.ID, "the existing qwen record must be reused")
			assert.Equal(t, "Qwen", model.Name, "the reused record is renamed")
			assert.True(t, model.Enabled, "reusing a working row must not disable it")
		}
	}
	assert.Equal(t, 1, qwenCount)
}

// AC-17: a model created without a credential is persisted disabled and the
// tool points at the protected form through a safe reference.
func TestToolManageModelConfigCreateWithoutCredentialStaysDisabled(t *testing.T) {
	a, st := newVisibilityTestEnv(t)

	resp := a.toolManageModelConfig("default", `{"action":"create","provider":"qwen","name":"qwen","custom_model_name":"qwen3-max","api_key":"sk-leaked-from-model"}`)
	if strings.Contains(resp, `"error"`) {
		t.Fatalf("expected create to succeed without a credential, got: %s", resp)
	}
	assert.NotContains(t, resp, "sk-leaked-from-model", "a model-supplied key must never be stored or echoed")
	model, err := st.AIModel().Get("default", "default_qwen")
	require.NoError(t, err)
	assert.False(t, model.Enabled)
	assert.Empty(t, model.APIKey, "the model-supplied key must not be persisted")
	assert.Contains(t, resp, `"credential_required":true`)
}

func TestToolGetModelConfigsHidesIncompleteRows(t *testing.T) {
	a, st := newVisibilityTestEnv(t)
	require.NoError(t, st.AIModel().UpdateWithName("default", "default_openai", "OpenAI", false, "", "", "", ""))
	require.NoError(t, st.AIModel().UpdateWithName("default", "default_deepseek", "DeepSeek", false, "sk-test-12345", "", "deepseek-chat", ""))

	resp := a.toolGetModelConfigs("default")
	if strings.Contains(resp, `"id":"default_openai"`) {
		t.Fatalf("incomplete model should be hidden from tool query: %s", resp)
	}
	if !strings.Contains(resp, `"id":"default_deepseek"`) {
		t.Fatalf("configured model should remain visible: %s", resp)
	}
	if strings.Contains(resp, "sk-test-12345") {
		t.Fatalf("the read tool must not echo the stored key: %s", resp)
	}
}

func seedVisibilityStrategy(t *testing.T, st *store.Store, id, name string, mutate func(*store.StrategyConfig)) {
	t.Helper()
	cfg := store.GetDefaultStrategyConfig("zh")
	if mutate != nil {
		mutate(&cfg)
	}
	rawCfg, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: id, UserID: "default", Name: name, Description: "test", Config: string(rawCfg),
	}))
}

// AC-10: the card is built from a validated merge, so an out-of-range
// leverage is refused before any card or write exists.
func TestToolManageStrategyUpdateRejectsOutOfRangeLeverageBeforeSave(t *testing.T) {
	a, st := newVisibilityTestEnv(t)
	seedVisibilityStrategy(t, st, "strategy-risk-guard", "稳重策略", nil)

	resp, cards := callWriteTool(t, a, "default", 7, "zh", "manage_strategy", `{"action":"update","strategy_id":"strategy-risk-guard","config":{"risk_control":{"btc_eth_max_leverage":100,"altcoin_max_leverage":100}}}`)
	if !strings.Contains(resp, `不会按你给的原值直接保存`) {
		t.Fatalf("expected out-of-range leverage update to be rejected before save, got: %s", resp)
	}
	assert.Empty(t, cards, "a refused update must not leave a card")

	updated, err := st.Strategy().Get("default", "strategy-risk-guard")
	require.NoError(t, err)
	parsed, err := updated.ParseConfig()
	require.NoError(t, err)
	if parsed.RiskControl.BTCETHMaxLeverage != 5 || parsed.RiskControl.AltcoinMaxLeverage != 5 {
		t.Fatalf("expected stored leverage to remain unchanged at safe defaults, got btc_eth=%d alt=%d", parsed.RiskControl.BTCETHMaxLeverage, parsed.RiskControl.AltcoinMaxLeverage)
	}
}

// 助手整段更新策略时，模型给出的字段必须真实存在：MergeStrategyConfig 对不认识的键静默丢弃，
// 不拦就会回复「已更新」而实际什么都没改（min_position_size 是已删除的字段）
func TestToolManageStrategyRejectsUnknownConfigField(t *testing.T) {
	a, st := newVisibilityTestEnv(t)
	seedVisibilityStrategy(t, st, "strategy-unknown-field", "未知字段策略", nil)

	resp, cards := callWriteTool(t, a, "default", 7, "zh", "manage_strategy", `{"action":"update","strategy_id":"strategy-unknown-field","config":{"risk_control":{"position_percent":15,"min_position_size":20}}}`)
	if !strings.Contains(resp, `"error"`) || !strings.Contains(resp, "unsupported strategy config field: min_position_size") {
		t.Fatalf("expected the unknown field to be rejected, got: %s", resp)
	}
	assert.Empty(t, cards, "a refused update must not leave a card")

	updated, err := st.Strategy().Get("default", "strategy-unknown-field")
	require.NoError(t, err)
	parsed, err := updated.ParseConfig()
	require.NoError(t, err)
	if parsed.RiskControl.PositionPercent != 10 {
		t.Fatalf("a rejected update must not be applied, position_percent = %v", parsed.RiskControl.PositionPercent)
	}
}

// 助手更新一个真实存在的字段：卡片展示 10 -> 15，确认后才落库
func TestToolManageStrategyUpdatesPositionPercent(t *testing.T) {
	env := newProposalTestEnv(t)
	p := oneProposal(t, env, "manage_strategy", `{"action":"update","strategy_id":"strat-a-unused","config":{"risk_control":{"position_percent":15}},"allow_clamped_update":true}`)
	var sawPercent bool
	for _, item := range p.Diff {
		if item.Field == "ai_config.risk_control.position_percent" {
			sawPercent = true
			assert.Equal(t, "10", item.Before)
			assert.Equal(t, "15", item.After)
		}
	}
	assert.True(t, sawPercent, "the card must show the position_percent change: %+v", p.Diff)

	before, err := env.store.Strategy().Get("user-a", "strat-a-unused")
	require.NoError(t, err)
	beforeCfg, err := before.ParseConfig()
	require.NoError(t, err)
	assert.Equal(t, float64(10), beforeCfg.RiskControl.PositionPercent, "nothing is written before confirm")

	_, err = env.agent.ConfirmProposal(context.Background(), "user-a", p.ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	updated, err := env.store.Strategy().Get("user-a", "strat-a-unused")
	require.NoError(t, err)
	parsed, err := updated.ParseConfig()
	require.NoError(t, err)
	assert.Equal(t, float64(15), parsed.RiskControl.PositionPercent)
}

// 库里存量的 config 可能带着已删除的字段；助手看到的配置必须与 API 同口径（经结构体序列化），
// 不认识的键不进入模型证据
func TestToolGetStrategiesDropsUnknownConfigKeys(t *testing.T) {
	a, st := newVisibilityTestEnv(t)
	seedVisibilityStrategy(t, st, "strategy-stale-key", "存量键策略", func(cfg *store.StrategyConfig) {
		cfg.RiskControl.PositionPercent = 12
	})
	var withStale map[string]any
	row, err := st.Strategy().Get("default", "strategy-stale-key")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(row.Config), &withStale))
	risk := withStale["ai_config"].(map[string]any)["risk_control"].(map[string]any)
	risk["min_position_size"] = 12
	rawWithStale, err := json.Marshal(withStale)
	require.NoError(t, err)
	row.Config = string(rawWithStale)
	_, err = st.Strategy().SaveVersion(row, row.Version)
	require.NoError(t, err)

	resp := a.toolGetStrategies("default")
	if strings.Contains(resp, "min_position_size") {
		t.Fatalf("stale config keys must not reach the model, got: %s", resp)
	}
	if !strings.Contains(resp, `"position_percent":12`) {
		t.Fatalf("known config keys must still be returned, got: %s", resp)
	}
}

func TestManageTraderSchemaHidesShowInCompetition(t *testing.T) {
	if _, ok := traderConfigFieldsSchema()["show_in_competition"]; ok {
		t.Fatalf("traderConfigFieldsSchema must not expose show_in_competition")
	}
	for _, tool := range buildAgentTools() {
		if tool.Function.Name != "manage_trader" {
			continue
		}
		props, _ := tool.Function.Parameters["properties"].(map[string]any)
		if _, ok := props["show_in_competition"]; ok {
			t.Fatalf("manage_trader tool schema must not expose show_in_competition")
		}
		if strings.Contains(strings.ToLower(tool.Function.Description), "competition") {
			t.Fatalf("manage_trader description must not mention competition: %s", tool.Function.Description)
		}
	}
}

func TestToolUpdateTraderRejectsRenameOutsideManualPanel(t *testing.T) {
	env := newProposalTestEnv(t)
	raw := env.agent.handleToolCall(context.Background(), "user-a", 101, "zh", toolCall("call_rename", "manage_trader",
		`{"action":"update","trader_id":"trader-a-stopped","name":"新名字"}`))
	if !strings.Contains(raw, "trader rename is not supported here") {
		t.Fatalf("expected rename rejection, got: %s", raw)
	}
	_, pending := env.agent.ensureProposals().LatestPendingForUser(context.Background(), "user-a", "web", 0)
	assert.False(t, pending, "a rejected rename must not leave a card")
}

// AC-10/AC-17: the trader card and its result expose bindings and defaults,
// never the legacy tuning fields. The initial balance is auto-read when the
// card is built; the model-supplied value is never used.
func TestTraderCreateCardAndResultHideLegacyTuningFields(t *testing.T) {
	env := newProposalTestEnv(t)
	originalFetcher := traderInitialBalanceFetcher
	traderInitialBalanceFetcher = func(exchangeCfg *store.Exchange, userID string) (float64, error) {
		if exchangeCfg == nil || exchangeCfg.ID != "ex-user-a" {
			t.Fatalf("unexpected exchange config passed to balance fetcher: %#v", exchangeCfg)
		}
		if userID != "user-a" {
			t.Fatalf("unexpected user id %q", userID)
		}
		return 4321.25, nil
	}
	t.Cleanup(func() { traderInitialBalanceFetcher = originalFetcher })

	proposals, _, _ := runScriptedToolTurn(t, env.agent, context.Background(), "user-a", 101, "zh",
		"manage_trader", `{"action":"create","name":"奶茶","ai_model_id":"model-user-a","exchange_id":"ex-user-a","strategy_id":"strat-a1","initial_balance":999}`)
	require.Len(t, proposals, 1)
	cardJSON := marshalProposalJSON(proposals[0].Diff, nil)
	for _, blocked := range []string{"btc_eth_leverage", "altcoin_leverage", "trading_symbols", "custom_prompt", "system_prompt_template", "show_in_competition"} {
		if strings.Contains(cardJSON, blocked) {
			t.Fatalf("expected trader card to hide legacy tuning field %q, got: %s", blocked, cardJSON)
		}
	}

	res, err := env.agent.ConfirmProposal(context.Background(), "user-a", proposals[0].ProposalID, ProposalOptionConfirm, "", "zh")
	require.NoError(t, err)
	resultJSON, err := json.Marshal(res.Result)
	require.NoError(t, err)
	for _, blocked := range []string{"btc_eth_leverage", "altcoin_leverage", "trading_symbols", "custom_prompt", "system_prompt_template", "show_in_competition"} {
		if strings.Contains(string(resultJSON), blocked) {
			t.Fatalf("expected trader result to hide legacy tuning field %q, got: %s", blocked, resultJSON)
		}
	}

	traders, err := env.store.Trader().List("user-a")
	require.NoError(t, err)
	var created *store.Trader
	for _, tr := range traders {
		if tr.Name == "奶茶" {
			created = tr
		}
	}
	require.NotNil(t, created)
	assert.Equal(t, 4321.25, created.InitialBalance, "initial balance must be auto-read from the exchange")
}

func TestProposalBuilderSameSecondTraderIDNoCollision(t *testing.T) {
	env := newProposalTestEnv(t)
	origFetcher := traderInitialBalanceFetcher
	traderInitialBalanceFetcher = func(*store.Exchange, string) (float64, error) { return 500, nil }
	t.Cleanup(func() { traderInitialBalanceFetcher = origFetcher })

	ctx := context.Background()
	args1 := `{"action":"create","name":"SameSec1","ai_model_id":"model-user-a","exchange_id":"ex-user-a","strategy_id":"strat-a-unused","scan_interval_minutes":5}`
	args2 := `{"action":"create","name":"SameSec2","ai_model_id":"model-user-a","exchange_id":"ex-user-a","strategy_id":"strat-a-unused","scan_interval_minutes":5}`

	// Start right after a second boundary so both proposals execute inside the same Unix second.
	now := time.Now()
	time.Sleep(time.Until(now.Truncate(time.Second).Add(time.Second + 20*time.Millisecond)))
	secBefore := time.Now().Unix()
	p1, _, _ := runScriptedToolTurn(t, env.agent, ctx, "user-a", 1, "zh", "manage_trader", args1)
	p2, _, _ := runScriptedToolTurn(t, env.agent, ctx, "user-a", 1, "zh", "manage_trader", args2)
	secAfter := time.Now().Unix()
	require.Equal(t, secBefore, secAfter, "test setup must build both proposals in the same Unix second")
	require.Len(t, p1, 1)
	require.Len(t, p2, 1)

	row1, err := env.store.ActionProposal().GetForUser(ctx, "user-a", p1[0].ProposalID)
	require.NoError(t, err)
	row2, err := env.store.ActionProposal().GetForUser(ctx, "user-a", p2[0].ProposalID)
	require.NoError(t, err)
	var a1, a2 proposalTraderCreateArgs
	require.NoError(t, json.Unmarshal([]byte(row1.ArgsJSON), &a1))
	require.NoError(t, json.Unmarshal([]byte(row2.ArgsJSON), &a2))
	require.NotEmpty(t, a1.TraderID)
	require.NotEmpty(t, a2.TraderID)
	assert.NotEqual(t, a1.TraderID, a2.TraderID, "two trader create proposals in the same second must get distinct trader IDs")

	_, err1 := env.agent.ConfirmProposal(ctx, "user-a", p1[0].ProposalID, "confirm", "", "zh")
	_, err2 := env.agent.ConfirmProposal(ctx, "user-a", p2[0].ProposalID, "confirm", "", "zh")
	require.NoError(t, err1)
	require.NoError(t, err2)
}
