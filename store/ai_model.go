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
	// APIProtocol is the wire protocol this row speaks (mcp.APIProtocol*). It is
	// explicit per row and never inferred from Provider at runtime; empty means
	// a row that bypassed the write API and has not been backfilled yet.
	APIProtocol string `gorm:"column:api_protocol;not null;default:''" json:"api_protocol"`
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
			if !s.db.Migrator().HasColumn(&AIModel{}, "APIProtocol") {
				if err := s.db.Migrator().AddColumn(&AIModel{}, "APIProtocol"); err != nil {
					return fmt.Errorf("failed to add ai_models.api_protocol: %w", err)
				}
			}
			if err := s.backfillAPIProtocol(); err != nil {
				return err
			}
			return s.backfillReasoningEffort()
		}
	}
	if err := s.db.AutoMigrate(&AIModel{}); err != nil {
		return err
	}
	if err := s.backfillAPIProtocol(); err != nil {
		return err
	}
	return s.backfillReasoningEffort()
}

// backfillAPIProtocol gives rows created before the column existed (or by an
// old binary that omits it) the provider default, once. A row that already
// carries a value is never touched, so a user's protocol switch survives
// restarts. openai rows behind a custom relay are counted first: the default
// sends them to /responses, which the relay may not serve.
// LOWER(provider) matches mcp.DefaultAPIProtocol: Create never lowercased the
// provider, so legacy rows can be mixed case.
func (s *AIModelStore) backfillAPIProtocol() error {
	var openAIRelayRows int64
	if err := s.db.Model(&AIModel{}).
		Where("LOWER(provider) = ? AND custom_api_url <> ''", mcp.ProviderOpenAI).
		Count(&openAIRelayRows).Error; err != nil {
		return err
	}
	if openAIRelayRows > 0 {
		logger.Warnf("⚠️ ai_models.api_protocol backfill: count=%d openai rows with custom_api_url will be set to %s; confirm each relay serves /responses or switch them to %s",
			openAIRelayRows, mcp.APIProtocolOpenAIResponses, mcp.APIProtocolOpenAIChatCompletions)
	}
	return s.db.Exec(`UPDATE ai_models SET api_protocol = CASE
			WHEN LOWER(provider) = ? THEN ?
			WHEN LOWER(provider) = ? THEN ?
			ELSE ?
		END
		WHERE api_protocol IS NULL OR api_protocol = ''`,
		mcp.ProviderOpenAI, mcp.APIProtocolOpenAIResponses,
		mcp.ProviderClaude, mcp.APIProtocolAnthropicMessages,
		mcp.APIProtocolOpenAIChatCompletions).Error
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

// ListByIDs retrieves the visible model rows matching exact ids. Missing ids are
// ignored so a stale trader binding cannot break strategy warnings.
func (s *AIModelStore) ListByIDs(userID string, ids []string) ([]*AIModel, error) {
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return nil, nil
	}
	var models []*AIModel
	if err := s.db.Where("user_id = ? AND id IN ?", userID, unique).Find(&models).Error; err != nil {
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

// GetOwned retrieves a model strictly owned by userID. Unlike Get it never
// falls back to the "default" user, so ownership gates cannot be satisfied by
// another user's row.
func (s *AIModelStore) GetOwned(userID, modelID string) (*AIModel, error) {
	if modelID == "" {
		return nil, fmt.Errorf("model ID cannot be empty")
	}
	var model AIModel
	if err := s.db.Where("user_id = ? AND id = ?", userID, modelID).First(&model).Error; err != nil {
		return nil, err
	}
	return &model, nil
}

// ErrAmbiguousModelProvider means a legacy provider slug matches more than one
// configured model row; callers must ask for the exact id instead of guessing.
var ErrAmbiguousModelProvider = errors.New("model provider slug matches multiple configured models")

// ResolveByIDOrProvider resolves a modern exact model id first, then a legacy
// provider slug when it is unambiguous. Legacy trader rows stored the provider
// slug in ai_model_id; the update path uses this resolver so a strategy-only
// edit is not rejected with "invalid binding" (B3-6).
func (s *AIModelStore) ResolveByIDOrProvider(userID, id string) (*AIModel, error) {
	id = strings.TrimSpace(id)
	model, err := s.Get(userID, id)
	if err == nil {
		return model, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	models, listErr := s.List(userID)
	if listErr != nil {
		return nil, listErr
	}
	matches := make([]*AIModel, 0, 1)
	for _, candidate := range models {
		if candidate == nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(candidate.Provider), id) {
			matches = append(matches, candidate)
		}
	}
	switch len(matches) {
	case 0:
		return nil, err
	case 1:
		logger.Infof("🔗 Resolved legacy model provider slug %q to exact id %q", id, matches[0].ID)
		return matches[0], nil
	default:
		ids := make([]string, 0, len(matches))
		for _, match := range matches {
			ids = append(ids, match.ID)
		}
		return nil, fmt.Errorf("%w: %s; use one of the exact ids: %s", ErrAmbiguousModelProvider, id, strings.Join(ids, ", "))
	}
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
	err := s.db.Where("user_id = ? AND enabled = ?", userID, true).
		Order("updated_at DESC, id ASC").
		Find(&models).Error
	if err != nil {
		return nil, err
	}
	for i := range models {
		if models[i].Usable() {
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
		if models[i].Usable() {
			return &models[i], nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

// Usable is the single model-availability predicate. Every consumer (the
// /api/models usable flag, the NOFXi gate, agent tools, firstEnabledUsable)
// asks this method instead of re-deriving the rule. It reads only this row:
// no cross-user "default" fallback, no protocol guessed from the provider.
func (m *AIModel) Usable() bool {
	if m == nil || !m.Enabled {
		return false
	}
	// Fail closed: a row that never received a valid protocol must not reach a
	// client, where it would be sent with an empty protocol.
	if err := mcp.ValidateAPIProtocol(m.Provider, mcp.APIProtocol(m.APIProtocol)); err != nil {
		return false
	}
	return hasUsableAPIKey(*m)
}

// providerAPIKeyEnvVar maps a provider to the environment variable that may
// supply its API key when the model row stores none. It is the single source
// for both the Usable() predicate and every client built for a turn.
var providerAPIKeyEnvVar = map[string]string{
	"deepseek": "DEEPSEEK_API_KEY",
	"openai":   "OPENAI_API_KEY",
	"claude":   "ANTHROPIC_API_KEY",
	"gemini":   "GEMINI_API_KEY",
	"grok":     "XAI_API_KEY",
	"kimi":     "MOONSHOT_API_KEY",
	"minimax":  "MINIMAX_API_KEY",
	"qwen":     "DASHSCOPE_API_KEY",
}

// ProviderAPIKeyEnvVar returns the environment variable that can supply an API
// key for provider, or "" when the provider has none. Provider is matched
// case-insensitively.
func ProviderAPIKeyEnvVar(provider string) string {
	return providerAPIKeyEnvVar[strings.ToLower(strings.TrimSpace(provider))]
}

func hasUsableAPIKey(model AIModel) bool {
	if strings.TrimSpace(string(model.APIKey)) != "" {
		return true
	}
	envKey := ProviderAPIKeyEnvVar(model.Provider)
	return envKey != "" && strings.TrimSpace(os.Getenv(envKey)) != ""
}

// ModelCapabilityUpdate carries optional model fields: the capability pair and
// the wire protocol. A nil pointer means "keep the stored value" (updates) or
// "use the default" (creates); an explicit zero/negative capability value or
// an invalid protocol is rejected so a bad form can never persist.
type ModelCapabilityUpdate struct {
	ContextWindow   *int
	MaxOutputTokens *int
	APIProtocol     *string
}

// Update updates AI model, creates if not exists
// IMPORTANT: If apiKey is empty string, the existing API key will be preserved (not overwritten)
func (s *AIModelStore) Update(userID, id string, enabled bool, apiKey, customAPIURL, customModelName, reasoningEffort string) error {
	return s.UpdateWithName(userID, id, "", enabled, apiKey, customAPIURL, customModelName, reasoningEffort)
}

func (s *AIModelStore) UpdateWithName(userID, id, name string, enabled bool, apiKey, customAPIURL, customModelName, reasoningEffort string) error {
	return s.UpdateWithNameAndCapability(userID, id, name, enabled, apiKey, customAPIURL, customModelName, reasoningEffort, ModelCapabilityUpdate{})
}

// ResolveUpdateTarget returns the row a write addressed by id would update:
// an exact id match first, then the legacy provider==id fallback. It returns
// (nil, nil) when the same write would create a new row. Callers that gate a
// write (for example the Agent model create-upsert) must use this resolver so
// the target they validate is exactly the row the store will write (A5-01).
func (s *AIModelStore) ResolveUpdateTarget(userID, id string) (*AIModel, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	var existingModel AIModel
	err := s.db.Where("user_id = ? AND id = ?", userID, id).First(&existingModel).Error
	if err == nil {
		return &existingModel, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	// A legacy provider slug that matches several rows is ambiguous: picking one
	// arbitrarily can rewrite the wrong model. Require the exact id instead.
	var candidates []AIModel
	if err := s.db.Where("user_id = ? AND provider = ?", userID, id).Limit(2).Find(&candidates).Error; err != nil {
		return nil, err
	}
	switch len(candidates) {
	case 0:
		return nil, nil
	case 1:
		logger.Warnf("⚠️ Using legacy provider matching to update model: %s -> %s", id, candidates[0].ID)
		return &candidates[0], nil
	default:
		ids := make([]string, 0, len(candidates))
		for _, candidate := range candidates {
			ids = append(ids, candidate.ID)
		}
		return nil, fmt.Errorf("%w: %s; use one of the exact ids: %s", ErrAmbiguousModelProvider, id, strings.Join(ids, ", "))
	}
}

// UpdateWithNameAndCapability updates all model fields in one write. Capability
// values are optional; when at least one is supplied the effective pair is
// validated (0 < max_output <= context_window) before anything is written.
func (s *AIModelStore) UpdateWithNameAndCapability(userID, id, name string, enabled bool, apiKey, customAPIURL, customModelName, reasoningEffort string, capability ModelCapabilityUpdate) error {
	_, err := s.upsertModel(userID, id, "", name, enabled, apiKey, customAPIURL, customModelName, reasoningEffort, capability)
	return err
}

// UpsertWithProvider is UpdateWithNameAndCapability with an explicit provider
// for a newly created row. It resolves and updates an existing row exactly like
// the generic update (exact id, then provider==id); only the create branch uses
// the explicit provider instead of guessing one from the id (A5-03). It returns
// the id of the row that was updated or created.
func (s *AIModelStore) UpsertWithProvider(userID, id, provider, name string, enabled bool, apiKey, customAPIURL, customModelName, reasoningEffort string, capability ModelCapabilityUpdate) (string, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		return "", fmt.Errorf("provider is required")
	}
	return s.upsertModel(userID, id, provider, name, enabled, apiKey, customAPIURL, customModelName, reasoningEffort, capability)
}

func (s *AIModelStore) upsertModel(userID, id, explicitProvider, name string, enabled bool, apiKey, customAPIURL, customModelName, reasoningEffort string, capability ModelCapabilityUpdate) (string, error) {
	// An empty effort preserves the stored value, mirroring how an empty API
	// key preserves the existing secret. New rows get the default level.
	var normalizedEffort string
	if strings.TrimSpace(reasoningEffort) != "" {
		normalized, ok := NormalizeReasoningEffort(reasoningEffort)
		if !ok {
			return "", fmt.Errorf("invalid reasoning_effort %q: expected low, medium, high, xhigh or max", reasoningEffort)
		}
		normalizedEffort = normalized
	}
	// The same contract holds for the protocol: omitted keeps the stored value
	// on an existing row and takes the provider default on a new one. An
	// explicit value is validated against the row's provider before anything
	// is written.
	protocol := ""
	if capability.APIProtocol != nil {
		protocol = strings.TrimSpace(*capability.APIProtocol)
	}
	validateProtocol := func(provider string) error {
		if capability.APIProtocol == nil {
			return nil
		}
		return mcp.ValidateAPIProtocol(provider, mcp.APIProtocol(protocol))
	}

	// Validate capability updates for the create path. Existing rows are
	// validated atomically by applyModelUpdates' conditional UPDATE: a plain
	// pre-read validation would race with a concurrent partial update and turn
	// a retryable conflict into an opaque 500.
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

	// Resolve the write target with the same order the legacy implementation
	// used: exact id first, then provider==id. Both the gate and the write must
	// agree on the target row (A5-01).
	existingModel, err := s.ResolveUpdateTarget(userID, id)
	if err != nil {
		return "", err
	}
	if existingModel != nil {
		// A5-01/F3: an explicit provider is a statement about which row the
		// caller intends to write. A resolved row from another provider must be
		// rejected instead of silently rewriting its credentials/name.
		if explicitProvider != "" && !strings.EqualFold(strings.TrimSpace(existingModel.Provider), explicitProvider) {
			return "", fmt.Errorf("model %q belongs to provider %q, not %q", existingModel.ID, existingModel.Provider, explicitProvider)
		}
		if err := validateProtocol(existingModel.Provider); err != nil {
			return "", err
		}
		if err := s.applyModelUpdates(existingModel, name, enabled, apiKey, customAPIURL, customModelName, normalizedEffort, capability); err != nil {
			return "", err
		}
		return existingModel.ID, nil
	}

	// Create new record
	if err := validateUpdate(nil); err != nil {
		return "", err
	}
	provider := explicitProvider
	if provider == "" {
		provider = id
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
	}
	if err := validateProtocol(provider); err != nil {
		return "", err
	}
	if capability.APIProtocol == nil {
		protocol = string(mcp.DefaultAPIProtocol(provider))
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
		APIProtocol:     protocol,
	}
	if capability.ContextWindow != nil {
		newModel.ContextWindow = *capability.ContextWindow
	}
	if capability.MaxOutputTokens != nil {
		newModel.MaxOutputTokens = *capability.MaxOutputTokens
	}
	if err := s.db.Create(newModel).Error; err != nil {
		return "", err
	}
	return newModelID, nil
}

// ErrModelCapabilityConflict means a concurrent update changed the other half of
// the capability pair between validation and write. The caller should reload
// and retry; no invalid pair was persisted.
var ErrModelCapabilityConflict = errors.New("model capability changed concurrently; reload and retry")

// applyModelUpdates writes the shared field set for an existing row. Capability
// fields are applied with one conditional UPDATE so the read-validate-write
// sequence cannot interleave with another partial update and persist
// max_output > context_window.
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
	if capability.APIProtocol != nil {
		updates["api_protocol"] = strings.TrimSpace(*capability.APIProtocol)
	}

	if capability.ContextWindow == nil && capability.MaxOutputTokens == nil {
		return s.db.Model(&AIModel{}).Where("user_id = ? AND id = ?", existing.UserID, existing.ID).Updates(updates).Error
	}

	return s.db.Transaction(func(tx *gorm.DB) error {
		var result *gorm.DB
		switch {
		case capability.ContextWindow != nil && capability.MaxOutputTokens != nil:
			result = tx.Exec(
				`UPDATE ai_models SET context_window = CAST(? AS BIGINT), max_output_tokens = CAST(? AS BIGINT)
				 WHERE user_id = ? AND id = ? AND CAST(? AS BIGINT) > 0 AND CAST(? AS BIGINT) > 0
				   AND CAST(? AS BIGINT) <= CAST(? AS BIGINT)`,
				*capability.ContextWindow, *capability.MaxOutputTokens,
				existing.UserID, existing.ID,
				*capability.ContextWindow, *capability.MaxOutputTokens,
				*capability.MaxOutputTokens, *capability.ContextWindow,
			)
		case capability.ContextWindow != nil:
			result = tx.Exec(
				`UPDATE ai_models SET context_window = CAST(? AS BIGINT)
				 WHERE user_id = ? AND id = ? AND CAST(? AS BIGINT) > 0
				   AND (CASE WHEN max_output_tokens > 0 THEN max_output_tokens ELSE CAST(? AS BIGINT) END)
				       <= CAST(? AS BIGINT)`,
				*capability.ContextWindow,
				existing.UserID, existing.ID,
				*capability.ContextWindow, DefaultMaxOutputTokens, *capability.ContextWindow,
			)
		default:
			result = tx.Exec(
				`UPDATE ai_models SET max_output_tokens = CAST(? AS BIGINT)
				 WHERE user_id = ? AND id = ? AND CAST(? AS BIGINT) > 0
				   AND CAST(? AS BIGINT) <= (CASE WHEN context_window > 0 THEN context_window ELSE CAST(? AS BIGINT) END)`,
				*capability.MaxOutputTokens,
				existing.UserID, existing.ID,
				*capability.MaxOutputTokens, *capability.MaxOutputTokens, DefaultContextWindow,
			)
		}
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			var current AIModel
			if err := tx.Where("user_id = ? AND id = ?", existing.UserID, existing.ID).First(&current).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					// A concurrent delete removed the row between the read and the
					// conditional UPDATE. Surface a retryable conflict instead of a
					// 500 (A3-08); no invalid pair was persisted.
					return ErrModelCapabilityConflict
				}
				return err
			}
			return ErrModelCapabilityConflict
		}
		if err := tx.Model(&AIModel{}).Where("user_id = ? AND id = ?", existing.UserID, existing.ID).Updates(updates).Error; err != nil {
			return err
		}
		return nil
	})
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
		APIProtocol:     string(mcp.DefaultAPIProtocol(provider)),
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
