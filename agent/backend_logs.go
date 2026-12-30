package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"nofx/mcp"
	"nofx/store"
)

var (
	backendLogTraderTagRe = regexp.MustCompile(`(?:^|[\s\[])trader_id=([^\s\]]+)`)
	backendLogUserTagRe   = regexp.MustCompile(`(?:^|[\s\[])user_id=([^\s\]]+)`)
	backendLogBracketTag  = regexp.MustCompile(`\s*\[[^\[\]]*trader_id=[^\[\]]*\]`)
	backendLogBareTagRe   = regexp.MustCompile(`\s*\b(?:trader_id|trader_name|user_id)=[^\s\]]+`)
	spaceRunRe            = regexp.MustCompile(`[ \t]{2,}`)
	apiUpstreamStatusRe   = regexp.MustCompile(`(?:API (?:returned )?error|API返回错误) \(status (\d+)\):\s*`)
	rawBodyTailRe         = regexp.MustCompile(`(?i)(?:—\s*)?(?:response body|response_body|raw body|raw response|upstream response|body)\s*[:=]\s*(.*)$`)
	legacyUpstreamTextRe  = regexp.MustCompile(`(?i)\b(Anthropic stream error|Responses API request failed|Responses API stream error|Responses API stream failed|Responses API error|gateway error|(?:OpenAI|Anthropic|Claude|DeepSeek|Gemini|Qwen|Kimi|Grok|MiniMax)(?:\s+(?:Chat Completions|Responses|Messages))?\s+API error)\s*[:：]\s*(.*)$`)
	urlInLogRe            = regexp.MustCompile(`https?://[^\s\]"'<>]+`)
	ipPortInLogRe         = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}:\d+\b`)
	hostLogPathRe         = regexp.MustCompile(`(?:[^\s:"']*/)*data/nofx_[^\s:"']*\.log|(?:[^\s:"']*/)*nofx_\d{8}\.log`)
	internalFieldKVRe     = regexp.MustCompile(`\b(?:desired_state|runtime_status|is_running)=[^\s\]]+\s*`)
)

func latestBackendLogFilePath() string {
	matches, err := filepath.Glob(filepath.Join("data", "nofx_*.log"))
	if err != nil || len(matches) == 0 {
		return ""
	}
	sort.Strings(matches)
	return matches[len(matches)-1]
}

func isBackendErrorLikeLogLine(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "[erro]") ||
		strings.Contains(lower, " panic") ||
		strings.Contains(lower, "🔥") ||
		strings.Contains(lower, "❌") ||
		strings.Contains(lower, " failed") ||
		strings.Contains(lower, " error") ||
		strings.Contains(lower, "invalid ")
}

func tagValuesMatchExactly(re *regexp.Regexp, line, want string, required bool) bool {
	matches := re.FindAllStringSubmatch(line, -1)
	if len(matches) == 0 {
		return !required
	}
	for _, m := range matches {
		if strings.Trim(m[1], `"'`) != want {
			return false
		}
	}
	return true
}

func backendLogLineOwnedBy(line, uid, traderID string) bool {
	return tagValuesMatchExactly(backendLogTraderTagRe, line, traderID, true) &&
		tagValuesMatchExactly(backendLogUserTagRe, line, uid, false)
}

// jsonObjectSpanEnd returns the offset just past the outermost '}' matching
// s[start] ('{'), skipping braces inside JSON strings; -1 if unclosed.
func jsonObjectSpanEnd(s string, start int) int {
	depth := 0
	inStr := false
	esc := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

func isUpstreamBodyMap(m map[string]any) bool {
	for _, k := range []string{"error", "message", "type", "code", "choices", "output"} {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func stripStatusUpstreamErrors(line string) string {
	var b strings.Builder
	rest := line
	for {
		loc := apiUpstreamStatusRe.FindStringSubmatchIndex(rest)
		if loc == nil {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:loc[0]])
		statusStr := rest[loc[2]:loc[3]]
		status, err := strconv.Atoi(statusStr)
		if err != nil {
			b.WriteString(rest[loc[0]:loc[1]])
			rest = rest[loc[1]:]
			continue
		}
		label := "API returned error (status " + statusStr + "): "
		bodyStart := loc[1]
		if bodyStart < len(rest) && rest[bodyStart] == '{' {
			if end := jsonObjectSpanEnd(rest, bodyStart); end > bodyStart {
				span := rest[bodyStart:end]
				var m map[string]any
				if json.Unmarshal([]byte(span), &m) == nil && m != nil {
					code := mcp.NewUpstreamErrorFromBody(status, []byte(span)).Code
					b.WriteString(label + code + " [upstream response stripped]")
					rest = rest[end:]
					continue
				}
			}
		}
		// Non-JSON or truncated body after a status header: raw body runs to EOL.
		code := mcp.NewUpstreamErrorFromBody(status, []byte(rest[bodyStart:])).Code
		b.WriteString(label + code + " [upstream body stripped]")
		break
	}
	return b.String()
}

func stripUpstreamJSONObjects(line string) string {
	var b strings.Builder
	i := 0
	for i < len(line) {
		rel := strings.IndexByte(line[i:], '{')
		if rel < 0 {
			b.WriteString(line[i:])
			break
		}
		start := i + rel
		b.WriteString(line[i:start])
		end := jsonObjectSpanEnd(line, start)
		if end < 0 {
			b.WriteString(line[start:])
			break
		}
		span := line[start:end]
		var m map[string]any
		if err := json.Unmarshal([]byte(span), &m); err == nil && m != nil && isUpstreamBodyMap(m) {
			b.WriteString("[upstream response stripped]")
		} else {
			b.WriteString(span)
		}
		i = end
	}
	return b.String()
}

func sanitizeBackendLogSummary(line string) string {
	line = stripStatusUpstreamErrors(line)
	line = stripUpstreamJSONObjects(line)
	line = rawBodyTailRe.ReplaceAllStringFunc(line, func(m string) string {
		idx := rawBodyTailRe.FindStringSubmatchIndex(m)
		if strings.HasPrefix(strings.TrimSpace(m[idx[2]:idx[3]]), "[upstream ") {
			return m
		}
		return strings.TrimRight(m[:idx[2]], " \t") + " [upstream response stripped]"
	})
	line = legacyUpstreamTextRe.ReplaceAllStringFunc(line, func(m string) string {
		idx := legacyUpstreamTextRe.FindStringSubmatchIndex(m)
		if strings.HasPrefix(strings.TrimSpace(m[idx[4]:idx[5]]), "[upstream ") {
			return m
		}
		return m[idx[2]:idx[3]] + ": [upstream error stripped]"
	})
	line = internalFieldKVRe.ReplaceAllString(line, "")
	line = urlInLogRe.ReplaceAllString(line, "[endpoint]")
	line = ipPortInLogRe.ReplaceAllString(line, "[endpoint]")
	line = hostLogPathRe.ReplaceAllString(line, "[log source]")
	line = backendLogBracketTag.ReplaceAllString(line, " ")
	line = backendLogBareTagRe.ReplaceAllString(line, " ")
	line = spaceRunRe.ReplaceAllString(line, " ")
	return safeProposalContextText(strings.TrimSpace(line), 400)
}

func backendLogsUnverifiableJSON(payload map[string]any) string {
	payload["unverifiable"] = true
	if _, ok := payload["entries"]; !ok {
		payload["entries"] = []string{}
	}
	if _, ok := payload["count"]; !ok {
		payload["count"] = 0
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func (a *Agent) resolveBackendLogTrader(ctx context.Context, storeUserID, explicitTraderID, explicitTraderName string) (*store.Trader, string, bool) {
	uid := strings.TrimSpace(storeUserID)
	if uid == "" {
		return nil, "backend logs unverifiable: authenticated user identity is missing", false
	}
	lookupOwned := func(traderID string) (*store.Trader, bool) {
		traderCfg, err := a.store.Trader().GetByID(strings.TrimSpace(traderID))
		if err != nil || traderCfg == nil || strings.TrimSpace(traderCfg.UserID) != uid {
			return nil, false
		}
		return traderCfg, true
	}
	if traderID := strings.TrimSpace(explicitTraderID); traderID != "" {
		if traderCfg, ok := lookupOwned(traderID); ok {
			return traderCfg, "", true
		}
		return nil, "backend logs unverifiable: trader ownership could not be verified for the current user", false
	}
	if strings.TrimSpace(explicitTraderName) != "" {
		return nil, "backend logs unverifiable: lookup by trader_name is not supported; an exact trader_id owned by the current user is required", false
	}
	if wc := WorkspaceContextFromContext(ctx); wc != nil && strings.TrimSpace(wc.TraderID) != "" {
		if traderCfg, ok := lookupOwned(wc.TraderID); ok {
			return traderCfg, "", true
		}
		return nil, "backend logs unverifiable: workspace focus trader ownership could not be verified for the current user", false
	}
	traders, err := a.store.Trader().List(uid)
	if err != nil {
		return nil, "backend logs unverifiable: failed to list traders for ownership verification", false
	}
	if len(traders) > 1 {
		return nil, "backend logs unverifiable: multiple traders exist without an explicit trader_id or verified workspace focus; refusing to guess or match by name", false
	}
	if len(traders) == 1 && traders[0] != nil && strings.TrimSpace(traders[0].UserID) == uid {
		return traders[0], "", true
	}
	if len(traders) == 0 {
		return nil, "backend logs unverifiable: no traders configured for the current user", false
	}
	return nil, "backend logs unverifiable: trader ownership could not be verified for the current user", false
}

func (a *Agent) toolGetBackendLogs(ctx context.Context, storeUserID, argsJSON string) string {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return marshalToolError("tool cancelled: context canceled")
		}
	}
	var args struct {
		TraderID   string `json:"trader_id"`
		TraderName string `json:"trader_name"`
		Limit      int    `json:"limit"`
		ErrorsOnly *bool  `json:"errors_only"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return marshalToolError("invalid arguments for get_backend_logs")
		}
	}
	errorsOnly := true
	if args.ErrorsOnly != nil {
		errorsOnly = *args.ErrorsOnly
	}
	if a.store == nil {
		return backendLogsUnverifiableJSON(map[string]any{
			"error": "backend logs unverifiable: store is unavailable", "errors_only": errorsOnly,
		})
	}
	traderCfg, reason, ok := a.resolveBackendLogTrader(ctx, storeUserID, args.TraderID, args.TraderName)
	if !ok {
		return backendLogsUnverifiableJSON(map[string]any{
			"error": reason, "ownership_verified": false, "errors_only": errorsOnly,
		})
	}

	path := latestBackendLogFilePath()
	if path == "" {
		return backendLogsUnverifiableJSON(map[string]any{
			"error":              "backend logs unverifiable: no readable backend log file is available",
			"ownership_verified": true,
			"errors_only":        errorsOnly,
		})
	}
	file, err := os.Open(path)
	if err != nil {
		return backendLogsUnverifiableJSON(map[string]any{
			"error":              "backend logs unverifiable: backend log source could not be read",
			"ownership_verified": true,
			"errors_only":        errorsOnly,
		})
	}
	defer file.Close()

	limit := args.Limit
	if limit <= 0 {
		limit = 30
	}
	if limit > 200 {
		limit = 200
	}

	ownedEntries := make([]string, 0, limit)
	untaggedRelated := false
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if backendLogLineOwnedBy(line, strings.TrimSpace(storeUserID), traderCfg.ID) {
			if errorsOnly && !isBackendErrorLikeLogLine(line) {
				continue
			}
			summary := sanitizeBackendLogSummary(line)
			if summary != "" {
				ownedEntries = append(ownedEntries, summary)
			}
			continue
		}
		if strings.Contains(line, traderCfg.ID) ||
			(traderCfg.Name != "" && strings.Contains(line, traderCfg.Name)) {
			untaggedRelated = true
		}
	}
	if err := scanner.Err(); err != nil {
		return backendLogsUnverifiableJSON(map[string]any{
			"error":              "backend logs unverifiable: backend log scan failed before completion",
			"ownership_verified": true,
			"errors_only":        errorsOnly,
		})
	}

	if len(ownedEntries) == 0 && untaggedRelated {
		return backendLogsUnverifiableJSON(map[string]any{
			"trader_id":          traderCfg.ID,
			"ownership_verified": false,
			"error":              "backend log ownership unverifiable: related log lines lack structured user_id + trader_id ownership tags; refusing name or substring matching",
			"errors_only":        errorsOnly,
		})
	}
	if len(ownedEntries) > limit {
		ownedEntries = ownedEntries[len(ownedEntries)-limit:]
	}
	result, _ := json.Marshal(map[string]any{
		"trader_id":          traderCfg.ID,
		"trader_name":        traderCfg.Name,
		"ownership_verified": true,
		"unverifiable":       false,
		"entries":            ownedEntries,
		"count":              len(ownedEntries),
		"errors_only":        errorsOnly,
	})
	return string(result)
}
