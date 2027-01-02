package manager

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"nofx/store"
)

func handoverEnvTrader(t *testing.T) (*authorityEnv, *TraderManager, *store.Trader) {
	t.Helper()
	env := newAuthorityEnv(t)
	ex := env.addExchange("key-handover", 58000903, "gate")
	env.addTrader("trader-handover", ex.ID, false)
	tm := newStoppedOnCleanupManager(t)
	require.NoError(t, tm.LoadUserTradersFromStore(env.st, authorityUser))
	return env, tm, mustTrader(t, env, "trader-handover")
}

// AC-02: the grant, the run intent and the handover are written in one
// transaction. The callback sees the grant through the same transaction.
func TestStartHandoverCommitsTheGrantWithTheHandover(t *testing.T) {
	env, tm, cfg := handoverEnvTrader(t)
	instance, err := tm.GetTrader(cfg.ID)
	require.NoError(t, err)

	var seen *store.AccountExecution
	authority, err := tm.StartHandover(context.Background(), env.st, cfg, instance,
		func(tx *gorm.DB, accountKey string, openPositions int) error {
			var grantErr error
			seen, grantErr = store.NewAccountExecutionStore(tx).Get(accountKey)
			return grantErr
		})
	require.NoError(t, err)
	require.NotNil(t, authority)
	require.NotNil(t, seen, "the grant is visible inside the handover transaction")
	assert.Equal(t, store.AccountExecutionGranted, seen.Status)
	assert.Equal(t, cfg.ID, seen.TraderID)
}

// AC-02: a failed handover write rolls the grant back with it, so nothing is
// handed over and the account is not left busy.
func TestStartHandoverRollsBackTheGrantWhenApplyFails(t *testing.T) {
	env, tm, cfg := handoverEnvTrader(t)
	instance, err := tm.GetTrader(cfg.ID)
	require.NoError(t, err)
	sentinel := errors.New("handover write failed")

	_, err = tm.StartHandover(context.Background(), env.st, cfg, instance,
		func(tx *gorm.DB, accountKey string, openPositions int) error {
			return sentinel
		})
	require.ErrorIs(t, err, sentinel)
	row, err := env.st.AccountExecution().Get(env.key("58000903"))
	require.NoError(t, err)
	assert.Nil(t, row, "the grant rolled back with the failed handover")
	events, err := env.st.AccountExecution().ListAudit(env.key("58000903"))
	require.NoError(t, err)
	assert.Empty(t, events, "the grant's audit rows rolled back with it")
	traderRow, err := env.st.Trader().GetByID(cfg.ID)
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredStopped, traderRow.DesiredState)
}

// AC-02: the start transaction leaves the same granted and superseded audit
// rows as a standalone grant, including the takeover of a holder that is gone.
func TestStartHandoverAuditsTheGrant(t *testing.T) {
	env, tm, cfg := handoverEnvTrader(t)
	key := env.key("58000903")
	// A crashed holder: its row is still granted but no live process holds it.
	stale, err := env.st.AccountExecution().Grant(key, authorityUser, "trader-crashed", false, time.Now(), 0)
	require.NoError(t, err)
	instance, err := tm.GetTrader(cfg.ID)
	require.NoError(t, err)

	authority, err := tm.StartHandover(context.Background(), env.st, cfg, instance,
		func(tx *gorm.DB, accountKey string, openPositions int) error { return nil })
	require.NoError(t, err)
	require.NotNil(t, authority)

	events, err := env.st.AccountExecution().ListAudit(key)
	require.NoError(t, err)
	require.Len(t, events, 3, "granted to the crashed holder, superseded, granted to the start")
	assert.Equal(t, store.AccountAuditSuperseded, events[1].Event)
	assert.Equal(t, "trader-crashed", events[1].TraderID, "the audit keeps who was superseded")
	assert.Equal(t, stale.Epoch, events[1].Epoch)
	assert.Equal(t, store.AccountAuditGranted, events[2].Event)
	assert.Equal(t, cfg.ID, events[2].TraderID)
	assert.Equal(t, stale.Epoch+1, events[2].Epoch)
}
