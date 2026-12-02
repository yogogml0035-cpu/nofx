package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"nofx/config"
	"nofx/crypto"
	"nofx/logger"
	"nofx/security"
	"nofx/store"

	"github.com/gin-gonic/gin"
)

type ModelConfig struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Provider     string `json:"provider"`
	Enabled      bool   `json:"enabled"`
	APIKey       string `json:"apiKey,omitempty"`
	CustomAPIURL string `json:"customApiUrl,omitempty"`
}

// SafeModelConfig Safe model configuration structure (does not contain sensitive information)
type SafeModelConfig struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Provider        string `json:"provider"`
	Enabled         bool   `json:"enabled"`
	HasAPIKey       bool   `json:"has_api_key"`
	CustomAPIURL    string `json:"customApiUrl"`    // Custom API URL (usually not sensitive)
	CustomModelName string `json:"customModelName"` // Custom model name (not sensitive)
	ReasoningEffort string `json:"reasoningEffort"` // low/medium/high/xhigh/max
	// ContextWindow / MaxOutputTokens are always the effective values: legacy
	// rows without the columns report the global defaults instead of 0.
	ContextWindow   int `json:"contextWindow"`
	MaxOutputTokens int `json:"maxOutputTokens"`
}

// ModelConfigUpdate is a single model's update payload. It is a named type
// (rather than an inline anonymous struct) so the log-sanitizer in utils.go is
// guaranteed to stay in sync with this shape — a mismatch there is what let
// plaintext credentials reach the logs previously.
type ModelConfigUpdate struct {
	Enabled         bool    `json:"enabled"`
	APIKey          string  `json:"api_key"`
	CustomAPIURL    string  `json:"custom_api_url"`
	CustomModelName string  `json:"custom_model_name"`
	ReasoningEffort *string `json:"reasoning_effort,omitempty"`
	// Nil keeps the stored value (create uses the global default); an explicit
	// value is validated as 0 < max_output <= context_window.
	ContextWindow   *int `json:"context_window,omitempty"`
	MaxOutputTokens *int `json:"max_output_tokens,omitempty"`
}

type UpdateModelConfigRequest struct {
	Models map[string]ModelConfigUpdate `json:"models"`
}

// handleGetModelConfigs Get AI model configurations
func (s *Server) handleGetModelConfigs(c *gin.Context) {
	userID := c.GetString("user_id")
	logger.Infof("🔍 Querying AI model configs for user %s", userID)
	models, err := s.store.AIModel().List(userID)
	if err != nil {
		logger.Infof("❌ Failed to get AI model configs: %v", err)
		SafeInternalError(c, "Failed to get AI model configs", err)
		return
	}

	// If no models in database, return default models
	if len(models) == 0 {
		logger.Infof("⚠️ No AI models in database, returning defaults")
		defaultModels := []SafeModelConfig{
			{ID: "deepseek", Name: "DeepSeek AI", Provider: "deepseek", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "qwen", Name: "Qwen AI", Provider: "qwen", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "openai", Name: "OpenAI", Provider: "openai", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "claude", Name: "Claude AI", Provider: "claude", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "gemini", Name: "Gemini AI", Provider: "gemini", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "grok", Name: "Grok AI", Provider: "grok", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "kimi", Name: "Kimi AI", Provider: "kimi", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "minimax", Name: "MiniMax AI", Provider: "minimax", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
		}
		c.JSON(http.StatusOK, defaultModels)
		return
	}

	logger.Infof("✅ Found %d AI model configs", len(models))

	// Convert to safe response structure, remove sensitive information
	safeModels := make([]SafeModelConfig, 0, len(models))
	for _, model := range models {
		if !store.IsVisibleAIModel(model) {
			continue
		}
		capability := model.Capability()
		safeModel := SafeModelConfig{
			ID:              model.ID,
			Name:            model.Name,
			Provider:        model.Provider,
			Enabled:         model.Enabled,
			HasAPIKey:       model.APIKey != "",
			CustomAPIURL:    model.CustomAPIURL,
			CustomModelName: model.CustomModelName,
			ReasoningEffort: model.ReasoningEffort,
			ContextWindow:   capability.ContextWindow,
			MaxOutputTokens: capability.MaxOutputTokens,
		}
		if safeModel.ReasoningEffort == "" {
			safeModel.ReasoningEffort = store.DefaultReasoningEffort
		}

		safeModels = append(safeModels, safeModel)
	}

	if len(safeModels) == 0 {
		logger.Infof("⚠️ No visible AI models in database, returning defaults")
		defaultModels := []SafeModelConfig{
			{ID: "deepseek", Name: "DeepSeek AI", Provider: "deepseek", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "qwen", Name: "Qwen AI", Provider: "qwen", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "openai", Name: "OpenAI", Provider: "openai", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "claude", Name: "Claude AI", Provider: "claude", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "gemini", Name: "Gemini AI", Provider: "gemini", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "grok", Name: "Grok AI", Provider: "grok", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "kimi", Name: "Kimi AI", Provider: "kimi", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
			{ID: "minimax", Name: "MiniMax AI", Provider: "minimax", Enabled: false, HasAPIKey: false, ReasoningEffort: store.DefaultReasoningEffort, ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens},
		}
		c.JSON(http.StatusOK, defaultModels)
		return
	}

	c.JSON(http.StatusOK, safeModels)
}

// handleUpdateModelConfigs Update AI model configurations (supports both encrypted and plain text based on config)
func (s *Server) handleUpdateModelConfigs(c *gin.Context) {
	userID := c.GetString("user_id")
	cfg := config.Get()

	// Read raw request body
	bodyBytes, err := c.GetRawData()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to read request body"})
		return
	}

	var req UpdateModelConfigRequest

	// Check if transport encryption is enabled
	if !cfg.TransportEncryption {
		// Transport encryption disabled, accept plain JSON
		if err := json.Unmarshal(bodyBytes, &req); err != nil {
			logger.Infof("❌ Failed to parse plain JSON request: %v", err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request format"})
			return
		}
		logger.Infof("📝 Received plain text model config (UserID: %s)", userID)
	} else {
		// Transport encryption enabled, require encrypted payload
		var encryptedPayload crypto.EncryptedPayload
		if err := json.Unmarshal(bodyBytes, &encryptedPayload); err != nil {
			logger.Infof("❌ Failed to parse encrypted payload: %v", err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request format, encrypted transmission required"})
			return
		}

		// Verify encrypted data
		if encryptedPayload.WrappedKey == "" {
			logger.Infof("❌ Detected unencrypted request (UserID: %s)", userID)
			c.JSON(http.StatusBadRequest, gin.H{
				"error":   "This endpoint only supports encrypted transmission, please use encrypted client",
				"code":    "ENCRYPTION_REQUIRED",
				"message": "Encrypted transmission is required for security reasons",
			})
			return
		}

		// Decrypt data
		decrypted, err := s.cryptoHandler.cryptoService.DecryptSensitiveData(&encryptedPayload)
		if err != nil {
			logger.Infof("❌ Failed to decrypt model config (UserID: %s): %v", userID, err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to decrypt data"})
			return
		}

		// Parse decrypted data
		if err := json.Unmarshal([]byte(decrypted), &req); err != nil {
			logger.Infof("❌ Failed to parse decrypted data: %v", err)
			c.JSON(http.StatusBadRequest, gin.H{"error": "Failed to parse decrypted data"})
			return
		}
		logger.Infof("🔓 Decrypted model config data (UserID: %s)", userID)
	}

	// Validate the whole payload before writing anything, so one bad model
	// field cannot leave the other models half-updated.
	existingModels, err := s.store.AIModel().List(userID)
	if err != nil {
		SafeInternalError(c, "Load AI model configs", err)
		return
	}
	existingByKey := make(map[string]*store.AIModel, len(existingModels)*2)
	for _, model := range existingModels {
		existingByKey[model.ID] = model
		if _, ok := existingByKey[model.Provider]; !ok {
			existingByKey[model.Provider] = model
		}
	}

	reasoningEfforts := make(map[string]string, len(req.Models))
	for modelID, modelData := range req.Models {
		// SSRF protection: validate custom_api_url before storing
		if modelData.CustomAPIURL != "" {
			cleanURL := strings.TrimSuffix(modelData.CustomAPIURL, "#")
			if err := security.ValidateURL(cleanURL); err != nil {
				logger.Warnf("Invalid custom_api_url for model %s: %v", modelID, err)
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Invalid custom_api_url for model %s: URL must be a valid HTTPS endpoint", modelID)})
				return
			}
		}
		if modelData.ReasoningEffort != nil {
			normalized, ok := store.NormalizeReasoningEffort(*modelData.ReasoningEffort)
			if !ok {
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Invalid reasoning_effort for model %s: expected low, medium, high, xhigh or max", modelID)})
				return
			}
			reasoningEfforts[modelID] = normalized
		}

		// Resolve the effective capability exactly like the runtime does: the
		// payload value wins, otherwise the stored value, otherwise the global
		// default. Validate the effective pair so sending only one field cannot
		// create an impossible model.
		if modelData.ContextWindow != nil || modelData.MaxOutputTokens != nil {
			effectiveContext := store.DefaultContextWindow
			effectiveMaxOutput := store.DefaultMaxOutputTokens
			if existing := existingByKey[modelID]; existing != nil {
				if existing.ContextWindow > 0 {
					effectiveContext = existing.ContextWindow
				}
				if existing.MaxOutputTokens > 0 {
					effectiveMaxOutput = existing.MaxOutputTokens
				}
			}
			if modelData.ContextWindow != nil {
				effectiveContext = *modelData.ContextWindow
			}
			if modelData.MaxOutputTokens != nil {
				effectiveMaxOutput = *modelData.MaxOutputTokens
			}
			if err := store.ValidateModelCapability(effectiveContext, effectiveMaxOutput); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{
					"error": fmt.Sprintf("Invalid model capability for %s: %s", modelID, err),
					"code":  "INVALID_MODEL_CAPABILITY",
					"field": "context_window/max_output_tokens",
				})
				return
			}
		}
	}

	// Update each model's configuration and track traders that need reload
	tradersToReload := make(map[string]bool)
	for modelID, modelData := range req.Models {
		// Find traders using this AI model BEFORE updating
		traders, _ := s.store.Trader().ListByAIModelID(userID, modelID)
		for _, t := range traders {
			tradersToReload[t.ID] = true
		}

		// An omitted effort preserves the stored value; omitted capability
		// fields likewise preserve the stored values.
		if err := s.store.AIModel().UpdateWithNameAndCapability(
			userID, modelID, "", modelData.Enabled, modelData.APIKey,
			modelData.CustomAPIURL, modelData.CustomModelName, reasoningEfforts[modelID],
			store.ModelCapabilityUpdate{
				ContextWindow:   modelData.ContextWindow,
				MaxOutputTokens: modelData.MaxOutputTokens,
			},
		); err != nil {
			SafeInternalError(c, fmt.Sprintf("Update model %s", modelID), err)
			return
		}
	}

	// Remove affected traders from memory BEFORE reloading to pick up new config
	for traderID := range tradersToReload {
		logger.Infof("🔄 Removing trader %s from memory to reload with new AI model config", traderID)
		s.traderManager.RemoveTrader(traderID)
	}

	// Reload all traders for this user to make new config take effect immediately
	err = s.traderManager.LoadUserTradersFromStore(s.store, userID)
	if err != nil {
		logger.Infof("⚠️ Failed to reload user traders into memory: %v", err)
		// Don't return error here since model config was successfully updated to database
	}

	logger.Infof("✓ AI model config updated: %+v", SanitizeModelConfigForLog(req.Models))
	c.JSON(http.StatusOK, gin.H{"message": "Model configuration updated"})
}

// handleGetSupportedModels Get list of AI models supported by the system
func (s *Server) handleGetSupportedModels(c *gin.Context) {
	// Return static list of supported AI models with default versions. The
	// capability defaults come from the same server constants the gates use, so
	// the model editor never needs a second hardcoded 1M/65,536.
	defaults := map[string]interface{}{
		"contextWindow":   store.DefaultContextWindow,
		"maxOutputTokens": store.DefaultMaxOutputTokens,
	}
	supportedModels := []map[string]interface{}{
		{"id": "deepseek", "name": "DeepSeek", "provider": "deepseek", "defaultModel": "deepseek-chat"},
		{"id": "qwen", "name": "Qwen", "provider": "qwen", "defaultModel": "qwen3-max"},
		{"id": "openai", "name": "OpenAI", "provider": "openai", "defaultModel": "gpt-5.1"},
		{"id": "claude", "name": "Claude", "provider": "claude", "defaultModel": "claude-opus-4-6"},
		{"id": "gemini", "name": "Google Gemini", "provider": "gemini", "defaultModel": "gemini-3-pro-preview"},
		{"id": "grok", "name": "Grok (xAI)", "provider": "grok", "defaultModel": "grok-3-latest"},
		{"id": "kimi", "name": "Kimi (Moonshot)", "provider": "kimi", "defaultModel": "moonshot-v1-auto"},
		{"id": "minimax", "name": "MiniMax", "provider": "minimax", "defaultModel": "MiniMax-M2.7"},
	}
	for _, model := range supportedModels {
		for key, value := range defaults {
			model[key] = value
		}
	}

	c.JSON(http.StatusOK, supportedModels)
}
