package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"nofx/harness"
	"nofx/kernel"
	"nofx/manager"
	"nofx/store"
	"nofx/trader"
	"nofx/trader/types"
)

type manageStrategyArgs struct {
	Action       string         `json:"action"`
	StrategyID   string         `json:"strategy_id"`
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	Lang         string         `json:"lang"`
	AllowClamped bool           `json:"allow_clamped_update"`
	Config       map[string]any `json:"config"`
}

// proposalTraderCreateArgs is the effective create payload a card is bound to.
// InitialBalance and TraderID are resolved at creation so a confirm replays
// exactly the content the user saw, including a stable trader id.
type proposalTraderCreateArgs struct {
	Name                string  `json:"name"`
	AIModelID           string  `json:"ai_model_id"`
	ExchangeID          string  `json:"exchange_id"`
	StrategyID          string  `json:"strategy_id"`
	ScanIntervalMinutes int     `json:"scan_interval_minutes"`
	IsCrossMargin       bool    `json:"is_cross_margin"`
	InitialBalance      float64 `json:"initial_balance"`
	TraderID            string  `json:"trader_id"`
}

func proposalTraderRecord(uid string, args proposalTraderCreateArgs) *store.Trader {
	btcEthLeverage := 10
	altcoinLeverage := 5
	return &store.Trader{
		ID:                   strings.TrimSpace(args.TraderID),
		UserID:               uid,
		Name:                 strings.TrimSpace(args.Name),
		AIModelID:            strings.TrimSpace(args.AIModelID),
		ExchangeID:           strings.TrimSpace(args.ExchangeID),
		StrategyID:           strings.TrimSpace(args.StrategyID),
		InitialBalance:       args.InitialBalance,
		ScanIntervalMinutes:  args.ScanIntervalMinutes,
		DesiredState:         store.TraderDesiredStopped,
		RuntimeStatus:        store.TraderRuntimeStopped,
		IsCrossMargin:        args.IsCrossMargin,
		ShowInCompetition:    true,
		BTCETHLeverage:       btcEthLeverage,
		AltcoinLeverage:      altcoinLeverage,
		SystemPromptTemplate: "default",
	}
}

var (
	traderDiffLabelsZh = map[string]string{
		"ai_model_id":           "绑定模型",
		"exchange_id":           "绑定交易所",
		"strategy_id":           "绑定策略",
		"scan_interval_minutes": "扫描间隔",
		"is_cross_margin":       "保证金模式",
	}
	traderDiffLabelsEn = map[string]string{
		"ai_model_id":           "AI Model",
		"exchange_id":           "Exchange",
		"strategy_id":           "Strategy",
		"scan_interval_minutes": "Scan Interval",
		"is_cross_margin":       "Margin Mode",
	}
	strategyDiffLabelsZh = map[string]string{
		"name":                                  "策略名称",
		"description":                           "策略描述",
		"strategy_type":                         "策略类型",
		"risk_control.btc_eth_max_leverage":     "BTC/ETH 最大杠杆",
		"risk_control.altcoin_max_leverage":     "山寨币最大杠杆",
		"risk_control.position_percent":         "单仓占比(%)",
		"risk_control.max_positions":            "最大持仓数",
		"risk_control.min_risk_reward_ratio":    "最小盈亏比",
		"risk_control.max_margin_usage":         "最大保证金使用率",
		"risk_control.min_confidence":           "最低置信度",
		"coin_source.static_coins":              "交易币种",
		"coin_source.excluded_coins":            "排除币种",
		"indicators.klines.primary_timeframe":   "主周期",
		"indicators.klines.primary_count":       "主周期 K 线数量",
		"indicators.klines.selected_timeframes": "多周期列表",
		"custom_prompt":                         "自定义提示词",
		"symbol":                                "交易币种",
		"grid_count":                            "网格数量",
		"total_investment":                      "总投入金额",
		"leverage":                              "杠杆倍数",
		"upper_price":                           "网格上限",
		"lower_price":                           "网格下限",
		"stop_loss_pct":                         "止损比例(%)",
		"max_drawdown_pct":                      "最大回撤(%)",
	}
	strategyDiffLabelsEn = map[string]string{
		"name":                                  "Strategy Name",
		"description":                           "Description",
		"strategy_type":                         "Strategy Type",
		"risk_control.btc_eth_max_leverage":     "BTC/ETH Max Leverage",
		"risk_control.altcoin_max_leverage":     "Altcoin Max Leverage",
		"risk_control.position_percent":         "Position Percent (%)",
		"risk_control.max_positions":            "Max Positions",
		"risk_control.min_risk_reward_ratio":    "Min Risk/Reward Ratio",
		"risk_control.max_margin_usage":         "Max Margin Usage",
		"risk_control.min_confidence":           "Min Confidence",
		"coin_source.static_coins":              "Static Coins",
		"coin_source.excluded_coins":            "Excluded Coins",
		"indicators.klines.primary_timeframe":   "Primary Timeframe",
		"indicators.klines.primary_count":       "Primary Kline Count",
		"indicators.klines.selected_timeframes": "Selected Timeframes",
		"custom_prompt":                         "Custom Prompt",
		"symbol":                                "Symbol",
		"grid_count":                            "Grid Count",
		"total_investment":                      "Total Investment",
		"leverage":                              "Leverage",
		"upper_price":                           "Upper Price",
		"lower_price":                           "Lower Price",
		"stop_loss_pct":                         "Stop Loss (%)",
		"max_drawdown_pct":                      "Max Drawdown (%)",
	}
)

func riskControlConfirmPhrase(lang string) string {
	if normalizeProposalLang(lang) == "en" {
		return "confirm apply"
	}
	return "确认应用"
}

type preparedStrategyUpdate struct {
	existing       *store.Strategy
	name           string
	description    string
	hasConfig      bool
	existingConfig store.StrategyConfig
	mergedConfig   store.StrategyConfig
	configJSON     string
	warnings       []string
	clampWarnings  []ProposalWarning
	tokenWarnings  []ProposalWarning
}

func (a *Agent) prepareStrategyUpdate(storeUserID, lang string, args manageStrategyArgs) (*preparedStrategyUpdate, string) {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)

	strategyID := strings.TrimSpace(args.StrategyID)
	if strategyID == "" {
		return nil, marshalToolError("strategy_id is required for update")
	}
	if lockedField, ok := strategyConfigContainsLockedField(args.Config); ok {
		return nil, marshalToolError(strategyLockedFieldError(lang, lockedField))
	}
	if errPayload := strategyConfigUnknownFieldError(args.Config); errPayload != "" {
		return nil, errPayload
	}
	existing, err := a.store.Strategy().Get(uid, strategyID)
	if err != nil {
		return nil, marshalToolError("failed to load strategy: " + err.Error())
	}
	if existing == nil {
		return nil, marshalToolError("strategy not found")
	}
	if existing.IsDefault {
		return nil, marshalToolError("cannot modify system default strategy")
	}
	if existing.UserID != uid {
		return nil, marshalToolError("strategy not found")
	}

	name := existing.Name
	if trimmed := strings.TrimSpace(args.Name); trimmed != "" {
		name = trimmed
	}
	if !sameEntityName(name, existing.Name) {
		if err := a.ensureUniqueStrategyName(uid, name, existing.ID); err != nil {
			return nil, marshalToolError(err.Error())
		}
	}
	description := existing.Description
	if trimmed := strings.TrimSpace(args.Description); trimmed != "" {
		description = trimmed
	}

	prep := &preparedStrategyUpdate{
		existing:    existing,
		name:        name,
		description: description,
		configJSON:  existing.Config,
	}
	if len(args.Config) == 0 {
		return prep, ""
	}

	var existingConfig store.StrategyConfig
	if strings.TrimSpace(existing.Config) != "" {
		if err := json.Unmarshal([]byte(existing.Config), &existingConfig); err != nil {
			return nil, marshalToolError("failed to load existing strategy config: " + err.Error())
		}
	}
	merged, err := store.MergeStrategyConfig(existingConfig, args.Config)
	if err != nil {
		return nil, marshalToolError("invalid strategy config: " + err.Error())
	}
	beforeClamp := merged
	merged.ClampLimits()
	cfgLang := strings.TrimSpace(merged.Language)
	if cfgLang == "" {
		cfgLang = lang
	}
	clampWarnings := store.StrategyClampWarnings(beforeClamp, merged, cfgLang)
	if len(clampWarnings) > 0 && !args.AllowClamped {
		return nil, marshalToolError(formatRiskControlRefusalPrompt(cfgLang, clampWarnings, riskControlConfirmPhrase(cfgLang)))
	}
	prep.warnings = append(prep.warnings, clampWarnings...)
	prep.clampWarnings = strategyClampWarningItems(beforeClamp, merged)

	boundModels, allDisabled := a.boundModelsForStrategy(uid, existing.ID)
	basis := a.livePromptBasisForStrategy(uid, existing.ID, &merged)
	estimate := merged.EstimateTokens()
	estimate = estimate.ApplyPromptBasis(basis.Global, basis.Observed, basis.Rendered, basis.UpperBound)
	estimate = estimate.WithModelLimitsBasis(boundModels, func(model *store.AIModel) int {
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
	if allDisabled {
		estimate.Notices = append(estimate.Notices, store.AllBoundModelsDisabledNotice(cfgLang))
		prep.warnings = append(prep.warnings, estimate.Notices...)
	}
	if estimate.ExceedsAllModelLimits() {
		payload, _ := json.Marshal(map[string]any{
			"error":          estimate.StrategyTokenRejectionMessage(cfgLang),
			"code":           "STRATEGY_TOKEN_OVER_LIMIT",
			"token_estimate": estimate,
		})
		return nil, string(payload)
	}
	prep.warnings = append(prep.warnings, estimate.StrategyTokenWarnings(cfgLang)...)
	prep.tokenWarnings = tokenBudgetWarningItems(estimate)

	normalized, err := json.Marshal(merged)
	if err != nil {
		return nil, marshalToolError("failed to serialize strategy config: " + err.Error())
	}
	prep.hasConfig = true
	prep.existingConfig = existingConfig
	prep.mergedConfig = merged
	prep.configJSON = string(normalized)
	return prep, ""
}

type preparedTraderUpdate struct {
	existing            *store.Trader
	aiModelID           string
	exchangeID          string
	strategyID          string
	scanIntervalMinutes int
	isCrossMargin       bool
	warnings            []string
}

func (a *Agent) prepareTraderUpdate(storeUserID string, args manageTraderArgs) (*preparedTraderUpdate, string) {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	traderID := strings.TrimSpace(args.TraderID)
	if traderID == "" {
		return nil, marshalToolError("trader_id is required for update")
	}
	existing, err := a.findOwnedTrader(uid, traderID)
	if err != nil {
		return nil, marshalToolError("failed to load traders: " + err.Error())
	}
	if existing == nil {
		return nil, marshalToolError("trader not found")
	}
	if trimmed := strings.TrimSpace(args.Name); trimmed != "" && !sameEntityName(trimmed, existing.Name) {
		return nil, marshalToolError("trader rename is not supported here; only bindings, scan interval, and margin mode can be edited")
	}

	aiModelID := existing.AIModelID
	if trimmed := strings.TrimSpace(args.AIModelID); trimmed != "" {
		aiModelID = trimmed
	}
	exchangeID := existing.ExchangeID
	if trimmed := strings.TrimSpace(args.ExchangeID); trimmed != "" {
		exchangeID = trimmed
	}
	strategyID := existing.StrategyID
	if trimmed := strings.TrimSpace(args.StrategyID); trimmed != "" {
		strategyID = trimmed
	}
	if resolved, err := a.store.AIModel().ResolveByIDOrProvider(uid, aiModelID); err == nil && resolved != nil {
		aiModelID = resolved.ID
	}
	if err := a.validateTraderReferences(uid, aiModelID, exchangeID, strategyID); err != nil {
		return nil, marshalToolError(err.Error())
	}
	if exchangeID != existing.ExchangeID {
		marks := countStopPendingMarks(a.store, uid, existing.ID, existing.ExchangeID)
		report, err := a.store.Trader().Responsibilities(existing.ID, marks)
		if err != nil {
			return nil, marshalToolError("failed to inspect trader responsibilities: " + err.Error())
		}
		report.ActiveRun = existing.ActiveDesire()
		if report.Blocking() {
			return nil, marshalToolError("REBIND_REQUIRES_STOP: trader still holds responsibilities: " + strings.Join(report.Reasons(), ", "))
		}
	}

	var warnings []string
	if aiModelID != existing.AIModelID || strategyID != existing.StrategyID {
		prospective, err := a.store.Trader().GetFullConfigWithBindings(uid, traderID, aiModelID, strategyID, exchangeID)
		if err != nil {
			payload, _ := json.Marshal(map[string]any{
				"error":     "failed to resolve the new trader binding: " + err.Error(),
				"action":    "update",
				"error_key": "trader.update.invalid_binding",
			})
			return nil, string(payload)
		}
		if prospective.AIModel == nil || !prospective.AIModel.Enabled {
			modelName := ""
			if prospective.AIModel != nil {
				modelName = prospective.AIModel.Name
			}
			payload, _ := json.Marshal(map[string]any{
				"error":      "trader update blocked: the bound AI model is disabled",
				"blocked":    true,
				"action":     "update",
				"error_key":  "trader.update.model_disabled",
				"model_name": modelName,
			})
			return nil, string(payload)
		}
		live, observed, observedHash := a.traderLivePromptContext(uid, traderID)
		gate := kernel.CheckStrategyTokenGateWithContext(prospective, live, observed, observedHash)
		if gate.Blocked {
			payload, _ := json.Marshal(map[string]any{
				"error":      "trader update blocked by the token gate: " + gate.Reason,
				"blocked":    true,
				"action":     "update",
				"error_key":  "trader.update.token_over_limit",
				"reason":     gate.Reason,
				"token_gate": gate,
			})
			return nil, string(payload)
		}
		warnings = append(warnings, gate.Notices...)
	}

	nextScan := existing.ScanIntervalMinutes
	if args.ScanIntervalMinutes != nil && *args.ScanIntervalMinutes > 0 {
		nextScan = *args.ScanIntervalMinutes
		if nextScan < manualTraderScanIntervalMin {
			nextScan = manualTraderScanIntervalMin
		}
		if nextScan > manualTraderScanIntervalMax {
			nextScan = manualTraderScanIntervalMax
		}
	}
	nextCross := existing.IsCrossMargin
	if args.IsCrossMargin != nil {
		nextCross = *args.IsCrossMargin
	}

	return &preparedTraderUpdate{
		existing:            existing,
		aiModelID:           aiModelID,
		exchangeID:          exchangeID,
		strategyID:          strategyID,
		scanIntervalMinutes: nextScan,
		isCrossMargin:       nextCross,
		warnings:            warnings,
	}, ""
}

type preparedTraderStart struct {
	fullCfg *store.TraderFullConfig
	gate    kernel.StrategyTokenGateResult
}

func (a *Agent) prepareTraderStart(storeUserID, traderID string) (*preparedTraderStart, string) {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	if traderID == "" {
		return nil, marshalToolError("trader_id is required for start")
	}
	if a.traderManager == nil {
		return nil, marshalToolError("trader manager unavailable")
	}
	fullCfg, err := a.store.Trader().GetFullConfig(uid, traderID)
	if err != nil {
		return nil, marshalToolError("trader not found or inaccessible: " + err.Error())
	}
	if fullCfg == nil || fullCfg.Trader == nil {
		return nil, marshalToolError("trader not found or inaccessible")
	}
	if fullCfg.AIModel == nil || !fullCfg.AIModel.Enabled {
		modelName := ""
		if fullCfg.AIModel != nil {
			modelName = fullCfg.AIModel.Name
		}
		result, _ := json.Marshal(map[string]any{
			"error":      "trader start blocked: the bound AI model is disabled",
			"blocked":    true,
			"error_key":  "trader.start.model_disabled",
			"model_name": modelName,
		})
		return nil, string(result)
	}
	if fullCfg.Exchange == nil || !fullCfg.Exchange.Enabled {
		exchangeName := ""
		errKey := "trader.start.exchange_not_found"
		msg := "trader start blocked: the bound exchange account was not found"
		if fullCfg.Exchange != nil {
			exchangeName = fullCfg.Exchange.Name
			errKey = "trader.start.exchange_disabled"
			msg = "trader start blocked: the bound exchange account is disabled"
		}
		result, _ := json.Marshal(map[string]any{
			"error":         msg,
			"blocked":       true,
			"error_key":     errKey,
			"exchange_name": exchangeName,
		})
		return nil, string(result)
	}
	live, observed, observedHash := a.traderLivePromptContext(uid, traderID)
	gate := kernel.CheckStrategyTokenGateWithContext(fullCfg, live, observed, observedHash)
	if gate.Blocked {
		result, _ := json.Marshal(map[string]any{
			"error":                 "trader start blocked by the token gate: " + gate.Reason,
			"blocked":               true,
			"reason":                gate.Reason,
			"error_key":             "trader.start.token_over_limit",
			"model_id":              gate.ModelID,
			"model_name":            gate.ModelName,
			"context_window":        gate.ContextWindow,
			"max_output_tokens":     gate.MaxOutputTokens,
			"desired_output_budget": gate.DesiredOutputBudget,
			"output_budget":         gate.OutputBudget,
			"output_capped":         gate.OutputCapped,
			"estimate_total":        gate.EstimateTotal,
		})
		return nil, string(result)
	}
	if existing, err := a.traderManager.GetTrader(traderID); err == nil {
		if running, ok := existing.GetStatus()["is_running"].(bool); ok && running {
			return nil, marshalToolError("trader is already running")
		}
	}
	return &preparedTraderStart{fullCfg: fullCfg, gate: gate}, ""
}

type preparedTraderStop struct {
	fullCfg *store.TraderFullConfig
	runtime *trader.AutoTrader
}

func (a *Agent) prepareTraderStop(storeUserID, traderID string) (*preparedTraderStop, string) {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	if traderID == "" {
		return nil, marshalToolError("trader_id is required for stop")
	}
	if a.traderManager == nil {
		return nil, marshalToolError("trader manager unavailable")
	}
	fullCfg, err := a.store.Trader().GetFullConfig(uid, traderID)
	if err != nil {
		return nil, marshalToolError("trader not found or inaccessible: " + err.Error())
	}
	if fullCfg == nil || fullCfg.Trader == nil {
		return nil, marshalToolError("trader not found or inaccessible")
	}
	tr, err := a.traderManager.GetTrader(traderID)
	if err != nil {
		return nil, marshalToolError("trader not loaded: " + err.Error())
	}
	if running, ok := tr.GetStatus()["is_running"].(bool); ok && !running {
		return nil, marshalToolError("trader is already stopped")
	}
	return &preparedTraderStop{fullCfg: fullCfg, runtime: tr}, ""
}

func (a *Agent) prepareTraderDelete(storeUserID, traderID string) (*store.Trader, string) {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	if traderID == "" {
		return nil, marshalToolError("trader_id is required for delete")
	}
	existing, err := a.findOwnedTrader(uid, traderID)
	if err != nil {
		return nil, marshalToolError("failed to load traders: " + err.Error())
	}
	if existing == nil {
		return nil, marshalToolError("trader not found")
	}
	if a.isTraderRunningForProposal(existing) || existing.IsRunning {
		return nil, marshalToolError("trader is running; stop it before deleting")
	}
	return existing, ""
}

func (a *Agent) isTraderRunningForProposal(traderCfg *store.Trader) bool {
	if traderCfg == nil {
		return false
	}
	return traderCfg.ActiveDesire()
}

func (a *Agent) listOwnedBoundTraders(storeUserID, strategyID string) ([]ProposalAffectedTrader, error) {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	traders, err := a.store.Trader().ListByStrategyID(uid, strategyID)
	if err != nil {
		return nil, err
	}
	out := make([]ProposalAffectedTrader, 0, len(traders))
	for _, tr := range traders {
		if tr == nil || tr.UserID != uid {
			continue
		}
		out = append(out, ProposalAffectedTrader{
			TraderID:      tr.ID,
			TraderName:    tr.Name,
			IsRunning:     a.isTraderRunningForProposal(tr),
			DesiredState:  tr.DesiredState,
			RuntimeStatus: tr.RuntimeStatus,
		})
	}
	sortAffectedTraders(out)
	return out, nil
}

func sortAffectedTraders(out []ProposalAffectedTrader) {
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsRunning != out[j].IsRunning {
			return out[i].IsRunning
		}
		if out[i].TraderName != out[j].TraderName {
			return out[i].TraderName < out[j].TraderName
		}
		return out[i].TraderID < out[j].TraderID
	})
}

func (a *Agent) findOwnedTrader(storeUserID, traderID string) (*store.Trader, error) {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	traders, err := a.store.Trader().List(uid)
	if err != nil {
		return nil, err
	}
	for _, item := range traders {
		if item != nil && item.ID == traderID && item.UserID == uid {
			return item, nil
		}
	}
	return nil, nil
}

func marshalPendingProposalToolResult(proposal ActionProposal, lang string) string {
	instruction := "已向用户发送结构化确认卡片（尚未执行任何修改或启停操作）。请简明告知变更内容与影响范围，并请用户在卡片上确认或取消，切勿声称已生效。"
	if normalizeProposalLang(lang) == "en" {
		instruction = "A structured confirmation proposal card has been sent to the user (no write or start/stop has executed yet). Briefly summarize the proposed change and impact, and ask the user to confirm or cancel without claiming it has taken effect."
	}
	payload, _ := json.Marshal(map[string]any{
		"status":                "pending_confirmation",
		"pending_action":        true,
		"requires_confirmation": true,
		"executed":              false,
		"proposal":              proposal,
		"instruction":           instruction,
	})
	return string(payload)
}

func isPendingProposalToolResult(raw string) bool {
	var parsed struct {
		Status        string `json:"status"`
		PendingAction bool   `json:"pending_action"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return false
	}
	return parsed.Status == "pending_confirmation" && parsed.PendingAction
}

func pendingProposalFromToolResult(raw string) (ActionProposal, bool) {
	if !isPendingProposalToolResult(raw) {
		return ActionProposal{}, false
	}
	var parsed struct {
		Proposal ActionProposal `json:"proposal"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil || parsed.Proposal.ProposalID == "" {
		return ActionProposal{}, false
	}
	return parsed.Proposal, true
}

func formatPendingProposalReply(raw, lang string) string {
	var parsed struct {
		Proposal ActionProposal `json:"proposal"`
	}
	_ = json.Unmarshal([]byte(raw), &parsed)
	title := RenderProposalTitle(parsed.Proposal.ActionKind, parsed.Proposal.TargetName, false, lang)
	if normalizeProposalLang(lang) == "en" {
		if title != "" {
			return fmt.Sprintf("Confirmation required: %s Operation has not taken effect. Use the buttons on the card to confirm or cancel.", title)
		}
		return "A confirmation card has been sent. No changes have taken effect yet. Use the card buttons to confirm or cancel."
	}
	return fmt.Sprintf("已生成确认卡片（%s），操作尚未生效。请在原卡下方按钮确认或取消。", title)
}

func (a *Agent) maybeGateStrategyWriteTool(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string) (string, bool) {
	if a.store == nil {
		return marshalToolError("store unavailable"), true
	}
	var args manageStrategyArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return marshalToolError("invalid arguments: " + err.Error()), true
	}
	switch strings.TrimSpace(args.Action) {
	case "create":
		return a.proposeStrategyCreate(ctx, storeUserID, userID, lang, argsJSON, args), true
	case "duplicate":
		return a.proposeStrategyDuplicate(ctx, storeUserID, userID, lang, args), true
	case "update":
		return a.proposeStrategyUpdate(ctx, storeUserID, userID, lang, argsJSON, args), true
	case "delete":
		return a.proposeStrategyDelete(ctx, storeUserID, userID, lang, argsJSON, args), true
	default:
		return "", false
	}
}

func (a *Agent) maybeGateTraderWriteTool(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string) (string, bool) {
	if a.store == nil {
		return marshalToolError("store unavailable"), true
	}
	var args manageTraderArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return marshalToolError("invalid arguments: " + err.Error()), true
	}
	switch strings.TrimSpace(args.Action) {
	case "create":
		return a.proposeTraderCreate(ctx, storeUserID, userID, lang, argsJSON, args), true
	case "update":
		return a.proposeTraderUpdate(ctx, storeUserID, userID, lang, argsJSON, args), true
	case "start":
		return a.proposeTraderStart(ctx, storeUserID, userID, lang, argsJSON, strings.TrimSpace(args.TraderID)), true
	case "stop":
		return a.proposeTraderStop(ctx, storeUserID, userID, lang, argsJSON, strings.TrimSpace(args.TraderID)), true
	case "delete":
		return a.proposeTraderDelete(ctx, storeUserID, userID, lang, argsJSON, strings.TrimSpace(args.TraderID)), true
	default:
		return "", false
	}
}

func (a *Agent) proposeStrategyDuplicate(ctx context.Context, storeUserID string, userID int64, lang string, args manageStrategyArgs) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return marshalToolError("name is required for duplicate")
	}
	source, err := a.store.Strategy().Get(uid, strings.TrimSpace(args.StrategyID))
	if err != nil || source == nil {
		return marshalToolError("strategy not found")
	}
	var config map[string]any
	if err := json.Unmarshal([]byte(source.Config), &config); err != nil {
		return marshalToolError("failed to load source strategy config: " + err.Error())
	}
	for _, scope := range []map[string]any{config, mapValue(config, "ai_config")} {
		if risk, ok := scope["risk_control"].(map[string]any); ok {
			delete(risk, "max_positions")
			delete(risk, "max_margin_usage")
		}
	}
	createArgs := manageStrategyArgs{
		Action: "create", Name: name, Description: source.Description, Lang: lang,
		Config: config, AllowClamped: true,
	}
	raw, err := json.Marshal(createArgs)
	if err != nil {
		return marshalToolError("failed to serialize strategy arguments: " + err.Error())
	}
	return a.proposeStrategyCreate(ctx, uid, userID, lang, string(raw), createArgs)
}

func mapValue(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	value, _ := m[key].(map[string]any)
	return value
}

func (a *Agent) proposeStrategyCreate(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string, args manageStrategyArgs) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return marshalToolError("name is required for create")
	}
	if lockedField, ok := strategyConfigContainsLockedField(args.Config); ok {
		return marshalToolError(strategyLockedFieldError(lang, lockedField))
	}
	if errPayload := strategyConfigUnknownFieldError(args.Config); errPayload != "" {
		return errPayload
	}
	if err := a.ensureUniqueStrategyName(uid, name, ""); err != nil {
		return marshalToolError(err.Error())
	}
	defaultConfig := store.GetDefaultStrategyConfig(lang)
	var cfg any = defaultConfig
	var structuredWarnings []ProposalWarning
	if len(args.Config) > 0 {
		merged, err := store.MergeStrategyConfig(defaultConfig, args.Config)
		if err != nil {
			return marshalToolError("invalid strategy config: " + err.Error())
		}
		before := merged
		merged.ClampLimits()
		cfgLang := strings.TrimSpace(merged.Language)
		if cfgLang == "" {
			cfgLang = lang
		}
		clampStrings := store.StrategyClampWarnings(before, merged, cfgLang)
		structuredWarnings = strategyClampWarningItems(before, merged)
		if len(clampStrings) > 0 && !args.AllowClamped {
			return marshalToolError(formatRiskControlRefusalPrompt(cfgLang, clampStrings, riskControlConfirmPhrase(cfgLang)))
		}
		cfg = merged
	}
	strategyID := fmt.Sprintf("strategy_%d", time.Now().UnixNano())
	args.StrategyID = strategyID
	storedArgs, err := json.Marshal(args)
	if err != nil {
		return marshalToolError("failed to serialize strategy arguments: " + err.Error())
	}
	diff := diffStrategyConfigs(defaultConfig, cfg.(store.StrategyConfig))
	taskID, sessionGeneration := a.proposalMetaBinding(ctx, uid)
	proposal, err := a.ensureProposals().Create(ctx, uid, proposalMeta{
		TaskID: taskID, SessionGeneration: sessionGeneration,
		Channel:    proposalChannelFromContext(ctx),
		ObjectType: "strategy", Risk: "low",
		ToolName: "manage_strategy", ArgsJSON: string(storedArgs),
	}, ActionProposal{
		ActionKind:      ProposalActionStrategyCreate,
		TargetName:      name,
		Diff:            diff,
		AffectedTraders: []ProposalAffectedTrader{},
		Warnings:        dedupeProposalWarnings(structuredWarnings),
		Options:         defaultConfirmCancelOptions(lang, "primary"),
	})
	if err != nil {
		return marshalToolError("failed to persist strategy proposal: " + err.Error())
	}
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func buildSharedStrategyUpdateOptions(lang string, affectedCount int, defaultTargetID, defaultTargetName string) []ProposalOption {
	return []ProposalOption{
		{Key: ProposalOptionApplyShared, Style: "danger"},
		{
			Key: ProposalOptionForkForTrader, Style: "primary",
			TargetTraderID: defaultTargetID, TargetTraderName: defaultTargetName,
		},
		{Key: ProposalOptionCancel, Style: "secondary"},
	}
}

func defaultConfirmCancelOptions(lang, confirmStyle string) []ProposalOption {
	_ = lang
	return []ProposalOption{
		{Key: ProposalOptionConfirm, Style: confirmStyle},
		{Key: ProposalOptionCancel, Style: "secondary"},
	}
}

func BuildManualTradeProposalOptions(requiresLarge bool) []ProposalOption {
	if requiresLarge {
		return []ProposalOption{
			{Key: ProposalOptionConfirmLarge, Style: "danger"},
			{Key: ProposalOptionCancel, Style: "secondary"},
		}
	}
	return defaultConfirmCancelOptions("zh", "primary")
}

// BuildManualTradeProposalDiff produces the C2 structured business facts shared
// by Web and Telegram manual trade cards (no stored localized labels, no IDs).
func BuildManualTradeProposalDiff(ex *store.Exchange, spec ManualTradeSpec) []ProposalDiffItem {
	diff := []ProposalDiffItem{
		{Field: "account", Before: "", After: manualAccountLabel(ex)},
		{Field: "action", Before: "", After: spec.Action},
		{Field: "symbol", Before: "", After: strings.ToUpper(strings.TrimSpace(spec.Symbol))},
		{Field: "notional", Before: "", After: fmt.Sprintf("%.2f", spec.EstimatedNotional), Unit: "USDT"},
	}
	if spec.Quantity > 0 {
		diff = append(diff, ProposalDiffItem{Field: "quantity", Before: "", After: strconv.FormatFloat(spec.Quantity, 'f', -1, 64)})
	}
	if spec.Leverage > 0 {
		diff = append(diff, ProposalDiffItem{Field: "leverage", Before: "", After: strconv.Itoa(spec.Leverage), Unit: "x"})
	}
	if spec.EquityAtProposal > 0 {
		diff = append(diff, ProposalDiffItem{Field: "equity", Before: "", After: fmt.Sprintf("%.2f", spec.EquityAtProposal), Unit: "USDT"})
	}
	riskSrc := strings.TrimSpace(spec.RiskSource)
	if riskSrc == "" {
		riskSrc = "default"
	}
	diff = append(diff, ProposalDiffItem{Field: "risk_source", Before: "", After: riskSrc})
	if strings.HasPrefix(spec.Action, "open_") {
		if spec.StopLoss > 0 {
			diff = append(diff, ProposalDiffItem{Field: "stop_loss", Before: "", After: strconv.FormatFloat(spec.StopLoss, 'f', -1, 64)})
		}
		if spec.TakeProfit > 0 {
			diff = append(diff, ProposalDiffItem{Field: "take_profit", Before: "", After: strconv.FormatFloat(spec.TakeProfit, 'f', -1, 64)})
		}
	} else {
		if spec.PositionSide != "" {
			diff = append(diff, ProposalDiffItem{Field: "position_side", Before: "", After: strings.ToLower(spec.PositionSide)})
		}
		if spec.PositionQuantity > 0 {
			diff = append(diff, ProposalDiffItem{Field: "position_quantity", Before: "", After: strconv.FormatFloat(spec.PositionQuantity, 'f', -1, 64)})
		}
		if spec.LifecycleRevision > 0 {
			diff = append(diff, ProposalDiffItem{Field: "revision", Before: "", After: strconv.FormatInt(spec.LifecycleRevision, 10)})
		}
	}
	if spec.Action == "update_stop_loss" || spec.Action == "update_take_profit" {
		target := spec.StopLoss
		if spec.Action == "update_take_profit" {
			target = spec.TakeProfit
		}
		diff = append(diff, ProposalDiffItem{Field: "target_price", Before: "", After: strconv.FormatFloat(target, 'f', -1, 64)})
	}
	if spec.ObservedTakeProfitPrice > 0 || spec.ObservedTakeProfitQuantity > 0 {
		diff = append(diff,
			ProposalDiffItem{Field: "observed_take_profit_price", Before: "", After: strconv.FormatFloat(spec.ObservedTakeProfitPrice, 'f', -1, 64)},
			ProposalDiffItem{Field: "observed_take_profit_quantity", Before: "", After: strconv.FormatFloat(spec.ObservedTakeProfitQuantity, 'f', -1, 64)},
		)
	}
	if spec.ObservedStopLossPrice > 0 {
		diff = append(diff, ProposalDiffItem{Field: "observed_stop_loss_price", Before: "", After: strconv.FormatFloat(spec.ObservedStopLossPrice, 'f', -1, 64)})
	}
	if spec.ProtectionImpact != "" {
		diff = append(diff, ProposalDiffItem{Field: "protection_impact", Before: "", After: spec.ProtectionImpact})
	}
	if spec.Action == "set_trailing_stop" {
		diff = append(diff, ProposalDiffItem{Field: "trailing_offset_pct", Before: "", After: strconv.FormatFloat(spec.TrailingOffsetPct, 'f', -1, 64), Unit: "%"})
		if spec.TrailingActivationPrice > 0 {
			diff = append(diff, ProposalDiffItem{Field: "trailing_activation_price", Before: "", After: strconv.FormatFloat(spec.TrailingActivationPrice, 'f', -1, 64)})
		}
	}
	if spec.MaxLossAtStopUSD > 0 {
		diff = append(diff, ProposalDiffItem{Field: "max_loss_at_stop", Before: "", After: fmt.Sprintf("%.2f", spec.MaxLossAtStopUSD), Unit: "USDT"})
	}
	if spec.EstLiqPrice > 0 {
		diff = append(diff, ProposalDiffItem{Field: "est_liq_price", Before: "", After: strconv.FormatFloat(spec.EstLiqPrice, 'f', -1, 64)})
	}
	return diff
}

func BuildManualTradeProposalWarnings(spec ManualTradeSpec) []ProposalWarning {
	out := []ProposalWarning{}
	if strings.HasPrefix(spec.Action, "open_") {
		out = append(out, ProposalWarning{Code: "manual_protection_tag", Params: map[string]any{"tag": types.OrderTextManual}})
	}
	if spec.RequiresLarge {
		out = append(out, ProposalWarning{
			Code: "large_order_review", Params: map[string]any{"notional": fmt.Sprintf("%.2f", spec.EstimatedNotional), "unit": "USDT"},
		})
	}
	if spec.ProtectionImpact == "cancel_all_partial_and_replace_full" {
		p := map[string]any{}
		if sym := strings.TrimSpace(spec.Symbol); sym != "" {
			p["symbol"] = strings.ToUpper(sym)
		}
		out = append(out, ProposalWarning{Code: "protection_replace_full", Params: p})
	}
	return out
}

func (a *Agent) formatModelLabel(storeUserID, modelID string) string {
	if m, err := a.store.AIModel().Get(storeUserID, modelID); err == nil && m != nil {
		name := strings.TrimSpace(m.Name)
		custom := strings.TrimSpace(m.CustomModelName)
		if name != "" {
			if custom != "" && !strings.EqualFold(custom, name) {
				return name + " · " + custom
			}
			return name
		}
		if custom != "" {
			return custom
		}
	}
	return ""
}

func (a *Agent) formatExchangeLabel(storeUserID, exchangeID string) string {
	if ex, err := a.store.Exchange().GetByID(storeUserID, exchangeID); err == nil && ex != nil {
		return manualAccountLabel(ex)
	}
	return ""
}

func (a *Agent) formatStrategyLabel(storeUserID, strategyID string) string {
	if st, err := a.store.Strategy().Get(storeUserID, strategyID); err == nil && st != nil && strings.TrimSpace(st.Name) != "" {
		return st.Name
	}
	return ""
}

func formatMarginMode(isCross bool) string {
	if isCross {
		return "cross"
	}
	return "isolated"
}

func diffStrategyConfigs(before, after store.StrategyConfig) []ProposalDiffItem {
	beforeMap := structToJSONMap(before)
	afterMap := structToJSONMap(after)
	var items []ProposalDiffItem
	collectJSONMapDiff("", beforeMap, afterMap, &items)
	return items
}

func structToJSONMap(v any) map[string]any {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return m
}

func collectJSONMapDiff(prefix string, before, after map[string]any, out *[]ProposalDiffItem) {
	keysSet := make(map[string]struct{}, len(before)+len(after))
	for k := range before {
		keysSet[k] = struct{}{}
	}
	for k := range after {
		keysSet[k] = struct{}{}
	}
	keys := make([]string, 0, len(keysSet))
	for k := range keysSet {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		path := k
		if prefix != "" {
			path = prefix + "." + k
		}
		bv := before[k]
		av := after[k]
		bm, bIsMap := bv.(map[string]any)
		am, aIsMap := av.(map[string]any)
		if bIsMap || aIsMap {
			if bm == nil {
				bm = map[string]any{}
			}
			if am == nil {
				am = map[string]any{}
			}
			collectJSONMapDiff(path, bm, am, out)
			continue
		}
		bStr := formatDiffScalar(bv)
		aStr := formatDiffScalar(av)
		if bStr == aStr {
			continue
		}
		*out = append(*out, ProposalDiffItem{Field: path, Before: bStr, After: aStr})
	}
}

func formatDiffScalar(v any) string {
	switch val := v.(type) {
	case nil:
		return ""
	case string:
		runes := []rune(val)
		if len(runes) > 120 {
			return string(runes[:120]) + "..."
		}
		return val
	case bool:
		return strconv.FormatBool(val)
	case float64:
		if math.Trunc(val) == val {
			return strconv.FormatInt(int64(val), 10)
		}
		return strconv.FormatFloat(val, 'f', -1, 64)
	case []any:
		parts := make([]string, 0, len(val))
		for _, elem := range val {
			parts = append(parts, formatDiffScalar(elem))
		}
		return strings.Join(parts, ", ")
	default:
		b, _ := json.Marshal(val)
		return string(b)
	}
}

func dedupeNonEmptyStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// BuildStrategyClampWarnings returns structured clamp warnings for channels.
func BuildStrategyClampWarnings(before, after store.StrategyConfig) []ProposalWarning {
	return strategyClampWarningItems(before, after)
}

func strategyClampWarningItems(before, after store.StrategyConfig) []ProposalWarning {
	out := []ProposalWarning{}
	intField := func(field string, b, a int) {
		if b != a {
			out = append(out, ProposalWarning{Code: "strategy_clamp_field", Params: map[string]any{
				"field": field, "before": b, "after": a,
			}})
		}
	}
	fltField := func(field string, b, a float64) {
		if math.Abs(b-a) > 1e-9 {
			out = append(out, ProposalWarning{Code: "strategy_clamp_field", Params: map[string]any{
				"field": field, "before": b, "after": a,
			}})
		}
	}
	intField("risk_control.max_positions", before.RiskControl.MaxPositions, after.RiskControl.MaxPositions)
	intField("risk_control.btc_eth_max_leverage", before.RiskControl.BTCETHMaxLeverage, after.RiskControl.BTCETHMaxLeverage)
	intField("risk_control.altcoin_max_leverage", before.RiskControl.AltcoinMaxLeverage, after.RiskControl.AltcoinMaxLeverage)
	fltField("risk_control.position_percent", before.RiskControl.PositionPercent, after.RiskControl.PositionPercent)
	fltField("risk_control.min_risk_reward_ratio", before.RiskControl.MinRiskRewardRatio, after.RiskControl.MinRiskRewardRatio)
	fltField("risk_control.max_margin_usage", before.RiskControl.MaxMarginUsage, after.RiskControl.MaxMarginUsage)
	intField("risk_control.min_confidence", before.RiskControl.MinConfidence, after.RiskControl.MinConfidence)
	intField("indicators.klines.primary_count", before.Indicators.Klines.PrimaryCount, after.Indicators.Klines.PrimaryCount)
	if before.Indicators.Klines.PrimaryTimeframe != after.Indicators.Klines.PrimaryTimeframe {
		out = append(out, ProposalWarning{Code: "strategy_clamp_field", Params: map[string]any{
			"field": "indicators.klines.primary_timeframe", "before": before.Indicators.Klines.PrimaryTimeframe, "after": after.Indicators.Klines.PrimaryTimeframe,
		}})
	}
	return out
}

func tokenBudgetWarningItems(estimate store.TokenEstimate) []ProposalWarning {
	exceeded := estimate.ExceededModelLimits()
	basis := "estimated"
	if estimate.ObservedInputTokens > 0 {
		basis = "observed"
	}
	out := []ProposalWarning{}
	if len(exceeded) > 0 {
		out = append(out, ProposalWarning{Code: "token_budget_notice", Params: map[string]any{"basis": basis, "count": len(exceeded)}})
	}
	return out
}

// cleanOwnerDisplayText strips only control runes and caps display length so
// non-ASCII names like "主环境" are never rewritten into a bogus identifier.
func cleanOwnerDisplayText(raw string, maxRunes int) string {
	filtered := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(raw))
	runes := []rune(filtered)
	if len(runes) > maxRunes {
		runes = runes[:maxRunes]
	}
	return string(runes)
}

// traderStartEnvironmentBlock is a build-time precheck only. It is deliberately
// NOT placed in prepareTraderStart so existing pending cards confirming after an
// ownership change still go through atomic runtime failure (failed + 409 domain).
func traderStartEnvironmentBlock(accountKey, lang string) string {
	err := manager.CheckEnvironmentAssignment(accountKey)
	if err == nil {
		return ""
	}
	en := normalizeProposalLang(lang) == "en"
	var execErr *manager.ExecutionError
	if errors.As(err, &execErr) && execErr.Code == manager.ExecutionHandoffRequired {
		rawOwner := strings.TrimSpace(execErr.OwnerDeployment)
		owner := cleanOwnerDisplayText(rawOwner, 64)
		payload := map[string]any{
			"blocked": true,
			"code":    manager.ExecutionHandoffRequired,
		}
		if rawOwner != "" && !strings.ContainsFunc(rawOwner, unicode.IsControl) {
			fieldRunes := []rune(rawOwner)
			if len(fieldRunes) > 128 {
				fieldRunes = fieldRunes[:128]
			}
			payload["owner_deployment"] = string(fieldRunes)
		}
		if owner != "" {
			if en {
				payload["error"] = fmt.Sprintf("Account is owned by environment %q. Nothing started, no card created. Tell the user this environment name; start it there or complete an explicit handoff first.", owner)
			} else {
				payload["error"] = fmt.Sprintf("该交易所账户归属或交接至环境「%s」。当前环境不能启动，本次未启动，也未生成确认卡。请向用户明确说明归属环境名称为「%s」，并告知可前往该环境启动，或先完成显式跨环境交接。", owner, owner)
			}
		} else if en {
			payload["error"] = "Account belongs to another environment and cannot start here. Nothing started and no card was created. Complete an explicit cross-environment handoff first."
		} else {
			payload["error"] = "该交易所账户归属另一个运行环境，当前环境不能启动。本次未启动，也未生成确认卡；请先完成显式跨环境交接后再试。"
		}
		raw, _ := json.Marshal(payload)
		if harness.ScanToolResultJSON(string(raw)).Detected {
			fallback := "该交易所账户归属或交接至其他运行环境，当前环境不能启动。本次未启动，也未生成确认卡；请先核对归属环境或完成显式跨环境交接。"
			if en {
				fallback = "Account belongs to or was handed off to another environment and cannot start here. Nothing started and no card was created; verify the environment or complete an explicit handoff first."
			}
			safeRaw, _ := json.Marshal(map[string]any{
				"error":   fallback,
				"blocked": true,
				"code":    manager.ExecutionHandoffRequired,
			})
			return string(safeRaw)
		}
		return string(raw)
	}
	msg := "账户运行锁或共享卷不可用，本次未启动，也未生成确认卡；请检查共享锁卷配置后再试。"
	if en {
		msg = "Execution lock volume is unavailable. Nothing started and no card was created; check the shared lock volume configuration."
	}
	raw, _ := json.Marshal(map[string]any{
		"error":   msg,
		"blocked": true,
		"code":    manager.ExecutionLockUnavailable,
	})
	return string(raw)
}

func (a *Agent) proposeTraderStart(ctx context.Context, storeUserID string, userID int64, lang, argsJSON, traderID string) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	prep, errPayload := a.prepareTraderStart(uid, traderID)
	if errPayload != "" {
		return errPayload
	}
	if ex := prep.fullCfg.Exchange; ex != nil && ex.AccountKey != "" {
		if envBlock := traderStartEnvironmentBlock(ex.AccountKey, lang); envBlock != "" {
			return envBlock
		}
	}
	tr := prep.fullCfg.Trader
	taskID, sessionGeneration := a.proposalMetaBinding(ctx, uid)
	channel := proposalChannelFromContext(ctx)
	diff := []ProposalDiffItem{{
		Field: "is_running", Before: "stopped", After: "running",
	}}
	if fullCfg := prep.fullCfg; fullCfg.Strategy != nil && fullCfg.Strategy.Version > 0 {
		diff = append(diff, ProposalDiffItem{Field: "strategy_version", Before: "", After: strconv.FormatInt(fullCfg.Strategy.Version, 10)})
	}
	warnings := []ProposalWarning{}
	conflictWarnings := a.traderStartAccountConflictWarnings(ctx, uid, channel, *sessionGeneration, tr, prep.fullCfg.Exchange)
	warnings = append(warnings, conflictWarnings...)

	proposal, err := a.ensureProposals().Create(ctx, uid, proposalMeta{
		TaskID: taskID, SessionGeneration: sessionGeneration,
		Channel:    channel,
		ObjectType: "trader", ObjectID: tr.ID, ObjectVersion: traderConfigVersion(tr),
		Risk: "high", ToolName: "manage_trader", ArgsJSON: argsJSON,
	}, ActionProposal{
		ActionKind: ProposalActionTraderStart,
		TargetName: tr.Name,
		Diff:       diff,
		AffectedTraders: []ProposalAffectedTrader{{
			TraderID: tr.ID, TraderName: tr.Name, IsRunning: false,
			DesiredState: tr.DesiredState, RuntimeStatus: tr.RuntimeStatus,
		}},
		Warnings: dedupeProposalWarnings(warnings),
		Options:  defaultConfirmCancelOptions(lang, "primary"),
	})
	if err != nil {
		return marshalToolError("failed to persist trader proposal: " + err.Error())
	}
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func (a *Agent) traderStartAccountConflictWarnings(ctx context.Context, uid, channel string, generation int64, tr *store.Trader, ex *store.Exchange) []ProposalWarning {
	if tr == nil || a.store == nil {
		return nil
	}
	holderID := ""
	targetKey := ""
	if ex != nil {
		targetKey = strings.TrimSpace(ex.AccountKey)
	}
	if a.traderManager != nil {
		if targetKey != "" {
			holderID = a.traderManager.LiveAuthorityTraderID(targetKey, tr.ID)
		} else {
			for id, instance := range a.traderManager.GetAllTraders() {
				if id == tr.ID || instance == nil {
					continue
				}
				if running, ok := instance.GetStatus()["is_running"].(bool); !ok || !running {
					continue
				}
				otherRow, err := a.store.Trader().GetByID(id)
				if err == nil && otherRow != nil && otherRow.ExchangeID == tr.ExchangeID {
					holderID = id
					break
				}
			}
		}
	}
	out := BuildStartOccupancyWarnings(a.store, holderID, uid)
	out = append(out, BuildStartCardMutexWarnings(ctx, a.store, uid, channel, generation, tr, ex)...)
	return dedupeProposalWarnings(out)
}

// BuildStartOccupancyWarnings projects a verified live holder into safe warning
// codes, naming only same-user occupants and returning an opaque code otherwise.
func BuildStartOccupancyWarnings(st *store.Store, holderID, uid string) []ProposalWarning {
	if strings.TrimSpace(holderID) == "" || st == nil {
		return nil
	}
	if occupant, err := st.Trader().GetByID(holderID); err == nil && occupant != nil && occupant.UserID == uid {
		return []ProposalWarning{{Code: "account_occupied_running", Params: map[string]any{"occupant_name": occupant.Name}}}
	}
	return []ProposalWarning{{Code: "account_occupied_opaque", Params: map[string]any{}}}
}

// BuildStartCardMutexWarnings warns when another pending start card in the
// exact same (user, channel, generation) targets the same real account.
func BuildStartCardMutexWarnings(ctx context.Context, st *store.Store, uid, channel string, generation int64, tr *store.Trader, ex *store.Exchange) []ProposalWarning {
	if tr == nil || st == nil || uid == "" {
		return nil
	}
	if strings.TrimSpace(channel) == "" {
		channel = store.AgentTaskChannelWeb
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, _ = st.ActionProposal().ExpireDue(cctx, time.Now().UTC())
	pending, err := st.ActionProposal().ListPendingByAction(cctx, uid, channel, ProposalActionTraderStart, generation, tr.ID, 50)
	if err != nil || len(pending) == 0 {
		return nil
	}
	targetKey := ""
	if ex != nil {
		targetKey = strings.TrimSpace(ex.AccountKey)
	}
	keyCache := map[string]string{}
	exchangeKey := func(exchangeID string) string {
		if cached, ok := keyCache[exchangeID]; ok {
			return cached
		}
		val := ""
		if exRow, qErr := st.Exchange().GetByID(uid, exchangeID); qErr == nil && exRow != nil {
			val = strings.TrimSpace(exRow.AccountKey)
		}
		keyCache[exchangeID] = val
		return val
	}
	for _, row := range pending {
		if row.ObjectID == tr.ID {
			continue
		}
		otherTrader, tErr := st.Trader().GetByID(row.ObjectID)
		if tErr != nil || otherTrader == nil || otherTrader.UserID != uid {
			continue
		}
		otherKey := exchangeKey(otherTrader.ExchangeID)
		sameAccount := (targetKey != "" && otherKey == targetKey) ||
			((targetKey == "" || otherKey == "") && tr.ExchangeID != "" && otherTrader.ExchangeID == tr.ExchangeID)
		if !sameAccount {
			continue
		}
		return []ProposalWarning{{Code: "account_start_card_mutex", Params: map[string]any{"other_trader_name": otherTrader.Name}}}
	}
	return nil
}

// BuildPersistedLiveOccupantHolder returns the holder trader ID from the active
// execution grant for the account (used by Telegram backend where TraderManager
// is not in-process). Returns "" when no active grant exists.
func BuildPersistedLiveOccupantHolder(st *store.Store, accountKey string) string {
	if st == nil || strings.TrimSpace(accountKey) == "" {
		return ""
	}
	var holderID string
	_ = st.GormDB().Raw("SELECT trader_id FROM account_execution WHERE account_key = ? AND status = ? LIMIT 1", strings.TrimSpace(accountKey), store.AccountExecutionGranted).Scan(&holderID).Error
	return strings.TrimSpace(holderID)
}

func (a *Agent) proposeTraderStop(ctx context.Context, storeUserID string, userID int64, lang, argsJSON, traderID string) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	prep, errPayload := a.prepareTraderStop(uid, traderID)
	if errPayload != "" {
		return errPayload
	}
	tr := prep.fullCfg.Trader
	diff := []ProposalDiffItem{{Field: "is_running", Before: "running", After: "stopped"}}
	warnings := []ProposalWarning{
		{Code: "in_flight_order_stop", Params: map[string]any{}},
		{Code: "positions_protection_retained", Params: map[string]any{}},
	}
	taskID, sessionGeneration := a.proposalMetaBinding(ctx, uid)
	proposal, err := a.ensureProposals().Create(ctx, uid, proposalMeta{
		TaskID: taskID, SessionGeneration: sessionGeneration,
		Channel:    proposalChannelFromContext(ctx),
		ObjectType: "trader", ObjectID: tr.ID, ObjectVersion: traderConfigVersion(tr),
		Risk: "high", ToolName: "manage_trader", ArgsJSON: argsJSON,
	}, ActionProposal{
		ActionKind: ProposalActionTraderStop,
		TargetName: tr.Name,
		Diff:       diff,
		AffectedTraders: []ProposalAffectedTrader{{
			TraderID: tr.ID, TraderName: tr.Name, IsRunning: true,
			DesiredState: tr.DesiredState, RuntimeStatus: tr.RuntimeStatus,
		}},
		Warnings: dedupeProposalWarnings(warnings),
		Options:  defaultConfirmCancelOptions(lang, "danger"),
	})
	if err != nil {
		return marshalToolError("failed to persist trader proposal: " + err.Error())
	}
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func (a *Agent) proposeTraderDelete(ctx context.Context, storeUserID string, userID int64, lang, argsJSON, traderID string) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	existing, errPayload := a.prepareTraderDelete(uid, traderID)
	if errPayload != "" {
		return errPayload
	}
	diff := []ProposalDiffItem{{Field: "trader", Before: existing.Name, After: "deleted"}}
	taskID, sessionGeneration := a.proposalMetaBinding(ctx, uid)
	proposal, err := a.ensureProposals().Create(ctx, uid, proposalMeta{
		TaskID: taskID, SessionGeneration: sessionGeneration,
		Channel:    proposalChannelFromContext(ctx),
		ObjectType: "trader", ObjectID: existing.ID, ObjectVersion: traderConfigVersion(existing),
		Risk: "high", ToolName: "manage_trader", ArgsJSON: argsJSON,
	}, ActionProposal{
		ActionKind: ProposalActionTraderDelete,
		TargetName: existing.Name,
		Diff:       diff,
		AffectedTraders: []ProposalAffectedTrader{{
			TraderID: existing.ID, TraderName: existing.Name, IsRunning: false,
			DesiredState: existing.DesiredState, RuntimeStatus: existing.RuntimeStatus,
		}},
		Warnings: []ProposalWarning{{Code: "irreversible_delete", Params: map[string]any{"kind": "trader"}}},
		Options:  defaultConfirmCancelOptions(lang, "danger"),
	})
	if err != nil {
		return marshalToolError("failed to persist trader proposal: " + err.Error())
	}
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func (a *Agent) proposeStrategyUpdate(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string, args manageStrategyArgs) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	prep, errPayload := a.prepareStrategyUpdate(uid, lang, args)
	if errPayload != "" {
		return errPayload
	}
	diff := make([]ProposalDiffItem, 0)
	if prep.name != prep.existing.Name {
		diff = append(diff, ProposalDiffItem{Field: "name", Before: prep.existing.Name, After: prep.name})
	}
	if prep.description != prep.existing.Description {
		diff = append(diff, ProposalDiffItem{Field: "description", Before: prep.existing.Description, After: prep.description})
	}
	if prep.hasConfig {
		baseline := prep.existingConfig
		baseline.ClampLimits()
		diff = append(diff, diffStrategyConfigs(baseline, prep.mergedConfig)...)
	}
	affected, err := a.listOwnedBoundTraders(uid, prep.existing.ID)
	if err != nil {
		return marshalToolError("failed to list bound traders: " + err.Error())
	}
	var defaultTargetID, defaultTargetName string
	if wc := WorkspaceContextFromContext(ctx); wc != nil && strings.TrimSpace(wc.TraderID) != "" {
		for _, tr := range affected {
			if tr.TraderID == wc.TraderID {
				defaultTargetID = tr.TraderID
				defaultTargetName = tr.TraderName
				break
			}
		}
	}
	warnings := append([]ProposalWarning{}, prep.clampWarnings...)
	warnings = append(warnings, prep.tokenWarnings...)
	var options []ProposalOption
	if len(affected) >= 2 {
		warnings = append(warnings, ProposalWarning{Code: "strategy_shared_scope", Params: map[string]any{"count": len(affected)}})
		options = buildSharedStrategyUpdateOptions(lang, len(affected), defaultTargetID, defaultTargetName)
	} else {
		if len(affected) == 1 && affected[0].IsRunning {
			warnings = append(warnings, ProposalWarning{Code: "strategy_running_version_hold", Params: map[string]any{"trader_name": affected[0].TraderName}})
		}
		options = defaultConfirmCancelOptions(lang, "primary")
	}
	taskID, sessionGeneration := a.proposalMetaBinding(ctx, uid)
	proposal, err := a.ensureProposals().Create(ctx, uid, proposalMeta{
		TaskID: taskID, SessionGeneration: sessionGeneration,
		Channel:    proposalChannelFromContext(ctx),
		ObjectType: "strategy", ObjectID: prep.existing.ID, ObjectVersion: prep.existing.Version,
		Risk: "medium", ToolName: "manage_strategy", ArgsJSON: argsJSON,
	}, ActionProposal{
		ActionKind:      ProposalActionStrategyUpdate,
		TargetName:      prep.existing.Name,
		Diff:            diff,
		AffectedTraders: affected,
		Warnings:        dedupeProposalWarnings(warnings),
		Options:         options,
	})
	if err != nil {
		return marshalToolError("failed to persist strategy proposal: " + err.Error())
	}
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func (a *Agent) proposeStrategyDelete(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string, args manageStrategyArgs) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	strategyID := strings.TrimSpace(args.StrategyID)
	if strategyID == "" {
		return marshalToolError("strategy_id is required for delete")
	}
	existing, err := a.store.Strategy().Get(uid, strategyID)
	if err != nil || existing == nil {
		return marshalToolError("strategy not found")
	}
	if existing.IsDefault {
		return marshalToolError("cannot delete system default strategy")
	}
	if existing.UserID != uid {
		return marshalToolError("strategy not found")
	}
	affected, err := a.listOwnedBoundTraders(uid, strategyID)
	if err != nil {
		return marshalToolError("failed to check bound traders: " + err.Error())
	}
	if len(affected) > 0 {
		return marshalToolError(fmt.Sprintf("cannot delete strategy in use by %d trader(s) - reassign those traders first", len(affected)))
	}
	diff := []ProposalDiffItem{{Field: "strategy", Before: existing.Name, After: "deleted"}}
	taskID, sessionGeneration := a.proposalMetaBinding(ctx, uid)
	proposal, err := a.ensureProposals().Create(ctx, uid, proposalMeta{
		TaskID: taskID, SessionGeneration: sessionGeneration,
		Channel:    proposalChannelFromContext(ctx),
		ObjectType: "strategy", ObjectID: existing.ID, ObjectVersion: existing.Version,
		Risk: "high", ToolName: "manage_strategy", ArgsJSON: argsJSON,
	}, ActionProposal{
		ActionKind:      ProposalActionStrategyDelete,
		TargetName:      existing.Name,
		Diff:            diff,
		AffectedTraders: affected,
		Warnings:        []ProposalWarning{{Code: "irreversible_delete", Params: map[string]any{"kind": "strategy"}}},
		Options:         defaultConfirmCancelOptions(lang, "danger"),
	})
	if err != nil {
		return marshalToolError("failed to persist strategy proposal: " + err.Error())
	}
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func (a *Agent) proposeTraderUpdate(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string, args manageTraderArgs) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	prep, errPayload := a.prepareTraderUpdate(uid, args)
	if errPayload != "" {
		return errPayload
	}
	existing := prep.existing
	warnings := []ProposalWarning{}
	diff := make([]ProposalDiffItem, 0, 5)
	if prep.aiModelID != existing.AIModelID {
		diff = append(diff, ProposalDiffItem{
			Field: "ai_model_id", Before: a.formatModelLabel(uid, existing.AIModelID), After: a.formatModelLabel(uid, prep.aiModelID),
		})
	}
	if prep.exchangeID != existing.ExchangeID {
		diff = append(diff, ProposalDiffItem{
			Field: "exchange_id", Before: a.formatExchangeLabel(uid, existing.ExchangeID), After: a.formatExchangeLabel(uid, prep.exchangeID),
		})
		warnings = append(warnings, ProposalWarning{Code: "initial_balance_reset", Params: map[string]any{}})
	}
	if prep.strategyID != existing.StrategyID {
		diff = append(diff, ProposalDiffItem{
			Field: "strategy_id", Before: a.formatStrategyLabel(uid, existing.StrategyID), After: a.formatStrategyLabel(uid, prep.strategyID),
		})
	}
	if prep.scanIntervalMinutes != existing.ScanIntervalMinutes {
		diff = append(diff, ProposalDiffItem{
			Field: "scan_interval_minutes", Before: strconv.Itoa(existing.ScanIntervalMinutes),
			After: strconv.Itoa(prep.scanIntervalMinutes), Unit: "min",
		})
	}
	if prep.isCrossMargin != existing.IsCrossMargin {
		diff = append(diff, ProposalDiffItem{
			Field: "is_cross_margin", Before: formatMarginMode(existing.IsCrossMargin), After: formatMarginMode(prep.isCrossMargin),
		})
	}
	isRunning := a.isTraderRunningForProposal(existing)
	if isRunning {
		warnings = append(warnings, ProposalWarning{Code: "trader_running_reload", Params: map[string]any{"trader_name": existing.Name}})
	}
	taskID, sessionGeneration := a.proposalMetaBinding(ctx, uid)
	proposal, err := a.ensureProposals().Create(ctx, uid, proposalMeta{
		TaskID: taskID, SessionGeneration: sessionGeneration,
		Channel:    proposalChannelFromContext(ctx),
		ObjectType: "trader", ObjectID: existing.ID, ObjectVersion: traderConfigVersion(existing),
		Risk: "medium", ToolName: "manage_trader", ArgsJSON: argsJSON,
	}, ActionProposal{
		ActionKind: ProposalActionTraderUpdate,
		TargetName: existing.Name,
		Diff:       diff,
		AffectedTraders: []ProposalAffectedTrader{{
			TraderID: existing.ID, TraderName: existing.Name, IsRunning: isRunning,
			DesiredState: existing.DesiredState, RuntimeStatus: existing.RuntimeStatus,
		}},
		Warnings: dedupeProposalWarnings(warnings),
		Options:  defaultConfirmCancelOptions(lang, "primary"),
	})
	if err != nil {
		return marshalToolError("failed to persist trader proposal: " + err.Error())
	}
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func (a *Agent) proposeTraderCreate(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string, args manageTraderArgs) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return marshalToolError("name is required for create")
	}
	if err := a.ensureUniqueTraderName(uid, name, ""); err != nil {
		return marshalToolError(err.Error())
	}
	if err := a.validateTraderReferences(uid, args.AIModelID, args.ExchangeID, args.StrategyID); err != nil {
		return marshalToolError(err.Error())
	}
	exchangeCfg, err := a.store.Exchange().GetByID(uid, strings.TrimSpace(args.ExchangeID))
	if err != nil {
		return marshalToolError("failed to load exchange config: " + err.Error())
	}
	scanInterval := manualTraderScanIntervalMin
	if args.ScanIntervalMinutes != nil && *args.ScanIntervalMinutes > 0 {
		scanInterval = *args.ScanIntervalMinutes
		if scanInterval < manualTraderScanIntervalMin {
			scanInterval = manualTraderScanIntervalMin
		}
		if scanInterval > manualTraderScanIntervalMax {
			scanInterval = manualTraderScanIntervalMax
		}
	}
	initialBalance, err := traderInitialBalanceFetcher(exchangeCfg, uid)
	if err != nil {
		return marshalToolError("failed to auto-read trader initial balance from exchange: " + err.Error())
	}
	isCrossMargin := true
	if args.IsCrossMargin != nil {
		isCrossMargin = *args.IsCrossMargin
	}
	exchangeIDShort := strings.TrimSpace(args.ExchangeID)
	if len(exchangeIDShort) > 8 {
		exchangeIDShort = exchangeIDShort[:8]
	}
	effective := proposalTraderCreateArgs{
		Name: name, AIModelID: strings.TrimSpace(args.AIModelID), ExchangeID: strings.TrimSpace(args.ExchangeID),
		StrategyID: strings.TrimSpace(args.StrategyID), ScanIntervalMinutes: scanInterval, IsCrossMargin: isCrossMargin,
		InitialBalance: initialBalance,
		TraderID:       fmt.Sprintf("%s_%s_%s", exchangeIDShort, strings.TrimSpace(args.AIModelID), uuid.NewString()),
	}
	storedArgs, err := json.Marshal(effective)
	if err != nil {
		return marshalToolError("failed to serialize trader arguments: " + err.Error())
	}
	diff := []ProposalDiffItem{
		{Field: "name", Before: "", After: name},
		{Field: "ai_model_id", Before: "", After: a.formatModelLabel(uid, effective.AIModelID)},
		{Field: "exchange_id", Before: "", After: a.formatExchangeLabel(uid, effective.ExchangeID)},
		{Field: "strategy_id", Before: "", After: a.formatStrategyLabel(uid, effective.StrategyID)},
		{Field: "scan_interval_minutes", Before: "", After: strconv.Itoa(scanInterval), Unit: "min"},
		{Field: "is_cross_margin", Before: "", After: formatMarginMode(isCrossMargin)},
		{Field: "initial_balance", Before: "", After: strconv.FormatFloat(initialBalance, 'f', 2, 64), Unit: "USDT"},
		{Field: "desired_state", Before: "", After: "stopped"},
	}
	taskID, sessionGeneration := a.proposalMetaBinding(ctx, uid)
	proposal, err := a.ensureProposals().Create(ctx, uid, proposalMeta{
		TaskID: taskID, SessionGeneration: sessionGeneration,
		Channel:    proposalChannelFromContext(ctx),
		ObjectType: "trader", Risk: "medium",
		ToolName: "manage_trader", ArgsJSON: string(storedArgs),
	}, ActionProposal{
		ActionKind:      ProposalActionTraderCreate,
		TargetName:      name,
		Diff:            diff,
		AffectedTraders: []ProposalAffectedTrader{},
		Warnings:        []ProposalWarning{{Code: "create_does_not_start", Params: map[string]any{}}},
		Options:         defaultConfirmCancelOptions(lang, "primary"),
	})
	if err != nil {
		return marshalToolError("failed to persist trader proposal: " + err.Error())
	}
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}
