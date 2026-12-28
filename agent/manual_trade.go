package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"gorm.io/gorm"

	"nofx/canonical"
	"nofx/store"
	"nofx/trader/types"
)

const manualTradeSpecVersion = 1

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

	LifecycleID       string `json:"lifecycle_id,omitempty"`
	LifecycleRevision int64  `json:"lifecycle_revision,omitempty"`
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
	options := defaultConfirmCancelOptions(lang, "primary")
	if large {
		options[0].Label = "确认大额执行"
		options[0].Style = "danger"
		if normalizeProposalLang(lang) == "en" {
			options[0].Label = "Confirm large trade"
		}
	}
	return options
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
		PositionSide:            manualActionSide(args.Action),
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
	}
	if spec.EquityAtProposal > 0 {
		spec.MaxOrderNotionalUSDT = math.Min(tradeHardMaxOrderNotionalUSDT, spec.EquityAtProposal*tradeHardMaxOrderEquityRatio)
	}

	if !strings.HasPrefix(args.Action, "open_") {
		if spec.PositionSide == "" {
			spec.PositionSide = manualActionSide(args.Action)
		}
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
	}

	argsJSONSpec, err := manualTradeSpecJSON(spec)
	if err != nil {
		return marshalToolError(err.Error())
	}
	card := manualTradeCard(ex, spec, risk, lang)
	proposal, err := a.ensureProposals().Create(ctx, storeUserID, proposalMeta{
		ObjectType: "trade", ObjectID: ex.ID, ToolName: "execute_trade",
		ArgsJSON: argsJSONSpec, Lang: lang,
		Risk:            cardRisk(spec),
		DataReliability: manualTradeDataReliability(risk, lang),
	}, card)
	if err != nil {
		return marshalToolError("create trade proposal: " + err.Error())
	}
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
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

// manualTradeExecutor is the production TradeProposalExecutor. The complete
// intent dispatch is filled in by the confirmation slices below.
type manualTradeExecutor struct {
	agent *Agent
}

func newManualTradeExecutor(a *Agent) *manualTradeExecutor {
	return &manualTradeExecutor{agent: a}
}

func (e *manualTradeExecutor) ExecuteTradeProposal(ctx context.Context, tx *gorm.DB, p *store.ActionProposal, option string) (store.ProposalResult, error) {
	return store.ProposalResult{}, fmt.Errorf("%w: manual trade executor is not wired yet", ErrProposalExecution)
}

var _ TradeProposalExecutor = (*manualTradeExecutor)(nil)
