package manager

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

// AC-04: restore reads the desire, not the running flag. A migrated row that
// wants to run but is only recovering is still restored under a fresh grant,
// and a trader that wants to stay stopped is never started.
func TestRestoreReadsTheDesireNotTheRunningFlag(t *testing.T) {
	t.Run("recovering row is restored", func(t *testing.T) {
		env := newAuthorityEnv(t)
		ex := env.addExchange("key-a", 58000903, "gate")
		env.addTrader("trader-a", ex.ID, true)
		require.NoError(t, env.st.Trader().MarkRecovering(authorityUser, "trader-a"))
		row, err := env.st.Trader().GetByID("trader-a")
		require.NoError(t, err)
		require.False(t, row.Running(), "test setup: the row is not running yet")

		tm := newStoppedOnCleanupManager(t)
		require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))

		waitAuthorityRunning(t, tm, "trader-a")
		row, err = env.st.Trader().GetByID("trader-a")
		require.NoError(t, err)
		assert.Equal(t, store.TraderDesiredRunning, row.DesiredState)
		assert.Equal(t, store.TraderRuntimeRunning, row.RuntimeStatus)
		assert.Equal(t, int64(2), row.RunID, "the restore opened the next batch after the adopted one (AC-03)")
		assert.Equal(t, "strategy-a", row.RunStrategyID)
		assert.Equal(t, int64(1), row.RunStrategyVersion, "the restore continues the adopted version")
	})

	t.Run("stopped row is not started", func(t *testing.T) {
		env := newAuthorityEnv(t)
		ex := env.addExchange("key-b", 58000904, "gate")
		env.addTrader("trader-b", ex.ID, false)

		tm := newStoppedOnCleanupManager(t)
		require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))

		assertNotRunning(t, tm, "trader-b")
		row, err := env.st.Trader().GetByID("trader-b")
		require.NoError(t, err)
		assert.Equal(t, store.TraderDesiredStopped, row.DesiredState)
		assert.Equal(t, store.TraderRuntimeStopped, row.RuntimeStatus)
		assert.Zero(t, row.RunID, "no batch is opened for a stopped trader")
	})
}

// AC-05: when an account is restricted because several traders want to run,
// each of them carries the reason on its own row while keeping the desire, so
// the workspace can show it and recovery can act on it.
func TestRestoreRestrictedAccountMarksTradersRestricted(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-a", 58000903, "gate")
	env.addTrader("trader-a", ex.ID, true)
	env.addTrader("trader-b", ex.ID, true)

	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	assertNotRunning(t, tm, "trader-a")
	assertNotRunning(t, tm, "trader-b")

	for _, id := range []string{"trader-a", "trader-b"} {
		row, err := env.st.Trader().GetByID(id)
		require.NoError(t, err)
		assert.Equal(t, store.TraderDesiredRunning, row.DesiredState, id)
		assert.Equal(t, store.TraderRuntimeRestricted, row.RuntimeStatus, id)
		assert.Equal(t, RestrictedMultipleDesiredRunning, row.Reason, id)
	}
	account, err := env.st.AccountExecution().Get(env.key("58000903"))
	require.NoError(t, err)
	require.NotNil(t, account)
	assert.Equal(t, store.AccountExecutionRestricted, account.Status)
	assert.Equal(t, RestrictedMultipleDesiredRunning, account.RestrictedReason)
	assert.Zero(t, env.fake.WriteCount("key-a"))
}
