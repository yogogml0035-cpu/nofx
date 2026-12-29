package trader

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"nofx/kernel"
	"nofx/logger"
	"nofx/store"
	gateadapter "nofx/trader/gate"
	"nofx/trader/types"
	"time"

	"gorm.io/gorm"
)

const gridIntentCause = "grid"

var (
	errGridProtectionGap = errors.New("grid protection gap blocks further risk increase")
	errGridOrderUnknown  = errors.New("grid order outcome is unknown")
	errGridAnalysisOnly  = errors.New("grid risk write is analysis-only")
)

type gridContractSpecProvider interface {
	GetContractSpec(symbol string) (gateadapter.ContractSpec, error)
}

type gridOrderStatusProvider interface {
	GetGridOrderStatus(symbol, orderID string) (map[string]interface{}, error)
}

type gridCapabilityLimitError struct {
	capability string
	reason     string
}

func (e *gridCapabilityLimitError) Error() string {
	return fmt.Sprintf("grid capability %s unavailable: %s", e.capability, e.reason)
}

type gridCellOrderPlan struct {
	ActionID          string
	ClientOrderID     string
	GridID            string
	CellIndex         int
	Symbol            string
	OrderSide         string
	PositionSide      string
	Action            string
	Price             float64
	PriceText         string
	Quantity          float64
	Contracts         string
	Notional          float64
	RequiredMargin    float64
	PotentialLoss     float64
	RiskReserved      float64
	Leverage          int
	IsCrossMargin     bool
	PostOnly          bool
	ReduceOnly        bool
	RiskIncreasing    bool
	LifecycleID       string
	LifecycleRevision int64
}

type gridOrderFillSnapshot struct {
	TradeID      string
	Price        float64
	RawPrice     string
	Quantity     float64
	RawQuantity  string
	Fee          float64
	RawFee       string
	FeeSign      int
	FeeCurrency  string
	ExecTimeNs   int64
	Role         string
	RawCloseSize string
}

type gridOrderSnapshot struct {
	OrderID     string
	Symbol      string
	Side        string
	Status      string
	FinishAs    string
	Price       float64
	Quantity    float64
	Filled      float64
	Remaining   float64
	AvgPrice    float64
	Fee         float64
	FeeCurrency string
	Fills       []gridOrderFillSnapshot
}

// GridCapabilities reports which proofs this adapter supplies. Missing
// capabilities block the corresponding risk-increasing grid action with a
// stable reason instead of falling back to a protective order.
func (at *AutoTrader) GridCapabilities() store.GridCapabilities {
	if at == nil {
		return store.GridCapabilities{Reasons: []string{"exchange adapter is not configured"}}
	}
	return gridCapabilitiesFor(at.trader)
}

func gridCapabilitiesFor(adapter types.Trader) store.GridCapabilities {
	caps := store.GridCapabilities{}
	if adapter == nil {
		caps.Reasons = []string{"exchange adapter is not configured"}
		return caps
	}
	if _, ok := adapter.(types.GridTrader); ok {
		caps.NativeLimit = true
		caps.TargetedCancel = true
	} else {
		caps.Reasons = append(caps.Reasons, "adapter cannot prove native limit order and targeted cancel support")
	}
	if _, ok := adapter.(gridContractSpecProvider); ok {
		caps.ContractPrecision = true
	} else {
		caps.Reasons = append(caps.Reasons, "adapter cannot prove contract size and price precision")
	}
	if _, ok := adapter.(gridOrderStatusProvider); ok {
		caps.FillReadback = true
	} else {
		caps.Reasons = append(caps.Reasons, "adapter cannot read exact fills by exchange order id")
	}
	if _, ok := adapter.(types.ProtectiveOrderManager); ok {
		caps.Protection = true
	} else {
		caps.Reasons = append(caps.Reasons, "adapter cannot verify and create protective orders")
	}
	return caps
}

// GridMarginAuthorization is the deterministic decision made immediately
// before a leverage/margin-mode write or a new risk-increasing grid order.
type GridMarginAuthorization struct {
	Allowed              bool     `json:"allowed"`
	AnalysisOnly         bool     `json:"analysis_only"`
	Reasons              []string `json:"reasons,omitempty"`
	AffectedPositions    int      `json:"affected_positions"`
	OwnOpenOrders        int      `json:"own_open_orders"`
	UnresolvedOpenOrders int      `json:"unresolved_open_orders"`
	UnresolvedIntents    int      `json:"unresolved_intents"`
	RequestedLeverage    int      `json:"requested_leverage"`
	RequestedCrossMargin bool     `json:"requested_cross_margin"`
}

// AuthorizeGridMarginSettings checks every live position, open order and
// unresolved intent that a contract-level leverage or margin-mode change would
// affect. Any manual-only, unowned, conflicting or unreadable responsibility
// yields analysis-only with zero settings writes.
func (at *AutoTrader) AuthorizeGridMarginSettings(symbol string, isCross bool, leverage int) GridMarginAuthorization {
	auth := GridMarginAuthorization{
		RequestedLeverage: leverage, RequestedCrossMargin: isCross,
	}
	addReason := func(format string, args ...interface{}) {
		auth.Reasons = append(auth.Reasons, fmt.Sprintf(format, args...))
	}
	if at == nil || at.trader == nil || at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		addReason("grid configuration or adapter is unavailable")
		auth.AnalysisOnly = true
		return auth
	}
	if leverage < 1 {
		addReason("requested leverage must be positive")
	}
	if gs := at.loadGridState(); gs != nil {
		gs.mu.RLock()
		if gs.ProtectionBlocked {
			addReason("protection gap blocks further risk: %s", gs.ProtectionReason)
		}
		gs.mu.RUnlock()
	}
	if at.store == nil || at.AccountKey() == "" {
		addReason("store or verified account key is unavailable; responsibility cannot be proven")
		auth.AnalysisOnly = true
		return auth
	}
	accountKey := at.AccountKey()
	unknownExposure, err := at.store.PositionManagement().AccountExposureUnknown(accountKey)
	if err != nil {
		addReason("account exposure read failed: %v", err)
	} else if unknownExposure {
		addReason("account has unresolved exposure; new risk is blocked")
	}

	ownOrders := make(map[string]store.GridExecutionAction)
	actionStagesByIntent := make(map[string]string)
	actions, err := at.store.Grid().ListGridExecutionActions(accountKey, at.id, 0)
	if err != nil {
		addReason("grid action ownership read failed: %v", err)
	} else {
		for _, action := range actions {
			if action.OperationID != "" {
				actionStagesByIntent[action.OperationID] = action.Stage
			}
			if action.IntentID != "" {
				actionStagesByIntent[action.IntentID] = action.Stage
			}
			if action.ExchangeOrderID == "" {
				continue
			}
			switch action.Stage {
			case store.GridStageAccepted, store.GridStageOpen, store.GridStagePartiallyFilled,
				store.GridStageCancelPending, store.GridStageUnknown:
				ownOrders[action.ExchangeOrderID] = action
			}
		}
	}

	managedSides := make(map[string]bool)
	positions, err := at.trader.GetPositions()
	if err != nil {
		addReason("live positions are unreadable: %v", err)
		positions = nil
	}
	pm := at.store.PositionManagement()
	nowMs := time.Now().UTC().UnixMilli()
	for _, position := range positions {
		posSymbol := stringValue(position, "symbol", "contract")
		if positionSymbolKey(posSymbol) != positionSymbolKey(symbol) {
			continue
		}
		size := floatValue(position, "positionAmt", "position_amt", "size")
		if size == 0 {
			continue
		}
		auth.AffectedPositions++
		positionSide := strings.ToLower(stringValue(position, "side", "positionSide", "position_side"))
		if positionSide != "long" && positionSide != "short" {
			positionSide = "long"
			if size < 0 {
				positionSide = "short"
			}
		}
		lifecycle, lifecycleErr := pm.OpenLifecycleByKey(accountKey, symbol, positionSide)
		if lifecycleErr != nil {
			addReason("position %s %s lifecycle read failed: %v", positionSide, symbol, lifecycleErr)
			continue
		}
		if lifecycle == nil {
			addReason("position %s %s has no open lifecycle and may be manual or unresolved", positionSide, symbol)
			continue
		}
		if lifecycle.RestrictionActive(nowMs) {
			addReason("position %s %s is %s and cannot be changed by grid settings",
				positionSide, symbol, lifecycle.Restriction)
			continue
		}
		if lifecycle.ConflictPending || !lifecycle.ExposureKnown {
			addReason("position %s %s has unresolved responsibility", positionSide, symbol)
			continue
		}
		managed, managedErr := pm.ManagedLifecycle(at.id, symbol, positionSide)
		if managedErr != nil {
			addReason("position %s %s management lookup failed: %v", positionSide, symbol, managedErr)
			continue
		}
		if managed == nil && lifecycle.ManagerTraderID != at.id {
			addReason("position %s %s is not managed by this grid", positionSide, symbol)
			continue
		}
		managedSides[positionSide] = true
	}

	openOrders, err := at.trader.GetOpenOrders(symbol)
	if err != nil {
		addReason("open orders are unreadable: %v", err)
		openOrders = nil
	}
	visibleOwnOrders := make(map[string]bool)
	for _, order := range openOrders {
		if positionSymbolKey(order.Symbol) != positionSymbolKey(symbol) {
			continue
		}
		if _, owned := ownOrders[order.OrderID]; owned {
			visibleOwnOrders[order.OrderID] = true
			auth.OwnOpenOrders++
			continue
		}
		protectiveType := strings.ToUpper(strings.TrimSpace(order.Type))
		positionSide := strings.ToLower(strings.TrimSpace(order.PositionSide))
		if positionSide != "long" && positionSide != "short" {
			positionSide = ""
		}
		if positionSide != "" && (strings.Contains(protectiveType, "STOP") ||
			strings.Contains(protectiveType, "TAKE_PROFIT")) && managedSides[positionSide] {
			auth.OwnOpenOrders++
			continue
		}
		auth.UnresolvedOpenOrders++
		addReason("open order %s on %s is manual, another trader's or unresolved", order.OrderID, symbol)
	}

	intents, err := at.store.ExecutionIntent().ListByAccount(accountKey)
	if err != nil {
		addReason("in-flight intent read failed: %v", err)
	} else {
		for _, intent := range intents {
			if positionSymbolKey(intent.Symbol) != positionSymbolKey(symbol) {
				continue
			}
			switch intent.Stage {
			case store.IntentStagePrepared, store.IntentStageDispatching, store.IntentStageUnknown:
				auth.UnresolvedIntents++
				addReason("in-flight intent %s for %s is unresolved", intent.ID, symbol)
			case store.IntentStageSent:
				if intent.ExchangeOrderID != "" && visibleOwnOrders[intent.ExchangeOrderID] {
					continue
				}
				switch actionStagesByIntent[intent.ID] {
				case store.GridStageFilled, store.GridStageCancelled,
					store.GridStageRejected, store.GridStageFailed:
					continue
				}
				auth.UnresolvedIntents++
				addReason("in-flight intent %s for %s is unresolved", intent.ID, symbol)
			}
		}
	}
	auth.Allowed = len(auth.Reasons) == 0
	auth.AnalysisOnly = !auth.Allowed
	return auth
}

func (at *AutoTrader) gridCapabilityError(requireProtection bool) error {
	var adapter types.Trader
	if at != nil {
		adapter = at.trader
	}
	return gridCapabilityErrorFor(adapter, requireProtection)
}

func gridCapabilityErrorFor(adapter types.Trader, requireProtection bool) error {
	caps := gridCapabilitiesFor(adapter)
	var capability, reason string
	switch {
	case !caps.NativeLimit || !caps.TargetedCancel:
		capability = store.GridCapabilityNativeLimit
		reason = "adapter cannot prove native limit order and targeted cancel support"
	case !caps.ContractPrecision:
		capability = store.GridCapabilityContractPrecision
		reason = "adapter cannot prove contract size and price precision"
	case !caps.FillReadback:
		capability = store.GridCapabilityFillReadback
		reason = "adapter cannot read exact fills by exchange order id"
	case requireProtection && !caps.Protection:
		capability = store.GridCapabilityProtection
		reason = "adapter cannot verify and create protective orders"
	default:
		return nil
	}
	return &gridCapabilityLimitError{capability: capability, reason: reason}
}

func (at *AutoTrader) loadGridState() *GridState {
	if at == nil {
		return nil
	}
	at.gridStateMu.RLock()
	defer at.gridStateMu.RUnlock()
	return at.gridState
}

func (at *AutoTrader) currentGridID() string {
	gs := at.loadGridState()
	if gs == nil {
		return ""
	}
	gs.mu.Lock()
	defer gs.mu.Unlock()
	if gs.GridID != "" {
		return gs.GridID
	}
	cfg := gs.Config
	if cfg == nil || (gs.LowerPrice == 0 && gs.UpperPrice == 0) {
		return ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x1f%s\x1f%d\x1f%s\x1f%t\x1f%.17g\x1f%.17g\x1f%d\x1f%s",
		at.AccountKey(), at.id, at.RunBatchID(), positionSymbolKey(cfg.Symbol),
		cfg.UseATRBounds, gs.LowerPrice, gs.UpperPrice, cfg.GridCount, cfg.Distribution)))
	gs.GridID = "grid_" + fmt.Sprintf("%x", sum[:8])
	return gs.GridID
}

func (at *AutoTrader) gridActionID(gridID string, cell int, side string) (actionID, clientID string) {
	actionID = fmt.Sprintf("run%d:grid:%s:cell:%d:%s", at.RunBatchID(), gridID, cell, strings.ToLower(strings.TrimSpace(side)))
	sum := sha256.Sum256([]byte(actionID))
	return actionID, "g23-" + fmt.Sprintf("%x", sum[:10])
}

func (at *AutoTrader) planGridCellOrder(d *kernel.Decision, side string) (gridCellOrderPlan, error) {
	if at == nil || at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return gridCellOrderPlan{}, errors.New("grid configuration is unavailable")
	}
	if d == nil {
		return gridCellOrderPlan{}, errors.New("grid decision is nil")
	}
	cfg := at.config.StrategyConfig.GridConfig
	if positionSymbolKey(d.Symbol) != positionSymbolKey(cfg.Symbol) {
		return gridCellOrderPlan{}, fmt.Errorf("grid decision symbol %s is outside configured symbol %s", d.Symbol, cfg.Symbol)
	}
	gs := at.loadGridState()
	if gs == nil {
		return gridCellOrderPlan{}, errors.New("grid state is not initialized")
	}
	gs.mu.RLock()
	if gs.ProtectionBlocked {
		reason := gs.ProtectionReason
		gs.mu.RUnlock()
		return gridCellOrderPlan{}, fmt.Errorf("%w: %s", errGridProtectionGap, reason)
	}
	if d.LevelIndex < 0 || d.LevelIndex >= len(gs.Levels) {
		gs.mu.RUnlock()
		return gridCellOrderPlan{}, fmt.Errorf("grid level %d is out of range", d.LevelIndex)
	}
	level := gs.Levels[d.LevelIndex]
	gs.mu.RUnlock()
	if level.Side != "" && !strings.EqualFold(level.Side, side) {
		return gridCellOrderPlan{}, fmt.Errorf("grid level %d is %s, not %s", d.LevelIndex, level.Side, side)
	}
	if err := at.gridCapabilityError(true); err != nil {
		return gridCellOrderPlan{}, err
	}
	auth := at.AuthorizeGridMarginSettings(cfg.Symbol, at.config.IsCrossMargin, cfg.Leverage)
	if !auth.Allowed {
		return gridCellOrderPlan{}, fmt.Errorf("%w: %s", errGridAnalysisOnly, strings.Join(auth.Reasons, "; "))
	}
	specProvider := at.trader.(gridContractSpecProvider)
	spec, err := specProvider.GetContractSpec(cfg.Symbol)
	if err != nil {
		return gridCellOrderPlan{}, fmt.Errorf("grid contract precision unavailable: %w", err)
	}
	if err := spec.ValidateTradableForOpen(); err != nil {
		return gridCellOrderPlan{}, err
	}
	if cfg.Leverage < 1 {
		return gridCellOrderPlan{}, fmt.Errorf("grid leverage must be positive, got %d", cfg.Leverage)
	}
	if err := spec.ValidateLeverage(cfg.Leverage); err != nil {
		return gridCellOrderPlan{}, err
	}
	allocated := level.AllocatedUSD
	if allocated <= 0 && cfg.TotalInvestment > 0 && cfg.GridCount > 0 {
		allocated = cfg.TotalInvestment / float64(cfg.GridCount)
	}
	if allocated <= 0 {
		return gridCellOrderPlan{}, fmt.Errorf("grid level %d has no positive allocation", d.LevelIndex)
	}
	if level.Price <= 0 {
		return gridCellOrderPlan{}, fmt.Errorf("grid level %d has non-positive price %v", d.LevelIndex, level.Price)
	}

	align := gateadapter.PriceAlignDown
	if strings.EqualFold(side, "SELL") {
		align = gateadapter.PriceAlignUp
	}
	priceText, _, err := spec.AlignTriggerPrice(level.Price, align)
	if err != nil {
		return gridCellOrderPlan{}, err
	}
	price, err := strconv.ParseFloat(priceText, 64)
	if err != nil || price <= 0 {
		return gridCellOrderPlan{}, fmt.Errorf("grid aligned price %q is invalid", priceText)
	}
	quote, err := spec.SizeForNotional(price, allocated*float64(cfg.Leverage))
	if err != nil {
		return gridCellOrderPlan{}, err
	}
	if !quote.Orderable() {
		return gridCellOrderPlan{}, fmt.Errorf("grid level %d cannot be ordered: %s", d.LevelIndex, quote.Skip.String())
	}
	quantity, err := spec.QuantityFromContracts(quote.Contracts)
	if err != nil {
		return gridCellOrderPlan{}, err
	}
	notional := quote.Notional
	if notional <= 0 {
		notional = quantity * price
	}
	requiredMargin := notional / float64(cfg.Leverage)
	if requiredMargin > allocated+1e-9 {
		return gridCellOrderPlan{}, fmt.Errorf("grid level %d margin %.8f exceeds allocation %.8f", d.LevelIndex, requiredMargin, allocated)
	}
	feeRate := spec.TakerFeeRate
	if cfg.UseMakerOnly && spec.MakerFeeRate > 0 {
		feeRate = spec.MakerFeeRate
	}
	if feeRate <= 0 {
		feeRate = estimatedTakerFeeRate
	}
	potentialLoss := 0.0
	if cfg.StopLossPct > 0 {
		potentialLoss = notional*cfg.StopLossPct/100 + notional*feeRate
	}
	riskReserved := math.Max(requiredMargin, potentialLoss)

	used, err := at.gridRiskReservedUsage(cfg.Symbol, cfg.Leverage)
	if err != nil {
		return gridCellOrderPlan{}, fmt.Errorf("grid risk check is unresolved: %w", err)
	}
	if used+riskReserved > cfg.TotalInvestment+1e-9 {
		return gridCellOrderPlan{}, fmt.Errorf("grid risk reservation %.8f + used %.8f exceeds total investment %.8f",
			riskReserved, used, cfg.TotalInvestment)
	}

	orderSide := strings.ToUpper(strings.TrimSpace(side))
	positionSide := "long"
	action := "open_long"
	if orderSide == "SELL" {
		positionSide = "short"
		action = "open_short"
	}
	orderSide = "BUY"
	if positionSide == "short" {
		orderSide = "SELL"
	}
	gridID := at.currentGridID()
	actionID, clientID := at.gridActionID(gridID, d.LevelIndex, orderSide)
	plan := gridCellOrderPlan{
		ActionID: actionID, ClientOrderID: clientID, GridID: gridID, CellIndex: d.LevelIndex,
		Symbol: cfg.Symbol, OrderSide: orderSide, PositionSide: positionSide, Action: action,
		Price: price, PriceText: priceText, Quantity: quantity, Contracts: quote.Contracts,
		Notional: notional, RequiredMargin: requiredMargin, PotentialLoss: potentialLoss,
		RiskReserved: riskReserved, Leverage: cfg.Leverage, IsCrossMargin: at.config.IsCrossMargin,
		PostOnly: cfg.UseMakerOnly, ReduceOnly: false, RiskIncreasing: true,
	}
	if at.store != nil && at.AccountKey() != "" {
		if lifecycle, lcErr := at.store.PositionManagement().OpenLifecycleByKey(
			at.AccountKey(), cfg.Symbol, positionSide); lcErr == nil && lifecycle != nil {
			plan.LifecycleID = lifecycle.ID
			plan.LifecycleRevision = lifecycle.Revision
		}
	}
	return plan, nil
}

func (at *AutoTrader) gridRiskReservedUsage(symbol string, leverage int) (float64, error) {
	positions, err := at.trader.GetPositions()
	if err != nil {
		return 0, fmt.Errorf("read positions: %w", err)
	}
	usedMargin := 0.0
	for _, pos := range positions {
		posSymbol, _ := pos["symbol"].(string)
		if positionSymbolKey(posSymbol) != positionSymbolKey(symbol) {
			continue
		}
		size, _ := pos["positionAmt"].(float64)
		if size == 0 {
			continue
		}
		price, _ := pos["markPrice"].(float64)
		if price <= 0 {
			price, _ = pos["entryPrice"].(float64)
		}
		if price > 0 {
			usedMargin += math.Abs(size) * price / float64(leverage)
		}
	}
	openOrders, err := at.trader.GetOpenOrders(symbol)
	if err != nil {
		return 0, fmt.Errorf("read open orders: %w", err)
	}
	for _, order := range openOrders {
		if positionSymbolKey(order.Symbol) != positionSymbolKey(symbol) {
			continue
		}
		if order.Price > 0 && order.Quantity > 0 {
			usedMargin += order.Price * order.Quantity / float64(leverage)
		}
	}
	if at.store != nil && at.AccountKey() != "" {
		intents, err := at.store.ExecutionIntent().ListByAccount(at.AccountKey())
		if err != nil {
			return 0, fmt.Errorf("read in-flight intents: %w", err)
		}
		for _, intent := range intents {
			if positionSymbolKey(intent.Symbol) != positionSymbolKey(symbol) {
				continue
			}
			switch intent.Stage {
			case store.IntentStagePrepared, store.IntentStageDispatching, store.IntentStageUnknown:
				usedMargin += intent.RiskReserved
			}
		}
	}
	return usedMargin, nil
}

// ============================================================================
// Grid Order Placement and Management
// ============================================================================

// checkTotalPositionLimit checks if adding a new position would exceed total limits
// Returns: (allowed bool, currentPositionValue float64, maxAllowed float64)
func (at *AutoTrader) checkTotalPositionLimit(symbol string, additionalValue float64) (bool, float64, float64) {
	gridConfig := at.config.StrategyConfig.GridConfig

	// Calculate max allowed total position value
	// Total position should not exceed: TotalInvestment * Leverage
	maxTotalPositionValue := gridConfig.TotalInvestment * float64(gridConfig.Leverage)

	// Get current position value from exchange
	currentPositionValue := 0.0
	positions, err := at.trader.GetPositions()
	if err == nil {
		for _, pos := range positions {
			if sym, ok := pos["symbol"].(string); ok && sym == symbol {
				if size, ok := pos["positionAmt"].(float64); ok {
					if price, ok := pos["markPrice"].(float64); ok {
						currentPositionValue = math.Abs(size) * price
					} else if entryPrice, ok := pos["entryPrice"].(float64); ok {
						currentPositionValue = math.Abs(size) * entryPrice
					}
				}
			}
		}
	}

	// Also count pending orders as potential position
	pendingValue := 0.0
	if gs := at.loadGridState(); gs != nil {
		gs.mu.RLock()
		for _, level := range gs.Levels {
			if level.State == "pending" {
				pendingValue += level.OrderQuantity * level.Price
			}
		}
		gs.mu.RUnlock()
	}

	totalAfterOrder := currentPositionValue + pendingValue + additionalValue
	allowed := totalAfterOrder <= maxTotalPositionValue

	return allowed, currentPositionValue + pendingValue, maxTotalPositionValue
}

// placeGridLimitOrder places a limit order for grid trading
func (at *AutoTrader) placeGridLimitOrder(d *kernel.Decision, side string) error {
	plan, err := at.planGridCellOrder(d, side)
	if err != nil {
		return err
	}
	if at.store == nil || at.AccountKey() == "" {
		return fmt.Errorf("%w: grid order has no store or verified account key", store.ErrExecutionStale)
	}
	existing, err := at.store.Grid().LoadGridExecutionAction(plan.ActionID)
	if err != nil {
		return err
	}
	if existing != nil {
		var reconcileErr error
		if existing.ExchangeOrderID != "" {
			reconcileErr = at.reconcileGridAction(existing.ActionID)
		}
		at.syncGridActionToState(existing)
		return reconcileErr
	}
	if err := at.ensureRunningBeforeOrder(); err != nil {
		return err
	}
	action := &store.GridExecutionAction{
		ActionID: plan.ActionID, AccountKey: at.AccountKey(), TraderID: at.id,
		RunID: at.RunBatchID(), GridID: plan.GridID, CellIndex: plan.CellIndex,
		RoundID: at.currentGridRoundID(), ClientOrderID: plan.ClientOrderID,
		Symbol: plan.Symbol, Side: plan.OrderSide, Action: plan.Action,
		Stage: store.GridStageRequested, Price: plan.Price,
		RequestedQuantity: plan.Quantity, RemainingQuantity: plan.Quantity,
		RiskReserved: plan.RiskReserved, ReduceOnly: plan.ReduceOnly,
		RiskIncreasing: plan.RiskIncreasing,
	}
	if err := at.store.Grid().SaveGridExecutionAction(action); err != nil {
		return err
	}
	if err := at.appendGridAudit(action, store.GridAuditRequested, store.GridStageRequested, ""); err != nil {
		return err
	}
	grant, err := at.store.AccountExecution().Get(at.AccountKey())
	if err != nil {
		return err
	}
	if grant == nil || grant.Status != store.AccountExecutionGranted || grant.TraderID != at.id {
		return fmt.Errorf("%w: grid order has no current account execution grant", store.ErrExecutionStale)
	}

	gridTrader := at.trader.(types.GridTrader)
	var sentResult *types.LimitOrderResult
	send := func(_ context.Context, _ *store.ExecutionIntent) (DispatchSendResult, error) {
		if err := at.gridCapabilityError(true); err != nil {
			return DispatchSendResult{}, err
		}
		req := &types.LimitOrderRequest{
			Symbol: plan.Symbol, Side: plan.OrderSide, Price: plan.Price, Quantity: plan.Quantity,
			Leverage: plan.Leverage, PostOnly: plan.PostOnly, ReduceOnly: plan.ReduceOnly,
			ClientID: plan.ClientOrderID,
		}
		result, sendErr := gridTrader.PlaceLimitOrder(req)
		if sendErr != nil {
			if isUnknownProtectionOutcome(sendErr) {
				return DispatchSendResult{UnknownOutcome: true},
					fmt.Errorf("grid native limit timeout/unknown outcome: %w", sendErr)
			}
			return DispatchSendResult{}, sendErr
		}
		if result == nil || strings.TrimSpace(result.OrderID) == "" {
			return DispatchSendResult{UnknownOutcome: true},
				fmt.Errorf("grid native limit response has no confirmed exchange order id: timeout/unknown")
		}
		sentResult = result
		return DispatchSendResult{ExchangeOrderID: result.OrderID, Accepted: true}, nil
	}
	req := IntentDispatchRequest{
		Store: at.store, AccountKey: at.AccountKey(), ActionID: plan.ActionID,
		Cause: gridIntentCause, UserID: at.userID, TraderID: at.id, RunID: at.RunBatchID(),
		Epoch: grant.Epoch, StrategyVersion: at.AdoptedStrategy().Version,
		ModelRevision: at.ModelRevision(), Symbol: plan.Symbol,
		Side: plan.PositionSide, Action: plan.Action,
		LifecycleID: plan.LifecycleID, LifecycleRevision: plan.LifecycleRevision,
		AuthorizationMode: store.IntentAuthAutonomous, Quantity: plan.Quantity,
		RiskBounded: true, RiskReserved: plan.RiskReserved,
		ExpectedPosition: plan.Symbol + "/" + plan.PositionSide,
	}
	outcome, dispatchErr := DefaultExecutionCoordinator().Dispatch(context.Background(), req, send)
	if dispatchErr != nil {
		if outcome.Intent != nil {
			action.IntentID = outcome.Intent.ID
			action.OperationID = outcome.Intent.ID
			action.ExchangeOrderID = outcome.Intent.ExchangeOrderID
			action.Stage = gridStageForIntent(outcome.Intent.Stage)
			action.Reason = dispatchErr.Error()
			if action.Stage == store.GridStageUnknown {
				if gs := at.loadGridState(); gs != nil {
					gs.mu.Lock()
					if gs.Actions == nil {
						gs.Actions = make(map[string]*store.GridExecutionAction)
					}
					gs.Actions[action.ActionID] = action
					gs.mu.Unlock()
				}
			}
			_ = at.store.Grid().SaveGridExecutionAction(action)
			_ = at.appendGridAudit(action, store.GridAuditFinal, action.Stage, dispatchErr.Error())
		} else {
			action.Stage = store.GridStageRejected
			action.Reason = dispatchErr.Error()
			_ = at.store.Grid().SaveGridExecutionAction(action)
			_ = at.appendGridAudit(action, store.GridAuditFinal, store.GridStageRejected, dispatchErr.Error())
		}
		return fmt.Errorf("grid native limit intent failed: %w", dispatchErr)
	}

	action.IntentID = outcome.Intent.ID
	action.OperationID = outcome.Intent.ID
	action.ExchangeOrderID = outcome.Intent.ExchangeOrderID
	action.Stage = store.GridStageAccepted
	if sentResult != nil && sentResult.Status != "" {
		action.Reason = "exchange returned status " + sentResult.Status
	}
	if err := at.store.Grid().SaveGridExecutionAction(action); err != nil {
		return err
	}
	if err := at.appendGridAudit(action, store.GridAuditAccepted, store.GridStageAccepted, action.Reason); err != nil {
		return err
	}
	at.syncGridActionToState(action)
	logger.Infof("[Grid] Accepted native limit %s %s at %s, qty=%.8f, cell=%d, orderID=%s",
		action.Side, action.Symbol, plan.PriceText, plan.Quantity, plan.CellIndex, action.ExchangeOrderID)
	if err := at.reconcileGridAction(action.ActionID); err != nil {
		return err
	}
	return nil
}

// cancelGridOrder cancels a specific grid order
func (at *AutoTrader) cancelGridOrder(d *kernel.Decision) error {
	if d == nil || strings.TrimSpace(d.OrderID) == "" {
		return errors.New("grid cancel needs a confirmed external order id")
	}
	if at.store == nil || at.AccountKey() == "" {
		return fmt.Errorf("%w: grid cancel has no store or verified account key", store.ErrExecutionStale)
	}
	action, err := at.store.Grid().FindGridExecutionActionByOrder(at.AccountKey(), at.id, d.OrderID)
	if err != nil {
		return err
	}
	if action == nil {
		return fmt.Errorf("grid order %s does not belong to this trader and account; refusing cancel", d.OrderID)
	}
	if positionSymbolKey(action.Symbol) != positionSymbolKey(d.Symbol) || action.RunID != at.RunBatchID() {
		return fmt.Errorf("grid order %s is outside the current run or contract; refusing cancel", d.OrderID)
	}
	return at.cancelGridAction(action.ActionID)
}

func (at *AutoTrader) currentGridRoundID() string {
	return fmt.Sprintf("run%d:cycle%d:grid:%s", at.RunBatchID(), at.cycleNumber, at.currentGridID())
}

func (at *AutoTrader) appendGridAudit(action *store.GridExecutionAction, phase, status, reason string) error {
	if at == nil || at.store == nil || action == nil {
		return nil
	}
	return at.store.Grid().AppendGridActionAudit(&store.GridActionAudit{
		ActionID: action.ActionID, RoundID: action.RoundID,
		OperationID: action.OperationID, ExchangeOrderID: action.ExchangeOrderID,
		Phase: phase, Status: status, Price: action.Price,
		Quantity: action.RequestedQuantity, FilledQuantity: action.FilledQuantity,
		RemainingQuantity: action.RemainingQuantity, Fee: action.Fee, Reason: reason,
	})
}

func gridStageForIntent(stage string) string {
	switch stage {
	case store.IntentStagePrepared, store.IntentStageDispatching:
		return store.GridStageRequested
	case store.IntentStageSent:
		return store.GridStageAccepted
	case store.IntentStageConfirmed:
		return store.GridStageFilled
	case store.IntentStageUnknown:
		return store.GridStageUnknown
	case store.IntentStageCancelled:
		return store.GridStageCancelled
	case store.IntentStageFailed, store.IntentStageNotSent:
		return store.GridStageRejected
	default:
		return store.GridStageUnknown
	}
}

func (at *AutoTrader) syncGridActionToState(action *store.GridExecutionAction) {
	gs := at.loadGridState()
	if gs == nil || action == nil {
		return
	}
	gs.mu.Lock()
	defer gs.mu.Unlock()
	if gs.Actions == nil {
		gs.Actions = make(map[string]*store.GridExecutionAction)
	}
	if gs.OrderBook == nil {
		gs.OrderBook = make(map[string]int)
	}
	copied := *action
	gs.Actions[action.ActionID] = &copied
	if action.CellIndex < 0 || action.CellIndex >= len(gs.Levels) {
		return
	}
	level := &gs.Levels[action.CellIndex]
	pending := action.Stage == store.GridStageRequested || action.Stage == store.GridStageAccepted ||
		action.Stage == store.GridStageOpen || action.Stage == store.GridStagePartiallyFilled ||
		action.Stage == store.GridStageCancelPending || action.Stage == store.GridStageCancelFailed ||
		action.Stage == store.GridStageUnknown
	switch {
	case pending && action.ExchangeOrderID != "":
		level.State = "pending"
		level.OrderID = action.ExchangeOrderID
		level.OrderQuantity = action.RequestedQuantity
		gs.OrderBook[action.ExchangeOrderID] = action.CellIndex
	case action.Stage == store.GridStageFilled || (action.Stage == store.GridStageCancelled && action.FilledQuantity > 0):
		level.State = "filled"
		level.OrderID = ""
		level.OrderQuantity = action.RequestedQuantity
		level.PositionSize = action.FilledQuantity
		if level.PositionEntry <= 0 {
			level.PositionEntry = action.Price
		}
		delete(gs.OrderBook, action.ExchangeOrderID)
	case action.Stage == store.GridStageCancelled || action.Stage == store.GridStageRejected || action.Stage == store.GridStageFailed:
		if level.OrderID == "" || level.OrderID == action.ExchangeOrderID {
			level.State = "empty"
			level.OrderID = ""
			level.OrderQuantity = 0
		}
		delete(gs.OrderBook, action.ExchangeOrderID)
	}
}

func (at *AutoTrader) cancelGridAction(actionID string) error {
	return at.cancelGridActionMode(actionID, true)
}

func (at *AutoTrader) cancelGridActionMode(actionID string, protect bool) error {
	return at.cancelGridActionWithTrader(actionID, at.trader, protect)
}

func (at *AutoTrader) cancelGridActionWithTrader(actionID string, adapter types.Trader, protect bool) error {
	if adapter == nil {
		adapter = at.trader
	}
	action, err := at.store.Grid().LoadGridExecutionAction(actionID)
	if err != nil {
		return err
	}
	if action == nil {
		return fmt.Errorf("grid action %s was not found", actionID)
	}
	if action.ExchangeOrderID == "" {
		return fmt.Errorf("grid action %s has no confirmed external order id", actionID)
	}
	if action.Stage == store.GridStageFilled || action.Stage == store.GridStageCancelled ||
		action.Stage == store.GridStageRejected || action.Stage == store.GridStageFailed {
		return nil
	}
	if err := gridCapabilityErrorFor(adapter, false); err != nil {
		return err
	}
	openOrders, err := adapter.GetOpenOrders(action.Symbol)
	if err != nil {
		action.Stage = store.GridStageCancelPending
		action.Reason = "open order lookup failed: " + err.Error()
		_ = at.store.Grid().SaveGridExecutionAction(action)
		_ = at.appendGridAudit(action, store.GridAuditFinal, store.GridCancelStatusPending, action.Reason)
		return fmt.Errorf("grid cancel cannot verify order %s: %w", action.ExchangeOrderID, err)
	}
	stillOpen := false
	for _, order := range openOrders {
		if order.OrderID == action.ExchangeOrderID {
			stillOpen = true
			if !strings.EqualFold(order.Symbol, action.Symbol) && positionSymbolKey(order.Symbol) != positionSymbolKey(action.Symbol) {
				return fmt.Errorf("grid cancel order %s contract mismatch", action.ExchangeOrderID)
			}
			break
		}
	}
	if !stillOpen {
		reconcileErr := at.reconcileGridActionWithTrader(actionID, adapter, protect)
		updated, _ := at.store.Grid().LoadGridExecutionAction(actionID)
		if updated != nil && (updated.Stage == store.GridStageCancelled || updated.Stage == store.GridStageFilled) {
			return gridCancelReconcileError(updated, reconcileErr)
		}
		action.Stage = store.GridStageCancelPending
		action.Reason = "open order is absent and readback did not prove a final state"
		if reconcileErr != nil {
			action.Reason += ": " + reconcileErr.Error()
		}
		_ = at.store.Grid().SaveGridExecutionAction(action)
		_ = at.appendGridAudit(action, store.GridAuditFinal, store.GridCancelStatusPending, action.Reason)
		return fmt.Errorf("%w: grid order %s disappeared without a proven cancel result",
			errGridOrderUnknown, action.ExchangeOrderID)
	}

	previousStage := action.Stage
	action.Stage = store.GridStageCancelPending
	if err := at.store.Grid().SaveGridExecutionAction(action); err != nil {
		return err
	}
	if err := at.appendGridAudit(action, store.GridAuditCancelRequested, store.GridCancelStatusPending, ""); err != nil {
		return err
	}
	gridTrader := adapter.(types.GridTrader)
	cancelErr := gridTrader.CancelOrder(action.Symbol, action.ExchangeOrderID)
	if cancelErr != nil {
		unknown := isUnknownProtectionOutcome(cancelErr)
		stage := store.GridStageCancelFailed
		status := store.GridCancelStatusFailed
		if unknown {
			stage = store.GridStageCancelPending
			status = store.GridCancelStatusPending
		}
		_ = at.appendGridAudit(action, store.GridAuditFinal, status, cancelErr.Error())
		reconcileErr := at.reconcileGridActionWithTrader(actionID, adapter, protect)
		updated, _ := at.store.Grid().LoadGridExecutionAction(actionID)
		if updated != nil && (updated.Stage == store.GridStageCancelled || updated.Stage == store.GridStageFilled) {
			return gridCancelReconcileError(updated, reconcileErr)
		}
		updatedStage := stage
		if updated != nil {
			updated.Stage = updatedStage
			if updated.Reason == "" {
				updated.Reason = cancelErr.Error()
			}
			_ = at.store.Grid().SaveGridExecutionAction(updated)
		}
		if reconcileErr != nil {
			return fmt.Errorf("grid cancel failed and readback is unresolved: %v; %w",
				cancelErr, reconcileErr)
		}
		return fmt.Errorf("failed to cancel grid order %s: %w", action.ExchangeOrderID, cancelErr)
	}
	if err := at.appendGridAudit(action, store.GridAuditCancelAccepted, store.GridStageAccepted, ""); err != nil {
		return err
	}
	if reconcileErr := at.reconcileGridActionWithTrader(actionID, adapter, protect); reconcileErr != nil {
		updated, _ := at.store.Grid().LoadGridExecutionAction(actionID)
		if updated != nil && (updated.Stage == store.GridStageCancelled || updated.Stage == store.GridStageFilled) {
			return gridCancelReconcileError(updated, reconcileErr)
		}
		if updated != nil {
			updated.Stage = store.GridStageCancelPending
			updated.Reason = "cancel accepted but final readback is unresolved: " + reconcileErr.Error()
			_ = at.store.Grid().SaveGridExecutionAction(updated)
			_ = at.appendGridAudit(updated, store.GridAuditFinal, store.GridCancelStatusPending, updated.Reason)
		}
		return fmt.Errorf("grid cancel accepted but final status is unknown: %w", reconcileErr)
	}
	updated, err := at.store.Grid().LoadGridExecutionAction(actionID)
	if err != nil {
		return err
	}
	if updated == nil || (updated.Stage != store.GridStageCancelled && updated.Stage != store.GridStageFilled) {
		if updated != nil {
			updated.Stage = store.GridStageCancelPending
			updated.Reason = "cancel accepted but exchange still reports the order active"
			_ = at.store.Grid().SaveGridExecutionAction(updated)
			_ = at.appendGridAudit(updated, store.GridAuditFinal, store.GridCancelStatusPending, updated.Reason)
		}
		return fmt.Errorf("grid cancel was accepted but order %s is still active", action.ExchangeOrderID)
	}
	_ = previousStage
	return nil
}

func gridCancelReconcileError(action *store.GridExecutionAction, reconcileErr error) error {
	if reconcileErr == nil {
		return nil
	}
	return fmt.Errorf("grid order %s reached %s during cancel race, but reconcile/protection failed: %w",
		action.ExchangeOrderID, action.Stage, reconcileErr)
}

func (at *AutoTrader) reconcileGridAction(actionID string) error {
	return at.reconcileGridActionMode(actionID, true)
}

func (at *AutoTrader) reconcileGridActionMode(actionID string, protect bool) error {
	return at.reconcileGridActionWithTrader(actionID, at.trader, protect)
}

func (at *AutoTrader) reconcileGridActionWithTrader(actionID string, adapter types.Trader, protect bool) error {
	if adapter == nil {
		adapter = at.trader
	}
	action, err := at.store.Grid().LoadGridExecutionAction(actionID)
	if err != nil {
		return err
	}
	if action == nil || action.ExchangeOrderID == "" {
		return fmt.Errorf("grid action %s has no exchange order id", actionID)
	}
	if err := gridCapabilityErrorFor(adapter, false); err != nil {
		return err
	}
	provider := adapter.(gridOrderStatusProvider)
	rawStatus, err := provider.GetGridOrderStatus(action.Symbol, action.ExchangeOrderID)
	if err != nil {
		action.Reason = "order readback failed: " + err.Error()
		_ = at.store.Grid().SaveGridExecutionAction(action)
		_ = at.appendGridAudit(action, store.GridAuditFinal, store.GridStageUnknown, action.Reason)
		return fmt.Errorf("grid order %s readback failed: %w", action.ExchangeOrderID, err)
	}
	snapshot, err := parseGridOrderSnapshot(action, rawStatus)
	if err != nil {
		action.Reason = "order readback is unreadable: " + err.Error()
		_ = at.store.Grid().SaveGridExecutionAction(action)
		_ = at.appendGridAudit(action, store.GridAuditFinal, store.GridStageUnknown, action.Reason)
		return err
	}
	newFills, err := at.applyGridOrderFills(action, snapshot)
	if err != nil {
		action.Reason = "fill ledger write failed: " + err.Error()
		_ = at.store.Grid().SaveGridExecutionAction(action)
		return err
	}
	oldStage := action.Stage
	stage := gridStageFromSnapshot(snapshot)
	if (oldStage == store.GridStageCancelPending || oldStage == store.GridStageCancelFailed) &&
		(stage == store.GridStageOpen || stage == store.GridStagePartiallyFilled) {
		stage = oldStage
	}
	action.Stage = stage
	action.Price = pickPositive(snapshot.Price, action.Price)
	action.ExchangeOrderID = pickString(snapshot.OrderID, action.ExchangeOrderID)
	if snapshot.Quantity > 0 {
		action.RequestedQuantity = snapshot.Quantity
	}
	action.FilledQuantity = snapshot.Filled
	action.RemainingQuantity = snapshot.Remaining
	if stage == store.GridStageCancelled || stage == store.GridStageFilled ||
		stage == store.GridStageRejected || stage == store.GridStageFailed {
		action.RemainingQuantity = 0
	} else if action.RemainingQuantity <= 0 {
		action.RemainingQuantity = math.Max(0, action.RequestedQuantity-action.FilledQuantity)
	}
	action.Fee = snapshot.Fee
	action.FeeCurrency = snapshot.FeeCurrency
	action.Reason = ""
	if err := at.store.Grid().SaveGridExecutionAction(action); err != nil {
		return err
	}
	if oldStage != stage || newFills > 0 {
		_ = at.appendGridAudit(action, store.GridAuditFinal, stage, snapshot.Status)
	}
	at.syncGridActionToState(action)
	if protect && snapshot.Filled > 0 {
		if protectErr := at.verifyAndProtectGridFill(action, snapshot, adapter); protectErr != nil {
			action.Reason = protectErr.Error()
			_ = at.store.Grid().SaveGridExecutionAction(action)
			_ = at.appendGridAudit(action, store.GridAuditFinal, stage, action.Reason)
			at.syncGridActionToState(action)
			return protectErr
		}
	}
	return nil
}

func gridStageFromSnapshot(snapshot gridOrderSnapshot) string {
	status := strings.ToUpper(strings.TrimSpace(snapshot.Status))
	switch status {
	case "FILLED", "CONFIRMED", "CLOSED":
		return store.GridStageFilled
	case "CANCELED", "CANCELLED", "EXPIRED":
		return store.GridStageCancelled
	case "REJECTED", "FAILED", "NOT_SENT":
		return store.GridStageRejected
	case "PARTIALLY_FILLED", "PARTIAL":
		return store.GridStagePartiallyFilled
	case "NEW", "OPEN":
		if snapshot.Filled > 0 && snapshot.Remaining > 0 {
			return store.GridStagePartiallyFilled
		}
		return store.GridStageOpen
	}
	switch {
	case snapshot.Filled > 0 && snapshot.Remaining <= 0:
		return store.GridStageFilled
	case snapshot.Filled > 0:
		return store.GridStagePartiallyFilled
	case snapshot.Remaining > 0:
		return store.GridStageOpen
	default:
		return store.GridStageUnknown
	}
}

func parseGridOrderSnapshot(action *store.GridExecutionAction, raw map[string]interface{}) (gridOrderSnapshot, error) {
	if raw == nil {
		return gridOrderSnapshot{}, errors.New("grid order status is empty")
	}
	snapshot := gridOrderSnapshot{
		OrderID: action.ExchangeOrderID, Symbol: action.Symbol,
		Side: stringValue(raw, "side"), Status: stringValue(raw, "status"),
		FinishAs:    stringValue(raw, "finishAs", "finish_as"),
		FeeCurrency: stringValue(raw, "feeCurrency", "fee_currency"),
	}
	if value := stringValue(raw, "orderId", "order_id"); value != "" && value != action.ExchangeOrderID {
		return gridOrderSnapshot{}, fmt.Errorf("order id readback %s does not match confirmed id %s", value, action.ExchangeOrderID)
	}
	if value := stringValue(raw, "symbol", "contract"); value != "" && positionSymbolKey(value) != positionSymbolKey(action.Symbol) {
		return gridOrderSnapshot{}, fmt.Errorf("order contract readback %s does not match %s", value, action.Symbol)
	}
	snapshot.Price = floatValue(raw, "price", "orderPrice", "order_price")
	snapshot.Quantity = floatValue(raw, "quantity", "origQty", "amount")
	snapshot.Filled = floatValue(raw, "executedQty", "executed_qty", "filledQty", "filled_quantity")
	snapshot.Remaining = floatValue(raw, "remainingQty", "remaining_qty", "remaining")
	snapshot.AvgPrice = floatValue(raw, "avgPrice", "avg_price", "fillPrice", "fill_price")
	if snapshot.AvgPrice <= 0 {
		snapshot.AvgPrice = snapshot.Price
	}
	snapshot.Fee = signedFloatValue(raw, "commission", "fee")
	if snapshot.FeeCurrency == "" {
		snapshot.FeeCurrency = "USDT"
	}
	snapshot.Fills = parseGridOrderFills(raw)
	if len(snapshot.Fills) > 0 {
		total := 0.0
		for _, fill := range snapshot.Fills {
			total += fill.Fee
		}
		snapshot.Fee = total
	}
	if snapshot.Filled <= 0 && len(snapshot.Fills) > 0 {
		for _, fill := range snapshot.Fills {
			snapshot.Filled += fill.Quantity
		}
	}
	if snapshot.Quantity <= 0 && snapshot.Filled+snapshot.Remaining > 0 {
		snapshot.Quantity = snapshot.Filled + snapshot.Remaining
	}
	if snapshot.Quantity > 0 && snapshot.Remaining == 0 && snapshot.Status != "FILLED" && snapshot.Status != "CANCELED" && snapshot.Status != "CANCELLED" {
		if snapshot.Filled > 0 {
			snapshot.Remaining = math.Max(0, snapshot.Quantity-snapshot.Filled)
		}
	}
	if snapshot.Filled < 0 || snapshot.Remaining < 0 {
		return gridOrderSnapshot{}, errors.New("negative grid order quantity in readback")
	}
	return snapshot, nil
}

func parseGridOrderFills(raw map[string]interface{}) []gridOrderFillSnapshot {
	var maps []map[string]interface{}
	switch value := raw["fills"].(type) {
	case []map[string]interface{}:
		maps = value
	case []interface{}:
		for _, item := range value {
			if entry, ok := item.(map[string]interface{}); ok {
				maps = append(maps, entry)
			}
		}
	}
	result := make([]gridOrderFillSnapshot, 0, len(maps))
	for _, item := range maps {
		fill := gridOrderFillSnapshot{
			TradeID:      stringValue(item, "tradeId", "trade_id", "id"),
			Price:        floatValue(item, "price", "fillPrice"),
			Quantity:     floatValue(item, "quantity", "qty", "executedQty", "size"),
			RawPrice:     stringValue(item, "rawPrice", "raw_price"),
			RawQuantity:  stringValue(item, "rawQuantity", "raw_quantity"),
			RawFee:       stringValue(item, "rawFee", "raw_fee"),
			FeeCurrency:  stringValue(item, "feeCurrency", "fee_currency"),
			Role:         stringValue(item, "role"),
			RawCloseSize: stringValue(item, "rawCloseSize", "raw_close_size", "closeSize", "close_size"),
		}
		if fill.FeeCurrency == "" {
			fill.FeeCurrency = "USDT"
		}
		fill.Fee = signedFloatValue(item, "fee", "commission")
		if sign, ok := intValue(item, "feeSign", "fee_sign"); ok && sign != 0 {
			fill.FeeSign = int(sign)
		} else if fill.Fee < 0 {
			fill.FeeSign = -1
		} else if fill.Fee > 0 {
			fill.FeeSign = 1
		}
		if execNs, ok := intValue(item, "execTimeNs", "exec_time_ns"); ok && execNs > 0 {
			fill.ExecTimeNs = execNs
		} else if created, ok := floatValueOK(item, "time", "createTime", "create_time"); ok && created > 0 {
			seconds := int64(created)
			nanos := int64(math.Round((created - float64(seconds)) * 1e9))
			fill.ExecTimeNs = seconds*int64(time.Second) + nanos
		}
		if fill.TradeID == "" {
			continue
		}
		result = append(result, fill)
	}
	return result
}

func (at *AutoTrader) applyGridOrderFills(action *store.GridExecutionAction, snapshot gridOrderSnapshot) (int, error) {
	if len(snapshot.Fills) == 0 {
		return 0, nil
	}
	rawFills := make([]store.RawFill, 0, len(snapshot.Fills))
	nowMs := time.Now().UTC().UnixMilli()
	orderSide := "BUY"
	if action.Side == "SELL" {
		orderSide = "SELL"
	}
	for _, fill := range snapshot.Fills {
		if strings.TrimSpace(fill.TradeID) == "" || fill.Quantity <= 0 || fill.Price <= 0 {
			return 0, fmt.Errorf("grid fill %q has invalid id/price/quantity", fill.TradeID)
		}
		feeCurrency := fill.FeeCurrency
		if feeCurrency == "" {
			feeCurrency = snapshot.FeeCurrency
		}
		if feeCurrency == "" {
			feeCurrency = "USDT"
		}
		feeSign := fill.FeeSign
		feeSigned := fill.Fee
		if feeSign == 0 {
			if feeSigned < 0 {
				feeSign = -1
			} else {
				feeSign = 1
			}
		}
		if feeSigned == 0 {
			feeSigned = 0
		}
		feeMagnitude := math.Abs(feeSigned)
		rawFee := fill.RawFee
		if rawFee == "" {
			rawFee = strconv.FormatFloat(feeSigned, 'f', -1, 64)
		}
		rawQuantity := fill.RawQuantity
		if rawQuantity == "" {
			rawQuantity = strconv.FormatFloat(fill.Quantity, 'f', -1, 64)
		}
		rawPrice := fill.RawPrice
		if rawPrice == "" {
			rawPrice = strconv.FormatFloat(fill.Price, 'f', -1, 64)
		}
		execNs := fill.ExecTimeNs
		if execNs <= 0 {
			execNs = nowMs * int64(time.Millisecond)
		}
		rawFills = append(rawFills, store.RawFill{
			ExchangeID: at.exchangeID, ExchangeType: at.exchange, AccountKey: action.AccountKey,
			Symbol: action.Symbol, ExchangeOrderID: action.ExchangeOrderID,
			ExchangeTradeID: fill.TradeID, Side: orderSide, Price: fill.Price, RawPrice: rawPrice,
			Quantity: fill.Quantity, RawQuantity: rawQuantity, RawCloseSize: fill.RawCloseSize,
			Fee: feeMagnitude, RawFee: rawFee, FeeSign: feeSign, FeeAsset: feeCurrency,
			ExecTimeNs: execNs, OrderType: "LIMIT", OrderAction: action.Action,
			Role: fill.Role, RunID: action.RunID, StrategyVersion: at.AdoptedStrategy().Version,
			Legs: []store.RawFillLeg{{
				Index: 0, Action: action.Action, Quantity: fill.Quantity, RawQuantity: rawQuantity,
				Fee: feeSigned, RawFee: rawFee,
			}},
		})
	}
	ledger := at.store.EvidenceLedger()
	stream := "grid_order:" + action.ExchangeOrderID
	cursor, err := ledger.BeginFillSync(at.exchangeID, action.AccountKey, stream, nowMs)
	if err != nil {
		return 0, err
	}
	page := store.FillPage{
		ExchangeID: at.exchangeID, AccountKey: action.AccountKey, Stream: stream,
		Limit: len(rawFills), PageReturned: len(rawFills), Final: true,
		Trades: rawFills, Cursor: cursor,
	}
	page.Link = func(tx *gorm.DB, applied store.AppliedFill) error {
		intents := store.NewExecutionIntentStore(tx)
		intent, err := intents.GetByExchangeOrderID(action.AccountKey, action.TraderID, action.ExchangeOrderID)
		if err != nil {
			return err
		}
		if intent == nil {
			return fmt.Errorf("grid fill %s has no execution intent for order %s",
				applied.Fill.ExchangeTradeID, action.ExchangeOrderID)
		}
		quantity := applied.Fill.Quantity
		fee := -math.Abs(applied.Fill.Commission)
		for _, leg := range applied.Legs {
			if leg.Action == action.Action {
				quantity, fee = leg.Quantity, leg.Fee
				break
			}
		}
		partial := snapshot.Filled+1e-12 < action.RequestedQuantity
		_, err = intents.ReconcileFillAccumulateTx(tx, intent.ID, action.ExchangeOrderID,
			applied.Fill.ExchangeTradeID, quantity, applied.Fill.Price, fee,
			applied.Fill.CommissionAsset, partial)
		return err
	}
	result, err := ledger.ApplyFillPage(page)
	if err != nil {
		return 0, err
	}
	return result.NewFills, nil
}

func (at *AutoTrader) verifyAndProtectGridFill(action *store.GridExecutionAction, snapshot gridOrderSnapshot, adapter types.Trader) error {
	if adapter == nil {
		adapter = at.trader
	}
	netQuantity, entryPrice, markPrice, err := at.gridNetPosition(adapter, action.Symbol)
	if err != nil {
		return at.recordGridProtectionGap(adapter, action, "", 0, types.PositionProtection{}, "position read failed: "+err.Error())
	}
	if netQuantity == 0 {
		return at.recordGridProtectionCheck(action, "", 0, types.PositionProtection{}, false, false, "position absent after fill", "")
	}
	side := "long"
	if netQuantity < 0 {
		side = "short"
		netQuantity = -netQuantity
	}
	if entryPrice <= 0 {
		entryPrice = pickPositive(snapshot.AvgPrice, action.Price)
	}
	if markPrice <= 0 {
		markPrice = entryPrice
	}
	if at.store != nil && at.AccountKey() != "" {
		now := time.Now().UTC().UnixMilli()
		pm := at.store.PositionManagement()
		lifecycle, observeErr := pm.ObservePosition(
			at.AccountKey(), action.Symbol, side, netQuantity, entryPrice, markPrice, now,
			store.LifecycleOriginSelf, 0, now)
		if observeErr == nil && lifecycle != nil {
			managed, managedErr := pm.ManagedLifecycle(at.id, action.Symbol, side)
			if managedErr == nil && managed == nil {
				_ = pm.OpenPeriod(&store.PositionManagementPeriod{
					LifecycleID: lifecycle.ID, AccountKey: at.AccountKey(), TraderID: at.id,
					UserID: at.userID, StartedAt: now, Origin: store.LifecycleOriginSelf,
					Authorization: "grid", MarkPrice: markPrice, MarkTime: now, MarkQuantity: netQuantity,
				})
			}
		}
	}
	manager, ok := adapter.(types.ProtectiveOrderManager)
	if !ok {
		return at.recordGridProtectionGap(adapter, action, side, netQuantity, types.PositionProtection{},
			"adapter cannot verify or create protection")
	}
	protection, err := manager.PositionProtection(action.Symbol, side)
	if err != nil {
		return at.recordGridProtectionGap(adapter, action, side, netQuantity, types.PositionProtection{},
			"protection read failed: "+err.Error())
	}
	if protection.Status == types.ProtectionStatusBothActive && protection.CoverageValid && protection.Known {
		return at.recordGridProtectionCheck(action, side, netQuantity, protection, protection.CoverageValid, false,
			protection.Reason, "verified_protection")
	}
	fillPrice := pickPositive(snapshot.AvgPrice, action.Price)
	stopLoss, takeProfit, targetErr := at.gridProtectionTargets(side, fillPrice)
	if targetErr != nil {
		return at.recordGridProtectionGap(adapter, action, side, netQuantity, protection, targetErr.Error())
	}
	balance, balanceErr := types.ReadAccountBalance(adapter)
	principal := at.initialBalance
	if balanceErr == nil && balance.Principal > 0 {
		principal = balance.Principal
	}
	if principal <= 0 && at.config.StrategyConfig != nil && at.config.StrategyConfig.GridConfig != nil {
		principal = at.config.StrategyConfig.GridConfig.TotalInvestment
	}
	if principal <= 0 {
		return at.recordGridProtectionGap(adapter, action, side, netQuantity, protection,
			"principal unavailable for protection loss cap")
	}
	var updateErr error
	if protection.StopLoss <= 0 {
		result, err := manager.UpdateProtection(types.ProtectionUpdateRequest{
			Symbol: action.Symbol, Side: side, Kind: types.ProtectionStopLoss,
			Price: stopLoss, Principal: principal, MaxLossPercent: kernel.MaxLossPercentOfPrincipal,
		})
		if err != nil {
			updateErr = err
		} else if result.NewPrice > 0 {
			protection.StopLoss = result.NewPrice
		}
	}
	if updateErr == nil && protection.TakeProfit <= 0 {
		result, err := manager.UpdateProtection(types.ProtectionUpdateRequest{
			Symbol: action.Symbol, Side: side, Kind: types.ProtectionTakeProfit,
			Price: takeProfit, Principal: principal, MaxLossPercent: kernel.MaxLossPercentOfPrincipal,
		})
		if err != nil {
			updateErr = err
		} else if result.NewPrice > 0 {
			protection.TakeProfit = result.NewPrice
		}
	}
	if updateErr != nil {
		return at.recordGridProtectionGap(adapter, action, side, netQuantity, protection,
			"protection update failed: "+updateErr.Error())
	}
	protection, err = manager.PositionProtection(action.Symbol, side)
	if err != nil {
		return at.recordGridProtectionGap(adapter, action, side, netQuantity, types.PositionProtection{},
			"post-protection read failed: "+err.Error())
	}
	if protection.Status == types.ProtectionStatusBothActive && protection.CoverageValid && protection.Known {
		return at.recordGridProtectionCheck(action, side, netQuantity, protection, protection.CoverageValid, false,
			protection.Reason, "created_protection")
	}
	return at.recordGridProtectionGap(adapter, action, side, netQuantity, protection,
		"effective protection remains incomplete: "+protection.Reason)
}

func (at *AutoTrader) gridNetPosition(adapter types.Trader, symbol string) (quantity, entryPrice, markPrice float64, err error) {
	if adapter == nil {
		adapter = at.trader
	}
	if refresher, ok := adapter.(interface{ ClearPositionsCache() }); ok {
		refresher.ClearPositionsCache()
	}
	positions, err := adapter.GetPositions()
	if err != nil {
		return 0, 0, 0, err
	}
	for _, position := range positions {
		posSymbol := stringValue(position, "symbol", "contract")
		if positionSymbolKey(posSymbol) != positionSymbolKey(symbol) {
			continue
		}
		quantity += floatValue(position, "positionAmt", "position_amt", "size")
		if entry := floatValue(position, "entryPrice", "entry_price"); entry > 0 {
			entryPrice = entry
		}
		if mark := floatValue(position, "markPrice", "mark_price"); mark > 0 {
			markPrice = mark
		}
	}
	return quantity, entryPrice, markPrice, nil
}

func (at *AutoTrader) gridProtectionTargets(side string, fillPrice float64) (stopLoss, takeProfit float64, err error) {
	if fillPrice <= 0 {
		return 0, 0, errors.New("fill price is unavailable for protection")
	}
	cfg := at.config.StrategyConfig.GridConfig
	stopPct := cfg.StopLossPct
	if stopPct <= 0 {
		stopPct = 2
	}
	spacing := 0.0
	if gs := at.loadGridState(); gs != nil {
		gs.mu.RLock()
		spacing = gs.GridSpacing
		gs.mu.RUnlock()
	}
	if spacing <= 0 {
		spacing = fillPrice * stopPct / 100
	}
	if side == "short" {
		stopLoss = fillPrice * (1 + stopPct/100)
		takeProfit = fillPrice - spacing
		if takeProfit <= 0 {
			takeProfit = fillPrice * (1 - stopPct/100)
		}
	} else {
		stopLoss = fillPrice * (1 - stopPct/100)
		takeProfit = fillPrice + spacing
	}
	if stopLoss <= 0 || takeProfit <= 0 {
		return 0, 0, errors.New("computed grid protection price is not positive")
	}
	return stopLoss, takeProfit, nil
}

func (at *AutoTrader) recordGridProtectionGap(adapter types.Trader, action *store.GridExecutionAction, side string, netQuantity float64, protection types.PositionProtection, reason string) error {
	if adapter == nil {
		adapter = at.trader
	}
	if gs := at.loadGridState(); gs != nil {
		gs.mu.Lock()
		gs.ProtectionBlocked = true
		gs.ProtectionReason = reason
		gs.mu.Unlock()
	}
	if err := at.recordGridProtectionCheck(action, side, netQuantity, protection, protection.CoverageValid, true, reason, "blocked_risk_increase"); err != nil {
		return err
	}
	if at.store != nil && at.AccountKey() != "" {
		actions, listErr := at.store.Grid().ListGridExecutionActions(at.AccountKey(), at.id, at.RunBatchID())
		if listErr == nil {
			gridID := at.currentGridID()
			for i := range actions {
				candidate := &actions[i]
				if candidate.ActionID == action.ActionID && candidate.RemainingQuantity <= 0 {
					continue
				}
				if candidate.GridID != "" && gridID != "" && candidate.GridID != gridID {
					continue
				}
				if candidate.ExchangeOrderID == "" || candidate.ReduceOnly || !candidate.RiskIncreasing {
					continue
				}
				switch candidate.Stage {
				case store.GridStageAccepted, store.GridStageOpen, store.GridStagePartiallyFilled,
					store.GridStageCancelPending, store.GridStageCancelFailed:
					_ = at.cancelGridActionWithTrader(candidate.ActionID, adapter, false)
				}
			}
		}
	}
	return fmt.Errorf("%w: %s", errGridProtectionGap, reason)
}

func (at *AutoTrader) recordGridProtectionCheck(action *store.GridExecutionAction, side string, netQuantity float64, protection types.PositionProtection, coverageValid, gap bool, reason, actionTaken string) error {
	if at == nil || at.store == nil {
		return nil
	}
	status := store.GridProtectionCheckProtected
	if gap {
		status = store.GridProtectionCheckBlocked
	} else if gs := at.loadGridState(); gs != nil {
		gs.mu.Lock()
		gs.ProtectionBlocked = false
		gs.ProtectionReason = ""
		gs.mu.Unlock()
	}
	return at.store.Grid().SaveGridProtectionCheck(&store.GridProtectionCheck{
		ActionID: action.ActionID, OperationID: action.OperationID,
		ExchangeOrderID: action.ExchangeOrderID, Symbol: action.Symbol, Side: side,
		Status: status, NetQuantity: netQuantity, StopLoss: protection.StopLoss,
		TakeProfit: protection.TakeProfit, CoverageValid: coverageValid, Gap: gap,
		ActionTaken: actionTaken, Reason: reason,
	})
}

func pickPositive(values ...float64) float64 {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func pickString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func stringValue(m map[string]interface{}, keys ...string) string {
	for _, key := range keys {
		value, ok := m[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case string:
			if strings.TrimSpace(typed) != "" {
				return typed
			}
		case float64:
			return strconv.FormatFloat(typed, 'f', -1, 64)
		case int:
			return strconv.Itoa(typed)
		case int64:
			return strconv.FormatInt(typed, 10)
		case fmt.Stringer:
			if value := strings.TrimSpace(typed.String()); value != "" {
				return value
			}
		}
	}
	return ""
}

func floatValue(m map[string]interface{}, keys ...string) float64 {
	value, _ := floatValueOK(m, keys...)
	return value
}

func signedFloatValue(m map[string]interface{}, keys ...string) float64 {
	return floatValue(m, keys...)
}

func floatValueOK(m map[string]interface{}, keys ...string) (float64, bool) {
	for _, key := range keys {
		raw, ok := m[key]
		if !ok || raw == nil {
			continue
		}
		switch value := raw.(type) {
		case float64:
			return value, true
		case float32:
			return float64(value), true
		case int:
			return float64(value), true
		case int64:
			return float64(value), true
		case string:
			parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			if err == nil {
				return parsed, true
			}
		}
	}
	return 0, false
}

func intValue(m map[string]interface{}, keys ...string) (int64, bool) {
	for _, key := range keys {
		raw, ok := m[key]
		if !ok || raw == nil {
			continue
		}
		switch value := raw.(type) {
		case int:
			return int64(value), true
		case int32:
			return int64(value), true
		case int64:
			return value, true
		case float64:
			return int64(value), true
		case string:
			parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			if err == nil {
				return parsed, true
			}
		}
	}
	return 0, false
}

// cancelAllGridOrders cancels all grid orders
func (at *AutoTrader) cancelAllGridOrders() error {
	if at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return errors.New("grid configuration is unavailable")
	}
	if at.store == nil || at.AccountKey() == "" {
		return fmt.Errorf("%w: grid cancel has no store or verified account key", store.ErrExecutionStale)
	}
	// Inspect old exchange state first. Manual, protective and other-trader
	// orders stay outside the scope because only persisted own grid actions
	// with confirmed external ids are cancelled below.
	if _, err := at.trader.GetOpenOrders(at.config.StrategyConfig.GridConfig.Symbol); err != nil {
		return fmt.Errorf("failed to inspect old grid orders before cancel: %w", err)
	}
	actions, err := at.store.Grid().ListGridExecutionActions(at.AccountKey(), at.id, at.RunBatchID())
	if err != nil {
		return err
	}
	gridID := at.currentGridID()
	var cancelErrs []error
	for i := range actions {
		action := &actions[i]
		if action.GridID != "" && gridID != "" && action.GridID != gridID {
			continue
		}
		if action.ExchangeOrderID == "" || action.ReduceOnly || !action.RiskIncreasing {
			continue
		}
		switch action.Stage {
		case store.GridStageAccepted, store.GridStageOpen, store.GridStagePartiallyFilled,
			store.GridStageCancelPending, store.GridStageCancelFailed, store.GridStageUnknown:
			if err := at.cancelGridAction(action.ActionID); err != nil {
				cancelErrs = append(cancelErrs, err)
			}
		}
	}
	if len(cancelErrs) > 0 {
		return errors.Join(cancelErrs...)
	}
	logger.Infof("[Grid] Cancelled only own confirmed grid orders")
	return nil
}

// executeGridDecisions runs the bounded per-cell decision list and aggregates
// its accepted, rejected and unknown outcomes.
func (at *AutoTrader) executeGridDecisions(decisions []kernel.Decision) GridRoundResult {
	result := GridRoundResult{
		RoundID: at.currentGridRoundID(), Status: store.GridRoundSucceeded,
		Actions: make([]GridActionOutcome, 0, len(decisions)),
	}
	gridID := at.currentGridID()
	for i := range decisions {
		outcome := GridActionOutcome{
			Action: decisions[i].Action, CellIndex: decisions[i].LevelIndex,
		}
		var actionID string
		switch decisions[i].Action {
		case "place_buy_limit":
			actionID, _ = at.gridActionID(gridID, decisions[i].LevelIndex, "BUY")
		case "place_sell_limit":
			actionID, _ = at.gridActionID(gridID, decisions[i].LevelIndex, "SELL")
		}
		err := at.executeGridDecision(&decisions[i])
		var action *store.GridExecutionAction
		if actionID != "" && at.store != nil {
			action, _ = at.store.Grid().LoadGridExecutionAction(actionID)
		}
		if action != nil {
			outcome.ActionID = action.ActionID
			outcome.OperationID = action.OperationID
			outcome.OrderID = action.ExchangeOrderID
		}
		switch {
		case action != nil && action.Stage == store.GridStageUnknown:
			outcome.Status = store.GridStageUnknown
			outcome.Error = pickString(action.Reason, errorText(err))
			result.UnknownCount++
		case action != nil && (action.Stage == store.GridStageRejected || action.Stage == store.GridStageFailed):
			outcome.Status = store.GridStageRejected
			outcome.Error = pickString(action.Reason, errorText(err))
			result.RejectedCount++
		case err != nil:
			outcome.Status = store.GridStageRejected
			outcome.Error = err.Error()
			result.RejectedCount++
		default:
			outcome.Status = store.GridStageAccepted
			if action != nil && (action.Stage == store.GridStageOpen ||
				action.Stage == store.GridStagePartiallyFilled ||
				action.Stage == store.GridStageFilled) {
				outcome.Status = store.GridStageAccepted
			}
			result.AcceptedCount++
		}
		result.Actions = append(result.Actions, outcome)
	}
	result.Status = gridRoundStatus(result)
	if at.store != nil && at.AccountKey() != "" {
		raw, _ := json.Marshal(result.Actions)
		_ = at.store.Grid().SaveGridExecutionRound(&store.GridExecutionRound{
			RoundID: result.RoundID, AccountKey: at.AccountKey(), TraderID: at.id,
			RunID: at.RunBatchID(), GridID: gridID, Status: result.Status,
			AcceptedCount: result.AcceptedCount, RejectedCount: result.RejectedCount,
			UnknownCount: result.UnknownCount, ActionsJSON: string(raw),
			Reason: roundReason(result),
		})
	}
	if gs := at.loadGridState(); gs != nil {
		gs.mu.Lock()
		copied := result
		copied.Actions = append([]GridActionOutcome(nil), result.Actions...)
		gs.LastRound = &copied
		gs.mu.Unlock()
	}
	return result
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func roundReason(result GridRoundResult) string {
	if result.Status == store.GridRoundSucceeded {
		return ""
	}
	return fmt.Sprintf("round %s: accepted=%d rejected=%d unknown=%d",
		result.Status, result.AcceptedCount, result.RejectedCount, result.UnknownCount)
}

func (at *AutoTrader) lastGridRoundSnapshot() *GridRoundResult {
	gs := at.loadGridState()
	if gs == nil {
		return nil
	}
	gs.mu.RLock()
	defer gs.mu.RUnlock()
	if gs.LastRound == nil {
		return nil
	}
	copied := *gs.LastRound
	copied.Actions = append([]GridActionOutcome(nil), gs.LastRound.Actions...)
	return &copied
}

func gridRoundStatus(result GridRoundResult) string {
	total := result.AcceptedCount + result.RejectedCount + result.UnknownCount
	switch {
	case result.UnknownCount > 0:
		return store.GridRoundPending
	case total == 0:
		return store.GridRoundSucceeded
	case result.RejectedCount == 0:
		return store.GridRoundSucceeded
	case result.AcceptedCount == 0:
		return store.GridRoundFailed
	default:
		return store.GridRoundPartialFailed
	}
}

// GridStopScope returns the typed per-order cancel scope consumed by the
// workbench, NOFXi, Telegram and proposal surfaces before a grid stop.
func (at *AutoTrader) GridStopScope() store.GridStopScope {
	scope := store.GridStopScope{
		TraderID: at.id, AccountKey: at.AccountKey(), RunID: at.RunBatchID(),
		KeepsPositions: true, KeepsProtection: true, InFlightMayStillFill: true,
		CancelOwnUnfilledRiskIncreasingOrderIDs: []string{},
		CancelItems:                             []store.GridCancelItem{},
		CapabilityReasons:                       append([]string(nil), at.GridCapabilities().Reasons...),
	}
	if at.config.StrategyConfig != nil && at.config.StrategyConfig.GridConfig != nil {
		scope.Symbol = at.config.StrategyConfig.GridConfig.Symbol
	}
	scope.GridID = at.currentGridID()
	if scope.GridID == "" && at.store != nil && at.AccountKey() != "" {
		scope.GridID = store.LatestActiveGridID(at.store, at.AccountKey(), at.id, at.RunBatchID())
	}
	if at.store == nil || at.AccountKey() == "" {
		scope.Reasons = append(scope.Reasons, "store or verified account key is unavailable")
		scope.AnalysisOnly = true
		return scope
	}
	actions, err := at.store.Grid().ListGridExecutionActions(at.AccountKey(), at.id, at.RunBatchID())
	if err != nil {
		scope.Reasons = append(scope.Reasons, "grid action read failed: "+err.Error())
		scope.AnalysisOnly = true
		return scope
	}
	for i := range actions {
		action := &actions[i]
		if action.GridID != "" && scope.GridID != "" && action.GridID != scope.GridID {
			continue
		}
		if action.ExchangeOrderID == "" || action.ReduceOnly || !action.RiskIncreasing {
			continue
		}
		status := store.GridCancelStatusPending
		switch action.Stage {
		case store.GridStageAccepted, store.GridStageOpen, store.GridStagePartiallyFilled,
			store.GridStageCancelPending, store.GridStageUnknown:
		case store.GridStageCancelFailed:
			status = store.GridCancelStatusFailed
		default:
			continue
		}
		if action.FilledQuantity > 0 && action.RemainingQuantity <= 0 {
			continue
		}
		scope.CancelOwnUnfilledRiskIncreasingOrderIDs = append(scope.CancelOwnUnfilledRiskIncreasingOrderIDs, action.ExchangeOrderID)
		scope.CancelItems = append(scope.CancelItems, store.GridCancelItem{
			ActionID: action.ActionID, OperationID: action.OperationID,
			OrderID: action.ExchangeOrderID, Symbol: action.Symbol, Side: action.Side,
			Price: action.Price, Quantity: action.RequestedQuantity,
			Status: status,
		})
	}
	scope.InFlightMayStillFill = false
	for _, item := range scope.CancelItems {
		if item.Status == store.GridCancelStatusPending || item.Status == store.GridCancelStatusFailed {
			scope.InFlightMayStillFill = true
			break
		}
	}
	return scope
}

// CancelGridForStop cancels only the scope returned above and persists the
// per-order result to the existing stop operation.
func (at *AutoTrader) CancelGridForStop(operationID string) (store.GridStopScope, error) {
	return at.CancelGridForStopWithTrader(operationID, nil)
}

// CancelGridForStopWithTrader cancels only the scoped grid orders using adapter
// (an ungated post-stop adapter when the decision instance's authority has
// already been revoked), or at.trader when adapter is nil.
func (at *AutoTrader) CancelGridForStopWithTrader(operationID string, adapter types.Trader) (store.GridStopScope, error) {
	if adapter == nil {
		adapter = at.trader
	}
	scope := at.GridStopScope()
	scope.OperationID = strings.TrimSpace(operationID)
	if at.store == nil || scope.OperationID == "" {
		return scope, errors.New("grid stop cancel needs a store and stop operation id")
	}
	operation, err := at.store.StopOperation().Get(scope.OperationID)
	if err != nil {
		return scope, err
	}
	if operation.TraderID != at.id || (operation.AccountKey != "" && operation.AccountKey != at.AccountKey()) {
		return scope, fmt.Errorf("stop operation %s does not belong to this grid account and trader", scope.OperationID)
	}
	var cancelErrs []error
	if err := gridCapabilityErrorFor(adapter, false); err != nil {
		scope.CapabilityReasons = append(scope.CapabilityReasons, err.Error())
		for i := range scope.CancelItems {
			scope.CancelItems[i].Status = store.GridCancelStatusPending
			scope.CancelItems[i].Reason = err.Error()
		}
		if persistErr := at.store.Grid().UpdateStopOperationCancelItems(scope.OperationID, scope.CancelItems); persistErr != nil {
			cancelErrs = append(cancelErrs, persistErr)
		}
		cancelErrs = append(cancelErrs, err)
		return scope, errors.Join(cancelErrs...)
	}
	for i := range scope.CancelItems {
		item := &scope.CancelItems[i]
		cancelErr := at.cancelGridActionWithTrader(item.ActionID, adapter, true)
		action, loadErr := at.store.Grid().LoadGridExecutionAction(item.ActionID)
		if loadErr != nil {
			item.Status = store.GridCancelStatusPending
			item.Reason = loadErr.Error()
			cancelErrs = append(cancelErrs, loadErr)
			continue
		}
		if action != nil {
			item.OperationID = action.OperationID
			item.Reason = action.Reason
			switch action.Stage {
			case store.GridStageCancelled:
				item.Status = store.GridCancelStatusCancelled
			case store.GridStageFilled:
				item.Status = store.GridIssueOrderStatusFilled
				if item.Reason == "" {
					item.Reason = "order filled during cancel race"
				}
			case store.GridStageCancelFailed, store.GridStageRejected, store.GridStageFailed:
				item.Status = store.GridCancelStatusFailed
			default:
				item.Status = store.GridCancelStatusPending
			}
		}
		if cancelErr != nil {
			cancelErrs = append(cancelErrs, cancelErr)
		} else if action == nil || action.Stage != store.GridStageCancelled {
			cancelErrs = append(cancelErrs, fmt.Errorf("grid order %s was not confirmed cancelled", item.OrderID))
		}
	}
	if err := at.store.Grid().UpdateStopOperationCancelItems(scope.OperationID, scope.CancelItems); err != nil {
		cancelErrs = append(cancelErrs, err)
	}
	if len(cancelErrs) > 0 {
		return scope, errors.Join(cancelErrs...)
	}
	return scope, nil
}

// pauseGrid pauses grid trading
func (at *AutoTrader) pauseGrid(reason string) error {
	cancelErr := at.cancelAllGridOrders()
	if gs := at.loadGridState(); gs != nil {
		gs.mu.Lock()
		gs.IsPaused = true
		gs.mu.Unlock()
	}

	logger.Infof("[Grid] Paused: %s", reason)
	return cancelErr
}

// resumeGrid resumes grid trading
func (at *AutoTrader) resumeGrid() error {
	gridConfig := at.config.StrategyConfig.GridConfig
	gs := at.loadGridState()
	var riskPaused, protectionBlocked bool
	var riskReason, protectionReason string
	if gs != nil {
		gs.mu.RLock()
		riskPaused = gs.RiskPaused
		riskReason = gs.RiskPauseReason
		protectionBlocked = gs.ProtectionBlocked
		protectionReason = gs.ProtectionReason
		gs.mu.RUnlock()
	}
	if riskPaused {
		return fmt.Errorf("grid risk pause cannot be cleared by resume: %s", riskReason)
	}
	if protectionBlocked {
		return fmt.Errorf("%w: %s", errGridProtectionGap, protectionReason)
	}
	if _, err := at.trader.GetOpenOrders(gridConfig.Symbol); err != nil {
		return fmt.Errorf("grid old open orders are unreadable before resume: %w", err)
	}
	auth := at.AuthorizeGridMarginSettings(gridConfig.Symbol, at.config.IsCrossMargin, gridConfig.Leverage)
	if !auth.Allowed {
		return fmt.Errorf("%w: %s", errGridAnalysisOnly, strings.Join(auth.Reasons, "; "))
	}
	if err := at.reconcilePersistedGridActionsBeforeResume(); err != nil {
		return err
	}
	if err := at.applyMarginSettings(gridConfig.Symbol, gridConfig.Leverage); err != nil {
		return err
	}
	if gs != nil {
		gs.mu.Lock()
		gs.IsPaused = false
		gs.mu.Unlock()
	}

	logger.Infof("[Grid] Resumed")
	return nil
}

// adjustGrid adjusts grid parameters
func (at *AutoTrader) adjustGrid(d *kernel.Decision) error {
	gridConfig := at.config.StrategyConfig.GridConfig
	if _, err := at.trader.GetOpenOrders(gridConfig.Symbol); err != nil {
		return fmt.Errorf("grid old open orders are unreadable before re-layout: %w", err)
	}
	auth := at.AuthorizeGridMarginSettings(gridConfig.Symbol, at.config.IsCrossMargin, gridConfig.Leverage)
	if !auth.Allowed {
		return fmt.Errorf("%w: %s", errGridAnalysisOnly, strings.Join(auth.Reasons, "; "))
	}
	// Cancel existing orders first
	if err := at.cancelAllGridOrders(); err != nil {
		return err
	}
	if err := at.applyMarginSettings(gridConfig.Symbol, gridConfig.Leverage); err != nil {
		return err
	}

	// Get current price
	price, err := at.trader.GetMarketPrice(gridConfig.Symbol)
	if err != nil {
		return fmt.Errorf("failed to get market price: %w", err)
	}

	// Reinitialize grid levels
	at.initializeGridLevels(price, gridConfig)

	logger.Infof("[Grid] Adjusted grid bounds around price $%.2f", price)
	return nil
}

// syncGridState syncs grid state with exchange
func (at *AutoTrader) syncGridState() {
	if at.config.StrategyConfig == nil || at.config.StrategyConfig.GridConfig == nil {
		return
	}
	gridConfig := at.config.StrategyConfig.GridConfig
	openOrders, err := at.trader.GetOpenOrders(gridConfig.Symbol)
	if err != nil {
		logger.Warnf("[Grid] Failed to inspect open orders during sync: %v", err)
		return
	}
	if at.store != nil && at.AccountKey() != "" {
		actions, listErr := at.store.Grid().ListGridExecutionActions(at.AccountKey(), at.id, at.RunBatchID())
		if listErr != nil {
			logger.Warnf("[Grid] Failed to read persisted grid actions: %v", listErr)
			return
		}
		gridID := at.currentGridID()
		for i := range actions {
			action := &actions[i]
			if action.GridID != "" && gridID != "" && action.GridID != gridID {
				continue
			}
			if action.ExchangeOrderID == "" {
				at.syncGridActionToState(action)
				continue
			}
			switch action.Stage {
			case store.GridStageAccepted, store.GridStageOpen, store.GridStagePartiallyFilled,
				store.GridStageCancelPending, store.GridStageCancelFailed:
				if reconcileErr := at.reconcileGridAction(action.ActionID); reconcileErr != nil {
					logger.Warnf("[Grid] Order %s remains unresolved: %v", action.ExchangeOrderID, reconcileErr)
				}
			default:
				at.syncGridActionToState(action)
			}
		}
	}
	logger.Debugf("[Grid] Synced state from exact order readback; open_orders=%d", len(openOrders))

	// Check stop loss
	at.checkAndExecuteStopLoss()

	// Check grid skew
	at.autoAdjustGrid()
}

func (at *AutoTrader) restorePersistedGridActions(gridID string) error {
	if at.store == nil || at.AccountKey() == "" {
		return nil
	}
	actions, err := at.store.Grid().ListGridExecutionActions(at.AccountKey(), at.id, at.RunBatchID())
	if err != nil {
		return err
	}
	for i := range actions {
		action := &actions[i]
		if action.GridID != "" && gridID != "" && action.GridID != gridID {
			continue
		}
		at.syncGridActionToState(action)
		if action.ExchangeOrderID == "" {
			if action.Stage == store.GridStageUnknown || action.Stage == store.GridStageRequested {
				return fmt.Errorf("%w: persisted action %s has no confirmed external order id",
					errGridOrderUnknown, action.ActionID)
			}
			continue
		}
		if err := at.reconcileGridAction(action.ActionID); err != nil {
			return err
		}
		updated, loadErr := at.store.Grid().LoadGridExecutionAction(action.ActionID)
		if loadErr == nil && updated != nil {
			at.syncGridActionToState(updated)
		}
	}
	return nil
}

func (at *AutoTrader) reconcilePersistedGridActionsBeforeResume() error {
	if at.store == nil || at.AccountKey() == "" {
		return nil
	}
	actions, err := at.store.Grid().ListGridExecutionActions(at.AccountKey(), at.id, at.RunBatchID())
	if err != nil {
		return err
	}
	gridID := at.currentGridID()
	for i := range actions {
		action := &actions[i]
		if action.GridID != "" && gridID != "" && action.GridID != gridID {
			continue
		}
		switch action.Stage {
		case store.GridStageAccepted, store.GridStageOpen, store.GridStagePartiallyFilled,
			store.GridStageCancelPending, store.GridStageCancelFailed, store.GridStageUnknown, store.GridStageRequested:
			if action.ExchangeOrderID == "" {
				return fmt.Errorf("%w: old grid action %s is unresolved before resume",
					errGridOrderUnknown, action.ActionID)
			}
			if err := at.reconcileGridAction(action.ActionID); err != nil {
				return fmt.Errorf("old grid order %s is unresolved before resume: %w",
					action.ExchangeOrderID, err)
			}
			updated, loadErr := at.store.Grid().LoadGridExecutionAction(action.ActionID)
			if loadErr != nil {
				return loadErr
			}
			if updated != nil {
				at.syncGridActionToState(updated)
			}
		}
	}
	return nil
}

// closeAllPositions closes all open positions for the grid symbol
func (at *AutoTrader) closeAllPositions() error {
	gridConfig := at.config.StrategyConfig.GridConfig
	if gridConfig == nil {
		return nil
	}

	positions, err := at.trader.GetPositions()
	if err != nil {
		return fmt.Errorf("failed to get positions: %w", err)
	}

	for _, pos := range positions {
		symbol, _ := pos["symbol"].(string)
		if symbol != gridConfig.Symbol {
			continue
		}

		size, _ := pos["positionAmt"].(float64)
		if size == 0 {
			continue
		}

		if size > 0 {
			_, err = at.trader.CloseLong(symbol, size)
		} else {
			_, err = at.trader.CloseShort(symbol, -size)
		}
		if err != nil {
			logger.Infof("Failed to close position: %v", err)
		}
	}

	return nil
}

// checkAndExecuteStopLoss checks if any filled level has exceeded stop loss and closes it
func (at *AutoTrader) checkAndExecuteStopLoss() {
	gridConfig := at.config.StrategyConfig.GridConfig
	if gridConfig.StopLossPct <= 0 {
		return // Stop loss not configured
	}

	currentPrice, err := at.trader.GetMarketPrice(gridConfig.Symbol)
	if err != nil {
		logger.Warnf("[Grid] Failed to get market price for stop loss check: %v", err)
		return
	}

	gs := at.loadGridState()
	if gs == nil {
		return
	}
	gs.mu.Lock()
	defer gs.mu.Unlock()

	for i := range gs.Levels {
		level := &gs.Levels[i]
		if level.State != "filled" || level.PositionEntry <= 0 {
			continue
		}

		// Calculate loss percentage
		var lossPct float64
		if level.Side == "buy" {
			// Long position: loss when price drops
			lossPct = (level.PositionEntry - currentPrice) / level.PositionEntry * 100
		} else {
			// Short position: loss when price rises
			lossPct = (currentPrice - level.PositionEntry) / level.PositionEntry * 100
		}

		// Check if stop loss triggered
		if lossPct >= gridConfig.StopLossPct {
			logger.Warnf("[Grid] STOP LOSS TRIGGERED: Level %d, entry=$%.2f, current=$%.2f, loss=%.2f%%",
				i, level.PositionEntry, currentPrice, lossPct)

			// Close the position
			var closeErr error
			if level.Side == "buy" {
				_, closeErr = at.trader.CloseLong(gridConfig.Symbol, level.PositionSize)
			} else {
				_, closeErr = at.trader.CloseShort(gridConfig.Symbol, level.PositionSize)
			}

			if closeErr != nil {
				logger.Errorf("[Grid] Failed to execute stop loss for level %d: %v", i, closeErr)
			} else {
				level.State = "stopped"
				realizedLoss := -lossPct * level.AllocatedUSD / 100
				level.UnrealizedPnL = realizedLoss
				gs.TotalTrades++
				// Update daily PnL tracking (lock already held, update directly)
				gs.DailyPnL += realizedLoss
				gs.TotalProfit += realizedLoss
				logger.Infof("[Grid] Stop loss executed: Level %d closed at $%.2f (loss %.2f%%)",
					i, currentPrice, lossPct)
			}
		}
	}
}
