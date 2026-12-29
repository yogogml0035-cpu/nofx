package trader

import (
	"fmt"
	"math"
	"nofx/logger"
	"nofx/market"
	"time"
)

// ============================================================================
// Regime Detection and Strategy Switching
// ============================================================================

// checkBoxBreakout checks for multi-period box breakouts and takes appropriate action
func (at *AutoTrader) checkBoxBreakout() error {
	if at == nil || at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return nil
	}
	gridConfig := at.config.StrategyConfig.GridConfig
	gs := at.loadGridState()
	if gs == nil {
		return nil
	}

	// Get box data
	box, err := market.GetBoxData(gridConfig.Symbol)
	if err != nil {
		logger.Infof("Failed to get box data: %v", err)
		return nil // Non-fatal, continue with other checks
	}

	// Update grid state with box values
	gs.mu.Lock()
	gs.ShortBoxUpper = box.ShortUpper
	gs.ShortBoxLower = box.ShortLower
	gs.MidBoxUpper = box.MidUpper
	gs.MidBoxLower = box.MidLower
	gs.LongBoxUpper = box.LongUpper
	gs.LongBoxLower = box.LongLower
	gs.mu.Unlock()

	// Detect breakout
	breakoutLevel, direction := detectBoxBreakout(box)

	// Get current breakout state
	gs.mu.RLock()
	state := &BreakoutState{
		Level:        market.BreakoutLevel(gs.BreakoutLevel),
		Direction:    gs.BreakoutDirection,
		ConfirmCount: gs.BreakoutConfirmCount,
	}
	currentDirection := gs.CurrentDirection
	gs.mu.RUnlock()

	// Check if breakout is confirmed (3 candles)
	confirmed := confirmBreakout(state, breakoutLevel, direction)

	// Update grid state
	gs.mu.Lock()
	gs.BreakoutLevel = string(state.Level)
	gs.BreakoutDirection = state.Direction
	gs.BreakoutConfirmCount = state.ConfirmCount
	gs.mu.Unlock()

	if !confirmed {
		return nil
	}

	// Take action based on breakout level
	// Use direction-aware action if enabled
	enableDirectionAdjust := gridConfig.EnableDirectionAdjust
	action := getBreakoutActionWithDirection(breakoutLevel, enableDirectionAdjust)

	// If direction adjustment action, determine the new direction
	if action == BreakoutActionAdjustDirection {
		box, _ := market.GetBoxData(gridConfig.Symbol)
		newDirection := determineGridDirection(box, currentDirection, breakoutLevel, direction)
		return at.executeDirectionAdjustment(newDirection)
	}

	return at.executeBreakoutAction(action)
}

// executeBreakoutAction executes the appropriate action for a breakout
func (at *AutoTrader) executeBreakoutAction(action BreakoutAction) error {
	gs := at.loadGridState()
	if gs == nil {
		return nil
	}

	switch action {
	case BreakoutActionReducePosition:
		// Short box breakout: reduce position to 50%
		logger.Infof("Short box breakout confirmed, reducing position to 50%%")
		gs.mu.Lock()
		gs.PositionReductionPct = 50
		gs.mu.Unlock()
		return nil

	case BreakoutActionPauseGrid:
		// Mid box breakout: pause grid + cancel orders
		logger.Infof("Mid box breakout confirmed, pausing grid and canceling orders")
		gs.mu.Lock()
		gs.IsPaused = true
		gs.RiskPaused = true
		gs.RiskPauseReason = "mid box breakout"
		gs.mu.Unlock()
		return at.cancelAllGridOrders()

	case BreakoutActionCloseAll:
		// Long box breakout: pause + cancel + close all
		logger.Infof("Long box breakout confirmed, closing all positions")
		gs.mu.Lock()
		gs.IsPaused = true
		gs.RiskPaused = true
		gs.RiskPauseReason = "long box breakout"
		gs.mu.Unlock()
		if err := at.cancelAllGridOrders(); err != nil {
			logger.Infof("Failed to cancel orders: %v", err)
		}
		return at.closeAllPositions()

	case BreakoutActionAdjustDirection:
		// Direction adjustment is handled separately via executeDirectionAdjustment
		// This case should not be reached, but handle gracefully
		logger.Infof("Direction adjustment action received via executeBreakoutAction")
		return nil
	}

	return nil
}

// executeDirectionAdjustment handles grid direction changes based on box breakout
func (at *AutoTrader) executeDirectionAdjustment(newDirection market.GridDirection) error {
	gs := at.loadGridState()
	if gs == nil {
		return nil
	}

	gs.mu.RLock()
	oldDirection := gs.CurrentDirection
	gs.mu.RUnlock()

	if oldDirection == newDirection {
		return nil // No change needed
	}

	logger.Infof("[Grid] Direction adjustment: %s -> %s", oldDirection, newDirection)

	// Cancel existing orders before adjusting
	if err := at.cancelAllGridOrders(); err != nil {
		logger.Warnf("[Grid] Failed to cancel orders during direction adjustment: %v", err)
	}

	// Apply the new direction
	return at.adjustGridDirection(newDirection)
}

// adjustGridDirection handles runtime direction adjustment when breakout is detected
func (at *AutoTrader) adjustGridDirection(newDirection market.GridDirection) error {
	gs := at.loadGridState()
	if gs == nil {
		return nil
	}

	gs.mu.Lock()
	defer gs.mu.Unlock()

	if gs.Config == nil {
		return fmt.Errorf("grid state configuration is unavailable")
	}

	oldDirection := gs.CurrentDirection
	if oldDirection == newDirection {
		return nil // No change needed
	}

	gs.CurrentDirection = newDirection
	gs.DirectionChangedAt = time.Now()
	gs.DirectionChangeCount++

	logger.Infof("[Grid] Direction changed: %s -> %s (change count: %d)",
		oldDirection, newDirection, gs.DirectionChangeCount)

	// Get current price for recalculation
	currentPrice, err := at.trader.GetMarketPrice(gs.Config.Symbol)
	if err != nil {
		return fmt.Errorf("failed to get market price: %w", err)
	}

	// Reapply direction to grid levels
	at.applyGridDirectionLocked(currentPrice)

	return nil
}

// checkFalseBreakoutRecovery checks if price has returned to box after breakout
func (at *AutoTrader) checkFalseBreakoutRecovery() error {
	if at == nil || at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return nil
	}
	gridConfig := at.config.StrategyConfig.GridConfig
	gs := at.loadGridState()
	if gs == nil {
		return nil
	}

	gs.mu.RLock()
	breakoutLevel := gs.BreakoutLevel
	isPaused := gs.IsPaused
	riskPaused := gs.RiskPaused
	positionReduction := gs.PositionReductionPct
	currentDirection := gs.CurrentDirection
	gs.mu.RUnlock()

	// Only check if we had a breakout or non-neutral direction
	needsRecoveryCheck := breakoutLevel != string(market.BreakoutNone) ||
		positionReduction != 0 ||
		isPaused ||
		(gridConfig.EnableDirectionAdjust && currentDirection != market.GridDirectionNeutral)

	if !needsRecoveryCheck {
		return nil
	}

	// Get current box data
	box, err := market.GetBoxData(gridConfig.Symbol)
	if err != nil {
		return nil
	}

	// Check if price is back inside the long box
	if box.CurrentPrice >= box.LongLower && box.CurrentPrice <= box.LongUpper {
		logger.Infof("Price returned to box, recovering with 50%% position")

		gs.mu.Lock()
		gs.BreakoutLevel = string(market.BreakoutNone)
		gs.BreakoutDirection = ""
		gs.BreakoutConfirmCount = 0
		gs.PositionReductionPct = 50 // Recover at 50%
		if !riskPaused {
			gs.IsPaused = false
		}
		gs.mu.Unlock()
	}

	// Check for direction recovery toward neutral (if direction adjustment is enabled)
	if gridConfig.EnableDirectionAdjust && currentDirection != market.GridDirectionNeutral {
		if shouldRecoverDirection(box, currentDirection) {
			newDirection := determineRecoveryDirection(box.CurrentPrice, box, currentDirection)
			if newDirection != currentDirection {
				logger.Infof("[Grid] Direction recovery: %s -> %s (price back in short box)",
					currentDirection, newDirection)
				at.adjustGridDirection(newDirection)
			}
		}
	}

	return nil
}

// GetGridRiskInfo returns current risk information for frontend display
func (at *AutoTrader) GetGridRiskInfo() *GridRiskInfo {
	if at == nil || at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return &GridRiskInfo{}
	}
	gridConfig := at.config.StrategyConfig.GridConfig

	gs := at.loadGridState()
	if gs == nil {
		return &GridRiskInfo{}
	}

	gs.mu.RLock()
	defer gs.mu.RUnlock()

	// Get current price
	currentPrice, _ := at.trader.GetMarketPrice(gridConfig.Symbol)

	// Calculate effective leverage
	totalInvestment := gridConfig.TotalInvestment
	leverage := gridConfig.Leverage

	// Get current position value
	positions, _ := at.trader.GetPositions()
	var currentPositionValue float64
	var currentPositionSize float64
	for _, pos := range positions {
		if sym, _ := pos["symbol"].(string); sym == gridConfig.Symbol {
			size, _ := pos["positionAmt"].(float64)
			entry, _ := pos["entryPrice"].(float64)
			currentPositionValue = math.Abs(size * entry)
			currentPositionSize = size
			break
		}
	}

	effectiveLeverage := 0.0
	if totalInvestment > 0 {
		effectiveLeverage = currentPositionValue / totalInvestment
	}

	// Calculate max position based on regime
	regimeLevel := market.RegimeLevel(gs.CurrentRegimeLevel)
	if regimeLevel == "" {
		regimeLevel = market.RegimeLevelStandard
	}

	// Use default position limit since GridStrategyConfig doesn't have regime-specific limits
	// Default is 70% for standard regime
	maxPositionPct := 70.0
	switch regimeLevel {
	case market.RegimeLevelNarrow:
		maxPositionPct = 40.0
	case market.RegimeLevelStandard:
		maxPositionPct = 70.0
	case market.RegimeLevelWide:
		maxPositionPct = 60.0
	case market.RegimeLevelVolatile:
		maxPositionPct = 40.0
	}

	maxPosition := totalInvestment * maxPositionPct / 100 * float64(leverage)

	// Use default leverage limits since GridStrategyConfig doesn't have regime-specific limits
	recommendedLeverage := leverage
	switch regimeLevel {
	case market.RegimeLevelNarrow:
		recommendedLeverage = min(leverage, 2)
	case market.RegimeLevelStandard:
		recommendedLeverage = min(leverage, 4)
	case market.RegimeLevelWide:
		recommendedLeverage = min(leverage, 3)
	case market.RegimeLevelVolatile:
		recommendedLeverage = min(leverage, 2)
	}

	// Calculate liquidation distance and price only when there's a position
	var liquidationDistance float64
	var liquidationPrice float64
	if currentPositionSize != 0 && currentPrice > 0 {
		liquidationDistance = 100.0 / float64(leverage) * 0.9 // ~90% of theoretical max
		if currentPositionSize > 0 {
			// Long position: liquidation below entry
			liquidationPrice = currentPrice * (1 - liquidationDistance/100)
		} else {
			// Short position: liquidation above entry
			liquidationPrice = currentPrice * (1 + liquidationDistance/100)
		}
	}

	positionPercent := 0.0
	if maxPosition > 0 {
		positionPercent = currentPositionValue / maxPosition * 100
	}

	return &GridRiskInfo{
		CurrentLeverage:     leverage,
		EffectiveLeverage:   effectiveLeverage,
		RecommendedLeverage: recommendedLeverage,

		CurrentPosition: currentPositionValue,
		MaxPosition:     maxPosition,
		PositionPercent: positionPercent,

		LiquidationPrice:    liquidationPrice,
		LiquidationDistance: liquidationDistance,

		RegimeLevel: string(regimeLevel),

		ShortBoxUpper: gs.ShortBoxUpper,
		ShortBoxLower: gs.ShortBoxLower,
		MidBoxUpper:   gs.MidBoxUpper,
		MidBoxLower:   gs.MidBoxLower,
		LongBoxUpper:  gs.LongBoxUpper,
		LongBoxLower:  gs.LongBoxLower,
		CurrentPrice:  currentPrice,

		BreakoutLevel:     gs.BreakoutLevel,
		BreakoutDirection: gs.BreakoutDirection,

		CurrentGridDirection:  string(gs.CurrentDirection),
		DirectionChangeCount:  gs.DirectionChangeCount,
		EnableDirectionAdjust: gridConfig.EnableDirectionAdjust,
	}
}
