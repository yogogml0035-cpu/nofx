package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestContributionBuildSummarySkipsEmptyTraderIDBoundaryRow(t *testing.T) {
	rows := []contributionSnapshotRecord{
		{
			AccountKey: "acct-w4", SegmentKey: "boundary-only",
			SegmentKind: ContributionSegmentTrader, SegmentSource: ContributionSourceManagementPeriod,
			TraderID: "", FromMs: 1000, ToMs: 2000,
			AmountKnown: false, Complete: false, State: ContributionStateUnknown,
		},
		{
			AccountKey: "acct-w4", SegmentKey: "tr-1-seg",
			SegmentKind: ContributionSegmentTrader, SegmentSource: ContributionSourceManagementPeriod,
			TraderID: "trader-1", FromMs: 1000, ToMs: 2000,
			AmountKnown: true, Complete: true, State: ContributionStateKnown, Net: "12.5",
		},
		{
			AccountKey: "acct-w4", SegmentKey: "unattr-seg",
			SegmentKind: ContributionSegmentUnattributed, SegmentSource: ContributionSourceMissingHandover,
			FromMs: 1000, ToMs: 2000,
			AmountKnown: true, Complete: true, State: ContributionStateKnownUnattributed, Net: "3.0",
		},
	}

	summary := contributionBuildSummary(rows, ContributionQuery{AccountKey: "acct-w4", FromMs: 1000, ToMs: 2000})
	assert.Len(t, summary.Traders, 1, "empty TraderID boundary row must not populate summary.Traders")
	assert.Equal(t, "trader-1", summary.Traders[0].TraderID)
	assert.True(t, summary.Unattributed.Present, "known unattributed bucket must remain intact")
	assert.Equal(t, "3", summary.Unattributed.Net)
}
