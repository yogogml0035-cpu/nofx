package gate

// 止损止盈管理：每轮读取持仓当前的止损止盈（来源是未触发条件单），按模型给出的新价格
// 撤旧建新。条件单改单接口不可用（docs/research/gate/gate-price-order-docs.md H.2：新路径 404、旧路径 code 1077），
// 改单只能撤销旧单再挂新单；执行顺序是「先挂新单并核对 → 撤旧单 → 核对旧单不存在」，
// 失败时撤销新单恢复原保护——任何时刻仓位都保留同类型的保护单（保护不变量）。
// 触发价必须对齐合约价格步长：不对齐的触发价随单 tpsl 会被接受但不创建条件单（F44），
// 仓位级条件单会被交易所直接拒绝。
// 文档依据：docs/research/gate/gate-price-order-docs.md。

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"sync"
	"time"

	"nofx/faultinject"
	"nofx/logger"
	"nofx/store"
	"nofx/trader/types"

	"github.com/gate/gateapi-go/v7"
)

// amendUnsupportedCacheTTL 线上改单接口返回 404 或 APIOrderNotSupportUpdateTouchOrder 时，
// 在该 TTL 内跳过 doomed 的 amend 请求直接走受控撤旧建新，减少每次移动保护单的往返延迟。
const amendUnsupportedCacheTTL = 10 * time.Minute

func (t *GateTrader) isAmendUnsupported() bool {
	t.amendUnsupportedMu.Lock()
	defer t.amendUnsupportedMu.Unlock()
	return !t.amendUnsupportedAt.IsZero() && time.Since(t.amendUnsupportedAt) < amendUnsupportedCacheTTL
}

func (t *GateTrader) markAmendUnsupported() {
	t.amendUnsupportedMu.Lock()
	t.amendUnsupportedAt = time.Now()
	t.amendUnsupportedMu.Unlock()
}

// isAmendRouteUnsupported inspects structured Gate SDK errors rather than raw err.Error()
// so order IDs containing "404"/"1077" or ORDER_NOT_FOUND races can never poison the cache.
func isAmendRouteUnsupported(err error) bool {
	if err == nil {
		return false
	}
	var gateErr gateapi.GateAPIError
	if errors.As(err, &gateErr) {
		label := strings.ToUpper(strings.TrimSpace(gateErr.Label))
		switch label {
		case "APIORDERNOTSUPPORTUPDATETOUCHORDER":
			return true
		case "NOT_FOUND", "METHOD_NOT_ALLOWED":
			return true
		case "ORDER_NOT_FOUND", "AUTO_ORDER_NOT_FOUND":
			return false
		}
		if strings.Contains(strings.ToLower(gateErr.Message), "not support update touch order") {
			return true
		}
	}
	var openErr gateapi.GenericOpenAPIError
	if errors.As(err, &openErr) {
		errText := strings.ToLower(openErr.Error())
		bodyText := strings.ToLower(string(openErr.Body()))
		if strings.Contains(bodyText, "order_not_found") || strings.Contains(bodyText, "auto_order_not_found") {
			return false
		}
		if strings.Contains(errText, "404") || strings.Contains(bodyText, "apiordernotsupportupdatetouchorder") {
			return true
		}
	}
	return false
}

// protectiveKindLabel 错误信息里的类型名（英文，包内错误沿用英文）
func protectiveKindLabel(kind ProtectiveKind) string {
	switch kind {
	case ProtectiveStopLoss:
		return "stop loss"
	case ProtectiveTakeProfit:
		return "take profit"
	}
	return fmt.Sprintf("protective kind %d", int(kind))
}

// triggerCoversFullPosition reports whether a trigger order closes the entire position
// regardless of contract count (position-level close=true or size=0/amount=0 close-*-position).
// On live Gate APIv4 with X-Gate-Size-Decimal: 1, `close` is write-only (read back as false)
// and full-close position orders return `size: 0, amount: "0"`.
func triggerCoversFullPosition(view TriggerOrderView) bool {
	if view.InitialClose {
		return true
	}
	if view.OrderType == "close-long-position" || view.OrderType == "close-short-position" {
		if view.InitialSize == 0 {
			amtRat, err := parseOptionalRat("trigger order amount", view.InitialAmount)
			if err == nil && amtRat.Sign() == 0 {
				return true
			}
		}
	}
	return false
}

func triggerOrderQuantity(view TriggerOrderView, spec *ContractSpec) (float64, error) {
	if spec == nil {
		return 0, nil
	}
	qtyRat, err := parseOptionalRat("trigger order amount", view.InitialAmount)
	if err != nil {
		return 0, err
	}
	if qtyRat.Sign() == 0 && strings.TrimSpace(view.InitialAmount) == "" {
		qtyRat.SetInt64(view.InitialSize)
	}
	return spec.contractQuantity(new(big.Rat).Abs(qtyRat)), nil
}

func isTriggerOnValidMarketSide(side string, kind ProtectiveKind, triggerPrice, market float64) bool {
	if triggerPrice <= 0 || math.IsNaN(triggerPrice) || math.IsInf(triggerPrice, 0) {
		return false
	}
	if market <= 0 || math.IsNaN(market) || math.IsInf(market, 0) {
		return true
	}
	switch strings.ToUpper(strings.TrimSpace(side)) {
	case "LONG":
		if kind == ProtectiveStopLoss {
			return triggerPrice < market
		}
		if kind == ProtectiveTakeProfit {
			return triggerPrice > market
		}
	case "SHORT":
		if kind == ProtectiveStopLoss {
			return triggerPrice > market
		}
		if kind == ProtectiveTakeProfit {
			return triggerPrice < market
		}
	}
	return false
}

func evaluateEffectiveProtection(views []TriggerOrderView, side string, market, posQty float64, spec *ContractSpec) types.PositionProtection {
	protection := types.PositionProtection{
		PositionQuantity: posQty,
		Issues:           []types.ProtectionIssue{},
	}
	var slDist, tpDist float64
	var slFullClose, tpFullClose bool
	var slWrongSide, tpWrongSide bool
	var slUnreadableQty, tpUnreadableQty bool
	var reasons []string

	for _, view := range views {
		if view.Kind != ProtectiveStopLoss && view.Kind != ProtectiveTakeProfit {
			continue
		}
		if !isTriggerOnValidMarketSide(side, view.Kind, view.TriggerPrice, market) {
			if view.Kind == ProtectiveStopLoss {
				slWrongSide = true
			} else {
				tpWrongSide = true
			}
			continue
		}
		fullClose := triggerCoversFullPosition(view)
		var coveredQty float64
		if !fullClose && posQty > 0 {
			if spec == nil {
				if view.Kind == ProtectiveStopLoss {
					slUnreadableQty = true
				} else {
					tpUnreadableQty = true
				}
				reasons = append(reasons, fmt.Sprintf("unreadable %s trigger order %s quantity: contract spec unavailable", protectiveKindLabel(view.Kind), view.OrderID()))
				continue
			}
			qty, err := triggerOrderQuantity(view, spec)
			if err != nil {
				if view.Kind == ProtectiveStopLoss {
					slUnreadableQty = true
				} else {
					tpUnreadableQty = true
				}
				reasons = append(reasons, fmt.Sprintf("unreadable %s trigger order %s quantity: %v", protectiveKindLabel(view.Kind), view.OrderID(), err))
				continue
			}
			coveredQty = qty
		}
		distance := math.Abs(view.TriggerPrice - market)
		switch view.Kind {
		case ProtectiveStopLoss:
			protection.StopLossOrders++
			if fullClose {
				slFullClose = true
			} else {
				protection.StopLossCoveredQuantity += coveredQty
			}
			if protection.StopLoss == 0 || distance < slDist {
				protection.StopLoss, slDist = view.TriggerPrice, distance
				protection.ObservedStopLossPrice = view.TriggerPrice
				protection.StopLossOrderID = view.OrderID()
				protection.StopLossOrderStatus = view.Status
			}
		case ProtectiveTakeProfit:
			protection.TakeProfitOrders++
			if fullClose {
				tpFullClose = true
			} else {
				protection.TakeProfitCoveredQuantity += coveredQty
			}
			if protection.TakeProfit == 0 || distance < tpDist {
				protection.TakeProfit, tpDist = view.TriggerPrice, distance
				protection.ObservedTakeProfitPrice = view.TriggerPrice
				protection.TakeProfitOrderID = view.OrderID()
				protection.TakeProfitOrderStatus = view.Status
			}
		}
	}

	if slFullClose && posQty > 0 {
		protection.StopLossCoveredQuantity = posQty
	}
	if tpFullClose && posQty > 0 {
		protection.TakeProfitCoveredQuantity = posQty
	}

	const qtyTolerance = types.ProtectionCoverageTolerance
	hasSL := protection.StopLoss > 0
	if hasSL && posQty > 0 && !slFullClose && protection.StopLossCoveredQuantity < posQty*qtyTolerance {
		reasons = append(reasons, fmt.Sprintf("stop-loss quantity coverage %.8g is below position %.8g", protection.StopLossCoveredQuantity, posQty))
		hasSL = false
		protection.StopLoss = 0
		protection.StopLossOrderID = ""
		protection.StopLossOrderStatus = ""
	}
	hasTP := protection.TakeProfit > 0
	if hasTP && posQty > 0 && !tpFullClose && protection.TakeProfitCoveredQuantity < posQty*qtyTolerance {
		reasons = append(reasons, fmt.Sprintf("take-profit quantity coverage %.8g is below position %.8g", protection.TakeProfitCoveredQuantity, posQty))
		hasTP = false
		protection.TakeProfit = 0
		protection.TakeProfitOrderID = ""
		protection.TakeProfitOrderStatus = ""
	}
	protection.ObservedStopLossQuantity = protection.StopLossCoveredQuantity
	protection.ObservedTakeProfitQuantity = protection.TakeProfitCoveredQuantity
	if posQty > 0 {
		for _, sideSpec := range []struct {
			hasFull    bool
			covered    float64
			wrongSide  bool
			unreadable bool
			kindParam  string
		}{
			{hasSL, protection.StopLossCoveredQuantity, slWrongSide, slUnreadableQty, "stop_loss"},
			{hasTP, protection.TakeProfitCoveredQuantity, tpWrongSide, tpUnreadableQty, "take_profit"},
		} {
			if sideSpec.hasFull {
				continue
			}
			code := "missing"
			switch {
			case sideSpec.unreadable:
				code = "unreadable_quantity"
			case sideSpec.covered > 0 && sideSpec.covered < posQty*qtyTolerance:
				code = "coverage_short"
			case sideSpec.wrongSide:
				code = "wrong_side"
			}
			protection.Issues = append(protection.Issues, types.ProtectionIssue{
				Code: code, Params: map[string]string{"kind": sideSpec.kindParam},
			})
		}
	}

	if !hasSL && slWrongSide {
		reasons = append(reasons, "stop-loss trigger price is on the wrong side of market price")
	}
	if !hasTP && tpWrongSide {
		reasons = append(reasons, "take-profit trigger price is on the wrong side of market price")
	}

	unreadableQty := slUnreadableQty || tpUnreadableQty
	if unreadableQty && (!hasSL || !hasTP) {
		protection.Status = types.ProtectionStatusUnreadable
		protection.CoverageValid = false
		protection.Known = false
		protection.Reason = strings.Join(reasons, "; ")
		return protection
	}

	protection.Status = types.EvaluateProtectionStatus(hasSL, hasTP)
	protection.CoverageValid = hasSL && hasTP
	protection.Known = protection.Status == types.ProtectionStatusBothActive

	if len(reasons) == 0 && !protection.Known {
		switch protection.Status {
		case types.ProtectionStatusMissing:
			reasons = append(reasons, "no open stop-loss or take-profit orders for this side")
		case types.ProtectionStatusTPOnly:
			reasons = append(reasons, "no open stop-loss order for this side")
		case types.ProtectionStatusSLOnly:
			reasons = append(reasons, "no open take-profit order for this side")
		}
	} else if !protection.Known {
		switch protection.Status {
		case types.ProtectionStatusTPOnly:
			reasons = append([]string{"no valid stop-loss order for this side"}, reasons...)
		case types.ProtectionStatusSLOnly:
			reasons = append([]string{"no valid take-profit order for this side"}, reasons...)
		case types.ProtectionStatusMissing:
			reasons = append([]string{"no valid stop-loss or take-profit orders for this side"}, reasons...)
		}
	}
	protection.Reason = strings.Join(reasons, "; ")
	return protection
}

// listProtectiveViews 列出该合约上同侧、类型可判定的未触发条件单
func (t *GateTrader) listProtectiveViews(symbol, side string) ([]TriggerOrderView, error) {
	normalized, err := normalizeSide(side)
	if err != nil {
		return nil, err
	}
	symbol = t.convertSymbol(symbol)
	views, err := t.ListTriggerOrders(symbol)
	if err != nil {
		return nil, err
	}
	filtered := make([]TriggerOrderView, 0, len(views))
	for _, view := range views {
		if view.Contract != symbol || !view.KindKnown || view.Side != normalized {
			continue
		}
		filtered = append(filtered, view)
	}
	return filtered, nil
}

func (t *GateTrader) livePositionQtyAndSpec(symbol, normalized string) (float64, *ContractSpec, bool, error) {
	pos, posErr := t.findPosition(symbol, normalized)
	if posErr != nil {
		if errors.Is(posErr, types.ErrPositionNotFound) {
			return 0, nil, false, nil
		}
		return 0, nil, false, posErr
	}
	contractSpec, specErr := t.GetContractSpec(symbol)
	if specErr != nil {
		return 0, nil, true, specErr
	}
	sizeRat, parseErr := parseDecimal("position size", pos.Size)
	if parseErr != nil {
		return 0, nil, true, parseErr
	}
	return contractSpec.contractQuantity(new(big.Rat).Abs(sizeRat)), &contractSpec, true, nil
}

// PositionProtection 读取该持仓当前的有效保护快照：取同侧、触发价方向合法且覆盖持仓数量的条件单，
// 每类距现价最近的一条作为有效触发价。三项独立只读查询并行执行以降低对账与核验延迟；
// 任一读取失败返回错误，由调用方标为 unreadable；不做猜测。
func (t *GateTrader) PositionProtection(symbol, side string) (types.PositionProtection, error) {
	normalized, err := normalizeSide(side)
	if err != nil {
		return types.PositionProtection{}, err
	}
	symbol = t.convertSymbol(symbol)

	var (
		views     []TriggerOrderView
		viewsErr  error
		market    float64
		marketErr error
		posQty    float64
		spec      *ContractSpec
		posErr    error
		wg        sync.WaitGroup
	)
	wg.Add(3)
	go func() {
		defer wg.Done()
		views, viewsErr = t.listProtectiveViews(symbol, normalized)
	}()
	go func() {
		defer wg.Done()
		market, marketErr = t.GetMarketPrice(symbol)
	}()
	go func() {
		defer wg.Done()
		posQty, spec, _, posErr = t.livePositionQtyAndSpec(symbol, normalized)
	}()
	wg.Wait()

	if viewsErr != nil {
		return types.PositionProtection{}, viewsErr
	}
	if marketErr != nil {
		return types.PositionProtection{}, marketErr
	}
	if posErr != nil {
		return types.PositionProtection{}, posErr
	}
	return evaluateEffectiveProtection(views, normalized, market, posQty, spec), nil
}

// gateProtectiveKind 把能力层的保护类型映射到 Gate 条件单类型
func gateProtectiveKind(kind types.ProtectionKind) (ProtectiveKind, error) {
	switch kind {
	case types.ProtectionStopLoss:
		return ProtectiveStopLoss, nil
	case types.ProtectionTakeProfit:
		return ProtectiveTakeProfit, nil
	}
	return 0, fmt.Errorf("invalid protection kind %q", string(kind))
}

// validateKindSide 校验（对齐后的）新触发价位于现价的正确一侧
func validateKindSide(side string, kind types.ProtectionKind, market float64, price *big.Rat) error {
	normalized, err := normalizeSide(side)
	if err != nil {
		return err
	}
	marketValue, err := decimalFromFloat("current price", market)
	if err != nil {
		return err
	}
	if marketValue.Sign() <= 0 {
		return fmt.Errorf("current price must be positive, got %v", market)
	}
	text := price.FloatString(8)
	switch normalized {
	case "LONG":
		if kind == types.ProtectionStopLoss && price.Cmp(marketValue) >= 0 {
			return fmt.Errorf("long stop loss %s must be below current price %v", text, market)
		}
		if kind == types.ProtectionTakeProfit && price.Cmp(marketValue) <= 0 {
			return fmt.Errorf("long take profit %s must be above current price %v", text, market)
		}
	case "SHORT":
		if kind == types.ProtectionStopLoss && price.Cmp(marketValue) <= 0 {
			return fmt.Errorf("short stop loss %s must be above current price %v", text, market)
		}
		if kind == types.ProtectionTakeProfit && price.Cmp(marketValue) >= 0 {
			return fmt.Errorf("short take profit %s must be below current price %v", text, market)
		}
	}
	return nil
}

// lossAtStopOnPosition 价格到止损价时的亏损（USDT），按交易所读数精确计算：
// 数量 = |张数| × quanto_multiplier，亏损 = 数量 × 入场价到止损价的距离。
// 止损在盈利一侧（多单止损高于入场价、空单止损低于入场价）时亏损为 0。
func lossAtStopOnPosition(spec ContractSpec, position gateapi.Position, side string, stop *big.Rat) (*big.Rat, error) {
	size, err := parseDecimal("position size", position.Size)
	if err != nil {
		return nil, err
	}
	size.Abs(size)
	quantity := new(big.Rat).Mul(size, spec.multiplier)
	entry, err := parseDecimal("position entry price", position.EntryPrice)
	if err != nil {
		return nil, err
	}
	if entry.Sign() <= 0 {
		return nil, fmt.Errorf("position entry price must be positive, got %q", position.EntryPrice)
	}
	var distance *big.Rat
	if side == "LONG" {
		if stop.Cmp(entry) >= 0 {
			return new(big.Rat), nil
		}
		distance = new(big.Rat).Sub(entry, stop)
	} else {
		if stop.Cmp(entry) <= 0 {
			return new(big.Rat), nil
		}
		distance = new(big.Rat).Sub(stop, entry)
	}
	return new(big.Rat).Mul(quantity, distance), nil
}

// lossCapTolerance 亏损上限的相对容差，与 kernel 的 1e-12 同口径：
// 决策校验通过的浮点边界不能在执行时被拒（1 + 1e-12 = (1e12+1)/1e12）。
var lossCapTolerance = big.NewRat(1_000_000_000_001, 1_000_000_000_000)

// withinLossCap 报告亏损是否在“上限 × (1 + 1e-12)”以内（等于允许）
func withinLossCap(loss, limit *big.Rat) bool {
	if limit.Sign() <= 0 {
		return false
	}
	return loss.Cmp(new(big.Rat).Mul(limit, lossCapTolerance)) <= 0
}

// protectiveKindViews 筛选指定类型的同侧条件单
func protectiveKindViews(views []TriggerOrderView, kind ProtectiveKind) []TriggerOrderView {
	matched := make([]TriggerOrderView, 0, len(views))
	for _, view := range views {
		if view.Kind == kind {
			matched = append(matched, view)
		}
	}
	return matched
}

// closestKindPrice 返回同类条件单中距现价最近（最先触发）的触发价；没有时返回 0
func closestKindPrice(views []TriggerOrderView, kind ProtectiveKind, market float64) float64 {
	best := 0.0
	bestDistance := 0.0
	for _, view := range views {
		if view.Kind != kind {
			continue
		}
		distance := math.Abs(view.TriggerPrice - market)
		if best == 0 || distance < bestDistance {
			best, bestDistance = view.TriggerPrice, distance
		}
	}
	return best
}

// samePrice 比较两个触发价（同源十进制转 float），容差只吸收浮点噪声
func samePrice(a, b float64) bool {
	return math.Abs(a-b) <= 1e-9*math.Max(1, math.Abs(b))
}

// verifyEffectiveProtection 重算同侧有效保护，确认目标价确实成为该类型的最优（最先触发）保护。
// 同侧可能残留多张同类条件单：只核对被改的 ID/价格不够——另一张更近的单仍是有效保护时，
// 不能把动作记为 applied（Item #31 / A4，H8）。最多核对 3 次（列表有延迟）。
func (t *GateTrader) verifyEffectiveProtection(symbol, side string, kind ProtectiveKind, market, wantPrice float64) error {
	posQty, spec, _, err := t.livePositionQtyAndSpec(symbol, side)
	if err != nil {
		return err
	}
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		views, err := t.listProtectiveViews(symbol, side)
		if err != nil {
			lastErr = err
		} else {
			current := evaluateEffectiveProtection(views, side, market, posQty, spec)
			effective := current.StopLoss
			if kind == ProtectiveTakeProfit {
				effective = current.TakeProfit
			}
			if effective > 0 && samePrice(effective, wantPrice) {
				return nil
			}
			lastErr = fmt.Errorf(
				"effective %s price is %v after the update, not the requested %v; another same-side %s order remains closer to the market",
				protectiveKindLabel(kind), effective, wantPrice, protectiveKindLabel(kind))
		}
		if attempt < 3 {
			time.Sleep(200 * time.Millisecond)
		}
	}
	return lastErr
}

// isProtectiveOrderGone 识别“订单已不存在”类响应（V9：205 / AUTO_ORDER_NOT_FOUND）。
// 已触发或被交易所自动撤掉的条件单再撤销会返回该错误；此时应视为旧保护已消失并继续
// 受控重建，而不是失败恢复。
func isProtectiveOrderGone(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "order_not_found") ||
		strings.Contains(text, "auto_order_not_found") ||
		strings.Contains(text, "order not found")
}

// verifyProtectiveOrder 核对新保护单出现在未触发列表中且触发价正确。
// 交易所创建条件单后列表可能略有延迟，最多核对 3 次（间隔 200ms）。
func (t *GateTrader) verifyProtectiveOrder(symbol, side string, kind ProtectiveKind, orderID string, price float64) error {
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		views, err := t.listProtectiveViews(symbol, side)
		if err != nil {
			lastErr = err
		} else {
			for _, view := range views {
				if view.OrderID() == orderID && view.Kind == kind && math.Abs(view.TriggerPrice-price) <= 1e-9*math.Max(1, math.Abs(price)) {
					return nil
				}
			}
			lastErr = fmt.Errorf(
				"new %s order %s at %v is not visible in the open trigger order list", protectiveKindLabel(kind), orderID, price)
		}
		if attempt < 3 {
			time.Sleep(200 * time.Millisecond)
		}
	}
	return lastErr
}

// restoreReplacement 撤销新单并确认仓位仍有同类保护；没有时尝试按原价重建（带有限重试与幂等回读，
// 避免瞬时网络抖动导致健康持仓被误判无保护而紧急平仓）。
// 原有效价不再生效（多条旧单只剩另一价）时如实报错但不判为无保护；完全无法确认保护时
// 返回包装了 types.ErrPositionUnprotected 的错误（调用方必须立即平仓）。
func (t *GateTrader) restoreReplacement(symbol, side string, kind ProtectiveKind, newOrderID string, oldPrice, market float64) error {
	if newOrderID != "" {
		if err := t.CancelProtectiveOrder(newOrderID); err != nil {
			logger.Warnf("  [Gate] Failed to cancel replacement %s order %s: %v", protectiveKindLabel(kind), newOrderID, err)
		}
	}
	var (
		views []TriggerOrderView
		err   error
	)
	for attempt := 1; attempt <= 2; attempt++ {
		views, err = t.listProtectiveViews(symbol, side)
		if err == nil {
			break
		}
		if attempt < 2 {
			time.Sleep(150 * time.Millisecond)
		}
	}
	if err != nil {
		return fmt.Errorf("cannot confirm %s protection after failed replacement: %w (%w)",
			protectiveKindLabel(kind), err, types.ErrPositionUnprotected)
	}
	sameKind := protectiveKindViews(views, kind)
	if len(sameKind) > 0 {
		// 保护仍在：但有效价必须还是原有效价，否则移动后的止损止盈并未按预期生效
		effective := closestKindPrice(sameKind, kind, market)
		if oldPrice <= 0 || samePrice(effective, oldPrice) {
			return nil
		}
		return fmt.Errorf(
			"%s protection remains but the effective price is %v (expected %v); verify manually",
			protectiveKindLabel(kind), effective, oldPrice)
	}
	if oldPrice <= 0 {
		return fmt.Errorf("no %s protection remains on %s after failed replacement (%w)",
			protectiveKindLabel(kind), symbol, types.ErrPositionUnprotected)
	}
	order, err := BuildPositionProtectiveOrder(symbol, side, kind, oldPrice)
	if err != nil {
		return fmt.Errorf("restore %s protection at %v failed: %w (%w)", protectiveKindLabel(kind), oldPrice, err, types.ErrPositionUnprotected)
	}

	retryBackoffs := []time.Duration{200 * time.Millisecond, 400 * time.Millisecond}
	var lastRestoreErr error
	for attempt := 0; attempt <= len(retryBackoffs); attempt++ {
		if attempt > 0 {
			// 先等待退避窗再幂等回读列表，让上一轮可能刚落单的条件单有时间进入列表，避免重复挂单。
			time.Sleep(retryBackoffs[attempt-1])
			if checkViews, checkErr := t.listProtectiveViews(symbol, side); checkErr == nil {
				if existing := protectiveKindViews(checkViews, kind); len(existing) > 0 {
					effective := closestKindPrice(existing, kind, market)
					if samePrice(effective, oldPrice) {
						logger.Infof("  [Gate] Confirmed %s protection already restored at %v on retry check", protectiveKindLabel(kind), oldPrice)
						return nil
					}
				}
			}
		}
		restoredID, placeErr := t.PlaceProtectiveOrder(order)
		if placeErr != nil {
			lastRestoreErr = fmt.Errorf("restore %s protection at %v failed: %w", protectiveKindLabel(kind), oldPrice, placeErr)
			continue
		}
		if verifyErr := t.verifyProtectiveOrder(symbol, side, kind, restoredID, oldPrice); verifyErr != nil {
			lastRestoreErr = fmt.Errorf("restored %s order %s not verified: %w", protectiveKindLabel(kind), restoredID, verifyErr)
			continue
		}
		logger.Infof("  [Gate] Restored %s protection at %v (id=%s) after failed replacement", protectiveKindLabel(kind), oldPrice, restoredID)
		return nil
	}
	return fmt.Errorf("%w (%w)", lastRestoreErr, types.ErrPositionUnprotected)
}

// validateMonotonicProtection 校验更新后的价格不放大风险（Item #31 / A4）：
//   - 止损：多仓只向上、空仓只向下（相同允许，视为无需修改）；
//   - 止盈：多仓保持或向上、空仓保持或向下（不会更近）。
func validateMonotonicProtection(side string, kind types.ProtectionKind, oldPrice, newPrice float64) error {
	if oldPrice <= 0 {
		return nil
	}
	normalized, err := normalizeSide(side)
	if err != nil {
		return err
	}
	tolerance := 1e-9 * math.Max(1, math.Abs(oldPrice))
	switch kind {
	case types.ProtectionStopLoss:
		if normalized == "LONG" && newPrice < oldPrice-tolerance {
			return fmt.Errorf("stop loss %v would loosen the effective stop %v (a long stop may only move up)", newPrice, oldPrice)
		}
		if normalized == "SHORT" && newPrice > oldPrice+tolerance {
			return fmt.Errorf("stop loss %v would loosen the effective stop %v (a short stop may only move down)", newPrice, oldPrice)
		}
	case types.ProtectionTakeProfit:
		if normalized == "LONG" && newPrice < oldPrice-tolerance {
			return fmt.Errorf("take profit %v would move closer than the effective take profit %v (a long take profit may only stay or move up)", newPrice, oldPrice)
		}
		if normalized == "SHORT" && newPrice > oldPrice+tolerance {
			return fmt.Errorf("take profit %v would move closer than the effective take profit %v (a short take profit may only stay or move down)", newPrice, oldPrice)
		}
	}
	return nil
}

// UpdateProtection 把止损或止盈改到新价格。顺序（Item #31 / A4）：
//  1. 读当前有效保护与仓位；目标与已确认有效价相同 -> unchanged（不改单、不撤单）；
//  2. 先尝试 amend 同一保护单（同 ID 恢复不得撤掉实际有效单）；
//  3. amend 不可用/失败时，按受控顺序「撤旧并确认 -> 建新 -> 回读确认生效」；
//     任一步失败都恢复旧价保护，不留下无保护持仓；
//  4. 成功必须经条件单列表 + 仓位回读确认实际生效后记录。
//
// 失败时返回结构化结果（请求/网关/生效 ID、原因），由调用方原样保存并进入下一轮。
func (t *GateTrader) UpdateProtection(req types.ProtectionUpdateRequest) (types.ProtectionUpdateResult, error) {
	normalized, err := normalizeSide(req.Side)
	if err != nil {
		return types.ProtectionUpdateResult{}, err
	}
	gateKind, err := gateProtectiveKind(req.Kind)
	if err != nil {
		return types.ProtectionUpdateResult{}, err
	}
	if math.IsNaN(req.Price) || math.IsInf(req.Price, 0) || req.Price <= 0 {
		return types.ProtectionUpdateResult{}, fmt.Errorf("new trigger price must be a positive number, got %v", req.Price)
	}
	symbol := t.convertSymbol(req.Symbol)

	spec, err := t.GetContractSpec(symbol)
	if err != nil {
		return types.ProtectionUpdateResult{}, err
	}
	// 持仓必须先读取：不存在时任何请求都不发
	position, err := t.findPosition(symbol, normalized)
	if err != nil {
		return types.ProtectionUpdateResult{}, err
	}
	market, err := t.GetMarketPrice(symbol)
	if err != nil {
		return types.ProtectionUpdateResult{}, err
	}

	// 对齐方向与开仓一致：多单向上、空单向下——止损只会更紧（不放大亏损），止盈不会更近
	align := PriceAlignUp
	if normalized == "SHORT" {
		align = PriceAlignDown
	}
	alignedText, alignedValue, err := spec.AlignTriggerPrice(req.Price, align)
	if err != nil {
		return types.ProtectionUpdateResult{}, err
	}
	if err := validateKindSide(normalized, req.Kind, market, alignedValue); err != nil {
		return types.ProtectionUpdateResult{}, err
	}
	newPrice := ratFloat(alignedValue)

	posSizeRat, parseErr := parseDecimal("position size", position.Size)
	if parseErr != nil {
		return types.ProtectionUpdateResult{}, parseErr
	}
	posQty := spec.contractQuantity(new(big.Rat).Abs(posSizeRat))
	views, err := t.listProtectiveViews(symbol, normalized)
	if err != nil {
		return types.ProtectionUpdateResult{}, err
	}
	current := evaluateEffectiveProtection(views, normalized, market, posQty, &spec)
	if current.Status == types.ProtectionStatusUnreadable || current.Status == types.ProtectionStatusNotCaptured {
		return types.ProtectionUpdateResult{}, fmt.Errorf(
			"current protection for %s %s is not readable (%s); refusing to modify", normalized, symbol, current.Reason)
	}
	oldOrders := protectiveKindViews(views, gateKind)
	if len(oldOrders) == 0 {
		// Recovery paths: create the first stop on a position that has none
		// (a first external no-stop handover), or restore a missing take-profit
		// on an sl_only position. Both are known states with no order to replace.
		if current.Status == types.ProtectionStatusMissing ||
			(gateKind == ProtectiveTakeProfit && current.Status == types.ProtectionStatusSLOnly && current.StopLoss > 0) {
			order, buildErr := BuildPositionProtectiveOrder(symbol, normalized, gateKind, newPrice)
			if buildErr != nil {
				return types.ProtectionUpdateResult{}, buildErr
			}
			newOrderID, placeErr := t.PlaceProtectiveOrder(order)
			if placeErr != nil {
				return types.ProtectionUpdateResult{}, placeErr
			}
			if verifyErr := t.verifyProtectiveOrder(symbol, normalized, gateKind, newOrderID, newPrice); verifyErr != nil {
				_ = t.CancelProtectiveOrder(newOrderID)
				return types.ProtectionUpdateResult{}, fmt.Errorf("restored %s order %s did not appear in trigger order list: %w",
					protectiveKindLabel(gateKind), newOrderID, verifyErr)
			}
			if effErr := t.verifyEffectiveProtection(symbol, normalized, gateKind, market, newPrice); effErr != nil {
				return types.ProtectionUpdateResult{}, effErr
			}
			if _, posCheckErr := t.findPosition(symbol, normalized); posCheckErr != nil {
				return types.ProtectionUpdateResult{}, fmt.Errorf("cannot confirm position after restoring %s %s: %w",
					protectiveKindLabel(gateKind), newOrderID, posCheckErr)
			}
			logger.Infof("  [Gate] Restored missing %s on %s position: %s %s price=%s (id=%s)",
				protectiveKindLabel(gateKind), current.Status, normalized, symbol, alignedText, newOrderID)
			return types.ProtectionUpdateResult{
				GatewayOrderID:   newOrderID,
				EffectiveOrderID: newOrderID,
				OrderID:          newOrderID,
				Kind:             req.Kind,
				OldPrice:         0,
				NewPrice:         newPrice,
				ConfirmSource:    "trigger_list+position",
				Status:           "applied",
			}, nil
		}
		return types.ProtectionUpdateResult{}, fmt.Errorf(
			"no open %s orders for %s %s; refusing to modify", protectiveKindLabel(gateKind), normalized, symbol)
	}
	effectiveOldPrice := current.StopLoss
	reportOldPrice := effectiveOldPrice
	observedOldPrice := current.ObservedStopLossPrice
	oldID := current.StopLossOrderID
	if gateKind == ProtectiveTakeProfit {
		effectiveOldPrice = current.TakeProfit
		reportOldPrice = effectiveOldPrice
		observedOldPrice = current.ObservedTakeProfitPrice
		oldID = current.TakeProfitOrderID
	}
	if oldID == "" {
		oldID = oldOrders[0].OrderID()
	}
	if reportOldPrice <= 0 {
		reportOldPrice = observedOldPrice
	}
	targetFull := current.KindCoversFullPosition(req.Kind)

	// 风险单调约束：止损只收紧、止盈不变近（Item #31 / A4）
	if err := validateMonotonicProtection(normalized, req.Kind, effectiveOldPrice, newPrice); err != nil {
		return types.ProtectionUpdateResult{
			RequestedOrderID: oldID, OldPrice: reportOldPrice, NewPrice: newPrice, Kind: req.Kind,
		}, err
	}

	base := types.ProtectionUpdateResult{
		RequestedOrderID: oldID,
		Kind:             req.Kind,
		OldPrice:         reportOldPrice,
		NewPrice:         newPrice,
	}

	// 相同目标价且已确认有效：不改单（避免无谓地撤掉有效保护）
	if targetFull && samePrice(effectiveOldPrice, newPrice) {
		if _, err := t.findPosition(symbol, normalized); err != nil {
			return base, fmt.Errorf("cannot confirm the position after unchanged %s: %w", protectiveKindLabel(gateKind), err)
		}
		base.EffectiveOrderID = oldID
		base.OrderID = oldID
		base.Status = "unchanged"
		base.NoChange = true
		base.ConfirmSource = "trigger_list+position"
		logger.Infof("  [Gate] Protection unchanged: %s %s %v %v (id=%s)", normalized, symbol, gateKind, newPrice, oldID)
		return base, nil
	}

	// 执行时按最新持仓复核亏损上限（D34、F17）：不依赖决策解析时的旧快照
	if req.Kind == types.ProtectionStopLoss {
		if req.Principal <= 0 || math.IsNaN(req.Principal) || math.IsInf(req.Principal, 0) {
			return types.ProtectionUpdateResult{}, fmt.Errorf("principal must be positive to validate the stop loss, got %v", req.Principal)
		}
		if req.MaxLossPercent <= 0 || math.IsNaN(req.MaxLossPercent) || math.IsInf(req.MaxLossPercent, 0) {
			return types.ProtectionUpdateResult{}, fmt.Errorf("max loss percent must be positive, got %v", req.MaxLossPercent)
		}
		loss, err := lossAtStopOnPosition(spec, position, normalized, alignedValue)
		if err != nil {
			return types.ProtectionUpdateResult{}, err
		}
		principalValue, err := decimalFromFloat("principal", req.Principal)
		if err != nil {
			return types.ProtectionUpdateResult{}, err
		}
		percentValue, err := decimalFromFloat("max loss percent", req.MaxLossPercent)
		if err != nil {
			return types.ProtectionUpdateResult{}, err
		}
		limit := new(big.Rat).Mul(principalValue, percentValue)
		limit.Quo(limit, big.NewRat(100, 1))
		if !withinLossCap(loss, limit) {
			return types.ProtectionUpdateResult{}, fmt.Errorf(
				"loss at stop %s USDT exceeds %v%% of principal (%s USDT): refusing to move the stop loss",
				loss.FloatString(4), req.MaxLossPercent, limit.FloatString(4))
		}
	}

	// 1) 优先 amend 同一保护单：同 ID 恢复不得撤掉实际有效单。
	// 若本实例在 TTL 内已观察到交易所不支持 amend（404 / 1077），直接走受控撤旧建新。
	if targetFull && !t.isAmendUnsupported() {
		amendResult, amendErr := t.amendProtection(symbol, normalized, gateKind, oldID, effectiveOldPrice, newPrice, market)
		if amendErr == nil {
			amendResult.RequestedOrderID = oldID
			amendResult.Kind = req.Kind
			amendResult.OldPrice = reportOldPrice
			amendResult.NewPrice = newPrice
			logger.Infof("  [Gate] Protection amended in place: %s %s %v %v -> %v (id=%s)",
				normalized, symbol, gateKind, effectiveOldPrice, alignedText, amendResult.EffectiveOrderID)
			return amendResult, nil
		}
		if isAmendRouteUnsupported(amendErr) {
			t.markAmendUnsupported()
		}
		logger.Infof("  [Gate] Amend unavailable for %s %s (%v); using controlled cancel-then-create", normalized, symbol, amendErr)
	} else {
		if !targetFull {
			coveredQty := current.StopLossCoveredQuantity
			if gateKind == ProtectiveTakeProfit {
				coveredQty = current.TakeProfitCoveredQuantity
			}
			logger.Infof("  [Gate] Skipping amend for %s %s %s: coverage %.8g / position %.8g not full; running cancel_all_partial_and_replace_full",
				normalized, symbol, protectiveKindLabel(gateKind), coveredQty, posQty)
		} else {
			logger.Debugf("  [Gate] Skipping amend for %s %s (cached unsupported); using controlled cancel-then-create", normalized, symbol)
		}
	}

	// 2) 受控撤旧建新：撤旧确认 -> 建新 -> 回读确认。
	result, ok, err := t.replaceProtectionCancelFirst(req, symbol, normalized, gateKind, oldOrders, reportOldPrice, newPrice)
	base.ReplacedOrderIDs = result.ReplacedOrderIDs
	base.GatewayOrderID = result.GatewayOrderID
	base.EffectiveOrderID = result.EffectiveOrderID
	base.OrderID = result.EffectiveOrderID
	base.Status = result.Status
	base.ConfirmSource = result.ConfirmSource
	if ok {
		if !targetFull {
			base.ProtectionImpact = "cancel_all_partial_and_replace_full"
		}
		logger.Infof("  [Gate] Protection updated: %s %s %v %v -> %s (new id=%s, replaced=%v)",
			normalized, symbol, gateKind, reportOldPrice, alignedText, result.EffectiveOrderID, result.ReplacedOrderIDs)
		return base, nil
	}
	if err == nil {
		err = fmt.Errorf("failed to replace %s order %s at %v", protectiveKindLabel(gateKind), oldID, newPrice)
	}
	return base, err
}

// amendProtection 在同一保护单上改触发价，并回读确认订单 ID、价格与仓位仍然有效。
// 交易所返回空 ID（或同 ID）时沿用原 ID；回读确认价格已生效且重算后的有效保护就是目标价，
// 才认为 amend 成功——同侧多张同类单时，被改的单可能不是最先触发的那张（H8）。
func (t *GateTrader) amendProtection(symbol, side string, kind ProtectiveKind, oldID string, oldPrice, newPrice, market float64) (types.ProtectionUpdateResult, error) {
	returnedID, err := t.AmendProtectiveOrderTrigger(oldID, newPrice)
	if err != nil {
		return types.ProtectionUpdateResult{}, err
	}
	effectiveID := oldID
	if strings.TrimSpace(returnedID) != "" {
		effectiveID = strings.TrimSpace(returnedID)
	}
	if err := t.verifyProtectiveOrder(symbol, side, kind, effectiveID, newPrice); err != nil {
		// 返回了不同 ID 而新 ID 不可见时，再按原 ID 核对一次（同 ID 恢复/空 ID 返回的常见形态）。
		if effectiveID != oldID {
			if retryErr := t.verifyProtectiveOrder(symbol, side, kind, oldID, newPrice); retryErr == nil {
				effectiveID = oldID
			} else {
				return types.ProtectionUpdateResult{}, errors.Join(err, retryErr)
			}
		} else {
			return types.ProtectionUpdateResult{}, err
		}
	}
	if err := t.verifyEffectiveProtection(symbol, side, kind, market, newPrice); err != nil {
		return types.ProtectionUpdateResult{}, err
	}
	if _, err := t.findPosition(symbol, side); err != nil {
		return types.ProtectionUpdateResult{}, fmt.Errorf("cannot confirm the position after amend: %w", err)
	}
	return types.ProtectionUpdateResult{
		GatewayOrderID:   returnedID,
		EffectiveOrderID: effectiveID,
		OrderID:          effectiveID,
		Status:           "applied",
		ConfirmSource:    "order_detail+trigger_list+position",
	}, nil
}

// ProtectionStageRecorder persists the cancel-old -> place-new stages. The
// concrete *store.ProtectionReplacementStore satisfies it; a nil recorder
// disables persistence.
type ProtectionStageRecorder interface {
	CreateOrGetProtectionReplacement(*store.ProtectionReplacement) (*store.ProtectionReplacement, error)
	UpdateProtectionReplacementStage(id, stage string, upd store.ProtectionReplacementUpdate) error
}

// SetProtectionStageRecorder arms the adapter with the durable stage store.
// It is set once at construction, before any protection update runs.
func (t *GateTrader) SetProtectionStageRecorder(rec ProtectionStageRecorder) {
	t.protectionStages = rec
}

func protectionOrderIDsJSON(orders []TriggerOrderView) string {
	ids := make([]string, 0, len(orders))
	for _, order := range orders {
		ids = append(ids, order.OrderID())
	}
	payload, err := json.Marshal(ids)
	if err != nil {
		return "[]"
	}
	return string(payload)
}

func (t *GateTrader) recordProtectionStage(req types.ProtectionUpdateRequest, stage string, upd store.ProtectionReplacementUpdate) {
	if t.protectionStages == nil || req.ReplacementID == "" {
		return
	}
	if err := t.protectionStages.UpdateProtectionReplacementStage(req.ReplacementID, stage, upd); err != nil {
		logger.Warnf("  [Gate] Could not persist protection replacement stage %s: %v", stage, err)
	}
}

func (t *GateTrader) createProtectionReplacementRecord(req types.ProtectionUpdateRequest, symbol, side string, oldOrders []TriggerOrderView, oldPrice, newPrice float64) bool {
	if t.protectionStages == nil || req.ReplacementID == "" {
		return false
	}
	oldIDs := protectionOrderIDsJSON(oldOrders)
	if _, err := t.protectionStages.CreateOrGetProtectionReplacement(&store.ProtectionReplacement{
		ID: req.ReplacementID, IntentID: req.IntentID, AccountKey: req.AccountKey, TraderID: req.TraderID,
		LifecycleID: req.LifecycleID, LifecycleRevision: req.LifecycleRevision,
		Symbol: symbol, Side: side, Kind: string(req.Kind), Stage: store.ProtectionStagePlanned,
		OldOrderIDsJSON: oldIDs, OldPrice: oldPrice, TargetPrice: newPrice,
	}); err != nil {
		logger.Warnf("  [Gate] Could not persist protection replacement plan: %v", err)
		return false
	}
	t.recordProtectionStage(req, store.ProtectionStagePlanned, store.ProtectionReplacementUpdate{OldOrderIDsJSON: oldIDs})
	return true
}

// replaceProtectionCancelFirst 受控撤旧建新：撤掉同类全部旧单并回读确认 -> 建新 -> 回读确认生效。
// 任一失败都尝试按原价恢复保护；保护已无法确认时返回包装 ErrPositionUnprotected 的错误。
func (t *GateTrader) replaceProtectionCancelFirst(req types.ProtectionUpdateRequest, symbol, side string, kind ProtectiveKind, oldOrders []TriggerOrderView, oldPrice, newPrice float64) (result types.ProtectionUpdateResult, ok bool, err error) {
	result = types.ProtectionUpdateResult{}
	ok = false
	recordCreated := false
	defer func() {
		if !ok && recordCreated {
			reason := "replacement did not complete"
			if err != nil {
				reason = err.Error()
			}
			t.recordProtectionStage(req, store.ProtectionStageFailed, store.ProtectionReplacementUpdate{FailureReason: reason})
		}
	}()
	market, err := t.GetMarketPrice(symbol)
	if err != nil {
		return result, false, err
	}

	// 撤旧之前重新确认它们仍可见且仍是旧价（amend 失败可能已经改变了其中一个）
	views, err := t.listProtectiveViews(symbol, side)
	if err != nil {
		return result, false, fmt.Errorf("cannot re-read protection before cancelling old %s: %w", protectiveKindLabel(kind), err)
	}
	oldOrders = protectiveKindViews(views, kind)
	if len(oldOrders) == 0 {
		return result, false, fmt.Errorf("old %s order disappeared before replacement", protectiveKindLabel(kind))
	}
	recordCreated = t.createProtectionReplacementRecord(req, symbol, side, oldOrders, oldPrice, newPrice)
	faultinject.BeforeCancelOld()

	replaced := make([]string, 0, len(oldOrders))
	goneReported := make(map[string]error)
	for _, old := range oldOrders {
		if err := t.CancelProtectiveOrder(old.OrderID()); err != nil {
			if isProtectiveOrderGone(err) {
				// 旧单报告已不存在（V9：205 / AUTO_ORDER_NOT_FOUND）：是否真的消失由
				// 随后的列表回读决定；列表仍是事实来源，不能只凭错误标签建新单。
				logger.Infof("  [Gate] Old %s order %s reported gone: %v", protectiveKindLabel(kind), old.OrderID(), err)
				goneReported[old.OrderID()] = err
				replaced = append(replaced, old.OrderID())
				continue
			}
			restoreErr := t.restoreReplacement(symbol, side, kind, "", oldPrice, market)
			return result, false, errors.Join(
				fmt.Errorf("failed to cancel old %s order %s: %w", protectiveKindLabel(kind), old.OrderID(), err),
				restoreErr)
		}
		replaced = append(replaced, old.OrderID())
	}
	result.ReplacedOrderIDs = replaced

	// 确认旧单已不存在：否则不能继续建新（可能重复创建被拒）。
	// 最多核对 3 次（间隔 150ms）吸收 Gate 撤单事件到列表的短暂传播延迟。
	var remaining []TriggerOrderView
	for attempt := 1; attempt <= 3; attempt++ {
		after, listErr := t.listProtectiveViews(symbol, side)
		if listErr != nil {
			if attempt < 3 {
				time.Sleep(150 * time.Millisecond)
				continue
			}
			return result, false, errors.Join(fmt.Errorf("cannot verify old %s cancellation: %w", protectiveKindLabel(kind), listErr),
				t.restoreReplacement(symbol, side, kind, "", oldPrice, market))
		}
		remaining = protectiveKindViews(after, kind)
		if len(remaining) == 0 {
			break
		}
		if attempt < 3 {
			time.Sleep(150 * time.Millisecond)
		}
	}
	if len(remaining) > 0 {
		if cancelErr, reportedGone := goneReported[remaining[0].OrderID()]; reportedGone {
			return result, false, errors.Join(
				fmt.Errorf("failed to cancel old %s order %s: %w", protectiveKindLabel(kind), remaining[0].OrderID(), cancelErr),
				fmt.Errorf("old %s order %s still visible after cancellation despite an order-not-found response: protection state is ambiguous",
					protectiveKindLabel(kind), remaining[0].OrderID()),
				t.restoreReplacement(symbol, side, kind, "", oldPrice, market))
		}
		return result, false, errors.Join(
			fmt.Errorf("old %s order %s still visible after cancellation", protectiveKindLabel(kind), remaining[0].OrderID()),
			t.restoreReplacement(symbol, side, kind, "", oldPrice, market))
	}
	t.recordProtectionStage(req, store.ProtectionStageOldCancelled, store.ProtectionReplacementUpdate{
		CancelledOrderIDsJSON: protectionOrderIDsJSON(oldOrders),
	})
	faultinject.AfterCancelOldBeforeNew()

	order, err := BuildPositionProtectiveOrder(symbol, side, kind, newPrice)
	if err != nil {
		return result, false, errors.Join(err, t.restoreReplacement(symbol, side, kind, "", oldPrice, market))
	}
	newOrderID, err := t.PlaceProtectiveOrder(order)
	if err != nil {
		return result, false, errors.Join(err, t.restoreReplacement(symbol, side, kind, "", oldPrice, market))
	}
	result.GatewayOrderID = newOrderID
	if err := t.verifyProtectiveOrder(symbol, side, kind, newOrderID, newPrice); err != nil {
		return result, false, errors.Join(
			fmt.Errorf("new %s order %s did not appear in the trigger order list: %w", protectiveKindLabel(kind), newOrderID, err),
			t.restoreReplacement(symbol, side, kind, newOrderID, oldPrice, market))
	}
	t.recordProtectionStage(req, store.ProtectionStageNewPlaced, store.ProtectionReplacementUpdate{NewOrderID: newOrderID})
	if err := t.verifyEffectiveProtection(symbol, side, kind, market, newPrice); err != nil {
		return result, false, errors.Join(err, t.restoreReplacement(symbol, side, kind, newOrderID, oldPrice, market))
	}
	// 回读仓位：确认方向与数量仍在，新保护作用于真实仓位
	if _, err := t.findPosition(symbol, side); err != nil {
		return result, false, errors.Join(
			fmt.Errorf("cannot confirm the position after creating %s order %s: %w", protectiveKindLabel(kind), newOrderID, err),
			t.restoreReplacement(symbol, side, kind, newOrderID, oldPrice, market))
	}
	result.EffectiveOrderID = newOrderID
	result.OrderID = newOrderID
	result.Status = "applied"
	result.ConfirmSource = "trigger_list+position"
	t.recordProtectionStage(req, store.ProtectionStageConfirmed, store.ProtectionReplacementUpdate{
		NewOrderID: newOrderID, EffectiveOrderID: newOrderID, ConfirmSource: result.ConfirmSource,
	})
	ok = true
	faultinject.AfterNewActive()
	return result, true, nil
}

// 能力漂移必须在编译期暴露，不能静默退化为“不能修改保护”
var _ types.ProtectiveOrderManager = (*GateTrader)(nil)
