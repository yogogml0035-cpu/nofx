package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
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
type enforcedProposalGateKey struct{}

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

func withEnforcedProposalGate(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, enforcedProposalGateKey{}, true)
}

func hasEnforcedProposalGate(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, ok := ctx.Value(enforcedProposalGateKey{}).(bool)
	return ok && v
}

type activeTurnState struct {
	ctx             context.Context
	proposalEmitted bool
}

func (a *Agent) setActiveTurnContext(userID int64, ctx context.Context) {
	if a == nil {
		return
	}
	a.turnContexts.Store(userID, &activeTurnState{ctx: ctx})
}

func (a *Agent) clearActiveTurnContext(userID int64) {
	if a == nil {
		return
	}
	a.turnContexts.Delete(userID)
}

func (a *Agent) activeLegacyProposalContext(userID int64) (context.Context, bool) {
	if a == nil {
		return nil, false
	}
	raw, ok := a.turnContexts.Load(userID)
	if !ok {
		return nil, false
	}
	state, ok := raw.(*activeTurnState)
	if !ok || state == nil || !hasEnforcedProposalGate(state.ctx) {
		return nil, false
	}
	return state.ctx, true
}

func (a *Agent) markActiveTurnProposalEmitted(userID int64) {
	if a == nil {
		return
	}
	if raw, ok := a.turnContexts.Load(userID); ok {
		if state, ok := raw.(*activeTurnState); ok && state != nil {
			state.proposalEmitted = true
		}
	}
}

func (a *Agent) consumeActiveTurnProposalEmitted(userID int64) bool {
	if a == nil {
		return false
	}
	raw, ok := a.turnContexts.Load(userID)
	if !ok {
		return false
	}
	state, ok := raw.(*activeTurnState)
	if !ok || state == nil || !state.proposalEmitted {
		return false
	}
	state.proposalEmitted = false
	return true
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
	if rec.proposal.Status == ProposalStatusPending && !s.now().Before(rec.proposal.ExpiresAt) {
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
		if !ok || rec.storeUserID != uid {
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

func (s *actionProposalStore) CancelByUser(storeUserID string, sessionUserID int64) {
	if sessionUserID == 0 {
		return
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, rec := range s.items {
		if rec.storeUserID == uid && rec.sessionUserID == sessionUserID && rec.proposal.Status == ProposalStatusPending && !rec.executing {
			rec.proposal.Status = ProposalStatusCancelled
		}
	}
}

func (s *actionProposalStore) lookupPendingLocked(storeUserID, proposalID string) (*storedActionProposal, error) {
	rec, ok := s.items[strings.TrimSpace(proposalID)]
	if !ok {
		return nil, ErrProposalNotFound
	}
	if rec.storeUserID != normalizeWorkspaceStoreUserID(storeUserID) {
		return nil, ErrProposalForbidden
	}
	if rec.proposal.Status == ProposalStatusExpired {
		return nil, ErrProposalExpired
	}
	if rec.proposal.Status == ProposalStatusPending && !s.now().Before(rec.proposal.ExpiresAt) {
		rec.proposal.Status = ProposalStatusExpired
		return nil, ErrProposalExpired
	}
	if rec.proposal.Status != ProposalStatusPending || rec.executing {
		return nil, ErrProposalAlreadyResolved
	}
	return rec, nil
}

func (s *actionProposalStore) claimForConfirm(storeUserID, proposalID, option string) (*storedActionProposal, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, err := s.lookupPendingLocked(storeUserID, proposalID)
	if err != nil {
		return nil, "", err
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

	rec, err := s.lookupPendingLocked(storeUserID, proposalID)
	if err != nil {
		return nil, err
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

func (a *Agent) ensureProposals() *actionProposalStore {
	if a.proposals == nil {
		a.proposals = newActionProposalStore()
	}
	return a.proposals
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

func normalizeProposalLang(lang string) string {
	if strings.EqualFold(strings.TrimSpace(lang), "en") {
		return "en"
	}
	return "zh"
}
