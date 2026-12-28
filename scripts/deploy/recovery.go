package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// RecoverySummary is the contract the deployment check consumes from
// GET /api/workspace/recovery (ticket 31 implements the endpoint). Status is
// the authoritative verdict; conflicts, pending and restricted must be empty
// and no user-stopped trader may have been restarted for a pass.
type RecoverySummary struct {
	Status           string   `json:"status"`
	Phase            string   `json:"phase"`
	Expected         int      `json:"expected"`
	Recovered        int      `json:"recovered"`
	StoppedByUser    int      `json:"stopped_by_user"`
	WronglyRestarted int      `json:"wrongly_restarted"`
	Conflicts        []string `json:"conflicts"`
	Pending          []string `json:"pending"`
	Restricted       []string `json:"restricted"`
	Reasons          []string `json:"reasons"`
}

// Pass reports whether the summary proves a complete recovery. A pass needs
// status ok, no user-stopped trader restarted, no conflict, pending or
// restricted object, and at least as many recovered as expected. An empty
// summary (expected == 0) is not a pass: the endpoint is a per-user recovery
// view, not an authoritative statement that nothing was expected.
func (s RecoverySummary) Pass() error {
	switch strings.ToLower(strings.TrimSpace(s.Status)) {
	case "ok":
	case "restricted", "failed":
		return fmt.Errorf("recovery status %s: conflicts=%d pending=%d restricted=%d reasons=%v",
			s.Status, len(s.Conflicts), len(s.Pending), len(s.Restricted), s.Reasons)
	default:
		return fmt.Errorf("recovery summary has unknown status %q", s.Status)
	}
	if s.WronglyRestarted != 0 {
		return fmt.Errorf("recovery restarted %d trader(s) the user stopped", s.WronglyRestarted)
	}
	if len(s.Conflicts) > 0 || len(s.Pending) > 0 || len(s.Restricted) > 0 {
		return fmt.Errorf("recovery is incomplete: conflicts=%v pending=%v restricted=%v",
			s.Conflicts, s.Pending, s.Restricted)
	}
	if s.Expected <= 0 {
		return fmt.Errorf("recovery summary expects nothing (expected=%d recovered=%d); an empty summary does not prove a complete recovery",
			s.Expected, s.Recovered)
	}
	if s.Recovered < s.Expected {
		return fmt.Errorf("recovery is incomplete: recovered=%d expected=%d", s.Recovered, s.Expected)
	}
	return nil
}

func runRecovery(args []string) error {
	if len(args) == 0 || args[0] != "check" {
		return fmt.Errorf("usage: deploy recovery check --url <url> [--token <token>] [--timeout 10s]")
	}
	fs := flag.NewFlagSet("recovery check", flag.ExitOnError)
	url := fs.String("url", "", "recovery endpoint URL")
	token := fs.String("token", "", "optional bearer token")
	timeout := fs.Duration("timeout", 10*time.Second, "request timeout")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if strings.TrimSpace(*url) == "" {
		return fmt.Errorf("--url is required")
	}
	summary, err := CheckRecovery(context.Background(), *url, *token, *timeout)
	if err != nil {
		return fmt.Errorf("%v\nsummary: %s", err, formatSummary(summary))
	}
	fmt.Printf("recovery ok: expected=%d recovered=%d stopped_by_user=%d\n",
		summary.Expected, summary.Recovered, summary.StoppedByUser)
	return nil
}

// CheckRecovery reads the recovery summary and refuses anything but a complete
// ok: a missing endpoint, a non-200 code, invalid JSON, a restricted or failed
// status, a restarted user-stopped trader, any conflict, pending or restricted
// object, or fewer recovered than expected fails the check. An empty summary
// fails closed.
func CheckRecovery(ctx context.Context, url, token string, timeout time.Duration) (RecoverySummary, error) {
	var summary RecoverySummary
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return summary, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return summary, fmt.Errorf("recovery endpoint unreachable: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return summary, fmt.Errorf("recovery response unreadable: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return summary, fmt.Errorf("recovery endpoint returned HTTP %d: %s", resp.StatusCode, summarizeBody(body))
	}
	if err := json.Unmarshal(body, &summary); err != nil {
		return summary, fmt.Errorf("recovery endpoint returned invalid JSON: %w", err)
	}
	return summary, summary.Pass()
}

func summarizeBody(body []byte) string {
	text := strings.TrimSpace(string(body))
	if text == "" {
		return "(empty body)"
	}
	if len(text) > 200 {
		text = text[:200] + "..."
	}
	return text
}

func formatSummary(s RecoverySummary) string {
	raw, err := json.Marshal(s)
	if err != nil {
		return fmt.Sprintf("%+v", s)
	}
	return string(raw)
}
