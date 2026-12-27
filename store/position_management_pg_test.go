package store

import (
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// AC-17 on PostgreSQL: a fresh process creates the lifecycle, management-period
// and handover-mark storage through the registered migration, records the
// completion marker, and a second connection reads the same rows back.
// Skipped unless the harness points NOFX_TEST_PG_* at a disposable database.
func TestPositionManagementMigrationPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL migration test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	cfg := DBConfig{
		Type: DBTypePostgres, Host: host, Port: port, User: os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"), DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
	st, err := NewWithConfig(cfg)
	require.NoError(t, err)
	require.NoError(t, st.GormDB().Exec("DELETE FROM schema_migrations WHERE id = ?", positionManagementMigrationID).Error)
	require.NoError(t, st.GormDB().Exec("DROP TABLE IF EXISTS position_management_periods").Error)
	require.NoError(t, st.GormDB().Exec("DROP TABLE IF EXISTS position_lifecycles").Error)
	require.NoError(t, st.Close())

	// A fresh process runs the migration and records its marker.
	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })
	require.True(t, second.GormDB().Migrator().HasTable(&PositionLifecycle{}), "missing position_lifecycles")
	require.True(t, second.GormDB().Migrator().HasTable(&PositionManagementPeriod{}), "missing position_management_periods")
	var applied int64
	require.NoError(t, second.GormDB().Table("schema_migrations").
		Where("id = ?", positionManagementMigrationID).Count(&applied).Error)
	require.Equal(t, int64(1), applied)

	lifecycle, err := second.PositionManagement().ObservePosition("acct-pg", "BTC_USDT", "long",
		2, 50000, 50100, 1000, LifecycleOriginPredecessor, 0, 1000)
	require.NoError(t, err)
	require.NoError(t, second.PositionManagement().OpenPeriod(&PositionManagementPeriod{
		LifecycleID: lifecycle.ID, AccountKey: "acct-pg", TraderID: "trader-pg", UserID: "user-pg",
		StartedAt: 2000, Origin: PeriodStartTakeover, Authorization: "manage",
		MarkPrice: 50100, MarkTime: 1000, MarkQuantity: 2, MarkSource: "exchange_positions",
	}))

	// A second connection reads the same lifecycle, period and handover mark.
	third, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = third.Close() })
	readBack, err := third.PositionManagement().GetLifecycle(lifecycle.ID)
	require.NoError(t, err)
	require.NotNil(t, readBack)
	assert.Equal(t, "acct-pg", readBack.AccountKey)
	assert.Equal(t, "BTCUSDT", readBack.Contract)
	assert.Equal(t, "LONG", readBack.Side)
	assert.Equal(t, int64(1), readBack.Revision)
	periods, err := third.PositionManagement().ListPeriods(lifecycle.ID)
	require.NoError(t, err)
	require.Len(t, periods, 1)
	assert.Equal(t, "trader-pg", periods[0].TraderID)
	assert.Equal(t, 50100.0, periods[0].MarkPrice)
	assert.Equal(t, int64(1000), periods[0].MarkTime)
	assert.Equal(t, 2.0, periods[0].MarkQuantity)

	// The same migration does not run twice on the same database.
	require.NoError(t, third.RunMigrations())
	var count int64
	require.NoError(t, third.GormDB().Table("schema_migrations").
		Where("id = ?", positionManagementMigrationID).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}
