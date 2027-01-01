package manager

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

type TraderProtectionRuntimeStatus struct {
	InstanceGeneration           uint64
	KeeperState                  string
	KeeperCheckedAtMs            int64
	CheckInterval                int64
	KeeperReason                 string
	PositionSnapshotKnown        bool
	PositionCount                int
	PendingIntents               int64
	PendingStopOps               int64
	ActiveProtectionReplacements int64
	QuietStopped                 bool
	ProtectionMonitorState       string
	ProtectionAlertLevel         string
	ProtectionAlertMessage       string
	OpenBlocked                  bool
	OpenBlockReason              string
	SafeMode                     bool
	SafeModeReason               string
	AlertReasons                 []types.ProtectionIssue
}

func BuildTraderProtectionRuntime(st *store.Store, tm *TraderManager, row *store.Trader, accountKey string, positionCount int, isRunning bool, nowMs int64, positionCountKnownOpt ...bool) TraderProtectionRuntimeStatus {
	positionCountKnown := true
	if len(positionCountKnownOpt) > 0 {
		positionCountKnown = positionCountKnownOpt[0]
	}
	ps := TraderProtectionRuntimeStatus{
		PositionCount: positionCount,
		AlertReasons:  []types.ProtectionIssue{},
	}
	if row == nil {
		return ps
	}
	seen := map[string]bool{}
	addReason := func(code string, params map[string]string) {
		if params == nil {
			params = map[string]string{}
		}
		issue := types.ProtectionIssue{Code: code, Params: params}
		key := issueDedupKey(issue)
		if seen[key] {
			return
		}
		seen[key] = true
		ps.AlertReasons = append(ps.AlertReasons, issue)
	}

	if tm != nil {
		if kt, ok := tm.keeperTelemetryAt(row.ID, nowMs); ok {
			ps.InstanceGeneration = kt.InstanceGeneration
			ps.KeeperState = kt.KeeperState
			ps.KeeperCheckedAtMs = kt.KeeperCheckedAtMs
			ps.CheckInterval = kt.CheckInterval
			ps.KeeperReason = kt.KeeperReason
		}
	}

	var health types.ProtectionMonitorHealth
	runtimeOK := false
	if tm != nil {
		if rt, ok := tm.LookupWorkspaceRuntime(row.ID); ok && rt != nil {
			runtimeOK = true
			ps.SafeMode, ps.SafeModeReason = rt.IsSafeMode()
			health = rt.ProtectionMonitorHealth()
		}
	}
	ps.OpenBlocked = health.OpenBlocked
	ps.OpenBlockReason = health.OpenBlockReason
	ps.ProtectionAlertLevel = health.AlertLevel
	ps.ProtectionAlertMessage = health.AlertMessage
	for _, r := range health.AlertReasons {
		addReason(r.Code, r.Params)
	}
	if health.WSState == "disconnected" || health.WSState == "reconnecting" {
		addReason("push_disconnected", nil)
	}

	intervalMs := health.ReconcileIntervalMs
	if row.DesiredState == store.TraderDesiredStopped && ps.CheckInterval > intervalMs {
		intervalMs = ps.CheckInterval
	}
	if intervalMs <= 0 {
		intervalMs = int64(trader.DefaultProtectionReconcileInterval / time.Millisecond)
	}

	exposureKnown := true
	if st != nil && accountKey != "" {
		unknown, err := st.PositionManagement().AccountExposureUnknown(accountKey)
		if err != nil || unknown {
			exposureKnown = false
		}
	}
	ps.PositionSnapshotKnown = positionCountKnown && exposureKnown && runtimeOK && health.PositionSnapshotAtMs > 0 &&
		nowMs >= health.PositionSnapshotAtMs && nowMs-health.PositionSnapshotAtMs <= 2*intervalMs

	riskReadFailed := false
	if st != nil {
		if err := st.GormDB().Model(&store.ExecutionIntent{}).
			Where("trader_id = ? AND stage IN ?", row.ID, []string{
				store.IntentStagePrepared, store.IntentStageDispatching, store.IntentStageSent, store.IntentStageUnknown,
			}).Count(&ps.PendingIntents).Error; err != nil {
			riskReadFailed = true
		}

		var stopOpIDs []string
		if err := st.GormDB().Model(&store.StopOperation{}).
			Where("trader_id = ? AND status IN ?", row.ID, []string{store.StopOperationPending, store.StopOperationSevere}).
			Pluck("id", &stopOpIDs).Error; err != nil {
			riskReadFailed = true
		}
		opSet := map[string]bool{}
		for _, id := range stopOpIDs {
			opSet[id] = true
		}
		if accountKey != "" {
			if marks, err := store.ListStopPending(accountKey); err == nil {
				for _, mark := range marks {
					if mark.TraderID == row.ID && mark.OperationID != "" {
						opSet[mark.OperationID] = true
					}
				}
			} else {
				riskReadFailed = true
			}
			if repls, err := st.ProtectionReplacement().ListUnfinishedProtectionReplacements(accountKey); err == nil {
				for _, repl := range repls {
					if repl.TraderID == row.ID || repl.TraderID == "" {
						ps.ActiveProtectionReplacements++
					}
				}
			} else {
				riskReadFailed = true
			}
		}
		ps.PendingStopOps = int64(len(opSet))
	}

	desired := row.DesiredState
	if desired == "" {
		if isRunning {
			desired = store.TraderDesiredRunning
		} else {
			desired = store.TraderDesiredStopped
		}
	}
	isStopped := desired == store.TraderDesiredStopped && !isRunning
	ps.QuietStopped = isStopped && !riskReadFailed && positionCountKnown && ps.PositionSnapshotKnown && positionCount == 0 &&
		ps.PendingIntents == 0 && ps.PendingStopOps == 0 && ps.ActiveProtectionReplacements == 0

	ps.ProtectionMonitorState = health.State
	if ps.ProtectionMonitorState == "" || !runtimeOK {
		ps.ProtectionMonitorState = "unknown"
	}

	if isStopped {
		if ps.QuietStopped {
			ps.ProtectionMonitorState = "stopped"
			ps.ProtectionAlertLevel = ""
			ps.ProtectionAlertMessage = ""
			ps.AlertReasons = []types.ProtectionIssue{}
			return ps
		}
		if riskReadFailed || !positionCountKnown {
			addReason("protection_read_failed", nil)
		}
		if !ps.PositionSnapshotKnown {
			addReason("position_snapshot_unknown", nil)
		}
		if positionCount > 0 {
			addReason("position_count_nonzero", map[string]string{"count": strconv.Itoa(positionCount)})
		}
		if ps.PendingIntents > 0 {
			addReason("pending_intents", map[string]string{"count": strconv.FormatInt(ps.PendingIntents, 10)})
		}
		if ps.PendingStopOps > 0 {
			addReason("pending_stop_ops", map[string]string{"count": strconv.FormatInt(ps.PendingStopOps, 10)})
		}
		if ps.ActiveProtectionReplacements > 0 {
			addReason("active_protection_replacements", map[string]string{"count": strconv.FormatInt(ps.ActiveProtectionReplacements, 10)})
		}
		switch ps.KeeperState {
		case KeeperStateInterrupted:
			addReason("keeper_interrupted", reasonParam(ps.KeeperReason))
		case KeeperStateUnknown:
			addReason("keeper_unknown", reasonParam(ps.KeeperReason))
		case "":
			if positionCount > 0 {
				addReason("keeper_unknown", map[string]string{"reason": "no_keeper_telemetry"})
			}
		}
		if !ps.PositionSnapshotKnown || riskReadFailed || !positionCountKnown || ps.KeeperState == KeeperStateUnknown {
			ps.ProtectionMonitorState = "unknown"
		} else {
			ps.ProtectionMonitorState = "degraded"
		}
		if ps.ProtectionAlertLevel != "critical" {
			ps.ProtectionAlertLevel = "warning"
		}
		if ps.ProtectionAlertMessage == "" && len(ps.AlertReasons) > 0 {
			codes := make([]string, 0, len(ps.AlertReasons))
			for _, r := range ps.AlertReasons {
				codes = append(codes, r.Code)
			}
			ps.ProtectionAlertMessage = strings.Join(codes, "; ")
		}
		return ps
	}

	if riskReadFailed {
		addReason("protection_read_failed", nil)
		if ps.ProtectionAlertLevel != "critical" {
			ps.ProtectionAlertLevel = "warning"
		}
	}
	switch {
	case riskReadFailed || !positionCountKnown:
		ps.ProtectionMonitorState = "unknown"
	case health.ConsecutiveReadErrors > 0 && health.LastReconcileError != "":
		ps.ProtectionMonitorState = "unknown"
	case health.LastReconcileAtMs > 0 && nowMs > health.LastReconcileAtMs &&
		nowMs-health.LastReconcileAtMs > 2*intervalMs:
		ps.ProtectionMonitorState = "unknown"
	case (health.WSState == "disconnected" || health.WSState == "reconnecting") &&
		ps.ProtectionMonitorState != "unsupported" && ps.ProtectionMonitorState != "stopped":
		ps.ProtectionMonitorState = "degraded"
	}
	return ps
}

func reasonParam(reason string) map[string]string {
	if reason == "" {
		return map[string]string{}
	}
	return map[string]string{"reason": reason}
}

func issueDedupKey(issue types.ProtectionIssue) string {
	keys := make([]string, 0, len(issue.Params))
	for k := range issue.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(issue.Code)
	for _, k := range keys {
		b.WriteByte('\x1f')
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(issue.Params[k])
	}
	return b.String()
}

func (ps TraderProtectionRuntimeStatus) applyToSummary(item *WorkspaceTraderSummary) {
	item.InstanceGeneration = ps.InstanceGeneration
	item.KeeperState = ps.KeeperState
	item.KeeperCheckedAtMs = ps.KeeperCheckedAtMs
	item.CheckInterval = ps.CheckInterval
	item.KeeperReason = ps.KeeperReason
	item.PositionSnapshotKnown = ps.PositionSnapshotKnown
	item.PendingIntents = ps.PendingIntents
	item.PendingStopOps = ps.PendingStopOps
	item.ActiveProtectionReplacements = ps.ActiveProtectionReplacements
	item.QuietStopped = ps.QuietStopped
	item.ProtectionMonitorState = ps.ProtectionMonitorState
	item.ProtectionAlertLevel = ps.ProtectionAlertLevel
	item.ProtectionAlertMessage = ps.ProtectionAlertMessage
	item.OpenBlocked = ps.OpenBlocked
	item.OpenBlockReason = ps.OpenBlockReason
	item.SafeMode = ps.SafeMode
	item.SafeModeReason = ps.SafeModeReason
	item.AlertReasons = ps.AlertReasons
}

func (ps TraderProtectionRuntimeStatus) Fields() map[string]interface{} {
	out := map[string]interface{}{
		"position_snapshot_known":        ps.PositionSnapshotKnown,
		"position_count":                 ps.PositionCount,
		"pending_intents":                ps.PendingIntents,
		"pending_stop_ops":               ps.PendingStopOps,
		"active_protection_replacements": ps.ActiveProtectionReplacements,
		"quiet_stopped":                  ps.QuietStopped,
		"protection_monitor_state":       ps.ProtectionMonitorState,
		"protection_alert_level":         ps.ProtectionAlertLevel,
		"protection_alert_message":       ps.ProtectionAlertMessage,
		"open_blocked":                   ps.OpenBlocked,
		"open_block_reason":              ps.OpenBlockReason,
		"safe_mode":                      ps.SafeMode,
		"safe_mode_reason":               ps.SafeModeReason,
		"alert_reasons":                  ps.AlertReasons,
	}
	if ps.InstanceGeneration > 0 {
		out["instance_generation"] = ps.InstanceGeneration
	}
	if ps.KeeperState != "" {
		out["keeper_state"] = ps.KeeperState
	}
	if ps.KeeperCheckedAtMs > 0 {
		out["keeper_checked_at_ms"] = ps.KeeperCheckedAtMs
	}
	if ps.CheckInterval > 0 {
		out["check_interval"] = ps.CheckInterval
	}
	if ps.KeeperReason != "" {
		out["keeper_reason"] = ps.KeeperReason
	}
	return out
}
