package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"nofx/market"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type storeUserIDContextKey struct{}
type sessionPolicyContextKey struct{}

type SessionPolicy struct {
	Authenticated           bool
	IsAdmin                 bool
	CanExecuteTrade         bool
	CanViewSensitiveSecrets bool
}

// WithStoreUserID annotates an HTTP request context with the authenticated store user ID.
func WithStoreUserID(ctx context.Context, storeUserID string) context.Context {
	return context.WithValue(ctx, storeUserIDContextKey{}, storeUserID)
}

func storeUserIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(storeUserIDContextKey{}).(string); ok && v != "" {
		return v
	}
	return "default"
}

func WithSessionPolicy(ctx context.Context, policy SessionPolicy) context.Context {
	return context.WithValue(ctx, sessionPolicyContextKey{}, policy)
}

func sessionPolicyFromContext(ctx context.Context) SessionPolicy {
	if v, ok := ctx.Value(sessionPolicyContextKey{}).(SessionPolicy); ok {
		return v
	}
	return SessionPolicy{}
}

// validSymbolRe matches only alphanumeric trading symbols (e.g. BTCUSDT, ETH-USD).
var validSymbolRe = regexp.MustCompile(`^[A-Za-z0-9\-_]{1,20}$`)

// WebHandler provides HTTP endpoints for the NOFXi agent.
type WebHandler struct {
	agent  *Agent
	logger *slog.Logger
}

func NewWebHandler(agent *Agent, logger *slog.Logger) *WebHandler {
	return &WebHandler{agent: agent, logger: logger}
}

// HandleHealth handles GET /api/agent/health.
func (w *WebHandler) HandleHealth(rw http.ResponseWriter, r *http.Request) {
	writeJSON(rw, 200, map[string]string{"status": "ok", "agent": "NOFXi", "time": time.Now().Format(time.RFC3339)})
}

// decodeChatRequest reads the request body. user_id and user_key in the body
// are ignored: the turn's user always comes from the authenticated session.
func decodeChatRequest(rw http.ResponseWriter, r *http.Request) (*ChatRequest, bool) {
	var req ChatRequest
	// Limit request body to 64KB to prevent abuse
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSON(rw, 400, map[string]string{"error": "invalid request"})
		return nil, false
	}
	if req.Message == "" {
		writeJSON(rw, 400, map[string]string{"error": "message required"})
		return nil, false
	}
	return &req, true
}

// rejectTurn maps PrepareTurn's model gate errors to their HTTP status and
// code; anything else is an internal failure. A gate rejection is the user's
// configuration, so it is logged at warn rather than error.
func (w *WebHandler) rejectTurn(rw http.ResponseWriter, err error) {
	if errors.Is(err, ErrModelNotConfigured) || errors.Is(err, ErrModelUnavailable) {
		w.logger.Warn("agent turn rejected by model gate", "error", err)
	} else {
		w.logger.Error("agent PrepareTurn failed", "error", err)
	}
	status, code, message := http.StatusInternalServerError, "AGENT_TURN_FAILED", "I ran into a problem while handling that message. Please try again."
	switch {
	case errors.Is(err, ErrModelNotConfigured):
		status, code, message = http.StatusUnprocessableEntity, "MODEL_NOT_CONFIGURED", "no usable AI model is configured for this account"
	case errors.Is(err, ErrModelUnavailable):
		status, code, message = http.StatusBadRequest, "MODEL_UNAVAILABLE", "the selected AI model is not available for this account"
	}
	writeJSON(rw, status, map[string]string{"error": message, "code": code})
}

// HandleChat handles POST /api/agent/chat.
func (w *WebHandler) HandleChat(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(rw, "method not allowed", 405)
		return
	}
	req, ok := decodeChatRequest(rw, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
	defer cancel()
	turn, err := w.agent.PrepareTurn(ctx, storeUserIDFromContext(r.Context()), req)
	if err != nil {
		w.rejectTurn(rw, err)
		return
	}

	resp, err := w.agent.ExecutePreparedTurn(ctx, turn, nil)
	if err != nil {
		w.logger.Error("agent HandleMessage failed", "error", err, "user_id", turn.UserID)
		writeJSON(rw, 500, map[string]string{"error": "I ran into a problem while handling that message. Please try again."})
		return
	}
	writeJSON(rw, 200, map[string]string{"response": resp})
}

// HandleChatStream handles POST /api/agent/chat/stream — SSE streaming chat.
// Sends server-sent events with types including planning, plan, step_start,
// step_complete, replan, tool, delta, done, error.
func (w *WebHandler) HandleChatStream(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(rw, "method not allowed", 405)
		return
	}
	req, ok := decodeChatRequest(rw, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	// The model gate runs before the first byte so a rejected turn is still a
	// JSON 4xx, never a 200 text/event-stream.
	turn, err := w.agent.PrepareTurn(ctx, storeUserIDFromContext(r.Context()), req)
	if err != nil {
		w.rejectTurn(rw, err)
		return
	}

	// Set SSE headers
	rw.Header().Set("Content-Type", "text/event-stream")
	rw.Header().Set("Cache-Control", "no-cache")
	rw.Header().Set("Connection", "keep-alive")
	rw.Header().Set("X-Accel-Buffering", "no") // Disable nginx buffering
	rw.WriteHeader(200)

	flusher, ok := rw.(http.Flusher)
	if !ok {
		writeSSE(rw, nil, "error", "streaming not supported")
		return
	}

	resp, err := w.agent.ExecutePreparedTurn(ctx, turn, func(event, data string) {
		if ctx.Err() != nil {
			return
		}
		writeSSE(rw, flusher, event, data)
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			w.logger.Info("agent stream cancelled", "user_id", turn.UserID, "error", err)
			return
		}
		w.logger.Error("agent HandleMessageStream failed", "error", err, "user_id", turn.UserID)
		writeSSE(rw, flusher, "error", "I ran into a problem while handling that message. Please try again.")
		return
	}
	if ctx.Err() != nil {
		return
	}
	// Send final done event with complete response
	writeSSE(rw, flusher, "done", resp)
}

func isRawJSONSSEEvent(event string) bool {
	switch event {
	case StreamEventActionProposal, StreamEventActionProposalResolved:
		return true
	default:
		return false
	}
}

func writeSSEFrame(w http.ResponseWriter, flusher http.Flusher, event, payload string) {
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
	if flusher != nil {
		flusher.Flush()
	}
}

func writeSSEText(w http.ResponseWriter, flusher http.Flusher, event, text string) {
	writeSSEFrame(w, flusher, event, sseEscape(text))
}

func writeSSEJSON(w http.ResponseWriter, flusher http.Flusher, event, rawJSON string) {
	if json.Valid([]byte(rawJSON)) {
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(rawJSON)); err == nil {
			writeSSEFrame(w, flusher, event, compact.String())
			return
		}
	}
	writeSSEText(w, flusher, event, rawJSON)
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, event, data string) {
	if isRawJSONSSEEvent(event) {
		writeSSEJSON(w, flusher, event, data)
		return
	}
	writeSSEText(w, flusher, event, data)
}

func extractProposalIDFromPath(path, suffix string) string {
	const prefix = "/api/agent/proposals/"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return ""
	}
	id := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "/") {
		return ""
	}
	return id
}

func writeProposalError(rw http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrProposalNotFound):
		writeJSON(rw, http.StatusNotFound, map[string]string{
			"error": "action proposal not found",
			"code":  "PROPOSAL_NOT_FOUND",
		})
	case errors.Is(err, ErrProposalForbidden):
		writeJSON(rw, http.StatusForbidden, map[string]string{
			"error": "action proposal does not belong to current user",
			"code":  "PROPOSAL_FORBIDDEN",
		})
	case errors.Is(err, ErrProposalExpired):
		writeJSON(rw, http.StatusGone, map[string]string{
			"error": "action proposal has expired",
			"code":  "PROPOSAL_EXPIRED",
		})
	case errors.Is(err, ErrProposalAlreadyResolved):
		writeJSON(rw, http.StatusConflict, map[string]string{
			"error": "action proposal has already been resolved",
			"code":  "PROPOSAL_ALREADY_RESOLVED",
		})
	case errors.Is(err, ErrProposalInvalidOption):
		writeJSON(rw, http.StatusBadRequest, map[string]string{
			"error": err.Error(),
			"code":  "PROPOSAL_INVALID_OPTION",
		})
	case errors.Is(err, ErrProposalValidation):
		writeJSON(rw, http.StatusBadRequest, map[string]string{
			"error": err.Error(),
			"code":  "PROPOSAL_VALIDATION_FAILED",
		})
	default:
		writeJSON(rw, http.StatusInternalServerError, map[string]string{
			"error": "failed to process action proposal",
			"code":  "PROPOSAL_INTERNAL_ERROR",
		})
	}
}

// HandleConfirmProposal handles POST /api/agent/proposals/:id/confirm.
func (w *WebHandler) HandleConfirmProposal(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	proposalID := extractProposalIDFromPath(r.URL.Path, "/confirm")
	if proposalID == "" {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "proposal id required"})
		return
	}

	var req struct {
		Option         string `json:"option"`
		TargetTraderID string `json:"target_trader_id"`
		Lang           string `json:"lang"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "invalid request"})
			return
		}
	}

	res, err := w.agent.ConfirmProposal(r.Context(), storeUserIDFromContext(r.Context()), proposalID, req.Option, req.TargetTraderID, req.Lang)
	if err != nil {
		writeProposalError(rw, err)
		return
	}
	writeJSON(rw, http.StatusOK, res)
}

// HandleCancelProposal handles POST /api/agent/proposals/:id/cancel.
func (w *WebHandler) HandleCancelProposal(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	proposalID := extractProposalIDFromPath(r.URL.Path, "/cancel")
	if proposalID == "" {
		writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "proposal id required"})
		return
	}

	var req struct {
		Lang string `json:"lang"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(rw, http.StatusBadRequest, map[string]string{"error": "invalid request"})
			return
		}
	}

	res, err := w.agent.CancelProposal(r.Context(), storeUserIDFromContext(r.Context()), proposalID, req.Lang)
	if err != nil {
		writeProposalError(rw, err)
		return
	}
	writeJSON(rw, http.StatusOK, res)
}

// sseEscape escapes newlines in SSE data (each line needs a "data: " prefix).
func sseEscape(s string) string {
	// SSE spec: multi-line data uses multiple "data:" lines
	// But we use JSON encoding to avoid this complexity
	b, _ := json.Marshal(s)
	return string(b)
}

// HandleTickers 返回请求币种的 24h 行情（Gate 公开接口，成交量=USDT 成交额，D6）。
// 一次 ListGateTickers + 过滤，保持请求顺序；找不到的币种跳过。
func (w *WebHandler) HandleTickers(rw http.ResponseWriter, r *http.Request) {
	symbolsParam := r.URL.Query().Get("symbols")
	if symbolsParam == "" {
		symbolsParam = "BTCUSDT,ETHUSDT,SOLUSDT"
	}

	var symbols []string
	for _, s := range splitComma(symbolsParam) {
		upper := strings.ToUpper(strings.TrimSpace(s))
		if validSymbolRe.MatchString(upper) {
			symbols = append(symbols, upper)
		}
	}
	if len(symbols) == 0 {
		writeJSON(rw, 400, map[string]string{"error": "no valid symbols"})
		return
	}
	if len(symbols) > 20 {
		writeJSON(rw, 400, map[string]string{"error": "max 20 symbols"})
		return
	}

	tickers, err := assistantListTickers()
	if err != nil {
		writeJSON(rw, 502, map[string]string{"error": "gate tickers unavailable"})
		return
	}
	bySymbol := make(map[string]market.GateTicker, len(tickers))
	for _, t := range tickers {
		bySymbol[t.Symbol] = t
	}

	format := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	out := make([]map[string]string, 0, len(symbols))
	for _, sym := range symbols {
		ticker, ok := bySymbol[sym]
		if !ok {
			continue
		}
		out = append(out, map[string]string{
			"symbol":             sym,
			"lastPrice":          format(ticker.Last),
			"priceChangePercent": format(ticker.ChangePercent24h),
			"highPrice":          format(ticker.High24h),
			"lowPrice":           format(ticker.Low24h),
			"volume":             format(ticker.QuoteVolume24h),
		})
	}

	rw.Header().Set("Content-Type", "application/json")
	json.NewEncoder(rw).Encode(out)
}

// commaRe is pre-compiled for splitComma — avoids recompiling on every call.
var commaRe = regexp.MustCompile(`\s*,\s*`)

// splitComma splits a comma-separated string, trims whitespace, skips empty.
func splitComma(s string) []string {
	var parts []string
	for _, p := range commaRe.Split(s, -1) {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return parts
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	// CORS is handled by the gin middleware — no need to set it here
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
