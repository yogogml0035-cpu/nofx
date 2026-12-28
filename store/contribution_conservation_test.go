package store

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// AC-16: a fully evidenced account reconciles across trader, manual and
// unattributed buckets with no difference and no gap.
func TestContributionAC16ConservationMatchesAccountWhole(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac16-known"

	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "trader", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac16k", TradeID: "btc-open", OrderID: "o-btc-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac16k", TradeID: "btc-close", OrderID: "o-btc-close",
		Action: "close_long", Quantity: 1, Price: 104, ExecMs: 2000,
	})
	contributionCloseAt(t, st, account, 2000)

	manual := contributionCreateLifecycle(t, st, account, "ETHUSDT", "LONG", 100, 1000, LifecycleOriginExternal)
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac16k", TradeID: "eth-open", OrderID: "o-eth-open",
		Symbol: "ETHUSDT", Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac16k", TradeID: "eth-close", OrderID: "o-eth-close",
		Symbol: "ETHUSDT", Action: "close_long", Quantity: 1, Price: 102, ExecMs: 3000,
	})
	require.NoError(t, st.PositionManagement().CloseLifecycle(manual.ID, 3000, "manual_close"))

	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac16k", TradeID: "sol-orphan", OrderID: "o-sol-orphan",
		Symbol: "SOLUSDT", Action: "close_long", Quantity: 1, Price: 102, ExecMs: 1500,
		RealizedPnL: 2,
	})

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 4000},
		NowMs:             4000,
	})
	require.NoError(t, err)
	require.Len(t, summary.Conservation, 1)
	conservation := summary.Conservation[0]
	assert.True(t, conservation.Complete)
	assert.Equal(t, "8", conservation.ExpectedNet)
	assert.Equal(t, "8", conservation.ClassifiedNet)
	assert.Equal(t, "0", conservation.Difference)
	assert.Empty(t, conservation.Gaps)
}

// AC-16: an aggregate closed position with no per-fill evidence contributes to
// the whole-account total, so conservation fails and names that exact position.
func TestContributionAC16MissingEvidenceNamesExactID(t *testing.T) {
	st := contributionStore(t)
	account := "acct-ac16-gap"
	lc := contributionCreateLifecycle(t, st, account, "BTCUSDT", "LONG", 100, 1000, LifecycleOriginSelf)
	contributionOpenPeriod(t, st, lc, "trader", 1000, 100, 1000, 1, "")
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac16g", TradeID: "btc-open", OrderID: "o-btc-open",
		Action: "open_long", Quantity: 1, Price: 100, ExecMs: 1000,
	})
	contributionSeedFill(t, st, contributionFillSpec{
		AccountKey: account, ExchangeID: "ex-ac16g", TradeID: "btc-close", OrderID: "o-btc-close",
		Action: "close_long", Quantity: 1, Price: 104, ExecMs: 2000,
	})
	contributionCloseAt(t, st, account, 2000)

	require.NoError(t, st.GormDB().Create(&Exchange{
		ID: "ex-ac16-position", UserID: "user-contrib", Name: "ex-ac16-position",
		Type: "cex", ExchangeType: "gate", AccountKey: account,
	}).Error)
	position := &TraderPosition{
		TraderID: "legacy-trader", ExchangeID: "ex-ac16-position", ExchangeType: "gate",
		Symbol: "ETHUSDT", Side: "LONG", Status: PositionStatusClosed,
		EntryQuantity: 1, Quantity: 0, EntryPrice: 100, ExitPrice: 105,
		EntryTime: 1200, ExitTime: 1800, RealizedPnL: 5, GrossPnL: 5,
		NetPnL: 5, CreatedAt: 1200, UpdatedAt: 1800,
	}
	require.NoError(t, st.GormDB().Create(position).Error)

	summary, err := st.Contribution().Recalculate(ContributionRecalcRequest{
		ContributionQuery: ContributionQuery{AccountKey: account, FromMs: 1000, ToMs: 3000},
		NowMs:             3000,
	})
	require.NoError(t, err)
	require.Len(t, summary.Conservation, 1)
	conservation := summary.Conservation[0]
	assert.False(t, conservation.Complete)
	assert.Equal(t, "9", conservation.ExpectedNet)
	assert.Equal(t, "4", conservation.ClassifiedNet)
	assert.Equal(t, "5", conservation.Difference)
	require.NotEmpty(t, conservation.Gaps)
	var found bool
	for _, gap := range conservation.Gaps {
		if gap.EvidenceID == fmt.Sprintf("position:%d", position.ID) &&
			gap.Code == "missing_position_fill_evidence" {
			found = true
		}
	}
	assert.True(t, found, "conservation must name the exact missing evidence row: %+v", conservation.Gaps)
}
