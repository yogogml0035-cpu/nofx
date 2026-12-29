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
	TraderID               string                      `json:"trader_id"`
	TraderName             string                      `json:"trader_name"`
	IsRunning              bool                        `json:"is_running"`
	AIModel                string                      `json:"ai_model"`
	ExchangeID             string                      `json:"exchange_id"`
	ExchangeName           string                      `json:"exchange_name"`
	SharedAccount          bool                        `json:"shared_account"`
	StrategyID             string                      `json:"strategy_id"`
	StrategyName           string                      `json:"strategy_name"`
	Present                bool                        `json:"present"`
	AmountKnown            bool                        `json:"amount_known"`
	State                  string                      `json:"state"`
	Net                    *string                     `json:"net"`
	KnownSubtotal          string                      `json:"known_subtotal"`
	Complete               bool                        `json:"complete"`
	PendingReview          bool                        `json:"pending_review"`
	Gaps                   []store.ContributionGap     `json:"gaps"`
	Return                 *float64                    `json:"return,omitempty"`
	PositionCount          int                         `json:"position_count"`
	SafeMode               bool                        `json:"safe_mode"`
	SafeModeReason         string                      `json:"safe_mode_reason,omitempty"`
	ProtectionAlertLevel   string                      `json:"protection_alert_level,omitempty"`
	ProtectionAlertMessage string                      `json:"protection_alert_message,omitempty"`
	OpenBlocked            bool                        `json:"open_blocked"`
	OpenBlockReason        string                      `json:"open_block_reason,omitempty"`
}

type WorkspacePositionSummary struct {
	LifecycleID             string  `json:"lifecycle_id,omitempty"`
	AccountKey              string  `json:"account_key,omitempty"`
	TraderID                string  `json:"trader_id"`
	TraderName              string  `json:"trader_name"`
	ExchangeID              string  `json:"exchange_id,omitempty"`
	ExchangeName            string  `json:"exchange_name,omitempty"`
	SharedAccount           bool    `json:"shared_account"`
	ManagementStatus        string  `json:"management_status"`
	Manual                  bool    `json:"manual"`
	Pending                 bool    `json:"pending"`
	Origin                  string  `json:"origin,omitempty"`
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

type WorkspaceSummary struct {
	From                  string                          `json:"from"`
	To                    string                          `json:"to"`
	Hours                 int                             `json:"hours"`
	Revision              int64                           `json:"revision"`
	AccountCoverage       WorkspaceAccountCoverage        `json:"account_coverage"`
	AccountCount          int                             `json:"account_count"`
	TotalEquity           float64                         `json:"total_equity"`
	TotalPnL              float64                         `json:"total_pnl"`
	EquityAvailable       bool                            `json:"equity_available"`
	TraderContribution    WorkspaceContributionAmount     `json:"trader_contribution"`
	KnownUnattributed     WorkspaceContributionAmount     `json:"known_unattributed"`
	ManualOnly            WorkspaceContributionAmount     `json:"manual_only"`
	ManualIndependent     WorkspaceContributionAmount     `json:"manual_independent"`
	Completeness          WorkspaceCompleteness            `json:"completeness"`
	Conservation          []store.ContributionConservation `json:"conservation"`
	Traders               []WorkspaceTraderSummary        `json:"traders"`
	RunningCount          int                             `json:"running_count"`
	TotalPositions        int                             `json:"total_positions"`
	ManagedPositionCount  int                             `json:"managed_position_count"`
	ManualPositionCount   int                             `json:"manual_position_count"`
	PendingPositionCount  int                             `json:"pending_position_count"`
	AlertCount            int                             `json:"alert_count"`
	Positions             []WorkspacePositionSummary      `json:"positions"`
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
		userID:          userID,
		window:          WorkspaceWindow{Hours: window.Hours, FromMs: fromMs, ToMs: toMs},
		fromMs:          fromMs,
		toMs:            toMs,
		buckets:         map[string]*workspaceAccountBucket{},
		bucketByTrader:  map[string]*workspaceAccountBucket{},
		traderByID:      map[string]*store.Trader{},
		exchangeByID:    exchangeByID,
		strategyNames:   strategyNames,
		traderSnapshots: map[string][]store.ContributionSnapshot{},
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
		summary, err := st.Contribution().Recalculate(store.ContributionRecalcRequest{
			ContributionQuery: store.ContributionQuery{
				AccountKey: accountKey, FromMs: fromMs, ToMs: toMs,
			},
			NowMs: toMs,
		})
		if err != nil {
			return nil, fmt.Errorf("recalculate workspace contribution for account %s: %w", accountKey, err)
		}
		model.accountGaps = workspaceMergeGaps(model.accountGaps, summary.Gaps)
		model.accountConservation = append(model.accountConservation, summary.Conservation...)
		for _, row := range summary.Traders {
			if owned[row.TraderID] {
				model.traderSnapshots[row.TraderID] = append(model.traderSnapshots[row.TraderID], row.Segments...)
			}
		}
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
		From:                workspaceTimeString(model.fromMs),
		To:                  workspaceTimeString(model.toMs),
		Hours:               window.Hours,
		Revision:            model.revision,
		Conservation:        append([]store.ContributionConservation{}, model.accountConservation...),
		Traders:             make([]WorkspaceTraderSummary, 0, len(model.traders)),
		Positions:           make([]WorkspacePositionSummary, 0),
		ManualIndependent:   workspaceAmountFromSnapshots(manualIndependent, ""),
		ManualOnly:          workspaceAmountFromSnapshots(manualOnly, ""),
		KnownUnattributed:   workspaceAmountFromSnapshots(unattributed, store.ContributionStateKnownUnattributed),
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

	for _, trader := range model.traders {
		bucket := model.bucketByTrader[trader.ID]
		item := WorkspaceTraderSummary{
			TraderID:     trader.ID,
			TraderName:   trader.Name,
			IsRunning:    trader.IsRunning,
			AIModel:      trader.AIModelID,
			ExchangeID:   trader.ExchangeID,
			ExchangeName: workspaceDisplayName(model.exchangeByID[trader.ExchangeID], trader.ExchangeID),
			SharedAccount: bucket != nil && len(bucket.traders) > 1,
			StrategyID:    trader.StrategyID,
			StrategyName:  model.strategyNames[trader.StrategyID],
			PositionCount: positionCounts[trader.ID],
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

		if rt, ok := tm.LookupWorkspaceRuntime(trader.ID); ok {
			if status := rt.GetStatus(); status != nil {
				if running, ok := status["is_running"].(bool); ok {
					item.IsRunning = running
				}
			}
			item.SafeMode, item.SafeModeReason = rt.IsSafeMode()
			health := rt.ProtectionMonitorHealth()
			item.ProtectionAlertLevel = health.AlertLevel
			item.ProtectionAlertMessage = health.AlertMessage
			item.OpenBlocked = health.OpenBlocked
			item.OpenBlockReason = health.OpenBlockReason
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
	return nil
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
		manual := lifecycle.Origin == store.LifecycleOriginManual ||
			lifecycle.Restriction == store.LifecycleRestrictionManualOnly ||
			(managerID == "" && !pending)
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
		entry := WorkspacePositionSummary{
			LifecycleID: lifecycle.ID, AccountKey: bucket.accountKey,
			TraderID: managerID, TraderName: workspaceTraderName(manager),
			ExchangeID: firstWorkspaceExchangeID(bucket), ExchangeName: firstWorkspaceExchangeName(bucket),
			SharedAccount: len(bucket.traders) > 1,
			ManagementStatus: status, Manual: status == "manual", Pending: status == "pending",
			Origin: lifecycle.Origin, Symbol: canonical.Symbol(lifecycle.Contract),
			Side: strings.ToLower(canonical.Side(lifecycle.Side)),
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
		entryID := strings.TrimSpace(position.EntryOrderID)
		if entryID == "" {
			entryID = strconv.FormatInt(position.EntryTime, 10)
		}
		key := "pos:" + bucket.key + "\x1f" + symbol + "\x1f" + side + "\x1f" + entryID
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
			ExchangeID: position.ExchangeID,
			ExchangeName: workspaceDisplayName(model.exchangeByID[position.ExchangeID], bucketDisplayFallback(bucket)),
			SharedAccount: len(bucket.traders) > 1,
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
	entry.ProtectionStatus = string(types.ProtectionStatusNotCaptured)
	if entry == nil || tm == nil || traderID == "" {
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
}
