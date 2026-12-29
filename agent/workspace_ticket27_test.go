package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/manager"
	"nofx/store"
)

func agentTicket27SeedFill(
	t *testing.T,
	st *store.Store,
	accountKey, exchangeID, traderID, tradeID, orderID, symbol, action string,
	qty, price float64,
	execMs int64,
) {
	t.Helper()
	side := "SELL"
	if action == "open_long" || action == "close_short" {
		side = "BUY"
	}
	order := &store.TraderOrder{
		TraderID: traderID, ExchangeID: exchangeID, ExchangeType: "gate",
		ExchangeOrderID: orderID, Symbol: symbol, Side: side, Type: "MARKET",
		OrderAction: action, Status: "FILLED", Quantity: qty, Price: price,
		AccountKey: accountKey, CreatedAt: execMs, UpdatedAt: execMs,
		FilledAt: execMs, ExecTimeNs: execMs * int64(time.Millisecond),
	}
	require.NoError(t, st.GormDB().Create(order).Error)
	fill := &store.TraderFill{
		TraderID: traderID, ExchangeID: exchangeID, ExchangeType: "gate",
		OrderID: order.ID, ExchangeOrderID: orderID, ExchangeTradeID: tradeID,
		Symbol: symbol, Side: side, Price: price, Quantity: qty, QuoteQuantity: price * qty,
		CommissionAsset: "USDT", CreatedAt: execMs, AccountKey: accountKey,
		LegCount: 1, RawPrice: fmt.Sprintf("%.12g", price), RawQuantity: fmt.Sprintf("%.12g", qty),
		RawFee: "0", FeeSign: 1, ExecTimeNs: execMs * int64(time.Millisecond),
	}
	require.NoError(t, st.GormDB().Create(fill).Error)
	require.NoError(t, st.GormDB().Create(&store.TraderFillLeg{
		FillID: fill.ID, ExchangeID: exchangeID, ExchangeTradeID: tradeID,
		LegIndex: 0, Action: action, Quantity: qty, RawQuantity: fill.RawQuantity,
		Price: price, RawPrice: fill.RawPrice, Fee: 0, RawFee: "0", CreatedAt: execMs,
	}).Error)
}

func agentTicket27SeedClosedTrade(
	t *testing.T,
	st *store.Store,
	accountKey, exchangeID, traderID, prefix string,
	openPrice, closePrice float64,
	startMs int64,
) {
	t.Helper()
	lc, err := st.PositionManagement().ObservePosition(
		accountKey, "BTCUSDT", "LONG", 1, openPrice, openPrice, startMs,
		store.LifecycleOriginSelf, startMs, startMs,
	)
	require.NoError(t, err)
	require.NoError(t, st.PositionManagement().OpenPeriod(&store.PositionManagementPeriod{
		LifecycleID: lc.ID, AccountKey: accountKey, TraderID: traderID, UserID: "user-a",
		StartedAt: startMs, Origin: store.PeriodStartTakeover, Authorization: "manage",
		MarkPrice: openPrice, MarkTime: startMs, MarkQuantity: 1,
		MarkSource: store.ContributionMarkSourceExchangePositions,
	}))
	agentTicket27SeedFill(t, st, accountKey, exchangeID, traderID,
		prefix+"-open", prefix+"-order-open", "BTCUSDT", "open_long", 1, openPrice, startMs)
	agentTicket27SeedFill(t, st, accountKey, exchangeID, traderID,
		prefix+"-close", prefix+"-order-close", "BTCUSDT", "close_long", 1, closePrice, startMs+1000)
	_, err = st.PositionManagement().CloseMissingLifecycles(accountKey, map[string]bool{}, startMs+1000, store.PositionStatusClosed)
	require.NoError(t, err)
}

func TestWorkspaceTicket27AC12AssistantSummaryUsesSameCutoffAndRevision(t *testing.T) {
	st := newWorkspaceTestStore(t)
	to := time.Now().UTC().Truncate(time.Millisecond)
	from := to.Add(-168 * time.Hour)
	start := to.Add(-2 * time.Hour).UnixMilli()
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-assistant", UserID: "user-a", Name: "Gate Assistant", AccountName: "main",
		Type: "cex", ExchangeType: "gate", Enabled: true, APIKey: "k", SecretKey: "s",
		AccountKey: "acct-assistant",
	}).Error)
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-assistant", UserID: "user-a", Name: "Assistant Trader",
		AIModelID: "model-a", ExchangeID: "ex-assistant", StrategyID: "strat-a",
		InitialBalance: 100, ScanIntervalMinutes: 3,
	}))
	agentTicket27SeedClosedTrade(t, st, "acct-assistant", "ex-assistant", "trader-assistant", "assistant-first", 100, 105, start)

	tm := manager.NewTraderManager()
	a := New(tm, st, DefaultConfig(), slog.Default())
	client := &scriptedAIClient{}
	a.SetAIClient(client)
	callSummary := func(args string) string {
		return a.handleToolCall(context.Background(), "user-a", 1, "zh",
			toolCall("summary-"+args, "get_workspace_summary", args))
	}
	baseArgs := fmt.Sprintf(`{"hours":168,"to":%q}`, to.Format(time.RFC3339Nano))
	raw := callSummary(baseArgs)
	var first map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &first), "raw=%s", raw)
	require.Contains(t, first, "revision")
	assert.Equal(t, to.Format(time.RFC3339Nano), first["to"])
	revision := int64(first["revision"].(float64))
	assert.Positive(t, revision)

	explicitArgs := fmt.Sprintf(
		`{"from":%q,"to":%q,"revision":%d}`,
		from.Format(time.RFC3339Nano), to.Format(time.RFC3339Nano), revision,
	)
	raw = callSummary(explicitArgs)
	var same map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &same), "raw=%s", raw)
	assert.Equal(t, from.Format(time.RFC3339Nano), same["from"])
	assert.Equal(t, to.Format(time.RFC3339Nano), same["to"])
	assert.Equal(t, float64(revision), same["revision"])
	assert.Contains(t, raw, `"net":"5"`)

	// A late fact in the same cutoff bumps the account revision. The old
	// revision is rejected with the new revision instead of returning a mix.
	agentTicket27SeedClosedTrade(t, st, "acct-assistant", "ex-assistant", "trader-assistant", "assistant-second",
		101, 103, to.Add(-time.Hour).UnixMilli())
	staleArgs := fmt.Sprintf(
		`{"from":%q,"to":%q,"revision":%d}`,
		from.Format(time.RFC3339Nano), to.Format(time.RFC3339Nano), revision,
	)
	raw = callSummary(staleArgs)
	var stale map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &stale), "raw=%s", raw)
	assert.Equal(t, "WORKSPACE_REVISION_STALE", stale["code"])
	assert.Greater(t, stale["revision"].(float64), float64(revision))
	assert.Equal(t, 0, client.fullCalls, "workspace summary tool must not invoke a model")
}

func TestWorkspaceTicket27AC15And19EvidenceToolReadOnlyScopedAndNoModelCall(t *testing.T) {
	st := newWorkspaceTestStore(t)
	to := time.Now().UTC().Truncate(time.Millisecond)
	from := to.Add(-24 * time.Hour)
	eventMs := to.Add(-time.Hour).UnixMilli()

	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-owner", UserID: "user-a", Name: "Gate Owner", AccountName: "main",
		Type: "cex", ExchangeType: "gate", Enabled: true, APIKey: "k", SecretKey: "s",
		AccountKey: "acct-owner",
	}).Error)
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-owner", UserID: "user-a", Name: "Owner Trader",
		AIModelID: "model-a", ExchangeID: "ex-owner", StrategyID: "strat-a",
		InitialBalance: 100, ScanIntervalMinutes: 3,
	}))
	require.NoError(t, st.GormDB().Create(&store.Exchange{
		ID: "ex-other", UserID: "user-b", Name: "Gate Other", AccountName: "main",
		Type: "cex", ExchangeType: "gate", Enabled: true, APIKey: "k", SecretKey: "s",
		AccountKey: "acct-other",
	}).Error)
	require.NoError(t, st.Trader().Create(&store.Trader{
		ID: "trader-other", UserID: "user-b", Name: "Other Trader",
		AIModelID: "model-b", ExchangeID: "ex-other", StrategyID: "strat-b",
		InitialBalance: 100, ScanIntervalMinutes: 3,
	}))

	agentTicket27SeedFill(t, st, "acct-owner", "ex-owner", "trader-owner",
		"evidence-trade", "evidence-order", "DOGEUSDT", "open_long", 1, 0.05, eventMs)
	agentTicket27SeedFill(t, st, "acct-other", "ex-other", "trader-other",
		"other-trade", "other-order", "DOGEUSDT", "open_long", 1, 0.06, eventMs)
	fundingRow := &store.FundingEntry{
		ExchangeID: "ex-owner", AccountKey: "acct-owner", Currency: "USDT",
		FlowID: "owner-partial", Contract: "DOGE_USDT", RawAmount: "", Amount: 0,
		Sign: 0, TimeMs: eventMs, TimeNs: eventMs * int64(time.Millisecond),
		AmountKnown: false, Completeness: store.FundingCompletenessPartial,
		Source: store.FundingSourceLedger,
	}
	require.NoError(t, st.GormDB().Create(fundingRow).Error)
	require.NoError(t, st.GormDB().Model(&store.FundingEntry{}).
		Where("id = ?", fundingRow.ID).Update("amount_known", false).Error)
	unavailableFunding := &store.FundingEntry{
		ExchangeID: "ex-owner", AccountKey: "acct-owner", Currency: "USDT",
		FlowID: "owner-unavailable", Contract: "DOGE_USDT", RawAmount: "", Amount: 0,
		Sign: 0, TimeMs: eventMs + 1, TimeNs: (eventMs + 1) * int64(time.Millisecond),
		AmountKnown: false, Completeness: store.FundingCompletenessUnavailable,
		Source: store.FundingSourceLedger,
	}
	require.NoError(t, st.GormDB().Create(unavailableFunding).Error)
	require.NoError(t, st.GormDB().Model(&store.FundingEntry{}).
		Where("id = ?", unavailableFunding.ID).Update("amount_known", false).Error)
	require.NoError(t, st.GormDB().Create(&store.TraderPosition{
		TraderID: "trader-owner", ExchangeID: "ex-owner", ExchangeType: "gate",
		Symbol: "DOGEUSDT", Side: "LONG", Status: store.PositionStatusClosed,
		EntryTime: eventMs - 1000, ExitTime: eventMs + 1000,
		EntryPrice: 0.05, ExitPrice: 0.06, EntryQuantity: 1, Quantity: 0,
		StopOrderID: "stop-owner", StopOrderSource: "exchange_trigger",
		ExitOrderID: "evidence-order",
	}).Error)
	// An upper-bound event is excluded by the half-open query.
	require.NoError(t, st.GormDB().Create(&store.TraderOrder{
		TraderID: "trader-owner", ExchangeID: "ex-owner", ExchangeType: "gate",
		ExchangeOrderID: "upper-bound", Symbol: "DOGEUSDT", Side: "BUY",
		Type: "MARKET", Status: "FILLED", Quantity: 1, Price: 0.05,
		AccountKey: "acct-owner", CreatedAt: to.UnixMilli(),
		ExecTimeNs: to.UnixMilli() * int64(time.Millisecond),
	}).Error)

	tm := manager.NewTraderManager()
	a := New(tm, st, DefaultConfig(), slog.Default())
	client := &scriptedAIClient{}
	a.SetAIClient(client)
	assert.Contains(t, toolNamesForTest(agentTools()), "query_trader_evidence")

	summaryRaw := a.handleToolCall(context.Background(), "user-a", 1, "zh",
		toolCall("summary", "get_workspace_summary",
			fmt.Sprintf(`{"from":%q,"to":%q}`, from.Format(time.RFC3339Nano), to.Format(time.RFC3339Nano))))
	var summary map[string]any
	require.NoError(t, json.Unmarshal([]byte(summaryRaw), &summary), "raw=%s", summaryRaw)
	revision := int64(summary["revision"].(float64))
	countEvidenceRows := func() map[string]int64 {
		out := map[string]int64{}
		for _, table := range []string{
			"trader_orders", "trader_fills", "trader_fill_legs",
			"trader_funding_entries", "trader_positions", "position_lifecycles",
			"position_management_periods", "trader_contribution_snapshots",
			"trader_equity_snapshots",
		} {
			var count int64
			require.NoError(t, st.GormDB().Table(table).Count(&count).Error)
			out[table] = count
		}
		return out
	}
	beforeEvidence := countEvidenceRows()

	args := fmt.Sprintf(
		`{"trader_id":"trader-owner","account_key":"acct-owner","symbol":"DOGEUSDT","from":%q,"to":%q,"revision":%d,"limit":100}`,
		from.Format(time.RFC3339Nano), to.Format(time.RFC3339Nano), revision,
	)
	raw := a.handleToolCall(context.Background(), "user-a", 1, "zh",
		toolCall("evidence", "query_trader_evidence", args))
	var evidence map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &evidence), "raw=%s", raw)
	assert.Contains(t, evidence, "orders")
	orders := evidence["orders"].([]any)
	require.Len(t, orders, 1)
	assert.Equal(t, "evidence-order", orders[0].(map[string]any)["exchange_order_id"])
	funding := evidence["funding"].([]any)
	require.Len(t, funding, 2)
	completenesses := map[string]bool{}
	for _, rawFunding := range funding {
		entry := rawFunding.(map[string]any)
		completenesses[entry["completeness"].(string)] = true
		assert.Equal(t, false, entry["amount_known"])
	}
	assert.True(t, completenesses["partial"])
	assert.True(t, completenesses["unavailable"])
	triggers := evidence["triggers"].([]any)
	require.Len(t, triggers, 1)
	assert.Equal(t, "stop-owner", triggers[0].(map[string]any)["stop_order_id"])
	assert.Contains(t, evidence, "revision")
	assert.Contains(t, evidence, "from")
	assert.Contains(t, evidence, "to")
	assert.NotContains(t, raw, "other-order")
	assert.Equal(t, beforeEvidence, countEvidenceRows(), "evidence query is read-only")
	require.NoError(t, st.GormDB().Create(&store.TraderOrder{
		TraderID: "trader-owner", ExchangeID: "ex-owner", ExchangeType: "gate",
		ExchangeOrderID: "late-evidence-order", Symbol: "DOGEUSDT", Side: "BUY",
		Type: "MARKET", Status: "FILLED", Quantity: 1, Price: 0.05,
		AccountKey: "acct-owner", CreatedAt: eventMs + 100,
		ExecTimeNs: (eventMs + 100) * int64(time.Millisecond),
	}).Error)
	staleArgs := fmt.Sprintf(
		`{"trader_id":"trader-owner","account_key":"acct-owner","from":%q,"to":%q,"revision":%d}`,
		from.Format(time.RFC3339Nano), to.Format(time.RFC3339Nano), revision,
	)
	stale := a.handleToolCall(context.Background(), "user-a", 1, "zh",
		toolCall("stale-evidence", "query_trader_evidence", staleArgs))
	assert.Contains(t, stale, `"code":"WORKSPACE_REVISION_STALE"`)

	denied := a.handleToolCall(context.Background(), "user-a", 1, "zh",
		toolCall("denied", "query_trader_evidence", `{"trader_id":"trader-other","account_key":"acct-owner"}`))
	assert.Contains(t, denied, `"error"`)
	foreignAccount := a.handleToolCall(context.Background(), "user-a", 1, "zh",
		toolCall("foreign-account", "query_trader_evidence", `{"trader_id":"trader-owner","account_key":"acct-other"}`))
	assert.Contains(t, foreignAccount, "account_key not found for current user")
	assert.Equal(t, 0, client.fullCalls)
	assert.Equal(t, 0, client.plainCalls)
}

func TestWorkspaceTicket27AC19EvidenceAndSummaryToolsAreReadOnly(t *testing.T) {
	readOnly := []string{
		"get_workspace_summary",
		"get_trader_protection_status",
		"get_trader_memory",
		"get_decisions",
		"get_backend_logs",
		"query_trader_evidence",
	}
	for _, name := range readOnly {
		assert.True(t, isReadOnlyAgentTool(name),
			"%s is a read-only diagnostic/evidence tool and must use the parallel read-cache path", name)
	}
}
