package harness

import (
	"regexp"
	"sort"
	"strings"
)

// CredentialKind classifies a detected credential pattern.
type CredentialKind string

const (
	CredentialKindAPIKey     CredentialKind = "api_key"
	CredentialKindSecret     CredentialKind = "secret"
	CredentialKindPassphrase CredentialKind = "passphrase"
)

// CredentialScan is the pure result of scanning user input.
type CredentialScan struct {
	Detected bool
	Kinds    []CredentialKind
	Redacted string
}

var (
	credentialPattern     = regexp.MustCompile(`(?i)(api[\s_-]*key|api[\s_-]*secret|secret|passphrase|private[\s_-]*key)["']?\s*[:=：]\s*["']?((?:[A-Za-z0-9+/=_.-]+\s+)*[A-Za-z0-9+/=_.-]{4,})["']?`)
	bareCredentialPattern = regexp.MustCompile(`\b(?:sk|pk|api)[-_][A-Za-z0-9]{16,}\b`)
)

type credentialMatch struct {
	start int
	end   int
	kind  CredentialKind
}

// ScanCredentials detects exchange key, secret and passphrase patterns in
// plain text and across line/whitespace fragments. It is pure so the Telegram
// entry can reuse the same interception later.
func ScanCredentials(input string) CredentialScan {
	scan := CredentialScan{Redacted: input}
	var matches []credentialMatch
	for _, m := range credentialPattern.FindAllStringSubmatchIndex(input, -1) {
		label := strings.ToLower(input[m[2]:m[3]])
		value := strings.Join(strings.Fields(input[m[4]:m[5]]), "")
		if len(value) < 8 {
			continue
		}
		matches = append(matches, credentialMatch{start: m[4], end: m[5], kind: kindForLabel(label)})
	}
	for _, loc := range bareCredentialPattern.FindAllStringIndex(input, -1) {
		if overlaps(matches, loc[0], loc[1]) {
			continue
		}
		matches = append(matches, credentialMatch{start: loc[0], end: loc[1], kind: CredentialKindAPIKey})
	}
	if len(matches) == 0 {
		return scan
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].start < matches[j].start })
	var b strings.Builder
	last := 0
	seen := map[CredentialKind]bool{}
	for _, m := range matches {
		if m.start < last {
			continue
		}
		b.WriteString(input[last:m.start])
		b.WriteString("[REDACTED:" + string(m.kind) + "]")
		last = m.end
		if !seen[m.kind] {
			seen[m.kind] = true
			scan.Kinds = append(scan.Kinds, m.kind)
		}
	}
	b.WriteString(input[last:])
	scan.Detected = true
	scan.Redacted = b.String()
	return scan
}

func kindForLabel(label string) CredentialKind {
	switch {
	case strings.Contains(label, "passphrase"):
		return CredentialKindPassphrase
	case strings.Contains(label, "secret"):
		return CredentialKindSecret
	default:
		return CredentialKindAPIKey
	}
}

func overlaps(matches []credentialMatch, start, end int) bool {
	for _, m := range matches {
		if start < m.end && end > m.start {
			return true
		}
	}
	return false
}

// CredentialDetectedError routes the user to the protected configuration entry
// without echoing the detected value.
type CredentialDetectedError struct {
	Kinds []CredentialKind
}

func (e *CredentialDetectedError) Error() string {
	return "harness: credential-like input detected; use the protected exchange configuration page"
}
