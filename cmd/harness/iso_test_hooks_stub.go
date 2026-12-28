//go:build !test

package main

import (
	"net/http"

	"nofx/harness"
)

// isoCredentialProviderFromEnv is a no-op in production: the Harness always
// asks the backend for a task credential.
func isoCredentialProviderFromEnv() harness.CredentialProvider { return nil }

// isoHTTPClient is a no-op in production: the default SSRF-guarded transport
// stays in place.
func isoHTTPClient() *http.Client { return nil }
