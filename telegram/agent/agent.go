package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	nofxiagent "nofx/agent"
	"nofx/auth"
	"nofx/logger"
	"nofx/mcp"
	"nofx/store"
	"nofx/telegram/session"
)

const maxIterations = 10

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
			Description: "Draft a persistent Telegram confirmation card for a manual trade or protection update on an explicit exchange_id. Never places orders directly; returns account_clarification_required when multiple usable accounts exist and exchange_id is omitted. Large orders require explicit confirm_large.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":        map[string]any{"type": "string", "enum": []string{"open_long", "open_short", "close_long", "close_short", "close_long_partial", "close_short_partial", "update_stop_loss", "update_take_profit", "set_trailing_stop", "cancel_trailing_stop"}},
					"symbol":        map[string]any{"type": "string"},
					"exchange_id":   map[string]any{"type": "string"},
					"trader_id":     map[string]any{"type": "string"},
					"quantity":      map[string]any{"type": "number"},
					"notional_usd":  map[string]any{"type": "number"},
					"close_percent": map[string]any{"type": "number"},
					"leverage":      map[string]any{"type": "integer"},
					"stop_loss":     map[string]any{"type": "number"},
					"take_profit":   map[string]any{"type": "number"},
				},
				"required": []string{"action", "symbol"},
			},
		},
	},
}

// Agent handles one Telegram chat session on the isolated "telegram" channel.
// It exposes only read-only API queries and proposal-drafting tools.
type Agent struct {
	apiTool      *apiCallTool
	execClient   *confirmedActionClient
	st           *store.Store
	getLLM       func() mcp.AIClient
	memory       *session.Memory
	systemPrompt string
	userID       string
	chatID       int64
	permCheck    PermissionProvider
	tradeExec    ManualTradeExecutor
	equityFn     EquityFetcher
	langFn       func() string
	nowFn        func() time.Time
}

// New creates an Agent for one Telegram chat session.
func New(apiPort int, botToken, userID string, getLLM func() mcp.AIClient, systemPrompt string) *Agent {
	var llm mcp.AIClient
	if getLLM != nil {
		llm = getLLM()
	}
	return &Agent{
		apiTool:      newAPICallTool(apiPort, botToken),
		execClient:   newConfirmedActionClient(apiPort, botToken),
		getLLM:       getLLM,
		memory:       session.NewMemory(llm),
		systemPrompt: systemPrompt,
		userID:       userID,
		nowFn:        time.Now,
	}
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
		TraderID  string `json:"trader_id"`
		Name      string `json:"trader_name"`
		IsRunning bool   `json:"is_running"`
	}
	if err := json.Unmarshal([]byte(tradersRaw), &traders); err == nil && len(traders) > 0 {
		for _, t := range traders {
			status := "stopped"
			if t.IsRunning {
				status = "RUNNING"
			}
			sb.WriteString(fmt.Sprintf("  • trader_id=\"%s\"  name=%s  [%s]\n", t.TraderID, t.Name, status))
		}
	} else {
		sb.WriteString(tradersRaw)
	}
	sb.WriteString("\n")

	for _, t := range traders {
		if !t.IsRunning {
			continue
		}
		acct := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/account?trader_id=" + t.TraderID})
		sb.WriteString(fmt.Sprintf("Account [%s]:\n%s\n\n", t.Name, acct))
		stats := a.apiTool.execute(&apiRequest{Method: "GET", Path: "/api/statistics?trader_id=" + t.TraderID})
		sb.WriteString(fmt.Sprintf("Statistics [%s]:\n%s\n\n", t.Name, stats))
	}
	return sb.String()
}

// Run processes one Telegram message and returns the plain final reply.
func (a *Agent) Run(userMessage string, onChunk func(string)) string {
	return a.RunWithHooks(context.Background(), userMessage, RunHooks{OnChunk: onChunk}).Reply
}

// RunWithHooks executes one Telegram turn with credential interception,
// cross-channel checks, chained create+start rejection, task persistence on
// the isolated "telegram" channel, and structured proposal drafting.
func (a *Agent) RunWithHooks(ctx context.Context, userMessage string, hooks RunHooks) RunOutcome {
	lang := a.currentLang()

	// 1. Intercept credentials BEFORE any task row, memory, log, or LLM call (AC-11).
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

	llm := a.getLLM()
	if llm == nil {
		return RunOutcome{Reply: "AI assistant unavailable. Please configure an AI model in the Web UI."}
	}

	// 4. Persist task on the isolated "telegram" channel (never touching "web").
	taskID := a.createTelegramTask(ctx, userMessage, lang)
	finishTask := func(state, reason string) {
		if a.st == nil || taskID == "" {
			return
		}
		_, _ = a.st.AgentTask().CommitTerminal(ctx, taskID, 1, state, reason)
	}

	histCtx := a.memory.BuildContext()
	var firstUserContent string
	if histCtx == "" {
		accountCtx := a.buildAccountContext()
		firstUserContent = accountCtx + "\n[User Message]\n" + userMessage
	} else {
		firstUserContent = histCtx + "\n---\nUser: " + userMessage
	}
	turnMsgs := []mcp.Message{mcp.NewUserMessage(firstUserContent)}
	var drafted []nofxiagent.ActionProposal

	for i := 0; i < maxIterations; i++ {
		rb := mcp.NewRequestBuilder().
			WithSystemPrompt(a.systemPrompt).
			AddConversationHistory(turnMsgs).
			WithToolChoice("auto")
		for _, tool := range telegramTools {
			rb = rb.AddTool(tool)
		}
		req, err := rb.Build()
		if err != nil {
			logger.Errorf("Telegram agent: failed to build request: %v", err)
			finishTask(store.AgentTaskFailed, "request_build_failed")
			break
		}

		resp, err := llm.CallWithRequestFull(req)
		if err != nil {
			logger.Errorf("Telegram agent: LLM call failed (iteration %d): %v", i+1, err)
			finishTask(store.AgentTaskFailed, "llm_call_failed")
			return RunOutcome{Reply: "AI assistant temporarily unavailable. Please try again.", TaskID: taskID, DraftedProposals: drafted}
		}

		if len(resp.ToolCalls) == 0 {
			reply := strings.TrimSpace(resp.Content)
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
		}

		if hooks.OnChunk != nil {
			hooks.OnChunk("⏳")
		}
		turnMsgs = append(turnMsgs, mcp.Message{Role: "assistant", ToolCalls: resp.ToolCalls})

		for _, tc := range resp.ToolCalls {
			result, card := a.executeToolCall(ctx, taskID, lang, tc)
			if card != nil {
				drafted = append(drafted, *card)
				if hooks.OnProposal != nil {
					hooks.OnProposal(*card)
				}
			}
			turnMsgs = append(turnMsgs, mcp.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    result,
			})
		}
	}

	logger.Warnf("Telegram agent: max iterations (%d) reached", maxIterations)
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

func (a *Agent) createTelegramTask(ctx context.Context, message, lang string) string {
	if a.st == nil || a.userID == "" {
		return ""
	}
	gen, err := a.st.AgentTask().CurrentGeneration(ctx, a.userID, ChannelTelegram)
	if err != nil {
		return ""
	}
	inputJSON, _ := json.Marshal(map[string]any{
		"message": message,
		"lang":    lang,
		"channel": ChannelTelegram,
		"chat_id": a.chatID,
	})
	sum := sha256.Sum256(inputJSON)
	taskID := store.NewAgentTaskID()
	reqID := fmt.Sprintf("tg_%d_%d", a.chatID, a.proposalNow().UnixNano())
	_, _, err = a.st.AgentTask().CreateTask(ctx, store.CreateAgentTaskRequest{
		ID:                taskID,
		UserID:            a.userID,
		Channel:           ChannelTelegram,
		SessionGeneration: gen,
		RequestID:         reqID,
		RequestDigest:     hex.EncodeToString(sum[:]),
		Role:              store.AgentTaskRoleAssistant,
		InputJSON:         string(inputJSON),
		Deadline:          a.proposalNow().Add(store.AgentTaskTimeout),
	})
	if err != nil {
		return ""
	}
	_, _ = a.st.AgentTask().MarkRunning(ctx, taskID)
	return taskID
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
