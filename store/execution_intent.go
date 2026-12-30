package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"nofx/canonical"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const executionIntentMigrationID = "execution_intent_v1"

// Execution intent stages. prepared -> dispatching is the only conditional
// commit; every later stage records what the exchange or the reconciliation
// actually observed. unknown means the send outcome is unproven and must be
// verified before any further action.
const (
	IntentStagePrepared            = "prepared"
	IntentStageDispatching         = "dispatching"
	IntentStageSent                = "sent"
	IntentStageConfirmed           = "confirmed"
	IntentStageFailed              = "failed"
	IntentStageNotSent             = "not_sent"
	IntentStageUnknown             = "unknown"
	IntentStageCancelled           = "cancelled"
	IntentStagePendingVerification = IntentStageUnknown

	// Aliases kept for callers that read the exchange-accepted stage as
	// "accepted" or the filled stage as "filled".
	IntentStageAccepted = IntentStageSent
	IntentStageFilled   = IntentStageConfirmed
)

// Intent causes name which entry produced the action.
const (
	IntentCauseAutoDecision          = "auto_decision"
	IntentCauseWorkbenchClose        = "workbench_close"
	IntentCauseAssistantTrade        = "assistant_trade"
	IntentCauseProtectionReplacement = "protection_replacement"
	IntentCauseRecovery              = "recovery"
)

// Authorization modes. Autonomous intents carry the account epoch; a
// user-confirmed or protection intent carries an independent authorization and
// still has to name the lifecycle revision it was prepared against.
const (
	IntentAuthAutonomous    = "autonomous"
	IntentAuthUserConfirmed = "user_confirmed"
	IntentAuthProtection    = "protection"
)

var (
	// ErrIntentConflict rejects the same (account, action) key with different content.
	ErrIntentConflict = errors.New("execution intent content conflicts with the stored action")
	// ErrIntentNotPrepared reports a conditional commit that did not match a prepared row.
	ErrIntentNotPrepared = errors.New("execution intent is not prepared")
	// ErrIntentInvalidated reports an intent cancelled by a stop or a manual write.
	ErrIntentInvalidated = errors.New("execution intent was invalidated before dispatch")
	// ErrIntentStaleAuthority reports an epoch or lifecycle revision that is no longer current.
	ErrIntentStaleAuthority = errors.New("execution intent authority is stale")
	// ErrIntentPendingVerification reports an unproven send outcome.
	ErrIntentPendingVerification = errors.New("execution intent outcome is pending verification")
	// ErrIntentAlreadyProcessed reports a retry of an intent that already left prepared.
	ErrIntentAlreadyProcessed = errors.New("execution intent was already processed")
	// ErrIntentNotSent reports a send that provably did not reach the exchange.
	ErrIntentNotSent = errors.New("execution intent was not sent")
)

// ExecutionIntent is the single durable record of one trading action. The
// (account_key, action_id) pair is the idempotency key; request_digest is the
// content fingerprint that makes a reused key with different content fail.
type ExecutionIntent struct {
	ID                string  `gorm:"primaryKey;column:id" json:"id"`
	AccountKey        string  `gorm:"column:account_key;not null;uniqueIndex:idx_execution_intent_account_action,priority:1" json:"account_key"`
	ActionID          string  `gorm:"column:action_id;not null;uniqueIndex:idx_execution_intent_account_action,priority:2" json:"action_id"`
	RequestDigest     string  `gorm:"column:request_digest;not null" json:"request_digest"`
	Cause             string  `gorm:"column:cause;not null;default:''" json:"cause"`
	UserID            string  `gorm:"column:user_id;not null;default:''" json:"user_id"`
	TraderID          string  `gorm:"column:trader_id;not null;default:''" json:"trader_id"`
	RunID             int64   `gorm:"column:run_id;not null;default:0" json:"run_id"`
	Epoch             int64   `gorm:"column:epoch;not null;default:0" json:"epoch"`
	StrategyVersion   int64   `gorm:"column:strategy_version;not null;default:0" json:"strategy_version"`
	ModelRevision     string  `gorm:"column:model_revision;not null;default:''" json:"model_revision"`
	Symbol            string  `gorm:"column:symbol;not null;default:''" json:"symbol"`
	Side              string  `gorm:"column:side;not null;default:''" json:"side"`
	Action            string  `gorm:"column:action;not null;default:''" json:"action"`
	LifecycleID       string  `gorm:"column:lifecycle_id;not null;default:''" json:"lifecycle_id"`
	LifecycleRevision int64   `gorm:"column:lifecycle_revision;not null;default:0" json:"lifecycle_revision"`
	AuthorizationMode string  `gorm:"column:authorization_mode;not null;default:''" json:"authorization_mode"`
	RequestedQuantity float64 `gorm:"column:requested_quantity;not null;default:0" json:"requested_quantity"`
	RiskBounded       bool    `gorm:"column:risk_bounded;not null" json:"risk_bounded"`
	RiskReserved      float64 `gorm:"column:risk_reserved;not null;default:0" json:"risk_reserved"`
	ExpectedPosition  string  `gorm:"column:expected_position;not null;default:''" json:"expected_position"`
	Stage             string  `gorm:"column:stage;not null;index" json:"stage"`
	DispatchAttempts  int     `gorm:"column:dispatch_attempts;not null;default:0" json:"dispatch_attempts"`
	ExchangeOrderID   string  `gorm:"column:exchange_order_id;not null;default:''" json:"exchange_order_id"`
	ReceiptReconciled bool    `gorm:"column:receipt_reconciled;not null;default:false" json:"receipt_reconciled"`
	FilledQuantity    float64 `gorm:"column:filled_quantity;not null;default:0" json:"filled_quantity"`
	FillPrice         float64 `gorm:"column:fill_price;not null;default:0" json:"fill_price"`
	FillTradeID       string  `gorm:"column:fill_trade_id;not null;default:''" json:"fill_trade_id"`
	Fee               float64 `gorm:"column:fee;not null;default:0" json:"fee"`
	FeeCurrency       string  `gorm:"column:fee_currency;not null;default:''" json:"fee_currency"`
	RejectionReason   string  `gorm:"column:rejection_reason;not null;default:''" json:"rejection_reason"`
	LastError         string  `gorm:"column:last_error;not null;default:''" json:"last_error"`
	CreatedAt         int64   `gorm:"column:created_at" json:"created_at"`
	UpdatedAt         int64   `gorm:"column:updated_at" json:"updated_at"`
}

func (ExecutionIntent) TableName() string { return "execution_intents" }

// ExecutionIntentDigestInput is the content that makes one action unique.
// Equivalent symbol and side spellings produce the same digest.
type ExecutionIntentDigestInput struct {
	AccountKey        string
	TraderID          string
	Cause             string
	Symbol            string
	Side              string
	Action            string
	LifecycleID       string
	LifecycleRevision int64
	AuthorizationMode string
	Quantity          float64
	RunID             int64
	Epoch             int64
	StrategyVersion   int64
	ModelRevision     string
	ExpectedPosition  string
	RiskBounded       bool
	RiskReserved      float64
}

// ExecutionIntentDigest fingerprints the content of one action. A reused
// action id with a different digest is a conflict, never a silent overwrite.
func ExecutionIntentDigest(in ExecutionIntentDigestInput) string {
	parts := []string{
		strings.TrimSpace(in.AccountKey),
		strings.TrimSpace(in.TraderID),
		strings.TrimSpace(in.Cause),
		canonical.Symbol(in.Symbol),
		canonical.Side(in.Side),
		strings.TrimSpace(in.Action),
		strings.TrimSpace(in.LifecycleID),
		fmt.Sprintf("%d", in.LifecycleRevision),
		strings.TrimSpace(in.AuthorizationMode),
		fmt.Sprintf("%.17g", in.Quantity),
		fmt.Sprintf("%d", in.RunID),
		fmt.Sprintf("%d", in.Epoch),
		fmt.Sprintf("%d", in.StrategyVersion),
		strings.TrimSpace(in.ModelRevision),
		canonicalExpectedPosition(in.ExpectedPosition),
		fmt.Sprintf("%t", in.RiskBounded),
		fmt.Sprintf("%.17g", in.RiskReserved),
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return hex.EncodeToString(sum[:])
}

func canonicalExpectedPosition(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	parts := strings.SplitN(value, "/", 2)
	symbol := canonical.Symbol(parts[0])
	if len(parts) == 1 {
		return symbol
	}
	return symbol + "/" + canonical.Side(parts[1])
}

func intentDigestOf(in *ExecutionIntent) string {
	return ExecutionIntentDigest(ExecutionIntentDigestInput{
		AccountKey: in.AccountKey, TraderID: in.TraderID, Cause: in.Cause,
		Symbol: in.Symbol, Side: in.Side, Action: in.Action,
		LifecycleID: in.LifecycleID, LifecycleRevision: in.LifecycleRevision,
		AuthorizationMode: in.AuthorizationMode, Quantity: in.RequestedQuantity,
		RunID: in.RunID, Epoch: in.Epoch, StrategyVersion: in.StrategyVersion,
		ModelRevision: in.ModelRevision, ExpectedPosition: in.ExpectedPosition,
		RiskBounded: in.RiskBounded, RiskReserved: in.RiskReserved,
	})
}

// Protection replacement stages. The record is created at planned and moved
// forward only; recovery reads the last durable stage before it touches the
// exchange (ticket 31 consumes it).
const (
	ProtectionStagePlanned      = "planned"
	ProtectionStageOldCancelled = "old_cancelled"
	ProtectionStageNewPlaced    = "new_placed"
	ProtectionStageConfirmed    = "confirmed"
	ProtectionStageFailed       = "failed"
)

var protectionStageRank = map[string]int{
	ProtectionStagePlanned:      0,
	ProtectionStageOldCancelled: 1,
	ProtectionStageNewPlaced:    2,
	ProtectionStageConfirmed:    3,
	ProtectionStageFailed:       4,
}

// ErrProtectionStageRegression rejects a stage update that would move a
// replacement backwards or out of its terminal confirmed/failed state.
var ErrProtectionStageRegression = errors.New("protection replacement stage cannot move backwards")

// ProtectionReplacement persists one cancel-old -> place-new transition. The
// intent id ties it to the execution intent family that authorized it.
type ProtectionReplacement struct {
	ID                    string  `gorm:"primaryKey;column:id" json:"id"`
	IntentID              string  `gorm:"column:intent_id;not null;uniqueIndex" json:"intent_id"`
	AccountKey            string  `gorm:"column:account_key;not null;default:''" json:"account_key"`
	TraderID              string  `gorm:"column:trader_id;not null;default:''" json:"trader_id"`
	LifecycleID           string  `gorm:"column:lifecycle_id;not null;default:''" json:"lifecycle_id"`
	LifecycleRevision     int64   `gorm:"column:lifecycle_revision;not null;default:0" json:"lifecycle_revision"`
	Symbol                string  `gorm:"column:symbol;not null;default:''" json:"symbol"`
	Side                  string  `gorm:"column:side;not null;default:''" json:"side"`
	Kind                  string  `gorm:"column:kind;not null;default:''" json:"kind"`
	Stage                 string  `gorm:"column:stage;not null;index" json:"stage"`
	OldOrderIDsJSON       string  `gorm:"column:old_order_ids_json;not null;default:''" json:"old_order_ids_json"`
	CancelledOrderIDsJSON string  `gorm:"column:cancelled_order_ids_json;not null;default:''" json:"cancelled_order_ids_json"`
	NewOrderID            string  `gorm:"column:new_order_id;not null;default:''" json:"new_order_id"`
	EffectiveOrderID      string  `gorm:"column:effective_order_id;not null;default:''" json:"effective_order_id"`
	ConfirmSource         string  `gorm:"column:confirm_source;not null;default:''" json:"confirm_source"`
	OldPrice              float64 `gorm:"column:old_price;not null;default:0" json:"old_price"`
	TargetPrice           float64 `gorm:"column:target_price;not null;default:0" json:"target_price"`
	FailureReason         string  `gorm:"column:failure_reason;not null;default:''" json:"failure_reason"`
	CreatedAt             int64   `gorm:"column:created_at" json:"created_at"`
	UpdatedAt             int64   `gorm:"column:updated_at" json:"updated_at"`
}

func (ProtectionReplacement) TableName() string { return "protection_replacements" }

// ProtectionReplacementUpdate carries only the facts a stage learned.
type ProtectionReplacementUpdate struct {
	OldOrderIDsJSON       string
	CancelledOrderIDsJSON string
	NewOrderID            string
	EffectiveOrderID      string
	ConfirmSource         string
	FailureReason         string
}

func migrateExecutionIntent(tx *gorm.DB) (int64, error) {
	models := []interface{}{&ExecutionIntent{}, &ProtectionReplacement{}}
	created := int64(0)
	for _, model := range models {
		if tx.Migrator().HasTable(model) {
			continue
		}
		if err := tx.Migrator().CreateTable(model); err != nil {
			return created, fmt.Errorf("create %T: %w", model, err)
		}
		created++
	}
	return created, nil
}

func init() {
	RegisterMigration(Migration{ID: executionIntentMigrationID, Run: migrateExecutionIntent})
}

// ExecutionIntentStore reads and writes execution intents.
type ExecutionIntentStore struct {
	db *gorm.DB
}

// ExecutionIntent returns the execution intent store.
func (s *Store) ExecutionIntent() *ExecutionIntentStore {
	return &ExecutionIntentStore{db: s.gdb}
}

// NewExecutionIntentStore builds the store on a caller-owned connection.
func NewExecutionIntentStore(db *gorm.DB) *ExecutionIntentStore {
	return &ExecutionIntentStore{db: db}
}

func normalizeIntent(in *ExecutionIntent) error {
	if in == nil {
		return errors.New("execution intent is nil")
	}
	in.AccountKey = strings.TrimSpace(in.AccountKey)
	in.ActionID = strings.TrimSpace(in.ActionID)
	if in.AccountKey == "" || in.ActionID == "" {
		return errors.New("execution intent needs account_key and action_id")
	}
	in.Symbol = canonical.Symbol(in.Symbol)
	in.Side = canonical.Side(in.Side)
	in.Cause = strings.TrimSpace(in.Cause)
	in.AuthorizationMode = strings.TrimSpace(in.AuthorizationMode)
	in.Action = strings.TrimSpace(in.Action)
	in.LifecycleID = strings.TrimSpace(in.LifecycleID)
	in.RequestDigest = intentDigestOf(in)
	if in.ID == "" {
		in.ID = uuid.NewString()
	}
	if in.Stage == "" {
		in.Stage = IntentStagePrepared
	}
	now := time.Now().UTC().UnixMilli()
	if in.CreatedAt == 0 {
		in.CreatedAt = now
	}
	if in.UpdatedAt == 0 {
		in.UpdatedAt = now
	}
	return nil
}

// Prepare inserts a new intent or returns the stored row for the same key and
// content. A reused key with different content is ErrIntentConflict.
func (s *ExecutionIntentStore) Prepare(in *ExecutionIntent) (*ExecutionIntent, bool, error) {
	if err := normalizeIntent(in); err != nil {
		return nil, false, err
	}
	return s.prepareWithDB(s.db, in)
}

// PrepareTx runs Prepare on the caller's open transaction so the intent and the
// surrounding state transition commit or roll back together.
func (s *ExecutionIntentStore) PrepareTx(tx *gorm.DB, in *ExecutionIntent) (*ExecutionIntent, bool, error) {
	if tx == nil {
		return nil, false, errors.New("PrepareTx requires a non-nil transaction")
	}
	if err := normalizeIntent(in); err != nil {
		return nil, false, err
	}
	return s.prepareWithDB(tx, in)
}

func (s *ExecutionIntentStore) prepareWithDB(db *gorm.DB, in *ExecutionIntent) (*ExecutionIntent, bool, error) {
	existing, err := getByAccountActionWithDB(db, in.AccountKey, in.ActionID)
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		if existing.RequestDigest == in.RequestDigest {
			return existing, false, nil
		}
		return nil, false, fmt.Errorf("%w: action %s on account %s", ErrIntentConflict, in.ActionID, in.AccountKey)
	}
	if err := db.Create(in).Error; err != nil {
		existing, getErr := getByAccountActionWithDB(db, in.AccountKey, in.ActionID)
		if getErr != nil {
			return nil, false, err
		}
		if existing != nil {
			if existing.RequestDigest == in.RequestDigest {
				return existing, false, nil
			}
			return nil, false, fmt.Errorf("%w: action %s on account %s", ErrIntentConflict, in.ActionID, in.AccountKey)
		}
		return nil, false, err
	}
	return in, true, nil
}

// Get reads one intent by id, or nil when it does not exist.
func (s *ExecutionIntentStore) Get(id string) (*ExecutionIntent, error) {
	if id == "" {
		return nil, nil
	}
	var row ExecutionIntent
	err := s.db.Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// GetByAccountAction reads the intent of one idempotency key.
func (s *ExecutionIntentStore) GetByAccountAction(accountKey, actionID string) (*ExecutionIntent, error) {
	return getByAccountActionWithDB(s.db, accountKey, actionID)
}

func getByAccountActionWithDB(db *gorm.DB, accountKey, actionID string) (*ExecutionIntent, error) {
	var row ExecutionIntent
	err := db.Where("account_key = ? AND action_id = ?", strings.TrimSpace(accountKey), strings.TrimSpace(actionID)).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// GetByExchangeOrderID finds the intent an exchange order belongs to, so a
// late fill can be receipted against the request that produced it. Only rows
// that actually reached the exchange are considered.
func (s *ExecutionIntentStore) GetByExchangeOrderID(accountKey, traderID, exchangeOrderID string) (*ExecutionIntent, error) {
	accountKey = strings.TrimSpace(accountKey)
	if accountKey == "" {
		return nil, nil
	}
	var row ExecutionIntent
	err := s.db.Where("account_key = ? AND trader_id = ? AND exchange_order_id = ?",
		accountKey, strings.TrimSpace(traderID), strings.TrimSpace(exchangeOrderID)).
		Where("stage IN ?", []string{IntentStageDispatching, IntentStageSent, IntentStageUnknown, IntentStageConfirmed}).
		Order("created_at DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// CompareAndDispatch performs the only conditional commit. Exactly one caller
// can move a prepared row to dispatching; a stale epoch or lifecycle revision
// never reaches the sender.
func (s *ExecutionIntentStore) CompareAndDispatch(id string, epoch, lifecycleRevision int64) (*ExecutionIntent, error) {
	now := time.Now().UTC().UnixMilli()
	query := s.db.Model(&ExecutionIntent{}).
		Where("id = ? AND stage = ?", id, IntentStagePrepared).
		Where("epoch = ?", epoch).
		Where("lifecycle_id = '' OR lifecycle_revision = ?", lifecycleRevision)
	res := query.Updates(map[string]interface{}{
		"stage":             IntentStageDispatching,
		"dispatch_attempts": gorm.Expr("dispatch_attempts + 1"),
		"updated_at":        now,
	})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected != 1 {
		row, err := s.Get(id)
		if err != nil {
			return nil, err
		}
		if row == nil {
			return nil, ErrIntentNotPrepared
		}
		if row.Epoch != epoch || (row.LifecycleID != "" && row.LifecycleRevision != lifecycleRevision) {
			return nil, fmt.Errorf("%w: intent %s was prepared for epoch %d revision %d, request is epoch %d revision %d",
				ErrIntentStaleAuthority, id, row.Epoch, row.LifecycleRevision, epoch, lifecycleRevision)
		}
		return nil, fmt.Errorf("%w: intent %s is %s", ErrIntentNotPrepared, id, row.Stage)
	}
	return s.Get(id)
}

// InvalidatePrepared cancels every prepared intent of an account, optionally
// narrowed to one symbol. A stop uses the account-wide form.
func (s *ExecutionIntentStore) InvalidatePrepared(accountKey, symbol, reason string) (int64, error) {
	return s.invalidatePrepared(accountKey, symbol, "", reason)
}

// InvalidatePreparedByMode cancels prepared intents of one authorization mode.
// A manual write uses it so it wins over uncommitted autonomous decisions
// without cancelling its own retried intent.
func (s *ExecutionIntentStore) InvalidatePreparedByMode(accountKey, symbol, authorizationMode, reason string) (int64, error) {
	return s.invalidatePrepared(accountKey, symbol, authorizationMode, reason)
}

func (s *ExecutionIntentStore) invalidatePrepared(accountKey, symbol, authorizationMode, reason string) (int64, error) {
	now := time.Now().UTC().UnixMilli()
	query := s.db.Model(&ExecutionIntent{}).
		Where("account_key = ? AND stage = ?", strings.TrimSpace(accountKey), IntentStagePrepared)
	if symbol != "" {
		query = query.Where("symbol = ?", canonical.Symbol(symbol))
	}
	if authorizationMode != "" {
		query = query.Where("authorization_mode = ?", authorizationMode)
	}
	res := query.Updates(map[string]interface{}{
		"stage":            IntentStageCancelled,
		"rejection_reason": reason,
		"updated_at":       now,
	})
	return res.RowsAffected, res.Error
}

func (s *ExecutionIntentStore) markStage(id, stage, exchangeOrderID, reason string) error {
	updates := map[string]interface{}{"stage": stage, "updated_at": time.Now().UTC().UnixMilli()}
	if exchangeOrderID != "" {
		updates["exchange_order_id"] = exchangeOrderID
	}
	if reason != "" {
		updates["last_error"] = reason
	}
	return s.db.Model(&ExecutionIntent{}).Where("id = ?", id).Updates(updates).Error
}

// MarkSent records that the exchange accepted the order.
func (s *ExecutionIntentStore) MarkSent(id, exchangeOrderID string) error {
	return s.markStage(id, IntentStageSent, exchangeOrderID, "")
}

// MarkConfirmed records a confirmed terminal result.
func (s *ExecutionIntentStore) MarkConfirmed(id, exchangeOrderID string) error {
	return s.markStage(id, IntentStageConfirmed, exchangeOrderID, "")
}

// MarkFailed records a definite rejection or failure.
func (s *ExecutionIntentStore) MarkFailed(id, reason string) error {
	return s.markStage(id, IntentStageFailed, "", reason)
}

// MarkNotSent records that nothing reached the exchange.
func (s *ExecutionIntentStore) MarkNotSent(id, reason string) error {
	return s.markStage(id, IntentStageNotSent, "", reason)
}

// MarkPendingVerification records an unproven send outcome. It never resends.
func (s *ExecutionIntentStore) MarkPendingVerification(id, exchangeOrderID, reason string) error {
	return s.markStage(id, IntentStageUnknown, exchangeOrderID, reason)
}

// ReconcileFillOnce records one fill and its fee exactly once. It is the
// compatibility name for the per-fill ledger; a repeated trade id changes
// nothing and a multi-fill order accumulates through ReconcileFillAccumulate.
func (s *ExecutionIntentStore) ReconcileFillOnce(id, orderID, tradeID string, quantity, price, fee float64, currency string, partial bool) (bool, error) {
	return s.ReconcileFillAccumulate(id, orderID, tradeID, quantity, price, fee, currency, partial)
}

// HasPendingConflict reports whether an unproven intent blocks a new action on
// the symbol. A bounded pending intent blocks only its own symbol; an
// unbounded one blocks the whole account (H5a/H5b).
func (s *ExecutionIntentStore) HasPendingConflict(accountKey, symbol string) (bool, string, error) {
	var rows []ExecutionIntent
	if err := s.db.Where("account_key = ? AND stage = ?", strings.TrimSpace(accountKey), IntentStageUnknown).
		Order("updated_at ASC").Find(&rows).Error; err != nil {
		return false, "", err
	}
	target := canonical.Symbol(symbol)
	for _, row := range rows {
		if row.RiskBounded && canonical.Symbol(row.Symbol) != target {
			continue
		}
		reason := fmt.Sprintf("%s %s %s intent %s is pending verification", row.Symbol, row.Side, row.Action, row.ID)
		if !row.RiskBounded {
			reason += " (unbounded exposure)"
		}
		return true, reason, nil
	}
	return false, "", nil
}

// ListByAccount returns the intents of one account, newest first.
func (s *ExecutionIntentStore) ListByAccount(accountKey string) ([]ExecutionIntent, error) {
	var rows []ExecutionIntent
	err := s.db.Where("account_key = ?", strings.TrimSpace(accountKey)).
		Order("created_at DESC, id DESC").Find(&rows).Error
	return rows, err
}

// ListPendingVerification returns the unproven intents of one account.
func (s *ExecutionIntentStore) ListPendingVerification(accountKey string) ([]ExecutionIntent, error) {
	var rows []ExecutionIntent
	err := s.db.Where("account_key = ? AND stage = ?", strings.TrimSpace(accountKey), IntentStageUnknown).
		Order("created_at ASC").Find(&rows).Error
	return rows, err
}

// ProtectionReplacementStore persists protection replacement stages.
type ProtectionReplacementStore struct {
	db *gorm.DB
}

// ProtectionReplacement returns the protection replacement store.
func (s *Store) ProtectionReplacement() *ProtectionReplacementStore {
	return &ProtectionReplacementStore{db: s.gdb}
}

// NewProtectionReplacementStore builds the store on a caller-owned connection.
func NewProtectionReplacementStore(db *gorm.DB) *ProtectionReplacementStore {
	return &ProtectionReplacementStore{db: db}
}

// CreateOrGetProtectionReplacement inserts a replacement or returns the row
// already stored for the same id or intent family.
func (s *ProtectionReplacementStore) CreateOrGetProtectionReplacement(repl *ProtectionReplacement) (*ProtectionReplacement, error) {
	if repl == nil || strings.TrimSpace(repl.ID) == "" {
		return nil, errors.New("protection replacement needs an id")
	}
	if existing, err := s.Get(repl.ID); err != nil {
		return nil, err
	} else if existing != nil {
		return existing, nil
	}
	var byIntent ProtectionReplacement
	err := s.db.Where("intent_id = ?", strings.TrimSpace(repl.IntentID)).First(&byIntent).Error
	if err == nil {
		return &byIntent, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	repl.Symbol = canonical.Symbol(repl.Symbol)
	repl.Side = canonical.Side(repl.Side)
	if repl.Stage == "" {
		repl.Stage = ProtectionStagePlanned
	}
	now := time.Now().UTC().UnixMilli()
	if repl.CreatedAt == 0 {
		repl.CreatedAt = now
	}
	if repl.UpdatedAt == 0 {
		repl.UpdatedAt = now
	}
	if err := s.db.Create(repl).Error; err != nil {
		if existing, getErr := s.Get(repl.ID); getErr == nil && existing != nil {
			return existing, nil
		}
		return nil, err
	}
	return repl, nil
}

// Get reads one replacement by id, or nil when it does not exist.
func (s *ProtectionReplacementStore) Get(id string) (*ProtectionReplacement, error) {
	if id == "" {
		return nil, nil
	}
	var row ProtectionReplacement
	err := s.db.Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// UpdateProtectionReplacementStage moves a replacement forward and records the
// facts the stage learned. A backwards or terminal rewrite is rejected.
func (s *ProtectionReplacementStore) UpdateProtectionReplacementStage(id, stage string, upd ProtectionReplacementUpdate) error {
	row, err := s.Get(id)
	if err != nil {
		return err
	}
	if row == nil {
		return fmt.Errorf("protection replacement %s not found", id)
	}
	if stage != row.Stage {
		if row.Stage == ProtectionStageFailed {
			return fmt.Errorf("%w: %s is already failed", ErrProtectionStageRegression, id)
		}
		if protectionStageRank[stage] < protectionStageRank[row.Stage] {
			return fmt.Errorf("%w: %s cannot move from %s to %s", ErrProtectionStageRegression, id, row.Stage, stage)
		}
	}
	updates := map[string]interface{}{"stage": stage, "updated_at": time.Now().UTC().UnixMilli()}
	if upd.OldOrderIDsJSON != "" {
		updates["old_order_ids_json"] = upd.OldOrderIDsJSON
	}
	if upd.CancelledOrderIDsJSON != "" {
		updates["cancelled_order_ids_json"] = upd.CancelledOrderIDsJSON
	}
	if upd.NewOrderID != "" {
		updates["new_order_id"] = upd.NewOrderID
	}
	if upd.EffectiveOrderID != "" {
		updates["effective_order_id"] = upd.EffectiveOrderID
	}
	if upd.ConfirmSource != "" {
		updates["confirm_source"] = upd.ConfirmSource
	}
	if upd.FailureReason != "" {
		updates["failure_reason"] = upd.FailureReason
	}
	res := s.db.Model(&ProtectionReplacement{}).
		Where("id = ? AND stage = ?", id, row.Stage).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		current, getErr := s.Get(id)
		if getErr != nil {
			return getErr
		}
		if current != nil && (current.Stage == stage || protectionStageRank[current.Stage] >= protectionStageRank[stage]) {
			return nil
		}
		return fmt.Errorf("protection replacement %s changed while updating to %s", id, stage)
	}
	return nil
}

// ListUnfinishedProtectionReplacements returns the non-terminal replacements
// a recovery pass must read back before it touches protection again. Post-cancel
// or unprotected failures stay visible unless explicitly resolved or superseded
// by position_mismatch.
func (s *ProtectionReplacementStore) ListUnfinishedProtectionReplacements(accountKey string) ([]ProtectionReplacement, error) {
	var rows []ProtectionReplacement
	// Mirrors trader/types.ErrPositionUnprotected.Error() without a package cycle.
	err := s.db.Where(
		"account_key = ? AND ("+
			"stage NOT IN ? OR ("+
			"stage = ? AND confirm_source = '' AND ("+
			"cancelled_order_ids_json <> '' OR new_order_id <> '' OR "+
			"LOWER(failure_reason) LIKE ? OR LOWER(failure_reason) LIKE ?"+
			") AND LOWER(failure_reason) NOT LIKE ?"+
			"))",
		strings.TrimSpace(accountKey),
		[]string{ProtectionStageConfirmed, ProtectionStageFailed},
		ProtectionStageFailed,
		"%position is not protected%",
		"%missing_protection_emergency_failed%",
		"%position_mismatch%",
	).Order("created_at ASC").Find(&rows).Error
	return rows, err
}
