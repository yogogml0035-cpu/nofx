package store

import (
	"fmt"
	"math"
	"math/big"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func contributionStore(t *testing.T) *Store {
	t.Helper()
	st, err := New(filepath.Join(t.TempDir(), "contribution.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func contributionRatString(v float64) string {
	if v == 0 {
		return "0"
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func contributionSideForAction(action string) string {
	if strings.Contains(action, "short") {
		if strings.HasPrefix(action, "open_") {
			return "SELL"
		}
		return "BUY"
	}
	if strings.HasPrefix(action, "open_") {
		return "BUY"
	}
	return "SELL"
}

type contributionLegSpec struct {
	Action   string
	Quantity float64
	Price    float64
	FeeCost  float64
}

type contributionFillSpec struct {
	AccountKey  string
	ExchangeID  string
	TraderID    string
	TradeID     string
	OrderID     string
	Symbol      string
	Action      string
	OperationID string
	Quantity    float64
	Price       float64
	FeeCost     float64
	ExecMs      int64
	RealizedPnL float64
	Legs        []contributionLegSpec
}

func contributionSeedFill(t *testing.T, st *Store, spec contributionFillSpec) *TraderFill {
	t.Helper()
	if spec.ExchangeID == "" {
		spec.ExchangeID = "ex-contrib"
	}
	if spec.AccountKey == "" {
		spec.AccountKey = "acct-contrib"
	}
	if spec.Symbol == "" {
		spec.Symbol = "BTCUSDT"
	}
	if len(spec.Legs) == 0 {
		spec.Legs = []contributionLegSpec{{
			Action: spec.Action, Quantity: spec.Quantity, Price: spec.Price, FeeCost: spec.FeeCost,
		}}
	}
	var totalQty float64
	var totalFeeCost float64
	for _, leg := range spec.Legs {
		totalQty += leg.Quantity
		totalFeeCost += leg.FeeCost
	}
	orderAction := spec.Action
	if orderAction == "" && len(spec.Legs) > 0 {
		orderAction = spec.Legs[0].Action
	}
	side := contributionSideForAction(orderAction)
	var order TraderOrder
	err := st.GormDB().Where("exchange_id = ? AND exchange_order_id = ?", spec.ExchangeID, spec.OrderID).First(&order).Error
	if err != nil {
		order = TraderOrder{
			TraderID: spec.TraderID, ExchangeID: spec.ExchangeID, ExchangeType: "gate",
			ExchangeOrderID: spec.OrderID, Symbol: spec.Symbol, Side: side, Type: "MARKET",
			OrderAction: orderAction, Status: "FILLED", Quantity: totalQty, Price: spec.Price,
			AccountKey: spec.AccountKey, OperationID: spec.OperationID, CreatedAt: spec.ExecMs,
			UpdatedAt: spec.ExecMs, FilledAt: spec.ExecMs, ExecTimeNs: spec.ExecMs * int64(1_000_000),
		}
		require.NoError(t, st.GormDB().Create(&order).Error)
	}
	rawFee := contributionRatString(-totalFeeCost)
	feeSign := 1
	if totalFeeCost > 0 {
		feeSign = -1
	}
	fill := &TraderFill{
		TraderID: spec.TraderID, ExchangeID: spec.ExchangeID, ExchangeType: "gate",
		OrderID: order.ID, ExchangeOrderID: spec.OrderID, ExchangeTradeID: spec.TradeID,
		Symbol: spec.Symbol, Side: side, Price: spec.Price, Quantity: totalQty,
		QuoteQuantity: spec.Price * totalQty, Commission: math.Abs(totalFeeCost),
		CommissionAsset: "USDT", RealizedPnL: spec.RealizedPnL, CreatedAt: spec.ExecMs,
		AccountKey: spec.AccountKey, OperationID: spec.OperationID, LegCount: len(spec.Legs),
		RawPrice: contributionRatString(spec.Price), RawQuantity: contributionRatString(totalQty),
		RawFee: rawFee, FeeSign: feeSign, FeeSigned: -totalFeeCost,
		ExecTimeNs: spec.ExecMs * int64(1_000_000),
	}
	require.NoError(t, st.GormDB().Create(fill).Error)
	for i, leg := range spec.Legs {
		row := TraderFillLeg{
			FillID: fill.ID, ExchangeID: spec.ExchangeID, ExchangeTradeID: spec.TradeID,
			LegIndex: i, Action: leg.Action, Quantity: leg.Quantity,
			RawQuantity: contributionRatString(leg.Quantity), Price: leg.Price,
			RawPrice: contributionRatString(leg.Price), Fee: leg.FeeCost,
			RawFee: contributionRatString(-leg.FeeCost), CreatedAt: spec.ExecMs,
		}
		require.NoError(t, st.GormDB().Create(&row).Error)
	}
	return fill
}

func contributionSeedFunding(t *testing.T, st *Store, account, exchange, flowID, contract, rawAmount, source string, timeMs, createdAt int64, positionID int64, operationID string) *FundingEntry {
	t.Helper()
	amount, err := strconv.ParseFloat(rawAmount, 64)
	require.NoError(t, err)
	sign := 1
	if amount < 0 {
		sign = -1
	}
	if source == "" {
		source = FundingSourceLedger
	}
	if contract == "" {
		contract = "BTC_USDT"
	}
	row := &FundingEntry{
		ExchangeID: exchange, AccountKey: account, Currency: "USDT", FlowID: flowID,
		Contract: contract, RawAmount: rawAmount, Amount: amount, Sign: sign,
		TimeMs: timeMs, TimeNs: timeMs * int64(1_000_000), PositionID: positionID,
		OperationID: operationID, AmountKnown: true, Completeness: FundingCompletenessComplete,
		Source: source, CreatedAt: createdAt, UpdatedAt: createdAt,
	}
	require.NoError(t, st.GormDB().Create(row).Error)
	return row
}

func contributionCreateLifecycle(t *testing.T, st *Store, account, contract, side string, entryPrice float64, startAt int64, origin string) *PositionLifecycle {
	t.Helper()
	lc, err := st.PositionManagement().ObservePosition(
		account, contract, side, 1, entryPrice, entryPrice, startAt, origin, startAt, startAt,
	)
	require.NoError(t, err)
	return lc
}

func contributionOpenPeriod(t *testing.T, st *Store, lc *PositionLifecycle, traderID string, startMs int64, markPrice float64, markTime int64, markQuantity float64, source string) *PositionManagementPeriod {
	t.Helper()
	if source == "" {
		source = ContributionMarkSourceExchangePositions
	}
	period := &PositionManagementPeriod{
		LifecycleID: lc.ID, AccountKey: lc.AccountKey, TraderID: traderID, UserID: "user-contrib",
		StartedAt: startMs, Origin: PeriodStartTakeover, Authorization: "manage",
		MarkPrice: markPrice, MarkTime: markTime, MarkQuantity: markQuantity, MarkSource: source,
	}
	require.NoError(t, st.PositionManagement().OpenPeriod(period))
	return period
}

func contributionCloseAt(t *testing.T, st *Store, account string, atMs int64) {
	t.Helper()
	_, err := st.PositionManagement().CloseMissingLifecycles(account, map[string]bool{}, atMs, PositionStatusClosed)
	require.NoError(t, err)
}

func contributionTraderSummary(t *testing.T, summary ContributionSummary, traderID string) ContributionTraderSummary {
	t.Helper()
	for _, row := range summary.Traders {
		if row.TraderID == traderID {
			return row
		}
	}
	t.Fatalf("trader %q missing from contribution summary: %+v", traderID, summary.Traders)
	return ContributionTraderSummary{}
}

func contributionAllGapEvidence(summary ContributionSummary) []string {
	seen := map[string]bool{}
	var out []string
	add := func(gaps []ContributionGap) {
		for _, gap := range gaps {
			if gap.EvidenceID != "" && !seen[gap.EvidenceID] {
				seen[gap.EvidenceID] = true
				out = append(out, gap.EvidenceID)
			}
		}
	}
	add(summary.Gaps)
	add(summary.Manual.Gaps)
	add(summary.Unattributed.Gaps)
	for _, trader := range summary.Traders {
		add(trader.Gaps)
		for _, segment := range trader.Segments {
			add(segment.Gaps)
		}
	}
	for _, segment := range summary.Manual.Segments {
		add(segment.Gaps)
	}
	for _, segment := range summary.Unattributed.Segments {
		add(segment.Gaps)
	}
	return out
}

// AC-01: stop does not split; the verified handover splits the position and
// assigns the opening fee and funding payment to the predecessor and the close
// fee to the successor. Expected: 5.88 / -3.06 / 2.82.
func TestContributionAC01DelayedHandover(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac01"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac01", TradeID: "open-1", OrderID: "order-open",
		Action: "open_long", Quantity: 1, Price: 100, FeeCost: 0.10, ExecMs: 1000,
	})
	stop, _, err := st.StopOperation().GetOrCreate(&StopOperation{
		ID: "stop-ac01", UserID: "user-contrib", TraderID: "former", AccountKey: account,
		Status: StopOperationSucceeded, IntentWritten: true, AuthorityRevoked: true,
		CreatedAt: 1500, UpdatedAt: 1500,
	})
	require.NoError(t, err)
	require.NotNil(t, stop)
	contributionSeedFunding(t, st, account, "ex-ac01", "fund-1", "BTC_USDT", "-0.02", FundingSourceLedger, 1700, 1750, 0, "")
	contributionOpenPeriod(t, st, lc, "successor", 2000, 106, 1990, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac01", TradeID: "close-1", OrderID: "order-close",
		Action: "close_long", Quantity: 1, Price: 103, FeeCost: 0.06, ExecMs: 3000,
	})
	contributionCloseAt(t, st, account, 3000)

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
		NowMs:             4000,
	})
	require.NoError(t, err)
	former := contributionTraderSummary(t, summary, "former")
	successor := contributionTraderSummary(t, summary, "successor")
	assert.Equal(t, "5.88", former.Net)
	assert.Equal(t, "-3.06", successor.Net)
	assert.Len(t, former.Segments, 1, "the stop operation must not add a segment")
	assert.Len(t, successor.Segments, 1)
	assert.False(t, summary.Manual.Present, "synthetic manual bucket is absent")
	assert.Empty(t, summary.Manual.Segments)
}

// AC-02: direct handover at unrealized 8 and close at gross 3 gives +8/-5.
func TestContributionAC02DirectHandover(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac02"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac02", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionOpenPeriod(t, st, lc, "successor", 2000, 108, 1990, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac02", TradeID: "close", OrderID: "o-close",
		Action: "close_long", Quantity: 1, Price: 103, ExecMs: 3000,
	})
	contributionCloseAt(t, st, account, 3000)

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
		NowMs:             4000,
	})
	require.NoError(t, err)
	assert.Equal(t, "8", contributionTraderSummary(t, summary, "former").Net)
	assert.Equal(t, "-5", contributionTraderSummary(t, summary, "successor").Net)
}

// AC-03: the same trader's two separate segments remain traceable and sum.
func TestContributionAC03MultipleSegmentsSameTrader(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac03"
	first := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, first, "same", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac03", TradeID: "f1", OrderID: "o1",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac03", TradeID: "f2", OrderID: "o2",
		Action: "close_long", Quantity: 1, Price: 104, ExecMs: 2000,
	})
	contributionCloseAt(t, st, account, 2000)

	second := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 3000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, second, "same", 3000, 100, 3000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac03", TradeID: "f3", OrderID: "o3",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 3000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac03", TradeID: "f4", OrderID: "o4",
		Action: "close_long", Quantity: 1, Price: 99, ExecMs: 4000,
	})
	contributionCloseAt(t, st, account, 4000)

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 5000},
		NowMs:             5000,
	})
	require.NoError(t, err)
	row := contributionTraderSummary(t, summary, "same")
	assert.Equal(t, "3", row.Net)
	require.Len(t, row.Segments, 2, "both management periods remain visible")
	assert.NotEqual(t, row.Segments[0].SegmentKey, row.Segments[1].SegmentKey)
	assert.ElementsMatch(t, []string{"4", "-1"}, []string{row.Segments[0].Net, row.Segments[1].Net})
}

// AC-05: a fill/fee at the handover instant belongs only to the later period.
func TestContributionAC05HalfOpenBoundary(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac05"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "early", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac05", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionOpenPeriod(t, st, lc, "late", 2000, 100, 1990, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac05", TradeID: "boundary", OrderID: "o-boundary",
		Action: "close_long", Quantity: 0.5, Price: 100, FeeCost: 0.01, ExecMs: 2000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac05", TradeID: "final", OrderID: "o-final",
		Action: "close_long", Quantity: 0.5, Price: 100, ExecMs: 3000,
	})
	contributionCloseAt(t, st, account, 3000)

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
		NowMs:             4000,
	})
	require.NoError(t, err)
	early := contributionTraderSummary(t, summary, "early")
	late := contributionTraderSummary(t, summary, "late")
	assert.Equal(t, "0", early.Net)
	require.Len(t, early.Segments, 1)
	require.Len(t, late.Segments, 1)
	assert.Equal(t, "0", early.Segments[0].Fees, "the boundary fee is not in the closed period")
	assert.Equal(t, "-0.01", late.Net)
	assert.Equal(t, "0.01", late.Segments[0].Fees)
}

func TestContributionAC05QueryToAtCloseCounterexample(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac05-counterexample"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "trader", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac05-counter", TraderID: "trader", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac05-counter", TraderID: "trader", TradeID: "close-at-to", OrderID: "o-close",
		Action: "close_long", Quantity: 1, Price: 105, ExecMs: 2000,
	})
	contributionCloseAt(t, st, account, 2000)

	resolverCalls := 0
	before, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 2000},
		NowMs:             3000,
		ResolveMark: func(req HandoverMarkRequest) (HandoverMark, error) {
			resolverCalls++
			return HandoverMark{
				Price: "104", TimeMs: 1999, Quantity: "1",
				Source: ContributionMarkSourceExchangePositions,
			}, nil
		},
	})
	require.NoError(t, err)
	after, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 2000, ToMs: 3000},
		NowMs:             3000,
	})
	require.NoError(t, err)
	whole, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 3000},
		NowMs:             3000,
	})
	require.NoError(t, err)

	assert.Equal(t, "5", contributionTraderSummary(t, whole, "trader").Net)
	assert.Equal(t, 1, resolverCalls)
	first := contributionTraderSummary(t, before, "trader")
	assert.Equal(t, "4", first.Net)
	if assert.Len(t, after.Traders, 1, "the fill exactly at 2000 belongs to [2000,3000)") {
		assert.Equal(t, "1", contributionTraderSummary(t, after, "trader").Net)
	}
	beforeNet, err := contributionRat(first.Net, 0)
	require.NoError(t, err)
	afterNet, err := contributionRat(contributionTraderSummary(t, after, "trader").Net, 0)
	require.NoError(t, err)
	assert.Equal(t, "5", contributionFormatRat(new(big.Rat).Add(beforeNet, afterNet)))
}

// AC-06: only a fresh exchange_positions mark before the boundary and matching
// net quantity is usable. A stale snapshot re-fetches; failure leaves the whole
// lifecycle known-unattributed and never backfills from the later close.
func TestContributionAC06HandoverMarkValidationAndRefetch(t *testing.T) {
	t.Run("fresh_before_boundary_ignores_post_boundary_distractors", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-ac06-fresh"
		lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
		contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac06", TradeID: "open", OrderID: "o-open",
			Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
		})
		contributionOpenPeriod(t, st, lc, "successor", 2000, 106, 1990, 1, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac06", TradeID: "close", OrderID: "o-close",
			Action: "close_long", Quantity: 1, Price: 103, ExecMs: 3000,
		})
		contributionCloseAt(t, st, account, 3000)
		// Post-boundary lifecycle state is a distractor, never a handover mark.
		require.NoError(t, st.GormDB().Model(&PositionLifecycle{}).Where("id = ?", lc.ID).Updates(map[string]interface{}{
			"mark_price": 140.0, "mark_time": 3000, "quantity": 0.0,
		}).Error)

		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
			ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
			NowMs:             4000,
		})
		require.NoError(t, err)
		assert.Equal(t, "6", contributionTraderSummary(t, summary, "former").Net)
		assert.Equal(t, "-3", contributionTraderSummary(t, summary, "successor").Net)
	})

	t.Run("stale_refetch_success", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-ac06-refetch"
		lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
		contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac06r", TradeID: "open", OrderID: "o-open",
			Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
		})
		contributionOpenPeriod(t, st, lc, "successor", 50000, 90, 19000, 1, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac06r", TradeID: "close", OrderID: "o-close",
			Action: "close_long", Quantity: 1, Price: 103, ExecMs: 60000,
		})
		contributionCloseAt(t, st, account, 60000)

		calls := 0
		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
			ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 61000},
			NowMs:             61000,
			ResolveMark: func(req HandoverMarkRequest) (HandoverMark, error) {
				calls++
				assert.Equal(t, int64(50000), req.BoundaryMs)
				return HandoverMark{Price: "107", TimeMs: 49999, Quantity: "1", Source: contributionSource()}, nil
			},
		})
		require.NoError(t, err)
		assert.Equal(t, 1, calls, "the stale mark is re-fetched once and shared by both sides")
		assert.Equal(t, "7", contributionTraderSummary(t, summary, "former").Net)
		assert.Equal(t, "-4", contributionTraderSummary(t, summary, "successor").Net)
	})

	t.Run("stale_refetch_post_boundary_or_failed_known_unattributed", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-ac06-fail"
		lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
		contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac06f", TradeID: "open", OrderID: "o-open",
			Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
		})
		contributionOpenPeriod(t, st, lc, "successor", 50000, 90, 19000, 1, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac06f", TradeID: "close", OrderID: "o-close",
			Action: "close_long", Quantity: 1, Price: 103, ExecMs: 60000,
		})
		contributionCloseAt(t, st, account, 60000)

		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
			ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 61000},
			NowMs:             61000,
			ResolveMark: func(req HandoverMarkRequest) (HandoverMark, error) {
				return HandoverMark{Price: "103", TimeMs: 50001, Quantity: "1", Source: contributionSource()}, nil
			},
		})
		require.NoError(t, err)
		assert.True(t, summary.Unattributed.Present)
		assert.True(t, summary.Unattributed.AmountKnown)
		assert.Equal(t, "3", summary.Unattributed.Net, "post-boundary price is rejected, whole +3 is unattributed")
		former := contributionTraderSummary(t, summary, "former")
		assert.False(t, former.AmountKnown)
		assert.Empty(t, former.Net)
		assert.NotEmpty(t, contributionAllGapEvidence(summary))
	})

	t.Run("wrong_quantity_rejected", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-ac06-qty"
		lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
		contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac06q", TradeID: "open", OrderID: "o-open",
			Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
		})
		contributionOpenPeriod(t, st, lc, "successor", 2000, 106, 1990, 2, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac06q", TradeID: "close", OrderID: "o-close",
			Action: "close_long", Quantity: 1, Price: 103, ExecMs: 3000,
		})
		contributionCloseAt(t, st, account, 3000)

		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
			ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
			NowMs:             4000,
		})
		require.NoError(t, err)
		assert.Equal(t, "3", summary.Unattributed.Net)
	})

	t.Run("tiny_quantity_mismatch_rejected", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-ac06-tiny-qty"
		lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
		contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 0.000000001, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac06t", TradeID: "open", OrderID: "o-open",
			Action: "open_long", Quantity: 0.000000001, Price: 100, ExecMs: 1000,
		})
		contributionOpenPeriod(t, st, lc, "successor", 2000, 106, 1990, 0.000000002, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac06t", TradeID: "close", OrderID: "o-close",
			Action: "close_long", Quantity: 0.000000001, Price: 103, ExecMs: 3000,
		})
		contributionCloseAt(t, st, account, 3000)

		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
			ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
			NowMs:             4000,
		})
		require.NoError(t, err)
		assert.True(t, summary.Unattributed.Present, "a 1e-9 quantity mismatch is still a mismatched snapshot")
		assert.Equal(t, "0.000000003", summary.Unattributed.Net)
	})
}

func contributionSource() string { return ContributionMarkSourceExchangePositions }

// AC-07: missing handover evidence keeps the whole +3 once as known-unattributed
// and marks both trader segments incomplete with the specific handover ID.
func TestContributionAC07MissingHandoverKnownUnattributed(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac07"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac07", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	second := contributionOpenPeriod(t, st, lc, "successor", 2000, 0, 0, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac07", TradeID: "close", OrderID: "o-close",
		Action: "close_long", Quantity: 1, Price: 103, ExecMs: 3000,
	})
	contributionCloseAt(t, st, account, 3000)

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
		NowMs:             4000,
	})
	require.NoError(t, err)
	assert.True(t, summary.Unattributed.Present)
	assert.True(t, summary.Unattributed.AmountKnown)
	assert.Equal(t, "3", summary.Unattributed.Net)
	require.Len(t, summary.Unattributed.Segments, 1, "+3 is recorded once")
	former := contributionTraderSummary(t, summary, "former")
	successor := contributionTraderSummary(t, summary, "successor")
	assert.False(t, former.AmountKnown)
	assert.False(t, successor.AmountKnown)
	assert.Empty(t, former.Net)
	assert.Empty(t, successor.Net)
	wantGap := fmt.Sprintf("handover:%d", second.ID)
	assert.Contains(t, contributionAllGapEvidence(summary), wantGap)
}

// AC-09: a stop record never cuts attribution; a manual operator close inside a
// trader period remains attributed to that period.
func TestContributionAC09StopDoesNotSplitAndManualOperatorKeepsAttribution(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac09"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac09", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, FeeCost: 0.10, ExecMs: 1000,
	})
	_, _, err := st.StopOperation().GetOrCreate(&StopOperation{
		ID: "stop-ac09", UserID: "user-contrib", TraderID: "former", AccountKey: account,
		Status: StopOperationSucceeded, IntentWritten: true, AuthorityRevoked: true,
		CreatedAt: 1500, UpdatedAt: 1500,
	})
	require.NoError(t, err)
	contributionSeedFunding(t, st, account, "ex-ac09", "fund", "BTC_USDT", "-0.02", FundingSourceLedger, 1700, 1700, 0, "")
	contributionOpenPeriod(t, st, lc, "successor", 2000, 106, 1990, 1, "")
	closeFill := contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac09", TraderID: "successor", TradeID: "close",
		OrderID: "o-close", Action: "close_long", Quantity: 1, Price: 103, FeeCost: 0.06,
		ExecMs: 3000, OperationID: "op-manual-close",
	})
	require.NotNil(t, closeFill)
	require.NoError(t, st.GormDB().Create(&ExecutionIntent{
		ID: "op-manual-close", AccountKey: account, ActionID: "op-manual-close", RequestDigest: "digest",
		Cause: IntentCauseAssistantTrade, UserID: "user-contrib", TraderID: "",
		Symbol: "BTCUSDT", Side: "LONG", Action: "close_long", LifecycleID: lc.ID,
		AuthorizationMode: IntentAuthUserConfirmed, Stage: IntentStageConfirmed,
		ExchangeOrderID: "o-close", CreatedAt: 2900, UpdatedAt: 3000,
	}).Error)
	contributionCloseAt(t, st, account, 3000)

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
		NowMs:             4000,
	})
	require.NoError(t, err)
	former := contributionTraderSummary(t, summary, "former")
	successor := contributionTraderSummary(t, summary, "successor")
	assert.Equal(t, "5.88", former.Net)
	assert.Equal(t, "-3.06", successor.Net)
	assert.Len(t, former.Segments, 1)
	assert.Len(t, successor.Segments, 1)
	assert.Contains(t, successor.Segments[0].OperationIDs, "op-manual-close")
}

// AC-10: manual-only closes the trader period at the restriction boundary; the
// manual tail is not in any trader total and conservation still holds.
func TestContributionAC10ManualOnlyTail(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac10"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac10", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	_, err := st.PositionManagement().ObservePosition(
		account, "BTCUSDT", "LONG", 1, 100, 106, 1990, LifecycleOriginSelf, 1000, 1990,
	)
	require.NoError(t, err)
	require.NoError(t, st.PositionManagement().CloseOpenPeriod(lc.ID, "", 2000, PeriodEndManualOnly))
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac10", TradeID: "close", OrderID: "o-close",
		Action: "close_long", Quantity: 1, Price: 103, ExecMs: 3000,
	})
	require.NoError(t, st.PositionManagement().CloseLifecycle(lc.ID, 3000, "manual_close"))

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
		NowMs:             4000,
	})
	require.NoError(t, err)
	former := contributionTraderSummary(t, summary, "former")
	assert.Equal(t, "6", former.Net)
	assert.True(t, summary.Manual.Present)
	assert.True(t, summary.Manual.AmountKnown)
	assert.Equal(t, "-3", summary.Manual.Net)
	require.NotEmpty(t, summary.Conservation)
	assert.True(t, summary.Conservation[0].Complete)
	assert.Equal(t, "3", summary.Conservation[0].ClassifiedNet)
}

// AC-17: the L1a no-fee delayed handover is +6 / -3.
func TestContributionAC17DelayedHandoverWithoutFees(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac17"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac17", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	_, _, err := st.StopOperation().GetOrCreate(&StopOperation{
		ID: "stop-ac17", UserID: "user-contrib", TraderID: "former", AccountKey: account,
		Status: StopOperationSucceeded, IntentWritten: true, AuthorityRevoked: true,
		CreatedAt: 1500, UpdatedAt: 1500,
	})
	require.NoError(t, err)
	contributionOpenPeriod(t, st, lc, "successor", 2000, 106, 1990, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac17", TradeID: "close", OrderID: "o-close",
		Action: "close_long", Quantity: 1, Price: 103, ExecMs: 3000,
	})
	contributionCloseAt(t, st, account, 3000)

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
		NowMs:             4000,
	})
	require.NoError(t, err)
	assert.Equal(t, "6", contributionTraderSummary(t, summary, "former").Net)
	assert.Equal(t, "-3", contributionTraderSummary(t, summary, "successor").Net)
}

func contributionCrossPeriodFixture(t *testing.T) (*Store, string) {
	t.Helper()
	st := contributionStore(t)
	account := "acct-ac04"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 500, LifecycleOriginSelf)
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac04", TradeID: "open-before", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 500,
	})
	contributionOpenPeriod(t, st, lc, "trader-ac04", 1000, 108, 990, 1, "")
	contributionSeedFunding(t, st, account, "ex-ac04", "fund-ac04", "BTC_USDT", "0.02", FundingSourceLedger, 1500, 1500, 0, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac04", TradeID: "close-a", OrderID: "o-close-a",
		Action: "close_long", Quantity: 0.5, Price: 110, FeeCost: 0.10, ExecMs: 2000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac04", TradeID: "close-b", OrderID: "o-close-b",
		Action: "close_long", Quantity: 0.5, Price: 110, FeeCost: -0.03, ExecMs: 2010,
	})
	contributionCloseAt(t, st, account, 2010)
	return st, account
}

// AC-04: starting unrealized 8, realized gross 10, fee expense 0.10, rebate
// 0.03 and funding income 0.02 produce 1.95; each raw fact is used once.
func TestContributionAC04CrossPeriodCloseAndRebate(t *testing.T) {
	st, account := contributionCrossPeriodFixture(t)
	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 3000},
		NowMs:             3000,
	})
	require.NoError(t, err)
	row := contributionTraderSummary(t, summary, "trader-ac04")
	require.Len(t, row.Segments, 1)
	segment := row.Segments[0]
	assert.Equal(t, "1.95", row.Net)
	assert.Equal(t, "10", segment.RealizedGross)
	assert.Equal(t, "-8", segment.FloatingPnL)
	assert.Equal(t, "0.07", segment.Fees)
	assert.Equal(t, "0.02", segment.Funding)
	assert.Equal(t, "8", segment.OpeningUnrealized)
	assert.Equal(t, "0", segment.EndingUnrealized)
	assert.Equal(t, 1, countString(segment.EvidenceIDs, "fill:ex-ac04:close-a"))
	assert.Equal(t, 1, countString(segment.EvidenceIDs, "fill:ex-ac04:close-b"))
	assert.Equal(t, 1, countString(segment.EvidenceIDs, "funding:ex-ac04:fund-ac04"))
}

// AC-08: occurrence time, not DB arrival order or CreatedAt, assigns both the
// delayed partial fill/fee and delayed funding to the predecessor.
func TestContributionAC08LateFactUsesOccurrenceTime(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac08"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac08", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, FeeCost: 0.10, ExecMs: 1000,
	})
	contributionOpenPeriod(t, st, lc, "successor", 2000, 106, 1990, 0.5, "")
	finalFill := contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac08", TradeID: "final-close", OrderID: "o-final",
		Action: "close_long", Quantity: 0.5, Price: 102, FeeCost: 0.03, ExecMs: 3000,
	})
	require.NotNil(t, finalFill)
	lateFill := contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac08", TradeID: "late-close", OrderID: "o-late",
		Action: "close_long", Quantity: 0.5, Price: 104, FeeCost: 0.03, ExecMs: 1500,
	})
	require.NoError(t, st.GormDB().Model(&TraderFill{}).Where("id = ?", lateFill.ID).Update("created_at", 2500).Error)
	contributionSeedFunding(t, st, account, "ex-ac08", "late-funding", "BTC_USDT", "-0.02", FundingSourceLedger, 1700, 2500, 0, "")
	contributionCloseAt(t, st, account, 3000)

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
		NowMs:             4000,
	})
	require.NoError(t, err)
	former := contributionTraderSummary(t, summary, "former")
	successor := contributionTraderSummary(t, summary, "successor")
	assert.Equal(t, "4.85", former.Net)
	assert.Equal(t, "-2.03", successor.Net)
	require.Len(t, former.Segments, 1)
	require.Len(t, successor.Segments, 1)
	assert.Equal(t, "-0.02", former.Segments[0].Funding)
	assert.Equal(t, "0", successor.Segments[0].Funding)
	assert.Equal(t, "0.13", former.Segments[0].Fees)
	assert.Equal(t, "0.03", successor.Segments[0].Fees)
	assert.Contains(t, former.Segments[0].EvidenceIDs, "fill:ex-ac08:late-close")
	assert.NotContains(t, successor.Segments[0].EvidenceIDs, "fill:ex-ac08:late-close")
	assert.Contains(t, former.Segments[0].EvidenceIDs, "funding:ex-ac08:late-funding")
	assert.NotContains(t, successor.Segments[0].EvidenceIDs, "funding:ex-ac08:late-funding")
	assert.Equal(t, "2.82", summary.Conservation[0].ClassifiedNet)
}

// AC-13: persisted component breakdown recomputes to the net within display
// precision and survives a second read through the public seam.
func TestContributionAC13SnapshotComponentsRecompute(t *testing.T) {
	st, account := contributionCrossPeriodFixture(t)
	q := ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 3000}
	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 3000})
	require.NoError(t, err)
	segment := contributionTraderSummary(t, summary, "trader-ac04").Segments[0]
	parse := func(value string) *big.Rat {
		r, err := contributionRat(value, 0)
		require.NoError(t, err)
		return r
	}
	realized := parse(segment.RealizedGross)
	floating := parse(segment.FloatingPnL)
	fees := parse(segment.Fees)
	funding := parse(segment.Funding)
	opening := parse(segment.OpeningUnrealized)
	ending := parse(segment.EndingUnrealized)
	net := parse(segment.Net)
	recomputed := new(big.Rat).Add(realized, floating)
	recomputed.Sub(recomputed, fees)
	recomputed.Add(recomputed, funding)
	assert.Equal(t, 0, recomputed.Cmp(net), "realized + floating - fees + funding = net")
	assert.Equal(t, 0, new(big.Rat).Sub(ending, opening).Cmp(floating))
	assert.Positive(t, segment.ID)
	assert.False(t, segment.PendingReview)
	assert.True(t, segment.Complete)

	again, err := st.Contribution().LatestSummary(q)
	require.NoError(t, err)
	readBack := contributionTraderSummary(t, again, "trader-ac04").Segments[0]
	assert.Equal(t, segment.ID, readBack.ID)
	assert.Equal(t, segment.Net, readBack.Net)
	assert.Equal(t, segment.Fees, readBack.Fees)
	all, err := st.Contribution().ListSnapshots(q)
	require.NoError(t, err)
	assert.Len(t, all, 1)
}

func countString(values []string, target string) int {
	count := 0
	for _, value := range values {
		if value == target {
			count++
		}
	}
	return count
}

func contributionSnapshotAtRevision(t *testing.T, snapshots []ContributionSnapshot, segmentKey string, revision int64) ContributionSnapshot {
	t.Helper()
	for _, snapshot := range snapshots {
		if snapshot.SegmentKey == segmentKey && snapshot.Revision == revision {
			return snapshot
		}
	}
	t.Fatalf("snapshot %s revision %d missing: %+v", segmentKey, revision, snapshots)
	return ContributionSnapshot{}
}

// AC-12: a late fact publishes a new immutable revision marked pending review
// from the earliest pending cursor across fill/funding sources. Repeating the
// calculation without new facts must not create another revision.
func TestContributionAC12LateFactsPublishPendingRevision(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac12"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "former", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac12", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionOpenPeriod(t, st, lc, "successor", 2000, 106, 1990, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac12", TradeID: "close", OrderID: "o-close",
		Action: "close_long", Quantity: 1, Price: 103, ExecMs: 3000,
	})
	contributionCloseAt(t, st, account, 3000)
	q := ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000}
	first, err := st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 4000})
	require.NoError(t, err)
	require.Equal(t, int64(1), first.Revision)
	former := contributionTraderSummary(t, first, "former")
	require.Len(t, former.Segments, 1)
	assert.Equal(t, "6", former.Net)
	assert.False(t, former.PendingReview)
	assert.True(t, former.Complete)

	// A late funding payment at 1500 plus two pending recalc cursors. The fill
	// cursor is earlier than the funding cursor, so the global earliest is 1200.
	fundingCursor, err := st.EvidenceLedger().BeginFundingSync("ex-ac12", account, "USDT", FundingSyncStreamDefault, 4000)
	require.NoError(t, err)
	fundingCursor.CursorTimeMs = 2500
	require.NoError(t, st.GormDB().Save(&fundingCursor).Error)
	result, err := st.EvidenceLedger().ApplyFundingPage(FundingPage{
		ExchangeID: "ex-ac12", AccountKey: account, Currency: "USDT",
		Stream: FundingSyncStreamDefault, Limit: 10, Complete: true, Cursor: fundingCursor,
		Entries: []RawFundingEntry{{
			ExchangeID: "ex-ac12", AccountKey: account, Currency: "USDT", FlowID: "late-fee",
			Contract: "BTC_USDT", RawAmount: "-0.02", Amount: -0.02, Sign: -1,
			TimeNs: 1500 * int64(1_000_000),
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, result.Recalc)
	fillCursor, err := upsertRecalcCursor(st.GormDB(), "ex-ac12", account, 1200, RecalcReasonLateFill)
	require.NoError(t, err)
	require.NotNil(t, fillCursor)

	second, err := st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 4500})
	require.NoError(t, err)
	assert.Equal(t, int64(2), second.Revision)
	former = contributionTraderSummary(t, second, "former")
	require.Len(t, former.Segments, 1)
	assert.Equal(t, "5.98", former.Net)
	assert.True(t, former.PendingReview)
	assert.ElementsMatch(t, []int64{fillCursor.ID, result.Recalc.ID}, former.Segments[0].AppliedCursorIDs)

	all, err := st.Contribution().ListSnapshots(q)
	require.NoError(t, err)
	firstPeriod := contributionSnapshotAtRevision(t, all, former.Segments[0].SegmentKey, 1)
	secondPeriod := contributionSnapshotAtRevision(t, all, former.Segments[0].SegmentKey, 2)
	assert.Equal(t, "6", firstPeriod.Net)
	assert.False(t, firstPeriod.PendingReview)
	assert.Equal(t, "5.98", secondPeriod.Net)
	assert.True(t, secondPeriod.PendingReview)
	assert.Equal(t, firstPeriod.ID, secondPeriod.SupersedesID)
	assert.Len(t, all, 4, "two segments across two immutable revisions")

	third, err := st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 5000})
	require.NoError(t, err)
	assert.Equal(t, int64(2), third.Revision, "unchanged facts and consumed cursors do not publish revision 3")
	assert.True(t, contributionTraderSummary(t, third, "former").PendingReview)
	allAgain, err := st.Contribution().ListSnapshots(q)
	require.NoError(t, err)
	assert.Len(t, allAgain, 4)
}

// AC-12 completeness changes with evidence: an explicit funding gap yields an
// unknown revision; after evidence clears it and a late fact arrives, the next
// revision becomes complete and remains pending review.
func TestContributionAC12CompletenessFollowsEvidence(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac12-gap"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "trader", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac12g", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac12g", TradeID: "close", OrderID: "o-close",
		Action: "close_long", Quantity: 1, Price: 103, ExecMs: 3000,
	})
	contributionCloseAt(t, st, account, 3000)
	cursor, err := st.EvidenceLedger().BeginFundingSync("ex-ac12g", account, "USDT", FundingSyncStreamDefault, 4000)
	require.NoError(t, err)
	require.NoError(t, st.EvidenceLedger().RecordFundingGap(
		"ex-ac12g", account, "USDT", FundingSyncStreamDefault, 1200, 1800, "window_before_retention"))
	_ = cursor

	q := ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000}
	first, err := st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 4000})
	require.NoError(t, err)
	row := contributionTraderSummary(t, first, "trader")
	require.Len(t, row.Segments, 1)
	assert.False(t, row.AmountKnown)
	assert.False(t, row.Complete)
	assert.Empty(t, row.Net)
	assert.Contains(t, contributionAllGapEvidence(first), fmt.Sprintf("funding_cursor:%d", rowCursorID(t, st, account)))

	// Evidence arrives: clear the cursor gap and record a late flow plus its
	// pending recalculation cursor.
	require.NoError(t, st.GormDB().Model(&FundingSyncCursor{}).Where("account_key = ?", account).Updates(map[string]interface{}{
		"status": FundingSyncStatusOK, "amount_unknown": false,
		"gap_from_ms": 0, "gap_to_ms": 0, "gap_reason": "",
	}).Error)
	contributionSeedFunding(t, st, account, "ex-ac12g", "gap-filled", "BTC_USDT", "0.01", FundingSourceLedger, 1500, 2500, 0, "")
	late, err := upsertRecalcCursor(st.GormDB(), "ex-ac12g", account, 1500, RecalcReasonLateFee)
	require.NoError(t, err)
	require.NotNil(t, late)

	second, err := st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 4500})
	require.NoError(t, err)
	assert.Equal(t, int64(2), second.Revision)
	row = contributionTraderSummary(t, second, "trader")
	require.Len(t, row.Segments, 1)
	assert.True(t, row.AmountKnown)
	assert.True(t, row.Complete)
	assert.Equal(t, "3.01", row.Net)
	assert.True(t, row.PendingReview)
	assert.Equal(t, []int64{late.ID}, row.Segments[0].AppliedCursorIDs)

	all, err := st.Contribution().ListSnapshots(q)
	require.NoError(t, err)
	old := contributionSnapshotAtRevision(t, all, row.Segments[0].SegmentKey, 1)
	assert.False(t, old.Complete)
	assert.False(t, old.AmountKnown)
	assert.Empty(t, old.Net)
}

func TestContributionAC12FundingGapDoesNotFabricateHandoverCounterexample(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac12-funding-gap"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "trader", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac12-gap", TraderID: "trader", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac12-gap", TraderID: "trader", TradeID: "close", OrderID: "o-close",
		Action: "close_long", Quantity: 1, Price: 103, ExecMs: 3000,
	})
	contributionCloseAt(t, st, account, 3000)
	_, err := st.EvidenceLedger().BeginFundingSync("ex-ac12-gap", account, "USDT", FundingSyncStreamDefault, 4000)
	require.NoError(t, err)
	require.NoError(t, st.EvidenceLedger().RecordFundingGap(
		"ex-ac12-gap", account, "USDT", FundingSyncStreamDefault, 1200, 1800, "window_before_retention"))

	q := ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000}
	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 4000})
	require.NoError(t, err)
	assert.Empty(t, summary.Unattributed.Segments, "a funding gap must not fabricate a missing-handover segment")
	all, err := st.Contribution().ListSnapshots(q)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, ContributionSegmentTrader, all[0].SegmentKind)
}

func rowCursorID(t *testing.T, st *Store, account string) int64 {
	t.Helper()
	var cursor FundingSyncCursor
	require.NoError(t, st.GormDB().Where("account_key = ?", account).First(&cursor).Error)
	return cursor.ID
}

// AC-11: known zero, unknown amount and known-unattributed are three distinct
// response states; unknown has no net string and carries a concrete gap ID.
func TestContributionAC11ThreeResponseStates(t *testing.T) {
	t.Run("true_zero", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-ac11-zero"
		lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
		contributionOpenPeriod(t, st, lc, "trader", 1000, 100, 1000, 1, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac11z", TradeID: "open", OrderID: "o-open",
			Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
		})
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac11z", TradeID: "close", OrderID: "o-close",
			Action: "close_long", Quantity: 1, Price: 100, ExecMs: 2000,
		})
		contributionCloseAt(t, st, account, 2000)
		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
			ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 3000},
			NowMs:             3000,
		})
		require.NoError(t, err)
		row := contributionTraderSummary(t, summary, "trader")
		assert.True(t, row.Present)
		assert.True(t, row.AmountKnown)
		assert.Equal(t, ContributionStateKnownZero, row.State)
		assert.Equal(t, "0", row.Net)
	})

	t.Run("unknown_amount", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-ac11-unknown"
		lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
		contributionOpenPeriod(t, st, lc, "trader", 1000, 100, 1000, 1, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac11u", TradeID: "open", OrderID: "o-open",
			Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
		})
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac11u", TradeID: "close", OrderID: "o-close",
			Action: "close_long", Quantity: 1, Price: 102, ExecMs: 3000,
		})
		contributionCloseAt(t, st, account, 3000)
		_, err := st.EvidenceLedger().BeginFundingSync("ex-ac11u", account, "USDT", FundingSyncStreamDefault, 4000)
		require.NoError(t, err)
		require.NoError(t, st.EvidenceLedger().RecordFundingGap(
			"ex-ac11u", account, "USDT", FundingSyncStreamDefault, 1200, 1800, "window_before_retention"))
		cursorID := rowCursorID(t, st, account)
		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
			ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
			NowMs:             4000,
		})
		require.NoError(t, err)
		row := contributionTraderSummary(t, summary, "trader")
		assert.True(t, row.Present)
		assert.False(t, row.AmountKnown)
		assert.Equal(t, ContributionStateUnknown, row.State)
		assert.Empty(t, row.Net)
		assert.Contains(t, contributionAllGapEvidence(summary), fmt.Sprintf("funding_cursor:%d", cursorID))
	})

	t.Run("known_unattributed", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-ac11-unattributed"
		fill := contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-ac11a", TradeID: "orphan", OrderID: "o-orphan",
			Symbol: "ETHUSDT", Action: "close_long", Quantity: 1, Price: 102, ExecMs: 1500,
			RealizedPnL: 2,
		})
		require.NotNil(t, fill)
		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
			ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 2000},
			NowMs:             2000,
		})
		require.NoError(t, err)
		assert.True(t, summary.Unattributed.Present)
		assert.True(t, summary.Unattributed.AmountKnown)
		assert.Equal(t, ContributionStateKnownUnattributed, summary.Unattributed.State)
		assert.Equal(t, "2", summary.Unattributed.Net)
		assert.Empty(t, summary.Traders)
		require.Len(t, summary.Unattributed.Segments, 1)
		assert.Contains(t, summary.Unattributed.Segments[0].EvidenceIDs, "fill:ex-ac11a:orphan")
	})
}

func TestContributionAC11UnknownLinkedFeeCounterexample(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac11-invalid-fee"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "trader", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac11-invalid", TraderID: "trader", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	closeFill := contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac11-invalid", TraderID: "trader", TradeID: "bad-fee-close", OrderID: "o-close",
		Action: "close_long", Quantity: 1, Price: 102, FeeCost: 0.01, ExecMs: 2000,
	})
	require.NotNil(t, closeFill)
	require.NoError(t, st.GormDB().Model(&TraderFill{}).Where("id = ?", closeFill.ID).
		Updates(map[string]interface{}{"raw_fee": "not-a-decimal", "fee_signed": 0, "commission": 0}).Error)
	require.NoError(t, st.GormDB().Model(&TraderFillLeg{}).Where("fill_id = ?", closeFill.ID).
		Update("raw_fee", "not-a-decimal").Error)
	contributionCloseAt(t, st, account, 2000)

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 3000},
		NowMs:             3000,
	})
	require.NoError(t, err)
	row := contributionTraderSummary(t, summary, "trader")
	assert.False(t, row.AmountKnown)
	assert.Equal(t, ContributionStateUnknown, row.State)
	assert.Empty(t, row.Net)
	assert.Contains(t, contributionAllGapEvidence(summary), "fee:fill:ex-ac11-invalid:bad-fee-close")
}

// AC-14: known unattributed +2 is shown separately and never appears inside a
// trader snapshot or trader total.
func TestContributionAC14KnownUnattributedIsNeverAllocated(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac14"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "trader", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac14", TradeID: "open", OrderID: "o-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac14", TradeID: "close", OrderID: "o-close",
		Action: "close_long", Quantity: 1, Price: 104, ExecMs: 2000,
	})
	contributionCloseAt(t, st, account, 2000)
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac14", TradeID: "orphan", OrderID: "o-orphan",
		Symbol: "ETHUSDT", Action: "close_long", Quantity: 1, Price: 102, ExecMs: 1500,
		RealizedPnL: 2,
	})
	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 3000},
		NowMs:             3000,
	})
	require.NoError(t, err)
	trader := contributionTraderSummary(t, summary, "trader")
	assert.Equal(t, "4", trader.Net)
	assert.True(t, summary.Unattributed.Present)
	assert.Equal(t, "2", summary.Unattributed.Net)
	assert.Len(t, summary.Unattributed.Segments, 1)
	assert.Empty(t, summary.Unattributed.Segments[0].TraderID)
	assert.Equal(t, "6", summary.Conservation[0].ExpectedNet)
	assert.Equal(t, "6", summary.Conservation[0].ClassifiedNet)
	assert.True(t, summary.Conservation[0].Complete)
}

// AC-15: stable sorting preserves the exact amount expression for zero and
// non-zero ties regardless of insertion order.
func TestContributionAC15TrueZeroAndTieSorting(t *testing.T) {
	t.Run("zero_ties", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-ac15-zero"
		seedTied := func(traderID, tradePrefix string, startMs, closeMs int64, closePrice float64) {
			lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, startMs, LifecycleOriginSelf)
			contributionOpenPeriod(t, st, lc, traderID, startMs, 100, startMs, 1, "")
			contributionSeedFill(t, st, contributionFillSpec{
				AccountKey: account, ExchangeID: "ex-ac15z", TradeID: tradePrefix + "-open", OrderID: "o-" + tradePrefix + "-open",
				Action: "open_long", Quantity: 1, Price: 100, ExecMs: startMs,
			})
			contributionSeedFill(t, st, contributionFillSpec{
				AccountKey: account, ExchangeID: "ex-ac15z", TradeID: tradePrefix + "-close", OrderID: "o-" + tradePrefix + "-close",
				Action: "close_long", Quantity: 1, Price: closePrice, ExecMs: closeMs,
			})
			contributionCloseAt(t, st, account, closeMs)
		}
		seedTied("trader-z", "z", 1000, 2000, 100)
		seedTied("trader-a", "a", 3000, 4000, 100)
		q := ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 5000}
		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 5000})
		require.NoError(t, err)
		require.Len(t, summary.Traders, 2)
		assert.Equal(t, "trader-a", summary.Traders[0].TraderID)
		assert.Equal(t, "trader-z", summary.Traders[1].TraderID)
		for _, row := range summary.Traders {
			assert.Equal(t, ContributionStateKnownZero, row.State)
			assert.Equal(t, "0", row.Net)
		}
	})

	t.Run("nonzero_ties", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-ac15-tie"
		seedTied := func(traderID, tradePrefix string, startMs, closeMs int64) {
			lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, startMs, LifecycleOriginSelf)
			contributionOpenPeriod(t, st, lc, traderID, startMs, 100, startMs, 1, "")
			contributionSeedFill(t, st, contributionFillSpec{
				AccountKey: account, ExchangeID: "ex-ac15t", TradeID: tradePrefix + "-open", OrderID: "o-" + tradePrefix + "-open",
				Action: "open_long", Quantity: 1, Price: 100, ExecMs: startMs,
			})
			contributionSeedFill(t, st, contributionFillSpec{
				AccountKey: account, ExchangeID: "ex-ac15t", TradeID: tradePrefix + "-close", OrderID: "o-" + tradePrefix + "-close",
				Action: "close_long", Quantity: 1, Price: 102, ExecMs: closeMs,
			})
			contributionCloseAt(t, st, account, closeMs)
		}
		seedTied("trader-z", "z", 1000, 2000)
		seedTied("trader-a", "a", 3000, 4000)
		q := ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 5000}
		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 5000})
		require.NoError(t, err)
		require.Len(t, summary.Traders, 2)
		assert.Equal(t, []string{"trader-a", "trader-z"}, []string{summary.Traders[0].TraderID, summary.Traders[1].TraderID})
		assert.Equal(t, []string{"2", "2"}, []string{summary.Traders[0].Net, summary.Traders[1].Net})
		firstJSON := contributionMarshalJSON(summary, "")
		again, err := st.Contribution().LatestSummary(q)
		require.NoError(t, err)
		assert.Equal(t, firstJSON, contributionMarshalJSON(again, ""))
	})
}

// AC-18: a manual lifecycle with no management period is a separate manual
// contribution, excluded from every trader and included in conservation.
func TestContributionAC18ManualIndependentContribution(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac18"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginExternal)
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac18", TradeID: "manual-open", OrderID: "o-manual-open",
		Action: "open_long", Quantity: 1, Price: 100, FeeCost: 0.10, ExecMs: 1000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac18", TradeID: "manual-close", OrderID: "o-manual-close",
		Action: "close_long", Quantity: 1, Price: 105, FeeCost: 0.10, ExecMs: 3000,
	})
	require.NoError(t, st.PositionManagement().CloseLifecycle(lc.ID, 3000, "manual_close"))
	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
		NowMs:             4000,
	})
	require.NoError(t, err)
	assert.Empty(t, summary.Traders)
	assert.True(t, summary.Manual.Present)
	assert.True(t, summary.Manual.AmountKnown)
	assert.Equal(t, "4.8", summary.Manual.Net)
	require.Len(t, summary.Manual.Segments, 1)
	assert.Equal(t, ContributionSegmentManual, summary.Manual.Segments[0].SegmentKind)
	assert.Equal(t, ContributionSourceManualIndependent, summary.Manual.Segments[0].SegmentSource)
	assert.True(t, summary.Conservation[0].Complete)
	assert.Equal(t, "4.8", summary.Conservation[0].ClassifiedNet)
}

// AC-19: one operation_id traces the manual intent, fill, fees, funding and
// contribution segment even when the fill row did not stamp operation_id.
func TestContributionAC19OperationIDTraceability(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac19"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginExternal)
	openFill := contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac19", TradeID: "manual-open", OrderID: "o-manual-open",
		Action: "open_long", Quantity: 1, Price: 100, FeeCost: 0.10, ExecMs: 1000,
	})
	require.NotNil(t, openFill)
	closeFill := contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac19", TradeID: "manual-close", OrderID: "o-manual-close",
		Action: "close_long", Quantity: 1, Price: 105, FeeCost: 0.10, ExecMs: 3000,
		OperationID: "op-manual-1",
	})
	require.NotNil(t, closeFill)
	contributionSeedFunding(t, st, account, "ex-ac19", "manual-funding", "BTC_USDT", "-0.02", FundingSourceLedger, 2000, 2000, 0, "op-manual-1")
	require.NoError(t, st.GormDB().Create(&ExecutionIntent{
		ID: "op-manual-1", AccountKey: account, ActionID: "op-manual-1", RequestDigest: "digest",
		Cause: IntentCauseAssistantTrade, UserID: "user-contrib", TraderID: "",
		Symbol: "BTCUSDT", Side: "LONG", Action: "open_long", LifecycleID: lc.ID,
		AuthorizationMode: IntentAuthUserConfirmed, Stage: IntentStageConfirmed,
		ExchangeOrderID: "o-manual-open", CreatedAt: 900, UpdatedAt: 3000,
	}).Error)
	require.NoError(t, st.PositionManagement().CloseLifecycle(lc.ID, 3000, "manual_close"))

	q := ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000}
	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{ContributionQuery: q, NowMs: 4000})
	require.NoError(t, err)
	require.Len(t, summary.Manual.Segments, 1)
	segment := summary.Manual.Segments[0]
	assert.Equal(t, "4.78", segment.Net)
	assert.Contains(t, segment.OperationIDs, "op-manual-1")
	assert.Contains(t, segment.EvidenceIDs, "intent:op-manual-1")
	assert.Contains(t, segment.EvidenceIDs, "fill:ex-ac19:manual-open")
	assert.Contains(t, segment.EvidenceIDs, "fee:fill:ex-ac19:manual-open")
	assert.Contains(t, segment.EvidenceIDs, "fill:ex-ac19:manual-close")
	assert.Contains(t, segment.EvidenceIDs, "fee:fill:ex-ac19:manual-close")
	assert.Contains(t, segment.EvidenceIDs, "funding:ex-ac19:manual-funding")
	assert.Contains(t, segment.SegmentKey, lc.ID)
	all, err := st.Contribution().ListSnapshots(q)
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, segment.OperationIDs, all[0].OperationIDs)
}

func TestContributionSkipsReconstructedLegacyOpenRow(t *testing.T) {
	st := contributionStore(t)
	account := "acct-legacy-rev"
	exchange := "ex-legacy-rev"
	lcLong := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lcLong, "t1", 1000, 100, 1000, 2, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: exchange, TraderID: "t1", TradeID: "open-long", OrderID: "o1",
		Action: "open_long", Quantity: 2, Price: 100, FeeCost: 0.02, ExecMs: 1000,
	})
	contributionCloseAt(t, st, account, 2000)

	// Legacy two-row reversal stored as base row (close_long qty=2, fee=0.04) + "-open" row (qty=3, fee=0.06).
	baseOrder := &TraderOrder{
		TraderID: "t1", ExchangeID: exchange, ExchangeType: "gate", AccountKey: account,
		Symbol: "BTCUSDT", ExchangeOrderID: "o-rev", Side: "SELL", Type: "MARKET",
		OrderAction: "close_long", Status: "FILLED", Quantity: 5, Price: 110, CreatedAt: 2000,
	}
	require.NoError(t, st.GormDB().Create(baseOrder).Error)
	baseFill := &TraderFill{
		OrderID: baseOrder.ID, TraderID: "t1", ExchangeID: exchange, ExchangeType: "gate", AccountKey: account,
		Symbol: "BTCUSDT", ExchangeOrderID: "o-rev", ExchangeTradeID: "rev-1", Side: "SELL",
		Quantity: 2, Price: 110, Commission: 0.04, CommissionAsset: "USDT", CreatedAt: 2000,
		RawPrice: "110", RawQuantity: "5", RawFee: "-0.04", FeeSign: -1, FeeSigned: -0.04, ExecTimeNs: 2000 * 1_000_000,
	}
	require.NoError(t, st.GormDB().Create(baseFill).Error)
	openRow := &TraderFill{
		OrderID: 0, TraderID: "t1", ExchangeID: exchange, ExchangeType: "gate", AccountKey: account,
		Symbol: "BTCUSDT", ExchangeOrderID: "o-rev", ExchangeTradeID: "rev-1-open", Side: "SELL",
		Quantity: 3, Price: 110, Commission: 0.06, CommissionAsset: "USDT", CreatedAt: 2001,
		RawPrice: "110", RawQuantity: "3", RawFee: "-0.06", FeeSign: -1, FeeSigned: -0.06, ExecTimeNs: 2001 * 1_000_000,
	}
	require.NoError(t, st.GormDB().Create(openRow).Error)

	lcShort := contributionCreateLifecycle(t, st, account, "BTCUSDT", "SHORT", 110, 2000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lcShort, "t1", 2000, 110, 2000, 3, "")
	require.NoError(t, st.GormDB().Create(&ExecutionIntent{
		ID: "intent-rev-open", AccountKey: account, ActionID: "intent-rev-open", RequestDigest: "d-rev",
		Cause: IntentCauseAutoDecision, UserID: "user-contrib", TraderID: "t1",
		Symbol: "BTCUSDT", Side: "SHORT", Action: "open_short", LifecycleID: lcShort.ID,
		AuthorizationMode: IntentAuthAutonomous, Stage: IntentStageConfirmed,
		ExchangeOrderID: "o-rev", CreatedAt: 1999, UpdatedAt: 2001,
	}).Error)
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: exchange, TraderID: "t1", TradeID: "close-short", OrderID: "o-close-short",
		Action: "close_short", Quantity: 3, Price: 100, FeeCost: 0.03, ExecMs: 3000,
	})
	contributionCloseAt(t, st, account, 3000)

	report, err := st.EvidenceLedger().ReconstructLegacyReversals(exchange, account, map[string]RawFill{
		"rev-1": {
			ExchangeID: exchange, AccountKey: account, ExchangeOrderID: "o-rev", ExchangeTradeID: "rev-1",
			Symbol: "BTCUSDT", Side: "SELL", Price: 110, RawPrice: "110",
			Quantity: 5, RawQuantity: "5", Fee: 0.10, RawFee: "-0.10", FeeSign: -1, FeeAsset: "USDT",
			ExecTimeNs: 2000 * 1_000_000,
		},
	})
	require.NoError(t, err)
	require.Len(t, report.Reconstructed, 1)

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
		NowMs:             4000,
	})
	require.NoError(t, err)
	assert.False(t, summary.Unattributed.Present, "reconstructed -open row must not leak into unattributed")
	assert.Empty(t, summary.Gaps)
	row := contributionTraderSummary(t, summary, "t1")
	// Long: (110-100)*2 - 0.02 - 0.04 = 19.94; Short: (110-100)*3 - 0.06 - 0.03 = 29.91; Total = 49.85.
	// If rev-1-open is double-counted, open fee 0.06 is charged twice and open short qty doubles to 6.
	assert.Equal(t, "49.85", row.Net)
}

func TestContributionPreWindowMultiFillCloseAndZeroEventOpen(t *testing.T) {
	t.Run("multi_fill_close_uses_start_mark_quantity", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-prewin-multiclose"
		lc, err := st.PositionManagement().ObservePosition(account, "BTCUSDT", "LONG", 3, 100, 100, 1000, LifecycleOriginSelf, 1000, 1000)
		require.NoError(t, err)
		contributionOpenPeriod(t, st, lc, "t1", 1000, 100, 1000, 3, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-p1", TraderID: "t1", TradeID: "c1", OrderID: "oc1",
			Action: "close_long", Quantity: 1, Price: 110, ExecMs: 2000,
		})
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-p1", TraderID: "t1", TradeID: "c2", OrderID: "oc2",
			Action: "close_long", Quantity: 2, Price: 120, ExecMs: 3000,
		})
		contributionCloseAt(t, st, account, 3000)

		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
			ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
			NowMs:             4000,
		})
		require.NoError(t, err)
		// (110-100)*1 + (120-100)*2 = 10 + 40 = 50.
		assert.Equal(t, "50", contributionTraderSummary(t, summary, "t1").Net)
	})

	t.Run("multi_fill_close_without_start_mark_fails_closed", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-prewin-nomark"
		lc, err := st.PositionManagement().ObservePosition(account, "BTCUSDT", "LONG", 3, 100, 0, 1000, LifecycleOriginExternal, 0, 1000)
		require.NoError(t, err)
		contributionOpenPeriod(t, st, lc, "t1", 1000, 0, 0, 0, "")
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-p2", TraderID: "t1", TradeID: "c1", OrderID: "oc1",
			Action: "close_long", Quantity: 1, Price: 110, ExecMs: 2000,
		})
		contributionSeedFill(t, st, contributionFillSpec{
			AccountKey: account, ExchangeID: "ex-p2", TraderID: "t1", TradeID: "c2", OrderID: "oc2",
			Action: "close_long", Quantity: 2, Price: 120, ExecMs: 3000,
		})
		contributionCloseAt(t, st, account, 3000)

		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
			ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
			NowMs:             4000,
		})
		require.NoError(t, err)
		row := contributionTraderSummary(t, summary, "t1")
		assert.False(t, row.AmountKnown)
		assert.Empty(t, row.Net)
		assert.Equal(t, ContributionStateUnknown, row.State)
		assert.NotEmpty(t, row.Gaps)
		assert.Equal(t, "missing_handover_mark", row.Gaps[0].Code)
	})

	t.Run("zero_event_open_pre_window_position", func(t *testing.T) {
		st := contributionStore(t)
		account := "acct-prewin-zeroev"
		lc, err := st.PositionManagement().ObservePosition(account, "BTCUSDT", "LONG", 3, 100, 112, 1000, LifecycleOriginExternal, 3000, 3000)
		require.NoError(t, err)
		contributionOpenPeriod(t, st, lc, "t1", 1000, 105, 1000, 3, "")

		summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
			ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 3000},
			NowMs:             3000,
		})
		require.NoError(t, err)
		// (112-105)*3 = 21 floating PnL.
		assert.Equal(t, "21", contributionTraderSummary(t, summary, "t1").Net)

		// Without fresh end mark, zero-event open position must report unknown rather than 0.
		require.NoError(t, st.GormDB().Model(&PositionLifecycle{}).Where("id = ?", lc.ID).Updates(map[string]any{
			"mark_price": 0, "mark_time": 0,
		}).Error)
		summaryUnknown, err := st.Contribution().Recalculate(ContributionRecalcRequest{
			ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 5000},
			NowMs:             5000,
		})
		require.NoError(t, err)
		row := contributionTraderSummary(t, summaryUnknown, "t1")
		assert.False(t, row.AmountKnown)
		assert.Empty(t, row.Net)
		assert.NotEmpty(t, row.Gaps)
	})
}
