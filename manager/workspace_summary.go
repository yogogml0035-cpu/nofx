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

type WorkspaceTraderSummary struct {
	TraderID               string     `json:"trader_id"`
	TraderName             string     `json:"trader_name"`
	IsRunning              bool       `json:"is_running"`
	AIModel                string     `json:"ai_model"`
	ExchangeID             string     `json:"exchange_id"`
	ExchangeName           string     `json:"exchange_name"`
	SharedAccount          bool       `json:"shared_account"`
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

// workspaceAccountBucket groups the traders that share one exchange account so the
// overview counts that account's equity once. A trader without an exchange_id gets
// a bucket of its own instead of being merged with other exchange-less traders.
type workspaceAccountBucket struct {
	traders     int
	latest      *store.EquitySnapshot
	earliest    *store.EquitySnapshot
	baseline    float64
	hasBaseline bool
}

func workspaceAccountKey(exchangeID, traderID string) string {
	if exchangeID != "" {
		return exchangeID
	}
	return "trader:" + traderID
}

type WorkspaceSummary struct {
	Traders        []WorkspaceTraderSummary   `json:"traders"`
	TotalEquity    float64                    `json:"total_equity"`
	TotalPnL       float64                    `json:"total_pnl"`
	RunningCount   int                        `json:"running_count"`
	TotalPositions int                        `json:"total_positions"`
	AlertCount     int                        `json:"alert_count"`
	Positions      []WorkspacePositionSummary `json:"positions"`
	// EquityAvailable is false when no account has a snapshot; the totals are then not real values.
	EquityAvailable bool `json:"equity_available"`
	// AccountCount counts unique exchange accounts with at least one snapshot. When no
	// account has a snapshot it falls back to the count of unique bound accounts.
	AccountCount int `json:"account_count"`
}

func (tm *TraderManager) SetWorkspaceRuntimeLookup(fn func(traderID string) (WorkspaceTraderRuntime, bool)) {
	if tm == nil {
		return
	}
	tm.mu.Lock()
	tm.workspaceRuntimeLookup = fn
	tm.mu.Unlock()
}

// detachedKeeperRuntime exposes a stopped trader's active protection keeper
// without reporting its AI decision loop as running.
type detachedKeeperRuntime struct {
	WorkspaceTraderRuntime
}

func (d detachedKeeperRuntime) GetStatus() map[string]interface{} {
	src := d.WorkspaceTraderRuntime.GetStatus()
	out := make(map[string]interface{}, len(src)+1)
	for k, v := range src {
		out[k] = v
	}
	out["is_running"] = false
	return out
}

func (tm *TraderManager) LookupWorkspaceRuntime(traderID string) (WorkspaceTraderRuntime, bool) {
	if tm == nil {
		return nil, false
	}
	tm.mu.RLock()
	override := tm.workspaceRuntimeLookup
	keeper, hasKeeper := tm.keepers[traderID]
	at, exists := tm.traders[traderID]
	tm.mu.RUnlock()
	if override != nil {
		if rt, ok := override(traderID); ok && rt != nil {
			return rt, true
		}
	}
	if hasKeeper && keeper.at != nil {
		return detachedKeeperRuntime{WorkspaceTraderRuntime: keeper.at}, true
	}
	if !exists || at == nil {
		return nil, false
	}
	return at, true
}

// BuildWorkspaceSummary aggregates workspace status strictly from DB snapshots and
// in-memory AutoTrader state, guaranteeing zero live exchange REST fan-out. Equity
// and PnL totals are summed per exchange account, not per trader.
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

	exchanges, err := st.Exchange().List(userID)
	if err != nil {
		return nil, fmt.Errorf("list user exchanges: %w", err)
	}
	exchangeByID := make(map[string]*store.Exchange, len(exchanges))
	for _, ex := range exchanges {
		if ex != nil {
			exchangeByID[ex.ID] = ex
		}
	}

	buckets := make(map[string]*workspaceAccountBucket, len(userTraders))
	traderIDs := make([]string, 0, len(userTraders))
	byCreation := make([]*store.Trader, 0, len(userTraders))
	for _, t := range userTraders {
		if t == nil {
			continue
		}
		traderIDs = append(traderIDs, t.ID)
		key := workspaceAccountKey(t.ExchangeID, t.ID)
		if buckets[key] == nil {
			buckets[key] = &workspaceAccountBucket{}
		}
		if t.ExchangeID != "" {
			buckets[key].traders++
		}
		byCreation = append(byCreation, t)
	}
	// The account baseline anchors to its earliest-created trader with a positive initial balance.
	sort.Slice(byCreation, func(i, j int) bool {
		if !byCreation[i].CreatedAt.Equal(byCreation[j].CreatedAt) {
			return byCreation[i].CreatedAt.Before(byCreation[j].CreatedAt)
		}
		return byCreation[i].ID < byCreation[j].ID
	})
	for _, t := range byCreation {
		b := buckets[workspaceAccountKey(t.ExchangeID, t.ID)]
		if !b.hasBaseline && t.InitialBalance > 0 {
			b.baseline = t.InitialBalance
			b.hasBaseline = true
		}
	}

	latestEquity, err := st.Equity().GetLatestByTraderIDs(traderIDs)
	if err != nil {
		return nil, fmt.Errorf("load latest equity snapshots: %w", err)
	}
	earliestEquity, err := st.Equity().GetEarliestByTraderIDs(traderIDs)
	if err != nil {
		return nil, fmt.Errorf("load earliest equity snapshots: %w", err)
	}

	for _, t := range userTraders {
		if t == nil {
			continue
		}
		bucket := buckets[workspaceAccountKey(t.ExchangeID, t.ID)]

		item := WorkspaceTraderSummary{
			TraderID:      t.ID,
			TraderName:    t.Name,
			IsRunning:     t.IsRunning,
			AIModel:       t.AIModelID,
			ExchangeID:    t.ExchangeID,
			SharedAccount: bucket.traders > 1,
			StrategyID:    t.StrategyID,
			StrategyName:  strategyNames[t.StrategyID],
		}
		item.ExchangeName = exchangeByID[t.ExchangeID].DisplayName(t.ExchangeID)
		if item.ExchangeName == "" {
			item.ExchangeName = "未知账户"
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

			if bucket.latest == nil || eq.Timestamp.After(bucket.latest.Timestamp) ||
				(eq.Timestamp.Equal(bucket.latest.Timestamp) && t.ID > bucket.latest.TraderID) {
				bucket.latest = eq
			}
		}
		if eq, ok := earliestEquity[t.ID]; ok && eq != nil {
			if bucket.earliest == nil || eq.Timestamp.Before(bucket.earliest.Timestamp) ||
				(eq.Timestamp.Equal(bucket.earliest.Timestamp) && t.ID < bucket.earliest.TraderID) {
				bucket.earliest = eq
			}
		}

		if item.IsRunning {
			summary.RunningCount++
		}
		if item.SafeMode || item.OpenBlocked || item.ProtectionAlertLevel != "" {
			summary.AlertCount++
		}

		summary.Traders = append(summary.Traders, item)
	}

	// Sorted keys keep the floating-point sum identical across requests.
	accountKeys := make([]string, 0, len(buckets))
	for key := range buckets {
		accountKeys = append(accountKeys, key)
	}
	sort.Strings(accountKeys)
	for _, key := range accountKeys {
		b := buckets[key]
		// Both edges come from separate queries; a concurrent cleanup can leave one missing.
		if b.latest == nil || b.earliest == nil {
			continue
		}
		baseline := b.baseline
		if !b.hasBaseline {
			baseline = b.earliest.Balance
		}
		summary.EquityAvailable = true
		summary.AccountCount++
		summary.TotalEquity += b.latest.TotalEquity
		summary.TotalPnL += b.latest.TotalEquity - baseline
	}
	if !summary.EquityAvailable {
		summary.AccountCount = len(buckets)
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
