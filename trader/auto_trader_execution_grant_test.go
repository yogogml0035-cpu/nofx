package trader

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/kernel"
	"nofx/store"
	"nofx/trader/types"
)

// grantOpenExecution gives an AutoTrader the store and the granted account an
// autonomous open needs at the send edge (ticket 02 fixtures).
func grantOpenExecution(t *testing.T, at *AutoTrader) {
	t.Helper()
	if at.id == "" {
		at.id = "test-trader"
	}
	st, err := store.New(t.TempDir() + "/execution-grant.db")
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	at.store = st
	at.SetAccountKey("acct-" + at.id)
	_, err = st.AccountExecution().Grant(at.AccountKey(), at.userID, at.id, false, time.Now(), 0)
	require.NoError(t, err)
}

// AC-03: an autonomous open without a provable execution grant must never
// reach the exchange. This is the verifier's probe, ported as a regression test.
func TestProtectedOpenRefusedWithoutExecutionGrant(t *testing.T) {
	req := types.ProtectedOpenRequest{NotionalUSD: 100, StopLoss: 58000, TakeProfit: 63000}
	decision := &kernel.Decision{Symbol: "DOGEUSDT"}

	t.Run("no store", func(t *testing.T) {
		stub := &ownershipStub{}
		at := newOwnershipTrader(stub)

		_, err := at.dispatchProtectedOpen(stub, req, "LONG", decision)

		require.ErrorIs(t, err, store.ErrExecutionStale)
		assert.Empty(t, stub.openLongs, "the open must not reach the exchange")
		assert.Empty(t, stub.openShorts)
	})

	t.Run("empty account key", func(t *testing.T) {
		stub := &ownershipStub{}
		at := newOwnershipTrader(stub)
		st, err := store.New(t.TempDir() + "/empty-key.db")
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		at.store = st

		_, err = at.dispatchProtectedOpen(stub, req, "LONG", decision)

		require.ErrorIs(t, err, store.ErrExecutionStale)
		assert.Empty(t, stub.openLongs, "the open must not reach the exchange")
	})

	t.Run("grant lookup error", func(t *testing.T) {
		stub := &ownershipStub{}
		at := newOwnershipTrader(stub)
		st, err := store.New(t.TempDir() + "/lookup-error.db")
		require.NoError(t, err)
		require.NoError(t, st.Close()) // an unreadable account state proves no grant
		at.store = st
		at.SetAccountKey("acct-lookup-error")

		_, err = at.dispatchProtectedOpen(stub, req, "LONG", decision)

		require.ErrorIs(t, err, store.ErrExecutionStale)
		assert.Empty(t, stub.openLongs, "the open must not reach the exchange")
	})

	t.Run("grant missing", func(t *testing.T) {
		stub := &ownershipStub{}
		at := newOwnershipTrader(stub)
		st, err := store.New(t.TempDir() + "/grant-missing.db")
		require.NoError(t, err)
		t.Cleanup(func() { _ = st.Close() })
		at.store = st
		at.SetAccountKey("acct-grant-missing")

		_, err = at.dispatchProtectedOpen(stub, req, "LONG", decision)

		require.ErrorIs(t, err, store.ErrExecutionStale)
		assert.Empty(t, stub.openLongs, "the open must not reach the exchange")
		audits, err := st.AccountExecution().ListAudit("acct-grant-missing")
		require.NoError(t, err)
		require.Len(t, audits, 1, "the refusal must leave an audit row")
		assert.Equal(t, store.AccountAuditWriteRejected, audits[0].Event)
		assert.Equal(t, "open_long", audits[0].Action)
		assert.Contains(t, audits[0].Reason, "no execution grant")
	})
}
