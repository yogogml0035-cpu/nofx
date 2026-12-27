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
	"net/url"
	"os"
	"strings"
	"time"
)

// TaskSubmitter is the backend boundary used by the assistant task runner.
// Every task gets its own submit call; the client keeps no per-task state.
type TaskSubmitter interface {
	SubmitTask(ctx context.Context, req AcceptRequest) (Acceptance, error)
	CancelTask(ctx context.Context, req CancelRequest) (CancelResult, error)
	TaskStatus(ctx context.Context, taskID string) (Task, error)
}

// TaskClient speaks the backend-to-Harness half of the internal protocol. It
// presents the backend mTLS certificate and binds every response to the
// verified Harness peer.
type TaskClient struct {
	BaseURL         string
	HTTP            *http.Client
	ProtocolVersion string
}

// NewTaskClient builds a Harness protocol client.
func NewTaskClient(baseURL string, cfg *tls.Config) *TaskClient {
	httpClient := &http.Client{}
	if cfg != nil {
		httpClient = NewHTTPClient(cfg)
	}
	return &TaskClient{
		BaseURL:         strings.TrimSuffix(baseURL, "/"),
		HTTP:            httpClient,
		ProtocolVersion: ProtocolVersion,
	}
}

// NewTaskClientFromEnv builds the task client from the deployment variables.
// An unset NOFX_HARNESS_URL returns nil without an error so the backend can
// still start and queue tasks while the Harness is being deployed.
func NewTaskClientFromEnv() (*TaskClient, error) {
	baseURL := strings.TrimSpace(os.Getenv("NOFX_HARNESS_URL"))
	if baseURL == "" {
		return nil, nil
	}
	cfg, err := (TLSConfig{
		CertFile:   os.Getenv("NOFX_HARNESS_CERT_FILE"),
		KeyFile:    os.Getenv("NOFX_HARNESS_KEY_FILE"),
		CAFile:     os.Getenv("NOFX_HARNESS_CA_FILE"),
		ServerName: os.Getenv("NOFX_HARNESS_SERVER_NAME"),
	}).ClientTLSConfig()
	if err != nil {
		return nil, fmt.Errorf("harness: task client TLS: %w", err)
	}
	return NewTaskClient(baseURL, cfg), nil
}

// SubmitTask accepts one task.
func (c *TaskClient) SubmitTask(ctx context.Context, req AcceptRequest) (Acceptance, error) {
	var out Acceptance
	err := c.call(ctx, "/harness/v1/tasks/accept", MsgTaskAccept, Envelope{
		TaskID: req.TaskID, Attempt: req.Attempt, Role: req.Role, Payload: mustJSON(req),
	}, MsgTaskAccepted, &out)
	return out, err
}

// CancelTask asks the Harness to mark a task cancelled before further work.
func (c *TaskClient) CancelTask(ctx context.Context, req CancelRequest) (CancelResult, error) {
	var out CancelResult
	err := c.call(ctx, "/harness/v1/tasks/cancel", MsgCancel, Envelope{
		TaskID: req.TaskID, Attempt: req.Attempt, Role: RoleAssistant, Payload: mustJSON(req),
	}, MsgCancel, &out)
	return out, err
}

// TaskStatus reads the Harness acceptance state after a lost submit response.
func (c *TaskClient) TaskStatus(ctx context.Context, taskID string) (Task, error) {
	var out Task
	err := c.get(ctx, "/harness/v1/tasks/"+url.PathEscape(taskID)+"/status", MsgTaskStatus, &out)
	return out, err
}

// FetchEvents reads undelivered Harness events after a cursor.
func (c *TaskClient) FetchEvents(ctx context.Context, taskID string, attempt int, after int64) ([]Event, error) {
	var out struct {
		Attempt int     `json:"attempt"`
		After   int64   `json:"after"`
		Events  []Event `json:"events"`
	}
	path := fmt.Sprintf("/harness/v1/tasks/%s/events?attempt=%d&after=%d",
		url.PathEscape(taskID), attempt, after)
	if err := c.get(ctx, path, MsgProgress, &out); err != nil {
		return nil, err
	}
	return out.Events, nil
}

// AckEvents acknowledges persisted events. The Harness prunes them from its
// reasoning volume after this call.
func (c *TaskClient) AckEvents(ctx context.Context, taskID string, attempt int, seqs []int64) (int64, error) {
	var out struct {
		Attempt int   `json:"attempt"`
		Acked   int64 `json:"acked"`
		Pruned  int64 `json:"pruned"`
	}
	err := c.call(ctx, "/harness/v1/tasks/"+url.PathEscape(taskID)+"/events/ack", MsgEventAck, Envelope{
		TaskID: taskID, Attempt: attempt, Role: RoleAssistant,
		Payload: mustJSON(AckRequest{Attempt: attempt, Seqs: seqs}),
	}, MsgEventAck, &out)
	return out.Acked, err
}

func (c *TaskClient) call(ctx context.Context, path string, msgType MessageType, env Envelope, wantType MessageType, out any) error {
	if c.HTTP == nil {
		return errors.New("harness: HTTP client is required")
	}
	version := c.ProtocolVersion
	if version == "" {
		version = ProtocolVersion
	}
	env.Version = version
	env.Type = msgType
	env.From = ServiceBackend
	env.To = ServiceHarness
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
	return c.do(req, version, wantType, out)
}

func (c *TaskClient) get(ctx context.Context, path string, wantType MessageType, out any) error {
	if c.HTTP == nil {
		return errors.New("harness: HTTP client is required")
	}
	version := c.ProtocolVersion
	if version == "" {
		version = ProtocolVersion
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	return c.do(req, version, wantType, out)
}

func (c *TaskClient) do(req *http.Request, version string, wantType MessageType, out any) error {
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return ClassifyCallError(err)
	}
	defer resp.Body.Close()
	peer, err := verifiedHarnessPeer(resp)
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
		return fmt.Errorf("harness: invalid task response (status %d): %w", resp.StatusCode, err)
	}
	if respEnv.Type == MsgError {
		return decodeErrorEnvelope(respEnv.Payload)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("harness: task endpoint returned status %d", resp.StatusCode)
	}
	if respEnv.Version != version {
		return &ProtocolError{
			Code: "VERSION_MISMATCH", Supported: version, Got: respEnv.Version,
			Recoverable: true, Err: ErrProtocolVersion,
		}
	}
	if respEnv.Type != wantType {
		return fmt.Errorf("harness: unexpected task response %q, want %q", respEnv.Type, wantType)
	}
	if err := respEnv.ValidatePeer(HarnessToBackend, peer); err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(respEnv.Payload, out)
}

func verifiedHarnessPeer(resp *http.Response) (Identity, error) {
	if resp == nil || resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
		return Identity{}, &ProtocolError{
			Code: "UNAUTHENTICATED", Message: "harness: task response has no verified TLS peer",
			Recoverable: true, Err: ErrUnauthenticated,
		}
	}
	peer, err := IdentityFromState(*resp.TLS)
	if err != nil {
		return Identity{}, err
	}
	if peer.Service != ServiceHarness {
		return Identity{}, &ProtocolError{
			Code:        "SPOOFED_IDENTITY",
			Message:     fmt.Sprintf("harness: task response peer %q is not %q", peer.Service, ServiceHarness),
			Recoverable: true, Err: ErrSpoofedIdentity,
		}
	}
	return peer, nil
}

var _ TaskSubmitter = (*TaskClient)(nil)
