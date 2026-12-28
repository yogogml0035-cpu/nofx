package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// responsesEnvelope is the part of the OpenAI Responses API body the client
// reads. The API is used statelessly (store: false), so every call carries the
// whole conversation and the body is the only source of truth for the reply.
type responsesEnvelope struct {
	ID                string                     `json:"id"`
	Status            string                     `json:"status"`
	IncompleteDetails *responsesIncompleteDetail `json:"incomplete_details"`
	Error             *responsesError            `json:"error"`
	Output            []responsesOutputItem      `json:"output"`
	Usage             *responsesUsage            `json:"usage"`
}

type responsesIncompleteDetail struct {
	Reason string `json:"reason"`
}

type responsesError struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// text renders the upstream error with its code when present, so a 400 from a
// gateway that rejects an effort level reaches the caller verbatim.
func (e *responsesError) text() string {
	if e == nil {
		return "unknown upstream error"
	}
	switch {
	case e.Message != "" && e.Code != "":
		return e.Code + ": " + e.Message
	case e.Message != "":
		return e.Message
	case e.Code != "":
		return e.Code
	case e.Type != "":
		return e.Type
	default:
		return "unknown upstream error"
	}
}

type responsesOutputItem struct {
	Type      string             `json:"type"`
	ID        string             `json:"id"`
	Role      string             `json:"role"`
	CallID    string             `json:"call_id"`
	Name      string             `json:"name"`
	Arguments string             `json:"arguments"`
	Content   []responsesContent `json:"content"`
}

type responsesContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type responsesUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
	// Cached prompt tokens and hidden reasoning tokens live in separate
	// detail objects; both are part of the audit contract.
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

// responsesTextItem maps one conversation message to the Responses content
// part shape. Assistant history is echoed as output_text, user history as
// input_text.
func responsesTextItem(role, text string) map[string]any {
	partType := "input_text"
	if role == "assistant" {
		partType = "output_text"
	}
	return map[string]any{
		"role": role,
		"content": []any{map[string]any{
			"type": partType,
			"text": text,
		}},
	}
}

// responsesInstructions merges every system message, in order, into the single
// instructions field the Responses API accepts.
func responsesInstructions(messages []Message) string {
	var parts []string
	for _, msg := range messages {
		if msg.Role == "system" && strings.TrimSpace(msg.Content) != "" {
			parts = append(parts, msg.Content)
		}
	}
	return strings.Join(parts, "\n\n")
}

// responsesBodyFromSimpleMessages builds the body for the CallWithMessages
// path. The caller already applied the context guard, so the system prompt and
// the surviving user turn are mapped as-is.
func (client *Client) responsesBodyFromSimpleMessages(messages []map[string]string) map[string]any {
	var instructions []string
	input := make([]any, 0, len(messages))
	for _, msg := range messages {
		switch msg["role"] {
		case "system":
			instructions = append(instructions, msg["content"])
		default:
			input = append(input, responsesTextItem("user", msg["content"]))
		}
	}
	body := map[string]any{
		"model":             client.Model,
		"store":             false,
		"input":             input,
		"max_output_tokens": client.MaxTokens,
	}
	if len(instructions) > 0 {
		body["instructions"] = strings.Join(instructions, "\n\n")
	}
	if effort := NormalizeReasoningEffort(client.Cfg.ReasoningEffort); effort != "" {
		body["reasoning"] = map[string]any{"effort": effort}
	}
	return body
}

// responsesInput maps the conversation onto ordered input items. Assistant
// tool calls become one function_call item each and tool results become
// function_call_output items, so multi-turn tool use stays stateless.
func responsesInput(messages []Message) []any {
	input := make([]any, 0, len(messages))
	for _, msg := range messages {
		switch msg.Role {
		case "system":
			continue
		case "user":
			input = append(input, responsesTextItem("user", msg.Content))
		case "assistant":
			if msg.Content != "" {
				input = append(input, responsesTextItem("assistant", msg.Content))
			}
			for _, call := range msg.ToolCalls {
				arguments := call.Function.Arguments
				if strings.TrimSpace(arguments) == "" {
					arguments = "{}"
				}
				input = append(input, map[string]any{
					"type":      "function_call",
					"call_id":   call.ID,
					"name":      call.Function.Name,
					"arguments": arguments,
				})
			}
		case "tool":
			input = append(input, map[string]any{
				"type":    "function_call_output",
				"call_id": msg.ToolCallID,
				"output":  msg.Content,
			})
		}
	}
	return input
}

// validateResponsesRequest rejects conversation shapes the Responses API cannot
// represent before any bytes reach the wire.
func validateResponsesRequest(req *Request) error {
	if req == nil {
		return fmt.Errorf("request is required")
	}
	switch req.ToolChoice {
	case "", "auto", "none", "required":
	default:
		return fmt.Errorf("unsupported tool_choice %q for openai_responses: only \"auto\", \"none\" or \"required\" are supported; function-specific objects are out of scope",
			req.ToolChoice)
	}

	seenCalls := make(map[string]bool)
	for i, msg := range req.Messages {
		switch msg.Role {
		case "system", "user":
		case "assistant":
			for _, call := range msg.ToolCalls {
				if args := strings.TrimSpace(call.Function.Arguments); args != "" && !json.Valid([]byte(args)) {
					return fmt.Errorf("message %d: function_call %q arguments are not valid JSON: %q",
						i, call.ID, call.Function.Arguments)
				}
				seenCalls[call.ID] = true
			}
		case "tool":
			if msg.ToolCallID == "" {
				return fmt.Errorf("message %d: function_call_output is missing call_id", i)
			}
			if !seenCalls[msg.ToolCallID] {
				return fmt.Errorf("message %d: function_call_output %q has no matching function_call earlier in the input",
					i, msg.ToolCallID)
			}
		default:
			return fmt.Errorf("message %d: role %q is not supported by openai_responses", i, msg.Role)
		}
	}
	return nil
}

// responsesRequestBody builds the stateless wire body. The protocol is chosen
// by the caller; this function never inspects the provider name.
func (client *Client) responsesRequestBody(req *Request) (map[string]any, error) {
	if err := validateResponsesRequest(req); err != nil {
		return nil, err
	}
	body := map[string]any{
		"model":             req.Model,
		"store":             false,
		"input":             responsesInput(req.Messages),
		"max_output_tokens": client.requestOutputBudget(req),
	}
	if instructions := responsesInstructions(req.Messages); instructions != "" {
		body["instructions"] = instructions
	}
	if effort := NormalizeReasoningEffort(client.Cfg.ReasoningEffort); effort != "" {
		body["reasoning"] = map[string]any{"effort": effort}
	}
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, tool := range req.Tools {
			flat := map[string]any{"type": "function", "name": tool.Function.Name}
			if tool.Function.Description != "" {
				flat["description"] = tool.Function.Description
			}
			if len(tool.Function.Parameters) > 0 {
				flat["parameters"] = tool.Function.Parameters
			}
			tools = append(tools, flat)
		}
		body["tools"] = tools
		if req.ToolChoice != "" {
			body["tool_choice"] = req.ToolChoice
		}
	}
	if req.Stream {
		body["stream"] = true
	}
	return body, nil
}

// responsesUsageDetail maps the Responses usage object onto the shared audit
// contract. Missing usage stays Present=false instead of being reported as 0.
func (client *Client) responsesUsageDetail(usage *responsesUsage) *UsageDetail {
	detail := &UsageDetail{Provider: client.Provider, Model: client.Model}
	if usage == nil {
		return detail
	}
	detail.PromptTokens = usage.InputTokens
	detail.CompletionTokens = usage.OutputTokens
	detail.TotalTokens = usage.TotalTokens
	if usage.InputTokensDetails != nil {
		detail.CachedTokens = usage.InputTokensDetails.CachedTokens
	}
	if usage.OutputTokensDetails != nil {
		detail.ReasoningTokens = usage.OutputTokensDetails.ReasoningTokens
	}
	detail.Present = usage.InputTokens > 0 || usage.OutputTokens > 0 || usage.TotalTokens > 0
	if detail.Present {
		if raw, err := json.Marshal(usage); err == nil {
			detail.RawSummary = string(raw)
		}
	}
	return detail
}

func responsesIncompleteReason(env *responsesEnvelope) string {
	if env.IncompleteDetails != nil && env.IncompleteDetails.Reason != "" {
		return env.IncompleteDetails.Reason
	}
	return "unknown reason"
}

// aggregateResponsesOutput folds output[] into assistant text and tool calls,
// preserving item order. It is shared by the non-streaming parser and the
// response.completed recovery path so both produce the same reply.
func aggregateResponsesOutput(output []responsesOutputItem) (string, []ToolCall) {
	var text string
	var calls []ToolCall
	for _, item := range output {
		switch item.Type {
		case "message":
			for _, part := range item.Content {
				if part.Type != "output_text" || part.Text == "" {
					continue
				}
				if text != "" {
					text += "\n"
				}
				text += part.Text
			}
		case "function_call":
			// Lax gateways send "" for a no-argument call; the next turn needs
			// a JSON object to replay and validate.
			arguments := item.Arguments
			if strings.TrimSpace(arguments) == "" {
				arguments = "{}"
			}
			calls = append(calls, ToolCall{
				ID:       item.CallID,
				Type:     "function",
				Function: ToolCallFunction{Name: item.Name, Arguments: arguments},
			})
		}
	}
	return text, calls
}

// responsesStreamEvent is one SSE data payload. The Responses API sends a
// different subset of fields per event type, so one struct covers them all.
type responsesStreamEvent struct {
	Type      string          `json:"type"`
	Delta     string          `json:"delta"`
	ItemID    string          `json:"item_id"`
	Arguments string          `json:"arguments"`
	Item      json.RawMessage `json:"item"`
	Response  json.RawMessage `json:"response"`
	Code      string          `json:"code"`
	Message   string          `json:"message"`
	Error     *responsesError `json:"error"`
}

func (e responsesStreamEvent) errorText() string {
	if e.Error != nil {
		return e.Error.text()
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Code != "" {
		return e.Code
	}
	return "unknown upstream error"
}

// parseResponsesSSE reads a Responses API event stream. Text deltas are pushed
// to onChunk as accumulated text, tool-call arguments are assembled per item,
// and response.completed supplies the final usage plus a full-text recovery
// when no text delta was seen. The scanner accepts events up to 2MB.
func (client *Client) parseResponsesSSE(body io.Reader, onChunk func(string), onLine func(), onEvent StreamObserver) (*LLMResponse, error) {
	var content strings.Builder
	var toolCalls []ToolCall
	argsByItem := make(map[string]string)
	indexByCall := make(map[string]int)
	sawTextDelta := false
	var requestID, finishReason string
	var usage *UsageDetail
	terminal := false

	upsertCall := func(call ToolCall) {
		if idx, ok := indexByCall[call.ID]; ok {
			toolCalls[idx] = call
			return
		}
		indexByCall[call.ID] = len(toolCalls)
		toolCalls = append(toolCalls, call)
	}

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		if onLine != nil {
			onLine()
		}
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}

		var event responsesStreamEvent
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			continue
		}

		switch event.Type {
		case "response.output_text.delta":
			sawTextDelta = true
			if onEvent != nil {
				onEvent(StreamEvent{Type: StreamTextDelta, Text: event.Delta})
			}
			content.WriteString(event.Delta)
			if onChunk != nil {
				onChunk(content.String())
			}
		case "response.function_call_arguments.delta":
			argsByItem[event.ItemID] += event.Delta
			if onEvent != nil {
				onEvent(StreamEvent{Type: StreamToolCallDelta, CallID: event.ItemID, Arguments: event.Delta})
			}
		case "response.function_call_arguments.done":
			argsByItem[event.ItemID] = event.Arguments
		case "response.output_item.done":
			var item responsesOutputItem
			if err := json.Unmarshal(event.Item, &item); err != nil || item.Type != "function_call" {
				continue
			}
			args := item.Arguments
			if args == "" {
				args = argsByItem[item.ID]
			}
			if strings.TrimSpace(args) == "" {
				// Same normalisation as the non-streaming parser: the executor
				// unmarshals the arguments, and a lax gateway sends "".
				args = "{}"
			}
			upsertCall(ToolCall{
				ID:       item.CallID,
				Type:     "function",
				Function: ToolCallFunction{Name: item.Name, Arguments: args},
			})
		case "response.completed":
			var env responsesEnvelope
			if err := json.Unmarshal(event.Response, &env); err != nil {
				return nil, fmt.Errorf("failed to parse response.completed: %w", err)
			}
			requestID = env.ID
			finishReason = env.Status
			if env.Status != "completed" {
				// Some gateways report an output-budget cut as a completed
				// envelope with status incomplete. Keep that truncation as a
				// terminal with its reason. Any other incomplete status is a
				// failure, as in the non-streaming parser and the
				// response.incomplete event.
				if env.IncompleteDetails == nil || env.IncompleteDetails.Reason != "max_output_tokens" {
					return nil, fmt.Errorf("Responses API stream incomplete: %s", responsesIncompleteReason(&env))
				}
				finishReason = env.IncompleteDetails.Reason
			}
			terminal = true
			usage = client.responsesUsageDetail(env.Usage)
			if !sawTextDelta {
				content.Reset()
				recovered, _ := aggregateResponsesOutput(env.Output)
				content.WriteString(recovered)
			}
			if len(toolCalls) == 0 {
				_, calls := aggregateResponsesOutput(env.Output)
				for _, call := range calls {
					upsertCall(call)
				}
			}
		case "response.failed":
			return nil, fmt.Errorf("Responses API stream failed: %s", responsesStreamEnvelopeError(event))
		case "response.incomplete":
			var env responsesEnvelope
			if err := json.Unmarshal(event.Response, &env); err == nil &&
				env.IncompleteDetails != nil && env.IncompleteDetails.Reason == "max_output_tokens" {
				// An output-budget truncation is a terminal state the caller
				// must record, not a transport failure: keep the partial text,
				// the usage and the truncation reason.
				requestID = env.ID
				finishReason = env.IncompleteDetails.Reason
				terminal = true
				usage = client.responsesUsageDetail(env.Usage)
				continue
			}
			return nil, fmt.Errorf("Responses API stream incomplete: %s", responsesStreamEnvelopeIncomplete(event))
		case "error":
			return nil, fmt.Errorf("Responses API stream error: %s", event.errorText())
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("stream interrupted: %w", err)
	}
	return &LLMResponse{
		Content:        content.String(),
		ToolCalls:      toolCalls,
		RequestID:      requestID,
		FinishReason:   finishReason,
		StreamTerminal: terminal,
		Usage:          usage,
	}, nil
}

func responsesStreamEnvelopeError(event responsesStreamEvent) string {
	var env responsesEnvelope
	if len(event.Response) > 0 && json.Unmarshal(event.Response, &env) == nil && env.Error != nil {
		return env.Error.text()
	}
	return event.errorText()
}

func responsesStreamEnvelopeIncomplete(event responsesStreamEvent) string {
	var env responsesEnvelope
	if len(event.Response) > 0 && json.Unmarshal(event.Response, &env) == nil {
		return responsesIncompleteReason(&env)
	}
	return event.errorText()
}

// parseResponsesResponse aggregates output[] into the shared LLMResponse. A
// budget truncation with no visible output keeps the max_output_tokens finish
// reason so ValidateLLMResponse reports the truncation, not an empty reply.
func (client *Client) parseResponsesResponse(body []byte) (*LLMResponse, error) {
	var env responsesEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("failed to parse Responses API response: %w", err)
	}
	if env.Error != nil {
		return nil, fmt.Errorf("Responses API error: %s", env.Error.text())
	}
	switch env.Status {
	case "failed":
		return nil, fmt.Errorf("Responses API request failed: %s", env.Error.text())
	case "incomplete":
		if env.IncompleteDetails == nil || env.IncompleteDetails.Reason != "max_output_tokens" {
			return nil, fmt.Errorf("Responses API response incomplete: %s", responsesIncompleteReason(&env))
		}
	}

	resp := &LLMResponse{RequestID: env.ID, FinishReason: env.Status}
	if env.IncompleteDetails != nil {
		resp.FinishReason = env.IncompleteDetails.Reason
	}
	resp.Content, resp.ToolCalls = aggregateResponsesOutput(env.Output)
	resp.Usage = client.responsesUsageDetail(env.Usage)
	if resp.Usage.Present && TokenUsageCallback != nil && resp.Usage.TotalTokens > 0 {
		TokenUsageCallback(TokenUsage{
			Provider:         client.Provider,
			Model:            client.Model,
			PromptTokens:     resp.Usage.PromptTokens,
			CompletionTokens: resp.Usage.CompletionTokens,
			TotalTokens:      resp.Usage.TotalTokens,
		})
	}

	if err := ValidateLLMResponse(resp); err != nil {
		client.setLastResponse(nil)
		return nil, err
	}
	client.setLastResponse(resp)
	return resp, nil
}
