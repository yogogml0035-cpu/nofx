package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"nofx/accountlock"
	"nofx/canonical"
	"nofx/manager"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

func marshalToolError(msg string) string {
	b, _ := json.Marshal(map[string]string{"error": msg})
	return string(b)
}

func (a *Agent) lookupTraderRuntime(traderID string) (manager.WorkspaceTraderRuntime, bool) {
	if a == nil || a.traderManager == nil {
		return nil, false
	}
	return a.traderManager.LookupWorkspaceRuntime(traderID)
}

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
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return marshalToolError("tool cancelled: " + err.Error())
		}
	}
	var args struct {
		Hours    *int   `json:"hours"`
		From     string `json:"from"`
		To       string `json:"to"`
		Revision *int64 `json:"revision"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return marshalToolError(fmt.Sprintf("invalid arguments: %s", err))
		}
	}
	if a.store == nil {
		return marshalToolError("store unavailable")
	}
	hours := manager.DefaultWorkspaceHours
	if args.Hours != nil {
		if *args.Hours < 0 || *args.Hours > manager.MaxWorkspaceHours {
			return marshalToolError("hours must be between 0 and 8760 (default 168)")
		}
		hours = *args.Hours
	}
	if args.Revision != nil && *args.Revision < 0 {
		return marshalToolError("revision must be non-negative")
	}
	window := manager.WorkspaceWindow{Hours: hours, ToMs: time.Now().UTC().UnixMilli()}
	if strings.TrimSpace(args.To) != "" {
		parsed, err := workspaceToolTimestamp(args.To)
		if err != nil {
			return marshalToolError(err.Error())
		}
		window.ToMs = parsed
	}
	if strings.TrimSpace(args.From) != "" {
		parsed, err := workspaceToolTimestamp(args.From)
		if err != nil {
			return marshalToolError(err.Error())
		}
		if parsed >= window.ToMs {
			return marshalToolError("from must be before to")
		}
		window.FromMs = parsed
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	summary, err := manager.BuildWorkspaceSummaryForWindow(a.store, a.traderManager, uid, window)
	if err != nil {
		return marshalToolError(fmt.Sprintf("failed to build workspace summary: %s", err))
	}
	if args.Revision != nil && *args.Revision != summary.Revision {
		return marshalToolJSON(map[string]any{
			"error":    "workspace revision is stale",
			"code":     "WORKSPACE_REVISION_STALE",
			"revision": summary.Revision,
			"to":       summary.To,
		})
	}
	return marshalToolJSON(summary)
}

func marshalToolJSON(value interface{}) string {
	out, err := json.Marshal(value)
	if err != nil {
		return marshalToolError(fmt.Sprintf("failed to encode tool result: %s", err))
	}
	return string(out)
}

func workspaceToolTimestamp(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if parsed, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return parsed.UTC().UnixMilli(), nil
	}
	if parsed, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return parsed.UTC().UnixMilli(), nil
	}
	if ms, err := strconv.ParseInt(trimmed, 10, 64); err == nil && ms > 0 {
		return ms, nil
	}
	return 0, fmt.Errorf("invalid workspace timestamp %q", raw)
}

func workspaceToolTimeString(ms int64) string {
	if ms <= 0 {
		return "1970-01-01T00:00:00Z"
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
}

func (a *Agent) workspaceToolReadOnlyRevision(uid string) (int64, error) {
	traders, err := a.store.Trader().List(uid)
	if err != nil {
		return 0, fmt.Errorf("failed to list traders: %w", err)
	}
	exchanges, err := a.store.Exchange().List(uid)
	if err != nil {
		return 0, fmt.Errorf("failed to list exchanges: %w", err)
	}
	traderIDs := make([]string, 0, len(traders))
	for _, trader := range traders {
		if trader != nil {
			traderIDs = append(traderIDs, trader.ID)
		}
	}
	exchangeIDs := make([]string, 0, len(exchanges))
	for _, exchange := range exchanges {
		if exchange != nil {
			exchangeIDs = append(exchangeIDs, exchange.ID)
		}
	}
	accountKeys, err := a.store.WorkspaceQuery().AccountKeysForUser(uid, traderIDs, exchangeIDs)
	if err != nil {
		return 0, err
	}
	return a.store.WorkspaceQuery().QueryRevision(accountKeys, traderIDs)
}

func (a *Agent) toolQueryTraderEvidence(ctx context.Context, storeUserID, argsJSON string) string {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return marshalToolError("tool cancelled: " + err.Error())
		}
	}
	if a.store == nil {
		return marshalToolError("store unavailable")
	}
	var args struct {
		TraderID   string `json:"trader_id"`
		TraderName string `json:"trader_name"`
		AccountKey string `json:"account_key"`
		ExchangeID string `json:"exchange_id"`
		Symbol     string `json:"symbol"`
		Hours      *int   `json:"hours"`
		From       string `json:"from"`
		To         string `json:"to"`
		Revision   *int64 `json:"revision"`
		Limit      *int   `json:"limit"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return marshalToolError(fmt.Sprintf("invalid arguments: %s", err))
		}
	}
	hours := manager.DefaultWorkspaceHours
	if args.Hours != nil {
		if *args.Hours < 0 || *args.Hours > manager.MaxWorkspaceHours {
			return marshalToolError("hours must be between 0 and 8760 (default 168)")
		}
		hours = *args.Hours
	}
	if args.Revision != nil && *args.Revision < 0 {
		return marshalToolError("revision must be non-negative")
	}
	toMs := time.Now().UTC().UnixMilli()
	if strings.TrimSpace(args.To) != "" {
		parsed, err := workspaceToolTimestamp(args.To)
		if err != nil {
			return marshalToolError(err.Error())
		}
		toMs = parsed
	}
	var fromMs int64
	if strings.TrimSpace(args.From) != "" {
		parsed, err := workspaceToolTimestamp(args.From)
		if err != nil {
			return marshalToolError(err.Error())
		}
		fromMs = parsed
	} else if hours > 0 {
		fromMs = toMs - int64(hours)*int64(time.Hour/time.Millisecond)
	}
	if fromMs > 0 && fromMs >= toMs {
		return marshalToolError("from must be before to")
	}
	limit := 200
	if args.Limit != nil {
		if *args.Limit < 1 || *args.Limit > 1000 {
			return marshalToolError("limit must be between 1 and 1000")
		}
		limit = *args.Limit
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	traderCfg, err := a.resolveDiagnosticTrader(ctx, uid, args.TraderID, args.TraderName)
	if err != nil {
		return marshalToolError(err.Error())
	}
	accountKey := strings.TrimSpace(args.AccountKey)
	exchangeID := strings.TrimSpace(args.ExchangeID)
	exchanges, err := a.store.Exchange().List(uid)
	if err != nil {
		return marshalToolError(fmt.Sprintf("failed to list exchanges: %s", err))
	}
	if exchangeID != "" {
		owned := false
		for _, exchange := range exchanges {
			if exchange != nil && exchange.ID == exchangeID {
				owned = true
				if accountKey == "" && strings.TrimSpace(exchange.AccountKey) != "" {
					accountKey = strings.TrimSpace(exchange.AccountKey)
				}
				if accountKey != "" && strings.TrimSpace(exchange.AccountKey) != "" &&
					strings.TrimSpace(exchange.AccountKey) != accountKey {
					return marshalToolError("exchange_id and account_key do not describe the same account")
				}
				break
			}
		}
		if !owned {
			return marshalToolError("exchange_id not found for current user")
		}
	}
	if accountKey != "" {
		owned := false
		for _, exchange := range exchanges {
			if exchange != nil && strings.TrimSpace(exchange.AccountKey) == accountKey {
				owned = true
				break
			}
		}
		if !owned {
			return marshalToolError("account_key not found for current user")
		}
	}
	symbol := ""
	if strings.TrimSpace(args.Symbol) != "" {
		raw := strings.ToUpper(strings.TrimSpace(args.Symbol))
		if !validWorkspaceSymbolRe.MatchString(raw) {
			return marshalToolError(fmt.Sprintf("invalid symbol %q", args.Symbol))
		}
		symbol = canonical.Symbol(assistantCryptoSymbol(raw))
	}
	revision, err := a.workspaceToolReadOnlyRevision(uid)
	if err != nil {
		return marshalToolError(fmt.Sprintf("failed to read workspace revision: %s", err))
	}
	if args.Revision != nil && *args.Revision != revision {
		return marshalToolJSON(map[string]any{
			"error":    "workspace revision is stale",
			"code":     "WORKSPACE_REVISION_STALE",
			"revision": revision,
			"to":       workspaceToolTimeString(toMs),
		})
	}
	result, err := a.store.EvidenceLedger().EvidenceQueryForTrader(traderCfg.ID, store.EvidenceQuery{
		AccountKey: accountKey, ExchangeID: exchangeID, Symbol: symbol,
		FromMs: fromMs, ToMs: toMs, Limit: limit,
	})
	if err != nil {
		return marshalToolError(fmt.Sprintf("failed to read trader evidence: %s", err))
	}
	payload := map[string]any{
		"trader_id":   traderCfg.ID,
		"trader_name": traderCfg.Name,
		"from":        workspaceToolTimeString(fromMs),
		"to":          workspaceToolTimeString(toMs),
		"revision":    revision,
		"limit":       limit,
		"orders":      result.Orders,
		"fills":       result.Fills,
		"legs":        result.Legs,
		"funding":     result.Funding,
		"triggers":    result.Triggers,
	}
	if accountKey != "" {
		payload["account_key"] = accountKey
	}
	return marshalToolJSON(payload)
}

type traderProtectionPositionView struct {
	Symbol                     string                  `json:"symbol"`
	Side                       string                  `json:"side"`
	Quantity                   float64                 `json:"quantity,omitempty"`
	EntryPrice                 float64                 `json:"entry_price,omitempty"`
	Leverage                   int                     `json:"leverage,omitempty"`
	EntryTime                  int64                   `json:"entry_time,omitempty"`
	ProtectionStatus           string                  `json:"protection_status"`
	StopLoss                   float64                 `json:"stop_loss"`
	TakeProfit                 float64                 `json:"take_profit"`
	StopLossOrderID            string                  `json:"stop_loss_order_id,omitempty"`
	TakeProfitOrderID          string                  `json:"take_profit_order_id,omitempty"`
	StopLossStatus             string                  `json:"stop_loss_status,omitempty"`
	TakeProfitStatus           string                  `json:"take_profit_status,omitempty"`
	CoverageValid              bool                    `json:"coverage_valid"`
	Reason                     string                  `json:"reason,omitempty"`
	CapturedAtMs               int64                   `json:"captured_at_ms,omitempty"`
	StaleAfterMs               int64                   `json:"stale_after_ms,omitempty"`
	IsStale                    bool                    `json:"is_stale,omitempty"`
	PositionQuantity           float64                 `json:"position_quantity"`
	StopLossCoveredQuantity    float64                 `json:"stop_loss_covered_quantity"`
	TakeProfitCoveredQuantity  float64                 `json:"take_profit_covered_quantity"`
	ObservedStopLossPrice      float64                 `json:"observed_stop_loss_price"`
	ObservedTakeProfitPrice    float64                 `json:"observed_take_profit_price"`
	ObservedStopLossQuantity   float64                 `json:"observed_stop_loss_quantity"`
	ObservedTakeProfitQuantity float64                 `json:"observed_take_profit_quantity"`
	Issues                     []types.ProtectionIssue `json:"issues"`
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
		if snap.PositionQuantity > 0 {
			view.PositionQuantity = snap.PositionQuantity
		}
		view.StopLossCoveredQuantity = snap.StopLossCoveredQuantity
		view.TakeProfitCoveredQuantity = snap.TakeProfitCoveredQuantity
		view.ObservedStopLossPrice = snap.ObservedStopLossPrice
		view.ObservedTakeProfitPrice = snap.ObservedTakeProfitPrice
		view.ObservedStopLossQuantity = snap.ObservedStopLossQuantity
		view.ObservedTakeProfitQuantity = snap.ObservedTakeProfitQuantity
		view.Issues = []types.ProtectionIssue{}
		if snap.Issues != nil {
			view.Issues = append(view.Issues, snap.Issues...)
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
			PositionQuantity: pos.Quantity,
			EntryPrice:       pos.EntryPrice,
			Leverage:         pos.Leverage,
			EntryTime:        pos.EntryTime,
			ProtectionStatus: string(types.ProtectionStatusNotCaptured),
			Issues:           []types.ProtectionIssue{{Code: "not_captured", Params: map[string]string{}}},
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
			Issues:           []types.ProtectionIssue{},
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
		"desired_state":       traderCfg.DesiredState,
		"runtime_status":      traderCfg.RuntimeStatus,
		"run_id":              traderCfg.RunID,
		"runtime_loaded":      runtimeLoaded,
		"safe_mode":           safeMode,
		"safe_mode_reason":    safeModeReason,
		"open_blocked":        monitorHealth.OpenBlocked,
		"open_block_reason":   monitorHealth.OpenBlockReason,
		"protection_monitor":  monitorHealth,
		"open_position_count": len(positions),
		"positions":           positions,
	}
	if traderCfg.Reason != "" {
		payload["reason"] = traderCfg.Reason
	}
	if traderCfg.LastStopReason != "" {
		payload["last_stop_reason"] = traderCfg.LastStopReason
	}
	if traderCfg.LastStoppedAt != nil {
		payload["last_stopped_at"] = traderCfg.LastStoppedAt.UTC()
	}
	accountKey := ""
	if ex, exErr := a.store.Exchange().GetByID(traderCfg.UserID, traderCfg.ExchangeID); exErr == nil && ex != nil {
		accountKey = strings.TrimSpace(ex.AccountKey)
	}
	ps := manager.BuildTraderProtectionRuntime(a.store, a.traderManager, traderCfg, accountKey, len(openPositions), isRunning, nowMs, true)
	fields := ps.Fields()
	for _, k := range []string{"safe_mode", "safe_mode_reason", "open_blocked", "open_block_reason"} {
		delete(fields, k)
	}
	for k, v := range fields {
		payload[k] = v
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

type manualAccountChoice struct {
	ExchangeID  string `json:"exchange_id"`
	Exchange    string `json:"exchange"`
	Name        string `json:"name"`
	AccountName string `json:"account_name"`
	Testnet     bool   `json:"testnet"`
}

type manualAccountClarification struct {
	Status       string                `json:"status"`
	RequiresPick bool                  `json:"requires_account_selection"`
	Message      string                `json:"message"`
	Accounts     []manualAccountChoice `json:"accounts"`
}

type manualPositionSnapshot struct {
	Symbol     string
	Side       string
	Quantity   float64
	EntryPrice float64
	MarkPrice  float64
	Leverage   int
}

type manualAccountSnapshot struct {
	Exchange   *store.Exchange
	Adapter    trader.Trader
	AccountKey string
	Balance    types.AccountBalance
	Positions  []manualPositionSnapshot
}

type manualRiskProfile struct {
	Config        store.StrategyConfig
	Source        string
	TraderID      string
	IsCrossMargin bool
}

func exchangeUsableForManualTrade(ex *store.Exchange) bool {
	if ex == nil || !ex.Enabled || strings.TrimSpace(ex.ExchangeType) == "" {
		return false
	}
	missing := store.MissingRequiredExchangeCredentialFields(
		ex.ExchangeType,
		string(ex.APIKey), string(ex.SecretKey), string(ex.Passphrase),
		ex.AsterUser, ex.AsterSigner, string(ex.AsterPrivateKey),
		ex.LighterWalletAddr, string(ex.LighterAPIKeyPrivateKey),
	)
	return len(missing) == 0
}

func (a *Agent) listUsableManualAccounts(storeUserID string) ([]*store.Exchange, error) {
	if a == nil || a.store == nil {
		return nil, fmt.Errorf("store unavailable")
	}
	rows, err := a.store.Exchange().List(normalizeWorkspaceStoreUserID(storeUserID))
	if err != nil {
		return nil, err
	}
	out := make([]*store.Exchange, 0, len(rows))
	for _, ex := range rows {
		if exchangeUsableForManualTrade(ex) {
			out = append(out, ex)
		}
	}
	return out, nil
}

func manualAccountChoices(exchanges []*store.Exchange) []manualAccountChoice {
	out := make([]manualAccountChoice, 0, len(exchanges))
	for _, ex := range exchanges {
		if ex == nil {
			continue
		}
		out = append(out, manualAccountChoice{
			ExchangeID: ex.ID, Exchange: ex.ExchangeType, Name: ex.Name,
			AccountName: ex.AccountName, Testnet: ex.Testnet,
		})
	}
	return out
}

// resolveManualExchange honors an explicit exchange config first. Without one,
// exactly one usable account is unambiguous; several usable accounts require
// clarification. It deliberately never consults running traders.
func (a *Agent) resolveManualExchange(storeUserID, explicitExchangeID string) (*store.Exchange, []*store.Exchange, error) {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	if id := strings.TrimSpace(explicitExchangeID); id != "" {
		ex, err := a.store.Exchange().GetByID(uid, id)
		if err != nil {
			return nil, nil, fmt.Errorf("exchange account %q not found: %w", id, err)
		}
		if !exchangeUsableForManualTrade(ex) {
			return nil, nil, fmt.Errorf("exchange account %q is disabled or incomplete", id)
		}
		return ex, nil, nil
	}
	usable, err := a.listUsableManualAccounts(uid)
	if err != nil {
		return nil, nil, err
	}
	switch len(usable) {
	case 0:
		return nil, nil, fmt.Errorf("no usable trading account is configured")
	case 1:
		return usable[0], usable, nil
	default:
		return nil, usable, fmt.Errorf("multiple trading accounts are configured; specify exchange_id")
	}
}

func (a *Agent) buildManualTradeAdapter(ex *store.Exchange) (trader.Trader, error) {
	if ex == nil {
		return nil, fmt.Errorf("exchange account is required")
	}
	adapter, err := buildTraderExchangeProbe(ex, normalizeWorkspaceStoreUserID(ex.UserID))
	if err != nil {
		return nil, fmt.Errorf("connect to exchange account %s: %w", ex.ID, err)
	}
	if adapter == nil {
		return nil, fmt.Errorf("exchange account %s produced no adapter", ex.ID)
	}
	return adapter, nil
}

func (a *Agent) verifyManualAccountIdentity(ctx context.Context, ex *store.Exchange, adapter trader.Trader) (string, error) {
	if ex == nil || adapter == nil {
		return "", fmt.Errorf("exchange account and adapter are required")
	}
	if key := strings.TrimSpace(ex.AccountKey); key != "" {
		return key, nil
	}
	if a.traderManager != nil {
		key, err := a.traderManager.VerifyAndBindAccount(ctx, a.store, ex, adapter)
		if err != nil {
			return "", fmt.Errorf("verify trading account %s: %w", ex.ID, err)
		}
		return key, nil
	}
	verifier, ok := adapter.(types.AccountIdentityVerifier)
	if !ok {
		return "", fmt.Errorf("trading account %s cannot prove its real account identity", ex.ID)
	}
	identity, err := verifier.VerifyAccountIdentity(ctx)
	if err != nil {
		return "", fmt.Errorf("verify trading account %s: %w", ex.ID, err)
	}
	key := store.DeriveAccountKey(identity.Venue, identity.Environment, identity.AccountID)
	if key == "" {
		return "", fmt.Errorf("trading account %s returned an incomplete identity", ex.ID)
	}
	if err := a.store.Exchange().SetAccountKey(ex.UserID, ex.ID, key, time.Now().UTC()); err != nil {
		return "", err
	}
	ex.AccountKey = key
	return key, nil
}

// checkManualAccountAuthority verifies the account-level authority for a user
// confirmed manual trade. It does not grant or consume autonomous trading
// capacity and never requires a running trader.
func (a *Agent) checkManualAccountAuthority(storeUserID, accountKey, action string) error {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	if strings.TrimSpace(accountKey) == "" {
		return fmt.Errorf("trading account identity is unverified")
	}
	if volume, ok := accountlock.SharedVolume(); ok {
		deploymentID := strings.TrimSpace(os.Getenv("NOFX_DEPLOYMENT_ID"))
		domain, err := accountlock.Open(volume, deploymentID)
		if err != nil {
			return fmt.Errorf("execution account domain unavailable: %w", err)
		}
		if err := domain.CheckOwner(accountKey); err != nil {
			return fmt.Errorf("trading account is not assigned to this environment: %w", err)
		}
	}
	grant, err := a.store.AccountExecution().Get(accountKey)
	if err != nil {
		return fmt.Errorf("read account execution authority: %w", err)
	}
	if grant != nil && grant.Status == store.AccountExecutionGranted && grant.UserID != uid {
		return fmt.Errorf("trading account is held by another user")
	}
	if strings.HasPrefix(action, "open_") {
		unknown, err := a.store.PositionManagement().AccountExposureUnknown(accountKey)
		if err != nil {
			return fmt.Errorf("read account exposure state: %w", err)
		}
		if unknown {
			return fmt.Errorf("account exposure is unknown; new risk is blocked until reconciled")
		}
	}
	return nil
}

func manualPositionSnapshots(raw []map[string]interface{}) []manualPositionSnapshot {
	out := make([]manualPositionSnapshot, 0, len(raw))
	for _, pos := range raw {
		pf := extractPositionFields(pos)
		if pf.Quantity <= 0 || strings.TrimSpace(pf.Symbol) == "" {
			continue
		}
		lev := int(toFloat(pf.Leverage))
		out = append(out, manualPositionSnapshot{
			Symbol: canonical.Symbol(pf.Symbol), Side: strings.ToLower(strings.TrimSpace(pf.Side)),
			Quantity: pf.Quantity, EntryPrice: pf.EntryPrice, MarkPrice: pf.MarkPrice, Leverage: lev,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Symbol != out[j].Symbol {
			return out[i].Symbol < out[j].Symbol
		}
		return out[i].Side < out[j].Side
	})
	return out
}

// readManualAccountSnapshot always reads live equity and positions. Clearing
// an adapter position cache makes the second check observe a manual exchange
// change made after the confirmation card was drawn.
func (a *Agent) readManualAccountSnapshot(ctx context.Context, storeUserID string, ex *store.Exchange, adapter trader.Trader, accountKey string) (*manualAccountSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if refresher, ok := adapter.(interface{ ClearPositionsCache() }); ok {
		refresher.ClearPositionsCache()
	}
	balance, err := types.ReadAccountBalance(adapter)
	if err != nil {
		return nil, fmt.Errorf("real-time account equity unavailable: %w", err)
	}
	positions, err := adapter.GetPositions()
	if err != nil {
		return nil, fmt.Errorf("real-time account positions unavailable: %w", err)
	}
	return &manualAccountSnapshot{
		Exchange: ex, Adapter: adapter, AccountKey: accountKey,
		Balance: balance, Positions: manualPositionSnapshots(positions),
	}, nil
}

func (s *manualAccountSnapshot) findPosition(symbol, side string) (manualPositionSnapshot, bool) {
	if s == nil {
		return manualPositionSnapshot{}, false
	}
	symbol = canonical.Symbol(symbol)
	side = strings.ToLower(strings.TrimSpace(side))
	for _, p := range s.Positions {
		if p.Symbol == symbol && p.Side == side {
			return p, true
		}
	}
	return manualPositionSnapshot{}, false
}

func (a *Agent) manualRiskProfileForAccount(storeUserID string, ex *store.Exchange, accountKey string) manualRiskProfile {
	profile := manualRiskProfile{
		Config: store.GetDefaultStrategyConfig("zh"), Source: "default",
		IsCrossMargin: false,
	}
	if a == nil || a.store == nil || ex == nil {
		return profile
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	traders, err := a.store.Trader().List(uid)
	if err != nil {
		return profile
	}
	for _, tr := range traders {
		if tr == nil || !tr.Running() {
			continue
		}
		sameAccount := tr.ExchangeID == ex.ID
		if !sameAccount && strings.TrimSpace(accountKey) != "" {
			if other, err := a.store.Exchange().GetByID(uid, tr.ExchangeID); err == nil && other != nil {
				sameAccount = other.AccountKey != "" && other.AccountKey == accountKey
			}
		}
		if !sameAccount {
			continue
		}
		profile.Source = "running_trader"
		profile.TraderID = tr.ID
		profile.IsCrossMargin = tr.IsCrossMargin
		if a.traderManager != nil {
			if rt, err := a.traderManager.GetTrader(tr.ID); err == nil && rt != nil && rt.GetStrategyConfig() != nil {
				profile.Config = *rt.GetStrategyConfig()
				return profile
			}
		}
		if tr.RunStrategyID != "" && tr.RunStrategyVersion > 0 {
			if snap, err := a.store.Strategy().RunSnapshot(uid, tr.RunStrategyID, tr.RunStrategyVersion); err == nil && snap != nil {
				if cfg, parseErr := store.ParseStrategyConfigV2([]byte(snap.Config)); parseErr == nil {
					profile.Config = *cfg
					return profile
				}
			}
		}
		strategyID := tr.RunStrategyID
		if strategyID == "" {
			strategyID = tr.StrategyID
		}
		if strat, err := a.store.Strategy().Get(uid, strategyID); err == nil && strat != nil {
			if cfg, parseErr := strat.ParseConfig(); parseErr == nil && cfg != nil {
				profile.Config = *cfg
				return profile
			}
		}
		return profile
	}
	return profile
}
