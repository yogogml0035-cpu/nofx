package kernel

import (
	"encoding/json"
	"fmt"
	"strings"

	"nofx/logger"
	"nofx/store"
)

// ModelCapabilityImpact describes one running trader whose rendered prompt
// would no longer fit after a model capability update.
type ModelCapabilityImpact struct {
	TraderID       string `json:"trader_id"`
	TraderName     string `json:"trader_name"`
	StrategyID     string `json:"strategy_id,omitempty"`
	StrategyName   string `json:"strategy_name,omitempty"`
	ModelID        string `json:"model_id"`
	ModelName      string `json:"model_name"`
	ContextWindow  int    `json:"context_window"`
	OutputBudget   int    `json:"output_budget"`
	PromptEstimate int    `json:"prompt_estimate"`
	InputTokens    int    `json:"input_tokens"`
	Required       int    `json:"required"`
	PositionCount  int    `json:"position_count,omitempty"`
	RecentOrders   int    `json:"recent_order_count,omitempty"`
}

// CheckModelCapabilityChange evaluates every running trader bound to the
// updated model before the capability write is applied. It uses the same
// production-rendered prompt basis as the start gate, plus the trader's last
// observed real prompt input (which includes live positions/orders) when
// available. Only traders that fit the old capability but no longer fit the
// new one are returned; a trader already over budget is not a new regression.
func CheckModelCapabilityChange(st *store.Store, userID string, oldModel, updatedModel *store.AIModel, observedInput func(traderID string) (int, string)) ([]ModelCapabilityImpact, error) {
	if st == nil || updatedModel == nil {
		return nil, nil
	}
	traders, err := st.Trader().List(userID)
	if err != nil {
		return nil, err
	}
	var impacts []ModelCapabilityImpact
	for _, trader := range traders {
		if trader == nil || !trader.ActiveDesire() {
			continue
		}
		bound, bindErr := traderBoundToModel(st, userID, trader.AIModelID, updatedModel)
		if bindErr != nil {
			logger.Warnf("⚠️ Cannot resolve model binding %q for trader %s during capability check: %v", trader.AIModelID, trader.ID, bindErr)
			continue
		}
		if !bound {
			continue
		}
		strategy, err := st.Strategy().Get(userID, trader.StrategyID)
		if err != nil || strategy == nil {
			logger.Warnf("⚠️ Cannot load strategy %q for running trader %s during capability check: %v", trader.StrategyID, trader.ID, err)
			continue
		}
		var cfg store.StrategyConfig
		if err := json.Unmarshal([]byte(strategy.Config), &cfg); err != nil {
			logger.Warnf("⚠️ Cannot parse strategy %q for running trader %s during capability check: %v", trader.StrategyID, trader.ID, err)
			continue
		}
		// A4-03/A5-02/F1: an in-memory or persisted observation is only a valid
		// lower bound when its config hash matches the strategy and the current
		// (old) model capability. A stale observation from a different config
		// must not let the "already over budget before the change" shortcut skip
		// a trader that the new window would overflow.
		observed, observedHash := 0, ""
		if observedInput != nil {
			observed, observedHash = observedInput(trader.ID)
		}
		if oldModel != nil {
			observed = ObservedPromptInputForConfig(&cfg, oldModel, observed, observedHash)
			if observed <= 0 {
				observed = ObservedPromptInputForConfig(&cfg, oldModel, trader.LastPromptInputTokens, trader.LastPromptConfigHash)
			}
		} else {
			observed = 0
		}
		live, liveErr := LoadTraderLivePromptContext(st, trader.ID)
		if liveErr != nil {
			logger.Warnf("⚠️ Failed to load live positions/orders for trader %s; using conservative upper bound: %v", trader.ID, liveErr)
			live = ConservativePromptLiveContext(store.MaxPositions)
		}
		newBudget := EvaluateStrategyPromptBudgetWithContext(&cfg, updatedModel, observed, &live)
		if !newBudget.Applicable || !newBudget.Blocked {
			continue
		}
		if oldModel != nil {
			oldBudget := EvaluateStrategyPromptBudgetWithContext(&cfg, oldModel, observed, &live)
			if oldBudget.Applicable && oldBudget.Blocked {
				// Already over budget before this update; the change does not
				// create a new regression (the existing auto-start/start gates
				// handle the broken state).
				continue
			}
		}
		name := strings.TrimSpace(trader.Name)
		if name == "" {
			name = trader.ID
		}
		modelName := strings.TrimSpace(updatedModel.Name)
		if modelName == "" {
			modelName = strings.TrimSpace(updatedModel.Provider)
		}
		if modelName == "" {
			modelName = updatedModel.ID
		}
		impacts = append(impacts, ModelCapabilityImpact{
			TraderID:       trader.ID,
			TraderName:     name,
			StrategyID:     trader.StrategyID,
			StrategyName:   strategy.Name,
			ModelID:        updatedModel.ID,
			ModelName:      modelName,
			ContextWindow:  newBudget.ContextWindow,
			OutputBudget:   newBudget.OutputBudget,
			PromptEstimate: newBudget.PromptEstimate,
			InputTokens:    newBudget.InputTokens,
			Required:       newBudget.Required,
			PositionCount:  newBudget.PositionCount,
			RecentOrders:   newBudget.RecentOrderCount,
		})
	}
	return impacts, nil
}

// traderBoundToModel resolves a trader's stored ai_model_id to the updated
// model row. Exact ids win; a legacy provider slug is accepted when it is the
// provider of the updated row and unambiguous (B3-6).
func traderBoundToModel(st *store.Store, userID, storedID string, updatedModel *store.AIModel) (bool, error) {
	storedID = strings.TrimSpace(storedID)
	if storedID == "" {
		return false, nil
	}
	if storedID == updatedModel.ID {
		return true, nil
	}
	if !strings.EqualFold(storedID, strings.TrimSpace(updatedModel.Provider)) {
		return false, nil
	}
	resolved, err := st.AIModel().ResolveByIDOrProvider(userID, storedID)
	if err != nil {
		return false, err
	}
	return resolved.ID == updatedModel.ID, nil
}

// ModelCapabilityImpactMessage is the localized default-rejection message.
func ModelCapabilityImpactMessage(lang, modelName string, impacts []ModelCapabilityImpact) string {
	names := make([]string, 0, len(impacts))
	for _, impact := range impacts {
		names = append(names, fmt.Sprintf("%s (%s)", impact.TraderName, impact.TraderID))
	}
	list := strings.Join(names, ", ")
	switch lang {
	case "zh":
		return fmt.Sprintf("模型「%s」的新能力会让 %d 个运行中的机器人超出渲染 prompt 预算：%s。请先停止这些机器人，或使用显式 force 强制停止后应用。", modelName, len(impacts), list)
	case "id":
		return fmt.Sprintf("Kapasitas baru model \"%s\" akan membuat %d trader yang berjalan melebihi anggaran prompt hasil render: %s. Hentikan trader tersebut terlebih dahulu, atau gunakan force eksplisit untuk menghentikannya lalu menerapkan perubahan.", modelName, len(impacts), list)
	default:
		return fmt.Sprintf("The new capability of model \"%s\" would push %d running trader(s) over their rendered prompt budget: %s. Stop those traders first, or use the explicit force path to stop them and apply the change.", modelName, len(impacts), list)
	}
}

// ForcedStopSuccessMessage is the localized success warning after a force
// model update stopped affected traders and scheduled the async reload.
func ForcedStopSuccessMessage(lang string, stopped int) string {
	switch lang {
	case "en":
		return fmt.Sprintf("%d affected running trader(s) were stopped (desired_state=stopped, runtime_status=restricted, reason model_capability_reduced). The model was updated; runtime hot reload continues in the background.", stopped)
	case "id":
		return fmt.Sprintf("%d trader yang berjalan dihentikan (desired_state=stopped, runtime_status=restricted, alasan model_capability_reduced). Model diperbarui; hot reload runtime berlanjut di latar belakang.", stopped)
	default:
		return fmt.Sprintf("已强制停止 %d 个受影响的运行中交易员（desired_state=stopped、runtime_status=restricted，原因 model_capability_reduced）；模型已更新，运行时热加载正在后台执行", stopped)
	}
}

// ForcedStopFailureWarning is the localized warning when a forced model write
// failed after affected traders were already stopped.
func ForcedStopFailureWarning(lang string, stopped int) string {
	switch lang {
	case "en":
		return fmt.Sprintf("The model write failed; %d affected running trader(s) were already stopped (desired_state=stopped, runtime_status=restricted) and must be started manually.", stopped)
	case "id":
		return fmt.Sprintf("Penulisan model gagal; %d trader yang berjalan sudah dihentikan (desired_state=stopped, runtime_status=restricted) dan harus dijalankan ulang secara manual.", stopped)
	default:
		return fmt.Sprintf("模型写入失败；%d 个受影响的运行中交易员已被停止（desired_state=stopped、runtime_status=restricted），需要手动启动。", stopped)
	}
}

// TraderStartBlockedWarning explains a 200 update whose load-time gate stopped
// the trader, localized for the UI toast.
func TraderStartBlockedWarning(lang, reason string) string {
	switch lang {
	case "en":
		return "Trader config saved, but the current configuration was blocked by the start gate and persisted as stopped: " + reason
	case "id":
		return "Konfigurasi trader disimpan, tetapi konfigurasi saat ini diblokir oleh gate start dan disimpan sebagai berhenti: " + reason
	default:
		return "机器人配置已保存，但当前配置未通过启动门禁，已持久化为停止状态：" + reason
	}
}
