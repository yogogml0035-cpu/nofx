package manager

import "time"

const (
	KeeperStateActive      = "active"
	KeeperStateInterrupted = "interrupted"
	KeeperStateUnknown     = "unknown"
)

type keeperTelemetryRecord struct {
	instanceGeneration uint64
	state              string
	lastCheckedAtMs    int64
	checkIntervalMs    int64
	reason             string
}

type KeeperTelemetry struct {
	InstanceGeneration uint64 `json:"instance_generation"`
	KeeperState        string `json:"keeper_state,omitempty"`
	KeeperCheckedAtMs  int64  `json:"keeper_checked_at_ms,omitempty"`
	CheckInterval      int64  `json:"check_interval,omitempty"`
	KeeperReason       string `json:"keeper_reason,omitempty"`
}

func (tm *TraderManager) SetKeeperClock(now func() time.Time) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if now == nil {
		tm.keeperNowMs = func() int64 { return time.Now().UTC().UnixMilli() }
		return
	}
	tm.keeperNowMs = func() int64 { return now().UTC().UnixMilli() }
}

func (tm *TraderManager) nowMs() int64 {
	if tm == nil {
		return time.Now().UTC().UnixMilli()
	}
	tm.mu.RLock()
	fn := tm.keeperNowMs
	tm.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return time.Now().UTC().UnixMilli()
}

func (tm *TraderManager) KeeperTelemetry(traderID string) (KeeperTelemetry, bool) {
	if tm == nil {
		return KeeperTelemetry{}, false
	}
	return tm.keeperTelemetryAt(traderID, tm.nowMs())
}

func (tm *TraderManager) keeperTelemetryAt(traderID string, nowMs int64) (KeeperTelemetry, bool) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	rec, ok := tm.keeperTelemetry[traderID]
	if !ok {
		return KeeperTelemetry{}, false
	}
	state := rec.state
	reason := rec.reason
	if state == KeeperStateActive && rec.checkIntervalMs > 0 &&
		(rec.lastCheckedAtMs <= 0 || nowMs-rec.lastCheckedAtMs > 2*rec.checkIntervalMs) {
		state = KeeperStateUnknown
		reason = "check_stale"
	}
	return KeeperTelemetry{
		InstanceGeneration: rec.instanceGeneration,
		KeeperState:        state,
		KeeperCheckedAtMs:  rec.lastCheckedAtMs,
		CheckInterval:      rec.checkIntervalMs,
		KeeperReason:       reason,
	}, true
}

func (tm *TraderManager) nextKeeperGenerationLocked() uint64 {
	tm.keeperGenerationSeq++
	if tm.keeperTelemetry == nil {
		tm.keeperTelemetry = make(map[string]keeperTelemetryRecord)
	}
	return tm.keeperGenerationSeq
}

func (tm *TraderManager) setKeeperStateForGeneration(traderID string, gen uint64, state, reason string) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	rec, ok := tm.keeperTelemetry[traderID]
	if !ok || rec.instanceGeneration != gen {
		return
	}
	rec.state = state
	rec.reason = reason
	tm.keeperTelemetry[traderID] = rec
}

func (tm *TraderManager) recordKeeperCheck(traderID string, gen uint64, checkErr error) {
	nowMs := tm.nowMs()
	tm.mu.Lock()
	defer tm.mu.Unlock()
	rec, ok := tm.keeperTelemetry[traderID]
	if !ok || rec.instanceGeneration != gen {
		return
	}
	if checkErr != nil {
		rec.state = KeeperStateUnknown
		rec.reason = "check_failed"
	} else {
		rec.state = KeeperStateActive
		rec.reason = ""
		rec.lastCheckedAtMs = nowMs
	}
	tm.keeperTelemetry[traderID] = rec
}
