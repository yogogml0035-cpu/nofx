package store

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
)

// IsGridStrategy reports whether the strategy config selects grid_trading.
func IsGridStrategy(strategy *Strategy) bool {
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

// BuildGridStopScope mirrors trader.AutoTrader.GridStopScope over persisted
// grid rows: only the active grid's own unfilled risk-increasing orders are
// included. Manual, reduce-only, protective, older-grid, and other-trader
// orders are excluded.
func BuildGridStopScope(st *Store, fullCfg *TraderFullConfig) GridStopScope {
	if fullCfg == nil || fullCfg.Trader == nil {
		return GridStopScope{
			KeepsPositions:                          true,
			KeepsProtection:                         true,
			CancelOwnUnfilledRiskIncreasingOrderIDs: []string{},
			CancelItems:                             []GridCancelItem{},
			AnalysisOnly:                            true,
			Reasons:                                 []string{"trader configuration is unavailable"},
		}
	}
	scope := GridStopScope{
		TraderID:                                fullCfg.Trader.ID,
		RunID:                                   fullCfg.Trader.RunID,
		KeepsPositions:                          true,
		KeepsProtection:                         true,
		InFlightMayStillFill:                    false,
		CancelOwnUnfilledRiskIncreasingOrderIDs: []string{},
		CancelItems:                             []GridCancelItem{},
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
	if st == nil || scope.AccountKey == "" {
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
		// Mirror trader/auto_trader_grid_orders.go so older grid_id orders
		// from the same (trader_id, run_id) are excluded.
		if a.GridID != "" && scope.GridID != "" && a.GridID != scope.GridID {
			continue
		}
		if a.ExchangeOrderID == "" || a.ReduceOnly || !a.RiskIncreasing {
			continue
		}
		status := GridCancelStatusPending
		switch a.Stage {
		case GridStageAccepted, GridStageOpen, GridStagePartiallyFilled,
			GridStageCancelPending, GridStageUnknown:
		case GridStageCancelFailed:
			status = GridCancelStatusFailed
		default:
			continue
		}
		if a.FilledQuantity > 0 && a.RemainingQuantity <= 0 {
			continue
		}
		scope.CancelOwnUnfilledRiskIncreasingOrderIDs = append(scope.CancelOwnUnfilledRiskIncreasingOrderIDs, a.ExchangeOrderID)
		scope.CancelItems = append(scope.CancelItems, GridCancelItem{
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
		if item.Status == GridCancelStatusPending || item.Status == GridCancelStatusFailed {
			scope.InFlightMayStillFill = true
			break
		}
	}
	return scope
}

// LatestActiveGridID returns the active GridID from the newest persisted
// GridExecutionRound for (accountKey, traderID, runID), or "" when none exists.
func LatestActiveGridID(st *Store, accountKey, traderID string, runID int64) string {
	if st == nil || traderID == "" || accountKey == "" {
		return ""
	}
	var round GridExecutionRound
	q := st.GormDB().Where("account_key = ? AND trader_id = ? AND grid_id <> ''", accountKey, traderID)
	if runID > 0 {
		q = q.Where("run_id = ?", runID)
	}
	if err := q.Order("created_at DESC, updated_at DESC, round_id DESC").First(&round).Error; err == nil && round.GridID != "" {
		return round.GridID
	}
	return ""
}

func resolveActiveGridID(st *Store, fullCfg *TraderFullConfig, accountKey string, actions []GridExecutionAction) string {
	// 1. Prefer the latest persisted GridExecutionRound for (account_key, trader_id, run_id).
	if fullCfg != nil && fullCfg.Trader != nil {
		if gridID := LatestActiveGridID(st, accountKey, fullCfg.Trader.ID, fullCfg.Trader.RunID); gridID != "" {
			return gridID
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
