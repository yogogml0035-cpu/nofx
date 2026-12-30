package gate

import (
	"fmt"
	"math"
	"math/big"
	"nofx/logger"
	"nofx/market"
	"nofx/store"
	"nofx/trader/syncloop"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/antihax/optional"
	"github.com/gate/gateapi-go/v7"
	"gorm.io/gorm"
)

const gateFillPageSize = 100

// GateTradeLeg is one economic leg of a fill. A reversal has two legs at the
// same price and fee rate; Index only orders them internally.
type GateTradeLeg struct {
	Index       int
	Action      string
	Quantity    float64
	RawQuantity string
	Fee         float64
	RawFee      string
}

// GateTrade is one external fill. Raw decimals and ExecTimeNs are the evidence;
// the float fields are derived for the existing position projection.
type GateTrade struct {
	Symbol      string
	TradeID     string
	OrderID     string
	Side        string // buy or sell
	FillPrice   float64
	FillQty     float64 // In base currency (e.g., ETH), not contracts
	Fee         float64 // magnitude for the legacy aggregate; RawFee keeps the sign
	FeeAsset    string
	ExecTime    time.Time
	ProfitLoss  float64
	OrderType   string
	OrderAction string // dominant action: close when a reversal closes an old leg
	OrderText   string
	Role        string // maker / taker

	Legs          []GateTradeLeg
	RawPrice      string
	RawQuantity   string
	RawCloseSize  string
	RawFee        string
	FeeSign       int
	FeeSigned     float64
	ExecTimeNs    int64
	CreateTimeRaw string
}

// GetTrades retrieves one page of trade records from Gate. It keeps the old
// signature for callers that only need the newest page; the continuous sync
// uses GetTradesPaged.
func (t *GateTrader) GetTrades(startTime time.Time, limit int) ([]GateTrade, error) {
	if limit <= 0 {
		limit = gateFillPageSize
	}
	if limit > 1000 {
		limit = 1000
	}
	return t.GetTradesPaged(startTime.UnixMilli(), time.Now().UTC().UnixMilli(), 0, limit)
}

// GetTradesPaged reads one page of [fromMs, toMs] at the given offset. The
// caller fixes toMs at sync start, so later pages keep the same bound.
func (t *GateTrader) GetTradesPaged(fromMs, toMs int64, offset, limit int) ([]GateTrade, error) {
	trades, _, err := t.getTradesPage(fromMs, toMs, offset, limit)
	if err == nil {
		sort.SliceStable(trades, func(i, j int) bool {
			if trades[i].ExecTimeNs != trades[j].ExecTimeNs {
				return trades[i].ExecTimeNs < trades[j].ExecTimeNs
			}
			return trades[i].TradeID < trades[j].TradeID
		})
	}
	return trades, err
}

func (t *GateTrader) getTradesPage(fromMs, toMs int64, offset, limit int) ([]GateTrade, int, error) {
	if limit <= 0 {
		limit = gateFillPageSize
	}
	if limit > 1000 {
		limit = 1000
	}
	if offset < 0 {
		offset = 0
	}
	fromSeconds := int64(1)
	if fromMs > 0 {
		fromSeconds = fromMs / 1000
	}
	if fromSeconds < 1 {
		fromSeconds = 1
	}
	toSeconds := toMs / 1000
	if toSeconds < fromSeconds {
		return nil, 0, nil
	}
	trades, _, err := t.client.FuturesApi.GetMyTradesWithTimeRange(t.ctx, "usdt", &gateapi.GetMyTradesWithTimeRangeOpts{
		From:   optional.NewInt64(fromSeconds),
		To:     optional.NewInt64(toSeconds),
		Limit:  optional.NewInt32(int32(limit)),
		Offset: optional.NewInt32(int32(offset)),
	})
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get trade history: %w", err)
	}
	rawReturned := len(trades)
	logger.Debugf("📥 Received %d raw trades from Gate page offset=%d", len(trades), offset)
	result := make([]GateTrade, 0, len(trades))
	for _, trade := range trades {
		converted, err := t.convertTimeRangeTrade(trade)
		if err != nil {
			return nil, 0, err
		}
		if converted != nil {
			result = append(result, *converted)
		}
	}
	return result, rawReturned, nil
}

func (t *GateTrader) convertTimeRangeTrade(trade gateapi.MyFuturesTradeTimeRange) (*GateTrade, error) {
	tradeID := strings.TrimSpace(trade.TradeId)
	orderID := strings.TrimSpace(trade.OrderId)
	if tradeID == "" {
		return nil, fmt.Errorf("gate trade has no fill id")
	}
	if orderID == "" {
		return nil, fmt.Errorf("gate trade %s has no order id", tradeID)
	}
	priceRat, err := parseDecimal("trade price", trade.Price)
	if err != nil || priceRat.Sign() <= 0 {
		logger.Infof("⚠️  Skip Gate trade %s: invalid fill price raw=%q: %v", tradeID, trade.Price, err)
		return nil, nil
	}
	spec, err := t.GetContractSpec(trade.Contract)
	if err != nil {
		return nil, fmt.Errorf("failed to get contract info for %s: %w", trade.Contract, err)
	}
	sizeRat, err := parseDecimal("trade size", trade.Size)
	if err != nil {
		return nil, fmt.Errorf("failed to parse trade %s: %w", tradeID, err)
	}
	if sizeRat.Sign() == 0 {
		return nil, nil
	}
	closeRat, err := parseOptionalRat("trade close_size", trade.CloseSize)
	if err != nil {
		return nil, fmt.Errorf("failed to parse trade %s: %w", tradeID, err)
	}
	feeRat, err := parseOptionalRat("trade fee", trade.Fee)
	if err != nil {
		return nil, fmt.Errorf("failed to parse trade %s fee: %w", tradeID, err)
	}
	feeSign := feeRat.Sign()
	if feeSign == 0 {
		feeSign = 1
	}
	absSize := new(big.Rat).Abs(sizeRat)
	absClose := new(big.Rat).Abs(closeRat)
	if closeRat.Sign() != 0 {
		if (closeRat.Sign() > 0) != (sizeRat.Sign() > 0) {
			return nil, fmt.Errorf("failed to parse trade %s: contradictory signs size=%q close_size=%q", tradeID, trade.Size, trade.CloseSize)
		}
		if absClose.Cmp(absSize) > 0 {
			return nil, fmt.Errorf("failed to parse trade %s: |close_size| %q exceeds |size| %q", tradeID, trade.CloseSize, trade.Size)
		}
	}

	side := "BUY"
	closeAction := "close_short"
	openAction := "open_long"
	if sizeRat.Sign() < 0 {
		side = "SELL"
		closeAction = "close_long"
		openAction = "open_short"
	}
	absBaseQty := contractBaseQtyRat(spec, absSize)
	absBaseQtyRaw := ratDecimal(absBaseQty)
	execNs := int64(math.Round(trade.CreateTime * 1e9))
	gate := &GateTrade{
		Symbol: trade.Contract, TradeID: tradeID, OrderID: orderID, Side: side,
		FillPrice: ratFloat(priceRat), FeeAsset: "USDT", ExecTime: time.Unix(0, execNs).UTC(),
		OrderType: "MARKET", OrderText: trade.Text, Role: trade.Role,
		RawPrice: trade.Price, RawQuantity: absBaseQtyRaw, RawCloseSize: trade.CloseSize, RawFee: trade.Fee,
		FeeSign: feeSign, FeeSigned: ratFloat(feeRat), ExecTimeNs: execNs,
		CreateTimeRaw: strconv.FormatFloat(trade.CreateTime, 'f', -1, 64),
	}
	feeAbs := new(big.Rat).Abs(feeRat)
	gate.Fee = ratFloat(feeAbs)
	feeCost := new(big.Rat).Neg(feeRat)

	switch {
	case closeRat.Sign() == 0:
		gate.FillQty = ratFloat(absBaseQty)
		gate.OrderAction = openAction
		gate.Legs = []GateTradeLeg{{
			Index: 0, Action: openAction, Quantity: gate.FillQty, RawQuantity: absBaseQtyRaw,
			Fee: ratFloat(feeCost), RawFee: trade.Fee,
		}}
	case absClose.Cmp(absSize) == 0:
		gate.FillQty = ratFloat(absBaseQty)
		gate.OrderAction = closeAction
		gate.Legs = []GateTradeLeg{{
			Index: 0, Action: closeAction, Quantity: gate.FillQty, RawQuantity: absBaseQtyRaw,
			Fee: ratFloat(feeCost), RawFee: trade.Fee,
		}}
	case absClose.Cmp(absSize) < 0:
		openPart := new(big.Rat).Sub(absSize, absClose)
		closeBaseQty := contractBaseQtyRat(spec, absClose)
		openBaseQty := contractBaseQtyRat(spec, openPart)
		closeRawFee := new(big.Rat).Mul(feeRat, new(big.Rat).Quo(absClose, absSize))
		openRawFee := new(big.Rat).Sub(feeRat, closeRawFee)
		closeFee := new(big.Rat).Neg(closeRawFee)
		openFee := new(big.Rat).Neg(openRawFee)
		gate.FillQty = ratFloat(absBaseQty)
		gate.OrderAction = closeAction
		gate.Legs = []GateTradeLeg{
			{
				Index: 0, Action: closeAction, Quantity: ratFloat(closeBaseQty),
				RawQuantity: ratDecimal(closeBaseQty), Fee: ratFloat(closeFee), RawFee: ratDecimal(closeRawFee),
			},
			{
				Index: 1, Action: openAction, Quantity: ratFloat(openBaseQty),
				RawQuantity: ratDecimal(openBaseQty), Fee: ratFloat(openFee), RawFee: ratDecimal(openRawFee),
			},
		}
	default:
		return nil, fmt.Errorf("failed to parse trade %s: unsupported close_size shape", tradeID)
	}
	return gate, nil
}

// contractBaseQtyRat returns |contracts| * quanto_multiplier as an exact rational
// so RawQuantity matches base-asset units used by fills, lifecycles, and marks.
func contractBaseQtyRat(spec ContractSpec, contracts *big.Rat) *big.Rat {
	abs := new(big.Rat).Abs(contracts)
	if spec.multiplier != nil {
		return new(big.Rat).Mul(abs, spec.multiplier)
	}
	return abs
}

func ratDecimal(r *big.Rat) string {
	if r == nil {
		return ""
	}
	s := r.FloatString(12)
	if strings.Contains(s, ".") {
		s = strings.TrimRight(s, "0")
		s = strings.TrimSuffix(s, ".")
	}
	if s == "" || s == "-" {
		return "0"
	}
	return s
}

// SyncOrdersFromGate pages the continuous fill ledger from the last reconciled
// position to a bound fixed at this sync's start. Every page commits its raw
// facts, links, recalculation start and cursor in one transaction.
func (t *GateTrader) SyncOrdersFromGate(traderID string, exchangeID string, exchangeType string, st *store.Store) error {
	if st == nil {
		return fmt.Errorf("store is nil")
	}
	nowMs := time.Now().UTC().UnixMilli()
	accountKey := t.ledgerAccountKey()
	if accountKey == "" {
		return fmt.Errorf("cannot confirm Gate account identity for the evidence ledger")
	}
	ledger := st.EvidenceLedger()
	cursor, err := ledger.BeginFillSync(exchangeID, accountKey, store.FillSyncStreamDefault, nowMs)
	if err != nil {
		return fmt.Errorf("failed to begin fill sync: %w", err)
	}
	runID, strategyVersion := t.runRefs()
	if cursor.CursorTimeMs < nowMs {
		triggerCache := make(map[string][]TriggerOrderView)
		cursor, err = t.syncFillWindow(ledger, st, cursor, exchangeID, exchangeType, accountKey,
			runID, strategyVersion, triggerCache)
		if err != nil {
			return err
		}
	}

	if err := t.SyncFundingLedger(st, exchangeID, accountKey); err != nil {
		logger.Infof("  ⚠️ Funding ledger sync skipped: %v", err)
	}
	// 生命周期总额只作交叉核对，不向任何管理期间分摊。
	if err := t.SyncPositionFunding(st, traderID); err != nil {
		logger.Infof("  ⚠️ Funding sync skipped: %v", err)
	}
	logger.Debugf("✅ Gate order sync completed: cursor=%d status=%s", cursor.CursorTimeMs, cursor.Status)
	return nil
}

func (t *GateTrader) syncFillWindow(
	ledger *store.EvidenceLedgerStore,
	st *store.Store,
	cursor store.FillSyncCursor,
	exchangeID, exchangeType, accountKey string,
	runID, strategyVersion int64,
	triggerCache map[string][]TriggerOrderView,
) (store.FillSyncCursor, error) {
	apiOffset := cursor.PageOffset
	if cursor.Reordered {
		apiOffset = 0
	}
	first, firstRaw, err := t.getTradesPage(cursor.CursorTimeMs, cursor.UpperBoundMs, apiOffset, gateFillPageSize)
	if err != nil {
		return cursor, fmt.Errorf("failed to read fill page: %w", err)
	}
	if cursor.Reordered || fillsNeedChronologicalReorder(first) {
		return t.applyReorderedFillWindow(ledger, st, cursor, first, firstRaw, exchangeID, exchangeType, accountKey,
			runID, strategyVersion, triggerCache)
	}

	next, err := t.applyFillPage(ledger, st, cursor, first, firstRaw, firstRaw < gateFillPageSize, false, false,
		exchangeID, exchangeType, accountKey, runID, strategyVersion, triggerCache)
	if err != nil {
		return cursor, err
	}
	cursor = next.Cursor
	if next.Done || firstRaw == 0 {
		return cursor, nil
	}
	for {
		trades, rawReturned, err := t.getTradesPage(cursor.CursorTimeMs, cursor.UpperBoundMs, cursor.PageOffset, gateFillPageSize)
		if err != nil {
			return cursor, fmt.Errorf("failed to read fill page: %w", err)
		}
		next, err = t.applyFillPage(ledger, st, cursor, trades, rawReturned, rawReturned < gateFillPageSize, false, false,
			exchangeID, exchangeType, accountKey, runID, strategyVersion, triggerCache)
		if err != nil {
			return cursor, err
		}
		cursor = next.Cursor
		if next.Done || rawReturned == 0 {
			return cursor, nil
		}
	}
}

func (t *GateTrader) applyReorderedFillWindow(
	ledger *store.EvidenceLedgerStore,
	st *store.Store,
	cursor store.FillSyncCursor,
	first []GateTrade,
	firstRaw int,
	exchangeID, exchangeType, accountKey string,
	runID, strategyVersion int64,
	triggerCache map[string][]TriggerOrderView,
) (store.FillSyncCursor, error) {
	collected := append([]GateTrade(nil), first...)
	seen := make(map[string]struct{}, len(first))
	for _, trade := range first {
		seen[trade.TradeID] = struct{}{}
	}
	complete := firstRaw < gateFillPageSize
	apiOffset := firstRaw
	stallPages := 0
	for !complete {
		trades, rawReturned, err := t.getTradesPage(cursor.CursorTimeMs, cursor.UpperBoundMs, apiOffset, gateFillPageSize)
		if err != nil {
			return cursor, fmt.Errorf("failed to read fill page: %w", err)
		}
		collected = append(collected, trades...)
		if rawReturned < gateFillPageSize {
			complete = true
			break
		}
		newExternalID := false
		for _, trade := range trades {
			if _, exists := seen[trade.TradeID]; exists {
				continue
			}
			seen[trade.TradeID] = struct{}{}
			newExternalID = true
		}
		if newExternalID {
			stallPages = 0
		} else {
			stallPages++
		}
		if stallPages >= 3 {
			break
		}
		apiOffset += rawReturned
	}
	sort.SliceStable(collected, func(i, j int) bool {
		return gateTradeBefore(collected[i], collected[j])
	})
	skip := cursor.PageOffset
	if skip > len(collected) {
		return cursor, fmt.Errorf("fill cursor offset %d exceeds fetched window %d", skip, len(collected))
	}
	if skip == len(collected) {
		if !complete {
			return cursor, fmt.Errorf("fill sync stalled before producing convertible facts")
		}
		next, err := t.applyFillPage(ledger, st, cursor, nil, 0, true, false, true,
			exchangeID, exchangeType, accountKey, runID, strategyVersion, triggerCache)
		if err != nil {
			return cursor, err
		}
		return next.Cursor, nil
	}
	for start := skip; start < len(collected); {
		end := start + gateFillPageSize
		if end > len(collected) {
			end = len(collected)
		}
		final := complete && end == len(collected)
		stalled := !complete && end == len(collected)
		next, err := t.applyFillPage(ledger, st, cursor, collected[start:end], end-start, final, stalled, true,
			exchangeID, exchangeType, accountKey, runID, strategyVersion, triggerCache)
		if err != nil {
			return cursor, err
		}
		cursor = next.Cursor
		if next.Done {
			return cursor, nil
		}
		start = end
	}
	return cursor, nil
}

func (t *GateTrader) applyFillPage(
	ledger *store.EvidenceLedgerStore,
	st *store.Store,
	cursor store.FillSyncCursor,
	trades []GateTrade,
	rawReturned int,
	final, stalled, reordered bool,
	exchangeID, exchangeType, accountKey string,
	runID, strategyVersion int64,
	triggerCache map[string][]TriggerOrderView,
) (store.FillPageResult, error) {
	raw := make([]store.RawFill, 0, len(trades))
	for _, trade := range trades {
		raw = append(raw, t.rawFill(trade, exchangeID, exchangeType, accountKey, runID, strategyVersion, triggerCache))
	}
	page := store.FillPage{
		ExchangeID: exchangeID, AccountKey: accountKey, Stream: store.FillSyncStreamDefault,
		Limit: gateFillPageSize, PageReturned: rawReturned, Final: final, Stalled: stalled, Reordered: reordered,
		Trades: raw, Cursor: cursor,
	}
	page.Project = func(tx *gorm.DB, applied store.AppliedFill) error {
		return t.projectFill(tx, st, applied)
	}
	page.Link = func(tx *gorm.DB, applied store.AppliedFill) error {
		return reconcileIntentReceiptTx(tx, applied)
	}
	result, err := ledger.ApplyFillPage(page)
	if err != nil {
		return result, fmt.Errorf("failed to apply fill page: %w", err)
	}
	return result, nil
}

func fillsNeedChronologicalReorder(trades []GateTrade) bool {
	for i := 1; i < len(trades); i++ {
		if gateTradeBefore(trades[i], trades[i-1]) {
			return true
		}
	}
	return false
}

func gateTradeBefore(a, b GateTrade) bool {
	if a.ExecTimeNs != b.ExecTimeNs {
		return a.ExecTimeNs < b.ExecTimeNs
	}
	return a.TradeID < b.TradeID
}

func (t *GateTrader) rawFill(trade GateTrade, exchangeID, exchangeType, accountKey string, runID, strategyVersion int64, triggerCache map[string][]TriggerOrderView) store.RawFill {
	stopOrderID := ""
	if strings.HasPrefix(trade.OrderAction, "close_") {
		stopOrderID = t.lookupTriggeredStopCached(trade.Symbol, trade.OrderAction, trade.OrderID, triggerCache)
	}
	legs := make([]store.RawFillLeg, 0, len(trade.Legs))
	for _, leg := range trade.Legs {
		legs = append(legs, store.RawFillLeg{
			Index: leg.Index, Action: leg.Action, Quantity: leg.Quantity,
			RawQuantity: leg.RawQuantity, Fee: leg.Fee, RawFee: leg.RawFee,
		})
	}
	return store.RawFill{
		ExchangeID: exchangeID, ExchangeType: exchangeType, AccountKey: accountKey,
		Symbol: trade.Symbol, ExchangeOrderID: trade.OrderID, ExchangeTradeID: trade.TradeID,
		Side: trade.Side, Price: trade.FillPrice, RawPrice: trade.RawPrice,
		Quantity: trade.FillQty, RawQuantity: trade.RawQuantity, RawCloseSize: trade.RawCloseSize,
		Fee: trade.Fee, RawFee: trade.RawFee, FeeSign: trade.FeeSign, FeeAsset: trade.FeeAsset,
		ExecTimeNs: trade.ExecTimeNs, CreateTimeRaw: trade.CreateTimeRaw,
		OrderType: trade.OrderType, OrderAction: trade.OrderAction, OrderText: trade.OrderText,
		Role: trade.Role, ProfitLoss: trade.ProfitLoss, RunID: runID, StrategyVersion: strategyVersion,
		StopOrderID: stopOrderID, Legs: legs,
	}
}

func (t *GateTrader) lookupTriggeredStopCached(symbol, action, ordinaryOrderID string, cache map[string][]TriggerOrderView) string {
	if ordinaryOrderID == "" {
		return ""
	}
	views, ok := cache[symbol]
	if !ok {
		listed, err := t.ListFinishedTriggerOrders(symbol)
		if err != nil {
			logger.Infof("  ⚠️ Finished trigger orders unavailable for %s: %v", symbol, err)
			cache[symbol] = nil
			return ""
		}
		views = listed
		cache[symbol] = views
	}
	normalized, err := normalizeSide(actionSide(action))
	if err != nil {
		return ""
	}
	for _, view := range views {
		if !view.KindKnown || view.Kind != ProtectiveStopLoss || view.Side != normalized {
			continue
		}
		if view.TradeID != ordinaryOrderID {
			continue
		}
		if view.FinishAs != "" && view.FinishAs != "succeeded" {
			continue
		}
		return view.OrderID()
	}
	return ""
}

func actionSide(action string) string {
	if strings.Contains(action, "short") {
		return "short"
	}
	return "long"
}

func (t *GateTrader) projectFill(tx *gorm.DB, st *store.Store, applied store.AppliedFill) error {
	if applied.OwnerTraderID == "" {
		// 来源不明：只登记证据，不建仓、不改仓。
		return nil
	}
	hasClose, hasOpen := false, false
	for _, leg := range applied.Legs {
		if strings.HasPrefix(leg.Action, "close_") {
			hasClose = true
		}
		if strings.HasPrefix(leg.Action, "open_") {
			hasOpen = true
		}
	}
	if applied.PositionStatus == store.PositionStatusClosed {
		// The raw fact and lifecycle link are stored; the already published
		// closed projection is left for the recalculation consumer.
		return nil
	}
	if applied.PositionID == 0 && (hasClose || !hasOpen) {
		// A close with no provable position is evidence only. A reversal whose
		// old position cannot be proved must not create a managed new leg.
		return nil
	}
	posStore := st.Position().Tx(tx)
	symbol := market.Normalize(strings.ReplaceAll(applied.Fill.Symbol, "_", ""))
	closeSide := ""
	for _, leg := range applied.Legs {
		if strings.HasPrefix(leg.Action, "close_") {
			closeSide = "LONG"
			if strings.Contains(leg.Action, "short") {
				closeSide = "SHORT"
			}
			break
		}
	}
	if applied.PositionStatus == store.PositionStatusReconciled {
		for _, leg := range applied.Legs {
			if !strings.HasPrefix(leg.Action, "close_") {
				continue
			}
			ok, err := posStore.BackfillReconciledClose(applied.PositionID, leg.Quantity, applied.Fill.Price,
				0, leg.Fee, applied.Fill.CreatedAt, applied.Fill.ExchangeOrderID)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("reconciled position %d no longer accepts fill %s", applied.PositionID, applied.Fill.ExchangeTradeID)
			}
		}
		if applied.StopOrderID != "" {
			stopSide := closeSide
			if stopSide == "" {
				stopSide = "LONG"
			}
			return posStore.UpdateClosedPositionStopOrder(applied.OwnerTraderID, symbol, stopSide,
				applied.Fill.ExchangeOrderID, applied.Fill.CreatedAt, applied.StopOrderID)
		}
		return nil
	}
	applyLegs := applied.Legs
	if hasClose && hasOpen {
		// A reversal opens a new independent lifecycle. This ticket stores the
		// open leg as evidence but never hands it to the old trader.
		applyLegs = make([]store.TraderFillLeg, 0, len(applied.Legs))
		for _, leg := range applied.Legs {
			if strings.HasPrefix(leg.Action, "close_") {
				applyLegs = append(applyLegs, leg)
			}
		}
	}
	builder := store.NewPositionBuilder(posStore)
	for _, leg := range applyLegs {
		legSide := "LONG"
		if strings.Contains(leg.Action, "short") {
			legSide = "SHORT"
		}
		if err := builder.ProcessTrade(
			applied.OwnerTraderID, applied.Fill.ExchangeID, applied.Fill.ExchangeType,
			symbol, legSide, leg.Action,
			leg.Quantity, applied.Fill.Price, leg.Fee, 0,
			applied.Fill.CreatedAt, applied.Fill.ExchangeOrderID,
		); err != nil {
			return err
		}
	}
	if hasOpen && !hasClose {
		pos, err := posStore.GetOpenPositionBySymbol(applied.OwnerTraderID, symbol,
			storeSideForAction(applied.Legs[0].Action))
		if err != nil {
			return err
		}
		if pos != nil {
			if err := tx.Model(&store.TraderFill{}).
				Where("id = ? AND (position_id = 0 OR position_id IS NULL)", applied.Fill.ID).
				Update("position_id", pos.ID).Error; err != nil {
				return err
			}
		}
	}
	if applied.StopOrderID != "" {
		stopSide := closeSide
		if stopSide == "" {
			stopSide = "LONG"
		}
		return posStore.UpdateClosedPositionStopOrder(applied.OwnerTraderID, symbol, stopSide,
			applied.Fill.ExchangeOrderID, applied.Fill.CreatedAt, applied.StopOrderID)
	}
	return nil
}

func storeSideForAction(action string) string {
	if strings.Contains(action, "short") {
		return "SHORT"
	}
	return "LONG"
}

// reconcileIntentReceiptTx records every fill of a multi-fill order against its
// intent inside the page transaction. The old first-fill-only shortcut is gone:
// quantity and fee accumulate and a link failure rolls back the whole page.
func reconcileIntentReceiptTx(tx *gorm.DB, applied store.AppliedFill) error {
	if applied.OwnerTraderID == "" {
		return nil
	}
	intents := store.NewExecutionIntentStore(tx)
	intent, err := intents.GetByExchangeOrderID(
		applied.Fill.AccountKey, applied.OwnerTraderID, applied.Fill.ExchangeOrderID)
	if err != nil {
		return fmt.Errorf("load intent for fill %s: %w", applied.Fill.ExchangeTradeID, err)
	}
	if intent == nil {
		return nil
	}
	quantity, fee := applied.Fill.Quantity, applied.Fill.Commission
	for _, leg := range applied.Legs {
		if leg.Action == intent.Action {
			quantity, fee = leg.Quantity, leg.Fee
			break
		}
	}
	appliedOk, err := intents.ReconcileFillAccumulateTx(tx, intent.ID, applied.Fill.ExchangeOrderID,
		applied.Fill.ExchangeTradeID, quantity, applied.Fill.Price, fee, applied.Fill.CommissionAsset, true)
	if err != nil {
		return fmt.Errorf("receipt intent %s for trade %s: %w", intent.ID, applied.Fill.ExchangeTradeID, err)
	}
	if appliedOk {
		logger.Infof("  🧾 Receipted intent %s from trade %s (qty=%.6f fee=%.6f)",
			intent.ID, applied.Fill.ExchangeTradeID, quantity, fee)
	}
	return nil
}

func (t *GateTrader) runRefs() (int64, int64) {
	t.runRefMu.RLock()
	defer t.runRefMu.RUnlock()
	return t.runID, t.strategyVersion
}

// ledgerAccountKey resolves the real funding account from a fresh signed read.
// A failure leaves the key empty and is logged; the ledger still records the
// exchange id, and the caller reports the missing account.
func (t *GateTrader) ledgerAccountKey() string {
	uid, err := t.resolveAccountUserID(t.ctx)
	if err != nil || uid == "" {
		logger.Infof("  ⚠️ Gate account identity unavailable for ledger: %v", err)
		return ""
	}
	env := t.endpointEnvironment()
	if env == "" {
		return ""
	}
	return store.DeriveAccountKey("gate", env, uid)
}

// StartOrderSync starts background order sync task for Gate
func (t *GateTrader) StartOrderSync(traderID string, exchangeID string, exchangeType string, st *store.Store, interval time.Duration, stop <-chan struct{}) {
	syncloop.Run(stop, interval, "Gate", func() error {
		return t.SyncOrdersFromGate(traderID, exchangeID, exchangeType, st)
	})
}
