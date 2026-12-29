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
	// Bare 64-character hexadecimal secret (ticket 04 handoff to ticket 26).
	// RE2 has no lookbehind, so boundary characters are captured and checked.
	bareHex64Pattern = regexp.MustCompile(`(^|[^A-Za-z0-9_])([0-9a-fA-F]{64})($|[^A-Za-z0-9_])`)
)

type credSpan struct {
	start int
	end   int
	kind  harness.CredentialKind
}

// ScanCredentials reuses harness.ScanCredentials and adds Telegram-side
// checks for secret_key/access_key labels and bare 64-hex exchange secrets.
func ScanCredentials(input string) harness.CredentialScan {
	scan := harness.ScanCredentials(input)
	var extra []credSpan
	for _, m := range extraCredentialPattern.FindAllStringSubmatchIndex(input, -1) {
		val := strings.Join(strings.Fields(input[m[4]:m[5]]), "")
		if len(val) < 8 {
			continue
		}
		label := strings.ToLower(input[m[2]:m[3]])
		kind := harness.CredentialKindAPIKey
		if strings.Contains(label, "secret") {
			kind = harness.CredentialKindSecret
		}
		extra = append(extra, credSpan{start: m[4], end: m[5], kind: kind})
	}
	for _, m := range bareHex64Pattern.FindAllStringSubmatchIndex(input, -1) {
		start, end := m[4], m[5]
		if start >= 2 && (input[start-2:start] == "0x" || input[start-2:start] == "0X") {
			continue
		}
		if overlapsCred(extra, start, end) {
			continue
		}
		extra = append(extra, credSpan{start: start, end: end, kind: harness.CredentialKindSecret})
	}
	if len(extra) == 0 {
		return scan
	}

	sort.Slice(extra, func(i, j int) bool { return extra[i].start < extra[j].start })
	seen := map[harness.CredentialKind]bool{}
	for _, k := range scan.Kinds {
		seen[k] = true
	}

	base := input
	if scan.Detected {
		// Re-run redaction over already-redacted text for any extra spans that
		// survived harness.ScanCredentials (e.g. secret_key or bare 64-hex).
		return scanExtraOnly(scan, seen)
	}
	var b strings.Builder
	last := 0
	for _, s := range extra {
		if s.start < last {
			continue
		}
		b.WriteString(base[last:s.start])
		b.WriteString("[REDACTED:" + string(s.kind) + "]")
		last = s.end
		if !seen[s.kind] {
			seen[s.kind] = true
			scan.Kinds = append(scan.Kinds, s.kind)
		}
	}
	b.WriteString(base[last:])
	scan.Detected = true
	scan.Redacted = b.String()
	return scan
}

func scanExtraOnly(base harness.CredentialScan, seen map[harness.CredentialKind]bool) harness.CredentialScan {
	text := base.Redacted
	// Apply label and bare-hex replacements directly on base.Redacted so values
	// already replaced with [REDACTED:...] are untouched.
	var rem []credSpan
	for _, m := range extraCredentialPattern.FindAllStringSubmatchIndex(text, -1) {
		val := text[m[4]:m[5]]
		if strings.Contains(val, "[REDACTED:") || len(strings.Join(strings.Fields(val), "")) < 8 {
			continue
		}
		label := strings.ToLower(text[m[2]:m[3]])
		kind := harness.CredentialKindAPIKey
		if strings.Contains(label, "secret") {
			kind = harness.CredentialKindSecret
		}
		rem = append(rem, credSpan{start: m[4], end: m[5], kind: kind})
	}
	for _, m := range bareHex64Pattern.FindAllStringSubmatchIndex(text, -1) {
		start, end := m[4], m[5]
		if start >= 2 && (text[start-2:start] == "0x" || text[start-2:start] == "0X") {
			continue
		}
		if overlapsCred(rem, start, end) {
			continue
		}
		rem = append(rem, credSpan{start: start, end: end, kind: harness.CredentialKindSecret})
	}
	if len(rem) == 0 {
		return base
	}
	sort.Slice(rem, func(i, j int) bool { return rem[i].start < rem[j].start })
	var b strings.Builder
	last := 0
	for _, s := range rem {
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
	base.Redacted = b.String()
	base.Detected = true
	return base
}

func overlapsCred(spans []credSpan, start, end int) bool {
	for _, s := range spans {
		if start < s.end && end > s.start {
			return true
		}
	}
	return false
}

// ScanToolArgs inspects both raw JSON text and decoded JSON string values so
// escaped credentials inside tool arguments cannot bypass interception.
func ScanToolArgs(argsJSON string) harness.CredentialScan {
	if scan := ScanCredentials(argsJSON); scan.Detected {
		return scan
	}
	var parsed any
	if err := json.Unmarshal([]byte(argsJSON), &parsed); err != nil {
		return harness.CredentialScan{}
	}
	var vals []string
	collectStrings(parsed, &vals)
	for _, v := range vals {
		if scan := ScanCredentials(v); scan.Detected {
			return scan
		}
	}
	return harness.CredentialScan{}
}

func collectStrings(v any, out *[]string) {
	switch val := v.(type) {
	case string:
		*out = append(*out, val)
	case []any:
		for _, item := range val {
			collectStrings(item, out)
		}
	case map[string]any:
		for k, item := range val {
			*out = append(*out, k)
			collectStrings(item, out)
		}
	}
}

// CredentialRedirectMessage guides users to the protected Exchange configuration
// entry without echoing any part of the intercepted credential.
func CredentialRedirectMessage(lang string) string {
	if strings.EqualFold(strings.TrimSpace(lang), "en") {
		return "Your message appears to contain an exchange API key, secret, or passphrase. For security, credentials are not accepted or stored in Telegram chat. Please enter them in the protected Exchange configuration page."
	}
	return "消息中包含交易所 API Key、Secret 或 Passphrase。为保障安全，Telegram 对话不会接收、记录或转发凭证内容，请前往 Web 端「交易所配置」页面通过受保护的表单填写。"
}
