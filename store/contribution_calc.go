package store

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"

	"nofx/canonical"

	"gorm.io/gorm"
)

type contributionLedgerEvent struct {
	FillID          int64
	LegIndex        int
	ExchangeID      string
	ExchangeTradeID string
	OperationID     string
	Action          string
	Side            string
	IsOpen          bool
	IsClose         bool
	OccurredNs      int64
	Quantity        *big.Rat
	Price           *big.Rat
	FeeCost         *big.Rat
	Gaps            []ContributionGap
	Gross           *big.Rat
	LifecycleID     string
	EvidenceIDs     []string
	OperationIDs    []string
	Valid           bool
}

type contributionPositionState struct {
	Quantity *big.Rat
	Average  *big.Rat
}

type contributionResolvedMark struct {
	Mark       HandoverMark
	Price      *big.Rat
	Quantity   *big.Rat
	Valid      bool
	EvidenceID string
}

type contributionAccountData struct {
	accountKey string
	db         *gorm.DB
	q          ContributionQuery
	nowMs      int64
	resolver   HandoverMarkResolver

	lifecycles          []PositionLifecycle
	lifecycleByID       map[string]*PositionLifecycle
	periodsByLifecycle  map[string][]PositionManagementPeriod
	fills               []TraderFill
	legsByFill          map[int64][]TraderFillLeg
	ordersByID          map[int64]TraderOrder
	intentsByID         map[string]ExecutionIntent
	intentsByOrder      map[string][]ExecutionIntent
	funding             []FundingEntry
	positions           []TraderPosition
	fundingCursors      []FundingSyncCursor
	boundaryByKey       map[string]contributionBoundaryMarkRecord
	resolvedMarks       map[string]contributionResolvedMark
	pendingBoundaryMark []contributionBoundaryMarkRecord
}

func (s *ContributionStore) Recalculate(req ContributionRecalcRequest) (ContributionSummary, error) {
	if s == nil || s.db == nil {
		return ContributionSummary{}, errors.New("contribution store is not initialized")
	}
	q := req.ContributionQuery
	if q.ToMs <= 0 {
		q.ToMs = contributionNowMs(req.NowMs)
	}
	nowMs := contributionNowMs(req.NowMs)
	var accounts []string
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		accounts, err = contributionDiscoverAccounts(tx, q)
		if err != nil {
			return err
		}
		if len(accounts) == 0 {
			return nil
		}
		if q.FromMs <= 0 {
			q.FromMs, err = contributionEarliestScope(tx, q.AccountKey)
			if err != nil {
				return err
			}
		}
		for _, account := range accounts {
			if err := contributionRecalculateAccount(tx, account, q, nowMs, req.ResolveMark); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return ContributionSummary{}, err
	}
	return s.LatestSummary(q)
}

// CalculateReadOnly computes the contribution summary for req without writing
// snapshot rows or boundary marks. Read-only workspace endpoints call this so
// rolling omitted-to windows never publish redundant rows or inflate revision.
func (s *ContributionStore) CalculateReadOnly(req ContributionRecalcRequest) (ContributionSummary, error) {
	if s == nil || s.db == nil {
		return ContributionSummary{}, errors.New("contribution store is not initialized")
	}
	q := req.ContributionQuery
	if q.ToMs <= 0 {
		q.ToMs = contributionNowMs(req.NowMs)
	}
	nowMs := contributionNowMs(req.NowMs)
	accounts, err := contributionDiscoverAccounts(s.db, q)
	if err != nil {
		return ContributionSummary{}, err
	}
	if len(accounts) == 0 {
		return contributionBuildSummary(nil, q), nil
	}
	if q.FromMs <= 0 {
		q.FromMs, err = contributionEarliestScope(s.db, q.AccountKey)
		if err != nil {
			return ContributionSummary{}, err
		}
	}
	var rows []contributionSnapshotRecord
	for _, account := range accounts {
		data, err := contributionLoadAccount(s.db, account, q, nowMs, req.ResolveMark)
		if err != nil {
			return ContributionSummary{}, err
		}
		candidates, err := data.calculate()
		if err != nil {
			return ContributionSummary{}, err
		}
		latestRows, err := contributionLatestRows(s.db, ContributionQuery{
			AccountKey: account, ExchangeID: q.ExchangeID, FromMs: q.FromMs, ToMs: q.ToMs,
		})
		if err != nil {
			return ContributionSummary{}, err
		}
		// Match Recalculate+LatestSummary when immutable snapshots exist for
		// this exact scope without raw ledger rows (e.g. seeded/retained rows).
		if len(candidates) == 0 && len(latestRows) > 0 {
			rows = append(rows, latestRows...)
			continue
		}
		cursors, err := contributionPendingRecalcCursors(s.db, account, q.ExchangeID)
		if err != nil {
			return ContributionSummary{}, err
		}
		consumed := map[int64]bool{}
		latestByKey := map[string]contributionSnapshotRecord{}
		var maxRevision int64
		for _, row := range latestRows {
			latestByKey[row.SegmentKey] = row
			if row.Revision > maxRevision {
				maxRevision = row.Revision
			}
			for _, id := range contributionUnmarshalInt64s(row.AppliedCursorJSON) {
				consumed[id] = true
			}
		}
		var newCursorIDs []int64
		var earliestCursorMs int64
		for _, cursor := range cursors {
			if consumed[cursor.ID] {
				continue
			}
			newCursorIDs = append(newCursorIDs, cursor.ID)
			if cursor.EarliestMs > 0 && (earliestCursorMs == 0 || cursor.EarliestMs < earliestCursorMs) {
				earliestCursorMs = cursor.EarliestMs
			}
		}
		unchanged := len(latestRows) > 0 && len(newCursorIDs) == 0 && contributionSnapshotSetsEqual(candidates, latestRows)
		for i := range candidates {
			candidates[i].ScopeFromMs = q.FromMs
			candidates[i].ScopeToMs = q.ToMs
			candidates[i].CalculatedAtMs = nowMs
			if unchanged {
				prev := latestByKey[candidates[i].SegmentKey]
				candidates[i].ID = prev.ID
				candidates[i].Revision = prev.Revision
				candidates[i].PendingReview = prev.PendingReview
				candidates[i].AppliedCursorIDs = contributionUnmarshalInt64s(prev.AppliedCursorJSON)
				candidates[i].CalculatedAtMs = prev.CalculatedAtMs
				candidates[i].SupersedesID = prev.SupersedesID
			} else {
				candidates[i].Revision = maxRevision
				candidates[i].PendingReview = earliestCursorMs > 0 && candidates[i].ToMs > earliestCursorMs
				candidates[i].AppliedCursorIDs = contributionUniqueInt64(newCursorIDs)
			}
			rows = append(rows, contributionRecordFrom(candidates[i]))
		}
	}
	return contributionBuildSummary(rows, q), nil
}

func (s *ContributionStore) LatestSummary(q ContributionQuery) (ContributionSummary, error) {
	if s == nil || s.db == nil {
		return ContributionSummary{}, errors.New("contribution store is not initialized")
	}
	rows, err := contributionLatestRows(s.db, q)
	if err != nil {
		return ContributionSummary{}, err
	}
	return contributionBuildSummary(rows, q), nil
}

func (s *ContributionStore) ListSnapshots(q ContributionQuery) ([]ContributionSnapshot, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("contribution store is not initialized")
	}
	query := s.db.Model(&contributionSnapshotRecord{}).
		Where("scope_from_ms = ? AND scope_to_ms = ?", q.FromMs, q.ToMs)
	if q.AccountKey != "" {
		query = query.Where("account_key = ?", q.AccountKey)
	}
	if q.ExchangeID != "" {
		query = query.Where("exchange_id = ?", q.ExchangeID)
	}
	if q.TraderID != "" {
		query = query.Where("trader_id = ?", q.TraderID)
	}
	var rows []contributionSnapshotRecord
	if err := query.Order("account_key ASC, segment_key ASC, revision ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]ContributionSnapshot, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.public())
	}
	return out, nil
}

func contributionDiscoverAccounts(db *gorm.DB, q ContributionQuery) ([]string, error) {
	if q.AccountKey != "" {
		return []string{q.AccountKey}, nil
	}
	seen := map[string]bool{}
	var keys []string
	addQuery := func(table, column string) error {
		var values []string
		query := db.Table(table).Where(column+" <> ''").Distinct().Pluck(column, &values)
		if q.ExchangeID != "" {
			if table == "trader_fills" || table == "trader_funding_entries" {
				query = query.Where("exchange_id = ?", q.ExchangeID)
			}
		}
		if err := query.Error; err != nil {
			return err
		}
		for _, value := range values {
			if value != "" && !seen[value] {
				seen[value] = true
				keys = append(keys, value)
			}
		}
		return nil
	}
	for _, source := range []struct{ table, column string }{
		{"position_management_periods", "account_key"},
		{"position_lifecycles", "account_key"},
		{"trader_fills", "account_key"},
		{"trader_funding_entries", "account_key"},
	} {
		if err := addQuery(source.table, source.column); err != nil {
			return nil, err
		}
	}
	sort.Strings(keys)
	return keys, nil
}

func contributionEarliestScope(db *gorm.DB, account string) (int64, error) {
	var earliest int64
	add := func(value int64) {
		if value > 0 && (earliest == 0 || value < earliest) {
			earliest = value
		}
	}
	queries := []struct {
		table  string
		column string
	}{
		{"position_lifecycles", "start_at"},
		{"position_management_periods", "started_at"},
		{"trader_fills", "created_at"},
		{"trader_funding_entries", "time_ms"},
	}
	for _, item := range queries {
		query := db.Table(item.table)
		if account != "" {
			query = query.Where("account_key = ?", account)
		}
		var value int64
		if err := query.Select("COALESCE(MIN(" + item.column + "), 0)").Scan(&value).Error; err != nil {
			return 0, err
		}
		add(value)
	}
	return earliest, nil
}

func contributionRecalculateAccount(tx *gorm.DB, account string, q ContributionQuery, nowMs int64, resolver HandoverMarkResolver) error {
	data, err := contributionLoadAccount(tx, account, q, nowMs, resolver)
	if err != nil {
		return err
	}
	candidates, err := data.calculate()
	if err != nil {
		return err
	}
	for _, mark := range data.pendingBoundaryMark {
		if err := contributionUpsertBoundaryMark(tx, mark); err != nil {
			return err
		}
	}
	latestRows, err := contributionLatestRows(tx, ContributionQuery{
		AccountKey: account, ExchangeID: q.ExchangeID, FromMs: q.FromMs, ToMs: q.ToMs,
	})
	if err != nil {
		return err
	}
	cursors, err := contributionPendingRecalcCursors(tx, account, q.ExchangeID)
	if err != nil {
		return err
	}
	consumed := map[int64]bool{}
	for _, row := range latestRows {
		for _, id := range contributionUnmarshalInt64s(row.AppliedCursorJSON) {
			consumed[id] = true
		}
	}
	var newCursorIDs []int64
	var earliestCursorMs int64
	for _, cursor := range cursors {
		if consumed[cursor.ID] {
			continue
		}
		newCursorIDs = append(newCursorIDs, cursor.ID)
		if cursor.EarliestMs > 0 && (earliestCursorMs == 0 || cursor.EarliestMs < earliestCursorMs) {
			earliestCursorMs = cursor.EarliestMs
		}
	}
	if len(latestRows) > 0 && len(newCursorIDs) == 0 && contributionSnapshotSetsEqual(candidates, latestRows) {
		return nil
	}
	var maxRevision int64
	if err := tx.Model(&contributionSnapshotRecord{}).
		Where("account_key = ? AND scope_from_ms = ? AND scope_to_ms = ?", account, q.FromMs, q.ToMs).
		Select("COALESCE(MAX(revision), 0)").Scan(&maxRevision).Error; err != nil {
		return err
	}
	newRevision := maxRevision + 1
	latestByKey := map[string]contributionSnapshotRecord{}
	for _, row := range latestRows {
		latestByKey[row.SegmentKey] = row
	}
	for i := range candidates {
		candidates[i].Revision = newRevision
		candidates[i].ScopeFromMs = q.FromMs
		candidates[i].ScopeToMs = q.ToMs
		candidates[i].CalculatedAtMs = nowMs
		candidates[i].PendingReview = earliestCursorMs > 0 && candidates[i].ToMs > earliestCursorMs
		candidates[i].AppliedCursorIDs = contributionUniqueInt64(newCursorIDs)
		if previous, ok := latestByKey[candidates[i].SegmentKey]; ok {
			candidates[i].SupersedesID = previous.ID
		}
		row := contributionRecordFrom(candidates[i])
		if err := tx.Create(&row).Error; err != nil {
			return fmt.Errorf("publish contribution snapshot %s: %w", candidates[i].SegmentKey, err)
		}
	}
	return nil
}

func contributionPendingRecalcCursors(db *gorm.DB, account, exchangeID string) ([]RecalcCursor, error) {
	var rows []RecalcCursor
	query := db.Where("status = ?", RecalcStatusPending)
	if account != "" {
		query = query.Where("account_key = ?", account)
	}
	if exchangeID != "" {
		query = query.Where("exchange_id = ?", exchangeID)
	}
	if err := query.Order("earliest_ms ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func contributionUpsertBoundaryMark(tx *gorm.DB, mark contributionBoundaryMarkRecord) error {
	var existing contributionBoundaryMarkRecord
	err := tx.Where("lifecycle_id = ? AND boundary_ms = ?", mark.LifecycleID, mark.BoundaryMs).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return tx.Create(&mark).Error
	}
	if err != nil {
		return err
	}
	mark.ID = existing.ID
	return tx.Model(&contributionBoundaryMarkRecord{}).Where("id = ?", existing.ID).Updates(map[string]interface{}{
		"account_key": mark.AccountKey, "exchange_id": mark.ExchangeID,
		"price": mark.Price, "quantity": mark.Quantity, "mark_time_ms": mark.MarkTimeMs,
		"source": mark.Source, "evidence_id": mark.EvidenceID, "resolved_at_ms": mark.ResolvedAtMs,
	}).Error
}

func contributionSnapshotSetsEqual(candidates []ContributionSnapshot, latest []contributionSnapshotRecord) bool {
	if len(candidates) != len(latest) {
		return false
	}
	candidateByKey := map[string]string{}
	for _, snapshot := range candidates {
		candidateByKey[snapshot.SegmentKey] = contributionSnapshotSignature(snapshot)
	}
	for _, row := range latest {
		if candidateByKey[row.SegmentKey] != contributionSnapshotSignature(row.public()) {
			return false
		}
	}
	return len(candidateByKey) == len(latest)
}

func contributionSnapshotSignature(snapshot ContributionSnapshot) string {
	return fmt.Sprintf("%s|%s|%s|%d|%s|%s|%s|%s|%d|%d|%t|%t|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s",
		snapshot.AccountKey, snapshot.ExchangeID, snapshot.LifecycleID, snapshot.PeriodID,
		snapshot.SegmentKey, snapshot.SegmentKind, snapshot.SegmentSource, snapshot.TraderID,
		snapshot.FromMs, snapshot.ToMs, snapshot.Complete, snapshot.AmountKnown, snapshot.State,
		snapshot.RealizedGross, snapshot.FloatingPnL, snapshot.Fees, snapshot.Funding,
		snapshot.OpeningUnrealized, snapshot.EndingUnrealized, snapshot.KnownSubtotal, snapshot.Net,
		contributionMarshalJSON(snapshot.Gaps, "[]"),
		contributionMarshalJSON(contributionUniqueSorted(snapshot.EvidenceIDs), "[]"),
		contributionMarshalJSON(contributionUniqueSorted(snapshot.OperationIDs), "[]"))
}

func contributionLoadAccount(db *gorm.DB, account string, q ContributionQuery, nowMs int64, resolver HandoverMarkResolver) (*contributionAccountData, error) {
	data := &contributionAccountData{
		accountKey: account, db: db, q: q, nowMs: nowMs, resolver: resolver,
		lifecycleByID:      map[string]*PositionLifecycle{},
		periodsByLifecycle: map[string][]PositionManagementPeriod{},
		legsByFill:         map[int64][]TraderFillLeg{},
		ordersByID:         map[int64]TraderOrder{},
		intentsByID:        map[string]ExecutionIntent{},
		intentsByOrder:     map[string][]ExecutionIntent{},
		boundaryByKey:      map[string]contributionBoundaryMarkRecord{},
		resolvedMarks:      map[string]contributionResolvedMark{},
	}
	if err := db.Where("account_key = ?", account).Order("start_at ASC, id ASC").Find(&data.lifecycles).Error; err != nil {
		return nil, err
	}
	for i := range data.lifecycles {
		lc := &data.lifecycles[i]
		data.lifecycleByID[lc.ID] = lc
	}
	var periods []PositionManagementPeriod
	if err := db.Where("account_key = ?", account).Order("lifecycle_id ASC, started_at ASC, id ASC").Find(&periods).Error; err != nil {
		return nil, err
	}
	for _, period := range periods {
		data.periodsByLifecycle[period.LifecycleID] = append(data.periodsByLifecycle[period.LifecycleID], period)
	}
	if err := db.Where("account_key = ?", account).Order("exec_time_ns ASC, id ASC").Find(&data.fills).Error; err != nil {
		return nil, err
	}
	if len(data.fills) > 0 {
		fillIDs := make([]int64, 0, len(data.fills))
		orderIDs := make([]int64, 0, len(data.fills))
		for _, fill := range data.fills {
			fillIDs = append(fillIDs, fill.ID)
			if fill.OrderID > 0 {
				orderIDs = append(orderIDs, fill.OrderID)
			}
		}
		var legs []TraderFillLeg
		if err := db.Where("fill_id IN ?", fillIDs).Order("fill_id ASC, leg_index ASC, id ASC").Find(&legs).Error; err != nil {
			return nil, err
		}
		for _, leg := range legs {
			data.legsByFill[leg.FillID] = append(data.legsByFill[leg.FillID], leg)
		}
		var orders []TraderOrder
		if err := db.Where("id IN ?", orderIDs).Find(&orders).Error; err != nil {
			return nil, err
		}
		for _, order := range orders {
			data.ordersByID[order.ID] = order
		}
	}
	var intents []ExecutionIntent
	if err := db.Where("account_key = ?", account).Order("created_at ASC, id ASC").Find(&intents).Error; err != nil {
		return nil, err
	}
	for _, intent := range intents {
		data.intentsByID[intent.ID] = intent
		if intent.ExchangeOrderID != "" {
			data.intentsByOrder[intent.ExchangeOrderID] = append(data.intentsByOrder[intent.ExchangeOrderID], intent)
		}
	}
	if err := db.Where("account_key = ?", account).Order("time_ns ASC, id ASC").Find(&data.funding).Error; err != nil {
		return nil, err
	}
	if err := db.Table("trader_positions AS p").
		Select("p.*").
		Joins("JOIN exchanges e ON e.id = p.exchange_id").
		Where("e.account_key = ?", account).
		Order("p.entry_time ASC, p.id ASC").
		Scan(&data.positions).Error; err != nil {
		return nil, err
	}
	if err := db.Where("account_key = ?", account).Order("id ASC").Find(&data.fundingCursors).Error; err != nil {
		return nil, err
	}
	var marks []contributionBoundaryMarkRecord
	if err := db.Where("account_key = ?", account).Find(&marks).Error; err != nil {
		return nil, err
	}
	for _, mark := range marks {
		data.boundaryByKey[contributionBoundaryKey(mark.LifecycleID, mark.BoundaryMs)] = mark
	}
	return data, nil
}

func contributionBoundaryKey(lifecycleID string, boundaryMs int64) string {
	return fmt.Sprintf("%s\x1f%d", lifecycleID, boundaryMs)
}

func (a *contributionAccountData) calculate() ([]ContributionSnapshot, error) {
	events := a.expandEvents()
	fundingOwners := a.fundingLifecycleOwners()
	var snapshots []ContributionSnapshot
	linkedFunding := map[int64]bool{}
	for i := range a.lifecycles {
		lc := &a.lifecycles[i]
		ledger := a.lifecycleLedger(lc, events, fundingOwners)
		for _, entry := range ledger.funding {
			linkedFunding[entry.ID] = true
		}
		periods := a.periodsByLifecycle[lc.ID]
		lifecycleSnapshots, err := a.calculateLifecycle(lc, ledger, periods)
		if err != nil {
			return nil, err
		}
		snapshots = append(snapshots, lifecycleSnapshots...)
	}
	snapshots = append(snapshots, a.unlinkedSnapshots(events, linkedFunding)...)
	snapshots = append(snapshots, a.missingPositionSnapshots()...)
	sort.Slice(snapshots, func(i, j int) bool {
		if snapshots[i].AccountKey != snapshots[j].AccountKey {
			return snapshots[i].AccountKey < snapshots[j].AccountKey
		}
		if snapshots[i].FromMs != snapshots[j].FromMs {
			return snapshots[i].FromMs < snapshots[j].FromMs
		}
		if snapshots[i].TraderID != snapshots[j].TraderID {
			return snapshots[i].TraderID < snapshots[j].TraderID
		}
		if snapshots[i].LifecycleID != snapshots[j].LifecycleID {
			return snapshots[i].LifecycleID < snapshots[j].LifecycleID
		}
		return snapshots[i].SegmentKey < snapshots[j].SegmentKey
	})
	return snapshots, nil
}

func (a *contributionAccountData) unlinkedSnapshots(events []contributionLedgerEvent, linkedFunding map[int64]bool) []ContributionSnapshot {
	fillsByID := make(map[int64]TraderFill, len(a.fills))
	for _, fill := range a.fills {
		fillsByID[fill.ID] = fill
	}
	allEventsByFill := map[int64][]contributionLedgerEvent{}
	unlinkedEventsByFill := map[int64][]contributionLedgerEvent{}
	for _, event := range events {
		allEventsByFill[event.FillID] = append(allEventsByFill[event.FillID], event)
		if event.LifecycleID != "" {
			continue
		}
		unlinkedEventsByFill[event.FillID] = append(unlinkedEventsByFill[event.FillID], event)
	}
	var out []ContributionSnapshot
	for fillID, fillEvents := range unlinkedEventsByFill {
		fill := fillsByID[fillID]
		occurredMs := contributionEventTimeMs(allEventsByFill[fillID][0].OccurredNs)
		if occurredMs < a.q.FromMs || occurredMs >= a.q.ToMs {
			continue
		}
		allFillEvents := allEventsByFill[fillID]
		realized := contributionFloatRat(fill.RealizedPnL)
		if len(allFillEvents) > len(fillEvents) {
			// A reversal can link one leg to the old lifecycle while the new
			// leg stays unattributed. Allocate realized gross only to an
			// unlinked closing leg, never to the opening remainder.
			realized = new(big.Rat)
			unlinkedClose := new(big.Rat)
			totalClose := new(big.Rat)
			for _, event := range allFillEvents {
				if !event.Valid || !event.IsClose || event.Quantity == nil {
					continue
				}
				totalClose.Add(totalClose, event.Quantity)
				if event.LifecycleID == "" {
					unlinkedClose.Add(unlinkedClose, event.Quantity)
				}
			}
			if totalClose.Sign() > 0 && unlinkedClose.Sign() > 0 {
				share := new(big.Rat).Quo(unlinkedClose, totalClose)
				realized.Mul(contributionFloatRat(fill.RealizedPnL), share)
			}
		}
		fees := new(big.Rat)
		valid := len(fillEvents) > 0
		gaps := []ContributionGap{}
		var evidence, operations []string
		for _, event := range fillEvents {
			valid = valid && event.Valid
			gaps = contributionMergeGaps(gaps, event.Gaps)
			if event.FeeCost != nil {
				fees.Add(fees, event.FeeCost)
			}
			evidence = append(evidence, event.EvidenceIDs...)
			operations = append(operations, event.OperationIDs...)
			if event.OperationID != "" {
				operations = append(operations, event.OperationID)
			}
		}
		net := new(big.Rat).Sub(realized, fees)
		fromMs := maxInt64(a.q.FromMs, occurredMs)
		toMs := minInt64(a.q.ToMs, occurredMs+1)
		if toMs <= fromMs {
			toMs = fromMs + 1
		}
		evidence = contributionUniqueSorted(evidence)
		operations = contributionUniqueSorted(operations)
		if !valid {
			gaps = append(gaps, ContributionGap{
				Code:       "unlinked_evidence_unknown",
				EvidenceID: "fill:" + fill.ExchangeID + ":" + fill.ExchangeTradeID,
				Message:    "the fact cannot be linked to a lifecycle and lacks enough price, quantity or action to price it",
			})
		}
		snapshot := ContributionSnapshot{
			AccountKey: fill.AccountKey, ExchangeID: fill.ExchangeID,
			SegmentKey:  "unattributed:fill:" + fill.ExchangeID + ":" + fill.ExchangeTradeID,
			SegmentKind: ContributionSegmentUnattributed, SegmentSource: ContributionSourceUnlinkedEvidence,
			FromMs: fromMs, ToMs: toMs, Complete: len(gaps) == 0, AmountKnown: len(gaps) == 0,
			State: ContributionStateKnownUnattributed, RealizedGross: contributionFormatRat(realized),
			FloatingPnL: "0", Fees: contributionFormatRat(fees), Funding: "0",
			OpeningUnrealized: "0", EndingUnrealized: "0",
			KnownSubtotal: contributionFormatRat(net), Net: contributionFormatRat(net),
			Gaps: gaps, EvidenceIDs: evidence, OperationIDs: operations,
		}
		if len(gaps) > 0 {
			snapshot.AmountKnown = false
			snapshot.State = ContributionStateUnknown
			snapshot.Net = ""
		}
		out = append(out, snapshot)
	}
	for _, entry := range a.funding {
		if linkedFunding[entry.ID] {
			continue
		}
		timeMs := entry.TimeMs
		if timeMs <= 0 && entry.TimeNs > 0 {
			timeMs = contributionEventTimeMs(entry.TimeNs)
		}
		if timeMs < a.q.FromMs || timeMs >= a.q.ToMs {
			continue
		}
		fromMs := maxInt64(a.q.FromMs, timeMs)
		toMs := minInt64(a.q.ToMs, timeMs+1)
		if toMs <= fromMs {
			toMs = fromMs + 1
		}
		evidenceID := fmt.Sprintf("funding_row:%d", entry.ID)
		if entry.FlowID != "" {
			evidenceID = "funding:" + entry.ExchangeID + ":" + entry.FlowID
		}
		evidence := []string{evidenceID}
		operations := []string{}
		if entry.OperationID != "" {
			operations = append(operations, entry.OperationID)
			evidence = append(evidence, "intent:"+entry.OperationID)
		}
		amount := new(big.Rat)
		gaps := []ContributionGap{}
		if !entry.AmountKnown {
			gaps = append(gaps, ContributionGap{
				Code: "funding_amount_unknown", EvidenceID: fmt.Sprintf("funding:%d", entry.ID),
				Message: "the funding row exists but its amount is unknown",
			})
		} else {
			parsed, err := contributionRat(entry.RawAmount, entry.Amount)
			if err != nil {
				gaps = append(gaps, ContributionGap{
					Code: "funding_amount_invalid", EvidenceID: fmt.Sprintf("funding:%d", entry.ID),
					Message: "the funding row amount is not a valid decimal",
				})
			} else {
				amount = parsed
			}
		}
		keySuffix := entry.FlowID
		if keySuffix == "" {
			keySuffix = fmt.Sprintf("row-%d", entry.ID)
		}
		source := ContributionSourceUnlinkedEvidence
		if entry.Source == FundingSourceLifecycleTotal || entry.FlowID == "" {
			source = ContributionSourceLifecycleTotal
		}
		snapshot := ContributionSnapshot{
			AccountKey: entry.AccountKey, ExchangeID: entry.ExchangeID,
			SegmentKey:  "unattributed:funding:" + entry.ExchangeID + ":" + keySuffix,
			SegmentKind: ContributionSegmentUnattributed, SegmentSource: source,
			FromMs: fromMs, ToMs: toMs, Complete: len(gaps) == 0, AmountKnown: len(gaps) == 0,
			State: ContributionStateKnownUnattributed, RealizedGross: "0", FloatingPnL: "0",
			Fees: "0", Funding: contributionFormatRat(amount), OpeningUnrealized: "0", EndingUnrealized: "0",
			KnownSubtotal: contributionFormatRat(amount), Net: contributionFormatRat(amount),
			Gaps: gaps, EvidenceIDs: contributionUniqueSorted(evidence),
			OperationIDs: contributionUniqueSorted(operations),
		}
		if len(gaps) > 0 {
			snapshot.AmountKnown = false
			snapshot.State = ContributionStateUnknown
			snapshot.Net = ""
		}
		out = append(out, snapshot)
	}
	return out
}

func (a *contributionAccountData) missingPositionSnapshots() []ContributionSnapshot {
	var out []ContributionSnapshot
	for _, position := range a.positions {
		if position.Status != PositionStatusClosed || position.ExitTime <= 0 {
			continue
		}
		if position.ExitTime < a.q.FromMs || position.EntryTime >= a.q.ToMs {
			continue
		}
		covered := false
		for _, fill := range a.fills {
			if fill.PositionID == position.ID {
				covered = true
				break
			}
			if fill.ExchangeID == position.ExchangeID &&
				canonical.Symbol(fill.Symbol) == canonical.Symbol(position.Symbol) {
				fillMs := contributionEventTimeMs(fill.ExecTimeNs)
				if fill.ExecTimeNs <= 0 {
					fillMs = fill.CreatedAt
				}
				if fillMs >= position.EntryTime && fillMs <= position.ExitTime {
					covered = true
					break
				}
			}
		}
		if covered {
			continue
		}
		for _, lifecycle := range a.lifecycles {
			if lifecycle.AccountKey == a.accountKey &&
				canonical.Symbol(lifecycle.Contract) == canonical.Symbol(position.Symbol) &&
				canonical.Side(lifecycle.Side) == canonical.Side(position.Side) &&
				lifecycle.StartAt <= position.ExitTime &&
				(lifecycle.EndAt == 0 || lifecycle.EndAt >= position.EntryTime) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		gross := position.GrossPnL
		if gross == 0 {
			gross = position.RealizedPnL
		}
		fees := position.EntryFee + position.ExitFee
		if fees == 0 {
			fees = position.Fee
		}
		funding := position.FundingFee
		known := position.NetPnL
		if known == 0 {
			known = gross - fees + funding
		}
		fromMs := maxInt64(a.q.FromMs, position.EntryTime)
		toMs := minInt64(a.q.ToMs, position.ExitTime)
		if toMs <= fromMs {
			toMs = fromMs + 1
		}
		out = append(out, ContributionSnapshot{
			AccountKey: a.accountKey, ExchangeID: position.ExchangeID,
			SegmentKey:  fmt.Sprintf("unattributed:position:%d", position.ID),
			SegmentKind: ContributionSegmentUnattributed, SegmentSource: ContributionSourceMissingEvidence,
			FromMs: fromMs, ToMs: toMs, Complete: false, AmountKnown: false,
			State: ContributionStateUnknown, RealizedGross: contributionFormatRat(contributionFloatRat(gross)),
			FloatingPnL: "0", Fees: contributionFormatRat(contributionFloatRat(fees)),
			Funding:           contributionFormatRat(contributionFloatRat(funding)),
			OpeningUnrealized: "0", EndingUnrealized: "0",
			KnownSubtotal: contributionFormatRat(contributionFloatRat(known)), Net: "",
			Gaps: []ContributionGap{{
				Code: "missing_position_fill_evidence", EvidenceID: fmt.Sprintf("position:%d", position.ID),
				Message: "the closed position total has no per-fill evidence and cannot be allocated to a trader period",
			}},
			EvidenceIDs:  []string{fmt.Sprintf("position:%d", position.ID)},
			OperationIDs: []string{},
		})
	}
	return out
}

func contributionEventTimeMs(occurredNs int64) int64 {
	if occurredNs <= 0 {
		return 0
	}
	return occurredNs / int64(1_000_000)
}

func (a *contributionAccountData) expandEvents() []contributionLedgerEvent {
	reconstructedOpen := make(map[string]string)
	for _, fill := range a.fills {
		legs := a.legsByFill[fill.ID]
		if len(legs) != 2 {
			continue
		}
		hasClose, hasOpen := false, false
		for _, leg := range legs {
			if contributionActionIsClose(leg.Action) {
				hasClose = true
			}
			if contributionActionIsOpen(leg.Action) {
				hasOpen = true
			}
		}
		if hasClose && hasOpen {
			reconstructedOpen[fill.ExchangeID+"\x1f"+fill.AccountKey+"\x1f"+fill.ExchangeTradeID] = fill.ExchangeOrderID
		}
	}
	var events []contributionLedgerEvent
	for _, fill := range a.fills {
		order := a.ordersByID[fill.OrderID]
		intent := a.intentForFill(fill, order)
		operationID := firstNonEmpty(fill.OperationID, order.OperationID)
		if operationID == "" && intent != nil {
			operationID = intent.ID
		}
		occurredNs := fill.ExecTimeNs
		if occurredNs <= 0 {
			occurredNs = fill.CreatedAt * int64(1_000_000)
		}
		baseEvidence := []string{
			"fill:" + fill.ExchangeID + ":" + fill.ExchangeTradeID,
		}
		baseOperations := []string{}
		if operationID != "" {
			baseOperations = append(baseOperations, operationID)
			baseEvidence = append(baseEvidence, "intent:"+operationID)
		}
		legs := a.legsByFill[fill.ID]
		if len(legs) == 0 {
			if strings.HasSuffix(fill.ExchangeTradeID, legacyOpenSuffix) {
				baseID := strings.TrimSuffix(fill.ExchangeTradeID, legacyOpenSuffix)
				if baseOrderID, ok := reconstructedOpen[fill.ExchangeID+"\x1f"+fill.AccountKey+"\x1f"+baseID]; ok &&
					(baseOrderID == "" || baseOrderID == fill.ExchangeOrderID) {
					continue
				}
			}
			action := order.OrderAction
			if action == "" && intent != nil {
				action = intent.Action
			}
			feeCost, feeErr := contributionFillFeeCost(fill)
			price, priceErr := contributionRat(firstNonEmpty(fill.RawPrice, ""), fill.Price)
			qty, qtyErr := contributionRat(firstNonEmpty(fill.RawQuantity, ""), fill.Quantity)
			event := contributionLedgerEvent{
				FillID: fill.ID, LegIndex: 0, ExchangeID: fill.ExchangeID,
				ExchangeTradeID: fill.ExchangeTradeID, OperationID: operationID,
				Action: action, Side: contributionActionSide(action),
				IsOpen: contributionActionIsOpen(action), IsClose: contributionActionIsClose(action),
				OccurredNs: occurredNs, Quantity: qty, Price: price, FeeCost: feeCost,
				EvidenceIDs: baseEvidence, OperationIDs: baseOperations,
				Valid: priceErr == nil && qtyErr == nil &&
					price.Sign() > 0 && qty.Sign() > 0 &&
					(contributionActionIsOpen(action) || contributionActionIsClose(action)),
			}
			event.LifecycleID = a.matchLifecycle(fill, intent, event.Action, occurredNs)
			if feeErr != nil {
				feeEvidence := "fee:fill:" + fill.ExchangeID + ":" + fill.ExchangeTradeID
				event.EvidenceIDs = append(event.EvidenceIDs, feeEvidence)
				event.Gaps = []ContributionGap{{
					Code: "fee_amount_invalid", EvidenceID: feeEvidence,
					Message: "the fill fee amount is not a valid decimal",
				}}
			}
			if feeCost != nil && feeCost.Sign() != 0 {
				event.EvidenceIDs = append(event.EvidenceIDs, "fee:fill:"+fill.ExchangeID+":"+fill.ExchangeTradeID)
			}
			events = append(events, event)
			continue
		}
		for _, leg := range legs {
			feeCost, feeErr := contributionLegFeeCost(leg, fill)
			price, priceErr := contributionRat(firstNonEmpty(leg.RawPrice, fill.RawPrice), leg.Price)
			if leg.Price == 0 && price.Sign() == 0 {
				price, priceErr = contributionRat(fill.RawPrice, fill.Price)
			}
			qty, qtyErr := contributionRat(firstNonEmpty(leg.RawQuantity, fill.RawQuantity), leg.Quantity)
			evidence := append([]string{}, baseEvidence...)
			evidence = append(evidence, fmt.Sprintf("leg:%d:%d", fill.ID, leg.LegIndex))
			var gaps []ContributionGap
			if feeErr != nil {
				feeEvidence := "fee:fill:" + fill.ExchangeID + ":" + fill.ExchangeTradeID
				evidence = append(evidence, feeEvidence)
				gaps = []ContributionGap{{
					Code: "fee_amount_invalid", EvidenceID: feeEvidence,
					Message: "the fill fee amount is not a valid decimal",
				}}
			}
			if feeCost != nil && feeCost.Sign() != 0 {
				evidence = append(evidence, "fee:fill:"+fill.ExchangeID+":"+fill.ExchangeTradeID)
			}
			event := contributionLedgerEvent{
				FillID: fill.ID, LegIndex: leg.LegIndex, ExchangeID: fill.ExchangeID,
				ExchangeTradeID: fill.ExchangeTradeID, OperationID: operationID,
				Action: leg.Action, Side: contributionActionSide(leg.Action),
				IsOpen: contributionActionIsOpen(leg.Action), IsClose: contributionActionIsClose(leg.Action),
				OccurredNs: occurredNs, Quantity: qty, Price: price, FeeCost: feeCost,
				EvidenceIDs: evidence, OperationIDs: baseOperations, Gaps: gaps,
				Valid: priceErr == nil && qtyErr == nil &&
					price.Sign() > 0 && qty.Sign() > 0 &&
					(contributionActionIsOpen(leg.Action) || contributionActionIsClose(leg.Action)),
			}
			event.LifecycleID = a.matchLifecycle(fill, intent, event.Action, occurredNs)
			events = append(events, event)
		}
	}
	return events
}

func (a *contributionAccountData) intentForFill(fill TraderFill, order TraderOrder) *ExecutionIntent {
	if fill.OperationID != "" {
		if intent, ok := a.intentsByID[fill.OperationID]; ok {
			copy := intent
			return &copy
		}
	}
	if order.OperationID != "" {
		if intent, ok := a.intentsByID[order.OperationID]; ok {
			copy := intent
			return &copy
		}
	}
	for i := len(a.intentsByOrder[fill.ExchangeOrderID]) - 1; i >= 0; i-- {
		intent := a.intentsByOrder[fill.ExchangeOrderID][i]
		if intent.Symbol != "" && canonical.Symbol(intent.Symbol) != canonical.Symbol(fill.Symbol) {
			continue
		}
		copy := intent
		return &copy
	}
	return nil
}

func contributionActionSide(action string) string {
	switch strings.TrimSpace(action) {
	case "open_long", "close_long", "close_long_partial":
		return "LONG"
	case "open_short", "close_short", "close_short_partial":
		return "SHORT"
	default:
		return ""
	}
}

func contributionActionIsOpen(action string) bool {
	return action == "open_long" || action == "open_short"
}

func contributionActionIsClose(action string) bool {
	switch action {
	case "close_long", "close_long_partial", "close_short", "close_short_partial":
		return true
	default:
		return false
	}
}

func contributionFillFeeCost(fill TraderFill) (*big.Rat, error) {
	if strings.TrimSpace(fill.RawFee) != "" {
		raw, err := contributionRat(fill.RawFee, 0)
		if err != nil {
			return nil, err
		}
		return new(big.Rat).Neg(raw), nil
	}
	if fill.FeeSigned != 0 {
		return new(big.Rat).Neg(contributionFloatRat(fill.FeeSigned)), nil
	}
	return contributionFloatRat(fill.Commission), nil
}

func contributionLegFeeCost(leg TraderFillLeg, fill TraderFill) (*big.Rat, error) {
	if strings.TrimSpace(leg.RawFee) != "" {
		raw, err := contributionRat(leg.RawFee, 0)
		if err != nil {
			return nil, err
		}
		return new(big.Rat).Neg(raw), nil
	}
	if leg.Fee != 0 {
		return contributionFloatRat(leg.Fee), nil
	}
	return contributionFillFeeCost(fill)
}

func (a *contributionAccountData) matchLifecycle(fill TraderFill, intent *ExecutionIntent, action string, occurredNs int64) string {
	side := contributionActionSide(action)
	symbol := canonical.Symbol(fill.Symbol)
	if intent != nil && intent.LifecycleID != "" {
		if lc := a.lifecycleByID[intent.LifecycleID]; lc != nil &&
			lc.AccountKey == fill.AccountKey && canonical.Symbol(lc.Contract) == symbol &&
			canonical.Side(lc.Side) == side {
			return lc.ID
		}
	}
	eventMs := occurredNs / int64(1_000_000)
	var best *PositionLifecycle
	for i := range a.lifecycles {
		lc := &a.lifecycles[i]
		if lc.AccountKey != fill.AccountKey || canonical.Symbol(lc.Contract) != symbol ||
			canonical.Side(lc.Side) != side {
			continue
		}
		if lc.StartAt > eventMs {
			continue
		}
		if lc.EndAt > 0 && eventMs > lc.EndAt {
			continue
		}
		if lc.EndAt > 0 && eventMs == lc.EndAt && contributionActionIsOpen(action) {
			continue
		}
		if best == nil || lc.StartAt > best.StartAt {
			best = lc
		}
	}
	if best == nil {
		return ""
	}
	return best.ID
}

type contributionLifecycleLedger struct {
	lifecycle         *PositionLifecycle
	events            []contributionLedgerEvent
	funding           []FundingEntry
	startQuantity     *big.Rat
	missingStartState bool
}

func (a *contributionAccountData) lifecycleLedger(lc *PositionLifecycle, all []contributionLedgerEvent, fundingOwners map[int64]string) *contributionLifecycleLedger {
	ledger := &contributionLifecycleLedger{lifecycle: lc}
	for _, event := range all {
		if event.LifecycleID == lc.ID {
			ledger.events = append(ledger.events, event)
		}
	}
	sort.SliceStable(ledger.events, func(i, j int) bool {
		if ledger.events[i].OccurredNs != ledger.events[j].OccurredNs {
			return ledger.events[i].OccurredNs < ledger.events[j].OccurredNs
		}
		if ledger.events[i].FillID != ledger.events[j].FillID {
			return ledger.events[i].FillID < ledger.events[j].FillID
		}
		return ledger.events[i].LegIndex < ledger.events[j].LegIndex
	})
	startMarkQty := a.startingMarkQuantity(lc, ledger.events)
	if len(ledger.events) > 0 && ledger.events[0].Valid && ledger.events[0].IsClose {
		if startMarkQty != nil && startMarkQty.Sign() > 0 && lc.EntryPrice > 0 {
			ledger.startQuantity = startMarkQty
		} else {
			ledger.missingStartState = true
		}
	} else if len(ledger.events) == 0 && lc.EndAt == 0 && lc.Quantity > 0 {
		if startMarkQty != nil && startMarkQty.Sign() > 0 {
			ledger.startQuantity = startMarkQty
		} else {
			ledger.startQuantity = contributionFloatRat(lc.Quantity)
		}
		if lc.EntryPrice <= 0 {
			ledger.missingStartState = true
		}
	}
	a.linkFundingToLifecycle(ledger, fundingOwners)
	ledger.replayGross()
	return ledger
}

func (a *contributionAccountData) startingMarkQuantity(lc *PositionLifecycle, events []contributionLedgerEvent) *big.Rat {
	if stored, ok := a.boundaryByKey[contributionBoundaryKey(lc.ID, lc.StartAt)]; ok {
		if qty, err := contributionRat(stored.Quantity, 0); err == nil && qty.Sign() > 0 {
			return qty
		}
	}
	var firstEventMs int64
	if len(events) > 0 {
		firstEventMs = contributionEventTimeMs(events[0].OccurredNs)
	}
	for _, period := range a.periodsByLifecycle[lc.ID] {
		if period.MarkSource != ContributionMarkSourceExchangePositions || period.MarkQuantity <= 0 {
			continue
		}
		if len(events) > 0 && period.StartedAt > firstEventMs {
			continue
		}
		return contributionFloatRat(period.MarkQuantity)
	}
	return nil
}

func (a *contributionAccountData) linkFundingToLifecycle(ledger *contributionLifecycleLedger, fundingOwners map[int64]string) {
	lc := ledger.lifecycle
	for _, entry := range a.funding {
		if fundingOwners[entry.ID] != lc.ID {
			continue
		}
		ledger.funding = append(ledger.funding, entry)
	}
	sort.SliceStable(ledger.funding, func(i, j int) bool {
		return ledger.funding[i].TimeNs < ledger.funding[j].TimeNs
	})
}

func (a *contributionAccountData) fundingLifecycleOwners() map[int64]string {
	owners := map[int64]string{}
	positions := make(map[int64]TraderPosition, len(a.positions))
	for _, position := range a.positions {
		positions[position.ID] = position
	}
	for _, entry := range a.funding {
		if entry.FlowID == "" || entry.Source == FundingSourceLifecycleTotal {
			continue
		}
		if entry.OperationID != "" {
			if intent, ok := a.intentsByID[entry.OperationID]; ok && intent.LifecycleID != "" {
				if _, exists := a.lifecycleByID[intent.LifecycleID]; exists {
					owners[entry.ID] = intent.LifecycleID
					continue
				}
			}
		}
		eventMs := entry.TimeMs
		if eventMs <= 0 && entry.TimeNs > 0 {
			eventMs = entry.TimeNs / int64(1_000_000)
		}
		if entry.PositionID > 0 {
			position, ok := positions[entry.PositionID]
			if !ok {
				continue
			}
			var matched []string
			for _, lc := range a.lifecycles {
				if canonical.Symbol(lc.Contract) != canonical.Symbol(position.Symbol) ||
					canonical.Side(lc.Side) != canonical.Side(position.Side) {
					continue
				}
				if eventMs < lc.StartAt || (lc.EndAt > 0 && eventMs > lc.EndAt) {
					continue
				}
				matched = append(matched, lc.ID)
			}
			if len(matched) == 1 {
				owners[entry.ID] = matched[0]
			}
			continue
		}
		if entry.Contract == "" {
			continue
		}
		var matched []string
		for _, lc := range a.lifecycles {
			if canonical.Symbol(lc.Contract) != canonical.Symbol(entry.Contract) {
				continue
			}
			if eventMs < lc.StartAt || (lc.EndAt > 0 && eventMs > lc.EndAt) {
				continue
			}
			matched = append(matched, lc.ID)
		}
		if len(matched) == 1 {
			owners[entry.ID] = matched[0]
		}
	}
	return owners
}

func (l *contributionLifecycleLedger) replayGross() {
	state := l.initialState()
	direction := int64(1)
	if canonical.Side(l.lifecycle.Side) == "SHORT" {
		direction = -1
	}
	for i := range l.events {
		event := &l.events[i]
		event.Gross = new(big.Rat)
		if !event.Valid {
			continue
		}
		if event.IsOpen {
			l.applyOpen(&state, event.Quantity, event.Price)
			continue
		}
		if event.IsClose {
			gross := l.applyClose(&state, event.Quantity, event.Price, direction)
			event.Gross = gross
		}
	}
}

func (l *contributionLifecycleLedger) initialState() contributionPositionState {
	state := contributionPositionState{Quantity: new(big.Rat), Average: new(big.Rat)}
	if l.startQuantity != nil && l.startQuantity.Sign() > 0 && l.lifecycle.EntryPrice > 0 {
		state.Quantity = new(big.Rat).Set(l.startQuantity)
		state.Average = contributionFloatRat(l.lifecycle.EntryPrice)
	}
	return state
}

func (l *contributionLifecycleLedger) applyOpen(state *contributionPositionState, quantity, price *big.Rat) {
	if state.Quantity == nil {
		state.Quantity = new(big.Rat)
	}
	if state.Average == nil {
		state.Average = new(big.Rat)
	}
	newQuantity := new(big.Rat).Add(state.Quantity, quantity)
	if newQuantity.Sign() == 0 {
		state.Quantity = new(big.Rat)
		state.Average = new(big.Rat)
		return
	}
	if state.Quantity.Sign() == 0 {
		state.Average = new(big.Rat).Set(price)
	} else {
		weighted := new(big.Rat).Mul(state.Quantity, state.Average)
		weighted.Add(weighted, new(big.Rat).Mul(quantity, price))
		state.Average = new(big.Rat).Quo(weighted, newQuantity)
	}
	state.Quantity = newQuantity
}

func (l *contributionLifecycleLedger) applyClose(state *contributionPositionState, quantity, price *big.Rat, direction int64) *big.Rat {
	if state.Quantity == nil || state.Quantity.Sign() == 0 || state.Average == nil {
		return new(big.Rat)
	}
	closed := new(big.Rat).Set(quantity)
	if closed.Cmp(state.Quantity) > 0 {
		closed = new(big.Rat).Set(state.Quantity)
	}
	diff := new(big.Rat).Sub(price, state.Average)
	gross := new(big.Rat).Mul(diff, closed)
	if direction < 0 {
		gross.Neg(gross)
	}
	state.Quantity.Sub(state.Quantity, closed)
	if state.Quantity.Sign() == 0 {
		state.Quantity = new(big.Rat)
		state.Average = new(big.Rat)
	}
	return gross
}

func (l *contributionLifecycleLedger) stateAt(boundaryMs int64) contributionPositionState {
	state := l.initialState()
	direction := int64(1)
	if canonical.Side(l.lifecycle.Side) == "SHORT" {
		direction = -1
	}
	boundaryNs := boundaryMs * int64(1_000_000)
	for _, event := range l.events {
		if event.OccurredNs >= boundaryNs {
			break
		}
		if !event.Valid {
			continue
		}
		if event.IsOpen {
			l.applyOpen(&state, event.Quantity, event.Price)
		} else if event.IsClose {
			l.applyClose(&state, event.Quantity, event.Price, direction)
		}
	}
	return state
}

func (l *contributionLifecycleLedger) eventRange(fromMs, toMs int64, terminalIncluded bool) []contributionLedgerEvent {
	startNs := fromMs * int64(1_000_000)
	endNs := toMs * int64(1_000_000)
	var out []contributionLedgerEvent
	for _, event := range l.events {
		include := event.OccurredNs >= startNs &&
			(event.OccurredNs < endNs || (terminalIncluded && event.OccurredNs == endNs))
		if include {
			out = append(out, event)
		}
	}
	return out
}

func (l *contributionLifecycleLedger) fundingRange(fromMs, toMs int64, terminalIncluded bool) []FundingEntry {
	var out []FundingEntry
	for _, entry := range l.funding {
		timeMs := entry.TimeMs
		if timeMs <= 0 && entry.TimeNs > 0 {
			timeMs = entry.TimeNs / int64(1_000_000)
		}
		if timeMs >= fromMs && (timeMs < toMs || (terminalIncluded && timeMs == toMs)) {
			out = append(out, entry)
		}
	}
	return out
}

func contributionUnrealized(state contributionPositionState, mark *big.Rat, side string) *big.Rat {
	if state.Quantity == nil || state.Quantity.Sign() == 0 || mark == nil || mark.Sign() == 0 {
		return new(big.Rat)
	}
	diff := new(big.Rat).Sub(mark, state.Average)
	value := new(big.Rat).Mul(diff, state.Quantity)
	if canonical.Side(side) == "SHORT" {
		value.Neg(value)
	}
	return value
}

func (a *contributionAccountData) calculateLifecycle(lc *PositionLifecycle, ledger *contributionLifecycleLedger, periods []PositionManagementPeriod) ([]ContributionSnapshot, error) {
	if len(periods) == 0 {
		if !contributionManualOrigin(lc.Origin) {
			return nil, nil
		}
		value := a.wholeLifecycleValue(lc, ledger, "manual:"+lc.ID, ContributionSegmentManual, ContributionSourceManualIndependent, "")
		if value.SegmentKey == "" {
			return nil, nil
		}
		value.LifecycleID = lc.ID
		value.PeriodID = 0
		value.ExchangeID = a.exchangeForLedger(ledger)
		return []ContributionSnapshot{value}, nil
	}
	var snapshots []ContributionSnapshot
	var splitGaps []ContributionGap
	var invalidTraderSnapshots []ContributionSnapshot
	for i, period := range periods {
		periodEnd := period.EndedAt
		if periodEnd <= 0 {
			if lc.EndAt > 0 {
				periodEnd = lc.EndAt
			} else {
				periodEnd = a.q.ToMs
			}
		}
		segStart := maxInt64(period.StartedAt, a.q.FromMs)
		segEnd := minInt64(periodEnd, a.q.ToMs)
		if segEnd <= segStart {
			if i != len(periods)-1 || periodEnd != lc.EndAt || lc.EndAt < a.q.FromMs || lc.EndAt >= a.q.ToMs {
				continue
			}
			endNs := lc.EndAt * int64(1_000_000)
			terminalClose := false
			for _, event := range ledger.events {
				if event.OccurredNs == endNs && event.IsClose {
					terminalClose = true
					break
				}
			}
			if !terminalClose {
				continue
			}
			segEnd = minInt64(a.q.ToMs, lc.EndAt+1)
		}
		startUnrealized, startMark, startOk, startGap := a.boundaryUnrealized(lc, ledger, periods, segStart, true)
		endUnrealized, endMark, endOk, endGap := a.boundaryUnrealized(lc, ledger, periods, segEnd, false)
		terminalIncluded := lc.EndAt > 0 && segEnd == lc.EndAt && a.q.ToMs > lc.EndAt
		events := ledger.eventRange(segStart, segEnd, terminalIncluded)
		funding := ledger.fundingRange(segStart, segEnd, terminalIncluded)
		realized, fees, eventGaps := contributionEventSums(events)
		fundingSum, fundingGaps := contributionFundingSum(funding, a.fundingCursors, segStart, segEnd)
		evidence, operations := contributionLifecycleEvidence(events, funding)
		gaps := append([]ContributionGap{}, fundingGaps...)
		gaps = contributionMergeGaps(gaps, eventGaps)
		if ledger.missingStartState {
			gaps = contributionMergeGaps(gaps, []ContributionGap{{
				Code: "missing_handover_mark", EvidenceID: "lifecycle:" + lc.ID,
				Message: "no starting mark quantity for pre-window or external lifecycle",
			}})
		}
		if !startOk {
			gaps = append(gaps, startGap)
			if contributionHandoverMarkGap(startGap) {
				splitGaps = contributionMergeGaps(splitGaps, []ContributionGap{startGap})
			}
		}
		if !endOk {
			gaps = append(gaps, endGap)
			if contributionHandoverMarkGap(endGap) {
				splitGaps = contributionMergeGaps(splitGaps, []ContributionGap{endGap})
			}
		}
		floating := new(big.Rat).Sub(endUnrealized, startUnrealized)
		knownSubtotal := new(big.Rat).Sub(realized, fees)
		knownSubtotal.Add(knownSubtotal, fundingSum)
		knownSubtotal.Add(knownSubtotal, floating)
		snapshot := ContributionSnapshot{
			AccountKey: lc.AccountKey, ExchangeID: a.exchangeForLedger(ledger),
			LifecycleID: lc.ID, PeriodID: period.ID,
			SegmentKey: fmt.Sprintf("period:%d", period.ID), SegmentKind: ContributionSegmentTrader,
			SegmentSource: ContributionSourceManagementPeriod, TraderID: period.TraderID,
			FromMs: segStart, ToMs: segEnd,
			Complete: len(gaps) == 0, AmountKnown: len(gaps) == 0,
			State:         ContributionStateKnown,
			RealizedGross: contributionFormatRat(realized),
			FloatingPnL:   contributionFormatRat(floating),
			Fees:          contributionFormatRat(fees), Funding: contributionFormatRat(fundingSum),
			OpeningUnrealized: contributionFormatRat(startUnrealized),
			EndingUnrealized:  contributionFormatRat(endUnrealized),
			KnownSubtotal:     contributionFormatRat(knownSubtotal),
			Net:               contributionFormatRat(knownSubtotal),
			Gaps:              gaps, EvidenceIDs: evidence, OperationIDs: operations,
		}
		if len(gaps) > 0 {
			snapshot.Net = ""
			snapshot.State = ContributionStateUnknown
			snapshot.Complete = false
			snapshot.AmountKnown = false
			invalidTraderSnapshots = append(invalidTraderSnapshots, snapshot)
			continue
		}
		if knownSubtotal.Sign() == 0 {
			snapshot.State = ContributionStateKnownZero
		}
		snapshot.OpeningUnrealized = contributionFormatRat(startUnrealized)
		if startMark.Valid {
			// The decimal component stays authoritative; the mark itself is
			// persisted in trader_contribution_boundary_marks when re-fetched.
		}
		_ = endMark
		_ = i
		snapshots = append(snapshots, snapshot)
	}
	snapshots = append(snapshots, invalidTraderSnapshots...)
	if len(splitGaps) > 0 {
		if whole := a.wholeLifecycleValue(lc, ledger, "unattributed:"+lc.ID, ContributionSegmentUnattributed, ContributionSourceMissingHandover, ""); whole.SegmentKey != "" {
			whole.Complete = false
			if whole.AmountKnown {
				whole.State = ContributionStateKnownUnattributed
			} else {
				whole.State = ContributionStateUnknown
			}
			whole.Gaps = append(whole.Gaps, splitGaps...)
			snapshots = append(snapshots, whole)
		}
		return snapshots, nil
	}
	if manualTail, ok, err := a.calculateManualTail(lc, ledger, periods); err != nil {
		return nil, err
	} else if ok {
		snapshots = append(snapshots, manualTail)
	}
	return snapshots, nil
}

func contributionHandoverMarkGap(gap ContributionGap) bool {
	return gap.Code == "missing_handover_mark" && strings.HasPrefix(gap.EvidenceID, "handover:")
}

func contributionManualOrigin(origin string) bool {
	switch origin {
	case LifecycleOriginManual, LifecycleOriginExternal, LifecycleOriginSelf:
		return true
	default:
		return false
	}
}

func (a *contributionAccountData) calculateManualTail(lc *PositionLifecycle, ledger *contributionLifecycleLedger, periods []PositionManagementPeriod) (ContributionSnapshot, bool, error) {
	if len(periods) == 0 {
		return ContributionSnapshot{}, false, nil
	}
	last := periods[len(periods)-1]
	if last.EndReason != PeriodEndManualOnly || last.EndedAt <= 0 {
		return ContributionSnapshot{}, false, nil
	}
	start := maxInt64(last.EndedAt, a.q.FromMs)
	end := a.q.ToMs
	if lc.EndAt > 0 && lc.EndAt < end {
		end = lc.EndAt
	}
	if end <= start {
		return ContributionSnapshot{}, false, nil
	}
	startUnrealized, _, startOk, startGap := a.boundaryUnrealized(lc, ledger, periods, start, true)
	endUnrealized, _, endOk, endGap := a.boundaryUnrealized(lc, ledger, periods, end, false)
	gaps := []ContributionGap{}
	if !startOk {
		gaps = append(gaps, startGap)
	}
	if !endOk {
		gaps = append(gaps, endGap)
	}
	terminalIncluded := lc.EndAt > 0 && end == lc.EndAt && a.q.ToMs > lc.EndAt
	events := ledger.eventRange(start, end, terminalIncluded)
	funding := ledger.fundingRange(start, end, terminalIncluded)
	realized, fees, eventGaps := contributionEventSums(events)
	gaps = contributionMergeGaps(gaps, eventGaps)
	fundingSum, fundingGaps := contributionFundingSum(funding, a.fundingCursors, start, end)
	gaps = append(gaps, fundingGaps...)
	floating := new(big.Rat).Sub(endUnrealized, startUnrealized)
	net := new(big.Rat).Sub(realized, fees)
	net.Add(net, fundingSum)
	net.Add(net, floating)
	evidence, operations := contributionLifecycleEvidence(events, funding)
	snapshot := ContributionSnapshot{
		AccountKey: lc.AccountKey, ExchangeID: a.exchangeForLedger(ledger),
		LifecycleID: lc.ID, SegmentKey: fmt.Sprintf("manual:%s:%d", lc.ID, last.EndedAt),
		SegmentKind: ContributionSegmentManual, SegmentSource: ContributionSourceManualOnly,
		FromMs: start, ToMs: end, Complete: len(gaps) == 0, AmountKnown: len(gaps) == 0,
		State: ContributionStateKnown, RealizedGross: contributionFormatRat(realized),
		FloatingPnL: contributionFormatRat(floating), Fees: contributionFormatRat(fees),
		Funding:           contributionFormatRat(fundingSum),
		OpeningUnrealized: contributionFormatRat(startUnrealized),
		EndingUnrealized:  contributionFormatRat(endUnrealized),
		KnownSubtotal:     contributionFormatRat(net), Net: contributionFormatRat(net),
		Gaps: gaps, EvidenceIDs: evidence, OperationIDs: operations,
	}
	if len(gaps) > 0 {
		snapshot.AmountKnown = false
		snapshot.State = ContributionStateUnknown
		snapshot.Net = ""
	} else if net.Sign() == 0 {
		snapshot.State = ContributionStateKnownZero
	}
	return snapshot, true, nil
}

func (a *contributionAccountData) boundaryUnrealized(lc *PositionLifecycle, ledger *contributionLifecycleLedger, periods []PositionManagementPeriod, boundaryMs int64, isStart bool) (*big.Rat, contributionResolvedMark, bool, ContributionGap) {
	state := ledger.stateAt(boundaryMs)
	if state.Quantity == nil || state.Quantity.Sign() == 0 {
		return new(big.Rat), contributionResolvedMark{}, true, ContributionGap{}
	}
	if !isStart && lc.EndAt > 0 && boundaryMs == lc.EndAt && a.q.ToMs > lc.EndAt {
		return new(big.Rat), contributionResolvedMark{Valid: true}, true, ContributionGap{}
	}
	existing := a.existingBoundaryMark(lc, periods, boundaryMs)
	resolved := a.resolveBoundaryMark(lc, boundaryMs, state.Quantity, existing)
	if !resolved.Valid {
		evidenceID := fmt.Sprintf("boundary:%s:%d", lc.ID, boundaryMs)
		for _, period := range periods {
			if period.StartedAt == boundaryMs && boundaryMs > lc.StartAt {
				evidenceID = fmt.Sprintf("handover:%d", period.ID)
				break
			}
		}
		return new(big.Rat), resolved, false, ContributionGap{
			Code: "missing_handover_mark", EvidenceID: evidenceID,
			Message: "no fresh exchange_positions mark with matching net quantity at the boundary",
		}
	}
	return contributionUnrealized(state, resolved.Price, lc.Side), resolved, true, ContributionGap{}
}

func (a *contributionAccountData) existingBoundaryMark(lc *PositionLifecycle, periods []PositionManagementPeriod, boundaryMs int64) HandoverMark {
	for _, period := range periods {
		if period.StartedAt == boundaryMs &&
			(boundaryMs > lc.StartAt || (period.MarkPrice > 0 && period.MarkTime > 0 && period.MarkSource == ContributionMarkSourceExchangePositions)) {
			return HandoverMark{
				Price:  contributionRatStringFloat(period.MarkPrice),
				TimeMs: period.MarkTime, Quantity: contributionRatStringFloat(period.MarkQuantity),
				Source: period.MarkSource,
			}
		}
	}
	if boundaryMs != lc.StartAt && lc.MarkTime <= lc.StartAt {
		return HandoverMark{}
	}
	return HandoverMark{
		Price: contributionRatStringFloat(lc.MarkPrice), TimeMs: lc.MarkTime,
		Quantity: contributionRatStringFloat(lc.Quantity),
		Source:   ContributionMarkSourceExchangePositions,
	}
}

func contributionRatStringFloat(v float64) string {
	return contributionFormatRat(contributionFloatRat(v))
}

func (a *contributionAccountData) resolveBoundaryMark(lc *PositionLifecycle, boundaryMs int64, netQuantity *big.Rat, existing HandoverMark) contributionResolvedMark {
	key := contributionBoundaryKey(lc.ID, boundaryMs)
	if cached, ok := a.resolvedMarks[key]; ok {
		return cached
	}
	if stored, ok := a.boundaryByKey[key]; ok {
		candidate := HandoverMark{
			Price: stored.Price, TimeMs: stored.MarkTimeMs, Quantity: stored.Quantity, Source: stored.Source,
		}
		if resolved, valid := contributionValidateMark(candidate, boundaryMs, netQuantity); valid {
			resolved.EvidenceID = stored.EvidenceID
			a.resolvedMarks[key] = resolved
			return resolved
		}
	}
	if resolved, valid := contributionValidateMark(existing, boundaryMs, netQuantity); valid {
		resolved.EvidenceID = fmt.Sprintf("mark:%s:%d", lc.ID, boundaryMs)
		a.resolvedMarks[key] = resolved
		return resolved
	}
	if a.resolver != nil {
		refetched, err := a.resolver(HandoverMarkRequest{
			AccountKey: lc.AccountKey, ExchangeID: a.exchangeID(lc), LifecycleID: lc.ID,
			Contract: lc.Contract, Side: lc.Side, BoundaryMs: boundaryMs, Existing: existing,
		})
		if err == nil {
			if resolved, valid := contributionValidateMark(refetched, boundaryMs, netQuantity); valid {
				resolved.EvidenceID = fmt.Sprintf("mark:%s:%d", lc.ID, boundaryMs)
				a.resolvedMarks[key] = resolved
				a.pendingBoundaryMark = append(a.pendingBoundaryMark, contributionBoundaryMarkRecord{
					AccountKey: lc.AccountKey, ExchangeID: a.exchangeID(lc), LifecycleID: lc.ID,
					BoundaryMs: boundaryMs, Price: refetched.Price, Quantity: refetched.Quantity,
					MarkTimeMs: refetched.TimeMs, Source: refetched.Source,
					EvidenceID: resolved.EvidenceID, ResolvedAtMs: a.nowMs,
				})
				return resolved
			}
		}
	}
	invalid := contributionResolvedMark{Valid: false}
	a.resolvedMarks[key] = invalid
	return invalid
}

func contributionValidateMark(mark HandoverMark, boundaryMs int64, netQuantity *big.Rat) (contributionResolvedMark, bool) {
	if mark.Source != ContributionMarkSourceExchangePositions || mark.TimeMs <= 0 {
		return contributionResolvedMark{}, false
	}
	if mark.TimeMs > boundaryMs || boundaryMs-mark.TimeMs > 30_000 {
		return contributionResolvedMark{}, false
	}
	price, err := contributionRat(mark.Price, 0)
	if err != nil || price.Sign() <= 0 {
		return contributionResolvedMark{}, false
	}
	quantity, err := contributionRat(mark.Quantity, 0)
	if err != nil || quantity.Sign() <= 0 || !contributionNearlyEqual(quantity, netQuantity) {
		return contributionResolvedMark{}, false
	}
	return contributionResolvedMark{Mark: mark, Price: price, Quantity: quantity, Valid: true}, true
}

func (a *contributionAccountData) exchangeID(lc *PositionLifecycle) string {
	for _, fill := range a.fills {
		if fill.AccountKey == lc.AccountKey && fill.ExchangeID != "" {
			return fill.ExchangeID
		}
	}
	for _, entry := range a.funding {
		if entry.AccountKey == lc.AccountKey && entry.ExchangeID != "" {
			return entry.ExchangeID
		}
	}
	return ""
}

func (a *contributionAccountData) exchangeForLedger(ledger *contributionLifecycleLedger) string {
	return a.exchangeID(ledger.lifecycle)
}

func contributionEventSums(events []contributionLedgerEvent) (*big.Rat, *big.Rat, []ContributionGap) {
	realized := new(big.Rat)
	fees := new(big.Rat)
	var gaps []ContributionGap
	for _, event := range events {
		gaps = contributionMergeGaps(gaps, event.Gaps)
		if !event.Valid {
			continue
		}
		if event.Gross != nil && event.IsClose {
			realized.Add(realized, event.Gross)
		}
		if event.FeeCost != nil {
			fees.Add(fees, event.FeeCost)
		}
	}
	return realized, fees, gaps
}

func contributionFundingSum(entries []FundingEntry, cursors []FundingSyncCursor, fromMs, toMs int64) (*big.Rat, []ContributionGap) {
	total := new(big.Rat)
	var gaps []ContributionGap
	for _, entry := range entries {
		if !entry.AmountKnown {
			gaps = append(gaps, ContributionGap{
				Code: "funding_amount_unknown", EvidenceID: fmt.Sprintf("funding:%d", entry.ID),
				Message: "the funding flow exists but its amount is unknown",
			})
			continue
		}
		amount, err := contributionRat(entry.RawAmount, entry.Amount)
		if err != nil {
			gaps = append(gaps, ContributionGap{
				Code: "funding_amount_invalid", EvidenceID: fmt.Sprintf("funding:%d", entry.ID),
				Message: "the funding amount is not a valid decimal",
			})
			continue
		}
		total.Add(total, amount)
	}
	for _, cursor := range cursors {
		if !cursor.AmountUnknown {
			continue
		}
		if cursor.GapToMs <= cursor.GapFromMs {
			continue
		}
		if cursor.GapFromMs < toMs && cursor.GapToMs > fromMs {
			gaps = append(gaps, ContributionGap{
				Code: "funding_cursor_gap", EvidenceID: fmt.Sprintf("funding_cursor:%d", cursor.ID),
				Message: "the funding sync cursor records an unknown range overlapping this segment",
			})
		}
	}
	return total, gaps
}

func contributionLifecycleEvidence(events []contributionLedgerEvent, funding []FundingEntry) ([]string, []string) {
	var evidence, operations []string
	for _, event := range events {
		evidence = append(evidence, event.EvidenceIDs...)
		operations = append(operations, event.OperationIDs...)
		if event.OperationID != "" {
			operations = append(operations, event.OperationID)
		}
	}
	for _, entry := range funding {
		if entry.FlowID != "" {
			evidence = append(evidence, "funding:"+entry.ExchangeID+":"+entry.FlowID)
		} else {
			evidence = append(evidence, fmt.Sprintf("funding_row:%d", entry.ID))
		}
		if entry.OperationID != "" {
			operations = append(operations, entry.OperationID)
			evidence = append(evidence, "intent:"+entry.OperationID)
		}
	}
	return contributionUniqueSorted(evidence), contributionUniqueSorted(operations)
}

func (a *contributionAccountData) wholeLifecycleValue(lc *PositionLifecycle, ledger *contributionLifecycleLedger, segmentKey, kind, source, traderID string) ContributionSnapshot {
	start := maxInt64(lc.StartAt, a.q.FromMs)
	end := a.q.ToMs
	if lc.EndAt > 0 && lc.EndAt < end {
		end = lc.EndAt
	}
	if end <= start {
		return ContributionSnapshot{}
	}
	var gaps []ContributionGap
	if ledger.missingStartState {
		gaps = append(gaps, ContributionGap{
			Code: "missing_handover_mark", EvidenceID: "lifecycle:" + lc.ID,
			Message: "no starting mark quantity for pre-window or external lifecycle",
		})
	}
	startState := ledger.stateAt(start)
	startUnrealized := new(big.Rat)
	if startState.Quantity != nil && startState.Quantity.Sign() != 0 {
		existing := HandoverMark{
			Price: contributionRatStringFloat(lc.MarkPrice), TimeMs: lc.MarkTime,
			Quantity: contributionRatStringFloat(lc.Quantity),
			Source:   ContributionMarkSourceExchangePositions,
		}
		resolved := a.resolveBoundaryMark(lc, start, startState.Quantity, existing)
		if !resolved.Valid {
			gaps = append(gaps, ContributionGap{
				Code: "missing_start_mark", EvidenceID: fmt.Sprintf("boundary:%s:%d", lc.ID, start),
			})
		} else {
			startUnrealized = contributionUnrealized(startState, resolved.Price, lc.Side)
		}
	}
	endUnrealized := new(big.Rat)
	closedAtEnd := lc.EndAt > 0 && end == lc.EndAt
	if !closedAtEnd {
		endState := ledger.stateAt(end)
		if endState.Quantity != nil && endState.Quantity.Sign() != 0 {
			existing := HandoverMark{
				Price: contributionRatStringFloat(lc.MarkPrice), TimeMs: lc.MarkTime,
				Quantity: contributionRatStringFloat(lc.Quantity),
				Source:   ContributionMarkSourceExchangePositions,
			}
			resolved := a.resolveBoundaryMark(lc, end, endState.Quantity, existing)
			if !resolved.Valid {
				gaps = append(gaps, ContributionGap{
					Code: "missing_end_mark", EvidenceID: fmt.Sprintf("boundary:%s:%d", lc.ID, end),
				})
			} else {
				endUnrealized = contributionUnrealized(endState, resolved.Price, lc.Side)
			}
		}
	}
	terminalIncluded := lc.EndAt > 0 && end == lc.EndAt && a.q.ToMs > lc.EndAt
	events := ledger.eventRange(start, end, terminalIncluded)
	funding := ledger.fundingRange(start, end, terminalIncluded)
	realized, fees, eventGaps := contributionEventSums(events)
	fundingSum, fundingGaps := contributionFundingSum(funding, a.fundingCursors, start, end)
	gaps = contributionMergeGaps(gaps, eventGaps)
	gaps = append(gaps, fundingGaps...)
	floating := new(big.Rat).Sub(endUnrealized, startUnrealized)
	net := new(big.Rat).Sub(realized, fees)
	net.Add(net, fundingSum)
	net.Add(net, floating)
	evidence, operations := contributionLifecycleEvidence(events, funding)
	snapshot := ContributionSnapshot{
		AccountKey: lc.AccountKey, ExchangeID: a.exchangeID(lc), LifecycleID: lc.ID,
		SegmentKey: segmentKey, SegmentKind: kind, SegmentSource: source, TraderID: traderID,
		FromMs: start, ToMs: end, Complete: len(gaps) == 0, AmountKnown: len(gaps) == 0,
		State: ContributionStateKnown, RealizedGross: contributionFormatRat(realized),
		FloatingPnL: contributionFormatRat(floating), Fees: contributionFormatRat(fees),
		Funding:           contributionFormatRat(fundingSum),
		OpeningUnrealized: contributionFormatRat(startUnrealized),
		EndingUnrealized:  contributionFormatRat(endUnrealized),
		KnownSubtotal:     contributionFormatRat(net), Net: contributionFormatRat(net),
		Gaps: gaps, EvidenceIDs: evidence, OperationIDs: operations,
	}
	if len(gaps) > 0 {
		snapshot.AmountKnown = false
		snapshot.State = ContributionStateUnknown
		snapshot.Net = ""
	} else if net.Sign() == 0 {
		snapshot.State = ContributionStateKnownZero
	}
	return snapshot
}

func contributionBuildSummary(rows []contributionSnapshotRecord, q ContributionQuery) ContributionSummary {
	summary := ContributionSummary{FromMs: q.FromMs, ToMs: q.ToMs}
	snapshots := make([]ContributionSnapshot, 0, len(rows))
	for _, row := range rows {
		snapshot := row.public()
		if snapshot.Revision > summary.Revision {
			summary.Revision = snapshot.Revision
		}
		snapshots = append(snapshots, snapshot)
	}
	sort.SliceStable(snapshots, func(i, j int) bool {
		a, b := snapshots[i], snapshots[j]
		if a.AccountKey != b.AccountKey {
			return a.AccountKey < b.AccountKey
		}
		if a.FromMs != b.FromMs {
			return a.FromMs < b.FromMs
		}
		if a.ToMs != b.ToMs {
			return a.ToMs < b.ToMs
		}
		if a.TraderID != b.TraderID {
			return a.TraderID < b.TraderID
		}
		if a.LifecycleID != b.LifecycleID {
			return a.LifecycleID < b.LifecycleID
		}
		return a.SegmentKey < b.SegmentKey
	})
	traderMap := map[string][]ContributionSnapshot{}
	var manualSegments, unattributedSegments []ContributionSnapshot
	for _, snapshot := range snapshots {
		switch snapshot.SegmentKind {
		case ContributionSegmentTrader:
			if strings.TrimSpace(snapshot.TraderID) != "" {
				traderMap[snapshot.TraderID] = append(traderMap[snapshot.TraderID], snapshot)
			}
		case ContributionSegmentManual:
			manualSegments = append(manualSegments, snapshot)
		case ContributionSegmentUnattributed:
			unattributedSegments = append(unattributedSegments, snapshot)
		}
		summary.Gaps = contributionMergeGaps(summary.Gaps, snapshot.Gaps)
	}
	traderIDs := make([]string, 0, len(traderMap))
	for traderID := range traderMap {
		traderIDs = append(traderIDs, traderID)
	}
	sort.Strings(traderIDs)
	for _, traderID := range traderIDs {
		segments := traderMap[traderID]
		amount, complete, pending := contributionAggregate(segments, false)
		summary.Traders = append(summary.Traders, ContributionTraderSummary{
			TraderID: traderID, ContributionAmount: amount, Complete: complete,
			PendingReview: pending, Segments: segments,
		})
	}
	summary.Manual = contributionBucket(manualSegments, ContributionSegmentManual)
	summary.Unattributed = contributionBucket(unattributedSegments, ContributionSegmentUnattributed)
	summary.Conservation = contributionConservation(snapshots)
	return summary
}

func contributionAggregate(segments []ContributionSnapshot, unattributed bool) (ContributionAmount, bool, bool) {
	amount := ContributionAmount{Present: len(segments) > 0}
	complete := len(segments) > 0
	pending := false
	sum := new(big.Rat)
	allKnown := true
	allUnattributed := true
	for _, segment := range segments {
		complete = complete && segment.Complete
		pending = pending || segment.PendingReview
		amount.Gaps = contributionMergeGaps(amount.Gaps, segment.Gaps)
		if !segment.AmountKnown || segment.Net == "" {
			allKnown = false
			allUnattributed = false
			continue
		}
		value, err := contributionRat(segment.Net, 0)
		if err != nil {
			allKnown = false
			continue
		}
		sum.Add(sum, value)
		if segment.State != ContributionStateKnownUnattributed {
			allUnattributed = false
		}
	}
	if !amount.Present {
		return amount, false, false
	}
	amount.AmountKnown = allKnown
	if !allKnown {
		amount.State = ContributionStateUnknown
		return amount, false, pending
	}
	amount.Net = contributionFormatRat(sum)
	switch {
	case unattributed && allUnattributed:
		amount.State = ContributionStateKnownUnattributed
	case sum.Sign() == 0:
		amount.State = ContributionStateKnownZero
	default:
		amount.State = ContributionStateKnown
	}
	return amount, complete, pending
}

func contributionBucket(segments []ContributionSnapshot, kind string) ContributionBucket {
	bucket := ContributionBucket{Segments: segments}
	amount, _, _ := contributionAggregate(segments, kind == ContributionSegmentUnattributed)
	bucket.ContributionAmount = amount
	return bucket
}

func contributionMergeGaps(existing []ContributionGap, more []ContributionGap) []ContributionGap {
	seen := map[string]bool{}
	out := append([]ContributionGap{}, existing...)
	for _, gap := range existing {
		seen[gap.Code+"\x1f"+gap.EvidenceID] = true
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

func contributionConservation(snapshots []ContributionSnapshot) []ContributionConservation {
	type accountState struct {
		known      *big.Rat
		expected   *big.Rat
		gaps       []ContributionGap
		hasAny     bool
		hasUnknown bool
	}
	byAccount := map[string]*accountState{}
	var order []string
	for _, snapshot := range snapshots {
		state := byAccount[snapshot.AccountKey]
		if state == nil {
			state = &accountState{known: new(big.Rat), expected: new(big.Rat)}
			byAccount[snapshot.AccountKey] = state
			order = append(order, snapshot.AccountKey)
		}
		state.hasAny = true
		state.gaps = contributionMergeGaps(state.gaps, snapshot.Gaps)
		if snapshot.AmountKnown && snapshot.Net != "" {
			if value, err := contributionRat(snapshot.Net, 0); err == nil {
				state.known.Add(state.known, value)
				state.expected.Add(state.expected, value)
			}
		}
		if !snapshot.AmountKnown {
			state.hasUnknown = true
			if snapshot.SegmentKind == ContributionSegmentUnattributed &&
				snapshot.SegmentSource == ContributionSourceMissingEvidence &&
				snapshot.KnownSubtotal != "" {
				if value, err := contributionRat(snapshot.KnownSubtotal, 0); err == nil {
					state.expected.Add(state.expected, value)
				}
			}
		}
	}
	sort.Strings(order)
	out := make([]ContributionConservation, 0, len(order))
	for _, account := range order {
		state := byAccount[account]
		classified := contributionFormatRat(state.known)
		expected := contributionFormatRat(state.expected)
		difference := contributionFormatRat(new(big.Rat).Sub(state.expected, state.known))
		conservation := ContributionConservation{
			AccountKey:  account,
			Complete:    len(state.gaps) == 0 && difference == "0" && !state.hasUnknown,
			ExpectedNet: expected, ClassifiedNet: classified, Difference: difference, Gaps: state.gaps,
		}
		if !conservation.Complete {
			if len(conservation.Gaps) == 0 && difference != "0" {
				conservation.Gaps = append(conservation.Gaps, ContributionGap{
					Code: "conservation_mismatch", EvidenceID: "account:" + account,
					Message: "classified contribution does not equal the whole-account total",
				})
			}
		}
		out = append(out, conservation)
	}
	return out
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
