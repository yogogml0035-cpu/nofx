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

// basisForModel is the prompt basis a trader on this model would be gated
// with: its own live basis, else the position-free estimate, else the global.
func basisForModel(basis strategyPromptBasis, model *store.AIModel) int {
	if model != nil {
		if value := basis.ByModel[model.ID]; value > 0 {
			return value
		}
	}
	if basis.NoLive > 0 {
		return basis.NoLive
	}
	return basis.Global
}

// nextStartBlocker reports whether an explicit start of this trader would adopt
// the latest config: the bound model must exist, be enabled, and fit the
// rendered prompt. It is the per-trader part of the save gate (AC-11).
func (s *Server) nextStartBlocker(userID string, trader *store.Trader, basis strategyPromptBasis, lang string) (bool, []string) {
	model, err := s.store.AIModel().ResolveByIDOrProvider(userID, trader.AIModelID)
	if err != nil || model == nil {
		return false, []string{strategyNextStartReason(lang, "model_missing")}
	}
	if !model.Enabled {
		return false, []string{strategyNextStartReason(lang, "model_disabled")}
	}
	estimate := store.TokenEstimate{}
	estimate = estimate.WithModelLimitsBasis([]*store.AIModel{model}, func(*store.AIModel) int {
		return basisForModel(basis, model)
	})
	if estimate.ExceedsAllModelLimits() {
		return false, []string{strategyTokenRejectionMessage(estimate, lang)}
	}
	return true, []string{}
}

func strategyNextStartReason(lang, code string) string {
	if lang == "zh" {
		if code == "model_missing" {
			return "绑定的模型不存在，下次启动前需重新绑定"
		}
		return "绑定的模型已禁用，下次启动前需启用"
	}
	if code == "model_missing" {
		return "The bound model no longer exists; rebind a model before the next start"
	}
	return "The bound model is disabled; enable it before the next start"
}

// strategyAffectedTraders lists every trader bound to the strategy with the
// version it runs, whether the latest save is pending for it, and whether an
// explicit start now would adopt that save. The same content is returned by
// the save and by the re-read (AC-06).
func (s *Server) strategyAffectedTraders(userID, strategyID, latestConfig string, basis strategyPromptBasis, lang string) ([]map[string]any, error) {
	traders, err := s.store.Trader().ListByStrategyID(userID, strategyID)
	if err != nil {
		return nil, err
	}
	affected := make([]map[string]any, 0, len(traders))
	if len(traders) == 0 {
		return affected, nil
	}
	// A trader runs the snapshot its own run reference adopted, which can be
	// another strategy after a copy switched its pending binding (AC-09).
	byStrategy := make(map[string][]int64)
	for _, trader := range traders {
		if trader.RunStrategyVersion > 0 {
			byStrategy[trader.RunStrategyID] = append(byStrategy[trader.RunStrategyID], trader.RunStrategyVersion)
		}
	}
	snapshots := make(map[string]map[int64]*store.StrategyRunSnapshot, len(byStrategy))
	for runStrategyID, versions := range byStrategy {
		rows, err := s.store.Strategy().RunSnapshots(userID, runStrategyID, versions)
		if err != nil {
			return nil, err
		}
		snapshots[runStrategyID] = rows
	}
	for _, trader := range traders {
		pending := false
		if trader.RunStrategyVersion > 0 {
			snapshot := snapshots[trader.RunStrategyID][trader.RunStrategyVersion]
			// A missing snapshot cannot prove the running content, so the
			// latest save is reported as pending rather than silently equal.
			pending = snapshot == nil || !store.EqualStrategyConfigs(snapshot.Config, latestConfig)
		}
		canStart, reasons := s.nextStartBlocker(userID, trader, basis, lang)
		affected = append(affected, map[string]any{
			"id":              trader.ID,
			"name":            trader.Name,
			"running_version": trader.RunStrategyVersion,
			"pending":         pending,
			"can_start":       canStart,
			"reasons":         reasons,
			"desired_state":   trader.DesiredState,
			"runtime_status":  trader.RuntimeStatus,
			"is_running":      trader.Running(),
		})
	}
	return affected, nil
}

// affectedForStrategies computes affected_traders for a list of strategies in
// one pass, so the list view shows the same content as the save response.
func (s *Server) affectedForStrategies(userID string, rows []*store.Strategy, configs map[string]*store.StrategyConfig) (map[string][]map[string]any, error) {
	result := make(map[string][]map[string]any, len(rows))
	bound, err := s.store.Trader().List(userID)
	if err != nil {
		return nil, err
	}
	byStrategy := make(map[string]int)
	for _, trader := range bound {
		byStrategy[trader.StrategyID]++
	}
	for _, row := range rows {
		if configs[row.ID] == nil {
			continue
		}
		if byStrategy[row.ID] == 0 {
			result[row.ID] = []map[string]any{}
			continue
		}
		basis := s.livePromptBasis(userID, row.ID, configs[row.ID])
		affected, err := s.strategyAffectedTraders(userID, row.ID, row.Config, basis, configs[row.ID].Language)
		if err != nil {
			return nil, err
		}
		result[row.ID] = affected
	}
	return result, nil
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

	// A bad row is reported beside the list instead of failing every strategy.
	result := make([]gin.H, 0, len(strategies))
	invalid := make([]gin.H, 0)
	configs := make(map[string]*store.StrategyConfig, len(strategies))
	valid := make([]*store.Strategy, 0, len(strategies))
	for _, st := range strategies {
		config, err := store.ParseStrategyConfigV2([]byte(st.Config))
		if err != nil {
			invalid = append(invalid, gin.H{
				"id":   st.ID,
				"name": st.Name,
				"code": "STRATEGY_CONFIG_INVALID",
			})
			continue
		}
		configs[st.ID] = config
		valid = append(valid, st)
	}
	affected, err := s.affectedForStrategies(userID, valid, configs)
	if err != nil {
		SafeInternalError(c, "Failed to compute affected traders", err)
		return
	}
	for _, st := range valid {
		result = append(result, gin.H{
			"id":               st.ID,
			"name":             st.Name,
			"description":      st.Description,
			"is_default":       st.IsDefault,
			"config":           configs[st.ID],
			"version":          st.Version,
			"affected_traders": affected[st.ID],
			"created_at":       st.CreatedAt,
			"updated_at":       st.UpdatedAt,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"strategies":         result,
		"invalid_strategies": invalid,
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
	affected, err := s.strategyAffectedTraders(userID, strategy.ID, strategy.Config,
		s.livePromptBasis(userID, strategy.ID, config), config.Language)
	if err != nil {
		SafeInternalError(c, "Failed to compute affected traders", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"id":               strategy.ID,
		"name":             strategy.Name,
		"description":      strategy.Description,
		"is_default":       strategy.IsDefault,
		"config":           config,
		"version":          strategy.Version,
		"affected_traders": affected,
		"created_at":       strategy.CreatedAt,
		"updated_at":       strategy.UpdatedAt,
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
		"id":               strategy.ID,
		"version":          strategy.Version,
		"affected_traders": []map[string]any{},
		"message":          "Strategy created successfully",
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
		Name            string          `json:"name"`
		Description     string          `json:"description"`
		Config          json.RawMessage `json:"config"` // raw JSON so we can merge
		ExpectedVersion int64           `json:"expected_version"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		SafeBadRequest(c, "Invalid request parameters")
		return
	}

	if req.ExpectedVersion <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":           "expected_version is required to update a strategy",
			"code":            "STRATEGY_EXPECTED_VERSION_REQUIRED",
			"error_key":       "STRATEGY_EXPECTED_VERSION_REQUIRED",
			"current_version": existing.Version,
		})
		return
	}

	// An old page must not overwrite a newer save. The comparison happens
	// before anything is written; the conditional UPDATE repeats it.
	if req.ExpectedVersion != existing.Version {
		c.JSON(http.StatusConflict, gin.H{
			"error":           "Strategy was saved by someone else; reload before saving",
			"code":            "STRATEGY_VERSION_CONFLICT",
			"error_key":       "STRATEGY_VERSION_CONFLICT",
			"current_version": existing.Version,
		})
		return
	}

	// Start with the existing config as base — preserves all unmentioned fields.
	var mergedConfig store.StrategyConfig
	if err := json.Unmarshal([]byte(existing.Config), &mergedConfig); err != nil {
		// A corrupt row is never merged onto an empty config: that would
		// silently replace the stored content.
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":     fmt.Sprintf("strategy %s has an invalid config", existing.ID),
			"code":      "STRATEGY_CONFIG_INVALID",
			"error_key": "STRATEGY_CONFIG_INVALID",
		})
		return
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

	// One conditional write opens the new revision; a concurrent save that won
	// the race leaves the database untouched and is reported as a conflict.
	version, err := s.store.Strategy().SaveVersion(strategy, existing.Version)
	if errors.Is(err, store.ErrStrategyVersionConflict) {
		c.JSON(http.StatusConflict, gin.H{
			"error":           "Strategy was saved by someone else; reload before saving",
			"code":            "STRATEGY_VERSION_CONFLICT",
			"error_key":       "STRATEGY_VERSION_CONFLICT",
			"current_version": existing.Version,
		})
		return
	}
	if err != nil {
		SafeInternalError(c, "Failed to update strategy", err)
		return
	}
	strategy.Version = version

	// Validate merged configuration and collect warnings
	warnings := validateStrategyConfig(&mergedConfig)
	warnings = append(warnings, store.StrategyClampWarnings(beforeClamp, mergedConfig, mergedConfig.Language)...)
	if strategyRequiresAIPrompt(&mergedConfig) {
		warnings = append(warnings, strategyTokenWarnings(estimate, mergedConfig.Language)...)
		warnings = append(warnings, estimate.Notices...)
	}

	affected, err := s.strategyAffectedTraders(userID, strategyID, string(configJSON), basis, mergedConfig.Language)
	if err != nil {
		SafeInternalError(c, "Failed to compute affected traders", err)
		return
	}
	response := gin.H{
		"message":          "Strategy updated successfully",
		"version":          version,
		"affected_traders": affected,
	}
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
		Name     string `json:"name" binding:"required"`
		TraderID string `json:"trader_id"` // switch only this trader's pending binding to the copy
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

	response := gin.H{
		"id":      newID,
		"version": int64(1),
		"message": "Strategy duplicated successfully",
	}
	if strings.TrimSpace(req.TraderID) != "" {
		// A copy is a new strategy: only the chosen trader's pending binding
		// follows it, and only after the copy proved readable.
		if _, err := s.store.Strategy().Get(userID, newID); err != nil {
			SafeInternalError(c, "Failed to read the copy", err)
			return
		}
		if err := s.store.Trader().UpdateStrategyBinding(userID, strings.TrimSpace(req.TraderID), newID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": SanitizeError(err, "Failed to switch the trader to the copy")})
			return
		}
		response["switched_trader_id"] = strings.TrimSpace(req.TraderID)
	}
	c.JSON(http.StatusOK, response)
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
