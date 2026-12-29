package agent

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"

	"nofx/harness"
)

var (
	// Covers extra exchange credential labels not matched by harness.credentialPattern
	// (such as secret_key and access_key).
	extraCredentialPattern = regexp.MustCompile(`(?i)(secret[\s_-]*key|access[\s_-]*key|api[\s_-]*secret[\s_-]*key)["']?\s*[:=：]\s*["']?((?:[A-Za-z0-9+/=_.-]+\s+)*[A-Za-z0-9+/=_.-]{4,})["']?`)
	// Covers hyphenated/underscored bare sk-/pk- tokens (e.g. sk-proj-..., sk-ant-api03-...)
	// missed by harness.bareCredentialPattern without touching api_* identifiers.
	extraBareTokenPattern = regexp.MustCompile(`\b(?:sk|pk)[-_][A-Za-z0-9_-]{16,}\b`)
	// Bare 64-character hexadecimal secret (ticket 04 handoff to ticket 26).
	// RE2 has no lookbehind, so boundary characters are captured and checked.
	bareHex64Pattern = regexp.MustCompile(`(^|[^A-Za-z0-9_])([0-9a-fA-F]{64})($|[^A-Za-z0-9_])`)
)

type credSpan struct {
	start int
	end   int
	kind  harness.CredentialKind
}

func findExtraSpans(text string, skipRedacted bool) []credSpan {
	var spans []credSpan
	for _, m := range extraCredentialPattern.FindAllStringSubmatchIndex(text, -1) {
		val := text[m[4]:m[5]]
		if skipRedacted && strings.Contains(val, "[REDACTED:") {
			continue
		}
		if len(strings.Join(strings.Fields(val), "")) < 8 {
			continue
		}
		label := strings.ToLower(text[m[2]:m[3]])
		kind := harness.CredentialKindAPIKey
		if strings.Contains(label, "secret") {
			kind = harness.CredentialKindSecret
		}
		spans = append(spans, credSpan{start: m[4], end: m[5], kind: kind})
	}
	for _, loc := range extraBareTokenPattern.FindAllStringIndex(text, -1) {
		if overlapsCred(spans, loc[0], loc[1]) {
			continue
		}
		spans = append(spans, credSpan{start: loc[0], end: loc[1], kind: harness.CredentialKindAPIKey})
	}
	for _, m := range bareHex64Pattern.FindAllStringSubmatchIndex(text, -1) {
		start, end := m[4], m[5]
		if start >= 2 && (text[start-2:start] == "0x" || text[start-2:start] == "0X") {
			continue
		}
		if overlapsCred(spans, start, end) {
			continue
		}
		spans = append(spans, credSpan{start: start, end: end, kind: harness.CredentialKindSecret})
	}
	return spans
}

func applyCredSpans(base harness.CredentialScan, text string, spans []credSpan, seen map[harness.CredentialKind]bool) harness.CredentialScan {
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	var b strings.Builder
	last := 0
	for _, s := range spans {
		if s.start < last {
			continue
		}
		b.WriteString(text[last:s.start])
		b.WriteString("[REDACTED:" + string(s.kind) + "]")
		last = s.end
		if !seen[s.kind] {
			seen[s.kind] = true
			base.Kinds = append(base.Kinds, s.kind)
		}
	}
	b.WriteString(text[last:])
	base.Detected = true
	base.Redacted = b.String()
	return base
}

// ScanCredentials reuses harness.ScanCredentials and adds Telegram-side checks
// for secret_key/access_key labels, hyphenated sk-/pk- tokens (e.g. sk-proj-...),
// bare 64-hex exchange secrets, and JSON-decoded key/value pairs with escaped newlines.
func ScanCredentials(input string) harness.CredentialScan {
	scan := harness.ScanCredentials(input)
	seen := map[harness.CredentialKind]bool{}
	for _, k := range scan.Kinds {
		seen[k] = true
	}
	text := input
	if scan.Detected {
		text = scan.Redacted
	}
	if extra := findExtraSpans(text, scan.Detected); len(extra) > 0 {
		scan = applyCredSpans(scan, text, extra, seen)
	}
	if !scan.Detected && (strings.ContainsRune(input, '{') || strings.ContainsRune(input, '[')) {
		if jsonScan, ok := scanJSONCredentials(input); ok {
			return jsonScan
		}
	}
	return scan
}

func scanJSONCredentials(input string) (harness.CredentialScan, bool) {
	var parsed any
	if err := json.Unmarshal([]byte(input), &parsed); err != nil {
		return harness.CredentialScan{}, false
	}
	seen := map[harness.CredentialKind]bool{}
	var kinds []harness.CredentialKind
	addKinds := func(ks []harness.CredentialKind) {
		for _, k := range ks {
			if !seen[k] {
				seen[k] = true
				kinds = append(kinds, k)
			}
		}
	}
	redacted, found := redactJSONNode(parsed, addKinds)
	if !found {
		return harness.CredentialScan{}, false
	}
	raw, err := json.Marshal(redacted)
	if err != nil {
		return harness.CredentialScan{Detected: true, Kinds: kinds, Redacted: "[REDACTED:credential]"}, true
	}
	return harness.CredentialScan{Detected: true, Kinds: kinds, Redacted: string(raw)}, true
}

func redactJSONNode(v any, addKinds func([]harness.CredentialKind)) (any, bool) {
	switch val := v.(type) {
	case string:
		if s := scanPlainCredentials(val); s.Detected {
			addKinds(s.Kinds)
			return s.Redacted, true
		}
		return val, false
	case []any:
		found := false
		for i, item := range val {
			if next, hit := redactJSONNode(item, addKinds); hit {
				val[i] = next
				found = true
			}
		}
		return val, found
	case map[string]any:
		found := false
		for k, item := range val {
			if ks := scanPlainCredentials(k); ks.Detected {
				addKinds(ks.Kinds)
				found = true
			}
			if str, ok := item.(string); ok {
				if pair := scanPlainCredentials(k + "=" + str); pair.Detected {
					addKinds(pair.Kinds)
					val[k] = "[REDACTED:" + string(pair.Kinds[0]) + "]"
					found = true
					continue
				}
			}
			if next, hit := redactJSONNode(item, addKinds); hit {
				val[k] = next
				found = true
			}
		}
		return val, found
	default:
		return v, false
	}
}

func scanPlainCredentials(input string) harness.CredentialScan {
	scan := harness.ScanCredentials(input)
	seen := map[harness.CredentialKind]bool{}
	for _, k := range scan.Kinds {
		seen[k] = true
	}
	text := input
	if scan.Detected {
		text = scan.Redacted
	}
	if extra := findExtraSpans(text, scan.Detected); len(extra) > 0 {
		scan = applyCredSpans(scan, text, extra, seen)
	}
	return scan
}

func overlapsCred(spans []credSpan, start, end int) bool {
	for _, s := range spans {
		if start < s.end && end > s.start {
			return true
		}
	}
	return false
}

// ScanToolArgs inspects raw JSON text and decoded JSON key/value strings so
// escaped credentials (including \n and \uXXXX) inside tool arguments cannot bypass interception.
func ScanToolArgs(argsJSON string) harness.CredentialScan {
	if scan := ScanCredentials(argsJSON); scan.Detected {
		return scan
	}
	if jsonScan, ok := scanJSONCredentials(argsJSON); ok {
		return jsonScan
	}
	return harness.CredentialScan{}
}

// CredentialRedirectMessage guides users to the protected Exchange configuration
// entry without echoing any part of the intercepted credential.
func CredentialRedirectMessage(lang string) string {
	if strings.EqualFold(strings.TrimSpace(lang), "en") {
		return "Your message appears to contain an exchange API key, secret, or passphrase. For security, credentials are not accepted or stored in Telegram chat. Please enter them in the protected Exchange configuration page."
	}
	return "消息中包含交易所 API Key、Secret 或 Passphrase。为保障安全，Telegram 对话不会接收、记录或转发凭证内容，请前往 Web 端「交易所配置」页面通过受保护的表单填写。"
}
