package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"nofx/kernel"
	"nofx/mcp"
	"nofx/store"
)

type ProposalStatus string

const (
	ProposalStatusPending   ProposalStatus = "pending"
	ProposalStatusConfirmed ProposalStatus = "confirmed"
	ProposalStatusCancelled ProposalStatus = "cancelled"
	ProposalStatusExpired   ProposalStatus = "expired"
)

const (
	ProposalActionStrategyUpdate = "strategy.update"
	ProposalActionStrategyDelete = "strategy.delete"
	ProposalActionTraderUpdate   = "trader.update"
	ProposalActionTraderStart    = "trader.start"
	ProposalActionTraderStop     = "trader.stop"
	ProposalActionTraderDelete   = "trader.delete"

	ProposalOptionConfirm       = "confirm"
	ProposalOptionApplyShared   = "apply_shared"
	ProposalOptionForkForTrader = "fork_for_trader"
	ProposalOptionCancel        = "cancel"

	defaultProposalTTL       = 5 * time.Minute
	proposalRetentionWindow  = time.Hour
	proposalStoreMaxRetained = 512
)

var (
	ErrProposalNotFound        = errors.New("action proposal not found")
	ErrProposalForbidden       = errors.New("action proposal does not belong to current user")
	ErrProposalExpired         = errors.New("action proposal has expired")
	ErrProposalAlreadyResolved = errors.New("action proposal has already been resolved")
	ErrProposalInvalidOption   = errors.New("invalid action proposal option")
	ErrProposalValidation      = errors.New("action proposal validation failed")
)

type ProposalDiffItem struct {
	Field  string `json:"field"`
	Label  string `json:"label"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type ProposalAffectedTrader struct {
	TraderID   string `json:"trader_id"`
	TraderName string `json:"trader_name"`
	IsRunning  bool   `json:"is_running"`
}

type ProposalOption struct {
	Key            string `json:"key"`
	Label          string `json:"label"`
	Description    string `json:"description,omitempty"`
	Style          string `json:"style,omitempty"`
	TargetTraderID string `json:"target_trader_id,omitempty"`
}

type ActionProposal struct {
	ProposalID      string                   `json:"proposal_id"`
	ActionKind      string                   `json:"action_kind"`
	Title           string                   `json:"title"`
	Summary         string                   `json:"summary"`
	Diff            []ProposalDiffItem       `json:"diff"`
	AffectedTraders []ProposalAffectedTrader `json:"affected_traders"`
	Warnings        []string                 `json:"warnings,omitempty"`
	Options         []ProposalOption         `json:"options"`
	ExpiresAt       time.Time                `json:"expires_at"`
	Status          ProposalStatus           `json:"status"`
}

type ProposalExecutionResult struct {
	ProposalID    string                 `json:"proposal_id"`
	Status        ProposalStatus         `json:"status"`
	ActionKind    string                 `json:"action_kind"`
	Option        string                 `json:"option,omitempty"`
	Message       string                 `json:"message"`
	Warnings      []string               `json:"warnings,omitempty"`
	Result        map[string]interface{} `json:"result,omitempty"`
	RefreshScopes []string               `json:"refresh_scopes,omitempty"`
}

type proposalEventEmitterKey struct{}
type approvedProposalTokenKey struct{}

func withProposalEventEmitter(ctx context.Context, onEvent func(event, data string)) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if onEvent == nil {
		return ctx
	}
	return context.WithValue(ctx, proposalEventEmitterKey{}, onEvent)
}

func emitActionProposalEvent(ctx context.Context, proposal ActionProposal) {
	if ctx == nil {
		return
	}
	onEvent, ok := ctx.Value(proposalEventEmitterKey{}).(func(event, data string))
	if !ok || onEvent == nil {
		return
	}
	raw, err := json.Marshal(proposal)
	if err != nil {
		return
	}
	onEvent(StreamEventActionProposal, string(raw))
}

func withApprovedProposalToken(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, approvedProposalTokenKey{}, true)
}

func hasApprovedProposalToken(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, ok := ctx.Value(approvedProposalTokenKey{}).(bool)
	return ok && v
}

type storedActionProposal struct {
	proposal        ActionProposal
	storeUserID     string
	sessionUserID   int64
	lang            string
	toolName        string
	rawArgsJSON     string
	defaultTargetID string
	createdAt       time.Time
	executing       bool
}

type actionProposalStore struct {
	mu      sync.Mutex
	items   map[string]*storedActionProposal
	order   []string
	nowFunc func() time.Time
	ttl     time.Duration
}

func newActionProposalStore() *actionProposalStore {
	return &actionProposalStore{
		items:   make(map[string]*storedActionProposal),
		nowFunc: time.Now,
		ttl:     defaultProposalTTL,
	}
}

func (s *actionProposalStore) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc().UTC()
	}
	return time.Now().UTC()
}

func (s *actionProposalStore) effectiveTTL() time.Duration {
	if s.ttl > 0 {
		return s.ttl
	}
	return defaultProposalTTL
}

func generateProposalID() string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return "prop_" + hex.EncodeToString(buf[:])
	}
	return fmt.Sprintf("prop_%d", time.Now().UnixNano())
}

func cloneActionProposal(p ActionProposal) ActionProposal {
	cp := p
	if p.Diff != nil {
		cp.Diff = append([]ProposalDiffItem(nil), p.Diff...)
	} else {
		cp.Diff = make([]ProposalDiffItem, 0)
	}
	if p.AffectedTraders != nil {
		cp.AffectedTraders = append([]ProposalAffectedTrader(nil), p.AffectedTraders...)
	} else {
		cp.AffectedTraders = make([]ProposalAffectedTrader, 0)
	}
	if p.Warnings != nil {
		cp.Warnings = append([]string(nil), p.Warnings...)
	}
	if p.Options != nil {
		cp.Options = append([]ProposalOption(nil), p.Options...)
	} else {
		cp.Options = make([]ProposalOption, 0)
	}
	return cp
}

func (s *actionProposalStore) Create(
	storeUserID string,
	sessionUserID int64,
	lang string,
	toolName string,
	rawArgsJSON string,
	defaultTargetID string,
	draft ActionProposal,
) ActionProposal {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	s.pruneLocked(now)

	proposal := cloneActionProposal(draft)
	proposal.ProposalID = generateProposalID()
	proposal.ExpiresAt = now.Add(s.effectiveTTL())
	proposal.Status = ProposalStatusPending

	uid := normalizeWorkspaceStoreUserID(storeUserID)
	s.items[proposal.ProposalID] = &storedActionProposal{
		proposal:        proposal,
		storeUserID:     uid,
		sessionUserID:   sessionUserID,
		lang:            normalizeProposalLang(lang),
		toolName:        toolName,
		rawArgsJSON:     rawArgsJSON,
		defaultTargetID: strings.TrimSpace(defaultTargetID),
		createdAt:       now,
	}
	s.order = append(s.order, proposal.ProposalID)
	return cloneActionProposal(proposal)
}

func (s *actionProposalStore) pruneLocked(now time.Time) {
	if len(s.order) <= proposalStoreMaxRetained {
		return
	}
	kept := make([]string, 0, len(s.order))
	for _, id := range s.order {
		rec, ok := s.items[id]
		if !ok {
			continue
		}
		if rec.proposal.Status == ProposalStatusPending && !now.Before(rec.proposal.ExpiresAt) {
			rec.proposal.Status = ProposalStatusExpired
		}
		if rec.proposal.Status != ProposalStatusPending && !rec.executing && now.Sub(rec.createdAt) > proposalRetentionWindow {
			delete(s.items, id)
			continue
		}
		kept = append(kept, id)
	}
	s.order = kept
}

func (s *actionProposalStore) Get(proposalID string) (ActionProposal, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.items[strings.TrimSpace(proposalID)]
	if !ok {
		return ActionProposal{}, false
	}
	now := s.now()
	if rec.proposal.Status == ProposalStatusPending && !now.Before(rec.proposal.ExpiresAt) {
		rec.proposal.Status = ProposalStatusExpired
	}
	return cloneActionProposal(rec.proposal), true
}

func (s *actionProposalStore) LatestPendingForUser(storeUserID string, sessionUserID int64) (ActionProposal, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	now := s.now()
	for i := len(s.order) - 1; i >= 0; i-- {
		rec, ok := s.items[s.order[i]]
		if !ok {
			continue
		}
		if rec.storeUserID != uid {
			continue
		}
		if sessionUserID != 0 && rec.sessionUserID != 0 && rec.sessionUserID != sessionUserID {
			continue
		}
		if rec.proposal.Status == ProposalStatusPending && !now.Before(rec.proposal.ExpiresAt) {
			rec.proposal.Status = ProposalStatusExpired
			continue
		}
		if rec.proposal.Status == ProposalStatusPending && !rec.executing {
			return cloneActionProposal(rec.proposal), true
		}
	}
	return ActionProposal{}, false
}

func (s *actionProposalStore) CancelBySessionUser(sessionUserID int64) {
	if sessionUserID == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range s.items {
		if rec.sessionUserID == sessionUserID && rec.proposal.Status == ProposalStatusPending && !rec.executing {
			rec.proposal.Status = ProposalStatusCancelled
		}
	}
}

func (a *Agent) ensureProposals() *actionProposalStore {
	if a.proposals == nil {
		a.proposals = newActionProposalStore()
	}
	return a.proposals
}

func normalizeProposalLang(lang string) string {
	if strings.EqualFold(strings.TrimSpace(lang), "en") {
		return "en"
	}
	return "zh"
}

type manageStrategyArgs struct {
	Action       string         `json:"action"`
	StrategyID   string         `json:"strategy_id"`
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	Lang         string         `json:"lang"`
	AllowClamped bool           `json:"allow_clamped_update"`
	Confirmed    bool           `json:"confirmed"`
	Config       map[string]any `json:"config"`
}

func (a *Agent) isTraderRunningForProposal(traderCfg *store.Trader) bool {
	if traderCfg == nil {
		return false
	}
	if rt, ok := a.lookupTraderRuntime(traderCfg.ID); ok && rt != nil {
		if running, ok := rt.GetStatus()["is_running"].(bool); ok {
			return running
		}
	}
	return traderCfg.IsRunning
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
			TraderID:   tr.ID,
			TraderName: tr.Name,
			IsRunning:  a.isTraderRunningForProposal(tr),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsRunning != out[j].IsRunning {
			return out[i].IsRunning
		}
		if out[i].TraderName != out[j].TraderName {
			return out[i].TraderName < out[j].TraderName
		}
		return out[i].TraderID < out[j].TraderID
	})
	return out, nil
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

func (a *Agent) maybeGateStrategyWriteTool(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string) (string, bool) {
	if a.store == nil {
		return `{"error":"store unavailable"}`, true
	}
	var args manageStrategyArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err), true
	}
	switch strings.TrimSpace(args.Action) {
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
		return `{"error":"store unavailable"}`, true
	}
	var args manageTraderArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err), true
	}
	switch strings.TrimSpace(args.Action) {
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

func (a *Agent) proposeStrategyUpdate(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string, args manageStrategyArgs) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	strategyID := strings.TrimSpace(args.StrategyID)
	if strategyID == "" {
		return `{"error":"strategy_id is required for update"}`
	}
	if lockedField, ok := strategyConfigContainsLockedField(args.Config); ok {
		return fmt.Sprintf(`{"error":"%s"}`, strategyLockedFieldError(lang, lockedField))
	}
	if errPayload := strategyConfigUnknownFieldError(args.Config); errPayload != "" {
		return errPayload
	}
	existing, err := a.store.Strategy().Get(uid, strategyID)
	if err != nil || existing == nil {
		return fmt.Sprintf(`{"error":"failed to load strategy: %s"}`, err)
	}
	if existing.IsDefault {
		return `{"error":"cannot modify system default strategy"}`
	}
	if existing.UserID != uid {
		return `{"error":"strategy not found"}`
	}

	name := existing.Name
	if trimmed := strings.TrimSpace(args.Name); trimmed != "" {
		name = trimmed
	}
	if !sameEntityName(name, existing.Name) {
		if err := a.ensureUniqueStrategyName(uid, name, existing.ID); err != nil {
			return fmt.Sprintf(`{"error":"%s"}`, err)
		}
	}
	description := existing.Description
	if trimmed := strings.TrimSpace(args.Description); trimmed != "" {
		description = trimmed
	}

	diff := make([]ProposalDiffItem, 0)
	if name != existing.Name {
		diff = append(diff, ProposalDiffItem{
			Field:  "name",
			Label:  strategyDiffFieldLabel("name", lang),
			Before: existing.Name,
			After:  name,
		})
	}
	if description != existing.Description {
		diff = append(diff, ProposalDiffItem{
			Field:  "description",
			Label:  strategyDiffFieldLabel("description", lang),
			Before: existing.Description,
			After:  description,
		})
	}

	var warnings []string
	if len(args.Config) > 0 {
		var existingConfig store.StrategyConfig
		if strings.TrimSpace(existing.Config) != "" {
			if err := json.Unmarshal([]byte(existing.Config), &existingConfig); err != nil {
				return fmt.Sprintf(`{"error":"failed to load existing strategy config: %s"}`, err)
			}
		}
		merged, err := store.MergeStrategyConfig(existingConfig, args.Config)
		if err != nil {
			return fmt.Sprintf(`{"error":"invalid strategy config: %s"}`, err)
		}
		beforeClamp := merged
		merged.ClampLimits()
		cfgLang := merged.Language
		if strings.TrimSpace(cfgLang) == "" {
			cfgLang = lang
		}
		clampWarnings := store.StrategyClampWarnings(beforeClamp, merged, cfgLang)
		if len(clampWarnings) > 0 && !args.AllowClamped {
			return fmt.Sprintf(`{"error":"%s"}`, formatRiskControlRefusalPrompt(cfgLang, clampWarnings, "确认应用"))
		}
		warnings = append(warnings, clampWarnings...)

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
			warnings = append(warnings, estimate.Notices...)
		}
		if estimate.ExceedsAllModelLimits() {
			payload, _ := json.Marshal(map[string]any{
				"error":          estimate.StrategyTokenRejectionMessage(cfgLang),
				"code":           "STRATEGY_TOKEN_OVER_LIMIT",
				"token_estimate": estimate,
			})
			return string(payload)
		}
		warnings = append(warnings, estimate.StrategyTokenWarnings(cfgLang)...)

		baseline := existingConfig
		baseline.ClampLimits()
		diff = append(diff, diffStrategyConfigs(baseline, merged, lang)...)
	}

	affected, err := a.listOwnedBoundTraders(uid, existing.ID)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to list bound traders: %s"}`, err)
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

	options := make([]ProposalOption, 0, 3)
	if len(affected) >= 2 {
		names := make([]string, 0, len(affected))
		for _, tr := range affected {
			names = append(names, tr.TraderName)
		}
		if lang == "en" {
			warnings = append(warnings, fmt.Sprintf("This strategy is shared by %d traders (%s). Applying directly updates all of them.", len(affected), strings.Join(names, ", ")))
			forkLabel := "Fork independent strategy for one trader"
			forkDesc := "Duplicate this strategy with the proposed edits and rebind only the target trader."
			if defaultTargetName != "" {
				forkLabel = fmt.Sprintf("Fork independent strategy for %s", defaultTargetName)
				forkDesc = fmt.Sprintf("Create a new strategy with these changes and bind only %s; keep original strategy for other traders.", defaultTargetName)
			}
			options = append(options,
				ProposalOption{
					Key:         ProposalOptionApplyShared,
					Label:       fmt.Sprintf("Apply to all %d traders", len(affected)),
					Description: "Modify the shared strategy in place; affects every bound trader.",
					Style:       "danger",
				},
				ProposalOption{
					Key:            ProposalOptionForkForTrader,
					Label:          forkLabel,
					Description:    forkDesc,
					Style:          "primary",
					TargetTraderID: defaultTargetID,
				},
				ProposalOption{
					Key:   ProposalOptionCancel,
					Label: "Cancel",
					Style: "secondary",
				},
			)
		} else {
			warnings = append(warnings, fmt.Sprintf("该策略当前被 %d 个交易员共用（%s），直接修改会影响所有关联交易员。", len(affected), strings.Join(names, "、")))
			forkLabel := "复制独立策略并仅改单个交易员"
			forkDesc := "复制一份包含本次修改的新策略，只切绑目标交易员，其余交易员与原策略不受影响。"
			if defaultTargetName != "" {
				forkLabel = fmt.Sprintf("复制独立策略仅改「%s」", defaultTargetName)
				forkDesc = fmt.Sprintf("基于当前策略复制新策略并应用修改，仅重新绑定「%s」，原策略与其他交易员保持不变。", defaultTargetName)
			}
			options = append(options,
				ProposalOption{
					Key:         ProposalOptionApplyShared,
					Label:       fmt.Sprintf("全部修改（影响 %d 个交易员）", len(affected)),
					Description: "直接更新共用策略模板，所有绑定交易员都会生效。",
					Style:       "danger",
				},
				ProposalOption{
					Key:            ProposalOptionForkForTrader,
					Label:          forkLabel,
					Description:    forkDesc,
					Style:          "primary",
					TargetTraderID: defaultTargetID,
				},
				ProposalOption{
					Key:   ProposalOptionCancel,
					Label: "取消",
					Style: "secondary",
				},
			)
		}
	} else {
		if len(affected) == 1 && affected[0].IsRunning {
			if lang == "en" {
				warnings = append(warnings, fmt.Sprintf("Trader %s is currently running and will use the updated strategy on its next cycle.", affected[0].TraderName))
			} else {
				warnings = append(warnings, fmt.Sprintf("交易员「%s」正在运行，确认后将在后续周期使用新策略参数。", affected[0].TraderName))
			}
		}
		options = defaultConfirmCancelOptions(lang, "primary")
	}

	title := fmt.Sprintf("确认修改策略「%s」", existing.Name)
	summary := fmt.Sprintf("将修改策略「%s」的 %d 项配置。", existing.Name, len(diff))
	if lang == "en" {
		title = fmt.Sprintf("Confirm strategy update: %s", existing.Name)
		summary = fmt.Sprintf("Update %d field(s) on strategy %q.", len(diff), existing.Name)
	}

	proposal := a.ensureProposals().Create(uid, userID, lang, "manage_strategy", argsJSON, defaultTargetID, ActionProposal{
		ActionKind:      ProposalActionStrategyUpdate,
		Title:           title,
		Summary:         summary,
		Diff:            diff,
		AffectedTraders: affected,
		Warnings:        dedupeNonEmptyStrings(warnings),
		Options:         options,
	})
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func (a *Agent) proposeStrategyDelete(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string, args manageStrategyArgs) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	strategyID := strings.TrimSpace(args.StrategyID)
	if strategyID == "" {
		return `{"error":"strategy_id is required for delete"}`
	}
	existing, err := a.store.Strategy().Get(uid, strategyID)
	if err != nil || existing == nil {
		return `{"error":"strategy not found"}`
	}
	if existing.IsDefault {
		return `{"error":"cannot delete system default strategy"}`
	}
	if existing.UserID != uid {
		return `{"error":"strategy not found"}`
	}
	affected, err := a.listOwnedBoundTraders(uid, strategyID)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to check bound traders: %s"}`, err)
	}
	if len(affected) > 0 {
		return fmt.Sprintf(`{"error":"cannot delete strategy in use by %d trader(s) - reassign those traders first"}`, len(affected))
	}

	title := fmt.Sprintf("确认删除策略「%s」", existing.Name)
	summary := fmt.Sprintf("将永久删除策略模板「%s」（ID: %s）。", existing.Name, existing.ID)
	warnings := []string{"策略删除后无法恢复，请确认不再需要该模板。"}
	diff := []ProposalDiffItem{{
		Field:  "strategy",
		Label:  "策略模板",
		Before: existing.Name,
		After:  "（已删除）",
	}}
	if lang == "en" {
		title = fmt.Sprintf("Confirm strategy deletion: %s", existing.Name)
		summary = fmt.Sprintf("Permanently delete strategy template %q (ID: %s).", existing.Name, existing.ID)
		warnings = []string{"Deleting a strategy template cannot be undone."}
		diff[0].Label = "Strategy"
		diff[0].After = "(deleted)"
	}

	proposal := a.ensureProposals().Create(uid, userID, lang, "manage_strategy", argsJSON, "", ActionProposal{
		ActionKind:      ProposalActionStrategyDelete,
		Title:           title,
		Summary:         summary,
		Diff:            diff,
		AffectedTraders: affected,
		Warnings:        warnings,
		Options:         defaultConfirmCancelOptions(lang, "danger"),
	})
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func (a *Agent) proposeTraderUpdate(ctx context.Context, storeUserID string, userID int64, lang, argsJSON string, args manageTraderArgs) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	traderID := strings.TrimSpace(args.TraderID)
	if traderID == "" {
		return `{"error":"trader_id is required for update"}`
	}
	existing, err := a.findOwnedTrader(uid, traderID)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to load traders: %s"}`, err)
	}
	if existing == nil {
		return `{"error":"trader not found"}`
	}
	if trimmed := strings.TrimSpace(args.Name); trimmed != "" && !sameEntityName(trimmed, existing.Name) {
		return `{"error":"trader rename is not supported here; only bindings, scan interval, and margin mode can be edited"}`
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
		return fmt.Sprintf(`{"error":"%s"}`, err)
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
			return string(payload)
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
			return string(payload)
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
			return string(payload)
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

	diff := make([]ProposalDiffItem, 0, 5)
	if aiModelID != existing.AIModelID {
		diff = append(diff, ProposalDiffItem{
			Field:  "ai_model_id",
			Label:  traderDiffFieldLabel("ai_model_id", lang),
			Before: a.formatModelLabel(uid, existing.AIModelID),
			After:  a.formatModelLabel(uid, aiModelID),
		})
	}
	if exchangeID != existing.ExchangeID {
		diff = append(diff, ProposalDiffItem{
			Field:  "exchange_id",
			Label:  traderDiffFieldLabel("exchange_id", lang),
			Before: a.formatExchangeLabel(uid, existing.ExchangeID),
			After:  a.formatExchangeLabel(uid, exchangeID),
		})
		if lang == "en" {
			warnings = append(warnings, "Rebinding the exchange resets initial_balance so it is re-derived from the new account.")
		} else {
			warnings = append(warnings, "换绑交易所将重置初始余额（initial_balance），并在重新加载时按新账户重建。")
		}
	}
	if strategyID != existing.StrategyID {
		diff = append(diff, ProposalDiffItem{
			Field:  "strategy_id",
			Label:  traderDiffFieldLabel("strategy_id", lang),
			Before: a.formatStrategyLabel(uid, existing.StrategyID),
			After:  a.formatStrategyLabel(uid, strategyID),
		})
	}
	if nextScan != existing.ScanIntervalMinutes {
		diff = append(diff, ProposalDiffItem{
			Field:  "scan_interval_minutes",
			Label:  traderDiffFieldLabel("scan_interval_minutes", lang),
			Before: fmt.Sprintf("%d min", existing.ScanIntervalMinutes),
			After:  fmt.Sprintf("%d min", nextScan),
		})
	}
	if nextCross != existing.IsCrossMargin {
		diff = append(diff, ProposalDiffItem{
			Field:  "is_cross_margin",
			Label:  traderDiffFieldLabel("is_cross_margin", lang),
			Before: formatMarginMode(existing.IsCrossMargin, lang),
			After:  formatMarginMode(nextCross, lang),
		})
	}

	isRunning := a.isTraderRunningForProposal(existing)
	if isRunning {
		if lang == "en" {
			warnings = append(warnings, fmt.Sprintf("Trader %s is running and will reload with the new configuration after confirmation.", existing.Name))
		} else {
			warnings = append(warnings, fmt.Sprintf("交易员「%s」正在运行，确认后将重载配置。", existing.Name))
		}
	}

	title := fmt.Sprintf("确认修改交易员「%s」", existing.Name)
	summary := fmt.Sprintf("将更新交易员「%s」的 %d 项配置。", existing.Name, len(diff))
	if lang == "en" {
		title = fmt.Sprintf("Confirm trader update: %s", existing.Name)
		summary = fmt.Sprintf("Update %d setting(s) on trader %q.", len(diff), existing.Name)
	}

	proposal := a.ensureProposals().Create(uid, userID, lang, "manage_trader", argsJSON, existing.ID, ActionProposal{
		ActionKind: ProposalActionTraderUpdate,
		Title:      title,
		Summary:    summary,
		Diff:       diff,
		AffectedTraders: []ProposalAffectedTrader{{
			TraderID:   existing.ID,
			TraderName: existing.Name,
			IsRunning:  isRunning,
		}},
		Warnings: dedupeNonEmptyStrings(warnings),
		Options:  defaultConfirmCancelOptions(lang, "primary"),
	})
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func (a *Agent) proposeTraderStart(ctx context.Context, storeUserID string, userID int64, lang, argsJSON, traderID string) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	if traderID == "" {
		return `{"error":"trader_id is required for start"}`
	}
	if a.traderManager == nil {
		return `{"error":"trader manager unavailable"}`
	}
	fullCfg, err := a.store.Trader().GetFullConfig(uid, traderID)
	if err != nil || fullCfg == nil || fullCfg.Trader == nil {
		return fmt.Sprintf(`{"error":"trader not found or inaccessible: %s"}`, err)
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
		return string(result)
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
		return string(result)
	}
	if existing, err := a.traderManager.GetTrader(traderID); err == nil {
		if running, ok := existing.GetStatus()["is_running"].(bool); ok && running {
			return `{"error":"trader is already running"}`
		}
	}

	warnings := append([]string(nil), gate.Notices...)
	title := fmt.Sprintf("确认启动交易员「%s」", fullCfg.Trader.Name)
	summary := fmt.Sprintf("将启动交易员「%s」开始按周期自动决策与执行。", fullCfg.Trader.Name)
	diff := []ProposalDiffItem{{
		Field:  "is_running",
		Label:  "运行状态",
		Before: "已停止",
		After:  "运行中",
	}}
	if lang == "en" {
		title = fmt.Sprintf("Confirm starting trader: %s", fullCfg.Trader.Name)
		summary = fmt.Sprintf("Start trader %q for automated decision cycles.", fullCfg.Trader.Name)
		diff[0].Label = "Status"
		diff[0].Before = "stopped"
		diff[0].After = "running"
	}

	proposal := a.ensureProposals().Create(uid, userID, lang, "manage_trader", argsJSON, fullCfg.Trader.ID, ActionProposal{
		ActionKind: ProposalActionTraderStart,
		Title:      title,
		Summary:    summary,
		Diff:       diff,
		AffectedTraders: []ProposalAffectedTrader{{
			TraderID:   fullCfg.Trader.ID,
			TraderName: fullCfg.Trader.Name,
			IsRunning:  false,
		}},
		Warnings: dedupeNonEmptyStrings(warnings),
		Options:  defaultConfirmCancelOptions(lang, "primary"),
	})
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func (a *Agent) proposeTraderStop(ctx context.Context, storeUserID string, userID int64, lang, argsJSON, traderID string) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	if traderID == "" {
		return `{"error":"trader_id is required for stop"}`
	}
	if a.traderManager == nil {
		return `{"error":"trader manager unavailable"}`
	}
	fullCfg, err := a.store.Trader().GetFullConfig(uid, traderID)
	if err != nil || fullCfg == nil || fullCfg.Trader == nil {
		return fmt.Sprintf(`{"error":"trader not found or inaccessible: %s"}`, err)
	}
	tr, err := a.traderManager.GetTrader(traderID)
	if err != nil {
		return fmt.Sprintf(`{"error":"trader not loaded: %s"}`, err)
	}
	if running, ok := tr.GetStatus()["is_running"].(bool); ok && !running {
		return `{"error":"trader is already stopped"}`
	}

	warnings := []string{kernel.InFlightOrderStopWarning(lang)}
	title := fmt.Sprintf("确认停止交易员「%s」", fullCfg.Trader.Name)
	summary := fmt.Sprintf("将停止正在运行的交易员「%s」。", fullCfg.Trader.Name)
	diff := []ProposalDiffItem{{
		Field:  "is_running",
		Label:  "运行状态",
		Before: "运行中",
		After:  "已停止",
	}}
	if lang == "en" {
		title = fmt.Sprintf("Confirm stopping trader: %s", fullCfg.Trader.Name)
		summary = fmt.Sprintf("Stop running trader %q.", fullCfg.Trader.Name)
		diff[0].Label = "Status"
		diff[0].Before = "running"
		diff[0].After = "stopped"
	}

	proposal := a.ensureProposals().Create(uid, userID, lang, "manage_trader", argsJSON, fullCfg.Trader.ID, ActionProposal{
		ActionKind: ProposalActionTraderStop,
		Title:      title,
		Summary:    summary,
		Diff:       diff,
		AffectedTraders: []ProposalAffectedTrader{{
			TraderID:   fullCfg.Trader.ID,
			TraderName: fullCfg.Trader.Name,
			IsRunning:  true,
		}},
		Warnings: dedupeNonEmptyStrings(warnings),
		Options:  defaultConfirmCancelOptions(lang, "danger"),
	})
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func (a *Agent) proposeTraderDelete(ctx context.Context, storeUserID string, userID int64, lang, argsJSON, traderID string) string {
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	lang = normalizeProposalLang(lang)
	if traderID == "" {
		return `{"error":"trader_id is required for delete"}`
	}
	existing, err := a.findOwnedTrader(uid, traderID)
	if err != nil {
		return fmt.Sprintf(`{"error":"failed to load traders: %s"}`, err)
	}
	if existing == nil {
		return `{"error":"trader not found"}`
	}
	if a.isTraderRunningForProposal(existing) || existing.IsRunning {
		return `{"error":"trader is running; stop it before deleting"}`
	}

	title := fmt.Sprintf("确认删除交易员「%s」", existing.Name)
	summary := fmt.Sprintf("将永久删除交易员「%s」（ID: %s）。", existing.Name, existing.ID)
	warnings := []string{"删除交易员后配置与运行记录将不再显示，此操作无法撤销。"}
	diff := []ProposalDiffItem{{
		Field:  "trader",
		Label:  "交易员",
		Before: existing.Name,
		After:  "（已删除）",
	}}
	if lang == "en" {
		title = fmt.Sprintf("Confirm trader deletion: %s", existing.Name)
		summary = fmt.Sprintf("Permanently delete trader %q (ID: %s).", existing.Name, existing.ID)
		warnings = []string{"Deleting a trader cannot be undone."}
		diff[0].Label = "Trader"
		diff[0].After = "(deleted)"
	}

	proposal := a.ensureProposals().Create(uid, userID, lang, "manage_trader", argsJSON, existing.ID, ActionProposal{
		ActionKind: ProposalActionTraderDelete,
		Title:      title,
		Summary:    summary,
		Diff:       diff,
		AffectedTraders: []ProposalAffectedTrader{{
			TraderID:   existing.ID,
			TraderName: existing.Name,
			IsRunning:  false,
		}},
		Warnings: warnings,
		Options:  defaultConfirmCancelOptions(lang, "danger"),
	})
	emitActionProposalEvent(ctx, proposal)
	return marshalPendingProposalToolResult(proposal, lang)
}

func defaultConfirmCancelOptions(lang, confirmStyle string) []ProposalOption {
	if lang == "en" {
		return []ProposalOption{
			{Key: ProposalOptionConfirm, Label: "Confirm", Style: confirmStyle},
			{Key: ProposalOptionCancel, Label: "Cancel", Style: "secondary"},
		}
	}
	return []ProposalOption{
		{Key: ProposalOptionConfirm, Label: "确认执行", Style: confirmStyle},
		{Key: ProposalOptionCancel, Label: "取消", Style: "secondary"},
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

func (a *Agent) formatModelLabel(storeUserID, modelID string) string {
	if m, err := a.store.AIModel().Get(storeUserID, modelID); err == nil && m != nil && strings.TrimSpace(m.Name) != "" {
		return fmt.Sprintf("%s (%s)", m.Name, m.ID)
	}
	return modelID
}

func (a *Agent) formatExchangeLabel(storeUserID, exchangeID string) string {
	if ex, err := a.store.Exchange().GetByID(storeUserID, exchangeID); err == nil && ex != nil {
		label := strings.TrimSpace(ex.AccountName)
		if label == "" {
			label = strings.TrimSpace(ex.Name)
		}
		if label != "" {
			return fmt.Sprintf("%s (%s)", label, ex.ID)
		}
	}
	return exchangeID
}

func (a *Agent) formatStrategyLabel(storeUserID, strategyID string) string {
	if st, err := a.store.Strategy().Get(storeUserID, strategyID); err == nil && st != nil && strings.TrimSpace(st.Name) != "" {
		return fmt.Sprintf("%s (%s)", st.Name, st.ID)
	}
	return strategyID
}

func formatMarginMode(isCross bool, lang string) string {
	if lang == "en" {
		if isCross {
			return "Cross"
		}
		return "Isolated"
	}
	if isCross {
		return "全仓"
	}
	return "逐仓"
}

func traderDiffFieldLabel(field, lang string) string {
	if lang == "en" {
		switch field {
		case "ai_model_id":
			return "AI Model"
		case "exchange_id":
			return "Exchange"
		case "strategy_id":
			return "Strategy"
		case "scan_interval_minutes":
			return "Scan Interval"
		case "is_cross_margin":
			return "Margin Mode"
		default:
			return field
		}
	}
	switch field {
	case "ai_model_id":
		return "绑定模型"
	case "exchange_id":
		return "绑定交易所"
	case "strategy_id":
		return "绑定策略"
	case "scan_interval_minutes":
		return "扫描间隔"
	case "is_cross_margin":
		return "保证金模式"
	default:
		return field
	}
}

func strategyDiffFieldLabel(field, lang string) string {
	lookup := strings.TrimPrefix(strings.TrimPrefix(field, "ai_config."), "grid_config.")
	zhLabels := map[string]string{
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
	enLabels := map[string]string{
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
	if lang == "en" {
		if label, ok := enLabels[lookup]; ok {
			return label
		}
		return field
	}
	if label, ok := zhLabels[lookup]; ok {
		return label
	}
	return field
}

func diffStrategyConfigs(before, after store.StrategyConfig, lang string) []ProposalDiffItem {
	beforeMap := structToJSONMap(before)
	afterMap := structToJSONMap(after)
	var items []ProposalDiffItem
	collectJSONMapDiff("", beforeMap, afterMap, lang, &items)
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

func collectJSONMapDiff(prefix string, before, after map[string]any, lang string, out *[]ProposalDiffItem) {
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
			collectJSONMapDiff(path, bm, am, lang, out)
			continue
		}
		bStr := formatDiffScalar(bv)
		aStr := formatDiffScalar(av)
		if bStr == aStr {
			continue
		}
		*out = append(*out, ProposalDiffItem{
			Field:  path,
			Label:  strategyDiffFieldLabel(path, lang),
			Before: bStr,
			After:  aStr,
		})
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

// SetProposalClock injects a custom clock for deterministic proposal TTL tests.
func (a *Agent) SetProposalClock(now func() time.Time) {
	st := a.ensureProposals()
	st.mu.Lock()
	defer st.mu.Unlock()
	if now == nil {
		st.nowFunc = time.Now
		return
	}
	st.nowFunc = now
}

func (s *actionProposalStore) claimForConfirm(storeUserID, proposalID, option string) (*storedActionProposal, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.items[strings.TrimSpace(proposalID)]
	if !ok {
		return nil, "", ErrProposalNotFound
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	if rec.storeUserID != uid {
		return nil, "", ErrProposalForbidden
	}
	now := s.now()
	if rec.proposal.Status == ProposalStatusExpired {
		return nil, "", ErrProposalExpired
	}
	if rec.proposal.Status == ProposalStatusPending && !now.Before(rec.proposal.ExpiresAt) {
		rec.proposal.Status = ProposalStatusExpired
		return nil, "", ErrProposalExpired
	}
	if rec.proposal.Status != ProposalStatusPending || rec.executing {
		return nil, "", ErrProposalAlreadyResolved
	}

	resolvedOption, err := resolveConfirmOption(rec.proposal.Options, option)
	if err != nil {
		return nil, "", err
	}
	rec.executing = true
	cp := *rec
	cp.proposal = cloneActionProposal(rec.proposal)
	return &cp, resolvedOption, nil
}

func (s *actionProposalStore) finishConfirm(proposalID string, succeeded bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.items[strings.TrimSpace(proposalID)]
	if !ok {
		return
	}
	rec.executing = false
	if succeeded {
		rec.proposal.Status = ProposalStatusConfirmed
		return
	}
	if rec.proposal.Status == ProposalStatusPending && !s.now().Before(rec.proposal.ExpiresAt) {
		rec.proposal.Status = ProposalStatusExpired
	}
}

func (s *actionProposalStore) cancel(storeUserID, proposalID string) (*storedActionProposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.items[strings.TrimSpace(proposalID)]
	if !ok {
		return nil, ErrProposalNotFound
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	if rec.storeUserID != uid {
		return nil, ErrProposalForbidden
	}
	now := s.now()
	if rec.proposal.Status == ProposalStatusExpired {
		return nil, ErrProposalExpired
	}
	if rec.proposal.Status == ProposalStatusPending && !now.Before(rec.proposal.ExpiresAt) {
		rec.proposal.Status = ProposalStatusExpired
		return nil, ErrProposalExpired
	}
	if rec.proposal.Status != ProposalStatusPending || rec.executing {
		return nil, ErrProposalAlreadyResolved
	}
	rec.proposal.Status = ProposalStatusCancelled
	cp := *rec
	cp.proposal = cloneActionProposal(rec.proposal)
	return &cp, nil
}

func resolveConfirmOption(options []ProposalOption, requested string) (string, error) {
	req := strings.TrimSpace(requested)
	allowed := make([]string, 0, len(options))
	hasConfirm := false
	for _, opt := range options {
		if opt.Key == "" || opt.Key == ProposalOptionCancel {
			continue
		}
		allowed = append(allowed, opt.Key)
		if opt.Key == ProposalOptionConfirm {
			hasConfirm = true
		}
	}
	if req == "" {
		if hasConfirm {
			return ProposalOptionConfirm, nil
		}
		return "", fmt.Errorf("%w: option is required (%s)", ErrProposalInvalidOption, strings.Join(allowed, " | "))
	}
	for _, key := range allowed {
		if req == key {
			return req, nil
		}
	}
	return "", fmt.Errorf("%w: unsupported option %q", ErrProposalInvalidOption, req)
}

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

	msg, scopes := confirmedProposalSummaryAndScopes(rec.proposal.ActionKind, traderID, strategyAffected, lang)
	return &ProposalExecutionResult{
		ProposalID:    rec.proposal.ProposalID,
		Status:        ProposalStatusConfirmed,
		ActionKind:    rec.proposal.ActionKind,
		Option:        option,
		Message:       msg,
		Warnings:      dedupeNonEmptyStrings(warnings),
		Result:        parsed,
		RefreshScopes: dedupeNonEmptyStrings(scopes),
	}, nil
}

func confirmedProposalSummaryAndScopes(actionKind, traderID string, strategyAffected []ProposalAffectedTrader, lang string) (string, []string) {
	switch actionKind {
	case ProposalActionStrategyUpdate:
		scopes := []string{"strategies", "workspace_summary", "traders", "status", "decisions"}
		for _, tr := range strategyAffected {
			scopes = append(scopes, "trader:"+tr.TraderID)
		}
		if lang == "en" {
			return "Strategy updated.", scopes
		}
		return "策略已更新。", scopes
	case ProposalActionStrategyDelete:
		if lang == "en" {
			return "Strategy deleted.", []string{"strategies", "workspace_summary"}
		}
		return "策略已删除。", []string{"strategies", "workspace_summary"}
	case ProposalActionTraderUpdate:
		scopes := []string{"workspace_summary", "traders", "status", "account", "positions", "decisions"}
		if traderID != "" {
			scopes = append(scopes, "trader:"+traderID)
		}
		if lang == "en" {
			return "Trader configuration updated.", scopes
		}
		return "交易员配置已更新。", scopes
	case ProposalActionTraderStart:
		scopes := []string{"workspace_summary", "traders", "status", "account", "positions", "decisions"}
		if traderID != "" {
			scopes = append(scopes, "trader:"+traderID)
		}
		if lang == "en" {
			return "Trader started.", scopes
		}
		return "交易员已启动。", scopes
	case ProposalActionTraderStop:
		scopes := []string{"workspace_summary", "traders", "status", "account", "positions", "decisions"}
		if traderID != "" {
			scopes = append(scopes, "trader:"+traderID)
		}
		if lang == "en" {
			return "Trader stopped.", scopes
		}
		return "交易员已停止。", scopes
	case ProposalActionTraderDelete:
		if lang == "en" {
			return "Trader deleted.", []string{"workspace_summary", "traders"}
		}
		return "交易员已删除。", []string{"workspace_summary", "traders"}
	default:
		return "", nil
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
		cfgLang := merged.Language
		if strings.TrimSpace(cfgLang) == "" {
			cfgLang = lang
		}
		clampWarnings := store.StrategyClampWarnings(beforeClamp, merged, cfgLang)
		if len(clampWarnings) > 0 && !args.AllowClamped {
			return nil, fmt.Errorf("%w: %s", ErrProposalValidation, formatRiskControlRefusalPrompt(cfgLang, clampWarnings, "确认应用"))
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

type parsedProposalTextIntent struct {
	action     string // "confirm" | "cancel"
	proposalID string
	option     string
}

func parseProposalTextIntent(text string) (parsedProposalTextIntent, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return parsedProposalTextIntent{}, false
	}
	lower := strings.ToLower(trimmed)
	fields := strings.Fields(trimmed)

	// Explicit proposal ID commands (e.g. "确认 prop_xxx", "cancel prop_xxx", "确认 prop_xxx 独立").
	if len(fields) >= 2 && strings.HasPrefix(strings.ToLower(fields[1]), "prop_") {
		cmd := strings.ToLower(fields[0])
		id := fields[1]
		switch cmd {
		case "取消", "cancel":
			return parsedProposalTextIntent{action: "cancel", proposalID: id}, true
		case "确认", "confirm", "确认修改", "确认执行":
			opt := ""
			if len(fields) >= 3 {
				switch strings.ToLower(fields[2]) {
				case "共用", "全部", "shared", ProposalOptionApplyShared:
					opt = ProposalOptionApplyShared
				case "独立", "复制", "fork", ProposalOptionForkForTrader:
					opt = ProposalOptionForkForTrader
				}
			}
			return parsedProposalTextIntent{action: "confirm", proposalID: id, option: opt}, true
		case "确认共用":
			return parsedProposalTextIntent{action: "confirm", proposalID: id, option: ProposalOptionApplyShared}, true
		case "确认独立":
			return parsedProposalTextIntent{action: "confirm", proposalID: id, option: ProposalOptionForkForTrader}, true
		}
	}

	switch lower {
	case "取消", "取消修改", "取消操作", "cancel":
		return parsedProposalTextIntent{action: "cancel"}, true
	case "确认", "确认修改", "确认执行", "确认删除", "确认启动", "确认停止", "confirm":
		return parsedProposalTextIntent{action: "confirm"}, true
	case "确认共用", "确认全部修改", "confirm shared", ProposalOptionApplyShared:
		return parsedProposalTextIntent{action: "confirm", option: ProposalOptionApplyShared}, true
	case "确认独立", "确认复制独立", "confirm fork", ProposalOptionForkForTrader:
		return parsedProposalTextIntent{action: "confirm", option: ProposalOptionForkForTrader}, true
	default:
		return parsedProposalTextIntent{}, false
	}
}

func (a *Agent) handleActionProposalText(ctx context.Context, storeUserID string, userID int64, text, lang string) (string, bool) {
	if a == nil || a.proposals == nil {
		return "", false
	}
	intent, ok := parseProposalTextIntent(text)
	if !ok {
		return "", false
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	effLang := normalizeProposalLang(lang)

	proposalID := intent.proposalID
	if proposalID == "" {
		latest, hasPending := a.proposals.LatestPendingForUser(uid, userID)
		if !hasPending {
			return "", false
		}
		proposalID = latest.ProposalID
	}

	var (
		res *ProposalExecutionResult
		err error
	)
	if intent.action == "cancel" {
		res, err = a.CancelProposal(ctx, uid, proposalID, effLang)
	} else {
		targetTraderID := ""
		if wc := WorkspaceContextFromContext(ctx); wc != nil {
			targetTraderID = wc.TraderID
		}
		res, err = a.ConfirmProposal(ctx, uid, proposalID, intent.option, targetTraderID, effLang)
	}

	reply := formatProposalTextOutcome(res, err, effLang)
	if a.history != nil {
		a.history.Add(userID, "user", text)
		a.history.Add(userID, "assistant", reply)
	}
	return reply, true
}

func formatProposalTextOutcome(res *ProposalExecutionResult, err error, lang string) string {
	if err == nil && res != nil {
		if len(res.Warnings) == 0 {
			return res.Message
		}
		return res.Message + "\n\n⚠️ " + strings.Join(res.Warnings, "\n⚠️ ")
	}
	if lang == "en" {
		switch {
		case errors.Is(err, ErrProposalNotFound):
			return "This confirmation proposal was not found."
		case errors.Is(err, ErrProposalForbidden):
			return "You do not have permission to act on this confirmation proposal."
		case errors.Is(err, ErrProposalExpired):
			return "This confirmation proposal has expired. Please request the change again."
		case errors.Is(err, ErrProposalAlreadyResolved):
			return "This confirmation proposal has already been processed."
		case errors.Is(err, ErrProposalInvalidOption):
			return "This strategy is shared by multiple traders. Please reply \"confirm shared\" (apply to all) or \"confirm fork\" (fork for one trader), or click an option on the confirmation card."
		default:
			return fmt.Sprintf("Failed to execute the confirmed action: %s", err.Error())
		}
	}
	switch {
	case errors.Is(err, ErrProposalNotFound):
		return "未找到该待确认操作。"
	case errors.Is(err, ErrProposalForbidden):
		return "无权操作该待确认提案。"
	case errors.Is(err, ErrProposalExpired):
		return "该确认提案已过期，请重新发起修改请求。"
	case errors.Is(err, ErrProposalAlreadyResolved):
		return "该确认提案已处理，无需重复操作。"
	case errors.Is(err, ErrProposalInvalidOption):
		return "该策略被多个交易员共用，请明确回复「确认共用」（影响全部绑定交易员）或「确认独立」（复制独立策略仅改当前交易员），或直接点击卡片按钮。"
	default:
		return fmt.Sprintf("确认执行失败：%s", err.Error())
	}
}
