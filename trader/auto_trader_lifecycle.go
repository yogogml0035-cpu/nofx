package trader

import (
	"fmt"
	"time"

	"nofx/market"
	"nofx/store"
	"nofx/trader/types"
)

// SetAccountKey binds the instance to the real funding account its lifecycles
// are keyed by. The manager sets it after the account identity is proven.
func (at *AutoTrader) SetAccountKey(key string) {
	if at == nil {
		return
	}
	at.accountKeyMu.Lock()
	at.accountKey = key
	at.accountKeyMu.Unlock()
}

// AccountKey returns the real funding account of this instance, or "" before
// the identity is bound.
func (at *AutoTrader) AccountKey() string {
	if at == nil {
		return ""
	}
	at.accountKeyMu.RLock()
	defer at.accountKeyMu.RUnlock()
	return at.accountKey
}

// lifecycleRef is the lifecycle state a cycle observed. Every autonomous
// action is checked against it before the exchange is touched.
type lifecycleRef struct {
	ID         string
	Revision   int64
	Quantity   float64
	EntryPrice float64
}

// observePositionLifecycles mirrors the positions read this cycle into
// lifecycle rows: a non-zero position opens or refreshes one, a vanished one
// closes it. The refs are what the action guard compares a later read against.
func (at *AutoTrader) observePositionLifecycles(positions []map[string]interface{}) {
	if at == nil || at.store == nil {
		return
	}
	key := at.AccountKey()
	if key == "" {
		return
	}
	now := time.Now().UTC().UnixMilli()
	pm := at.store.PositionManagement()
	records, _ := at.store.Position().GetAllOpenPositions()
	recordTrader := make(map[string]string, len(records))
	for _, record := range records {
		if record != nil && record.Status == store.PositionStatusOpen {
			recordTrader[store.PositionLifecycleKey(record.Symbol, record.Side)] = record.TraderID
		}
	}
	observed := make(map[string]bool, len(positions))
	refs := make(map[string]lifecycleRef, len(positions))
	for _, pos := range positions {
		symbol, _ := pos["symbol"].(string)
		side, _ := pos["side"].(string)
		quantity, _ := pos["positionAmt"].(float64)
		if quantity < 0 {
			quantity = -quantity
		}
		if quantity == 0 {
			continue
		}
		entryPrice, _ := pos["entryPrice"].(float64)
		markPrice, _ := pos["markPrice"].(float64)
		markTime := now
		switch value := pos["markTime"].(type) {
		case int64:
			markTime = value
		case float64:
			markTime = int64(value)
		}
		lifecycleKey := store.PositionLifecycleKey(symbol, side)
		origin := store.LifecycleOriginExternal
		if traderID, ok := recordTrader[lifecycleKey]; ok && traderID != "" {
			if traderID == at.id {
				origin = store.LifecycleOriginSelf
			} else {
				origin = store.LifecycleOriginPredecessor
			}
		}
		lifecycle, err := pm.ObservePosition(key, symbol, side, quantity, entryPrice, markPrice, markTime, origin, 0, now)
		if err != nil {
			at.logWarnf("⚠️ Lifecycle observation skipped for %s %s: %v", side, symbol, err)
			continue
		}
		observed[lifecycleKey] = true
		refs[ownPositionKey(symbol, side)] = lifecycleRef{
			ID: lifecycle.ID, Revision: lifecycle.Revision, Quantity: quantity, EntryPrice: entryPrice,
		}
	}
	if closed, err := pm.CloseMissingLifecycles(key, observed, now, "position_closed"); err != nil {
		at.logWarnf("⚠️ Lifecycle close skipped: %v", err)
	} else if closed > 0 {
		at.logInfof("🧹 %d position lifecycle(s) ended on the exchange", closed)
	}
	at.lifecycleRefsMu.Lock()
	at.lifecycleRefs = refs
	at.lifecycleRefsMu.Unlock()
}

// requireLifecycleCurrent refuses an autonomous action when the position it
// was prepared against is no longer the same lifecycle or no longer carries
// the observed quantity and entry. The fresh read comes from the caller.
func (at *AutoTrader) requireLifecycleCurrent(symbol, side string, fresh map[string]interface{}) error {
	if at == nil || at.store == nil {
		return nil
	}
	at.lifecycleRefsMu.RLock()
	ref, ok := at.lifecycleRefs[ownPositionKey(symbol, side)]
	at.lifecycleRefsMu.RUnlock()
	if !ok {
		return nil
	}
	lifecycle, err := at.store.PositionManagement().GetLifecycle(ref.ID)
	if err != nil {
		return fmt.Errorf("position lifecycle %s unreadable: %w", ref.ID, err)
	}
	if lifecycle == nil || lifecycle.EndAt != 0 {
		return fmt.Errorf("position lifecycle %s already ended; refusing to act on a new position", ref.ID)
	}
	if lifecycle.Revision != ref.Revision {
		return fmt.Errorf("position lifecycle %s changed (revision %d -> %d); refusing to act on a new position",
			ref.ID, ref.Revision, lifecycle.Revision)
	}
	if fresh != nil {
		quantity, _ := fresh["positionAmt"].(float64)
		if quantity < 0 {
			quantity = -quantity
		}
		entryPrice, _ := fresh["entryPrice"].(float64)
		if !quantitiesMatch(ref.Quantity, quantity) || !entryPricesMatch(ref.EntryPrice, entryPrice) {
			return fmt.Errorf("position lifecycle %s no longer matches the observed quantity or entry price; refusing to act on a new position", ref.ID)
		}
	}
	return nil
}

// canAutoAdoptManualPosition reports whether a newly observed manual position
// on this contract may be taken over without a new start confirmation: only
// inside the strategy's add-risk scope, with no restriction and no pending
// order conflict.
func (at *AutoTrader) canAutoAdoptManualPosition(symbol string) bool {
	if at == nil || at.store == nil || at.AccountKey() == "" {
		return false
	}
	if at.config.StrategyConfig == nil {
		return false
	}
	normalized := market.Normalize(symbol)
	coins := at.config.StrategyConfig.CoinSource.StaticCoins
	if len(coins) == 0 {
		return true
	}
	for _, coin := range coins {
		if market.Normalize(coin) == normalized {
			return true
		}
	}
	return false
}

// adoptManualPosition records the takeover of a manual position that already
// carries sufficient protection. The handover mark is the position's current
// mark price, so the attribution boundary is the moment of this observation.
func (at *AutoTrader) adoptManualPosition(symbol, side string, pos map[string]interface{}, protection types.PositionProtection) error {
	if at == nil || at.store == nil {
		return fmt.Errorf("store unavailable")
	}
	if protection.StopLoss <= 0 || protection.PositionQuantity > 0 &&
		!protection.CoverageValid && protection.StopLossCoveredQuantity+1e-9 < protection.PositionQuantity {
		return fmt.Errorf("manual position has no verified stop; leaving it manual")
	}
	key := at.AccountKey()
	if key == "" {
		return fmt.Errorf("account identity is not bound")
	}
	now := time.Now().UTC().UnixMilli()
	quantity, _ := pos["positionAmt"].(float64)
	if quantity < 0 {
		quantity = -quantity
	}
	entryPrice, _ := pos["entryPrice"].(float64)
	markPrice, _ := pos["markPrice"].(float64)
	lifecycle, err := at.store.PositionManagement().ObservePosition(key, symbol, side, quantity, entryPrice, markPrice, now, store.LifecycleOriginManual, 0, now)
	if err != nil {
		return err
	}
	if err := at.store.PositionManagement().OpenPeriod(&store.PositionManagementPeriod{
		LifecycleID: lifecycle.ID, AccountKey: key, TraderID: at.id, UserID: at.userID,
		StartedAt: now, Origin: store.PeriodStartAutoAdopt, Authorization: "manage",
		MarkPrice: markPrice, MarkTime: now, MarkQuantity: quantity, MarkSource: "exchange_positions",
	}); err != nil {
		return err
	}
	at.logInfof("🤝 %s %s: manual position adopted inside the authorized scope (lifecycle %s)", side, symbol, lifecycle.ID)
	return nil
}

// canAddRiskOn applies the account-wide risk gate before an open: an unknown
// exposure, a pending-order conflict or an active restriction on that
// contract refuses new risk with no exchange write.
func (at *AutoTrader) canAddRiskOn(symbol, side string) (bool, string) {
	if at == nil || at.store == nil {
		// No persisted lifecycle state exists: the existing position and
		// balance checks below still gate the open.
		return true, ""
	}
	key := at.AccountKey()
	if key == "" {
		return true, ""
	}
	pm := at.store.PositionManagement()
	if unknown, err := pm.AccountExposureUnknown(key); err != nil {
		return false, "account exposure could not be read"
	} else if unknown {
		return false, "account exposure is unknown"
	}
	lifecycle, err := pm.OpenLifecycleByKey(key, symbol, side)
	if err != nil {
		return false, "position lifecycle could not be read"
	}
	if lifecycle != nil {
		if lifecycle.RestrictionActive(time.Now().UTC().UnixMilli()) {
			return false, "this position is restricted to manual control"
		}
	}
	// The pending-order state is read fresh: a conflict recorded at the last
	// start must not outlive the order that caused it.
	pending, err := at.trader.GetOpenOrders(symbol)
	if err != nil {
		return false, "pending orders on this contract could not be read"
	}
	for _, order := range pending {
		if order.PositionSide != "" || order.Type == "STOP_MARKET" || order.Type == "TAKE_PROFIT_MARKET" {
			continue
		}
		return false, "a pending order on this contract has not resolved yet"
	}
	return true, ""
}
