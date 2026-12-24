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
	defaultWatchpointPollInterval   = 5 * time.Second
	defaultWatchpointCooldownMs     = int64(3 * 60 * 1000)  // 3m base cooldown per symbol after a watchpoint wakeup
	defaultMilestoneCooldownMs      = int64(10 * 60 * 1000) // 10m per-position-per-stage cooldown for profit/risk milestone wakeups
	maxUnmodifiedWatchpointTriggers = 2                     // cap repeat wakeups on an unchanged watchpoint to prevent spam loops
)

// evaluateWatchpointInvalidation checks whether livePrice has breached an armed auto-invalidation bound.
func evaluateWatchpointInvalidation(m *store.TraderMemory, price float64) (string, bool) {
	if m == nil || !m.HasInvalidation() || price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return "", false
	}
	if m.InvalidateAbove > 0 && price >= m.InvalidateAbove {
		return "invalidate_above", true
	}
	if m.InvalidateBelow > 0 && price <= m.InvalidateBelow {
		return "invalidate_below", true
	}
	return "", false
}

// evaluateWatchpointTrigger checks whether a live price hits an armed predictive watchpoint.
// Returns (hitKind, true) when triggered, or ("", false) otherwise.
func evaluateWatchpointTrigger(m *store.TraderMemory, price float64) (string, bool) {
	return evaluateWatchpointTriggerWithClosed(m, price, 0)
}

// evaluateWatchpointTriggerWithClosed supports optional closed-bar breakout confirmation (`ConfirmTimeframe`):
//   - zone_hit evaluates immediately on livePrice (fast pullback fill reaction).
//   - break_above / break_below require closedPrice when m.ConfirmTimeframe != "" (eliminates fake intrabar wick wakeups).
func evaluateWatchpointTriggerWithClosed(m *store.TraderMemory, livePrice, closedPrice float64) (string, bool) {
	if m == nil || !m.HasWatchpoint() || livePrice <= 0 || math.IsNaN(livePrice) || math.IsInf(livePrice, 0) {
		return "", false
	}
	if m.WatchZoneLow > 0 && m.WatchZoneHigh > 0 && m.WatchZoneLow <= m.WatchZoneHigh {
		// Ignore a watch_zone that wraps the entire [watch_below, watch_above] breakout corridor,
		// which would otherwise fire false zone_hit wakeups while price chops inside the wait range.
		enclosesCorridor := m.WatchAbove > 0 && m.WatchBelow > 0 &&
			m.WatchZoneLow <= m.WatchBelow && m.WatchZoneHigh >= m.WatchAbove
		if !enclosesCorridor && livePrice >= m.WatchZoneLow && livePrice <= m.WatchZoneHigh {
			return "zone_hit", true
		}
	}
	confirmTF := strings.ToLower(strings.TrimSpace(m.ConfirmTimeframe))
	breakoutPrice := livePrice
	if confirmTF != "" {
		if closedPrice <= 0 || math.IsNaN(closedPrice) || math.IsInf(closedPrice, 0) {
			return "", false
		}
		breakoutPrice = closedPrice
	}
	if m.WatchAbove > 0 && breakoutPrice >= m.WatchAbove {
		if confirmTF != "" {
			return "close_above_" + confirmTF, true
		}
		return "break_above", true
	}
	if m.WatchBelow > 0 && breakoutPrice <= m.WatchBelow {
		if confirmTF != "" {
			return "close_below_" + confirmTF, true
		}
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

func (at *AutoTrader) milestoneCooldownDurationMs() int64 {
	if at.milestoneCooldownMs > 0 {
		return at.milestoneCooldownMs
	}
	return defaultMilestoneCooldownMs
}

// evaluatePositionMilestone checks whether an open position hit a high-value profit/risk milestone
// (zero LLM cost):
//  1. profit_1.2r_move_sl_be: position reached >= +1.2R (or >= +2.5% favorable move) while SL is still worse than breakeven.
//  2. near_tp: position reached >= 85% of the entry->TP distance (consider partial close / trailing stop / SL lock).
func evaluatePositionMilestone(side string, entry, live, stopLoss, takeProfit float64) (stage string, detail string, hit bool) {
	if entry <= 0 || live <= 0 || math.IsNaN(live) || math.IsInf(live, 0) {
		return "", "", false
	}
	isShort := strings.EqualFold(strings.TrimSpace(side), "short")
	favMove := live - entry
	if isShort {
		favMove = entry - live
	}
	if favMove <= 0 {
		return "", "", false
	}

	// Milestone 1: >= 85% of entry -> TP distance (still before TP trigger).
	if takeProfit > 0 {
		tpDist := takeProfit - entry
		if isShort {
			tpDist = entry - takeProfit
		}
		if tpDist > 0 && favMove/tpDist >= 0.85 && favMove < tpDist {
			pct := favMove / tpDist * 100
			return "near_tp", fmt.Sprintf("pct=%.0f%%,tp=%.6g", pct, takeProfit), true
		}
	}

	// Milestone 2: >= +1.2R (or >= +2.5% move) while SL is still worse than fee-adjusted breakeven.
	if stopLoss > 0 {
		be := entry * 1.001
		slWorseThanBE := stopLoss < be
		if isShort {
			be = entry * 0.999
			slWorseThanBE = stopLoss > be
		}
		if slWorseThanBE {
			riskDist := math.Abs(entry - stopLoss)
			rMult := 0.0
			if riskDist > 0 {
				rMult = favMove / riskDist
			}
			movePct := favMove / entry * 100
			if rMult >= 1.2 || movePct >= 2.5 {
				return "profit_1.2r_move_sl_be", fmt.Sprintf("R=+%.2f,sl=%.6g,be=%.6g", rMult, stopLoss, be), true
			}
		}
	}
	return "", "", false
}

func (at *AutoTrader) fetchWatchpointPrice(symbol string) (float64, error) {
	if at.watchpointPriceFn != nil {
		return at.watchpointPriceFn(symbol)
	}
	if at.exchange == "gate" {
		// Prefer sub-second zero-REST live WS tick when fresh, fallback seamlessly to cached REST ticker.
		if tick, ok := market.LatestGateWSTicker(symbol, 15*time.Second); ok && tick.Last > 0 {
			return tick.Last, nil
		}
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

func (at *AutoTrader) fetchWatchpointClosedPrice(symbol, timeframe string) (float64, int64, error) {
	tf := strings.ToLower(strings.TrimSpace(timeframe))
	if tf == "" {
		return 0, 0, nil
	}
	if at.watchpointClosedPriceFn != nil {
		return at.watchpointClosedPriceFn(symbol, tf)
	}
	if at.exchange == "gate" {
		dur, err := market.GateIntervalDuration(tf)
		if err != nil {
			return 0, 0, err
		}
		if bar, ok := market.LatestGateWSClosedCandle(symbol, tf, 2*dur); ok && bar.Close > 0 {
			return bar.Close, bar.OpenTimeMs + dur.Milliseconds(), nil
		}
		klines, err := market.GetGateKlines(symbol, tf, 3)
		if err != nil || len(klines) == 0 {
			return 0, 0, err
		}
		nowMs := time.Now().UTC().UnixMilli()
		for i := len(klines) - 1; i >= 0; i-- {
			if klines[i].CloseTime <= nowMs && klines[i].Close > 0 {
				return klines[i].Close, klines[i].CloseTime, nil
			}
		}
	}
	return 0, 0, nil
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

type watchpointWSTracker struct {
	tickers map[string]func()
	candles map[string]func()
}

func newWatchpointWSTracker() *watchpointWSTracker {
	return &watchpointWSTracker{
		tickers: make(map[string]func()),
		candles: make(map[string]func()),
	}
}

func (w *watchpointWSTracker) sync(wantTickers map[string]bool, wantCandles map[string]bool) {
	for sym, unsub := range w.tickers {
		if !wantTickers[sym] {
			unsub()
			delete(w.tickers, sym)
		}
	}
	for sym := range wantTickers {
		if _, ok := w.tickers[sym]; !ok {
			w.tickers[sym] = market.SubscribeGatePublicTicker(sym)
		}
	}
	for key, unsub := range w.candles {
		if !wantCandles[key] {
			unsub()
			delete(w.candles, key)
		}
	}
	for key := range wantCandles {
		if _, ok := w.candles[key]; !ok {
			parts := strings.SplitN(key, "|", 2)
			if len(parts) == 2 {
				w.candles[key] = market.SubscribeGatePublicCandle(parts[1], parts[0])
			}
		}
	}
}

func (w *watchpointWSTracker) closeAll() {
	for sym, unsub := range w.tickers {
		unsub()
		delete(w.tickers, sym)
	}
	for key, unsub := range w.candles {
		unsub()
		delete(w.candles, key)
	}
}

func (at *AutoTrader) startWatchpointMonitor(stop <-chan struct{}) {
	if at.IsGridStrategy() || at.store == nil {
		return
	}
	interval := at.watchpointPollIntervalDuration()
	at.monitorWg.Add(1)
	go func() {
		defer at.monitorWg.Done()
		var wsTracker *watchpointWSTracker
		if at.exchange == "gate" && at.watchpointPriceFn == nil {
			wsTracker = newWatchpointWSTracker()
			defer wsTracker.closeAll()
		}
		logger.Infof("🎯 [%s] Started predictive watchpoint monitor (poll=%v, gate_ws=%v, zero-LLM-cost)",
			at.name, interval, wsTracker != nil)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				logger.Infof("⏹ [%s] Stopped predictive watchpoint monitor", at.name)
				return
			case <-ticker.C:
				at.evaluateWatchpointsWithTracker(stop, wsTracker)
			}
		}
	}()
}

// evaluateWatchpointsOnce inspects active armed trader memories against live prices.
// Performs zero network requests whenever no active watchpoints are armed or opening is blocked.
func (at *AutoTrader) evaluateWatchpointsOnce(stop <-chan struct{}) bool {
	return at.evaluateWatchpointsWithTracker(stop, nil)
}

func (at *AutoTrader) evaluateWatchpointsWithTracker(stop <-chan struct{}, wsTracker *watchpointWSTracker) bool {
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
	if safe, _ := at.IsSafeMode(); safe {
		return false
	}
	if !at.stopUntil.IsZero() && time.Now().Before(at.stopUntil) {
		return false
	}

	nowMs := time.Now().UTC().UnixMilli()
	wantTickers := make(map[string]bool)
	wantCandles := make(map[string]bool)
	priceCache := make(map[string]float64)
	getPrice := func(normSym string) (float64, bool) {
		if p, ok := priceCache[normSym]; ok {
			return p, true
		}
		fetched, err := at.fetchWatchpointPrice(normSym)
		if err != nil || fetched <= 0 {
			return 0, false
		}
		priceCache[normSym] = fetched
		return fetched, true
	}

	// Pass 0: Zero-LLM-cost open-position profit/risk milestone wakeups (runs even when at MaxPositions
	// or open-blocked, reusing the same shared Gate public WS connection — zero extra sockets).
	if openRows, err := at.store.Position().GetOpenPositions(at.id); err == nil && len(openRows) > 0 {
		milestoneCD := at.milestoneCooldownDurationMs()
		for _, row := range openRows {
			if row == nil || row.Quantity == 0 || row.EntryPrice <= 0 {
				continue
			}
			normSym := normalizeUniverseSymbol(row.Symbol)
			if normSym == "" {
				continue
			}
			wantTickers[normSym] = true
			posKey := positionCacheKey(row.Symbol, row.Side)
			snap, okSnap := at.positionProtectionSnapshot(posKey)
			if !okSnap {
				snap, okSnap = at.positionProtectionSnapshot(positionCacheKey(normSym, row.Side))
			}
			if !okSnap || (snap.StopLoss <= 0 && snap.TakeProfit <= 0) {
				continue
			}
			live, okPx := getPrice(normSym)
			if !okPx {
				continue
			}
			stage, detail, hit := evaluatePositionMilestone(row.Side, row.EntryPrice, live, snap.StopLoss, snap.TakeProfit)
			if !hit {
				continue
			}
			mKey := normSym + "|" + strings.ToLower(strings.TrimSpace(row.Side)) + "|" + stage
			at.watchpointFiredMu.Lock()
			lastFired := at.milestoneLastFired[mKey]
			if lastFired > 0 && nowMs-lastFired < milestoneCD {
				at.watchpointFiredMu.Unlock()
				continue
			}
			if at.milestoneLastFired == nil {
				at.milestoneLastFired = make(map[string]int64)
			}
			if len(at.milestoneLastFired) > 64 {
				for k, ts := range at.milestoneLastFired {
					if nowMs-ts >= milestoneCD {
						delete(at.milestoneLastFired, k)
					}
				}
			}
			at.milestoneLastFired[mKey] = nowMs
			at.watchpointFiredMu.Unlock()

			if wsTracker != nil {
				wsTracker.sync(wantTickers, wantCandles)
			}
			reason := fmt.Sprintf("position_milestone:%s:%s@%.6g(%s)", normSym, stage, live, detail)
			at.logInfof("🏆 Open-position milestone HIT: %s", reason)
			at.notifyHighPriorityDecisionEvent(reason)
			return true
		}
	}

	// Do not wake for new entries while opening is blocked or at MaxPositions.
	if at.effectiveOpenBlockReason() != "" {
		if wsTracker != nil {
			wsTracker.sync(wantTickers, wantCandles)
		}
		return false
	}
	if at.strategyEngine != nil {
		maxPos := at.strategyEngine.GetRiskControlConfig().MaxPositions
		if maxPos > 0 && at.ownOpenPositionCount() >= maxPos {
			if wsTracker != nil {
				wsTracker.sync(wantTickers, wantCandles)
			}
			return false
		}
	}

	memories, err := at.store.TraderMemory().ListActive(at.id, nowMs, 20)
	if err != nil || len(memories) == 0 {
		if wsTracker != nil {
			wsTracker.sync(wantTickers, wantCandles)
		}
		return false
	}

	// Restrict wakeups to configured candidate symbols (fail closed if universe lookup fails or is empty).
	var allowed map[string]bool
	if at.strategyEngine != nil {
		candidates, err := at.strategyEngine.GetCandidateCoins()
		if err != nil || len(candidates) == 0 {
			if wsTracker != nil {
				wsTracker.sync(wantTickers, wantCandles)
			}
			return false
		}
		allowed = make(map[string]bool, len(candidates))
		for _, c := range candidates {
			allowed[normalizeUniverseSymbol(c.Symbol)] = true
		}
	}

	cooldownMs := at.watchpointCooldownDurationMs()
	var watchable []*store.TraderMemory
	for _, m := range memories {
		if m == nil || m.Symbol == "" || (!m.HasWatchpoint() && !m.HasInvalidation()) {
			continue
		}
		normSym := normalizeUniverseSymbol(m.Symbol)
		if allowed != nil && !allowed[normSym] {
			continue
		}
		// Skip symbols that already have an open position managed by this trader.
		if at.isOwnPosition(m.Symbol, "long") || at.isOwnPosition(m.Symbol, "short") {
			continue
		}
		// Track WS subscriptions for active watchable memories even during cooldown so
		// live prices stay warm when cooldown finishes.
		wantTickers[normSym] = true
		if tf := strings.ToLower(strings.TrimSpace(m.ConfirmTimeframe)); tf != "" && (m.WatchAbove > 0 || m.WatchBelow > 0) {
			wantCandles[tf+"|"+normSym] = true
		}
		watchable = append(watchable, m)
	}
	if wsTracker != nil {
		wsTracker.sync(wantTickers, wantCandles)
	}
	if len(watchable) == 0 {
		return false
	}

	// Pass 1: Auto-invalidate any thesis whose invalidation price was breached (zero LLM cost).
	var armed []*store.TraderMemory
	for _, m := range watchable {
		if stop != nil {
			select {
			case <-stop:
				return false
			default:
			}
		}
		normSym := normalizeUniverseSymbol(m.Symbol)
		if m.HasInvalidation() {
			if price, ok := getPrice(normSym); ok {
				if invKind, breached := evaluateWatchpointInvalidation(m, price); breached {
					if _, err := at.store.TraderMemory().InvalidateSymbol(at.id, m.Symbol, store.MemoryStatusInvalidated, nowMs); err != nil {
						at.logWarnf("⚠️ Failed to auto-invalidate memory %d (%s): %v", m.ID, normSym, err)
					} else {
						at.logInfof("🧹 Predictive thesis auto-invalidated (%s@%.6g): %s (thesis=%q)", invKind, price, normSym, m.Thesis)
					}
					continue
				}
			}
		}
		if !m.HasWatchpoint() {
			continue
		}
		// Prevent infinite level-triggered spam loops when price camps beyond a bound and AI keeps waiting.
		if m.TriggerCount >= maxUnmodifiedWatchpointTriggers {
			continue
		}
		// Escalate cooldown on repeat fire (1x -> 2x -> 4x).
		effCooldown := cooldownMs
		if m.TriggerCount > 0 {
			shift := m.TriggerCount
			if shift > 3 {
				shift = 3
			}
			effCooldown = cooldownMs << shift
		}
		if m.LastTriggeredAtMs > 0 && nowMs-m.LastTriggeredAtMs < effCooldown {
			continue
		}
		at.watchpointFiredMu.Lock()
		inMemFired := at.watchpointLastFired[normSym]
		at.watchpointFiredMu.Unlock()
		if inMemFired > 0 && nowMs-inMemFired < effCooldown {
			continue
		}
		armed = append(armed, m)
	}
	if len(armed) == 0 {
		return false
	}

	// Pass 2: Evaluate armed watchpoints (with optional closed-bar breakout confirmation).
	for _, m := range armed {
		if stop != nil {
			select {
			case <-stop:
				return false
			default:
			}
		}
		normSym := normalizeUniverseSymbol(m.Symbol)
		price, ok := getPrice(normSym)
		if !ok {
			continue
		}
		closedPrice := 0.0
		if tf := strings.ToLower(strings.TrimSpace(m.ConfirmTimeframe)); tf != "" && (m.WatchAbove > 0 || m.WatchBelow > 0) {
			if cp, _, err := at.fetchWatchpointClosedPrice(normSym, tf); err == nil && cp > 0 {
				closedPrice = cp
			}
		}
		hitKind, hit := evaluateWatchpointTriggerWithClosed(m, price, closedPrice)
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
		meta := make([]string, 0, 3)
		if strings.TrimSpace(m.Bias) != "" {
			meta = append(meta, "bias="+strings.TrimSpace(m.Bias))
		}
		if strings.TrimSpace(m.SetupType) != "" {
			meta = append(meta, "setup="+strings.TrimSpace(m.SetupType))
		}
		if m.PlannedSL > 0 && m.PlannedTP > 0 {
			meta = append(meta, fmt.Sprintf("plan=%.6g/%.6g", m.PlannedSL, m.PlannedTP))
		}
		hitPx := price
		if strings.HasPrefix(hitKind, "close_") && closedPrice > 0 {
			hitPx = closedPrice
		}
		reason := fmt.Sprintf("watchpoint_hit:%s:%s@%.6g", normSym, hitKind, hitPx)
		if len(meta) > 0 {
			reason += "(" + strings.Join(meta, ",") + ")"
		}
		at.logInfof("🎯 Predictive watchpoint HIT: %s (thesis=%q)", reason, m.Thesis)
		at.notifyHighPriorityDecisionEvent(reason)
		return true
	}
	return false
}
