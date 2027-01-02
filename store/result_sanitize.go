package store

import (
	"encoding/json"
	"strings"
	"unicode"

	"nofx/harness"
)

var safeProposalCodes = map[string]bool{
	"ACCOUNT_BUSY":                 true,
	"HANDOVER_REQUIRED":            true,
	"ACCOUNT_HANDOFF_REQUIRED":     true,
	"ACCOUNT_IDENTITY_UNVERIFIED":  true,
	"ACCOUNT_IDENTITY_UNSUPPORTED": true,
	"ACCOUNT_LOCK_UNAVAILABLE":     true,
	"ACCOUNT_STATE_UNAVAILABLE":    true,
	"PROPOSAL_EXECUTION_FAILED":    true,
	"PROPOSAL_STALE":               true,
	"PROPOSAL_ALREADY_RESOLVED":    true,
	"PROPOSAL_EXPIRED":             true,
	"PROPOSAL_INVALID_OPTION":      true,
	"PROPOSAL_VALIDATION_FAILED":   true,
	"PROPOSAL_NOT_FOUND":           true,
	"PROPOSAL_FORBIDDEN":           true,
	"PROPOSAL_INTERNAL_ERROR":      true,
	"delivery_unconfirmed":         true,
}

// IsSafeProposalCode reports whether code is a known structured business code.
func IsSafeProposalCode(code string) bool {
	return safeProposalCodes[strings.TrimSpace(code)]
}

func safeProposalCodeOrEmpty(v any) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	s = strings.TrimSpace(s)
	if IsSafeProposalCode(s) {
		return s
	}
	return ""
}

func sanitizeRuneString(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	s = harness.ScanCredentials(s).Redacted
	r := []rune(s)
	if maxRunes > 0 && len(r) > maxRunes {
		s = string(r[:maxRunes])
	}
	return s
}

func isForbiddenNestedKey(k string) bool {
	kl := strings.ToLower(strings.TrimSpace(k))
	if strings.HasSuffix(kl, "_error") || strings.HasSuffix(kl, "_error_message") {
		return true
	}
	switch kl {
	case "error", "error_message", "message", "error_user_safe", "account_key", "parameter_digest",
		"occupant_owner_user_id", "occupant_name_at_failure", "occupant_trader_id", "args", "result_raw",
		"raw", "args_json", "log_file", "host_path":
		return true
	}
	return false
}

func sanitizeScalarValue(v any) (any, bool) {
	switch val := v.(type) {
	case nil:
		return nil, false
	case string:
		return sanitizeRuneString(val, 200), true
	case bool, float64, float32, int, int64, int32, uint64:
		return val, true
	case json.Number:
		return val, true
	default:
		return nil, false
	}
}

func sanitizeSubMap(m map[string]any, allowed map[string]bool) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if !allowed[k] {
			continue
		}
		if sv, ok := sanitizeScalarValue(v); ok {
			out[k] = sv
		}
	}
	return out
}

func toStringAnyMap(v any) (map[string]any, bool) {
	if m, ok := v.(map[string]any); ok {
		return m, true
	}
	if v == nil {
		return nil, false
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

var (
	remainingSubKeys    = map[string]bool{"quantity_known": true, "remaining_quantity": true, "filled_quantity": true, "quantity": true}
	verificationSubKeys = map[string]bool{
		"checked": true, "resent": true, "position_attribution": true, "orders_readable": true,
		"open_orders_count": true, "positions_readable": true, "matching_positions": true, "matching_quantity": true,
	}
	protectionSubKeys = map[string]bool{
		"status": true, "known": true, "coverage_valid": true, "stop_loss": true, "take_profit": true,
		"stop_loss_order_id": true, "take_profit_order_id": true,
	}
	emergencySubKeys = map[string]bool{"resent": true, "stage": true, "operation_id": true, "order_id": true, "status": true}
	traderSubKeys    = map[string]bool{
		"id": true, "name": true, "ai_model_id": true, "exchange_id": true, "strategy_id": true,
		"initial_balance": true, "scan_interval_minutes": true, "desired_state": true, "runtime_status": true,
		"reason": true, "run_id": true, "run_strategy_id": true, "is_running": true, "is_cross_margin": true,
	}
)

// safeResultBusinessKeys is the positive flat allowlist for stored result business facts.
var safeResultBusinessKeys = map[string]bool{
	"operation_id": true, "object_type": true, "object_id": true, "trader_id": true,
	"strategy_id": true, "exchange_id": true, "forked": true, "version": true,
	"initial_balance_reset": true, "start_blocked": true, "last_stop_reason": true,
	"desired_state": true, "runtime_status": true, "name": true, "action": true, "symbol": true,
	"side": true, "quantity": true, "estimated_notional": true, "large_order_confirmed": true,
	"order_id": true, "filled_quantity": true, "fill_price": true, "contracts": true,
	"remaining_quantity": true, "requested_quantity": true, "lifecycle_id": true,
	"lifecycle_revision": true, "lifecycle_closed": true, "risk_source": true,
	"protection_status": true, "protection_known": true, "stop_loss": true, "take_profit": true,
	"status": true, "run_id": true, "intent_written": true, "authority_revoked": true,
	"mark_written": true, "already_stopped": true, "in_flight_cancel_risk": true,
	"in_flight_may_fill": true, "with_positions": true, "reason": true, "expected_run_id": true,
}

func sanitizeBusinessPayload(payload map[string]any) map[string]any {
	out := map[string]any{}
	if payload == nil {
		return out
	}
	for k, v := range payload {
		switch {
		case safeResultBusinessKeys[k]:
			if sv, ok := sanitizeScalarValue(v); ok {
				out[k] = sv
			}
		case k == "remaining":
			if m, ok := toStringAnyMap(v); ok {
				sub := sanitizeSubMap(m, remainingSubKeys)
				if len(sub) > 0 {
					out[k] = sub
				}
			} else {
				if sv, ok := sanitizeScalarValue(v); ok {
					out[k] = sv
				}
			}
		case k == "verification":
			if m, ok := toStringAnyMap(v); ok {
				sub := sanitizeSubMap(m, verificationSubKeys)
				if len(sub) > 0 {
					out[k] = sub
				}
			}
		case k == "protection":
			if m, ok := toStringAnyMap(v); ok {
				sub := sanitizeSubMap(m, protectionSubKeys)
				if len(sub) > 0 {
					out[k] = sub
				}
			}
		case k == "trader":
			if m, ok := toStringAnyMap(v); ok {
				sub := sanitizeSubMap(m, traderSubKeys)
				if len(sub) > 0 {
					out[k] = sub
				}
			}
		case k == "emergency_close":
			if m, ok := toStringAnyMap(v); ok {
				sub := sanitizeSubMap(m, emergencySubKeys)
				if len(sub) > 0 {
					out[k] = sub
				}
			}
		case k == "cancel_items":
			items := make([]map[string]any, 0)
			var rawArr []json.RawMessage
			if raw, err := json.Marshal(v); err == nil {
				_ = json.Unmarshal(raw, &rawArr)
			}
			for _, rawItem := range rawArr {
				var m map[string]any
				if json.Unmarshal(rawItem, &m) == nil && m != nil {
					sub := sanitizeSubMap(m, map[string]bool{"order_id": true, "symbol": true, "status": true})
					if len(sub) > 0 {
						items = append(items, sub)
					}
				}
			}
			out[k] = items
		}
	}
	return out
}

func safeReasonString(payload map[string]any) string {
	if s, ok := payload["safe_reason"].(string); ok && strings.TrimSpace(s) != "" {
		return sanitizeRuneString(s, 240)
	}
	return ""
}

func safeVettedErrorString(payload map[string]any) string {
	if sr := safeReasonString(payload); sr != "" {
		return sr
	}
	if safe, _ := payload["error_user_safe"].(bool); safe {
		if s, ok := payload["error"].(string); ok && strings.TrimSpace(s) != "" {
			return sanitizeRuneString(s, 240)
		}
	}
	return ""
}

// SanitizeStoredProposalResult filters a stored proposal result to safe business
// fields plus explicit internal-only A9 metadata keys. Internal A9 keys must
// never be projected onto public wire cards or params.
func SanitizeStoredProposalResult(r ProposalResult) ProposalResult {
	out := r
	payload := sanitizeBusinessPayload(r.Payload)

	code := strings.TrimSpace(r.Code)
	if code == "" {
		code = safeProposalCodeOrEmpty(r.Payload["code"])
	}
	if code == "" {
		code = safeProposalCodeOrEmpty(r.Payload["error_code"])
	}
	if code == "" {
		if rawErr, ok := r.Payload["error"].(string); ok {
			low := strings.ToLower(rawErr)
			if strings.Contains(rawErr, "ACCOUNT_BUSY") || strings.Contains(low, "account is busy") || strings.Contains(rawErr, "account_busy") {
				// Map legacy busy marker ONLY to generic occupancy code; never extract names from raw strings.
				code = "ACCOUNT_BUSY"
			}
		}
	}
	if code != "" && !IsSafeProposalCode(code) {
		code = ""
	}
	if code == "" && (r.Stage == "failed" || r.Stage == IntentStageNotSent) {
		code = "PROPOSAL_EXECUTION_FAILED"
	}
	out.Code = code

	if sr := safeReasonString(r.Payload); sr != "" {
		payload["safe_reason"] = sr
		payload["error"] = sr
		payload["error_user_safe"] = true
	} else if s := safeVettedErrorString(r.Payload); s != "" {
		payload["error"] = s
		payload["error_user_safe"] = true
	}

	if w, ok := r.Payload["warning"].(string); ok && strings.TrimSpace(w) != "" {
		payload["in_flight_cancel_risk"] = true
	}
	if wp, ok := r.Payload["with_positions"].(bool); ok {
		payload["with_positions"] = wp
	}
	if p, ok := r.Payload["params"].(map[string]any); ok && len(p) > 0 {
		sp := SanitizeSafeParamsMap(p)
		delete(sp, "occupant_name")
		if len(sp) > 0 {
			payload["params"] = sp
		}
	}

	// Internal-only A9 ownership metadata retained exclusively in DB result.
	for _, k := range []string{"occupant_owner_user_id", "occupant_trader_id"} {
		if s, ok := r.Payload[k].(string); ok && strings.TrimSpace(s) != "" {
			payload[k] = strings.TrimSpace(s)
		}
	}
	if name, ok := r.Payload["occupant_name_at_failure"].(string); ok && strings.TrimSpace(name) != "" {
		clean := sanitizeRuneString(name, 48)
		if clean != "" {
			payload["occupant_name_at_failure"] = clean
		}
	}

	if code != "" {
		payload["code"] = code
	}
	out.Payload = payload
	return out
}

// ProjectSafeProposalResultMap returns the public wire-safe result map. It strips
// error strings, error flags, account_key and internal A9 ownership keys on ALL
// proposal statuses.
func ProjectSafeProposalResultMap(r ProposalResult) map[string]any {
	clean := SanitizeStoredProposalResult(r)
	out := sanitizeBusinessPayload(clean.Payload)
	delete(out, "with_positions")
	if clean.OperationID != "" {
		out["operation_id"] = clean.OperationID
	}
	if clean.Stage != "" {
		out["stage"] = clean.Stage
	}
	if len(clean.RefreshScopes) > 0 {
		out["refresh_scopes"] = append([]string(nil), clean.RefreshScopes...)
	}
	if clean.Code != "" {
		out["code"] = clean.Code
	}
	return out
}

var safeParamKeys = map[string]bool{
	"occupant_name": true, "with_positions": true, "reason_key": true, "safe_reason": true,
	"other_trader_name": true, "count": true, "notional": true, "unit": true, "field": true,
	"before": true, "after": true, "basis": true, "symbol": true, "kind": true,
	"lifecycle_id": true, "revision": true, "current_revision": true,
	"tag": true, "order_ids": true, "trader_name": true,
}

// SanitizeSafeParamsMap positive-allowlists structured params and recursively
// strips internal ownership IDs and error/account-key fields from nested maps.
func SanitizeSafeParamsMap(in map[string]any) map[string]any {
	out := map[string]any{}
	if in == nil {
		return out
	}
	for k, v := range in {
		if isForbiddenNestedKey(k) || !safeParamKeys[k] {
			continue
		}
		if k == "order_ids" {
			ids := make([]string, 0, 16)
			switch arr := v.(type) {
			case []string:
				for _, s := range arr {
					if cs := sanitizeRuneString(s, 64); cs != "" && len(ids) < 50 {
						ids = append(ids, cs)
					}
				}
			case []any:
				for _, item := range arr {
					if s, ok := item.(string); ok {
						if cs := sanitizeRuneString(s, 64); cs != "" && len(ids) < 50 {
							ids = append(ids, cs)
						}
					}
				}
			}
			if len(ids) > 0 {
				out[k] = ids
			}
			continue
		}
		if sv, ok := sanitizeScalarValue(v); ok {
			out[k] = sv
		}
	}
	return out
}

func reasonKeyForCode(code string, payload map[string]any) string {
	if rk, ok := payload["reason_key"].(string); ok {
		switch rk {
		case "model_disabled", "exchange_disabled", "token_over_limit", "handover_required",
			"account_handoff_required", "identity_unverified", "identity_unsupported",
			"lock_unavailable", "state_unavailable", "loss_at_stop_cap", "trade_failed",
			"not_sent", "trade_cancelled", "start_failed":
			return rk
		}
	}
	if sub, ok := payload["params"].(map[string]any); ok {
		if rk, ok := sub["reason_key"].(string); ok {
			switch rk {
			case "model_disabled", "exchange_disabled", "token_over_limit", "handover_required",
				"account_handoff_required", "identity_unverified", "identity_unsupported",
				"lock_unavailable", "state_unavailable", "loss_at_stop_cap", "trade_failed",
				"not_sent", "trade_cancelled", "start_failed":
				return rk
			}
		}
	}
	switch code {
	case "HANDOVER_REQUIRED":
		return "handover_required"
	case "ACCOUNT_HANDOFF_REQUIRED":
		return "account_handoff_required"
	case "ACCOUNT_IDENTITY_UNVERIFIED":
		return "identity_unverified"
	case "ACCOUNT_IDENTITY_UNSUPPORTED":
		return "identity_unsupported"
	case "ACCOUNT_LOCK_UNAVAILABLE":
		return "lock_unavailable"
	case "ACCOUNT_STATE_UNAVAILABLE":
		return "state_unavailable"
	}
	return ""
}

// ProposalCodeAndParams projects the structured reason code and safe params for
// a stored result on a given status. A9 occupant_name is included ONLY when
// ownerID == viewerUserID; callers with store access may further revoke
// occupant_name when occupant trader visibility is lost.
func ProposalCodeAndParams(status string, r ProposalResult, viewerUserID string) (string, map[string]any) {
	clean := SanitizeStoredProposalResult(r)
	p := clean.Payload
	isFailed := status == ProposalStatusFailed
	code := clean.Code
	if code == "" && status == ProposalStatusFailed {
		code = "PROPOSAL_EXECUTION_FAILED"
	}
	if code == "" {
		return "", nil
	}
	if !isFailed && code == "PROPOSAL_EXECUTION_FAILED" && clean.Stage != "failed" && clean.Stage != IntentStageNotSent {
		// Non-failed trade stages do not surface a failure code on the card.
		return "", nil
	}
	params := map[string]any{}
	if p != nil {
		if sub, ok := p["params"].(map[string]any); ok {
			for k, v := range SanitizeSafeParamsMap(sub) {
				if k == "occupant_name" {
					continue
				}
				params[k] = v
			}
		}
	}
	if rk := reasonKeyForCode(code, p); rk != "" {
		params["reason_key"] = rk
	}
	if sr := safeReasonString(p); sr != "" {
		params["safe_reason"] = sr
		if _, has := params["reason_key"]; !has {
			params["reason_key"] = "loss_at_stop_cap"
		}
	} else if _, has := params["reason_key"]; !has && clean.Stage == IntentStageNotSent {
		params["reason_key"] = "not_sent"
	}
	if code == "ACCOUNT_BUSY" || isFailed {
		ownerID, _ := p["occupant_owner_user_id"].(string)
		frozenName, _ := p["occupant_name_at_failure"].(string)
		if ownerID != "" && viewerUserID != "" && ownerID == viewerUserID && strings.TrimSpace(frozenName) != "" {
			params["occupant_name"] = sanitizeRuneString(frozenName, 48)
		}
	}
	if wp, ok := p["with_positions"].(bool); ok && wp {
		params["with_positions"] = true
	}
	return code, params
}

// StripUnsafeText removes control runes from short codes/identifiers.
func StripUnsafeText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}
