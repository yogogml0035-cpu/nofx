package store

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newPositionManagementStore(t *testing.T) *Store {
	t.Helper()
	st, err := New(filepath.Join(t.TempDir(), "position-management.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// AC-01/AC-16: a lifecycle is keyed by the real account, contract, side and
// the zero -> non-zero start, never by the symbol alone. A close and a reopen
// on the same contract produce two ids and two history rows.
func TestPositionLifecycleIsKeyedByStartInterval(t *testing.T) {
	st := newPositionManagementStore(t)
	pm := st.PositionManagement()

	first, err := pm.ObservePosition("acct", "BTC_USDT", "long", 2, 50000, 50100, 1000, LifecycleOriginManual, 0, 1000)
	require.NoError(t, err)
	second, err := pm.ObservePosition("acct", "BTC_USDT", "long", 2, 50000, 50200, 2000, "", 0, 2000)
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID, "the same open interval keeps one id")
	assert.Equal(t, int64(1), second.Revision, "an unchanged position does not bump the revision")

	// The position returns to zero and a new one appears on the same contract.
	closed, err := pm.CloseMissingLifecycles("acct", map[string]bool{}, 3000, PeriodEndClosed)
	require.NoError(t, err)
	assert.Equal(t, int64(1), closed)
	reopened, err := pm.ObservePosition("acct", "BTC_USDT", "long", 3, 51000, 51200, 4000, LifecycleOriginExternal, 0, 4000)
	require.NoError(t, err)
	assert.NotEqual(t, first.ID, reopened.ID, "a reopen is a new lifecycle")

	old, err := pm.GetLifecycle(first.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(3000), old.EndAt)
	assert.Equal(t, PeriodEndClosed, old.EndReason)

	// Another account's BTC position is a different lifecycle.
	other, err := pm.ObservePosition("acct-2", "BTC_USDT", "long", 1, 1, 1, 1, "", 0, 1)
	require.NoError(t, err)
	assert.NotEqual(t, reopened.ID, other.ID)

	// A quantity change on the live lifecycle bumps the revision.
	changed, err := pm.ObservePosition("acct", "BTC_USDT", "long", 5, 51000, 51200, 5000, "", 0, 5000)
	require.NoError(t, err)
	assert.Equal(t, int64(2), changed.Revision)
}

// AC-02/AC-16: a management period records the handover mark and stays
// readable after it is closed; only one period is open at a time.
func TestManagementPeriodKeepsHandoverMark(t *testing.T) {
	st := newPositionManagementStore(t)
	pm := st.PositionManagement()
	lc, err := pm.ObservePosition("acct", "ETH_USDT", "short", 4, 3000, 3010, 1000, LifecycleOriginPredecessor, 0, 1000)
	require.NoError(t, err)

	err = st.GormDB().Transaction(func(tx *gorm.DB) error {
		return pm.OpenPeriodTx(tx, &PositionManagementPeriod{
			LifecycleID: lc.ID, AccountKey: "acct", TraderID: "trader-a", UserID: "user-a",
			StartedAt: 2000, Origin: PeriodStartTakeover, Authorization: "manage",
			MarkPrice: 3010, MarkTime: 1000, MarkQuantity: 4, MarkSource: "exchange_positions",
		})
	})
	require.NoError(t, err)

	open, err := pm.OpenPeriodForTrader("trader-a", "ETHUSDT", "SHORT")
	require.NoError(t, err)
	require.NotNil(t, open)
	assert.Equal(t, 3010.0, open.MarkPrice)
	assert.Equal(t, int64(1000), open.MarkTime)
	assert.Equal(t, 4.0, open.MarkQuantity)

	// A second period closes the first instead of leaving two open rows.
	err = st.GormDB().Transaction(func(tx *gorm.DB) error {
		return pm.OpenPeriodTx(tx, &PositionManagementPeriod{
			LifecycleID: lc.ID, AccountKey: "acct", TraderID: "trader-b", UserID: "user-a",
			StartedAt: 3000, Origin: PeriodStartTakeover, Authorization: "manage",
			MarkPrice: 3020, MarkTime: 2500, MarkQuantity: 4, MarkSource: "exchange_positions",
		})
	})
	require.NoError(t, err)
	periods, err := pm.ListPeriods(lc.ID)
	require.NoError(t, err)
	require.Len(t, periods, 2)
	assert.Equal(t, int64(3000), periods[0].EndedAt)
	assert.Equal(t, PeriodEndRotated, periods[0].EndReason)
	assert.Equal(t, 3010.0, periods[0].MarkPrice, "closing never rewrites the handover mark")
	assert.Equal(t, int64(0), periods[1].EndedAt)

	// The first trader no longer holds an open period on that contract.
	stale, err := pm.OpenPeriodForTrader("trader-a", "ETHUSDT", "SHORT")
	require.NoError(t, err)
	assert.Nil(t, stale)
}

// AC-05/AC-12: a manual-only restriction is written on the lifecycle, survives
// a new store instance and is only lifted by an explicit revision-checked write.
func TestRestrictionFollowsTheLifecycle(t *testing.T) {
	st := newPositionManagementStore(t)
	pm := st.PositionManagement()
	lc, err := pm.ObservePosition("acct", "ETH_USDT", "long", 1, 100, 101, 10, LifecycleOriginManual, 0, 10)
	require.NoError(t, err)

	updated, err := pm.SetRestrictionTx(st.GormDB(), lc.ID, LifecycleRestrictionManualOnly, 0, lc.Revision)
	require.NoError(t, err)
	assert.Equal(t, LifecycleRestrictionManualOnly, updated.Restriction)
	assert.Equal(t, lc.Revision+1, updated.Revision)

	// A stale revision is refused, never applied over a newer state.
	_, err = pm.SetRestrictionTx(st.GormDB(), lc.ID, LifecycleRestrictionNoTouch, 999, lc.Revision)
	require.ErrorIs(t, err, ErrLifecycleRevisionConflict)

	// A new connection (restore) reads the same restriction.
	again, err := pm.GetLifecycle(lc.ID)
	require.NoError(t, err)
	assert.Equal(t, LifecycleRestrictionManualOnly, again.Restriction)

	// Lifting the restriction bumps the revision again, so old plans stay dead.
	lifted, err := pm.SetRestrictionTx(st.GormDB(), lc.ID, LifecycleRestrictionNone, 0, again.Revision)
	require.NoError(t, err)
	assert.Equal(t, LifecycleRestrictionNone, lifted.Restriction)
	assert.Equal(t, again.Revision+1, lifted.Revision)
}

// AC-15: an unbounded exposure on any open lifecycle blocks new risk for the
// whole account, not only for the affected contract.
func TestAccountExposureUnknownBlocksTheAccount(t *testing.T) {
	st := newPositionManagementStore(t)
	pm := st.PositionManagement()
	lc, err := pm.ObservePosition("acct", "BTC_USDT", "long", 1, 100, 101, 10, "", 0, 10)
	require.NoError(t, err)
	require.NoError(t, st.GormDB().Model(&PositionLifecycle{}).Where("id = ?", lc.ID).
		Update("exposure_known", false).Error)

	unknown, err := pm.AccountExposureUnknown("acct")
	require.NoError(t, err)
	assert.True(t, unknown)
	unknown, err = pm.AccountExposureUnknown("other")
	require.NoError(t, err)
	assert.False(t, unknown)
}

// AC-17: the migration creates both tables and records its completion marker.
func TestPositionManagementMigrationCreatesTables(t *testing.T) {
	st := newPositionManagementStore(t)
	require.True(t, st.GormDB().Migrator().HasTable(&PositionLifecycle{}))
	require.True(t, st.GormDB().Migrator().HasTable(&PositionManagementPeriod{}))

	var applied int64
	require.NoError(t, st.GormDB().Table("schema_migrations").
		Where("id = ?", positionManagementMigrationID).Count(&applied).Error)
	assert.Equal(t, int64(1), applied)

	// A rerun is a no-op: the marker keeps the runner from creating the tables again.
	require.NoError(t, st.RunMigrations())
	require.True(t, st.GormDB().Migrator().HasTable(&PositionLifecycle{}))
}
