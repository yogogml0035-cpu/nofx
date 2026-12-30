package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"nofx/store"
)

type ProposalStatus string

const (
	ProposalStatusPending    ProposalStatus = "pending"
	ProposalStatusExecuting  ProposalStatus = "executing"
	ProposalStatusConfirmed  ProposalStatus = "confirmed"
	ProposalStatusCancelled  ProposalStatus = "cancelled"
	ProposalStatusExpired    ProposalStatus = "expired"
	ProposalStatusFailed     ProposalStatus = "failed"
	ProposalStatusSuperseded ProposalStatus = "superseded"
)

const (
	ProposalActionStrategyCreate = "strategy.create"
	ProposalActionStrategyUpdate = "strategy.update"
	ProposalActionStrategyDelete = "strategy.delete"
	ProposalActionTraderCreate   = "trader.create"
	ProposalActionTraderUpdate   = "trader.update"
	ProposalActionTraderStart    = "trader.start"
	ProposalActionTraderStop     = "trader.stop"
	ProposalActionTraderDelete   = "trader.delete"
	ProposalActionTradeExecute   = "trade.execute"

	ProposalOptionConfirm       = "confirm"
	ProposalOptionConfirmLarge  = "confirm_large"
	ProposalOptionApplyShared   = "apply_shared"
	ProposalOptionForkForTrader = "fork_for_trader"
	ProposalOptionCancel        = "cancel"

	ProposalChannelTelegram = "telegram"

	defaultProposalTTL = 5 * time.Minute
)

var (
	ErrProposalNotFound        = store.ErrProposalNotFound
	ErrProposalForbidden       = errors.New("action proposal does not belong to current user")
	ErrProposalExpired         = store.ErrProposalExpired
	ErrProposalAlreadyResolved = store.ErrProposalAlreadyResolved
	ErrProposalInvalidOption   = store.ErrProposalInvalidOption
	ErrProposalValidation      = errors.New("action proposal validation failed")
	ErrProposalStale           = store.ErrProposalStale
	ErrProposalExecution       = store.ErrProposalExecution
)

// errProposalObjectUnreadable marks a stale cause that leaves the user unable
// to read the card's object, so the re-display omits the card.
var errProposalObjectUnreadable = errors.New("action proposal object is no longer readable")

// ProposalStaleError is a stale confirm. Card is the current card to
// re-display, or nil when the user can no longer read the object.
type ProposalStaleError struct {
	Card *ActionProposal
	err  error
}

func (e *ProposalStaleError) Error() string { return e.err.Error() }

func (e *ProposalStaleError) Unwrap() error { return e.err }

type ProposalDiffItem struct {
	Field  string `json:"field"`
	Label  string `json:"label"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type ProposalAffectedTrader struct {
	TraderID      string `json:"trader_id"`
	TraderName    string `json:"trader_name"`
	IsRunning     bool   `json:"is_running"`
	DesiredState  string `json:"desired_state,omitempty"`
	RuntimeStatus string `json:"runtime_status,omitempty"`
}

type ProposalOption struct {
	Key            string `json:"key"`
	Label          string `json:"label"`
	Description    string `json:"description,omitempty"`
	Style          string `json:"style,omitempty"`
	TargetTraderID string `json:"target_trader_id,omitempty"`
}

// ActionProposal is the wire shape of one confirmation card. It carries what
// the user saw plus the identity fields a confirm is bound to.
type ActionProposal struct {
	ProposalID        string                   `json:"proposal_id"`
	ActionKind        string                   `json:"action_kind"`
	Title             string                   `json:"title"`
	Summary           string                   `json:"summary"`
	Diff              []ProposalDiffItem       `json:"diff"`
	AffectedTraders   []ProposalAffectedTrader `json:"affected_traders"`
	Warnings          []string                 `json:"warnings,omitempty"`
	Options           []ProposalOption         `json:"options"`
	ExpiresAt         time.Time                `json:"expires_at"`
	Status            ProposalStatus           `json:"status"`
	Channel           string                   `json:"channel"`
	SessionGeneration int64                    `json:"session_generation"`
	TaskID            string                   `json:"task_id,omitempty"`
	ObjectType        string                   `json:"object_type"`
	ObjectID          string                   `json:"object_id"`
	ObjectVersion     int64                    `json:"object_version"`
	Risk              string                   `json:"risk"`
	DataReliability   string                   `json:"data_reliability,omitempty"`
	ParameterDigest   string                   `json:"parameter_digest,omitempty"`
	ErrorMessage      string                   `json:"error_message,omitempty"`
}

type ProposalExecutionResult struct {
	ProposalID       string                 `json:"proposal_id"`
	Status           ProposalStatus         `json:"status"`
	ActionKind       string                 `json:"action_kind"`
	Option           string                 `json:"option,omitempty"`
	Message          string                 `json:"message"`
	Warnings         []string               `json:"warnings,omitempty"`
	Result           map[string]interface{} `json:"result,omitempty"`
	RefreshScopes    []string               `json:"refresh_scopes,omitempty"`
	OperationID      string                 `json:"operation_id,omitempty"`
	Stage            string                 `json:"stage,omitempty"`
	ProcessedAt      int64                  `json:"processed_at,omitempty"`
	AlreadyProcessed bool                   `json:"already_processed,omitempty"`
}

type proposalEventEmitterKey struct{}
type proposalChannelKey struct{}

// ProposalTaskBinding is the explicit (task_id, session_generation) pair a
// proposal drafted from a task callback is bound to.
type ProposalTaskBinding struct {
	TaskID            string
	SessionGeneration int64
}

type proposalTaskBindingContextKey struct{}

// WithProposalTaskBinding attaches the explicit task and session generation to
// a tool-callback context.
func WithProposalTaskBinding(ctx context.Context, taskID string, generation int64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, proposalTaskBindingContextKey{}, ProposalTaskBinding{
		TaskID:            strings.TrimSpace(taskID),
		SessionGeneration: generation,
	})
}

// ProposalTaskBindingFromContext reads the explicit task binding if present.
func ProposalTaskBindingFromContext(ctx context.Context) (ProposalTaskBinding, bool) {
	if ctx == nil {
		return ProposalTaskBinding{}, false
	}
	b, ok := ctx.Value(proposalTaskBindingContextKey{}).(ProposalTaskBinding)
	return b, ok
}

// proposalMetaBinding resolves the explicit (task_id, session_generation) pair
// for a new card. Task callbacks carry it on ctx; non-callback callers (legacy
// in-process turn or post-stale rebuild outside any live task) resolve current
// generation explicitly at this boundary with no task_id.
func (a *Agent) proposalMetaBinding(ctx context.Context, storeUserID string) (string, *int64) {
	if b, ok := ProposalTaskBindingFromContext(ctx); ok {
		generation := b.SessionGeneration
		return b.TaskID, &generation
	}
	channel := proposalChannelFromContext(ctx)
	generation := int64(0)
	if a != nil && a.store != nil {
		if current, err := a.store.AgentTask().CurrentGeneration(ctx, normalizeWorkspaceStoreUserID(storeUserID), channel); err == nil {
			generation = current
		}
	}
	return "", &generation
}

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

// WithProposalChannel names the channel a turn belongs to. Telegram (26) sets
// its own channel; the default is the web workspace.
func WithProposalChannel(ctx context.Context, channel string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	channel = strings.TrimSpace(channel)
	if channel == "" {
		return ctx
	}
	return context.WithValue(ctx, proposalChannelKey{}, channel)
}

func proposalChannelFromContext(ctx context.Context) string {
	if ctx != nil {
		if channel, ok := ctx.Value(proposalChannelKey{}).(string); ok && strings.TrimSpace(channel) != "" {
			return strings.TrimSpace(channel)
		}
	}
	return store.AgentTaskChannelWeb
}

// proposalMeta is the persistence metadata a card is bound to.
type proposalMeta struct {
	Channel           string
	SessionGeneration *int64
	TaskID            string
	ObjectType        string
	ObjectID          string
	ObjectVersion     int64
	Risk              string
	DataReliability   string
	ToolName          string
	ArgsJSON          string
	Lang              string
}

// actionProposalStore adapts the wire card to the persistent store row. It
// owns no proposal state; the store's Confirm transaction is the arbiter.
type actionProposalStore struct {
	st      *store.Store
	nowFunc func() time.Time
}

func newActionProposalStore(st *store.Store) *actionProposalStore {
	return &actionProposalStore{st: st, nowFunc: time.Now}
}

func (s *actionProposalStore) now() time.Time {
	if s.nowFunc != nil {
		return s.nowFunc().UTC()
	}
	return time.Now().UTC()
}

func (a *Agent) ensureProposals() *actionProposalStore {
	if a.proposals == nil {
		a.proposals = newActionProposalStore(a.store)
	}
	return a.proposals
}

// SetProposalClock overrides the proposal clock for tests.
func (a *Agent) SetProposalClock(now func() time.Time) {
	a.ensureProposals().nowFunc = now
}

// CurrentProposalSession returns the channel and the session generation a new
// proposal belongs to.
func (a *Agent) CurrentProposalSession(ctx context.Context, storeUserID string) (string, int64) {
	channel := proposalChannelFromContext(ctx)
	generation := int64(0)
	if a == nil || a.store == nil {
		return channel, generation
	}
	if current, err := a.store.AgentTask().CurrentGeneration(ctx, normalizeWorkspaceStoreUserID(storeUserID), channel); err == nil {
		generation = current
	}
	return channel, generation
}

// Create persists a new pending card. Expiry is fixed at creation and is never
// extended by a rebuild or a retry.
func (s *actionProposalStore) Create(ctx context.Context, storeUserID string, meta proposalMeta, card ActionProposal) (ActionProposal, error) {
	if s == nil || s.st == nil {
		return ActionProposal{}, fmt.Errorf("%w: store unavailable", ErrProposalValidation)
	}
	if meta.SessionGeneration == nil {
		return ActionProposal{}, fmt.Errorf("%w: explicit session_generation binding is required", ErrProposalValidation)
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	channel := strings.TrimSpace(meta.Channel)
	if channel == "" {
		channel = proposalChannelFromContext(ctx)
	}
	generation := *meta.SessionGeneration
	now := s.now()
	expiresAt := int64(0)
	if !card.ExpiresAt.IsZero() {
		expiresAt = card.ExpiresAt.UnixMilli()
	}
	if expiresAt <= 0 {
		expiresAt = now.Add(defaultProposalTTL).UnixMilli()
	}
	row := &store.ActionProposal{
		UserID:            uid,
		Channel:           channel,
		SessionGeneration: generation,
		TaskID:            strings.TrimSpace(meta.TaskID),
		ObjectType:        strings.TrimSpace(meta.ObjectType),
		ObjectID:          strings.TrimSpace(meta.ObjectID),
		ObjectVersion:     meta.ObjectVersion,
		ActionKind:        card.ActionKind,
		ToolName:          strings.TrimSpace(meta.ToolName),
		ArgsJSON:          meta.ArgsJSON,
		Lang:              normalizeProposalLang(meta.Lang),
		Title:             card.Title,
		Summary:           card.Summary,
		AffectedSet:       marshalProposalJSON(card.AffectedTraders, []ProposalAffectedTrader{}),
		ParameterDigest:   store.ProposalParameterDigest(meta.ArgsJSON),
		Risk:              strings.TrimSpace(meta.Risk),
		DataReliability:   strings.TrimSpace(meta.DataReliability),
		Diff:              marshalProposalJSON(card.Diff, []ProposalDiffItem{}),
		Warnings:          marshalProposalJSON(card.Warnings, []string{}),
		Options:           marshalProposalJSON(card.Options, []ProposalOption{}),
		ExpiresAt:         expiresAt,
		CreatedAt:         now.UnixMilli(),
		UpdatedAt:         now.UnixMilli(),
	}
	if row.Risk == "" {
		row.Risk = "medium"
	}
	if err := s.st.ActionProposal().Create(ctx, row); err != nil {
		return ActionProposal{}, err
	}
	card, err := wireProposalFromStore(row)
	if err != nil {
		return ActionProposal{}, err
	}
	return card, nil
}

func (s *actionProposalStore) Get(ctx context.Context, storeUserID, proposalID string) (ActionProposal, bool) {
	if s == nil || s.st == nil {
		return ActionProposal{}, false
	}
	row, err := s.st.ActionProposal().GetForUser(ctx, normalizeWorkspaceStoreUserID(storeUserID), proposalID)
	if err != nil {
		return ActionProposal{}, false
	}
	row, _ = s.reconcileTradeRowForRead(ctx, normalizeWorkspaceStoreUserID(storeUserID), row)
	card, err := wireProposalFromStore(row)
	if err != nil {
		return ActionProposal{}, false
	}
	callerChannel := proposalChannelFromContext(ctx)
	if strings.TrimSpace(card.Channel) != "" && strings.TrimSpace(card.Channel) != callerChannel {
		return ActionProposal{}, false
	}
	return card, true
}

func (s *actionProposalStore) LatestPendingForUser(ctx context.Context, storeUserID, channel string, generation int64) (ActionProposal, bool) {
	if s == nil || s.st == nil {
		return ActionProposal{}, false
	}
	row, err := s.st.ActionProposal().LatestPending(ctx, normalizeWorkspaceStoreUserID(storeUserID), channel, generation)
	if err != nil {
		return ActionProposal{}, false
	}
	card, err := wireProposalFromStore(row)
	if err != nil {
		return ActionProposal{}, false
	}
	return card, true
}

// listSessionProposals loads both pending and recent cards for one session
// generation with a single ExpireDue and returns any DB/decode error to caller.
// Callers that treat "missing" as "resolved" must never receive silent empty
// lists caused by swallowed DB errors.
func (s *actionProposalStore) listSessionProposals(ctx context.Context, storeUserID, channel string, generation int64) ([]ActionProposal, []ActionProposal, error) {
	if s == nil || s.st == nil {
		return nil, nil, fmt.Errorf("%w: store unavailable", ErrProposalValidation)
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	if _, err := s.st.ActionProposal().ExpireDue(ctx, s.now()); err != nil {
		return nil, nil, err
	}
	wireRows := func(rows []store.ActionProposal) ([]ActionProposal, error) {
		out := make([]ActionProposal, 0, len(rows))
		for i := range rows {
			row := rows[i]
			updated, _ := s.reconcileTradeRowForRead(ctx, uid, &row)
			if updated != nil {
				row = *updated
			}
			card, err := wireProposalFromStore(&row)
			if err != nil {
				return nil, err
			}
			out = append(out, card)
		}
		return out, nil
	}
	pendingRows, err := s.st.ActionProposal().ListPending(ctx, uid, channel, generation, 10)
	if err != nil {
		return nil, nil, err
	}
	pending, err := wireRows(pendingRows)
	if err != nil {
		return nil, nil, err
	}
	recentRows, err := s.st.ActionProposal().ListRecentByGeneration(ctx, uid, channel, generation, 20)
	if err != nil {
		return nil, nil, err
	}
	recent, err := wireRows(recentRows)
	if err != nil {
		return nil, nil, err
	}
	return pending, recent, nil
}

func marshalProposalJSON[T any](value []T, empty []T) string {
	if len(value) == 0 {
		value = empty
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

func wireProposalFromStore(row *store.ActionProposal) (ActionProposal, error) {
	if row == nil {
		return ActionProposal{}, ErrProposalNotFound
	}
	card := ActionProposal{
		ProposalID:        row.ID,
		ActionKind:        row.ActionKind,
		Title:             row.Title,
		Summary:           row.Summary,
		ExpiresAt:         time.UnixMilli(row.ExpiresAt).UTC(),
		Status:            ProposalStatus(row.Status),
		Channel:           row.Channel,
		SessionGeneration: row.SessionGeneration,
		TaskID:            row.TaskID,
		ObjectType:        row.ObjectType,
		ObjectID:          row.ObjectID,
		ObjectVersion:     row.ObjectVersion,
		Risk:              row.Risk,
		DataReliability:   row.DataReliability,
		ParameterDigest:   row.ParameterDigest,
		Diff:              []ProposalDiffItem{},
		AffectedTraders:   []ProposalAffectedTrader{},
		Warnings:          []string{},
		Options:           []ProposalOption{},
	}
	if strings.TrimSpace(row.Diff) != "" {
		if err := json.Unmarshal([]byte(row.Diff), &card.Diff); err != nil {
			return ActionProposal{}, fmt.Errorf("decode proposal diff: %w", err)
		}
	}
	if strings.TrimSpace(row.AffectedSet) != "" {
		if err := json.Unmarshal([]byte(row.AffectedSet), &card.AffectedTraders); err != nil {
			return ActionProposal{}, fmt.Errorf("decode proposal affected set: %w", err)
		}
	}
	if strings.TrimSpace(row.Warnings) != "" {
		_ = json.Unmarshal([]byte(row.Warnings), &card.Warnings)
	}
	if strings.TrimSpace(row.Options) != "" {
		if err := json.Unmarshal([]byte(row.Options), &card.Options); err != nil {
			return ActionProposal{}, fmt.Errorf("decode proposal options: %w", err)
		}
	}
	if row.Status == store.ProposalStatusFailed {
		card.ErrorMessage = proposalFailureDisplayText(row, row.Lang)
	}
	return card, nil
}

// proposalFailureDisplayText returns text safe for UI and model context. Only
// errors explicitly marked error_user_safe are echoed verbatim; legacy or
// internal errors are replaced with clean localized domain messages so raw
// trader IDs, account-key hex paths and SQL strings never leak.
func proposalFailureDisplayText(row *store.ActionProposal, lang string) string {
	if strings.TrimSpace(lang) == "" && row != nil {
		lang = row.Lang
	}
	effLang := normalizeProposalLang(lang)
	var rawErr string
	if row != nil {
		if result, err := row.DecodeResult(); err == nil && result.Payload != nil {
			rawErr, _ = result.Payload["error"].(string)
			safeFlag, _ := result.Payload["error_user_safe"].(bool)
			if safeFlag && strings.TrimSpace(rawErr) != "" {
				return truncateRunes(strings.TrimSpace(rawErr), 240)
			}
		}
	}
	if strings.Contains(rawErr, "ACCOUNT_BUSY") || strings.Contains(rawErr, "account is busy") || strings.Contains(rawErr, "account_busy") {
		if effLang == "en" {
			return "This exchange account is currently occupied by another trader. Only one trader may run on the same account; stop the occupying trader before starting this one."
		}
		return "这个交易所账户当前已被其他交易员占用，同一账户同时只能运行一名交易员。请先停止占用方后再启动。"
	}
	if effLang == "en" {
		return "Action execution failed and this operation did not take effect. Check the current state before trying again."
	}
	return "操作执行失败，本次操作未生效。请核对当前状态后再重试。"
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}

func normalizeProposalLang(lang string) string {
	if strings.EqualFold(strings.TrimSpace(lang), "en") {
		return "en"
	}
	return "zh"
}
