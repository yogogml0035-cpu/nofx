package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"nofx/canonical"
	"nofx/logger"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// handleGetGridRiskInfo returns current risk information for a grid trader
func (s *Server) handleGetGridRiskInfo(c *gin.Context) {
	traderID := c.Param("id")

	autoTrader, err := s.traderManager.GetTrader(traderID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "trader not found"})
		return
	}

	riskInfo := autoTrader.GetGridRiskInfo()
	c.JSON(http.StatusOK, riskInfo)
}

// positionManagementRequest is the per-lifecycle manual restriction contract.
// Restriction is manual_only, no_touch or none; Until is the timed no-touch
// deadline in milliseconds (0 asks for one hour).
type positionManagementRequest struct {
	RequestID        string `json:"request_id"`
	Restriction      string `json:"restriction"`
	Until            int64  `json:"until"`
	ExpectedRevision int64  `json:"expected_revision"`
}

// handlePositionManagement sets or lifts a manual-only or timed no-touch
// restriction on one position lifecycle. The lifecycle is re-read first; a
// lift bumps the revision so old plans never revive.
func (s *Server) handlePositionManagement(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")
	lifecycleID := c.Param("lifecycle")

	var req positionManagementRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		SafeBadRequest(c, "Invalid request parameters")
		return
	}
	if strings.TrimSpace(req.RequestID) == "" || strings.TrimSpace(lifecycleID) == "" {
		SafeBadRequest(c, "request_id and lifecycle are required")
		return
	}
	restriction := req.Restriction
	if restriction == "none" {
		restriction = store.LifecycleRestrictionNone
	}
	switch restriction {
	case store.LifecycleRestrictionManualOnly, store.LifecycleRestrictionNoTouch, store.LifecycleRestrictionNone:
	default:
		SafeBadRequest(c, "restriction must be manual_only, no_touch or none")
		return
	}
	fullCfg, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist or no access permission"})
		return
	}
	if fullCfg.Exchange == nil || !fullCfg.Exchange.Enabled {
		SafeBadRequest(c, "Exchange not configured or not enabled")
		return
	}
	adapter, err := buildExchangeProbeTrader(fullCfg.Exchange, userID)
	if err != nil {
		SafeInternalError(c, "Connect to exchange", err)
		return
	}
	accountKey := fullCfg.Exchange.AccountKey
	if accountKey == "" {
		accountKey, err = s.traderManager.VerifyAndBindAccount(c.Request.Context(), s.store, fullCfg.Exchange, adapter)
		if err != nil {
			s.writeExecutionError(c, traderID, err)
			return
		}
	}
	pm := s.store.PositionManagement()
	lifecycle, err := pm.GetLifecycle(lifecycleID)
	if err != nil {
		SafeInternalError(c, "Read position lifecycle", err)
		return
	}
	if lifecycle == nil || lifecycle.EndAt != 0 || lifecycle.AccountKey != accountKey {
		c.JSON(http.StatusNotFound, gin.H{"error": "Position lifecycle not found"})
		return
	}

	// AC-12: a lift requires a fresh read of the same lifecycle. The revision
	// check refuses a request made against a state the user no longer sees.
	now := time.Now().UTC()
	nowMs := now.UnixMilli()
	reads, err := readHandoverPositions(adapter, nowMs)
	if err != nil {
		SafeInternalError(c, "Read positions before management change", err)
		return
	}
	read, ok := indexHandoverReads(reads)[store.PositionLifecycleKey(lifecycle.Contract, lifecycle.Side)]
	if !ok || !handoverQuantityMatches(read.Quantity, lifecycle.Quantity) ||
		!handoverEntryMatches(read.EntryPrice, lifecycle.EntryPrice) {
		s.writeStateChanged(c, "positions_changed", "", "The position changed; re-read it before changing its management")
		return
	}
	if req.ExpectedRevision != 0 && req.ExpectedRevision != lifecycle.Revision {
		s.writeStateChanged(c, "revision_changed", "", "The position lifecycle changed; re-read it before changing its management")
		return
	}

	strategyConfig, err := store.ParseStrategyConfigV2([]byte(fullCfg.Strategy.Config))
	if err != nil {
		SafeInternalError(c, "Parse strategy config", err)
		return
	}
	var updated *store.PositionLifecycle
	err = s.store.GormDB().Transaction(func(tx *gorm.DB) error {
		txStore := store.NewPositionManagementStore(tx)
		switch restriction {
		case store.LifecycleRestrictionManualOnly:
			updated, err = txStore.SetRestrictionTx(tx, lifecycle.ID, store.LifecycleRestrictionManualOnly, 0, lifecycle.Revision)
			if err != nil {
				return err
			}
			return txStore.CloseOpenPeriodTx(tx, lifecycle.ID, "", nowMs, store.PeriodEndManualOnly)
		case store.LifecycleRestrictionNoTouch:
			until := req.Until
			if until <= 0 {
				until = now.Add(defaultNoTouchDuration).UnixMilli()
			}
			updated, err = txStore.SetRestrictionTx(tx, lifecycle.ID, store.LifecycleRestrictionNoTouch, until, lifecycle.Revision)
			return err
		default:
			updated, err = txStore.SetRestrictionTx(tx, lifecycle.ID, store.LifecycleRestrictionNone, 0, lifecycle.Revision)
			if err != nil {
				return err
			}
			// Lifting does not revive old plans: the new revision invalidates
			// them. Management resumes with a fresh period only when this
			// trader may manage the contract and the position is protected.
			// AC-02: the period's handover mark is under the same bound as the
			// start confirmation. A missing or stale mark leaves the position
			// unattributed; the lift itself still takes effect.
			// An unowned row must go through /start handover before opening a takeover period.
			if lifecycle.ManagerTraderID == "" || !strategyAllowsNewRisk(strategyConfig, lifecycle.Contract) ||
				!hasSufficientStop(read) || !handoverMarkUsable(read.MarkPrice, read.MarkTime, time.Now().UTC().UnixMilli()) {
				return nil
			}
			if open, err := txStore.OpenPeriodForTrader(traderID, lifecycle.Contract, lifecycle.Side); err != nil {
				return err
			} else if open != nil {
				return nil
			}
			return txStore.OpenPeriodTx(tx, &store.PositionManagementPeriod{
				LifecycleID: lifecycle.ID, AccountKey: lifecycle.AccountKey, TraderID: traderID, UserID: userID,
				StartedAt: nowMs, Origin: store.PeriodStartTakeover, Authorization: "manage",
				MarkPrice: read.MarkPrice, MarkTime: read.MarkTime, MarkQuantity: read.Quantity,
				MarkSource: "exchange_positions",
			})
		}
	})
	if err != nil {
		if errors.Is(err, store.ErrLifecycleRevisionConflict) {
			s.writeStateChanged(c, "revision_changed", "", "The position lifecycle changed; re-read it before changing its management")
			return
		}
		SafeInternalError(c, "Change position management", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"lifecycle_id":      updated.ID,
		"trader_id":         traderID,
		"restriction":       updated.Restriction,
		"restriction_until": updated.RestrictionUntil,
		"remaining_ms":      restrictionRemainingMs(updated.Restriction, updated.RestrictionUntil, nowMs),
		"revision":          updated.Revision,
		"active":            updated.RestrictionActive(nowMs),
	})
}

func restrictionRemainingMs(restriction string, until, nowMs int64) int64 {
	if restriction != store.LifecycleRestrictionNoTouch || until <= nowMs {
		return 0
	}
	return until - nowMs
}

// handleSyncBalance Sync exchange balance to initial_balance (Option B: Manual Sync + Option C: Smart Detection)
func (s *Server) handleSyncBalance(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")

	logger.Infof("🔄 User %s requested balance sync for trader %s", userID, traderID)

	// Get trader configuration from database (including exchange info)
	fullConfig, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist"})
		return
	}

	traderConfig := fullConfig.Trader
	exchangeCfg := fullConfig.Exchange

	if exchangeCfg == nil || !exchangeCfg.Enabled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Exchange not configured or not enabled"})
		return
	}

	tempTrader, createErr := buildExchangeProbeTrader(exchangeCfg, userID)
	if createErr != nil {
		logger.Infof("⚠️ Failed to create temporary trader: %v", createErr)
		SafeInternalError(c, "Failed to connect to exchange", createErr)
		return
	}

	// The initial balance is the account principal. An unreadable account or a principal that is
	// not positive is an error; the stored value is left alone
	actualBalance, balanceErr := types.ReadInitialBalance(tempTrader)
	if balanceErr != nil {
		logger.Infof("⚠️ Failed to query exchange balance: %v", balanceErr)
		SafeInternalError(c, "Failed to query balance", balanceErr)
		return
	}

	s.exchangeAccountStateCache.Invalidate(userID)

	oldBalance := traderConfig.InitialBalance

	// Smart balance change detection. A stored value that is not positive (an invalid
	// initial balance of an existing trader) has no meaningful percentage
	changePercent := 0.0
	if oldBalance > 0 {
		changePercent = ((actualBalance - oldBalance) / oldBalance) * 100
	}
	changeType := "increase"
	if changePercent < 0 {
		changeType = "decrease"
	}

	logger.Infof("✓ Queried actual exchange balance: %.2f USDT (current config: %.2f USDT, change: %.2f%%)",
		actualBalance, oldBalance, changePercent)

	// Update initial_balance in database
	err = s.store.Trader().UpdateInitialBalance(userID, traderID, actualBalance)
	if err != nil {
		logger.Infof("❌ Failed to update initial_balance: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update balance"})
		return
	}

	// Reload traders into memory
	err = s.traderManager.LoadUserTradersFromStore(s.store, userID)
	if err != nil {
		logger.Infof("⚠️ Failed to reload user traders into memory: %v", err)
	}

	logger.Infof("✅ Synced balance: %.2f → %.2f USDT (%s %.2f%%)", oldBalance, actualBalance, changeType, changePercent)

	c.JSON(http.StatusOK, gin.H{
		"message":        "Balance synced successfully",
		"old_balance":    oldBalance,
		"new_balance":    actualBalance,
		"change_percent": changePercent,
		"change_type":    changeType,
	})
}

// closePositionRequest is the workspace close contract (AC-10). It names the
// account, lifecycle and revision the user saw, the quantity that must still be
// there, and a stable request id that makes a retry idempotent.
type closePositionRequest struct {
	AccountKey        string  `json:"account_key" binding:"required"`
	LifecycleID       string  `json:"lifecycle_id" binding:"required"`
	LifecycleRevision int64   `json:"lifecycle_revision" binding:"required"`
	Quantity          float64 `json:"quantity" binding:"required"`
	RequestID         string  `json:"request_id" binding:"required"`
	Symbol            string  `json:"symbol"`
	Side              string  `json:"side"`
}

// handleClosePosition closes one reviewed lifecycle through the execution
// intent boundary. It never falls back to a symbol-only full close: a changed
// account, lifecycle, revision or quantity returns STATE_CHANGED before any
// exchange call.
func (s *Server) handleClosePosition(c *gin.Context) {
	userID := c.GetString("user_id")
	traderID := c.Param("id")
	var req closePositionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "account_key, lifecycle_id, lifecycle_revision, quantity and request_id are required"})
		return
	}
	logger.Infof("🔻 User %s requested position close: trader=%s, lifecycle=%s", userID, traderID, req.LifecycleID)

	fullConfig, err := s.store.Trader().GetFullConfig(userID, traderID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Trader does not exist"})
		return
	}
	exchangeCfg := fullConfig.Exchange
	if exchangeCfg == nil || !exchangeCfg.Enabled {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Exchange not configured or not enabled"})
		return
	}
	if exchangeCfg.AccountKey == "" || exchangeCfg.AccountKey != req.AccountKey {
		c.JSON(http.StatusConflict, gin.H{"error": "The account changed; fetch the positions again", "code": "STATE_CHANGED", "error_key": "STATE_CHANGED"})
		return
	}
	adapter, err := buildExchangeProbeTrader(exchangeCfg, userID)
	if err != nil {
		SafeInternalError(c, "Failed to connect to exchange", err)
		return
	}
	if existing, getErr := s.store.ExecutionIntent().GetByAccountAction(req.AccountKey, req.RequestID); getErr == nil && existing != nil &&
		(existing.Stage == store.IntentStageSent || existing.Stage == store.IntentStageConfirmed) {
		if lc, lcErr := s.store.PositionManagement().GetLifecycle(existing.LifecycleID); lcErr == nil && lc != nil &&
			lc.EndAt == 0 && lc.Quantity < req.Quantity*0.999 {
			remainingQty := lc.Quantity
			quantityKnown := false
			if q, _, _, ok, rErr := closeLivePositionSnapshot(adapter, existing.Symbol, existing.Side); rErr == nil {
				quantityKnown = true
				if ok {
					remainingQty = q
				} else {
					remainingQty = 0
				}
			}
			filled := req.Quantity - remainingQty
			if filled < 0 {
				filled = 0
			}
			c.JSON(http.StatusOK, gin.H{
				"message":      "The close order partially filled; reporting remaining position without resending",
				"operation_id": existing.ID, "stage": "close_incomplete", "lifecycle_id": existing.LifecycleID,
				"symbol": existing.Symbol, "side": existing.Side, "requested_quantity": req.Quantity,
				"remaining_quantity": remainingQty, "filled_quantity": filled,
				"remaining": gin.H{"quantity_known": quantityKnown, "remaining_quantity": remainingQty, "filled_quantity": filled},
			})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"message": "Position close was already submitted", "operation_id": existing.ID, "stage": existing.Stage,
			"lifecycle_id": existing.LifecycleID, "symbol": existing.Symbol, "side": existing.Side,
		})
		return
	}
	lifecycle, err := s.resolveCloseLifecycle(req, adapter)
	if err != nil {
		if errors.Is(err, errCloseStateChanged) {
			c.JSON(http.StatusConflict, gin.H{"error": "The position changed; fetch the positions again", "code": "STATE_CHANGED", "error_key": "STATE_CHANGED"})
			return
		}
		SafeInternalError(c, "Read position lifecycle", err)
		return
	}
	if err := s.verifyClosePositionLiveState(req, lifecycle, adapter); err != nil {
		s.writeStateChanged(c, "positions_changed", "", "The position changed; fetch the positions again")
		return
	}

	var closeResult map[string]interface{}
	var partialClose bool
	send := func(_ context.Context, _ *store.ExecutionIntent) (trader.DispatchSendResult, error) {
		if err := s.verifyClosePositionLiveState(req, lifecycle, adapter); err != nil {
			return trader.DispatchSendResult{}, errCloseStateChanged
		}
		var sendErr error
		if lifecycle.Side == "SHORT" {
			closeResult, sendErr = adapter.CloseShort(lifecycle.Contract, 0)
		} else {
			closeResult, sendErr = adapter.CloseLong(lifecycle.Contract, 0)
		}
		if sendErr != nil {
			if errors.Is(sendErr, types.ErrCloseIncomplete) {
				partialClose = true
				oid, _ := closeResult["orderId"].(string)
				return trader.DispatchSendResult{ExchangeOrderID: oid, Accepted: true}, nil
			}
			return trader.DispatchSendResult{UnknownOutcome: trader.IsUnknownSendOutcome(sendErr)}, sendErr
		}
		if status, _ := closeResult["status"].(string); strings.Contains(strings.ToLower(status), "partial") {
			partialClose = true
		}
		orderID, _ := closeResult["orderId"].(string)
		return trader.DispatchSendResult{ExchangeOrderID: orderID, Accepted: true}, nil
	}
	outcome, err := trader.DefaultExecutionCoordinator().Dispatch(context.Background(), trader.IntentDispatchRequest{
		Store:             s.store,
		AccountKey:        req.AccountKey,
		ActionID:          req.RequestID,
		Cause:             store.IntentCauseWorkbenchClose,
		UserID:            userID,
		TraderID:          traderID,
		Symbol:            lifecycle.Contract,
		Side:              lifecycle.Side,
		Action:            "close_" + strings.ToLower(lifecycle.Side),
		LifecycleID:       lifecycle.ID,
		LifecycleRevision: req.LifecycleRevision,
		AuthorizationMode: store.IntentAuthUserConfirmed,
		Quantity:          req.Quantity,
		RiskBounded:       true,
		ExpectedPosition:  lifecycle.Contract + "/" + lifecycle.Side,
	}, send)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrIntentStaleAuthority), errors.Is(err, store.ErrIntentInvalidated):
			c.JSON(http.StatusConflict, gin.H{"error": "The position changed; fetch the positions again", "code": "STATE_CHANGED", "error_key": "STATE_CHANGED"})
		case errors.Is(err, errCloseStateChanged):
			s.writeStateChanged(c, "positions_changed", "", "The position changed; fetch the positions again")
		case errors.Is(err, trader.ErrPendingIntentConflict):
			c.JSON(http.StatusConflict, gin.H{"error": "An earlier action on this position is still pending verification", "code": "PENDING_CONFLICT", "error_key": "PENDING_CONFLICT"})
		case errors.Is(err, store.ErrIntentPendingVerification):
			operationID := ""
			if outcome.Intent != nil {
				operationID = outcome.Intent.ID
			}
			c.JSON(http.StatusAccepted, gin.H{
				"message": "The close was sent but its outcome is not confirmed yet", "operation_id": operationID,
				"stage": store.IntentStagePendingVerification, "lifecycle_id": lifecycle.ID,
				"symbol": lifecycle.Contract, "side": lifecycle.Side,
			})
		case errors.Is(err, store.ErrIntentAlreadyProcessed) && outcome.Intent != nil:
			// The same request id returns the first outcome instead of sending
			// again. Only a committed or verified close is reported as done.
			operationID, stage := outcome.Intent.ID, outcome.Intent.Stage
			switch stage {
			case store.IntentStageSent, store.IntentStageConfirmed:
				c.JSON(http.StatusOK, gin.H{
					"message": "Position close was already submitted", "operation_id": operationID, "stage": stage,
					"lifecycle_id": lifecycle.ID, "symbol": lifecycle.Contract, "side": lifecycle.Side,
				})
			case store.IntentStageDispatching, store.IntentStageUnknown:
				c.JSON(http.StatusAccepted, gin.H{
					"message": "The close is still being verified", "operation_id": operationID, "stage": stage,
					"lifecycle_id": lifecycle.ID, "symbol": lifecycle.Contract, "side": lifecycle.Side,
				})
			case store.IntentStageCancelled:
				c.JSON(http.StatusConflict, gin.H{"error": "The position changed; fetch the positions again", "code": "STATE_CHANGED", "error_key": "STATE_CHANGED"})
			default:
				SafeInternalError(c, "Close position", err)
			}
		default:
			SafeInternalError(c, "Close position", err)
		}
		return
	}

	operationID := ""
	if outcome.Intent != nil {
		operationID = outcome.Intent.ID
	}
	if partialClose {
		remaining, mark, quantityKnown := 0.0, lifecycle.MarkPrice, false
		q, _, mk, found, readErr := closeLivePositionSnapshot(adapter, lifecycle.Contract, lifecycle.Side)
		if readErr == nil {
			quantityKnown = true
			if found {
				remaining = q
			}
			if mk > 0 {
				mark = mk
			}
		}
		nowMs := time.Now().UTC().UnixMilli()
		revOut := lifecycle.Revision
		if quantityKnown && remaining > 0 {
			origin := lifecycle.Origin
			if origin == "" {
				origin = store.LifecycleOriginExternal
			}
			if updatedLc, obsErr := s.store.PositionManagement().ObservePosition(
				req.AccountKey, lifecycle.Contract, lifecycle.Side, remaining, lifecycle.EntryPrice, mark,
				nowMs, origin, lifecycle.StartAt, nowMs,
			); obsErr == nil && updatedLc != nil {
				revOut = updatedLc.Revision
			}
		} else if quantityKnown {
			_ = s.store.PositionManagement().CloseLifecycle(lifecycle.ID, nowMs, "close_filled")
		}
		remOut := gin.H{"quantity_known": quantityKnown, "remaining_quantity": remaining}
		resp := gin.H{
			"message":      "Close order accepted but position not fully closed; remaining quantity reported without resending",
			"operation_id": operationID, "stage": "close_incomplete", "lifecycle_id": lifecycle.ID,
			"revision": revOut, "symbol": lifecycle.Contract, "side": lifecycle.Side,
			"requested_quantity": req.Quantity, "remaining_quantity": remaining,
			"remaining": remOut, "result": closeResult,
		}
		if quantityKnown {
			filled := req.Quantity - remaining
			if filled < 0 {
				filled = 0
			}
			resp["filled_quantity"] = filled
			remOut["filled_quantity"] = filled
		}
		c.JSON(http.StatusOK, resp)
		return
	}

	s.recordClosePositionOrder(traderID, exchangeCfg.ID, exchangeCfg.ExchangeType,
		lifecycle.Contract, lifecycle.Side, req.Quantity, lifecycle.EntryPrice, closeResult)
	stage := store.IntentStageSent
	if outcome.Intent != nil {
		stage = outcome.Intent.Stage
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "Position closed successfully", "operation_id": operationID, "stage": stage,
		"lifecycle_id": lifecycle.ID, "symbol": lifecycle.Contract, "side": lifecycle.Side, "result": closeResult,
	})
}

func quantitiesMatchForClose(requested, current float64) bool {
	if requested <= 0 || current <= 0 {
		return false
	}
	diff := requested - current
	if diff < 0 {
		diff = -diff
	}
	return diff <= current*0.005
}

var errCloseStateChanged = errors.New("close position state changed")

// resolveCloseLifecycle returns the durable lifecycle the reviewed close
// commits against. A stored or already-open row must match the requested ID.
// An unobserved position is observed only when its deterministic start yields
// the exact requested lifecycle ID, never a substituted open row.
func (s *Server) resolveCloseLifecycle(req closePositionRequest, adapter trader.Trader) (*store.PositionLifecycle, error) {
	lifecycle, err := s.store.PositionManagement().GetLifecycle(req.LifecycleID)
	if err != nil {
		return nil, err
	}
	if lifecycle != nil {
		if !closeLifecycleMatchesRequest(lifecycle, req) {
			return nil, errCloseStateChanged
		}
		return lifecycle, nil
	}

	if req.Symbol == "" || req.Side == "" || req.Quantity <= 0 || req.LifecycleRevision != 1 {
		return nil, errCloseStateChanged
	}
	contract, side := canonical.Symbol(req.Symbol), canonical.Side(req.Side)
	openLc, err := s.store.PositionManagement().OpenLifecycleByKey(req.AccountKey, contract, side)
	if err != nil {
		return nil, errCloseStateChanged
	}
	if openLc != nil {
		if closeLifecycleMatchesRequest(openLc, req) {
			return openLc, nil
		}
		return nil, errCloseStateChanged
	}

	positions, err := adapter.GetPositions()
	if err != nil {
		return nil, fmt.Errorf("read the position before close: %w", err)
	}
	records, err := s.store.Position().GetAllOpenPositions()
	if err != nil {
		return nil, errCloseStateChanged
	}
	rec := findOpenTraderPositionRecord(records, contract, side)
	now := time.Now().UTC().UnixMilli()
	for _, pos := range positions {
		posSymbol, _ := pos["symbol"].(string)
		posSide, _ := pos["side"].(string)
		if canonical.Symbol(posSymbol) != contract || canonical.Side(posSide) != side {
			continue
		}
		quantity := closePosNumber(pos["positionAmt"])
		if quantity < 0 {
			quantity = -quantity
		}
		if quantity <= 0 || !quantitiesMatchForClose(req.Quantity, quantity) {
			return nil, errCloseStateChanged
		}
		entry := closePosNumber(pos["entryPrice"])
		mark, markTime := handoverMarkOf(pos, now)
		startAt := unobservedPositionStartAt(recordEntryOf(rec), posOpenTimeMsOf(pos), entry)
		expectedID := store.LifecycleID(req.AccountKey, contract, side, startAt)
		if expectedID != req.LifecycleID {
			return nil, errCloseStateChanged
		}
		created, obsErr := s.store.PositionManagement().ObservePosition(req.AccountKey, contract, side,
			quantity, entry, mark, markTime, store.LifecycleOriginExternal, startAt, now)
		if obsErr == nil {
			if created != nil && closeLifecycleMatchesRequest(created, req) {
				return created, nil
			}
			return nil, errCloseStateChanged
		}
		existing, getErr := s.store.PositionManagement().GetLifecycle(req.LifecycleID)
		if getErr == nil && closeLifecycleMatchesRequest(existing, req) {
			return existing, nil
		}
		return nil, errCloseStateChanged
	}
	return nil, errCloseStateChanged
}

func closeLifecycleMatchesRequest(lc *store.PositionLifecycle, req closePositionRequest) bool {
	if lc == nil || lc.ID != req.LifecycleID || lc.EndAt != 0 || lc.Revision != req.LifecycleRevision || lc.AccountKey != req.AccountKey {
		return false
	}
	if (req.Symbol != "" && !strings.EqualFold(req.Symbol, lc.Contract)) ||
		(req.Side != "" && !strings.EqualFold(req.Side, lc.Side)) {
		return false
	}
	return req.Quantity > 0 && quantitiesMatchForClose(req.Quantity, lc.Quantity)
}

func (s *Server) verifyClosePositionLiveState(req closePositionRequest, lifecycle *store.PositionLifecycle, adapter trader.Trader) error {
	fresh, err := s.store.PositionManagement().GetLifecycle(lifecycle.ID)
	if err != nil {
		return err
	}
	if !closeLifecycleMatchesRequest(fresh, req) {
		return errCloseStateChanged
	}
	openLc, openErr := s.store.PositionManagement().OpenLifecycleByKey(fresh.AccountKey, fresh.Contract, fresh.Side)
	if openErr != nil || openLc == nil || openLc.ID != fresh.ID {
		return errCloseStateChanged
	}
	qty, entry, _, found, posErr := closeLivePositionSnapshot(adapter, fresh.Contract, fresh.Side)
	if posErr != nil {
		return errCloseStateChanged
	}
	if !found || !quantitiesMatchForClose(qty, req.Quantity) || !handoverEntryMatches(entry, fresh.EntryPrice) {
		return errCloseStateChanged
	}
	return nil
}

func closeLivePositionSnapshot(adapter trader.Trader, contract, side string) (qty, entry, mark float64, found bool, err error) {
	if refresher, ok := adapter.(interface{ ClearPositionsCache() }); ok {
		refresher.ClearPositionsCache()
	}
	positions, err := adapter.GetPositions()
	if err != nil {
		return 0, 0, 0, false, err
	}
	for _, pos := range positions {
		sym, _ := pos["symbol"].(string)
		pside, _ := pos["side"].(string)
		if canonical.Symbol(sym) != canonical.Symbol(contract) || canonical.Side(pside) != canonical.Side(side) {
			continue
		}
		q := closePosNumber(pos["positionAmt"])
		if q < 0 {
			q = -q
		}
		if q <= 0 {
			continue
		}
		e := closePosNumber(pos["entryPrice"])
		m := closePosNumber(pos["markPrice"])
		return q, e, m, true, nil
	}
	return 0, 0, 0, false, nil
}

func closePosNumber(v interface{}) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return 0
	}
}

// recordClosePositionOrder Record close position order to database (Lighter version - direct FILLED status)
func (s *Server) recordClosePositionOrder(traderID, exchangeID, exchangeType, symbol, side string, quantity, exitPrice float64, result map[string]interface{}) {
	// Skip for exchanges with OrderSync - let the background sync handle it to avoid duplicates
	switch exchangeType {
	case "binance", "lighter", "bybit", "okx", "bitget", "aster", "gate":
		logger.Infof("  📝 Close order will be synced by OrderSync, skipping immediate record")
		return
	}

	// Check if order was placed (skip if NO_POSITION)
	status, _ := result["status"].(string)
	if status == "NO_POSITION" {
		logger.Infof("  ⚠️ No position to close, skipping order record")
		return
	}

	// Get order ID from result
	var orderID string
	switch v := result["orderId"].(type) {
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

	// Determine order action based on side
	var orderAction string
	if side == "LONG" {
		orderAction = "close_long"
	} else {
		orderAction = "close_short"
	}

	// Use entry price if exit price not available
	if exitPrice == 0 {
		exitPrice = quantity * 100 // Rough estimate if we don't have price
	}

	// Estimate fee (0.04% for Lighter taker)
	fee := exitPrice * quantity * 0.0004

	// Create order record - DIRECTLY as FILLED (Lighter market orders fill immediately)
	orderRecord := &store.TraderOrder{
		TraderID:        traderID,
		ExchangeID:      exchangeID,
		ExchangeType:    exchangeType,
		ExchangeOrderID: orderID,
		Symbol:          symbol,
		PositionSide:    side,
		OrderAction:     orderAction,
		Type:            "MARKET",
		Side:            getSideFromAction(orderAction),
		Quantity:        quantity,
		Price:           0, // Market order
		Status:          "FILLED",
		FilledQuantity:  quantity,
		AvgFillPrice:    exitPrice,
		Commission:      fee,
		FilledAt:        time.Now().UTC().UnixMilli(),
		CreatedAt:       time.Now().UTC().UnixMilli(),
		UpdatedAt:       time.Now().UTC().UnixMilli(),
	}

	if err := s.store.Order().CreateOrder(orderRecord); err != nil {
		logger.Infof("  ⚠️ Failed to record order: %v", err)
		return
	}

	logger.Infof("  ✅ Order recorded as FILLED: %s [%s] %s qty=%.6f price=%.6f", orderID, orderAction, symbol, quantity, exitPrice)

	// Create fill record immediately
	tradeID := fmt.Sprintf("%s-%d", orderID, time.Now().UnixNano())
	fillRecord := &store.TraderFill{
		TraderID:        traderID,
		ExchangeID:      exchangeID,
		ExchangeType:    exchangeType,
		OrderID:         orderRecord.ID,
		ExchangeOrderID: orderID,
		ExchangeTradeID: tradeID,
		Symbol:          symbol,
		Side:            getSideFromAction(orderAction),
		Price:           exitPrice,
		Quantity:        quantity,
		QuoteQuantity:   exitPrice * quantity,
		Commission:      fee,
		CommissionAsset: "USDT",
		RealizedPnL:     0,
		IsMaker:         false,
		CreatedAt:       time.Now().UTC().UnixMilli(),
	}

	if err := s.store.Order().CreateFill(fillRecord); err != nil {
		logger.Infof("  ⚠️ Failed to record fill: %v", err)
	} else {
		logger.Infof("  ✅ Fill record created: price=%.6f qty=%.6f", exitPrice, quantity)
	}
}

// pollAndUpdateOrderStatus Poll order status and update with fill data
func (s *Server) pollAndUpdateOrderStatus(orderRecordID int64, traderID, exchangeID, exchangeType, orderID, symbol, orderAction string, tempTrader trader.Trader) {
	var actualPrice float64
	var actualQty float64
	var fee float64

	// Wait a bit for order to be filled
	time.Sleep(500 * time.Millisecond)

	// For Lighter, use GetTrades instead of GetOrderStatus (market orders are filled immediately)
	if exchangeType == "lighter" {
		s.pollLighterTradeHistory(orderRecordID, traderID, exchangeID, exchangeType, orderID, symbol, orderAction, tempTrader)
		return
	}

	// For other exchanges, poll GetOrderStatus
	for i := 0; i < 5; i++ {
		status, err := tempTrader.GetOrderStatus(symbol, orderID)
		if err != nil {
			logger.Infof("  ⚠️ GetOrderStatus failed (attempt %d/5): %v", i+1, err)
			time.Sleep(500 * time.Millisecond)
			continue
		}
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
				if err := s.store.Order().UpdateOrderStatus(orderRecordID, "FILLED", actualQty, actualPrice, fee); err != nil {
					logger.Infof("  ⚠️ Failed to update order status: %v", err)
					return
				}

				// Record fill details
				tradeID := fmt.Sprintf("%s-%d", orderID, time.Now().UnixNano())
				fillRecord := &store.TraderFill{
					TraderID:        traderID,
					ExchangeID:      exchangeID,
					ExchangeType:    exchangeType,
					OrderID:         orderRecordID,
					ExchangeOrderID: orderID,
					ExchangeTradeID: tradeID,
					Symbol:          symbol,
					Side:            getSideFromAction(orderAction),
					Price:           actualPrice,
					Quantity:        actualQty,
					QuoteQuantity:   actualPrice * actualQty,
					Commission:      fee,
					CommissionAsset: "USDT",
					RealizedPnL:     0,
					IsMaker:         false,
					CreatedAt:       time.Now().UTC().UnixMilli(),
				}

				if err := s.store.Order().CreateFill(fillRecord); err != nil {
					logger.Infof("  ⚠️ Failed to record fill: %v", err)
				} else {
					logger.Infof("  📝 Fill recorded: price=%.6f, qty=%.6f", actualPrice, actualQty)
				}

				return
			} else if statusStr == "CANCELED" || statusStr == "EXPIRED" || statusStr == "REJECTED" {
				logger.Infof("  ⚠️ Order %s, updating status", statusStr)
				s.store.Order().UpdateOrderStatus(orderRecordID, statusStr, 0, 0, 0)
				return
			}
		}
		time.Sleep(500 * time.Millisecond)
	}

	logger.Infof("  ⚠️ Failed to confirm order fill after polling, order may still be pending")
}

// pollLighterTradeHistory No longer used - Lighter orders are marked as FILLED immediately
// Keeping this function stub for compatibility with other exchanges
func (s *Server) pollLighterTradeHistory(orderRecordID int64, traderID, exchangeID, exchangeType, orderID, symbol, orderAction string, tempTrader trader.Trader) {
	// For Lighter, orders are now recorded as FILLED immediately in recordClosePositionOrder
	// This function is no longer called for Lighter exchange
	logger.Infof("  ℹ️ pollLighterTradeHistory called but not needed (order already marked FILLED)")
}

// getSideFromAction Get order side (BUY/SELL) from order action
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
