package trader

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"nofx/canonical"
	"nofx/logger"
	"nofx/store"
	"nofx/trader/gate"
	"nofx/trader/types"
)

const (
	// DefaultProtectionReconcileInterval 是独立于模型决策周期的 REST 权威对账周期（15–30s 区间内取 20s）。
	DefaultProtectionReconcileInterval = 20 * time.Second
	defaultProtectionWSRetryWait       = 5 * time.Second
	protectionAnomalyNotifyThrottle    = 5 * time.Minute
)

func (at *AutoTrader) beginProtectionMutation(symbol, side string) {
	key := ownPositionKey(symbol, side)
	at.protectionMonitorMu.Lock()
	if at.inFlightProtectionOps == nil {
		at.inFlightProtectionOps = make(map[string]int)
	}
	at.inFlightProtectionOps[key]++
	at.protectionMonitorMu.Unlock()
}

func (at *AutoTrader) endProtectionMutation(symbol, side string) {
	key := ownPositionKey(symbol, side)
	at.protectionMonitorMu.Lock()
	if count := at.inFlightProtectionOps[key]; count <= 1 {
		delete(at.inFlightProtectionOps, key)
	} else {
		at.inFlightProtectionOps[key] = count - 1
	}
	at.protectionMonitorMu.Unlock()
}

func (at *AutoTrader) isProtectionMutationInFlight(symbol, side string) bool {
	key := ownPositionKey(symbol, side)
	at.protectionMonitorMu.RLock()
	active := at.inFlightProtectionOps[key] > 0
	at.protectionMonitorMu.RUnlock()
	return active
}

func (at *AutoTrader) syncOpenBlockLocked() string {
	reason := ""
	switch {
	case at.monitorIncidentOpenBlock != "":
		reason = at.monitorIncidentOpenBlock
	case at.monitorOpenBlockReason != "":
		reason = at.monitorOpenBlockReason
	case at.openBlockReason != "":
		reason = at.openBlockReason
	}
	at.protectionMonitorHealth.OpenBlocked = reason != ""
	at.protectionMonitorHealth.OpenBlockReason = reason
	return reason
}

func (at *AutoTrader) setCycleOpenBlockReason(reason string) {
	at.protectionMonitorMu.Lock()
	at.openBlockReason = reason
	at.syncOpenBlockLocked()
	at.protectionMonitorMu.Unlock()
}

func (at *AutoTrader) effectiveOpenBlockReason() string {
	at.protectionMonitorMu.RLock()
	defer at.protectionMonitorMu.RUnlock()
	switch {
	case at.monitorIncidentOpenBlock != "":
		return at.monitorIncidentOpenBlock
	case at.monitorOpenBlockReason != "":
		return at.monitorOpenBlockReason
	default:
		return at.openBlockReason
	}
}

// ResetProtectionOpenBlock clears a latched missing-SL incident open block (used on restart/manual reset).
func (at *AutoTrader) ResetProtectionOpenBlock() {
	at.protectionMonitorMu.Lock()
	at.monitorIncidentOpenBlock = ""
	at.syncOpenBlockLocked()
	at.protectionMonitorMu.Unlock()
}

// ProtectionMonitorHealth returns a consistent snapshot of the independent protection monitor state.
func (at *AutoTrader) ProtectionMonitorHealth() types.ProtectionMonitorHealth {
	if at == nil {
		return types.ProtectionMonitorHealth{State: "stopped", WSState: "disabled"}
	}
	at.protectionMonitorMu.RLock()
	defer at.protectionMonitorMu.RUnlock()
	h := at.protectionMonitorHealth
	if h.State == "" {
		if _, ok := at.trader.(types.ProtectiveOrderManager); !ok {
			h.State = "unsupported"
		} else {
			h.State = "stopped"
		}
	}
	if h.WSState == "" {
		if _, ok := at.trader.(types.ProtectionEventSubscriber); ok {
			h.WSState = "disconnected"
		} else {
			h.WSState = "disabled"
		}
	}
	if h.ReconcileIntervalMs <= 0 {
		h.ReconcileIntervalMs = at.reconcileInterval().Milliseconds()
	}
	if at.monitorIncidentOpenBlock != "" {
		h.OpenBlocked = true
		h.OpenBlockReason = at.monitorIncidentOpenBlock
	} else if at.monitorOpenBlockReason != "" {
		h.OpenBlocked = true
		h.OpenBlockReason = at.monitorOpenBlockReason
	} else if at.openBlockReason != "" {
		h.OpenBlocked = true
		h.OpenBlockReason = at.openBlockReason
	}
	return h
}

func (at *AutoTrader) reconcileInterval() time.Duration {
	if at.protectionReconcileInterval > 0 {
		return at.protectionReconcileInterval
	}
	return DefaultProtectionReconcileInterval
}

func (at *AutoTrader) wsRetryWait() time.Duration {
	if at.protectionWSBackoff > 0 {
		return at.protectionWSBackoff
	}
	return defaultProtectionWSRetryWait
}

func (at *AutoTrader) updateProtectionWSState(wsState string) {
	at.protectionMonitorMu.Lock()
	at.protectionMonitorHealth.WSState = wsState
	if wsState != "connected" && at.protectionMonitorHealth.State == "running" {
		at.protectionMonitorHealth.State = "degraded"
	} else if wsState == "connected" &&
		at.protectionMonitorHealth.ConsecutiveReadErrors == 0 &&
		at.protectionMonitorHealth.AlertLevel != "critical" &&
		at.protectionMonitorHealth.State == "degraded" {
		at.protectionMonitorHealth.State = "running"
	}
	at.protectionMonitorMu.Unlock()
}

func (at *AutoTrader) syncOrdersNowIfSupported() {
	if at == nil || at.store == nil || at.trader == nil {
		return
	}
	syncer, ok := at.trader.(interface {
		SyncOrdersFromGate(traderID, exchangeID, exchangeType string, st *store.Store) error
	})
	if !ok {
		return
	}
	if err := syncer.SyncOrdersFromGate(at.id, at.exchangeID, at.exchange, at.store); err != nil {
		at.logWarnf("⚠️ [%s] Immediate Gate order sync after position change failed: %v", at.name, err)
	}
}

func (at *AutoTrader) notifyHighPriorityDecisionEvent(reason string) {
	at.protectionMonitorMu.RLock()
	cb := at.onHighPriorityDecisionEvent
	at.protectionMonitorMu.RUnlock()
	if cb != nil {
		cb(reason)
	}
}

func (at *AutoTrader) startProtectionMonitor(stop <-chan struct{}) {
	manager, hasManager := at.trader.(types.ProtectiveOrderManager)
	if !hasManager {
		at.protectionMonitorMu.Lock()
		at.protectionMonitorHealth = types.ProtectionMonitorHealth{
			State:               "unsupported",
			WSState:             "disabled",
			ReconcileIntervalMs: at.reconcileInterval().Milliseconds(),
		}
		at.protectionMonitorMu.Unlock()
		return
	}

	interval := at.reconcileInterval()
	subscriber, hasWS := at.trader.(types.ProtectionEventSubscriber)
	initialWS := "disabled"
	if hasWS {
		initialWS = "reconnecting"
	}
	at.protectionMonitorMu.Lock()
	at.monitorIncidentOpenBlock = ""
	at.monitorOpenBlockReason = ""
	at.protectionMonitorHealth = types.ProtectionMonitorHealth{
		State:               "running",
		WSState:             initialWS,
		ReconcileIntervalMs: interval.Milliseconds(),
	}
	at.protectionMonitorMu.Unlock()

	eventCh := make(chan types.ProtectionMonitorEvent, 1)
	ctx, cancel := context.WithCancel(context.Background())

	at.monitorWg.Add(1)
	go func() {
		defer at.monitorWg.Done()
		defer cancel()

		var subWg sync.WaitGroup
		if hasWS {
			subWg.Add(1)
			go func() {
				defer subWg.Done()
				baseBackoff := at.wsRetryWait()
				maxBackoff := 30 * time.Second
				if baseBackoff > maxBackoff {
					maxBackoff = baseBackoff
				}
				backoff := baseBackoff
				for {
					select {
					case <-ctx.Done():
						return
					default:
					}
					err := subscriber.SubscribeProtectionEvents(
						ctx,
						func(ev types.ProtectionMonitorEvent) {
							at.protectionMonitorMu.Lock()
							at.protectionMonitorHealth.LastEventAtMs = time.Now().UTC().UnixMilli()
							at.protectionMonitorMu.Unlock()
							select {
							case eventCh <- ev:
							default:
							}
						},
						func(state string) {
							at.updateProtectionWSState(state)
							if state == "connected" {
								backoff = baseBackoff
							}
						},
					)
					if ctx.Err() != nil {
						return
					}
					wait := backoff
					if err != nil {
						at.updateProtectionWSState("disconnected")
						if strings.Contains(strings.ToUpper(err.Error()), "FORBIDDEN") && wait < 5*time.Minute {
							wait = 5 * time.Minute
						}
						at.logWarnf("⚠️ Protection WS disconnected (%v); retrying in %v (REST reconciliation continues every %v)", err, wait, interval)
					} else {
						at.updateProtectionWSState("reconnecting")
					}
					timer := time.NewTimer(wait)
					select {
					case <-ctx.Done():
						timer.Stop()
						return
					case <-timer.C:
					}
					backoff *= 2
					if backoff > maxBackoff {
						backoff = maxBackoff
					}
				}
			}()
		}

		logger.Infof("🛡️ [%s] Started independent protection monitor (REST reconcile=%v, ws=%v)", at.name, interval, hasWS)
		prevPositions := at.reconcileProtectionOnce(at.trader, manager, hasWS)

		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-stop:
				cancel()
				subWg.Wait()
				at.protectionMonitorMu.Lock()
				at.protectionMonitorHealth.State = "stopped"
				if hasWS {
					at.protectionMonitorHealth.WSState = "disconnected"
				}
				at.protectionMonitorMu.Unlock()
				logger.Infof("⏹ [%s] Stopped independent protection monitor", at.name)
				return
			case ev := <-eventCh:
				at.logInfof("⚡ [%s] Protection event trigger (%s %s %s); running immediate REST reconciliation", at.name, ev.Channel, ev.Event, ev.Symbol)
				changed := at.reconcileProtectionOnce(at.trader, manager, hasWS)
				if changed != nil && prevPositions != nil && !sameBoolMap(prevPositions, changed) {
					at.syncOrdersNowIfSupported()
					at.notifyHighPriorityDecisionEvent("position_changed")
				}
				if changed != nil {
					prevPositions = changed
				}
			case <-ticker.C:
				nextPositions := at.reconcileProtectionOnce(at.trader, manager, hasWS)
				if nextPositions != nil && prevPositions != nil && !sameBoolMap(prevPositions, nextPositions) {
					at.syncOrdersNowIfSupported()
					at.notifyHighPriorityDecisionEvent("position_changed")
				}
				if nextPositions != nil {
					prevPositions = nextPositions
				}
			}
		}
	}()
}

func sameBoolMap(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// reconcileProtectionOnce executes a single authoritative REST reconciliation pass across
// this trader's own open positions (D40), enforcing the deterministic 3-tier policy.
// Returns the observed own-position key set when GetPositions succeeded, or nil on read failure.
func (at *AutoTrader) reconcileProtectionOnce(adapter Trader, manager types.ProtectiveOrderManager, hasWS bool) map[string]bool {
	nowMs := time.Now().UTC().UnixMilli()
	staleAfterMs := int64(types.DefaultProtectionStaleAfterMs)
	if candidate := at.reconcileInterval().Milliseconds() * 3; candidate > staleAfterMs {
		staleAfterMs = candidate
	}

	if refresher, ok := adapter.(interface{ ClearPositionsCache() }); ok {
		refresher.ClearPositionsCache()
	}
	positions, err := adapter.GetPositions()
	if err != nil {
		at.recordProtectionReadFailure(fmt.Sprintf("position read failed: %v", err))
		return nil
	}

	ownKeys := make(map[string]bool)
	var readErrors []string
	var warningMessages []string
	var criticalMessages []string
	alertReasons := []types.ProtectionIssue{}
	incidentTriggered := false

	for _, pos := range positions {
		symbol, _ := pos["symbol"].(string)
		side, _ := pos["side"].(string)
		qty, _ := pos["positionAmt"].(float64)
		if qty == 0 || !at.isOwnPosition(symbol, side) {
			continue
		}
		posKey := positionCacheKey(symbol, side)
		ownKeys[posKey] = true

		// Skip positions actively being opened or having their SL/TP replaced so we never
		// race against trigger propagation or replaceProtectionCancelFirst's cancel-before-create gap.
		if at.isProtectionMutationInFlight(symbol, side) {
			at.logInfof("⏭ [%s] Skipping protection reconciliation for %s %s while open/update is in flight",
				at.name, strings.ToUpper(side), symbol)
			continue
		}

		protection, err := manager.PositionProtection(symbol, side)
		if err != nil {
			reason := fmt.Sprintf("status unavailable: %v", err)
			alertReasons = append(alertReasons, protectionReadFailedReason(symbol, side))
			at.setPositionProtectionSnapshot(posKey, positionProtectionSnapshot{
				Status:        types.ProtectionStatusUnreadable,
				CoverageValid: false,
				Reason:        reason,
				CapturedAtMs:  nowMs,
				StaleAfterMs:  staleAfterMs,
			})
			readErrors = append(readErrors, fmt.Sprintf("%s %s: %v", strings.ToUpper(side), symbol, err))
			continue
		}

		status := protection.Status
		if status == "" {
			status = types.EvaluateProtectionStatus(protection.StopLoss > 0, protection.TakeProfit > 0)
		}

		switch status {
		case types.ProtectionStatusBothActive:
			at.setPositionProtectionSnapshot(posKey, positionProtectionSnapshot{
				StopLoss:          protection.StopLoss,
				TakeProfit:        protection.TakeProfit,
				StopLossOrderID:   protection.StopLossOrderID,
				TakeProfitOrderID: protection.TakeProfitOrderID,
				StopLossStatus:    protection.StopLossOrderStatus,
				TakeProfitStatus:  protection.TakeProfitOrderStatus,
				Status:            types.ProtectionStatusBothActive,
				CoverageValid:     protection.CoverageValid,
				Reason:            "",
				CapturedAtMs:      nowMs,
				StaleAfterMs:      staleAfterMs,
			}.withProtection(protection))

		case types.ProtectionStatusSLOnly:
			at.setPositionProtectionSnapshot(posKey, positionProtectionSnapshot{
				StopLoss:          protection.StopLoss,
				TakeProfit:        protection.TakeProfit,
				StopLossOrderID:   protection.StopLossOrderID,
				TakeProfitOrderID: protection.TakeProfitOrderID,
				StopLossStatus:    protection.StopLossOrderStatus,
				TakeProfitStatus:  protection.TakeProfitOrderStatus,
				Status:            types.ProtectionStatusSLOnly,
				CoverageValid:     false,
				Reason:            protection.Reason,
				CapturedAtMs:      nowMs,
				StaleAfterMs:      staleAfterMs,
			}.withProtection(protection))
			msg := fmt.Sprintf("%s %s missing take profit (stop loss active at %v)", strings.ToUpper(side), symbol, protection.StopLoss)
			warningMessages = append(warningMessages, msg)
			at.logWarnf("⚠️ [%s] Protection monitor warning: %s", at.name, msg)
			alertReasons = append(alertReasons, protectionPositionAlertReasons(symbol, side, protection, status)...)

		case types.ProtectionStatusTPOnly, types.ProtectionStatusMissing:
			second, secondErr := manager.PositionProtection(symbol, side)
			if secondErr != nil {
				reason := fmt.Sprintf("second protection read failed: %v", secondErr)
				alertReasons = append(alertReasons, protectionReadFailedReason(symbol, side))
				at.setPositionProtectionSnapshot(posKey, positionProtectionSnapshot{
					Status:        types.ProtectionStatusUnreadable,
					CoverageValid: false,
					Reason:        reason,
					CapturedAtMs:  nowMs,
					StaleAfterMs:  staleAfterMs,
				})
				readErrors = append(readErrors, fmt.Sprintf("%s %s: %s", strings.ToUpper(side), symbol, reason))
				continue
			}
			secondStatus := second.Status
			if secondStatus == "" {
				secondStatus = types.EvaluateProtectionStatus(second.StopLoss > 0, second.TakeProfit > 0)
			}
			if secondStatus == types.ProtectionStatusUnreadable || secondStatus == types.ProtectionStatusNotCaptured {
				alertReasons = append(alertReasons, protectionReadFailedReason(symbol, side))
				reason := second.Reason
				if reason == "" {
					reason = fmt.Sprintf("second protection read returned %s", secondStatus)
				}
				at.setPositionProtectionSnapshot(posKey, positionProtectionSnapshot{
					Status:        types.ProtectionStatusUnreadable,
					CoverageValid: false,
					Reason:        reason,
					CapturedAtMs:  nowMs,
					StaleAfterMs:  staleAfterMs,
				})
				readErrors = append(readErrors, fmt.Sprintf("%s %s: %s", strings.ToUpper(side), symbol, reason))
				continue
			}
			if !isMissingStopLossStatus(string(secondStatus)) || second.StopLoss > 0 {
				at.logWarnf("⚠️ [%s] %s %s looked missing SL but second read returned %s (sl=%v); leaving open",
					at.name, strings.ToUpper(side), symbol, secondStatus, second.StopLoss)
				at.setPositionProtectionSnapshot(posKey, positionProtectionSnapshot{
					StopLoss:          second.StopLoss,
					TakeProfit:        second.TakeProfit,
					StopLossOrderID:   second.StopLossOrderID,
					TakeProfitOrderID: second.TakeProfitOrderID,
					StopLossStatus:    second.StopLossOrderStatus,
					TakeProfitStatus:  second.TakeProfitOrderStatus,
					Status:            secondStatus,
					CoverageValid:     second.CoverageValid,
					Reason:            second.Reason,
					CapturedAtMs:      nowMs,
					StaleAfterMs:      staleAfterMs,
				}.withProtection(second))
				if secondStatus == types.ProtectionStatusSLOnly {
					warningMessages = append(warningMessages, fmt.Sprintf("%s %s missing take profit (stop loss active at %v)", strings.ToUpper(side), symbol, second.StopLoss))
					alertReasons = append(alertReasons, protectionPositionAlertReasons(symbol, side, second, secondStatus)...)
				}
				continue
			}

			// Confirm the position itself still exists live on exchange before firing an emergency close,
			// so a stop-loss fill that already closed the position between reads never latches an incident block.
			if refresher, ok := adapter.(interface{ ClearPositionsCache() }); ok {
				refresher.ClearPositionsCache()
			}
			if freshPositions, posErr := adapter.GetPositions(); posErr == nil {
				targetKey := ownPositionKey(symbol, side)
				stillOpen := false
				for _, fp := range freshPositions {
					fSym, _ := fp["symbol"].(string)
					fSide, _ := fp["side"].(string)
					fQty, _ := fp["positionAmt"].(float64)
					if fQty != 0 && ownPositionKey(fSym, fSide) == targetKey {
						stillOpen = true
						break
					}
				}
				if !stillOpen {
					at.logInfof("  ✅ [%s] %s %s already closed on exchange before emergency close", at.name, strings.ToUpper(side), symbol)
					at.ClearPeakPnLCache(symbol, side)
					delete(ownKeys, posKey)
					continue
				}
			}

			at.logErrorf("🚨 [%s] Protection monitor confirmed %s %s missing stop loss (status=%s); executing emergency close and blocking new opens",
				at.name, strings.ToUpper(side), symbol, secondStatus)
			if closeErr := at.emergencyClosePositionWith(adapter, symbol, side); closeErr != nil {
				if errors.Is(closeErr, types.ErrPositionNotFound) {
					at.logInfof("  ✅ [%s] %s %s was already closed on exchange", at.name, strings.ToUpper(side), symbol)
					at.ClearPeakPnLCache(symbol, side)
					delete(ownKeys, posKey)
					continue
				}
				incidentTriggered = true
				msg := fmt.Sprintf("%s %s lost stop loss and emergency close FAILED: %v", strings.ToUpper(side), symbol, closeErr)
				criticalMessages = append(criticalMessages, msg)
				alertReasons = append(alertReasons, positionCodeReason("emergency_close_failed", symbol, side))
				at.setPositionProtectionSnapshot(posKey, positionProtectionSnapshot{
					Status:        secondStatus,
					CoverageValid: false,
					Reason:        msg,
					CapturedAtMs:  nowMs,
					StaleAfterMs:  staleAfterMs,
				}.withProtection(second))
			} else {
				incidentTriggered = true
				at.ClearPeakPnLCache(symbol, side)
				delete(ownKeys, posKey)
				criticalMessages = append(criticalMessages, fmt.Sprintf("%s %s lost stop loss and was emergency-closed", strings.ToUpper(side), symbol))
				alertReasons = append(alertReasons, positionCodeReason("stop_loss_emergency_closed", symbol, side))
			}

		default:
			alertReasons = append(alertReasons, protectionReadFailedReason(symbol, side))
			at.setPositionProtectionSnapshot(posKey, positionProtectionSnapshot{
				Status:        types.ProtectionStatusUnreadable,
				CoverageValid: false,
				Reason:        protection.Reason,
				CapturedAtMs:  nowMs,
				StaleAfterMs:  staleAfterMs,
			}.withProtection(protection))
			readErrors = append(readErrors, fmt.Sprintf("%s %s: unexpected status %q", strings.ToUpper(side), symbol, status))
		}
	}

	notifyAnomaly := false
	now := time.Now()
	at.protectionMonitorMu.Lock()
	h := at.protectionMonitorHealth
	h.ReconcileIntervalMs = at.reconcileInterval().Milliseconds()
	h.PositionSnapshotAtMs = nowMs
	if incidentTriggered && len(criticalMessages) > 0 {
		at.monitorIncidentOpenBlock = strings.Join(criticalMessages, "; ")
	}
	if len(readErrors) > 0 {
		h.ConsecutiveReadErrors++
		h.LastReconcileError = strings.Join(readErrors, "; ")
		at.monitorOpenBlockReason = "protection unreadable: " + h.LastReconcileError
	} else {
		h.ConsecutiveReadErrors = 0
		h.LastReconcileAtMs = nowMs
		h.LastReconcileError = ""
		at.monitorOpenBlockReason = ""
	}
	if hasWS && h.WSState != "connected" {
		alertReasons = append(alertReasons, types.ProtectionIssue{Code: "push_disconnected", Params: map[string]string{}})
	}
	h.AlertReasons = dedupProtectionIssues(alertReasons)
	messages := append([]string{}, criticalMessages...)
	messages = append(messages, readErrors...)
	messages = append(messages, warningMessages...)
	if len(criticalMessages) == 0 && at.monitorIncidentOpenBlock != "" {
		messages = append(messages, at.monitorIncidentOpenBlock)
	}
	h.AlertMessage = strings.Join(dedupNonEmptyStrings(messages), "; ")
	switch {
	case len(criticalMessages) > 0 || at.monitorIncidentOpenBlock != "" || len(readErrors) > 0:
		h.State = "degraded"
		h.AlertLevel = "critical"
	case len(warningMessages) > 0:
		h.AlertLevel = "warning"
		if hasWS && h.WSState != "connected" {
			h.State = "degraded"
		} else {
			h.State = "running"
		}
	default:
		h.AlertLevel = ""
		if hasWS && h.WSState != "connected" {
			h.State = "degraded"
		} else {
			h.State = "running"
		}
	}
	if incidentTriggered {
		at.protectionAnomalyActive = true
		at.lastProtectionAnomalyNotifyAt = now
		notifyAnomaly = true
	} else if len(readErrors) > 0 {
		if !at.protectionAnomalyActive || now.Sub(at.lastProtectionAnomalyNotifyAt) >= protectionAnomalyNotifyThrottle {
			at.protectionAnomalyActive = true
			at.lastProtectionAnomalyNotifyAt = now
			notifyAnomaly = true
		}
	} else {
		at.protectionAnomalyActive = false
	}
	at.protectionMonitorHealth = h
	at.syncOpenBlockLocked()
	at.protectionMonitorMu.Unlock()

	if notifyAnomaly {
		at.notifyHighPriorityDecisionEvent("protection_anomaly")
	}
	return ownKeys
}

func (at *AutoTrader) recordProtectionReadFailure(msg string) {
	now := time.Now()
	notify := false
	at.protectionMonitorMu.Lock()
	h := at.protectionMonitorHealth
	h.ConsecutiveReadErrors++
	h.PositionSnapshotAtMs = 0
	h.LastReconcileError = msg
	h.AlertReasons = []types.ProtectionIssue{{Code: "position_read_failed", Params: map[string]string{}}}
	h.State = "degraded"
	h.AlertLevel = "critical"
	h.AlertMessage = msg
	at.monitorOpenBlockReason = "protection unreadable: " + msg
	at.protectionMonitorHealth = h
	at.syncOpenBlockLocked()
	if !at.protectionAnomalyActive || now.Sub(at.lastProtectionAnomalyNotifyAt) >= protectionAnomalyNotifyThrottle {
		at.protectionAnomalyActive = true
		at.lastProtectionAnomalyNotifyAt = now
		notify = true
	}
	at.protectionMonitorMu.Unlock()
	at.logErrorf("🚨 [%s] Protection monitor read failure: %s (blocking new opens, NOT closing positions)", at.name, msg)
	if notify {
		at.notifyHighPriorityDecisionEvent("protection_unreadable")
	}
}

func positionCodeReason(code, symbol, side string) types.ProtectionIssue {
	return types.ProtectionIssue{
		Code: code,
		Params: map[string]string{
			"symbol": canonical.Symbol(symbol),
			"side":   strings.ToLower(strings.TrimSpace(side)),
		},
	}
}

func protectionReadFailedReason(symbol, side string) types.ProtectionIssue {
	return positionCodeReason("protection_read_failed", symbol, side)
}

func protectionPositionAlertReasons(symbol, side string, p types.PositionProtection, status types.ProtectionStatus) []types.ProtectionIssue {
	out := make([]types.ProtectionIssue, 0, len(p.Issues))
	for _, iss := range p.Issues {
		params := make(map[string]string, len(iss.Params)+2)
		for k, v := range iss.Params {
			params[k] = v
		}
		params["symbol"] = canonical.Symbol(symbol)
		params["side"] = strings.ToLower(strings.TrimSpace(side))
		out = append(out, types.ProtectionIssue{Code: iss.Code, Params: params})
	}
	if len(out) == 0 && status == types.ProtectionStatusSLOnly {
		r := positionCodeReason("missing", symbol, side)
		r.Params["kind"] = "take_profit"
		out = append(out, r)
	}
	return out
}

func dedupProtectionIssues(in []types.ProtectionIssue) []types.ProtectionIssue {
	out := make([]types.ProtectionIssue, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, iss := range in {
		params := iss.Params
		if params == nil {
			params = map[string]string{}
		}
		key := iss.Code + "\x1f" + params["kind"] + "\x1f" + params["symbol"] + "\x1f" + params["side"] + "\x1f" + params["reason"]
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, types.ProtectionIssue{Code: iss.Code, Params: params})
	}
	return out
}

func dedupNonEmptyStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// emergencyClosePositionWith closes one own position through the given adapter.
// The running monitor passes at.trader (the gated instance); the post-stop
// keeper passes its separate probe adapter, so the stopped decision instance's
// revoked authority stays closed.
func (at *AutoTrader) emergencyClosePositionWith(adapter Trader, symbol, side string) error {
	switch side {
	case "long":
		order, err := adapter.CloseLong(symbol, 0) // 0 = close all
		if err != nil {
			return err
		}
		logger.Infof("✅ Emergency close long position succeeded, order ID: %v", order["orderId"])
	case "short":
		order, err := adapter.CloseShort(symbol, 0) // 0 = close all
		if err != nil {
			return err
		}
		logger.Infof("✅ Emergency close short position succeeded, order ID: %v", order["orderId"])
	default:
		return fmt.Errorf("unknown position direction: %s", side)
	}
	return nil
}

// StopKeeperSyncInterval is how often a stopped trader's keeper reconciles
// orders and fills. It is a var so tests can shorten the cadence.
var StopKeeperSyncInterval = 30 * time.Second

// StartStopKeeper keeps a stopped trader's protection duties alive: order and
// fill reconciliation, protection checks and the already authorized emergency
// close on a position that lost its stop. It never runs a decision cycle. The
// adapter is the keeper's own probe instance; the stopped decision instance
// stays revoked.
func (at *AutoTrader) StartStopKeeper(adapter Trader, stop <-chan struct{}) {
	at.StartStopKeeperWithDone(adapter, stop, nil)
}

// StartStopKeeperWithDone is StartStopKeeper with a channel closed when the
// keeper goroutine exits, so a removal can wait for its last pass.
func (at *AutoTrader) StartStopKeeperWithDone(adapter Trader, stop <-chan struct{}, done chan struct{}, onCheck ...func(error)) {
	if at == nil || adapter == nil || stop == nil {
		return
	}
	// The keeper may replace protection after the stop; its stages persist on
	// the same intent family so recovery can read them back (AC-11).
	if at.store != nil {
		if setter, ok := adapter.(interface {
			SetProtectionStageRecorder(gate.ProtectionStageRecorder)
		}); ok {
			setter.SetProtectionStageRecorder(at.store.ProtectionReplacement())
		}
	}
	syncer, hasSync := adapter.(interface {
		SyncOrdersFromGate(traderID, exchangeID, exchangeType string, st *store.Store) error
	})
	manager, hasManager := adapter.(types.ProtectiveOrderManager)
	interval := StopKeeperSyncInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	runPass := func() {
		var checkErr error
		if hasSync && at.store != nil {
			if err := syncer.SyncOrdersFromGate(at.id, at.exchangeID, at.exchange, at.store); err != nil {
				at.logWarnf("⚠️ [%s] Stopped-trader order sync failed: %v", at.name, err)
				checkErr = err
			}
		}
		if hasManager && at.store != nil {
			if at.reconcileProtectionOnce(adapter, manager, false) == nil && checkErr == nil {
				checkErr = errors.New("keeper position read failed")
			}
		}
		if len(onCheck) > 0 && onCheck[0] != nil {
			onCheck[0](checkErr)
		}
	}
	at.monitorWg.Add(1)
	go func() {
		defer at.monitorWg.Done()
		if done != nil {
			defer close(done)
		}
		// One immediate pass so a fill that happened before the stop is not
		// left for the first tick.
		runPass()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				logger.Infof("⏹ [%s] Stopped post-stop protection keeper", at.name)
				return
			case <-ticker.C:
				runPass()
			}
		}
	}()
	logger.Infof("🛡️ [%s] Started post-stop protection keeper (reconcile every %v)", at.name, interval)
}
