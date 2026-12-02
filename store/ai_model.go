package store

import (
	"errors"
	"fmt"
	"nofx/crypto"
	"nofx/logger"
	"nofx/mcp"
	"os"
	"strings"
	"time"

	"gorm.io/gorm"
)

// AIModelStore AI model storage
type AIModelStore struct {
	db *gorm.DB
}

// Reasoning effort levels accepted by model providers. The vocabulary is owned
// by the LLM request layer (mcp) so storage, API and the wire format cannot
// drift apart.
const (
	ReasoningEffortLow    = mcp.ReasoningEffortLow
	ReasoningEffortMedium = mcp.ReasoningEffortMedium
	ReasoningEffortHigh   = mcp.ReasoningEffortHigh
	ReasoningEffortXHigh  = mcp.ReasoningEffortXHigh
	ReasoningEffortMax    = mcp.ReasoningEffortMax

	DefaultReasoningEffort = ReasoningEffortLow
)

// NormalizeReasoningEffort validates and canonicalizes a user-supplied effort.
// An empty value means "use the default" so create paths stay terse.
func NormalizeReasoningEffort(value string) (string, bool) {
	if strings.TrimSpace(value) == "" {
		return DefaultReasoningEffort, true
	}
	normalized := mcp.NormalizeReasoningEffort(value)
	if normalized == "" {
		return "", false
	}
	return normalized, true
}

// AIModel AI model configuration
type AIModel struct {
	ID              string                 `gorm:"primaryKey" json:"id"`
	UserID          string                 `gorm:"column:user_id;not null;default:default;index" json:"user_id"`
	Name            string                 `gorm:"not null" json:"name"`
	Provider        string                 `gorm:"not null" json:"provider"`
	Enabled         bool                   `gorm:"default:false" json:"enabled"`
	APIKey          crypto.EncryptedString `gorm:"column:api_key;default:''" json:"apiKey"`
	CustomAPIURL    string                 `gorm:"column:custom_api_url;default:''" json:"customApiUrl"`
	CustomModelName string                 `gorm:"column:custom_model_name;default:''" json:"customModelName"`
	ReasoningEffort string                 `gorm:"column:reasoning_effort;not null;default:low" json:"reasoningEffort"`
	// ContextWindow / MaxOutputTokens are the model's capability. A zero value
	// means "not configured" and resolves to the global defaults through
	// ResolveModelCapability, so rows created before these columns existed keep
	// working without a data rewrite.
	ContextWindow   int       `gorm:"column:context_window;not null;default:1000000" json:"contextWindow"`
	MaxOutputTokens int       `gorm:"column:max_output_tokens;not null;default:65536" json:"maxOutputTokens"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func (AIModel) TableName() string { return "ai_models" }

// NewAIModelStore creates a new AIModelStore
func NewAIModelStore(db *gorm.DB) *AIModelStore {
	return &AIModelStore{db: db}
}

func (s *AIModelStore) initTables() error {
	// For PostgreSQL with existing table, skip AutoMigrate to avoid index
	// conflicts, but still add newly introduced columns explicitly.
	if s.db.Dialector.Name() == "postgres" {
		var tableExists int64
		s.db.Raw(`SELECT COUNT(*) FROM information_schema.tables WHERE table_name = 'ai_models'`).Scan(&tableExists)
		if tableExists > 0 {
			if !s.db.Migrator().HasColumn(&AIModel{}, "ReasoningEffort") {
				if err := s.db.Migrator().AddColumn(&AIModel{}, "ReasoningEffort"); err != nil {
					return fmt.Errorf("failed to add ai_models.reasoning_effort: %w", err)
				}
			}
			if !s.db.Migrator().HasColumn(&AIModel{}, "ContextWindow") {
				if err := s.db.Migrator().AddColumn(&AIModel{}, "ContextWindow"); err != nil {
					return fmt.Errorf("failed to add ai_models.context_window: %w", err)
				}
			}
			if !s.db.Migrator().HasColumn(&AIModel{}, "MaxOutputTokens") {
				if err := s.db.Migrator().AddColumn(&AIModel{}, "MaxOutputTokens"); err != nil {
					return fmt.Errorf("failed to add ai_models.max_output_tokens: %w", err)
				}
			}
			return s.backfillReasoningEffort()
		}
	}
	if err := s.db.AutoMigrate(&AIModel{}); err != nil {
		return err
	}
	return s.backfillReasoningEffort()
}

// backfillReasoningEffort gives legacy rows the same default as new rows. The
// column is NOT NULL with a default, but PostgreSQL deployments created before
// this field existed need the explicit UPDATE.
func (s *AIModelStore) backfillReasoningEffort() error {
	return s.db.Model(&AIModel{}).
		Where("reasoning_effort IS NULL OR reasoning_effort = ''").
		Update("reasoning_effort", DefaultReasoningEffort).Error
}

func (s *AIModelStore) initDefaultData() error {
	// No longer pre-populate AI models - create on demand when user configures
	return nil
}

// List retrieves user's AI model list
func (s *AIModelStore) List(userID string) ([]*AIModel, error) {
	var models []*AIModel
	err := s.db.Where("user_id = ?", userID).Order("id").Find(&models).Error
	if err != nil {
		return nil, err
	}
	return models, nil
}

// ListEnabled retrieves the user's enabled AI models. These are the models a
// trader can actually bind to, so they form the "available model" set used by
// strategy token warnings.
func (s *AIModelStore) ListEnabled(userID string) ([]*AIModel, error) {
	var models []*AIModel
	err := s.db.Where("user_id = ? AND enabled = ?", userID, true).Order("id").Find(&models).Error
	if err != nil {
		return nil, err
	}
	return models, nil
}

// Get retrieves a single AI model
func (s *AIModelStore) Get(userID, modelID string) (*AIModel, error) {
	if modelID == "" {
		return nil, fmt.Errorf("model ID cannot be empty")
	}

	candidates := []string{}
	if userID != "" {
		candidates = append(candidates, userID)
	}
	if userID != "default" {
		candidates = append(candidates, "default")
	}
	if len(candidates) == 0 {
		candidates = append(candidates, "default")
	}

	for _, uid := range candidates {
		var model AIModel
		err := s.db.Where("user_id = ? AND id = ?", uid, modelID).First(&model).Error
		if err == nil {
			return &model, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	return nil, gorm.ErrRecordNotFound
}

// GetByID retrieves an AI model by ID only
func (s *AIModelStore) GetByID(modelID string) (*AIModel, error) {
	if modelID == "" {
		return nil, fmt.Errorf("model ID cannot be empty")
	}

	var model AIModel
	err := s.db.Where("id = ?", modelID).First(&model).Error
	if err != nil {
		return nil, err
	}
	return &model, nil
}

// GetDefault retrieves the default enabled AI model
func (s *AIModelStore) GetDefault(userID string) (*AIModel, error) {
	if userID == "" {
		userID = "default"
	}
	model, err := s.firstEnabledUsable(userID)
	if err == nil {
		return model, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if userID != "default" {
		return s.firstEnabledUsable("default")
	}
	return nil, fmt.Errorf("please configure an available AI model in the system first")
}

func (s *AIModelStore) firstEnabledUsable(userID string) (*AIModel, error) {
	var models []AIModel
	err := s.db.Where("user_id = ? AND enabled = ? AND api_key != ''", userID, true).
		Order("updated_at DESC, id ASC").
		Find(&models).Error
	if err != nil {
		return nil, err
	}
	for i := range models {
		if hasUsableAPIKey(models[i]) {
			return &models[i], nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

// GetAnyEnabled returns the first enabled AI model across all users.
// Used by single-user features (e.g. Telegram bot) that need any working LLM client.
func (s *AIModelStore) GetAnyEnabled() (*AIModel, error) {
	var models []AIModel
	err := s.db.Where("enabled = ?", true).
		Order("updated_at DESC, id ASC").
		Find(&models).Error
	if err != nil {
		return nil, err
	}
	for i := range models {
		if hasUsableAPIKey(models[i]) {
			return &models[i], nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

func hasUsableAPIKey(model AIModel) bool {
	if strings.TrimSpace(string(model.APIKey)) != "" {
		return true
	}
	envKeyByProvider := map[string]string{
		"deepseek": "DEEPSEEK_API_KEY",
		"openai":   "OPENAI_API_KEY",
		"claude":   "ANTHROPIC_API_KEY",
		"gemini":   "GEMINI_API_KEY",
		"grok":     "XAI_API_KEY",
		"kimi":     "MOONSHOT_API_KEY",
		"minimax":  "MINIMAX_API_KEY",
		"qwen":     "DASHSCOPE_API_KEY",
	}
	envKey := envKeyByProvider[strings.ToLower(strings.TrimSpace(model.Provider))]
	return envKey != "" && strings.TrimSpace(os.Getenv(envKey)) != ""
}

// ModelCapabilityUpdate carries optional capability fields. A nil pointer means
// "keep the stored value" (updates) or "use the database default" (creates);
// an explicit zero/negative value is rejected so a bad form can never persist.
type ModelCapabilityUpdate struct {
	ContextWindow   *int
	MaxOutputTokens *int
}

// Update updates AI model, creates if not exists
// IMPORTANT: If apiKey is empty string, the existing API key will be preserved (not overwritten)
func (s *AIModelStore) Update(userID, id string, enabled bool, apiKey, customAPIURL, customModelName, reasoningEffort string) error {
	return s.UpdateWithName(userID, id, "", enabled, apiKey, customAPIURL, customModelName, reasoningEffort)
}

func (s *AIModelStore) UpdateWithName(userID, id, name string, enabled bool, apiKey, customAPIURL, customModelName, reasoningEffort string) error {
	return s.UpdateWithNameAndCapability(userID, id, name, enabled, apiKey, customAPIURL, customModelName, reasoningEffort, ModelCapabilityUpdate{})
}

// UpdateWithNameAndCapability updates all model fields in one write. Capability
// values are optional; when at least one is supplied the effective pair is
// validated (0 < max_output <= context_window) before anything is written.
func (s *AIModelStore) UpdateWithNameAndCapability(userID, id, name string, enabled bool, apiKey, customAPIURL, customModelName, reasoningEffort string, capability ModelCapabilityUpdate) error {
	// An empty effort preserves the stored value, mirroring how an empty API
	// key preserves the existing secret. New rows get the default level.
	var normalizedEffort string
	if strings.TrimSpace(reasoningEffort) != "" {
		normalized, ok := NormalizeReasoningEffort(reasoningEffort)
		if !ok {
			return fmt.Errorf("invalid reasoning_effort %q: expected low, medium, high, xhigh or max", reasoningEffort)
		}
		normalizedEffort = normalized
	}

	// Validate capability updates against the row they will be applied to so a
	// partial update (only one of the two fields) cannot create an impossible
	// pair. No capability field supplied leaves legacy rows untouched.
	validateUpdate := func(existing *AIModel) error {
		if capability.ContextWindow == nil && capability.MaxOutputTokens == nil {
			return nil
		}
		effectiveContext := 0
		if capability.ContextWindow != nil {
			effectiveContext = *capability.ContextWindow
		} else if existing != nil {
			effectiveContext = existing.ContextWindow
		}
		effectiveMaxOutput := 0
		if capability.MaxOutputTokens != nil {
			effectiveMaxOutput = *capability.MaxOutputTokens
		} else if existing != nil {
			effectiveMaxOutput = existing.MaxOutputTokens
		}
		if capability.ContextWindow != nil && *capability.ContextWindow <= 0 {
			return fmt.Errorf("context_window must be greater than 0")
		}
		if capability.MaxOutputTokens != nil && *capability.MaxOutputTokens <= 0 {
			return fmt.Errorf("max_output_tokens must be greater than 0")
		}
		// Unset means "use the global default"; validate the raw pair so a new
		// context cannot silently leave a larger stored max output in place.
		if effectiveContext <= 0 {
			effectiveContext = DefaultContextWindow
		}
		if effectiveMaxOutput <= 0 {
			effectiveMaxOutput = DefaultMaxOutputTokens
		}
		return ValidateModelCapability(effectiveContext, effectiveMaxOutput)
	}

	// Try exact ID match first
	var existingModel AIModel
	err := s.db.Where("user_id = ? AND id = ?", userID, id).First(&existingModel).Error
	if err == nil {
		if err := validateUpdate(&existingModel); err != nil {
			return err
		}
		return s.applyModelUpdates(&existingModel, name, enabled, apiKey, customAPIURL, customModelName, normalizedEffort, capability)
	}

	// Try legacy logic compatibility: use id as provider to search
	provider := id
	err = s.db.Where("user_id = ? AND provider = ?", userID, provider).First(&existingModel).Error
	if err == nil {
		if err := validateUpdate(&existingModel); err != nil {
			return err
		}
		logger.Warnf("⚠️ Using legacy provider matching to update model: %s -> %s", provider, existingModel.ID)
		return s.applyModelUpdates(&existingModel, name, enabled, apiKey, customAPIURL, customModelName, normalizedEffort, capability)
	}

	// Create new record
	if err := validateUpdate(nil); err != nil {
		return err
	}
	if provider == id && (provider == "deepseek" || provider == "qwen") {
		provider = id
	} else {
		parts := strings.Split(id, "_")
		if len(parts) >= 2 {
			provider = parts[len(parts)-1]
		} else {
			provider = id
		}
	}

	// Try to get a sensible default name from an existing model with the same provider.
	var refModel AIModel
	defaultName := ""
	if err := s.db.Where("provider = ?", provider).First(&refModel).Error; err == nil {
		defaultName = refModel.Name
	} else {
		if provider == "deepseek" {
			defaultName = "DeepSeek AI"
		} else if provider == "qwen" {
			defaultName = "Qwen AI"
		} else {
			defaultName = provider + " AI"
		}
	}
	finalName := strings.TrimSpace(name)
	if finalName == "" {
		finalName = strings.TrimSpace(defaultName)
	}

	newModelID := id
	if id == provider {
		newModelID = fmt.Sprintf("%s_%s", userID, provider)
	}

	logger.Infof("✓ Creating new AI model configuration: ID=%s, Provider=%s, Name=%s", newModelID, provider, finalName)
	if normalizedEffort == "" {
		normalizedEffort = DefaultReasoningEffort
	}
	newModel := &AIModel{
		ID:              newModelID,
		UserID:          userID,
		Name:            finalName,
		Provider:        provider,
		Enabled:         enabled,
		APIKey:          crypto.EncryptedString(apiKey),
		CustomAPIURL:    customAPIURL,
		CustomModelName: customModelName,
		ReasoningEffort: normalizedEffort,
	}
	if capability.ContextWindow != nil {
		newModel.ContextWindow = *capability.ContextWindow
	}
	if capability.MaxOutputTokens != nil {
		newModel.MaxOutputTokens = *capability.MaxOutputTokens
	}
	return s.db.Create(newModel).Error
}

// applyModelUpdates writes the shared field set for an existing row. Capability
// pointers are added only when supplied so an update that does not mention the
// capability fields leaves the stored values untouched.
func (s *AIModelStore) applyModelUpdates(existing *AIModel, name string, enabled bool, apiKey, customAPIURL, customModelName, normalizedEffort string, capability ModelCapabilityUpdate) error {
	updates := map[string]interface{}{
		"enabled":           enabled,
		"custom_api_url":    customAPIURL,
		"custom_model_name": customModelName,
		"updated_at":        time.Now().UTC(),
	}
	if normalizedEffort != "" {
		updates["reasoning_effort"] = normalizedEffort
	}
	if strings.TrimSpace(name) != "" {
		updates["name"] = strings.TrimSpace(name)
	}
	if apiKey != "" {
		updates["api_key"] = crypto.EncryptedString(apiKey)
	}
	if capability.ContextWindow != nil {
		updates["context_window"] = *capability.ContextWindow
	}
	if capability.MaxOutputTokens != nil {
		updates["max_output_tokens"] = *capability.MaxOutputTokens
	}
	return s.db.Model(existing).Updates(updates).Error
}

func (s *AIModelStore) Create(userID, id, name, provider string, enabled bool, apiKey, customAPIURL string) error {
	model := &AIModel{
		ID:              id,
		UserID:          userID,
		Name:            name,
		Provider:        provider,
		Enabled:         enabled,
		APIKey:          crypto.EncryptedString(apiKey),
		CustomAPIURL:    customAPIURL,
		ReasoningEffort: DefaultReasoningEffort,
	}
	// Use FirstOrCreate to ignore if already exists
	return s.db.Where("id = ?", id).FirstOrCreate(model).Error
}

// Delete removes a user-owned AI model configuration.
func (s *AIModelStore) Delete(userID, id string) error {
	result := s.db.Where("user_id = ? AND id = ?", userID, id).Delete(&AIModel{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("ai model not found: id=%s, userID=%s", id, userID)
	}
	logger.Infof("🗑️ Deleted AI model: id=%s, userID=%s", id, userID)
	return nil
}
