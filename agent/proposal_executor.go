package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"nofx/kernel"
	"nofx/mcp"
	"nofx/store"
)

// ConfirmProposal atomically claims a pending ActionProposal and executes the
// approved write deterministically in Go with zero LLM round-trips.
func (a *Agent) ConfirmProposal(ctx context.Context, storeUserID, proposalID, option, targetTraderID, lang string) (*ProposalExecutionResult, error) {
	if a == nil || a.store == nil {
		return nil, fmt.Errorf("%w: store unavailable", ErrProposalValidation)
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	snapshot, resolvedOption, err := a.ensureProposals().claimForConfirm(uid, proposalID, option)
	if err != nil {
		return nil, err
	}

	effLang := strings.TrimSpace(lang)
	if effLang == "" {
		effLang = snapshot.lang
	}
	effLang = normalizeProposalLang(effLang)

	execResult, execErr := a.executeConfirmedProposal(withApprovedProposalToken(ctx), uid, snapshot, resolvedOption, strings.TrimSpace(targetTraderID), effLang)
	if execErr != nil {
		a.ensureProposals().finishConfirm(snapshot.proposal.ProposalID, false)
		return nil, execErr
	}
	a.ensureProposals().finishConfirm(snapshot.proposal.ProposalID, true)
	return execResult, nil
}

// CancelProposal transitions a pending ActionProposal to cancelled.
func (a *Agent) CancelProposal(ctx context.Context, storeUserID, proposalID, lang string) (*ProposalExecutionResult, error) {
	if a == nil {
		return nil, ErrProposalNotFound
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	rec, err := a.ensureProposals().cancel(uid, proposalID)
	if err != nil {
		return nil, err
	}
	effLang := strings.TrimSpace(lang)
	if effLang == "" {
		effLang = rec.lang
	}
	effLang = normalizeProposalLang(effLang)
	msg := "已取消该操作。"
	if effLang == "en" {
		msg = "Action proposal cancelled."
	}
	return &ProposalExecutionResult{
		ProposalID: rec.proposal.ProposalID,
		Status:     ProposalStatusCancelled,
		ActionKind: rec.proposal.ActionKind,
		Option:     ProposalOptionCancel,
		Message:    msg,
	}, nil
}

func (a *Agent) executeConfirmedProposal(
	ctx context.Context,
	storeUserID string,
	rec *storedActionProposal,
	option string,
	targetTraderID string,
	lang string,
) (*ProposalExecutionResult, error) {
	if rec.proposal.ActionKind == ProposalActionStrategyUpdate && option == ProposalOptionForkForTrader {
		return a.executeForkStrategyForTrader(storeUserID, rec, targetTraderID, lang)
	}
	return a.executeApprovedToolProposal(ctx, storeUserID, rec, option, lang)
}

func (a *Agent) executeApprovedToolProposal(
	ctx context.Context,
	storeUserID string,
	rec *storedActionProposal,
	option string,
	lang string,
) (*ProposalExecutionResult, error) {
	var strategyAffected []ProposalAffectedTrader
	var traderID string
	switch rec.proposal.ActionKind {
	case ProposalActionStrategyUpdate:
		var args manageStrategyArgs
		if err := json.Unmarshal([]byte(rec.rawArgsJSON), &args); err != nil {
			return nil, fmt.Errorf("%w: invalid stored strategy arguments", ErrProposalValidation)
		}
		strategyAffected, _ = a.listOwnedBoundTraders(storeUserID, strings.TrimSpace(args.StrategyID))
	case ProposalActionTraderUpdate, ProposalActionTraderStart, ProposalActionTraderStop, ProposalActionTraderDelete:
		var args manageTraderArgs
		if err := json.Unmarshal([]byte(rec.rawArgsJSON), &args); err != nil {
			return nil, fmt.Errorf("%w: invalid stored trader arguments", ErrProposalValidation)
		}
		traderID = strings.TrimSpace(args.TraderID)
	case ProposalActionStrategyDelete:
	default:
		return nil, fmt.Errorf("%w: unsupported action kind %q", ErrProposalValidation, rec.proposal.ActionKind)
	}

	raw := a.handleToolCall(ctx, storeUserID, rec.sessionUserID, lang, mcp.ToolCall{
		ID:   rec.proposal.ProposalID,
		Type: "function",
		Function: mcp.ToolCallFunction{
			Name:      rec.toolName,
			Arguments: rec.rawArgsJSON,
		},
	})
	parsed, err := parseToolJSONResult(raw)
	if err != nil {
		return nil, err
	}

	warnings := extractResultWarnings(parsed)
	if rec.proposal.ActionKind == ProposalActionTraderStop {
		warnings = []string{kernel.InFlightOrderStopWarning(lang)}
	}

	return &ProposalExecutionResult{
		ProposalID:    rec.proposal.ProposalID,
		Status:        ProposalStatusConfirmed,
		ActionKind:    rec.proposal.ActionKind,
		Option:        option,
		Message:       confirmedProposalMessage(rec.proposal.ActionKind, lang),
		Warnings:      dedupeNonEmptyStrings(warnings),
		Result:        parsed,
		RefreshScopes: dedupeNonEmptyStrings(refreshScopesForProposal(rec.proposal.ActionKind, traderID, strategyAffected)),
	}, nil
}

func refreshScopesForProposal(actionKind, traderID string, strategyAffected []ProposalAffectedTrader) []string {
	switch actionKind {
	case ProposalActionStrategyUpdate:
		scopes := []string{"strategies", "workspace_summary", "traders", "status", "decisions"}
		for _, tr := range strategyAffected {
			scopes = append(scopes, "trader:"+tr.TraderID)
		}
		return scopes
	case ProposalActionStrategyDelete:
		return []string{"strategies", "workspace_summary"}
	case ProposalActionTraderUpdate, ProposalActionTraderStart, ProposalActionTraderStop:
		scopes := []string{"workspace_summary", "traders", "status", "account", "positions", "decisions"}
		if traderID != "" {
			scopes = append(scopes, "trader:"+traderID)
		}
		return scopes
	case ProposalActionTraderDelete:
		return []string{"workspace_summary", "traders"}
	default:
		return nil
	}
}

func confirmedProposalMessage(actionKind, lang string) string {
	if lang == "en" {
		switch actionKind {
		case ProposalActionStrategyUpdate:
			return "Strategy updated."
		case ProposalActionStrategyDelete:
			return "Strategy deleted."
		case ProposalActionTraderUpdate:
			return "Trader configuration updated."
		case ProposalActionTraderStart:
			return "Trader started."
		case ProposalActionTraderStop:
			return "Trader stopped."
		case ProposalActionTraderDelete:
			return "Trader deleted."
		default:
			return ""
		}
	}
	switch actionKind {
	case ProposalActionStrategyUpdate:
		return "策略已更新。"
	case ProposalActionStrategyDelete:
		return "策略已删除。"
	case ProposalActionTraderUpdate:
		return "交易员配置已更新。"
	case ProposalActionTraderStart:
		return "交易员已启动。"
	case ProposalActionTraderStop:
		return "交易员已停止。"
	case ProposalActionTraderDelete:
		return "交易员已删除。"
	default:
		return ""
	}
}

func parseToolJSONResult(raw string) (map[string]interface{}, error) {
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return nil, fmt.Errorf("%w: unexpected tool output: %v", ErrProposalValidation, err)
	}
	if errText, ok := parsed["error"].(string); ok && strings.TrimSpace(errText) != "" {
		return nil, fmt.Errorf("%w: %s", ErrProposalValidation, errText)
	}
	return parsed, nil
}

func extractResultWarnings(parsed map[string]interface{}) []string {
	var warnings []string
	if w, ok := parsed["warning"].(string); ok && strings.TrimSpace(w) != "" {
		warnings = append(warnings, strings.TrimSpace(w))
	}
	if list, ok := parsed["warnings"].([]interface{}); ok {
		for _, item := range list {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				warnings = append(warnings, strings.TrimSpace(s))
			}
		}
	}
	return warnings
}

func (a *Agent) executeForkStrategyForTrader(storeUserID string, rec *storedActionProposal, targetTraderID, lang string) (*ProposalExecutionResult, error) {
	var args manageStrategyArgs
	if err := json.Unmarshal([]byte(rec.rawArgsJSON), &args); err != nil {
		return nil, fmt.Errorf("%w: invalid stored strategy arguments", ErrProposalValidation)
	}
	sourceID := strings.TrimSpace(args.StrategyID)
	if sourceID == "" {
		return nil, fmt.Errorf("%w: strategy_id is required", ErrProposalValidation)
	}

	targetID := strings.TrimSpace(targetTraderID)
	if targetID == "" {
		targetID = strings.TrimSpace(rec.defaultTargetID)
	}
	if targetID == "" {
		return nil, fmt.Errorf("%w: target_trader_id is required for fork_for_trader", ErrProposalValidation)
	}

	targetTrader, err := a.store.Trader().GetByID(targetID)
	if err != nil || targetTrader == nil {
		return nil, fmt.Errorf("%w: target trader not found", ErrProposalValidation)
	}
	if targetTrader.UserID != storeUserID {
		return nil, fmt.Errorf("%w: target trader does not belong to current user", ErrProposalForbidden)
	}
	if targetTrader.StrategyID != sourceID {
		return nil, fmt.Errorf("%w: target trader is not bound to this strategy", ErrProposalValidation)
	}

	source, err := a.store.Strategy().Get(storeUserID, sourceID)
	if err != nil || source == nil {
		return nil, fmt.Errorf("%w: source strategy not found", ErrProposalValidation)
	}
	if source.IsDefault || source.UserID != storeUserID {
		return nil, fmt.Errorf("%w: source strategy cannot be forked for edit", ErrProposalValidation)
	}

	if lockedField, ok := strategyConfigContainsLockedField(args.Config); ok {
		return nil, fmt.Errorf("%w: %s", ErrProposalValidation, strategyLockedFieldError(lang, lockedField))
	}
	if errPayload := strategyConfigUnknownFieldError(args.Config); errPayload != "" {
		return nil, fmt.Errorf("%w: %s", ErrProposalValidation, errPayload)
	}

	var existingConfig store.StrategyConfig
	if strings.TrimSpace(source.Config) != "" {
		if err := json.Unmarshal([]byte(source.Config), &existingConfig); err != nil {
			return nil, fmt.Errorf("%w: failed to parse source strategy config", ErrProposalValidation)
		}
	}
	merged := existingConfig
	var warnings []string
	if len(args.Config) > 0 {
		merged, err = store.MergeStrategyConfig(existingConfig, args.Config)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid strategy config: %v", ErrProposalValidation, err)
		}
		beforeClamp := merged
		merged.ClampLimits()
		cfgLang := strings.TrimSpace(merged.Language)
		if cfgLang == "" {
			cfgLang = lang
		}
		clampWarnings := store.StrategyClampWarnings(beforeClamp, merged, cfgLang)
		if len(clampWarnings) > 0 && !args.AllowClamped {
			return nil, fmt.Errorf("%w: %s", ErrProposalValidation, formatRiskControlRefusalPrompt(cfgLang, clampWarnings, riskControlConfirmPhrase(cfgLang)))
		}
		warnings = append(warnings, clampWarnings...)
	} else {
		merged.ClampLimits()
	}

	normalizedJSON, err := json.Marshal(merged)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to serialize forked strategy config", ErrProposalValidation)
	}

	forkedName, err := a.pickUniqueForkedStrategyName(storeUserID, source.Name, targetTrader.Name, strings.TrimSpace(args.Name))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProposalValidation, err)
	}
	description := source.Description
	if trimmed := strings.TrimSpace(args.Description); trimmed != "" {
		description = trimmed
	}

	forked := &store.Strategy{
		ID:          fmt.Sprintf("strategy_%d", time.Now().UnixNano()),
		UserID:      storeUserID,
		Name:        forkedName,
		Description: description,
		IsDefault:   false,
		Config:      string(normalizedJSON),
	}

	// Validate token gate and model state for the target trader before writing anything.
	targetFullCfg, err := a.store.Trader().GetFullConfig(storeUserID, targetTrader.ID)
	if err != nil || targetFullCfg == nil {
		return nil, fmt.Errorf("%w: failed to load target trader config: %v", ErrProposalValidation, err)
	}
	if targetFullCfg.AIModel == nil || !targetFullCfg.AIModel.Enabled {
		return nil, fmt.Errorf("%w: target trader's bound AI model is disabled", ErrProposalValidation)
	}
	prospectiveCfg := *targetFullCfg
	prospectiveCfg.Strategy = forked
	live, observed, observedHash := a.traderLivePromptContext(storeUserID, targetTrader.ID)
	gate := kernel.CheckStrategyTokenGateWithContext(&prospectiveCfg, live, observed, observedHash)
	if gate.Blocked {
		return nil, fmt.Errorf("%w: trader update blocked by token gate: %s", ErrProposalValidation, gate.Reason)
	}
	warnings = append(warnings, gate.Notices...)

	if err := a.store.Strategy().Create(forked); err != nil {
		return nil, fmt.Errorf("%w: failed to create forked strategy: %v", ErrProposalValidation, err)
	}

	rebindRaw := a.toolUpdateTrader(storeUserID, manageTraderArgs{
		Action:     "update",
		TraderID:   targetTrader.ID,
		StrategyID: forked.ID,
	})
	rebindParsed, err := parseToolJSONResult(rebindRaw)
	if err != nil {
		_ = a.store.Strategy().Delete(storeUserID, forked.ID)
		return nil, err
	}
	warnings = append(warnings, extractResultWarnings(rebindParsed)...)

	created, err := a.store.Strategy().Get(storeUserID, forked.ID)
	if err != nil || created == nil {
		created = forked
	}

	msg := fmt.Sprintf("已为交易员「%s」复制独立策略「%s」并完成切绑，原策略与其他交易员保持不变。", targetTrader.Name, created.Name)
	if lang == "en" {
		msg = fmt.Sprintf("Forked independent strategy %q for trader %q and rebound only that trader; the original strategy and other traders remain unchanged.", created.Name, targetTrader.Name)
	}

	return &ProposalExecutionResult{
		ProposalID: rec.proposal.ProposalID,
		Status:     ProposalStatusConfirmed,
		ActionKind: rec.proposal.ActionKind,
		Option:     ProposalOptionForkForTrader,
		Message:    msg,
		Warnings:   dedupeNonEmptyStrings(warnings),
		Result: map[string]interface{}{
			"status":             "ok",
			"action":             "update",
			"forked":             true,
			"source_strategy_id": source.ID,
			"strategy":           safeStrategyForTool(created),
			"trader":             rebindParsed["trader"],
		},
		RefreshScopes: []string{
			"workspace_summary",
			"traders",
			"strategies",
			"trader:" + targetTrader.ID,
			"status",
			"decisions",
		},
	}, nil
}

func (a *Agent) pickUniqueForkedStrategyName(storeUserID, sourceName, traderName, requestedName string) (string, error) {
	if requestedName != "" && !sameEntityName(requestedName, sourceName) {
		if err := a.ensureUniqueStrategyName(storeUserID, requestedName, ""); err == nil {
			return requestedName, nil
		}
	}
	base := fmt.Sprintf("%s (%s)", strings.TrimSpace(sourceName), strings.TrimSpace(traderName))
	if err := a.ensureUniqueStrategyName(storeUserID, base, ""); err == nil {
		return base, nil
	}
	for i := 2; i <= 50; i++ {
		candidate := fmt.Sprintf("%s - %d", base, i)
		if err := a.ensureUniqueStrategyName(storeUserID, candidate, ""); err == nil {
			return candidate, nil
		}
	}
	return fmt.Sprintf("%s - %d", base, time.Now().Unix()), nil
}
