package gate

// 开平仓原语与条件单撤销。AI 自动交易的开仓不经过本文件的 OpenLong/OpenShort
// （它们是助手手动交易与网格使用的普通市价原语，不带保护）；
// 随单保护开仓见 protected_open.go，保护单构造与撤销见 protective_orders.go，
// 保证金模式与杠杆的生效与读回见 margin_settings.go。
// 数量换算统一走 GetContractSpec 的精确十进制（禁止浮点截断与强制 1 张），
// 旧的 getContract 与按浮点读取 quanto_multiplier 已删除（计划文档 F34）。

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"nofx/logger"
	"nofx/trader/types"
	"strconv"
	"strings"
	"time"

	"github.com/antihax/optional"
	"github.com/gate/gateapi-go/v7"
)

// orderFilled IOC 市价单是否一次成交完。finish_as 为 filled 才算全部成交；finish_as 缺失时
// 退回看 left（未成交张数）是否为 0。部分成交或零成交都返回 false。
func orderFilled(order gateapi.FuturesOrder) bool {
	if order.FinishAs != "" {
		return order.FinishAs == "filled"
	}
	return order.Left == "" || order.Left == "0"
}

// openMarket 多空共用的普通市价开仓原语：币数量按最小步长向下取整换算张数，
// 不足一个最小步长时报错（删除旧的浮点截断与强制 1 张，计划文档 F3/F23）。
func (t *GateTrader) openMarket(symbol string, quantity float64, leverage int, side string) (map[string]interface{}, error) {
	symbol = t.convertSymbol(symbol)

	spec, err := t.GetContractSpec(symbol)
	if err != nil {
		return nil, err
	}
	if err := spec.ValidateTradableForOpen(); err != nil {
		return nil, fmt.Errorf("refusing to open %s %s: %w", side, symbol, err)
	}
	contracts, err := spec.ContractsFromQuantityFloor(quantity)
	if err != nil {
		return nil, fmt.Errorf("open %s %s skipped: %w", side, symbol, err)
	}

	size := contracts
	if side == "SHORT" {
		size, err = negateDecimal(contracts)
		if err != nil {
			return nil, err
		}
	}

	// 调用方给了杠杆就必须生效：设置失败不开仓。leverage=0 表示不设置，沿用该合约在交易所的现有设置
	if leverage > 0 {
		if err := t.SetLeverage(symbol, leverage); err != nil {
			return nil, fmt.Errorf("refusing to open %s %s: %w", side, symbol, err)
		}
	}

	order := gateapi.FuturesOrder{
		Contract: symbol,
		Size:     size,
		Price:    "0", // 市价单
		Tif:      "ioc",
		Text:     assistantOpenText,
	}

	logger.Infof("  [Gate] Open%s: symbol=%s, size=%s, leverage=%d", side, symbol, size, leverage)

	result, _, err := t.client.FuturesApi.CreateFuturesOrder(t.ctx, "usdt", order, orderExpTimeOpts(30*time.Second))
	if err != nil {
		return nil, fmt.Errorf("failed to open %s position: %w", side, err)
	}
	t.clearCache()

	fillPrice, _ := strconv.ParseFloat(result.FillPrice, 64)
	// 成交确认：IOC 可能零成交或部分成交，不能无条件报 FILLED
	if !orderFilled(result) || fillPrice <= 0 {
		return nil, fmt.Errorf("open %s %s order %d was not fully filled (finish_as=%q, left=%s, fillPrice=%q); check the position on the exchange",
			side, symbol, result.Id, result.FinishAs, result.Left, result.FillPrice)
	}

	logger.Infof("  [Gate] Opened %s position: orderId=%d, fillPrice=%.4f", side, result.Id, fillPrice)

	return map[string]interface{}{
		"orderId":   strconv.FormatInt(result.Id, 10),
		"symbol":    t.revertSymbol(symbol),
		"status":    "FILLED",
		"fillPrice": fillPrice,
		"avgPrice":  fillPrice,
	}, nil
}

// OpenLong opens a long position
func (t *GateTrader) OpenLong(symbol string, quantity float64, leverage int) (map[string]interface{}, error) {
	return t.openMarket(symbol, quantity, leverage, "LONG")
}

// OpenShort opens a short position
func (t *GateTrader) OpenShort(symbol string, quantity float64, leverage int) (map[string]interface{}, error) {
	return t.openMarket(symbol, quantity, leverage, "SHORT")
}

// CheckOrderSize 币数量不足合约的一个最小步长时返回错误（types.OrderSizeChecker）。
// 合约信息读不到时不下结论：下单时 openMarket 仍会按最小步长换算并拒绝
func (t *GateTrader) CheckOrderSize(symbol string, quantity float64) error {
	contract := t.convertSymbol(symbol)
	spec, err := t.GetContractSpec(contract)
	if err != nil {
		logger.Warnf("  [Gate] contract spec unavailable for %s; skipping the order size pre-check: %v", contract, err)
		return nil
	}
	if _, err := spec.ContractsFromQuantityFloor(quantity); err != nil {
		return fmt.Errorf("open %s skipped: %w", contract, err)
	}
	return nil
}

// findPosition 读取该合约指定方向的持仓条目（含张数、入场价与方向设置）。
// 直接查交易所不经 GetPositions 缓存：改单与全平前的持仓状态必须是当前值。
func (t *GateTrader) findPosition(symbol, side string) (gateapi.Position, error) {
	positions, _, err := t.client.FuturesApi.ListPositions(t.ctx, "usdt", nil)
	if err != nil {
		return gateapi.Position{}, fmt.Errorf("failed to get positions: %w", err)
	}
	for _, pos := range positions {
		if pos.Contract != symbol {
			continue
		}
		size, err := parseDecimal("position size", pos.Size)
		if err != nil {
			return gateapi.Position{}, fmt.Errorf("failed to parse position %s: %w", pos.Contract, err)
		}
		if size.Sign() == 0 {
			continue
		}
		// 多头持仓为正、空头持仓为负（单向持仓模式）
		if (side == "SHORT") == (size.Sign() < 0) {
			return pos, nil
		}
	}
	return gateapi.Position{}, fmt.Errorf("%w: %s position not found for %s", types.ErrPositionNotFound, strings.ToLower(side), symbol)
}

// ClearPositionsCache 清掉持仓缓存，下一次 GetPositions 重新向交易所读取（失败开仓后的兜底读数使用）
func (t *GateTrader) ClearPositionsCache() {
	t.clearCache()
}

// findPositionSize 读取该合约指定方向的当前持仓张数（字符串，带方向符号）。
func (t *GateTrader) findPositionSize(symbol, side string) (string, error) {
	pos, err := t.findPosition(symbol, side)
	if err != nil {
		return "", err
	}
	return pos.Size, nil
}

// closePosition 多空共用的平仓原语。quantity=0 为全平：按文档语义提交 close=true + size=0
// （C.1 节：单仓模式下平仓需要设置 size 为 0、close 为 true），不再换算张数；
// quantity>0 为部分平（网格/助手使用）：币数量按最小步长向下取整 + reduce_only，
// 不足一个最小步长时报错。
func (t *GateTrader) closePosition(symbol string, quantity float64, side string) (map[string]interface{}, error) {
	symbol = t.convertSymbol(symbol)

	order := gateapi.FuturesOrder{
		Contract: symbol,
		Price:    "0", // 市价单
		Tif:      "ioc",
		Text:     closeText,
	}

	if quantity == 0 {
		// 确认仓位存在与方向，给出明确错误而不是依赖交易所的模糊拒绝
		if _, err := t.findPositionSize(symbol, side); err != nil {
			return nil, err
		}
		order.Close = true
		order.Size = "0"
		logger.Infof("  [Gate] CloseAll%s: symbol=%s (close=true, size=0)", side, symbol)
	} else {
		spec, err := t.GetContractSpec(symbol)
		if err != nil {
			return nil, err
		}
		contracts, err := spec.ContractsFromQuantityFloor(quantity)
		if err != nil {
			return nil, fmt.Errorf("close %s %s skipped: %w", side, symbol, err)
		}
		// 平多卖出为负、平空买入为正
		size := contracts
		if side == "LONG" {
			size, err = negateDecimal(contracts)
			if err != nil {
				return nil, err
			}
		}
		order.Size = size
		order.ReduceOnly = true
		logger.Infof("  [Gate] Close%s: symbol=%s, size=%s (reduce_only)", side, symbol, size)
	}

	// Full closes (including emergency close when protection is lost) omit x-gate-exptime
	// so host/Docker clock drift or transit lag can never cause Gate to reject a close order.
	var closeOpts *gateapi.CreateFuturesOrderOpts
	if quantity > 0 {
		closeOpts = orderExpTimeOpts(30 * time.Second)
	}
	result, _, err := t.client.FuturesApi.CreateFuturesOrder(t.ctx, "usdt", order, closeOpts)
	if err != nil {
		return nil, fmt.Errorf("failed to close %s position: %w", side, err)
	}
	t.clearCache()

	// 成交确认：IOC 市价单可能零成交或部分成交，不能无条件当成已平（见 confirmCloseFilled）
	if err := t.confirmCloseFilled(symbol, side, &result); err != nil {
		return nil, err
	}
	fillPrice, _ := strconv.ParseFloat(result.FillPrice, 64)

	logger.Infof("  [Gate] Closed %s position: orderId=%d, fillPrice=%.4f", side, result.Id, fillPrice)

	return map[string]interface{}{
		"orderId":   strconv.FormatInt(result.Id, 10),
		"symbol":    t.revertSymbol(symbol),
		"status":    "FILLED",
		"fillPrice": fillPrice,
		"avgPrice":  fillPrice,
	}, nil
}

// positionExists 读取该合约指定方向的持仓是否仍然存在（张数非 0）。
// 查询失败返回错误，不把「读不到」当成「已平」。
func (t *GateTrader) positionExists(symbol, side string) (bool, error) {
	positions, _, err := t.client.FuturesApi.ListPositions(t.ctx, "usdt", nil)
	if err != nil {
		return false, fmt.Errorf("failed to get positions: %w", err)
	}
	for _, pos := range positions {
		if pos.Contract != symbol {
			continue
		}
		size, err := parseDecimal("position size", pos.Size)
		if err != nil {
			return false, fmt.Errorf("failed to parse position %s: %w", pos.Contract, err)
		}
		if size.Sign() == 0 {
			continue
		}
		if (side == "SHORT") == (size.Sign() < 0) {
			return true, nil
		}
	}
	return false, nil
}

// confirmCloseFilled 平仓成交确认。IOC 市价单可能零成交或部分成交（finish_as=ioc）；
// 以前这里无条件报 FILLED，紧急平仓会静默失败——仓位无保护地留在交易所，日志却说已平。
//
// 适配器不自行重发（AC-09）：部分平要求一次成交完；全平以持仓是否消失为准，仍在则
// 返回 ErrCloseIncomplete。确需后续动作时由执行层回读仓位、以独立意图重新校验授权后补单。
func (t *GateTrader) confirmCloseFilled(symbol, side string, result *gateapi.FuturesOrder) error {
	fillPrice, _ := strconv.ParseFloat(result.FillPrice, 64)
	if result.FinishAs == "filled" && fillPrice > 0 {
		return nil
	}
	exists, err := t.positionExists(symbol, side)
	if err != nil {
		return fmt.Errorf("close %s %s order %d (finish_as=%q, left=%s) and the position readback failed: %w",
			side, symbol, result.Id, result.FinishAs, result.Left, err)
	}
	if !exists {
		// 持仓已不存在：已平掉，或已被保护单平掉
		return nil
	}
	return fmt.Errorf("%w: close %s %s order %d (finish_as=%q, left=%s, fillPrice=%q) left the position open; the adapter does not resend",
		types.ErrCloseIncomplete, side, symbol, result.Id, result.FinishAs, result.Left, result.FillPrice)
}

// CloseLong closes a long position (quantity=0 means close all)
func (t *GateTrader) CloseLong(symbol string, quantity float64) (map[string]interface{}, error) {
	return t.closePosition(symbol, quantity, "LONG")
}

// CloseShort closes a short position (quantity=0 means close all)
func (t *GateTrader) CloseShort(symbol string, quantity float64) (map[string]interface{}, error) {
	return t.closePosition(symbol, quantity, "SHORT")
}

// marketQuote captures last price plus optional BBO/mark prices from a single Gate ticker call.
type marketQuote struct {
	Last       float64
	HighestBid float64
	LowestAsk  float64
	MarkPrice  float64
}

func (t *GateTrader) getMarketQuote(symbol string) (marketQuote, error) {
	symbol = t.convertSymbol(symbol)

	opts := &gateapi.ListFuturesTickersOpts{
		Contract: optional.NewString(symbol),
	}

	tickers, _, err := t.client.FuturesApi.ListFuturesTickers(t.ctx, "usdt", opts)
	if err != nil {
		return marketQuote{}, fmt.Errorf("failed to get market price: %w", err)
	}

	if len(tickers) == 0 {
		return marketQuote{}, fmt.Errorf("no ticker data for %s", symbol)
	}

	// 开/平仓取价的唯一来源：脏数据直接报错（带字段名与原始值），不回落 0
	price, err := strconv.ParseFloat(tickers[0].Last, 64)
	if err != nil || price <= 0 {
		return marketQuote{}, fmt.Errorf("invalid last price for %s: %q", symbol, tickers[0].Last)
	}
	q := marketQuote{Last: price}
	if v, err := strconv.ParseFloat(tickers[0].HighestBid, 64); err == nil && v > 0 {
		q.HighestBid = v
	}
	if v, err := strconv.ParseFloat(tickers[0].LowestAsk, 64); err == nil && v > 0 {
		q.LowestAsk = v
	}
	if v, err := strconv.ParseFloat(tickers[0].MarkPrice, 64); err == nil && v > 0 {
		q.MarkPrice = v
	}
	return q, nil
}

// GetMarketPrice gets the current market price
func (t *GateTrader) GetMarketPrice(symbol string) (float64, error) {
	q, err := t.getMarketQuote(symbol)
	if err != nil {
		return 0, err
	}
	return q.Last, nil
}

// errStandaloneProtective 独立止损止盈委托在 Gate 上不再支持：AI 开仓的止损止盈随开仓单
// 一并提交（protected_open.go），修改走撤旧建新（protective_orders.go）。
// 旧的独立实现四个方向的触发规则都与文档相反、close=true 带非零 size、无 order_type
// （计划文档 F6/F8），已删除；方法因 types.Trader 接口被网格路径占用而保留。
var errStandaloneProtective = errors.New(
	"standalone stop-loss/take-profit orders are not supported on gate: " +
		"open with attached TP/SL via ProtectedOpener, amend via cancel-and-replace")

// SetStopLoss sets a stop loss order
func (t *GateTrader) SetStopLoss(symbol string, positionSide string, quantity, stopPrice float64) error {
	return errStandaloneProtective
}

// SetTakeProfit sets a take profit order
func (t *GateTrader) SetTakeProfit(symbol string, positionSide string, quantity, takeProfitPrice float64) error {
	return errStandaloneProtective
}

// CancelStopLossOrders cancels stop loss orders (only classified stop-loss trigger orders, F10)
func (t *GateTrader) CancelStopLossOrders(symbol string) error {
	_, err := t.CancelProtectiveOrdersByKind(symbol, ProtectiveStopLoss)
	return err
}

// CancelTakeProfitOrders cancels take profit orders (only classified take-profit trigger orders, F10)
func (t *GateTrader) CancelTakeProfitOrders(symbol string) error {
	_, err := t.CancelProtectiveOrdersByKind(symbol, ProtectiveTakeProfit)
	return err
}

// CancelAllOrders cancels all pending orders for a symbol: resting orders and all
// open trigger orders (类型不区分，全撤是该接口的语义；按类型撤销走 CancelProtectiveOrdersByKind)
func (t *GateTrader) CancelAllOrders(symbol string) error {
	symbol = t.convertSymbol(symbol)

	// Cancel regular orders
	cancelOpts := &gateapi.CancelFuturesOrdersOpts{
		Contract: optional.NewString(symbol),
	}
	_, _, err := t.client.FuturesApi.CancelFuturesOrders(t.ctx, "usdt", cancelOpts)
	if err != nil {
		// Ignore if no orders to cancel
		if !strings.Contains(err.Error(), "ORDER_NOT_FOUND") {
			logger.Warnf("  [Gate] Error canceling orders: %v", err)
		}
	}

	// Cancel trigger orders
	views, err := t.ListTriggerOrders(symbol)
	if err != nil {
		logger.Warnf("  [Gate] Failed to list trigger orders for cancel: %v", err)
		return nil
	}
	for _, view := range views {
		if err := t.CancelProtectiveOrder(view.OrderID()); err != nil {
			logger.Warnf("  [Gate] Failed to cancel trigger order %s: %v", view.OrderID(), err)
		}
	}

	// Best-effort cleanup of NOFX-managed trailing stop orders for this contract.
	if cancelled, trailErr := t.CancelTrailingStop(symbol, ""); trailErr != nil {
		logger.Debugf("  [Gate] Trailing stop cleanup skipped during CancelAllOrders(%s): %v", symbol, trailErr)
	} else if len(cancelled) > 0 {
		logger.Infof("  [Gate] Cancelled %d trailing stop order(s) during CancelAllOrders(%s)", len(cancelled), symbol)
	}

	return nil
}

// CancelStopOrders cancels all stop orders (stop loss and take profit)
func (t *GateTrader) CancelStopOrders(symbol string) error {
	if _, err := t.CancelProtectiveOrdersByKind(symbol, ProtectiveStopLoss); err != nil {
		return err
	}
	_, err := t.CancelProtectiveOrdersByKind(symbol, ProtectiveTakeProfit)
	return err
}

// FormatQuantity formats quantity to correct precision (contracts, floor to size step)
func (t *GateTrader) FormatQuantity(symbol string, quantity float64) (string, error) {
	spec, err := t.GetContractSpec(symbol)
	if err != nil {
		return "", err
	}
	return spec.ContractsFromQuantityFloor(quantity)
}

// GetOrderStatus gets the status of an order
func (t *GateTrader) GetOrderStatus(symbol string, orderID string) (map[string]interface{}, error) {
	symbol = t.convertSymbol(symbol)

	order, _, err := t.client.FuturesApi.GetFuturesOrder(t.ctx, "usdt", orderID)
	if err != nil {
		return nil, fmt.Errorf("failed to get order status: %w", err)
	}

	spec, err := t.GetContractSpec(symbol)
	if err != nil {
		return nil, err
	}

	orderSize, err := parseDecimal("order size", order.Size)
	if err != nil {
		return nil, fmt.Errorf("failed to parse order %s: %w", orderID, err)
	}
	orderLeft, err := parseOptionalRat("order left", order.Left)
	if err != nil {
		return nil, fmt.Errorf("failed to parse order %s: %w", orderID, err)
	}

	fillPrice, _ := strconv.ParseFloat(order.FillPrice, 64)
	tkFee, _ := strconv.ParseFloat(order.Tkfr, 64)
	mkFee, _ := strconv.ParseFloat(order.Mkfr, 64)
	totalFee := tkFee + mkFee

	// Map status
	status := "NEW"
	switch order.Status {
	case "finished":
		if order.FinishAs == "filled" {
			status = "FILLED"
		} else if order.FinishAs == "cancelled" {
			status = "CANCELED"
		} else {
			status = "CLOSED"
		}
	case "open":
		status = "NEW"
	}

	side := "BUY"
	if orderSize.Sign() < 0 {
		side = "SELL"
	}

	// 成交张数 = |size| − left（卖单的 size 为负数），乘每张的币数量得到实际成交量。
	// 张数差为负时按 0 计（left 不应超过 |size|，防脏数据放大）
	executedContracts := new(big.Rat).Abs(orderSize)
	executedContracts.Sub(executedContracts, orderLeft)
	if executedContracts.Sign() < 0 {
		executedContracts.SetInt64(0)
	}
	executedQty := spec.contractQuantity(executedContracts)

	return map[string]interface{}{
		"orderId":     orderID,
		"symbol":      t.revertSymbol(symbol),
		"status":      status,
		"avgPrice":    fillPrice,
		"executedQty": executedQty,
		"side":        side,
		"type":        order.Tif,
		"time":        int64(order.CreateTime * 1000),
		"updateTime":  int64(order.FinishTime * 1000),
		"commission":  totalFee,
	}, nil
}

// GetOpenOrders gets open/pending orders
func (t *GateTrader) GetOpenOrders(symbol string) ([]types.OpenOrder, error) {
	symbol = t.convertSymbol(symbol)

	spec, err := t.GetContractSpec(symbol)
	if err != nil {
		return nil, err
	}

	opts := &gateapi.ListFuturesOrdersOpts{
		Contract: optional.NewString(symbol),
	}

	orders, _, err := t.client.FuturesApi.ListFuturesOrders(t.ctx, "usdt", "open", opts)
	if err != nil {
		return nil, fmt.Errorf("failed to get open orders: %w", err)
	}

	result := make([]types.OpenOrder, 0, len(orders))
	for _, order := range orders {
		price, _ := strconv.ParseFloat(order.Price, 64)

		orderSize, err := parseDecimal("order size", order.Size)
		if err != nil {
			return nil, fmt.Errorf("failed to parse order %d: %w", order.Id, err)
		}

		side := "BUY"
		if orderSize.Sign() < 0 {
			side = "SELL"
		}

		// Convert contract count to actual token quantity (display only)
		quantity := spec.contractQuantity(new(big.Rat).Abs(orderSize))

		result = append(result, types.OpenOrder{
			OrderID:  strconv.FormatInt(order.Id, 10),
			Symbol:   t.revertSymbol(order.Contract),
			Side:     side,
			Type:     "LIMIT",
			Price:    price,
			Quantity: quantity,
			Status:   "NEW",
		})
	}

	views, err := t.ListTriggerOrders(symbol)
	if err != nil {
		return nil, fmt.Errorf("failed to get trigger orders: %w", err)
	}
	for _, view := range views {
		// 小数张条件单的初始委托在 amount（字符串），整数张在 size（F32）；
		// amount 非空但解析失败是脏数据，报错而不是回落 size
		quantityRat, err := parseOptionalRat("trigger order amount", view.InitialAmount)
		if err != nil {
			return nil, fmt.Errorf("failed to parse trigger order %s: %w", view.OrderID(), err)
		}
		if quantityRat.Sign() == 0 && view.InitialAmount == "" {
			quantityRat.SetInt64(view.InitialSize)
		}

		side := "BUY"
		posSide := ""
		switch {
		case view.Side == "LONG":
			// Closing a long position is ALWAYS a SELL order (even when size=0 for close-long-position).
			side = "SELL"
			posSide = "LONG"
		case view.Side == "SHORT":
			side = "BUY"
			posSide = "SHORT"
		case quantityRat.Sign() < 0:
			side = "SELL"
		}

		// 类型展示以可判定的止损/止盈为准；方向未知的普通条件单按触发规则近似
		orderType := "STOP_MARKET"
		switch {
		case view.KindKnown && view.Kind == ProtectiveTakeProfit:
			orderType = "TAKE_PROFIT_MARKET"
		case !view.KindKnown && view.TriggerRule == PriceRuleGE:
			orderType = "TAKE_PROFIT_MARKET"
		}

		quantity := spec.contractQuantity(new(big.Rat).Abs(quantityRat))

		result = append(result, types.OpenOrder{
			OrderID:      view.OrderID(),
			Symbol:       t.revertSymbol(view.Contract),
			Side:         side,
			PositionSide: posSide,
			Type:         orderType,
			StopPrice:    view.TriggerPrice,
			Quantity:     quantity,
			Status:       "NEW",
		})
	}

	return result, nil
}

// PlaceLimitOrder submits a native Gate limit order. Contract size and price
// precision are recomputed at this boundary; leverage and margin settings are
// never changed here because the grid execution layer authorizes them first.
func (t *GateTrader) PlaceLimitOrder(req *types.LimitOrderRequest) (*types.LimitOrderResult, error) {
	if req == nil {
		return nil, errors.New("grid limit order request is nil")
	}
	side := strings.ToUpper(strings.TrimSpace(req.Side))
	if side != "BUY" && side != "SELL" {
		return nil, fmt.Errorf("grid limit order side must be BUY or SELL, got %q", req.Side)
	}
	if req.Price <= 0 || math.IsNaN(req.Price) || math.IsInf(req.Price, 0) {
		return nil, fmt.Errorf("grid limit price must be positive, got %v", req.Price)
	}
	if req.Quantity <= 0 || math.IsNaN(req.Quantity) || math.IsInf(req.Quantity, 0) {
		return nil, fmt.Errorf("grid limit quantity must be positive, got %v", req.Quantity)
	}
	symbol := t.convertSymbol(req.Symbol)
	spec, err := t.GetContractSpec(symbol)
	if err != nil {
		return nil, err
	}
	if err := spec.ValidateTradableForOpen(); err != nil {
		return nil, err
	}
	if err := spec.ValidateLeverage(req.Leverage); err != nil {
		return nil, err
	}
	align := PriceAlignDown
	if side == "SELL" {
		align = PriceAlignUp
	}
	priceText, priceRat, err := spec.AlignTriggerPrice(req.Price, align)
	if err != nil {
		return nil, err
	}
	contracts, err := spec.ContractsFromQuantityFloor(req.Quantity)
	if err != nil {
		return nil, err
	}
	size := contracts
	if side == "SELL" {
		size, err = negateDecimal(contracts)
		if err != nil {
			return nil, err
		}
	}
	text, err := gridOrderText(req.ClientID)
	if err != nil {
		return nil, err
	}
	tif := "gtc"
	if req.PostOnly {
		tif = "poc"
	}
	order := gateapi.FuturesOrder{
		Contract:   symbol,
		Size:       size,
		Price:      priceText,
		Tif:        tif,
		Text:       text,
		ReduceOnly: req.ReduceOnly,
	}
	result, _, err := t.client.FuturesApi.CreateFuturesOrder(t.ctx, "usdt", order, orderExpTimeOpts(30*time.Second))
	if err != nil {
		return nil, fmt.Errorf("failed to place native limit order %s %s: %w", side, symbol, err)
	}
	if result.Id <= 0 {
		return nil, fmt.Errorf("native limit order %s %s returned no confirmed exchange order id: timeout/unknown", side, symbol)
	}
	if result.Contract != "" && result.Contract != symbol {
		return nil, fmt.Errorf("native limit order response contract %q does not match %q", result.Contract, symbol)
	}
	quantity, err := spec.QuantityFromContracts(contracts)
	if err != nil {
		return nil, err
	}
	status := gridLimitResultStatus(result)
	return &types.LimitOrderResult{
		OrderID: strconv.FormatInt(result.Id, 10), ClientID: req.ClientID,
		Symbol: t.revertSymbol(symbol), Side: side, PositionSide: req.PositionSide,
		Price: ratFloat(priceRat), Quantity: quantity, Status: status,
	}, nil
}

func gridOrderText(clientID string) (string, error) {
	payload := strings.TrimSpace(clientID)
	payload = strings.TrimPrefix(payload, "t-")
	if payload == "" {
		return "", errors.New("grid limit order needs a stable client action id")
	}
	if len(payload) > 28 {
		return "", fmt.Errorf("grid limit client id payload exceeds 28 bytes: %q", payload)
	}
	for _, r := range payload {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') ||
			r == '_' || r == '-' || r == '.' {
			continue
		}
		return "", fmt.Errorf("grid limit client id contains unsupported character %q", r)
	}
	return "t-" + payload, nil
}

func gridLimitResultStatus(order gateapi.FuturesOrder) string {
	if order.Status == "finished" {
		switch order.FinishAs {
		case "filled":
			return "FILLED"
		case "cancelled", "canceled":
			return "CANCELED"
		default:
			return "CLOSED"
		}
	}
	if strings.TrimSpace(order.Left) != "" {
		size, sizeErr := parseDecimal("order size", order.Size)
		left, leftErr := parseDecimal("order left", order.Left)
		if sizeErr == nil && leftErr == nil && left.Sign() != 0 {
			absSize := new(big.Rat).Abs(size)
			if left.Cmp(absSize) < 0 {
				return "PARTIALLY_FILLED"
			}
		}
	}
	return "NEW"
}

// CancelOrder cancels one confirmed Gate order id only after checking that the
// order belongs to the requested contract. It never uses the contract-level
// batch-cancel endpoint or a remark prefix.
func (t *GateTrader) CancelOrder(symbol, orderID string) error {
	orderID = strings.TrimSpace(orderID)
	if orderID == "" {
		return errors.New("grid cancel needs a confirmed external order id")
	}
	symbol = t.convertSymbol(symbol)
	order, _, err := t.client.FuturesApi.GetFuturesOrder(t.ctx, "usdt", orderID)
	if err != nil {
		return fmt.Errorf("failed to verify grid order %s before cancel: %w", orderID, err)
	}
	if order.Id <= 0 || strconv.FormatInt(order.Id, 10) != orderID {
		return fmt.Errorf("grid cancel id %s does not match confirmed exchange order id", orderID)
	}
	if order.Contract != symbol {
		return fmt.Errorf("grid cancel order %s belongs to %s, not %s", orderID, order.Contract, symbol)
	}
	cancelled, _, err := t.client.FuturesApi.CancelFuturesOrder(t.ctx, "usdt", orderID, nil)
	if err != nil {
		return fmt.Errorf("failed to cancel native limit order %s: %w", orderID, err)
	}
	if cancelled.Id != 0 && cancelled.Id != order.Id {
		return fmt.Errorf("cancel response id %d does not match order %s", cancelled.Id, orderID)
	}
	if cancelled.Status != "" && cancelled.Status != "finished" {
		return fmt.Errorf("cancel of order %s is not confirmed: status=%s", orderID, cancelled.Status)
	}
	if cancelled.FinishAs != "" && cancelled.FinishAs != "cancelled" && cancelled.FinishAs != "canceled" {
		return fmt.Errorf("cancel of order %s ended as %s, not cancelled", orderID, cancelled.FinishAs)
	}
	return nil
}

// GetGridOrderStatus reads one exact order and its per-fill records by
// confirmed external order id. The returned map is the grid readback seam.
func (t *GateTrader) GetGridOrderStatus(symbol, orderID string) (map[string]interface{}, error) {
	orderID = strings.TrimSpace(orderID)
	if orderID == "" {
		return nil, errors.New("grid order readback needs a confirmed order id")
	}
	symbol = t.convertSymbol(symbol)
	order, _, err := t.client.FuturesApi.GetFuturesOrder(t.ctx, "usdt", orderID)
	if err != nil {
		return nil, fmt.Errorf("failed to read grid order %s: %w", orderID, err)
	}
	if order.Id <= 0 || strconv.FormatInt(order.Id, 10) != orderID {
		return nil, fmt.Errorf("grid readback order id mismatch for %s", orderID)
	}
	if order.Contract != symbol {
		return nil, fmt.Errorf("grid readback contract %s does not match %s", order.Contract, symbol)
	}
	spec, err := t.GetContractSpec(symbol)
	if err != nil {
		return nil, err
	}
	size, err := parseDecimal("order size", order.Size)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(order.Left) == "" {
		return nil, fmt.Errorf("grid order %s readback has no left quantity", orderID)
	}
	left, err := parseDecimal("order left", order.Left)
	if err != nil {
		return nil, err
	}
	absSize := new(big.Rat).Abs(size)
	absLeft := new(big.Rat).Abs(left)
	if absLeft.Cmp(absSize) > 0 {
		return nil, fmt.Errorf("grid order %s left %s exceeds size %s", orderID, order.Left, order.Size)
	}
	filledContracts := new(big.Rat).Sub(absSize, absLeft)
	quantity := spec.contractQuantity(absSize)
	remaining := spec.contractQuantity(absLeft)
	executed := spec.contractQuantity(filledContracts)
	price, err := strconv.ParseFloat(order.Price, 64)
	if err != nil {
		return nil, fmt.Errorf("grid order %s price %q is invalid: %w", orderID, order.Price, err)
	}
	avgPrice, _ := strconv.ParseFloat(order.FillPrice, 64)
	side := "BUY"
	if size.Sign() < 0 {
		side = "SELL"
	}

	fills := make([]map[string]interface{}, 0)
	totalFee := 0.0
	const pageLimit = 100
	for offset := 0; offset < 10000; offset += pageLimit {
		trades, _, tradeErr := t.client.FuturesApi.GetMyTrades(t.ctx, "usdt", &gateapi.GetMyTradesOpts{
			Contract: optional.NewString(symbol),
			Order:    optional.NewInt64(order.Id),
			Limit:    optional.NewInt32(pageLimit),
			Offset:   optional.NewInt32(int32(offset)),
		})
		if tradeErr != nil {
			return nil, fmt.Errorf("failed to read grid fills for order %s: %w", orderID, tradeErr)
		}
		for _, trade := range trades {
			if strings.TrimSpace(trade.OrderId) != orderID {
				continue
			}
			tradeSize, sizeErr := parseDecimal("trade size", trade.Size)
			if sizeErr != nil {
				return nil, fmt.Errorf("grid fill %d has invalid size %q: %w", trade.Id, trade.Size, sizeErr)
			}
			tradePrice, priceErr := parseDecimal("trade price", trade.Price)
			if priceErr != nil || tradePrice.Sign() <= 0 {
				return nil, fmt.Errorf("grid fill %d has invalid price %q: %w", trade.Id, trade.Price, priceErr)
			}
			feeValue, feeErr := parseOptionalRat("trade fee", trade.Fee)
			if feeErr != nil {
				return nil, fmt.Errorf("grid fill %d has invalid fee %q: %w", trade.Id, trade.Fee, feeErr)
			}
			signedFee := ratFloat(feeValue)
			feeSign := feeValue.Sign()
			if feeSign == 0 {
				feeSign = 1
			}
			totalFee += signedFee
			absTradeBase := contractBaseQtyRat(spec, tradeSize)
			fills = append(fills, map[string]interface{}{
				"tradeId":  strconv.FormatInt(trade.Id, 10),
				"price":    ratFloat(tradePrice),
				"quantity": ratFloat(absTradeBase),
				"rawPrice": trade.Price, "rawQuantity": ratDecimal(absTradeBase),
				"rawCloseSize": trade.CloseSize, "rawFee": trade.Fee, "fee": signedFee,
				"feeSign": feeSign, "feeCurrency": "USDT", "role": trade.Role,
				"execTimeNs": int64(math.Round(trade.CreateTime * 1e9)),
			})
		}
		if len(trades) < pageLimit {
			break
		}
	}

	status := order.Status
	finishAs := order.FinishAs
	switch order.Status {
	case "open":
		if executed > 0 {
			status = "PARTIALLY_FILLED"
		} else {
			status = "NEW"
		}
	case "finished":
		switch order.FinishAs {
		case "filled":
			status = "FILLED"
		case "cancelled", "canceled":
			status = "CANCELED"
		default:
			status = strings.ToUpper(order.FinishAs)
		}
	}
	if len(fills) > 0 && avgPrice <= 0 {
		avgPrice = price
	}
	return map[string]interface{}{
		"orderId": orderID, "symbol": t.revertSymbol(symbol), "side": side,
		"status": status, "finishAs": finishAs,
		"price": price, "quantity": quantity, "executedQty": executed, "remainingQty": remaining,
		"avgPrice": avgPrice, "commission": totalFee, "feeCurrency": "USDT",
		"fills": fills,
	}, nil
}

// GetOrderBook implements the native GridTrader order-book capability.
func (t *GateTrader) GetOrderBook(symbol string, depth int) (bids, asks [][]float64, err error) {
	if depth <= 0 {
		depth = 20
	}
	book, _, err := t.client.FuturesApi.ListFuturesOrderBook(t.ctx, "usdt", t.convertSymbol(symbol),
		&gateapi.ListFuturesOrderBookOpts{Limit: optional.NewInt32(int32(depth))})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get futures order book: %w", err)
	}
	convert := func(items []gateapi.FuturesOrderBookItem) [][]float64 {
		result := make([][]float64, 0, len(items))
		for _, item := range items {
			price, pErr := strconv.ParseFloat(item.P, 64)
			size, sErr := strconv.ParseFloat(item.S, 64)
			if pErr != nil || sErr != nil {
				continue
			}
			result = append(result, []float64{price, size})
		}
		return result
	}
	return convert(book.Bids), convert(book.Asks), nil
}

// Compile-time proof that Gate supplies the native grid primitive set.
var _ types.GridTrader = (*GateTrader)(nil)
