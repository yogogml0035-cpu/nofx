package store

import (
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A2/A3: one row per real account, a monotonic epoch per grant, and a live
// occupant that a second trader cannot displace.
func TestAccountExecutionGrantIsMonotonicAndExclusive(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "account-execution.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	exec := st.AccountExecution()
	const key = "gate:mainnet:58000903"
	checked := time.Date(2026, 12, 27, 1, 2, 3, 0, time.UTC)

	require.Nil(t, mustGet(t, exec, key), "an untouched account has no execution row")

	first, err := exec.Grant(key, "user-a", "trader-a", false, checked, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(1), first.Epoch)
	assert.Equal(t, AccountExecutionGranted, first.Status)
	assert.Equal(t, "user-a", first.UserID)
	assert.Equal(t, "trader-a", first.TraderID)
	assert.NotEmpty(t, first.RunBatch, "every grant gets its own run batch")
	require.NotNil(t, first.StateCheckedAt)
	assert.Equal(t, checked.UTC(), first.StateCheckedAt.UTC())

	_, err = exec.Grant(key, "user-a", "trader-b", false, checked, 0)
	require.ErrorIs(t, err, ErrAccountBusy)
	var busy *AccountBusyError
	require.ErrorAs(t, err, &busy)
	assert.Equal(t, "trader-a", busy.Occupant.TraderID)
	assert.Equal(t, "user-a", busy.Occupant.UserID)
	assert.Equal(t, int64(1), busy.Occupant.Epoch)

	require.NoError(t, exec.Revoke(key, "trader-a", 1, "manual_stop"))
	revoked := mustGet(t, exec, key)
	assert.Equal(t, AccountExecutionRevoked, revoked.Status)
	assert.Equal(t, "manual_stop", revoked.RevokedReason)
	assert.Equal(t, "trader-a", revoked.TraderID, "revoking keeps who held the account")

	second, err := exec.Grant(key, "user-a", "trader-b", false, checked, 0)
	require.NoError(t, err)
	assert.Equal(t, int64(2), second.Epoch, "a revoked account hands out the next epoch")
	assert.Equal(t, "trader-b", second.TraderID)
	assert.Nil(t, second.RevokedAt)

	// A late revoke from the previous epoch must not revoke the new holder.
	require.NoError(t, exec.Revoke(key, "trader-b", 1, "run_exited"))
	assert.Equal(t, AccountExecutionGranted, mustGet(t, exec, key).Status)
	require.NoError(t, exec.Revoke(key, "trader-a", 1, "run_exited"))
	assert.Equal(t, AccountExecutionGranted, mustGet(t, exec, key).Status)

	// Restricting never displaces a live runner.
	require.NoError(t, exec.Restrict(key, "multiple_desired_running", nil, 2))
	assert.Equal(t, AccountExecutionGranted, mustGet(t, exec, key).Status)

	require.NoError(t, exec.Revoke(key, "trader-b", 2, "manual_stop"))
	require.NoError(t, exec.Restrict(key, "multiple_desired_running", &checked, 2))
	restricted := mustGet(t, exec, key)
	assert.Equal(t, AccountExecutionRestricted, restricted.Status)
	assert.Equal(t, "multiple_desired_running", restricted.RestrictedReason)
	assert.Equal(t, int64(2), restricted.Epoch, "restricting grants nobody a new epoch")

	third, err := exec.Grant(key, "user-a", "trader-a", false, checked, 0)
	require.NoError(t, err, "a restricted account can still be granted explicitly")
	assert.Equal(t, int64(3), third.Epoch)
	assert.Empty(t, third.RestrictedReason)

	events, err := exec.ListAudit(key)
	require.NoError(t, err)
	var got []string
	for _, e := range events {
		got = append(got, e.Event)
	}
	assert.Equal(t, []string{"granted", "start_rejected", "revoked", "granted", "revoked", "restricted", "granted"}, got)
}

// A stale holder's row must not block the process that now owns the account
// lock: the takeover bumps the epoch and keeps the trail.
func TestAccountExecutionTakeoverSupersedesStaleHolder(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "account-execution.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	exec := st.AccountExecution()
	const key = "gate:mainnet:1"

	_, err = exec.Grant(key, "user-a", "trader-a", false, time.Now(), 0)
	require.NoError(t, err)
	taken, err := exec.Grant(key, "user-b", "trader-b", true, time.Now(), 1)
	require.NoError(t, err)
	assert.Equal(t, int64(2), taken.Epoch)
	assert.Equal(t, "trader-b", taken.TraderID)

	events, err := exec.ListAudit(key)
	require.NoError(t, err)
	require.Len(t, events, 3)
	assert.Equal(t, "superseded", events[1].Event)
	assert.Equal(t, "trader-a", events[1].TraderID, "the audit keeps who was superseded")
	assert.Equal(t, "granted", events[2].Event)
	assert.Equal(t, int64(2), events[2].Epoch)
}

// Two connections on one SQLite file: the short write transaction plus the
// conditional update let exactly one trader take a fresh account.
func TestAccountExecutionConcurrentGrantOnOneSQLiteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.db")
	first, err := New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Close() })
	second, err := New(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })

	const key = "gate:mainnet:shared"
	var ok, busy, failed int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, handle := range []*AccountExecutionStore{first.AccountExecution(), second.AccountExecution()} {
		for j := 0; j < 8; j++ {
			wg.Add(1)
			go func(i, j int, exec *AccountExecutionStore) {
				defer wg.Done()
				<-start
				_, err := exec.Grant(key, "user-a", fmt.Sprintf("trader-%d-%d", i, j), false, time.Now(), 0)
				switch {
				case err == nil:
					atomic.AddInt32(&ok, 1)
				case IsAccountBusy(err):
					atomic.AddInt32(&busy, 1)
				default:
					atomic.AddInt32(&failed, 1)
					t.Logf("unexpected grant error: %v", err)
				}
			}(i, j, handle)
		}
	}
	close(start)
	wg.Wait()

	assert.Equal(t, int32(1), atomic.LoadInt32(&ok), "exactly one grant may succeed")
	assert.Equal(t, int32(15), atomic.LoadInt32(&busy), "every other grant sees the occupant")
	assert.Zero(t, atomic.LoadInt32(&failed))
	row := mustGet(t, first.AccountExecution(), key)
	require.NotNil(t, row)
	assert.Equal(t, int64(1), row.Epoch)
	assert.Equal(t, AccountExecutionGranted, row.Status)
}

func mustGet(t *testing.T, exec *AccountExecutionStore, key string) *AccountExecution {
	t.Helper()
	row, err := exec.Get(key)
	require.NoError(t, err)
	return row
}

// A3a/A3b: once a newer epoch exists or the grant is revoked, every write of
// the old instance is refused and audited; the current epoch keeps writing.
func TestExecutionAuthorityRejectsStaleEpochWrites(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "authority.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	exec := st.AccountExecution()
	const key = "gate:mainnet:auth"

	first, err := exec.Grant(key, "user-a", "trader-a", false, time.Now(), 0)
	require.NoError(t, err)
	old := exec.Authority(first)
	require.NoError(t, old.AuthorizeWrite("POST /futures/usdt/orders"), "the current epoch may write")

	require.NoError(t, old.Revoke("manual_stop"))
	require.ErrorIs(t, old.AuthorizeWrite("POST /futures/usdt/orders"), ErrExecutionStale)
	require.ErrorIs(t, old.AuthorizeWrite("DELETE /futures/usdt/orders/1"), ErrExecutionStale)

	second, err := exec.Grant(key, "user-a", "trader-b", false, time.Now(), 0)
	require.NoError(t, err)
	require.Equal(t, int64(2), second.Epoch)
	current := exec.Authority(second)
	require.NoError(t, current.AuthorizeWrite("PUT /futures/usdt/orders/2"), "the new holder may write")
	require.ErrorIs(t, old.AuthorizeWrite("POST /futures/usdt/price_orders"), ErrExecutionStale,
		"a revoked instance stays rejected even after a new grant exists")

	events, err := exec.ListAudit(key)
	require.NoError(t, err)
	var rejected []AccountExecutionAudit
	for _, e := range events {
		if e.Event == AccountAuditWriteRejected {
			rejected = append(rejected, e)
		}
	}
	require.Len(t, rejected, 3, "every rejected write leaves an audit row")
	assert.Equal(t, "DELETE /futures/usdt/orders/1", rejected[1].Action)
	assert.Equal(t, "trader-a", rejected[0].TraderID)
	assert.Equal(t, int64(1), rejected[0].Epoch)
}

// A3a: the epoch alone retires a previous grant of the same trader, which is
// what a restart of one trader looks like to the account row.
func TestExecutionAuthorityRejectsThePreviousEpochOfTheSameTrader(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "authority.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	exec := st.AccountExecution()
	const key = "gate:mainnet:same-trader"

	first, err := exec.Grant(key, "user-a", "trader-a", false, time.Now(), 0)
	require.NoError(t, err)
	old := exec.Authority(first)
	require.NoError(t, old.AuthorizeWrite("POST /futures/usdt/orders"), "epoch 1 may write")

	second, err := exec.Grant(key, "user-a", "trader-a", false, time.Now(), 0)
	require.NoError(t, err)
	require.Equal(t, int64(2), second.Epoch)
	require.ErrorIs(t, old.AuthorizeWrite("POST /futures/usdt/orders"), ErrExecutionStale,
		"the same trader's previous epoch is still stale")
}

// A1: the key follows the real account (venue, endpoint host, account id), not
// the credential or the configuration. Digests are literals from shasum.
func TestDeriveAccountKeyFollowsTheRealAccount(t *testing.T) {
	assert.Equal(t, "6033e1f3f62887e4eb16bc63bfb7f277196aab12e2a6741610bb7c60e8ebc3d0",
		DeriveAccountKey("gate", "api.gateio.ws", "58000903"))
	assert.Equal(t, "6033e1f3f62887e4eb16bc63bfb7f277196aab12e2a6741610bb7c60e8ebc3d0",
		DeriveAccountKey("Gate", "API.gateio.ws", "58000903"), "venue and host are case-insensitive")
	assert.Equal(t, "3ca760547e0e24ecff9f41c54901c910a8771524004a2231693124e80fc4eea7",
		DeriveAccountKey("gate", "api.gateio.ws", "58000904"), "another sub-account is another key")
	assert.NotEqual(t, DeriveAccountKey("gate", "api.gateio.ws", "1"), DeriveAccountKey("gate", "fx-api-testnet.gateio.ws", "1"),
		"the same id on another endpoint environment is another account")
	assert.Empty(t, DeriveAccountKey("gate", "", "1"), "an unconfirmed environment yields no key")
}

// A1: every credential configuration keeps its own reference to the account key.
func TestExchangeAccountKeyRoundTrip(t *testing.T) {
	st, err := New(filepath.Join(t.TempDir(), "exchange-key.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	db := st.GormDB()
	for _, id := range []string{"exchange-primary", "exchange-backup"} {
		require.NoError(t, db.Create(&Exchange{
			ID: id, UserID: "user-1", Name: "gate " + id, Type: "cex", ExchangeType: "gate", Enabled: true,
		}).Error)
	}
	verified := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	for _, id := range []string{"exchange-primary", "exchange-backup"} {
		require.NoError(t, st.Exchange().SetAccountKey("user-1", id, "shared-key", verified))
	}
	for _, id := range []string{"exchange-primary", "exchange-backup"} {
		row, err := st.Exchange().GetByID("user-1", id)
		require.NoError(t, err)
		assert.Equal(t, "shared-key", row.AccountKey)
		require.NotNil(t, row.AccountKeyVerifiedAt)
		assert.Equal(t, verified, *row.AccountKeyVerifiedAt)
	}
	require.NoError(t, st.Exchange().SetAccountKey("user-1", "exchange-backup", "", verified))
	cleared, err := st.Exchange().GetByID("user-1", "exchange-backup")
	require.NoError(t, err)
	assert.Empty(t, cleared.AccountKey)
	assert.Error(t, st.Exchange().SetAccountKey("someone-else", "exchange-primary", "x", verified), "another user cannot rebind the identity")
}
