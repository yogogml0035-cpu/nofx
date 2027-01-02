package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const (
	CodeReasoningEffortUnsupported = "REASONING_EFFORT_UNSUPPORTED"
	CodeModelRequestRejected       = "MODEL_REQUEST_REJECTED"
	CodeModelAuthFailed            = "MODEL_AUTH_FAILED"
	CodeModelRateLimited           = "MODEL_RATE_LIMITED"
	CodeModelUpstreamTimeout       = "MODEL_UPSTREAM_TIMEOUT"
	CodeModelUpstreamUnavailable   = "MODEL_UPSTREAM_UNAVAILABLE"
)

var reasoningEffortParamAllowlist = map[string]struct{}{
	"reasoning.effort":       {},
	"reasoning_effort":       {},
	"thinking.budget_tokens": {},
}

type UpstreamError struct {
	StatusCode int
	Code       string
	RequestID  string
}

func (e *UpstreamError) Error() string {
	if e == nil {
		return CodeModelRequestRejected
	}
	if e.StatusCode > 0 {
		return fmt.Sprintf("API returned error (status %d): %s", e.StatusCode, e.Code)
	}
	return e.Code
}

type TransportError struct {
	Prefix    string
	Code      string
	causeKind string
	err       error
}

func (e *TransportError) Error() string {
	return e.Prefix + ": " + e.causeKind
}

func (e *TransportError) Unwrap() error { return e.err }

type upstreamErrorDetail struct {
	Param string
	Field string
	Code  string
	Type  string
}

func stringField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func detailFromMap(m map[string]any) upstreamErrorDetail {
	return upstreamErrorDetail{
		Param: stringField(m, "param"),
		Field: stringField(m, "field"),
		Code:  stringField(m, "code"),
		Type:  stringField(m, "type"),
	}
}

func extractUpstreamErrorDetail(body []byte) upstreamErrorDetail {
	var top map[string]any
	if err := json.Unmarshal(body, &top); err != nil || top == nil {
		return upstreamErrorDetail{}
	}
	if errObj, ok := top["error"].(map[string]any); ok {
		return detailFromMap(errObj)
	}
	return detailFromMap(top)
}

func classifyUpstreamError(status int, d upstreamErrorDetail) string {
	fieldName := strings.TrimSpace(d.Param)
	if fieldName == "" {
		fieldName = strings.TrimSpace(d.Field)
	}
	if _, ok := reasoningEffortParamAllowlist[fieldName]; ok {
		return CodeReasoningEffortUnsupported
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return CodeModelAuthFailed
	case status == http.StatusTooManyRequests:
		return CodeModelRateLimited
	case status >= 500:
		return CodeModelUpstreamUnavailable
	}
	if status == 0 || status == http.StatusOK {
		typeCode := strings.ToLower(d.Type + " " + d.Code)
		if strings.Contains(typeCode, "rate_limit") {
			return CodeModelRateLimited
		}
		if strings.Contains(typeCode, "auth") {
			return CodeModelAuthFailed
		}
	}
	return CodeModelRequestRejected
}

func safeUpstreamRequestID(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > 128 {
		return ""
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return ""
		}
	}
	return s
}

func NewUpstreamHTTPError(statusCode int, header http.Header, body []byte) *UpstreamError {
	requestID := ""
	if header != nil {
		requestID = safeUpstreamRequestID(header.Get("x-request-id"))
	}
	return &UpstreamError{
		StatusCode: statusCode,
		Code:       classifyUpstreamError(statusCode, extractUpstreamErrorDetail(body)),
		RequestID:  requestID,
	}
}

func NewUpstreamErrorFromBody(statusCode int, body []byte) *UpstreamError {
	return &UpstreamError{
		StatusCode: statusCode,
		Code:       classifyUpstreamError(statusCode, extractUpstreamErrorDetail(body)),
	}
}

func newUpstreamErrorFromDetail(statusCode int, d upstreamErrorDetail) *UpstreamError {
	return &UpstreamError{
		StatusCode: statusCode,
		Code:       classifyUpstreamError(statusCode, d),
	}
}

func sendFailure(prefix string, err error) error {
	causeKind, code := safeTransportCause(err)
	terr := &TransportError{Prefix: prefix, Code: code, causeKind: causeKind, err: err}
	if isDialFailure(err) {
		return NotSent(terr)
	}
	return terr
}

func safeTransportCause(err error) (causeKind, code string) {
	inner := err
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr != nil && urlErr.Err != nil {
		inner = urlErr.Err
	}
	innerText := inner.Error()
	lower := strings.ToLower(innerText)
	switch {
	case strings.HasPrefix(innerText, "SSRF protection:"):
		return "SSRF protection: blocked by network policy", CodeModelUpstreamUnavailable
	case errors.Is(err, context.DeadlineExceeded),
		strings.Contains(lower, "timeout"),
		strings.Contains(lower, "deadline exceeded"),
		strings.Contains(lower, "client.timeout"):
		return "upstream timeout", CodeModelUpstreamTimeout
	case strings.Contains(lower, "connection refused"):
		return "connection refused", CodeModelUpstreamUnavailable
	case strings.Contains(lower, "connection reset"):
		return "connection reset by peer", CodeModelUpstreamUnavailable
	case strings.Contains(lower, "no such host"):
		return "no such host", CodeModelUpstreamUnavailable
	case strings.Contains(lower, "tls"), strings.Contains(lower, "certificate"):
		return "TLS handshake failed", CodeModelUpstreamUnavailable
	case strings.Contains(lower, "eof"):
		return "unexpected EOF", CodeModelUpstreamUnavailable
	default:
		return "network error", CodeModelUpstreamUnavailable
	}
}
