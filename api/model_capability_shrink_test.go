package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"nofx/store"
)

// modelPayloadForce builds a model update payload with the explicit A3-01 force
// opt-in.
func modelPayloadForce(modelID string, contextWindow, maxOutputTokens *int, force bool) string {
	raw := modelPayload(modelID, contextWindow, maxOutputTokens)
	var body map[string]any
	_ = json.Unmarshal([]byte(raw), &body)
	body["force"] = force
	out, _ := json.Marshal(body)
	return string(out)
}

func createRunningLargeTrader(t *testing.T, s *Server, traderID, modelID, strategyID string, exchangeID ...string) {
	t.Helper()
	createHotTrader(t, s, traderID, modelID, exchangeID...)
	record, err := s.store.Trader().GetByID(traderID)
	require.NoError(t, err)
	record.StrategyID = strategyID
	require.NoError(t, s.store.Trader().Update(record))
	adoptHotTrader(t, s, traderID)
	loadHotTraders(t, s)
	waitTraderRunning(t, s, traderID)
}

func TestModelCapabilityShrinkBlocksRunningTraderByDefault(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createRunningLargeTrader(t, s, "trader-shrink", "big", "strategy-large")
	before, err := s.traderManager.GetTrader("trader-shrink")
	require.NoError(t, err)

	small, smallOut := 14_000, 12_000
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &small, &smallOut, false), nil)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS")
	require.Contains(t, w.Body.String(), "trader-shrink")
	var conflict struct {
		AffectedTraders []kernelImpact `json:"affected_traders"`
		RetryWithForce  bool           `json:"retry_with_force"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &conflict))
	require.True(t, conflict.RetryWithForce)
	require.Len(t, conflict.AffectedTraders, 1)
	require.Equal(t, "trader-shrink", conflict.AffectedTraders[0].TraderID)
	require.Equal(t, 14_000, conflict.AffectedTraders[0].ContextWindow)
	require.Greater(t, conflict.AffectedTraders[0].Required, 14_000)

	model, err := s.store.AIModel().Get(apiTestUser, "big")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, model.ContextWindow, "rejected shrink must not be written")
	stored, err := s.store.Trader().GetByID("trader-shrink")
	require.NoError(t, err)
	require.True(t, stored.IsRunning, "rejected shrink must not stop the trader")
	after, err := s.traderManager.GetTrader("trader-shrink")
	require.NoError(t, err)
	require.Same(t, before, after)
	require.True(t, after.GetStatus()["is_running"].(bool))
	ctx, _, _ := after.ModelCapability()
	require.Equal(t, 1_000_000, ctx, "running client must remain 1M")
}

// kernelImpact mirrors kernel.ModelCapabilityImpact for JSON decoding in tests.
type kernelImpact struct {
	TraderID       string `json:"trader_id"`
	TraderName     string `json:"trader_name"`
	ContextWindow  int    `json:"context_window"`
	OutputBudget   int    `json:"output_budget"`
	PromptEstimate int    `json:"prompt_estimate"`
	InputTokens    int    `json:"input_tokens"`
	Required       int    `json:"required"`
}

func TestModelCapabilityShrinkForceStopsAffectedTrader(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createRunningLargeTrader(t, s, "trader-force", "big", "strategy-large")

	small, smallOut := 14_000, 12_000
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &small, &smallOut, true), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"forced":true`)
	require.Contains(t, w.Body.String(), "trader-force")
	s.modelReloadWg.Wait()

	model, err := s.store.AIModel().Get(apiTestUser, "big")
	require.NoError(t, err)
	require.Equal(t, 14_000, model.ContextWindow, "force must apply the capability change")

	stored, err := s.store.Trader().GetByID("trader-force")
	require.NoError(t, err)
	require.False(t, stored.IsRunning, "force must persist is_running=false")
	require.Contains(t, stored.LastStopReason, store.TraderStopReasonModelCapabilityReduced)
	require.NotNil(t, stored.LastStoppedAt)

	instance, err := s.traderManager.GetTrader("trader-force")
	require.NoError(t, err, "force reloads the trader as stopped")
	require.False(t, instance.GetStatus()["is_running"].(bool), "force must not leave a running instance")

	listW := callHandler(t, s.handleTraderList, http.MethodGet, "/my-traders", "", nil)
	require.Equal(t, http.StatusOK, listW.Code)
	var list []map[string]interface{}
	require.NoError(t, json.Unmarshal(listW.Body.Bytes(), &list))
	found := false
	for _, item := range list {
		if item["trader_id"] == "trader-force" {
			found = true
			require.Equal(t, false, item["is_running"])
		}
	}
	require.True(t, found)
}

func TestModelCapabilityShrinkReportsAllAffectedTraders(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createRunningLargeTrader(t, s, "trader-a", "big", "strategy-large")
	createRunningLargeTrader(t, s, "trader-b", "big", "strategy-large", "exchange-hot-2")

	small, smallOut := 14_000, 12_000
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &small, &smallOut, false), nil)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	var conflict struct {
		AffectedTraders []kernelImpact `json:"affected_traders"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &conflict))
	require.Len(t, conflict.AffectedTraders, 2)
	ids := map[string]bool{}
	for _, impact := range conflict.AffectedTraders {
		ids[impact.TraderID] = true
	}
	require.True(t, ids["trader-a"] && ids["trader-b"])

	// Force with multiple affected traders stops all of them before applying.
	w = callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &small, &smallOut, true), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	model, err := s.store.AIModel().Get(apiTestUser, "big")
	require.NoError(t, err)
	require.Equal(t, 14_000, model.ContextWindow)
	s.modelReloadWg.Wait()
	for _, traderID := range []string{"trader-a", "trader-b"} {
		stored, err := s.store.Trader().GetByID(traderID)
		require.NoError(t, err)
		require.False(t, stored.IsRunning)
		require.Contains(t, stored.LastStopReason, store.TraderStopReasonModelCapabilityReduced)
	}
}

func TestModelCapabilityIncreaseAndFittingShrinkAllowed(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createRunningLargeTrader(t, s, "trader-ok", "big", "strategy-large")

	// 2M is larger: always allowed and hot-reloaded.
	larger := 2_000_000
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &larger, nil, false), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	stored, err := s.store.Trader().GetByID("trader-ok")
	require.NoError(t, err)
	require.True(t, stored.IsRunning)
	instance, err := s.traderManager.GetTrader("trader-ok")
	require.NoError(t, err)
	ctx, _, _ := instance.ModelCapability()
	require.Equal(t, 2_000_000, ctx)
	require.True(t, instance.GetStatus()["is_running"].(bool))

	// 600K still fits the rendered 512K prompt + 10K output: allowed.
	fitting := 600_000
	w = callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &fitting, nil, false), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	stored, err = s.store.Trader().GetByID("trader-ok")
	require.NoError(t, err)
	require.True(t, stored.IsRunning)
	instance, err = s.traderManager.GetTrader("trader-ok")
	require.NoError(t, err)
	ctx, _, _ = instance.ModelCapability()
	require.Equal(t, 600_000, ctx)
	require.True(t, instance.GetStatus()["is_running"].(bool))
}

// A3-02: a binding-unchanged edit must not call Run() after the load-time gate
// stopped the trader. The stale `wasRunning` flag used to force a restart.
func TestUpdateTraderScanIntervalOnlyDoesNotBypassLoadGate(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createRunningLargeTrader(t, s, "trader-gate", "big", "strategy-large")

	// Simulate a model window change applied through another path (the direct
	// DB write bypasses A3-01 on purpose). The running instance still has the
	// old 1M client; the next load must gate on the new 14K capability.
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "big").
		UpdateColumns(map[string]any{"context_window": 14_000, "max_output_tokens": 12_000}).Error)

	w := callHandler(t, s.handleUpdateTrader, http.MethodPut, "/api/traders/trader-gate",
		updateTraderBody("gate", "big", "exchange-hot", "strategy-large"),
		gin.Params{{Key: "id", Value: "trader-gate"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var response struct {
		IsRunning      bool   `json:"is_running"`
		StartBlocked   bool   `json:"start_blocked"`
		LastStopReason string `json:"last_stop_reason"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	require.False(t, response.IsRunning, "response must report the persisted stopped state")
	require.True(t, response.StartBlocked)
	require.Contains(t, response.LastStopReason, store.TraderStopReasonTokenGate)

	stored, err := s.store.Trader().GetByID("trader-gate")
	require.NoError(t, err)
	require.False(t, stored.IsRunning)
	require.Contains(t, stored.LastStopReason, store.TraderStopReasonTokenGate)
	// Give any (incorrect) restarted goroutine a moment to publish running.
	time.Sleep(200 * time.Millisecond)
	instance, err := s.traderManager.GetTrader("trader-gate")
	require.NoError(t, err)
	require.False(t, instance.GetStatus()["is_running"].(bool), "handler must not Run() past the load gate")
}

// A3-02 positive case: a binding-unchanged edit on an allowed config still
// restarts through the manager auto-start and reports the actual running state.
func TestUpdateTraderScanIntervalOnlyRestartsWhenAllowed(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	largeBindingStrategy(t, s, "strategy-fitting", "fitting", 2, 3)
	createRunningLargeTrader(t, s, "trader-ok", "big", "strategy-fitting")
	// The 600K window fits this rendered shape.
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "big").
		UpdateColumns(map[string]any{"context_window": 600_000}).Error)

	w := callHandler(t, s.handleUpdateTrader, http.MethodPut, "/api/traders/trader-ok",
		updateTraderBody("ok", "big", "exchange-hot", "strategy-fitting"),
		gin.Params{{Key: "id", Value: "trader-ok"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var response struct {
		IsRunning bool `json:"is_running"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	require.True(t, response.IsRunning)
	stored, err := s.store.Trader().GetByID("trader-ok")
	require.NoError(t, err)
	require.True(t, stored.IsRunning)
	waitTraderRunning(t, s, "trader-ok")
}

// B3-6: a legacy provider-slug binding must not make a strategy-only update
// fail, and the row heals to the exact model id.
func TestUpdateTraderLegacySlugStrategyOnlyUpdateHealsBinding(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "a_deepseek", "A", "deepseek", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-legacy", "a_deepseek")
	record, err := s.store.Trader().GetByID("trader-legacy")
	require.NoError(t, err)
	record.AIModelID = "deepseek"
	require.NoError(t, s.store.Trader().Update(record))

	w := callHandler(t, s.handleUpdateTrader, http.MethodPut, "/api/traders/trader-legacy",
		updateTraderBody("legacy", "deepseek", "exchange-hot", "strategy-hot"),
		gin.Params{{Key: "id", Value: "trader-legacy"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	stored, err := s.store.Trader().GetByID("trader-legacy")
	require.NoError(t, err)
	require.Equal(t, "a_deepseek", stored.AIModelID, "legacy slug must heal to the exact id")
}

// A3-06: a manual start whose Run() fails must persist is_running=false with
// runtime_error instead of leaving the DB saying running.
func TestRunStartedTraderPersistsRuntimeError(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "a_deepseek", "A", "deepseek", 1_000_000, 65_536)
	createHotTrader(t, s, "trader-run-fail", "a_deepseek")
	require.NoError(t, s.store.Trader().MarkStarted(apiTestUser, "trader-run-fail"))

	s.runStartedTraderFunc(apiTestUser, "trader-run-fail", "run-fail", func() error {
		return errors.New("grid init failed")
	})

	stored, err := s.store.Trader().GetByID("trader-run-fail")
	require.NoError(t, err)
	require.False(t, stored.IsRunning)
	require.Contains(t, stored.LastStopReason, store.TraderStopReasonRuntimeError)
	require.NotNil(t, stored.LastStoppedAt)
}

// A3-01 also covers output budget changes: raising reasoning effort can make a
// running trader's prompt no longer fit even when the window is unchanged.
func TestModelCapabilityEffortIncreaseCanBlockRunningTrader(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 25K", "deepseek", 1_000_000, 65_536)
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "big").
		UpdateColumns(map[string]any{"context_window": 25_000, "max_output_tokens": 25_000}).Error)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createRunningLargeTrader(t, s, "trader-effort", "big", "strategy-large")

	body := `{"models":{"big":{"enabled":true,"api_key":"","custom_api_url":"https://relay.example/v1","custom_model_name":"relay-model","reasoning_effort":"max"}}}`
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models", body, nil)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS")
	model, err := s.store.AIModel().Get(apiTestUser, "big")
	require.NoError(t, err)
	require.Equal(t, store.ReasoningEffortLow, model.ReasoningEffort, "rejected effort change must not be written")

	forced := `{"models":{"big":{"enabled":true,"api_key":"","custom_api_url":"https://relay.example/v1","custom_model_name":"relay-model","reasoning_effort":"max"}},"force":true}`
	w = callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models", forced, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	model, err = s.store.AIModel().Get(apiTestUser, "big")
	require.NoError(t, err)
	require.Equal(t, store.ReasoningEffortMax, model.ReasoningEffort)
	s.modelReloadWg.Wait()
	stored, err := s.store.Trader().GetByID("trader-effort")
	require.NoError(t, err)
	require.False(t, stored.IsRunning)
	require.Contains(t, stored.LastStopReason, store.TraderStopReasonModelCapabilityReduced)
}

// A capability-only PUT (no "enabled") must preserve the stored enabled state
// and still run the A3-01 running-trader gate; it must not silently disable the
// model and bypass the shrink check.
func TestModelCapabilityOnlyUpdatePreservesEnabledAndChecksGate(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 12_000)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createRunningLargeTrader(t, s, "trader-cap", "big", "strategy-large")

	body := `{"models":{"big":{"context_window":14000}}}`
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models", body, nil)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS")

	model, err := s.store.AIModel().Get(apiTestUser, "big")
	require.NoError(t, err)
	require.True(t, model.Enabled, "omitted enabled must preserve the stored true value")
	require.Equal(t, 1_000_000, model.ContextWindow, "rejected shrink must not be written")
}

// disabledModelShrinkPayload omits "enabled", so the stored disabled state is
// preserved while the window shrinks (N5).
func disabledModelShrinkPayload(contextWindow int, force bool) string {
	body := map[string]any{
		"models": map[string]any{
			"big": map[string]any{"context_window": contextWindow},
		},
		"force": force,
	}
	raw, _ := json.Marshal(body)
	return string(raw)
}

// N5: the running-trader capability gate must also run when the update is
// applied to a disabled model row (for example a row disabled outside the
// normal flow). Agent and REST must agree: block without force, stop with it.
func TestModelCapabilityShrinkRunsForDisabledModel(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 12_000)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createRunningLargeTrader(t, s, "trader-disabled-shrink", "big", "strategy-large")
	require.NoError(t, s.store.GormDB().Model(&store.AIModel{}).Where("id = ?", "big").
		UpdateColumns(map[string]any{"enabled": false}).Error)

	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		disabledModelShrinkPayload(14_000, false), nil)
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "MODEL_CAPABILITY_AFFECTS_RUNNING_TRADERS")
	require.Contains(t, w.Body.String(), "trader-disabled-shrink")

	model, err := s.store.AIModel().Get(apiTestUser, "big")
	require.NoError(t, err)
	require.False(t, model.Enabled, "a blocked update must preserve the disabled state")
	require.Equal(t, 1_000_000, model.ContextWindow, "a blocked shrink must not be written")
	stored, err := s.store.Trader().GetByID("trader-disabled-shrink")
	require.NoError(t, err)
	require.True(t, stored.IsRunning, "a blocked shrink must not stop the trader")

	w = callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		disabledModelShrinkPayload(14_000, true), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"forced":true`)
	s.modelReloadWg.Wait()

	model, err = s.store.AIModel().Get(apiTestUser, "big")
	require.NoError(t, err)
	require.False(t, model.Enabled)
	require.Equal(t, 14_000, model.ContextWindow, "force must apply the shrink for a disabled model")
	stored, err = s.store.Trader().GetByID("trader-disabled-shrink")
	require.NoError(t, err)
	require.False(t, stored.IsRunning)
	require.Contains(t, stored.LastStopReason, store.TraderStopReasonModelCapabilityReduced)
}

// A4-04: a legacy provider-slug binding stopped by force must be loaded back
// into memory as a stopped instance (DB/list stay correct throughout).
func TestForceShrinkLoadsLegacySlugTraderStopped(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "a_deepseek", "A", "deepseek", 1_000_000, 65_536)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createHotTrader(t, s, "trader-legacy", "a_deepseek")
	record, err := s.store.Trader().GetByID("trader-legacy")
	require.NoError(t, err)
	record.AIModelID = "deepseek"
	record.StrategyID = "strategy-large"
	require.NoError(t, s.store.Trader().Update(record))
	adoptHotTrader(t, s, "trader-legacy")
	loadHotTraders(t, s)
	waitTraderRunning(t, s, "trader-legacy")

	small, smallOut := 14_000, 12_000
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("a_deepseek", &small, &smallOut, true), nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"reload_pending":true`)
	s.modelReloadWg.Wait()

	stored, err := s.store.Trader().GetByID("trader-legacy")
	require.NoError(t, err)
	require.False(t, stored.IsRunning)
	require.Contains(t, stored.LastStopReason, store.TraderStopReasonModelCapabilityReduced)
	instance, err := s.traderManager.GetTrader("trader-legacy")
	require.NoError(t, err, "legacy-slug trader must be loaded back as stopped")
	require.False(t, instance.GetStatus()["is_running"].(bool))
}

// B4 P3-2: force returns before the async full reload; 2 affected traders must
// not hold the HTTP response for exchange timeouts.
func TestForceResponseDoesNotWaitForTraderReload(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createRunningLargeTrader(t, s, "trader-a", "big", "strategy-large")
	createRunningLargeTrader(t, s, "trader-b", "big", "strategy-large", "exchange-hot-2")

	small, smallOut := 14_000, 12_000
	start := time.Now()
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &small, &smallOut, true), nil)
	elapsed := time.Since(start)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"reload_pending":true`)
	require.Less(t, elapsed, 5*time.Second, "force must return before the slow trader reload")
	s.modelReloadWg.Wait()
}

// A4-05: if the model write fails after the forced stop, the response must say
// the affected traders were stopped and need a manual start.
func TestForceWriteFailureReportsStoppedTraders(t *testing.T) {
	s := newHotReloadEnv(t)
	createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
	createRunningLargeTrader(t, s, "trader-fail", "big", "strategy-large")
	require.NoError(t, s.store.GormDB().Exec(
		`CREATE TRIGGER fail_ai_model_update BEFORE UPDATE ON ai_models BEGIN SELECT RAISE(ABORT, 'injected model write failure'); END;`).Error)

	small, smallOut := 14_000, 12_000
	w := callHandler(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &small, &smallOut, true), nil)
	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "injected model write failure")
	require.NotContains(t, w.Body.String(), "desired_state")
	require.NotContains(t, w.Body.String(), "runtime_status")
	require.NotContains(t, w.Body.String(), "restricted")
	var payload struct {
		Code           string         `json:"code"`
		StoppedTraders int            `json:"stopped_traders"`
		Params         map[string]int `json:"params"`
		Error          string         `json:"error"`
		Warning        struct {
			Code   string         `json:"code"`
			Params map[string]int `json:"params"`
		} `json:"warning"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload), w.Body.String())
	require.Equal(t, "MODEL_WRITE_FAILED_AFTER_STOPPING_TRADERS", payload.Code)
	require.Equal(t, 1, payload.StoppedTraders)
	require.Equal(t, 1, payload.Params["stopped_traders"])
	require.Equal(t, "MODEL_FORCED_STOP_WRITE_FAILED", payload.Warning.Code)
	require.Equal(t, 1, payload.Warning.Params["stopped_traders"])
	require.NotEmpty(t, payload.Error)

	sStop := newHotReloadEnv(t)
	createHotModel(t, sStop, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
	largeBindingStrategy(t, sStop, "strategy-large", "large", 2, 3)
	createRunningLargeTrader(t, sStop, "trader-stop-fail", "big", "strategy-large")
	triggerStopFail := sStop.store.GormDB().Exec(
		`CREATE TRIGGER fail_trader_stop BEFORE UPDATE ON traders BEGIN SELECT RAISE(ABORT, 'injected stop failure secret'); END;`)
	require.NoError(t, triggerStopFail.Error)
	wStop := callHandler(t, sStop.handleUpdateModelConfigs, http.MethodPut, "/api/models",
		modelPayloadForce("big", &small, &smallOut, true), nil)
	require.Equal(t, http.StatusInternalServerError, wStop.Code, wStop.Body.String())
	var stopPayload struct {
		Code    string `json:"code"`
		Warning struct {
			Code string `json:"code"`
		} `json:"warning"`
	}
	require.NoError(t, json.Unmarshal(wStop.Body.Bytes(), &stopPayload))
	require.Equal(t, "MODEL_STOP_FAILED", stopPayload.Code)
	require.Equal(t, "MODEL_FORCED_STOP_WRITE_FAILED", stopPayload.Warning.Code)
	require.NotContains(t, wStop.Body.String(), "injected stop failure secret")
	require.NotContains(t, wStop.Body.String(), "desired_state")
	require.NotContains(t, wStop.Body.String(), "runtime_status")

	model, err := s.store.AIModel().Get(apiTestUser, "big")
	require.NoError(t, err)
	require.Equal(t, 1_000_000, model.ContextWindow, "failed write must keep the old model")
	stored, err := s.store.Trader().GetByID("trader-fail")
	require.NoError(t, err)
	require.False(t, stored.IsRunning, "forced stop remains authoritative on write failure")
	require.Contains(t, stored.LastStopReason, store.TraderStopReasonModelCapabilityReduced)
}

func callHandlerWithLanguage(t *testing.T, handler gin.HandlerFunc, method, path, body string, params gin.Params, lang string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("Accept-Language", lang)
	c.Params = params
	c.Set("user_id", apiTestUser)
	handler(c)
	return w
}

// A4-06: the model-capability 409 and force warnings follow the request
// language (zh/en/id), not a fixed Chinese string.
func TestModelCapabilityConflictFollowsLanguageAndForceSuccessUsesCodes(t *testing.T) {
	cases := []struct {
		lang          string
		blockedPhrase string
	}{
		{"en", "would push"},
		{"id", "Kapasitas baru"},
		{"zh", "会让"},
	}
	for _, tc := range cases {
		t.Run(tc.lang, func(t *testing.T) {
			s := newHotReloadEnv(t)
			createHotModel(t, s, "big", "Big 1M", "deepseek", 1_000_000, 65_536)
			largeBindingStrategy(t, s, "strategy-large", "large", 2, 3)
			createRunningLargeTrader(t, s, "trader-lang", "big", "strategy-large")
			small, smallOut := 14_000, 12_000
			w := callHandlerWithLanguage(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
				modelPayloadForce("big", &small, &smallOut, false), nil, tc.lang)
			require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), tc.blockedPhrase, w.Body.String())
			require.NotContains(t, w.Body.String(), "这次未能启动机器人")

			w = callHandlerWithLanguage(t, s.handleUpdateModelConfigs, http.MethodPut, "/api/models",
				modelPayloadForce("big", &small, &smallOut, true), nil, tc.lang)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var okBody struct {
				Warning struct {
					Code   string         `json:"code"`
					Params map[string]int `json:"params"`
				} `json:"warning"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &okBody))
			require.Equal(t, "MODEL_FORCED_STOP_APPLIED", okBody.Warning.Code, w.Body.String())
			require.Equal(t, 1, okBody.Warning.Params["stopped_traders"])
			require.NotContains(t, w.Body.String(), "desired_state")
			require.NotContains(t, w.Body.String(), "runtime_status")
			s.modelReloadWg.Wait()
		})
	}
}
