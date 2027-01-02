package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

type hedgeManualAdapter struct {
	*uhta24ManualAdapter
	hmu                sync.Mutex
	positionsList      []map[string]interface{}
	longProt           types.PositionProtection
	shortProt          types.PositionProtection
	priceVal           float64
	reads              int
	writes             int
	writeSides         []string
	protectionSideArgs []string
	lastUpdateReq      types.ProtectionUpdateRequest
	lastTrailReq       types.TrailingStopRequest
}

func (h *hedgeManualAdapter) GetBalance() (map[string]interface{}, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.reads++
	return map[string]interface{}{
		"totalWalletBalance": 1000.0, "totalUnrealizedProfit": 0.0,
		"availableBalance": 1000.0, "totalEquity": 1000.0,
	}, nil
}

func (h *hedgeManualAdapter) GetPositions() ([]map[string]interface{}, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.reads++
	out := make([]map[string]interface{}, 0, len(h.positionsList))
	for _, p := range h.positionsList {
		cp := make(map[string]interface{}, len(p))
		for k, v := range p {
			cp[k] = v
		}
		out = append(out, cp)
	}
	return out, nil
}

func (h *hedgeManualAdapter) GetMarketPrice(string) (float64, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.reads++
	if h.priceVal <= 0 {
		return 0, fmt.Errorf("live price unavailable")
	}
	return h.priceVal, nil
}

func (h *hedgeManualAdapter) PositionProtection(_ string, side string) (types.PositionProtection, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.reads++
	s := normalizeManualSideForTest(side)
	h.protectionSideArgs = append(h.protectionSideArgs, s)
	if s == "short" {
		return h.shortProt, nil
	}
	return h.longProt, nil
}

func normalizeManualSideForTest(side string) string {
	if side == "SHORT" || side == "short" {
		return "short"
	}
	return "long"
}

func (h *hedgeManualAdapter) OpenLongProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.writes++
	h.writeSides = append(h.writeSides, "long")
	return types.ProtectedOpenResult{OrderID: "ol-t05", FillPrice: h.priceVal, Quantity: req.NotionalUSD / h.priceVal, StopLoss: req.StopLoss, TakeProfit: req.TakeProfit}, nil
}

func (h *hedgeManualAdapter) OpenShortProtected(req types.ProtectedOpenRequest) (types.ProtectedOpenResult, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.writes++
	h.writeSides = append(h.writeSides, "short")
	return types.ProtectedOpenResult{OrderID: "os-t05", FillPrice: h.priceVal, Quantity: req.NotionalUSD / h.priceVal, StopLoss: req.StopLoss, TakeProfit: req.TakeProfit}, nil
}

func (h *hedgeManualAdapter) VerifyOrderProtection(string, string) error { return nil }

func (h *hedgeManualAdapter) CloseLong(string, float64) (map[string]interface{}, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.writes++
	h.writeSides = append(h.writeSides, "long")
	return map[string]interface{}{"orderId": "cl-t05", "status": "FILLED"}, nil
}

func (h *hedgeManualAdapter) CloseShort(string, float64) (map[string]interface{}, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.writes++
	h.writeSides = append(h.writeSides, "short")
	return map[string]interface{}{"orderId": "cs-t05", "status": "FILLED"}, nil
}

func (h *hedgeManualAdapter) PartialCloseStatus(string, string) (types.PartialCloseStatus, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.reads++
	return types.PartialCloseStatus{Supported: true, Contracts: "10", SizeStep: "0.1"}, nil
}

func (h *hedgeManualAdapter) ClosePartial(req types.PartialCloseRequest) (types.PartialCloseResult, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.writes++
	h.writeSides = append(h.writeSides, normalizeManualSideForTest(req.Side))
	return types.PartialCloseResult{OrderID: "pc-t05", Quantity: 0.5, Remaining: "1"}, nil
}

func (h *hedgeManualAdapter) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.writes++
	h.writeSides = append(h.writeSides, normalizeManualSideForTest(req.Side))
	h.lastUpdateReq = req
	return types.ProtectionUpdateResult{OrderID: "upd-t05", Kind: req.Kind, NewPrice: req.Price, Status: "applied"}, nil
}

func (h *hedgeManualAdapter) SetTrailingStop(req types.TrailingStopRequest) (types.TrailingStopResult, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.writes++
	side := normalizeManualSideForTest(req.Side)
	h.writeSides = append(h.writeSides, side)
	h.lastTrailReq = req
	return types.TrailingStopResult{OrderID: "tr-t05"}, nil
}

func (h *hedgeManualAdapter) CancelTrailingStop(_ string, side string) ([]string, error) {
	h.hmu.Lock()
	defer h.hmu.Unlock()
	h.writes++
	h.writeSides = append(h.writeSides, normalizeManualSideForTest(side))
	return []string{"tr-t05"}, nil
}

func (h *hedgeManualAdapter) ListTrailingStops(string) ([]types.TrailingStopView, error) {
	return nil, nil
}

func newT05WebHedgeEnv(t *testing.T) (*uhta24TestEnv, *hedgeManualAdapter, string) {
	t.Helper()
	env := newUHTA24TestEnv(t)
	h := &hedgeManualAdapter{
		uhta24ManualAdapter: &uhta24ManualAdapter{
			venue: "gate", environment: "testnet", accountID: "acct-hedge-t05",
			balance: 1000, balanceReadable: true, price: 100,
		},
		priceVal: 100,
		positionsList: []map[string]interface{}{
			{"symbol": "ETH_USDT", "side": "long", "positionAmt": 2.0, "entryPrice": 100.0, "markPrice": 100.0, "leverage": 5},
			{"symbol": "ETH_USDT", "side": "short", "positionAmt": 1.5, "entryPrice": 100.0, "markPrice": 100.0, "leverage": 5},
		},
		longProt:  types.PositionProtection{Status: types.ProtectionStatusBothActive, Known: true, CoverageValid: true, StopLoss: 90, TakeProfit: 130, PositionQuantity: 2.0, StopLossCoveredQuantity: 2.0, TakeProfitCoveredQuantity: 2.0},
		shortProt: types.PositionProtection{Status: types.ProtectionStatusBothActive, Known: true, CoverageValid: true, StopLoss: 110, TakeProfit: 80, PositionQuantity: 1.5, StopLossCoveredQuantity: 1.5, TakeProfitCoveredQuantity: 1.5},
	}
	exID := "ex-hedge-t05"
	env.createExchange(t, "user-a", exID, "acct-hedge-t05", 1000)
	require.NoError(t, env.store.GormDB().Model(&store.Exchange{}).Where("id = ?", exID).Update("account_key", "acct-hedge-t05-key").Error)
	prevProbe := buildTraderExchangeProbe
	buildTraderExchangeProbe = func(*store.Exchange, string) (trader.Trader, error) { return h, nil }
	t.Cleanup(func() { buildTraderExchangeProbe = prevProbe })
	return env, h, exID
}

func countUserProposals(t *testing.T, env *uhta24TestEnv, userID string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, env.store.GormDB().Model(&store.ActionProposal{}).Where("user_id = ?", userID).Count(&n).Error)
	return n
}

func TestT05WebNonOpenRequiresExplicitPositionSideBeforeExchangeIO(t *testing.T) {
	env, h, exID := newT05WebHedgeEnv(t)
	cases := map[string]string{
		"close_long":           `"quantity":0`,
		"close_short":          `"quantity":0`,
		"close_long_partial":   `"close_percent":50`,
		"close_short_partial":  `"close_percent":50`,
		"update_stop_loss":     `"stop_loss":95`,
		"update_take_profit":   `"take_profit":135`,
		"set_trailing_stop":    `"trailing_offset_pct":1.0,"trailing_activation_price":110`,
		"cancel_trailing_stop": `{}`,
	}
	for action, extra := range cases {
		t.Run(action, func(t *testing.T) {
			sep := ","
			if extra == "{}" {
				sep = ""
				extra = ""
			}
			args := fmt.Sprintf(`{"action":%q,"exchange_id":%q,"symbol":"ETHUSDT"%s%s}`, action, exID, sep, extra)
			readsBefore := h.reads
			cardsBefore := countUserProposals(t, env, "user-a")

			raw := uhta24CallExecuteTrade(t, env.agent, uhta24TradeCtx(), "user-a", args)
			assert.Contains(t, raw, "position_side", "missing position_side must be named in the rejection: %s", raw)
			var decoded map[string]any
			require.NoError(t, json.Unmarshal([]byte(raw), &decoded), raw)
			assert.NotEqual(t, "pending_confirmation", decoded["status"], "missing position_side must not create a card: %s", raw)
			assert.Equal(t, readsBefore, h.reads, "missing position_side must fail before any exchange read")
			assert.Zero(t, h.writes, "missing position_side must never write to the exchange")
			assert.Equal(t, cardsBefore, countUserProposals(t, env, "user-a"), "missing position_side creates zero cards")
		})
	}
}

func TestT05WebNonOpenBindsExplicitSideOnHedgeAccount(t *testing.T) {
	cases := []struct {
		name string
		args string
	}{
		{"close_short", `"action":"close_short","position_side":"short","quantity":0`},
		{"close_short_partial", `"action":"close_short_partial","position_side":"short","close_percent":40`},
		{"update_stop_loss", `"action":"update_stop_loss","position_side":"short","stop_loss":105`},
		{"update_take_profit", `"action":"update_take_profit","position_side":"short","take_profit":78`},
		{"set_trailing_stop", `"action":"set_trailing_stop","position_side":"short","trailing_offset_pct":1.2,"trailing_activation_price":95,"trailing_price_type":"mark"`},
		{"cancel_trailing_stop", `"action":"cancel_trailing_stop","position_side":"short"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, h, exID := newT05WebHedgeEnv(t)
			proposal := uhta24CreateProposal(t, env, "user-a",
				fmt.Sprintf(`{%s,"exchange_id":%q,"symbol":"ETHUSDT"}`, tc.args, exID))
			row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", proposal.ProposalID)
			require.NoError(t, err)
			var specMap map[string]any
			require.NoError(t, json.Unmarshal([]byte(row.ArgsJSON), &specMap), row.ArgsJSON)
			assert.Equal(t, "short", specMap["position_side"], "card must bind explicit short side, not first symbol position")
			assert.Equal(t, 1.5, specMap["position_quantity"], "card binds the short position quantity 1.5, not long 2.0")
			require.NotEmpty(t, specMap["lifecycle_id"])

			opt := ProposalOptionConfirm
			for _, o := range proposal.Options {
				if o.Key == ProposalOptionConfirm {
					opt = o.Key
				}
			}
			h.writeSides = nil
			res, err := env.agent.ConfirmProposal(uhta24TradeCtx(), "user-a", proposal.ProposalID, opt, "", "zh")
			require.NoError(t, err)
			require.Equal(t, store.IntentStageSent, res.Stage, "execution result: %+v", res.Result)
			assert.Equal(t, []string{"short"}, h.writeSides, "exactly one exchange write on short side only")
		})
	}

	t.Run("contradictory close_long with short side rejected", func(t *testing.T) {
		env, h, exID := newT05WebHedgeEnv(t)
		raw := uhta24CallExecuteTrade(t, env.agent, uhta24TradeCtx(), "user-a",
			fmt.Sprintf(`{"action":"close_long","position_side":"short","exchange_id":%q,"symbol":"ETHUSDT"}`, exID))
		assert.NotContains(t, raw, `"status":"pending_confirmation"`, raw)
		assert.Zero(t, h.writes)
	})
}

func TestT05WebNonOpenRejectsCallerStaleLifecycleAndQuantity(t *testing.T) {
	env, h, exID := newT05WebHedgeEnv(t)
	_ = h
	first := uhta24CreateProposal(t, env, "user-a",
		fmt.Sprintf(`{"action":"close_short","position_side":"short","exchange_id":%q,"symbol":"ETHUSDT","quantity":0}`, exID))
	row, err := env.store.ActionProposal().GetForUser(context.Background(), "user-a", first.ProposalID)
	require.NoError(t, err)
	var spec map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.ArgsJSON), &spec))
	oldLcID := spec["lifecycle_id"].(string)
	accountKey := spec["account_key"].(string)

	nowMs := time.Now().UTC().UnixMilli() + 1000
	require.NoError(t, env.store.PositionManagement().CloseLifecycle(oldLcID, nowMs, "reopen_test"))
	newLc, err := env.store.PositionManagement().ObservePosition(
		accountKey, "ETHUSDT", "SHORT", 1.5, 100, 100, nowMs+1, store.LifecycleOriginExternal, nowMs, nowMs+1,
	)
	require.NoError(t, err)
	require.NotEqual(t, oldLcID, newLc.ID)

	for _, tc := range []struct {
		name  string
		extra string
	}{
		{"stale lifecycle_id", fmt.Sprintf(`"lifecycle_id":%q`, oldLcID)},
		{"stale lifecycle_revision", fmt.Sprintf(`"lifecycle_id":%q,"lifecycle_revision":%d`, newLc.ID, newLc.Revision+3)},
		{"revision alias mismatch", fmt.Sprintf(`"lifecycle_id":%q,"revision":%d`, newLc.ID, newLc.Revision+7)},
		{"wrong position_quantity", fmt.Sprintf(`"lifecycle_id":%q,"position_quantity":99`, newLc.ID)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cardsBefore := countUserProposals(t, env, "user-a")
			writesBefore := h.writes
			raw := uhta24CallExecuteTrade(t, env.agent, uhta24TradeCtx(), "user-a",
				fmt.Sprintf(`{"action":"close_short","position_side":"short","exchange_id":%q,"symbol":"ETHUSDT",%s}`, exID, tc.extra))
			var decoded map[string]any
			require.NoError(t, json.Unmarshal([]byte(raw), &decoded), raw)
			assert.NotEqual(t, "pending_confirmation", decoded["status"], "stale identity must not create a fresh card: %s", raw)
			assert.Equal(t, cardsBefore, countUserProposals(t, env, "user-a"))
			assert.Equal(t, writesBefore, h.writes)
		})
	}
}

func TestT05ExecuteExternalManualTradeRejectsReopenedAndMissingSide(t *testing.T) {
	env, h, exID := newT05WebHedgeEnv(t)
	exRow := mustLoadExchange(t, env, "user-a", exID)
	exRow.AccountKey = "acct-hedge-t05-key"
	nowMs := time.Now().UTC().UnixMilli()
	lc1, err := env.store.PositionManagement().ObservePosition(
		exRow.AccountKey, "ETHUSDT", "SHORT", 1.5, 100, 100, nowMs, store.LifecycleOriginExternal, nowMs, nowMs,
	)
	require.NoError(t, err)
	require.NoError(t, env.store.PositionManagement().CloseLifecycle(lc1.ID, nowMs+10, "exchange_close"))
	lc2, err := env.store.PositionManagement().ObservePosition(
		exRow.AccountKey, "ETHUSDT", "SHORT", 1.5, 100, 100, nowMs+20, store.LifecycleOriginExternal, nowMs+20, nowMs+20,
	)
	require.NoError(t, err)
	require.NotEqual(t, lc1.ID, lc2.ID)

	t.Run("reopened same-side same-qty position is not closed by old card", func(t *testing.T) {
		before := h.writes
		_, err := env.agent.ExecuteExternalManualTrade(context.Background(), "user-a", "prop_t05_reopened_bridge", "confirm", ExternalManualTradeRequest{
			ExchangeID: exID, AccountKey: exRow.AccountKey, Action: "close_short", Symbol: "ETHUSDT",
			Quantity: 1.5, PositionSide: "short", LifecycleID: lc1.ID, LifecycleRevision: lc1.Revision,
			PositionQuantity: 1.5, PositionEntryPrice: 100, ReferencePrice: 100, EstimatedNotional: 150,
			EquityAtProposal: 1000, AvailableBalance: 1000,
		})
		require.Error(t, err, "stale card lifecycle must not close reopened position")
		assert.Equal(t, before, h.writes, "zero exchange writes on reopened position")
	})

	t.Run("missing position_side on non-open external trade is rejected", func(t *testing.T) {
		before := h.writes
		_, err := env.agent.ExecuteExternalManualTrade(context.Background(), "user-a", "prop_t05_missing_side_bridge", "confirm", ExternalManualTradeRequest{
			ExchangeID: exID, AccountKey: exRow.AccountKey, Action: "close_short", Symbol: "ETHUSDT",
			Quantity: 1.5, ReferencePrice: 100, EstimatedNotional: 150,
			EquityAtProposal: 1000, AvailableBalance: 1000,
		})
		require.Error(t, err)
		assert.Equal(t, before, h.writes)
	})

	t.Run("current identity succeeds and closes short once", func(t *testing.T) {
		before := h.writes
		h.writeSides = nil
		payload, err := env.agent.ExecuteExternalManualTrade(context.Background(), "user-a", "prop_t05_fresh_bridge", "confirm", ExternalManualTradeRequest{
			ExchangeID: exID, AccountKey: exRow.AccountKey, Action: "close_short", Symbol: "ETHUSDT",
			Quantity: 1.5, PositionSide: "short", LifecycleID: lc2.ID, LifecycleRevision: lc2.Revision,
			PositionQuantity: 1.5, PositionEntryPrice: 100, ReferencePrice: 100, EstimatedNotional: 150,
			EquityAtProposal: 1000, AvailableBalance: 1000,
		})
		require.NoError(t, err)
		assert.Equal(t, before+1, h.writes)
		assert.Equal(t, []string{"short"}, h.writeSides)
		assert.NotEmpty(t, payload)
	})
}
