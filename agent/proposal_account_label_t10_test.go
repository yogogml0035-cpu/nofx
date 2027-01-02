package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

func t10r2SetupDupAccounts(t *testing.T, st *store.Store) {
	t.Helper()
	for _, ex := range []*store.Exchange{
		{
			ID: "11111111-aaaa-4bbb-8ccc-000000000001", UserID: "user-a", Name: "Gate", AccountName: "账户甲",
			Type: "cex", ExchangeType: "gate", Enabled: true, Testnet: false,
			APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
			AccountKey: "acctkeysecret000111222333444555666",
		},
		{
			ID: "22222222-aaaa-4bbb-8ccc-000000000002", UserID: "user-a", Name: "Gate", AccountName: "账户乙",
			Type: "cex", ExchangeType: "gate", Enabled: true, Testnet: true,
			APIKey: "0123456789abcdef0123456789abcdef", SecretKey: "0123456789abcdef0123456789abcdef",
			AccountKey: "acctkeysecret999888777666555444",
		},
	} {
		require.NoError(t, st.GormDB().Create(ex).Error)
	}
	cfg := store.GetDefaultStrategyConfig("zh")
	cfg.CoinSource.StaticCoins = []string{"BTCUSDT"}
	cfg.Indicators.Klines.SelectedTimeframes = []string{"5m", "15m"}
	cfg.Indicators.Klines.PrimaryTimeframe = "5m"
	cfg.Indicators.Klines.PrimaryCount = 20
	cfg.RiskControl.BTCETHMaxLeverage = 5
	cfg.RiskControl.PositionPercent = 10
	cfgJSON, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, st.Strategy().Create(&store.Strategy{
		ID: "strat-t10-r2-dup", UserID: "user-a", Name: "同名共用策略", Config: string(cfgJSON),
	}))
	for _, tr := range []*store.Trader{
		{ID: "tr-t10-r2-alpha", UserID: "user-a", Name: "同名交易员", AIModelID: "model-user-a", ExchangeID: "11111111-aaaa-4bbb-8ccc-000000000001", StrategyID: "strat-t10-r2-dup", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true},
		{ID: "tr-t10-r2-beta", UserID: "user-a", Name: "同名交易员", AIModelID: "model-user-a", ExchangeID: "22222222-aaaa-4bbb-8ccc-000000000002", StrategyID: "strat-t10-r2-dup", InitialBalance: 1000, ScanIntervalMinutes: 5, IsRunning: false, IsCrossMargin: true},
	} {
		require.NoError(t, st.Trader().Create(tr))
	}
}

func t10r2MarshalWireMap(t *testing.T, card ActionProposal) (map[string]any, string) {
	t.Helper()
	raw, err := json.Marshal(card)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	return m, string(raw)
}

func t10r2AccountContextsFromMap(t *testing.T, wire map[string]any) map[string]any {
	t.Helper()
	rawAC, ok := wire["account_contexts"]
	require.True(t, ok, "wire card must include account_contexts, got %v", wire)
	ac, ok := rawAC.(map[string]any)
	require.True(t, ok, "account_contexts must be an object, got %T", rawAC)
	return ac
}

func TestT10R2ProjectProposalWireAccountContextsSameNameStart(t *testing.T) {
	env := newProposalTestEnv(t)
	st := env.store
	t10r2SetupDupAccounts(t, st)
	ctx := context.Background()

	start1 := oneProposal(t, env, "manage_trader", `{"action":"start","trader_id":"tr-t10-r2-alpha"}`)
	start2 := oneProposal(t, env, "manage_trader", `{"action":"start","trader_id":"tr-t10-r2-beta"}`)

	// Real SSE emission path from the tool turn already carries account_contexts.
	s1SSEMap, _ := t10r2MarshalWireMap(t, start1)
	s2SSEMap, _ := t10r2MarshalWireMap(t, start2)
	s1SSEAC := t10r2AccountContextsFromMap(t, s1SSEMap)
	s2SSEAC := t10r2AccountContextsFromMap(t, s2SSEMap)
	require.Contains(t, s1SSEAC, "tr-t10-r2-alpha")
	require.Contains(t, s2SSEAC, "tr-t10-r2-beta")
	assert.NotEqual(t, s1SSEAC["tr-t10-r2-alpha"], s2SSEAC["tr-t10-r2-beta"])

	row1, err := st.ActionProposal().GetForUser(ctx, "user-a", start1.ProposalID)
	require.NoError(t, err)
	origAffectedSet := row1.AffectedSet
	card1, err := ProjectProposalWire(st, row1, "user-a")
	require.NoError(t, err)
	w1, w1Raw := t10r2MarshalWireMap(t, card1)
	assert.Equal(t, "同名交易员", w1["target_name"])
	assert.Equal(t, start1.TargetName, card1.TargetName)
	ac1 := t10r2AccountContextsFromMap(t, w1)
	entry1, ok := ac1["tr-t10-r2-alpha"].(map[string]any)
	require.True(t, ok, "expected candidate trader entry in %v", ac1)
	assert.Equal(t, "Gate（账户甲）", entry1["account_label"])
	assert.NotEqual(t, true, entry1["testnet"])
	assert.Len(t, ac1, 1)

	for _, forbidden := range []string{"11111111-aaaa-4bbb-8ccc-000000000001", "ex-t10-r2-alpha-id", "0123456789abcdef", "acctkeysecret", "SecretKey", "APIKey"} {
		assert.NotContains(t, w1Raw, forbidden, "wire card leaked sensitive/internal value %s", forbidden)
	}

	// AffectedSet persistence and affected_traders shape are byte-identical to pre-change projection.
	marshaledAffected, err := json.Marshal(card1.AffectedTraders)
	require.NoError(t, err)
	assert.Equal(t, origAffectedSet, string(marshaledAffected))
	assert.NotContains(t, origAffectedSet, "account_label")
	assert.NotContains(t, origAffectedSet, "account_contexts")
	rowAfter, err := st.ActionProposal().GetForUser(ctx, "user-a", start1.ProposalID)
	require.NoError(t, err)
	assert.Equal(t, origAffectedSet, rowAfter.AffectedSet)

	row2, err := st.ActionProposal().GetForUser(ctx, "user-a", start2.ProposalID)
	require.NoError(t, err)
	card2, err := ProjectProposalWire(st, row2, "user-a")
	require.NoError(t, err)
	w2, _ := t10r2MarshalWireMap(t, card2)
	ac2 := t10r2AccountContextsFromMap(t, w2)
	entry2, ok := ac2["tr-t10-r2-beta"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "Gate（账户乙）", entry2["account_label"])
	assert.Equal(t, true, entry2["testnet"])
}

func TestT10R2ProjectProposalWireAccountContextsOwnershipAndNilStore(t *testing.T) {
	env := newProposalTestEnv(t)
	st := env.store
	t10r2SetupDupAccounts(t, st)
	ctx := context.Background()
	start1 := oneProposal(t, env, "manage_trader", `{"action":"start","trader_id":"tr-t10-r2-alpha"}`)
	row1, err := st.ActionProposal().GetForUser(ctx, "user-a", start1.ProposalID)
	require.NoError(t, err)

	// Even with empty AffectedSet, ObjectID of a trader card is enriched.
	emptyAffRow := *row1
	emptyAffRow.AffectedSet = "[]"
	emptyAffCard, err := ProjectProposalWire(st, &emptyAffRow, "user-a")
	require.NoError(t, err)
	emptyAffWire, _ := t10r2MarshalWireMap(t, emptyAffCard)
	emptyAffAC := t10r2AccountContextsFromMap(t, emptyAffWire)
	require.Contains(t, emptyAffAC, "tr-t10-r2-alpha")

	// Cross-user viewers never receive account labels.
	for _, viewer := range []string{"user-b", "other-user"} {
		crossCard, err := ProjectProposalWire(st, row1, viewer)
		require.NoError(t, err)
		_, raw := t10r2MarshalWireMap(t, crossCard)
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &m))
		_, has := m["account_contexts"]
		assert.False(t, has, "cross-user viewer %s must not receive account_contexts", viewer)
		assert.NotContains(t, raw, "账户甲")
		assert.NotContains(t, raw, "Gate（账户甲）")
	}

	// Candidate trader belonging to another user than the proposal owner is never enriched.
	foreignObjRow := *row1
	foreignObjRow.ObjectType = "trader"
	foreignObjRow.ObjectID = "trader-b1"
	foreignObjRow.AffectedSet = "[]"
	foreignObjCard, err := ProjectProposalWire(st, &foreignObjRow, "user-a")
	require.NoError(t, err)
	foreignWire, foreignRaw := t10r2MarshalWireMap(t, foreignObjCard)
	if rawAC, has := foreignWire["account_contexts"]; has {
		assert.NotContains(t, rawAC, "trader-b1")
	}
	assert.NotContains(t, foreignRaw, "Gate user-b")

	// Nil store leaves account_contexts omitted entirely.
	for _, viewer := range []string{"", "user-a"} {
		nilStoreCard, err := ProjectProposalWire(nil, row1, viewer)
		require.NoError(t, err)
		wire, raw := t10r2MarshalWireMap(t, nilStoreCard)
		_, has := wire["account_contexts"]
		assert.False(t, has, "nil store must omit account_contexts")
		assert.NotContains(t, raw, "account_contexts")
	}
}

func TestT10R2StrategyUpdateConfirmWithWireAccountContextsNoStale(t *testing.T) {
	env := newProposalTestEnv(t)
	st := env.store
	t10r2SetupDupAccounts(t, st)
	ctx := context.Background()

	shared1 := oneProposal(t, env, "manage_strategy", `{"action":"update","strategy_id":"strat-t10-r2-dup","config":{"risk_control":{"btc_eth_max_leverage":7}}}`)
	row1, err := st.ActionProposal().GetForUser(ctx, "user-a", shared1.ProposalID)
	require.NoError(t, err)
	origAffectedSet := row1.AffectedSet
	card1, err := ProjectProposalWire(st, row1, "user-a")
	require.NoError(t, err)
	w1, _ := t10r2MarshalWireMap(t, card1)
	ac1 := t10r2AccountContextsFromMap(t, w1)
	require.Len(t, ac1, 2)
	require.Contains(t, ac1, "tr-t10-r2-alpha")
	require.Contains(t, ac1, "tr-t10-r2-beta")
	assert.NotContains(t, row1.AffectedSet, "account_label")

	// apply_shared Confirm consumes ProjectProposalWire card -> prevalidateStrategyUpdate must not false-stale.
	res1, err := env.agent.ConfirmProposal(ctx, "user-a", shared1.ProposalID, ProposalOptionApplyShared, "", "zh")
	require.NoError(t, err)
	assert.False(t, errors.Is(err, ErrProposalStale))
	assert.Equal(t, ProposalStatusConfirmed, res1.Status)
	assert.Equal(t, "saved", res1.Stage)

	row1Post, err := st.ActionProposal().GetForUser(ctx, "user-a", shared1.ProposalID)
	require.NoError(t, err)
	assert.Equal(t, origAffectedSet, row1Post.AffectedSet)
	assert.NotContains(t, row1Post.AffectedSet, "account_label")

	// fork_for_trader Confirm also passes prevalidate with account contexts present.
	shared2 := oneProposal(t, env, "manage_strategy", `{"action":"update","strategy_id":"strat-t10-r2-dup","config":{"risk_control":{"btc_eth_max_leverage":9}}}`)
	row2, err := st.ActionProposal().GetForUser(ctx, "user-a", shared2.ProposalID)
	require.NoError(t, err)
	origAffectedSet2 := row2.AffectedSet
	res2, err := env.agent.ConfirmProposal(ctx, "user-a", shared2.ProposalID, ProposalOptionForkForTrader, "tr-t10-r2-beta", "zh")
	require.NoError(t, err)
	assert.False(t, errors.Is(err, ErrProposalStale))
	assert.Equal(t, ProposalStatusConfirmed, res2.Status)
	assert.Equal(t, "forked", res2.Stage)
	trBeta, err := st.Trader().GetByID("tr-t10-r2-beta")
	require.NoError(t, err)
	assert.NotEqual(t, "strat-t10-r2-dup", trBeta.StrategyID)
	trAlpha, err := st.Trader().GetByID("tr-t10-r2-alpha")
	require.NoError(t, err)
	assert.Equal(t, "strat-t10-r2-dup", trAlpha.StrategyID)
	row2Post, err := st.ActionProposal().GetForUser(ctx, "user-a", shared2.ProposalID)
	require.NoError(t, err)
	assert.Equal(t, origAffectedSet2, row2Post.AffectedSet)
	assert.NotContains(t, row2Post.AffectedSet, "account_label")
}
