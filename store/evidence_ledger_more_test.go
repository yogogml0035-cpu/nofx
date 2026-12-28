package store

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedLedgerDecision(t *testing.T, st *Store, traderID, action, symbol string, orderID int64) {
	t.Helper()
	exchangeID := "ex-decision-" + traderID
	require.NoError(t, st.GormDB().Where("id = ?", exchangeID).FirstOrCreate(&Exchange{
		ID: exchangeID, UserID: "user-1", Name: exchangeID, Type: "cex",
		ExchangeType: "gate", AccountKey: "acct-1",
	}).Error)
	require.NoError(t, st.GormDB().Where("id = ?", traderID).FirstOrCreate(&Trader{
		ID: traderID, UserID: "user-1", Name: traderID, AIModelID: "model-1",
		ExchangeID: exchangeID, StrategyID: "strategy-1", InitialBalance: 100,
	}).Error)
	require.NoError(t, st.Decision().LogDecision(&DecisionRecord{
		TraderID: traderID, CycleNumber: 1, Timestamp: time.Now().UTC(), Success: true,
		Decisions: []DecisionAction{{
			Action: action, Symbol: symbol, OrderID: orderID,
			OrderIDString: strconv.FormatInt(orderID, 10), Success: true, Timestamp: time.Now().UTC(),
		}},
	}))
}

// AC-13: ownership comes from the order's decision evidence, not from which
// trader happens to sync first. The fill also carries operation_id.
func TestLedgerResolvesOwnerFromDecisionEvidence(t *testing.T) {
	st := ledgerStore(t)
	seedLedgerDecision(t, st, "short", "open_long", "DOGEUSDT", 967)
	upper := time.Now().UTC().UnixMilli()
	applyFillPage(t, st, ledgerCursor(t, st, upper), 10,
		rawFill("67", "967", upper*int64(time.Millisecond), 17, 0.05, 0.001, "-0.001"),
	)

	fill := storedFill(t, st, "67")
	require.NotNil(t, fill)
	assert.Equal(t, "short", fill.TraderID, "the original order owner wins regardless of sync order")
	assert.Contains(t, fill.OperationID, "decision:")
}

// AC-13 and the ticket 15 takeover: each fill of a multi-fill order accumulates
// against the intent; the stage only confirms on the final fill.
func TestExecutionIntentFillAccumulatesAcrossFills(t *testing.T) {
	st := ledgerStore(t)
	intent, _, err := st.ExecutionIntent().Prepare(&ExecutionIntent{
		AccountKey: "acct-1", ActionID: "act-1", Cause: IntentCauseAutoDecision,
		UserID: "user-1", TraderID: "trader-1", Symbol: "DOGEUSDT", Side: "LONG", Action: "open_long",
		AuthorizationMode: IntentAuthAutonomous, RequestedQuantity: 340, RiskBounded: true,
	})
	require.NoError(t, err)
	_, err = st.ExecutionIntent().CompareAndDispatch(intent.ID, 0, 0)
	require.NoError(t, err)
	require.NoError(t, st.ExecutionIntent().MarkSent(intent.ID, "977"))

	applied, err := st.ExecutionIntent().ReconcileFillAccumulate(intent.ID, "977", "77", 170, 0.05, 0.001, "USDT", true)
	require.NoError(t, err)
	assert.True(t, applied)
	row, err := st.ExecutionIntent().Get(intent.ID)
	require.NoError(t, err)
	assert.Equal(t, IntentStageSent, row.Stage)
	assert.InDelta(t, 170, row.FilledQuantity, 1e-9)
	assert.InDelta(t, 0.001, row.Fee, 1e-9)

	applied, err = st.ExecutionIntent().ReconcileFillAccumulate(intent.ID, "977", "78", 170, 0.05, 0.001, "USDT", true)
	require.NoError(t, err)
	assert.True(t, applied)
	row, err = st.ExecutionIntent().Get(intent.ID)
	require.NoError(t, err)
	assert.Equal(t, IntentStageConfirmed, row.Stage, "the final fill confirms")
	assert.InDelta(t, 340, row.FilledQuantity, 1e-9)
	assert.InDelta(t, 0.002, row.Fee, 1e-9)

	applied, err = st.ExecutionIntent().ReconcileFillAccumulate(intent.ID, "977", "78", 170, 0.05, 0.001, "USDT", true)
	require.NoError(t, err)
	assert.False(t, applied, "a repeated trade id changes nothing")
	fills, err := st.ExecutionIntent().ListIntentFills(intent.ID)
	require.NoError(t, err)
	assert.Len(t, fills, 2)
}

// AC-14: legacy rows are cross-checked by order, decision, trigger, fill and
// fee. run_id, notes and the current position do not prove a handover.
func TestCrossCheckFlagsLegacyOrderAndUnprovenHandover(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.GormDB().Create(&TraderOrder{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeOrderID: "67",
		Symbol: "ETHUSDT", Side: "BUY", Type: "MARKET", Status: "FILLED", CreatedAt: now,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderFill{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeTradeID: "67", ExchangeOrderID: "967",
		Symbol: "DOGEUSDT", Side: "BUY", Price: 0.05, Quantity: 1, QuoteQuantity: 0.05,
		Commission: 0.001, CommissionAsset: "USDT", CreatedAt: now,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderPosition{
		TraderID: "trader-1", Symbol: "DOGEUSDT", Side: "LONG", Status: PositionStatusOpen,
		EntryTime: now, EntryPrice: 0.05, Quantity: 1, EntryQuantity: 1,
		RunID: "run_123", SourceNote: "handover claimed from a note",
	}).Error)

	report, err := st.EvidenceLedger().CrossCheckEvidence("trader-1", "")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, report.OrdersKeyedAsFills, 1, "an order keyed by a fill id is a legacy defect")
	assert.GreaterOrEqual(t, report.UnprovenHandovers, 1, "run_id and notes do not prove a handover")
	var sawOrder, sawHandover bool
	for _, item := range report.Items {
		if item.Kind == "order_keyed_by_fill_id" {
			sawOrder = true
		}
		if item.Kind == "handover_unproven" {
			sawHandover = true
		}
	}
	assert.True(t, sawOrder)
	assert.True(t, sawHandover)
}

// AC-15: the read seam returns orders, fills, legs, fees and protection trigger
// evidence on demand, writes nothing, and refuses an unscoped read.
func TestEvidenceQueryReturnsAllKindsAndWritesNothing(t *testing.T) {
	st := ledgerStore(t)
	now := time.Now().UTC().UnixMilli()
	require.NoError(t, st.GormDB().Create(&TraderOrder{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeOrderID: "967",
		Symbol: "DOGEUSDT", Side: "BUY", Type: "MARKET", Status: "FILLED", CreatedAt: now,
		AccountKey: "acct-1",
	}).Error)
	fill := TraderFill{
		TraderID: "trader-1", ExchangeID: "ex-1", ExchangeOrderID: "967", ExchangeTradeID: "67",
		Symbol: "DOGEUSDT", Side: "BUY", Price: 0.05, Quantity: 1, QuoteQuantity: 0.05,
		Commission: 0.001, CommissionAsset: "USDT", CreatedAt: now, AccountKey: "acct-1",
	}
	require.NoError(t, st.GormDB().Create(&fill).Error)
	require.NoError(t, st.GormDB().Create(&TraderFillLeg{
		FillID: fill.ID, ExchangeID: "ex-1", ExchangeTradeID: "67", LegIndex: 0,
		Action: "open_long", Quantity: 1, RawQuantity: "1", Price: 0.05, RawPrice: "0.05",
		Fee: 0.001, RawFee: "-0.001", CreatedAt: now,
	}).Error)
	require.NoError(t, st.GormDB().Create(&FundingEntry{
		ExchangeID: "ex-1", AccountKey: "acct-1", Currency: "USDT", FlowID: "f1",
		Contract: "DOGE_USDT", RawAmount: "0.001", Amount: 0.001, Sign: 1,
		TimeMs: now, TimeNs: now * int64(time.Millisecond), AmountKnown: true,
		Completeness: FundingCompletenessComplete, Source: FundingSourceLedger,
	}).Error)
	require.NoError(t, st.GormDB().Create(&TraderPosition{
		TraderID: "trader-1", ExchangeID: "ex-1", Symbol: "DOGEUSDT", Side: "LONG",
		Status: PositionStatusClosed, EntryTime: now - 1000, ExitTime: now,
		EntryPrice: 0.05, ExitPrice: 0.06, Quantity: 1, EntryQuantity: 1,
		StopOrderID: "700001", StopOrderSource: "exchange_trigger", ExitOrderID: "967",
	}).Error)

	counts := func() [4]int64 {
		var out [4]int64
		st.GormDB().Model(&TraderOrder{}).Count(&out[0])
		st.GormDB().Model(&TraderFill{}).Count(&out[1])
		st.GormDB().Model(&FundingEntry{}).Count(&out[2])
		st.GormDB().Model(&TraderPosition{}).Count(&out[3])
		return out
	}
	before := counts()
	result, err := st.EvidenceLedger().QueryEvidence(EvidenceQuery{TraderID: "trader-1", Limit: 100})
	require.NoError(t, err)
	assert.Len(t, result.Orders, 1)
	assert.Len(t, result.Fills, 1)
	assert.Len(t, result.Legs, 1)
	assert.Len(t, result.Funding, 1)
	require.Len(t, result.Triggers, 1)
	assert.Equal(t, "700001", result.Triggers[0].StopOrderID)
	assert.Equal(t, before, counts(), "the read seam writes nothing")

	_, err = st.EvidenceLedger().QueryEvidence(EvidenceQuery{})
	require.Error(t, err, "an unscoped evidence read is refused")
}
