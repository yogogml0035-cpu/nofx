package manager

import (
	"context"
	"fmt"
	"nofx/kernel"
	"nofx/logger"
	"nofx/mcp"
	"nofx/store"
	"nofx/trader"
	"strings"
	"sync"
	"time"
)

func traderLogTag(traderID, traderName string) string {
	if traderName != "" {
		return fmt.Sprintf("[trader_id=%s trader_name=%s]", traderID, traderName)
	}
	return fmt.Sprintf("[trader_id=%s]", traderID)
}

type stopKeeper struct {
	at         *trader.AutoTrader
	accountKey string
	stop       chan struct{}
	done       chan struct{}
}

// TraderManager manages multiple trader instances
type TraderManager struct {
	traders                map[string]*trader.AutoTrader        // key: trader ID
	loadErrors             map[string]error                     // key: trader ID, stores last load error
	authorities            map[string]*store.ExecutionAuthority // key: trader ID, its live execution grant
	workspaceRuntimeLookup func(traderID string) (WorkspaceTraderRuntime, bool)
	// adapterFactory builds the separate ungated probe adapter a stopped
	// trader's protection keeper uses. api.NewServer installs it.
	adapterFactory func(ex *store.Exchange, userID string) (trader.Trader, error)
	// keepers tracks each running post-stop keeper and its detached instance.
	keepers             map[string]stopKeeper
	keeperTelemetry     map[string]keeperTelemetryRecord
	keeperGenerationSeq uint64
	keeperNowMs         func() int64
	// recovery hooks allow deterministic mid-recovery stop and deferred history sync verification.
	recoveryReconcileHook   func(traderID string)
	recoveryHistorySyncHook func(ctx context.Context, traderID string) error
	mu                      sync.RWMutex
	// execMu serializes lock, state check and grant so two starts in this
	// process cannot both conclude that an account is free.
	execMu sync.Mutex
}

// NewTraderManager creates a trader manager
func NewTraderManager() *TraderManager {
	return &TraderManager{
		traders:         make(map[string]*trader.AutoTrader),
		loadErrors:      make(map[string]error),
		authorities:     make(map[string]*store.ExecutionAuthority),
		keepers:         make(map[string]stopKeeper),
		keeperTelemetry: make(map[string]keeperTelemetryRecord),
		keeperNowMs:     func() int64 { return time.Now().UTC().UnixMilli() },
	}
}

// GetLoadError returns the last load error for a trader
func (tm *TraderManager) GetLoadError(traderID string) error {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	return tm.loadErrors[traderID]
}

// GetTrader retrieves a trader by ID
func (tm *TraderManager) GetTrader(id string) (*trader.AutoTrader, error) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	t, exists := tm.traders[id]
	if !exists {
		return nil, fmt.Errorf("trader ID '%s' does not exist", id)
	}
	return t, nil
}

// GetAllTraders retrieves all traders
func (tm *TraderManager) GetAllTraders() map[string]*trader.AutoTrader {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	result := make(map[string]*trader.AutoTrader)
	for id, t := range tm.traders {
		result[id] = t
	}
	return result
}

// GetTraderIDs retrieves all trader IDs
func (tm *TraderManager) GetTraderIDs() []string {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	ids := make([]string, 0, len(tm.traders))
	for id := range tm.traders {
		ids = append(ids, id)
	}
	return ids
}

// StartAll starts all traders
func (tm *TraderManager) StartAll() {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	logger.Info("🚀 Starting all traders...")
	for id, t := range tm.traders {
		go func(traderID string, at *trader.AutoTrader) {
			logger.Infof("%s ▶️ Starting trader runtime", traderLogTag(traderID, at.GetName()))
			if err := at.Run(); err != nil {
				logger.Warnf("%s runtime error: %v", traderLogTag(traderID, at.GetName()), err)
			}
		}(id, t)
	}
}

// StopAll stops all traders and any active post-stop protection keepers.
func (tm *TraderManager) StopAll() {
	tm.mu.Lock()
	traders := make([]*trader.AutoTrader, 0, len(tm.traders))
	for _, t := range tm.traders {
		traders = append(traders, t)
	}
	doneChs := make([]chan struct{}, 0, len(tm.keepers))
	for id := range tm.keepers {
		if done := tm.stopKeeperLocked(id); done != nil {
			doneChs = append(doneChs, done)
		}
	}
	tm.mu.Unlock()

	logger.Info("⏹  Stopping all traders...")
	for _, t := range traders {
		t.Stop()
	}
	if len(doneChs) == 0 {
		return
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for _, done := range doneChs {
		select {
		case <-done:
		case <-deadline.C:
			logger.Warnf("⚠️ Post-stop keeper did not finish before StopAll timeout")
			return
		}
	}
}

// GetComparisonData retrieves comparison data
func (tm *TraderManager) GetComparisonData() (map[string]interface{}, error) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	comparison := make(map[string]interface{})
	traders := make([]map[string]interface{}, 0, len(tm.traders))

	for _, t := range tm.traders {
		account, err := t.GetAccountInfo()
		if err != nil {
			continue
		}

		status := t.GetStatus()

		traders = append(traders, map[string]interface{}{
			"trader_id":       t.GetID(),
			"trader_name":     t.GetName(),
			"ai_model":        t.GetAIModel(),
			"exchange":        t.GetExchange(),
			"total_equity":    account["total_equity"],
			"total_pnl":       account["total_pnl"],
			"total_pnl_pct":   account["total_pnl_pct"],
			"position_count":  account["position_count"],
			"margin_used_pct": account["margin_used_pct"],
			"call_count":      status["call_count"],
			"is_running":      status["is_running"],
		})
	}

	comparison["traders"] = traders
	comparison["count"] = len(traders)

	return comparison, nil
}

// RemoveTrader removes a trader from memory (does not affect database)
// Used to force reload when updating trader configuration
// If the trader is running, it will be stopped first
func (tm *TraderManager) RemoveTrader(traderID string) {
	tm.mu.Lock()
	authority := tm.authorities[traderID]
	delete(tm.authorities, traderID)
	keeperDone := tm.stopKeeperLocked(traderID)
	if t, exists := tm.traders[traderID]; exists {
		// Stop the trader if it's running (this ensures the goroutine exits)
		status := t.GetStatus()
		if isRunning, ok := status["is_running"].(bool); ok && isRunning {
			logger.Infof("⏹ Stopping trader %s before removing from memory...", traderID)
			t.Stop()
		}
		delete(tm.traders, traderID)
		logger.Infof("✓ Trader %s removed from memory", traderID)
	}
	tm.mu.Unlock()
	// Give a keeper that was mid-pass a bounded chance to finish before the
	// instance's store can go away; a slow network call never holds removal.
	if keeperDone != nil {
		select {
		case <-keeperDone:
		case <-time.After(5 * time.Second):
			logger.Warnf("⚠️ Post-stop keeper for %s did not finish before removal", traderID)
		}
	}
	// A removed trader no longer holds the account, even when the reload that
	// follows is refused; otherwise the account stays busy until a restart.
	revokeDetachedAuthority(authority, traderID, "trader_removed")
}

// DetachTrader removes a trader from memory and signals it to stop without
// waiting for in-flight network calls. The DB stopped state must already be
// persisted by the caller (model-capability force path, A4-04/P3-2).
func (tm *TraderManager) DetachTrader(traderID string) *trader.AutoTrader {
	tm.mu.Lock()
	authority := tm.authorities[traderID]
	delete(tm.authorities, traderID)
	tm.stopKeeperLocked(traderID)
	var detached *trader.AutoTrader
	if t, exists := tm.traders[traderID]; exists {
		t.RequestStop()
		detached = t
		delete(tm.traders, traderID)
		logger.Infof("✓ Trader %s detached from memory (non-blocking stop signal)", traderID)
	}
	tm.mu.Unlock()
	revokeDetachedAuthority(authority, traderID, "trader_detached")
	return detached
}

func revokeDetachedAuthority(authority *store.ExecutionAuthority, traderID, reason string) {
	if authority == nil {
		return
	}
	if err := authority.Revoke(reason); err != nil {
		logger.Warnf("⚠️ Failed to revoke execution of trader %s: %v", traderID, err)
	}
}

// markTraderStoppedIfRunning persists a stopped state for a trader that was
// removed/skipped by the runtime because its model or exchange is unusable.
func markTraderStoppedIfRunning(st *store.Store, traderCfg *store.Trader, reason string) {
	if st == nil || traderCfg == nil || traderCfg.DesiredState != store.TraderDesiredRunning {
		return
	}
	if err := st.Trader().MarkStopped(traderCfg.UserID, traderCfg.ID, reason); err != nil {
		logger.Warnf("⚠️ Failed to persist stopped state for trader %s: %v", traderCfg.ID, err)
	}
}

// ReloadTradersUsingModels hot-swaps the AI client of every loaded trader bound
// to one of the given model ids. Running traders are not stopped: the next
// decision cycle reads the new client. If an in-place swap fails (for example a
// stale model row), that trader falls back to the legacy remove+reload path.
func (tm *TraderManager) ReloadTradersUsingModels(st *store.Store, userID string, aiModelIDs []string) error {
	if st == nil || len(aiModelIDs) == 0 {
		return nil
	}
	modelIDs := make([]string, 0, len(aiModelIDs))
	seenModels := make(map[string]struct{}, len(aiModelIDs))
	for _, modelID := range aiModelIDs {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" {
			continue
		}
		if _, ok := seenModels[modelID]; ok {
			continue
		}
		seenModels[modelID] = struct{}{}
		modelIDs = append(modelIDs, modelID)
	}

	fallback := make(map[string]struct{})
	needsLoad := false
	for _, modelID := range modelIDs {
		model, err := st.AIModel().GetOwned(userID, modelID)
		traders, listErr := st.Trader().ListByAIModelID(userID, modelID)
		if listErr != nil {
			return fmt.Errorf("failed to list traders for model %s: %w", modelID, listErr)
		}
		if err != nil || !model.Enabled {
			// A deleted/disabled model cannot keep a running trader alive; use the
			// legacy remove+reload path, which skips disabled models. Persist the
			// stopped state so a DB-only list cannot keep showing "running".
			reason := store.TraderStopReasonModelDisabled
			if err != nil {
				reason = store.TraderStopReasonModelDeleted
				logger.Warnf("⚠️ Cannot reload model %s for in-place AI client swap: %v", modelID, err)
			} else {
				logger.Infof("ℹ️ Model %s is disabled; traders bound to it will be removed from memory", modelID)
			}
			for _, traderCfg := range traders {
				if traderCfg != nil {
					if markErr := st.Trader().MarkStopped(userID, traderCfg.ID, reason); markErr != nil {
						logger.Warnf("⚠️ Failed to persist stopped state for trader %s: %v", traderCfg.ID, markErr)
					}
					fallback[traderCfg.ID] = struct{}{}
				}
			}
			continue
		}
		for _, traderCfg := range traders {
			if traderCfg == nil {
				continue
			}
			tm.mu.RLock()
			instance, loaded := tm.traders[traderCfg.ID]
			tm.mu.RUnlock()
			if !loaded || instance == nil {
				// A bound trader may have been removed while its model was
				// disabled. Re-enabling the model must load it back in stopped
				// state; the MarkStopped above already recorded the stop.
				needsLoad = true
				continue
			}
			if err := instance.ReloadAIModel(model); err != nil {
				logger.Warnf("⚠️ In-place AI client reload failed for trader %s, falling back to restart: %v", traderCfg.ID, err)
				fallback[traderCfg.ID] = struct{}{}
				continue
			}
			logger.Infof("🔄 Trader %s AI client hot-reloaded for model %s (context=%d, max_output=%d)",
				traderCfg.ID, modelID, model.Capability().ContextWindow, model.Capability().MaxOutputTokens)
		}
	}
	if len(fallback) == 0 && !needsLoad {
		return nil
	}
	for traderID := range fallback {
		logger.Infof("🔄 Removing trader %s from memory to reload with new AI model config", traderID)
		tm.removeTraderKeepingProtection(st, userID, traderID)
	}
	return tm.LoadUserTradersFromStore(st, userID)
}

// LoadUserTradersFromStore loads traders from store for a specific user to memory
// and restores, under a fresh execution epoch, the ones that were flagged running.
func (tm *TraderManager) LoadUserTradersFromStore(st *store.Store, userID string) error {
	candidates, err := tm.loadUserTraders(st, userID, "")
	if err != nil {
		return err
	}
	tm.restoreDesiredRunning(st, candidates)
	return nil
}

// AdoptUserTraderFromStore loads one trader on the last saved version of its
// strategy, pins that version as its run snapshot and returns the instance.
// It is the only load that adopts a new version; the caller persists the batch
// with the returned reference. Other traders of the user are loaded into
// memory but not restored; their restore candidates are discarded.
func (tm *TraderManager) AdoptUserTraderFromStore(st *store.Store, userID, traderID string) (*trader.AutoTrader, error) {
	tm.RemoveTrader(traderID)
	if _, err := tm.loadUserTraders(st, userID, traderID); err != nil {
		return nil, err
	}
	// A skipped trader (unusable model or exchange) was persisted stopped by
	// the load and has no instance; the caller reports the binding problem.
	instance, err := tm.GetTrader(traderID)
	if err != nil {
		return nil, nil
	}
	return instance, nil
}

// loadUserTraders loads every trader of the user that is not in memory yet.
// adoptTraderID, when not empty, is loaded on the last saved strategy version
// instead of its adopted snapshot (an explicit start).
func (tm *TraderManager) loadUserTraders(st *store.Store, userID, adoptTraderID string) ([]restoreCandidate, error) {
	if st != nil {
		if missing, err := st.MissingMigrations(); err != nil {
			return nil, fmt.Errorf("verify migrations before loading traders: %w", err)
		} else if len(missing) > 0 {
			return nil, fmt.Errorf("cannot enter recovery before migrations complete: missing %v", missing)
		}
	}
	tm.mu.Lock()
	defer tm.mu.Unlock()

	// Get all traders for the specified user
	traders, err := st.Trader().List(userID)
	if err != nil {
		return nil, fmt.Errorf("failed to get trader list for user %s: %w", userID, err)
	}

	logger.Infof("📋 Loading trader configurations for user %s: %d traders", userID, len(traders))

	// Get AI model and exchange lists (query only once outside loop)
	aiModels, err := st.AIModel().List(userID)
	if err != nil {
		logger.Infof("⚠️ Failed to get AI model config for user %s: %v", userID, err)
		return nil, fmt.Errorf("failed to get AI model config: %w", err)
	}

	exchanges, err := st.Exchange().List(userID)
	if err != nil {
		logger.Infof("⚠️ Failed to get exchange config for user %s: %v", userID, err)
		return nil, fmt.Errorf("failed to get exchange config: %w", err)
	}
	// AC-08: reconcile stop-pending marks before anything can restore. Marks
	// the database now confirms (intent stopped), marks a newer batch has
	// superseded, or marks whose trader is gone are cleared; a mark of our own
	// for the current running batch stays and blocks the restore.
	tm.reconcileStopPendingMarks(st, userID, traders, exchanges)

	// Load configuration for each trader
	var candidates []restoreCandidate
	for _, traderCfg := range traders {
		// Check if this trader is already loaded
		if _, exists := tm.traders[traderCfg.ID]; exists {
			// Trader already loaded - this is normal, no need to log
			continue
		}

		// Find AI model config from already queried list
		var aiModelCfg *store.AIModel
		for _, model := range aiModels {
			if model.ID == traderCfg.AIModelID {
				aiModelCfg = model
				break
			}
		}
		if aiModelCfg == nil {
			for _, model := range aiModels {
				if model.Provider == traderCfg.AIModelID {
					aiModelCfg = model
					break
				}
			}
		}

		if aiModelCfg == nil {
			logger.Infof("⚠️ AI model %s for trader %s does not exist, skipping", traderCfg.AIModelID, traderCfg.Name)
			markTraderStoppedIfRunning(st, traderCfg, store.TraderStopReasonModelMissing)
			continue
		}

		if !aiModelCfg.Enabled {
			logger.Infof("⚠️ AI model %s for trader %s is not enabled, skipping", traderCfg.AIModelID, traderCfg.Name)
			markTraderStoppedIfRunning(st, traderCfg, store.TraderStopReasonModelDisabled)
			continue
		}

		// Find exchange config from already queried list
		var exchangeCfg *store.Exchange
		for _, exchange := range exchanges {
			if exchange.ID == traderCfg.ExchangeID {
				exchangeCfg = exchange
				break
			}
		}

		if exchangeCfg == nil {
			logger.Infof("⚠️ Exchange %s for trader %s does not exist, skipping", traderCfg.ExchangeID, traderCfg.Name)
			markTraderStoppedIfRunning(st, traderCfg, store.TraderStopReasonExchangeMissing)
			continue
		}

		if !exchangeCfg.Enabled {
			logger.Infof("⚠️ Exchange %s for trader %s is not enabled, skipping", traderCfg.ExchangeID, traderCfg.Name)
			markTraderStoppedIfRunning(st, traderCfg, store.TraderStopReasonExchangeDisabled)
			continue
		}

		// Use existing method to load trader
		logger.Infof("📦 Loading trader %s (AI Model: %s, Exchange: %s/%s, Strategy ID: %s)", traderCfg.Name, aiModelCfg.Provider, exchangeCfg.ExchangeType, exchangeCfg.AccountName, traderCfg.StrategyID)
		candidate, err := tm.addTraderFromStore(traderCfg, aiModelCfg, exchangeCfg, st, traderCfg.ID == adoptTraderID)
		if err != nil {
			logger.Warnf("%s failed to load trader: %v", traderLogTag(traderCfg.ID, traderCfg.Name), err)
			// Save error for later retrieval
			tm.loadErrors[traderCfg.ID] = err
		} else {
			// Clear any previous error on success
			delete(tm.loadErrors, traderCfg.ID)
		}
		if candidate != nil {
			candidates = append(candidates, *candidate)
		}
	}

	return candidates, nil
}

// LoadTradersFromStore loads all traders from store to memory (new API) and
// restores, under a fresh execution epoch, the ones that were flagged running.
func (tm *TraderManager) LoadTradersFromStore(st *store.Store) error {
	candidates, err := tm.loadTraders(st)
	if err != nil {
		return err
	}
	tm.restoreDesiredRunning(st, candidates)
	return nil
}

func (tm *TraderManager) loadTraders(st *store.Store) ([]restoreCandidate, error) {
	if st != nil {
		if missing, err := st.MissingMigrations(); err != nil {
			return nil, fmt.Errorf("verify migrations before loading traders: %w", err)
		} else if len(missing) > 0 {
			return nil, fmt.Errorf("cannot enter recovery before migrations complete: missing %v", missing)
		}
	}
	tm.mu.Lock()
	defer tm.mu.Unlock()

	// Get all users
	userIDs, err := st.User().GetAllIDs()
	if err != nil {
		return nil, fmt.Errorf("failed to get user list: %w", err)
	}

	logger.Infof("📋 Found %d users, loading all trader configurations...", len(userIDs))

	var allTraders []*store.Trader
	for _, userID := range userIDs {
		// Get traders for each user
		traders, err := st.Trader().List(userID)
		if err != nil {
			logger.Infof("⚠️ Failed to get traders for user %s: %v", userID, err)
			continue
		}
		logger.Infof("📋 User %s: %d traders", userID, len(traders))
		allTraders = append(allTraders, traders...)
	}

	logger.Infof("📋 Total loaded trader configurations: %d", len(allTraders))

	// Get AI model and exchange configs for each trader
	var candidates []restoreCandidate
	for _, traderCfg := range allTraders {
		// Get AI model config
		aiModels, err := st.AIModel().List(traderCfg.UserID)
		if err != nil {
			logger.Infof("⚠️  Failed to get AI model config: %v", err)
			continue
		}

		var aiModelCfg *store.AIModel
		// Prioritize exact match on model.ID
		for _, model := range aiModels {
			if model.ID == traderCfg.AIModelID {
				aiModelCfg = model
				break
			}
		}
		// If no exact match, try matching provider (for backward compatibility)
		if aiModelCfg == nil {
			for _, model := range aiModels {
				if model.Provider == traderCfg.AIModelID {
					aiModelCfg = model
					logger.Infof("⚠️  Trader %s using legacy provider match: %s -> %s", traderCfg.Name, traderCfg.AIModelID, model.ID)
					break
				}
			}
		}

		if aiModelCfg == nil {
			logger.Infof("⚠️  AI model %s for trader %s does not exist, skipping", traderCfg.AIModelID, traderCfg.Name)
			markTraderStoppedIfRunning(st, traderCfg, store.TraderStopReasonModelMissing)
			continue
		}

		if !aiModelCfg.Enabled {
			logger.Infof("⚠️  AI model %s for trader %s is not enabled, skipping", traderCfg.AIModelID, traderCfg.Name)
			markTraderStoppedIfRunning(st, traderCfg, store.TraderStopReasonModelDisabled)
			continue
		}

		// Get exchange config
		exchanges, err := st.Exchange().List(traderCfg.UserID)
		if err != nil {
			logger.Infof("⚠️  Failed to get exchange config: %v", err)
			continue
		}

		var exchangeCfg *store.Exchange
		for _, exchange := range exchanges {
			if exchange.ID == traderCfg.ExchangeID {
				exchangeCfg = exchange
				break
			}
		}

		if exchangeCfg == nil {
			logger.Infof("⚠️  Exchange %s for trader %s does not exist, skipping", traderCfg.ExchangeID, traderCfg.Name)
			markTraderStoppedIfRunning(st, traderCfg, store.TraderStopReasonExchangeMissing)
			continue
		}

		if !exchangeCfg.Enabled {
			logger.Infof("⚠️  Exchange %s for trader %s is not enabled, skipping", traderCfg.ExchangeID, traderCfg.Name)
			markTraderStoppedIfRunning(st, traderCfg, store.TraderStopReasonExchangeDisabled)
			continue
		}

		// Add to TraderManager (strategy config loaded below for AutoTraderConfig)
		candidate, err := tm.addTraderFromStore(traderCfg, aiModelCfg, exchangeCfg, st, false)
		if err != nil {
			logger.Warnf("%s failed to add trader: %v", traderLogTag(traderCfg.ID, traderCfg.Name), err)
			continue
		}
		if candidate != nil {
			candidates = append(candidates, *candidate)
		}
	}

	logger.Infof("✓ Successfully loaded %d traders to memory", len(tm.traders))
	return candidates, nil
}

// resolveRunStrategy decides which strategy config an instance runs. An
// explicit start (adopt) takes the last saved version and pins it as an
// immutable snapshot. Every other load (restore, rename, model-protocol
// reload) reads the snapshot its run batch adopted, so a save never reaches a
// running trader. A runner whose adopted version cannot be read is restricted
// and gets no instance; a stopped trader without a snapshot is loaded on the
// latest saved config because nothing of it is running.
func (tm *TraderManager) resolveRunStrategy(traderCfg *store.Trader, st *store.Store, adopt bool) (*store.Strategy, *store.StrategyConfig, store.RunStrategyRef, error) {
	if adopt {
		row, err := st.Strategy().Get(traderCfg.UserID, traderCfg.StrategyID)
		if err != nil {
			return nil, nil, store.RunStrategyRef{}, fmt.Errorf("failed to load strategy %s for trader %s: %w", traderCfg.StrategyID, traderCfg.Name, err)
		}
		snapshot, err := st.Strategy().Adopt(traderCfg.UserID, row.ID)
		if err != nil {
			return nil, nil, store.RunStrategyRef{}, fmt.Errorf("failed to adopt strategy %s for trader %s: %w", row.ID, traderCfg.Name, err)
		}
		config, err := store.ParseStrategyConfigV2([]byte(snapshot.Config))
		if err != nil {
			return nil, nil, store.RunStrategyRef{}, fmt.Errorf("failed to parse strategy config for trader %s: %w", traderCfg.Name, err)
		}
		row.Config = snapshot.Config
		return row, config, store.RunStrategyRef{ID: row.ID, Version: snapshot.Version}, nil
	}
	if traderCfg.RunStrategyVersion > 0 {
		snapshot, err := st.Strategy().RunSnapshot(traderCfg.UserID, traderCfg.RunStrategyID, traderCfg.RunStrategyVersion)
		if err == nil {
			if config, parseErr := store.ParseStrategyConfigV2([]byte(snapshot.Config)); parseErr == nil {
				return &store.Strategy{
					ID: snapshot.StrategyID, UserID: snapshot.UserID, Config: snapshot.Config, Version: snapshot.Version,
				}, config, store.RunStrategyRef{ID: snapshot.StrategyID, Version: snapshot.Version}, nil
			}
		}
	}
	if traderCfg.DesiredState == store.TraderDesiredRunning {
		// No adopted version can be proven for a runner: the latest saved
		// config must not stand in for it (S5a, Migration Plan 1).
		logger.Warnf("%s ⛔ no adopted strategy version can be proven; the trader is restricted until an explicit start",
			traderLogTag(traderCfg.ID, traderCfg.Name))
		if st != nil {
			_ = st.Trader().MarkRestricted(traderCfg.UserID, traderCfg.ID, store.TraderStopReasonStrategyVersionUnproven)
			accountKey := ""
			if ex, exErr := st.Exchange().GetByID(traderCfg.UserID, traderCfg.ExchangeID); exErr == nil && ex != nil {
				accountKey = strings.TrimSpace(ex.AccountKey)
			}
			tm.recordRestrictedRecovery(st, traderCfg, accountKey, nextRecoveryEpoch(st, traderCfg.ID, accountKey), store.TraderStopReasonStrategyVersionUnproven)
			if accountKey != "" {
				_, _ = st.Recovery().UpsertOpenConflict(&store.RecoveryConflict{
					AccountKey:             accountKey,
					UserID:                 traderCfg.UserID,
					ConflictKind:           store.RecoveryConflictVersionUnverified,
					Reason:                 store.TraderStopReasonStrategyVersionUnproven,
					Impact:                 traderCfg.ID + ":new_risk",
					AutonomousWritesPaused: true,
					CandidateTraderIDs:     []string{traderCfg.ID},
				})
			}
		}
		return nil, nil, store.RunStrategyRef{}, nil
	}
	if traderCfg.StrategyID == "" {
		return nil, nil, store.RunStrategyRef{}, fmt.Errorf("trader %s has no strategy configured", traderCfg.Name)
	}
	row, err := st.Strategy().Get(traderCfg.UserID, traderCfg.StrategyID)
	if err != nil {
		return nil, nil, store.RunStrategyRef{}, fmt.Errorf("failed to load strategy %s for trader %s: %w", traderCfg.StrategyID, traderCfg.Name, err)
	}
	config, err := store.ParseStrategyConfigV2([]byte(row.Config))
	if err != nil {
		return nil, nil, store.RunStrategyRef{}, fmt.Errorf("failed to parse strategy config for trader %s: %w", traderCfg.Name, err)
	}
	return row, config, store.RunStrategyRef{ID: row.ID, Version: row.Version}, nil
}

// PrepareAdoptedTrader builds an adopted trader instance on the latest saved
// strategy version without removing or stopping the currently registered
// instance. Call InstallAdoptedTrader after handover/authority checks commit.
func (tm *TraderManager) PrepareAdoptedTrader(st *store.Store, userID, traderID string) (*trader.AutoTrader, error) {
	if st != nil {
		if missing, err := st.MissingMigrations(); err != nil {
			return nil, fmt.Errorf("verify migrations before loading trader: %w", err)
		} else if len(missing) > 0 {
			return nil, fmt.Errorf("cannot enter recovery before migrations complete: missing %v", missing)
		}
	}
	fullCfg, err := st.Trader().GetFullConfig(userID, traderID)
	if err != nil {
		return nil, err
	}
	if fullCfg == nil || fullCfg.Trader == nil || fullCfg.AIModel == nil || !fullCfg.AIModel.Enabled ||
		fullCfg.Exchange == nil || !fullCfg.Exchange.Enabled {
		return nil, nil
	}
	at, _, _, err := tm.buildTraderFromStore(fullCfg.Trader, fullCfg.AIModel, fullCfg.Exchange, st, true)
	if err != nil {
		return nil, err
	}
	return at, nil
}

// InstallAdoptedTrader swaps the loaded instance for traderID after handover
// checks succeed, stops any keeper for that trader, and returns the previous
// instance so the caller can stop it outside manager locks.
func (tm *TraderManager) InstallAdoptedTrader(traderID string, at *trader.AutoTrader) (*trader.AutoTrader, []chan struct{}) {
	tm.mu.Lock()
	prev := tm.traders[traderID]
	tm.traders[traderID] = at
	delete(tm.loadErrors, traderID)
	var dones []chan struct{}
	if done := tm.stopKeeperLocked(traderID); done != nil {
		dones = append(dones, done)
	}
	tm.mu.Unlock()
	return prev, dones
}

// buildTraderFromStore constructs an AutoTrader from DB rows without mutating
// tm.traders, so callers can defer swapping out a live trader until commit.
func (tm *TraderManager) buildTraderFromStore(traderCfg *store.Trader, aiModelCfg *store.AIModel, exchangeCfg *store.Exchange, st *store.Store, adopt bool) (*trader.AutoTrader, *store.Strategy, *store.StrategyConfig, error) {
	strategyRow, strategyConfig, strategyRef, err := tm.resolveRunStrategy(traderCfg, st, adopt)
	if err != nil {
		return nil, nil, nil, err
	}
	if strategyConfig == nil {
		// The adopted version cannot be proven: the row was restricted and no
		// instance is built, so the latest saved config is never used as a stand-in.
		return nil, nil, nil, nil
	}
	logger.Infof("✓ Trader %s loaded strategy %s version %d", traderCfg.Name, strategyRef.ID, strategyRef.Version)

	// Build AutoTraderConfig (strategy config passed for the StrategyEngine)
	traderConfig := trader.AutoTraderConfig{
		ID:               traderCfg.ID,
		Name:             traderCfg.Name,
		AIModel:          aiModelCfg.Provider,
		AIModelID:        aiModelCfg.ID,
		Exchange:         exchangeCfg.ExchangeType, // Exchange type: binance/bybit/okx/etc
		ExchangeID:       exchangeCfg.ID,           // Exchange account UUID (for multi-account)
		BinanceAPIKey:    "",
		BinanceSecretKey: "",
		UseQwen:          aiModelCfg.Provider == "qwen",
		DeepSeekKey:      "",
		QwenKey:          "",
		CustomAPIURL:     aiModelCfg.CustomAPIURL,
		CustomModelName:  aiModelCfg.CustomModelName,
		APIProtocol:      mcp.APIProtocol(aiModelCfg.APIProtocol),
		ReasoningEffort:  aiModelCfg.ReasoningEffort,
		ContextWindow:    aiModelCfg.ContextWindow,
		MaxOutputTokens:  aiModelCfg.MaxOutputTokens,
		ScanInterval:     time.Duration(traderCfg.ScanIntervalMinutes) * time.Minute,
		InitialBalance:   traderCfg.InitialBalance,
		IsCrossMargin:    traderCfg.IsCrossMargin,
		StrategyConfig:   strategyConfig,
		StrategyRef:      strategyRef,
		ModelRevision:    trader.ModelRevisionOf(aiModelCfg),
	}

	logger.Infof("📊 Loading trader %s: ScanIntervalMinutes=%d (from DB), ScanInterval=%v",
		traderCfg.Name, traderCfg.ScanIntervalMinutes, traderConfig.ScanInterval)

	// Set API keys based on exchange type (convert EncryptedString to string)
	switch exchangeCfg.ExchangeType {
	case "binance":
		traderConfig.BinanceAPIKey = string(exchangeCfg.APIKey)
		traderConfig.BinanceSecretKey = string(exchangeCfg.SecretKey)
	case "bybit":
		traderConfig.BybitAPIKey = string(exchangeCfg.APIKey)
		traderConfig.BybitSecretKey = string(exchangeCfg.SecretKey)
	case "okx":
		traderConfig.OKXAPIKey = string(exchangeCfg.APIKey)
		traderConfig.OKXSecretKey = string(exchangeCfg.SecretKey)
		traderConfig.OKXPassphrase = string(exchangeCfg.Passphrase)
	case "bitget":
		traderConfig.BitgetAPIKey = string(exchangeCfg.APIKey)
		traderConfig.BitgetSecretKey = string(exchangeCfg.SecretKey)
		traderConfig.BitgetPassphrase = string(exchangeCfg.Passphrase)
	case "gate":
		traderConfig.GateAPIKey = string(exchangeCfg.APIKey)
		traderConfig.GateSecretKey = string(exchangeCfg.SecretKey)
	case "kucoin":
		traderConfig.KuCoinAPIKey = string(exchangeCfg.APIKey)
		traderConfig.KuCoinSecretKey = string(exchangeCfg.SecretKey)
		traderConfig.KuCoinPassphrase = string(exchangeCfg.Passphrase)
	case "aster":
		traderConfig.AsterUser = exchangeCfg.AsterUser
		traderConfig.AsterSigner = exchangeCfg.AsterSigner
		traderConfig.AsterPrivateKey = string(exchangeCfg.AsterPrivateKey)
	case "lighter":
		traderConfig.LighterPrivateKey = string(exchangeCfg.LighterPrivateKey)
		traderConfig.LighterWalletAddr = exchangeCfg.LighterWalletAddr
		traderConfig.LighterAPIKeyPrivateKey = string(exchangeCfg.LighterAPIKeyPrivateKey)
		traderConfig.LighterAPIKeyIndex = exchangeCfg.LighterAPIKeyIndex
		traderConfig.LighterTestnet = exchangeCfg.Testnet
	case "indodax":
		traderConfig.IndodaxAPIKey = string(exchangeCfg.APIKey)
		traderConfig.IndodaxSecretKey = string(exchangeCfg.SecretKey)
	}

	// Set API keys based on AI model (convert EncryptedString to string)
	switch aiModelCfg.Provider {
	case "qwen":
		traderConfig.QwenKey = string(aiModelCfg.APIKey)
	case "deepseek":
		traderConfig.DeepSeekKey = string(aiModelCfg.APIKey)
	default:
		// For other providers (grok, openai, claude, gemini, kimi, etc.), use CustomAPIKey
		traderConfig.CustomAPIKey = string(aiModelCfg.APIKey)
	}

	// Create trader instance
	at, err := trader.NewAutoTrader(traderConfig, st, traderCfg.UserID)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to create trader: %w", err)
	}
	if key := strings.TrimSpace(exchangeCfg.AccountKey); key != "" {
		at.SetAccountKey(key)
	}
	armDenyByDefault(at, traderCfg.ID)
	// A4-03/A5-02/F1: restore the persisted last real prompt budget only when it
	// was measured against the exact strategy/model configuration now loaded.
	// Seeding a stale observation would create a fake lower bound for the new
	// configuration and could block a legitimate model shrink.
	if traderCfg.LastPromptConfigHash != "" && traderCfg.LastPromptConfigHash == at.PromptConfigFingerprint() {
		at.SeedPromptBudget(traderCfg.LastPromptInputTokens, traderCfg.LastPromptOutputBudget, traderCfg.LastPromptConfigHash)
	}

	// Set custom prompt (if exists)
	if traderCfg.CustomPrompt != "" {
		at.SetCustomPrompt(traderCfg.CustomPrompt)
		at.SetOverrideBasePrompt(traderCfg.OverrideBasePrompt)
		if traderCfg.OverrideBasePrompt {
			logger.Infof("✓ Set custom trading strategy prompt (overriding base prompt)")
		} else {
			logger.Infof("✓ Set custom trading strategy prompt (supplementing base prompt)")
		}
	}
	return at, strategyRow, strategyConfig, nil
}

// addTraderFromStore internal method: adds trader from store configuration. A
// trader flagged running is returned as a restore candidate; it is not run here.
// adopt loads the last saved strategy version (an explicit start) instead of
// the adopted snapshot, and never produces a restore candidate: the caller
// starts the adopted instance itself.
func (tm *TraderManager) addTraderFromStore(traderCfg *store.Trader, aiModelCfg *store.AIModel, exchangeCfg *store.Exchange, st *store.Store, adopt bool) (*restoreCandidate, error) {
	if _, exists := tm.traders[traderCfg.ID]; exists {
		return nil, fmt.Errorf("trader ID '%s' already exists", traderCfg.ID)
	}
	at, strategyRow, strategyConfig, err := tm.buildTraderFromStore(traderCfg, aiModelCfg, exchangeCfg, st, adopt)
	if err != nil {
		return nil, err
	}
	if at == nil || strategyConfig == nil {
		return nil, nil
	}

	tm.traders[traderCfg.ID] = at
	logger.Infof("✓ Trader '%s' (%s + %s/%s) loaded to memory", traderCfg.Name, aiModelCfg.Provider, exchangeCfg.ExchangeType, exchangeCfg.AccountName)

	// Restore a trader that wants to run. Re-check the start gate: DB
	// configuration can change while the trader is not in memory, and an
	// auto-started blocked config would fail every decision cycle.
	if traderCfg.DesiredState == store.TraderDesiredRunning && !adopt {
		// A4-03: include the trader's DB positions/orders (each position renders
		// its own market block) so a restart gate cannot pass a prompt the first
		// runtime cycle rejects.
		live := kernel.ConservativePromptLiveContext(store.MaxPositions)
		if st != nil {
			if loaded, err := kernel.LoadTraderLivePromptContext(st, traderCfg.ID); err == nil {
				live = loaded
			} else {
				logger.Warnf("%s ⚠️ Failed to load live positions for auto-start gate; using conservative upper bound: %v",
					traderLogTag(traderCfg.ID, traderCfg.Name), err)
			}
		}
		gate := kernel.CheckStrategyTokenGateWithContext(&store.TraderFullConfig{
			Trader:   traderCfg,
			AIModel:  aiModelCfg,
			Exchange: exchangeCfg,
			Strategy: strategyRow,
		}, &live, traderCfg.LastPromptInputTokens, traderCfg.LastPromptConfigHash)
		if gate.Blocked {
			logger.Warnf("%s ⛔ Auto-start blocked by token gate: %s", traderLogTag(traderCfg.ID, traderCfg.Name), gate.Reason)
			if st != nil {
				_ = st.Trader().MarkStopped(traderCfg.UserID, traderCfg.ID, store.TraderStopReasonTokenGate+": "+gate.Reason)
			}
			return nil, nil
		}
		if st != nil {
			if err := st.Trader().MarkRecovering(traderCfg.UserID, traderCfg.ID); err != nil {
				logger.Warnf("%s ⚠️ Failed to record the recovering state: %v",
					traderLogTag(traderCfg.ID, traderCfg.Name), err)
			}
		}
		logger.Infof("%s 🔄 Trader was running before shutdown; restoring under a fresh execution epoch", traderLogTag(traderCfg.ID, traderCfg.Name))
		// A fresh decision instance replaces any post-stop keeper of the same
		// trader; a stopped instance keeps the keeper running.
		tm.stopKeeperLocked(traderCfg.ID)
		return &restoreCandidate{cfg: traderCfg, at: at}, nil
	}

	if traderCfg.DesiredState == store.TraderDesiredStopped && !adopt && st != nil {
		return &restoreCandidate{cfg: traderCfg, at: at}, nil
	}

	return nil, nil
}
