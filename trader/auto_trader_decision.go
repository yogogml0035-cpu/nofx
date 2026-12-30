package trader

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/telemetry"
	"nofx/trader/types"
	"strings"
	"time"
)

// saveEquitySnapshot saves equity snapshot independently (for drawing profit curve, decoupled from AI decision)
func (at *AutoTrader) saveEquitySnapshot(ctx *kernel.Context) {
	if at.store == nil || ctx == nil {
		return
	}

	snapshot := &store.EquitySnapshot{
		TraderID:      at.id,
		Timestamp:     time.Now().UTC(),
		TotalEquity:   ctx.Account.TotalEquity,
		Balance:       ctx.Account.TotalEquity - ctx.Account.UnrealizedPnL,
		UnrealizedPnL: ctx.Account.UnrealizedPnL,
		PositionCount: ctx.Account.PositionCount,
		MarginUsedPct: ctx.Account.MarginUsedPct,
	}

	if err := at.store.Equity().Save(snapshot); err != nil {
		logger.Infof("⚠️ Failed to save equity snapshot: %v", err)
	}
}

// saveDecision saves AI decision log to database (only records AI input/output, for debugging)
func (at *AutoTrader) saveDecision(record *store.DecisionRecord) error {
	at.stampDecisionEvidence(record)
	if decisionSavedHook != nil {
		decisionSavedHook(at, record)
	}
	if at.store == nil {
		return nil
	}

	at.cycleNumber++
	record.CycleNumber = at.cycleNumber
	record.TraderID = at.id

	if record.Timestamp.IsZero() {
		record.Timestamp = time.Now().UTC()
	}

	if err := at.store.Decision().LogDecision(record); err != nil {
		logger.Infof("⚠️ Failed to save decision record: %v", err)
		return err
	}

	logger.Infof("📝 Decision record saved: trader=%s, cycle=%d", at.id, at.cycleNumber)
	return nil
}

// stampDecisionEvidence ties a decision to the run batch, the adopted strategy
// version and the model revision it was rendered with (AC-13).
func (at *AutoTrader) stampDecisionEvidence(record *store.DecisionRecord) {
	if at == nil || record == nil {
		return
	}
	_, ref, revision := at.cycleEvidence()
	record.RunID = at.RunBatchID()
	record.StrategyID = ref.ID
	record.StrategyVersion = ref.Version
	record.ModelRevision = revision
}

// GetStatus gets system status (for API)
func (at *AutoTrader) GetStatus() map[string]interface{} {
	aiProvider := "DeepSeek"
	if at.config.UseQwen {
		aiProvider = "Qwen"
	}

	at.isRunningMutex.RLock()
	isRunning := at.isRunning
	at.isRunningMutex.RUnlock()

	// Snapshot the loop-mutated status fields under the same lock the run loop
	// uses; a status request can arrive while runCycle increments the counter.
	at.statusMu.RLock()
	startTime := at.startTime
	callCount := at.callCount
	lastResetTime := at.lastResetTime
	lastPromptInputTokens := at.lastPromptInputTokens
	lastPromptOutputBudget := at.lastPromptOutputBudget
	lastPromptAt := at.lastPromptAt
	safeMode := at.safeMode
	safeModeReason := at.safeModeReason
	consecutiveFailures := at.consecutiveAIFailures
	at.statusMu.RUnlock()

	runtimeMinutes := 0
	if isRunning && !startTime.IsZero() {
		runtimeMinutes = int(time.Since(startTime).Minutes())
	}

	result := map[string]interface{}{
		"trader_id":               at.id,
		"trader_name":             at.name,
		"ai_model":                at.aiModel,
		"exchange":                at.exchange,
		"is_running":              isRunning,
		"is_cross_margin":         at.config.IsCrossMargin,
		"start_time":              startTime.Format(time.RFC3339),
		"runtime_minutes":         runtimeMinutes,
		"call_count":              callCount,
		"initial_balance":         at.initialBalance,
		"scan_interval":           time.Duration(at.scanInterval.Load()).String(),
		"stop_until":              at.stopUntil.Format(time.RFC3339),
		"last_reset_time":         lastResetTime.Format(time.RFC3339),
		"ai_provider":             aiProvider,
		"safe_mode":               safeMode,
		"safe_mode_reason":        safeModeReason,
		"consecutive_ai_failures": consecutiveFailures,
		"protection_monitor":      at.ProtectionMonitorHealth(),
	}
	if lastPromptInputTokens > 0 {
		result["last_prompt_input_tokens"] = lastPromptInputTokens
		result["last_prompt_output_budget"] = lastPromptOutputBudget
		if !lastPromptAt.IsZero() {
			result["last_prompt_at"] = lastPromptAt.Format(time.RFC3339)
		}
	}

	if contextWindow, maxOutputTokens, outputBudget := at.ModelCapability(); contextWindow > 0 {
		result["context_window"] = contextWindow
		result["max_output_tokens"] = maxOutputTokens
		result["output_budget"] = outputBudget
	}

	// Add strategy info
	if at.strategyType != "" {
		result["strategy_type"] = at.strategyType
		if at.gridSymbol != "" {
			result["grid_symbol"] = at.gridSymbol
		}
	}

	return result
}

// GetAccountInfo gets account information (for API)
func (at *AutoTrader) GetAccountInfo() (map[string]interface{}, error) {
	account, err := types.ReadAccountBalance(at.trader)
	if err != nil {
		return nil, err
	}
	totalEquity := account.Equity
	totalUnrealizedProfit := account.UnrealizedPnL
	availableBalance := account.Available

	// Get positions to calculate total margin
	positions, err := at.trader.GetPositions()
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}

	totalMarginUsed := 0.0
	totalUnrealizedPnLCalculated := 0.0
	for _, pos := range positions {
		markPrice := pos["markPrice"].(float64)
		quantity := pos["positionAmt"].(float64)
		if quantity < 0 {
			quantity = -quantity
		}
		unrealizedPnl := pos["unRealizedProfit"].(float64)
		totalUnrealizedPnLCalculated += unrealizedPnl

		leverage := 10
		if lev, ok := pos["leverage"].(float64); ok {
			leverage = int(lev)
		}
		marginUsed := (quantity * markPrice) / float64(leverage)
		totalMarginUsed += marginUsed
	}

	// Verify unrealized P&L consistency (API value vs calculated from positions)
	// Note: Lighter API may return 0 for unrealized PnL, this is a known limitation
	diff := math.Abs(totalUnrealizedProfit - totalUnrealizedPnLCalculated)
	if diff > 5.0 { // Only warn if difference is significant (> 5 USDT)
		logger.Infof("⚠️ Unrealized P&L inconsistency (Lighter API limitation): API=%.4f, Calculated=%.4f, Diff=%.4f",
			totalUnrealizedProfit, totalUnrealizedPnLCalculated, diff)
	}

	totalPnL := totalEquity - at.initialBalance
	totalPnLPct := 0.0
	if at.initialBalance > 0 {
		totalPnLPct = (totalPnL / at.initialBalance) * 100
	} else {
		logger.Infof("⚠️ Initial Balance abnormal: %.2f, cannot calculate P&L percentage", at.initialBalance)
	}

	marginUsedPct := 0.0
	if totalEquity > 0 {
		marginUsedPct = (totalMarginUsed / totalEquity) * 100
	}

	at.statusMu.RLock()
	dailyPnL := at.dailyPnL
	at.statusMu.RUnlock()

	return map[string]interface{}{
		// Core fields
		"total_equity":      totalEquity,           // Account equity
		"wallet_balance":    account.Principal,     // Principal: excludes unrealized P&L, includes realized P&L
		"unrealized_profit": totalUnrealizedProfit, // Unrealized P&L (official value from exchange API)
		"available_balance": availableBalance,      // Available balance

		// P&L statistics
		"total_pnl":       totalPnL,          // Total P&L = equity - initial
		"total_pnl_pct":   totalPnLPct,       // Total P&L percentage
		"initial_balance": at.initialBalance, // Initial balance
		"daily_pnl":       dailyPnL,          // Daily P&L

		// Position information
		"position_count":  len(positions),  // Position count
		"margin_used":     totalMarginUsed, // Margin used
		"margin_used_pct": marginUsedPct,   // Margin usage rate
	}, nil
}

// GetPositions gets position list (for API)
func (at *AutoTrader) GetPositions() ([]map[string]interface{}, error) {
	positions, err := at.trader.GetPositions()
	if err != nil {
		return nil, fmt.Errorf("failed to get positions: %w", err)
	}

	var result []map[string]interface{}
	for _, pos := range positions {
		symbol := pos["symbol"].(string)
		side := pos["side"].(string)
		entryPrice := pos["entryPrice"].(float64)
		markPrice := pos["markPrice"].(float64)
		quantity := pos["positionAmt"].(float64)
		if quantity < 0 {
			quantity = -quantity
		}
		unrealizedPnl := pos["unRealizedProfit"].(float64)
		liquidationPrice := pos["liquidationPrice"].(float64)

		leverage := 10
		if lev, ok := pos["leverage"].(float64); ok {
			leverage = int(lev)
		}

		// Calculate margin used
		marginUsed := (quantity * markPrice) / float64(leverage)

		// Calculate P&L percentage (based on margin)
		pnlPct := calculatePnLPercentage(unrealizedPnl, marginUsed)

		// 真实入场时刻、持仓秒数与已付费用：页面与模型使用同一来源（Item #31 / A1）。
		feeRate := at.effectiveTakerFeeRate(symbol)
		item := map[string]interface{}{
			"symbol":                   symbol,
			"side":                     side,
			"entry_price":              entryPrice,
			"mark_price":               markPrice,
			"quantity":                 quantity,
			"leverage":                 leverage,
			"unrealized_pnl":           unrealizedPnl,
			"unrealized_pnl_pct":       pnlPct,
			"liquidation_price":        liquidationPrice,
			"margin_used":              marginUsed,
			"margin_basis":             "estimated",
			"margin_basis_desc":        "(quantity × mark price) / leverage; exchange position margin not returned by adapter",
			"unrealized_pnl_pct_basis": "margin",
			"estimated_close_fee":      quantity * markPrice * feeRate,
			"estimated_fee_source":     fmt.Sprintf("taker %.3f%% at snapshot", feeRate*100),
			"snapshot_time_ms":         time.Now().UTC().UnixMilli(),
		}
		if at.store != nil {
			if dbPos, err := at.store.Position().GetOpenPositionBySymbol(at.id, symbol, side); err == nil && dbPos != nil {
				item["entry_fee"] = dbPos.EntryFee
				item["exit_fee"] = dbPos.ExitFee
				item["funding_fee"] = dbPos.FundingFee
				item["entry_time_ms"] = dbPos.EntryTime
				source := strings.TrimSpace(dbPos.EntryTimeSource)
				if source == "" && dbPos.EntryTime > 0 {
					source = "db_position"
				}
				item["entry_time_source"] = source
				if dbPos.EntryTime > 0 {
					seconds := time.Now().UnixMilli() - dbPos.EntryTime
					if seconds < 0 {
						seconds = 0
					}
					item["holding_seconds"] = seconds / 1000
				}
				item["last_protection_result"] = dbPos.LastProtectionResult
				item["open_decision_id"] = dbPos.OpenDecisionID
				item["funding_source"] = dbPos.FundingSource
				item["funding_checked_at_ms"] = dbPos.FundingCheckedAt
				item["funding_note"] = dbPos.FundingNote
				if dbPos.EntryTimeSource != "" {
					item["entry_time_source"] = dbPos.EntryTimeSource
				}
				// 首见时间：本进程缓存优先，其次用仓位记录的创建时刻（首次同步）。
				if dbPos.CreatedAt > 0 {
					item["first_seen_ms"] = dbPos.CreatedAt
					item["first_seen_source"] = "db_position"
				}
			}
		}
		// 首见时间（进程内）与有效保护快照：R5 页面字段，均带来源/采集时刻。
		posKey := positionCacheKey(symbol, side)
		if first, ok := at.getPositionFirstSeen(posKey); ok {
			item["first_seen_ms"] = first
			item["first_seen_source"] = "runtime"
		}
		protection := positionProtectionSnapshot{
			Status:           types.ProtectionStatusNotCaptured,
			StaleAfterMs:     types.DefaultProtectionStaleAfterMs,
			Reason:           "protection not captured yet (runtime cycle has not read this position)",
			PositionQuantity: quantity,
			Issues:           []types.ProtectionIssue{{Code: "not_captured", Params: map[string]string{}}},
		}
		if snapshot, ok := at.positionProtectionSnapshot(posKey); ok {
			protection = snapshot
			if protection.Status == "" {
				protection.Status = types.ProtectionStatusNotCaptured
			}
			if protection.StaleAfterMs <= 0 {
				protection.StaleAfterMs = types.DefaultProtectionStaleAfterMs
			}
			if protection.PositionQuantity <= 0 {
				protection.PositionQuantity = quantity
			}
			if protection.Issues == nil {
				protection.Issues = []types.ProtectionIssue{}
			}
		}
		item["position_quantity"] = protection.PositionQuantity
		item["stop_loss_covered_quantity"] = protection.StopLossCoveredQuantity
		item["take_profit_covered_quantity"] = protection.TakeProfitCoveredQuantity
		item["observed_stop_loss_price"] = protection.ObservedStopLossPrice
		item["observed_take_profit_price"] = protection.ObservedTakeProfitPrice
		item["observed_stop_loss_quantity"] = protection.ObservedStopLossQuantity
		item["observed_take_profit_quantity"] = protection.ObservedTakeProfitQuantity
		item["issues"] = protection.Issues
		item["stop_loss"] = protection.StopLoss
		item["take_profit"] = protection.TakeProfit
		item["stop_order_id"] = protection.StopLossOrderID
		item["take_order_id"] = protection.TakeProfitOrderID
		item["stop_loss_order_status"] = protection.StopLossStatus
		item["take_profit_order_status"] = protection.TakeProfitStatus
		item["protection_status"] = string(protection.Status)
		item["protection_coverage_valid"] = protection.CoverageValid
		item["protection_stale_after_ms"] = protection.StaleAfterMs
		item["protection_reason"] = protection.Reason
		item["protection_captured_at_ms"] = protection.CapturedAtMs
		if tm, ok := at.trader.(types.TrailingStopManager); ok {
			if trails, err := tm.ListTrailingStops(symbol); err == nil {
				for _, tr := range trails {
					if strings.EqualFold(tr.Side, side) {
						item["trailing_stop_order_id"] = tr.OrderID
						item["trailing_stop_offset"] = tr.PriceOffset
						item["trailing_stop_activation"] = tr.ActivationPrice
						item["trailing_stop_trigger"] = tr.TriggerPrice
						item["trailing_stop_price_type"] = tr.PriceType
						break
					}
				}
			}
		}
		result = append(result, item)
	}

	return result, nil
}

// recordAndConfirmOrder polls order status for actual fill data and records position
// action: open_long, open_short, close_long, close_short
// entryPrice: entry price when closing (0 when opening)
func (at *AutoTrader) recordAndConfirmOrder(orderResult map[string]interface{}, symbol, action string, quantity float64, price float64, leverage int, entryPrice float64) {
	if at.store == nil {
		return
	}

	// Get order ID (supports multiple types)
	var orderID string
	switch v := orderResult["orderId"].(type) {
	case int64:
		orderID = fmt.Sprintf("%d", v)
	case float64:
		orderID = fmt.Sprintf("%.0f", v)
	case string:
		orderID = v
	default:
		orderID = fmt.Sprintf("%v", v)
	}

	if orderID == "" || orderID == "0" {
		logger.Infof("  ⚠️ Order ID is empty, skipping record")
		return
	}

	// Determine positionSide
	var positionSide string
	switch action {
	case "open_long", "close_long":
		positionSide = "LONG"
	case "open_short", "close_short":
		positionSide = "SHORT"
	}

	var actualPrice = price
	var actualQty = quantity
	var fee float64

	// Exchanges with OrderSync: Skip immediate order recording, let OrderSync handle it
	// This ensures accurate data from GetTrades API and avoids duplicate records
	switch at.exchange {
	case "binance", "lighter", "bybit", "okx", "bitget", "aster", "kucoin", "gate":
		logger.Infof("  📝 Order submitted (id: %s), will be synced by OrderSync", orderID)
		return
	}

	// For exchanges without OrderSync (e.g., Binance): record immediately and poll for fill data
	orderRecord := at.createOrderRecord(orderID, symbol, action, positionSide, quantity, price, leverage)
	if err := at.store.Order().CreateOrder(orderRecord); err != nil {
		logger.Infof("  ⚠️ Failed to record order: %v", err)
	} else {
		logger.Infof("  📝 Order recorded: %s [%s] %s", orderID, action, symbol)
	}

	// Wait for order to be filled and get actual fill data
	time.Sleep(500 * time.Millisecond)
	for i := 0; i < 5; i++ {
		status, err := at.trader.GetOrderStatus(symbol, orderID)
		if err == nil {
			statusStr, _ := status["status"].(string)
			if statusStr == "FILLED" {
				// Get actual fill price
				if avgPrice, ok := status["avgPrice"].(float64); ok && avgPrice > 0 {
					actualPrice = avgPrice
				}
				// Get actual executed quantity
				if execQty, ok := status["executedQty"].(float64); ok && execQty > 0 {
					actualQty = execQty
				}
				// Get commission/fee
				if commission, ok := status["commission"].(float64); ok {
					fee = commission
				}
				logger.Infof("  ✅ Order filled: avgPrice=%.6f, qty=%.6f, fee=%.6f", actualPrice, actualQty, fee)

				// Update order status to FILLED
				if err := at.store.Order().UpdateOrderStatus(orderRecord.ID, "FILLED", actualQty, actualPrice, fee); err != nil {
					logger.Infof("  ⚠️ Failed to update order status: %v", err)
				}

				// Record fill details
				at.recordOrderFill(orderRecord.ID, orderID, symbol, action, actualPrice, actualQty, fee)
				break
			} else if statusStr == "CANCELED" || statusStr == "EXPIRED" || statusStr == "REJECTED" {
				logger.Infof("  ⚠️ Order %s, skipping position record", statusStr)
				// Update order status
				if err := at.store.Order().UpdateOrderStatus(orderRecord.ID, statusStr, 0, 0, 0); err != nil {
					logger.Infof("  ⚠️ Failed to update order status: %v", err)
				}
				return
			}
		}
		time.Sleep(500 * time.Millisecond)
	}

	// Normalize symbol for position record consistency
	normalizedSymbolForPosition := market.Normalize(symbol)

	logger.Infof("  📝 Recording position (ID: %s, action: %s, price: %.6f, qty: %.6f, fee: %.4f)",
		orderID, action, actualPrice, actualQty, fee)

	// Record position change with actual fill data (use normalized symbol)
	at.recordPositionChange(orderID, normalizedSymbolForPosition, positionSide, action, actualQty, actualPrice, leverage, entryPrice, fee)

	// Send anonymous trade statistics for experience improvement (async, non-blocking)
	// This helps us understand overall product usage across all deployments
	telemetry.TrackTrade(telemetry.TradeEvent{
		Exchange:  at.exchange,
		TradeType: action,
		Symbol:    symbol,
		AmountUSD: actualPrice * actualQty,
		Leverage:  leverage,
		UserID:    at.userID,
		TraderID:  at.id,
	})
}

// recordPositionChange records position change (create record on open, update record on close)
func (at *AutoTrader) recordPositionChange(orderID, symbol, side, action string, quantity, price float64, leverage int, entryPrice float64, fee float64) {
	if at.store == nil {
		return
	}

	switch action {
	case "open_long", "open_short":
		// Open position: create new position record
		nowMs := time.Now().UTC().UnixMilli()
		pos := &store.TraderPosition{
			TraderID:     at.id,
			ExchangeID:   at.exchangeID, // Exchange account UUID
			ExchangeType: at.exchange,   // Exchange type: binance/bybit/okx/etc
			Symbol:       symbol,
			Side:         side, // LONG or SHORT
			Quantity:     quantity,
			EntryPrice:   price,
			EntryOrderID: orderID,
			EntryTime:    nowMs,
			Leverage:     leverage,
			Status:       "OPEN",
			CreatedAt:    nowMs,
			UpdatedAt:    nowMs,
		}
		if err := at.store.Position().Create(pos); err != nil {
			logger.Infof("  ⚠️ Failed to record position: %v", err)
		} else {
			logger.Infof("  📊 Position recorded [%s] %s %s @ %.4f", at.id[:8], symbol, side, price)
		}

	case "close_long", "close_short":
		// Close position using PositionBuilder for consistent handling
		// PositionBuilder will handle both cases:
		// 1. If open position exists: close it properly
		// 2. If no open position (e.g., table cleared): create a closed position record
		posBuilder := store.NewPositionBuilder(at.store.Position())
		if err := posBuilder.ProcessTrade(
			at.id, at.exchangeID, at.exchange,
			symbol, side, action,
			quantity, price, fee, 0, // realizedPnL will be calculated
			time.Now().UTC().UnixMilli(), orderID,
		); err != nil {
			logger.Infof("  ⚠️ Failed to process close position: %v", err)
		} else {
			logger.Infof("  ✅ Position closed [%s] %s %s @ %.4f", at.id[:8], symbol, side, price)
		}
	}
}

// createOrderRecord creates an order record struct from order details
func (at *AutoTrader) createOrderRecord(orderID, symbol, action, positionSide string, quantity, price float64, leverage int) *store.TraderOrder {
	// Determine order type (market for auto trader)
	orderType := "MARKET"

	// Determine side (BUY/SELL)
	var side string
	switch action {
	case "open_long", "close_short":
		side = "BUY"
	case "open_short", "close_long":
		side = "SELL"
	}

	// Use action as orderAction directly (keep lowercase format)
	orderAction := action

	// Determine if it's a reduce only order
	reduceOnly := (action == "close_long" || action == "close_short")

	// Normalize symbol for consistency
	normalizedSymbol := market.Normalize(symbol)

	return &store.TraderOrder{
		TraderID:        at.id,
		ExchangeID:      at.exchangeID,
		ExchangeType:    at.exchange,
		ExchangeOrderID: orderID,
		Symbol:          normalizedSymbol,
		Side:            side,
		PositionSide:    positionSide,
		Type:            orderType,
		TimeInForce:     "GTC",
		Quantity:        quantity,
		Price:           price,
		Status:          "NEW",
		FilledQuantity:  0,
		AvgFillPrice:    0,
		Commission:      0,
		CommissionAsset: "USDT",
		Leverage:        leverage,
		ReduceOnly:      reduceOnly,
		ClosePosition:   reduceOnly,
		OrderAction:     orderAction,
		RunID:           at.RunBatchID(),
		StrategyVersion: at.strategyRef.Version,
		CreatedAt:       time.Now().UTC().UnixMilli(),
		UpdatedAt:       time.Now().UTC().UnixMilli(),
	}
}

// recordOrderFill records order fill/trade details
func (at *AutoTrader) recordOrderFill(orderRecordID int64, exchangeOrderID, symbol, action string, price, quantity, fee float64) {
	if at.store == nil {
		return
	}

	// Determine side (BUY/SELL)
	var side string
	switch action {
	case "open_long", "close_short":
		side = "BUY"
	case "open_short", "close_long":
		side = "SELL"
	}

	// Generate a simple trade ID (exchange doesn't always provide one)
	tradeID := fmt.Sprintf("%s-%d", exchangeOrderID, time.Now().UnixNano())

	// Normalize symbol for consistency
	normalizedSymbol := market.Normalize(symbol)

	fill := &store.TraderFill{
		TraderID:        at.id,
		ExchangeID:      at.exchangeID,
		ExchangeType:    at.exchange,
		OrderID:         orderRecordID,
		ExchangeOrderID: exchangeOrderID,
		ExchangeTradeID: tradeID,
		Symbol:          normalizedSymbol,
		Side:            side,
		Price:           price,
		Quantity:        quantity,
		QuoteQuantity:   price * quantity,
		Commission:      fee,
		CommissionAsset: "USDT",
		RealizedPnL:     0,     // Will be calculated for close orders
		IsMaker:         false, // Market orders are usually taker
		CreatedAt:       time.Now().UTC().UnixMilli(),
	}

	// Calculate realized PnL for close orders
	if action == "close_long" || action == "close_short" {
		// Try to get the entry price from the open position
		var positionSide string
		if action == "close_long" {
			positionSide = "LONG"
		} else {
			positionSide = "SHORT"
		}

		if openPos, err := at.store.Position().GetOpenPositionBySymbol(at.id, symbol, positionSide); err == nil && openPos != nil {
			if positionSide == "LONG" {
				fill.RealizedPnL = (price - openPos.EntryPrice) * quantity
			} else {
				fill.RealizedPnL = (openPos.EntryPrice - price) * quantity
			}
		}
	}

	if err := at.store.Order().CreateFill(fill); err != nil {
		logger.Infof("  ⚠️ Failed to record fill: %v", err)
	} else {
		logger.Infof("  📋 Fill recorded: %.4f @ %.6f, fee: %.4f", quantity, price, fee)
	}
}

// GetOpenOrders returns open orders (pending SL/TP) from exchange
func (at *AutoTrader) GetOpenOrders(symbol string) ([]OpenOrder, error) {
	return at.trader.GetOpenOrders(symbol)
}

// persistModelUsage 把每次实际模型调用的 usage/request 留痕落库（Item #31 / A8）。
// provider 未返回 usage 时 UsageSource=unavailable，数字保持 0 且 UsagePresent=false。
func (at *AutoTrader) persistModelUsage(record *store.DecisionRecord, decision *kernel.FullDecision) {
	if at.store == nil || record == nil || decision == nil || decision.ModelUsage == nil {
		return
	}
	if decision.SkippedReason != "" {
		return
	}
	u := decision.ModelUsage
	result := "success"
	if u.ErrorMessage != "" {
		result = "error"
		if strings.Contains(strings.ToLower(u.ErrorMessage), "timeout") || strings.Contains(strings.ToLower(u.ErrorMessage), "deadline") {
			result = "timeout"
		}
	}
	row := &store.AIUsageRecord{
		TraderID:         at.id,
		DecisionID:       record.ID,
		CycleNumber:      record.CycleNumber,
		CallID:           u.CallID,
		Attempt:          u.Attempts,
		Model:            u.Model,
		Provider:         u.Provider,
		GatewayURL:       u.GatewayURL,
		RequestID:        u.RequestID,
		FinishReason:     u.FinishReason,
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		TotalTokens:      u.TotalTokens,
		ReasoningTokens:  u.ReasoningTokens,
		CachedTokens:     u.CachedTokens,
		UsagePresent:     u.UsagePresent,
		UsageSource:      u.UsageSource,
		RawUsageSummary:  u.RawUsageSummary,
		RequestHash:      hashContent(decision.SystemPrompt + "\n" + decision.UserPrompt),
		ResponseHash:     hashContent(decision.RawResponse),
		StartedAt:        u.StartedAt,
		EndedAt:          u.EndedAt,
		DurationMs:       u.DurationMs,
		Result:           result,
		ErrorMessage:     u.ErrorMessage,
	}
	if err := at.store.AIUsage().Save(row); err != nil {
		at.logWarnf("⚠️ Failed to persist model usage: %v", err)
	}
	// 每个 attempt 独立留痕（A8）：重试的尝试各有开始/结束、结果、错误、hash、request ID 与 usage。
	attempts := make([]store.AIUsageAttempt, 0, len(u.AttemptDetails))
	for _, detail := range u.AttemptDetails {
		attempts = append(attempts, store.AIUsageAttempt{
			CallID: u.CallID, TraderID: at.id, DecisionID: record.ID, CycleNumber: record.CycleNumber,
			Attempt: detail.Attempt, Model: u.Model, Provider: u.Provider, GatewayURL: u.GatewayURL,
			RequestID: detail.RequestID, FinishReason: detail.FinishReason,
			PromptTokens: detail.PromptTokens, CompletionTokens: detail.CompletionTokens,
			TotalTokens: detail.TotalTokens, ReasoningTokens: detail.ReasoningTokens,
			CachedTokens: detail.CachedTokens, UsagePresent: detail.UsagePresent,
			UsageSource: detail.UsageSource, RawUsageSummary: detail.RawUsageSummary,
			RequestHash: detail.RequestHash, ResponseHash: detail.ResponseHash,
			StartedAt: detail.StartedAt, EndedAt: detail.EndedAt, DurationMs: detail.DurationMs,
			Result: detail.Result, ErrorMessage: detail.ErrorMessage,
		})
	}
	if len(attempts) > 0 {
		if err := at.store.AIUsage().SaveAttempts(attempts); err != nil {
			at.logWarnf("⚠️ Failed to persist model usage attempts: %v", err)
		}
	}
}

// hashContent 返回内容的 SHA-256（16 进制），空内容保留空串。
func hashContent(content string) string {
	if content == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// recordAICharge 记录固定估价（source=estimate），并绑定本轮决策 ID，使费用与逻辑调用可关联。
func (at *AutoTrader) recordAICharge(decisionID int64) {
	if at.store == nil || strings.TrimSpace(at.aiModel) == "" {
		return
	}
	if err := at.store.AICharge().Record(at.id, at.aiModel, at.config.AIModel, decisionID); err != nil {
		at.logWarnf("⚠️ Failed to record AI charge: %v", err)
	}
}
