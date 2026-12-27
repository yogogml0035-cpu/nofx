package manager

import (
	"context"
	"errors"
	"testing"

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
	tm := NewTraderManager()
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
	traderRow, err := env.st.Trader().GetByID(cfg.ID)
	require.NoError(t, err)
	assert.Equal(t, store.TraderDesiredStopped, traderRow.DesiredState)
}
