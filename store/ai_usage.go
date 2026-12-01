package store

import (
	"fmt"
	"time"

	"gorm.io/gorm"
)

// AIUsageRecord 每次实际模型调用的用量与请求留痕（Item #31 / A8）。
// 字段按 provider 真实返回保存：usage 缺失时 UsageSource=unavailable，数字保持 0
// 但 Present=false（不把 0 冒充真实用量）。
type AIUsageRecord struct {
	ID          int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	TraderID    string `gorm:"column:trader_id;not null;index:idx_ai_usage_trader" json:"trader_id"`
	DecisionID  int64  `gorm:"column:decision_id;default:0;index" json:"decision_id"`
	CycleNumber int    `gorm:"column:cycle_number;default:0" json:"cycle_number"`

	// 身份：逻辑 cycle/decision、attempt、模型与网关
	CallID       string `gorm:"column:call_id;default:'';index" json:"call_id"`
	Attempt      int    `gorm:"column:attempt;default:0" json:"attempt"`
	Model        string `gorm:"column:model;default:''" json:"model"`
	Provider     string `gorm:"column:provider;default:''" json:"provider"`
	GatewayURL   string `gorm:"column:gateway_url;default:''" json:"gateway_url"`
	RequestID    string `gorm:"column:request_id;default:''" json:"request_id"`
	FinishReason string `gorm:"column:finish_reason;default:''" json:"finish_reason"`

	// provider 返回的 usage（真实字段与包含关系）
	PromptTokens     int  `gorm:"column:prompt_tokens;default:0" json:"prompt_tokens"`
	CompletionTokens int  `gorm:"column:completion_tokens;default:0" json:"completion_tokens"`
	TotalTokens      int  `gorm:"column:total_tokens;default:0" json:"total_tokens"`
	ReasoningTokens  int  `gorm:"column:reasoning_tokens;default:0" json:"reasoning_tokens"`
	CachedTokens     int  `gorm:"column:cached_tokens;default:0" json:"cached_tokens"`
	UsagePresent     bool `gorm:"column:usage_present;default:false" json:"usage_present"`
	// UsageSource provider / unavailable（历史未保存的用量由 ai_charges 标 estimate / not_recorded）
	UsageSource     string `gorm:"column:usage_source;default:'unavailable'" json:"usage_source"`
	RawUsageSummary string `gorm:"column:raw_usage_summary;default:''" json:"raw_usage_summary"`

	// 请求/响应内容 hash 与时刻
	RequestHash  string    `gorm:"column:request_hash;default:''" json:"request_hash"`
	ResponseHash string    `gorm:"column:response_hash;default:''" json:"response_hash"`
	StartedAt    time.Time `gorm:"column:started_at" json:"started_at"`
	EndedAt      time.Time `gorm:"column:ended_at" json:"ended_at"`
	DurationMs   int64     `gorm:"column:duration_ms;default:0" json:"duration_ms"`
	Result       string    `gorm:"column:result;default:''" json:"result"` // success / error / timeout
	ErrorMessage string    `gorm:"column:error_message;default:''" json:"error_message"`
	CreatedAt    time.Time `json:"created_at"`
}

func (AIUsageRecord) TableName() string { return "ai_usage_records" }

// AIUsageAttempt 是一次实际 HTTP attempt 的独立留痕（Item #31 / A8）：
// 每个重试尝试各有开始/结束、结果、错误、请求/响应 hash、provider request ID 与 usage。
type AIUsageAttempt struct {
	ID               int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	CallID           string    `gorm:"column:call_id;not null;default:'';index" json:"call_id"`
	TraderID         string    `gorm:"column:trader_id;not null;index" json:"trader_id"`
	DecisionID       int64     `gorm:"column:decision_id;default:0;index" json:"decision_id"`
	CycleNumber      int       `gorm:"column:cycle_number;default:0" json:"cycle_number"`
	Attempt          int       `gorm:"column:attempt;default:0" json:"attempt"`
	Model            string    `gorm:"column:model;default:''" json:"model"`
	Provider         string    `gorm:"column:provider;default:''" json:"provider"`
	GatewayURL       string    `gorm:"column:gateway_url;default:''" json:"gateway_url"`
	RequestID        string    `gorm:"column:request_id;default:''" json:"request_id"`
	FinishReason     string    `gorm:"column:finish_reason;default:''" json:"finish_reason"`
	PromptTokens     int       `gorm:"column:prompt_tokens;default:0" json:"prompt_tokens"`
	CompletionTokens int       `gorm:"column:completion_tokens;default:0" json:"completion_tokens"`
	TotalTokens      int       `gorm:"column:total_tokens;default:0" json:"total_tokens"`
	ReasoningTokens  int       `gorm:"column:reasoning_tokens;default:0" json:"reasoning_tokens"`
	CachedTokens     int       `gorm:"column:cached_tokens;default:0" json:"cached_tokens"`
	UsagePresent     bool      `gorm:"column:usage_present;default:false" json:"usage_present"`
	UsageSource      string    `gorm:"column:usage_source;default:'unavailable'" json:"usage_source"`
	RawUsageSummary  string    `gorm:"column:raw_usage_summary;default:''" json:"raw_usage_summary"`
	RequestHash      string    `gorm:"column:request_hash;default:''" json:"request_hash"`
	ResponseHash     string    `gorm:"column:response_hash;default:''" json:"response_hash"`
	StartedAt        time.Time `gorm:"column:started_at" json:"started_at"`
	EndedAt          time.Time `gorm:"column:ended_at" json:"ended_at"`
	DurationMs       int64     `gorm:"column:duration_ms;default:0" json:"duration_ms"`
	Result           string    `gorm:"column:result;default:''" json:"result"`
	ErrorMessage     string    `gorm:"column:error_message;default:''" json:"error_message"`
	CreatedAt        time.Time `json:"created_at"`
}

func (AIUsageAttempt) TableName() string { return "ai_usage_attempts" }

type AIUsageStore struct {
	db *gorm.DB
}

func NewAIUsageStore(db *gorm.DB) *AIUsageStore {
	return &AIUsageStore{db: db}
}

func (s *AIUsageStore) initTables() error {
	if err := s.db.AutoMigrate(&AIUsageRecord{}); err != nil {
		return err
	}
	return s.db.AutoMigrate(&AIUsageAttempt{})
}

// SaveAttempts 一次逻辑调用的每个 attempt 独立持久化（A8）。同 call_id 重放时先清空再写入，
// 保证幂等且不重复计量。
func (s *AIUsageStore) SaveAttempts(attempts []AIUsageAttempt) error {
	if len(attempts) == 0 {
		return nil
	}
	callID := attempts[0].CallID
	if callID != "" {
		if err := s.db.Where("call_id = ?", callID).Delete(&AIUsageAttempt{}).Error; err != nil {
			return fmt.Errorf("failed to clear ai usage attempts: %w", err)
		}
	}
	for i := range attempts {
		if attempts[i].StartedAt.IsZero() {
			attempts[i].StartedAt = time.Now().UTC()
		}
		if attempts[i].EndedAt.IsZero() {
			attempts[i].EndedAt = attempts[i].StartedAt
		}
		if err := s.db.Create(&attempts[i]).Error; err != nil {
			return fmt.Errorf("failed to create ai usage attempt: %w", err)
		}
	}
	return nil
}

// ListAttempts 返回最近的 attempt 留痕，用于核对实际重试链路。
func (s *AIUsageStore) ListAttempts(traderID string, limit int) ([]AIUsageAttempt, error) {
	if limit <= 0 {
		limit = 200
	}
	var attempts []AIUsageAttempt
	if err := s.db.Where("trader_id = ?", traderID).Order("started_at DESC").Limit(limit).Find(&attempts).Error; err != nil {
		return nil, err
	}
	return attempts, nil
}

// Save persists one logical model call.
func (s *AIUsageStore) Save(record *AIUsageRecord) error {
	if record.StartedAt.IsZero() {
		record.StartedAt = time.Now().UTC()
	}
	if record.EndedAt.IsZero() {
		record.EndedAt = record.StartedAt
	}
	if record.ID == 0 {
		if err := s.db.Create(record).Error; err != nil {
			return fmt.Errorf("failed to create ai usage record: %w", err)
		}
		return nil
	}
	return s.db.Save(record).Error
}

// BindDecision 在决策记录保存后把 decision_id 补到本轮 usage 行。
func (s *AIUsageStore) BindDecision(traderID string, decisionID int64, cycle int) error {
	if traderID == "" || decisionID == 0 {
		return nil
	}
	return s.db.Model(&AIUsageRecord{}).
		Where("trader_id = ? AND decision_id = 0", traderID).
		Update("decision_id", decisionID).Error
}

// List returns the most recent usage records for a trader.
func (s *AIUsageStore) List(traderID string, limit int) ([]AIUsageRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	var records []AIUsageRecord
	if err := s.db.Where("trader_id = ?", traderID).Order("started_at DESC").Limit(limit).Find(&records).Error; err != nil {
		return nil, err
	}
	return records, nil
}

// ListAll returns the most recent usage records across traders.
func (s *AIUsageStore) ListAll(limit int) ([]AIUsageRecord, error) {
	if limit <= 0 {
		limit = 50
	}
	var records []AIUsageRecord
	if err := s.db.Order("started_at DESC").Limit(limit).Find(&records).Error; err != nil {
		return nil, err
	}
	return records, nil
}
