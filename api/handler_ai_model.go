package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"nofx/config"
	"nofx/crypto"
	"nofx/kernel"
	"nofx/logger"
	"nofx/mcp"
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
	// APIProtocol is the persisted wire protocol. Usable comes from
	// store.AIModel.Usable() so the list and every execution gate share one
	// verdict; an empty protocol on a legacy row fails closed.
	APIProtocol string `json:"api_protocol"`
	Usable      bool   `json:"usable"`
}

// ModelConfigUpdate is a single model's update payload. It is a named type
// (rather than an inline anonymous struct) so the log-sanitizer in utils.go is
// guaranteed to stay in sync with this shape — a mismatch there is what let
// plaintext credentials reach the logs previously.
type ModelConfigUpdate struct {
	// Enabled is optional: nil keeps the stored value for existing rows and
	// defaults to disabled for a new row. A capability-only update must not
	// silently disable the model (and skip the A3-01 shrink gate).
	Enabled         *bool   `json:"enabled,omitempty"`
	APIKey          string  `json:"api_key"`
	CustomAPIURL    string  `json:"custom_api_url"`
	CustomModelName string  `json:"custom_model_name"`
	ReasoningEffort *string `json:"reasoning_effort,omitempty"`
	// Nil keeps the stored value (create uses the global default); an explicit
	// value is validated as 0 < max_output <= context_window.
	ContextWindow   *int `json:"context_window,omitempty"`
	MaxOutputTokens *int `json:"max_output_tokens,omitempty"`
	// Empty means omitted: an existing row keeps its stored protocol and a new
	// row takes the provider default. Any other value is validated against the
	// row's provider before anything is written.
	APIProtocol string `json:"api_protocol,omitempty"`
}

type UpdateModelConfigRequest struct {
	Models map[string]ModelConfigUpdate `json:"models"`
	// Force is the explicit opt-in for A3-01: stop affected running traders
	// (desired_state=stopped, runtime_status=restricted, reason model_capability_reduced) and then apply the
	// capability change. Without it the request is rejected with 409.
	Force bool `json:"force,omitempty"`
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
		c.JSON(http.StatusOK, defaultModelConfigs())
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
			APIProtocol:     model.APIProtocol,
			Usable:          model.Usable(),
		}
		if safeModel.ReasoningEffort == "" {
			safeModel.ReasoningEffort = store.DefaultReasoningEffort
		}

		safeModels = append(safeModels, safeModel)
	}

	if len(safeModels) == 0 {
		logger.Infof("⚠️ No visible AI models in database, returning defaults")
		c.JSON(http.StatusOK, defaultModelConfigs())
		return
	}

	c.JSON(http.StatusOK, safeModels)
}

// defaultModelConfigs is the placeholder list an empty library returns. Each
// entry carries the protocol a new row of that provider would get, and is
// never usable because no credential is configured yet.
func defaultModelConfigs() []SafeModelConfig {
	providers := []struct{ id, name, provider string }{
		{"deepseek", "DeepSeek AI", "deepseek"},
		{"qwen", "Qwen AI", "qwen"},
		{"openai", "OpenAI", "openai"},
		{"claude", "Claude AI", "claude"},
		{"gemini", "Gemini AI", "gemini"},
		{"grok", "Grok AI", "grok"},
		{"kimi", "Kimi AI", "kimi"},
		{"minimax", "MiniMax AI", "minimax"},
	}
	defaults := make([]SafeModelConfig, 0, len(providers))
	for _, entry := range providers {
		defaults = append(defaults, SafeModelConfig{
			ID:              entry.id,
			Name:            entry.name,
			Provider:        entry.provider,
			APIProtocol:     string(mcp.DefaultAPIProtocol(entry.provider)),
			ReasoningEffort: store.DefaultReasoningEffort,
			ContextWindow:   store.DefaultContextWindow,
			MaxOutputTokens: store.DefaultMaxOutputTokens,
		})
	}
	return defaults
}

// newModelProviderFromKey mirrors the provider the store derives for a row
// created under this id (store.AIModelStore.upsertModel): the last
// underscore-separated segment, or the whole id.
func newModelProviderFromKey(id string) string {
	if i := strings.LastIndex(id, "_"); i >= 0 && i+1 < len(id) {
		return strings.ToLower(id[i+1:])
	}
	return strings.ToLower(id)
}

// handleUpdateModelConfigs Update AI model configurations (supports both encrypted and plain text based on config)
func (s *Server) handleUpdateModelConfigs(c *gin.Context) {
	userID := c.GetString("user_id")
	lang := requestLanguage(c)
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
	existingByID := make(map[string]*store.AIModel, len(existingModels))
	modelsByProvider := make(map[string][]*store.AIModel, len(existingModels))
	for _, model := range existingModels {
		existingByID[model.ID] = model
		provider := strings.ToLower(strings.TrimSpace(model.Provider))
		modelsByProvider[provider] = append(modelsByProvider[provider], model)
	}

	// Resolve every payload key to a stable model row. New UI clients send the
	// exact model id; the provider fallback keeps old clients working only when
	// that provider is unambiguous.
	type resolvedModelUpdate struct {
		key      string
		existing *store.AIModel
		data     ModelConfigUpdate
		enabled  bool
		effort   string
	}
	resolvedUpdates := make([]resolvedModelUpdate, 0, len(req.Models))
	for key, modelData := range req.Models {
		key = strings.TrimSpace(key)
		existing := existingByID[key]
		if existing == nil {
			candidates := modelsByProvider[strings.ToLower(key)]
			if len(candidates) > 1 {
				ids := make([]string, 0, len(candidates))
				for _, candidate := range candidates {
					ids = append(ids, candidate.ID)
				}
				c.JSON(http.StatusBadRequest, gin.H{
					"error": fmt.Sprintf("Model key %q matches multiple configured models (%s); send the exact model id", key, strings.Join(ids, ", ")),
					"code":  "AMBIGUOUS_MODEL_PROVIDER",
				})
				return
			}
			if len(candidates) == 1 {
				existing = candidates[0]
			}
		}

		// Validate the wire protocol against the provider this write will
		// actually use before anything is written: one invalid entry must not
		// leave the rest of the batch applied.
		if modelData.APIProtocol != "" {
			provider := ""
			if existing != nil {
				provider = existing.Provider
			} else {
				provider = newModelProviderFromKey(key)
			}
			if err := mcp.ValidateAPIProtocol(provider, mcp.APIProtocol(modelData.APIProtocol)); err != nil {
				logger.Warnf("Invalid api_protocol for model %s: %v", key, err)
				c.JSON(http.StatusBadRequest, gin.H{
					"error": fmt.Sprintf("Invalid api_protocol for model %s: %s", key, err),
					"code":  "INVALID_API_PROTOCOL",
				})
				return
			}
		}

		// SSRF protection: validate custom_api_url before storing
		if modelData.CustomAPIURL != "" {
			cleanURL := strings.TrimSuffix(modelData.CustomAPIURL, "#")
			if err := security.ValidateURL(cleanURL); err != nil {
				logger.Warnf("Invalid custom_api_url for model %s: %v", key, err)
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Invalid custom_api_url for model %s: URL must be a valid HTTPS endpoint", key)})
				return
			}
		}
		if modelData.ReasoningEffort != nil {
			normalized, ok := store.NormalizeReasoningEffort(*modelData.ReasoningEffort)
			if !ok {
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Invalid reasoning_effort for model %s: expected low, medium, high, xhigh or max", key)})
				return
			}
			modelData.ReasoningEffort = &normalized
		}

		// Resolve the effective capability exactly like the runtime does: the
		// payload value wins, otherwise the stored value, otherwise the global
		// default. Validate the effective pair so sending only one field cannot
		// create an impossible model.
		if modelData.ContextWindow != nil || modelData.MaxOutputTokens != nil {
			effectiveContext := store.DefaultContextWindow
			effectiveMaxOutput := store.DefaultMaxOutputTokens
			if existing != nil {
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
					"error": fmt.Sprintf("Invalid model capability for %s: %s", key, err),
					"code":  "INVALID_MODEL_CAPABILITY",
					"field": "context_window/max_output_tokens",
				})
				return
			}
		}
		// Resolve the model's running state: an omitted field preserves the stored
		// value for existing rows; a new row defaults to disabled.
		enabled := false
		if existing != nil {
			enabled = existing.Enabled
		}
		if modelData.Enabled != nil {
			enabled = *modelData.Enabled
		}

		resolvedUpdates = append(resolvedUpdates, resolvedModelUpdate{key: key, existing: existing, data: modelData, enabled: enabled})
	}

	// A3-01: before writing any capability change, check every running trader
	// bound to the affected model with the same rendered-prompt budget the runtime
	// uses. A change that would push a running trader over its new window is
	// rejected unless the caller explicitly forces it; forcing stops the affected
	// traders first so none of them can slide into a silent safe mode.
	// N5: the gate also runs for updates that disable the row; a disable+shrink
	// write must not skip the check solely because the resulting row is disabled.
	var affected []kernel.ModelCapabilityImpact
	for _, update := range resolvedUpdates {
		if update.existing == nil {
			continue
		}
		updated := *update.existing
		changed := false
		if update.data.ContextWindow != nil && *update.data.ContextWindow != update.existing.ContextWindow {
			updated.ContextWindow = *update.data.ContextWindow
			changed = true
		}
		if update.data.MaxOutputTokens != nil && *update.data.MaxOutputTokens != update.existing.MaxOutputTokens {
			updated.MaxOutputTokens = *update.data.MaxOutputTokens
			changed = true
		}
		if update.data.ReasoningEffort != nil {
			normalized := *update.data.ReasoningEffort
			current := update.existing.ReasoningEffort
			if current == "" {
				current = store.DefaultReasoningEffort
			}
			if normalized != current {
				updated.ReasoningEffort = normalized
				changed = true
			}
		}
		if !changed {
			continue
		}
		oldCapability := update.existing.Capability()
		newCapability := updated.Capability()
		oldEffort := update.existing.ReasoningEffort
		if oldEffort == "" {
			oldEffort = store.DefaultReasoningEffort
		}
		newEffort := updated.ReasoningEffort
		if newEffort == "" {
			newEffort = store.DefaultReasoningEffort
		}
		if oldCapability.ContextWindow == newCapability.ContextWindow &&
			oldCapability.MaxOutputTokens == newCapability.MaxOutputTokens &&
			oldEffort == newEffort {
			continue
		}
		impacts, checkErr := kernel.CheckModelCapabilityChange(s.store, userID, update.existing, &updated, func(traderID string) (int, string) {
			if instance, err := s.traderManager.GetTrader(traderID); err == nil {
				return instance.LastPromptObservation()
			}
			return 0, ""
		})
		if checkErr != nil {
			SafeInternalError(c, "Check running traders for model capability change", checkErr)
			return
		}
		affected = append(affected, impacts...)
	}
	if len(affected) > 0 && !req.Force {
		modelName := ""
		if len(affected) > 0 {
			modelName = affected[0].ModelName
		}
		c.JSON(http.StatusConflict, gin.H{
			"error":            kernel.ModelCapabilityImpactMessage(lang, modelName, affected),
			"code":             kernel.CodeModelCapabilityAffectsRunningTraders,
			"model_id":         affected[0].ModelID,
			"model_name":       modelName,
			"affected_traders": affected,
			"retry_with_force": true,
		})
		return
	}
	if len(affected) > 0 && req.Force {
		stopped := make(map[string]bool, len(affected))
		for _, impact := range affected {
			if stopped[impact.TraderID] {
				continue
			}
			if markErr := s.store.Trader().MarkStopped(userID, impact.TraderID, store.TraderStopReasonModelCapabilityReduced); markErr != nil {
				writeForcedStopFailure(c, lang, http.StatusInternalServerError, kernel.CodeModelStopFailed, markErr, affected, len(stopped))
				return
			}
			// Signal the loop and remove it without waiting for in-flight
			// exchange calls; the DB stopped state above is authoritative
			// (A4-04/P3-2: the force response must not block on network timeouts).
			if detached := s.traderManager.DetachTrader(impact.TraderID); detached != nil {
				// AC-16: a forced stop only takes the decision authority away;
				// the detached instance keeps its protection and reconciliation.
				s.traderManager.StartStopKeeperFor(detached, s.store, userID, impact.TraderID)
			}
			stopped[impact.TraderID] = true
			logger.Infof("⏹ Stopped trader %s before applying model capability change (reason=%s)",
				impact.TraderID, store.TraderStopReasonModelCapabilityReduced)
		}
	}

	// Update each model's configuration and track traders by the stable
	// ai_model_id (never by the payload/provider key).
	modelIDsToReload := make(map[string]bool)
	for _, update := range resolvedUpdates {
		modelID := update.key
		if update.existing != nil {
			modelID = update.existing.ID
		}
		modelIDsToReload[modelID] = true
		effort := ""
		if update.data.ReasoningEffort != nil {
			effort = *update.data.ReasoningEffort
		}
		var apiProtocol *string
		if update.data.APIProtocol != "" {
			protocol := update.data.APIProtocol
			apiProtocol = &protocol
		}
		if err := s.store.AIModel().UpdateWithNameAndCapability(
			userID, modelID, "", update.enabled, update.data.APIKey,
			update.data.CustomAPIURL, update.data.CustomModelName, effort,
			store.ModelCapabilityUpdate{
				ContextWindow:   update.data.ContextWindow,
				MaxOutputTokens: update.data.MaxOutputTokens,
				APIProtocol:     apiProtocol,
			},
		); err != nil {
			if errors.Is(err, store.ErrModelCapabilityConflict) {
				if len(affected) > 0 {
					writeForcedStopFailure(c, lang, http.StatusConflict, kernel.CodeModelCapabilityConflict, err, affected, len(affected))
					return
				}
				c.JSON(http.StatusConflict, gin.H{
					"error": fmt.Sprintf("Model %s capability changed concurrently; reload the model list and retry", modelID),
					"code":  kernel.CodeModelCapabilityConflict,
					"retry": true,
				})
				return
			}
			if len(affected) > 0 {
				writeForcedStopFailure(c, lang, http.StatusInternalServerError, kernel.CodeModelWriteFailedAfterStoppingTraders, err, affected, len(affected))
				return
			}
			SafeInternalError(c, fmt.Sprintf("Update model %s", modelID), err)
			return
		}
	}

	// Recreate every trader bound to an updated model so the running/loaded
	// client picks up the new context/output capability immediately. The lookup
	// is by stable ai_model_id, never by the provider payload key.
	reloadIDs := make([]string, 0, len(modelIDsToReload))
	for modelID := range modelIDsToReload {
		reloadIDs = append(reloadIDs, modelID)
	}
	var reloadWarning string
	reloadPending := false
	if len(affected) > 0 {
		// The forced stop already detached the affected traders. Run the full
		// load (needed to bring legacy-slug/removed traders back as stopped) and
		// the hot reload in the background so the HTTP request returns without
		// waiting for per-trader exchange timeouts (B4 P3-2).
		s.scheduleModelReload(userID, reloadIDs)
		reloadPending = true
	} else if err := s.traderManager.ReloadTradersUsingModels(s.store, userID, reloadIDs); err != nil {
		logger.Infof("⚠️ Failed to reload user traders into memory: %v", err)
		// The DB write succeeded; surface the stale-runtime risk instead of
		// pretending the hot update completed.
		reloadWarning = "模型配置已保存，但运行中的 trader 重新加载失败；请重启相关 trader 以应用新的上下文/输出预算"
	}

	logger.Infof("✓ AI model config updated: %+v", SanitizeModelConfigForLog(req.Models))
	response := gin.H{"message": "Model configuration updated"}
	if reloadWarning != "" {
		response["warning"] = reloadWarning
	}
	if len(affected) > 0 {
		response["forced"] = true
		response["affected_traders"] = affected
		response["stopped_traders"] = len(affected)
		response["reload_pending"] = reloadPending
		response["reload_mode"] = "async_full_load"
		if reloadWarning == "" {
			response["warning"] = kernel.ForcedStopSuccessMessage(len(affected))
		}
	}
	c.JSON(http.StatusOK, response)
}

// scheduleModelReload performs the full trader load + model hot reload off the
// request path. Multiple concurrent force requests serialize; a later load
// still sees the final DB state.
func (s *Server) scheduleModelReload(userID string, modelIDs []string) {
	if s == nil || s.store == nil || s.traderManager == nil {
		return
	}
	s.modelReloadWg.Add(1)
	go func() {
		defer s.modelReloadWg.Done()
		s.modelReloadMu.Lock()
		defer s.modelReloadMu.Unlock()
		if err := s.traderManager.LoadUserTradersFromStore(s.store, userID); err != nil {
			logger.Warnf("⚠️ Async trader load after forced model update failed: %v", err)
		}
		if err := s.traderManager.ReloadTradersUsingModels(s.store, userID, modelIDs); err != nil {
			logger.Warnf("⚠️ Async trader hot reload after forced model update failed: %v", err)
		}
		logger.Infof("✓ Async trader reload after forced model update completed")
	}()
}

func writeForcedStopFailure(c *gin.Context, lang string, status int, code string, internalErr error, affected []kernel.ModelCapabilityImpact, stopped int) {
	logger.Warnf("⚠️ Model write after forced capability stop failed (code=%s): %v", code, internalErr)
	c.JSON(status, gin.H{
		"error":            forcedStopFailurePublicText(lang, code),
		"code":             code,
		"params":           map[string]int{"stopped_traders": stopped},
		"stopped_traders":  stopped,
		"affected_traders": affected,
		"warning":          kernel.ForcedStopFailureWarning(stopped),
	})
}

func forcedStopFailurePublicText(lang, code string) string {
	switch code {
	case kernel.CodeModelStopFailed:
		switch lang {
		case "en":
			return "Some affected traders could not be stopped, so the model config was not saved."
		case "id":
			return "Sebagian trader terdampak tidak dapat dihentikan, sehingga konfigurasi model tidak disimpan."
		default:
			return "部分受影响交易员未能停止，模型配置未保存。"
		}
	case kernel.CodeModelCapabilityConflict:
		switch lang {
		case "en":
			return "Model config changed concurrently and was not saved."
		case "id":
			return "Konfigurasi model berubah secara bersamaan dan tidak disimpan."
		default:
			return "模型配置已被其他变更并发修改，本次未保存。"
		}
	default:
		switch lang {
		case "en":
			return "Model config was not saved after affected traders were stopped."
		case "id":
			return "Konfigurasi model tidak disimpan setelah trader terdampak dihentikan."
		default:
			return "模型配置未保存成功，受影响交易员已被停止。"
		}
	}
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
		provider, _ := model["provider"].(string)
		model["default_api_protocol"] = string(mcp.DefaultAPIProtocol(provider))
		for key, value := range defaults {
			model[key] = value
		}
	}

	c.JSON(http.StatusOK, supportedModels)
}
