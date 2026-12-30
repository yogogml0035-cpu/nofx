package agent

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader"
)

type noLivePriceManualAdapter struct {
	*uhta24ManualAdapter
}

func (s *noLivePriceManualAdapter) GetMarketPrice(string) (float64, error) {
	return 0, errors.New("live ticker feed unavailable")
}

func TestT05AC05EquityThresholdsAndLivePriceGate(t *testing.T) {
	t.Run("equity 1000: 249 normal, 250 large-only, 1001 rejected with zero writes", func(t *testing.T) {
		env := newUHTA24TestEnv(t)
		adapter := env.createExchange(t, "user-a", "ex-eq-249", "acct-eq-249", 1000)
		p249 := uhta24CreateProposal(t, env, "user-a",
			`{"action":"open_long","exchange_id":"ex-eq-249","symbol":"BTCUSDT","quantity":249,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
		require.NotEmpty(t, p249.Options)
		assert.Equal(t, ProposalOptionConfirm, p249.Options[0].Key)
		res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", p249.ProposalID, ProposalOptionConfirm, "", "zh")
		require.NoError(t, err)
		assert.Equal(t, store.IntentStageSent, res.Stage)
		open, _, _, _, _, _ := adapter.counts()
		assert.Equal(t, 1, open)

		env2 := newUHTA24TestEnv(t)
		adapter2 := env2.createExchange(t, "user-a", "ex-eq-250", "acct-eq-250", 1000)
		p250 := uhta24CreateProposal(t, env2, "user-a",
			`{"action":"open_long","exchange_id":"ex-eq-250","symbol":"BTCUSDT","quantity":250,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
		_, err = env2.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", p250.ProposalID, ProposalOptionConfirm, "", "zh")
		require.ErrorIs(t, err, ErrProposalInvalidOption)
		resLarge, err := env2.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", p250.ProposalID, ProposalOptionConfirmLarge, "", "zh")
		require.NoError(t, err)
		assert.Equal(t, store.IntentStageSent, resLarge.Stage)
		open2, _, _, _, _, _ := adapter2.counts()
		assert.Equal(t, 1, open2, "plain confirm sends zero; explicit confirm_large sends once")

		env3 := newUHTA24TestEnv(t)
		adapter3 := env3.createExchange(t, "user-a", "ex-eq-1001", "acct-eq-1001", 1000)
		raw := uhta24CallExecuteTrade(t, env3.agent, uhta24TradeCtx(), "user-a",
			`{"action":"open_long","exchange_id":"ex-eq-1001","symbol":"BTCUSDT","quantity":1001,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`)
		assert.Contains(t, raw, "exceeds hard safety cap")
		open3, _, _, _, _, _ := adapter3.counts()
		assert.Zero(t, open3, "1001 at equity 1000 must never reach exchange")
		assert.Zero(t, countUserProposals(t, env3, "user-a"))
	})

	t.Run("missing real-time price on open rejects with zero exchange writes and zero cards", func(t *testing.T) {
		env := newUHTA24TestEnv(t)
		exID := "ex-no-price-open"
		env.createExchange(t, "user-a", exID, "acct-no-price-open", 1000)
		baseAdapter := &uhta24ManualAdapter{
			venue: "gate", environment: "testnet", accountID: "acct-no-price-open",
			balance: 1000, balanceReadable: true, price: 0,
		}
		np := &noLivePriceManualAdapter{baseAdapter}
		prevProbe := buildTraderExchangeProbe
		buildTraderExchangeProbe = func(*store.Exchange, string) (trader.Trader, error) { return np, nil }
		t.Cleanup(func() { buildTraderExchangeProbe = prevProbe })

		for _, args := range []string{
			fmt.Sprintf(`{"action":"open_long","exchange_id":%q,"symbol":"BTCUSDT","quantity":0.01,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`, exID),
			fmt.Sprintf(`{"action":"open_long","exchange_id":%q,"symbol":"BTCUSDT","notional_usd":100,"leverage":5,"stop_loss":0.9,"take_profit":1.2}`, exID),
		} {
			raw := uhta24CallExecuteTrade(t, env.agent, uhta24TradeCtx(), "user-a", args)
			assert.NotContains(t, raw, `"status":"pending_confirmation"`, "open without real-time price must not create a card: %s", raw)
			assert.Contains(t, raw, "error", raw)
		}
		assert.Zero(t, np.openCalls, "zero exchange open writes when live price missing")
		assert.Zero(t, countUserProposals(t, env, "user-a"))
	})
}
