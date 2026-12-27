package harness

import (
	"context"
	"fmt"

	"nofx/mcp"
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

// NewMCPModelCaller builds the per-task model caller.
func NewMCPModelCaller(cred Credential, extra ...mcp.ClientOption) (*MCPModelCaller, error) {
	if err := ValidateCredential(cred); err != nil {
		return nil, err
	}
	client := mcp.NewClient(ModelClientOptions(cred, extra...)...)
	concrete, ok := client.(*mcp.Client)
	if !ok {
		return nil, fmt.Errorf("harness: unexpected mcp client type %T", client)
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
