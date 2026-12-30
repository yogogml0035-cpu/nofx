package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"nofx/canonical"
	"nofx/store"
)

// ExternalManualTradeRequest carries the confirmed manual-trade snapshot from
// an external confirmed channel (such as Telegram) into the shared execution
// coordinator and manual-trade executor.
type ExternalManualTradeRequest struct {
	ExchangeID        string
	AccountKey        string
	Action            string
	Symbol            string
	Quantity          float64
	NotionalUSD       float64
	ClosePercent      float64
	Leverage          int
	StopLoss          float64
	TakeProfit        float64
	EquityAtProposal  float64
	AvailableBalance  float64
	ReferencePrice    float64
	EstimatedNotional float64
	RequiresLarge     bool
}

// ExecuteExternalManualTrade routes an already-confirmed external manual-trade
// proposal through the same account identity verification, authority check,
// risk validation, ExecutionIntent prepare, and DispatchTradeProposal pipeline
// used by the web manual-trade executor.
func (a *Agent) ExecuteExternalManualTrade(
	ctx context.Context,
	userID, proposalID, option string,
	input ExternalManualTradeRequest,
) (map[string]any, error) {
	if a == nil || a.store == nil || a.config == nil {
		return nil, errors.New("manual trade executor is not configured")
	}
	if !a.config.AllowTradeExecution {
		return nil, errors.New("manual trade execution is disabled")
	}
	if strings.TrimSpace(proposalID) == "" {
		return nil, errors.New("manual trade proposal id is required")
	}
	if strings.TrimSpace(input.ExchangeID) == "" || strings.TrimSpace(input.AccountKey) == "" {
		return nil, errors.New("verified exchange_id and account_key are required")
	}
	action := strings.ToLower(strings.TrimSpace(input.Action))
	symbol := canonical.Symbol(input.Symbol)
	if action == "" || symbol == "" {
		return nil, errors.New("manual trade action and symbol are required")
	}
	uid := normalizeWorkspaceStoreUserID(userID)
	// Caller (Telegram proposal confirmation) already verified channel, binding,
	// permission, equity tiers, and atomically claimed pending -> executing.
	ctx = WithSessionPolicy(ctx, SessionPolicy{Authenticated: true, CanExecuteTrade: true})

	ex, err := a.store.Exchange().GetByID(uid, input.ExchangeID)
	if err != nil || !exchangeUsableForManualTrade(ex) {
		return nil, fmt.Errorf("trading account %s is unavailable", input.ExchangeID)
	}
	adapter, err := a.buildManualTradeAdapter(ex)
	if err != nil {
		return nil, err
	}
	accountKey, err := a.verifyManualAccountIdentity(ctx, ex, adapter)
	if err != nil {
		return nil, err
	}
	if accountKey != strings.TrimSpace(input.AccountKey) {
		return nil, errors.New("trading account identity changed")
	}
	if err := a.checkManualAccountAuthority(uid, accountKey, action); err != nil {
		return nil, err
	}
	snapshot, err := a.readManualAccountSnapshot(ctx, uid, ex, adapter, accountKey)
	if err != nil {
		return nil, err
	}
	risk := a.manualRiskProfileForAccount(uid, ex, accountKey)
	spec := manualTradeSpec{
		Version:              manualTradeSpecVersion,
		ExchangeID:           ex.ID,
		AccountKey:           accountKey,
		Action:               action,
		Symbol:               symbol,
		Quantity:             input.Quantity,
		NotionalUSD:          input.NotionalUSD,
		ClosePercent:         input.ClosePercent,
		Leverage:             input.Leverage,
		StopLoss:             input.StopLoss,
		TakeProfit:           input.TakeProfit,
		PositionSide:         manualActionSide(action),
		EquityAtProposal:     snapshot.Balance.Equity,
		AvailableAtProposal:  snapshot.Balance.Available,
		ReferencePrice:       input.ReferencePrice,
		EstimatedNotional:    input.EstimatedNotional,
		RequiresLarge:        input.RequiresLarge,
		RiskSource:           risk.Source,
		RiskTraderID:         risk.TraderID,
		MaxOrderNotionalUSDT: math.Min(tradeHardMaxOrderNotionalUSDT, snapshot.Balance.Equity*tradeHardMaxOrderEquityRatio),
	}
	if !strings.HasPrefix(action, "open_") {
		pos, ok := snapshot.findPosition(spec.Symbol, spec.PositionSide)
		if !ok {
			return nil, fmt.Errorf("no open %s position found for %s", spec.PositionSide, spec.Symbol)
		}
		if (action == "close_long" || action == "close_short") && spec.Quantity <= 0 {
			spec.Quantity = pos.Quantity
		}
		if spec.ReferencePrice <= 0 {
			spec.ReferencePrice = pos.MarkPrice
		}
		if spec.EstimatedNotional <= 0 {
			qty := pos.Quantity
			if action == "close_long_partial" || action == "close_short_partial" {
				qty = pos.Quantity * spec.ClosePercent / 100
			} else if spec.Quantity > 0 && spec.Quantity < pos.Quantity {
				qty = spec.Quantity
			}
			spec.EstimatedNotional = qty * spec.ReferencePrice
		}
		spec.PositionQuantity = pos.Quantity
		spec.PositionEntryPrice = pos.EntryPrice
		spec.PositionMarkPrice = pos.MarkPrice
		spec.PositionLeverage = pos.Leverage
		lc, lcErr := a.ensureManualLifecycle(uid, accountKey, spec.Symbol, spec.PositionSide, pos, time.Now().UTC())
		if lcErr != nil {
			return nil, lcErr
		}
		spec.LifecycleID = lc.ID
		spec.LifecycleRevision = lc.Revision
	}
	argsJSONSpec, err := manualTradeSpecJSON(spec)
	if err != nil {
		return nil, err
	}
	row := &store.ActionProposal{ID: proposalID, UserID: uid, ArgsJSON: argsJSONSpec}
	if _, _, err := a.store.ExecutionIntent().Prepare(manualExecutionIntent(row, spec)); err != nil {
		return nil, err
	}
	result, err := newManualTradeExecutor(a).DispatchTradeProposal(ctx, uid, row)
	if err != nil {
		return nil, err
	}
	payload := result.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	if _, exists := payload["stage"]; !exists && result.Stage != "" {
		payload["stage"] = result.Stage
	}
	stage := result.Stage
	if stage == "" {
		stage, _ = payload["stage"].(string)
	}
	switch strings.ToLower(strings.TrimSpace(stage)) {
	case store.IntentStageNotSent, store.IntentStageFailed, store.IntentStageCancelled, "rejected":
		reason, _ := payload["error"].(string)
		if strings.TrimSpace(reason) == "" {
			reason = fmt.Sprintf("manual trade %s", stage)
		}
		return payload, fmt.Errorf("manual trade %s: %s", stage, reason)
	}
	return payload, nil
}
