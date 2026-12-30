package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	nofxiagent "nofx/agent"
	"nofx/auth"
	"nofx/harness"
	"nofx/logger"
	"nofx/mcp"
	"nofx/store"
	"nofx/telegram/session"
	"nofx/trader"
)

const maxIterations = 10

// TaskSubmitter is the Harness boundary used by Telegram turns. Production uses
// *harness.TaskClient via harness.NewTaskClientFromEnv(); there is no embedded
// in-process LLM loop fallback.
type TaskSubmitter interface {
	harness.TaskSubmitter
	FetchEvents(ctx context.Context, taskID string, attempt int, after int64) ([]harness.Event, error)
	AckEvents(ctx context.Context, taskID string, attempt int, seqs []int64) (int64, error)
}

type telegramAgentKey struct {
	userID string
	chatID int64
}

var telegramAgentRegistry = struct {
	mu      sync.RWMutex
	byKey   map[telegramAgentKey]*Agent
	byTask  map[string]*taskCallbackState
	factory func(*Agent) TaskSubmitter
}{
	byKey:  map[telegramAgentKey]*Agent{},
	byTask: map[string]*taskCallbackState{},
}

type taskCallbackState struct {
	mu      sync.Mutex
	agent   *Agent
	drafted []nofxiagent.ActionProposal
	onCard  func(nofxiagent.ActionProposal)
}

func registerTelegramAgent(a *Agent) {
	if a == nil || a.userID == "" {
		return
	}
	key := telegramAgentKey{userID: a.userID, chatID: a.chatID}
	telegramAgentRegistry.mu.Lock()
	telegramAgentRegistry.byKey[key] = a
	telegramAgentRegistry.mu.Unlock()
}

func unregisterTelegramAgent(a *Agent) {
	if a == nil || a.userID == "" {
		return
	}
	key := telegramAgentKey{userID: a.userID, chatID: a.chatID}
	telegramAgentRegistry.mu.Lock()
	if cur, ok := telegramAgentRegistry.byKey[key]; ok && cur == a {
		delete(telegramAgentRegistry.byKey, key)
	}
	telegramAgentRegistry.mu.Unlock()
}

func lookupTelegramAgent(userID string, chatID int64) *Agent {
	telegramAgentRegistry.mu.RLock()
	defer telegramAgentRegistry.mu.RUnlock()
	return telegramAgentRegistry.byKey[telegramAgentKey{userID: userID, chatID: chatID}]
}

func registerTaskCallbacks(taskID string, a *Agent, onCard func(nofxiagent.ActionProposal)) *taskCallbackState {
	state := &taskCallbackState{agent: a, onCard: onCard}
	telegramAgentRegistry.mu.Lock()
	telegramAgentRegistry.byTask[taskID] = state
	telegramAgentRegistry.mu.Unlock()
	return state
}

func unregisterTaskCallbacks(taskID string, state *taskCallbackState) {
	telegramAgentRegistry.mu.Lock()
	if cur, ok := telegramAgentRegistry.byTask[taskID]; ok && cur == state {
		delete(telegramAgentRegistry.byTask, taskID)
	}
	telegramAgentRegistry.mu.Unlock()
}

func lookupTaskCallbacks(taskID string) *taskCallbackState {
	telegramAgentRegistry.mu.RLock()
	defer telegramAgentRegistry.mu.RUnlock()
	return telegramAgentRegistry.byTask[taskID]
}

// SetTaskSubmitterFactory registers a test/host factory used when an Agent has
// no explicit submitter. Production leaves it nil and uses
// harness.NewTaskClientFromEnv().
func SetTaskSubmitterFactory(fn func(*Agent) TaskSubmitter) {
	telegramAgentRegistry.mu.Lock()
	telegramAgentRegistry.factory = fn
	telegramAgentRegistry.mu.Unlock()
}

// SetTaskSubmitter pins the Harness submitter for all chats under m.
func (m *Manager) SetTaskSubmitter(sub TaskSubmitter) {
	if m == nil {
		return
	}
	m.mu.Lock()
	agents := make([]*Agent, 0, len(m.agents))
	for _, a := range m.agents {
		if a != nil {
			agents = append(agents, a)
		}
	}
	m.mu.Unlock()
	for _, a := range agents {
		a.SetTaskSubmitter(sub)
	}
}

// RunHooks receives progressive UI callbacks during one Telegram agent turn.
type RunHooks struct {
	OnChunk    func(string)
	OnProposal func(nofxiagent.ActionProposal)
}

// RunOutcome summarizes what happened during one Telegram agent turn.
type RunOutcome struct {
	Reply               string
	TaskID              string
	DraftedProposals    []nofxiagent.ActionProposal
	ConfirmOutcome      *ConfirmOutcome
	BlockedCredential   bool
	BlockedChained      bool
	BlockedCrossChannel bool
}

var telegramTools = []mcp.Tool{
	{
		Type: "function",
		Function: mcp.FunctionDef{
			Name:        "api_request",
			Description: "READ-ONLY query against the NOFX REST API allowlist (GET routes, GET /api/workspace/summary, GET /api/traders/:id/stop-context, GET /api/traders/:id/stop-operations/:op, and read-only POST /api/workspace/equity-history-batch). All write routes are rejected.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"method": map[string]any{
						"type": "string",
						"enum": []string{"GET", "POST"},
					},
					"path": map[string]any{
						"type":        "string",
						"description": "API path including query params, e.g. /api/positions?trader_id=xxx",
					},
					"body": map[string]any{
						"type":        "object",
						"description": "JSON object ({} for GET requests)",
					},
				},
				"required": []string{"method", "path", "body"},
			},
		},
	},
	{
		Type: "function",
		Function: mcp.FunctionDef{
			Name:        "draft_strategy_action",
			Description: "Draft a persistent Telegram confirmation card for strategy create, update, delete, or duplicate. Never writes directly; traders always require separate start confirmation.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":               map[string]any{"type": "string", "enum": []string{"create", "update", "delete", "duplicate"}},
					"strategy_id":          map[string]any{"type": "string"},
					"name":                 map[string]any{"type": "string"},
					"description":          map[string]any{"type": "string"},
					"config":               map[string]any{"type": "object"},
					"allow_clamped_update": map[string]any{"type": "boolean"},
				},
				"required": []string{"action"},
			},
		},
	},
	{
		Type: "function",
		Function: mcp.FunctionDef{
			Name:        "draft_trader_action",
			Description: "Draft a persistent Telegram confirmation card for trader create, update, start, stop, or delete. Created traders default to stopped; start requires a separate confirmation. Chained create-and-start is forbidden.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":                map[string]any{"type": "string", "enum": []string{"create", "update", "start", "stop", "delete"}},
					"trader_id":             map[string]any{"type": "string"},
					"name":                  map[string]any{"type": "string"},
					"ai_model_id":           map[string]any{"type": "string"},
					"exchange_id":           map[string]any{"type": "string"},
					"strategy_id":           map[string]any{"type": "string"},
					"scan_interval_minutes": map[string]any{"type": "integer"},
					"is_cross_margin":       map[string]any{"type": "boolean"},
				},
				"required": []string{"action"},
			},
		},
	},
	{
		Type: "function",
		Function: mcp.FunctionDef{
			Name:        "draft_manual_trade",
			Description: "Draft a persistent Telegram confirmation card for a manual trade or protection update on an explicit exchange_id. Every non-open action requires explicit position_side (long or short) and binds the verified position lifecycle_id, lifecycle_revision and position_quantity. Never places orders directly; returns account_clarification_required when multiple usable accounts exist and exchange_id is omitted. Large orders require explicit confirm_large.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":                    map[string]any{"type": "string", "enum": []string{"open_long", "open_short", "close_long", "close_short", "close_long_partial", "close_short_partial", "update_stop_loss", "update_take_profit", "set_trailing_stop", "cancel_trailing_stop"}},
					"symbol":                    map[string]any{"type": "string"},
					"exchange_id":               map[string]any{"type": "string"},
					"trader_id":                 map[string]any{"type": "string"},
					"quantity":                  map[string]any{"type": "number"},
					"notional_usd":              map[string]any{"type": "number"},
					"close_percent":             map[string]any{"type": "number"},
					"leverage":                  map[string]any{"type": "integer"},
					"stop_loss":                 map[string]any{"type": "number"},
					"take_profit":               map[string]any{"type": "number"},
					"position_side":             map[string]any{"type": "string", "enum": []string{"long", "short"}, "description": "Explicit position direction. Required for every non-open action."},
					"lifecycle_id":              map[string]any{"type": "string"},
					"lifecycle_revision":        map[string]any{"type": "integer"},
					"revision":                  map[string]any{"type": "integer"},
					"position_quantity":         map[string]any{"type": "number"},
					"trailing_offset_pct":       map[string]any{"type": "number"},
					"trailing_activation_price": map[string]any{"type": "number"},
					"trailing_price_type":       map[string]any{"type": "string", "enum": []string{"mark", "last", "index"}},
					"is_cross_margin":           map[string]any{"type": "boolean"},
					"slip_ratio":                map[string]any{"type": "number"},
				},
				"required": []string{"action", "symbol"},
			},
		},
	},
}

// Agent handles one Telegram chat session on the isolated "telegram" channel.
// It exposes only read-only API queries and proposal-drafting tools and runs
// every LLM turn through the independent Harness RoleAssistant loop.
type Agent struct {
	apiTool       *apiCallTool
	execClient    *confirmedActionClient
	st            *store.Store
	getLLM        func() mcp.AIClient
	memory        *session.Memory
	systemPrompt  string
	userID        string
	chatID        int64
	permCheck     PermissionProvider
	tradeExec     ManualTradeExecutor
	equityFn      EquityFetcher
	langFn        func() string
	nowFn         func() time.Time
	subMu         sync.RWMutex
	taskSubmitter TaskSubmitter
}

// New creates an Agent for one Telegram chat session.
func New(apiPort int, botToken, userID string, getLLM func() mcp.AIClient, systemPrompt string) *Agent {
	var llm mcp.AIClient
	if getLLM != nil {
		llm = getLLM()
	}
	a := &Agent{
		apiTool:      newAPICallTool(apiPort, botToken),
		execClient:   newConfirmedActionClient(apiPort, botToken),
		getLLM:       getLLM,
		memory:       session.NewMemory(llm),
		systemPrompt: systemPrompt,
		userID:       userID,
		nowFn:        time.Now,
	}
	if client, err := harness.NewTaskClientFromEnv(); err != nil {
		logger.Warnf("Telegram agent: harness task client unavailable: %v", err)
	} else if client != nil {
		a.taskSubmitter = client
	}
	return a
}

// SetTaskSubmitter overrides the Harness submitter for this Agent.
func (a *Agent) SetTaskSubmitter(sub TaskSubmitter) {
	if a == nil {
		return
	}
	a.subMu.Lock()
	a.taskSubmitter = sub
	a.subMu.Unlock()
}

// Close removes this Agent from the Telegram Harness callback registry.
func (a *Agent) Close() {
	unregisterTelegramAgent(a)
}

func (a *Agent) resolveTaskSubmitter() TaskSubmitter {
	if a == nil {
		return nil
	}
	a.subMu.RLock()
	sub := a.taskSubmitter
	a.subMu.RUnlock()
	if sub != nil {
		return sub
	}
	telegramAgentRegistry.mu.RLock()
	factory := telegramAgentRegistry.factory
	telegramAgentRegistry.mu.RUnlock()
	if factory != nil {
		if created := factory(a); created != nil {
			a.SetTaskSubmitter(created)
			return created
		}
	}
	if client, err := harness.NewTaskClientFromEnv(); err != nil {
		logger.Warnf("Telegram agent: harness task client unavailable: %v", err)
	} else if client != nil {
		a.SetTaskSubmitter(client)
		return client
	}
	return nil
}

// ExecuteHarnessTool dispatches a RoleAssistant tool call for a Telegram task
// after re-authorizing the stored task identity, channel, cancel/clear flags,
// and session generation.
func ExecuteHarnessTool(ctx context.Context, st *store.Store, req harness.ToolRequest) (harness.ToolResult, error) {
	if st == nil {
		return harness.ToolResult{}, harness.ErrNotImplemented
	}
	tasks := st.AgentTask()
	task, err := tasks.GetTask(ctx, req.TaskID)
	if err != nil {
		if errors.Is(err, store.ErrAgentTaskNotFound) {
			return harness.ToolResult{}, harness.ErrTaskNotFound
		}
		return harness.ToolResult{}, err
	}
	if task.Channel != ChannelTelegram || task.Cleared || task.CancelRequested || task.TerminalCommittedAt != nil {
		return harness.ToolResult{}, harness.ErrActionNotExecutable
	}
	gen, err := tasks.CurrentGeneration(ctx, task.UserID, ChannelTelegram)
	if err != nil {
		return harness.ToolResult{}, err
	}
	if gen != task.SessionGeneration {
		return harness.ToolResult{}, harness.ErrActionNotExecutable
	}
	var meta struct {
		Lang   string `json:"lang"`
		ChatID int64  `json:"chat_id"`
	}
	_ = json.Unmarshal([]byte(task.InputJSON), &meta)
	a := lookupTelegramAgent(task.UserID, meta.ChatID)
	if a == nil {
		return harness.ToolResult{}, harness.ErrTaskNotFound
	}
	lang := normLang(meta.Lang)
	tc := mcp.ToolCall{
		ID:       req.CallID,
		Type:     "function",
		Function: mcp.ToolCallFunction{Name: req.Name, Arguments: string(req.Params)},
	}
	ctx = nofxiagent.WithProposalTaskBinding(ctx, task.ID, task.SessionGeneration)
	payload, card := a.executeToolCall(ctx, task.ID, lang, tc)
	if card != nil {
		if cb := lookupTaskCallbacks(task.ID); cb != nil {
			cb.mu.Lock()
			cb.drafted = append(cb.drafted, *card)
			onCard := cb.onCard
			cb.mu.Unlock()
			if onCard != nil {
				onCard(*card)
			}
		}
	}
	if !json.Valid([]byte(payload)) {
		encoded, err := json.Marshal(map[string]string{"result": payload})
		if err != nil {
			return harness.ToolResult{}, err
		}
		payload = string(encoded)
	}
	return harness.ToolResult{CallID: req.CallID, OK: true, Payload: json.RawMessage(payload)}, nil
}

// IssueHarnessCredential re-authorizes a stored Telegram task and issues its
// bound model credential with provider defaults and reasoning effort.
func IssueHarnessCredential(ctx context.Context, st *store.Store, req harness.CredentialRequest) (harness.Credential, error) {
	if st == nil {
		return harness.Credential{}, harness.ErrNotImplemented
	}
	tasks := st.AgentTask()
	task, err := tasks.GetTask(ctx, req.TaskID)
	if err != nil {
		if errors.Is(err, store.ErrAgentTaskNotFound) {
			return harness.Credential{}, harness.ErrTaskNotFound
		}
		return harness.Credential{}, err
	}
	if task.Channel != ChannelTelegram || task.Cleared || task.CancelRequested || task.TerminalCommittedAt != nil {
		return harness.Credential{}, harness.ErrActionNotExecutable
	}
	gen, err := tasks.CurrentGeneration(ctx, task.UserID, ChannelTelegram)
	if err != nil {
		return harness.Credential{}, err
	}
	if gen != task.SessionGeneration {
		return harness.Credential{}, harness.ErrActionNotExecutable
	}
	modelID := strings.TrimSpace(task.ModelID)
	if modelID == "" {
		if cfg, err := st.TelegramConfig().Get(); err == nil && cfg != nil {
			modelID = strings.TrimSpace(cfg.ModelID)
		}
	}
	if modelID == "" {
		return harness.Credential{}, errors.New("telegram model is not configured")
	}
	model, err := st.AIModel().GetOwned(task.UserID, modelID)
	if err != nil || model == nil || !model.Usable() {
		return harness.Credential{}, fmt.Errorf("telegram model %s is unavailable", modelID)
	}
	if task.ModelRevision != "" && trader.ModelRevisionOf(model) != task.ModelRevision {
		return harness.Credential{}, fmt.Errorf("telegram model revision changed for %s", modelID)
	}
	return trader.CredentialFromModel(model, "")
}

// ExecuteToolForHarness lets in-process tests execute a Telegram tool call
// through the same agent path without a business HTTP hop.
func (a *Agent) ExecuteToolForHarness(ctx context.Context, taskID, lang string, req harness.ToolRequest) (harness.ToolResult, error) {
	if a != nil && a.st != nil && strings.TrimSpace(taskID) != "" {
		if task, err := a.st.AgentTask().GetTask(ctx, taskID); err == nil {
			ctx = nofxiagent.WithProposalTaskBinding(ctx, task.ID, task.SessionGeneration)
		}
	}
	tc := mcp.ToolCall{
		ID:       req.CallID,
		Type:     "function",
		Function: mcp.ToolCallFunction{Name: req.Name, Arguments: string(req.Params)},
	}
	payload, card := a.executeToolCall(ctx, taskID, normLang(lang), tc)
	if card != nil {
		if cb := lookupTaskCallbacks(taskID); cb != nil {
			cb.mu.Lock()
			cb.drafted = append(cb.drafted, *card)
			onCard := cb.onCard
			cb.mu.Unlock()
			if onCard != nil {
				onCard(*card)
			}
		}
	}
	if !json.Valid([]byte(payload)) {
		encoded, err := json.Marshal(map[string]string{"result": payload})
		if err != nil {
			return harness.ToolResult{}, err
		}
		payload = string(encoded)
	}
	return harness.ToolResult{CallID: req.CallID, OK: true, Payload: json.RawMessage(payload)}, nil
}

// GenerateBotToken creates a JWT for local backend API calls.
// Note: auth.GenerateJWT currently only issues 24h tokens.
func GenerateBotToken(userID string) (string, error) {
	return auth.GenerateJWT(userID, "bot@internal")
}

func (a *Agent) proposalNow() time.Time {
	if a.nowFn != nil {
		return a.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (a *Agent) currentLang() string {
	if a.langFn != nil {
		if l := strings.TrimSpace(a.langFn()); l != "" {
			return normLang(l)
		}
	}
	if a.st != nil {
		return normLang(a.st.TelegramConfig().GetLanguage())
	}
	return "zh"
}

func (a *Agent) buildAccountContext() string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("[Current Account State — User: %s, Channel: %s]\n\n", a.userID, ChannelTelegram))

	modelsRaw := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/models"})
	sb.WriteString("## AI Models\n")
	var models []struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Provider string `json:"provider"`
		Enabled  bool   `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(modelsRaw), &models); err == nil && len(models) > 0 {
		for _, m := range models {
			status := "disabled"
			if m.Enabled {
				status = "ENABLED"
			}
			sb.WriteString(fmt.Sprintf("  • ai_model_id=\"%s\"  provider=%s  name=%s  [%s]\n", m.ID, m.Provider, m.Name, status))
		}
	} else {
		sb.WriteString(modelsRaw)
	}
	sb.WriteString("\n")

	exchangesRaw := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/exchanges"})
	sb.WriteString("## Exchanges\n")
	var exchanges []struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		ExchangeType string `json:"exchange_type"`
		AccountName  string `json:"account_name"`
		Enabled      bool   `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(exchangesRaw), &exchanges); err == nil && len(exchanges) > 0 {
		for _, e := range exchanges {
			status := "disabled"
			if e.Enabled {
				status = "ENABLED"
			}
			sb.WriteString(fmt.Sprintf("  • exchange_id=\"%s\"  type=%s  account=%s  [%s]\n", e.ID, e.ExchangeType, e.AccountName, status))
		}
	} else {
		sb.WriteString(exchangesRaw)
	}
	sb.WriteString("\n")

	strategiesRaw := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/strategies"})
	sb.WriteString("## Strategies\n")
	var strategies []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(strategiesRaw), &strategies); err == nil && len(strategies) > 0 {
		for _, s := range strategies {
			sb.WriteString(fmt.Sprintf("  • strategy_id=\"%s\"  name=%s\n", s.ID, s.Name))
		}
	} else {
		sb.WriteString(strategiesRaw)
	}
	sb.WriteString("\n")

	tradersRaw := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/my-traders"})
	sb.WriteString("## Traders\n")
	var traders []struct {
		TraderID      string `json:"trader_id"`
		Name          string `json:"trader_name"`
		IsRunning     bool   `json:"is_running"`
		DesiredState  string `json:"desired_state"`
		RuntimeStatus string `json:"runtime_status"`
	}
	if err := json.Unmarshal([]byte(tradersRaw), &traders); err == nil && len(traders) > 0 {
		for _, t := range traders {
			status := formatTraderContextStatus(t.IsRunning, t.DesiredState, t.RuntimeStatus)
			sb.WriteString(fmt.Sprintf("  • trader_id=\"%s\"  name=%s  [%s]\n", t.TraderID, t.Name, status))
		}
	} else {
		sb.WriteString(tradersRaw)
	}
	sb.WriteString("\n")

	for _, t := range traders {
		if !t.IsRunning && strings.ToLower(strings.TrimSpace(t.DesiredState)) != store.TraderDesiredRunning {
			continue
		}
		acct := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/account?trader_id=" + t.TraderID})
		sb.WriteString(fmt.Sprintf("Account [%s]:\n%s\n\n", t.Name, acct))
		stats := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/statistics?trader_id=" + t.TraderID})
		sb.WriteString(fmt.Sprintf("Statistics [%s]:\n%s\n\n", t.Name, stats))
	}
	return sb.String()
}

func formatTraderContextStatus(isRunning bool, desiredState, runtimeStatus string) string {
	desired := strings.ToLower(strings.TrimSpace(desiredState))
	runtime := strings.ToLower(strings.TrimSpace(runtimeStatus))
	switch {
	case runtime == store.TraderRuntimeRecovering:
		if desired != "" {
			return "RECOVERING (desired=" + desired + ")"
		}
		return "RECOVERING"
	case runtime == store.TraderRuntimeRestricted:
		if desired != "" {
			return "RESTRICTED (desired=" + desired + ")"
		}
		return "RESTRICTED"
	case isRunning:
		return "RUNNING"
	case desired == store.TraderDesiredRunning:
		if runtime != "" {
			return strings.ToUpper(runtime) + " (desired=running)"
		}
		return "DESIRED_RUNNING"
	default:
		return "stopped"
	}
}

// Run processes one Telegram message and returns the plain final reply.
func (a *Agent) Run(userMessage string, onChunk func(string)) string {
	return a.RunWithHooks(context.Background(), userMessage, RunHooks{OnChunk: onChunk}).Reply
}

// RunWithHooks executes one Telegram turn through Harness RoleAssistant with
// credential interception, cross-channel checks, chained create+start
// rejection, task persistence on the isolated "telegram" channel, and
// structured proposal drafting.
func (a *Agent) RunWithHooks(ctx context.Context, userMessage string, hooks RunHooks) RunOutcome {
	lang := a.currentLang()

	// 1. Intercept credentials BEFORE any task row, memory, log, or Harness call (AC-11).
	if scan := ScanCredentials(userMessage); scan.Detected {
		reply := CredentialRedirectMessage(lang)
		if hooks.OnChunk != nil {
			hooks.OnChunk(reply)
		}
		return RunOutcome{Reply: reply, BlockedCredential: true}
	}

	// 2. Reject explicit chained create-and-start demands (AC-04 / R4b).
	if isChainedCreateAndStartRequest(userMessage) {
		reply := labelOr(
			"已拒绝直接创建并启动请求。Telegram 不支持连建连启：请先起草并确认创建（交易员默认停止），如需启动再另行确认与复核。",
			"Direct create-and-start is rejected. Chained creation and startup are forbidden on Telegram: draft and confirm creation first (trader defaults to stopped), then confirm startup separately.",
			lang,
		)
		if hooks.OnChunk != nil {
			hooks.OnChunk(reply)
		}
		return RunOutcome{Reply: reply, BlockedChained: true}
	}

	// 3. Handle explicit text confirm/cancel and cross-channel reference rejection deterministically (zero LLM).
	if outcome, handled := a.handleTextProposalIntent(ctx, userMessage, lang, hooks); handled {
		return outcome
	}

	sub := a.resolveTaskSubmitter()
	if sub == nil {
		return RunOutcome{Reply: "AI assistant unavailable. Harness is not configured."}
	}
	registerTelegramAgent(a)

	// 4. Persist task on the isolated "telegram" channel (never touching "web").
	taskID, modelID, modelRev, effort, deadline := a.createTelegramTask(ctx, userMessage, lang)
	if taskID == "" {
		reply := labelOr(
			"AI 助手暂时不可用，任务持久化失败，请稍后重试。",
			"AI assistant temporarily unavailable: failed to persist task. Please try again.",
			lang,
		)
		if hooks.OnChunk != nil {
			hooks.OnChunk(reply)
		}
		return RunOutcome{Reply: reply}
	}
	finishTask := func(state, reason string) {
		if a.st == nil || taskID == "" {
			return
		}
		_, _ = a.st.AgentTask().CommitTerminal(ctx, taskID, 1, state, reason)
	}

	cbState := registerTaskCallbacks(taskID, a, hooks.OnProposal)
	defer unregisterTaskCallbacks(taskID, cbState)
	snapshotDrafted := func() []nofxiagent.ActionProposal {
		cbState.mu.Lock()
		defer cbState.mu.Unlock()
		return append([]nofxiagent.ActionProposal(nil), cbState.drafted...)
	}

	histCtx := a.memory.BuildContext()
	var firstUserContent string
	if histCtx == "" {
		firstUserContent = a.buildAccountContext() + "\n[User Message]\n" + userMessage
	} else {
		firstUserContent = histCtx + "\n---\nUser: " + userMessage
	}
	messages := []mcp.Message{
		mcp.NewSystemMessage(a.systemPrompt),
		mcp.NewUserMessage(firstUserContent),
	}
	budget := harness.Budget{
		MaxRounds:      maxIterations,
		MaxToolCalls:   12,
		MaxTotalTokens: 96000,
		WallTimeout:    store.AgentTaskTimeout,
	}
	if a.st != nil && modelID != "" {
		if model, err := a.st.AIModel().GetOwned(a.userID, modelID); err == nil && model != nil {
			out := mcp.EffectiveOutputTokenBudget(model.ReasoningEffort, model.Capability().MaxOutputTokens)
			if out > budget.MaxTotalTokens {
				out = budget.MaxTotalTokens
			}
			budget.OutputBudget = out
		}
	}
	rawInput, err := json.Marshal(harness.AssistantTaskInput{
		Messages:        messages,
		Tools:           telegramTools,
		ToolChoice:      "auto",
		Lang:            lang,
		ModelID:         modelID,
		ModelRevision:   modelRev,
		ReasoningEffort: effort,
		Channel:         ChannelTelegram,
	})
	if err != nil {
		finishTask(store.AgentTaskFailed, "request_build_failed")
		return RunOutcome{Reply: "AI assistant temporarily unavailable. Please try again.", TaskID: taskID}
	}
	digestSum := sha256.Sum256(rawInput)
	digest := hex.EncodeToString(digestSum[:])
	if _, err := sub.SubmitTask(ctx, harness.AcceptRequest{
		ProtocolVersion: harness.ProtocolVersion,
		TaskID:          taskID,
		Attempt:         1,
		Digest:          digest,
		Role:            harness.RoleAssistant,
		Input:           rawInput,
		Budget:          budget,
		Deadline:        deadline,
	}); err != nil {
		if _, statusErr := sub.TaskStatus(ctx, taskID); statusErr != nil {
			logger.Errorf("Telegram agent: harness submit failed: %v", err)
			finishTask(store.AgentTaskInterrupted, store.AgentTaskReasonSubmitUnknown)
			return RunOutcome{Reply: "AI assistant temporarily unavailable. Please try again.", TaskID: taskID}
		}
	}

	state, reason, content := a.pollHarnessTask(ctx, sub, taskID, deadline, hooks)
	drafted := snapshotDrafted()

	switch harness.TaskStatus(state) {
	case harness.TaskCompleted:
		reply := strings.TrimSpace(content)
		if len(drafted) > 0 {
			note := labelOr(
				"（以上操作尚未生效，请在确认卡片上点击按钮或明确回复「确认 prop_xxx」/「取消 prop_xxx」。）",
				"(No action has taken effect yet. Confirm or cancel via the card buttons or reply \"confirm prop_xxx\" / \"cancel prop_xxx\".)",
				lang,
			)
			if !strings.Contains(reply, "尚未生效") && !strings.Contains(strings.ToLower(reply), "not taken effect") {
				reply = strings.TrimSpace(reply + "\n\n" + note)
			}
		}
		if hooks.OnChunk != nil {
			hooks.OnChunk(reply)
		}
		a.memory.Add("user", userMessage)
		a.memory.Add("assistant", reply)
		finishTask(store.AgentTaskCompleted, "")
		return RunOutcome{Reply: reply, TaskID: taskID, DraftedProposals: drafted}
	case harness.TaskFailed:
		if strings.Contains(reason, "max_rounds") {
			reply := "Operation completed. Please check your account for the latest status. / 操作已完成，请检查您的账户查看最新状态。"
			if len(drafted) > 0 {
				reply = labelOr(
					"已生成待确认卡片，尚未执行任何变更。请核对卡片后确认或取消。",
					"Confirmation card(s) drafted; no change has executed yet. Review and confirm or cancel.",
					lang,
				)
			}
			a.memory.Add("user", userMessage)
			a.memory.Add("assistant", reply)
			finishTask(store.AgentTaskCompleted, "max_iterations")
			return RunOutcome{Reply: reply, TaskID: taskID, DraftedProposals: drafted}
		}
		finishTask(store.AgentTaskFailed, reason)
		return RunOutcome{Reply: "AI assistant temporarily unavailable. Please try again.", TaskID: taskID, DraftedProposals: drafted}
	case harness.TaskCancelled:
		finishTask(store.AgentTaskCancelled, reason)
		return RunOutcome{Reply: "Request cancelled.", TaskID: taskID, DraftedProposals: drafted}
	default:
		finishTask(store.AgentTaskInterrupted, reason)
		return RunOutcome{Reply: "AI assistant temporarily unavailable. Please try again.", TaskID: taskID, DraftedProposals: drafted}
	}
}

const maxR1cGraceRetries = 5

func (a *Agent) pollHarnessTask(ctx context.Context, sub TaskSubmitter, taskID string, deadline time.Time, hooks RunHooks) (state, reason, content string) {
	var after int64
	sentProgress := false
	graceRetries := 0
	for {
		events, err := sub.FetchEvents(ctx, taskID, 1, after)
		if err != nil {
			return string(harness.TaskInterrupted), "harness_fetch_failed", content
		}
		var completedAt time.Time
		if !deadline.After(a.proposalNow()) && len(events) > 0 {
			if ht, statusErr := sub.TaskStatus(ctx, taskID); statusErr == nil &&
				ht.TerminalState != "" &&
				!ht.TerminalCommitted.IsZero() &&
				!ht.TerminalCommitted.After(deadline) {
				completedAt = ht.TerminalCommitted.UTC()
			}
		}
		var acked []int64
		for _, ev := range events {
			after = ev.Seq
			if a.st != nil {
				evTime := completedAt
				if evTime.IsZero() && ev.Type == harness.EventTerminal {
					if ht, statusErr := sub.TaskStatus(ctx, taskID); statusErr == nil && !ht.TerminalCommitted.IsZero() {
						evTime = ht.TerminalCommitted.UTC()
					}
				}
				_, _, appendErr := a.st.AgentTask().AppendTaskEvent(ctx, store.AppendAgentTaskEvent{
					TaskID: taskID, Attempt: ev.Attempt, SourceSeq: ev.Seq,
					Type: ev.Type, Payload: string(ev.Payload), CompletedAt: evTime,
				})
				if appendErr == nil ||
					errors.Is(appendErr, store.ErrAgentTaskTerminal) ||
					errors.Is(appendErr, store.ErrAgentTaskCancelled) ||
					errors.Is(appendErr, store.ErrAgentTaskCleared) ||
					errors.Is(appendErr, store.ErrAgentTaskStaleGeneration) {
					acked = append(acked, ev.Seq)
				}
			} else {
				acked = append(acked, ev.Seq)
			}
			switch ev.Type {
			case harness.EventToolGranted:
				if !sentProgress && hooks.OnChunk != nil {
					sentProgress = true
					hooks.OnChunk("⏳")
				}
			case "delta":
				var p struct {
					Text string `json:"text"`
				}
				if json.Unmarshal(ev.Payload, &p) == nil {
					content += p.Text
				}
			case harness.EventTerminal:
				var p struct {
					State   string `json:"state"`
					Reason  string `json:"reason"`
					Content string `json:"content"`
				}
				if json.Unmarshal(ev.Payload, &p) == nil {
					state = p.State
					reason = p.Reason
					if p.Content != "" {
						content = p.Content
					}
				}
			}
		}
		if len(acked) > 0 {
			_, _ = sub.AckEvents(ctx, taskID, 1, acked)
		}
		if state != "" {
			return state, reason, content
		}
		if !deadline.After(a.proposalNow()) {
			if ht, statusErr := sub.TaskStatus(ctx, taskID); statusErr == nil &&
				ht.TerminalState != "" &&
				!ht.TerminalCommitted.IsZero() &&
				!ht.TerminalCommitted.After(deadline) {
				if len(events) > 0 {
					graceRetries = 0
				} else if graceRetries >= maxR1cGraceRetries {
					return string(ht.TerminalState), "recovered_from_harness", content
				} else {
					graceRetries++
				}
				select {
				case <-ctx.Done():
					return string(harness.TaskCancelled), store.AgentTaskReasonCancelled, content
				case <-time.After(20 * time.Millisecond):
				}
				continue
			}
			return string(harness.TaskInterrupted), store.AgentTaskReasonDeadline, content
		}
		select {
		case <-ctx.Done():
			return string(harness.TaskCancelled), store.AgentTaskReasonCancelled, content
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (a *Agent) createTelegramTask(ctx context.Context, message, lang string) (taskID, modelID, modelRev, effort string, deadline time.Time) {
	deadline = a.proposalNow().Add(store.AgentTaskTimeout)
	if a.st == nil || a.userID == "" {
		return "", "", "", "", deadline
	}
	gen, err := a.st.AgentTask().CurrentGeneration(ctx, a.userID, ChannelTelegram)
	if err != nil {
		return "", "", "", "", deadline
	}
	if cfg, err := a.st.TelegramConfig().Get(); err == nil && cfg != nil {
		if cfgModelID := strings.TrimSpace(cfg.ModelID); cfgModelID != "" {
			if model, err := a.st.AIModel().GetOwned(a.userID, cfgModelID); err == nil && model != nil && model.Usable() {
				modelID = model.ID
				modelRev = trader.ModelRevisionOf(model)
				effort = model.ReasoningEffort
			}
		}
	}
	inputJSON, _ := json.Marshal(map[string]any{
		"message": message,
		"lang":    lang,
		"channel": ChannelTelegram,
		"chat_id": a.chatID,
	})
	sum := sha256.Sum256(inputJSON)
	taskID = store.NewAgentTaskID()
	reqID := fmt.Sprintf("tg_%d_%s", a.chatID, taskID)
	_, _, err = a.st.AgentTask().CreateTask(ctx, store.CreateAgentTaskRequest{
		ID:                taskID,
		UserID:            a.userID,
		Channel:           ChannelTelegram,
		SessionGeneration: gen,
		RequestID:         reqID,
		RequestDigest:     hex.EncodeToString(sum[:]),
		Role:              store.AgentTaskRoleAssistant,
		ModelID:           modelID,
		ModelRevision:     modelRev,
		ReasoningEffort:   effort,
		InputJSON:         string(inputJSON),
		Deadline:          deadline,
	})
	if err != nil {
		return "", "", "", "", deadline
	}
	_, _ = a.st.AgentTask().MarkRunning(ctx, taskID)
	return taskID, modelID, modelRev, effort, deadline
}

func (a *Agent) executeToolCall(ctx context.Context, taskID, lang string, tc mcp.ToolCall) (string, *nofxiagent.ActionProposal) {
	// Guard every tool argument against accidental/injected raw credentials (AC-11).
	if scan := ScanToolArgs(tc.Function.Arguments); scan.Detected {
		logger.Warnf("Telegram agent: blocked credential-bearing tool args for tool=%s", tc.Function.Name)
		return marshalJSONError(CredentialRedirectMessage(lang)), nil
	}

	switch tc.Function.Name {
	case "api_request":
		var apiReq apiRequest
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &apiReq); err != nil {
			logger.Errorf("Telegram agent: invalid tool args for call %s: %v", tc.ID, err)
			return fmt.Sprintf(`{"error":"invalid arguments: %s"}`, err.Error()), nil
		}
		logger.Infof("Telegram agent: tool=%s %s %s", tc.ID, apiReq.Method, apiReq.Path)
		return a.apiTool.execute(&apiReq), nil
	case "draft_strategy_action":
		return a.draftStrategyAction(ctx, taskID, lang, tc.Function.Arguments)
	case "draft_trader_action":
		return a.draftTraderAction(ctx, taskID, lang, tc.Function.Arguments)
	case "draft_manual_trade":
		return a.draftManualTrade(ctx, taskID, lang, tc.Function.Arguments)
	default:
		return marshalJSONError("unknown tool: " + tc.Function.Name), nil
	}
}

func (a *Agent) handleTextProposalIntent(ctx context.Context, text, lang string, hooks RunHooks) (RunOutcome, bool) {
	if a.st == nil {
		return RunOutcome{}, false
	}
	intent, ok := parseTextIntent(text)
	if !ok {
		return RunOutcome{}, false
	}

	proposalID := intent.proposalID
	if proposalID == "" {
		gen, err := a.st.AgentTask().CurrentGeneration(ctx, a.userID, ChannelTelegram)
		if err != nil {
			return RunOutcome{}, false
		}
		pendings, err := a.st.ActionProposal().ListPending(ctx, a.userID, ChannelTelegram, gen, 10)
		if err != nil || len(pendings) == 0 {
			return RunOutcome{}, false
		}
		if len(pendings) > 1 {
			reply := labelOr(
				"有多个待确认操作，请点击具体卡片按钮，或回复「确认 prop_xxx」/「取消 prop_xxx」。",
				"Multiple proposals are pending. Tap a card button or reply \"confirm prop_xxx\" / \"cancel prop_xxx\".",
				lang,
			)
			if hooks.OnChunk != nil {
				hooks.OnChunk(reply)
			}
			return RunOutcome{Reply: reply}, true
		}
		proposalID = pendings[0].ID
	}

	if intent.cancel {
		res, err := a.CancelProposal(ctx, a.userID, a.chatID, proposalID, lang)
		if err != nil {
			reply, cross := formatProposalErr(err, lang)
			if hooks.OnChunk != nil {
				hooks.OnChunk(reply)
			}
			return RunOutcome{Reply: reply, BlockedCrossChannel: cross}, true
		}
		if hooks.OnChunk != nil {
			hooks.OnChunk(res.Message)
		}
		return RunOutcome{Reply: res.Message, ConfirmOutcome: &ConfirmOutcome{Result: res, DisplayText: res.Message}}, true
	}

	out, err := a.ConfirmProposal(ctx, a.userID, a.chatID, proposalID, intent.option, "", lang)
	if err != nil {
		reply, cross := formatProposalErr(err, lang)
		if hooks.OnChunk != nil {
			hooks.OnChunk(reply)
		}
		return RunOutcome{Reply: reply, BlockedCrossChannel: cross}, true
	}
	if hooks.OnChunk != nil {
		hooks.OnChunk(out.DisplayText)
	}
	return RunOutcome{Reply: out.DisplayText, ConfirmOutcome: out}, true
}

func formatProposalErr(err error, lang string) (string, bool) {
	switch {
	case errors.Is(err, ErrCrossChannelProposal):
		return labelOr(
			"已拒绝跨渠道确认：不能在 Telegram 确认或取消工作台提案。",
			"Cross-channel confirmation rejected: web workspace proposals cannot be confirmed or cancelled in Telegram.",
			lang,
		), true
	case errors.Is(err, ErrBindingChanged):
		return labelOr(
			"已拒绝执行：Telegram 绑定或权限已变化，请重新核对后发起新提案。",
			"Rejected: Telegram binding or permission changed after this proposal was created.",
			lang,
		), false
	case errors.Is(err, store.ErrProposalExpired):
		return labelOr("该提案已过期，请重新发起。", "This proposal has expired. Please draft a new one.", lang), false
	case errors.Is(err, store.ErrProposalAlreadyResolved):
		return labelOr("该提案已处理，无需重复操作。", "This proposal has already been resolved.", lang), false
	case errors.Is(err, store.ErrProposalStale):
		return labelOr("对象状态或版本已变化，已拒绝旧提案，请重新核对后起草。", "Target state or version changed; stale proposal rejected.", lang), false
	case errors.Is(err, store.ErrProposalNotFound):
		return labelOr("未找到该提案或无权访问。", "Proposal not found or inaccessible.", lang), false
	case errors.Is(err, store.ErrProposalInvalidOption):
		return labelOr("无效的确认选项（大额交易需显式确认，共用策略需选择全部修改或复制独立）。", "Invalid confirmation option.", lang), false
	default:
		return labelOr("操作失败：", "Action failed: ", lang) + err.Error(), false
	}
}

// ResetMemory clears only this Telegram chat's memory; web workspace is untouched.
func (a *Agent) ResetMemory() {
	if a.memory != nil {
		a.memory.ResetFull()
	}
}
