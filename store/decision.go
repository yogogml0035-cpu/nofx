package store

import (
	"encoding/json"
	"fmt"
	"nofx/canonical"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
)

const decisionMarketReferenceMigrationID = "decision_market_reference_v1"

func init() {
	RegisterMigration(Migration{ID: decisionMarketReferenceMigrationID, Run: migrateDecisionMarketReference})
}

// migrateDecisionMarketReference adds the per-round market reference audit
// column. Existing rows keep the empty default: a decision rendered before
// this column existed has no provable input and must not be backfilled from
// live data (AC-12).
func migrateDecisionMarketReference(tx *gorm.DB) (int64, error) {
	if !tx.Migrator().HasTable(&DecisionRecordDB{}) {
		return 0, nil
	}
	if tx.Migrator().HasColumn(&DecisionRecordDB{}, "MarketReferenceJSON") {
		return 0, nil
	}
	if err := tx.Migrator().AddColumn(&DecisionRecordDB{}, "MarketReferenceJSON"); err != nil {
		return 0, fmt.Errorf("add decision_records.market_reference_json: %w", err)
	}
	return 0, nil
}

// DecisionStore decision log storage
type DecisionStore struct {
	db *gorm.DB
}

// DecisionRecordDB internal GORM model for decision_records table
type DecisionRecordDB struct {
	ID                  int64     `gorm:"primaryKey;autoIncrement"`
	TraderID            string    `gorm:"column:trader_id;not null;index:idx_decision_records_trader_time"`
	CycleNumber         int       `gorm:"column:cycle_number;not null"`
	Timestamp           time.Time `gorm:"not null;index:idx_decision_records_trader_time,sort:desc;index:idx_decision_records_timestamp,sort:desc"`
	SystemPrompt        string    `gorm:"column:system_prompt;default:''"`
	InputPrompt         string    `gorm:"column:input_prompt;default:''"`
	CoTTrace            string    `gorm:"column:cot_trace;default:''"`
	DecisionJSON        string    `gorm:"column:decision_json;default:''"`
	RawResponse         string    `gorm:"column:raw_response;default:''"`
	CandidateCoins      string    `gorm:"column:candidate_coins;default:''"`
	ExecutionLog        string    `gorm:"column:execution_log;default:''"`
	Decisions           string    `gorm:"column:decisions;default:'[]'"`
	Success             bool      `gorm:"default:false"`
	ErrorMessage        string    `gorm:"column:error_message;default:''"`
	AIRequestDurationMs int64     `gorm:"column:ai_request_duration_ms;default:0"`
	ToolTraceJSON       string    `gorm:"column:tool_trace_json;default:'[]'"`
	HarnessSummaryJSON  string    `gorm:"column:harness_summary_json;default:''"`
	RunID               int64     `gorm:"column:run_id;not null;default:0"`
	// StrategyID / StrategyVersion name the immutable snapshot this decision
	// was rendered from; ModelRevision names the bound model row at call time.
	StrategyID      string `gorm:"column:strategy_id;not null;default:''"`
	StrategyVersion int64  `gorm:"column:strategy_version;not null;default:0"`
	ModelRevision   string `gorm:"column:model_revision;not null;default:''"`
	// MarketReferenceJSON is the frozen copy of the market reference summary
	// this round actually rendered into the model request (AC-11/AC-12).
	MarketReferenceJSON string    `gorm:"column:market_reference_json;default:''" json:"-"`
	CreatedAt           time.Time `json:"created_at"`
}

func (DecisionRecordDB) TableName() string { return "decision_records" }

// ToolTraceEntry captures a single bounded read-only tool invocation within a decision cycle.
type ToolTraceEntry struct {
	ToolCallID    string `json:"tool_call_id"`
	Round         int    `json:"round"`
	ToolName      string `json:"tool_name"`
	Arguments     string `json:"arguments"`
	ResultSummary string `json:"result_summary"`
	Truncated     bool   `json:"truncated,omitempty"`
	DurationMs    int64  `json:"duration_ms"`
	Error         string `json:"error,omitempty"`
	Timestamp     string `json:"timestamp"`
}

// HarnessRunSummary aggregates multi-round bounded decision loop telemetry for a cycle.
type HarnessRunSummary struct {
	Rounds            int    `json:"rounds"`
	ToolCalls         int    `json:"tool_calls"`
	PromptTokens      int    `json:"prompt_tokens"`
	CompletionTokens  int    `json:"completion_tokens"`
	TotalTokens       int    `json:"total_tokens"`
	CachedTokens      int    `json:"cached_tokens"`
	ReasoningTokens   int    `json:"reasoning_tokens"`
	CompactInputChars int    `json:"compact_input_chars"`
	BudgetStopReason  string `json:"budget_stop_reason,omitempty"`
	DurationMs        int64  `json:"duration_ms"`
	DecisionKind      string `json:"decision_kind,omitempty"` // wait | acted | partial_failed | failed
	// TaskID/ConnectionID/CycleKey tie the decision to the durable Harness task
	// and its original model connection (AC-12/AC-15).
	TaskID             string    `json:"task_id,omitempty"`
	ConnectionID       string    `json:"connection_id,omitempty"`
	CycleKey           string    `json:"cycle_key,omitempty"`
	TaskDeadline       time.Time `json:"task_deadline,omitempty"`
	TaskCompletedAt    time.Time `json:"task_completed_at,omitempty"`
	UpstreamAccepts    int       `json:"upstream_accepts,omitempty"`
	OfflineSeq         int64     `json:"offline_seq,omitempty"`
	RepairTaskID       string    `json:"repair_task_id,omitempty"`
	RepairConnectionID string    `json:"repair_connection_id,omitempty"`
	RepairOfflineSeq   int64     `json:"repair_offline_seq,omitempty"`
}

// Request status of the model call that carried a round's market reference.
// A failure before the request is sent is not_sent; a request whose receipt
// could not be confirmed is receipt_unknown; neither counts as a successful
// call (AC-10).
const (
	MarketRequestNotSent        = "not_sent"
	MarketRequestSent           = "sent"
	MarketRequestReceiptUnknown = "receipt_unknown"
)

// MarketReferenceAudit is the immutable record of the market reference input
// of one decision round: what was selected, when it was collected, the safe
// summary text that was actually sent, which items were trimmed, and whether
// the request reached the model. It records what was sent, never whether the
// model adopted it (AC-11/AC-12).
type MarketReferenceAudit struct {
	Selection       []string                            `json:"selection"`
	StrategyVersion int64                               `json:"strategy_version"`
	CollectedAt     time.Time                           `json:"collected_at"`
	SummaryHash     string                              `json:"summary_hash"`
	SummaryText     string                              `json:"summary_text"`
	Items           map[string]MarketReferenceItemState `json:"items"`
	Trimmed         []string                            `json:"trimmed,omitempty"`
	TrimNotes       []string                            `json:"trim_notes,omitempty"`
	Tokens          int                                 `json:"tokens"`
	RequestStatus   string                              `json:"request_status"`
	Receipt         string                              `json:"receipt,omitempty"`
	// ModelRevision/TaskID/ConnectionID/CycleKey/RunID complete the actual
	// input audit of one cycle (AC-12/AC-15). They extend ticket 11's shape
	// instead of adding a second audit record.
	ModelRevision string `json:"model_revision,omitempty"`
	TaskID        string `json:"task_id,omitempty"`
	ConnectionID  string `json:"connection_id,omitempty"`
	CycleKey      string `json:"cycle_key,omitempty"`
	RunID         int64  `json:"run_id,omitempty"`
}

// MarketReferenceItemState is one selected key's availability in the round:
// the assembler status, the source time, the rank of every relevant contract
// in that board, the public failure reason and the trim scope.
type MarketReferenceItemState struct {
	Status string         `json:"status"` // ok | stale | unknown | failed | not_collected
	AsOf   *time.Time     `json:"as_of,omitempty"`
	Source string         `json:"source,omitempty"`
	Ranks  map[string]int `json:"ranks,omitempty"`
	Reason string         `json:"reason,omitempty"`
	Trim   string         `json:"trim,omitempty"`
}

// DecisionRecord decision record (external API struct)
type DecisionRecord struct {
	ID                  int64                 `json:"id"`
	TraderID            string                `json:"trader_id"`
	CycleNumber         int                   `json:"cycle_number"`
	Timestamp           time.Time             `json:"timestamp"`
	SystemPrompt        string                `json:"system_prompt"`
	InputPrompt         string                `json:"input_prompt"`
	CoTTrace            string                `json:"cot_trace"`
	DecisionJSON        string                `json:"decision_json"`
	RawResponse         string                `json:"raw_response"` // Raw AI response for debugging
	CandidateCoins      []string              `json:"candidate_coins"`
	ExecutionLog        []string              `json:"execution_log"`
	Success             bool                  `json:"success"`
	ErrorMessage        string                `json:"error_message"`
	AIRequestDurationMs int64                 `json:"ai_request_duration_ms"`
	ToolTrace           []ToolTraceEntry      `json:"tool_trace,omitempty"`
	HarnessSummary      *HarnessRunSummary    `json:"harness_summary,omitempty"`
	AccountState        AccountSnapshot       `json:"account_state"`
	Positions           []PositionSnapshot    `json:"positions"`
	Decisions           []DecisionAction      `json:"decisions"`
	RunID               int64                 `json:"run_id"`
	StrategyID          string                `json:"strategy_id,omitempty"`
	StrategyVersion     int64                 `json:"strategy_version,omitempty"`
	ModelRevision       string                `json:"model_revision,omitempty"`
	MarketReference     *MarketReferenceAudit `json:"market_reference,omitempty"`
}

// AccountSnapshot account state snapshot
type AccountSnapshot struct {
	TotalBalance          float64 `json:"total_balance"`
	AvailableBalance      float64 `json:"available_balance"`
	TotalUnrealizedProfit float64 `json:"total_unrealized_profit"`
	PositionCount         int     `json:"position_count"`
	MarginUsedPct         float64 `json:"margin_used_pct"`
	InitialBalance        float64 `json:"initial_balance"`
}

// PositionSnapshot position snapshot
type PositionSnapshot struct {
	Symbol           string  `json:"symbol"`
	Side             string  `json:"side"`
	PositionAmt      float64 `json:"position_amt"`
	EntryPrice       float64 `json:"entry_price"`
	MarkPrice        float64 `json:"mark_price"`
	UnrealizedProfit float64 `json:"unrealized_profit"`
	Leverage         float64 `json:"leverage"`
	LiquidationPrice float64 `json:"liquidation_price"`
}

// DecisionAction decision action
type DecisionAction struct {
	Action     string  `json:"action"`
	Symbol     string  `json:"symbol"`
	Quantity   float64 `json:"quantity"`
	Leverage   int     `json:"leverage"`
	Price      float64 `json:"price"`
	StopLoss   float64 `json:"stop_loss,omitempty"`   // Stop loss price
	TakeProfit float64 `json:"take_profit,omitempty"` // Take profit price
	// ClosePercent 分批平仓比例（仅 close_*_partial 动作），用于前端展示
	ClosePercent float64 `json:"close_percent,omitempty"`
	Confidence   int     `json:"confidence,omitempty"` // AI confidence (0-100)
	Reasoning    string  `json:"reasoning,omitempty"`  // Brief reasoning
	// OrderID 交易所订单/成交 ID。大整数在 JSON 里另有十进制字符串（OrderIDString），
	// 前端与外部调用方必须使用字符串以避免 JS 精度丢失（Item #31 / A3）。
	OrderID       int64  `json:"order_id"`
	OrderIDString string `json:"order_id_string,omitempty"`
	// Invalidation 开仓时模型给出的证伪条件原文（Item #31 / A5）。
	Invalidation string `json:"invalidation,omitempty"`
	// StructureTimeframe / StructureClosedAt 开仓引用的已收盘结构周期与收线时间。
	StructureTimeframe string `json:"structure_timeframe,omitempty"`
	StructureClosedAt  string `json:"structure_closed_at,omitempty"`
	// ProtectionResult 结构化保护动作结果：请求值/结果/错误/旧新生效值/确认来源/时间
	// （Item #31 / A4）。下一轮 prompt 从仓位记录读取同一份结果。
	ProtectionResult        string    `json:"protection_result,omitempty"`
	ProtectionStatus        string    `json:"protection_status,omitempty"` // applied / unchanged / rejected / pending
	ProtectionOrderID       string    `json:"protection_order_id,omitempty"`
	ProtectionOldPrice      float64   `json:"protection_old_price,omitempty"`
	ProtectionNewPrice      float64   `json:"protection_new_price,omitempty"`
	ProtectionConfirmSource string    `json:"protection_confirm_source,omitempty"`
	Timestamp               time.Time `json:"timestamp"`
	Success                 bool      `json:"success"`
	Error                   string    `json:"error"`
}

// Statistics statistics information
type Statistics struct {
	TotalCycles         int `json:"total_cycles"`
	SuccessfulCycles    int `json:"successful_cycles"`
	FailedCycles        int `json:"failed_cycles"`
	TotalOpenPositions  int `json:"total_open_positions"`
	TotalClosePositions int `json:"total_close_positions"`
}

// NewDecisionStore creates a new DecisionStore
func NewDecisionStore(db *gorm.DB) *DecisionStore {
	return &DecisionStore{db: db}
}

// initTables initializes AI decision log tables
func (s *DecisionStore) initTables() error {
	// For PostgreSQL with existing table, skip AutoMigrate
	if s.db.Dialector.Name() == "postgres" {
		var tableExists int64
		s.db.Raw(`SELECT COUNT(*) FROM information_schema.tables WHERE table_name = 'decision_records'`).Scan(&tableExists)
		if tableExists > 0 {
			if err := s.db.Exec(`ALTER TABLE decision_records ADD COLUMN IF NOT EXISTS tool_trace_json TEXT DEFAULT '[]'`).Error; err != nil {
				return fmt.Errorf("failed to add decision_records.tool_trace_json column: %w", err)
			}
			if err := s.db.Exec(`ALTER TABLE decision_records ADD COLUMN IF NOT EXISTS harness_summary_json TEXT DEFAULT ''`).Error; err != nil {
				return fmt.Errorf("failed to add decision_records.harness_summary_json column: %w", err)
			}
			if err := s.db.Exec(`ALTER TABLE decision_records ADD COLUMN IF NOT EXISTS run_id BIGINT NOT NULL DEFAULT 0`).Error; err != nil {
				return fmt.Errorf("failed to add decision_records.run_id column: %w", err)
			}
			for _, column := range []struct{ ddl, name string }{
				{"ALTER TABLE decision_records ADD COLUMN IF NOT EXISTS strategy_id TEXT NOT NULL DEFAULT ''", "strategy_id"},
				{"ALTER TABLE decision_records ADD COLUMN IF NOT EXISTS strategy_version BIGINT NOT NULL DEFAULT 0", "strategy_version"},
				{"ALTER TABLE decision_records ADD COLUMN IF NOT EXISTS model_revision TEXT NOT NULL DEFAULT ''", "model_revision"},
			} {
				if err := s.db.Exec(column.ddl).Error; err != nil {
					return fmt.Errorf("failed to add decision_records.%s column: %w", column.name, err)
				}
			}
			return s.migrateDecisionActionIDs()
		}
	}
	if err := s.db.AutoMigrate(&DecisionRecordDB{}); err != nil {
		return err
	}
	return s.migrateDecisionActionIDs()
}

// normalizeDecisionActionIDs 为动作里的大整数订单/成交 ID 生成规范十进制字符串
// （Item #31 / A3，H7）：不改写数字字段（兼容旧调用方），字符串供前端与外部使用，
// 避免 JS 在 >2^53 时丢精度。返回是否有改动。
func normalizeDecisionActionIDs(actions []DecisionAction) bool {
	changed := false
	for i := range actions {
		if actions[i].OrderID > 0 && actions[i].OrderIDString == "" {
			actions[i].OrderIDString = strconv.FormatInt(actions[i].OrderID, 10)
			changed = true
		}
	}
	return changed
}

// migrateDecisionActionIDs 为既有 decision_records 的 actions 补 order_id_string（幂等、增量）。
func (s *DecisionStore) migrateDecisionActionIDs() error {
	var rows []struct {
		ID        int64
		Decisions string
	}
	if err := s.db.Table("decision_records").Select("id, decisions").Scan(&rows).Error; err != nil {
		return fmt.Errorf("failed to query decision records for id migration: %w", err)
	}
	for _, row := range rows {
		var actions []DecisionAction
		if err := json.Unmarshal([]byte(row.Decisions), &actions); err != nil {
			continue
		}
		if !normalizeDecisionActionIDs(actions) {
			continue
		}
		encoded, err := json.Marshal(actions)
		if err != nil {
			continue
		}
		if err := s.db.Table("decision_records").Where("id = ?", row.ID).
			Update("decisions", string(encoded)).Error; err != nil {
			return fmt.Errorf("failed to migrate decision %d action ids: %w", row.ID, err)
		}
	}
	return nil
}

// toRecord converts DB model to API struct
func (db *DecisionRecordDB) toRecord() *DecisionRecord {
	record := &DecisionRecord{
		ID:                  db.ID,
		TraderID:            db.TraderID,
		CycleNumber:         db.CycleNumber,
		Timestamp:           db.Timestamp,
		SystemPrompt:        db.SystemPrompt,
		InputPrompt:         db.InputPrompt,
		CoTTrace:            db.CoTTrace,
		DecisionJSON:        db.DecisionJSON,
		RawResponse:         db.RawResponse,
		Success:             db.Success,
		ErrorMessage:        db.ErrorMessage,
		AIRequestDurationMs: db.AIRequestDurationMs,
		RunID:               db.RunID,
		StrategyID:          db.StrategyID,
		StrategyVersion:     db.StrategyVersion,
		ModelRevision:       db.ModelRevision,
	}
	if db.MarketReferenceJSON != "" {
		var audit MarketReferenceAudit
		if err := json.Unmarshal([]byte(db.MarketReferenceJSON), &audit); err == nil {
			// The stored copy is the historical input; it is returned as written
			// and never re-rendered from live data (AC-12).
			record.MarketReference = &audit
		}
	}
	json.Unmarshal([]byte(db.CandidateCoins), &record.CandidateCoins)
	json.Unmarshal([]byte(db.ExecutionLog), &record.ExecutionLog)
	json.Unmarshal([]byte(db.Decisions), &record.Decisions)
	if db.ToolTraceJSON != "" {
		_ = json.Unmarshal([]byte(db.ToolTraceJSON), &record.ToolTrace)
	}
	if db.HarnessSummaryJSON != "" {
		var summary HarnessRunSummary
		if err := json.Unmarshal([]byte(db.HarnessSummaryJSON), &summary); err == nil {
			record.HarnessSummary = &summary
		}
	}
	// 读取路径同样规范化：旧记录即使尚未迁移，API/页面也能拿到十进制字符串（A3/H7）。
	normalizeDecisionActionIDs(record.Decisions)
	return record
}

// LogDecision logs decision
func (s *DecisionStore) LogDecision(record *DecisionRecord) error {
	if record.Timestamp.IsZero() {
		record.Timestamp = time.Now().UTC()
	} else {
		record.Timestamp = record.Timestamp.UTC()
	}

	// Serialize arrays to JSON
	candidateCoinsJSON, _ := json.Marshal(record.CandidateCoins)
	executionLogJSON, _ := json.Marshal(record.ExecutionLog)
	normalizeDecisionActionIDs(record.Decisions)
	decisionsJSON, _ := json.Marshal(record.Decisions)

	toolTraceJSON := "[]"
	if len(record.ToolTrace) > 0 {
		if b, err := json.Marshal(record.ToolTrace); err == nil {
			toolTraceJSON = string(b)
		}
	}
	harnessSummaryJSON := ""
	if record.HarnessSummary != nil {
		if b, err := json.Marshal(record.HarnessSummary); err == nil {
			harnessSummaryJSON = string(b)
		}
	}
	marketReferenceJSON := ""
	if record.MarketReference != nil {
		if b, err := json.Marshal(record.MarketReference); err == nil {
			marketReferenceJSON = string(b)
		}
	}

	dbRecord := &DecisionRecordDB{
		TraderID:            record.TraderID,
		CycleNumber:         record.CycleNumber,
		Timestamp:           record.Timestamp,
		SystemPrompt:        record.SystemPrompt,
		InputPrompt:         record.InputPrompt,
		CoTTrace:            record.CoTTrace,
		DecisionJSON:        record.DecisionJSON,
		RawResponse:         record.RawResponse,
		CandidateCoins:      string(candidateCoinsJSON),
		ExecutionLog:        string(executionLogJSON),
		Decisions:           string(decisionsJSON),
		Success:             record.Success,
		ErrorMessage:        record.ErrorMessage,
		AIRequestDurationMs: record.AIRequestDurationMs,
		ToolTraceJSON:       toolTraceJSON,
		HarnessSummaryJSON:  harnessSummaryJSON,
		RunID:               record.RunID,
		StrategyID:          record.StrategyID,
		StrategyVersion:     record.StrategyVersion,
		ModelRevision:       record.ModelRevision,
		MarketReferenceJSON: marketReferenceJSON,
	}

	if err := s.db.Create(dbRecord).Error; err != nil {
		return fmt.Errorf("failed to insert decision record: %w", err)
	}
	record.ID = dbRecord.ID
	return nil
}

// GetLatestRecords gets the latest N records for specified trader (sorted by time in ascending order: old to new)
func (s *DecisionStore) GetLatestRecords(traderID string, n int) ([]*DecisionRecord, error) {
	var dbRecords []*DecisionRecordDB
	err := s.db.Where("trader_id = ?", traderID).
		Order("timestamp DESC").
		Limit(n).
		Find(&dbRecords).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query decision records: %w", err)
	}

	records := make([]*DecisionRecord, len(dbRecords))
	for i, db := range dbRecords {
		records[i] = db.toRecord()
	}

	// Reverse array to sort time from old to new
	for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
		records[i], records[j] = records[j], records[i]
	}

	return records, nil
}

// GetLatestRecordsForRun gets the latest N records of one run batch. A new
// batch replays only its own reasoning; the previous batch's records stay in
// the table as history (AC-14).
func (s *DecisionStore) GetLatestRecordsForRun(traderID string, runID int64, n int) ([]*DecisionRecord, error) {
	var dbRecords []*DecisionRecordDB
	err := s.db.Where("trader_id = ? AND run_id = ?", traderID, runID).
		Order("timestamp DESC").
		Limit(n).
		Find(&dbRecords).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query decision records: %w", err)
	}
	records := make([]*DecisionRecord, len(dbRecords))
	for i, db := range dbRecords {
		records[i] = db.toRecord()
	}
	for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
		records[i], records[j] = records[j], records[i]
	}
	return records, nil
}

// GetAllLatestRecords gets the latest N records for all traders
func (s *DecisionStore) GetAllLatestRecords(n int) ([]*DecisionRecord, error) {
	var dbRecords []*DecisionRecordDB
	err := s.db.Order("timestamp DESC").Limit(n).Find(&dbRecords).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query decision records: %w", err)
	}

	records := make([]*DecisionRecord, len(dbRecords))
	for i, db := range dbRecords {
		records[i] = db.toRecord()
	}

	// Reverse array
	for i, j := 0, len(records)-1; i < j; i, j = i+1, j-1 {
		records[i], records[j] = records[j], records[i]
	}

	return records, nil
}

// GetRecordsByDate gets all records for a specified trader on a specified date
func (s *DecisionStore) GetRecordsByDate(traderID string, date time.Time) ([]*DecisionRecord, error) {
	dateStr := date.Format("2006-01-02")

	var dbRecords []*DecisionRecordDB
	err := s.db.Where("trader_id = ? AND DATE(timestamp) = ?", traderID, dateStr).
		Order("timestamp ASC").
		Find(&dbRecords).Error
	if err != nil {
		return nil, fmt.Errorf("failed to query decision records: %w", err)
	}

	records := make([]*DecisionRecord, len(dbRecords))
	for i, db := range dbRecords {
		records[i] = db.toRecord()
	}

	return records, nil
}

// CleanOldRecords cleans old records from N days ago
func (s *DecisionStore) CleanOldRecords(traderID string, days int) (int64, error) {
	cutoffTime := time.Now().AddDate(0, 0, -days)

	result := s.db.Where("trader_id = ? AND timestamp < ?", traderID, cutoffTime).
		Delete(&DecisionRecordDB{})
	if result.Error != nil {
		return 0, fmt.Errorf("failed to clean old records: %w", result.Error)
	}
	return result.RowsAffected, nil
}

// GetStatistics gets statistics information for specified trader
func (s *DecisionStore) GetStatistics(traderID string) (*Statistics, error) {
	stats := &Statistics{}

	var totalCount, successCount int64
	s.db.Model(&DecisionRecordDB{}).Where("trader_id = ?", traderID).Count(&totalCount)
	s.db.Model(&DecisionRecordDB{}).Where("trader_id = ? AND success = ?", traderID, true).Count(&successCount)

	stats.TotalCycles = int(totalCount)
	stats.SuccessfulCycles = int(successCount)
	stats.FailedCycles = stats.TotalCycles - stats.SuccessfulCycles

	// Count from trader_positions table using raw query for cross-table
	s.db.Raw("SELECT COUNT(*) FROM trader_positions WHERE trader_id = ?", traderID).Scan(&stats.TotalOpenPositions)
	s.db.Raw("SELECT COUNT(*) FROM trader_positions WHERE trader_id = ? AND status = 'CLOSED'", traderID).Scan(&stats.TotalClosePositions)

	return stats, nil
}

// GetAllStatistics gets statistics information for all traders
func (s *DecisionStore) GetAllStatistics() (*Statistics, error) {
	stats := &Statistics{}

	var totalCount, successCount int64
	s.db.Model(&DecisionRecordDB{}).Count(&totalCount)
	s.db.Model(&DecisionRecordDB{}).Where("success = ?", true).Count(&successCount)

	stats.TotalCycles = int(totalCount)
	stats.SuccessfulCycles = int(successCount)
	stats.FailedCycles = stats.TotalCycles - stats.SuccessfulCycles

	// Count from trader_positions table
	s.db.Raw("SELECT COUNT(*) FROM trader_positions").Scan(&stats.TotalOpenPositions)
	s.db.Raw("SELECT COUNT(*) FROM trader_positions WHERE status = 'CLOSED'").Scan(&stats.TotalClosePositions)

	return stats, nil
}

// GetLastCycleNumber gets the last cycle number for specified trader
func (s *DecisionStore) GetLastCycleNumber(traderID string) (int, error) {
	var cycleNumber *int
	err := s.db.Model(&DecisionRecordDB{}).
		Where("trader_id = ?", traderID).
		Select("MAX(cycle_number)").
		Scan(&cycleNumber).Error
	if err != nil {
		return 0, err
	}
	if cycleNumber == nil {
		return 0, nil
	}
	return *cycleNumber, nil
}

// FindOpenDecisionContext 找到建立该仓位生命周期的开仓决策记录与依据（Item #31 / A5）。
// 用于：开仓决策保存先于 OrderSync 落库、或历史迁移未回填 entry_reason 时，下一轮仍能读到原依据。
// 源库开仓动作可能没有 reasoning/invalidation 字段（#175 的 1612 字符 CoT 只在 cot_trace）：
// action 字段优先，缺失时回退同一记录的 cot_trace 有界摘要与 decision_json 的 invalidation，
// 再回退到保护止损价；返回的 decision ID 供调用方引用原文。
func (s *DecisionStore) FindOpenDecisionContext(traderID, symbol string, entryMs int64) (decisionID int64, reasoning, invalidation string, ok bool) {
	if entryMs <= 0 {
		return 0, "", "", false
	}
	var rows []*DecisionRecordDB
	err := s.db.Where("trader_id = ? AND timestamp >= ? AND timestamp <= ?",
		traderID, time.UnixMilli(entryMs-60_000).UTC(), time.UnixMilli(entryMs+180_000).UTC()).
		Order("timestamp ASC").Limit(100).Find(&rows).Error
	if err != nil {
		return 0, "", "", false
	}
	for _, row := range rows {
		var actions []DecisionAction
		if err := json.Unmarshal([]byte(row.Decisions), &actions); err != nil {
			continue
		}
		for _, action := range actions {
			if !action.Success {
				continue
			}
			if action.Action != "open_long" && action.Action != "open_short" {
				continue
			}
			if canonical.Symbol(action.Symbol) != canonical.Symbol(symbol) {
				continue
			}
			reason := strings.TrimSpace(action.Reasoning)
			if reason == "" {
				reason = cotExcerptForBackfill(row.CoTTrace, 600)
			}
			inval := strings.TrimSpace(action.Invalidation)
			if inval == "" {
				inval = invalidationFromDecisionJSON(row.DecisionJSON, symbol)
			}
			if inval == "" && action.StopLoss > 0 {
				inval = fmt.Sprintf("price reaches the protective stop at %s",
					strconv.FormatFloat(action.StopLoss, 'f', -1, 64))
			}
			return row.ID, reason, inval, true
		}
	}
	return 0, "", "", false
}
