package trader

// AI 决策的执行路径。开仓必须走随单保护（ProtectedOpener，保护不变量：仓位从存在那一刻起
// 就带有止损与止盈，成交后核对保护单，缺失立即平仓并报错）；不支持随单保护的适配器
// 直接拒绝开仓，不存在无保护的开仓回退路径。取价统一走适配器的 GetMarketPrice（D8/D26），
// 开仓路径不再使用旧内嵌行情路径（⑮ 已删除）。

import (
	"context"
	"errors"
	"fmt"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/trader/types"
	"strconv"
	"strings"
	"time"
)

const (
	// marginOverheadFactor and takerFeeRate approximate the total funds an
	// exchange reserves when opening a position:
	// totalRequired ≈ positionSize/leverage + positionSize*takerFeeRate + positionSize/leverage*1%
	//              = positionSize * (marginOverheadFactor/leverage + takerFeeRate)
	marginOverheadFactor = 1.01
	takerFeeRate         = 0.001

	// positionSizeSafetyFactor leaves a buffer below the maximum affordable
	// position size so a price move between sizing and execution cannot
	// trigger an insufficient-margin rejection.
	positionSizeSafetyFactor = 0.98

	// marketOrderSlipRatio 市价开仓的滑点上限（D8：1%）
	marketOrderSlipRatio = 0.01
)

// protectedOpener 返回随单保护开仓能力；适配器未实现时开仓被拒绝（fail-closed：
// 功能分支不得出现"能开仓但没有有效止损"的状态）
func (at *AutoTrader) protectedOpener() (types.ProtectedOpener, error) {
	opener, ok := at.trader.(types.ProtectedOpener)
	if !ok {
		return nil, fmt.Errorf(
			"exchange adapter %s does not support protected open (attached TP/SL); refusing to open unprotected positions",
			at.exchange)
	}
	return opener, nil
}

// partialCloser 返回精确分批平仓能力；适配器未实现时拒绝（fail-closed：不回落全平，
// 也不允许没有精确张数换算的部分平仓）
func (at *AutoTrader) partialCloser() (types.PartialCloser, error) {
	closer, ok := at.trader.(types.PartialCloser)
	if !ok {
		return nil, fmt.Errorf(
			"exchange adapter %s does not support partial close; refusing to reduce the position partially",
			at.exchange)
	}
	return closer, nil
}

// protectiveOrderManager 返回止损止盈管理能力；适配器未实现时拒绝（fail-closed：
// 不能让修改决策落到没有保护单管理能力、无法核对旧单的适配器上）
func (at *AutoTrader) protectiveOrderManager() (types.ProtectiveOrderManager, error) {
	manager, ok := at.trader.(types.ProtectiveOrderManager)
	if !ok {
		return nil, fmt.Errorf(
			"exchange adapter %s does not support protective order management; refusing to modify stop loss or take profit",
			at.exchange)
	}
	return manager, nil
}

// trailingStopManager 返回原生服务端追踪止损能力；适配器未实现时拒绝（fail-closed）。
func (at *AutoTrader) trailingStopManager() (types.TrailingStopManager, error) {
	manager, ok := at.trader.(types.TrailingStopManager)
	if !ok {
		return nil, fmt.Errorf(
			"exchange adapter %s does not support native trailing stops",
			at.exchange)
	}
	return manager, nil
}

// effectiveTakerFeeRate resolves the real account/contract taker fee rate via FeeRateProvider
// (e.g., Gate GET /futures/usdt/fee, cached 10m), falling back cleanly to exchange defaults.
func (at *AutoTrader) effectiveTakerFeeRate(symbol string) float64 {
	if at != nil && at.trader != nil {
		if fp, ok := at.trader.(types.FeeRateProvider); ok {
			if taker, _, err := fp.GetContractFee(symbol); err == nil && taker > 0 && taker < 0.05 {
				return taker
			}
		}
		if strings.EqualFold(at.exchange, "gate") {
			return estimatedTakerFeeRate
		}
	}
	return takerFeeRate
}

// positionSymbolKey 把交易对归一成比较键：大写、去掉 "_"、"-"、"/" 分隔符。
// 交易所原生格式（Gate "DOGE_USDT"）与模型写法（"DOGEUSDT"、"DOGE/USDT"）得到同一个键。
func positionSymbolKey(symbol string) string {
	s := strings.ToUpper(strings.TrimSpace(symbol))
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, "/", "")
	return s
}

// positionSymbolBaseKey 去掉比较键末尾的计价币后缀（USDT/USDC/USD）
func positionSymbolBaseKey(symbol string) string {
	key := positionSymbolKey(symbol)
	for _, suffix := range []string{"USDT", "USDC", "USD"} {
		if strings.HasSuffix(key, suffix) && len(key) > len(suffix) {
			return strings.TrimSuffix(key, suffix)
		}
	}
	return key
}

// findOpenPosition 按决策标的找到交易所持仓，返回仓位条目、方向与规范符号。
// 符号变体（大小写、分隔符、只写基础币种）都归一到比较键后再匹配，返回交易所的符号。
func (at *AutoTrader) findOpenPosition(symbol string) (map[string]interface{}, string, string, error) {
	positions, err := at.trader.GetPositions()
	if err != nil {
		return nil, "", "", fmt.Errorf("failed to get positions: %w", err)
	}
	key := positionSymbolKey(symbol)
	base := positionSymbolBaseKey(symbol)
	for _, pos := range positions {
		posSymbol, _ := pos["symbol"].(string)
		if posSymbol != symbol && (key == "" || positionSymbolKey(posSymbol) != key) && (base == "" || positionSymbolBaseKey(posSymbol) != base) {
			continue
		}
		side, _ := pos["side"].(string)
		if side != "long" && side != "short" {
			continue
		}
		return pos, side, posSymbol, nil
	}
	return nil, "", "", fmt.Errorf("%s has no open position; refusing to modify protection", symbol)
}

// errTraderStoppedBeforeOrder is returned when a stop lands after the AI
// decision was produced but before the order is handed to the exchange. The
// decision is discarded; no order is submitted (A5-09).
var errTraderStoppedBeforeOrder = errors.New("trader stopped before order submission; decision discarded")

// ensureRunningBeforeOrder re-checks the running flag at the last point before
// an exchange order is submitted. runCycle already checks between decisions;
// this closes the window where a force stop detaches the trader while a
// decision is being prepared. A request that has already reached the exchange
// cannot be recalled, so this is the latest safe check.
func (at *AutoTrader) ensureRunningBeforeOrder() error {
	if at == nil {
		return errTraderStoppedBeforeOrder
	}
	at.isRunningMutex.RLock()
	defer at.isRunningMutex.RUnlock()
	// runCycle already refuses to execute decisions while !isRunning; this flag
	// catches a stop that was requested after that check. It is only set by an
	// explicit Stop/force detach, so unit tests that build a bare AutoTrader do
	// not lose their order paths.
	if at.stopRequested {
		return errTraderStoppedBeforeOrder
	}
	return nil
}

// executeProtectionUpdateWithRecord 修改止损或止盈：适配器先挂新单并核对，再撤旧单并核对，
// 失败时恢复原保护。保护已无法确认时立即市价全平并报错（保护不变量：不允许无保护持仓）。
func (at *AutoTrader) executeProtectionUpdateWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction, kind types.ProtectionKind) error {
	logger.Infof("  🛡️ Update protection %v: %s", kind, decision.Symbol)

	manager, err := at.protectiveOrderManager()
	if err != nil {
		return err
	}
	// 方向由动作隐含（update_* 不带方向）；归属断言（D40）：不是本 trader 开出的持仓不改保护
	posSymbol, side, err := at.findOpenPositionOwned(decision.Symbol)
	if err != nil {
		return err
	}

	newPrice := decision.TakeProfit
	if kind == types.ProtectionStopLoss {
		newPrice = decision.StopLoss
	}
	if newPrice <= 0 {
		return fmt.Errorf("new %v price must be positive, got %v", kind, newPrice)
	}

	account, err := types.ReadAccountBalance(at.trader)
	if err != nil {
		return err
	}
	if err := at.ensureRunningBeforeOrder(); err != nil {
		return err
	}

	requestedAt := time.Now().UTC()
	actionName := "update_take_profit"
	if kind == types.ProtectionStopLoss {
		actionName = "update_stop_loss"
	}
	var result types.ProtectionUpdateResult
	_, outcome, err := at.dispatchTraderActionWithIntent(
		store.IntentAuthAutonomous, store.IntentCauseProtectionReplacement,
		actionName, posSymbol, side,
		func(_ context.Context, intent *store.ExecutionIntent) (any, error) {
			replacementID := "pr-" + intent.ID
			if _, recErr := at.store.ProtectionReplacement().CreateOrGetProtectionReplacement(&store.ProtectionReplacement{
				ID: replacementID, IntentID: intent.ID, AccountKey: at.AccountKey(), TraderID: at.id,
				LifecycleID: intent.LifecycleID, LifecycleRevision: intent.LifecycleRevision,
				Symbol: posSymbol, Side: side, Kind: string(kind), Stage: store.ProtectionStagePlanned,
				TargetPrice: newPrice,
			}); recErr != nil {
				return nil, recErr
			}
			at.beginProtectionMutation(posSymbol, side)
			defer at.endProtectionMutation(posSymbol, side)
			var updateErr error
			result, updateErr = manager.UpdateProtection(types.ProtectionUpdateRequest{
				Symbol: posSymbol, Side: side, Kind: kind, Price: newPrice,
				Principal: account.Principal, MaxLossPercent: kernel.MaxLossPercentOfPrincipal,
				ReplacementID: replacementID, IntentID: intent.ID, AccountKey: at.AccountKey(),
				TraderID: at.id, LifecycleID: intent.LifecycleID, LifecycleRevision: intent.LifecycleRevision,
			})
			return result, updateErr
		},
	)
	if err == nil && outcome.Intent != nil {
		switch result.Status {
		case "applied", "unchanged":
			_ = at.store.ExecutionIntent().MarkConfirmed(outcome.Intent.ID, result.EffectiveOrderID)
		default:
			_ = at.store.ExecutionIntent().MarkFailed(outcome.Intent.ID, "protection update returned "+result.Status)
		}
	}

	// 每次保护动作都记录请求值、结果、错误、旧/新生效值与确认来源（Item #31 / A4），
	// 写入决策动作与仓位记录，下一轮 prompt 读取同一份结果。
	status := result.Status
	if status == "" {
		status = "rejected"
		if err != nil && isUnknownProtectionOutcome(err) {
			// 传输/超时等结果未知：先标“状态待确认”，回读后才按实态结算（Item #31 / A4 V6）。
			status = "pending"
		}
	}
	actionRecord.ProtectionStatus = status
	actionRecord.ProtectionOrderID = result.EffectiveOrderID
	actionRecord.ProtectionOldPrice = result.OldPrice
	actionRecord.ProtectionNewPrice = result.NewPrice
	actionRecord.ProtectionConfirmSource = result.ConfirmSource
	if err != nil && status != "pending" {
		status = "rejected"
		actionRecord.ProtectionStatus = status
	}
	summary := fmt.Sprintf("status=%s kind=%s requested_price=%v result=%s gateway_id=%s effective_id=%s old_effective=%v new_effective=%v confirm_source=%s at=%s",
		status, kind, newPrice, result.Status, result.GatewayOrderID, result.EffectiveOrderID,
		result.OldPrice, result.NewPrice, result.ConfirmSource, requestedAt.Format(time.RFC3339))
	if err != nil {
		summary += fmt.Sprintf(" error=%v", err)
	}
	actionRecord.ProtectionResult = summary
	if at.store != nil {
		if recErr := at.store.Position().UpdatePositionProtectionResult(at.id, posSymbol, side, summary, requestedAt.UnixMilli()); recErr != nil {
			at.logWarnf("⚠️ Failed to persist protection result: %v", recErr)
		}
	}

	if err != nil {
		if errors.Is(err, types.ErrPositionUnprotected) {
			logger.Infof("  🚨 %v", err)
			_, _, closeErr := at.dispatchTraderActionWithIntent(
				store.IntentAuthProtection, store.IntentCauseProtectionReplacement,
				"emergency_close_"+side, posSymbol, side,
				func(context.Context, *store.ExecutionIntent) (any, error) {
					if side == "short" {
						return at.trader.CloseShort(posSymbol, 0)
					}
					return at.trader.CloseLong(posSymbol, 0)
				},
			)
			if closeErr != nil {
				return fmt.Errorf("protection update lost protection (%v) and emergency close FAILED: %w", err, closeErr)
			}
			at.ClearPeakPnLCache(posSymbol, side)
			return fmt.Errorf("protection update lost protection, closed immediately: %w", err)
		}
		return err
	}

	recordOrderID(actionRecord, map[string]interface{}{"orderId": result.OrderID})
	actionRecord.Price = result.NewPrice
	if kind == types.ProtectionStopLoss {
		actionRecord.StopLoss = result.NewPrice
	} else {
		actionRecord.TakeProfit = result.NewPrice
	}

	// Immediately refresh the in-memory protection snapshot so GetPositions() and any rapid
	// follow-up cycle observe the newly verified SL/TP without waiting for the next 20s monitor tick.
	posKey := positionCacheKey(posSymbol, side)
	nowMs := time.Now().UTC().UnixMilli()
	if freshProt, protErr := manager.PositionProtection(posSymbol, side); protErr == nil {
		freshStatus := freshProt.Status
		if freshStatus == "" {
			freshStatus = types.EvaluateProtectionStatus(freshProt.StopLoss > 0, freshProt.TakeProfit > 0)
		}
		at.setPositionProtectionSnapshot(posKey, positionProtectionSnapshot{
			StopLoss:          freshProt.StopLoss,
			TakeProfit:        freshProt.TakeProfit,
			StopLossOrderID:   freshProt.StopLossOrderID,
			TakeProfitOrderID: freshProt.TakeProfitOrderID,
			StopLossStatus:    freshProt.StopLossOrderStatus,
			TakeProfitStatus:  freshProt.TakeProfitOrderStatus,
			Status:            freshStatus,
			CoverageValid:     freshProt.CoverageValid,
			Reason:            freshProt.Reason,
			CapturedAtMs:      nowMs,
			StaleAfterMs:      types.DefaultProtectionStaleAfterMs,
		})
	} else if prev, ok := at.positionProtectionSnapshot(posKey); ok {
		if kind == types.ProtectionStopLoss {
			prev.StopLoss = result.NewPrice
			prev.StopLossOrderID = result.EffectiveOrderID
		} else {
			prev.TakeProfit = result.NewPrice
			prev.TakeProfitOrderID = result.EffectiveOrderID
		}
		prev.Status = types.EvaluateProtectionStatus(prev.StopLoss > 0, prev.TakeProfit > 0)
		prev.CoverageValid = prev.Status == types.ProtectionStatusBothActive
		prev.CapturedAtMs = nowMs
		at.setPositionProtectionSnapshot(posKey, prev)
	}

	logger.Infof("  ✓ Protection updated: %v %v -> %v, new order %s, replaced %v",
		kind, result.OldPrice, result.NewPrice, result.OrderID, result.ReplacedOrderIDs)
	return nil
}

// executeSetTrailingStopWithRecord arms (or replaces) a native server-side trailing stop
// on an owned open position as an additive profit-locking overlay. Hard SL/TP stay intact.
func (at *AutoTrader) executeSetTrailingStopWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction) error {
	logger.Infof("  🎯 Set trailing stop: %s offset=%.2f%% act=%v", decision.Symbol, decision.TrailingOffsetPct, decision.TrailingActivationPrice)

	manager, err := at.trailingStopManager()
	if err != nil {
		return err
	}
	posSymbol, side, err := at.findOpenPositionOwned(decision.Symbol)
	if err != nil {
		return err
	}
	if err := at.ensureRunningBeforeOrder(); err != nil {
		return err
	}
	var res types.TrailingStopResult
	_, _, err = at.dispatchTraderActionWithIntent(
		store.IntentAuthAutonomous, store.IntentCauseAutoDecision,
		"set_trailing_stop", posSymbol, side,
		func(context.Context, *store.ExecutionIntent) (any, error) {
			var setErr error
			res, setErr = manager.SetTrailingStop(types.TrailingStopRequest{
				Symbol:          posSymbol,
				Side:            side,
				CallbackPercent: decision.TrailingOffsetPct,
				ActivationPrice: decision.TrailingActivationPrice,
				PriceType:       decision.TrailingPriceType,
			})
			return res, setErr
		},
	)
	if err != nil {
		return err
	}
	recordOrderID(actionRecord, map[string]interface{}{"orderId": res.OrderID})
	actionRecord.Price = res.ActivationPrice
	logger.Infof("  ✓ Trailing stop armed: %s %s id=%s offset=%s activation=%v price_type=%s replaced=%v",
		strings.ToUpper(side), posSymbol, res.OrderID, res.CallbackText, res.ActivationPrice, res.PriceType, res.ReplacedIDs)
	return nil
}

// executeCancelTrailingStopWithRecord cancels NOFX-managed native trailing stops on an owned open position.
func (at *AutoTrader) executeCancelTrailingStopWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction) error {
	logger.Infof("  🧹 Cancel trailing stop: %s", decision.Symbol)

	manager, err := at.trailingStopManager()
	if err != nil {
		return err
	}
	posSymbol, side, err := at.findOpenPositionOwned(decision.Symbol)
	if err != nil {
		return err
	}
	if err := at.ensureRunningBeforeOrder(); err != nil {
		return err
	}
	var cancelled []string
	_, _, err = at.dispatchTraderActionWithIntent(
		store.IntentAuthAutonomous, store.IntentCauseAutoDecision,
		"cancel_trailing_stop", posSymbol, side,
		func(context.Context, *store.ExecutionIntent) (any, error) {
			var cancelErr error
			cancelled, cancelErr = manager.CancelTrailingStop(posSymbol, side)
			return cancelled, cancelErr
		},
	)
	if err != nil {
		return err
	}
	if len(cancelled) > 0 {
		recordOrderID(actionRecord, map[string]interface{}{"orderId": cancelled[0]})
	}
	logger.Infof("  ✓ Cancelled %d trailing stop(s) on %s %s: %v", len(cancelled), strings.ToUpper(side), posSymbol, cancelled)
	return nil
}

// executeDecisionWithRecord executes AI decision and records detailed information
func (at *AutoTrader) executeDecisionWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction) error {
	switch decision.Action {
	case "open_long":
		return at.executeOpenLongWithRecord(decision, actionRecord)
	case "open_short":
		return at.executeOpenShortWithRecord(decision, actionRecord)
	case "close_long":
		return at.executeCloseLongWithRecord(decision, actionRecord)
	case "close_short":
		return at.executeCloseShortWithRecord(decision, actionRecord)
	case "close_long_partial":
		return at.executePartialCloseWithRecord(decision, actionRecord, "LONG")
	case "close_short_partial":
		return at.executePartialCloseWithRecord(decision, actionRecord, "SHORT")
	case "update_stop_loss":
		return at.executeProtectionUpdateWithRecord(decision, actionRecord, types.ProtectionStopLoss)
	case "update_take_profit":
		return at.executeProtectionUpdateWithRecord(decision, actionRecord, types.ProtectionTakeProfit)
	case "set_trailing_stop":
		return at.executeSetTrailingStopWithRecord(decision, actionRecord)
	case "cancel_trailing_stop":
		return at.executeCancelTrailingStopWithRecord(decision, actionRecord)
	case "hold", "wait":
		// No execution needed, just record
		return nil
	default:
		return fmt.Errorf("unknown action: %s", decision.Action)
	}
}

// prepareOpen 汇集开仓前的仓位、余额与风控检查，返回通过校验的名义价值与账户本金
// （本金交给适配器在提交前按最坏成交价复核亏损上限，D34）。交易判断集中在这里；换算与提交由适配器完成。
func (at *AutoTrader) prepareOpen(decision *kernel.Decision) (float64, float64, error) {
	if reason := at.effectiveOpenBlockReason(); reason != "" {
		return 0, 0, fmt.Errorf("opening is blocked this cycle: %s", reason)
	}
	// AC-15: an unknown account exposure, a pending-order conflict or a manual
	// restriction on this contract refuses new risk before any exchange write.
	if allowed, reason := at.canAddRiskOn(decision.Symbol, decisionSide(decision.Action)); !allowed {
		return 0, 0, fmt.Errorf("❌ opening %s is blocked: %s", decision.Symbol, reason)
	}
	// ⚠️ Get current positions for multiple checks
	positions, err := at.trader.GetPositions()
	if err != nil {
		return 0, 0, fmt.Errorf("failed to get positions: %w", err)
	}

	// 只数本 trader 开出的仓位（D40）；同一合约上只要有仓位就不开：
	// 不是本 trader 的仓位 → 归属不了，开进去会与它净额合并（拒绝）；自己的同向仓位 → 先平；
	// 自己的反向仓位 → 单向持仓模式下反向开仓是净额减仓，随单保护的语义没有验证过（拒绝）。
	wantSide := decisionSide(decision.Action)
	ownPositions := 0
	key := positionSymbolKey(decision.Symbol)
	base := positionSymbolBaseKey(decision.Symbol)
	for _, pos := range positions {
		posSymbol, _ := pos["symbol"].(string)
		posSide, _ := pos["side"].(string)
		if !at.isOwnPosition(posSymbol, posSide) {
			continue
		}
		ownPositions++
		if posSymbol != decision.Symbol && (key == "" || positionSymbolKey(posSymbol) != key) &&
			(base == "" || positionSymbolBaseKey(posSymbol) != base) {
			continue
		}
		if posSide == wantSide {
			return 0, 0, fmt.Errorf("❌ %s already has %s position, close it first", decision.Symbol, wantSide)
		}
		return 0, 0, fmt.Errorf("❌ %s has an opposite %s position; close it before opening %s (netting mode)",
			decision.Symbol, posSide, wantSide)
	}
	// 同一合约上存在不是本 trader 开出的仓位：开进去会与它合并，之后无法归属
	for _, pos := range positions {
		posSymbol, _ := pos["symbol"].(string)
		posSide, _ := pos["side"].(string)
		if at.isOwnPosition(posSymbol, posSide) {
			continue
		}
		if posSymbol == decision.Symbol || (key != "" && positionSymbolKey(posSymbol) == key) ||
			(base != "" && positionSymbolBaseKey(posSymbol) == base) {
			return 0, 0, fmt.Errorf("❌ %s has a position not opened by this trader; refusing to open on it (D40)", decision.Symbol)
		}
	}

	// [CODE ENFORCED] Check max positions limit (own positions only, D40)
	if err := at.enforceMaxPositions(ownPositions); err != nil {
		return 0, 0, err
	}

	// Get balance (needed for margin checks)
	account, err := types.ReadAccountBalance(at.trader)
	if err != nil {
		return 0, 0, err
	}
	availableBalance := account.Available

	// The open notional is computed and validated by the engine from principal ×
	// position_percent (D22/D24); the model never supplies an amount. The only
	// lower bound on the order is the exchange's minimum contract size, enforced
	// by the adapter when it rounds the notional down to the size step.
	positionSize := decision.NotionalUSD
	if positionSize <= 0 {
		return 0, 0, fmt.Errorf("decision for %s has no code-computed open notional", decision.Symbol)
	}

	// ⚠️ Auto-adjust position size if insufficient margin (uses real account/contract taker fee rate)
	feeRate := at.effectiveTakerFeeRate(decision.Symbol)
	marginFactor := marginOverheadFactor/float64(decision.Leverage) + feeRate
	maxAffordablePositionSize := availableBalance / marginFactor

	if positionSize > maxAffordablePositionSize {
		adjustedSize := maxAffordablePositionSize * positionSizeSafetyFactor
		logger.Infof("  ⚠️ Position size %.2f exceeds max affordable %.2f, auto-reducing to %.2f",
			positionSize, maxAffordablePositionSize, adjustedSize)
		positionSize = adjustedSize
		decision.NotionalUSD = positionSize
	}

	return positionSize, account.Principal, nil
}

// decisionSide 决策动作对应的持仓方向
func decisionSide(action string) string {
	if action == "open_short" {
		return "short"
	}
	return "long"
}

// executeProtectedOpen 随单保护开仓的共用路径：提交后核对保护单存在，
// 缺失立即市价全平并报错（保护不变量，计划文档第 5 节）
func (at *AutoTrader) executeProtectedOpen(decision *kernel.Decision, actionRecord *store.DecisionAction, side string) error {
	logger.Infof("  📈 Open %s: %s", side, decision.Symbol)

	positionSize, principal, err := at.prepareOpen(decision)
	if err != nil {
		return err
	}

	opener, err := at.protectedOpener()
	if err != nil {
		return err
	}

	// 保证金模式与杠杆随开仓请求交给适配器，在提交订单前一并生效；生效失败适配器返回错误，不开仓
	req := types.ProtectedOpenRequest{
		Symbol:        decision.Symbol,
		NotionalUSD:   positionSize,
		Leverage:      decision.Leverage,
		IsCrossMargin: at.config.IsCrossMargin,
		StopLoss:      decision.StopLoss,
		TakeProfit:    decision.TakeProfit,
		SlipRatio:     marketOrderSlipRatio,
		OrderText:     types.OrderTextAITrader,
		// 提交前按最坏成交价复核「到止损价的亏损 ≤ 本金 2%」（D34）：决策校验用的是取数时刻的收盘价
		Principal:      principal,
		MaxLossPercent: kernel.MaxLossPercentOfPrincipal,
	}
	at.beginProtectionMutation(decision.Symbol, strings.ToLower(side))
	defer at.endProtectionMutation(decision.Symbol, strings.ToLower(side))
	var result types.ProtectedOpenResult
	if err := at.ensureRunningBeforeOrder(); err != nil {
		return err
	}
	result, err = at.dispatchProtectedOpen(opener, req, side, decision)
	if err != nil {
		return err
	}

	// 成交即登记归属：Gate 的持仓记录要等 OrderSync 落库，这段时间模型仍必须看得到、管得了这个仓位
	at.markSelfOpened(decision.Symbol, strings.ToLower(side))
	// Disarm numeric watchpoints on this symbol now that a position is open (preserve thesis until close).
	if at.store != nil {
		if err := at.store.TraderMemory().ClearWatchpoint(at.id, decision.Symbol); err != nil {
			at.logWarnf("⚠️ Failed to clear watchpoint after open (%s): %v", decision.Symbol, err)
		}
	}

	actionRecord.OrderID, err = strconv.ParseInt(result.OrderID, 10, 64)
	if err != nil {
		return fmt.Errorf("protected open returned non-numeric order id %q: %w", result.OrderID, err)
	}
	actionRecord.Quantity = result.Quantity
	actionRecord.Price = result.FillPrice
	// 记录实际生效的（对齐后的）保护价，而不是模型原始值：它们可能差一个价格步长
	if result.StopLoss > 0 {
		actionRecord.StopLoss = result.StopLoss
	}
	if result.TakeProfit > 0 {
		actionRecord.TakeProfit = result.TakeProfit
	}

	logger.Infof("  ✓ Position opened with attached TP/SL, order ID: %s, contracts: %s, notional: %.4f",
		result.OrderID, result.Contracts, result.Notional)

	// Record order to database and poll for confirmation
	orderResult := map[string]interface{}{"orderId": result.OrderID}
	at.recordAndConfirmOrder(orderResult, decision.Symbol, "open_"+strings.ToLower(side), result.Quantity, result.FillPrice, decision.Leverage, 0)

	// Record position opening time（循环侧的 key 用 GetPositions 的小写方向，保持一致）
	posKey := positionCacheKey(decision.Symbol, side)
	at.setPositionFirstSeen(posKey, time.Now().UnixMilli())

	// 保护不变量：成交后核对保护单存在；缺失立即平仓并报错
	if err := opener.VerifyOrderProtection(decision.Symbol, result.OrderID); err != nil {
		logger.Infof("  🚨 %v", err)
		normalizedSide := strings.ToLower(side)
		_, _, closeErr := at.dispatchTraderActionWithIntent(
			store.IntentAuthProtection, store.IntentCauseProtectionReplacement,
			"emergency_close_"+normalizedSide, decision.Symbol, normalizedSide,
			func(context.Context, *store.ExecutionIntent) (any, error) {
				if normalizedSide == "short" {
					return at.trader.CloseShort(decision.Symbol, 0)
				}
				return at.trader.CloseLong(decision.Symbol, 0)
			},
		)
		if closeErr != nil {
			// 两条信息都必须保留：核对为什么失败、平仓为什么失败（仓位此刻仍无保护留在交易所）
			return fmt.Errorf("opened without protection (%v) and emergency close FAILED: %w", err, closeErr)
		}
		at.ClearPeakPnLCache(decision.Symbol, strings.ToLower(side))
		return fmt.Errorf("opened without protection, closed immediately: %w", err)
	}

	return nil
}

// dispatchProtectedOpen sends one protected open through the durable execution
// intent. The adapter is called at most once per (account, action) key. A
// timeout leaves the intent pending verification and never blind-closes the
// position that happens to be visible afterwards.
func (at *AutoTrader) dispatchProtectedOpen(opener types.ProtectedOpener, req types.ProtectedOpenRequest, side string, decision *kernel.Decision) (types.ProtectedOpenResult, error) {
	var result types.ProtectedOpenResult
	send := func(_ context.Context, _ *store.ExecutionIntent) (DispatchSendResult, error) {
		var err error
		if side == "SHORT" {
			result, err = opener.OpenShortProtected(req)
		} else {
			result, err = opener.OpenLongProtected(req)
		}
		if err != nil {
			return DispatchSendResult{ExchangeOrderID: result.OrderID, UnknownOutcome: isUnknownProtectionOutcome(err)}, err
		}
		return DispatchSendResult{ExchangeOrderID: result.OrderID, Accepted: true}, nil
	}

	accountKey := at.AccountKey()
	if at.store == nil || accountKey == "" {
		return result, fmt.Errorf("%w: protected open %s %s refused: no store or account key can prove an execution grant",
			store.ErrExecutionStale, decision.Symbol, side)
	}
	refuse := func(reason string) (types.ProtectedOpenResult, error) {
		_ = at.store.AccountExecution().Audit(accountKey, at.userID, at.id, 0,
			store.AccountAuditWriteRejected, "open_"+strings.ToLower(side), reason)
		return result, fmt.Errorf("%w: protected open %s %s refused: %s",
			store.ErrExecutionStale, decision.Symbol, side, reason)
	}
	grant, err := at.store.AccountExecution().Get(accountKey)
	if err != nil {
		return refuse(fmt.Sprintf("account execution grant lookup failed: %v", err))
	}
	if grant == nil {
		return refuse("account has no execution grant")
	}
	planner, ok := opener.(types.ProtectedOpenPlanner)
	if !ok {
		return refuse("exchange adapter cannot size a base-asset quantity for the execution intent")
	}
	plan, err := planner.PlanProtectedOpen(req, side)
	if err != nil {
		return result, err
	}
	if strings.TrimSpace(plan.Contracts) == "" || plan.Quantity <= 0 {
		return result, fmt.Errorf("protected open %s %s plan has no positive base-asset quantity",
			decision.Symbol, side)
	}
	req.PlannedContracts = plan.Contracts
	req.PlannedQuantity = plan.Quantity
	actionID := fmt.Sprintf("run%d:cycle%d:%s:%s:%s", at.RunBatchID(), at.cycleNumber, "open", decision.Symbol, side)
	outcome, err := DefaultExecutionCoordinator().Dispatch(context.Background(), IntentDispatchRequest{
		Store:             at.store,
		AccountKey:        at.AccountKey(),
		ActionID:          actionID,
		Cause:             store.IntentCauseAutoDecision,
		UserID:            at.userID,
		TraderID:          at.id,
		RunID:             at.RunBatchID(),
		Epoch:             grant.Epoch,
		StrategyVersion:   at.AdoptedStrategy().Version,
		ModelRevision:     at.ModelRevision(),
		Symbol:            decision.Symbol,
		Side:              side,
		Action:            "open_" + strings.ToLower(side),
		AuthorizationMode: store.IntentAuthAutonomous,
		Quantity:          plan.Quantity,
		RiskBounded:       true,
		RiskReserved:      req.NotionalUSD,
		ExpectedPosition:  decision.Symbol + "/" + side,
	}, send)
	if err != nil {
		if errors.Is(err, store.ErrIntentPendingVerification) {
			intentID := ""
			if outcome.Intent != nil {
				intentID = outcome.Intent.ID
			}
			return result, at.reconcileUnknownOpenOutcome(decision.Symbol, side, err, intentID)
		}
		return result, err
	}
	return result, nil
}

// dispatchTraderAction runs one outbound normal-trading action through the
// durable execution intent boundary (AC-15). The adapter is called at most
// once per (account, action) key, and the send edge re-checks the account
// epoch and the position lifecycle revision observed by the cycle.
func (at *AutoTrader) dispatchTraderAction(action, symbol, side string, send func(context.Context) (any, error)) (any, error) {
	result, _, err := at.dispatchTraderActionWithIntent(
		store.IntentAuthAutonomous, store.IntentCauseAutoDecision, action, symbol, side,
		func(ctx context.Context, _ *store.ExecutionIntent) (any, error) { return send(ctx) },
	)
	return result, err
}

func (at *AutoTrader) dispatchTraderActionWithIntent(
	authorizationMode, cause, action, symbol, side string,
	send func(context.Context, *store.ExecutionIntent) (any, error),
) (any, IntentDispatchOutcome, error) {
	if at == nil || at.store == nil {
		return nil, IntentDispatchOutcome{}, fmt.Errorf("%w: %s %s refused: no durable store can prove execution authority",
			store.ErrExecutionStale, action, symbol)
	}
	accountKey := at.AccountKey()
	if accountKey == "" {
		return nil, IntentDispatchOutcome{}, fmt.Errorf("%w: %s %s refused: no account key can prove an execution grant",
			store.ErrExecutionStale, action, symbol)
	}
	var epoch int64
	grant, err := at.store.AccountExecution().Get(accountKey)
	if err != nil && authorizationMode == store.IntentAuthAutonomous {
		return nil, IntentDispatchOutcome{}, err
	}
	if authorizationMode == store.IntentAuthAutonomous {
		if grant == nil {
			_ = at.store.AccountExecution().Audit(accountKey, at.userID, at.id, 0,
				store.AccountAuditWriteRejected, action, "account has no execution grant")
			return nil, IntentDispatchOutcome{}, fmt.Errorf("%w: %s %s refused: account has no execution grant",
				store.ErrExecutionStale, action, symbol)
		}
		epoch = grant.Epoch
	} else if grant != nil {
		epoch = grant.Epoch
	}
	lifecycleID, lifecycleRevision := at.intentLifecycle(symbol, side)
	_, ref, revision := at.cycleEvidence()
	version := ref.Version
	if version == 0 {
		version = at.AdoptedStrategy().Version
	}
	actionID := fmt.Sprintf("run%d:cycle%d:%s:%s:%s", at.RunBatchID(), at.cycleNumber, action, symbol, side)
	var result any
	outcome, err := DefaultExecutionCoordinator().Dispatch(context.Background(), IntentDispatchRequest{
		Store: at.store, AccountKey: accountKey, ActionID: actionID, Cause: cause,
		UserID: at.userID, TraderID: at.id, RunID: at.RunBatchID(), Epoch: epoch,
		StrategyVersion: version, ModelRevision: revision,
		Symbol: symbol, Side: side, Action: action,
		LifecycleID: lifecycleID, LifecycleRevision: lifecycleRevision,
		AuthorizationMode: authorizationMode, RiskBounded: true,
		ExpectedPosition: symbol + "/" + side,
	}, func(ctx context.Context, intent *store.ExecutionIntent) (DispatchSendResult, error) {
		var sendErr error
		result, sendErr = send(ctx, intent)
		if sendErr != nil {
			return DispatchSendResult{
				ExchangeOrderID: intentResultOrderID(result),
				UnknownOutcome:  isUnknownProtectionOutcome(sendErr),
			}, sendErr
		}
		return DispatchSendResult{ExchangeOrderID: intentResultOrderID(result), Accepted: true}, nil
	})
	if err != nil {
		return result, outcome, err
	}
	return result, outcome, nil
}

func intentResultOrderID(result any) string {
	switch value := result.(type) {
	case map[string]interface{}:
		switch id := value["orderId"].(type) {
		case string:
			return id
		case int64:
			return strconv.FormatInt(id, 10)
		case int:
			return strconv.Itoa(id)
		case float64:
			return strconv.FormatFloat(id, 'f', -1, 64)
		}
	case types.ProtectionUpdateResult:
		if value.EffectiveOrderID != "" {
			return value.EffectiveOrderID
		}
		return value.OrderID
	case types.PartialCloseResult:
		return value.OrderID
	case types.TrailingStopResult:
		return value.OrderID
	case []string:
		if len(value) > 0 {
			return value[0]
		}
	}
	return ""
}

func (at *AutoTrader) intentLifecycle(symbol, side string) (string, int64) {
	key := ownPositionKey(symbol, side)
	at.lifecycleRefsMu.RLock()
	ref, ok := at.lifecycleRefs[key]
	at.lifecycleRefsMu.RUnlock()
	if ok && ref.ID != "" {
		return ref.ID, ref.Revision
	}
	if at != nil && at.store != nil && at.AccountKey() != "" {
		if lifecycle, err := at.store.PositionManagement().OpenLifecycleByKey(at.AccountKey(), symbol, side); err == nil && lifecycle != nil {
			return lifecycle.ID, lifecycle.Revision
		}
	}
	return "", 0
}

// recordOrderID 把适配器返回的订单 ID 落库。适配器以字符串返回（Gate 十进制字符串），
// 旧代码的 .(int64) 类型断言对 gate 恒失败、平仓订单 ID 从未落库，这里统一修复
func recordOrderID(actionRecord *store.DecisionAction, orderResult map[string]interface{}) {
	raw, ok := orderResult["orderId"]
	if !ok {
		return
	}
	switch v := raw.(type) {
	case int64:
		actionRecord.OrderID = v
		actionRecord.OrderIDString = strconv.FormatInt(v, 10)
	case string:
		actionRecord.OrderIDString = v
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			actionRecord.OrderID = id
		}
	}
}

// executeOpenLongWithRecord executes open long position and records detailed information
func (at *AutoTrader) executeOpenLongWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction) error {
	return at.executeProtectedOpen(decision, actionRecord, "LONG")
}

// executeOpenShortWithRecord executes open short position and records detailed information
func (at *AutoTrader) executeOpenShortWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction) error {
	return at.executeProtectedOpen(decision, actionRecord, "SHORT")
}

// executeCloseLongWithRecord executes close long position and records detailed information
func (at *AutoTrader) executeCloseLongWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction) error {
	logger.Infof("  🔄 Close long: %s", decision.Symbol)

	// 方向与归属断言（D40）：不是本 trader 开出的持仓不平
	if _, err := at.requireOwnOpenPosition(decision.Symbol, "long"); err != nil {
		return err
	}

	// Get current price（适配器自己的最新价，D26）
	price, err := at.trader.GetMarketPrice(decision.Symbol)
	if err != nil {
		return fmt.Errorf("failed to get market price for %s: %w", decision.Symbol, err)
	}
	actionRecord.Price = price

	// Normalize symbol for database lookup
	normalizedSymbol := market.Normalize(decision.Symbol)

	// Get entry price and quantity - prioritize local database for accurate quantity
	var entryPrice float64
	var quantity float64

	// First try to get from local database (more accurate for quantity)
	if at.store != nil {
		if openPos, err := at.store.Position().GetOpenPositionBySymbol(at.id, normalizedSymbol, "LONG"); err == nil && openPos != nil {
			quantity = openPos.Quantity
			entryPrice = openPos.EntryPrice
			logger.Infof("  📊 Using local position data: qty=%.8f, entry=%.2f", quantity, entryPrice)
		}
	}

	// Fallback to exchange API if local data not found
	if quantity == 0 {
		positions, err := at.trader.GetPositions()
		if err == nil {
			for _, pos := range positions {
				if pos["symbol"] == decision.Symbol && pos["side"] == "long" {
					if ep, ok := pos["entryPrice"].(float64); ok {
						entryPrice = ep
					}
					if amt, ok := pos["positionAmt"].(float64); ok && amt > 0 {
						quantity = amt
					}
					break
				}
			}
		}
		logger.Infof("  📊 Using exchange position data: qty=%.8f, entry=%.2f", quantity, entryPrice)
	}

	// A5-09: a stop landing after the decision was produced must discard it
	// before the order reaches the exchange.
	if err := at.ensureRunningBeforeOrder(); err != nil {
		return err
	}

	// Close position through the durable execution intent boundary (AC-15).
	orderAny, err := at.dispatchTraderAction("close_long", decision.Symbol, "long", func(context.Context) (any, error) {
		return at.trader.CloseLong(decision.Symbol, 0) // 0 = close all
	})
	if err != nil {
		return fmt.Errorf("failed to close long position for %s: %w", decision.Symbol, err)
	}
	order, _ := orderAny.(map[string]interface{})

	// Record order ID
	recordOrderID(actionRecord, order)

	// Record order to database and poll for confirmation
	at.recordAndConfirmOrder(order, decision.Symbol, "close_long", quantity, price, 0, entryPrice)
	at.ClearPeakPnLCache(decision.Symbol, "long")

	logger.Infof("  ✓ Position closed successfully")
	return nil
}

// executeCloseShortWithRecord executes close short position and records detailed information
func (at *AutoTrader) executeCloseShortWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction) error {
	logger.Infof("  🔄 Close short: %s", decision.Symbol)

	// 方向与归属断言（D40）：不是本 trader 开出的持仓不平
	if _, err := at.requireOwnOpenPosition(decision.Symbol, "short"); err != nil {
		return err
	}

	// Get current price（适配器自己的最新价，D26）
	price, err := at.trader.GetMarketPrice(decision.Symbol)
	if err != nil {
		return fmt.Errorf("failed to get market price for %s: %w", decision.Symbol, err)
	}
	actionRecord.Price = price

	// Normalize symbol for database lookup
	normalizedSymbol := market.Normalize(decision.Symbol)

	// Get entry price and quantity - prioritize local database for accurate quantity
	var entryPrice float64
	var quantity float64

	// First try to get from local database (more accurate for quantity)
	if at.store != nil {
		if openPos, err := at.store.Position().GetOpenPositionBySymbol(at.id, normalizedSymbol, "SHORT"); err == nil && openPos != nil {
			quantity = openPos.Quantity
			entryPrice = openPos.EntryPrice
			logger.Infof("  📊 Using local position data: qty=%.8f, entry=%.2f", quantity, entryPrice)
		}
	}

	// Fallback to exchange API if local data not found
	if quantity == 0 {
		positions, err := at.trader.GetPositions()
		if err == nil {
			for _, pos := range positions {
				if pos["symbol"] == decision.Symbol && pos["side"] == "short" {
					if ep, ok := pos["entryPrice"].(float64); ok {
						entryPrice = ep
					}
					if amt, ok := pos["positionAmt"].(float64); ok {
						quantity = -amt // positionAmt is negative for short
					}
					break
				}
			}
		}
		logger.Infof("  📊 Using exchange position data: qty=%.8f, entry=%.2f", quantity, entryPrice)
	}

	// A5-09: discard a close decision if the trader was stopped in flight.
	if err := at.ensureRunningBeforeOrder(); err != nil {
		return err
	}

	// Close position through the durable execution intent boundary (AC-15).
	orderAny, err := at.dispatchTraderAction("close_short", decision.Symbol, "short", func(context.Context) (any, error) {
		return at.trader.CloseShort(decision.Symbol, 0) // 0 = close all
	})
	if err != nil {
		return fmt.Errorf("failed to close short position for %s: %w", decision.Symbol, err)
	}
	order, _ := orderAny.(map[string]interface{})

	// Record order ID
	recordOrderID(actionRecord, order)

	// Record order to database and poll for confirmation
	at.recordAndConfirmOrder(order, decision.Symbol, "close_short", quantity, price, 0, entryPrice)
	at.ClearPeakPnLCache(decision.Symbol, "short")

	logger.Infof("  ✓ Position closed successfully")
	return nil
}

// executePartialCloseWithRecord 按模型给出的比例平掉部分持仓。张数换算与
// reduce-only 市价单由适配器完成；适配器未实现精确分批能力时在发单前拒绝。
func (at *AutoTrader) executePartialCloseWithRecord(decision *kernel.Decision, actionRecord *store.DecisionAction, side string) error {
	logger.Infof("  ✂️ Partial close %s: %s %.1f%%", strings.ToLower(side), decision.Symbol, decision.ClosePercent)

	closer, err := at.partialCloser()
	if err != nil {
		return err
	}

	// 方向与归属断言（D40）：不是本 trader 开出的持仓不分批平
	if _, err := at.requireOwnOpenPosition(decision.Symbol, strings.ToLower(side)); err != nil {
		return err
	}

	// A5-09: discard a partial-close decision if the trader was stopped in flight.
	if err := at.ensureRunningBeforeOrder(); err != nil {
		return err
	}
	resultAny, err := at.dispatchTraderAction("close_"+strings.ToLower(side)+"_partial", decision.Symbol, strings.ToLower(side), func(context.Context) (any, error) {
		return closer.ClosePartial(types.PartialCloseRequest{
			Symbol:  decision.Symbol,
			Side:    side,
			Percent: decision.ClosePercent,
		})
	})
	if err != nil {
		return fmt.Errorf("failed to partially close %s position for %s: %w", strings.ToLower(side), decision.Symbol, err)
	}
	result, _ := resultAny.(types.PartialCloseResult)

	recordOrderID(actionRecord, map[string]interface{}{"orderId": result.OrderID})
	actionRecord.Quantity = result.Quantity
	actionRecord.Price = result.FillPrice

	// Gate 的成交由 OrderSync → PositionBuilder 按实际成交数量缩减仓位；其余实现
	// PartialCloser 的适配器按 close_<side> 记账，数量为本次平掉的部分。
	at.recordAndConfirmOrder(map[string]interface{}{"orderId": result.OrderID}, decision.Symbol,
		"close_"+strings.ToLower(side), result.Quantity, result.FillPrice, 0, 0)

	logger.Infof("  ✓ Partially closed %s %s: contracts=%s remaining=%s fillPrice=%.6g",
		strings.ToLower(side), decision.Symbol, result.Contracts, result.Remaining, result.FillPrice)
	return nil
}

// isUnknownProtectionOutcome 判断保护写操作的结果是否属于“状态待确认”：
// 传输中断、超时、连接重置等无法从响应判定成败的情况。显式业务拒绝不算未知。
func isUnknownProtectionOutcome(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{
		"timeout", "deadline exceeded", "connection reset", "broken pipe",
		"unexpected eof", "i/o timeout", "temporary failure", "connection refused",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}
