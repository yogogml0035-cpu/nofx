package trader

import (
	"fmt"
	"math"
	"strings"
	"time"

	"nofx/logger"
	"nofx/market"
	"nofx/store"
)

const (
	defaultWatchpointPollInterval = 10 * time.Second
	defaultWatchpointCooldownMs   = int64(3 * 60 * 1000) // 3m per symbol cooldown after a watchpoint wakeup
)

// evaluateWatchpointTrigger checks whether a live price hits an armed predictive watchpoint.
// Returns (hitKind, true) when triggered, or ("", false) otherwise.
func evaluateWatchpointTrigger(m *store.TraderMemory, price float64) (string, bool) {
	if m == nil || !m.HasWatchpoint() || price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return "", false
	}
	if m.WatchZoneLow > 0 && m.WatchZoneHigh > 0 && m.WatchZoneLow <= m.WatchZoneHigh {
		// Ignore a watch_zone that wraps the entire [watch_below, watch_above] breakout corridor,
		// which would otherwise fire false zone_hit wakeups while price chops inside the wait range.
		enclosesCorridor := m.WatchAbove > 0 && m.WatchBelow > 0 &&
			m.WatchZoneLow <= m.WatchBelow && m.WatchZoneHigh >= m.WatchAbove
		if !enclosesCorridor && price >= m.WatchZoneLow && price <= m.WatchZoneHigh {
			return "zone_hit", true
		}
	}
	if m.WatchAbove > 0 && price >= m.WatchAbove {
		return "break_above", true
	}
	if m.WatchBelow > 0 && price <= m.WatchBelow {
		return "break_below", true
	}
	return "", false
}

func (at *AutoTrader) watchpointPollIntervalDuration() time.Duration {
	if at.watchpointPollInterval > 0 {
		return at.watchpointPollInterval
	}
	return defaultWatchpointPollInterval
}

func (at *AutoTrader) watchpointCooldownDurationMs() int64 {
	if at.watchpointCooldownMs > 0 {
		return at.watchpointCooldownMs
	}
	return defaultWatchpointCooldownMs
}

func (at *AutoTrader) fetchWatchpointPrice(symbol string) (float64, error) {
	if at.watchpointPriceFn != nil {
		return at.watchpointPriceFn(symbol)
	}
	if at.exchange == "gate" {
		ticker, err := market.GetGateTicker(symbol)
		if err != nil {
			return 0, err
		}
		if ticker.Last <= 0 {
			return 0, fmt.Errorf("gate ticker returned non-positive last price for %s", symbol)
		}
		return ticker.Last, nil
	}
	if at.trader != nil {
		return at.trader.GetMarketPrice(symbol)
	}
	return 0, fmt.Errorf("no price source available for %s", symbol)
}

func (at *AutoTrader) ownOpenPositionCount() int {
	seen := make(map[string]bool)
	at.selfOpenedMutex.RLock()
	for k := range at.selfOpenedPositions {
		seen[k] = true
	}
	at.selfOpenedMutex.RUnlock()
	if at.store != nil {
		if openRows, err := at.store.Position().GetOpenPositions(at.id); err == nil {
			for _, row := range openRows {
				seen[ownPositionKey(row.Symbol, row.Side)] = true
			}
		}
	}
	return len(seen)
}

func (at *AutoTrader) startWatchpointMonitor(stop <-chan struct{}) {
	if at.IsGridStrategy() || at.store == nil {
		return
	}
	interval := at.watchpointPollIntervalDuration()
	at.monitorWg.Add(1)
	go func() {
		defer at.monitorWg.Done()
		logger.Infof("🎯 [%s] Started predictive watchpoint monitor (poll=%v, zero-LLM-cost)", at.name, interval)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				logger.Infof("⏹ [%s] Stopped predictive watchpoint monitor", at.name)
				return
			case <-ticker.C:
				at.evaluateWatchpointsOnce(stop)
			}
		}
	}()
}

// evaluateWatchpointsOnce inspects active armed trader memories against live prices.
// Performs zero network requests whenever no active watchpoints are armed or opening is blocked.
func (at *AutoTrader) evaluateWatchpointsOnce(stop <-chan struct{}) bool {
	if at == nil || at.store == nil || at.IsGridStrategy() {
		return false
	}
	if stop != nil {
		select {
		case <-stop:
			return false
		default:
		}
	}
	// Skip while a decision cycle is already in progress evaluating all candidate symbols.
	if at.cycleInFlight.Load() {
		return false
	}
	// Do not wake for new entries while opening is blocked, paused, in safe mode, or at MaxPositions.
	if at.effectiveOpenBlockReason() != "" {
		return false
	}
	if safe, _ := at.IsSafeMode(); safe {
		return false
	}
	if !at.stopUntil.IsZero() && time.Now().Before(at.stopUntil) {
		return false
	}
	if at.strategyEngine != nil {
		maxPos := at.strategyEngine.GetRiskControlConfig().MaxPositions
		if maxPos > 0 && at.ownOpenPositionCount() >= maxPos {
			return false
		}
	}

	nowMs := time.Now().UTC().UnixMilli()
	memories, err := at.store.TraderMemory().ListActive(at.id, nowMs, 20)
	if err != nil || len(memories) == 0 {
		return false
	}

	cooldownMs := at.watchpointCooldownDurationMs()
	var armed []*store.TraderMemory
	for _, m := range memories {
		if m == nil || m.Symbol == "" || !m.HasWatchpoint() {
			continue
		}
		if m.LastTriggeredAtMs > 0 && nowMs-m.LastTriggeredAtMs < cooldownMs {
			continue
		}
		normSym := normalizeUniverseSymbol(m.Symbol)
		at.watchpointFiredMu.Lock()
		inMemFired := at.watchpointLastFired[normSym]
		at.watchpointFiredMu.Unlock()
		if inMemFired > 0 && nowMs-inMemFired < cooldownMs {
			continue
		}
		// Skip symbols that already have an open position managed by this trader.
		if at.isOwnPosition(m.Symbol, "long") || at.isOwnPosition(m.Symbol, "short") {
			continue
		}
		armed = append(armed, m)
	}
	if len(armed) == 0 {
		return false
	}

	// Restrict wakeups to configured candidate symbols (fail closed if universe lookup fails or is empty).
	var allowed map[string]bool
	if at.strategyEngine != nil {
		candidates, err := at.strategyEngine.GetCandidateCoins()
		if err != nil || len(candidates) == 0 {
			return false
		}
		allowed = make(map[string]bool, len(candidates))
		for _, c := range candidates {
			allowed[normalizeUniverseSymbol(c.Symbol)] = true
		}
	}

	priceCache := make(map[string]float64, len(armed))
	for _, m := range armed {
		if stop != nil {
			select {
			case <-stop:
				return false
			default:
			}
		}
		normSym := normalizeUniverseSymbol(m.Symbol)
		if allowed != nil && !allowed[normSym] {
			continue
		}
		price, ok := priceCache[normSym]
		if !ok {
			fetched, err := at.fetchWatchpointPrice(normSym)
			if err != nil || fetched <= 0 {
				continue
			}
			price = fetched
			priceCache[normSym] = price
		}
		hitKind, hit := evaluateWatchpointTrigger(m, price)
		if !hit {
			continue
		}
		at.watchpointFiredMu.Lock()
		if at.watchpointLastFired == nil {
			at.watchpointLastFired = make(map[string]int64)
		}
		at.watchpointLastFired[normSym] = nowMs
		at.watchpointFiredMu.Unlock()
		if err := at.store.TraderMemory().MarkTriggered(at.id, m.ID, nowMs); err != nil {
			at.logWarnf("⚠️ Failed to mark watchpoint %d triggered: %v", m.ID, err)
		}
		meta := make([]string, 0, 2)
		if strings.TrimSpace(m.Bias) != "" {
			meta = append(meta, "bias="+strings.TrimSpace(m.Bias))
		}
		if strings.TrimSpace(m.SetupType) != "" {
			meta = append(meta, "setup="+strings.TrimSpace(m.SetupType))
		}
		reason := fmt.Sprintf("watchpoint_hit:%s:%s@%.6g", normSym, hitKind, price)
		if len(meta) > 0 {
			reason += "(" + strings.Join(meta, ",") + ")"
		}
		at.logInfof("🎯 Predictive watchpoint HIT: %s (thesis=%q)", reason, m.Thesis)
		at.notifyHighPriorityDecisionEvent(reason)
		return true
	}
	return false
}
