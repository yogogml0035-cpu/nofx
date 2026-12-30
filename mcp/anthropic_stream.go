package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// anthropicStreamEvent is one Anthropic Messages SSE data payload. The API
// sends a different subset of fields per event type, so one struct covers them
// all.
type anthropicStreamEvent struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	ContentBlock struct {
		Type string `json:"type"`
		Text string `json:"text"`
		Data string `json:"data"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Message struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
	Usage *struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
	Error *struct {
		Type  string `json:"type"`
		Param string `json:"param"`
		Field string `json:"field"`
	} `json:"error"`
}

// anthropicBlock is one content block being assembled by index.
type anthropicBlock struct {
	kind      string
	id        string
	name      string
	data      string
	text      strings.Builder
	thinking  strings.Builder
	signature strings.Builder
	args      strings.Builder
	started   bool
}

// parseAnthropicMessagesSSE reads an Anthropic Messages event stream. Text
// deltas feed the cumulative callback and the raw observer; thinking deltas
// only reach the observer and the RawThinkingBlocks relay, never the body;
// tool_use blocks assemble their input_json fragments by block index and tool
// ID. message_stop is the protocol terminal: without it no tool call may be
// treated as complete.
func (client *Client) parseAnthropicMessagesSSE(body io.Reader, onChunk func(string), onLine func(), onEvent StreamObserver) (*LLMResponse, error) {
	var content strings.Builder
	var thinkingBlocks []json.RawMessage
	var toolCalls []ToolCall
	blocks := map[int]*anthropicBlock{}
	var requestID, finishReason string
	var usage *UsageDetail
	terminal := false

	blockFor := func(index int) *anthropicBlock {
		if block, ok := blocks[index]; ok {
			return block
		}
		block := &anthropicBlock{}
		blocks[index] = block
		return block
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
		var event anthropicStreamEvent
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			continue
		}

		switch event.Type {
		case "message_start":
			requestID = event.Message.ID
			usage = &UsageDetail{
				Provider: client.Provider, Model: client.Model,
				PromptTokens: event.Message.Usage.InputTokens,
			}
		case "content_block_start":
			block := blockFor(event.Index)
			block.kind = event.ContentBlock.Type
			block.id = event.ContentBlock.ID
			block.name = event.ContentBlock.Name
			block.data = event.ContentBlock.Data
		case "content_block_delta":
			block := blockFor(event.Index)
			switch event.Delta.Type {
			case "text_delta":
				if onEvent != nil {
					onEvent(StreamEvent{Type: StreamTextDelta, Text: event.Delta.Text})
				}
				block.text.WriteString(event.Delta.Text)
				if !block.started && content.Len() > 0 {
					content.WriteString("\n")
				}
				block.started = true
				content.WriteString(event.Delta.Text)
				if onChunk != nil {
					onChunk(content.String())
				}
			case "thinking_delta":
				if onEvent != nil {
					onEvent(StreamEvent{Type: StreamThinkingDelta, Text: event.Delta.Thinking})
				}
				block.thinking.WriteString(event.Delta.Thinking)
			case "signature_delta":
				block.signature.WriteString(event.Delta.Signature)
			case "input_json_delta":
				if onEvent != nil {
					onEvent(StreamEvent{
						Type: StreamToolCallDelta, CallID: block.id, Name: block.name,
						Arguments: event.Delta.PartialJSON,
					})
				}
				block.args.WriteString(event.Delta.PartialJSON)
			}
		case "content_block_stop":
			block := blocks[event.Index]
			if block == nil {
				continue
			}
			if block.kind == "thinking" || block.kind == "redacted_thinking" {
				thinking := map[string]any{"type": block.kind}
				if block.kind == "redacted_thinking" {
					thinking["data"] = block.data
				} else {
					thinking["thinking"] = block.thinking.String()
					if block.signature.Len() > 0 {
						thinking["signature"] = block.signature.String()
					}
				}
				raw, err := json.Marshal(thinking)
				if err == nil {
					thinkingBlocks = append(thinkingBlocks, raw)
				}
			}
			if block.kind == "tool_use" {
				arguments := strings.TrimSpace(block.args.String())
				if arguments == "" {
					arguments = "{}"
				}
				toolCalls = append(toolCalls, ToolCall{
					ID: block.id, Type: "function",
					Function: ToolCallFunction{Name: block.name, Arguments: arguments},
				})
			}
		case "message_delta":
			if event.Delta.StopReason != "" {
				// Only a finished reply or the output-budget cut is a terminal
				// the caller may record. A refusal or a paused turn is not a
				// reply, as a non-truncation incomplete status is not one for
				// the Responses API.
				switch strings.ToLower(event.Delta.StopReason) {
				case "end_turn", "tool_use", "stop_sequence", "max_tokens":
				default:
					return nil, fmt.Errorf("Anthropic stream terminal is not a reply (stop_reason=%s)", event.Delta.StopReason)
				}
				finishReason = event.Delta.StopReason
			}
			if usage != nil && event.Usage != nil {
				usage.CompletionTokens = event.Usage.OutputTokens
				usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
				usage.Present = usage.TotalTokens > 0
			}
		case "message_stop":
			terminal = true
		case "error":
			if event.Error == nil {
				return nil, &UpstreamError{Code: CodeModelRequestRejected}
			}
			return nil, newUpstreamErrorFromDetail(0, upstreamErrorDetail{
				Param: event.Error.Param, Field: event.Error.Field, Type: event.Error.Type,
			})
		case "ping":
			// keep-alive, no content
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("stream interrupted: %w", err)
	}
	if usage == nil {
		usage = &UsageDetail{Provider: client.Provider, Model: client.Model}
	}
	return &LLMResponse{
		Content:           content.String(),
		RawThinkingBlocks: thinkingBlocks,
		ToolCalls:         toolCalls,
		RequestID:         requestID,
		FinishReason:      finishReason,
		StreamTerminal:    terminal,
		Usage:             usage,
	}, nil
}
