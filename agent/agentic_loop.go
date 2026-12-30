package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"nofx/harness"
	"nofx/mcp"
)

const (
	// agenticMaxToolRounds bounds the number of LLM round-trips in one user
	// turn. Each round may execute several tool calls, so this comfortably
	// covers chained operations (create → configure → start) while still
	// terminating runaway loops.
	agenticMaxToolRounds = 12

	// agenticHistoryMessages is the number of recent history messages replayed
	// to the LLM as real conversation turns.
	agenticHistoryMessages = 12

	// agenticMaxToolBytes caps oversized JSON tool outputs to protect the context window.
	agenticMaxToolBytes = 12288
)

var agenticPerToolTimeout = 20 * time.Second

func isReadOnlyAgentTool(name string) bool {
	switch name {
	case "get_preferences",
		"get_workspace_summary",
		"get_trader_protection_status",
		"get_trader_memory",
		"get_backend_logs",
		"get_decisions",
		"query_trader_evidence",
		"get_exchange_configs",
		"get_model_configs",
		"get_strategies",
		"search_stock",
		"get_positions",
		"get_balance",
		"get_market_price",
		"get_market_snapshot",
		"get_kline",
		"get_trade_history",
		"get_candidate_coins",
		"get_watchlist",
		"get_order_book_and_flow",
		"simulate_trade_plan",
		"get_market_intelligence",
		"get_market_reference",
		"analyze_trade_setup":
		return true
	default:
		return false
	}
}

func canonicalAgentToolKey(name, argsJSON string) string {
	trimmed := strings.TrimSpace(argsJSON)
	if trimmed == "" {
		return name + "|{}"
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
		if norm, err := json.Marshal(parsed); err == nil {
			return name + "|" + string(norm)
		}
	}
	return name + "|" + trimmed
}

func capAgentToolResult(raw string, maxBytes int) string {
	if maxBytes <= 0 || len(raw) <= maxBytes {
		return raw
	}
	cut := maxBytes - 96
	if cut < 0 {
		cut = 0
	}
	if cut > len(raw) {
		cut = len(raw)
	}
	for cut > 0 {
		for cut > 0 && !utf8.RuneStart(raw[cut]) {
			cut--
		}
		b, _ := json.Marshal(map[string]any{
			"truncated": true,
			"max_bytes": maxBytes,
			"excerpt":   raw[:cut],
		})
		if len(b) <= maxBytes {
			return string(b)
		}
		cut -= max(1, (len(b)-maxBytes)/2+1)
		if cut < 0 {
			cut = 0
		}
	}
	b, _ := json.Marshal(map[string]any{
		"truncated": true,
		"max_bytes": maxBytes,
		"excerpt":   "",
	})
	return string(b)
}

// thinkAndActStream runs one user turn through the native function-calling
// loop. There is no legacy fallback: a model or protocol failure is returned to
// the caller instead of being re-routed without tools.
func (a *Agent) thinkAndActStream(ctx context.Context, storeUserID string, userID int64, lang, text string, onEvent func(event, data string)) (string, error) {
	lock := a.flowLock(userID)
	lock.Lock()
	defer lock.Unlock()

	turnCtx := ensureSanitizedWorkspaceContext(ctx, a.store, storeUserID)
	if onEvent != nil {
		turnCtx = withProposalEventEmitter(turnCtx, onEvent)
	}
	answer, handled, err := a.runAgenticTurn(turnCtx, storeUserID, userID, lang, text, onEvent)
	if !handled {
		return "", errNoTurnAIClient
	}
	if err != nil {
		return "", errors.New(aiServiceFailureMessage(lang, err))
	}
	return answer, nil
}

// runAgenticTurn drives one user turn through a native function-calling loop:
// the LLM sees the full toolset plus recent conversation, decides which tools
// to call, receives every tool result (including errors) as observations, and
// writes the final user-facing reply itself.
//
// Once a turn client is bound the turn never falls back to the legacy routing
// stack: a first-round model or protocol failure is returned as an error and
// an empty first-round reply gets the interrupted reply, so the failure
// reaches the user (who can switch protocol or model) instead of being
// retried without tools through the legacy router. handled=false is reserved
// for a missing turn client.
func (a *Agent) runAgenticTurn(ctx context.Context, storeUserID string, userID int64, lang, text string, onEvent func(event, data string)) (string, bool, error) {
	if scan := harness.ScanCredentials(text); scan.Detected {
		return a.finishAgenticTurn(userID, lang, "credential configuration request", credentialConfigReply(lang), onEvent), true, nil
	}
	client, err := a.turnAIClient(ctx)
	if err != nil {
		return "", false, err
	}

	ctx = ensureSanitizedWorkspaceContext(ctx, a.store, storeUserID)
	ctx = withProposalEventEmitter(ctx, onEvent)

	messages := []mcp.Message{mcp.NewSystemMessage(a.buildSystemPromptForStoreUser(lang, storeUserID))}
	if wcPrompt := formatWorkspaceContextForPrompt(lang, WorkspaceContextFromContext(ctx)); wcPrompt != "" {
		messages = append(messages, mcp.NewSystemMessage(wcPrompt))
	}
	if prefs := a.buildPersistentPreferencesContext(userID); prefs != "" {
		messages = append(messages, mcp.NewSystemMessage(prefs))
	}
	if taskCtx := buildTaskStateContext(a.getTaskState(userID)); taskCtx != "" {
		messages = append(messages, mcp.NewSystemMessage(taskCtx))
	}
	messages = append(messages, a.recentHistoryMessages(userID, text)...)
	messages = append(messages, mcp.NewUserMessage(text))

	tools := agentTools()
	var executedTools []string
	turnReadCache := make(map[string]string)

	for round := 0; round < agenticMaxToolRounds; round++ {
		resp, err := client.CallWithRequestFull(&mcp.Request{
			Messages:   messages,
			Tools:      tools,
			ToolChoice: "auto",
			Ctx:        ctx,
		})
		if err != nil {
			a.logger.Warn("agentic turn LLM call failed", "error", err, "user_id", userID, "round", round)
			if len(executedTools) == 0 {
				return "", true, err
			}
			reply := agenticInterruptedReply(lang, executedTools)
			return a.finishAgenticTurn(userID, lang, text, reply, onEvent), true, nil
		}

		if len(resp.ToolCalls) == 0 {
			reply := strings.TrimSpace(resp.Content)
			if reply == "" {
				reply = agenticInterruptedReply(lang, executedTools)
			}
			return a.finishAgenticTurn(userID, lang, text, reply, onEvent), true, nil
		}

		assistantMsg := mcp.Message{
			Role:              "assistant",
			ToolCalls:         resp.ToolCalls,
			RawThinkingBlocks: resp.RawThinkingBlocks,
		}
		if resp.Content != "" {
			assistantMsg.Content = resp.Content
		}
		if resp.ReasoningContent != "" {
			assistantMsg.ReasoningContent = resp.ReasoningContent
		}
		messages = append(messages, assistantMsg)

		// Emit tool-progress events sequentially first so callbacks never race.
		for _, tc := range resp.ToolCalls {
			if onEvent != nil {
				onEvent(StreamEventTool, tc.Function.Name)
			}
			executedTools = append(executedTools, tc.Function.Name)
		}

		// Execute read-only tool calls in parallel (with per-turn dedup & bounded timeout)
		// when multiple read-only calls appear in the same round, while keeping mutating
		// tools strictly sequential and invalidating the turn cache after any mutation.
		results := make([]string, len(resp.ToolCalls))
		readOnlyCount := 0
		for _, tc := range resp.ToolCalls {
			if isReadOnlyAgentTool(tc.Function.Name) {
				readOnlyCount++
			}
		}

		if readOnlyCount == len(resp.ToolCalls) && readOnlyCount > 1 {
			var (
				wg       sync.WaitGroup
				cacheMu  sync.Mutex
				inflight = make(map[string]chan struct{})
			)
			for i, tc := range resp.ToolCalls {
				key := canonicalAgentToolKey(tc.Function.Name, tc.Function.Arguments)
				cacheMu.Lock()
				if cached, ok := turnReadCache[key]; ok {
					cacheMu.Unlock()
					results[i] = cached
					continue
				}
				if waitCh, pending := inflight[key]; pending {
					cacheMu.Unlock()
					wg.Add(1)
					go func(idx int, k string, ch chan struct{}) {
						defer wg.Done()
						<-ch
						cacheMu.Lock()
						results[idx] = turnReadCache[k]
						cacheMu.Unlock()
					}(i, key, waitCh)
					continue
				}
				doneCh := make(chan struct{})
				inflight[key] = doneCh
				cacheMu.Unlock()

				wg.Add(1)
				go func(idx int, call mcp.ToolCall, k string, ch chan struct{}) {
					defer wg.Done()
					defer close(ch)
					res := a.runBoundedReadOnlyTool(ctx, storeUserID, userID, lang, call)
					cacheMu.Lock()
					turnReadCache[k] = res
					cacheMu.Unlock()
					results[idx] = res
				}(i, tc, key, doneCh)
			}
			wg.Wait()
		} else {
			for i, tc := range resp.ToolCalls {
				if isReadOnlyAgentTool(tc.Function.Name) {
					key := canonicalAgentToolKey(tc.Function.Name, tc.Function.Arguments)
					if cached, ok := turnReadCache[key]; ok {
						results[i] = cached
						continue
					}
					res := a.runBoundedReadOnlyTool(ctx, storeUserID, userID, lang, tc)
					turnReadCache[key] = res
					results[i] = res
				} else {
					res := capAgentToolResult(a.handleToolCall(ctx, storeUserID, userID, lang, tc), agenticMaxToolBytes)
					results[i] = res
					// Clear read-only cache after any mutating tool so subsequent reads see fresh state.
					clear(turnReadCache)
				}
			}
		}

		for i, tc := range resp.ToolCalls {
			messages = append(messages, mcp.Message{
				Role:       "tool",
				Content:    results[i],
				ToolCallID: tc.ID,
			})
		}
	}

	// Round budget exhausted: ask the LLM to wrap up with what it has, without
	// offering further tools.
	messages = append(messages, mcp.NewSystemMessage(agenticWrapUpInstruction(lang)))
	final, err := client.CallWithRequest(&mcp.Request{Messages: messages, Ctx: ctx})
	if err != nil || strings.TrimSpace(final) == "" {
		if err != nil {
			a.logger.Warn("agentic wrap-up call failed", "error", err, "user_id", userID)
		}
		final = agenticInterruptedReply(lang, executedTools)
	}
	return a.finishAgenticTurn(userID, lang, text, final, onEvent), true, nil
}

// credentialConfigReply redirects a credential-bearing message to the
// protected exchange configuration entry without echoing the value.
func credentialConfigReply(lang string) string {
	if lang == "zh" {
		return "消息中包含交易所 API Key、Secret 或 Passphrase。请到「交易所配置」页面通过受保护的表单填写，不要在对话中发送。"
	}
	return "Your message contains an exchange API key, secret, or passphrase. Use the protected Exchange configuration page instead of sending it in chat."
}

func (a *Agent) runBoundedReadOnlyTool(ctx context.Context, storeUserID string, userID int64, lang string, tc mcp.ToolCall) string {
	toolCtx, cancel := context.WithTimeout(ctx, agenticPerToolTimeout)
	defer cancel()
	if err := toolCtx.Err(); err != nil {
		return marshalToolError("tool timed out: " + err.Error())
	}
	resCh := make(chan string, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				a.log().Error("read-only tool panicked", "tool", tc.Function.Name, "panic", r)
				resCh <- marshalToolError(fmt.Sprintf("tool internal error: %v", r))
			}
		}()
		resCh <- a.handleToolCall(toolCtx, storeUserID, userID, lang, tc)
	}()
	select {
	case res := <-resCh:
		return capAgentToolResult(res, agenticMaxToolBytes)
	case <-toolCtx.Done():
		return marshalToolError("tool timed out: " + toolCtx.Err().Error())
	}
}

// finishAgenticTurn applies final-reply guards, records the turn in history,
// and streams the reply.
func (a *Agent) finishAgenticTurn(userID int64, lang, text, reply string, onEvent func(event, data string)) string {
	if guarded, blocked := guardUnsupportedAsyncPromise(lang, reply); blocked {
		reply = guarded
	}
	if a.history != nil {
		a.history.Add(userID, "user", text)
		a.history.Add(userID, "assistant", reply)
	}
	if onEvent != nil && reply != "" {
		onEvent(StreamEventDelta, reply)
	}
	return reply
}

// recentHistoryMessages replays recent conversation turns as real chat
// messages so the LLM has multi-turn context, dropping a trailing duplicate of
// the current user text if the caller already recorded it.
func (a *Agent) recentHistoryMessages(userID int64, currentText string) []mcp.Message {
	if a.history == nil {
		return nil
	}
	msgs := a.history.Get(userID)
	if n := len(msgs); n > 0 && msgs[n-1].Role == "user" &&
		strings.TrimSpace(msgs[n-1].Content) == strings.TrimSpace(currentText) {
		msgs = msgs[:n-1]
	}
	if len(msgs) > agenticHistoryMessages {
		msgs = msgs[len(msgs)-agenticHistoryMessages:]
	}
	out := make([]mcp.Message, 0, len(msgs))
	for _, m := range msgs {
		content := strings.TrimSpace(m.Content)
		if content == "" {
			continue
		}
		switch m.Role {
		case "user":
			out = append(out, mcp.NewUserMessage(content))
		case "assistant":
			out = append(out, mcp.Message{Role: "assistant", Content: content})
		}
	}
	return out
}

// agenticInterruptedReply tells the user exactly which tools already ran when
// a turn cannot produce an LLM-written reply, so work is never silently lost.
func agenticInterruptedReply(lang string, executedTools []string) string {
	tools := strings.Join(executedTools, ", ")
	if lang == "zh" {
		if tools == "" {
			return "刚才处理你的请求时 AI 服务中断了，已执行的操作没有丢失。请再说一次你想做什么，我接着处理。"
		}
		return fmt.Sprintf("处理过程中 AI 服务中断了。已执行的操作：%s。这些结果已生效，你可以让我继续下一步或查询当前状态。", tools)
	}
	if tools == "" {
		return "The AI service was interrupted while handling your request. Nothing was lost — please tell me again what you'd like to do."
	}
	return fmt.Sprintf("The AI service was interrupted mid-task. Tools already executed: %s. Those results took effect — ask me to continue or check the current state.", tools)
}

// agenticWrapUpInstruction is appended when the tool-round budget is spent.
func agenticWrapUpInstruction(lang string) string {
	if lang == "zh" {
		return "工具调用轮次已达上限。请基于以上已获得的全部结果，直接给用户一个完整的中文总结回复：说明已完成什么、未完成什么、建议的下一步。不要再请求调用工具。"
	}
	return "Tool-call round limit reached. Using everything gathered above, write the final reply for the user now: what was completed, what was not, and the suggested next step. Do not request more tool calls."
}

// guardUnsupportedAsyncPromise replaces a claim of background work with the
// truth: this assistant has no background task, so work happens in the turn.
func guardUnsupportedAsyncPromise(lang, reply string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(reply))
	if lower == "" {
		return "", false
	}
	promiseSignals := []string{
		"请稍等", "稍等片刻", "再稍等", "马上", "稍后", "立刻告诉", "数据一出来", "一两分钟",
		"还在进行", "正在进行", "正在为", "正在帮", "一直在帮", "诊断中", "分析中",
		"please wait", "give me a moment", "still running", "i'll let you know", "i will let you know",
	}
	taskSignals := []string{
		"诊断", "分析", "历史交易", "历史表现", "亏损原因", "创建", "修改", "删除", "启动", "停止",
		"diagnos", "analyz", "history", "performance", "loss", "create", "update", "delete", "start", "stop",
	}
	if !containsAnySubstring(lower, promiseSignals) || !containsAnySubstring(lower, taskSignals) {
		return reply, false
	}
	if lang == "zh" {
		return "我需要纠正一下：我没有后台异步任务在运行，也不会自动推送后续结果。诊断/创建/修改/启动这类任务必须在当前回复里实际执行并给出真实结果；如果还不能执行，我应该直接说明缺少哪个对象、时间范围或数据。", true
	}
	return "I need to correct that: there is no background task running, and I will not automatically push a later result. Diagnosis/create/update/start tasks must actually execute and return a real result in the current response; if execution is not possible, I should state which target, range, or data is missing.", true
}

func containsAnySubstring(lower string, signals []string) bool {
	for _, signal := range signals {
		if strings.Contains(lower, signal) {
			return true
		}
	}
	return false
}
