package harness

import (
	"encoding/json"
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
	credentialPattern      = regexp.MustCompile(`(?i)(api[\s_-]*secret[\s_-]*key|api[\s_-]*key|api[\s_-]*secret|secret[\s_-]*key|access[\s_-]*key|secret|passphrase|private[\s_-]*key)["']?\s*[:=：]\s*["']?((?:[A-Za-z0-9+/=_.-]+\s+)*[A-Za-z0-9+/=_.-]{4,})["']?`)
	bareCredentialPattern  = regexp.MustCompile(`\b(?:sk|pk|api)[-_][A-Za-z0-9]{16,}\b`)
	bareHyphenTokenPattern = regexp.MustCompile(`\b(?:sk|pk)[-_][A-Za-z0-9_-]{16,}\b`)
	// RE2 has no lookbehind, so boundary characters are captured and checked.
	bareHex64Pattern = regexp.MustCompile(`(^|[^A-Za-z0-9_])([0-9a-fA-F]{64})($|[^A-Za-z0-9_])`)
)

// internalDigestKeys holds exact structured metadata field names emitted by
// trusted backend tool results that legitimately carry 64-character SHA-256 hex digests.
// account_key is DeriveAccountKey's SHA-256 account identity digest (an object reference
// emitted by read-only tools, never an API secret). Generic "digest" and user-facing
// ScanCredentials intentionally have no exemption.
var internalDigestKeys = map[string]bool{
	"object_digest":    true,
	"parameter_digest": true,
	"model_revision":   true,
	"request_digest":   true,
	"payload_digest":   true,
	"content_digest":   true,
	"account_key":      true,
}

// correlationEnvelopeKeys exempts only bare 64-hex values under the exact correlation
// key "call_id" inside Harness event JSON envelopes. Labelled/sk- credential patterns
// and all other fields (args, result, text) remain fully scanned. ScanCredentials
// never uses this map.
var correlationEnvelopeKeys = map[string]bool{
	"call_id": true,
}

func scanCorrelationEnvelopeJSON(input string) CredentialScan {
	return scanCredentials(input, correlationEnvelopeKeys)
}

type credentialMatch struct {
	start int
	end   int
	kind  CredentialKind
}

// ScanCredentials detects API keys (including hyphenated sk-proj-/sk-ant-
// tokens), secrets (including secret_key/access_key/api_secret_key and bare
// 64-hex exchange secrets), passphrases, line-split fragments, and escaped
// credentials inside JSON payloads.
func ScanCredentials(input string) CredentialScan {
	return scanCredentials(input, nil)
}

// ScanToolResultJSON scans a trusted backend tool result payload, allowing
// structured SHA-256 metadata keys emitted by backend tools (e.g.
// parameter_digest, object_digest, model_revision) while still flagging bare
// 64-hex values under generic keys such as "digest".
func ScanToolResultJSON(input string) CredentialScan {
	return scanCredentials(input, internalDigestKeys)
}

func scanCredentials(input string, safeKeys map[string]bool) CredentialScan {
	trimmed := strings.TrimSpace(input)
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		if jsonScan, handled := scanJSONCredentials(input, 0, safeKeys); handled {
			if jsonScan.Detected {
				return jsonScan
			}
			return CredentialScan{Redacted: input}
		}
	}
	return scanPlainCredentials(input, true)
}

func scanPlainCredentials(input string, checkHex64 bool) CredentialScan {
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
	for _, loc := range bareHyphenTokenPattern.FindAllStringIndex(input, -1) {
		if overlaps(matches, loc[0], loc[1]) {
			continue
		}
		matches = append(matches, credentialMatch{start: loc[0], end: loc[1], kind: CredentialKindAPIKey})
	}
	if checkHex64 {
		for _, m := range bareHex64Pattern.FindAllStringSubmatchIndex(input, -1) {
			start, end := m[4], m[5]
			if start >= 2 && (input[start-2:start] == "0x" || input[start-2:start] == "0X") {
				continue
			}
			if overlaps(matches, start, end) {
				continue
			}
			matches = append(matches, credentialMatch{start: start, end: end, kind: CredentialKindSecret})
		}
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

const maxJSONScanDepth = 4

func scanJSONCredentials(input string, depth int, safeKeys map[string]bool) (CredentialScan, bool) {
	if depth > maxJSONScanDepth {
		return CredentialScan{}, false
	}
	var parsed any
	if err := json.Unmarshal([]byte(input), &parsed); err != nil {
		return CredentialScan{}, false
	}
	seen := map[CredentialKind]bool{}
	var kinds []CredentialKind
	addKinds := func(ks []CredentialKind) {
		for _, k := range ks {
			if !seen[k] {
				seen[k] = true
				kinds = append(kinds, k)
			}
		}
	}
	redacted, found := redactJSONNode(parsed, "", depth, safeKeys, addKinds)
	if !found {
		return CredentialScan{}, true
	}
	raw, err := json.Marshal(redacted)
	if err != nil {
		return CredentialScan{Detected: true, Kinds: kinds, Redacted: "[REDACTED:credential]"}, true
	}
	return CredentialScan{Detected: true, Kinds: kinds, Redacted: string(raw)}, true
}

func redactJSONNode(v any, key string, depth int, safeKeys map[string]bool, addKinds func([]CredentialKind)) (any, bool) {
	switch val := v.(type) {
	case string:
		trimmed := strings.TrimSpace(val)
		if depth < maxJSONScanDepth && len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
			if nested, handled := scanJSONCredentials(val, depth+1, safeKeys); handled {
				if nested.Detected {
					addKinds(nested.Kinds)
					return nested.Redacted, true
				}
				return val, false
			}
		}
		checkHex64 := !safeKeys[strings.ToLower(strings.TrimSpace(key))]
		if s := scanPlainCredentials(val, checkHex64); s.Detected {
			addKinds(s.Kinds)
			return s.Redacted, true
		}
		return val, false
	case []any:
		found := false
		for i, item := range val {
			if next, hit := redactJSONNode(item, "", depth, safeKeys, addKinds); hit {
				val[i] = next
				found = true
			}
		}
		return val, found
	case map[string]any:
		found := false
		var keyRenames [][2]string
		for k, item := range val {
			if ks := scanPlainCredentials(k, true); ks.Detected {
				addKinds(ks.Kinds)
				keyRenames = append(keyRenames, [2]string{k, ks.Redacted})
				found = true
			}
			if str, ok := item.(string); ok {
				checkHex64 := !safeKeys[strings.ToLower(strings.TrimSpace(k))]
				if pair := scanPlainCredentials(k+"="+str, checkHex64); pair.Detected {
					addKinds(pair.Kinds)
					val[k] = "[REDACTED:" + string(pair.Kinds[0]) + "]"
					found = true
					continue
				}
			}
			if next, hit := redactJSONNode(item, k, depth, safeKeys, addKinds); hit {
				val[k] = next
				found = true
			}
		}
		for _, rename := range keyRenames {
			v := val[rename[0]]
			delete(val, rename[0])
			val[rename[1]] = v
		}
		return val, found
	default:
		return v, false
	}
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
