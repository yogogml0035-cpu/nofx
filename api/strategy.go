package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"nofx/auth"
	"nofx/kernel"
	"nofx/logger"
	"nofx/store"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// validateStrategyConfig validates strategy configuration and returns warnings
func validateStrategyConfig(config *store.StrategyConfig) []string {
	var warnings []string
	if config.StrategyType == "grid_trading" {
		return warnings
	}

	return warnings
}

// strategyRequiresAIPrompt reports whether the config drives an AI prompt (and
// therefore consumes the model context window).
func strategyRequiresAIPrompt(config *store.StrategyConfig) bool {
	return config.StrategyType == "" || config.StrategyType == "ai_trading"
}

// strategyWarningModels returns the models used by traders actually bound to the
// strategy. An enabled model that no trader uses must not be named. With no
// strategy id (creating a template) the set is empty and the caller uses the
// global default reference without blocking the save.
func (s *Server) strategyWarningModels(userID, strategyID string) (models []*store.AIModel, allDisabled bool) {
	if s.store == nil || strings.TrimSpace(userID) == "" || strings.TrimSpace(strategyID) == "" {
		return nil, false
	}
	bound, err := s.store.StrategyBoundModels(userID, strategyID)
	if err != nil {
		logger.Warnf("⚠️ Failed to load strategy-bound AI models for token warnings: %v", err)
		return nil, false
	}
	return bound.Enabled, bound.Total > 0 && len(bound.Enabled) == 0
}

// optionalUserIDFromRequest returns the authenticated user when a valid Bearer
// token is present and an empty string otherwise. The token estimate endpoint is
// public (pure computation), but when the caller is logged in its warnings must
// use that user's configured models.
func optionalUserIDFromRequest(c *gin.Context) string {
	authHeader := c.GetHeader("Authorization")
	tokenParts := strings.SplitN(strings.TrimSpace(authHeader), " ", 2)
	if len(tokenParts) != 2 || !strings.EqualFold(tokenParts[0], "Bearer") {
		return ""
	}
	tokenString := strings.TrimSpace(tokenParts[1])
	if tokenString == "" || auth.IsTokenBlacklisted(tokenString) {
		return ""
	}
	claims, err := auth.ValidateJWT(tokenString)
	if err != nil {
		return ""
	}
	return claims.UserID
}

// strategyTokenWarnings delegates to the store's single warning implementation
// so API, Agent and UI cannot drift.
func strategyTokenWarnings(estimate store.TokenEstimate, lang string) []string {
	return estimate.StrategyTokenWarnings(lang)
}

// withRenderedPromptEstimate attaches the production-rendered prompt estimate
// that save/start gates compare with a model window. The config-level Total is
// kept for the breakdown/suggestions; PromptTotal is the gate basis.
func withRenderedPromptEstimate(estimate store.TokenEstimate, cfg *store.StrategyConfig) store.TokenEstimate {
	prompt := kernel.EstimateStrategyPromptTokens(cfg)
	if prompt.Rendered && prompt.InputTokens > 0 {
		estimate.PromptTotal = prompt.InputTokens
		estimate.PromptBasis = store.PromptBasisRendered
	}
	return estimate
}

// strategyPromptBasis is the live-aware save/estimate basis: Global is the
// worst prompt across all bound traders (display/global gate), ByModel is the
// worst prompt for the traders bound to each model id (per-model limits), and
// NoLive is the position-free synthetic estimate used when a bound model has
// no resolvable trader entry.
type strategyPromptBasis struct {
	Global   int
	ByModel  map[string]int
	NoLive   int
	Rendered bool
	// Observed is the runtime observation that raised Global above the rendered
	// estimate (0 when the global basis is purely rendered). A5-15 uses it to
	// label the rejection reason accurately.
	Observed int
	// UpperBound marks the no-bound-trader conservative MaxPositions estimate.
	// The number is valid for the hard gate but is not the current configuration,
	// so the UI labels it as an upper bound instead of a live estimate (A5-07).
	UpperBound bool
}

func (s *Server) livePromptBasis(userID, strategyID string, cfg *store.StrategyConfig) strategyPromptBasis {
	if cfg == nil || !kernel.IsAITradingStrategy(cfg) {
		return strategyPromptBasis{}
	}
	normalized := *cfg
	normalized.ClampLimits()
	noLiveEstimate := kernel.EstimateStrategyPromptTokens(&normalized)
	noLive := noLiveEstimate.InputTokens
	conservative := func() strategyPromptBasis {
		live := kernel.ConservativePromptLiveContext(store.MaxPositions)
		estimate := kernel.EstimateStrategyPromptTokensWithContext(&normalized, &live)
		return strategyPromptBasis{Global: estimate.InputTokens, NoLive: noLive, Rendered: estimate.Rendered, UpperBound: true}
	}
	if s.store == nil || strings.TrimSpace(userID) == "" || strings.TrimSpace(strategyID) == "" {
		return conservative()
	}
	traders, err := s.store.Trader().ListByStrategyID(userID, strategyID)
	if err != nil {
		logger.Warnf("⚠️ Failed to load strategy-bound traders for prompt estimate; using conservative upper bound: %v", err)
		return conservative()
	}
	if len(traders) == 0 {
		return conservative()
	}
	basis := strategyPromptBasis{ByModel: make(map[string]int), NoLive: noLive, Rendered: noLiveEstimate.Rendered}
	for _, trader := range traders {
		if trader == nil {
			continue
		}
		var boundModel *store.AIModel
		modelID := strings.TrimSpace(trader.AIModelID)
		if model, resolveErr := s.store.AIModel().ResolveByIDOrProvider(userID, modelID); resolveErr == nil && model != nil {
			modelID = model.ID
			boundModel = model
		}
		live := kernel.ConservativePromptLiveContext(store.MaxPositions)
		if loaded, loadErr := kernel.LoadTraderLivePromptContext(s.store, trader.ID); loadErr == nil {
			live = loaded
		} else {
			logger.Warnf("⚠️ Failed to load live positions for trader %s; using conservative upper bound: %v", trader.ID, loadErr)
		}
		estimate := kernel.EstimateStrategyPromptTokensWithContext(&normalized, &live)
		total := estimate.InputTokens
		observed, observedHash := s.observedPromptBudget(trader.ID)
		if observed <= 0 {
			// A4-03: use the persisted last real prompt as a lower bound when
			// the trader is not loaded in memory (restart/stopped instance).
			observed, observedHash = trader.LastPromptInputTokens, trader.LastPromptConfigHash
		}
		// A5-02: the observation only describes the exact configuration that
		// produced it. A proposed config or binding change invalidates it.
		observed = kernel.ObservedPromptInputForConfig(&normalized, boundModel, observed, observedHash)
		if observed > total {
			total = observed
		}
		if estimate.Rendered {
			basis.Rendered = true
		}
		if total > basis.Global {
			basis.Global = total
			if observed > estimate.InputTokens {
				basis.Observed = observed
			} else {
				basis.Observed = 0
			}
		}
		if modelID != "" && total > basis.ByModel[modelID] {
			basis.ByModel[modelID] = total
		}
	}
	if basis.Global == 0 {
		return conservative()
	}
	return basis
}

func (s *Server) observedPromptBudget(traderID string) (int, string) {
	if s == nil || s.traderManager == nil {
		return 0, ""
	}
	if instance, err := s.traderManager.GetTrader(traderID); err == nil {
		return instance.LastPromptObservation()
	}
	return 0, ""
}

// withPromptBasis attaches the live-aware global prompt total and per-model
// bases. Models with no mapped trader use the position-free synthetic estimate
// rather than another trader's position-heavy worst case.
func withPromptBasis(estimate store.TokenEstimate, basis strategyPromptBasis, models []*store.AIModel) store.TokenEstimate {
	estimate = estimate.ApplyPromptBasis(basis.Global, basis.Observed, basis.Rendered, basis.UpperBound)
	return estimate.WithModelLimitsBasis(models, func(model *store.AIModel) int {
		if model == nil {
			return basis.Global
		}
		if value := basis.ByModel[model.ID]; value > 0 {
			return value
		}
		if basis.NoLive > 0 {
			return basis.NoLive
		}
		return basis.Global
	})
}

// strategyTokenRejectionMessage is the localized 400 body when every bound
// model is too small.
func strategyTokenRejectionMessage(estimate store.TokenEstimate, lang string) string {
	return estimate.StrategyTokenRejectionMessage(lang)
}

// writeStrategyConfigError returns the stable v2 validation contract. The web
// client surfaces error_key/error_params instead of a generic failure.
func writeStrategyConfigError(c *gin.Context, err error) {
	var configErr *store.StrategyConfigError
	if !errors.As(err, &configErr) {
		SafeBadRequestWithDetails(c, "Invalid strategy config", "STRATEGY_CONFIG_INVALID", nil)
		return
	}
	params := map[string]string{"reason": configErr.Reason}
	if configErr.Field != "" {
		params["field"] = configErr.Field
	}
	c.JSON(http.StatusBadRequest, gin.H{
		"error":        configErr.Error(),
		"code":         "STRATEGY_CONFIG_INVALID",
		"error_key":    "STRATEGY_CONFIG_INVALID",
		"error_params": params,
	})
}

// handleEstimateTokens estimates token usage for a strategy config. No auth is
// required (pure computation); when a valid token is present the response also
// carries per-model limits for that user's enabled models.
func (s *Server) handleEstimateTokens(c *gin.Context) {
	var req struct {
		Config     json.RawMessage `json:"config" binding:"required"`
		StrategyID string          `json:"strategy_id,omitempty"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		SafeBadRequest(c, "Invalid request parameters")
		return
	}
	config, err := store.ParseStrategyConfigV2(req.Config)
	if err != nil {
		writeStrategyConfigError(c, err)
		return
	}

	models, allDisabled := s.strategyWarningModels(optionalUserIDFromRequest(c), req.StrategyID)
	basis := s.livePromptBasis(optionalUserIDFromRequest(c), req.StrategyID, config)
	estimate := withPromptBasis(config.EstimateTokens(), basis, models)
	if allDisabled {
		estimate.Notices = append(estimate.Notices, store.AllBoundModelsDisabledNotice(config.Language))
	}
	c.JSON(http.StatusOK, estimate)
}

// handleGetStrategies Get strategy list
func (s *Server) handleGetStrategies(c *gin.Context) {
	userID := c.GetString("user_id")
	if userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	strategies, err := s.store.Strategy().List(userID)
	if err != nil {
		SafeInternalError(c, "Failed to get strategy list", err)
		return
	}

	// Convert to frontend format
	result := make([]gin.H, 0, len(strategies))
	for _, st := range strategies {
		config, err := store.ParseStrategyConfigV2([]byte(st.Config))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{
				"error":     fmt.Sprintf("strategy %s has an invalid config", st.ID),
				"code":      "STRATEGY_CONFIG_INVALID",
				"error_key": "STRATEGY_CONFIG_INVALID",
			})
			return
		}

		result = append(result, gin.H{
			"id":          st.ID,
			"name":        st.Name,
			"description": st.Description,
			"is_default":  st.IsDefault,
			"config":      config,
			"created_at":  st.CreatedAt,
			"updated_at":  st.UpdatedAt,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"strategies": result,
	})
}

// handleGetStrategy Get single strategy
func (s *Server) handleGetStrategy(c *gin.Context) {
	userID := c.GetString("user_id")
	strategyID := c.Param("id")

	if userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	strategy, err := s.store.Strategy().Get(userID, strategyID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Strategy not found"})
		return
	}

	config, err := store.ParseStrategyConfigV2([]byte(strategy.Config))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":     fmt.Sprintf("strategy %s has an invalid config", strategy.ID),
			"code":      "STRATEGY_CONFIG_INVALID",
			"error_key": "STRATEGY_CONFIG_INVALID",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"id":          strategy.ID,
		"name":        strategy.Name,
		"description": strategy.Description,
		"is_default":  strategy.IsDefault,
		"config":      config,
		"created_at":  strategy.CreatedAt,
		"updated_at":  strategy.UpdatedAt,
	})
}

// handleCreateStrategy Create strategy.
// If "config" is omitted from the request body, the system default config is used automatically.
func (s *Server) handleCreateStrategy(c *gin.Context) {
	userID := c.GetString("user_id")
	if userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req struct {
		Name        string          `json:"name" binding:"required"`
		Description string          `json:"description"`
		Lang        string          `json:"lang"`   // "zh" or "en", used when config is omitted
		Config      json.RawMessage `json:"config"` // optional — uses default if omitted
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		SafeBadRequest(c, "Invalid request parameters")
		return
	}

	// An omitted config uses the v2 default. An explicit null, {} or old file
	// is validated and rejected instead of being upgraded in place.
	var reqConfig *store.StrategyConfig
	if len(req.Config) == 0 {
		lang := req.Lang
		if lang == "" {
			lang = "zh"
		}
		defaultCfg := store.GetDefaultStrategyConfig(lang)
		reqConfig = &defaultCfg
	} else {
		parsed, err := store.ParseStrategyConfigV2(req.Config)
		if err != nil {
			writeStrategyConfigError(c, err)
			return
		}
		reqConfig = parsed
	}
	beforeClamp := *reqConfig
	reqConfig.ClampLimits()

	// A strategy template has no bound traders yet; evaluate with the conservative
	// MaxPositions upper bound so a later binding cannot silently overflow.
	basis := s.livePromptBasis(userID, "", reqConfig)
	estimate := withPromptBasis(reqConfig.EstimateTokens(), basis, nil)

	// Serialize configuration
	configJSON, err := json.Marshal(reqConfig)
	if err != nil {
		SafeInternalError(c, "Serialize configuration", err)
		return
	}

	strategy := &store.Strategy{
		ID:          uuid.New().String(),
		UserID:      userID,
		Name:        req.Name,
		Description: req.Description,
		IsDefault:   false,
		Config:      string(configJSON),
	}

	if err := s.store.Strategy().Create(strategy); err != nil {
		SafeInternalError(c, "Failed to create strategy", err)
		return
	}

	// Validate configuration and collect warnings
	warnings := validateStrategyConfig(reqConfig)
	warnings = append(warnings, store.StrategyClampWarnings(beforeClamp, *reqConfig, reqConfig.Language)...)
	if strategyRequiresAIPrompt(reqConfig) {
		warnings = append(warnings, strategyTokenWarnings(estimate, reqConfig.Language)...)
		warnings = append(warnings, estimate.Notices...)
	}

	response := gin.H{
		"id":      strategy.ID,
		"message": "Strategy created successfully",
	}
	if len(warnings) > 0 {
		response["warnings"] = warnings
	}

	c.JSON(http.StatusOK, response)
}

// handleUpdateStrategy Update strategy.
// The incoming config is merged with the existing one: top-level sections present in the
// request overwrite the corresponding existing sections; absent sections are preserved.
// This prevents partial updates from zeroing out unmentioned fields.
func (s *Server) handleUpdateStrategy(c *gin.Context) {
	userID := c.GetString("user_id")
	strategyID := c.Param("id")

	if userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	// Check if it's a system default strategy
	existing, err := s.store.Strategy().Get(userID, strategyID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Strategy not found"})
		return
	}
	if existing.IsDefault {
		c.JSON(http.StatusForbidden, gin.H{"error": "Cannot modify system default strategy"})
		return
	}

	var req struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Config      json.RawMessage `json:"config"` // raw JSON so we can merge
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		SafeBadRequest(c, "Invalid request parameters")
		return
	}

	// Start with the existing config as base — preserves all unmentioned fields.
	var mergedConfig store.StrategyConfig
	if err := json.Unmarshal([]byte(existing.Config), &mergedConfig); err != nil {
		// If existing config is corrupt, start from zero
		mergedConfig = store.StrategyConfig{}
	}

	// Apply the incoming v2 config on top while preserving fields that were not
	// sent. Explicit null, {} and old shapes are rejected before any merge.
	if len(req.Config) > 0 {
		if _, err := store.ParseStrategyConfigV2(req.Config); err != nil {
			writeStrategyConfigError(c, err)
			return
		}
		var patch map[string]any
		if err := json.Unmarshal(req.Config, &patch); err != nil {
			SafeBadRequest(c, "Invalid config JSON")
			return
		}
		mergedConfig, err = store.MergeStrategyConfig(mergedConfig, patch)
		if err != nil {
			SafeBadRequest(c, "Invalid config JSON")
			return
		}
	}
	beforeClamp := mergedConfig
	mergedConfig.ClampLimits()

	// Use exactly the enabled models of traders bound to this strategy. No
	// bindings means no model warnings and no hard rejection; all-disabled
	// bindings fall back to the default with an informational notice.
	boundModels, allDisabled := s.strategyWarningModels(userID, strategyID)
	basis := s.livePromptBasis(userID, strategyID, &mergedConfig)
	estimate := withPromptBasis(mergedConfig.EstimateTokens(), basis, boundModels)
	if allDisabled {
		estimate.Notices = append(estimate.Notices, store.AllBoundModelsDisabledNotice(mergedConfig.Language))
	}

	// Token overflow check — reject before writing so a 400 never leaves the DB changed.
	if strategyRequiresAIPrompt(&mergedConfig) {
		if estimate.ExceedsAllModelLimits() {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":          strategyTokenRejectionMessage(estimate, mergedConfig.Language),
				"code":           "STRATEGY_TOKEN_OVER_LIMIT",
				"token_estimate": estimate,
			})
			return
		}
	}

	// Preserve existing name/description when not supplied
	name := req.Name
	if name == "" {
		name = existing.Name
	}
	description := req.Description
	if description == "" {
		description = existing.Description
	}

	configJSON, err := json.Marshal(mergedConfig)
	if err != nil {
		SafeInternalError(c, "Serialize configuration", err)
		return
	}

	strategy := &store.Strategy{
		ID:          strategyID,
		UserID:      userID,
		Name:        name,
		Description: description,
		Config:      string(configJSON),
	}

	if err := s.store.Strategy().Update(strategy); err != nil {
		SafeInternalError(c, "Failed to update strategy", err)
		return
	}

	// Validate merged configuration and collect warnings
	warnings := validateStrategyConfig(&mergedConfig)
	warnings = append(warnings, store.StrategyClampWarnings(beforeClamp, mergedConfig, mergedConfig.Language)...)
	if strategyRequiresAIPrompt(&mergedConfig) {
		warnings = append(warnings, strategyTokenWarnings(estimate, mergedConfig.Language)...)
		warnings = append(warnings, estimate.Notices...)
	}

	response := gin.H{"message": "Strategy updated successfully"}
	if len(warnings) > 0 {
		response["warnings"] = warnings
	}

	c.JSON(http.StatusOK, response)
}

// handleDeleteStrategy Delete strategy
func (s *Server) handleDeleteStrategy(c *gin.Context) {
	userID := c.GetString("user_id")
	strategyID := c.Param("id")

	if userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	if err := s.store.Strategy().Delete(userID, strategyID); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": SanitizeError(err, "Failed to delete strategy")})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "Strategy deleted successfully"})
}

// handleDuplicateStrategy Duplicate strategy
func (s *Server) handleDuplicateStrategy(c *gin.Context) {
	userID := c.GetString("user_id")
	sourceID := c.Param("id")

	if userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req struct {
		Name string `json:"name" binding:"required"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		SafeBadRequest(c, "Invalid request parameters")
		return
	}

	newID := uuid.New().String()
	if err := s.store.Strategy().Duplicate(userID, sourceID, newID, req.Name); err != nil {
		var configErr *store.StrategyConfigError
		if errors.As(err, &configErr) {
			writeStrategyConfigError(c, err)
			return
		}
		SafeInternalError(c, "Failed to duplicate strategy", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"id":      newID,
		"message": "Strategy duplicated successfully",
	})
}

// handleGetDefaultStrategyConfig Get default strategy configuration template
func (s *Server) handleGetDefaultStrategyConfig(c *gin.Context) {
	// Get language from query parameter, default to "en"
	lang := c.Query("lang")
	if lang != "zh" {
		lang = "en"
	}

	// Return default configuration with i18n support
	defaultConfig := store.GetDefaultStrategyConfig(lang)
	c.JSON(http.StatusOK, defaultConfig)
}
