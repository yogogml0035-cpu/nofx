//go:build test

package main

import (
	"context"
	"net/http"
	"os"
	"time"

	"nofx/harness"
	"nofx/mcp"
)

// isoCredentialProvider is a test-build-only credential source for the
// isolated three-service rig. The rig's fake upstream is a private compose
// address, so the backend cannot store it as a model URL; the evidence run
// supplies the credential to the Harness directly. Production builds have no
// such provider and always ask the backend.
type isoCredentialProvider struct {
	cred harness.Credential
}

func (p *isoCredentialProvider) IssueCredential(context.Context, harness.TaskRole, harness.CredentialRequest) (harness.Credential, error) {
	return p.cred, nil
}

func isoCredentialProviderFromEnv() harness.CredentialProvider {
	key := os.Getenv("HARNESS_ISO_TRADER_API_KEY")
	if key == "" {
		return nil
	}
	return &isoCredentialProvider{cred: harness.Credential{
		Provider: envOr("HARNESS_ISO_TRADER_PROVIDER", "openai"),
		Model:    envOr("HARNESS_ISO_TRADER_MODEL", "iso-model"),
		BaseURL:  os.Getenv("HARNESS_ISO_TRADER_BASE_URL"),
		APIKey:   key,
		Protocol: mcp.APIProtocol(os.Getenv("HARNESS_ISO_TRADER_PROTOCOL")),
	}}
}

// isoHTTPClient lets the isolated rig's Harness reach the private fake
// upstream. It is compiled only in the test build and only when the evidence
// run sets HARNESS_ISO_ALLOW_PRIVATE_MODEL=1.
func isoHTTPClient() *http.Client {
	if os.Getenv("HARNESS_ISO_ALLOW_PRIVATE_MODEL") != "1" {
		return nil
	}
	return &http.Client{Timeout: 120 * time.Second}
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
