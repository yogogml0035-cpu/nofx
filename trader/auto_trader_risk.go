package trader

import (
	"context"
	"fmt"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"strings"
	"time"
)

// startDrawdownMonitor starts drawdown monitoring. stop is the run's own
// channel (captured by Run); reading AutoTrader.stopMonitorCh from the
// goroutine would race with a concurrent restart (N1).
func (at *AutoTrader) startDrawdownMonitor(stop <-chan struct{}) {
	at.monitorWg.Add(1)
	go func() {
		defer at.monitorWg.Done()

		ticker := time.NewTicker(1 * time.Minute) // Check every minute
		defer ticker.Stop()

		logger.Info("📊 Started position drawdown monitoring (check every minute)")

		for {
			select {
			case <-ticker.C:
				at.checkPositionDrawdown()
			case <-stop:
				logger.Info("⏹ Stopped position drawdown monitoring")
				return
			}
		}
	}()
}

// checkPositionDrawdown checks position drawdown situation
func (at *AutoTrader) checkPositionDrawdown() {
	// Get current positions
	positions, err := at.trader.GetPositions()
	if err != nil {
		logger.Infof("❌ Drawdown monitoring: failed to get positions: %v", err)
		return
	}

	for _, pos := range positions {
		symbol := pos["symbol"].(string)
		side := pos["side"].(string)

		// 只处理本 trader 开出的仓位（计划文档 D40）：不是本 trader 开出的持仓直接无视——
		// 不管理、不平仓、不更新峰值缓存，也不因此拒绝 trader 启动
		if !at.isOwnPosition(symbol, side) {
			continue
		}

		entryPrice := pos["entryPrice"].(float64)
		markPrice := pos["markPrice"].(float64)
		quantity := pos["positionAmt"].(float64)
		if quantity < 0 {
			quantity = -quantity // Short position quantity is negative, convert to positive
		}

		// Guard: skip if entry price is zero (prevents division by zero panic)
		if entryPrice <= 0 {
			logger.Warnf("⚠️ Drawdown monitoring: %s %s has zero entry price, skipping", symbol, side)
			continue
		}

		// Calculate current P&L percentage
		// 杠杆取持仓的实际值（计划文档 F12）：适配层读不到（缺失或 0）时才回落 10 倍
		leverage := 10.0
		if lev, ok := pos["leverage"].(float64); ok && lev > 0 {
			leverage = lev
		}

		var currentPnLPct float64
		if side == "long" {
			currentPnLPct = ((markPrice - entryPrice) / entryPrice) * float64(leverage) * 100
		} else {
			currentPnLPct = ((entryPrice - markPrice) / entryPrice) * float64(leverage) * 100
		}

		// Construct unique position identifier (distinguish long/short)
		posKey := positionCacheKey(symbol, side)

		// Get historical peak profit for this position
		at.peakPnLCacheMutex.RLock()
		peakPnLPct, exists := at.peakPnLCache[posKey]
		at.peakPnLCacheMutex.RUnlock()

		if !exists {
			// If no historical peak record, use current P&L as initial value
			peakPnLPct = currentPnLPct
			at.UpdatePeakPnL(symbol, side, currentPnLPct)
		} else {
			// Update peak cache
			at.UpdatePeakPnL(symbol, side, currentPnLPct)
		}

		// Calculate drawdown (magnitude of decline from peak)
		var drawdownPct float64
		if peakPnLPct > 0 && currentPnLPct < peakPnLPct {
			drawdownPct = ((peakPnLPct - currentPnLPct) / peakPnLPct) * 100
		}

		// Check close position condition: profit > 5% and drawdown >= 40%
		if currentPnLPct > 5.0 && drawdownPct >= 40.0 {
			logger.Infof("🚨 Drawdown close position condition triggered: %s %s | Current profit: %.2f%% | Peak profit: %.2f%% | Drawdown: %.2f%%",
				symbol, side, currentPnLPct, peakPnLPct, drawdownPct)

			// Execute close position
			if err := at.emergencyDrawdownClosePosition(symbol, side); err != nil {
				logger.Errorf("❌ Drawdown close position failed (%s %s): %v", symbol, side, err)
			} else {
				logger.Infof("✅ Drawdown close position succeeded: %s %s", symbol, side)
				// Clear cache for this position after closing
				at.ClearPeakPnLCache(symbol, side)
			}
		} else if currentPnLPct > 5.0 {
			// Record situations close to close position condition (for debugging)
			logger.Infof("📊 Drawdown monitoring: %s %s | Profit: %.2f%% | Peak: %.2f%% | Drawdown: %.2f%%",
				symbol, side, currentPnLPct, peakPnLPct, drawdownPct)
		}
	}
}

// isOwnPosition 判断持仓是否由本 trader 开出（计划文档 D40）：
//   - 网格 trader：网格品种上的持仓是自己的——网格由本 trader 的限价单成交建仓，不写 trader_positions；
//   - AI trader：本地 DB 有 OPEN 持仓记录，跨重启稳定。gate 的持仓记录由 OrderSync 写入
//     （GateTrader.StartOrderSync → store.PositionBuilder.ProcessTrade：market.Normalize 归一化
//     符号、大写 LONG/SHORT、Status OPEN），与下面的查询同源；决策路径的 recordAndConfirmOrder
//     对 gate 提前返回，不落持仓；
//   - 其余（无 store、DB 查询失败、无 OPEN 记录、非网格品种）一律视为不是本 trader 的：全平是
//     高风险动作，归属不了就不处理，宁可漏处理也不误平不可归属的仓位。
func (at *AutoTrader) isOwnPosition(symbol, side string) bool {
	normalized := market.Normalize(symbol)
	nowMs := time.Now().UTC().UnixMilli()
	if at.store != nil {
		// Check lifecycle restriction and explicit manager ownership before
		// grid mode, in-memory selfOpened cache, or trader_positions fallback.
		if key := at.AccountKey(); key != "" {
			openLC, err := at.store.PositionManagement().OpenLifecycleByKey(key, normalized, side)
			if err != nil {
				logger.Warnf("⚠️ Drawdown monitoring: lifecycle ownership check failed for %s %s: %v", symbol, side, err)
				return false
			}
			if openLC != nil {
				if openLC.RestrictionActive(nowMs) {
					return false
				}
				if openLC.ManagerTraderID != "" {
					return openLC.ManagerTraderID == at.id
				}
				managed, mErr := at.store.PositionManagement().ManagedLifecycle(at.id, normalized, side)
				if mErr != nil {
					logger.Warnf("⚠️ Drawdown monitoring: managed lifecycle check failed for %s %s: %v", symbol, side, mErr)
					return false
				}
				if managed != nil {
					return !managed.RestrictionActive(nowMs)
				}
				// Normal autonomous opens have no management period row; only allow
				// in-memory self-opened match when the lifecycle itself is self-origin.
				if openLC.Origin == store.LifecycleOriginSelf {
					return at.isSelfOpened(symbol, side)
				}
				return false
			}
		}
		// 带仓启动或运行中接手（AC-04/AC-05/AC-11）：本交易员持有该生命周期的开放管理期间
		// 即为可管理；仅人工和限时禁动期间不算自己的仓位，但已授权的必要保护不受影响。
		if lifecycle, err := at.store.PositionManagement().ManagedLifecycle(at.id, normalized, side); err != nil {
			logger.Warnf("⚠️ Drawdown monitoring: managed lifecycle check failed for %s %s: %v", symbol, side, err)
			return false
		} else if lifecycle != nil {
			return !lifecycle.RestrictionActive(nowMs)
		}
	}
	if at.IsGridStrategy() &&
		normalized == market.Normalize(at.config.StrategyConfig.GridConfig.Symbol) {
		return true
	}
	if at.isSelfOpened(symbol, side) {
		return true
	}
	if at.store == nil {
		return false
	}
	pos, err := at.store.Position().GetOpenPositionBySymbol(at.id, normalized, strings.ToUpper(side))
	if err != nil {
		logger.Warnf("⚠️ Drawdown monitoring: ownership check failed for %s %s: %v", symbol, side, err)
		return false
	}
	return pos != nil
}

// emergencyClosePosition executes a pre-authorised protection close through
// the durable intent boundary, even if the autonomous grant was revoked.
func (at *AutoTrader) emergencyClosePosition(symbol, side string) error {
	return at.emergencyClosePositionMode(
		symbol, side, store.IntentAuthProtection, store.IntentCauseProtectionReplacement,
		"emergency_close_"+side,
	)
}

// emergencyDrawdownClosePosition is an autonomous strategy action, so it
// requires the live account execution grant at the send edge.
func (at *AutoTrader) emergencyDrawdownClosePosition(symbol, side string) error {
	return at.emergencyClosePositionMode(
		symbol, side, store.IntentAuthAutonomous, store.IntentCauseAutoDecision,
		"drawdown_close_"+side,
	)
}

func (at *AutoTrader) emergencyClosePositionMode(symbol, side, authorizationMode, cause, action string) error {
	var order map[string]interface{}
	_, _, err := at.dispatchTraderActionWithIntent(
		authorizationMode, cause, action, symbol, side,
		func(context.Context, *store.ExecutionIntent) (any, error) {
			var closeErr error
			switch side {
			case "long":
				order, closeErr = at.trader.CloseLong(symbol, 0)
			case "short":
				order, closeErr = at.trader.CloseShort(symbol, 0)
			default:
				return nil, fmt.Errorf("unknown position direction: %s", side)
			}
			return order, closeErr
		},
	)
	if err != nil {
		return err
	}
	switch side {
	case "long":
		logger.Infof("✅ Emergency close long position succeeded, order ID: %v", order["orderId"])
	case "short":
		logger.Infof("✅ Emergency close short position succeeded, order ID: %v", order["orderId"])
	}
	return nil
}

// GetPeakPnLCache gets peak profit cache
func (at *AutoTrader) GetPeakPnLCache() map[string]float64 {
	at.peakPnLCacheMutex.RLock()
	defer at.peakPnLCacheMutex.RUnlock()

	// Return a copy of the cache
	cache := make(map[string]float64)
	for k, v := range at.peakPnLCache {
		cache[k] = v
	}
	return cache
}

// UpdatePeakPnL updates peak profit cache
func (at *AutoTrader) UpdatePeakPnL(symbol, side string, currentPnLPct float64) {
	at.peakPnLCacheMutex.Lock()
	defer at.peakPnLCacheMutex.Unlock()

	posKey := positionCacheKey(symbol, side)
	if peak, exists := at.peakPnLCache[posKey]; exists {
		// Update peak (if long, take larger value; if short, currentPnLPct is negative, also compare)
		if currentPnLPct > peak {
			at.peakPnLCache[posKey] = currentPnLPct
		}
	} else {
		// First time recording
		at.peakPnLCache[posKey] = currentPnLPct
	}
}

// ClearPeakPnLCache clears peak cache for specified position and invalidates active memories for that symbol.
func (at *AutoTrader) ClearPeakPnLCache(symbol, side string) {
	at.peakPnLCacheMutex.Lock()
	side = strings.ToLower(strings.TrimSpace(side))
	delete(at.peakPnLCache, positionCacheKey(symbol, side))
	// 缓存键由交易所持仓的原始符号构成（如 DOGE_USDT_long），而决策里的 symbol 可能是
	// DOGEUSDT。按符号比较键再清一遍，避免同轮全平后同向再开仓沿用旧峰值。
	target := positionSymbolKey(symbol)
	for key := range at.peakPnLCache {
		idx := strings.LastIndex(key, "_")
		if idx <= 0 || key[idx+1:] != side {
			continue
		}
		if positionSymbolKey(key[:idx]) == target {
			delete(at.peakPnLCache, key)
		}
	}
	at.peakPnLCacheMutex.Unlock()

	if at.store != nil && strings.TrimSpace(symbol) != "" {
		if _, err := at.store.TraderMemory().InvalidateSymbol(at.id, symbol, store.MemoryStatusClosed, time.Now().UTC().UnixMilli()); err != nil {
			at.logWarnf("⚠️ Failed to invalidate trader memory for closed %s: %v", symbol, err)
		}
	}
}

// ============================================================================
// Risk Control Helpers
// ============================================================================

// enforceMaxPositions checks maximum positions count (CODE ENFORCED)
func (at *AutoTrader) enforceMaxPositions(currentPositionCount int) error {
	if at.config.StrategyConfig == nil {
		return nil
	}

	maxPositions := at.config.StrategyConfig.RiskControl.MaxPositions
	if maxPositions <= 0 {
		maxPositions = 3 // Default: 3 positions
	}

	if currentPositionCount >= maxPositions {
		return fmt.Errorf("❌ [RISK CONTROL] Already at max positions (%d/%d)", currentPositionCount, maxPositions)
	}
	return nil
}

// getSideFromAction converts order action to side (BUY/SELL)
func getSideFromAction(action string) string {
	switch action {
	case "open_long", "close_short":
		return "BUY"
	case "open_short", "close_long":
		return "SELL"
	default:
		return "BUY"
	}
}
