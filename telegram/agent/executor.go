package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"nofx/store"
)

// confirmedActionClient executes ONLY deterministic post-confirmation calls
// and read-only stop/account lookups. It is never exposed as an LLM tool.
type confirmedActionClient struct {
	baseURL string
	token   string
	client  *http.Client
}

func newConfirmedActionClient(port int, token string) *confirmedActionClient {
	return &confirmedActionClient{
		baseURL: fmt.Sprintf("http://127.0.0.1:%d", port),
		token:   token,
		client:  &http.Client{Timeout: 30 * time.Second},
	}
}

type stopContextResponse struct {
	TraderID             string                `json:"trader_id"`
	OperationID          string                `json:"operation_id"`
	InFlightMayFill      bool                  `json:"in_flight_may_fill"`
	InFlightWarning      string                `json:"in_flight_warning"`
	EmergencyActions     []emergencyActionItem `json:"emergency_actions"`
	PositionsRetained    bool                  `json:"positions_retained"`
	ProtectionRetained   bool                  `json:"protection_retained"`
	GridCancelScope      *store.GridStopScope  `json:"grid_cancel_scope"`
	CancelChangesNothing bool                  `json:"cancel_changes_nothing"`
}

type emergencyActionItem struct {
	Kind        string `json:"kind"`
	Authorized  bool   `json:"authorized"`
	Description string `json:"description"`
}

type stopOperationResponse struct {
	OperationID      string                 `json:"operation_id"`
	TraderID         string                 `json:"trader_id"`
	Status           string                 `json:"status"`
	Reason           string                 `json:"reason"`
	RunID            int64                  `json:"run_id"`
	IntentWritten    bool                   `json:"intent_written"`
	AuthorityRevoked bool                   `json:"authority_revoked"`
	MarkWritten      bool                   `json:"mark_written"`
	CancelItems      []store.GridCancelItem `json:"cancel_items"`
	Warning          string                 `json:"warning"`
	Message          string                 `json:"message"`
	Error            string                 `json:"error"`
}

func (c *confirmedActionClient) doJSON(ctx context.Context, method, path string, body any, out any) (int, []byte, error) {
	if c == nil || c.baseURL == "" {
		return 0, nil, fmt.Errorf("backend API client unavailable")
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if resp.StatusCode >= 400 {
		return resp.StatusCode, data, fmt.Errorf("API error %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, data, err
		}
	}
	return resp.StatusCode, data, nil
}

func (c *confirmedActionClient) GetStopContext(ctx context.Context, traderID, lang string) (*stopContextResponse, error) {
	var out stopContextResponse
	q := ""
	if lang != "" {
		q = "?lang=" + lang
	}
	_, _, err := c.doJSON(ctx, http.MethodGet, "/api/traders/"+traderID+"/stop-context"+q, nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *confirmedActionClient) GetStopOperation(ctx context.Context, traderID, operationID string) (*stopOperationResponse, error) {
	var out stopOperationResponse
	_, _, err := c.doJSON(ctx, http.MethodGet, "/api/traders/"+traderID+"/stop-operations/"+operationID, nil, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *confirmedActionClient) StartTrader(ctx context.Context, traderID string) (map[string]any, error) {
	var out map[string]any
	_, _, err := c.doJSON(ctx, http.MethodPost, "/api/traders/"+traderID+"/start", map[string]any{}, &out)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (c *confirmedActionClient) StopTrader(ctx context.Context, traderID, operationID string, runID int64) (*stopOperationResponse, error) {
	payload := map[string]any{"request_id": operationID}
	if runID > 0 {
		payload["run_id"] = runID
	}
	var out stopOperationResponse
	_, raw, err := c.doJSON(ctx, http.MethodPost, "/api/traders/"+traderID+"/stop", payload, &out)
	if err != nil {
		// Preserve 503 pending/severe operation bodies when returned by the server.
		if len(raw) > 0 && json.Unmarshal(raw, &out) == nil && out.OperationID != "" {
			return &out, err
		}
		return nil, err
	}
	return &out, nil
}

// NewAccountStateEquityFetcher reads live equity from the authenticated local
// GET /api/exchanges/account-state endpoint's states[exchangeID] entry.
func NewAccountStateEquityFetcher(port int, token string) EquityFetcher {
	client := newConfirmedActionClient(port, token)
	return func(ctx context.Context, _ string, ex *store.Exchange, _ string) (float64, float64, float64, error) {
		if ex == nil {
			return 0, 0, 0, fmt.Errorf("exchange is required")
		}
		state, err := client.GetAccountState(ctx, ex.ID)
		if err != nil {
			return 0, 0, 0, err
		}
		if status, ok := state["status"].(string); ok && status != "" && status != "ok" {
			return 0, 0, 0, fmt.Errorf("exchange account state unavailable: %s", status)
		}
		eq, _ := state["total_equity"].(float64)
		avail, _ := state["available_balance"].(float64)
		if eq <= 0 {
			return 0, 0, 0, fmt.Errorf("live account equity is unavailable")
		}
		return eq, avail, 0, nil
	}
}

func (c *confirmedActionClient) GetAccountState(ctx context.Context, exchangeID string) (map[string]any, error) {
	var out struct {
		States map[string]map[string]any `json:"states"`
	}
	_, _, err := c.doJSON(ctx, http.MethodGet, "/api/exchanges/account-state", nil, &out)
	if err != nil {
		return nil, err
	}
	state, ok := out.States[exchangeID]
	if !ok || state == nil {
		return nil, fmt.Errorf("exchange account state %q not found", exchangeID)
	}
	return state, nil
}
