package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"nofx/canonical"

	"gorm.io/gorm"
)

const evidenceLedgerMigrationID = "evidence_ledger_v1"

// Sync stream names and statuses. A stream is one account's continuous read of
// one exchange fact source; the cursor row is the only owner of its position.
const (
	FillSyncStreamDefault    = "gate:my_trades_timerange"
	FundingSyncStreamDefault = "gate:account_book:fund"

	FillSyncStatusRunning = "running"
	FillSyncStatusOK      = "ok"
	FillSyncStatusStalled = "stalled"

	FundingSyncStatusRunning     = "running"
	FundingSyncStatusOK          = "ok"
	FundingSyncStatusStalled     = "stalled"
	FundingSyncStatusUnavailable = "unavailable"

	RecalcStatusPending  = "pending"
	RecalcReasonLateFill = "late_fill"
	RecalcReasonLateFee  = "late_fee"

	FundingCompletenessComplete    = "complete"
	FundingCompletenessPartial     = "partial"
	FundingCompletenessUnavailable = "unavailable"

	FundingSourceLedger         = "ledger"
	FundingSourceLifecycleTotal = "lifecycle_total"
)

func init() {
	RegisterMigration(Migration{ID: evidenceLedgerMigrationID, Run: migrateEvidenceLedger})
}

// TraderFillLeg is one economic leg of one external fill. A reversal keeps a
// single fill row and two legs; LegIndex only orders the legs internally.
type TraderFillLeg struct {
	ID              int64   `gorm:"primaryKey;autoIncrement" json:"id"`
	FillID          int64   `gorm:"column:fill_id;not null;index:idx_fill_legs_fill" json:"fill_id"`
	ExchangeID      string  `gorm:"column:exchange_id;not null;default:''" json:"exchange_id"`
	ExchangeTradeID string  `gorm:"column:exchange_trade_id;not null;default:''" json:"exchange_trade_id"`
	LegIndex        int     `gorm:"column:leg_index;not null;default:0" json:"leg_index"`
	Action          string  `gorm:"column:action;not null;default:''" json:"action"`
	Quantity        float64 `gorm:"column:quantity;not null;default:0" json:"quantity"`
	RawQuantity     string  `gorm:"column:raw_quantity;not null;default:''" json:"raw_quantity"`
	Price           float64 `gorm:"column:price;not null;default:0" json:"price"`
	RawPrice        string  `gorm:"column:raw_price;not null;default:''" json:"raw_price"`
	Fee             float64 `gorm:"column:fee;not null;default:0" json:"fee"`
	RawFee          string  `gorm:"column:raw_fee;not null;default:''" json:"raw_fee"`
	CreatedAt       int64   `gorm:"column:created_at" json:"created_at"`
}

func (TraderFillLeg) TableName() string { return "trader_fill_legs" }

// FillSyncCursor is the continuous position of one fill stream. UpperBoundMs is
// fixed when the sync starts and later pages reuse it; CursorTimeMs only moves
// after the whole window has been covered.
type FillSyncCursor struct {
	ID            int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	ExchangeID    string `gorm:"column:exchange_id;not null;default:'';uniqueIndex:idx_fill_cursor_stream,priority:1" json:"exchange_id"`
	AccountKey    string `gorm:"column:account_key;not null;default:'';uniqueIndex:idx_fill_cursor_stream,priority:2" json:"account_key"`
	Stream        string `gorm:"column:stream;not null;default:'';uniqueIndex:idx_fill_cursor_stream,priority:3" json:"stream"`
	UpperBoundMs  int64  `gorm:"column:upper_bound_ms;not null;default:0" json:"upper_bound_ms"`
	CursorTimeMs  int64  `gorm:"column:cursor_time_ms;not null;default:0" json:"cursor_time_ms"`
	CursorTradeID string `gorm:"column:cursor_trade_id;not null;default:''" json:"cursor_trade_id"`
	PageOffset    int    `gorm:"column:page_offset;not null;default:0" json:"page_offset"`
	PagesRead     int    `gorm:"column:pages_read;not null;default:0" json:"pages_read"`
	StallPages    int    `gorm:"column:stall_pages;not null;default:0" json:"stall_pages"`
	Status        string `gorm:"column:status;not null;default:''" json:"status"`
	UpdatedAt     int64  `gorm:"column:updated_at" json:"updated_at"`
}

func (FillSyncCursor) TableName() string { return "trader_fill_sync_cursors" }

// FundingEntry is one funding fee flow. Same time and same amount with a
// different FlowID are different entries; AmountKnown=false means the amount is
// unknown, never a real zero.
type FundingEntry struct {
	ID           int64   `gorm:"primaryKey;autoIncrement" json:"id"`
	ExchangeID   string  `gorm:"column:exchange_id;not null;default:'';index:idx_funding_flow" json:"exchange_id"`
	AccountKey   string  `gorm:"column:account_key;not null;default:'';index:idx_funding_flow" json:"account_key"`
	Currency     string  `gorm:"column:currency;not null;default:'';index:idx_funding_flow" json:"currency"`
	FlowID       string  `gorm:"column:flow_id;not null;default:'';index:idx_funding_flow" json:"flow_id"`
	Contract     string  `gorm:"column:contract;not null;default:''" json:"contract"`
	RawAmount    string  `gorm:"column:raw_amount;not null;default:''" json:"raw_amount"`
	Amount       float64 `gorm:"column:amount;not null;default:0" json:"amount"`
	Sign         int     `gorm:"column:sign;not null;default:0" json:"sign"`
	TimeMs       int64   `gorm:"column:time_ms;not null;default:0" json:"time_ms"`
	TimeNs       int64   `gorm:"column:time_ns;not null;default:0" json:"time_ns"`
	Text         string  `gorm:"column:text;not null;default:''" json:"text"`
	PositionID   int64   `gorm:"column:position_id;not null;default:0;index:idx_funding_position" json:"position_id"`
	OperationID  string  `gorm:"column:operation_id;not null;default:''" json:"operation_id"`
	AmountKnown  bool    `gorm:"column:amount_known;not null;default:true" json:"amount_known"`
	Completeness string  `gorm:"column:completeness;not null;default:''" json:"completeness"`
	Source       string  `gorm:"column:source;not null;default:''" json:"source"`
	CreatedAt    int64   `gorm:"column:created_at" json:"created_at"`
	UpdatedAt    int64   `gorm:"column:updated_at" json:"updated_at"`
}

func (FundingEntry) TableName() string { return "trader_funding_entries" }

// FundingSyncCursor is the continuous position of one funding stream. Gap fields
// record a range whose amount could not be proven (retention, read error, stall).
type FundingSyncCursor struct {
	ID            int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	ExchangeID    string `gorm:"column:exchange_id;not null;default:'';uniqueIndex:idx_funding_cursor_stream,priority:1" json:"exchange_id"`
	AccountKey    string `gorm:"column:account_key;not null;default:'';uniqueIndex:idx_funding_cursor_stream,priority:2" json:"account_key"`
	Currency      string `gorm:"column:currency;not null;default:'';uniqueIndex:idx_funding_cursor_stream,priority:3" json:"currency"`
	Stream        string `gorm:"column:stream;not null;default:'';uniqueIndex:idx_funding_cursor_stream,priority:4" json:"stream"`
	UpperBoundMs  int64  `gorm:"column:upper_bound_ms;not null;default:0" json:"upper_bound_ms"`
	CursorTimeMs  int64  `gorm:"column:cursor_time_ms;not null;default:0" json:"cursor_time_ms"`
	CursorFlowID  string `gorm:"column:cursor_flow_id;not null;default:''" json:"cursor_flow_id"`
	PageOffset    int    `gorm:"column:page_offset;not null;default:0" json:"page_offset"`
	PagesRead     int    `gorm:"column:pages_read;not null;default:0" json:"pages_read"`
	StallPages    int    `gorm:"column:stall_pages;not null;default:0" json:"stall_pages"`
	Status        string `gorm:"column:status;not null;default:''" json:"status"`
	GapFromMs     int64  `gorm:"column:gap_from_ms;not null;default:0" json:"gap_from_ms"`
	GapToMs       int64  `gorm:"column:gap_to_ms;not null;default:0" json:"gap_to_ms"`
	GapReason     string `gorm:"column:gap_reason;not null;default:''" json:"gap_reason"`
	AmountUnknown bool   `gorm:"column:amount_unknown;not null;default:false" json:"amount_unknown"`
	UpdatedAt     int64  `gorm:"column:updated_at" json:"updated_at"`
}

func (FundingSyncCursor) TableName() string { return "trader_funding_cursors" }

// RecalcCursor is the handoff to ticket 22: late facts only name the earliest
// affected time and leave the contribution math to the consumer.
type RecalcCursor struct {
	ID         int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	ExchangeID string `gorm:"column:exchange_id;not null;default:'';index:idx_recalc_scope" json:"exchange_id"`
	AccountKey string `gorm:"column:account_key;not null;default:'';index:idx_recalc_scope" json:"account_key"`
	TraderID   string `gorm:"column:trader_id;not null;default:''" json:"trader_id"`
	EarliestMs int64  `gorm:"column:earliest_ms;not null;default:0" json:"earliest_ms"`
	Reason     string `gorm:"column:reason;not null;default:''" json:"reason"`
	Status     string `gorm:"column:status;not null;default:'';index:idx_recalc_status" json:"status"`
	CreatedAt  int64  `gorm:"column:created_at" json:"created_at"`
	UpdatedAt  int64  `gorm:"column:updated_at" json:"updated_at"`
}

func (RecalcCursor) TableName() string { return "trader_recalc_cursors" }

// FillConflict keeps a conflicting replay without regressing the stored fact.
type FillConflict struct {
	ID          int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	Kind        string `gorm:"column:kind;not null;default:'fill'" json:"kind"`
	ExchangeID  string `gorm:"column:exchange_id;not null;default:''" json:"exchange_id"`
	ExternalID  string `gorm:"column:external_id;not null;default:'';index:idx_fill_conflict_external" json:"external_id"`
	Reason      string `gorm:"column:reason;not null;default:''" json:"reason"`
	ExistingRaw string `gorm:"column:existing_raw;not null;default:''" json:"existing_raw"`
	IncomingRaw string `gorm:"column:incoming_raw;not null;default:''" json:"incoming_raw"`
	CreatedAt   int64  `gorm:"column:created_at" json:"created_at"`
}

func (FillConflict) TableName() string { return "trader_fill_conflicts" }

// ExecutionIntentFill records one exchange fill against one intent so a
// multi-fill order accumulates instead of stopping at its first fill.
type ExecutionIntentFill struct {
	ID        int64   `gorm:"primaryKey;autoIncrement" json:"id"`
	IntentID  string  `gorm:"column:intent_id;not null;uniqueIndex:idx_intent_fills_unique,priority:1" json:"intent_id"`
	TradeID   string  `gorm:"column:trade_id;not null;uniqueIndex:idx_intent_fills_unique,priority:2" json:"trade_id"`
	OrderID   string  `gorm:"column:order_id;not null;default:''" json:"order_id"`
	Quantity  float64 `gorm:"column:quantity;not null;default:0" json:"quantity"`
	Price     float64 `gorm:"column:price;not null;default:0" json:"price"`
	Fee       float64 `gorm:"column:fee;not null;default:0" json:"fee"`
	Currency  string  `gorm:"column:currency;not null;default:''" json:"currency"`
	Partial   bool    `gorm:"column:partial;not null;default:false" json:"partial"`
	CreatedAt int64   `gorm:"column:created_at" json:"created_at"`
}

func (ExecutionIntentFill) TableName() string { return "execution_intent_fills" }

func migrateEvidenceLedger(tx *gorm.DB) (int64, error) {
	created := int64(0)
	models := []interface{}{
		&TraderFillLeg{}, &FillSyncCursor{}, &FundingEntry{}, &FundingSyncCursor{},
		&RecalcCursor{}, &FillConflict{}, &ExecutionIntentFill{},
	}
	for _, model := range models {
		if tx.Migrator().HasTable(model) {
			continue
		}
		if err := tx.Migrator().CreateTable(model); err != nil {
			return created, fmt.Errorf("create %T: %w", model, err)
		}
		created++
	}
	orderColumns := []string{"account_key", "operation_id", "raw_quantity", "raw_price", "raw_fee", "fee_sign", "exec_time_ns"}
	if tx.Migrator().HasTable(&TraderOrder{}) {
		for _, col := range orderColumns {
			if tx.Migrator().HasColumn(&TraderOrder{}, col) {
				continue
			}
			if err := tx.Migrator().AddColumn(&TraderOrder{}, col); err != nil {
				return created, fmt.Errorf("add trader_orders.%s: %w", col, err)
			}
		}
	}
	fillColumns := []string{"account_key", "operation_id", "position_id", "leg_count", "raw_price", "raw_quantity", "raw_fee", "fee_sign", "fee_signed", "exec_time_ns", "create_time_raw"}
	if tx.Migrator().HasTable(&TraderFill{}) {
		for _, col := range fillColumns {
			if tx.Migrator().HasColumn(&TraderFill{}, col) {
				continue
			}
			if err := tx.Migrator().AddColumn(&TraderFill{}, col); err != nil {
				return created, fmt.Errorf("add trader_fills.%s: %w", col, err)
			}
		}
	}
	indexes := []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_funding_flow_unique ON trader_funding_entries(exchange_id, account_key, currency, flow_id) WHERE flow_id <> ''`,
		`CREATE INDEX IF NOT EXISTS idx_fill_legs_trade ON trader_fill_legs(exchange_id, exchange_trade_id)`,
		`CREATE INDEX IF NOT EXISTS idx_recalc_pending ON trader_recalc_cursors(exchange_id, account_key, status, earliest_ms)`,
	}
	if tx.Migrator().HasTable(&TraderOrder{}) {
		indexes = append(indexes, `CREATE INDEX IF NOT EXISTS idx_orders_account ON trader_orders(account_key)`)
	}
	if tx.Migrator().HasTable(&TraderFill{}) {
		indexes = append(indexes,
			`CREATE INDEX IF NOT EXISTS idx_fills_account ON trader_fills(account_key)`,
			`CREATE INDEX IF NOT EXISTS idx_fills_position ON trader_fills(position_id)`)
	}
	for _, ddl := range indexes {
		if err := tx.Exec(ddl).Error; err != nil {
			return created, fmt.Errorf("evidence ledger index: %w", err)
		}
	}
	return created, nil
}

// EvidenceLedgerStore owns dedupe, page transactions, cursors, late facts and
// the read-only evidence seam. Gate only transports raw facts into it.
type EvidenceLedgerStore struct {
	db *gorm.DB
}

// EvidenceLedger returns the evidence ledger store.
func (s *Store) EvidenceLedger() *EvidenceLedgerStore {
	return &EvidenceLedgerStore{db: s.gdb}
}

// RawFillLeg is the transport shape of one economic leg.
type RawFillLeg struct {
	Index       int
	Action      string
	Quantity    float64
	RawQuantity string
	Fee         float64
	RawFee      string
}

// RawFill is the transport shape of one external fill, before ownership is
// resolved. Raw decimals and ExecTimeNs are the evidence; float fields are
// derived for the existing projections.
type RawFill struct {
	ExchangeID      string
	ExchangeType    string
	AccountKey      string
	Symbol          string
	ExchangeOrderID string
	ExchangeTradeID string
	Side            string
	Price           float64
	RawPrice        string
	Quantity        float64
	RawQuantity     string
	RawCloseSize    string
	Fee             float64
	RawFee          string
	FeeSign         int
	FeeAsset        string
	ExecTimeNs      int64
	CreateTimeRaw   string
	OrderType       string
	OrderAction     string
	OrderText       string
	Role            string
	ProfitLoss      float64
	RunID           int64
	StrategyVersion int64
	StopOrderID     string
	Legs            []RawFillLeg
}

// AppliedFill is what a page transaction hands to the position projection.
type AppliedFill struct {
	Fill           TraderFill
	Legs           []TraderFillLeg
	Order          TraderOrder
	OwnerTraderID  string
	PositionID     int64
	PositionStatus string
	StopOrderID    string
}

// FillProjector applies the derived position effect inside the page transaction.
// Returning an error rolls back the whole page.
type FillProjector func(tx *gorm.DB, fill AppliedFill) error

// FillPage is one raw page plus the fixed bound it belongs to.
type FillPage struct {
	ExchangeID string
	AccountKey string
	Stream     string
	Limit      int
	Trades     []RawFill
	Cursor     FillSyncCursor
	Project    FillProjector
}

// FillPageResult reports what the page changed and where the cursor stands.
type FillPageResult struct {
	NewFills  int
	NewOrders int
	Conflicts int
	LateFacts int
	Done      bool
	Cursor    FillSyncCursor
	Recalc    *RecalcCursor
	Applied   []AppliedFill
}

// BeginFillSync fixes the upper bound for this sync and resumes or starts the
// cursor. A completed cursor starts a new window at the same continuous position.
func (s *EvidenceLedgerStore) BeginFillSync(exchangeID, accountKey, stream string, nowMs int64) (FillSyncCursor, error) {
	if stream == "" {
		stream = FillSyncStreamDefault
	}
	var cursor FillSyncCursor
	err := s.db.Where("exchange_id = ? AND account_key = ? AND stream = ?", exchangeID, accountKey, stream).
		First(&cursor).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		cursor = FillSyncCursor{
			ExchangeID: exchangeID, AccountKey: accountKey, Stream: stream,
			UpperBoundMs: nowMs, Status: FillSyncStatusRunning, UpdatedAt: nowMs,
		}
		return cursor, s.db.Create(&cursor).Error
	}
	if err != nil {
		return cursor, err
	}
	if cursor.Status == FillSyncStatusOK {
		cursor.UpperBoundMs = nowMs
		cursor.PageOffset = 0
		cursor.PagesRead = 0
		cursor.StallPages = 0
		cursor.Status = FillSyncStatusRunning
		cursor.UpdatedAt = nowMs
	}
	return cursor, s.db.Save(&cursor).Error
}

// ApplyFillPage writes one page's raw facts, links, recalculation start and
// cursor in ONE transaction. Any error rolls back the whole page.
func (s *EvidenceLedgerStore) ApplyFillPage(page FillPage) (FillPageResult, error) {
	result := FillPageResult{Cursor: page.Cursor}
	if page.Limit <= 0 {
		return result, fmt.Errorf("evidence ledger: page limit must be positive")
	}
	trades := append([]RawFill(nil), page.Trades...)
	sort.SliceStable(trades, func(i, j int) bool {
		if trades[i].ExecTimeNs != trades[j].ExecTimeNs {
			return trades[i].ExecTimeNs < trades[j].ExecTimeNs
		}
		return trades[i].ExchangeTradeID < trades[j].ExchangeTradeID
	})
	if page.Cursor.UpperBoundMs <= 0 {
		page.Cursor.UpperBoundMs = time.Now().UTC().UnixMilli()
	}
	ownerCache := make(map[string]ownerEvidence)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		result.NewFills, result.NewOrders, result.Conflicts, result.LateFacts = 0, 0, 0, 0
		var earliestLate int64
		for _, trade := range trades {
			if trade.ExchangeTradeID == "" || trade.ExchangeOrderID == "" {
				return fmt.Errorf("evidence ledger: fill %q has no external order id", trade.ExchangeTradeID)
			}
			existing, err := getFillByExchangeTradeIDTx(tx, trade.ExchangeID, trade.ExchangeTradeID)
			if err != nil {
				return err
			}
			if existing != nil {
				if conflict := fillConflictReason(*existing, trade); conflict != "" {
					if err := recordConflict(tx, "fill", trade.ExchangeID, trade.ExchangeTradeID, conflict,
						fillExistingRaw(*existing), fillIncomingRaw(trade)); err != nil {
						return err
					}
					result.Conflicts++
				}
				legs, err := listFillLegsTx(tx, existing.ID)
				if err != nil {
					return err
				}
				result.Applied = append(result.Applied, AppliedFill{
					Fill: *existing, Legs: legs, OwnerTraderID: existing.TraderID, PositionID: existing.PositionID,
				})
				continue
			}
			order, created, err := upsertOrderFromFill(tx, trade)
			if err != nil {
				return err
			}
			if created {
				result.NewOrders++
			}
			owner, operationID, ownerErr := s.resolveOwner(tx, trade.ExchangeID, trade.ExchangeOrderID, ownerCache)
			if ownerErr != nil {
				return ownerErr
			}
			positionID, resolvedOwner, positionStatus, posErr := s.resolveFillPosition(tx, trade, owner)
			if posErr != nil {
				return posErr
			}
			if resolvedOwner != "" {
				owner = resolvedOwner
			}
			if owner != "" {
				if err := tx.Model(&TraderOrder{}).Where("id = ?", order.ID).Updates(map[string]interface{}{
					"trader_id":    owner,
					"operation_id": operationID,
					"account_key":  firstNonEmpty(trade.AccountKey, page.AccountKey),
				}).Error; err != nil {
					return err
				}
				order.TraderID = owner
				order.OperationID = operationID
			}
			fill := TraderFill{
				TraderID: owner, ExchangeID: trade.ExchangeID, ExchangeType: trade.ExchangeType,
				OrderID: order.ID, ExchangeOrderID: trade.ExchangeOrderID, ExchangeTradeID: trade.ExchangeTradeID,
				Symbol: trade.Symbol, Side: trade.Side, Price: trade.Price, Quantity: trade.Quantity,
				QuoteQuantity: trade.Price * trade.Quantity, Commission: trade.Fee, CommissionAsset: trade.FeeAsset,
				RealizedPnL: trade.ProfitLoss, IsMaker: strings.EqualFold(strings.TrimSpace(trade.Role), "maker"),
				CreatedAt:  trade.ExecTimeNs / int64(time.Millisecond),
				AccountKey: firstNonEmpty(trade.AccountKey, page.AccountKey), OperationID: operationID,
				PositionID: positionID, LegCount: legCount(trade.Legs),
				RawPrice: trade.RawPrice, RawQuantity: trade.RawQuantity, RawFee: trade.RawFee,
				FeeSign: trade.FeeSign, FeeSigned: signedFee(trade), ExecTimeNs: trade.ExecTimeNs,
				CreateTimeRaw: trade.CreateTimeRaw,
			}
			if fill.FeeSign == 0 {
				fill.FeeSign = 1
			}
			if err := tx.Create(&fill).Error; err != nil {
				return fmt.Errorf("create fill %s: %w", trade.ExchangeTradeID, err)
			}
			legs := make([]TraderFillLeg, 0, legCount(trade.Legs))
			for _, leg := range trade.Legs {
				legs = append(legs, TraderFillLeg{
					FillID: fill.ID, ExchangeID: trade.ExchangeID, ExchangeTradeID: trade.ExchangeTradeID,
					LegIndex: leg.Index, Action: leg.Action, Quantity: leg.Quantity, RawQuantity: leg.RawQuantity,
					Price: trade.Price, RawPrice: trade.RawPrice, Fee: leg.Fee, RawFee: leg.RawFee,
					CreatedAt: fill.CreatedAt,
				})
			}
			if len(legs) > 0 {
				if err := tx.Create(&legs).Error; err != nil {
					return fmt.Errorf("create fill legs %s: %w", trade.ExchangeTradeID, err)
				}
			}
			result.NewFills++
			if page.Cursor.CursorTimeMs > 0 && trade.ExecTimeNs < page.Cursor.CursorTimeMs*int64(time.Millisecond) {
				result.LateFacts++
				ms := trade.ExecTimeNs / int64(time.Millisecond)
				if earliestLate == 0 || ms < earliestLate {
					earliestLate = ms
				}
			}
			if page.Project != nil {
				applied := AppliedFill{
					Fill: fill, Legs: legs, Order: order, OwnerTraderID: owner,
					PositionID: positionID, PositionStatus: positionStatus, StopOrderID: trade.StopOrderID,
				}
				if err := page.Project(tx, applied); err != nil {
					return err
				}
				result.Applied = append(result.Applied, applied)
			}
		}
		if result.LateFacts > 0 && earliestLate > 0 {
			recalc, err := upsertRecalcCursor(tx, page.ExchangeID, page.AccountKey, earliestLate, RecalcReasonLateFill)
			if err != nil {
				return err
			}
			result.Recalc = recalc
		}
		cursor := page.Cursor
		cursor.PageOffset += len(trades)
		cursor.PagesRead++
		if result.NewFills == 0 && len(trades) > 0 {
			cursor.StallPages++
		} else {
			cursor.StallPages = 0
		}
		switch {
		case len(trades) < page.Limit:
			cursor.CursorTimeMs = cursor.UpperBoundMs
			cursor.Status = FillSyncStatusOK
			result.Done = true
		case cursor.StallPages >= 3:
			cursor.Status = FillSyncStatusStalled
			result.Done = true
		default:
			cursor.Status = FillSyncStatusRunning
		}
		cursor.UpdatedAt = time.Now().UTC().UnixMilli()
		if err := tx.Save(&cursor).Error; err != nil {
			return err
		}
		result.Cursor = cursor
		return nil
	})
	return result, err
}

type ownerEvidence struct {
	traderID    string
	operationID string
}

func (s *EvidenceLedgerStore) resolveOwner(tx *gorm.DB, exchangeID, orderID string, cache map[string]ownerEvidence) (string, string, error) {
	if orderID == "" {
		return "", "", nil
	}
	key := exchangeID + "\x1f" + orderID
	if cached, ok := cache[key]; ok {
		return cached.traderID, cached.operationID, nil
	}
	var intent ExecutionIntent
	err := tx.Where("exchange_order_id = ?", orderID).Order("created_at DESC").First(&intent).Error
	if err == nil && intent.TraderID != "" {
		cache[key] = ownerEvidence{intent.TraderID, intent.ID}
		return intent.TraderID, intent.ID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		// A read failure must not silently become "unattributed"; the page
		// rolls back and the cursor stays where it was.
		return "", "", err
	}
	var rows []struct {
		ID        int64
		TraderID  string
		Decisions string
	}
	if err := tx.Table("decision_records").Select("id, trader_id, decisions").
		Order("id DESC").Limit(2000).Scan(&rows).Error; err != nil {
		return "", "", err
	}
	for _, row := range rows {
		var actions []struct {
			OrderID       int64  `json:"order_id"`
			OrderIDString string `json:"order_id_string"`
		}
		if err := json.Unmarshal([]byte(row.Decisions), &actions); err != nil {
			continue
		}
		for _, action := range actions {
			id := action.OrderIDString
			if id == "" && action.OrderID > 0 {
				id = strconv.FormatInt(action.OrderID, 10)
			}
			if id == orderID {
				operation := fmt.Sprintf("decision:%d", row.ID)
				cache[key] = ownerEvidence{row.TraderID, operation}
				return row.TraderID, operation, nil
			}
		}
	}
	cache[key] = ownerEvidence{}
	return "", "", nil
}

func (s *EvidenceLedgerStore) resolveFillPosition(tx *gorm.DB, trade RawFill, owner string) (int64, string, string, error) {
	symbol := canonical.Symbol(trade.Symbol)
	side := positionSideForAction(trade.OrderAction)
	if owner != "" {
		var pos TraderPosition
		err := tx.Where("trader_id = ? AND symbol = ? AND side = ? AND status = ?", owner, symbol, side, PositionStatusOpen).
			Order("entry_time DESC").First(&pos).Error
		if err == nil {
			return pos.ID, owner, pos.Status, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, "", "", err
		}
		err = tx.Where("trader_id = ? AND symbol = ? AND side = ? AND status = ? AND exit_time > 0", owner, symbol, side, PositionStatusReconciled).
			Order("exit_time DESC").First(&pos).Error
		if err == nil {
			return pos.ID, owner, pos.Status, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, "", "", err
		}
		return 0, owner, "", nil
	}
	if strings.HasPrefix(trade.OrderAction, "open_") {
		return 0, "", "", nil
	}
	var positions []TraderPosition
	if err := tx.Where("symbol = ? AND side = ? AND status = ?", symbol, side, PositionStatusOpen).
		Order("entry_time DESC").Limit(2).Find(&positions).Error; err != nil {
		return 0, "", "", err
	}
	if len(positions) == 1 {
		return positions[0].ID, positions[0].TraderID, positions[0].Status, nil
	}
	if len(positions) == 0 {
		if err := tx.Where("symbol = ? AND side = ? AND status = ? AND exit_time > 0", symbol, side, PositionStatusReconciled).
			Order("exit_time DESC").Limit(2).Find(&positions).Error; err == nil && len(positions) == 1 {
			return positions[0].ID, positions[0].TraderID, positions[0].Status, nil
		}
	}
	return 0, "", "", nil
}

func positionSideForAction(action string) string {
	if strings.Contains(action, "short") {
		return "SHORT"
	}
	return "LONG"
}

func upsertOrderFromFill(tx *gorm.DB, trade RawFill) (TraderOrder, bool, error) {
	var order TraderOrder
	err := tx.Where("exchange_id = ? AND exchange_order_id = ?", trade.ExchangeID, trade.ExchangeOrderID).
		First(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		order = TraderOrder{
			ExchangeID: trade.ExchangeID, ExchangeType: trade.ExchangeType,
			ExchangeOrderID: trade.ExchangeOrderID, Symbol: trade.Symbol, Side: trade.Side,
			PositionSide: "BOTH", Type: trade.OrderType, OrderAction: trade.OrderAction,
			Quantity: trade.Quantity, Price: trade.Price, Status: "FILLED",
			FilledQuantity: trade.Quantity, AvgFillPrice: trade.Price, Commission: trade.Fee,
			CommissionAsset: trade.FeeAsset, RunID: trade.RunID, StrategyVersion: trade.StrategyVersion,
			FilledAt: trade.ExecTimeNs / int64(time.Millisecond), CreatedAt: trade.ExecTimeNs / int64(time.Millisecond),
			UpdatedAt: trade.ExecTimeNs / int64(time.Millisecond), AccountKey: trade.AccountKey,
			RawQuantity: trade.RawQuantity, RawPrice: trade.RawPrice, RawFee: trade.RawFee,
			FeeSign: trade.FeeSign, ExecTimeNs: trade.ExecTimeNs,
		}
		if order.FeeSign == 0 {
			order.FeeSign = 1
		}
		if err := tx.Create(&order).Error; err != nil {
			return order, false, fmt.Errorf("create order %s: %w", trade.ExchangeOrderID, err)
		}
		return order, true, nil
	}
	if err != nil {
		return order, false, err
	}
	newFilled := order.FilledQuantity + trade.Quantity
	newAvg := trade.Price
	if newFilled > 0 {
		newAvg = (order.AvgFillPrice*order.FilledQuantity + trade.Price*trade.Quantity) / newFilled
	}
	updates := map[string]interface{}{
		"filled_quantity": newFilled,
		"avg_fill_price":  newAvg,
		"commission":      order.Commission + trade.Fee,
		"raw_fee":         sumRawDecimals(order.RawFee, trade.RawFee),
		"fee_sign":        trade.FeeSign,
		"updated_at":      maxInt64(order.UpdatedAt, trade.ExecTimeNs/int64(time.Millisecond)),
		"filled_at":       maxInt64(order.FilledAt, trade.ExecTimeNs/int64(time.Millisecond)),
	}
	if trade.Quantity > order.Quantity {
		updates["quantity"] = trade.Quantity
	}
	if order.AccountKey == "" && trade.AccountKey != "" {
		updates["account_key"] = trade.AccountKey
	}
	if err := tx.Model(&TraderOrder{}).Where("id = ?", order.ID).Updates(updates).Error; err != nil {
		return order, false, fmt.Errorf("update order %s: %w", trade.ExchangeOrderID, err)
	}
	order.FilledQuantity = newFilled
	order.AvgFillPrice = newAvg
	order.Commission += trade.Fee
	return order, false, nil
}

func getFillByExchangeTradeIDTx(tx *gorm.DB, exchangeID, tradeID string) (*TraderFill, error) {
	var fill TraderFill
	err := tx.Where("exchange_id = ? AND exchange_trade_id = ?", exchangeID, tradeID).First(&fill).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &fill, nil
}

func listFillLegsTx(tx *gorm.DB, fillID int64) ([]TraderFillLeg, error) {
	var legs []TraderFillLeg
	err := tx.Where("fill_id = ?", fillID).Order("leg_index ASC").Find(&legs).Error
	return legs, err
}

func fillConflictReason(existing TraderFill, incoming RawFill) string {
	if existing.ExchangeOrderID != incoming.ExchangeOrderID {
		return "order_id_changed"
	}
	if existing.RawFee != "" && incoming.RawFee != "" && existing.RawFee != incoming.RawFee {
		return "fee_changed"
	}
	if existing.RawQuantity != "" && incoming.RawQuantity != "" && existing.RawQuantity != incoming.RawQuantity {
		return "quantity_changed"
	}
	if existing.ExecTimeNs != 0 && incoming.ExecTimeNs != 0 && existing.ExecTimeNs != incoming.ExecTimeNs {
		return "time_changed"
	}
	return ""
}

func fillExistingRaw(fill TraderFill) string {
	return fmt.Sprintf("order=%s qty=%s fee=%s time_ns=%d", fill.ExchangeOrderID, fill.RawQuantity, fill.RawFee, fill.ExecTimeNs)
}

func fillIncomingRaw(fill RawFill) string {
	return fmt.Sprintf("order=%s qty=%s fee=%s time_ns=%d", fill.ExchangeOrderID, fill.RawQuantity, fill.RawFee, fill.ExecTimeNs)
}

func recordConflict(tx *gorm.DB, kind, exchangeID, externalID, reason, existingRaw, incomingRaw string) error {
	row := FillConflict{
		Kind: kind, ExchangeID: exchangeID, ExternalID: externalID, Reason: reason,
		ExistingRaw: existingRaw, IncomingRaw: incomingRaw, CreatedAt: time.Now().UTC().UnixMilli(),
	}
	return tx.Create(&row).Error
}

func upsertRecalcCursor(tx *gorm.DB, exchangeID, accountKey string, earliestMs int64, reason string) (*RecalcCursor, error) {
	var existing RecalcCursor
	err := tx.Where("exchange_id = ? AND account_key = ? AND earliest_ms = ? AND reason = ? AND status = ?",
		exchangeID, accountKey, earliestMs, reason, RecalcStatusPending).First(&existing).Error
	if err == nil {
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	row := RecalcCursor{
		ExchangeID: exchangeID, AccountKey: accountKey, EarliestMs: earliestMs, Reason: reason,
		Status: RecalcStatusPending, CreatedAt: time.Now().UTC().UnixMilli(), UpdatedAt: time.Now().UTC().UnixMilli(),
	}
	if err := tx.Create(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// ListPendingRecalcCursors is the read side ticket 22 consumes.
func (s *EvidenceLedgerStore) ListPendingRecalcCursors(exchangeID, accountKey string, limit int) ([]RecalcCursor, error) {
	if limit <= 0 {
		limit = 100
	}
	var rows []RecalcCursor
	q := s.db.Where("status = ?", RecalcStatusPending)
	if exchangeID != "" {
		q = q.Where("exchange_id = ?", exchangeID)
	}
	if accountKey != "" {
		q = q.Where("account_key = ?", accountKey)
	}
	err := q.Order("earliest_ms ASC").Limit(limit).Find(&rows).Error
	return rows, err
}

// GetFillSyncCursor reads the persisted cursor for tests and tooling.
func (s *EvidenceLedgerStore) GetFillSyncCursor(exchangeID, accountKey, stream string) (*FillSyncCursor, error) {
	if stream == "" {
		stream = FillSyncStreamDefault
	}
	var cursor FillSyncCursor
	err := s.db.Where("exchange_id = ? AND account_key = ? AND stream = ?", exchangeID, accountKey, stream).
		First(&cursor).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &cursor, nil
}

// ListFillsByOrder returns the fills of one external order, oldest first.
func (s *EvidenceLedgerStore) ListFillsByOrder(exchangeID, orderID string) ([]TraderFill, error) {
	var fills []TraderFill
	err := s.db.Where("exchange_id = ? AND exchange_order_id = ?", exchangeID, orderID).
		Order("exec_time_ns ASC, id ASC").Find(&fills).Error
	return fills, err
}

// ListFillLegs returns the legs of one fill, ordered by LegIndex.
func (s *EvidenceLedgerStore) ListFillLegs(fillID int64) ([]TraderFillLeg, error) {
	var legs []TraderFillLeg
	err := s.db.Where("fill_id = ?", fillID).Order("leg_index ASC").Find(&legs).Error
	return legs, err
}

// RawFundingEntry is the transport shape of one account-book funding flow.
type RawFundingEntry struct {
	ExchangeID string
	AccountKey string
	Currency   string
	FlowID     string
	Contract   string
	RawAmount  string
	Amount     float64
	Sign       int
	TimeNs     int64
	Text       string
}

// FundingPage is one raw funding page plus its completeness.
type FundingPage struct {
	ExchangeID string
	AccountKey string
	Currency   string
	Stream     string
	Limit      int
	Entries    []RawFundingEntry
	Complete   bool
	GapReason  string
	GapFromMs  int64
	GapToMs    int64
	Cursor     FundingSyncCursor
}

// FundingPageResult reports what the page changed and where the cursor stands.
type FundingPageResult struct {
	NewEntries int
	Conflicts  int
	Done       bool
	Cursor     FundingSyncCursor
	Recalc     *RecalcCursor
}

// BeginFundingSync fixes the upper bound and starts or resumes the funding cursor.
func (s *EvidenceLedgerStore) BeginFundingSync(exchangeID, accountKey, currency, stream string, nowMs int64) (FundingSyncCursor, error) {
	if currency == "" {
		currency = "USDT"
	}
	if stream == "" {
		stream = FundingSyncStreamDefault
	}
	var cursor FundingSyncCursor
	err := s.db.Where("exchange_id = ? AND account_key = ? AND currency = ? AND stream = ?",
		exchangeID, accountKey, currency, stream).First(&cursor).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		cursor = FundingSyncCursor{
			ExchangeID: exchangeID, AccountKey: accountKey, Currency: currency, Stream: stream,
			UpperBoundMs: nowMs, Status: FundingSyncStatusRunning, UpdatedAt: nowMs,
		}
		return cursor, s.db.Create(&cursor).Error
	}
	if err != nil {
		return cursor, err
	}
	if cursor.Status == FundingSyncStatusOK {
		cursor.UpperBoundMs = nowMs
		cursor.PageOffset = 0
		cursor.PagesRead = 0
		cursor.StallPages = 0
		cursor.Status = FundingSyncStatusRunning
		cursor.UpdatedAt = nowMs
	}
	return cursor, s.db.Save(&cursor).Error
}

// ApplyFundingPage stores each flow id once and keeps the continuous cursor,
// gaps and stall state in the same transaction.
func (s *EvidenceLedgerStore) ApplyFundingPage(page FundingPage) (FundingPageResult, error) {
	result := FundingPageResult{Cursor: page.Cursor}
	if page.Limit <= 0 {
		return result, fmt.Errorf("evidence ledger: funding page limit must be positive")
	}
	if page.Cursor.UpperBoundMs <= 0 {
		page.Cursor.UpperBoundMs = time.Now().UTC().UnixMilli()
	}
	entries := append([]RawFundingEntry(nil), page.Entries...)
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].TimeNs != entries[j].TimeNs {
			return entries[i].TimeNs < entries[j].TimeNs
		}
		return entries[i].FlowID < entries[j].FlowID
	})
	err := s.db.Transaction(func(tx *gorm.DB) error {
		result.NewEntries, result.Conflicts = 0, 0
		var earliestLate int64
		for _, entry := range entries {
			if entry.FlowID == "" {
				return fmt.Errorf("evidence ledger: funding entry at %d has no flow id", entry.TimeNs)
			}
			var existing FundingEntry
			err := tx.Where("exchange_id = ? AND account_key = ? AND currency = ? AND flow_id = ?",
				entry.ExchangeID, entry.AccountKey, entry.Currency, entry.FlowID).First(&existing).Error
			if err == nil {
				if existing.RawAmount != entry.RawAmount {
					if err := recordConflict(tx, "funding", entry.ExchangeID, entry.FlowID, "amount_changed",
						"amount="+existing.RawAmount, "amount="+entry.RawAmount); err != nil {
						return err
					}
					result.Conflicts++
				}
				continue
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			positionID, operationID, posErr := s.resolveFundingPosition(tx, entry)
			if posErr != nil {
				return posErr
			}
			row := FundingEntry{
				ExchangeID: entry.ExchangeID, AccountKey: entry.AccountKey, Currency: entry.Currency,
				FlowID: entry.FlowID, Contract: entry.Contract, RawAmount: entry.RawAmount, Amount: entry.Amount,
				Sign: entry.Sign, TimeMs: entry.TimeNs / int64(time.Millisecond), TimeNs: entry.TimeNs, Text: entry.Text,
				PositionID: positionID, OperationID: operationID, AmountKnown: true,
				Completeness: FundingCompletenessComplete, Source: FundingSourceLedger,
				CreatedAt: time.Now().UTC().UnixMilli(), UpdatedAt: time.Now().UTC().UnixMilli(),
			}
			if err := tx.Create(&row).Error; err != nil {
				return fmt.Errorf("create funding flow %s: %w", entry.FlowID, err)
			}
			result.NewEntries++
			if page.Cursor.CursorTimeMs > 0 && row.TimeMs < page.Cursor.CursorTimeMs {
				if earliestLate == 0 || row.TimeMs < earliestLate {
					earliestLate = row.TimeMs
				}
			}
		}
		if earliestLate > 0 {
			recalc, err := upsertRecalcCursor(tx, page.ExchangeID, page.AccountKey, earliestLate, RecalcReasonLateFee)
			if err != nil {
				return err
			}
			result.Recalc = recalc
		}
		cursor := page.Cursor
		cursor.PageOffset += len(entries)
		cursor.PagesRead++
		if result.NewEntries == 0 && len(entries) > 0 {
			cursor.StallPages++
		} else {
			cursor.StallPages = 0
		}
		if page.GapReason != "" {
			cursor.GapReason = page.GapReason
			cursor.AmountUnknown = true
			cursor.GapFromMs = page.GapFromMs
			cursor.GapToMs = page.GapToMs
		}
		switch {
		case page.Complete || len(entries) < page.Limit:
			cursor.CursorTimeMs = cursor.UpperBoundMs
			cursor.Status = FundingSyncStatusOK
			result.Done = true
		case cursor.StallPages >= 3:
			cursor.Status = FundingSyncStatusStalled
			result.Done = true
		default:
			cursor.Status = FundingSyncStatusRunning
		}
		cursor.UpdatedAt = time.Now().UTC().UnixMilli()
		if err := tx.Save(&cursor).Error; err != nil {
			return err
		}
		result.Cursor = cursor
		return nil
	})
	return result, err
}

func (s *EvidenceLedgerStore) resolveFundingPosition(tx *gorm.DB, entry RawFundingEntry) (int64, string, error) {
	if entry.Contract == "" || entry.TimeNs <= 0 {
		return 0, "", nil
	}
	ms := entry.TimeNs / int64(time.Millisecond)
	symbol := canonical.Symbol(entry.Contract)
	var positions []TraderPosition
	if err := tx.Where("symbol = ? AND entry_time <= ? AND (exit_time = 0 OR exit_time >= ?)", symbol, ms, ms).
		Order("entry_time DESC").Limit(2).Find(&positions).Error; err != nil || len(positions) != 1 {
		if err != nil {
			return 0, "", err
		}
		return 0, "", nil
	}
	pos := positions[0]
	if pos.EntryOrderID == "" {
		return pos.ID, "", nil
	}
	var order TraderOrder
	if err := tx.Where("exchange_id = ? AND exchange_order_id = ?", entry.ExchangeID, pos.EntryOrderID).
		First(&order).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, "", err
		}
		return pos.ID, "", nil
	}
	return pos.ID, order.OperationID, nil
}

// GetFundingSyncCursor reads the persisted funding cursor.
func (s *EvidenceLedgerStore) GetFundingSyncCursor(exchangeID, accountKey, currency, stream string) (*FundingSyncCursor, error) {
	if currency == "" {
		currency = "USDT"
	}
	if stream == "" {
		stream = FundingSyncStreamDefault
	}
	var cursor FundingSyncCursor
	err := s.db.Where("exchange_id = ? AND account_key = ? AND currency = ? AND stream = ?",
		exchangeID, accountKey, currency, stream).First(&cursor).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &cursor, nil
}

// RecordFundingGap marks an unproven range without moving the continuous
// cursor. The amount is unknown, never zero.
func (s *EvidenceLedgerStore) RecordFundingGap(exchangeID, accountKey, currency, stream string, fromMs, toMs int64, reason string) error {
	if currency == "" {
		currency = "USDT"
	}
	if stream == "" {
		stream = FundingSyncStreamDefault
	}
	now := time.Now().UTC().UnixMilli()
	return s.db.Model(&FundingSyncCursor{}).
		Where("exchange_id = ? AND account_key = ? AND currency = ? AND stream = ?", exchangeID, accountKey, currency, stream).
		Updates(map[string]interface{}{
			"gap_from_ms":    fromMs,
			"gap_to_ms":      toMs,
			"gap_reason":     reason,
			"amount_unknown": true,
			"status":         FundingSyncStatusUnavailable,
			"updated_at":     now,
		}).Error
}

// ListFundingEntries returns stored flows, newest first, for one account.
func (s *EvidenceLedgerStore) ListFundingEntries(exchangeID, accountKey string, limit int) ([]FundingEntry, error) {
	if limit <= 0 {
		limit = 500
	}
	var rows []FundingEntry
	err := s.db.Where("exchange_id = ? AND account_key = ?", exchangeID, accountKey).
		Order("time_ns DESC, id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// FundingEntriesForPosition returns only flows provably linked to one position.
// A lifecycle total has no flow id and is never allocated to a period.
func (s *EvidenceLedgerStore) FundingEntriesForPosition(positionID int64) ([]FundingEntry, error) {
	var rows []FundingEntry
	err := s.db.Where("position_id = ? AND flow_id <> '' AND amount_known = ?", positionID, true).
		Order("time_ns ASC").Find(&rows).Error
	return rows, err
}

// FundingAllocation is the period allocation input for ticket 22. It refuses to
// spread a lifecycle total across management periods.
type FundingAllocation struct {
	Amount      float64
	Count       int
	Unallocated float64
	Unknown     bool
}

// AllocateFunding sums only flow-level entries inside [fromMs, toMs). A
// lifecycle-only total stays unallocated.
func AllocateFunding(entries []FundingEntry, fromMs, toMs int64) FundingAllocation {
	result := FundingAllocation{}
	for _, entry := range entries {
		if entry.Source == FundingSourceLifecycleTotal || entry.FlowID == "" {
			result.Unallocated += entry.Amount
			continue
		}
		if !entry.AmountKnown {
			result.Unknown = true
			continue
		}
		if entry.TimeMs < fromMs || entry.TimeMs >= toMs {
			continue
		}
		result.Amount += entry.Amount
		result.Count++
	}
	return result
}

func legCount(legs []RawFillLeg) int {
	if len(legs) == 0 {
		return 1
	}
	return len(legs)
}

func signedFee(trade RawFill) float64 {
	if trade.FeeSign < 0 {
		return -trade.Fee
	}
	return trade.Fee
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func sumRawDecimals(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	var ra, rb big.Rat
	if _, ok := ra.SetString(a); !ok {
		return a
	}
	if _, ok := rb.SetString(b); !ok {
		return a
	}
	return ratDecimalString(new(big.Rat).Add(&ra, &rb))
}

func ratDecimalString(r *big.Rat) string {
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
