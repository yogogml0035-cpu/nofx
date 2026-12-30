package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"nofx/canonical"
	"nofx/kernel"
	"nofx/manager"
	"nofx/store"

	"gorm.io/gorm"
)

// TradeProposalExecutor is the typed seam for the trade intent family that
// ticket 15 builds in a parallel worktree. The proposal layer owns the card and
// the arbitration; the executor owns the intent write inside the same
// transaction. It is nil until 15/24 wires the real store.
type TradeProposalExecutor interface {
	ExecuteTradeProposal(ctx context.Context, tx *gorm.DB, p *store.ActionProposal, option string) (store.ProposalResult, error)
}

// tradeProposalPrevalidator is implemented by the real manual-trade executor.
// It performs the confirm-time external recheck before the proposal row is
// atomically resolved, keeping network reads outside the confirm transaction.
type tradeProposalPrevalidator interface {
	PrevalidateTradeProposal(ctx context.Context, uid string, row *store.ActionProposal, card ActionProposal, option string) (*preparedManualTrade, error)
}

// tradeProposalDispatcher commits the prepared intent through ticket 15's
// coordinator after the proposal row is confirmed. A retry on an already
// confirmed row is safe: only a prepared intent can reach the sender.
type tradeProposalDispatcher interface {
	DispatchTradeProposal(ctx context.Context, uid string, row *store.ActionProposal) (store.ProposalResult, error)
}

// proposalBeforeConfirmTxHook is a test synchronization seam between external
// prevalidation and the confirm transaction. Production leaves it nil.
var proposalBeforeConfirmTxHook func()

// preparedProposal carries everything the transaction validator and executor
// need. Prevalidation reads through the agent's store (outside the
// transaction); the transaction re-checks the version, ownership and affected
// set before the write.
type preparedProposal struct {
	lang             string
	targetTraderID   string
	warnings         []string
	strategy         *store.Strategy
	strategyRecord   *store.Strategy
	strategyConfig   string
	forked           *store.Strategy
	trader           *store.Trader
	traderRecord     *store.Trader
	traderFull       *store.TraderFullConfig
	gate             kernel.StrategyTokenGateResult
	stopPendingMarks int64
	runtimeResult    *store.ProposalResult
	manualTrade      *preparedManualTrade
}

// ConfirmProposal is the only authorization path for a card. A repeated
// confirm on a confirmed row returns the original result; a cancelled or
// superseded row returns 409; an expired row returns 410. The model is never
// called again.
func (a *Agent) ConfirmProposal(ctx context.Context, storeUserID, proposalID, option, targetTraderID, lang string) (*ProposalExecutionResult, error) {
	if a == nil || a.store == nil {
		return nil, fmt.Errorf("%w: store unavailable", ErrProposalValidation)
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	proposals := a.ensureProposals()

	card, ok := proposals.Get(ctx, uid, proposalID)
	if !ok {
		return nil, ErrProposalNotFound
	}
	row, err := a.store.ActionProposal().GetForUser(ctx, uid, card.ProposalID)
	if err != nil {
		return nil, err
	}
	targetTraderID = strings.TrimSpace(targetTraderID)
	if targetTraderID == "" && option == ProposalOptionForkForTrader {
		targetTraderID = proposalOptionTarget(row.Options, option)
	}
	effLang := normalizeProposalLang(lang)
	if strings.TrimSpace(lang) == "" {
		effLang = normalizeProposalLang(row.Lang)
	}

	switch card.Status {
	case ProposalStatusConfirmed:
		if card.ActionKind == ProposalActionTradeExecute {
			if dispatcher, ok := a.tradeExecutor.(tradeProposalDispatcher); ok {
				return a.confirmTradeProposalResult(ctx, uid, row, card, option, effLang, true, dispatcher)
			}
		}
		return a.executionResultFromCard(ctx, uid, card, option, effLang, true)
	case ProposalStatusExpired:
		return nil, ErrProposalExpired
	case ProposalStatusPending:
		resolvedOption, err := store.ResolveProposalOption(row.Options, option)
		if err != nil {
			return nil, err
		}
		option = resolvedOption
	default:
		return nil, ErrProposalAlreadyResolved
	}
	var (
		prep     *preparedProposal
		prepErr  error
		staleErr error
	)
	if err := a.checkProposalPolicy(ctx, card.ActionKind); err != nil {
		prepErr = err
	} else {
		prep, prepErr = a.prevalidateProposal(ctx, uid, row, card, option, strings.TrimSpace(targetTraderID), effLang)
	}
	if prepErr != nil {
		if !errors.Is(prepErr, ErrProposalStale) {
			return nil, prepErr
		}
		// The object moved after the card was shown. The store still
		// arbitrates: a row another confirm already committed returns its
		// result, a pending row is superseded and re-displayed.
		staleErr = prepErr
		prep = &preparedProposal{}
	}
	validate := a.txValidateProposal(prep)
	if staleErr != nil {
		validate = func(tx *gorm.DB, p *store.ActionProposal) error {
			return fmt.Errorf("%w: %v", store.ErrProposalStale, staleErr)
		}
	}
	if staleErr == nil && (card.ActionKind == ProposalActionTraderStop || card.ActionKind == ProposalActionTraderStart) {
		if proposalBeforeConfirmTxHook != nil {
			proposalBeforeConfirmTxHook()
		}
		claimed, resolvedOpt, already, claimErr := a.store.ActionProposal().ClaimExecuting(
			ctx, uid, card.ProposalID, option, proposals.now(),
			a.txValidateProposalBeforeRuntime(prep),
		)
		if claimErr != nil {
			if errors.Is(claimErr, ErrProposalStale) && claimErr != ErrProposalStale {
				return nil, &ProposalStaleError{Card: a.redisplayCard(ctx, uid, claimed, card, claimErr), err: claimErr}
			}
			return nil, claimErr
		}
		if already {
			confirmed, err := wireProposalFromStore(claimed)
			if err != nil {
				return nil, err
			}
			return a.executionResultFromCard(ctx, uid, confirmed, resolvedOpt, effLang, true)
		}
		var execErr error
		if card.ActionKind == ProposalActionTraderStop {
			execErr = a.runStopProposalAction(ctx, uid, prep)
		} else {
			execErr = a.runStartProposalAction(ctx, uid, prep)
		}
		var result store.ProposalResult
		if prep.runtimeResult != nil {
			result = *prep.runtimeResult
		}
		finCtx, finCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		finalRow, finalizeErr := a.store.ActionProposal().FinalizeExecuting(
			finCtx, uid, claimed.ID, proposals.now(), result, execErr,
		)
		finCancel()
		if execErr != nil {
			return nil, execErr
		}
		if finalizeErr != nil {
			return nil, finalizeErr
		}
		confirmed, err := wireProposalFromStore(finalRow)
		if err != nil {
			return nil, err
		}
		return a.executionResultFromCard(ctx, uid, confirmed, resolvedOpt, effLang, false)
	}
	if proposalBeforeConfirmTxHook != nil {
		proposalBeforeConfirmTxHook()
	}

	row, already, err := a.store.ActionProposal().Confirm(
		ctx, uid, card.ProposalID, option, proposals.now(),
		validate, a.txExecuteProposal(ctx, prep),
	)
	if err != nil {
		// Only an object or permission change re-displays a card. The bare
		// sentinel is the generation fence: the session was cleared, so
		// nothing is shown.
		if errors.Is(err, ErrProposalStale) && (staleErr != nil || err != ErrProposalStale) {
			return nil, &ProposalStaleError{Card: a.redisplayCard(ctx, uid, row, card, staleErr), err: err}
		}
		return nil, err
	}
	confirmed, err := wireProposalFromStore(row)
	if err != nil {
		return nil, err
	}
	if confirmed.ActionKind == ProposalActionTradeExecute {
		if dispatcher, ok := a.tradeExecutor.(tradeProposalDispatcher); ok {
			return a.confirmTradeProposalResult(ctx, uid, row, confirmed, option, effLang, already, dispatcher)
		}
	}
	result, err := a.executionResultFromCard(ctx, uid, confirmed, option, effLang, already)
	if err != nil {
		return nil, err
	}
	if !already {
		extra, warnings := a.afterProposalCommit(ctx, uid, confirmed, prep)
		if len(extra) > 0 {
			if result.Result == nil {
				result.Result = map[string]interface{}{}
			}
			for key, value := range extra {
				result.Result[key] = value
			}
		}
		result.Warnings = dedupeNonEmptyStrings(append(result.Warnings, warnings...))
	}
	return result, nil
}

// CancelProposal resolves a pending card as cancelled. It never writes config
// and never cancels an exchange order.
func (a *Agent) CancelProposal(ctx context.Context, storeUserID, proposalID, lang string) (*ProposalExecutionResult, error) {
	if a == nil || a.store == nil {
		return nil, ErrProposalNotFound
	}
	proposals := a.ensureProposals()
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	card, ok := proposals.Get(ctx, uid, proposalID)
	if !ok {
		return nil, ErrProposalNotFound
	}
	effLang := normalizeProposalLang(lang)
	if strings.TrimSpace(lang) == "" {
		if row, rowErr := a.store.ActionProposal().GetForUser(ctx, uid, card.ProposalID); rowErr == nil {
			effLang = normalizeProposalLang(row.Lang)
		}
	}
	row, err := a.store.ActionProposal().Cancel(ctx, uid, card.ProposalID, proposals.now())
	if err != nil {
		return nil, err
	}
	cancelled, err := wireProposalFromStore(row)
	if err != nil {
		return nil, err
	}
	msg := "已取消该操作，未执行任何修改。"
	if effLang == "en" {
		msg = "Action proposal cancelled. No change was made."
	}
	return &ProposalExecutionResult{
		ProposalID:    cancelled.ProposalID,
		Status:        ProposalStatusCancelled,
		ActionKind:    cancelled.ActionKind,
		Option:        ProposalOptionCancel,
		Message:       msg,
		RefreshScopes: []string{"workspace_summary", "traders", "strategies"},
		ProcessedAt:   proposals.now().UnixMilli(),
	}, nil
}

func (a *Agent) checkProposalPolicy(ctx context.Context, actionKind string) error {
	if actionKind != ProposalActionTradeExecute || sessionPolicyFromContext(ctx).CanExecuteTrade {
		return nil
	}
	// A lost permission is a stale card: the row is superseded and nothing
	// of it is shown again.
	return fmt.Errorf("%w: %w: trade permission revoked", ErrProposalStale, errProposalObjectUnreadable)
}

func (a *Agent) prevalidateProposal(ctx context.Context, uid string, row *store.ActionProposal, card ActionProposal, option, targetTraderID, lang string) (*preparedProposal, error) {
	if err := a.checkProposalObjectReadable(uid, card); err != nil {
		return nil, err
	}
	prep := &preparedProposal{lang: lang, targetTraderID: targetTraderID}
	var err error
	switch card.ActionKind {
	case ProposalActionStrategyCreate:
		err = a.prevalidateStrategyCreate(uid, lang, row.ArgsJSON, prep)
	case ProposalActionStrategyUpdate:
		err = a.prevalidateStrategyUpdate(uid, lang, row.ArgsJSON, card, option, targetTraderID, prep)
	case ProposalActionStrategyDelete:
		err = a.prevalidateStrategyDelete(uid, card, prep)
	case ProposalActionTraderCreate:
		err = a.prevalidateTraderCreate(uid, row.ArgsJSON, prep)
	case ProposalActionTraderUpdate:
		err = a.prevalidateTraderUpdate(uid, row.ArgsJSON, card, prep)
	case ProposalActionTraderStart:
		err = a.prevalidateTraderStart(uid, card, prep)
	case ProposalActionTraderStop:
		err = a.prevalidateTraderStop(uid, card, prep)
	case ProposalActionTraderDelete:
		err = a.prevalidateTraderDelete(uid, card, prep)
	case ProposalActionTradeExecute:
		if a.tradeExecutor == nil {
			return nil, fmt.Errorf("%w: trade proposal executor is not wired", ErrProposalExecution)
		}
		if prevalidator, ok := a.tradeExecutor.(tradeProposalPrevalidator); ok {
			prep.manualTrade, err = prevalidator.PrevalidateTradeProposal(ctx, uid, row, card, option)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported action kind %q", ErrProposalValidation, card.ActionKind)
	}
	if err != nil {
		return nil, err
	}
	if card.ObjectType == "strategy" && card.ObjectID != "" && card.ObjectVersion > 0 {
		current, getErr := a.store.Strategy().Get(uid, card.ObjectID)
		if getErr != nil || current == nil {
			return nil, fmt.Errorf("%w: strategy no longer exists", ErrProposalStale)
		}
		if current.Version != card.ObjectVersion {
			return nil, fmt.Errorf("%w: strategy version changed", ErrProposalStale)
		}
	}
	if card.ObjectType == "trader" && card.ObjectID != "" && card.ObjectVersion > 0 {
		current, getErr := a.store.Trader().GetByID(card.ObjectID)
		if getErr != nil || current == nil || current.UserID != uid {
			return nil, fmt.Errorf("%w: trader no longer exists", ErrProposalStale)
		}
		if traderConfigVersion(current) != card.ObjectVersion {
			return nil, fmt.Errorf("%w: trader changed", ErrProposalStale)
		}
	}
	return prep, nil
}

// checkProposalObjectReadable refuses a card whose object was deleted or
// re-owned after the user saw it. Nothing of it is shown again.
func (a *Agent) checkProposalObjectReadable(uid string, card ActionProposal) error {
	switch {
	case card.ObjectType == "strategy" && card.ObjectID != "":
		if current, err := a.store.Strategy().Get(uid, card.ObjectID); err != nil || current == nil || current.UserID != uid {
			return fmt.Errorf("%w: %w: strategy no longer exists", ErrProposalStale, errProposalObjectUnreadable)
		}
	case card.ObjectType == "trader" && card.ObjectID != "":
		if current, err := a.store.Trader().GetByID(card.ObjectID); err != nil || current == nil || current.UserID != uid {
			return fmt.Errorf("%w: %w: trader no longer exists", ErrProposalStale, errProposalObjectUnreadable)
		}
	}
	return nil
}

// redisplayCard is the card a 409 shows. The current state is rebuilt through
// the same builder the model's tool call used; a readable object the builder
// can no longer turn into a card falls back to the superseded card.
func (a *Agent) redisplayCard(ctx context.Context, uid string, row *store.ActionProposal, shown ActionProposal, cause error) *ActionProposal {
	if errors.Is(cause, errProposalObjectUnreadable) {
		return nil
	}
	if card, ok := a.rebuildProposalCard(ctx, uid, row); ok {
		return &card
	}
	shown.Status = ProposalStatusSuperseded
	return &shown
}

// rebuildProposalCard re-runs the card builder on the stored arguments, so the
// re-display shows the current object as a new pending card with its own id.
func (a *Agent) rebuildProposalCard(ctx context.Context, uid string, row *store.ActionProposal) (ActionProposal, bool) {
	if row == nil {
		return ActionProposal{}, false
	}
	ctx = WithProposalChannel(ctx, row.Channel)
	lang := normalizeProposalLang(row.Lang)
	var raw string
	switch row.ActionKind {
	case ProposalActionStrategyUpdate, ProposalActionStrategyDelete:
		raw, _ = a.maybeGateStrategyWriteTool(ctx, uid, 0, lang, row.ArgsJSON)
	case ProposalActionTraderUpdate, ProposalActionTraderStart, ProposalActionTraderStop, ProposalActionTraderDelete:
		raw, _ = a.maybeGateTraderWriteTool(ctx, uid, 0, lang, row.ArgsJSON)
	default:
		return ActionProposal{}, false
	}
	return pendingProposalFromToolResult(raw)
}

func (a *Agent) prevalidateStrategyCreate(uid, lang, argsJSON string, prep *preparedProposal) error {
	var args manageStrategyArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Errorf("%w: invalid stored strategy arguments", ErrProposalValidation)
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return fmt.Errorf("%w: strategy name is required", ErrProposalValidation)
	}
	if err := a.ensureUniqueStrategyName(uid, name, ""); err != nil {
		return fmt.Errorf("%w: %v", ErrProposalStale, err)
	}
	if lockedField, ok := strategyConfigContainsLockedField(args.Config); ok {
		return fmt.Errorf("%w: %s", ErrProposalValidation, strategyLockedFieldError(lang, lockedField))
	}
	if errPayload := strategyConfigUnknownFieldError(args.Config); errPayload != "" {
		return fmt.Errorf("%w: %s", ErrProposalValidation, errPayload)
	}
	defaultConfig := store.GetDefaultStrategyConfig(lang)
	var cfg any = defaultConfig
	var warnings []string
	if len(args.Config) > 0 {
		merged, err := store.MergeStrategyConfig(defaultConfig, args.Config)
		if err != nil {
			return fmt.Errorf("%w: invalid strategy config: %v", ErrProposalValidation, err)
		}
		before := merged
		merged.ClampLimits()
		cfgLang := strings.TrimSpace(merged.Language)
		if cfgLang == "" {
			cfgLang = lang
		}
		warnings = store.StrategyClampWarnings(before, merged, cfgLang)
		if len(warnings) > 0 && !args.AllowClamped {
			return fmt.Errorf("%w: %s", ErrProposalValidation, formatRiskControlRefusalPrompt(cfgLang, warnings, riskControlConfirmPhrase(cfgLang)))
		}
		cfg = merged
	}
	configJSON, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("%w: failed to serialize strategy config: %v", ErrProposalValidation, err)
	}
	prep.warnings = append(prep.warnings, warnings...)
	prep.strategyConfig = string(configJSON)
	prep.strategyRecord = &store.Strategy{
		ID:          strings.TrimSpace(args.StrategyID),
		UserID:      uid,
		Name:        name,
		Description: strings.TrimSpace(args.Description),
		IsDefault:   false,
		Config:      string(configJSON),
		Version:     1,
	}
	if prep.strategyRecord.ID == "" {
		prep.strategyRecord.ID = fmt.Sprintf("strategy_%d", a.ensureProposals().now().UnixNano())
	}
	return nil
}

func (a *Agent) prevalidateStrategyUpdate(uid, lang, argsJSON string, card ActionProposal, option, targetTraderID string, prep *preparedProposal) error {
	var args manageStrategyArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Errorf("%w: invalid stored strategy arguments", ErrProposalValidation)
	}
	prepTarget, errPayload := a.prepareStrategyUpdate(uid, lang, args)
	if errPayload != "" {
		return fmt.Errorf("%w: %s", ErrProposalValidation, toolErrorText(errPayload))
	}
	if prepTarget == nil || prepTarget.existing == nil {
		return fmt.Errorf("%w: strategy not found", ErrProposalValidation)
	}
	if prepTarget.existing.Version != card.ObjectVersion {
		return fmt.Errorf("%w: strategy version changed", ErrProposalStale)
	}
	affected, err := a.listOwnedBoundTraders(uid, prepTarget.existing.ID)
	if err != nil {
		return fmt.Errorf("%w: failed to list bound traders: %v", ErrProposalValidation, err)
	}
	if canonicalAffectedSet(affected) != canonicalAffectedSet(card.AffectedTraders) {
		return fmt.Errorf("%w: affected traders changed", ErrProposalStale)
	}
	prep.strategy = prepTarget.existing
	prep.strategyConfig = prepTarget.configJSON
	prep.warnings = append(prep.warnings, prepTarget.warnings...)

	if option != ProposalOptionForkForTrader {
		prep.strategyRecord = &store.Strategy{
			ID:          prepTarget.existing.ID,
			UserID:      uid,
			Name:        prepTarget.name,
			Description: prepTarget.description,
			Config:      prepTarget.configJSON,
		}
		return nil
	}
	return a.prevalidateStrategyFork(uid, argsJSON, targetTraderID, prepTarget, prep)
}

func (a *Agent) prevalidateStrategyFork(uid, argsJSON, targetTraderID string, update *preparedStrategyUpdate, prep *preparedProposal) error {
	targetID := strings.TrimSpace(targetTraderID)
	if targetID == "" {
		return fmt.Errorf("%w: target_trader_id is required for fork_for_trader", ErrProposalValidation)
	}
	targetTrader, err := a.store.Trader().GetByID(targetID)
	if err != nil || targetTrader == nil || targetTrader.UserID != uid {
		return fmt.Errorf("%w: target trader not found", ErrProposalValidation)
	}
	if targetTrader.StrategyID != update.existing.ID {
		return fmt.Errorf("%w: target trader is not bound to this strategy", ErrProposalValidation)
	}
	var args manageStrategyArgs
	_ = json.Unmarshal([]byte(argsJSON), &args)
	forkedName, err := a.pickUniqueForkedStrategyName(uid, update.existing.Name, targetTrader.Name, strings.TrimSpace(args.Name))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrProposalValidation, err)
	}
	description := update.existing.Description
	if trimmed := strings.TrimSpace(args.Description); trimmed != "" {
		description = trimmed
	}
	prep.forked = &store.Strategy{
		ID:          fmt.Sprintf("strategy_%d", a.ensureProposals().now().UnixNano()),
		UserID:      uid,
		Name:        forkedName,
		Description: description,
		IsDefault:   false,
		Config:      update.configJSON,
		Version:     1,
	}
	targetFullCfg, err := a.store.Trader().GetFullConfig(uid, targetTrader.ID)
	if err != nil || targetFullCfg == nil {
		return fmt.Errorf("%w: failed to load target trader config: %v", ErrProposalValidation, err)
	}
	if targetFullCfg.AIModel == nil || !targetFullCfg.AIModel.Enabled {
		return fmt.Errorf("%w: target trader's bound AI model is disabled", ErrProposalValidation)
	}
	prospectiveCfg := *targetFullCfg
	prospectiveCfg.Strategy = prep.forked
	live, observed, observedHash := a.traderLivePromptContext(uid, targetTrader.ID)
	gate := kernel.CheckStrategyTokenGateWithContext(&prospectiveCfg, live, observed, observedHash)
	if gate.Blocked {
		return fmt.Errorf("%w: trader update blocked by token gate: %s", ErrProposalValidation, gate.Reason)
	}
	prep.gate = gate
	prep.warnings = append(prep.warnings, gate.Notices...)
	prep.trader = targetTrader
	prep.targetTraderID = targetTrader.ID
	return nil
}

func (a *Agent) prevalidateStrategyDelete(uid string, card ActionProposal, prep *preparedProposal) error {
	existing, err := a.store.Strategy().Get(uid, card.ObjectID)
	if err != nil || existing == nil {
		return fmt.Errorf("%w: strategy not found", ErrProposalValidation)
	}
	if existing.IsDefault || existing.UserID != uid {
		return fmt.Errorf("%w: strategy cannot be deleted", ErrProposalValidation)
	}
	if existing.Version != card.ObjectVersion {
		return fmt.Errorf("%w: strategy version changed", ErrProposalStale)
	}
	affected, err := a.listOwnedBoundTraders(uid, existing.ID)
	if err != nil {
		return fmt.Errorf("%w: failed to check bound traders: %v", ErrProposalValidation, err)
	}
	if len(affected) > 0 {
		return fmt.Errorf("%w: strategy is still bound to %d trader(s)", ErrProposalStale, len(affected))
	}
	prep.strategy = existing
	return nil
}

func (a *Agent) prevalidateTraderCreate(uid, argsJSON string, prep *preparedProposal) error {
	var args proposalTraderCreateArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Errorf("%w: invalid stored trader arguments", ErrProposalValidation)
	}
	if strings.TrimSpace(args.Name) == "" {
		return fmt.Errorf("%w: trader name is required", ErrProposalValidation)
	}
	if err := a.ensureUniqueTraderName(uid, args.Name, ""); err != nil {
		return fmt.Errorf("%w: %v", ErrProposalStale, err)
	}
	if err := a.validateTraderReferences(uid, args.AIModelID, args.ExchangeID, args.StrategyID); err != nil {
		return fmt.Errorf("%w: %v", ErrProposalValidation, err)
	}
	prep.traderRecord = proposalTraderRecord(uid, args)
	return nil
}

func (a *Agent) prevalidateTraderUpdate(uid, argsJSON string, card ActionProposal, prep *preparedProposal) error {
	var args manageTraderArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Errorf("%w: invalid stored trader arguments", ErrProposalValidation)
	}
	update, errPayload := a.prepareTraderUpdate(uid, args)
	if errPayload != "" {
		return fmt.Errorf("%w: %s", ErrProposalValidation, toolErrorText(errPayload))
	}
	if update == nil || update.existing == nil {
		return fmt.Errorf("%w: trader not found", ErrProposalValidation)
	}
	if traderConfigVersion(update.existing) != card.ObjectVersion {
		return fmt.Errorf("%w: trader changed", ErrProposalStale)
	}
	if a.isTraderRunningForProposal(update.existing) != affectedRunning(card.AffectedTraders, update.existing.ID) {
		return fmt.Errorf("%w: trader running state changed", ErrProposalStale)
	}
	if update.exchangeID != update.existing.ExchangeID {
		marks := countStopPendingMarks(a.store, uid, update.existing.ID, update.existing.ExchangeID)
		report, err := a.store.Trader().Responsibilities(update.existing.ID, marks)
		if err != nil {
			return fmt.Errorf("%w: failed to inspect trader responsibilities: %v", ErrProposalValidation, err)
		}
		report.ActiveRun = update.existing.ActiveDesire()
		if report.Blocking() {
			return fmt.Errorf("%w: REBIND_REQUIRES_STOP: trader still holds responsibilities: %s", ErrProposalStale, strings.Join(report.Reasons(), ", "))
		}
		prep.stopPendingMarks = marks
	}
	prep.trader = update.existing
	prep.warnings = append(prep.warnings, update.warnings...)
	prep.traderRecord = &store.Trader{
		ID:                   update.existing.ID,
		UserID:               uid,
		Name:                 update.existing.Name,
		AIModelID:            update.aiModelID,
		ExchangeID:           update.exchangeID,
		StrategyID:           update.strategyID,
		InitialBalance:       update.existing.InitialBalance,
		ScanIntervalMinutes:  update.scanIntervalMinutes,
		IsCrossMargin:        update.isCrossMargin,
		ShowInCompetition:    update.existing.ShowInCompetition,
		BTCETHLeverage:       update.existing.BTCETHLeverage,
		AltcoinLeverage:      update.existing.AltcoinLeverage,
		TradingSymbols:       update.existing.TradingSymbols,
		CustomPrompt:         update.existing.CustomPrompt,
		OverrideBasePrompt:   update.existing.OverrideBasePrompt,
		SystemPromptTemplate: update.existing.SystemPromptTemplate,
	}
	return nil
}

func (a *Agent) prevalidateTraderStart(uid string, card ActionProposal, prep *preparedProposal) error {
	prepared, errPayload := a.prepareTraderStart(uid, card.ObjectID)
	if errPayload != "" {
		return fmt.Errorf("%w: %s", ErrProposalValidation, toolErrorText(errPayload))
	}
	if prepared == nil || prepared.fullCfg == nil || prepared.fullCfg.Trader == nil {
		return fmt.Errorf("%w: trader not found", ErrProposalValidation)
	}
	if traderConfigVersion(prepared.fullCfg.Trader) != card.ObjectVersion {
		return fmt.Errorf("%w: trader changed", ErrProposalStale)
	}
	if a.isTraderRunningForProposal(prepared.fullCfg.Trader) {
		return fmt.Errorf("%w: trader is already running", ErrProposalStale)
	}
	prep.traderFull = prepared.fullCfg
	prep.trader = prepared.fullCfg.Trader
	prep.gate = prepared.gate
	prep.warnings = append(prep.warnings, prepared.gate.Notices...)
	return nil
}

func (a *Agent) prevalidateTraderStop(uid string, card ActionProposal, prep *preparedProposal) error {
	prepared, errPayload := a.prepareTraderStop(uid, card.ObjectID)
	if errPayload != "" {
		return fmt.Errorf("%w: %s", ErrProposalValidation, toolErrorText(errPayload))
	}
	if prepared == nil || prepared.fullCfg == nil || prepared.fullCfg.Trader == nil {
		return fmt.Errorf("%w: trader not found", ErrProposalValidation)
	}
	if traderConfigVersion(prepared.fullCfg.Trader) != card.ObjectVersion {
		return fmt.Errorf("%w: trader changed", ErrProposalStale)
	}
	if !a.isTraderRunningForProposal(prepared.fullCfg.Trader) {
		return fmt.Errorf("%w: trader is already stopped", ErrProposalStale)
	}
	prep.traderFull = prepared.fullCfg
	prep.trader = prepared.fullCfg.Trader
	return nil
}

func (a *Agent) prevalidateTraderDelete(uid string, card ActionProposal, prep *preparedProposal) error {
	existing, errPayload := a.prepareTraderDelete(uid, card.ObjectID)
	if errPayload != "" {
		return fmt.Errorf("%w: %s", ErrProposalValidation, toolErrorText(errPayload))
	}
	if existing == nil {
		return fmt.Errorf("%w: trader not found", ErrProposalValidation)
	}
	if traderConfigVersion(existing) != card.ObjectVersion {
		return fmt.Errorf("%w: trader changed", ErrProposalStale)
	}
	marks := countStopPendingMarks(a.store, uid, existing.ID, existing.ExchangeID)
	report, err := a.store.Trader().Responsibilities(existing.ID, marks)
	if err != nil {
		return fmt.Errorf("%w: failed to inspect trader responsibilities: %v", ErrProposalValidation, err)
	}
	report.ActiveRun = existing.ActiveDesire()
	if report.Blocking() {
		return fmt.Errorf("%w: trader still holds responsibilities: %s", ErrProposalStale, strings.Join(report.Reasons(), ", "))
	}
	prep.trader = existing
	prep.stopPendingMarks = marks
	return nil
}

func countStopPendingMarks(st *store.Store, uid, traderID, exchangeID string) int64 {
	if st == nil || exchangeID == "" {
		return 0
	}
	ex, err := st.Exchange().GetByID(uid, exchangeID)
	if err != nil || ex == nil || ex.AccountKey == "" {
		return 0
	}
	pending, listErr := store.ListStopPending(ex.AccountKey)
	if listErr != nil {
		return 1
	}
	var marks int64
	for _, mark := range pending {
		if mark.UserID == uid && mark.TraderID == traderID {
			marks++
		}
	}
	return marks
}

func (a *Agent) txValidateProposalBeforeRuntime(prep *preparedProposal) store.ProposalValidator {
	return func(tx *gorm.DB, p *store.ActionProposal) error {
		var current store.Trader
		if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", p.ObjectID, p.UserID).First(&current).Error; err != nil {
			return err
		}
		if traderConfigVersion(&current) != p.ObjectVersion {
			return fmt.Errorf("%w: trader changed", store.ErrProposalStale)
		}
		switch p.ActionKind {
		case ProposalActionTraderStart:
			if current.ActiveDesire() {
				return fmt.Errorf("%w: trader is already running", store.ErrProposalStale)
			}
		case ProposalActionTraderStop:
			if !current.ActiveDesire() {
				return fmt.Errorf("%w: trader is already stopped", store.ErrProposalStale)
			}
		}
		if prep != nil {
			prep.trader = &current
		}
		return nil
	}
}

// txValidateProposal re-checks the object inside the confirm transaction. A
// stale object is marked superseded by the store and re-displayed (409).
func (a *Agent) txValidateProposal(prep *preparedProposal) store.ProposalValidator {
	return func(tx *gorm.DB, p *store.ActionProposal) error {
		switch p.ActionKind {
		case ProposalActionStrategyCreate:
			var count int64
			if err := tx.Model(&store.Strategy{}).Where("user_id = ? AND name = ?", p.UserID, prep.strategyRecord.Name).
				Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return fmt.Errorf("%w: strategy name already exists", store.ErrProposalStale)
			}
		case ProposalActionStrategyUpdate:
			var current store.Strategy
			if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", p.ObjectID, p.UserID).First(&current).Error; err != nil {
				return err
			}
			if current.Version != p.ObjectVersion {
				return fmt.Errorf("%w: strategy version changed", store.ErrProposalStale)
			}
			affected, err := affectedSetJSONTx(tx, p.UserID, current.ID)
			if err != nil {
				return err
			}
			if affected != p.AffectedSet {
				return fmt.Errorf("%w: affected traders changed", store.ErrProposalStale)
			}
			if prep.forked != nil {
				var target store.Trader
				if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", prep.targetTraderID, p.UserID).First(&target).Error; err != nil {
					return err
				}
				if target.StrategyID != current.ID {
					return fmt.Errorf("%w: target trader binding changed", store.ErrProposalStale)
				}
			}
		case ProposalActionStrategyDelete:
			var current store.Strategy
			if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", p.ObjectID, p.UserID).First(&current).Error; err != nil {
				return err
			}
			if current.Version != p.ObjectVersion {
				return fmt.Errorf("%w: strategy version changed", store.ErrProposalStale)
			}
			var bound int64
			if err := tx.Model(&store.Trader{}).Where("user_id = ? AND strategy_id = ?", p.UserID, current.ID).Count(&bound).Error; err != nil {
				return err
			}
			if bound > 0 {
				return fmt.Errorf("%w: strategy is still bound to traders", store.ErrProposalStale)
			}
		case ProposalActionTraderCreate:
			var count int64
			if err := tx.Model(&store.Trader{}).Where("user_id = ? AND name = ?", p.UserID, prep.traderRecord.Name).
				Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return fmt.Errorf("%w: trader name already exists", store.ErrProposalStale)
			}
		case ProposalActionTraderUpdate, ProposalActionTraderStart, ProposalActionTraderStop, ProposalActionTraderDelete:
			var current store.Trader
			if err := store.ProposalLock(tx).Where("id = ? AND user_id = ?", p.ObjectID, p.UserID).First(&current).Error; err != nil {
				return err
			}
			if traderConfigVersion(&current) != p.ObjectVersion {
				return fmt.Errorf("%w: trader changed", store.ErrProposalStale)
			}
			// Start and stop preconditions are checked in prevalidate before the
			// runtime action runs; by the time this transaction opens the action
			// has already moved the running state, so only the config version is
			// re-checked for those two kinds.
			switch p.ActionKind {
			case ProposalActionTraderDelete:
				if current.ActiveDesire() {
					return fmt.Errorf("%w: trader is running", store.ErrProposalStale)
				}
			case ProposalActionTraderUpdate:
				isRunning := current.ActiveDesire()
				if isRunning != affectedRunning(affectedFromJSON(p.AffectedSet), current.ID) {
					return fmt.Errorf("%w: trader running state changed", store.ErrProposalStale)
				}
				if prep.traderRecord.ExchangeID != current.ExchangeID {
					if current.ActiveDesire() {
						return fmt.Errorf("%w: REBIND_REQUIRES_STOP: stop trader before rebinding exchange", store.ErrProposalStale)
					}
					report, err := store.NewTraderStore(tx).Responsibilities(current.ID, prep.stopPendingMarks)
					if err != nil {
						return err
					}
					report.ActiveRun = current.ActiveDesire()
					if report.Blocking() {
						return fmt.Errorf("%w: trader still holds responsibilities: %s", store.ErrProposalStale, strings.Join(report.Reasons(), ", "))
					}
				}
			}
		case ProposalActionTradeExecute:
			if prep != nil && prep.manualTrade != nil {
				spec := prep.manualTrade.Spec
				if spec.LifecycleID != "" {
					var current store.PositionLifecycle
					if err := store.ProposalLock(tx).
						Where("id = ? AND end_at = 0", spec.LifecycleID).First(&current).Error; err != nil {
						return fmt.Errorf("%w: position lifecycle changed", store.ErrProposalStale)
					}
					if current.AccountKey != spec.AccountKey ||
						canonical.Symbol(current.Contract) != canonical.Symbol(spec.Symbol) ||
						canonical.Side(current.Side) != canonical.Side(manualSpecSide(spec)) ||
						current.Revision != spec.LifecycleRevision {
						return fmt.Errorf("%w: position lifecycle changed", store.ErrProposalStale)
					}
				}
			}
			return nil
		default:
			return fmt.Errorf("%w: unsupported action kind %q", ErrProposalValidation, p.ActionKind)
		}
		return nil
	}
}

// txExecuteProposal performs the deterministic write on the transaction the
// store opened. The processed state is written by the store in the same
// transaction.
func (a *Agent) txExecuteProposal(ctx context.Context, prep *preparedProposal) store.ProposalExecutor {
	return func(tx *gorm.DB, p *store.ActionProposal, option string) (store.ProposalResult, error) {
		switch p.ActionKind {
		case ProposalActionStrategyCreate:
			if err := tx.Create(prep.strategyRecord).Error; err != nil {
				return store.ProposalResult{}, err
			}
			return proposalResultFor(p, "strategy", prep.strategyRecord.ID, "created",
				map[string]any{"strategy": safeStrategyForTool(prep.strategyRecord)}, refreshScopesForProposal(p.ActionKind, "", nil))
		case ProposalActionStrategyUpdate:
			if option == ProposalOptionForkForTrader {
				return a.executeForkStrategyTx(tx, p, prep)
			}
			res := tx.Model(&store.Strategy{}).
				Where("id = ? AND user_id = ? AND version = ?", prep.strategyRecord.ID, p.UserID, p.ObjectVersion).
				Updates(map[string]any{
					"name":        prep.strategyRecord.Name,
					"description": prep.strategyRecord.Description,
					"config":      prep.strategyRecord.Config,
					"version":     p.ObjectVersion + 1,
					"updated_at":  a.ensureProposals().now(),
				})
			if res.Error != nil {
				return store.ProposalResult{}, res.Error
			}
			if res.RowsAffected != 1 {
				return store.ProposalResult{}, fmt.Errorf("%w: strategy version changed", store.ErrProposalStale)
			}
			return proposalResultFor(p, "strategy", prep.strategyRecord.ID, "saved",
				map[string]any{"strategy": safeStrategyForTool(prep.strategyRecord)},
				withTraderScopes(refreshScopesForProposal(p.ActionKind, "", prep.warnings), affectedFromJSON(p.AffectedSet)))
		case ProposalActionStrategyDelete:
			res := tx.Where("id = ? AND user_id = ? AND version = ?", p.ObjectID, p.UserID, p.ObjectVersion).
				Delete(&store.Strategy{})
			if res.Error != nil {
				return store.ProposalResult{}, res.Error
			}
			if res.RowsAffected != 1 {
				return store.ProposalResult{}, fmt.Errorf("%w: strategy version changed", store.ErrProposalStale)
			}
			return proposalResultFor(p, "strategy", p.ObjectID, "deleted", nil,
				refreshScopesForProposal(p.ActionKind, "", nil))
		case ProposalActionTraderCreate:
			if err := tx.Create(prep.traderRecord).Error; err != nil {
				return store.ProposalResult{}, err
			}
			return proposalResultFor(p, "trader", prep.traderRecord.ID, "created",
				map[string]any{"trader": safeTraderForTool(prep.traderRecord, false)},
				refreshScopesForProposal(p.ActionKind, prep.traderRecord.ID, nil))
		case ProposalActionTraderUpdate:
			updates := traderUpdateFieldsForProposal(prep.traderRecord)
			rebound := prep.trader != nil && prep.traderRecord.ExchangeID != prep.trader.ExchangeID
			if rebound {
				updates["initial_balance"] = 0
			}
			res := tx.Model(&store.Trader{}).
				Where("id = ? AND user_id = ?", prep.traderRecord.ID, p.UserID).
				Updates(updates)
			if res.Error != nil {
				return store.ProposalResult{}, res.Error
			}
			if res.RowsAffected != 1 {
				return store.ProposalResult{}, fmt.Errorf("%w: trader changed", store.ErrProposalStale)
			}
			if rebound {
				if err := tx.Create(&store.TraderAccountSegment{
					UserID: p.UserID, TraderID: prep.traderRecord.ID,
					FromExchangeID: prep.trader.ExchangeID, ToExchangeID: prep.traderRecord.ExchangeID,
					InitialBalanceReset: true, ChangedAt: a.ensureProposals().now().UnixMilli(),
				}).Error; err != nil {
					return store.ProposalResult{}, err
				}
			}
			return proposalResultFor(p, "trader", prep.traderRecord.ID, "saved",
				map[string]any{"trader": safeTraderForTool(prep.traderRecord, false), "initial_balance_reset": rebound},
				refreshScopesForProposal(p.ActionKind, prep.traderRecord.ID, prep.warnings))
		case ProposalActionTraderDelete:
			if _, err := store.NewTraderStore(tx).DeleteTx(p.UserID, p.ObjectID, prep.stopPendingMarks); err != nil {
				return store.ProposalResult{}, err
			}
			return proposalResultFor(p, "trader", p.ObjectID, "deleted", nil,
				refreshScopesForProposal(p.ActionKind, p.ObjectID, nil))
		case ProposalActionTraderStart, ProposalActionTraderStop:
			if prep.runtimeResult != nil {
				return *prep.runtimeResult, nil
			}
			return store.ProposalResult{}, fmt.Errorf("%w: runtime action produced no result", ErrProposalExecution)
		case ProposalActionTradeExecute:
			if a.tradeExecutor == nil {
				return store.ProposalResult{}, fmt.Errorf("%w: trade proposal executor is not wired", ErrProposalExecution)
			}
			return a.tradeExecutor.ExecuteTradeProposal(ctx, tx, p, option)
		default:
			return store.ProposalResult{}, fmt.Errorf("%w: unsupported action kind %q", ErrProposalValidation, p.ActionKind)
		}
	}
}

func proposalResultFor(p *store.ActionProposal, objectType, objectID, stage string, payload map[string]any, scopes []string) (store.ProposalResult, error) {
	if payload == nil {
		payload = map[string]any{}
	}
	payload["object_type"] = objectType
	payload["object_id"] = objectID
	return store.ProposalResult{
		OperationID:   "op_" + strings.TrimPrefix(p.ID, "prop_"),
		Stage:         stage,
		RefreshScopes: scopes,
		Payload:       payload,
	}, nil
}

func (a *Agent) executeForkStrategyTx(tx *gorm.DB, p *store.ActionProposal, prep *preparedProposal) (store.ProposalResult, error) {
	if prep.forked == nil || prep.targetTraderID == "" {
		return store.ProposalResult{}, fmt.Errorf("%w: fork target is missing", ErrProposalValidation)
	}
	if err := tx.Create(prep.forked).Error; err != nil {
		return store.ProposalResult{}, err
	}
	res := tx.Model(&store.Trader{}).
		Where("id = ? AND user_id = ?", prep.targetTraderID, p.UserID).
		Update("strategy_id", prep.forked.ID)
	if res.Error != nil {
		return store.ProposalResult{}, res.Error
	}
	if res.RowsAffected != 1 {
		return store.ProposalResult{}, fmt.Errorf("%w: target trader binding changed", store.ErrProposalStale)
	}
	return store.ProposalResult{
		OperationID: "op_" + strings.TrimPrefix(p.ID, "prop_"),
		Stage:       "forked",
		RefreshScopes: []string{
			"workspace_summary", "traders", "strategies", "trader:" + prep.targetTraderID, "status", "decisions",
		},
		Payload: map[string]any{
			"object_type": "strategy", "object_id": prep.forked.ID, "forked": true,
			"strategy": safeStrategyForTool(prep.forked), "trader_id": prep.targetTraderID,
		},
	}, nil
}

// afterProposalCommit applies the runtime side of a committed config write.
// It returns result fields and warnings the stored row cannot carry because
// they are only known after the trader manager reloaded the new config.
func (a *Agent) afterProposalCommit(ctx context.Context, uid string, card ActionProposal, prep *preparedProposal) (map[string]any, []string) {
	if a.traderManager == nil {
		return nil, nil
	}
	switch card.ActionKind {
	case ProposalActionTraderCreate, ProposalActionTraderUpdate:
		// Only a trader that actually ran can be reported as blocked by this
		// update; a restricted or recovering row is not running and keeps its
		// own reason.
		wasRunning := prep.trader != nil && prep.trader.Running()
		if card.ActionKind == ProposalActionTraderUpdate {
			a.traderManager.RemoveTrader(prep.traderRecord.ID)
			if err := a.traderManager.LoadUserTradersFromStore(a.store, uid); err != nil && wasRunning {
				a.log().Warn("failed to reload trader after proposal commit", "trader_id", prep.traderRecord.ID, "error", err)
				_ = a.store.Trader().MarkStopped(uid, prep.traderRecord.ID, store.TraderStopReasonRuntimeError+": reload_failed")
			}
		}
		persisted, err := a.store.Trader().GetByID(prep.traderRecord.ID)
		if err != nil || persisted == nil {
			return nil, nil
		}
		raw, err := json.Marshal(safeTraderForTool(persisted, persisted.Running()))
		if err != nil {
			return nil, nil
		}
		var traderPayload map[string]any
		if err := json.Unmarshal(raw, &traderPayload); err != nil {
			return nil, nil
		}
		extra := map[string]any{"trader": traderPayload}
		if !wasRunning || persisted.Running() {
			return extra, nil
		}
		stopReason := persisted.Reason
		if stopReason == "" {
			stopReason = persisted.LastStopReason
		}
		warning := fmt.Sprintf("机器人配置已更新，但当前配置未通过启动门禁，已持久化为停止状态：%s", stopReason)
		extra["start_blocked"] = true
		extra["last_stop_reason"] = stopReason
		extra["warning"] = warning
		return extra, []string{warning}
	case ProposalActionTraderDelete:
		a.traderManager.RemoveTrader(card.ObjectID)
	}
	return nil, nil
}

// traderConfigVersion fingerprints the settings a trader card can change.
// updated_at moves on every runtime write (prompt budget, run bookkeeping),
// so it cannot be the version a confirm is bound to.
func traderConfigVersion(t *store.Trader) int64 {
	if t == nil {
		return 0
	}
	raw, err := json.Marshal(map[string]any{
		"name": t.Name, "ai_model_id": t.AIModelID, "exchange_id": t.ExchangeID, "strategy_id": t.StrategyID,
		"scan_interval_minutes": t.ScanIntervalMinutes, "is_cross_margin": t.IsCrossMargin,
		"initial_balance": t.InitialBalance, "trading_symbols": t.TradingSymbols, "custom_prompt": t.CustomPrompt,
		"override_base_prompt": t.OverrideBasePrompt, "system_prompt_template": t.SystemPromptTemplate,
		"btc_eth_leverage": t.BTCETHLeverage, "altcoin_leverage": t.AltcoinLeverage,
		"show_in_competition": t.ShowInCompetition, "run_id": t.RunID,
	})
	if err != nil {
		return 0
	}
	sum := fnv.New64a()
	_, _ = sum.Write(raw)
	return int64(sum.Sum64() & 0x7fffffffffffffff)
}

func (a *Agent) runStopProposalAction(ctx context.Context, uid string, prep *preparedProposal) error {
	if prep.trader == nil {
		return fmt.Errorf("%w: trader is missing", ErrProposalValidation)
	}
	op, err := a.traderManager.StopTrader(a.store, uid, prep.trader.ID, manager.StopRequest{
		ExpectedRunID: prep.trader.RunID,
		Reason:        store.TraderStopReasonAgent,
	})
	switch {
	case errors.Is(err, manager.ErrStopTraderNotFound):
		return fmt.Errorf("%w: trader not found or inaccessible", ErrProposalValidation)
	case errors.Is(err, store.ErrStaleRunBatch):
		return fmt.Errorf("%w: the stop names an older run batch", ErrProposalStale)
	case errors.Is(err, manager.ErrStopDBUnconfirmed):
		return fmt.Errorf("%w: the stop intent was not confirmed in the database", ErrProposalExecution)
	case err != nil:
		return fmt.Errorf("%w: failed to stop trader: %v", ErrProposalExecution, err)
	}
	if op == nil {
		return fmt.Errorf("%w: stop returned no operation", ErrProposalExecution)
	}
	prep.runtimeResult = &store.ProposalResult{
		OperationID:   op.ID,
		Stage:         op.Status,
		RefreshScopes: refreshScopesForProposal(ProposalActionTraderStop, prep.trader.ID, nil),
		Payload: map[string]any{
			"object_type": "trader", "object_id": prep.trader.ID, "run_id": op.RunID,
			"status": op.Status, "reason": op.Reason, "cancel_items": op.CancelItems,
			"intent_written": op.IntentWritten, "authority_revoked": op.AuthorityRevoked,
			"mark_written": op.MarkWritten, "warning": kernel.InFlightOrderStopWarning(prep.lang),
		},
	}
	return nil
}

func (a *Agent) runStartProposalAction(ctx context.Context, uid string, prep *preparedProposal) error {
	if prep.trader == nil {
		return fmt.Errorf("%w: trader is missing", ErrProposalValidation)
	}
	started, errPayload := a.startTraderRuntime(ctx, uid, prep.trader.ID)
	if errPayload != "" {
		return fmt.Errorf("%w: failed to start trader: %s", ErrProposalExecution, toolErrorText(errPayload))
	}
	prep.warnings = append(prep.warnings, started.gate.Notices...)
	prep.runtimeResult = &store.ProposalResult{
		OperationID:   "op_start_" + strings.TrimPrefix(prep.trader.ID, "trader_"),
		Stage:         "running",
		RefreshScopes: refreshScopesForProposal(ProposalActionTraderStart, prep.trader.ID, nil),
		Payload: map[string]any{
			"object_type": "trader", "object_id": prep.trader.ID,
			"warnings": dedupeNonEmptyStrings(prep.warnings),
		},
	}
	return nil
}

func (a *Agent) executionResultFromCard(ctx context.Context, uid string, card ActionProposal, option, lang string, already bool) (*ProposalExecutionResult, error) {
	row, err := a.store.ActionProposal().GetForUser(ctx, uid, card.ProposalID)
	if err != nil {
		return nil, err
	}
	result, err := row.DecodeResult()
	if err != nil {
		return nil, err
	}
	msg := confirmedProposalMessage(card.ActionKind, lang)
	if already {
		if lang == "en" {
			msg = "This action was already processed. Returning the original result."
		} else {
			msg = "该操作已处理，返回原结果。"
		}
	}
	return &ProposalExecutionResult{
		ProposalID:       card.ProposalID,
		Status:           ProposalStatus(row.Status),
		ActionKind:       card.ActionKind,
		Option:           option,
		Message:          msg,
		Warnings:         dedupeNonEmptyStrings(card.Warnings),
		Result:           result.Payload,
		RefreshScopes:    result.RefreshScopes,
		OperationID:      result.OperationID,
		Stage:            result.Stage,
		ProcessedAt:      result.ProcessedAt,
		AlreadyProcessed: already,
	}, nil
}

func (a *Agent) confirmTradeProposalResult(
	ctx context.Context,
	uid string,
	row *store.ActionProposal,
	card ActionProposal,
	option, lang string,
	already bool,
	dispatcher tradeProposalDispatcher,
) (*ProposalExecutionResult, error) {
	res, err := dispatcher.DispatchTradeProposal(ctx, uid, row)
	if err != nil {
		return nil, err
	}
	current, err := a.store.ActionProposal().GetForUser(ctx, uid, card.ProposalID)
	if err != nil {
		return nil, err
	}
	previous, _ := current.DecodeResult()
	if res.OperationID == "" {
		res.OperationID = previous.OperationID
	}
	if res.OperationID == "" {
		res.OperationID = "op_" + strings.TrimPrefix(current.ID, "prop_")
	}
	if res.ProcessedAt == 0 {
		res.ProcessedAt = previous.ProcessedAt
	}
	if res.ProcessedAt == 0 {
		res.ProcessedAt = a.ensureProposals().now().UnixMilli()
	}
	if len(res.RefreshScopes) == 0 {
		res.RefreshScopes = tradeRefreshScopes()
	}
	rawResult, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	current.Result = string(rawResult)
	current.UpdatedAt = a.ensureProposals().now().UnixMilli()
	if err := a.store.ActionProposal().Update(ctx, current); err != nil {
		return nil, err
	}
	return &ProposalExecutionResult{
		ProposalID:       card.ProposalID,
		Status:           ProposalStatus(current.Status),
		ActionKind:       card.ActionKind,
		Option:           option,
		Message:          tradeProposalMessage(lang, res.Stage, res.Payload, already),
		Warnings:         dedupeNonEmptyStrings(card.Warnings),
		Result:           res.Payload,
		RefreshScopes:    res.RefreshScopes,
		OperationID:      res.OperationID,
		Stage:            res.Stage,
		ProcessedAt:      res.ProcessedAt,
		AlreadyProcessed: already,
	}, nil
}

func affectedRunning(affected []ProposalAffectedTrader, traderID string) bool {
	for _, item := range affected {
		if item.TraderID == traderID {
			return item.IsRunning
		}
	}
	return false
}

func affectedFromJSON(raw string) []ProposalAffectedTrader {
	var affected []ProposalAffectedTrader
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	_ = json.Unmarshal([]byte(raw), &affected)
	return affected
}

func canonicalAffectedSet(affected []ProposalAffectedTrader) string {
	return marshalProposalJSON(affected, []ProposalAffectedTrader{})
}

func affectedSetJSONTx(tx *gorm.DB, uid, strategyID string) (string, error) {
	var traders []store.Trader
	if err := tx.Where("user_id = ? AND strategy_id = ?", uid, strategyID).Find(&traders).Error; err != nil {
		return "", err
	}
	out := make([]ProposalAffectedTrader, 0, len(traders))
	for i := range traders {
		if traders[i].UserID != uid {
			continue
		}
		out = append(out, ProposalAffectedTrader{
			TraderID:      traders[i].ID,
			TraderName:    traders[i].Name,
			IsRunning:     traders[i].ActiveDesire(),
			DesiredState:  traders[i].DesiredState,
			RuntimeStatus: traders[i].RuntimeStatus,
		})
	}
	sortAffectedTraders(out)
	return marshalProposalJSON(out, []ProposalAffectedTrader{}), nil
}

func traderUpdateFieldsForProposal(record *store.Trader) map[string]any {
	updates := map[string]any{
		"name":                   record.Name,
		"ai_model_id":            record.AIModelID,
		"exchange_id":            record.ExchangeID,
		"strategy_id":            record.StrategyID,
		"is_cross_margin":        record.IsCrossMargin,
		"show_in_competition":    record.ShowInCompetition,
		"btc_eth_leverage":       record.BTCETHLeverage,
		"altcoin_leverage":       record.AltcoinLeverage,
		"trading_symbols":        record.TradingSymbols,
		"custom_prompt":          record.CustomPrompt,
		"override_base_prompt":   record.OverrideBasePrompt,
		"system_prompt_template": record.SystemPromptTemplate,
		"scan_interval_minutes":  record.ScanIntervalMinutes,
	}
	if record.InitialBalance > 0 {
		updates["initial_balance"] = record.InitialBalance
	}
	return updates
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

func refreshScopesForProposal(actionKind, traderID string, _ []string) []string {
	switch actionKind {
	case ProposalActionStrategyUpdate:
		return []string{"strategies", "workspace_summary", "traders", "status", "decisions"}
	case ProposalActionStrategyDelete:
		return []string{"strategies", "workspace_summary"}
	case ProposalActionStrategyCreate:
		return []string{"strategies", "workspace_summary"}
	case ProposalActionTraderCreate:
		return []string{"workspace_summary", "traders"}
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

// withTraderScopes adds every bound trader to the refresh list so the
// workspace reloads the rows a shared strategy save touches.
func withTraderScopes(scopes []string, affected []ProposalAffectedTrader) []string {
	out := append([]string(nil), scopes...)
	for _, item := range affected {
		if item.TraderID == "" {
			continue
		}
		out = append(out, "trader:"+item.TraderID)
	}
	return out
}

func confirmedProposalMessage(actionKind, lang string) string {
	if lang == "en" {
		switch actionKind {
		case ProposalActionStrategyCreate:
			return "Strategy created."
		case ProposalActionStrategyUpdate:
			return "Strategy updated."
		case ProposalActionStrategyDelete:
			return "Strategy deleted."
		case ProposalActionTraderCreate:
			return "Trader created in the stopped state."
		case ProposalActionTraderUpdate:
			return "Trader configuration updated."
		case ProposalActionTraderStart:
			return "Trader started."
		case ProposalActionTraderStop:
			return "Trader stopped."
		case ProposalActionTraderDelete:
			return "Trader deleted."
		case ProposalActionTradeExecute:
			return "Trade submitted."
		default:
			return ""
		}
	}
	switch actionKind {
	case ProposalActionStrategyCreate:
		return "策略已创建。"
	case ProposalActionStrategyUpdate:
		return "策略已更新。"
	case ProposalActionStrategyDelete:
		return "策略已删除。"
	case ProposalActionTraderCreate:
		return "交易员已创建，默认保持停止。"
	case ProposalActionTraderUpdate:
		return "交易员配置已更新。"
	case ProposalActionTraderStart:
		return "交易员已启动。"
	case ProposalActionTraderStop:
		return "交易员已停止。"
	case ProposalActionTraderDelete:
		return "交易员已删除。"
	case ProposalActionTradeExecute:
		return "交易已提交。"
	default:
		return ""
	}
}

func toolErrorText(raw string) string {
	var parsed struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err == nil && strings.TrimSpace(parsed.Error) != "" {
		return strings.TrimSpace(parsed.Error)
	}
	return strings.TrimSpace(raw)
}

func proposalOptionTarget(optionsJSON, option string) string {
	var options []ProposalOption
	if err := json.Unmarshal([]byte(optionsJSON), &options); err != nil {
		return ""
	}
	for _, opt := range options {
		if opt.Key == option {
			return strings.TrimSpace(opt.TargetTraderID)
		}
	}
	return ""
}
