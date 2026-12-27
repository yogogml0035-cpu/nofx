package harness

import (
	"context"
	"fmt"

	"nofx/mcp"
	_ "nofx/mcp/provider"
)

// MCPModelCaller adapts the shared mcp client to the Harness step runner.
type MCPModelCaller struct {
	Client *mcp.Client
}

// ModelClientOptions builds the per-task client options. The task client is
// explicitly pinned to one transport attempt; the service layer owns the
// bounded retry decision.
func ModelClientOptions(cred Credential, extra ...mcp.ClientOption) []mcp.ClientOption {
	return append([]mcp.ClientOption{
		mcp.WithProvider(cred.Provider),
		mcp.WithAPIKey(cred.APIKey),
		mcp.WithBaseURL(cred.BaseURL),
		mcp.WithModel(cred.Model),
		mcp.WithAPIProtocol(cred.Protocol),
		mcp.WithMaxRetries(1),
		mcp.WithLogger(mcp.NewNoopLogger()),
	}, extra...)
}

// NewMCPModelCaller builds the per-task model caller. The provider registry
// supplies the protocol-specific client (Anthropic Messages needs its own wire
// format); an unregistered provider keeps the OpenAI-compatible base client.
func NewMCPModelCaller(cred Credential, extra ...mcp.ClientOption) (*MCPModelCaller, error) {
	if err := ValidateCredential(cred); err != nil {
		return nil, err
	}
	opts := ModelClientOptions(cred, extra...)
	var concrete *mcp.Client
	if client := mcp.NewAIClientByProvider(cred.Provider, opts...); client != nil {
		if embedder, ok := client.(mcp.ClientEmbedder); ok {
			concrete = embedder.BaseClient()
		} else if base, ok := client.(*mcp.Client); ok {
			concrete = base
		}
	}
	if concrete == nil {
		base, ok := mcp.NewClient(opts...).(*mcp.Client)
		if !ok {
			return nil, fmt.Errorf("harness: unexpected mcp client type")
		}
		concrete = base
	}
	return &MCPModelCaller{Client: concrete}, nil
}

// CallWithRequestFull performs one non-streaming model call.
func (c *MCPModelCaller) CallWithRequestFull(req *mcp.Request) (*mcp.LLMResponse, error) {
	resp, err := c.Client.CallWithRequestFull(req)
	if err != nil {
		return nil, ClassifyCallError(err)
	}
	return resp, nil
}

// CallWithRequestStreamFull performs one streaming model call and preserves the
// cumulative-callback contract for existing callers.
func (c *MCPModelCaller) CallWithRequestStreamFull(ctx context.Context, req *mcp.Request, onChunk func(string)) (*mcp.LLMResponse, error) {
	resp, err := c.Client.CallWithRequestStreamFull(ctx, req, onChunk)
	if err != nil {
		return nil, ClassifyCallError(err)
	}
	return resp, nil
}

// CallWithRequestStreamEvents performs one streaming model call and forwards
// every raw protocol delta to onEvent.
func (c *MCPModelCaller) CallWithRequestStreamEvents(ctx context.Context, req *mcp.Request, onChunk func(string), onEvent mcp.StreamObserver) (*mcp.LLMResponse, error) {
	resp, err := c.Client.CallWithRequestStreamEvents(ctx, req, onChunk, onEvent)
	if err != nil {
		return nil, ClassifyCallError(err)
	}
	return resp, nil
}

// WireOutputBudget reports the output token cap the underlying client sends.
func (c *MCPModelCaller) WireOutputBudget() int {
	if c.Client == nil {
		return 0
	}
	return c.Client.WireOutputBudget()
}
