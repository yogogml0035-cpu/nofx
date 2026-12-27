package store

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// TraderStore trader storage
type TraderStore struct {
	db *gorm.DB
}

// NewTraderStore creates a new trader store
func NewTraderStore(db *gorm.DB) *TraderStore {
	return &TraderStore{db: db}
}

// Trader trader configuration
type Trader struct {
	ID                  string  `gorm:"primaryKey" json:"id"`
	UserID              string  `gorm:"column:user_id;not null;default:default;index" json:"user_id"`
	Name                string  `gorm:"column:name;not null" json:"name"`
	AIModelID           string  `gorm:"column:ai_model_id;not null" json:"ai_model_id"`
	ExchangeID          string  `gorm:"column:exchange_id;not null" json:"exchange_id"`
	StrategyID          string  `gorm:"column:strategy_id;default:''" json:"strategy_id"`
	InitialBalance      float64 `gorm:"column:initial_balance;not null" json:"initial_balance"`
	ScanIntervalMinutes int     `gorm:"column:scan_interval_minutes;default:3" json:"scan_interval_minutes"`
	// DesiredState is what the user wants; RuntimeStatus is what the runtime is
	// actually doing and Reason carries its code.
	DesiredState  string `gorm:"column:desired_state;not null;default:''" json:"desired_state"`
	RuntimeStatus string `gorm:"column:runtime_status;not null;default:''" json:"runtime_status"`
	Reason        string `gorm:"column:reason;not null;default:''" json:"reason"`
	// RunID is issued once per run batch and never reused. RunStrategyID and
	// RunStrategyVersion name the immutable snapshot that batch adopted; a
	// restore continues them and only an explicit start writes new ones.
	RunID              int64  `gorm:"column:run_id;not null;default:0" json:"run_id"`
	RunStrategyID      string `gorm:"column:run_strategy_id;not null;default:''" json:"run_strategy_id"`
	RunStrategyVersion int64  `gorm:"column:run_strategy_version;not null;default:0" json:"run_strategy_version"`
	// IsRunning is the derived compatibility field: true only while the current
	// run batch is actually running. It is never read from or written to the old
	// column, which stays frozen for the migration only.
	IsRunning bool `gorm:"-" json:"is_running"`
	// 不用 gorm default:true：带 default 的 bool 在 Create/Updates 时会把明确的 false 当零值省略，
	// 让数据库默认值覆盖用户选择的“隐藏/逐仓”。创建方在缺省时显式传 true。
	IsCrossMargin     bool `gorm:"column:is_cross_margin" json:"is_cross_margin"`
	ShowInCompetition bool `gorm:"column:show_in_competition" json:"show_in_competition"`
	// LastStoppedAt / LastStopReason are persisted whenever the runtime is
	// explicitly stopped or removed because its model/exchange became unusable,
	// so a list that only has the DB row cannot show a stale "running" status.
	LastStoppedAt  *time.Time `gorm:"column:last_stopped_at" json:"last_stopped_at,omitempty"`
	LastStopReason string     `gorm:"column:last_stop_reason;default:''" json:"last_stop_reason,omitempty"`
	// LastPromptInputTokens / LastPromptOutputBudget persist the latest real
	// rendered prompt budget observed by the runtime (A4-03). Gates can use the
	// input size as a lower bound after a process restart, when the in-memory
	// AutoTrader counter is gone but the trader row still knows how large the
	// last real prompt was.
	LastPromptInputTokens  int        `gorm:"column:last_prompt_input_tokens;default:0" json:"last_prompt_input_tokens,omitempty"`
	LastPromptOutputBudget int        `gorm:"column:last_prompt_output_budget;default:0" json:"last_prompt_output_budget,omitempty"`
	LastPromptAt           *time.Time `gorm:"column:last_prompt_at" json:"last_prompt_at,omitempty"`
	// LastPromptConfigHash binds the persisted observation to the exact
	// strategy/model/template configuration that produced it. Gates must ignore
	// the tokens when the hash no longer matches the configuration being
	// saved/started, otherwise a stale lower bound would block the user after
	// they shrink the strategy (A5-02).
	LastPromptConfigHash string    `gorm:"column:last_prompt_config_hash;default:''" json:"-"`
	CreatedAt            time.Time `gorm:"column:created_at;autoCreateTime" json:"created_at"`
	UpdatedAt            time.Time `gorm:"column:updated_at;autoUpdateTime" json:"updated_at"`

	// Following fields are deprecated, kept for backward compatibility, new traders should use StrategyID
	BTCETHLeverage       int    `gorm:"column:btc_eth_leverage;default:5" json:"btc_eth_leverage,omitempty"`
	AltcoinLeverage      int    `gorm:"column:altcoin_leverage;default:5" json:"altcoin_leverage,omitempty"`
	TradingSymbols       string `gorm:"column:trading_symbols;default:''" json:"trading_symbols,omitempty"`
	CustomPrompt         string `gorm:"column:custom_prompt;default:''" json:"custom_prompt,omitempty"`
	OverrideBasePrompt   bool   `gorm:"column:override_base_prompt;default:false" json:"override_base_prompt,omitempty"`
	SystemPromptTemplate string `gorm:"column:system_prompt_template;default:default" json:"system_prompt_template,omitempty"`
}

// TableName returns the table name for Trader
func (Trader) TableName() string {
	return "traders"
}

// Desired state: what the user asked for.
const (
	TraderDesiredRunning = "running"
	TraderDesiredStopped = "stopped"
)

// Runtime status: what the runtime is doing. Recovering and restricted keep
// the desire; stopped and failed end the batch.
const (
	TraderRuntimeStopped    = "stopped"
	TraderRuntimeRecovering = "recovering"
	TraderRuntimeRunning    = "running"
	TraderRuntimeRestricted = "restricted"
	TraderRuntimeFailed     = "failed"
)

// Running reports whether the current run batch is actually running. It is the
// only meaning the old column ever had; the API and the web keep it as a
// derived field.
func (t *Trader) Running() bool {
	return t.DesiredState == TraderDesiredRunning && t.RuntimeStatus == TraderRuntimeRunning
}

// BeforeSave keeps the derived field honest and maps a caller that only sets the
// legacy field onto the desire. The old column is never written.
func (t *Trader) BeforeSave(tx *gorm.DB) error {
	if t.DesiredState == "" {
		if t.IsRunning {
			t.DesiredState = TraderDesiredRunning
			if t.RuntimeStatus == "" {
				t.RuntimeStatus = TraderRuntimeRunning
			}
		} else {
			t.DesiredState = TraderDesiredStopped
		}
	}
	if t.RuntimeStatus == "" {
		if t.DesiredState == TraderDesiredRunning {
			t.RuntimeStatus = TraderRuntimeRecovering
		} else {
			t.RuntimeStatus = TraderRuntimeStopped
		}
	}
	t.IsRunning = t.Running()
	return nil
}

// AfterFind derives the compatibility field from the persisted state.
func (t *Trader) AfterFind(tx *gorm.DB) error {
	t.IsRunning = t.Running()
	return nil
}

// TraderFullConfig trader full configuration (includes AI model, exchange and strategy)
type TraderFullConfig struct {
	Trader   *Trader
	AIModel  *AIModel
	Exchange *Exchange
	Strategy *Strategy
}

func (s *TraderStore) initTables() error {
	// For PostgreSQL with existing table, skip AutoMigrate
	if s.db.Dialector.Name() == "postgres" {
		var tableExists int64
		s.db.Raw(`SELECT COUNT(*) FROM information_schema.tables WHERE table_name = 'traders'`).Scan(&tableExists)
		if tableExists > 0 {
			if !s.db.Migrator().HasColumn(&Trader{}, "LastStoppedAt") {
				if err := s.db.Migrator().AddColumn(&Trader{}, "LastStoppedAt"); err != nil {
					return fmt.Errorf("failed to add traders.last_stopped_at: %w", err)
				}
			}
			if !s.db.Migrator().HasColumn(&Trader{}, "LastStopReason") {
				if err := s.db.Migrator().AddColumn(&Trader{}, "LastStopReason"); err != nil {
					return fmt.Errorf("failed to add traders.last_stop_reason: %w", err)
				}
			}
			if !s.db.Migrator().HasColumn(&Trader{}, "LastPromptInputTokens") {
				if err := s.db.Migrator().AddColumn(&Trader{}, "LastPromptInputTokens"); err != nil {
					return fmt.Errorf("failed to add traders.last_prompt_input_tokens: %w", err)
				}
			}
			if !s.db.Migrator().HasColumn(&Trader{}, "LastPromptOutputBudget") {
				if err := s.db.Migrator().AddColumn(&Trader{}, "LastPromptOutputBudget"); err != nil {
					return fmt.Errorf("failed to add traders.last_prompt_output_budget: %w", err)
				}
			}
			if !s.db.Migrator().HasColumn(&Trader{}, "LastPromptAt") {
				if err := s.db.Migrator().AddColumn(&Trader{}, "LastPromptAt"); err != nil {
					return fmt.Errorf("failed to add traders.last_prompt_at: %w", err)
				}
			}
			if !s.db.Migrator().HasColumn(&Trader{}, "LastPromptConfigHash") {
				if err := s.db.Migrator().AddColumn(&Trader{}, "LastPromptConfigHash"); err != nil {
					return fmt.Errorf("failed to add traders.last_prompt_config_hash: %w", err)
				}
			}
			for _, column := range []struct{ field, name string }{
				{"DesiredState", "desired_state"},
				{"RuntimeStatus", "runtime_status"},
				{"Reason", "reason"},
				{"RunID", "run_id"},
				{"RunStrategyID", "run_strategy_id"},
				{"RunStrategyVersion", "run_strategy_version"},
			} {
				if !s.db.Migrator().HasColumn(&Trader{}, column.field) {
					if err := s.db.Migrator().AddColumn(&Trader{}, column.field); err != nil {
						return fmt.Errorf("failed to add traders.%s: %w", column.name, err)
					}
				}
			}
			return nil
		}
	}
	// Use GORM AutoMigrate
	if err := s.db.AutoMigrate(&Trader{}); err != nil {
		return fmt.Errorf("failed to migrate traders table: %w", err)
	}
	return nil
}

// Create creates trader
func (s *TraderStore) Create(trader *Trader) error {
	return s.db.Create(trader).Error
}

// List gets user's trader list
func (s *TraderStore) List(userID string) ([]*Trader, error) {
	var traders []*Trader
	err := s.db.Where("user_id = ?", userID).
		Order("created_at DESC").
		Find(&traders).Error
	if err != nil {
		return nil, err
	}
	return traders, nil
}

// UpdateStatus sets the desire together with the matching runtime status. It is
// the legacy-shaped entry point; the runtime writes MarkStarted or MarkStopped.
func (s *TraderStore) UpdateStatus(userID, id string, isRunning bool) error {
	desired, status := TraderDesiredStopped, TraderRuntimeStopped
	if isRunning {
		desired, status = TraderDesiredRunning, TraderRuntimeRunning
	}
	return s.db.Model(&Trader{}).
		Where("id = ? AND user_id = ?", id, userID).
		Updates(map[string]interface{}{
			"desired_state":  desired,
			"runtime_status": status,
			"reason":         "",
			"updated_at":     time.Now().UTC(),
		}).Error
}

// RecordPromptBudget persists the latest real rendered prompt budget the
// runtime observed for a trader (A4-03). The config hash records which
// strategy/model/template produced the measurement; gates only use the value
// while that hash still matches (A5-02).
func (s *TraderStore) RecordPromptBudget(userID, id string, inputTokens, outputBudget int, configHash string) error {
	if inputTokens <= 0 {
		return nil
	}
	now := time.Now().UTC()
	return s.db.Model(&Trader{}).
		Where("id = ? AND user_id = ?", id, userID).
		Updates(map[string]interface{}{
			"last_prompt_input_tokens":  inputTokens,
			"last_prompt_output_budget": outputBudget,
			"last_prompt_at":            now,
			"last_prompt_config_hash":   configHash,
		}).Error
}

// RunStrategyRef names the immutable snapshot a run batch adopted.
type RunStrategyRef struct {
	ID      string
	Version int64
}

// TraderStopReasonStrategyVersionUnproven is written when a trader that wants
// to run has no adopted version to restore. The latest saved config is never
// used as a stand-in, so the trader stays restricted until an explicit start.
const TraderStopReasonStrategyVersionUnproven = "strategy_version_unproven"

// MarkStarted opens a new run batch that continues the previously adopted
// strategy version. It is the restore path; an explicit start uses
// MarkStartedAdopted.
func (s *TraderStore) MarkStarted(userID, id string) error {
	return s.openRunBatch(userID, id, RunStrategyRef{}, false)
}

// MarkStartedAdopted opens a new run batch on an explicitly adopted strategy
// version. The snapshot must already exist, so a batch never references a
// config that cannot be read back.
func (s *TraderStore) MarkStartedAdopted(userID, id string, adopted RunStrategyRef) error {
	return s.openRunBatch(userID, id, adopted, true)
}

// openRunBatch opens the next monotonic run batch. Every new batch isolates
// the previous one: its active memories are closed (kept as history) so old
// observation points and entry plans do not leak into the new batch.
func (s *TraderStore) openRunBatch(userID, id string, adopted RunStrategyRef, explicit bool) error {
	var row Trader
	if err := s.db.Where("id = ? AND user_id = ?", id, userID).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// Like every other state write, another user's call is a no-op.
			return nil
		}
		return err
	}
	ref := adopted
	if !explicit {
		// A restore continues the batch's own reference. A row that never ran
		// has none and falls back to its saved binding.
		ref = RunStrategyRef{ID: row.RunStrategyID, Version: row.RunStrategyVersion}
		if ref.ID == "" {
			ref.ID = row.StrategyID
		}
	} else if strings.TrimSpace(ref.ID) == "" || ref.Version <= 0 {
		return fmt.Errorf("trader %s: an explicit start needs the adopted strategy version", id)
	}
	// A legacy row that never adopted a version (version 0) keeps the saved
	// binding; the restore gate never lets such a row run.
	if ref.Version > 0 {
		if _, err := NewStrategyStore(s.db).RunSnapshot(row.UserID, ref.ID, ref.Version); err != nil {
			return fmt.Errorf("trader %s: no run snapshot for strategy %s version %d: %w", id, ref.ID, ref.Version, err)
		}
	}
	now := time.Now().UTC()
	if _, err := NewTraderMemoryStore(s.db).CloseActive(row.ID, now.UnixMilli()); err != nil {
		return fmt.Errorf("trader %s: close the previous batch's memories: %w", id, err)
	}
	return s.db.Model(&Trader{}).
		Where("id = ? AND user_id = ?", row.ID, row.UserID).
		Updates(map[string]interface{}{
			"desired_state":        TraderDesiredRunning,
			"runtime_status":       TraderRuntimeRunning,
			"reason":               "",
			"run_id":               gorm.Expr("run_id + 1"),
			"run_strategy_id":      ref.ID,
			"run_strategy_version": ref.Version,
			"last_stopped_at":      nil,
			"last_stop_reason":     "",
			"updated_at":           now,
		}).Error
}

// MarkStopped ends the run batch and records why. It only rewrites a trader that
// is not already stopped, so a reload of a stopped trader cannot overwrite the
// user's real stop reason with an incidental model/exchange event (B3-4).
func (s *TraderStore) MarkStopped(userID, id, reason string) error {
	now := time.Now().UTC()
	return s.db.Model(&Trader{}).
		Where("id = ? AND user_id = ? AND desired_state = ?", id, userID, TraderDesiredRunning).
		Updates(map[string]interface{}{
			"desired_state":    TraderDesiredStopped,
			"runtime_status":   runtimeStatusForStopReason(reason),
			"reason":           reason,
			"last_stopped_at":  now,
			"last_stop_reason": reason,
			"updated_at":       now,
		}).Error
}

// runtimeStatusForStopReason names what a persisted stop reason means for the
// runtime. A capacity limit leaves the batch restricted, a broken binding or a
// crashed run leaves it failed, and a user stop is a clean stop.
func runtimeStatusForStopReason(reason string) string {
	switch {
	case reason == TraderStopReasonManual, reason == TraderStopReasonAgent:
		return TraderRuntimeStopped
	case strings.HasPrefix(reason, TraderStopReasonTokenGate),
		reason == TraderStopReasonModelCapabilityReduced:
		return TraderRuntimeRestricted
	default:
		return TraderRuntimeFailed
	}
}

// MarkRecovering records that a trader which wants to run is being restored.
func (s *TraderStore) MarkRecovering(userID, id string) error {
	return s.setRuntimeStatus(userID, id, TraderRuntimeRecovering, "")
}

// MarkRestricted pauses new risk on a trader that still wants to run and
// records why, so the workspace can show it and recovery can act on it.
func (s *TraderStore) MarkRestricted(userID, id, reason string) error {
	return s.setRuntimeStatus(userID, id, TraderRuntimeRestricted, reason)
}

// setRuntimeStatus changes what the runtime is doing without touching the
// desire: only a trader that wants to run can recover or be restricted.
func (s *TraderStore) setRuntimeStatus(userID, id, status, reason string) error {
	return s.db.Model(&Trader{}).
		Where("id = ? AND user_id = ? AND desired_state = ?", id, userID, TraderDesiredRunning).
		Updates(map[string]interface{}{
			"runtime_status": status,
			"reason":         reason,
			"updated_at":     time.Now().UTC(),
		}).Error
}

// StopReason helpers keep runtime/API/tests from inventing divergent strings.
const (
	TraderStopReasonManual           = "manual_stop"
	TraderStopReasonAgent            = "agent_stop"
	TraderStopReasonModelDisabled    = "model_disabled"
	TraderStopReasonModelDeleted     = "model_deleted"
	TraderStopReasonModelMissing     = "model_missing"
	TraderStopReasonExchangeDisabled = "exchange_disabled"
	TraderStopReasonExchangeMissing  = "exchange_missing"
	TraderStopReasonTokenGate        = "token_gate_blocked"
	TraderStopReasonRuntimeError     = "runtime_error"
	// TraderStopReasonAccountIdentityUnsupported is written when a flagged-running
	// trader's adapter cannot prove its account identity and so can never be
	// granted autonomous execution.
	TraderStopReasonAccountIdentityUnsupported = "account_identity_unsupported"
	// TraderStopReasonModelCapabilityReduced is written when a model capability
	// (window/max output/effort) update would overflow a running trader's
	// rendered prompt and the user chose the explicit force path.
	TraderStopReasonModelCapabilityReduced = "model_capability_reduced"
)

// CountDesiredRunningByAccountKey counts every trader that wants to run whose
// exchange configuration maps to the real account. Restore uses it to refuse
// picking one of several runners on the same account.
func (s *TraderStore) CountDesiredRunningByAccountKey(accountKey string) (int64, error) {
	var count int64
	err := s.db.Raw(`SELECT COUNT(*) FROM traders t
		JOIN exchanges e ON e.id = t.exchange_id AND e.user_id = t.user_id
		WHERE t.desired_state = ? AND e.account_key = ?`, TraderDesiredRunning, accountKey).Scan(&count).Error
	return count, err
}

// Update updates trader configuration
func (s *TraderStore) Update(trader *Trader) error {
	fmt.Printf("📝 TraderStore.Update: ID=%s, Name=%s, AIModelID=%s, StrategyID=%s\n",
		trader.ID, trader.Name, trader.AIModelID, trader.StrategyID)

	updates := map[string]interface{}{
		"name":                   trader.Name,
		"ai_model_id":            trader.AIModelID,
		"exchange_id":            trader.ExchangeID,
		"strategy_id":            trader.StrategyID,
		"is_cross_margin":        trader.IsCrossMargin,
		"show_in_competition":    trader.ShowInCompetition,
		"btc_eth_leverage":       trader.BTCETHLeverage,
		"altcoin_leverage":       trader.AltcoinLeverage,
		"trading_symbols":        trader.TradingSymbols,
		"custom_prompt":          trader.CustomPrompt,
		"override_base_prompt":   trader.OverrideBasePrompt,
		"system_prompt_template": trader.SystemPromptTemplate,
	}

	// Only update these if > 0
	if trader.InitialBalance > 0 {
		updates["initial_balance"] = trader.InitialBalance
	}
	if trader.ScanIntervalMinutes > 0 {
		updates["scan_interval_minutes"] = trader.ScanIntervalMinutes
		fmt.Printf("📊 TraderStore.Update: scan_interval_minutes=%d will be saved\n", trader.ScanIntervalMinutes)
	} else {
		fmt.Printf("⚠️ TraderStore.Update: scan_interval_minutes=%d (<=0, NOT updating)\n", trader.ScanIntervalMinutes)
	}

	return s.db.Model(&Trader{}).
		Where("id = ? AND user_id = ?", trader.ID, trader.UserID).
		Updates(updates).Error
}

// UpdateInitialBalance updates initial balance
func (s *TraderStore) UpdateInitialBalance(userID, id string, newBalance float64) error {
	return s.db.Model(&Trader{}).
		Where("id = ? AND user_id = ?", id, userID).
		Update("initial_balance", newBalance).Error
}

// UpdateCustomPrompt updates custom prompt
func (s *TraderStore) UpdateCustomPrompt(userID, id string, customPrompt string, overrideBase bool) error {
	return s.db.Model(&Trader{}).
		Where("id = ? AND user_id = ?", id, userID).
		Updates(map[string]interface{}{
			"custom_prompt":        customPrompt,
			"override_base_prompt": overrideBase,
		}).Error
}

// Delete deletes trader and associated data
func (s *TraderStore) Delete(userID, id string) error {
	// Delete associated equity snapshots first
	s.db.Where("trader_id = ?", id).Delete(&EquitySnapshot{})

	// Delete the trader
	return s.db.Where("id = ? AND user_id = ?", id, userID).Delete(&Trader{}).Error
}

// GetFullConfig gets trader full configuration
func (s *TraderStore) GetFullConfig(userID, traderID string) (*TraderFullConfig, error) {
	var trader Trader
	err := s.db.Where("id = ? AND user_id = ?", traderID, userID).First(&trader).Error
	if err != nil {
		return nil, err
	}
	return s.loadFullConfig(userID, &trader)
}

// GetFullConfigWithBindings resolves a prospective trader binding without
// persisting it. Update paths use this to run the same token gate as start and
// reject a blocked binding before any row is rewritten.
func (s *TraderStore) GetFullConfigWithBindings(userID, traderID, aiModelID, strategyID, exchangeID string) (*TraderFullConfig, error) {
	var trader Trader
	err := s.db.Where("id = ? AND user_id = ?", traderID, userID).First(&trader).Error
	if err != nil {
		return nil, err
	}
	candidate := trader
	if strings.TrimSpace(aiModelID) != "" {
		candidate.AIModelID = strings.TrimSpace(aiModelID)
	}
	if strings.TrimSpace(strategyID) != "" {
		candidate.StrategyID = strings.TrimSpace(strategyID)
	}
	if strings.TrimSpace(exchangeID) != "" {
		candidate.ExchangeID = strings.TrimSpace(exchangeID)
	}
	return s.loadFullConfig(userID, &candidate)
}

func (s *TraderStore) loadFullConfig(userID string, trader *Trader) (*TraderFullConfig, error) {
	// Get AI model. Exact ids win; a legacy provider slug is accepted only when
	// it resolves to one row (B3-6).
	aiModelPtr, err := NewAIModelStore(s.db).ResolveByIDOrProvider(userID, trader.AIModelID)
	if err != nil {
		return nil, fmt.Errorf("failed to get AI model: %w", err)
	}
	aiModel := *aiModelPtr

	// Get exchange
	var exchange Exchange
	err = s.db.Where("id = ? AND user_id = ?", trader.ExchangeID, userID).First(&exchange).Error
	if err != nil {
		return nil, fmt.Errorf("failed to get exchange: %w", err)
	}

	// Load associated strategy
	var strategy *Strategy
	if trader.StrategyID != "" {
		strategy, _ = s.getStrategyByID(userID, trader.StrategyID)
	}
	if strategy == nil {
		strategy, _ = NewStrategyStore(s.db).GetDefault()
	}

	return &TraderFullConfig{
		Trader:   trader,
		AIModel:  &aiModel,
		Exchange: &exchange,
		Strategy: strategy,
	}, nil
}

// getStrategyByID internal method: gets strategy by ID
func (s *TraderStore) getStrategyByID(userID, strategyID string) (*Strategy, error) {
	var strategy Strategy
	err := s.db.Where("id = ? AND (user_id = ? OR is_default = ?)", strategyID, userID, true).
		First(&strategy).Error
	if err != nil {
		return nil, err
	}
	return &strategy, nil
}

// GetByID gets a trader by ID without requiring userID (for public APIs)
func (s *TraderStore) GetByID(traderID string) (*Trader, error) {
	var trader Trader
	err := s.db.Where("id = ?", traderID).First(&trader).Error
	if err != nil {
		return nil, err
	}
	return &trader, nil
}

// ListAll gets all traders
func (s *TraderStore) ListAll() ([]*Trader, error) {
	var traders []*Trader
	err := s.db.Order("created_at DESC").Find(&traders).Error
	if err != nil {
		return nil, err
	}
	return traders, nil
}

// ListByExchangeID gets traders that use a specific exchange
func (s *TraderStore) ListByExchangeID(userID, exchangeID string) ([]*Trader, error) {
	var traders []*Trader
	err := s.db.Where("user_id = ? AND exchange_id = ?", userID, exchangeID).Find(&traders).Error
	if err != nil {
		return nil, err
	}
	return traders, nil
}

// ListByAIModelID gets traders that use a specific AI model
func (s *TraderStore) ListByAIModelID(userID, aiModelID string) ([]*Trader, error) {
	var traders []*Trader
	err := s.db.Where("user_id = ? AND ai_model_id = ?", userID, aiModelID).Find(&traders).Error
	if err != nil {
		return nil, err
	}
	return traders, nil
}

// ListByStrategyID gets traders bound to a specific strategy.
func (s *TraderStore) ListByStrategyID(userID, strategyID string) ([]*Trader, error) {
	var traders []*Trader
	err := s.db.Where("user_id = ? AND strategy_id = ?", userID, strategyID).Find(&traders).Error
	if err != nil {
		return nil, err
	}
	return traders, nil
}

// UpdateStrategyBinding changes only the saved (pending) binding of one
// trader. The running batch keeps its adopted snapshot until the next explicit
// start, so a copy never switches a running instance.
func (s *TraderStore) UpdateStrategyBinding(userID, traderID, strategyID string) error {
	result := s.db.Model(&Trader{}).
		Where("id = ? AND user_id = ?", traderID, userID).
		Updates(map[string]interface{}{
			"strategy_id": strategyID,
			"updated_at":  time.Now().UTC(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("trader %s not found for user %s", traderID, userID)
	}
	return nil
}
