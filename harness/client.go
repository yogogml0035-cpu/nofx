package harness

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client is the Harness-to-backend internal protocol client. It presents the
// Harness mTLS certificate and validates the backend response envelope.
type Client struct {
	BaseURL         string
	HTTP            *http.Client
	ProtocolVersion string
}

// NewClient builds a backend protocol client.
func NewClient(baseURL string, cfg *tls.Config) *Client {
	httpClient := &http.Client{}
	if cfg != nil {
		httpClient = NewHTTPClient(cfg)
	}
	return &Client{
		BaseURL:         strings.TrimSuffix(baseURL, "/"),
		HTTP:            httpClient,
		ProtocolVersion: ProtocolVersion,
	}
}

// ExecuteTool sends one tool execution request.
func (c *Client) ExecuteTool(ctx context.Context, role TaskRole, req ToolRequest) (ToolResult, error) {
	var out ToolResult
	err := c.call(ctx, "/api/internal/harness/tools/execute", MsgToolExecute, Envelope{
		TaskID: req.TaskID, Attempt: req.Attempt, Role: role, Payload: mustJSON(req),
	}, MsgToolResult, &out)
	return out, err
}

// IssueCredential sends one credential issue request.
func (c *Client) IssueCredential(ctx context.Context, role TaskRole, req CredentialRequest) (Credential, error) {
	var out Credential
	err := c.call(ctx, "/api/internal/harness/credentials/issue", MsgCredentialIssue, Envelope{
		TaskID: req.TaskID, Attempt: req.Attempt, Role: role, Payload: mustJSON(req),
	}, MsgCredential, &out)
	return out, err
}

// ReturnEvent sends one durable progress event to the backend.
func (c *Client) ReturnEvent(ctx context.Context, role TaskRole, event Event) error {
	return c.call(ctx, "/api/internal/harness/events", MsgEventReturn, Envelope{
		TaskID: event.TaskID, Attempt: event.Attempt, Role: role, Payload: mustJSON(event),
	}, MsgEventAck, nil)
}

func (c *Client) call(ctx context.Context, path string, msgType MessageType, env Envelope, wantType MessageType, out any) error {
	if c.HTTP == nil {
		return errors.New("harness: HTTP client is required")
	}
	version := c.ProtocolVersion
	if version == "" {
		version = ProtocolVersion
	}
	env.Version = version
	env.Type = msgType
	env.From = ServiceHarness
	env.To = ServiceBackend
	env.Timestamp = time.Now().UTC()
	body, err := json.Marshal(env)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return ClassifyCallError(err)
	}
	defer resp.Body.Close()
	peer, err := verifiedBackendPeer(resp)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	var respEnv Envelope
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&respEnv); err != nil {
		return fmt.Errorf("harness: invalid backend response (status %d): %w", resp.StatusCode, err)
	}
	if respEnv.Type == MsgError {
		return decodeErrorEnvelope(respEnv.Payload)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("harness: backend returned status %d", resp.StatusCode)
	}
	if respEnv.Version != version {
		return &ProtocolError{
			Code: "VERSION_MISMATCH", Supported: version, Got: respEnv.Version,
			Recoverable: true, Err: ErrProtocolVersion,
		}
	}
	if respEnv.Type != wantType {
		return fmt.Errorf("harness: unexpected backend message %q, want %q", respEnv.Type, wantType)
	}
	if err := respEnv.ValidatePeer(BackendToHarness, peer); err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(respEnv.Payload, out)
}

// verifiedBackendPeer binds the response to the certificate that actually
// served it. The envelope's claimed sender is checked against this peer, never
// against a configured constant.
func verifiedBackendPeer(resp *http.Response) (Identity, error) {
	if resp == nil || resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
		return Identity{}, &ProtocolError{
			Code: "UNAUTHENTICATED", Message: "harness: backend response has no verified TLS peer",
			Recoverable: true, Err: ErrUnauthenticated,
		}
	}
	peer, err := IdentityFromState(*resp.TLS)
	if err != nil {
		return Identity{}, err
	}
	if peer.Service != ServiceBackend {
		return Identity{}, &ProtocolError{
			Code:        "SPOOFED_IDENTITY",
			Message:     fmt.Sprintf("harness: backend response peer %q is not %q", peer.Service, ServiceBackend),
			Recoverable: true, Err: ErrSpoofedIdentity,
		}
	}
	return peer, nil
}

func decodeErrorEnvelope(payload json.RawMessage) error {
	var payloadErr struct {
		Code        string `json:"code"`
		Message     string `json:"message"`
		Recoverable bool   `json:"recoverable"`
	}
	if err := json.Unmarshal(payload, &payloadErr); err != nil {
		return err
	}
	err := &ProtocolError{
		Code: payloadErr.Code, Message: payloadErr.Message, Recoverable: payloadErr.Recoverable,
	}
	if payloadErr.Code == "TASK_NOT_FOUND" {
		err.Err = ErrTaskNotFound
	}
	return err
}

var _ BackendClient = (*Client)(nil)
