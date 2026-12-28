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
		return nil, nil
	}
	trades, _, err := t.client.FuturesApi.GetMyTradesWithTimeRange(t.ctx, "usdt", &gateapi.GetMyTradesWithTimeRangeOpts{
		From:   optional.NewInt64(fromSeconds),
		To:     optional.NewInt64(toSeconds),
		Limit:  optional.NewInt32(int32(limit)),
		Offset: optional.NewInt32(int32(offset)),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get trade history: %w", err)
	}
	logger.Debugf("📥 Received %d raw trades from Gate page offset=%d", len(trades), offset)
	result := make([]GateTrade, 0, len(trades))
	for _, trade := range trades {
		converted, err := t.convertTimeRangeTrade(trade)
		if err != nil {
			return nil, err
		}
		if converted != nil {
			result = append(result, *converted)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].ExecTimeNs != result[j].ExecTimeNs {
			return result[i].ExecTimeNs < result[j].ExecTimeNs
		}
		return result[i].TradeID < result[j].TradeID
	})
	return result, nil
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
	execNs := int64(math.Round(trade.CreateTime * 1e9))
	gate := &GateTrade{
		Symbol: trade.Contract, TradeID: tradeID, OrderID: orderID, Side: side,
		FillPrice: ratFloat(priceRat), FeeAsset: "USDT", ExecTime: time.Unix(0, execNs).UTC(),
		OrderType: "MARKET", OrderText: trade.Text, Role: trade.Role,
		RawPrice: trade.Price, RawQuantity: trade.Size, RawCloseSize: trade.CloseSize, RawFee: trade.Fee,
		FeeSign: feeSign, FeeSigned: ratFloat(feeRat), ExecTimeNs: execNs,
		CreateTimeRaw: strconv.FormatFloat(trade.CreateTime, 'f', -1, 64),
	}
	feeAbs := new(big.Rat).Abs(feeRat)
	gate.Fee = ratFloat(feeAbs)

	switch {
	case closeRat.Sign() == 0:
		gate.FillQty = spec.contractQuantity(absSize)
		gate.OrderAction = openAction
		gate.Legs = []GateTradeLeg{{
			Index: 0, Action: openAction, Quantity: gate.FillQty, RawQuantity: trade.Size,
			Fee: gate.Fee, RawFee: ratDecimal(feeAbs),
		}}
	case absClose.Cmp(absSize) == 0:
		gate.FillQty = spec.contractQuantity(absSize)
		gate.OrderAction = closeAction
		gate.Legs = []GateTradeLeg{{
			Index: 0, Action: closeAction, Quantity: gate.FillQty, RawQuantity: trade.Size,
			Fee: gate.Fee, RawFee: ratDecimal(feeAbs),
		}}
	case absClose.Cmp(absSize) < 0:
		openPart := new(big.Rat).Sub(absSize, absClose)
		closeFeeRat := new(big.Rat).Mul(feeAbs, new(big.Rat).Quo(absClose, absSize))
		openFeeRat := new(big.Rat).Sub(feeAbs, closeFeeRat)
		gate.FillQty = spec.contractQuantity(absSize)
		gate.OrderAction = closeAction
		gate.Legs = []GateTradeLeg{
			{
				Index: 0, Action: closeAction, Quantity: spec.contractQuantity(absClose),
				RawQuantity: ratDecimal(absClose), Fee: ratFloat(closeFeeRat), RawFee: ratDecimal(closeFeeRat),
			},
			{
				Index: 1, Action: openAction, Quantity: spec.contractQuantity(openPart),
				RawQuantity: ratDecimal(openPart), Fee: ratFloat(openFeeRat), RawFee: ratDecimal(openFeeRat),
			},
		}
	default:
		return nil, fmt.Errorf("failed to parse trade %s: unsupported close_size shape", tradeID)
	}
	return gate, nil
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
	accountKey := t.ledgerAccountKey()
	nowMs := time.Now().UTC().UnixMilli()
	ledger := st.EvidenceLedger()
	cursor, err := ledger.BeginFillSync(exchangeID, accountKey, store.FillSyncStreamDefault, nowMs)
	if err != nil {
		return fmt.Errorf("failed to begin fill sync: %w", err)
	}
	runID, strategyVersion := t.runRefs()
	if cursor.CursorTimeMs < nowMs {
		triggerCache := make(map[string][]TriggerOrderView)
		for {
			trades, err := t.GetTradesPaged(cursor.CursorTimeMs, cursor.UpperBoundMs, cursor.PageOffset, gateFillPageSize)
			if err != nil {
				return fmt.Errorf("failed to read fill page: %w", err)
			}
			raw := make([]store.RawFill, 0, len(trades))
			for _, trade := range trades {
				raw = append(raw, t.rawFill(trade, exchangeID, exchangeType, accountKey, runID, strategyVersion, triggerCache))
			}
			page := store.FillPage{
				ExchangeID: exchangeID, AccountKey: accountKey, Stream: store.FillSyncStreamDefault,
				Limit: gateFillPageSize, Trades: raw, Cursor: cursor,
			}
			page.Project = func(tx *gorm.DB, applied store.AppliedFill) error {
				return t.projectFill(tx, st, applied)
			}
			result, err := ledger.ApplyFillPage(page)
			if err != nil {
				return fmt.Errorf("failed to apply fill page: %w", err)
			}
			for _, applied := range result.Applied {
				reconcileIntentReceipt(st, applied)
			}
			cursor = result.Cursor
			if result.Done {
				break
			}
			if len(trades) == 0 {
				break
			}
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
	if applied.PositionID == 0 {
		// A close with no provable position is evidence only; an open leg may
		// still create the position its order evidence names.
		hasOpen := false
		for _, leg := range applied.Legs {
			if strings.HasPrefix(leg.Action, "open_") {
				hasOpen = true
				break
			}
		}
		if !hasOpen {
			return nil
		}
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
	builder := store.NewPositionBuilder(posStore)
	for _, leg := range applied.Legs {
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

// reconcileIntentReceipt records every fill of a multi-fill order against its
// intent. The old first-fill-only shortcut is gone: quantity and fee accumulate.
func reconcileIntentReceipt(st *store.Store, applied store.AppliedFill) {
	if applied.OwnerTraderID == "" {
		return
	}
	intent, err := st.ExecutionIntent().GetByExchangeOrderID(applied.OwnerTraderID, applied.Fill.ExchangeOrderID)
	if err != nil || intent == nil {
		return
	}
	quantity, fee := applied.Fill.Quantity, applied.Fill.Commission
	for _, leg := range applied.Legs {
		if leg.Action == intent.Action {
			quantity, fee = leg.Quantity, leg.Fee
			break
		}
	}
	appliedOk, err := st.ExecutionIntent().ReconcileFillAccumulate(intent.ID, applied.Fill.ExchangeOrderID,
		applied.Fill.ExchangeTradeID, quantity, applied.Fill.Price, fee, applied.Fill.CommissionAsset, true)
	if err != nil {
		logger.Infof("  ⚠️ Could not receipt intent %s for trade %s: %v", intent.ID, applied.Fill.ExchangeTradeID, err)
		return
	}
	if appliedOk {
		logger.Infof("  🧾 Receipted intent %s from trade %s (qty=%.6f fee=%.6f)",
			intent.ID, applied.Fill.ExchangeTradeID, quantity, fee)
	}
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
