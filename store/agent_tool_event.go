package store

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"

	"nofx/harness"
)

// AgentAccountChoice is the 5-field whitelist for account clarification choices.
type AgentAccountChoice struct {
	ExchangeID  string `json:"exchange_id"`
	Exchange    string `json:"exchange"`
	Name        string `json:"name"`
	AccountName string `json:"account_name"`
	Testnet     bool   `json:"testnet"`
}

var agentToolKindByName = map[string]string{
	"get_preferences":              "preferences",
	"manage_preferences":           "preferences_write",
	"get_backend_logs":             "backend_logs",
	"get_workspace_summary":        "workspace_summary",
	"query_trader_evidence":        "trader_evidence",
	"get_trader_protection_status": "protection_status",
	"get_trader_memory":            "trader_memory",
	"get_decisions":                "decisions",
	"get_exchange_configs":         "exchange_query",
	"manage_exchange_config":       "exchange_write",
	"get_model_configs":            "model_query",
	"manage_model_config":          "model_write",
	"get_strategies":               "strategy_query",
	"manage_strategy":              "strategy_write",
	"draft_strategy_action":        "strategy_write",
	"manage_trader":                "trader_write",
	"draft_trader_action":          "trader_write",
	"search_stock":                 "stock_search",
	"execute_trade":                "trade_execute",
	"draft_manual_trade":           "trade_draft",
	"analyze_trade_setup":          "trade_analysis",
	"get_order_book_and_flow":      "order_book_flow",
	"simulate_trade_plan":          "trade_simulation",
	"get_market_reference":         "market_reference",
	"get_market_intelligence":      "market_intelligence",
	"manage_watchpoints":           "watchpoints_write",
	"manage_watchlist":             "watchlist_write",
	"get_positions":                "positions",
	"get_balance":                  "balance",
	"get_market_price":             "market_price",
	"get_market_snapshot":          "market_snapshot",
	"get_kline":                    "kline",
	"get_trade_history":            "trade_history",
	"get_candidate_coins":          "candidate_coins",
	"get_watchlist":                "watchlist",
}

var agentToolKnownKinds = func() map[string]bool {
	m := map[string]bool{"other": true}
	for _, k := range agentToolKindByName {
		m[k] = true
	}
	return m
}()

// AgentToolKindForName maps internal function names to stable semantic UI kinds.
func AgentToolKindForName(name string) string {
	name = strings.TrimSpace(name)
	if k, ok := agentToolKindByName[name]; ok {
		return k
	}
	return "other"
}

// IsAgentToolKindKnown reports whether kind is a registered semantic tool kind.
func IsAgentToolKindKnown(kind string) bool {
	return agentToolKnownKinds[strings.TrimSpace(kind)]
}

// IsMutatingAgentToolKind reports whether a semantic kind represents a state-changing tool.
func IsMutatingAgentToolKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case "trader_write", "strategy_write", "exchange_write", "model_write", "trade_execute", "watchpoints_write":
		return true
	}
	return false
}

// HasBusinessErrorJSON reports whether a tool business result object carries a
// non-empty "error" rejection field (independent of transport OK=true).
func HasBusinessErrorJSON(v any) bool {
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		return false
	}
	raw, exists := m["error"]
	if !exists || raw == nil {
		return false
	}
	switch val := raw.(type) {
	case string:
		return strings.TrimSpace(val) != ""
	case bool:
		return val
	case map[string]any:
		return len(val) > 0
	case []any:
		return len(val) > 0
	default:
		return true
	}
}

var (
	toolUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	toolHexRe  = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

func toolSafeIdentifier(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = harness.ScanCredentials(s).Redacted
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	r := []rune(s)
	if maxRunes > 0 && len(r) > maxRunes {
		s = string(r[:maxRunes])
	}
	return strings.TrimSpace(s)
}

func toolSafeShortLabel(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = harness.ScanCredentials(s).Redacted
	r := []rune(s)
	if maxRunes > 0 && len(r) > maxRunes {
		s = string(r[:maxRunes])
	}
	s = strings.TrimSpace(s)
	if toolUUIDRe.MatchString(s) || toolHexRe.MatchString(s) {
		return ""
	}
	return s
}

func parseToolBizObject(v any) map[string]any {
	switch val := v.(type) {
	case map[string]any:
		return val
	case string:
		s := strings.TrimSpace(val)
		if s == "" || (s[0] != '{' && s[0] != '[') {
			return nil
		}
		var m map[string]any
		if json.Unmarshal([]byte(s), &m) == nil {
			return m
		}
	}
	return nil
}

func extractToolAccountChoices(biz map[string]any) []AgentAccountChoice {
	if biz == nil {
		return nil
	}
	rawAccounts, ok := biz["accounts"].([]any)
	if !ok || len(rawAccounts) == 0 {
		return nil
	}
	out := make([]AgentAccountChoice, 0, len(rawAccounts))
	for _, item := range rawAccounts {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		exID, _ := m["exchange_id"].(string)
		exID = strings.TrimSpace(exID)
		if exID == "" {
			continue
		}
		exType, _ := m["exchange"].(string)
		name, _ := m["name"].(string)
		accName, _ := m["account_name"].(string)
		testnet, _ := m["testnet"].(bool)
		cleanExID := toolSafeIdentifier(exID, 64)
		if cleanExID == "" {
			continue
		}
		out = append(out, AgentAccountChoice{
			ExchangeID:  cleanExID,
			Exchange:    toolSafeShortLabel(exType, 40),
			Name:        toolSafeShortLabel(name, 80),
			AccountName: toolSafeShortLabel(accName, 80),
			Testnet:     testnet,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func validAgentToolState(s string) bool {
	switch s {
	case "running", "completed", "failed", "unknown", "pending_confirmation":
		return true
	}
	return false
}

// NormalizeAgentToolEventPayload converts raw tool_granted/tool_result payloads
// to the v2 boundary shape {call_id, kind, state, target_label?, account_choices?}.
// It returns (raw, false) for non-tool event types and always produces valid JSON
// for tool events so persistence and replay can never wedge on poison payloads.
func NormalizeAgentToolEventPayload(eventType string, raw []byte) ([]byte, bool) {
	if eventType != "tool_granted" && eventType != "tool_result" {
		return raw, false
	}
	fallback := func() []byte {
		b, _ := json.Marshal(map[string]any{"call_id": "", "kind": "other", "state": "unknown"})
		return b
	}
	in := map[string]any{}
	if err := json.Unmarshal(raw, &in); err != nil || in == nil {
		return fallback(), true
	}
	callID, _ := in["call_id"].(string)
	out := map[string]any{"call_id": callID}

	name, _ := in["name"].(string)
	inKind, _ := in["kind"].(string)
	kind := ""
	if strings.TrimSpace(name) != "" {
		kind = AgentToolKindForName(name)
	} else if IsAgentToolKindKnown(inKind) {
		kind = inKind
	} else {
		kind = "other"
	}
	out["kind"] = kind

	biz := parseToolBizObject(in["result"])
	if biz == nil {
		biz = in
	}

	_, hasName := in["name"]
	_, hasResult := in["result"]
	_, hasArgs := in["args"]
	_, hasOK := in["ok"]
	isNormalized := !hasName && !hasResult && !hasArgs && !hasOK

	state := "unknown"
	if isNormalized {
		if s, ok := in["state"].(string); ok && validAgentToolState(s) {
			state = s
		}
	} else {
		status, _ := biz["status"].(string)
		switch {
		case status == "pending_confirmation" && biz["pending_action"] != false:
			state = "pending_confirmation"
		case HasBusinessErrorJSON(biz) || HasBusinessErrorJSON(in):
			state = "failed"
		case status == "account_clarification_required" && biz["requires_account_selection"] == true:
			state = "completed"
		case eventType == "tool_granted":
			state = "running"
		case hasOK:
			if b, ok := in["ok"].(bool); ok {
				if b {
					state = "completed"
				} else {
					state = "failed"
				}
			} else {
				state = "unknown"
			}
		default:
			state = "unknown"
		}
	}
	out["state"] = state

	targetLabel, _ := in["target_label"].(string)
	if strings.TrimSpace(targetLabel) == "" {
		for _, k := range []string{"trader_name", "strategy_name", "symbol", "account_name"} {
			if s, ok := biz[k].(string); ok && strings.TrimSpace(s) != "" {
				targetLabel = s
				break
			}
		}
	}
	if tl := toolSafeShortLabel(targetLabel, 80); tl != "" {
		out["target_label"] = tl
	}
	var choices []AgentAccountChoice
	if isNormalized {
		if arr, ok := in["account_choices"].([]any); ok {
			choices = extractToolAccountChoices(map[string]any{"accounts": arr})
		}
	} else if state == "completed" || state == "pending_confirmation" {
		choices = extractToolAccountChoices(biz)
	}
	if len(choices) > 0 {
		out["account_choices"] = choices
	}
	b, err := json.Marshal(out)
	if err != nil {
		return fallback(), true
	}
	return b, true
}
