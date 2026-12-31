package agent

import (
	"context"
	"fmt"
	"strings"

	nofxiagent "nofx/agent"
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
	return store.IsGridStrategy(strategy)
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
		scope := store.BuildGridStopScope(st, fullCfg)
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

// StopProposalWarningItems converts the canonical stop preview into structured
// v2 warning codes and safe scalar params (no pre-baked strings).
func StopProposalWarningItems(p StopPreview) []nofxiagent.ProposalWarning {
	out := []nofxiagent.ProposalWarning{}
	if p.IsGrid && p.GridScope != nil {
		ids := make([]string, 0, len(p.GridScope.CancelItems))
		for _, item := range p.GridScope.CancelItems {
			if strings.TrimSpace(item.OrderID) != "" {
				ids = append(ids, strings.TrimSpace(item.OrderID))
			}
		}
		params := map[string]any{"count": len(p.GridScope.CancelItems)}
		if len(ids) > 0 {
			params["order_ids"] = ids
		}
		out = append(out, nofxiagent.ProposalWarning{
			Code: "grid_cancel_scope", Params: params,
		})
	}
	out = append(out,
		nofxiagent.ProposalWarning{Code: "positions_protection_retained", Params: map[string]any{}},
		nofxiagent.ProposalWarning{Code: "in_flight_order_stop", Params: map[string]any{}},
	)
	if len(p.EmergencyActions) > 0 {
		out = append(out, nofxiagent.ProposalWarning{
			Code: "emergency_action_notice", Params: map[string]any{"count": len(p.EmergencyActions)},
		})
	}
	out = append(out, nofxiagent.ProposalWarning{Code: "cancel_confirmation_noop", Params: map[string]any{}})
	return out
}
