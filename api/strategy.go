package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"nofx/auth"
	"nofx/kernel"
	"nofx/logger"
	"nofx/market"
	"nofx/mcp"
	_ "nofx/mcp/provider"
	"nofx/store"
	"strings"
	"time"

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

// handlePreviewPrompt Preview prompt generated by strategy
func (s *Server) handlePreviewPrompt(c *gin.Context) {
	userID := c.GetString("user_id")
	if userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req struct {
		Config store.StrategyConfig `json:"config" binding:"required"`
		// AccountPrincipal is the simulated account principal that open
		// positions are sized from (principal × position_percent).
		AccountPrincipal float64 `json:"account_principal"`
		PromptVariant    string  `json:"prompt_variant"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		SafeBadRequest(c, "Invalid request parameters")
		return
	}

	// Use default values
	if req.AccountPrincipal <= 0 {
		req.AccountPrincipal = 1000.0 // Default simulated account principal
	}
	if req.PromptVariant == "" {
		req.PromptVariant = "balanced"
	}
	// The runtime path clamps the strategy before building the prompt; the preview
	// must show the same numbers (position percent 1%-20%, leverage limits, ...).
	req.Config.ClampLimits()

	// Create strategy engine to build prompt
	engine := kernel.NewStrategyEngine(&req.Config)

	// Build system prompt (using built-in method from strategy engine)
	systemPrompt := engine.BuildSystemPrompt(
		req.AccountPrincipal,
		req.PromptVariant,
	)

	c.JSON(http.StatusOK, gin.H{
		"system_prompt":  systemPrompt,
		"prompt_variant": req.PromptVariant,
		"config_summary": gin.H{
			"static_coins":     req.Config.CoinSource.StaticCoins,
			"primary_tf":       req.Config.Indicators.Klines.PrimaryTimeframe,
			"btc_eth_leverage": req.Config.RiskControl.BTCETHMaxLeverage,
			"altcoin_leverage": req.Config.RiskControl.AltcoinMaxLeverage,
			"max_positions":    req.Config.RiskControl.MaxPositions,
		},
	})
}

// handleStrategyTestRun AI test run (does not execute trades, only returns AI analysis results)
func (s *Server) handleStrategyTestRun(c *gin.Context) {
	userID := c.GetString("user_id")
	if userID == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
		return
	}

	var req struct {
		Config        store.StrategyConfig `json:"config" binding:"required"`
		PromptVariant string               `json:"prompt_variant"`
		AIModelID     string               `json:"ai_model_id"`
		RunRealAI     bool                 `json:"run_real_ai"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		SafeBadRequest(c, "Invalid request parameters")
		return
	}

	if req.PromptVariant == "" {
		req.PromptVariant = "balanced"
	}
	// Match the runtime path: clamp the strategy before rendering the prompt.
	req.Config.ClampLimits()

	// 试运行只提前拒绝所选模型放不下的配置，避免取数和构建注定失败的
	// 超大提示词；绑定模型的精确预算在真正调用前由 kernel.CheckPromptBudget
	// 按渲染后的提示词校验，不能用配置级估算替代真实请求口径。
	// 没有选择模型时按全局默认窗口（1M）判断。
	var selectedModel *store.AIModel
	if strings.TrimSpace(req.AIModelID) != "" && s.store != nil {
		if model, err := s.store.AIModel().Get(userID, req.AIModelID); err == nil {
			selectedModel = model
		}
	}
	if strategyRequiresAIPrompt(&req.Config) {
		budget := kernel.EvaluateStrategyPromptBudget(&req.Config, selectedModel, 0)
		if !budget.Applicable {
			// Defensive: selectedModel nil cannot happen for the default path,
			// but keep the global default comparison if it does.
			budget = kernel.EvaluateStrategyPromptBudget(&req.Config, &store.AIModel{
				ContextWindow: store.DefaultContextWindow, MaxOutputTokens: store.DefaultMaxOutputTokens,
			}, 0)
		}
		if budget.Blocked {
			estimate := withRenderedPromptEstimate(req.Config.EstimateTokens(), &req.Config)
			c.JSON(http.StatusBadRequest, gin.H{
				"error": fmt.Sprintf(
					"Rendered prompt estimate %d tokens (from the configured coins/timeframes/K-line count with a conservative tokenizer) plus the %d output budget exceeds the context window %d. Reduce coins, timeframes, or K-line count, or raise the model context window.",
					budget.InputTokens, budget.OutputBudget, budget.ContextWindow),
				"token_estimate": estimate,
			})
			return
		}
	}

	// Create strategy engine to build prompt
	engine := kernel.NewStrategyEngine(&req.Config)

	// Get candidate coins
	candidates, err := engine.GetCandidateCoins()
	if err != nil {
		logger.Errorf("[API Error] Failed to get candidate coins: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":       "Failed to get candidate coins",
			"ai_response": "",
		})
		return
	}

	// Get timeframe configuration
	timeframes := req.Config.Indicators.Klines.SelectedTimeframes
	primaryTimeframe := req.Config.Indicators.Klines.PrimaryTimeframe
	klineCount := req.Config.Indicators.Klines.PrimaryCount

	// If no timeframes selected, use default values
	if len(timeframes) == 0 {
		// Backward compatibility: use primary and longer timeframes
		if primaryTimeframe != "" {
			timeframes = append(timeframes, primaryTimeframe)
		} else {
			timeframes = append(timeframes, "5m")
		}
		if req.Config.Indicators.Klines.LongerTimeframe != "" {
			timeframes = append(timeframes, req.Config.Indicators.Klines.LongerTimeframe)
		}
	}
	if primaryTimeframe == "" {
		primaryTimeframe = timeframes[0]
	}

	fmt.Printf("📊 Using timeframes: %v, primary: %s, kline count: %d\n", timeframes, primaryTimeframe, klineCount)

	// Get real market data (using multiple timeframes)
	marketDataMap := make(map[string]*market.Data)
	for _, coin := range candidates {
		data, err := market.GetWithTimeframes(coin.Symbol, timeframes, primaryTimeframe, klineCount)
		if err != nil {
			// If getting data for a coin fails, log but continue
			fmt.Printf("⚠️  Failed to get market data for %s: %v\n", coin.Symbol, err)
			continue
		}
		marketDataMap[coin.Symbol] = data
	}

	// Build real context (for generating User Prompt). The simulated account is
	// flat, so principal = equity = 1000 USDT.
	testContext := &kernel.Context{
		CurrentTime:    time.Now().UTC().Format("2006-01-02 15:04:05 UTC"),
		RuntimeMinutes: 0,
		CallCount:      1,
		Account: kernel.AccountInfo{
			Principal:        1000.0,
			TotalEquity:      1000.0,
			AvailableBalance: 1000.0,
			UnrealizedPnL:    0,
			TotalPnL:         0,
			TotalPnLPct:      0,
			MarginUsed:       0,
			MarginUsedPct:    0,
			PositionCount:    0,
		},
		Positions:      []kernel.PositionInfo{},
		CandidateCoins: candidates,
		PromptVariant:  req.PromptVariant,
		MarketDataMap:  marketDataMap,
	}

	// Build System Prompt（模拟账户本金 1000 USDT）
	systemPrompt := engine.BuildSystemPrompt(1000.0, req.PromptVariant)

	userPrompt := kernel.RenderCompactUserPrompt(testContext, engine.GetConfig(), nil, kernel.DefaultCompactRecentBars)

	// If requesting real AI call
	if req.RunRealAI && req.AIModelID != "" {
		aiResponse, aiErr := s.runRealAITest(userID, req.AIModelID, systemPrompt, userPrompt)
		if aiErr != nil {
			c.JSON(http.StatusOK, gin.H{
				"system_prompt":   systemPrompt,
				"user_prompt":     userPrompt,
				"candidate_count": len(candidates),
				"candidates":      candidates,
				"prompt_variant":  req.PromptVariant,
				"ai_response":     fmt.Sprintf("❌ AI call failed: %s", aiErr.Error()),
				"ai_error":        aiErr.Error(),
				"note":            "AI call error",
			})
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"system_prompt":   systemPrompt,
			"user_prompt":     userPrompt,
			"candidate_count": len(candidates),
			"candidates":      candidates,
			"prompt_variant":  req.PromptVariant,
			"ai_response":     aiResponse,
			"note":            "✅ Real AI test run successful",
		})
		return
	}

	// Return result (without actually calling AI, only return built prompt)
	c.JSON(http.StatusOK, gin.H{
		"system_prompt":   systemPrompt,
		"user_prompt":     userPrompt,
		"candidate_count": len(candidates),
		"candidates":      candidates,
		"prompt_variant":  req.PromptVariant,
		"ai_response":     "Please select an AI model and click 'Run Test' to perform real AI analysis.",
		"note":            "AI model not selected or real AI call not enabled",
	})
}

// runRealAITest Execute real AI test call
func (s *Server) runRealAITest(userID, modelID, systemPrompt, userPrompt string) (string, error) {
	// Get AI model configuration
	model, err := s.store.AIModel().Get(userID, modelID)
	if err != nil {
		return "", fmt.Errorf("failed to get AI model: %w", err)
	}

	if !model.Enabled {
		return "", fmt.Errorf("AI model %s is not enabled", model.Name)
	}

	if model.APIKey == "" {
		return "", fmt.Errorf("AI model %s is missing API Key", model.Name)
	}

	// Create AI client via registry
	provider := model.Provider
	apiKey := string(model.APIKey)

	aiClient := mcp.NewAIClientByProvider(provider, model.ClientOptions()...)
	if aiClient == nil {
		aiClient = mcp.NewClient(model.ClientOptions()...)
	}

	aiClient.SetAPIKey(apiKey, model.CustomAPIURL, model.CustomModelName)

	budget, err := kernel.CheckPromptBudget(aiClient, systemPrompt, userPrompt)
	if err != nil {
		return "", err
	}
	logger.Infof("🧮 AI test prompt budget: %d input + %d output / %d context (%d%%) — %s/%s",
		budget.InputTokens, budget.OutputBudget, budget.ContextWindow, budget.UsagePercent(), budget.Provider, budget.Model)

	// Call AI API
	response, err := aiClient.CallWithMessages(systemPrompt, userPrompt)
	if err != nil {
		return "", fmt.Errorf("AI API call failed: %w", err)
	}

	return response, nil
}
