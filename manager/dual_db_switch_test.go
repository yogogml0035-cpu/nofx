package manager

import (
	"testing"

	"nofx/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadRefusesRecoveryWhenMigrationMarkerMissing(t *testing.T) {
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-unmigrated", 58000911, "gate")
	env.addTrader("tr-unmigrated", ex.ID, true)

	require.NoError(t, env.st.GormDB().Exec(`DELETE FROM schema_migrations WHERE id = ?`, "trader_runtime_state_v1").Error)

	tm := NewTraderManager()
	err := tm.LoadUserTradersFromStore(env.st, authorityUser)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "trader_runtime_state_v1")
	assert.Empty(t, tm.GetTraderIDs(), "missing migration marker must prevent any writer from loading")

	err = tm.LoadTradersFromStore(env.st)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "trader_runtime_state_v1")
	assert.Empty(t, tm.GetTraderIDs())
}

func TestLegacyConflictAndUnprovenVersionDoNotStart(t *testing.T) {
	env := newAuthorityEnv(t)
	exConflict := env.addExchange("key-conflict", 58000912, "gate")
	exUnproven := env.addExchange("key-unproven", 58000913, "gate")
	require.NoError(t, env.st.GormDB().Model(&store.Exchange{}).Where("id = ?", exConflict.ID).Update("account_key", "acct-conflict").Error)
	require.NoError(t, env.st.GormDB().Model(&store.Exchange{}).Where("id = ?", exUnproven.ID).Update("account_key", "acct-unproven").Error)
	env.addTrader("tr-conflict", exConflict.ID, false)
	env.addTrader("tr-unproven", exUnproven.ID, false)

	require.NoError(t, env.st.GormDB().Exec(`UPDATE traders SET desired_state = ?, runtime_status = ?, reason = ?, run_strategy_version = 0 WHERE id = ?`,
		store.TraderDesiredStopped, store.TraderRuntimeRestricted, store.TraderRuntimeStateMigrationReviewReason, "tr-conflict").Error)
	require.NoError(t, env.st.GormDB().Exec(`UPDATE traders SET desired_state = ?, runtime_status = ?, reason = '', run_strategy_version = 0 WHERE id = ?`,
		store.TraderDesiredRunning, store.TraderRuntimeRecovering, "tr-unproven").Error)
	require.NoError(t, env.st.GormDB().Exec(`DELETE FROM schema_migrations WHERE id = ?`, "recovery_state_v1").Error)
	require.NoError(t, env.st.RunMigrations())

	tm := NewTraderManager()
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	t.Cleanup(tm.StopAll)

	// Neither conflicted nor unproven trader may hold execution authority or run.
	for _, key := range []string{"acct-conflict", "acct-unproven"} {
		grant, err := env.st.AccountExecution().Get(key)
		require.NoError(t, err)
		assert.Nil(t, grant, "account %s must not be granted", key)
	}
	unproven, err := env.st.Trader().GetByID("tr-unproven")
	require.NoError(t, err)
	assert.Equal(t, store.TraderRuntimeRestricted, unproven.RuntimeStatus)
	assert.Equal(t, store.TraderStopReasonStrategyVersionUnproven, unproven.Reason)

	recovery, err := BuildWorkspaceRecovery(env.st, tm, authorityUser)
	require.NoError(t, err)
	assert.Equal(t, "restricted", recovery.Status)
	assert.GreaterOrEqual(t, recovery.ConflictCount, 2)
}
