package manager

import (
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"nofx/canonical"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

const (
	DefaultWorkspaceHours = 168
	MaxWorkspaceHours     = 24 * 365
	WorkspacePointLimit   = 501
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

// WorkspaceWindow selects a half-open UTC interval. Hours=0 means all history;
// FromMs is used for an explicit assistant interval and overrides Hours.
type WorkspaceWindow struct {
	Hours  int
	FromMs int64
	ToMs   int64
}

type WorkspaceContributionAmount struct {
	Present       bool                    `json:"present"`
	Complete      bool                    `json:"complete"`
	AmountKnown   bool                    `json:"amount_known"`
	State         string                  `json:"state"`
	Net           *string                 `json:"net"`
	KnownSubtotal string                  `json:"known_subtotal"`
	PendingReview bool                    `json:"pending_review,omitempty"`
	Gaps          []store.ContributionGap `json:"gaps"`
}

type WorkspaceCompleteness struct {
	Complete      bool                    `json:"complete"`
	KnownSubtotal string                  `json:"known_subtotal"`
	PendingReview bool                    `json:"pending_review"`
	Gaps          []store.ContributionGap `json:"gaps"`
}

type WorkspaceAccountCoverage struct {
	Covered           int    `json:"covered"`
	Total             int    `json:"total"`
	AccountCount      int    `json:"account_count"`
	Coverage          string `json:"coverage"`
	ColdStartFallback bool   `json:"cold_start_fallback"`
	Unverified        int    `json:"unverified"`
}

type WorkspaceTraderSummary struct {
	TraderID                     string                  `json:"trader_id"`
	TraderName                   string                  `json:"trader_name"`
	IsRunning                    bool                    `json:"is_running"`
	DesiredState                 string                  `json:"desired_state,omitempty"`
	RuntimeStatus                string                  `json:"runtime_status,omitempty"`
	Reason                       string                  `json:"reason,omitempty"`
	RestrictedImpact             string                  `json:"restricted_impact,omitempty"`
	ProtectionMonitorState       string                  `json:"protection_monitor_state,omitempty"`
	AIModel                      string                  `json:"ai_model"`
	ExchangeID                   string                  `json:"exchange_id"`
	ExchangeName                 string                  `json:"exchange_name"`
	SharedAccount                bool                    `json:"shared_account"`
	StrategyID                   string                  `json:"strategy_id"`
	StrategyName                 string                  `json:"strategy_name"`
	Present                      bool                    `json:"present"`
	AmountKnown                  bool                    `json:"amount_known"`
	State                        string                  `json:"state"`
	Net                          *string                 `json:"net"`
	KnownSubtotal                string                  `json:"known_subtotal"`
	Complete                     bool                    `json:"complete"`
	PendingReview                bool                    `json:"pending_review"`
	Gaps                         []store.ContributionGap `json:"gaps"`
	Return                       *float64                `json:"return,omitempty"`
	PositionCount                int                     `json:"position_count"`
	SafeMode                     bool                    `json:"safe_mode"`
	SafeModeReason               string                  `json:"safe_mode_reason,omitempty"`
	ProtectionAlertLevel         string                  `json:"protection_alert_level,omitempty"`
	ProtectionAlertMessage       string                  `json:"protection_alert_message,omitempty"`
	OpenBlocked                  bool                    `json:"open_blocked"`
	OpenBlockReason              string                  `json:"open_block_reason,omitempty"`
	InstanceGeneration           uint64                  `json:"instance_generation,omitempty"`
	KeeperState                  string                  `json:"keeper_state,omitempty"`
	KeeperCheckedAtMs            int64                   `json:"keeper_checked_at_ms,omitempty"`
	CheckInterval                int64                   `json:"check_interval,omitempty"`
	KeeperReason                 string                  `json:"keeper_reason,omitempty"`
	PositionSnapshotKnown        bool                    `json:"position_snapshot_known"`
	PendingIntents               int64                   `json:"pending_intents"`
	PendingStopOps               int64                   `json:"pending_stop_ops"`
	ActiveProtectionReplacements int64                   `json:"active_protection_replacements"`
	QuietStopped                 bool                    `json:"quiet_stopped"`
	AlertReasons                 []types.ProtectionIssue `json:"alert_reasons"`
}

type WorkspacePositionSummary struct {
	LifecycleID                string                  `json:"lifecycle_id,omitempty"`
	AccountKey                 string                  `json:"account_key,omitempty"`
	TraderID                   string                  `json:"trader_id"`
	TraderName                 string                  `json:"trader_name"`
	ExchangeID                 string                  `json:"exchange_id,omitempty"`
	ExchangeName               string                  `json:"exchange_name,omitempty"`
	SharedAccount              bool                    `json:"shared_account"`
	ManagementStatus           string                  `json:"management_status"`
	Manual                     bool                    `json:"manual"`
	Pending                    bool                    `json:"pending"`
	Origin                     string                  `json:"origin,omitempty"`
	Symbol                     string                  `json:"symbol"`
	Side                       string                  `json:"side"`
	Quantity                   float64                 `json:"quantity"`
	EntryPrice                 float64                 `json:"entry_price"`
	Leverage                   int                     `json:"leverage"`
	EntryTime                  int64                   `json:"entry_time"`
	ProtectionStatus           string                  `json:"protection_status"`
	ProtectionCoverageValid    bool                    `json:"protection_coverage_valid"`
	ProtectionCapturedAtMs     int64                   `json:"protection_captured_at_ms,omitempty"`
	ProtectionStaleAfterMs     int64                   `json:"protection_stale_after_ms,omitempty"`
	ProtectionReason           string                  `json:"protection_reason,omitempty"`
	StopLoss                   float64                 `json:"stop_loss"`
	TakeProfit                 float64                 `json:"take_profit"`
	EntryReason                string                  `json:"entry_reason,omitempty"`
	Invalidation               string                  `json:"invalidation,omitempty"`
	PositionQuantity           float64                 `json:"position_quantity"`
	StopLossCoveredQuantity    float64                 `json:"stop_loss_covered_quantity"`
	TakeProfitCoveredQuantity  float64                 `json:"take_profit_covered_quantity"`
	ObservedStopLossPrice      float64                 `json:"observed_stop_loss_price"`
	ObservedTakeProfitPrice    float64                 `json:"observed_take_profit_price"`
	ObservedStopLossQuantity   float64                 `json:"observed_stop_loss_quantity"`
	ObservedTakeProfitQuantity float64                 `json:"observed_take_profit_quantity"`
	Issues                     []types.ProtectionIssue `json:"issues"`
}

type WorkspaceSummary struct {
	From                    string                           `json:"from"`
	To                      string                           `json:"to"`
	Hours                   int                              `json:"hours"`
	Revision                int64                            `json:"revision"`
	AccountCoverage         WorkspaceAccountCoverage         `json:"account_coverage"`
	AccountCount            int                              `json:"account_count"`
	TotalEquity             float64                          `json:"total_equity"`
	TotalPnL                float64                          `json:"total_pnl"`
	EquityAvailable         bool                             `json:"equity_available"`
	TraderContribution      WorkspaceContributionAmount      `json:"trader_contribution"`
	KnownUnattributed       WorkspaceContributionAmount      `json:"known_unattributed"`
	ManualOnly              WorkspaceContributionAmount      `json:"manual_only"`
	ManualIndependent       WorkspaceContributionAmount      `json:"manual_independent"`
	Completeness            WorkspaceCompleteness            `json:"completeness"`
	Conservation            []store.ContributionConservation `json:"conservation"`
	Traders                 []WorkspaceTraderSummary         `json:"traders"`
	RunningCount            int                              `json:"running_count"`
	TotalPositions          int                              `json:"total_positions"`
	ManagedPositionCount    int                              `json:"managed_position_count"`
	ManualPositionCount     int                              `json:"manual_position_count"`
	PendingPositionCount    int                              `json:"pending_position_count"`
	AlertCount              int                              `json:"alert_count"`
	RecoveryAttentionNeeded bool                             `json:"recovery_attention_needed"`
	Positions               []WorkspacePositionSummary       `json:"positions"`
}

type workspaceAccountBucket struct {
	key           string
	accountKey    string
	verified      bool
	traders       []*store.Trader
	latest        *store.EquitySnapshot
	exchangeIDs   map[string]bool
	exchangeNames map[string]string
}

type workspaceReadModel struct {
	userID              string
	window              WorkspaceWindow
	fromMs              int64
	toMs                int64
	revision            int64
	accountKeys         []string
	buckets             map[string]*workspaceAccountBucket
	bucketByTrader      map[string]*workspaceAccountBucket
	traders             []*store.Trader
	traderByID          map[string]*store.Trader
	exchangeByID        map[string]*store.Exchange
	strategyNames       map[string]string
	summary             *WorkspaceSummary
	traderSnapshots     map[string][]store.ContributionSnapshot
	latestByTrader      map[string]*store.EquitySnapshot
	accountGaps         []store.ContributionGap
	accountConservation []store.ContributionConservation
	accountClean        map[string]bool
	accountTraderIDs    map[string]map[string]bool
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

// BuildWorkspaceSummary keeps the original entry point and now uses the 7-day
// workspace default. Callers needing another interval use
// BuildWorkspaceSummaryForWindow.
func BuildWorkspaceSummary(st *store.Store, tm *TraderManager, userID string) (*WorkspaceSummary, error) {
	return BuildWorkspaceSummaryForWindow(st, tm, userID, WorkspaceWindow{Hours: DefaultWorkspaceHours})
}

func BuildWorkspaceSummaryForWindow(st *store.Store, tm *TraderManager, userID string, window WorkspaceWindow) (*WorkspaceSummary, error) {
	model, err := loadWorkspaceReadModel(st, userID, window)
	if err != nil {
		return nil, err
	}
	if err := assembleWorkspaceSummary(st, tm, model); err != nil {
		return nil, err
	}
	return model.summary, nil
}

func workspaceAccountIdentity(exchangeID string, exchange *store.Exchange, traderID string) (key, accountKey string, verified bool) {
	if exchange != nil && strings.TrimSpace(exchange.AccountKey) != "" {
		accountKey = strings.TrimSpace(exchange.AccountKey)
		return "account:" + accountKey, accountKey, true
	}
	if strings.TrimSpace(exchangeID) != "" {
		return "exchange:" + exchangeID, "", false
	}
	return "trader:" + traderID, "", false
}

func workspaceDisplayName(exchange *store.Exchange, fallback string) string {
	if exchange != nil {
		name := exchange.DisplayName(fallback)
		if name != "" {
			return name
		}
	}
	if strings.TrimSpace(fallback) != "" {
		return fallback
	}
	return "未知账户"
}

func workspaceTimeString(ms int64) string {
	if ms <= 0 {
		return "1970-01-01T00:00:00Z"
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339Nano)
}

func workspaceNowMs(requested int64) int64 {
	if requested > 0 {
		return requested
	}
	return time.Now().UTC().UnixMilli()
}

func loadWorkspaceReadModel(st *store.Store, userID string, window WorkspaceWindow) (*workspaceReadModel, error) {
	if st == nil {
		return nil, fmt.Errorf("store is required")
	}
	toMs := workspaceNowMs(window.ToMs)
	fromMs := window.FromMs
	if fromMs <= 0 && window.Hours > 0 {
		fromMs = toMs - int64(window.Hours)*int64(time.Hour/time.Millisecond)
	}

	userTraders, err := st.Trader().List(userID)
	if err != nil {
		return nil, fmt.Errorf("list user traders: %w", err)
	}
	strategies, err := st.Strategy().List(userID)
	if err != nil {
		return nil, fmt.Errorf("list user strategies: %w", err)
	}
	strategyNames := make(map[string]string, len(strategies))
	for _, strategy := range strategies {
		if strategy != nil {
			strategyNames[strategy.ID] = strategy.Name
		}
	}
	exchanges, err := st.Exchange().List(userID)
	if err != nil {
		return nil, fmt.Errorf("list user exchanges: %w", err)
	}
	exchangeByID := make(map[string]*store.Exchange, len(exchanges))
	for _, exchange := range exchanges {
		if exchange != nil {
			exchangeByID[exchange.ID] = exchange
		}
	}

	model := &workspaceReadModel{
		userID:           userID,
		window:           WorkspaceWindow{Hours: window.Hours, FromMs: fromMs, ToMs: toMs},
		fromMs:           fromMs,
		toMs:             toMs,
		buckets:          map[string]*workspaceAccountBucket{},
		bucketByTrader:   map[string]*workspaceAccountBucket{},
		traderByID:       map[string]*store.Trader{},
		exchangeByID:     exchangeByID,
		strategyNames:    strategyNames,
		traderSnapshots:  map[string][]store.ContributionSnapshot{},
		accountClean:     map[string]bool{},
		accountTraderIDs: map[string]map[string]bool{},
	}
	traderIDs := make([]string, 0, len(userTraders))
	exchangeIDs := make([]string, 0, len(exchangeByID))
	for id := range exchangeByID {
		exchangeIDs = append(exchangeIDs, id)
	}
	for _, trader := range userTraders {
		if trader == nil {
			continue
		}
		model.traders = append(model.traders, trader)
		model.traderByID[trader.ID] = trader
		traderIDs = append(traderIDs, trader.ID)
		exchange := exchangeByID[trader.ExchangeID]
		key, accountKey, verified := workspaceAccountIdentity(trader.ExchangeID, exchange, trader.ID)
		bucket := model.buckets[key]
		if bucket == nil {
			bucket = &workspaceAccountBucket{
				key: key, accountKey: accountKey, verified: verified,
				exchangeIDs: map[string]bool{}, exchangeNames: map[string]string{},
			}
			model.buckets[key] = bucket
		}
		bucket.traders = append(bucket.traders, trader)
		if trader.ExchangeID != "" {
			bucket.exchangeIDs[trader.ExchangeID] = true
			bucket.exchangeNames[trader.ExchangeID] = workspaceDisplayName(exchange, trader.ExchangeID)
		}
		model.bucketByTrader[trader.ID] = bucket
	}
	sort.Strings(traderIDs)
	sort.Strings(exchangeIDs)

	accountKeys, err := st.WorkspaceQuery().AccountKeysForUser(userID, traderIDs, exchangeIDs)
	if err != nil {
		return nil, err
	}
	seenAccounts := map[string]bool{}
	for _, key := range accountKeys {
		seenAccounts[key] = true
	}
	for _, bucket := range model.buckets {
		if bucket.accountKey != "" && !seenAccounts[bucket.accountKey] {
			accountKeys = append(accountKeys, bucket.accountKey)
			seenAccounts[bucket.accountKey] = true
		}
	}
	sort.Strings(accountKeys)
	model.accountKeys = accountKeys

	owned := make(map[string]bool, len(traderIDs))
	for _, id := range traderIDs {
		owned[id] = true
	}
	var manualIndependent, manualOnly, unattributed []store.ContributionSnapshot
	for _, accountKey := range accountKeys {
		summary, err := st.Contribution().CalculateReadOnly(store.ContributionRecalcRequest{
			ContributionQuery: store.ContributionQuery{
				AccountKey: accountKey, FromMs: fromMs, ToMs: toMs,
			},
			NowMs: toMs,
		})
		if err != nil {
			return nil, fmt.Errorf("calculate workspace contribution for account %s: %w", accountKey, err)
		}
		model.accountGaps = workspaceMergeGaps(model.accountGaps, summary.Gaps)
		model.accountConservation = append(model.accountConservation, summary.Conservation...)
		model.accountTraderIDs[accountKey] = map[string]bool{}
		clean := len(summary.Gaps) == 0 && !summary.Manual.Present && !summary.Unattributed.Present
		for _, conservation := range summary.Conservation {
			clean = clean && conservation.Complete
		}
		for _, row := range summary.Traders {
			if strings.TrimSpace(row.TraderID) == "" {
				continue
			}
			model.accountTraderIDs[accountKey][row.TraderID] = true
			for _, segment := range row.Segments {
				clean = clean && segment.Complete && segment.AmountKnown
			}
			if owned[row.TraderID] {
				model.traderSnapshots[row.TraderID] = append(model.traderSnapshots[row.TraderID], row.Segments...)
			}
		}
		model.accountClean[accountKey] = clean
		for _, segment := range summary.Manual.Segments {
			if segment.SegmentSource == store.ContributionSourceManualIndependent {
				manualIndependent = append(manualIndependent, segment)
			} else {
				manualOnly = append(manualOnly, segment)
			}
		}
		unattributed = append(unattributed, summary.Unattributed.Segments...)
	}

	if window.Hours == 0 && fromMs <= 0 {
		model.fromMs = workspaceEarliestFromMs(st, traderIDs, model.traderSnapshots, toMs)
		model.window.FromMs = model.fromMs
	}
	if model.fromMs <= 0 {
		model.fromMs = toMs
		model.window.FromMs = model.fromMs
	}
	for traderID := range model.traderSnapshots {
		sort.SliceStable(model.traderSnapshots[traderID], func(i, j int) bool {
			a, b := model.traderSnapshots[traderID][i], model.traderSnapshots[traderID][j]
			if a.AccountKey != b.AccountKey {
				return a.AccountKey < b.AccountKey
			}
			if a.FromMs != b.FromMs {
				return a.FromMs < b.FromMs
			}
			if a.ToMs != b.ToMs {
				return a.ToMs < b.ToMs
			}
			if a.LifecycleID != b.LifecycleID {
				return a.LifecycleID < b.LifecycleID
			}
			return a.SegmentKey < b.SegmentKey
		})
	}

	model.revision, err = st.WorkspaceQuery().QueryRevision(accountKeys, traderIDs)
	if err != nil {
		return nil, err
	}
	model.latestByTrader, err = st.Equity().GetLatestByTraderIDs(traderIDs)
	if err != nil {
		return nil, fmt.Errorf("load latest workspace equity: %w", err)
	}

	model.summary = &WorkspaceSummary{
		From:              workspaceTimeString(model.fromMs),
		To:                workspaceTimeString(model.toMs),
		Hours:             window.Hours,
		Revision:          model.revision,
		Conservation:      append([]store.ContributionConservation{}, model.accountConservation...),
		Traders:           make([]WorkspaceTraderSummary, 0, len(model.traders)),
		Positions:         make([]WorkspacePositionSummary, 0),
		ManualIndependent: workspaceAmountFromSnapshots(manualIndependent, ""),
		ManualOnly:        workspaceAmountFromSnapshots(manualOnly, ""),
		KnownUnattributed: workspaceAmountFromSnapshots(unattributed, store.ContributionStateKnownUnattributed),
	}
	return model, nil
}

func workspaceEarliestFromMs(st *store.Store, traderIDs []string, snapshots map[string][]store.ContributionSnapshot, fallback int64) int64 {
	var earliest int64
	for _, segments := range snapshots {
		for _, segment := range segments {
			if segment.FromMs > 0 && (earliest == 0 || segment.FromMs < earliest) {
				earliest = segment.FromMs
			}
		}
	}
	if equity, err := st.Equity().GetEarliestByTraderIDs(traderIDs); err == nil {
		for _, snapshot := range equity {
			if snapshot == nil || snapshot.Timestamp.IsZero() {
				continue
			}
			ms := snapshot.Timestamp.UTC().UnixMilli()
			if earliest == 0 || ms < earliest {
				earliest = ms
			}
		}
	}
	if earliest == 0 {
		return fallback
	}
	return earliest
}

func assembleWorkspaceSummary(st *store.Store, tm *TraderManager, model *workspaceReadModel) error {
	summary := model.summary
	summary.Conservation = append([]store.ContributionConservation{}, model.accountConservation...)

	bucketKeys := make([]string, 0, len(model.buckets))
	for key := range model.buckets {
		bucketKeys = append(bucketKeys, key)
	}
	sort.Strings(bucketKeys)
	covered := 0
	unverified := 0
	for _, key := range bucketKeys {
		bucket := model.buckets[key]
		if !bucket.verified {
			unverified++
		}
		for _, trader := range bucket.traders {
			latest := model.latestByTrader[trader.ID]
			if latest == nil {
				continue
			}
			if bucket.latest == nil ||
				latest.Timestamp.After(bucket.latest.Timestamp) ||
				(latest.Timestamp.Equal(bucket.latest.Timestamp) && latest.ID > bucket.latest.ID) {
				bucket.latest = latest
			}
		}
		if bucket.latest != nil {
			covered++
			summary.TotalEquity += bucket.latest.TotalEquity
		}
	}
	summary.EquityAvailable = covered > 0
	summary.AccountCount = covered
	if covered == 0 {
		summary.AccountCount = len(model.buckets)
	}
	summary.AccountCoverage = WorkspaceAccountCoverage{
		Covered:           covered,
		Total:             len(model.buckets),
		AccountCount:      summary.AccountCount,
		Coverage:          fmt.Sprintf("%d/%d", covered, len(model.buckets)),
		ColdStartFallback: covered == 0 && len(model.buckets) > 0,
		Unverified:        unverified,
	}

	positions, err := buildWorkspacePositions(st, tm, model)
	if err != nil {
		return err
	}
	summary.Positions = positions
	summary.TotalPositions = len(positions)
	positionCounts := map[string]int{}
	for _, position := range positions {
		switch {
		case position.Pending:
			summary.PendingPositionCount++
		case position.Manual:
			summary.ManualPositionCount++
		default:
			summary.ManagedPositionCount++
			if position.TraderID != "" {
				positionCounts[position.TraderID]++
			}
		}
	}

	recoveryStateByTrader := map[string]store.RecoveryState{}
	if states, rsErr := st.Recovery().ListStatesByUser(model.userID); rsErr == nil {
		for _, rs := range states {
			recoveryStateByTrader[rs.TraderID] = rs
		}
	}
	for _, trader := range model.traders {
		bucket := model.bucketByTrader[trader.ID]
		item := WorkspaceTraderSummary{
			TraderID:      trader.ID,
			TraderName:    trader.Name,
			IsRunning:     trader.IsRunning,
			DesiredState:  trader.DesiredState,
			RuntimeStatus: trader.RuntimeStatus,
			Reason:        trader.Reason,
			AIModel:       trader.AIModelID,
			ExchangeID:    trader.ExchangeID,
			ExchangeName:  workspaceDisplayName(model.exchangeByID[trader.ExchangeID], trader.ExchangeID),
			SharedAccount: bucket != nil && len(bucket.traders) > 1,
			StrategyID:    trader.StrategyID,
			StrategyName:  model.strategyNames[trader.StrategyID],
			PositionCount: positionCounts[trader.ID],
		}
		if rs, ok := recoveryStateByTrader[trader.ID]; ok {
			if item.Reason == "" {
				item.Reason = rs.Reason
			}
			item.RestrictedImpact = rs.Impact
		}
		if item.RestrictedImpact == "" && (item.RuntimeStatus == store.TraderRuntimeRestricted || item.RuntimeStatus == store.TraderRuntimeFailed) {
			scope := trader.ID
			if bucket != nil && bucket.accountKey != "" {
				scope = bucket.accountKey
			}
			item.RestrictedImpact = scope + ":new_risk"
		}
		amount := workspaceAmountFromSnapshots(model.traderSnapshots[trader.ID], "")
		item.Present = amount.Present
		item.AmountKnown = amount.AmountKnown
		item.State = amount.State
		item.Net = amount.Net
		item.KnownSubtotal = amount.KnownSubtotal
		item.Complete = amount.Complete
		item.PendingReview = amount.PendingReview
		item.Gaps = amount.Gaps

		if tm != nil {
			if rt, ok := tm.LookupWorkspaceRuntime(trader.ID); ok && rt != nil {
				if status := rt.GetStatus(); status != nil {
					if running, ok := status["is_running"].(bool); ok {
						item.IsRunning = running
					}
				}
			}
			accountKey := ""
			if ex := model.exchangeByID[trader.ExchangeID]; ex != nil {
				accountKey = strings.TrimSpace(ex.AccountKey)
			}
			BuildTraderProtectionRuntime(st, tm, trader, accountKey, item.PositionCount, item.IsRunning, tm.nowMs(), true).applyToSummary(&item)
		} else {
			item.ProtectionMonitorState = "unknown"
			item.AlertReasons = []types.ProtectionIssue{}
		}

		if item.RuntimeStatus == store.TraderRuntimeRunning {
			summary.RunningCount++
		}
		if tm != nil {
			if kt, ok := tm.keeperTelemetryAt(trader.ID, tm.nowMs()); ok {
				item.InstanceGeneration = kt.InstanceGeneration
				item.KeeperState = kt.KeeperState
				item.KeeperCheckedAtMs = kt.KeeperCheckedAtMs
				item.CheckInterval = kt.CheckInterval
				item.KeeperReason = kt.KeeperReason
			}
		}
		if item.SafeMode || item.OpenBlocked || item.ProtectionAlertLevel != "" {
			summary.AlertCount++
		}
		summary.Traders = append(summary.Traders, item)
	}

	sort.Slice(summary.Traders, func(i, j int) bool {
		a, b := summary.Traders[i], summary.Traders[j]
		aRank, bRank := workspaceRuntimeStatusRank(a.RuntimeStatus), workspaceRuntimeStatusRank(b.RuntimeStatus)
		if aRank != bRank {
			return aRank < bRank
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

	amounts := make([]WorkspaceContributionAmount, 0, len(summary.Traders))
	for _, trader := range summary.Traders {
		amounts = append(amounts, WorkspaceContributionAmount{
			Present: trader.Present, Complete: trader.Complete, AmountKnown: trader.AmountKnown,
			State: trader.State, Net: trader.Net, KnownSubtotal: trader.KnownSubtotal,
			PendingReview: trader.PendingReview, Gaps: trader.Gaps,
		})
	}
	summary.TraderContribution = workspaceAggregateAmounts(amounts)
	summary.TotalPnL = workspaceAmountFloat(summary.TraderContribution)

	summary.Completeness = workspaceBuildCompleteness(model, summary)
	recovery, err := BuildWorkspaceRecovery(st, tm, model.userID)
	if err != nil {
		return fmt.Errorf("build workspace recovery attention: %w", err)
	}
	var pendingStopCount int64
	if err := st.GormDB().Model(&store.StopOperation{}).
		Where("user_id = ? AND status IN ?", model.userID, []string{store.StopOperationPending, store.StopOperationSevere}).
		Count(&pendingStopCount).Error; err != nil {
		return fmt.Errorf("count pending stop operations: %w", err)
	}
	summary.RecoveryAttentionNeeded = recovery.Status != "ready" || pendingStopCount > 0
	return nil
}

func workspaceRuntimeStatusRank(status string) int {
	switch status {
	case store.TraderRuntimeRunning:
		return 0
	case store.TraderRuntimeRecovering:
		return 1
	case store.TraderRuntimeRestricted:
		return 2
	case store.TraderRuntimeFailed:
		return 3
	default:
		return 4
	}
}

func workspaceMergeGaps(existing, more []store.ContributionGap) []store.ContributionGap {
	seen := map[string]bool{}
	out := make([]store.ContributionGap, 0, len(existing)+len(more))
	for _, gap := range existing {
		key := gap.Code + "\x1f" + gap.EvidenceID
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, gap)
	}
	for _, gap := range more {
		key := gap.Code + "\x1f" + gap.EvidenceID
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, gap)
	}
	return out
}

func workspaceParsedRat(raw string) (*big.Rat, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return new(big.Rat), false
	}
	value, ok := new(big.Rat).SetString(raw)
	if !ok {
		return new(big.Rat), false
	}
	return value, true
}

func workspaceFormatRat(value *big.Rat) string {
	if value == nil || value.Sign() == 0 {
		return "0"
	}
	text := value.FloatString(18)
	text = strings.TrimRight(text, "0")
	text = strings.TrimRight(text, ".")
	if text == "" || text == "-0" {
		return "0"
	}
	return text
}

func workspaceZeroAmount() WorkspaceContributionAmount {
	zero := "0"
	return WorkspaceContributionAmount{
		Present: false, Complete: true, AmountKnown: true,
		State: store.ContributionStateKnownZero, Net: &zero,
		KnownSubtotal: "0", Gaps: []store.ContributionGap{},
	}
}

func workspaceAmountFromSnapshots(segments []store.ContributionSnapshot, unattributedState string) WorkspaceContributionAmount {
	if len(segments) == 0 {
		return workspaceZeroAmount()
	}
	amount := WorkspaceContributionAmount{
		Present: true, Complete: true, AmountKnown: true,
		KnownSubtotal: "0", Gaps: []store.ContributionGap{},
	}
	total := new(big.Rat)
	allUnattributed := true
	unknown := false
	for _, segment := range segments {
		amount.PendingReview = amount.PendingReview || segment.PendingReview
		amount.Gaps = workspaceMergeGaps(amount.Gaps, segment.Gaps)
		if !segment.Complete {
			amount.Complete = false
		}
		if !segment.AmountKnown {
			unknown = true
			amount.Complete = false
			allUnattributed = false
			continue
		}
		value, ok := workspaceParsedRat(segment.Net)
		if !ok || strings.TrimSpace(segment.Net) == "" {
			unknown = true
			amount.Complete = false
			allUnattributed = false
			continue
		}
		total.Add(total, value)
		if segment.State != store.ContributionStateKnownUnattributed {
			allUnattributed = false
		}
	}
	amount.KnownSubtotal = workspaceFormatRat(total)
	if unknown {
		amount.AmountKnown = false
		amount.State = store.ContributionStateUnknown
		amount.Net = nil
		return amount
	}
	net := workspaceFormatRat(total)
	amount.Net = &net
	switch {
	case unattributedState == store.ContributionStateKnownUnattributed && allUnattributed:
		amount.State = store.ContributionStateKnownUnattributed
	case total.Sign() == 0:
		amount.State = store.ContributionStateKnownZero
	default:
		amount.State = store.ContributionStateKnown
	}
	if len(amount.Gaps) > 0 {
		amount.Complete = false
	}
	return amount
}

func workspaceAggregateAmounts(amounts []WorkspaceContributionAmount) WorkspaceContributionAmount {
	if len(amounts) == 0 {
		return workspaceZeroAmount()
	}
	aggregate := WorkspaceContributionAmount{
		Present: true, Complete: true, AmountKnown: true,
		KnownSubtotal: "0", Gaps: []store.ContributionGap{},
	}
	knownTotal := new(big.Rat)
	unknown := false
	for _, amount := range amounts {
		aggregate.Present = aggregate.Present || amount.Present
		aggregate.PendingReview = aggregate.PendingReview || amount.PendingReview
		aggregate.Gaps = workspaceMergeGaps(aggregate.Gaps, amount.Gaps)
		if !amount.Complete {
			aggregate.Complete = false
		}
		if !amount.AmountKnown || amount.Net == nil {
			unknown = true
			aggregate.Complete = false
			if value, ok := workspaceParsedRat(amount.KnownSubtotal); ok {
				knownTotal.Add(knownTotal, value)
			}
			continue
		}
		value, ok := workspaceParsedRat(*amount.Net)
		if !ok {
			unknown = true
			aggregate.Complete = false
			continue
		}
		knownTotal.Add(knownTotal, value)
	}
	aggregate.KnownSubtotal = workspaceFormatRat(knownTotal)
	if unknown {
		aggregate.AmountKnown = false
		aggregate.State = store.ContributionStateUnknown
		aggregate.Net = nil
		return aggregate
	}
	net := workspaceFormatRat(knownTotal)
	aggregate.Net = &net
	if knownTotal.Sign() == 0 {
		aggregate.State = store.ContributionStateKnownZero
	} else {
		aggregate.State = store.ContributionStateKnown
	}
	return aggregate
}

func workspaceAmountFloat(amount WorkspaceContributionAmount) float64 {
	raw := amount.KnownSubtotal
	if amount.Net != nil {
		raw = *amount.Net
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0
	}
	return value
}

func workspaceBuildCompleteness(model *workspaceReadModel, summary *WorkspaceSummary) WorkspaceCompleteness {
	complete := true
	pending := false
	gaps := append([]store.ContributionGap{}, model.accountGaps...)
	for _, conservation := range model.accountConservation {
		complete = complete && conservation.Complete
		gaps = workspaceMergeGaps(gaps, conservation.Gaps)
	}
	for _, trader := range summary.Traders {
		complete = complete && trader.Complete
		pending = pending || trader.PendingReview
		gaps = workspaceMergeGaps(gaps, trader.Gaps)
	}
	for _, amount := range []WorkspaceContributionAmount{
		summary.TraderContribution, summary.KnownUnattributed,
		summary.ManualOnly, summary.ManualIndependent,
	} {
		complete = complete && amount.Complete
		pending = pending || amount.PendingReview
		gaps = workspaceMergeGaps(gaps, amount.Gaps)
	}
	return WorkspaceCompleteness{
		Complete: complete, KnownSubtotal: summary.TraderContribution.KnownSubtotal,
		PendingReview: pending, Gaps: gaps,
	}
}

func buildWorkspacePositions(st *store.Store, tm *TraderManager, model *workspaceReadModel) ([]WorkspacePositionSummary, error) {
	traderIDs := make([]string, 0, len(model.traders))
	for _, trader := range model.traders {
		traderIDs = append(traderIDs, trader.ID)
	}
	sources, err := st.WorkspaceQuery().OpenPositionSources(model.accountKeys, traderIDs)
	if err != nil {
		return nil, err
	}
	type positionCandidate struct {
		summary WorkspacePositionSummary
		rank    int64
		live    bool
		lc      *store.PositionLifecycle
		pos     *store.TraderPosition
	}
	candidates := map[string]*positionCandidate{}
	lifecycleOpenKey := map[string]*store.PositionLifecycle{}
	lifecycleByID := map[string]*store.PositionLifecycle{}
	for i := range sources.Lifecycles {
		lifecycle := &sources.Lifecycles[i]
		lifecycleByID[lifecycle.ID] = lifecycle
		bucket := model.bucketByAccountKey(lifecycle.AccountKey)
		if bucket == nil {
			continue
		}
		openKey := bucket.key + "\x1f" + canonical.Symbol(lifecycle.Contract) + "\x1f" +
			strings.ToLower(canonical.Side(lifecycle.Side))
		lifecycleOpenKey[openKey] = lifecycle
	}
	periodByLifecycle := map[string]store.PositionManagementPeriod{}
	for _, period := range sources.Periods {
		if _, exists := periodByLifecycle[period.LifecycleID]; !exists {
			periodByLifecycle[period.LifecycleID] = period
		}
	}

	for i := range sources.Lifecycles {
		lifecycle := &sources.Lifecycles[i]
		bucket := model.bucketByAccountKey(lifecycle.AccountKey)
		if bucket == nil {
			continue
		}
		period := periodByLifecycle[lifecycle.ID]
		managerID := period.TraderID
		if managerID == "" {
			managerID = lifecycle.ManagerTraderID
		}
		manager := model.traderByID[managerID]
		pending := lifecycle.ConflictPending || lifecycle.PendingChoice != "" || !lifecycle.ExposureKnown
		manual := lifecycle.Restriction == store.LifecycleRestrictionManualOnly ||
			(managerID == "" && lifecycle.Origin == store.LifecycleOriginManual)
		if managerID == "" && !pending && !manual {
			pending = true
		}
		status := "trader"
		if pending {
			status = "pending"
			manual = false
		} else if manual {
			status = "manual"
		}
		if status == "trader" && manager == nil {
			status = "pending"
			pending = true
		}
		if manager == nil {
			managerID = ""
		}
		exchangeID := firstWorkspaceExchangeID(bucket)
		if manager != nil && manager.ExchangeID != "" {
			exchangeID = manager.ExchangeID
		}
		exchangeName := workspaceDisplayName(model.exchangeByID[exchangeID], bucketDisplayFallback(bucket))
		entry := WorkspacePositionSummary{
			LifecycleID: lifecycle.ID, AccountKey: bucket.accountKey,
			TraderID: managerID, TraderName: workspaceTraderName(manager),
			ExchangeID: exchangeID, ExchangeName: exchangeName,
			SharedAccount:    len(bucket.traders) > 1,
			ManagementStatus: status, Manual: status == "manual", Pending: status == "pending",
			Origin: lifecycle.Origin, Symbol: canonical.Symbol(lifecycle.Contract),
			Side:     strings.ToLower(canonical.Side(lifecycle.Side)),
			Quantity: lifecycle.Quantity, EntryPrice: lifecycle.EntryPrice, Leverage: 1,
			EntryTime: lifecycle.StartAt,
		}
		applyWorkspaceProtection(tm, managerID, &entry)
		key := "lc:" + lifecycle.ID
		candidates[key] = &positionCandidate{summary: entry, live: true, lc: lifecycle}
	}

	for i := range sources.Positions {
		position := &sources.Positions[i]
		bucket := model.bucketByTrader[position.TraderID]
		if bucket == nil {
			bucket = model.accountBucketForExchange(position.ExchangeID, position.TraderID)
		}
		symbol := canonical.Symbol(position.Symbol)
		side := strings.ToLower(canonical.Side(position.Side))
		openKey := bucket.key + "\x1f" + symbol + "\x1f" + side
		if lifecycle := lifecycleOpenKey[openKey]; lifecycle != nil {
			if candidate := candidates["lc:"+lifecycle.ID]; candidate != nil {
				candidate.pos = position
				if position.Leverage > 0 {
					candidate.summary.Leverage = position.Leverage
				}
				candidate.summary.EntryReason = position.EntryReason
				candidate.summary.Invalidation = position.Invalidation
			}
			continue
		}
		// Without a lifecycle row, one real account cannot hold two current
		// positions with the same contract and side at once. Entry IDs/times
		// may differ after a handover, so they cannot be the de-dupe key.
		key := "pos:" + bucket.key + "\x1f" + symbol + "\x1f" + side
		rank := position.UpdatedAt
		if rank == 0 {
			rank = position.ID
		}
		if existing := candidates[key]; existing != nil && existing.rank >= rank {
			continue
		}
		manual := strings.Contains(strings.ToLower(position.Source), "manual")
		pending := strings.EqualFold(position.Status, "PENDING") || strings.EqualFold(position.Source, "pending")
		status := "trader"
		if pending {
			status = "pending"
		} else if manual {
			status = "manual"
		}
		entry := WorkspacePositionSummary{
			LifecycleID: "", AccountKey: bucket.accountKey,
			TraderID: position.TraderID, TraderName: workspaceTraderName(model.traderByID[position.TraderID]),
			ExchangeID:       position.ExchangeID,
			ExchangeName:     workspaceDisplayName(model.exchangeByID[position.ExchangeID], bucketDisplayFallback(bucket)),
			SharedAccount:    len(bucket.traders) > 1,
			ManagementStatus: status, Manual: status == "manual", Pending: status == "pending",
			Origin: position.Source, Symbol: symbol, Side: side,
			Quantity: position.Quantity, EntryPrice: position.EntryPrice,
			Leverage: position.Leverage, EntryTime: position.EntryTime,
			EntryReason: position.EntryReason, Invalidation: position.Invalidation,
		}
		applyWorkspaceProtection(tm, position.TraderID, &entry)
		candidates[key] = &positionCandidate{summary: entry, rank: rank, pos: position}
	}

	positions := make([]WorkspacePositionSummary, 0, len(candidates))
	for _, candidate := range candidates {
		positions = append(positions, candidate.summary)
	}
	sort.Slice(positions, func(i, j int) bool {
		a, b := positions[i], positions[j]
		if a.EntryTime != b.EntryTime {
			return a.EntryTime > b.EntryTime
		}
		if a.TraderID != b.TraderID {
			return a.TraderID < b.TraderID
		}
		if a.Symbol != b.Symbol {
			return a.Symbol < b.Symbol
		}
		if a.Side != b.Side {
			return a.Side < b.Side
		}
		return a.LifecycleID < b.LifecycleID
	})
	return positions, nil
}

func (m *workspaceReadModel) bucketByAccountKey(accountKey string) *workspaceAccountBucket {
	if accountKey == "" {
		return nil
	}
	for _, bucket := range m.buckets {
		if bucket.accountKey == accountKey {
			return bucket
		}
	}
	return nil
}

func (m *workspaceReadModel) accountBucketForExchange(exchangeID, traderID string) *workspaceAccountBucket {
	if bucket := m.bucketByTrader[traderID]; bucket != nil {
		return bucket
	}
	for _, bucket := range m.buckets {
		if exchangeID != "" && bucket.exchangeIDs[exchangeID] {
			return bucket
		}
	}
	return &workspaceAccountBucket{
		key: "trader:" + traderID, traders: []*store.Trader{m.traderByID[traderID]},
		exchangeIDs: map[string]bool{}, exchangeNames: map[string]string{},
	}
}

func workspaceTraderName(trader *store.Trader) string {
	if trader == nil {
		return ""
	}
	return trader.Name
}

func firstWorkspaceExchangeID(bucket *workspaceAccountBucket) string {
	ids := make([]string, 0, len(bucket.exchangeIDs))
	for id := range bucket.exchangeIDs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}

func firstWorkspaceExchangeName(bucket *workspaceAccountBucket) string {
	id := firstWorkspaceExchangeID(bucket)
	if id == "" {
		return "未知账户"
	}
	if name := bucket.exchangeNames[id]; name != "" {
		return name
	}
	return id
}

func bucketDisplayFallback(bucket *workspaceAccountBucket) string {
	name := firstWorkspaceExchangeName(bucket)
	if name == "未知账户" {
		return ""
	}
	return name
}

func applyWorkspaceProtection(tm *TraderManager, traderID string, entry *WorkspacePositionSummary) {
	if entry == nil {
		return
	}
	entry.ProtectionStatus = string(types.ProtectionStatusNotCaptured)
	entry.PositionQuantity = entry.Quantity
	entry.Issues = []types.ProtectionIssue{}
	if tm == nil || traderID == "" {
		return
	}
	runtime, ok := tm.LookupWorkspaceRuntime(traderID)
	if !ok {
		return
	}
	snapshots := runtime.EffectiveProtectionSnapshots()
	if len(snapshots) == 0 {
		return
	}
	snap, ok := snapshots[entry.Symbol+"_"+entry.Side]
	if !ok {
		return
	}
	if snap.Status != "" {
		entry.ProtectionStatus = string(snap.Status)
	}
	entry.StopLoss = snap.StopLoss
	entry.TakeProfit = snap.TakeProfit
	entry.ProtectionCoverageValid = snap.CoverageValid
	entry.ProtectionCapturedAtMs = snap.CapturedAtMs
	entry.ProtectionStaleAfterMs = snap.StaleAfterMs
	entry.ProtectionReason = snap.Reason
	if snap.PositionQuantity > 0 {
		entry.PositionQuantity = snap.PositionQuantity
	}
	entry.StopLossCoveredQuantity = snap.StopLossCoveredQuantity
	entry.TakeProfitCoveredQuantity = snap.TakeProfitCoveredQuantity
	entry.ObservedStopLossPrice = snap.ObservedStopLossPrice
	entry.ObservedTakeProfitPrice = snap.ObservedTakeProfitPrice
	entry.ObservedStopLossQuantity = snap.ObservedStopLossQuantity
	entry.ObservedTakeProfitQuantity = snap.ObservedTakeProfitQuantity
	if snap.Issues != nil {
		entry.Issues = snap.Issues
	}
}

type WorkspaceContributionPoint struct {
	Timestamp string `json:"timestamp"`
	Net       string `json:"net"`
}

type WorkspaceContributionSegment struct {
	Start         string                       `json:"start"`
	End           string                       `json:"end"`
	AccountKey    string                       `json:"account_key,omitempty"`
	ExchangeID    string                       `json:"exchange_id,omitempty"`
	ExchangeName  string                       `json:"exchange_name,omitempty"`
	SharedAccount bool                         `json:"shared_account"`
	Complete      bool                         `json:"complete"`
	AmountKnown   bool                         `json:"amount_known"`
	State         string                       `json:"state"`
	Net           string                       `json:"net"`
	KnownSubtotal string                       `json:"known_subtotal"`
	Gaps          []store.ContributionGap      `json:"gaps"`
	Points        []WorkspaceContributionPoint `json:"points"`
}

type WorkspaceTraderContributionSeries struct {
	TraderID      string                         `json:"trader_id"`
	TraderName    string                         `json:"trader_name"`
	ExchangeID    string                         `json:"exchange_id,omitempty"`
	ExchangeName  string                         `json:"exchange_name,omitempty"`
	SharedAccount bool                           `json:"shared_account"`
	Complete      bool                           `json:"complete"`
	AmountKnown   bool                           `json:"amount_known"`
	State         string                         `json:"state"`
	Net           *string                        `json:"net"`
	KnownSubtotal string                         `json:"known_subtotal"`
	Return        *float64                       `json:"return,omitempty"`
	Start         *string                        `json:"start"`
	End           *string                        `json:"end"`
	Gaps          []store.ContributionGap        `json:"gaps"`
	Segments      []WorkspaceContributionSegment `json:"segments"`
}

type WorkspaceEquityHistoryBatchResponse struct {
	From          string                                       `json:"from"`
	To            string                                       `json:"to"`
	Hours         int                                          `json:"hours"`
	Revision      int64                                        `json:"revision"`
	Count         int                                          `json:"count"`
	Complete      bool                                         `json:"complete"`
	KnownSubtotal string                                       `json:"known_subtotal"`
	PendingReview bool                                         `json:"pending_review"`
	Gaps          []store.ContributionGap                      `json:"gaps"`
	Traders       map[string]WorkspaceTraderContributionSeries `json:"traders"`
}

type WorkspaceRevisionConflict struct {
	Revision int64 `json:"revision"`
}

// BuildWorkspaceEquityHistoryBatchForWindow reads the same account-scoped
// revision model as BuildWorkspaceSummary, filters only after account-level
// calculation, and returns full series per selected trader.
func BuildWorkspaceEquityHistoryBatchForWindow(
	st *store.Store,
	tm *TraderManager,
	userID string,
	selectedTraderIDs []string,
	window WorkspaceWindow,
	expectedRevision *int64,
) (*WorkspaceEquityHistoryBatchResponse, *WorkspaceRevisionConflict, error) {
	model, err := loadWorkspaceReadModel(st, userID, window)
	if err != nil {
		return nil, nil, err
	}
	if expectedRevision != nil && *expectedRevision != model.revision {
		return nil, &WorkspaceRevisionConflict{Revision: model.revision}, nil
	}
	selected := append([]string{}, selectedTraderIDs...)
	if len(selected) == 0 {
		for _, trader := range model.traders {
			if trader != nil {
				selected = append(selected, trader.ID)
			}
		}
		sort.Strings(selected)
	}
	selected = workspaceUniqueSorted(selected)

	response := &WorkspaceEquityHistoryBatchResponse{
		From:          workspaceTimeString(model.fromMs),
		To:            workspaceTimeString(model.toMs),
		Hours:         window.Hours,
		Revision:      model.revision,
		Traders:       make(map[string]WorkspaceTraderContributionSeries, len(selected)),
		Gaps:          []store.ContributionGap{},
		KnownSubtotal: "0",
	}
	amounts := make([]WorkspaceContributionAmount, 0, len(selected))
	for _, traderID := range selected {
		trader := model.traderByID[traderID]
		if trader == nil {
			continue
		}
		snapshots := model.traderSnapshots[traderID]
		amount := workspaceAmountFromSnapshots(snapshots, "")
		segments, seriesGaps, start, end := workspaceContributionSegments(model, traderID, snapshots, amount)
		bucket := model.bucketByTrader[traderID]
		exchangeName := ""
		shared := false
		exchangeID := trader.ExchangeID
		if bucket != nil {
			shared = len(bucket.traders) > 1
			if bucket != nil && len(bucket.exchangeNames) > 0 {
				exchangeName = firstWorkspaceExchangeName(bucket)
			}
		}
		if exchangeName == "" {
			exchangeName = workspaceDisplayName(model.exchangeByID[exchangeID], exchangeID)
		}
		series := WorkspaceTraderContributionSeries{
			TraderID: trader.ID, TraderName: trader.Name,
			ExchangeID: exchangeID, ExchangeName: exchangeName,
			SharedAccount: shared, Complete: amount.Complete,
			AmountKnown: amount.AmountKnown, State: amount.State,
			Net: amount.Net, KnownSubtotal: amount.KnownSubtotal,
			Start: start, End: end, Gaps: workspaceMergeGaps(amount.Gaps, seriesGaps),
			Segments: segments,
		}
		series.Return = workspaceExclusivePrincipalReturn(st, model, traderID, amount, snapshots)
		response.Traders[traderID] = series
		response.Count++
		amounts = append(amounts, WorkspaceContributionAmount{
			Present: amount.Present, Complete: amount.Complete, AmountKnown: amount.AmountKnown,
			State: amount.State, Net: amount.Net, KnownSubtotal: amount.KnownSubtotal,
			PendingReview: amount.PendingReview, Gaps: series.Gaps,
		})
		response.Gaps = workspaceMergeGaps(response.Gaps, series.Gaps)
		response.PendingReview = response.PendingReview || amount.PendingReview
	}
	total := workspaceAggregateAmounts(amounts)
	response.Complete = total.Complete && len(response.Gaps) == 0
	response.KnownSubtotal = total.KnownSubtotal
	return response, nil, nil
}

func workspaceUniqueSorted(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

type workspaceSegmentAccumulator struct {
	accountKey    string
	exchangeID    string
	exchangeName  string
	sharedAccount bool
	startMs       int64
	endMs         int64
	additions     map[int64]*big.Rat
}

func workspaceContributionSegments(
	model *workspaceReadModel,
	traderID string,
	snapshots []store.ContributionSnapshot,
	amount WorkspaceContributionAmount,
) ([]WorkspaceContributionSegment, []store.ContributionGap, *string, *string) {
	gaps := []store.ContributionGap{}
	if len(snapshots) == 0 {
		if amount.AmountKnown && amount.Net != nil {
			bucket := model.bucketByTrader[traderID]
			segments := []WorkspaceContributionSegment{}
			if value, ok := workspaceParsedRat(*amount.Net); ok && value.Sign() == 0 {
				segment := workspaceZeroSegment(model, traderID, bucket)
				segments = append(segments, segment)
			}
			start, end := workspaceSeriesEndpoints(segments)
			return segments, gaps, start, end
		}
		return nil, gaps, nil, nil
	}
	sorted := append([]store.ContributionSnapshot{}, snapshots...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.FromMs != b.FromMs {
			return a.FromMs < b.FromMs
		}
		if a.ToMs != b.ToMs {
			return a.ToMs < b.ToMs
		}
		if a.AccountKey != b.AccountKey {
			return a.AccountKey < b.AccountKey
		}
		return a.SegmentKey < b.SegmentKey
	})

	var accumulators []*workspaceSegmentAccumulator
	var current *workspaceSegmentAccumulator
	for _, snapshot := range sorted {
		gaps = workspaceMergeGaps(gaps, snapshot.Gaps)
		net, ok := workspaceParsedRat(snapshot.Net)
		if !snapshot.AmountKnown || !snapshot.Complete || snapshot.Net == "" || !ok {
			current = nil
			continue
		}
		bucket := model.bucketByAccountKey(snapshot.AccountKey)
		if bucket == nil {
			bucket = model.bucketByTrader[traderID]
		}
		accountKey := snapshot.AccountKey
		exchangeID := snapshot.ExchangeID
		shared := false
		if bucket != nil {
			if accountKey == "" {
				accountKey = bucket.accountKey
			}
			if exchangeID == "" {
				exchangeID = firstWorkspaceExchangeID(bucket)
			}
			shared = len(bucket.traders) > 1
		}
		exchangeName := workspaceDisplayName(model.exchangeByID[exchangeID], exchangeID)
		if bucket != nil {
			if fallback := bucket.exchangeNames[exchangeID]; fallback != "" {
				exchangeName = fallback
			}
		}
		if current == nil || current.accountKey != accountKey || snapshot.FromMs > current.endMs {
			current = &workspaceSegmentAccumulator{
				accountKey: accountKey, exchangeID: exchangeID, exchangeName: exchangeName,
				sharedAccount: shared, startMs: snapshot.FromMs, endMs: snapshot.ToMs,
				additions: map[int64]*big.Rat{},
			}
			accumulators = append(accumulators, current)
		}
		if snapshot.ToMs > current.endMs {
			current.endMs = snapshot.ToMs
		}
		if snapshot.FromMs < current.startMs {
			current.startMs = snapshot.FromMs
		}
		if current.additions[snapshot.ToMs] == nil {
			current.additions[snapshot.ToMs] = new(big.Rat)
		}
		current.additions[snapshot.ToMs].Add(current.additions[snapshot.ToMs], net)
	}
	segments := make([]WorkspaceContributionSegment, 0, len(accumulators))
	for _, accumulator := range accumulators {
		segment := workspaceAccumulatorToSegment(accumulator)
		segments = append(segments, segment)
	}
	if len(segments) == 0 && amount.AmountKnown && amount.Net != nil {
		bucket := model.bucketByTrader[traderID]
		if value, ok := workspaceParsedRat(*amount.Net); ok && value.Sign() == 0 {
			segments = append(segments, workspaceZeroSegment(model, traderID, bucket))
		}
	}
	sort.SliceStable(segments, func(i, j int) bool {
		if segments[i].Start != segments[j].Start {
			return segments[i].Start < segments[j].Start
		}
		if segments[i].End != segments[j].End {
			return segments[i].End < segments[j].End
		}
		return segments[i].AccountKey < segments[j].AccountKey
	})
	segments = sampleWorkspaceSegments(segments, WorkspacePointLimit)
	start, end := workspaceSeriesEndpoints(segments)
	return segments, gaps, start, end
}

func workspaceAccumulatorToSegment(accumulator *workspaceSegmentAccumulator) WorkspaceContributionSegment {
	times := make([]int64, 0, len(accumulator.additions))
	for timestamp := range accumulator.additions {
		times = append(times, timestamp)
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	points := make([]WorkspaceContributionPoint, 0, len(times)+1)
	cumulative := new(big.Rat)
	if len(times) == 0 || times[0] > accumulator.startMs {
		points = append(points, WorkspaceContributionPoint{
			Timestamp: workspaceTimeString(accumulator.startMs), Net: "0",
		})
	}
	for _, timestamp := range times {
		cumulative.Add(cumulative, accumulator.additions[timestamp])
		if len(points) > 0 && points[len(points)-1].Timestamp == workspaceTimeString(timestamp) {
			points[len(points)-1].Net = workspaceFormatRat(cumulative)
		} else {
			points = append(points, WorkspaceContributionPoint{
				Timestamp: workspaceTimeString(timestamp), Net: workspaceFormatRat(cumulative),
			})
		}
	}
	net := workspaceFormatRat(cumulative)
	state := store.ContributionStateKnown
	if cumulative.Sign() == 0 {
		state = store.ContributionStateKnownZero
	}
	endMs := accumulator.endMs
	if len(times) > 0 && times[len(times)-1] > endMs {
		endMs = times[len(times)-1]
	}
	return WorkspaceContributionSegment{
		Start: workspaceTimeString(accumulator.startMs), End: workspaceTimeString(endMs),
		AccountKey: accumulator.accountKey, ExchangeID: accumulator.exchangeID,
		ExchangeName: accumulator.exchangeName, SharedAccount: accumulator.sharedAccount,
		Complete: true, AmountKnown: true, State: state, Net: net,
		KnownSubtotal: net, Gaps: []store.ContributionGap{}, Points: points,
	}
}

func workspaceZeroSegment(model *workspaceReadModel, traderID string, bucket *workspaceAccountBucket) WorkspaceContributionSegment {
	accountKey, exchangeID, exchangeName := "", "", "未知账户"
	shared := false
	if bucket != nil {
		accountKey, exchangeID = bucket.accountKey, firstWorkspaceExchangeID(bucket)
		if name := firstWorkspaceExchangeName(bucket); name != "" {
			exchangeName = name
		}
		shared = len(bucket.traders) > 1
	}
	startMs, endMs := model.fromMs, model.toMs
	points := []WorkspaceContributionPoint{{Timestamp: workspaceTimeString(endMs), Net: "0"}}
	if startMs < endMs {
		points = []WorkspaceContributionPoint{
			{Timestamp: workspaceTimeString(startMs), Net: "0"},
			{Timestamp: workspaceTimeString(endMs), Net: "0"},
		}
	}
	return WorkspaceContributionSegment{
		Start: workspaceTimeString(startMs), End: workspaceTimeString(endMs),
		AccountKey: accountKey, ExchangeID: exchangeID, ExchangeName: exchangeName,
		SharedAccount: shared, Complete: true, AmountKnown: true,
		State: store.ContributionStateKnownZero, Net: "0", KnownSubtotal: "0",
		Gaps: []store.ContributionGap{}, Points: points,
	}
}

func workspaceSeriesEndpoints(segments []WorkspaceContributionSegment) (*string, *string) {
	if len(segments) == 0 {
		return nil, nil
	}
	start, end := segments[0].Start, segments[0].End
	for _, segment := range segments[1:] {
		if segment.Start < start {
			start = segment.Start
		}
		if segment.End > end {
			end = segment.End
		}
	}
	return &start, &end
}

func sampleWorkspaceSegments(segments []WorkspaceContributionSegment, limit int) []WorkspaceContributionSegment {
	if limit <= 0 {
		return segments
	}
	type pointRef struct {
		segment int
		point   int
		ms      int64
		value   *big.Rat
	}
	bySegment := make([][]pointRef, len(segments))
	refs := make([]pointRef, 0)
	for si := range segments {
		for pi := range segments[si].Points {
			raw := segments[si].Points[pi].Timestamp
			t, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				continue
			}
			value, _ := workspaceParsedRat(segments[si].Points[pi].Net)
			ref := pointRef{segment: si, point: pi, ms: t.UTC().UnixMilli(), value: value}
			bySegment[si] = append(bySegment[si], ref)
			refs = append(refs, ref)
		}
		sort.SliceStable(bySegment[si], func(i, j int) bool {
			if bySegment[si][i].ms != bySegment[si][j].ms {
				return bySegment[si][i].ms < bySegment[si][j].ms
			}
			return bySegment[si][i].point < bySegment[si][j].point
		})
	}
	if len(refs) <= limit {
		return segments
	}
	sort.SliceStable(refs, func(i, j int) bool {
		if refs[i].ms != refs[j].ms {
			return refs[i].ms < refs[j].ms
		}
		if refs[i].segment != refs[j].segment {
			return refs[i].segment < refs[j].segment
		}
		return refs[i].point < refs[j].point
	})

	nonEmptySegments := 0
	for si := range bySegment {
		if len(bySegment[si]) > 0 {
			nonEmptySegments++
		}
	}
	quota := make([]int, len(segments))
	if nonEmptySegments >= limit {
		// More than 501 source segments cannot each retain a point under a
		// 501-point cap. Spread the cap evenly across the ordered non-empty
		// source segments, keeping both the first and last non-empty segment.
		next := 0
		ord := 0
		target := 0
		for si := range bySegment {
			if len(bySegment[si]) == 0 {
				continue
			}
			if next < limit && ord == target {
				quota[si] = 1
				next++
				if next < limit {
					target = next * (nonEmptySegments - 1) / (limit - 1)
				}
			}
			ord++
		}
	} else {
		for si := range bySegment {
			if len(bySegment[si]) > 0 {
				quota[si] = 1
			}
		}
		remaining := limit - nonEmptySegments
		for remaining > 0 {
			best, bestScore := -1, -1.0
			for si := range bySegment {
				if len(bySegment[si]) == 0 || quota[si] >= len(bySegment[si]) {
					continue
				}
				score := float64(len(bySegment[si])) / float64(quota[si]+1)
				if score > bestScore {
					best, bestScore = si, score
				}
			}
			if best < 0 {
				break
			}
			quota[best]++
			remaining--
		}
	}

	globalFirst, globalLast := refs[0], refs[len(refs)-1]
	minRef, maxRef := refs[0], refs[0]
	for _, ref := range refs[1:] {
		if ref.value.Cmp(minRef.value) < 0 {
			minRef = ref
		}
		if ref.value.Cmp(maxRef.value) > 0 {
			maxRef = ref
		}
	}

	globalImportant := [][2]int{
		{globalFirst.segment, globalFirst.point},
		{globalLast.segment, globalLast.point},
		{minRef.segment, minRef.point},
		{maxRef.segment, maxRef.point},
	}
	selected := map[[2]int]bool{}
	for si := range bySegment {
		if quota[si] == 0 || len(bySegment[si]) == 0 {
			continue
		}
		refsForSegment := bySegment[si]
		priority := make([]int, 0, 8)
		prioritySeen := map[int]bool{}
		addPriority := func(point int) {
			if point < 0 || point >= len(refsForSegment) || prioritySeen[point] {
				return
			}
			prioritySeen[point] = true
			priority = append(priority, point)
		}
		for _, important := range globalImportant {
			if important[0] == si {
				ref := pointRef{}
				for _, candidate := range refsForSegment {
					if candidate.point == important[1] {
						ref = candidate
						break
					}
				}
				addPriority(ref.point)
			}
		}
		addPriority(refsForSegment[0].point)
		addPriority(refsForSegment[len(refsForSegment)-1].point)
		segMin, segMax := refsForSegment[0], refsForSegment[0]
		for _, ref := range refsForSegment[1:] {
			if ref.value.Cmp(segMin.value) < 0 {
				segMin = ref
			}
			if ref.value.Cmp(segMax.value) > 0 {
				segMax = ref
			}
		}
		addPriority(segMin.point)
		addPriority(segMax.point)

		chosen := 0
		for _, point := range priority {
			if chosen >= quota[si] {
				break
			}
			selected[[2]int{si, point}] = true
			chosen++
		}
		if chosen < quota[si] {
			remainingPoints := make([]int, 0, len(refsForSegment)-chosen)
			for _, ref := range refsForSegment {
				if !selected[[2]int{si, ref.point}] {
					remainingPoints = append(remainingPoints, ref.point)
				}
			}
			need := quota[si] - chosen
			for i := 0; i < need && i < len(remainingPoints); i++ {
				position := (2*i + 1) * len(remainingPoints) / (2 * need)
				if position >= len(remainingPoints) {
					position = len(remainingPoints) - 1
				}
				selected[[2]int{si, remainingPoints[position]}] = true
			}
		}
	}
	out := make([]WorkspaceContributionSegment, len(segments))
	for si := range segments {
		segment := segments[si]
		kept := make([]WorkspaceContributionPoint, 0, len(segment.Points))
		for pi, point := range segment.Points {
			if selected[[2]int{si, pi}] {
				kept = append(kept, point)
			}
		}
		segment.Points = kept
		out[si] = segment
	}
	return out
}

func workspaceExclusivePrincipalReturn(
	st *store.Store,
	model *workspaceReadModel,
	traderID string,
	amount WorkspaceContributionAmount,
	snapshots []store.ContributionSnapshot,
) *float64 {
	if !amount.AmountKnown || !amount.Complete || amount.Net == nil {
		return nil
	}
	bucket := model.bucketByTrader[traderID]
	if bucket == nil || !bucket.verified || len(bucket.traders) != 1 {
		return nil
	}
	accountKey := bucket.accountKey
	if !model.accountClean[accountKey] {
		return nil
	}
	if ids := model.accountTraderIDs[accountKey]; len(ids) > 1 || (len(ids) == 1 && !ids[traderID]) {
		return nil
	}
	for _, snapshot := range snapshots {
		if snapshot.AccountKey != "" && snapshot.AccountKey != accountKey {
			return nil
		}
	}
	equity, err := st.WorkspaceQuery().EquitySnapshotsForInterval(traderID, model.fromMs, model.toMs)
	if err != nil || len(equity) < 2 {
		return nil
	}
	opening := equity[0]
	openingMs := opening.Timestamp.UTC().UnixMilli()
	if openingMs != model.fromMs || opening.Balance <= 0 {
		return nil
	}
	closing := equity[len(equity)-1]
	if closing.Timestamp.UTC().UnixMilli() > model.toMs {
		return nil
	}
	net, ok := workspaceParsedRat(*amount.Net)
	if !ok {
		return nil
	}
	openingPrincipal := floatingDecimalRat(opening.Balance)
	if openingPrincipal.Sign() <= 0 {
		return nil
	}
	// Every snapshot in the interval must match cumulative contribution at
	// that time. This rejects deposits, withdrawals and capital transfers even
	// when the final balance happens to line up with the trade result.
	segmentsByTime := append([]store.ContributionSnapshot{}, snapshots...)
	sort.SliceStable(segmentsByTime, func(i, j int) bool {
		if segmentsByTime[i].ToMs != segmentsByTime[j].ToMs {
			return segmentsByTime[i].ToMs < segmentsByTime[j].ToMs
		}
		return segmentsByTime[i].SegmentKey < segmentsByTime[j].SegmentKey
	})
	for index, snapshot := range equity[1:] {
		atMs := snapshot.Timestamp.UTC().UnixMilli()
		expected := new(big.Rat)
		for _, segment := range segmentsByTime {
			if segment.ToMs <= atMs && segment.AmountKnown {
				if value, ok := workspaceParsedRat(segment.Net); ok {
					expected.Add(expected, value)
				}
			}
		}
		actual := new(big.Rat).Sub(floatingDecimalRat(snapshot.TotalEquity), floatingDecimalRat(opening.TotalEquity))
		if !workspaceNearlyEqualRat(actual, expected) {
			return nil
		}
		if index == len(equity[1:])-1 && atMs != model.toMs {
			// A stale closing snapshot does not prove there was no later
			// capital movement before the requested cutoff.
			return nil
		}
	}
	ratio, _ := new(big.Rat).Quo(net, openingPrincipal).Float64()
	return &ratio
}

func floatingDecimalRat(value float64) *big.Rat {
	raw := strconv.FormatFloat(value, 'f', -1, 64)
	parsed, ok := new(big.Rat).SetString(raw)
	if !ok {
		return new(big.Rat)
	}
	return parsed
}

func workspaceNearlyEqualRat(a, b *big.Rat) bool {
	if a == nil {
		a = new(big.Rat)
	}
	if b == nil {
		b = new(big.Rat)
	}
	diff := new(big.Rat).Sub(a, b)
	diff.Abs(diff)
	scale := new(big.Rat).Abs(a)
	other := new(big.Rat).Abs(b)
	if other.Cmp(scale) > 0 {
		scale = other
	}
	if scale.Sign() == 0 {
		return diff.Sign() == 0
	}
	limit := new(big.Rat).Mul(scale, big.NewRat(1, 1_000_000))
	return diff.Cmp(limit) <= 0
}
