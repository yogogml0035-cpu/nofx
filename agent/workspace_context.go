package agent

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"nofx/store"
)

type workspaceContextKey struct{}

type workspaceContextValue struct {
	wc               *WorkspaceContext
	sanitizedForUser string
}

var validWorkspaceSymbolRe = regexp.MustCompile(`^[A-Z0-9_-]{1,32}$`)

type WorkspaceContext struct {
	ViewMode     string `json:"view_mode,omitempty"`
	TraderID     string `json:"trader_id,omitempty"`
	TraderName   string `json:"trader_name,omitempty"`
	StrategyID   string `json:"strategy_id,omitempty"`
	StrategyName string `json:"strategy_name,omitempty"`
	ActiveSymbol string `json:"active_symbol,omitempty"`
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
	return &cp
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

	if out.ViewMode == "" && out.TraderID == "" && out.StrategyID == "" && out.ActiveSymbol == "" {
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
