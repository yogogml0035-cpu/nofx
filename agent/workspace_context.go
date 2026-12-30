package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"nofx/canonical"
	"nofx/store"
)

type workspaceContextKey struct{}

type workspaceContextValue struct {
	wc               *WorkspaceContext
	sanitizedForUser string
}

var validWorkspaceSymbolRe = regexp.MustCompile(`^[A-Z0-9_-]{1,32}$`)

// PositionRef binds one verified open position lifecycle inside workspace_context.
type PositionRef struct {
	PositionSide string `json:"position_side"`
	LifecycleID  string `json:"lifecycle_id"`
	Revision     int64  `json:"revision"`
}

// PositionRefError carries the HTTP status, stable business code and safe params
// for a rejected position_ref binding.
type PositionRefError struct {
	HTTPStatus int
	Code       string
	Message    string
	Params     map[string]any
}

func (e *PositionRefError) Error() string { return e.Message }

type WorkspaceContext struct {
	ViewMode     string       `json:"view_mode,omitempty"`
	TraderID     string       `json:"trader_id,omitempty"`
	TraderName   string       `json:"trader_name,omitempty"`
	StrategyID   string       `json:"strategy_id,omitempty"`
	StrategyName string       `json:"strategy_name,omitempty"`
	ActiveSymbol string       `json:"active_symbol,omitempty"`
	PositionRef  *PositionRef `json:"position_ref,omitempty"`
}

func normalizeWorkspaceStoreUserID(storeUserID string) string {
	if trimmed := strings.TrimSpace(storeUserID); trimmed != "" {
		return trimmed
	}
	return "default"
}

// WithWorkspaceContext attaches a copy of wc to ctx. Passing nil clears any
// previously attached WorkspaceContext on the derived context.
func WithWorkspaceContext(ctx context.Context, wc *WorkspaceContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if wc == nil {
		return context.WithValue(ctx, workspaceContextKey{}, workspaceContextValue{})
	}
	cp := *wc
	if wc.PositionRef != nil {
		pr := *wc.PositionRef
		cp.PositionRef = &pr
	}
	return context.WithValue(ctx, workspaceContextKey{}, workspaceContextValue{wc: &cp})
}

// WorkspaceContextFromContext returns a copy of the WorkspaceContext stored in ctx, or nil.
func WorkspaceContextFromContext(ctx context.Context) *WorkspaceContext {
	if ctx == nil {
		return nil
	}
	v, ok := ctx.Value(workspaceContextKey{}).(workspaceContextValue)
	if !ok || v.wc == nil {
		return nil
	}
	cp := *v.wc
	if v.wc.PositionRef != nil {
		pr := *v.wc.PositionRef
		cp.PositionRef = &pr
	}
	return &cp
}

func positionRefInvalid(field, message string) *PositionRefError {
	params := map[string]any{}
	if field != "" {
		params["field"] = field
	}
	return &PositionRefError{
		HTTPStatus: 400, Code: "POSITION_REF_INVALID", Message: message, Params: params,
	}
}

func positionRefNotFound() *PositionRefError {
	return &PositionRefError{
		HTTPStatus: 404, Code: "POSITION_REF_NOT_FOUND", Message: "position reference target not found",
	}
}

func parsePositionRefRaw(raw json.RawMessage) (*PositionRef, *PositionRefError) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, positionRefInvalid("position_ref", "position_ref must be an object")
	}
	var ref PositionRef
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ref); err != nil {
		return nil, positionRefInvalid("position_ref", "position_ref has invalid fields")
	}
	return &ref, nil
}

func validatePositionRef(st *store.Store, storeUserID string, wc *WorkspaceContext, ref *PositionRef) (*PositionRef, *store.PositionLifecycle, error) {
	if ref == nil {
		return nil, nil, positionRefInvalid("position_ref", "position_ref must be an object")
	}
	if wc == nil || strings.TrimSpace(wc.TraderID) == "" {
		return nil, nil, positionRefInvalid("trader_id", "trader_id is required with position_ref")
	}
	symRaw := strings.ToUpper(strings.TrimSpace(wc.ActiveSymbol))
	if symRaw == "" || !validWorkspaceSymbolRe.MatchString(symRaw) {
		return nil, nil, positionRefInvalid("active_symbol", "active_symbol must be a valid symbol with position_ref")
	}
	side := strings.ToLower(strings.TrimSpace(ref.PositionSide))
	if side != "long" && side != "short" {
		return nil, nil, positionRefInvalid("position_side", "position_ref.position_side must be long or short")
	}
	lifecycleID := strings.TrimSpace(ref.LifecycleID)
	if lifecycleID == "" {
		return nil, nil, positionRefInvalid("lifecycle_id", "position_ref.lifecycle_id is required")
	}
	if ref.Revision <= 0 {
		return nil, nil, positionRefInvalid("revision", "position_ref.revision must be a positive integer")
	}

	userID := normalizeWorkspaceStoreUserID(storeUserID)
	traderRow, err := st.Trader().GetByID(strings.TrimSpace(wc.TraderID))
	if err != nil || traderRow == nil || traderRow.UserID != userID {
		return nil, nil, positionRefNotFound()
	}
	ex, exErr := st.Exchange().GetByID(userID, traderRow.ExchangeID)
	if exErr != nil || ex == nil || strings.TrimSpace(ex.AccountKey) == "" {
		return nil, nil, positionRefNotFound()
	}
	lc, lcErr := st.PositionManagement().GetLifecycle(lifecycleID)
	if lcErr != nil {
		return nil, nil, lcErr
	}
	if lc == nil || lc.AccountKey != ex.AccountKey {
		return nil, nil, positionRefNotFound()
	}
	contract := canonical.Symbol(lc.Contract)
	if canonical.Symbol(symRaw) != contract {
		return nil, nil, positionRefInvalid("active_symbol", "active_symbol does not match position_ref lifecycle symbol")
	}
	if canonical.Side(side) != lc.Side {
		return nil, nil, positionRefInvalid("position_side", "position_side does not match position_ref lifecycle side")
	}

	openLc, openErr := st.PositionManagement().OpenLifecycleByKey(ex.AccountKey, contract, lc.Side)
	if openErr != nil {
		return nil, nil, openErr
	}
	if lc.EndAt != 0 || lc.Revision != ref.Revision || openLc == nil || openLc.ID != lc.ID {
		currentRevision := lc.Revision
		if openLc != nil {
			currentRevision = openLc.Revision
		}
		return nil, nil, &PositionRefError{
			HTTPStatus: 409,
			Code:       "POSITION_REF_STALE",
			Message:    "position reference is stale; refresh the position and rebind",
			Params: map[string]any{
				"lifecycle_id": lc.ID, "revision": ref.Revision, "current_revision": currentRevision,
			},
		}
	}
	return &PositionRef{PositionSide: side, LifecycleID: lc.ID, Revision: lc.Revision}, lc, nil
}

func ensureSanitizedWorkspaceContext(ctx context.Context, st *store.Store, storeUserID string) context.Context {
	if ctx == nil {
		return nil
	}
	v, ok := ctx.Value(workspaceContextKey{}).(workspaceContextValue)
	if !ok || v.wc == nil {
		return ctx
	}
	uid := normalizeWorkspaceStoreUserID(storeUserID)
	if v.sanitizedForUser == uid {
		return ctx
	}
	sanitized := sanitizeWorkspaceContext(st, uid, v.wc)
	return context.WithValue(ctx, workspaceContextKey{}, workspaceContextValue{
		wc:               sanitized,
		sanitizedForUser: uid,
	})
}

func sanitizeWorkspaceContext(st *store.Store, storeUserID string, raw *WorkspaceContext) *WorkspaceContext {
	if raw == nil {
		return nil
	}
	storeUserID = normalizeWorkspaceStoreUserID(storeUserID)

	out := &WorkspaceContext{}

	switch strings.ToLower(strings.TrimSpace(raw.ViewMode)) {
	case "overview", "trader":
		out.ViewMode = strings.ToLower(strings.TrimSpace(raw.ViewMode))
	}

	sym := strings.ToUpper(strings.TrimSpace(raw.ActiveSymbol))
	if validWorkspaceSymbolRe.MatchString(sym) {
		out.ActiveSymbol = sym
	}
	if raw.PositionRef != nil {
		pr := *raw.PositionRef
		out.PositionRef = &pr
	}

	var ownedTrader *store.Trader
	if traderID := strings.TrimSpace(raw.TraderID); traderID != "" && st != nil {
		if t, err := st.Trader().GetByID(traderID); err == nil && t != nil && t.UserID == storeUserID {
			ownedTrader = t
			out.TraderID = t.ID
			out.TraderName = strings.TrimSpace(t.Name)
		}
	}

	rawStrategyID := strings.TrimSpace(raw.StrategyID)
	if rawStrategyID != "" {
		if st != nil {
			if strat, err := st.Strategy().Get(storeUserID, rawStrategyID); err == nil && strat != nil {
				out.StrategyID = strat.ID
				out.StrategyName = strings.TrimSpace(strat.Name)
			}
		}
	} else if ownedTrader != nil && st != nil {
		if boundID := strings.TrimSpace(ownedTrader.StrategyID); boundID != "" {
			if strat, err := st.Strategy().Get(storeUserID, boundID); err == nil && strat != nil {
				out.StrategyID = strat.ID
				out.StrategyName = strings.TrimSpace(strat.Name)
			}
		}
	}

	if out.ViewMode == "" && out.TraderID == "" && out.StrategyID == "" && out.ActiveSymbol == "" && out.PositionRef == nil {
		return nil
	}
	return out
}

// sanitizeWorkspaceContextLogged sanitizes a client focus and records every
// dropped field. A dropped field is a configuration mistake worth seeing, not a
// silent fallback to another user's object.
func sanitizeWorkspaceContextLogged(st *store.Store, storeUserID string, raw *WorkspaceContext, log *slog.Logger) *WorkspaceContext {
	if raw == nil {
		return nil
	}
	sanitized := sanitizeWorkspaceContext(st, storeUserID, raw)
	if log != nil {
		kept := func(pick func(*WorkspaceContext) string) bool {
			return sanitized != nil && strings.TrimSpace(pick(sanitized)) != ""
		}
		drop := func(field, value, reason string, keptNow bool) {
			if strings.TrimSpace(value) != "" && !keptNow {
				log.Warn("workspace focus dropped", "field", field, "reason", reason)
			}
		}
		drop("view_mode", raw.ViewMode, "not a supported view mode", kept(func(w *WorkspaceContext) string { return w.ViewMode }))
		drop("trader_id", raw.TraderID, "trader is not owned by the current user", kept(func(w *WorkspaceContext) string { return w.TraderID }))
		drop("strategy_id", raw.StrategyID, "strategy is not owned by the current user", kept(func(w *WorkspaceContext) string { return w.StrategyID }))
		drop("active_symbol", raw.ActiveSymbol, "symbol is not a valid market symbol", kept(func(w *WorkspaceContext) string { return w.ActiveSymbol }))
	}
	return sanitized
}

func formatWorkspaceContextForPrompt(lang string, wc *WorkspaceContext) string {
	if wc == nil {
		return ""
	}
	var lines []string
	if wc.ViewMode != "" {
		lines = append(lines, fmt.Sprintf("- view_mode: %s", wc.ViewMode))
	}
	if wc.TraderID != "" {
		if wc.TraderName != "" {
			lines = append(lines, fmt.Sprintf("- focused_trader: %s (trader_id=%s)", wc.TraderName, wc.TraderID))
		} else {
			lines = append(lines, fmt.Sprintf("- focused_trader: trader_id=%s", wc.TraderID))
		}
	}
	if wc.StrategyID != "" {
		if wc.StrategyName != "" {
			lines = append(lines, fmt.Sprintf("- focused_strategy: %s (strategy_id=%s)", wc.StrategyName, wc.StrategyID))
		} else {
			lines = append(lines, fmt.Sprintf("- focused_strategy: strategy_id=%s", wc.StrategyID))
		}
	}
	if wc.ActiveSymbol != "" {
		lines = append(lines, fmt.Sprintf("- active_symbol: %s", wc.ActiveSymbol))
	}
	if len(lines) == 0 {
		return ""
	}

	if lang == "zh" {
		return "当前工作台焦点上下文（已通过后端归属校验）：\n" +
			strings.Join(lines, "\n") + "\n" +
			"消歧规则：仅在用户使用隐式指代（如“当前这个 / 它 / 这个交易员 / 当前策略 / 当前币种”）时使用上述焦点上下文；绝不得覆盖用户消息中明确点名的交易员、策略或币种。"
	}
	return "Current Workspace Focus Context (ownership-verified by backend):\n" +
		strings.Join(lines, "\n") + "\n" +
		"Disambiguation rule: use this focus context ONLY to resolve implicit references (e.g. 'this trader', 'it', 'current strategy', 'current symbol'); NEVER override a trader, strategy, or symbol explicitly named by the user."
}

// FormatWorkspaceContextForPrompt exposes the focus prompt fragment for task
// input builders and tests.
func FormatWorkspaceContextForPrompt(lang string, wc *WorkspaceContext) string {
	return formatWorkspaceContextForPrompt(lang, wc)
}
