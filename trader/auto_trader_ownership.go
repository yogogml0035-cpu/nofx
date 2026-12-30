package trader

// 仓位归属（计划文档 D40）：不是本 trader 开出的持仓对模型不可见、不管理、不平仓，
// 也不因此拒绝 trader 启动。归属判定见 auto_trader_risk.go 的 isOwnPosition；这里维护
// 「本进程刚开出、OrderSync 还没把持仓落到 DB」这段时间的归属（Gate 的持仓记录由 OrderSync
// → PositionBuilder 落库，决策路径不直接写持仓）。仓位从交易所消失后记录即清掉。

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"nofx/kernel"
	"nofx/logger"
	"nofx/store"
	"nofx/trader/types"
)

// ownPositionKey 归属记录的键：归一化交易对 + 小写方向（交易所原生符号与模型写法得到同一个键）
func ownPositionKey(symbol, side string) string {
	return positionSymbolKey(symbol) + "_" + strings.ToLower(side)
}

// markSelfOpened 在开仓成交后登记仓位归属，直到 DB 里有它的 OPEN 记录或仓位消失
func (at *AutoTrader) markSelfOpened(symbol, side string) {
	key := ownPositionKey(symbol, side)
	at.selfOpenedMutex.Lock()
	if at.selfOpenedPositions == nil {
		at.selfOpenedPositions = make(map[string]bool)
	}
	at.selfOpenedPositions[key] = true
	at.selfOpenedMutex.Unlock()
}

// isSelfOpened 仓位是否由本进程刚开出
func (at *AutoTrader) isSelfOpened(symbol, side string) bool {
	key := ownPositionKey(symbol, side)
	at.selfOpenedMutex.RLock()
	defer at.selfOpenedMutex.RUnlock()
	return at.selfOpenedPositions[key]
}

// forgetClosedSelfOpened 清掉交易所里已经不存在的自开仓位记录；stillOpen 用归一化键判断仓位是否还在
func (at *AutoTrader) forgetClosedSelfOpened(stillOpen func(ownPositionKey string) bool) {
	at.selfOpenedMutex.Lock()
	for key := range at.selfOpenedPositions {
		if !stillOpen(key) {
			delete(at.selfOpenedPositions, key)
		}
	}
	at.selfOpenedMutex.Unlock()
}

// requireOwnOpenPosition 按决策标的找到交易所持仓，校验方向与归属（D40），返回交易所的符号。
// wantSide 是交易所返回的小写方向（long / short）。
func (at *AutoTrader) requireOwnOpenPosition(symbol, wantSide string) (string, error) {
	pos, side, posSymbol, err := at.findOpenPosition(symbol)
	if err != nil {
		return "", err
	}
	if side != wantSide {
		return "", fmt.Errorf("%s has a %s position, not %s; refusing to touch it", symbol, side, wantSide)
	}
	if err := at.requireLifecycleCurrent(posSymbol, side, pos); err != nil {
		return "", err
	}
	if err := at.requireOwnPosition(posSymbol, side); err != nil {
		return "", err
	}
	return posSymbol, nil
}

// requireOwnPosition 执行平仓、分批平仓、改保护前的归属断言：不是本 trader 开出的持仓不碰（D40）。
// side 是交易所返回的小写方向。
func (at *AutoTrader) requireOwnPosition(symbol, side string) error {
	if at.isOwnPosition(symbol, side) {
		return nil
	}
	return fmt.Errorf("%s %s position was not opened by this trader; refusing to touch it (D40)", strings.ToUpper(side), symbol)
}

// findOpenPositionOwned 按决策标的找到交易所持仓并校验归属（D40），返回交易所的符号与小写方向。
// 用于动作本身不带方向的情况（修改止损止盈）。
func (at *AutoTrader) findOpenPositionOwned(symbol string) (string, string, error) {
	pos, side, posSymbol, err := at.findOpenPosition(symbol)
	if err != nil {
		return "", "", err
	}
	if err := at.requireLifecycleCurrent(posSymbol, side, pos); err != nil {
		return "", "", err
	}
	if err := at.requireOwnPosition(posSymbol, side); err != nil {
		return "", "", err
	}
	return posSymbol, side, nil
}

// isMissingStopLossStatus reports whether an evaluated protection snapshot confirms
// the position has no valid stop loss (tp_only or missing), excluding unreadable/not_captured.
func isMissingStopLossStatus(status string) bool {
	return status == string(types.ProtectionStatusTPOnly) || status == string(types.ProtectionStatusMissing)
}

// enforceProtectionInvariant 保护不变量的每轮兜底：本 trader 的持仓在交易所上确认没有止损
// （状态为 tp_only 或 missing）→ 立即市价全平。保护丢失可能来自用户在交易所手动撤单、
// 止损触发后市价单没有成交完，或同账户的其他操作撤掉了条件单。
//
// 只处理已成功回读且确认缺少止损的仓位：unreadable / not_captured 不得据此平仓；
// sl_only 仅缺止盈时只告警不平仓。平仓前再读一次，第二次读到了止损或读失败就不平。
// 平仓失败不中止本轮，但本轮禁止开仓（openBlockReason）。
func (at *AutoTrader) enforceProtectionInvariant(positions []kernel.PositionInfo) (remaining []kernel.PositionInfo, closed int, failures []error) {
	manager, hasManager := at.trader.(types.ProtectiveOrderManager)
	remaining = make([]kernel.PositionInfo, 0, len(positions))
	for _, position := range positions {
		// AC-09: an unreadable protection is marked unknown, alerted and
		// re-checked next cycle. It is never closed on a timeout or a failed read.
		if position.ProtectionStatus == string(types.ProtectionStatusUnreadable) ||
			position.ProtectionStatus == string(types.ProtectionStatusNotCaptured) {
			logger.Errorf("🚨 [%s] %s %s protection status is %s (%s); marking it unknown and re-checking next cycle",
				at.name, strings.ToUpper(position.Side), position.Symbol, position.ProtectionStatus, position.ProtectionUnavailableReason)
			failures = append(failures, fmt.Errorf("%s %s protection could not be read (%s); not closing it, re-checking next cycle",
				strings.ToUpper(position.Side), position.Symbol, position.ProtectionUnavailableReason))
			remaining = append(remaining, position)
			continue
		}
		if !isMissingStopLossStatus(position.ProtectionStatus) || position.StopLoss > 0 || at.isProtectionMutationInFlight(position.Symbol, position.Side) {
			remaining = append(remaining, position)
			continue
		}
		confirmed := true
		if hasManager {
			confirmed = false
			if protection, err := manager.PositionProtection(position.Symbol, position.Side); err == nil {
				status := protection.Status
				if status == "" {
					status = types.EvaluateProtectionStatus(protection.StopLoss > 0, protection.TakeProfit > 0)
				}
				confirmed = isMissingStopLossStatus(string(status)) && protection.StopLoss <= 0
			}
		}
		if !confirmed {
			logger.Warnf("⚠️ [%s] %s %s looked unprotected but the second read did not confirm it; leaving it to the model",
				at.name, strings.ToUpper(position.Side), position.Symbol)
			remaining = append(remaining, position)
			continue
		}
		logger.Errorf("🚨 [%s] %s %s has no stop loss on the exchange (take profit %v); closing it immediately (protection invariant)",
			at.name, strings.ToUpper(position.Side), position.Symbol, position.TakeProfit)
		if err := at.emergencyClosePosition(position.Symbol, position.Side); err != nil {
			if errors.Is(err, types.ErrPositionNotFound) {
				// 两次读数之间仓位已被止损/止盈单平掉：问题已解决
				logger.Infof("  ✅ [%s] %s %s was already closed on the exchange", at.name, strings.ToUpper(position.Side), position.Symbol)
				at.ClearPeakPnLCache(position.Symbol, position.Side)
				closed++
				continue
			}
			logger.Errorf("🚨 [%s] %s", at.name, err)
			failures = append(failures, fmt.Errorf("%s %s lost its stop loss and the emergency close FAILED: %w",
				strings.ToUpper(position.Side), position.Symbol, err))
			remaining = append(remaining, position)
			continue
		}
		at.ClearPeakPnLCache(position.Symbol, position.Side)
		closed++
	}
	return remaining, closed, failures
}

// noteRejectedDecisions 记录连续出现被拒决策的轮数：模型每轮都输出违规决策时，只靠 Warn 日志看不出来
// （有任意一条通过就算本轮成功），连续 3 轮升格为 Error。
func (at *AutoTrader) noteRejectedDecisions(rejected []kernel.RejectedDecision) {
	if len(rejected) == 0 {
		at.consecutiveRejectedRounds = 0
		return
	}
	at.consecutiveRejectedRounds++
	if at.consecutiveRejectedRounds >= 3 {
		actions := make([]string, 0, len(rejected))
		for _, r := range rejected {
			actions = append(actions, fmt.Sprintf("#%d %s %s: %s", r.Index, r.Action, r.Symbol, r.Reason))
		}
		logger.Errorf("🚨 [%s] Decisions rejected for %d consecutive rounds; the latest: %s",
			at.name, at.consecutiveRejectedRounds, strings.Join(actions, " | "))
	}
}

// reconcileUnknownOpenOutcome handles an open whose send outcome is unknown.
// It queries the real orders and positions first, never resends, and never
// closes a position it cannot prove came from this request: a same-side
// same-size position is not proof (A8a/A8c). The intent stays pending
// verification for recovery (ticket 31). An opposite-side position is marked
// as an independent lifecycle so no later decision treats it as this request.
func (at *AutoTrader) reconcileUnknownOpenOutcome(symbol, side string, openErr error, intentID string) error {
	if at.store != nil && intentID != "" {
		_ = at.store.ExecutionIntent().MarkPendingVerification(intentID, "", openErr.Error())
	}
	refresher, canRefresh := at.trader.(interface{ ClearPositionsCache() })
	if canRefresh {
		refresher.ClearPositionsCache()
	}
	positions, err := at.trader.GetPositions()
	if err != nil {
		return fmt.Errorf("protected open failed (%w) and the position readback failed (%v); nothing was closed", openErr, err)
	}
	openOrders, ordersErr := at.trader.GetOpenOrders(symbol)
	key := positionSymbolKey(symbol)
	base := positionSymbolBaseKey(symbol)
	for _, pos := range positions {
		posSymbol, _ := pos["symbol"].(string)
		posSide, _ := pos["side"].(string)
		if posSymbol != symbol && (key == "" || positionSymbolKey(posSymbol) != key) &&
			(base == "" || positionSymbolBaseKey(posSymbol) != base) {
			continue
		}
		quantity, _ := pos["positionAmt"].(float64)
		if quantity < 0 {
			quantity = -quantity
		}
		if at.store != nil && at.AccountKey() != "" && quantity > 0 {
			now := time.Now().UTC().UnixMilli()
			entry, _ := pos["entryPrice"].(float64)
			mark, markTime := positionMark(pos, now)
			if _, obsErr := at.store.PositionManagement().ObservePosition(
				at.AccountKey(), posSymbol, posSide, quantity, entry, mark, markTime,
				store.LifecycleOriginExternal, 0, now); obsErr != nil {
				at.logWarnf("⚠️ Could not mark the independent %s %s position: %v", posSide, posSymbol, obsErr)
			}
		}
		orders := 0
		if ordersErr == nil {
			orders = len(openOrders)
		}
		protection := "unknown"
		if manager, ok := at.trader.(types.ProtectiveOrderManager); ok {
			if snapshot, protErr := manager.PositionProtection(posSymbol, posSide); protErr == nil {
				protection = string(snapshot.Status)
			}
		}
		logger.Warnf("⚠️ [%s] protected open failed and %s %s now has a position; it was not proven to come from this request and was not closed (pending verification, %d open orders)",
			at.name, posSide, posSymbol, orders)
		return fmt.Errorf("protected open failed (%w); readback found %s %s with %d open orders; it was not proven to come from this request and was not closed (protection=%s, pending verification)",
			openErr, posSide, posSymbol, orders, protection)
	}
	return fmt.Errorf("protected open failed (%w); no position was found on readback, the request stays pending verification", openErr)
}

// reconcileOpenPositionRecords 把本地 OPEN 持仓记录与交易所对账（D40/F63）。
// 停机期间被平掉的仓位，如果平仓成交落在同步窗口之外（停机超过 24 小时，或 24 小时内成交超过 100 笔），
// 记录会永久残留；之后同合约同向再出现一个不是本 trader 开出的仓位时，旧记录会把它「收养」成自己的，
// 模型能看到它，每轮保护兜底还可能把它市价平掉。因此每次成功读到持仓后：
//   - 交易所上已经没有这个仓位 → 关闭记录；
//   - 仓位在、但入场价与记录显著不符（被别人的加减仓摊平过）→ 视为不可归属，关闭记录（宁可不管，不可误平）；
//   - 仓位在、入场价一致、只有数量不同（错过了部分平仓成交）→ 把记录数量对齐到交易所读数。
//
// 只在持仓读取成功时执行；读取失败不会删除任何记录。
func (at *AutoTrader) reconcileOpenPositionRecords(exchangePositions []map[string]interface{}) {
	if at.store == nil {
		return
	}
	type livePosition struct {
		quantity float64
		entry    float64
	}
	live := make(map[string]livePosition, len(exchangePositions))
	for _, pos := range exchangePositions {
		symbol, _ := pos["symbol"].(string)
		side, _ := pos["side"].(string)
		quantity, _ := pos["positionAmt"].(float64)
		if quantity < 0 {
			quantity = -quantity
		}
		if quantity == 0 {
			continue
		}
		entry, _ := pos["entryPrice"].(float64)
		live[ownPositionKey(symbol, side)] = livePosition{quantity: quantity, entry: entry}
	}
	records, err := at.store.Position().GetOpenPositions(at.id)
	if err != nil {
		at.logWarnf("⚠️ Position reconciliation skipped: %v", err)
		return
	}
	for _, record := range records {
		key := ownPositionKey(record.Symbol, record.Side)
		current, exists := live[key]
		if !exists {
			at.logWarnf("🧹 %s: closing stale OPEN record %s %s (%s): no such position on the exchange",
				at.name, record.Side, record.Symbol, record.CloseReason)
			if err := at.store.Position().ReconcileClose(record.ID, store.ReconciledPositionGone); err != nil {
				at.logWarnf("⚠️ Failed to close stale record %d: %v", record.ID, err)
			}
			continue
		}
		if !entryPricesMatch(record.EntryPrice, current.entry) {
			at.logWarnf("🧹 %s: closing OPEN record %s %s: entry price %.10g does not match the exchange position %.10g; treating it as not this trader's",
				at.name, record.Side, record.Symbol, record.EntryPrice, current.entry)
			if err := at.store.Position().ReconcileClose(record.ID, store.ReconciledEntryMismatch); err != nil {
				at.logWarnf("⚠️ Failed to close mismatched record %d: %v", record.ID, err)
			}
			continue
		}
		if !quantitiesMatch(record.Quantity, current.quantity) {
			at.logWarnf("🧹 %s: aligning OPEN record %s %s quantity %.10g -> %.10g with the exchange",
				at.name, record.Side, record.Symbol, record.Quantity, current.quantity)
			if err := at.store.Position().SyncPositionSnapshot(record.ID, current.quantity, current.entry); err != nil {
				at.logWarnf("⚠️ Failed to align record %d: %v", record.ID, err)
			}
		}
	}
}

// entryPricesMatch 交易所入场价与记录入场价是否可视为同一个仓位（0.5% 容差，覆盖各交易所的舍入）
func entryPricesMatch(record, exchange float64) bool {
	if record <= 0 || exchange <= 0 {
		return false
	}
	diff := record - exchange
	if diff < 0 {
		diff = -diff
	}
	return diff <= exchange*0.005
}

// quantitiesMatch 记录数量与交易所数量是否一致（0.5% 容差）
func quantitiesMatch(record, exchange float64) bool {
	diff := record - exchange
	if diff < 0 {
		diff = -diff
	}
	return diff <= exchange*0.005
}
