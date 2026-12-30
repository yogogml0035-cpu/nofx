package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"nofx/mcp"
)

// Credential is the temporary model credential issued by the backend for one
// task. It lives only in memory and is never written to the Harness store.
type Credential struct {
	Provider        string          `json:"provider"`
	Model           string          `json:"model"`
	BaseURL         string          `json:"base_url"`
	APIKey          string          `json:"api_key"`
	Protocol        mcp.APIProtocol `json:"protocol"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	ExpiresAt       time.Time       `json:"expires_at"`
}

// ValidateCredential rejects a credential that is not a model credential or
// that points at a non-HTTP endpoint.
func ValidateCredential(c Credential) error {
	if strings.TrimSpace(c.Provider) == "" {
		return errors.New("harness: credential provider is required")
	}
	if strings.TrimSpace(c.Model) == "" {
		return errors.New("harness: credential model is required")
	}
	if strings.TrimSpace(c.APIKey) == "" {
		return errors.New("harness: credential api_key is required")
	}
	if err := mcp.ValidateAPIProtocol(c.Provider, c.Protocol); err != nil {
		return err
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return fmt.Errorf("harness: credential base_url is invalid: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("harness: credential base_url must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("harness: credential base_url host is required")
	}
	if u.User != nil {
		return errors.New("harness: credential base_url must not embed user information")
	}
	if !c.ExpiresAt.IsZero() && !c.ExpiresAt.After(time.Now()) {
		return errors.New("harness: credential is expired")
	}
	return nil
}

// UnmarshalJSON rejects exchange keys, database credentials, user tokens and
// any other non-model field instead of silently ignoring it.
func (c *Credential) UnmarshalJSON(data []byte) error {
	type alias Credential
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var a alias
	if err := dec.Decode(&a); err != nil {
		return err
	}
	*c = Credential(a)
	return nil
}

// Redacted returns a copy without the API key.
func (c Credential) Redacted() Credential {
	c.APIKey = ""
	return c
}

// String redacts the API key so accidental logging cannot leak it.
func (c Credential) String() string {
	return fmt.Sprintf("Credential{Provider:%q Model:%q BaseURL:%q APIKey:[REDACTED] Protocol:%q ReasoningEffort:%q}",
		c.Provider, c.Model, c.BaseURL, c.Protocol, c.ReasoningEffort)
}

// GoString redacts the API key for %#v formatting.
func (c Credential) GoString() string { return c.String() }

// CredentialRequest asks the backend to re-verify and issue a task credential.
type CredentialRequest struct {
	TaskID  string
	Attempt int
}

// CredentialProvider is the backend boundary. The backend re-authorizes the
// stored task identity before issuing anything.
type CredentialProvider interface {
	IssueCredential(ctx context.Context, role TaskRole, req CredentialRequest) (Credential, error)
}

// CredentialCache keeps model credentials in memory only. A new process starts
// empty and must re-fetch from the backend.
type CredentialCache struct {
	mu    sync.RWMutex
	byKey map[string]Credential
}

// NewCredentialCache builds an empty in-memory credential cache.
func NewCredentialCache() *CredentialCache {
	return &CredentialCache{byKey: map[string]Credential{}}
}

// Set stores a credential for one task.
func (c *CredentialCache) Set(taskID string, cred Credential) {
	c.mu.Lock()
	c.byKey[taskID] = cred
	c.mu.Unlock()
}

// Get returns a cached credential for one task.
func (c *CredentialCache) Get(taskID string) (Credential, bool) {
	c.mu.RLock()
	cred, ok := c.byKey[taskID]
	c.mu.RUnlock()
	return cred, ok
}

// Delete removes a cached credential.
func (c *CredentialCache) Delete(taskID string) {
	c.mu.Lock()
	delete(c.byKey, taskID)
	c.mu.Unlock()
}

// Len reports the number of cached credentials.
func (c *CredentialCache) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.byKey)
}
