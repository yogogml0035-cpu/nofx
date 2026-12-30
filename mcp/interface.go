package mcp

import (
	"context"
	"time"
)

// ClientEmbedder is implemented by provider types that embed *Client,
// allowing generic extraction of the underlying base client (e.g. for cloning).
type ClientEmbedder interface {
	BaseClient() *Client
}

// OutputBudgetReporter is implemented by clients that know the max_tokens value
// they actually put on the wire (which can exceed the configured MaxTokens when a
// provider raises it, e.g. Claude extended thinking).
type OutputBudgetReporter interface {
	WireOutputBudget() int
}

// AIClient public AI client interface (for external use)
type AIClient interface {
	SetAPIKey(apiKey string, customURL string, customModel string)
	SetTimeout(timeout time.Duration)
	CallWithMessages(systemPrompt, userPrompt string) (string, error)
	CallWithRequest(req *Request) (string, error)
	// CallWithRequestStream streams the LLM response via SSE.
	// onChunk is called with the full accumulated text so far (not raw deltas).
	// Returns the complete final text when done.
	CallWithRequestStream(req *Request, onChunk func(string)) (string, error)
	// CallWithRequestFull returns both text content and tool calls.
	// Use this when the request includes Tools — the LLM may respond with
	// either a plain text reply (LLMResponse.Content) or tool invocations
	// (LLMResponse.ToolCalls), but not both.
	CallWithRequestFull(req *Request) (*LLMResponse, error)
}

// StreamFullAIClient is implemented by clients that can stream and return the
// full response (content, tool calls and usage). It is optional so existing
// AIClient fakes do not have to implement streaming.
type StreamFullAIClient interface {
	AIClient
	CallWithRequestStreamFull(ctx context.Context, req *Request, onChunk func(string)) (*LLMResponse, error)
}
