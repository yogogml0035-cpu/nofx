package agent

import (
	"context"
	nofxiagent "nofx/agent"
	"nofx/logger"
	"nofx/mcp"
	"nofx/store"
	"strings"
	"sync"
	"time"
)

type messageCoords struct {
	chatID    int64
	messageID int
}

// ManagerOption configures a Manager with optional store, permissions, and
// test seams without widening the public surface of unrelated packages.
type ManagerOption func(*Manager)

func WithStore(st *store.Store) ManagerOption {
	return func(m *Manager) { m.st = st }
}

func WithPermissionProvider(fn PermissionProvider) ManagerOption {
	return func(m *Manager) { m.permCheck = fn }
}

func WithManualTradeExecutor(exec ManualTradeExecutor) ManagerOption {
	return func(m *Manager) { m.tradeExec = exec }
}

func WithEquityFetcher(fn EquityFetcher) ManagerOption {
	return func(m *Manager) { m.equityFn = fn }
}

func WithLangFunc(fn func() string) ManagerOption {
	return func(m *Manager) { m.langFn = fn }
}

func WithClock(fn func() time.Time) ManagerOption {
	return func(m *Manager) { m.nowFn = fn }
}

func WithBotSelfID(id int64) ManagerOption {
	return func(m *Manager) { m.botSelfID = id }
}

func (a *Agent) SetBotSelfID(id int64) {
	a.botSelfID = id
}

// Manager holds one Agent per Telegram chat ID on the isolated "telegram" channel.
// Messages for the same chat are serialized (OpenClaw Lane Queue pattern).
type Manager struct {
	mu               sync.Mutex
	agents           map[int64]*Agent
	lanes            map[int64]chan struct{}
	proposalMessages map[string]messageCoords
	stopTracker      *StopMessageTracker
	apiPort          int
	botToken         string
	userID           string
	userEmail        string
	getLLM           func() mcp.AIClient
	systemPrompt     string
	st               *store.Store
	permCheck        PermissionProvider
	tradeExec        ManualTradeExecutor
	equityFn         EquityFetcher
	langFn           func() string
	nowFn            func() time.Time
	botSelfID        int64
}

// NewManager creates a Manager for Telegram chat sessions.
func NewManager(apiPort int, botToken, userEmail, userID string, getLLM func() mcp.AIClient, opts ...ManagerOption) *Manager {
	m := &Manager{
		agents:           make(map[int64]*Agent),
		lanes:            make(map[int64]chan struct{}),
		proposalMessages: make(map[string]messageCoords),
		stopTracker:      NewStopMessageTracker(),
		apiPort:          apiPort,
		botToken:         botToken,
		userID:           userID,
		userEmail:        userEmail,
		getLLM:           getLLM,
		systemPrompt:     BuildAgentPrompt(userEmail, userID),
		nowFn:            time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	return m
}

// StopTracker exposes the operation_id-keyed tracker for pending grid cancel updates.
func (m *Manager) StopTracker() *StopMessageTracker {
	return m.stopTracker
}

// RecordProposalMessage caches display coordinates for convenience only.
// Authorization always reads persisted telegram_message_id, never this map.
func (m *Manager) RecordProposalMessage(proposalID string, chatID int64, messageID int) {
	if proposalID == "" || messageID == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.proposalMessages[proposalID] = messageCoords{chatID: chatID, messageID: messageID}
}

// ProposalMessage returns cached display coordinates; never an auth source.
func (m *Manager) ProposalMessage(proposalID string) (chatID int64, messageID int, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ref, found := m.proposalMessages[proposalID]
	return ref.chatID, ref.messageID, found
}

// Run processes a message for the given chat ID and returns the final reply.
func (m *Manager) Run(chatID int64, userMessage string, onChunk func(string)) string {
	return m.RunWithHooks(context.Background(), chatID, userMessage, RunHooks{OnChunk: onChunk}).Reply
}

// RunWithHooks serializes turns per chat ID and surfaces drafted proposals and
// confirmation outcomes to the bot transport layer.
func (m *Manager) RunWithHooks(ctx context.Context, chatID int64, userMessage string, hooks RunHooks) RunOutcome {
	a, lane := m.getOrCreate(chatID)
	select {
	case lane <- struct{}{}:
	case <-time.After(60 * time.Second):
		logger.Warnf("Telegram agent: lane wait timeout for chat %d", chatID)
		return RunOutcome{Reply: "Previous message is still being processed. Please wait a moment and try again. / 上一条消息仍在处理中，请稍等片刻后再试。"}
	}
	defer func() { <-lane }()
	return a.RunWithHooks(ctx, userMessage, hooks)
}

// HandleCallback executes an inline confirmation or cancel button deterministically
// (zero LLM call) bound strictly to the Telegram channel and live binding.
func (m *Manager) HandleCallback(ctx context.Context, chatID int64, userID, proposalID, option, lang string, auth TelegramCardAuth) (string, *ConfirmOutcome, error) {
	a, lane := m.getOrCreate(chatID)
	select {
	case lane <- struct{}{}:
	case <-time.After(15 * time.Second):
		return "Previous message is still being processed. / 上一条消息仍在处理中。", nil, context.DeadlineExceeded
	}
	defer func() { <-lane }()

	if option == "cancel" {
		res, err := a.CancelProposal(ctx, userID, chatID, proposalID, lang, auth)
		if err != nil {
			msg, _ := formatProposalErr(err, lang)
			return msg, nil, err
		}
		msg := nofxiagent.FormatProposalResultText(*res, lang)
		return msg, &ConfirmOutcome{Result: res, DisplayText: msg}, nil
	}
	if option == nofxiagent.ProposalOptionForkForTrader || strings.HasPrefix(option, "fork_target") {
		return a.handleForkCallback(ctx, chatID, userID, proposalID, option, lang, auth)
	}
	out, err := a.ConfirmProposal(ctx, userID, chatID, proposalID, option, "", lang, auth)
	if err != nil {
		msg, _ := formatProposalErr(err, lang)
		return msg, nil, err
	}
	return out.DisplayText, out, nil
}

func (m *Manager) HandleCardReply(ctx context.Context, chatID int64, userID, proposalID, directive, lang string, auth TelegramCardAuth) (string, *ConfirmOutcome, error) {
	a, lane := m.getOrCreate(chatID)
	select {
	case lane <- struct{}{}:
	case <-time.After(15 * time.Second):
		return "Previous message is still being processed. / 上一条消息仍在处理中。", nil, context.DeadlineExceeded
	}
	defer func() { <-lane }()
	auth.OrdinaryReply = true
	if directive == "cancel" {
		res, err := a.CancelProposal(ctx, userID, chatID, proposalID, lang, auth)
		if err != nil {
			msg, _ := formatProposalErr(err, lang)
			return msg, nil, err
		}
		msg := nofxiagent.FormatProposalResultText(*res, lang)
		return msg, &ConfirmOutcome{Result: res, DisplayText: msg}, nil
	}
	out, err := a.ConfirmProposal(ctx, userID, chatID, proposalID, nofxiagent.ProposalOptionConfirm, "", lang, auth)
	if err != nil {
		msg, _ := formatProposalErr(err, lang)
		return msg, nil, err
	}
	return out.DisplayText, out, nil
}

// SyncStopOperation checks an existing stop operation_id and edits the original
// Telegram message in place only when status/cancel_items changed.
func (m *Manager) SyncStopOperation(ctx context.Context, chatID int64, operationID string, editFn func(chatID int64, messageID int, text string) error) (updated bool, resolved bool, err error) {
	a, _ := m.getOrCreate(chatID)
	return m.stopTracker.SyncStopOperation(ctx, m.st, a.execClient, operationID, editFn)
}

// Reset clears Telegram memory and advances ONLY the "telegram" session
// generation; web workspace tasks and proposals remain untouched.
func (m *Manager) Reset(chatID int64) {
	m.mu.Lock()
	a, ok := m.agents[chatID]
	st := m.st
	uid := m.userID
	m.mu.Unlock()
	if ok {
		a.ResetMemory()
	}
	if st != nil && uid != "" {
		ctx := context.Background()
		if gen, err := st.AgentTask().CurrentGeneration(ctx, uid, ChannelTelegram); err == nil {
			_, _ = st.AgentTask().ClearSession(ctx, uid, ChannelTelegram, gen)
		}
	}
}

func (m *Manager) getOrCreate(chatID int64) (*Agent, chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()

	a, ok := m.agents[chatID]
	if !ok {
		a = New(m.apiPort, m.botToken, m.userID, m.getLLM, m.systemPrompt)
		a.st = m.st
		a.chatID = chatID
		a.botSelfID = m.botSelfID
		a.permCheck = m.permCheck
		a.tradeExec = m.tradeExec
		a.equityFn = m.equityFn
		a.langFn = m.langFn
		a.nowFn = m.nowFn
		m.agents[chatID] = a
	}
	lane, ok := m.lanes[chatID]
	if !ok {
		lane = make(chan struct{}, 1)
		m.lanes[chatID] = lane
	}
	return a, lane
}
