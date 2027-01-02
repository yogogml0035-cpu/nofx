package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"nofx/mcp"
)

// maxToolResultBytes is the tool-result cap the assistant loop already keeps.
const maxToolResultBytes = 12288

// TaskRunConfig supplies the prompt and tools for one accepted task. The
// Harness kernel is prompt-agnostic: the role that owns the prompt builds the
// messages and this loop only adds durable stream events, tool grants and the
// terminal state.
type TaskRunConfig struct {
	Messages   []mcp.Message
	Tools      []mcp.Tool
	ToolChoice string
	Lang       string
	// DisableBudgetWrapUp keeps a channel's strict budget-exhaustion failure
	// contract (Telegram caps total model calls at maxIterations=10 and must not
	// make an extra wrap-up model call).
	DisableBudgetWrapUp bool
}

// RunTask drives one accepted task to exactly one terminal state and appends
// the durable event stream the backend replays. Every model step goes through
// RunStep, so the dispatch marker, budget binding and retry re-check stay the
// authority; this loop never calls the model outside them.
func (s *Service) RunTask(ctx context.Context, taskID string, attempt int, cfg TaskRunConfig) error {
	task, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if task.Attempt != attempt {
		return ErrStepConflict
	}
	if !s.roleAllowed(task.Role) {
		return ErrUnauthorizedRole
	}
	if task.Cleared {
		return s.finishRun(ctx, task, TaskCleared, "cleared", nil)
	}
	if task.closed() {
		return nil
	}
	if task.CancelRequested {
		return s.finishRun(ctx, task, TaskCancelled, "cancelled", nil)
	}
	if !task.Deadline.After(s.now().UTC()) {
		return s.finishRun(ctx, task, TaskInterrupted, "deadline_exceeded", nil)
	}
	caller, err := s.callerFor(ctx, task)
	if err != nil {
		return s.finishRun(ctx, task, TaskFailed, redactReason(err), nil)
	}
	_, streams := caller.(EventModelCaller)

	emitter := newStreamEmitter(s.store, taskID, attempt, context.WithoutCancel(ctx))
	messages := append([]mcp.Message(nil), cfg.Messages...)
	strictToolErrors := task.Role == RoleTrader || task.Role == RoleGrid
	var toolReadCache *ToolResultCache
	if strictToolErrors || task.Role == RoleAssistant {
		toolReadCache = NewToolResultCache()
	}
	for stepNo := 1; ; stepNo++ {
		latest, err := s.store.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		if latest.Cleared {
			emitter.DropConclusion()
			return s.finishRun(ctx, latest, TaskCleared, "cleared", nil)
		}
		if latest.CancelRequested {
			emitter.DropConclusion()
			return s.finishRun(ctx, latest, TaskCancelled, "cancelled", nil)
		}
		if latest.closed() {
			emitter.DropConclusion()
			return nil
		}

		kind := StepNonStream
		if streams {
			kind = StepStream
		}
		// A resumed task replays an already committed step from its durable
		// row. Do not append a second step_started event for that proof.
		if _, err := s.store.GetStep(context.WithoutCancel(ctx), taskID, attempt, stepNo); err != nil {
			if !errors.Is(err, ErrStepNotFound) {
				return err
			}
			if err := s.appendRunEvent(ctx, taskID, attempt, EventStepStarted, map[string]any{
				"step_no": stepNo, "kind": string(kind),
			}); err != nil {
				return err
			}
		}
		stepReq := StepRequest{
			TaskID: taskID, Attempt: attempt, StepNo: stepNo, Kind: kind,
			Request: &mcp.Request{Messages: messages, Tools: cfg.Tools, ToolChoice: cfg.ToolChoice, Ctx: ctx},
		}
		if kind == StepStream {
			stepReq.OnEvent = emitter.observe
		}
		result, err := s.RunStep(ctx, stepReq)
		if err != nil {
			emitter.DropConclusion()
			reloaded, settled, ferr := s.settleAfterStep(ctx, taskID)
			if ferr != nil || settled {
				return ferr
			}
			var budgetErr *BudgetError
			if reloaded.Role == RoleAssistant && !cfg.DisableBudgetWrapUp && errors.As(err, &budgetErr) && budgetErr.Reason != "wall_timeout" {
				return s.runAssistantWrapUp(ctx, taskID, attempt, stepNo, messages, cfg, false)
			}
			state, reason := terminalForStepError(err)
			if errors.Is(err, ErrActionNotExecutable) {
				state, reason = fencedTerminal(ctx, s, reloaded)
			}
			return s.finishRun(ctx, reloaded, state, reason, nil)
		}
		if err := emitter.Err(); err != nil {
			emitter.DropConclusion()
			reloaded, settled, ferr := s.settleAfterStep(ctx, taskID)
			if ferr != nil || settled {
				return ferr
			}
			return s.finishRun(ctx, reloaded, TaskFailed, redactReason(err), nil)
		}
		resp := result.Response
		if resp == nil {
			resp = &mcp.LLMResponse{}
		}
		if !result.Replay {
			if err := s.emitUsage(ctx, taskID, attempt, resp); err != nil {
				return err
			}
		}
		// The model step can outlive a cancel or the deadline. Reload the task
		// before committing any local verdict, so the fence outranks a cut
		// stream, a truncation and a plain success alike.
		latest, settled, err := s.settleAfterStep(ctx, taskID)
		if err != nil {
			return err
		}
		if settled {
			emitter.DropConclusion()
			return nil
		}
		if kind == StepStream && !resp.StreamTerminal {
			// Complete arguments without a protocol terminal execute nothing.
			emitter.DropConclusion()
			return s.finishRun(ctx, latest, TaskInterrupted, "stream_incomplete", nil)
		}
		if truncatedResponse(resp) {
			if err := emitter.FinishText(); err != nil {
				return err
			}
			emitter.DropConclusion()
			return s.finishRun(ctx, latest, TaskFailed, "truncated:"+resp.FinishReason, nil)
		}
		if len(resp.ToolCalls) == 0 {
			var before []Event
			if !result.Replay {
				if !emitter.sawText && resp.Content != "" {
					// A non-streaming step, or a stream whose text only arrived in
					// the terminal event, still owes the subscriber its final result.
					if err := emitter.Observe(mcp.StreamEvent{Type: mcp.StreamTextDelta, Text: resp.Content}); err != nil {
						return err
					}
				}
				if err := emitter.FinishText(); err != nil {
					return err
				}
				if conclusion := emitter.conclusionDelta(); conclusion.Type != "" {
					before = append(before, conclusion)
				}
			}
			return s.finishRunResult(ctx, latest, TaskCompleted, "", resp.Content, before)
		}

		messages = append(messages, mcp.Message{
			Role: "assistant", Content: resp.Content, ReasoningContent: resp.ReasoningContent,
			RawThinkingBlocks: resp.RawThinkingBlocks, ToolCalls: resp.ToolCalls,
		})
		for idx, call := range resp.ToolCalls {
			var toolResult ToolResult
			fromCache := false
			cacheKey := CanonicalToolKey(call.Function.Name, call.Function.Arguments)
			readOnly := harnessToolReadOnly(call.Function.Name)
			if toolReadCache != nil && readOnly {
				if cached, ok := toolReadCache.Get(cacheKey); ok {
					toolResult = ToolResult{CallID: call.ID, OK: true, Payload: json.RawMessage(cached)}
					fromCache = true
				}
			}
			if !fromCache {
				var err error
				toolResult, _, err = s.ExecuteTool(ctx, ToolRequest{
					TaskID: taskID, Attempt: attempt, CallID: call.ID,
					Name: call.Function.Name, Params: json.RawMessage(call.Function.Arguments),
				})
				if err != nil {
					emitter.DropConclusion()
					reloaded, settled, ferr := s.settleAfterStep(ctx, taskID)
					if ferr != nil {
						return ferr
					}
					if settled {
						return nil
					}
					if task.Role == RoleAssistant && !cfg.DisableBudgetWrapUp && errors.Is(err, ErrBudgetExhausted) {
						// Budget check runs before any tool grant, so calls[idx:] were
						// not executed and have no tool message yet; calls[:idx] already
						// have theirs. Append placeholder messages only to the model
						// context (never fake durable tool_result events).
						updated := make([]mcp.Message, len(messages), len(messages)+len(resp.ToolCalls)-idx)
						copy(updated, messages)
						for _, skipped := range resp.ToolCalls[idx:] {
							updated = append(updated, mcp.Message{
								Role: "tool", ToolCallID: skipped.ID,
								Content: `{"ok":false,"skipped":true,"error":"tool budget exhausted; tool not executed"}`,
							})
						}
						return s.runAssistantWrapUp(ctx, taskID, attempt, stepNo, updated, cfg, true)
					}
					state, reason := terminalForToolError(err)
					if errors.Is(err, ErrActionNotExecutable) {
						state, reason = fencedTerminal(ctx, s, latest)
					}
					return s.finishRun(ctx, reloaded, state, reason, nil)
				}
				if toolReadCache != nil {
					if !readOnly {
						toolReadCache.Clear()
					} else if toolResult.OK && toolResult.Error == "" {
						toolReadCache.Put(cacheKey, string(toolResult.Payload))
					}
				}
			}
			payload := string(toolResult.Payload)
			if payload == "" && toolResult.Error != "" {
				payload = toolResult.Error
			}
			messages = append(messages, mcp.Message{
				Role: "tool", ToolCallID: call.ID, Content: capToolResult(payload, maxToolResultBytes),
			})
			if strictToolErrors && (!toolResult.OK || toolResult.Error != "") {
				emitter.DropConclusion()
				return s.finishRun(ctx, latest, TaskFailed, "tool_error", nil)
			}
		}
	}
}

func (s *Service) assistantCanWrapUp(task Task, now time.Time) bool {
	if task.Role != RoleAssistant {
		return false
	}
	now = now.UTC()
	if !task.Deadline.After(now) {
		return false
	}
	if task.Budget.WallTimeout > 0 && !now.Before(task.CreatedAt.Add(task.Budget.WallTimeout)) {
		return false
	}
	return true
}

func assistantWrapUpPrompt(lang string) string {
	if lang == "en" {
		return "The tool or budget limit for this turn has been reached and unexecuted tools took no effect. Do not call any more tools. Using only the tool results and real proposal states above, write a concise, complete final answer to the user now: what happened, why, and the suggested next step. Do not claim unverified success."
	}
	return "本轮工具或预算已达上限，未执行的工具调用均未生效，现在必须停止调用任何工具。请基于以上已经获得的全部工具结果和本会话确认卡真实状态，直接给用户一段简洁完整的中文总结：发生了什么、原因是什么、建议的下一步。不要输出未经证据支持的成功结论。"
}

func assistantWrapUpFallbackText(lang string, toolsUsed int) string {
	if lang == "en" {
		return fmt.Sprintf("Completed %d backend tool call(s) and stopped at the turn budget limit (unexecuted tool calls took no effect). Automatic final summarization was unavailable just now; please review the tool evidence above or ask a narrower follow-up. Confirmation cards show their own persisted status.", toolsUsed)
	}
	return fmt.Sprintf("已执行 %d 次后端工具调用并到达本轮预算上限（未执行的后续工具调用均未生效）。自动整理最终结论时模型服务暂不可用，请查看上方已完成的取证结果，或把问题缩小后继续追问；确认卡与操作结果以页面真实状态为准。", toolsUsed)
}

func (s *Service) runAssistantWrapUp(ctx context.Context, taskID string, attempt, baseStepNo int, messages []mcp.Message, cfg TaskRunConfig, modelStepCompleted bool) error {
	lang := cfg.Lang
	if lang != "en" {
		lang = "zh"
	}
	wrapStepNo := baseStepNo
	if modelStepCompleted {
		wrapStepNo = baseStepNo + 1
	}

	commitFallback := func() error {
		latest, settled, ferr := s.settleAfterStep(ctx, taskID)
		if ferr != nil || settled {
			return ferr
		}
		text := assistantWrapUpFallbackText(lang, latest.ToolsUsed)
		before := []Event{{
			TaskID: taskID, Attempt: attempt, Type: "delta",
			Payload: mustJSON(map[string]any{"text": text}),
		}}
		return s.finishRunResult(ctx, latest, TaskCompleted, "", text, before)
	}

	// 1. Pre-flight fence and wall-time checks before spending any model call.
	latest, settled, ferr := s.settleAfterStep(ctx, taskID)
	if ferr != nil || settled {
		return ferr
	}

	wrapMessages := append(append([]mcp.Message(nil), messages...), mcp.NewSystemMessage(assistantWrapUpPrompt(lang)))
	wrapReq := &mcp.Request{Messages: wrapMessages, Tools: nil, ToolChoice: ""}
	wantDigest := hashRequest(wrapReq)

	existing, getErr := s.store.GetStep(context.WithoutCancel(ctx), taskID, attempt, wrapStepNo)
	stepMissing := errors.Is(getErr, ErrStepNotFound)
	if getErr != nil && !stepMissing {
		return getErr
	}
	if !stepMissing {
		if existing.State == StepCompleted && existing.Result != nil && existing.RequestDigest == wantDigest {
			// Proven exact wrap-up request already completed: reuse it at zero
			// upstream cost (fences re-checked in commitAssistantWrapUpResponse).
			return s.commitAssistantWrapUpResponse(ctx, taskID, attempt, existing.Result, lang)
		}
		if existing.State == StepFailed && existing.NotAccepted && existing.RequestDigest == wantDigest {
			// Proven never accepted by upstream: safe to deliver local fallback.
			return commitFallback()
		}
		// StepDispatching/Unknown/Retrying or unproven failed/digest mismatch:
		// upstream acceptance is unknown; never disguise as completed.
		latest, settled, ferr := s.settleAfterStep(ctx, taskID)
		if ferr != nil || settled {
			return ferr
		}
		return s.finishRun(ctx, latest, TaskInterrupted, "acceptance_unknown", nil)
	}

	if !s.assistantCanWrapUp(latest, s.now().UTC()) {
		return s.finishRun(ctx, latest, TaskFailed, "budget_exhausted:wall_timeout", nil)
	}
	if modelStepCompleted {
		if err := s.appendRunEvent(ctx, taskID, attempt, EventStepStarted, map[string]any{
			"step_no": wrapStepNo, "kind": string(StepNonStream),
		}); err != nil {
			return err
		}
	}

	now := s.now().UTC()
	endAt := latest.Deadline
	if latest.Budget.WallTimeout > 0 {
		if wallEnd := latest.CreatedAt.Add(latest.Budget.WallTimeout); wallEnd.Before(endAt) {
			endAt = wallEnd
		}
	}
	timeout := 60 * time.Second
	if until := endAt.Sub(now); until < timeout {
		timeout = until
	}
	if timeout <= 0 {
		return s.finishRun(ctx, latest, TaskFailed, "budget_exhausted:wall_timeout", nil)
	}

	wrapCtx, cancel := context.WithTimeout(ctx, timeout)
	wrapReq.Ctx = wrapCtx
	result, runErr := s.RunStep(wrapCtx, StepRequest{
		TaskID: taskID, Attempt: attempt, StepNo: wrapStepNo, Kind: StepNonStream,
		skipModelBudget: true,
		Request:         wrapReq,
	})
	cancel()

	// 2. Fences outrank every local verdict, including safety errors below.
	latest, settled, ferr = s.settleAfterStep(ctx, taskID)
	if ferr != nil || settled {
		return ferr
	}

	if runErr != nil {
		var credErr *CredentialDetectedError
		switch {
		case errors.As(runErr, &credErr):
			return s.finishRun(ctx, latest, TaskFailed, "credential_detected", nil)
		case errors.Is(runErr, ErrAcceptanceUnknown):
			return s.finishRun(ctx, latest, TaskInterrupted, "acceptance_unknown", nil)
		case errors.Is(runErr, ErrActionNotExecutable):
			state, reason := fencedTerminal(ctx, s, latest)
			return s.finishRun(ctx, latest, state, reason, nil)
		default:
			return commitFallback()
		}
	}

	resp := result.Response
	if !result.Replay && resp != nil {
		if err := s.emitUsage(ctx, taskID, attempt, resp); err != nil {
			return err
		}
	}
	return s.commitAssistantWrapUpResponse(ctx, taskID, attempt, resp, lang)
}

func (s *Service) commitAssistantWrapUpResponse(ctx context.Context, taskID string, attempt int, resp *mcp.LLMResponse, lang string) error {
	latest, settled, ferr := s.settleAfterStep(ctx, taskID)
	if ferr != nil || settled {
		return ferr
	}
	content := ""
	if resp != nil && !truncatedResponse(resp) && strings.TrimSpace(resp.Content) != "" && len(resp.ToolCalls) == 0 {
		content = resp.Content
	}
	if content == "" {
		content = assistantWrapUpFallbackText(lang, latest.ToolsUsed)
	}
	before := []Event{{
		TaskID: taskID, Attempt: attempt, Type: "delta",
		Payload: mustJSON(map[string]any{"text": content}),
	}}
	return s.finishRunResult(ctx, latest, TaskCompleted, "", content, before)
}

// finishRun commits exactly one terminal state. A completed task releases its
// held conclusion only in the same transaction as the terminal event; every
// other outcome drops it. Cleared tasks commit locally only: 09's backend
// rejects events for a cleared session and owns that state itself.
func (s *Service) finishRun(ctx context.Context, task Task, state TaskStatus, reason string, before []Event) error {
	return s.finishRunResult(ctx, task, state, reason, "", before)
}

// finishRunResult is finishRun with the completed model content. The content
// rides on the terminal event, so it is delivered exactly once with the
// outcome even when the backend reads the task after a lost response.
func (s *Service) finishRunResult(ctx context.Context, task Task, state TaskStatus, reason, result string, before []Event) error {
	bookkeeping := context.WithoutCancel(ctx)
	if state == TaskCleared {
		_, err := s.store.CommitTerminal(bookkeeping, task.ID, task.Attempt, TaskCleared)
		return err
	}
	_, err := s.CommitTerminalResult(bookkeeping, task.ID, task.Attempt, state, reason, result, before...)
	return err
}

// fenceAfterStep reports the fence that closed while a model step was running.
// It is checked again after the step so a late tail cannot commit a local
// success after the user cancelled or the deadline passed.
func (s *Service) fenceAfterStep(task Task) (TaskStatus, string, bool) {
	switch {
	case task.Cleared:
		return TaskCleared, "cleared", true
	case task.CancelRequested:
		return TaskCancelled, "cancelled", true
	case !task.Deadline.After(s.now().UTC()):
		return TaskInterrupted, "deadline_exceeded", true
	default:
		return "", "", false
	}
}

// settleAfterStep applies the fence that may have closed while a model step ran:
// a task another runner already closed, or a cancel, clear or deadline that
// landed meanwhile. It reloads without the caller's cancel, so a step that
// failed on a cancelled caller still gets its verdict. settled reports that the
// terminal is accounted for and the caller must not commit a local verdict.
func (s *Service) settleAfterStep(ctx context.Context, taskID string) (Task, bool, error) {
	latest, err := s.store.GetTask(context.WithoutCancel(ctx), taskID)
	if err != nil {
		return Task{}, false, err
	}
	// Only a committed terminal is settled. A failed step marks the status
	// terminal before RunTask sees its error; the terminal state and event
	// are still owed, so that status alone cannot settle the task.
	if latest.TerminalState != "" && !latest.Cleared {
		return latest, true, nil
	}
	if state, reason, fenced := s.fenceAfterStep(latest); fenced {
		return latest, true, s.finishRun(ctx, latest, state, reason, nil)
	}
	return latest, false, nil
}

// conclusionDelta is the held write conclusion. It is appended only by the
// completed branch, together with the terminal event.
func (e *streamEmitter) conclusionDelta() Event {
	text := e.ReleaseConclusion()
	if text == "" {
		return Event{}
	}
	return Event{
		TaskID: e.taskID, Attempt: e.attempt, Type: "delta",
		Payload: mustJSON(map[string]any{"text": text}),
	}
}

func (s *Service) emitUsage(ctx context.Context, taskID string, attempt int, resp *mcp.LLMResponse) error {
	if resp == nil || resp.Usage == nil || !resp.Usage.Present {
		return nil
	}
	return s.appendRunEvent(context.WithoutCancel(ctx), taskID, attempt, "usage", map[string]any{
		"prompt_tokens": resp.Usage.PromptTokens, "completion_tokens": resp.Usage.CompletionTokens,
		"total_tokens": resp.Usage.TotalTokens, "request_id": resp.RequestID,
		"finish_reason": resp.FinishReason, "truncated": truncatedResponse(resp),
	})
}

func (s *Service) appendRunEvent(ctx context.Context, taskID string, attempt int, eventType string, payload map[string]any) error {
	_, err := s.store.AppendEvent(context.WithoutCancel(ctx), Event{
		TaskID: taskID, Attempt: attempt, Type: eventType, Payload: mustJSON(payload),
	})
	return err
}

// fencedTerminal reloads the task after ErrActionNotExecutable so the terminal
// state names the fence that actually closed it.
func fencedTerminal(ctx context.Context, s *Service, task Task) (TaskStatus, string) {
	latest, err := s.store.GetTask(context.WithoutCancel(ctx), task.ID)
	if err != nil {
		return TaskInterrupted, "not_executable"
	}
	switch {
	case latest.Cleared:
		return TaskCleared, "cleared"
	case latest.CancelRequested:
		return TaskCancelled, "cancelled"
	case !latest.Deadline.After(s.now().UTC()):
		return TaskInterrupted, "deadline_exceeded"
	default:
		return TaskInterrupted, "not_executable"
	}
}

func terminalForStepError(err error) (TaskStatus, string) {
	var budgetErr *BudgetError
	var credErr *CredentialDetectedError
	switch {
	case errors.As(err, &budgetErr):
		return TaskFailed, "budget_exhausted:" + budgetErr.Reason
	case errors.As(err, &credErr):
		return TaskFailed, "credential_detected"
	case errors.Is(err, ErrAcceptanceUnknown):
		return TaskInterrupted, "acceptance_unknown"
	default:
		return TaskFailed, redactReason(err)
	}
}

func terminalForToolError(err error) (TaskStatus, string) {
	var credErr *CredentialDetectedError
	switch {
	case errors.As(err, &credErr):
		return TaskFailed, "credential_detected"
	case errors.Is(err, ErrAcceptanceUnknown):
		return TaskInterrupted, "acceptance_unknown"
	case errors.Is(err, ErrBudgetExhausted):
		return TaskFailed, "budget_exhausted"
	default:
		return TaskFailed, redactReason(err)
	}
}

func redactReason(err error) string {
	if err == nil {
		return ""
	}
	if scan := ScanCredentials(err.Error()); scan.Detected {
		return credentialDetectedMarker
	}
	if code, ok := safeModelErrorCode(err); ok {
		return code
	}
	return err.Error()
}

func truncatedResponse(resp *mcp.LLMResponse) bool {
	if resp == nil {
		return false
	}
	switch strings.ToLower(resp.FinishReason) {
	case "length", "max_tokens", "max_output_tokens":
		return true
	default:
		return false
	}
}

// capToolResult keeps the tool-result byte cap the assistant loop already
// applies, without cutting a rune in half.
func capToolResult(raw string, maxBytes int) string {
	if maxBytes <= 0 || len(raw) <= maxBytes {
		return raw
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(raw[cut]) {
		cut--
	}
	return raw[:cut] + "…[truncated]"
}

func harnessToolReadOnly(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "api_request" {
		return true
	}
	for _, prefix := range []string{"get_", "read_", "list_", "search_", "query_", "simulate_", "analyze_"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}
