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

// RecoveryConflict mirrors ticket 28's typed conflict object returned by
// GET /api/workspace/recovery.
type RecoveryConflict struct {
	AccountKey             string `json:"account_key"`
	ConflictKind           string `json:"conflict_kind"`
	Reason                 string `json:"reason"`
	Impact                 string `json:"impact,omitempty"`
	AutonomousWritesPaused bool   `json:"autonomous_writes_paused"`
}

// RecoverySummary is the unified contract consumed from GET /api/workspace/recovery
// (aligned with ticket 28's typed web contract and ticket 31's deploy check).
type RecoverySummary struct {
	Status           string             `json:"status"`
	Phase            string             `json:"phase"`
	Expected         int                `json:"expected"`
	Recovered        int                `json:"recovered"`
	StoppedByUser    int                `json:"stopped_by_user"`
	WronglyRestarted int                `json:"wrongly_restarted"`
	RestrictedCount  int                `json:"restricted_count"`
	FailedCount      int                `json:"failed_count"`
	ConflictCount    int                `json:"conflict_count"`
	PendingCount     int                `json:"pending_count"`
	Conflicts        []RecoveryConflict `json:"conflicts"`
	Pending          []string           `json:"pending"`
	Restricted       []string           `json:"restricted"`
	Reasons          []string           `json:"reasons"`
}

// Pass reports whether the summary proves a complete recovery. A pass needs
// status "ready" (or legacy "ok"), no user-stopped trader restarted, zero
// conflicts/pending/restricted/failed counts, and recovered >= expected.
// An empty summary (expected == 0) fails closed.
func (s RecoverySummary) Pass() error {
	conflicts := max(len(s.Conflicts), s.ConflictCount)
	pending := max(len(s.Pending), s.PendingCount)
	restricted := max(len(s.Restricted), s.RestrictedCount)
	switch strings.ToLower(strings.TrimSpace(s.Status)) {
	case "ready", "ok":
	case "restricted", "failed", "recovering":
		return fmt.Errorf("recovery status %s: conflicts=%d pending=%d restricted=%d failed=%d reasons=%v",
			s.Status, conflicts, pending, restricted, s.FailedCount, s.Reasons)
	default:
		return fmt.Errorf("recovery summary has unknown status %q", s.Status)
	}
	if s.WronglyRestarted != 0 {
		return fmt.Errorf("recovery restarted %d trader(s) the user stopped", s.WronglyRestarted)
	}
	if conflicts > 0 || pending > 0 || restricted > 0 || s.FailedCount > 0 {
		return fmt.Errorf("recovery is incomplete: conflicts=%d pending=%d restricted=%d failed=%d reasons=%v",
			conflicts, pending, restricted, s.FailedCount, s.Reasons)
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
	fmt.Printf("recovery ready: expected=%d recovered=%d stopped_by_user=%d\n",
		summary.Expected, summary.Recovered, summary.StoppedByUser)
	return nil
}

// CheckRecovery reads the recovery summary and refuses anything but a complete
// ready state.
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
