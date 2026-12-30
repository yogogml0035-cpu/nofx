package trader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"nofx/harness"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/trader/types"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	gridContextBuilder = func(at *AutoTrader) (*kernel.GridContext, error) {
		return at.buildGridContext()
	}
	gridBoxBreakoutCheck = func(at *AutoTrader) error {
		return at.checkBoxBreakout()
	}
	gridFalseBreakoutRecoveryCheck = func(at *AutoTrader) error {
		return at.checkFalseBreakoutRecovery()
	}
	gridRoundBudget = harness.RoleGridBudget
)

// ============================================================================
// Grid Trading State Management
// ============================================================================

// GridState holds the runtime state for grid trading
type GridState struct {
	mu sync.RWMutex

	// Configuration
	Config *store.GridStrategyConfig

	// Grid levels
	Levels []kernel.GridLevelInfo
	GridID string

	// Calculated bounds
	UpperPrice  float64
	LowerPrice  float64
	GridSpacing float64

	// State flags
	IsPaused      bool
	IsInitialized bool

	// Performance tracking
	TotalProfit    float64
	TotalTrades    int
	WinningTrades  int
	MaxDrawdown    float64
	PeakEquity     float64
	DailyPnL       float64
	LastDailyReset time.Time

	// Order tracking
	OrderBook map[string]int                        // OrderID -> LevelIndex
	Actions   map[string]*store.GridExecutionAction // stable action id -> durable state

	// Protection gap blocks further risk-increasing grid actions until resolved.
	ProtectionBlocked bool
	ProtectionReason  string
	// RiskPaused is sticky program-owned risk state. A model suggestion may
	// pause a healthy grid, but it can never clear a pause caused by a risk
	// limit or protection failure.
	RiskPaused      bool
	RiskPauseReason string
	LastRound       *GridRoundResult

	// Box state
	ShortBoxUpper float64
	ShortBoxLower float64
	MidBoxUpper   float64
	MidBoxLower   float64
	LongBoxUpper  float64
	LongBoxLower  float64

	// Breakout state
	BreakoutLevel        string
	BreakoutDirection    string
	BreakoutConfirmCount int

	// Position reduction (0 = normal, 50 = reduced after false breakout)
	PositionReductionPct float64

	// Current regime level
	CurrentRegimeLevel string

	// Grid direction adjustment
	CurrentDirection     market.GridDirection
	DirectionChangedAt   time.Time
	DirectionChangeCount int
}

// NewGridState creates a new grid state
func NewGridState(config *store.GridStrategyConfig) *GridState {
	return &GridState{
		Config:           config,
		Levels:           make([]kernel.GridLevelInfo, 0),
		OrderBook:        make(map[string]int),
		Actions:          make(map[string]*store.GridExecutionAction),
		CurrentDirection: market.GridDirectionNeutral,
	}
}

// ============================================================================
// Breakout Detection (price vs grid boundary)
// ============================================================================

// BreakoutType represents the type of price breakout
type BreakoutType string

const (
	BreakoutNone  BreakoutType = "none"
	BreakoutUpper BreakoutType = "upper"
	BreakoutLower BreakoutType = "lower"
)

// checkBreakout detects if price has broken out of grid range
// Returns breakout type and percentage beyond boundary
func (at *AutoTrader) checkBreakout() (BreakoutType, float64) {
	gridConfig := at.config.StrategyConfig.GridConfig
	gs := at.loadGridState()
	if gs == nil {
		return BreakoutNone, 0
	}

	currentPrice, err := at.trader.GetMarketPrice(gridConfig.Symbol)
	if err != nil {
		return BreakoutNone, 0
	}

	gs.mu.RLock()
	upper := gs.UpperPrice
	lower := gs.LowerPrice
	gs.mu.RUnlock()

	if upper <= 0 || lower <= 0 {
		return BreakoutNone, 0
	}

	// Check upper breakout
	if currentPrice > upper {
		breakoutPct := (currentPrice - upper) / upper * 100
		return BreakoutUpper, breakoutPct
	}

	// Check lower breakout
	if currentPrice < lower {
		breakoutPct := (lower - currentPrice) / lower * 100
		return BreakoutLower, breakoutPct
	}

	return BreakoutNone, 0
}

// checkMaxDrawdown checks if current drawdown exceeds maximum allowed
// Returns: (exceeded bool, currentDrawdown float64)
func (at *AutoTrader) checkMaxDrawdown() (bool, float64) {
	gridConfig := at.config.StrategyConfig.GridConfig
	if gridConfig.MaxDrawdownPct <= 0 {
		return false, 0
	}
	gs := at.loadGridState()
	if gs == nil {
		return false, 0
	}

	// Get current equity
	account, err := types.ReadAccountBalance(at.trader)
	if err != nil {
		logger.Warnf("[Grid] Drawdown not checked, account balance unavailable: %v", err)
		return false, 0
	}
	currentEquity := account.Equity

	if currentEquity <= 0 {
		return false, 0
	}

	// Update peak equity
	gs.mu.Lock()
	if currentEquity > gs.PeakEquity {
		gs.PeakEquity = currentEquity
	}
	peakEquity := gs.PeakEquity
	gs.mu.Unlock()

	if peakEquity <= 0 {
		return false, 0
	}

	// Calculate current drawdown
	drawdown := (peakEquity - currentEquity) / peakEquity * 100

	// Update max drawdown tracking
	gs.mu.Lock()
	if drawdown > gs.MaxDrawdown {
		gs.MaxDrawdown = drawdown
	}
	gs.mu.Unlock()

	return drawdown >= gridConfig.MaxDrawdownPct, drawdown
}

// checkDailyLossLimit checks if daily loss exceeds limit
// Returns: (exceeded bool, dailyLossPct float64)
func (at *AutoTrader) checkDailyLossLimit() (bool, float64) {
	gridConfig := at.config.StrategyConfig.GridConfig
	if gridConfig.DailyLossLimitPct <= 0 {
		return false, 0
	}
	gs := at.loadGridState()
	if gs == nil {
		return false, 0
	}

	gs.mu.Lock()
	// Reset daily PnL if new day
	now := time.Now()
	if now.YearDay() != gs.LastDailyReset.YearDay() ||
		now.Year() != gs.LastDailyReset.Year() {
		gs.DailyPnL = 0
		gs.LastDailyReset = now
	}
	dailyPnL := gs.DailyPnL
	gs.mu.Unlock()

	// Calculate daily loss as percentage of total investment
	dailyLossPct := 0.0
	if gridConfig.TotalInvestment > 0 && dailyPnL < 0 {
		dailyLossPct = (-dailyPnL) / gridConfig.TotalInvestment * 100
	}

	return dailyLossPct >= gridConfig.DailyLossLimitPct, dailyLossPct
}

// updateDailyPnL updates the daily PnL tracking
func (at *AutoTrader) updateDailyPnL(realizedPnL float64) {
	gs := at.loadGridState()
	if gs == nil {
		return
	}
	gs.mu.Lock()
	gs.DailyPnL += realizedPnL
	gs.TotalProfit += realizedPnL
	gs.mu.Unlock()
}

// emergencyExit cancels own grid orders, closes only owned unrestricted
// positions through ExecutionDispatcher, and pauses the grid.
func (at *AutoTrader) emergencyExit(reason string) error {
	at.ensureGridAccountKey()
	gridConfig := at.config.StrategyConfig.GridConfig

	logger.Errorf("[Grid] EMERGENCY EXIT: %s", reason)

	// Cancel all orders
	if err := at.cancelAllGridOrders(); err != nil {
		logger.Errorf("[Grid] Failed to cancel orders in emergency: %v", err)
	}

	var closeErrs []error
	targetKey := positionSymbolKey(gridConfig.Symbol)
	normalizedSymbol := market.Normalize(gridConfig.Symbol)
	nowMs := time.Now().UTC().UnixMilli()
	if at.trader != nil {
		positions, err := at.trader.GetPositions()
		if err != nil {
			logger.Errorf("[Grid] Failed to read positions in emergency: %v", err)
			closeErrs = append(closeErrs, err)
		} else {
			for _, pos := range positions {
				sym, _ := pos["symbol"].(string)
				if positionSymbolKey(sym) != targetKey {
					continue
				}
				size, ok := pos["positionAmt"].(float64)
				if !ok || size == 0 {
					continue
				}
				side := "long"
				if rawSide, ok := pos["side"].(string); ok && strings.EqualFold(rawSide, "short") {
					side = "short"
				} else if size < 0 {
					side = "short"
				}
				if at.store == nil || at.AccountKey() == "" {
					logger.Warnf("[Grid] Skipping emergency close for %s %s: missing store or account key", gridConfig.Symbol, side)
					continue
				}
				pm := at.store.PositionManagement()
				lifecycle, lcErr := pm.OpenLifecycleByKey(at.AccountKey(), gridConfig.Symbol, side)
				if lcErr != nil {
					logger.Errorf("[Grid] Skipping emergency close for %s %s: lifecycle lookup failed: %v", gridConfig.Symbol, side, lcErr)
					closeErrs = append(closeErrs, lcErr)
					continue
				}
				managed, mErr := pm.ManagedLifecycle(at.id, normalizedSymbol, side)
				if mErr != nil {
					logger.Errorf("[Grid] Skipping emergency close for %s %s: managed lifecycle lookup failed: %v", gridConfig.Symbol, side, mErr)
					closeErrs = append(closeErrs, mErr)
					continue
				}
				if lifecycle == nil {
					logger.Warnf("[Grid] Skipping emergency close for %s %s: unmanaged position", gridConfig.Symbol, side)
					continue
				}
				if lifecycle.RestrictionActive(nowMs) || (managed != nil && managed.RestrictionActive(nowMs)) {
					logger.Warnf("[Grid] Skipping emergency close for %s %s: position restriction active", gridConfig.Symbol, side)
					continue
				}
				if lifecycle.ManagerTraderID != at.id && (managed == nil || managed.ID != lifecycle.ID) {
					logger.Warnf("[Grid] Skipping emergency close for %s %s: owned by %q", gridConfig.Symbol, side, lifecycle.ManagerTraderID)
					continue
				}
				if err := at.emergencyDrawdownClosePosition(gridConfig.Symbol, side); err != nil {
					logger.Errorf("[Grid] Emergency close failed for %s %s: %v", gridConfig.Symbol, side, err)
					closeErrs = append(closeErrs, err)
				}
			}
		}
	}

	// Pause grid even when a close is skipped or rejected.
	if gs := at.loadGridState(); gs != nil {
		gs.mu.Lock()
		gs.IsPaused = true
		gs.RiskPaused = true
		gs.RiskPauseReason = reason
		gs.mu.Unlock()
	}

	return errors.Join(closeErrs...)
}

// handleBreakout handles price breakout from grid range
func (at *AutoTrader) handleBreakout(breakoutType BreakoutType, breakoutPct float64) error {
	logger.Warnf("[Grid] BREAKOUT DETECTED: %s, %.2f%% beyond boundary", breakoutType, breakoutPct)

	// If breakout exceeds 2%, pause grid and cancel orders
	if breakoutPct >= 2.0 {
		logger.Warnf("[Grid] Significant breakout (%.2f%%), pausing grid and canceling orders", breakoutPct)

		// Cancel all pending orders to prevent further losses
		if err := at.cancelAllGridOrders(); err != nil {
			logger.Errorf("[Grid] Failed to cancel orders on breakout: %v", err)
		}

		// Pause grid trading
		if gs := at.loadGridState(); gs != nil {
			gs.mu.Lock()
			gs.IsPaused = true
			gs.RiskPaused = true
			gs.RiskPauseReason = fmt.Sprintf("%s breakout %.2f%%", breakoutType, breakoutPct)
			gs.mu.Unlock()
		}

		return fmt.Errorf("grid paused due to %s breakout (%.2f%%)", breakoutType, breakoutPct)
	}

	// If breakout is minor (< 2%), consider adjusting grid
	if breakoutPct >= 1.0 {
		logger.Infof("[Grid] Minor breakout (%.2f%%), considering grid adjustment", breakoutPct)
		// Let AI decide whether to adjust
	}

	return nil
}

// ============================================================================
// AutoTrader Grid Lifecycle
// ============================================================================

// InitializeGrid initializes the grid state and calculates levels
func (at *AutoTrader) InitializeGrid() error {
	at.ensureGridAccountKey()
	if at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return fmt.Errorf("grid configuration not found")
	}

	gridConfig := at.config.StrategyConfig.GridConfig
	if _, err := at.trader.GetOpenOrders(gridConfig.Symbol); err != nil {
		return fmt.Errorf("grid old open orders are unreadable before initialization: %w", err)
	}
	gs := NewGridState(gridConfig)
	at.gridStateMu.Lock()
	at.gridState = gs
	at.gridStateMu.Unlock()

	// Get current market price
	price, err := at.trader.GetMarketPrice(gridConfig.Symbol)
	if err != nil {
		return fmt.Errorf("failed to get market price: %w", err)
	}

	// Calculate grid bounds
	if gridConfig.UseATRBounds {
		// Get ATR for bound calculation
		mktData, err := market.GetWithTimeframes(gridConfig.Symbol, []string{"4h"}, "4h", 20)
		if err != nil {
			logger.Warnf("Failed to get market data for ATR: %v, using default bounds", err)
			at.calculateDefaultBounds(price, gridConfig)
		} else {
			at.calculateATRBounds(price, mktData, gridConfig)
		}
	} else {
		// Use manual bounds
		gs.mu.Lock()
		gs.UpperPrice = gridConfig.UpperPrice
		gs.LowerPrice = gridConfig.LowerPrice
		gs.mu.Unlock()
	}

	// Calculate grid spacing
	gs.mu.Lock()
	gs.GridSpacing = (gs.UpperPrice - gs.LowerPrice) / float64(gridConfig.GridCount-1)
	gs.mu.Unlock()

	// Initialize grid levels
	at.initializeGridLevels(price, gridConfig)
	if err := at.restorePersistedGridActions(at.currentGridID()); err != nil {
		return fmt.Errorf("restore old grid orders before initialization: %w", err)
	}

	// 保证金模式与杠杆按 trader 的设置生效；没有生效就不把网格标记为已初始化
	if err := at.applyMarginSettings(gridConfig.Symbol, gridConfig.Leverage); err != nil {
		return err
	}

	gs.mu.Lock()
	gs.IsInitialized = true
	lower, upper, spacing := gs.LowerPrice, gs.UpperPrice, gs.GridSpacing
	gs.mu.Unlock()

	logger.Infof("[Grid] Initialized: %d levels, $%.2f - $%.2f, spacing $%.2f",
		gridConfig.GridCount, lower, upper, spacing)

	return nil
}

// ensureGridAccountKey restores the verified account key persisted by the
// manager before grid authorization. It never guesses or creates a key.
func (at *AutoTrader) ensureGridAccountKey() {
	if at == nil || at.AccountKey() != "" || at.store == nil || at.exchangeID == "" {
		return
	}
	ex, err := at.store.Exchange().GetByID(at.userID, at.exchangeID)
	if err != nil || ex == nil || ex.AccountKey == "" {
		return
	}
	at.SetAccountKey(ex.AccountKey)
}

// applyMarginSettings 网格开跑前按 trader 界面的设置生效保证金模式与杠杆（D38）。
// 适配器能一次性生效时（MarginSettingsApplier）失败即返回错误：不显式设置时首次建仓的合约会落到
// 全仓最大杠杆（W2/W3 实测），设置没有生效的网格不应开跑。其余适配器沿用两次调用，设置失败不阻断。
func (at *AutoTrader) applyMarginSettings(symbol string, leverage int) error {
	cross := at.config.IsCrossMargin
	if err := at.gridCapabilityError(true); err != nil {
		return err
	}
	auth := at.AuthorizeGridMarginSettings(symbol, cross, leverage)
	if !auth.Allowed {
		return fmt.Errorf("%w: %s", errGridAnalysisOnly, strings.Join(auth.Reasons, "; "))
	}
	if applier, ok := at.trader.(types.MarginSettingsApplier); ok {
		if err := applier.ApplyMarginSettings(symbol, cross, leverage); err != nil {
			return fmt.Errorf("failed to apply margin settings for %s: %w", symbol, err)
		}
		return nil
	}

	// Keep grid orders aligned with the trader's configured cross/isolated mode.
	if err := at.trader.SetMarginMode(symbol, cross); err != nil {
		logger.Warnf("[Grid] Failed to set margin mode for %s: %v", symbol, err)
	} else {
		marginMode := "isolated"
		if cross {
			marginMode = "cross"
		}
		logger.Infof("[Grid] Margin mode set to %s for %s", marginMode, symbol)
	}

	// CRITICAL: Set leverage on exchange before trading
	if err := at.trader.SetLeverage(symbol, leverage); err != nil {
		logger.Warnf("[Grid] Failed to set leverage %dx on exchange: %v", leverage, err)
		// Not fatal - continue with default leverage
	} else {
		logger.Infof("[Grid] Leverage set to %dx for %s", leverage, symbol)
	}
	return nil
}

// RunGridCycle executes one grid trading cycle
func (at *AutoTrader) RunGridCycle() error {
	at.cycleMu.Lock()
	defer at.cycleMu.Unlock()
	at.ensureGridAccountKey()
	at.cycleInFlight.Store(true)
	defer at.cycleInFlight.Store(false)
	at.beginCycleEvidence()
	cycleStarted, _, _ := at.cycleEvidence()
	if cycleStarted.IsZero() {
		cycleStarted = time.Now().UTC()
	}
	roundBudget := gridRoundBudget()
	deadline := cycleStarted.Add(roundBudget.WallTimeout)

	// Check if trader is stopped (early exit to prevent trades after Stop() is called)
	at.isRunningMutex.RLock()
	running := at.isRunning
	at.isRunningMutex.RUnlock()
	if !running {
		logger.Infof("[Grid] Trader is stopped, aborting grid cycle")
		return nil
	}

	gs := at.loadGridState()
	initialized := false
	if gs != nil {
		gs.mu.RLock()
		initialized = gs.IsInitialized
		gs.mu.RUnlock()
	}
	if !initialized {
		if err := at.InitializeGrid(); err != nil {
			return fmt.Errorf("failed to initialize grid: %w", err)
		}
		gs = at.loadGridState()
		if gs == nil {
			return fmt.Errorf("grid state is unavailable after initialization")
		}
	}

	// CRITICAL: Check for breakout before executing any trades
	breakoutType, breakoutPct := at.checkBreakout()
	if breakoutType != BreakoutNone {
		if err := at.handleBreakout(breakoutType, breakoutPct); err != nil {
			return err // Grid paused due to breakout
		}
	}

	// CRITICAL: Check max drawdown
	exceeded, drawdown := at.checkMaxDrawdown()
	if exceeded {
		return at.emergencyExit(fmt.Sprintf("max drawdown exceeded: %.2f%%", drawdown))
	}

	// CRITICAL: Check daily loss limit
	dailyExceeded, dailyLossPct := at.checkDailyLossLimit()
	if dailyExceeded {
		logger.Errorf("[Grid] Daily loss limit exceeded: %.2f%%", dailyLossPct)
		if gs := at.loadGridState(); gs != nil {
			gs.mu.Lock()
			gs.IsPaused = true
			gs.RiskPaused = true
			gs.RiskPauseReason = fmt.Sprintf("daily loss limit exceeded: %.2f%%", dailyLossPct)
			gs.mu.Unlock()
		}
		return fmt.Errorf("daily loss limit exceeded: %.2f%%", dailyLossPct)
	}

	// Check multi-period box breakout
	if err := gridBoxBreakoutCheck(at); err != nil {
		logger.Infof("Box breakout check error: %v", err)
	}

	// Check for false breakout recovery
	if err := gridFalseBreakoutRecoveryCheck(at); err != nil {
		logger.Infof("False breakout recovery check error: %v", err)
	}

	// Check if grid is paused
	gs = at.loadGridState()
	if gs == nil {
		return nil
	}
	gs.mu.RLock()
	isPaused := gs.IsPaused
	gs.mu.RUnlock()
	if isPaused {
		logger.Infof("[Grid] Grid is paused, skipping cycle")
		return nil
	}

	gridConfig := at.config.StrategyConfig.GridConfig
	lang := at.config.StrategyConfig.Language
	if lang == "" {
		lang = "en"
	}

	cycleCtx, cycleCancel := at.gridCycleContext(deadline)
	defer cycleCancel()

	cycle := at.cycleNumber + 1
	taskID := harness.GridTaskID(at.id, at.RunBatchID(), cycle)
	var gridCtx *kernel.GridContext
	var selection []string
	var request *kernel.GridHarnessRequest
	var state *gridCycleState

	// Recovery checks the durable task before collecting any new market data.
	// A completed or in-flight task is resumed by its original input/evidence.
	if at.harnessClient != nil {
		existingTask, input, statusErr := at.findExistingGridHarnessTask(cycleCtx, at.harnessClient, cycle)
		switch {
		case statusErr == nil:
			taskID = existingTask.ID
			if existingTask.Role != "" && existingTask.Role != harness.RoleGrid {
				return fmt.Errorf("existing task %s has role %s, want grid", existingTask.ID, existingTask.Role)
			}
			currentDigest, digestErr := at.gridObjectDigestForRun(input.RunID)
			if digestErr != nil {
				return digestErr
			}
			var savedEvidence kernel.GridMarketEvidence
			if len(input.Evidence) > 0 {
				_ = json.Unmarshal(input.Evidence, &savedEvidence)
			}
			gridCtx = &kernel.GridContext{Symbol: gridConfig.Symbol}
			gridCtx.MarketReference = savedEvidence.Summary()
			if savedEvidence.Audit != nil {
				selection = append([]string(nil), savedEvidence.Audit.Selection...)
			}
			if currentDigest != input.ObjectDigest {
				reason := "grid object changed since task acceptance"
				audit := savedEvidence.Audit
				if audit == nil {
					audit = &store.MarketReferenceAudit{Selection: selection}
				}
				decision := &kernel.FullDecision{
					MarketReference: audit,
					HarnessSummary: &store.HarnessRunSummary{
						TaskID: existingTask.ID, ConnectionID: existingTask.ConnectionID,
						CycleKey: input.CycleKey, TaskDeadline: existingTask.Deadline,
						TaskCompletedAt: existingTask.TerminalCommitted,
						UpstreamAccepts: existingTask.UpstreamAccepts,
						DecisionKind:    "wait", BudgetStopReason: "stale_object",
					},
					Rejected: []kernel.RejectedDecision{{
						Index: 0, Action: "stale", Reason: reason,
					}},
				}
				at.saveGridDecisionRecord(gridCtx, decision, nil)
				return nil
			}
			request = at.gridHarnessRequestFromExisting(input, existingTask, &savedEvidence)
			state = &gridCycleState{
				taskID: taskID, cycle: input.CycleNumber, deadline: existingTask.Deadline,
				budget: existingTask.Budget, modelRevision: input.ModelRevision,
				objectDigest: input.ObjectDigest, objectRunID: input.RunID,
				evidenceJSON:        input.Evidence,
				promptInputTokens:   input.PromptInputTokens,
				promptOutputBudget:  input.PromptOutputBudget,
				promptContextWindow: input.PromptContextWindow,
				existingInput:       &input, resumedAudit: savedEvidence.Audit,
			}
		case !gridTaskNotFound(statusErr):
			return fmt.Errorf("query grid harness task %s: %w", taskID, statusErr)
		}
	}

	if request == nil {
		var err error
		gridCtx, err = at.buildGridContextBefore(cycleCtx)
		if err != nil {
			if !at.gridRunning() {
				logger.Infof("[Grid] Trader stopped during grid preparation, aborting grid cycle")
				return nil
			}
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return at.saveGridCycleWait(&kernel.GridContext{Symbol: gridConfig.Symbol}, at.marketReferenceSelection(), "wall_timeout", err)
			}
			return fmt.Errorf("failed to build grid context: %w", err)
		}
		if !at.gridRunning() {
			logger.Infof("[Grid] Trader stopped after grid preparation, aborting grid cycle")
			return nil
		}

		// The same ticket-11 snapshot/summary builder is used for the prompt, the
		// read-only market-reference tool and the actual-input audit.
		selection = at.marketReferenceSelection()
		var snapshot *kernel.MarketReferenceSnapshot
		var summary *kernel.MarketReferenceSummary
		if len(selection) > 0 {
			snapshot = at.collectMarketReferenceSnapshot(cycleCtx, selection)
		}
		if cycleCtx.Err() == nil {
			summary = kernel.BuildMarketReferenceSummary(
				snapshot, selection, kernel.GridRelevance(gridConfig.Symbol),
				kernel.MarketReferenceSummaryTokenBudget, kernel.Language(lang),
			)
		}
		gridCtx.MarketReferenceSnapshot = snapshot
		gridCtx.MarketReference = summary
		if cycleCtx.Err() != nil {
			if !at.gridRunning() {
				logger.Infof("[Grid] Trader stopped during market-reference collection, aborting grid cycle")
				return nil
			}
			return at.saveGridCycleWait(gridCtx, selection, "wall_timeout", cycleCtx.Err())
		}
		if !at.gridRunning() {
			logger.Infof("[Grid] Trader stopped after market-reference collection, aborting grid cycle")
			return nil
		}

		evidence := kernel.NewGridMarketEvidence(snapshot, summary)
		evidence.Audit.StrategyVersion = at.strategyRef.Version
		evidence.Audit.ModelRevision = at.ModelRevision()
		evidence.Audit.RunID = at.RunBatchID()
		evidenceJSON, err := json.Marshal(evidence)
		if err != nil {
			return fmt.Errorf("marshal grid evidence: %w", err)
		}
		objectDigest, err := at.gridObjectDigest()
		if err != nil {
			return err
		}
		requestBudget := kernel.DefaultHarnessBudget()
		requestBudget.MaxRounds = roundBudget.MaxRounds
		requestBudget.MaxToolCalls = roundBudget.MaxToolCalls
		requestBudget.MaxTotalTokens = roundBudget.MaxTotalTokens
		requestBudget.WallTimeout = roundBudget.WallTimeout
		request, err = kernel.BuildGridHarnessRequest(
			gridCtx, at.currentAIClient(), gridConfig, lang,
			requestBudget, deadline,
		)
		if err != nil {
			decision := &kernel.FullDecision{
				MarketReference: gridCtx.MarketReference.Audit(),
				HarnessSummary: &store.HarnessRunSummary{
					DecisionKind: "wait", BudgetStopReason: "prompt_budget",
				},
				Rejected: []kernel.RejectedDecision{{
					Index: 0, Action: "wait", Reason: err.Error(),
				}},
			}
			at.saveGridDecisionRecord(gridCtx, decision, err)
			return err
		}
		state = &gridCycleState{
			taskID: taskID, cycle: cycle, deadline: deadline, budget: request.Budget,
			modelRevision: at.ModelRevision(), objectDigest: objectDigest,
			objectRunID:         at.RunBatchID(),
			evidenceJSON:        evidenceJSON,
			promptInputTokens:   request.PromptInputTokens,
			promptOutputBudget:  request.PromptOutputBudget,
			promptContextWindow: request.PromptContextWindow,
		}
	}
	if at.harnessClient == nil {
		err := fmt.Errorf("grid harness client is not configured")
		decision := &kernel.FullDecision{
			MarketReference: gridCtx.MarketReference.Audit(),
			HarnessSummary: &store.HarnessRunSummary{
				DecisionKind: "failed", BudgetStopReason: "harness_unavailable",
			},
			Rejected: []kernel.RejectedDecision{{
				Index: 0, Action: "wait", Reason: err.Error(),
			}},
		}
		at.saveGridDecisionRecord(gridCtx, decision, err)
		return err
	}

	loop := &gridDecisionLoop{at: at, client: at.harnessClient, state: state}
	loopResult, loopErr := kernel.RunGridHarnessLoop(
		cycleCtx, request, at.currentAIClient(),
		kernel.DecisionLoop{Run: loop.Run, Remote: true},
	)
	outcome := kernel.ConsumeGridHarnessResult(request, loopResult, loopErr, gridConfig)
	if state.existingInput != nil {
		outcome.SystemPrompt = state.existingInput.Messages[0].Content
		if len(state.existingInput.Messages) > 1 {
			outcome.UserPrompt = state.existingInput.Messages[1].Content
		}
		outcome.PromptInputTokens = state.existingInput.PromptInputTokens
		outcome.PromptOutputBudget = state.existingInput.PromptOutputBudget
		outcome.PromptContextWindow = state.existingInput.PromptContextWindow
		outcome.MarketReference = state.resumedAudit
		if len(state.existingInput.Evidence) > 0 {
			var evidence kernel.GridMarketEvidence
			if json.Unmarshal(state.existingInput.Evidence, &evidence) == nil {
				gridCtx.MarketReference = evidence.Summary()
			}
		}
	}

	// Check if trader is stopped before executing any decisions (prevent trades after Stop())
	running = at.gridRunning()
	if !running {
		logger.Infof("[Grid] Trader stopped before decision execution, aborting grid cycle")
		return nil
	}

	if state.staleReason != "" {
		outcome.Suggestions = nil
		outcome.Rejected = append(outcome.Rejected, kernel.RejectedDecision{
			Index: 0, Action: "stale", Reason: state.staleReason,
		})
		if state.staleReason == "grid suggestion deadline expired" {
			outcome.BudgetStopReason = "stale_deadline"
		} else {
			outcome.BudgetStopReason = "stale_object"
		}
	} else if outcome.HarnessSummary != nil && !outcome.HarnessSummary.TaskDeadline.IsZero() {
		now := time.Now().UTC()
		deadline := outcome.HarnessSummary.TaskDeadline
		completed := outcome.HarnessSummary.TaskCompletedAt
		switch {
		case !deadline.After(now):
			state.staleReason = "grid suggestion deadline expired"
		case !completed.IsZero() && completed.After(deadline):
			state.staleReason = "grid suggestion completed after its deadline"
		}
		if state.staleReason != "" {
			outcome.Suggestions = nil
			outcome.Rejected = append(outcome.Rejected, kernel.RejectedDecision{
				Index: 0, Action: "stale", Reason: state.staleReason,
			})
			if state.staleReason == "grid suggestion deadline expired" {
				outcome.BudgetStopReason = "stale_deadline"
			} else {
				outcome.BudgetStopReason = "stale_deadline"
			}
		}
	}
	if outcome.MarketReference == nil {
		outcome.MarketReference = &store.MarketReferenceAudit{Selection: append([]string(nil), selection...)}
	}
	if outcome.MarketReference.StrategyVersion == 0 {
		outcome.MarketReference.StrategyVersion = at.strategyRef.Version
	}
	if outcome.MarketReference.ModelRevision == "" {
		outcome.MarketReference.ModelRevision = at.ModelRevision()
	}
	if outcome.MarketReference.RunID == 0 {
		outcome.MarketReference.RunID = at.RunBatchID()
	}
	outcome.MarketReference.TaskID = outcome.HarnessSummary.TaskID
	outcome.MarketReference.ConnectionID = outcome.HarnessSummary.ConnectionID
	outcome.MarketReference.CycleKey = outcome.HarnessSummary.CycleKey

	var applyErr error
	if gs := at.loadGridState(); gs != nil {
		gs.mu.Lock()
		gs.LastRound = nil
		gs.mu.Unlock()
	}
	if outcome.BudgetStopReason == "" && loopErr == nil {
		for i, suggestion := range outcome.Suggestions {
			currentDigest, digestErr := at.gridObjectDigestForRun(state.objectRunID)
			if digestErr != nil || currentDigest != state.objectDigest {
				reason := state.staleReason
				if reason == "" {
					reason = "grid object changed before suggestion execution"
				}
				outcome.Rejected = append(outcome.Rejected, kernel.RejectedDecision{
					Index: i, Symbol: suggestion.Symbol, Action: suggestion.Action, Reason: reason,
				})
				applyErr = errors.New(reason)
				break
			}
			if err := at.applyGridSuggestion(suggestion); err != nil {
				outcome.Rejected = append(outcome.Rejected, kernel.RejectedDecision{
					Index: i, Symbol: suggestion.Symbol, Action: suggestion.Action, Reason: err.Error(),
				})
				applyErr = err
				break
			}
			if suggestion.Action != kernel.GridActionWait {
				break
			}
		}
	}

	// Sync state with exchange
	at.syncGridState()

	// Save decision record
	decision := outcome.FullDecision()
	if applyErr != nil && decision != nil && decision.HarnessSummary != nil {
		decision.HarnessSummary.DecisionKind = "failed"
		decision.HarnessSummary.BudgetStopReason = "suggestion_rejected"
	}
	at.saveGridDecisionRecord(gridCtx, decision, loopErr)
	at.ackHarnessSummary(decision.HarnessSummary)
	if loopErr != nil {
		return loopErr
	}
	if applyErr != nil {
		return fmt.Errorf("grid suggestion rejected: %w", applyErr)
	}
	if outcome.BudgetStopReason != "" {
		return nil
	}
	if round := at.lastGridRoundSnapshot(); round != nil && round.Status != store.GridRoundSucceeded {
		return fmt.Errorf("grid round %s ended %s (accepted=%d rejected=%d unknown=%d)",
			round.RoundID, round.Status, round.AcceptedCount, round.RejectedCount, round.UnknownCount)
	}

	return nil
}

func (at *AutoTrader) gridRunning() bool {
	if at == nil {
		return false
	}
	at.isRunningMutex.RLock()
	defer at.isRunningMutex.RUnlock()
	return at.isRunning
}

func (at *AutoTrader) gridCycleContext(deadline time.Time) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	at.isRunningMutex.RLock()
	running := at.isRunning
	stopCh := at.stopMonitorCh
	at.isRunningMutex.RUnlock()
	if !running {
		cancel()
		return ctx, cancel
	}
	if stopCh != nil {
		go func() {
			select {
			case <-stopCh:
				cancel()
			case <-ctx.Done():
			}
		}()
	} else {
		go func() {
			ticker := time.NewTicker(20 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if !at.gridRunning() {
						cancel()
						return
					}
				}
			}
		}()
	}
	return ctx, cancel
}

func (at *AutoTrader) buildGridContextBefore(ctx context.Context) (*kernel.GridContext, error) {
	type result struct {
		ctx *kernel.GridContext
		err error
	}
	done := make(chan result, 1)
	builder := gridContextBuilder
	go func() {
		gridCtx, err := builder(at)
		done <- result{ctx: gridCtx, err: err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-done:
		return res.ctx, res.err
	}
}

func (at *AutoTrader) saveGridCycleWait(gridCtx *kernel.GridContext, selection []string, reason string, callErr error) error {
	if gridCtx == nil {
		return nil
	}
	if gridCtx.MarketReference == nil {
		gridCtx.MarketReference = &kernel.MarketReferenceSummary{
			Selection: append([]string(nil), selection...),
		}
	}
	decision := &kernel.FullDecision{
		MarketReference: gridCtx.MarketReference.Audit(),
		HarnessSummary: &store.HarnessRunSummary{
			DecisionKind: "wait", BudgetStopReason: reason,
		},
		Rejected: []kernel.RejectedDecision{{
			Index: 0, Action: "wait", Reason: reason,
		}},
	}
	_ = callErr
	at.saveGridDecisionRecord(gridCtx, decision, nil)
	return nil
}

// buildGridContext builds the context for AI grid decisions
func (at *AutoTrader) buildGridContext() (*kernel.GridContext, error) {
	gridConfig := at.config.StrategyConfig.GridConfig

	// Get market data
	mktData, err := market.GetWithTimeframes(gridConfig.Symbol, []string{"5m", "4h"}, "5m", 50)
	if err != nil {
		return nil, fmt.Errorf("failed to get market data: %w", err)
	}

	// Build base context from market data
	ctx := kernel.BuildGridContextFromMarketData(mktData, gridConfig)
	ctx.MarketData = mktData

	// Add grid state
	gs := at.loadGridState()
	if gs == nil {
		return nil, fmt.Errorf("grid state is unavailable")
	}
	gs.mu.RLock()
	ctx.Levels = gs.Levels
	ctx.UpperPrice = gs.UpperPrice
	ctx.LowerPrice = gs.LowerPrice
	ctx.GridSpacing = gs.GridSpacing
	ctx.IsPaused = gs.IsPaused
	ctx.TotalProfit = gs.TotalProfit
	ctx.TotalTrades = gs.TotalTrades
	ctx.WinningTrades = gs.WinningTrades
	ctx.MaxDrawdown = gs.MaxDrawdown
	ctx.DailyPnL = gs.DailyPnL

	// Count active orders and filled levels
	for _, level := range gs.Levels {
		if level.State == "pending" {
			ctx.ActiveOrderCount++
		} else if level.State == "filled" {
			ctx.FilledLevelCount++
		}
	}
	gs.mu.RUnlock()

	// Get account info
	at.applyGridAccount(ctx)

	// Get current position
	positions, err := at.trader.GetPositions()
	if err == nil {
		for _, pos := range positions {
			if sym, ok := pos["symbol"].(string); ok && sym == gridConfig.Symbol {
				if size, ok := pos["positionAmt"].(float64); ok {
					ctx.CurrentPosition = size
				}
			}
		}
	}

	return ctx, nil
}

// applyGridAccount 把账户读数填进网格上下文。读不到时保持原样：网格上下文的失败不阻断（原有行为），
// 回撤检查读不到时会打告警。
func (at *AutoTrader) applyGridAccount(ctx *kernel.GridContext) {
	account, err := types.ReadAccountBalance(at.trader)
	if err != nil {
		return
	}
	ctx.TotalEquity = account.Equity
	ctx.AvailableBalance = account.Available
	ctx.UnrealizedPnL = account.UnrealizedPnL
}

// executeGridDecision executes a single grid decision
func (at *AutoTrader) executeGridDecision(d *kernel.Decision) error {
	switch d.Action {
	case "place_buy_limit":
		return at.placeGridLimitOrder(d, "BUY")
	case "place_sell_limit":
		return at.placeGridLimitOrder(d, "SELL")
	case "cancel_order":
		return at.cancelGridOrder(d)
	case "cancel_all_orders":
		return at.cancelAllGridOrders()
	case "pause_grid":
		return at.pauseGrid(d.Reasoning)
	case "resume_grid":
		return at.resumeGrid()
	case "adjust_grid":
		return at.adjustGrid(d)
	case "hold":
		logger.Infof("[Grid] Holding current state: %s", d.Reasoning)
		return nil
	// Support standard actions for closing positions
	case "close_long":
		_, err := at.trader.CloseLong(d.Symbol, d.Quantity)
		return err
	case "close_short":
		_, err := at.trader.CloseShort(d.Symbol, d.Quantity)
		return err
	default:
		logger.Warnf("[Grid] Unknown action: %s", d.Action)
		return nil
	}
}

// IsGridStrategy returns true if current strategy is grid trading
func (at *AutoTrader) IsGridStrategy() bool {
	// strategyType is the construction-time snapshot: the kernel may clamp the
	// shared config concurrently, so the live StrategyType is only a fallback
	// for a directly constructed instance that has no snapshot.
	strategyType := at.strategyType
	if strategyType == "" && at.config.StrategyConfig != nil {
		strategyType = at.config.StrategyConfig.StrategyType
	}
	return strategyType == "grid_trading" && at.config.StrategyConfig != nil && at.config.StrategyConfig.GridConfig != nil
}

// saveGridDecisionRecord saves the grid decision to database. A failed model
// call is recorded too, with the audit's receipt status left unknown (AC-10).
func (at *AutoTrader) saveGridDecisionRecord(gridCtx *kernel.GridContext, decision *kernel.FullDecision, callErr error) {
	if at.store == nil {
		return
	}

	at.cycleNumber++

	if decision == nil {
		failed := &store.DecisionRecord{
			TraderID:     at.id,
			CycleNumber:  at.cycleNumber,
			Timestamp:    time.Now().UTC(),
			ErrorMessage: fmt.Sprintf("Failed to get grid decisions: %v", callErr),
			Success:      false,
		}
		failed.ExecutionLog = append(failed.ExecutionLog, failed.ErrorMessage)
		failed.MarketReference = at.gridReferenceAudit(gridCtx, decision, callErr)
		at.stampDecisionEvidence(failed)
		if err := at.store.Decision().LogDecision(failed); err != nil {
			logger.Warnf("[Grid] Failed to save decision record: %v", err)
		}
		return
	}

	record := &store.DecisionRecord{
		TraderID:            at.id,
		CycleNumber:         at.cycleNumber,
		Timestamp:           time.Now().UTC(),
		SystemPrompt:        decision.SystemPrompt,
		InputPrompt:         decision.UserPrompt,
		CoTTrace:            decision.CoTTrace,
		RawResponse:         decision.RawResponse,
		AIRequestDurationMs: decision.AIRequestDurationMs,
		ToolTrace:           decision.ToolTrace,
		HarnessSummary:      decision.HarnessSummary,
		Success:             true,
	}
	if callErr != nil {
		record.Success = false
		record.ErrorMessage = callErr.Error()
	}
	round := at.lastGridRoundSnapshot()
	if round != nil && round.Status != store.GridRoundSucceeded {
		record.Success = false
		record.ErrorMessage = roundReason(*round)
	}
	if decision.HarnessSummary != nil && decision.HarnessSummary.BudgetStopReason != "" {
		record.Success = false
		record.ErrorMessage = "grid wait: " + decision.HarnessSummary.BudgetStopReason
	}
	for _, rejected := range decision.Rejected {
		line := fmt.Sprintf("REJECTED grid suggestion #%d (%s %s): %s",
			rejected.Index, rejected.Action, rejected.Symbol, rejected.Reason)
		record.ExecutionLog = append(record.ExecutionLog, line)
		if len(decision.Decisions) == 0 && record.ErrorMessage == "" {
			record.Success = false
			record.ErrorMessage = rejected.Reason
		} else if decision.HarnessSummary != nil &&
			strings.HasPrefix(decision.HarnessSummary.BudgetStopReason, "stale") {
			record.Success = false
			record.ErrorMessage = rejected.Reason
		}
	}

	if len(decision.Decisions) > 0 {
		decisionJSON, _ := json.MarshalIndent(decision.Decisions, "", "  ")
		record.DecisionJSON = string(decisionJSON)

		// Convert kernel.Decision to store.DecisionAction for frontend display
		highLevel := isHighLevelGridAction(decision.Decisions)
		for i, d := range decision.Decisions {
			actionRecord := store.DecisionAction{
				Action:     d.Action,
				Symbol:     d.Symbol,
				Quantity:   d.Quantity,
				Leverage:   d.Leverage,
				Price:      d.Price,
				StopLoss:   d.StopLoss,
				TakeProfit: d.TakeProfit,
				Confidence: d.Confidence,
				Reasoning:  d.Reasoning,
				Timestamp:  time.Now().UTC(),
				Success:    record.Success,
			}
			if !highLevel && round != nil && i < len(round.Actions) {
				outcome := round.Actions[i]
				actionRecord.Success = outcome.Status == store.GridStageAccepted
				actionRecord.Error = outcome.Error
				actionRecord.OrderIDString = outcome.OrderID
				if id, parseErr := strconv.ParseInt(outcome.OrderID, 10, 64); parseErr == nil {
					actionRecord.OrderID = id
				}
			}
			record.Decisions = append(record.Decisions, actionRecord)
		}
		if highLevel && round != nil {
			for _, outcome := range round.Actions {
				actionRecord := store.DecisionAction{
					Action: outcome.Action, Timestamp: time.Now().UTC(),
					Success:       outcome.Status == store.GridStageAccepted,
					Error:         outcome.Error,
					OrderIDString: outcome.OrderID,
				}
				if id, parseErr := strconv.ParseInt(outcome.OrderID, 10, 64); parseErr == nil {
					actionRecord.OrderID = id
				}
				record.Decisions = append(record.Decisions, actionRecord)
			}
		}
	}

	roundSummary := fmt.Sprintf("Grid cycle completed with %d decisions", len(decision.Decisions))
	if round != nil {
		roundSummary = fmt.Sprintf("Grid round %s: accepted=%d rejected=%d unknown=%d",
			round.Status, round.AcceptedCount, round.RejectedCount, round.UnknownCount)
	}
	record.ExecutionLog = append(record.ExecutionLog, roundSummary)
	record.MarketReference = at.gridReferenceAudit(gridCtx, decision, callErr)

	at.stampDecisionEvidence(record)
	if record.MarketReference != nil {
		if record.MarketReference.StrategyVersion > 0 {
			record.StrategyVersion = record.MarketReference.StrategyVersion
		}
		if record.MarketReference.ModelRevision != "" {
			record.ModelRevision = record.MarketReference.ModelRevision
		}
		if record.MarketReference.RunID > 0 {
			record.RunID = record.MarketReference.RunID
		}
	}
	if err := at.store.Decision().LogDecision(record); err != nil {
		logger.Warnf("[Grid] Failed to save decision record: %v", err)
	}
}

func isHighLevelGridAction(decisions []kernel.Decision) bool {
	for _, decision := range decisions {
		switch decision.Action {
		case kernel.GridActionWait, kernel.GridActionPause, kernel.GridActionResume,
			kernel.GridActionAdjust, kernel.GridActionAdjustDirection, "hold":
			return true
		}
	}
	return false
}

// gridReferenceAudit completes ticket 11's immutable input audit with the
// Harness task identity and request receipt. Legacy direct-call tests keep the
// client-attempt classification path when no Harness summary is present.
func (at *AutoTrader) gridReferenceAudit(gridCtx *kernel.GridContext, decision *kernel.FullDecision, callErr error) *store.MarketReferenceAudit {
	var audit *store.MarketReferenceAudit
	switch {
	case decision != nil && decision.MarketReference != nil:
		copied := *decision.MarketReference
		copied.Selection = append([]string(nil), decision.MarketReference.Selection...)
		copied.Trimmed = append([]string(nil), decision.MarketReference.Trimmed...)
		copied.TrimNotes = append([]string(nil), decision.MarketReference.TrimNotes...)
		audit = &copied
	case gridCtx != nil && gridCtx.MarketReference != nil:
		audit = gridCtx.MarketReference.Audit()
	default:
		audit = &store.MarketReferenceAudit{Selection: []string{}}
	}
	_, ref, revision := at.cycleEvidence()
	if audit.StrategyVersion == 0 {
		audit.StrategyVersion = ref.Version
	}
	if audit.ModelRevision == "" {
		audit.ModelRevision = revision
	}
	if audit.RunID == 0 {
		audit.RunID = at.RunBatchID()
	}
	if decision != nil && decision.HarnessSummary != nil {
		summary := decision.HarnessSummary
		audit.TaskID = summary.TaskID
		audit.ConnectionID = summary.ConnectionID
		audit.CycleKey = summary.CycleKey
		switch {
		case summary.TaskID == "":
			if callErr != nil {
				audit.RequestStatus = kernel.ModelRequestStatus(gridCallUsage(at.currentAIClient()), callErr)
			} else {
				audit.RequestStatus = store.MarketRequestNotSent
			}
			audit.Receipt = marketRequestReceipt(audit.RequestStatus, callErr)
		case summary.UpstreamAccepts > 0:
			audit.RequestStatus = store.MarketRequestSent
			audit.Receipt = "ok"
		case callErr != nil:
			audit.RequestStatus = store.MarketRequestReceiptUnknown
			audit.Receipt = marketRequestReceipt(audit.RequestStatus, callErr)
		default:
			audit.RequestStatus = store.MarketRequestNotSent
			audit.Receipt = marketRequestReceipt(audit.RequestStatus, callErr)
		}
		return audit
	}
	if callErr != nil {
		audit.RequestStatus = kernel.ModelRequestStatus(gridCallUsage(at.currentAIClient()), callErr)
		audit.Receipt = marketRequestReceipt(audit.RequestStatus, callErr)
	} else if gridCtx != nil && gridCtx.MarketReference != nil {
		audit.RequestStatus = store.MarketRequestSent
		audit.Receipt = "ok"
	}
	return audit
}

// GridRiskInfo contains risk information for frontend display
type GridRiskInfo struct {
	CurrentLeverage     int     `json:"current_leverage"`
	EffectiveLeverage   float64 `json:"effective_leverage"`
	RecommendedLeverage int     `json:"recommended_leverage"`

	CurrentPosition float64 `json:"current_position"`
	MaxPosition     float64 `json:"max_position"`
	PositionPercent float64 `json:"position_percent"`

	LiquidationPrice    float64 `json:"liquidation_price"`
	LiquidationDistance float64 `json:"liquidation_distance"`

	RegimeLevel string `json:"regime_level"`

	ShortBoxUpper float64 `json:"short_box_upper"`
	ShortBoxLower float64 `json:"short_box_lower"`
	MidBoxUpper   float64 `json:"mid_box_upper"`
	MidBoxLower   float64 `json:"mid_box_lower"`
	LongBoxUpper  float64 `json:"long_box_upper"`
	LongBoxLower  float64 `json:"long_box_lower"`
	CurrentPrice  float64 `json:"current_price"`

	BreakoutLevel     string `json:"breakout_level"`
	BreakoutDirection string `json:"breakout_direction"`

	// Grid direction
	CurrentGridDirection  string `json:"current_grid_direction"`
	DirectionChangeCount  int    `json:"direction_change_count"`
	EnableDirectionAdjust bool   `json:"enable_direction_adjust"`
}

// GridActionOutcome is the counted result of one decision in a grid round.
type GridActionOutcome struct {
	ActionID    string `json:"action_id,omitempty"`
	OperationID string `json:"operation_id,omitempty"`
	OrderID     string `json:"order_id,omitempty"`
	Action      string `json:"action"`
	CellIndex   int    `json:"cell_index,omitempty"`
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
}

// GridRoundResult is the honest aggregate of one multi-cell decision round.
type GridRoundResult struct {
	RoundID       string              `json:"round_id"`
	Status        string              `json:"status"`
	AcceptedCount int                 `json:"accepted_count"`
	RejectedCount int                 `json:"rejected_count"`
	UnknownCount  int                 `json:"unknown_count"`
	Actions       []GridActionOutcome `json:"actions"`
}
