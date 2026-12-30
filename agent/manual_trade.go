package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"gorm.io/gorm"

	"nofx/canonical"
	"nofx/kernel"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

const manualTradeSpecVersion = 1

// ManualTradeSpecVersion is the canonical version persisted in trade.execute specs.
const ManualTradeSpecVersion = manualTradeSpecVersion

// ManualTradeSpec is the exported canonical spec shared by Web and Telegram.
type ManualTradeSpec = manualTradeSpec

// manualTradeSpec is the canonical content persisted in
// action_proposals.args_json for trade.execute. It binds the confirmation card
// to one verified account, one market action, and the position/lifecycle
// snapshot the user actually saw.
type manualTradeSpec struct {
	Version    int    `json:"version"`
	ExchangeID string `json:"exchange_id"`
	AccountKey string `json:"account_key"`

	Action        string  `json:"action"`
	Symbol        string  `json:"symbol"`
	Quantity      float64 `json:"quantity,omitempty"`
	NotionalUSD   float64 `json:"notional_usd,omitempty"`
	ClosePercent  float64 `json:"close_percent,omitempty"`
	Leverage      int     `json:"leverage,omitempty"`
	IsCrossMargin *bool   `json:"is_cross_margin,omitempty"`
	SlipRatio     float64 `json:"slip_ratio,omitempty"`
	StopLoss      float64 `json:"stop_loss,omitempty"`
	TakeProfit    float64 `json:"take_profit,omitempty"`

	TrailingOffsetPct       float64 `json:"trailing_offset_pct,omitempty"`
	TrailingActivationPrice float64 `json:"trailing_activation_price,omitempty"`
	TrailingPriceType       string  `json:"trailing_price_type,omitempty"`

	PositionSide       string  `json:"position_side,omitempty"`
	PositionQuantity   float64 `json:"position_quantity,omitempty"`
	PositionEntryPrice float64 `json:"position_entry_price,omitempty"`
	PositionMarkPrice  float64 `json:"position_mark_price,omitempty"`
	PositionLeverage   int     `json:"position_leverage,omitempty"`

	EquityAtProposal     float64 `json:"equity_at_proposal"`
	AvailableAtProposal  float64 `json:"available_at_proposal"`
	ReferencePrice       float64 `json:"reference_price,omitempty"`
	EstimatedNotional    float64 `json:"estimated_notional,omitempty"`
	MaxOrderNotionalUSDT float64 `json:"max_order_notional_usdt,omitempty"`
	RequiresLarge        bool    `json:"requires_large_order_confirmation,omitempty"`
	RiskSource           string  `json:"risk_source,omitempty"`
	RiskTraderID         string  `json:"risk_trader_id,omitempty"`
	Contracts            string  `json:"contracts,omitempty"`
	EstLiqPrice          float64 `json:"est_liq_price,omitempty"`
	MaxLossAtStopUSD     float64 `json:"max_loss_at_stop_usd,omitempty"`
	RoundTripFeeUSD      float64 `json:"round_trip_fee_usd,omitempty"`
	NetRR                float64 `json:"net_rr,omitempty"`

	LifecycleID       string `json:"lifecycle_id,omitempty"`
	LifecycleRevision int64  `json:"lifecycle_revision,omitempty"`

	ProtectionImpact           string  `json:"protection_impact,omitempty"`
	ObservedStopLossPrice      float64 `json:"observed_stop_loss_price,omitempty"`
	ObservedTakeProfitPrice    float64 `json:"observed_take_profit_price,omitempty"`
	ObservedStopLossQuantity   float64 `json:"observed_stop_loss_quantity,omitempty"`
	ObservedTakeProfitQuantity float64 `json:"observed_take_profit_quantity,omitempty"`
}

type manualTradeArgs struct {
	Action                  string  `json:"action"`
	Symbol                  string  `json:"symbol"`
	Quantity                float64 `json:"quantity"`
	NotionalUSD             float64 `json:"notional_usd"`
	ClosePercent            float64 `json:"close_percent"`
	Leverage                int     `json:"leverage"`
	IsCrossMargin           *bool   `json:"is_cross_margin"`
	SlipRatio               float64 `json:"slip_ratio"`
	StopLoss                float64 `json:"stop_loss"`
	TakeProfit              float64 `json:"take_profit"`
	TrailingOffsetPct       float64 `json:"trailing_offset_pct"`
	TrailingActivationPrice float64 `json:"trailing_activation_price"`
	TrailingPriceType       string  `json:"trailing_price_type"`
	TraderID                string  `json:"trader_id"`
	ExchangeID              string  `json:"exchange_id"`
	PositionSide            string  `json:"position_side"`
	LifecycleID             string  `json:"lifecycle_id"`
	LifecycleRevision       int64   `json:"lifecycle_revision"`
	Revision                int64   `json:"revision"`
	PositionQuantity        float64 `json:"position_quantity"`
}

type manualSelectedTrader struct {
	cfg        store.StrategyConfig
	equity     float64
	available  float64
	exchange   string
	cross      bool
	riskSource string
}

func (m manualSelectedTrader) GetStrategyConfig() *store.StrategyConfig {
	cfg := m.cfg
	return &cfg
}

func (m manualSelectedTrader) GetAccountInfo() (map[string]interface{}, error) {
	return map[string]interface{}{
		"total_equity": m.equity, "available_balance": m.available,
	}, nil
}

func (m manualSelectedTrader) GetExchange() string { return m.exchange }

func (m manualSelectedTrader) GetStatus() map[string]interface{} {
	return map[string]interface{}{
		"is_cross_margin": m.cross,
		"is_running":      m.riskSource == "running_trader",
	}
}

func manualActionSide(action string) string {
	switch action {
	case "open_long", "close_long", "close_long_partial":
		return "long"
	case "open_short", "close_short", "close_short_partial":
		return "short"
	default:
		return ""
	}
}

// ManualActionSide returns the fixed side implied by an action, or "" for side-agnostic actions.
func ManualActionSide(action string) string { return manualActionSide(action) }

// ValidateNonOpenPositionSide requires an explicit canonical long/short side for
// every non-open manual trade action and rejects sides that contradict the action.
func ValidateNonOpenPositionSide(action, positionSide string) (string, error) {
	side := strings.ToLower(strings.TrimSpace(positionSide))
	if side != "long" && side != "short" {
		return "", fmt.Errorf("position_side (long or short) is required for non-open manual trade action %s", action)
	}
	if fixed := manualActionSide(action); fixed != "" && fixed != side {
		return "", fmt.Errorf("position_side %s conflicts with manual trade action %s", side, action)
	}
	return side, nil
}

func manualActionName(action, lang string) string {
	namesZH := map[string]string{
		"open_long":            "手动做多",
		"open_short":           "手动做空",
		"close_long":           "手动平多",
		"close_short":          "手动平空",
		"close_long_partial":   "手动分批平多",
		"close_short_partial":  "手动分批平空",
		"update_stop_loss":     "调整止损",
		"update_take_profit":   "调整止盈",
		"set_trailing_stop":    "设置原生追踪止损",
		"cancel_trailing_stop": "取消追踪止损",
	}
	namesEN := map[string]string{
		"open_long":            "Manual long",
		"open_short":           "Manual short",
		"close_long":           "Manual close long",
		"close_short":          "Manual close short",
		"close_long_partial":   "Manual partial close long",
		"close_short_partial":  "Manual partial close short",
		"update_stop_loss":     "Update stop loss",
		"update_take_profit":   "Update take profit",
		"set_trailing_stop":    "Set native trailing stop",
		"cancel_trailing_stop": "Cancel trailing stop",
	}
	if normalizeProposalLang(lang) == "en" {
		if s := namesEN[action]; s != "" {
			return s
		}
		return action
	}
	if s := namesZH[action]; s != "" {
		return s
	}
	return action
}

func manualTradeOptions(lang string, large bool) []ProposalOption {
	if large {
		confirm := ProposalOption{
			Key: ProposalOptionConfirmLarge, Label: "确认大额执行", Style: "danger",
			Description: "名义金额达到大额复核阈值，需明确点击大额确认后才会执行。",
		}
		cancel := ProposalOption{Key: ProposalOptionCancel, Label: "取消", Style: "secondary"}
		if normalizeProposalLang(lang) == "en" {
			confirm.Label = "Confirm large trade"
			confirm.Description = "The notional value reached the large-order threshold; confirm explicitly to execute."
			cancel.Label = "Cancel"
		}
		return []ProposalOption{confirm, cancel}
	}
	return defaultConfirmCancelOptions(lang, "primary")
}

func manualAccountLabel(ex *store.Exchange) string {
	if ex == nil {
		return ""
	}
	return fmt.Sprintf("%s [%s]", ex.DisplayName(ex.ID), ex.ID)
}

func manualTradeSpecJSON(spec manualTradeSpec) (string, error) {
	raw, err := json.Marshal(spec)
	if err != nil {
		return "", fmt.Errorf("encode manual trade proposal: %w", err)
	}
	return string(raw), nil
}

func manualTradeActionFromSpec(spec manualTradeSpec) *TradeAction {
	return &TradeAction{
		Action:                         spec.Action,
		Symbol:                         spec.Symbol,
		Quantity:                       spec.Quantity,
		NotionalUSD:                    spec.NotionalUSD,
		ClosePercent:                   spec.ClosePercent,
		Leverage:                       spec.Leverage,
		IsCrossMargin:                  spec.IsCrossMargin,
		SlipRatio:                      spec.SlipRatio,
		StopLoss:                       spec.StopLoss,
		TakeProfit:                     spec.TakeProfit,
		TrailingOffsetPct:              spec.TrailingOffsetPct,
		TrailingActivationPrice:        spec.TrailingActivationPrice,
		TrailingPriceType:              spec.TrailingPriceType,
		PositionSide:                   spec.PositionSide,
		EstimatedPrice:                 spec.ReferencePrice,
		EstimatedNotional:              spec.EstimatedNotional,
		RequiresLargeOrderConfirmation: spec.RequiresLarge,
		Contracts:                      spec.Contracts,
		EstLiqPrice:                    spec.EstLiqPrice,
		MaxLossAtStopUSD:               spec.MaxLossAtStopUSD,
		RoundTripFeeUSD:                spec.RoundTripFeeUSD,
		NetRR:                          spec.NetRR,
	}
}

func (a *Agent) resolveManualTradeExchange(storeUserID string, args manualTradeArgs) (*store.Exchange, []*store.Exchange, error) {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	explicitID := strings.TrimSpace(args.ExchangeID)
	if tid := strings.TrimSpace(args.TraderID); tid != "" {
		traderCfg, err := a.findOwnedTrader(uid, tid)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to load trader %q: %w", tid, err)
		}
		if traderCfg == nil {
			return nil, nil, fmt.Errorf("trader %q not found", tid)
		}
		if explicitID != "" && traderCfg.ExchangeID != explicitID {
			return nil, nil, fmt.Errorf("trader %q is bound to a different exchange account", tid)
		}
		explicitID = traderCfg.ExchangeID
	}
	return a.resolveManualExchange(uid, explicitID)
}

func (a *Agent) ensureManualLifecycle(storeUserID, accountKey, symbol, side string, pos manualPositionSnapshot, now time.Time) (*store.PositionLifecycle, error) {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	symbol = canonical.Symbol(symbol)
	side = canonical.Side(side)
	nowMs := now.UTC().UnixMilli()
	markPrice := pos.MarkPrice
	if markPrice <= 0 {
		markPrice = pos.EntryPrice
	}
	existing, err := a.store.PositionManagement().OpenLifecycleByKey(accountKey, symbol, side)
	if err != nil {
		return nil, fmt.Errorf("load position lifecycle: %w", err)
	}
	origin := store.LifecycleOriginExternal
	startAt := nowMs
	if existing != nil {
		origin = existing.Origin
		startAt = existing.StartAt
	}
	lc, err := a.store.PositionManagement().ObservePosition(
		accountKey, symbol, side, pos.Quantity, pos.EntryPrice, markPrice, nowMs, origin, startAt, nowMs,
	)
	if err != nil {
		return nil, fmt.Errorf("observe %s %s lifecycle for %s: %w", side, symbol, uid, err)
	}
	return lc, nil
}

func (a *Agent) proposeManualTrade(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string) string {
	if a == nil || a.store == nil {
		return marshalToolError("store unavailable")
	}
	var args manualTradeArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return marshalToolError("invalid arguments: " + err.Error())
	}
	validActions := map[string]bool{
		"open_long": true, "open_short": true,
		"close_long": true, "close_short": true,
		"close_long_partial": true, "close_short_partial": true,
		"update_stop_loss": true, "update_take_profit": true,
		"set_trailing_stop": true, "cancel_trailing_stop": true,
	}
	args.Action = strings.ToLower(strings.TrimSpace(args.Action))
	if !validActions[args.Action] {
		return marshalToolError(fmt.Sprintf("invalid action: %s", args.Action))
	}
	if (args.Action == "open_long" || args.Action == "open_short") && args.Quantity <= 0 && args.NotionalUSD <= 0 {
		return marshalToolError("quantity or notional_usd must be > 0 for opening positions")
	}
	nonOpenSide := ""
	requestedRevision := args.LifecycleRevision
	if args.LifecycleRevision != 0 && args.Revision != 0 && args.LifecycleRevision != args.Revision {
		return marshalToolError("lifecycle_revision and revision disagree")
	}
	if requestedRevision == 0 {
		requestedRevision = args.Revision
	}
	if !strings.HasPrefix(args.Action, "open_") {
		side, sideErr := ValidateNonOpenPositionSide(args.Action, args.PositionSide)
		if sideErr != nil {
			return marshalToolError(sideErr.Error())
		}
		nonOpenSide = side
	}

	ex, applicable, err := a.resolveManualTradeExchange(storeUserID, args)
	if err != nil {
		if len(applicable) > 1 {
			payload, _ := json.Marshal(manualAccountClarification{
				Status:       "account_clarification_required",
				RequiresPick: true,
				Message:      manualClarificationMessage(lang),
				Accounts:     manualAccountChoices(applicable),
			})
			return string(payload)
		}
		return marshalToolError(err.Error())
	}

	adapter, err := a.buildManualTradeAdapter(ex)
	if err != nil {
		return marshalToolError(err.Error())
	}
	accountKey, err := a.verifyManualAccountIdentity(ctx, ex, adapter)
	if err != nil {
		return marshalToolError(err.Error())
	}
	if err := a.checkManualAccountAuthority(storeUserID, accountKey, args.Action); err != nil {
		return marshalToolError(err.Error())
	}
	snapshot, err := a.readManualAccountSnapshot(ctx, storeUserID, ex, adapter, accountKey)
	if err != nil {
		return marshalToolError(err.Error())
	}
	risk := a.manualRiskProfileForAccount(storeUserID, ex, accountKey)

	sym := strings.ToUpper(strings.TrimSpace(args.Symbol))
	if sym == "" {
		return marshalToolError("symbol is required")
	}
	wantStock := a.resolveStockSymbol(sym)
	if !wantStock && !strings.HasSuffix(sym, "USDT") {
		sym += "USDT"
	}
	sym = canonical.Symbol(sym)

	trade := &TradeAction{
		Action:                  args.Action,
		Symbol:                  sym,
		Quantity:                args.Quantity,
		NotionalUSD:             args.NotionalUSD,
		ClosePercent:            args.ClosePercent,
		Leverage:                args.Leverage,
		IsCrossMargin:           args.IsCrossMargin,
		SlipRatio:               args.SlipRatio,
		StopLoss:                args.StopLoss,
		TakeProfit:              args.TakeProfit,
		TrailingOffsetPct:       args.TrailingOffsetPct,
		TrailingActivationPrice: args.TrailingActivationPrice,
		TrailingPriceType:       args.TrailingPriceType,
		PositionSide:            nonOpenSide,
	}
	if strings.HasPrefix(args.Action, "open_") {
		trade.PositionSide = manualActionSide(args.Action)
	}
	isCross := risk.IsCrossMargin
	if args.IsCrossMargin != nil {
		isCross = *args.IsCrossMargin
	}
	selected := manualSelectedTrader{
		cfg: risk.Config, equity: snapshot.Balance.Equity, available: snapshot.Balance.Available,
		exchange: ex.ExchangeType, cross: isCross, riskSource: risk.Source,
	}
	if err := validateTradeAction(trade, wantStock, selected, adapter); err != nil {
		return marshalToolError(err.Error())
	}

	spec := manualTradeSpec{
		Version: manualTradeSpecVersion, ExchangeID: ex.ID, AccountKey: accountKey,
		Action: trade.Action, Symbol: trade.Symbol, Quantity: trade.Quantity,
		NotionalUSD: trade.NotionalUSD, ClosePercent: trade.ClosePercent, Leverage: trade.Leverage,
		IsCrossMargin: trade.IsCrossMargin, SlipRatio: trade.SlipRatio,
		StopLoss: trade.StopLoss, TakeProfit: trade.TakeProfit,
		TrailingOffsetPct: trade.TrailingOffsetPct, TrailingActivationPrice: trade.TrailingActivationPrice,
		TrailingPriceType: trade.TrailingPriceType, PositionSide: trade.PositionSide,
		EquityAtProposal: snapshot.Balance.Equity, AvailableAtProposal: snapshot.Balance.Available,
		ReferencePrice: trade.EstimatedPrice, EstimatedNotional: trade.EstimatedNotional,
		RequiresLarge: trade.RequiresLargeOrderConfirmation,
		RiskSource:    risk.Source, RiskTraderID: risk.TraderID,
		Contracts: trade.Contracts, EstLiqPrice: trade.EstLiqPrice,
		MaxLossAtStopUSD: trade.MaxLossAtStopUSD, RoundTripFeeUSD: trade.RoundTripFeeUSD,
		NetRR: trade.NetRR,
	}
	if spec.EquityAtProposal > 0 {
		spec.MaxOrderNotionalUSDT = math.Min(tradeHardMaxOrderNotionalUSDT, spec.EquityAtProposal*tradeHardMaxOrderEquityRatio)
	}

	if !strings.HasPrefix(args.Action, "open_") {
		spec.PositionSide = nonOpenSide
		pos, ok := snapshot.findPosition(spec.Symbol, spec.PositionSide)
		if !ok {
			return marshalToolError(fmt.Sprintf("no open %s position found for %s", spec.PositionSide, spec.Symbol))
		}
		if (args.Action == "close_long" || args.Action == "close_short") && trade.Quantity <= 0 {
			trade.Quantity = pos.Quantity
			spec.Quantity = pos.Quantity
		}
		if trade.EstimatedPrice <= 0 {
			trade.EstimatedPrice = pos.MarkPrice
			spec.ReferencePrice = pos.MarkPrice
		}
		if spec.EstimatedNotional <= 0 {
			notionalQty := pos.Quantity
			if args.Action == "close_long_partial" || args.Action == "close_short_partial" {
				notionalQty = pos.Quantity * args.ClosePercent / 100
			} else if trade.Quantity > 0 && trade.Quantity < pos.Quantity {
				notionalQty = trade.Quantity
			}
			spec.EstimatedNotional = notionalQty * trade.EstimatedPrice
			trade.EstimatedNotional = spec.EstimatedNotional
		}
		spec.PositionQuantity = pos.Quantity
		spec.PositionEntryPrice = pos.EntryPrice
		spec.PositionMarkPrice = pos.MarkPrice
		spec.PositionLeverage = pos.Leverage
		lc, lcErr := a.ensureManualLifecycle(storeUserID, accountKey, spec.Symbol, spec.PositionSide, pos, time.Now().UTC())
		if lcErr != nil {
			return marshalToolError(lcErr.Error())
		}
		spec.LifecycleID = lc.ID
		spec.LifecycleRevision = lc.Revision
		if lc.EndAt != 0 {
			return marshalToolError("position lifecycle already ended")
		}
		if trimmed := strings.TrimSpace(args.LifecycleID); trimmed != "" && trimmed != lc.ID {
			return marshalToolError(fmt.Sprintf("lifecycle_id %s does not match current open position lifecycle %s", trimmed, lc.ID))
		}
		if requestedRevision > 0 && requestedRevision != lc.Revision {
			return marshalToolError(fmt.Sprintf("position revision %d is stale (current revision %d)", requestedRevision, lc.Revision))
		}
		if args.PositionQuantity > 0 && !manualNumbersEqual(args.PositionQuantity, pos.Quantity) {
			return marshalToolError(fmt.Sprintf("position_quantity %.8g does not match current position quantity %.8g", args.PositionQuantity, pos.Quantity))
		}
		if args.Action == "update_stop_loss" || args.Action == "update_take_profit" {
			if mgr, ok := adapter.(types.ProtectiveOrderManager); ok {
				prot, pErr := mgr.PositionProtection(spec.Symbol, spec.PositionSide)
				if pErr != nil {
					return marshalToolError("read current protection for impact disclosure: " + pErr.Error())
				}
				spec.ObservedStopLossPrice = prot.ObservedStopLossPrice
				spec.ObservedTakeProfitPrice = prot.ObservedTakeProfitPrice
				spec.ObservedStopLossQuantity = prot.ObservedStopLossQuantity
				spec.ObservedTakeProfitQuantity = prot.ObservedTakeProfitQuantity
				targetKind := types.ProtectionStopLoss
				if args.Action == "update_take_profit" {
					targetKind = types.ProtectionTakeProfit
				}
				if !prot.KindCoversFullPosition(targetKind) {
					spec.ProtectionImpact = "cancel_all_partial_and_replace_full"
				}
			}
		}
	}

	argsJSONSpec, err := manualTradeSpecJSON(spec)
	if err != nil {
		return marshalToolError(err.Error())
	}
	card := manualTradeCard(ex, spec, risk, lang)
	taskID, sessionGeneration := a.proposalMetaBinding(ctx, storeUserID)
	proposal, err := a.ensureProposals().Create(ctx, storeUserID, proposalMeta{
		TaskID: taskID, SessionGeneration: sessionGeneration,
		ObjectType: "trade", ObjectID: ex.ID, ToolName: "execute_trade",
		ArgsJSON: argsJSONSpec, Lang: lang,
		Risk:            cardRisk(spec),
		DataReliability: manualTradeDataReliability(risk, lang),
	}, card)
	if err != nil {
		return marshalToolError("create trade proposal: " + err.Error())
	}
	emitActionProposalEvent(ctx, proposal)
	return marshalManualTradeProposalToolResult(proposal, spec, lang)
}

func marshalManualTradeProposalToolResult(proposal ActionProposal, spec manualTradeSpec, lang string) string {
	var payload map[string]any
	_ = json.Unmarshal([]byte(marshalPendingProposalToolResult(proposal, lang)), &payload)
	payload["exchange_id"] = spec.ExchangeID
	payload["account_key"] = spec.AccountKey
	payload["requires_large_order_confirmation"] = spec.RequiresLarge
	payload["confirmation_option"] = ProposalOptionConfirm
	if spec.RequiresLarge {
		payload["confirmation_option"] = ProposalOptionConfirmLarge
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return marshalPendingProposalToolResult(proposal, lang)
	}
	return string(raw)
}

func manualClarificationMessage(lang string) string {
	if normalizeProposalLang(lang) == "en" {
		return "Multiple usable trading accounts exist. Specify exchange_id; no order has been sent."
	}
	return "你有多个可用交易账户，请先指定 exchange_id；当前不会发出任何订单。"
}

func cardRisk(spec manualTradeSpec) string {
	if spec.RequiresLarge {
		return "high"
	}
	return "medium"
}

func manualTradeDataReliability(risk manualRiskProfile, lang string) string {
	if normalizeProposalLang(lang) == "en" {
		if risk.Source == "running_trader" {
			return "Real-time account equity/positions plus the running trader's current risk limits; manual trades do not consume autonomous capacity."
		}
		return "Real-time account equity/positions with default risk limits; no trader is running and no autonomous capacity is consumed."
	}
	if risk.Source == "running_trader" {
		return "实时账户权益/仓位 + 运行中交易员当前风控限制；人工交易不占用自主运行资格。"
	}
	return "实时账户权益/仓位 + 默认风控与硬限额；无交易员运行，不占用自主运行资格。"
}

func manualTradeCard(ex *store.Exchange, spec manualTradeSpec, risk manualRiskProfile, lang string) ActionProposal {
	en := normalizeProposalLang(lang) == "en"
	actionLabel := manualActionName(spec.Action, lang)
	titlePrefix := ""
	if spec.RequiresLarge {
		if en {
			titlePrefix = "Confirm large "
		} else {
			titlePrefix = "确认大额"
		}
	} else if en {
		titlePrefix = "Confirm "
	} else {
		titlePrefix = "确认"
	}
	title := fmt.Sprintf("%s%s %s · %s", titlePrefix, actionLabel, spec.Symbol, ex.ID)
	if en && spec.RequiresLarge {
		title = fmt.Sprintf("Confirm large %s %s · %s", actionLabel, spec.Symbol, ex.ID)
	}

	limitLabel := "USDT"
	summary := ""
	if en {
		summary = fmt.Sprintf(
			"Account %s; %s %s, quantity %.8g, estimated notional %.2f USDT, leverage %dx; equity %.2f USDT; risk basis: %s.",
			manualAccountLabel(ex), actionLabel, spec.Symbol, spec.Quantity, spec.EstimatedNotional,
			spec.Leverage, spec.EquityAtProposal, risk.Source,
		)
		if strings.HasPrefix(spec.Action, "open_") {
			summary += fmt.Sprintf(" Attached stop-loss %.8g / take-profit %.8g (tag %s).", spec.StopLoss, spec.TakeProfit, types.OrderTextManual)
		} else {
			summary += fmt.Sprintf(" Reduce-only action against lifecycle %s revision %d.", spec.LifecycleID, spec.LifecycleRevision)
		}
		if spec.Action == "set_trailing_stop" {
			summary += fmt.Sprintf(" Trailing callback %.2f%%, activation %.8g, price type %s.", spec.TrailingOffsetPct, spec.TrailingActivationPrice, spec.TrailingPriceType)
		}
		if spec.PositionSide != "" {
			summary += fmt.Sprintf(" Side %s, position quantity %.8g.", spec.PositionSide, spec.PositionQuantity)
		}
		if spec.MaxLossAtStopUSD > 0 {
			summary += fmt.Sprintf(" Estimated risk: max loss at stop %.2f USDT, round-trip fee %.2f USDT, net R:R %.2fR.",
				spec.MaxLossAtStopUSD, spec.RoundTripFeeUSD, spec.NetRR)
		}
		if spec.EstLiqPrice > 0 {
			summary += fmt.Sprintf(" Estimated liquidation reference %.8g.", spec.EstLiqPrice)
		}
	} else {
		summary = fmt.Sprintf(
			"账户 %s；%s %s，数量 %.8g，估算名义 %.2f USDT，杠杆 %dx；当前权益 %.2f USDT；风控口径：%s。",
			manualAccountLabel(ex), actionLabel, spec.Symbol, spec.Quantity, spec.EstimatedNotional,
			spec.Leverage, spec.EquityAtProposal, manualRiskSourceLabel(risk.Source, risk.TraderID),
		)
		if strings.HasPrefix(spec.Action, "open_") {
			summary += fmt.Sprintf(" 随单止损 %.8g / 止盈 %.8g（备注 %s）。", spec.StopLoss, spec.TakeProfit, types.OrderTextManual)
		} else {
			summary += fmt.Sprintf(" 针对生命周期 %s 修订 %d 的减仓动作。", spec.LifecycleID, spec.LifecycleRevision)
		}
		if spec.Action == "set_trailing_stop" {
			summary += fmt.Sprintf(" 追踪回调 %.2f%%，激活价 %.8g，触发类型 %s。", spec.TrailingOffsetPct, spec.TrailingActivationPrice, spec.TrailingPriceType)
		}
		if spec.PositionSide != "" {
			summary += fmt.Sprintf(" 方向 %s，原仓数量 %.8g。", spec.PositionSide, spec.PositionQuantity)
		}
		if spec.MaxLossAtStopUSD > 0 {
			summary += fmt.Sprintf(" 止损最大亏损 %.2f USDT，估算往返手续费 %.2f USDT，净盈亏比 %.2fR。",
				spec.MaxLossAtStopUSD, spec.RoundTripFeeUSD, spec.NetRR)
		}
		if spec.EstLiqPrice > 0 {
			summary += fmt.Sprintf(" 估算强平参考价 %.8g。", spec.EstLiqPrice)
		}
	}

	warnings := make([]string, 0, 3)
	if spec.RequiresLarge {
		warnings = append(warnings, fmt.Sprintf("该订单触发大额复核（名义 %.2f USDT）；确认后才会执行。", spec.EstimatedNotional))
	}
	if strings.HasPrefix(spec.Action, "open_") {
		if en {
			warnings = append(warnings, fmt.Sprintf("Protected manual open uses order tag %s; protection is verified after fill.", types.OrderTextManual))
		} else {
			warnings = append(warnings, fmt.Sprintf("受保护手动开仓使用备注 %s，成交后核对止损止盈。", types.OrderTextManual))
		}
	}
	if risk.Source != "running_trader" {
		if en {
			warnings = append(warnings, "No trader is running; this uses default risk limits and will not start or schedule a trader.")
		} else {
			warnings = append(warnings, "当前无运行中交易员；本次沿用默认风控与硬限额，不会创建或启动交易员。")
		}
	}

	diff := []ProposalDiffItem{
		{Field: "account", Label: "交易账户", Before: "未选择", After: manualAccountLabel(ex)},
		{Field: "action", Label: "动作", Before: "未提交", After: actionLabel + " " + spec.Symbol},
		{Field: "notional", Label: "名义金额", Before: "未提交", After: fmt.Sprintf("%.2f %s", spec.EstimatedNotional, limitLabel)},
	}
	if strings.HasPrefix(spec.Action, "open_") {
		diff = append(diff, ProposalDiffItem{
			Field: "protection", Label: "随单保护", Before: "无保护不提交",
			After: fmt.Sprintf("SL %.8g / TP %.8g", spec.StopLoss, spec.TakeProfit),
		})
	} else if spec.Action == "update_stop_loss" || spec.Action == "update_take_profit" {
		target := spec.StopLoss
		if spec.Action == "update_take_profit" {
			target = spec.TakeProfit
		}
		labelTarget := "目标触发价"
		if en {
			labelTarget = "Target trigger price"
		}
		diff = append(diff, ProposalDiffItem{
			Field: "target_price", Label: labelTarget, Before: "-", After: fmt.Sprintf("%.8g", target),
		})
		if spec.Action == "update_take_profit" && (spec.ObservedTakeProfitPrice > 0 || spec.ObservedTakeProfitQuantity > 0) {
			if en {
				summary += fmt.Sprintf(" Observed take-profit %.8g covering %.8g of %.8g.", spec.ObservedTakeProfitPrice, spec.ObservedTakeProfitQuantity, spec.PositionQuantity)
			} else {
				summary += fmt.Sprintf(" 已观测止盈保护价 %.8g（覆盖 %.8g / 持仓 %.8g）。", spec.ObservedTakeProfitPrice, spec.ObservedTakeProfitQuantity, spec.PositionQuantity)
			}
		}
		if spec.Action == "update_stop_loss" && spec.ObservedTakeProfitQuantity > 0 && spec.ObservedTakeProfitPrice > 0 {
			if en {
				summary += fmt.Sprintf(" Observed partial take-profit %.8g covering %.8g of %.8g.", spec.ObservedTakeProfitPrice, spec.ObservedTakeProfitQuantity, spec.PositionQuantity)
			} else {
				summary += fmt.Sprintf(" 已观测部分止盈触发价 %.8g（覆盖 %.8g / 持仓 %.8g）。", spec.ObservedTakeProfitPrice, spec.ObservedTakeProfitQuantity, spec.PositionQuantity)
			}
		}
		if spec.ProtectionImpact == "cancel_all_partial_and_replace_full" {
			if en {
				summary += " Impact: cancel partial protection orders first, then place full-position replacement (cancel_all_partial_and_replace_full)."
			} else {
				summary += " 影响：先撤部分保护单再按全仓数量替换（cancel_all_partial_and_replace_full）。"
			}
		}
	}
	if en {
		diff[0] = ProposalDiffItem{Field: "account", Label: "Account", Before: "not selected", After: manualAccountLabel(ex)}
		diff[1] = ProposalDiffItem{Field: "action", Label: "Action", Before: "not submitted", After: actionLabel + " " + spec.Symbol}
		diff[2] = ProposalDiffItem{Field: "notional", Label: "Notional", Before: "not submitted", After: fmt.Sprintf("%.2f USDT", spec.EstimatedNotional)}
	}

	return ActionProposal{
		ActionKind:      ProposalActionTradeExecute,
		Title:           title,
		Summary:         summary,
		Diff:            diff,
		Warnings:        warnings,
		Options:         manualTradeOptions(lang, spec.RequiresLarge),
		Risk:            cardRisk(spec),
		DataReliability: manualTradeDataReliability(risk, lang),
	}
}

func manualRiskSourceLabel(source, traderID string) string {
	if source == "running_trader" {
		if traderID != "" {
			return "运行中交易员 " + traderID + " 的实际限制"
		}
		return "运行中交易员的实际限制"
	}
	return "默认风控与硬限额"
}

type manualTradeExecutor struct {
	agent *Agent
}

type preparedManualTrade struct {
	Spec     manualTradeSpec
	Snapshot *manualAccountSnapshot
}

type manualTradeEvaluation struct {
	Trade     *TradeAction
	Selected  tradeSelectedTrader
	WantStock bool
	Risk      manualRiskProfile
}

type manualSendCapture struct {
	OpenResult       *types.ProtectedOpenResult
	CloseResult      map[string]interface{}
	PartialResult    *types.PartialCloseResult
	ProtectionResult *types.ProtectionUpdateResult
	TrailingResult   *types.TrailingStopResult
	VerifyErr        error
	UnprotectedErr   error
}

// manualTradeBeforeSendCheckHook is a test synchronization seam placed between
// the confirm-time recheck and the immutable pre-send recheck. Production leaves
// it nil.
var manualTradeBeforeSendCheckHook func()

func newManualTradeExecutor(a *Agent) *manualTradeExecutor {
	return &manualTradeExecutor{agent: a}
}

func manualOperationID(proposalID string) string {
	return "op_" + strings.TrimPrefix(strings.TrimSpace(proposalID), "prop_")
}

func decodeManualTradeSpec(argsJSON string) (manualTradeSpec, error) {
	var spec manualTradeSpec
	if err := json.Unmarshal([]byte(argsJSON), &spec); err != nil {
		return spec, fmt.Errorf("invalid stored manual trade specification: %w", err)
	}
	if spec.Version != manualTradeSpecVersion {
		return spec, fmt.Errorf("unsupported manual trade specification version %d", spec.Version)
	}
	if strings.TrimSpace(spec.ExchangeID) == "" || strings.TrimSpace(spec.AccountKey) == "" ||
		strings.TrimSpace(spec.Action) == "" || strings.TrimSpace(spec.Symbol) == "" {
		return spec, fmt.Errorf("stored manual trade specification is incomplete")
	}
	if spec.LifecycleRevision == 0 {
		var alias struct {
			Revision int64 `json:"revision"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &alias); err == nil && alias.Revision != 0 {
			spec.LifecycleRevision = alias.Revision
		}
	}
	return spec, nil
}

func manualSpecSide(spec manualTradeSpec) string {
	if strings.TrimSpace(spec.PositionSide) != "" {
		return strings.ToLower(strings.TrimSpace(spec.PositionSide))
	}
	return manualActionSide(spec.Action)
}

func manualIntentQuantity(spec manualTradeSpec) float64 {
	switch spec.Action {
	case "open_long", "open_short":
		return spec.Quantity
	case "close_long_partial", "close_short_partial":
		return spec.PositionQuantity * spec.ClosePercent / 100
	default:
		if spec.Quantity > 0 {
			return spec.Quantity
		}
		return spec.PositionQuantity
	}
}

func manualIntentRiskReserved(spec manualTradeSpec) float64 {
	if strings.HasPrefix(spec.Action, "open_") {
		return spec.EstimatedNotional
	}
	return 0
}

func manualExecutionIntent(p *store.ActionProposal, spec manualTradeSpec) *store.ExecutionIntent {
	opID := manualOperationID(p.ID)
	side := canonical.Side(manualSpecSide(spec))
	return &store.ExecutionIntent{
		ID: opID, ActionID: opID,
		AccountKey:  strings.TrimSpace(spec.AccountKey),
		Cause:       store.IntentCauseAssistantTrade,
		UserID:      p.UserID,
		Symbol:      canonical.Symbol(spec.Symbol),
		Side:        side,
		Action:      spec.Action,
		LifecycleID: spec.LifecycleID, LifecycleRevision: spec.LifecycleRevision,
		AuthorizationMode: store.IntentAuthUserConfirmed,
		RequestedQuantity: manualIntentQuantity(spec),
		RiskBounded:       true,
		RiskReserved:      manualIntentRiskReserved(spec),
		ExpectedPosition:  canonical.Symbol(spec.Symbol) + "/" + side,
	}
}

func (e *manualTradeExecutor) manualDispatchRequest(p *store.ActionProposal, spec manualTradeSpec) trader.IntentDispatchRequest {
	opID := manualOperationID(p.ID)
	side := canonical.Side(manualSpecSide(spec))
	return trader.IntentDispatchRequest{
		Store:             e.agent.store,
		AccountKey:        strings.TrimSpace(spec.AccountKey),
		ActionID:          opID,
		Cause:             store.IntentCauseAssistantTrade,
		UserID:            p.UserID,
		Symbol:            canonical.Symbol(spec.Symbol),
		Side:              side,
		Action:            spec.Action,
		LifecycleID:       spec.LifecycleID,
		LifecycleRevision: spec.LifecycleRevision,
		AuthorizationMode: store.IntentAuthUserConfirmed,
		Quantity:          manualIntentQuantity(spec),
		RiskBounded:       true,
		RiskReserved:      manualIntentRiskReserved(spec),
		ExpectedPosition:  canonical.Symbol(spec.Symbol) + "/" + side,
	}
}

func tradeRefreshScopes() []string {
	return []string{"positions", "account", "orders", "workspace_summary"}
}

func manualNumbersEqual(a, b float64) bool {
	if math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) || math.IsInf(b, 0) {
		return false
	}
	scale := math.Max(math.Abs(a), math.Abs(b))
	if scale == 0 {
		return true
	}
	return math.Abs(a-b) <= scale*1e-9+1e-12
}

type manualPreSendFailure struct {
	Cause error
}

func (e *manualPreSendFailure) Error() string {
	return "manual trade pre-send verification failed"
}

func (e *manualPreSendFailure) reason() string {
	if e == nil || e.Cause == nil {
		return "manual trade pre-send verification failed"
	}
	return e.Cause.Error()
}

func (e *manualTradeExecutor) PrevalidateTradeProposal(
	ctx context.Context,
	uid string,
	row *store.ActionProposal,
	card ActionProposal,
	option string,
) (*preparedManualTrade, error) {
	if e == nil || e.agent == nil || e.agent.store == nil {
		return nil, fmt.Errorf("%w: store unavailable", ErrProposalValidation)
	}
	if !sessionPolicyFromContext(ctx).CanExecuteTrade || e.agent.config == nil || !e.agent.config.AllowTradeExecution {
		return nil, fmt.Errorf("%w: trade permission revoked", ErrProposalStale)
	}
	spec, err := decodeManualTradeSpec(row.ArgsJSON)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProposalValidation, err)
	}
	ex, err := e.agent.store.Exchange().GetByID(uid, spec.ExchangeID)
	if err != nil || !exchangeUsableForManualTrade(ex) {
		return nil, fmt.Errorf("%w: trading account %s is unavailable", ErrProposalStale, spec.ExchangeID)
	}
	adapter, err := e.agent.buildManualTradeAdapter(ex)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProposalStale, err)
	}
	key, err := e.agent.verifyManualAccountIdentity(ctx, ex, adapter)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProposalStale, err)
	}
	if key != spec.AccountKey {
		return nil, fmt.Errorf("%w: trading account identity changed", ErrProposalStale)
	}
	if err := e.agent.checkManualAccountAuthority(uid, key, spec.Action); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProposalStale, err)
	}
	blocked, reason, err := e.agent.store.ExecutionIntent().HasPendingConflict(key, spec.Symbol)
	if err != nil {
		return nil, fmt.Errorf("%w: inspect pending intents: %v", ErrProposalStale, err)
	}
	if blocked {
		return nil, fmt.Errorf("%w: %s", ErrProposalStale, reason)
	}
	snapshot, err := e.agent.readManualAccountSnapshot(ctx, uid, ex, adapter, key)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrProposalStale, err)
	}
	if _, err := e.agent.evaluateManualTradeState(ctx, uid, spec, ex, adapter, snapshot); err != nil {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrProposalStale, err)
	}
	return &preparedManualTrade{Spec: spec, Snapshot: snapshot}, nil
}

func (e *manualTradeExecutor) ExecuteTradeProposal(ctx context.Context, tx *gorm.DB, p *store.ActionProposal, option string) (store.ProposalResult, error) {
	if e == nil || e.agent == nil || e.agent.store == nil {
		return store.ProposalResult{}, fmt.Errorf("%w: agent store unavailable", ErrProposalExecution)
	}
	if !sessionPolicyFromContext(ctx).CanExecuteTrade || e.agent.config == nil || !e.agent.config.AllowTradeExecution {
		return store.ProposalResult{}, fmt.Errorf("%w: trade permission revoked", ErrProposalExecution)
	}
	spec, err := decodeManualTradeSpec(p.ArgsJSON)
	if err != nil {
		return store.ProposalResult{}, fmt.Errorf("%w: %v", ErrProposalExecution, err)
	}
	return prepareManualTradeProposalIntentTx(tx, p, spec)
}

// PrepareManualTradeProposalIntentTx prepares the unique ExecutionIntent for a
// canonical manual trade spec on the caller's TX1 transaction and returns the
// initial prepared ProposalResult to persist on the proposal row in TX1.
func PrepareManualTradeProposalIntentTx(tx *gorm.DB, p *store.ActionProposal, spec ManualTradeSpec) (store.ProposalResult, error) {
	return prepareManualTradeProposalIntentTx(tx, p, spec)
}

func prepareManualTradeProposalIntentTx(tx *gorm.DB, p *store.ActionProposal, spec manualTradeSpec) (store.ProposalResult, error) {
	if tx == nil || p == nil {
		return store.ProposalResult{}, fmt.Errorf("%w: tx and proposal are required for manual trade prepare", ErrProposalExecution)
	}
	intent := manualExecutionIntent(p, spec)
	prepared, _, err := store.NewExecutionIntentStore(tx).PrepareTx(tx, intent)
	if err != nil {
		return store.ProposalResult{}, err
	}
	return store.ProposalResult{
		OperationID:   intent.ID,
		Stage:         prepared.Stage,
		RefreshScopes: tradeRefreshScopes(),
		Payload: map[string]any{
			"operation_id": intent.ID,
			"exchange_id":  spec.ExchangeID,
			"account_key":  spec.AccountKey,
			"action":       spec.Action,
			"symbol":       canonical.Symbol(spec.Symbol),
			"side":         strings.ToLower(manualSpecSide(spec)),
		},
	}, nil
}

func (a *Agent) evaluateManualTradeState(
	ctx context.Context,
	uid string,
	spec manualTradeSpec,
	ex *store.Exchange,
	adapter trader.Trader,
	snapshot *manualAccountSnapshot,
) (*manualTradeEvaluation, error) {
	trade := manualTradeActionFromSpec(spec)
	wantStock := a.resolveStockSymbol(trade.Symbol)
	risk := a.manualRiskProfileForAccount(uid, ex, snapshot.AccountKey)
	cross := risk.IsCrossMargin
	if spec.IsCrossMargin != nil {
		cross = *spec.IsCrossMargin
	}
	selected := manualSelectedTrader{
		cfg: risk.Config, equity: snapshot.Balance.Equity, available: snapshot.Balance.Available,
		exchange: ex.ExchangeType, cross: cross, riskSource: risk.Source,
	}
	side := manualSpecSide(spec)
	if !strings.HasPrefix(spec.Action, "open_") {
		explicitSide, sideErr := ValidateNonOpenPositionSide(spec.Action, spec.PositionSide)
		if sideErr != nil {
			return nil, sideErr
		}
		side = explicitSide
		if spec.PositionQuantity <= 0 {
			return nil, fmt.Errorf("position_quantity must be positive for non-open manual trade")
		}
		pos, ok := snapshot.findPosition(spec.Symbol, side)
		if !ok {
			a.invalidateManualPositionLifecycle(spec, snapshot, nil, "manual_intervention")
			return nil, fmt.Errorf("position %s %s no longer exists", side, canonical.Symbol(spec.Symbol))
		}
		if !manualNumbersEqual(pos.Quantity, spec.PositionQuantity) ||
			!manualNumbersEqual(pos.EntryPrice, spec.PositionEntryPrice) ||
			(spec.PositionLeverage > 0 && pos.Leverage > 0 && pos.Leverage != spec.PositionLeverage) {
			a.invalidateManualPositionLifecycle(spec, snapshot, &pos, "manual_intervention")
			return nil, fmt.Errorf("position %s %s changed since the card was shown", side, canonical.Symbol(spec.Symbol))
		}
		if spec.LifecycleID == "" {
			return nil, fmt.Errorf("position lifecycle is missing")
		}
		lc, err := a.store.PositionManagement().GetLifecycle(spec.LifecycleID)
		if err != nil {
			return nil, fmt.Errorf("read position lifecycle: %w", err)
		}
		if lc == nil || lc.EndAt != 0 || lc.Revision != spec.LifecycleRevision ||
			lc.AccountKey != spec.AccountKey || canonical.Symbol(lc.Contract) != canonical.Symbol(spec.Symbol) ||
			canonical.Side(lc.Side) != canonical.Side(side) {
			return nil, fmt.Errorf("position lifecycle changed since the card was shown")
		}
		openLc, openErr := a.store.PositionManagement().OpenLifecycleByKey(spec.AccountKey, canonical.Symbol(spec.Symbol), canonical.Side(side))
		if openErr != nil || openLc == nil || openLc.ID != lc.ID {
			return nil, fmt.Errorf("position lifecycle was replaced since the card was shown")
		}
		trade.PositionSide = side
		if spec.Quantity > 0 {
			trade.Quantity = spec.Quantity
		} else if spec.Action == "close_long" || spec.Action == "close_short" {
			trade.Quantity = pos.Quantity
		}
	}
	if err := validateTradeAction(trade, wantStock, selected, adapter); err != nil {
		return nil, err
	}
	if trade.RequiresLargeOrderConfirmation && !spec.RequiresLarge {
		return nil, fmt.Errorf(
			"order now requires large-order confirmation (notional %.2f USDT >= %.2f USDT)",
			trade.EstimatedNotional, snapshot.Balance.Equity*tradeLargeOrderEquityRatio,
		)
	}
	return &manualTradeEvaluation{Trade: trade, Selected: selected, WantStock: wantStock, Risk: risk}, nil
}

func (a *Agent) invalidateManualPositionLifecycle(spec manualTradeSpec, snapshot *manualAccountSnapshot, live *manualPositionSnapshot, reason string) {
	if a == nil || a.store == nil || snapshot == nil {
		return
	}
	nowMs := time.Now().UTC().UnixMilli()
	if live != nil && live.Quantity > 0 {
		mark := live.MarkPrice
		if mark <= 0 {
			mark = live.EntryPrice
		}
		_, _ = a.store.PositionManagement().ObservePosition(
			spec.AccountKey, canonical.Symbol(spec.Symbol), canonical.Side(manualSpecSide(spec)),
			live.Quantity, live.EntryPrice, mark, nowMs, store.LifecycleOriginExternal, 0, nowMs,
		)
		return
	}
	if spec.LifecycleID != "" {
		_ = a.store.PositionManagement().CloseLifecycle(spec.LifecycleID, nowMs, reason)
	}
}

func manualOrderID(result map[string]interface{}) string {
	if result == nil {
		return ""
	}
	raw, ok := result["orderId"]
	if !ok {
		raw = result["order_id"]
	}
	switch v := raw.(type) {
	case string:
		return v
	case int64:
		return fmt.Sprintf("%d", v)
	case int:
		return fmt.Sprintf("%d", v)
	case float64:
		return fmt.Sprintf("%.0f", v)
	default:
		if raw == nil {
			return ""
		}
		return fmt.Sprintf("%v", raw)
	}
}

func manualUnknownSendError(err error) (error, bool) {
	if err == nil {
		return nil, false
	}
	if errors.Is(err, types.ErrCloseIncomplete) {
		return err, false
	}
	if trader.IsUnknownSendOutcome(err) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("i/o timeout: %w", err), true
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{
		"timed out", "timeout", "deadline exceeded", "connection reset",
		"broken pipe", "unexpected eof", "temporary failure", "connection refused",
	} {
		if strings.Contains(text, marker) {
			return fmt.Errorf("i/o timeout: %w", err), true
		}
	}
	return err, false
}

func (a *Agent) sendManualTradeAction(
	ctx context.Context,
	trade *TradeAction,
	spec manualTradeSpec,
	eval *manualTradeEvaluation,
	adapter tradeUnderlyingTrader,
	snapshot *manualAccountSnapshot,
	capture *manualSendCapture,
) (trader.DispatchSendResult, error) {
	switch trade.Action {
	case "open_long", "open_short":
		opener, ok := adapter.(types.ProtectedOpener)
		if !ok {
			return trader.DispatchSendResult{}, fmt.Errorf("manual open rejected: exchange adapter does not support attached stop-loss/take-profit protection")
		}
		price := trade.EstimatedPrice
		if price <= 0 {
			var err error
			price, err = adapter.GetMarketPrice(trade.Symbol)
			if err != nil || price <= 0 {
				return trader.DispatchSendResult{}, fmt.Errorf("failed to fetch market price for %s: %w", trade.Symbol, err)
			}
		}
		slip := trade.SlipRatio
		if slip <= 0 && !eval.WantStock {
			slip = 0.01
		}
		req := types.ProtectedOpenRequest{
			Symbol: trade.Symbol, NotionalUSD: trade.Quantity * price,
			Leverage: trade.Leverage, IsCrossMargin: resolveSelectedMarginMode(trade, eval.Selected),
			StopLoss: trade.StopLoss, TakeProfit: trade.TakeProfit,
			SlipRatio: slip, OrderText: types.OrderTextManual,
		}
		var res types.ProtectedOpenResult
		var err error
		if trade.Action == "open_long" {
			res, err = opener.OpenLongProtected(req)
		} else {
			res, err = opener.OpenShortProtected(req)
		}
		if err != nil {
			wrapped, unknown := manualUnknownSendError(err)
			return trader.DispatchSendResult{
				ExchangeOrderID: res.OrderID,
				UnknownOutcome:  unknown,
			}, wrapped
		}
		if res.StopLoss > 0 {
			trade.StopLoss = res.StopLoss
		}
		if res.TakeProfit > 0 {
			trade.TakeProfit = res.TakeProfit
		}
		if res.Contracts != "" {
			trade.Contracts = res.Contracts
		}
		capture.OpenResult = &res
		if verifyErr := opener.VerifyOrderProtection(trade.Symbol, res.OrderID); verifyErr != nil {
			// Explicit protection verification failure is recorded honestly. A
			// timeout is handled above before this point and never reaches any
			// emergency close.
			capture.VerifyErr = verifyErr
		}
		return trader.DispatchSendResult{ExchangeOrderID: res.OrderID, Accepted: true}, nil
	case "close_long", "close_short":
		qty := trade.Quantity
		if qty <= 0 {
			qty = spec.PositionQuantity
		}
		var result map[string]interface{}
		var err error
		if trade.Action == "close_long" {
			result, err = adapter.CloseLong(trade.Symbol, qty)
		} else {
			result, err = adapter.CloseShort(trade.Symbol, qty)
		}
		capture.CloseResult = result
		if err != nil {
			wrapped, unknown := manualUnknownSendError(err)
			return trader.DispatchSendResult{ExchangeOrderID: manualOrderID(result), UnknownOutcome: unknown}, wrapped
		}
		return trader.DispatchSendResult{ExchangeOrderID: manualOrderID(result), Accepted: true}, nil
	case "close_long_partial", "close_short_partial":
		closer, ok := adapter.(types.PartialCloser)
		if !ok {
			return trader.DispatchSendResult{}, fmt.Errorf("partial close rejected: exchange adapter does not support partial close")
		}
		side := "long"
		if trade.Action == "close_short_partial" {
			side = "short"
		}
		res, err := closer.ClosePartial(types.PartialCloseRequest{Symbol: trade.Symbol, Side: side, Percent: trade.ClosePercent})
		if err == nil {
			capture.PartialResult = &res
		}
		if err != nil {
			wrapped, unknown := manualUnknownSendError(err)
			return trader.DispatchSendResult{ExchangeOrderID: res.OrderID, UnknownOutcome: unknown}, wrapped
		}
		return trader.DispatchSendResult{ExchangeOrderID: res.OrderID, Accepted: true}, nil
	case "update_stop_loss", "update_take_profit":
		mgr, ok := adapter.(types.ProtectiveOrderManager)
		if !ok {
			return trader.DispatchSendResult{}, fmt.Errorf("protection update rejected: exchange adapter does not support protective order management")
		}
		kind := types.ProtectionStopLoss
		target := trade.StopLoss
		if trade.Action == "update_take_profit" {
			kind = types.ProtectionTakeProfit
			target = trade.TakeProfit
		}
		principal := 0.0
		if kind == types.ProtectionStopLoss && snapshot != nil {
			principal = snapshot.Balance.Principal
		}
		if kind == types.ProtectionStopLoss && snapshot != nil && principal > 0 {
			if pos, ok := snapshot.findPosition(trade.Symbol, manualSpecSide(spec)); ok {
				// Gate 上限错误是无类型字符串；先用本地数值上限校验返回可识别的类型化拒绝。
				if capErr := kernel.ValidatePositionStopLossLoss(kernel.PositionInfo{
					Side: manualSpecSide(spec), EntryPrice: pos.EntryPrice, Quantity: pos.Quantity,
				}, target, principal); capErr != nil {
					return trader.DispatchSendResult{}, capErr
				}
			}
		}
		res, err := mgr.UpdateProtection(types.ProtectionUpdateRequest{
			Symbol: trade.Symbol, Side: manualSpecSide(spec), Kind: kind, Price: target,
			AccountKey: spec.AccountKey, LifecycleID: spec.LifecycleID, LifecycleRevision: spec.LifecycleRevision,
			Principal: principal, MaxLossPercent: kernel.MaxLossPercentOfPrincipal,
		})
		if err != nil {
			if errors.Is(err, types.ErrPositionUnprotected) {
				capture.UnprotectedErr = err
			}
			wrapped, unknown := manualUnknownSendError(err)
			return trader.DispatchSendResult{UnknownOutcome: unknown}, wrapped
		}
		capture.ProtectionResult = &res
		return trader.DispatchSendResult{ExchangeOrderID: res.OrderID, Accepted: true}, nil
	case "set_trailing_stop":
		manager, ok := adapter.(types.TrailingStopManager)
		if !ok {
			return trader.DispatchSendResult{}, fmt.Errorf("trailing stop rejected: exchange adapter does not support native trailing stops")
		}
		res, err := manager.SetTrailingStop(types.TrailingStopRequest{
			Symbol: trade.Symbol, Side: manualSpecSide(spec),
			CallbackPercent: trade.TrailingOffsetPct, ActivationPrice: trade.TrailingActivationPrice,
			PriceType: trade.TrailingPriceType,
		})
		if err != nil {
			wrapped, unknown := manualUnknownSendError(err)
			return trader.DispatchSendResult{UnknownOutcome: unknown}, wrapped
		}
		capture.TrailingResult = &res
		return trader.DispatchSendResult{ExchangeOrderID: res.OrderID, Accepted: true}, nil
	case "cancel_trailing_stop":
		manager, ok := adapter.(types.TrailingStopManager)
		if !ok {
			return trader.DispatchSendResult{}, fmt.Errorf("cancel trailing stop rejected: exchange adapter does not support native trailing stops")
		}
		_, err := manager.CancelTrailingStop(trade.Symbol, manualSpecSide(spec))
		if err != nil {
			wrapped, unknown := manualUnknownSendError(err)
			return trader.DispatchSendResult{UnknownOutcome: unknown}, wrapped
		}
		return trader.DispatchSendResult{Accepted: true}, nil
	default:
		return trader.DispatchSendResult{}, fmt.Errorf("unknown manual trade action: %s", trade.Action)
	}
}

func (e *manualTradeExecutor) DispatchTradeProposal(ctx context.Context, uid string, row *store.ActionProposal) (store.ProposalResult, error) {
	if e == nil || e.agent == nil || e.agent.store == nil {
		return store.ProposalResult{}, fmt.Errorf("%w: agent store unavailable", ErrProposalExecution)
	}
	spec, err := decodeManualTradeSpec(row.ArgsJSON)
	if err != nil {
		return store.ProposalResult{}, fmt.Errorf("%w: %v", ErrProposalExecution, err)
	}
	opID := manualOperationID(row.ID)
	intent, err := e.agent.store.ExecutionIntent().GetByAccountAction(spec.AccountKey, opID)
	if err != nil {
		return store.ProposalResult{}, err
	}
	if intent == nil {
		return store.ProposalResult{}, fmt.Errorf("%w: manual trade intent %s is missing", ErrProposalExecution, opID)
	}
	if intent.Stage != store.IntentStagePrepared {
		if stored, ok := e.storedResult(ctx, uid, row, opID); ok {
			return stored, nil
		}
		if intent.Stage == store.IntentStageUnknown {
			result := e.resultFromIntent(row, spec, intent, nil, nil)
			result.Stage = "pending_verification"
			if ex, err := e.agent.store.Exchange().GetByID(uid, spec.ExchangeID); err == nil && ex != nil {
				if adapter, buildErr := e.agent.buildManualTradeAdapter(ex); buildErr == nil {
					result.Payload["verification"] = e.manualVerifyUnknownOutcome(adapter, spec)
				}
			}
			return result, nil
		}
		return e.resultFromIntent(row, spec, intent, nil, nil), nil
	}
	if !sessionPolicyFromContext(ctx).CanExecuteTrade || e.agent.config == nil || !e.agent.config.AllowTradeExecution {
		_ = e.agent.store.ExecutionIntent().MarkNotSent(intent.ID, "trade permission revoked")
		latest, _ := e.agent.store.ExecutionIntent().Get(intent.ID)
		return e.resultFromIntent(row, spec, latest, nil, errors.New("trade permission revoked")), nil
	}
	ex, err := e.agent.store.Exchange().GetByID(uid, spec.ExchangeID)
	if err != nil || !exchangeUsableForManualTrade(ex) {
		_ = e.agent.store.ExecutionIntent().MarkNotSent(intent.ID, "trading account unavailable")
		latest, _ := e.agent.store.ExecutionIntent().Get(intent.ID)
		return e.resultFromIntent(row, spec, latest, nil, errors.New("trading account unavailable")), nil
	}
	if ex.AccountKey == "" || ex.AccountKey != spec.AccountKey {
		_ = e.agent.store.ExecutionIntent().MarkNotSent(intent.ID, "account identity changed")
		latest, _ := e.agent.store.ExecutionIntent().Get(intent.ID)
		return e.resultFromIntent(row, spec, latest, nil, errors.New("account identity changed")), nil
	}
	adapter, err := e.agent.buildManualTradeAdapter(ex)
	if err != nil {
		_ = e.agent.store.ExecutionIntent().MarkNotSent(intent.ID, "exchange adapter unavailable: "+err.Error())
		latest, _ := e.agent.store.ExecutionIntent().Get(intent.ID)
		return e.resultFromIntent(row, spec, latest, nil, err), nil
	}

	var capture manualSendCapture
	var preSendFailure *manualPreSendFailure
	req := e.manualDispatchRequest(row, spec)
	outcome, dispatchErr := trader.DefaultExecutionCoordinator().Dispatch(ctx, req, func(callCtx context.Context, _ *store.ExecutionIntent) (trader.DispatchSendResult, error) {
		if !sessionPolicyFromContext(callCtx).CanExecuteTrade || e.agent.config == nil || !e.agent.config.AllowTradeExecution {
			preSendFailure = &manualPreSendFailure{Cause: errors.New("trade permission revoked")}
			return trader.DispatchSendResult{}, preSendFailure
		}
		freshEx, getErr := e.agent.store.Exchange().GetByID(uid, spec.ExchangeID)
		if getErr != nil || !exchangeUsableForManualTrade(freshEx) {
			preSendFailure = &manualPreSendFailure{Cause: errors.New("trading account is unavailable")}
			return trader.DispatchSendResult{}, preSendFailure
		}
		if freshEx.AccountKey == "" || freshEx.AccountKey != spec.AccountKey {
			preSendFailure = &manualPreSendFailure{Cause: errors.New("account identity changed")}
			return trader.DispatchSendResult{}, preSendFailure
		}
		if manualTradeBeforeSendCheckHook != nil {
			manualTradeBeforeSendCheckHook()
		}
		snapshot, snapErr := e.agent.readManualAccountSnapshot(callCtx, uid, freshEx, adapter, spec.AccountKey)
		if snapErr != nil {
			preSendFailure = &manualPreSendFailure{Cause: snapErr}
			return trader.DispatchSendResult{}, preSendFailure
		}
		if authErr := e.agent.checkManualAccountAuthority(uid, spec.AccountKey, spec.Action); authErr != nil {
			preSendFailure = &manualPreSendFailure{Cause: authErr}
			return trader.DispatchSendResult{}, preSendFailure
		}
		eval, evalErr := e.agent.evaluateManualTradeState(callCtx, uid, spec, freshEx, adapter, snapshot)
		if evalErr != nil {
			preSendFailure = &manualPreSendFailure{Cause: evalErr}
			return trader.DispatchSendResult{}, preSendFailure
		}
		return e.agent.sendManualTradeAction(callCtx, eval.Trade, spec, eval, adapter, snapshot, &capture)
	})

	current, getErr := e.agent.store.ExecutionIntent().Get(intent.ID)
	if getErr != nil {
		return store.ProposalResult{}, getErr
	}
	if current == nil {
		current = outcome.Intent
	}
	if current != nil && current.Stage == store.IntentStagePrepared && dispatchErr != nil {
		// Coordinator stopped before the conditional dispatch commit (for example
		// account lock context cancellation): provably nothing was sent.
		_ = e.agent.store.ExecutionIntent().MarkNotSent(intent.ID, dispatchErr.Error())
		current, _ = e.agent.store.ExecutionIntent().Get(intent.ID)
	}
	var payloadErr error
	switch {
	case preSendFailure != nil:
		_ = e.agent.store.ExecutionIntent().MarkNotSent(intent.ID, preSendFailure.reason())
		current, _ = e.agent.store.ExecutionIntent().Get(intent.ID)
		payloadErr = preSendFailure.Cause
	case errors.Is(dispatchErr, store.ErrIntentStaleAuthority),
		errors.Is(dispatchErr, store.ErrIntentInvalidated),
		errors.Is(dispatchErr, store.ErrIntentConflict),
		errors.Is(dispatchErr, trader.ErrPendingIntentConflict):
		_ = e.agent.store.ExecutionIntent().MarkNotSent(intent.ID, dispatchErr.Error())
		current, _ = e.agent.store.ExecutionIntent().Get(intent.ID)
		payloadErr = dispatchErr
	case dispatchErr != nil && (errors.Is(dispatchErr, types.ErrCloseIncomplete) || manualLooksCloseIncomplete(dispatchErr)):
		_ = e.agent.store.ExecutionIntent().MarkSent(intent.ID, current.ExchangeOrderID)
		current, _ = e.agent.store.ExecutionIntent().Get(intent.ID)
	case errors.Is(dispatchErr, store.ErrIntentPendingVerification):
		// Already marked unknown by the coordinator. Nothing else is sent.
	case dispatchErr != nil:
		payloadErr = dispatchErr
	}
	result := e.resultFromIntent(row, spec, current, &capture, payloadErr)
	if dispatchErr != nil && (errors.Is(dispatchErr, types.ErrCloseIncomplete) || manualLooksCloseIncomplete(dispatchErr)) {
		result.Stage = "close_incomplete"
		result.Payload["remaining"] = e.manualRemainingPosition(adapter, spec)
		result.Payload["requested_quantity"] = spec.PositionQuantity
		result.Payload["error"] = dispatchErr.Error()
	}
	if dispatchErr != nil && errors.Is(dispatchErr, store.ErrIntentPendingVerification) {
		result.Stage = "pending_verification"
		result.Payload["verification"] = e.manualVerifyUnknownOutcome(adapter, spec)
		result.Payload["error"] = dispatchErr.Error()
	}
	if result.Stage == "" || result.Stage == "prepared" {
		result.Stage = store.IntentStageNotSent
		if result.Payload != nil {
			if _, hasErr := result.Payload["error"]; !hasErr {
				result.Payload["error"] = "trade stopped before dispatch"
			}
		}
	}
	if capture.VerifyErr != nil {
		result.Stage = "protection_unverified"
		result.Payload["protection_error"] = capture.VerifyErr.Error()
		e.agent.dispatchManualEmergencyClose(ctx, uid, row, spec, adapter, result.OperationID, &result)
	}
	if capture.UnprotectedErr != nil {
		result.Stage = "protection_unprotected"
		result.Payload["protection_error"] = capture.UnprotectedErr.Error()
		e.agent.dispatchManualEmergencyClose(ctx, uid, row, spec, adapter, result.OperationID, &result)
	}
	if result.Stage == store.IntentStageSent || result.Stage == "protection_unverified" || result.Stage == "close_incomplete" {
		e.agent.recordManualPostSendOutcome(ctx, uid, spec, adapter, &capture, result.Payload)
	}
	return result, nil
}

func manualLooksCloseIncomplete(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "not fully filled") || strings.Contains(text, "left the position open")
}

func (e *manualTradeExecutor) storedResult(ctx context.Context, uid string, row *store.ActionProposal, opID string) (store.ProposalResult, bool) {
	stored, err := e.agent.store.ActionProposal().GetForUser(ctx, uid, row.ID)
	if err != nil || stored == nil {
		return store.ProposalResult{}, false
	}
	res, err := stored.DecodeResult()
	if err != nil || res.OperationID != opID || res.Stage == "" || res.Stage == store.IntentStagePrepared {
		return store.ProposalResult{}, false
	}
	return res, true
}

func (e *manualTradeExecutor) resultFromIntent(row *store.ActionProposal, spec manualTradeSpec, intent *store.ExecutionIntent, capture *manualSendCapture, cause error) store.ProposalResult {
	opID := manualOperationID(row.ID)
	payload := map[string]any{
		"operation_id": opID,
		"exchange_id":  spec.ExchangeID, "account_key": spec.AccountKey,
		"action": spec.Action, "symbol": canonical.Symbol(spec.Symbol),
		"side":     strings.ToLower(manualSpecSide(spec)),
		"quantity": spec.Quantity, "estimated_notional": spec.EstimatedNotional,
		"risk_source": spec.RiskSource, "risk_trader_id": spec.RiskTraderID,
		"large_order_confirmed": spec.RequiresLarge,
	}
	stage := store.IntentStageFailed
	if intent != nil {
		stage = manualIntentViewStage(intent.Stage)
		if intent.ExchangeOrderID != "" {
			payload["order_id"] = intent.ExchangeOrderID
		}
		if intent.LastError != "" && cause == nil {
			payload["error"] = intent.LastError
		}
	}
	if spec.LifecycleID != "" {
		payload["lifecycle_id"] = spec.LifecycleID
		payload["lifecycle_revision"] = spec.LifecycleRevision
	}
	if cause != nil {
		payload["error"] = cause.Error()
		var capErr *kernel.LossAtStopCapError
		if errors.As(cause, &capErr) {
			payload["safe_reason"] = capErr.UserSafeMessage()
		}
	}
	if capture != nil {
		if capture.OpenResult != nil {
			payload["filled_quantity"] = capture.OpenResult.Quantity
			payload["fill_price"] = capture.OpenResult.FillPrice
			payload["contracts"] = capture.OpenResult.Contracts
			if capture.OpenResult.StopLoss > 0 {
				payload["stop_loss"] = capture.OpenResult.StopLoss
			}
			if capture.OpenResult.TakeProfit > 0 {
				payload["take_profit"] = capture.OpenResult.TakeProfit
			}
		}
		if capture.PartialResult != nil {
			payload["contracts"] = capture.PartialResult.Contracts
			payload["remaining"] = capture.PartialResult.Remaining
			payload["filled_quantity"] = capture.PartialResult.Quantity
		}
		if capture.CloseResult != nil {
			if id := manualOrderID(capture.CloseResult); id != "" {
				payload["order_id"] = id
			}
		}
	}
	return store.ProposalResult{
		OperationID: opID, Stage: stage, RefreshScopes: tradeRefreshScopes(), Payload: payload,
	}
}

func manualIntentViewStage(stage string) string {
	switch stage {
	case store.IntentStagePrepared:
		return "prepared"
	case store.IntentStageDispatching:
		return "dispatching"
	case store.IntentStageSent, store.IntentStageConfirmed:
		return store.IntentStageSent
	case store.IntentStageUnknown:
		return "pending_verification"
	case store.IntentStageNotSent:
		return store.IntentStageNotSent
	case store.IntentStageCancelled:
		return store.IntentStageCancelled
	default:
		return store.IntentStageFailed
	}
}

func (e *manualTradeExecutor) manualRemainingPosition(adapter trader.Trader, spec manualTradeSpec) map[string]any {
	out := map[string]any{"quantity_known": false}
	if refresher, ok := adapter.(interface{ ClearPositionsCache() }); ok {
		refresher.ClearPositionsCache()
	}
	positions, err := adapter.GetPositions()
	if err != nil {
		out["read_error"] = err.Error()
		return out
	}
	out["quantity_known"] = true
	snaps := manualPositionSnapshots(positions)
	remaining := 0.0
	for _, p := range snaps {
		if p.Symbol == canonical.Symbol(spec.Symbol) && p.Side == manualSpecSide(spec) {
			remaining = p.Quantity
			break
		}
	}
	out["remaining_quantity"] = remaining
	if spec.PositionQuantity >= remaining {
		out["filled_quantity"] = spec.PositionQuantity - remaining
	}
	return out
}

func (e *manualTradeExecutor) manualVerifyUnknownOutcome(adapter trader.Trader, spec manualTradeSpec) map[string]any {
	out := map[string]any{
		"checked": true, "resent": false, "position_attribution": "unproven",
	}
	if refresher, ok := adapter.(interface{ ClearPositionsCache() }); ok {
		refresher.ClearPositionsCache()
	}
	orders, orderErr := adapter.GetOpenOrders(spec.Symbol)
	if orderErr != nil {
		out["orders_readable"] = false
		out["orders_error"] = orderErr.Error()
	} else {
		out["orders_readable"] = true
		out["open_orders_count"] = len(orders)
	}
	positions, posErr := adapter.GetPositions()
	if posErr != nil {
		out["positions_readable"] = false
		out["positions_error"] = posErr.Error()
		return out
	}
	out["positions_readable"] = true
	matches := 0
	quantity := 0.0
	for _, p := range manualPositionSnapshots(positions) {
		if p.Symbol == canonical.Symbol(spec.Symbol) && p.Side == manualSpecSide(spec) {
			matches++
			quantity += p.Quantity
		}
	}
	out["matching_positions"] = matches
	out["matching_quantity"] = quantity
	return out
}

func (a *Agent) dispatchManualEmergencyClose(
	ctx context.Context,
	uid string,
	row *store.ActionProposal,
	spec manualTradeSpec,
	adapter trader.Trader,
	baseOperationID string,
	result *store.ProposalResult,
) {
	closeView := map[string]any{"resent": false}
	result.Payload["emergency_close"] = closeView
	if refresher, ok := adapter.(interface{ ClearPositionsCache() }); ok {
		refresher.ClearPositionsCache()
	}
	positions, err := adapter.GetPositions()
	if err != nil {
		closeView["stage"] = "read_failed"
		closeView["error"] = err.Error()
		return
	}
	side := manualSpecSide(spec)
	var current *manualPositionSnapshot
	snaps := manualPositionSnapshots(positions)
	for i := range snaps {
		if snaps[i].Symbol == canonical.Symbol(spec.Symbol) && snaps[i].Side == side {
			current = &snaps[i]
			break
		}
	}
	if current == nil {
		closeView["stage"] = "not_needed_no_position"
		closeView["reason"] = "the position is already absent; no close order was sent"
		return
	}
	lc, err := a.ensureManualLifecycle(uid, spec.AccountKey, spec.Symbol, side, *current, time.Now().UTC())
	if err != nil {
		closeView["stage"] = "failed"
		closeView["error"] = err.Error()
		return
	}
	childOperationID := baseOperationID + ":emergency-close"
	closeSpec := spec
	closeSpec.Action = "close_" + side
	closeSpec.Quantity = current.Quantity
	closeSpec.PositionSide = side
	closeSpec.PositionQuantity = current.Quantity
	closeSpec.PositionEntryPrice = current.EntryPrice
	closeSpec.PositionMarkPrice = current.MarkPrice
	closeSpec.PositionLeverage = current.Leverage
	closeSpec.LifecycleID = lc.ID
	closeSpec.LifecycleRevision = lc.Revision
	closeSpec.EstimatedNotional = current.Quantity * current.MarkPrice
	closeSpec.RequiresLarge = false

	sideUpper := canonical.Side(side)
	intent := &store.ExecutionIntent{
		ID: childOperationID, ActionID: childOperationID,
		AccountKey: spec.AccountKey, Cause: store.IntentCauseAssistantTrade,
		UserID: row.UserID, Symbol: canonical.Symbol(spec.Symbol), Side: sideUpper,
		Action: closeSpec.Action, LifecycleID: lc.ID, LifecycleRevision: lc.Revision,
		AuthorizationMode: store.IntentAuthUserConfirmed,
		RequestedQuantity: current.Quantity, RiskBounded: true, RiskReserved: 0,
		ExpectedPosition: canonical.Symbol(spec.Symbol) + "/" + sideUpper,
	}
	prepared, _, err := a.store.ExecutionIntent().Prepare(intent)
	if err != nil {
		closeView["operation_id"] = childOperationID
		closeView["stage"] = "failed"
		closeView["error"] = err.Error()
		return
	}
	closeView["operation_id"] = childOperationID
	if prepared.Stage != store.IntentStagePrepared {
		closeView["stage"] = prepared.Stage
		if prepared.LastError != "" {
			closeView["error"] = prepared.LastError
		}
		if prepared.Stage == store.IntentStageSent || prepared.Stage == store.IntentStageConfirmed {
			result.Stage = "protection_failed_closed"
		}
		return
	}

	var closeOrderID string
	send := func(callCtx context.Context, _ *store.ExecutionIntent) (trader.DispatchSendResult, error) {
		if refresher, ok := adapter.(interface{ ClearPositionsCache() }); ok {
			refresher.ClearPositionsCache()
		}
		livePositions, readErr := adapter.GetPositions()
		if readErr != nil {
			return trader.DispatchSendResult{}, fmt.Errorf("emergency close pre-send position read failed")
		}
		var live *manualPositionSnapshot
		for _, candidate := range manualPositionSnapshots(livePositions) {
			if candidate.Symbol == canonical.Symbol(spec.Symbol) && candidate.Side == side {
				copy := candidate
				live = &copy
				break
			}
		}
		if live == nil ||
			!manualNumbersEqual(live.Quantity, current.Quantity) ||
			!manualNumbersEqual(live.EntryPrice, current.EntryPrice) {
			return trader.DispatchSendResult{}, &manualPreSendFailure{Cause: errors.New("emergency close position changed before send")}
		}
		var closeResult map[string]interface{}
		var closeErr error
		if side == "short" {
			closeResult, closeErr = adapter.CloseShort(closeSpec.Symbol, current.Quantity)
		} else {
			closeResult, closeErr = adapter.CloseLong(closeSpec.Symbol, current.Quantity)
		}
		if closeErr != nil {
			wrapped, unknown := manualUnknownSendError(closeErr)
			return trader.DispatchSendResult{ExchangeOrderID: manualOrderID(closeResult), UnknownOutcome: unknown}, wrapped
		}
		closeOrderID = manualOrderID(closeResult)
		return trader.DispatchSendResult{ExchangeOrderID: closeOrderID, Accepted: true}, nil
	}
	outcome, closeErr := trader.DefaultExecutionCoordinator().Dispatch(ctx, trader.IntentDispatchRequest{
		Store: a.store, AccountKey: spec.AccountKey, ActionID: childOperationID,
		Cause: store.IntentCauseAssistantTrade, UserID: row.UserID,
		Symbol: canonical.Symbol(spec.Symbol), Side: sideUpper, Action: closeSpec.Action,
		LifecycleID: lc.ID, LifecycleRevision: lc.Revision,
		AuthorizationMode: store.IntentAuthUserConfirmed, Quantity: current.Quantity,
		RiskBounded: true, ExpectedPosition: canonical.Symbol(spec.Symbol) + "/" + sideUpper,
	}, send)
	if closeErr != nil {
		switch {
		case errors.Is(closeErr, store.ErrIntentPendingVerification):
			closeView["stage"] = "pending_verification"
		case errors.Is(closeErr, store.ErrIntentAlreadyProcessed) && outcome.Intent != nil:
			closeView["stage"] = outcome.Intent.Stage
		default:
			closeView["stage"] = store.IntentStageFailed
		}
		closeView["error"] = closeErr.Error()
		if outcome.Intent != nil {
			closeView["stage"] = manualIntentViewStage(outcome.Intent.Stage)
		}
		return
	}
	closeView["stage"] = store.IntentStageSent
	if closeOrderID != "" {
		closeView["order_id"] = closeOrderID
	}
	result.Stage = "protection_failed_closed"
	_ = a.store.PositionManagement().CloseLifecycle(lc.ID, time.Now().UTC().UnixMilli(), "protection_failure_close")
}

func (a *Agent) recordManualPostSendOutcome(ctx context.Context, uid string, spec manualTradeSpec, adapter trader.Trader, capture *manualSendCapture, payload map[string]any) {
	if refresher, ok := adapter.(interface{ ClearPositionsCache() }); ok {
		refresher.ClearPositionsCache()
	}
	positions, err := adapter.GetPositions()
	if err != nil {
		payload["post_send_read_error"] = err.Error()
		return
	}
	snaps := manualPositionSnapshots(positions)
	now := time.Now().UTC()
	nowMs := now.UnixMilli()
	side := manualSpecSide(spec)
	symbol := canonical.Symbol(spec.Symbol)
	if strings.HasPrefix(spec.Action, "open_") {
		for _, p := range snaps {
			if p.Symbol != symbol || p.Side != side {
				continue
			}
			if capture.OpenResult != nil && capture.OpenResult.Quantity > 0 &&
				!manualNumbersEqual(p.Quantity, capture.OpenResult.Quantity) {
				payload["lifecycle_warning"] = "visible position quantity differs from this request; attribution left pending"
				return
			}
			mark := p.MarkPrice
			if mark <= 0 {
				mark = p.EntryPrice
			}
			lc, lcErr := a.store.PositionManagement().ObservePosition(
				spec.AccountKey, symbol, canonical.Side(side), p.Quantity, p.EntryPrice, mark,
				nowMs, store.LifecycleOriginManual, nowMs, nowMs,
			)
			if lcErr != nil {
				payload["lifecycle_warning"] = lcErr.Error()
				return
			}
			payload["lifecycle_id"] = lc.ID
			payload["lifecycle_revision"] = lc.Revision
			break
		}
		if manager, ok := adapter.(types.ProtectiveOrderManager); ok {
			if protection, err := manager.PositionProtection(spec.Symbol, side); err == nil {
				payload["protection_status"] = string(protection.Status)
				payload["protection_known"] = protection.Known
				protectionView := map[string]any{
					"status":         string(protection.Status),
					"known":          protection.Known,
					"coverage_valid": protection.CoverageValid,
				}
				if protection.StopLoss > 0 {
					payload["stop_loss"] = protection.StopLoss
					protectionView["stop_loss"] = protection.StopLoss
				}
				if protection.TakeProfit > 0 {
					payload["take_profit"] = protection.TakeProfit
					protectionView["take_profit"] = protection.TakeProfit
				}
				if protection.StopLossOrderID != "" {
					payload["stop_loss_order_id"] = protection.StopLossOrderID
					protectionView["stop_loss_order_id"] = protection.StopLossOrderID
				}
				if protection.TakeProfitOrderID != "" {
					payload["take_profit_order_id"] = protection.TakeProfitOrderID
					protectionView["take_profit_order_id"] = protection.TakeProfitOrderID
				}
				payload["protection"] = protectionView
			}
		}
		return
	}
	found := false
	for _, p := range snaps {
		if p.Symbol == symbol && p.Side == side {
			found = true
			mark := p.MarkPrice
			if mark <= 0 {
				mark = p.EntryPrice
			}
			if lc, lcErr := a.store.PositionManagement().ObservePosition(
				spec.AccountKey, symbol, canonical.Side(side), p.Quantity, p.EntryPrice, mark,
				nowMs, store.LifecycleOriginExternal, 0, nowMs,
			); lcErr == nil {
				payload["lifecycle_id"] = lc.ID
				payload["lifecycle_revision"] = lc.Revision
			}
			payload["remaining_quantity"] = p.Quantity
			break
		}
	}
	if !found && spec.LifecycleID != "" {
		if err := a.store.PositionManagement().CloseLifecycle(spec.LifecycleID, nowMs, "manual_close"); err == nil {
			payload["lifecycle_closed"] = true
		}
		payload["remaining_quantity"] = 0.0
	}
}

func tradeProposalMessage(lang, stage string, payload map[string]any, already bool) string {
	en := normalizeProposalLang(lang) == "en"
	reason := ""
	if payload != nil {
		if raw, ok := payload["safe_reason"].(string); ok {
			reason = strings.TrimSpace(raw)
		}
	}
	var msg string
	switch stage {
	case store.IntentStageSent, store.IntentStageConfirmed:
		if en {
			msg = "Trade submitted once through the deterministic execution boundary."
		} else {
			msg = "交易已通过确定性执行边界提交一次。"
		}
	case "pending_verification":
		if en {
			msg = "The exchange outcome is pending verification. Real orders and positions were checked and the request was not resent."
		} else {
			msg = "交易结果待核：已先查证真实委托与持仓，未盲目重发或误平。"
		}
	case "close_incomplete":
		if en {
			msg = "The close order was accepted but the position was not fully closed. The system did not resend automatically."
		} else {
			msg = "平仓单已受理但未完全平仓；系统未自动重发。"
		}
	case "protection_unverified":
		if en {
			msg = "The open order was accepted but attached protection could not be verified; manual follow-up is required."
		} else {
			msg = "开仓单已受理，但随单保护未能核实；需要人工跟进。"
		}
	case "protection_unprotected":
		if en {
			msg = "The protection update left the position unprotected; the result is reported for immediate handling."
		} else {
			msg = "保护修改后仓位保护不足；结果已如实反馈，需要立即处理。"
		}
	case store.IntentStageNotSent:
		if en {
			msg = "The trade was not sent because the pre-send check failed."
		} else {
			msg = "提交前校验未通过，交易未发送。"
		}
	case store.IntentStageFailed:
		if en {
			msg = "The trade was not executed."
		} else {
			msg = "交易执行失败。"
		}
	default:
		if en {
			msg = "The trade is still being processed."
		} else {
			msg = "交易仍在处理中。"
		}
	}
	if reason != "" {
		if en {
			msg += " Reason: " + reason
		} else {
			msg += " 原因：" + reason
		}
	}
	if already {
		if en {
			msg = "This action was already processed. " + msg
		} else {
			msg = "该操作已处理：" + msg
		}
	}
	return msg
}

var _ TradeProposalExecutor = (*manualTradeExecutor)(nil)
var _ tradeProposalPrevalidator = (*manualTradeExecutor)(nil)
var _ tradeProposalDispatcher = (*manualTradeExecutor)(nil)
