package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"nofx/canonical"
	"nofx/manager"
	"nofx/store"
	"nofx/trader/types"
)

func marshalToolError(msg string) string {
	b, _ := json.Marshal(map[string]string{"error": msg})
	return string(b)
}

func (a *Agent) lookupTraderRuntime(traderID string) (manager.WorkspaceTraderRuntime, bool) {
	if a != nil && a.traderRuntimeLookup != nil {
		if rt, ok := a.traderRuntimeLookup(traderID); ok && rt != nil {
			return rt, true
		}
	}
	if a != nil && a.traderManager != nil {
		if at, err := a.traderManager.GetTrader(traderID); err == nil && at != nil {
			return at, true
		}
	}
	return nil, false
}

// resolveDiagnosticTrader resolves a single user-owned trader for read-only
// diagnostic tools: explicit args win, then verified workspace focus TraderID,
// then single-trader auto-fallback, otherwise a clear validation error.
func (a *Agent) resolveDiagnosticTrader(ctx context.Context, storeUserID, traderID, traderName string) (*store.Trader, error) {
	if a.store == nil {
		return nil, fmt.Errorf("store unavailable")
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	if strings.TrimSpace(traderID) != "" || strings.TrimSpace(traderName) != "" {
		return a.resolveTraderForTool(uid, traderID, traderName)
	}
	if wc := WorkspaceContextFromContext(ctx); wc != nil && strings.TrimSpace(wc.TraderID) != "" {
		return a.resolveTraderForTool(uid, wc.TraderID, "")
	}
	traders, err := a.store.Trader().List(uid)
	if err != nil {
		return nil, fmt.Errorf("failed to list traders: %w", err)
	}
	if len(traders) == 0 {
		return nil, fmt.Errorf("no traders configured for this user")
	}
	if len(traders) == 1 {
		return traders[0], nil
	}
	names := make([]string, 0, len(traders))
	for _, tc := range traders {
		names = append(names, fmt.Sprintf("%s (%s)", tc.Name, tc.ID))
	}
	return nil, fmt.Errorf("multiple traders exist (%s); specify trader_id or trader_name", strings.Join(names, ", "))
}

func (a *Agent) toolGetWorkspaceSummary(ctx context.Context, storeUserID, argsJSON string) string {
	if err := ctx.Err(); err != nil {
		return marshalToolError("tool cancelled: " + err.Error())
	}
	if strings.TrimSpace(argsJSON) != "" {
		var unused map[string]any
		if err := json.Unmarshal([]byte(argsJSON), &unused); err != nil {
			return marshalToolError(fmt.Sprintf("invalid arguments: %s", err))
		}
	}
	if a.store == nil {
		return marshalToolError("store unavailable")
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	summary, err := manager.BuildWorkspaceSummary(a.store, a.traderManager, uid)
	if err != nil {
		return marshalToolError(fmt.Sprintf("failed to build workspace summary: %s", err))
	}
	out, err := json.Marshal(summary)
	if err != nil {
		return marshalToolError(fmt.Sprintf("failed to encode workspace summary: %s", err))
	}
	return string(out)
}

type traderProtectionPositionView struct {
	Symbol            string  `json:"symbol"`
	Side              string  `json:"side"`
	Quantity          float64 `json:"quantity,omitempty"`
	EntryPrice        float64 `json:"entry_price,omitempty"`
	Leverage          int     `json:"leverage,omitempty"`
	EntryTime         int64   `json:"entry_time,omitempty"`
	ProtectionStatus  string  `json:"protection_status"`
	StopLoss          float64 `json:"stop_loss"`
	TakeProfit        float64 `json:"take_profit"`
	StopLossOrderID   string  `json:"stop_loss_order_id,omitempty"`
	TakeProfitOrderID string  `json:"take_profit_order_id,omitempty"`
	StopLossStatus    string  `json:"stop_loss_status,omitempty"`
	TakeProfitStatus  string  `json:"take_profit_status,omitempty"`
	CoverageValid     bool    `json:"coverage_valid"`
	Reason            string  `json:"reason,omitempty"`
	CapturedAtMs      int64   `json:"captured_at_ms,omitempty"`
	StaleAfterMs      int64   `json:"stale_after_ms,omitempty"`
	IsStale           bool    `json:"is_stale,omitempty"`
}

func (a *Agent) toolGetTraderProtectionStatus(ctx context.Context, storeUserID, argsJSON string) string {
	if err := ctx.Err(); err != nil {
		return marshalToolError("tool cancelled: " + err.Error())
	}
	var args struct {
		TraderID   string `json:"trader_id"`
		TraderName string `json:"trader_name"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return marshalToolError(fmt.Sprintf("invalid arguments: %s", err))
		}
	}
	traderCfg, err := a.resolveDiagnosticTrader(ctx, storeUserID, args.TraderID, args.TraderName)
	if err != nil {
		return marshalToolError(err.Error())
	}

	isRunning := traderCfg.IsRunning
	safeMode := false
	safeModeReason := ""
	monitorHealth := types.ProtectionMonitorHealth{
		State:   "stopped",
		WSState: "disabled",
	}
	var snapshots map[string]types.EffectiveProtectionSnapshot

	rt, runtimeLoaded := a.lookupTraderRuntime(traderCfg.ID)
	if runtimeLoaded {
		if status := rt.GetStatus(); status != nil {
			if running, ok := status["is_running"].(bool); ok {
				isRunning = running
			}
		}
		safeMode, safeModeReason = rt.IsSafeMode()
		monitorHealth = rt.ProtectionMonitorHealth()
		snapshots = rt.EffectiveProtectionSnapshots()
	}

	openPositions, err := a.store.Position().GetOpenPositions(traderCfg.ID)
	if err != nil {
		return marshalToolError(fmt.Sprintf("failed to load open positions: %s", err))
	}

	nowMs := time.Now().UTC().UnixMilli()
	seenKeys := make(map[string]bool, len(openPositions))
	positions := make([]traderProtectionPositionView, 0, len(openPositions))

	applySnapshot := func(view *traderProtectionPositionView, snap types.EffectiveProtectionSnapshot) {
		if snap.Status != "" {
			view.ProtectionStatus = string(snap.Status)
		}
		view.StopLoss = snap.StopLoss
		view.TakeProfit = snap.TakeProfit
		view.StopLossOrderID = snap.StopLossOrderID
		view.TakeProfitOrderID = snap.TakeProfitOrderID
		view.StopLossStatus = snap.StopLossStatus
		view.TakeProfitStatus = snap.TakeProfitStatus
		view.CoverageValid = snap.CoverageValid
		view.Reason = snap.Reason
		view.CapturedAtMs = snap.CapturedAtMs
		view.StaleAfterMs = snap.StaleAfterMs
		if snap.CapturedAtMs > 0 && snap.StaleAfterMs > 0 && nowMs-snap.CapturedAtMs > snap.StaleAfterMs {
			view.IsStale = true
		}
	}

	for _, pos := range openPositions {
		if pos == nil {
			continue
		}
		sym := canonical.Symbol(pos.Symbol)
		side := strings.ToLower(strings.TrimSpace(pos.Side))
		key := sym + "_" + side
		seenKeys[key] = true

		view := traderProtectionPositionView{
			Symbol:           sym,
			Side:             side,
			Quantity:         pos.Quantity,
			EntryPrice:       pos.EntryPrice,
			Leverage:         pos.Leverage,
			EntryTime:        pos.EntryTime,
			ProtectionStatus: string(types.ProtectionStatusNotCaptured),
		}
		if snap, ok := snapshots[key]; ok {
			applySnapshot(&view, snap)
		}
		positions = append(positions, view)
	}

	for key, snap := range snapshots {
		sym := canonical.Symbol(snap.Symbol)
		side := strings.ToLower(strings.TrimSpace(snap.Side))
		normKey := sym + "_" + side
		if seenKeys[key] || seenKeys[normKey] {
			continue
		}
		seenKeys[normKey] = true
		view := traderProtectionPositionView{
			Symbol:           sym,
			Side:             side,
			ProtectionStatus: string(types.ProtectionStatusNotCaptured),
		}
		applySnapshot(&view, snap)
		positions = append(positions, view)
	}

	sort.Slice(positions, func(i, j int) bool {
		if positions[i].Symbol != positions[j].Symbol {
			return positions[i].Symbol < positions[j].Symbol
		}
		return positions[i].Side < positions[j].Side
	})

	payload := map[string]any{
		"trader_id":           traderCfg.ID,
		"trader_name":         traderCfg.Name,
		"is_running":          isRunning,
		"runtime_loaded":      runtimeLoaded,
		"safe_mode":           safeMode,
		"safe_mode_reason":    safeModeReason,
		"open_blocked":        monitorHealth.OpenBlocked,
		"open_block_reason":   monitorHealth.OpenBlockReason,
		"protection_monitor":  monitorHealth,
		"open_position_count": len(positions),
		"positions":           positions,
	}
	if traderCfg.LastStopReason != "" {
		payload["last_stop_reason"] = traderCfg.LastStopReason
	}
	if traderCfg.LastStoppedAt != nil {
		payload["last_stopped_at"] = traderCfg.LastStoppedAt.UTC()
	}

	out, err := json.Marshal(payload)
	if err != nil {
		return marshalToolError(fmt.Sprintf("failed to encode protection status: %s", err))
	}
	return string(out)
}

type traderMemoryView struct {
	ID                int64   `json:"id"`
	Symbol            string  `json:"symbol"`
	Thesis            string  `json:"thesis"`
	KeyLevels         string  `json:"key_levels,omitempty"`
	TriggerCond       string  `json:"trigger_cond,omitempty"`
	InvalidationCond  string  `json:"invalidation_cond,omitempty"`
	Bias              string  `json:"bias,omitempty"`
	SetupType         string  `json:"setup_type,omitempty"`
	WatchAbove        float64 `json:"watch_above,omitempty"`
	WatchBelow        float64 `json:"watch_below,omitempty"`
	WatchZoneLow      float64 `json:"watch_zone_low,omitempty"`
	WatchZoneHigh     float64 `json:"watch_zone_high,omitempty"`
	ConfirmTimeframe  string  `json:"confirm_timeframe,omitempty"`
	InvalidateAbove   float64 `json:"invalidate_above,omitempty"`
	InvalidateBelow   float64 `json:"invalidate_below,omitempty"`
	PlannedEntry      float64 `json:"planned_entry,omitempty"`
	PlannedSL         float64 `json:"planned_sl,omitempty"`
	PlannedTP         float64 `json:"planned_tp,omitempty"`
	PlannedLeverage   int     `json:"planned_leverage,omitempty"`
	TriggerCount      int     `json:"trigger_count,omitempty"`
	LastTriggeredAtMs int64   `json:"last_triggered_at_ms,omitempty"`
	Status            string  `json:"status"`
	ExpiresAtMs       int64   `json:"expires_at_ms"`
	UpdatedAtMs       int64   `json:"updated_at_ms,omitempty"`
	HasWatchpoint     bool    `json:"has_watchpoint"`
	HasInvalidation   bool    `json:"has_invalidation"`
}

func (a *Agent) toolGetTraderMemory(ctx context.Context, storeUserID, argsJSON string) string {
	if err := ctx.Err(); err != nil {
		return marshalToolError("tool cancelled: " + err.Error())
	}
	var args struct {
		TraderID   string `json:"trader_id"`
		TraderName string `json:"trader_name"`
		Symbol     string `json:"symbol"`
		Limit      *int   `json:"limit"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return marshalToolError(fmt.Sprintf("invalid arguments: %s", err))
		}
	}

	limit := 20
	if args.Limit != nil {
		if *args.Limit < 1 || *args.Limit > 50 {
			return marshalToolError("limit must be between 1 and 50")
		}
		limit = *args.Limit
	}

	filterSym := ""
	if rawSym := strings.TrimSpace(args.Symbol); rawSym != "" {
		upper := strings.ToUpper(rawSym)
		if !validWorkspaceSymbolRe.MatchString(upper) {
			return marshalToolError(fmt.Sprintf("invalid symbol %q", args.Symbol))
		}
		filterSym = canonical.Symbol(assistantCryptoSymbol(upper))
	}

	traderCfg, err := a.resolveDiagnosticTrader(ctx, storeUserID, args.TraderID, args.TraderName)
	if err != nil {
		return marshalToolError(err.Error())
	}

	fetchLimit := limit
	if filterSym != "" {
		fetchLimit = 50
	}
	rows, err := a.store.TraderMemory().ListActive(traderCfg.ID, time.Now().UTC().UnixMilli(), fetchLimit)
	if err != nil {
		return marshalToolError(fmt.Sprintf("failed to load trader memory: %s", err))
	}

	memories := make([]traderMemoryView, 0, len(rows))
	for _, m := range rows {
		if m == nil {
			continue
		}
		if filterSym != "" && canonical.Symbol(m.Symbol) != filterSym {
			continue
		}
		memories = append(memories, traderMemoryView{
			ID:                m.ID,
			Symbol:            m.Symbol,
			Thesis:            m.Thesis,
			KeyLevels:         m.KeyLevels,
			TriggerCond:       m.TriggerCond,
			InvalidationCond:  m.InvalidationCond,
			Bias:              m.Bias,
			SetupType:         m.SetupType,
			WatchAbove:        m.WatchAbove,
			WatchBelow:        m.WatchBelow,
			WatchZoneLow:      m.WatchZoneLow,
			WatchZoneHigh:     m.WatchZoneHigh,
			ConfirmTimeframe:  m.ConfirmTimeframe,
			InvalidateAbove:   m.InvalidateAbove,
			InvalidateBelow:   m.InvalidateBelow,
			PlannedEntry:      m.PlannedEntry,
			PlannedSL:         m.PlannedSL,
			PlannedTP:         m.PlannedTP,
			PlannedLeverage:   m.PlannedLeverage,
			TriggerCount:      m.TriggerCount,
			LastTriggeredAtMs: m.LastTriggeredAtMs,
			Status:            m.Status,
			ExpiresAtMs:       m.ExpiresAtMs,
			UpdatedAtMs:       m.UpdatedAtMs,
			HasWatchpoint:     m.HasWatchpoint(),
			HasInvalidation:   m.HasInvalidation(),
		})
		if len(memories) >= limit {
			break
		}
	}

	out, err := json.Marshal(map[string]any{
		"trader_id":   traderCfg.ID,
		"trader_name": traderCfg.Name,
		"count":       len(memories),
		"memories":    memories,
	})
	if err != nil {
		return marshalToolError(fmt.Sprintf("failed to encode trader memory: %s", err))
	}
	return string(out)
}
