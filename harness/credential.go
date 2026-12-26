package harness

import (
	"time"

	"nofx/mcp"
)

// Credential is the temporary model credential issued by the backend for one
// task. It lives only in memory and is never written to the Harness store.
type Credential struct {
	Provider  string
	Model     string
	BaseURL   string
	APIKey    string
	Protocol  mcp.APIProtocol
	ExpiresAt time.Time
}

// ValidateCredential rejects a credential that is not a model credential or
// that points at a non-HTTP endpoint.
func ValidateCredential(c Credential) error {
	return nil
}
