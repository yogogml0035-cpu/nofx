package manager

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"nofx/canonical"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

// WorkspaceTraderRuntime is the zero-REST, read-only runtime surface of a loaded
// trader consumed by BuildWorkspaceSummary. *trader.AutoTrader satisfies it.
type WorkspaceTraderRuntime interface {
	GetStatus() map[string]interface{}
	IsSafeMode() (bool, string)
	ProtectionMonitorHealth() types.ProtectionMonitorHealth
	EffectiveProtectionSnapshots() map[string]types.EffectiveProtectionSnapshot
}

var _ WorkspaceTraderRuntime = (*trader.AutoTrader)(nil)

// WorkspaceTraderSummary represents one owned trader in the workspace overview.
type WorkspaceTraderSummary struct {
	TraderID               string     `json:"trader_id"`
	TraderName             string     `json:"trader_name"`
	IsRunning              bool       `json:"is_running"`
	AIModel                string     `json:"ai_model"`
	ExchangeID             string     `json:"exchange_id"`
	StrategyID             string     `json:"strategy_id"`
	StrategyName           string     `json:"strategy_name"`
	TotalEquity            *float64   `json:"total_equity"`
	TotalPnL               *float64   `json:"total_pnl"`
	TotalPnLPct            *float64   `json:"total_pnl_pct"`
	PositionCount          int        `json:"position_count"`
	MarginUsedPct          *float64   `json:"margin_used_pct"`
	SafeMode               bool       `json:"safe_mode"`
	SafeModeReason         string     `json:"safe_mode_reason,omitempty"`
	ProtectionAlertLevel   string     `json:"protection_alert_level,omitempty"`
	ProtectionAlertMessage string     `json:"protection_alert_message,omitempty"`
	OpenBlocked            bool       `json:"open_blocked"`
	OpenBlockReason        string     `json:"open_block_reason,omitempty"`
	SnapshotAvailable      bool       `json:"snapshot_available"`
	LastUpdatedAt          *time.Time `json:"last_updated_at"`
}

// WorkspacePositionSummary represents one open position aggregated across owned traders.
type WorkspacePositionSummary struct {
	TraderID                string  `json:"trader_id"`
	TraderName              string  `json:"trader_name"`
	Symbol                  string  `json:"symbol"`
	Side                    string  `json:"side"`
	Quantity                float64 `json:"quantity"`
	EntryPrice              float64 `json:"entry_price"`
	Leverage                int     `json:"leverage"`
	EntryTime               int64   `json:"entry_time"`
	ProtectionStatus        string  `json:"protection_status"`
	ProtectionCoverageValid bool    `json:"protection_coverage_valid"`
	ProtectionCapturedAtMs  int64   `json:"protection_captured_at_ms,omitempty"`
	ProtectionStaleAfterMs  int64   `json:"protection_stale_after_ms,omitempty"`
	ProtectionReason        string  `json:"protection_reason,omitempty"`
	StopLoss                float64 `json:"stop_loss"`
	TakeProfit              float64 `json:"take_profit"`
	EntryReason             string  `json:"entry_reason,omitempty"`
	Invalidation            string  `json:"invalidation,omitempty"`
}

// WorkspaceSummary is the user-scoped, zero-REST overview shared by HTTP API and NOFXi.
type WorkspaceSummary struct {
	Traders        []WorkspaceTraderSummary   `json:"traders"`
	TotalEquity    float64                    `json:"total_equity"`
	TotalPnL       float64                    `json:"total_pnl"`
	RunningCount   int                        `json:"running_count"`
	TotalPositions int                        `json:"total_positions"`
	AlertCount     int                        `json:"alert_count"`
	Positions      []WorkspacePositionSummary `json:"positions"`
}

// SetWorkspaceRuntimeLookup registers a runtime lookup override used by tests to
// inject deterministic zero-REST runtime state without dialing exchanges.
func (tm *TraderManager) SetWorkspaceRuntimeLookup(fn func(traderID string) (WorkspaceTraderRuntime, bool)) {
	if tm == nil {
		return
	}
	tm.mu.Lock()
	tm.workspaceRuntimeLookup = fn
	tm.mu.Unlock()
}

// LookupWorkspaceRuntime resolves a trader's zero-REST runtime surface, honoring
// any test lookup override before falling back to loaded AutoTrader instances.
func (tm *TraderManager) LookupWorkspaceRuntime(traderID string) (WorkspaceTraderRuntime, bool) {
	if tm == nil {
		return nil, false
	}
	tm.mu.RLock()
	override := tm.workspaceRuntimeLookup
	at, exists := tm.traders[traderID]
	tm.mu.RUnlock()
	if override != nil {
		if rt, ok := override(traderID); ok && rt != nil {
			return rt, true
		}
	}
	if !exists || at == nil {
		return nil, false
	}
	return at, true
}

// BuildWorkspaceSummary aggregates workspace status strictly from DB snapshots and
// in-memory AutoTrader state, guaranteeing zero live exchange REST fan-out.
func BuildWorkspaceSummary(st *store.Store, tm *TraderManager, userID string) (*WorkspaceSummary, error) {
	if st == nil {
		return nil, fmt.Errorf("store is required")
	}

	summary := &WorkspaceSummary{
		Traders:   make([]WorkspaceTraderSummary, 0),
		Positions: make([]WorkspacePositionSummary, 0),
	}

	userTraders, err := st.Trader().List(userID)
	if err != nil {
		return nil, fmt.Errorf("list user traders: %w", err)
	}
	if len(userTraders) == 0 {
		return summary, nil
	}

	strategies, err := st.Strategy().List(userID)
	if err != nil {
		return nil, fmt.Errorf("list user strategies: %w", err)
	}
	strategyNames := make(map[string]string, len(strategies))
	for _, s := range strategies {
		if s != nil {
			strategyNames[s.ID] = s.Name
		}
	}

	latestEquity, err := st.Equity().GetAllTradersLatest()
	if err != nil {
		return nil, fmt.Errorf("load latest equity snapshots: %w", err)
	}

	for _, t := range userTraders {
		if t == nil {
			continue
		}

		item := WorkspaceTraderSummary{
			TraderID:     t.ID,
			TraderName:   t.Name,
			IsRunning:    t.IsRunning,
			AIModel:      t.AIModelID,
			ExchangeID:   t.ExchangeID,
			StrategyID:   t.StrategyID,
			StrategyName: strategyNames[t.StrategyID],
		}

		var protSnapshots map[string]types.EffectiveProtectionSnapshot
		if rt, ok := tm.LookupWorkspaceRuntime(t.ID); ok {
			if status := rt.GetStatus(); status != nil {
				if running, ok := status["is_running"].(bool); ok {
					item.IsRunning = running
				}
			}
			safeMode, safeModeReason := rt.IsSafeMode()
			item.SafeMode = safeMode
			item.SafeModeReason = safeModeReason

			health := rt.ProtectionMonitorHealth()
			item.ProtectionAlertLevel = health.AlertLevel
			item.ProtectionAlertMessage = health.AlertMessage
			item.OpenBlocked = health.OpenBlocked
			item.OpenBlockReason = health.OpenBlockReason

			protSnapshots = rt.EffectiveProtectionSnapshots()
		}

		openPositions, err := st.Position().GetOpenPositions(t.ID)
		if err != nil {
			return nil, fmt.Errorf("load open positions for trader %s: %w", t.ID, err)
		}
		item.PositionCount = len(openPositions)
		summary.TotalPositions += len(openPositions)

		for _, pos := range openPositions {
			if pos == nil {
				continue
			}
			symbol := canonical.Symbol(pos.Symbol)
			side := strings.ToLower(strings.TrimSpace(pos.Side))
			protStatus := string(types.ProtectionStatusNotCaptured)
			var (
				stopLoss, takeProfit float64
				coverageValid        bool
				capturedAtMs         int64
				staleAfterMs         int64
				protReason           string
			)
			if len(protSnapshots) > 0 {
				if snap, ok := protSnapshots[symbol+"_"+side]; ok {
					if snap.Status != "" {
						protStatus = string(snap.Status)
					}
					stopLoss = snap.StopLoss
					takeProfit = snap.TakeProfit
					coverageValid = snap.CoverageValid
					capturedAtMs = snap.CapturedAtMs
					staleAfterMs = snap.StaleAfterMs
					protReason = snap.Reason
				}
			}
			summary.Positions = append(summary.Positions, WorkspacePositionSummary{
				TraderID:                t.ID,
				TraderName:              t.Name,
				Symbol:                  symbol,
				Side:                    side,
				Quantity:                pos.Quantity,
				EntryPrice:              pos.EntryPrice,
				Leverage:                pos.Leverage,
				EntryTime:               pos.EntryTime,
				ProtectionStatus:        protStatus,
				ProtectionCoverageValid: coverageValid,
				ProtectionCapturedAtMs:  capturedAtMs,
				ProtectionStaleAfterMs:  staleAfterMs,
				ProtectionReason:        protReason,
				StopLoss:                stopLoss,
				TakeProfit:              takeProfit,
				EntryReason:             pos.EntryReason,
				Invalidation:            pos.Invalidation,
			})
		}

		if eq, ok := latestEquity[t.ID]; ok && eq != nil {
			equity := eq.TotalEquity
			baseBalance := t.InitialBalance
			if baseBalance <= 0 {
				baseBalance = eq.Balance
			}
			pnl := equity - baseBalance
			pnlPct := 0.0
			if baseBalance > 0 {
				pnlPct = (pnl / baseBalance) * 100
			}
			marginUsedPct := eq.MarginUsedPct
			updatedAt := eq.Timestamp.UTC()

			item.TotalEquity = &equity
			item.TotalPnL = &pnl
			item.TotalPnLPct = &pnlPct
			item.MarginUsedPct = &marginUsedPct
			item.SnapshotAvailable = true
			item.LastUpdatedAt = &updatedAt

			summary.TotalEquity += equity
			summary.TotalPnL += pnl
		}

		if item.IsRunning {
			summary.RunningCount++
		}
		if item.SafeMode || item.OpenBlocked || item.ProtectionAlertLevel != "" {
			summary.AlertCount++
		}

		summary.Traders = append(summary.Traders, item)
	}

	sort.Slice(summary.Traders, func(i, j int) bool {
		a, b := summary.Traders[i], summary.Traders[j]
		if a.IsRunning != b.IsRunning {
			return a.IsRunning
		}
		aName, bName := strings.ToLower(a.TraderName), strings.ToLower(b.TraderName)
		if aName != bName {
			return aName < bName
		}
		if a.TraderName != b.TraderName {
			return a.TraderName < b.TraderName
		}
		return a.TraderID < b.TraderID
	})

	sort.Slice(summary.Positions, func(i, j int) bool {
		a, b := summary.Positions[i], summary.Positions[j]
		if a.EntryTime != b.EntryTime {
			return a.EntryTime > b.EntryTime
		}
		if a.TraderID != b.TraderID {
			return a.TraderID < b.TraderID
		}
		if a.Symbol != b.Symbol {
			return a.Symbol < b.Symbol
		}
		return a.Side < b.Side
	})

	return summary, nil
}
