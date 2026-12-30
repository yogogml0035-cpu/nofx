package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	nofxiagent "nofx/agent"
	"nofx/canonical"
	"nofx/store"
)

const (
	// Aligned with agent/trade.go equity-tier rules (ticket 24).
	tgTradeLargeOrderNotionalUSDT = 5_000.0
	tgTradeHardMaxOrderNotional   = 100_000.0
	tgTradeLargeOrderEquityRatio  = 0.25
	tgTradeHardMaxOrderEquityRate = 1.00
)

// ManualTradeExecutor performs the actual post-confirmation manual trade when
// wired by the host process or test harness. Standalone telegram.Start leaves
// it nil and fails honestly instead of simulating execution.
type ManualTradeExecutor interface {
	ExecuteManualTrade(ctx context.Context, userID string, proposalID, option string, spec ManualTradeSpec) (map[string]any, error)
}

// EquityFetcher reads real-time equity, available balance and reference price
// for manual trade tier checks.
type EquityFetcher func(ctx context.Context, userID string, ex *store.Exchange, symbol string) (equity, available, price float64, err error)

// ManualAccountChoice mirrors agent's account clarification option shape.
type ManualAccountChoice struct {
	ExchangeID  string `json:"exchange_id"`
	Exchange    string `json:"exchange"`
	Name        string `json:"name"`
	AccountName string `json:"account_name"`
	Testnet     bool   `json:"testnet"`
}

// ManualAccountClarification mirrors ticket 24's account_clarification_required
// payload so Telegram clients handle multi-account disambiguation identically.
type ManualAccountClarification struct {
	Status       string                `json:"status"`
	RequiresPick bool                  `json:"requires_account_selection"`
	Message      string                `json:"message"`
	Accounts     []ManualAccountChoice `json:"accounts"`
}

// ManualTradeArgs is the structured tool payload for draft_manual_trade.
type ManualTradeArgs struct {
	Action       string  `json:"action"`
	Symbol       string  `json:"symbol"`
	ExchangeID   string  `json:"exchange_id"`
	TraderID     string  `json:"trader_id"`
	Quantity     float64 `json:"quantity"`
	NotionalUSD  float64 `json:"notional_usd"`
	ClosePercent float64 `json:"close_percent"`
	Leverage     int     `json:"leverage"`
	StopLoss     float64 `json:"stop_loss"`
	TakeProfit   float64 `json:"take_profit"`
	Confirmed    bool    `json:"confirmed,omitempty"` // ignored structurally

	PositionSide            string  `json:"position_side,omitempty"`
	LifecycleID             string  `json:"lifecycle_id,omitempty"`
	LifecycleRevision       int64   `json:"lifecycle_revision,omitempty"`
	Revision                int64   `json:"revision,omitempty"`
	PositionQuantity        float64 `json:"position_quantity,omitempty"`
	TrailingOffsetPct       float64 `json:"trailing_offset_pct,omitempty"`
	TrailingActivationPrice float64 `json:"trailing_activation_price,omitempty"`
	TrailingPriceType       string  `json:"trailing_price_type,omitempty"`
	IsCrossMargin           *bool   `json:"is_cross_margin,omitempty"`
	SlipRatio               float64 `json:"slip_ratio,omitempty"`
}

// ManualTradeSpec aliases the canonical manual trade spec shared with Web NOFXi.
type ManualTradeSpec = nofxiagent.ManualTradeSpec

var (
	// ErrTradeExecutorUnavailable is returned when confirming a trade.execute
	// proposal without a host ManualTradeExecutor wired.
	ErrTradeExecutorUnavailable = errors.New("manual trade executor is not wired on standalone telegram bot")
)

var validManualActions = map[string]bool{
	"open_long": true, "open_short": true,
	"close_long": true, "close_short": true,
	"close_long_partial": true, "close_short_partial": true,
	"update_stop_loss": true, "update_take_profit": true,
	"set_trailing_stop": true, "cancel_trailing_stop": true,
}

func usableExchanges(st *store.Store, userID string) ([]*store.Exchange, error) {
	list, err := st.Exchange().List(userID)
	if err != nil {
		return nil, err
	}
	out := make([]*store.Exchange, 0, len(list))
	for _, ex := range list {
		if ex == nil || !ex.Enabled || strings.TrimSpace(ex.ExchangeType) == "" {
			continue
		}
		missing := store.MissingRequiredExchangeCredentialFields(
			ex.ExchangeType,
			string(ex.APIKey), string(ex.SecretKey), string(ex.Passphrase),
			ex.AsterUser, ex.AsterSigner, string(ex.AsterPrivateKey),
			ex.LighterWalletAddr, string(ex.LighterAPIKeyPrivateKey),
		)
		if len(missing) == 0 {
			out = append(out, ex)
		}
	}
	return out, nil
}

func resolveManualExchange(st *store.Store, userID string, args ManualTradeArgs) (*store.Exchange, []*store.Exchange, error) {
	explicitID := strings.TrimSpace(args.ExchangeID)
	if tid := strings.TrimSpace(args.TraderID); tid != "" {
		tr, err := st.Trader().GetByID(tid)
		if err != nil || tr == nil || tr.UserID != userID {
			return nil, nil, fmt.Errorf("trader %q not found", tid)
		}
		if explicitID != "" && tr.ExchangeID != explicitID {
			return nil, nil, fmt.Errorf("trader %q is bound to a different exchange account", tid)
		}
		explicitID = tr.ExchangeID
	}
	usable, err := usableExchanges(st, userID)
	if err != nil {
		return nil, nil, err
	}
	if explicitID != "" {
		for _, ex := range usable {
			if ex.ID == explicitID {
				return ex, usable, nil
			}
		}
		return nil, usable, fmt.Errorf("exchange account %q is not available", explicitID)
	}
	if len(usable) == 0 {
		return nil, nil, errors.New("no usable exchange account configured")
	}
	if len(usable) > 1 {
		return nil, usable, errors.New("multiple usable exchange accounts exist")
	}
	return usable[0], usable, nil
}

func buildAccountChoices(exchanges []*store.Exchange) []ManualAccountChoice {
	choices := make([]ManualAccountChoice, 0, len(exchanges))
	for _, ex := range exchanges {
		choices = append(choices, ManualAccountChoice{
			ExchangeID:  ex.ID,
			Exchange:    ex.ExchangeType,
			Name:        ex.Name,
			AccountName: ex.AccountName,
			Testnet:     ex.Testnet,
		})
	}
	return choices
}

func (a *Agent) fetchManualEquity(ctx context.Context, ex *store.Exchange, symbol string) (float64, float64, float64, error) {
	if a.equityFn != nil {
		return a.equityFn(ctx, a.userID, ex, symbol)
	}
	if a.execClient != nil {
		acct, err := a.execClient.GetAccountState(ctx, ex.ID)
		if err == nil && acct != nil {
			if status, ok := acct["status"].(string); ok && status != "" && status != "ok" {
				return 0, 0, 0, fmt.Errorf("exchange account state unavailable: %s", status)
			}
			eq, _ := acct["total_equity"].(float64)
			avail, _ := acct["available_balance"].(float64)
			if eq > 0 {
				return eq, avail, 0, nil
			}
		}
	}
	return 0, 0, 0, errors.New("live account equity is unavailable")
}

func (a *Agent) draftManualTrade(ctx context.Context, taskID, lang, argsJSON string) (string, *nofxiagent.ActionProposal) {
	if a.st == nil {
		return marshalJSONError("store unavailable"), nil
	}
	var args ManualTradeArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return marshalJSONError("invalid manual trade arguments: " + err.Error()), nil
	}
	args.Action = strings.ToLower(strings.TrimSpace(args.Action))
	if !validManualActions[args.Action] {
		return marshalJSONError("invalid manual trade action: " + args.Action), nil
	}
	isOpen := strings.HasPrefix(args.Action, "open_")
	nonOpenSide := ""
	if args.LifecycleRevision != 0 && args.Revision != 0 && args.LifecycleRevision != args.Revision {
		return marshalJSONError("lifecycle_revision and revision disagree"), nil
	}
	if !isOpen {
		side, sideErr := nofxiagent.ValidateNonOpenPositionSide(args.Action, args.PositionSide)
		if sideErr != nil {
			return marshalJSONError(sideErr.Error()), nil
		}
		nonOpenSide = side
	}
	symbol := strings.ToUpper(strings.TrimSpace(args.Symbol))
	if symbol == "" {
		return marshalJSONError("symbol is required"), nil
	}
	if !strings.HasSuffix(symbol, "USDT") {
		symbol += "USDT"
	}

	binding, err := a.captureBinding()
	if err != nil {
		return marshalJSONError(err.Error()), nil
	}
	if allowed, reason := a.checkPermission(binding.UserID, binding.ChatID, nofxiagent.ProposalActionTradeExecute); !allowed {
		return marshalJSONError(permissionDeniedText(reason)), nil
	}

	ex, allUsable, err := resolveManualExchange(a.st, binding.UserID, args)
	if err != nil {
		if len(allUsable) > 1 {
			msg := "你有多个可用交易账户，请先指定 exchange_id；当前不会发出任何订单。"
			if isEnglish(lang) {
				msg = "Multiple usable trading accounts exist. Specify exchange_id first; no order has been sent."
			}
			raw, _ := json.Marshal(ManualAccountClarification{
				Status:       "account_clarification_required",
				RequiresPick: true,
				Message:      msg,
				Accounts:     buildAccountChoices(allUsable),
			})
			return string(raw), nil
		}
		return marshalJSONError(err.Error()), nil
	}

	if isOpen {
		if args.Quantity <= 0 && args.NotionalUSD <= 0 {
			return marshalJSONError("quantity or notional_usd must be > 0 for opening positions"), nil
		}
		if args.StopLoss <= 0 || args.TakeProfit <= 0 {
			return marshalJSONError("stop_loss and take_profit are required for protected manual open"), nil
		}
	}

	equity, available, price, err := a.fetchManualEquity(ctx, ex, symbol)
	if err != nil || equity <= 0 {
		return marshalJSONError("unable to verify live account equity for manual trade"), nil
	}

	notional := args.NotionalUSD
	if notional <= 0 && args.Quantity > 0 && price > 0 {
		notional = args.Quantity * price
	}
	if isOpen && notional <= 0 {
		return marshalJSONError("cannot determine order notional without notional_usd or reference price"), nil
	}

	// Enforce exact Ticket 24 caps (at equity=1000: 249 confirm, 250 confirm_large, 1001 reject).
	requiresLarge := false
	if isOpen {
		maxCap := math.Min(tgTradeHardMaxOrderNotional, equity*tgTradeHardMaxOrderEquityRate)
		if notional > maxCap {
			return marshalJSONError(fmt.Sprintf("order notional %.2f USDT exceeds safety cap %.2f USDT (equity %.2f USDT)", notional, maxCap, equity)), nil
		}
		if notional >= equity*tgTradeLargeOrderEquityRatio || notional >= tgTradeLargeOrderNotionalUSDT {
			requiresLarge = true
		}
	}

	spec := ManualTradeSpec{
		Version:                 nofxiagent.ManualTradeSpecVersion,
		ExchangeID:              ex.ID,
		AccountKey:              ex.AccountKey,
		Action:                  args.Action,
		Symbol:                  canonical.Symbol(symbol),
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
		TrailingPriceType:       strings.ToLower(strings.TrimSpace(args.TrailingPriceType)),
		EquityAtProposal:        equity,
		AvailableAtProposal:     available,
		ReferencePrice:          price,
		EstimatedNotional:       notional,
		RequiresLarge:           requiresLarge,
	}
	if !isOpen {
		if strings.TrimSpace(ex.AccountKey) == "" {
			return marshalJSONError("trading account identity is unverified"), nil
		}
		switch args.Action {
		case "close_long_partial", "close_short_partial":
			if args.ClosePercent <= 0 || args.ClosePercent >= 100 {
				return marshalJSONError("close_percent must be strictly between 0 and 100 for partial close"), nil
			}
		case "update_stop_loss":
			if args.StopLoss <= 0 {
				return marshalJSONError("stop_loss must be positive for update_stop_loss"), nil
			}
		case "update_take_profit":
			if args.TakeProfit <= 0 {
				return marshalJSONError("take_profit must be positive for update_take_profit"), nil
			}
		case "set_trailing_stop":
			if args.TrailingOffsetPct < 0.2 || args.TrailingOffsetPct > 10 {
				return marshalJSONError("trailing_offset_pct must be in [0.2, 10.0] for set_trailing_stop"), nil
			}
		}
		contract := canonical.Symbol(symbol)
		openLc, lcErr := a.st.PositionManagement().OpenLifecycleByKey(ex.AccountKey, contract, nonOpenSide)
		if lcErr != nil {
			return marshalJSONError("failed to read position lifecycle: " + lcErr.Error()), nil
		}
		if openLc == nil || openLc.EndAt != 0 {
			return marshalJSONError(fmt.Sprintf("no open %s position lifecycle found for %s", nonOpenSide, contract)), nil
		}
		if trimmed := strings.TrimSpace(args.LifecycleID); trimmed != "" && trimmed != openLc.ID {
			return marshalJSONError("position lifecycle_id does not match the current open position"), nil
		}
		reqRev := args.LifecycleRevision
		if reqRev == 0 {
			reqRev = args.Revision
		}
		if reqRev > 0 && reqRev != openLc.Revision {
			return marshalJSONError(fmt.Sprintf("position revision %d is stale (current revision %d)", reqRev, openLc.Revision)), nil
		}
		if args.PositionQuantity > 0 && math.Abs(args.PositionQuantity-openLc.Quantity) > math.Max(1, openLc.Quantity)*1e-9 {
			return marshalJSONError(fmt.Sprintf("position_quantity %.8g does not match current position %.8g", args.PositionQuantity, openLc.Quantity)), nil
		}
		spec.PositionSide = nonOpenSide
		spec.LifecycleID = openLc.ID
		spec.LifecycleRevision = openLc.Revision
		spec.PositionQuantity = openLc.Quantity
		spec.PositionEntryPrice = openLc.EntryPrice
		spec.PositionMarkPrice = openLc.MarkPrice
		if spec.ReferencePrice <= 0 {
			spec.ReferencePrice = openLc.MarkPrice
			if spec.ReferencePrice <= 0 {
				spec.ReferencePrice = openLc.EntryPrice
			}
		}
		if (args.Action == "close_long" || args.Action == "close_short") && spec.Quantity <= 0 {
			spec.Quantity = spec.PositionQuantity
		}
		notionalQty := spec.PositionQuantity
		if args.Action == "close_long_partial" || args.Action == "close_short_partial" {
			notionalQty = spec.PositionQuantity * spec.ClosePercent / 100
		} else if spec.Quantity > 0 && spec.Quantity < spec.PositionQuantity {
			notionalQty = spec.Quantity
		}
		spec.EstimatedNotional = notionalQty * spec.ReferencePrice
	}

	options := defaultOptions(lang, "primary")
	risk := "medium"
	title := fmt.Sprintf("确认手动交易 %s %s · %s", args.Action, symbol, ex.ID)
	summary := fmt.Sprintf("账户 %s；估算名义 %.2f USDT，当前权益 %.2f USDT。", ex.DisplayName(ex.ID), notional, equity)
	warnings := []string{}
	if isEnglish(lang) {
		title = fmt.Sprintf("Confirm manual trade %s %s · %s", args.Action, symbol, ex.ID)
		summary = fmt.Sprintf("Account %s; estimated notional %.2f USDT, equity %.2f USDT.", ex.DisplayName(ex.ID), notional, equity)
	}
	if requiresLarge {
		risk = "high"
		confirmOpt := nofxiagent.ProposalOption{
			Key:         nofxiagent.ProposalOptionConfirmLarge,
			Label:       "确认大额执行",
			Style:       "danger",
			Description: "名义金额达到大额复核阈值，需明确选择大额确认。",
		}
		cancelLabel := "取消"
		if isEnglish(lang) {
			title = fmt.Sprintf("Confirm large manual trade %s %s · %s", args.Action, symbol, ex.ID)
			confirmOpt.Label = "Confirm large trade"
			confirmOpt.Description = "Notional reached the large-order threshold; explicit large confirmation is required."
			cancelLabel = "Cancel"
			warnings = append(warnings, fmt.Sprintf("Large order review triggered (notional %.2f USDT).", notional))
		} else {
			warnings = append(warnings, fmt.Sprintf("已触发大额复核（名义 %.2f USDT），普通确认不会发单。", notional))
		}
		options = []nofxiagent.ProposalOption{
			confirmOpt,
			{Key: nofxiagent.ProposalOptionCancel, Label: cancelLabel, Style: "secondary"},
		}
	}
	if isOpen {
		if isEnglish(lang) {
			summary += fmt.Sprintf(" Stop-loss %.8g / take-profit %.8g.", args.StopLoss, args.TakeProfit)
		} else {
			summary += fmt.Sprintf(" 随单止损 %.8g / 止盈 %.8g。", args.StopLoss, args.TakeProfit)
		}
	} else {
		if isEnglish(lang) {
			summary += fmt.Sprintf(" Side %s, position quantity %.8g, lifecycle revision %d.", spec.PositionSide, spec.PositionQuantity, spec.LifecycleRevision)
		} else {
			summary += fmt.Sprintf(" 方向 %s，原仓数量 %.8g，生命周期修订 %d。", spec.PositionSide, spec.PositionQuantity, spec.LifecycleRevision)
		}
	}

	diff := []nofxiagent.ProposalDiffItem{
		{Field: "account", Label: labelOr("交易账户", "Account", lang), Before: labelOr("未选择", "none", lang), After: ex.DisplayName(ex.ID) + " (" + ex.ID + ")"},
		{Field: "action", Label: labelOr("动作", "Action", lang), Before: labelOr("未提交", "none", lang), After: args.Action + " " + symbol},
		{Field: "notional", Label: labelOr("名义金额", "Notional", lang), Before: labelOr("未提交", "none", lang), After: fmt.Sprintf("%.2f USDT", notional)},
	}
	reliability := labelOr(
		"实时账户权益与仓位核验；未启动自动交易员，不占用自主运行资格。",
		"Live account equity check; no autonomous trader is started or consumed.",
		lang,
	)

	card, err := a.persistProposal(ctx, taskID, binding, proposalDraftInput{
		ObjectType:      "trade",
		ObjectID:        ex.ID,
		ActionKind:      nofxiagent.ProposalActionTradeExecute,
		ToolName:        "draft_manual_trade",
		Title:           title,
		Summary:         summary,
		Diff:            diff,
		Warnings:        warnings,
		Options:         options,
		Risk:            risk,
		DataReliability: reliability,
		Lang:            lang,
		Payload:         spec,
		ExpiresAt:       time.Now().UTC().Add(proposalTTL),
	})
	if err != nil {
		return marshalJSONError("failed to persist manual trade proposal: " + err.Error()), nil
	}

	raw := marshalPendingCardResult(card, lang)
	var enriched map[string]any
	if json.Unmarshal([]byte(raw), &enriched) == nil {
		enriched["exchange_id"] = spec.ExchangeID
		enriched["account_key"] = spec.AccountKey
		enriched["requires_large_order_confirmation"] = spec.RequiresLarge
		if spec.RequiresLarge {
			enriched["confirmation_option"] = nofxiagent.ProposalOptionConfirmLarge
		} else {
			enriched["confirmation_option"] = nofxiagent.ProposalOptionConfirm
		}
		if b, err := json.Marshal(enriched); err == nil {
			return string(b), &card
		}
	}
	return raw, &card
}

func (a *Agent) verifyTelegramNonOpenTradeIdentity(spec ManualTradeSpec, ex *store.Exchange) error {
	side, err := nofxiagent.ValidateNonOpenPositionSide(spec.Action, spec.PositionSide)
	if err != nil {
		return err
	}
	if ex == nil || strings.TrimSpace(ex.AccountKey) == "" || spec.AccountKey != ex.AccountKey {
		return fmt.Errorf("trading account identity changed")
	}
	if strings.TrimSpace(spec.LifecycleID) == "" || spec.LifecycleRevision <= 0 || spec.PositionQuantity <= 0 {
		return fmt.Errorf("stored position identity is incomplete")
	}
	contract := canonical.Symbol(spec.Symbol)
	lc, lcErr := a.st.PositionManagement().GetLifecycle(spec.LifecycleID)
	if lcErr != nil || lc == nil {
		return fmt.Errorf("position lifecycle no longer exists")
	}
	if lc.EndAt != 0 || lc.Revision != spec.LifecycleRevision || lc.AccountKey != spec.AccountKey ||
		canonical.Symbol(lc.Contract) != contract || lc.Side != canonical.Side(side) {
		return fmt.Errorf("position lifecycle or revision changed since the card was shown")
	}
	openLc, openErr := a.st.PositionManagement().OpenLifecycleByKey(spec.AccountKey, contract, side)
	if openErr != nil || openLc == nil || openLc.ID != lc.ID {
		return fmt.Errorf("position was replaced by a new lifecycle")
	}
	if math.Abs(openLc.Quantity-spec.PositionQuantity) > math.Max(1, spec.PositionQuantity)*1e-9 {
		return fmt.Errorf("position quantity changed since the card was shown")
	}
	return nil
}
