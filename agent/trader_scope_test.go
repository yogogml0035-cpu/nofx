package agent

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func TestGetDecisionsToolReturnsRecentTraderDecisionEvidence(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "decision-evidence.db")
	st, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	a := New(nil, st, DefaultConfig(), slog.Default())
	traderCfg := &store.Trader{
		ID:                  "trader-alpha",
		UserID:              "default",
		Name:                "alpha",
		AIModelID:           "model-1",
		ExchangeID:          "exchange-1",
		InitialBalance:      6.21,
		ScanIntervalMinutes: 3,
		IsRunning:           true,
	}
	if err := st.Trader().Create(traderCfg); err != nil {
		t.Fatalf("seed trader: %v", err)
	}
	if err := st.Decision().LogDecision(&store.DecisionRecord{
		TraderID:            traderCfg.ID,
		CycleNumber:         150,
		Timestamp:           time.Now().Add(-3 * time.Minute),
		Success:             true,
		AIRequestDurationMs: 12095,
		CandidateCoins:      []string{"BTCUSDT"},
		ExecutionLog:        []string{"AI call duration: 12095 ms", "✓ BTCUSDT wait succeeded"},
		Decisions: []store.DecisionAction{{
			Symbol:  "BTCUSDT",
			Action:  "wait",
			Success: true,
		}},
	}); err != nil {
		t.Fatalf("seed wait decision: %v", err)
	}
	if err := st.Decision().LogDecision(&store.DecisionRecord{
		TraderID:            traderCfg.ID,
		CycleNumber:         151,
		Timestamp:           time.Now(),
		Success:             false,
		ErrorMessage:        "Failed to execute open_short: open skipped for BTC_USDT: 不足一个最小步长 (notional 5.2000 USDT, price 59635.2, size step 1)",
		AIRequestDurationMs: 25878,
		CandidateCoins:      []string{"BTCUSDT"},
		ExecutionLog:        []string{"AI call duration: 25878 ms"},
		DecisionJSON:        `[{"symbol":"BTCUSDT","action":"open_short","leverage":5,"stop_loss":99000,"take_profit":95000,"confidence":80}]`,
	}); err != nil {
		t.Fatalf("seed rejected decision: %v", err)
	}

	raw := a.toolGetDecisions("default", `{"trader_name":"alpha","limit":2}`)
	for _, want := range []string{"alpha", "BTCUSDT", "wait", "wait succeeded", "不足一个最小步长", "5.2000 USDT"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("expected decision evidence %q in tool response, got: %s", want, raw)
		}
	}
}

func TestStrategyConfigSchemaOnlyExposesEditorCoinSourceFields(t *testing.T) {
	schema := strategyConfigSchema()
	properties := schema["properties"].(map[string]any)
	aiConfig := properties["ai_config"].(map[string]any)
	aiProperties := aiConfig["properties"].(map[string]any)
	coinSource := aiProperties["coin_source"].(map[string]any)
	coinProperties := coinSource["properties"].(map[string]any)
	if len(coinProperties) != 2 {
		t.Fatalf("coin source schema must expose exactly static_coins/excluded_coins, got: %+v", coinProperties)
	}
	if _, ok := coinProperties["static_coins"]; !ok {
		t.Fatalf("expected static_coins in coin source schema: %+v", coinProperties)
	}
	if _, ok := coinProperties["excluded_coins"]; !ok {
		t.Fatalf("expected excluded_coins in coin source schema: %+v", coinProperties)
	}
}

// System enforced fields stay read-only on every path: the tool refuses them
// before a card exists, while position_percent remains editable through a card.
func TestSystemEnforcedStrategyFieldsAreRejectedByTheTool(t *testing.T) {
	env := newProposalTestEnv(t)
	for _, field := range []string{"max_positions", "max_margin_usage"} {
		raw := env.agent.handleToolCall(context.Background(), "user-a", 101, "zh", toolCall("call_locked", "manage_strategy",
			`{"action":"update","strategy_id":"strat-a-unused","config":{"risk_control":{"`+field+`":3}}}`))
		assert.Contains(t, raw, "System enforced", field)
	}
	_, pending := env.agent.ensureProposals().LatestPendingForUser(context.Background(), "user-a", "web", 0)
	assert.False(t, pending, "a refused edit must not leave a card")

	p := oneProposal(t, env, "manage_strategy", `{"action":"update","strategy_id":"strat-a-unused","config":{"risk_control":{"position_percent":15}}}`)
	assert.Equal(t, ProposalActionStrategyUpdate, p.ActionKind)
}

// AC-10: a running trader cannot be deleted; the refusal happens before any
// card exists and the trader is untouched.
func TestToolDeleteTraderRejectsRunningTrader(t *testing.T) {
	env := newProposalTestEnv(t)
	raw := env.agent.handleToolCall(context.Background(), "user-a", 101, "zh", toolCall("call_del", "manage_trader",
		`{"action":"delete","trader_id":"trader-a-running"}`))
	if !strings.Contains(raw, "stop it before deleting") {
		t.Fatalf("expected running trader delete to be rejected, got: %s", raw)
	}
	_, pending := env.agent.ensureProposals().LatestPendingForUser(context.Background(), "user-a", "web", 0)
	assert.False(t, pending)
	tr, err := env.store.Trader().GetByID("trader-a-running")
	require.NoError(t, err)
	assert.True(t, tr.Running(), "the running trader must remain")
}
