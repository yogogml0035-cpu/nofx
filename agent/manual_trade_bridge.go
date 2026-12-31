package agent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"nofx/canonical"
	"nofx/store"
)

// ExternalManualTradeRequest carries the confirmed manual-trade snapshot from
// an external confirmed channel (such as Telegram) into the shared execution
// coordinator and manual-trade executor.
type ExternalManualTradeRequest struct {
	ExchangeID              string
	AccountKey              string
	Action                  string
	Symbol                  string
	Quantity                float64
	NotionalUSD             float64
	ClosePercent            float64
	Leverage                int
	StopLoss                float64
	TakeProfit              float64
	EquityAtProposal        float64
	AvailableBalance        float64
	ReferencePrice          float64
	EstimatedNotional       float64
	RequiresLarge           bool
	PositionSide            string
	LifecycleID             string
	LifecycleRevision       int64
	PositionQuantity        float64
	PositionEntryPrice      float64
	PositionMarkPrice       float64
	PositionLeverage        int
	TrailingOffsetPct       float64
	TrailingActivationPrice float64
	TrailingPriceType       string
	IsCrossMargin           *bool
	SlipRatio               float64
}

// ExternalManualTradeRequestFromSpec converts a persisted canonical ManualTradeSpec
// without dropping identity, protection, or trailing fields.
func ExternalManualTradeRequestFromSpec(spec ManualTradeSpec) ExternalManualTradeRequest {
	return ExternalManualTradeRequest{
		ExchangeID:              spec.ExchangeID,
		AccountKey:              spec.AccountKey,
		Action:                  spec.Action,
		Symbol:                  spec.Symbol,
		Quantity:                spec.Quantity,
		NotionalUSD:             spec.NotionalUSD,
		ClosePercent:            spec.ClosePercent,
		Leverage:                spec.Leverage,
		StopLoss:                spec.StopLoss,
		TakeProfit:              spec.TakeProfit,
		EquityAtProposal:        spec.EquityAtProposal,
		AvailableBalance:        spec.AvailableAtProposal,
		ReferencePrice:          spec.ReferencePrice,
		EstimatedNotional:       spec.EstimatedNotional,
		RequiresLarge:           spec.RequiresLarge,
		PositionSide:            spec.PositionSide,
		LifecycleID:             spec.LifecycleID,
		LifecycleRevision:       spec.LifecycleRevision,
		PositionQuantity:        spec.PositionQuantity,
		PositionEntryPrice:      spec.PositionEntryPrice,
		PositionMarkPrice:       spec.PositionMarkPrice,
		PositionLeverage:        spec.PositionLeverage,
		TrailingOffsetPct:       spec.TrailingOffsetPct,
		TrailingActivationPrice: spec.TrailingActivationPrice,
		TrailingPriceType:       spec.TrailingPriceType,
		IsCrossMargin:           spec.IsCrossMargin,
		SlipRatio:               spec.SlipRatio,
	}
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
	isOpen := strings.HasPrefix(action, "open_")
	nonOpenSide := ""
	if !isOpen {
		side, sideErr := ValidateNonOpenPositionSide(action, input.PositionSide)
		if sideErr != nil {
			return nil, sideErr
		}
		nonOpenSide = side
		if strings.TrimSpace(input.LifecycleID) == "" || input.LifecycleRevision <= 0 || input.PositionQuantity <= 0 {
			return nil, errors.New("stored manual trade position identity (lifecycle_id, lifecycle_revision, position_quantity) is incomplete")
		}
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
		Version:                 manualTradeSpecVersion,
		ExchangeID:              ex.ID,
		AccountKey:              accountKey,
		Action:                  action,
		Symbol:                  symbol,
		Quantity:                input.Quantity,
		NotionalUSD:             input.NotionalUSD,
		ClosePercent:            input.ClosePercent,
		Leverage:                input.Leverage,
		IsCrossMargin:           input.IsCrossMargin,
		SlipRatio:               input.SlipRatio,
		StopLoss:                input.StopLoss,
		TakeProfit:              input.TakeProfit,
		TrailingOffsetPct:       input.TrailingOffsetPct,
		TrailingActivationPrice: input.TrailingActivationPrice,
		TrailingPriceType:       input.TrailingPriceType,
		PositionSide:            nonOpenSide,
		EquityAtProposal:        snapshot.Balance.Equity,
		AvailableAtProposal:     snapshot.Balance.Available,
		ReferencePrice:          input.ReferencePrice,
		EstimatedNotional:       input.EstimatedNotional,
		RequiresLarge:           input.RequiresLarge,
		RiskSource:              risk.Source,
		RiskTraderID:            risk.TraderID,
		MaxOrderNotionalUSDT:    math.Min(tradeHardMaxOrderNotionalUSDT, snapshot.Balance.Equity*tradeHardMaxOrderEquityRatio),
	}
	if isOpen {
		spec.PositionSide = manualActionSide(action)
	} else {
		spec.LifecycleID = input.LifecycleID
		spec.LifecycleRevision = input.LifecycleRevision
		spec.PositionQuantity = input.PositionQuantity
		spec.PositionEntryPrice = input.PositionEntryPrice
		spec.PositionMarkPrice = input.PositionMarkPrice
		spec.PositionLeverage = input.PositionLeverage
		if pos, ok := snapshot.findPosition(spec.Symbol, spec.PositionSide); ok && spec.ReferencePrice <= 0 {
			spec.ReferencePrice = pos.MarkPrice
		}
		if (action == "close_long" || action == "close_short") && spec.Quantity <= 0 {
			spec.Quantity = spec.PositionQuantity
		}
	}
	argsJSONSpec, err := manualTradeSpecJSON(spec)
	if err != nil {
		return nil, err
	}
	row := &store.ActionProposal{ID: proposalID, UserID: uid, ArgsJSON: argsJSONSpec}
	executor := newManualTradeExecutor(a)
	// In two-phase flow TX1 already prepared the intent atomically. Only prepare
	// here when a direct caller arrives without a prior TX1 row; never re-stage.
	existingIntent, err := a.store.ExecutionIntent().GetByAccountAction(spec.AccountKey, manualOperationID(row.ID))
	if err != nil {
		return nil, err
	}
	if existingIntent == nil {
		if _, _, err := a.store.ExecutionIntent().Prepare(manualExecutionIntent(row, spec)); err != nil {
			return nil, err
		}
	}
	result, err := executor.DispatchTradeProposal(ctx, uid, row)
	if err != nil {
		return nil, err
	}
	payload := store.ProjectSafeProposalResultMap(result)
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
		reason := ""
		if result.Payload != nil {
			if sr, ok := result.Payload["safe_reason"].(string); ok {
				reason = strings.TrimSpace(sr)
			}
		}
		if reason == "" {
			// Go-internal diagnostic only (never placed on payload map, DB result,
			// model context or user-visible message by Web or Telegram callers).
			if intent, ierr := a.store.ExecutionIntent().GetByAccountAction(spec.AccountKey, manualOperationID(row.ID)); ierr == nil && intent != nil && strings.TrimSpace(intent.LastError) != "" {
				reason = strings.TrimSpace(intent.LastError)
			}
		}
		if reason == "" {
			reason = tradeProposalMessage("zh", stage, nil, false)
		}
		return payload, fmt.Errorf("manual trade %s: %s", stage, reason)
	}
	return payload, nil
}
