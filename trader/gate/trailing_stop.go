package gate

// 原生服务端追踪止损（Gate API v4 /futures/usdt/autoorder/v1/trail/*）：
//
// CRITICAL PRICE_TYPE 枚举差异（已按 Gate 官方 APIv4 v4.106.194 文档与 Go SDK v7.2.184 核实）：
//   - /futures/usdt/price_orders（硬 SL/TP）：0=last, 1=mark, 2=index
//   - /futures/usdt/autoorder/v1/trail/*（追踪止损）：1=last, 2=index, 3=mark（price_type 必填！）
//
// 安全不变量：追踪止损仅作利润锁定附加层，绝不替代硬止损与硬止盈；
// 创建前必须核验持仓存在且已有有效硬止损，且本模块绝不修改或撤销硬 SL/TP。

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"nofx/logger"
	"nofx/trader/types"

	"github.com/antihax/optional"
	"github.com/gate/gateapi-go/v7"
)

const (
	gateTrailPriceTypeLast  int32 = 1
	gateTrailPriceTypeIndex int32 = 2
	gateTrailPriceTypeMark  int32 = 3

	minTrailCallbackPercent = 0.2
	maxTrailCallbackPercent = 10.0
)

func parseTrailPriceType(raw string) (int32, string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "mark":
		return gateTrailPriceTypeMark, "mark", nil
	case "last":
		return gateTrailPriceTypeLast, "last", nil
	case "index":
		return gateTrailPriceTypeIndex, "index", nil
	default:
		return 0, "", fmt.Errorf("invalid trailing price_type %q: must be mark, last, or index", raw)
	}
}

func trailPriceTypeLabel(code int32) string {
	switch code {
	case gateTrailPriceTypeLast:
		return "last"
	case gateTrailPriceTypeIndex:
		return "index"
	case gateTrailPriceTypeMark:
		return "mark"
	default:
		return ""
	}
}

func inferTrailOrderSide(order gateapi.TrailOrder) string {
	if amt, err := parseDecimal("trail amount", order.Amount); err == nil && amt.Sign() != 0 {
		// Closing a LONG sells (negative amount); closing a SHORT buys (positive amount).
		if amt.Sign() < 0 {
			return "long"
		}
		return "short"
	}
	label := strings.ToLower(strings.TrimSpace(order.SideLabel + " " + order.PositionSideOutput))
	if strings.Contains(label, "long") {
		return "long"
	}
	if strings.Contains(label, "short") {
		return "short"
	}
	if order.IsGte {
		return "long"
	}
	return "short"
}

func trailOrderFromGate(contractConvert func(string) string, o gateapi.TrailOrder) types.TrailingStopView {
	act, _ := strconv.ParseFloat(strings.TrimSpace(o.ActivationPrice), 64)
	trig, _ := strconv.ParseFloat(strings.TrimSpace(o.TriggerPrice), 64)
	ext, _ := strconv.ParseFloat(strings.TrimSpace(o.ExtremumPrice), 64)
	sym := o.Contract
	if contractConvert != nil && sym != "" {
		sym = contractConvert(sym)
	}
	return types.TrailingStopView{
		OrderID:         strings.TrimSpace(o.Id),
		Symbol:          sym,
		Side:            inferTrailOrderSide(o),
		Amount:          strings.TrimSpace(o.Amount),
		PriceOffset:     strings.TrimSpace(o.PriceOffset),
		ActivationPrice: act,
		TriggerPrice:    trig,
		ExtremumPrice:   ext,
		PriceType:       trailPriceTypeLabel(o.PriceType),
		Status:          strings.TrimSpace(o.Status),
		Text:            strings.TrimSpace(o.Text),
	}
}

// ListTrailingStops lists currently active (unfinished) Gate server-side trailing stop orders.
func (t *GateTrader) ListTrailingStops(symbol string) ([]types.TrailingStopView, error) {
	opts := &gateapi.GetTrailOrdersOpts{
		IsFinished: optional.NewBool(false),
		PageSize:   optional.NewInt32(20),
	}
	if strings.TrimSpace(symbol) != "" {
		opts.Contract = optional.NewString(t.convertSymbol(symbol))
	}
	env, _, err := t.client.FuturesApi.GetTrailOrders(t.ctx, "usdt", opts)
	if err != nil {
		return nil, fmt.Errorf("failed to list gate trailing stops: %w", err)
	}
	if env.Code != 0 {
		return nil, fmt.Errorf("gate list trailing stops rejected (code=%d): %s", env.Code, env.Message)
	}
	out := make([]types.TrailingStopView, 0, len(env.Data.Orders))
	for _, o := range env.Data.Orders {
		if strings.EqualFold(o.Status, "finished") || strings.EqualFold(o.Status, "cancelled") {
			continue
		}
		out = append(out, trailOrderFromGate(t.revertSymbol, o))
	}
	return out, nil
}

// CancelTrailingStop stops NOFX-managed (text="t-nofx-trail") active trailing stops for symbol (and optional side).
// Hard SL/TP orders are never touched.
func (t *GateTrader) CancelTrailingStop(symbol, side string) ([]string, error) {
	contract := t.convertSymbol(symbol)
	wantSide := ""
	if strings.TrimSpace(side) != "" {
		norm, err := normalizeSide(side)
		if err != nil {
			return nil, err
		}
		wantSide = strings.ToLower(norm)
	}

	active, err := t.ListTrailingStops(contract)
	if err != nil {
		return nil, err
	}
	var cancelled []string
	for _, tr := range active {
		if tr.Text != trailStopText {
			continue
		}
		if wantSide != "" && !strings.EqualFold(tr.Side, wantSide) {
			continue
		}
		idInt, parseErr := strconv.ParseInt(tr.OrderID, 10, 64)
		if parseErr != nil || idInt <= 0 {
			continue
		}
		resp, _, stopErr := t.client.FuturesApi.StopTrailOrder(t.ctx, "usdt", gateapi.StopTrailOrder{Id: idInt})
		if stopErr != nil {
			if isProtectiveOrderGone(stopErr) {
				continue
			}
			return cancelled, fmt.Errorf("failed to stop trailing order %s: %w", tr.OrderID, stopErr)
		}
		if resp.Code != 0 {
			return cancelled, fmt.Errorf("gate stop trailing order %s rejected (code=%d): %s", tr.OrderID, resp.Code, resp.Message)
		}
		cancelled = append(cancelled, tr.OrderID)
	}
	return cancelled, nil
}

// SetTrailingStop creates (or cleanly replaces) a Gate native server-side trailing stop order
// as an additive profit-locking overlay. Hard SL/TP remain untouched and MUST be verified active first.
func (t *GateTrader) SetTrailingStop(req types.TrailingStopRequest) (types.TrailingStopResult, error) {
	normalized, err := normalizeSide(req.Side)
	if err != nil {
		return types.TrailingStopResult{}, err
	}
	symbol := t.convertSymbol(req.Symbol)
	if symbol == "" {
		return types.TrailingStopResult{}, fmt.Errorf("trailing stop symbol is required")
	}

	priceTypeCode, priceTypeName, err := parseTrailPriceType(req.PriceType)
	if err != nil {
		return types.TrailingStopResult{}, err
	}

	hasPct := req.CallbackPercent != 0
	hasAbs := req.PriceOffset != 0
	if hasPct == hasAbs {
		return types.TrailingStopResult{}, fmt.Errorf("specify exactly one of callback_percent or price_offset")
	}
	var offsetText string
	if hasPct {
		if math.IsNaN(req.CallbackPercent) || math.IsInf(req.CallbackPercent, 0) ||
			req.CallbackPercent < minTrailCallbackPercent || req.CallbackPercent > maxTrailCallbackPercent {
			return types.TrailingStopResult{}, fmt.Errorf(
				"trailing callback_percent must be in [%.1f, %.1f], got %v",
				minTrailCallbackPercent, maxTrailCallbackPercent, req.CallbackPercent)
		}
		rounded := math.Round(req.CallbackPercent*100) / 100
		offsetText = strconv.FormatFloat(rounded, 'f', -1, 64) + "%"
	} else {
		if math.IsNaN(req.PriceOffset) || math.IsInf(req.PriceOffset, 0) || req.PriceOffset <= 0 {
			return types.TrailingStopResult{}, fmt.Errorf("trailing price_offset must be positive, got %v", req.PriceOffset)
		}
		offsetText = strconv.FormatFloat(req.PriceOffset, 'f', -1, 64)
	}

	spec, err := t.GetContractSpec(symbol)
	if err != nil {
		return types.TrailingStopResult{}, err
	}
	pos, err := t.findPosition(symbol, normalized)
	if err != nil {
		return types.TrailingStopResult{}, err
	}

	// Safety invariant: hard SL MUST be verified active before arming a trailing stop overlay.
	prot, err := t.PositionProtection(symbol, normalized)
	if err != nil {
		return types.TrailingStopResult{}, fmt.Errorf("cannot verify hard stop loss before setting trailing stop on %s: %w", symbol, err)
	}
	if prot.StopLoss <= 0 {
		return types.TrailingStopResult{}, fmt.Errorf(
			"refusing to arm trailing stop on %s %s without verified active hard stop loss (status=%s)",
			normalized, symbol, prot.Status)
	}

	activationText := "0"
	activationValue := 0.0
	if req.ActivationPrice != 0 {
		if math.IsNaN(req.ActivationPrice) || math.IsInf(req.ActivationPrice, 0) || req.ActivationPrice <= 0 {
			return types.TrailingStopResult{}, fmt.Errorf("trailing activation_price must be positive or 0, got %v", req.ActivationPrice)
		}
		align := PriceAlignUp
		if normalized == "SHORT" {
			align = PriceAlignDown
		}
		alignedText, alignedRat, err := spec.AlignTriggerPrice(req.ActivationPrice, align)
		if err != nil {
			return types.TrailingStopResult{}, fmt.Errorf("invalid trailing activation_price: %w", err)
		}
		activationValue = ratFloat(alignedRat)
		if normalized == "LONG" && activationValue <= prot.StopLoss {
			return types.TrailingStopResult{}, fmt.Errorf(
				"long trailing activation_price %v must be above active hard stop loss %v", activationValue, prot.StopLoss)
		}
		if normalized == "SHORT" && activationValue >= prot.StopLoss {
			return types.TrailingStopResult{}, fmt.Errorf(
				"short trailing activation_price %v must be below active hard stop loss %v", activationValue, prot.StopLoss)
		}
		activationText = alignedText
	}

	posSizeRat, err := parseDecimal("position size", pos.Size)
	if err != nil {
		return types.TrailingStopResult{}, err
	}
	absSizeRat := new(big.Rat).Abs(posSizeRat)
	absContracts, err := formatDecimal(absSizeRat, decimalScale(pos.Size))
	if err != nil {
		return types.TrailingStopResult{}, err
	}
	// Closing a LONG requires negative contract amount; closing a SHORT requires positive contract amount.
	closeAmount := absContracts
	isGte := false
	if normalized == "LONG" {
		closeAmount, err = negateDecimal(absContracts)
		if err != nil {
			return types.TrailingStopResult{}, err
		}
		isGte = true
	}

	// Replace any prior NOFX-managed trailing stop on this symbol+side (hard SL/TP remain active underneath).
	replacedIDs, cancelErr := t.CancelTrailingStop(symbol, normalized)
	if cancelErr != nil {
		logger.Warnf("  [Gate] Pre-replace trailing stop cleanup warning for %s %s: %v", normalized, symbol, cancelErr)
	}

	createReq := gateapi.CreateTrailOrder{
		Contract:        symbol,
		Amount:          closeAmount,
		ActivationPrice: activationText,
		IsGte:           isGte,
		PriceType:       priceTypeCode,
		PriceOffset:     offsetText,
		ReduceOnly:      true,
		PositionRelated: true,
		Text:            trailStopText,
	}
	resp, _, err := t.client.FuturesApi.CreateTrailOrder(t.ctx, "usdt", createReq)
	if err != nil {
		return types.TrailingStopResult{}, fmt.Errorf("failed to create gate trailing stop for %s: %w", symbol, err)
	}
	if resp.Code != 0 {
		return types.TrailingStopResult{}, fmt.Errorf("gate create trailing stop for %s rejected (code=%d): %s", symbol, resp.Code, resp.Message)
	}
	orderID := strings.TrimSpace(resp.Data.Id)
	if orderID == "" {
		return types.TrailingStopResult{}, fmt.Errorf("gate create trailing stop for %s returned empty order id", symbol)
	}

	logger.Infof("  [Gate] Armed trailing stop: %s %s id=%s contracts=%s offset=%s activation=%s price_type=%s (hard SL=%v preserved)",
		normalized, symbol, orderID, absContracts, offsetText, activationText, priceTypeName, prot.StopLoss)
	return types.TrailingStopResult{
		OrderID:         orderID,
		Contract:        symbol,
		Side:            strings.ToLower(normalized),
		Contracts:       absContracts,
		CallbackText:    offsetText,
		ActivationPrice: activationValue,
		PriceType:       priceTypeName,
		ReplacedIDs:     replacedIDs,
	}, nil
}
