package mcp

// StreamEventType discriminates one raw protocol delta.
type StreamEventType string

const (
	// StreamTextDelta is one visible body text fragment.
	StreamTextDelta StreamEventType = "text_delta"
	// StreamThinkingDelta is one provider thinking fragment. It is relayed
	// upstream on the next turn and never becomes body text.
	StreamThinkingDelta StreamEventType = "thinking_delta"
	// StreamToolCallDelta is one tool argument fragment, keyed by call identity.
	StreamToolCallDelta StreamEventType = "tool_call_delta"
	// StreamUsage is the usage object the protocol reported.
	StreamUsage StreamEventType = "usage"
)

// StreamEvent is one raw protocol delta produced by the stream parser from the
// wire bytes. It is never derived from the cumulative callback, so the
// cumulative contract stays byte-identical for existing callers and the
// observer sees fragments the cumulative text does not contain (tool
// arguments, thinking, usage).
type StreamEvent struct {
	Type      StreamEventType
	CallID    string
	Name      string
	Text      string
	Arguments string
	Usage     *UsageDetail
	RequestID string
	Finish    string
	Truncated bool
}

// StreamObserver receives raw protocol deltas in wire order.
type StreamObserver func(StreamEvent)
