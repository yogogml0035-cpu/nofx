package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"nofx/kernel"
	"nofx/store"
)

// StopPreview is the unified pre-stop disclosure shown on Telegram before the
// user confirms stopping a trader (grid or normal).
type StopPreview struct {
	TraderID             string               `json:"trader_id"`
	TraderName           string               `json:"trader_name"`
	IsGrid               bool                 `json:"is_grid"`
	RunID                int64                `json:"run_id"`
	OperationID          string               `json:"operation_id,omitempty"`
	GridScope            *store.GridStopScope `json:"grid_cancel_scope,omitempty"`
	InFlightMayFill      bool                 `json:"in_flight_may_fill"`
	InFlightWarning      string               `json:"in_flight_warning"`
	EmergencyActions     []string             `json:"emergency_actions,omitempty"`
	PositionsRetained    bool                 `json:"positions_retained"`
	ProtectionRetained   bool                 `json:"protection_retained"`
	CancelChangesNothing bool                 `json:"cancel_changes_nothing"`
}

func isGridStrategy(strategy *store.Strategy) bool {
	if strategy == nil || strings.TrimSpace(strategy.Config) == "" {
		return false
	}
	var cfg struct {
		StrategyType string `json:"strategy_type"`
	}
	if err := json.Unmarshal([]byte(strategy.Config), &cfg); err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(cfg.StrategyType), "grid_trading")
}

// BuildStopPreview consumes the server's stop-context contract when available,
// and falls back to the exact GridStopScope filter over store.Grid() when the
// API endpoint still returns grid_cancel_scope=null.
func BuildStopPreview(ctx context.Context, st *store.Store, execClient *confirmedActionClient, userID, traderID, lang string) StopPreview {
	preview := StopPreview{
		TraderID:             traderID,
		InFlightMayFill:      true,
		InFlightWarning:      kernel.InFlightOrderStopWarning(lang),
		PositionsRetained:    true,
		ProtectionRetained:   true,
		CancelChangesNothing: true,
	}

	var fullCfg *store.TraderFullConfig
	if st != nil {
		if cfg, err := st.Trader().GetFullConfig(userID, traderID); err == nil && cfg != nil && cfg.Trader != nil {
			fullCfg = cfg
			preview.TraderName = cfg.Trader.Name
			preview.RunID = cfg.Trader.RunID
			preview.IsGrid = isGridStrategy(cfg.Strategy)
		}
	}

	if execClient != nil {
		if sc, err := execClient.GetStopContext(ctx, traderID, lang); err == nil && sc != nil {
			preview.OperationID = sc.OperationID
			if sc.InFlightWarning != "" {
				preview.InFlightWarning = sc.InFlightWarning
			}
			preview.InFlightMayFill = sc.InFlightMayFill
			preview.PositionsRetained = sc.PositionsRetained
			preview.ProtectionRetained = sc.ProtectionRetained
			preview.CancelChangesNothing = sc.CancelChangesNothing
			if sc.GridCancelScope != nil {
				preview.GridScope = sc.GridCancelScope
				preview.IsGrid = true
			}
			for _, em := range sc.EmergencyActions {
				if em.Authorized {
					desc := strings.TrimSpace(em.Description)
					if desc == "" {
						desc = em.Kind
					}
					preview.EmergencyActions = append(preview.EmergencyActions, desc)
				}
			}
		}
	}

	if preview.IsGrid && preview.GridScope == nil && st != nil && fullCfg != nil {
		scope := buildGridStopScopeFromStore(st, fullCfg)
		preview.GridScope = &scope
		if scope.InFlightMayStillFill {
			preview.InFlightMayFill = true
		}
	}

	if len(preview.EmergencyActions) == 0 && st != nil && fullCfg != nil {
		accountKey := ""
		if fullCfg.Exchange != nil {
			accountKey = fullCfg.Exchange.AccountKey
		}
		if report, err := st.Trader().Responsibilities(traderID, pendingStopMarks(accountKey, userID, traderID)); err == nil {
			if report.OpenLifecycles > 0 || report.OpenPositions > 0 {
				if isEnglish(lang) {
					preview.EmergencyActions = append(preview.EmergencyActions,
						"If an own position loses its verified stop loss, the protection monitor may execute an authorized emergency close.")
				} else {
					preview.EmergencyActions = append(preview.EmergencyActions,
						"若本人持仓失去已核验的止损保护，保护监控仍可能按已授权规则执行应急平仓。")
				}
			}
		}
	}
	return preview
}

// buildGridStopScopeFromStore mirrors trader.AutoTrader.GridStopScope exactly:
// only this grid's own unfilled risk-increasing orders are included. Manual,
// reduce-only, protective, and other-trader orders are never included.
func buildGridStopScopeFromStore(st *store.Store, fullCfg *store.TraderFullConfig) store.GridStopScope {
	scope := store.GridStopScope{
		TraderID:                                fullCfg.Trader.ID,
		RunID:                                   fullCfg.Trader.RunID,
		KeepsPositions:                          true,
		KeepsProtection:                         true,
		InFlightMayStillFill:                    false,
		CancelOwnUnfilledRiskIncreasingOrderIDs: []string{},
		CancelItems:                             []store.GridCancelItem{},
	}
	if fullCfg.Exchange != nil {
		scope.AccountKey = fullCfg.Exchange.AccountKey
	}
	if fullCfg.Strategy != nil && strings.TrimSpace(fullCfg.Strategy.Config) != "" {
		var parsed struct {
			GridConfig *struct {
				Symbol string `json:"symbol"`
			} `json:"grid_config"`
		}
		if json.Unmarshal([]byte(fullCfg.Strategy.Config), &parsed) == nil && parsed.GridConfig != nil {
			scope.Symbol = parsed.GridConfig.Symbol
		}
	}
	if scope.AccountKey == "" {
		scope.AnalysisOnly = true
		scope.Reasons = append(scope.Reasons, "verified account key is unavailable")
		return scope
	}
	actions, err := st.Grid().ListGridExecutionActions(scope.AccountKey, fullCfg.Trader.ID, fullCfg.Trader.RunID)
	if err != nil {
		scope.AnalysisOnly = true
		scope.Reasons = append(scope.Reasons, "grid action read failed: "+err.Error())
		return scope
	}
	scope.GridID = resolveActiveGridID(st, fullCfg, scope.AccountKey, actions)
	for i := range actions {
		a := &actions[i]
		// Mirror trader/auto_trader_grid_orders.go:1811 so older grid_id orders
		// from the same (trader_id, run_id) are excluded.
		if a.GridID != "" && scope.GridID != "" && a.GridID != scope.GridID {
			continue
		}
		if a.ExchangeOrderID == "" || a.ReduceOnly || !a.RiskIncreasing {
			continue
		}
		status := store.GridCancelStatusPending
		switch a.Stage {
		case store.GridStageAccepted, store.GridStageOpen, store.GridStagePartiallyFilled,
			store.GridStageCancelPending, store.GridStageUnknown:
		case store.GridStageCancelFailed:
			status = store.GridCancelStatusFailed
		default:
			continue
		}
		if a.FilledQuantity > 0 && a.RemainingQuantity <= 0 {
			continue
		}
		scope.CancelOwnUnfilledRiskIncreasingOrderIDs = append(scope.CancelOwnUnfilledRiskIncreasingOrderIDs, a.ExchangeOrderID)
		scope.CancelItems = append(scope.CancelItems, store.GridCancelItem{
			ActionID:    a.ActionID,
			OperationID: a.OperationID,
			OrderID:     a.ExchangeOrderID,
			Symbol:      a.Symbol,
			Side:        a.Side,
			Price:       a.Price,
			Quantity:    a.RequestedQuantity,
			Status:      status,
		})
	}
	for _, item := range scope.CancelItems {
		if item.Status == store.GridCancelStatusPending || item.Status == store.GridCancelStatusFailed {
			scope.InFlightMayStillFill = true
			break
		}
	}
	return scope
}

func resolveActiveGridID(st *store.Store, fullCfg *store.TraderFullConfig, accountKey string, actions []store.GridExecutionAction) string {
	// 1. Prefer the latest persisted GridExecutionRound for (account_key, trader_id, run_id).
	if st != nil && fullCfg != nil && fullCfg.Trader != nil && accountKey != "" {
		var round store.GridExecutionRound
		q := st.GormDB().Where("account_key = ? AND trader_id = ? AND grid_id <> ''", accountKey, fullCfg.Trader.ID)
		if fullCfg.Trader.RunID > 0 {
			q = q.Where("run_id = ?", fullCfg.Trader.RunID)
		}
		if err := q.Order("created_at DESC, updated_at DESC, round_id DESC").First(&round).Error; err == nil && round.GridID != "" {
			return round.GridID
		}
	}
	// 2. Match deterministic AutoTrader.currentGridID() hash when bounds are static.
	if fullCfg != nil && fullCfg.Trader != nil && fullCfg.Strategy != nil && strings.TrimSpace(fullCfg.Strategy.Config) != "" {
		var parsed struct {
			GridConfig *struct {
				Symbol       string  `json:"symbol"`
				UseATRBounds bool    `json:"use_atr_bounds"`
				LowerPrice   float64 `json:"lower_price"`
				UpperPrice   float64 `json:"upper_price"`
				GridCount    int     `json:"grid_count"`
				Distribution string  `json:"distribution"`
			} `json:"grid_config"`
		}
		if json.Unmarshal([]byte(fullCfg.Strategy.Config), &parsed) == nil && parsed.GridConfig != nil {
			gc := parsed.GridConfig
			if !gc.UseATRBounds && gc.LowerPrice > 0 && gc.UpperPrice > 0 {
				sym := strings.ToUpper(strings.TrimSpace(gc.Symbol))
				sym = strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(sym, "_", ""), "-", ""), "/", "")
				sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x1f%s\x1f%d\x1f%s\x1f%t\x1f%.17g\x1f%.17g\x1f%d\x1f%s",
					accountKey, fullCfg.Trader.ID, fullCfg.Trader.RunID, sym,
					gc.UseATRBounds, gc.LowerPrice, gc.UpperPrice, gc.GridCount, gc.Distribution)))
				candidate := "grid_" + fmt.Sprintf("%x", sum[:8])
				for i := range actions {
					if actions[i].GridID == candidate {
						return candidate
					}
				}
			}
		}
	}
	// 3. Fall back to the newest timestamped non-empty GridID in actions.
	bestID := ""
	var bestTS int64
	for i := range actions {
		a := &actions[i]
		if a.GridID == "" {
			continue
		}
		ts := a.UpdatedAt
		if a.CreatedAt > ts {
			ts = a.CreatedAt
		}
		if ts > bestTS {
			bestTS = ts
			bestID = a.GridID
		}
	}
	return bestID
}

func pendingStopMarks(accountKey, userID, traderID string) int64 {
	if accountKey == "" {
		return 0
	}
	marks, err := store.ListStopPending(accountKey)
	if err != nil {
		return 1
	}
	var count int64
	for _, m := range marks {
		if m.UserID == userID && m.TraderID == traderID {
			count++
		}
	}
	return count
}

// FormatStopWarnings renders the user-visible warnings required before every
// stop confirmation (AC-06).
func FormatStopWarnings(p StopPreview, lang string) []string {
	warnings := make([]string, 0, 6)
	if isEnglish(lang) {
		if p.IsGrid && p.GridScope != nil {
			if len(p.GridScope.CancelItems) == 0 {
				warnings = append(warnings, "Grid cancel scope: only this grid's own unfilled risk-increasing orders (currently 0 orders). Manual, other-trader, and protective orders will NOT be cancelled.")
			} else {
				parts := make([]string, 0, len(p.GridScope.CancelItems))
				for _, item := range p.GridScope.CancelItems {
					parts = append(parts, fmt.Sprintf("%s (%s %s @%.6g qty=%.6g, %s)", item.OrderID, item.Symbol, item.Side, item.Price, item.Quantity, item.Status))
				}
				warnings = append(warnings, "Grid cancel scope: ONLY this grid's own unfilled risk-increasing orders will be cancelled: "+strings.Join(parts, "; ")+". Manual, other-trader, and protective orders will NOT be touched.")
			}
			for _, r := range p.GridScope.Reasons {
				warnings = append(warnings, "Grid scope note: "+r)
			}
		}
		warnings = append(warnings, "Existing positions and protective stop-loss/take-profit orders are retained.")
		warnings = append(warnings, p.InFlightWarning)
		for _, em := range p.EmergencyActions {
			warnings = append(warnings, "Authorized emergency action: "+em)
		}
		warnings = append(warnings, "Cancelling this confirmation changes nothing and sends zero cancel requests.")
		return warnings
	}

	if p.IsGrid && p.GridScope != nil {
		if len(p.GridScope.CancelItems) == 0 {
			warnings = append(warnings, "网格撤单范围：仅撤销本网格未成交增险单（当前 0 笔），不撤人工单、其他交易员挂单或保护单。")
		} else {
			parts := make([]string, 0, len(p.GridScope.CancelItems))
			for _, item := range p.GridScope.CancelItems {
				parts = append(parts, fmt.Sprintf("%s（%s %s @%.6g 数量%.6g，状态=%s）", item.OrderID, item.Symbol, item.Side, item.Price, item.Quantity, item.Status))
			}
			warnings = append(warnings, "网格撤单范围：只撤本人增险单："+strings.Join(parts, "；")+"；不撤人工单、其他交易员挂单或保护单。")
		}
		for _, r := range p.GridScope.Reasons {
			warnings = append(warnings, "网格范围说明："+r)
		}
	}
	warnings = append(warnings, "保留持仓与保护单（止损/止盈不会被撤销）。")
	warnings = append(warnings, p.InFlightWarning)
	for _, em := range p.EmergencyActions {
		warnings = append(warnings, "已授权应急动作："+em)
	}
	warnings = append(warnings, "取消本次确认不会停止交易员，且零撤单。")
	return warnings
}

func isEnglish(lang string) bool {
	return strings.EqualFold(strings.TrimSpace(lang), "en")
}
