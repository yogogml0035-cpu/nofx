package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"nofx/harness"
	"nofx/mcp"
	"nofx/store"
	"nofx/trader"
)

const assistantProposalSourceSeqBase int64 = 1 << 50

// BuildAssistantAcceptRequest renders the full RoleAssistant prompt, toolset,
// and output budget for Harness execution without losing task identity.
func (a *Agent) BuildAssistantAcceptRequest(task store.AgentTask) (harness.AcceptRequest, error) {
	budget := harness.RoleAssistantBudget()
	if a == nil {
		return harness.AcceptRequest{
			ProtocolVersion: harness.ProtocolVersion,
			TaskID:          task.ID,
			Attempt:         1,
			Digest:          task.RequestDigest,
			Role:            harness.RoleAssistant,
			Input:           json.RawMessage(task.InputJSON),
			Budget:          budget,
			Deadline:        task.DeadlineAt,
		}, nil
	}
	var in agentTaskInput
	if err := json.Unmarshal([]byte(task.InputJSON), &in); err != nil {
		return harness.AcceptRequest{}, fmt.Errorf("decode assistant task input: %w", err)
	}
	lang := strings.TrimSpace(in.Lang)
	if lang != "zh" && lang != "en" {
		lang = "zh"
	}
	numericUserID := SessionUserIDFromKey(task.UserID)
	messages := []mcp.Message{mcp.NewSystemMessage(a.buildSystemPromptForStoreUser(lang, task.UserID))}
	if wc := in.WorkspaceContext; wc != nil {
		if wcPrompt := formatWorkspaceContextForPrompt(lang, wc); wcPrompt != "" {
			messages = append(messages, mcp.NewSystemMessage(wcPrompt))
		}
	}
	if prefs := a.buildPersistentPreferencesContext(numericUserID); prefs != "" {
		messages = append(messages, mcp.NewSystemMessage(prefs))
	}
	if taskCtx := buildTaskStateContext(a.getTaskState(numericUserID)); taskCtx != "" {
		messages = append(messages, mcp.NewSystemMessage(taskCtx))
	}
	if proposalCtx := a.buildRecentProposalsContext(task, lang); proposalCtx != "" {
		messages = append(messages, mcp.NewSystemMessage(proposalCtx))
	}
	messages = append(messages, a.recentHistoryMessages(numericUserID, in.Message)...)
	messages = append(messages, mcp.NewUserMessage(in.Message))

	effort := task.ReasoningEffort
	if effort == "" {
		effort = in.ReasoningEffort
	}
	modelMaxOutput := 0
	if a.store != nil && task.ModelID != "" {
		if model, err := a.store.AIModel().GetOwned(task.UserID, task.ModelID); err == nil && model != nil {
			modelMaxOutput = model.Capability().MaxOutputTokens
			if model.ReasoningEffort != "" {
				effort = model.ReasoningEffort
			}
		}
	}
	outputBudget := mcp.EffectiveOutputTokenBudget(effort, modelMaxOutput)
	if outputBudget > budget.MaxTotalTokens {
		outputBudget = budget.MaxTotalTokens
	}
	budget.OutputBudget = outputBudget

	envelope := harness.AssistantTaskInput{
		Messages:        messages,
		Tools:           agentTools(),
		ToolChoice:      "auto",
		Lang:            lang,
		ModelID:         task.ModelID,
		ModelRevision:   task.ModelRevision,
		ReasoningEffort: effort,
		Channel:         task.Channel,
	}
	raw, err := json.Marshal(envelope)
	if err != nil {
		return harness.AcceptRequest{}, err
	}
	return harness.AcceptRequest{
		ProtocolVersion: harness.ProtocolVersion,
		TaskID:          task.ID,
		Attempt:         1,
		Digest:          task.RequestDigest,
		Role:            harness.RoleAssistant,
		Input:           raw,
		Budget:          budget,
		Deadline:        task.DeadlineAt,
	}, nil
}

// buildRecentProposalsContext injects authoritative recent proposal outcomes
// scoped strictly to this task's (user, channel, session generation). Every
// field is credential-redacted and rune-bounded before entering model messages
// so it can never trigger Accept's 64-hex credential rejection or blow up size.
func (a *Agent) buildRecentProposalsContext(task store.AgentTask, lang string) string {
	if a == nil || a.store == nil {
		return ""
	}
	channel := strings.TrimSpace(task.Channel)
	if channel == "" {
		channel = store.AgentTaskChannelWeb
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = a.store.ActionProposal().ExpireDue(ctx, a.ensureProposals().now())
	rows, err := a.store.ActionProposal().ListRecentByGeneration(ctx, task.UserID, channel, task.SessionGeneration, 8)
	if err != nil {
		if a.log() != nil {
			a.log().Warn("list recent proposals for assistant context failed", "error", err)
		}
		return ""
	}
	en := lang == "en"
	lines := make([]string, 0, len(rows))
	for i := range rows {
		row := rows[i]
		var liveStage string
		if row.ActionKind == ProposalActionTradeExecute {
			rowPtr, ls := ReconcileTradeProposalRowForRead(ctx, a.store, a.ensureProposals().now(), &row)
			if rowPtr != nil {
				row = *rowPtr
			}
			liveStage = ls
		}
		card, wireErr := ProjectProposalWire(a.store, &row, task.UserID)
		if wireErr != nil {
			continue
		}
		stage := ""
		if card.Result != nil {
			stage, _ = card.Result["stage"].(string)
		}
		if liveStage != "" {
			stage = liveStage
			if card.Result == nil {
				card.Result = map[string]any{}
			}
			card.Result["stage"] = liveStage
		}
		large := card.ActionKind == ProposalActionTradeExecute && card.Risk == "high"
		title := safeProposalContextText(RenderProposalTitle(card.ActionKind, card.TargetName, large, lang), 320)
		line := fmt.Sprintf("- [%s] %s", card.Status, title)
		fact := ""
		switch {
		case card.Code == "ACCOUNT_BUSY" || (card.Status == ProposalStatusFailed && paramString(card.Params, "occupant_name") != ""):
			fact = proposalContextOccupancyFact(card, en)
		case card.Status == ProposalStatusFailed:
			fact = RenderCardReasonText(card, lang)
		case card.ActionKind == ProposalActionTradeExecute || stage == "close_incomplete" || stage == "pending_verification" || stage == "not_sent":
			switch stage {
			case "close_incomplete":
				rq := remainingQtyText(card.Result)
				if en {
					fact = "Close accepted but incomplete; not resent automatically."
					if rq != "" {
						fact += " Remaining quantity: " + rq
					}
				} else {
					fact = "平仓单已受理但未完全平仓（未平完）；系统未自动重发。"
					if rq != "" {
						fact += " 剩余数量：" + rq
					}
				}
			case "pending_verification", "not_sent":
				fact = RenderTradeStageText(lang, stage, card.Params)
			default:
				if stage != "" {
					fact = RenderTradeStageText(lang, stage, card.Params)
				}
			}
		case card.Status == ProposalStatusPending:
			if en {
				fact = "awaiting user confirmation (not executed yet)"
			} else {
				fact = "待用户确认（尚未执行）"
			}
		case card.Status == ProposalStatusConfirmed:
			if en {
				fact = "confirmed"
			} else {
				fact = "已确认执行"
			}
		default:
			fact = RenderProposalStageText(string(card.Status), lang)
		}
		fact = safeProposalContextText(fact, 320)
		if fact != "" {
			line += " — " + fact
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	header := "【本会话确认卡真实状态（数据库记录）】以下是当前会话最近的确认卡及其真实持久化状态，按更新时间倒序列出。confirmed 表示授权与执行结果状态，不等于已成交或当前运行；历史失败原因与账户占用只反映发生时点的状态，不代表当前状态。回答“刚才为什么报错/确认卡执行结果如何”时优先据此作答，不要盲刷日志，按回答依据规则区分问原因与问办法，问原因时默认不主动附带建议。"
	if en {
		header = "[Recent action proposal results in this session (authoritative DB state)] Listed newest first. confirmed reflects authorization and result state, not proof of a fill or current runtime; past failure reasons and account occupancy describe only the state at that time, not current occupancy. When the user asks why an earlier action errored or what happened to a confirmation card, answer from these facts first instead of guessing or repeatedly scanning logs, without unsolicited suggestions for why-questions, following the answer-boundary rules above for why versus how questions."
	}
	return header + "\n" + strings.Join(lines, "\n")
}

func proposalContextOccupancyFact(card ActionProposal, en bool) string {
	name := paramString(card.Params, "occupant_name")
	withPos := false
	if card.Params != nil {
		withPos, _ = card.Params["with_positions"].(bool)
	}
	if en {
		if name != "" {
			s := fmt.Sprintf("at that time the account was occupied by %q; only one trader may run per account, so start did not take effect", name)
			if withPos {
				s += " (positions required handover review)"
			}
			return s
		}
		return "at that time the account was occupied by another occupant; only one trader may run per account, so start did not take effect"
	}
	if name != "" {
		s := fmt.Sprintf("发生时点账户由「%s」占用，同一账户只能运行一名交易员，本次启动未生效", name)
		if withPos {
			s += "且存在持仓需交接核对"
		}
		return s
	}
	return "发生时点该账户已被其他占用方使用，同一账户只能运行一名交易员，本次启动未生效"
}

func safeProposalContextText(raw string, maxRunes int) string {
	s := strings.TrimSpace(raw)
	for i := 0; i < 3; i++ {
		s = truncateRunes(strings.TrimSpace(harness.ScanCredentials(s).Redacted), maxRunes)
	}
	s = harness.ScanCredentials(s).Redacted
	if len([]rune(s)) > maxRunes {
		s = truncateRunes(s, maxRunes)
	}
	return s
}

// ExecuteHarnessAssistantTool re-authorizes a stored Web NOFXi task and runs
// one tool call, forwarding any drafted ActionProposal into agent_task_events.
func (a *Agent) ExecuteHarnessAssistantTool(ctx context.Context, req harness.ToolRequest) (harness.ToolResult, error) {
	if a == nil || a.store == nil {
		return harness.ToolResult{}, harness.ErrNotImplemented
	}
	tasks := a.store.AgentTask()
	task, err := tasks.GetTask(ctx, req.TaskID)
	if err != nil {
		if errors.Is(err, store.ErrAgentTaskNotFound) {
			return harness.ToolResult{}, harness.ErrTaskNotFound
		}
		return harness.ToolResult{}, err
	}
	if task.Channel != store.AgentTaskChannelWeb {
		return harness.ToolResult{}, harness.ErrActionNotExecutable
	}
	if task.Cleared || task.CancelRequested || task.TerminalCommittedAt != nil {
		return harness.ToolResult{}, harness.ErrActionNotExecutable
	}
	generation, err := tasks.CurrentGeneration(ctx, task.UserID, task.Channel)
	if err != nil {
		return harness.ToolResult{}, err
	}
	if generation != task.SessionGeneration {
		return harness.ToolResult{}, harness.ErrActionNotExecutable
	}

	var in agentTaskInput
	_ = json.Unmarshal([]byte(task.InputJSON), &in)
	lang := strings.TrimSpace(in.Lang)
	if lang != "zh" && lang != "en" {
		lang = "zh"
	}
	var focus *WorkspaceContext
	if strings.TrimSpace(task.WorkspaceFocusJSON) != "" && task.WorkspaceFocusJSON != "null" {
		var rawFocus WorkspaceContext
		if err := json.Unmarshal([]byte(task.WorkspaceFocusJSON), &rawFocus); err == nil {
			focus = sanitizeWorkspaceContextLogged(a.store, task.UserID, &rawFocus, a.log())
		}
	}
	callCtx := WithStoreUserID(ctx, task.UserID)
	callCtx = WithSessionPolicy(callCtx, SessionPolicy{
		Authenticated:           true,
		IsAdmin:                 task.UserID == "admin",
		CanExecuteTrade:         true,
		CanViewSensitiveSecrets: false,
	})
	callCtx = WithProposalChannel(callCtx, task.Channel)
	callCtx = WithProposalTaskBinding(callCtx, task.ID, task.SessionGeneration)
	if focus != nil {
		callCtx = WithWorkspaceContext(callCtx, focus)
	}
	callCtx = withProposalEventEmitter(callCtx, func(event, data string) {
		if event != StreamEventActionProposal || !json.Valid([]byte(data)) {
			return
		}
		if _, _, err := tasks.AppendTaskEvent(callCtx, store.AppendAgentTaskEvent{
			TaskID:    task.ID,
			Attempt:   1,
			SourceSeq: proposalSourceSeq(data),
			Type:      event,
			Payload:   data,
		}); err != nil {
			a.log().Warn("append harness action_proposal event failed", "task_id", task.ID, "error", err)
		}
	})

	call := mcp.ToolCall{
		ID:       req.CallID,
		Type:     "function",
		Function: mcp.ToolCallFunction{Name: req.Name, Arguments: string(req.Params)},
	}
	raw := a.handleToolCall(callCtx, task.UserID, SessionUserIDFromKey(task.UserID), lang, call)
	payload, ok := NormalizeBusinessToolResultForHarness(raw, agenticMaxToolBytes)
	return harness.ToolResult{CallID: req.CallID, OK: ok, Payload: json.RawMessage(payload)}, nil
}

func isSafeToolCodeString(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == ':' || r == '-' {
			continue
		}
		return false
	}
	return true
}

// NormalizeBusinessToolResultForHarness maps a tool's business JSON result to
// the Harness ToolResult payload and OK flag. Business {"error":...} results map
// to OK=false with credential-scrubbed safe fields so RoleAssistant's non-strict
// loop feeds the safe reason back to the model without tripping credential scan.
func NormalizeBusinessToolResultForHarness(raw string, maxBytes int) (string, bool) {
	var biz map[string]any
	if err := json.Unmarshal([]byte(raw), &biz); err == nil && store.HasBusinessErrorJSON(biz) {
		errText := ""
		switch v := biz["error"].(type) {
		case string:
			errText = v
		default:
			if b, mErr := json.Marshal(v); mErr == nil {
				errText = string(b)
			}
		}
		cleanErr := safeProposalContextText(errText, 240)
		if cleanErr == "" {
			cleanErr = "tool request rejected"
		}
		safe := map[string]any{"error": cleanErr}
		for _, k := range []string{"code", "error_key"} {
			if cs, ok := biz[k].(string); ok && isSafeToolCodeString(cs) {
				safe["code"] = strings.TrimSpace(cs)
				break
			}
		}
		if sr, ok := biz["safe_reason"].(string); ok && strings.TrimSpace(sr) != "" {
			safe["safe_reason"] = safeProposalContextText(sr, 240)
		}
		b, mErr := json.Marshal(safe)
		if mErr == nil && !harness.ScanToolResultJSON(string(b)).Detected {
			return string(b), false
		}
		fallback, _ := json.Marshal(map[string]string{"error": "tool request rejected", "code": "TOOL_REJECTED"})
		return string(fallback), false
	}
	payload := raw
	if maxBytes > 0 {
		payload = capAgentToolResult(raw, maxBytes)
	}
	if !json.Valid([]byte(payload)) {
		encoded, err := json.Marshal(map[string]string{"result": payload})
		if err != nil {
			return `{"error":"tool result encode failed"}`, false
		}
		payload = string(encoded)
	}
	return payload, true
}

// IssueHarnessAssistantCredential re-authorizes a stored Web NOFXi task and
// issues its bound model credential with provider defaults and reasoning effort.
func (a *Agent) IssueHarnessAssistantCredential(ctx context.Context, req harness.CredentialRequest) (harness.Credential, error) {
	if a == nil || a.store == nil {
		return harness.Credential{}, harness.ErrNotImplemented
	}
	tasks := a.store.AgentTask()
	task, err := tasks.GetTask(ctx, req.TaskID)
	if err != nil {
		if errors.Is(err, store.ErrAgentTaskNotFound) {
			return harness.Credential{}, harness.ErrTaskNotFound
		}
		return harness.Credential{}, err
	}
	if task.Channel != store.AgentTaskChannelWeb || task.Cleared || task.CancelRequested || task.TerminalCommittedAt != nil {
		return harness.Credential{}, harness.ErrActionNotExecutable
	}
	generation, err := tasks.CurrentGeneration(ctx, task.UserID, task.Channel)
	if err != nil {
		return harness.Credential{}, err
	}
	if generation != task.SessionGeneration {
		return harness.Credential{}, harness.ErrActionNotExecutable
	}
	model, err := a.store.AIModel().GetOwned(task.UserID, task.ModelID)
	if err != nil || model == nil || !model.Usable() {
		return harness.Credential{}, fmt.Errorf("model authorization revoked: model %s is unavailable", task.ModelID)
	}
	if task.ModelRevision != "" && trader.ModelRevisionOf(model) != task.ModelRevision {
		return harness.Credential{}, fmt.Errorf("model authorization changed: task revision %s no longer matches %s", task.ModelRevision, trader.ModelRevisionOf(model))
	}
	apiKey := strings.TrimSpace(string(model.APIKey))
	if apiKey == "" {
		apiKey = providerEnvAPIKey(strings.ToLower(strings.TrimSpace(model.Provider)))
	}
	return trader.CredentialFromModel(model, apiKey)
}

func proposalSourceSeq(payload string) int64 {
	var meta struct {
		ProposalID string `json:"proposal_id"`
	}
	_ = json.Unmarshal([]byte(payload), &meta)
	h := fnv.New64a()
	if meta.ProposalID != "" {
		_, _ = h.Write([]byte(meta.ProposalID))
	} else {
		_, _ = h.Write([]byte(payload))
		_, _ = fmt.Fprintf(h, "%d", time.Now().UnixNano())
	}
	const mask = (int64(1) << 50) - 1
	return assistantProposalSourceSeqBase + (int64(h.Sum64()) & mask)
}
