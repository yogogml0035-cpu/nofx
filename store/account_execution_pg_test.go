package store

import (
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Two connections on one PostgreSQL database: the primary key and the row lock
// of the grant let exactly one trader take a fresh account, and the account
// moves to the next epoch after a revoke. Skipped unless the harness points
// NOFX_TEST_PG_* at a disposable database.
func TestAccountExecutionConcurrentGrantPostgres(t *testing.T) {
	host := os.Getenv("NOFX_TEST_PG_HOST")
	if host == "" {
		t.Skip("NOFX_TEST_PG_HOST not set; PostgreSQL account execution test skipped")
	}
	port, _ := strconv.Atoi(os.Getenv("NOFX_TEST_PG_PORT"))
	cfg := DBConfig{
		Type: DBTypePostgres, Host: host, Port: port, User: os.Getenv("NOFX_TEST_PG_USER"),
		Password: os.Getenv("NOFX_TEST_PG_PASSWORD"), DBName: os.Getenv("NOFX_TEST_PG_DB"), SSLMode: "disable",
	}
	first, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Close() })
	second, err := NewWithConfig(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })

	require.True(t, first.GormDB().Migrator().HasTable(&AccountExecution{}))
	require.True(t, first.GormDB().Migrator().HasTable(&AccountExecutionAudit{}))
	require.True(t, first.GormDB().Migrator().HasColumn(&Exchange{}, "AccountKey"), "exchanges gain the account key on PostgreSQL")
	require.True(t, first.GormDB().Migrator().HasColumn(&Exchange{}, "AccountKeyVerifiedAt"))

	const key = "gate:postgres:58000903"
	for _, exec := range []*AccountExecutionStore{first.AccountExecution(), second.AccountExecution()} {
		require.NoError(t, exec.db.Where("account_key = ?", key).Delete(&AccountExecution{}).Error)
		require.NoError(t, exec.db.Where("account_key = ?", key).Delete(&AccountExecutionAudit{}).Error)
	}

	var ok, busy, failed int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, exec := range []*AccountExecutionStore{first.AccountExecution(), second.AccountExecution()} {
		for j := 0; j < 10; j++ {
			wg.Add(1)
			go func(i, j int, exec *AccountExecutionStore) {
				defer wg.Done()
				<-start
				_, err := exec.Grant(key, "user-pg", "trader-"+strconv.Itoa(i)+"-"+strconv.Itoa(j), false, time.Now(), 0)
				switch {
				case err == nil:
					atomic.AddInt32(&ok, 1)
				case IsAccountBusy(err):
					atomic.AddInt32(&busy, 1)
				default:
					atomic.AddInt32(&failed, 1)
					t.Logf("unexpected postgres grant error: %v", err)
				}
			}(i, j, exec)
		}
	}
	close(start)
	wg.Wait()
	assert.Equal(t, int32(1), atomic.LoadInt32(&ok), "exactly one grant succeeds on a fresh account")
	assert.Equal(t, int32(19), atomic.LoadInt32(&busy), "every other trader sees the occupant")
	assert.Zero(t, atomic.LoadInt32(&failed))

	row, err := first.AccountExecution().Get(key)
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, AccountExecutionGranted, row.Status)
	assert.Equal(t, int64(1), row.Epoch)
	winner := row.TraderID

	// The primary key is a real unique key: a second row for the account is refused.
	dup := AccountExecution{AccountKey: key, UserID: "x", TraderID: "y", Status: AccountExecutionGranted}
	require.Error(t, first.GormDB().Create(&dup).Error, "account_key must be unique")

	require.NoError(t, first.AccountExecution().Revoke(key, winner, 1, "manual_stop"))
	next, err := second.AccountExecution().Grant(key, "user-pg", "trader-next", false, time.Now(), 0)
	require.NoError(t, err)
	assert.Equal(t, int64(2), next.Epoch, "a revoked account hands out the next epoch")
	t.Logf("postgres account grants ok=%d busy=%d failed=%d winner=%s epochs=%d->%d",
		ok, busy, failed, winner, 1, next.Epoch)
}
