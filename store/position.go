package store

import (
	"fmt"
	"math"
	"nofx/canonical"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"nofx/logger"
)

// adaptivePriceRound rounds a price based on its magnitude to preserve meaningful precision.
// For small prices (like meme coins), it preserves more decimal places.
// It detects the number of decimal places needed from the reference price(s).
func adaptivePriceRound(price float64, referencePrices ...float64) float64 {
	if price == 0 {
		return 0
	}

	// Find the minimum magnitude among all prices (including the price itself)
	minMagnitude := math.Abs(price)
	for _, ref := range referencePrices {
		if ref > 0 && ref < minMagnitude {
			minMagnitude = ref
		}
	}

	// Determine decimal places needed based on price magnitude
	// For price 0.000000541, we need ~15 decimal places
	// For price 0.0001, we need ~8 decimal places
	// For price 1.0, we need ~4 decimal places
	var multiplier float64
	switch {
	case minMagnitude < 0.000001: // Ultra small (meme coins like CHEEMS, SHIB)
		multiplier = 1e15 // 15 decimal places
	case minMagnitude < 0.0001: // Very small (PEPE, FLOKI)
		multiplier = 1e12 // 12 decimal places
	case minMagnitude < 0.01: // Small
		multiplier = 1e10 // 10 decimal places
	case minMagnitude < 1: // Medium
		multiplier = 1e8 // 8 decimal places
	default: // Large
		multiplier = 1e6 // 6 decimal places
	}

	return math.Round(price*multiplier) / multiplier
}

// getPriceDecimalPlaces returns the number of decimal places in a price string
func getPriceDecimalPlaces(price float64) int {
	if price == 0 {
		return 0
	}
	s := strconv.FormatFloat(price, 'f', -1, 64)
	idx := strings.Index(s, ".")
	if idx == -1 {
		return 0
	}
	return len(s) - idx - 1
}

// formatDuration formats a duration
func formatDuration(d time.Duration) string {
	return formatDurationMs(d.Milliseconds())
}

// formatDurationMs formats a duration in milliseconds
func formatDurationMs(ms int64) string {
	seconds := ms / 1000
	minutes := seconds / 60
	hours := minutes / 60
	days := hours / 24

	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	if hours < 24 {
		remainingMins := minutes % 60
		if remainingMins == 0 {
			return fmt.Sprintf("%dh", hours)
		}
		return fmt.Sprintf("%dh%dm", hours, remainingMins)
	}
	remainingHours := hours % 24
	if remainingHours == 0 {
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%dd%dh", days, remainingHours)
}

// TraderPosition position record
// All time fields use int64 millisecond timestamps (UTC) to avoid timezone issues
type TraderPosition struct {
	ID                 int64   `gorm:"primaryKey;autoIncrement" json:"id"`
	TraderID           string  `gorm:"column:trader_id;not null;index:idx_positions_trader" json:"trader_id"`
	ExchangeID         string  `gorm:"column:exchange_id;not null;default:'';index:idx_positions_exchange" json:"exchange_id"`
	ExchangeType       string  `gorm:"column:exchange_type;not null;default:''" json:"exchange_type"`
	ExchangePositionID string  `gorm:"column:exchange_position_id;not null;default:''" json:"exchange_position_id"`
	Symbol             string  `gorm:"column:symbol;not null" json:"symbol"`
	Side               string  `gorm:"column:side;not null" json:"side"`
	EntryQuantity      float64 `gorm:"column:entry_quantity;default:0" json:"entry_quantity"`
	Quantity           float64 `gorm:"column:quantity;not null" json:"quantity"`
	EntryPrice         float64 `gorm:"column:entry_price;not null" json:"entry_price"`
	EntryOrderID       string  `gorm:"column:entry_order_id;default:''" json:"entry_order_id"`
	EntryTime          int64   `gorm:"column:entry_time;not null;index:idx_positions_entry" json:"entry_time"` // Unix milliseconds UTC
	ExitPrice          float64 `gorm:"column:exit_price;default:0" json:"exit_price"`
	ExitOrderID        string  `gorm:"column:exit_order_id;default:''" json:"exit_order_id"`
	ExitTime           int64   `gorm:"column:exit_time;index:idx_positions_exit" json:"exit_time"` // Unix milliseconds UTC, 0 means not set
	RealizedPnL        float64 `gorm:"column:realized_pnl;default:0" json:"realized_pnl"`
	Fee                float64 `gorm:"column:fee;default:0" json:"fee"`
	Leverage           int     `gorm:"column:leverage;default:1" json:"leverage"`
	Status             string  `gorm:"column:status;default:OPEN;index:idx_positions_status" json:"status"`
	CloseReason        string  `gorm:"column:close_reason;default:''" json:"close_reason"`
	Source             string  `gorm:"column:source;default:system" json:"source"`
	CreatedAt          int64   `gorm:"column:created_at" json:"created_at"` // Unix milliseconds UTC
	UpdatedAt          int64   `gorm:"column:updated_at" json:"updated_at"` // Unix milliseconds UTC

	// ---- A1 状态与持仓 ----
	// EntryTimeSource 入场时间的真实来源：
	//   db_position（数据库仓位记录 entry_time）/ entry_fill（该仓位最早开仓成交）/
	//   first_observed（确实取不到，只能记首次观察时间，不得冒充入场时间）。
	EntryTimeSource string `gorm:"column:entry_time_source;default:''" json:"entry_time_source"`

	// ---- A2 金额、费用与净额 ----
	// 原精度毛额与逐段费用：入库不做 0.01 舍入；NetPnL = GrossPnL - EntryFee - ExitFee + FundingFee。
	GrossPnL   float64 `gorm:"column:gross_pnl;default:0" json:"gross_pnl"`
	EntryFee   float64 `gorm:"column:entry_fee;default:0" json:"entry_fee"`
	ExitFee    float64 `gorm:"column:exit_fee;default:0" json:"exit_fee"`
	FundingFee float64 `gorm:"column:funding_fee;default:0" json:"funding_fee"`
	// FundingSource 资金费来源：ledger（Gate 账户流水按生命周期累计）/ unavailable（历史无流水，
	// 不把 0 当真实资金费）。FundingCheckedAt 为最近一次流水查询时刻（Unix ms）。
	FundingSource    string `gorm:"column:funding_source;default:''" json:"funding_source"`
	FundingCheckedAt int64  `gorm:"column:funding_checked_at;default:0" json:"funding_checked_at"`
	// FundingNote 最近一次资金费查询的窗口与完整性状态（R2：分页截断/保留期/读取错误），
	// 空结果只在窗口完整性可确认时才写 ledger+0。
	FundingNote string  `gorm:"column:funding_note;default:''" json:"funding_note"`
	NetPnL      float64 `gorm:"column:net_pnl;default:0" json:"net_pnl"`
	// PnLSource 毛额来源：exchange_prices（交易所价格重算）/ legacy_stored（历史存储值，仅迁移）/
	// exchange_fills（逐笔成交累计，新记录）。
	PnLSource string `gorm:"column:pnl_source;default:''" json:"pnl_source"`
	// FeeSource 费用拆分来源：fills（逐笔成交）/ legacy_aggregate（历史合计，无法拆到单边）。
	FeeSource string `gorm:"column:fee_source;default:''" json:"fee_source"`

	// ---- A3 来源与基线 ----
	// RunID 归属的运行段（trader 创建时刻的运行标识）；创建前的导入记录单独标注。
	RunID           string `gorm:"column:run_id;default:''" json:"run_id"`
	OpenDecisionID  int64  `gorm:"column:open_decision_id;default:0" json:"open_decision_id"`
	CloseDecisionID int64  `gorm:"column:close_decision_id;default:0" json:"close_decision_id"`
	// ExitSource 退出来源：model / exchange_stop / manual / unknown。
	ExitSource string `gorm:"column:exit_source;default:''" json:"exit_source"`
	// StopOrderID 触发该仓位退出的交易所条件单 ID（交易所止损时记录）。
	StopOrderID string `gorm:"column:stop_order_id;default:''" json:"stop_order_id"`
	// StopOrderSource 条件单 ID 的来源：exchange_trigger（运行时按触发后普通委托关联）/
	// investigation_evidence（冻结调查证据回填）/ unavailable（无法定位）。
	StopOrderSource string `gorm:"column:stop_order_source;default:''" json:"stop_order_source"`
	// SourceNote 来源说明：历史调用方待定位、开发验证证据等。
	SourceNote string `gorm:"column:source_note;default:''" json:"source_note"`
	// LeverageSource 杠杆来源：decision（开仓决策）/ exchange / unknown。
	LeverageSource string `gorm:"column:leverage_source;default:''" json:"leverage_source"`

	// ---- A5 跨轮状态与依据 ----
	// EntryReason 开仓当轮的原依据摘要；Invalidation 失效条件原文；
	// EntryStructure 开仓时依据的已收线结构快照（周期与最后一根已收线时间）。
	EntryReason    string `gorm:"column:entry_reason;default:''" json:"entry_reason"`
	Invalidation   string `gorm:"column:invalidation;default:''" json:"invalidation"`
	EntryStructure string `gorm:"column:entry_structure;default:''" json:"entry_structure"`
	// LastProtectionResult 最近一次保护动作的结构化结果（请求值/结果/错误/新旧生效值/确认来源/时间），
	// 进入下一轮 prompt 的「上次执行结果」。
	LastProtectionResult string `gorm:"column:last_protection_result;default:''" json:"last_protection_result"`
	ProtectionUpdatedAt  int64  `gorm:"column:protection_updated_at;default:0" json:"protection_updated_at"`
}

// TableName returns the table name
func (TraderPosition) TableName() string {
	return "trader_positions"
}

// 持仓记录状态。RECONCILED 是「交易所上已不可归属、但平仓成交可能还没同步到」的中间态：
// 不计入历史与统计（所有统计只取 CLOSED），等迟到的平仓成交回填后转为 CLOSED。
// 不能直接按 CLOSED 落库：那时候既没有出场价也没有真实盈亏，写 0 会造出 -100%×杠杆 的假交易。
const (
	PositionStatusOpen       = "OPEN"
	PositionStatusClosed     = "CLOSED"
	PositionStatusReconciled = "RECONCILED"

	// ReconciledPositionGone 仓位在交易所上已经消失，平仓成交可能稍后才同步到（可回填）
	ReconciledPositionGone = "reconciled: position no longer exists on the exchange"
	// ReconciledEntryMismatch 交易所仓位入场价与记录不符（不可归属，且不存在属于本记录的平仓成交）
	ReconciledEntryMismatch = "reconciled: exchange position entry price differs from this record"
)

// positionQuantityTolerance 把“数量视为零”的容差按持仓规模缩放（0.01%，绝对下限 1e-9）。
// 不能用固定 0.0001：BTC 合约 2 张 = 0.0002 BTC，平掉一半后剩余 0.0001，
// 固定容差会把“还剩一半”当成零，提前关闭记录并让剩余仓位脱离归属。
func positionQuantityTolerance(scale float64) float64 {
	tolerance := math.Abs(scale) * 1e-4
	if tolerance < 1e-9 {
		return 1e-9
	}
	return tolerance
}

// PositionStore position storage
type PositionStore struct {
	db *gorm.DB
}

// NewPositionStore creates position storage instance
func NewPositionStore(db *gorm.DB) *PositionStore {
	return &PositionStore{db: db}
}

// Tx binds the same store methods to a caller-owned transaction so a page's
// position projection commits or rolls back with its evidence.
func (s *PositionStore) Tx(tx *gorm.DB) *PositionStore {
	return &PositionStore{db: tx}
}

// isPostgres checks if the database is PostgreSQL
func (s *PositionStore) isPostgres() bool {
	return s.db.Dialector.Name() == "postgres"
}

// InitTables initializes position tables
func (s *PositionStore) InitTables() error {
	// For PostgreSQL with existing table, skip AutoMigrate
	if s.isPostgres() {
		var tableExists int64
		s.db.Raw(`SELECT COUNT(*) FROM information_schema.tables WHERE table_name = 'trader_positions'`).Scan(&tableExists)
		if tableExists > 0 {
			// Migrate timestamp columns to bigint (Unix milliseconds UTC)
			// Check if column is still timestamp type before migrating
			timestampColumns := []string{"entry_time", "exit_time", "created_at", "updated_at"}
			for _, col := range timestampColumns {
				var dataType string
				s.db.Raw(`SELECT data_type FROM information_schema.columns WHERE table_name = 'trader_positions' AND column_name = ?`, col).Scan(&dataType)
				if dataType == "timestamp with time zone" || dataType == "timestamp without time zone" {
					// Convert timestamp to Unix milliseconds (bigint)
					s.db.Exec(fmt.Sprintf(`ALTER TABLE trader_positions ALTER COLUMN %s TYPE BIGINT USING EXTRACT(EPOCH FROM %s) * 1000`, col, col))
				}
			}
			if err := s.ensurePositionColumns(); err != nil {
				return err
			}

			// Just ensure index exists
			s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_positions_exchange_pos_unique ON trader_positions(exchange_id, exchange_position_id) WHERE exchange_position_id != ''`)
			if err := s.migratePositionAmounts(); err != nil {
				return err
			}
			if err := s.migratePositionAttribution(); err != nil {
				return err
			}
			return s.migratePositionBackfill()
		}
	}

	if err := s.db.AutoMigrate(&TraderPosition{}); err != nil {
		return fmt.Errorf("failed to migrate trader_positions table: %w", err)
	}
	if err := s.ensurePositionColumns(); err != nil {
		return err
	}

	// Create unique partial index for exchange position deduplication
	var indexSQL string
	if s.isPostgres() {
		indexSQL = `CREATE UNIQUE INDEX IF NOT EXISTS idx_positions_exchange_pos_unique ON trader_positions(exchange_id, exchange_position_id) WHERE exchange_position_id != ''`
	} else {
		indexSQL = `CREATE UNIQUE INDEX IF NOT EXISTS idx_positions_exchange_pos_unique ON trader_positions(exchange_id, exchange_position_id) WHERE exchange_position_id != ''`
	}
	if err := s.db.Exec(indexSQL).Error; err != nil {
		if !strings.Contains(err.Error(), "already exists") && !strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return fmt.Errorf("failed to create unique index: %w", err)
		}
	}

	if err := s.migratePositionAmounts(); err != nil {
		return err
	}
	if err := s.migratePositionAttribution(); err != nil {
		return err
	}
	return s.migratePositionBackfill()
}

// item31PositionColumns 是 Item #31 新增的列。AutoMigrate 之外单独确保存在：
// PostgreSQL 既有表跳过 AutoMigrate，缺列会让所有持仓查询失败。
var item31PositionColumns = []string{
	"entry_time_source",
	"gross_pnl", "entry_fee", "exit_fee", "funding_fee", "funding_source", "funding_checked_at", "funding_note", "net_pnl", "pnl_source", "fee_source",
	"run_id", "open_decision_id", "close_decision_id", "exit_source", "stop_order_id", "stop_order_source", "source_note", "leverage_source",
	"entry_reason", "invalidation", "entry_structure", "last_protection_result", "protection_updated_at",
}

func (s *PositionStore) ensurePositionColumns() error {
	migrator := s.db.Migrator()
	for _, col := range item31PositionColumns {
		if migrator.HasColumn(&TraderPosition{}, col) {
			continue
		}
		if err := migrator.AddColumn(&TraderPosition{}, col); err != nil {
			return fmt.Errorf("failed to add trader_positions.%s: %w", col, err)
		}
	}
	return nil
}

// migratePositionAmounts 为旧记录补齐原精度金额与费用拆分（增量、幂等，不删除/不改写其他字段）。
// 只处理 pnl_source 仍为空的已平仓记录：算过的记录不会再次进入。
//
//	毛额：用交易所真实入场/出场价与开仓数量重算（(exit-entry)×qty，方向感知），
//	      价格不可得时保留历史存储值并标 legacy_stored，不伪造。
//	费用：用逐笔成交的 commission 按开/平方向拆分；合计与历史 fee 不一致时（例如
//	      当时的平仓成交已超出同步窗口）保留历史合计并标 legacy_aggregate，不编造拆分。
//	净额：gross - entry_fee - exit_fee + funding（资金费历史无记录，记 0 且由 funding 列可查）。
func (s *PositionStore) migratePositionAmounts() error {
	var positions []TraderPosition
	if err := s.db.Where("pnl_source = '' AND status IN ?", []string{PositionStatusClosed, PositionStatusReconciled}).
		Find(&positions).Error; err != nil {
		return fmt.Errorf("failed to query legacy positions for amount migration: %w", err)
	}
	for _, pos := range positions {
		updates := map[string]interface{}{}
		gross := pos.RealizedPnL
		pnlSource := "legacy_stored"
		if pos.ExitTime > 0 && pos.EntryPrice > 0 && pos.ExitPrice > 0 && pos.EntryQuantity > 0 {
			if strings.EqualFold(pos.Side, "SHORT") {
				gross = (pos.EntryPrice - pos.ExitPrice) * pos.EntryQuantity
			} else {
				gross = (pos.ExitPrice - pos.EntryPrice) * pos.EntryQuantity
			}
			pnlSource = "exchange_prices"
		}

		entryFee, exitFee, splitOK := s.splitFeesFromFills(pos)
		feeSource := "fills"
		if !splitOK {
			entryFee, exitFee = pos.Fee, 0
			feeSource = "legacy_aggregate"
		}
		net := gross - entryFee - exitFee + pos.FundingFee

		updates["gross_pnl"] = gross
		updates["entry_fee"] = entryFee
		updates["exit_fee"] = exitFee
		updates["net_pnl"] = net
		updates["pnl_source"] = pnlSource
		updates["fee_source"] = feeSource
		if err := s.db.Model(&TraderPosition{}).Where("id = ?", pos.ID).Updates(updates).Error; err != nil {
			return fmt.Errorf("failed to migrate position %d amounts: %w", pos.ID, err)
		}
	}
	return nil
}

// splitFeesFromFills 从逐笔成交还原单边手续费；成交合计与历史 fee 不一致时返回 false。
func (s *PositionStore) splitFeesFromFills(pos TraderPosition) (entryFee, exitFee float64, ok bool) {
	if pos.Fee == 0 {
		// 没有记录到费用：逐笔成交也查不到时按 0 处理（不是误差，是真实无费用记录）
		return 0, 0, s.hasMatchingFills(pos)
	}
	start := pos.EntryTime
	if start <= 0 {
		start = pos.ExitTime - 24*60*60*1000
	}
	end := pos.ExitTime
	if end <= 0 {
		end = start + 24*60*60*1000
	}
	type feeRow struct {
		Entry float64
		Exit  float64
	}
	var row feeRow
	// Gate 是单向持仓模式，订单 position_side 固定为 BOTH，不能按它区分开平；
	// 用成交方向区分：LONG 开仓 BUY / 平仓 SELL，SHORT 相反（Item #31 / A2）。
	openSide := "BUY"
	if strings.EqualFold(pos.Side, "SHORT") {
		openSide = "SELL"
	}
	err := s.db.Raw(`
		SELECT
			COALESCE(SUM(CASE WHEN f.side = ? THEN f.commission ELSE 0 END), 0) AS entry,
			COALESCE(SUM(CASE WHEN f.side <> ? THEN f.commission ELSE 0 END), 0) AS exit
		FROM trader_fills f
		WHERE f.trader_id = ? AND f.symbol = ?
		  AND f.created_at >= ? AND f.created_at <= ?
	`, openSide, openSide, pos.TraderID, pos.Symbol, start-5000, end+5000).Scan(&row).Error
	if err != nil {
		return 0, 0, false
	}
	if math.Abs(row.Entry+row.Exit-pos.Fee) > math.Max(1e-6, math.Abs(pos.Fee)*1e-6) {
		return 0, 0, false
	}
	return row.Entry, row.Exit, true
}

// hasMatchingFills 判断该仓位时间段内是否存在成交（无费用记录时用于区分“确无费用”与“缺数据”）。
func (s *PositionStore) hasMatchingFills(pos TraderPosition) bool {
	var count int64
	err := s.db.Raw(`
		SELECT COUNT(*) FROM trader_fills f
		WHERE f.trader_id = ? AND f.symbol = ?
		  AND f.created_at >= ? AND f.created_at <= ?
	`, pos.TraderID, pos.Symbol, pos.EntryTime-5000, pos.ExitTime+5000).Scan(&count).Error
	return err == nil && count > 0
}

// Create creates position record
func (s *PositionStore) Create(pos *TraderPosition) error {
	pos.Status = "OPEN"
	if pos.EntryQuantity == 0 {
		pos.EntryQuantity = pos.Quantity
	}
	return s.db.Create(pos).Error
}

// ClosePosition closes position
func (s *PositionStore) ClosePosition(id int64, exitPrice float64, exitOrderID string, realizedPnL float64, fee float64, closeReason string) error {
	nowMs := time.Now().UTC().UnixMilli()
	return s.db.Model(&TraderPosition{}).Where("id = ?", id).Updates(map[string]interface{}{
		"exit_price":    exitPrice,
		"exit_order_id": exitOrderID,
		"exit_time":     nowMs,
		"realized_pnl":  realizedPnL,
		"fee":           fee,
		"status":        "CLOSED",
		"close_reason":  closeReason,
		"updated_at":    nowMs,
	}).Error
}

// ReconcileClose 把对账确认已不可归属的 OPEN 记录转为 RECONCILED：不编造出场价与盈亏，
// 也不进入历史/统计。仓位消失的平仓成交如果只是迟到（同步退避或主周期先于同步），
// 会由 BackfillReconciledClose 回填后转为 CLOSED。
func (s *PositionStore) ReconcileClose(id int64, reason string) error {
	nowMs := time.Now().UTC().UnixMilli()
	return s.db.Model(&TraderPosition{}).Where("id = ? AND status = ?", id, PositionStatusOpen).
		Updates(map[string]interface{}{
			"status":       PositionStatusReconciled,
			"exit_time":    nowMs,
			"close_reason": reason,
			"updated_at":   nowMs,
		}).Error
}

// GetBackfillableReconciledPosition 找到可以接收迟到平仓成交的 RECONCILED 记录：
// 只匹配「仓位消失」类对账（入场价不符的记录本来就不属于这些成交），
// 且限定在同步窗口内，避免把很久以前的记录重新翻出来。
func (s *PositionStore) GetBackfillableReconciledPosition(traderID, symbol, side string, sinceMs int64) (*TraderPosition, error) {
	var pos TraderPosition
	err := s.db.Where(
		"trader_id = ? AND symbol = ? AND side = ? AND status = ? AND close_reason = ? AND exit_time >= ?",
		traderID, symbol, side, PositionStatusReconciled, ReconciledPositionGone, sinceMs,
	).Order("exit_time DESC").First(&pos).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to query reconciled position: %w", err)
	}
	return &pos, nil
}

// BackfillReconciledClose 把迟到的一条平仓成交应用到 RECONCILED 记录：按成交数量递减剩余数量、
// 加权出场价、累加真实盈亏与手续费。剩余数量归零时转为 CLOSED 并进入历史；
// 同一平仓委托拆成多笔成交时，前几笔保持 RECONCILED，等最后一笔到齐。
// 返回 false 表示这条记录已不再可回填（例如已被处理或状态变化），调用方应跳过这条成交。
func (s *PositionStore) BackfillReconciledClose(id int64, fillQty, fillPrice, realizedPnL, fee float64, tradeTimeMs int64, exitOrderID string) (bool, error) {
	var pos TraderPosition
	if err := s.db.First(&pos, id).Error; err != nil {
		return false, fmt.Errorf("failed to get reconciled position: %w", err)
	}
	if pos.Status != PositionStatusReconciled || fillQty <= 0 || fillPrice <= 0 || pos.Quantity <= 0 {
		return false, nil
	}

	closedQty := fillQty
	if closedQty > pos.Quantity {
		logger.Infof("  ⚠️ Reconciled backfill over-close: %s %s closes %.6f of %.6f, clamping",
			pos.Symbol, pos.Side, closedQty, pos.Quantity)
		closedQty = pos.Quantity
	}
	prevClosed := pos.EntryQuantity - pos.Quantity
	if prevClosed < 0 {
		prevClosed = 0
	}
	totalClosed := prevClosed + closedQty

	exitPrice := fillPrice
	if prevClosed > 0 && pos.ExitPrice > 0 {
		exitPrice = (pos.ExitPrice*prevClosed + fillPrice*closedQty) / totalClosed
		exitPrice = adaptivePriceRound(exitPrice, pos.ExitPrice, fillPrice, pos.EntryPrice)
	}
	// 毛额按真实价格重算，不先舍入到 0.01 USDT（Item #31 / A2）：交易所不提供 realized PnL 时，
	// 用本次成交价与入场价计算这一段毛盈亏。
	if realizedPnL == 0 && pos.EntryPrice > 0 {
		if strings.EqualFold(pos.Side, "SHORT") {
			realizedPnL = (pos.EntryPrice - fillPrice) * closedQty
		} else {
			realizedPnL = (fillPrice - pos.EntryPrice) * closedQty
		}
	}
	newGross := pos.GrossPnL + realizedPnL
	newExitFee := pos.ExitFee + fee
	newNet := newGross - pos.EntryFee - newExitFee + pos.FundingFee

	nowMs := time.Now().UTC().UnixMilli()
	updates := map[string]interface{}{
		"exit_price":    exitPrice,
		"exit_order_id": exitOrderID,
		"exit_time":     tradeTimeMs,
		"realized_pnl":  newGross,
		"gross_pnl":     newGross,
		"exit_fee":      newExitFee,
		"net_pnl":       newNet,
		"fee":           pos.Fee + fee,
		"pnl_source":    "exchange_fills",
		"fee_source":    "fills",
		"updated_at":    nowMs,
	}
	remaining := pos.Quantity - closedQty
	if remaining <= positionQuantityTolerance(pos.EntryQuantity) {
		finalQty := pos.EntryQuantity
		if finalQty <= 0 {
			finalQty = closedQty
		}
		updates["quantity"] = finalQty
		updates["status"] = PositionStatusClosed
		updates["close_reason"] = "sync"
	} else {
		updates["quantity"] = remaining
	}

	if err := s.db.Model(&TraderPosition{}).Where("id = ?", id).Updates(updates).Error; err != nil {
		return false, fmt.Errorf("failed to backfill reconciled position: %w", err)
	}
	return true, nil
}

// UpdatePositionQuantityAndPrice updates position quantity and recalculates entry price
// 只用于开仓合并（加仓）：手续费计入 entry_fee，净额由后续平仓按公式重算。
func (s *PositionStore) UpdatePositionQuantityAndPrice(id int64, addQty float64, addPrice float64, addFee float64) error {
	var pos TraderPosition
	if err := s.db.First(&pos, id).Error; err != nil {
		return fmt.Errorf("failed to get current position: %w", err)
	}

	currentEntryQty := pos.EntryQuantity
	if currentEntryQty == 0 {
		currentEntryQty = pos.Quantity
	}

	newQty := pos.Quantity + addQty
	newEntryQty := currentEntryQty + addQty
	newEntryPrice := (pos.EntryPrice*pos.Quantity + addPrice*addQty) / newQty
	// Use adaptive precision based on price magnitude (for meme coins with very small prices)
	newEntryPrice = adaptivePriceRound(newEntryPrice, pos.EntryPrice, addPrice)
	newFee := pos.Fee + addFee
	nowMs := time.Now().UTC().UnixMilli()

	return s.db.Model(&TraderPosition{}).Where("id = ?", id).Updates(map[string]interface{}{
		"quantity":       newQty,
		"entry_quantity": newEntryQty,
		"entry_price":    newEntryPrice,
		"fee":            newFee,
		"entry_fee":      pos.EntryFee + addFee,
		"updated_at":     nowMs,
	}).Error
}

// ReducePositionQuantity reduces position quantity for partial close.
// 毛额与单边费用按真实成交逐段累计，不做 0.01 舍入；净额按公式重算。
// If quantity reaches 0 (or near 0), automatically closes the position.
func (s *PositionStore) ReducePositionQuantity(id int64, reduceQty float64, exitPrice float64, addFee float64, addGross float64) error {
	var pos TraderPosition
	if err := s.db.First(&pos, id).Error; err != nil {
		return fmt.Errorf("failed to get current position: %w", err)
	}

	newQty := pos.Quantity - reduceQty
	newFee := pos.Fee + addFee
	newGross := pos.GrossPnL + addGross
	newNet := newGross - pos.EntryFee - (pos.ExitFee + addFee) + pos.FundingFee

	closedQty := pos.EntryQuantity - pos.Quantity
	newClosedQty := closedQty + reduceQty

	var newExitPrice float64
	if newClosedQty > 0 {
		newExitPrice = (pos.ExitPrice*closedQty + exitPrice*reduceQty) / newClosedQty
		// Use adaptive precision based on price magnitude (for meme coins with very small prices)
		newExitPrice = adaptivePriceRound(newExitPrice, pos.ExitPrice, exitPrice, pos.EntryPrice)
	}

	nowMs := time.Now().UTC().UnixMilli()

	// Check if position should be fully closed (quantity reduced to ~0). The tolerance scales with the
	// position size: a fixed 0.0001 would close a 0.0002 BTC record when the first half is closed.
	if newQty <= positionQuantityTolerance(pos.EntryQuantity) {
		// Auto-close: set status to CLOSED
		return s.db.Model(&TraderPosition{}).Where("id = ?", id).Updates(map[string]interface{}{
			"quantity":     0,
			"fee":          newFee,
			"exit_price":   newExitPrice,
			"realized_pnl": newGross,
			"gross_pnl":    newGross,
			"exit_fee":     pos.ExitFee + addFee,
			"net_pnl":      newNet,
			"pnl_source":   "exchange_fills",
			"fee_source":   "fills",
			"status":       "CLOSED",
			"exit_time":    nowMs,
			"close_reason": "sync",
			"updated_at":   nowMs,
		}).Error
	}

	return s.db.Model(&TraderPosition{}).Where("id = ?", id).Updates(map[string]interface{}{
		"quantity":     newQty,
		"fee":          newFee,
		"exit_price":   newExitPrice,
		"realized_pnl": newGross,
		"gross_pnl":    newGross,
		"exit_fee":     pos.ExitFee + addFee,
		"net_pnl":      newNet,
		"pnl_source":   "exchange_fills",
		"fee_source":   "fills",
		"updated_at":   nowMs,
	}).Error
}

// UpdatePositionExchangeInfo updates exchange_id and exchange_type
func (s *PositionStore) UpdatePositionExchangeInfo(id int64, exchangeID, exchangeType string) error {
	nowMs := time.Now().UTC().UnixMilli()
	return s.db.Model(&TraderPosition{}).Where("id = ?", id).Updates(map[string]interface{}{
		"exchange_id":   exchangeID,
		"exchange_type": exchangeType,
		"updated_at":    nowMs,
	}).Error
}

// ClosePositionFully marks position as fully closed
// exitTimeMs is Unix milliseconds UTC
// SyncPositionSnapshot aligns an OPEN record with the current exchange position (same entry price,
// stale quantity because the close fills were outside the sync window). Used by the trader's startup
// reconciliation; it never changes the record's entry price.
func (s *PositionStore) SyncPositionSnapshot(id int64, quantity, entryPrice float64) error {
	return s.db.Model(&TraderPosition{}).Where("id = ?", id).Updates(map[string]interface{}{
		"quantity":    quantity,
		"entry_price": entryPrice,
		"updated_at":  time.Now().UTC().UnixMilli(),
	}).Error
}

func (s *PositionStore) ClosePositionFully(id int64, exitPrice float64, exitOrderID string, exitTimeMs int64, grossPnL float64, entryFee float64, exitFee float64, closeReason string) error {
	var pos TraderPosition
	if err := s.db.First(&pos, id).Error; err != nil {
		return fmt.Errorf("failed to get position: %w", err)
	}

	quantity := pos.Quantity
	if pos.EntryQuantity > 0 {
		quantity = pos.EntryQuantity
	}
	net := grossPnL - entryFee - exitFee + pos.FundingFee

	return s.db.Model(&TraderPosition{}).Where("id = ?", id).Updates(map[string]interface{}{
		"quantity":      quantity,
		"exit_price":    exitPrice,
		"exit_order_id": exitOrderID,
		"exit_time":     exitTimeMs,
		"realized_pnl":  grossPnL,
		"gross_pnl":     grossPnL,
		"entry_fee":     entryFee,
		"exit_fee":      exitFee,
		"net_pnl":       net,
		"fee":           entryFee + exitFee,
		"pnl_source":    "exchange_fills",
		"fee_source":    "fills",
		"status":        "CLOSED",
		"close_reason":  closeReason,
		"updated_at":    time.Now().UTC().UnixMilli(),
	}).Error
}

// DeleteAllOpenPositions deletes all OPEN positions for a trader
func (s *PositionStore) DeleteAllOpenPositions(traderID string) error {
	return s.db.Where("trader_id = ? AND status = ?", traderID, "OPEN").Delete(&TraderPosition{}).Error
}

// GetOpenPositions gets all open positions
func (s *PositionStore) GetOpenPositions(traderID string) ([]*TraderPosition, error) {
	var positions []*TraderPosition
	err := s.db.Where("trader_id = ? AND status = ?", traderID, "OPEN").
		Order("entry_time DESC").
		Find(&positions).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query open positions: %w", err)
	}

	// Fix EntryQuantity if it's 0
	for _, pos := range positions {
		if pos.EntryQuantity == 0 {
			pos.EntryQuantity = pos.Quantity
		}
	}
	return positions, nil
}

// GetOpenPositionBySymbol gets open position for specified symbol and direction.
// 标的与方向经 canonical 唯一入口归一化后再查询：交易所返回 BTC_USDT/long，
// 存储是 BTCUSDT/LONG，任一侧不归一化都会查不到记录（Item #31 / F1）。
func (s *PositionStore) GetOpenPositionBySymbol(traderID, symbol, side string) (*TraderPosition, error) {
	symbol = canonical.Symbol(symbol)
	side = canonical.Side(side)
	var pos TraderPosition
	err := s.db.Where("trader_id = ? AND symbol = ? AND side = ? AND status = ?", traderID, symbol, side, "OPEN").
		Order("entry_time DESC").
		First(&pos).Error

	if err == nil {
		if pos.EntryQuantity == 0 {
			pos.EntryQuantity = pos.Quantity
		}
		return &pos, nil
	}

	if err == gorm.ErrRecordNotFound {
		// 兼容旧数据：历史上可能只写基础币种（不带 USDT 后缀）。
		base := canonical.BaseSymbol(symbol)
		if base != symbol && base != "" {
			err = s.db.Where("trader_id = ? AND symbol = ? AND side = ? AND status = ?", traderID, base, side, "OPEN").
				Order("entry_time DESC").
				First(&pos).Error
			if err == nil {
				if pos.EntryQuantity == 0 {
					pos.EntryQuantity = pos.Quantity
				}
				return &pos, nil
			}
		}
		return nil, nil
	}
	return nil, err
}

// PositionLifecycleLowerBound 返回同一 trader/symbol 上、**当前仓位生命周期开始之前**
// 最近一次已结束生命周期的退出时刻（Unix ms）；没有时返回 0。
//
// beforeMs 必须是当前仓位自己的生命周期锚点（开仓/首见/记录创建时刻，或已平仓记录的
// 自身退出时刻），不能传 now：对历史/回放仓位，now 会把本仓位之后才结束的其它生命周期
// 当成下界，从而排除本仓位自己的开仓成交（Item #31 / C2.1，R1）。调用方见
// trader.resolvePositionEntryTime 的 positionLifecycleAnchorMs。
func (s *PositionStore) PositionLifecycleLowerBound(traderID, symbol string, excludeID int64, beforeMs int64) int64 {
	if traderID == "" || symbol == "" {
		return 0
	}
	symbol = canonical.Symbol(symbol)
	if beforeMs <= 0 {
		beforeMs = time.Now().UTC().UnixMilli()
	}
	var bound int64
	err := s.db.Raw(`
		SELECT COALESCE(MAX(exit_time), 0)
		FROM trader_positions
		WHERE trader_id = ? AND symbol = ? AND id <> ? AND exit_time > 0 AND exit_time <= ?
	`, traderID, symbol, excludeID, beforeMs).Scan(&bound).Error
	if err != nil {
		return 0
	}
	return bound
}

// GetEarliestEntryFillTime 返回该仓位生命周期内最早一笔开仓成交的时间（Unix ms）。
// 只用于 DB 仓位记录缺失 entry_time 时的真实来源回退（Item #31 / A1）：
//   - entryOrderID 非空时优先按该成交/订单精确关联（trader_positions.entry_order_id 存
//     真实 exchange_trade_id；兼容存量里存订单 ID 的形态）；
//   - 否则按订单方向（多开 BUY / 空开 SELL）与 order_action LIKE 'open_%' 过滤，
//     并且只取 lifecycleLowerMs 之后、now 之前的成交；
//   - Gate 是单向持仓，trader_orders.position_side 恒为 BOTH，不能按它区分开平。
//
// 查不到返回 0。
func (s *PositionStore) GetEarliestEntryFillTime(traderID, symbol, side, entryOrderID string, lifecycleLowerMs, nowMs int64) (int64, error) {
	symbol = canonical.Symbol(symbol)
	side = canonical.Side(side)
	openSide := "BUY"
	if side == "SHORT" {
		openSide = "SELL"
	}
	if nowMs <= 0 {
		nowMs = time.Now().UTC().UnixMilli()
	}
	var earliest int64
	query := `
		SELECT COALESCE(MIN(f.created_at), 0)
		FROM trader_fills f
		JOIN trader_orders o ON o.id = f.order_id
		WHERE f.trader_id = ? AND f.symbol = ? AND o.order_action LIKE 'open_%'
		  AND o.side = ? AND f.created_at >= ? AND f.created_at <= ?`
	args := []interface{}{traderID, symbol, openSide, lifecycleLowerMs, nowMs + 5000}
	if entryOrderID = strings.TrimSpace(entryOrderID); entryOrderID != "" {
		query += ` AND (f.exchange_trade_id = ? OR o.exchange_order_id = ?)`
		args = append(args, entryOrderID, entryOrderID)
	}
	if err := s.db.Raw(query, args...).Scan(&earliest).Error; err != nil {
		return 0, fmt.Errorf("failed to query earliest entry fill: %w", err)
	}
	return earliest, nil
}

// GetClosedPositions gets closed positions
func (s *PositionStore) GetClosedPositions(traderID string, limit int) ([]*TraderPosition, error) {
	var positions []*TraderPosition
	err := s.db.Where("trader_id = ? AND status = ?", traderID, "CLOSED").
		Order("exit_time DESC").
		Limit(limit).
		Find(&positions).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query closed positions: %w", err)
	}

	for _, pos := range positions {
		if pos.EntryQuantity == 0 {
			pos.EntryQuantity = pos.Quantity
		}
	}
	return positions, nil
}

// GetAllOpenPositions gets all traders' open positions
func (s *PositionStore) GetAllOpenPositions() ([]*TraderPosition, error) {
	var positions []*TraderPosition
	err := s.db.Where("status = ?", "OPEN").
		Order("trader_id, entry_time DESC").
		Find(&positions).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query all open positions: %w", err)
	}

	for _, pos := range positions {
		if pos.EntryQuantity == 0 {
			pos.EntryQuantity = pos.Quantity
		}
	}
	return positions, nil
}

// ExistsWithExchangePositionID checks if a position exists
func (s *PositionStore) ExistsWithExchangePositionID(exchangeID, exchangePositionID string) (bool, error) {
	if exchangePositionID == "" {
		return false, nil
	}

	var count int64
	err := s.db.Model(&TraderPosition{}).
		Where("exchange_id = ? AND exchange_position_id = ?", exchangeID, exchangePositionID).
		Count(&count).Error
	if err != nil {
		return false, fmt.Errorf("failed to check position existence: %w", err)
	}
	return count > 0, nil
}

// GetOpenPositionByExchangePositionID gets an OPEN position by exchange_position_id
func (s *PositionStore) GetOpenPositionByExchangePositionID(exchangeID, exchangePositionID string) (*TraderPosition, error) {
	if exchangePositionID == "" {
		return nil, nil
	}

	var pos TraderPosition
	err := s.db.Where("exchange_id = ? AND exchange_position_id = ? AND status = ?", exchangeID, exchangePositionID, "OPEN").
		First(&pos).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}

	if pos.EntryQuantity == 0 {
		pos.EntryQuantity = pos.Quantity
	}
	return &pos, nil
}

// CreateOpenPosition creates an open position
func (s *PositionStore) CreateOpenPosition(pos *TraderPosition) error {
	if pos.ExchangePositionID != "" && pos.ExchangeID != "" {
		existingPos, err := s.GetOpenPositionByExchangePositionID(pos.ExchangeID, pos.ExchangePositionID)
		if err != nil {
			return err
		}
		if existingPos != nil {
			return s.UpdatePositionQuantityAndPrice(existingPos.ID, pos.Quantity, pos.EntryPrice, pos.Fee)
		}
		exists, err := s.ExistsWithExchangePositionID(pos.ExchangeID, pos.ExchangePositionID)
		if err != nil {
			return err
		}
		if exists {
			return nil
		}
	}

	if pos.Status == "" {
		pos.Status = "OPEN"
	}
	if pos.Source == "" {
		pos.Source = "system"
	}
	if pos.EntryQuantity == 0 {
		pos.EntryQuantity = pos.Quantity
	}

	err := s.db.Create(pos).Error
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			existingPos, findErr := s.GetOpenPositionByExchangePositionID(pos.ExchangeID, pos.ExchangePositionID)
			if findErr != nil {
				return findErr
			}
			if existingPos != nil {
				return s.UpdatePositionQuantityAndPrice(existingPos.ID, pos.Quantity, pos.EntryPrice, pos.Fee)
			}
			return nil
		}
		return fmt.Errorf("failed to create open position: %w", err)
	}

	return nil
}

// ClosePositionWithAccurateData closes a position with accurate data from exchange
// exitTimeMs is Unix milliseconds UTC
func (s *PositionStore) ClosePositionWithAccurateData(id int64, exitPrice float64, exitOrderID string, exitTimeMs int64, realizedPnL float64, fee float64, closeReason string) error {
	return s.db.Model(&TraderPosition{}).Where("id = ?", id).Updates(map[string]interface{}{
		"exit_price":    exitPrice,
		"exit_order_id": exitOrderID,
		"exit_time":     exitTimeMs,
		"realized_pnl":  realizedPnL,
		"fee":           fee,
		"status":        "CLOSED",
		"close_reason":  closeReason,
		"updated_at":    time.Now().UTC().UnixMilli(),
	}).Error
}
